package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/locales"
	"math"
	"strconv"
	"time"
)

type pixelFluidDrawCtx struct {
	box           ui.Rect
	cell          float32
	tileMin       float32
	tileMax       float32
	scaleRef      float32
	flowT         float64
	t1            float32
	t2            float32
	advU          float32
	advV          float32
	stepShift     float32
	sanctuaryCX   float32
	sanctuaryCY   float32
	cols          int
	rows          int
	dark          bool
	useSanctuary  bool
	featherEdges  bool
	pointerActive bool
	disableMotion bool
	spec          pixelFluidSpec
	p             kit.Palette
	cDeep         ui.Color
	cMid          ui.Color
	cWarm         ui.Color
	cCore         ui.Color
	cRose         ui.Color
	cAmber        ui.Color
	primary       ui.Color
	cSecondary    ui.Color
	cTertiary     ui.Color
	now           time.Time
}

func (a *app) stepPixelFluidTimeline(
	pt *ui.Painter,
	box ui.Rect,
	st *onboardingFluidState,
	disableMotion bool,
	spec pixelFluidSpec,
) (flowT float64, stepShift float32, now time.Time) {
	now = pt.Now()
	if spec.paneSeeded {
		st.ensurePaneInit(a.subsystems.onboarding.seedOverride, now)
	} else {
		st.ensureInit(a.subsystems.onboarding.seedOverride, now)
	}
	if spec.aquarium != nil {
		spec.aquarium.ensureInit(a.subsystems.onboarding.seedOverride, now, box.W, box.H)
	}
	st.lastBoxW = box.W
	st.lastBoxH = box.H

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
		if rawDt > 0 {
			if rawDt > 0.25 {
				rawDt = 0.25
			}
			tempo := 1.0
			switch kit.MotionMode(a.motion) {
			case kit.MotionNatural:
				tempo = 0.86
			case kit.MotionOverdrive:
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
	return flowT, stepShift, now
}

func paintPixelFluidLatticeAndGlows(pt *ui.Painter, d pixelFluidDrawCtx) {
	box, cell, p := d.box, d.cell, d.p
	gridCol := p.Border.Alpha(0.32)
	if d.dark {
		gridCol = p.Text.Alpha(0.032)
	}
	for r := 1; r < d.rows; r++ {
		y := box.Y + float32(r)*cell
		pt.Fill(ui.Rect{X: box.X, Y: y - 0.35, W: box.W, H: 0.7}, gridCol, 0)
	}
	for c := 1; c < d.cols; c++ {
		x := box.X + float32(c)*cell
		pt.Fill(ui.Rect{X: x - 0.35, Y: box.Y, W: 0.7, H: box.H}, gridCol, 0)
	}
	nebSpan := min(box.W, box.H)
	if d.featherEdges {
		kit.DrawHD2DGlow(pt, box.X+box.W*(0.28+d.stepShift*0.35), box.Y+box.H*0.22, nebSpan*0.26, d.cSecondary, mapBoolFloat(d.dark, 0.11, 0.055))
		kit.DrawHD2DGlow(pt, box.X+box.W*(0.72-d.stepShift*0.25), box.Y+box.H*0.56, nebSpan*0.25, d.cTertiary, mapBoolFloat(d.dark, 0.10, 0.050))
		return
	}
	kit.DrawHD2DGlow(pt, box.X+box.W*(kit.GoldenMinor+d.stepShift*0.35), box.Y+box.H*kit.GoldenThird, nebSpan*0.36, d.cSecondary, mapBoolFloat(d.dark, 0.14, 0.07))
	kit.DrawHD2DGlow(pt, box.X+box.W*(kit.GoldenInv-d.stepShift*0.28), box.Y+box.H*kit.GoldenInv, nebSpan*0.34, d.cTertiary, mapBoolFloat(d.dark, 0.13, 0.06))
}

func (a *app) paintPixelFluidTiles(pt *ui.Painter, st *onboardingFluidState, d pixelFluidDrawCtx) {
	box, cell, spec := d.box, d.cell, d.spec
	for r := 0; r < d.rows; r++ {
		gy := float32(r)*cell + cell*0.5
		if gy > box.H {
			continue
		}
		ny := gy / box.H
		v := (gy-box.H*0.5)/d.scaleRef + 0.5
		for c := 0; c < d.cols; c++ {
			gx := float32(c)*cell + cell*0.5
			if gx > box.W {
				continue
			}
			nx := gx / box.W
			u := (gx-box.W*0.5)/d.scaleRef + 0.5
			dx1, dy1 := (nx-(0.24+d.stepShift*0.45))/0.45, (ny-0.17)/0.25
			e1 := 1.0 - onboardSmoothstep(0.14, 1.18, float32(math.Hypot(float64(dx1), float64(dy1))))
			dxB, dyB := (nx-(0.64-d.stepShift*0.25))/0.34, (ny-0.15)/0.22
			eBridge := (1.0 - onboardSmoothstep(0.10, 1.12, float32(math.Hypot(float64(dxB), float64(dyB))))) * 0.78
			dx2, dy2 := (nx-(0.83-d.stepShift*0.35))/0.37, (ny-0.59)/0.32
			e2 := (1.0 - onboardSmoothstep(0.12, 1.18, float32(math.Hypot(float64(dx2), float64(dy2))))) * 1.04
			dx3, dy3 := (nx-0.12)/0.24, (ny-0.80)/0.22
			e3 := (1.0 - onboardSmoothstep(0.08, 1.10, float32(math.Hypot(float64(dx3), float64(dy3))))) * 0.42
			envelope := max(float32(0.20), max(e1, max(eBridge, max(e2, e3))))
			if envelope <= 0.05 {
				continue
			}
			wx := sampleOnboardLUT(&onboardFBMLUT, u*0.62+d.t1+d.stepShift, v*0.62-d.t1*0.6) - 0.5
			wy := sampleOnboardLUT(&onboardFBMLUT, u*0.62+0.37-d.t1*0.7, v*0.62+0.71+d.t1*0.8) - 0.5
			wu, wv := u+wx*0.42+d.advU, v+wy*0.42-d.advV
			n1 := sampleOnboardLUT(&onboardFBMLUT, wu*0.85, wv*0.85)
			n2 := sampleOnboardLUT(&onboardNoiseLUT, wu*1.95-d.t2, wv*1.95+d.t2*0.7)
			ridge := 1.0 - float32(math.Abs(float64(n2*2.0-1.0)))
			cloud := n1*0.74 + ridge*ridge*0.26
			attn := float32(1)
			if d.useSanctuary {
				ox := max(float32(0), float32(math.Abs(float64(gx-d.sanctuaryCX)))-spec.sanctuaryHX)
				oy := max(float32(0), float32(math.Abs(float64(gy-d.sanctuaryCY)))-spec.sanctuaryHY)
				attn = spec.sanctuaryFloor + (1-spec.sanctuaryFloor)*onboardSmoothstep(0, 76, float32(math.Hypot(float64(ox), float64(oy))))
			}
			if d.featherEdges {
				attn *= onboardSmoothstep(spec.edgeFeatherMin, spec.edgeFeatherMax, min(min(gx, box.W-gx), min(gy, box.H-gy)))
			}
			if !a.isDesktopPlatform() {
				clearY := max(float32(88), a.viewport.SafeTop+44)
				attn *= 0.14 + 0.86*onboardSmoothstep(clearY-18, clearY+34, gy)
			}
			boost := float32(0)
			if d.pointerActive {
				if pd := float32(math.Hypot(float64(gx-st.pointerX), float64(gy-st.pointerY))); pd < spec.pointerRadius {
					boost += spec.pointerBoost * (1 - onboardSmoothstep(0, spec.pointerRadius, pd)) * attn
				}
			}
			if !d.disableMotion {
				for i := range st.waves {
					w := &st.waves[i]
					if !w.active {
						continue
					}
					age := d.now.Sub(w.startedAt).Seconds()
					if age < 0 || age > w.dur {
						continue
					}
					prog := float32(age / w.dur)
					rad := 16 + w.maxR*(1-(1-prog)*(1-prog)*(1-prog))
					if wd := float32(math.Abs(float64(float32(math.Hypot(float64(gx-w.x), float64(gy-w.y))) - rad))); wd < 46 {
						boost += (1 - prog) * (1 - wd/46) * w.strength * attn
					}
				}
			}
			density := clampCosmos(cloud*envelope*1.58-0.24+boost, 0, 1) * attn
			if density <= 0.08 {
				continue
			}
			if density < 0.56 && onboardCellHash(c, r) > onboardSmoothstep(0.06, 0.56, density)*1.08+0.08 {
				continue
			}
			tile := d.tileMin + (d.tileMax-d.tileMin)*onboardSmoothstep(0.08, 0.74, density)
			hueShift := clampCosmos((wx+wy)*0.9, -0.35, 0.35)
			var col ui.Color
			switch {
			case density < 0.34:
				col = d.cDeep.Mix(d.cMid, density/0.34)
			case density < 0.68:
				col = d.cMid.Mix(d.cWarm, (density-0.34)/0.34)
			default:
				col = d.cWarm.Mix(d.cCore, (density-0.68)/0.32)
			}
			if hueShift > 0 {
				col = col.Mix(d.cAmber, hueShift*0.45)
			} else if hueShift < 0 {
				col = col.Mix(d.cRose, -hueShift*0.25).Mix(d.cSecondary, -hueShift*0.42)
			}
			alpha := clampCosmos(0.14+0.62*onboardSmoothstep(0.08, 0.85, density), 0, 0.76)
			if d.dark {
				alpha = clampCosmos(0.24+0.74*onboardSmoothstep(0.08, 0.85, density), 0, 0.96)
			}
			pt.Fill(ui.Rect{X: box.X + gx - tile*0.5, Y: box.Y + gy - tile*0.5, W: tile, H: tile}, col.Alpha(alpha), 0)
		}
	}
}

func paintPixelFluidSparks(pt *ui.Painter, st *onboardingFluidState, d pixelFluidDrawCtx) {
	box, cell, spec := d.box, d.cell, d.spec
	for i := range st.sparks {
		sp := &st.sparks[i]
		gx, gy := snapCosmosGridCenter(sp.fx*box.W, sp.fy*box.H, cell)
		if gx < cell || gx > box.W-cell || gy < cell || gy > box.H-cell {
			continue
		}
		if spec.sparkEdgeMargin > 0 && min(min(gx, box.W-gx), min(gy, box.H-gy)) < spec.sparkEdgeMargin {
			continue
		}
		if d.useSanctuary {
			ox := max(float32(0), float32(math.Abs(float64(gx-d.sanctuaryCX)))-spec.sanctuaryHX*0.92)
			oy := max(float32(0), float32(math.Abs(float64(gy-d.sanctuaryCY)))-spec.sanctuaryHY*0.92)
			if float32(math.Hypot(float64(ox), float64(oy))) < 22 {
				continue
			}
		}
		tw := float32(0.55)
		if !d.disableMotion {
			tw = 0.25 + 0.75*float32(0.5+0.5*math.Sin(d.flowT*sp.freq+sp.phase))
		}
		sz := clampCosmos(3.6*sp.sizeMul, 2.8, d.tileMax*0.68)
		var sparkCol ui.Color
		if d.dark {
			sparkCol = d.p.Text
			if sp.warm {
				sparkCol = d.primary.Mix(d.p.Text, 0.72)
			} else if i%2 == 0 {
				sparkCol = d.cTertiary
			}
			sparkCol = sparkCol.Alpha(clampCosmos(0.22+0.66*tw, 0, 0.90))
		} else {
			sparkCol = d.primary.Mix(d.p.Text, 0.22)
			if sp.warm {
				sparkCol = d.primary
			} else if i%2 == 0 {
				sparkCol = d.cTertiary
			}
			sparkCol = sparkCol.Alpha(clampCosmos(0.18+0.42*tw, 0, 0.62))
		}
		pt.Fill(ui.Rect{X: box.X + gx - sz*0.5, Y: box.Y + gy - sz*0.5, W: sz, H: sz}, sparkCol, 0)
	}
}

func (a *app) drawPixelFluidCanvas(pt *ui.Painter, box ui.Rect, dark bool, p kit.Palette, st *onboardingFluidState, disableMotion bool, spec pixelFluidSpec) {
	if box.W <= 4 || box.H <= 4 || st == nil {
		return
	}
	initOnboardingFluidLUT()
	cell := max(float32(8.5), min(box.W/165, box.H/105))
	cols := int(math.Ceil(float64(box.W / cell)))
	rows := int(math.Ceil(float64(box.H / cell)))
	if spec.fillBackdrop {
		translucent := a.isDesktopPlatform() && a.material == 0 && !pt.Preferences().ReduceTransparency
		bg := p.Canvas
		if dark {
			bg = p.Canvas.Mix(ui.RGB(0, 0, 0), 0.38)
			if translucent {
				bg = bg.Alpha(0.76)
			}
		} else if translucent {
			bg = bg.Alpha(0.72)
		}
		pt.Fill(box, bg, 0)
	}

	flowT, stepShift, now := a.stepPixelFluidTimeline(pt, box, st, disableMotion, spec)
	primary, cSecondary, cTertiary := kit.PixelAccents(dark, p)
	warn, danger := p.Warning, p.Danger
	if warn.A == 0 {
		warn = kit.Colors(dark).Warning
	}
	if danger.A == 0 {
		danger = kit.Colors(dark).Danger
	}
	var cDeep, cMid, cWarm, cCore, cRose, cAmber ui.Color
	if dark {
		cDeep = primary.Mix(p.Canvas.Mix(cSecondary, 0.16), 0.78)
		cMid, cWarm, cCore = primary, primary.Mix(warn, 0.45).Mix(p.Text, 0.22), primary.Mix(p.Text, 0.78)
		cRose, cAmber = primary.Mix(danger, 0.42), primary.Mix(warn, 0.52)
	} else {
		cDeep = primary.Mix(p.Canvas, 0.62)
		cMid, cWarm, cCore = primary, primary.Mix(warn, 0.22).Mix(p.Text, 0.18), primary.Mix(p.Text, 0.36)
		cRose, cAmber = primary.Mix(danger, 0.35), primary.Mix(warn, 0.42)
	}
	scaleRef := max(float32(520), min(box.W, box.H)) * 1.18
	d := pixelFluidDrawCtx{
		box: box, cell: cell, tileMin: 2.2, tileMax: max(float32(3.0), cell-1.35), scaleRef: scaleRef,
		flowT: flowT, t1: float32(flowT * 0.024), t2: float32(flowT * 0.038),
		advU: float32(flowT * 0.017), advV: float32(flowT * 0.008), stepShift: stepShift,
		sanctuaryCX: box.W * 0.50, sanctuaryCY: box.H * spec.sanctuaryCYRatio,
		cols: cols, rows: rows, dark: dark, useSanctuary: spec.sanctuaryFloor < 1,
		featherEdges:  spec.edgeFeatherMax > spec.edgeFeatherMin,
		pointerActive: !disableMotion && st.pointerOver, disableMotion: disableMotion,
		spec: spec, p: p, cDeep: cDeep, cMid: cMid, cWarm: cWarm, cCore: cCore,
		cRose: cRose, cAmber: cAmber, primary: primary, cSecondary: cSecondary, cTertiary: cTertiary, now: now,
	}
	pt.Clip(box, 0, func() {
		paintPixelFluidLatticeAndGlows(pt, d)
		a.paintPixelFluidTiles(pt, st, d)
		paintPixelFluidSparks(pt, st, d)
		if spec.aquarium != nil {
			spec.aquarium.draw(pt, box, cell, dark, p, now, disableMotion)
		}
	})
}

func (a *app) onboardingTransitionLayer(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, h float32, bar ui.TitleBar, prog float32) {
	a.modalTransitionLayer(c, "onboarding-transition", prog, a.subsystems.onboarding.open, func() {
		a.onboardingView(c, t, p, m, h, bar)
	})
}

type onboardingTopBarOpts struct {
	headerH       float32
	leftInset     float32
	rightInset    float32
	winW          float32
	usableW       float32
	step          int
	disableMotion bool
}

type onboardingBodyOpts struct {
	headerH       float32
	usableH       float32
	step          int
	isShort       bool
	compactLayout bool
	disableMotion bool
}

func (a *app) bindOnboardingShortcuts(c *ui.Context) {
	c.OnShortcut(0, ui.KeyRight, func() {
		if a.subsystems.onboarding.step < onboardStepReady {
			a.setOnboardingStep(a.subsystems.onboarding.step+1, c.Now())
		}
	})
	c.OnShortcut(0, ui.KeyLeft, func() {
		if a.subsystems.onboarding.step > onboardStepWelcome {
			a.setOnboardingStep(a.subsystems.onboarding.step-1, c.Now())
		}
	})
	c.OnShortcut(0, ui.KeyEnter, func() {
		if a.subsystems.onboarding.step < onboardStepReady {
			a.setOnboardingStep(a.subsystems.onboarding.step+1, c.Now())
		} else {
			a.completeOnboarding()
		}
	})
	c.OnShortcut(0, ui.KeyEscape, func() {
		a.completeOnboarding()
	})
}

func (a *app) renderOnboardingTopBar(c *ui.Context, t *ui.Theme, p kit.Palette, tones agentTones, tx locales.Messages, opts onboardingTopBarOpts) {
	topbar := ui.Row(c.Key("onboarding-topbar")).Height(opts.headerH).Shrink(0).AlignItems(ui.Center).
		Padding(0, opts.rightInset, 0, opts.leftInset).Gap(10)
	if a.isDesktopPlatform() {
		topbar.DragWindow()
	}
	topbar.Children(func() {
		if a.isDesktopPlatform() && (opts.winW == 0 || opts.winW >= 680) {
			ui.Box(c).Width(96).Shrink(0)
		}
		dotJustify, dotGap := ui.Center, float32(8)
		compactDots := !a.isDesktopPlatform() || (opts.winW > 0 && opts.winW < 680)
		if compactDots {
			dotJustify, dotGap = ui.Start, 0
		}
		wrap := ui.Row(c.Key("onboarding-progress-wrap")).Grow(1).MinWidth(0).Justify(dotJustify).AlignItems(ui.Center).Gap(dotGap)
		pos := a.onboardingStepProgress(wrap, c)
		wrap.Children(func() {
			hitH := a.touchControlSize(c, 16)
			for i := 0; i < onboardStepCount; i++ {
				idx := i
				weight := max(float32(0), 1-float32(math.Abs(float64(pos-float32(idx)))))
				pillW := 8 + 16*weight
				baseCol := p.Text.Alpha(0.22)
				if idx < opts.step {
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
				dot.Children(func() { ui.Box(c).Size(pillW, 8).Radius(4).Background(pillCol) })
				dot.OnClick(func() {
					a.touchHapticSelection(c)
					a.setOnboardingStep(idx, c.Now())
				})
			}
			if opts.winW == 0 || opts.winW >= 680 {
				ui.Text(c, tx.OnboardingStepProgress(opts.step+1, onboardStepCount)).
					FontSize(11.5).TextColor(tones.Secondary).SingleLine()
			}
		})

		ui.Row(c.Key("onboarding-top-actions")).Shrink(0).AlignItems(ui.Center).Gap(8).Children(func() {
			langSel := kit.SettingsSelect(c.Key("onboarding-language"), &a.prefs.Interface.Language, settingsui.LanguageSelectOptions(tx)).
				MinWidth(min(132, max(92, opts.usableW*0.30))).Label(tx.LanguageLabel()).OnChange(func() {
				a.setLanguage(a.prefs.Interface.Language)
			})
			if !a.isDesktopPlatform() || a.useTouchUI(c) {
				langSel.Height(34).Radius(17).Padding(0, 8, 0, 13)
			}

			skipLabel := tx.OnboardingSkip()
			if a.subsystems.onboarding.replay {
				skipLabel = tx.OnboardingClose()
			}
			skipBtn := ui.ButtonBase(c.Key("onboarding-skip")).Height(a.touchControlSize(c, 26)).Center().Label(skipLabel)
			kit.ApplyTouchPressScale(c, skipBtn, 0.94, opts.disableMotion)
			if a.useTouchUI(c) {
				skipBtn.Children(func() {
					pill := ui.Row(c).Height(34).MinWidth(kit.MinTouchTarget).Padding(0, 14).Radius(17).Center()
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
				} else if kit.TouchHover(c, skipBtn) {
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
}

func (a *app) renderOnboardingBodyStage(c *ui.Context, t *ui.Theme, p kit.Palette, tones agentTones, tx locales.Messages, opts onboardingBodyOpts) {
	stageOpacity, stageOffsetX, stageOffsetY := a.onboardingStageMotion(c, opts.disableMotion)
	renderStage := func() {
		stage := ui.Column(c.Key("onboard-stage")).FillWidth().AlignItems(ui.Center).
			Opacity(stageOpacity).Translate(stageOffsetX, stageOffsetY)
		stage.Children(func() {
			switch opts.step {
			case onboardStepWelcome:
				a.renderOnboardingWelcomeStep(c, t, p, tones, tx, opts.disableMotion, opts.compactLayout)
			case onboardStepAppearance:
				a.renderOnboardingAppearanceStep(c, t, p, tones, tx, opts.disableMotion, opts.compactLayout)
			case onboardStepReady:
				a.renderOnboardingReadyStep(c, t, p, tones, tx, opts.disableMotion, opts.compactLayout)
			}
		})
	}

	bodyWrap := ui.Column(c.Key("onboarding-swipe-body")).Grow(1).FillWidth().MinHeight(0)
	if a.useTouchUI(c) {
		bodyWrap.Draggable(&a.compactNavB.onboardingSwipeOffset, ui.DraggableOptions{
			Axis:   ui.Horizontal,
			Bounds: &ui.Rect{X: -140, W: 280},
			Snap: func(pt ui.Point) ui.Point {
				if pt.X <= -56 && opts.step < onboardStepReady {
					a.compactNavB.onboardingSwipeOffset = ui.Point{}
					a.setOnboardingStep(opts.step+1, c.Now())
					a.touchHapticSelection(c)
				} else if pt.X >= 56 && opts.step > onboardStepWelcome {
					a.compactNavB.onboardingSwipeOffset = ui.Point{}
					a.setOnboardingStep(opts.step-1, c.Now())
					a.touchHapticSelection(c)
				}
				return ui.Point{}
			},
			Animation: a.gestureNavAnim(c),
		})
		bodyWrap.Translate(-bodyWrap.DragOffset().X*0.72, 0)
	} else {
		a.compactNavB.onboardingSwipeOffset = ui.Point{}
	}
	bodyWrap.Children(func() {
		if opts.compactLayout {
			ui.Scroll(c.Key("onboarding-scroll")).Grow(1).FillWidth().MinHeight(0).Children(func() {
				col := ui.Column(c).FillWidth().Padding(8, 20, 20, 20).AlignItems(ui.Center)
				if !opts.isShort && opts.usableH > opts.headerH+240 {
					col.MinHeight(opts.usableH - opts.headerH).Children(func() {
						ui.Box(c).Grow(kit.GoldenMinor).MinHeight(8)
						renderStage()
						ui.Box(c).Grow(kit.GoldenInv).MinHeight(12)
					})
				} else {
					col.Children(renderStage)
				}
			})
		} else {
			ui.Column(c).Grow(1).FillWidth().MinHeight(0).Padding(13, 21, 29, 21).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(kit.GoldenMinor).MinHeight(6)
				renderStage()
				ui.Box(c).Grow(kit.GoldenInv).MinHeight(8)
			})
		}
	})
}

func (a *app) onboardingView(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barH float32, bar ui.TitleBar) {
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	disableMotion := a.agentMotionDisabled(c)
	darkTheme := t.Dark
	step := max(onboardStepWelcome, min(onboardStepReady, a.subsystems.onboarding.step))
	a.subsystems.onboarding.materialSeg = 1 - a.material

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
		a.subsystems.onboarding.fluid.syncPointer(c.Now(), px, py, over)
		root.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
				a.subsystems.onboarding.fluid.emitWave(ev.Time, ev.X, ev.Y, 220, 0.28, 0.78)
			}
			return false
		})
	}
	root.Draw(func(pt *ui.Painter, box ui.Rect) {
		a.drawOnboardingFluid(pt, box, darkTheme, p, disableMotion, surfaceHidden, step)
	})

	a.bindOnboardingShortcuts(c)

	leftInset := max(float32(bar.Left)+14, 92)
	if !a.isDesktopPlatform() || a.winLifecycle.fullScreen || bar.Left == 0 {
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
			a.renderOnboardingTopBar(c, t, p, tones, tx, onboardingTopBarOpts{
				headerH: headerH, leftInset: leftInset, rightInset: rightInset,
				winW: winW, usableW: vp.UsableW, step: step, disableMotion: disableMotion,
			})
			a.renderOnboardingBodyStage(c, t, p, tones, tx, onboardingBodyOpts{
				headerH: headerH, usableH: vp.UsableH, step: step,
				isShort: vp.IsShort(), compactLayout: compactLayout, disableMotion: disableMotion,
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
