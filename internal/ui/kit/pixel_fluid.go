package kit

import (
	"math"
	"sync"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/cosmos"
)

const (
	fluidLUTSize = 256
	fluidLUTMask = fluidLUTSize - 1
)

var (
	fluidLUTOnce  sync.Once
	fluidNoiseLUT [fluidLUTSize * fluidLUTSize]float32
	fluidFBMLUT   [fluidLUTSize * fluidLUTSize]float32
)

// PixelFluidWave tracks a pointer ripple expanding across the pixel-fluid matrix.
type PixelFluidWave struct {
	Active    bool
	x, y      float32
	startedAt time.Time
	dur       float64
	maxR      float32
	strength  float32
}

type pixelFluidSpark struct {
	fx, fy  float32
	phase   float64
	freq    float64
	sizeMul float32
	warm    bool
}

// PixelFluidState holds mutable timeline, wave, and pointer state for a pixel-fluid canvas.
type PixelFluidState struct {
	Initialized   bool
	LastTick      time.Time
	FlowTime      float64
	stepDriftX    float32
	pointerX      float32
	pointerY      float32
	PointerOver   bool
	lastPointerX  float32
	lastPointerY  float32
	lastPointerAt time.Time
	pointerPrimed bool
	Waves         [4]PixelFluidWave
	WaveHead      int
	sparks        [38]pixelFluidSpark
	lastBoxW      float32
	lastBoxH      float32
}

// PixelFluidEnv carries host environment inputs needed to step and tint a fluid canvas.
type PixelFluidEnv struct {
	SeedOverride  uint64
	Motion        MotionMode
	Desktop       bool
	GlassMaterial bool
	SafeTop       float32
	DisableMotion bool
}

// PixelFluidSpec configures layout sanctuary masking and animation mode for DrawPixelFluidCanvas.
type PixelFluidSpec struct {
	FillBackdrop       bool
	PaneSeeded         bool
	SurfaceHidden      bool
	HasTargetDrift     bool
	StepDriftOsc       bool
	TargetDrift        float32
	DisableMotionFlowT float64
	SanctuaryFloor     float32
	SanctuaryHX        float32
	SanctuaryHY        float32
	SanctuaryCYRatio   float32
	EdgeFeatherMin     float32
	EdgeFeatherMax     float32
	SparkEdgeMargin    float32
	PointerRadius      float32
	PointerBoost       float32
	Aquarium           *cosmos.Aquarium
}

type pixelFluidDrawCtx struct {
	box           ui.Rect
	cell          float32
	tileMin       float32
	tileMax       float32
	scaleRef      float32
	flowT         float64
	t1            float32
	t2            float32
	advU          float32
	advV          float32
	stepShift     float32
	sanctuaryCX   float32
	sanctuaryCY   float32
	cols          int
	rows          int
	dark          bool
	useSanctuary  bool
	featherEdges  bool
	pointerActive bool
	disableMotion bool
	desktop       bool
	safeTop       float32
	spec          PixelFluidSpec
	p             Palette
	cDeep         style.Color
	cMid          style.Color
	cWarm         style.Color
	cCore         style.Color
	cRose         style.Color
	cAmber        style.Color
	primary       style.Color
	cSecondary    style.Color
	cTertiary     style.Color
	now           time.Time
}

func fluidLatticeHash(x, y int, seed uint32) float32 {
	h := uint32(x)*374761393 ^ uint32(y)*668265263 ^ seed
	h = (h ^ (h >> 13)) * 1274126177
	h ^= h >> 16
	return float32(h&0xffffff) / float32(0x1000000)
}

func fluidCellHash(col, row int) float32 {
	return fluidLatticeHash(col, row, 0x9e3779b9)
}

func fluidPeriodicValueNoise(x, y float32, period int, seed uint32) float32 {
	ix0 := int(math.Floor(float64(x)))
	iy0 := int(math.Floor(float64(y)))
	fx := x - float32(ix0)
	fy := y - float32(iy0)
	sx := fx * fx * (3 - 2*fx)
	sy := fy * fy * (3 - 2*fy)

	x0 := ((ix0 % period) + period) % period
	y0 := ((iy0 % period) + period) % period
	x1 := (x0 + 1) % period
	y1 := (y0 + 1) % period

	n00 := fluidLatticeHash(x0, y0, seed)
	n10 := fluidLatticeHash(x1, y0, seed)
	n01 := fluidLatticeHash(x0, y1, seed)
	n11 := fluidLatticeHash(x1, y1, seed)

	nx0 := n00 + (n10-n00)*sx
	nx1 := n01 + (n11-n01)*sx
	return nx0 + (nx1-nx0)*sy
}

func initPixelFluidLUT() {
	fluidLUTOnce.Do(func() {
		for y := 0; y < fluidLUTSize; y++ {
			v := float32(y) / float32(fluidLUTSize)
			for x := 0; x < fluidLUTSize; x++ {
				u := float32(x) / float32(fluidLUTSize)
				idx := y*fluidLUTSize + x
				fluidNoiseLUT[idx] = fluidPeriodicValueNoise(u*8, v*8, 8, 0x13579bdf)
				fluidFBMLUT[idx] = 0.52*fluidPeriodicValueNoise(u*4, v*4, 4, 0x2468ace1) +
					0.28*fluidPeriodicValueNoise(u*8, v*8, 8, 0x9e3779b1) +
					0.14*fluidPeriodicValueNoise(u*16, v*16, 16, 0x7f4a7c15) +
					0.06*fluidPeriodicValueNoise(u*32, v*32, 32, 0xbf58476d)
			}
		}
	})
}

func sampleFluidLUT(lut *[fluidLUTSize * fluidLUTSize]float32, u, v float32) float32 {
	fx := u * float32(fluidLUTSize)
	fy := v * float32(fluidLUTSize)
	ix := int(math.Floor(float64(fx)))
	iy := int(math.Floor(float64(fy)))
	tx := fx - float32(ix)
	ty := fy - float32(iy)
	x0 := ix & fluidLUTMask
	y0 := iy & fluidLUTMask
	x1 := (x0 + 1) & fluidLUTMask
	y1 := (y0 + 1) & fluidLUTMask

	v00 := lut[y0*fluidLUTSize+x0]
	v10 := lut[y0*fluidLUTSize+x1]
	v01 := lut[y1*fluidLUTSize+x0]
	v11 := lut[y1*fluidLUTSize+x1]

	a := v00 + (v10-v00)*tx
	b := v01 + (v11-v01)*tx
	return a + (b-a)*ty
}

func fluidSmoothstep(edge0, edge1, x float32) float32 {
	if edge1 <= edge0 {
		return 1
	}
	t := cosmos.Clamp((x-edge0)/(edge1-edge0), 0, 1)
	return t * t * (3 - 2*t)
}

func (st *PixelFluidState) initSparksWithSeed(seed uint64, now time.Time) {
	initPixelFluidLUT()
	if st.Initialized {
		return
	}
	st.Initialized = true
	st.LastTick = now
	st.FlowTime = 4.2
	rng := cosmos.NewPRNG(seed)
	for i := range st.sparks {
		fx := rng.Range32(0.03, 0.97)
		fy := rng.Range32(0.05, 0.95)
		if i%3 == 0 {
			fx = rng.Range32(0.03, 0.45)
			fy = rng.Range32(0.45, 0.95)
		}
		st.sparks[i] = pixelFluidSpark{
			fx:      fx,
			fy:      fy,
			phase:   rng.Range64(0, math.Pi*2),
			freq:    rng.Range64(0.65, 1.55),
			sizeMul: rng.Range32(0.76, 1.15),
			warm:    rng.F32() < 0.35,
		}
	}
}

func (st *PixelFluidState) ensureInit(seed uint64, now time.Time) {
	st.initSparksWithSeed(cosmos.NewSeed(seed), now)
}

func (st *PixelFluidState) ensurePaneInit(seed uint64, now time.Time) {
	s := seed
	if s == 0 {
		s = 0x517cc1b727220a95
	}
	st.initSparksWithSeed(s, now)
}

// LastBoxSize returns the most recently painted fluid canvas dimensions.
func (st *PixelFluidState) LastBoxSize() (float32, float32) {
	return st.lastBoxW, st.lastBoxH
}

// EmitWave launches an expanding ripple wave centered at (x, y).
func (st *PixelFluidState) EmitWave(now time.Time, x, y, maxR, strength float32, dur float64) {
	idx := st.WaveHead % len(st.Waves)
	st.WaveHead++
	st.Waves[idx] = PixelFluidWave{
		Active:    true,
		x:         x,
		y:         y,
		startedAt: now,
		dur:       dur,
		maxR:      maxR,
		strength:  strength,
	}
}

// SyncPointer updates pointer highlight coordinates and interaction timestamp.
func (st *PixelFluidState) SyncPointer(now time.Time, x, y float32, over bool) {
	st.pointerX = x
	st.pointerY = y
	st.PointerOver = over
	if !over {
		st.pointerPrimed = false
		return
	}
	if !st.pointerPrimed {
		st.pointerPrimed = true
		st.lastPointerX = x
		st.lastPointerY = y
		return
	}
	if math.Abs(float64(x-st.lastPointerX)) >= 0.5 || math.Abs(float64(y-st.lastPointerY)) >= 0.5 {
		st.lastPointerX = x
		st.lastPointerY = y
		st.lastPointerAt = now
	}
}

// HasActiveWaves reports whether any emitted ripple wave is currently active at now.
func (st *PixelFluidState) HasActiveWaves(now time.Time) bool {
	for i := range st.Waves {
		w := &st.Waves[i]
		if !w.Active {
			continue
		}
		age := now.Sub(w.startedAt).Seconds()
		if age < 0 || age > w.dur {
			w.Active = false
			continue
		}
		return true
	}
	return false
}

func (st *PixelFluidState) hasRecentInteraction(now time.Time) bool {
	if st.HasActiveWaves(now) {
		return true
	}
	if st.lastPointerAt.IsZero() {
		return false
	}
	d := now.Sub(st.lastPointerAt)
	return d >= 0 && d <= 220*time.Millisecond
}

func stepPixelFluidTimeline(pt *ui.Painter, box ui.Rect, st *PixelFluidState, env PixelFluidEnv, spec PixelFluidSpec) (flowT float64, stepShift float32, now time.Time) {
	now = pt.Now()
	if spec.PaneSeeded {
		st.ensurePaneInit(env.SeedOverride, now)
	} else {
		st.ensureInit(env.SeedOverride, now)
	}
	if spec.Aquarium != nil {
		spec.Aquarium.EnsureInit(env.SeedOverride, now, box.W, box.H)
	}
	st.lastBoxW = box.W
	st.lastBoxH = box.H

	switch {
	case env.DisableMotion:
		flowT = spec.DisableMotionFlowT
		if spec.HasTargetDrift {
			st.stepDriftX = spec.TargetDrift
			stepShift = st.stepDriftX
		}
		for i := range st.Waves {
			st.Waves[i].Active = false
		}
		if spec.Aquarium != nil {
			spec.Aquarium.Freeze(now)
		}
	case spec.SurfaceHidden:
		st.LastTick = now
		flowT = st.FlowTime
		if spec.Aquarium != nil {
			spec.Aquarium.Pause(now)
		}
		switch {
		case spec.HasTargetDrift:
			stepShift = st.stepDriftX
		case spec.StepDriftOsc:
			stepShift = float32(math.Sin(flowT*0.055)) * 0.08
		}
	default:
		rawDt := now.Sub(st.LastTick).Seconds()
		st.LastTick = now
		if rawDt > 0 {
			if rawDt > 0.25 {
				rawDt = 0.25
			}
			tempo := 1.0
			switch env.Motion {
			case MotionNatural:
				tempo = 0.86
			case MotionOverdrive:
				tempo = 1.22
			}
			st.FlowTime += rawDt * tempo
			if spec.HasTargetDrift {
				blend := float32(1.0 - math.Exp(-rawDt*4.5))
				st.stepDriftX += (spec.TargetDrift - st.stepDriftX) * blend
			}
			if spec.Aquarium != nil {
				spec.Aquarium.Advance(now, rawDt*tempo, box.W, box.H, st.EmitWave)
			}
		}
		flowT = st.FlowTime
		switch {
		case spec.HasTargetDrift:
			stepShift = st.stepDriftX
		case spec.StepDriftOsc:
			stepShift = float32(math.Sin(flowT*0.055)) * 0.08
		}
		if st.hasRecentInteraction(now) {
			pt.AnimationFrame()
		} else if env.Desktop {
			pt.RepaintAfter(50 * time.Millisecond)
		} else {
			pt.RepaintAfter(66 * time.Millisecond)
		}
	}
	return flowT, stepShift, now
}

func paintPixelFluidLatticeAndGlows(pt *ui.Painter, d pixelFluidDrawCtx) {
	box, cell, p := d.box, d.cell, d.p
	gridCol := p.Border.Alpha(0.32)
	if d.dark {
		gridCol = p.Text.Alpha(0.032)
	}
	for r := 1; r < d.rows; r++ {
		y := box.Y + float32(r)*cell
		pt.Fill(ui.Rect{X: box.X, Y: y - 0.35, W: box.W, H: 0.7}, gridCol, 0)
	}
	for c := 1; c < d.cols; c++ {
		x := box.X + float32(c)*cell
		pt.Fill(ui.Rect{X: x - 0.35, Y: box.Y, W: 0.7, H: box.H}, gridCol, 0)
	}
	nebSpan := min(box.W, box.H)
	if d.featherEdges {
		DrawHD2DGlow(pt, box.X+box.W*(0.28+d.stepShift*0.35), box.Y+box.H*0.22, nebSpan*0.26, d.cSecondary, MapBoolFloat(d.dark, 0.11, 0.055))
		DrawHD2DGlow(pt, box.X+box.W*(0.72-d.stepShift*0.25), box.Y+box.H*0.56, nebSpan*0.25, d.cTertiary, MapBoolFloat(d.dark, 0.10, 0.050))
		return
	}
	DrawHD2DGlow(pt, box.X+box.W*(GoldenMinor+d.stepShift*0.35), box.Y+box.H*GoldenThird, nebSpan*0.36, d.cSecondary, MapBoolFloat(d.dark, 0.14, 0.07))
	DrawHD2DGlow(pt, box.X+box.W*(GoldenInv-d.stepShift*0.28), box.Y+box.H*GoldenInv, nebSpan*0.34, d.cTertiary, MapBoolFloat(d.dark, 0.13, 0.06))
}

func paintPixelFluidTiles(pt *ui.Painter, st *PixelFluidState, d pixelFluidDrawCtx) {
	box, cell, spec := d.box, d.cell, d.spec
	for r := 0; r < d.rows; r++ {
		gy := float32(r)*cell + cell*0.5
		if gy > box.H {
			continue
		}
		ny := gy / box.H
		v := (gy-box.H*0.5)/d.scaleRef + 0.5
		for c := 0; c < d.cols; c++ {
			gx := float32(c)*cell + cell*0.5
			if gx > box.W {
				continue
			}
			nx := gx / box.W
			u := (gx-box.W*0.5)/d.scaleRef + 0.5
			dx1, dy1 := (nx-(0.24+d.stepShift*0.45))/0.45, (ny-0.17)/0.25
			e1 := 1.0 - fluidSmoothstep(0.14, 1.18, float32(math.Hypot(float64(dx1), float64(dy1))))
			dxB, dyB := (nx-(0.64-d.stepShift*0.25))/0.34, (ny-0.15)/0.22
			eBridge := (1.0 - fluidSmoothstep(0.10, 1.12, float32(math.Hypot(float64(dxB), float64(dyB))))) * 0.78
			dx2, dy2 := (nx-(0.83-d.stepShift*0.35))/0.37, (ny-0.59)/0.32
			e2 := (1.0 - fluidSmoothstep(0.12, 1.18, float32(math.Hypot(float64(dx2), float64(dy2))))) * 1.04
			dx3, dy3 := (nx-0.12)/0.24, (ny-0.80)/0.22
			e3 := (1.0 - fluidSmoothstep(0.08, 1.10, float32(math.Hypot(float64(dx3), float64(dy3))))) * 0.42
			envelope := max(float32(0.20), max(e1, max(eBridge, max(e2, e3))))
			if envelope <= 0.05 {
				continue
			}
			wx := sampleFluidLUT(&fluidFBMLUT, u*0.62+d.t1+d.stepShift, v*0.62-d.t1*0.6) - 0.5
			wy := sampleFluidLUT(&fluidFBMLUT, u*0.62+0.37-d.t1*0.7, v*0.62+0.71+d.t1*0.8) - 0.5
			wu, wv := u+wx*0.42+d.advU, v+wy*0.42-d.advV
			n1 := sampleFluidLUT(&fluidFBMLUT, wu*0.85, wv*0.85)
			n2 := sampleFluidLUT(&fluidNoiseLUT, wu*1.95-d.t2, wv*1.95+d.t2*0.7)
			ridge := 1.0 - float32(math.Abs(float64(n2*2.0-1.0)))
			cloud := n1*0.74 + ridge*ridge*0.26
			attn := float32(1)
			if d.useSanctuary {
				ox := max(float32(0), float32(math.Abs(float64(gx-d.sanctuaryCX)))-spec.SanctuaryHX)
				oy := max(float32(0), float32(math.Abs(float64(gy-d.sanctuaryCY)))-spec.SanctuaryHY)
				attn = spec.SanctuaryFloor + (1-spec.SanctuaryFloor)*fluidSmoothstep(0, 76, float32(math.Hypot(float64(ox), float64(oy))))
			}
			if d.featherEdges {
				attn *= fluidSmoothstep(spec.EdgeFeatherMin, spec.EdgeFeatherMax, min(min(gx, box.W-gx), min(gy, box.H-gy)))
			}
			if !d.desktop {
				clearY := max(float32(88), d.safeTop+44)
				attn *= 0.14 + 0.86*fluidSmoothstep(clearY-18, clearY+34, gy)
			}
			boost := float32(0)
			if d.pointerActive {
				pdx, pdy := gx-st.pointerX, gy-st.pointerY
				if pdx*pdx+pdy*pdy < spec.PointerRadius*spec.PointerRadius {
					pd := float32(math.Hypot(float64(pdx), float64(pdy)))
					boost += spec.PointerBoost * (1 - fluidSmoothstep(0, spec.PointerRadius, pd)) * attn
				}
			}
			if !d.disableMotion {
				for i := range st.Waves {
					w := &st.Waves[i]
					if !w.Active {
						continue
					}
					age := d.now.Sub(w.startedAt).Seconds()
					if age < 0 || age > w.dur {
						continue
					}
					prog := float32(age / w.dur)
					rad := 16 + w.maxR*(1-(1-prog)*(1-prog)*(1-prog))
					wdx, wdy := gx-w.x, gy-w.y
					d2 := wdx*wdx + wdy*wdy
					minR := max(float32(0), rad-46)
					maxR := rad + 46
					if d2 >= minR*minR && d2 <= maxR*maxR {
						if wd := float32(math.Abs(float64(float32(math.Sqrt(float64(d2))) - rad))); wd < 46 {
							boost += (1 - prog) * (1 - wd/46) * w.strength * attn
						}
					}
				}
			}
			density := cosmos.Clamp(cloud*envelope*1.58-0.24+boost, 0, 1) * attn
			if density <= 0.08 {
				continue
			}
			if density < 0.56 && fluidCellHash(c, r) > fluidSmoothstep(0.06, 0.56, density)*1.08+0.08 {
				continue
			}
			tile := d.tileMin + (d.tileMax-d.tileMin)*fluidSmoothstep(0.08, 0.74, density)
			hueShift := cosmos.Clamp((wx+wy)*0.9, -0.35, 0.35)
			var col style.Color
			switch {
			case density < 0.34:
				col = d.cDeep.Mix(d.cMid, density/0.34)
			case density < 0.68:
				col = d.cMid.Mix(d.cWarm, (density-0.34)/0.34)
			default:
				col = d.cWarm.Mix(d.cCore, (density-0.68)/0.32)
			}
			if hueShift > 0 {
				col = col.Mix(d.cAmber, hueShift*0.45)
			} else if hueShift < 0 {
				col = col.Mix(d.cRose, -hueShift*0.25).Mix(d.cSecondary, -hueShift*0.42)
			}
			alpha := cosmos.Clamp(0.14+0.62*fluidSmoothstep(0.08, 0.85, density), 0, 0.76)
			if d.dark {
				alpha = cosmos.Clamp(0.24+0.74*fluidSmoothstep(0.08, 0.85, density), 0, 0.96)
			}
			pt.Fill(ui.Rect{X: box.X + gx - tile*0.5, Y: box.Y + gy - tile*0.5, W: tile, H: tile}, col.Alpha(alpha), 0)
		}
	}
}

func paintPixelFluidSparks(pt *ui.Painter, st *PixelFluidState, d pixelFluidDrawCtx) {
	box, cell, spec := d.box, d.cell, d.spec
	for i := range st.sparks {
		sp := &st.sparks[i]
		gx, gy := cosmos.SnapGridCenter(sp.fx*box.W, sp.fy*box.H, cell)
		if gx < cell || gx > box.W-cell || gy < cell || gy > box.H-cell {
			continue
		}
		if spec.SparkEdgeMargin > 0 && min(min(gx, box.W-gx), min(gy, box.H-gy)) < spec.SparkEdgeMargin {
			continue
		}
		if d.useSanctuary {
			ox := max(float32(0), float32(math.Abs(float64(gx-d.sanctuaryCX)))-spec.SanctuaryHX*0.92)
			oy := max(float32(0), float32(math.Abs(float64(gy-d.sanctuaryCY)))-spec.SanctuaryHY*0.92)
			if float32(math.Hypot(float64(ox), float64(oy))) < 22 {
				continue
			}
		}
		tw := float32(0.55)
		if !d.disableMotion {
			tw = 0.25 + 0.75*float32(0.5+0.5*math.Sin(d.flowT*sp.freq+sp.phase))
		}
		sz := cosmos.Clamp(3.6*sp.sizeMul, 2.8, d.tileMax*0.68)
		var sparkCol style.Color
		if d.dark {
			sparkCol = d.p.Text
			if sp.warm {
				sparkCol = d.primary.Mix(d.p.Text, 0.72)
			} else if i%2 == 0 {
				sparkCol = d.cTertiary
			}
			sparkCol = sparkCol.Alpha(cosmos.Clamp(0.22+0.66*tw, 0, 0.90))
		} else {
			sparkCol = d.primary.Mix(d.p.Text, 0.22)
			if sp.warm {
				sparkCol = d.primary
			} else if i%2 == 0 {
				sparkCol = d.cTertiary
			}
			sparkCol = sparkCol.Alpha(cosmos.Clamp(0.18+0.42*tw, 0, 0.62))
		}
		pt.Fill(ui.Rect{X: box.X + gx - sz*0.5, Y: box.Y + gy - sz*0.5, W: sz, H: sz}, sparkCol, 0)
	}
}

// DrawPixelFluidCanvas paints the animated pixel-matrix fluid atmosphere (with optional aquarium).
func DrawPixelFluidCanvas(pt *ui.Painter, box ui.Rect, dark bool, p Palette, st *PixelFluidState, env PixelFluidEnv, spec PixelFluidSpec) {
	if box.W <= 4 || box.H <= 4 || st == nil {
		return
	}
	initPixelFluidLUT()
	cell := max(float32(8.5), min(box.W/165, box.H/105))
	if !env.Desktop {
		cell = max(float32(14), min(box.W/80, box.H/60))
	}
	cols := int(math.Ceil(float64(box.W / cell)))
	rows := int(math.Ceil(float64(box.H / cell)))
	if spec.FillBackdrop {
		translucent := env.Desktop && env.GlassMaterial && !pt.Preferences().ReduceTransparency
		bg := p.Canvas
		if dark {
			bg = p.Canvas.Mix(style.RGB(0, 0, 0), 0.38)
			if translucent {
				bg = bg.Alpha(0.76)
			}
		} else if translucent {
			bg = bg.Alpha(0.72)
		}
		pt.Fill(box, bg, 0)
	}

	flowT, stepShift, now := stepPixelFluidTimeline(pt, box, st, env, spec)
	primary, cSecondary, cTertiary := PixelAccents(dark, p)
	warn, danger := p.Warning, p.Danger
	if warn.A == 0 {
		warn = Colors(dark).Warning
	}
	if danger.A == 0 {
		danger = Colors(dark).Danger
	}
	var cDeep, cMid, cWarm, cCore, cRose, cAmber style.Color
	if dark {
		cDeep = primary.Mix(p.Canvas.Mix(cSecondary, 0.16), 0.78)
		cMid, cWarm, cCore = primary, primary.Mix(warn, 0.45).Mix(p.Text, 0.22), primary.Mix(p.Text, 0.78)
		cRose, cAmber = primary.Mix(danger, 0.42), primary.Mix(warn, 0.52)
	} else {
		cDeep = primary.Mix(p.Canvas, 0.62)
		cMid, cWarm, cCore = primary, primary.Mix(warn, 0.22).Mix(p.Text, 0.18), primary.Mix(p.Text, 0.36)
		cRose, cAmber = primary.Mix(danger, 0.35), primary.Mix(warn, 0.42)
	}
	scaleRef := max(float32(520), min(box.W, box.H)) * 1.18
	d := pixelFluidDrawCtx{
		box: box, cell: cell, tileMin: 2.2, tileMax: max(float32(3.0), cell-1.35), scaleRef: scaleRef,
		flowT: flowT, t1: float32(flowT * 0.024), t2: float32(flowT * 0.038),
		advU: float32(flowT * 0.017), advV: float32(flowT * 0.008), stepShift: stepShift,
		sanctuaryCX: box.W * 0.50, sanctuaryCY: box.H * spec.SanctuaryCYRatio,
		cols: cols, rows: rows, dark: dark, useSanctuary: spec.SanctuaryFloor < 1,
		featherEdges:  spec.EdgeFeatherMax > spec.EdgeFeatherMin,
		pointerActive: !env.DisableMotion && st.PointerOver, disableMotion: env.DisableMotion,
		desktop: env.Desktop, safeTop: env.SafeTop,
		spec: spec, p: p, cDeep: cDeep, cMid: cMid, cWarm: cWarm, cCore: cCore,
		cRose: cRose, cAmber: cAmber, primary: primary, cSecondary: cSecondary, cTertiary: cTertiary, now: now,
	}
	pt.Clip(box, 0, func() {
		paintPixelFluidLatticeAndGlows(pt, d)
		paintPixelFluidTiles(pt, st, d)
		paintPixelFluidSparks(pt, st, d)
		if spec.Aquarium != nil {
			DrawAquarium(spec.Aquarium, pt, box, AquariumDrawOpts{
				Cell:          cell,
				Dark:          dark,
				Palette:       p,
				Now:           now,
				DisableMotion: env.DisableMotion,
			})
		}
	})
}

// DrawEmptyProjectFluid paints the pane-scoped pixel-fluid atmosphere over the empty-project pane.
func DrawEmptyProjectFluid(pt *ui.Painter, box ui.Rect, dark bool, p Palette, st *PixelFluidState, env PixelFluidEnv, surfaceHidden bool) {
	hx := min(box.W*0.30, float32(230))
	hy := min(box.H*0.18, float32(96))
	floor := float32(0.14)
	if box.W < 600 || !env.Desktop {
		hx = max(box.W*0.46, float32(170))
		hy = max(box.H*0.22, float32(140))
		floor = 0.06
	}
	DrawPixelFluidCanvas(pt, box, dark, p, st, env, PixelFluidSpec{
		PaneSeeded:         true,
		SurfaceHidden:      surfaceHidden,
		DisableMotionFlowT: 4.2,
		SanctuaryFloor:     floor,
		SanctuaryHX:        hx,
		SanctuaryHY:        hy,
		SanctuaryCYRatio:   0.44,
		EdgeFeatherMin:     22,
		EdgeFeatherMax:     52,
		SparkEdgeMargin:    26,
		PointerRadius:      115,
		PointerBoost:       0.22,
	})
}
