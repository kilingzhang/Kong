package main

import (
	shellui "kong/internal/ui/shell"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
	"time"
)

type trayPanelActions struct {
	openKong              func(ui.Services)
	toggleScreensaverItem func(ui.Services)
	checkUpdates          func(ui.Services)
	openSettings          func(ui.Services)
	quitApp               func(ui.Services)
	copyVersions          func(ui.Services)
}

type trayPanelFrameCtx struct {
	t              *ui.Theme
	p              kit.Palette
	tx             locales.Messages
	now            time.Time
	statusText     string
	serverVersion  string
	selBg          ui.Color
	selFg          ui.Color
	selMuted       ui.Color
	dotBase        ui.Color
	dotHi          ui.Color
	dividerColor   ui.Color
	acts           trayPanelActions
	busy           bool
	instant        bool
	reduced        bool
	moved          bool
	versionsCopied bool
}

func (a *app) trayPanelRootTransition(noSpatial bool) ui.ElementTransition {
	rootEnterTr := ui.ElementTransition{}
	switch {
	case noSpatial:
		rootEnterTr.Duration = -1
	case a.motion == int(kit.MotionNatural):
		rootEnterTr.Animation = &ui.Animation{Spring: ui.SpringOptions{Duration: 170 * time.Millisecond, Bounce: 0}}
		rootEnterTr.Enter = &ui.Motion{Y: -5, Scale: 0.98, Opacity: 0}
	case a.motion == int(kit.MotionOverdrive):
		rootEnterTr.Animation = &ui.Animation{Spring: ui.SpringOptions{Duration: 135 * time.Millisecond, Bounce: 0.14}}
		rootEnterTr.Enter = &ui.Motion{Y: -5, Scale: 0.98, Opacity: 0}
	default:
		rootEnterTr.Duration = 130 * time.Millisecond
		rootEnterTr.Ease = kit.MotionEaseOut
		rootEnterTr.Enter = &ui.Motion{Y: -5, Scale: 0.98, Opacity: 0}
	}
	return rootEnterTr
}

func (a *app) bindTrayPanelShortcuts(c *ui.Context, tx locales.Messages, acts trayPanelActions) {
	openKong, toggleScreensaverItem, checkUpdates := acts.openKong, acts.toggleScreensaverItem, acts.checkUpdates
	openSettings, quitApp, copyVersions := acts.openSettings, acts.quitApp, acts.copyVersions
	c.OnShortcut(0, ui.KeyDown, func() { a.trayMoveSelection(1) })
	c.OnShortcut(0, ui.KeyUp, func() { a.trayMoveSelection(-1) })
	c.OnShortcut(0, ui.KeyRight, func() {
		if (!a.subsystems.trayPanel.subOpen || !a.subsystems.trayPanel.subKeyboard) && a.subsystems.trayPanel.selected == 0 {
			a.openTraySubmenu(true)
		}
	})
	c.OnShortcut(0, ui.KeyLeft, func() {
		if a.subsystems.trayPanel.subOpen {
			a.subsystems.trayPanel.keyboard = true
			a.subsystems.trayPanel.selected = 0
			a.closeTraySubmenu()
		}
	})
	c.OnShortcut(0, ui.KeyBackspace, func() {
		if a.subsystems.trayPanel.subOpen {
			a.subsystems.trayPanel.keyboard = true
			a.subsystems.trayPanel.selected = 0
			a.closeTraySubmenu()
		}
	})
	c.OnShortcut(0, ui.KeyEscape, func() {
		if a.subsystems.trayPanel.subOpen {
			a.subsystems.trayPanel.keyboard = true
			a.subsystems.trayPanel.selected = 0
			a.closeTraySubmenu()
			return
		}
		a.closeTrayPanel()
	})
	activateSelected := func() {
		if a.subsystems.trayPanel.subOpen && a.subsystems.trayPanel.subKeyboard {
			subItems := a.traySubmenuActions(tx)
			idx := a.subsystems.trayPanel.subSelected
			if idx >= 0 && idx < len(subItems) && !subItems[idx].disabled {
				subItems[idx].activate(c.Services())
			}
			return
		}
		switch a.subsystems.trayPanel.selected {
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
	if mods, key, ok := parseShortcut(shortcutKey(a.prefs.Shortcuts, "client.screensaver")); ok {
		c.OnShortcut(mods, key, func() { toggleScreensaverItem(c.Services()) })
	}
	c.OnShortcut(ui.Super, ui.KeyComma, func() { openSettings(c.Services()) })
	c.OnShortcut(ui.Super, ui.KeyQ, func() { quitApp(c.Services()) })

}

func (a *app) buildTrayPanelFullSpecs(c *ui.Context, fc *trayPanelFrameCtx) []trayMenuItemSpec {
	tx, now, statusText := fc.tx, fc.now, fc.statusText
	dotBase, dotHi, busy := fc.dotBase, fc.dotHi, fc.busy
	noSpatial := fc.instant || fc.reduced
	openKong, toggleScreensaverItem, checkUpdates := fc.acts.openKong, fc.acts.toggleScreensaverItem, fc.acts.checkUpdates
	openSettings, quitApp := fc.acts.openSettings, fc.acts.quitApp
	screensaverLabel := tx.MenuScreensaver()
	if a.shell().Screensaver.Open {
		screensaverLabel = tx.TrayExitScreensaver()
	}
	screensaverShortcut := shortcutDisplay(shortcutKey(a.prefs.Shortcuts, "client.screensaver"))
	updateLabel := tx.MenuCheckUpdates()
	if a.shell().Updater.Phase == shellui.UpdatePhaseReady {
		updateLabel = tx.MenuRestartToUpdate()
	}
	updateShortcut := shortcutDisplay(shortcutKey(a.prefs.Shortcuts, "client.update.check"))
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
				if hovered || a.subsystems.trayPanel.subOpen {
					chevTarget = 1.5
				}
				var chevronShift float32
				if noSpatial {
					chevronShift = b.Jump("chev-x", chevTarget)
				} else {
					chevronShift = b.AnimateTo("chev-x", chevTarget, kit.MotionMicroAnim(kit.MotionMode(a.motion)))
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
						kit.ForwardIcon.StandardView(c, muted)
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

	return fullSpecs
}

func (a *app) renderTrayPanelRootBody(
	c *ui.Context, rootCol ui.Element, st *traySelectionState,
	fc *trayPanelFrameCtx, fullSpecs []trayMenuItemSpec,
) (float32, float32, []float32) {
	p, tx, serverVersion := fc.p, fc.tx, fc.serverVersion
	selFg, selMuted, dividerColor := fc.selFg, fc.selMuted, fc.dividerColor
	instant, reduced, moved := fc.instant, fc.reduced, fc.moved
	noSpatial := instant || reduced
	copyVersions := fc.acts.copyVersions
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
				a.subsystems.trayPanel.keyboard = false
				a.subsystems.trayPanel.subKeyboard = false
				a.subsystems.trayPanel.selected = rk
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
		if hovered[0] && a.subsystems.trayPanel.subOpen {
			a.subsystems.trayPanel.subCloseAt = time.Time{}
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
				trayPanelVersionRow(c, p.Text, p.Muted, "Kong", a.shell().AppVersion())
				trayPanelVersionRow(c, p.Text, p.Muted, "Kong Server", serverVersion)
			})
			copyBtn = ui.ButtonBase(c.Key("tray-panel-versions")).
				Label(tx.ServerCopyVersions()).
				Tooltip(tx.ServerCopyVersions()).
				Shrink(0).
				Radius(trayRowRadius).
				Center().
				OnClick(func() {
					a.subsystems.trayPanel.keyboard = false
					a.subsystems.trayPanel.subKeyboard = false
					a.subsystems.trayPanel.selected = 1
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
		case a.subsystems.trayPanel.subOpen:
			activeSlot = 0
		case a.subsystems.trayPanel.keyboard:
			activeSlot = pillForRootKey(a.subsystems.trayPanel.selected)
		case hoveredSlot >= 0:
			activeSlot = hoveredSlot
			a.subsystems.trayPanel.selected = rootKeyForPill[hoveredSlot]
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

		a.renderTrayVersionCopyButton(c, copyBtn, fc)
	})
	return selPos, selAlpha, pressAmt
}

func (a *app) renderTrayVersionCopyButton(c *ui.Context, copyBtn ui.Element, fc *trayPanelFrameCtx) {
	t, p, tx := fc.t, fc.p, fc.tx
	selBg, selFg, versionsCopied := fc.selBg, fc.selFg, fc.versionsCopied
	noSpatial := fc.instant || fc.reduced
	copyHover := copyBtn.Hovered()
	copyPressTarget := kit.BoolToFloat(copyBtn.Pressed())
	var copyPress float32
	if noSpatial {
		copyPress = copyBtn.Jump("copy-press", copyPressTarget)
	} else {
		anim := kit.MotionPressReleaseAnim(kit.MotionMode(a.motion))
		if copyBtn.Pressed() {
			anim = kit.MotionPressDownAnim(kit.MotionMode(a.motion))
		}
		copyPress = copyBtn.AnimateTo("copy-press", copyPressTarget, anim)
	}
	if copyPress > 0.001 {
		s := 1 - 0.06*copyPress
		copyBtn.Scale(s, s)
	}
	if !noSpatial {
		copyBtn.Transition(ui.ElementTransition{Size: true, Colors: true, Duration: 140 * time.Millisecond, Ease: kit.MotionEaseOut})
	}
	copyKeyFocused := !a.subsystems.trayPanel.subOpen && a.subsystems.trayPanel.keyboard && a.subsystems.trayPanel.selected == 1
	if versionsCopied {
		copyBtn.Height(22).Padding(0, 8).Radius(11).Gap(4).Background(p.Success.Alpha(0.12)).Children(func() {
			kit.ApplyIconSwapTransition(c, kit.CopiedIcon.StandardView(c, p.Success))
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
			kit.ApplyIconSwapTransition(c, kit.CopyIcon.StandardView(c, iconCol))
		})
	}
}
