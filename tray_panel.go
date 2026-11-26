package main

import (
	"math"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/locales"
)

const (
	trayPanelWidth        = 272
	trayPanelRootHeight   = 266
	trayPanelHeight       = trayPanelRootHeight
	traySubmenuWidth      = 268
	traySubmenuHeight     = 210
	trayPanelCornerRadius = 11
	trayPanelPadding      = 5
	trayRowRadius         = 6
	trayHeroRowHeight     = 48
	trayVersionRowHeight  = 42
	trayActionRowHeight   = 26
	trayDividerHeight     = 9 // 4pt top margin + 1pt line + 4pt bottom margin
	trayServerDividerY    = trayPanelPadding + trayHeroRowHeight
	trayCopyFeedbackTTL   = 1600 * time.Millisecond
	traySubmenuCloseGrace = 150 * time.Millisecond
)

type trayPanelState struct {
	win                 *mygo.Window
	subWin              *mygo.Window
	gen                 uint64
	selected            int
	keyboard            bool
	subOpen             bool
	subKeyboard         bool
	subSelected         int
	pointerX, pointerY  float32
	pointerOver         bool
	subPointerX         float32
	subPointerY         float32
	subPointerOver      bool
	subCloseAt          time.Time
	copyVersionsPending bool
	copyLocalPending    bool
	copyAddressPending  bool
	copiedVersionsUntil time.Time
	copiedLocalUntil    time.Time
	copiedAddressUntil  time.Time
}

type traySelectionState struct {
	handles    []ui.Handle
	prevActive int
	lastIdx    int
	initiated  bool
}

type trayMenuItemSpec struct {
	key          string
	label        string
	height       float32
	disabled     bool
	dividerAfter float32
	activate     func(ui.Services)
	render       func(b ui.Element, hovered bool, selAmt, pressAmt float32, fg, muted, badgeFg, badgeBg ui.Color)
}

func (a *app) installTrayPanel() {
	if runtime.GOOS != "darwin" || a.tray == nil {
		return
	}
	a.tray.SetMenu(nil)
	a.tray.OnClick(a.toggleTrayPanel)
	a.tray.OnRightClick(func() {
		a.closeTrayPanel()
		if a.tray == nil {
			return
		}
		a.tray.SetMenu(a.trayMenu())
		defer func() {
			if a.tray != nil {
				a.tray.SetMenu(nil)
			}
		}()
		a.tray.PopUpMenu()
	})
}

func (a *app) resetTrayPanelSession() {
	a.trayPanel.gen++
	a.trayPanel.selected = 0
	a.trayPanel.keyboard = false
	a.trayPanel.subOpen = false
	a.trayPanel.subKeyboard = false
	a.trayPanel.subSelected = 0
	a.trayPanel.pointerOver = false
	a.trayPanel.subPointerOver = false
	a.trayPanel.subCloseAt = time.Time{}
	a.trayPanel.copyVersionsPending = false
	a.trayPanel.copyLocalPending = false
	a.trayPanel.copyAddressPending = false
	a.trayPanel.copiedVersionsUntil = time.Time{}
	a.trayPanel.copiedLocalUntil = time.Time{}
	a.trayPanel.copiedAddressUntil = time.Time{}
}

func (a *app) toggleTrayPanel() {
	if a.tray == nil {
		return
	}
	if a.trayPanel.win != nil && !a.trayPanel.win.IsDestroyed() {
		a.closeTrayPanel()
		return
	}
	a.resetTrayPanelSession()
	w := mygo.NewFlyout(mygo.FlyoutOptions{
		Tray:         a.tray,
		Placement:    mygo.PlacementBottom,
		Gap:          4,
		Width:        trayPanelWidth,
		Height:       trayPanelRootHeight,
		MinWidth:     trayPanelWidth,
		MaxWidth:     trayPanelWidth,
		FitContent:   true,
		Focusable:    true,
		Shadow:       true,
		Vibrancy:     mygo.VibrancyMenu,
		CornerRadius: trayPanelCornerRadius,
		Content:      ui.View(a.trayPanelView),
	})
	a.trayPanel.win = w
	gen := a.trayPanel.gen
	w.OnClosed(func() {
		if sub := a.trayPanel.subWin; sub != nil && a.trayPanel.gen == gen {
			a.trayPanel.subWin = nil
			if !sub.IsDestroyed() {
				sub.Close()
			}
		}
		if a.trayPanel.win == w {
			a.trayPanel.win = nil
			a.trayPanel.subOpen = false
			a.trayPanel.subKeyboard = false
			a.trayPanel.keyboard = false
			a.trayPanel.subCloseAt = time.Time{}
		}
	})
}

func (a *app) closeTrayPanel() {
	a.trayPanel.gen++
	a.trayPanel.subOpen = false
	a.trayPanel.subKeyboard = false
	a.trayPanel.keyboard = false
	a.trayPanel.subCloseAt = time.Time{}
	if sub := a.trayPanel.subWin; sub != nil {
		a.trayPanel.subWin = nil
		if !sub.IsDestroyed() {
			sub.Close()
		}
	}
	if w := a.trayPanel.win; w != nil {
		a.trayPanel.win = nil
		if !w.IsDestroyed() {
			w.Close()
		}
	}
}

func (a *app) refreshTrayPanel() {
	if w := a.trayPanel.win; w != nil && !w.IsDestroyed() {
		w.Invalidate()
	}
	if sub := a.trayPanel.subWin; sub != nil && !sub.IsDestroyed() {
		sub.Invalidate()
	}
}

func (a *app) openTraySubmenu(fromKeyboard bool) {
	wasOpen := a.trayPanel.subOpen
	a.trayPanel.subOpen = true
	a.trayPanel.subCloseAt = time.Time{}
	if fromKeyboard {
		a.trayPanel.keyboard = true
		a.trayPanel.subKeyboard = true
		a.trayPanel.subSelected = a.firstEnabledSubmenuIndex()
	} else if !wasOpen {
		a.trayPanel.subKeyboard = false
	}

	parent := a.trayPanel.win
	gen := a.trayPanel.gen
	if parent != nil && !parent.IsDestroyed() && a.trayPanel.subWin == nil {
		mygo.RunOnMain(func() {
			if a.trayPanel.gen != gen || !a.trayPanel.subOpen || a.trayPanel.win != parent || parent.IsDestroyed() || a.trayPanel.subWin != nil {
				return
			}
			sub := mygo.NewFlyout(mygo.FlyoutOptions{
				Parent:       parent,
				Anchor:       mygo.Rectangle{X: 0, Y: 0, Width: trayPanelWidth, Height: trayPanelPadding + trayHeroRowHeight},
				Placement:    mygo.PlacementRightStart,
				Gap:          4,
				Width:        traySubmenuWidth,
				Height:       traySubmenuHeight,
				MinWidth:     traySubmenuWidth,
				MaxWidth:     traySubmenuWidth,
				FitContent:   true,
				Focusable:    false,
				Shadow:       true,
				Vibrancy:     mygo.VibrancyMenu,
				CornerRadius: trayPanelCornerRadius,
				Content:      ui.View(a.trayServerSubmenuView),
			})
			a.trayPanel.subWin = sub
			sub.OnClosed(func() {
				if a.trayPanel.subWin == sub {
					a.trayPanel.subWin = nil
					a.trayPanel.subPointerOver = false
				}
			})
		})
	}
	a.refreshTrayPanel()
}

func (a *app) closeTraySubmenu() {
	if !a.trayPanel.subOpen && a.trayPanel.subWin == nil && !a.trayPanel.subKeyboard {
		return
	}
	a.trayPanel.subOpen = false
	a.trayPanel.subKeyboard = false
	a.trayPanel.subPointerOver = false
	a.trayPanel.subCloseAt = time.Time{}
	if sub := a.trayPanel.subWin; sub != nil {
		a.trayPanel.subWin = nil
		mygo.RunOnMain(func() {
			if !sub.IsDestroyed() {
				sub.Close()
			}
		})
	}
	a.refreshTrayPanel()
}

func (a *app) armSubmenuCloseGrace(now time.Time) {
	if !a.trayPanel.subOpen || a.trayPanel.subKeyboard {
		return
	}
	if a.trayPanel.subCloseAt.IsZero() {
		a.trayPanel.subCloseAt = now.Add(traySubmenuCloseGrace)
		a.refreshTrayPanel()
	}
}

func (a *app) traySubmenuEnabled() []bool {
	busy := a.server.connecting || a.server.busy || a.server.stopping
	running := a.server.connected && a.server.status.Running
	hasLocal := a.serverLocalEndpoint() != ""
	hasRemote := a.server.status.Network.Address != ""
	return []bool{
		hasLocal,                      // 0: Local Endpoint
		hasRemote,                     // 1: Remote Address
		hasRemote && running && !busy, // 2: Pair…
		!busy,                         // 3: Start / Stop Server…
		running && !busy,              // 4: Restart Server…
		!busy,                         // 5: Reconnect
		true,                          // 6: Server…
	}
}

func (a *app) firstEnabledSubmenuIndex() int {
	for i, ok := range a.traySubmenuEnabled() {
		if ok {
			return i
		}
	}
	return 0
}

func trayMoveEnabled(cur int, delta int, enabled []bool) int {
	n := len(enabled)
	if n == 0 {
		return 0
	}
	if cur < 0 || cur >= n {
		cur = 0
	}
	for step := 1; step <= n; step++ {
		idx := ((cur+delta*step)%n + n) % n
		if enabled[idx] {
			return idx
		}
	}
	return cur
}

func (a *app) trayMoveSelection(delta int) {
	a.trayPanel.keyboard = true
	if a.trayPanel.subOpen && a.trayPanel.subKeyboard {
		a.trayPanel.subSelected = trayMoveEnabled(a.trayPanel.subSelected, delta, a.traySubmenuEnabled())
		a.refreshTrayPanel()
		return
	}
	a.trayPanel.selected = trayMoveEnabled(a.trayPanel.selected, delta, []bool{true, true, true, true, true, true, true})
	a.refreshTrayPanel()
}

func (a *app) writeTrayClipboard(services ui.Services, text string) {
	services.WriteClipboard(text)
	if a.trayPanel.win != nil {
		mygo.Clipboard.WriteText(text)
	}
}

func (a *app) tickTrayTimers(c *ui.Context, now time.Time) (versionsCopied, localCopied, addressCopied bool) {
	if a.trayPanel.copyVersionsPending {
		a.trayPanel.copiedVersionsUntil = now.Add(trayCopyFeedbackTTL)
		a.trayPanel.copyVersionsPending = false
	}
	if a.trayPanel.copyLocalPending {
		a.trayPanel.copiedLocalUntil = now.Add(trayCopyFeedbackTTL)
		a.trayPanel.copyLocalPending = false
	}
	if a.trayPanel.copyAddressPending {
		a.trayPanel.copiedAddressUntil = now.Add(trayCopyFeedbackTTL)
		a.trayPanel.copyAddressPending = false
	}
	versionsCopied = !a.trayPanel.copiedVersionsUntil.IsZero() && now.Before(a.trayPanel.copiedVersionsUntil)
	localCopied = !a.trayPanel.copiedLocalUntil.IsZero() && now.Before(a.trayPanel.copiedLocalUntil)
	addressCopied = !a.trayPanel.copiedAddressUntil.IsZero() && now.Before(a.trayPanel.copiedAddressUntil)
	if versionsCopied {
		c.After(a.trayPanel.copiedVersionsUntil.Sub(now))
	}
	if localCopied {
		c.After(a.trayPanel.copiedLocalUntil.Sub(now))
	}
	if addressCopied {
		c.After(a.trayPanel.copiedAddressUntil.Sub(now))
	}

	if a.trayPanel.subOpen && !a.trayPanel.subKeyboard && !a.trayPanel.subCloseAt.IsZero() {
		if a.trayPanel.subPointerOver {
			a.trayPanel.subCloseAt = time.Time{}
		} else if !now.Before(a.trayPanel.subCloseAt) {
			a.closeTraySubmenu()
		} else {
			c.After(a.trayPanel.subCloseAt.Sub(now))
		}
	}
	return versionsCopied, localCopied, addressCopied
}

func (a *app) trayPanelView(c *ui.Context) {
	t, p, _ := a.applyTheme(c)
	tx := a.tx(c)
	now := c.Now()
	versionsCopied, _, _ := a.tickTrayTimers(c, now)

	x, y, over := c.Root().PointerPosition()
	moved := over && (!a.trayPanel.pointerOver || x != a.trayPanel.pointerX || y != a.trayPanel.pointerY)
	exited := !over && a.trayPanel.pointerOver
	if moved {
		a.trayPanel.keyboard = false
		a.trayPanel.subKeyboard = false
		if y >= trayServerDividerY && a.trayPanel.subOpen {
			a.closeTraySubmenu()
		}
	}
	if exited && a.trayPanel.subOpen && !a.trayPanel.subKeyboard && !a.trayPanel.subPointerOver {
		a.armSubmenuCloseGrace(now)
	}
	a.trayPanel.pointerX, a.trayPanel.pointerY, a.trayPanel.pointerOver = x, y, over

	c.Root().Radius(trayPanelCornerRadius).Clip()
	if c.Vibrancy() {
		c.Root().Background(ui.Transparent)
	} else {
		c.Root().Background(p.Canvas)
	}

	instant := a.motion == int(motionOff)
	reduced := c.Preferences().ReduceMotion
	noSpatial := instant || reduced

	busy := a.server.connecting || a.server.stopping || a.server.busy
	statusText := a.trayPanelServerStatusText(tx, now)
	if !busy && !a.server.connected && a.server.lastErr != "" {
		// The tray panel is the only surface when Kong lives in the menu bar, so
		// a failed start or reconnect shows its reason here instead of only in
		// Settings. The line ellipsizes; Settings keeps the full error.
		statusText = strings.TrimSpace(displayHomeText(a.server.lastErr))
		if i := strings.IndexByte(statusText, '\n'); i >= 0 {
			statusText = strings.TrimSpace(statusText[:i])
		}
	}
	serverVersion := a.server.status.Version
	if serverVersion == "" {
		serverVersion = tx.ServerNotStarted()
	}

	selBg, selFg, selMuted := traySelectionColors(t.Dark, p)
	dotBase, dotHi := a.trayStatusDotColors(p, selBg)
	dividerColor := trayDividerColor(t.Dark, c.Vibrancy(), c.Preferences().HighContrast, p)

	openKong := func(ui.Services) {
		a.closeTrayPanel()
		a.openMainWindow()
	}
	toggleScreensaverItem := func(ui.Services) {
		a.closeTrayPanel()
		a.toggleScreensaver()
	}
	screensaverLabel := tx.MenuScreensaver()
	if a.screensaver.open {
		screensaverLabel = tx.TrayExitScreensaver()
	}
	screensaverShortcut := shortcutDisplay(a.prefs.Shortcuts.key("client.screensaver"))
	updateLabel := tx.MenuCheckUpdates()
	if a.updater.phase == updatePhaseReady {
		updateLabel = tx.MenuRestartToUpdate()
	}
	updateShortcut := shortcutDisplay(a.prefs.Shortcuts.key("client.update.check"))
	checkUpdates := func(ui.Services) {
		a.closeTrayPanel()
		a.triggerTrayUpdateAction()
	}
	openSettings := func(ui.Services) {
		a.closeTrayPanel()
		a.backgrounded = false
		a.updateDockVisibility()
		a.openSettings()
	}
	quitApp := func(ui.Services) {
		a.closeTrayPanel()
		a.quitFromTray()
	}
	copyVersions := func(services ui.Services) {
		a.writeTrayClipboard(services, a.versionClipboardText(tx.ServerNotStarted()))
		a.trayPanel.copyVersionsPending = true
		a.refreshTrayPanel()
	}

	c.OnShortcut(0, ui.KeyDown, func() { a.trayMoveSelection(1) })
	c.OnShortcut(0, ui.KeyUp, func() { a.trayMoveSelection(-1) })
	c.OnShortcut(0, ui.KeyRight, func() {
		if (!a.trayPanel.subOpen || !a.trayPanel.subKeyboard) && a.trayPanel.selected == 0 {
			a.openTraySubmenu(true)
		}
	})
	c.OnShortcut(0, ui.KeyLeft, func() {
		if a.trayPanel.subOpen {
			a.trayPanel.keyboard = true
			a.trayPanel.selected = 0
			a.closeTraySubmenu()
		}
	})
	c.OnShortcut(0, ui.KeyBackspace, func() {
		if a.trayPanel.subOpen {
			a.trayPanel.keyboard = true
			a.trayPanel.selected = 0
			a.closeTraySubmenu()
		}
	})
	c.OnShortcut(0, ui.KeyEscape, func() {
		if a.trayPanel.subOpen {
			a.trayPanel.keyboard = true
			a.trayPanel.selected = 0
			a.closeTraySubmenu()
			return
		}
		a.closeTrayPanel()
	})
	activateSelected := func() {
		if a.trayPanel.subOpen && a.trayPanel.subKeyboard {
			subItems := a.traySubmenuActions(tx)
			idx := a.trayPanel.subSelected
			if idx >= 0 && idx < len(subItems) && !subItems[idx].disabled {
				subItems[idx].activate(c.Services())
			}
			return
		}
		switch a.trayPanel.selected {
		case 0:
			a.closeTrayPanel()
			a.showDevicesSettings()
		case 1:
			copyVersions(c.Services())
		case 2:
			openKong(c.Services())
		case 3:
			toggleScreensaverItem(c.Services())
		case 4:
			checkUpdates(c.Services())
		case 5:
			openSettings(c.Services())
		case 6:
			quitApp(c.Services())
		}
	}
	c.OnShortcut(0, ui.KeyEnter, activateSelected)
	c.OnShortcut(0, ui.KeySpace, activateSelected)
	if mods, key, ok := parseShortcut(a.prefs.Shortcuts.key("client.screensaver")); ok {
		c.OnShortcut(mods, key, func() { toggleScreensaverItem(c.Services()) })
	}
	c.OnShortcut(ui.Super, ui.KeyComma, func() { openSettings(c.Services()) })
	c.OnShortcut(ui.Super, ui.KeyQ, func() { quitApp(c.Services()) })

	// 6 full-row pill slots mapped across 4 logical sections:
	// [0] Kong Server > (with divider after)
	// [passive Version block sits between 0 and 1]
	// [1] Open Kong
	// [2] Screensaver (with divider after)
	// [3] Check for Updates…
	// [4] Settings… (with divider after)
	// [5] Quit Kong
	fullSpecs := []trayMenuItemSpec{
		{
			key:          "tray-panel-server",
			label:        tx.ServerTitle(),
			height:       trayHeroRowHeight,
			dividerAfter: 4,
			activate: func(ui.Services) {
				a.closeTrayPanel()
				a.showDevicesSettings()
			},
			render: func(b ui.Element, hovered bool, selAmt, _ float32, fg, muted, _, _ ui.Color) {
				dot := dotBase.Mix(dotHi, selAmt)
				dotHalo := dot.Alpha(0.22 + 0.08*selAmt)
				chevTarget := float32(0)
				if hovered || a.trayPanel.subOpen {
					chevTarget = 1.5
				}
				var chevronShift float32
				if noSpatial {
					chevronShift = b.Jump("chev-x", chevTarget)
				} else {
					chevronShift = b.AnimateTo("chev-x", chevTarget, motionMicroAnim(motionMode(a.motion)))
				}
				b.Padding(0, 9).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Image(c, a.currentAppIconBadge()).Size(32, 32)
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, tx.ServerTitle()).FontSize(13).FontWeight(600).SingleLine().TextColor(fg)
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							a.trayStatusDot(c, dot, dotHalo, busy, now)
							ui.Text(c, statusText).FontSize(11).SingleLine().TextColor(muted)
						})
					})
					ui.Box(c).Translate(chevronShift, 0).Center().Children(func() {
						forwardIcon.standardView(c, muted)
					})
				})
			},
		},
		{
			key:      "tray-panel-open",
			label:    tx.TrayOpenKong(),
			height:   trayActionRowHeight,
			activate: openKong,
			render: func(b ui.Element, _ bool, _, _ float32, fg, muted, _, _ ui.Color) {
				trayActionContent(c, b, tx.TrayOpenKong(), "", fg, muted)
			},
		},
		{
			key:          "tray-panel-screensaver",
			label:        screensaverLabel,
			height:       trayActionRowHeight,
			dividerAfter: 4,
			activate:     toggleScreensaverItem,
			render: func(b ui.Element, _ bool, _, _ float32, fg, muted, _, _ ui.Color) {
				trayActionContent(c, b, screensaverLabel, screensaverShortcut, fg, muted)
			},
		},
		{
			key:      "tray-panel-updates",
			label:    updateLabel,
			height:   trayActionRowHeight,
			activate: checkUpdates,
			render: func(b ui.Element, _ bool, _, _ float32, fg, muted, _, _ ui.Color) {
				trayActionContent(c, b, updateLabel, updateShortcut, fg, muted)
			},
		},
		{
			key:          "tray-panel-settings",
			label:        tx.SettingsEllipsis(),
			height:       trayActionRowHeight,
			dividerAfter: 4,
			activate:     openSettings,
			render: func(b ui.Element, _ bool, _, _ float32, fg, muted, _, _ ui.Color) {
				trayActionContent(c, b, tx.SettingsEllipsis(), "⌘,", fg, muted)
			},
		},
		{
			key:      "tray-panel-quit",
			label:    tx.TrayQuitKong(),
			height:   trayActionRowHeight,
			activate: quitApp,
			render: func(b ui.Element, _ bool, _, _ float32, fg, muted, _, _ ui.Color) {
				trayActionContent(c, b, tx.TrayQuitKong(), "⌘Q", fg, muted)
			},
		},
	}

	rootKeyForPill := [6]int{0, 2, 3, 4, 5, 6}
	pillForRootKey := func(k int) int {
		switch k {
		case 0:
			return 0
		case 2:
			return 1
		case 3:
			return 2
		case 4:
			return 3
		case 5:
			return 4
		case 6:
			return 5
		default:
			return -1
		}
	}

	rootEnterTr := ui.ElementTransition{}
	switch {
	case noSpatial:
		rootEnterTr.Duration = -1
	case a.motion == int(motionNatural):
		rootEnterTr.Animation = &ui.Animation{Spring: ui.SpringOptions{Duration: 170 * time.Millisecond, Bounce: 0}}
		rootEnterTr.Enter = &ui.Motion{Y: -5, Scale: 0.98, Opacity: 0}
	case a.motion == int(motionOverdrive):
		rootEnterTr.Animation = &ui.Animation{Spring: ui.SpringOptions{Duration: 135 * time.Millisecond, Bounce: 0.14}}
		rootEnterTr.Enter = &ui.Motion{Y: -5, Scale: 0.98, Opacity: 0}
	default:
		rootEnterTr.Duration = 130 * time.Millisecond
		rootEnterTr.Ease = motionEaseOut
		rootEnterTr.Enter = &ui.Motion{Y: -5, Scale: 0.98, Opacity: 0}
	}
	rootCol := ui.Column(c.Key("tray-root-col")).FillWidth().Padding(trayPanelPadding).Gap(0).
		TransformOrigin(0.5, 0).Transition(rootEnterTr)
	st := ui.Local(rootCol, "sel", func() traySelectionState {
		return traySelectionState{prevActive: -1}
	})
	if len(st.handles) != len(fullSpecs) {
		st.handles = make([]ui.Handle, len(fullSpecs))
	}

	var (
		selPos   float32
		selAlpha float32
		pressAmt = make([]float32, len(fullSpecs))
		btns     = make([]ui.Element, len(fullSpecs))
	)

	rootCol.Children(func() {
		hovered := make([]bool, len(fullSpecs))
		pressed := make([]bool, len(fullSpecs))
		hoveredSlot := -1

		// Helper to create one full-row button and wire hover/click/press.
		makeFullRow := func(slot int) ui.Element {
			item := fullSpecs[slot]
			b := ui.ButtonBase(c.Key(item.key)).
				Bind(&st.handles[slot]).
				Label(item.label).
				Height(item.height).
				FillWidth().
				Shrink(0).
				Radius(trayRowRadius)
			rk := rootKeyForPill[slot]
			it := item
			b.OnClick(func() {
				a.trayPanel.keyboard = false
				a.trayPanel.subKeyboard = false
				a.trayPanel.selected = rk
				it.activate(c.Services())
			})
			if b.Hovered() {
				hovered[slot] = true
				hoveredSlot = slot
			}
			if b.Pressed() {
				pressed[slot] = true
			}
			btns[slot] = b
			return b
		}

		// Zone 1: Kong Server >
		makeFullRow(0)
		if hovered[0] && moved {
			a.openTraySubmenu(false)
		}
		if hovered[0] && a.trayPanel.subOpen {
			a.trayPanel.subCloseAt = time.Time{}
		}
		ui.Box(c).Height(1).Shrink(0).Margin(4, 9).Background(dividerColor)

		// Zone 2: Passive Version Info Metadata Block + Compact Inline CopyButton
		versionRow := ui.Row(c.Key("tray-version-block")).
			Height(trayVersionRowHeight).
			FillWidth().
			Shrink(0).
			Padding(0, 9).
			Gap(8).
			AlignItems(ui.Center)
		var copyBtn ui.Element
		versionRow.Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				trayPanelVersionRow(c, p.Text, p.Muted, "Kong", a.appVersion())
				trayPanelVersionRow(c, p.Text, p.Muted, "Kong Server", serverVersion)
			})
			copyBtn = ui.ButtonBase(c.Key("tray-panel-versions")).
				Label(tx.ServerCopyVersions()).
				Tooltip(tx.ServerCopyVersions()).
				Shrink(0).
				Radius(trayRowRadius).
				Center().
				OnClick(func() {
					a.trayPanel.keyboard = false
					a.trayPanel.subKeyboard = false
					a.trayPanel.selected = 1
					copyVersions(c.Services())
				})
		})

		// Divider below Version metadata
		ui.Box(c).Height(1).Shrink(0).Margin(4, 9).Background(dividerColor)

		// Zone 3a: Open Kong & Screensaver
		makeFullRow(1)
		makeFullRow(2)
		ui.Box(c).Height(1).Shrink(0).Margin(4, 9).Background(dividerColor)

		// Zone 3b: Check for Updates… & Settings…
		makeFullRow(3)
		makeFullRow(4)
		ui.Box(c).Height(1).Shrink(0).Margin(4, 9).Background(dividerColor)

		// Zone 4: Quit Kong
		makeFullRow(5)

		// Determine active full-row pill slot (passive version block never gets full-row pill!).
		activeSlot := -1
		switch {
		case a.trayPanel.subOpen:
			activeSlot = 0
		case a.trayPanel.keyboard:
			activeSlot = pillForRootKey(a.trayPanel.selected)
		case hoveredSlot >= 0:
			activeSlot = hoveredSlot
			a.trayPanel.selected = rootKeyForPill[hoveredSlot]
		}

		// Check cross-section glide eligibility: only Slots 1 ↔ 2 and Slots 3 ↔ 4 share a section without dividers.
		canGlide := func(from, to int) bool {
			return traySameSection(fullSpecs, from, to)
		}
		selPos, selAlpha = a.stepTraySelectionAnim(rootCol, st, activeSlot, canGlide, instant, reduced, noSpatial)

		for i, item := range fullSpecs {
			pressAmt[i] = applyTrayRowPress(btns[i], pressed[i], false, noSpatial)
			selAmt := trayRowSelAmt(i, selPos, selAlpha, false)
			fg := p.Text.Mix(selFg, selAmt)
			muted := p.Muted.Mix(selMuted, selAmt)
			it := item
			slot := i
			btns[slot].Children(func() {
				it.render(btns[slot], hovered[slot], selAmt, pressAmt[slot], fg, muted, ui.Color{}, ui.Color{})
			})
		}

		// Render dedicated CopyButton state (independent hover pill / keyboard accent / ✓ Copied badge).
		copyHover := copyBtn.Hovered()
		copyPressTarget := boolToFloat(copyBtn.Pressed())
		var copyPress float32
		if noSpatial {
			copyPress = copyBtn.Jump("copy-press", copyPressTarget)
		} else {
			anim := motionPressReleaseAnim(motionMode(a.motion))
			if copyBtn.Pressed() {
				anim = motionPressDownAnim(motionMode(a.motion))
			}
			copyPress = copyBtn.AnimateTo("copy-press", copyPressTarget, anim)
		}
		if copyPress > 0.001 {
			s := 1 - 0.06*copyPress
			copyBtn.Scale(s, s)
		}
		if !noSpatial {
			copyBtn.Transition(ui.ElementTransition{Size: true, Colors: true, Duration: 140 * time.Millisecond, Ease: motionEaseOut})
		}
		copyKeyFocused := !a.trayPanel.subOpen && a.trayPanel.keyboard && a.trayPanel.selected == 1
		if versionsCopied {
			copyBtn.Height(22).Padding(0, 8).Radius(11).Gap(4).Background(p.Success.Alpha(0.12)).Children(func() {
				applyIconSwapTransition(c, copiedIcon.standardView(c, p.Success))
				ui.Text(c, tx.ServerCopied()).FontSize(11).FontWeight(500).SingleLine().TextColor(p.Success)
			})
		} else {
			bg := ui.Transparent
			iconCol := p.Muted
			switch {
			case copyKeyFocused:
				bg = selBg
				iconCol = selFg
			case copyHover:
				if t.Dark {
					bg = ui.RGBA(255, 255, 255, 0.11)
				} else {
					bg = p.Text.Alpha(0.08)
				}
				iconCol = p.Text
			}
			copyBtn.Size(26, 26).Background(bg).Children(func() {
				applyIconSwapTransition(c, copyIcon.standardView(c, iconCol))
			})
		}
	})

	fallbackY := []float32{
		trayPanelPadding,
		trayPanelPadding + trayHeroRowHeight + trayDividerHeight + trayVersionRowHeight + trayDividerHeight,
		trayPanelPadding + trayHeroRowHeight + trayDividerHeight + trayVersionRowHeight + trayDividerHeight + trayActionRowHeight,
		trayPanelPadding + trayHeroRowHeight + trayDividerHeight + trayVersionRowHeight + trayDividerHeight + 2*trayActionRowHeight + trayDividerHeight,
		trayPanelPadding + trayHeroRowHeight + trayDividerHeight + trayVersionRowHeight + trayDividerHeight + 2*trayActionRowHeight + trayDividerHeight + trayActionRowHeight,
		trayPanelPadding + trayHeroRowHeight + trayDividerHeight + trayVersionRowHeight + trayDividerHeight + 2*trayActionRowHeight + trayDividerHeight + 2*trayActionRowHeight + trayDividerHeight,
	}
	fallbackH := []float32{trayHeroRowHeight, trayActionRowHeight, trayActionRowHeight, trayActionRowHeight, trayActionRowHeight, trayActionRowHeight}
	drawTraySelectionPill(c, rootCol, st, selPos, selAlpha, selBg, pressAmt, fallbackY, fallbackH, t.Dark)
}

func (a *app) trayServerSubmenuView(c *ui.Context) {
	t, p, _ := a.applyTheme(c)
	tx := a.tx(c)
	now := c.Now()
	_, localCopied, addressCopied := a.tickTrayTimers(c, now)

	x, y, over := c.Root().PointerPosition()
	moved := over && (!a.trayPanel.subPointerOver || x != a.trayPanel.subPointerX || y != a.trayPanel.subPointerY)
	exited := !over && a.trayPanel.subPointerOver
	a.trayPanel.subPointerX, a.trayPanel.subPointerY, a.trayPanel.subPointerOver = x, y, over
	if over {
		a.trayPanel.subCloseAt = time.Time{}
	}
	if moved {
		a.trayPanel.keyboard = false
		a.trayPanel.subKeyboard = false
		a.trayPanel.subOpen = true
	}
	if exited && a.trayPanel.subOpen && !a.trayPanel.subKeyboard && !(a.trayPanel.pointerOver && a.trayPanel.pointerY < trayServerDividerY) {
		a.armSubmenuCloseGrace(now)
	}

	c.Root().Radius(trayPanelCornerRadius).Clip()
	if c.Vibrancy() {
		c.Root().Background(ui.Transparent)
	} else {
		c.Root().Background(p.Canvas)
	}

	instant := a.motion == int(motionOff)
	reduced := c.Preferences().ReduceMotion
	noSpatial := instant || reduced

	enterTr := ui.ElementTransition{}
	switch {
	case noSpatial:
		enterTr.Duration = -1
	case a.motion == int(motionNatural):
		enterTr.Animation = &ui.Animation{Spring: ui.SpringOptions{Duration: 170 * time.Millisecond, Bounce: 0}}
		enterTr.Enter = &ui.Motion{X: -6, Scale: 0.98, Opacity: 0}
	case a.motion == int(motionOverdrive):
		enterTr.Animation = &ui.Animation{Spring: ui.SpringOptions{Duration: 135 * time.Millisecond, Bounce: 0.14}}
		enterTr.Enter = &ui.Motion{X: -6, Scale: 0.98, Opacity: 0}
	default:
		enterTr.Duration = 130 * time.Millisecond
		enterTr.Ease = motionEaseOut
		enterTr.Enter = &ui.Motion{X: -6, Scale: 0.98, Opacity: 0}
	}

	items := a.traySubmenuItems(c, t, p, tx, localCopied, addressCopied)
	if a.trayPanel.subSelected < 0 || a.trayPanel.subSelected >= len(items) || items[a.trayPanel.subSelected].disabled {
		a.trayPanel.subSelected = a.firstEnabledSubmenuIndex()
	}

	// Support keyboard controls even if submenu Tester or child window receives keys directly.
	c.OnShortcut(0, ui.KeyDown, func() {
		a.trayPanel.subOpen = true
		a.trayPanel.subKeyboard = true
		a.trayMoveSelection(1)
	})
	c.OnShortcut(0, ui.KeyUp, func() {
		a.trayPanel.subOpen = true
		a.trayPanel.subKeyboard = true
		a.trayMoveSelection(-1)
	})
	c.OnShortcut(0, ui.KeyLeft, func() {
		a.trayPanel.keyboard = true
		a.trayPanel.selected = 0
		a.closeTraySubmenu()
	})
	c.OnShortcut(0, ui.KeyBackspace, func() {
		a.trayPanel.keyboard = true
		a.trayPanel.selected = 0
		a.closeTraySubmenu()
	})
	c.OnShortcut(0, ui.KeyEscape, func() {
		a.trayPanel.selected = 0
		a.closeTraySubmenu()
	})
	activateSub := func() {
		subActions := a.traySubmenuActions(tx)
		idx := a.trayPanel.subSelected
		if idx >= 0 && idx < len(subActions) && !subActions[idx].disabled {
			subActions[idx].activate(c.Services())
		}
	}
	c.OnShortcut(0, ui.KeyEnter, activateSub)
	c.OnShortcut(0, ui.KeySpace, activateSub)

	subCol := ui.Column(c.Key("tray-submenu-col")).FillWidth().Padding(trayPanelPadding).Gap(0).Transition(enterTr)
	st := ui.Local(subCol, "sel", func() traySelectionState {
		return traySelectionState{prevActive: -1}
	})
	if len(st.handles) != len(items) {
		st.handles = make([]ui.Handle, len(items))
	}

	selBg, selFg, selMuted := traySelectionColors(t.Dark, p)
	dividerColor := trayDividerColor(t.Dark, c.Vibrancy(), c.Preferences().HighContrast, p)

	var (
		selPos   float32
		selAlpha float32
		pressAmt = make([]float32, len(items))
		btns     = make([]ui.Element, len(items))
	)

	subCol.Children(func() {
		hovered := make([]bool, len(items))
		pressed := make([]bool, len(items))
		hoveredIdx := -1

		for i, item := range items {
			b := ui.ButtonBase(c.Key(item.key)).
				Bind(&st.handles[i]).
				Label(item.label).
				Height(item.height).
				FillWidth().
				Shrink(0).
				Radius(trayRowRadius)
			if item.disabled {
				b.Disabled(true)
			} else {
				it := item
				idx := i
				b.OnClick(func() {
					a.trayPanel.keyboard = false
					a.trayPanel.subKeyboard = false
					a.trayPanel.subSelected = idx
					it.activate(c.Services())
				})
				if b.Hovered() {
					hovered[i] = true
					hoveredIdx = i
				}
				if b.Pressed() {
					pressed[i] = true
				}
			}
			btns[i] = b
			if item.dividerAfter > 0 {
				ui.Box(c).Height(1).Shrink(0).Margin(item.dividerAfter, 9).Background(dividerColor)
			}
		}

		activeIdx := -1
		if a.trayPanel.subKeyboard {
			if idx := a.trayPanel.subSelected; idx >= 0 && idx < len(items) && !items[idx].disabled {
				activeIdx = idx
			}
		} else if hoveredIdx >= 0 {
			activeIdx = hoveredIdx
			a.trayPanel.subSelected = hoveredIdx
		}

		canGlide := func(from, to int) bool {
			return traySameSection(items, from, to)
		}
		selPos, selAlpha = a.stepTraySelectionAnim(subCol, st, activeIdx, canGlide, instant, reduced, noSpatial)

		for i, item := range items {
			pressAmt[i] = applyTrayRowPress(btns[i], pressed[i], item.disabled, noSpatial)
			selAmt := trayRowSelAmt(i, selPos, selAlpha, item.disabled)
			fg := p.Text.Mix(selFg, selAmt)
			muted := p.Muted.Mix(selMuted, selAmt)
			badgeFg := p.Success.Mix(selFg, selAmt)
			badgeBg := p.Success.Alpha(0.14).Mix(selFg.Alpha(0.18), selAmt)
			it := item
			idx := i
			btns[idx].Children(func() {
				it.render(btns[idx], hovered[idx], selAmt, pressAmt[idx], fg, muted, badgeFg, badgeBg)
			})
		}
	})

	fallbackY := make([]float32, len(items))
	fallbackH := make([]float32, len(items))
	yOff := float32(trayPanelPadding)
	for i, it := range items {
		fallbackY[i] = yOff
		fallbackH[i] = it.height
		yOff += it.height
		if it.dividerAfter > 0 {
			yOff += 1 + 2*it.dividerAfter
		}
	}
	drawTraySelectionPill(c, subCol, st, selPos, selAlpha, selBg, pressAmt, fallbackY, fallbackH, t.Dark)
}

func (a *app) traySubmenuActions(tx locales.Messages) []trayMenuItemSpec {
	busy := a.server.connecting || a.server.busy || a.server.stopping
	running := a.server.connected && a.server.status.Running
	isLocalUnix := a.canOpenInLocalHostShell(localServerID)
	localEndpoint := a.serverLocalEndpoint()
	address := a.server.status.Network.Address

	toggleLabel := tx.ServerStart()
	toggleAction := a.connectServerAsync
	toggleDisabled := busy || !isLocalUnix
	if running {
		toggleLabel = tx.ServerStop()
		toggleAction = a.confirmStopServer
		toggleDisabled = busy || !isLocalUnix
	}

	return []trayMenuItemSpec{
		{
			key:      "tray-sub-local",
			label:    tx.ServerLocalEndpoint(),
			height:   trayActionRowHeight,
			disabled: localEndpoint == "",
			activate: func(services ui.Services) {
				if localEndpoint == "" {
					return
				}
				a.writeTrayClipboard(services, localEndpoint)
				a.trayPanel.copyLocalPending = true
				a.refreshTrayPanel()
			},
		},
		{
			key:      "tray-sub-remote",
			label:    tx.ServerRemoteAddress(),
			height:   trayActionRowHeight,
			disabled: address == "",
			activate: func(services ui.Services) {
				if address == "" {
					return
				}
				a.writeTrayClipboard(services, address)
				a.trayPanel.copyAddressPending = true
				a.refreshTrayPanel()
			},
		},
		{
			key:          "tray-sub-pair",
			label:        tx.ServerPair() + "…",
			height:       trayActionRowHeight,
			disabled:     !a.canPairServer(),
			dividerAfter: 4,
			activate: func(ui.Services) {
				a.closeTrayPanel()
				a.showDevicesSettings()
				a.createServerPairing()
			},
		},
		{
			key:      "tray-sub-toggle",
			label:    toggleLabel,
			height:   trayActionRowHeight,
			disabled: toggleDisabled,
			activate: func(ui.Services) {
				// Starting keeps the panel open so its hero row can show the
				// connecting state and a failure reason. Stopping needs the
				// confirmation dialog, which opens in Settings.
				if running {
					a.closeTrayPanel()
				}
				toggleAction()
			},
		},
		{
			key:      "tray-sub-restart",
			label:    tx.ServerRestart(),
			height:   trayActionRowHeight,
			disabled: !running || busy || !isLocalUnix,
			activate: func(ui.Services) {
				a.closeTrayPanel()
				a.confirmRestartServer()
			},
		},
		{
			key:          "tray-sub-reconnect",
			label:        tx.ServerReconnect(),
			height:       trayActionRowHeight,
			disabled:     busy,
			dividerAfter: 4,
			activate: func(ui.Services) {
				// Keep the panel open: its hero row reports connecting and any
				// failure, instead of closing the only visible surface.
				a.connectServerAsync()
			},
		},
		{
			key:    "tray-sub-settings",
			label:  tx.CatDevices() + "…",
			height: trayActionRowHeight,
			activate: func(ui.Services) {
				a.closeTrayPanel()
				a.showDevicesSettings()
			},
		},
	}
}

func (a *app) traySubmenuItems(c *ui.Context, _ *ui.Theme, p uiPalette, tx locales.Messages, localCopied, addressCopied bool) []trayMenuItemSpec {
	busy := a.server.connecting || a.server.busy || a.server.stopping
	running := a.server.connected && a.server.status.Running
	localEndpoint := a.serverLocalEndpoint()
	address := a.server.status.Network.Address

	toggleLabel := tx.ServerStart()
	if running {
		toggleLabel = tx.ServerStop()
	}

	items := a.traySubmenuActions(tx)
	items[0].render = func(b ui.Element, _ bool, _, _ float32, fg, muted, badgeFg, badgeBg ui.Color) {
		trayEndpointRow(c, b, tx.ServerLocalEndpoint(), displayHomePath(localEndpoint), tx.ServerNotAvailable(), tx.ServerCopied(), localCopied, fg, muted, badgeFg, badgeBg)
	}
	items[1].render = func(b ui.Element, _ bool, _, _ float32, fg, muted, badgeFg, badgeBg ui.Color) {
		trayEndpointRow(c, b, tx.ServerRemoteAddress(), address, tx.ServerNotAvailable(), tx.ServerCopied(), addressCopied, fg, muted, badgeFg, badgeBg)
	}
	items[2].render = func(b ui.Element, _ bool, _, _ float32, fg, muted, _, _ ui.Color) {
		trayActionContent(c, b, tx.ServerPair()+"…", "", fg, muted)
	}
	items[3].render = func(b ui.Element, _ bool, selAmt, _ float32, fg, muted, _, _ ui.Color) {
		labelColor := fg
		if running && !busy {
			labelColor = p.Danger.Mix(fg, selAmt)
		}
		trayActionContent(c, b, toggleLabel, "", labelColor, muted)
	}
	items[4].render = func(b ui.Element, _ bool, _, _ float32, fg, muted, _, _ ui.Color) {
		trayActionContent(c, b, tx.ServerRestart(), "", fg, muted)
	}
	items[5].render = func(b ui.Element, _ bool, _, _ float32, fg, muted, _, _ ui.Color) {
		trayActionContent(c, b, tx.ServerReconnect(), "", fg, muted)
	}
	items[6].render = func(b ui.Element, _ bool, _, _ float32, fg, muted, _, _ ui.Color) {
		trayActionContent(c, b, tx.CatDevices()+"…", "", fg, muted)
	}
	return items
}

func (a *app) stepTraySelectionAnim(col ui.Element, st *traySelectionState, activeIdx int, canGlide func(from, to int) bool, instant, reduced, noSpatial bool) (selPos, selAlpha float32) {
	glideAnim := ui.Animation{Duration: 90 * time.Millisecond, Ease: motionEaseOut}
	switch motionMode(a.motion) {
	case motionNatural:
		glideAnim = ui.Animation{Spring: ui.SpringOptions{Duration: 135 * time.Millisecond, Bounce: 0}}
	case motionOverdrive:
		glideAnim = ui.Animation{Spring: ui.SpringOptions{Duration: 115 * time.Millisecond, Bounce: 0.12}}
	}
	fadeAnim := ui.Animation{Duration: 85 * time.Millisecond, Ease: motionEaseOut, NonMotion: true}

	switch {
	case !st.initiated:
		if activeIdx >= 0 {
			selPos = col.Jump("selPos", float32(activeIdx))
			selAlpha = col.Jump("selAlpha", 1)
		} else {
			selPos = col.Jump("selPos", 0)
			selAlpha = col.Jump("selAlpha", 0)
		}
	case instant || reduced:
		if activeIdx >= 0 {
			selPos = col.Jump("selPos", float32(activeIdx))
			selAlpha = col.Jump("selAlpha", 1)
		} else {
			selPos = col.Jump("selPos", float32(st.lastIdx))
			selAlpha = col.Jump("selAlpha", 0)
		}
	case activeIdx >= 0:
		if st.prevActive < 0 || noSpatial || !canGlide(st.prevActive, activeIdx) {
			selPos = col.Jump("selPos", float32(activeIdx))
		} else {
			selPos = col.AnimateTo("selPos", float32(activeIdx), glideAnim)
		}
		selAlpha = col.AnimateTo("selAlpha", 1, fadeAnim)
	default:
		selPos = col.AnimateTo("selPos", float32(st.lastIdx), glideAnim)
		selAlpha = col.AnimateTo("selAlpha", 0, fadeAnim)
	}

	st.initiated = true
	st.prevActive = activeIdx
	if activeIdx >= 0 {
		st.lastIdx = activeIdx
	}
	return selPos, selAlpha
}

func applyTrayRowPress(b ui.Element, isPressed, disabled, noSpatial bool) float32 {
	if disabled {
		return 0
	}
	target := boolToFloat(isPressed)
	var pr float32
	if noSpatial {
		pr = b.Jump("press", target)
	} else {
		anim := ui.Animation{Spring: ui.SpringOptions{Duration: 150 * time.Millisecond, Bounce: 0}}
		if isPressed {
			anim = ui.Animation{Duration: 70 * time.Millisecond, Ease: pixelEaseOut}
		}
		pr = b.AnimateTo("press", target, anim)
	}
	if pr > 0 {
		s := 1 - 0.014*pr
		b.Scale(s, s)
	}
	return pr
}

func trayRowSelAmt(idx int, selPos, selAlpha float32, disabled bool) float32 {
	if disabled || selAlpha <= 0 {
		return 0
	}
	dist := float32(math.Abs(float64(selPos - float32(idx))))
	return clamp01((0.65-dist)/0.40) * selAlpha
}

func drawTraySelectionPill(c *ui.Context, col ui.Element, st *traySelectionState, selPos, selAlpha float32, selBg ui.Color, pressAmt, fallbackY, fallbackH []float32, dark bool) {
	col.Draw(func(painter *ui.Painter, colRect ui.Rect) {
		n := len(st.handles)
		if selAlpha <= 0.005 || n == 0 {
			return
		}
		pos := max(0, min(selPos, float32(n-1)))
		left := int(math.Floor(float64(pos)))
		right := min(left+1, n-1)
		f := pos - float32(left)

		boundsFor := func(idx int) ui.Rect {
			r := st.handles[idx].Bounds(c)
			if r.W > 0 && r.H > 0 {
				return r
			}
			return ui.Rect{
				X: colRect.X + trayPanelPadding,
				Y: colRect.Y + fallbackY[idx],
				W: max(0, colRect.W-2*trayPanelPadding),
				H: fallbackH[idx],
			}
		}

		aRect, bRect := boundsFor(left), boundsFor(right)
		pill := ui.Rect{
			X: aRect.X + (bRect.X-aRect.X)*f,
			Y: aRect.Y + (bRect.Y-aRect.Y)*f,
			W: aRect.W + (bRect.W-aRect.W)*f,
			H: aRect.H + (bRect.H-aRect.H)*f,
		}
		if pill.W <= 0 || pill.H <= 0 {
			return
		}

		pr := pressAmt[left]*(1-f) + pressAmt[right]*f
		fillColor := selBg
		if pr > 0 {
			scale := 1 - 0.014*pr
			dx := pill.W * (1 - scale) * 0.5
			dy := pill.H * (1 - scale) * 0.5
			pill = ui.Rect{X: pill.X + dx, Y: pill.Y + dy, W: pill.W - 2*dx, H: pill.H - 2*dy}
			shade := ui.Hex("#000000")
			if dark {
				shade = ui.Hex("#ffffff")
			}
			fillColor = selBg.Mix(shade, 0.08*pr)
		}
		if selAlpha < 1 {
			fillColor = fillColor.Alpha(selAlpha)
		}
		painter.Fill(pill, fillColor, trayRowRadius)
	})
}

func trayEndpointRow(c *ui.Context, b ui.Element, label, value, notAvail, copiedText string, copied bool, fg, muted, badgeFg, badgeBg ui.Color) {
	b.Padding(0, 9).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(13).SingleLine().Shrink(0).TextColor(fg)
		ui.Row(c).Grow(1).MinWidth(0).Justify(ui.End).AlignItems(ui.Center).Gap(4).Children(func() {
			switch {
			case value == "":
				ui.Text(c, notAvail).FontSize(11).SingleLine().TextColor(muted)
			case copied:
				ui.Row(c).Shrink(0).Height(19).Padding(0, 7).Radius(9.5).Gap(3).AlignItems(ui.Center).Background(badgeBg).Children(func() {
					copiedIcon.standardView(c, badgeFg)
					ui.Text(c, copiedText).FontSize(11).FontWeight(500).SingleLine().TextColor(badgeFg)
				})
			default:
				ui.Text(c, value).FontSize(11).SingleLine().TruncateMiddle().MinWidth(0).Shrink(1).TextColor(muted)
				copyIcon.standardView(c, muted)
			}
		})
	})
}

func (a *app) trayStatusDot(c *ui.Context, dot, halo ui.Color, busy bool, now time.Time) {
	disableMotion := a.motion == int(motionOff) || c.Preferences().ReduceMotion
	ui.Box(c).Size(10, 10).Center().Children(func() {
		renderPixelStateDot(c, 8, dot, halo, busy, disableMotion)
	})
}

func (a *app) trayStatusDotColors(p uiPalette, selBg ui.Color) (base, hi ui.Color) {
	darkSel := relativeLuminance(selBg) < 0.35
	white := ui.Hex("#ffffff")
	black := ui.Hex("#000000")
	switch {
	case a.server.connecting || a.server.stopping || a.server.busy:
		if darkSel {
			return p.Warning, p.Warning.Mix(white, 0.30)
		}
		return p.Warning, p.Warning.Mix(black, 0.25)
	case a.server.connected:
		if darkSel {
			return p.Success, p.Success.Mix(white, 0.30)
		}
		return p.Success, p.Success.Mix(black, 0.25)
	default:
		if darkSel {
			return p.Muted, p.Text.Alpha(0.72)
		}
		return p.Muted, p.Text.Alpha(0.58)
	}
}

func (a *app) trayPanelServerStatus() string {
	return a.trayPanelServerStatusFor(a.msg())
}

func (a *app) trayPanelServerStatusFor(tx locales.Messages) string {
	switch {
	case a.server.stopping:
		return tx.ServerStopping()
	case a.server.connecting || a.server.busy:
		return tx.SidebarConnecting()
	case a.server.connected:
		return tx.ServerRunning()
	default:
		return tx.ServerStopped()
	}
}

func (a *app) trayPanelServerStatusText(tx locales.Messages, now time.Time) string {
	status := a.trayPanelServerStatusFor(tx)
	if a.server.connected && !a.server.stopping && !a.server.connecting && !a.server.busy && !a.server.status.StartedAt.IsZero() && now.After(a.server.status.StartedAt) {
		return status + " · " + serverUptimeAt(a.server.status.StartedAt, now)
	}
	return status
}

func trayActionContent(c *ui.Context, b ui.Element, label, shortcut string, fg, muted ui.Color) {
	b.Padding(0, 9).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(13).SingleLine().Grow(1).MinWidth(0).TextColor(fg)
		if shortcut != "" {
			ui.Text(c, shortcut).FontSize(12).SingleLine().Shrink(0).TextColor(muted)
		}
	})
}

func trayPanelVersionRow(c *ui.Context, fg, muted ui.Color, label, value string) {
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).Width(70).Shrink(0).SingleLine().FontSize(11).TextColor(muted)
		ui.Text(c, value).FontSize(11).SingleLine().Grow(1).MinWidth(0).TextColor(fg)
	})
}

func trayDividerColor(dark, vibrant, highContrast bool, p uiPalette) ui.Color {
	if highContrast {
		return p.BorderStrong
	}
	if vibrant {
		if dark {
			return ui.RGBA(255, 255, 255, 0.11)
		}
		return p.Text.Alpha(0.085)
	}
	return p.Border
}

func traySameSection(items []trayMenuItemSpec, a, b int) bool {
	if a < 0 || b < 0 || a >= len(items) || b >= len(items) {
		return false
	}
	lo, hi := a, b
	if lo > hi {
		lo, hi = hi, lo
	}
	if hi-lo > 2 {
		return false
	}
	for i := lo; i < hi; i++ {
		if items[i].dividerAfter > 0 {
			return false
		}
	}
	return true
}

func traySelectionColors(dark bool, p uiPalette) (bg, fg, muted ui.Color) {
	bg = p.Selection
	if dark {
		fg = ui.Hex("#ffffff")
		if contrastRatio(fg, bg) < 4.6 {
			bg = bg.Mix(ui.Hex("#000000"), 0.24)
		}
		return bg, fg, fg.Alpha(0.78)
	}
	fg = p.SelectionForeground
	if contrastRatio(fg, bg) < 3.2 {
		white := ui.Hex("#ffffff")
		darkInk := ui.Hex("#0d1117")
		if contrastRatio(white, bg) >= contrastRatio(darkInk, bg) {
			fg = white
		} else {
			fg = darkInk
		}
	}
	return bg, fg, fg.Alpha(0.78)
}

func relativeLuminance(c ui.Color) float64 {
	linear := func(v uint8) float64 {
		s := float64(v) / 255.0
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(c.R) + 0.7152*linear(c.G) + 0.0722*linear(c.B)
}

func contrastRatio(a, b ui.Color) float64 {
	l1, l2 := relativeLuminance(a), relativeLuminance(b)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
