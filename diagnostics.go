package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/creation"
	"kong/internal/kongd"
	"kong/internal/redact"
	"kong/internal/resourcediag"
)

const (
	maxDiagClientLogBytes = 8 << 20   // 8 MiB per active client log file
	maxDiagTotalBytes     = 100 << 20 // 100 MiB across all diagnostic logs
	maxDiagRetention      = 7 * 24 * time.Hour
	maxDiagServerTail     = 512 << 10 // 512 KiB server log tail in bundle
	maxDiagResourceTail   = 4 << 20   // 4 MiB per resource diagnostic file
	maxDiagCrashBytes     = 256 << 10 // 256 KiB per recent crash report
	maxDiagCrashFiles     = 3
	maxDiagCrashAge       = 7 * 24 * time.Hour
)

// codexSessionCopyID returns the canonical Session ID copied from session context menus.
// When an upstream Codex thread ID is assigned, it matches `codex resume <id>`;
// before the first turn starts, it falls back to Kong's local session ID.
func agentSessionCopyID(sess agentsvc.Session) string {
	if tid := strings.TrimSpace(sess.ActiveNativeThreadID()); tid != "" {
		return tid
	}
	return strings.TrimSpace(sess.ID)
}

type diagAsyncItem struct {
	at       time.Time
	category string
	event    string
	fields   map[string]any
}

type diagnosticsRuntime struct {
	enabled atomic.Bool

	mu            sync.Mutex
	logDir        string
	logPath       string
	logFile       *os.File
	written       int64
	logDay        string
	homeDir       string
	homeDirOnce   bool
	maxFileBytes  int64
	maxTotalBytes int64
	retention     time.Duration
	now           func() time.Time
	hostProbed    bool
	osVersion     string
	codeSign      diagCodeSignInfo

	asyncMu   sync.Mutex
	asyncCh   chan diagAsyncItem
	asyncDone chan struct{}

	// Main-thread UI state:
	lastRenderSig    string
	exporting        bool
	lastExportPath   string
	debugCopiedUntil time.Time
	logsClearedUntil time.Time

	// Optional test hooks:
	saveDialog    func(mygo.SaveDialogOptions) (string, error)
	revealInPlace func(string)
	crashDir      string
}

type diagCodeSignInfo struct {
	Signed         bool   `json:"signed"`
	AdHoc          bool   `json:"ad_hoc,omitempty"`
	TeamIdentifier string `json:"team_identifier,omitempty"`
	Identifier     string `json:"identifier,omitempty"`
	Authority      string `json:"authority,omitempty"`
}

var (
	diagStdLogOnce      sync.Once
	diagCrashOutputOnce sync.Once
	diagActiveSink      atomic.Pointer[diagnosticsRuntime]
)

// prepareGoCrashOutputFile rotates any non-empty previous Go crash log to
// go-crash.log.1 and opens a fresh go-crash.log inside <stateDir>/diagnostics
// so runtime/debug.SetCrashOutput persists full Go panic traces on iOS/macOS
// and writeDiagnosticBundleZip bundles them automatically.
func prepareGoCrashOutputFile(stateDir string) (*os.File, string, error) {
	if strings.TrimSpace(stateDir) == "" {
		return nil, "", os.ErrInvalid
	}
	logDir := filepath.Join(stateDir, "diagnostics")
	if err := os.MkdirAll(logDir, 0700); err != nil {
		return nil, "", err
	}
	crashPath := filepath.Join(logDir, "go-crash.log")
	if info, err := os.Stat(crashPath); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		_ = os.Rename(crashPath, crashPath+".1")
	}
	f, err := os.OpenFile(crashPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return nil, "", err
	}
	return f, crashPath, nil
}

func (a *app) installGoCrashOutput() {
	if a == nil || a.launchOpts.Canary {
		return
	}
	stateDir := a.diagnosticsStateDir()
	if stateDir == "" {
		return
	}
	diagCrashOutputOnce.Do(func() {
		f, _, err := prepareGoCrashOutputFile(stateDir)
		if err != nil {
			return
		}
		_ = debug.SetCrashOutput(f, debug.CrashOptions{})
		_ = f.Close()
	})
}

type diagStdLogWriter struct {
	fallback io.Writer
}

func (w diagStdLogWriter) Write(p []byte) (int, error) {
	n, err := w.fallback.Write(p)
	if sink := diagActiveSink.Load(); sink != nil && sink.enabled.Load() {
		msg := strings.TrimRight(string(p), "\r\n")
		if msg != "" {
			sink.writeEntry("stdlog", "log", map[string]any{"message": msg})
		}
	}
	return n, err
}

func installDiagStdLogBridge() {
	diagStdLogOnce.Do(func() {
		log.SetOutput(diagStdLogWriter{fallback: os.Stderr})
	})
}

// testLaunchConfigDir is captured once at process start, before any test
// replaces HOME, so the guard below can tell this Mac's real user config
// directory from an isolated test directory that happens to use the same
// layout.
var testLaunchConfigDir = func() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Clean(dir)
}()

func isProductionStateDirForTestProcess(stateDir string) bool {
	if len(os.Args) == 0 || !strings.HasSuffix(filepath.Base(os.Args[0]), ".test") {
		return false
	}
	if testLaunchConfigDir == "" {
		return false
	}
	return filepath.Clean(stateDir) == filepath.Join(testLaunchConfigDir, "Kong")
}

func (a *app) diagnosticsStateDir() string {
	cfg, err := kongd.ResolveConfig(kongd.Config{StateDir: a.server.cfg.StateDir})
	if err == nil && strings.TrimSpace(cfg.StateDir) != "" {
		if isProductionStateDirForTestProcess(cfg.StateDir) {
			return ""
		}
		return cfg.StateDir
	}
	if pref := preferencesPath(); pref != "" {
		dir := filepath.Dir(pref)
		if isProductionStateDirForTestProcess(dir) {
			return ""
		}
		return dir
	}
	return ""
}

func (a *app) setDeveloperMode(enabled bool) {
	if a.prefs.Developer.Enabled == enabled {
		a.syncDiagnosticsCollection()
		return
	}
	a.prefs.Developer.Enabled = enabled
	a.preferencesChanged()
	a.syncDiagnosticsCollection()
}

func (a *app) syncDiagnosticsCollection() {
	if a.launchOpts.Canary || !a.prefs.Developer.Enabled {
		a.stopDiagnosticsCollection()
		return
	}
	a.syncUIDispatchEvidence()
	stateDir := a.diagnosticsStateDir()
	if stateDir == "" {
		return
	}
	installDiagStdLogBridge()
	logDir := filepath.Join(stateDir, "diagnostics")
	logPath := filepath.Join(logDir, "client.log")

	a.diag.mu.Lock()
	if a.diag.maxFileBytes <= 0 {
		a.diag.maxFileBytes = maxDiagClientLogBytes
	}
	if a.diag.maxTotalBytes <= 0 {
		a.diag.maxTotalBytes = maxDiagTotalBytes
	}
	if a.diag.retention <= 0 {
		a.diag.retention = maxDiagRetention
	}
	if a.diag.now == nil {
		a.diag.now = time.Now
	}
	alreadyOpen := a.diag.logFile != nil && a.diag.logPath == logPath
	if !alreadyOpen {
		if a.diag.logFile != nil {
			_ = a.diag.logFile.Close()
			a.diag.logFile = nil
		}
		if err := os.MkdirAll(logDir, 0700); err != nil {
			a.diag.mu.Unlock()
			return
		}
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			a.diag.mu.Unlock()
			return
		}
		var size int64
		if st, statErr := f.Stat(); statErr == nil {
			size = st.Size()
		}
		a.diag.logDir = logDir
		a.diag.logPath = logPath
		a.diag.logFile = f
		a.diag.written = size
		a.diag.logDay = a.diag.now().Format("2006-01-02")
	}
	needHostProbe := !a.diag.hostProbed
	if needHostProbe {
		a.diag.hostProbed = true
	}
	a.diag.mu.Unlock()

	wasEnabled := a.diag.enabled.Swap(true)
	if a.runtimeReady {
		a.diag.startAsyncWriter()
	}
	diagActiveSink.Store(&a.diag)
	if !wasEnabled || !alreadyOpen {
		a.diag.lastRenderSig = ""
		slot := a.launchOpts.Slot
		if slot == "" {
			slot = "factory"
		}
		a.recordDiag("diagnostics", "collection_started", map[string]any{
			"app_version":     a.appVersion(),
			"core_build_id":   CoreBuildID,
			"slot":            slot,
			"fallback_reason": a.launchOpts.BootFallbackReason,
			"goos":            runtime.GOOS,
			"goarch":          runtime.GOARCH,
		})
	}
	if needHostProbe {
		diag := &a.diag
		go func() {
			osVer := probeMacOSVersion()
			csInfo := probeBundleCodeSign()
			diag.mu.Lock()
			diag.osVersion = osVer
			diag.codeSign = csInfo
			diag.mu.Unlock()
			if diag.enabled.Load() {
				diag.writeEntry("diagnostics", "host_environment", map[string]any{
					"os_version": osVer,
					"codesign":   csInfo,
				})
			}
		}()
	}
}

func (d *diagnosticsRuntime) startAsyncWriter() {
	d.asyncMu.Lock()
	if d.asyncCh != nil {
		d.asyncMu.Unlock()
		return
	}
	ch := make(chan diagAsyncItem, 512)
	done := make(chan struct{})
	d.asyncCh = ch
	d.asyncDone = done
	d.asyncMu.Unlock()

	go func() {
		defer close(done)
		for item := range ch {
			d.mu.Lock()
			d.writeEntryAtLocked(item.at, item.category, item.event, item.fields)
			d.mu.Unlock()
		}
	}()
}

func (d *diagnosticsRuntime) stopAsyncWriter() {
	d.asyncMu.Lock()
	ch := d.asyncCh
	done := d.asyncDone
	d.asyncCh = nil
	d.asyncDone = nil
	if ch != nil {
		close(ch)
	}
	d.asyncMu.Unlock()
	if done != nil {
		<-done
	}
}

func (a *app) stopDiagnosticsCollection() {
	a.uiDispatch.setEvidenceStateDir("")
	wasEnabled := a.diag.enabled.Swap(false)
	if diagActiveSink.Load() == &a.diag {
		diagActiveSink.Store(nil)
	}
	a.diag.stopAsyncWriter()
	a.diag.lastRenderSig = ""
	a.diag.mu.Lock()
	if wasEnabled && a.diag.logFile != nil {
		a.diag.writeEntryLocked("diagnostics", "collection_stopped", nil)
	}
	if a.diag.logFile != nil {
		_ = a.diag.logFile.Close()
		a.diag.logFile = nil
		a.diag.written = 0
	}
	a.diag.mu.Unlock()
}

func (a *app) closeDiagnostics() {
	a.stopDiagnosticsCollection()
}

func (a *app) recordDiag(category, event string, fields map[string]any) {
	if !a.diag.enabled.Load() {
		return
	}
	a.diag.writeEntry(category, event, fields)
}

func (d *diagnosticsRuntime) writeEntry(category, event string, fields map[string]any) {
	if !d.enabled.Load() {
		return
	}
	d.asyncMu.Lock()
	if d.asyncCh != nil {
		now := time.Now()
		var cp map[string]any
		if len(fields) > 0 {
			cp = make(map[string]any, len(fields))
			for k, v := range fields {
				cp[k] = v
			}
		}
		select {
		case d.asyncCh <- diagAsyncItem{at: now, category: category, event: event, fields: cp}:
		default:
		}
		d.asyncMu.Unlock()
		return
	}
	d.asyncMu.Unlock()

	d.mu.Lock()
	defer d.mu.Unlock()
	d.writeEntryLocked(category, event, fields)
}

func (d *diagnosticsRuntime) writeEntryLocked(category, event string, fields map[string]any) {
	now := time.Now()
	if d.now != nil {
		now = d.now()
	}
	d.writeEntryAtLocked(now, category, event, fields)
}

func (d *diagnosticsRuntime) writeEntryAtLocked(now time.Time, category, event string, fields map[string]any) {
	if d.logFile == nil {
		return
	}
	if d.now != nil {
		now = d.now()
	}
	if !d.homeDirOnce {
		d.homeDir, _ = os.UserHomeDir()
		d.homeDirOnce = true
	}
	home := d.homeDir
	rec := map[string]any{
		"ts":       now.UTC().Format(time.RFC3339Nano),
		"category": category,
		"event":    event,
	}
	for k, v := range fields {
		if s, ok := v.(string); ok {
			rec[k] = redactUserPaths(s, home)
		} else {
			rec[k] = v
		}
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	line = []byte(redactUserPaths(string(line), home) + "\n")
	maxFile := d.maxFileBytes
	if maxFile <= 0 {
		maxFile = maxDiagClientLogBytes
	}
	if d.logPath != "" && (d.written+int64(len(line)) > maxFile || d.logDay != now.Format("2006-01-02")) {
		if err := d.rotateLocked(now); err != nil {
			return
		}
	}
	n, _ := d.logFile.Write(line)
	d.written += int64(n)
}

// rotateLocked closes the active log, compresses it into a timestamped
// archive, opens a fresh client.log, and prunes old diagnostics. Called only
// while d.mu is held and only on a write or date change, so there is no idle
// timer to wake the app.
func (d *diagnosticsRuntime) rotateLocked(now time.Time) error {
	if d.logFile != nil {
		_ = d.logFile.Close()
		d.logFile = nil
	}
	d.written = 0
	d.logDay = now.Format("2006-01-02")
	if d.logPath != "" {
		if st, err := os.Stat(d.logPath); err == nil && st.Size() > 0 {
			rot := fmt.Sprintf("%s-%d.log", strings.TrimSuffix(d.logPath, ".log"), time.Now().UnixNano())
			if err := os.Rename(d.logPath, rot); err == nil {
				if gzipErr := gzipFile(rot, rot+".gz"); gzipErr == nil {
					_ = os.Remove(rot)
				}
			}
		}
		f, err := os.OpenFile(d.logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		d.logFile = f
	}
	d.pruneLocked(now)
	return nil
}

func gzipFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(out)
	if _, err := io.Copy(zw, in); err != nil {
		_ = zw.Close()
		_ = out.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// pruneLocked enforces the retention window and total size cap across the
// diagnostics tree, including persisted build logs. Active client.log is never
// deleted.
func (d *diagnosticsRuntime) pruneLocked(now time.Time) {
	if d.logDir == "" {
		return
	}
	type logFile struct {
		path    string
		size    int64
		modTime time.Time
	}
	var files []logFile
	_ = filepath.WalkDir(d.logDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".log") && !strings.HasSuffix(name, ".log.gz") {
			return nil
		}
		if path == d.logPath {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		files = append(files, logFile{path: path, size: info.Size(), modTime: info.ModTime()})
		return nil
	})
	retention := d.retention
	if retention <= 0 {
		retention = maxDiagRetention
	}
	cutoff := now.Add(-retention)
	for _, file := range files {
		if file.modTime.Before(cutoff) {
			_ = os.Remove(file.path)
			file.size = 0
		}
	}
	slices.SortFunc(files, func(a, b logFile) int {
		return a.modTime.Compare(b.modTime)
	})
	total := int64(0)
	if d.logPath != "" {
		if info, err := os.Stat(d.logPath); err == nil {
			total += info.Size()
		}
	}
	for _, file := range files {
		if _, err := os.Stat(file.path); err == nil {
			total += file.size
		}
	}
	maxTotal := d.maxTotalBytes
	if maxTotal <= 0 {
		maxTotal = maxDiagTotalBytes
	}
	for _, file := range files {
		if total <= maxTotal {
			break
		}
		if _, err := os.Stat(file.path); err != nil {
			continue
		}
		_ = os.Remove(file.path)
		total -= file.size
	}
}

// observeRenderDiagnostics logs rendering/appearance configuration transitions
// strictly on state change when Developer mode is enabled (0 cost when disabled,
// 0 writes on steady frames).
func (a *app) observeRenderDiagnostics(c *ui.Context, dark bool) {
	if !a.diag.enabled.Load() {
		return
	}
	winW, winH := c.Size()
	// Bucket window size to 4pt increments so live interactive drags don't spam every pixel.
	bw, bh := int(winW)/4*4, int(winH)/4*4
	prefs := c.Preferences()
	themeID := a.prefs.Themes.LightID
	if dark {
		themeID = a.prefs.Themes.DarkID
	}
	sig := fmt.Sprintf("%d|%t|%d|%s|%t|%t|%s|%.0f|%.0f|%.2f|%s|%s|%d|%t|%t|%t|%t|%t|%dx%d",
		a.prefs.Interface.Scheme,
		dark,
		a.material,
		a.appliedVibrancy,
		a.prefs.Interface.Tint,
		a.prefs.Interface.GlassPanes,
		themeID,
		a.prefs.Interface.UIScale,
		a.prefs.Interface.FontSize,
		a.prefs.Interface.LineHeight,
		a.prefs.Interface.FontFamily,
		a.prefs.Interface.MonoFontFamily,
		a.motion,
		prefs.ReduceMotion,
		prefs.ReduceTransparency,
		prefs.HighContrast,
		a.fullScreen,
		a.windowMinimized,
		bw, bh,
	)
	if sig == a.diag.lastRenderSig {
		return
	}
	a.diag.lastRenderSig = sig
	matName := "glass"
	if a.material == 1 {
		matName = "classic"
	}
	a.recordDiag("render", "state_changed", map[string]any{
		"dark":                dark,
		"scheme":              a.prefs.Interface.Scheme,
		"material":            matName,
		"vibrancy":            string(a.appliedVibrancy),
		"tint":                a.prefs.Interface.Tint,
		"glass_panes":         a.prefs.Interface.GlassPanes,
		"theme_id":            themeID,
		"ui_scale":            a.prefs.Interface.UIScale,
		"font_size":           a.prefs.Interface.FontSize,
		"line_height":         a.prefs.Interface.LineHeight,
		"font_family":         a.prefs.Interface.FontFamily,
		"mono_font_family":    a.prefs.Interface.MonoFontFamily,
		"motion":              a.motion,
		"reduce_motion":       prefs.ReduceMotion,
		"reduce_transparency": prefs.ReduceTransparency,
		"high_contrast":       prefs.HighContrast,
		"fullscreen":          a.fullScreen,
		"minimized":           a.windowMinimized,
		"window_size":         fmt.Sprintf("%dx%d", int(winW), int(winH)),
	})
}

func logsCategoryIndex() int {
	return settingsCategoryIndex("advanced")
}

func (a *app) openLogsSettings() {
	a.settings.navigate(logsCategoryIndex())
	a.openSettings()
}

func (a *app) debugSummaryClipboardText() string {
	m := a.msg()
	base := a.versionClipboardText(m.ServerNotStarted())
	slot := a.launchOpts.Slot
	if slot == "" {
		slot = "factory"
	}
	matName := "Glass"
	if a.material == 1 {
		matName = "Classic"
	}
	schemeName := "Auto"
	switch a.prefs.Interface.Scheme {
	case 1:
		schemeName = "Light"
	case 2:
		schemeName = "Dark"
	}
	var b strings.Builder
	b.WriteString(base)
	fmt.Fprintf(&b, "\nSlot %s", slot)
	if a.launchOpts.BootFallbackReason != "" {
		fmt.Fprintf(&b, " (fallback: %s)", a.launchOpts.BootFallbackReason)
	}
	fmt.Fprintf(&b, "\nPlatform %s/%s (%s)", runtime.GOOS, runtime.GOARCH, runtime.Version())
	fmt.Fprintf(&b, "\nAppearance %s · %s · Scale %.0f%% · Motion %d", matName, schemeName, a.prefs.Interface.UIScale, a.motion)
	fmt.Fprintf(&b, "\nDiagnostic Logging %t", a.prefs.Developer.Enabled)
	return b.String()
}

type diagProjectRedaction struct {
	ID       string
	RootPath string
}

type diagnosticAppSnapshot struct {
	CapturedAt    time.Time
	AppVersion    string
	CoreBuildID   string
	Slot          string
	Fallback      string
	UpgradedFrom  string
	StateDir      string
	ServerLogPath string
	CrashDir      string
	ProjectRoots  []diagProjectRedaction
	Prefs         Preferences
	Appearance    map[string]any
	Server        map[string]any
	Workspace     []diagWindowSummary
	Sessions      []diagSessionSummary
}

type diagWindowSummary struct {
	ID             string             `json:"id"`
	Active         bool               `json:"active"`
	FocusedBlockID string             `json:"focused_block_id,omitempty"`
	ZoomedBlockID  string             `json:"zoomed_block_id,omitempty"`
	Layers         []diagLayerSummary `json:"layers"`
}

type diagLayerSummary struct {
	ID        string            `json:"id"`
	Kind      string            `json:"kind"`
	Minimized bool              `json:"minimized,omitempty"`
	Bounds    [4]float32        `json:"bounds,omitempty"`
	Panes     []diagPaneSummary `json:"panes"`
}

type diagPaneSummary struct {
	BlockID        string  `json:"block_id"`
	Kind           string  `json:"kind"`
	SessionID      string  `json:"session_id,omitempty"`
	ThreadID       string  `json:"thread_id,omitempty"`
	AgentSessionID string  `json:"agent_session_id,omitempty"`
	ProjectID      string  `json:"project_id,omitempty"`
	HasFilePreview bool    `json:"has_file_preview,omitempty"`
	TerminalID     string  `json:"terminal_id,omitempty"`
	Width          float32 `json:"width,omitempty"`
	Height         float32 `json:"height,omitempty"`
	ScrollY        float32 `json:"scroll_y,omitempty"`
	ScrollMaxY     float32 `json:"scroll_max_y,omitempty"`
	Scrolling      bool    `json:"scrolling,omitempty"`
	PinnedBottom   bool    `json:"pinned_bottom,omitempty"`
}

type diagTurnSummary struct {
	TurnID         string         `json:"turn_id"`
	Status         string         `json:"status,omitempty"`
	Items          int            `json:"items"`
	ItemKindCounts map[string]int `json:"item_kind_counts,omitempty"`
	HasAnswer      bool           `json:"has_answer"`
	AnswerLen      int            `json:"answer_len,omitempty"`
	EmptyAnswers   int            `json:"empty_answers,omitempty"`
	LastItemKind   string         `json:"last_item_kind,omitempty"`
	DurationMs     int64          `json:"duration_ms,omitempty"`
}

type diagSessionSummary struct {
	SessionID       string            `json:"session_id"`
	ThreadID        string            `json:"thread_id,omitempty"`
	CopyID          string            `json:"copy_id"`
	ProjectID       string            `json:"project_id"`
	Engine          string            `json:"engine,omitempty"`
	Role            string            `json:"role,omitempty"`
	Model           string            `json:"model,omitempty"`
	ReasoningEffort string            `json:"reasoning_effort,omitempty"`
	SandboxMode     string            `json:"sandbox_mode,omitempty"`
	Status          string            `json:"status"`
	CreatedAt       int64             `json:"created_at"`
	UpdatedAt       int64             `json:"updated_at"`
	Pinned          bool              `json:"pinned,omitempty"`
	Settled         bool              `json:"settled,omitempty"`
	Archived        bool              `json:"archived,omitempty"`
	Hydrated        bool              `json:"hydrated,omitempty"`
	Truncated       bool              `json:"truncated,omitempty"`
	Interrupted     bool              `json:"interrupted,omitempty"`
	ItemCount       int               `json:"item_count,omitempty"`
	ItemKindCounts  map[string]int    `json:"item_kind_counts,omitempty"`
	LastItemKind    string            `json:"last_item_kind,omitempty"`
	LastItemStatus  string            `json:"last_item_status,omitempty"`
	PendingRequests int               `json:"pending_requests,omitempty"`
	WarningCount    int               `json:"warning_count,omitempty"`
	RetryNotice     string            `json:"retry_notice,omitempty"`
	LastError       string            `json:"last_error,omitempty"`
	TurnCount       int               `json:"turn_count,omitempty"`
	AnswerCount     int               `json:"answer_count,omitempty"`
	EmptyAnswer     int               `json:"empty_answer_count,omitempty"`
	ActiveTurnID    string            `json:"active_turn_id,omitempty"`
	LatestTurnID    string            `json:"latest_turn_id,omitempty"`
	ItemTail        string            `json:"item_tail,omitempty"`
	Turns           []diagTurnSummary `json:"turns,omitempty"`
}

func (a *app) captureDiagnosticSnapshot() diagnosticAppSnapshot {
	home, _ := os.UserHomeDir()
	cfg, _ := kongd.ResolveConfig(kongd.Config{StateDir: a.server.cfg.StateDir})
	stateDir := cfg.StateDir
	if stateDir == "" {
		stateDir = a.diagnosticsStateDir()
	}
	slot := a.launchOpts.Slot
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

	// Sanitize preferences copy without mutating live app preferences.
	prefsCopy := a.prefs
	prefsCopy.Terminal.CustomShell = redactDiagnosticPaths(prefsCopy.Terminal.CustomShell, home, projRoots)
	prefsCopy.Integrations.CodexBinaryPath = redactDiagnosticPaths(prefsCopy.Integrations.CodexBinaryPath, home, projRoots)
	prefsCopy.Server.ClientLabel = redactDiagnosticPaths(prefsCopy.Server.ClientLabel, home, projRoots)
	if prefsCopy.Composer.LastProjectID != "" {
		prefsCopy.Composer.LastProjectID = redactUserPaths(prefsCopy.Composer.LastProjectID, home)
	}
	if len(prefsCopy.Composer.Projects) > 0 {
		cleanMap := make(map[string]composerProjectSelection, len(prefsCopy.Composer.Projects))
		for k, v := range prefsCopy.Composer.Projects {
			cleanMap[redactUserPaths(k, home)] = v
		}
		prefsCopy.Composer.Projects = cleanMap
	}
	if len(prefsCopy.Themes.Custom) > 0 {
		customCopy := slices.Clone(prefsCopy.Themes.Custom)
		prefsCopy.Themes.Custom = customCopy
	}

	paneBySession := make(map[string]*agentPaneView)
	var winSummaries []diagWindowSummary
	if wl := a.layout; wl != nil {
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
						ps.PinnedBottom = pv.pinnedBottom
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
	}

	appendSess := func(list *[]diagSessionSummary, s agentsvc.Session, archived bool) {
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
			sum.Hydrated = sv.hydrated
			sum.Truncated = sv.truncated
			sum.Interrupted = sv.interrupted
			sum.ItemCount = len(sv.items)
			sum.PendingRequests = len(sv.pendingRequests)
			sum.WarningCount = len(sv.warnings)
			if sum.LastError == "" && sv.turnError != "" {
				sum.LastError = redactDiagnosticPaths(sv.turnError, home, projRoots)
			}
			if sv.retryNotice != "" {
				sum.RetryNotice = redactDiagnosticPaths(sv.retryNotice, home, projRoots)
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
				tailStart := len(sv.items) - 12
				if tailStart < 0 {
					tailStart = 0
				}
				tail := make([]string, 0, len(sv.items)-tailStart)
				for _, it := range sv.items[tailStart:] {
					if it == nil {
						continue
					}
					tail = append(tail, fmt.Sprintf("%s/%s", it.Kind, it.Status))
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
						DurationMs:     sv.turnDurationMs[id],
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

	var sessSummaries []diagSessionSummary
	for _, s := range a.agent.index.Sessions {
		appendSess(&sessSummaries, s, false)
	}
	for _, s := range a.agent.index.ArchivedSessions {
		appendSess(&sessSummaries, s, true)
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
		Fallback:      a.launchOpts.BootFallbackReason,
		UpgradedFrom:  a.launchOpts.UpgradedFromSlot,
		StateDir:      stateDir,
		ServerLogPath: cfg.LogPath(),
		CrashDir:      crashDir,
		ProjectRoots:  projRoots,
		Prefs:         prefsCopy,
		Appearance: map[string]any{
			"material":         matName,
			"scheme":           a.prefs.Interface.Scheme,
			"applied_vibrancy": string(a.appliedVibrancy),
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
			"fullscreen":       a.fullScreen,
			"minimized":        a.windowMinimized,
		},
		Server: map[string]any{
			"connected":    a.server.connected,
			"connecting":   a.server.connecting,
			"running":      a.server.status.Running,
			"version":      a.server.status.Version,
			"api_revision": a.server.status.APIRevision,
			"pid":          a.server.status.PID,
			"adopted":      a.server.adopted,
			"resumed":      a.server.resumed,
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

	parentWin := a.settingsWin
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
	if saveFn == nil && a.runtimeReady {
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
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}

	// Custom test hook runs synchronously when runtime loop is not active so unit tests remain deterministic.
	if !a.runtimeReady {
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

	if cfg, err := kongd.ResolveConfig(kongd.Config{StateDir: stateDir}); err == nil {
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
	if a.runtimeReady {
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
	if a.runtimeReady {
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
		creationRoot := creation.RootDir(snap.StateDir)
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

func redactSecrets(s string) string {
	return redact.Secrets(s)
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
