package main

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

type screensaverState struct {
	open             bool
	pendingFocus     bool
	focusHandle      ui.Handle
	openedAt         time.Time
	prevRunningCount int
	completedAt      time.Time
	lastActivityAt   time.Time
	lastObsPtrX      float32
	lastObsPtrY      float32
	lastObsPtrValid  bool
	lastMoveWaveAt   time.Time
	lastMoveWaveX    float32
	lastMoveWaveY    float32
	fluid            onboardingFluidState
	aquarium         screensaverAquarium
	clockOverride    string
}

func normalizeScreensaverIdle(raw string) string {
	switch strings.TrimSpace(raw) {
	case "5m", "10m", "15m", "30m":
		return strings.TrimSpace(raw)
	default:
		return "Off"
	}
}

func screensaverIdleDuration(raw string) time.Duration {
	switch normalizeScreensaverIdle(raw) {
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

func (a *app) screensaverSessionSummary() (runningCount int, pendingTotal int, firstPendingSessionID string) {
	var fallbackPendingID string
	for _, sess := range a.agent.index.Sessions {
		if sess.HasActiveWork() {
			runningCount++
		}
		pc := sess.PendingCount
		if sv := a.agent.sessions[sess.ID]; sv != nil && len(sv.pendingRequests) > pc {
			pc = len(sv.pendingRequests)
		}
		if pc > 0 {
			pendingTotal += pc
			if firstPendingSessionID == "" && sess.HasActiveWork() {
				firstPendingSessionID = sess.ID
			}
			if fallbackPendingID == "" {
				fallbackPendingID = sess.ID
			}
		}
	}
	if firstPendingSessionID == "" {
		firstPendingSessionID = fallbackPendingID
	}
	return runningCount, pendingTotal, firstPendingSessionID
}

func (a *app) screensaverRunningSessionCount() int {
	running, _, _ := a.screensaverSessionSummary()
	return running
}

func (a *app) syncScreensaverMenus() {
	for _, native := range a.subsystems.shortcuts.nativeKeys {
		if native.item != nil && native.item.ID == "screensaver" {
			native.item.SetChecked(a.subsystems.screensaver.open)
		}
	}
	a.syncTrayMenu()
}

func (a *app) startScreensaver() {
	if a.winLifecycle.runtimeReady {
		a.openMainWindow()
	}
	a.startScreensaverAt(time.Time{})
}

func (a *app) startScreensaverAt(now time.Time) {
	if a.subsystems.onboarding.open {
		return
	}
	a.closeQuickPalette()
	a.subsystems.screensaver.open = true
	a.subsystems.screensaver.pendingFocus = true
	a.subsystems.screensaver.openedAt = now
	a.subsystems.screensaver.prevRunningCount = a.screensaverRunningSessionCount()
	a.subsystems.screensaver.completedAt = time.Time{}
	if !now.IsZero() {
		a.subsystems.screensaver.lastActivityAt = now
	}
	a.subsystems.screensaver.lastMoveWaveAt = time.Time{}
	a.syncScreensaverMenus()
	a.refreshMain()
}

func (a *app) stopScreensaver(now time.Time) {
	if !a.subsystems.screensaver.open {
		return
	}
	a.subsystems.screensaver.open = false
	a.subsystems.screensaver.pendingFocus = false
	a.subsystems.screensaver.openedAt = time.Time{}
	a.subsystems.screensaver.completedAt = time.Time{}
	if !now.IsZero() {
		a.subsystems.screensaver.lastActivityAt = now
	}
	a.subsystems.screensaver.lastMoveWaveAt = time.Time{}
	a.syncScreensaverMenus()
	a.markVisibleActiveSessionRead()
	a.refreshMain()
}

func (a *app) openSessionFromScreensaver(now time.Time, sessionID string) {
	a.stopScreensaver(now)
	if sessionID != "" {
		a.bindActivePaneToSession(sessionID)
	}
}

func (a *app) toggleScreensaverFullScreen() {
	if a.win != nil && !a.win.IsDestroyed() {
		if a.windowSupportsFullScreen(a.win) {
			a.win.ToggleFullScreen()
		}
		return
	}
	a.winLifecycle.fullScreen = !a.winLifecycle.fullScreen
	a.refreshMain()
}

func (a *app) toggleScreensaver() {
	if a.subsystems.screensaver.open {
		a.stopScreensaver(time.Time{})
		return
	}
	a.startScreensaver()
}

func (a *app) noteUserActivity(ev ui.InputEvent, now time.Time) {
	switch ev.Kind {
	case ui.InputPointerDown, ui.InputPointerUp, ui.InputPointerMove, ui.InputScroll, ui.InputZoom, ui.InputKeyDown, ui.InputText:
		t := ev.Time
		if t.IsZero() {
			t = now
		}
		if t.IsZero() {
			t = time.Now()
		}
		a.subsystems.screensaver.lastActivityAt = t
	}
}

func (a *app) observeIdlePointerActivity(root ui.Element, c *ui.Context) {
	if screensaverIdleDuration(a.prefs.Interface.ScreensaverIdle) <= 0 || a.subsystems.onboarding.open || a.backgrounded || a.subsystems.screensaver.open {
		return
	}
	px, py, over := root.PointerPosition()
	if !over {
		a.subsystems.screensaver.lastObsPtrValid = false
		return
	}
	if !a.subsystems.screensaver.lastObsPtrValid || math.Abs(float64(px-a.subsystems.screensaver.lastObsPtrX)) >= 1 || math.Abs(float64(py-a.subsystems.screensaver.lastObsPtrY)) >= 1 {
		a.subsystems.screensaver.lastActivityAt = c.Now()
		a.subsystems.screensaver.lastObsPtrX = px
		a.subsystems.screensaver.lastObsPtrY = py
		a.subsystems.screensaver.lastObsPtrValid = true
	}
}

func (a *app) armScreensaverIdleTimer(c *ui.Context) {
	dur := screensaverIdleDuration(a.prefs.Interface.ScreensaverIdle)
	if dur <= 0 || a.subsystems.onboarding.open || a.backgrounded {
		a.subsystems.screensaver.lastActivityAt = time.Time{}
		a.subsystems.screensaver.lastObsPtrValid = false
		return
	}
	if a.subsystems.screensaver.open {
		return
	}
	now := c.Now()
	if a.subsystems.screensaver.lastActivityAt.IsZero() {
		a.subsystems.screensaver.lastActivityAt = now
	}
	elapsed := now.Sub(a.subsystems.screensaver.lastActivityAt)
	if elapsed < 0 {
		a.subsystems.screensaver.lastActivityAt = now
		elapsed = 0
	}
	if elapsed >= dur {
		a.startScreensaverAt(now)
		return
	}
	c.After(dur - elapsed)
}

func (a *app) screensaverVisibilityProgress(root ui.Element, c *ui.Context) float32 {
	return a.modalVisibilityProgress(root, c, "screensaver-open", a.subsystems.screensaver.open)
}

func (a *app) screensaverTransitionLayer(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, h float32, bar ui.TitleBar, prog float32) {
	if a.subsystems.screensaver.open && prog < 0.01 {
		prog = 0.01
	}
	a.modalTransitionLayer(c, "screensaver-transition", prog, a.subsystems.screensaver.open, func() {
		a.screensaverView(c, t, p, m, h, bar)
	})
}

func (a *app) drawScreensaverFluid(pt *ui.Painter, box ui.Rect, dark bool, p kit.Palette, disableMotion, surfaceHidden bool) {
	a.drawPixelFluidCanvas(pt, box, dark, p, &a.subsystems.screensaver.fluid, disableMotion, pixelFluidSpec{
		fillBackdrop:       true,
		paneSeeded:         a.subsystems.onboarding.seedOverride != 0,
		surfaceHidden:      surfaceHidden,
		stepDriftOsc:       true,
		disableMotionFlowT: 4.2,
		sanctuaryFloor:     1.0,
		sparkEdgeMargin:    12,
		pointerRadius:      130,
		pointerBoost:       0.24,
		aquarium:           &a.subsystems.screensaver.aquarium,
	})
}

func (a *app) screensaverClockText(now time.Time) string {
	if a.subsystems.screensaver.clockOverride != "" {
		return a.subsystems.screensaver.clockOverride
	}
	return now.Local().Format("15:04")
}

func (a *app) screensaverPointerGuardActive(now time.Time) bool {
	if a.subsystems.screensaver.openedAt.IsZero() || now.IsZero() {
		return false
	}
	elapsed := now.Sub(a.subsystems.screensaver.openedAt)
	return elapsed >= 0 && elapsed < 150*time.Millisecond
}

// handleScreensaverInput keeps the tank interactive without letting a stray
// click, keystroke or trackpad tap dismiss it. Only Escape leaves the
// screensaver (plus the tray/menu exit and the configured toggle shortcut).
func (a *app) handleScreensaverInput(c *ui.Context, disableMotion bool, ev ui.InputEvent) bool {
	evTime := ev.Time
	if evTime.IsZero() {
		evTime = c.Now()
	}
	switch ev.Kind {
	case ui.InputPointerMove:
		a.subsystems.screensaver.fluid.syncPointer(evTime, ev.X, ev.Y, true)
		if !disableMotion {
			dist := float32(math.Hypot(float64(ev.X-a.subsystems.screensaver.lastMoveWaveX), float64(ev.Y-a.subsystems.screensaver.lastMoveWaveY)))
			if a.subsystems.screensaver.lastMoveWaveAt.IsZero() || (dist >= 26 && evTime.Sub(a.subsystems.screensaver.lastMoveWaveAt) >= 95*time.Millisecond) {
				a.subsystems.screensaver.fluid.emitWave(evTime, ev.X, ev.Y, 190, 0.20, 0.72)
				a.subsystems.screensaver.lastMoveWaveAt = evTime
				a.subsystems.screensaver.lastMoveWaveX = ev.X
				a.subsystems.screensaver.lastMoveWaveY = ev.Y
			}
		}
		return false
	case ui.InputPointerDown:
		if a.screensaverPointerGuardActive(evTime) || ev.Button != 0 {
			return true
		}
		if !disableMotion {
			a.subsystems.screensaver.aquarium.feed(evTime, ev.X, ev.Y)
			a.subsystems.screensaver.fluid.emitWave(evTime, ev.X, ev.Y, 230, 0.26, 0.85)
		}
		return true
	case ui.InputKeyDown:
		if ev.Key == ui.KeyEscape && ev.Mods == 0 {
			a.stopScreensaver(evTime)
		}
		return true
	case ui.InputText:
		return true
	default:
		return false
	}
}

func (a *app) screensaverView(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barH float32, bar ui.TitleBar) {
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	disableMotion := a.agentMotionDisabled(c)
	surfaceHidden := a.isMainSurfaceHidden(c)
	darkTheme := t.Dark
	now := c.Now()
	winW, winH := c.Size()

	if a.subsystems.screensaver.openedAt.IsZero() {
		a.subsystems.screensaver.openedAt = now
	}

	runningCount, pendingTotal, firstPendingSessID := a.screensaverSessionSummary()
	if a.subsystems.screensaver.prevRunningCount > 0 && runningCount == 0 && pendingTotal == 0 {
		a.subsystems.screensaver.completedAt = now
		if !disableMotion && !surfaceHidden {
			cw, ch := a.subsystems.screensaver.fluid.lastBoxW, a.subsystems.screensaver.fluid.lastBoxH
			if cw <= 0 || ch <= 0 {
				cw, ch = float32(winW), float32(winH)
			}
			if cw > 0 && ch > 0 {
				a.subsystems.screensaver.fluid.emitWave(now, cw*0.5, ch*0.5, max(cw, ch)*0.58, 0.30, 1.15)
				a.subsystems.screensaver.fluid.emitWave(now, cw*0.5, ch*0.5, max(cw, ch)*0.36, 0.20, 0.75)
			}
		}
	} else if runningCount > 0 || pendingTotal > 0 {
		a.subsystems.screensaver.completedAt = time.Time{}
	}
	a.subsystems.screensaver.prevRunningCount = runningCount

	rootLabel := tx.ScreensaverDismissHint()
	if !a.prefs.Interface.ScreensaverShowHUD {
		rootLabel = tx.MenuScreensaver()
	}

	c.OnShortcut(0, ui.KeyEscape, func() {
		a.stopScreensaver(c.Now())
	})
	if mods, key, ok := parseShortcut(a.prefs.Shortcuts.key("client.screensaver")); ok && !(mods == 0 && key == ui.KeyEscape) {
		c.OnShortcut(mods, key, func() {
			a.stopScreensaver(c.Now())
		})
	}
	if mods, key, ok := parseShortcut(a.prefs.Shortcuts.key("client.window.fullscreen.toggle")); ok {
		c.OnShortcut(mods, key, a.toggleScreensaverFullScreen)
	}

	if disableMotion && !surfaceHidden && a.prefs.Interface.ScreensaverShowHUD && a.subsystems.screensaver.clockOverride == "" {
		nextMinute := now.Truncate(time.Minute).Add(time.Minute)
		if rem := nextMinute.Sub(now); rem > 0 {
			c.After(rem)
		}
	}

	layer := ui.Box(c.Key("screensaver-layer")).Clip()
	layerRadius := m.WindowRadius
	if !a.isDesktopPlatform() {
		layerRadius = 0
		layer.Absolute().Top(0).Right(0).Bottom(0).Left(0)
	} else {
		layer.Fill()
	}
	layer.Radius(layerRadius)
	layer.Children(func() {
		root := ui.ButtonBase(c.Key("screensaver-root")).
			Bind(&a.subsystems.screensaver.focusHandle).
			Absolute().
			Fill().
			Radius(layerRadius).
			Clip().
			AutoFocus().
			Label(rootLabel)

		if a.subsystems.screensaver.open && (a.subsystems.screensaver.pendingFocus || !root.Focused()) {
			a.subsystems.screensaver.focusHandle.Focus(c)
			a.subsystems.screensaver.pendingFocus = false
		}

		px, py, over := root.PointerPosition()
		a.subsystems.screensaver.fluid.syncPointer(now, px, py, over)

		root.HandleInput(func(ev ui.InputEvent) bool {
			return a.handleScreensaverInput(c, disableMotion, ev)
		})

		root.Draw(func(pt *ui.Painter, box ui.Rect) {
			a.drawScreensaverFluid(pt, box, darkTheme, p, disableMotion, surfaceHidden)
		})

		if a.isDesktopPlatform() && !a.winLifecycle.fullScreen {
			dragLeft := max(a.effectiveSidebarWidth(winW)+12, float32(bar.Left)+92)
			if winW > 0 && winW < 520 {
				dragLeft = max(float32(bar.Left)+14, 92)
			}
			dragH := max(barH, float32(36))
			ui.Box(c.Key("screensaver-dragbar")).Absolute().Top(0).Left(dragLeft).Right(0).Height(dragH).DragWindow()
		}

		if a.useTouchUI(c) {
			root.Draggable(&a.compactNavB.screensaverDragOffset, ui.DraggableOptions{
				Axis:      ui.Vertical,
				Bounds:    &ui.Rect{Y: -260, H: 260},
				Rigid:     true,
				Snap:      ui.Nearest(ui.Point{}, ui.Point{Y: -220}),
				Animation: a.gestureSheetAnim(c),
			})
			dragY := root.DragOffset().Y
			if !root.Dragging() && a.compactNavB.screensaverDragOffset.Y <= -80 &&
				(!root.Transitioning() || dragY <= -165) {
				a.compactNavB.screensaverDragOffset = ui.Point{}
				layer.Opacity(0)
				a.touchHapticLight(c)
				a.stopScreensaver(now)
				return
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
			a.compactNavB.screensaverDragOffset = ui.Point{}
		}

		if touches := root.Touches(); len(touches) > 0 {
			for _, touch := range touches {
				if touch.Phase == ui.TouchEnded {
					dx := touch.X - touch.StartX
					dy := touch.Y - touch.StartY
					absDX := max(dx, -dx)
					if -dy >= 48 && -dy > 1.5*absDX {
						a.touchHapticLight(c)
						a.stopScreensaver(now)
						break
					}
				}
			}
		}

		if a.prefs.Interface.ScreensaverShowHUD {
			a.renderScreensaverHUD(c, screensaverHUDArgs{
				p: p, tones: tones, tx: tx, now: now, winW: winW,
				running: runningCount, pendingTotal: pendingTotal, firstPendingSessionID: firstPendingSessID,
			})
		}
	})
}

type screensaverHUDArgs struct {
	p                     kit.Palette
	tones                 agentTones
	tx                    locales.Messages
	now                   time.Time
	winW                  float32
	running               int
	pendingTotal          int
	firstPendingSessionID string
}

func (a *app) renderScreensaverHUD(c *ui.Context, args screensaverHUDArgs) {
	p, tones, tx, now, winW, running, pendingTotal, firstPendingSessionID :=
		args.p, args.tones, args.tx, args.now, args.winW, args.running, args.pendingTotal, args.firstPendingSessionID
	vp := a.viewport
	if vp.WindowW == 0 {
		vp = a.updateViewportProfile(c)
	}
	leftPad := max(float32(20), vp.SafeLeft+24)
	rightPad := max(float32(20), vp.SafeRight+24)
	topPad := max(float32(16), vp.SafeTop+16)
	bottomPad := max(float32(20), vp.HWBottom+20)

	statusLabel := tx.ScreensaverIdleStatus()
	dotColor := tones.Secondary.Alpha(0.50)
	textColor := tones.Secondary
	weight := 500
	switch {
	case pendingTotal > 0:
		statusLabel = tx.ScreensaverPendingApprovals(pendingTotal)
		dotColor = p.Warning
		textColor = p.Warning
		weight = 600
	case running > 0:
		statusLabel = tx.ScreensaverRunningSessions(running)
		dotColor = p.Accent
	case !a.subsystems.screensaver.completedAt.IsZero():
		statusLabel = tx.ScreensaverTasksCompleted()
		dotColor = p.Success
	}

	renderCardContent := func() {
		ui.Text(c, a.screensaverClockText(now)).
			FontSize(28).
			FontWeight(600).
			FontFeatures("tnum").
			TextColor(p.Text).
			SingleLine()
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
			Column().AlignItems(ui.Start).
			Padding(13, 21).Radius(13).Gap(5).
			Cursor(ui.CursorPointer).
			Label(statusLabel)
		a.applyPillSurface(card, c, p, 13, kit.TouchHover(c, card) || card.Pressed())
		kit.ApplyTouchPressScale(c, card, 0.96, a.agentMotionDisabled(c))
		card.Border(1, p.Warning.Alpha(0.52))
		card.Children(renderCardContent)
		card.OnClick(func() {
			a.touchHapticMedium(c)
			a.openSessionFromScreensaver(c.Now(), firstPendingSessionID)
		})
	} else {
		card := ui.Column(c.Key("screensaver-hud-card")).
			Absolute().Left(leftPad).Bottom(bottomPad).
			Padding(13, 21).Radius(13).Gap(5).
			AlignItems(ui.Start).
			IgnoreInput(true)
		a.applyPillSurface(card, c, p, 13, false)
		card.Children(renderCardContent)
	}

	touchExit := a.useTouchUI(c)
	if touchExit {
		exitBtn := ui.ButtonBase(c.Key("screensaver-exit-btn")).
			Absolute().Top(topPad).Right(rightPad).
			MinHeight(a.touchControlSize(c, 36)).Padding(0, 14).Radius(18).
			Center().Label(tx.ScreensaverExitButton()).Tooltip(tx.ScreensaverExitButton())
		a.applyPillSurface(exitBtn, c, p, 18, kit.TouchHover(c, exitBtn) || exitBtn.Pressed())
		kit.ApplyTouchPressScale(c, exitBtn, 0.94, a.agentMotionDisabled(c))
		exitBtn.Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.CloseIcon.StandardView(c, p.Text)
				ui.Text(c, tx.ScreensaverExitButton()).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine()
			})
		})
		exitBtn.OnClick(func() {
			a.touchHapticLight(c)
			a.stopScreensaver(c.Now())
		})
	}

	if winW == 0 || winW >= 620 {
		hintText := tx.ScreensaverDismissHint()
		if touchExit {
			hintText = tx.ScreensaverTouchDismissHint()
		}
		hintPill := ui.Row(c.Key("screensaver-hint-pill")).
			Absolute().Right(rightPad).Bottom(bottomPad).
			Height(26).Padding(0, 11).Radius(13).
			AlignItems(ui.Center).
			IgnoreInput(true)
		a.applyPillSurface(hintPill, c, p, 13, false)
		hintPill.Children(func() {
			ui.Text(c, hintText).FontSize(11.5).TextColor(tones.Secondary).SingleLine()
		})
	} else if touchExit {
		// On narrow phones (<620pt), place the dismiss hint cleanly above the bottom-left
		// HUD card instead of right-aligning on the same baseline where both would collide.
		hintPill := ui.Row(c.Key("screensaver-hint-pill")).
			Absolute().Left(leftPad).Bottom(bottomPad+86).
			Height(24).Padding(0, 10).Radius(12).
			AlignItems(ui.Center).
			IgnoreInput(true)
		a.applyPillSurface(hintPill, c, p, 12, false)
		hintPill.Children(func() {
			ui.Text(c, tx.ScreensaverTouchDismissHint()).FontSize(11).TextColor(tones.Secondary).SingleLine()
		})
	}
}
