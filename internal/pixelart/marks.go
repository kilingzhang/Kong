package pixelart

import (
	"math"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// RingKind is what a RingMark says.
type RingKind uint8

const (
	// RingPart is a ring filled clockwise as far as Step of Of.
	RingPart RingKind = iota
	// RingNew is dotted: nothing has begun.
	RingNew
	// RingOpen is a whole ring around a dot.
	RingOpen
	// RingDone is a full disc with a check.
	RingDone
	RingBlocked
	RingDropped
	RingSame
	// RingStopped is a block without a ring.
	RingStopped
)

// RingMark is a mark on the 7 by 7 grid of Kong's own sign, whose ring it takes.
type RingMark struct {
	Kind     RingKind
	Step, Of int
	// Color is the mark's own, Rest that of the part of the ring that is not
	// filled, and Check what stands on the disc.
	Color, Rest, Check style.Color
}

// ringCells are the cells of the ring, clockwise from the top.
var ringCells = [16][2]int{
	{3, 0}, {4, 0}, {5, 1}, {6, 2}, {6, 3}, {6, 4}, {5, 5}, {4, 6},
	{3, 6}, {2, 6}, {1, 5}, {0, 4}, {0, 3}, {0, 2}, {1, 1}, {2, 0},
}

var ringDisc = [7]string{
	"..###..",
	".#####.",
	"#######",
	"#######",
	"#######",
	".#####.",
	"..###..",
}

// ringInside are the cells inside the ring, or without one.
func ringInside(kind RingKind) [][2]int {
	switch kind {
	case RingOpen:
		return [][2]int{{3, 3}}
	case RingBlocked:
		return [][2]int{{2, 3}, {3, 3}, {4, 3}}
	case RingDropped:
		return [][2]int{{2, 2}, {4, 2}, {3, 3}, {2, 4}, {4, 4}}
	case RingSame:
		return [][2]int{{4, 2}, {3, 3}, {2, 4}}
	case RingStopped:
		return [][2]int{{2, 2}, {3, 2}, {4, 2}, {2, 3}, {3, 3}, {4, 3}, {2, 4}, {3, 4}, {4, 4}}
	case RingDone:
		return [][2]int{{2, 3}, {3, 4}, {4, 3}, {5, 2}}
	}
	return nil
}

// ringLit is how many cells of the ring step of of fills. One that has begun
// shows it, and one that is not through never looks full.
func ringLit(step, of int) int {
	all := len(ringCells)
	if of <= 0 || step <= 0 {
		return 0
	}
	if step >= of {
		return all
	}
	return max(1, min(all-1, (all*step+of/2)/of))
}

// DrawRingMark draws m in the middle of r, in whole pixels of the screen.
func DrawRingMark(pt *ui.Painter, r ui.Rect, m RingMark) {
	scale := float64(max(pt.Scale(), 1))
	snap := func(v float32, round func(float64) float64) float32 { return float32(round(float64(v)*scale) / scale) }
	cell := max(snap(min(r.W, r.H)/7, math.Floor), 1)
	x0, y0 := snap(r.X+(r.W-7*cell)/2, math.Round), snap(r.Y+(r.H-7*cell)/2, math.Round)
	put := func(x, y int, col style.Color) {
		pt.Fill(ui.Rect{X: x0 + float32(x)*cell, Y: y0 + float32(y)*cell, W: cell, H: cell}, col, 0)
	}
	inside := m.Color
	switch m.Kind {
	case RingStopped:
	case RingDone:
		inside = m.Check
		for y, row := range ringDisc {
			for x, ch := range row {
				if ch == '#' {
					put(x, y, m.Color)
				}
			}
		}
	default:
		lit := len(ringCells)
		if m.Kind == RingPart {
			lit = ringLit(m.Step, m.Of)
		}
		for i, at := range ringCells {
			switch {
			case m.Kind == RingNew && i%2 == 1:
			case i < lit:
				put(at[0], at[1], m.Color)
			default:
				put(at[0], at[1], m.Rest)
			}
		}
	}
	for _, at := range ringInside(m.Kind) {
		put(at[0], at[1], inside)
	}
}

// RenderRingMark is DrawRingMark in a box of its own.
func RenderRingMark(size float32, m RingMark) ui.Element {
	el := ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true))
	el.Draw(func(pt *ui.Painter, r ui.Rect) { DrawRingMark(pt, r, m) })
	return el
}

// DrawDot draws a dot in the middle of r: four pixels a side without the
// corners, so that it is round at its size and square up close.
func DrawDot(pt *ui.Painter, r ui.Rect, col style.Color) {
	scale := float64(max(pt.Scale(), 1))
	side := min(r.W, r.H)
	cell := float32(max(math.Floor(float64(side)/4*scale), 1) / scale)
	x0 := float32(math.Round(float64(r.X+(r.W-4*cell)/2)*scale) / scale)
	y0 := float32(math.Round(float64(r.Y+(r.H-4*cell)/2)*scale) / scale)
	pt.Fill(ui.Rect{X: x0 + cell, Y: y0, W: 2 * cell, H: cell}, col, 0)
	pt.Fill(ui.Rect{X: x0, Y: y0 + cell, W: 4 * cell, H: 2 * cell}, col, 0)
	pt.Fill(ui.Rect{X: x0 + cell, Y: y0 + 3*cell, W: 2 * cell, H: cell}, col, 0)
}

// RenderDot is DrawDot in a box of its own, in a color or one that changes.
func RenderDot[V style.ColorValue](size float32, col V) ui.Element {
	el := ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true))
	now := ColorOf(col)
	el.Draw(func(pt *ui.Painter, r ui.Rect) { DrawDot(pt, r, ui.Untrack(now)) })
	if _, still := any(col).(style.Color); !still {
		ui.Watch(now, func(_, _ style.Color) { el.Repaint() })
	}
	return el
}

// ColorOf is what col, a color or one that changes, is at the moment.
func ColorOf[V style.ColorValue](col V) func() style.Color {
	switch c := any(col).(type) {
	case func() style.Color:
		return c
	case *ui.Signal[style.Color]:
		return c.Get
	case *ui.Memo[style.Color]:
		return c.Get
	}
	return func() style.Color { return any(col).(style.Color) }
}

// PaintBotCharacter draws a character without motion, side wide, around a point
// of a canvas.
func PaintBotCharacter(pt *ui.Painter, s BotCharacter, cx, cy, side float32) {
	cell := side / 9
	s.draw(pt, ui.Rect{X: cx - 6.5*cell, Y: cy - 7.5*cell, W: 14 * cell, H: 13 * cell}, stillBotPose(s.Mood))
}
