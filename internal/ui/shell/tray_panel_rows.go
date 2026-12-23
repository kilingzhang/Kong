package shell

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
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

func (ctl *Controller) trayPanelRootTransition(noSpatial bool) ui.ElementTransition {
	rootEnterTr := ui.ElementTransition{}
	motion := *ctl.host.MotionPtr()
	switch {
	case noSpatial:
		rootEnterTr.Duration = -1
	case motion == int(kit.MotionNatural):
		rootEnterTr.Animation = &ui.Animation{Spring: ui.SpringOptions{Duration: 170 * time.Millisecond, Bounce: 0}}
		rootEnterTr.Enter = &ui.Motion{Y: -5, Scale: 0.98, Opacity: 0}
	case motion == int(kit.MotionOverdrive):
		rootEnterTr.Animation = &ui.Animation{Spring: ui.SpringOptions{Duration: 135 * time.Millisecond, Bounce: 0.14}}
		rootEnterTr.Enter = &ui.Motion{Y: -5, Scale: 0.98, Opacity: 0}
	default:
		rootEnterTr.Duration = 130 * time.Millisecond
		rootEnterTr.Ease = kit.MotionEaseOut
		rootEnterTr.Enter = &ui.Motion{Y: -5, Scale: 0.98, Opacity: 0}
	}
	return rootEnterTr
}

func (ctl *Controller) bindTrayPanelShortcuts(c *ui.Context, tx locales.Messages, acts trayPanelActions) {
	openKong, toggleScreensaverItem, checkUpdates := acts.openKong, acts.toggleScreensaverItem, acts.checkUpdates
	openSettings, quitApp, copyVersions := acts.openSettings, acts.quitApp, acts.copyVersions
	c.OnShortcut(0, ui.KeyDown, func() { ctl.trayMoveSelection(1) })
	c.OnShortcut(0, ui.KeyUp, func() { ctl.trayMoveSelection(-1) })
	c.OnShortcut(0, ui.KeyRight, func() {
		if (!ctl.TrayPanel.SubOpen || !ctl.TrayPanel.SubKeyboard) && ctl.TrayPanel.Selected == 0 {
			ctl.openTraySubmenu(true)
		}
	})
	c.OnShortcut(0, ui.KeyLeft, func() {
		if ctl.TrayPanel.SubOpen {
			ctl.TrayPanel.Keyboard = true
			ctl.TrayPanel.Selected = 0
			ctl.closeTraySubmenu()
		}
	})
	c.OnShortcut(0, ui.KeyBackspace, func() {
		if ctl.TrayPanel.SubOpen {
			ctl.TrayPanel.Keyboard = true
			ctl.TrayPanel.Selected = 0
			ctl.closeTraySubmenu()
		}
	})
	c.OnShortcut(0, ui.KeyEscape, func() {
		if ctl.TrayPanel.SubOpen {
			ctl.TrayPanel.Keyboard = true
			ctl.TrayPanel.Selected = 0
			ctl.closeTraySubmenu()
			return
		}
		ctl.CloseTrayPanel()
	})
	activateSelected := func() {
		if ctl.TrayPanel.SubOpen && ctl.TrayPanel.SubKeyboard {
			subItems := ctl.traySubmenuActions(tx)
			idx := ctl.TrayPanel.SubSelected
			if idx >= 0 && idx < len(subItems) && !subItems[idx].disabled {
				subItems[idx].activate(c.Services())
			}
			return
		}
		switch ctl.TrayPanel.Selected {
		case 0:
			ctl.CloseTrayPanel()
			ctl.host.ShowDevicesSettings()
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
	if mods, key, ok := ctl.host.ShortcutBindingFor("client.screensaver"); ok {
		c.OnShortcut(mods, key, func() { toggleScreensaverItem(c.Services()) })
	}
	c.OnShortcut(ui.Super, ui.KeyComma, func() { openSettings(c.Services()) })
	c.OnShortcut(ui.Super, ui.KeyQ, func() { quitApp(c.Services()) })
}

func (ctl *Controller) buildTrayPanelFullSpecs(c *ui.Context, fc *trayPanelFrameCtx) []trayMenuItemSpec {
	tx, statusText := fc.tx, fc.statusText
	dotBase, dotHi, busy := fc.dotBase, fc.dotHi, fc.busy
	noSpatial := fc.instant || fc.reduced
	openKong, toggleScreensaverItem, checkUpdates := fc.acts.openKong, fc.acts.toggleScreensaverItem, fc.acts.checkUpdates
	openSettings, quitApp := fc.acts.openSettings, fc.acts.quitApp
	screensaverLabel := tx.MenuScreensaver()
	if ctl.Screensaver.Open {
		screensaverLabel = tx.TrayExitScreensaver()
	}
	screensaverShortcut := ctl.host.ShortcutDisplayFor("client.screensaver")
	updateLabel := tx.MenuCheckUpdates()
	if ctl.Updater.Phase == UpdatePhaseReady {
		updateLabel = tx.MenuRestartToUpdate()
	}
	updateShortcut := ctl.host.ShortcutDisplayFor("client.update.check")
	motion := *ctl.host.MotionPtr()
	return []trayMenuItemSpec{
		{
			key:          "tray-panel-server",
			label:        tx.ServerTitle(),
			height:       trayHeroRowHeight,
			dividerAfter: 4,
			activate: func(ui.Services) {
				ctl.CloseTrayPanel()
				ctl.host.ShowDevicesSettings()
			},
			render: func(b ui.Element, hovered bool, selAmt, _ float32, fg, muted, _, _ ui.Color) {
				dot := dotBase.Mix(dotHi, selAmt)
				dotHalo := dot.Alpha(0.22 + 0.08*selAmt)
				chevTarget := float32(0)
				if hovered || ctl.TrayPanel.SubOpen {
					chevTarget = 1.5
				}
				var chevronShift float32
				if noSpatial {
					chevronShift = b.Jump("chev-x", chevTarget)
				} else {
					chevronShift = b.AnimateTo("chev-x", chevTarget, kit.MotionMicroAnim(kit.MotionMode(motion)))
				}
				b.Padding(0, 9).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Image(c, ctl.CurrentAppIconBadge()).Size(32, 32)
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, tx.ServerTitle()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).SingleLine().TextColor(fg)
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							ctl.trayStatusDot(c, dot, dotHalo, busy)
							ui.Text(c, statusText).FontSize(kit.FontCaption).SingleLine().TextColor(muted)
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
}

func (ctl *Controller) renderTrayPanelRootBody(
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
				ctl.TrayPanel.Keyboard = false
				ctl.TrayPanel.SubKeyboard = false
				ctl.TrayPanel.Selected = rk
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

		// Zone 0: Mini-Triage Urgent Strip (only when attention items exist)
		if ctl.renderTrayTriageSection(c, fc) {
			ui.Box(c).Height(1).Shrink(0).Margin(4, 9).Background(dividerColor)
		}

		// Zone 1: Kong Server >
		makeFullRow(0)
		if hovered[0] && moved {
			ctl.openTraySubmenu(false)
		}
		if hovered[0] && ctl.TrayPanel.SubOpen {
			ctl.TrayPanel.subCloseAt = time.Time{}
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
				trayPanelVersionRow(c, p.Text, p.Muted, "Kong", ctl.AppVersion())
				trayPanelVersionRow(c, p.Text, p.Muted, "Kong Server", serverVersion)
			})
			copyBtn = ui.ButtonBase(c.Key("tray-panel-versions")).
				Label(tx.ServerCopyVersions()).
				Tooltip(tx.ServerCopyVersions()).
				Shrink(0).
				Radius(trayRowRadius).
				Center().
				OnClick(func() {
					ctl.TrayPanel.Keyboard = false
					ctl.TrayPanel.SubKeyboard = false
					ctl.TrayPanel.Selected = 1
					copyVersions(c.Services())
				})
		})

		ui.Box(c).Height(1).Shrink(0).Margin(4, 9).Background(dividerColor)
		ctl.renderTrayResources(c, fc)
		ui.Box(c).Height(1).Shrink(0).Margin(4, 9).Background(dividerColor)

		if ctl.renderTrayRemoteDesktops(c, fc) {
			ui.Box(c).Height(1).Shrink(0).Margin(4, 9).Background(dividerColor)
		}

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
		case ctl.TrayPanel.SubOpen:
			activeSlot = 0
		case ctl.TrayPanel.Keyboard:
			activeSlot = pillForRootKey(ctl.TrayPanel.Selected)
		case hoveredSlot >= 0:
			activeSlot = hoveredSlot
			ctl.TrayPanel.Selected = rootKeyForPill[hoveredSlot]
		}

		// Check cross-section glide eligibility: only Slots 1 <-> 2 and Slots 3 <-> 4 share a section without dividers.
		canGlide := func(from, to int) bool {
			return traySameSection(fullSpecs, from, to)
		}
		selPos, selAlpha = ctl.stepTraySelectionAnim(rootCol, st, activeSlot, canGlide, instant, reduced, noSpatial)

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

		ctl.renderTrayVersionCopyButton(c, copyBtn, fc)
	})
	return selPos, selAlpha, pressAmt
}

func (ctl *Controller) renderTrayVersionCopyButton(c *ui.Context, copyBtn ui.Element, fc *trayPanelFrameCtx) {
	t, p, tx := fc.t, fc.p, fc.tx
	selBg, selFg, versionsCopied := fc.selBg, fc.selFg, fc.versionsCopied
	noSpatial := fc.instant || fc.reduced
	copyHover := copyBtn.Hovered()
	copyPressTarget := kit.BoolToFloat(copyBtn.Pressed())
	var copyPress float32
	if noSpatial {
		copyPress = copyBtn.Jump("copy-press", copyPressTarget)
	} else {
		anim := kit.MotionPressReleaseAnim(kit.MotionMode(*ctl.host.MotionPtr()))
		if copyBtn.Pressed() {
			anim = kit.MotionPressDownAnim(kit.MotionMode(*ctl.host.MotionPtr()))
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
	copyKeyFocused := !ctl.TrayPanel.SubOpen && ctl.TrayPanel.Keyboard && ctl.TrayPanel.Selected == 1
	if versionsCopied {
		copyBtn.Height(22).Padding(0, 8).Radius(11).Gap(4).Background(p.Success.Alpha(0.12)).Children(func() {
			kit.ApplyIconSwapTransition(c, kit.CopiedIcon.StandardView(c, p.Success))
			ui.Text(c, tx.ServerCopied()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).SingleLine().TextColor(p.Success)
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
