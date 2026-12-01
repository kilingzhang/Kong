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

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

// artideckRuntimeState encapsulates Artideck-specific concurrency locks, update status,
// and in-process Hub socket watchers so ExtensionManager stays clean and readable.
type artideckRuntimeState struct {
	useMu          sync.RWMutex
	previewMu      sync.Mutex
	manualUpdate   atomic.Bool
	forceUpdate    atomic.Bool
	waitingForIdle atomic.Bool
	updateState         string // guarded by ExtensionManager.mu
	updatePhase         string // guarded by ExtensionManager.mu
	updateTargetVersion string // guarded by ExtensionManager.mu
	updateError         string // guarded by ExtensionManager.mu
	watch          *artideckWatchHub
	lan            artideckLANState
}

type artideckExtensionDriver struct {
	mgr               *ExtensionManager
	cloudStartMu      sync.Mutex
	cloudStartAttempt map[string]time.Time
}

func newArtideckExtensionDriver(mgr *ExtensionManager) *artideckExtensionDriver {
	return &artideckExtensionDriver{
		mgr:               mgr,
		cloudStartAttempt: make(map[string]time.Time),
	}
}

func (d *artideckExtensionDriver) ID() string { return "artideck" }

func (d *artideckExtensionDriver) AgentEnv(rec kongrpc.ExtensionRecord) map[string]string {
	if !rec.Enabled || rec.State != kongrpc.ExtStateActive {
		return nil
	}
	dataDir := d.mgr.pluginDataDir("artideck")
	rtDir := d.mgr.pluginRuntimeSocketDir("artideck")
	env := map[string]string{
		"RYUGI_SERVER_HOME":     filepath.Join(dataDir, "server"),
		"RYUGI_RUNTIME_DIR":     rtDir,
		"RYUGI_HOSTS_CONFIG":    filepath.Join(dataDir, "hosts.json"),
		"RYUGI_HOOK_BIN":        filepath.Join(d.mgr.cfg.StateDir, "bin", extArtideckHookHelperName),
		"RYUGI_NO_UPDATE_CHECK": "1",
		"AI_AGENT":              "Kong",
	}
	if daemon := artideckDaemonBin(d.mgr.currentBundleDir(rec.ID)); daemon != "" {
		env["RYUGI_DAEMON_BIN"] = daemon
	}
	return env
}

func (d *artideckExtensionDriver) OnReconcile(curDir string, rec *kongrpc.ExtensionRecord, mf *kongrpc.ExtensionManifest) bool {
	mutated := upgradeLegacyArtideckArtifactsProfile(curDir, mf)
	if artideckBundleRuntimeVersion(curDir) == "" && rec.CurrentVersion != "" {
		_ = d.mgr.pinLegacyArtideck(*rec)
	}
	wrapperPath := filepath.Join(curDir, "kong", "artideck-wrapper.sh")
	legacyWrapperPath := filepath.Join(curDir, "kong", "ryugi-wrapper.sh")
	want := RenderArtideckWrapperScript()
	if existing, err := os.ReadFile(wrapperPath); err == nil {
		if strings.HasPrefix(string(existing), "#!/bin/sh\n# Kong Official Integration Wrapper for Artideck") ||
			strings.HasPrefix(string(existing), "#!/bin/sh\n# Kong Official Integration Wrapper for Ryugi") {
			if string(existing) != want {
				_ = atomicWriteFile(wrapperPath, []byte(want), 0755)
			}
		}
	} else if legacy, err := os.ReadFile(legacyWrapperPath); err == nil &&
		strings.HasPrefix(string(legacy), "#!/bin/sh\n# Kong Official Integration Wrapper for Ryugi") {
		_ = atomicWriteFile(wrapperPath, []byte(want), 0755)
	}
	_ = os.Remove(legacyWrapperPath)
	rec.RuntimeVersion = artideckBundleRuntimeVersion(curDir)
	d.mgr.reapLegacyArtideckWatchWorkers()
	return mutated
}

func (d *artideckExtensionDriver) OnBeforeTurn(_ context.Context, rec kongrpc.ExtensionRecord, _ kongrpc.ExtensionManifest, bundleDir, projRoot string, in agentsvc.ExtensionBeforeTurnInput) {
	if projRoot == "" {
		return
	}
	ownedRefs := d.mgr.sessionArtifactRefs(in.SessionID, "artideck")
	dotDir := filepath.Join(projRoot, pathfmt.ArtideckWorkspaceDotDir(projRoot))
	serverInfo := filepath.Join(dotDir, "artifacts", ".state", "server-info")
	// Start the Hub for published documents so cloud comments reach the session.
	if slices.Contains(rec.GrantedPermissions, kongrpc.ExtPermServiceLocalHTTP) &&
		fileExists(filepath.Join(dotDir, "config.json")) &&
		!fileExists(serverInfo) {
		d.maybeStartCloudProject(projRoot, bundleDir, rec, in.SessionID)
	}
	// Report turn start to an already-active Artideck Hub for sessions owning artifacts (0 subprocesses).
	if len(ownedRefs) > 0 &&
		slices.Contains(rec.GrantedPermissions, kongrpc.ExtPermHookObserveSteps) &&
		fileExists(serverInfo) {
		go d.mgr.postArtideckAgentEvent(projRoot, map[string]any{
			"host":    "kong",
			"session": in.SessionID,
			"event":   "UserPromptSubmit",
			"at":      time.Now().UnixMilli(),
		})
	}
}

func (d *artideckExtensionDriver) ShouldRunBeforeTurnHook(projRoot, bundleDir, sessionID string) bool {
	ownedRefs := d.mgr.sessionArtifactRefs(sessionID, "artideck")
	return hasArtideckSelectionOrOwnedReminders(projRoot, bundleDir, ownedRefs)
}

func (d *artideckExtensionDriver) FilterBeforeTurnOutput(outText, projRoot, _, sessionID string) string {
	ownedRefs := d.mgr.sessionArtifactRefs(sessionID, "artideck")
	return filterArtideckSelectionContextForSession(outText, projRoot, ownedRefs)
}

func (d *artideckExtensionDriver) RewriteOutputText(text, bundleDir string) string {
	return rewriteArtideckLauncherCommand(text, bundleDir)
}

func (d *artideckExtensionDriver) OnStepObserved(rec kongrpc.ExtensionRecord, projRoot string, in agentsvc.ExtensionStepInput) {
	if !slices.Contains(rec.GrantedPermissions, kongrpc.ExtPermHookObserveSteps) {
		return
	}
	if len(in.Step.Changes) == 0 && len(d.mgr.sessionArtifactRefs(in.SessionID, "artideck")) == 0 {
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
	go d.mgr.postArtideckAgentEvent(projRoot, map[string]any{
		"host":    "kong",
		"session": in.SessionID,
		"event":   "PostToolUse",
		"tool":    in.Step.ToolName,
		"files":   files,
		"at":      time.Now().UnixMilli(),
	})
}

func (d *artideckExtensionDriver) OnApprovalRequest(_ kongrpc.ExtensionRecord, projRoot string, in agentsvc.ExtensionApprovalInput) {
	if len(d.mgr.sessionArtifactRefs(in.SessionID, "artideck")) == 0 {
		return
	}
	go d.mgr.postArtideckAgentEvent(projRoot, map[string]any{
		"host":    "kong",
		"session": in.SessionID,
		"event":   "PermissionRequest",
		"tool":    in.Request.ToolName,
		"at":      time.Now().UnixMilli(),
	})
}

func (d *artideckExtensionDriver) OnTurnSettled(_ kongrpc.ExtensionRecord, mf *kongrpc.ExtensionManifest, projRoot string, in agentsvc.ExtensionSettledInput) {
	if mf == nil || len(d.mgr.sessionArtifactRefs(in.SessionID, "artideck")) == 0 {
		return
	}
	if !fileExists(artideckProjectServerInfoPath(projRoot)) {
		return
	}
	turnEvent := "Stop"
	if strings.EqualFold(strings.TrimSpace(in.Outcome.Status), "interrupted") {
		turnEvent = "Interrupt"
	}
	go func() {
		release := d.mgr.acquirePluginUseRLock("artideck")
		defer release()
		d.mgr.postArtideckAgentEvent(projRoot, map[string]any{
			"host":    "kong",
			"session": in.SessionID,
			"event":   turnEvent,
			"at":      time.Now().UnixMilli(),
		})
		d.mgr.postArtideckEndpoint(projRoot, "/api/cloud/flush", map[string]any{})
	}()
}

func (d *artideckExtensionDriver) maybeStartCloudProject(projRoot, bundleDir string, rec kongrpc.ExtensionRecord, sessionID string) {
	cleanRoot := filepath.Clean(strings.TrimSpace(projRoot))
	if cleanRoot == "" || cleanRoot == "." {
		return
	}
	hookBin := filepath.Join(bundleDir, filepath.FromSlash(artideckNativeHookPath))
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
		release := d.mgr.acquirePluginUseRLock("artideck")
		defer release()
		if !d.mgr.hasActive.Load() || fileExists(artideckProjectServerInfoPath(cleanRoot)) {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		nodeBin, _, _ := d.mgr.ProbeNodeRuntime(ctx)
		cmd := exec.CommandContext(ctx, hookBin, "start", cleanRoot)
		daemonctl.HideCmdWindow(cmd)
		cmd.Dir = cleanRoot
		openMode := rec.EffectiveSetting("", "open_mode", "timeline_card_only")
		env := d.mgr.isolatedExtensionEnv("artideck", bundleDir, nodeBin, sessionID, cleanRoot, openMode)
		env = append(env, "RYUGI_PLUGIN_ROOT="+bundleDir)
		cmd.Env = env
		_ = cmd.Run()
	}()
}

func hasArtideckSelectionOrOwnedReminders(projRoot, bundleDir string, ownedRefs []string) bool {
	if len(ownedRefs) > 0 || projRoot == "" {
		return true
	}
	// Synthetic test bundles without upstream Artideck modules may use custom hook scripts.
	if bundleDir != "" && !fileExists(filepath.Join(bundleDir, "skills", "artifacts", "app", "comment-threads.cjs")) &&
		!fileExists(filepath.Join(bundleDir, artideckNativeHookPath)) {
		return true
	}
	stateRoot := filepath.Dir(artideckProjectServerInfoPath(projRoot))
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

// filterArtideckSelectionContextForSession retains active canvas/document selections and
// auto-publish notices, while scoping unread comment reminders strictly to artifacts
// created or opened by this session so unrelated sessions never receive cross-session spam.
func filterArtideckSelectionContextForSession(text, projRoot string, ownedRefs []string) string {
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
		"Unread comment evidence: %s.\nList them with `artideck comment list --section threads --detail --format brief --project-dir %q --artifact %s`.",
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
		"Unread local preview comments: %s.\nList them with `artideck preview comments%s --project-dir %q`.",
		strings.Join(matched, ", "),
		idArg,
		projRoot,
	)
}

func rewriteArtideckLauncherCommand(text, bundleDir string) string {
	if text == "" || strings.TrimSpace(bundleDir) == "" {
		return text
	}
	rels := []string{
		filepath.Join("skills", "artifacts", "app", "ryugi.cjs"),
		filepath.Join("skills", "artifacts", "app", "adeck.cjs"),
	}
	seen := map[string]struct{}{}
	var candidates []string
	addCandidate := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		for _, rel := range rels {
			p := filepath.Join(dir, rel)
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			candidates = append(candidates, p)
		}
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
		text = strings.ReplaceAll(text, fmt.Sprintf(`node "%s"`, launcher), "artideck")
		text = strings.ReplaceAll(text, fmt.Sprintf(`node '%s'`, launcher), "artideck")
	}
	return text
}

type artideckServerInfo struct {
	URL      string `json:"url"`
	BoardURL string `json:"boardUrl"`
	Port     int    `json:"port"`
	Board    int    `json:"boardPort"`
	PID      int    `json:"pid"`
}

func parseArtideckServerInfoFile(path string) (hubURL *url.URL, boardURL *url.URL, key string, pid int, err error) {
	st, stErr := os.Lstat(path)
	if stErr != nil || !st.Mode().IsRegular() {
		return nil, nil, "", 0, errors.New("artideck server-info not found or inactive")
	}
	var info artideckServerInfo
	raw, rErr := os.ReadFile(path)
	if rErr != nil || json.Unmarshal(raw, &info) != nil || strings.TrimSpace(info.URL) == "" {
		return nil, nil, "", 0, errors.New("artideck server-info invalid")
	}
	u, uErr := url.Parse(strings.TrimSpace(info.URL))
	if uErr != nil || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		return nil, nil, "", 0, errors.New("artideck server-info host must be loopback")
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

func artideckManagedProjectDirs(serverDir string) []string {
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

func artideckManagedProjectRegistered(serverDir, projectRoot string) bool {
	want := strings.TrimSpace(projectRoot)
	if want == "" {
		return true
	}
	wantClean := filepath.Clean(want)
	wantReal, _ := filepath.EvalSymlinks(wantClean)
	for _, dir := range artideckManagedProjectDirs(serverDir) {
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

// readArtideckServerInfo prefers Kong's own managed Artideck Hub (under RYUGI_SERVER_HOME)
// when it is alive and owns projectRoot, preventing external Artideck CLIs of a different
// version from overwriting the project's server-info file mid-session.
func (m *ExtensionManager) readArtideckServerInfo(projectRoot string) (hubURL *url.URL, boardURL *url.URL, key string, err error) {
	if m != nil {
		serverDir := filepath.Join(m.pluginDataDir("artideck"), "server")
		if hu, bu, k, pid, mErr := parseArtideckServerInfoFile(filepath.Join(serverDir, "server-info")); mErr == nil &&
			pid > 0 && isPIDAlive(pid) && artideckManagedProjectRegistered(serverDir, projectRoot) {
			return hu, bu, k, nil
		}
	}
	return readArtideckServerInfoVerified(projectRoot)
}

func artideckProjectServerInfoPath(projectRoot string) string {
	return filepath.Join(projectRoot, pathfmt.ArtideckWorkspaceDotDir(projectRoot), "artifacts", ".state", "server-info")
}

func readArtideckServerInfoVerified(projectRoot string) (hubURL *url.URL, boardURL *url.URL, key string, err error) {
	if strings.TrimSpace(projectRoot) != "" {
		if hu, bu, k, _, pErr := parseArtideckServerInfoFile(artideckProjectServerInfoPath(projectRoot)); pErr == nil {
			return hu, bu, k, nil
		}
	}
	return nil, nil, "", errors.New("artideck server-info not found or inactive")
}

// An owned preview can register its session for review events. A shared preview
// prepares the source project, but does not change who receives its reviews.
type artideckPreviewScope struct {
	root      string
	projectID string // empty for a ticket that needs no Hub preparation
	artifact  string // canonical Hub route, when the reference resolves
	owner     agentproto.Session
}

func (m *ExtensionManager) resolveArtideckPreview(in kongrpc.PluginIssueViewTicketInput, local bool) (artideckPreviewScope, bool) {
	requested := strings.TrimSpace(in.ProjectRoot)
	direct := artideckPreviewScope{root: requested}
	if m.agent == nil {
		return direct, local
	}
	sessionID := strings.TrimSpace(in.SessionID)
	if sessionID == "" {
		if !local && requested != "" {
			if project := m.registeredArtideckPreviewProject(requested); project.ID != "" {
				return artideckPreviewScope{root: project.RootPath}, true
			}
		}
		return direct, local
	}
	session, project, found := m.agent.FindSessionAny(sessionID)
	if !found {
		return direct, local
	}
	ref := strings.Trim(strings.TrimSpace(in.Subpath), "/")
	kind, _, _ := strings.Cut(ref, "/")
	isHubArtifact := (in.RouteKind == "" || strings.EqualFold(in.RouteKind, "hub")) &&
		(kind == "document" || kind == "artboard") && strings.Count(ref, "/") == 1 && fs.ValidPath(ref)
	canShare := local && isHubArtifact
	worktree := session.WorktreePath
	wantsWorktree := worktree != "" && (requested == "" || filepath.Clean(requested) == filepath.Clean(worktree))
	if !wantsWorktree && requested != "" && filepath.Clean(requested) != filepath.Clean(project.RootPath) {
		// The bridge sends back the ticket's root when it renews. Keep that
		// registered source even if another project now contains the same ref.
		if canShare {
			if source := m.registeredArtideckPreviewProject(requested); source.ID != "" {
				return artideckPreviewScope{
					root: source.RootPath, projectID: source.ID,
					artifact: agentsvc.ResolveArtideckReviewRef(source.RootPath, ref),
				}, true
			}
		}
		return direct, local
	}

	owned := artideckPreviewScope{root: project.RootPath, projectID: project.ID, owner: session}
	if canShare {
		primary, secondary := project.RootPath, worktree
		if wantsWorktree {
			primary, secondary = secondary, primary
		}
		for _, root := range []string{primary, secondary} {
			if root == "" {
				continue
			}
			if artifact := agentsvc.ResolveArtideckReviewRef(root, ref); artifact != "" {
				owned.root, owned.artifact = root, artifact
				return owned, true
			}
		}
		if source := m.findArtideckPreviewSource(project.ID, ref); source.projectID != "" {
			return source, true
		}
	}
	if wantsWorktree || worktree != "" && m.preferArtideckPreviewWorktree(project.RootPath, worktree, ref, canShare) {
		owned.root = worktree
	}
	if isHubArtifact && !canShare {
		owned.artifact = agentsvc.ResolveArtideckReviewRef(owned.root, ref)
	}
	return owned, true
}

func (m *ExtensionManager) registeredArtideckPreviewProject(root string) agentproto.Project {
	for _, project := range m.agent.Index().Projects {
		if filepath.Clean(project.RootPath) == filepath.Clean(root) {
			return project
		}
	}
	return agentproto.Project{}
}

func (m *ExtensionManager) findArtideckPreviewSource(viewerProjectID, ref string) artideckPreviewScope {
	var source artideckPreviewScope
	for _, project := range m.agent.Index().Projects {
		if project.ID == viewerProjectID {
			continue
		}
		artifact := agentsvc.ResolveArtideckReviewRef(project.RootPath, ref)
		if artifact == "" {
			continue
		}
		if source.projectID != "" {
			return artideckPreviewScope{} // The link does not distinguish the two projects.
		}
		source = artideckPreviewScope{root: project.RootPath, projectID: project.ID, artifact: artifact}
	}
	return source
}

func (m *ExtensionManager) preferArtideckPreviewWorktree(projectRoot, worktree, ref string, checkedArtifact bool) bool {
	if !checkedArtifact && artideckArtifactExists(worktree, ref) && !artideckArtifactExists(projectRoot, ref) {
		return true
	}
	if _, _, _, err := m.readArtideckServerInfo(projectRoot); err != nil {
		_, _, _, err := m.readArtideckServerInfo(worktree)
		return err == nil
	}
	return false
}

func artideckArtifactExists(projectRoot, ref string) bool {
	if projectRoot == "" || strings.Count(ref, "/") != 1 || !fs.ValidPath(ref) || !filepath.IsLocal(filepath.FromSlash(ref)) {
		return false
	}
	info, err := os.Stat(filepath.Join(projectRoot, pathfmt.ArtideckWorkspaceDotDir(projectRoot), "artifacts", filepath.FromSlash(ref)))
	return err == nil && info.IsDir() || agentsvc.ResolveArtideckReviewRef(projectRoot, ref) != ""
}

func (m *ExtensionManager) prepareArtideckPreview(ctx context.Context, scope artideckPreviewScope, subpath string) *kongproto.APIError {
	release := m.acquirePluginUseRLock("artideck")
	defer release()
	m.mu.RLock()
	rec := m.index.Items["artideck"]
	m.mu.RUnlock()
	if !rec.EffectiveEnabledForProject(scope.projectID) ||
		!slices.Contains(rec.GrantedPermissions, kongrpc.ExtPermServiceLocalHTTP) ||
		!slices.Contains(rec.GrantedPermissions, kongrpc.ExtPermFSProjectDotDirPfx+".ryugi") {
		if scope.owner.ID == "" {
			return kongproto.NewAPIError(kongproto.ErrCodeRefused, http.StatusForbidden, `extension "artideck" is not active`)
		}
		return nil
	}
	m.artideck.previewMu.Lock()
	defer m.artideck.previewMu.Unlock()
	if err := m.ensureArtideckPreviewHub(ctx, scope, rec); err != nil {
		return kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, http.StatusServiceUnavailable, err.Error())
	}
	session := scope.owner
	if session.ID == "" || session.ArchivedAt != nil || session.Status == "archived" ||
		!slices.Contains(rec.GrantedPermissions, kongrpc.ExtPermSessionReviewWake) {
		return nil
	}
	if artifact := agentsvc.ResolveArtideckReviewRef(scope.root, subpath); artifact != "" {
		if err := m.subscribeArtideckReview(ctx, session.ID, scope.root, artifact); err != nil {
			return kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, http.StatusServiceUnavailable, err.Error())
		}
	}
	m.EnsureSessionMonitors(session.ID, scope.projectID, scope.root)
	return nil
}

func (m *ExtensionManager) ensureArtideckPreviewHub(ctx context.Context, scope artideckPreviewScope, rec kongrpc.ExtensionRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.artideckPreviewRunning(ctx, scope.root) {
		return nil
	}
	node, _, available := m.ProbeNodeRuntime(ctx)
	if !available {
		return errors.New("Node.js is unavailable for the Artideck preview")
	}
	bundleDir := m.currentBundleDir("artideck")
	appDir := filepath.Join(bundleDir, "skills", "artifacts", "app")
	if !fileExists(filepath.Join(appDir, "cli.cjs")) && !slices.Contains(rec.GrantedPermissions, kongrpc.ExtPermNetworkNPMRegistry) {
		return errors.New("the Artideck launcher requires permission to access the npm registry")
	}
	launcher := filepath.Join(appDir, "ryugi.cjs")
	cmd := exec.CommandContext(ctx, node, launcher, "start", "--background", "--no-open")
	daemonctl.HideCmdWindow(cmd)
	cmd.Dir = scope.root
	cmd.Env = m.isolatedExtensionEnv("artideck", bundleDir, node, scope.owner.ID, scope.root, "timeline_card_only")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("restore Artideck preview: %w", err)
	}
	if !m.artideckPreviewRunning(ctx, scope.root) {
		return errors.New("the Artideck preview did not become available")
	}
	return nil
}

func (m *ExtensionManager) artideckPreviewRunning(ctx context.Context, projectRoot string) bool {
	hub, _, _, err := m.readArtideckServerInfo(projectRoot)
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

func (m *ExtensionManager) subscribeArtideckReview(ctx context.Context, sid, projectRoot, artifact string) error {
	hub, _, key, err := m.readArtideckServerInfo(projectRoot)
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
		return fmt.Errorf("subscribe to Artideck review: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("subscribe to Artideck review: HTTP %d", res.StatusCode)
	}
	var receipt struct {
		Subscribed bool `json:"subscribed"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&receipt); err != nil || !receipt.Subscribed {
		return errors.New("Artideck did not confirm the review subscription")
	}
	return nil
}

func (m *ExtensionManager) postArtideckAgentEvent(projectRoot string, payload map[string]any) {
	m.postArtideckEndpoint(projectRoot, "/api/agent-event", payload)
}

func (m *ExtensionManager) postArtideckEndpoint(projectRoot, endpointPath string, payload map[string]any) {
	u, _, key, err := m.readArtideckServerInfo(projectRoot)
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
