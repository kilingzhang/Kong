package cosmos

import (
	cryptoRand "crypto/rand"
	"encoding/binary"
	"math"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
)

// Palette carries the resolved theme colors needed to render the cosmos scene
// without coupling internal/cosmos to root package uiPalette or app state.
type Palette struct {
	Primary   ui.Color
	Secondary ui.Color
	Tertiary  ui.Color
	Warning   ui.Color
	Info      ui.Color
	Canvas    ui.Color
	Text      ui.Color
	Border    ui.Color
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
}

type cosmosColorRamp struct {
	dark         bool
	sapphireDeep ui.Color
	sapphireMid  ui.Color
	sapphireCore ui.Color
	amberDeep    ui.Color
	amberMid     ui.Color
	amberCore    ui.Color
	clayDeep     ui.Color
	clayMid      ui.Color
	clayCore     ui.Color
	violetDeep   ui.Color
	violetMid    ui.Color
	violetCore   ui.Color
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

	var p0x, p0y, cx, cy, p1x, p1y float32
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
			span := float64(cosmosMeteorSpan(&ev))
			ev.dur = flight / (span * float64(cosmosAmbientStrikeFrac))
			ev.count = 3
		}
	}
	return ev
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

func (st *DirectorState) recordPointer(now time.Time, px, py float32, over bool) {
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
	if !st.lastKeyPulseAt.IsZero() && now.Sub(st.lastKeyPulseAt) < 130*time.Millisecond {
		return
	}
	st.lastKeyPulseAt = now
	st.pushPulse(now, 0.85, 0.24, false)
}

func (st *DirectorState) triggerSubmitPulse(now time.Time) {
	st.ensureInit(0, now)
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
func (st *DirectorState) PulseHead() int   { return st.pulseHead }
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

// Draw renders the interactive empty-session cosmos scene.
func Draw(pt *ui.Painter, box ui.Rect, p Palette, st *DirectorState, seedOverride uint64, speed float64, motionDisabled bool) {
	if box.W < 120 || box.H < 120 {
		return
	}
	const cell = float32(4.5)
	s := Clamp(min(box.W/620, box.H/460), 0.58, 1.08)

	if motionDisabled {
		drawCosmosStaticScene(pt, box, cell, s, p)
		return
	}

	now := pt.Now()
	st.lastBoxW = box.W
	st.lastBoxH = box.H
	if !st.initialized {
		st.init(NewSeed(seedOverride), now)
	} else {
		rawDt := now.Sub(st.lastTick).Seconds()
		st.lastTick = now
		if rawDt > 0 {
			if rawDt > 12.0 {
				rawDt = 12.0
			}
			if speed <= 0 {
				speed = 1.08
			}
			st.step(rawDt * speed)
		}
	}
	if st.hasActiveInteractiveMotion(now) {
		pt.AnimationFrame()
	} else {
		pt.After(33 * time.Millisecond)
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
			cosmosPaintGridDot(pt, box, gx, gy, cell, m.peak, m.hue, ramp, maxAlpha*attn)
		}
		drawKongOrbiterBody(pt, box, cell, s, ramp, box.W*0.74, box.H*0.165, 1.0, -0.58, 0.25, 0, 0.76)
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
		col         ui.Color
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
			d := float32(math.Hypot(float64(gx-st.pointerX), float64(gy-st.pointerY)))
			if d < 76 {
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
		cosmosPaintGridDot(pt, box, gx, gy, cell, peak, m.hue, ramp, alpha)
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
		paintCosmosGridMaskWithAttn(pt, box, cell, bounds, ramp, fade, cosmosWakeAttenuation, func(gx, gy float32) (float32, float32) {
			d := float32(math.Hypot(float64(gx-rp.x), float64(gy-rp.y)))
			thickness := float32(9.0 * (1 - 0.3*prog))
			delta := float32(math.Abs(float64(d - rCur)))
			if delta > thickness {
				return 0, rp.hue
			}
			val := (1 - delta/thickness) * (1 - prog*0.35)
			return Clamp(val, 0, 1), rp.hue
		})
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

func drawCosmosPhenomenon(pt *ui.Painter, box ui.Rect, cell, s float32, ramp cosmosColorRamp, ev *cosmosEvent, alphaMul float32) {
	if ev.dur <= 0 {
		return
	}
	life := Clamp(float32(ev.age/ev.dur), 0, 1)

	switch ev.kind {
	case KindStarfury:
		drawCosmosStarfuryEvent(pt, box, cell, s, ramp, ev, life, 0.96*alphaMul)
		return
	case KindMeteorTrio:
		drawCosmosMeteorTrio(pt, box, cell, s, ramp, ev, life, 0.96*alphaMul)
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
		drawKongOrbiterBody(pt, box, cell, s, ramp, x, y, scale, moonAngle, tilt, ev.hueShift, 0.90*alpha)
	case KindArcComet:
		drawCosmosArcComet(pt, box, cell, s, ramp, ev, life, 0.92*alpha)
	case KindPulsarRipple:
		drawCosmosPulsarRipple(pt, box, cell, s, ramp, ev, life, 0.85*alphaMul)
	case KindShepherdCluster:
		drawShepherdCluster(pt, box, cell, s, ramp, ev, 0.82*alpha)
	case KindBinarySpiral:
		drawCosmosBinarySpiral(pt, box, cell, s, ramp, ev, life, 0.88*alpha)
	}
}

func drawKongOrbiterBody(pt *ui.Painter, box ui.Rect, cell, s float32, ramp cosmosColorRamp, cx, cy, scale float32, moonAngle, tilt float64, hueShift, alphaScale float32) {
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

func drawCosmosArcComet(pt *ui.Painter, box ui.Rect, cell, s float32, ramp cosmosColorRamp, ev *cosmosEvent, life, alphaScale float32) {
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

func drawCosmosPulsarRipple(pt *ui.Painter, box ui.Rect, cell, s float32, ramp cosmosColorRamp, ev *cosmosEvent, life, alphaScale float32) {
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

func drawCosmosBinarySpiral(pt *ui.Painter, box ui.Rect, cell, s float32, ramp cosmosColorRamp, ev *cosmosEvent, life, alphaScale float32) {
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

func drawCosmosStarfuryEvent(pt *ui.Painter, box ui.Rect, cell, s float32, ramp cosmosColorRamp, ev *cosmosEvent, life, alphaScale float32) {
	x0, y0 := ev.p0x*box.W, ev.p0y*box.H
	tx, ty := ev.p1x*box.W, ev.p1y*box.H
	drawCosmosStarBladeStrike(pt, box, cell, s, ramp, x0, y0, tx, ty, life, cosmosAmbientStrikeFrac, ev.scale, ev.hueShift, ev.phase, alphaScale, false)
}

func drawCosmosMeteorTrio(pt *ui.Painter, box ui.Rect, cell, s float32, ramp cosmosColorRamp, ev *cosmosEvent, life, alphaScale float32) {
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
		drawCosmosStarBladeStrike(pt, box, cell, s, ramp, x0, y0, tx, ty, localLife, cosmosAmbientStrikeFrac, sc, ev.hueShift+float32(idx-1)*0.04, ev.phase+float64(idx)*1.15, alphaScale*(1.0-float32(idx)*0.06), false)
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
		drawCosmosStarBladeStrike(pt, box, cell, s, ramp, sk.x0, sk.y0, sk.tx, sk.ty, life, strikeFrac, sk.scale, sk.hueShift, sk.phase, 1.0, sk.interactive)
	}
}

func drawCosmosStarBladeStrike(pt *ui.Painter, box ui.Rect, cell, s float32, ramp cosmosColorRamp, x0, y0, tx, ty, life, strikeFrac, scale, hueShift float32, phase float64, alphaScale float32, interactive bool) {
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
	paintCosmosGridMaskWithAttn(pt, box, cell, bounds, ramp, alphaScale, attnFn, func(gx, gy float32) (float32, float32) {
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
	})
	if !inFlight && bp < 0.65 {
		flashA := (1 - bp/0.65) * mapBoolFloat(ramp.dark, 0.34, 0.20) * alphaScale
		DrawGlow(pt, box.X+tx, box.Y+ty, 36*s*scale*(0.5+0.8*bp), ramp.clayCore.Mix(ramp.sapphireCore, 0.45), flashA)
	}
}

func paintCosmosGridMask(pt *ui.Painter, box ui.Rect, cell float32, bounds ui.Rect, ramp cosmosColorRamp, alphaScale float32, sampleFn func(gx, gy float32) (float32, float32)) {
	paintCosmosGridMaskWithAttn(pt, box, cell, bounds, ramp, alphaScale, cosmosComposerAttenuation, sampleFn)
}

func paintCosmosGridMaskWithAttn(pt *ui.Painter, box ui.Rect, cell float32, bounds ui.Rect, ramp cosmosColorRamp, alphaScale float32, attnFn func(lx, ly, w, h float32) float32, sampleFn func(gx, gy float32) (float32, float32)) {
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
			cosmosPaintGridDot(pt, box, gx, gy, cell, intensity, hue, ramp, alphaScale*attn)
		}
	}
}

func cosmosPaintGridDot(pt *ui.Painter, box ui.Rect, gx, gy, cell, intensity, hue float32, ramp cosmosColorRamp, alphaScale float32) {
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
