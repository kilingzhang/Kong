package main

import (
	"image"
	"math"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

var (
	hd2dGlowMu    sync.Mutex
	hd2dGlowCache = make(map[int]*ui.Bitmap)
)

// drawHD2DGlow paints a cached soft radial optical bloom halo centered at (cx, cy).
// Never schedules animation timers on its own.
func drawHD2DGlow(pt *ui.Painter, cx, cy, r float32, c ui.Color, a float32) {
	if pt == nil || r <= 0 || a <= 0 {
		return
	}
	step := int(clamp01f(a)*28 + 0.5)
	if step <= 0 {
		return
	}
	key := step<<24 | int(c.R)<<16 | int(c.G)<<8 | int(c.B)
	hd2dGlowMu.Lock()
	bmp := hd2dGlowCache[key]
	if bmp == nil {
		if len(hd2dGlowCache) > 96 {
			clear(hd2dGlowCache)
		}
		const n = 64
		img := image.NewRGBA(image.Rect(0, 0, n, n))
		alpha := float64(step) / 28.0
		for y := range n {
			for x := range n {
				dx, dy := (float64(x)+0.5)/n*2-1, (float64(y)+0.5)/n*2-1
				d2 := dx*dx + dy*dy
				v := alpha * math.Exp(-d2*4.5) * math.Max(0, 1-d2)
				i := img.PixOffset(x, y)
				img.Pix[i] = uint8(float64(c.R)*v + 0.5)
				img.Pix[i+1] = uint8(float64(c.G)*v + 0.5)
				img.Pix[i+2] = uint8(float64(c.B)*v + 0.5)
				img.Pix[i+3] = uint8(255*v + 0.5)
			}
		}
		bmp = ui.NewBitmap(img)
		hd2dGlowCache[key] = bmp
	}
	hd2dGlowMu.Unlock()
	pt.Image(bmp, ui.Rect{X: cx - r, Y: cy - r, W: 2 * r, H: 2 * r}, ui.FillBox)
}

// applyHD2DCrystalRim applies crisp optical crystal specular crests and optional
// theme-coupled focus edges without altering element layout bounds or adding timers.
func applyHD2DCrystalRim(el ui.Element, dark, highContrast bool, p uiPalette, _ float32, focusStrength float32) {
	if el == (ui.Element{}) {
		return
	}
	primary, secondary, tertiary := pixelAccents(dark, p)
	focusStrength = clamp01f(focusStrength)

	if highContrast {
		if focusStrength > 0.05 {
			el.Border(1.25, primary.Mix(tertiary, 0.35))
		} else {
			el.Border(1, p.BorderStrong)
		}
		return
	}

	if dark {
		topBorder := ui.RGBA(255, 255, 255, 0.17)
		midBorder := ui.RGBA(255, 255, 255, 0.07)
		botBorder := ui.RGBA(255, 255, 255, 0.11)
		topCrest := ui.RGBA(255, 255, 255, 0.16)
		botCrest := ui.RGBA(255, 255, 255, 0.07)
		bw := float32(0.75)
		if focusStrength > 0.01 {
			bw = 1
			topBorder = topBorder.Mix(tertiary.Mix(primary, 0.35), 0.72*focusStrength)
			midBorder = midBorder.Mix(primary, 0.45*focusStrength)
			botBorder = botBorder.Mix(secondary, 0.52*focusStrength)
			topCrest = topCrest.Mix(tertiary.Mix(ui.Hex("#ffffff"), 0.40), 0.35*focusStrength)
		}
		el.Border(bw, ui.Color{}).BorderLinearGradient(ui.LinearGradient{
			Angle: 180,
			Stops: []ui.GradientStop{
				{Color: topBorder, At: 0},
				{Color: midBorder, At: 0.32},
				{Color: midBorder, At: 0.68},
				{Color: botBorder, At: 1},
			},
		})
		el.InsetShadow(0, 1, 0, 0, topCrest).
			InsetShadow(0, -0.75, 0, 0, botCrest)
		return
	}

	topBorder := ui.RGBA(0, 0, 0, 0.085)
	midBorder := ui.RGBA(0, 0, 0, 0.115)
	botBorder := ui.RGBA(0, 0, 0, 0.095)
	topCrest := ui.RGBA(255, 255, 255, 0.78)
	bw := float32(0.75)
	if focusStrength > 0.01 {
		bw = 1
		topBorder = topBorder.Mix(tertiary, 0.58*focusStrength)
		midBorder = midBorder.Mix(primary, 0.48*focusStrength)
		botBorder = botBorder.Mix(secondary, 0.45*focusStrength)
		topCrest = topCrest.Mix(tertiary, 0.12*focusStrength)
	}
	el.Border(bw, ui.Color{}).BorderLinearGradient(ui.LinearGradient{
		Angle: 180,
		Stops: []ui.GradientStop{
			{Color: topBorder, At: 0},
			{Color: midBorder, At: 0.5},
			{Color: botBorder, At: 1},
		},
	})
	el.InsetShadow(0, 1, 0, 0, topCrest)
}

// drawHD2DPixelLattice paints low-contrast integer-snapped pixel micro-ticks
// inside crystal surfaces with zero timers.
func drawHD2DPixelLattice(pt *ui.Painter, r ui.Rect, pitch, alpha float32, dark bool, p uiPalette) {
	if pt == nil || pitch < 6 || r.W < pitch || r.H < pitch || alpha <= 0 {
		return
	}
	col := p.Text.Alpha(alpha)
	if dark {
		col = ui.RGBA(255, 255, 255, alpha)
	}
	startX := float32(math.Round(float64(r.X + pitch*0.5)))
	startY := float32(math.Round(float64(r.Y + pitch*0.5)))
	for y := startY; y < r.Y+r.H-1; y += pitch {
		for x := startX; x < r.X+r.W-1; x += pitch {
			pt.Fill(ui.Rect{X: x, Y: y, W: 1, H: 1}, col, 0)
		}
	}
}

// drawHD2DDitherBar paints a recessed arcade pixel energy gauge with Bayer 2x2
// checkerboard pixel dithering and a glowing leading core (0 idle timers).
func drawHD2DDitherBar(pt *ui.Painter, r ui.Rect, frac float32, dark bool, primary, secondary, tertiary ui.Color) {
	if pt == nil || r.W < 6 || r.H < 3 {
		return
	}
	rx := float32(math.Round(float64(r.X)))
	ry := float32(math.Round(float64(r.Y)))
	rw := float32(math.Round(float64(r.W)))
	rh := float32(math.Round(float64(r.H)))
	barRect := ui.Rect{X: rx, Y: ry, W: rw, H: rh}

	trackBg := ui.RGBA(0, 0, 0, 0.075)
	trackBorder := ui.RGBA(0, 0, 0, 0.13)
	tickCol := ui.RGBA(0, 0, 0, 0.11)
	if dark {
		trackBg = ui.RGBA(255, 255, 255, 0.08)
		trackBorder = ui.RGBA(255, 255, 255, 0.12)
		tickCol = ui.RGBA(255, 255, 255, 0.14)
	}
	pt.Fill(barRect, trackBg, 2)
	pt.Stroke(barRect, trackBorder, 2, 0.5)

	// Quiet arcade measurement ticks inside the empty track.
	for tx := rx + 10; tx < rx+rw-6; tx += 12 {
		pt.Fill(ui.Rect{X: tx, Y: ry + rh - 2, W: 1, H: 1.5}, tickCol, 0)
	}

	frac = clamp01f(frac)
	if frac <= 0 {
		return
	}
	fillW := rw * frac
	if fillW < 3 {
		fillW = min(rw, 3)
	}

	ditherSpan := min(fillW*0.36, float32(14))
	if fillW < 6 {
		ditherSpan = 0
	}
	solidW := max(float32(0), fillW-ditherSpan)

	pt.Clip(barRect, 2, func() {
		if solidW > 0 {
			pt.FillGradient(ui.Rect{X: rx, Y: ry, W: solidW, H: rh}, ui.LinearGradient{
				Angle: 90,
				Stops: []ui.GradientStop{
					{Color: primary, At: 0},
					{Color: primary.Mix(secondary, 0.55), At: 1},
				},
			}, 0)
		}
		if ditherSpan > 0 {
			const cell = float32(2)
			startX := rx + float32(math.Floor(float64(solidW/cell)))*cell
			endX := rx + fillW
			row := 0
			for py := ry; py < ry+rh; py += cell {
				ch := min(cell, ry+rh-py)
				colIdx := 0
				for px := startX; px < endX-1.5; px += cell {
					cw := min(cell, endX-px)
					tFrac := clamp01f((px - startX) / max(1, ditherSpan))
					lit := (row+colIdx)%2 == 0 || tFrac < 0.42
					if lit {
						cellCol := secondary.Mix(tertiary, tFrac*0.75).Alpha(1 - 0.35*tFrac)
						pt.Fill(ui.Rect{X: px, Y: py, W: cw, H: ch}, cellCol, 0)
					}
					colIdx++
				}
				row++
			}
		}

		// Bright leading optical core pixel edge.
		leadX := max(rx, min(rx+rw-2, rx+fillW-2))
		coreCol := tertiary.Mix(ui.Hex("#ffffff"), 0.52)
		pt.Fill(ui.Rect{X: leadX, Y: ry, W: 2, H: rh}, coreCol, 0)
	})

	// Leading-edge optical bloom (intensifies above 75% load).
	leadX := max(rx, min(rx+rw-1, rx+fillW-1))
	glowAlpha := float32(0.16)
	if dark {
		glowAlpha = 0.28
	}
	if frac >= 0.75 {
		glowAlpha *= 1.45
	}
	drawHD2DGlow(pt, leadX, ry+rh*0.5, rh*2.4, tertiary.Mix(primary, 0.30), glowAlpha)
}

func renderHD2DDitherProgressBar(
	c *ui.Context, key string, height, frac float32, dark bool, p uiPalette, overridePrimary ui.Color, disableMotion bool,
) ui.Element {
	primary, secondary, tertiary := pixelAccents(dark, p)
	if overridePrimary.A > 0 {
		primary = overridePrimary
		secondary = overridePrimary.Mix(tertiary, 0.35)
		tertiary = overridePrimary.Mix(ui.Hex("#ffffff"), 0.35)
	}
	target := clamp01f(frac)
	bar := ui.Box(c.Key(key)).FillWidth().Height(height)
	var shown float32
	if disableMotion {
		shown = bar.Jump("progress", target)
	} else {
		shown = bar.AnimateTo("progress", target, ui.Animation{Duration: 180 * time.Millisecond, Ease: pixelEaseOut})
	}
	bar.Draw(func(pt *ui.Painter, r ui.Rect) {
		drawHD2DDitherBar(pt, r, shown, dark, primary, secondary, tertiary)
	})
	return bar
}

var hd2dShakeCurve = [10][2]float32{
	{0.90, 0.65}, {-0.85, 0.25}, {0.75, -0.70}, {-0.45, 0.40}, {0.35, -0.25},
	{-0.25, 0.18}, {0.18, -0.12}, {-0.12, 0.08}, {0.06, -0.04}, {0.02, 0.00},
}

// hd2dMicroShakeOffset returns a crisp 60fps 10-frame arcade impact offset (~165ms total).
func hd2dMicroShakeOffset(now, at time.Time, amp float32, disableMotion bool) (dx, dy float32, active bool) {
	if disableMotion || at.IsZero() || amp <= 0 {
		return 0, 0, false
	}
	f := now.Sub(at).Seconds() * 60
	i := int(f)
	if f < 0 || i >= len(hd2dShakeCurve) {
		return 0, 0, false
	}
	a := hd2dShakeCurve[i]
	b := [2]float32{}
	if i+1 < len(hd2dShakeCurve) {
		b = hd2dShakeCurve[i+1]
	}
	k := float32(f - float64(i))
	dx = (a[0] + (b[0]-a[0])*k) * amp
	dy = (a[1] + (b[1]-a[1])*k) * amp
	return dx, dy, true
}

// drawHD2DShockwaveBurst paints an optical bloom flash, 12-point integer-snapped
// square-pixel shockwave ring, and 10 outward-flying pixel sparks for raw in [0, 1).
func drawHD2DShockwaveBurst(pt *ui.Painter, ox, oy, raw, scale float32, dark bool, p uiPalette) {
	if pt == nil || raw < 0 || raw >= 1 || scale <= 0 {
		return
	}
	primary, secondary, tertiary := pixelAccents(dark, p)

	// 1. Early optical bloom flash.
	if raw < 0.55 {
		flashFrac := 1 - raw/0.55
		flashAlpha := flashFrac * 0.28
		if dark {
			flashAlpha = flashFrac * 0.44
		}
		drawHD2DGlow(pt, ox, oy, 32*scale*goldenInv*(0.45+0.55*raw), tertiary.Mix(ui.Hex("#ffffff"), 0.35), flashAlpha)
	}

	// 2. Expanding 12-point square-pixel shockwave ring.
	if raw < 0.85 {
		rp := raw / 0.85
		easeRing := float32(1 - math.Pow(1-float64(rp), 2.5))
		rad := (6 + 22*easeRing) * scale
		ringAlpha := (1 - rp) * 0.82
		for i := range 12 {
			ang := 2 * math.Pi * float64(i) / 12.0
			rx := float32(math.Round(float64(ox)+math.Cos(ang)*float64(rad))) - 1
			ry := float32(math.Round(float64(oy)+math.Sin(ang)*float64(rad))) - 1
			col := primary
			switch i % 3 {
			case 1:
				col = tertiary
			case 2:
				col = secondary
			}
			pt.Fill(ui.Rect{X: rx, Y: ry, W: 2, H: 2}, col.Alpha(ringAlpha), 0)
		}
	}

	// 3. 10 outward pixel sparks with cubic ease-out deceleration.
	u := float32(1 - math.Pow(1-float64(raw), 3))
	fade := 1 - raw
	sparks := [10]struct {
		dx, dy, sz float32
		col        ui.Color
	}{
		{-22, -16, 3.0, primary},
		{-10, -26, 2.5, tertiary},
		{8, -25, 3.0, secondary},
		{22, -14, 2.5, primary},
		{-26, 1, 2.5, secondary},
		{24, 2, 2.5, tertiary},
		{-15, 16, 2.0, tertiary},
		{13, 17, 2.5, primary},
		{0, -30, 2.5, tertiary.Mix(ui.Hex("#ffffff"), 0.30)},
		{-4, 21, 2.0, secondary},
	}
	for _, sp := range sparks {
		x := float32(math.Round(float64(ox+sp.dx*scale*u))) - sp.sz*0.5
		y := float32(math.Round(float64(oy+sp.dy*scale*u))) - sp.sz*0.5
		pt.Fill(ui.Rect{X: x, Y: y, W: sp.sz, H: sp.sz}, sp.col.Alpha(0.92*fade), 0)
	}
}

// renderHD2DStaggeredText renders a quick per-rune flip-rise animation during
// active value transitions and collapses to a single plain ui.Text when settled.
func renderHD2DStaggeredText(
	c *ui.Context, key, prevText, text string, changedAt time.Time,
	fontSize float32, weight int, col ui.Color, maxW float32, disableMotion bool,
) {
	const (
		stagger = 14 * time.Millisecond
		runeDur = 165 * time.Millisecond
	)
	runes := []rune(text)
	total := runeDur
	if len(runes) > 1 {
		total += stagger * time.Duration(len(runes)-1)
	}
	since := c.Now().Sub(changedAt)
	animating := !disableMotion && !changedAt.IsZero() && prevText != "" && prevText != text &&
		since >= 0 && since < total && len(runes) > 0 && len(runes) <= 28
	if !animating {
		txt := ui.Text(c, text).FontSize(fontSize).FontWeight(weight).TextColor(col).SingleLine()
		if maxW > 0 {
			txt.MaxWidth(maxW).Ellipsis("…")
		}
		return
	}

	c.AnimationFrame()
	row := ui.Row(c.Key(key)).AlignItems(ui.Center).Shrink(0)
	if maxW > 0 {
		row.MaxWidth(maxW)
	}
	row.Children(func() {
		for i, r := range runes {
			elapsed := since - stagger*time.Duration(i)
			raw := float64(elapsed) / float64(runeDur)
			if raw < 0 {
				raw = 0
			} else if raw > 1 {
				raw = 1
			}
			// Fast ease-out curve.
			k := float32(1 - (1-raw)*(1-raw)*(1-raw))
			op := max(float32(0.08), k)
			ui.Text(c, string(r)).FontSize(fontSize).FontWeight(weight).TextColor(col).
				SingleLine().Opacity(op).Translate(0, 2.6*(1-k))
		}
	})
}
