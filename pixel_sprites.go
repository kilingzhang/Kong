package main

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

func renderPixelKongMark(c *ui.Context, size float32, dark bool, p uiPalette, anyRunning, disableMotion bool) ui.Element {
	primary, secondary, tertiary := pixelAccents(dark, p)
	warn := p.Warning
	if warn.A == 0 {
		warn = uiColors(dark).Warning
	}
	gold := primary.Mix(warn, 0.45)
	if !dark {
		gold = primary.Mix(warn, 0.35)
	}
	spec := tertiary.Mix(ui.RGB(245, 252, 255), 0.55)

	pulse := false
	if anyRunning && !disableMotion {
		pulse = (c.Now().UnixMilli()/260)%2 == 1
		c.After(260 * time.Millisecond)
	}

	// 7x7 crisp square-pixel eclipsed ring with escaping satellite pixel.
	grid := [7]string{
		"..AA..S",
		".G...CS",
		"A......",
		"V.....V",
		"V....VA",
		".V..AA.",
		"..VAA..",
	}

	el := ui.Box(c).Size(size, size).Shrink(0)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		cell := r.W / 7
		px := max(float32(1), cell*0.86)
		off := (cell - px) * 0.5
		for row := 0; row < 7; row++ {
			for col := 0; col < 7; col++ {
				var colr ui.Color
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
						colr = ui.RGB(255, 255, 255)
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
	return el
}

func renderPixelOrbitSpinner(c *ui.Context, size float32, dark bool, p uiPalette, disableMotion bool) ui.Element {
	primary, secondary, tertiary := pixelAccents(dark, p)
	core := tertiary.Mix(ui.RGB(255, 255, 255), 0.35)
	if !dark {
		core = tertiary
	}

	orbit := [8][2]int{
		{2, 0}, {3, 1}, {4, 2}, {3, 3},
		{2, 4}, {1, 3}, {0, 2}, {1, 1},
	}

	step := 0
	if !disableMotion {
		step = int((c.Now().UnixMilli() / 75) % 8)
		c.After(75 * time.Millisecond)
	}

	el := ui.Box(c).Size(size, size).Shrink(0)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		cell := r.W / 5
		px := max(float32(1.4), cell*0.86)
		off := (cell - px) * 0.5
		fillCell := func(gx, gy int, col ui.Color) {
			pt.Fill(ui.Rect{
				X: r.X + float32(gx)*cell + off,
				Y: r.Y + float32(gy)*cell + off,
				W: px,
				H: px,
			}, col, 0)
		}

		// Static reduced-motion 5-pixel constellation cross (zero timers).
		if disableMotion {
			fillCell(2, 2, primary)
			fillCell(2, 0, tertiary.Alpha(0.75))
			fillCell(4, 2, secondary.Alpha(0.75))
			fillCell(2, 4, tertiary.Alpha(0.75))
			fillCell(0, 2, secondary.Alpha(0.75))
			return
		}

		// HD-2D optical tail halo behind the comet head and core (active mode only).
		hx := r.X + (float32(orbit[step][0])+0.5)*cell
		hy := r.Y + (float32(orbit[step][1])+0.5)*cell
		centerGlowA := mapBoolFloat(dark, 0.22, 0.13)
		headGlowA := mapBoolFloat(dark, 0.28, 0.17)
		drawHD2DGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.56, secondary.Mix(tertiary, 0.5), centerGlowA)
		drawHD2DGlow(pt, hx, hy, r.W*0.36, tertiary, headGlowA)

		// Central star pixel.
		fillCell(2, 2, primary)

		// Stepped clockwise pixel comet on the 8-point orbital perimeter.
		fillCell(orbit[step][0], orbit[step][1], core)
		fillCell(orbit[(step+7)%8][0], orbit[(step+7)%8][1], secondary.Alpha(0.92))
		fillCell(orbit[(step+6)%8][0], orbit[(step+6)%8][1], primary.Alpha(0.55))
		fillCell(orbit[(step+5)%8][0], orbit[(step+5)%8][1], tertiary.Alpha(0.24))
	})
	return el
}

func renderPixelTurnGlint(c *ui.Context, size float32, prog float32, dark bool, p uiPalette) ui.Element {
	primary, secondary, tertiary := pixelAccents(dark, p)
	el := ui.Box(c).Size(size, size).Shrink(0)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		cell := r.W / 5
		px := max(float32(1.4), cell*0.86)
		off := (cell - px) * 0.5
		env := float32(math.Sin(float64(clamp01(prog)) * math.Pi))
		fillCell := func(gx, gy int, col ui.Color) {
			pt.Fill(ui.Rect{
				X: r.X + float32(gx)*cell + off,
				Y: r.Y + float32(gy)*cell + off,
				W: px,
				H: px,
			}, col, 0)
		}
		drawHD2DGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.72, tertiary.Mix(primary, 0.35), mapBoolFloat(dark, 0.36, 0.24)*env)
		fillCell(2, 2, tertiary.Alpha(max(0.35, env)))
		if env > 0.2 {
			ray := primary.Alpha(0.9 * env)
			fillCell(2, 1, ray)
			fillCell(2, 3, ray)
			fillCell(1, 2, ray)
			fillCell(3, 2, ray)
		}
		if env > 0.55 {
			tip := secondary.Alpha(0.75 * env)
			fillCell(2, 0, tip)
			fillCell(2, 4, tip)
			fillCell(0, 2, tip)
			fillCell(4, 2, tip)
		}
		if env > 0.62 {
			diag := tertiary.Alpha(0.58 * env)
			fillCell(0, 0, diag)
			fillCell(4, 0, diag)
			fillCell(0, 4, diag)
			fillCell(4, 4, diag)
		}
	})
	return el
}

func renderPixelPlanetBadge(c *ui.Context, size float32, dark bool, p uiPalette) ui.Element {
	primary, secondary, tertiary := pixelAccents(dark, p)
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
	el := ui.Box(c).Size(size, size).Shrink(0)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		cell := r.W / 9
		px := max(float32(1.1), cell*0.86)
		off := (cell - px) * 0.5
		for row := 0; row < 9; row++ {
			for col := 0; col < 9; col++ {
				var colr ui.Color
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

func renderPixelStatusSprite(c *ui.Context, status string, size float32, dark bool, p uiPalette, disableMotion bool) ui.Element {
	return renderPixelStatusGlyph(c, status, size, ui.Color{}, dark, p, disableMotion)
}

func renderPixelStatusGlyph(c *ui.Context, status string, size float32, overrideCol ui.Color, dark bool, p uiPalette, disableMotion bool) ui.Element {
	if status == "working" || status == "loading" {
		return renderPixelOrbitSpinner(c, size, dark, p, disableMotion)
	}
	primary, secondary, tertiary := pixelAccents(dark, p)
	var mainCol, accentCol ui.Color
	var grid [7]string
	switch status {
	case "error", "danger":
		mainCol = p.Danger
		if mainCol.A == 0 {
			mainCol = uiColors(dark).Danger
		}
		accentCol = p.Warning
		if accentCol.A == 0 {
			accentCol = uiColors(dark).Warning
		}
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
		if mainCol.A == 0 {
			mainCol = uiColors(dark).Warning
		}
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
		if mainCol.A == 0 {
			mainCol = uiColors(dark).Success
		}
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
		if mainCol.A == 0 {
			mainCol = uiColors(dark).Success
		}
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
	el := ui.Box(c).Size(size, size).Shrink(0)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		cell := r.W / 7
		px := max(float32(1.2), cell*0.86)
		off := (cell - px) * 0.5
		for row := 0; row < 7; row++ {
			for col := 0; col < 7; col++ {
				var colr ui.Color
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

// renderPixelProgressRing draws a crisp 4x4 perimeter 12-cell square-pixel progress ring.
func renderPixelProgressRing(c *ui.Context, key string, size, pct float32, accent ui.Color, disableMotion bool) ui.Element {
	pct = max(0, min(100, pct))
	box := ui.Box(c.Key(key)).Size(size, size).Shrink(0)
	var shown float32
	if disableMotion {
		shown = box.Jump("pct", pct)
	} else {
		shown = box.AnimateTo("pct", pct, ui.Animation{Duration: 200 * time.Millisecond, Ease: pixelEaseOut})
	}
	frac := clamp01(shown / 100)
	ringCells := [12][2]int{
		{1, 0}, {2, 0}, {3, 0},
		{3, 1}, {3, 2}, {3, 3},
		{2, 3}, {1, 3}, {0, 3},
		{0, 2}, {0, 1}, {0, 0},
	}
	box.Draw(func(pt *ui.Painter, r ui.Rect) {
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

// renderPixelStateDot draws a crisp 3x3 square-pixel status beacon (240ms discrete pulse when busy).
func renderPixelStateDot(c *ui.Context, size float32, base, hi ui.Color, busy, disableMotion bool) ui.Element {
	pulseOn := false
	if busy && !disableMotion {
		pulseOn = (c.Now().UnixMilli()/240)%2 == 1
		c.After(240 * time.Millisecond)
	}
	el := ui.Box(c).Size(size, size).Shrink(0)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		cell := r.W / 3
		px := max(float32(1.4), cell*0.86)
		off := (cell - px) * 0.5
		fillCell := func(gx, gy int, col ui.Color) {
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
			fillCell(1, 1, center.Mix(ui.RGB(255, 255, 255), 0.35))
		} else {
			fillCell(1, 1, center)
		}
	})
	return el
}

func drawPixelCornerBrackets(pt *ui.Painter, r ui.Rect, arm float32, thick float32, col ui.Color) {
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

func renderPixelChoiceBackdrop(c *ui.Context, dark bool, p uiPalette) ui.Element {
	def := uiColors(dark)
	if p.Canvas.A == 0 {
		p = def
	}
	if p.SurfaceSubtle.A == 0 {
		p.SurfaceSubtle = def.SurfaceSubtle
	}
	if p.Text.A == 0 {
		p.Text = def.Text
	}
	bg := p.Canvas.Mix(p.SurfaceSubtle, 0.65)
	gridCol := p.Text.Alpha(0.045)
	if dark {
		bg = p.Canvas
		gridCol = p.Text.Alpha(0.04)
	}
	primary, secondary, tertiary := pixelAccents(dark, p)

	type pixelDot struct {
		fx, fy, sz, alpha float32
		col               ui.Color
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

	el := ui.Box(c).Fill()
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

// renderPixelPendingBeacon draws a crisp integer-snapped square-pixel Kong diamond/star
// beacon in the theme accent palette (0 timers).
func renderPixelPendingBeacon(c *ui.Context, size float32, dark bool, p uiPalette) ui.Element {
	primary, secondary, tertiary := pixelAccents(dark, p)
	sat := secondary
	if dark {
		sat = tertiary.Mix(ui.RGB(255, 255, 255), 0.35)
	}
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
	el := ui.Box(c).Size(size, size).Shrink(0).IgnoreInput(true).AccessHidden(true)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		px := float32(math.Floor(float64(r.W) / float64(n)))
		if px < 1 {
			px = 1
		}
		ox := r.X + float32(math.Round(float64((r.W-px*float32(n))*0.5)))
		oy := r.Y + float32(math.Round(float64((r.H-px*float32(n))*0.5)))
		for row := 0; row < n; row++ {
			for col := 0; col < n; col++ {
				var colr ui.Color
				switch grid[row][col] {
				case 'P':
					colr = primary
				case 'V':
					colr = secondary.Alpha(0.92)
				case 'T':
					colr = tertiary
				case 'S':
					colr = sat
				default:
					continue
				}
				x := ox + float32(col)*px
				y := oy + float32(row)*px
				pt.Fill(ui.Rect{X: x, Y: y, W: px, H: px}, colr, 0)
			}
		}
	})
	return el
}

// drawTrayPixelBackgroundAndHeader paints the attached tray wash clipped to top-rounded (15.5pt)
// and bottom-square corners plus a restrained Cosmic Pixel header glow, lattice, and integer-snapped
// stars in the clear upper-right space (0 timers).
func drawTrayPixelBackgroundAndHeader(pt *ui.Painter, cardRect ui.Rect, trayBg ui.Color, hdrH, rightReserve float32, dark bool, p uiPalette) {
	if cardRect.W < 24 || cardRect.H < 12 {
		return
	}
	primary, secondary, tertiary := pixelAccents(dark, p)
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
			nebCenterX := clamp01f((cardRect.W - clearRight - 72) / max(1, cardRect.W))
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

			// Ultra-faint 16pt lattice ticks fading smoothly down so there is zero hard seam at hdrH.
			latAlpha := float32(0.018)
			latRGB := p.Text
			if dark {
				latAlpha = 0.028
				latRGB = ui.RGB(255, 255, 255)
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

			// 5 integer-snapped square pixel stars + 1 anchor cross star in upper-right clear zone.
			type star struct {
				dxFromRightClear, yOffset, sz, aLight, aDark float32
				col                                          ui.Color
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

// drawTrayPixelStarMotes paints 4 sparse static pixel motes in the upper-right header whitespace (0 timers).
func drawTrayPixelStarMotes(pt *ui.Painter, r ui.Rect, dark bool, p uiPalette) {
	if r.W < 190 || r.H < 14 {
		return
	}
	primary, secondary, tertiary := pixelAccents(dark, p)
	type mote struct {
		dx, dy, sz, aLight, aDark float32
		col                       ui.Color
	}
	motes := [4]mote{
		{136, 6, 2, 0.34, 0.46, primary},
		{112, 13, 1.5, 0.28, 0.36, tertiary},
		{88, 5, 2, 0.38, 0.50, secondary},
		{68, 12, 1.5, 0.26, 0.34, primary},
	}
	for _, m := range motes {
		if m.dx >= r.W*0.45 {
			continue
		}
		x := r.X + r.W - m.dx
		y := r.Y + min(r.H-m.sz-1, max(float32(2), m.dy))
		alpha := m.aLight
		if dark {
			alpha = m.aDark
		}
		pt.Fill(ui.Rect{X: x, Y: y, W: m.sz, H: m.sz}, m.col.Alpha(alpha), 0)
	}
}
