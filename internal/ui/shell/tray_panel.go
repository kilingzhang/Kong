package shell

import (
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

const (
	TrayPanelWidth          = 272
	TrayPanelRootHeight     = 2*trayPanelPadding + trayHeroRowHeight + trayVersionRowHeight + trayResourceBlockHeight + 5*trayDividerHeight + 5*trayActionRowHeight
	traySubmenuWidth        = 268
	traySubmenuHeight       = 210
	trayPanelCornerRadius   = 11
	trayPanelPadding        = 5
	trayRowRadius           = 6
	trayHeroRowHeight       = 48
	trayVersionRowHeight    = 42
	trayResourceBlockHeight = 62
	trayActionRowHeight     = 26
	trayDividerHeight       = 9 // 4pt top margin + 1pt line + 4pt bottom margin
	trayServerDividerY      = trayPanelPadding + trayHeroRowHeight
	trayCopyFeedbackTTL     = 1600 * time.Millisecond
	traySubmenuCloseGrace   = 150 * time.Millisecond
)

type TrayPanelState struct {
	win            *mygo.Window
	subWin         *mygo.Window
	resources      *trayResourceMonitor
	gen            uint64
	Selected       int
	Keyboard       bool
	SubOpen        bool
	SubKeyboard    bool
	SubSelected    int
	pointerX       float32
	pointerY       float32
	pointerOver    bool
	subPointerX    float32
	subPointerY    float32
	subPointerOver bool
	subCloseAt     time.Time
	Copied         TrayCopyFeedbackState
}

type TrayCopyFeedbackState struct {
	CopyVersionsPending bool
	CopyLocalPending    bool
	CopyAddressPending  bool
	CopiedVersionsUntil time.Time
	CopiedLocalUntil    time.Time
	CopiedAddressUntil  time.Time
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

func (ctl *Controller) InstallTrayPanel(tray *mygo.Tray, rootView func(*ui.Context)) {
	if runtime.GOOS != "darwin" || tray == nil {
		return
	}
	tray.SetMenu(nil)
	tray.OnClick(func() { ctl.toggleTrayPanel(tray, rootView) })
	tray.OnRightClick(func() {
		ctl.CloseTrayPanel()
		tray.SetMenu(ctl.TrayMenu())
		defer tray.SetMenu(nil)
		tray.PopUpMenu()
	})
}

func (ctl *Controller) resetTrayPanelSession() {
	tp := &ctl.TrayPanel
	tp.gen++
	tp.Selected = 0
	tp.Keyboard = false
	tp.SubOpen = false
	tp.SubKeyboard = false
	tp.SubSelected = 0
	tp.pointerOver = false
	tp.subPointerOver = false
	tp.subCloseAt = time.Time{}
	tp.Copied = TrayCopyFeedbackState{}
}

func (ctl *Controller) toggleTrayPanel(tray *mygo.Tray, rootView func(*ui.Context)) {
	if tray == nil {
		return
	}
	if ctl.TrayPanel.win != nil && !ctl.TrayPanel.win.IsDestroyed() {
		ctl.CloseTrayPanel()
		return
	}
	ctl.resetTrayPanelSession()
	w := mygo.NewFlyout(mygo.FlyoutOptions{
		Tray:         tray,
		Placement:    mygo.PlacementBottom,
		Gap:          4,
		Width:        TrayPanelWidth,
		Height:       TrayPanelRootHeight + ctl.trayTriageExtraHeight() + ctl.trayRemoteDesktopExtraHeight(),
		MinWidth:     TrayPanelWidth,
		MaxWidth:     TrayPanelWidth,
		FitContent:   true,
		Focusable:    true,
		Shadow:       true,
		Vibrancy:     mygo.VibrancyMenu,
		CornerRadius: trayPanelCornerRadius,
		Content:      ui.View(rootView),
	})
	ctl.TrayPanel.win = w
	gen := ctl.TrayPanel.gen
	w.OnShow(ctl.syncTrayResources)
	w.OnHide(func() {
		if ctl.TrayPanel.win == w {
			ctl.stopTrayResources()
		}
	})
	w.OnClosed(func() {
		if sub := ctl.TrayPanel.subWin; sub != nil && ctl.TrayPanel.gen == gen {
			ctl.TrayPanel.subWin = nil
			if !sub.IsDestroyed() {
				sub.Close()
			}
		}
		if ctl.TrayPanel.win == w {
			ctl.stopTrayResources()
			ctl.TrayPanel.win = nil
			ctl.TrayPanel.SubOpen = false
			ctl.TrayPanel.SubKeyboard = false
			ctl.TrayPanel.Keyboard = false
			ctl.TrayPanel.subCloseAt = time.Time{}
		}
	})
	ctl.syncTrayResources()
}

func (ctl *Controller) CloseTrayPanel() {
	ctl.stopTrayResources()
	ctl.TrayPanel.gen++
	ctl.TrayPanel.SubOpen = false
	ctl.TrayPanel.SubKeyboard = false
	ctl.TrayPanel.Keyboard = false
	ctl.TrayPanel.subCloseAt = time.Time{}
	if sub := ctl.TrayPanel.subWin; sub != nil {
		ctl.TrayPanel.subWin = nil
		if !sub.IsDestroyed() {
			sub.Close()
		}
	}
	if w := ctl.TrayPanel.win; w != nil {
		ctl.TrayPanel.win = nil
		if !w.IsDestroyed() {
			w.Close()
		}
	}
}

func (ctl *Controller) refreshTrayPanel() {
	if w := ctl.TrayPanel.win; w != nil && !w.IsDestroyed() {
		wantH := TrayPanelRootHeight + ctl.trayTriageExtraHeight() + ctl.trayRemoteDesktopExtraHeight()
		if _, curH := w.Size(); curH != wantH {
			w.SetSize(TrayPanelWidth, wantH)
		}
		w.Invalidate()
	}
	if sub := ctl.TrayPanel.subWin; sub != nil && !sub.IsDestroyed() {
		sub.Invalidate()
	}
}

func (ctl *Controller) openTraySubmenu(fromKeyboard bool) {
	wasOpen := ctl.TrayPanel.SubOpen
	ctl.TrayPanel.SubOpen = true
	ctl.TrayPanel.subCloseAt = time.Time{}
	if fromKeyboard {
		ctl.TrayPanel.Keyboard = true
		ctl.TrayPanel.SubKeyboard = true
		ctl.TrayPanel.SubSelected = ctl.firstEnabledSubmenuIndex()
	} else if !wasOpen {
		ctl.TrayPanel.SubKeyboard = false
	}

	parent := ctl.TrayPanel.win
	gen := ctl.TrayPanel.gen
	if parent != nil && !parent.IsDestroyed() && ctl.TrayPanel.subWin == nil {
		ctl.host.RunOnMain(func() {
			if ctl.TrayPanel.gen != gen || !ctl.TrayPanel.SubOpen || ctl.TrayPanel.win != parent || parent.IsDestroyed() || ctl.TrayPanel.subWin != nil {
				return
			}
			sub := mygo.NewFlyout(mygo.FlyoutOptions{
				Parent:       parent,
				Anchor:       mygo.Rectangle{X: 0, Y: ctl.trayTriageExtraHeight(), Width: TrayPanelWidth, Height: trayPanelPadding + trayHeroRowHeight},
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
				Content:      ui.View(ctl.trayServerSubmenuView),
			})
			ctl.TrayPanel.subWin = sub
			sub.OnClosed(func() {
				if ctl.TrayPanel.subWin == sub {
					ctl.TrayPanel.subWin = nil
					ctl.TrayPanel.subPointerOver = false
				}
			})
		})
	}
	ctl.refreshTrayPanel()
}

func (ctl *Controller) closeTraySubmenu() {
	if !ctl.TrayPanel.SubOpen && ctl.TrayPanel.subWin == nil && !ctl.TrayPanel.SubKeyboard {
		return
	}
	ctl.TrayPanel.SubOpen = false
	ctl.TrayPanel.SubKeyboard = false
	ctl.TrayPanel.subPointerOver = false
	ctl.TrayPanel.subCloseAt = time.Time{}
	if sub := ctl.TrayPanel.subWin; sub != nil {
		ctl.TrayPanel.subWin = nil
		ctl.host.RunOnMain(func() {
			if !sub.IsDestroyed() {
				sub.Close()
			}
		})
	}
	ctl.refreshTrayPanel()
}

func (ctl *Controller) armSubmenuCloseGrace(now time.Time) {
	if !ctl.TrayPanel.SubOpen || ctl.TrayPanel.SubKeyboard {
		return
	}
	if ctl.TrayPanel.subCloseAt.IsZero() {
		ctl.TrayPanel.subCloseAt = now.Add(traySubmenuCloseGrace)
		ctl.refreshTrayPanel()
	}
}

func (ctl *Controller) traySubmenuEnabled() []bool {
	snap := ctl.host.TrayServerSnapshot()
	busy := snap.Transition != ""
	running := snap.Connected && snap.Running
	hasLocal := serverLocalEndpointFrom(snap) != ""
	hasRemote := snap.NetworkAddress != ""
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

func (ctl *Controller) firstEnabledSubmenuIndex() int {
	for i, ok := range ctl.traySubmenuEnabled() {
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

func (ctl *Controller) trayMoveSelection(delta int) {
	ctl.TrayPanel.Keyboard = true
	if ctl.TrayPanel.SubOpen && ctl.TrayPanel.SubKeyboard {
		ctl.TrayPanel.SubSelected = trayMoveEnabled(ctl.TrayPanel.SubSelected, delta, ctl.traySubmenuEnabled())
		ctl.refreshTrayPanel()
		return
	}
	ctl.TrayPanel.Selected = trayMoveEnabled(ctl.TrayPanel.Selected, delta, []bool{true, true, true, true, true, true, true})
	ctl.refreshTrayPanel()
}

func (ctl *Controller) writeTrayClipboard(services ui.Services, text string) {
	services.WriteClipboard(text)
	if ctl.TrayPanel.win != nil {
		mygo.Clipboard.WriteText(text)
	}
}

func (ctl *Controller) tickTrayTimers(c *ui.Context, now time.Time) (versionsCopied, localCopied, addressCopied bool) {
	cp := &ctl.TrayPanel.Copied
	if cp.CopyVersionsPending {
		cp.CopiedVersionsUntil = now.Add(trayCopyFeedbackTTL)
		cp.CopyVersionsPending = false
	}
	if cp.CopyLocalPending {
		cp.CopiedLocalUntil = now.Add(trayCopyFeedbackTTL)
		cp.CopyLocalPending = false
	}
	if cp.CopyAddressPending {
		cp.CopiedAddressUntil = now.Add(trayCopyFeedbackTTL)
		cp.CopyAddressPending = false
	}
	versionsCopied = !cp.CopiedVersionsUntil.IsZero() && now.Before(cp.CopiedVersionsUntil)
	localCopied = !cp.CopiedLocalUntil.IsZero() && now.Before(cp.CopiedLocalUntil)
	addressCopied = !cp.CopiedAddressUntil.IsZero() && now.Before(cp.CopiedAddressUntil)
	if versionsCopied {
		c.After(cp.CopiedVersionsUntil.Sub(now))
	}
	if localCopied {
		c.After(cp.CopiedLocalUntil.Sub(now))
	}
	if addressCopied {
		c.After(cp.CopiedAddressUntil.Sub(now))
	}

	if ctl.TrayPanel.SubOpen && !ctl.TrayPanel.SubKeyboard && !ctl.TrayPanel.subCloseAt.IsZero() {
		if ctl.TrayPanel.subPointerOver {
			ctl.TrayPanel.subCloseAt = time.Time{}
		} else if !now.Before(ctl.TrayPanel.subCloseAt) {
			ctl.closeTraySubmenu()
		} else {
			c.After(ctl.TrayPanel.subCloseAt.Sub(now))
		}
	}
	return versionsCopied, localCopied, addressCopied
}

func (ctl *Controller) TrayPanelView(c *ui.Context) {
	t, p, _ := ctl.host.ApplyTheme(c)
	tx := ctl.host.Messages(c)
	now := c.Now()
	versionsCopied, _, _ := ctl.tickTrayTimers(c, now)

	x, y, over := c.Root().PointerPosition()
	moved := over && (!ctl.TrayPanel.pointerOver || x != ctl.TrayPanel.pointerX || y != ctl.TrayPanel.pointerY)
	exited := !over && ctl.TrayPanel.pointerOver
	srvTop, srvDivY := ctl.trayServerRowBoundsY()
	if moved {
		ctl.TrayPanel.Keyboard = false
		ctl.TrayPanel.SubKeyboard = false
		if (y < srvTop || y >= srvDivY) && ctl.TrayPanel.SubOpen {
			ctl.closeTraySubmenu()
		}
	}
	if exited && ctl.TrayPanel.SubOpen && !ctl.TrayPanel.SubKeyboard && !ctl.TrayPanel.subPointerOver {
		ctl.armSubmenuCloseGrace(now)
	}
	ctl.TrayPanel.pointerX, ctl.TrayPanel.pointerY, ctl.TrayPanel.pointerOver = x, y, over

	c.Root().Radius(trayPanelCornerRadius).Clip()
	if c.Vibrancy() {
		c.Root().Background(ui.Transparent)
	} else {
		c.Root().Background(p.Canvas)
	}

	instant := *ctl.host.MotionPtr() == int(kit.MotionOff)
	reduced := c.Preferences().ReduceMotion
	noSpatial := instant || reduced

	snap := ctl.host.TrayServerSnapshot()
	busy := snap.Transition != ""
	statusText := trayPanelServerStatusText(snap, tx, now)
	if !busy && !snap.Connected && snap.LastError != "" {
		statusText = strings.TrimSpace(pathfmt.ShortenHomeInText(snap.LastError))
		if i := strings.IndexByte(statusText, '\n'); i >= 0 {
			statusText = strings.TrimSpace(statusText[:i])
		}
	}
	serverVersion := snap.Version
	if serverVersion == "" {
		serverVersion = tx.ServerNotStarted()
	}

	selBg, selFg, selMuted := traySelectionColors(t.Dark, p)
	dotBase, dotHi := trayStatusDotColors(snap, p, selBg)
	dividerColor := trayDividerColor(t.Dark, c.Vibrancy(), c.Preferences().HighContrast, p)

	acts := trayPanelActions{
		openKong: func(ui.Services) {
			ctl.CloseTrayPanel()
			ctl.host.OpenMainWindow()
		},
		toggleScreensaverItem: func(ui.Services) {
			ctl.CloseTrayPanel()
			ctl.ToggleScreensaver()
		},
		checkUpdates: func(ui.Services) {
			ctl.CloseTrayPanel()
			ctl.TriggerTrayUpdateAction()
		},
		openSettings: func(ui.Services) {
			ctl.CloseTrayPanel()
			ctl.host.OpenSettingsFromTray()
		},
		quitApp: func(ui.Services) {
			ctl.CloseTrayPanel()
			ctl.host.QuitFromTray()
		},
		copyVersions: func(services ui.Services) {
			ctl.writeTrayClipboard(services, ctl.VersionClipboardText(tx.ServerNotStarted()))
			ctl.TrayPanel.Copied.CopyVersionsPending = true
			ctl.refreshTrayPanel()
		},
	}
	ctl.bindTrayPanelShortcuts(c, tx, acts)

	fc := &trayPanelFrameCtx{
		t: t, p: p, tx: tx, now: now,
		statusText: statusText, serverVersion: serverVersion,
		selBg: selBg, selFg: selFg, selMuted: selMuted,
		dotBase: dotBase, dotHi: dotHi, dividerColor: dividerColor,
		acts: acts, busy: busy, instant: instant, reduced: reduced,
		moved: moved, versionsCopied: versionsCopied,
	}
	fullSpecs := ctl.buildTrayPanelFullSpecs(c, fc)
	rootCol := ui.Column(c.Key("tray-root-col")).FillWidth().Padding(trayPanelPadding).Gap(0).
		TransformOrigin(0.5, 0).Transition(ctl.trayPanelRootTransition(noSpatial))
	st := ui.Local(rootCol, "sel", func() traySelectionState {
		return traySelectionState{prevActive: -1}
	})
	if len(st.handles) != len(fullSpecs) {
		st.handles = make([]ui.Handle, len(fullSpecs))
	}

	selPos, selAlpha, pressAmt := ctl.renderTrayPanelRootBody(c, rootCol, st, fc, fullSpecs)
	triageH := float32(ctl.trayTriageExtraHeight())
	firstActionY := float32(trayPanelPadding+trayHeroRowHeight+trayVersionRowHeight+trayResourceBlockHeight+3*trayDividerHeight+ctl.trayRemoteDesktopExtraHeight()) + triageH
	fallbackY := []float32{
		trayPanelPadding + triageH,
		firstActionY,
		firstActionY + trayActionRowHeight,
		firstActionY + 2*trayActionRowHeight + trayDividerHeight,
		firstActionY + 3*trayActionRowHeight + trayDividerHeight,
		firstActionY + 4*trayActionRowHeight + 2*trayDividerHeight,
	}
	fallbackH := []float32{trayHeroRowHeight, trayActionRowHeight, trayActionRowHeight, trayActionRowHeight, trayActionRowHeight, trayActionRowHeight}
	drawTraySelectionPill(c, rootCol, traySelectionPillOpts{
		st: st, selPos: selPos, selAlpha: selAlpha, selBg: selBg,
		pressAmt: pressAmt, fallbackY: fallbackY, fallbackH: fallbackH, dark: t.Dark,
	})
}
