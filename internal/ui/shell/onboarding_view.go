package shell

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// OnboardingProgress is how far the guide is in over the window, from 0 to 1.
func (ctrl *Controller) OnboardingProgress() *ui.Animated {
	return coverProgress(func() bool { return ctrl.Onboarding.Open })
}

// RenderOnboarding shows the guide over the window while it is open, as far in
// as progress tells.
func (ctrl *Controller) RenderOnboarding(frame OverlayFrame, progress func() float32) {
	cover("onboarding-transition", func() bool { return ctrl.Onboarding.Open }, progress, func() { ctrl.onboardingView(frame) })
}

// guide is the first-run guide as it shows.
type guide struct {
	*Controller
	frame   OverlayFrame
	p       kit.Palette
	tones   kit.AgentTones
	tx      locales.Messages
	desktop bool
	// touch says that its buttons are made for fingers.
	touch, still bool
	step         func() int
	vp           func() kit.ViewportProfile
}

// goTo shows a step of the guide.
func (g *guide) goTo(step int) { g.SetOnboardingStep(step, ui.Current().Now()) }

func (ctrl *Controller) onboardingView(frame OverlayFrame) {
	g := &guide{
		Controller: ctrl, frame: frame, p: frame.Palette, tx: ctrl.host.Tx(),
		tones:   kit.AgentChatTones(*ctrl.host.MaterialPtr(), frame.Theme, frame.Palette),
		desktop: ctrl.host.IsDesktopPlatform(), touch: kit.UsesTouchControls(), still: kit.MotionContextDisabled(),
		step: live.Of(func() int { return max(OnboardStepWelcome, min(OnboardStepReady, ctrl.Onboarding.Step)) }),
		vp:   live.Of(ctrl.host.Viewport),
	}
	root := ui.Column().Key("onboarding-root").Style(s.Position(s.Absolute), s.Insets(0), s.Overflow(s.Clip))
	if g.desktop {
		root.Style(s.Radius(live.Of(frame.Radius)))
	}
	g.fluid(root)
	g.keys()
	root.Children(func() {
		inner := ui.Column().Key("onboarding-inner").Style(s.Width(s.Fill), s.Height(s.Fill))
		if !g.desktop {
			inner.Style(s.Dynamic(func() s.Attr {
				vp := g.vp()
				return s.Padding(vp.SafeTop, vp.SafeRight, max(vp.HWBottom, vp.SafeBottom), vp.SafeLeft)
			}))
		}
		inner.Children(func() {
			g.topBar()
			g.body()
		})
	})
}

// fluid draws the pixels behind the guide, which make waves where it is pressed.
func (g *guide) fluid(root ui.Element) {
	c, pixels, env := ui.Current(), &g.Onboarding.Fluid, g.fluidEnv()
	if !g.still {
		root.OnPointerMove(func(x, y float32) {
			live.Quiet()
			pixels.SyncPointer(c.Now(), x, y, true)
		}).OnHover(func(in bool) {
			live.Quiet()
			if !in {
				pixels.SyncPointer(c.Now(), 0, 0, false)
			}
		}).ObserveInput(func(ev ui.InputEvent) {
			live.Quiet()
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
				pixels.EmitWave(c.Now(), ev.X, ev.Y, 220, 0.28, 0.78)
			}
		})
	}
	hidden := live.Of(g.host.IsMainSurfaceHidden)
	root.Draw(func(pt *ui.Painter, box ui.Rect) {
		kit.DrawPixelFluidCanvas(pt, box, g.frame.Theme.Dark, g.p, pixels, env, onboardingFluid(box, g.desktop, hidden(), g.step()))
	})
	ui.Watch(func() [2]int { return [2]int{g.step(), int(kit.BoolToFloat(hidden()))} }, func(_, _ [2]int) { root.Repaint() })
}

// keys goes through the guide with the arrow keys and Enter, and leaves it with
// Escape. In a text field the keys are the field's.
func (g *guide) keys() {
	key := func(key ui.Key, do func()) {
		ui.Shortcut(0, key, func() {
			if key == ui.KeyEscape || !ui.Current().FocusTakesText() {
				do()
			}
		})
	}
	next := func() { g.goTo(g.Onboarding.Step + 1) }
	key(ui.KeyRight, next)
	key(ui.KeyLeft, func() { g.goTo(g.Onboarding.Step - 1) })
	key(ui.KeyEnter, func() {
		if g.Onboarding.Step < OnboardStepReady {
			next()
		} else {
			g.CompleteOnboarding()
		}
	})
	key(ui.KeyEscape, g.CompleteOnboarding)
}

// roomy tells whether the window has room for what a narrow one leaves out.
func (g *guide) roomy() bool { return g.vp().WindowW >= 680 }

func (g *guide) headerH() float32 {
	h := kit.WorkspaceControlSize(max(g.frame.BarH(), 44))
	if !g.desktop || g.touch {
		h = max(h, 54)
	}
	return h
}

// topBar says how far the user is, and holds the language and the way out.
func (g *guide) topBar() {
	bar := ui.Row().Key("onboarding-topbar").Style(s.NoShrink(true), s.Gap(10), live.Style(func() s.Attr {
		left, right := float32(16), float32(14)
		if at := g.frame.TitleBar().Left; g.desktop && !g.host.MainWindowFullScreen() && at != 0 {
			left = max(at+14, 92)
		}
		if !g.desktop || g.touch {
			right = 16
		}
		return s.Of(s.Height(g.headerH()), s.Padding(0, right, 0, left))
	}))
	if g.desktop {
		bar.DragWindow()
	}
	roomy := live.Of(g.roomy)
	bar.Children(func() {
		if g.desktop {
			ui.Show(roomy, func() { ui.Box().Style(s.Width(96), s.NoShrink(true)) })
		}
		g.steps(roomy)
		ui.Row().Key("onboarding-top-actions").Style(s.NoShrink(true), s.Gap(8)).Children(func() {
			lang := kit.SettingsSelect(live.Field(func() *string { return &g.host.Prefs().Interface.Language }),
				func() []kit.SelectOption { return g.host.LanguageSelectOptions(g.tx) }).
				Label(g.tx.LanguageLabel()).
				Style(s.MinWidth(live.Of(func() float32 { return min(132, max(92, g.vp().UsableW*0.30)) }))).
				OnChange(func() { g.host.SetLanguage(g.host.Prefs().Interface.Language) })
			if !g.desktop || g.touch {
				lang.Style(s.Height(34), s.Radius(17), s.Padding(0, 8, 0, 13))
			}
			g.leaveButton()
		})
	})
}

// steps are the dots of the guide's steps, the one that shows as a bar.
func (g *guide) steps(roomy func() bool) {
	at := kit.Moving(func() float32 { return float32(g.step()) }, coverMotion(0.08), g.still)
	compact := func() bool { return !g.desktop || !roomy() }
	ui.Row().Key("onboarding-progress-wrap").Style(s.Grow(1), s.MinWidth(0), s.Justify(s.Center), s.Gap(8),
		s.When(live.Of(compact), s.Justify(s.Start), s.Gap(0))).Children(func() {
		for i := range OnboardStepCount {
			near := func() float32 { return max(0, 1-float32(math.Abs(float64(at.Get()-float32(i))))) }
			wide := func() float32 { return 8 + 16*near() }
			ui.ButtonBase().Style(s.Height(kit.WorkspaceControlSize(16)), s.Width(live.Of(func() float32 {
				if compact() {
					return wide() + 10
				}
				return max(wide()+6, kit.WorkspaceControlSize(14))
			}))).Label(g.tx.OnboardingStepProgress(i+1, OnboardStepCount)).Children(func() {
				ui.Box().Style(s.Height(8), s.Radius(4), s.Dynamic(func() s.Attr {
					rest := g.p.Text.Alpha(0.22)
					if i < g.step() {
						rest = g.p.Accent.Alpha(0.55)
					}
					return s.Of(s.Width(wide()), s.Background(rest.Mix(g.p.Accent, near())))
				}))
			}).OnClick(func() {
				kit.PlayTouchHapticSelection()
				g.goTo(i)
			})
		}
		ui.Show(roomy, func() {
			ui.Text(func() string { return g.tx.OnboardingStepProgress(g.step()+1, OnboardStepCount) }).
				Style(s.FontSize(kit.FontLabel), s.TextColor(g.tones.Secondary), s.SingleLine(true))
		})
	})
}

// leaveButton skips the guide, or closes it for a user who opened it again.
func (g *guide) leaveButton() {
	label := live.Of(func() string {
		if g.Onboarding.Replay {
			return g.tx.OnboardingClose()
		}
		return g.tx.OnboardingSkip()
	})
	btn := ui.ButtonBase().Key("onboarding-skip").Label(label).Style(s.Height(kit.WorkspaceControlSize(26))).OnClick(func() {
		kit.PlayTouchHapticLight()
		g.CompleteOnboarding()
	})
	kit.ApplyTouchPressScale(btn, 0.94, g.still)
	if !g.touch {
		btn.Style(s.Padding(0, 10), s.Radius(8), kit.Hovered(s.Background(g.p.Hover)), s.Pressed(s.Background(g.p.Pressed))).Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontBody), s.TextColor(g.tones.Secondary), s.SingleLine(true))
		})
		return
	}
	btn.Group().Children(func() {
		ink := g.frame.Theme.Text
		ui.Row().Style(s.Height(34), s.MinWidth(kit.MinTouchTarget), s.Padding(0, 14), s.Radius(17), s.Justify(s.Center),
			s.Background(g.p.SurfaceSubtle.Alpha(0.72)), s.BorderWidth(0.75), s.BorderColor(ink.Alpha(.12)),
			s.GroupPressed(s.Background(g.p.Pressed), s.BorderColor(ink.Alpha(.16)))).Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightMedium), s.TextColor(g.tones.Secondary), s.SingleLine(true))
		})
	})
}

// body is the step that shows, which a finger pulls to the next or the last one.
func (g *guide) body() {
	body := ui.Column().Key("onboarding-swipe-body").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
	if g.touch {
		body.Children(func() { g.swipes().Children(g.stage) })
		return
	}
	body.Children(g.stage)
}

// swipes is a box that fills the body and takes a finger sideways through the
// steps, following it only a little.
func (g *guide) swipes() ui.Element {
	const far, little = float32(56), float32(0.28)
	offset, shown := ui.NewSignal(ui.Point{}), ui.NewSignal(ui.Point{})
	anim := kit.MotionInstantDrag
	if !g.still {
		anim = kit.MotionNavPushAnimForMode(kit.MotionContextMode())
	}
	// The box that is dragged stands still for the eye: its content goes back most
	// of the way that it goes.
	drag := ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Draggable(offset, ui.DraggableOptions{
		Axis: s.Horizontal, Bounds: &ui.Rect{X: -140, W: 280}, Animation: anim, Shown: shown,
		Snap: func(at ui.Point) ui.Point {
			if step := g.Onboarding.Step; at.X <= -far && step < OnboardStepReady {
				kit.PlayTouchHapticSelection()
				g.goTo(step + 1)
			} else if at.X >= far && step > OnboardStepWelcome {
				kit.PlayTouchHapticSelection()
				g.goTo(step - 1)
			}
			return ui.Point{}
		},
	})
	var inner ui.Element
	drag.Children(func() {
		inner = ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.X(func() float32 { return shown.Get().X * (little - 1) }))
	})
	return inner
}

// stage places the step in the room there is.
func (g *guide) stage() {
	type room struct{ compact, low bool }
	live.From(func() room {
		vp := g.vp()
		return room{
			compact: !g.desktop || vp.UsableW < 960 || vp.WindowH < 680,
			low:     vp.IsShort() || vp.UsableH <= g.headerH()+240,
		}
	}, func(r room) {
		between := func(above, below float32) {
			ui.Box().Style(s.Grow(kit.GoldenMinor), s.MinHeight(above))
			g.shown(r.compact)
			ui.Box().Style(s.Grow(kit.GoldenInv), s.MinHeight(below))
		}
		if !r.compact {
			ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Padding(13, 21, 29, 21), s.Align(s.Center)).
				Children(func() { between(6, 8) })
			return
		}
		ui.ScrollView().Key("onboarding-scroll").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
			col := ui.Column().Style(s.Width(s.Fill), s.Padding(8, 20, 20, 20), s.Align(s.Center))
			if r.low {
				col.Children(func() { g.shown(r.compact) })
				return
			}
			col.Style(s.MinHeight(live.Of(func() float32 { return g.vp().UsableH - g.headerH() }))).Children(func() { between(8, 12) })
		})
	})
}

// shown is the step that shows, which comes in from the side it is on.
func (g *guide) shown(compact bool) {
	ui.DynamicOn(g.step, func(step int) {
		stage := ui.Column().Key("onboard-stage").Style(s.Width(s.Fill), s.Align(s.Center))
		if !g.still {
			from := kit.MapBoolFloat(g.touch, 28, 20)
			if g.Onboarding.back {
				from = -from
			}
			stage.Style(kit.ComesAndGoes(ui.Animation{Duration: onboardingStepTime, Ease: kit.MotionEaseOut}, -1), s.Enter(s.Opacity(0.65), s.X(from)))
		}
		stage.Children(func() {
			switch step {
			case OnboardStepWelcome:
				g.welcomeStep(compact)
			case OnboardStepAppearance:
				g.appearanceStep(compact)
			case OnboardStepReady:
				g.readyStep(compact)
			}
		})
	})
}
