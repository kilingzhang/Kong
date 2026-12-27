package kit

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

func closeTo(a, b float32) bool { return math.Abs(float64(a-b)) < 0.01 }

// Zooming keeps the place under the pointer where it is, and stops at the
// ends of the range.
func TestCanvasZoomKeepsThePlaceUnderThePointer(t *testing.T) {
	v := NewCanvasView()
	v.Pan(40, -25)
	wx, wy := v.World(300, 200)
	v.ZoomAt(300, 200, 1.7)
	if x, y := v.Screen(wx, wy); !closeTo(x, 300) || !closeTo(y, 200) || !closeTo(v.Z, 1.7) {
		t.Fatalf("after zooming the place lies at %v,%v at zoom %v", x, y, v.Z)
	}
	for range 40 {
		v.ZoomAt(300, 200, 2)
	}
	if v.Z != CanvasMaxZoom {
		t.Fatalf("zoomed in to %v", v.Z)
	}
	for range 40 {
		v.ZoomAt(300, 200, .5)
	}
	if x, y := v.Screen(wx, wy); v.Z != CanvasMinZoom || !closeTo(x, 300) || !closeTo(y, 200) {
		t.Fatalf("zoomed out to %v with the place at %v,%v", v.Z, x, y)
	}
}

// The wheel moves the view; with Command it zooms; a pinch zooms.
func TestCanvasInput(t *testing.T) {
	v := NewCanvasView()
	if !v.Input(ui.InputEvent{Kind: ui.InputScroll, DX: 10, DY: 30}) || v.OX != -10 || v.OY != -30 {
		t.Fatalf("scrolled to %v,%v", v.OX, v.OY)
	}
	if !v.Input(ui.InputEvent{Kind: ui.InputScroll, DY: -50, Mods: ui.Super, X: 100, Y: 100}) || v.Z <= 1 {
		t.Fatalf("Command and the wheel zoomed to %v", v.Z)
	}
	z := v.Z
	if !v.Input(ui.InputEvent{Kind: ui.InputZoom, Scale: .5, X: 100, Y: 100}) || !closeTo(v.Z, z/2) {
		t.Fatalf("a pinch zoomed to %v", v.Z)
	}
	if v.Input(ui.InputEvent{Kind: ui.InputPointerDown}) {
		t.Fatal("a press is not the view's")
	}
}

// A glide ends exactly where it was sent, and anything the user does ends it.
func TestCanvasGlide(t *testing.T) {
	v := NewCanvasView()
	v.GlideTo(.5, 400, 300, 800, 600, .4)
	moved := 0
	for v.Gliding() {
		if v.Tick(.05, 800, 600) {
			moved++
		}
	}
	cx, cy := v.World(400, 300)
	if moved < 8 || !closeTo(v.Z, .5) || !closeTo(cx, 400) || !closeTo(cy, 300) {
		t.Fatalf("after %d steps: zoom %v, middle %v,%v", moved, v.Z, cx, cy)
	}
	v.GlideTo(1, 0, 0, 800, 600, .4)
	v.Pan(5, 5)
	if v.Gliding() || v.Tick(.05, 800, 600) {
		t.Fatal("the view glides on after the user moved it")
	}
	v.ZoomStep(2, 800, 600)
	if !v.Gliding() {
		t.Fatal("a zoom step glides")
	}
}

// Fitting shows everything, with the room asked for, and never larger than
// allowed.
func TestCanvasFit(t *testing.T) {
	var b CanvasBounds
	b = b.Add(100, 100, 200, 80).Add(900, 300, 200, 80)
	z, cx, cy := CanvasFit(b, 600, 400, 100, 100, 1.1)
	if !closeTo(z, .5) || !closeTo(cx, 600) || !closeTo(cy, 240) {
		t.Fatalf("fit: zoom %v, middle %v,%v", z, cx, cy)
	}
	if z, _, _ := CanvasFit(CanvasBounds{}.Add(0, 0, 50, 50), 600, 400, 100, 100, 1.1); z != 1.1 {
		t.Fatalf("a small thing is shown at %v", z)
	}
	if z, _, _ := CanvasFit(CanvasBounds{}, 600, 400, 100, 100, 1.1); z != 1 {
		t.Fatalf("nothing is shown at %v", z)
	}
}

// A curve leaves and arrives level; a lane line runs along its lane; places
// along and near a line are found.
func TestCanvasLines(t *testing.T) {
	a, b := CanvasPoint{0, 0}, CanvasPoint{300, 120}
	curve := CanvasCurve(a, b)
	// It leaves nearly level: the first step rises a twentieth of its length at most.
	if curve[0] != a || curve[len(curve)-1] != b || curve[1].X <= 0 || curve[1].Y/curve[1].X > .05 {
		t.Fatalf("the curve: %v ... %v", curve[:2], curve[len(curve)-1])
	}
	mid := CanvasAlong(curve, .5)
	if !closeTo(mid.X, 150) || !closeTo(mid.Y, 60) {
		t.Fatalf("the middle of the curve: %v", mid)
	}
	if d := CanvasNear(curve, 150, 60); d > .5 {
		t.Fatalf("the middle is %v from the curve", d)
	}
	if d := CanvasNear(curve, 150, 160); d < 50 {
		t.Fatalf("a place far below is %v from the curve", d)
	}

	// A way back: out of the later node downwards, along the lane, up into
	// the earlier one.
	from, to := CanvasPoint{500, 80}, CanvasPoint{100, 80}
	lane, stub := CanvasLane(from, to, 160)
	if lane[0] != from || lane[len(lane)-1] != to || stub <= 0 || stub >= len(lane)-1 {
		t.Fatalf("the lane line: %d points, stub %d", len(lane), stub)
	}
	low := float32(0)
	for _, p := range lane {
		low = max(low, p.Y)
		if p.X < 99.9 || p.X > 500.1 {
			t.Fatalf("the lane line leaves its span at %v", p)
		}
	}
	if !closeTo(low, 160) || !closeTo(lane[stub].Y, 160) {
		t.Fatalf("the lane lies at %v, its first corner ends at %v", low, lane[stub])
	}
	if got := CanvasAlong(nil, .5); got != (CanvasPoint{}) {
		t.Fatalf("along nothing: %v", got)
	}
}

// Easing ends where it should.
func TestEasing(t *testing.T) {
	for name, f := range map[string]func(float32) float32{"smooth": EaseSmooth, "out": EaseOutCubic} {
		if f(0) != 0 || f(1) != 1 || f(2) != 1 || f(-1) != 0 || f(.5) <= .2 {
			t.Errorf("%s: %v %v %v", name, f(0), f(.5), f(1))
		}
	}
	if EaseSpring(1.2) != 1 || EaseSpring(.25) <= 1 {
		t.Errorf("the spring: %v at .25", EaseSpring(.25))
	}
	if v := EaseToward(0, 10, 1.0/60, 12); v <= 0 || v >= 10 {
		t.Errorf("toward: %v", v)
	}
}
