package shell

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/daemonctl"
	"kong/internal/redact"
	"kong/internal/resourcediag"
	"kong/internal/workshopslot"
)

func defaultDiagnosticZipName(now time.Time) string {
	return "kong-diagnostics-" + now.Local().Format("20060102-150405") + ".zip"
}

func (ctl *Controller) exportDiagnosticsInteractive() {
	if !ctl.host.Prefs().Developer.Enabled || ctl.Diag.exporting {
		return
	}
	ctl.SyncDiagnosticsCollection()
	ctl.RecordDiag("diagnostics", "export_requested", nil)

	snap := ctl.host.CaptureDiagnosticAppSnapshot()
	m := ctl.host.Messages(nil)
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

	parentWin := ctl.host.SettingsWindow()
	if parentWin == nil || parentWin.IsDestroyed() {
		parentWin = ctl.host.MainWindow()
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

	saveFn := ctl.Diag.SaveDialog
	if saveFn == nil && ctl.host.RuntimeReady() {
		saveFn = mygo.Dialog.Save
	}
	if saveFn == nil {
		return
	}

	ctl.Diag.exporting = true
	ctl.host.ClearDiagnosticsExportError()
	ctl.host.InvalidateAllWindows()

	finishOnMain := func(dst string, err error) {
		apply := func() {
			ctl.Diag.exporting = false
			if err != nil {
				ctl.host.SetDiagnosticsExportError(err)
				ctl.RecordDiag("diagnostics", "export_failed", map[string]any{"error": err.Error()})
			} else if dst != "" {
				ctl.Diag.LastExportPath = dst
				ctl.host.ClearDiagnosticsExportError()
				ctl.RecordDiag("diagnostics", "export_completed", map[string]any{"file": filepath.Base(dst)})
			}
			ctl.host.InvalidateAllWindows()
		}
		if ctl.host.RuntimeReady() {
			ctl.host.RunOnMain(apply)
		} else {
			apply()
		}
	}

	// Custom test hook runs synchronously when runtime loop is not active so unit tests remain deterministic.
	if !ctl.host.RuntimeReady() {
		dst, err := saveFn(opts)
		if err != nil || strings.TrimSpace(dst) == "" {
			finishOnMain("", err)
			return
		}
		if !strings.HasSuffix(strings.ToLower(dst), ".zip") {
			dst += ".zip"
		}
		wErr := ctl.writeDiagnosticBundleZip(dst, snap)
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
		wErr := ctl.writeDiagnosticBundleZip(dst, snap)
		finishOnMain(dst, wErr)
	}()
}

// clearDiagnosticLogs removes Kong's own diagnostic logs so an exported bundle
// contains only activity after this point. The live client log is closed before
// the tree is cleared and reopened afterwards; the running server's log is
// truncated in place because launchd still writes to that path for the current
// server process.
func (ctl *Controller) clearDiagnosticLogs() int {
	stateDir := strings.TrimSpace(ctl.DiagnosticsStateDir())
	if stateDir == "" {
		return 0
	}
	removed := 0

	ctl.Diag.mu.Lock()
	if ctl.Diag.LogFile != nil {
		_ = ctl.Diag.LogFile.Close()
		ctl.Diag.LogFile = nil
	}
	ctl.Diag.written = 0
	ctl.Diag.lastRenderSig = renderDiagSig{}
	ctl.Diag.mu.Unlock()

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

	if ctl.host.Prefs().Developer.Enabled {
		ctl.SyncDiagnosticsCollection()
		ctl.RecordDiag("diagnostics", "logs_cleared", map[string]any{"files_removed": removed})
	}
	ctl.Diag.logsClearedUntil = time.Now().Add(1400 * time.Millisecond)
	ctl.host.InvalidateAllWindows()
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

func (ctl *Controller) revealDiagnosticsFolder() {
	stateDir := ctl.DiagnosticsStateDir()
	if stateDir == "" {
		return
	}
	dir := filepath.Join(stateDir, "diagnostics")
	if ctl.Diag.RevealInPlace != nil {
		ctl.Diag.RevealInPlace(dir)
		return
	}
	if ctl.host.RuntimeReady() {
		go mygo.Shell.ShowItemInFolder(dir)
	}
}

func (ctl *Controller) revealLastDiagnosticBundle() {
	path := strings.TrimSpace(ctl.Diag.LastExportPath)
	if path == "" {
		return
	}
	if ctl.Diag.RevealInPlace != nil {
		ctl.Diag.RevealInPlace(path)
		return
	}
	if ctl.host.RuntimeReady() {
		go mygo.Shell.ShowItemInFolder(path)
	}
}

func (ctl *Controller) writeDiagnosticBundleZip(dstPath string, snap DiagnosticAppSnapshot) error {
	if strings.TrimSpace(dstPath) == "" {
		return errors.New("empty destination path")
	}
	home, _ := os.UserHomeDir()

	ctl.Diag.mu.Lock()
	osVer := ctl.Diag.OSVersion
	csInfo := ctl.Diag.codeSign
	probed := ctl.Diag.HostProbed
	ctl.Diag.mu.Unlock()
	if !probed || osVer == "" {
		osVer = probeMacOSVersion()
		csInfo = probeBundleCodeSign()
		ctl.Diag.mu.Lock()
		ctl.Diag.OSVersion = osVer
		ctl.Diag.codeSign = csInfo
		ctl.Diag.HostProbed = true
		ctl.Diag.mu.Unlock()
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
		"executable":             RedactUserPaths(exePath, home),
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
		redacted := []byte(RedactDiagnosticPaths(string(raw), home, snap.ProjectRoots) + "\n")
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

func addRedactedFileIfPresent(zw *zip.Writer, srcPath, zipName string, maxTailBytes int64, home string, projects []ProjectRedaction, now time.Time) {
	data, err := readRegularTailNoFollow(srcPath, maxTailBytes)
	if err != nil || len(data) == 0 {
		return
	}
	redacted := []byte(RedactDiagnosticPaths(string(data), home, projects))
	_ = writeZipBytes(zw, zipName, redacted, now)
}

// addDiagnosticLogsToZip includes active and uncompressed rotated client/build
// logs. Compressed archives stay on disk; the active log carries the recent
// troubleshooting trail.
func addDiagnosticLogsToZip(zw *zip.Writer, stateDir, home string, projects []ProjectRedaction, now time.Time) {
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
		addRedactedFileIfPresent(zw, path, "logs/"+filepath.ToSlash(rel), MaxDiagClientLogBytes, home, projects, now)
		return nil
	})
}

func readRegularTailNoFollow(path string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, nil
	}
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

func addRecentCrashReports(zw *zip.Writer, crashDir, home string, projects []ProjectRedaction, now time.Time) {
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

func RedactDiagnosticPaths(s, home string, projects []ProjectRedaction) string {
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
	return RedactUserPaths(out, home)
}

func RedactUserPaths(s, home string) string {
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
