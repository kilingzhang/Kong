package shell

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"os"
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
	"kong/internal/daemonctl"
	"kong/internal/redact"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	MaxDiagClientLogBytes     = 8 << 20   // 8 MiB per active client log file
	maxDiagTotalBytes         = 100 << 20 // 100 MiB across all diagnostic logs
	maxDiagRetention          = 7 * 24 * time.Hour
	maxDiagServerTail         = 512 << 10 // 512 KiB server log tail in bundle
	maxDiagResourceTail       = 4 << 20   // 4 MiB per resource diagnostic file
	maxDiagCrashBytes         = 256 << 10 // 256 KiB per recent crash report
	maxDiagCrashFiles         = 3
	maxDiagCrashAge           = 7 * 24 * time.Hour
	maxFeedbackClientLogBytes = 16 << 10
)

type renderDiagSig struct {
	flags          uint16
	scheme         int
	mat            int
	vibrancy       string
	themeID        string
	uiScalePct     int
	fontSize       int
	lineHeightX100 int
	fontFamily     string
	monoFontFamily string
	motion         int
	bw             int
	bh             int
}

type diagAsyncItem struct {
	at       time.Time
	category string
	event    string
	fields   map[string]any
}

type DiagnosticsRuntime struct {
	enabled atomic.Bool

	mu            sync.Mutex
	logDir        string
	logPath       string
	LogFile       *os.File
	written       int64
	logDay        string
	homeDir       string
	homeDirOnce   bool
	maxFileBytes  int64
	maxTotalBytes int64
	retention     time.Duration
	now           func() time.Time
	HostProbed    bool
	OSVersion     string
	codeSign      diagCodeSignInfo

	asyncMu   sync.Mutex
	asyncCh   chan diagAsyncItem
	asyncDone chan struct{}

	// Main-thread UI state:
	lastRenderSig  renderDiagSig
	exporting      bool
	LastExportPath string

	// Optional test hooks:
	SaveDialog    func(mygo.SaveDialogOptions) (string, error)
	RevealInPlace func(string)
	CrashDir      string
}

type diagCodeSignInfo struct {
	Signed         bool   `json:"signed"`
	AdHoc          bool   `json:"ad_hoc,omitempty"`
	TeamIdentifier string `json:"team_identifier,omitempty"`
	Identifier     string `json:"identifier,omitempty"`
	Authority      string `json:"authority,omitempty"`
}

type crashEnvContext struct {
	StateDir string
	CrashDir string
	Home     string
	Projects []ProjectRedaction
}

var (
	diagStdLogOnce      sync.Once
	diagCrashOutputOnce sync.Once
	diagCrashOutput     *os.File
	diagActiveSink      atomic.Pointer[DiagnosticsRuntime]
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

// InstallGoCrashOutput has the runtime write the panic that ends the app to
// go-crash.log, where the next launch looks for it. MyGo points the runtime at a
// log of its own as App.Run starts, so the app calls this before Run, for what
// fails on the way there, and again once it is ready.
func (ctl *Controller) InstallGoCrashOutput() {
	if ctl == nil || ctl.host.IsCanary() {
		return
	}
	stateDir := ctl.DiagnosticsStateDir()
	if stateDir == "" {
		return
	}
	diagCrashOutputOnce.Do(func() {
		f, _, err := prepareGoCrashOutputFile(stateDir)
		if err != nil {
			return
		}
		diagCrashOutput = f
	})
	if diagCrashOutput != nil {
		_ = debug.SetCrashOutput(diagCrashOutput, debug.CrashOptions{})
	}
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

func IsProductionStateDirForTestProcess(stateDir string) bool {
	if len(os.Args) == 0 || !strings.HasSuffix(filepath.Base(os.Args[0]), ".test") {
		return false
	}
	if testLaunchConfigDir == "" {
		return false
	}
	return filepath.Clean(stateDir) == filepath.Join(testLaunchConfigDir, "Kong")
}

func (ctl *Controller) DiagnosticsStateDir() string {
	snap := ctl.host.TrayServerSnapshot()
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: snap.StateDir})
	if err == nil && strings.TrimSpace(cfg.StateDir) != "" {
		if IsProductionStateDirForTestProcess(cfg.StateDir) {
			return ""
		}
		return cfg.StateDir
	}
	if dir := ctl.host.ClientDataDirFallback(); dir != "" {
		if IsProductionStateDirForTestProcess(dir) {
			return ""
		}
		return dir
	}
	return ""
}

func (ctl *Controller) SyncDiagnosticsCollection() {
	if ctl.host.IsCanary() || !ctl.host.Prefs().Developer.Enabled {
		ctl.stopDiagnosticsCollection()
		return
	}
	ctl.SyncUIDispatchEvidence()
	stateDir := ctl.DiagnosticsStateDir()
	if stateDir == "" {
		return
	}
	installDiagStdLogBridge()
	logDir := filepath.Join(stateDir, "diagnostics")
	logPath := filepath.Join(logDir, "client.log")

	ctl.Diag.mu.Lock()
	if ctl.Diag.maxFileBytes <= 0 {
		ctl.Diag.maxFileBytes = MaxDiagClientLogBytes
	}
	if ctl.Diag.maxTotalBytes <= 0 {
		ctl.Diag.maxTotalBytes = maxDiagTotalBytes
	}
	if ctl.Diag.retention <= 0 {
		ctl.Diag.retention = maxDiagRetention
	}
	if ctl.Diag.now == nil {
		ctl.Diag.now = time.Now
	}
	alreadyOpen := ctl.Diag.LogFile != nil && ctl.Diag.logPath == logPath
	if !alreadyOpen {
		if ctl.Diag.LogFile != nil {
			_ = ctl.Diag.LogFile.Close()
			ctl.Diag.LogFile = nil
		}
		if err := os.MkdirAll(logDir, 0700); err != nil {
			ctl.Diag.mu.Unlock()
			return
		}
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			ctl.Diag.mu.Unlock()
			return
		}
		var size int64
		if st, statErr := f.Stat(); statErr == nil {
			size = st.Size()
		}
		ctl.Diag.logDir = logDir
		ctl.Diag.logPath = logPath
		ctl.Diag.LogFile = f
		ctl.Diag.written = size
		ctl.Diag.logDay = ctl.Diag.now().Format("2006-01-02")
	}
	needHostProbe := !ctl.Diag.HostProbed
	if needHostProbe {
		ctl.Diag.HostProbed = true
	}
	ctl.Diag.mu.Unlock()

	wasEnabled := ctl.Diag.enabled.Swap(true)
	if ctl.host.RuntimeReady() {
		ctl.Diag.startAsyncWriter()
	}
	diagActiveSink.Store(&ctl.Diag)
	if !wasEnabled || !alreadyOpen {
		ctl.Diag.lastRenderSig = renderDiagSig{}
		env := ctl.host.LaunchEnv()
		slot := env.Slot
		if slot == "" {
			slot = "factory"
		}
		ctl.RecordDiag("diagnostics", "collection_started", map[string]any{
			"app_version":     ctl.AppVersion(),
			"core_build_id":   ctl.host.CoreBuildID(),
			"slot":            slot,
			"fallback_reason": env.BootFallbackReason,
			"goos":            runtime.GOOS,
			"goarch":          runtime.GOARCH,
		})
	}
	if needHostProbe {
		diag := &ctl.Diag
		go func() {
			osVer := probeMacOSVersion()
			csInfo := probeBundleCodeSign()
			diag.mu.Lock()
			diag.OSVersion = osVer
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

func (d *DiagnosticsRuntime) startAsyncWriter() {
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

func (d *DiagnosticsRuntime) stopAsyncWriter() {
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

func (ctl *Controller) stopDiagnosticsCollection() {
	ctl.Dispatch.SetEvidenceStateDir("")
	wasEnabled := ctl.Diag.enabled.Swap(false)
	if diagActiveSink.Load() == &ctl.Diag {
		diagActiveSink.Store(nil)
	}
	ctl.Diag.stopAsyncWriter()
	ctl.Diag.lastRenderSig = renderDiagSig{}
	ctl.Diag.mu.Lock()
	if wasEnabled && ctl.Diag.LogFile != nil {
		ctl.Diag.writeEntryLocked("diagnostics", "collection_stopped", nil)
	}
	if ctl.Diag.LogFile != nil {
		_ = ctl.Diag.LogFile.Close()
		ctl.Diag.LogFile = nil
		ctl.Diag.written = 0
	}
	ctl.Diag.mu.Unlock()
}

func (ctl *Controller) CloseDiagnostics() {
	ctl.stopDiagnosticsCollection()
}

func (ctl *Controller) DiagEnabled() bool {
	return ctl != nil && ctl.Diag.enabled.Load()
}

func (ctl *Controller) RecordDiag(category, event string, fields map[string]any) {
	if !ctl.Diag.enabled.Load() {
		return
	}
	ctl.Diag.writeEntry(category, event, fields)
}

func (d *DiagnosticsRuntime) writeEntry(category, event string, fields map[string]any) {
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

func (d *DiagnosticsRuntime) writeEntryLocked(category, event string, fields map[string]any) {
	now := time.Now()
	if d.now != nil {
		now = d.now()
	}
	d.writeEntryAtLocked(now, category, event, fields)
}

func (d *DiagnosticsRuntime) writeEntryAtLocked(now time.Time, category, event string, fields map[string]any) {
	if d.LogFile == nil {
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
			rec[k] = RedactUserPaths(s, home)
		} else {
			rec[k] = v
		}
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	line = []byte(RedactUserPaths(string(line), home) + "\n")
	maxFile := d.maxFileBytes
	if maxFile <= 0 {
		maxFile = MaxDiagClientLogBytes
	}
	if d.logPath != "" && (d.written+int64(len(line)) > maxFile || d.logDay != now.Format("2006-01-02")) {
		if err := d.rotateLocked(now); err != nil {
			return
		}
	}
	n, _ := d.LogFile.Write(line)
	d.written += int64(n)
}

// rotateLocked closes the active log, compresses it into a timestamped
// archive, opens a fresh client.log, and prunes old diagnostics. Called only
// while d.mu is held and only on a write or date change, so there is no idle
// timer to wake the app.
func (d *DiagnosticsRuntime) rotateLocked(now time.Time) error {
	if d.LogFile != nil {
		_ = d.LogFile.Close()
		d.LogFile = nil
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
		d.LogFile = f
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
func (d *DiagnosticsRuntime) pruneLocked(now time.Time) {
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

// ObserveRenderDiagnostics logs how the window that is made is drawn, each time
// something of it changes while Developer mode is on.
func (ctl *Controller) ObserveRenderDiagnostics() {
	c, dark := ui.Current(), kit.IsDark()
	size := c.Size()
	look := func() {
		at := ui.Untrack(size.Get)
		ctl.logRenderState(dark, c.Preferences(), at.Width, at.Height)
	}
	live.Sync(look)
	ui.Watch(size.Get, func(_, _ ui.Size) { look() })
}

func (ctl *Controller) logRenderState(dark bool, cPrefs ui.Preferences, winW, winH float32) {
	if !ctl.Diag.enabled.Load() {
		return
	}
	// Bucket window size to 4pt increments so live interactive drags don't spam every pixel.
	bw, bh := int(winW)/4*4, int(winH)/4*4
	appPrefs := ctl.host.Prefs()
	mat := *ctl.host.MaterialPtr()
	motion := *ctl.host.MotionPtr()
	renv := ctl.host.RenderEnv()
	themeID := appPrefs.Themes.LightID
	if dark {
		themeID = appPrefs.Themes.DarkID
	}
	var flags uint16 = 1 << 0
	for idx, on := range [...]bool{
		dark,
		cPrefs.ReduceMotion,
		cPrefs.ReduceTransparency,
		cPrefs.HighContrast,
		renv.FullScreen,
		renv.WindowMinimized,
	} {
		if on {
			flags |= 1 << (idx + 1)
		}
	}
	sig := renderDiagSig{
		flags:          flags,
		scheme:         appPrefs.Interface.Scheme,
		mat:            mat,
		vibrancy:       renv.AppliedVibrancy,
		themeID:        themeID,
		uiScalePct:     int(math.Round(float64(appPrefs.Interface.UIScale))),
		fontSize:       int(math.Round(float64(appPrefs.Interface.FontSize))),
		lineHeightX100: int(math.Round(float64(appPrefs.Interface.LineHeight) * 100)),
		fontFamily:     appPrefs.Interface.FontFamily,
		monoFontFamily: appPrefs.Interface.MonoFontFamily,
		motion:         motion,
		bw:             bw,
		bh:             bh,
	}
	if sig == ctl.Diag.lastRenderSig {
		return
	}
	ctl.Diag.lastRenderSig = sig
	matName := "glass"
	if mat == 1 {
		matName = "classic"
	}
	ctl.RecordDiag("render", "state_changed", map[string]any{
		"dark":                dark,
		"scheme":              appPrefs.Interface.Scheme,
		"material":            matName,
		"vibrancy":            renv.AppliedVibrancy,
		"theme_id":            themeID,
		"ui_scale":            appPrefs.Interface.UIScale,
		"font_size":           appPrefs.Interface.FontSize,
		"line_height":         appPrefs.Interface.LineHeight,
		"font_family":         appPrefs.Interface.FontFamily,
		"mono_font_family":    appPrefs.Interface.MonoFontFamily,
		"motion":              motion,
		"reduce_motion":       cPrefs.ReduceMotion,
		"reduce_transparency": cPrefs.ReduceTransparency,
		"high_contrast":       cPrefs.HighContrast,
		"fullscreen":          renv.FullScreen,
		"minimized":           renv.WindowMinimized,
		"window_size":         fmt.Sprintf("%dx%d", int(winW), int(winH)),
	})
}

func (ctl *Controller) DebugSummaryClipboardText() string {
	m := ctl.host.Tx()
	base := ctl.VersionClipboardText(m.ServerNotStarted())
	env := ctl.host.LaunchEnv()
	slot := env.Slot
	if slot == "" {
		slot = "factory"
	}
	matName := "Glass"
	if *ctl.host.MaterialPtr() == 1 {
		matName = "Classic"
	}
	appPrefs := ctl.host.Prefs()
	schemeName := "Auto"
	switch appPrefs.Interface.Scheme {
	case 1:
		schemeName = "Light"
	case 2:
		schemeName = "Dark"
	}
	var b strings.Builder
	b.WriteString(base)
	fmt.Fprintf(&b, "\nSlot %s", slot)
	if env.BootFallbackReason != "" {
		fmt.Fprintf(&b, " (fallback: %s)", env.BootFallbackReason)
	}
	fmt.Fprintf(&b, "\nPlatform %s/%s (%s)", runtime.GOOS, runtime.GOARCH, runtime.Version())
	fmt.Fprintf(&b, "\nAppearance %s · %s · Scale %.0f%% · Motion %d", matName, schemeName, appPrefs.Interface.UIScale, *ctl.host.MotionPtr())
	fmt.Fprintf(&b, "\nDiagnostic Logging %t", appPrefs.Developer.Enabled)
	return b.String()
}

func (ctl *Controller) diagOSVersion() string {
	ctl.Diag.mu.Lock()
	osVer := ctl.Diag.OSVersion
	ctl.Diag.mu.Unlock()
	if osVer == "" && kit.PlatformDesktop {
		osVer = probeMacOSVersion()
	}
	return osVer
}

func (ctl *Controller) crashEnvContext() crashEnvContext {
	home, _ := os.UserHomeDir()
	crashDir := ctl.Diag.CrashDir
	if crashDir == "" && kit.PlatformDesktop && home != "" {
		crashDir = filepath.Join(home, "Library", "Logs", "DiagnosticReports")
	}
	return crashEnvContext{
		StateDir: ctl.DiagnosticsStateDir(),
		CrashDir: crashDir,
		Home:     home,
		Projects: ctl.host.ActiveProjectRedactions(),
	}
}

func (ctl *Controller) buildFeedbackDiagnosticsText() string {
	home, _ := os.UserHomeDir()
	projects := ctl.host.ActiveProjectRedactions()
	var parts []string
	if summary := strings.TrimSpace(ctl.DebugSummaryClipboardText()); summary != "" {
		parts = append(parts, summary)
	}
	if stateDir := ctl.DiagnosticsStateDir(); stateDir != "" {
		clientLog := filepath.Join(stateDir, "diagnostics", "client.log")
		if raw, err := readRegularTailNoFollow(clientLog, maxFeedbackClientLogBytes); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			parts = append(parts, "--- recent client.log ---\n"+strings.TrimSpace(string(raw)))
		}
	}
	joined := strings.Join(parts, "\n\n")
	return strings.TrimSpace(redact.Secrets(RedactDiagnosticPaths(joined, home, projects)))
}
