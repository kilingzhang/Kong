package shell

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

const (
	// OnboardStepWelcome is the first onboarding screen.
	OnboardStepWelcome = 0
	// OnboardStepAppearance configures theme, style, and motion.
	OnboardStepAppearance = 1
	// OnboardStepReady connects hosts/projects before entering the workspace.
	OnboardStepReady = 2
	// OnboardStepCount is the total number of onboarding steps.
	OnboardStepCount = 3
)

// OnboardingState stores mutable step, animation, and fluid backdrop state for onboarding.
type OnboardingState struct {
	Open            bool
	Replay          bool
	PromptChecked   bool
	Step            int
	stepDir         int
	stepChangedAt   time.Time
	SeedOverride    uint64
	materialSeg     int
	Fluid           kit.PixelFluidState
	SwipeOffset     ui.Point
	PickDirOverride func() (string, bool)
}

func (ctrl *Controller) shouldShowOnboardingOnLaunch(showByDefault bool) bool {
	if os.Getenv("KONG_SKIP_ONBOARDING") == "1" {
		return false
	}
	if os.Getenv("KONG_OPEN_ONBOARDING") == "1" {
		return true
	}
	if !showByDefault || ctrl.host.Prefs().Interface.OnboardingCompleted {
		return false
	}
	if dismissed, hasStore := ctrl.host.BootstrapOnboardingDismissed(); hasStore && dismissed {
		return false
	}
	return true
}

// MaybeOpenOnboardingAfterBootstrap shows onboarding once on first launch when
// bootstrap status permits it.
func (ctrl *Controller) MaybeOpenOnboardingAfterBootstrap(showByDefault bool) {
	if ctrl == nil || ctrl.host.IsCanary() || ctrl.Onboarding.Open || ctrl.Onboarding.PromptChecked {
		return
	}
	ctrl.Onboarding.PromptChecked = true
	if ctrl.shouldShowOnboardingOnLaunch(showByDefault) {
		ctrl.StartOnboarding(false)
	}
}

// StartOnboarding opens the onboarding flow in first-run or replay mode.
func (ctrl *Controller) StartOnboarding(replay bool) {
	ctrl.host.CloseQuickPalette()
	ctrl.Screensaver.Open = false
	ctrl.Onboarding.Open = true
	ctrl.Onboarding.Replay = replay
	step := OnboardStepWelcome
	if raw := strings.TrimSpace(os.Getenv("KONG_ONBOARDING_STEP")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 && n < OnboardStepCount {
			step = n
		}
	}
	ctrl.Onboarding.Step = step
	ctrl.Onboarding.stepChangedAt = time.Time{}
	ctrl.Onboarding.materialSeg = 1 - *ctrl.host.MaterialPtr()
	ctrl.host.RefreshMain()
}

// ReopenOnboarding brings the main window forward if needed and opens replay onboarding.
func (ctrl *Controller) ReopenOnboarding() {
	if ctrl.host.RuntimeReady() {
		ctrl.host.OpenMainWindow()
	}
	ctrl.StartOnboarding(true)
}

// SetOnboardingStep transitions between onboarding steps and triggers a backdrop wave.
func (ctrl *Controller) SetOnboardingStep(next int, now time.Time) {
	next = max(OnboardStepWelcome, min(OnboardStepReady, next))
	if next == ctrl.Onboarding.Step {
		return
	}
	if next > ctrl.Onboarding.Step {
		ctrl.Onboarding.stepDir = 1
	} else {
		ctrl.Onboarding.stepDir = -1
	}
	ctrl.Onboarding.Step = next
	ctrl.Onboarding.stepChangedAt = now
	if w, h := ctrl.Onboarding.Fluid.LastBoxSize(); w > 0 && h > 0 {
		ctrl.Onboarding.Fluid.EmitWave(now, w*0.5, h*0.5, max(w, h)*0.55, 0.24, 0.85)
	}
	ctrl.host.RefreshMain()
}

// ApplyLocalNodeOnboarding synchronizes desktop onboarding state with local node metadata.
func (ctrl *Controller) ApplyLocalNodeOnboarding(nc kongproto.NodeConfig) {
	if ctrl == nil || !ctrl.host.IsDesktopPlatform() {
		return
	}
	p := ctrl.host.Prefs()
	if nc.OnboardingCompleted {
		p.Interface.OnboardingCompleted = true
		ctrl.Onboarding.PromptChecked = true
		if ctrl.Onboarding.Open && !ctrl.Onboarding.Replay {
			ctrl.Onboarding.Open = false
		}
		return
	}
	if p.Interface.OnboardingCompleted {
		return
	}
	showByDefault := runtime.GOOS != "darwin" || ctrl.host.IsReleaseBuild()
	ctrl.MaybeOpenOnboardingAfterBootstrap(showByDefault)
}

// CompleteOnboarding closes the onboarding overlay and persists completion.
func (ctrl *Controller) CompleteOnboarding() {
	ctrl.Onboarding.Open = false
	ctrl.Onboarding.PromptChecked = true
	ctrl.host.Prefs().Interface.OnboardingCompleted = true
	if !ctrl.host.IsDesktopPlatform() {
		ctrl.host.SetBootstrapOnboardingDismissed(true)
	} else if ctrl.host.PersistSettings() {
		ctrl.host.PushLocalOnboardingCompletedAsync()
	}
	ctrl.host.MarkVisibleActiveSessionRead()
	ctrl.host.RefreshMain()
	ctrl.host.InvalidateSettingsWindow()
}

// OnboardingVisibilityProgress animates the onboarding modal open/close progress.
func (ctrl *Controller) OnboardingVisibilityProgress(root ui.Element, c *ui.Context) float32 {
	return ctrl.modalVisibilityProgress(root, c, "onboard-open", ctrl.Onboarding.Open)
}

func (ctrl *Controller) onboardingStepProgress(el ui.Element, c *ui.Context) float32 {
	target := float32(ctrl.Onboarding.Step)
	if ctrl.host.MotionDisabled(c) {
		return el.Jump("onboard-step-prog", target)
	}
	anim := ui.Animation{Duration: 220 * time.Millisecond, Ease: kit.MotionEaseOut}
	switch kit.MotionMode(*ctrl.host.MotionPtr()) {
	case kit.MotionNatural:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.08, Precision: 0.001}}
	case kit.MotionOverdrive:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 195 * time.Millisecond, Bounce: 0.16, Precision: 0.001}}
	}
	return el.AnimateTo("onboard-step-prog", target, anim)
}

func (ctrl *Controller) onboardingStageMotion(c *ui.Context, disableMotion bool) (opacity float32, offsetX float32, offsetY float32) {
	if disableMotion || ctrl.Onboarding.stepChangedAt.IsZero() {
		return 1, 0, 0
	}
	since := c.Now().Sub(ctrl.Onboarding.stepChangedAt).Seconds()
	const dur = 0.22
	if since < 0 || since >= dur {
		return 1, 0, 0
	}
	c.AnimationFrame()
	t := float32(since / dur)
	ease := kit.MotionEaseOut(t)
	if ctrl.Onboarding.stepDir != 0 {
		dist := float32(20)
		if ctrl.host.UseTouchUI(c) {
			dist = 28
		}
		return 0.65 + 0.35*ease, float32(ctrl.Onboarding.stepDir) * dist * (1 - ease), 0
	}
	return 0.72 + 0.28*ease, 0, 8.0 * (1 - ease)
}

func (ctrl *Controller) drawOnboardingFluid(pt *ui.Painter, box ui.Rect, dark bool, p kit.Palette, disableMotion, surfaceHidden bool, step int) {
	sanctuaryFloor := float32(0.18)
	sanctuaryHX := min(box.W*0.30, float32(255))
	sanctuaryHY := min(box.H*0.18, float32(108))
	sanctuaryCYRatio := float32(0.44)
	if box.W < 600 || !ctrl.host.IsDesktopPlatform() {
		sanctuaryFloor = 0.04
		sanctuaryHX = max(box.W*0.46, float32(175))
		sanctuaryHY = max(box.H*0.24, float32(175))
		sanctuaryCYRatio = 0.46
	}
	if step != OnboardStepWelcome {
		sanctuaryFloor = 0.24
		sanctuaryHX = min(box.W*0.32, float32(260))
		sanctuaryHY = min(box.H*0.28, float32(195))
		if box.W < 600 || !ctrl.host.IsDesktopPlatform() {
			sanctuaryFloor = 0.14
			sanctuaryHX = max(box.W*0.47, float32(180))
			sanctuaryHY = max(box.H*0.32, float32(240))
			sanctuaryCYRatio = 0.50
		}
	}
	env := ctrl.pixelFluidEnv(nil, disableMotion, ctrl.Onboarding.SeedOverride)
	kit.DrawPixelFluidCanvas(pt, box, dark, p, &ctrl.Onboarding.Fluid, env, kit.PixelFluidSpec{
		FillBackdrop:       true,
		SurfaceHidden:      surfaceHidden,
		HasTargetDrift:     true,
		TargetDrift:        float32(step) * 0.055,
		DisableMotionFlowT: 4.2 + float64(step)*1.8,
		SanctuaryFloor:     sanctuaryFloor,
		SanctuaryHX:        sanctuaryHX,
		SanctuaryHY:        sanctuaryHY,
		SanctuaryCYRatio:   sanctuaryCYRatio,
		PointerRadius:      115,
		PointerBoost:       0.22,
	})
}
