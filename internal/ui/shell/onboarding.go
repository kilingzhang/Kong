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
	Open          bool
	Replay        bool
	PromptChecked bool
	Step          int
	// back says that the user went to the step from a later one.
	back            bool
	SeedOverride    uint64
	Fluid           kit.PixelFluidState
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
	ctrl.Onboarding.back = next < ctrl.Onboarding.Step
	ctrl.Onboarding.Step = next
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

// onboardingFluid is how the pixels behind a step of the guide move: calm where
// its words stand.
func onboardingFluid(box ui.Rect, desktop, hidden bool, step int) kit.PixelFluidSpec {
	narrow := box.W < 600 || !desktop
	spec := kit.PixelFluidSpec{
		FillBackdrop:       true,
		SurfaceHidden:      hidden,
		HasTargetDrift:     true,
		TargetDrift:        float32(step) * 0.055,
		DisableMotionFlowT: 4.2 + float64(step)*1.8,
		SanctuaryFloor:     0.18,
		SanctuaryHX:        min(box.W*0.30, 255),
		SanctuaryHY:        min(box.H*0.18, 108),
		SanctuaryCYRatio:   0.44,
		PointerRadius:      115,
		PointerBoost:       0.22,
	}
	switch {
	case step == OnboardStepWelcome && narrow:
		spec.SanctuaryFloor, spec.SanctuaryCYRatio = 0.04, 0.46
		spec.SanctuaryHX, spec.SanctuaryHY = max(box.W*0.46, 175), max(box.H*0.24, 175)
	case step == OnboardStepWelcome:
	case narrow:
		spec.SanctuaryFloor, spec.SanctuaryCYRatio = 0.14, 0.50
		spec.SanctuaryHX, spec.SanctuaryHY = max(box.W*0.47, 180), max(box.H*0.32, 240)
	default:
		spec.SanctuaryFloor = 0.24
		spec.SanctuaryHX, spec.SanctuaryHY = min(box.W*0.32, 260), min(box.H*0.28, 195)
	}
	return spec
}
