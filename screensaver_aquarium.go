package main

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	screensaverFishCount   = 8
	screensaverPelletCount = 14
	screensaverBubbleCount = 14

	screensaverFishGrowthPerMeal = 0.045
	screensaverFishMealCap       = 14
)

// screensaverFishSpecies describes one kind of fish by its silhouette, coloring
// and habits. Rows are horizontal spans of body cells, top to bottom, in cell
// units around the body anchor; tailLen stretches the tail fin and longFin
// grows the dorsal and ventral fins.
type screensaverFishSpecies struct {
	colorIdx  int
	rows      [][2]float32
	tailLen   int
	longFin   bool
	bands     []float32
	bandStyle int // 0 none, 1 light bands, 2 dark stripes
	stripe    bool
	bigEye    bool
	speedMul  float32
	depth     float32
}

var screensaverFishSpeciesTable = []screensaverFishSpecies{
	{
		// Neon tetra: slim cyan body with a bright lateral stripe.
		colorIdx: 0,
		rows:     [][2]float32{{-2, 2}, {-2, 4}, {-1, 3}},
		tailLen:  2,
		stripe:   true,
		speedMul: 1.18,
		depth:    0.44,
	},
	{
		// Goldfish: round amber body with a long flowing tail.
		colorIdx: 1,
		rows:     [][2]float32{{-1, 2}, {-2, 3}, {-2, 3}, {-1, 2}},
		tailLen:  3,
		longFin:  true,
		speedMul: 0.82,
		depth:    0.60,
	},
	{
		// Angelfish: tall violet body with dark vertical stripes.
		colorIdx:  2,
		rows:      [][2]float32{{-1, 1}, {-2, 2}, {-2, 3}, {-2, 2}, {-1, 1}},
		tailLen:   1,
		longFin:   true,
		bands:     []float32{-1, 1},
		bandStyle: 2,
		speedMul:  0.62,
		depth:     0.40,
	},
	{
		// Clownfish: coral body with two light bands.
		colorIdx:  3,
		rows:      [][2]float32{{-2, 2}, {-2, 3}, {-1, 2}},
		tailLen:   2,
		bands:     []float32{-1, 1},
		bandStyle: 1,
		speedMul:  1.0,
		depth:     0.54,
	},
	{
		// Puffer: short round body, big eye, hugging the lower water.
		colorIdx: 4,
		rows:     [][2]float32{{-1, 1}, {-2, 2}, {-2, 2}, {-1, 1}},
		tailLen:  1,
		bigEye:   true,
		speedMul: 0.56,
		depth:    0.72,
	},
}

type screensaverFish struct {
	x, y         float32
	angle        float32
	speed        float32
	scale        float32
	species      int
	growth       float32
	growthTarget float32
	eaten        int
	phase        float64
	facing       float32
	nibbleAt     time.Time
	nextBubble   time.Time
}

type screensaverPellet struct {
	active bool
	x, y   float32
	bornAt time.Time
}

type screensaverBubble struct {
	active bool
	x, y   float32
	bornAt time.Time
	phase  float64
	size   float32
}

type screensaverFishColors struct {
	body  ui.Color
	belly ui.Color
	fin   ui.Color
	eye   ui.Color
}

// screensaverAquarium is the small pixel fish tank living inside the
// screensaver. Fish drift on their own, chase pellets dropped by a click, and
// blow the occasional bubble. Its clock only advances while the screensaver
// draws, so a hidden or minimized window never wakes the tank.
type screensaverAquarium struct {
	initialized bool
	lastTick    time.Time
	t           float64
	fish        [screensaverFishCount]screensaverFish
	pellets     [screensaverPelletCount]screensaverPellet
	pelletHead  int
	bubbles     [screensaverBubbleCount]screensaverBubble
	bubbleHead  int
	rng         cosmosPRNG
	w, h        float32
}

func (aq *screensaverAquarium) ensureInit(seed uint64, now time.Time, w, h float32) {
	if w <= 0 || h <= 0 {
		return
	}
	if aq.initialized {
		if math.Abs(float64(w-aq.w)) < 0.5 && math.Abs(float64(h-aq.h)) < 0.5 {
			return
		}
		if aq.w > 0 && aq.h > 0 {
			sx, sy := w/aq.w, h/aq.h
			for i := range aq.fish {
				aq.fish[i].x *= sx
				aq.fish[i].y *= sy
			}
			for i := range aq.pellets {
				aq.pellets[i].x *= sx
				aq.pellets[i].y *= sy
			}
			for i := range aq.bubbles {
				aq.bubbles[i].x *= sx
				aq.bubbles[i].y *= sy
			}
			aq.w, aq.h = w, h
			return
		}
	}

	aq.initialized = true
	aq.lastTick = now
	aq.w, aq.h = w, h
	aq.rng = cosmosPRNG{state: newCosmosSeed(seed)}
	for i := range aq.fish {
		f := &aq.fish[i]
		f.x = aq.rng.range32(0.10, 0.90) * w
		f.y = aq.rng.range32(0.18, 0.82) * h
		f.angle = aq.rng.range32(-0.22, 0.22)
		if aq.rng.f32() < 0.5 {
			f.angle = float32(math.Pi) - f.angle
		}
		f.speed = aq.rng.range32(8.5, 19.5)
		f.scale = aq.rng.range32(0.82, 1.18)
		f.species = i % len(screensaverFishSpeciesTable)
		f.growth = 1
		f.growthTarget = 1
		f.phase = aq.rng.range64(0, math.Pi*2)
		f.facing = 1
		if math.Cos(float64(f.angle)) < 0 {
			f.facing = -1
		}
		f.nextBubble = now.Add(time.Duration(aq.rng.range32(2.5, 6.5) * float32(time.Second)))
	}
}

// pause keeps bubbles from bursting all at once after the window resumes.
func (aq *screensaverAquarium) pause(now time.Time) {
	if !aq.initialized {
		return
	}
	if !aq.lastTick.IsZero() {
		if delta := now.Sub(aq.lastTick); delta > 0 {
			for i := range aq.fish {
				aq.fish[i].nextBubble = aq.fish[i].nextBubble.Add(delta)
			}
		}
	}
	aq.lastTick = now
}

// freeze parks the tank for Reduce Motion while keeping the fish visible.
func (aq *screensaverAquarium) freeze(now time.Time) {
	if !aq.initialized {
		return
	}
	aq.pause(now)
}

func (aq *screensaverAquarium) feed(now time.Time, x, y float32) {
	if !aq.initialized {
		return
	}
	x = clampCosmos(x, aq.w*0.04, aq.w*0.96)
	y = clampCosmos(y, aq.h*0.06, aq.h*0.92)
	for i := 0; i < 5; i++ {
		ang := aq.rng.range64(0, math.Pi*2)
		rad := aq.rng.range32(6, 34)
		idx := aq.pelletHead % len(aq.pellets)
		aq.pelletHead++
		aq.pellets[idx] = screensaverPellet{
			active: true,
			x:      x + float32(math.Cos(ang))*rad,
			y:      y + float32(math.Sin(ang))*rad*0.55,
			bornAt: now,
		}
	}
}

func (aq *screensaverAquarium) advance(now time.Time, dt float64, w, h float32, st *onboardingFluidState) {
	if !aq.initialized || dt <= 0 {
		return
	}
	// A long gap means the tank was paused; shift bubble deadlines so the
	// whole school does not exhale at once on resume.
	if !aq.lastTick.IsZero() {
		if gap := now.Sub(aq.lastTick); gap > time.Second {
			for i := range aq.fish {
				aq.fish[i].nextBubble = aq.fish[i].nextBubble.Add(gap)
			}
		}
	}
	aq.lastTick = now
	aq.t += dt
	step := float32(dt)

	for i := range aq.fish {
		f := &aq.fish[i]
		species := screensaverFishSpeciesTable[f.species%len(screensaverFishSpeciesTable)]
		f.growth += (f.growthTarget - f.growth) * float32(1-math.Exp(-dt*2.4))

		var target *screensaverPellet
		best := float32(math.MaxFloat32)
		for j := range aq.pellets {
			p := &aq.pellets[j]
			if !p.active {
				continue
			}
			dx, dy := p.x-f.x, p.y-f.y
			d2 := dx*dx + dy*dy
			if d2 < best {
				best = d2
				target = p
			}
		}
		sense := float32(360) * f.growth
		seeking := target != nil && best < sense*sense

		var vx, vy float32
		if seeking {
			dx, dy := target.x-f.x, target.y-f.y
			d := float32(math.Hypot(float64(dx), float64(dy)))
			if d > 0.001 {
				vx, vy = dx/d, dy/d
			}
		} else {
			wobble := math.Sin(aq.t*0.9+f.phase)*0.55 + math.Sin(aq.t*0.37+f.phase*1.7)*0.35
			vx = float32(math.Cos(float64(f.angle) + wobble*0.55))
			vy = float32(math.Sin(float64(f.angle)+wobble*0.55)) * 0.72
			// Each species keeps loosely to its own depth in the tank.
			bandY := (species.depth + float32(math.Sin(aq.t*0.12+f.phase*2))*0.035) * h
			vy += (bandY - f.y) * 0.0036
		}

		// Soft edge repulsion keeps the school away from the glass.
		margin := float32(84)
		if f.x < margin {
			vx += (1 - f.x/margin) * 1.6
		} else if f.x > w-margin {
			vx -= (1 - (w-f.x)/margin) * 1.6
		}
		if f.y < margin {
			vy += (1 - f.y/margin) * 1.9
		} else if f.y > h-margin {
			vy -= (1 - (h-f.y)/margin) * 1.9
		}

		desired := float32(math.Atan2(float64(vy), float64(vx)))
		delta := math.Atan2(math.Sin(float64(desired-f.angle)), math.Cos(float64(desired-f.angle)))
		f.angle += float32(delta) * float32(1-math.Exp(-dt*2.2))

		speed := f.speed * species.speedMul * (1.12 - 0.12*f.growth)
		if seeking {
			speed *= 1.55
		}
		f.x += float32(math.Cos(float64(f.angle))) * speed * step
		f.y += float32(math.Sin(float64(f.angle))) * speed * step * 0.72
		f.x = clampCosmos(f.x, 18, w-18)
		f.y = clampCosmos(f.y, 18, h-18)

		if c := math.Cos(float64(f.angle)); math.Abs(c) > 0.18 {
			if c > 0 {
				f.facing = 1
			} else {
				f.facing = -1
			}
		}

		if target != nil && best <= 13*13 {
			target.active = false
			f.eaten++
			f.growthTarget = 1 + float32(min(f.eaten, screensaverFishMealCap))*screensaverFishGrowthPerMeal
			f.nibbleAt = now.Add(240 * time.Millisecond)
			if st != nil {
				st.emitWave(now, target.x, target.y, 36, 0.12, 0.34)
			}
			if aq.rng.f32() < 0.6 {
				aq.spawnBubble(now, f)
			}
		}

		if !f.nextBubble.IsZero() && now.After(f.nextBubble) {
			aq.spawnBubble(now, f)
			f.nextBubble = now.Add(time.Duration(aq.rng.range32(3.0, 7.5) * float32(time.Second)))
		}
	}

	for j := range aq.pellets {
		p := &aq.pellets[j]
		if !p.active {
			continue
		}
		if now.Sub(p.bornAt) > 32*time.Second {
			p.active = false
			continue
		}
		if p.y < h-20 {
			p.y += 9.5 * step
		}
	}

	for i := range aq.bubbles {
		b := &aq.bubbles[i]
		if !b.active {
			continue
		}
		age := now.Sub(b.bornAt)
		if age < 0 || age > 5200*time.Millisecond {
			b.active = false
			continue
		}
		b.y -= 13.5 * step
	}
}

func (aq *screensaverAquarium) spawnBubble(now time.Time, f *screensaverFish) {
	idx := aq.bubbleHead % len(aq.bubbles)
	aq.bubbleHead++
	aq.bubbles[idx] = screensaverBubble{
		active: true,
		x:      f.x + f.facing*20*f.scale,
		y:      f.y - 4,
		bornAt: now,
		phase:  aq.rng.range64(0, math.Pi*2),
		size:   aq.rng.range32(0.30, 0.52),
	}
}

func (aq *screensaverAquarium) fishColors(dark bool, p uiPalette) [5]screensaverFishColors {
	primary, secondary, tertiary := pixelAccents(dark, p)
	warn := p.Warning
	if warn.A == 0 {
		warn = uiColors(dark).Warning
	}
	highlight := ui.RGB(255, 255, 255)
	if dark {
		highlight = p.Text
	}
	build := func(body ui.Color) screensaverFishColors {
		return screensaverFishColors{
			body:  body,
			belly: body.Mix(highlight, 0.52),
			fin:   body.Mix(p.Canvas, 0.40),
			eye:   p.Text,
		}
	}
	return [5]screensaverFishColors{
		build(tertiary),
		build(primary.Mix(warn, 0.60)),
		build(secondary),
		build(primary),
		build(warn.Mix(p.Text, 0.18)),
	}
}

func (aq *screensaverAquarium) draw(pt *ui.Painter, box ui.Rect, cell float32, dark bool, p uiPalette, now time.Time, disableMotion bool) {
	if !aq.initialized || cell <= 0 {
		return
	}
	colors := aq.fishColors(dark, p)
	warn := p.Warning
	if warn.A == 0 {
		warn = uiColors(dark).Warning
	}
	highlight := ui.RGB(255, 255, 255)
	if dark {
		highlight = p.Text
	}

	for i := range aq.pellets {
		pel := &aq.pellets[i]
		if !pel.active {
			continue
		}
		age := now.Sub(pel.bornAt)
		fade := float32(1)
		if age > 26*time.Second {
			fade = clampCosmos(1-float32(age-26*time.Second)/float32(6*time.Second), 0, 1)
		}
		cx := box.X + pel.x
		cy := box.Y + pel.y
		halo := cell * 0.95
		pt.Fill(ui.Rect{X: cx - halo*0.5, Y: cy - halo*0.5, W: halo, H: halo}, warn.Alpha(0.10*fade), 0)
		sz := max(float32(3.0), cell*0.52)
		pt.Fill(ui.Rect{X: cx - sz*0.5, Y: cy - sz*0.5, W: sz, H: sz}, warn.Mix(p.Text, 0.30).Alpha(0.92*fade), 0)
	}

	for i := range aq.fish {
		f := &aq.fish[i]
		species := screensaverFishSpeciesTable[f.species%len(screensaverFishSpeciesTable)]
		fs := f.scale * f.growth
		px := max(float32(2.4), cell*0.66*fs)
		unit := cell * fs
		wag := 0
		if !disableMotion {
			wag = int(math.Round(math.Sin(aq.t*3.0 + f.phase)))
		}
		nibble := 0
		if !disableMotion && now.Before(f.nibbleAt) {
			nibble = 1
		}

		drawCell := func(u, v float32, col ui.Color) {
			if f.facing < 0 {
				u = -u
			}
			cx := box.X + f.x + u*unit
			cy := box.Y + f.y + v*unit
			pt.Fill(ui.Rect{X: cx - px*0.5, Y: cy - px*0.5, W: px, H: px}, col, 0)
		}

		fc := colors[species.colorIdx%len(colors)]
		bodyCol := fc.body.Alpha(mapBoolFloat(dark, 0.92, 0.94))
		topCol := fc.body.Mix(highlight, 0.22).Alpha(mapBoolFloat(dark, 0.90, 0.93))
		bellyCol := fc.belly.Alpha(mapBoolFloat(dark, 0.86, 0.90))
		finCol := fc.fin.Alpha(0.86)
		bandCol := bellyCol
		if species.bandStyle == 2 {
			bandCol = finCol
		}

		// Tail, stepping in whole cells like a pixel sprite.
		for k := 0; k < species.tailLen; k++ {
			drawCell(float32(-3-k), float32(wag), finCol)
		}
		forkU := float32(-2 - species.tailLen)
		drawCell(forkU, float32(wag-1), finCol)
		drawCell(forkU, float32(wag+1), finCol)

		rows := species.rows
		vStart := -len(rows) / 2
		// Dorsal and ventral fins give each species its silhouette.
		finU := float32(1)
		drawCell(finU, float32(vStart-1), finCol)
		drawCell(finU, float32(vStart+len(rows)), finCol)
		if species.longFin {
			drawCell(finU-1, float32(vStart-1), finCol)
			drawCell(finU-1, float32(vStart+len(rows)), finCol)
		}

		eyeRow := len(rows) / 2
		if eyeRow >= len(rows) {
			eyeRow = len(rows) - 1
		}
		for ri, span := range rows {
			v := float32(vStart + ri)
			col := bodyCol
			switch {
			case ri == 0:
				col = topCol
			case ri == len(rows)-1:
				col = bellyCol
			}
			if species.stripe && ri == len(rows)/2 {
				col = bellyCol
			}
			for u := span[0]; u <= span[1]; u++ {
				cellCol := col
				for _, band := range species.bands {
					if u == band {
						cellCol = bandCol
						break
					}
				}
				drawCell(u, v, cellCol)
			}
		}

		// Eye near the nose, with a one-cell gulp when a pellet is eaten.
		eyeU := rows[eyeRow][1] - 1
		eyeV := float32(vStart + eyeRow)
		drawCell(eyeU, eyeV, fc.eye.Alpha(0.95))
		if species.bigEye {
			drawCell(eyeU, eyeV-1, fc.eye.Alpha(0.95))
		}
		if nibble > 0 {
			drawCell(rows[eyeRow][1], eyeV, fc.belly.Alpha(0.95))
		}
	}

	for i := range aq.bubbles {
		b := &aq.bubbles[i]
		if !b.active {
			continue
		}
		age := now.Sub(b.bornAt)
		if age < 0 || age > 5200*time.Millisecond {
			continue
		}
		life := float32(age) / float32(5200*time.Millisecond)
		alpha := (1 - life) * 0.42
		drift := float32(math.Sin(float64(age.Seconds())*1.9+b.phase)) * cell * 0.7
		sz := max(float32(3), cell*b.size)
		th := max(float32(1), sz*0.22)
		cx := box.X + b.x + drift
		cy := box.Y + b.y
		col := colors[0].body.Alpha(alpha)
		pt.Fill(ui.Rect{X: cx - sz*0.5, Y: cy - sz*0.5, W: sz, H: th}, col, 0)
		pt.Fill(ui.Rect{X: cx - sz*0.5, Y: cy + sz*0.5 - th, W: sz, H: th}, col, 0)
		pt.Fill(ui.Rect{X: cx - sz*0.5, Y: cy - sz*0.5, W: th, H: sz}, col, 0)
		pt.Fill(ui.Rect{X: cx + sz*0.5 - th, Y: cy - sz*0.5, W: th, H: sz}, col, 0)
	}
}
