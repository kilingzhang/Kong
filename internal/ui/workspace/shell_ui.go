package workspace

import (
	"log"
	"math"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func (w *Controller) RenderDesktopWorkspace(c *ui.Context, bar ui.TitleBar, shell ui.Element, args DesktopWorkspaceArgs) {
	t, p, m, windowW, h := args.Theme, args.Pal, args.Met, args.WindowW, args.H
	f := w.host.InterfacePrefs()
	tx := w.host.Tx(c)
	kit.BeginWorkspaceResizeFrame(c)
	shown := !w.host.Collapsed()
	if f.ToolbarBehavior == "Hidden" {
		shown = false
	}
	if f.ToolbarBehavior == "Show on hover" && !kit.EffectiveNoHover(c) && !shell.Hovered() {
		shown = false
	}
	progress := kit.SidebarProgress(shell, kit.BoolToFloat(shown), kit.MotionMode(w.host.Motion()), c.Preferences().ReduceMotion)
	if f.Layout != 0 && !w.host.Collapsed() && progress >= .999 {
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
	sidebarW := w.EffectiveSidebarWidth(contentW)
	width := max(float32(0), sidebarW*progress)
	shell.Children(func() {
		if f.Layout == 0 {
			sidebarSurface, _, _, _ := w.host.MainSurfaces(t, p)
			topBar := ui.Column(c.Key("top-chrome")).Shrink(0)
			if sidebarSurface.A > 0 {
				topBar.Background(sidebarSurface)
			}
			topBar.Children(func() {
				ui.Box(c).Height(h).Shrink(0).DragWindow()
				ui.Row(c.Key("top-toolbar")).Height(44*progress).Shrink(0).Padding(4, 12).Gap(8).Clip().Children(func() {
					wl := w.EnsureLayout()
					for _, win := range wl.Windows {
						title, icon := w.WindowTabMeta(tx, win)
						w.windowTabRow(c, t, p, m, win, title, icon)
					}
					toolbarBtn := func(key, label string, onClick func()) {
						btn := ui.ButtonBase(c.Key(key)).Height(m.ControlHeight).Padding(0, 10).Radius(6).Center().Shrink(0).
							Background(p.SurfaceSubtle).Border(0.5, p.Border).Label(label)
						if btn.Pressed() {
							btn.Background(p.Pressed)
						} else if btn.Hovered() {
							btn.Background(p.Hover)
						}
						btn.Children(func() {
							ui.Text(c, label).FontSize(m.SmallFont).FontWeight(500).TextColor(p.Text).SingleLine()
						})
						btn.OnClick(onClick)
					}
					toolbarBtn("top-add-tab", tx.LayoutNewTab(), func() {
						w.EnsureLayout().AddWindow(kit.BlockKindAgentChat)
					})
					toolbarBtn("top-add-terminal-tab", tx.LayoutNewTerminalTab(), func() {
						w.host.OpenTerminalTab()
					})
					ui.Box(c).Grow(1)
					toolbarBtn("top-settings-btn", tx.SettingsEllipsis(), w.host.OpenSettings)
				})
			})
			w.RenderContentSlot(c, t, p, m, 40, 1)
		} else {
			ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
				side := func() {
					ui.Box(c.Key("sidebar-slot")).Bind(w.host.SidebarGuideHandle()).Width(width).Shrink(0).Clip().Children(func() {
						ui.Column(c).Width(sidebarW).FillHeight().Margin(0, 0, 0, width-sidebarW).Children(func() { w.Sidebar(c, t, p, m, h) })
					})
					w.host.TrackLayoutGuide(tx.LayoutGuidesSidebar(), w.host.SidebarGuideHandle())
				}
				if f.Layout == 1 {
					side()
				}
				leftShown := progress
				if f.Layout == 2 {
					leftShown = 0
				}
				w.RenderContentSlot(c, t, p, m, h, leftShown)
				if f.Layout == 2 {
					side()
				}
			})
		}
	})
	w.toggle(c, t, p, m, h, width, bar)
	phase := kit.FinishWorkspaceResizeFrame(c)
	if !phase.Active && w.SplitResize.Active {
		w.SplitResize = WorkspaceResizeState{}
	}
	if phase.Active {
		shield := ui.Box(c.Key("workspace-resize-shield")).Absolute().Fill().ZIndex(9999).Cursor(phase.Axis.Cursor())
		shield.ObserveInput(func(ev ui.InputEvent) {
			if ev.Kind == ui.InputPointerUp {
				kit.ClearWorkspaceResizePhase(c)
			}
		})
		if phase.Moving {
			rem := kit.ResizePauseSettleDelay - c.Now().Sub(phase.LastMoveAt)
			if rem > 0 {
				c.After(rem)
			} else {
				c.Invalidate()
			}
		}
	}
}

func (w *Controller) RenderContentSlot(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, topH, leftShown float32) {
	slot := ui.Box(c.Key("content-slot")).Grow(1).MinHeight(0).MinWidth(0)
	slot.HandleInput(func(ev ui.InputEvent) bool {
		return w.host.HandleContentHistoryGesture(c, ev)
	})
	slot.Children(func() {
		w.WorkspaceLayoutView(c, t, p, m, topH, leftShown)
		w.host.HistorySwipeOverlay(c, p)
	})
}

func (w *Controller) Sidebar(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barHeight float32) {
	m.FontSize = float32(w.host.InterfacePrefs().SidebarText)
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
			// The brand lives in the title bar beside the native traffic
			// lights, so the sidebar header starts with search.
			bar := c.TitleBar()
			brandLeft := float32(16)
			brandTop := max(0, (barHeight-w.TouchControlSize(c, 28))/2)
			if phoneRoot {
				brandLeft = 14 + vp.SafeLeft
				brandTop = topInset + max(0, (rowH-w.TouchControlSize(c, 28))/2)
			}
			if w.IsDesktopPlatform() && (w.NavA.CompactWorkspace || w.host.InterfacePrefs().Layout == 1) && bar.Left > 0 {
				brandLeft = bar.Left + 8
			}
			brandH := w.TouchControlSize(c, 28)
			brand := ui.ButtonBase(c.Key("sidebar-brand-row")).Absolute().Left(brandLeft).Top(brandTop).
				Height(brandH).Padding(0, 6, 0, 0).Radius(8).Gap(func() float32 {
				if phoneRoot {
					return 8
				}
				return 6
			}()).AlignItems(ui.Center).TabStop(false).FocusRing(false).Label("Kong")
			kit.ApplyTouchPressScale(c, brand, 0.96, kit.MotionDisabled(w.host.Motion(), c))
			brand.Children(func() {
				if phoneRoot {
					kit.RenderPixelKongMark(c, 18, t.Dark, p, w.host.AnySessionRunning(), kit.MotionDisabled(w.host.Motion(), c))
					ui.Text(c, "Kong").FontSize(20).FontWeight(700).TextColor(p.Text).SingleLine()
				} else {
					kit.RenderPixelKongMark(c, 14, t.Dark, p, w.host.AnySessionRunning(), kit.MotionDisabled(w.host.Motion(), c))
					ui.Text(c, "Kong").FontSize(14).FontWeight(500).TextColor(p.Text).SingleLine()
				}
			})
			brand.OnClick(func() {
				if w.host.SidebarListScrollY() > 1 {
					w.TouchHapticLight(c)
					w.host.ScrollSidebarListToTop(kit.MotionDisabled(w.host.Motion(), c))
					c.Invalidate()
				}
			})
			if phoneRoot {
				size := w.TouchControlSize(c, 44)
				tx := w.host.Tx(c)
				ui.Row(c.Key("phone-sessions-top-actions")).Absolute().
					Top(topInset+(rowH-size)/2).Right(max(10, vp.SafeRight+float32(bar.Right)+4)).
					Gap(4).AlignItems(ui.Center).Children(func() {
					w.renderPhoneHomeTopBarUtilities(c, t, p, tx, "phone-sessions", kit.MotionDisabled(w.host.Motion(), c))
				})
				if w.host.SidebarListScrollY() > 4 {
					ui.Box(c.Key("phone-root-nav-hairline")).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).
						Background(p.Border.Alpha(0.65)).IgnoreInput(true)
				}
			} else if w.NavA.CompactWorkspace {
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
		topPadding := float32(2)
		if phoneRoot {
			topPadding = 0
		} else if w.IsDesktopPlatform() && w.host.FullScreen() {
			// Keep the search header below the revealed native traffic-light capsule in macOS full screen.
			topPadding = 30
		}
		w.host.RenderSidebarBody(c, t, p, m, topPadding)
		// The reference app separates the glass sidebar from the pane with a one point line
		// in both schemes: a lit line in dark mode and a subtle dark hairline
		// in light mode reinforcing the sidebar's tonal step.
		edge, edgeWidth := w.host.SidebarEdgeColor(t.Dark, p)
		if edge.A > 0 && !w.NavA.CompactWorkspace {
			Divider := ui.Box(c.Key("sidebar-edge")).Absolute().Top(0).Bottom(0).Width(edgeWidth).Background(edge)
			if w.host.InterfacePrefs().Layout == 2 && !w.NavA.CompactWorkspace {
				Divider.Left(0)
			} else {
				Divider.Right(0)
			}
		}
	})
}

func (w *Controller) windowTabRow(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, win *kit.WorkspaceWindow, label string, icon kit.IconRef) {
	tx := w.host.Tx(c)
	wl := w.EnsureLayout()
	active := wl.ActiveWindowID == win.ID
	glass := w.host.Material() == 0
	inSidebar := w.host.InterfacePrefs().Layout != 0
	canClose := len(wl.Windows) > 1

	closeSize := float32(22)
	if w.UseTouchUI(c) {
		closeSize = max(float32(22), min(m.RowHeight-4, 30))
	}
	closeInset := (m.RowHeight - closeSize) / 2

	row := ui.Row(c.Key("nav-row-" + win.ID)).Height(m.RowHeight).Radius(m.RowRadius).AlignItems(ui.Center).Shrink(0)
	rowHovered := row.Hovered()
	showClose := canClose && (rowHovered || w.UseTouchUI(c))

	rightPad := float32(10)
	if showClose || (!inSidebar && canClose) {
		rightPad = closeInset + closeSize + 4
	}

	row.Children(func() {
		b := ui.ButtonBase(c.Key("nav-"+win.ID)).FillHeight().Padding(0, rightPad, 0, 10).Radius(m.RowRadius).
			Label(label).Role(ui.RoleTab).AccessSelected(active).Gap(5).AlignItems(ui.Center).Justify(ui.Start).
			// Every row reserves the same hairline, so the label does not shift
			// when the active row gains its rim.
			Border(kit.SelectionRimWidth(t.Dark), ui.Color{})
		if inSidebar {
			b.Grow(1).MinWidth(0)
		}
		if active {
			// The reference app draws the active row as a lit capsule: a faint fill that glows
			// toward the top and bottom edges, a rim that is bright at those
			// edges and dark along the sides, and semibold text.
			if glass {
				b.LinearGradient(kit.SelectionCapsule(t.Dark)).BorderLinearGradient(kit.SelectionRim(t.Dark))
			} else {
				_, _, _, selectedSurface := w.host.MainSurfaces(t, p)
				b.Background(selectedSurface)
			}
		} else if b.Pressed() {
			b.Background(p.Pressed)
		} else if rowHovered {
			b.Background(p.Hover)
		}
		b.Children(func() {
			// Over the glass material the reference app quiets an unselected label to a share
			// of the theme's content color and keeps the selected one whole.
			chrome := w.host.Material() == 0
			if w.host.InterfacePrefs().TabIcons > 0 {
				// The reference app draws each session icon as a small terminal badge: a face
				// that contrasts with the row and a shell glyph inside. The glyph
				// keeps the theme's own text color even over the glass material,
				// where the label beside it is quieted.
				color := p.Text
				if w.host.InterfacePrefs().TabColor != "Never" && (w.host.InterfacePrefs().TabColor == "Always" || active && c.WindowActive()) {
					color = p.Accent
				}
				kit.TabBadge(c, w.host.TerminalResolvedShellDark(t.Dark), icon, color)
			}
			textColor := kit.TabLabelColor(t.Dark, p)
			if active {
				textColor = p.Text
			}
			if chrome {
				// The reference app keeps the badge glyph at full strength and quiets the label
				// of an unselected row.
				textColor = p.Text
				if !active {
					textColor = textColor.Alpha(kit.ChromeMuted(t.Dark))
				}
			}
			text := ui.Text(c, label).FontSize(m.FontSize).SingleLine().Ellipsis("…").TextColor(textColor)
			if inSidebar {
				text.MinWidth(0)
			}
			if active {
				text.FontWeight(600)
			}
		})
		b.OnClick(func() {
			wl.ActiveWindowID = win.ID
			w.host.RecordWorkspaceNav()
		})

		if showClose {
			closeLabel := tx.LayoutCloseTab()
			cb := ui.ButtonBase(c.Key("nav-close-"+win.ID)).
				Absolute().Right(closeInset).Top(closeInset).
				Size(closeSize, closeSize).Radius(closeSize / 2).Center().
				Label(closeLabel).Tooltip(closeLabel)
			if cb.Pressed() {
				cb.Background(p.Pressed)
			} else if cb.Hovered() {
				cb.Background(p.Hover)
			}
			closeTone := p.Muted
			if glass {
				closeTone = p.Text.Alpha(kit.ChromeMuted(t.Dark))
			}
			if cb.Hovered() || cb.Pressed() {
				closeTone = p.Text
			}
			cb.Children(func() { kit.TabCloseIcon.StandardView(c, closeTone) })
			cb.OnClick(func() {
				wl.CloseWindow(win.ID)
				w.host.SyncAgentAttachments()
			})
		}
	})
}

func (w *Controller) toggle(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, h, sidebarWidth float32, bar ui.TitleBar) {
	tx := w.host.Tx(c)
	safeTop, _, _, safeLeft := c.SafeArea()
	label := tx.HideSidebar()
	if w.host.Collapsed() {
		label = tx.ShowSidebar()
	}
	collapsedLeft := float32(8)
	if bar.Left > 0 {
		collapsedLeft = max(float32(bar.Left)+8, 84)
	}
	if !w.IsDesktopPlatform() {
		collapsedLeft = 8
	} else if w.host.FullScreen() {
		collapsedLeft = 4
	}
	toggleWidth := w.TouchControlSize(c, 28)
	left := collapsedLeft
	if w.host.InterfacePrefs().Layout == 1 {
		left = max(collapsedLeft, sidebarWidth-toggleWidth-8)
	}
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
	gripW := float32(8)
	if w.UseTouchUI(c) {
		gripW = 28
	}
	direction := float32(1)
	if w.host.InterfacePrefs().Layout == 2 {
		direction = -1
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
			delta := (ptrX - w.SidebarDrag.SidebarStartX) * direction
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
	x := safeLeft + sideW - gripW/2
	if w.host.InterfacePrefs().Layout == 2 {
		x = vp.WindowW - safeRight - sideW - gripW/2
	}
	grip.Left(x)
	resize := func(delta float32) {
		w.host.SetSidebarWidth(min(float32(380), max(float32(220), w.EffectiveSidebarWidth(contentW)+delta*direction)))
		w.host.PreferencesChanged()
	}
	grip.OnShortcut(0, ui.KeyLeft, func() { resize(-8) })
	grip.OnShortcut(0, ui.KeyRight, func() { resize(8) })
}

// effectiveSidebarWidth is the width the sidebar is laid out at. The stored
// preference survives so widening the window restores the user's choice, while
// narrow windows cap the sidebar at SidebarWidthRatioMax of the window so the
// main area keeps usable room. SidebarWidthFloor keeps the sidebar readable
// when the window is extremely narrow.
func (w *Controller) EffectiveSidebarWidth(winW float32) float32 {
	pref := w.host.SidebarWidth()
	if pref <= 0 {
		pref = kit.Metrics(w.host.Density() == 1).SidebarWidth
	}
	if winW <= 0 {
		return pref
	}
	return min(pref, max(SidebarWidthFloor, winW*SidebarWidthRatioMax))
}

// group is a flat tonal card inside pane content. Theme surfaces step toward
// the text color like the settings cards; glass panes follow the same light
// ladder, where a card sits a quiet step below the pane in both schemes. Over
// the material the card is a translucent wash, so the pane keeps its
// transmission under it.
func (w *Controller) Group(c *ui.Context, t *ui.Theme, p kit.Palette, children func()) {
	var card ui.Color
	if w.host.Material() == 0 && w.host.InterfacePrefs().GlassPanes {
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

func Divider(c *ui.Context, p kit.Palette) { ui.Box(c).Height(1).Margin(0, 10).Background(p.Border) }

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
		w.host.SyncActionFullScreenSpaces()
		w.host.OnSettingsLeftFullScreen(false)
		win.Invalidate()
	})
	win.OnClosed(func() {
		w.host.StopAllAudioAndRecording()
		if w.host.Window() == win {
			w.host.SetWindow(nil)
			w.host.CloseMobileAndInlinePreviews()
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
		if !w.NavA.PhoneOnSessionList {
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
	if win := w.host.Window(); win != nil && !w.host.InterfacePrefs().PreserveWidth && w.host.InterfacePrefs().Layout != 0 && !win.IsFullScreen() {
		width, height := win.Size()
		next := w.SidebarWindowWidth(width)
		if next != width {
			win.SetSize(next, height)
		}
	} else {
		w.SidebarDrag.SidebarWindowResize = 0
	}
	w.host.SetCollapsed(!w.host.Collapsed())
	w.host.RefreshMain()
}

// SidebarWindowWidth preserves the actual size change across a collapse/expand
// pair, keeping automatic resizing in the docked layout.
func (w *Controller) SidebarWindowWidth(width int) int {
	if w.host.Collapsed() {
		width += w.SidebarDrag.SidebarWindowResize
		w.SidebarDrag.SidebarWindowResize = 0
		return width
	}
	zoom := w.host.ResolvedUIZoom()
	scaledSidebar := int(math.Round(float64(w.EffectiveSidebarWidth(float32(width)) * zoom)))
	dockedFloor := max(MainWindowAutoResizeFloor, int(math.Ceil(float64(kit.CompactWorkspaceWidth*zoom))))
	w.SidebarDrag.SidebarWindowResize = min(scaledSidebar, max(0, width-dockedFloor))
	return width - w.SidebarDrag.SidebarWindowResize
}
