package shell

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestScreensaverIdleDurationPresets(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"", 0},
		{"Off", 0},
		{"  5m ", 5 * time.Minute},
		{"10m", 10 * time.Minute},
		{"15m", 15 * time.Minute},
		{"30m", 30 * time.Minute},
		{"99m", 0},
	}
	for _, tc := range cases {
		if got := ScreensaverIdleDuration(tc.in); got != tc.want {
			t.Fatalf("ScreensaverIdleDuration(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestOnboardingStepTransitionsAndWaveEmission(t *testing.T) {
	h := newFakeHost()
	var refreshes int
	h.onRefresh = func() { refreshes++ }
	ctrl := New(h)
	ctrl.StartOnboarding(false)
	if !ctrl.Onboarding.Open || ctrl.Onboarding.Step != OnboardStepWelcome {
		t.Fatalf("unexpected initial onboarding state: %+v", ctrl.Onboarding)
	}
	ctrl.Onboarding.Fluid.EmitWave(time.Now(), 10, 10, 100, 0.2, 0.5)
	if ctrl.Onboarding.Fluid.WaveHead != 1 {
		t.Fatalf("expected initial wave emission, got WaveHead=%d", ctrl.Onboarding.Fluid.WaveHead)
	}

	ctrl.SetOnboardingStep(OnboardStepAppearance, time.Now())
	if ctrl.Onboarding.Step != OnboardStepAppearance || ctrl.Onboarding.stepDir != 1 {
		t.Fatalf("expected step=1 stepDir=1, got step=%d dir=%d", ctrl.Onboarding.Step, ctrl.Onboarding.stepDir)
	}
	if refreshes < 2 {
		t.Fatalf("expected RefreshMain on step change, got %d", refreshes)
	}
	ctrl.CompleteOnboarding()
	if ctrl.Onboarding.Open || !h.prefs.Interface.OnboardingCompleted {
		t.Fatalf("CompleteOnboarding did not close onboarding or mark completed")
	}
}

func TestLayoutGuidesSmallestAreaHoverSelection(t *testing.T) {
	h := newFakeHost()
	h.prefs.Developer.LayoutGuides = true
	ctrl := New(h)

	var outerH, innerH ui.Handle
	tt := ui.NewTesterWith(func(c *ui.Context) {
		ctrl.BeginLayoutGuides()
		ui.Box(c.Key("root")).Fill().Children(func() {
			ui.Box(c.Key("outer")).Bind(&outerH).Absolute().Left(20).Top(20).Size(300, 300).Children(func() {
				ui.Box(c.Key("inner")).Bind(&innerH).Absolute().Left(40).Top(40).Size(120, 80)
			})
			ctrl.TrackLayoutGuide("Outer", &outerH)
			ctrl.TrackLayoutGuide("Inner", &innerH)
			ctrl.RenderLayoutGuides(c, kit.Palette{
				Text:           ui.RGB(20, 20, 20),
				Muted:          ui.RGB(100, 100, 100),
				SurfaceRaised:  ui.RGB(250, 250, 250),
				BorderStrong:   ui.RGB(200, 200, 200),
				PixelSecondary: ui.RGB(99, 102, 241),
			})
		})
	}, 600, 400, ui.TesterOptions{})
	tt.Frame()
	tt.Move(90, 90)
	tt.Frame()

	if ctrl.LayoutGuides.hover != 1 || ctrl.LayoutGuides.targets[ctrl.LayoutGuides.hover].label != "Inner" {
		t.Fatalf("expected smallest overlapping guide Inner, got hover=%d targets=%d",
			ctrl.LayoutGuides.hover, len(ctrl.LayoutGuides.targets))
	}
}

func TestScreensaverObserveIdlePointerDefersTrackingUntilLeadWindow(t *testing.T) {
	h := newFakeHost()
	h.prefs.Interface.ScreensaverIdle = "5m"
	ctrl := New(h)

	buildFrames := 0
	tt := ui.NewTesterWith(func(c *ui.Context) {
		buildFrames++
		root := c.Root()
		ctrl.ObserveIdlePointerActivity(root, c)
		ctrl.ArmScreensaverIdleTimer(c)
		ui.Box(c).Fill()
	}, 600, 400, ui.TesterOptions{})

	tt.Frame()
	initialActivity := ctrl.Screensaver.LastActivityAt
	if initialActivity.IsZero() {
		t.Fatal("expected LastActivityAt initialized on frame 1")
	}

	// Advance 2 minutes (still well before the 4m50s check window) and move pointer:
	// root must NOT call root.PointerPosition(), so lastObsPtrValid stays false
	// and LastActivityAt is unchanged when ObserveInput is absent.
	tt.Advance(2 * time.Minute)
	tt.Move(120, 140)
	if ctrl.Screensaver.LastActivityAt != initialActivity || ctrl.Screensaver.lastObsPtrValid {
		t.Fatalf("expected root PointerPosition skipped before 10s check window (last=%v initial=%v obsValid=%v)",
			ctrl.Screensaver.LastActivityAt, initialActivity, ctrl.Screensaver.lastObsPtrValid)
	}
	// Advance past 4m45s (still before the 4m50s lead window) and confirm screensaver stays closed.
	tt.Advance(2*time.Minute + 45*time.Second)
	tt.Frame()
	if ctrl.Screensaver.Open || ctrl.Screensaver.lastObsPtrValid {
		t.Fatalf("expected screensaver closed and pointer tracking deferred at 4m45s: open=%v obsValid=%v",
			ctrl.Screensaver.Open, ctrl.Screensaver.lastObsPtrValid)
	}

	// Now inside the final 10s check window (<10s before 5m from last activity):
	// advancing to 4m55s since last activity and moving pointer samples root PointerPosition and postpones timeout.
	lastBeforeCheck := ctrl.Screensaver.LastActivityAt
	tt.Advance(4*time.Minute + 55*time.Second - tt.Now().Sub(lastBeforeCheck))
	tt.Move(220, 240)
	tt.Frame()
	if !ctrl.Screensaver.LastActivityAt.After(lastBeforeCheck) || !ctrl.Screensaver.lastObsPtrValid {
		t.Fatalf("expected pointer movement inside lead window to sample PointerPosition and refresh LastActivityAt (before=%v after=%v obsValid=%v)",
			lastBeforeCheck, ctrl.Screensaver.LastActivityAt, ctrl.Screensaver.lastObsPtrValid)
	}
	if ctrl.Screensaver.Open {
		t.Fatal("expected screensaver postponed after lead-window movement")
	}
}
