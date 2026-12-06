//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/netproxy"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

func (m *ExtensionManager) stopExtensionProcessesMode(ctx context.Context, id string, mf *kongrpc.ExtensionManifest, force bool) (int, error) {
	nodeBin, _, _ := m.ProbeNodeRuntime(ctx)
	curBundle := m.currentBundleDir(id)
	var gracefulErr error

	// 1. Stop in-process watchers first, then run graceful stop_command if configured.
	if id == "artideck" {
		m.stopAllArtideckWatchers(true)
	}
	if mf != nil && mf.Service != nil && len(mf.Service.StopCommand) > 0 {
		stopBin := filepath.Join(curBundle, filepath.FromSlash(mf.Service.StopCommand[0]))
		if fileExists(stopBin) {
			sCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			cmd := exec.CommandContext(sCtx, stopBin, mf.Service.StopCommand[1:]...)
			daemonctl.HideCmdWindow(cmd)
			cmd.Env = m.isolatedExtensionEnv(id, curBundle, nodeBin, "", "", "timeline_card_only")
			stopErr := cmd.Run()
			cancel()
			if stopErr != nil && id == "artideck" && artideckBundleRuntimeVersion(curBundle) != "" && ctx.Err() == nil {
				gracefulErr = fmt.Errorf("stop active Artideck runtime: %w", stopErr)
			}
		}
	}

	// 2. Collect all tracked PIDs, watcher worker PIDs, and managed Artideck Hub PIDs.
	selfPID, parentPID := os.Getpid(), os.Getppid()
	pidSet := make(map[int]struct{})
	addPID := func(pid int) {
		if pid > 1 && pid != selfPID && pid != parentPID {
			pidSet[pid] = struct{}{}
		}
	}
	m.mu.Lock()
	for _, pid := range m.tracked[id] {
		addPID(pid)
	}
	delete(m.tracked, id)
	m.mu.Unlock()

	workersDir := filepath.Join(m.pluginDataDir(id), "data", "cmd-comment-watch", "workers", "kong")
	if entries, err := os.ReadDir(workersDir); err == nil {
		for _, ent := range entries {
			p := filepath.Join(workersDir, ent.Name())
			if raw, rErr := os.ReadFile(p); rErr == nil {
				var st struct {
					PID int `json:"pid"`
				}
				if json.Unmarshal(raw, &st) == nil {
					addPID(st.PID)
				}
			}
			_ = os.Remove(p)
		}
	}

	var managedServerDir string
	if id == "artideck" {
		managedServerDir = filepath.Join(m.pluginDataDir(id), "server")
		if raw, err := os.ReadFile(filepath.Join(managedServerDir, "server.pid")); err == nil {
			if pid, pErr := strconv.Atoi(strings.TrimSpace(string(raw))); pErr == nil {
				addPID(pid)
			}
		}
		if _, _, _, pid, err := parseArtideckServerInfoFile(filepath.Join(managedServerDir, "server-info")); err == nil {
			addPID(pid)
		}
	}

	// 3. SIGTERM -> poll up to 3s -> SIGKILL process groups and PIDs.
	var livePIDs []int
	for pid := range pidSet {
		if isPIDAlive(pid) {
			livePIDs = append(livePIDs, pid)
			daemonctl.SignalExtProcessGroup(pid)
		}
	}
	if len(livePIDs) > 0 {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			stillAlive := false
			for _, pid := range livePIDs {
				if isPIDAlive(pid) {
					stillAlive = true
					break
				}
			}
			if !stillAlive {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
		killedAny := false
		for _, pid := range livePIDs {
			if isPIDAlive(pid) {
				daemonctl.KillExtProcessGroup(pid)
				killedAny = true
			}
		}
		if killedAny {
			killDeadline := time.Now().Add(500 * time.Millisecond)
			for time.Now().Before(killDeadline) {
				stillAlive := false
				for _, pid := range livePIDs {
					if isPIDAlive(pid) {
						stillAlive = true
						break
					}
				}
				if !stillAlive {
					break
				}
				time.Sleep(25 * time.Millisecond)
			}
		}
	}

	if force && id == "artideck" {
		survivors := 0
		for _, pid := range livePIDs {
			if isPIDAlive(pid) {
				survivors++
			}
		}
		if survivors == 0 {
			if gracefulErr != nil {
				m.logger.Printf("extmgr: forced Artideck runtime stop after graceful stop error: %v", gracefulErr)
				gracefulErr = nil
			}
			if managedServerDir != "" {
				_ = os.Remove(filepath.Join(managedServerDir, "server.pid"))
				_ = os.Remove(filepath.Join(managedServerDir, "server-info"))
			}
		}
	}

	// 4. Remove ephemeral socket files inside pluginRuntimeSocketDir.
	if gracefulErr != nil {
		return len(livePIDs), gracefulErr
	}
	rtDir := m.pluginRuntimeSocketDir(id)
	if entries, err := os.ReadDir(rtDir); err == nil {
		for _, ent := range entries {
			_ = os.RemoveAll(filepath.Join(rtDir, ent.Name()))
		}
	}
	return len(livePIDs), nil
}

func isPIDAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	return daemonctl.ProcessAlive(pid)
}

func (m *ExtensionManager) isolatedExtensionEnv(id, bundleDir, nodeBin, sessionID, projectRoot, openMode string) []string {
	dataDir := m.pluginDataDir(id)
	rtDir := m.pluginRuntimeSocketDir(id)
	env := os.Environ()
	set := func(k, v string) {
		if v == "" {
			return
		}
		prefix := k + "="
		for i, kv := range env {
			if strings.HasPrefix(kv, prefix) {
				env[i] = prefix + v
				return
			}
		}
		env = append(env, prefix+v)
	}
	set("PLUGIN_ROOT", bundleDir)
	set("PLUGIN_DATA", filepath.Join(dataDir, "data"))
	set("XDG_CACHE_HOME", filepath.Join(dataDir, "cache"))
	set("RYUGI_SERVER_HOME", filepath.Join(dataDir, "server"))
	set("RYUGI_RUNTIME_DIR", rtDir)
	set("RYUGI_HOSTS_CONFIG", filepath.Join(dataDir, "hosts.json"))
	set("RYUGI_NO_UPDATE_CHECK", "1")
	if id == "artideck" {
		set("AI_AGENT", "Kong")
		set("KONG_ARTIDECK_WRAPPER_ACTIVE", "1")
		set("RYUGI_ARTIFACTS_VERSION", artideckBundleRuntimeVersion(bundleDir))
		set("RYUGI_DAEMON_BIN", artideckDaemonBin(bundleDir))
		if hookHelper := filepath.Join(m.cfg.StateDir, "bin", extArtideckHookHelperName); fileExists(hookHelper) {
			set("RYUGI_HOOK_BIN", hookHelper)
			set("RYUGI_PLUGIN_ROOT", bundleDir)
		} else if hook := filepath.Join(bundleDir, filepath.FromSlash(artideckNativeHookPath)); fileExists(hook) {
			set("RYUGI_HOOK_BIN", hook)
			set("RYUGI_PLUGIN_ROOT", bundleDir)
		}
	}
	set("KONG_EXT_ID", id)
	set("KONG_EXT_DATA_DIR", dataDir)
	set("KONG_EXT_RUNTIME_DIR", rtDir)
	set("KONG_EXT_NODE_BIN", nodeBin)
	set("KONG_EXT_OPEN_MODE", openMode)
	set("KONG_STATE_DIR", m.cfg.StateDir)
	set("KONG_SERVER_SOCK", m.cfg.SocketPath)
	if sessionID == "" {
		env = slices.DeleteFunc(env, func(entry string) bool {
			return strings.HasPrefix(entry, "KONG_SESSION_ID=")
		})
	} else {
		set("KONG_SESSION_ID", sessionID)
	}
	set("KONG_PROJECT_ROOT", projectRoot)
	return netproxy.ApplySubprocessEnv(env)
}

// Doctor runs self-diagnostics across one or all installed extensions.
func (m *ExtensionManager) Doctor(ctx context.Context, targetID string) kongrpc.PluginDoctorOutput {
	nodeBin, nodeVer, nodeOK := m.ProbeNodeRuntime(ctx)
	m.mu.RLock()
	defer m.mu.RUnlock()

	var checks []kongrpc.PluginDoctorCheck
	healthy := true
	add := func(pid, name string, ok bool, detail string) {
		if !ok {
			healthy = false
		}
		checks = append(checks, kongrpc.PluginDoctorCheck{PluginID: pid, Name: name, OK: ok, Detail: detail})
	}

	for id, rec := range m.index.Items {
		if targetID != "" && id != targetID {
			continue
		}
		curDir := m.currentBundleDir(id)
		mf, err := readAndValidateManifest(curDir)
		if err != nil {
			add(id, "manifest", false, err.Error())
			continue
		}
		add(id, "manifest", true, fmt.Sprintf("%s@%s", mf.ID, mf.Version))

		if _, needsNode := mf.Compatibility.RuntimeRequirements["node"]; needsNode {
			if nodeOK {
				add(id, "node_runtime", true, fmt.Sprintf("%s (v%s)", nodeBin, nodeVer))
			} else {
				add(id, "node_runtime", false, "Node.js >= 20 not found")
			}
		}

		if rec.Enabled {
			for _, cliSpec := range mf.CLI {
				shimPath := filepath.Join(m.cfg.StateDir, "bin", cliSpec.Name)
				raw, sErr := os.ReadFile(shimPath)
				ok := sErr == nil && strings.Contains(string(raw), extShimMarkerPrefix+id)
				detail := shimPath
				if !ok {
					detail = "missing or unmanaged shim at " + shimPath
				}
				add(id, "cli_shim:"+cliSpec.Name, ok, detail)
			}
			rtDir := m.pluginRuntimeSocketDir(id)
			if st, stErr := os.Lstat(rtDir); stErr == nil {
				permOK := st.IsDir() && st.Mode().Perm()&0077 == 0
				add(id, "runtime_socket_dir", permOK, fmt.Sprintf("%s (%04o)", rtDir, st.Mode().Perm()))
			}
		}
	}
	return kongrpc.PluginDoctorOutput{Healthy: healthy, Checks: checks}
}

// Logs reads bounded recent extension log output.
func (m *ExtensionManager) Logs(id string, maxBytes int) (kongrpc.PluginLogsOutput, error) {
	id = strings.TrimSpace(id)
	if maxBytes <= 0 || maxBytes > 256<<10 {
		maxBytes = 64 << 10
	}
	logPath := m.extensionLogPath(id)
	raw, err := os.ReadFile(logPath)
	if errors.Is(err, os.ErrNotExist) {
		return kongrpc.PluginLogsOutput{ID: id, Content: ""}, nil
	}
	if err != nil {
		return kongrpc.PluginLogsOutput{}, err
	}
	if len(raw) > maxBytes {
		raw = raw[len(raw)-maxBytes:]
	}
	return kongrpc.PluginLogsOutput{ID: id, Content: string(raw)}, nil
}

func (m *ExtensionManager) extensionLogPath(id string) string {
	return filepath.Join(m.pluginDataDir(id), "logs", "extension.log")
}

func (m *ExtensionManager) appendExtensionLog(id, line string) {
	logPath := m.extensionLogPath(id)
	_ = os.MkdirAll(filepath.Dir(logPath), 0700)
	daemonctl.RotateServerLogWithLimits(logPath, maxExtLogFileBytes, maxExtLogFiles, maxExtLogFileBytes*maxExtLogFiles)
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(f, "%s %s\n", time.Now().UTC().Format(time.RFC3339), strings.TrimRight(line, "\r\n"))
	_ = f.Close()
}

// IssueViewTicket mints a plugin-scoped view ticket (never sharing kongd's main control cookie).
func (m *ExtensionManager) IssueViewTicket(in kongrpc.PluginIssueViewTicketInput, p kongproto.Principal) (kongrpc.PluginIssueViewTicketOutput, error) {
	if in.SidebarActionID != "" {
		return kongrpc.PluginIssueViewTicketOutput{}, errors.New("sidebar actions require a registered action ticket")
	}
	id := strings.TrimSpace(in.PluginID)
	release := m.acquirePluginUseRLock(id)
	defer release()
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.index.Items[id]
	if !ok || !rec.Enabled {
		return kongrpc.PluginIssueViewTicketOutput{}, fmt.Errorf("extension %q is not active", id)
	}
	return m.issueViewTicket(id, in, p), nil
}

// issueViewTicket requires m.mu to be held while the active extension is checked and the ticket is stored.
func (m *ExtensionManager) issueViewTicket(id string, in kongrpc.PluginIssueViewTicketInput, p kongproto.Principal) kongrpc.PluginIssueViewTicketOutput {
	tok := randomHex(24)
	exp := time.Now().Add(extViewTicketTTL)
	projectRoot := strings.TrimSpace(in.ProjectRoot)

	m.ticketMu.Lock()
	now := time.Now()
	for k, v := range m.tickets {
		if !now.Before(v.expiresAt) {
			delete(m.tickets, k)
		}
	}
	m.tickets[tok] = extViewTicketEntry{
		pluginID:      id,
		projectRoot:   projectRoot,
		sidebarAction: in.SidebarActionID != "",
		principal:     p,
		expiresAt:     exp,
	}
	m.ticketMu.Unlock()

	sub := strings.TrimLeft(strings.TrimSpace(in.Subpath), "/")
	hubPrefix := fmt.Sprintf("/ext/%s/hub/", id)
	boardPrefix := fmt.Sprintf("/ext/%s/board/", id)
	target := hubPrefix + sub
	if strings.EqualFold(in.RouteKind, "board") || strings.EqualFold(in.RouteKind, "artboard") {
		target = boardPrefix + sub
	}
	return kongrpc.PluginIssueViewTicketOutput{
		PluginID:    id,
		ProjectRoot: projectRoot,
		Ticket:      tok,
		HubPrefix:   hubPrefix,
		BoardPrefix: boardPrefix,
		TargetPath:  target,
		ExpiresAtMs: exp.UnixMilli(),
	}
}

func (m *ExtensionManager) validateViewTicket(tok, pluginID string) (extViewTicketEntry, bool) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return extViewTicketEntry{}, false
	}
	now := time.Now()
	m.ticketMu.Lock()
	entry, ok := m.tickets[tok]
	m.ticketMu.Unlock()
	if !ok || entry.pluginID != pluginID || !now.Before(entry.expiresAt) {
		return extViewTicketEntry{}, false
	}
	return entry, true
}

func (m *ExtensionManager) revokeViewTicketsForPlugin(pluginID string) {
	m.ticketMu.Lock()
	for k, v := range m.tickets {
		if v.pluginID == pluginID {
			delete(m.tickets, k)
		}
	}
	m.ticketMu.Unlock()
}

// RevokeViewTicket removes a single view ticket immediately when its preview closes
// so idle checks (such as Artideck background updates) do not wait for ticket TTL expiry.
func (m *ExtensionManager) RevokeViewTicket(pluginID, tok string) bool {
	pluginID = strings.TrimSpace(pluginID)
	tok = strings.TrimSpace(tok)
	if pluginID == "" || tok == "" {
		return false
	}
	m.ticketMu.Lock()
	entry, ok := m.tickets[tok]
	revoked := ok && entry.pluginID == pluginID
	if revoked {
		delete(m.tickets, tok)
	}
	m.ticketMu.Unlock()
	return revoked
}

func (m *ExtensionManager) clearBootstrappedPlugin(pluginID string) {
	m.rtHooks.bootstrapMu.Lock()
	for _, mset := range m.rtHooks.bootstrapped {
		delete(mset, pluginID)
	}
	m.rtHooks.bootstrapMu.Unlock()
}

func (m *ExtensionManager) notifyChanged(skillsChanged bool) {
	if skillsChanged && m.onSkillsChanged != nil {
		m.onSkillsChanged()
	}
	if m.onChanged != nil {
		m.onChanged()
	}
}

// EffectivePluginSetting queries the active setting value for (pluginID, projectID, key).
func (m *ExtensionManager) EffectivePluginSetting(pluginID, projectID, key, fallback string) string {
	if m == nil {
		return fallback
	}
	m.mu.RLock()
	rec, ok := m.index.Items[pluginID]
	m.mu.RUnlock()
	if !ok {
		return fallback
	}
	return rec.EffectiveSetting(projectID, key, fallback)
}

func shellQuoteSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// unused import guard for bytes/strconv when extended in ext_bridge.go
var (
	_ = bytes.NewReader
	_ = strconv.Itoa
)
