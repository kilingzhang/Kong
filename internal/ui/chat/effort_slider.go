package chat

import (
	"image"
	"image/color"
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

const (
	effortCardWidth   float32 = 276
	effortCardPadX    float32 = 14
	effortTrackHeight float32 = 22
	EffortStopInset   float32 = 14
	effortSliderH     float32 = 34
	effortPixelPitch  float32 = 4
	EffortMoveDur             = 420 * time.Millisecond
	effortGalaxyIn            = 160 * time.Millisecond
	effortGalaxyOut           = 250 * time.Millisecond
	effortBurstDur            = 650 * time.Millisecond
	effortFlashDur            = 550 * time.Millisecond
	effortTrackIn             = 50 * time.Millisecond
)

var (
	effortMoveEase  = effortCubicBezier(0.19, 1, 0.22, 1)
	effortBackOut   = effortCubicBezier(0.34, 1.56, 0.64, 1)
	effortLabelEase = effortCubicBezier(0.25, 0.1, 0.25, 1)
)

var effortShakeOffsets = [][2]float32{
	{0.75, 1}, {-0.78, 0.3}, {0.9, -1.03}, {0.4, 0.37}, {0.25, 0}, {0.15, -0.2},
	{0.15, 0.32}, {-0.5, -0.22}, {-0.22, 0}, {0.15, -0.25}, {-0.3, 0.35},
	{-0.22, -0.15}, {-0.15, -0.08}, {-0.05, -0.02},
}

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
	baseCol  ui.Color
}

// codexEffortSliderState holds interactive drag, ease, label-blur transition,
// and top-stop Galaxy overdrive animation state per pane.
type AgentEffortSliderState struct {
	inited     bool
	modelKey   string
	Value      float64
	Level      int
	from       float64
	movedAt    time.Time
	prev       int
	prevLabel  string
	changedAt  time.Time
	galaxyAt   time.Time
	galaxyLeft time.Time
	holding    bool
	held       float64
	locked     bool
	bmpCache   effortTrackBitmapCache
}

func (s *AgentEffortSliderState) isGalaxyStop(idx, maxIdx int) bool {
	return maxIdx >= 1 && idx == maxIdx
}

func (s *AgentEffortSliderState) sync(modelKey string, activeIdx, maxIdx int, opts []kit.SelectOption, now time.Time, disableMotion bool) {
	if maxIdx < 0 {
		maxIdx = 0
	}
	activeIdx = max(0, min(maxIdx, activeIdx))
	activeLabel := ""
	if activeIdx >= 0 && activeIdx < len(opts) {
		activeLabel = opts[activeIdx].Label
	}
	if !s.inited || s.modelKey != modelKey {
		s.inited = true
		s.modelKey = modelKey
		s.Level = activeIdx
		s.prev = activeIdx
		s.prevLabel = activeLabel
		s.from = float64(activeIdx)
		s.Value = float64(activeIdx)
		s.movedAt = time.Time{}
		s.changedAt = time.Time{}
		s.holding = false
		if s.isGalaxyStop(activeIdx, maxIdx) {
			// Already at the highest effort stop: show settled starlight track without entry shake.
			s.galaxyAt = now.Add(-2 * time.Second)
			s.galaxyLeft = time.Time{}
		} else {
			s.galaxyAt = time.Time{}
			s.galaxyLeft = time.Time{}
		}
		return
	}
	if activeIdx != s.Level && !s.holding {
		oldLabel := activeLabel
		if s.Level >= 0 && s.Level < len(opts) {
			oldLabel = opts[s.Level].Label
		}
		s.setLevel(activeIdx, maxIdx, oldLabel, now, disableMotion)
	}
}

func (s *AgentEffortSliderState) setLevel(l, maxIdx int, oldLabel string, t time.Time, disableMotion bool) {
	if maxIdx < 0 {
		maxIdx = 0
	}
	l = max(0, min(maxIdx, l))
	s.Value = float64(l)
	if l == s.Level {
		return
	}
	s.from, _ = s.Thumb(t, disableMotion)
	s.prev = s.Level
	s.prevLabel = oldLabel
	s.changedAt = t
	wasGalaxy := s.isGalaxyStop(s.Level, maxIdx)
	isGalaxy := s.isGalaxyStop(l, maxIdx)
	switch {
	case isGalaxy:
		s.galaxyAt = t
		s.galaxyLeft = time.Time{}
	case wasGalaxy:
		s.galaxyLeft = t
	}
	s.Level = l
	s.movedAt = t
	if disableMotion {
		s.from = float64(l)
		s.movedAt = time.Time{}
		s.changedAt = time.Time{}
		if isGalaxy {
			s.galaxyAt = t.Add(-2 * time.Second)
			s.galaxyLeft = time.Time{}
		} else {
			s.galaxyAt = time.Time{}
			s.galaxyLeft = time.Time{}
		}
	}
}

func (s *AgentEffortSliderState) Hold(pos float64, maxIdx int, opts []kit.SelectOption, t time.Time, disableMotion bool) (int, bool) {
	if maxIdx < 1 {
		s.holding = false
		return 0, false
	}
	pos = min(max(pos, 0), float64(maxIdx))
	s.holding = true
	s.held = pos
	nearest := max(0, min(maxIdx, int(math.Round(pos))))
	if nearest != s.Level {
		oldLabel := ""
		if s.Level >= 0 && s.Level < len(opts) {
			oldLabel = opts[s.Level].Label
		}
		s.setLevel(nearest, maxIdx, oldLabel, t, disableMotion)
		return nearest, true
	}
	return s.Level, false
}

func (s *AgentEffortSliderState) release(t time.Time, disableMotion bool) {
	if !s.holding {
		return
	}
	s.holding = false
	if disableMotion {
		s.from = float64(s.Level)
		s.movedAt = time.Time{}
		return
	}
	s.from = s.held
	s.movedAt = t
}

func (s *AgentEffortSliderState) Thumb(t time.Time, disableMotion bool) (float64, bool) {
	if s.holding {
		return s.held, false
	}
	if disableMotion || s.movedAt.IsZero() {
		return float64(s.Level), false
	}
	k := float64(t.Sub(s.movedAt)) / float64(EffortMoveDur)
	if k >= 1 {
		return float64(s.Level), false
	}
	return s.from + (float64(s.Level)-s.from)*effortMoveEase(max(k, 0)), true
}

func (s *AgentEffortSliderState) GalaxyLevel(t time.Time, disableMotion bool) float32 {
	if s.galaxyAt.IsZero() {
		return 0
	}
	if disableMotion {
		if !s.galaxyLeft.IsZero() {
			return 0
		}
		return 1
	}
	if !s.galaxyLeft.IsZero() {
		k := float32(t.Sub(s.galaxyLeft)) / float32(effortGalaxyOut)
		return max(1-k, 0)
	}
	return min(float32(t.Sub(s.galaxyAt))/float32(effortGalaxyIn), 1)
}

func (s *AgentEffortSliderState) shakeAt(t time.Time, disableMotion bool) (float32, float32) {
	if disableMotion || s.galaxyAt.IsZero() || !s.galaxyLeft.IsZero() {
		return 0, 0
	}
	f := t.Sub(s.galaxyAt).Seconds() * 60
	i := int(f)
	if f < 0 || i >= len(effortShakeOffsets) {
		return 0, 0
	}
	a, b := effortShakeOffsets[i], [2]float32{}
	if i+1 < len(effortShakeOffsets) {
		b = effortShakeOffsets[i+1]
	}
	k := float32(f - float64(i))
	return a[0] + (b[0]-a[0])*k, a[1] + (b[1]-a[1])*k
}

func (s *AgentEffortSliderState) effortTitleColor(t *ui.Theme, p kit.Palette, now time.Time, disableMotion bool) ui.Color {
	g := s.GalaxyLevel(now, disableMotion)
	if g <= 0.005 {
		return p.Accent
	}
	primary, secondary, tertiary := kit.PixelAccents(t.Dark, p)
	if t.Dark {
		return primary.Mix(tertiary.Mix(ui.Hex("#ffffff"), 0.25), 0.55*g)
	}
	return primary.Mix(secondary, 0.52*g)
}

func (a *Controller) renderEffortAnimatedTitle(
	c *ui.Context, t *ui.Theme, p kit.Palette,
	s *AgentEffortSliderState, activeLabel string, now time.Time, disableMotion bool,
) {
	const (
		inStagger = 15 * time.Millisecond
		inTime    = 290 * time.Millisecond
		outDelay  = 20 * time.Millisecond
		outTime   = 300 * time.Millisecond
	)
	activeCol := s.effortTitleColor(t, p, now, disableMotion)
	since := now.Sub(s.changedAt)
	runes := []rune(activeLabel)
	totalIn := inTime
	if len(runes) > 1 {
		totalIn += inStagger * time.Duration(len(runes)-1)
	}
	animating := !disableMotion && !s.changedAt.IsZero() && s.prevLabel != "" && s.prevLabel != activeLabel &&
		since >= 0 && (since < outDelay+outTime || since < totalIn)

	wrap := ui.Box(c.Key("effort-title-wrap")).FillWidth().Row().AlignItems(ui.Center).Justify(ui.Center).
		MinHeight(20).Label(activeLabel)
	if !animating {
		wrap.Children(func() {
			ui.Text(c, activeLabel).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(activeCol).SingleLine()
		})
		return
	}

	noBlur := a.Host.UseTouchUI(c) || kit.UsesTouchControls(c)
	c.AnimationFrame()
	wrap.Children(func() {
		// Outgoing label blurs and rises gently out behind the incoming runes.
		kOut := float32(1)
		if since < outDelay {
			kOut = 0
		} else if outDur := outTime; outDur > 0 {
			kOut = float32(effortLabelEase(float64(since-outDelay) / float64(outDur)))
		}
		if alphaOut := 1 - kOut; alphaOut > 0.01 {
			oldBox := ui.Box(c.Key("effort-title-old")).Absolute().Left(0).Right(0).Top(0).Bottom(0).
				Center().IgnoreInput(true).Opacity(alphaOut).Translate(0, -3.2*kOut)
			if !noBlur {
				if sig := 1.8 * kOut; sig > 0.05 {
					oldBox.Blur(sig)
				}
			}
			oldBox.Children(func() {
				ui.Text(c, s.prevLabel).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Accent).SingleLine()
			})
		}

		// Incoming label reveals rune-by-rune with subtle rising and de-blurring.
		ui.Row(c.Key("effort-title-new")).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			for i, r := range runes {
				kIn := float32(effortLabelEase(float64(since-inStagger*time.Duration(i)) / float64(inTime)))
				if kIn < 0.01 {
					kIn = 0.01
				}
				chEl := ui.Text(c, string(r)).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(activeCol).SingleLine().
					Opacity(kIn).Translate(0, 3.0*(1-kIn))
				if !noBlur {
					if sig := 1.75 * (1 - kIn); sig > 0.05 {
						chEl.Blur(sig)
					}
				}
			}
		})
	})
}

func (a *Controller) renderAgentPixelEffortSlider(c *ui.Context, args agentEffortSliderArgs) {
	tones, tx, blk, s, opts, recIdx, maxIdx, disableMotion, onSelect :=
		args.Tones, args.Tx, args.Blk, args.s, args.opts, args.recIdx, args.maxIdx, args.DisableMotion, args.onSelect
	if len(opts) == 0 {
		return
	}
	now := c.Now()

	// Faster / Smarter polar hints flanking the slider track.
	ui.Row(c.Key("effort-hints-"+blk.ID)).FillWidth().Padding(0, 2).
		Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tx.AgentEffortFaster()).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine()
		ui.Text(c, tx.AgentEffortSmarter()).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine()
	})

	sliderH := effortSliderH
	if a.Host.UseTouchUI(c) {
		sliderH = max(effortSliderH, 40)
	}
	sb := ui.SliderBase(c.Key("effort-slider-"+blk.ID), &s.Value, 0, float64(max(1, maxIdx))).
		Step(1).FocusRing(false).FillWidth().Height(sliderH).Padding(0, EffortStopInset).
		Label(tx.AgentEffortGroupLabel())
	if len(opts) <= 1 || s.locked {
		sb.Disabled(true)
	}

	fireStopHaptic := func(nextIdx int) {
		if s.isGalaxyStop(nextIdx, maxIdx) {
			a.Host.TouchHapticMedium(c)
		} else {
			a.Host.TouchHapticSelection(c)
		}
	}

	type effortDragState struct {
		started bool
		startX  float32
		startY  float32
	}
	dragSt := ui.Local(sb, "effort-drag", func() effortDragState {
		return effortDragState{}
	})
	curThumb, _ := s.Thumb(now, disableMotion)
	if !s.locked {
		btn, ok := sb.PressedButton()
		if ok && btn == 0 && maxIdx >= 1 {
			sb.PressedPointer()
			px, py, _ := sb.PointerPosition()
			kit.SetPointerDragShield(c, kit.ResizeAxisNone)
			spanW := sb.LayoutBounds().W - 2*EffortStopInset
			if spanW <= 1 {
				spanW = (effortCardWidth - 2*effortCardPadX) - 2*EffortStopInset
			}
			pos := float64(px-EffortStopInset) / float64(spanW) * float64(maxIdx)
			moved := false
			if !dragSt.started {
				dragSt.started = true
				dragSt.startX = px
				dragSt.startY = py
			} else if math.Abs(float64(px-dragSt.startX)) >= 0.5 || math.Abs(float64(py-dragSt.startY)) >= 0.5 {
				moved = true
			}
			if s.holding || moved || math.Abs(pos-curThumb) <= 0.55 {
				if nextIdx, changed := s.Hold(pos, maxIdx, opts, now, disableMotion); changed {
					fireStopHaptic(nextIdx)
					onSelect(opts[nextIdx].Value)
				}
			}
		} else {
			if dragSt.started {
				dragSt.started = false
				kit.ClearWorkspaceResizePhase(c)
			}
			s.release(now, disableMotion)
		}

		if sb.Changed() && !s.holding && len(opts) > 1 {
			nextIdx := max(0, min(maxIdx, int(math.Round(s.Value))))
			oldLabel := ""
			if s.Level >= 0 && s.Level < len(opts) {
				oldLabel = opts[s.Level].Label
			}
			prevLevel := s.Level
			s.setLevel(nextIdx, maxIdx, oldLabel, now, disableMotion)
			if nextIdx != prevLevel {
				fireStopHaptic(nextIdx)
			}
			onSelect(opts[nextIdx].Value)
		}
	} else {
		if dragSt.started {
			dragSt.started = false
			kit.ClearWorkspaceResizePhase(c)
		}
		s.release(now, disableMotion)
	}

	sb.Draw(func(pt *ui.Painter, r ui.Rect) {
		paintEffortSliderTrack(pt, r, args)
	})

	// Aligned "Recommended" label centered directly below the model's default effort stop.
	recRow := ui.Box(c.Key("effort-rec-row-" + blk.ID)).FillWidth().Height(14)
	trackInnerW := recRow.LayoutBounds().W
	if trackInnerW <= 1 {
		trackInnerW = effortCardWidth - 2*effortCardPadX - 2
	}
	recRow.Children(func() {
		const recW float32 = 84
		usableW := max(0, trackInnerW-2*EffortStopInset)
		recFrac := float32(0)
		if maxIdx >= 1 {
			recFrac = float32(recIdx) / float32(maxIdx)
		}
		recX := EffortStopInset + usableW*recFrac
		recLeft := max(0, min(trackInnerW-recW, recX-recW/2))
		ui.Box(c).Absolute().Left(recLeft).Top(0).Width(recW).Row().Justify(ui.Center).Children(func() {
			ui.Text(c, tx.AgentEffortRecommended()).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine()
		})
	})
}

func paintEffortSliderTrack(pt *ui.Painter, r ui.Rect, args agentEffortSliderArgs) {
	t, p, tones, surf, s, opts, recIdx, maxIdx, disableMotion :=
		args.T, args.P, args.Tones, args.Surf, args.s, args.opts, args.recIdx, args.maxIdx, args.DisableMotion
	dark := t.Dark
	dt := pt.Now()
	pos, moving := s.Thumb(dt, disableMotion)
	g := s.GalaxyLevel(dt, disableMotion)
	animating := !disableMotion && (moving || s.holding ||
		(!s.galaxyLeft.IsZero() && dt.Sub(s.galaxyLeft) < effortGalaxyOut) ||
		(!s.galaxyAt.IsZero() && s.galaxyLeft.IsZero() && dt.Sub(s.galaxyAt) < effortBurstDur))
	secs := 0.0
	if animating && !s.galaxyAt.IsZero() {
		secs = dt.Sub(s.galaxyAt).Seconds()
	}
	if animating {
		pt.AnimationFrame()
	}

	trackY := r.Y + (r.H-effortTrackHeight)/2
	cy := r.Y + r.H/2
	usableW := max(0, r.W-2*EffortStopInset)
	frac := float32(1)
	if maxIdx >= 1 {
		frac = float32(pos) / float32(maxIdx)
	}
	thumbX := r.X + EffortStopInset + usableW*clampUnit(frac)

	// Outer pixel-framed track container.
	pt.Fill(ui.Rect{X: r.X, Y: trackY, W: r.W, H: effortTrackHeight}, tones.CardBorder, 5)
	trackBg := surf.SegmentTrackBg
	if trackBg.A < 5 {
		trackBg = p.SurfaceSubtle
	}
	pt.Fill(ui.Rect{X: r.X + 1, Y: trackY + 1, W: max(0, r.W-2), H: effortTrackHeight - 2}, trackBg, 4)

	// Subtle base pixel grid texture across the track (cached as 2x pixelated bitmap).
	colsTotal := max(0, int((r.W-4)/effortPixelPitch))
	if colsTotal > 0 {
		dotCol := tones.Rail.Alpha(0.26)
		baseBmp := ensureEffortBaseGridBitmap(&s.bmpCache, colsTotal, 5, dark, dotCol)
		if baseBmp != nil {
			pt.Image(baseBmp, ui.Rect{
				X: r.X + 2.5,
				Y: trackY + 1.5,
				W: float32(colsTotal) * effortPixelPitch,
				H: 5 * effortPixelPitch,
			}, ui.FillBox)
		}
	}

	// Pixel-dithered accent bar filling up to the thumb.
	fillEnd := min(r.X+r.W-2, thumbX-6)
	if fillEnd > r.X+3 {
		fillSpan := max(effortPixelPitch, fillEnd-(r.X+2))
		fillCols := max(0, int(fillSpan/effortPixelPitch))
		for col := range fillCols {
			px := r.X + 2 + float32(col)*effortPixelPitch
			u := (px - (r.X + 2)) / fillSpan
			for row := range 5 {
				py := trackY + 1.5 + float32(row)*effortPixelPitch
				if py+3 > trackY+effortTrackHeight-1 {
					continue
				}
				hVal := effortPixelHash(col, row, 17)
				if col > 1 || hVal < 0.55+0.4*u {
					colBase := p.Accent.Alpha(0.30 + 0.60*u)
					if u > 0.72 {
						colBase = p.Accent.Mix(ui.RGB(255, 255, 255), 0.18*(u-0.72)/0.28).Alpha(0.78 + 0.18*u)
					}
					pt.Fill(ui.Rect{X: px, Y: py, W: 3, H: 3}, colBase, 0)
				}
			}
		}
	}

	// Top-stop Galaxy pixel starfield inside track.
	primary, secondary, tertiary := kit.PixelAccents(dark, p)
	if g > 0.005 {
		gt := g
		if !disableMotion && s.galaxyLeft.IsZero() && !s.galaxyAt.IsZero() {
			gt = min(float32(dt.Sub(s.galaxyAt))/float32(effortTrackIn), 1)
		} else if disableMotion {
			gt = 1
		}
		drawEffortGalaxyTrack(pt, effortPaintOpts{
			trackX: r.X, trackY: trackY, trackW: r.W, trackH: effortTrackHeight,
			thumbX: thumbX, g: gt, secs: secs, Dark: dark, pal: p, DisableMotion: disableMotion,
		})
	}

	// Stop ticks: crisp 3x3 pixel pips and 3x8 bar at recommended stop.
	for i := range len(opts) {
		sx := r.X + EffortStopInset
		if maxIdx >= 1 {
			sx += usableW * float32(i) / float32(maxIdx)
		}
		filledSide := sx < thumbX-7
		if i == recIdx {
			barCol := tones.Tertiary.Alpha(0.85)
			if g > 0.005 {
				barCol = barCol.Mix(p.Text.Mix(secondary, 0.35).Alpha(0.75), g)
			} else if filledSide {
				barCol = p.AccentOnSolid.Alpha(0.82)
			}
			pt.Fill(ui.Rect{X: sx - 1.5, Y: cy - 4, W: 3, H: 8}, barCol, 0)
			continue
		}
		dotCol := tones.Tertiary.Alpha(0.62)
		if filledSide {
			dotCol = p.AccentOnSolid.Alpha(0.72)
		}
		if g > 0.005 {
			dotCol = dotCol.Alpha(1 - g)
		}
		if dotCol.A > 5 {
			pt.Fill(ui.Rect{X: sx - 1.5, Y: cy - 1.5, W: 3, H: 3}, dotCol, 0)
		}
	}

	// Pixel-art brain thumb + Galaxy overdrive rays/burst/sparkles/halo (theme-coupled HD-2D bloom).
	const (
		baseBrainW   float32 = 24
		galaxyBrainW float32 = 31
	)
	grow := float32(1)
	if g > 0.005 {
		grow = float32(1 + (float64(galaxyBrainW)/float64(baseBrainW)-1)*effortBackOut(float64(g)))
	}
	bx, by := thumbX, cy
	rayOpts := effortPaintOpts{cx: bx, cy: by, g: g, secs: secs, Dark: dark, pal: p, DisableMotion: disableMotion}
	if g > 0.005 {
		drawEffortRays(pt, rayOpts)
		drawEffortGlow(pt, bx, by, 30, primary.Mix(secondary, 0.65), 0.36*g)
	}
	drawEffortPixelBrain(pt, bx, by, baseBrainW*grow, g, dark, p)
	if g > 0.005 {
		drawEffortSparkles(pt, rayOpts)
	}
	if animating && !disableMotion && s.galaxyLeft.IsZero() && !s.galaxyAt.IsZero() {
		since := dt.Sub(s.galaxyAt)
		drawEffortBurst(pt, bx, by, float32(since)/float32(effortBurstDur), dark, p)
		if k := float32(since) / float32(effortFlashDur); k < 1 {
			drawEffortGlow(pt, bx, by, 36, tertiary.Mix(ui.Hex("#ffffff"), 0.82), 0.52*float32(math.Pow(float64(1-k), 1.6)))
		}
	}
}

func ensureEffortBaseGridBitmap(cache *effortTrackBitmapCache, cols, rows int, dark bool, col ui.Color) *ui.Bitmap {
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
	white := ui.Hex("#ffffff")
	black := ui.Hex("#000000")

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

			var normC, galC ui.Color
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
	trackX, trackY, trackW, trackH, thumbX, g, secs, dark, pal, disableMotion :=
		o.trackX, o.trackY, o.trackW, o.trackH, o.thumbX, o.g, o.secs, o.Dark, o.pal, o.DisableMotion
	end := min(trackX+trackW-1, thumbX-6)
	if end <= trackX+2 || g <= 0 {
		return
	}
	w := end - (trackX + 1)
	primary, secondary, tertiary := kit.PixelAccents(dark, pal)
	white := ui.Hex("#ffffff")
	black := ui.Hex("#000000")
	warn := pal.Warning
	if warn.A == 0 {
		warn = kit.Colors(dark).Warning
	}
	deepFrom := pal.Canvas.Mix(secondary, 0.18).Mix(black, 0.45).Alpha(g)
	deepTo := primary.Mix(secondary.Mix(black, 0.38), 0.72).Alpha(g)
	p.FillGradient(ui.Rect{X: trackX + 1, Y: trackY + 1, W: w, H: trackH - 2},
		ui.LinearGradient{From: deepFrom, To: deepTo, Angle: 90, Oklab: true}, 4)

	pixelColors := []ui.Color{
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
			if !disableMotion {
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
	cx, cy, g, secs, dark, pal, disableMotion := o.cx, o.cy, o.g, o.secs, o.Dark, o.pal, o.DisableMotion
	const rays = 14
	const startD = float32(14)
	primary, secondary, tertiary := kit.PixelAccents(dark, pal)
	rayColors := []ui.Color{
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
			if !disableMotion {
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
	white := ui.Hex("#ffffff")
	burstColors := []ui.Color{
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
	cx, cy, g, secs, dark, pal, disableMotion := o.cx, o.cy, o.g, o.secs, o.Dark, o.pal, o.DisableMotion
	_, _, tertiary := kit.PixelAccents(dark, pal)
	sparkTertiary := tertiary.Mix(ui.Hex("#ffffff"), 0.28)
	for i := range 9 {
		x := cx - 10 + 20*effortPixelHash(i, 2, 10)
		y := cy - 8 + 16*effortPixelHash(i, 2, 11)
		a := g * 0.75
		if !disableMotion {
			a = effortTwinkle(i, 99, secs*1.3) * g
		}
		if a < 0.05 {
			continue
		}
		col := ui.Hex("#ffffff")
		if i%3 == 0 {
			col = sparkTertiary
		}
		p.Fill(ui.Rect{X: x - 0.75, Y: y - 0.75, W: 1.5, H: 1.5}, col.Alpha(a), 0)
	}
}

func drawEffortGlow(p *ui.Painter, cx, cy, r float32, c ui.Color, a float32) {
	kit.DrawHD2DGlow(p, cx, cy, r, c, a)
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

func clampUnit(v float32) float32 {
	return min(max(v, 0), 1)
}

func effortCubicBezier(x1, y1, x2, y2 float64) func(float64) float64 {
	curve := func(a, b, s float64) float64 { return 3*a*s*(1-s)*(1-s) + 3*b*s*s*(1-s) + s*s*s }
	return func(t float64) float64 {
		if t <= 0 || t >= 1 {
			return min(max(t, 0), 1)
		}
		s := t
		for range 8 {
			x := curve(x1, x2, s) - t
			d := 3*x1*(1-s)*(1-s) + 6*(x2-x1)*s*(1-s) + 3*(1-x2)*s*s
			if math.Abs(x) < 1e-7 || math.Abs(d) < 1e-6 {
				break
			}
			s -= x / d
		}
		lo, hi := 0.0, 1.0
		for range 40 {
			if x := curve(x1, x2, s); math.Abs(x-t) < 1e-7 {
				break
			} else if x < t {
				lo = s
			} else {
				hi = s
			}
			s = (lo + hi) / 2
		}
		return curve(y1, y2, s)
	}
}
