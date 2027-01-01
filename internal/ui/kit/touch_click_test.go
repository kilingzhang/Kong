package kit

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestBindTouchClickAndPressScaleReliability(t *testing.T) {
	touchPrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}

	t.Run("apply_touch_press_scale_does_not_shrink_hit_box_on_rim_tap", func(t *testing.T) {
		clicks := 0
		tt := ui.NewTesterWith(func() {
			SetWorkspacePresentation(true, false, false)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				b := ui.ButtonBase().Key("rim-btn").Style(s.Width(120), s.Height(44), s.Radius(10), s.Align(s.Center), s.Justify(s.Center)).Label("Rim")
				ApplyTouchPressScale(b, 0.92, false)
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
		tt.FingerDown(ui.Point{X: x, Y: y})
		for range 5 {
			tt.Advance(20 * time.Millisecond)
			tt.Frame()
		}
		tt.FingerUp(ui.Point{X: x, Y: y})
		tt.Frame()
		if clicks != 1 {
			t.Fatalf("expected rim tap with ApplyTouchPressScale to click once, got %d", clicks)
		}
	})

	t.Run("bind_touch_click_survives_drift_and_edge_roll_and_cancels_far", func(t *testing.T) {
		clicks := 0
		tt := ui.NewTesterWith(func() {
			SetWorkspacePresentation(true, false, false)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				b := ui.ButtonBase().Key("fixed-btn").Style(s.Width(44), s.Height(44), s.Radius(22), s.Align(s.Center), s.Justify(s.Center)).Label("Action")
				BindTouchClick(b, func() { clicks++ })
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
		tt.FingerDown(ui.Point{X: cx, Y: cy})
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		tt.FingerMove(ui.Point{X: cx + 3, Y: cy - 10})
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		tt.FingerUp(ui.Point{X: cx + 3, Y: cy - 10})
		tt.Frame()
		if clicks != 1 {
			t.Fatalf("expected 10pt drift inside button to click once, got %d", clicks)
		}

		// 2. Roll 6pt past right edge on lift -> still clicks once (within 18pt release slop).
		x0 := btn.Bounds.X + btn.Bounds.W - 3
		tt.FingerDown(ui.Point{X: x0, Y: cy})
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		tt.FingerMove(ui.Point{X: btn.Bounds.X + btn.Bounds.W + 6, Y: cy})
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		tt.FingerUp(ui.Point{X: btn.Bounds.X + btn.Bounds.W + 6, Y: cy})
		tt.Frame()
		if clicks != 2 {
			t.Fatalf("expected 6pt roll past edge to click once more, got %d", clicks)
		}

		// 3. Drag far away -> cancels click.
		tt.FingerDown(ui.Point{X: cx, Y: cy})
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		tt.FingerMove(ui.Point{X: cx - 60, Y: cy - 60})
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		tt.FingerUp(ui.Point{X: cx - 60, Y: cy - 60})
		tt.Frame()
		if clicks != 2 {
			t.Fatalf("expected far drag-away to cancel click, got %d", clicks)
		}
	})

	t.Run("draggable_parent_swipe_does_not_false_trigger_bind_touch_click", func(t *testing.T) {
		clicks := 0
		dragOffset := ui.NewSignal(ui.Point{})
		tt := ui.NewTesterWith(func() {
			SetWorkspacePresentation(true, false, false)
			panel := ui.Column().Key("drag-panel").Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center))
			panel.Draggable(dragOffset, ui.DraggableOptions{
				Axis:   s.Horizontal,
				Bounds: &ui.Rect{W: 300},
				Rigid:  true,
			})
			panel.Children(func() {
				b := ui.ButtonBase().Key("hdr-back").Style(s.Width(44), s.Height(44), s.Radius(10), s.Align(s.Center), s.Justify(s.Center)).Label("Back")
				BindTouchClick(b, func() { clicks++ })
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
		tt.FingerDown(ui.Point{X: x0, Y: y0})
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		tt.FingerMove(ui.Point{X: x0 + 5, Y: y0})
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		tt.FingerMove(ui.Point{X: x0 + 24, Y: y0})
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		tt.FingerUp(ui.Point{X: x0 + 24, Y: y0})
		tt.Frame()
		if clicks != 0 {
			t.Fatalf("expected parent Draggable swipe to cancel Back button without clicking, got %d clicks", clicks)
		}
	})
}
