package pixelart

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/cosmos"
)

// CrystalRim is the edge of a panel: a border that is lighter where light falls
// on it, tinted by focusStrength, from 0 to 1. The light is a shadow inside the
// edge, and an element has one list of them: under are those the panel casts.
func CrystalRim(dark, highContrast bool, p Palette, focusStrength float32, under ...s.BoxShadow) s.Attr {
	primary, secondary, tertiary := p.Primary, p.Secondary, p.Tertiary
	focusStrength = clamp01(focusStrength)

	if highContrast {
		if focusStrength > 0.05 {
			return s.Of(s.BorderWidth(1.25), s.BorderColor(primary.Mix(tertiary, 0.35)), shadows(under))
		}
		return s.Of(s.BorderWidth(1), s.BorderColor(p.BorderStrong), shadows(under))
	}

	if dark {
		topBorder := s.RGBA(255, 255, 255, 0.17)
		midBorder := s.RGBA(255, 255, 255, 0.07)
		botBorder := s.RGBA(255, 255, 255, 0.11)
		topCrest := s.RGBA(255, 255, 255, 0.16)
		botCrest := s.RGBA(255, 255, 255, 0.07)
		bw := float32(0.75)
		if focusStrength > 0.01 {
			bw = 1
			topBorder = topBorder.Mix(tertiary.Mix(primary, 0.35), 0.72*focusStrength)
			midBorder = midBorder.Mix(primary, 0.45*focusStrength)
			botBorder = botBorder.Mix(secondary, 0.52*focusStrength)
			topCrest = topCrest.Mix(tertiary.Mix(s.Hex("#ffffff"), 0.40), 0.35*focusStrength)
		}
		return s.Of(s.BorderWidth(bw), s.BorderColor(s.Transparent), ui.BorderGradient(ui.LinearGradient{
			Angle: 180,
			Stops: []ui.GradientStop{
				{Color: topBorder, At: 0},
				{Color: midBorder, At: 0.32},
				{Color: midBorder, At: 0.68},
				{Color: botBorder, At: 1},
			},
		}), shadows(under, s.BoxShadow{Y: 1, Color: topCrest, Inset: true}, s.BoxShadow{Y: -0.75, Color: botCrest, Inset: true}))
	}

	topBorder := s.RGBA(0, 0, 0, 0.085)
	midBorder := s.RGBA(0, 0, 0, 0.115)
	botBorder := s.RGBA(0, 0, 0, 0.095)
	topCrest := s.RGBA(255, 255, 255, 0.78)
	bw := float32(0.75)
	if focusStrength > 0.01 {
		bw = 1
		topBorder = topBorder.Mix(tertiary, 0.58*focusStrength)
		midBorder = midBorder.Mix(primary, 0.48*focusStrength)
		botBorder = botBorder.Mix(secondary, 0.45*focusStrength)
		topCrest = topCrest.Mix(tertiary, 0.12*focusStrength)
	}
	return s.Of(s.BorderWidth(bw), s.BorderColor(s.Transparent), ui.BorderGradient(ui.LinearGradient{
		Angle: 180,
		Stops: []ui.GradientStop{
			{Color: topBorder, At: 0},
			{Color: midBorder, At: 0.5},
			{Color: botBorder, At: 1},
		},
	}), shadows(under, s.BoxShadow{Y: 1, Color: topCrest, Inset: true}))
}

// shadows are those inside a panel and, under them, those that it casts.
func shadows(under []s.BoxShadow, inside ...s.BoxShadow) s.Attr {
	all := append(inside, under...)
	if len(all) == 0 {
		return s.Attr{}
	}
	return s.Shadow(all[0], all[1:]...)
}

func DrawPixelLattice(pt *ui.Painter, r ui.Rect, pitch, alpha float32, dark bool, textColor s.Color) {
	if pt == nil || pitch < 6 || r.W < pitch || r.H < pitch || alpha <= 0 {
		return
	}
	col := textColor.Alpha(alpha)
	if dark {
		col = s.RGBA(255, 255, 255, alpha)
	}
	startX := float32(math.Round(float64(r.X + pitch*0.5)))
	startY := float32(math.Round(float64(r.Y + pitch*0.5)))
	for y := startY; y < r.Y+r.H-1; y += pitch {
		for x := startX; x < r.X+r.W-1; x += pitch {
			pt.Fill(ui.Rect{X: x, Y: y, W: 1, H: 1}, col, 0)
		}
	}
}

func DrawDitherBar(pt *ui.Painter, r ui.Rect, frac float32, dark bool, primary, secondary, tertiary s.Color) {
	if pt == nil || r.W < 6 || r.H < 3 {
		return
	}
	rx := float32(math.Round(float64(r.X)))
	ry := float32(math.Round(float64(r.Y)))
	rw := float32(math.Round(float64(r.W)))
	rh := float32(math.Round(float64(r.H)))
	barRect := ui.Rect{X: rx, Y: ry, W: rw, H: rh}

	trackBg := s.RGBA(0, 0, 0, 0.075)
	trackBorder := s.RGBA(0, 0, 0, 0.13)
	tickCol := s.RGBA(0, 0, 0, 0.11)
	if dark {
		trackBg = s.RGBA(255, 255, 255, 0.08)
		trackBorder = s.RGBA(255, 255, 255, 0.12)
		tickCol = s.RGBA(255, 255, 255, 0.14)
	}
	pt.Fill(barRect, trackBg, 2)
	pt.Border(barRect, trackBorder, 0.5, 2)

	for tx := rx + 10; tx < rx+rw-6; tx += 12 {
		pt.Fill(ui.Rect{X: tx, Y: ry + rh - 2, W: 1, H: 1.5}, tickCol, 0)
	}

	frac = clamp01(frac)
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
					tFrac := clamp01((px - startX) / max(1, ditherSpan))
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

		leadX := max(rx, min(rx+rw-2, rx+fillW-2))
		coreCol := tertiary.Mix(s.Hex("#ffffff"), 0.52)
		pt.Fill(ui.Rect{X: leadX, Y: ry, W: 2, H: rh}, coreCol, 0)
	})

	leadX := max(rx, min(rx+rw-1, rx+fillW-1))
	glowAlpha := float32(0.16)
	if dark {
		glowAlpha = 0.28
	}
	if frac >= 0.75 {
		glowAlpha *= 1.45
	}
	cosmos.DrawGlow(pt, leadX, ry+rh*0.5, rh*2.4, tertiary.Mix(primary, 0.30), glowAlpha)
}

type DitherProgressBarSpec struct {
	Key             string
	Height          float32
	Frac            func() float32 // follows what it reads
	Dark            bool
	Palette         Palette
	OverridePrimary s.Color
	DisableMotion   bool
}

type StaggeredTextSpec struct {
	Key string
	// Text is followed: as it changes, its letters come in one after another.
	Text          func() string
	FontSize      float32
	Weight        int
	Color         s.Color
	MaxW          float32
	DisableMotion bool
}

// Tinted is p for a bar of another color.
func (p Palette) Tinted(col s.Color) Palette {
	p.Primary, p.Secondary, p.Tertiary = col, col.Mix(p.Tertiary, 0.35), col.Mix(s.Hex("#ffffff"), 0.35)
	return p
}

// glide is a value going to target as it changes, or being there at once where
// nothing moves, which el draws with.
func glide(el ui.Element, target func() float32, over time.Duration, still bool) *ui.Animated {
	anim := ui.Animation{Duration: over, Ease: easeOut}
	v := ui.NewAnimated(ui.Untrack(target), anim)
	ui.Watch(target, func(to, _ float32) {
		if still {
			v.Jump(to)
			return
		}
		v.Animate(to, anim)
	})
	ui.Effect(func() {
		v.Get()
		el.Repaint()
	})
	return v
}

func RenderDitherProgressBar(spec DitherProgressBarSpec) ui.Element {
	key, height, frac, dark, p := spec.Key, spec.Height, spec.Frac, spec.Dark, spec.Palette
	overridePrimary, disableMotion := spec.OverridePrimary, spec.DisableMotion
	if overridePrimary.A > 0 {
		p = p.Tinted(overridePrimary)
	}
	primary, secondary, tertiary := p.Primary, p.Secondary, p.Tertiary
	bar := ui.Box().Key(key).Style(s.Width(s.Fill), s.Height(height))
	shown := glide(bar, func() float32 { return clamp01(frac()) }, 180*time.Millisecond, disableMotion)
	bar.Draw(func(pt *ui.Painter, r ui.Rect) {
		DrawDitherBar(pt, r, shown.Peek(), dark, primary, secondary, tertiary)
	})
	return bar
}

var shakeCurve = [10][2]float32{
	{0.90, 0.65}, {-0.85, 0.25}, {0.75, -0.70}, {-0.45, 0.40}, {0.35, -0.25},
	{-0.25, 0.18}, {0.18, -0.12}, {-0.12, 0.08}, {0.06, -0.04}, {0.02, 0.00},
}

func MicroShakeOffset(now, at time.Time, amp float32, disableMotion bool) (dx, dy float32, active bool) {
	if disableMotion || at.IsZero() || amp <= 0 {
		return 0, 0, false
	}
	f := now.Sub(at).Seconds() * 60
	i := int(f)
	if f < 0 || i >= len(shakeCurve) {
		return 0, 0, false
	}
	a := shakeCurve[i]
	b := [2]float32{}
	if i+1 < len(shakeCurve) {
		b = shakeCurve[i+1]
	}
	k := float32(f - float64(i))
	dx = (a[0] + (b[0]-a[0])*k) * amp
	dy = (a[1] + (b[1]-a[1])*k) * amp
	return dx, dy, true
}

func DrawShockwaveBurst(pt *ui.Painter, ox, oy, raw, scale float32, dark bool, p Palette) {
	if pt == nil || raw < 0 || raw >= 1 || scale <= 0 {
		return
	}
	primary, secondary, tertiary := p.Primary, p.Secondary, p.Tertiary

	if raw < 0.55 {
		flashFrac := 1 - raw/0.55
		flashAlpha := flashFrac * 0.28
		if dark {
			flashAlpha = flashFrac * 0.44
		}
		cosmos.DrawGlow(pt, ox, oy, 32*scale*goldenInv*(0.45+0.55*raw), tertiary.Mix(s.Hex("#ffffff"), 0.35), flashAlpha)
	}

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

	u := float32(1 - math.Pow(1-float64(raw), 3))
	fade := 1 - raw
	sparks := [10]struct {
		dx, dy, sz float32
		col        s.Color
	}{
		{-22, -16, 3.0, primary},
		{-10, -26, 2.5, tertiary},
		{8, -25, 3.0, secondary},
		{22, -14, 2.5, primary},
		{-26, 1, 2.5, secondary},
		{24, 2, 2.5, tertiary},
		{-15, 16, 2.0, tertiary},
		{13, 17, 2.5, primary},
		{0, -30, 2.5, tertiary.Mix(s.Hex("#ffffff"), 0.30)},
		{-4, 21, 2.0, secondary},
	}
	for _, sp := range sparks {
		x := float32(math.Round(float64(ox+sp.dx*scale*u))) - sp.sz*0.5
		y := float32(math.Round(float64(oy+sp.dy*scale*u))) - sp.sz*0.5
		pt.Fill(ui.Rect{X: x, Y: y, W: sp.sz, H: sp.sz}, sp.col.Alpha(0.92*fade), 0)
	}
}

func RenderStaggeredText(spec StaggeredTextSpec) ui.Element {
	c := ui.Current()
	const (
		stagger = 14 * time.Millisecond
		runeDur = 165 * time.Millisecond
		most    = 28 // letters: a longer text changes at once
	)
	look := s.Of(s.FontSize(spec.FontSize), s.FontWeight(s.Weight(spec.Weight)))
	coming := ui.NewSignal(false)
	var since time.Time
	el := ui.Text(spec.Text).Key(spec.Key).Style(look, s.SingleLine(true), s.TextColor(func() s.Color {
		if coming.Get() {
			return s.Transparent // its letters are drawn over it
		}
		return spec.Color
	}))
	if spec.MaxW > 0 {
		el.Style(s.MaxWidth(spec.MaxW), s.Ellipsis("…"))
	}
	if spec.DisableMotion {
		return el
	}
	var runes []rune
	ui.Watch(spec.Text, func(now, before string) {
		runes = []rune(now)
		if before == "" || len(runes) == 0 || len(runes) > most {
			coming.Set(false)
			return
		}
		at := c.Now()
		since = at
		coming.Set(true)
		c.After(runeDur+stagger*time.Duration(len(runes)-1), func() {
			if since.Equal(at) {
				coming.Set(false)
			}
		})
	})
	return el.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if !coming.Peek() {
			return
		}
		p.AnimationFrame()
		for i := range runes {
			raw := clamp01(float32(p.Now().Sub(since)-stagger*time.Duration(i)) / float32(runeDur))
			k := 1 - (1-raw)*(1-raw)*(1-raw)
			x := p.ShapeText(string(runes[:i])+"|", look, 0).Width - p.ShapeText("|", look, 0).Width
			p.Text(p.ShapeText(string(runes[i]), look, 0), r.X+x, r.Y+2.6*(1-k), spec.Color.Alpha(max(0.08, k)))
		}
	})
}
