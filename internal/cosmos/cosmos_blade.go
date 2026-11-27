package cosmos

import (
	"github.com/egoist/mygo/ui"
	"math"
)

type cosmosBladeFlightState struct {
	hx, hy   float32
	ux, uy   float32
	curTail  float32
	starFade float32
	spin     float64
	sparks   [7][3]float32
}

type cosmosBladeBurstState struct {
	ux, uy    float32
	bp        float32
	curTail   float32
	burstFade float32
	shards    [10][3]float32
}

func drawCosmosStarBladeStrike(pt *ui.Painter, box ui.Rect, p cosmosBladeStrikeParams) {
	cell, s, ramp := p.cell, p.s, p.ramp
	x0, y0, tx, ty := p.x0, p.y0, p.tx, p.ty
	life, strikeFrac, scale, hueShift := p.life, p.strikeFrac, p.scale, p.hueShift
	alphaScale, interactive := p.alphaScale, p.interactive
	if alphaScale <= 0.02 || scale <= 0 {
		return
	}
	vx, vy := tx-x0, ty-y0
	dist := float32(math.Hypot(float64(vx), float64(vy)))
	if dist < 4 {
		return
	}
	ux, uy := vx/dist, vy/dist
	tailMax := Clamp(dist*0.58, 118*s*scale, 238*s*scale)
	inFlight := life < strikeFrac

	var flight cosmosBladeFlightState
	var burst cosmosBladeBurstState
	if inFlight {
		flight = buildCosmosBladeFlightState(p, ux, uy, vx, vy, tailMax)
	} else {
		var ok bool
		burst, ok = buildCosmosBladeBurstState(p, ux, uy, tailMax)
		if !ok {
			return
		}
	}

	bounds := computeCosmosBladeBounds(box, p, inFlight, flight, burst)
	if bounds.W <= 0 || bounds.H <= 0 {
		return
	}

	attnFn := cosmosComposerAttenuation
	if interactive {
		attnFn = cosmosInteractiveAttenuation
	}

	roseHue := Clamp(0.92+hueShift*0.4, 0.78, 1.0)
	paintCosmosGridMaskWithAttn(pt, cosmosGridMaskSpec{
		box: box, cell: cell, bounds: bounds, ramp: ramp, alphaScale: alphaScale,
		attnFn: attnFn,
		sampleFn: func(gx, gy float32) (float32, float32) {
			var best, bestHue float32
			if inFlight {
				best, bestHue = sampleCosmosBladeFlightMask(gx, gy, p, flight, roseHue)
			} else {
				best, bestHue = sampleCosmosBladeBurstMask(gx, gy, p, burst, roseHue)
			}
			// Snap faint outer halo < 0.20 to 0 so grid-dot floor alpha never blurs sharp star geometry.
			if best <= 0.20 {
				return 0, bestHue
			}
			return cosmosSmoothstep(0.20, 0.96, best), bestHue
		},
	})
	if !inFlight && burst.bp < 0.65 {
		flashA := (1 - burst.bp/0.65) * mapBoolFloat(ramp.dark, 0.34, 0.20) * alphaScale
		DrawGlow(pt, box.X+tx, box.Y+ty, 36*s*scale*(0.5+0.8*burst.bp), ramp.clayCore.Mix(ramp.sapphireCore, 0.45), flashA)
	}
}

func buildCosmosBladeFlightState(p cosmosBladeStrikeParams, ux, uy, vx, vy, tailMax float32) cosmosBladeFlightState {
	nx, ny := -uy, ux
	fp := Clamp(p.life/p.strikeFrac, 0, 1)
	u := 0.78*fp + 0.22*fp*fp
	hx, hy := p.x0+vx*u, p.y0+vy*u
	st := cosmosBladeFlightState{
		hx:       hx,
		hy:       hy,
		ux:       ux,
		uy:       uy,
		curTail:  tailMax * cosmosSmoothstep(0.02, 0.24, fp),
		starFade: cosmosSmoothstep(0, 0.06, fp),
		spin:     float64(p.life)*10.5 + p.phase,
	}
	for i := 0; i < 7; i++ {
		fi := float64(i)
		along := (18.0 + 18.0*float32(i)) * p.s * p.scale
		side := float32(1)
		if i%2 == 1 {
			side = -1
		}
		wiggle := side*(6.5+float32(i)*1.4)*p.s*p.scale + float32(math.Sin(p.phase+fi*2.1))*3.5*p.s*p.scale
		st.sparks[i] = [3]float32{
			hx - ux*along + nx*wiggle,
			hy - uy*along + ny*wiggle,
			(5.8 - float32(i)*0.28) * p.s * p.scale,
		}
	}
	return st
}

func buildCosmosBladeBurstState(p cosmosBladeStrikeParams, ux, uy, tailMax float32) (cosmosBladeBurstState, bool) {
	bp := Clamp((p.life-p.strikeFrac)/max(float32(0.05), 1-p.strikeFrac), 0, 1)
	burstFade := 1 - cosmosSmoothstep(0.42, 1.0, bp)
	if burstFade <= 0.02 {
		return cosmosBladeBurstState{}, false
	}
	var curTail float32
	if bp < 0.22 {
		curTail = tailMax * 0.42 * (1 - bp/0.22)
	}
	st := cosmosBladeBurstState{
		ux:        ux,
		uy:        uy,
		bp:        bp,
		curTail:   curTail,
		burstFade: burstFade,
	}
	easeBurst := 1 - (1-bp)*(1-bp)*(1-bp)
	for k := 0; k < 10; k++ {
		fk := float64(k)
		ang := p.phase + fk*(math.Pi*2/10.0) + 0.22*math.Sin(p.phase*1.7+fk*2.3)
		speedMul := float32(0.68 + 0.48*float64((k*7)%5)*0.25)
		sd := (6.0 + 48.0*easeBurst*speedMul) * p.s * p.scale
		st.shards[k] = [3]float32{
			p.tx + float32(math.Cos(ang))*sd,
			p.ty + float32(math.Sin(ang))*sd + 16.0*bp*bp*p.s,
			(5.4 + 1.6*float32(k%2)) * p.s * p.scale * (1 - 0.30*bp),
		}
	}
	return st, true
}

func computeCosmosBladeBounds(box ui.Rect, p cosmosBladeStrikeParams, inFlight bool, flight cosmosBladeFlightState, burst cosmosBladeBurstState) ui.Rect {
	minX, minY := float32(1e9), float32(1e9)
	maxX, maxY := float32(-1e9), float32(-1e9)
	expand := func(px, py, pad float32) {
		minX = min(minX, px-pad)
		minY = min(minY, py-pad)
		maxX = max(maxX, px+pad)
		maxY = max(maxY, py+pad)
	}
	if inFlight {
		expand(flight.hx, flight.hy, 26*p.s*p.scale)
		expand(flight.hx-flight.ux*flight.curTail, flight.hy-flight.uy*flight.curTail, 18*p.s*p.scale)
	} else {
		expand(p.tx, p.ty, 64*p.s*p.scale)
		if burst.curTail > 1 {
			expand(p.tx-burst.ux*burst.curTail, p.ty-burst.uy*burst.curTail, 14*p.s*p.scale)
		}
	}
	return ui.Rect{
		X: max(float32(0), minX),
		Y: max(float32(0), minY),
		W: max(float32(0), min(box.W, maxX)-max(float32(0), minX)),
		H: max(float32(0), min(box.H, maxY)-max(float32(0), minY)),
	}
}

// Tapered 4-point star flare helper (thick near origin, needle-sharp tips, no boxy cross).
func sampleCosmosStarFlare(dx, dy, armL, baseW float32, rot float64) float32 {
	ca, sa := float32(math.Cos(rot)), float32(math.Sin(rot))
	rx := float32(math.Abs(float64(dx*ca + dy*sa)))
	ry := float32(math.Abs(float64(-dx*sa + dy*ca)))
	bestRay := float32(0)
	if rx < armL {
		t := rx / armL
		w := baseW * (1 - 0.78*t)
		if ry < w {
			if v := (1 - t) * (1 - ry/w); v > bestRay {
				bestRay = v
			}
		}
	}
	if ry < armL {
		t := ry / armL
		w := baseW * (1 - 0.78*t)
		if rx < w {
			if v := (1 - t) * (1 - rx/w); v > bestRay {
				bestRay = v
			}
		}
	}
	return bestRay
}

func sampleCosmosBladeFlightMask(gx, gy float32, p cosmosBladeStrikeParams, st cosmosBladeFlightState, roseHue float32) (float32, float32) {
	s, scale, life, phase, hueShift := p.s, p.scale, p.life, p.phase, p.hueShift
	best := float32(0)
	bestHue := roseHue
	dx, dy := gx-st.hx, gy-st.hy
	d := float32(math.Hypot(float64(dx), float64(dy)))
	nx, ny := -st.uy, st.ux

	// 1. Crisp 5-point Starfury head + tapered rotating 4-point sparkle flare.
	if d < 22*s*scale {
		ang := math.Atan2(float64(dy), float64(dx)) - st.spin
		lobe := float32(0.5 + 0.5*math.Cos(5.0*ang))
		armR := (6.4 + 13.4*float32(math.Pow(float64(lobe), 1.65))) * s * scale
		if d < armR {
			val := (1 - d/armR) * st.starFade * 1.15
			hue := roseHue
			if d < 7.2*s*scale {
				hue = Clamp(0.05+(d/(7.2*s*scale))*0.55, 0.04, 0.75)
			}
			if val > best {
				best = Clamp(val, 0, 1)
				bestHue = hue
			}
		}
		if rayVal := sampleCosmosStarFlare(dx, dy, 21.5*s*scale, 5.2*s*scale, st.spin*0.4) * st.starFade; rayVal > best {
			best = Clamp(rayVal, 0, 1)
			bestHue = Clamp(0.05+0.88*(d/(21.5*s*scale)), 0.04, 0.96)
		}
	}

	// 2. Sleek needle-tapered diagonal velocity streak behind the star head.
	if st.curTail > 2 {
		along := -dx*st.ux - dy*st.uy
		if along >= -1.5*s && along <= st.curTail {
			perp := float32(math.Abs(float64(dx*nx + dy*ny)))
			tFrac := Clamp(along/st.curTail, 0, 1)
			halfW := (6.5*(1-0.82*tFrac) + 1.2) * s * scale
			if perp < halfW {
				shimmer := float32(0.86 + 0.14*math.Sin(float64(along)*0.22-float64(life)*28.0+phase))
				val := float32(math.Pow(float64(1-tFrac), 0.96)) * (1 - perp/halfW) * shimmer * st.starFade
				if val > best {
					best = val
					bestHue = Clamp(0.10+0.84*tFrac+hueShift*0.4, 0.06, 1.0)
				}
			}
		}
	}

	// 3. Detached twinkling stardust sparks trailing slightly off-axis.
	for i := 0; i < 7; i++ {
		ds := float32(math.Hypot(float64(gx-st.sparks[i][0]), float64(gy-st.sparks[i][1])))
		if ds < st.sparks[i][2] {
			tw := float32(0.50 + 0.50*math.Sin(float64(life)*34.0+float64(i)*1.9+phase))
			val := (1 - ds/st.sparks[i][2]) * tw * st.starFade * 0.92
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
	return best, bestHue
}

func sampleCosmosBladeBurstMask(gx, gy float32, p cosmosBladeStrikeParams, st cosmosBladeBurstState, roseHue float32) (float32, float32) {
	s, scale, phase := p.s, p.scale, p.phase
	best := float32(0)
	bestHue := roseHue
	dx, dy := gx-p.tx, gy-p.ty
	nx, ny := -st.uy, st.ux

	if st.curTail > 2 {
		along := -dx*st.ux - dy*st.uy
		if along >= 0 && along <= st.curTail {
			perp := float32(math.Abs(float64(dx*nx + dy*ny)))
			tFrac := Clamp(along/st.curTail, 0, 1)
			halfW := 4.4 * (1 - 0.80*tFrac) * s * scale
			if halfW > 0.4 && perp < halfW {
				val := (1 - tFrac) * (1 - perp/halfW) * (1 - st.bp/0.22) * 0.82
				if val > best {
					best = val
					bestHue = roseHue
				}
			}
		}
	}

	d := float32(math.Hypot(float64(dx), float64(dy)))
	// A. Crisp primary 4-ray + secondary diagonal 8-point starburst flash at landing point.
	if st.bp < 0.56 && d < 32*s*scale {
		flashFade := 1 - st.bp/0.56
		tilt := phase*0.18 + float64(st.bp)*0.28
		primary := sampleCosmosStarFlare(dx, dy, (25.0+8.0*(1-st.bp))*s*scale, 6.2*s*scale*(1-0.42*st.bp), tilt)
		diag := sampleCosmosStarFlare(dx, dy, (16.0+5.0*(1-st.bp))*s*scale, 4.6*s*scale*(1-0.42*st.bp), tilt+math.Pi/4.0) * 0.78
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
		ds := float32(math.Hypot(float64(gx-st.shards[k][0]), float64(gy-st.shards[k][1])))
		if ds < st.shards[k][2] {
			tw := float32(0.52 + 0.48*math.Sin(float64(st.bp)*24.0+float64(k)*1.9+phase))
			val := (1 - ds/st.shards[k][2]) * tw * st.burstFade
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
	return best, bestHue
}
