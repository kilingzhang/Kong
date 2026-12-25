package workspace

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"log"
	"math"
)

func (w *Controller) RenderDesktopWorkspace(c *ui.Context, bar ui.TitleBar, shell ui.Element, args DesktopWorkspaceArgs) {
	t, p, m, windowW, h := args.Theme, args.Pal, args.Met, args.WindowW, args.H
	tx := w.host.Tx(c)
	shown := !w.host.Collapsed()
	progress := kit.SidebarProgress(shell, kit.BoolToFloat(shown), kit.MotionMode(w.host.Motion()), c.Preferences().ReduceMotion)
	if !w.host.Collapsed() && progress >= .999 && !w.EnsureLayout().InPage() {
		w.resizeSidebar(c, h)
	} else if w.SidebarDrag.SidebarDragging {
		w.SidebarDrag.SidebarDragging = false
		if w.SplitResize.NodeID == "__sidebar__" {
			w.SplitResize = WorkspaceResizeState{}
		}
		w.host.PreferencesChanged()
	}
	_, safeRight, _, safeLeft := c.SafeArea()
	contentW := max(float32(0), windowW-safeLeft-safeRight)
	// A page has no list beside it.
	list := !w.EnsureLayout().InPage()
	if !list {
		progress = 1
	}
	sidebarW := w.EffectiveSidebarWidth(contentW)
	width := max(float32(0), sidebarW*progress)
	columnShown := kit.SideColumnProgress(shell, kit.BoolToFloat(!w.SideColumnHidden()), kit.MotionMode(w.host.Motion()), c.Preferences().ReduceMotion)
	columnTaken := SideColumnWidth * columnShown
	columnToggle := w.sideColumnToggleLeft(c, columnShown)
	// The window's buttons, then the column's, then the list's while it is
	// folded away. What reaches into the content is left free in its header.
	buttonsEnd, contentLeft := columnToggle+w.TouchControlSize(c, 28), columnTaken
	listToggle := buttonsEnd + 4
	if list {
		contentLeft += width
		listToggle = max(listToggle, contentLeft-w.TouchControlSize(c, 28)-8)
		buttonsEnd = listToggle + w.TouchControlSize(c, 28)
	}
	titleRoom := max(0, buttonsEnd-contentLeft)
	beside := ui.Transparent
	if !list || width < 1 {
		_, beside, _, _ = w.host.MainSurfaces(t, p)
	}
	shell.Children(func() {
		ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
			if columnShown > 0 {
				ui.Box(c.Key("side-column-slot")).Width(columnTaken).Shrink(0).Clip().Children(func() {
					ui.Column(c).Width(SideColumnWidth).FillHeight().Margin(0, 0, 0, columnTaken-SideColumnWidth).Children(func() {
						w.renderSideColumn(c, t, p, sideColumnArgs{barH: h, height: w.host.Viewport().UsableH, width: SideColumnWidth, beside: beside})
					})
				})
			}
			if !list {
				w.RenderContentSlot(c, t, p, m, h, titleRoom)
				return
			}
			ui.Box(c.Key("sidebar-slot")).Bind(w.host.SidebarGuideHandle()).Width(width).Shrink(0).Clip().Children(func() {
				ui.Column(c).Width(sidebarW).FillHeight().Margin(0, 0, 0, width-sidebarW).Children(func() { w.Sidebar(c, t, p, m, h) })
			})
			w.host.TrackLayoutGuide(tx.LayoutGuidesSidebar(), w.host.SidebarGuideHandle())
			w.RenderContentSlot(c, t, p, m, h, titleRoom)
		})
	})
	if list {
		w.toggle(c, t, p, m, h, listToggle)
	}
	name := float32(0)
	if list {
		// The name goes before the list is folded, and stays out of a list
		// without room for it.
		right := w.TouchControlSize(c, 28) + 8
		if w.UseTouchUI(c) {
			right += w.TouchControlSize(c, 28) + 4 // New Chat
		}
		if columnToggle-columnTaken+w.TouchControlSize(c, 28)+52 <= sidebarW-right {
			name = max(0, min(1, progress*3-2))
		}
	}
	w.renderSidePeek(c, shell, t, p, h, columnShown)
	w.sideColumnToggle(c, t, p, m, h, columnToggle, name)
}

// RenderContentSlot draws the content. titleRoom is what the window's buttons
// take at the left of its title bar.
func (w *Controller) RenderContentSlot(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, topH, titleRoom float32) {
	slot := ui.Box(c.Key("content-slot")).Grow(1).MinHeight(0).MinWidth(0)
	slot.HandleInput(func(ev ui.InputEvent) bool {
		return w.host.HandleContentHistoryGesture(c, ev)
	})
	slot.Children(func() {
		w.WorkspaceLayoutView(c, t, p, m, topH, titleRoom)
		w.host.HistorySwipeOverlay(c, p)
	})
}

func (w *Controller) Sidebar(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barHeight float32) {
	phoneRoot := w.UsesPhoneSessionRoot()
	vp := w.host.Viewport()
	topInset := float32(0)
	rowH := barHeight
	sidebarSurface, _, _, _ := w.host.MainSurfaces(t, p)
	side := ui.Column(c).FillWidth().FillHeight().MinHeight(0)
	if phoneRoot {
		// phone-home-root already paints the active canvas edge-to-edge underneath Sidebar.
		topInset = kit.PhoneTopSafeInset(vp, w.IsDesktopPlatform())
		rowH = max(barHeight, kit.PhoneTopBarRowHeight)
		if !w.IsDesktopPlatform() {
			rowH = kit.PhoneTopBarRowHeight
		}
		barHeight = topInset + rowH
	} else if sidebarSurface.A > 0 {
		// Over the native material the sidebar is a translucent step, not a
		// fill, so the desktop keeps showing through it.
		side.Background(sidebarSurface)
	}
	side.Children(func() {
		titleBarBox := ui.Box(c.Key("sidebar-titlebar")).FillWidth().Height(barHeight).Shrink(0)
		if w.IsDesktopPlatform() {
			titleBarBox.DragWindow()
		}
		titleBarBox.Children(func() {
			if phoneRoot {
				tx := w.host.Tx(c)
				disableMotion := kit.MotionDisabled(w.host.Motion(), c)
				ui.Row(c.Key("phone-sessions-topbar")).Fill().
					Padding(topInset, 14+vp.SafeRight, 0, 14+vp.SafeLeft).
					Gap(8).AlignItems(ui.Center).Children(func() {
					kit.PhoneHomeTopBarTitle(c, kit.PhoneHomeTopBarTitleOpts{
						Key:           "sidebar-brand-row",
						Title:         tx.MobileTabSessions(),
						Theme:         t,
						Palette:       p,
						Running:       w.host.AnySessionRunning(),
						DisableMotion: disableMotion,
						Height:        w.TouchControlSize(c, 28),
						OnClick: func() {
							if w.host.SidebarListScrollY() > 1 {
								w.TouchHapticLight(c)
								w.host.ScrollSidebarListToTop(disableMotion)
								c.Invalidate()
							}
						},
					})
					ui.Spacer(c)
					ui.Row(c.Key("phone-sessions-top-actions")).Gap(kit.PhoneTopBarActionGap).
						Margin(0, kit.PhoneTopBarActionRightBleed, 0, 0).AlignItems(ui.Center).Children(func() {
						w.renderPhoneHomeTopBarUtilities(c, t, p, tx, "phone-sessions", disableMotion)
					})
				})
				if w.host.SidebarListScrollY() > 2 {
					kit.ApplyMobileTopBarFrostedGlass(c, titleBarBox, kit.PhonePageCanvas(t.Dark, p), w.IsDesktopPlatform(), w.host.Material() == 0)
					kit.PhoneHomeTopBarScrollHairline(c, "phone-root-nav-hairline", p)
				}
				return
			}
			// The brand lives in the title bar, so the sidebar header starts
			// with search. In a wide window it folds the column of sides, and
			// sideColumnToggle draws it.
			brandLeft := max(16, w.windowButtonsWidth(c)+14-SideColumnWidth)
			brandTop := max(0, (barHeight-w.TouchControlSize(c, 28))/2)
			brandH := w.TouchControlSize(c, 28)
			if w.NavA.CompactWorkspace {
				brand := ui.ButtonBase(c.Key("sidebar-brand-row")).Absolute().Left(brandLeft).Top(brandTop).
					Height(brandH).Padding(0, 6, 0, 0).Radius(8).Gap(6).
					AlignItems(ui.Center).TabStop(false).FocusRing(false).Label("Kong")
				kit.ApplyTouchPressScale(c, brand, 0.96, kit.MotionDisabled(w.host.Motion(), c))
				brand.Children(func() {
					kit.RenderPixelKongMark(c, 14, t.Dark, p, w.host.AnySessionRunning(), kit.MotionDisabled(w.host.Motion(), c))
					ui.Text(c, "Kong").FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				})
				brand.OnClick(func() {
					if w.host.SidebarListScrollY() > 1 {
						w.TouchHapticLight(c)
						w.host.ScrollSidebarListToTop(kit.MotionDisabled(w.host.Motion(), c))
						c.Invalidate()
					}
				})
			}
			if w.NavA.CompactWorkspace {
				size := w.TouchControlSize(c, 28)
				if w.UseTouchUI(c) {
					tx := w.host.Tx(c)
					ui.Row(c.Key("compact-sidebar-top-actions")).Absolute().Top((barHeight - size) / 2).Right(8).Gap(2).AlignItems(ui.Center).Children(func() {
						newBtn := ui.ButtonBase(c.Key("sidebar-top-new-chat")).Size(size, size).Radius(8).Center().Shrink(0).
							Label(tx.SidebarNewChat()).Tooltip(tx.SidebarNewChat())
						col := p.Muted
						if newBtn.Pressed() {
							newBtn.Background(p.Pressed)
							col = p.Text
						} else if kit.TouchHover(c, newBtn) {
							newBtn.Background(p.Hover)
							col = p.Text
						}
						kit.ApplyTouchPressScale(c, newBtn, 0.92, kit.MotionDisabled(w.host.Motion(), c))
						newBtn.Children(func() { kit.AgentSquarePenIcon.StandardView(c, col) })
						newBtn.OnClick(func() {
							w.TouchHapticSelection(c)
							w.NavA.CompactSidebarOpen = false
							w.host.TriggerShortcutNewSession()
						})
						w.CompactSidebarToggle(c, p, true)
					})
				} else {
					w.CompactSidebarToggle(c, p, true).Absolute().Top((barHeight - size) / 2).Right(8)
				}
			} else if w.UseTouchUI(c) {
				size := w.TouchControlSize(c, 28)
				tx := w.host.Tx(c)
				rightOffset := size + 12
				newBtn := ui.ButtonBase(c.Key("sidebar-top-new-chat")).Absolute().Top((barHeight-size)/2).Right(rightOffset).
					Size(size, size).Radius(8).Center().Shrink(0).
					Label(tx.SidebarNewChat()).Tooltip(tx.SidebarNewChat())
				col := p.Muted
				if newBtn.Pressed() {
					newBtn.Background(p.Pressed)
					col = p.Text
				} else if kit.TouchHover(c, newBtn) {
					newBtn.Background(p.Hover)
					col = p.Text
				}
				kit.ApplyTouchPressScale(c, newBtn, 0.92, kit.MotionDisabled(w.host.Motion(), c))
				newBtn.Children(func() { kit.AgentSquarePenIcon.StandardView(c, col) })
				newBtn.OnClick(func() {
					w.TouchHapticSelection(c)
					w.host.TriggerShortcutNewSession()
				})
			}
		})
		// The title-bar row above already occupies the area where macOS reveals
		// the traffic-light capsule in full screen, so the search header stays
		// tied to it instead of reserving a second band.
		topPadding := float32(2)
		if phoneRoot {
			topPadding = 0
		}
		w.host.RenderSidebarBody(c, t, p, m, topPadding)
		// The reference app separates the glass sidebar from the pane with a one point line
		// in both schemes: a lit line in dark mode and a subtle dark hairline
		// in light mode reinforcing the sidebar's tonal step.
		edge, edgeWidth := w.host.SidebarEdgeColor(t.Dark, p)
		if edge.A > 0 && !w.NavA.CompactWorkspace {
			ui.Box(c.Key("sidebar-edge")).Absolute().Top(0).Bottom(0).Width(edgeWidth).Background(edge).Right(0)
		}
	})
}

func (w *Controller) toggle(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, h, left float32) {
	tx := w.host.Tx(c)
	safeTop, _, _, safeLeft := c.SafeArea()
	label := tx.HideSidebar()
	if w.host.Collapsed() {
		label = tx.ShowSidebar()
	}
	toggleWidth := w.TouchControlSize(c, 28)
	th := w.TouchControlSize(c, max(float32(26), m.ControlHeight))
	top := (h - th) / 2
	tip := label
	if sc := w.host.ShortcutDisplayFor("client.sidebar.toggle"); sc != "" {
		tip += "  " + sc
	}
	b := ui.ButtonBase(c.Key("sidebar-toggle")).Absolute().Left(safeLeft+left).Top(safeTop+top).Size(toggleWidth, th).Radius(6).
		Center().Label(label).Tooltip(tip)
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if b.Hovered() {
		b.Background(p.Hover)
	}
	iconColor := p.Muted
	if w.host.Material() == 0 {
		iconColor = p.Text.Alpha(kit.ChromeMuted(t.Dark))
	}
	if b.Hovered() || b.Pressed() {
		iconColor = p.Text
	}
	b.Children(func() { kit.SidebarIcon.StandardView(c, iconColor) })
	b.OnClick(func() { w.ToggleSidebar() })
}

func (w *Controller) resizeSidebar(c *ui.Context, h float32) {
	tx := w.host.Tx(c)
	vp := w.host.Viewport()
	safeTop, safeRight, hwBottom, safeLeft := vp.SafeTop, vp.SafeRight, vp.HWBottom, vp.SafeLeft
	contentW := max(float32(0), vp.WindowW-safeLeft-safeRight)
	sideW := w.EffectiveSidebarWidth(contentW)
	column := w.SideColumnTaken()
	gripW := float32(8)
	if w.UseTouchUI(c) {
		gripW = 28
	}
	grip := ui.Box(c.Key("sidebar-divider")).Bind(&w.SidebarDrag.SidebarHandle).Absolute().
		Top(safeTop + h).Bottom(hwBottom + 8).Width(gripW).Cursor(ui.CursorResizeEW).Label(tx.ResizeSidebar()).Focusable()
	btn, ok := grip.PressedButton()
	pressed := ok && btn == 0
	if pressed {
		grip.PressedPointer()
		ptrX, _, _ := c.Root().PointerPosition()
		now := c.Now()
		if !w.SidebarDrag.SidebarDragging {
			w.SidebarDrag.SidebarDragging = true
			w.SidebarDrag.SidebarDragBase = sideW
			w.SidebarDrag.SidebarStartX = ptrX
			w.SidebarDrag.SidebarLastPtrX = ptrX
			w.SplitResize = WorkspaceResizeState{
				Active:     true,
				Moving:     false,
				NodeID:     "__sidebar__",
				Axis:       kit.ResizeAxisHorizontal,
				LastMoveAt: now,
			}
		} else if math.Abs(float64(ptrX-w.SidebarDrag.SidebarLastPtrX)) >= 0.5 {
			w.SidebarDrag.SidebarLastPtrX = ptrX
			w.SplitResize.Moving = true
			w.SplitResize.LastMoveAt = now
			delta := ptrX - w.SidebarDrag.SidebarStartX
			w.host.SetSidebarWidth(min(float32(380), max(float32(220), w.SidebarDrag.SidebarDragBase+delta)))
			sideW = w.EffectiveSidebarWidth(contentW)
		} else if w.SplitResize.Moving && now.Sub(w.SplitResize.LastMoveAt) >= kit.ResizePauseSettleDelay {
			w.SplitResize.Moving = false
		}
		kit.SetWorkspaceResizePhase(c, kit.ResizeAxisHorizontal, w.SplitResize.Moving, w.SplitResize.LastMoveAt)
	} else if w.SidebarDrag.SidebarDragging {
		w.SidebarDrag.SidebarDragging = false
		if w.SplitResize.NodeID == "__sidebar__" {
			w.SplitResize = WorkspaceResizeState{}
		}
		kit.ClearWorkspaceResizePhase(c)
		w.host.PreferencesChanged()
	}
	grip.Left(safeLeft + column + sideW - gripW/2)
	resize := func(delta float32) {
		w.host.SetSidebarWidth(min(float32(380), max(float32(220), w.EffectiveSidebarWidth(contentW)+delta)))
		w.host.PreferencesChanged()
	}
	grip.OnShortcut(0, ui.KeyLeft, func() { resize(-8) })
	grip.OnShortcut(0, ui.KeyRight, func() { resize(8) })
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

// group is a flat tonal card inside pane content. Theme surfaces step toward
// the text color like the settings cards; glass panes follow the same light
// ladder, where a card sits a quiet step below the pane in both schemes. Over
// the material the card is a translucent wash, so the pane keeps its
// transmission under it.
func (w *Controller) Group(c *ui.Context, t *ui.Theme, p kit.Palette, children func()) {
	var card ui.Color
	if w.host.Material() == 0 {
		if t.Dark {
			card = ui.RGBA(255, 255, 255, .05)
		} else {
			card = ui.RGBA(0, 0, 0, .022)
		}
	} else {
		_, _, card, _, _, _, _, _ = kit.AppSettingsSurfaces(t.Dark, p)
	}
	ui.Column(c).Radius(12).Background(card).Clip().Children(children)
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
		Title: w.host.Msg().AppName(), Width: 1360, Height: 840, MinWidth: MainWindowMinWidth, MinHeight: 556,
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
		win.Invalidate()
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
		win.Invalidate()
	})
	win.OnMinimize(func() {
		w.host.SetWindowMinimized(true)
		win.Invalidate()
	})
	win.OnRestore(func() {
		w.host.SetWindowMinimized(false)
		w.host.MarkVisibleActiveSessionRead()
		win.Invalidate()
	})
	win.OnEnterFullScreen(func() {
		w.host.SetFullScreen(w.IsDesktopPlatform())
		if w.IsDesktopPlatform() {
			w.host.OnSettingsLeftFullScreen(true)
		}
		win.Invalidate()
	})
	win.OnLeaveFullScreen(func() {
		w.host.SetFullScreen(false)
		w.host.OnSettingsLeftFullScreen(false)
		win.Invalidate()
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

// TrackpadSwipeDX maps horizontal trackpad InputScroll travel into Kong's
// physical-gesture convention (negative = fingers moved right, positive =
// fingers moved left), regardless of whether macOS Natural Scrolling is on or off.
func TrackpadSwipeDX(ev ui.InputEvent) float32 {
	if ev.ScrollDirection == ui.ScrollDirectionTraditional {
		return -ev.DX
	}
	return ev.DX
}

func (w *Controller) ToggleSidebar() {
	if w.UsesPhoneSessionRoot() {
		w.NavA.PhoneOnSessionList = !w.NavA.PhoneOnSessionList
		w.NavB.PhoneRootPopOffset = ui.Point{}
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
