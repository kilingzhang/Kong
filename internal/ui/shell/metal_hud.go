package shell

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/hostsys"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

var (
	metalHUDLoadedHook    = hostsys.MetalHUDLoadedInProcess
	metalHUDSupportedHook = hostsys.MetalHUDHardwareSupported
)

// MetalHUDState tracks sampled GPU/UI performance metrics and HUD layout selection.
type MetalHUDState struct {
	MainEnabled   bool
	AppliedLayout string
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

// showsHUD reports whether the window shows Kong's performance HUD.
func (ctrl *Controller) showsHUD() bool {
	return ctrl.host.IsDesktopPlatform() && MetalHUDSupported() && ctrl.host.Prefs().Developer.MetalHUD
}

// The performance HUD is dark whatever the theme.
var (
	hudText  = s.RGBA(255, 255, 255, 0.94)
	hudMuted = s.RGBA(255, 255, 255, 0.58)
	hudGood  = s.Hex("#34d399")
	hudWarn  = s.Hex("#fbbf24")
)

// RenderMetalDebugHUD draws Kong's performance HUD, top below the window's top,
// and has the window measure its frames while it shows.
func (ctrl *Controller) RenderMetalDebugHUD(top func() float32) {
	c, tx := ui.Current(), ctrl.host.Tx()
	live.Sync(func() {
		ctrl.resolveMetalHUDMainState()
		c.SetPerfMonitor(ctrl.showsHUD())
	})
	live.Show(ctrl.showsHUD, func() {
		live.From(func() string { return prefs.NormalizeMetalHUDLayout(ctrl.host.Prefs().Developer.MetalHUDLayout) }, func(layout string) {
			hud := metalHUD{tx: tx, now: c.PerfMetrics().Get}
			box := ui.Column().Key("metal-debug-hud").IgnoreInput(true).Style(s.Position(s.Absolute), s.Top(live.Of(top)), s.Right(10), s.Radius(9),
				s.Background(s.RGBA(0, 0, 0, 0.82)), s.BorderWidth(0.5), s.BorderColor(s.RGBA(255, 255, 255, 0.14)),
				s.Shadow(s.BoxShadow{Y: 8, Blur: 22, Color: s.RGBA(0, 0, 0, 0.5)}))
			if layout == prefs.MetalHUDLayoutFPS {
				box.Style(s.MinWidth(116), s.Padding(6, 10)).Children(hud.compact)
				return
			}
			box.Style(s.Width(218), s.Padding(7, 10), s.Gap(3)).Children(hud.full)
		})
	})
}

// metalHUD tells what the frames of the window cost, as measured last.
type metalHUD struct {
	tx  locales.Messages
	now func() ui.PerfMetrics
}

// said is a word of the HUD in its color.
type said struct {
	text string
	tone s.Color
}

func (h metalHUD) word(of func() said, attrs ...s.Attr) {
	ui.Text(func() string { return of().text }).Style(s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.SingleLine(true),
		s.TextColor(func() s.Color { return of().tone })).Style(attrs...)
}

// line is a line of the HUD, with a word at each end.
func (h metalHUD) line(left, right func() said) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		h.word(left, s.Grow(1), s.Ellipsis("…"))
		h.word(right, s.FontWeight(kit.WeightMedium))
	})
}

func (h metalHUD) backend() said {
	switch m := h.now(); {
	case m.Backend == "Software":
		return said{h.tx.MetalHudSoftwareBackend(), hudWarn}
	case m.DeviceName != "":
		return said{"Metal · " + m.DeviceName, hudGood}
	}
	return said{"Metal", hudGood}
}

func (h metalHUD) fps() said {
	fps, tone := h.now().FPS, hudText
	switch {
	case fps == 0:
		tone = hudMuted
	case fps < 20:
		tone = hudWarn
	}
	return said{fmt.Sprintf("%d fps", fps), tone}
}

func (h metalHUD) compact() {
	ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		h.word(func() said {
			if b := h.backend(); h.now().Backend == "Software" {
				return b
			}
			return said{"Metal", hudGood}
		}, s.Grow(1), s.FontWeight(kit.WeightMedium))
		h.word(h.fps, s.FontWeight(kit.WeightMedium))
	})
}

func (h metalHUD) full() {
	named := func(name string) func() said { return func() said { return said{name, hudMuted} } }
	h.line(h.backend, func() said {
		if hz := h.now().RefreshRate; hz > 0 {
			return said{fmt.Sprintf("%.0f Hz", hz), hudText}
		}
		return said{"—", hudText}
	})
	h.line(func() said {
		if m := h.now(); m.DrawableWidth > 0 && m.DrawableHeight > 0 {
			return said{fmt.Sprintf("%dx%d", m.DrawableWidth, m.DrawableHeight), hudMuted}
		}
		return said{"—", hudMuted}
	}, h.fps)
	ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.MarginY(2), s.Background(s.RGBA(255, 255, 255, 0.12)))
	h.line(named(h.tx.MetalHudGPUTime()), func() said { return h.took(h.now().GPUTime) })
	h.line(named(h.tx.MetalHudCPUTime()), func() said { return h.took(h.now().CPUTime) })
	h.line(named(h.tx.MetalHudFrameInterval()), func() said {
		if d := h.now().FrameInterval; d > 0 {
			return said{formatMetalPerfMs(d), hudText}
		}
		return said{h.tx.MetalHudIdle(), hudMuted}
	})
	h.line(named(h.tx.MetalHudFrames()), func() said { return said{strconv.FormatUint(h.now().TotalFrames, 10), hudText} })
	h.line(named(h.tx.MetalHudSlowDropped()), func() said {
		if n := h.now().SlowFrames + h.now().DroppedFrames; n > 0 {
			return said{strconv.FormatUint(n, 10), hudWarn}
		}
		return said{"0", hudText}
	})
}

// took tells a time, which is too long once it is more than the display takes to
// refresh.
func (h metalHUD) took(d time.Duration) said {
	hz := h.now().RefreshRate
	if hz <= 0 {
		hz = 60
	}
	switch {
	case d <= 0:
		return said{"—", hudMuted}
	case d > time.Duration(float64(time.Second)/hz):
		return said{formatMetalPerfMs(d), hudWarn}
	}
	return said{formatMetalPerfMs(d), hudText}
}

func formatMetalPerfMs(d time.Duration) string {
	ms := float64(d) / float64(time.Millisecond)
	if ms < 10 {
		return fmt.Sprintf("%.2f ms", ms)
	}
	return fmt.Sprintf("%.1f ms", ms)
}
