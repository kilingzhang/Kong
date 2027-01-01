package workspace

import (
	"log"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// RenderShell draws the frame of the window: the column of sides, the list of the
// side the user is on, and the panes. A narrow window has the first two in a
// drawer, and a phone has pages instead. It takes the room it is given.
func (w *Controller) RenderShell(t *ui.Theme, p kit.Palette, m kit.UIMetrics) {
	d := w.pen(t, p, m)
	live.From(w.UsesPhoneSessionRoot, func(phone bool) {
		if phone {
			d.renderPhone()
			return
		}
		d.renderWindow()
	})
}

// shell is the frame of a window that is not as narrow as a phone.
type shell struct {
	*pen
	// barH is the height of the title bar.
	barH func() float32
	// column and list are how much of the column of sides and of the list shows.
	column, list *ui.Animated
	// peeks is whether the folded column shows for a moment.
	peeks ui.Signal[bool]
	at    func() shellPlaces
}

// shellPlaces is where the parts of the frame stand, from the left.
type shellPlaces struct {
	// column and list are the widths that show, and listW the width the list is
	// laid out at.
	column, list, listW float32
	// mark is where Kong's mark starts in the title bar while the column does not
	// have it, markShown how much of it there is, and name how much of its name.
	mark, markShown, name float32
	// listButton is where the button starts that folds the list away.
	listButton float32
	// titleRoom is what the buttons take at the left of the content's title bar.
	titleRoom float32
}

func (f *shell) compact() bool { return f.NavA.CompactWorkspace }

// hasList reports whether the list belongs beside the content: not in a narrow
// window, and not beside a page.
func (f *shell) hasList() bool { return !f.compact() && !f.EnsureLayout().InPage() }

func (f *shell) places() (at shellPlaces) {
	if f.compact() {
		return at
	}
	size, usable := kit.WorkspaceControlSize(28), f.host.Viewport().UsableW
	shown := max(0, f.column.Get())
	at.listW, at.column = f.EffectiveSidebarWidth(usable), SideColumnWidth*shown
	// The window's buttons, then Kong's mark while the column does not have it,
	// then the list's button while that is folded away. What reaches into the
	// content is left free in its header.
	at.mark, at.markShown = f.markPlace(f.barH(), shown)
	buttons, content := f.windowButtonsWidth(), at.column
	buttons += (at.mark + size - buttons) * at.markShown
	at.listButton = max(buttons+4, at.column+8)
	if f.hasList() {
		out := max(0, f.list.Get())
		at.list = at.listW * out
		content += at.list
		at.listButton = max(at.listButton, content-size-8)
		buttons = at.listButton + size
		// The name goes before the list is folded, and stays out of a list
		// without room for it.
		right := size + 8
		if f.touch {
			right += size + 4 // New Chat
		}
		if at.mark-at.column+size+52 <= at.listW-right {
			at.name = max(0, min(1, out*3-2))
		}
	}
	at.titleRoom = max(0, buttons-content)
	return at
}

func (d *pen) renderWindow() {
	mode := kit.MotionContextMode()
	f := &shell{pen: d, barH: live.Of(func() float32 { return d.TitleBarHeight(d.m) })}
	f.column = kit.SidebarProgress(func() bool { return !d.SideColumnHidden() }, mode)
	f.list = kit.SidebarProgress(func() bool { return !d.host.Collapsed() }, mode)
	f.at = live.Memo(f.places)
	frame := ui.Box().Key("shell-frame").Style(filled)
	if !d.touch {
		frame.OnScroll(d.swipeSidebar)
	}
	frame.Children(func() {
		ui.Row().Style(filled, s.Align(s.Stretch)).Children(func() {
			live.Show(func() bool { return f.at().column > 0 }, f.renderColumn)
			live.Show(func() bool { return f.at().list > 0 }, f.renderList)
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
				live.Show(func() bool { return f.compact() && f.togglePane() == "" }, f.renderCompactBar)
				d.renderContent(f.barH, func() float32 { return f.at().titleRoom })
			})
		})
		live.Show(f.hasList, func() {
			f.renderListButton()
			live.Show(func() bool { return f.list.Get() >= .999 }, f.renderListGrip)
		})
		f.renderPeek()
		live.Show(func() bool { return f.at().markShown > 0.001 }, f.renderMark)
		live.Show(f.compact, f.renderDrawer)
	})
}

// TitleBar is what the window's own buttons take of its title bar, on a computer.
func (w *Controller) TitleBar() ui.TitleBar {
	if !w.IsDesktopPlatform() {
		return ui.TitleBar{}
	}
	return ui.Current().TitleBar().Get()
}

// TitleBarHeight is the height of the title bar, which has the header of the
// panes at the top.
func (w *Controller) TitleBarHeight(m kit.UIMetrics) float32 {
	if vp := w.host.Viewport(); vp.IsShort() && vp.KeyboardOpen {
		return 36
	}
	return kit.WorkspaceControlSize(max(w.TitleBar().Height, m.PaneHeaderHeight))
}

// renderContent draws the panes. A swipe on a trackpad goes back and forth
// through what they showed. titleRoom is what the window's buttons take at the
// left of its title bar.
func (d *pen) renderContent(barH, titleRoom func() float32) {
	slot := ui.Box().Key("content-slot").Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.MinHeight(0))
	// An element that hears of scrolling takes a finger that drifts from the
	// button beneath it, so nothing listens where no trackpad is.
	if d.IsDesktopPlatform() && !kit.HasTouchPointer() {
		slot.OnScroll(d.host.HandleContentHistoryGesture)
	}
	slot.Children(func() {
		d.workspace(barH, titleRoom)
		d.host.HistorySwipeOverlay(d.p)
	})
}

// slot is room for a part as it folds away to the left: wide what shows of it, and
// whole what it is laid out at.
func slot(key string, wide, whole func() float32, part func()) ui.Element {
	return ui.Box().Key(key).Style(s.Width(wide), s.NoShrink(true), s.Overflow(s.Clip)).Children(func() {
		ui.Column().Style(s.Width(whole), s.Height(s.Fill), s.NoShrink(true), s.MarginLeft(func() float32 { return wide() - whole() })).Children(part)
	})
}

func (f *shell) renderColumn() {
	// Next to the content the column goes on with its title bar.
	beside := live.Of(func() s.Color {
		if at := f.at(); f.hasList() && at.list >= 1 {
			return s.Color{}
		}
		_, active, _, _ := f.host.MainSurfaces(f.t, f.p)
		return active
	})
	slot("side-column-slot", func() float32 { return f.at().column }, live.Just(SideColumnWidth), func() {
		f.renderSideColumn(sideColumn{barH: f.barH, width: live.Just(SideColumnWidth), beside: beside})
	})
}

func (f *shell) renderList() {
	el := slot("sidebar-slot", func() float32 { return f.at().list }, func() float32 { return f.at().listW }, func() { f.renderSidebar(f.barH) })
	f.host.TrackLayoutGuide(f.tx.LayoutGuidesSidebar, el)
}

// renderCompactBar draws the title bar of a narrow window whose panes have no
// place for the button of the sidebar.
func (f *shell) renderCompactBar() {
	bar := ui.Row().Key("compact-chrome").Style(s.Height(f.barH), s.NoShrink(true), s.PaddingRight(8), s.PaddingLeft(live.Of(func() float32 { return max(8, f.TitleBar().Left+8) })))
	if f.IsDesktopPlatform() {
		bar.DragWindow()
	}
	bar.Children(func() {
		live.From(func() string {
			if f.NavA.PhoneWorkspace && f.CanPopCompactPane() {
				return f.EnsureLayout().ActiveWindow().FocusedBlockID
			}
			return ""
		}, func(over string) {
			if over != "" {
				f.renderPaneBack(over)
				return
			}
			f.renderSidebarToggle(false)
		})
	})
}

// SidebarBodyTop is what the list of a side keeps off the line under the title
// bar.
const SidebarBodyTop = float32(8)

// renderSidebar draws the list of the side the user is on, under its part of the
// title bar. Kong's mark is at the top of the column of sides beside it.
func (d *pen) renderSidebar(barH func() float32) {
	surface, _, _, _ := d.host.MainSurfaces(d.t, d.p)
	desktop := d.IsDesktopPlatform()
	// Over the native material the sidebar is a translucent step, not a fill, so
	// the desktop keeps showing through it.
	ui.Column().Key("sidebar").Style(filled, s.Background(surface)).Children(func() {
		bar := ui.Box().Key("sidebar-titlebar").Style(s.Height(barH), s.NoShrink(true))
		if desktop {
			bar.DragWindow()
		}
		bar.Children(func() {
			live.From(func() bool { return d.NavA.CompactWorkspace }, func(drawer bool) { d.renderSidebarButtons(barH, drawer) })
		})
		// The title bar above already takes the area where macOS shows the
		// window's buttons in full screen, so the search stays close to it.
		top := float32(2)
		if desktop {
			d.titleBarLine(func() float32 { return barH() - .5 })
			top = SidebarBodyTop
		}
		d.host.RenderSidebarBody(d.p, live.Just(top))
		// One point of line separates the glass of the sidebar from the pane in
		// both schemes: lit in dark mode, and a subtle dark hairline in light mode.
		edge, width := d.host.SidebarEdgeColor(d.t.Dark, d.p)
		live.Show(func() bool { return edge.A > 0 && !d.NavA.CompactWorkspace }, func() {
			ui.Box().Key("sidebar-edge").Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Right(0), s.Width(width), s.Background(edge)).IgnoreInput(true)
		})
	})
}

// renderSidebarButtons draws what stands at the right of the sidebar's title bar:
// for a finger the button of a new chat, and in the drawer of a narrow window the
// one that closes it.
func (d *pen) renderSidebarButtons(barH func() float32, drawer bool) {
	if !drawer && !d.touch {
		return
	}
	size := kit.WorkspaceControlSize(28)
	right := float32(8)
	if !drawer {
		right = size + 12 // the button that folds the list away
	}
	ui.Row().Key("compact-sidebar-top-actions").Style(s.Position(s.Absolute), s.Right(right), s.Gap(2), s.Top(func() float32 { return (barH() - size) / 2 })).Children(func() {
		if d.touch {
			d.barButton("sidebar-top-new-chat", d.tx.SidebarNewChat(), kit.AgentSquarePenIcon, size, d.p.Muted).OnClick(func() {
				kit.PlayTouchHapticSelection()
				d.NavA.CompactSidebarOpen = false
				d.host.TriggerShortcutNewSession()
			})
		}
		if drawer {
			d.renderSidebarToggle(true)
		}
	})
}

// renderListButton draws the button that folds the list away and brings it back.
func (f *shell) renderListButton() {
	tone := f.p.Muted
	if f.host.Material() == 0 {
		tone = f.p.Text.Alpha(kit.ChromeMuted(f.t.Dark))
	}
	h := kit.WorkspaceControlSize(max(26, f.m.ControlHeight))
	tip := live.Of(func() string {
		label := f.tx.HideSidebar()
		if f.host.Collapsed() {
			label = f.tx.ShowSidebar()
		}
		if keys := f.host.ShortcutDisplayFor("client.sidebar.toggle"); keys != "" {
			label += "  " + keys
		}
		return label
	})
	f.renderSidebarToggle(false).Tooltip(tip).Style(s.Position(s.Absolute), s.Left(func() float32 { return f.at().listButton }), s.Top(func() float32 { return (f.barH() - h) / 2 }),
		s.Height(h), s.Radius(6), s.TextColor(tone))
}

// The list is at least and at most as wide as this by hand.
const (
	sidebarLeast = float32(220)
	sidebarMost  = float32(380)
)

// renderListGrip draws the edge between the list and the content, which the
// pointer and the arrow keys move.
func (f *shell) renderListGrip() {
	c := ui.Current()
	wide := float32(8)
	if f.touch {
		wide = 28
	}
	resize := func(w float32) { f.host.SetSidebarWidth(min(sidebarMost, max(sidebarLeast, w))) }
	step := func(by float32) {
		resize(f.at().listW + by)
		f.host.PreferencesChanged()
	}
	var from, was float32
	held := false
	let := func() {
		if held {
			held = false
			kit.ClearWorkspaceResizePhase()
			f.host.PreferencesChanged()
		}
	}
	ui.OnCleanup(func() {
		if held {
			c.Post(let)
		}
	})
	ui.Box().Key("sidebar-divider").Role(ui.RoleSplitter).Label(f.tx.ResizeSidebar()).Focusable().
		Style(s.Position(s.Absolute), s.Top(f.barH), s.Bottom(8), s.Width(wide), s.Cursor(s.CursorResizeEW),
			s.Left(func() float32 { at := f.at(); return at.column + at.listW - wide/2 })).
		DragAxis(s.Horizontal).OnPointer(func(ev ui.PointerEvent) {
		switch {
		case ev.Kind == ui.PointerRelease || ev.Kind == ui.PointerCancel:
			let()
		case ev.Kind == ui.PointerPress && ev.Button == 0:
			from, was, held = ev.Window.X, f.at().listW, true
			kit.SetPointerDragShield(kit.ResizeAxisHorizontal)
		case ev.Kind == ui.PointerMove && held:
			resize(was + ev.Window.X - from)
			kit.SetWorkspaceResizePhase(kit.ResizeAxisHorizontal)
		}
	}).
		OnShortcut(0, ui.KeyLeft, func() { step(-8) }).OnShortcut(0, ui.KeyRight, func() { step(8) })
}

// EffectiveSidebarWidth is the width the session list is laid out at in a
// window. The stored preference survives so widening the window restores the
// user's choice, while narrow windows cap the list at SidebarWidthRatioMax of
// what the column of sides leaves, so the main area keeps usable room. The
// column counts also while it is folded away, so folding it moves the list and
// does not resize it.
// SidebarWidthFloor keeps the list readable when the window is extremely
// narrow.
func (w *Controller) EffectiveSidebarWidth(winW float32) float32 {
	pref := w.host.SidebarWidth()
	if pref <= 0 {
		pref = kit.Metrics(w.host.Density() == 1).SidebarWidth
	}
	if winW <= 0 {
		return pref
	}
	return min(pref, max(SidebarWidthFloor, (winW-SideColumnWidth)*SidebarWidthRatioMax))
}

func (w *Controller) SyncMainWindowMaterial() {
	win := w.host.Window()
	if win == nil || win.IsDestroyed() {
		return
	}
	target := mygo.VibrancyNone
	if w.host.Material() == 0 {
		target = mygo.VibrancyHUD
	}
	if w.host.AppliedVibrancy() != target {
		win.SetVibrancy(target)
		w.host.SetAppliedVibrancy(target)
	}
}

func (w *Controller) EnsureMainWindow() *mygo.Window {
	if cur := w.host.Window(); cur != nil && !cur.IsDestroyed() {
		return cur
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title: w.host.Tx().AppName(), Width: 1360, Height: 840, MinWidth: MainWindowMinWidth, MinHeight: 556,
		TitleBarStyle: mygo.TitleBarHidden, TitleBarHeight: DefaultTitleBarHeight,
		TrafficLightPosition: &mygo.Point{X: MainTrafficLightX, Y: MainTrafficLightY}, Transparent: true, StateKey: "main", Hidden: true, Content: ui.View(w.host.MainView),
		Page: mygo.PageOptions{DevTools: mygo.DevToolsEnabled},
	})
	win.SetActiveAppearance(true)
	w.host.SetWindow(win)
	w.host.SetAppliedVibrancy("")
	w.SyncMainWindowMaterial()
	if err := w.host.ConfigureWindowChrome(win, func() {
		w.host.SetFullScreen(false)
		live.Changed()
	}); err != nil {
		log.Printf("Configure native window chrome: %v", err)
	}
	w.host.SyncMetalHUD(win)
	w.host.SetFullScreen(w.IsDesktopPlatform() && win.IsFullScreen())
	w.host.SetWindowMinimized(win.IsMinimized())
	w.host.SetWindowUnfocused(!win.IsFocused())
	win.OnBlur(func() {
		w.host.SetWindowUnfocused(true)
	})
	win.OnFocus(func() {
		w.host.SetWindowUnfocused(false)
		w.host.MarkVisibleActiveSessionRead()
		live.Changed()
	})
	win.OnMinimize(func() {
		w.host.SetWindowMinimized(true)
		live.Changed()
	})
	win.OnRestore(func() {
		w.host.SetWindowMinimized(false)
		w.host.MarkVisibleActiveSessionRead()
		live.Changed()
	})
	win.OnEnterFullScreen(func() {
		w.host.SetFullScreen(w.IsDesktopPlatform())
		if w.IsDesktopPlatform() {
			w.host.OnSettingsLeftFullScreen(true)
		}
		live.Changed()
	})
	win.OnLeaveFullScreen(func() {
		w.host.SetFullScreen(false)
		w.host.OnSettingsLeftFullScreen(false)
		live.Changed()
	})
	win.OnClosed(func() {
		w.host.StopAllAudioAndRecording()
		if w.host.Window() == win {
			w.host.SetWindow(nil)
			w.host.CloseMobileBrowser()
			w.host.SetWindowMinimized(false)
			w.host.SetWindowUnfocused(false)
			w.host.SetAppliedVibrancy("")
		}
	})
	return win
}

func (w *Controller) OpenMainWindow() {
	w.host.SetBackgrounded(false)
	w.host.SetWindowMinimized(false)
	w.host.SetWindowUnfocused(false)
	w.host.UpdateDockVisibility()
	win := w.EnsureMainWindow()
	win.Show()
	win.Focus()
	w.host.MarkVisibleActiveSessionRead()
}

func (w *Controller) ToggleSidebar() {
	if w.UsesPhoneSessionRoot() {
		w.NavA.PhoneOnSessionList = !w.NavA.PhoneOnSessionList
		if w.NavA.PhoneOnSessionList {
			if w.PhoneShell.Tab == kit.PhoneTabUsage {
				w.host.MobileActivateUsageTab()
			}
		} else {
			if w.PhoneShell.Tab == kit.PhoneTabUsage {
				w.host.MobileDeactivateUsageTab()
			}
			w.host.MarkVisibleActiveSessionRead()
		}
		w.host.RefreshMain()
		return
	}
	if w.NavA.CompactWorkspace {
		w.NavA.CompactSidebarOpen = !w.NavA.CompactSidebarOpen
		if !w.NavA.CompactSidebarOpen {
			w.host.MarkVisibleActiveSessionRead()
		}
		w.host.RefreshMain()
		return
	}
	if w.EnsureLayout().InPage() {
		return // no list to hide
	}
	w.host.SetCollapsed(!w.host.Collapsed())
	w.host.RefreshMain()
}
