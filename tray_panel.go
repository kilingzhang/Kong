package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"runtime"
	"strings"
	"time"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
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
	win            *mygo.Window
	subWin         *mygo.Window
	gen            uint64
	selected       int
	keyboard       bool
	subOpen        bool
	subKeyboard    bool
	subSelected    int
	pointerX       float32
	pointerY       float32
	pointerOver    bool
	subPointerX    float32
	subPointerY    float32
	subPointerOver bool
	subCloseAt     time.Time
	copied         trayCopyFeedbackState
}

type trayCopyFeedbackState struct {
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
	if runtime.GOOS != "darwin" || a.subsystems.tray == nil {
		return
	}
	a.subsystems.tray.SetMenu(nil)
	a.subsystems.tray.OnClick(a.toggleTrayPanel)
	a.subsystems.tray.OnRightClick(func() {
		a.closeTrayPanel()
		if a.subsystems.tray == nil {
			return
		}
		a.subsystems.tray.SetMenu(a.trayMenu())
		defer func() {
			if a.subsystems.tray != nil {
				a.subsystems.tray.SetMenu(nil)
			}
		}()
		a.subsystems.tray.PopUpMenu()
	})
}

func (a *app) resetTrayPanelSession() {
	a.subsystems.trayPanel.gen++
	a.subsystems.trayPanel.selected = 0
	a.subsystems.trayPanel.keyboard = false
	a.subsystems.trayPanel.subOpen = false
	a.subsystems.trayPanel.subKeyboard = false
	a.subsystems.trayPanel.subSelected = 0
	a.subsystems.trayPanel.pointerOver = false
	a.subsystems.trayPanel.subPointerOver = false
	a.subsystems.trayPanel.subCloseAt = time.Time{}
	a.subsystems.trayPanel.copied.copyVersionsPending = false
	a.subsystems.trayPanel.copied.copyLocalPending = false
	a.subsystems.trayPanel.copied.copyAddressPending = false
	a.subsystems.trayPanel.copied.copiedVersionsUntil = time.Time{}
	a.subsystems.trayPanel.copied.copiedLocalUntil = time.Time{}
	a.subsystems.trayPanel.copied.copiedAddressUntil = time.Time{}
}

func (a *app) toggleTrayPanel() {
	if a.subsystems.tray == nil {
		return
	}
	if a.subsystems.trayPanel.win != nil && !a.subsystems.trayPanel.win.IsDestroyed() {
		a.closeTrayPanel()
		return
	}
	a.resetTrayPanelSession()
	w := mygo.NewFlyout(mygo.FlyoutOptions{
		Tray:         a.subsystems.tray,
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
	a.subsystems.trayPanel.win = w
	gen := a.subsystems.trayPanel.gen
	w.OnClosed(func() {
		if sub := a.subsystems.trayPanel.subWin; sub != nil && a.subsystems.trayPanel.gen == gen {
			a.subsystems.trayPanel.subWin = nil
			if !sub.IsDestroyed() {
				sub.Close()
			}
		}
		if a.subsystems.trayPanel.win == w {
			a.subsystems.trayPanel.win = nil
			a.subsystems.trayPanel.subOpen = false
			a.subsystems.trayPanel.subKeyboard = false
			a.subsystems.trayPanel.keyboard = false
			a.subsystems.trayPanel.subCloseAt = time.Time{}
		}
	})
}

func (a *app) closeTrayPanel() {
	a.subsystems.trayPanel.gen++
	a.subsystems.trayPanel.subOpen = false
	a.subsystems.trayPanel.subKeyboard = false
	a.subsystems.trayPanel.keyboard = false
	a.subsystems.trayPanel.subCloseAt = time.Time{}
	if sub := a.subsystems.trayPanel.subWin; sub != nil {
		a.subsystems.trayPanel.subWin = nil
		if !sub.IsDestroyed() {
			sub.Close()
		}
	}
	if w := a.subsystems.trayPanel.win; w != nil {
		a.subsystems.trayPanel.win = nil
		if !w.IsDestroyed() {
			w.Close()
		}
	}
}

func (a *app) refreshTrayPanel() {
	if w := a.subsystems.trayPanel.win; w != nil && !w.IsDestroyed() {
		w.Invalidate()
	}
	if sub := a.subsystems.trayPanel.subWin; sub != nil && !sub.IsDestroyed() {
		sub.Invalidate()
	}
}

func (a *app) openTraySubmenu(fromKeyboard bool) {
	wasOpen := a.subsystems.trayPanel.subOpen
	a.subsystems.trayPanel.subOpen = true
	a.subsystems.trayPanel.subCloseAt = time.Time{}
	if fromKeyboard {
		a.subsystems.trayPanel.keyboard = true
		a.subsystems.trayPanel.subKeyboard = true
		a.subsystems.trayPanel.subSelected = a.firstEnabledSubmenuIndex()
	} else if !wasOpen {
		a.subsystems.trayPanel.subKeyboard = false
	}

	parent := a.subsystems.trayPanel.win
	gen := a.subsystems.trayPanel.gen
	if parent != nil && !parent.IsDestroyed() && a.subsystems.trayPanel.subWin == nil {
		mygo.RunOnMain(func() {
			if a.subsystems.trayPanel.gen != gen || !a.subsystems.trayPanel.subOpen || a.subsystems.trayPanel.win != parent || parent.IsDestroyed() || a.subsystems.trayPanel.subWin != nil {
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
			a.subsystems.trayPanel.subWin = sub
			sub.OnClosed(func() {
				if a.subsystems.trayPanel.subWin == sub {
					a.subsystems.trayPanel.subWin = nil
					a.subsystems.trayPanel.subPointerOver = false
				}
			})
		})
	}
	a.refreshTrayPanel()
}

func (a *app) closeTraySubmenu() {
	if !a.subsystems.trayPanel.subOpen && a.subsystems.trayPanel.subWin == nil && !a.subsystems.trayPanel.subKeyboard {
		return
	}
	a.subsystems.trayPanel.subOpen = false
	a.subsystems.trayPanel.subKeyboard = false
	a.subsystems.trayPanel.subPointerOver = false
	a.subsystems.trayPanel.subCloseAt = time.Time{}
	if sub := a.subsystems.trayPanel.subWin; sub != nil {
		a.subsystems.trayPanel.subWin = nil
		mygo.RunOnMain(func() {
			if !sub.IsDestroyed() {
				sub.Close()
			}
		})
	}
	a.refreshTrayPanel()
}

func (a *app) armSubmenuCloseGrace(now time.Time) {
	if !a.subsystems.trayPanel.subOpen || a.subsystems.trayPanel.subKeyboard {
		return
	}
	if a.subsystems.trayPanel.subCloseAt.IsZero() {
		a.subsystems.trayPanel.subCloseAt = now.Add(traySubmenuCloseGrace)
		a.refreshTrayPanel()
	}
}

func (a *app) traySubmenuEnabled() []bool {
	busy := a.server.connecting || a.server.confirmModal.busy || a.server.confirmModal.stopping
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
	a.subsystems.trayPanel.keyboard = true
	if a.subsystems.trayPanel.subOpen && a.subsystems.trayPanel.subKeyboard {
		a.subsystems.trayPanel.subSelected = trayMoveEnabled(a.subsystems.trayPanel.subSelected, delta, a.traySubmenuEnabled())
		a.refreshTrayPanel()
		return
	}
	a.subsystems.trayPanel.selected = trayMoveEnabled(a.subsystems.trayPanel.selected, delta, []bool{true, true, true, true, true, true, true})
	a.refreshTrayPanel()
}

func (a *app) writeTrayClipboard(services ui.Services, text string) {
	services.WriteClipboard(text)
	if a.subsystems.trayPanel.win != nil {
		mygo.Clipboard.WriteText(text)
	}
}

func (a *app) tickTrayTimers(c *ui.Context, now time.Time) (versionsCopied, localCopied, addressCopied bool) {
	if a.subsystems.trayPanel.copied.copyVersionsPending {
		a.subsystems.trayPanel.copied.copiedVersionsUntil = now.Add(trayCopyFeedbackTTL)
		a.subsystems.trayPanel.copied.copyVersionsPending = false
	}
	if a.subsystems.trayPanel.copied.copyLocalPending {
		a.subsystems.trayPanel.copied.copiedLocalUntil = now.Add(trayCopyFeedbackTTL)
		a.subsystems.trayPanel.copied.copyLocalPending = false
	}
	if a.subsystems.trayPanel.copied.copyAddressPending {
		a.subsystems.trayPanel.copied.copiedAddressUntil = now.Add(trayCopyFeedbackTTL)
		a.subsystems.trayPanel.copied.copyAddressPending = false
	}
	versionsCopied = !a.subsystems.trayPanel.copied.copiedVersionsUntil.IsZero() && now.Before(a.subsystems.trayPanel.copied.copiedVersionsUntil)
	localCopied = !a.subsystems.trayPanel.copied.copiedLocalUntil.IsZero() && now.Before(a.subsystems.trayPanel.copied.copiedLocalUntil)
	addressCopied = !a.subsystems.trayPanel.copied.copiedAddressUntil.IsZero() && now.Before(a.subsystems.trayPanel.copied.copiedAddressUntil)
	if versionsCopied {
		c.After(a.subsystems.trayPanel.copied.copiedVersionsUntil.Sub(now))
	}
	if localCopied {
		c.After(a.subsystems.trayPanel.copied.copiedLocalUntil.Sub(now))
	}
	if addressCopied {
		c.After(a.subsystems.trayPanel.copied.copiedAddressUntil.Sub(now))
	}

	if a.subsystems.trayPanel.subOpen && !a.subsystems.trayPanel.subKeyboard && !a.subsystems.trayPanel.subCloseAt.IsZero() {
		if a.subsystems.trayPanel.subPointerOver {
			a.subsystems.trayPanel.subCloseAt = time.Time{}
		} else if !now.Before(a.subsystems.trayPanel.subCloseAt) {
			a.closeTraySubmenu()
		} else {
			c.After(a.subsystems.trayPanel.subCloseAt.Sub(now))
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
	moved := over && (!a.subsystems.trayPanel.pointerOver || x != a.subsystems.trayPanel.pointerX || y != a.subsystems.trayPanel.pointerY)
	exited := !over && a.subsystems.trayPanel.pointerOver
	if moved {
		a.subsystems.trayPanel.keyboard = false
		a.subsystems.trayPanel.subKeyboard = false
		if y >= trayServerDividerY && a.subsystems.trayPanel.subOpen {
			a.closeTraySubmenu()
		}
	}
	if exited && a.subsystems.trayPanel.subOpen && !a.subsystems.trayPanel.subKeyboard && !a.subsystems.trayPanel.subPointerOver {
		a.armSubmenuCloseGrace(now)
	}
	a.subsystems.trayPanel.pointerX, a.subsystems.trayPanel.pointerY, a.subsystems.trayPanel.pointerOver = x, y, over

	c.Root().Radius(trayPanelCornerRadius).Clip()
	if c.Vibrancy() {
		c.Root().Background(ui.Transparent)
	} else {
		c.Root().Background(p.Canvas)
	}

	instant := a.motion == int(kit.MotionOff)
	reduced := c.Preferences().ReduceMotion
	noSpatial := instant || reduced

	busy := a.server.connecting || a.server.confirmModal.stopping || a.server.confirmModal.busy
	statusText := a.trayPanelServerStatusText(tx, now)
	if !busy && !a.server.connected && a.server.lastErr != "" {
		statusText = strings.TrimSpace(pathfmt.ShortenHomeInText(a.server.lastErr))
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

	acts := trayPanelActions{
		openKong: func(ui.Services) {
			a.closeTrayPanel()
			a.openMainWindow()
		},
		toggleScreensaverItem: func(ui.Services) {
			a.closeTrayPanel()
			a.toggleScreensaver()
		},
		checkUpdates: func(ui.Services) {
			a.closeTrayPanel()
			a.triggerTrayUpdateAction()
		},
		openSettings: func(ui.Services) {
			a.closeTrayPanel()
			a.backgrounded = false
			a.updateDockVisibility()
			a.openSettings()
		},
		quitApp: func(ui.Services) {
			a.closeTrayPanel()
			a.quitFromTray()
		},
		copyVersions: func(services ui.Services) {
			a.writeTrayClipboard(services, a.versionClipboardText(tx.ServerNotStarted()))
			a.subsystems.trayPanel.copied.copyVersionsPending = true
			a.refreshTrayPanel()
		},
	}
	a.bindTrayPanelShortcuts(c, tx, acts)

	fc := &trayPanelFrameCtx{
		t: t, p: p, tx: tx, now: now,
		statusText: statusText, serverVersion: serverVersion,
		selBg: selBg, selFg: selFg, selMuted: selMuted,
		dotBase: dotBase, dotHi: dotHi, dividerColor: dividerColor,
		acts: acts, busy: busy, instant: instant, reduced: reduced,
		moved: moved, versionsCopied: versionsCopied,
	}
	fullSpecs := a.buildTrayPanelFullSpecs(c, fc)
	rootCol := ui.Column(c.Key("tray-root-col")).FillWidth().Padding(trayPanelPadding).Gap(0).
		TransformOrigin(0.5, 0).Transition(a.trayPanelRootTransition(noSpatial))
	st := ui.Local(rootCol, "sel", func() traySelectionState {
		return traySelectionState{prevActive: -1}
	})
	if len(st.handles) != len(fullSpecs) {
		st.handles = make([]ui.Handle, len(fullSpecs))
	}

	selPos, selAlpha, pressAmt := a.renderTrayPanelRootBody(c, rootCol, st, fc, fullSpecs)
	fallbackY := []float32{
		trayPanelPadding,
		trayPanelPadding + trayHeroRowHeight + trayDividerHeight + trayVersionRowHeight + trayDividerHeight,
		trayPanelPadding + trayHeroRowHeight + trayDividerHeight + trayVersionRowHeight + trayDividerHeight + trayActionRowHeight,
		trayPanelPadding + trayHeroRowHeight + trayDividerHeight + trayVersionRowHeight + trayDividerHeight + 2*trayActionRowHeight + trayDividerHeight,
		trayPanelPadding + trayHeroRowHeight + trayDividerHeight + trayVersionRowHeight + trayDividerHeight + 2*trayActionRowHeight + trayDividerHeight + trayActionRowHeight,
		trayPanelPadding + trayHeroRowHeight + trayDividerHeight + trayVersionRowHeight + trayDividerHeight + 2*trayActionRowHeight + trayDividerHeight + 2*trayActionRowHeight + trayDividerHeight,
	}
	fallbackH := []float32{trayHeroRowHeight, trayActionRowHeight, trayActionRowHeight, trayActionRowHeight, trayActionRowHeight, trayActionRowHeight}
	drawTraySelectionPill(c, rootCol, traySelectionPillOpts{
		st: st, selPos: selPos, selAlpha: selAlpha, selBg: selBg,
		pressAmt: pressAmt, fallbackY: fallbackY, fallbackH: fallbackH, dark: t.Dark,
	})
}
