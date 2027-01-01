package kit

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestMotionSnappyUsesInterruptibleSprings(t *testing.T) {
	checks := []struct {
		name string
		anim ui.Animation
	}{
		{"control", MotionControlAnim(MotionSnappy)},
		{"selection-glide", MotionSelectionGlideAnim(MotionSnappy)},
		{"popover", MotionPopoverAnim(MotionSnappy)},
		{"disclosure", MotionDisclosureAnimForMode(MotionSnappy)},
	}
	for _, tc := range checks {
		if tc.anim.Duration != 0 {
			t.Errorf("%s in Snappy mode should use a spring (Duration==0), got Duration=%v", tc.name, tc.anim.Duration)
		}
		if tc.anim.Spring.Duration <= 0 {
			t.Errorf("%s in Snappy mode should configure Spring.Duration > 0, got %v", tc.name, tc.anim.Spring.Duration)
		}
		if tc.anim.Spring.Bounce > 0.06 {
			t.Errorf("%s in Snappy mode should stay critically/micro damped (Bounce<=0.06), got %v", tc.name, tc.anim.Spring.Bounce)
		}
	}
}

func TestMotionHelpersHonorMotionOffAndAnimateInSnappy(t *testing.T) {
	type matchKey struct{}
	for _, mode := range []MotionMode{MotionOff, MotionSnappy} {
		selected, moving := ui.NewSignal(0), false
		tt := ui.NewTester(func() {
			SetMotionContext(mode)
			ui.Column().Style(s.Width(320), s.Height(200)).Children(func() {
				for i := range 2 {
					row := ui.Row().Key(i).Style(s.Height(32), s.Width(s.Fill))
					ApplyHoverColorTransition(row)
					ApplySmoothWidthTransition(row)
					row.Children(func() {
						ui.Show(func() bool { return selected.Get() == i }, func() {
							bg := ui.Box().Key("sel").Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Hex("#e0e3ef")))
							ApplySharedSelectionMatch(bg, matchKey{})
							moves := bg.Transitioning()
							ui.Effect(func() { moving = moves.Get() })
						})
						ApplyContentMorphTransition(ui.Text("Item"))
					})
				}
				ApplySubtleFadeEnterExit(ui.Row().Key("banner").Style(s.Height(24), s.Width(s.Fill)), -4)
			})
		}, 320, 200)
		tt.Frame()
		selected.Set(1)
		tt.Frame()
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		if want := mode != MotionOff; moving != want {
			t.Fatalf("motion %v: the selection moves %v, want %v", mode, moving, want)
		}
		// The spring settles, and nothing moves on at rest.
		for range 40 {
			tt.Advance(20 * time.Millisecond)
			tt.Frame()
		}
		if moving {
			t.Fatalf("motion %v: the selection does not come to rest", mode)
		}
	}
}
