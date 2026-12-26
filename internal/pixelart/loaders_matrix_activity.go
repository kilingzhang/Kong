package pixelart

import (
	"math"

	"github.com/egoist/mygo/ui"
)

// RenderMatrixConstellationLoader renders a 7x7 LED matrix with a 6-node
// neural constellation wireframe and staggered light pulses traveling along
// its connections.
func RenderMatrixConstellationLoader(c *ui.Context, size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return renderLEDMatrixLoader(c, size, dark, p, disableMotion, matrixConstellation)
}

// RenderMatrixRadarLoader renders a 7x7 LED matrix with a clockwise radar sweep
// beam lighting up target blips with phosphor afterglow.
func RenderMatrixRadarLoader(c *ui.Context, size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return renderLEDMatrixLoader(c, size, dark, p, disableMotion, matrixRadar)
}

// RenderMatrixTranslateLoader renders a 7x7 LED matrix with a vertical laser
// scanline wiping cleanly between "A" and "文".
func RenderMatrixTranslateLoader(c *ui.Context, size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return renderLEDMatrixLoader(c, size, dark, p, disableMotion, matrixTranslate)
}

// RenderMatrixSortLoader renders a 7x7 LED matrix sorting a 7-column bar chart
// with white-hot active comparison pairs and a final sorted sweep.
func RenderMatrixSortLoader(c *ui.Context, size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return renderLEDMatrixLoader(c, size, dark, p, disableMotion, matrixSort)
}

// RenderMatrixLaunchLoader renders a 7x7 LED matrix with a launchpad base and
// a vertical payload lifting off with an accelerating exhaust plume.
func RenderMatrixLaunchLoader(c *ui.Context, size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return renderLEDMatrixLoader(c, size, dark, p, disableMotion, matrixLaunch)
}

func pointToSegmentDistSq(px, py, ax, ay, bx, by float64) float64 {
	vx, vy := bx-ax, by-ay
	lenSq := vx*vx + vy*vy
	if lenSq <= 1e-9 {
		dx, dy := px-ax, py-ay
		return dx*dx + dy*dy
	}
	t := ((px-ax)*vx + (py-ay)*vy) / lenSq
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	cx, cy := ax+t*vx, ay+t*vy
	dx, dy := px-cx, py-cy
	return dx*dx + dy*dy
}

var constellationHubs = [6][2]int{
	{1, 1}, {5, 1}, {3, 3}, {0, 4}, {3, 6}, {6, 4},
}

// constellationMs is how long the hubs and the pulses take to be where they
// began: the hubs glow fifteen times in it.
const constellationMs = 21000

var constellationEdges = [8]struct {
	a, b int
	// pulses is how many run along the edge in constellationMs, about one a
	// second.
	pulses int
	phase  float64
}{
	{0, 1, 21, 0.00},
	{0, 2, 19, 0.37},
	{1, 2, 22, 0.71},
	{0, 3, 18, 0.19},
	{2, 3, 20, 0.54},
	{2, 4, 18, 0.83},
	{2, 5, 19, 0.28},
	{4, 5, 17, 0.62},
}

var constellationWireGrid = func() (wireGrid [7][7]float32) {
	for _, edge := range constellationEdges {
		ax, ay := float64(constellationHubs[edge.a][0]), float64(constellationHubs[edge.a][1])
		bx, by := float64(constellationHubs[edge.b][0]), float64(constellationHubs[edge.b][1])
		for row := 0; row < 7; row++ {
			for col := 0; col < 7; col++ {
				dSq := pointToSegmentDistSq(float64(col), float64(row), ax, ay, bx, by)
				if dSq > 2.0 {
					continue
				}
				v := float32(0.26 * math.Exp(-dSq/0.28))
				if v > wireGrid[row][col] {
					wireGrid[row][col] = v
				}
			}
		}
	}
	return wireGrid
}()

var matrixConstellation = matrixLoader{periodMs: constellationMs, stillMs: 420, at: matrixConstellationLevels}

func matrixConstellationLevels(nowMs int64) (levels [7][7]float32, bloomX, bloomY, bloomStrength float32) {
	levels = constellationWireGrid

	var hubBoost [6]float32
	for idx, hub := range constellationHubs {
		rest := float32(0.48 + 0.14*math.Sin(2.0*math.Pi*float64(nowMs)/1400.0+float64(idx)*1.1))
		hubBoost[idx] = rest
		if rest > levels[hub[1]][hub[0]] {
			levels[hub[1]][hub[0]] = rest
		}
	}

	for _, edge := range constellationEdges {
		ax, ay := float64(constellationHubs[edge.a][0]), float64(constellationHubs[edge.a][1])
		bx, by := float64(constellationHubs[edge.b][0]), float64(constellationHubs[edge.b][1])
		uPos := positiveModFloat(float64(nowMs)/constellationMs*float64(edge.pulses)+edge.phase, 1.0)
		hx := ax + uPos*(bx-ax)
		hy := ay + uPos*(by-ay)
		uTail := math.Max(0.0, uPos-0.20)
		tx := ax + uTail*(bx-ax)
		ty := ay + uTail*(by-ay)

		for row := 0; row < 7; row++ {
			for col := 0; col < 7; col++ {
				dx, dy := float64(col)-hx, float64(row)-hy
				dSqHead := dx*dx + dy*dy
				if dSqHead <= 2.4 {
					head := float32(0.98 * math.Exp(-dSqHead/0.48))
					if head > levels[row][col] {
						levels[row][col] = head
					}
				}
				dSqTail := pointToSegmentDistSq(float64(col), float64(row), tx, ty, hx, hy)
				if dSqTail <= 2.4 {
					tail := float32(0.52 * math.Exp(-dSqTail/0.55))
					if tail > levels[row][col] {
						levels[row][col] = tail
					}
				}
			}
		}

		if uPos < 0.15 {
			amp := 1.0 - smoothstep01(0.0, 0.15, float32(uPos))
			hubBoost[edge.a] = max(hubBoost[edge.a], 0.48+0.50*amp)
		} else if uPos > 0.85 {
			amp := smoothstep01(0.85, 1.0, float32(uPos))
			hubBoost[edge.b] = max(hubBoost[edge.b], 0.48+0.50*amp)
		}
	}

	for idx, hub := range constellationHubs {
		levels[hub[1]][hub[0]] = clamp01(max(levels[hub[1]][hub[0]], hubBoost[idx]))
	}

	bx, by, bs := matrixCentroidBloom(levels, 0.72)
	return levels, bx, by, bs
}

var radarTargetBlips = [3][2]int{
	{5, 2}, {2, 5}, {1, 1},
}

var matrixRadar = matrixLoader{periodMs: 1750, stillMs: 520, at: matrixRadarLevels}

func matrixRadarLevels(nowMs int64) (levels [7][7]float32, bloomX, bloomY, bloomStrength float32) {
	const periodMs = 1750.0
	sweepAng := positiveModFloat(float64(nowMs), periodMs)/periodMs*2.0*math.Pi - math.Pi/2.0
	rx, ry := math.Cos(sweepAng), math.Sin(sweepAng)

	for row := 0; row < 7; row++ {
		for col := 0; col < 7; col++ {
			if col == 3 && row == 3 {
				levels[row][col] = clamp01(float32(0.82 + 0.12*math.Sin(4.0*sweepAng)))
				continue
			}
			dx, dy := float64(col-3), float64(row-3)
			r := math.Hypot(dx, dy)
			lag := positiveModFloat(sweepAng-math.Atan2(dy, dx), 2.0*math.Pi)
			var wedge float64
			if lag > 2.0*math.Pi-0.22 {
				ahead := 2.0*math.Pi - lag
				wedge = math.Exp(-(ahead * ahead) / (0.12 * 0.12))
			} else {
				wedge = math.Exp(-lag / 0.58)
			}
			var ray float64
			if dx*rx+dy*ry > 0 {
				perp := math.Abs(dx*ry - dy*rx)
				ray = 0.94 * math.Exp(-(perp*perp)/0.28)
			}
			env := 1.0 - 0.16*float64(clamp01(float32((r-2.6)/1.7)))
			levels[row][col] = clamp01(float32(math.Max(0.68*wedge, ray) * env))
		}
	}

	for _, blip := range radarTargetBlips {
		bx, by := blip[0], blip[1]
		blipAng := math.Atan2(float64(by-3), float64(bx-3))
		blag := positiveModFloat(sweepAng-blipAng, 2.0*math.Pi)
		if blag < 2.9 {
			ping := (0.25 + 0.75*smoothstep01(0.0, 0.06, float32(blag))) * float32(math.Exp(-blag/1.15))
			levels[by][bx] = max(levels[by][bx], clamp01(0.98*ping))
		}
	}

	bx, by, bs := matrixCentroidBloom(levels, 0.74)
	return levels, bx, by, bs
}

var translateGlyphA = [7]string{
	"...#...",
	"..#.#..",
	".#...#.",
	".#...#.",
	".#####.",
	".#...#.",
	"#.....#",
}

var translateGlyphWen = [7]string{
	"...#...",
	"#######",
	".#...#.",
	"..#.#..",
	"...#...",
	"..#.#..",
	".#...#.",
}

func glyphMaskBit(mask [7]string, row, col int) float32 {
	if mask[row][col] == '#' {
		return 1.0
	}
	return 0.0
}

var matrixTranslate = matrixLoader{periodMs: 3000, stillMs: 735, at: matrixTranslateLevels}

func matrixTranslateLevels(nowMs int64) (levels [7][7]float32, bloomX, bloomY, bloomStrength float32) {
	const halfPeriodMs = 1500.0
	const fullPeriodMs = 3000.0
	t := positiveModFloat(float64(nowMs), fullPeriodMs)
	src, dst := translateGlyphA, translateGlyphWen
	if t >= halfPeriodMs {
		t -= halfPeriodMs
		src, dst = translateGlyphWen, translateGlyphA
	}
	u := t / halfPeriodMs

	if u < 0.07 || u >= 0.93 {
		mask := src
		if u >= 0.93 {
			mask = dst
		}
		for row := 0; row < 7; row++ {
			for col := 0; col < 7; col++ {
				levels[row][col] = 0.66 * glyphMaskBit(mask, row, col)
			}
		}
		bx, by, bs := matrixCentroidBloom(levels, 0.66)
		return levels, bx, by, bs
	}

	s := (u - 0.07) / 0.86
	se := 0.25*s + 0.75*float64(smoothstep01(0, 1, float32(s)))
	scanX := -0.45 + se*6.9
	scanEnv := smoothstep01(-0.55, 0.05, float32(scanX)) * (1.0 - smoothstep01(5.95, 6.55, float32(scanX)))

	for row := 0; row < 7; row++ {
		for col := 0; col < 7; col++ {
			srcBit := glyphMaskBit(src, row, col)
			dstBit := glyphMaskBit(dst, row, col)
			mixDst := smoothstep01(float32(col)-0.45, float32(col)+0.45, float32(scanX))
			glyph := (1.0-mixDst)*srcBit + mixDst*dstBit
			glyphLevel := 0.66 * glyph
			distBehind := float32(scanX) - float32(col)
			if dstBit > 0 && distBehind > 0 && distBehind < 1.3 {
				shimmer := 1.0 - distBehind/1.3
				glyphLevel = max(glyphLevel, 0.66+0.20*shimmer)
			}
			dx := float64(col) - scanX
			beam := 0.98 * scanEnv * float32(math.Exp(-(dx*dx)/0.22))
			levels[row][col] = clamp01(max(glyphLevel, beam))
		}
	}

	bx, by, bs := matrixCentroidBloom(levels, 0.74)
	return levels, bx, by, bs
}

var sortSwapIndices = [11]int{0, 2, 3, 4, 5, 1, 3, 4, 0, 2, 3}
var sortStates [12][7]int

func init() {
	sortStates[0] = [7]int{5, 2, 7, 1, 6, 3, 4}
	for i, idx := range sortSwapIndices {
		next := sortStates[i]
		next[idx], next[idx+1] = next[idx+1], next[idx]
		sortStates[i+1] = next
	}
}

var matrixSort = matrixLoader{periodMs: 2800, stillMs: 460, at: matrixSortLevels}

func matrixSortLevels(nowMs int64) (levels [7][7]float32, bloomX, bloomY, bloomStrength float32) {
	const periodMs = 2800.0
	const swapCount = len(sortSwapIndices)
	const swapStepMs = 180.0
	const swapTotalMs = float64(swapCount) * swapStepMs // 1980ms
	const sweepEndMs = 2500.0

	pMs := positiveModFloat(float64(nowMs), periodMs)
	var heights, colBright [7]float32

	switch {
	case pMs < swapTotalMs:
		step := min(int(pMs/swapStepMs), swapCount-1)
		frac := float32((pMs - float64(step)*swapStepMs) / swapStepMs)
		idx := sortSwapIndices[step]
		cur, nxt := sortStates[step], sortStates[step+1]
		for col := 0; col < 7; col++ {
			heights[col] = float32(cur[col])
			colBright[col] = 0.56
		}
		switch {
		case frac < 0.25:
			colBright[idx], colBright[idx+1] = 0.98, 0.98
		case frac < 0.80:
			u := smoothstep01(0.25, 0.80, frac)
			heights[idx] = float32(cur[idx])*(1.0-u) + float32(nxt[idx])*u
			heights[idx+1] = float32(cur[idx+1])*(1.0-u) + float32(nxt[idx+1])*u
			colBright[idx], colBright[idx+1] = 0.98, 0.98
		default:
			u := (frac - 0.80) / 0.20
			heights[idx] = float32(nxt[idx])
			heights[idx+1] = float32(nxt[idx+1])
			b := 0.98 - 0.16*u
			colBright[idx], colBright[idx+1] = b, b
		}
	case pMs < sweepEndMs:
		sw := float32((pMs - swapTotalMs) / (sweepEndMs - swapTotalMs))
		sweepX := -0.5 + sw*7.5
		for col := 0; col < 7; col++ {
			heights[col] = float32(col + 1)
			d := float64(float32(col) - sweepX)
			colBright[col] = 0.56 + 0.40*float32(math.Exp(-(d*d)/0.65))
		}
	default:
		u := smoothstep01(0, 1, float32((pMs-sweepEndMs)/(periodMs-sweepEndMs)))
		for col := 0; col < 7; col++ {
			heights[col] = float32(col+1)*(1.0-u) + float32(sortStates[0][col])*u
			colBright[col] = 0.52
		}
	}

	for col := 0; col < 7; col++ {
		h := heights[col]
		b := colBright[col]
		for row := 0; row < 7; row++ {
			barRow := float32(7 - row)
			cov := clamp01(h - (barRow - 1.0))
			levels[row][col] = clamp01(cov * b)
		}
	}

	bx, by, bs := matrixCentroidBloom(levels, 0.72)
	return levels, bx, by, bs
}

var matrixLaunch = matrixLoader{periodMs: 1700, stillMs: 760, at: matrixLaunchLevels}

func matrixLaunchLevels(nowMs int64) (levels [7][7]float32, bloomX, bloomY, bloomStrength float32) {
	const periodMs = 1700.0
	p := positiveModFloat(float64(nowMs), periodMs) / periodMs

	for col := 1; col <= 5; col++ {
		dc := math.Abs(float64(col - 3))
		base := float32(0.46 - 0.03*dc)
		var blast float32
		if p < 0.58 {
			peakP := 0.20 + dc*0.08
			dp := (p - peakP) / 0.14
			blast = float32((0.40 - 0.08*dc) * math.Exp(-(dp * dp)))
		}
		levels[6][col] = clamp01(base + blast)
	}

	switch {
	case p < 0.22:
		u := float32(p / 0.22)
		levels[5][3] = 0.98 * smoothstep01(0.20, 1.0, u)
		levels[4][3] = 0.48 * smoothstep01(0.50, 1.0, u)
	case p < 0.88:
		u := (p - 0.22) / 0.66
		accel := 0.25*u + 0.75*u*u
		headY := 4.4 - accel*7.4
		plumeFade := 1.0 - smoothstep01(0.65, 1.0, float32(u))
		for row := 0; row < 6; row++ {
			dy := float64(row) - headY
			var nose, plume float32
			if dy >= -0.55 && dy <= 1.25 {
				nose = 0.98 * smoothstep01(-0.55, -0.05, float32(dy))
			}
			if dy > 0.8 {
				plume = 0.70 * plumeFade * float32(math.Exp(-((dy-0.9)*(dy-0.9))/5.2))
			}
			levels[row][3] = clamp01(max(nose, plume))
		}
		if u < 0.30 {
			side := float32(0.26 * (1.0 - u/0.30))
			levels[5][2] = max(levels[5][2], side)
			levels[5][4] = max(levels[5][4], side)
		}
	}

	bx, by, bs := matrixCentroidBloom(levels, 0.74)
	return levels, bx, by, bs
}
