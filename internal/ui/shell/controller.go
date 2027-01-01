package shell

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// Controller owns shell-level interactive overlays (onboarding, idle screensaver,
// developer layout guides, and the in-process Metal performance HUD).
type Controller struct {
	host          Host
	Onboarding    OnboardingState
	Screensaver   ScreensaverState
	LayoutGuides  LayoutGuidesState
	MetalHUD      MetalHUDState
	Notices       NotificationRuntime
	Toasts        ToastQueue
	Feedback      FeedbackReportState
	Updater       UpdaterState
	TrayPanel     TrayPanelState
	Diag          DiagnosticsRuntime
	AppIcon       AppIconState
	Dispatch      UIDispatcher
	ServerUpdate  ServerUpdateState
	Perms         PermissionRuntime
	OpenInAppHook func(appID, dirPath string) error
}

// New constructs a Controller bound to host.
func New(host Host) *Controller {
	return &Controller{
		host:    host,
		Notices: NotificationRuntime{PreviewPos: -1},
	}
}

// coverMotion is how something that covers the window comes in and goes, as fast
// as the animation style the user chose has it, with the bounce given.
func coverMotion(bounce float32) ui.Animation {
	switch kit.MotionContextMode() {
	case kit.MotionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: float64(bounce), Precision: 0.001}}
	case kit.MotionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 195 * time.Millisecond, Bounce: 0.16, Precision: 0.001}}
	}
	return ui.Animation{Duration: 220 * time.Millisecond, Ease: kit.MotionEaseOut}
}

// coverProgress is how far something that covers the window is in, from 0 to 1.
func coverProgress(open func() bool) *ui.Animated {
	return kit.Moving(func() float32 { return kit.BoolToFloat(open()) }, coverMotion(0.06), kit.MotionContextDisabled())
}

// cover shows content over the whole window while it is open, and as it comes
// and goes by progress.
func cover(key string, open func() bool, progress func() float32, content func()) {
	still := kit.MotionContextDisabled()
	live.Show(func() bool { return open() || progress() > 0.005 }, func() {
		ui.Box().Key(key).Style(s.Position(s.Absolute), s.Insets(0), s.Overflow(s.Clip), s.Dynamic(func() s.Attr {
			in := max(0, min(1, progress()))
			if still || in >= 0.999 {
				return s.Opacity(in)
			}
			return s.Of(s.Opacity(in), s.Scale(0.985+0.015*in))
		})).IgnoreInput(live.Of(func() bool { return !open() })).Children(content)
	})
}

// fluidEnv is what the moving pixels behind onboarding and the screensaver go by.
func (ctrl *Controller) fluidEnv() kit.PixelFluidEnv {
	return kit.PixelFluidEnv{
		SeedOverride:  ctrl.Onboarding.SeedOverride,
		Motion:        kit.MotionContextMode(),
		Desktop:       ctrl.host.IsDesktopPlatform(),
		GlassMaterial: *ctrl.host.MaterialPtr() == 0,
		DisableMotion: kit.MotionContextDisabled(),
	}
}
