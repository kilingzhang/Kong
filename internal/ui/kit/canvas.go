package kit

import (
	"math"

	"github.com/egoist/mygo/ui"
)

// A canvas is a surface larger than its element that is moved and zoomed:
// things on it have places in the canvas's own units, and a view says where
// those lie on screen. This file has the view and the lines between things;
// what is drawn on a canvas is its owner's.

// CanvasPoint is a place on a canvas, in the canvas's own units.
type CanvasPoint struct{ X, Y float32 }

// CanvasBounds is the room that things on a canvas take.
type CanvasBounds struct{ X0, Y0, X1, Y1 float32 }

// Empty reports whether nothing lies in the bounds.
func (b CanvasBounds) Empty() bool { return b.X1 <= b.X0 || b.Y1 <= b.Y0 }

// Add widens the bounds by a box.
func (b CanvasBounds) Add(x, y, w, h float32) CanvasBounds {
	if b.Empty() {
		return CanvasBounds{x, y, x + w, y + h}
	}
	return CanvasBounds{min(b.X0, x), min(b.Y0, y), max(b.X1, x+w), max(b.Y1, y+h)}
}

// How far a canvas zooms out and in.
const (
	CanvasMinZoom = float32(.22)
	CanvasMaxZoom = float32(2.6)
)

// CanvasView is how a canvas is looked at: a place of the canvas lies at
// O + place*Z inside its element. The zero value is not a view; NewCanvasView
// makes one.
type CanvasView struct {
	Z, OX, OY float32
	glide     *canvasGlide
}

// canvasGlide takes the view from one zoom and middle to another.
type canvasGlide struct {
	z0, cx0, cy0, z1, cx1, cy1 float32
	t, dur                     float32
}

// NewCanvasView is a view at full size with the canvas's origin in the
// element's corner.
func NewCanvasView() CanvasView { return CanvasView{Z: 1} }

// World is the place of the canvas that lies at a point of the element.
func (v *CanvasView) World(x, y float32) (float32, float32) {
	return (x - v.OX) / v.Z, (y - v.OY) / v.Z
}

// Screen is the point of the element where a place of the canvas lies.
func (v *CanvasView) Screen(wx, wy float32) (float32, float32) {
	return v.OX + wx*v.Z, v.OY + wy*v.Z
}

// ZoomAt zooms by a factor and keeps the place under a point of the element
// where it is.
func (v *CanvasView) ZoomAt(x, y, by float32) {
	z := max(CanvasMinZoom, min(v.Z*by, CanvasMaxZoom))
	v.OX, v.OY = x-(x-v.OX)*z/v.Z, y-(y-v.OY)*z/v.Z
	v.Z, v.glide = z, nil
}

// Pan moves the view by a distance on screen.
func (v *CanvasView) Pan(dx, dy float32) {
	v.OX, v.OY, v.glide = v.OX+dx, v.OY+dy, nil
}

// Look shows a place in the middle of an element of a size, at a zoom, at
// once.
func (v *CanvasView) Look(z, cx, cy, w, h float32) {
	v.Z, v.OX, v.OY, v.glide = z, w/2-cx*z, h/2-cy*z, nil
}

// GlideTo takes the view to a zoom with a place in the middle of an element
// of a size, over dur seconds.
func (v *CanvasView) GlideTo(z, cx, cy, w, h, dur float32) {
	if dur <= 0 {
		v.Look(z, cx, cy, w, h)
		return
	}
	c0x, c0y := v.World(w/2, h/2)
	v.glide = &canvasGlide{z0: v.Z, cx0: c0x, cy0: c0y, z1: z, cx1: cx, cy1: cy, dur: dur}
}

// ZoomStep zooms by a factor around the middle of an element of a size, with
// a short glide.
func (v *CanvasView) ZoomStep(by, w, h float32) {
	cx, cy := v.World(w/2, h/2)
	v.GlideTo(max(CanvasMinZoom, min(v.Z*by, CanvasMaxZoom)), cx, cy, w, h, .28)
}

// CanvasFit is the zoom and the middle at which bounds show whole in an element of
// a size, with room left around them, never larger than most.
func CanvasFit(b CanvasBounds, w, h, padX, padY, most float32) (z, cx, cy float32) {
	if b.Empty() || w <= padX || h <= padY {
		return 1, (b.X0 + b.X1) / 2, (b.Y0 + b.Y1) / 2
	}
	z = max(CanvasMinZoom, min((w-padX)/(b.X1-b.X0), (h-padY)/(b.Y1-b.Y0), most))
	return z, (b.X0 + b.X1) / 2, (b.Y0 + b.Y1) / 2
}

// Gliding reports whether the view is on its way somewhere.
func (v *CanvasView) Gliding() bool { return v.glide != nil }

// Tick moves a glide on by dt seconds for an element of a size. It reports
// whether the view moved.
func (v *CanvasView) Tick(dt, w, h float32) bool {
	g := v.glide
	if g == nil {
		return false
	}
	g.t += dt
	u := EaseSmooth(g.t / g.dur)
	z := g.z0 + (g.z1-g.z0)*u
	cx, cy := g.cx0+(g.cx1-g.cx0)*u, g.cy0+(g.cy1-g.cy0)*u
	v.Z, v.OX, v.OY = z, w/2-cx*z, h/2-cy*z
	if g.t >= g.dur {
		v.glide = nil
	}
	return true
}

// Input moves and zooms the view as the user asks: two fingers or the wheel
// move it, a pinch or the wheel with Command or Control zooms where the
// pointer is. It reports whether the event was the view's.
func (v *CanvasView) Input(ev ui.InputEvent) bool {
	switch ev.Kind {
	case ui.InputScroll:
		if ev.Mods&(ui.Ctrl|ui.Super) != 0 {
			v.ZoomAt(ev.X, ev.Y, float32(math.Exp(float64(-ev.DY*.01))))
			return true
		}
		v.Pan(-ev.DX, -ev.DY)
		return true
	case ui.InputZoom:
		v.ZoomAt(ev.X, ev.Y, ev.Scale)
		return true
	}
	return false
}

// EaseToward moves a value towards another by a rate per second, slower the
// nearer it is.
func EaseToward(cur, to, dt, rate float32) float32 {
	return cur + (to-cur)*(1-float32(math.Exp(float64(-dt*rate))))
}

// EaseSmooth starts and ends slowly, for t from 0 to 1.
func EaseSmooth(t float32) float32 {
	t = max(0, min(t, 1))
	return t * t * (3 - 2*t)
}

// EaseOutCubic starts fast and ends slowly, for t from 0 to 1.
func EaseOutCubic(t float32) float32 {
	t = 1 - max(0, min(t, 1))
	return 1 - t*t*t
}

// EaseSpring comes to 1 with a little too much on the way, for t in seconds.
func EaseSpring(t float32) float32 {
	if t >= 1.2 {
		return 1
	}
	return 1 - float32(math.Exp(float64(-7*t))*math.Cos(float64(11*t)))
}

// CanvasCurve is the line of a wire from one side of a thing to the facing
// side of another: it leaves and arrives level and bends in between.
func CanvasCurve(a, b CanvasPoint) []CanvasPoint {
	bend := max(canvasAbs(b.X-a.X)*.5, 34)
	if b.X < a.X {
		bend = max(bend, 70)
	}
	const n = 30
	out := make([]CanvasPoint, 0, n+1)
	for i := 0; i <= n; i++ {
		t := float32(i) / n
		u := 1 - t
		out = append(out, CanvasPoint{
			u*u*u*a.X + 3*u*u*t*(a.X+bend) + 3*u*t*t*(b.X-bend) + t*t*t*b.X,
			u*u*u*a.Y + 3*u*u*t*a.Y + 3*u*t*t*b.Y + t*t*t*b.Y,
		})
	}
	return out
}

// CanvasLane is the line of a wire that leaves a thing downwards or upwards,
// runs along a level lane, and comes into another thing from the same side.
// stub is the index where its first corner ends: where it meets the lane.
func CanvasLane(a, b CanvasPoint, lane float32) (pts []CanvasPoint, stub int) {
	dir, side := float32(1), float32(1)
	if lane < a.Y {
		dir = -1
	}
	if b.X > a.X {
		side = -1
	}
	rad := min(16, canvasAbs(a.X-b.X)/2, canvasAbs(lane-a.Y), canvasAbs(lane-b.Y))
	pts = []CanvasPoint{a}
	corner := func(cx, cy, from, to float32) {
		turn := to - from
		if turn > math.Pi {
			turn -= 2 * math.Pi
		}
		if turn < -math.Pi {
			turn += 2 * math.Pi
		}
		for i := 0; i <= 7; i++ {
			ang := float64(from + turn*float32(i)/7)
			pts = append(pts, CanvasPoint{cx + rad*float32(math.Cos(ang)), cy + rad*float32(math.Sin(ang))})
		}
	}
	angle := func(dx, dy float32) float32 { return float32(math.Atan2(float64(dy), float64(dx))) }
	// The first corner turns from going away from the row to going along it.
	corner(a.X-side*rad, lane-dir*rad, angle(side, 0), angle(0, dir))
	stub = len(pts) - 1
	corner(b.X+side*rad, lane-dir*rad, angle(0, dir), angle(-side, 0))
	return append(pts, b), stub
}

// CanvasAlong is the place a part f of the way along a line, f from 0 to 1.
func CanvasAlong(pts []CanvasPoint, f float32) CanvasPoint {
	if len(pts) == 0 {
		return CanvasPoint{}
	}
	total := float32(0)
	for i := 1; i < len(pts); i++ {
		total += dist32(pts[i], pts[i-1])
	}
	want := total * max(0, min(f, 1))
	for i := 1; i < len(pts); i++ {
		d := dist32(pts[i], pts[i-1])
		if want <= d && d > 0 {
			q := want / d
			return CanvasPoint{pts[i-1].X + (pts[i].X-pts[i-1].X)*q, pts[i-1].Y + (pts[i].Y-pts[i-1].Y)*q}
		}
		want -= d
	}
	return pts[len(pts)-1]
}

// CanvasNear is how far a place is from a line.
func CanvasNear(pts []CanvasPoint, x, y float32) float32 {
	best := float32(1e9)
	for i := 1; i < len(pts); i++ {
		a, b := pts[i-1], pts[i]
		dx, dy := b.X-a.X, b.Y-a.Y
		q := float32(0)
		if l := dx*dx + dy*dy; l > 0 {
			q = max(0, min(1, ((x-a.X)*dx+(y-a.Y)*dy)/l))
		}
		best = min(best, float32(math.Hypot(float64(x-a.X-q*dx), float64(y-a.Y-q*dy))))
	}
	return best
}

func canvasAbs(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func dist32(a, b CanvasPoint) float32 {
	return float32(math.Hypot(float64(a.X-b.X), float64(a.Y-b.Y)))
}
