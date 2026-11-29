package main

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestSettingsControlsKeyboardDisabledAndIdentity(t *testing.T) {
	selected, other := 0, 0
	on, disabled, prepend := false, false, false
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Padding(12).Gap(12).AlignItems(ui.Start).Children(func() {
			if prepend {
				settingsSegmented(c, &other, "Extra", "Other").Label("Extra control")
			}
			settingsSegmented(c, &selected, "First", "Second", "Third").Label("Choice").Disabled(disabled)
			kit.SettingsSwitch(c, &on).Label("Enabled").Disabled(disabled)
		})
	}, 420, 200)
	tt.Key(0, ui.KeyTab)
	tt.Key(0, ui.KeyRight)
	if selected != 1 {
		t.Fatalf("arrow chose %d", selected)
	}
	info, ok := tt.AccessByRole(ui.RoleRadio, "Second")
	if !ok || !info.Checked || !info.Focused || !info.Segment {
		t.Fatalf("radio semantics: %+v", info)
	}
	prepend = true
	tt.Frame()
	info, ok = tt.AccessByRole(ui.RoleRadio, "Second")
	if !ok || !info.Focused {
		t.Fatalf("inserting another control lost focus: %+v", info)
	}
	tt.Key(0, ui.KeyEnd)
	if selected != 2 {
		t.Fatalf("End chose %d", selected)
	}
	tt.Key(0, ui.KeyTab)
	tt.Key(0, ui.KeySpace)
	if !on {
		t.Fatal("Space did not toggle switch")
	}
	info, ok = tt.AccessByRole(ui.RoleSwitch, "Enabled")
	if !ok || !info.Checked || !info.Focused {
		t.Fatalf("switch semantics: %+v", info)
	}
	disabled = true
	tt.Frame()
	tt.Key(0, ui.KeySpace)
	for _, name := range []string{"First", "Enabled"} {
		r, ok := tt.Find(name)
		if !ok {
			t.Fatalf("missing %s", name)
		}
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	}
	if selected != 2 || !on {
		t.Fatalf("disabled controls changed: %d, %v", selected, on)
	}
	info, _ = tt.AccessByRole(ui.RoleSwitch, "Enabled")
	if !info.Disabled {
		t.Fatal("disabled switch not exposed to accessibility")
	}
}

func TestSettingsSegmentedContinuousReversalAndReducedMotion(t *testing.T) {
	selected := 0
	tt := ui.NewTester(func(c *ui.Context) {
		theme := *c.Theme()
		theme.Background = ui.RGB(255, 0, 255)
		c.SetTheme(&theme)
		ui.Column(c).Padding(12).AlignItems(ui.Start).Children(func() {
			settingsSegmented(c, &selected, "Short", "A much wider label", "Last").Label("Choice")
		})
	}, 420, 100)
	center := func() float64 {
		t.Helper()
		r, ok := tt.Find("Choice")
		if !ok {
			t.Fatal("missing control")
		}
		y := int(r.Y + 10)
		total, count := 0, 0
		img := tt.Image()
		for x := int(r.X); x < int(r.X+r.W); x++ {
			col := img.RGBAAt(x, y)
			// The capsule fill (Mix(white, .96)) carries high green channel, whereas
			// both magenta background and recessed track have G near 0.
			if col.G > 200 {
				total += x
				count++
			}
		}
		if count == 0 {
			t.Fatal("selection capsule did not paint")
		}
		return float64(total) / float64(count)
	}
	start := center()
	selected = 2
	tt.Frame()
	if got := center(); math.Abs(got-start) > 1 {
		t.Fatalf("selection jumped at start: %v -> %v", start, got)
	}
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	halfway := center()
	if halfway <= start+3 {
		t.Fatalf("selection did not slide: %v -> %v", start, halfway)
	}
	selected = 0
	tt.Frame()
	if got := center(); math.Abs(got-halfway) > 1 {
		t.Fatalf("reversal jumped: %v -> %v", halfway, got)
	}
	tt.Advance(60 * time.Millisecond)
	if got := center(); got >= halfway-2 || got <= start {
		t.Fatalf("selection did not reverse continuously: start=%v mid=%v now=%v", start, halfway, got)
	}
	tt.Advance(400 * time.Millisecond)
	if got := center(); math.Abs(got-start) > 1 {
		t.Fatalf("selection did not settle: %v -> %v", start, got)
	}
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	selected = 1
	tt.Frame()
	target, _ := tt.Find("A much wider label")
	if got := center(); math.Abs(got-float64(target.X+target.W/2)) > 1 {
		t.Fatalf("reduced motion did not snap to target: %v, %+v", got, target)
	}
}

func TestSettingsSwitchCapsuleAndContinuousReversal(t *testing.T) {
	on := false
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Padding(12).AlignItems(ui.Start).Children(func() {
			kit.SettingsSwitch(c, &on).Label("Switch")
		})
	}, 100, 60)
	r, _ := tt.Find("Switch")
	if r.W != 36 || r.H != 18 {
		t.Fatalf("switch geometry: %+v", r)
	}
	center := func() float64 {
		t.Helper()
		img := tt.Image()
		total, count := 0, 0
		for x := int(r.X); x < int(r.X+r.W); x++ {
			col := img.RGBAAt(x, int(r.Y+r.H/2))
			if col.R > 248 && col.G > 248 && col.B > 248 {
				total += x
				count++
			}
		}
		if count < 17 {
			t.Fatalf("thumb became a dot: white center width=%d", count)
		}
		return float64(total) / float64(count)
	}
	start := center()
	on = true
	tt.Frame()
	tt.Advance(50 * time.Millisecond)
	tt.Frame()
	mid := center()
	if mid <= start+2 || mid >= start+10 {
		t.Fatalf("missing switch middle frame: %v -> %v", start, mid)
	}
	on = false
	tt.Frame()
	if got := center(); math.Abs(got-mid) > 1 {
		t.Fatalf("switch reversal jumped: %v -> %v", mid, got)
	}
	tt.Advance(200 * time.Millisecond)
	if got := center(); math.Abs(got-start) > 1 {
		t.Fatalf("switch failed to settle: %v -> %v", start, got)
	}
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	on = true
	tt.Frame()
	if got := center(); math.Abs(got-start-12) > 1 {
		t.Fatalf("reduced motion switch travel: %v -> %v", start, got)
	}
}

func TestSettingsSwitchPressMorph(t *testing.T) {
	on, referenceOn := false, true
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Padding(12).AlignItems(ui.Start).Children(func() {
			kit.SettingsSwitch(c, &on).Label("Switch")
			kit.SettingsSwitch(c, &referenceOn).Label("Reference")
		})
	}, 100, 100)
	r, _ := tt.Find("Switch")
	widthAt := func(r ui.Rect) int {
		img := tt.Image()
		count := 0
		for x := int(r.X); x < int(r.X+r.W); x++ {
			col := img.RGBAAt(x, int(r.Y+r.H/2))
			if col.R > 248 && col.G > 248 && col.B > 248 {
				count++
			}
		}
		return count
	}
	width := func() int { return widthAt(r) }
	referenceBounds, _ := tt.Find("Reference")
	expected := widthAt(referenceBounds)
	rest := width()
	tt.Press(r.X+r.W/2, r.Y+r.H/2)
	tt.Advance(90 * time.Millisecond)
	tt.Frame()
	pressed := width()
	if pressed < 6 || pressed > 13 {
		t.Fatalf("pressed thumb did not compress: rest=%d press=%d", rest, pressed)
	}
	tt.Release(r.X+r.W/2, r.Y+r.H/2)
	if got := width(); math.Abs(float64(got-pressed)) > 2 {
		t.Fatalf("release jumped to full thumb: %d -> %d", pressed, got)
	}
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	mid := width()
	if mid <= pressed || mid >= rest {
		t.Fatalf("thumb did not expand through intermediate shape: %d -> %d -> %d", pressed, mid, rest)
	}
	// Compare against a resting switch in the same on state. Its blue track
	// changes antialiased edge coverage versus the initial gray off track.
	tt.Advance(650 * time.Millisecond)
	if got := width(); got != expected {
		t.Fatalf("thumb did not restore: got=%d resting-on=%d", got, expected)
	}
}

func TestSettingsSegmentedReferenceTrajectory(t *testing.T) {
	selected := 0
	tt := ui.NewTester(func(c *ui.Context) {
		theme := *c.Theme()
		theme.Background = ui.RGB(255, 0, 255)
		c.SetTheme(&theme)
		ui.Column(c).Padding(12).AlignItems(ui.Start).Children(func() {
			settingsSegmented(c, &selected, "First", "Second").Label("Choice")
		})
	}, 250, 80)
	center := func() float64 {
		r, _ := tt.Find("Choice")
		img := tt.Image()
		count, total := 0, 0
		for x := int(r.X); x < int(r.X+r.W); x++ {
			col := img.RGBAAt(x, int(r.Y+10))
			if col.G > 200 {
				count++
				total += x
			}
		}
		if count == 0 {
			t.Fatal("missing capsule")
		}
		return float64(total) / float64(count)
	}
	start := center()
	target, _ := tt.Find("Second")
	distance := float64(target.X+target.W/2) - start
	selected = 1
	tt.Frame()
	// The reference app source PTS 17.933 through 18.167 has seven 33.333 ms samples.
	// This checks observed displacement rather than assuming a named easing.
	expected := []float64{.197, .495, .710, .839, .915, .954, .978}
	for i, want := range expected {
		tt.Advance(time.Second / 30)
		tt.Frame()
		got := (center() - start) / distance
		if math.Abs(got-want) > .06 {
			t.Fatalf("sample %d at %.3fs: progress=%v want~%v", i+1, float64(i+1)/30, got, want)
		}
	}
}

// settingsSegmented keeps native keyboard and accessibility semantics with a
// recessed control track and a raised spring-animated active pill.
func settingsSegmented(c *ui.Context, value *int, labels ...string) ui.Element {
	return settingsSegmentedAnim(c, ui.Animation{Spring: ui.SpringOptions{Duration: 250 * time.Millisecond}}, value, labels...)
}

func settingsSegmentedAnim(c *ui.Context, anim ui.Animation, value *int, labels ...string) ui.Element {
	return kit.SettingsSegmentedCustom(c, value, anim, 10, value, labels...)
}
