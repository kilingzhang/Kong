package main

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"io"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/daemonctl"
	settingsui "kong/internal/ui/settings"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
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
func agentSessionCopyID(sess agentproto.Session) string {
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
	if a == nil || a.subsystems.launchOpts.Canary {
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
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: a.server.cfg.StateDir})
	if err == nil && strings.TrimSpace(cfg.StateDir) != "" {
		if isProductionStateDirForTestProcess(cfg.StateDir) {
			return ""
		}
		return cfg.StateDir
	}
	if dir := clientDataDir(); dir != "" {
		if isProductionStateDirForTestProcess(dir) {
			return ""
		}
		return dir
	}
	return ""
}

func (a *app) syncDiagnosticsCollection() {
	if a.subsystems.launchOpts.Canary || !a.prefs.Developer.Enabled {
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
	if a.winLifecycle.runtimeReady {
		a.diag.startAsyncWriter()
	}
	diagActiveSink.Store(&a.diag)
	if !wasEnabled || !alreadyOpen {
		a.diag.lastRenderSig = ""
		slot := a.subsystems.launchOpts.Slot
		if slot == "" {
			slot = "factory"
		}
		a.recordDiag("diagnostics", "collection_started", map[string]any{
			"app_version":     a.shell().AppVersion(),
			"core_build_id":   CoreBuildID,
			"slot":            slot,
			"fallback_reason": a.subsystems.launchOpts.BootFallbackReason,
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
	a.subsystems.uiDispatch.setEvidenceStateDir("")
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
		a.winLifecycle.appliedVibrancy,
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
		a.winLifecycle.fullScreen,
		a.winLifecycle.windowMinimized,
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
		"vibrancy":            string(a.winLifecycle.appliedVibrancy),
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
		"fullscreen":          a.winLifecycle.fullScreen,
		"minimized":           a.winLifecycle.windowMinimized,
		"window_size":         fmt.Sprintf("%dx%d", int(winW), int(winH)),
	})
}

func logsCategoryIndex() int {
	return settingsui.CategoryIndex("advanced")
}

func (a *app) openLogsSettings() {
	a.settings.Navigate(logsCategoryIndex())
	a.openSettings()
}

func (a *app) debugSummaryClipboardText() string {
	m := a.msg()
	base := a.versionClipboardText(m.ServerNotStarted())
	slot := a.subsystems.launchOpts.Slot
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
	if a.subsystems.launchOpts.BootFallbackReason != "" {
		fmt.Fprintf(&b, " (fallback: %s)", a.subsystems.launchOpts.BootFallbackReason)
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
	Prefs         prefs.Preferences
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
