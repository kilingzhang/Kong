package cosmos

import (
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
		distRing := float32(math.Hypot(float64(gx-cx), float64(gy-cy)))
		tubeDelta := float32(math.Abs(float64(distRing - midR)))
		dMoon := float32(math.Hypot(float64(gx-mx), float64(gy-my)))
		if tubeDelta < halfTube+2.0*s {
			ang := math.Atan2(float64(gy-cy), float64(gx-cx)) - tilt
			hue := Clamp(float32(0.72+0.26*math.Sin(ang-0.35))+hueShift, 0.38, 1.0)
			val := 1 - Clamp(tubeDelta/halfTube, 0, 1)
			val = float32(math.Pow(float64(val), 0.72)) * 0.94
			// Crescent eclipse bite carved cleanly around the orbiting moonlet.
			if dMoon < moonR*1.58 {
				bite := cosmosSmoothstep(moonR*1.02, moonR*1.58, dMoon)
				val *= bite
			}
			if val > bestVal {
				bestVal = val
				bestHue = hue
			}
		}

		// 2. Orbiting sapphire moonlet with upper-left specular glint.
		if dMoon < moonR+2.0*s {
			val := Clamp(1-dMoon/(moonR+1.6*s), 0, 1)
			val = float32(math.Sqrt(float64(val)))
			if gx-mx < 0 && gy-my < 0 {
				val = Clamp(val*1.12, 0, 1)
			}
			if val > bestVal {
				bestVal = val
				bestHue = Clamp(0.06+hueShift*0.4, 0, 0.25)
			}
		}

		// 3. Trailing orbital droplets.
		for idx, dp := range [2][3]float32{{d1x, d1y, moonR * 0.44}, {d2x, d2y, moonR * 0.30}} {
			dd := float32(math.Hypot(float64(gx-dp[0]), float64(gy-dp[1])))
			if dd < dp[2]+1.8*s {
				val := Clamp((1-dd/(dp[2]+1.8*s))*(0.76-float32(idx)*0.18), 0, 1)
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

func drawCosmosStarBladeStrike(pt *ui.Painter, box ui.Rect, p cosmosBladeStrikeParams) {
	cell, s, ramp := p.cell, p.s, p.ramp
	x0, y0, tx, ty := p.x0, p.y0, p.tx, p.ty
	life, strikeFrac, scale, hueShift := p.life, p.strikeFrac, p.scale, p.hueShift
	phase, alphaScale, interactive := p.phase, p.alphaScale, p.interactive
	if alphaScale <= 0.02 || scale <= 0 {
		return
	}
	vx := tx - x0
	vy := ty - y0
	dist := float32(math.Hypot(float64(vx), float64(vy)))
	if dist < 4 {
		return
	}
	ux, uy := vx/dist, vy/dist
	nx, ny := -uy, ux

	tailMax := Clamp(dist*0.58, 118*s*scale, 238*s*scale)
	inFlight := life < strikeFrac

	var hx, hy float32
	var fp, bp float32
	var starFade, burstFade float32
	var curTail float32
	var spin float64
	var sparks [7][3]float32 // x, y, r

	if inFlight {
		fp = Clamp(life/strikeFrac, 0, 1)
		u := 0.78*fp + 0.22*fp*fp
		hx = x0 + vx*u
		hy = y0 + vy*u
		starFade = cosmosSmoothstep(0, 0.06, fp)
		curTail = tailMax * cosmosSmoothstep(0.02, 0.24, fp)
		spin = float64(life)*10.5 + phase
		for i := 0; i < 7; i++ {
			fi := float64(i)
			along := (18.0 + 18.0*float32(i)) * s * scale
			side := float32(1)
			if i%2 == 1 {
				side = -1
			}
			wiggle := side*(6.5+float32(i)*1.4)*s*scale + float32(math.Sin(phase+fi*2.1))*3.5*s*scale
			sparks[i] = [3]float32{
				hx - ux*along + nx*wiggle,
				hy - uy*along + ny*wiggle,
				(5.8 - float32(i)*0.28) * s * scale,
			}
		}
	} else {
		bp = Clamp((life-strikeFrac)/max(float32(0.05), 1-strikeFrac), 0, 1)
		burstFade = 1 - cosmosSmoothstep(0.42, 1.0, bp)
		if burstFade <= 0.02 {
			return
		}
		if bp < 0.22 {
			curTail = tailMax * 0.42 * (1 - bp/0.22)
		}
	}

	easeBurst := 1 - (1-bp)*(1-bp)*(1-bp)
	var shards [10][3]float32 // x, y, r
	if !inFlight {
		for k := 0; k < 10; k++ {
			fk := float64(k)
			ang := phase + fk*(math.Pi*2/10.0) + 0.22*math.Sin(phase*1.7+fk*2.3)
			speedMul := float32(0.68 + 0.48*float64((k*7)%5)*0.25)
			sd := (6.0 + 48.0*easeBurst*speedMul) * s * scale
			shards[k] = [3]float32{
				tx + float32(math.Cos(ang))*sd,
				ty + float32(math.Sin(ang))*sd + 16.0*bp*bp*s,
				(5.4 + 1.6*float32(k%2)) * s * scale * (1 - 0.30*bp),
			}
		}
	}

	// Compute tight bounding box covering visible trail, head, and burst shards.
	minX, minY := float32(1e9), float32(1e9)
	maxX, maxY := float32(-1e9), float32(-1e9)
	expand := func(px, py, pad float32) {
		minX = min(minX, px-pad)
		minY = min(minY, py-pad)
		maxX = max(maxX, px+pad)
		maxY = max(maxY, py+pad)
	}
	if inFlight {
		expand(hx, hy, 26*s*scale)
		expand(hx-ux*curTail, hy-uy*curTail, 18*s*scale)
	} else {
		expand(tx, ty, 64*s*scale)
		if curTail > 1 {
			expand(tx-ux*curTail, ty-uy*curTail, 14*s*scale)
		}
	}
	bounds := ui.Rect{
		X: max(float32(0), minX),
		Y: max(float32(0), minY),
		W: max(float32(0), min(box.W, maxX)-max(float32(0), minX)),
		H: max(float32(0), min(box.H, maxY)-max(float32(0), minY)),
	}
	if bounds.W <= 0 || bounds.H <= 0 {
		return
	}

	attnFn := cosmosComposerAttenuation
	if interactive {
		attnFn = cosmosInteractiveAttenuation
	}

	// Tapered 4-point star flare helper (thick near origin, needle-sharp tips, no boxy cross).
	sampleStarFlare := func(dx, dy, armL, baseW float32, rot float64) float32 {
		ca, sa := float32(math.Cos(rot)), float32(math.Sin(rot))
		rx := float32(math.Abs(float64(dx*ca + dy*sa)))
		ry := float32(math.Abs(float64(-dx*sa + dy*ca)))
		bestRay := float32(0)
		if rx < armL {
			t := rx / armL
			w := baseW * (1 - 0.78*t)
			if ry < w {
				v := (1 - t) * (1 - ry/w)
				if v > bestRay {
					bestRay = v
				}
			}
		}
		if ry < armL {
			t := ry / armL
			w := baseW * (1 - 0.78*t)
			if rx < w {
				v := (1 - t) * (1 - rx/w)
				if v > bestRay {
					bestRay = v
				}
			}
		}
		return bestRay
	}

	roseHue := Clamp(0.92+hueShift*0.4, 0.78, 1.0)
	paintCosmosGridMaskWithAttn(pt, cosmosGridMaskSpec{
		box: box, cell: cell, bounds: bounds, ramp: ramp, alphaScale: alphaScale,
		attnFn: attnFn,
		sampleFn: func(gx, gy float32) (float32, float32) {
		best := float32(0)
		bestHue := roseHue

		if inFlight {
			dx, dy := gx-hx, gy-hy
			d := float32(math.Hypot(float64(dx), float64(dy)))

			// 1. Crisp 5-point Starfury head + tapered rotating 4-point sparkle flare.
			if d < 22*s*scale {
				ang := math.Atan2(float64(dy), float64(dx)) - spin
				lobe := float32(0.5 + 0.5*math.Cos(5.0*ang))
				armR := (6.4 + 13.4*float32(math.Pow(float64(lobe), 1.65))) * s * scale
				if d < armR {
					val := (1 - d/armR) * starFade * 1.15
					hue := roseHue
					if d < 7.2*s*scale {
						hue = Clamp(0.05+(d/(7.2*s*scale))*0.55, 0.04, 0.75)
					}
					if val > best {
						best = Clamp(val, 0, 1)
						bestHue = hue
					}
				}
				if rayVal := sampleStarFlare(dx, dy, 21.5*s*scale, 5.2*s*scale, spin*0.4) * starFade; rayVal > best {
					best = Clamp(rayVal, 0, 1)
					bestHue = Clamp(0.05+0.88*(d/(21.5*s*scale)), 0.04, 0.96)
				}
			}

			// 2. Sleek needle-tapered diagonal velocity streak behind the star head.
			if curTail > 2 {
				along := -dx*ux - dy*uy
				if along >= -1.5*s && along <= curTail {
					perp := float32(math.Abs(float64(dx*nx + dy*ny)))
					tFrac := Clamp(along/curTail, 0, 1)
					halfW := (6.5*(1-0.82*tFrac) + 1.2) * s * scale
					if perp < halfW {
						shimmer := float32(0.86 + 0.14*math.Sin(float64(along)*0.22-float64(life)*28.0+phase))
						val := float32(math.Pow(float64(1-tFrac), 0.96)) * (1 - perp/halfW) * shimmer * starFade
						if val > best {
							best = val
							bestHue = Clamp(0.10+0.84*tFrac+hueShift*0.4, 0.06, 1.0)
						}
					}
				}
			}

			// 3. Detached twinkling stardust sparks trailing slightly off-axis.
			for i := 0; i < 7; i++ {
				ds := float32(math.Hypot(float64(gx-sparks[i][0]), float64(gy-sparks[i][1])))
				if ds < sparks[i][2] {
					tw := float32(0.50 + 0.50*math.Sin(float64(life)*34.0+float64(i)*1.9+phase))
					val := (1 - ds/sparks[i][2]) * tw * starFade * 0.92
					if val > best {
						best = val
						if i%2 == 0 {
							bestHue = 0.08
						} else {
							bestHue = roseHue
						}
					}
				}
			}
		} else {
			// Burst phase (life >= strikeFrac): pointed diamond starburst + flying shattered star shards.
			if curTail > 2 {
				dx, dy := gx-tx, gy-ty
				along := -dx*ux - dy*uy
				if along >= 0 && along <= curTail {
					perp := float32(math.Abs(float64(dx*nx + dy*ny)))
					tFrac := Clamp(along/curTail, 0, 1)
					halfW := 4.4 * (1 - 0.80*tFrac) * s * scale
					if halfW > 0.4 && perp < halfW {
						val := (1 - tFrac) * (1 - perp/halfW) * (1 - bp/0.22) * 0.82
						if val > best {
							best = val
							bestHue = roseHue
						}
					}
				}
			}

			dx, dy := gx-tx, gy-ty
			d := float32(math.Hypot(float64(dx), float64(dy)))

			// A. Crisp primary 4-ray + secondary diagonal 8-point starburst flash at landing point.
			if bp < 0.56 && d < 32*s*scale {
				flashFade := 1 - bp/0.56
				tilt := phase*0.18 + float64(bp)*0.28
				primary := sampleStarFlare(dx, dy, (25.0+8.0*(1-bp))*s*scale, 6.2*s*scale*(1-0.42*bp), tilt)
				diag := sampleStarFlare(dx, dy, (16.0+5.0*(1-bp))*s*scale, 4.6*s*scale*(1-0.42*bp), tilt+math.Pi/4.0) * 0.78
				core := float32(0)
				if d < 10*s*scale {
					core = (1 - d/(10*s*scale)) * 0.95
				}
				val := max(core, max(primary, diag)) * flashFade * 1.12
				if val > best {
					best = Clamp(val, 0, 1)
					bestHue = Clamp(0.05+0.90*(d/(26.0*s*scale)), 0.04, 0.98)
				}
			}

			// B. 10 radiating star-shards arcing outward with subtle gravity.
			for k := 0; k < 10; k++ {
				ds := float32(math.Hypot(float64(gx-shards[k][0]), float64(gy-shards[k][1])))
				if ds < shards[k][2] {
					tw := float32(0.52 + 0.48*math.Sin(float64(bp)*24.0+float64(k)*1.9+phase))
					val := (1 - ds/shards[k][2]) * tw * burstFade
					if val > best {
						best = val
						if k%2 == 0 {
							bestHue = 0.09
						} else {
							bestHue = roseHue
						}
					}
				}
			}
		}

		// Snap faint outer halo < 0.20 to 0 so grid-dot floor alpha never blurs sharp star geometry.
		if best <= 0.20 {
			return 0, bestHue
		}
		return cosmosSmoothstep(0.20, 0.96, best), bestHue
	}})
	if !inFlight && bp < 0.65 {
		flashA := (1 - bp/0.65) * mapBoolFloat(ramp.dark, 0.34, 0.20) * alphaScale
		DrawGlow(pt, box.X+tx, box.Y+ty, 36*s*scale*(0.5+0.8*bp), ramp.clayCore.Mix(ramp.sapphireCore, 0.45), flashA)
	}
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

	var deep, mid, core ui.Color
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

	var col ui.Color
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
