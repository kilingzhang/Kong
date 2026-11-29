package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"io"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/daemonctl"
	"kong/internal/redact"
	"kong/internal/resourcediag"
	"kong/internal/workshopslot"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

func (a *app) captureDiagWindowsSummary() ([]diagWindowSummary, map[string]*agentPaneView) {
	paneBySession := make(map[string]*agentPaneView)
	var winSummaries []diagWindowSummary
	wl := a.layout
	if wl == nil {
		return winSummaries, paneBySession
	}
	for _, w := range wl.Windows {
		ws := diagWindowSummary{
			ID:             w.ID,
			Active:         w.ID == wl.ActiveWindowID,
			FocusedBlockID: w.FocusedBlockID,
			ZoomedBlockID:  w.ZoomedBlockID,
		}
		for _, l := range w.Layers {
			ls := diagLayerSummary{
				ID:        l.ID,
				Kind:      l.Kind,
				Minimized: l.Minimized,
				Bounds:    l.Bounds,
			}
			var leafIDs []string
			collectLeafBlockIDs(l.Layout, &leafIDs)
			for _, bid := range leafIDs {
				blk := wl.Blocks[bid]
				if blk == nil {
					continue
				}
				var threadID string
				if blk.SessionID != "" {
					if sess, ok := a.agentFindSession(blk.SessionID); ok {
						threadID = sess.ActiveNativeThreadID()
					}
				}
				ps := diagPaneSummary{
					BlockID:        blk.ID,
					Kind:           blk.Kind,
					SessionID:      blk.SessionID,
					ThreadID:       threadID,
					AgentSessionID: blk.AgentSessionID,
					ProjectID:      blk.ProjectID,
					HasFilePreview: blk.FilePath != "",
					TerminalID:     blk.TerminalID,
					Width:          blk.lastBounds.W,
					Height:         blk.lastBounds.H,
				}
				if pv := a.agent.panes[blk.ID]; pv != nil {
					ps.ScrollY = pv.scroll.Y
					ps.ScrollMaxY = pv.scroll.MaxY
					ps.Scrolling = pv.scroll.Scrolling()
					ps.PinnedBottom = pv.creating.pinnedBottom
					if blk.SessionID != "" {
						paneBySession[blk.SessionID] = pv
					}
				}
				ls.Panes = append(ls.Panes, ps)
			}
			ws.Layers = append(ws.Layers, ls)
		}
		winSummaries = append(winSummaries, ws)
	}
	return winSummaries, paneBySession
}

func (a *app) appendDiagSessionSummary(list *[]diagSessionSummary, s agentproto.Session, archived bool, home string, projRoots []diagProjectRedaction) {
	sum := diagSessionSummary{
		SessionID:       s.ID,
		ThreadID:        s.ActiveNativeThreadID(),
		CopyID:          agentSessionCopyID(s),
		ProjectID:       s.ProjectID,
		Engine:          s.EffectiveEngine(),
		Role:            s.Lineage.Role,
		Model:           s.UserSelection.Model,
		ReasoningEffort: s.UserSelection.Effort,
		SandboxMode:     s.RuntimeMode,
		Status:          s.Status,
		CreatedAt:       s.CreatedAt,
		UpdatedAt:       s.UpdatedAt,
		Pinned:          s.PinnedAt != nil,
		Settled:         s.SettledAt != nil,
		Archived:        archived || s.ArchivedAt != nil,
		LastError:       redactDiagnosticPaths(s.LastError, home, projRoots),
	}
	if sv := a.agent.sessions[s.ID]; sv != nil {
		sum.Hydrated = sv.hydration.hydrated
		sum.Truncated = sv.truncated
		sum.Interrupted = sv.interrupted
		sum.ItemCount = len(sv.items)
		sum.PendingRequests = len(sv.pendingRequests)
		sum.WarningCount = len(sv.warnings)
		if sum.LastError == "" && sv.turnError != "" {
			sum.LastError = redactDiagnosticPaths(sv.turnError, home, projRoots)
		}
		if sv.hydration.retryNotice != "" {
			sum.RetryNotice = redactDiagnosticPaths(sv.hydration.retryNotice, home, projRoots)
		}
		if len(sv.items) > 0 {
			sum.ItemKindCounts = diagAgentItemKinds(sv.items)
			if last := sv.items[len(sv.items)-1]; last != nil {
				sum.LastItemKind = last.Kind
				sum.LastItemStatus = last.Status
			}
			sum.ActiveTurnID = sv.activeTurnID
			sum.LatestTurnID = sv.latestTurnID
			turnIDs := diagAgentTurnIDs(sv.items)
			sum.TurnCount = len(turnIDs)
			for _, it := range sv.items {
				if it == nil || it.Kind != "assistant" || it.Phase == "commentary" {
					continue
				}
				sum.AnswerCount++
				if strings.TrimSpace(it.Text) == "" {
					sum.EmptyAnswer++
				}
			}
			tailStart := max(0, len(sv.items)-12)
			tail := make([]string, 0, len(sv.items)-tailStart)
			for _, it := range sv.items[tailStart:] {
				if it != nil {
					tail = append(tail, fmt.Sprintf("%s/%s", it.Kind, it.Status))
				}
			}
			sum.ItemTail = strings.Join(tail, " ")
			if len(turnIDs) > 8 {
				turnIDs = turnIDs[len(turnIDs)-8:]
			}
			for _, id := range turnIDs {
				count, kinds, hasAnswer, answerLen, emptyAnswers, lastKind, _ := diagAgentTurnStats(sv.items, id)
				ts := diagTurnSummary{
					TurnID:         id,
					Items:          count,
					ItemKindCounts: kinds,
					HasAnswer:      hasAnswer,
					EmptyAnswers:   emptyAnswers,
					LastItemKind:   lastKind,
					DurationMs:     sv.disclosures.turnDurationMs[id],
				}
				if hasAnswer {
					ts.AnswerLen = answerLen
				}
				sum.Turns = append(sum.Turns, ts)
			}
		}
	}
	*list = append(*list, sum)
}

func (a *app) captureDiagnosticSnapshot() diagnosticAppSnapshot {
	home, _ := os.UserHomeDir()
	cfg, _ := daemonctl.ResolveConfig(daemonctl.Config{StateDir: a.server.cfg.StateDir})
	stateDir := cfg.StateDir
	if stateDir == "" {
		stateDir = a.diagnosticsStateDir()
	}
	slot := a.subsystems.launchOpts.Slot
	if slot == "" {
		slot = "factory"
	}
	matName := "glass"
	if a.material == 1 {
		matName = "classic"
	}

	var projRoots []diagProjectRedaction
	for _, p := range a.agent.index.Projects {
		if rp := strings.TrimSpace(p.RootPath); rp != "" {
			projRoots = append(projRoots, diagProjectRedaction{ID: p.ID, RootPath: filepath.Clean(rp)})
		}
	}
	slices.SortFunc(projRoots, func(a, b diagProjectRedaction) int {
		return len(b.RootPath) - len(a.RootPath)
	})

	prefsCopy := a.prefs
	prefsCopy.Terminal.CustomShell = redactDiagnosticPaths(prefsCopy.Terminal.CustomShell, home, projRoots)
	prefsCopy.Integrations.CodexBinaryPath = redactDiagnosticPaths(prefsCopy.Integrations.CodexBinaryPath, home, projRoots)
	prefsCopy.Server.ClientLabel = redactDiagnosticPaths(prefsCopy.Server.ClientLabel, home, projRoots)
	if prefsCopy.Composer.LastProjectID != "" {
		prefsCopy.Composer.LastProjectID = redactUserPaths(prefsCopy.Composer.LastProjectID, home)
	}
	if len(prefsCopy.Composer.Projects) > 0 {
		cleanMap := make(map[string]prefs.ComposerProjectSelection, len(prefsCopy.Composer.Projects))
		for k, v := range prefsCopy.Composer.Projects {
			cleanMap[redactUserPaths(k, home)] = v
		}
		prefsCopy.Composer.Projects = cleanMap
	}
	if len(prefsCopy.Themes.Custom) > 0 {
		prefsCopy.Themes.Custom = slices.Clone(prefsCopy.Themes.Custom)
	}

	winSummaries, _ := a.captureDiagWindowsSummary()
	var sessSummaries []diagSessionSummary
	for _, s := range a.agent.index.Sessions {
		a.appendDiagSessionSummary(&sessSummaries, s, false, home, projRoots)
	}
	for _, s := range a.agent.index.ArchivedSessions {
		a.appendDiagSessionSummary(&sessSummaries, s, true, home, projRoots)
	}

	crashDir := a.diag.crashDir
	if crashDir == "" && home != "" {
		crashDir = filepath.Join(home, "Library", "Logs", "DiagnosticReports")
	}

	return diagnosticAppSnapshot{
		CapturedAt:    time.Now().UTC(),
		AppVersion:    a.appVersion(),
		CoreBuildID:   CoreBuildID,
		Slot:          slot,
		Fallback:      a.subsystems.launchOpts.BootFallbackReason,
		UpgradedFrom:  a.subsystems.launchOpts.UpgradedFromSlot,
		StateDir:      stateDir,
		ServerLogPath: cfg.LogPath(),
		CrashDir:      crashDir,
		ProjectRoots:  projRoots,
		Prefs:         prefsCopy,
		Appearance: map[string]any{
			"material":         matName,
			"scheme":           a.prefs.Interface.Scheme,
			"applied_vibrancy": string(a.winLifecycle.appliedVibrancy),
			"tint":             a.prefs.Interface.Tint,
			"glass_panes":      a.prefs.Interface.GlassPanes,
			"light_theme_id":   a.prefs.Themes.LightID,
			"dark_theme_id":    a.prefs.Themes.DarkID,
			"density":          a.density,
			"motion":           a.motion,
			"ui_scale":         a.prefs.Interface.UIScale,
			"font_family":      a.prefs.Interface.FontFamily,
			"mono_font_family": a.prefs.Interface.MonoFontFamily,
			"font_size":        a.prefs.Interface.FontSize,
			"line_height":      a.prefs.Interface.LineHeight,
			"content_width":    a.prefs.Interface.ContentMaxWidth,
			"sidebar_width":    a.sidebarWidth,
			"collapsed":        a.collapsed,
			"fullscreen":       a.winLifecycle.fullScreen,
			"minimized":        a.winLifecycle.windowMinimized,
		},
		Server: map[string]any{
			"connected":    a.server.connected,
			"connecting":   a.server.connecting,
			"running":      a.server.status.Running,
			"version":      a.server.status.Version,
			"api_revision": a.server.status.APIRevision,
			"pid":          a.server.status.PID,
			"adopted":      a.server.connLife.adopted,
			"resumed":      a.server.connLife.resumed,
			"endpoint":     redactUserPaths(cfg.Endpoint, home),
			"last_error":   redactUserPaths(a.server.lastErr, home),
		},
		Workspace: winSummaries,
		Sessions:  sessSummaries,
	}
}

func defaultDiagnosticZipName(now time.Time) string {
	return "kong-diagnostics-" + now.Local().Format("20060102-150405") + ".zip"
}

func (a *app) exportDiagnosticsInteractive() {
	if !a.prefs.Developer.Enabled || a.diag.exporting {
		return
	}
	a.syncDiagnosticsCollection()
	a.recordDiag("diagnostics", "export_requested", nil)

	snap := a.captureDiagnosticSnapshot()
	m := a.msg()
	defaultName := defaultDiagnosticZipName(time.Now())
	defaultDir, _ := os.UserHomeDir()
	if defaultDir != "" {
		desk := filepath.Join(defaultDir, "Desktop")
		if st, err := os.Stat(desk); err == nil && st.IsDir() {
			defaultDir = desk
		}
	}
	defaultPath := defaultName
	if defaultDir != "" {
		defaultPath = filepath.Join(defaultDir, defaultName)
	}

	parentWin := a.winLifecycle.settingsWin
	if parentWin == nil || parentWin.IsDestroyed() {
		parentWin = a.win
	}
	opts := mygo.SaveDialogOptions{
		Parent:            parentWin,
		Title:             m.DeveloperExportDialogTitle(),
		ButtonLabel:       m.DeveloperExportDialogButton(),
		DefaultPath:       defaultPath,
		CreateDirectories: true,
		Filters: []mygo.FileFilter{
			{Name: m.DeveloperExportFilterName(), Extensions: []string{"zip"}},
		},
	}

	saveFn := a.diag.saveDialog
	if saveFn == nil && a.winLifecycle.runtimeReady {
		saveFn = mygo.Dialog.Save
	}
	if saveFn == nil {
		return
	}

	a.diag.exporting = true
	a.clearSettingsError(errExportDiagnostics)
	a.invalidateAllWindows()

	finishOnMain := func(dst string, err error) {
		apply := func() {
			a.diag.exporting = false
			if err != nil {
				a.setSettingsError(errExportDiagnostics, err)
				a.recordDiag("diagnostics", "export_failed", map[string]any{"error": err.Error()})
			} else if dst != "" {
				a.diag.lastExportPath = dst
				a.clearSettingsError(errExportDiagnostics)
				a.recordDiag("diagnostics", "export_completed", map[string]any{"file": filepath.Base(dst)})
			}
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}

	// Custom test hook runs synchronously when runtime loop is not active so unit tests remain deterministic.
	if !a.winLifecycle.runtimeReady {
		dst, err := saveFn(opts)
		if err != nil || strings.TrimSpace(dst) == "" {
			finishOnMain("", err)
			return
		}
		if !strings.HasSuffix(strings.ToLower(dst), ".zip") {
			dst += ".zip"
		}
		wErr := a.writeDiagnosticBundleZip(dst, snap)
		finishOnMain(dst, wErr)
		return
	}

	go func() {
		dst, err := saveFn(opts)
		if err != nil || strings.TrimSpace(dst) == "" {
			finishOnMain("", err)
			return
		}
		if !strings.HasSuffix(strings.ToLower(dst), ".zip") {
			dst += ".zip"
		}
		wErr := a.writeDiagnosticBundleZip(dst, snap)
		finishOnMain(dst, wErr)
	}()
}

// clearDiagnosticLogs removes Kong's own diagnostic logs so an exported bundle
// contains only activity after this point. The live client log is closed before
// the tree is cleared and reopened afterwards; the running server's log is
// truncated in place because launchd still writes to that path for the current
// server process.
func (a *app) clearDiagnosticLogs() int {
	stateDir := strings.TrimSpace(a.diagnosticsStateDir())
	if stateDir == "" {
		return 0
	}
	removed := 0

	a.diag.mu.Lock()
	if a.diag.logFile != nil {
		_ = a.diag.logFile.Close()
		a.diag.logFile = nil
	}
	a.diag.written = 0
	a.diag.lastRenderSig = ""
	a.diag.mu.Unlock()

	removed += removeDiagnosticFiles(filepath.Join(stateDir, "diagnostics"))
	removed += resourcediag.Clear(stateDir)

	if cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir}); err == nil {
		active := cfg.LogPath()
		if st, statErr := os.Stat(active); statErr == nil && !st.IsDir() {
			// Truncate instead of unlinking: the running server's stdout still
			// points at this file, so removal would silently drop later lines.
			if os.Truncate(active, 0) == nil {
				removed++
			}
		}
		logDir := filepath.Dir(active)
		base := strings.TrimSuffix(filepath.Base(active), ".log")
		if entries, readErr := os.ReadDir(logDir); readErr == nil {
			for _, entry := range entries {
				if entry.IsDir() {
					continue
				}
				name := entry.Name()
				if name == filepath.Base(active) || !strings.HasPrefix(name, base+"-") {
					continue
				}
				if strings.HasSuffix(name, ".log") || strings.HasSuffix(name, ".log.gz") {
					if os.Remove(filepath.Join(logDir, name)) == nil {
						removed++
					}
				}
			}
		}
	}

	if a.prefs.Developer.Enabled {
		a.syncDiagnosticsCollection()
		a.recordDiag("diagnostics", "logs_cleared", map[string]any{"files_removed": removed})
	}
	a.diag.logsClearedUntil = time.Now().Add(1400 * time.Millisecond)
	a.invalidateAllWindows()
	return removed
}

// removeDiagnosticFiles deletes every file under root, keeping the directory
// structure and skipping anything that cannot be removed.
func removeDiagnosticFiles(root string) int {
	removed := 0
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return nil
		}
		if os.Remove(path) == nil {
			removed++
		}
		return nil
	})
	return removed
}

func diagnosticsUsage(stateDir string) (int64, int) {
	if strings.TrimSpace(stateDir) == "" {
		return 0, 0
	}
	root := filepath.Join(stateDir, "diagnostics")
	total, count := resourcediag.Usage(stateDir)
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		total += info.Size()
		count++
		return nil
	})
	return total, count
}

func formatDiagnosticSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

func (a *app) revealDiagnosticsFolder() {
	stateDir := a.diagnosticsStateDir()
	if stateDir == "" {
		return
	}
	dir := filepath.Join(stateDir, "diagnostics")
	if a.diag.revealInPlace != nil {
		a.diag.revealInPlace(dir)
		return
	}
	if a.winLifecycle.runtimeReady {
		go mygo.Shell.ShowItemInFolder(dir)
	}
}

func (a *app) revealLastDiagnosticBundle() {
	path := strings.TrimSpace(a.diag.lastExportPath)
	if path == "" {
		return
	}
	if a.diag.revealInPlace != nil {
		a.diag.revealInPlace(path)
		return
	}
	if a.winLifecycle.runtimeReady {
		go mygo.Shell.ShowItemInFolder(path)
	}
}

func (a *app) writeDiagnosticBundleZip(dstPath string, snap diagnosticAppSnapshot) error {
	if strings.TrimSpace(dstPath) == "" {
		return errors.New("empty destination path")
	}
	home, _ := os.UserHomeDir()

	a.diag.mu.Lock()
	osVer := a.diag.osVersion
	csInfo := a.diag.codeSign
	probed := a.diag.hostProbed
	a.diag.mu.Unlock()
	if !probed || osVer == "" {
		osVer = probeMacOSVersion()
		csInfo = probeBundleCodeSign()
		a.diag.mu.Lock()
		a.diag.osVersion = osVer
		a.diag.codeSign = csInfo
		a.diag.hostProbed = true
		a.diag.mu.Unlock()
	}

	exePath, _ := os.Executable()
	summaryDoc := map[string]any{
		"schema_version":         1,
		"generated_at":           snap.CapturedAt.Format(time.RFC3339),
		"app_version":            snap.AppVersion,
		"core_build_id":          snap.CoreBuildID,
		"active_slot":            snap.Slot,
		"boot_fallback_reason":   snap.Fallback,
		"upgraded_from_slot":     snap.UpgradedFrom,
		"developer_mode_enabled": snap.Prefs.Developer.Enabled,
		"executable":             redactUserPaths(exePath, home),
		"runtime": map[string]any{
			"go_version": runtime.Version(),
			"goos":       runtime.GOOS,
			"goarch":     runtime.GOARCH,
			"num_cpu":    runtime.NumCPU(),
			"os_version": osVer,
		},
		"codesign":   csInfo,
		"appearance": snap.Appearance,
		"server":     snap.Server,
		"workspace":  snap.Workspace,
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	now := snap.CapturedAt.Local()

	addJSON := func(name string, v any) error {
		raw, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		redacted := []byte(redactDiagnosticPaths(string(raw), home, snap.ProjectRoots) + "\n")
		return writeZipBytes(zw, name, redacted, now)
	}

	if err := addJSON("summary.json", summaryDoc); err != nil {
		_ = zw.Close()
		return err
	}
	if err := addJSON("preferences.sanitized.json", snap.Prefs); err != nil {
		_ = zw.Close()
		return err
	}
	if err := addJSON("sessions.sanitized.json", map[string]any{
		"count":    len(snap.Sessions),
		"sessions": snap.Sessions,
	}); err != nil {
		_ = zw.Close()
		return err
	}

	if snap.StateDir != "" {
		addRedactedFileIfPresent(zw, filepath.Join(snap.StateDir, "window-state.json"), "window-state.json", 512<<10, home, snap.ProjectRoots, now)
		creationRoot := workshopslot.RootDir(snap.StateDir)
		addRedactedFileIfPresent(zw, filepath.Join(creationRoot, "active.json"), "creation/active.json", 64<<10, home, snap.ProjectRoots, now)
		addRedactedFileIfPresent(zw, filepath.Join(creationRoot, "bundle_info.json"), "creation/bundle_info.json", 64<<10, home, snap.ProjectRoots, now)
		addDiagnosticLogsToZip(zw, snap.StateDir, home, snap.ProjectRoots, now)
		for _, path := range resourcediag.Files(snap.StateDir) {
			addRedactedFileIfPresent(zw, path, "resource-diagnostics/"+filepath.Base(path), maxDiagResourceTail, home, snap.ProjectRoots, now)
		}
	}
	if snap.ServerLogPath != "" {
		addRedactedFileIfPresent(zw, snap.ServerLogPath, "logs/server.log", maxDiagServerTail, home, snap.ProjectRoots, now)
	}
	if snap.CrashDir != "" {
		addRecentCrashReports(zw, snap.CrashDir, home, snap.ProjectRoots, now)
	}

	if err := zw.Close(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0755); err != nil {
		return err
	}
	return writeDiagnosticArchiveAtomic(dstPath, buf.Bytes())
}

func writeDiagnosticArchiveAtomic(dstPath string, data []byte) error {
	dir := filepath.Dir(dstPath)
	tmp, err := os.CreateTemp(dir, ".kong-diag-*.zip")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, dstPath)
}

func writeZipBytes(zw *zip.Writer, name string, content []byte, modTime time.Time) error {
	hdr := &zip.FileHeader{
		Name:   name,
		Method: zip.Deflate,
	}
	hdr.Modified = modTime
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = w.Write(content)
	return err
}

func addRedactedFileIfPresent(zw *zip.Writer, srcPath, zipName string, maxTailBytes int64, home string, projects []diagProjectRedaction, now time.Time) {
	data, err := readRegularTailNoFollow(srcPath, maxTailBytes)
	if err != nil || len(data) == 0 {
		return
	}
	redacted := []byte(redactDiagnosticPaths(string(data), home, projects))
	_ = writeZipBytes(zw, zipName, redacted, now)
}

// addDiagnosticLogsToZip includes active and uncompressed rotated client/build
// logs. Compressed archives stay on disk; the active log carries the recent
// troubleshooting trail.
func addDiagnosticLogsToZip(zw *zip.Writer, stateDir, home string, projects []diagProjectRedaction, now time.Time) {
	root := filepath.Join(stateDir, "diagnostics")
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".gz") {
			return nil
		}
		if !strings.HasSuffix(name, ".log") && !strings.HasSuffix(name, ".log.1") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		addRedactedFileIfPresent(zw, path, "logs/"+filepath.ToSlash(rel), maxDiagClientLogBytes, home, projects, now)
		return nil
	})
}

func readRegularTailNoFollow(path string, maxBytes int64) ([]byte, error) {
	lst, err := os.Lstat(path)
	if err != nil || !lst.Mode().IsRegular() {
		return nil, os.ErrNotExist
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, os.ErrNotExist
	}
	size := st.Size()
	if maxBytes > 0 && size > maxBytes {
		if _, err := f.Seek(size-maxBytes, io.SeekStart); err != nil {
			return nil, err
		}
	}
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func readRegularHeadNoFollow(path string, maxBytes int64) ([]byte, error) {
	lst, err := os.Lstat(path)
	if err != nil || !lst.Mode().IsRegular() {
		return nil, os.ErrNotExist
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, os.ErrNotExist
	}
	if maxBytes > 0 {
		return io.ReadAll(io.LimitReader(f, maxBytes))
	}
	return io.ReadAll(f)
}

func addRecentCrashReports(zw *zip.Writer, crashDir, home string, projects []diagProjectRedaction, now time.Time) {
	entries, err := os.ReadDir(crashDir)
	if err != nil {
		return
	}
	type crashCand struct {
		name  string
		path  string
		mtime time.Time
	}
	cutoff := time.Now().Add(-maxDiagCrashAge)
	var cands []crashCand
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		lower := strings.ToLower(name)
		if !strings.HasPrefix(lower, "kong") {
			continue
		}
		if !strings.HasSuffix(lower, ".ips") && !strings.HasSuffix(lower, ".crash") {
			continue
		}
		info, iErr := ent.Info()
		if iErr != nil || !info.Mode().IsRegular() || info.ModTime().Before(cutoff) {
			continue
		}
		cands = append(cands, crashCand{
			name:  name,
			path:  filepath.Join(crashDir, name),
			mtime: info.ModTime(),
		})
	}
	slices.SortFunc(cands, func(a, b crashCand) int {
		return b.mtime.Compare(a.mtime)
	})
	if len(cands) > maxDiagCrashFiles {
		cands = cands[:maxDiagCrashFiles]
	}
	for _, c := range cands {
		addRedactedFileIfPresent(zw, c.path, "crashes/"+c.name, maxDiagCrashBytes, home, projects, now)
	}
}

func redactDiagnosticPaths(s, home string, projects []diagProjectRedaction) string {
	if s == "" {
		return s
	}
	out := s
	for _, p := range projects {
		if p.RootPath == "" || p.RootPath == "/" || p.RootPath == "." {
			continue
		}
		placeholder := "<project:" + p.ID + ">"
		out = strings.ReplaceAll(out, p.RootPath, placeholder)
		escaped := strings.ReplaceAll(url.PathEscape(p.RootPath), "%2F", "/")
		if escaped != "" && escaped != p.RootPath {
			out = strings.ReplaceAll(out, escaped, placeholder)
		}
	}
	return redactUserPaths(out, home)
}

func redactUserPaths(s, home string) string {
	return redact.UserPathsForHome(s, home)
}

func probeMacOSVersion() string {
	if runtime.GOOS != "darwin" {
		return runtime.GOOS
	}
	out, err := exec.Command("/usr/bin/sw_vers", "-productVersion").Output()
	if err != nil {
		return "darwin"
	}
	build, _ := exec.Command("/usr/bin/sw_vers", "-buildVersion").Output()
	ver := strings.TrimSpace(string(out))
	b := strings.TrimSpace(string(build))
	if b != "" {
		return fmt.Sprintf("macOS %s (%s)", ver, b)
	}
	return "macOS " + ver
}

func probeBundleCodeSign() diagCodeSignInfo {
	if runtime.GOOS != "darwin" {
		return diagCodeSignInfo{}
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return diagCodeSignInfo{}
	}
	target := exe
	if idx := strings.Index(exe, ".app/Contents/"); idx > 0 {
		target = exe[:idx+4]
	}
	cmd := exec.Command("/usr/bin/codesign", "-dv", "--verbose=2", target)
	raw, _ := cmd.CombinedOutput()
	text := string(raw)
	if strings.Contains(text, "not signed at all") {
		return diagCodeSignInfo{Signed: false}
	}
	var info diagCodeSignInfo
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "Identifier="):
			info.Signed = true
			info.Identifier = strings.TrimPrefix(line, "Identifier=")
		case strings.HasPrefix(line, "TeamIdentifier="):
			val := strings.TrimPrefix(line, "TeamIdentifier=")
			if val != "" && val != "not set" {
				info.TeamIdentifier = val
			}
		case strings.HasPrefix(line, "Signature=adhoc"):
			info.Signed = true
			info.AdHoc = true
		case strings.HasPrefix(line, "Authority=") && info.Authority == "":
			info.Signed = true
			info.Authority = strings.TrimPrefix(line, "Authority=")
		}
	}
	return info
}
