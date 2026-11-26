package main

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongd"
	"kong/locales"
)

const (
	onboardStepWelcome    = 0
	onboardStepAppearance = 1
	onboardStepReady      = 2
	onboardStepCount      = 3

	onboardLUTSize = 256
	onboardLUTMask = onboardLUTSize - 1
)

type onboardingWave struct {
	active    bool
	x, y      float32
	startedAt time.Time
	dur       float64
	maxR      float32
	strength  float32
}

type onboardingSpark struct {
	fx, fy  float32
	phase   float64
	freq    float64
	sizeMul float32
	warm    bool
}

type onboardingFluidState struct {
	initialized   bool
	lastTick      time.Time
	flowTime      float64
	stepDriftX    float32
	pointerX      float32
	pointerY      float32
	pointerOver   bool
	lastPointerX  float32
	lastPointerY  float32
	lastPointerAt time.Time
	pointerPrimed bool
	waves         [4]onboardingWave
	waveHead      int
	sparks        [38]onboardingSpark
	lastBoxW      float32
	lastBoxH      float32
}

type onboardingState struct {
	open            bool
	replay          bool
	promptChecked   bool
	step            int
	stepDir         int
	stepChangedAt   time.Time
	seedOverride    uint64
	materialSeg     int
	fluid           onboardingFluidState
	pickDirOverride func() (string, bool)
}

var (
	onboardLUTOnce  sync.Once
	onboardNoiseLUT [onboardLUTSize * onboardLUTSize]float32
	onboardFBMLUT   [onboardLUTSize * onboardLUTSize]float32
)

func initOnboardingFluidLUT() {
	onboardLUTOnce.Do(func() {
		for y := 0; y < onboardLUTSize; y++ {
			v := float32(y) / float32(onboardLUTSize)
			for x := 0; x < onboardLUTSize; x++ {
				u := float32(x) / float32(onboardLUTSize)
				idx := y*onboardLUTSize + x
				onboardNoiseLUT[idx] = onboardPeriodicValueNoise(u*8, v*8, 8, 0x13579bdf)
				fbm := 0.52*onboardPeriodicValueNoise(u*4, v*4, 4, 0x2468ace1) +
					0.28*onboardPeriodicValueNoise(u*8, v*8, 8, 0x9e3779b1) +
					0.14*onboardPeriodicValueNoise(u*16, v*16, 16, 0x7f4a7c15) +
					0.06*onboardPeriodicValueNoise(u*32, v*32, 32, 0xbf58476d)
				onboardFBMLUT[idx] = fbm
			}
		}
	})
}

func onboardPeriodicValueNoise(x, y float32, period int, seed uint32) float32 {
	ix0 := int(math.Floor(float64(x)))
	iy0 := int(math.Floor(float64(y)))
	fx := x - float32(ix0)
	fy := y - float32(iy0)
	sx := fx * fx * (3 - 2*fx)
	sy := fy * fy * (3 - 2*fy)

	x0 := ((ix0 % period) + period) % period
	y0 := ((iy0 % period) + period) % period
	x1 := (x0 + 1) % period
	y1 := (y0 + 1) % period

	n00 := onboardLatticeHash(x0, y0, seed)
	n10 := onboardLatticeHash(x1, y0, seed)
	n01 := onboardLatticeHash(x0, y1, seed)
	n11 := onboardLatticeHash(x1, y1, seed)

	nx0 := n00 + (n10-n00)*sx
	nx1 := n01 + (n11-n01)*sx
	return nx0 + (nx1-nx0)*sy
}

func onboardLatticeHash(x, y int, seed uint32) float32 {
	h := uint32(x)*374761393 ^ uint32(y)*668265263 ^ seed
	h = (h ^ (h >> 13)) * 1274126177
	h ^= h >> 16
	return float32(h&0xffffff) / float32(0x1000000)
}

func onboardCellHash(col, row int) float32 {
	return onboardLatticeHash(col, row, 0x9e3779b9)
}

func sampleOnboardLUT(lut *[onboardLUTSize * onboardLUTSize]float32, u, v float32) float32 {
	fx := u * float32(onboardLUTSize)
	fy := v * float32(onboardLUTSize)
	ix := int(math.Floor(float64(fx)))
	iy := int(math.Floor(float64(fy)))
	tx := fx - float32(ix)
	ty := fy - float32(iy)
	x0 := ix & onboardLUTMask
	y0 := iy & onboardLUTMask
	x1 := (x0 + 1) & onboardLUTMask
	y1 := (y0 + 1) & onboardLUTMask

	v00 := lut[y0*onboardLUTSize+x0]
	v10 := lut[y0*onboardLUTSize+x1]
	v01 := lut[y1*onboardLUTSize+x0]
	v11 := lut[y1*onboardLUTSize+x1]

	a := v00 + (v10-v00)*tx
	b := v01 + (v11-v01)*tx
	return a + (b-a)*ty
}

func onboardSmoothstep(edge0, edge1, x float32) float32 {
	if edge1 <= edge0 {
		return 1
	}
	t := clampCosmos((x-edge0)/(edge1-edge0), 0, 1)
	return t * t * (3 - 2*t)
}

func (st *onboardingFluidState) ensureInit(seed uint64, now time.Time) {
	initOnboardingFluidLUT()
	if st.initialized {
		return
	}
	st.initialized = true
	st.lastTick = now
	st.flowTime = 4.2
	rng := newCosmosPRNG(newCosmosSeed(seed))
	for i := range st.sparks {
		// Bias slightly more sparks into the calm dark lower-left & margins like poster.png.
		fx := rng.Range32(0.03, 0.97)
		fy := rng.Range32(0.05, 0.95)
		if i%3 == 0 {
			fx = rng.Range32(0.03, 0.45)
			fy = rng.Range32(0.45, 0.95)
		}
		st.sparks[i] = onboardingSpark{
			fx:      fx,
			fy:      fy,
			phase:   rng.Range64(0, math.Pi*2),
			freq:    rng.Range64(0.65, 1.55),
			sizeMul: rng.Range32(0.76, 1.15),
			warm:    rng.F32() < 0.35,
		}
	}
}

// ensurePaneInit initializes pane-scoped empty-project fluid state deterministically
// so repeated headless renders do not perturb cosmosGlobalEntropySeq.
func (st *onboardingFluidState) ensurePaneInit(seed uint64, now time.Time) {
	initOnboardingFluidLUT()
	if st.initialized {
		return
	}
	st.initialized = true
	st.lastTick = now
	st.flowTime = 4.2
	s := seed
	if s == 0 {
		s = 0x517cc1b727220a95
	}
	rng := newCosmosPRNG(s)
	for i := range st.sparks {
		// Bias slightly more sparks into the calm lower-left & margins.
		fx := rng.Range32(0.03, 0.97)
		fy := rng.Range32(0.05, 0.95)
		if i%3 == 0 {
			fx = rng.Range32(0.03, 0.45)
			fy = rng.Range32(0.45, 0.95)
		}
		st.sparks[i] = onboardingSpark{
			fx:      fx,
			fy:      fy,
			phase:   rng.Range64(0, math.Pi*2),
			freq:    rng.Range64(0.65, 1.55),
			sizeMul: rng.Range32(0.76, 1.15),
			warm:    rng.F32() < 0.35,
		}
	}
}

func (st *onboardingFluidState) emitWave(now time.Time, x, y, maxR, strength float32, dur float64) {
	idx := st.waveHead % len(st.waves)
	st.waveHead++
	st.waves[idx] = onboardingWave{
		active:    true,
		x:         x,
		y:         y,
		startedAt: now,
		dur:       dur,
		maxR:      maxR,
		strength:  strength,
	}
}

func (st *onboardingFluidState) syncPointer(now time.Time, x, y float32, over bool) {
	st.pointerX = x
	st.pointerY = y
	st.pointerOver = over
	if !over {
		st.pointerPrimed = false
		return
	}
	if !st.pointerPrimed {
		st.pointerPrimed = true
		st.lastPointerX = x
		st.lastPointerY = y
		return
	}
	if math.Abs(float64(x-st.lastPointerX)) >= 0.5 || math.Abs(float64(y-st.lastPointerY)) >= 0.5 {
		st.lastPointerX = x
		st.lastPointerY = y
		st.lastPointerAt = now
	}
}

func (st *onboardingFluidState) hasRecentInteraction(now time.Time) bool {
	if st.hasActiveWaves(now) {
		return true
	}
	if st.lastPointerAt.IsZero() {
		return false
	}
	d := now.Sub(st.lastPointerAt)
	return d >= 0 && d <= 220*time.Millisecond
}

func (a *app) isMainSurfaceHidden(c *ui.Context) bool {
	return a.backgrounded || a.windowMinimized || c.WindowHidden()
}

func (st *onboardingFluidState) hasActiveWaves(now time.Time) bool {
	for i := range st.waves {
		w := &st.waves[i]
		if !w.active {
			continue
		}
		age := now.Sub(w.startedAt).Seconds()
		if age < 0 || age > w.dur {
			w.active = false
			continue
		}
		return true
	}
	return false
}

func (a *app) shouldShowOnboardingOnLaunch(showByDefault bool) bool {
	if os.Getenv("KONG_SKIP_ONBOARDING") == "1" {
		return false
	}
	if os.Getenv("KONG_OPEN_ONBOARDING") == "1" {
		return true
	}
	if !showByDefault || a.prefs.Interface.OnboardingCompleted {
		return false
	}
	a.gw.mu.RLock()
	store := a.gw.bootstrapStore
	a.gw.mu.RUnlock()
	if store != nil && (store.OnboardingDismissed() || len(store.List()) > 0) {
		return false
	}
	return true
}

func (a *app) maybeOpenOnboardingAfterBootstrap(showByDefault bool) {
	if a == nil || a.launchOpts.Canary || a.onboarding.open || a.onboarding.promptChecked {
		return
	}
	a.onboarding.promptChecked = true
	if a.shouldShowOnboardingOnLaunch(showByDefault) {
		a.startOnboarding(false)
	}
}

func (a *app) startOnboarding(replay bool) {
	a.closeQuickPalette()
	a.screensaver.open = false
	a.onboarding.open = true
	a.onboarding.replay = replay
	step := onboardStepWelcome
	if raw := strings.TrimSpace(os.Getenv("KONG_ONBOARDING_STEP")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 && n < onboardStepCount {
			step = n
		}
	}
	a.onboarding.step = step
	a.onboarding.stepChangedAt = time.Time{}
	a.onboarding.materialSeg = 1 - a.material
	a.refreshMain()
}

func (a *app) reopenOnboarding() {
	if a.runtimeReady {
		a.openMainWindow()
	}
	a.startOnboarding(true)
}

func (a *app) setOnboardingStep(next int, now time.Time) {
	next = max(onboardStepWelcome, min(onboardStepReady, next))
	if next == a.onboarding.step {
		return
	}
	if next > a.onboarding.step {
		a.onboarding.stepDir = 1
	} else {
		a.onboarding.stepDir = -1
	}
	a.onboarding.step = next
	a.onboarding.stepChangedAt = now
	if w, h := a.onboarding.fluid.lastBoxW, a.onboarding.fluid.lastBoxH; w > 0 && h > 0 {
		a.onboarding.fluid.emitWave(now, w*0.5, h*0.5, max(w, h)*0.55, 0.24, 0.85)
	}
	a.refreshMain()
}

func (a *app) applyLocalNodeOnboarding(nc kongd.NodeConfig) {
	if a == nil || !a.isDesktopPlatform() {
		return
	}
	if nc.OnboardingCompleted {
		a.prefs.Interface.OnboardingCompleted = true
		a.onboarding.promptChecked = true
		if a.onboarding.open && !a.onboarding.replay {
			a.onboarding.open = false
		}
		return
	}
	if a.prefs.Interface.OnboardingCompleted {
		return
	}
	showOnboardingByDefault := runtime.GOOS != "darwin" || currentCreationBundleMeta(a).ReleaseBuild
	a.maybeOpenOnboardingAfterBootstrap(showOnboardingByDefault)
}

func (a *app) pushLocalOnboardingCompletedAsync() {
	if a == nil || !a.isDesktopPlatform() {
		return
	}
	nc, _ := a.nodeConfigFor(localServerID)
	if nc.OnboardingCompleted {
		return
	}
	nc.OnboardingCompleted = true
	a.storeNodeConfig(localServerID, nc)
	a.pushNodeConfigToGatewayAsync(localServerID, nc, nil, false, nil)
}

func (a *app) completeOnboarding() {
	a.onboarding.open = false
	a.onboarding.promptChecked = true
	a.prefs.Interface.OnboardingCompleted = true
	if !a.isDesktopPlatform() {
		a.gw.mu.RLock()
		store := a.gw.bootstrapStore
		a.gw.mu.RUnlock()
		if store != nil {
			_ = store.SetOnboardingDismissed(true)
		}
	} else if a.persistSettings {
		a.pushLocalOnboardingCompletedAsync()
	}
	a.refreshMain()
	if a.settingsWin != nil {
		a.settingsWin.Invalidate()
	}
}

func (a *app) modalVisibilityProgress(root ui.Element, c *ui.Context, key string, open bool) float32 {
	target := boolToFloat(open)
	if a.agentMotionDisabled(c) {
		return root.Jump(key, target)
	}
	anim := ui.Animation{Duration: 220 * time.Millisecond, Ease: motionEaseOut}
	switch motionMode(a.motion) {
	case motionNatural:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.06, Precision: 0.001}}
	case motionOverdrive:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 195 * time.Millisecond, Bounce: 0.16, Precision: 0.001}}
	}
	return root.AnimateTo(key, target, anim)
}

func (a *app) onboardingVisibilityProgress(root ui.Element, c *ui.Context) float32 {
	return a.modalVisibilityProgress(root, c, "onboard-open", a.onboarding.open)
}

func (a *app) modalTransitionLayer(c *ui.Context, key string, prog float32, interactive bool, content func()) {
	prog = max(0, min(1, prog))
	layer := ui.Box(c.Key(key)).Absolute().Top(0).Right(0).Bottom(0).Left(0).Opacity(prog).Clip()
	if !a.agentMotionDisabled(c) && prog < 0.999 {
		sc := 0.985 + 0.015*prog
		layer.Scale(sc, sc)
	}
	if !interactive {
		layer.IgnoreInput(true)
	}
	layer.Children(content)
}

func (a *app) onboardingStepProgress(el ui.Element, c *ui.Context) float32 {
	target := float32(a.onboarding.step)
	if a.agentMotionDisabled(c) {
		return el.Jump("onboard-step-prog", target)
	}
	anim := ui.Animation{Duration: 220 * time.Millisecond, Ease: motionEaseOut}
	switch motionMode(a.motion) {
	case motionNatural:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.08, Precision: 0.001}}
	case motionOverdrive:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 195 * time.Millisecond, Bounce: 0.16, Precision: 0.001}}
	}
	return el.AnimateTo("onboard-step-prog", target, anim)
}

func (a *app) onboardingStageMotion(c *ui.Context, disableMotion bool) (opacity float32, offsetX float32, offsetY float32) {
	if disableMotion || a.onboarding.stepChangedAt.IsZero() {
		return 1, 0, 0
	}
	since := c.Now().Sub(a.onboarding.stepChangedAt).Seconds()
	const dur = 0.22
	if since < 0 || since >= dur {
		return 1, 0, 0
	}
	c.AnimationFrame()
	t := float32(since / dur)
	ease := motionEaseOut(t)
	if a.onboarding.stepDir != 0 {
		dist := float32(20)
		if a.useTouchUI(c) {
			dist = 28
		}
		return 0.65 + 0.35*ease, float32(a.onboarding.stepDir) * dist * (1 - ease), 0
	}
	return 0.72 + 0.28*ease, 0, 8.0 * (1 - ease)
}

type pixelFluidSpec struct {
	fillBackdrop       bool
	paneSeeded         bool
	surfaceHidden      bool
	hasTargetDrift     bool
	targetDrift        float32
	stepDriftOsc       bool
	disableMotionFlowT float64
	sanctuaryFloor     float32
	sanctuaryHX        float32
	sanctuaryHY        float32
	sanctuaryCYRatio   float32
	edgeFeatherMin     float32
	edgeFeatherMax     float32
	sparkEdgeMargin    float32
	pointerRadius      float32
	pointerBoost       float32
	aquarium           *screensaverAquarium
}

func (a *app) drawOnboardingFluid(pt *ui.Painter, box ui.Rect, dark bool, p uiPalette, disableMotion, surfaceHidden bool, step int) {
	sanctuaryFloor := float32(0.18)
	sanctuaryHX := min(box.W*0.30, float32(255))
	sanctuaryHY := min(box.H*0.18, float32(108))
	sanctuaryCYRatio := float32(0.44)
	if box.W < 600 || !a.isDesktopPlatform() {
		sanctuaryFloor = 0.04
		sanctuaryHX = max(box.W*0.46, float32(175))
		sanctuaryHY = max(box.H*0.24, float32(175))
		sanctuaryCYRatio = 0.46
	}
	if step != onboardStepWelcome {
		sanctuaryFloor = 0.24
		sanctuaryHX = min(box.W*0.32, float32(260))
		sanctuaryHY = min(box.H*0.28, float32(195))
		if box.W < 600 || !a.isDesktopPlatform() {
			sanctuaryFloor = 0.14
			sanctuaryHX = max(box.W*0.47, float32(180))
			sanctuaryHY = max(box.H*0.32, float32(240))
			sanctuaryCYRatio = 0.50
		}
	}
	a.drawPixelFluidCanvas(pt, box, dark, p, &a.onboarding.fluid, disableMotion, pixelFluidSpec{
		fillBackdrop:       true,
		surfaceHidden:      surfaceHidden,
		hasTargetDrift:     true,
		targetDrift:        float32(step) * 0.055,
		disableMotionFlowT: 4.2 + float64(step)*1.8,
		sanctuaryFloor:     sanctuaryFloor,
		sanctuaryHX:        sanctuaryHX,
		sanctuaryHY:        sanctuaryHY,
		sanctuaryCYRatio:   sanctuaryCYRatio,
		pointerRadius:      115,
		pointerBoost:       0.22,
	})
}

// drawEmptyProjectFluid paints the Step 1 pixel-matrix fluid atmosphere over the
// empty-project pane without filling a backdrop, preserving Glass translucency,
// Classic canvas colors, and split-pane active/inactive contrast.
func (a *app) drawEmptyProjectFluid(pt *ui.Painter, box ui.Rect, dark bool, p uiPalette, st *onboardingFluidState, disableMotion, surfaceHidden bool) {
	hx := min(box.W*0.30, float32(230))
	hy := min(box.H*0.18, float32(96))
	floor := float32(0.14)
	if box.W < 600 || !a.isDesktopPlatform() {
		hx = max(box.W*0.46, float32(170))
		hy = max(box.H*0.22, float32(140))
		floor = 0.06
	}
	a.drawPixelFluidCanvas(pt, box, dark, p, st, disableMotion, pixelFluidSpec{
		paneSeeded:         true,
		surfaceHidden:      surfaceHidden,
		disableMotionFlowT: 4.2,
		sanctuaryFloor:     floor,
		sanctuaryHX:        hx,
		sanctuaryHY:        hy,
		sanctuaryCYRatio:   0.44,
		edgeFeatherMin:     22,
		edgeFeatherMax:     52,
		sparkEdgeMargin:    26,
		pointerRadius:      115,
		pointerBoost:       0.22,
	})
}

func (a *app) drawPixelFluidCanvas(pt *ui.Painter, box ui.Rect, dark bool, p uiPalette, st *onboardingFluidState, disableMotion bool, spec pixelFluidSpec) {
	if box.W <= 4 || box.H <= 4 || st == nil {
		return
	}
	initOnboardingFluidLUT()

	// Dynamic cell size keeps crisp ~8.5-DIP square tiles on laptops and bounds ops on 5K displays.
	cell := max(float32(8.5), min(box.W/165, box.H/105))
	cols := int(math.Ceil(float64(box.W / cell)))
	rows := int(math.Ceil(float64(box.H / cell)))

	// 1. Optional backdrop surface fill (screensaver & onboarding cover underlying workspace).
	if spec.fillBackdrop {
		translucent := a.isDesktopPlatform() && a.material == 0 && !pt.Preferences().ReduceTransparency
		var bg ui.Color
		if dark {
			bg = p.Canvas.Mix(ui.RGB(0, 0, 0), 0.38)
			if translucent {
				bg = bg.Alpha(0.76)
			}
		} else {
			bg = p.Canvas
			if translucent {
				bg = bg.Alpha(0.72)
			}
		}
		pt.Fill(box, bg, 0)
	}

	now := pt.Now()
	if spec.paneSeeded {
		st.ensurePaneInit(a.onboarding.seedOverride, now)
	} else {
		st.ensureInit(a.onboarding.seedOverride, now)
	}
	if spec.aquarium != nil {
		spec.aquarium.ensureInit(a.onboarding.seedOverride, now, box.W, box.H)
	}
	st.lastBoxW = box.W
	st.lastBoxH = box.H

	var flowT float64
	var stepShift float32
	switch {
	case disableMotion:
		flowT = spec.disableMotionFlowT
		if spec.hasTargetDrift {
			st.stepDriftX = spec.targetDrift
			stepShift = st.stepDriftX
		}
		for i := range st.waves {
			st.waves[i].active = false
		}
		if spec.aquarium != nil {
			spec.aquarium.freeze(now)
		}
	case spec.surfaceHidden:
		// Pause frame scheduling while minimized or hidden so backgrounded windows
		// wake zero CPU/GPU timers and resume smoothly when visible again.
		st.lastTick = now
		flowT = st.flowTime
		if spec.aquarium != nil {
			spec.aquarium.pause(now)
		}
		switch {
		case spec.hasTargetDrift:
			stepShift = st.stepDriftX
		case spec.stepDriftOsc:
			stepShift = float32(math.Sin(flowT*0.055)) * 0.08
		}
	default:
		rawDt := now.Sub(st.lastTick).Seconds()
		st.lastTick = now
		// Leave flowTime unchanged when rawDt == 0 so repeated Frame() without Advance() stays deterministic.
		if rawDt > 0 {
			if rawDt > 0.25 {
				rawDt = 0.25
			}
			tempo := 1.0
			switch motionMode(a.motion) {
			case motionNatural:
				tempo = 0.86
			case motionOverdrive:
				tempo = 1.22
			}
			st.flowTime += rawDt * tempo
			if spec.hasTargetDrift {
				blend := float32(1.0 - math.Exp(-rawDt*4.5))
				st.stepDriftX += (spec.targetDrift - st.stepDriftX) * blend
			}
			if spec.aquarium != nil {
				spec.aquarium.advance(now, rawDt*tempo, box.W, box.H, st)
			}
		}
		flowT = st.flowTime
		switch {
		case spec.hasTargetDrift:
			stepShift = st.stepDriftX
		case spec.stepDriftOsc:
			stepShift = float32(math.Sin(flowT*0.055)) * 0.08
		}
		if st.hasRecentInteraction(now) {
			pt.AnimationFrame()
		} else {
			pt.After(50 * time.Millisecond)
		}
	}

	// Precompute color ramp anchors from the live palette Accent + Pixel accent triad.
	var cDeep, cMid, cWarm, cCore, cRose, cAmber ui.Color
	primary, cSecondary, cTertiary := pixelAccents(dark, p)
	warn := p.Warning
	if warn.A == 0 {
		warn = uiColors(dark).Warning
	}
	danger := p.Danger
	if danger.A == 0 {
		danger = uiColors(dark).Danger
	}
	if dark {
		cDeep = primary.Mix(p.Canvas.Mix(cSecondary, 0.16), 0.78)
		cMid = primary
		cWarm = primary.Mix(warn, 0.45).Mix(p.Text, 0.22)
		cCore = primary.Mix(p.Text, 0.78)
		cRose = primary.Mix(danger, 0.42)
		cAmber = primary.Mix(warn, 0.52)
	} else {
		cDeep = primary.Mix(p.Canvas, 0.62)
		cMid = primary
		cWarm = primary.Mix(warn, 0.22).Mix(p.Text, 0.18)
		cCore = primary.Mix(p.Text, 0.36)
		cRose = primary.Mix(danger, 0.35)
		cAmber = primary.Mix(warn, 0.42)
	}

	scaleRef := max(float32(520), min(box.W, box.H)) * 1.18
	t1 := float32(flowT * 0.024)
	t2 := float32(flowT * 0.038)
	advU := float32(flowT * 0.017)
	advV := float32(flowT * 0.008)

	useSanctuary := spec.sanctuaryFloor < 1
	sanctuaryCX := box.W * 0.50
	sanctuaryCY := box.H * spec.sanctuaryCYRatio
	featherEdges := spec.edgeFeatherMax > spec.edgeFeatherMin

	tileMax := max(float32(3.0), cell-1.35)
	tileMin := float32(2.2)

	pointerActive := !disableMotion && st.pointerOver

	pt.Clip(box, 0, func() {
		// 2. Architectural matrix lattice lines.
		gridCol := p.Border.Alpha(0.32)
		if dark {
			gridCol = p.Text.Alpha(0.032)
		}
		for r := 1; r < rows; r++ {
			y := box.Y + float32(r)*cell
			pt.Fill(ui.Rect{X: box.X, Y: y - 0.35, W: box.W, H: 0.7}, gridCol, 0)
		}
		for c := 1; c < cols; c++ {
			x := box.X + float32(c)*cell
			pt.Fill(ui.Rect{X: x - 0.35, Y: box.Y, W: 0.7, H: box.H}, gridCol, 0)
		}

		// HD-2D ambient optical nebula washes keeping the central sanctuary and feathered perimeter clear.
		nebSpan := min(box.W, box.H)
		if featherEdges {
			drawHD2DGlow(pt, box.X+box.W*(0.28+stepShift*0.35), box.Y+box.H*0.22, nebSpan*0.26, cSecondary, mapBoolFloat(dark, 0.11, 0.055))
			drawHD2DGlow(pt, box.X+box.W*(0.72-stepShift*0.25), box.Y+box.H*0.56, nebSpan*0.25, cTertiary, mapBoolFloat(dark, 0.10, 0.050))
		} else {
			drawHD2DGlow(pt, box.X+box.W*(goldenMinor+stepShift*0.35), box.Y+box.H*goldenThird, nebSpan*0.36, cSecondary, mapBoolFloat(dark, 0.14, 0.07))
			drawHD2DGlow(pt, box.X+box.W*(goldenInv-stepShift*0.28), box.Y+box.H*goldenInv, nebSpan*0.34, cTertiary, mapBoolFloat(dark, 0.13, 0.06))
		}

		// 3. Render domain-warped flowing pixel matrix tiles.
		for r := 0; r < rows; r++ {
			gy := float32(r)*cell + cell*0.5
			if gy > box.H {
				continue
			}
			ny := gy / box.H
			v := (gy-box.H*0.5)/scaleRef + 0.5

			for c := 0; c < cols; c++ {
				gx := float32(c)*cell + cell*0.5
				if gx > box.W {
					continue
				}
				nx := gx / box.W
				u := (gx-box.W*0.5)/scaleRef + 0.5

				// Asymmetric two-current composition framing upper-left canopy & lower-right billow.
				dx1 := (nx - (0.24 + stepShift*0.45)) / 0.45
				dy1 := (ny - 0.17) / 0.25
				e1 := 1.0 - onboardSmoothstep(0.14, 1.18, float32(math.Hypot(float64(dx1), float64(dy1))))

				dxB := (nx - (0.64 - stepShift*0.25)) / 0.34
				dyB := (ny - 0.15) / 0.22
				eBridge := (1.0 - onboardSmoothstep(0.10, 1.12, float32(math.Hypot(float64(dxB), float64(dyB))))) * 0.78

				dx2 := (nx - (0.83 - stepShift*0.35)) / 0.37
				dy2 := (ny - 0.59) / 0.32
				e2 := (1.0 - onboardSmoothstep(0.12, 1.18, float32(math.Hypot(float64(dx2), float64(dy2))))) * 1.04

				dx3 := (nx - 0.12) / 0.24
				dy3 := (ny - 0.80) / 0.22
				e3 := (1.0 - onboardSmoothstep(0.08, 1.10, float32(math.Hypot(float64(dx3), float64(dy3))))) * 0.42

				envelope := max(float32(0.20), max(e1, max(eBridge, max(e2, e3))))
				if envelope <= 0.05 {
					continue
				}

				// Two-stage domain-warped FBM + ridged crest filaments.
				wx := sampleOnboardLUT(&onboardFBMLUT, u*0.62+t1+stepShift, v*0.62-t1*0.6) - 0.5
				wy := sampleOnboardLUT(&onboardFBMLUT, u*0.62+0.37-t1*0.7, v*0.62+0.71+t1*0.8) - 0.5
				wu := u + wx*0.42 + advU
				wv := v + wy*0.42 - advV

				n1 := sampleOnboardLUT(&onboardFBMLUT, wu*0.85, wv*0.85)
				n2 := sampleOnboardLUT(&onboardNoiseLUT, wu*1.95-t2, wv*1.95+t2*0.7)
				ridge := 1.0 - float32(math.Abs(float64(n2*2.0-1.0)))
				ridge *= ridge
				cloud := n1*0.74 + ridge*0.26

				// Optional central sanctuary attenuation and perimeter feathering.
				attn := float32(1)
				if useSanctuary {
					ox := max(float32(0), float32(math.Abs(float64(gx-sanctuaryCX)))-spec.sanctuaryHX)
					oy := max(float32(0), float32(math.Abs(float64(gy-sanctuaryCY)))-spec.sanctuaryHY)
					sDist := float32(math.Hypot(float64(ox), float64(oy)))
					attn = spec.sanctuaryFloor + (1-spec.sanctuaryFloor)*onboardSmoothstep(0, 76, sDist)
				}
				if featherEdges {
					edgeDist := min(min(gx, box.W-gx), min(gy, box.H-gy))
					attn *= onboardSmoothstep(spec.edgeFeatherMin, spec.edgeFeatherMax, edgeDist)
				}
				if !a.isDesktopPlatform() {
					clearY := max(float32(88), a.viewport.SafeTop+44)
					attn *= 0.14 + 0.86*onboardSmoothstep(clearY-18, clearY+34, gy)
				}

				// Interactive pointer warmth & expanding wave surges.
				boost := float32(0)
				if pointerActive {
					pd := float32(math.Hypot(float64(gx-st.pointerX), float64(gy-st.pointerY)))
					if pd < spec.pointerRadius {
						boost += spec.pointerBoost * (1 - onboardSmoothstep(0, spec.pointerRadius, pd)) * attn
					}
				}
				if !disableMotion {
					for i := range st.waves {
						w := &st.waves[i]
						if !w.active {
							continue
						}
						age := now.Sub(w.startedAt).Seconds()
						if age < 0 || age > w.dur {
							continue
						}
						prog := float32(age / w.dur)
						ease := 1 - (1-prog)*(1-prog)*(1-prog)
						rad := 16 + w.maxR*ease
						wd := float32(math.Abs(float64(float32(math.Hypot(float64(gx-w.x), float64(gy-w.y))) - rad)))
						const band = float32(46)
						if wd < band {
							boost += (1 - prog) * (1 - wd/band) * w.strength * attn
						}
					}
				}

				density := clampCosmos(cloud*envelope*1.58-0.24+boost, 0, 1) * attn
				if density <= 0.08 {
					continue
				}

				// Shoreline cellular breakup into crisp scattered squares along cloud fringes.
				if density < 0.56 {
					keep := onboardSmoothstep(0.06, 0.56, density)
					if onboardCellHash(c, r) > keep*1.08+0.08 {
						continue
					}
				}

				tile := tileMin + (tileMax-tileMin)*onboardSmoothstep(0.08, 0.74, density)
				hueShift := clampCosmos((wx+wy)*0.9, -0.35, 0.35)

				var col ui.Color
				switch {
				case density < 0.34:
					col = cDeep.Mix(cMid, density/0.34)
				case density < 0.68:
					col = cMid.Mix(cWarm, (density-0.34)/0.34)
				default:
					col = cWarm.Mix(cCore, (density-0.68)/0.32)
				}
				if hueShift > 0 {
					col = col.Mix(cAmber, hueShift*0.45)
				} else if hueShift < 0 {
					col = col.Mix(cRose, -hueShift*0.25).Mix(cSecondary, -hueShift*0.42)
				}

				var alpha float32
				if dark {
					alpha = clampCosmos(0.24+0.74*onboardSmoothstep(0.08, 0.85, density), 0, 0.96)
				} else {
					alpha = clampCosmos(0.14+0.62*onboardSmoothstep(0.08, 0.85, density), 0, 0.76)
				}

				pt.Fill(ui.Rect{
					X: box.X + gx - tile*0.5,
					Y: box.Y + gy - tile*0.5,
					W: tile,
					H: tile,
				}, col.Alpha(alpha), 0)
			}
		}

		// 4. Crisp grid-snapped twinkling spark squares across voids & cloud fringes.
		for i := range st.sparks {
			sp := &st.sparks[i]
			gx, gy := snapCosmosGridCenter(sp.fx*box.W, sp.fy*box.H, cell)
			if gx < cell || gx > box.W-cell || gy < cell || gy > box.H-cell {
				continue
			}
			if spec.sparkEdgeMargin > 0 {
				edgeDist := min(min(gx, box.W-gx), min(gy, box.H-gy))
				if edgeDist < spec.sparkEdgeMargin {
					continue
				}
			}
			if useSanctuary {
				ox := max(float32(0), float32(math.Abs(float64(gx-sanctuaryCX)))-spec.sanctuaryHX*0.92)
				oy := max(float32(0), float32(math.Abs(float64(gy-sanctuaryCY)))-spec.sanctuaryHY*0.92)
				sDist := float32(math.Hypot(float64(ox), float64(oy)))
				if sDist < 22 {
					continue
				}
			}
			tw := float32(0.55)
			if !disableMotion {
				tw = 0.25 + 0.75*float32(0.5+0.5*math.Sin(flowT*sp.freq+sp.phase))
			}
			sz := clampCosmos(3.6*sp.sizeMul, 2.8, tileMax*0.68)
			var sparkCol ui.Color
			if dark {
				sparkCol = p.Text
				if sp.warm {
					sparkCol = primary.Mix(p.Text, 0.72)
				} else if i%2 == 0 {
					sparkCol = cTertiary
				}
				sparkCol = sparkCol.Alpha(clampCosmos(0.22+0.66*tw, 0, 0.90))
			} else {
				sparkCol = primary.Mix(p.Text, 0.22)
				if sp.warm {
					sparkCol = primary
				} else if i%2 == 0 {
					sparkCol = cTertiary
				}
				sparkCol = sparkCol.Alpha(clampCosmos(0.18+0.42*tw, 0, 0.62))
			}
			pt.Fill(ui.Rect{
				X: box.X + gx - sz*0.5,
				Y: box.Y + gy - sz*0.5,
				W: sz,
				H: sz,
			}, sparkCol, 0)
		}

		// 5. The screensaver's pixel fish swim above the fluid and its sparks.
		if spec.aquarium != nil {
			spec.aquarium.draw(pt, box, cell, dark, p, now, disableMotion)
		}
	})
}

func (a *app) onboardingTransitionLayer(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, h float32, bar ui.TitleBar, prog float32) {
	a.modalTransitionLayer(c, "onboarding-transition", prog, a.onboarding.open, func() {
		a.onboardingView(c, t, p, m, h, bar)
	})
}

func (a *app) onboardingView(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, barH float32, bar ui.TitleBar) {
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	disableMotion := a.agentMotionDisabled(c)
	darkTheme := t.Dark
	step := max(onboardStepWelcome, min(onboardStepReady, a.onboarding.step))
	a.onboarding.materialSeg = 1 - a.material

	vp := a.viewport
	if vp.WindowW == 0 {
		vp = a.updateViewportProfile(c)
	}
	surfaceHidden := a.isMainSurfaceHidden(c)
	rootRadius := m.WindowRadius
	root := ui.Column(c.Key("onboarding-root")).AlignItems(ui.Stretch).Clip()
	if !a.isDesktopPlatform() {
		rootRadius = 0
		root.Absolute().Top(0).Right(0).Bottom(0).Left(0)
	} else {
		root.Fill()
	}
	root.Radius(rootRadius)
	if !disableMotion {
		px, py, over := root.PointerPosition()
		a.onboarding.fluid.syncPointer(c.Now(), px, py, over)
		root.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
				a.onboarding.fluid.emitWave(ev.Time, ev.X, ev.Y, 220, 0.28, 0.78)
			}
			return false
		})
	}
	root.Draw(func(pt *ui.Painter, box ui.Rect) {
		a.drawOnboardingFluid(pt, box, darkTheme, p, disableMotion, surfaceHidden, step)
	})

	// Keyboard navigation across onboarding steps.
	c.OnShortcut(0, ui.KeyRight, func() {
		if a.onboarding.step < onboardStepReady {
			a.setOnboardingStep(a.onboarding.step+1, c.Now())
		}
	})
	c.OnShortcut(0, ui.KeyLeft, func() {
		if a.onboarding.step > onboardStepWelcome {
			a.setOnboardingStep(a.onboarding.step-1, c.Now())
		}
	})
	c.OnShortcut(0, ui.KeyEnter, func() {
		if a.onboarding.step < onboardStepReady {
			a.setOnboardingStep(a.onboarding.step+1, c.Now())
		} else {
			a.completeOnboarding()
		}
	})
	c.OnShortcut(0, ui.KeyEscape, func() {
		a.completeOnboarding()
	})

	leftInset := max(float32(bar.Left)+14, 92)
	if !a.isDesktopPlatform() || a.fullScreen || bar.Left == 0 {
		leftInset = 16
	}
	headerH := a.touchControlSize(c, max(barH, 44))
	rightInset := float32(14)
	if !a.isDesktopPlatform() || a.useTouchUI(c) {
		headerH = max(headerH, 54)
		rightInset = 16
	}
	winW, winH := vp.WindowW, vp.WindowH
	compactLayout := !a.isDesktopPlatform() || vp.UsableW < 960 || (winH > 0 && winH < 680)

	root.Children(func() {
		inner := ui.Column(c.Key("onboarding-inner")).Fill().AlignItems(ui.Stretch)
		if !a.isDesktopPlatform() {
			inner.Padding(vp.SafeTop, vp.SafeRight, max(vp.HWBottom, vp.SafeBottom), vp.SafeLeft)
		}
		inner.Children(func() {
			// Top bar: traffic-light clear drag region, slim step indicator, language selector & skip/close.
			topbar := ui.Row(c.Key("onboarding-topbar")).Height(headerH).Shrink(0).AlignItems(ui.Center).
				Padding(0, rightInset, 0, leftInset).Gap(10)
			if a.isDesktopPlatform() {
				topbar.DragWindow()
			}
			topbar.Children(func() {
				if a.isDesktopPlatform() && (winW == 0 || winW >= 680) {
					ui.Box(c).Width(96).Shrink(0)
				}
				dotJustify := ui.Center
				dotGap := float32(8)
				compactDots := !a.isDesktopPlatform() || (winW > 0 && winW < 680)
				if compactDots {
					dotJustify = ui.Start
					dotGap = 0
				}
				wrap := ui.Row(c.Key("onboarding-progress-wrap")).Grow(1).MinWidth(0).Justify(dotJustify).AlignItems(ui.Center).Gap(dotGap)
				pos := a.onboardingStepProgress(wrap, c)
				wrap.Children(func() {
					hitH := a.touchControlSize(c, 16)
					for i := 0; i < onboardStepCount; i++ {
						idx := i
						passed := idx < step
						weight := max(float32(0), 1-float32(math.Abs(float64(pos-float32(idx)))))
						pillW := 8 + 16*weight
						baseCol := p.Text.Alpha(0.22)
						if passed {
							baseCol = p.Accent.Alpha(0.55)
						}
						pillCol := baseCol.Mix(p.Accent, weight)
						dotW := max(pillW+6, a.touchControlSize(c, 14))
						if compactDots {
							dotW = pillW + 10
						}
						dot := ui.ButtonBase(c.Key("onboard-step-dot-" + strconv.Itoa(idx))).
							Width(dotW).Height(hitH).Center().
							Label(tx.OnboardingStepProgress(idx+1, onboardStepCount))
						dot.Children(func() {
							ui.Box(c).Size(pillW, 8).Radius(4).Background(pillCol)
						})
						dot.OnClick(func() {
							a.touchHapticSelection(c)
							a.setOnboardingStep(idx, c.Now())
						})
					}

					if winW == 0 || winW >= 680 {
						ui.Text(c, tx.OnboardingStepProgress(step+1, onboardStepCount)).
							FontSize(11.5).TextColor(tones.Secondary).SingleLine()
					}
				})

				ui.Row(c.Key("onboarding-top-actions")).Shrink(0).AlignItems(ui.Center).Gap(8).Children(func() {
					langSel := settingsSelect(c.Key("onboarding-language"), &a.prefs.Interface.Language, languageSelectOptions(tx)).
						MinWidth(min(132, max(92, vp.UsableW*0.30))).Label(tx.LanguageLabel()).OnChange(func() {
						a.setLanguage(a.prefs.Interface.Language)
					})
					if !a.isDesktopPlatform() || a.useTouchUI(c) {
						langSel.Height(34).Radius(17).Padding(0, 8, 0, 13)
					}

					skipLabel := tx.OnboardingSkip()
					if a.onboarding.replay {
						skipLabel = tx.OnboardingClose()
					}
					skipBtn := ui.ButtonBase(c.Key("onboarding-skip")).Height(a.touchControlSize(c, 26)).
						Center().Label(skipLabel)
					applyTouchPressScale(c, skipBtn, 0.94, disableMotion)
					if a.useTouchUI(c) {
						skipBtn.Children(func() {
							pill := ui.Row(c).Height(34).MinWidth(minTouchTarget).Padding(0, 14).Radius(17).Center()
							if skipBtn.Pressed() {
								pill.Background(p.Pressed).Border(0.75, t.Text.Alpha(.16))
							} else {
								pill.Background(p.SurfaceSubtle.Alpha(0.72)).Border(0.75, t.Text.Alpha(.12))
							}
							pill.Children(func() {
								ui.Text(c, skipLabel).FontSize(14).FontWeight(500).TextColor(tones.Secondary).SingleLine()
							})
						})
					} else {
						skipBtn.Padding(0, 10).Radius(8)
						if skipBtn.Pressed() {
							skipBtn.Background(p.Pressed)
						} else if touchHover(c, skipBtn) {
							skipBtn.Background(p.Hover)
						}
						skipBtn.Children(func() {
							ui.Text(c, skipLabel).FontSize(12.5).TextColor(tones.Secondary).SingleLine()
						})
					}
					skipBtn.OnClick(func() {
						a.touchHapticLight(c)
						a.completeOnboarding()
					})
				})
			})

			stageOpacity, stageOffsetX, stageOffsetY := a.onboardingStageMotion(c, disableMotion)
			renderStage := func() {
				stage := ui.Column(c.Key("onboard-stage")).FillWidth().AlignItems(ui.Center).
					Opacity(stageOpacity).Translate(stageOffsetX, stageOffsetY)
				stage.Children(func() {
					switch step {
					case onboardStepWelcome:
						a.renderOnboardingWelcomeStep(c, t, p, tones, tx, disableMotion, compactLayout)
					case onboardStepAppearance:
						a.renderOnboardingAppearanceStep(c, t, p, tones, tx, disableMotion, compactLayout)
					case onboardStepReady:
						a.renderOnboardingReadyStep(c, t, p, tones, tx, disableMotion, compactLayout)
					}
				})
			}

			bodyWrap := ui.Column(c.Key("onboarding-swipe-body")).Grow(1).FillWidth().MinHeight(0)
			if a.useTouchUI(c) {
				bodyWrap.Draggable(&a.onboardingSwipeOffset, ui.DraggableOptions{
					Axis:   ui.Horizontal,
					Bounds: &ui.Rect{X: -140, W: 280},
					Snap: func(pt ui.Point) ui.Point {
						if pt.X <= -56 && step < onboardStepReady {
							a.onboardingSwipeOffset = ui.Point{}
							a.setOnboardingStep(step+1, c.Now())
							a.touchHapticSelection(c)
						} else if pt.X >= 56 && step > onboardStepWelcome {
							a.onboardingSwipeOffset = ui.Point{}
							a.setOnboardingStep(step-1, c.Now())
							a.touchHapticSelection(c)
						}
						return ui.Point{}
					},
					Animation: a.gestureNavAnim(c),
				})
				bodyWrap.Translate(-bodyWrap.DragOffset().X*0.72, 0)
			} else {
				a.onboardingSwipeOffset = ui.Point{}
			}
			bodyWrap.Children(func() {
				if compactLayout {
					ui.Scroll(c.Key("onboarding-scroll")).Grow(1).FillWidth().MinHeight(0).Children(func() {
						col := ui.Column(c).FillWidth().Padding(8, 20, 20, 20).AlignItems(ui.Center)
						if !vp.IsShort() && vp.UsableH > headerH+240 {
							col.MinHeight(vp.UsableH - headerH).Children(func() {
								ui.Box(c).Grow(goldenMinor).MinHeight(8)
								renderStage()
								ui.Box(c).Grow(goldenInv).MinHeight(12)
							})
						} else {
							col.Children(renderStage)
						}
					})
				} else {
					ui.Column(c).Grow(1).FillWidth().MinHeight(0).Padding(13, 21, 29, 21).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Grow(goldenMinor).MinHeight(6)
						renderStage()
						ui.Box(c).Grow(goldenInv).MinHeight(8)
					})
				}
			})
		})
	})
}

func mapBoolFloat(cond bool, yes, no float32) float32 {
	if cond {
		return yes
	}
	return no
}

func (a *app) renderOnboardingWelcomeStep(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, disableMotion, compact bool) {
	badgeSize := float32(55)
	titleSize := float32(44)
	subSize := float32(15)
	gap := float32(13)
	if compact {
		badgeSize = 42
		titleSize = 34
		subSize = 13.5
		gap = 8
	}

	ui.Column(c.Key("onboard-welcome-body")).FillWidth().MaxWidth(610).AlignItems(ui.Center).Gap(gap).Children(func() {
		// Kong icon badge with HD-2D optical pixel halo and orbital pixel motes.
		heroBadge := ui.Box(c.Key("onboard-hero-badge")).Size(badgeSize+4, badgeSize+4).Radius(13).Center().
			Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.28))
		heroBadge.Draw(func(pt *ui.Painter, r ui.Rect) {
			primary, _, tertiary := pixelAccents(t.Dark, p)
			drawHD2DGlow(pt, r.X+r.W*0.44, r.Y+r.H*0.46, r.W*0.95, primary, mapBoolFloat(t.Dark, 0.30, 0.16))
			drawHD2DGlow(pt, r.X+r.W*0.64, r.Y+r.H*0.38, r.W*0.72, tertiary, mapBoolFloat(t.Dark, 0.24, 0.12))
			motes := [4]struct {
				dx, dy float32
				col    ui.Color
			}{
				{-6, 6, primary.Alpha(0.85)},
				{r.W + 3, 4, tertiary.Alpha(0.92)},
				{r.W + 4, r.H - 9, primary.Alpha(0.75)},
				{-5, r.H - 6, tertiary.Alpha(0.72)},
			}
			for _, m := range motes {
				pt.Fill(ui.Rect{X: r.X + m.dx, Y: r.Y + m.dy, W: 3, H: 3}, m.col, 0)
			}
		})
		heroBadge.Children(func() {
			ui.Image(c, a.currentAppIconBadge()).Size(badgeSize, badgeSize)
		})

		// Two-tone Hero Headline matching poster.png composition
		wordGap := float32(10)
		if strings.HasPrefix(a.effectiveLocale(c), "zh") {
			wordGap = 2
		}
		heroLabel := tx.OnboardingHeroPrefix() + " " + tx.OnboardingHeroBrand()
		ui.Row(c.Key("onboard-hero-title")).Wrap().Justify(ui.Center).AlignItems(ui.Center).Gap(wordGap).
			Role(ui.RoleHeading).Level(1).Label(heroLabel).Children(func() {
			ui.Text(c, tx.OnboardingHeroPrefix()).FontSize(titleSize).FontWeight(700).TextColor(p.Text).SingleLine()
			ui.Text(c, tx.OnboardingHeroBrand()).FontSize(titleSize).FontWeight(700).TextColor(p.Accent).SingleLine()
		})

		ui.Text(c, tx.OnboardingHeroSubtitle()).FontSize(subSize).TextColor(tones.Secondary).TextAlign(ui.Center)

		// Feature capability pills
		ui.Row(c.Key("onboard-hero-pills")).Wrap().Justify(ui.Center).AlignItems(ui.Center).Gap(8).Padding(2, 0).Children(func() {
			a.renderOnboardingPill(c, t, p, tones, agentSparkIcon, tx.OnboardingPillParallel())
			if a.isDesktopPlatform() {
				a.renderOnboardingPill(c, t, p, tones, layerTiled, tx.OnboardingPillSplits())
			}
			a.renderOnboardingPill(c, t, p, tones, tailnetIcon, tx.OnboardingPillRemote())
		})

		// Primary CTA button
		ui.Box(c).Padding(4, 0, 0, 0).Children(func() {
			a.renderOnboardingPrimaryCTA(c, p, "onboard-cta-start", tx.OnboardingGetStarted(), disableMotion, func() {
				a.setOnboardingStep(onboardStepAppearance, c.Now())
			})
		})
	})
}

func (a *app) renderOnboardingPill(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, icon iconRef, label string) {
	pill := ui.Row(c).Height(28).Padding(0, 12).Gap(6).AlignItems(ui.Center)
	a.applyPillSurface(pill, c, p, 14, false)
	pill.Children(func() {
		icon.standardView(c, p.Accent).Shrink(0)
		ui.Text(c, label).FontSize(12).TextColor(tones.Secondary).SingleLine()
	})
}

func (a *app) renderOnboardingCard(c *ui.Context, key string, t *ui.Theme, p uiPalette, compact bool, body func()) {
	bg := p.SurfaceRaised.Alpha(0.95)
	border := p.Border
	if t.Dark {
		bg = p.Pane.Alpha(0.92)
		border = p.BorderStrong.Alpha(0.78)
		if a.material == 0 {
			bg = ui.RGBA(26, 25, 24, 0.84)
		}
	} else if a.material == 0 {
		bg = ui.RGBA(252, 251, 248, 0.86)
	}
	padV := float32(21)
	gap := float32(13)
	if compact {
		padV = 13
		gap = 8
	}
	card := ui.Column(c.Key(key)).FillWidth().MaxWidth(520).Radius(13).
		Background(bg).Border(1, border).Padding(padV, 21).Gap(gap).
		Shadow(0, 14, 36, 0, ui.RGBA(0, 0, 0, 0.24))
	applyHD2DCrystalRim(card, t.Dark, c.Preferences().HighContrast, p, 13, 0.18)
	card.Children(body)
}

func (a *app) renderOnboardingAppearanceStep(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, disableMotion, compact bool) {
	f := &a.prefs.Interface
	vp := a.viewport
	if vp.WindowW == 0 {
		vp = a.updateViewportProfile(c)
	}
	narrowCard := vp.UsableW < 560
	previewH := float32(55)
	if compact {
		previewH = 34
	}
	a.renderOnboardingCard(c, "onboard-card-appearance", t, p, compact, func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, tx.OnboardingAppearanceTitle()).Role(ui.RoleHeading).Level(1).
				FontSize(22).FontWeight(600).TextColor(p.Text)
			ui.Text(c, tx.OnboardingAppearanceSubtitle()).FontSize(12.5).TextColor(tones.Secondary)
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Border)

		// 1. Color Scheme live picker
		ui.Column(c).FillWidth().Gap(7).Children(func() {
			ui.Text(c, tx.InterfaceColorScheme()).FontSize(12).FontWeight(600).TextColor(tones.Secondary)
			ui.Row(c).Gap(10).FillWidth().Children(func() {
				schemes := []struct{ key, label string }{
					{"onboard-scheme-0", tx.SchemeAuto()},
					{"onboard-scheme-1", tx.SchemeLight()},
					{"onboard-scheme-2", tx.SchemeDark()},
				}
				for i, opt := range schemes {
					idx := i
					a.appearanceChoice(c, p, opt.key, opt.label, f.Scheme == idx, func() {
						f.Scheme = idx
						a.preferencesChanged()
					}, func() {
						a.appearancePreview(c, idx, false)
					}, previewH)
				}
			})
		})

		// 2. Material Style (Classic vs Glass — macOS vibrancy only)
		if a.isDesktopPlatform() {
			matRow := ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Justify(ui.SpaceBetween)
			if vp.UsableW < 460 {
				matRow = ui.Column(c).FillWidth().Gap(6).AlignItems(ui.Start)
			}
			matRow.Children(func() {
				ui.Text(c, tx.InterfaceStyle()).FontSize(13).TextColor(p.Text)
				matSeg := a.segmented(c.Key("onboard-material"), &a.onboarding.materialSeg, tx.MaterialClassic(), tx.MaterialGlass()).
					Label(tx.InterfaceStyle()).OnChange(func() {
					a.material = 1 - a.onboarding.materialSeg
					a.preferencesChanged()
				})
				if vp.UsableW < 460 {
					matSeg.FillWidth()
				} else {
					matSeg.MinWidth(min(196, max(160, vp.UsableW-80)))
				}
			})
		}

		// 3. Animation Style (Snappy / Natural / Overdrive / Off)
		if narrowCard {
			ui.Column(c).FillWidth().Gap(7).Children(func() {
				ui.Text(c, tx.InterfaceAnimationStyle()).FontSize(13).TextColor(p.Text)
				ui.Row(c).FillWidth().Wrap().Gap(8).Children(func() {
					opts := []struct {
						seg   int
						label string
					}{
						{0, tx.MotionSnappy()},
						{1, tx.MotionNatural()},
						{2, tx.MotionOverdrive()},
						{3, tx.MotionOff()},
					}
					a.motionSeg = motionToSegmentIndex(motionMode(a.motion))
					for _, opt := range opts {
						seg := opt.seg
						active := a.motionSeg == seg
						btn := ui.ButtonBase(c.Key("onboard-motion-choice-"+strconv.Itoa(seg))).
							MinWidth(130).MinHeight(a.touchControlSize(c, 36)).Grow(1).Padding(0, 12).
							Radius(9).Center().Label(opt.label).AccessSelected(active)
						if active {
							btn.Background(p.AccentContainer).Border(1, p.Accent.Alpha(0.5))
						} else if btn.Pressed() {
							btn.Background(p.Pressed).Border(1, p.Border)
						} else {
							btn.Background(p.SurfaceSubtle).Border(1, p.Border)
						}
						applyTouchPressScale(c, btn, 0.96, disableMotion)
						txtCol := p.Text
						weight := 500
						if active {
							txtCol = p.AccentOnContainer
							weight = 600
						}
						btn.Children(func() {
							ui.Text(c, opt.label).FontSize(12.5).FontWeight(weight).TextColor(txtCol).SingleLine()
						})
						btn.OnClick(func() {
							a.touchHapticSelection(c)
							a.motionSeg = seg
							a.motion = int(segmentIndexToMotion(seg))
							a.preferencesChanged()
						})
					}
				})
			})
		} else {
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Text(c, tx.InterfaceAnimationStyle()).FontSize(13).TextColor(p.Text)
				a.motionSegmented(c, "onboard-motion", tx.InterfaceAnimationStyle(), 336)
			})
		}

		ui.Box(c).Height(1).FillWidth().Background(p.Border)

		ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			a.renderOnboardingSecondaryBtn(c, p, tones, "onboard-back-1", tx.OnboardingBack(), func() {
				a.setOnboardingStep(onboardStepWelcome, c.Now())
			})
			a.renderOnboardingPrimaryCTA(c, p, "onboard-next-1", tx.OnboardingContinue(), disableMotion, func() {
				a.setOnboardingStep(onboardStepReady, c.Now())
			})
		})
	})
}

func (a *app) renderOnboardingReadyStep(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, disableMotion, compact bool) {
	vp := a.viewport
	if vp.WindowW == 0 {
		vp = a.updateViewportProfile(c)
	}
	if !a.isDesktopPlatform() {
		hosts := a.remoteHostsSnapshot()
		connectedCount := len(hosts)
		if a.server.connected && connectedCount == 0 {
			connectedCount = 1
		}
		a.gw.mu.RLock()
		gwStore := a.gw.bootstrapStore
		a.gw.mu.RUnlock()
		if gwStore != nil {
			if n := len(gwStore.List()); n > connectedCount {
				connectedCount = n
			}
		}
		services := c.Services()
		a.renderOnboardingCard(c, "onboard-card-ready", t, p, compact, func() {
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, tx.OnboardingMobileReadyTitle()).Role(ui.RoleHeading).Level(1).
					FontSize(22).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.OnboardingMobileReadySubtitle()).FontSize(12.5).TextColor(tones.Secondary)
			})

			ui.Column(c).FillWidth().Radius(10).Background(p.SurfaceSubtle).Border(0.5, p.Border).
				Padding(12).Gap(8).Children(func() {
				statusLabel := tx.OnboardingMobileStatusNone()
				statusCol := p.Info
				if connectedCount > 0 {
					statusLabel = tx.OnboardingMobileStatusSaved(connectedCount)
					statusCol = p.Success
				}
				a.renderOnboardingStatusRow(c, p, statusCol, statusLabel, false, disableMotion)
				ui.Text(c, tx.OnboardingMobilePairHowTo()).FontSize(12).TextColor(tones.Secondary)
			})

			actionH := a.touchControlSize(c, 40)
			narrowBtn := vp.UsableW < 520
			ui.Row(c).FillWidth().Wrap().Gap(8).Children(func() {
				var scanBtn ui.Element
				if connectedCount == 0 {
					scanBtn = settingsPrimaryButton(c, "onboard-scan-qr", p, tx.RemoteScanQR()).MinHeight(actionH)
				} else {
					scanBtn = settingsButton(c, "onboard-scan-qr", p, tx.RemoteScanQR()).MinHeight(actionH)
				}
				pasteBtn := settingsButton(c, "onboard-paste-pair", p, tx.RemotePastePairing()).MinHeight(actionH)
				addBtn := settingsButton(c, "onboard-add-host", p, tx.RemoteAddHost()).MinHeight(actionH)
				if narrowBtn {
					scanBtn.FillWidth()
					pasteBtn.FillWidth()
					addBtn.FillWidth()
				}
				scanBtn.OnClick(a.openMobileQRScanner)
				pasteBtn.OnClick(func() { a.pairRemoteHostFromInput(services.ReadClipboard()) })
				addBtn.OnClick(a.openAddRemoteHostModal)
			})

			ui.Box(c).Height(1).FillWidth().Background(p.Border)

			ui.Row(c).FillWidth().Wrap().Gap(8).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
				a.renderOnboardingSecondaryBtn(c, p, tones, "onboard-back-2", tx.OnboardingBack(), func() {
					a.setOnboardingStep(onboardStepAppearance, c.Now())
				})
				if connectedCount == 0 {
					a.renderOnboardingSecondaryBtn(c, p, tones, "onboard-enter-kong", tx.OnboardingEnterKong(), a.completeOnboarding)
				} else {
					a.renderOnboardingPrimaryCTA(c, p, "onboard-enter-kong", tx.OnboardingEnterKong(), disableMotion, a.completeOnboarding)
				}
			})
		})
		return
	}
	a.renderOnboardingCard(c, "onboard-card-ready", t, p, compact, func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, tx.OnboardingReadyTitle()).Role(ui.RoleHeading).Level(1).
				FontSize(22).FontWeight(600).TextColor(p.Text)
			ui.Text(c, tx.OnboardingReadySubtitle()).FontSize(12.5).TextColor(tones.Secondary)
		})

		// 1. Environment status summary
		ui.Column(c).FillWidth().Radius(10).Background(p.SurfaceSubtle).Border(0.5, p.Border).
			Padding(10, 12).Gap(7).Children(func() {
			ui.Text(c, tx.OnboardingEnvHeading()).FontSize(11.5).FontWeight(600).TextColor(tones.Tertiary)

			agentLabel := tx.OnboardingCodexChecking()
			agentColor := tones.Tertiary
			if a.agent.daemonLoaded {
				switch {
				case a.agent.daemon.CodexPath == "":
					agentLabel = tx.OnboardingCodexMissing()
					agentColor = p.Warning
				case a.agent.daemon.Account.RequiresOpenaiAuth && !a.agent.daemon.Account.SignedIn:
					agentLabel = tx.OnboardingCodexAuthNeeded()
					agentColor = p.Warning
				default:
					agentLabel = tx.OnboardingCodexReady()
					agentColor = p.Success
				}
			}
			a.renderOnboardingStatusRow(c, p, agentColor, agentLabel, !a.agent.daemonLoaded, disableMotion)

			agyLabel := tx.OnboardingAgyOptional()
			agyColor := tones.Tertiary
			if a.agent.antigravityLoaded {
				switch {
				case !a.agent.antigravity.Installed:
					agyLabel = tx.OnboardingAgyOptional()
					agyColor = tones.Tertiary
				case !a.agent.antigravity.Account.SignedIn:
					agyLabel = tx.OnboardingAgyAuthNeeded()
					agyColor = p.Info
				default:
					agyLabel = tx.OnboardingAgyReady()
					agyColor = p.Success
				}
			}
			a.renderOnboardingStatusRow(c, p, agyColor, agyLabel, false, disableMotion)

			srvLabel := tx.OnboardingServerLocal()
			srvColor := p.Info
			if a.server.connected {
				srvLabel = tx.OnboardingServerConnected()
				srvColor = p.Success
			}
			a.renderOnboardingStatusRow(c, p, srvColor, srvLabel, false, disableMotion)
		})

		// 2. Project folder linking
		ui.Row(c).FillWidth().Wrap().Radius(10).Background(p.SurfaceSubtle).Border(0.5, p.Border).
			Padding(10, 12).Gap(10).AlignItems(ui.Center).Children(func() {
			agentFolderIcon.standardView(c, p.Accent).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.OnboardingProjectHeading()).FontSize(11.5).FontWeight(600).TextColor(tones.Tertiary)
				if len(a.agent.index.Projects) > 0 {
					proj, ok := a.agentFindProject(a.agent.selectedProjectID)
					if !ok {
						proj = a.agent.index.Projects[0]
					}
					ui.Text(c, a.projectDisplayName(tx, proj)).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
					if proj.RootPath != "" {
						ui.Text(c, displayHomePath(proj.RootPath)).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
					}
				} else {
					ui.Text(c, tx.OnboardingProjectEmpty()).FontSize(12.5).TextColor(tones.Secondary).SingleLine()
				}
			})
			btnLabel := tx.OnboardingProjectChoose()
			if len(a.agent.index.Projects) > 0 {
				btnLabel = tx.OnboardingProjectAddAnother()
			}
			a.renderOnboardingSecondaryBtn(c, p, tones, "onboard-choose-project", btnLabel, func() {
				a.agentOpenProjectPicker("")
			})
		})

		// 3. Key shortcuts strip
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.OnboardingShortcutsHeading()).FontSize(11.5).FontWeight(600).TextColor(tones.Tertiary)
			newChatKey := a.shortcutDisplayFor("session.new")
			if newChatKey == "" {
				newChatKey = platformCmdKeyText("⇧⌘N", "Ctrl+Shift+N")
			}
			paletteKey := a.shortcutDisplayFor("session.switch")
			if paletteKey == "" {
				paletteKey = platformCmdKeyText("⌘K", "Ctrl+K")
			}
			sidebarKey := a.shortcutDisplayFor("client.sidebar.toggle")
			if sidebarKey == "" {
				sidebarKey = platformCmdKeyText("⌘/", "Ctrl+/")
			}
			ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
				a.renderOnboardingShortcutChip(c, p, tones, tx.OnboardingShortcutNewChat(), newChatKey)
				a.renderOnboardingShortcutChip(c, p, tones, tx.OnboardingShortcutPalette(), paletteKey)
				a.renderOnboardingShortcutChip(c, p, tones, tx.OnboardingShortcutSidebar(), sidebarKey)
			})
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Border)

		ui.Row(c).FillWidth().Wrap().Gap(8).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			a.renderOnboardingSecondaryBtn(c, p, tones, "onboard-back-2", tx.OnboardingBack(), func() {
				a.setOnboardingStep(onboardStepAppearance, c.Now())
			})
			ui.Row(c).Gap(8).Wrap().Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if len(a.agent.index.Projects) == 0 {
					a.renderOnboardingSecondaryBtn(c, p, tones, "onboard-open-project-enter", tx.OnboardingOpenProjectAndStart(), a.chooseProjectAndEnterWorkspace)
				}
				a.renderOnboardingPrimaryCTA(c, p, "onboard-enter-kong", tx.OnboardingEnterKong(), disableMotion, a.completeOnboarding)
			})
		})
	})
}

func (a *app) chooseProjectAndEnterWorkspace() {
	targetBlockID := ""
	if wl := a.ensureLayout(); wl != nil {
		if win := wl.activeWindow(); win != nil {
			if blk := a.primaryChatBlockInWindow(win); blk != nil {
				targetBlockID = blk.ID
			}
		}
	}
	if a.onboarding.pickDirOverride != nil {
		chosen, ok := a.onboarding.pickDirOverride()
		chosen = strings.TrimSpace(chosen)
		if !ok || chosen == "" {
			return
		}
		a.agentAddProject(filepath.Base(chosen), chosen, targetBlockID)
		a.completeOnboarding()
		return
	}
	a.agentOpenProjectPickerWithDone(targetBlockID, a.completeOnboarding)
}

func (a *app) renderOnboardingStatusRow(c *ui.Context, p uiPalette, dotColor ui.Color, label string, busy, disableMotion bool) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		renderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), busy, disableMotion)
		ui.Text(c, label).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…")
	})
}

func (a *app) renderOnboardingShortcutChip(c *ui.Context, p uiPalette, tones agentTones, label, keys string) {
	ui.Row(c).Grow(1).MinWidth(120).Radius(8).Background(p.SurfaceSubtle).Border(0.5, p.Border).
		Padding(6, 9).Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		ui.Text(c, label).FontSize(11.5).TextColor(tones.Secondary).SingleLine()
		ui.Box(c).Padding(2, 6).Radius(5).Background(p.Hover).Border(0.5, p.BorderStrong).Children(func() {
			ui.Text(c, keys).FontSize(11).FontWeight(600).TextColor(p.Text).SingleLine()
		})
	})
}

func (a *app) renderOnboardingSecondaryBtn(c *ui.Context, p uiPalette, tones agentTones, key, label string, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Height(a.touchControlSize(c, 32)).Padding(0, 14).Radius(9).Center().Label(label).
		Border(0.5, p.BorderStrong)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if touchHover(c, btn) {
		btn.Background(p.Hover)
	} else {
		btn.Background(p.SurfaceSubtle)
	}
	applyTouchPressScale(c, btn, 0.96, a.agentMotionDisabled(c))
	btn.Children(func() {
		ui.Text(c, label).FontSize(13).TextColor(p.Text).SingleLine()
	})
	btn.OnClick(func() {
		a.touchHapticSelection(c)
		if onClick != nil {
			onClick()
		}
	})
}

func (a *app) renderOnboardingPrimaryCTA(c *ui.Context, p uiPalette, key, label string, disableMotion bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Height(a.touchControlSize(c, 36)).Padding(0, 20).Radius(10).Center().Gap(7).Label(label)
	switch {
	case btn.Pressed():
		btn.Background(p.Accent.Alpha(0.84))
	case touchHover(c, btn):
		btn.Background(p.Accent.Mix(ui.Hex("#ffffff"), 0.08))
	default:
		btn.Background(p.Accent)
	}
	applyTouchPressScale(c, btn, 0.96, disableMotion)
	btn.Children(func() {
		ui.Text(c, label).FontSize(13.5).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
		navForwardIcon.standardView(c, p.AccentOnSolid).Shrink(0)
	})
	btn.OnClick(func() {
		a.touchHapticMedium(c)
		if onClick != nil {
			onClick()
		}
	})
}
