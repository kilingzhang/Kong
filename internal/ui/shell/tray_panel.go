package shell

import (
	"runtime"
	"slices"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	trayCopiedShows         = 1600 * time.Millisecond
	traySubmenuCloseGrace   = 150 * time.Millisecond
)

// TrayPanelState is the panel under the icon in the menu bar, and the menu of
// the server beside it, each a window of its own.
type TrayPanelState struct {
	win       *mygo.Window
	subWin    *mygo.Window
	resources *trayResourceMonitor
	gen       uint64
	// Selected is the item of the panel that the pointer or the keys chose last,
	// and SubSelected that of the server's menu. Keyboard and SubKeyboard tell
	// that it was the keys.
	Selected    int
	Keyboard    bool
	SubOpen     bool
	SubKeyboard bool
	SubSelected int
	// over is the item of the panel under the pointer, and subOver that of the
	// server's menu; subInside tells that the pointer is in that menu.
	over, subOver string
	subInside     bool
	// closing stops the menu from closing, which it does a moment after the
	// pointer left it.
	closing func()
	// copied is the item whose text was put on the clipboard a moment ago, and
	// forget stops what clears it.
	copied string
	forget func()
}

func (ctl *Controller) InstallTrayPanel(tray *mygo.Tray) {
	if runtime.GOOS != "darwin" || tray == nil {
		return
	}
	tray.SetMenu(nil)
	tray.OnClick(func() { ctl.toggleTrayPanel(tray) })
	tray.OnRightClick(func() {
		ctl.CloseTrayPanel()
		tray.SetMenu(ctl.TrayMenu())
		defer tray.SetMenu(nil)
		tray.PopUpMenu()
	})
}

func (ctl *Controller) toggleTrayPanel(tray *mygo.Tray) {
	if tray == nil {
		return
	}
	tp := &ctl.TrayPanel
	open := tp.win != nil && !tp.win.IsDestroyed()
	ctl.CloseTrayPanel()
	if open {
		return
	}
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
		Content:      ui.View(ctl.TrayPanelView),
	})
	tp.win = w
	gen := tp.gen
	w.OnShow(ctl.syncTrayResources)
	w.OnHide(func() {
		if tp.win == w {
			ctl.stopTrayResources()
		}
	})
	w.OnClosed(func() {
		if tp.gen == gen {
			ctl.CloseTrayPanel()
		}
	})
	ctl.syncTrayResources()
}

func (ctl *Controller) CloseTrayPanel() {
	tp := &ctl.TrayPanel
	ctl.stopTrayResources()
	ctl.staysOpen()
	win, sub := tp.win, tp.subWin
	*tp = TrayPanelState{gen: tp.gen + 1}
	for _, w := range []*mygo.Window{sub, win} {
		if w != nil && !w.IsDestroyed() {
			w.Close()
		}
	}
}

// openTraySubmenu opens the server's menu, for the arrow keys or the pointer.
func (ctl *Controller) openTraySubmenu(fromKeyboard bool) {
	tp := &ctl.TrayPanel
	if fromKeyboard {
		tp.Keyboard, tp.SubKeyboard = true, true
		tp.SubSelected = trayFirst(ctl.trayServerItems(ctl.host.Tx()))
	} else if !tp.SubOpen {
		tp.SubKeyboard = false
	}
	tp.SubOpen = true
	ctl.staysOpen()

	parent, gen := tp.win, tp.gen
	if parent == nil || parent.IsDestroyed() || tp.subWin != nil {
		return
	}
	ctl.host.RunOnMain(func() {
		if tp.gen != gen || !tp.SubOpen || parent.IsDestroyed() || tp.subWin != nil {
			return
		}
		sub := mygo.NewFlyout(mygo.FlyoutOptions{
			Parent:       parent,
			Anchor:       mygo.Rectangle{Y: ctl.trayTriageExtraHeight(), Width: TrayPanelWidth, Height: trayPanelPadding + trayHeroRowHeight},
			Placement:    mygo.PlacementRightStart,
			Gap:          4,
			Width:        traySubmenuWidth,
			Height:       traySubmenuHeight,
			MinWidth:     traySubmenuWidth,
			MaxWidth:     traySubmenuWidth,
			FitContent:   true,
			Shadow:       true,
			Vibrancy:     mygo.VibrancyMenu,
			CornerRadius: trayPanelCornerRadius,
			Content:      ui.View(ctl.trayServerMenuView),
		})
		tp.subWin = sub
		sub.OnClosed(func() {
			if tp.subWin == sub {
				tp.subWin, tp.subOver, tp.subInside = nil, "", false
			}
		})
	})
}

func (ctl *Controller) closeTraySubmenu() {
	tp := &ctl.TrayPanel
	ctl.staysOpen()
	sub := tp.subWin
	tp.SubOpen, tp.SubKeyboard, tp.subWin, tp.subOver, tp.subInside = false, false, nil, "", false
	if sub != nil {
		ctl.host.RunOnMain(func() {
			if !sub.IsDestroyed() {
				sub.Close()
			}
		})
	}
}

// closesSoon closes the server's menu in a moment, as the pointer left it and
// the row that it belongs to. On the way from one to the other it is over
// neither.
func (ctl *Controller) closesSoon() {
	tp := &ctl.TrayPanel
	if !tp.SubOpen || tp.SubKeyboard || tp.closing != nil || tp.subInside || tp.over == trayServerKey {
		return
	}
	tp.closing = ui.Current().After(traySubmenuCloseGrace, ctl.closeTraySubmenu)
}

// staysOpen has the server's menu stay, which was to close in a moment.
func (ctl *Controller) staysOpen() {
	if stop := ctl.TrayPanel.closing; stop != nil {
		stop()
		ctl.TrayPanel.closing = nil
	}
}

// leaveTraySubmenu goes from the server's menu back to the row it belongs to.
func (ctl *Controller) leaveTraySubmenu() {
	if ctl.TrayPanel.SubOpen {
		ctl.TrayPanel.Keyboard, ctl.TrayPanel.Selected = true, 0
		ctl.closeTraySubmenu()
	}
}

func (ctl *Controller) trayMoveSelection(step int) {
	tp, tx := &ctl.TrayPanel, ctl.host.Tx()
	tp.Keyboard = true
	if tp.SubOpen && tp.SubKeyboard {
		tp.SubSelected = trayNext(ctl.trayServerItems(tx), tp.SubSelected, step)
		return
	}
	tp.Selected = trayNext(ctl.trayPanelItems(tx), tp.Selected, step)
}

// trayActivate does what the item says that the keys chose.
func (ctl *Controller) trayActivate() {
	tp, tx := &ctl.TrayPanel, ctl.host.Tx()
	items, at := ctl.trayPanelItems(tx), tp.Selected
	if tp.SubOpen && tp.SubKeyboard {
		items, at = ctl.trayServerItems(tx), tp.SubSelected
	}
	if at >= 0 && at < len(items) && !items[at].isOff() {
		items[at].do()
	}
}

// trayPointed notes the item under the pointer. While the pointer chooses, and
// not the keys, it is the one chosen.
func trayPointed(items []trayItem, key string, over *string, keys bool, selected *int) {
	*over = key
	if i := trayItemAt(items, key); i >= 0 && !keys {
		*selected = i
	}
}

func trayItemAt(items []trayItem, key string) int {
	return slices.IndexFunc(items, func(it trayItem) bool { return it.key == key })
}

// trayCopy puts text on the clipboard, and has the item that did it say so for
// a moment.
func (ctl *Controller) trayCopy(key, text string) {
	tp, c := &ctl.TrayPanel, ui.Current()
	c.WriteClipboard(text)
	if tp.forget != nil {
		tp.forget()
	}
	tp.copied, tp.forget = key, c.After(trayCopiedShows, func() { tp.copied = "" })
}

// trayWindow is a window of the menu bar: the system's material shows through
// where it has one.
func (ctl *Controller) trayWindow(content func(col ui.Element, p kit.Palette)) {
	c := ui.Current()
	vibrant := c.Vibrancy()
	c.Root().Style(s.Radius(trayPanelCornerRadius), s.Overflow(s.Clip), s.When(vibrant.Get, s.Background(s.Transparent)))
	ctl.host.InWindowLook(func(p kit.Palette) {
		col := ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Padding(trayPanelPadding), s.When(func() bool { return !vibrant.Get() }, s.Background(p.Canvas)))
		content(col, p)
	})
}

// TrayPanelView is the panel under the icon in the menu bar.
func (ctl *Controller) TrayPanelView() {
	ctl.trayWindow(func(col ui.Element, p kit.Palette) {
		tp, tx := &ctl.TrayPanel, ctl.host.Tx()
		items := ctl.trayPanelItems(tx)
		col.OnHover(func(in bool) {
			if !in {
				ctl.closesSoon()
			}
		}).OnPointerMove(func(_, _ float32) { ctl.trayPointerMoved(items) })
		ctl.trayPanelKeys()

		rows := newTrayRows(col, p, items, func() int {
			switch {
			case tp.SubOpen:
				return 0
			case !tp.Keyboard:
				return trayItemAt(items, tp.over)
			case items[tp.Selected].draw == nil:
				return -1
			}
			return tp.Selected
		}, func(key string) { trayPointed(items, key, &tp.over, tp.Keyboard, &tp.Selected) })
		col.Children(func() {
			live.Show(func() bool { return len(ctl.trayTriage()) > 0 }, func() {
				ctl.renderTrayTriage(p, tx)
				trayDivider(p)
			})
			for i, it := range items {
				switch it.key {
				case trayVersionsKey:
					ctl.renderTrayVersions(p, tx, it)
					trayDivider(p)
					ctl.renderTrayResources(p, tx)
					trayDivider(p)
					live.Show(func() bool { return len(ctl.host.ResidentRemoteDesktops()) > 0 }, func() {
						ctl.renderTrayRemoteDesktops(p, tx)
						trayDivider(p)
					})
				default:
					rows.row(i)
				}
			}
		})
	})
}

// trayPointerMoved has the pointer choose, no longer the keys, and opens and
// closes the server's menu as it comes to its row and to others.
func (ctl *Controller) trayPointerMoved(items []trayItem) {
	tp := &ctl.TrayPanel
	onServer := tp.over == trayServerKey
	if !tp.Keyboard && !tp.SubKeyboard && onServer == tp.SubOpen && tp.closing == nil {
		live.Quiet()
		return
	}
	tp.Keyboard, tp.SubKeyboard = false, false
	trayPointed(items, tp.over, &tp.over, false, &tp.Selected)
	switch {
	case onServer:
		ctl.openTraySubmenu(false)
	case tp.SubOpen:
		ctl.closeTraySubmenu()
	}
}

func (ctl *Controller) trayPanelKeys() {
	tp := &ctl.TrayPanel
	ui.Shortcut(0, ui.KeyDown, func() { ctl.trayMoveSelection(1) })
	ui.Shortcut(0, ui.KeyUp, func() { ctl.trayMoveSelection(-1) })
	ui.Shortcut(0, ui.KeyRight, func() {
		if tp.Selected == 0 && !(tp.SubOpen && tp.SubKeyboard) {
			ctl.openTraySubmenu(true)
		}
	})
	ui.Shortcut(0, ui.KeyLeft, ctl.leaveTraySubmenu)
	ui.Shortcut(0, ui.KeyBackspace, ctl.leaveTraySubmenu)
	ui.Shortcut(0, ui.KeyEscape, func() {
		if tp.SubOpen {
			ctl.leaveTraySubmenu()
			return
		}
		ctl.CloseTrayPanel()
	})
	ui.Shortcut(0, ui.KeyEnter, ctl.trayActivate)
	ui.Shortcut(0, ui.KeySpace, ctl.trayActivate)
	if mods, key, ok := ctl.host.ShortcutBindingFor("client.screensaver"); ok {
		ui.Shortcut(mods, key, ctl.trayScreensaver)
	}
	ui.Shortcut(ui.Super, ui.KeyComma, ctl.traySettings)
	ui.Shortcut(ui.Super, ui.KeyQ, ctl.trayQuit)
}
