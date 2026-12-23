package shell

import (
	"math"
	"strconv"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// OnboardingTransitionLayer renders the animated transition wrapper around onboarding.
func (ctrl *Controller) OnboardingTransitionLayer(c *ui.Context, frame OverlayFrame, prog float32) {
	ctrl.modalTransitionLayer(c, "onboarding-transition", prog, ctrl.Onboarding.Open, func() {
		ctrl.OnboardingView(c, frame)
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

func (ctrl *Controller) bindOnboardingShortcuts(c *ui.Context) {
	c.OnShortcut(0, ui.KeyRight, func() {
		if ctrl.Onboarding.Step < OnboardStepReady {
			ctrl.SetOnboardingStep(ctrl.Onboarding.Step+1, c.Now())
		}
	})
	c.OnShortcut(0, ui.KeyLeft, func() {
		if ctrl.Onboarding.Step > OnboardStepWelcome {
			ctrl.SetOnboardingStep(ctrl.Onboarding.Step-1, c.Now())
		}
	})
	c.OnShortcut(0, ui.KeyEnter, func() {
		if ctrl.Onboarding.Step < OnboardStepReady {
			ctrl.SetOnboardingStep(ctrl.Onboarding.Step+1, c.Now())
		} else {
			ctrl.CompleteOnboarding()
		}
	})
	c.OnShortcut(0, ui.KeyEscape, func() {
		ctrl.CompleteOnboarding()
	})
}

func (ctrl *Controller) renderOnboardingTopBar(c *ui.Context, frame OverlayFrame, tones kit.AgentTones, tx locales.Messages, opts onboardingTopBarOpts) {
	t, p := frame.Theme, frame.Palette
	desktop := ctrl.host.IsDesktopPlatform()
	topbar := ui.Row(c.Key("onboarding-topbar")).Height(opts.headerH).Shrink(0).AlignItems(ui.Center).
		Padding(0, opts.rightInset, 0, opts.leftInset).Gap(10)
	if desktop {
		topbar.DragWindow()
	}
	topbar.Children(func() {
		if desktop && (opts.winW == 0 || opts.winW >= 680) {
			ui.Box(c).Width(96).Shrink(0)
		}
		dotJustify, dotGap := ui.Center, float32(8)
		compactDots := !desktop || (opts.winW > 0 && opts.winW < 680)
		if compactDots {
			dotJustify, dotGap = ui.Start, 0
		}
		wrap := ui.Row(c.Key("onboarding-progress-wrap")).Grow(1).MinWidth(0).Justify(dotJustify).AlignItems(ui.Center).Gap(dotGap)
		pos := ctrl.onboardingStepProgress(wrap, c)
		wrap.Children(func() {
			hitH := ctrl.host.TouchControlSize(c, 16)
			for i := 0; i < OnboardStepCount; i++ {
				idx := i
				weight := max(float32(0), 1-float32(math.Abs(float64(pos-float32(idx)))))
				pillW := 8 + 16*weight
				baseCol := p.Text.Alpha(0.22)
				if idx < opts.step {
					baseCol = p.Accent.Alpha(0.55)
				}
				pillCol := baseCol.Mix(p.Accent, weight)
				dotW := max(pillW+6, ctrl.host.TouchControlSize(c, 14))
				if compactDots {
					dotW = pillW + 10
				}
				dot := ui.ButtonBase(c.Key("onboard-step-dot-" + strconv.Itoa(idx))).
					Width(dotW).Height(hitH).Center().
					Label(tx.OnboardingStepProgress(idx+1, OnboardStepCount))
				dot.Children(func() { ui.Box(c).Size(pillW, 8).Radius(4).Background(pillCol) })
				dot.OnClick(func() {
					ctrl.host.TouchHapticSelection(c)
					ctrl.SetOnboardingStep(idx, c.Now())
				})
			}
			if opts.winW == 0 || opts.winW >= 680 {
				ui.Text(c, tx.OnboardingStepProgress(opts.step+1, OnboardStepCount)).
					FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine()
			}
		})

		ui.Row(c.Key("onboarding-top-actions")).Shrink(0).AlignItems(ui.Center).Gap(8).Children(func() {
			pr := ctrl.host.Prefs()
			langSel := kit.SettingsSelect(c.Key("onboarding-language"), &pr.Interface.Language, ctrl.host.LanguageSelectOptions(tx)).
				MinWidth(min(132, max(92, opts.usableW*0.30))).Label(tx.LanguageLabel()).OnChange(func() {
				ctrl.host.SetLanguage(pr.Interface.Language)
			})
			if !desktop || ctrl.host.UseTouchUI(c) {
				langSel.Height(34).Radius(17).Padding(0, 8, 0, 13)
			}

			skipLabel := tx.OnboardingSkip()
			if ctrl.Onboarding.Replay {
				skipLabel = tx.OnboardingClose()
			}
			skipBtn := ui.ButtonBase(c.Key("onboarding-skip")).Height(ctrl.host.TouchControlSize(c, 26)).Center().Label(skipLabel)
			kit.ApplyTouchPressScale(c, skipBtn, 0.94, opts.disableMotion)
			if ctrl.host.UseTouchUI(c) {
				skipBtn.Children(func() {
					pill := ui.Row(c).Height(34).MinWidth(kit.MinTouchTarget).Padding(0, 14).Radius(17).Center()
					if skipBtn.Pressed() {
						pill.Background(p.Pressed).Border(0.75, t.Text.Alpha(.16))
					} else {
						pill.Background(p.SurfaceSubtle.Alpha(0.72)).Border(0.75, t.Text.Alpha(.12))
					}
					pill.Children(func() {
						ui.Text(c, skipLabel).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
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
					ui.Text(c, skipLabel).FontSize(kit.FontBody).TextColor(tones.Secondary).SingleLine()
				})
			}
			skipBtn.OnClick(func() {
				ctrl.host.TouchHapticLight(c)
				ctrl.CompleteOnboarding()
			})
		})
	})
}

func (ctrl *Controller) renderOnboardingBodyStage(c *ui.Context, frame OverlayFrame, tones kit.AgentTones, tx locales.Messages, opts onboardingBodyOpts) {
	stageOpacity, stageOffsetX, stageOffsetY := ctrl.onboardingStageMotion(c, opts.disableMotion)
	renderStage := func() {
		stage := ui.Column(c.Key("onboard-stage")).FillWidth().AlignItems(ui.Center).
			Opacity(stageOpacity).Translate(stageOffsetX, stageOffsetY)
		stage.Children(func() {
			switch opts.step {
			case OnboardStepWelcome:
				ctrl.renderOnboardingWelcomeStep(c, frame, tones, tx, opts.disableMotion, opts.compactLayout)
			case OnboardStepAppearance:
				ctrl.renderOnboardingAppearanceStep(c, frame, tones, tx, opts.disableMotion, opts.compactLayout)
			case OnboardStepReady:
				ctrl.renderOnboardingReadyStep(c, frame, tones, tx, opts.disableMotion, opts.compactLayout)
			}
		})
	}

	bodyWrap := ui.Column(c.Key("onboarding-swipe-body")).Grow(1).FillWidth().MinHeight(0)
	if ctrl.host.UseTouchUI(c) {
		bodyWrap.Draggable(&ctrl.Onboarding.SwipeOffset, ui.DraggableOptions{
			Axis:   ui.Horizontal,
			Bounds: &ui.Rect{X: -140, W: 280},
			Snap: func(pt ui.Point) ui.Point {
				if pt.X <= -56 && opts.step < OnboardStepReady {
					ctrl.Onboarding.SwipeOffset = ui.Point{}
					ctrl.SetOnboardingStep(opts.step+1, c.Now())
					ctrl.host.TouchHapticSelection(c)
				} else if pt.X >= 56 && opts.step > OnboardStepWelcome {
					ctrl.Onboarding.SwipeOffset = ui.Point{}
					ctrl.SetOnboardingStep(opts.step-1, c.Now())
					ctrl.host.TouchHapticSelection(c)
				}
				return ui.Point{}
			},
			Animation: ctrl.host.GestureNavAnim(c),
		})
		bodyWrap.Translate(-bodyWrap.DragOffset().X*0.72, 0)
	} else {
		ctrl.Onboarding.SwipeOffset = ui.Point{}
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

// OnboardingView renders the full-window multi-step onboarding overlay.
func (ctrl *Controller) OnboardingView(c *ui.Context, frame OverlayFrame) {
	t, p, m, barH, bar := frame.Theme, frame.Palette, frame.Metrics, frame.BarH, frame.TitleBar
	tx := ctrl.host.Messages(c)
	tones := kit.AgentChatTones(*ctrl.host.MaterialPtr(), t, p)
	disableMotion := ctrl.host.MotionDisabled(c)
	darkTheme := t.Dark
	step := max(OnboardStepWelcome, min(OnboardStepReady, ctrl.Onboarding.Step))
	ctrl.Onboarding.materialSeg = 1 - *ctrl.host.MaterialPtr()

	vp := ctrl.host.Viewport()
	if vp.WindowW == 0 {
		vp = ctrl.host.UpdateViewportProfile(c)
	}
	desktop := ctrl.host.IsDesktopPlatform()
	surfaceHidden := ctrl.host.IsMainSurfaceHidden(c)
	rootRadius := m.WindowRadius
	root := ui.Column(c.Key("onboarding-root")).AlignItems(ui.Stretch).Clip()
	if !desktop {
		rootRadius = 0
		root.Absolute().Top(0).Right(0).Bottom(0).Left(0)
	} else {
		root.Fill()
	}
	root.Radius(rootRadius)
	if !disableMotion {
		px, py, over := root.PointerPosition()
		ctrl.Onboarding.Fluid.SyncPointer(c.Now(), px, py, over)
		root.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
				ctrl.Onboarding.Fluid.EmitWave(ev.Time, ev.X, ev.Y, 220, 0.28, 0.78)
			}
			return false
		})
	}
	root.Draw(func(pt *ui.Painter, box ui.Rect) {
		ctrl.drawOnboardingFluid(pt, box, darkTheme, p, disableMotion, surfaceHidden, step)
	})

	ctrl.bindOnboardingShortcuts(c)

	leftInset := max(float32(bar.Left)+14, 92)
	if !desktop || ctrl.host.MainWindowFullScreen() || bar.Left == 0 {
		leftInset = 16
	}
	headerH := ctrl.host.TouchControlSize(c, max(barH, 44))
	rightInset := float32(14)
	if !desktop || ctrl.host.UseTouchUI(c) {
		headerH = max(headerH, 54)
		rightInset = 16
	}
	winW, winH := vp.WindowW, vp.WindowH
	compactLayout := !desktop || vp.UsableW < 960 || (winH > 0 && winH < 680)

	root.Children(func() {
		inner := ui.Column(c.Key("onboarding-inner")).Fill().AlignItems(ui.Stretch)
		if !desktop {
			inner.Padding(vp.SafeTop, vp.SafeRight, max(vp.HWBottom, vp.SafeBottom), vp.SafeLeft)
		}
		inner.Children(func() {
			ctrl.renderOnboardingTopBar(c, frame, tones, tx, onboardingTopBarOpts{
				headerH: headerH, leftInset: leftInset, rightInset: rightInset,
				winW: winW, usableW: vp.UsableW, step: step, disableMotion: disableMotion,
			})
			ctrl.renderOnboardingBodyStage(c, frame, tones, tx, onboardingBodyOpts{
				headerH: headerH, usableH: vp.UsableH, step: step,
				isShort: vp.IsShort(), compactLayout: compactLayout, disableMotion: disableMotion,
			})
		})
	})
}
