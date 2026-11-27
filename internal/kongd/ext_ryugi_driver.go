//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/agentsvc"
)

// ryugiRuntimeState encapsulates Ryugi-specific concurrency locks, update status,
// and in-process Hub socket watchers so ExtensionManager stays clean and readable.
type ryugiRuntimeState struct {
	useMu          sync.RWMutex
	previewMu      sync.Mutex
	manualUpdate   atomic.Bool
	forceUpdate    atomic.Bool
	waitingForIdle atomic.Bool
	updateState    string // guarded by ExtensionManager.mu
	updateError    string // guarded by ExtensionManager.mu
	watch          *ryugiWatchHub
}

type ryugiExtensionDriver struct {
	mgr               *ExtensionManager
	cloudStartMu      sync.Mutex
	cloudStartAttempt map[string]time.Time
}

func newRyugiExtensionDriver(mgr *ExtensionManager) *ryugiExtensionDriver {
	return &ryugiExtensionDriver{
		mgr:               mgr,
		cloudStartAttempt: make(map[string]time.Time),
	}
}

func (d *ryugiExtensionDriver) ID() string { return "ryugi" }

func (d *ryugiExtensionDriver) AgentEnv(rec ExtensionRecord) map[string]string {
	if !rec.Enabled || rec.State != ExtStateActive {
		return nil
	}
	dataDir := d.mgr.pluginDataDir("ryugi")
	rtDir := d.mgr.pluginRuntimeSocketDir("ryugi")
	return map[string]string{
		"RYUGI_SERVER_HOME":     filepath.Join(dataDir, "server"),
		"RYUGI_RUNTIME_DIR":     rtDir,
		"RYUGI_HOSTS_CONFIG":    filepath.Join(dataDir, "hosts.json"),
		"RYUGI_HOOK_BIN":        filepath.Join(d.mgr.cfg.StateDir, "bin", extRyugiHookHelperName),
		"RYUGI_NO_UPDATE_CHECK": "1",
		"AI_AGENT":              "Kong",
	}
}

func (d *ryugiExtensionDriver) OnReconcile(curDir string, rec *ExtensionRecord, mf *ExtensionManifest) bool {
	mutated := upgradeLegacyRyugiArtifactsProfile(curDir, mf)
	if ryugiBundleRuntimeVersion(curDir) == "" && rec.CurrentVersion != "" {
		_ = d.mgr.pinLegacyRyugi(*rec)
	}
	wrapperPath := filepath.Join(curDir, "kong", "ryugi-wrapper.sh")
	if existing, err := os.ReadFile(wrapperPath); err == nil &&
		strings.HasPrefix(string(existing), "#!/bin/sh\n# Kong Official Integration Wrapper for Ryugi") {
		want := RenderRyugiWrapperScript()
		if string(existing) != want {
			_ = atomicWriteFile(wrapperPath, []byte(want), 0755)
		}
	}
	rec.RuntimeVersion = ryugiBundleRuntimeVersion(curDir)
	d.mgr.reapLegacyRyugiWatchWorkers()
	return mutated
}

func (d *ryugiExtensionDriver) OnBeforeTurn(_ context.Context, rec ExtensionRecord, _ ExtensionManifest, bundleDir, projRoot string, in agentsvc.ExtensionBeforeTurnInput) {
	if projRoot == "" {
		return
	}
	ownedRefs := d.mgr.sessionArtifactRefs(in.SessionID, "ryugi")
	// Upstream hooks/session-start starts the local Hub silently when a project has
	// published cloud docs (.ryugi/config.json) so cloud comments can reach the session.
	if slices.Contains(rec.GrantedPermissions, ExtPermServiceLocalHTTP) &&
		fileExists(filepath.Join(projRoot, ".ryugi", "config.json")) &&
		!fileExists(filepath.Join(projRoot, ".ryugi", "artifacts", ".state", "server-info")) {
		d.maybeStartCloudProject(projRoot, bundleDir, rec, in.SessionID)
	}
	// Report turn start to an already-active Ryugi Hub for sessions owning artifacts (0 subprocesses).
	if len(ownedRefs) > 0 &&
		slices.Contains(rec.GrantedPermissions, ExtPermHookObserveSteps) &&
		fileExists(filepath.Join(projRoot, ".ryugi", "artifacts", ".state", "server-info")) {
		go d.mgr.postRyugiAgentEvent(projRoot, map[string]any{
			"host":    "kong",
			"session": in.SessionID,
			"event":   "UserPromptSubmit",
			"at":      time.Now().UnixMilli(),
		})
	}
}

func (d *ryugiExtensionDriver) ShouldRunBeforeTurnHook(projRoot, bundleDir, sessionID string) bool {
	ownedRefs := d.mgr.sessionArtifactRefs(sessionID, "ryugi")
	return hasRyugiSelectionOrOwnedReminders(projRoot, bundleDir, ownedRefs)
}

func (d *ryugiExtensionDriver) FilterBeforeTurnOutput(outText, projRoot, _, sessionID string) string {
	ownedRefs := d.mgr.sessionArtifactRefs(sessionID, "ryugi")
	return filterRyugiSelectionContextForSession(outText, projRoot, ownedRefs)
}

func (d *ryugiExtensionDriver) RewriteOutputText(text, bundleDir string) string {
	return rewriteRyugiLauncherCommand(text, bundleDir)
}

func (d *ryugiExtensionDriver) OnStepObserved(rec ExtensionRecord, projRoot string, in agentsvc.ExtensionStepInput) {
	if !slices.Contains(rec.GrantedPermissions, ExtPermHookObserveSteps) {
		return
	}
	if len(in.Step.Changes) == 0 && len(d.mgr.sessionArtifactRefs(in.SessionID, "ryugi")) == 0 {
		return
	}
	var files []string
	for _, ch := range in.Step.Changes {
		if p := strings.TrimSpace(ch.Path); p != "" {
			if !filepath.IsAbs(p) {
				p = filepath.Join(projRoot, p)
			}
			files = append(files, p)
		}
	}
	go d.mgr.postRyugiAgentEvent(projRoot, map[string]any{
		"host":    "kong",
		"session": in.SessionID,
		"event":   "PostToolUse",
		"tool":    in.Step.ToolName,
		"files":   files,
		"at":      time.Now().UnixMilli(),
	})
}

func (d *ryugiExtensionDriver) OnApprovalRequest(_ ExtensionRecord, projRoot string, in agentsvc.ExtensionApprovalInput) {
	if len(d.mgr.sessionArtifactRefs(in.SessionID, "ryugi")) == 0 {
		return
	}
	go d.mgr.postRyugiAgentEvent(projRoot, map[string]any{
		"host":    "kong",
		"session": in.SessionID,
		"event":   "PermissionRequest",
		"tool":    in.Request.ToolName,
		"at":      time.Now().UnixMilli(),
	})
}

func (d *ryugiExtensionDriver) OnTurnSettled(_ ExtensionRecord, mf *ExtensionManifest, projRoot string, in agentsvc.ExtensionSettledInput) {
	if mf == nil || len(d.mgr.sessionArtifactRefs(in.SessionID, "ryugi")) == 0 {
		return
	}
	infoFile := filepath.Join(projRoot, ".ryugi", "artifacts", ".state", "server-info")
	if !fileExists(infoFile) {
		return
	}
	turnEvent := "Stop"
	if strings.EqualFold(strings.TrimSpace(in.Outcome.Status), "interrupted") {
		turnEvent = "Interrupt"
	}
	go func() {
		release := d.mgr.acquirePluginUseRLock("ryugi")
		defer release()
		d.mgr.postRyugiAgentEvent(projRoot, map[string]any{
			"host":    "kong",
			"session": in.SessionID,
			"event":   turnEvent,
			"at":      time.Now().UnixMilli(),
		})
		d.mgr.postRyugiEndpoint(projRoot, "/api/cloud/flush", map[string]any{})
	}()
}

func (d *ryugiExtensionDriver) maybeStartCloudProject(projRoot, bundleDir string, rec ExtensionRecord, sessionID string) {
	cleanRoot := filepath.Clean(strings.TrimSpace(projRoot))
	if cleanRoot == "" || cleanRoot == "." {
		return
	}
	hookBin := filepath.Join(bundleDir, filepath.FromSlash(ryugiNativeHookPath))
	if st, err := os.Stat(hookBin); err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
		return
	}
	now := time.Now()
	d.cloudStartMu.Lock()
	if d.cloudStartAttempt == nil {
		d.cloudStartAttempt = make(map[string]time.Time)
	}
	if last, ok := d.cloudStartAttempt[cleanRoot]; ok && now.Sub(last) < 60*time.Second {
		d.cloudStartMu.Unlock()
		return
	}
	d.cloudStartAttempt[cleanRoot] = now
	d.cloudStartMu.Unlock()

	go func() {
		release := d.mgr.acquirePluginUseRLock("ryugi")
		defer release()
		if !d.mgr.hasActive.Load() || fileExists(filepath.Join(cleanRoot, ".ryugi", "artifacts", ".state", "server-info")) {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		nodeBin, _, _ := d.mgr.ProbeNodeRuntime(ctx)
		cmd := exec.CommandContext(ctx, hookBin, "start", cleanRoot)
		hideCmdWindow(cmd)
		cmd.Dir = cleanRoot
		openMode := rec.EffectiveSetting("", "open_mode", "timeline_card_only")
		env := d.mgr.isolatedExtensionEnv("ryugi", bundleDir, nodeBin, sessionID, cleanRoot, openMode)
		env = append(env, "RYUGI_PLUGIN_ROOT="+bundleDir)
		cmd.Env = env
		_ = cmd.Run()
	}()
}

func hasRyugiSelectionOrOwnedReminders(projRoot, bundleDir string, ownedRefs []string) bool {
	if len(ownedRefs) > 0 || projRoot == "" {
		return true
	}
	// Synthetic test bundles without upstream Ryugi modules may use custom hook scripts.
	if bundleDir != "" && !fileExists(filepath.Join(bundleDir, "skills", "artifacts", "app", "comment-threads.cjs")) &&
		!fileExists(filepath.Join(bundleDir, ryugiNativeHookPath)) {
		return true
	}
	stateRoot := filepath.Join(projRoot, ".ryugi", "artifacts", ".state")
	if fileExists(filepath.Join(stateRoot, "auto-publish.json")) {
		return true
	}
	typeEntries, err := os.ReadDir(stateRoot)
	if err != nil {
		return false
	}
	for _, te := range typeEntries {
		if !te.IsDir() || te.Name() == "agent-review" {
			continue
		}
		subDir := filepath.Join(stateRoot, te.Name())
		idEntries, sErr := os.ReadDir(subDir)
		if sErr != nil {
			continue
		}
		for _, ie := range idEntries {
			if ie.IsDir() && fileExists(filepath.Join(subDir, ie.Name(), "selection.json")) {
				return true
			}
		}
	}
	return false
}

// filterRyugiSelectionContextForSession retains active canvas/document selections and
// auto-publish notices, while scoping unread comment reminders strictly to artifacts
// created or opened by this session so unrelated sessions never receive cross-session spam.
func filterRyugiSelectionContextForSession(text, projRoot string, ownedRefs []string) string {
	owned := make(map[string]struct{}, len(ownedRefs))
	for _, ref := range ownedRefs {
		if r := strings.TrimSpace(ref); r != "" {
			owned[r] = struct{}{}
		}
	}
	sections := strings.Split(strings.TrimSpace(text), "\n\n")
	var kept []string
	for _, rawSec := range sections {
		sec := strings.TrimSpace(rawSec)
		if sec == "" {
			continue
		}
		if strings.HasPrefix(sec, "Unread comment evidence: ") {
			if filtered := filterUnreadArtifactReminder(sec, projRoot, owned); filtered != "" {
				kept = append(kept, filtered)
			}
			continue
		}
		if strings.HasPrefix(sec, "Unread local preview comments: ") {
			if filtered := filterUnreadPreviewReminder(sec, projRoot, owned); filtered != "" {
				kept = append(kept, filtered)
			}
			continue
		}
		kept = append(kept, sec)
	}
	return strings.Join(kept, "\n\n")
}

func filterUnreadArtifactReminder(sec, projRoot string, owned map[string]struct{}) string {
	if len(owned) == 0 {
		return ""
	}
	firstLine, _, _ := strings.Cut(sec, "\n")
	body := strings.TrimSuffix(strings.TrimPrefix(firstLine, "Unread comment evidence: "), ".")
	parts := strings.Split(body, ", ")
	var matched []string
	var matchedRefs []string
	types := make(map[string]struct{})
	for _, part := range parts {
		ref, _, ok := strings.Cut(strings.TrimSpace(part), " (")
		if !ok {
			continue
		}
		if _, has := owned[ref]; has {
			matched = append(matched, strings.TrimSpace(part))
			matchedRefs = append(matchedRefs, ref)
			if kind, _, hasSlash := strings.Cut(ref, "/"); hasSlash {
				types[kind] = struct{}{}
			}
		}
	}
	if len(matched) == 0 {
		return ""
	}
	target := "<type>/<id>"
	if len(matchedRefs) == 1 {
		target = matchedRefs[0]
	} else if len(types) == 1 {
		for k := range types {
			target = k + "/<id>"
		}
	}
	return fmt.Sprintf(
		"Unread comment evidence: %s.\nList them with `ryugi comment list --section threads --detail --format brief --project-dir %q --artifact %s`.",
		strings.Join(matched, ", "),
		projRoot,
		target,
	)
}

func filterUnreadPreviewReminder(sec, projRoot string, owned map[string]struct{}) string {
	if len(owned) == 0 {
		return ""
	}
	firstLine, _, _ := strings.Cut(sec, "\n")
	body := strings.TrimSuffix(strings.TrimPrefix(firstLine, "Unread local preview comments: "), ".")
	parts := strings.Split(body, ", ")
	var matched []string
	var matchedIDs []string
	for _, part := range parts {
		id, _, ok := strings.Cut(strings.TrimSpace(part), " (")
		if !ok {
			continue
		}
		if _, has := owned["preview/"+id]; has {
			matched = append(matched, strings.TrimSpace(part))
			matchedIDs = append(matchedIDs, id)
		}
	}
	if len(matched) == 0 {
		return ""
	}
	idArg := ""
	if len(matchedIDs) == 1 {
		idArg = " --id " + matchedIDs[0]
	}
	return fmt.Sprintf(
		"Unread local preview comments: %s.\nList them with `ryugi preview comments%s --project-dir %q`.",
		strings.Join(matched, ", "),
		idArg,
		projRoot,
	)
}

func rewriteRyugiLauncherCommand(text, bundleDir string) string {
	if text == "" || strings.TrimSpace(bundleDir) == "" {
		return text
	}
	rel := filepath.Join("skills", "artifacts", "app", "ryugi.cjs")
	seen := map[string]struct{}{}
	var candidates []string
	addCandidate := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		p := filepath.Join(dir, rel)
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		candidates = append(candidates, p)
	}
	addCandidate(bundleDir)
	if linkTarget, err := os.Readlink(bundleDir); err == nil && linkTarget != "" {
		if !filepath.IsAbs(linkTarget) {
			linkTarget = filepath.Join(filepath.Dir(bundleDir), linkTarget)
		}
		addCandidate(filepath.Clean(linkTarget))
	}
	if resolved, err := filepath.EvalSymlinks(bundleDir); err == nil && resolved != "" {
		addCandidate(resolved)
		if strings.HasPrefix(resolved, "/private/") {
			addCandidate(strings.TrimPrefix(resolved, "/private"))
		}
	}
	for _, launcher := range candidates {
		text = strings.ReplaceAll(text, fmt.Sprintf(`node "%s"`, launcher), "ryugi")
		text = strings.ReplaceAll(text, fmt.Sprintf(`node '%s'`, launcher), "ryugi")
	}
	return text
}

type ryugiServerInfo struct {
	URL      string `json:"url"`
	BoardURL string `json:"boardUrl"`
	Port     int    `json:"port"`
	Board    int    `json:"boardPort"`
	PID      int    `json:"pid"`
}

func parseRyugiServerInfoFile(path string) (hubURL *url.URL, boardURL *url.URL, key string, pid int, err error) {
	st, stErr := os.Lstat(path)
	if stErr != nil || !st.Mode().IsRegular() {
		return nil, nil, "", 0, errors.New("ryugi server-info not found or inactive")
	}
	var info ryugiServerInfo
	raw, rErr := os.ReadFile(path)
	if rErr != nil || json.Unmarshal(raw, &info) != nil || strings.TrimSpace(info.URL) == "" {
		return nil, nil, "", 0, errors.New("ryugi server-info invalid")
	}
	u, uErr := url.Parse(strings.TrimSpace(info.URL))
	if uErr != nil || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		return nil, nil, "", 0, errors.New("ryugi server-info host must be loopback")
	}
	key = u.Query().Get("key")
	var bu *url.URL
	if strings.TrimSpace(info.BoardURL) != "" {
		bu, _ = url.Parse(strings.TrimSpace(info.BoardURL))
	}
	if bu == nil {
		p, _ := strconv.Atoi(u.Port())
		boardPort := info.Board
		if boardPort <= 0 && p >= 27319 {
			boardPort = p + 10
		}
		if boardPort > 0 {
			bu, _ = url.Parse(fmt.Sprintf("http://127.0.0.1:%d", boardPort))
		}
	}
	return u, bu, key, info.PID, nil
}

func ryugiManagedProjectDirs(serverDir string) []string {
	raw, err := os.ReadFile(filepath.Join(serverDir, "projects.json"))
	if err != nil {
		return nil
	}
	var doc struct {
		Projects []struct {
			Dir string `json:"dir"`
		} `json:"projects"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	var dirs []string
	for _, project := range doc.Projects {
		if strings.TrimSpace(project.Dir) != "" {
			dirs = append(dirs, project.Dir)
		}
	}
	return dirs
}

func ryugiManagedProjectRegistered(serverDir, projectRoot string) bool {
	want := strings.TrimSpace(projectRoot)
	if want == "" {
		return true
	}
	wantClean := filepath.Clean(want)
	wantReal, _ := filepath.EvalSymlinks(wantClean)
	for _, dir := range ryugiManagedProjectDirs(serverDir) {
		gotClean := filepath.Clean(dir)
		if gotClean == wantClean {
			return true
		}
		if wantReal != "" {
			if gotReal, err := filepath.EvalSymlinks(gotClean); err == nil && gotReal == wantReal {
				return true
			}
		}
	}
	return false
}

// readRyugiServerInfo prefers Kong's own managed Ryugi Hub (under RYUGI_SERVER_HOME)
// when it is alive and owns projectRoot, preventing external Ryugi CLIs of a different
// version from overwriting <projectRoot>/.ryugi/artifacts/.state/server-info mid-session.
func (m *ExtensionManager) readRyugiServerInfo(projectRoot string) (hubURL *url.URL, boardURL *url.URL, key string, err error) {
	if m != nil {
		serverDir := filepath.Join(m.pluginDataDir("ryugi"), "server")
		if hu, bu, k, pid, mErr := parseRyugiServerInfoFile(filepath.Join(serverDir, "server-info")); mErr == nil &&
			pid > 0 && isPIDAlive(pid) && ryugiManagedProjectRegistered(serverDir, projectRoot) {
			return hu, bu, k, nil
		}
	}
	return readRyugiServerInfoVerified(projectRoot)
}

func readRyugiServerInfoVerified(projectRoot string) (hubURL *url.URL, boardURL *url.URL, key string, err error) {
	if strings.TrimSpace(projectRoot) != "" {
		if hu, bu, k, _, pErr := parseRyugiServerInfoFile(filepath.Join(projectRoot, ".ryugi", "artifacts", ".state", "server-info")); pErr == nil {
			return hu, bu, k, nil
		}
	}
	return nil, nil, "", errors.New("ryugi server-info not found or inactive")
}

func (m *ExtensionManager) resolveRyugiPreview(in PluginIssueViewTicketInput, allowUnregistered bool) (agentsvc.Session, agentsvc.Project, string, bool) {
	sessionID := strings.TrimSpace(in.SessionID)
	projectRoot := strings.TrimSpace(in.ProjectRoot)
	if m.agent != nil {
		if sessionID == "" {
			if !allowUnregistered && projectRoot != "" {
				for _, project := range m.agent.Index().Projects {
					if filepath.Clean(project.RootPath) == filepath.Clean(projectRoot) {
						return agentsvc.Session{}, project, project.RootPath, true
					}
				}
			}
		} else if session, project, found := m.agent.FindSessionAny(sessionID); found {
			worktree := session.WorktreePath
			switch {
			case worktree != "" && (projectRoot == "" || filepath.Clean(projectRoot) == filepath.Clean(worktree)):
				return session, project, worktree, true
			case projectRoot == "" || filepath.Clean(projectRoot) == filepath.Clean(project.RootPath):
				if worktree != "" {
					if (ryugiArtifactExists(worktree, in.Subpath) || agentsvc.ResolveRyugiReviewRef(worktree, in.Subpath) != "") &&
						!(ryugiArtifactExists(project.RootPath, in.Subpath) || agentsvc.ResolveRyugiReviewRef(project.RootPath, in.Subpath) != "") {
						return session, project, worktree, true
					}
					if _, _, _, err := m.readRyugiServerInfo(project.RootPath); err != nil {
						if _, _, _, err := m.readRyugiServerInfo(worktree); err == nil {
							return session, project, worktree, true
						}
					}
				}
				return session, project, project.RootPath, true
			}
		}
	}
	return agentsvc.Session{}, agentsvc.Project{}, projectRoot, allowUnregistered
}

func ryugiArtifactExists(projectRoot, subpath string) bool {
	subpath = strings.Trim(strings.TrimSpace(subpath), "/")
	if strings.Count(subpath, "/") != 1 || !fs.ValidPath(subpath) || !filepath.IsLocal(filepath.FromSlash(subpath)) {
		return false
	}
	info, err := os.Stat(filepath.Join(projectRoot, ".ryugi", "artifacts", filepath.FromSlash(subpath)))
	return err == nil && info.IsDir()
}

func (m *ExtensionManager) prepareRyugiPreview(ctx context.Context, session agentsvc.Session, project agentsvc.Project, projectRoot, subpath string) error {
	release := m.acquirePluginUseRLock("ryugi")
	defer release()
	m.mu.RLock()
	rec := m.index.Items["ryugi"]
	m.mu.RUnlock()
	if !rec.EffectiveEnabledForProject(project.ID) ||
		!slices.Contains(rec.GrantedPermissions, ExtPermServiceLocalHTTP) ||
		!slices.Contains(rec.GrantedPermissions, ExtPermFSProjectDotDirPfx+".ryugi") {
		return nil
	}
	m.ryugi.previewMu.Lock()
	defer m.ryugi.previewMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if !m.ryugiPreviewRunning(ctx, projectRoot) {
		node, _, available := m.ProbeNodeRuntime(ctx)
		if !available {
			return errors.New("Node.js is unavailable for the Ryugi preview")
		}
		bundleDir := m.currentBundleDir("ryugi")
		appDir := filepath.Join(bundleDir, "skills", "artifacts", "app")
		if !fileExists(filepath.Join(appDir, "cli.cjs")) && !slices.Contains(rec.GrantedPermissions, ExtPermNetworkNPMRegistry) {
			return errors.New("the Ryugi launcher requires permission to access the npm registry")
		}
		launcher := filepath.Join(appDir, "ryugi.cjs")
		cmd := exec.CommandContext(ctx, node, launcher, "start", "--background", "--no-open")
		hideCmdWindow(cmd)
		cmd.Dir = projectRoot
		cmd.Env = m.isolatedExtensionEnv("ryugi", bundleDir, node, session.ID, projectRoot, "timeline_card_only")
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("restore Ryugi preview: %w", err)
		}
		if !m.ryugiPreviewRunning(ctx, projectRoot) {
			return errors.New("the Ryugi preview did not become available")
		}
	}
	if session.ArchivedAt == nil && session.Status != "archived" {
		if slices.Contains(rec.GrantedPermissions, ExtPermSessionReviewWake) {
			if artifact := agentsvc.ResolveRyugiReviewRef(projectRoot, subpath); artifact != "" {
				if err := m.subscribeRyugiReview(ctx, session.ID, projectRoot, artifact); err != nil {
					return err
				}
			}
			m.EnsureSessionMonitors(session.ID, project.ID, projectRoot)
		}
	}
	return nil
}

func (m *ExtensionManager) ryugiPreviewRunning(ctx context.Context, projectRoot string) bool {
	hub, _, _, err := m.readRyugiServerInfo(projectRoot)
	if err != nil {
		return false
	}
	statusURL := hub.ResolveReference(&url.URL{Path: "/api/status", RawQuery: hub.RawQuery})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, statusURL.String(), nil)
	if err != nil {
		return false
	}
	client := *m.rtHooks.httpObserveCl
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var status struct {
		PID int `json:"pid"`
	}
	return res.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&status) == nil && status.PID > 0
}

func (m *ExtensionManager) subscribeRyugiReview(ctx context.Context, sid, projectRoot, artifact string) error {
	hub, _, key, err := m.readRyugiServerInfo(projectRoot)
	if err != nil {
		return err
	}
	target := url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", hub.Port()), Path: "/api/agent/subscribe"}
	target.RawQuery = url.Values{"key": {key}}.Encode()
	body, _ := json.Marshal(map[string]string{
		"host": "kong", "session": sid, "project": projectRoot, "artifact": artifact,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Ryugi-Project", url.QueryEscape(projectRoot))
	client := *m.rtHooks.httpObserveCl
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("subscribe to Ryugi review: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("subscribe to Ryugi review: HTTP %d", res.StatusCode)
	}
	var receipt struct {
		Subscribed bool `json:"subscribed"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&receipt); err != nil || !receipt.Subscribed {
		return errors.New("Ryugi did not confirm the review subscription")
	}
	return nil
}

func (m *ExtensionManager) postRyugiAgentEvent(projectRoot string, payload map[string]any) {
	m.postRyugiEndpoint(projectRoot, "/api/agent-event", payload)
}

func (m *ExtensionManager) postRyugiEndpoint(projectRoot, endpointPath string, payload map[string]any) {
	u, _, key, err := m.readRyugiServerInfo(projectRoot)
	if err != nil || u == nil {
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	target := fmt.Sprintf("http://127.0.0.1:%s%s?key=%s", u.Port(), endpointPath, url.QueryEscape(key))
	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Ryugi-Project", url.QueryEscape(projectRoot))
	resp, err := m.rtHooks.httpObserveCl.Do(req)
	if err == nil && resp != nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}
