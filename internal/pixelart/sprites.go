package pixelart

import (
	"math"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/cosmos"
)

const goldenInv float32 = 0.618034

var easeOut = ui.CubicBezier(0.23, 1, 0.32, 1)

// Palette carries the resolved theme accent and semantic colors needed by pixel sprites and HD-2D surfaces.
type Palette struct {
	Primary       style.Color
	Secondary     style.Color
	Tertiary      style.Color
	Warning       style.Color
	Danger        style.Color
	Success       style.Color
	Text          style.Color
	BorderStrong  style.Color
	Canvas        style.Color
	SurfaceSubtle style.Color
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func mapBoolFloat(cond bool, whenTrue, whenFalse float32) float32 {
	if cond {
		return whenTrue
	}
	return whenFalse
}

// RenderKongMark is Kong's mark, a ring with a star, which twinkles while running
// holds, if given.
func RenderKongMark(size float32, dark bool, p Palette, running func() bool, disableMotion bool) ui.Element {
	primary, secondary, tertiary := p.Primary, p.Secondary, p.Tertiary
	gold := primary.Mix(p.Warning, 0.45)
	if !dark {
		gold = primary.Mix(p.Warning, 0.35)
	}
	spec := tertiary.Mix(style.RGB(245, 252, 255), 0.55)

	grid := [7]string{
		"..AA..S",
		".G...CS",
		"A......",
		"V.....V",
		"V....VA",
		".V..AA.",
		"..VAA..",
	}

	el := ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true))
	animate := moving(el, func() bool { return running != nil && !disableMotion && running() })
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		pulse := false
		if animate() {
			const interval = 260 * time.Millisecond
			pulse = loopAt(pt, 2*interval, interval) >= interval
		}
		cell := r.W / 7
		px := max(float32(1), cell*0.86)
		off := (cell - px) * 0.5
		for row := 0; row < 7; row++ {
			for col := 0; col < 7; col++ {
				var colr style.Color
				switch grid[row][col] {
				case 'A':
					colr = primary
				case 'G':
					colr = gold
				case 'V':
					colr = secondary
				case 'S':
					colr = tertiary
					if pulse {
						colr = spec
					}
				case 'C':
					colr = spec
					if pulse {
						colr = style.RGB(255, 255, 255)
					}
				default:
					continue
				}
				pt.Fill(ui.Rect{
					X: r.X + float32(col)*cell + off,
					Y: r.Y + float32(row)*cell + off,
					W: px,
					H: px,
				}, colr, 0)
			}
		}
	})
	if running != nil {
		ui.Watch(animate, func(_, _ bool) { el.Repaint() })
	}
	return el
}

func RenderOrbitSpinner(size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	c := ui.Current()
	primary, secondary, tertiary := p.Primary, p.Secondary, p.Tertiary
	core := tertiary.Mix(style.RGB(255, 255, 255), 0.35)
	if !dark {
		core = tertiary
	}

	orbit := [8][2]int{
		{2, 0}, {3, 1}, {4, 2}, {3, 3},
		{2, 4}, {1, 3}, {0, 2}, {1, 1},
	}

	el := ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true))
	animate := moving(el, func() bool { return !disableMotion && !c.Instant() })
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		step := 0
		if animate() {
			interval := 75 * time.Millisecond
			if onPhone {
				interval = 100 * time.Millisecond
			}
			step = int(loopAt(pt, 8*interval, interval) / interval)
		}
		cell := r.W / 5
		px := max(float32(1.4), cell*0.86)
		off := (cell - px) * 0.5
		fillCell := func(gx, gy int, col style.Color) {
			pt.Fill(ui.Rect{
				X: r.X + float32(gx)*cell + off,
				Y: r.Y + float32(gy)*cell + off,
				W: px,
				H: px,
			}, col, 0)
		}

		if disableMotion {
			fillCell(2, 2, primary)
			fillCell(2, 0, tertiary.Alpha(0.75))
			fillCell(4, 2, secondary.Alpha(0.75))
			fillCell(2, 4, tertiary.Alpha(0.75))
			fillCell(0, 2, secondary.Alpha(0.75))
			return
		}

		hx := r.X + (float32(orbit[step][0])+0.5)*cell
		hy := r.Y + (float32(orbit[step][1])+0.5)*cell
		centerGlowA := mapBoolFloat(dark, 0.22, 0.13)
		headGlowA := mapBoolFloat(dark, 0.28, 0.17)
		cosmos.DrawGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.56, secondary.Mix(tertiary, 0.5), centerGlowA)
		cosmos.DrawGlow(pt, hx, hy, r.W*0.36, tertiary, headGlowA)

		fillCell(2, 2, primary)
		fillCell(orbit[step][0], orbit[step][1], core)
		fillCell(orbit[(step+7)%8][0], orbit[(step+7)%8][1], secondary.Alpha(0.92))
		fillCell(orbit[(step+6)%8][0], orbit[(step+6)%8][1], primary.Alpha(0.55))
		fillCell(orbit[(step+5)%8][0], orbit[(step+5)%8][1], tertiary.Alpha(0.24))
	})
	return el
}

func RenderPlanetBadge(size float32, p Palette) ui.Element {
	primary, secondary, tertiary := p.Primary, p.Secondary, p.Tertiary
	grid := [9]string{
		".......S.",
		".S....VV.",
		"....VVAA.",
		"...VAAAA.",
		"..VAA.AA.",
		".VAAAAV..",
		".VVAAV...",
		"VV.......",
		".......A.",
	}
	el := ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true))
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		cell := r.W / 9
		px := max(float32(1.1), cell*0.86)
		off := (cell - px) * 0.5
		for row := 0; row < 9; row++ {
			for col := 0; col < 9; col++ {
				var colr style.Color
				switch grid[row][col] {
				case 'A':
					colr = primary.Alpha(0.88)
				case 'V':
					colr = secondary.Alpha(0.72)
				case 'S':
					colr = tertiary.Alpha(0.85)
				default:
					continue
				}
				pt.Fill(ui.Rect{
					X: r.X + float32(col)*cell + off,
					Y: r.Y + float32(row)*cell + off,
					W: px,
					H: px,
				}, colr, 0)
			}
		}
	})
	return el
}

func RenderStatusGlyph(status string, size float32, overrideCol style.Color, dark bool, p Palette, disableMotion bool) ui.Element {
	if status == "working" || status == "loading" {
		return RenderOrbitSpinner(size, dark, p, disableMotion)
	}
	primary, secondary, tertiary := p.Primary, p.Secondary, p.Tertiary
	var mainCol, accentCol style.Color
	var grid [7]string
	switch status {
	case "error", "danger":
		mainCol = p.Danger
		accentCol = p.Warning
		grid = [7]string{
			"..AAA..",
			".AA.AA.",
			"AA.S.AA",
			"A..S..A",
			"AA...AA",
			".AA.AA.",
			"..AAA..",
		}
	case "blocked", "warning":
		mainCol = p.Warning
		accentCol = tertiary
		grid = [7]string{
			"...A...",
			"..AAA..",
			".AA.AA.",
			"AA.S.AA",
			".AA.AA.",
			"..AAA..",
			"...A...",
		}
	case "done", "success":
		mainCol = p.Success
		accentCol = tertiary
		grid = [7]string{
			".S.....",
			"......A",
			".....AA",
			"A...AA.",
			"AA.AA..",
			".AAA...",
			"..A....",
		}
	case "available":
		mainCol = primary
		accentCol = tertiary
		grid = [7]string{
			"...A..S",
			"...A...",
			"..AAA..",
			"A.AAA.A",
			".AAAAA.",
			"..AAA..",
			"A.....A",
		}
	case "ready":
		mainCol = p.Success
		accentCol = tertiary
		grid = [7]string{
			"..AAA..",
			".AAAAA.",
			"A.AAA.A",
			"..AAA..",
			"...A...",
			"...A...",
			"A..S..A",
		}
	default:
		mainCol = tertiary
		accentCol = secondary
		grid = [7]string{
			"...A...",
			"..ASA..",
			".ASSAA.",
			"ASSSSSA",
			".AAASS.",
			"..ASA..",
			"...A...",
		}
	}
	if overrideCol.A > 0 {
		mainCol = overrideCol
	}
	el := ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true))
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		cell := r.W / 7
		px := max(float32(1.2), cell*0.86)
		off := (cell - px) * 0.5
		for row := 0; row < 7; row++ {
			for col := 0; col < 7; col++ {
				var colr style.Color
				switch grid[row][col] {
				case 'A':
					colr = mainCol
				case 'S':
					colr = accentCol
				default:
					continue
				}
				pt.Fill(ui.Rect{
					X: r.X + float32(col)*cell + off,
					Y: r.Y + float32(row)*cell + off,
					W: px,
					H: px,
				}, colr, 0)
			}
		}
	})
	return el
}

func RenderProgressRing(key string, size float32, pct func() float32, accent style.Color, disableMotion bool) ui.Element {
	box := ui.Box().Key(key).Style(style.Width(size), style.Height(size), style.NoShrink(true))
	shown := glide(box, func() float32 { return clamp01(pct() / 100) }, 200*time.Millisecond, disableMotion)
	ringCells := [12][2]int{
		{1, 0}, {2, 0}, {3, 0},
		{3, 1}, {3, 2}, {3, 3},
		{2, 3}, {1, 3}, {0, 3},
		{0, 2}, {0, 1}, {0, 0},
	}
	box.Draw(func(pt *ui.Painter, r ui.Rect) {
		frac := shown.Peek()
		cell := r.W / 4
		px := max(float32(1.4), cell*0.80)
		off := (cell - px) * 0.5
		trackCol := accent.Alpha(0.20)
		litExact := frac * float32(len(ringCells))
		litFull := int(litExact)
		litPart := litExact - float32(litFull)
		for i, rc := range ringCells {
			col := trackCol
			if i < litFull {
				col = accent
			} else if i == litFull && litPart > 0.01 {
				col = trackCol.Mix(accent, litPart)
			}
			pt.Fill(ui.Rect{
				X: r.X + float32(rc[0])*cell + off,
				Y: r.Y + float32(rc[1])*cell + off,
				W: px,
				H: px,
			}, col, 0)
		}
		coreAlpha := float32(0.32 + 0.45*frac)
		pt.Fill(ui.Rect{
			X: r.X + cell + off,
			Y: r.Y + cell + off,
			W: cell*2 - off*2,
			H: cell*2 - off*2,
		}, accent.Alpha(coreAlpha), 0)
	})
	return box
}

func RenderStateDot(size float32, base, hi style.Color, busy, disableMotion bool) ui.Element {
	el := ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true))
	animate := moving(el, func() bool { return busy && !disableMotion })
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		pulseOn := false
		if animate() {
			const interval = 240 * time.Millisecond
			pulseOn = loopAt(pt, 2*interval, interval) >= interval
		}
		cell := r.W / 3
		px := max(float32(1.4), cell*0.86)
		off := (cell - px) * 0.5
		fillCell := func(gx, gy int, col style.Color) {
			pt.Fill(ui.Rect{
				X: r.X + float32(gx)*cell + off,
				Y: r.Y + float32(gy)*cell + off,
				W: px,
				H: px,
			}, col, 0)
		}
		center := hi
		if center.A == 0 {
			center = base
		}
		if pulseOn {
			halo := center.Alpha(0.45)
			fillCell(0, 0, halo)
			fillCell(2, 0, halo)
			fillCell(0, 2, halo)
			fillCell(2, 2, halo)
		}
		fillCell(1, 0, base)
		fillCell(2, 1, base)
		fillCell(1, 2, base)
		fillCell(0, 1, base)
		if pulseOn {
			fillCell(1, 1, center.Mix(style.RGB(255, 255, 255), 0.35))
		} else {
			fillCell(1, 1, center)
		}
	})
	return el
}

func DrawCornerBrackets(pt *ui.Painter, r ui.Rect, arm float32, thick float32, col style.Color) {
	rx := float32(math.Round(float64(r.X)))
	ry := float32(math.Round(float64(r.Y)))
	rx2 := float32(math.Round(float64(r.X + r.W)))
	ry2 := float32(math.Round(float64(r.Y + r.H)))
	pt.Fill(ui.Rect{X: rx, Y: ry, W: arm, H: thick}, col, 0)
	pt.Fill(ui.Rect{X: rx, Y: ry, W: thick, H: arm}, col, 0)
	pt.Fill(ui.Rect{X: rx2 - arm, Y: ry, W: arm, H: thick}, col, 0)
	pt.Fill(ui.Rect{X: rx2 - thick, Y: ry, W: thick, H: arm}, col, 0)
	pt.Fill(ui.Rect{X: rx, Y: ry2 - thick, W: arm, H: thick}, col, 0)
	pt.Fill(ui.Rect{X: rx, Y: ry2 - arm, W: thick, H: arm}, col, 0)
	pt.Fill(ui.Rect{X: rx2 - arm, Y: ry2 - thick, W: arm, H: thick}, col, 0)
	pt.Fill(ui.Rect{X: rx2 - thick, Y: ry2 - arm, W: thick, H: arm}, col, 0)
}

func RenderChoiceBackdrop(dark bool, p Palette) ui.Element {
	bg := p.Canvas.Mix(p.SurfaceSubtle, 0.65)
	gridCol := p.Text.Alpha(0.045)
	if dark {
		bg = p.Canvas
		gridCol = p.Text.Alpha(0.04)
	}
	primary, secondary, tertiary := p.Primary, p.Secondary, p.Tertiary

	type pixelDot struct {
		fx, fy, sz, alpha float32
		col               style.Color
	}
	dots := []pixelDot{
		{0.14, 0.22, 4, 0.80, primary},
		{0.21, 0.17, 3, 0.65, secondary},
		{0.27, 0.29, 3, 0.55, primary},
		{0.18, 0.36, 4, 0.45, secondary},
		{0.34, 0.14, 2.5, 0.85, tertiary},
		{0.78, 0.20, 3, 0.85, tertiary},
		{0.84, 0.27, 4, 0.72, secondary},
		{0.73, 0.32, 3, 0.55, primary},
		{0.20, 0.76, 3, 0.62, tertiary},
		{0.13, 0.82, 4, 0.52, secondary},
		{0.74, 0.78, 4, 0.78, primary},
		{0.82, 0.71, 3, 0.85, tertiary},
		{0.88, 0.83, 3, 0.60, secondary},
		{0.52, 0.16, 2.5, 0.65, tertiary},
		{0.46, 0.85, 2.5, 0.60, primary},
	}

	el := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill))
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		pt.Fill(r, bg, 0)
		step := float32(10)
		for y := r.Y + step; y < r.Y+r.H; y += step {
			pt.Fill(ui.Rect{X: r.X, Y: y, W: r.W, H: 0.5}, gridCol, 0)
		}
		for x := r.X + step; x < r.X+r.W; x += step {
			pt.Fill(ui.Rect{X: x, Y: r.Y, W: 0.5, H: r.H}, gridCol, 0)
		}
		for _, d := range dots {
			px := r.X + d.fx*r.W - d.sz*0.5
			py := r.Y + d.fy*r.H - d.sz*0.5
			pt.Fill(ui.Rect{X: px, Y: py, W: d.sz, H: d.sz}, d.col.Alpha(d.alpha), 0)
		}
	})
	return el
}

func RenderPendingBeacon(size float32, col style.Color) ui.Element {
	n := 7
	var grid []string
	if size <= 11 {
		n = 5
		grid = []string{
			"..P..",
			".P.V.",
			"P.T.P",
			".V.P.",
			"..P..",
		}
	} else {
		grid = []string{
			"...P..S",
			"..P.P.T",
			".P...V.",
			"P..T..P",
			".V...P.",
			"..P.P..",
			"...P...",
		}
	}
	el := ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true)).IgnoreInput(true).AccessHidden(true)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		px := float32(math.Floor(float64(r.W) / float64(n)))
		if px < 1 {
			px = 1
		}
		ox := r.X + float32(math.Round(float64((r.W-px*float32(n))*0.5)))
		oy := r.Y + float32(math.Round(float64((r.H-px*float32(n))*0.5)))
		for row := 0; row < n; row++ {
			for at := 0; at < n; at++ {
				if grid[row][at] == '.' {
					continue
				}
				x := ox + float32(at)*px
				y := oy + float32(row)*px
				pt.Fill(ui.Rect{X: x, Y: y, W: px, H: px}, col, 0)
			}
		}
	})
	return el
}

func DrawTrayBackgroundAndHeader(pt *ui.Painter, cardRect ui.Rect, trayBg style.Color, hdrH, rightReserve float32, dark bool, p Palette) {
	if cardRect.W < 24 || cardRect.H < 12 {
		return
	}
	primary, secondary, tertiary := p.Primary, p.Secondary, p.Tertiary
	outer := ui.Rect{
		X: cardRect.X + 0.5,
		Y: cardRect.Y + 0.5,
		W: max(0, cardRect.W-1),
		H: cardRect.H + 16,
	}
	pt.Clip(outer, 15.5, func() {
		pt.Clip(cardRect, 0, func() {
			pt.Fill(cardRect, trayBg, 0)

			clearRight := max(float32(18), rightReserve+14)
			emptySpan := cardRect.W - clearRight - 150
			if emptySpan <= 70 {
				return
			}
			gradRect := ui.Rect{
				X: cardRect.X,
				Y: cardRect.Y,
				W: cardRect.W,
				H: min(cardRect.H, hdrH*2.2),
			}
			nebCenterX := clamp01((cardRect.W - clearRight - 72) / max(1, cardRect.W))
			nebAlpha := float32(0.036)
			if dark {
				nebAlpha = 0.085
			}
			pt.FillRadialGradient(gradRect, ui.RadialGradient{
				Center: ui.Point{X: nebCenterX, Y: 0.14},
				Radius: min(115, max(56, gradRect.W*0.18)),
				Stops: []ui.GradientStop{
					{Color: secondary.Alpha(nebAlpha), At: 0},
					{Color: tertiary.Alpha(nebAlpha * 0.42), At: 0.42},
					{Color: secondary.Alpha(0), At: 0.78},
				},
			}, 0)

			latAlpha := float32(0.018)
			latRGB := p.Text
			if dark {
				latAlpha = 0.028
				latRGB = style.RGB(255, 255, 255)
			}
			latStartX := float32(math.Round(float64(cardRect.X + cardRect.W*0.42)))
			latEndX := cardRect.X + cardRect.W - clearRight + 4
			hCap := min(cardRect.H, hdrH)
			for gx := latStartX; gx < latEndX; gx += 16 {
				if hCap > 2 {
					s1 := min(float32(14), hCap)
					pt.Fill(ui.Rect{X: gx, Y: cardRect.Y, W: 1, H: s1}, latRGB.Alpha(latAlpha), 0)
				}
				if hCap > 14 {
					s2 := min(float32(10), hCap-14)
					pt.Fill(ui.Rect{X: gx, Y: cardRect.Y + 14, W: 1, H: s2}, latRGB.Alpha(latAlpha*0.52), 0)
				}
				if hCap > 24 {
					s3 := min(float32(10), hCap-24)
					pt.Fill(ui.Rect{X: gx, Y: cardRect.Y + 24, W: 1, H: s3}, latRGB.Alpha(latAlpha*0.18), 0)
				}
			}

			type star struct {
				dxFromRightClear, yOffset, sz, aLight, aDark float32
				col                                          style.Color
				cross                                        bool
			}
			anchorRight := cardRect.X + cardRect.W - clearRight
			stars := [5]star{
				{118, 8, 2, 0.42, 0.54, primary, false},
				{96, 15, 2, 0.34, 0.44, tertiary, false},
				{70, 7, 2, 0.50, 0.64, tertiary, true},
				{46, 16, 2, 0.38, 0.48, secondary, false},
				{26, 9, 2, 0.32, 0.42, primary, false},
			}
			for _, s := range stars {
				if anchorRight-s.dxFromRightClear < cardRect.X+148 {
					continue
				}
				x := float32(math.Round(float64(anchorRight - s.dxFromRightClear)))
				y := float32(math.Round(float64(cardRect.Y + min(hCap-s.sz-2, max(float32(3), s.yOffset)))))
				a := s.aLight
				if dark {
					a = s.aDark
				}
				cFill := s.col.Alpha(a)
				pt.Fill(ui.Rect{X: x, Y: y, W: s.sz, H: s.sz}, cFill, 0)
				if s.cross {
					arm := s.col.Alpha(a * 0.46)
					pt.Fill(ui.Rect{X: x - 1, Y: y, W: 1, H: 2}, arm, 0)
					pt.Fill(ui.Rect{X: x + s.sz, Y: y, W: 1, H: 2}, arm, 0)
					pt.Fill(ui.Rect{X: x, Y: y - 1, W: 2, H: 1}, arm, 0)
					pt.Fill(ui.Rect{X: x, Y: y + s.sz, W: 2, H: 1}, arm, 0)
				}
			}
		})
	})
}
