package shell

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/cosmos"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// ScreensaverState is whether the screensaver shows, and its aquarium.
type ScreensaverState struct {
	Open     bool
	OpenedAt time.Time
	// running is how many chats worked when it last looked, and completed says
	// that the last of them ended while it showed.
	running   int
	completed bool
	// waveAt and waveX, waveY are when and where the pointer last made a wave.
	waveAt        time.Time
	waveX, waveY  float32
	Fluid         kit.PixelFluidState
	Aquarium      cosmos.Aquarium
	ClockOverride string
}

// screensaverPressGuard is how long after it came by itself the screensaver
// takes a press for one meant for what was there.
const screensaverPressGuard = 150 * time.Millisecond

// ScreensaverIdleDuration maps the configured idle preset string to its duration.
func ScreensaverIdleDuration(raw string) time.Duration {
	switch prefs.NormalizeScreensaverIdle(raw) {
	case "5m":
		return 5 * time.Minute
	case "10m":
		return 10 * time.Minute
	case "15m":
		return 15 * time.Minute
	case "30m":
		return 30 * time.Minute
	default:
		return 0
	}
}

// StartScreensaver brings the main window forward if ready and opens the screensaver.
func (ctrl *Controller) StartScreensaver() {
	if ctrl.host.RuntimeReady() {
		ctrl.host.OpenMainWindow()
	}
	ctrl.startScreensaverAt(time.Time{})
}

func (ctrl *Controller) startScreensaverAt(now time.Time) {
	if ctrl.Onboarding.Open {
		return
	}
	ctrl.host.CloseQuickPalette()
	st := &ctrl.Screensaver
	st.Open, st.OpenedAt = true, now
	st.running, st.completed = ctrl.host.ScreensaverSessionSummary().RunningCount, false
	st.waveAt = time.Time{}
	ctrl.host.SyncScreensaverMenus(true)
	ctrl.host.RefreshMain()
}

// StopScreensaver closes the screensaver overlay and restores normal input routing.
func (ctrl *Controller) StopScreensaver() {
	if !ctrl.Screensaver.Open {
		return
	}
	ctrl.Screensaver.Open = false
	ctrl.host.SyncScreensaverMenus(false)
	ctrl.host.MarkVisibleActiveSessionRead()
	ctrl.host.RefreshMain()
}

// ToggleScreensaver opens or closes the screensaver overlay.
func (ctrl *Controller) ToggleScreensaver() {
	if ctrl.Screensaver.Open {
		ctrl.StopScreensaver()
		return
	}
	ctrl.StartScreensaver()
}

// FollowIdle starts the screensaver once nobody used the window for as long as
// the user chose. It belongs in the view of the main window.
func (ctrl *Controller) FollowIdle() {
	c := ui.Current()
	var since time.Time // when it began to count, or the last input after that
	live.Sync(func() {
		most := ScreensaverIdleDuration(ctrl.host.Prefs().Interface.ScreensaverIdle)
		if most <= 0 || ctrl.Onboarding.Open || ctrl.Screensaver.Open || ctrl.host.IsBackgrounded() {
			since = time.Time{}
			return
		}
		now := c.Now()
		if since.IsZero() {
			since = now
		}
		if in := c.LastInput(); in.After(since) {
			since = in
		}
		if left := most - now.Sub(since); left > 0 {
			live.Again(left)
			return
		}
		c.Post(func() {
			if !ctrl.Screensaver.Open {
				ctrl.startScreensaverAt(c.Now())
			}
		})
	})
}

// ScreensaverProgress is how far the screensaver is in over the window, from 0
// to 1.
func (ctrl *Controller) ScreensaverProgress() *ui.Animated {
	return coverProgress(func() bool { return ctrl.Screensaver.Open })
}

// RenderScreensaver shows the screensaver over the window while it is open, as
// far in as progress tells.
func (ctrl *Controller) RenderScreensaver(frame OverlayFrame, progress func() float32) {
	cover("screensaver-transition", func() bool { return ctrl.Screensaver.Open }, progress, func() { ctrl.screensaverView(frame) })
}

// tank is the screensaver as it shows: an aquarium, with the time and what the
// agents do in its corner.
type tank struct {
	*Controller
	st           *ScreensaverState
	p            kit.Palette
	tones        kit.AgentTones
	tx           locales.Messages
	desktop      bool
	touch, still bool
	hidden       func() bool
}

func (ctrl *Controller) screensaverView(frame OverlayFrame) {
	t := &tank{
		Controller: ctrl, st: &ctrl.Screensaver, p: frame.Palette, tx: ctrl.host.Tx(),
		tones:   kit.AgentChatTones(*ctrl.host.MaterialPtr(), frame.Theme, frame.Palette),
		desktop: ctrl.host.IsDesktopPlatform(), touch: kit.UsesTouchControls(), still: kit.MotionContextDisabled(),
		hidden: live.Of(ctrl.host.IsMainSurfaceHidden),
	}
	radius := live.Just[float32](0)
	if t.desktop {
		radius = live.Of(frame.Radius)
	}
	layer := ui.Box().Key("screensaver-layer").Style(s.Position(s.Absolute), s.Insets(0), s.Overflow(s.Clip), s.Radius(radius))
	layer.Children(func() {
		water := t.water(frame.Theme.Dark, radius)
		layer.OnKey(func(k ui.KeyEvent) bool { return t.key(k, water.Focused()) })
		if t.touch {
			t.pullUp(water, layer)
		}
		if t.desktop {
			// The window is moved by its top, beside its buttons.
			bar := ui.Box().Key("screensaver-dragbar").Style(s.Position(s.Absolute), s.Top(0), s.Right(0), live.Style(func() s.Attr {
				buttons, winW := frame.TitleBar().Left, ctrl.host.Viewport().WindowW
				left := max(ctrl.host.EffectiveSidebarWidth(winW)+12, buttons+92)
				if winW < 520 {
					left = max(buttons+14, 92)
				}
				return s.Of(s.Left(left), s.Height(max(frame.BarH(), 36)))
			}))
			bar.DragWindow().IgnoreInput(live.Of(ctrl.host.MainWindowFullScreen))
		}
		t.hud()
	})
}

// water is the aquarium, which has the focus while the screensaver is open, so
// that no key reaches what is behind it.
func (t *tank) water(dark bool, radius func() float32) ui.Element {
	c, env := ui.Current(), t.fluidEnv()
	water := ui.ButtonBase().Key("screensaver-root").Label(t.tx.ScreensaverDismissHint()).AutoFocus().FocusRing(false).
		Style(s.Position(s.Absolute), s.Insets(0), s.Radius(radius), s.Overflow(s.Clip))
	ui.Watch(live.Of(func() bool { return t.st.Open && !water.Focused() }), func(lost, _ bool) {
		if lost {
			water.Focus()
		}
	})
	water.OnPointerMove(func(x, y float32) {
		live.Quiet()
		t.pointerMoved(c.Now(), x, y)
	}).OnHover(func(in bool) {
		live.Quiet()
		if !in {
			t.st.Fluid.SyncPointer(c.Now(), 0, 0, false)
		}
	}).ObserveInput(func(ev ui.InputEvent) {
		live.Quiet()
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
			t.pressed(c.Now(), ev.X, ev.Y)
		}
	})
	water.Draw(func(pt *ui.Painter, box ui.Rect) {
		kit.DrawPixelFluidCanvas(pt, box, dark, t.p, &t.st.Fluid, env, kit.PixelFluidSpec{
			FillBackdrop:       true,
			PaneSeeded:         t.Onboarding.SeedOverride != 0,
			SurfaceHidden:      t.hidden(),
			StepDriftOsc:       true,
			DisableMotionFlowT: 4.2,
			SanctuaryFloor:     1.0,
			SparkEdgeMargin:    12,
			PointerRadius:      130,
			PointerBoost:       0.24,
			Aquarium:           &t.st.Aquarium,
		})
	})
	ui.Watch(t.hidden, func(_, _ bool) { water.Repaint() })
	live.Sync(func() { t.followChats(c.Now()) })
	return water
}

// pointerMoved has the pointer stir the water, with a wave now and then.
func (t *tank) pointerMoved(now time.Time, x, y float32) {
	st := t.st
	st.Fluid.SyncPointer(now, x, y, true)
	far := math.Hypot(float64(x-st.waveX), float64(y-st.waveY))
	if t.still || !st.waveAt.IsZero() && (far < 26 || now.Sub(st.waveAt) < 95*time.Millisecond) {
		return
	}
	st.Fluid.EmitWave(now, x, y, 190, 0.20, 0.72)
	st.waveAt, st.waveX, st.waveY = now, x, y
}

// pressed feeds the fish. A press does not close the screensaver: only Escape,
// its shortcut and its button do.
func (t *tank) pressed(now time.Time, x, y float32) {
	if t.still || !t.st.OpenedAt.IsZero() && now.Sub(t.st.OpenedAt) < screensaverPressGuard {
		return
	}
	t.st.Aquarium.Feed(now, x, y)
	t.st.Fluid.EmitWave(now, x, y, 230, 0.26, 0.85)
}

// key takes every key, but for those that work the buttons over the water.
func (t *tank) key(k ui.KeyEvent, water bool) bool {
	is := func(id string) bool {
		mods, key, ok := t.host.ShortcutBindingFor(id)
		return ok && k.Mods == mods && k.Key == key
	}
	switch {
	case k.Mods == 0 && k.Key == ui.KeyEscape, is("client.screensaver"):
		t.StopScreensaver()
	case is("client.window.fullscreen.toggle"):
		t.host.ToggleMainWindowFullScreen()
	case !water && (k.Key == ui.KeyEnter || k.Key == ui.KeySpace):
		return false
	}
	return true
}

// followChats has the water ripple as the last chat that worked ends.
func (t *tank) followChats(now time.Time) {
	st, sum := t.st, t.host.ScreensaverSessionSummary()
	switch {
	case sum.RunningCount > 0 || sum.PendingTotal > 0:
		st.completed = false
	case st.running > 0:
		st.completed = true
		if w, h := st.Fluid.LastBoxSize(); !t.still && !t.hidden() && w > 0 && h > 0 {
			st.Fluid.EmitWave(now, w*0.5, h*0.5, max(w, h)*0.58, 0.30, 1.15)
			st.Fluid.EmitWave(now, w*0.5, h*0.5, max(w, h)*0.36, 0.20, 0.75)
		}
	}
	st.running = sum.RunningCount
}

// pullUp has a finger pull the water up to leave, which fades layer.
func (t *tank) pullUp(water, layer ui.Element) {
	const away, far = float32(220), float32(80)
	offset, shown, held := ui.NewSignal(ui.Point{}), ui.NewSignal(ui.Point{}), ui.NewSignal(false)
	water.Draggable(offset, ui.DraggableOptions{
		Axis: s.Vertical, Bounds: &ui.Rect{Y: -260, H: 260}, Rigid: true, Snap: ui.Nearest(ui.Point{}, ui.Point{Y: -away}),
		Animation: kit.MobileSheetAnim(), Dragging: held, Shown: shown,
	})
	layer.Style(s.Dynamic(func() s.Attr {
		up := min(1, max(0, -shown.Get().Y)/away)
		if t.still {
			return s.Opacity(1 - up*0.88)
		}
		return s.Of(s.Opacity(1-up*0.88), s.Scale(1-up*0.05))
	}))
	ui.Watch(func() bool { return !held.Get() && offset.Get().Y <= -far && shown.Get().Y <= -165 }, func(gone, _ bool) {
		if gone {
			kit.PlayTouchHapticLight()
			t.StopScreensaver()
			live.Changed()
		}
	})
}

// clock is the time of day, anew each minute while the water shows.
func (t *tank) clock() func() string {
	if t.st.ClockOverride != "" {
		return live.Just(t.st.ClockOverride)
	}
	c, says := ui.Current(), ui.NewSignal("").OwnedWrite()
	live.Sync(func() {
		now := c.Now()
		says.Set(now.Local().Format("15:04"))
		if !t.hidden() {
			live.Again(now.Truncate(time.Minute).Add(time.Minute).Sub(now))
		}
	})
	return says.Get
}

// hud is what stands over the water.
func (t *tank) hud() {
	vp := live.Of(t.host.Viewport)
	left := func() float32 { return max(20, vp().SafeLeft+24) }
	right := func() float32 { return max(20, vp().SafeRight+24) }
	bottom := func() float32 { return max(20, vp().HWBottom+20) }

	sum := live.Of(t.host.ScreensaverSessionSummary)
	says := live.Of(func() string {
		switch sum := sum(); {
		case sum.PendingTotal > 0:
			return t.tx.ScreensaverPendingApprovals(sum.PendingTotal)
		case sum.RunningCount > 0:
			return t.tx.ScreensaverRunningSessions(sum.RunningCount)
		case t.st.completed:
			return t.tx.ScreensaverTasksCompleted()
		}
		return t.tx.ScreensaverIdleStatus()
	})
	clock := t.clock()
	corner := func(card ui.Element) ui.Element {
		return card.Style(s.Position(s.Absolute), s.Left(left), s.Bottom(bottom), s.Padding(13, 21), s.Gap(5), s.Direction(s.Vertical), s.Align(s.Start))
	}
	card := func(waits bool) {
		ui.Text(clock).Style(s.FontSize(kit.FontFigure), s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.TextColor(t.p.Text), s.SingleLine(true))
		ui.Row().Key("screensaver-hud-status").Style(s.Gap(7)).Children(func() {
			tone, weight := t.tones.Secondary, kit.WeightMedium
			if waits {
				tone, weight = t.p.Warning, kit.WeightStrong
				ui.Box().Style(s.Width(13), s.Height(13), s.Radius(6.5), s.Background(tone.Alpha(0.20)), s.Align(s.Center), s.Justify(s.Center),
					s.NoShrink(true)).Children(func() { kit.RenderStatusDot(7, tone) })
			} else {
				kit.RenderStatusDot(7, live.Of(func() s.Color {
					switch {
					case sum().RunningCount > 0:
						return t.p.Accent
					case t.st.completed:
						return t.p.Success
					}
					return tone.Alpha(0.50)
				}))
			}
			ui.Text(says).Style(s.FontSize(kit.FontLabel), s.FontWeight(weight), s.TextColor(tone), s.SingleLine(true))
		})
	}
	live.Show(func() bool { return sum().PendingTotal > 0 }, func() {
		btn := corner(ui.ButtonBase().Key("screensaver-approval-card").Label(says))
		t.pressable(btn, 13, 0.96)
		btn.Style(s.Cursor(s.CursorPointer), s.BorderWidth(1), s.BorderColor(t.p.Warning.Alpha(0.52))).Children(func() { card(true) }).OnClick(func() {
			first := t.host.ScreensaverSessionSummary().FirstPendingSessionID
			kit.PlayTouchHapticMedium()
			t.StopScreensaver()
			if first != "" {
				t.host.BindActivePaneToSession(first)
			}
		})
	}, func() {
		box := corner(ui.Column().Key("screensaver-hud-card").IgnoreInput(true))
		kit.ApplyPillSurface(box, t.p, 13, nil)
		box.Children(func() { card(false) })
	})

	hint := func(text string, h, font float32, place ...s.Attr) {
		pill := ui.Row().Key("screensaver-hint-pill").IgnoreInput(true).Style(s.Position(s.Absolute), s.Height(h)).Style(place...)
		kit.ApplyPillSurface(pill, t.p, h/2, nil)
		pill.Children(func() {
			ui.Text(text).Style(s.FontSize(font), s.TextColor(t.tones.Secondary), s.SingleLine(true))
		})
	}
	wide := func() bool { return vp().WindowW >= 620 }
	if !t.touch {
		ui.Show(wide, func() {
			hint(t.tx.ScreensaverDismissHint(), 26, kit.FontLabel, s.Padding(0, 11), s.Right(right), s.Bottom(bottom))
		})
		return
	}
	exit := ui.ButtonBase().Key("screensaver-exit-btn").Label(t.tx.ScreensaverExitButton()).Tooltip(t.tx.ScreensaverExitButton()).
		Style(s.Position(s.Absolute), s.Top(func() float32 { return max(16, vp().SafeTop+16) }), s.Right(right),
			s.MinHeight(kit.WorkspaceControlSize(36)), s.Padding(0, 14), s.Gap(6))
	t.pressable(exit, 18, 0.94)
	exit.Children(func() {
		kit.CloseIcon.StandardView(t.p.Text)
		ui.Text(t.tx.ScreensaverExitButton()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(t.p.Text), s.SingleLine(true))
	}).OnClick(func() {
		kit.PlayTouchHapticLight()
		t.StopScreensaver()
	})
	ui.Show(wide, func() {
		hint(t.tx.ScreensaverTouchDismissHint(), 26, kit.FontLabel, s.Padding(0, 11), s.Right(right), s.Bottom(bottom))
	}, func() {
		hint(t.tx.ScreensaverTouchDismissHint(), 24, kit.FontCaption, s.Padding(0, 10), s.Left(left), s.Bottom(func() float32 { return bottom() + 86 }))
	})
}

// pressable gives btn the look of a pill, which takes the accent color under
// the mouse and while it is pressed.
func (t *tank) pressable(btn ui.Element, radius, press float32) {
	over, down := kit.Over(btn), kit.Down(btn)
	kit.ApplyPillSurface(btn, t.p, radius, func() bool { return over() || down() })
	kit.ApplyTouchPressScale(btn, press, t.still)
}
