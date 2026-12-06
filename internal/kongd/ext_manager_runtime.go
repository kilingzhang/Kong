//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func sha256FileHex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// extensionEventDeliveryCommand is shared by the upstream CLI and native
// watcher. Plugin command flags follow the subcommand name.
func (m *ExtensionManager) extensionEventDeliveryCommand(pluginID string) []string {
	launcher := filepath.Join(m.cfg.StateDir, "bin", "kong")
	if !fileExists(launcher) {
		if exe, err := os.Executable(); err == nil && exe != "" {
			launcher = exe
		}
	}
	return []string{launcher, "plugin", "deliver-event", "--state-dir", m.cfg.StateDir,
		"--server", m.extensionLocalServer(), "--plugin", pluginID}
}

func (m *ExtensionManager) extensionLocalServer() string {
	if m.cfg.SocketPath != "" {
		return kongproto.UnixEndpoint(m.cfg.SocketPath)
	}
	return "local"
}

const extArtideckOpenHelperName = "__kong_artideck_open"

// materializeExtensionRuntimeLocked writes CLI shims, runtime helpers, and hosts.json.
func (m *ExtensionManager) materializeExtensionRuntimeLocked(id string, rec kongrpc.ExtensionRecord, mf kongrpc.ExtensionManifest) error {
	dataDir := m.pluginDataDir(id)
	for _, sub := range []string{"", "data", "cache", "server", "logs"} {
		if err := os.MkdirAll(filepath.Join(dataDir, sub), 0700); err != nil {
			return err
		}
	}
	rtDir := m.pluginRuntimeSocketDir(id)
	if err := os.MkdirAll(rtDir, 0700); err == nil {
		_ = os.Chmod(rtDir, 0700)
	}

	// Write RYUGI_HOSTS_CONFIG hosts.json binding "kong" to the local owning daemon.
	deliveryCommand := m.extensionEventDeliveryCommand(id)
	hostsCfg := map[string]any{
		"hosts": map[string]any{
			"kong": map[string]any{
				"env":       "KONG_SESSION_ID",
				"agent":     "Kong",
				"command":   deliveryCommand,
				"timeoutMs": 15000,
			},
		},
	}
	if rawHosts, err := json.MarshalIndent(hostsCfg, "", "  "); err == nil {
		_ = atomicWriteFile(filepath.Join(dataDir, "hosts.json"), append(rawHosts, '\n'), 0600)
	}

	// Write <StateDir>/bin/__kong_ext_open browser interceptor helper.
	binDir := filepath.Join(m.cfg.StateDir, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return err
	}
	openHelperPath := filepath.Join(binDir, extOpenHelperName)
	openScript := fmt.Sprintf("#!/bin/sh\n%s__shared__\nexec %s plugin notify-url --state-dir %s --server %s \"$@\" >/dev/null 2>&1\n",
		extShimMarkerPrefix,
		shellQuoteSingle(deliveryCommand[0]),
		shellQuoteSingle(m.cfg.StateDir),
		shellQuoteSingle(m.extensionLocalServer()),
	)
	_ = atomicWriteFile(openHelperPath, []byte(openScript), 0755)

	if id == "artideck" {
		hookHelperPath := filepath.Join(binDir, extArtideckHookHelperName)
		hookVersion := firstNonEmptyExt(rec.RuntimeVersion, rec.UpstreamVersion, mf.UpstreamVersion, "1.111.1")
		hookScript := renderArtideckHookHelperScript(deliveryCommand[0], m.cfg.StateDir, m.extensionLocalServer(), hookVersion)
		_ = atomicWriteFile(hookHelperPath, []byte(hookScript), 0755)
		if isManagedArtideck(rec) {
			openScript := fmt.Sprintf("#!/bin/sh\n%sartideck\nexec %s plugin artideck-open --state-dir %s --server %s \"$@\" >/dev/null 2>&1\n",
				extShimMarkerPrefix, shellQuoteSingle(deliveryCommand[0]), shellQuoteSingle(m.cfg.StateDir), shellQuoteSingle(m.extensionLocalServer()))
			if err := atomicWriteFile(filepath.Join(binDir, extArtideckOpenHelperName), []byte(openScript), 0755); err != nil {
				return err
			}
		}
	}

	// Write <StateDir>/bin/<cmd> shims for CLI commands declared in manifest.
	if slices.Contains(rec.GrantedPermissions, kongrpc.ExtPermCLIPath) {
		m.removeRetiredPluginShimsLocked(id, mf)
		openMode := rec.EffectiveSetting("", "open_mode", "timeline_card_only")
		curBundle := m.currentBundleDir(id)
		for _, cliSpec := range mf.CLI {
			targetBin := filepath.Join(curBundle, filepath.FromSlash(cliSpec.Path))
			for _, cmdName := range append([]string{cliSpec.Name}, cliSpec.Aliases...) {
				cmdName = strings.TrimSpace(cmdName)
				if cmdName == "" || kongrpc.IsReservedCLICommand(cmdName) {
					continue
				}
				shimPath := filepath.Join(binDir, cmdName)
				if existing, rErr := os.ReadFile(shimPath); rErr == nil {
					if !strings.Contains(string(existing), extShimMarkerPrefix) {
						return fmt.Errorf("refusing to overwrite non-extension binary %s", shimPath)
					}
				}
				shim := renderExtensionCLILauncher(id, targetBin, m.cfg.StateDir, m.cfg.SocketPath, dataDir, rtDir, openMode)
				if err := atomicWriteFile(shimPath, []byte(shim), 0755); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func renderExtensionCLILauncher(pluginID, targetBin, stateDir, sockPath, dataDir, rtDir, openMode string) string {
	return strings.Join([]string{
		"#!/bin/sh",
		extShimMarkerPrefix + pluginID,
		"export KONG_EXT_ID=" + shellQuoteSingle(pluginID),
		"export KONG_STATE_DIR=" + shellQuoteSingle(stateDir),
		"export KONG_SERVER_SOCK=" + shellQuoteSingle(sockPath),
		"export KONG_EXT_DATA_DIR=" + shellQuoteSingle(dataDir),
		"export KONG_EXT_RUNTIME_DIR=" + shellQuoteSingle(rtDir),
		`export KONG_EXT_OPEN_MODE="${KONG_EXT_OPEN_MODE:-` + strings.ReplaceAll(openMode, `"`, "") + `}"`,
		"target=" + shellQuoteSingle(targetBin),
		`if [ ! -x "$target" ]; then`,
		`  echo "Kong extension ` + pluginID + ` is disabled or unavailable." >&2`,
		`  exit 127`,
		`fi`,
		`exec "$target" "$@"`,
		"",
	}, "\n")
}

func renderArtideckHookHelperScript(kongLauncher, stateDir, serverEndpoint, hookVersion string) string {
	quotedKong := shellQuoteSingle(kongLauncher)
	quotedState := shellQuoteSingle(stateDir)
	quotedServer := shellQuoteSingle(serverEndpoint)
	version := strings.TrimSpace(hookVersion)
	if !stableArtideckVersion.MatchString(version) {
		version = "1.111.1"
	}
	return strings.Join([]string{
		"#!/bin/sh",
		extShimMarkerPrefix + "artideck",
		`if [ "${KONG_ARTIDECK_WRAPPER_ACTIVE:-}" = "1" ]; then`,
		`  exit 0`,
		`fi`,
		`case "${1:-}" in`,
		`  launch-prepare)`,
		`    shift`,
		`    while [ $# -gt 0 ]; do`,
		`      case "$1" in`,
		`        --) shift; break ;;`,
		`        *) shift ;;`,
		`      esac`,
		`    done`,
		`    case "${1:-}" in`,
		`      start|update|write|create|verify|open)`,
		`        exec ` + quotedKong + ` plugin notify-artifact --prepare --cwd "$PWD" -- "$@"`,
		`        ;;`,
		`    esac`,
		`    exit 0`,
		`    ;;`,
		`  subscribe)`,
		`    PAYLOAD="$(cat)"`,
		`    if [ -n "$PAYLOAD" ]; then`,
		`      ` + quotedKong + ` plugin notify-artifact --state-dir ` + quotedState + ` --server ` + quotedServer + ` --plugin artideck --hook-json "$PAYLOAD" >/dev/null 2>&1 &`,
		`    fi`,
		`    exit 0`,
		`    ;;`,
		`  --version)`,
		`    printf '` + artideckNativeHookName + ` ` + version + `\n'`,
		`    exit 0`,
		`    ;;`,
		`esac`,
		`exit 0`,
		"",
	}, "\n")
}

func (m *ExtensionManager) removePluginShimsLocked(id string, mf *kongrpc.ExtensionManifest) {
	binDir := filepath.Join(m.cfg.StateDir, "bin")
	marker := extShimMarkerPrefix + id
	if mf != nil {
		for _, cliSpec := range mf.CLI {
			for _, cmdName := range append([]string{cliSpec.Name}, cliSpec.Aliases...) {
				shimPath := filepath.Join(binDir, strings.TrimSpace(cmdName))
				if raw, err := os.ReadFile(shimPath); err == nil && strings.Contains(string(raw), marker) {
					_ = os.Remove(shimPath)
				}
			}
		}
	}
	if entries, err := os.ReadDir(binDir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			p := filepath.Join(binDir, ent.Name())
			if raw, rErr := os.ReadFile(p); rErr == nil && strings.Contains(string(raw), marker) {
				_ = os.Remove(p)
			}
		}
	}
}

// removeRetiredPluginShimsLocked deletes shims that carry the plugin marker but are
// no longer declared by the manifest, such as commands renamed by an upgrade.
// The shared helpers are rewritten by materializeExtensionRuntimeLocked and are kept.
func (m *ExtensionManager) removeRetiredPluginShimsLocked(id string, mf kongrpc.ExtensionManifest) {
	binDir := filepath.Join(m.cfg.StateDir, "bin")
	marker := extShimMarkerPrefix + id
	keep := map[string]bool{extOpenHelperName: true, extArtideckHookHelperName: true, extArtideckOpenHelperName: true}
	for _, cliSpec := range mf.CLI {
		for _, cmdName := range append([]string{cliSpec.Name}, cliSpec.Aliases...) {
			cmdName = strings.TrimSpace(cmdName)
			if cmdName != "" && !kongrpc.IsReservedCLICommand(cmdName) {
				keep[cmdName] = true
			}
		}
	}
	entries, err := os.ReadDir(binDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if ent.IsDir() || keep[ent.Name()] {
			continue
		}
		p := filepath.Join(binDir, ent.Name())
		if raw, err := os.ReadFile(p); err == nil && strings.Contains(string(raw), marker) {
			_ = os.Remove(p)
		}
	}
}

// rebuildClaudeViewsLocked synthesizes read-only skill-only Claude plugin directories
// (excluding hooks/ and monitors/ so Claude never double-fires hooks). Existing valid
// profile directories are synchronized in place so live mid-turn Claude processes never
// lose their mounted skill directory while settings or versions are updated.
func (m *ExtensionManager) rebuildClaudeViewsLocked() error {
	viewRoot := filepath.Join(m.cfg.ExtensionsRuntimeDir(), "claude-plugin-view")
	if !m.hasActive.Load() {
		_ = os.RemoveAll(viewRoot)
		return nil
	}
	if err := os.MkdirAll(viewRoot, 0755); err != nil {
		return err
	}
	keepDirs := make(map[string]bool)
	for id, rec := range m.index.Items {
		if !rec.Enabled || rec.State != kongrpc.ExtStateActive {
			continue
		}
		mf := m.manifests[id]
		if mf == nil || mf.Skills == nil || !slices.Contains(rec.GrantedPermissions, kongrpc.ExtPermSkillsRegister) {
			continue
		}
		skillsSrc := filepath.Join(m.currentBundleDir(id), filepath.FromSlash(mf.Skills.Root))
		entries, err := os.ReadDir(skillsSrc)
		if err != nil {
			continue
		}
		profiles := mf.Skills.Profiles
		if len(profiles) == 0 {
			profiles = map[string]kongrpc.ExtensionSkillProfile{
				"default": {Include: []string{"*"}},
			}
		}
		for profName, prof := range profiles {
			dirName := id + "-" + profName
			keepDirs[dirName] = true
			profDir := filepath.Join(viewRoot, dirName)
			skillsDir := filepath.Join(profDir, "skills")
			if err := os.MkdirAll(filepath.Join(profDir, ".claude-plugin"), 0755); err != nil {
				continue
			}
			if err := os.MkdirAll(skillsDir, 0755); err != nil {
				continue
			}
			cpJSON, _ := json.Marshal(map[string]any{
				"name":        id,
				"version":     strings.Split(rec.CurrentVersion, "-")[0],
				"description": rec.Description,
			})
			_ = atomicWriteFile(filepath.Join(profDir, ".claude-plugin", "plugin.json"), append(cpJSON, '\n'), 0644)

			includeAll := len(prof.Include) == 0 || slices.Contains(prof.Include, "*")
			wantSkills := make(map[string]string)
			for _, ent := range entries {
				if !ent.IsDir() || strings.HasPrefix(ent.Name(), ".") {
					continue
				}
				if !includeAll && !slices.Contains(prof.Include, ent.Name()) {
					continue
				}
				target := filepath.Join(skillsSrc, ent.Name())
				if fileExists(filepath.Join(target, "SKILL.md")) {
					wantSkills[ent.Name()] = target
				}
			}
			if existing, err := os.ReadDir(skillsDir); err == nil {
				for _, ent := range existing {
					if _, keep := wantSkills[ent.Name()]; !keep {
						_ = os.RemoveAll(filepath.Join(skillsDir, ent.Name()))
					}
				}
			}
			for name, target := range wantSkills {
				linkPath := filepath.Join(skillsDir, name)
				if cur, err := os.Readlink(linkPath); err == nil && cur == target {
					continue
				}
				_ = atomicSymlink(target, linkPath)
			}
		}
	}
	if existing, err := os.ReadDir(viewRoot); err == nil {
		for _, ent := range existing {
			if !keepDirs[ent.Name()] {
				_ = os.RemoveAll(filepath.Join(viewRoot, ent.Name()))
			}
		}
	}
	return nil
}

// SetEnabled enables or disables an installed extension atomically.
func (m *ExtensionManager) SetEnabled(ctx context.Context, id string, enabled bool) (kongrpc.ExtensionStatusInfo, error) {
	if err := m.nodeProbe.lifecycleMu.LockContext(ctx); err != nil {
		return kongrpc.ExtensionStatusInfo{}, err
	}
	defer m.nodeProbe.lifecycleMu.Unlock()
	id = strings.TrimSpace(id)
	m.mu.Lock()
	rec, ok := m.index.Items[id]
	if !ok {
		m.mu.Unlock()
		return kongrpc.ExtensionStatusInfo{}, fmt.Errorf("extension %q is not installed", id)
	}
	mf := m.manifests[id]
	m.mu.Unlock()

	if !enabled {
		_, _ = m.stopExtensionProcesses(ctx, id, mf)
	}

	_, nodeVer, nodeOK := m.ProbeNodeRuntime(ctx)
	m.mu.Lock()
	rec, ok = m.index.Items[id]
	if !ok {
		m.mu.Unlock()
		return kongrpc.ExtensionStatusInfo{}, fmt.Errorf("extension %q is not installed", id)
	}
	rec.Enabled = enabled
	rec.UpdatedAt = time.Now().UTC()
	if enabled {
		if mf == nil {
			loaded, lErr := readAndValidateManifest(m.currentBundleDir(id))
			if lErr != nil {
				m.mu.Unlock()
				return kongrpc.ExtensionStatusInfo{}, lErr
			}
			mf = &loaded
			m.manifests[id] = mf
		}
		rec.State = kongrpc.ExtStateActive
		if err := m.materializeExtensionRuntimeLocked(id, rec, *mf); err != nil {
			m.mu.Unlock()
			return kongrpc.ExtensionStatusInfo{}, err
		}
	} else {
		rec.State = kongrpc.ExtStateInstalledDisabled
		m.removePluginShimsLocked(id, mf)
		m.revokeViewTicketsForPlugin(id)
	}
	m.index.Items[id] = rec
	m.refreshActiveFlagLocked()
	_ = m.rebuildClaudeViewsLocked()
	if id == "artideck" {
		m.refreshArtideckLANLocked()
	}
	if err := m.saveIndexLocked(); err != nil {
		m.mu.Unlock()
		return kongrpc.ExtensionStatusInfo{}, err
	}
	info := m.statusInfoLocked(id, rec, nodeOK, nodeVer)
	m.mu.Unlock()

	m.notifyChanged(true)
	return info, nil
}

// Configure updates global settings or project-level overrides for an installed extension.
func (m *ExtensionManager) Configure(ctx context.Context, in kongrpc.PluginConfigureInput) (kongrpc.ExtensionStatusInfo, error) {
	if err := m.nodeProbe.lifecycleMu.LockContext(ctx); err != nil {
		return kongrpc.ExtensionStatusInfo{}, err
	}
	defer m.nodeProbe.lifecycleMu.Unlock()
	if in.ArtideckLAN != nil {
		return m.configureArtideckLAN(ctx, in)
	}
	id := strings.TrimSpace(in.ID)
	_, nodeVer, nodeOK := m.ProbeNodeRuntime(ctx)
	if err := ctx.Err(); err != nil {
		return kongrpc.ExtensionStatusInfo{}, err
	}

	m.mu.Lock()
	rec, ok := m.index.Items[id]
	if !ok {
		m.mu.Unlock()
		return kongrpc.ExtensionStatusInfo{}, fmt.Errorf("extension %q is not installed", id)
	}
	mf := m.manifests[id]
	if len(in.Settings) > 0 {
		if rec.Settings == nil {
			rec.Settings = make(map[string]string)
		}
		for k, v := range in.Settings {
			rec.Settings[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if pid := strings.TrimSpace(in.ProjectID); pid != "" {
		if rec.ProjectOverrides == nil {
			rec.ProjectOverrides = make(map[string]kongrpc.ExtensionProjectOverride)
		}
		if in.ClearProject {
			delete(rec.ProjectOverrides, pid)
		} else if in.ProjectOverride != nil {
			rec.ProjectOverrides[pid] = *in.ProjectOverride
		}
	}
	rec.UpdatedAt = time.Now().UTC()
	if rec.Enabled && mf != nil {
		_ = m.materializeExtensionRuntimeLocked(id, rec, *mf)
	}
	m.index.Items[id] = rec
	_ = m.rebuildClaudeViewsLocked()
	if err := m.saveIndexLocked(); err != nil {
		m.mu.Unlock()
		return kongrpc.ExtensionStatusInfo{}, err
	}
	info := m.statusInfoLocked(id, rec, nodeOK, nodeVer)
	m.mu.Unlock()

	m.notifyChanged(true)
	return info, nil
}

// Uninstall performs the strict 5-step zero-residue teardown:
// fence traffic -> unmount shims/skills/views -> stop Hub & watcher PGIDs -> wipe bundle (+ data on purge).
func (m *ExtensionManager) Uninstall(ctx context.Context, in kongrpc.PluginUninstallInput) (kongrpc.PluginUninstallOutput, error) {
	if err := m.nodeProbe.lifecycleMu.LockContext(ctx); err != nil {
		return kongrpc.PluginUninstallOutput{}, err
	}
	defer m.nodeProbe.lifecycleMu.Unlock()
	id := strings.TrimSpace(in.ID)
	m.mu.Lock()
	rec, ok := m.index.Items[id]
	if !ok {
		m.mu.Unlock()
		return kongrpc.PluginUninstallOutput{}, fmt.Errorf("extension %q is not installed", id)
	}
	mf := m.manifests[id]
	rec.Enabled = false
	rec.State = kongrpc.ExtStateDeactivating
	m.index.Items[id] = rec
	if id == "artideck" {
		m.refreshArtideckLANLocked()
	}
	m.refreshActiveFlagLocked()
	m.removePluginShimsLocked(id, mf)
	_ = m.rebuildClaudeViewsLocked()
	m.mu.Unlock()

	// Revoke all active view tickets for this plugin immediately.
	m.revokeViewTicketsForPlugin(id)

	stopped, _ := m.stopExtensionProcesses(ctx, id, mf)

	// Remove bundle installation directory.
	_ = os.RemoveAll(filepath.Join(m.cfg.ExtensionsDir(), id))
	// Remove temporary runtime socket directory.
	_ = os.RemoveAll(m.pluginRuntimeSocketDir(id))

	purged := false
	if in.Purge {
		_ = os.RemoveAll(m.pluginDataDir(id))
		purged = true
	}

	m.mu.Lock()
	delete(m.index.Items, id)
	delete(m.manifests, id)
	delete(m.tracked, id)
	m.refreshActiveFlagLocked()
	_ = m.rebuildClaudeViewsLocked()
	// Remove __kong_ext_open if no bundle extensions remain installed.
	if len(m.index.Items) == 0 {
		_ = os.Remove(filepath.Join(m.cfg.StateDir, "bin", extOpenHelperName))
	}
	_ = m.saveIndexLocked()
	m.mu.Unlock()

	m.clearBootstrappedPlugin(id)
	m.notifyChanged(true)

	note := ""
	if mf != nil && mf.Hooks != nil && mf.Hooks.ProjectGitignore != nil {
		note = fmt.Sprintf("Project-local %s/ directories belong to your repositories and were left untouched.", mf.Hooks.ProjectGitignore.Dir)
	}
	return kongrpc.PluginUninstallOutput{
		ID:                id,
		Removed:           true,
		PurgedData:        purged,
		StoppedProcesses:  stopped,
		ProjectDotDirNote: note,
	}, nil
}

// ShutdownAll terminates all managed extension daemons and comment watchers on kongd exit.
func (m *ExtensionManager) ShutdownAll(ctx context.Context) {
	if m == nil {
		return
	}
	m.extensionSocketTransport.CloseIdleConnections()
	m.mu.Lock()
	m.artideck.lan.closed = true
	m.closeArtideckLANLocked()
	ids := make([]string, 0, len(m.index.Items))
	mfs := make(map[string]*kongrpc.ExtensionManifest, len(m.manifests))
	for id := range m.index.Items {
		ids = append(ids, id)
		mfs[id] = m.manifests[id]
	}
	m.mu.Unlock()

	for _, id := range ids {
		_, _ = m.stopExtensionProcesses(ctx, id, mfs[id])
	}
}

func (m *ExtensionManager) stopExtensionProcesses(ctx context.Context, id string, mf *kongrpc.ExtensionManifest) (int, error) {
	return m.stopExtensionProcessesMode(ctx, id, mf, false)
}
