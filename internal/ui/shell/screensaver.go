package shell

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/cosmos"
	"kong/internal/ui/kit"
	"kong/locales"
)

// ScreensaverState holds open/idle/drag and fluid aquarium state for the screensaver.
type ScreensaverState struct {
	Open             bool
	PendingFocus     bool
	FocusHandle      ui.Handle
	OpenedAt         time.Time
	prevRunningCount int
	completedAt      time.Time
	LastActivityAt   time.Time
	lastObsPtrX      float32
	lastObsPtrY      float32
	lastObsPtrValid  bool
	lastMoveWaveAt   time.Time
	lastMoveWaveX    float32
	lastMoveWaveY    float32
	Fluid            kit.PixelFluidState
	Aquarium         cosmos.Aquarium
	ClockOverride    string
	DragOffset       ui.Point
}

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
	summary := ctrl.host.ScreensaverSessionSummary()
	ctrl.Screensaver.Open = true
	ctrl.Screensaver.PendingFocus = true
	ctrl.Screensaver.OpenedAt = now
	ctrl.Screensaver.prevRunningCount = summary.RunningCount
	ctrl.Screensaver.completedAt = time.Time{}
	if !now.IsZero() {
		ctrl.Screensaver.LastActivityAt = now
	}
	ctrl.Screensaver.lastMoveWaveAt = time.Time{}
	ctrl.host.SyncScreensaverMenus(true)
	ctrl.host.RefreshMain()
}

// StopScreensaver closes the screensaver overlay and restores normal input routing.
func (ctrl *Controller) StopScreensaver(now time.Time) {
	if !ctrl.Screensaver.Open {
		return
	}
	ctrl.Screensaver.Open = false
	ctrl.Screensaver.PendingFocus = false
	ctrl.Screensaver.OpenedAt = time.Time{}
	ctrl.Screensaver.completedAt = time.Time{}
	if !now.IsZero() {
		ctrl.Screensaver.LastActivityAt = now
	}
	ctrl.Screensaver.lastMoveWaveAt = time.Time{}
	ctrl.host.SyncScreensaverMenus(false)
	ctrl.host.MarkVisibleActiveSessionRead()
	ctrl.host.RefreshMain()
}

// ToggleScreensaver opens or closes the screensaver overlay.
func (ctrl *Controller) ToggleScreensaver() {
	if ctrl.Screensaver.Open {
		ctrl.StopScreensaver(time.Time{})
		return
	}
	ctrl.StartScreensaver()
}

const screensaverPointerCheckLead = 10 * time.Second

// NoteUserActivity updates the last user input timestamp used for idle timeout calculation.
func (ctrl *Controller) NoteUserActivity(ev ui.InputEvent, now time.Time) {
	switch ev.Kind {
	case ui.InputPointerDown, ui.InputPointerUp, ui.InputPointerMove, ui.InputScroll, ui.InputZoom, ui.InputKeyDown, ui.InputText:
		t := ev.Time
		if t.IsZero() {
			t = now
		}
		if t.IsZero() {
			t = time.Now()
		}
		ctrl.Screensaver.LastActivityAt = t
		if ev.Kind == ui.InputPointerDown || ev.Kind == ui.InputPointerUp || ev.Kind == ui.InputScroll {
			ctrl.Screensaver.lastObsPtrX = ev.X
			ctrl.Screensaver.lastObsPtrY = ev.Y
			ctrl.Screensaver.lastObsPtrValid = true
		}
	}
}

// ObserveIdlePointerActivity resets the idle timer whenever the pointer moves on screen.
func (ctrl *Controller) ObserveIdlePointerActivity(root ui.Element, c *ui.Context) {
	dur := ScreensaverIdleDuration(ctrl.host.Prefs().Interface.ScreensaverIdle)
	if dur <= 0 || ctrl.Onboarding.Open || ctrl.host.IsBackgrounded() || ctrl.Screensaver.Open || kit.WorkspaceResizeMoving(c) {
		return
	}
	now := c.Now()
	if ctrl.Screensaver.LastActivityAt.IsZero() {
		ctrl.Screensaver.LastActivityAt = now
		return
	}
	elapsed := now.Sub(ctrl.Screensaver.LastActivityAt)
	if checkWindowStart := max(time.Duration(0), dur-screensaverPointerCheckLead); elapsed < checkWindowStart {
		// Defer root PointerPosition tracking until the final 10s check window
		// so normal mouse movement does not mark root with flagTrackPointer.
		return
	}
	px, py, over := root.PointerPosition()
	if !over {
		ctrl.Screensaver.lastObsPtrValid = false
		return
	}
	if !ctrl.Screensaver.lastObsPtrValid || math.Abs(float64(px-ctrl.Screensaver.lastObsPtrX)) >= 1 || math.Abs(float64(py-ctrl.Screensaver.lastObsPtrY)) >= 1 {
		ctrl.Screensaver.LastActivityAt = now
		ctrl.Screensaver.lastObsPtrX = px
		ctrl.Screensaver.lastObsPtrY = py
		ctrl.Screensaver.lastObsPtrValid = true
	}
}

// ArmScreensaverIdleTimer schedules an idle wakeup or starts the screensaver once elapsed.
func (ctrl *Controller) ArmScreensaverIdleTimer(c *ui.Context) {
	dur := ScreensaverIdleDuration(ctrl.host.Prefs().Interface.ScreensaverIdle)
	if dur <= 0 || ctrl.Onboarding.Open || ctrl.host.IsBackgrounded() {
		ctrl.Screensaver.LastActivityAt = time.Time{}
		ctrl.Screensaver.lastObsPtrValid = false
		return
	}
	if ctrl.Screensaver.Open {
		return
	}
	now := c.Now()
	if ctrl.Screensaver.LastActivityAt.IsZero() {
		ctrl.Screensaver.LastActivityAt = now
	}
	elapsed := now.Sub(ctrl.Screensaver.LastActivityAt)
	if elapsed < 0 {
		ctrl.Screensaver.LastActivityAt = now
		elapsed = 0
	}
	if elapsed >= dur {
		ctrl.startScreensaverAt(now)
		return
	}
	checkWindowStart := max(time.Duration(0), dur-screensaverPointerCheckLead)
	if elapsed < checkWindowStart {
		c.After(checkWindowStart - elapsed)
		return
	}
	c.After(dur - elapsed)
}

// ScreensaverVisibilityProgress animates screensaver open/close transitions.
func (ctrl *Controller) ScreensaverVisibilityProgress(root ui.Element, c *ui.Context) float32 {
	return ctrl.modalVisibilityProgress(root, c, "screensaver-open", ctrl.Screensaver.Open)
}

// ScreensaverTransitionLayer renders the animated transition wrapper around the screensaver.
func (ctrl *Controller) ScreensaverTransitionLayer(c *ui.Context, frame OverlayFrame, prog float32) {
	if ctrl.Screensaver.Open && prog < 0.01 {
		prog = 0.01
	}
	ctrl.modalTransitionLayer(c, "screensaver-transition", prog, ctrl.Screensaver.Open, func() {
		ctrl.ScreensaverView(c, frame)
	})
}

func (ctrl *Controller) drawScreensaverFluid(pt *ui.Painter, box ui.Rect, dark bool, p kit.Palette, disableMotion, surfaceHidden bool) {
	env := ctrl.pixelFluidEnv(nil, disableMotion, ctrl.Onboarding.SeedOverride)
	kit.DrawPixelFluidCanvas(pt, box, dark, p, &ctrl.Screensaver.Fluid, env, kit.PixelFluidSpec{
		FillBackdrop:       true,
		PaneSeeded:         ctrl.Onboarding.SeedOverride != 0,
		SurfaceHidden:      surfaceHidden,
		StepDriftOsc:       true,
		DisableMotionFlowT: 4.2,
		SanctuaryFloor:     1.0,
		SparkEdgeMargin:    12,
		PointerRadius:      130,
		PointerBoost:       0.24,
		Aquarium:           &ctrl.Screensaver.Aquarium,
	})
}

func (ctrl *Controller) screensaverClockText(now time.Time) string {
	if ctrl.Screensaver.ClockOverride != "" {
		return ctrl.Screensaver.ClockOverride
	}
	return now.Local().Format("15:04")
}

func (ctrl *Controller) screensaverPointerGuardActive(now time.Time) bool {
	if ctrl.Screensaver.OpenedAt.IsZero() || now.IsZero() {
		return false
	}
	elapsed := now.Sub(ctrl.Screensaver.OpenedAt)
	return elapsed >= 0 && elapsed < 150*time.Millisecond
}

// HandleScreensaverInput keeps the tank interactive without letting a stray
// click, keystroke or trackpad tap dismiss it. Only Escape leaves the
// screensaver (plus the tray/menu exit and the configured toggle shortcut).
func (ctrl *Controller) HandleScreensaverInput(c *ui.Context, disableMotion bool, ev ui.InputEvent) bool {
	evTime := ev.Time
	if evTime.IsZero() {
		evTime = c.Now()
	}
	switch ev.Kind {
	case ui.InputPointerMove:
		ctrl.Screensaver.Fluid.SyncPointer(evTime, ev.X, ev.Y, true)
		if !disableMotion {
			dist := float32(math.Hypot(float64(ev.X-ctrl.Screensaver.lastMoveWaveX), float64(ev.Y-ctrl.Screensaver.lastMoveWaveY)))
			if ctrl.Screensaver.lastMoveWaveAt.IsZero() || (dist >= 26 && evTime.Sub(ctrl.Screensaver.lastMoveWaveAt) >= 95*time.Millisecond) {
				ctrl.Screensaver.Fluid.EmitWave(evTime, ev.X, ev.Y, 190, 0.20, 0.72)
				ctrl.Screensaver.lastMoveWaveAt = evTime
				ctrl.Screensaver.lastMoveWaveX = ev.X
				ctrl.Screensaver.lastMoveWaveY = ev.Y
			}
		}
		return false
	case ui.InputPointerDown:
		if ctrl.screensaverPointerGuardActive(evTime) || ev.Button != 0 {
			return true
		}
		if !disableMotion {
			ctrl.Screensaver.Aquarium.Feed(evTime, ev.X, ev.Y)
			ctrl.Screensaver.Fluid.EmitWave(evTime, ev.X, ev.Y, 230, 0.26, 0.85)
		}
		return true
	case ui.InputKeyDown:
		if ev.Key == ui.KeyEscape && ev.Mods == 0 {
			ctrl.StopScreensaver(evTime)
		}
		return true
	case ui.InputText:
		return true
	case ui.InputPointerUp, ui.InputScroll, ui.InputZoom:
		return true
	default:
		return false
	}
}

// ScreensaverView renders the full-window interactive aquarium screensaver overlay.
func (ctrl *Controller) ScreensaverView(c *ui.Context, frame OverlayFrame) {
	t, p, m, barH, bar := frame.Theme, frame.Palette, frame.Metrics, frame.BarH, frame.TitleBar
	tx := ctrl.host.Messages(c)
	tones := kit.AgentChatTones(*ctrl.host.MaterialPtr(), t, p)
	disableMotion := ctrl.host.MotionDisabled(c)
	darkTheme := t.Dark
	now := c.Now()

	vp := ctrl.host.Viewport()
	if vp.WindowW == 0 {
		vp = ctrl.host.UpdateViewportProfile(c)
	}
	winW, winH := vp.WindowW, vp.WindowH
	surfaceHidden := ctrl.host.IsMainSurfaceHidden(c)

	summary := ctrl.host.ScreensaverSessionSummary()
	runningCount, pendingTotal, firstPendingSessID := summary.RunningCount, summary.PendingTotal, summary.FirstPendingSessionID
	if ctrl.Screensaver.prevRunningCount > 0 && runningCount == 0 && pendingTotal == 0 {
		ctrl.Screensaver.completedAt = now
		if !disableMotion && !surfaceHidden {
			cw, ch := ctrl.Screensaver.Fluid.LastBoxSize()
			if cw <= 0 || ch <= 0 {
				cw, ch = float32(winW), float32(winH)
			}
			if cw > 0 && ch > 0 {
				ctrl.Screensaver.Fluid.EmitWave(now, cw*0.5, ch*0.5, max(cw, ch)*0.58, 0.30, 1.15)
				ctrl.Screensaver.Fluid.EmitWave(now, cw*0.5, ch*0.5, max(cw, ch)*0.36, 0.20, 0.75)
			}
		}
	} else if runningCount > 0 || pendingTotal > 0 {
		ctrl.Screensaver.completedAt = time.Time{}
	}
	ctrl.Screensaver.prevRunningCount = runningCount

	pr := ctrl.host.Prefs()
	rootLabel := tx.ScreensaverDismissHint()
	if !pr.Interface.ScreensaverShowHUD {
		rootLabel = tx.MenuScreensaver()
	}

	c.OnShortcut(0, ui.KeyEscape, func() {
		ctrl.StopScreensaver(c.Now())
	})
	if mods, key, ok := ctrl.host.ShortcutBindingFor("client.screensaver"); ok && !(mods == 0 && key == ui.KeyEscape) {
		c.OnShortcut(mods, key, func() {
			ctrl.StopScreensaver(c.Now())
		})
	}
	if mods, key, ok := ctrl.host.ShortcutBindingFor("client.window.fullscreen.toggle"); ok {
		c.OnShortcut(mods, key, ctrl.host.ToggleMainWindowFullScreen)
	}

	if disableMotion && !surfaceHidden && pr.Interface.ScreensaverShowHUD && ctrl.Screensaver.ClockOverride == "" {
		nextMinute := now.Truncate(time.Minute).Add(time.Minute)
		if rem := nextMinute.Sub(now); rem > 0 {
			c.After(rem)
		}
	}

	desktop := ctrl.host.IsDesktopPlatform()
	layer := ui.Box(c.Key("screensaver-layer")).Clip()
	layerRadius := m.WindowRadius
	if !desktop {
		layerRadius = 0
		layer.Absolute().Top(0).Right(0).Bottom(0).Left(0)
	} else {
		layer.Fill()
	}
	layer.Radius(layerRadius)
	layer.Children(func() {
		root := ui.ButtonBase(c.Key("screensaver-root")).
			Bind(&ctrl.Screensaver.FocusHandle).
			Absolute().Fill().Radius(layerRadius).Clip().AutoFocus().Label(rootLabel)

		if ctrl.Screensaver.Open && (ctrl.Screensaver.PendingFocus || !root.Focused()) {
			ctrl.Screensaver.FocusHandle.Focus(c)
			ctrl.Screensaver.PendingFocus = false
		}

		px, py, over := root.PointerPosition()
		ctrl.Screensaver.Fluid.SyncPointer(now, px, py, over)

		root.HandleInput(func(ev ui.InputEvent) bool {
			return ctrl.HandleScreensaverInput(c, disableMotion, ev)
		})
		root.Draw(func(pt *ui.Painter, box ui.Rect) {
			ctrl.drawScreensaverFluid(pt, box, darkTheme, p, disableMotion, surfaceHidden)
		})

		if desktop && !ctrl.host.MainWindowFullScreen() {
			dragLeft := max(ctrl.host.EffectiveSidebarWidth(winW)+12, float32(bar.Left)+92)
			if winW > 0 && winW < 520 {
				dragLeft = max(float32(bar.Left)+14, 92)
			}
			ui.Box(c.Key("screensaver-dragbar")).Absolute().Top(0).Left(dragLeft).Right(0).Height(max(barH, float32(36))).DragWindow()
		}

		if ctrl.handleScreensaverDismissInput(c, root, layer, now, disableMotion) {
			return
		}
		if pr.Interface.ScreensaverShowHUD {
			ctrl.renderScreensaverHUD(c, screensaverHUDArgs{
				p: p, tones: tones, tx: tx, now: now, winW: winW,
				running: runningCount, pendingTotal: pendingTotal, firstPendingSessionID: firstPendingSessID,
			})
		}
	})
}

func (ctrl *Controller) handleScreensaverDismissInput(c *ui.Context, root, layer ui.Element, now time.Time, disableMotion bool) bool {
	if ctrl.host.UseTouchUI(c) {
		root.Draggable(&ctrl.Screensaver.DragOffset, ui.DraggableOptions{
			Axis:      ui.Vertical,
			Bounds:    &ui.Rect{Y: -260, H: 260},
			Rigid:     true,
			Snap:      ui.Nearest(ui.Point{}, ui.Point{Y: -220}),
			Animation: ctrl.host.GestureSheetAnim(c),
		})
		dragY := root.DragOffset().Y
		if !root.Dragging() && ctrl.Screensaver.DragOffset.Y <= -80 && (!root.Transitioning() || dragY <= -165) {
			ctrl.Screensaver.DragOffset = ui.Point{}
			layer.Opacity(0)
			ctrl.host.TouchHapticLight(c)
			ctrl.StopScreensaver(now)
			return true
		}
		if dragY < -0.5 {
			frac := min(float32(1), max(float32(0), -dragY)/220)
			layer.Opacity(max(float32(0.12), 1-frac*0.88))
			if !disableMotion {
				sc := 1 - frac*0.05
				layer.Scale(sc, sc)
			}
		}
	} else {
		ctrl.Screensaver.DragOffset = ui.Point{}
	}
	return false
}

type screensaverHUDArgs struct {
	p                     kit.Palette
	tones                 kit.AgentTones
	tx                    locales.Messages
	now                   time.Time
	winW                  float32
	running               int
	pendingTotal          int
	firstPendingSessionID string
}

func (ctrl *Controller) renderScreensaverHUD(c *ui.Context, args screensaverHUDArgs) {
	p, tones, tx, now, winW, running, pendingTotal, firstPendingSessionID :=
		args.p, args.tones, args.tx, args.now, args.winW, args.running, args.pendingTotal, args.firstPendingSessionID
	vp := ctrl.host.Viewport()
	if vp.WindowW == 0 {
		vp = ctrl.host.UpdateViewportProfile(c)
	}
	leftPad := max(float32(20), vp.SafeLeft+24)
	rightPad := max(float32(20), vp.SafeRight+24)
	topPad := max(float32(16), vp.SafeTop+16)
	bottomPad := max(float32(20), vp.HWBottom+20)
	glassMaterial := *ctrl.host.MaterialPtr() == 0

	statusLabel, dotColor, textColor, weight := tx.ScreensaverIdleStatus(), tones.Secondary.Alpha(0.50), tones.Secondary, 500
	switch {
	case pendingTotal > 0:
		statusLabel, dotColor, textColor, weight = tx.ScreensaverPendingApprovals(pendingTotal), p.Warning, p.Warning, 600
	case running > 0:
		statusLabel, dotColor = tx.ScreensaverRunningSessions(running), p.Accent
	case !ctrl.Screensaver.completedAt.IsZero():
		statusLabel, dotColor = tx.ScreensaverTasksCompleted(), p.Success
	}

	renderCardContent := func() {
		ui.Text(c, ctrl.screensaverClockText(now)).FontSize(28).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine()
		ui.Row(c.Key("screensaver-hud-status")).Gap(7).AlignItems(ui.Center).Children(func() {
			if pendingTotal > 0 {
				ui.Box(c).Size(13, 13).Radius(6.5).Background(p.Warning.Alpha(0.20)).Center().Shrink(0).Children(func() {
					ui.Box(c).Size(7, 7).Radius(3.5).Background(dotColor)
				})
			} else {
				ui.Box(c).Size(7, 7).Radius(3.5).Background(dotColor).Shrink(0)
			}
			ui.Text(c, statusLabel).FontSize(12).FontWeight(weight).TextColor(textColor).SingleLine()
		})
	}

	if pendingTotal > 0 {
		card := ui.ButtonBase(c.Key("screensaver-approval-card")).
			Absolute().Left(leftPad).Bottom(bottomPad).
			Column().AlignItems(ui.Start).Padding(13, 21).Radius(13).Gap(5).
			Cursor(ui.CursorPointer).Label(statusLabel)
		kit.ApplyPillSurface(card, c, p, 13, kit.TouchHover(c, card) || card.Pressed(), glassMaterial)
		kit.ApplyTouchPressScale(c, card, 0.96, ctrl.host.MotionDisabled(c))
		card.Border(1, p.Warning.Alpha(0.52))
		card.Children(renderCardContent)
		card.OnClick(func() {
			ctrl.host.TouchHapticMedium(c)
			ctrl.StopScreensaver(c.Now())
			if firstPendingSessionID != "" {
				ctrl.host.BindActivePaneToSession(firstPendingSessionID)
			}
		})
	} else {
		card := ui.Column(c.Key("screensaver-hud-card")).
			Absolute().Left(leftPad).Bottom(bottomPad).
			Padding(13, 21).Radius(13).Gap(5).AlignItems(ui.Start).IgnoreInput(true)
		kit.ApplyPillSurface(card, c, p, 13, false, glassMaterial)
		card.Children(renderCardContent)
	}

	touchExit := ctrl.host.UseTouchUI(c)
	if touchExit {
		exitBtn := ui.ButtonBase(c.Key("screensaver-exit-btn")).
			Absolute().Top(topPad).Right(rightPad).
			MinHeight(ctrl.host.TouchControlSize(c, 36)).Padding(0, 14).Radius(18).
			Center().Label(tx.ScreensaverExitButton()).Tooltip(tx.ScreensaverExitButton())
		kit.ApplyPillSurface(exitBtn, c, p, 18, kit.TouchHover(c, exitBtn) || exitBtn.Pressed(), glassMaterial)
		kit.ApplyTouchPressScale(c, exitBtn, 0.94, ctrl.host.MotionDisabled(c))
		exitBtn.Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.CloseIcon.StandardView(c, p.Text)
				ui.Text(c, tx.ScreensaverExitButton()).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine()
			})
		})
		exitBtn.OnClick(func() {
			ctrl.host.TouchHapticLight(c)
			ctrl.StopScreensaver(c.Now())
		})
	}

	if winW == 0 || winW >= 620 {
		hintText := tx.ScreensaverDismissHint()
		if touchExit {
			hintText = tx.ScreensaverTouchDismissHint()
		}
		hintPill := ui.Row(c.Key("screensaver-hint-pill")).
			Absolute().Right(rightPad).Bottom(bottomPad).
			Height(26).Padding(0, 11).Radius(13).AlignItems(ui.Center).IgnoreInput(true)
		kit.ApplyPillSurface(hintPill, c, p, 13, false, glassMaterial)
		hintPill.Children(func() {
			ui.Text(c, hintText).FontSize(11.5).TextColor(tones.Secondary).SingleLine()
		})
	} else if touchExit {
		hintPill := ui.Row(c.Key("screensaver-hint-pill")).
			Absolute().Left(leftPad).Bottom(bottomPad+86).
			Height(24).Padding(0, 10).Radius(12).AlignItems(ui.Center).IgnoreInput(true)
		kit.ApplyPillSurface(hintPill, c, p, 12, false, glassMaterial)
		hintPill.Children(func() {
			ui.Text(c, tx.ScreensaverTouchDismissHint()).FontSize(11).TextColor(tones.Secondary).SingleLine()
		})
	}
}
