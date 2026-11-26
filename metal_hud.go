package main

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/windowchrome"
	"kong/locales"
)

// metalHUDLoadedHook lets tests simulate an environment where the system
// libMTLHud was already injected externally.
var metalHUDLoadedHook = metalHUDLoadedInProcess

// metalHUDSupportedHook lets tests control whether the current host supports
// the performance overlay.
var metalHUDSupportedHook = metalHUDHardwareSupported

// metalHUDSupported reports whether Kong can draw the Metal performance HUD.
// Kong renders its own overlay directly from in-process Metal/UI metrics, so
// it works on all desktop GPUs including virtualized macOS hosts.
func metalHUDSupported() bool {
	return metalHUDSupportedHook()
}

// metalHUDSupportsModel reports whether a hardware model supports Kong's
// self-rendered Metal performance HUD (all desktop models).
func metalHUDSupportsModel(string) bool {
	return true
}

// metalHUDLaunchEnabled always returns false: Kong no longer injects Apple's
// MTL_HUD_ENABLED=1 system overlay library into launched processes.
func metalHUDLaunchEnabled(bool) bool {
	return false
}

const (
	// metalHUDLayoutStandard draws the full performance card aligned with the
	// remote desktop debug HUD (backend, Hz, resolution, FPS, GPU, CPU,
	// frame interval, frame count, and slow/dropped count).
	metalHUDLayoutStandard = "standard"
	// metalHUDLayoutFPS draws a compact single-row FPS readout.
	metalHUDLayoutFPS = "fps"

	metalHUDScaleMinPercent         = 10
	metalHUDScaleMaxPercent         = 100
	metalHUDDefaultFPSScalePercent  = 10
	metalHUDDefaultFullScalePercent = 24
)

// normalizeMetalHUDLayout maps a stored layout onto a supported value.
func normalizeMetalHUDLayout(layout string) string {
	if strings.ToLower(strings.TrimSpace(layout)) == metalHUDLayoutFPS {
		return metalHUDLayoutFPS
	}
	return metalHUDLayoutStandard
}

// normalizeMetalHUDScale keeps an explicit persisted size inside bounds for
// backwards compatibility with older preference files.
func normalizeMetalHUDScale(percent int) int {
	if percent == 0 {
		return 0
	}
	return min(max(percent, metalHUDScaleMinPercent), metalHUDScaleMaxPercent)
}

func metalHUDScalePercent(layout string, configured int) int {
	if configured >= metalHUDScaleMinPercent && configured <= metalHUDScaleMaxPercent {
		return configured
	}
	if normalizeMetalHUDLayout(layout) == metalHUDLayoutFPS {
		return metalHUDDefaultFPSScalePercent
	}
	return metalHUDDefaultFullScalePercent
}

func metalHUDScaleValue(layout string, configured int) float64 {
	return float64(metalHUDScalePercent(layout, configured)) / 100
}

func metalHUDElements(layout string) string {
	if normalizeMetalHUDLayout(layout) == metalHUDLayoutFPS {
		return "fps"
	}
	return "fps,gputime,frameinterval,frameintervalgraph"
}

func metalHUDLayoutSegment(layout string) int {
	if normalizeMetalHUDLayout(layout) == metalHUDLayoutFPS {
		return 0
	}
	return 1
}

func metalHUDLayoutFromSegment(index int) string {
	if index == 0 {
		return metalHUDLayoutFPS
	}
	return metalHUDLayoutStandard
}

// metalHUDActiveInProcess reports whether an externally injected system
// libMTLHud is present in this process and needs to stay suppressed.
func (a *app) metalHUDActiveInProcess() bool {
	return platformDesktop && metalHUDLoadedHook()
}

func (a *app) metalHUDMainWindowWanted() bool {
	return a.prefs.Developer.MetalHUD
}

// metalHUDWanted reports whether Kong's self-rendered Metal HUD is enabled or
// an externally injected system HUD must be explicitly disabled on windows.
func (a *app) metalHUDWanted() bool {
	return (metalHUDSupported() && a.metalHUDMainWindowWanted()) || a.metalHUDActiveInProcess()
}

// resolveMetalHUDMainState resolves the live overlay state for the main window.
// Because Kong draws the overlay itself, layout switches take effect
// immediately without restarting.
func (a *app) resolveMetalHUDMainState() (bool, string, float64) {
	layout := normalizeMetalHUDLayout(a.prefs.Developer.MetalHUDLayout)
	a.prefs.Developer.MetalHUDLayout = layout
	if !a.metalHUDMainWindowWanted() {
		a.metalHUDMainEnabled = false
		a.metalHUDAppliedLayout = layout
		return false, "", 0
	}
	a.metalHUDMainEnabled = true
	a.metalHUDAppliedLayout = layout
	return true, metalHUDElements(layout), metalHUDScaleValue(layout, a.prefs.Developer.MetalHUDScale)
}

// metalHUDLayoutRestartPending always returns false because layout transitions
// apply live in Kong's own overlay without relaunching.
func (a *app) metalHUDLayoutRestartPending() bool {
	return false
}

// withMetalHUDLaunchEnv ensures child/relaunched Kong processes never inherit
// MTL_HUD_ENABLED=1 or related libMTLHud variables.
func withMetalHUDLaunchEnv(env []string, _ bool) []string {
	out := make([]string, 0, len(env)+2)
	for _, entry := range env {
		if strings.HasPrefix(entry, "MTL_HUD_ENABLED=") ||
			strings.HasPrefix(entry, "MTL_HUD_DISABLE_MENU_BAR=") ||
			strings.HasPrefix(entry, "MTL_HUD_ELEMENTS=") ||
			strings.HasPrefix(entry, "MTL_HUD_SCALE=") ||
			strings.HasPrefix(entry, "MTL_HUD_OPACITY=") {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "MTL_HUD_ENABLED=0", "MTL_HUD_DISABLE_MENU_BAR=1")
	return out
}

// metalHUDSettingChanged applies the Labs Metal HUD switch live without
// restarting the client.
func (a *app) metalHUDSettingChanged() {
	a.preferencesChanged()
}

func (a *app) ensureWindowChrome() windowchrome.Service {
	if a.windowChrome == nil {
		chrome, err := windowchrome.NewService()
		if err != nil {
			log.Printf("Initialize native window chrome: %v", err)
			return nil
		}
		a.windowChrome = chrome
	}
	return a.windowChrome
}

func (a *app) applyMetalHUDWindow(w *mygo.Window, enabled bool, elements string, scale float64) {
	if w == nil || w.IsDestroyed() {
		return
	}
	if !a.metalHUDActiveInProcess() {
		return
	}
	chrome := a.ensureWindowChrome()
	if chrome == nil {
		return
	}
	if err := chrome.SetMetalHUD(w, false, "", 0, metalHUDToolbarBottom()); err != nil {
		log.Printf("Disable system Metal HUD: %v", err)
	}
}

func (a *app) syncMetalHUDMainWindow(w *mygo.Window) {
	if w == nil || w.IsDestroyed() {
		return
	}
	a.resolveMetalHUDMainState()
	// Always keep Apple's system libMTLHud disabled on layers even if an
	// external environment launched with MTL_HUD_ENABLED=1.
	a.applyMetalHUDWindow(w, false, "", 0)
}

func (a *app) syncMetalHUDWindow(w *mygo.Window, _ bool) {
	a.applyMetalHUDWindow(w, false, "", 0)
}

func metalHUDToolbarBottom() float64 {
	return float64(defaultTitleBarHeight + uiMetrics(false).PaneHeaderHeight)
}

// metalHUDTopOffset positions the Metal performance HUD below the window
// titlebar, pane/Right Panel top tab strip, and secondary surface action bar
// (side-chat, browser, files, diff) so it never covers top-right controls.
func metalHUDTopOffset(titleBarH, paneHeaderH float32, hasTopTabBar bool) float32 {
	const (
		topSpacer  = float32(10) // tiled Right Panel top drag inset (layout.go)
		subBarH    = float32(36) // tallest Right Panel secondary action bar
		breathingY = float32(10)
	)
	base := max(titleBarH, topSpacer+paneHeaderH)
	if hasTopTabBar {
		base += 44
	}
	return base + subBarH + breathingY
}

func (a *app) syncMetalHUDWindows() {
	if !platformDesktop {
		return
	}
	a.resolveMetalHUDMainState()
	if !a.metalHUDActiveInProcess() {
		return
	}
	if a.win != nil && !a.win.IsDestroyed() {
		a.applyMetalHUDWindow(a.win, false, "", 0)
	}
	if a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
		a.syncMetalHUDWindow(a.settingsWin, false)
	}
	if a.themes.editor != nil && !a.themes.editor.IsDestroyed() {
		a.syncMetalHUDWindow(a.themes.editor, false)
	}
}

func (a *app) syncMetalPerfMonitor(c *ui.Context) {
	enabled := a.isDesktopPlatform() && metalHUDSupported() && a.prefs.Developer.MetalHUD
	a.resolveMetalHUDMainState()
	c.SetPerfMonitor(enabled)
}

// renderMetalDebugHUD renders Kong's in-process Metal/UI performance overlay
// aligned with the remote desktop debug HUD card (renderRDDebugHUD).
func (a *app) renderMetalDebugHUD(c *ui.Context, tx locales.Messages, topOff float32) {
	if !a.isDesktopPlatform() || !metalHUDSupported() || !a.prefs.Developer.MetalHUD {
		return
	}
	rawPM := c.PerfMetrics()
	layout := normalizeMetalHUDLayout(a.prefs.Developer.MetalHUDLayout)
	now := c.Now()
	const hudSampleInterval = 200 * time.Millisecond
	if a.metalHUDSampledAt.IsZero() ||
		a.metalHUDSampledLayout != layout ||
		a.metalHUDSampled.Backend != rawPM.Backend ||
		(a.metalHUDSampled.FPS == 0) != (rawPM.FPS == 0) ||
		now.Sub(a.metalHUDSampledAt) >= hudSampleInterval {
		a.metalHUDSampled = rawPM
		a.metalHUDSampledAt = now
		a.metalHUDSampledLayout = layout
	}
	pm := a.metalHUDSampled

	fgPrimary := ui.RGBA(255, 255, 255, 0.94)
	fgMuted := ui.RGBA(255, 255, 255, 0.58)
	emerald := ui.Hex("#34d399")
	amber := ui.Hex("#fbbf24")

	backendLabel := "Metal"
	backendCol := emerald
	if pm.Backend == "Software" {
		backendLabel = tx.MetalHudSoftwareBackend()
		backendCol = amber
	} else if pm.DeviceName != "" {
		backendLabel = "Metal · " + pm.DeviceName
	}

	fpsText := fmt.Sprintf("%d fps", pm.FPS)
	fpsCol := fgPrimary
	switch {
	case pm.FPS == 0:
		fpsCol = fgMuted
	case pm.FPS < 20:
		fpsCol = amber
	}

	if layout == metalHUDLayoutFPS {
		ui.Column(c.Key("metal-debug-hud")).Absolute().Top(topOff).Right(10).MinWidth(116).
			Padding(6, 10).Radius(9).IgnoreInput(true).
			Background(ui.RGBA(0, 0, 0, 0.82)).Border(0.5, ui.RGBA(255, 255, 255, 0.14)).
			Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
			shortLabel := "Metal"
			if pm.Backend == "Software" {
				shortLabel = tx.MetalHudSoftwareBackend()
			}
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, shortLabel).Grow(1).FontSize(11).FontWeight(500).TextColor(backendCol).SingleLine()
				ui.Text(c, fpsText).FontSize(11).FontWeight(500).FontFeatures("tnum").TextColor(fpsCol).SingleLine()
			})
		})
		return
	}

	hz := pm.RefreshRate
	hzText := "—"
	if hz > 0 {
		hzText = fmt.Sprintf("%.0f Hz", hz)
	} else {
		hz = 60
	}
	budget := time.Duration(float64(time.Second) / hz)

	resText := "—"
	if pm.DrawableWidth > 0 && pm.DrawableHeight > 0 {
		resText = fmt.Sprintf("%dx%d", pm.DrawableWidth, pm.DrawableHeight)
	}

	gpuText := "—"
	gpuCol := fgMuted
	if pm.GPUTime > 0 {
		gpuText = formatMetalPerfMs(pm.GPUTime)
		gpuCol = fgPrimary
		if pm.GPUTime > budget {
			gpuCol = amber
		}
	}

	cpuText := "—"
	cpuCol := fgMuted
	if pm.CPUTime > 0 {
		cpuText = formatMetalPerfMs(pm.CPUTime)
		cpuCol = fgPrimary
		if pm.CPUTime > budget {
			cpuCol = amber
		}
	}

	intervalText := tx.MetalHudIdle()
	intervalCol := fgMuted
	if pm.FrameInterval > 0 {
		intervalText = formatMetalPerfMs(pm.FrameInterval)
		intervalCol = fgPrimary
	}

	issues := pm.SlowFrames + pm.DroppedFrames
	issueCol := fgPrimary
	if issues > 0 {
		issueCol = amber
	}

	ui.Column(c.Key("metal-debug-hud")).Absolute().Top(topOff).Right(10).Width(218).
		Padding(7, 10).Gap(3).Radius(9).IgnoreInput(true).
		Background(ui.RGBA(0, 0, 0, 0.82)).Border(0.5, ui.RGBA(255, 255, 255, 0.14)).
		Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
		pair := func(left string, leftCol ui.Color, right string, rightCol ui.Color) {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, left).Grow(1).FontSize(11).FontFeatures("tnum").TextColor(leftCol).SingleLine().Ellipsis("…")
				ui.Text(c, right).FontSize(11).FontWeight(500).FontFeatures("tnum").TextColor(rightCol).SingleLine()
			})
		}
		pair(backendLabel, backendCol, hzText, fgPrimary)
		pair(resText, fgMuted, fpsText, fpsCol)
		ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(ui.RGBA(255, 255, 255, 0.12))
		pair(tx.MetalHudGPUTime(), fgMuted, gpuText, gpuCol)
		pair(tx.MetalHudCPUTime(), fgMuted, cpuText, cpuCol)
		pair(tx.MetalHudFrameInterval(), fgMuted, intervalText, intervalCol)
		pair(tx.MetalHudFrames(), fgMuted, strconv.FormatUint(pm.TotalFrames, 10), fgPrimary)
		pair(tx.MetalHudSlowDropped(), fgMuted, strconv.FormatUint(issues, 10), issueCol)
	})
}

func formatMetalPerfMs(d time.Duration) string {
	ms := float64(d) / float64(time.Millisecond)
	if ms < 10 {
		return fmt.Sprintf("%.2f ms", ms)
	}
	return fmt.Sprintf("%.1f ms", ms)
}
