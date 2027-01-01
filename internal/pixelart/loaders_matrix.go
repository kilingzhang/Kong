package pixelart

import (
	"math"
	"runtime"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

func matrixLoaderInterval() time.Duration {
	if onPhone {
		return 50 * time.Millisecond
	}
	return 33 * time.Millisecond
}

const onPhone = runtime.GOOS == "ios" || runtime.GOOS == "android"

// loopAt returns where in its period a sprite is that moves on every step, and
// asks for its next one, which a Mac plays by itself where it can: what the
// sprite draws follows from that alone.
func loopAt(pt *ui.Painter, period, step time.Duration) time.Duration {
	return pt.AnimationLoop(period, float32(time.Second)/float32(step))
}

// moving tells the drawing of el whether it moves, as may says and the window
// shows. el is painted again once that changes: until then a Mac may play what
// it draws by itself, asking for nothing.
func moving(el ui.Element, may func() bool) func() bool {
	hidden, may := ui.Current().WindowHidden(), live.Of(may)
	moves := ui.NewMemo(func() bool { return !hidden.Get() && may() })
	ui.Watch(moves.Get, func(_, _ bool) { el.Repaint() })
	return moves.Peek
}

// matrixLoader is what a 7x7 LED matrix loader shows at each moment.
type matrixLoader struct {
	// periodMs is how long it takes to be where it began.
	periodMs int64
	// stillMs is the moment it stands at where nothing may move.
	stillMs int64
	at      func(ms int64) (levels [7][7]float32, bloomX, bloomY, bloomStrength float32)
}

func renderLEDMatrixLoader(size float32, dark bool, p Palette, disableMotion bool, loader matrixLoader) ui.Element {
	c := ui.Current()
	el := ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true)).IgnoreInput(true).AccessHidden(true)
	animate := moving(el, func() bool { return !disableMotion && !c.Instant() })
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		ms := loader.stillMs
		if animate() {
			ms = loopAt(pt, time.Duration(loader.periodMs)*time.Millisecond, matrixLoaderInterval()).Milliseconds()
		}
		levels, bx, by, bloomStrength := loader.at(ms)
		if disableMotion {
			bloomStrength *= 0.65
		}
		drawLEDMatrix7x7(pt, ledMatrixDrawSpec{r: r, levels: levels, dark: dark, p: p, bloomX: bx, bloomY: by, bloomStrength: bloomStrength})
	})
	return el
}

func matrixCentroidBloom(levels [7][7]float32, baseStrength float32) (bx, by, strength float32) {
	var sumW, sumX, sumY float32
	for row := 0; row < 7; row++ {
		for col := 0; col < 7; col++ {
			v := levels[row][col]
			if v > 0.22 {
				w := v * v
				sumW += w
				sumX += w * (float32(col) + 0.5) / 7.0
				sumY += w * (float32(row) + 0.5) / 7.0
			}
		}
	}
	if sumW > 0.01 {
		return sumX / sumW, sumY / sumW, clamp01(baseStrength)
	}
	return 0.5, 0.5, clamp01(baseStrength * 0.65)
}

func positiveModFloat(x, m float64) float64 {
	r := math.Mod(x, m)
	if r < 0 {
		r += m
	}
	return r
}

func wrapAngleDiff(a, b float64) float64 {
	d := math.Mod(a-b+math.Pi, 2*math.Pi)
	if d < 0 {
		d += 2 * math.Pi
	}
	return d - math.Pi
}

// RenderMatrixEmbersLoader renders a 7x7 LED matrix with drifting organic ember
// clouds punctuated by crisp neural ignition sparks.
func RenderMatrixEmbersLoader(size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return renderLEDMatrixLoader(size, dark, p, disableMotion, matrixEmbers)
}

// RenderMatrixDiamondLoader renders a 7x7 LED matrix emitting a crisp Manhattan
// diamond pulse from the center with a calm resting pause between pulses.
func RenderMatrixDiamondLoader(size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return renderLEDMatrixLoader(size, dark, p, disableMotion, matrixDiamond)
}

// RenderMatrixBreathLoader renders a 7x7 LED matrix with a smooth Euclidean ring
// expanding to the perimeter and contracting back into the center core.
func RenderMatrixBreathLoader(size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return renderLEDMatrixLoader(size, dark, p, disableMotion, matrixBreath)
}

// RenderMatrixArcsLoader renders a 7x7 LED matrix with twin symmetric circular arcs
// sweeping between top and bottom arches around a pulsing center pivot.
func RenderMatrixArcsLoader(size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return renderLEDMatrixLoader(size, dark, p, disableMotion, matrixArcs)
}

// RenderMatrixPerimeterLoader renders a 7x7 LED matrix with a clockwise comet
// racing around the outer border and a synchronized center core heartbeat.
func RenderMatrixPerimeterLoader(size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return renderLEDMatrixLoader(size, dark, p, disableMotion, matrixPerimeter)
}

// RenderMatrixArrowLoader renders a 7x7 LED matrix with a horizontal impulse
// entering from the left and blooming into a glowing rightward arrow.
func RenderMatrixArrowLoader(size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return renderLEDMatrixLoader(size, dark, p, disableMotion, matrixArrow)
}

// RenderMatrixFigure8Loader renders a 7x7 LED matrix with a comet weaving a smooth
// vertical Figure-8 Lissajous ribbon through the center.
func RenderMatrixFigure8Loader(size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return renderLEDMatrixLoader(size, dark, p, disableMotion, matrixFigure8)
}

// RenderMatrixGliderLoader renders a 7x7 LED matrix stepping Conway's Game of Life
// 5-cell glider diagonally across a toroidal grid with phosphor afterglow.
func RenderMatrixGliderLoader(size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return renderLEDMatrixLoader(size, dark, p, disableMotion, matrixGlider)
}

var emberSparkSites = [12][2]int{
	{2, 2}, {4, 1}, {5, 4}, {1, 4},
	{3, 3}, {5, 2}, {2, 5}, {4, 5},
	{1, 2}, {3, 1}, {4, 3}, {2, 4},
}

const (
	emberSparkMs = 310
	embersMs     = 48 * emberSparkMs // each of the twelve sites sparks four times
)

var matrixEmbers = matrixLoader{periodMs: embersMs, stillMs: 1420, at: matrixEmbersLevels}

func matrixEmbersLevels(nowMs int64) (levels [7][7]float32, bloomX, bloomY, bloomStrength float32) {
	// The embers drift around the middle a whole number of times in the period.
	t := 2 * math.Pi * float64(nowMs) / embersMs
	blobs := [3]struct {
		x, y, amp, invVar float64
	}{
		{3.0 + 1.95*math.Sin(t*4+0.2), 3.0 + 1.85*math.Cos(t*3+0.8), 0.58, 1.0 / 1.75},
		{3.0 + 2.05*math.Cos(t*2+2.1), 3.0 + 1.95*math.Sin(t*4+1.3), 0.52, 1.0 / 1.55},
		{3.0 + 1.65*math.Sin(t*5+4.0), 3.0 + 1.75*math.Sin(t*3+0.5), 0.48, 1.0 / 1.40},
	}

	for row := 0; row < 7; row++ {
		for col := 0; col < 7; col++ {
			var acc float64
			for _, b := range blobs {
				dx := float64(col) - b.x
				dy := float64(row) - b.y
				acc += b.amp * math.Exp(-(dx*dx+dy*dy)*b.invVar)
			}
			// Keep background embers softer so neural ignition sparks pop white-hot above them.
			levels[row][col] = clamp01(float32(acc * 0.64))
		}
	}

	stepF := float64(nowMs) / emberSparkMs
	stepIdx := int(math.Floor(stepF))
	stepFrac := float32(stepF - math.Floor(stepF))

	// Layer the current spark and the fading previous two sparks.
	for back := 0; back < 3; back++ {
		age := (stepFrac + float32(back)) / 2.6
		if age >= 1.0 {
			continue
		}
		env := smoothstep01(0.0, 0.08, age) * (1.0 - smoothstep01(0.14, 1.0, age))
		if env <= 0.01 {
			continue
		}
		site := emberSparkSites[wrapIndex(stepIdx-back, len(emberSparkSites))]
		sx, sy := site[0], site[1]
		if v := clamp01(0.98 * env); v > levels[sy][sx] {
			levels[sy][sx] = v
		}
		neigh := [4][2]int{{sx - 1, sy}, {sx + 1, sy}, {sx, sy - 1}, {sx, sy + 1}}
		for _, nb := range neigh {
			if nb[0] < 0 || nb[0] >= 7 || nb[1] < 0 || nb[1] >= 7 {
				continue
			}
			if v := clamp01(0.46 * env); v > levels[nb[1]][nb[0]] {
				levels[nb[1]][nb[0]] = v
			}
		}
	}

	bx, by, bs := matrixCentroidBloom(levels, 0.72)
	return levels, bx, by, bs
}

var matrixDiamond = matrixLoader{periodMs: 1800, stillMs: 620, at: matrixDiamondLevels}

func matrixDiamondLevels(nowMs int64) (levels [7][7]float32, bloomX, bloomY, bloomStrength float32) {
	const periodMs = 1800.0
	p := positiveModFloat(float64(nowMs), periodMs) / periodMs
	const activeSpan = 0.84
	if p >= activeSpan {
		return levels, 0.5, 0.5, 0.16
	}
	u := p / activeSpan
	waveR := u * 4.8
	outerFade := 1.0 - smoothstep01(0.66, 1.0, float32(u))
	ignition := smoothstep01(0.0, 0.04, float32(u)) * (1.0 - smoothstep01(0.08, 0.24, float32(u)))

	var maxV float32
	for row := 0; row < 7; row++ {
		for col := 0; col < 7; col++ {
			adx := math.Abs(float64(col - 3))
			ady := math.Abs(float64(row - 3))
			l1 := adx + ady
			l2 := math.Hypot(adx, ady)
			// Emphasize crisp Manhattan diamond geometry on inner rings, softening
			// slightly toward a circular outer halo as the pulse nears the border.
			blend := math.Min(1.0, u*0.45)
			dist := (1.0-blend)*l1 + blend*l2
			delta := dist - waveR
			sigma := 0.58
			if delta > 0 {
				sigma = 0.38
			}
			v := float32(math.Exp(-(delta*delta)/(sigma*sigma))) * outerFade
			if col == 3 && row == 3 {
				if ign := 0.98 * ignition; ign > v {
					v = ign
				}
			}
			v = clamp01(v)
			levels[row][col] = v
			if v > maxV {
				maxV = v
			}
		}
	}
	return levels, 0.5, 0.5, clamp01(0.28 + 0.62*maxV)
}

var matrixBreath = matrixLoader{periodMs: 2200, stillMs: 1100, at: matrixBreathLevels}

func matrixBreathLevels(nowMs int64) (levels [7][7]float32, bloomX, bloomY, bloomStrength float32) {
	const periodMs = 2200.0
	theta := 2.0 * math.Pi * positiveModFloat(float64(nowMs), periodMs) / periodMs
	breath := 0.5 - 0.5*math.Cos(theta) // 0 (core) -> 1 (full ring) -> 0 (core)
	ringR := 0.35 + 2.45*breath
	sigma := 0.72 - 0.14*breath
	coreBoost := float32(math.Max(0, 1.0-breath/0.26))

	for row := 0; row < 7; row++ {
		for col := 0; col < 7; col++ {
			d := math.Hypot(float64(col-3), float64(row-3))
			delta := d - ringR
			v := float32(math.Exp(-(delta * delta) / (sigma * sigma)))
			if col == 3 && row == 3 && coreBoost > 0 {
				v = max(v, 0.96*coreBoost)
			}
			levels[row][col] = clamp01(v)
		}
	}
	return levels, 0.5, 0.5, clamp01(0.45 + 0.45*float32(breath))
}

var matrixArcs = matrixLoader{periodMs: 1500, stillMs: 750, at: matrixArcsLevels}

func matrixArcsLevels(nowMs int64) (levels [7][7]float32, bloomX, bloomY, bloomStrength float32) {
	const periodMs = 1500.0
	theta := 2.0 * math.Pi * positiveModFloat(float64(nowMs), periodMs) / periodMs
	sweep := 0.5 * (1.0 - math.Cos(theta)) // 0 (top arch) -> 0.5 (sides) -> 1 (bottom arch)
	angA := -math.Pi/2.0 + math.Pi*sweep
	angB := -math.Pi/2.0 - math.Pi*sweep

	sideFactor := math.Sin(math.Pi * sweep)
	pivotLevel := float32(0.16 + 0.80*sideFactor*sideFactor)

	for row := 0; row < 7; row++ {
		for col := 0; col < 7; col++ {
			dx := float64(col - 3)
			dy := float64(row - 3)
			if col == 3 && row == 3 {
				levels[row][col] = clamp01(pivotLevel)
				continue
			}
			d := math.Hypot(dx, dy)
			radial := math.Exp(-((d - 2.32) * (d - 2.32)) / 0.46)
			if radial < 0.02 {
				continue
			}
			ang := math.Atan2(dy, dx)
			dA := wrapAngleDiff(ang, angA)
			dB := wrapAngleDiff(ang, angB)
			gA := math.Exp(-(dA * dA) / (0.58 * 0.58))
			gB := math.Exp(-(dB * dB) / (0.58 * 0.58))
			angGlow := math.Max(gA, gB) + 0.42*math.Min(gA, gB)
			levels[row][col] = clamp01(float32(radial * angGlow))
		}
	}

	bx, by, bs := matrixCentroidBloom(levels, 0.72)
	return levels, bx, by, bs
}

var perimeterLoop7x7 = [24][2]int{
	{0, 0}, {1, 0}, {2, 0}, {3, 0}, {4, 0}, {5, 0}, {6, 0},
	{6, 1}, {6, 2}, {6, 3}, {6, 4}, {6, 5}, {6, 6},
	{5, 6}, {4, 6}, {3, 6}, {2, 6}, {1, 6}, {0, 6},
	{0, 5}, {0, 4}, {0, 3}, {0, 2}, {0, 1},
}

var matrixPerimeter = matrixLoader{periodMs: 1600, stillMs: 400, at: matrixPerimeterLevels}

func matrixPerimeterLevels(nowMs int64) (levels [7][7]float32, bloomX, bloomY, bloomStrength float32) {
	const periodMs = 1600.0
	p := positiveModFloat(float64(nowMs), periodMs) / periodMs
	pos := p * float64(len(perimeterLoop7x7))
	headIdx := int(math.Floor(pos))
	frac := float32(pos - math.Floor(pos))

	samples := [10]struct {
		offset int
		val    float32
	}{
		{1, smoothstep01(0.0, 0.42, frac)},
		{0, 1.0 - 0.08*frac},
		{-1, 0.88 - 0.14*frac},
		{-2, 0.74 - 0.15*frac},
		{-3, 0.59 - 0.14*frac},
		{-4, 0.45 - 0.12*frac},
		{-5, 0.33 - 0.10*frac},
		{-6, 0.23 - 0.08*frac},
		{-7, 0.15 - 0.07*frac},
		{-8, 0.08 * (1.0 - frac)},
	}
	for _, s := range samples {
		if s.val <= 0.005 {
			continue
		}
		pt := perimeterLoop7x7[wrapIndex(headIdx+s.offset, len(perimeterLoop7x7))]
		if s.val > levels[pt[1]][pt[0]] {
			levels[pt[1]][pt[0]] = clamp01(s.val)
		}
	}

	// Synchronized inner core & 3x3 ring heartbeat on each lap reset.
	heart := smoothstep01(0.0, 0.05, float32(p)) * (1.0 - smoothstep01(0.08, 0.30, float32(p)))
	if heart > 0.01 {
		levels[3][3] = max(levels[3][3], clamp01(0.76*heart))
		for row := 2; row <= 4; row++ {
			for col := 2; col <= 4; col++ {
				if row == 3 && col == 3 {
					continue
				}
				levels[row][col] = max(levels[row][col], clamp01(0.36*heart))
			}
		}
	}

	bx, by, bs := matrixCentroidBloom(levels, 0.68)
	return levels, bx, by, bs
}

var matrixArrow = matrixLoader{periodMs: 1500, stillMs: 960, at: matrixArrowLevels}

func matrixArrowLevels(nowMs int64) (levels [7][7]float32, bloomX, bloomY, bloomStrength float32) {
	const periodMs = 1500.0
	p := positiveModFloat(float64(nowMs), periodMs) / periodMs
	// Wavefront enters at x = -0.6 and sweeps cleanly past x = 6.0 with phosphor decay.
	wf := -0.6 + p*10.4

	for row := 0; row < 7; row++ {
		dy := row - 3
		if dy < 0 {
			dy = -dy
		}
		for col := 0; col < 7; col++ {
			inShape := false
			if col <= 3 {
				inShape = dy == 0
			} else {
				// Rightward arrowhead: col 4 -> dy<=2, col 5 -> dy<=1, col 6 -> dy==0.
				inShape = dy <= 6-col
			}
			if !inShape {
				continue
			}
			// Slight vertical lag on arrowhead wings so column 4 blooms outward from center.
			arrival := float64(col) + float64(dy)*0.18
			delta := wf - arrival
			var v float64
			if delta < 0 {
				v = math.Exp(-(delta * delta) / 0.22)
			} else {
				v = math.Exp(-(delta * delta) / 5.4)
			}
			if v > 0.01 {
				levels[row][col] = clamp01(float32(v))
			}
		}
	}

	bx, by, bs := matrixCentroidBloom(levels, 0.75)
	return levels, bx, by, bs
}

var matrixFigure8 = matrixLoader{periodMs: 2000, stillMs: 340, at: matrixFigure8Levels}

func matrixFigure8Levels(nowMs int64) (levels [7][7]float32, bloomX, bloomY, bloomStrength float32) {
	const periodMs = 2000.0
	phase := positiveModFloat(float64(nowMs), periodMs) / periodMs

	const trailSteps = 22
	const trailSpan = 0.34
	for i := 0; i < trailSteps; i++ {
		f := float64(i) / float64(trailSteps-1) // 0 = head, 1 = tail
		u := phase - f*trailSpan
		ang := 2.0 * math.Pi * u
		px := 3.0 + 2.75*math.Sin(2.0*ang)
		py := 3.0 - 2.75*math.Cos(ang)
		amp := math.Pow(1.0-f, 1.55)
		invVar := 1.0 / (0.46 + 0.14*f)
		for row := 0; row < 7; row++ {
			dy := float64(row) - py
			if dy > 2.2 || dy < -2.2 {
				continue
			}
			for col := 0; col < 7; col++ {
				dx := float64(col) - px
				if dx > 2.2 || dx < -2.2 {
					continue
				}
				v := float32(amp * math.Exp(-(dx*dx+dy*dy)*invVar))
				if v > levels[row][col] {
					levels[row][col] = clamp01(v)
				}
			}
		}
	}

	bx, by, bs := matrixCentroidBloom(levels, 0.72)
	return levels, bx, by, bs
}

// Canonical 4-phase Conway's Game of Life glider advancing (+1, +1) every 4 steps.
var gliderPhases = [4][5][2]int{
	{{1, 0}, {2, 1}, {0, 2}, {1, 2}, {2, 2}},
	{{0, 1}, {2, 1}, {1, 2}, {2, 2}, {1, 3}},
	{{2, 1}, {0, 2}, {2, 2}, {1, 3}, {2, 3}},
	{{1, 1}, {2, 2}, {3, 2}, {1, 3}, {2, 3}},
}

func gliderMaskAtGen(gen int) (mask [7][7]bool) {
	// Normalize modulo 28 generations (full 7x7 toroidal period).
	g := wrapIndex(gen, 28)
	shift := g / 4
	phase := g % 4
	for _, pt := range gliderPhases[phase] {
		col := wrapIndex(pt[0]+shift, 7)
		row := wrapIndex(pt[1]+shift, 7)
		mask[row][col] = true
	}
	return mask
}

var matrixGlider = matrixLoader{periodMs: 28 * 165, stillMs: 990, at: matrixGliderLevels}

func matrixGliderLevels(nowMs int64) (levels [7][7]float32, bloomX, bloomY, bloomStrength float32) {
	const stepMs = 165.0
	pos := float64(nowMs) / stepMs
	gen := int(math.Floor(pos))
	frac := float32(pos - math.Floor(pos))

	cur := gliderMaskAtGen(gen)
	prev := gliderMaskAtGen(gen - 1)
	prev2 := gliderMaskAtGen(gen - 2)

	born := smoothstep01(0.0, 0.30, frac)
	dying1 := 0.64 * (1.0 - smoothstep01(0.0, 0.95, frac))
	dying2 := 0.22 * (1.0 - frac)

	for row := 0; row < 7; row++ {
		for col := 0; col < 7; col++ {
			var v float32
			switch {
			case cur[row][col] && prev[row][col]:
				v = 0.98
			case cur[row][col]:
				v = 0.35 + 0.65*born
			case prev[row][col]:
				v = dying1
			case prev2[row][col]:
				v = dying2
			}
			levels[row][col] = clamp01(v)
		}
	}

	bx, by, bs := matrixCentroidBloom(levels, 0.70)
	return levels, bx, by, bs
}
