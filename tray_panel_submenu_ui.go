package main

import (
	"github.com/egoist/mygo/ui"
	"kong/locales"
	"math"
	"time"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

func (a *app) trayServerSubmenuView(c *ui.Context) {
	t, p, _ := a.applyTheme(c)
	tx := a.tx(c)
	now := c.Now()
	_, localCopied, addressCopied := a.tickTrayTimers(c, now)

	x, y, over := c.Root().PointerPosition()
	moved := over && (!a.subsystems.trayPanel.subPointerOver || x != a.subsystems.trayPanel.subPointerX || y != a.subsystems.trayPanel.subPointerY)
	exited := !over && a.subsystems.trayPanel.subPointerOver
	a.subsystems.trayPanel.subPointerX, a.subsystems.trayPanel.subPointerY, a.subsystems.trayPanel.subPointerOver = x, y, over
	if over {
		a.subsystems.trayPanel.subCloseAt = time.Time{}
	}
	if moved {
		a.subsystems.trayPanel.keyboard = false
		a.subsystems.trayPanel.subKeyboard = false
		a.subsystems.trayPanel.subOpen = true
	}
	if exited && a.subsystems.trayPanel.subOpen && !a.subsystems.trayPanel.subKeyboard && !(a.subsystems.trayPanel.pointerOver && a.subsystems.trayPanel.pointerY < trayServerDividerY) {
		a.armSubmenuCloseGrace(now)
	}

	c.Root().Radius(trayPanelCornerRadius).Clip()
	if c.Vibrancy() {
		c.Root().Background(ui.Transparent)
	} else {
		c.Root().Background(p.Canvas)
	}

	instant := a.motion == int(kit.MotionOff)
	reduced := c.Preferences().ReduceMotion
	noSpatial := instant || reduced

	enterTr := a.traySubmenuEnterTransition(noSpatial)

	items := a.traySubmenuItems(c, t, p, tx, localCopied, addressCopied)
	if a.subsystems.trayPanel.subSelected < 0 || a.subsystems.trayPanel.subSelected >= len(items) || items[a.subsystems.trayPanel.subSelected].disabled {
		a.subsystems.trayPanel.subSelected = a.firstEnabledSubmenuIndex()
	}

	a.bindTraySubmenuShortcuts(c, tx)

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
					a.subsystems.trayPanel.keyboard = false
					a.subsystems.trayPanel.subKeyboard = false
					a.subsystems.trayPanel.subSelected = idx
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
		if a.subsystems.trayPanel.subKeyboard {
			if idx := a.subsystems.trayPanel.subSelected; idx >= 0 && idx < len(items) && !items[idx].disabled {
				activeIdx = idx
			}
		} else if hoveredIdx >= 0 {
			activeIdx = hoveredIdx
			a.subsystems.trayPanel.subSelected = hoveredIdx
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
	drawTraySelectionPill(c, subCol, traySelectionPillOpts{
		st: st, selPos: selPos, selAlpha: selAlpha, selBg: selBg,
		pressAmt: pressAmt, fallbackY: fallbackY, fallbackH: fallbackH, dark: t.Dark,
	})
}

func (a *app) traySubmenuEnterTransition(noSpatial bool) ui.ElementTransition {
	enterTr := ui.ElementTransition{}
	switch {
	case noSpatial:
		enterTr.Duration = -1
	case a.motion == int(kit.MotionNatural):
		enterTr.Animation = &ui.Animation{Spring: ui.SpringOptions{Duration: 170 * time.Millisecond, Bounce: 0}}
		enterTr.Enter = &ui.Motion{X: -6, Scale: 0.98, Opacity: 0}
	case a.motion == int(kit.MotionOverdrive):
		enterTr.Animation = &ui.Animation{Spring: ui.SpringOptions{Duration: 135 * time.Millisecond, Bounce: 0.14}}
		enterTr.Enter = &ui.Motion{X: -6, Scale: 0.98, Opacity: 0}
	default:
		enterTr.Duration = 130 * time.Millisecond
		enterTr.Ease = kit.MotionEaseOut
		enterTr.Enter = &ui.Motion{X: -6, Scale: 0.98, Opacity: 0}
	}
	return enterTr
}

func (a *app) bindTraySubmenuShortcuts(c *ui.Context, tx locales.Messages) {
	c.OnShortcut(0, ui.KeyDown, func() {
		a.subsystems.trayPanel.subOpen = true
		a.subsystems.trayPanel.subKeyboard = true
		a.trayMoveSelection(1)
	})
	c.OnShortcut(0, ui.KeyUp, func() {
		a.subsystems.trayPanel.subOpen = true
		a.subsystems.trayPanel.subKeyboard = true
		a.trayMoveSelection(-1)
	})
	c.OnShortcut(0, ui.KeyLeft, func() {
		a.subsystems.trayPanel.keyboard = true
		a.subsystems.trayPanel.selected = 0
		a.closeTraySubmenu()
	})
	c.OnShortcut(0, ui.KeyBackspace, func() {
		a.subsystems.trayPanel.keyboard = true
		a.subsystems.trayPanel.selected = 0
		a.closeTraySubmenu()
	})
	c.OnShortcut(0, ui.KeyEscape, func() {
		a.subsystems.trayPanel.selected = 0
		a.closeTraySubmenu()
	})
	activateSub := func() {
		subActions := a.traySubmenuActions(tx)
		idx := a.subsystems.trayPanel.subSelected
		if idx >= 0 && idx < len(subActions) && !subActions[idx].disabled {
			subActions[idx].activate(c.Services())
		}
	}
	c.OnShortcut(0, ui.KeyEnter, activateSub)
	c.OnShortcut(0, ui.KeySpace, activateSub)
}

func (a *app) traySubmenuActions(tx locales.Messages) []trayMenuItemSpec {
	busy := a.server.connecting || a.server.confirmModal.busy || a.server.confirmModal.stopping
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
				a.subsystems.trayPanel.copied.copyLocalPending = true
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
				a.subsystems.trayPanel.copied.copyAddressPending = true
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

func (a *app) traySubmenuItems(c *ui.Context, _ *ui.Theme, p kit.Palette, tx locales.Messages, localCopied, addressCopied bool) []trayMenuItemSpec {
	busy := a.server.connecting || a.server.confirmModal.busy || a.server.confirmModal.stopping
	running := a.server.connected && a.server.status.Running
	localEndpoint := a.serverLocalEndpoint()
	address := a.server.status.Network.Address

	toggleLabel := tx.ServerStart()
	if running {
		toggleLabel = tx.ServerStop()
	}

	items := a.traySubmenuActions(tx)
	items[0].render = func(b ui.Element, _ bool, _, _ float32, fg, muted, badgeFg, badgeBg ui.Color) {
		trayEndpointRow(c, b, trayEndpointRowOpts{
			label: tx.ServerLocalEndpoint(), value: pathfmt.ShortenHome(localEndpoint),
			notAvail: tx.ServerNotAvailable(), copiedText: tx.ServerCopied(), copied: localCopied,
			fg: fg, muted: muted, badgeFg: badgeFg, badgeBg: badgeBg,
		})
	}
	items[1].render = func(b ui.Element, _ bool, _, _ float32, fg, muted, badgeFg, badgeBg ui.Color) {
		trayEndpointRow(c, b, trayEndpointRowOpts{
			label: tx.ServerRemoteAddress(), value: address,
			notAvail: tx.ServerNotAvailable(), copiedText: tx.ServerCopied(), copied: addressCopied,
			fg: fg, muted: muted, badgeFg: badgeFg, badgeBg: badgeBg,
		})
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
	glideAnim := ui.Animation{Duration: 90 * time.Millisecond, Ease: kit.MotionEaseOut}
	switch kit.MotionMode(a.motion) {
	case kit.MotionNatural:
		glideAnim = ui.Animation{Spring: ui.SpringOptions{Duration: 135 * time.Millisecond, Bounce: 0}}
	case kit.MotionOverdrive:
		glideAnim = ui.Animation{Spring: ui.SpringOptions{Duration: 115 * time.Millisecond, Bounce: 0.12}}
	}
	fadeAnim := ui.Animation{Duration: 85 * time.Millisecond, Ease: kit.MotionEaseOut, NonMotion: true}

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
	target := kit.BoolToFloat(isPressed)
	var pr float32
	if noSpatial {
		pr = b.Jump("press", target)
	} else {
		anim := ui.Animation{Spring: ui.SpringOptions{Duration: 150 * time.Millisecond, Bounce: 0}}
		if isPressed {
			anim = ui.Animation{Duration: 70 * time.Millisecond, Ease: kit.PixelEaseOut}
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

type traySelectionPillOpts struct {
	st        *traySelectionState
	selPos    float32
	selAlpha  float32
	selBg     ui.Color
	pressAmt  []float32
	fallbackY []float32
	fallbackH []float32
	dark      bool
}

func drawTraySelectionPill(c *ui.Context, col ui.Element, o traySelectionPillOpts) {
	st, selPos, selAlpha, selBg, pressAmt, fallbackY, fallbackH, dark :=
		o.st, o.selPos, o.selAlpha, o.selBg, o.pressAmt, o.fallbackY, o.fallbackH, o.dark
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

type trayEndpointRowOpts struct {
	label      string
	value      string
	notAvail   string
	copiedText string
	copied     bool
	fg         ui.Color
	muted      ui.Color
	badgeFg    ui.Color
	badgeBg    ui.Color
}

func trayEndpointRow(c *ui.Context, b ui.Element, o trayEndpointRowOpts) {
	label, value, notAvail, copiedText, copied, fg, muted, badgeFg, badgeBg :=
		o.label, o.value, o.notAvail, o.copiedText, o.copied, o.fg, o.muted, o.badgeFg, o.badgeBg
	b.Padding(0, 9).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(13).SingleLine().Shrink(0).TextColor(fg)
		ui.Row(c).Grow(1).MinWidth(0).Justify(ui.End).AlignItems(ui.Center).Gap(4).Children(func() {
			switch {
			case value == "":
				ui.Text(c, notAvail).FontSize(11).SingleLine().TextColor(muted)
			case copied:
				ui.Row(c).Shrink(0).Height(19).Padding(0, 7).Radius(9.5).Gap(3).AlignItems(ui.Center).Background(badgeBg).Children(func() {
					kit.CopiedIcon.StandardView(c, badgeFg)
					ui.Text(c, copiedText).FontSize(11).FontWeight(500).SingleLine().TextColor(badgeFg)
				})
			default:
				ui.Text(c, value).FontSize(11).SingleLine().TruncateMiddle().MinWidth(0).Shrink(1).TextColor(muted)
				kit.CopyIcon.StandardView(c, muted)
			}
		})
	})
}

func (a *app) trayStatusDot(c *ui.Context, dot, halo ui.Color, busy bool, now time.Time) {
	disableMotion := a.motion == int(kit.MotionOff) || c.Preferences().ReduceMotion
	ui.Box(c).Size(10, 10).Center().Children(func() {
		kit.RenderPixelStateDot(c, 8, dot, halo, busy, disableMotion)
	})
}

func (a *app) trayStatusDotColors(p kit.Palette, selBg ui.Color) (base, hi ui.Color) {
	darkSel := relativeLuminance(selBg) < 0.35
	white := ui.Hex("#ffffff")
	black := ui.Hex("#000000")
	switch {
	case a.server.connecting || a.server.confirmModal.stopping || a.server.confirmModal.busy:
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

func (a *app) trayPanelServerStatusFor(tx locales.Messages) string {
	switch {
	case a.server.confirmModal.stopping:
		return tx.ServerStopping()
	case a.server.connecting || a.server.confirmModal.busy:
		return tx.SidebarConnecting()
	case a.server.connected:
		return tx.ServerRunning()
	default:
		return tx.ServerStopped()
	}
}

func (a *app) trayPanelServerStatusText(tx locales.Messages, now time.Time) string {
	status := a.trayPanelServerStatusFor(tx)
	if a.server.connected && !a.server.confirmModal.stopping && !a.server.connecting && !a.server.confirmModal.busy && !a.server.status.StartedAt.IsZero() && now.After(a.server.status.StartedAt) {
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

func trayDividerColor(dark, vibrant, highContrast bool, p kit.Palette) ui.Color {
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

func traySelectionColors(dark bool, p kit.Palette) (bg, fg, muted ui.Color) {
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
