package main

import (
	"github.com/egoist/mygo/ui"
	"math"
	"strconv"
	"time"
)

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
		st.ensurePaneInit(a.subsystems.onboarding.seedOverride, now)
	} else {
		st.ensureInit(a.subsystems.onboarding.seedOverride, now)
	}
	if spec.aquarium != nil {
		spec.aquarium.ensureInit(a.subsystems.onboarding.seedOverride, now, box.W, box.H)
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
	a.modalTransitionLayer(c, "onboarding-transition", prog, a.subsystems.onboarding.open, func() {
		a.onboardingView(c, t, p, m, h, bar)
	})
}

func (a *app) onboardingView(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, barH float32, bar ui.TitleBar) {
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

	// Keyboard navigation across onboarding steps.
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
					if a.subsystems.onboarding.replay {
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
				bodyWrap.Draggable(&a.compactNavB.onboardingSwipeOffset, ui.DraggableOptions{
					Axis:   ui.Horizontal,
					Bounds: &ui.Rect{X: -140, W: 280},
					Snap: func(pt ui.Point) ui.Point {
						if pt.X <= -56 && step < onboardStepReady {
							a.compactNavB.onboardingSwipeOffset = ui.Point{}
							a.setOnboardingStep(step+1, c.Now())
							a.touchHapticSelection(c)
						} else if pt.X >= 56 && step > onboardStepWelcome {
							a.compactNavB.onboardingSwipeOffset = ui.Point{}
							a.setOnboardingStep(step-1, c.Now())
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
