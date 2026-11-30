package kit

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestBindTouchClickAndPressScaleReliability(t *testing.T) {
	touchPrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}

	t.Run("apply_touch_press_scale_does_not_shrink_hit_box_on_rim_tap", func(t *testing.T) {
		clicks := 0
		tt := ui.NewTesterWith(func(c *ui.Context) {
			SetWorkspacePresentation(c, true, false, false)
			ui.Column(c).Fill().Center().Children(func() {
				b := ui.ButtonBase(c.Key("rim-btn")).Size(120, 44).Radius(10).Center().Label("Rim")
				ApplyTouchPressScale(c, b, 0.92, false)
				b.OnClick(func() { clicks++ })
			})
		}, 320, 480, ui.TesterOptions{Preferences: touchPrefs})
		tt.Frame()
		tt.Frame()

		btn, ok := tt.AccessByRole(ui.RoleButton, "Rim")
		if !ok {
			t.Fatal("missing Rim button")
		}
		// 120pt wide button scaled to 0.92 would shrink 4.8pt inward on each side.
		x := btn.Bounds.X + btn.Bounds.W - 1.5
		y := btn.Bounds.Y + btn.Bounds.H/2
		tt.FingerDown(x, y)
		for range 5 {
			tt.Advance(20 * time.Millisecond)
			tt.Frame()
		}
		tt.FingerUp(x, y)
		tt.Frame()
		if clicks != 1 {
			t.Fatalf("expected rim tap with ApplyTouchPressScale to click once, got %d", clicks)
		}
	})

	t.Run("bind_touch_click_survives_drift_and_edge_roll_and_cancels_far", func(t *testing.T) {
		clicks := 0
		tt := ui.NewTesterWith(func(c *ui.Context) {
			SetWorkspacePresentation(c, true, false, false)
			ui.Column(c).Fill().Center().Children(func() {
				b := ui.ButtonBase(c.Key("fixed-btn")).Size(44, 44).Radius(22).Center().Label("Action")
				BindTouchClick(c, b, func() { clicks++ })
			})
		}, 320, 480, ui.TesterOptions{Preferences: touchPrefs})
		tt.Frame()
		tt.Frame()

		btn, ok := tt.AccessByRole(ui.RoleButton, "Action")
		if !ok {
			t.Fatal("missing Action button")
		}
		cx, cy := btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2

		// 1. 10pt drift inside button (exceeds MyGo's 8pt touchSlop) -> still clicks once.
		tt.FingerDown(cx, cy)
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		tt.FingerMove(cx+3, cy-10)
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		tt.FingerUp(cx+3, cy-10)
		tt.Frame()
		if clicks != 1 {
			t.Fatalf("expected 10pt drift inside button to click once, got %d", clicks)
		}

		// 2. Roll 6pt past right edge on lift -> still clicks once (within 18pt release slop).
		x0 := btn.Bounds.X + btn.Bounds.W - 3
		tt.FingerDown(x0, cy)
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		tt.FingerMove(btn.Bounds.X+btn.Bounds.W+6, cy)
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		tt.FingerUp(btn.Bounds.X+btn.Bounds.W+6, cy)
		tt.Frame()
		if clicks != 2 {
			t.Fatalf("expected 6pt roll past edge to click once more, got %d", clicks)
		}

		// 3. Drag far away -> cancels click.
		tt.FingerDown(cx, cy)
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		tt.FingerMove(cx-60, cy-60)
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		tt.FingerUp(cx-60, cy-60)
		tt.Frame()
		if clicks != 2 {
			t.Fatalf("expected far drag-away to cancel click, got %d", clicks)
		}
	})

	t.Run("draggable_parent_swipe_does_not_false_trigger_bind_touch_click", func(t *testing.T) {
		clicks := 0
		var dragOffset ui.Point
		tt := ui.NewTesterWith(func(c *ui.Context) {
			SetWorkspacePresentation(c, true, false, false)
			panel := ui.Column(c.Key("drag-panel")).Fill().Center()
			panel.Draggable(&dragOffset, ui.DraggableOptions{
				Axis:   ui.Horizontal,
				Bounds: &ui.Rect{W: 300},
				Rigid:  true,
			})
			panel.Children(func() {
				b := ui.ButtonBase(c.Key("hdr-back")).Size(44, 44).Radius(10).Center().Label("Back")
				BindTouchClick(c, b, func() { clicks++ })
			})
		}, 320, 480, ui.TesterOptions{Preferences: touchPrefs})
		tt.Frame()
		tt.Frame()

		btn, ok := tt.AccessByRole(ui.RoleButton, "Back")
		if !ok {
			t.Fatal("missing Back button")
		}
		// Start near the right edge of Back, drift slightly outside (<8pt), then swipe across 8pt to trigger parent Draggable.
		x0 := btn.Bounds.X + btn.Bounds.W - 2
		y0 := btn.Bounds.Y + btn.Bounds.H/2
		tt.FingerDown(x0, y0)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		tt.FingerMove(x0+5, y0)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		tt.FingerMove(x0+24, y0)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		tt.FingerUp(x0+24, y0)
		tt.Frame()
		if clicks != 0 {
			t.Fatalf("expected parent Draggable swipe to cancel Back button without clicking, got %d clicks", clicks)
		}
	})
}
