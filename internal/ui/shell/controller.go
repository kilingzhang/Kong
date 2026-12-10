package shell

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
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

func (ctrl *Controller) modalVisibilityProgress(root ui.Element, c *ui.Context, key string, open bool) float32 {
	target := kit.BoolToFloat(open)
	if ctrl.host.MotionDisabled(c) {
		return root.Jump(key, target)
	}
	anim := ui.Animation{Duration: 220 * time.Millisecond, Ease: kit.MotionEaseOut}
	switch kit.MotionMode(*ctrl.host.MotionPtr()) {
	case kit.MotionNatural:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.06, Precision: 0.001}}
	case kit.MotionOverdrive:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 195 * time.Millisecond, Bounce: 0.16, Precision: 0.001}}
	}
	return root.AnimateTo(key, target, anim)
}

func (ctrl *Controller) modalTransitionLayer(c *ui.Context, key string, prog float32, interactive bool, content func()) {
	prog = max(0, min(1, prog))
	layer := ui.Box(c.Key(key)).Absolute().Top(0).Right(0).Bottom(0).Left(0).Opacity(prog).Clip()
	if !ctrl.host.MotionDisabled(c) && prog < 0.999 {
		sc := 0.985 + 0.015*prog
		layer.Scale(sc, sc)
	}
	if !interactive {
		layer.IgnoreInput(true)
	}
	layer.Children(content)
}

func (ctrl *Controller) pixelFluidEnv(c *ui.Context, disableMotion bool, seedOverride uint64) kit.PixelFluidEnv {
	var safeTop float32
	if c != nil && !ctrl.host.IsDesktopPlatform() {
		safeTop = ctrl.host.Viewport().SafeTop
	}
	return kit.PixelFluidEnv{
		SeedOverride:  seedOverride,
		Motion:        kit.MotionMode(*ctrl.host.MotionPtr()),
		Desktop:       ctrl.host.IsDesktopPlatform(),
		GlassMaterial: *ctrl.host.MaterialPtr() == 0,
		SafeTop:       safeTop,
		DisableMotion: disableMotion,
	}
}
