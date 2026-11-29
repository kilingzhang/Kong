package pixelart

import (
	"hash/fnv"
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/cosmos"
)

// LoaderKind identifies an animation in Kong's pixel loading library.
type LoaderKind uint8

const (
	// LoaderOrbit is Kong's signature 5x5 cosmic pixel orbit comet.
	LoaderOrbit LoaderKind = iota
	// LoaderMatrixRipple is a 7x7 LED matrix emitting a continuous radial pulse wave.
	LoaderMatrixRipple
	// LoaderMatrixSynapse is a 7x7 LED matrix with orthogonal thought walkers and central synapse bursts.
	LoaderMatrixSynapse
	// LoaderMatrixEmbers is a 7x7 LED matrix with drifting organic ember clouds and firing sparks.
	LoaderMatrixEmbers
	// LoaderMatrixDiamond is a 7x7 LED matrix emitting a Manhattan diamond pulse from center with a calm rest beat.
	LoaderMatrixDiamond
	// LoaderMatrixBreath is a 7x7 LED matrix with a smooth Euclidean ring breathing in and out.
	LoaderMatrixBreath
	// LoaderMatrixArcs is a 7x7 LED matrix with twin symmetric arcs gliding between top/bottom arches around a center pivot.
	LoaderMatrixArcs
	// LoaderMatrixPerimeter is a 7x7 LED matrix with a clockwise border comet and synchronized center heartbeat.
	LoaderMatrixPerimeter
	// LoaderMatrixArrow is a 7x7 LED matrix with a left-to-right impulse sweeping into a glowing rightward arrow.
	LoaderMatrixArrow
	// LoaderMatrixFigure8 is a 7x7 LED matrix with a comet weaving a vertical Figure-8 Lissajous ribbon.
	LoaderMatrixFigure8
	// LoaderMatrixGlider is a 7x7 LED matrix running Conway's Game of Life glider on a toroidal grid.
	LoaderMatrixGlider
	// LoaderMatrixConstellation is a 7x7 LED matrix with a 6-node neural constellation and traveling pulses.
	LoaderMatrixConstellation
	// LoaderMatrixRadar is a 7x7 LED matrix with a clockwise radar sweep beam lighting target blips.
	LoaderMatrixRadar
	// LoaderMatrixTranslate is a 7x7 LED matrix with a vertical scanline wiping between "A" and "文".
	LoaderMatrixTranslate
	// LoaderMatrixSort is a 7x7 LED matrix sorting a 7-column bar chart with active comparison pairs.
	LoaderMatrixSort
	// LoaderMatrixLaunch is a 7x7 LED matrix with a launchpad base and vertical rocket liftoff.
	LoaderMatrixLaunch

	loaderKindCount
)

const (
	matrixRipplePeriod  = 1333 * time.Millisecond
	matrixSynapsePeriod = 640 * time.Millisecond
)

var sessionLoaderLibrary = []LoaderKind{
	LoaderOrbit,
	LoaderMatrixRipple,
	LoaderMatrixSynapse,
	LoaderMatrixEmbers,
	LoaderMatrixDiamond,
	LoaderMatrixBreath,
	LoaderMatrixArcs,
	LoaderMatrixPerimeter,
	LoaderMatrixArrow,
	LoaderMatrixFigure8,
	LoaderMatrixGlider,
	LoaderMatrixConstellation,
	LoaderMatrixRadar,
	LoaderMatrixTranslate,
	LoaderMatrixSort,
	LoaderMatrixLaunch,
}

// SessionLoaders returns all loading animations available to the session event stream.
func SessionLoaders() []LoaderKind {
	out := make([]LoaderKind, len(sessionLoaderLibrary))
	copy(out, sessionLoaderLibrary)
	return out
}

// String returns a stable lowercase identifier for the loader kind.
func (k LoaderKind) String() string {
	switch k {
	case LoaderOrbit:
		return "orbit"
	case LoaderMatrixRipple:
		return "matrix-ripple"
	case LoaderMatrixSynapse:
		return "matrix-synapse"
	case LoaderMatrixEmbers:
		return "matrix-embers"
	case LoaderMatrixDiamond:
		return "matrix-diamond"
	case LoaderMatrixBreath:
		return "matrix-breath"
	case LoaderMatrixArcs:
		return "matrix-arcs"
	case LoaderMatrixPerimeter:
		return "matrix-perimeter"
	case LoaderMatrixArrow:
		return "matrix-arrow"
	case LoaderMatrixFigure8:
		return "matrix-figure8"
	case LoaderMatrixGlider:
		return "matrix-glider"
	case LoaderMatrixConstellation:
		return "matrix-constellation"
	case LoaderMatrixRadar:
		return "matrix-radar"
	case LoaderMatrixTranslate:
		return "matrix-translate"
	case LoaderMatrixSort:
		return "matrix-sort"
	case LoaderMatrixLaunch:
		return "matrix-launch"
	default:
		return "orbit"
	}
}

// SessionLoaderForID deterministically selects a loader from the session
// loading library for sessionID: fixed for a given session, keeping
// sessionLoaderLibrary[0] (LoaderOrbit) at a fixed 1/3 probability regardless of
// library size while distributing the remaining 2/3 uniformly across the rest.
func SessionLoaderForID(sessionID string) LoaderKind {
	if sessionID == "" || len(sessionLoaderLibrary) == 0 {
		return LoaderOrbit
	}
	return selectSessionLoader(sessionHash64(sessionID), sessionLoaderLibrary)
}

func sessionHash64(sessionID string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(sessionID))
	// SplitMix64 avalanche finalizer so sequential or prefix-sharing session IDs
	// distribute uniformly instead of clumping.
	x := h.Sum64()
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	x ^= x >> 31
	return x
}

func selectSessionLoader(x uint64, library []LoaderKind) LoaderKind {
	if len(library) == 0 {
		return LoaderOrbit
	}
	if len(library) == 1 || x%3 == 0 {
		return library[0]
	}
	// Divide out the mod-3 residue before indexing the remaining loaders so
	// multiples of 3 in len(library)-1 never introduce zero-weight buckets.
	rest := library[1:]
	return rest[int((x/3)%uint64(len(rest)))]
}

// RenderLoader renders the specified animation from Kong's loading library.
func RenderLoader(c *ui.Context, kind LoaderKind, size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	switch kind {
	case LoaderMatrixRipple:
		return RenderMatrixRippleLoader(c, size, dark, p, disableMotion)
	case LoaderMatrixSynapse:
		return RenderMatrixSynapseLoader(c, size, dark, p, disableMotion)
	case LoaderMatrixEmbers:
		return RenderMatrixEmbersLoader(c, size, dark, p, disableMotion)
	case LoaderMatrixDiamond:
		return RenderMatrixDiamondLoader(c, size, dark, p, disableMotion)
	case LoaderMatrixBreath:
		return RenderMatrixBreathLoader(c, size, dark, p, disableMotion)
	case LoaderMatrixArcs:
		return RenderMatrixArcsLoader(c, size, dark, p, disableMotion)
	case LoaderMatrixPerimeter:
		return RenderMatrixPerimeterLoader(c, size, dark, p, disableMotion)
	case LoaderMatrixArrow:
		return RenderMatrixArrowLoader(c, size, dark, p, disableMotion)
	case LoaderMatrixFigure8:
		return RenderMatrixFigure8Loader(c, size, dark, p, disableMotion)
	case LoaderMatrixGlider:
		return RenderMatrixGliderLoader(c, size, dark, p, disableMotion)
	case LoaderMatrixConstellation:
		return RenderMatrixConstellationLoader(c, size, dark, p, disableMotion)
	case LoaderMatrixRadar:
		return RenderMatrixRadarLoader(c, size, dark, p, disableMotion)
	case LoaderMatrixTranslate:
		return RenderMatrixTranslateLoader(c, size, dark, p, disableMotion)
	case LoaderMatrixSort:
		return RenderMatrixSortLoader(c, size, dark, p, disableMotion)
	case LoaderMatrixLaunch:
		return RenderMatrixLaunchLoader(c, size, dark, p, disableMotion)
	default:
		return RenderOrbitSpinner(c, size, dark, p, disableMotion)
	}
}

// RenderSessionLoader renders the loading animation assigned to sessionID.
func RenderSessionLoader(c *ui.Context, sessionID string, size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return RenderLoader(c, SessionLoaderForID(sessionID), size, dark, p, disableMotion)
}

// RenderMatrixRippleLoader renders a 7x7 LED pixel matrix with a continuous
// Euclidean radial wave radiating from the center.
func RenderMatrixRippleLoader(c *ui.Context, size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	const staticPhase = 0.34
	phase := staticPhase
	if !disableMotion && !c.Instant() {
		nowNs := c.Now().UnixNano()
		periodNs := int64(matrixRipplePeriod)
		rem := nowNs % periodNs
		if rem < 0 {
			rem += periodNs
		}
		phase = float64(rem) / float64(periodNs)
		if !c.WindowHidden() {
			c.AnimationFrame()
		}
	}

	levels, centerEnergy := matrixRippleLevels(phase)
	el := ui.Box(c).Size(size, size).Shrink(0).IgnoreInput(true).AccessHidden(true)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		bloomStrength := float32(0.55) + 0.45*centerEnergy
		if disableMotion {
			bloomStrength = 0.45
		}
		drawLEDMatrix7x7(pt, ledMatrixDrawSpec{r: r, levels: levels, dark: dark, p: p, bloomX: 0.5, bloomY: 0.5, bloomStrength: bloomStrength})
	})
	return el
}

// RenderMatrixSynapseLoader renders a 7x7 LED pixel matrix where multiple
// orthogonal thought-walkers weave glowing trails while periodic central
// synapse pulses radiate from the core.
func RenderMatrixSynapseLoader(c *ui.Context, size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	const staticMs int64 = 1620
	nowMs := staticMs
	if !disableMotion && !c.Instant() {
		nowMs = c.Now().UnixMilli()
		if !c.WindowHidden() {
			c.AnimationFrame()
		}
	}

	levels, bx, by, bloomStrength := matrixSynapseLevels(nowMs)
	if disableMotion {
		bloomStrength *= 0.65
	}
	el := ui.Box(c).Size(size, size).Shrink(0).IgnoreInput(true).AccessHidden(true)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		drawLEDMatrix7x7(pt, ledMatrixDrawSpec{r: r, levels: levels, dark: dark, p: p, bloomX: bx, bloomY: by, bloomStrength: bloomStrength})
	})
	return el
}

func matrixRippleLevels(phase float64) (levels [7][7]float32, centerEnergy float32) {
	// Wrap radius slightly past the corner distance (sqrt(18) ~= 4.243) so
	// outer corners finish fading right as the next pulse ignites at (3,3).
	const wrapRadius = 5.0
	waveR := phase * wrapRadius
	for row := 0; row < 7; row++ {
		for col := 0; col < 7; col++ {
			d := math.Hypot(float64(col-3), float64(row-3))
			delta := d - waveR
			if delta < -wrapRadius*0.5 {
				delta += wrapRadius
			} else if delta > wrapRadius*0.5 {
				delta -= wrapRadius
			}
			sigma := 0.88
			if delta > 0 {
				sigma = 0.64
			}
			v := math.Exp(-(delta * delta) / (sigma * sigma))
			if col == 3 && row == 3 {
				v = math.Min(1, v*1.08)
				centerEnergy = float32(v)
			}
			levels[row][col] = clamp01(float32(v))
		}
	}
	return levels, centerEnergy
}

type synapseWalker struct {
	stepMs      float64
	phaseOffset float64
	path        [][2]int // closed 4-neighbor orthogonal loop: [2]int{col, row}
}

// Four closed orthogonal loops on the 7x7 grid with frequent 90-degree turns
// and coprime cycle periods so thought-signal trails read as lively 2D neural
// sparks across center, edges, and corners at both small and large sizes.
var synapseWalkers = [4]synapseWalker{
	{
		stepMs:      185,
		phaseOffset: 0.2,
		path: [][2]int{
			{0, 1}, {1, 1}, {1, 2}, {2, 2}, {2, 1}, {3, 1},
			{3, 2}, {4, 2}, {4, 3}, {5, 3}, {5, 2}, {6, 2},
			{6, 1}, {5, 1}, {5, 0}, {4, 0}, {4, 1}, {3, 1},
			{3, 0}, {2, 0}, {1, 0}, {0, 0},
		},
	},
	{
		stepMs:      225,
		phaseOffset: 6.7,
		path: [][2]int{
			{6, 4}, {5, 4}, {5, 5}, {4, 5}, {4, 6}, {3, 6},
			{3, 5}, {3, 4}, {4, 4}, {4, 3}, {5, 3}, {5, 2},
			{6, 2}, {6, 3},
		},
	},
	{
		stepMs:      265,
		phaseOffset: 11.4,
		path: [][2]int{
			{0, 5}, {1, 5}, {1, 4}, {2, 4}, {2, 3}, {1, 3},
			{1, 2}, {0, 2}, {0, 3}, {0, 4}, {1, 4}, {1, 5},
			{1, 6}, {2, 6}, {2, 5}, {3, 5}, {3, 4}, {2, 4},
			{2, 5}, {1, 5}, {0, 5}, {0, 6}, {1, 6}, {1, 5},
			{0, 5}, {0, 4},
		},
	},
	{
		stepMs:      315,
		phaseOffset: 3.9,
		path: [][2]int{
			{5, 0}, {5, 1}, {4, 1}, {4, 2}, {3, 2}, {2, 2},
			{2, 3}, {3, 3}, {3, 4}, {4, 4}, {4, 5}, {5, 5},
			{5, 6}, {6, 6}, {6, 5}, {6, 4}, {5, 4}, {5, 3},
			{4, 3}, {4, 2}, {4, 1}, {4, 0},
		},
	},
}

func smoothstep01(edge0, edge1, x float32) float32 {
	if edge1 <= edge0 {
		if x >= edge1 {
			return 1
		}
		return 0
	}
	t := clamp01((x - edge0) / (edge1 - edge0))
	return t * t * (3 - 2*t)
}

func wrapIndex(i, n int) int {
	m := i % n
	if m < 0 {
		m += n
	}
	return m
}

func matrixSynapseLevels(nowMs int64) (levels [7][7]float32, bloomX, bloomY, bloomStrength float32) {
	if nowMs < 0 {
		nowMs = -nowMs
	}
	var walkerGrid [7][7]float32
	for _, w := range synapseWalkers {
		n := len(w.path)
		if n == 0 {
			continue
		}
		pos := float64(nowMs)/w.stepMs + w.phaseOffset
		stepIdx := int(math.Floor(pos))
		frac := float32(pos - math.Floor(pos))

		// Head enters the next cell quickly while trailing cells decay like
		// warm LED phosphor.
		samples := [5]struct {
			offset int
			val    float32
		}{
			{1, smoothstep01(0.0, 0.44, frac)},
			{0, 1.0 - 0.18*frac},
			{-1, 0.78 - 0.34*frac},
			{-2, 0.44 - 0.26*frac},
			{-3, 0.18 * (1.0 - frac)},
		}
		for _, s := range samples {
			if s.val <= 0.005 {
				continue
			}
			pt := w.path[wrapIndex(stepIdx+s.offset, n)]
			cur := walkerGrid[pt[1]][pt[0]]
			if s.val > cur {
				walkerGrid[pt[1]][pt[0]] = s.val
			}
		}
	}

	// Periodic central '+' synapse pulse + soft outward micro-ripple.
	periodMs := float64(matrixSynapsePeriod / time.Millisecond)
	sp := float32(math.Mod(float64(nowMs), periodMs) / periodMs)
	corePulse := smoothstep01(0.0, 0.12, sp) * (1.0 - smoothstep01(0.24, 0.54, sp))
	armPulse := smoothstep01(0.04, 0.17, sp) * (1.0 - smoothstep01(0.28, 0.58, sp))

	var rippleActive float32
	var rippleR float64
	if sp > 0.20 && sp < 0.88 {
		rp := (sp - 0.20) / 0.68
		rippleR = 1.15 + float64(rp)*2.35
		rippleActive = 0.28 * float32(math.Sin(float64(rp)*math.Pi))
	}

	var sumW, sumX, sumY float32
	for row := 0; row < 7; row++ {
		for col := 0; col < 7; col++ {
			syn := float32(0)
			dx := col - 3
			dy := row - 3
			if dx == 0 && dy == 0 {
				syn = 0.96 * corePulse
			} else if (dx == 0 && (dy == -1 || dy == 1)) || (dy == 0 && (dx == -1 || dx == 1)) {
				syn = 0.86 * armPulse
			}
			if rippleActive > 0.005 {
				d := math.Hypot(float64(dx), float64(dy))
				dd := d - rippleR
				ring := rippleActive * float32(math.Exp(-(dd*dd)/0.42))
				if ring > syn {
					syn = ring
				}
			}
			wv := walkerGrid[row][col]
			v := max(wv, syn) + 0.22*min(wv, syn)
			v = clamp01(v)
			levels[row][col] = v
			if v > 0.25 {
				weight := v * v
				sumW += weight
				sumX += weight * (float32(col) + 0.5) / 7.0
				sumY += weight * (float32(row) + 0.5) / 7.0
			}
		}
	}

	if sumW > 0.01 {
		bloomX = sumX / sumW
		bloomY = sumY / sumW
		bloomStrength = clamp01(0.45 + 0.55*corePulse)
	} else {
		bloomX, bloomY, bloomStrength = 0.5, 0.5, 0.40
	}
	return levels, bloomX, bloomY, bloomStrength
}

type ledMatrixDrawSpec struct {
	r             ui.Rect
	levels        [7][7]float32
	dark          bool
	p             Palette
	bloomX        float32
	bloomY        float32
	bloomStrength float32
}

func drawLEDMatrix7x7(pt *ui.Painter, spec ledMatrixDrawSpec) {
	r, levels, dark, p, bloomX, bloomY, bloomStrength := spec.r, spec.levels, spec.dark, spec.p, spec.bloomX, spec.bloomY, spec.bloomStrength
	side := min(r.W, r.H)
	if side <= 0 {
		return
	}
	// Snap cell pitch to half-DIP steps so on 2x Retina every LED diode and
	// dark channel aligns cleanly to integer device pixels.
	cell := float32(math.Floor(float64(side)/7.0*2.0)) / 2.0
	if cell < 1.5 {
		cell = side / 7.0
	}
	var px, rad float32
	if cell <= 2.5 {
		// At compact inline sizes (14-17.5pt), keep crisp un-rounded LED squares
		// (3x3px diodes with an exact 1px dark channel on 2x Retina) so the 7x7
		// matrix has strong luminance without subpixel corner mush.
		px = max(float32(1.0), float32(math.Round(float64(cell*0.75)*2.0))/2.0)
		if cell-px < 0.5 {
			px = cell - 0.5
		}
		rad = 0
	} else {
		px = max(float32(1.5), float32(math.Round(float64(cell*0.76)*2.0))/2.0)
		if cell-px < 0.5 {
			px = cell - 0.5
		}
		rad = min(px*0.26, float32(2.5))
	}
	gridSize := cell * 7
	ox := r.X + float32(math.Round(float64((r.W-gridSize)*0.5)*2.0))/2.0
	oy := r.Y + float32(math.Round(float64((r.H-gridSize)*0.5)*2.0))/2.0
	inset := float32(math.Round(float64((cell-px)*0.5)*2.0)) / 2.0

	ledHue := p.Primary
	if bloomStrength > 0.01 {
		glowA := mapBoolFloat(dark, 0.28, 0.13) * clamp01(bloomStrength)
		glowR := gridSize * mapBoolFloat(dark, 0.62, 0.52)
		cosmos.DrawGlow(pt, ox+bloomX*gridSize, oy+bloomY*gridSize, glowR, ledHue, glowA)
	}

	hotCore := ledHue.Mix(ui.RGB(255, 255, 255), 0.74)
	if !dark {
		hotCore = ledHue.Mix(p.Text, 0.18)
	}

	for row := 0; row < 7; row++ {
		y := oy + float32(row)*cell + inset
		for col := 0; col < 7; col++ {
			v := levels[row][col]
			var colr ui.Color
			if dark {
				if v <= 0.65 {
					t := v / 0.65
					colr = ledHue.Alpha(0.17 + 0.79*t)
				} else {
					hot := (v - 0.65) / 0.35
					colr = ledHue.Mix(hotCore, hot).Alpha(0.96 + 0.04*hot)
				}
			} else {
				if v <= 0.70 {
					t := v / 0.70
					colr = ledHue.Alpha(0.14 + 0.80*t)
				} else {
					hot := (v - 0.70) / 0.30
					colr = ledHue.Mix(hotCore, hot).Alpha(0.94 + 0.06*hot)
				}
			}
			pt.Fill(ui.Rect{
				X: ox + float32(col)*cell + inset,
				Y: y,
				W: px,
				H: px,
			}, colr, rad)
		}
	}
}
