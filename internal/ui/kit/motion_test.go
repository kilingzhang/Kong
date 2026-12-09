package kit

import (
	"testing"
	"time"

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
	selected := 0
	motionMode := MotionOff
	var activeTransitioning bool

	tt := ui.NewTester(func(c *ui.Context) {
		SetMotionContext(c, motionMode)
		activeTransitioning = false
		ui.Column(c).Size(320, 200).Children(func() {
			for i := 0; i < 2; i++ {
				row := ui.Row(c.Key(i)).Height(32).FillWidth()
				ApplyHoverColorTransition(c, row)
				ApplySmoothWidthTransition(c, row)
				row.Children(func() {
					if selected == i {
						bg := ui.Box(c.Key("sel")).Absolute().Fill().Background(ui.Hex("#e0e3ef"))
						ApplySharedSelectionMatch(c, bg, matchKey{})
						activeTransitioning = bg.Transitioning()
					}
					lbl := ui.Text(c, "Item")
					ApplyContentMorphTransition(c, lbl)
				})
			}
			banner := ui.Row(c.Key("banner")).Height(24).FillWidth()
			ApplySubtleFadeEnterExit(c, banner, -4)
		})
	}, 320, 200)

	tt.Frame()
	selected = 1
	tt.Frame()
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if activeTransitioning {
		t.Fatalf("expected zero active transition when MotionOff is active")
	}

	// Switch to Snappy mode and verify shared-element selection triggers a live transition.
	motionMode = MotionSnappy
	tt.Frame()
	selected = 0
	tt.Frame()
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if !activeTransitioning {
		t.Fatalf("expected shared selection Match to transition in Snappy mode")
	}

	// Settle the spring and confirm zero residual motion at rest.
	for range 40 {
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
	}
	if activeTransitioning {
		t.Fatalf("expected shared selection Match to settle cleanly at rest")
	}
}
