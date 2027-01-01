package cosmos

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"math"
	"time"
)

func (st *DirectorState) step(dt float64) {
	if dt <= 0 {
		return
	}
	const maxSubStep = 0.08
	for rem := dt; rem > 0; {
		sub := rem
		if sub > maxSubStep {
			sub = maxSubStep
		}
		rem -= sub
		st.elapsed += sub
		for i := range st.events {
			if !st.events[i].active {
				continue
			}
			st.events[i].age += sub
			if st.events[i].age >= st.events[i].dur {
				st.events[i] = cosmosEvent{}
			}
		}
		if st.elapsed >= st.nextSpawnAt {
			shower := st.elapsed < st.showerUntil
			active := st.activeEventCount()
			if active < 3 {
				st.spawnNext()
				active++
			}
			if shower && active < 3 && st.rng.F32() < 0.30 {
				st.spawnNext()
				active++
			}
			st.scheduleNextSpawn(active)
		}
	}
}

// Left alone, the sky slows down and comes to rest: it covers its whole
// pane, so each of its frames draws everything there again.
const (
	restAfter       = 30 * time.Second
	restAfterMobile = 15 * time.Second
	settleSeconds   = 4.0 // from full speed to rest
	wakeSeconds     = 0.8 // and back
)

// stir keeps the sky moving, or wakes it, because the user did something.
func (st *DirectorState) stir(now time.Time) {
	if st.wake(now) {
		st.woken.Update(func(n uint64) uint64 { return n + 1 })
	}
}

// wake has the sky go on from where it rests, and reports whether it did rest.
func (st *DirectorState) wake(now time.Time) bool {
	st.stirredAt = now
	if !st.resting {
		return false
	}
	st.resting, st.lastTick = false, now
	return true
}

// settle moves the pace by dt seconds towards rest or full speed, and
// returns the share of its full speed the sky has now.
func (st *DirectorState) settle(now time.Time, dt float64, mobile bool) float64 {
	after := restAfter
	if mobile {
		after = restAfterMobile
	}
	if now.Sub(st.stirredAt) < after {
		st.pace = min(1, st.pace+dt/wakeSeconds)
	} else {
		st.pace = max(0, st.pace-dt/settleSeconds)
	}
	st.resting = st.pace == 0 && !st.hasActiveInteractiveMotion(now)
	return st.pace * st.pace * (3 - 2*st.pace)
}

func (st *DirectorState) recordPointer(now time.Time, px, py float32, over bool) {
	if over != st.pointerOver || over && (px != st.pointerX || py != st.pointerY) {
		st.stir(now)
	}
	st.pointerOver = over
	if !over {
		st.hasPrevPointer = false
		return
	}
	st.pointerX = px
	st.pointerY = py

	if !st.hasPrevPointer {
		st.lastRippleX = px
		st.lastRippleY = py
		st.lastRippleAt = now
		st.hasPrevPointer = true
		st.pushWakeRipple(now, px, py)
		return
	}

	dx := px - st.lastRippleX
	dy := py - st.lastRippleY
	distSq := dx*dx + dy*dy
	if distSq < 11*11 {
		return
	}
	if !st.lastRippleAt.IsZero() && now.Sub(st.lastRippleAt) < 14*time.Millisecond && distSq < 24*24 {
		return
	}
	prevX, prevY := st.lastRippleX, st.lastRippleY
	st.lastRippleX = px
	st.lastRippleY = py
	st.lastRippleAt = now

	dist := float32(math.Sqrt(float64(distSq)))
	steps := 1
	if dist > 26 {
		steps = min(4, int(dist/22)+1)
	}
	for s := 1; s <= steps; s++ {
		t := float32(s) / float32(steps)
		st.pushWakeRipple(now, prevX+dx*t, prevY+dy*t)
	}
}

func (st *DirectorState) pushWakeRipple(now time.Time, px, py float32) {
	idx := st.rippleHead % len(st.ripples)
	st.rippleHead++
	hue := float32(0.08 + 0.84*math.Mod(float64(px+py)*0.007, 1.0))
	st.ripples[idx] = cosmosWakeRipple{
		active:    true,
		x:         px,
		y:         py,
		startedAt: now,
		dur:       0.78,
		maxR:      32,
		hue:       hue,
	}
}

func (st *DirectorState) hasActiveInteractiveMotion(now time.Time) bool {
	for i := range st.ripples {
		rp := &st.ripples[i]
		if rp.active && now.Sub(rp.startedAt).Seconds() <= rp.dur {
			return true
		}
	}
	for i := range st.pulses {
		ps := &st.pulses[i]
		if ps.active && now.Sub(ps.startedAt).Seconds() <= ps.dur {
			return true
		}
	}
	for i := range st.strikes {
		sk := &st.strikes[i]
		if sk.active && now.Sub(sk.startedAt).Seconds() < sk.delay+sk.flightDur+sk.burstDur {
			return true
		}
	}
	return false
}

func (st *DirectorState) observeDraft(now time.Time, draftLen int, motionDisabled bool) {
	if motionDisabled {
		if st.draftTracked && draftLen != st.lastDraftLen {
			st.stir(now)
		}
		st.draftTracked = true
		st.lastDraftLen = draftLen
		return
	}
	if !st.draftTracked {
		st.draftTracked = true
		st.lastDraftLen = draftLen
		return
	}
	if draftLen == st.lastDraftLen {
		return
	}
	st.lastDraftLen = draftLen
	st.stir(now)
	if !st.lastKeyPulseAt.IsZero() && now.Sub(st.lastKeyPulseAt) < 130*time.Millisecond {
		return
	}
	st.lastKeyPulseAt = now
	st.pushPulse(now, 0.85, 0.24, false)
}

func (st *DirectorState) triggerSubmitPulse(now time.Time) {
	st.ensureInit(0, now)
	st.stir(now)
	st.pushPulse(now, 1.15, 0.50, true)

	w, h := st.lastBoxW, st.lastBoxH
	if w <= 0 || h <= 0 {
		w, h = 800, 600
	}
	// Summon a celebratory 3-star Star Wrath volley into open-sky zones around the composer.
	targets := [3][2]float32{
		{w * st.rng.Range32(0.14, 0.28), h * st.rng.Range32(0.14, 0.25)},
		{w * st.rng.Range32(0.72, 0.88), h * st.rng.Range32(0.14, 0.25)},
		{w * st.rng.Range32(0.16, 0.84), h * st.rng.Range32(0.76, 0.88)},
	}
	if st.rng.Intn(2) == 1 {
		targets[2][0] = w * st.rng.Range32(0.74, 0.90)
	} else {
		targets[2][0] = w * st.rng.Range32(0.10, 0.26)
	}
	for i := 0; i < 3; i++ {
		tx, ty := targets[i][0], targets[i][1]
		y0 := -st.rng.Range32(36, 72)
		sign := float32(1)
		if tx < w*0.5 {
			sign = -1
		}
		dxMag := max(float32(52), (ty-y0)*st.rng.Range32(0.32, 0.54))
		st.pushStarStrike(cosmosStarStrike{
			active:      true,
			startedAt:   now,
			delay:       float64(i) * 0.11,
			flightDur:   st.rng.Range64(0.48, 0.64),
			burstDur:    st.rng.Range64(0.36, 0.48),
			x0:          tx - sign*dxMag,
			y0:          y0,
			tx:          tx,
			ty:          ty,
			scale:       st.rng.Range32(0.95, 1.14),
			hueShift:    st.rng.Range32(-0.08, 0.08),
			phase:       st.rng.Range64(0, math.Pi*2),
			interactive: true,
		})
	}
}

func (st *DirectorState) pushStarStrike(sk cosmosStarStrike) {
	idx := st.strikeHead % len(st.strikes)
	st.strikeHead++
	st.strikes[idx] = sk
}

func (st *DirectorState) summonStarfuryClick(now time.Time, seedOverride uint64, lx, ly float32) {
	st.ensureInit(seedOverride, now)
	st.stir(now)
	w, h := st.lastBoxW, st.lastBoxH
	if w <= 0 || h <= 0 {
		w, h = 800, 600
	}
	if ly < 6 || cosmosComposerAttenuation(lx, ly, w, h) < 0.35 {
		return
	}

	y0 := -st.rng.Range32(32, 68)
	sign := float32(1)
	if lx < w*0.24 {
		sign = -1
	} else if lx > w*0.76 {
		sign = 1
	} else if st.rng.Intn(2) == 1 {
		sign = -1
	}
	dxMag := max(float32(48), (ly-y0)*st.rng.Range32(0.30, 0.56))
	x0 := lx - sign*dxMag

	flightDur := st.rng.Range64(0.46, 0.62)
	burstDur := st.rng.Range64(0.36, 0.48)
	st.pushStarStrike(cosmosStarStrike{
		active:      true,
		startedAt:   now,
		delay:       0,
		flightDur:   flightDur,
		burstDur:    burstDur,
		x0:          x0,
		y0:          y0,
		tx:          lx,
		ty:          ly,
		scale:       st.rng.Range32(0.98, 1.18),
		hueShift:    st.rng.Range32(-0.08, 0.08),
		phase:       st.rng.Range64(0, math.Pi*2),
		interactive: true,
	})

	// 30% chance to summon a crisp Star Wrath twin echo trailing shortly behind.
	if st.rng.F32() < 0.30 {
		offX := st.rng.Range32(26, 42)
		if st.rng.Intn(2) == 1 {
			offX = -offX
		}
		offY := st.rng.Range32(-16, 16)
		tx2 := Clamp(lx+offX, 24, w-24)
		ty2 := Clamp(ly+offY, 24, h-24)
		if cosmosComposerAttenuation(tx2, ty2, w, h) >= 0.35 {
			st.pushStarStrike(cosmosStarStrike{
				active:      true,
				startedAt:   now,
				delay:       st.rng.Range64(0.09, 0.14),
				flightDur:   flightDur * st.rng.Range64(0.92, 1.08),
				burstDur:    burstDur,
				x0:          x0 + offX*0.75,
				y0:          y0 - st.rng.Range32(10, 24),
				tx:          tx2,
				ty:          ty2,
				scale:       st.rng.Range32(0.84, 1.02),
				hueShift:    st.rng.Range32(-0.08, 0.08),
				phase:       st.rng.Range64(0, math.Pi*2),
				interactive: true,
			})
		}
	}
}

func (st *DirectorState) pushPulse(now time.Time, dur float64, strength float32, submit bool) {
	idx := st.pulseHead % len(st.pulses)
	st.pulseHead++
	st.pulses[idx] = cosmosComposerPulse{
		active:    true,
		startedAt: now,
		dur:       dur,
		strength:  strength,
		submit:    submit,
	}
}

func (st *DirectorState) Init(seed uint64, now time.Time) { st.init(seed, now) }

func (st *DirectorState) TriggerSubmitPulse(now time.Time) { st.triggerSubmitPulse(now) }

func (st *DirectorState) RecordPointer(now time.Time, x, y float32, over bool) {
	st.recordPointer(now, x, y, over)
}

func (st *DirectorState) SummonStarfuryClick(now time.Time, seedOverride uint64, x, y float32) {
	st.summonStarfuryClick(now, seedOverride, x, y)
}

func (st *DirectorState) ObserveDraft(now time.Time, draftLen int, disableMotion bool) {
	st.observeDraft(now, draftLen, disableMotion)
}

func (st *DirectorState) Elapsed() float64 { return st.elapsed }

func (st *DirectorState) PulseHead() int { return st.pulseHead }

func (st *DirectorState) PulseActive(i int) bool {
	if i < 0 || i >= len(st.pulses) {
		return false
	}
	return st.pulses[i].active
}

func (st *DirectorState) StrikeHead() int { return st.strikeHead }

func (st *DirectorState) RippleHead() int { return st.rippleHead }

func (st *DirectorState) PickKindAndAdvance() PhenomenonKind {
	k := st.pickKind()
	st.lastKind2 = st.lastKind1
	st.lastKind1 = k
	st.lastZone = (st.lastZone + 1) % 3
	return k
}

// DrawOpts configures a cosmos.Draw pass.
type DrawOpts struct {
	SeedOverride   uint64
	Speed          float64
	MotionDisabled bool
	Mobile         bool
	// Paused freezes the live scene where it is and schedules no frames,
	// for a window the user is not working in.
	Paused bool
}

// Show draws the sky behind what el holds, again as the user wakes it and as
// what opts tells changes.
func Show(el ui.Element, p Palette, st *DirectorState, opts func() DrawOpts) {
	el.Draw(func(pt *ui.Painter, box ui.Rect) { Draw(pt, box, p, st, ui.Untrack(opts)) })
	type now struct {
		opts  DrawOpts
		woken uint64
	}
	ui.Watch(func() now { return now{opts(), st.woken.Get()} }, func(_, _ now) { el.Repaint() })
}

// Draw renders the interactive empty-session cosmos scene.
func Draw(pt *ui.Painter, box ui.Rect, p Palette, st *DirectorState, o DrawOpts) {
	if box.W < 120 || box.H < 120 {
		return
	}
	cell := float32(4.5)
	if o.Mobile {
		cell = 9.0
	}
	s := Clamp(min(box.W/620, box.H/460), 0.58, 1.08)

	if o.MotionDisabled {
		drawCosmosStaticScene(pt, box, cell, s, p)
		return
	}

	now := pt.Now()
	st.lastBoxW = box.W
	st.lastBoxH = box.H
	if !st.initialized {
		st.init(NewSeed(o.SeedOverride), now)
	} else if o.Paused {
		st.paused = true
		now = st.lastTick
	} else if st.paused {
		st.paused = false
		st.lastTick = now
		st.wake(now)
	} else if st.resting {
		now = st.lastTick
	} else {
		rawDt := now.Sub(st.lastTick).Seconds()
		st.lastTick = now
		if rawDt > 0 {
			if rawDt > 12.0 {
				rawDt = 12.0
			}
			speed := o.Speed
			if speed <= 0 {
				speed = 1.08
			}
			st.step(rawDt * speed * st.settle(now, rawDt, o.Mobile))
		}
	}
	if o.Paused || st.resting {
		// No frames until the window is active again or the user does
		// something here (Show).
	} else if st.hasActiveInteractiveMotion(now) {
		pt.AnimationFrame()
	} else if o.Mobile {
		pt.RepaintAfter(66 * time.Millisecond)
	} else {
		pt.RepaintAfter(33 * time.Millisecond)
	}
	ramp := makeCosmosColorRamp(p)

	pt.Clip(box, 0, func() {
		drawCosmosMatrixLattice(pt, box, cell*4, p)
		drawCosmosHD2DNebulaBloom(pt, box, p)
		drawCosmosStardust(pt, box, cell, ramp, st, now, 1.0)
		drawCosmosComposerWaves(pt, box, cell, ramp, st, now)
		drawCosmosPointerWakes(pt, box, cell, ramp, st, now)
		for i := range st.events {
			ev := &st.events[i]
			if !ev.active {
				continue
			}
			drawCosmosPhenomenon(pt, box, cell, s, ramp, ev, 1.0)
		}
		drawCosmosInteractiveStrikes(pt, box, cell, s, ramp, st, now)
	})
}

func drawCosmosMatrixLattice(pt *ui.Painter, box ui.Rect, macro float32, p Palette) {
	dark := p.Dark
	if macro < 8 {
		return
	}
	cols := int(math.Ceil(float64(box.W / macro)))
	rows := int(math.Ceil(float64(box.H / macro)))
	lineCol := p.Border.Alpha(0.18)
	if dark {
		lineCol = p.Text.Alpha(0.018)
	}
	for r := 1; r < rows; r++ {
		y := box.Y + float32(r)*macro
		pt.Fill(ui.Rect{X: box.X, Y: y - 0.35, W: box.W, H: 0.7}, lineCol, 0)
	}
	for c := 1; c < cols; c++ {
		x := box.X + float32(c)*macro
		pt.Fill(ui.Rect{X: x - 0.35, Y: box.Y, W: 0.7, H: box.H}, lineCol, 0)
	}
}

func drawCosmosStaticScene(pt *ui.Painter, box ui.Rect, cell, s float32, p Palette) {
	// Static Reduced Motion / Off scene: deterministic, balanced Kong motif + quiet stardust, zero timers.
	staticStars := [18]cosmosStarMote{
		{fx: 0.11, fy: 0.14, peak: 0.72, hue: 0.12},
		{fx: 0.24, fy: 0.19, peak: 0.55, hue: 0.62},
		{fx: 0.42, fy: 0.11, peak: 0.62, hue: 0.48},
		{fx: 0.87, fy: 0.23, peak: 0.78, hue: 0.90},
		{fx: 0.14, fy: 0.84, peak: 0.68, hue: 0.82},
		{fx: 0.39, fy: 0.88, peak: 0.52, hue: 0.24},
		{fx: 0.63, fy: 0.86, peak: 0.64, hue: 0.54},
		{fx: 0.84, fy: 0.79, peak: 0.74, hue: 0.14},
		{fx: 0.92, fy: 0.64, peak: 0.58, hue: 0.72},
		{fx: 0.08, fy: 0.58, peak: 0.56, hue: 0.35},
		{fx: 0.19, fy: 0.72, peak: 0.60, hue: 0.18},
		{fx: 0.56, fy: 0.14, peak: 0.50, hue: 0.84},
		{fx: 0.91, fy: 0.38, peak: 0.48, hue: 0.42},
		{fx: 0.07, fy: 0.34, peak: 0.54, hue: 0.74},
		{fx: 0.71, fy: 0.91, peak: 0.58, hue: 0.88},
		{fx: 0.49, fy: 0.82, peak: 0.46, hue: 0.52},
		{fx: 0.31, fy: 0.13, peak: 0.60, hue: 0.08},
		{fx: 0.79, fy: 0.12, peak: 0.52, hue: 0.66},
	}
	ramp := makeCosmosColorRamp(p)
	pt.Clip(box, 0, func() {
		drawCosmosMatrixLattice(pt, box, cell*4, p)
		drawCosmosHD2DNebulaBloom(pt, box, p)
		maxAlpha := float32(0.14)
		if !p.Dark {
			maxAlpha = 0.10
		}
		for _, m := range staticStars {
			gx, gy := SnapGridCenter(m.fx*box.W, m.fy*box.H, cell)
			attn := cosmosComposerAttenuation(gx, gy, box.W, box.H)
			cosmosPaintGridDot(pt, cosmosGridDotSpec{box: box, gx: gx, gy: gy, cell: cell, intensity: m.peak, hue: m.hue, ramp: ramp, alphaScale: maxAlpha * attn})
		}
		drawKongOrbiterBody(pt, kongOrbiterDrawArgs{box: box, cell: cell, s: s, ramp: ramp, cx: box.W * 0.74, cy: box.H * 0.165, scale: 1.0, moonAngle: -0.58, tilt: 0.25, hueShift: 0, alphaScale: 0.76})
		evCluster := cosmosEvent{
			active: true, kind: KindShepherdCluster, zone: 1,
			age: 8.0, dur: 16.0,
			p0x: 0.16, p0y: 0.81, cx: 0.28, cy: 0.79, p1x: 0.42, p1y: 0.83,
			scale: 0.95, count: 6, phase: 1.2,
		}
		drawShepherdCluster(pt, box, cell, s, ramp, &evCluster, 0.68)
	})
}

func drawCosmosHD2DNebulaBloom(pt *ui.Painter, box ui.Rect, p Palette) {
	dark := p.Dark
	secondary, tertiary := p.Secondary, p.Tertiary
	span := min(box.W, box.H)
	if span <= 0 {
		return
	}
	spots := [2]struct {
		fx, fy, mul float32
		col         style.Color
	}{
		{goldenInv, goldenFourth, 0.30, tertiary},
		{goldenMinor, goldenThird, 0.28, secondary},
	}
	for _, s := range spots {
		attn := cosmosComposerAttenuation(box.W*s.fx, box.H*s.fy, box.W, box.H)
		if attn <= 0.15 {
			continue
		}
		alpha := mapBoolFloat(dark, 0.14, 0.07) * attn
		DrawGlow(pt, box.X+box.W*s.fx, box.Y+box.H*s.fy, span*s.mul, s.col, alpha)
	}
}

func cosmosStarGlint(t, every, phase float64, gain float32) float32 {
	if every <= 0 || gain <= 0 {
		return 0
	}
	const window = 0.70
	cycle := math.Mod(t+phase*every, every)
	if cycle < 0 || cycle >= window {
		return 0
	}
	p := cycle / window
	if p < 0.22 {
		p /= 0.22
	} else {
		p = 1 - (p-0.22)/0.78
	}
	return float32(p*p) * gain
}

func drawCosmosStardust(pt *ui.Painter, box ui.Rect, cell float32, ramp cosmosColorRamp, st *DirectorState, now time.Time, alphaMul float32) {
	baseMax := float32(0.26)
	if !ramp.dark {
		baseMax = 0.32
	}
	pointerWeight := float32(0)
	if st.pointerOver {
		pointerWeight = cosmosWakeAttenuation(st.pointerX, st.pointerY, box.W, box.H)
	}

	for i := range st.stars {
		m := &st.stars[i]
		px := m.fx*box.W + m.driftAmpX*float32(
			math.Sin(st.elapsed*m.driftFreqX+m.phase)+
				0.32*math.Sin(st.elapsed*m.driftFreqX*2.37+m.phase*1.9),
		)
		py := m.fy*box.H + m.driftAmpY*float32(
			math.Cos(st.elapsed*m.driftFreqY+m.phase*0.8)+
				0.28*math.Cos(st.elapsed*m.driftFreqY*1.83+m.phase*1.4),
		)
		gx, gy := SnapGridCenter(px, py, cell)
		if gx < 0 || gx > box.W || gy < 0 || gy > box.H {
			continue
		}
		attn := cosmosComposerAttenuation(gx, gy, box.W, box.H)
		if attn <= 0.05 {
			continue
		}
		breath := 0.5 + 0.5*math.Sin(st.elapsed*m.twinkleF+m.phase)
		flicker := 0.5 + 0.5*math.Sin(st.elapsed*m.twinkleF*2.53+m.phase*0.61)
		glint := cosmosStarGlint(st.elapsed, m.glintEvery, m.glintPhase, m.glintGain)
		tw := float32(0.30 + 0.52*breath*breath + 0.18*flicker)
		boost := float32(0)
		if pointerWeight > 0.02 {
			dx := gx - st.pointerX
			dy := gy - st.pointerY
			dSq := dx*dx + dy*dy
			if dSq < 76*76 {
				d := float32(math.Sqrt(float64(dSq)))
				boost += 0.42 * pointerWeight * (1 - cosmosSmoothstep(0, 76, d))
			}
		}
		boost += cosmosPulseRimAt(gx, gy, box.W, box.H, st, now) * 0.45
		alpha := baseMax*alphaMul*m.peak*(tw+glint*0.90)*attn + boost*attn*0.26
		if ramp.dark {
			alpha *= 1.70
		} else {
			alpha *= 2.30
		}
		peak := Clamp(m.peak*(0.55+0.45*tw)+glint*0.40+boost, 0.2, 1.0)
		cosmosPaintGridDot(pt, cosmosGridDotSpec{box: box, gx: gx, gy: gy, cell: cell, intensity: peak, hue: m.hue, ramp: ramp, alphaScale: alpha})
	}
}

func cosmosPulseRimAt(lx, ly, w, h float32, st *DirectorState, now time.Time) float32 {
	cx := w * 0.50
	cy := h * 0.455
	hx := min(w*0.42, float32(330))
	hy := min(h*0.18, float32(96))
	ox := max(float32(0), float32(math.Abs(float64(lx-cx)))-hx)
	oy := max(float32(0), float32(math.Abs(float64(ly-cy)))-hy)
	dist := float32(math.Hypot(float64(ox), float64(oy)))

	best := float32(0)
	for i := range st.pulses {
		pl := &st.pulses[i]
		if !pl.active {
			continue
		}
		age := now.Sub(pl.startedAt).Seconds()
		if age < 0 || age > pl.dur {
			pl.active = false
			continue
		}
		prog := float32(age / pl.dur)
		ease := 1 - (1-prog)*(1-prog)*(1-prog)
		targetDist := 12 + ease*125
		ringW := float32(28)
		if pl.submit {
			targetDist = 16 + ease*195
			ringW = 36
		}
		delta := float32(math.Abs(float64(dist - targetDist)))
		if delta < ringW {
			env := (1 - prog) * (1 - delta/ringW) * pl.strength
			if env > best {
				best = env
			}
		}
	}
	return best
}

func drawCosmosComposerWaves(pt *ui.Painter, box ui.Rect, cell float32, ramp cosmosColorRamp, st *DirectorState, now time.Time) {
	hasActive := false
	for i := range st.pulses {
		pl := &st.pulses[i]
		if !pl.active {
			continue
		}
		age := now.Sub(pl.startedAt).Seconds()
		if age < 0 || age > pl.dur {
			pl.active = false
			continue
		}
		hasActive = true
	}
	if !hasActive {
		return
	}

	cx := box.W * 0.50
	cy := box.H * 0.455
	hx := min(box.W*0.42, float32(330))
	hy := min(box.H*0.18, float32(96))
	bounds := ui.Rect{
		X: max(float32(0), cx-hx-210),
		Y: max(float32(0), cy-hy-210),
		W: min(box.W, (hx+210)*2),
		H: min(box.H, (hy+210)*2),
	}
	paintCosmosGridMask(pt, box, cell, bounds, ramp, 0.34, func(gx, gy float32) (float32, float32) {
		rim := cosmosPulseRimAt(gx, gy, box.W, box.H, st, now)
		if rim <= 0.04 {
			return 0, 0.5
		}
		ang := math.Atan2(float64(gy-cy), float64(gx-cx))
		mod := float32(0.75 + 0.25*math.Sin(ang*5.0+st.elapsed*1.8))
		hue := float32(0.5 + 0.45*math.Sin(ang+st.elapsed*0.6))
		return Clamp(rim*1.45*mod, 0, 1), Clamp(hue, 0, 1)
	})
}

func drawCosmosPointerWakes(pt *ui.Painter, box ui.Rect, cell float32, ramp cosmosColorRamp, st *DirectorState, now time.Time) {
	peakFade := float32(0.34)
	if !ramp.dark {
		peakFade = 0.40
	}
	for i := range st.ripples {
		rp := &st.ripples[i]
		if !rp.active {
			continue
		}
		age := now.Sub(rp.startedAt).Seconds()
		if age < 0 || age > rp.dur {
			rp.active = false
			continue
		}
		prog := float32(age / rp.dur)
		ease := 1 - (1-prog)*(1-prog)*(1-prog)
		rCur := 5 + rp.maxR*ease
		fade := (1 - cosmosSmoothstep(0.15, 1.0, prog)) * peakFade
		if fade <= 0.02 {
			continue
		}
		pad := rCur + cell*2.5
		bounds := ui.Rect{X: rp.x - pad, Y: rp.y - pad, W: pad * 2, H: pad * 2}
		paintCosmosGridMaskWithAttn(pt, cosmosGridMaskSpec{
			box: box, cell: cell, bounds: bounds, ramp: ramp, alphaScale: fade,
			attnFn: cosmosWakeAttenuation,
			sampleFn: func(gx, gy float32) (float32, float32) {
				thickness := float32(9.0 * (1 - 0.3*prog))
				maxR := rCur + thickness
				minR := rCur - thickness
				dx := gx - rp.x
				dy := gy - rp.y
				dSq := dx*dx + dy*dy
				if dSq > maxR*maxR || (minR > 0 && dSq < minR*minR) {
					return 0, rp.hue
				}
				d := float32(math.Sqrt(float64(dSq)))
				delta := float32(math.Abs(float64(d - rCur)))
				if delta > thickness {
					return 0, rp.hue
				}
				val := (1 - delta/thickness) * (1 - prog*0.35)
				return Clamp(val, 0, 1), rp.hue
			}})
	}
}

func evalCosmosBezier(ev *cosmosEvent, u, w, h float32) (x, y, tx, ty float32) {
	u = Clamp(u, 0, 1)
	one := 1 - u
	p0x, p0y := ev.p0x*w, ev.p0y*h
	cx, cy := ev.cx*w, ev.cy*h
	p1x, p1y := ev.p1x*w, ev.p1y*h
	x = one*one*p0x + 2*one*u*cx + u*u*p1x
	y = one*one*p0y + 2*one*u*cy + u*u*p1y
	tx = 2*one*(cx-p0x) + 2*u*(p1x-cx)
	ty = 2*one*(cy-p0y) + 2*u*(p1y-cy)
	return x, y, tx, ty
}
