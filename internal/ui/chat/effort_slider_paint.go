package chat

import (
	"image"
	"image/color"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// pixelBrainSprite is a 16x13 pixel-art brain inspired by mygo/examples/effort-slider:
// O = outline, S = cortex fold shade, G = fissure shadow, F = main fill, H = top highlight.
var pixelBrainSprite = []string{
	"....OOO..OOO....",
	"..OOHFFOOHFFOO..",
	".OHFFFFGGFFFFFO.",
	".OFFSSGGGGSSFFO.",
	"OHFFOFFFFFFOFFHO",
	"OFSFFGGGGGGFFSFO",
	"OFFGGFFFFFFGGFFO",
	"OFSFFGGSSGGFFSFO",
	"OFFFFSSGGSSFFFFO",
	".OFFOFFFFFFOFFO.",
	".OSSFFFGGFFFSSO.",
	"..OOOSSGGSSOOO..",
	".....OOOOOO.....",
}

type effortTrackBitmapCache struct {
	baseBmp  *ui.Bitmap
	baseCols int
	baseRows int
	baseDark bool
	baseCol  s.Color
}

// effortPaintOpts is what the parts of the slider are painted with.
type effortPaintOpts struct {
	trackX, trackY, trackW, trackH float32
	cx, cy, thumbX                 float32
	// g is how far the highest stop is lit, and secs how long it is.
	g    float32
	secs float64
	dark bool
	pal  kit.Palette
	// still is for a window that does not move.
	still bool
}

// paint draws the slider: a track of pixels, filled up to a small brain, which
// stars surround at the highest stop.
func (e effortSlider) paint(pt *ui.Painter, r ui.Rect) {
	st, p, tones, dark, still := e.State, e.P, e.Tones, e.T.Dark, kit.MotionContextDisabled()
	now, last, rec := pt.Now(), e.last(), e.rec()
	pos, moving := st.Thumb(now, still)
	g := st.GalaxyLevel(now, still)
	lit := !st.galaxyAt.IsZero() && st.galaxyLeft.IsZero()
	running := !still && (moving || st.holding ||
		!st.galaxyLeft.IsZero() && now.Sub(st.galaxyLeft) < effortGalaxyOut || lit && now.Sub(st.galaxyAt) < effortBurstDur)
	secs := 0.0
	if running {
		pt.AnimationFrame()
		if !st.galaxyAt.IsZero() {
			secs = now.Sub(st.galaxyAt).Seconds()
		}
	}
	top, mid, usable := r.Y+(r.H-effortTrackHeight)/2, r.Y+r.H/2, max(0, r.W-2*EffortStopInset)
	part := func(at float32) float32 {
		if last < 1 {
			return 1
		}
		return max(0, min(1, at/float32(last)))
	}
	thumb := r.X + EffortStopInset + usable*part(float32(pos))

	pt.Fill(ui.Rect{X: r.X, Y: top, W: r.W, H: effortTrackHeight}, tones.CardBorder, 5)
	ground := e.surf().SegmentTrackBg
	if ground.A < 5 {
		ground = p.SurfaceSubtle
	}
	pt.Fill(ui.Rect{X: r.X + 1, Y: top + 1, W: max(0, r.W-2), H: effortTrackHeight - 2}, ground, 4)
	if cols := max(0, int((r.W-4)/effortPixelPitch)); cols > 0 {
		if grid := ensureEffortBaseGridBitmap(&st.bmpCache, cols, 5, dark, tones.Rail.Alpha(0.26)); grid != nil {
			pt.Image(grid, ui.Rect{X: r.X + 2.5, Y: top + 1.5, W: float32(cols) * effortPixelPitch, H: 5 * effortPixelPitch}, ui.FillBox)
		}
	}
	e.paintFill(pt, r, top, thumb)

	primary, secondary, tertiary := kit.PixelAccents(dark, p)
	if g > 0.005 {
		shown := g
		if still {
			shown = 1
		} else if lit {
			shown = min(float32(now.Sub(st.galaxyAt))/float32(effortTrackIn), 1)
		}
		drawEffortGalaxyTrack(pt, effortPaintOpts{
			trackX: r.X, trackY: top, trackW: r.W, trackH: effortTrackHeight,
			thumbX: thumb, g: shown, secs: secs, dark: dark, pal: p, still: still,
		})
	}
	// The stops: a dot each, and a bar at the recommended one.
	for i := range last + 1 {
		x := r.X + EffortStopInset
		if last >= 1 {
			x += usable * float32(i) / float32(last)
		}
		filled := x < thumb-7
		if i == rec {
			bar := tones.Tertiary.Alpha(0.85)
			if g > 0.005 {
				bar = bar.Mix(p.Text.Mix(secondary, 0.35).Alpha(0.75), g)
			} else if filled {
				bar = p.AccentOnSolid.Alpha(0.82)
			}
			pt.Fill(ui.Rect{X: x - 1.5, Y: mid - 4, W: 3, H: 8}, bar, 0)
			continue
		}
		dot := tones.Tertiary.Alpha(0.62)
		if filled {
			dot = p.AccentOnSolid.Alpha(0.72)
		}
		if g > 0.005 {
			dot = dot.Alpha(1 - g)
		}
		if dot.A > 5 {
			pt.Fill(ui.Rect{X: x - 1.5, Y: mid - 1.5, W: 3, H: 3}, dot, 0)
		}
	}

	const plain, grown float32 = 24, 31 // how wide the brain is, and at the highest stop
	size, rays := float32(1), effortPaintOpts{cx: thumb, cy: mid, g: g, secs: secs, dark: dark, pal: p, still: still}
	if g > 0.005 {
		size = 1 + (grown/plain-1)*effortBackOut(g)
		drawEffortRays(pt, rays)
		kit.DrawHD2DGlow(pt, thumb, mid, 30, primary.Mix(secondary, 0.65), 0.36*g)
	}
	drawEffortPixelBrain(pt, thumb, mid, plain*size, g, dark, p)
	if g > 0.005 {
		drawEffortSparkles(pt, rays)
	}
	if running && lit {
		since := now.Sub(st.galaxyAt)
		drawEffortBurst(pt, thumb, mid, float32(since)/float32(effortBurstDur), dark, p)
		if k := float32(since) / float32(effortFlashDur); k < 1 {
			kit.DrawHD2DGlow(pt, thumb, mid, 36, tertiary.Mix(s.Hex("#ffffff"), 0.82), 0.52*float32(math.Pow(float64(1-k), 1.6)))
		}
	}
}

// paintFill fills the track up to the thumb with pixels, the denser the closer.
func (e effortSlider) paintFill(pt *ui.Painter, r ui.Rect, top, thumb float32) {
	end, accent := min(r.X+r.W-2, thumb-6), e.P.Accent
	if end <= r.X+3 {
		return
	}
	span := max(effortPixelPitch, end-(r.X+2))
	for col := range max(0, int(span/effortPixelPitch)) {
		x := r.X + 2 + float32(col)*effortPixelPitch
		u := (x - (r.X + 2)) / span
		tone := accent.Alpha(0.30 + 0.60*u)
		if u > 0.72 {
			tone = accent.Mix(s.RGB(255, 255, 255), 0.18*(u-0.72)/0.28).Alpha(0.78 + 0.18*u)
		}
		for row := range 5 {
			y := top + 1.5 + float32(row)*effortPixelPitch
			if y+3 <= top+effortTrackHeight-1 && (col > 1 || effortPixelHash(col, row, 17) < 0.55+0.4*u) {
				pt.Fill(ui.Rect{X: x, Y: y, W: 3, H: 3}, tone, 0)
			}
		}
	}
}

func ensureEffortBaseGridBitmap(cache *effortTrackBitmapCache, cols, rows int, dark bool, col s.Color) *ui.Bitmap {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	if cache.baseBmp != nil && cache.baseCols == cols && cache.baseRows == rows && cache.baseDark == dark && cache.baseCol == col {
		return cache.baseBmp
	}
	const scale = 2
	const pitchPx = int(effortPixelPitch) * scale // 8px per grid cell
	imgW := cols * pitchPx
	imgH := rows * pitchPx
	img := image.NewNRGBA(image.Rect(0, 0, imgW, imgH))
	dot := color.NRGBA{R: col.R, G: col.G, B: col.B, A: col.A}
	for c := range cols {
		for r := range rows {
			if float32(r*4) >= effortTrackHeight-2.5 {
				continue
			}
			if effortPixelHash(c, r, 21) >= 0.38 {
				continue
			}
			x0 := c * pitchPx
			y0 := r * pitchPx
			for dy := range 4 {
				for dx := range 4 {
					img.SetNRGBA(x0+dx, y0+dy, dot)
				}
			}
		}
	}
	bmp := ui.NewBitmap(img).Pixelated()
	cache.baseBmp = bmp
	cache.baseCols = cols
	cache.baseRows = rows
	cache.baseDark = dark
	cache.baseCol = col
	return bmp
}

func drawEffortPixelBrain(p *ui.Painter, cx, cy, width, galaxyBlend float32, dark bool, pal kit.Palette) {
	rows := len(pixelBrainSprite)
	cols := len(pixelBrainSprite[0])
	px := width / float32(cols)
	x0 := float32(math.Round(float64(cx-width/2)*2)) / 2
	y0 := float32(math.Round(float64(cy-px*float32(rows)/2)*2)) / 2

	primary, secondary, tertiary := kit.PixelAccents(dark, pal)
	white := s.Hex("#ffffff")
	black := s.Hex("#000000")

	normalOutline := primary.Mix(black, 0.76)
	normalFill := primary.Mix(white, 0.36)
	if dark {
		normalOutline = primary.Mix(black, 0.82)
		normalFill = primary.Mix(white, 0.28)
	}
	normalShade := normalFill.Mix(normalOutline, 0.34)
	normalFissure := normalFill.Mix(normalOutline, 0.68)
	normalHi := normalFill.Mix(white, 0.64)

	galOutline := secondary.Mix(black, 0.72)
	galLeft := primary.Mix(tertiary, 0.65)
	galRight := secondary.Mix(white, 0.18)

	for r, line := range pixelBrainSprite {
		for col := 0; col < len(line); col++ {
			ch := line[col]
			if ch == '.' {
				continue
			}
			u := float32(col) / float32(cols-1)
			galFill := galLeft.Mix(galRight, u)
			galShade := galFill.Mix(galOutline, 0.36)
			galFissure := galFill.Mix(galOutline, 0.72)
			galHi := tertiary.Mix(white, 0.78)

			var normC, galC s.Color
			switch ch {
			case 'O':
				normC, galC = normalOutline, galOutline
			case 'G':
				normC, galC = normalFissure, galFissure
			case 'S':
				normC, galC = normalShade, galShade
			case 'H':
				normC, galC = normalHi, galHi
			default: // 'F'
				normC, galC = normalFill, galFill
			}
			c := normC
			if galaxyBlend > 0.005 {
				c = normC.Mix(galC, galaxyBlend)
			}
			rx := x0 + float32(col)*px
			ry := y0 + float32(r)*px
			p.Fill(ui.Rect{X: rx, Y: ry, W: px + 0.04, H: px + 0.04}, c, 0)
		}
	}
}

func drawEffortGalaxyTrack(p *ui.Painter, o effortPaintOpts) {
	trackX, trackY, trackW, trackH, thumbX, g, secs, dark, pal, still :=
		o.trackX, o.trackY, o.trackW, o.trackH, o.thumbX, o.g, o.secs, o.dark, o.pal, o.still
	end := min(trackX+trackW-1, thumbX-6)
	if end <= trackX+2 || g <= 0 {
		return
	}
	w := end - (trackX + 1)
	primary, secondary, tertiary := kit.PixelAccents(dark, pal)
	white := s.Hex("#ffffff")
	black := s.Hex("#000000")
	warn := pal.Warning
	if warn.A == 0 {
		warn = kit.Colors(dark).Warning
	}
	deepFrom := pal.Canvas.Mix(secondary, 0.18).Mix(black, 0.45).Alpha(g)
	deepTo := primary.Mix(secondary.Mix(black, 0.38), 0.72).Alpha(g)
	p.FillGradient(ui.Rect{X: trackX + 1, Y: trackY + 1, W: w, H: trackH - 2},
		ui.LinearGradient{From: deepFrom, To: deepTo, Angle: 90, Oklab: true}, 4)

	pixelColors := []s.Color{
		primary.Mix(white, 0.24),
		secondary.Mix(white, 0.22),
		secondary,
		secondary.Mix(tertiary, 0.45),
		tertiary,
		tertiary.Mix(white, 0.30),
		primary.Mix(warn, 0.45).Mix(white, 0.25),
		tertiary.Mix(white, 0.82),
	}
	cols := max(0, int((end-(trackX+2))/effortPixelPitch))
	for c := range cols {
		x := trackX + 2 + float32(c)*effortPixelPitch
		u := (x - (trackX + 2)) / max(1, end-(trackX+2))
		for r := range 5 {
			if effortPixelHash(c, r, 0) > 0.45+u {
				continue
			}
			bright := 0.16 + 0.84*effortSmoothstep(0.28, 0.96, u)
			wave := float32(0.78)
			if !still {
				wave = 0.5 + 0.5*effortShimmer(c, r, secs)
			}
			a := bright * wave * g
			if a < 0.03 {
				continue
			}
			col := pixelColors[int(effortPixelHash(c, r, 4)*float32(len(pixelColors)))%len(pixelColors)]
			py := trackY + 1.5 + float32(r)*effortPixelPitch
			if py+3 <= trackY+trackH-1 {
				p.Fill(ui.Rect{X: x, Y: py, W: 3, H: 3}, col.Alpha(a), 0)
			}
		}
	}
}

func drawEffortRays(p *ui.Painter, o effortPaintOpts) {
	cx, cy, g, secs, dark, pal, still := o.cx, o.cy, o.g, o.secs, o.dark, o.pal, o.still
	const rays = 14
	const startD = float32(14)
	primary, secondary, tertiary := kit.PixelAccents(dark, pal)
	rayColors := []s.Color{
		tertiary.Mix(pal.Muted, 0.25),
		primary.Mix(secondary, 0.55),
		secondary.Mix(pal.Muted, 0.45),
	}
	for i := range rays {
		angle := (float64(i) + 0.4*float64(effortPixelHash(i, 0, 5))) * 2 * math.Pi / rays
		length := 8 + 20*effortPixelHash(i, 0, 6)*effortPixelHash(i, 0, 12)
		sin, cos := math.Sincos(angle)
		for d := startD; d < startD+length; d += 2.5 {
			k := (d - startD) / length
			lit := float32(0.75)
			if !still {
				lit = 0.4 + 0.6*effortTwinkle(i, int(d), secs*1.6)
			}
			a := (1 - k) * 0.65 * lit * g
			if a < 0.03 {
				continue
			}
			col := rayColors[int(effortPixelHash(i, int(d), 7)*float32(len(rayColors)))%len(rayColors)]
			x, y := cx+d*float32(cos), cy+d*float32(sin)
			p.Fill(ui.Rect{X: x - 0.75, Y: y - 0.75, W: 1.5, H: 1.5}, col.Alpha(a), 0)
		}
	}
}

func drawEffortBurst(p *ui.Painter, cx, cy, k float32, dark bool, pal kit.Palette) {
	if k <= 0 || k >= 1 {
		return
	}
	primary, secondary, tertiary := kit.PixelAccents(dark, pal)
	white := s.Hex("#ffffff")
	burstColors := []s.Color{
		primary,
		tertiary,
		white,
		primary.Mix(secondary, 0.45).Mix(white, 0.22),
		secondary,
	}
	const n = 24
	e := float32(1 - math.Pow(float64(1-k), 3))
	for i := range n {
		angle := (float64(i) + 0.3*float64(effortPixelHash(i, 1, 8))) * 2 * math.Pi / n
		rad := 11 + (6+12*effortPixelHash(i, 1, 9))*e
		sin, cos := math.Sincos(angle)
		col := burstColors[i%len(burstColors)]
		x, y := cx+rad*float32(cos)*1.05, cy+rad*float32(sin)*0.95
		p.Fill(ui.Rect{X: x - 1, Y: y - 1, W: 2, H: 2}, col.Alpha(1-k*k), 0)
	}
}

func drawEffortSparkles(p *ui.Painter, o effortPaintOpts) {
	cx, cy, g, secs, dark, pal, still := o.cx, o.cy, o.g, o.secs, o.dark, o.pal, o.still
	_, _, tertiary := kit.PixelAccents(dark, pal)
	sparkTertiary := tertiary.Mix(s.Hex("#ffffff"), 0.28)
	for i := range 9 {
		x := cx - 10 + 20*effortPixelHash(i, 2, 10)
		y := cy - 8 + 16*effortPixelHash(i, 2, 11)
		a := g * 0.75
		if !still {
			a = effortTwinkle(i, 99, secs*1.3) * g
		}
		if a < 0.05 {
			continue
		}
		col := s.Hex("#ffffff")
		if i%3 == 0 {
			col = sparkTertiary
		}
		p.Fill(ui.Rect{X: x - 0.75, Y: y - 0.75, W: 1.5, H: 1.5}, col.Alpha(a), 0)
	}
}

func effortPixelHash(a, b, c int) float32 {
	h := uint32(a)*0x9e3779b1 ^ uint32(b)*0x85ebca77 ^ uint32(c)*0xc2b2ae3d
	h ^= h >> 15
	h *= 0x2c1b3c6d
	h ^= h >> 12
	h *= 0x297a2d39
	h ^= h >> 15
	return float32(h&0xffffff) / 0xffffff
}

func effortTwinkle(a, b int, t float64) float32 {
	period := 0.7 + 1.1*float64(effortPixelHash(a, b, 1))
	phase := float64(effortPixelHash(a, b, 2))
	k := math.Mod(t/period+phase, 1)
	on := 0.35 + 0.4*float64(effortPixelHash(a, b, 3))
	if k > on {
		return 0
	}
	return float32(math.Sin(k / on * math.Pi))
}

func effortShimmer(a, b int, t float64) float32 {
	period := 0.5 + float64(effortPixelHash(a, b, 1))
	return float32(0.5 + 0.5*math.Sin(2*math.Pi*(t/period+float64(effortPixelHash(a, b, 2)))))
}

func effortSmoothstep(lo, hi, x float32) float32 {
	k := min(max((x-lo)/(hi-lo), 0), 1)
	return k * k * (3 - 2*k)
}
