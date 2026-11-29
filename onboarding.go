package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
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
	return a.backgrounded || a.winLifecycle.windowMinimized || c.WindowHidden()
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
	if a == nil || a.subsystems.launchOpts.Canary || a.subsystems.onboarding.open || a.subsystems.onboarding.promptChecked {
		return
	}
	a.subsystems.onboarding.promptChecked = true
	if a.shouldShowOnboardingOnLaunch(showByDefault) {
		a.startOnboarding(false)
	}
}

func (a *app) startOnboarding(replay bool) {
	a.closeQuickPalette()
	a.subsystems.screensaver.open = false
	a.subsystems.onboarding.open = true
	a.subsystems.onboarding.replay = replay
	step := onboardStepWelcome
	if raw := strings.TrimSpace(os.Getenv("KONG_ONBOARDING_STEP")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 && n < onboardStepCount {
			step = n
		}
	}
	a.subsystems.onboarding.step = step
	a.subsystems.onboarding.stepChangedAt = time.Time{}
	a.subsystems.onboarding.materialSeg = 1 - a.material
	a.refreshMain()
}

func (a *app) reopenOnboarding() {
	if a.winLifecycle.runtimeReady {
		a.openMainWindow()
	}
	a.startOnboarding(true)
}

func (a *app) setOnboardingStep(next int, now time.Time) {
	next = max(onboardStepWelcome, min(onboardStepReady, next))
	if next == a.subsystems.onboarding.step {
		return
	}
	if next > a.subsystems.onboarding.step {
		a.subsystems.onboarding.stepDir = 1
	} else {
		a.subsystems.onboarding.stepDir = -1
	}
	a.subsystems.onboarding.step = next
	a.subsystems.onboarding.stepChangedAt = now
	if w, h := a.subsystems.onboarding.fluid.lastBoxW, a.subsystems.onboarding.fluid.lastBoxH; w > 0 && h > 0 {
		a.subsystems.onboarding.fluid.emitWave(now, w*0.5, h*0.5, max(w, h)*0.55, 0.24, 0.85)
	}
	a.refreshMain()
}

func (a *app) applyLocalNodeOnboarding(nc kongproto.NodeConfig) {
	if a == nil || !a.isDesktopPlatform() {
		return
	}
	if nc.OnboardingCompleted {
		a.prefs.Interface.OnboardingCompleted = true
		a.subsystems.onboarding.promptChecked = true
		if a.subsystems.onboarding.open && !a.subsystems.onboarding.replay {
			a.subsystems.onboarding.open = false
		}
		return
	}
	if a.prefs.Interface.OnboardingCompleted {
		return
	}
	showOnboardingByDefault := runtime.GOOS != "darwin" || a.creation.CurrentBundleMeta().ReleaseBuild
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
	a.subsystems.onboarding.open = false
	a.subsystems.onboarding.promptChecked = true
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
	a.markVisibleActiveSessionRead()
	a.refreshMain()
	if a.winLifecycle.settingsWin != nil {
		a.winLifecycle.settingsWin.Invalidate()
	}
}

func (a *app) modalVisibilityProgress(root ui.Element, c *ui.Context, key string, open bool) float32 {
	target := kit.BoolToFloat(open)
	if a.agentMotionDisabled(c) {
		return root.Jump(key, target)
	}
	anim := ui.Animation{Duration: 220 * time.Millisecond, Ease: kit.MotionEaseOut}
	switch kit.MotionMode(a.motion) {
	case kit.MotionNatural:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.06, Precision: 0.001}}
	case kit.MotionOverdrive:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 195 * time.Millisecond, Bounce: 0.16, Precision: 0.001}}
	}
	return root.AnimateTo(key, target, anim)
}

func (a *app) onboardingVisibilityProgress(root ui.Element, c *ui.Context) float32 {
	return a.modalVisibilityProgress(root, c, "onboard-open", a.subsystems.onboarding.open)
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
	target := float32(a.subsystems.onboarding.step)
	if a.agentMotionDisabled(c) {
		return el.Jump("onboard-step-prog", target)
	}
	anim := ui.Animation{Duration: 220 * time.Millisecond, Ease: kit.MotionEaseOut}
	switch kit.MotionMode(a.motion) {
	case kit.MotionNatural:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.08, Precision: 0.001}}
	case kit.MotionOverdrive:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 195 * time.Millisecond, Bounce: 0.16, Precision: 0.001}}
	}
	return el.AnimateTo("onboard-step-prog", target, anim)
}

func (a *app) onboardingStageMotion(c *ui.Context, disableMotion bool) (opacity float32, offsetX float32, offsetY float32) {
	if disableMotion || a.subsystems.onboarding.stepChangedAt.IsZero() {
		return 1, 0, 0
	}
	since := c.Now().Sub(a.subsystems.onboarding.stepChangedAt).Seconds()
	const dur = 0.22
	if since < 0 || since >= dur {
		return 1, 0, 0
	}
	c.AnimationFrame()
	t := float32(since / dur)
	ease := kit.MotionEaseOut(t)
	if a.subsystems.onboarding.stepDir != 0 {
		dist := float32(20)
		if a.useTouchUI(c) {
			dist = 28
		}
		return 0.65 + 0.35*ease, float32(a.subsystems.onboarding.stepDir) * dist * (1 - ease), 0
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

func (a *app) drawOnboardingFluid(pt *ui.Painter, box ui.Rect, dark bool, p kit.Palette, disableMotion, surfaceHidden bool, step int) {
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
	a.drawPixelFluidCanvas(pt, box, dark, p, &a.subsystems.onboarding.fluid, disableMotion, pixelFluidSpec{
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
func (a *app) drawEmptyProjectFluid(pt *ui.Painter, box ui.Rect, dark bool, p kit.Palette, st *onboardingFluidState, disableMotion, surfaceHidden bool) {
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
