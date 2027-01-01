package cosmos

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"math"
	"time"
)

type cosmosPhenomenonFrame struct {
	box        ui.Rect
	cell, s    float32
	ramp       cosmosColorRamp
	ev         *cosmosEvent
	life       float32
	alphaScale float32
}

type kongOrbiterDrawArgs struct {
	box        ui.Rect
	cell, s    float32
	ramp       cosmosColorRamp
	cx, cy     float32
	scale      float32
	moonAngle  float64
	tilt       float64
	hueShift   float32
	alphaScale float32
}

func drawCosmosPhenomenon(pt *ui.Painter, box ui.Rect, cell, s float32, ramp cosmosColorRamp, ev *cosmosEvent, alphaMul float32) {
	if ev.dur <= 0 {
		return
	}
	life := Clamp(float32(ev.age/ev.dur), 0, 1)

	switch ev.kind {
	case KindStarfury:
		drawCosmosStarfuryEvent(pt, cosmosPhenomenonFrame{box: box, cell: cell, s: s, ramp: ramp, ev: ev, life: life, alphaScale: 0.96 * alphaMul})
		return
	case KindMeteorTrio:
		drawCosmosMeteorTrio(pt, cosmosPhenomenonFrame{box: box, cell: cell, s: s, ramp: ramp, ev: ev, life: life, alphaScale: 0.96 * alphaMul})
		return
	}

	env := cosmosSmoothstep(0, 0.12, life) * (1 - cosmosSmoothstep(0.86, 1.0, life))
	if env <= 0.02 {
		return
	}
	alpha := env * alphaMul

	switch ev.kind {
	case KindKongOrbiter:
		x, y, _, _ := evalCosmosBezier(ev, life, box.W, box.H)
		y += float32(math.Sin(ev.age*(0.38+ev.spinRate*0.55)+ev.phase)) * (4 + 4*ev.scale) * s
		orbitSpeed := ev.spinRate * (1 + 0.18*math.Sin(ev.age*0.29+ev.phase*1.3) + 0.07*math.Sin(ev.age*0.91+ev.phase*0.5))
		moonAngle := -0.68 + ev.age*orbitSpeed + 0.22*math.Sin(ev.age*0.7+ev.phase)
		tilt := 0.22*math.Sin(ev.age*0.3+ev.phase) + 0.055*math.Sin(ev.age*0.77+ev.phase*2.1)
		scale := ev.scale * (1 + 0.022*float32(math.Sin(ev.age*0.47+ev.phase*1.7)))
		drawKongOrbiterBody(pt, kongOrbiterDrawArgs{box: box, cell: cell, s: s, ramp: ramp, cx: x, cy: y, scale: scale, moonAngle: moonAngle, tilt: tilt, hueShift: ev.hueShift, alphaScale: 0.90 * alpha})
	case KindArcComet:
		drawCosmosArcComet(pt, cosmosPhenomenonFrame{box: box, cell: cell, s: s, ramp: ramp, ev: ev, life: life, alphaScale: 0.92 * alpha})
	case KindPulsarRipple:
		drawCosmosPulsarRipple(pt, cosmosPhenomenonFrame{box: box, cell: cell, s: s, ramp: ramp, ev: ev, life: life, alphaScale: 0.85 * alphaMul})
	case KindShepherdCluster:
		drawShepherdCluster(pt, box, cell, s, ramp, ev, 0.82*alpha)
	case KindBinarySpiral:
		drawCosmosBinarySpiral(pt, cosmosPhenomenonFrame{box: box, cell: cell, s: s, ramp: ramp, ev: ev, life: life, alphaScale: 0.88 * alpha})
	}
}

func drawKongOrbiterBody(pt *ui.Painter, args kongOrbiterDrawArgs) {
	box, cell, s, ramp := args.box, args.cell, args.s, args.ramp
	cx, cy, scale := args.cx, args.cy, args.scale
	moonAngle, tilt := args.moonAngle, args.tilt
	hueShift, alphaScale := args.hueShift, args.alphaScale
	outerR := 28.0 * s * scale
	innerR := outerR * 0.56
	midR := (outerR + innerR) * 0.5
	halfTube := (outerR - innerR) * 0.5
	moonR := outerR * 0.29
	moonDist := outerR * 1.12
	mx := cx + float32(math.Cos(moonAngle))*moonDist
	my := cy + float32(math.Sin(moonAngle))*moonDist

	// Two micro-droplets trailing along orbital tangent behind the sapphire moonlet.
	tangX := -float32(math.Sin(moonAngle))
	tangY := float32(math.Cos(moonAngle))
	d1x, d1y := mx-tangX*(moonR*1.85), my-tangY*(moonR*1.85)
	d2x, d2y := mx-tangX*(moonR*2.55), my-tangY*(moonR*2.55)

	pad := outerR*1.65 + moonR*1.5
	bounds := ui.Rect{X: cx - pad, Y: cy - pad, W: pad * 2, H: pad * 2}
	paintCosmosGridMask(pt, box, cell, bounds, ramp, alphaScale, func(gx, gy float32) (float32, float32) {
		bestVal := float32(0)
		bestHue := float32(0.5)

		// 1. Eclipsed hollow torus ring with Kong aurora sweep.
		tubeMaxDelta := halfTube + 2.0*s
		tubeMinR := max(float32(0), midR-tubeMaxDelta)
		tubeMaxR := midR + tubeMaxDelta
		rx, ry := gx-cx, gy-cy
		distRingSq := rx*rx + ry*ry

		mxOff, myOff := gx-mx, gy-my
		dMoonSq := mxOff*mxOff + myOff*myOff
		moonLim := max(moonR*1.58, moonR+2.0*s)
		dMoon := float32(0)
		dMoonReady := false
		if dMoonSq < moonLim*moonLim {
			dMoon = float32(math.Sqrt(float64(dMoonSq)))
			dMoonReady = true
		}

		if distRingSq >= tubeMinR*tubeMinR && distRingSq <= tubeMaxR*tubeMaxR {
			distRing := float32(math.Sqrt(float64(distRingSq)))
			tubeDelta := float32(math.Abs(float64(distRing - midR)))
			if tubeDelta < tubeMaxDelta {
				ang := math.Atan2(float64(ry), float64(rx)) - tilt
				hue := Clamp(float32(0.72+0.26*math.Sin(ang-0.35))+hueShift, 0.38, 1.0)
				val := 1 - Clamp(tubeDelta/halfTube, 0, 1)
				val = float32(math.Pow(float64(val), 0.72)) * 0.94
				// Crescent eclipse bite carved cleanly around the orbiting moonlet.
				if dMoonReady && dMoon < moonR*1.58 {
					bite := cosmosSmoothstep(moonR*1.02, moonR*1.58, dMoon)
					val *= bite
				}
				if val > bestVal {
					bestVal = val
					bestHue = hue
				}
			}
		}

		// 2. Orbiting sapphire moonlet with upper-left specular glint.
		if dMoonReady && dMoon < moonR+2.0*s {
			val := Clamp(1-dMoon/(moonR+1.6*s), 0, 1)
			val = float32(math.Sqrt(float64(val)))
			if mxOff < 0 && myOff < 0 {
				val = Clamp(val*1.12, 0, 1)
			}
			if val > bestVal {
				bestVal = val
				bestHue = Clamp(0.06+hueShift*0.4, 0, 0.25)
			}
		}

		// 3. Trailing orbital droplets.
		for idx, dp := range [2][3]float32{{d1x, d1y, moonR * 0.44}, {d2x, d2y, moonR * 0.30}} {
			dx, dy := gx-dp[0], gy-dp[1]
			lim := dp[2] + 1.8*s
			ddSq := dx*dx + dy*dy
			if ddSq < lim*lim {
				dd := float32(math.Sqrt(float64(ddSq)))
				val := Clamp((1-dd/lim)*(0.76-float32(idx)*0.18), 0, 1)
				if val > bestVal {
					bestVal = val
					bestHue = 0.88 - float32(idx)*0.12
				}
			}
		}
		return bestVal, bestHue
	})
}

func drawCosmosArcComet(pt *ui.Painter, f cosmosPhenomenonFrame) {
	box, cell, s, ramp, ev, life, alphaScale := f.box, f.cell, f.s, f.ramp, f.ev, f.life, f.alphaScale
	const samples = 16
	trailLen := 0.24 + 0.10*ev.scale
	uHead := -0.05 + life*1.10

	var pts [samples][2]float32
	minX, minY := float32(1e9), float32(1e9)
	maxX, maxY := float32(-1e9), float32(-1e9)
	for i := 0; i < samples; i++ {
		frac := float32(i) / float32(samples-1)
		u := Clamp(uHead-frac*trailLen, 0, 1)
		x, y, tx, ty := evalCosmosBezier(ev, u, box.W, box.H)
		tLen := float32(math.Hypot(float64(tx), float64(ty)))
		if tLen > 1 && frac > 0.05 {
			nx, ny := -ty/tLen, tx/tLen
			shimmer := float32(math.Sin(float64(frac*8.5)-ev.age*5.4+ev.phase)) * 3.8 * s * frac
			x += nx * shimmer
			y += ny * shimmer
		}
		pts[i] = [2]float32{x, y}
		minX = min(minX, x)
		minY = min(minY, y)
		maxX = max(maxX, x)
		maxY = max(maxY, y)
	}
	pad := 18 * s * ev.scale
	bounds := ui.Rect{X: minX - pad, Y: minY - pad, W: (maxX - minX) + pad*2, H: (maxY - minY) + pad*2}

	paintCosmosGridMask(pt, box, cell, bounds, ramp, alphaScale, func(gx, gy float32) (float32, float32) {
		best := float32(0)
		bestHue := float32(0.10)
		for i := 0; i < samples; i++ {
			frac := float32(i) / float32(samples-1)
			r := (7.8*(1-0.68*frac) + 2.5) * s * ev.scale
			d := float32(math.Hypot(float64(gx-pts[i][0]), float64(gy-pts[i][1])))
			if d < r {
				val := Clamp((1-d/r)*(1.0-0.68*frac), 0, 1)
				if val > best {
					best = val
					bestHue = Clamp(0.08+0.78*frac+ev.hueShift, 0, 1)
				}
			}
		}
		return best, bestHue
	})
}

func drawCosmosPulsarRipple(pt *ui.Painter, f cosmosPhenomenonFrame) {
	box, cell, s, ramp, ev, life, alphaScale := f.box, f.cell, f.s, f.ramp, f.ev, f.life, f.alphaScale
	cx := ev.p0x * box.W
	cy := ev.p0y * box.H
	maxR := 80 * s * ev.scale
	fadeOut := 1 - cosmosSmoothstep(0.68, 1.0, life)
	if fadeOut <= 0.02 {
		return
	}

	bounds := ui.Rect{X: cx - maxR - 10, Y: cy - maxR - 10, W: (maxR + 10) * 2, H: (maxR + 10) * 2}
	ringW := 11.5 * s * ev.scale
	lobes := float64(3 + int(ev.scale*2.0))
	ringDelay := float32(0.14 + ev.spinRate*0.20)
	paintCosmosGridMask(pt, box, cell, bounds, ramp, alphaScale*fadeOut, func(gx, gy float32) (float32, float32) {
		d := float32(math.Hypot(float64(gx-cx), float64(gy-cy)))
		ang := math.Atan2(float64(gy-cy), float64(gx-cx))
		mod := float32(0.74 + 0.26*math.Cos(lobes*ang+ev.phase+ev.age*(0.90+ev.spinRate*1.2)))
		best := float32(0)
		bestHue := float32(0.5)

		// Central ignition flash.
		coreR := 12 * s * ev.scale * (0.65 + 0.35*float32(math.Sin(float64(life)*math.Pi)))
		if d < coreR {
			val := (1 - d/coreR) * (1 - cosmosSmoothstep(0.35, 1.0, life)) * 0.95
			if val > best {
				best = val
				bestHue = 0.08
			}
		}
		// Two staggered expanding rings.
		for ringIdx, delay := range [2]float32{0.0, ringDelay} {
			if life <= delay {
				continue
			}
			rp := (life - delay) / (1 - delay)
			ease := 1 - (1-rp)*(1-rp)*(1-rp)
			rCur := maxR * (0.14 + 0.86*ease)
			delta := float32(math.Abs(float64(d - rCur)))
			if delta < ringW {
				val := (1 - delta/ringW) * mod * (1 - 0.35*rp) * (0.90 - float32(ringIdx)*0.16)
				if val > best {
					best = val
					bestHue = Clamp(0.38+0.48*rp+float32(ringIdx)*0.14+ev.hueShift, 0, 1)
				}
			}
		}
		return best, bestHue
	})
}

func drawShepherdCluster(pt *ui.Painter, box ui.Rect, cell, s float32, ramp cosmosColorRamp, ev *cosmosEvent, alphaScale float32) {
	life := Clamp(float32(ev.age/ev.dur), 0, 1)
	gx0, gy0, _, _ := evalCosmosBezier(ev, life, box.W, box.H)
	spd := 0.62 + ev.spinRate*1.12
	n := ev.count
	if n < 4 {
		n = 5
	}
	if n > 8 {
		n = 8
	}
	for i := 0; i < n; i++ {
		fi := float64(i)
		phi := ev.phase + fi*1.618
		lobe := float32(20 + (i%3)*7)
		ox := float32(math.Sin(ev.age*spd+phi))*lobe*s*ev.scale + float32((i%3)-1)*14*s
		oy := float32(math.Cos(ev.age*spd*0.84+phi*1.3))*(11+float32((i%2)*5))*s*ev.scale + float32(((i+1)%3)-1)*9*s
		mx := gx0 + ox
		my := gy0 + oy
		tx := mx - float32(math.Cos(ev.age*spd+phi))*7*s
		ty := my + float32(math.Sin(ev.age*spd*0.84+phi*1.3))*5*s
		hue := Clamp(float32(0.10+0.80*(fi/float64(n-1)))+ev.hueShift, 0, 1)

		rad := (5.8 + 1.8*float32(i%2)) * s * ev.scale
		bounds := ui.Rect{X: mx - rad - 10, Y: my - rad - 10, W: (rad + 10) * 2, H: (rad + 10) * 2}
		paintCosmosGridMask(pt, box, cell, bounds, ramp, alphaScale*0.85, func(px, py float32) (float32, float32) {
			dMain := float32(math.Hypot(float64(px-mx), float64(py-my)))
			dTail := float32(math.Hypot(float64(px-tx), float64(py-ty)))
			val := float32(0)
			if dMain < rad {
				val = Clamp(1-dMain/rad, 0, 1)
			}
			if dTail < rad*0.72 {
				tv := Clamp((1-dTail/(rad*0.72))*0.52, 0, 1)
				if tv > val {
					val = tv
				}
			}
			return val, hue
		})
	}
}

func drawCosmosBinarySpiral(pt *ui.Painter, f cosmosPhenomenonFrame) {
	box, cell, s, ramp, ev, life, alphaScale := f.box, f.cell, f.s, f.ramp, f.ev, f.life, f.alphaScale
	cx, cy, _, _ := evalCosmosBezier(ev, life, box.W, box.H)
	orbitR := 20 * s * ev.scale
	ang0 := ev.age*(1.0+ev.spinRate*4.0) + ev.phase

	pad := orbitR + 24*s
	bounds := ui.Rect{X: cx - pad, Y: cy - pad, W: pad * 2, H: pad * 2}
	paintCosmosGridMask(pt, box, cell, bounds, ramp, alphaScale, func(gx, gy float32) (float32, float32) {
		best := float32(0)
		bestHue := float32(0.5)
		for starIdx := 0; starIdx < 2; starIdx++ {
			hue := float32(0.06)
			rOrbit := orbitR * 0.85
			headR := 7.2 * s * ev.scale
			if starIdx == 1 {
				hue = 0.92
				rOrbit = orbitR * 1.05
				headR = 5.6 * s * ev.scale
			}
			for step := 0; step < 5; step++ {
				back := float64(step) * 0.34
				a := ang0 + float64(starIdx)*math.Pi - back
				rr := rOrbit * float32(1.0-0.06*float64(step))
				sx := cx + float32(math.Cos(a))*rr
				sy := cy + float32(math.Sin(a))*rr*0.62
				rad := headR * (1 - 0.14*float32(step))
				d := float32(math.Hypot(float64(gx-sx), float64(gy-sy)))
				if d < rad {
					val := (1 - d/rad) * (1 - 0.17*float32(step))
					if val > best {
						best = val
						bestHue = hue
					}
				}
			}
		}
		return best, bestHue
	})
}

func drawCosmosStarfuryEvent(pt *ui.Painter, f cosmosPhenomenonFrame) {
	box, cell, s, ramp, ev, life, alphaScale := f.box, f.cell, f.s, f.ramp, f.ev, f.life, f.alphaScale
	x0, y0 := ev.p0x*box.W, ev.p0y*box.H
	tx, ty := ev.p1x*box.W, ev.p1y*box.H
	drawCosmosStarBladeStrike(pt, box, cosmosBladeStrikeParams{cell: cell, s: s, ramp: ramp, x0: x0, y0: y0, tx: tx, ty: ty, life: life, strikeFrac: cosmosAmbientStrikeFrac, scale: ev.scale, hueShift: ev.hueShift, phase: ev.phase, alphaScale: alphaScale})
}

func drawCosmosMeteorTrio(pt *ui.Painter, f cosmosPhenomenonFrame) {
	box, cell, s, ramp, ev, life, alphaScale := f.box, f.cell, f.s, f.ramp, f.ev, f.life, f.alphaScale
	// Terraria Star Wrath style 3-star staggered high-sky diagonal volley.
	stagger := cosmosMeteorStagger(ev)
	span := cosmosMeteorSpan(ev)
	offsets := [3][2]float32{
		{-0.046 * box.W, -0.016 * box.H},
		{0, 0},
		{0.044 * box.W, 0.015 * box.H},
	}
	for idx := 0; idx < 3; idx++ {
		delay := float32(idx) * stagger
		if life < delay || life > delay+span {
			continue
		}
		localLife := Clamp((life-delay)/span, 0, 1)
		x0 := ev.p0x*box.W + offsets[idx][0]*0.80
		y0 := ev.p0y*box.H - float32(idx)*8*s
		tx := Clamp(ev.p1x*box.W+offsets[idx][0], 22, box.W-22)
		ty := Clamp(ev.p1y*box.H+offsets[idx][1], 22, box.H-22)
		sc := ev.scale * (0.98 - float32(idx)*0.07)
		drawCosmosStarBladeStrike(pt, box, cosmosBladeStrikeParams{cell: cell, s: s, ramp: ramp, x0: x0, y0: y0, tx: tx, ty: ty, life: localLife, strikeFrac: cosmosAmbientStrikeFrac, scale: sc, hueShift: ev.hueShift + float32(idx-1)*0.04, phase: ev.phase + float64(idx)*1.15, alphaScale: alphaScale * (1.0 - float32(idx)*0.06)})
	}
}

func drawCosmosInteractiveStrikes(pt *ui.Painter, box ui.Rect, cell, s float32, ramp cosmosColorRamp, st *DirectorState, now time.Time) {
	for i := range st.strikes {
		sk := &st.strikes[i]
		if !sk.active {
			continue
		}
		age := now.Sub(sk.startedAt).Seconds() - sk.delay
		if age < 0 {
			continue
		}
		total := sk.flightDur + sk.burstDur
		if total <= 0 || age >= total {
			sk.active = false
			continue
		}
		life := Clamp(float32(age/total), 0, 1)
		strikeFrac := Clamp(float32(sk.flightDur/total), 0.35, 0.80)
		drawCosmosStarBladeStrike(pt, box, cosmosBladeStrikeParams{cell: cell, s: s, ramp: ramp, x0: sk.x0, y0: sk.y0, tx: sk.tx, ty: sk.ty, life: life, strikeFrac: strikeFrac, scale: sk.scale, hueShift: sk.hueShift, phase: sk.phase, alphaScale: 1.0, interactive: sk.interactive})
	}
}

type cosmosBladeStrikeParams struct {
	cell        float32
	s           float32
	ramp        cosmosColorRamp
	x0          float32
	y0          float32
	tx          float32
	ty          float32
	life        float32
	strikeFrac  float32
	scale       float32
	hueShift    float32
	phase       float64
	alphaScale  float32
	interactive bool
}

type cosmosGridMaskSpec struct {
	box        ui.Rect
	cell       float32
	bounds     ui.Rect
	ramp       cosmosColorRamp
	alphaScale float32
	attnFn     func(lx, ly, w, h float32) float32
	sampleFn   func(gx, gy float32) (float32, float32)
}

type cosmosGridDotSpec struct {
	box        ui.Rect
	gx, gy     float32
	cell       float32
	intensity  float32
	hue        float32
	ramp       cosmosColorRamp
	alphaScale float32
}

func paintCosmosGridMask(pt *ui.Painter, box ui.Rect, cell float32, bounds ui.Rect, ramp cosmosColorRamp, alphaScale float32, sampleFn func(gx, gy float32) (float32, float32)) {
	paintCosmosGridMaskWithAttn(pt, cosmosGridMaskSpec{
		box: box, cell: cell, bounds: bounds, ramp: ramp, alphaScale: alphaScale,
		attnFn: cosmosComposerAttenuation, sampleFn: sampleFn,
	})
}

func paintCosmosGridMaskWithAttn(pt *ui.Painter, spec cosmosGridMaskSpec) {
	box, cell, bounds, ramp := spec.box, spec.cell, spec.bounds, spec.ramp
	alphaScale, attnFn, sampleFn := spec.alphaScale, spec.attnFn, spec.sampleFn
	if alphaScale <= 0.01 {
		return
	}
	minX := max(float32(0), bounds.X)
	maxX := min(box.W, bounds.X+bounds.W)
	minY := max(float32(0), bounds.Y)
	maxY := min(box.H, bounds.Y+bounds.H)
	if maxX <= minX || maxY <= minY {
		return
	}

	colStart := int(math.Floor(float64(minX / cell)))
	colEnd := int(math.Ceil(float64(maxX / cell)))
	rowStart := int(math.Floor(float64(minY / cell)))
	rowEnd := int(math.Ceil(float64(maxY / cell)))

	for r := rowStart; r <= rowEnd; r++ {
		gy := float32(r)*cell + cell*0.5
		if gy < 0 || gy > box.H {
			continue
		}
		for c := colStart; c <= colEnd; c++ {
			gx := float32(c)*cell + cell*0.5
			if gx < 0 || gx > box.W {
				continue
			}
			intensity, hue := sampleFn(gx, gy)
			if intensity <= 0.04 {
				continue
			}
			attn := float32(1)
			if attnFn != nil {
				attn = attnFn(gx, gy, box.W, box.H)
			}
			cosmosPaintGridDot(pt, cosmosGridDotSpec{
				box: box, gx: gx, gy: gy, cell: cell,
				intensity: intensity, hue: hue, ramp: ramp, alphaScale: alphaScale * attn,
			})
		}
	}
}

func cosmosPaintGridDot(pt *ui.Painter, spec cosmosGridDotSpec) {
	box, gx, gy, cell := spec.box, spec.gx, spec.gy, spec.cell
	intensity, hue, ramp, alphaScale := spec.intensity, spec.hue, spec.ramp, spec.alphaScale
	intensity = Clamp(intensity, 0, 1)
	if intensity <= 0.03 || alphaScale <= 0.01 {
		return
	}
	hue = Clamp(hue, 0, 1)
	rad := cell * (0.16 + 0.28*float32(math.Sqrt(float64(intensity))))

	var deep, mid, core style.Color
	switch {
	case hue < 0.20:
		deep, mid, core = ramp.sapphireDeep, ramp.sapphireMid, ramp.sapphireCore
	case hue < 0.30:
		k := (hue - 0.20) / 0.10
		deep = ramp.sapphireDeep.Mix(ramp.amberDeep, k)
		mid = ramp.sapphireMid.Mix(ramp.amberMid, k)
		core = ramp.sapphireCore.Mix(ramp.amberCore, k)
	case hue < 0.65:
		k := (hue - 0.30) / 0.35
		deep = ramp.amberDeep.Mix(ramp.clayDeep, k)
		mid = ramp.amberMid.Mix(ramp.clayMid, k)
		core = ramp.amberCore.Mix(ramp.clayCore, k)
	default:
		k := (hue - 0.65) / 0.35
		deep = ramp.clayDeep.Mix(ramp.violetDeep, k)
		mid = ramp.clayMid.Mix(ramp.violetMid, k)
		core = ramp.clayCore.Mix(ramp.violetCore, k)
	}

	var col style.Color
	if intensity < 0.54 {
		col = deep.Mix(mid, intensity/0.54)
	} else {
		col = mid.Mix(core, (intensity-0.54)/0.46)
	}

	var alpha float32
	if ramp.dark {
		alpha = Clamp((0.16+0.78*intensity*intensity)*alphaScale, 0, 0.94)
	} else {
		alpha = Clamp((0.09+0.56*intensity*intensity)*alphaScale, 0, 0.72)
	}
	if alpha < 0.025 {
		return
	}
	side := max(float32(1.5), rad*2)
	pt.Fill(ui.Rect{
		X: box.X + gx - side*0.5,
		Y: box.Y + gy - side*0.5,
		W: side,
		H: side,
	}, col.Alpha(alpha), 0)
}

func SnapGridCenter(lx, ly, cell float32) (float32, float32) {
	gx := float32(math.Floor(float64(lx/cell)))*cell + cell*0.5
	gy := float32(math.Floor(float64(ly/cell)))*cell + cell*0.5
	return gx, gy
}

func cosmosComposerAttenuation(lx, ly, w, h float32) float32 {
	cx := w * 0.50
	cy := h * 0.435
	hx := min(w*0.43, float32(334))
	hy := min(h*0.18, float32(104))
	ox := max(float32(0), float32(math.Abs(float64(lx-cx)))-hx)
	oy := max(float32(0), float32(math.Abs(float64(ly-cy)))-hy)
	dist := float32(math.Hypot(float64(ox), float64(oy)))
	return 0.06 + 0.94*cosmosSmoothstep(0, 38, dist)
}

func cosmosWakeAttenuation(lx, ly, w, h float32) float32 {
	cx := w * 0.50
	cy := h * 0.34
	hx := min(w*0.24, float32(165))
	hy := float32(18)
	ox := max(float32(0), float32(math.Abs(float64(lx-cx)))-hx)
	oy := max(float32(0), float32(math.Abs(float64(ly-cy)))-hy)
	dist := float32(math.Hypot(float64(ox), float64(oy)))
	return 0.55 + 0.45*cosmosSmoothstep(0, 28, dist)
}

func cosmosInteractiveAttenuation(lx, ly, w, h float32) float32 {
	cx := w * 0.50
	cy := h * 0.435
	hx := min(w*0.43, float32(334))
	hy := min(h*0.17, float32(98))
	ox := max(float32(0), float32(math.Abs(float64(lx-cx)))-hx)
	oy := max(float32(0), float32(math.Abs(float64(ly-cy)))-hy)
	dist := float32(math.Hypot(float64(ox), float64(oy)))
	return 0.06 + 0.94*cosmosSmoothstep(0, 24, dist)
}

func cosmosSmoothstep(edge0, edge1, x float32) float32 {
	if edge1 <= edge0 {
		return 1
	}
	t := Clamp((x-edge0)/(edge1-edge0), 0, 1)
	return t * t * (3 - 2*t)
}

func Clamp(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func mapBoolFloat(b bool, t, f float32) float32 {
	if b {
		return t
	}
	return f
}
