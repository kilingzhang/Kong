package workflows

import (
	"math"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// ink draws one frame of a canvas with Kong's own painter.
type ink struct {
	d *pen
	p *ui.Painter
	b *board
	r ui.Rect
	// z is the zoom, and kz what lines and marks grow by: less than the zoom,
	// so that they stay readable from far away and fine from close.
	z, kz  float32
	ground ui.Color
	amber  ui.Color
	mono   string
}

var white = ui.Hex("#ffffff")

func (k *ink) x(wx float32) float32 { return k.r.X + k.b.view.OX + wx*k.z }
func (k *ink) y(wy float32) float32 { return k.r.Y + k.b.view.OY + wy*k.z }

func (k *ink) span(s string, size float32, weight int, col ui.Color, font string) ui.Span {
	return ui.Span{Text: s, Size: size, Weight: weight, Color: col, Font: font}
}

// text writes a line whose top is at y and returns its width.
func (k *ink) text(x, y float32, s string, size float32, weight int, col ui.Color) float32 {
	return k.textf(x, y, s, size, weight, col, "")
}

func (k *ink) textf(x, y float32, s string, size float32, weight int, col ui.Color, font string) float32 {
	if s == "" || col.A == 0 {
		return 0
	}
	w, _ := k.p.RichText(x, y-k.lift(size), 0, k.span(s, size, weight, col, font))
	return w
}

// lift is how much lower than asked the engine draws small text: its line is
// never lower than that of the theme's own text, and smaller text stands on
// that line's baseline. The canvas places text by the text's own height.
func (k *ink) lift(size float32) float32 {
	if base := k.p.Theme().FontSize; size < base {
		return (base - size) * .96
	}
	return 0
}

func (k *ink) width(s string, size float32, weight int) float32 {
	return k.widthf(s, size, weight, "")
}

func (k *ink) widthf(s string, size float32, weight int, font string) float32 {
	w, _ := k.p.MeasureText(0, k.span(s, size, weight, k.d.p.Text, font))
	return w
}

func (k *ink) centred(cx, y float32, s string, size float32, weight int, col ui.Color) {
	k.text(cx-k.width(s, size, weight)/2, y, s, size, weight, col)
}

// fit cuts a line so that it takes no more than the room it has.
func (k *ink) fit(s string, size float32, weight int, font string, room float32) string {
	if room <= 0 {
		return ""
	}
	if k.widthf(s, size, weight, font) <= room {
		return s
	}
	r := []rune(s)
	// Halve towards what fits, then take single letters off.
	lo, hi := 0, len(r)
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		if k.widthf(string(r[:mid])+"…", size, weight, font) <= room {
			lo = mid
		} else {
			hi = mid
		}
	}
	return string(r[:lo]) + "…"
}

func (k *ink) icon(ic kit.IconRef, cx, cy, size float32, col ui.Color) {
	if ic.SVG != nil {
		k.p.Icon(ic.SVG, ui.Rect{X: cx - size/2, Y: cy - size/2, W: size, H: size}, col)
	}
}

func (k *ink) disc(cx, cy, r float32, col ui.Color) {
	var c ui.Path
	c.Circle(cx, cy, r)
	k.p.FillPath(&c, col)
}

func (k *ink) ring(cx, cy, r, width float32, col ui.Color) {
	var c ui.Path
	c.Circle(cx, cy, r)
	k.p.StrokePath(&c, width, col)
}

// line makes a path through places of the canvas.
func (k *ink) line(pts []kit.CanvasPoint) *ui.Path {
	var path ui.Path
	for i, q := range pts {
		if i == 0 {
			path.MoveTo(k.x(q.X), k.y(q.Y))
		} else {
			path.LineTo(k.x(q.X), k.y(q.Y))
		}
	}
	return &path
}

// tick draws a check mark around a point.
func (k *ink) tick(cx, cy, r, width float32, col ui.Color) {
	var t ui.Path
	t.MoveTo(cx-r*.92, cy+r*.06).LineTo(cx-r*.28, cy+r*.72).LineTo(cx+r*.98, cy-r*.7)
	k.p.StrokePath(&t, width, col)
}

// cross draws an x around a point.
func (k *ink) cross(cx, cy, r, width float32, col ui.Color) {
	k.p.Line(cx-r, cy-r, cx+r, cy+r, width, col)
	k.p.Line(cx+r, cy-r, cx-r, cy+r, width, col)
}

// spinner draws a part of a circle that turns. Without motion it stands.
func (k *ink) spinner(cx, cy, r, width float32, col ui.Color) {
	turn := float64(k.b.clock * 6.5)
	if k.d.still {
		turn = -1.2
	}
	var arc ui.Path
	for i := 0; i <= 20; i++ {
		ang := turn + float64(i)/20*4.4
		px, py := cx+r*float32(math.Cos(ang)), cy+r*float32(math.Sin(ang))
		if i == 0 {
			arc.MoveTo(px, py)
		} else {
			arc.LineTo(px, py)
		}
	}
	k.ring(cx, cy, r, width, col.Alpha(.18))
	k.p.StrokePath(&arc, width, col)
}

// beat goes from 0 to 1 and back, about once in a second and a half. Without
// motion it stands in the middle.
func (k *ink) beat() float32 {
	if k.d.still {
		return .5
	}
	return float32(.5 + .5*math.Sin(float64(k.b.clock*4.2)))
}

func roundRect(x, y, w, h, r float32) *ui.Path {
	const q = float32(.5523)
	r = min(r, w/2, h/2)
	var p ui.Path
	p.MoveTo(x+r, y)
	p.LineTo(x+w-r, y).CubeTo(x+w-r+r*q, y, x+w, y+r-r*q, x+w, y+r)
	p.LineTo(x+w, y+h-r).CubeTo(x+w, y+h-r+r*q, x+w-r+r*q, y+h, x+w-r, y+h)
	p.LineTo(x+r, y+h).CubeTo(x+r-r*q, y+h, x, y+h-r+r*q, x, y+h-r)
	p.LineTo(x, y+r).CubeTo(x, y+r-r*q, x+r-r*q, y, x+r, y)
	p.Close()
	return &p
}

// head is the arrow at the end of a line.
func (k *ink) head(pts []kit.CanvasPoint, col ui.Color, size float32) {
	if len(pts) < 2 {
		return
	}
	b, a := pts[len(pts)-1], pts[len(pts)-2]
	dx, dy := b.X-a.X, b.Y-a.Y
	l := float32(math.Hypot(float64(dx), float64(dy)))
	if l == 0 {
		return
	}
	dx, dy = dx/l, dy/l
	// A wire comes into its node level, whatever the last piece of its curve.
	if dy < .6 && dy > -.6 {
		dx, dy = 1, 0
		if b.X < a.X-2 {
			dx = -1
		}
	}
	tx, ty := k.x(b.X)-dx*1.5, k.y(b.Y)-dy*1.5
	var tip ui.Path
	tip.MoveTo(tx, ty).LineTo(tx-dx*size-dy*size*.62, ty-dy*size+dx*size*.62).LineTo(tx-dx*size+dy*size*.62, ty-dy*size-dx*size*.62).Close()
	col.A = uint8(min(255, float32(col.A)*1.5))
	k.p.FillPath(&tip, col)
}

// spot remembers where something that can be pressed was drawn, in the
// canvas's own measure, for the pointer.
func (k *ink) spot(name string, r ui.Rect) {
	r.X -= k.r.X
	r.Y -= k.r.Y
	k.b.spots[name] = r
}

// on reports whether the pointer is on a spot.
func (b *board) on(name string) bool {
	r, ok := b.spots[name]
	return ok && b.ptr.over && b.ptr.x >= r.X && b.ptr.x <= r.X+r.W && b.ptr.y >= r.Y && b.ptr.y <= r.Y+r.H
}

func mix(a, b, t float32) float32 { return a + (b-a)*t }
