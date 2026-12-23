package shell

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/hostsys"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

var (
	metalHUDLoadedHook    = hostsys.MetalHUDLoadedInProcess
	metalHUDSupportedHook = hostsys.MetalHUDHardwareSupported
)

// MetalHUDState tracks sampled GPU/UI performance metrics and HUD layout selection.
type MetalHUDState struct {
	LayoutSeg     int
	MainEnabled   bool
	AppliedLayout string
	sampledAt     time.Time
	sampledLayout string
	sampled       ui.PerfMetrics
}

// MetalHUDSupported reports whether Kong can render its in-process performance HUD.
func MetalHUDSupported() bool {
	return metalHUDSupportedHook()
}

// MetalHUDLayoutSegment maps a normalized Metal HUD layout string to a segmented index.
func MetalHUDLayoutSegment(layout string) int {
	if prefs.NormalizeMetalHUDLayout(layout) == prefs.MetalHUDLayoutFPS {
		return 0
	}
	return 1
}

// MetalHUDLayoutFromSegment maps a segmented control index back to a layout constant.
func MetalHUDLayoutFromSegment(index int) string {
	if index == 0 {
		return prefs.MetalHUDLayoutFPS
	}
	return prefs.MetalHUDLayoutStandard
}

// WithMetalHUDLaunchEnv ensures child/relaunched Kong processes never inherit
// MTL_HUD_ENABLED=1 or related libMTLHud variables.
func WithMetalHUDLaunchEnv(env []string, _ bool) []string {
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

// MetalHUDTopOffset positions the performance HUD below the window chrome and secondary action bar.
func MetalHUDTopOffset(titleBarH, paneHeaderH float32) float32 {
	const (
		topSpacer  = float32(10)
		subBarH    = float32(36)
		breathingY = float32(10)
	)
	base := max(titleBarH, topSpacer+paneHeaderH)
	return base + subBarH + breathingY
}

// MetalHUDActiveInProcess reports whether an externally injected system
// libMTLHud is present in this process and needs to stay suppressed.
func (ctrl *Controller) MetalHUDActiveInProcess() bool {
	return kit.PlatformDesktop && metalHUDLoadedHook()
}

// MetalHUDMainWindowWanted reports whether the Metal HUD preference is enabled.
func (ctrl *Controller) MetalHUDMainWindowWanted() bool {
	return ctrl.host.Prefs().Developer.MetalHUD
}

// MetalHUDWanted reports whether Kong's performance HUD is active or an injected
// system libMTLHud needs to be disabled on windows.
func (ctrl *Controller) MetalHUDWanted() bool {
	return (MetalHUDSupported() && ctrl.MetalHUDMainWindowWanted()) || ctrl.MetalHUDActiveInProcess()
}

func (ctrl *Controller) resolveMetalHUDMainState() {
	pr := ctrl.host.Prefs()
	layout := prefs.NormalizeMetalHUDLayout(pr.Developer.MetalHUDLayout)
	pr.Developer.MetalHUDLayout = layout
	if !ctrl.MetalHUDMainWindowWanted() {
		ctrl.MetalHUD.MainEnabled = false
		ctrl.MetalHUD.AppliedLayout = layout
		return
	}
	ctrl.MetalHUD.MainEnabled = true
	ctrl.MetalHUD.AppliedLayout = layout
}

// MetalHUDSettingChanged persists preference changes when toggling the Labs Metal HUD.
func (ctrl *Controller) MetalHUDSettingChanged() {
	ctrl.host.PreferencesChanged()
}

func (ctrl *Controller) applyMetalHUDWindow(w *mygo.Window) {
	if w == nil || w.IsDestroyed() || !ctrl.MetalHUDActiveInProcess() {
		return
	}
	chrome := ctrl.host.EnsureWindowChrome()
	if chrome == nil {
		return
	}
	bottom := float64(ctrl.host.DefaultTitleBarHeight() + kit.Metrics(false).PaneHeaderHeight)
	if err := chrome.SetMetalHUD(w, false, "", 0, bottom); err != nil {
		log.Printf("Disable system Metal HUD: %v", err)
	}
}

// SyncMetalHUDMainWindow reconciles main-window Metal HUD state and suppresses injected system HUDs.
func (ctrl *Controller) SyncMetalHUDMainWindow(w *mygo.Window) {
	if w == nil || w.IsDestroyed() {
		return
	}
	ctrl.resolveMetalHUDMainState()
	ctrl.applyMetalHUDWindow(w)
}

// SyncMetalHUDWindow ensures an auxiliary window keeps the system libMTLHud disabled.
func (ctrl *Controller) SyncMetalHUDWindow(w *mygo.Window, _ bool) {
	ctrl.applyMetalHUDWindow(w)
}

// SyncMetalHUDWindows suppresses system libMTLHud across open client windows when needed.
func (ctrl *Controller) SyncMetalHUDWindows() {
	if !kit.PlatformDesktop {
		return
	}
	ctrl.resolveMetalHUDMainState()
	if !ctrl.MetalHUDActiveInProcess() {
		return
	}
	if w := ctrl.host.MainWindow(); w != nil && !w.IsDestroyed() {
		ctrl.applyMetalHUDWindow(w)
	}
	for _, w := range ctrl.host.AuxiliaryWindows() {
		if w != nil && !w.IsDestroyed() {
			ctrl.SyncMetalHUDWindow(w, false)
		}
	}
}

// SyncMetalPerfMonitor updates the UI context's frame performance monitor flag.
func (ctrl *Controller) SyncMetalPerfMonitor(c *ui.Context) {
	enabled := ctrl.host.IsDesktopPlatform() && MetalHUDSupported() && ctrl.host.Prefs().Developer.MetalHUD
	ctrl.resolveMetalHUDMainState()
	c.SetPerfMonitor(enabled)
}

// RenderMetalDebugHUD draws Kong's in-process Metal/UI performance overlay.
func (ctrl *Controller) RenderMetalDebugHUD(c *ui.Context, tx locales.Messages, topOff float32) {
	pr := ctrl.host.Prefs()
	if !ctrl.host.IsDesktopPlatform() || !MetalHUDSupported() || !pr.Developer.MetalHUD {
		return
	}
	rawPM := c.PerfMetrics()
	layout := prefs.NormalizeMetalHUDLayout(pr.Developer.MetalHUDLayout)
	now := c.Now()
	const hudSampleInterval = 200 * time.Millisecond
	if ctrl.MetalHUD.sampledAt.IsZero() ||
		ctrl.MetalHUD.sampledLayout != layout ||
		ctrl.MetalHUD.sampled.Backend != rawPM.Backend ||
		(ctrl.MetalHUD.sampled.FPS == 0) != (rawPM.FPS == 0) ||
		now.Sub(ctrl.MetalHUD.sampledAt) >= hudSampleInterval {
		ctrl.MetalHUD.sampled = rawPM
		ctrl.MetalHUD.sampledAt = now
		ctrl.MetalHUD.sampledLayout = layout
	}
	pm := ctrl.MetalHUD.sampled
	fgPrimary := ui.RGBA(255, 255, 255, 0.94)
	fgMuted := ui.RGBA(255, 255, 255, 0.58)
	emerald := ui.Hex("#34d399")
	amber := ui.Hex("#fbbf24")

	backendLabel, backendCol := "Metal", emerald
	if pm.Backend == "Software" {
		backendLabel, backendCol = tx.MetalHudSoftwareBackend(), amber
	} else if pm.DeviceName != "" {
		backendLabel = "Metal · " + pm.DeviceName
	}

	fpsText, fpsCol := fmt.Sprintf("%d fps", pm.FPS), fgPrimary
	switch {
	case pm.FPS == 0:
		fpsCol = fgMuted
	case pm.FPS < 20:
		fpsCol = amber
	}

	if layout == prefs.MetalHUDLayoutFPS {
		renderCompactMetalHUD(c, tx, topOff, pm.Backend, backendCol, fpsText, fpsCol)
		return
	}
	renderFullMetalHUD(c, tx, topOff, pm, fullMetalHUDStyle{
		backendLabel: backendLabel, backendCol: backendCol,
		fpsText: fpsText, fpsCol: fpsCol,
		fgPrimary: fgPrimary, fgMuted: fgMuted, amber: amber,
	})
}

type fullMetalHUDStyle struct {
	backendLabel string
	backendCol   ui.Color
	fpsText      string
	fpsCol       ui.Color
	fgPrimary    ui.Color
	fgMuted      ui.Color
	amber        ui.Color
}

func renderCompactMetalHUD(c *ui.Context, tx locales.Messages, topOff float32, backend string, backendCol ui.Color, fpsText string, fpsCol ui.Color) {
	ui.Column(c.Key("metal-debug-hud")).Absolute().Top(topOff).Right(10).MinWidth(116).
		Padding(6, 10).Radius(9).IgnoreInput(true).
		Background(ui.RGBA(0, 0, 0, 0.82)).Border(0.5, ui.RGBA(255, 255, 255, 0.14)).
		Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
		shortLabel := "Metal"
		if backend == "Software" {
			shortLabel = tx.MetalHudSoftwareBackend()
		}
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, shortLabel).Grow(1).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(backendCol).SingleLine()
			ui.Text(c, fpsText).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(fpsCol).SingleLine()
		})
	})
}

func renderFullMetalHUD(c *ui.Context, tx locales.Messages, topOff float32, pm ui.PerfMetrics, st fullMetalHUDStyle) {
	backendLabel, backendCol, fpsText, fpsCol := st.backendLabel, st.backendCol, st.fpsText, st.fpsCol
	fgPrimary, fgMuted, amber := st.fgPrimary, st.fgMuted, st.amber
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
	gpuText, gpuCol := formatMetalHUDDuration(pm.GPUTime, budget, fgPrimary, fgMuted, amber)
	cpuText, cpuCol := formatMetalHUDDuration(pm.CPUTime, budget, fgPrimary, fgMuted, amber)

	intervalText, intervalCol := tx.MetalHudIdle(), fgMuted
	if pm.FrameInterval > 0 {
		intervalText, intervalCol = formatMetalPerfMs(pm.FrameInterval), fgPrimary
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
				ui.Text(c, left).Grow(1).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(leftCol).SingleLine().Ellipsis("…")
				ui.Text(c, right).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(rightCol).SingleLine()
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

func formatMetalHUDDuration(d, budget time.Duration, fgPrimary, fgMuted, amber ui.Color) (string, ui.Color) {
	if d <= 0 {
		return "—", fgMuted
	}
	col := fgPrimary
	if d > budget {
		col = amber
	}
	return formatMetalPerfMs(d), col
}

func formatMetalPerfMs(d time.Duration) string {
	ms := float64(d) / float64(time.Millisecond)
	if ms < 10 {
		return fmt.Sprintf("%.2f ms", ms)
	}
	return fmt.Sprintf("%.1f ms", ms)
}
