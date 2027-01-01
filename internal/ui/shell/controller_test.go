package shell

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	if ctrl.Onboarding.Step != OnboardStepAppearance || ctrl.Onboarding.back {
		t.Fatalf("step %d, back %v: want the second step, reached going on", ctrl.Onboarding.Step, ctrl.Onboarding.back)
	}
	if refreshes < 2 {
		t.Fatalf("expected RefreshMain on step change, got %d", refreshes)
	}
	ctrl.CompleteOnboarding()
	if ctrl.Onboarding.Open || !h.prefs.Interface.OnboardingCompleted {
		t.Fatalf("CompleteOnboarding did not close onboarding or mark completed")
	}
}

// TestLayoutGuidesSmallestAreaHoverSelection has the pointer over one region
// that lies in another: the inner one is what the pill at the bottom tells of.
func TestLayoutGuidesSmallestAreaHoverSelection(t *testing.T) {
	h := newFakeHost()
	h.prefs.Developer.LayoutGuides = true
	ctrl := New(h)
	at := func(key string, x, y, w, h float32) ui.Element {
		el := ui.Box().Key(key).Style(s.Position(s.Absolute), s.Left(x), s.Top(y), s.Width(w), s.Height(h))
		ctrl.TrackLayoutGuide(live.Just(key), el)
		return el
	}
	shown := true
	var c *ui.Context
	tt := ui.NewTester(func() {
		c = ui.Current()
		live.View(func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				at("Outer", 20, 20, 300, 300).Children(func() {
					live.Show(func() bool { return shown }, func() { at("Inner", 40, 40, 120, 80) })
				})
				ctrl.RenderLayoutGuides(kit.Colors(false))
			})
		})
	}, 600, 400)
	t.Cleanup(tt.Close)
	says := func(want string) {
		t.Helper()
		tt.Frame()
		tt.Frame()
		if !tt.HasText(want) {
			t.Fatalf("the pill says %q, want %q in it", tt.Texts(), want)
		}
	}
	tt.MoveTo(ui.Point{X: 90, Y: 90})
	says("Inner")
	says("120 × 80")
	tt.MoveTo(ui.Point{X: 30, Y: 30})
	says("Outer")
	says("300 × 300")
	c.Do(func() { shown = false })
	tt.Frame()
	if n := len(ctrl.LayoutGuides.regions); n != 1 {
		t.Fatalf("%d regions after one of two went, want 1", n)
	}
	c.Do(ctrl.ToggleLayoutGuides)
	tt.Frame()
	if tt.HasText("300 × 300") {
		t.Fatal("the guides still show though they are off")
	}
}

func idleTester(t *testing.T, ctrl *Controller) *ui.Tester {
	tt := ui.NewTester(func() {
		live.View(func() {
			ctrl.FollowIdle()
			ui.Box().Focusable().Style(s.Width(s.Fill), s.Height(s.Fill))
		})
	}, 600, 400)
	t.Cleanup(tt.Close)
	return tt
}

// TestScreensaverStartsOnceIdle has the screensaver wait for five minutes in
// which nobody touches the window, however they touched it before.
func TestScreensaverStartsOnceIdle(t *testing.T) {
	for name, touch := range map[string]func(tt *ui.Tester){
		"the pointer moves": func(tt *ui.Tester) { tt.MoveTo(ui.Point{X: 120, Y: 140}) },
		"a key":             func(tt *ui.Tester) { tt.Key(0, ui.KeyTab) },
		"the wheel":         func(tt *ui.Tester) { tt.Scroll(ui.Point{X: 50, Y: 50}, 0, 20) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newFakeHost()
			h.prefs.Interface.ScreensaverIdle = "5m"
			ctrl := New(h)
			tt := idleTester(t, ctrl)
			tt.Advance(4*time.Minute + 45*time.Second)
			if ctrl.Screensaver.Open {
				t.Fatal("it came before the five minutes were over")
			}
			touch(tt)
			tt.Advance(4*time.Minute + 45*time.Second)
			if ctrl.Screensaver.Open {
				t.Fatal("it came less than five minutes after the window was used")
			}
			tt.Advance(20 * time.Second)
			tt.Frame()
			if !ctrl.Screensaver.Open {
				t.Fatal("it did not come after five minutes without use")
			}
		})
	}
}

// TestScreensaverWaitsForWhatHidesIt counts from the moment on when nothing is
// in the way of the screensaver any more.
func TestScreensaverWaitsForWhatHidesIt(t *testing.T) {
	h := newFakeHost()
	h.prefs.Interface.ScreensaverIdle = "Off"
	ctrl := New(h)
	var c *ui.Context
	tt := ui.NewTester(func() {
		c = ui.Current()
		live.View(ctrl.FollowIdle)
	}, 600, 400)
	t.Cleanup(tt.Close)
	open := func(after time.Duration, want bool, why string) {
		t.Helper()
		tt.Advance(after)
		tt.Frame()
		if ctrl.Screensaver.Open != want {
			t.Fatalf("screensaver open %v, want %v: %s", ctrl.Screensaver.Open, want, why)
		}
	}
	open(time.Hour, false, "it is off")
	c.Do(func() { h.prefs.Interface.ScreensaverIdle, h.backgrounded = "5m", true })
	open(time.Hour, false, "Kong is in the background")
	c.Do(func() { h.backgrounded = false })
	open(4*time.Minute, false, "Kong is in front for four minutes")
	open(2*time.Minute, true, "Kong is in front for six minutes")
	if n := tt.Timers(); n != 0 {
		t.Fatalf("%d timers go on while it shows", n)
	}
}
