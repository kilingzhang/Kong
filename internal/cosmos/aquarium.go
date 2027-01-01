package cosmos

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	AquariumFishCount   = 8
	AquariumPelletCount = 14
	AquariumBubbleCount = 14

	aquariumFishGrowthPerMeal = 0.045
	aquariumFishMealCap       = 14
)

// AquariumFishSpecies describes one kind of fish by its silhouette, coloring
// and habits. Rows are horizontal spans of body cells, top to bottom, in cell
// units around the body anchor; tailLen stretches the tail fin and longFin
// grows the dorsal and ventral fins.
type AquariumFishSpecies struct {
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

var AquariumFishSpeciesTable = []AquariumFishSpecies{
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

type AquariumFish struct {
	X, Y         float32
	Angle        float32
	Speed        float32
	Scale        float32
	Species      int
	Growth       float32
	GrowthTarget float32
	Eaten        int
	phase        float64
	facing       float32
	nibbleAt     time.Time
	nextBubble   time.Time
}

type AquariumPellet struct {
	Active bool
	X, Y   float32
	BornAt time.Time
}

type AquariumBubble struct {
	Active bool
	X, Y   float32
	BornAt time.Time
	phase  float64
	size   float32
}

type aquariumFishColors struct {
	body  s.Color
	belly s.Color
	fin   s.Color
	eye   s.Color
}

// AquariumPalette provides theme colors needed to paint the pixel aquarium.
type AquariumPalette struct {
	Primary   s.Color
	Secondary s.Color
	Tertiary  s.Color
	Warning   s.Color
	Text      s.Color
	Canvas    s.Color
}

// Aquarium is the small pixel fish tank living inside the screensaver.
// Fish drift on their own, chase pellets dropped by a click, and blow the
// occasional bubble. Its clock only advances while the screensaver draws,
// so a hidden or minimized window never wakes the tank.
type Aquarium struct {
	Initialized bool
	lastTick    time.Time
	t           float64
	Fish        [AquariumFishCount]AquariumFish
	Pellets     [AquariumPelletCount]AquariumPellet
	pelletHead  int
	Bubbles     [AquariumBubbleCount]AquariumBubble
	bubbleHead  int
	rng         PRNG
	w, h        float32
}

func (aq *Aquarium) EnsureInit(seed uint64, now time.Time, w, h float32) {
	if w <= 0 || h <= 0 {
		return
	}
	if aq.Initialized {
		if math.Abs(float64(w-aq.w)) < 0.5 && math.Abs(float64(h-aq.h)) < 0.5 {
			return
		}
		if aq.w > 0 && aq.h > 0 {
			sx, sy := w/aq.w, h/aq.h
			for i := range aq.Fish {
				aq.Fish[i].X *= sx
				aq.Fish[i].Y *= sy
			}
			for i := range aq.Pellets {
				aq.Pellets[i].X *= sx
				aq.Pellets[i].Y *= sy
			}
			for i := range aq.Bubbles {
				aq.Bubbles[i].X *= sx
				aq.Bubbles[i].Y *= sy
			}
			aq.w, aq.h = w, h
			return
		}
	}

	aq.Initialized = true
	aq.lastTick = now
	aq.w, aq.h = w, h
	aq.rng = NewPRNG(NewSeed(seed))
	for i := range aq.Fish {
		f := &aq.Fish[i]
		f.X = aq.rng.Range32(0.10, 0.90) * w
		f.Y = aq.rng.Range32(0.18, 0.82) * h
		f.Angle = aq.rng.Range32(-0.22, 0.22)
		if aq.rng.F32() < 0.5 {
			f.Angle = float32(math.Pi) - f.Angle
		}
		f.Speed = aq.rng.Range32(8.5, 19.5)
		f.Scale = aq.rng.Range32(0.82, 1.18)
		f.Species = i % len(AquariumFishSpeciesTable)
		f.Growth = 1
		f.GrowthTarget = 1
		f.phase = aq.rng.Range64(0, math.Pi*2)
		f.facing = 1
		if math.Cos(float64(f.Angle)) < 0 {
			f.facing = -1
		}
		f.nextBubble = now.Add(time.Duration(aq.rng.Range32(2.5, 6.5) * float32(time.Second)))
	}
}

// Pause keeps bubbles from bursting all at once after the window resumes.
func (aq *Aquarium) Pause(now time.Time) {
	if !aq.Initialized {
		return
	}
	if !aq.lastTick.IsZero() {
		if delta := now.Sub(aq.lastTick); delta > 0 {
			for i := range aq.Fish {
				aq.Fish[i].nextBubble = aq.Fish[i].nextBubble.Add(delta)
			}
		}
	}
	aq.lastTick = now
}

// Freeze parks the tank for Reduce Motion while keeping the fish visible.
func (aq *Aquarium) Freeze(now time.Time) {
	if !aq.Initialized {
		return
	}
	aq.Pause(now)
}

func (aq *Aquarium) Feed(now time.Time, x, y float32) {
	if !aq.Initialized {
		return
	}
	x = Clamp(x, aq.w*0.04, aq.w*0.96)
	y = Clamp(y, aq.h*0.06, aq.h*0.92)
	for i := 0; i < 5; i++ {
		ang := aq.rng.Range64(0, math.Pi*2)
		rad := aq.rng.Range32(6, 34)
		idx := aq.pelletHead % len(aq.Pellets)
		aq.pelletHead++
		aq.Pellets[idx] = AquariumPellet{
			Active: true,
			X:      x + float32(math.Cos(ang))*rad,
			Y:      y + float32(math.Sin(ang))*rad*0.55,
			BornAt: now,
		}
	}
}

func (aq *Aquarium) Advance(now time.Time, dt float64, w, h float32, emitWave func(now time.Time, x, y, radius, amp float32, dur float64)) {
	if !aq.Initialized || dt <= 0 {
		return
	}
	if !aq.lastTick.IsZero() {
		if gap := now.Sub(aq.lastTick); gap > time.Second {
			for i := range aq.Fish {
				aq.Fish[i].nextBubble = aq.Fish[i].nextBubble.Add(gap)
			}
		}
	}
	aq.lastTick = now
	aq.t += dt
	step := float32(dt)

	for i := range aq.Fish {
		f := &aq.Fish[i]
		species := AquariumFishSpeciesTable[f.Species%len(AquariumFishSpeciesTable)]
		f.Growth += (f.GrowthTarget - f.Growth) * float32(1-math.Exp(-dt*2.4))

		var target *AquariumPellet
		best := float32(math.MaxFloat32)
		for j := range aq.Pellets {
			p := &aq.Pellets[j]
			if !p.Active {
				continue
			}
			dx, dy := p.X-f.X, p.Y-f.Y
			d2 := dx*dx + dy*dy
			if d2 < best {
				best = d2
				target = p
			}
		}
		sense := float32(360) * f.Growth
		seeking := target != nil && best < sense*sense

		var vx, vy float32
		if seeking {
			dx, dy := target.X-f.X, target.Y-f.Y
			d := float32(math.Hypot(float64(dx), float64(dy)))
			if d > 0.001 {
				vx, vy = dx/d, dy/d
			}
		} else {
			wobble := math.Sin(aq.t*0.9+f.phase)*0.55 + math.Sin(aq.t*0.37+f.phase*1.7)*0.35
			vx = float32(math.Cos(float64(f.Angle) + wobble*0.55))
			vy = float32(math.Sin(float64(f.Angle)+wobble*0.55)) * 0.72
			bandY := (species.depth + float32(math.Sin(aq.t*0.12+f.phase*2))*0.035) * h
			vy += (bandY - f.Y) * 0.0036
		}

		margin := float32(84)
		if f.X < margin {
			vx += (1 - f.X/margin) * 1.6
		} else if f.X > w-margin {
			vx -= (1 - (w-f.X)/margin) * 1.6
		}
		if f.Y < margin {
			vy += (1 - f.Y/margin) * 1.9
		} else if f.Y > h-margin {
			vy -= (1 - (h-f.Y)/margin) * 1.9
		}

		desired := float32(math.Atan2(float64(vy), float64(vx)))
		delta := math.Atan2(math.Sin(float64(desired-f.Angle)), math.Cos(float64(desired-f.Angle)))
		f.Angle += float32(delta) * float32(1-math.Exp(-dt*2.2))

		speed := f.Speed * species.speedMul * (1.12 - 0.12*f.Growth)
		if seeking {
			speed *= 1.55
		}
		f.X += float32(math.Cos(float64(f.Angle))) * speed * step
		f.Y += float32(math.Sin(float64(f.Angle))) * speed * step * 0.72
		f.X = Clamp(f.X, 18, w-18)
		f.Y = Clamp(f.Y, 18, h-18)

		if c := math.Cos(float64(f.Angle)); math.Abs(c) > 0.18 {
			if c > 0 {
				f.facing = 1
			} else {
				f.facing = -1
			}
		}

		if target != nil && best <= 13*13 {
			target.Active = false
			f.Eaten++
			f.GrowthTarget = 1 + float32(min(f.Eaten, aquariumFishMealCap))*aquariumFishGrowthPerMeal
			f.nibbleAt = now.Add(240 * time.Millisecond)
			if emitWave != nil {
				emitWave(now, target.X, target.Y, 36, 0.12, 0.34)
			}
			if aq.rng.F32() < 0.6 {
				aq.spawnBubble(now, f)
			}
		}

		if !f.nextBubble.IsZero() && now.After(f.nextBubble) {
			aq.spawnBubble(now, f)
			f.nextBubble = now.Add(time.Duration(aq.rng.Range32(3.0, 7.5) * float32(time.Second)))
		}
	}

	for j := range aq.Pellets {
		p := &aq.Pellets[j]
		if !p.Active {
			continue
		}
		if now.Sub(p.BornAt) > 32*time.Second {
			p.Active = false
			continue
		}
		if p.Y < h-20 {
			p.Y += 9.5 * step
		}
	}

	for i := range aq.Bubbles {
		b := &aq.Bubbles[i]
		if !b.Active {
			continue
		}
		age := now.Sub(b.BornAt)
		if age < 0 || age > 5200*time.Millisecond {
			b.Active = false
			continue
		}
		b.Y -= 13.5 * step
	}
}

func (aq *Aquarium) spawnBubble(now time.Time, f *AquariumFish) {
	idx := aq.bubbleHead % len(aq.Bubbles)
	aq.bubbleHead++
	aq.Bubbles[idx] = AquariumBubble{
		Active: true,
		X:      f.X + f.facing*20*f.Scale,
		Y:      f.Y - 4,
		BornAt: now,
		phase:  aq.rng.Range64(0, math.Pi*2),
		size:   aq.rng.Range32(0.30, 0.52),
	}
}

func (aq *Aquarium) fishColors(dark bool, p AquariumPalette) [5]aquariumFishColors {
	highlight := s.RGB(255, 255, 255)
	if dark {
		highlight = p.Text
	}
	build := func(body s.Color) aquariumFishColors {
		return aquariumFishColors{
			body:  body,
			belly: body.Mix(highlight, 0.52),
			fin:   body.Mix(p.Canvas, 0.40),
			eye:   p.Text,
		}
	}
	return [5]aquariumFishColors{
		build(p.Tertiary),
		build(p.Primary.Mix(p.Warning, 0.60)),
		build(p.Secondary),
		build(p.Primary),
		build(p.Warning.Mix(p.Text, 0.18)),
	}
}

func mapBoolFloat32(cond bool, whenTrue, whenFalse float32) float32 {
	if cond {
		return whenTrue
	}
	return whenFalse
}

func (aq *Aquarium) Draw(pt *ui.Painter, box ui.Rect, cell float32, dark bool, p AquariumPalette, now time.Time, disableMotion bool) {
	if !aq.Initialized || cell <= 0 {
		return
	}
	colors := aq.fishColors(dark, p)
	highlight := s.RGB(255, 255, 255)
	if dark {
		highlight = p.Text
	}

	for i := range aq.Pellets {
		pel := &aq.Pellets[i]
		if !pel.Active {
			continue
		}
		age := now.Sub(pel.BornAt)
		fade := float32(1)
		if age > 26*time.Second {
			fade = Clamp(1-float32(age-26*time.Second)/float32(6*time.Second), 0, 1)
		}
		cx := box.X + pel.X
		cy := box.Y + pel.Y
		halo := cell * 0.95
		pt.Fill(ui.Rect{X: cx - halo*0.5, Y: cy - halo*0.5, W: halo, H: halo}, p.Warning.Alpha(0.10*fade), 0)
		sz := max(float32(3.0), cell*0.52)
		pt.Fill(ui.Rect{X: cx - sz*0.5, Y: cy - sz*0.5, W: sz, H: sz}, p.Warning.Mix(p.Text, 0.30).Alpha(0.92*fade), 0)
	}

	for i := range aq.Fish {
		f := &aq.Fish[i]
		species := AquariumFishSpeciesTable[f.Species%len(AquariumFishSpeciesTable)]
		fs := f.Scale * f.Growth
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

		drawCell := func(u, v float32, col s.Color) {
			if f.facing < 0 {
				u = -u
			}
			cx := box.X + f.X + u*unit
			cy := box.Y + f.Y + v*unit
			pt.Fill(ui.Rect{X: cx - px*0.5, Y: cy - px*0.5, W: px, H: px}, col, 0)
		}

		fc := colors[species.colorIdx%len(colors)]
		bodyCol := fc.body.Alpha(mapBoolFloat32(dark, 0.92, 0.94))
		topCol := fc.body.Mix(highlight, 0.22).Alpha(mapBoolFloat32(dark, 0.90, 0.93))
		bellyCol := fc.belly.Alpha(mapBoolFloat32(dark, 0.86, 0.90))
		finCol := fc.fin.Alpha(0.86)
		bandCol := bellyCol
		if species.bandStyle == 2 {
			bandCol = finCol
		}

		for k := 0; k < species.tailLen; k++ {
			drawCell(float32(-3-k), float32(wag), finCol)
		}
		forkU := float32(-2 - species.tailLen)
		drawCell(forkU, float32(wag-1), finCol)
		drawCell(forkU, float32(wag+1), finCol)

		rows := species.rows
		vStart := -len(rows) / 2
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

	for i := range aq.Bubbles {
		b := &aq.Bubbles[i]
		if !b.Active {
			continue
		}
		age := now.Sub(b.BornAt)
		if age < 0 || age > 5200*time.Millisecond {
			continue
		}
		life := float32(age) / float32(5200*time.Millisecond)
		alpha := (1 - life) * 0.42
		drift := float32(math.Sin(float64(age.Seconds())*1.9+b.phase)) * cell * 0.7
		sz := max(float32(3), cell*b.size)
		th := max(float32(1), sz*0.22)
		cx := box.X + b.X + drift
		cy := box.Y + b.Y
		col := colors[0].body.Alpha(alpha)
		pt.Fill(ui.Rect{X: cx - sz*0.5, Y: cy - sz*0.5, W: sz, H: th}, col, 0)
		pt.Fill(ui.Rect{X: cx - sz*0.5, Y: cy + sz*0.5 - th, W: sz, H: th}, col, 0)
		pt.Fill(ui.Rect{X: cx - sz*0.5, Y: cy - sz*0.5, W: th, H: sz}, col, 0)
		pt.Fill(ui.Rect{X: cx + sz*0.5 - th, Y: cy - sz*0.5, W: th, H: sz}, col, 0)
	}
}
