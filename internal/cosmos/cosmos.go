package cosmos

import (
	cryptoRand "crypto/rand"
	"encoding/binary"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"math"
	"sync/atomic"
	"time"
)

// Palette carries the resolved theme colors needed to render the cosmos scene
// without coupling internal/cosmos to root package uiPalette or app state.
type Palette struct {
	Primary   s.Color
	Secondary s.Color
	Tertiary  s.Color
	Warning   s.Color
	Info      s.Color
	Canvas    s.Color
	Text      s.Color
	Border    s.Color
	Dark      bool
}

type PhenomenonKind uint8

const (
	KindKongOrbiter PhenomenonKind = iota + 1
	KindArcComet
	KindPulsarRipple
	KindShepherdCluster
	KindBinarySpiral
	KindMeteorTrio
	KindStarfury
)

const (
	cosmosAmbientStrikeFrac = float32(0.74)
	goldenInv               = float32(0.618034)
	goldenMinor             = float32(0.381966)
	goldenThird             = float32(0.236068)
	goldenFourth            = float32(0.145898)
)

var cosmosGlobalEntropySeq atomic.Uint64

type PRNG struct {
	state uint64
}

func NewPRNG(seed uint64) PRNG { return PRNG{state: seed} }

func (r *PRNG) Next() uint64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (r *PRNG) F32() float32 {
	return float32(r.Next()>>40) / float32(1<<24)
}

func (r *PRNG) F64() float64 {
	return float64(r.Next()>>11) / float64(uint64(1)<<53)
}

func (r *PRNG) Range32(lo, hi float32) float32 {
	return lo + (hi-lo)*r.F32()
}

func (r *PRNG) Range64(lo, hi float64) float64 {
	return lo + (hi-lo)*r.F64()
}

func (r *PRNG) Intn(n int) int {
	if n <= 1 {
		return 0
	}
	return int(r.Next() % uint64(n))
}

func NewSeed(override uint64) uint64 {
	if override != 0 {
		z := override ^ 0x9e3779b97f4a7c15
		if z == 0 {
			z = 0x517cc1b727220a95
		}
		return z
	}
	seq := cosmosGlobalEntropySeq.Add(1)
	var buf [8]byte
	_, _ = cryptoRand.Read(buf[:])
	entropy := binary.LittleEndian.Uint64(buf[:])
	mix := entropy ^ uint64(time.Now().UnixNano()) ^ (seq * 0x9e3779b97f4a7c15)
	if mix == 0 {
		mix = 0x517cc1b727220a95
	}
	return mix
}

type cosmosStarMote struct {
	fx, fy     float32
	driftAmpX  float32
	driftAmpY  float32
	driftFreqX float64
	driftFreqY float64
	twinkleF   float64
	phase      float64
	peak       float32
	hue        float32
	glintEvery float64
	glintPhase float64
	glintGain  float32
}

type cosmosEvent struct {
	active   bool
	kind     PhenomenonKind
	zone     int
	age      float64
	dur      float64
	p0x, p0y float32
	cx, cy   float32
	p1x, p1y float32
	scale    float32
	spinRate float64
	phase    float64
	hueShift float32
	count    int
	seed     uint64
	stagger  float32
}

type cosmosWakeRipple struct {
	active    bool
	x, y      float32
	startedAt time.Time
	dur       float64
	maxR      float32
	hue       float32
}

type cosmosComposerPulse struct {
	active    bool
	startedAt time.Time
	dur       float64
	strength  float32
	submit    bool
}

type cosmosStarStrike struct {
	active      bool
	startedAt   time.Time
	delay       float64
	flightDur   float64
	burstDur    float64
	x0, y0      float32
	tx, ty      float32
	scale       float32
	hueShift    float32
	phase       float64
	interactive bool
}

type DirectorState struct {
	initialized    bool
	rng            PRNG
	lastTick       time.Time
	elapsed        float64
	nextSpawnAt    float64
	lastBoxW       float32
	lastBoxH       float32
	stars          [55]cosmosStarMote
	events         [3]cosmosEvent
	strikes        [12]cosmosStarStrike
	strikeHead     int
	lastKind1      PhenomenonKind
	lastKind2      PhenomenonKind
	lastZone       int
	pointerX       float32
	pointerY       float32
	pointerOver    bool
	lastRippleX    float32
	lastRippleY    float32
	lastRippleAt   time.Time
	hasPrevPointer bool
	ripples        [24]cosmosWakeRipple
	rippleHead     int
	draftTracked   bool
	lastDraftLen   int
	lastKeyPulseAt time.Time
	pulses         [4]cosmosComposerPulse
	pulseHead      int
	showerUntil    float64
	calmUntil      float64
	// paused holds the scene still, at lastTick, while the window is not
	// the active one; resuming continues from there without a time jump.
	paused bool
	// stirredAt is when the user last did something here; pace is how much
	// of its full speed the sky has. At rest it stands still, at lastTick.
	stirredAt time.Time
	pace      float64
	resting   bool
	// woken changes as what the user does wakes a sky at rest.
	woken ui.Signal[uint64]
}

type cosmosColorRamp struct {
	dark         bool
	sapphireDeep s.Color
	sapphireMid  s.Color
	sapphireCore s.Color
	amberDeep    s.Color
	amberMid     s.Color
	amberCore    s.Color
	clayDeep     s.Color
	clayMid      s.Color
	clayCore     s.Color
	violetDeep   s.Color
	violetMid    s.Color
	violetCore   s.Color
}

func makeCosmosColorRamp(p Palette) cosmosColorRamp {
	dark := p.Dark
	primary, secondary, tertiary := p.Primary, p.Secondary, p.Tertiary
	warn, info, canvas, text := p.Warning, p.Info, p.Canvas, p.Text
	r := cosmosColorRamp{dark: dark}
	if dark {
		r.sapphireDeep = tertiary.Mix(info, 0.55).Mix(canvas, 0.25)
		r.sapphireMid = tertiary.Mix(info, 0.28)
		r.sapphireCore = tertiary.Mix(text, 0.56)

		r.amberDeep = primary.Mix(warn, 0.48).Mix(canvas, 0.24)
		r.amberMid = primary.Mix(warn, 0.52)
		r.amberCore = r.amberMid.Mix(text, 0.68)

		r.clayDeep = primary.Mix(canvas, 0.34)
		r.clayMid = primary
		r.clayCore = primary.Mix(text, 0.66)

		r.violetDeep = secondary.Mix(canvas, 0.36)
		r.violetMid = secondary
		r.violetCore = secondary.Mix(text, 0.66)
	} else {
		r.sapphireDeep = tertiary.Mix(info, 0.35)
		r.sapphireMid = tertiary
		r.sapphireCore = tertiary.Mix(text, 0.34)

		r.amberDeep = primary.Mix(warn, 0.48)
		r.amberMid = primary.Mix(warn, 0.36)
		r.amberCore = r.amberMid.Mix(text, 0.28)

		r.clayDeep = primary.Mix(warn, 0.24)
		r.clayMid = primary
		r.clayCore = primary.Mix(text, 0.32)

		r.violetDeep = secondary.Mix(text, 0.14)
		r.violetMid = secondary
		r.violetCore = secondary.Mix(text, 0.38)
	}
	return r
}

func (st *DirectorState) ensureInit(seed uint64, now time.Time) {
	if !st.initialized {
		st.init(NewSeed(seed), now)
	}
}

func (st *DirectorState) init(seed uint64, now time.Time) {
	st.initialized = true
	st.rng = PRNG{state: seed}
	st.lastTick = now
	st.stirredAt, st.pace, st.resting = now, 1, false
	st.elapsed = 0
	st.lastZone = -1

	for i := range st.stars {
		st.stars[i] = cosmosStarMote{
			fx:         st.rng.Range32(0.04, 0.96),
			fy:         st.rng.Range32(0.06, 0.94),
			driftAmpX:  st.rng.Range32(3.5, 13.0),
			driftAmpY:  st.rng.Range32(2.5, 10.0),
			driftFreqX: st.rng.Range64(0.06, 0.17),
			driftFreqY: st.rng.Range64(0.05, 0.15),
			twinkleF:   st.rng.Range64(0.32, 0.88),
			phase:      st.rng.Range64(0, math.Pi*2),
			peak:       st.rng.Range32(0.42, 1.0),
			hue:        st.rng.Range32(0.04, 0.96),
			glintEvery: st.rng.Range64(4.5, 16.0),
			glintPhase: st.rng.Range64(0, 1),
			glintGain:  st.rng.Range32(0.30, 0.90),
		}
	}

	// Start with two distinct phenomena already mid-flight in opposing zones so
	// first paint immediately shows Kong's signature eclipsed ring alongside a varied companion
	// (frequently a falling star or meteor volley).
	firstZone := st.rng.Intn(2)
	secondZone := 1 - firstZone
	st.events[0] = st.buildEvent(KindKongOrbiter, firstZone)
	st.events[0].age = st.events[0].dur * st.rng.Range64(0.24, 0.42)

	secondKind := st.pickCompanionKind()
	st.events[1] = st.buildEvent(secondKind, secondZone)
	if secondKind == KindStarfury || secondKind == KindMeteorTrio {
		st.events[1].age = st.events[1].dur * st.rng.Range64(0.16, 0.38)
	} else {
		st.events[1].age = st.events[1].dur * st.rng.Range64(0.32, 0.56)
	}

	st.lastKind2 = KindKongOrbiter
	st.lastKind1 = secondKind
	st.lastZone = secondZone
	st.nextSpawnAt = st.rng.Range64(1.4, 3.0)
}

func (st *DirectorState) pickCompanionKind() PhenomenonKind {
	roll := st.rng.F32()
	switch {
	case roll < 0.40:
		return KindStarfury
	case roll < 0.62:
		return KindMeteorTrio
	case roll < 0.78:
		return KindArcComet
	case roll < 0.90:
		return KindShepherdCluster
	default:
		return KindPulsarRipple
	}
}

func (st *DirectorState) activeEventCount() int {
	n := 0
	for i := range st.events {
		if st.events[i].active {
			n++
		}
	}
	return n
}

func (st *DirectorState) hasHeavyCenterpiece() bool {
	for i := range st.events {
		if !st.events[i].active {
			continue
		}
		if st.events[i].kind == KindKongOrbiter || st.events[i].kind == KindBinarySpiral {
			return true
		}
	}
	return false
}

func (st *DirectorState) pickZone() int {
	shower := st.elapsed < st.showerUntil
	var used [3]bool
	for i := range st.events {
		if st.events[i].active && st.events[i].zone >= 0 && st.events[i].zone < 3 {
			used[st.events[i].zone] = true
		}
	}
	var candidates [3]int
	n := 0
	avoidLast := !shower || st.rng.F32() > 0.30
	for z := 0; z < 3; z++ {
		if !used[z] && (!avoidLast || z != st.lastZone) {
			candidates[n] = z
			n++
		}
	}
	if n == 0 {
		for z := 0; z < 3; z++ {
			if !used[z] {
				candidates[n] = z
				n++
			}
		}
	}
	if n == 0 {
		z := st.rng.Intn(3)
		if z == st.lastZone {
			z = (z + 1) % 3
		}
		return z
	}
	return candidates[st.rng.Intn(n)]
}

func (st *DirectorState) pickKind() PhenomenonKind {
	type choice struct {
		kind PhenomenonKind
		w    float32
	}
	shower := st.elapsed < st.showerUntil
	allowHeavy := !st.hasHeavyCenterpiece()
	var all []choice
	if shower {
		all = []choice{
			{KindStarfury, 0.42},
			{KindMeteorTrio, 0.20},
			{KindArcComet, 0.10},
			{KindPulsarRipple, 0.10},
			{KindShepherdCluster, 0.08},
			{KindKongOrbiter, 0.06},
			{KindBinarySpiral, 0.04},
		}
	} else {
		all = []choice{
			{KindStarfury, 0.24},
			{KindMeteorTrio, 0.14},
			{KindKongOrbiter, 0.20},
			{KindArcComet, 0.12},
			{KindPulsarRipple, 0.12},
			{KindShepherdCluster, 0.11},
			{KindBinarySpiral, 0.07},
		}
	}
	total := float32(0)
	var avail [7]choice
	na := 0
	for _, c := range all {
		if c.kind == st.lastKind1 {
			if !shower {
				continue
			}
			c.w *= 0.72
		}
		if !allowHeavy && (c.kind == KindKongOrbiter || c.kind == KindBinarySpiral) {
			continue
		}
		if c.kind == st.lastKind2 {
			c.w *= 0.55
		}
		avail[na] = c
		na++
		total += c.w
	}
	if na == 0 || total <= 0 {
		return KindStarfury
	}
	r := st.rng.Range32(0, total)
	acc := float32(0)
	for i := 0; i < na; i++ {
		acc += avail[i].w
		if r <= acc {
			return avail[i].kind
		}
	}
	return avail[na-1].kind
}

func (st *DirectorState) scheduleNextSpawn(active int) {
	if st.elapsed < st.showerUntil {
		st.nextSpawnAt = st.elapsed + st.rng.Range64(0.55, 1.75)
		return
	}
	if st.elapsed < st.calmUntil {
		st.nextSpawnAt = st.elapsed + st.rng.Range64(3.0, 5.6)
		return
	}
	switch roll := st.rng.F32(); {
	case roll < 0.14 && active < 3:
		st.showerUntil = st.elapsed + st.rng.Range64(5.0, 10.0)
		st.calmUntil = st.showerUntil + st.rng.Range64(3.5, 6.5)
		st.nextSpawnAt = st.elapsed + st.rng.Range64(0.35, 0.90)
	case roll < 0.30:
		st.nextSpawnAt = st.elapsed + st.rng.Range64(0.55, 1.60)
	case roll < 0.47:
		st.nextSpawnAt = st.elapsed + st.rng.Range64(6.5, 11.0)
	default:
		st.nextSpawnAt = st.elapsed + st.rng.Range64(2.2, 5.2)
	}
}

func (st *DirectorState) buildEvent(kind PhenomenonKind, zone int) cosmosEvent {
	dir := float32(1)
	if st.rng.Intn(2) == 1 {
		dir = -1
	}

	p0x, p0y, cx, cy, p1x, p1y := st.buildEventBezierTrajectory(zone, dir)
	ev := cosmosEvent{
		active:   true,
		kind:     kind,
		zone:     zone,
		age:      0,
		p0x:      p0x,
		p0y:      p0y,
		cx:       cx,
		cy:       cy,
		p1x:      p1x,
		p1y:      p1y,
		scale:    st.rng.Range32(0.86, 1.18),
		spinRate: st.rng.Range64(0.18, 0.42),
		phase:    st.rng.Range64(0, math.Pi*2),
		hueShift: st.rng.Range32(-0.10, 0.10),
		seed:     st.rng.Next(),
	}

	switch kind {
	case KindKongOrbiter:
		ev.dur = st.rng.Range64(19.0, 26.0)
	case KindArcComet:
		w, h := st.lastBoxW, st.lastBoxH
		if w <= 0 {
			w = 1024
		}
		if h <= 0 {
			h = 680
		}
		dist := math.Hypot(float64((ev.p1x-ev.p0x)*w), float64((ev.p1y-ev.p0y)*h)) * 1.12
		ev.dur = min(max(dist/st.rng.Range64(72, 122), 7.0), 14.0)
	case KindPulsarRipple:
		ev.dur = st.rng.Range64(4.8, 6.8)
		ev.p0x = st.rng.Range32(0.16, 0.84)
		if zone == 0 {
			ev.p0y = st.rng.Range32(0.12, 0.23)
		} else if zone == 1 {
			ev.p0y = st.rng.Range32(0.75, 0.88)
		} else {
			if ev.p0x > 0.5 {
				ev.p0x = st.rng.Range32(0.82, 0.92)
			} else {
				ev.p0x = st.rng.Range32(0.08, 0.18)
			}
			ev.p0y = st.rng.Range32(0.28, 0.72)
		}
	case KindShepherdCluster:
		ev.dur = st.rng.Range64(14.0, 20.0)
		ev.count = 5 + st.rng.Intn(4)
	case KindBinarySpiral:
		ev.dur = st.rng.Range64(15.0, 21.0)
	case KindMeteorTrio, KindStarfury:
		st.populateStarfallStrikeEvent(&ev, kind, zone)
	}
	return ev
}

func (st *DirectorState) buildEventBezierTrajectory(zone int, dir float32) (p0x, p0y, cx, cy, p1x, p1y float32) {
	switch zone {
	case 0: // Upper open sky (clear of hero title)
		if dir > 0 {
			p0x, p1x = -0.10, 1.10
		} else {
			p0x, p1x = 1.10, -0.10
		}
		p0y = st.rng.Range32(0.11, 0.22)
		p1y = st.rng.Range32(0.11, 0.22)
		cx = st.rng.Range32(0.30, 0.70)
		cy = Clamp(0.5*(p0y+p1y)+st.rng.Range32(-0.07, 0.05), 0.07, 0.24)
	case 1: // Lower open abyss (clear of bottom context strip)
		if dir > 0 {
			p0x, p1x = -0.10, 1.10
		} else {
			p0x, p1x = 1.10, -0.10
		}
		p0y = st.rng.Range32(0.75, 0.89)
		p1y = st.rng.Range32(0.75, 0.89)
		cx = st.rng.Range32(0.30, 0.70)
		cy = Clamp(0.5*(p0y+p1y)+st.rng.Range32(-0.05, 0.07), 0.72, 0.93)
	default: // Peripheral sweep skirting outer corners around composer
		if st.rng.Intn(2) == 0 {
			// Left edge sweep
			p0x = st.rng.Range32(0.06, 0.18)
			p1x = st.rng.Range32(0.08, 0.24)
			cx = st.rng.Range32(0.04, 0.15)
		} else {
			// Right edge sweep
			p0x = st.rng.Range32(0.82, 0.94)
			p1x = st.rng.Range32(0.76, 0.92)
			cx = st.rng.Range32(0.85, 0.96)
		}
		if dir > 0 {
			p0y, p1y = -0.06, 1.06
		} else {
			p0y, p1y = 1.06, -0.06
		}
		cy = st.rng.Range32(0.34, 0.66)
	}
	return p0x, p0y, cx, cy, p1x, p1y
}

func (st *DirectorState) populateStarfallStrikeEvent(ev *cosmosEvent, kind PhenomenonKind, zone int) {
	w, h := st.lastBoxW, st.lastBoxH
	if w <= 0 {
		w = 1024
	}
	if h <= 0 {
		h = 680
	}
	// Keep ambient starfall in the sky the UI actually leaves open:
	// above the hero title, below the composer, or along the two side gutters.
	cy := h * 0.435
	hy := min(h*0.18, float32(104))
	hx := min(w*0.43, float32(334))
	topSafe := Clamp((cy-hy-40)/h, 0.08, 0.32)
	bottomSafe := Clamp((cy+hy+40)/h, 0.60, 0.93)
	leftSafe := Clamp((w*0.5-hx-40)/w, 0.06, 0.28)
	rightSafe := 1 - leftSafe
	narrowGutter := leftSafe < 0.095
	var sx, sy, tx, ty float32
	switch zone {
	case 0: // Upper open sky, entirely above the hero title.
		tx = st.rng.Range32(0.10, 0.90)
		ty = st.rng.Range32(0.06, max(float32(0.10), topSafe-0.015))
		travel := st.rng.Range32(0.16, 0.46)
		sign := float32(1)
		if st.rng.Intn(2) == 1 {
			sign = -1
		}
		sx = Clamp(tx-sign*travel, -0.16, 1.16)
		sy = -st.rng.Range32(0.03, 0.10)
	case 1: // Lower sky, either below the composer or down the outer edges.
		style := 0
		if !narrowGutter && st.rng.F32() < 0.42 {
			style = 1 + st.rng.Intn(2)
		}
		switch style {
		case 0:
			sy = st.rng.Range32(bottomSafe+0.01, bottomSafe+0.06)
			sx = st.rng.Range32(0.14, 0.86)
			sign := float32(1)
			if st.rng.Intn(2) == 1 {
				sign = -1
			}
			tx = Clamp(sx+sign*st.rng.Range32(0.06, 0.20), 0.10, 0.90)
			ty = st.rng.Range32(min(float32(0.92), sy+0.16), 0.97)
		case 1:
			sx = st.rng.Range32(-0.10, 0.01)
			sy = st.rng.Range32(0.20, 0.44)
			tx = st.rng.Range32(0.02, leftSafe)
			ty = st.rng.Range32(0.74, 0.94)
		default:
			sx = st.rng.Range32(0.99, 1.10)
			sy = st.rng.Range32(0.20, 0.44)
			tx = st.rng.Range32(rightSafe, 0.98)
			ty = st.rng.Range32(0.74, 0.94)
		}
	default: // Narrow diagonal fall down one peripheral flank.
		if narrowGutter {
			sy = st.rng.Range32(bottomSafe+0.01, bottomSafe+0.06)
			sx = st.rng.Range32(0.16, 0.84)
			sign := float32(1)
			if st.rng.Intn(2) == 1 {
				sign = -1
			}
			tx = Clamp(sx+sign*st.rng.Range32(0.06, 0.20), 0.10, 0.90)
			ty = st.rng.Range32(min(float32(0.92), sy+0.16), 0.97)
		} else if st.rng.Intn(2) == 0 {
			sx = st.rng.Range32(-0.08, 0.02)
			tx = st.rng.Range32(0.02, leftSafe)
		} else {
			sx = st.rng.Range32(0.98, 1.08)
			tx = st.rng.Range32(rightSafe, 0.98)
		}
		if !narrowGutter {
			sy = -st.rng.Range32(0.02, 0.10)
			ty = st.rng.Range32(0.36, 0.74)
		}
	}
	ev.p0x, ev.p0y = sx, sy
	ev.p1x, ev.p1y = tx, ty
	ev.cx, ev.cy = (sx+tx)*0.5, (sy+ty)*0.5
	ev.scale = st.rng.Range32(0.74, 1.30)

	dist := float32(math.Hypot(float64((tx-sx)*w), float64((ty-sy)*h)))
	speed := st.rng.Range32(128, 196)
	minFlight, maxFlight := float64(1.15), float64(5.6)
	if kind == KindMeteorTrio {
		speed = st.rng.Range32(150, 220)
		minFlight, maxFlight = 1.05, 4.6
	}
	flight := min(max(float64(dist/speed), minFlight), maxFlight)
	if kind == KindStarfury {
		ev.dur = flight / float64(cosmosAmbientStrikeFrac)
		ev.count = 1
	} else {
		ev.stagger = st.rng.Range32(0.11, 0.14)
		span := float64(cosmosMeteorSpan(ev))
		ev.dur = flight / (span * float64(cosmosAmbientStrikeFrac))
		ev.count = 3
	}
}

func cosmosMeteorStagger(ev *cosmosEvent) float32 {
	if ev.stagger <= 0 {
		return 0.14
	}
	return ev.stagger
}

func cosmosMeteorSpan(ev *cosmosEvent) float32 {
	return 1 - 2*cosmosMeteorStagger(ev)
}

func (st *DirectorState) spawnNext() {
	slot := -1
	for i := range st.events {
		if !st.events[i].active {
			slot = i
			break
		}
	}
	if slot < 0 {
		return
	}
	kind := st.pickKind()
	zone := st.pickZone()
	st.events[slot] = st.buildEvent(kind, zone)
	st.lastKind2 = st.lastKind1
	st.lastKind1 = kind
	st.lastZone = zone
}
