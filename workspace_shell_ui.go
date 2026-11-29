package main

import (
	"log"
	"math"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func (a *app) renderDesktopWorkspace(c *ui.Context, bar ui.TitleBar, shell ui.Element, args desktopWorkspaceArgs) {
	t, p, m, windowW, h := args.t, args.p, args.m, args.windowW, args.h
	f := &a.prefs.Interface
	tx := a.tx(c)
	shown := !a.collapsed
	if f.ToolbarBehavior == "Hidden" {
		shown = false
	}
	if f.ToolbarBehavior == "Show on hover" && !kit.EffectiveNoHover(c) && !shell.Hovered() {
		shown = false
	}
	progress := kit.SidebarProgress(shell, kit.BoolToFloat(shown), kit.MotionMode(a.motion), c.Preferences().ReduceMotion)
	_, safeRight, _, safeLeft := c.SafeArea()
	contentW := max(float32(0), windowW-safeLeft-safeRight)
	sidebarW := a.effectiveSidebarWidth(contentW)
	width := max(float32(0), sidebarW*progress)
	shell.Children(func() {
		if f.Layout == 0 {
			sidebarSurface, _, _, _ := a.mainSurfaces(t, p)
			topBar := ui.Column(c.Key("top-chrome")).Shrink(0)
			if sidebarSurface.A > 0 {
				topBar.Background(sidebarSurface)
			}
			topBar.Children(func() {
				ui.Box(c).Height(h).Shrink(0).DragWindow()
				ui.Row(c.Key("top-toolbar")).Height(44*progress).Shrink(0).Padding(4, 12).Gap(8).Clip().Children(func() {
					wl := a.ensureLayout()
					for _, w := range wl.Windows {
						title, icon := a.windowTabMeta(tx, w)
						a.windowTabRow(c, t, p, m, w, title, icon)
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
						a.ensureLayout().addWindow(blockKindAgentChat)
					})
					toolbarBtn("top-add-terminal-tab", tx.LayoutNewTerminalTab(), func() {
						a.openNewTerminalInWorkspace("tab", "")
					})
					ui.Box(c).Grow(1)
					toolbarBtn("top-settings-btn", tx.SettingsEllipsis(), a.openSettings)
				})
			})
			a.renderContentSlot(c, t, p, m, 40, 1)
		} else {
			ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
				side := func() {
					ui.Box(c.Key("sidebar-slot")).Bind(&a.shell().LayoutGuides.Sidebar).Width(width).Shrink(0).Clip().Children(func() {
						ui.Column(c).Width(sidebarW).FillHeight().Margin(0, 0, 0, width-sidebarW).Children(func() { a.sidebar(c, t, p, m, h) })
					})
					a.shell().TrackLayoutGuide(tx.LayoutGuidesSidebar(), &a.shell().LayoutGuides.Sidebar)
				}
				if f.Layout == 1 {
					side()
				}
				leftShown := progress
				if f.Layout == 2 {
					leftShown = 0
				}
				a.renderContentSlot(c, t, p, m, h, leftShown)
				if f.Layout == 2 {
					side()
				}
			})
		}
	})
	a.toggle(c, t, p, m, h, width, bar)
	if f.Layout != 0 && !a.collapsed && progress >= .999 {
		a.resizeSidebar(c, h)
	}
}

func (a *app) renderContentSlot(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, topH, leftShown float32) {
	slot := ui.Box(c.Key("content-slot")).Grow(1).MinHeight(0).MinWidth(0)
	slot.HandleInput(func(ev ui.InputEvent) bool {
		return a.handleContentHistoryGestureWithContext(c, ev)
	})
	slot.Children(func() {
		a.workspaceLayoutView(c, t, p, m, topH, leftShown)
		a.historySwipeOverlay(c, p)
	})
}

func (a *app) sidebar(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barHeight float32) {
	m.FontSize = float32(a.prefs.Interface.SidebarText)
	wl := a.ensureLayout()
	phoneRoot := a.usesPhoneSessionRoot()
	sidebarSurface, activeSurface, _, _ := a.mainSurfaces(t, p)
	side := ui.Column(c).FillWidth().FillHeight().MinHeight(0)
	if phoneRoot {
		// On phones the session list is the full-screen root page rather than an
		// adjacent sidebar pane, so match the active canvas seamlessly edge-to-edge.
		bg := activeSurface
		if bg.A < 255 {
			bg = p.Canvas
		}
		bg.A = 255
		side.Background(bg)
		barHeight = max(barHeight, 54)
	} else if sidebarSurface.A > 0 {
		// Over the native material the sidebar is a translucent step, not a
		// fill, so the desktop keeps showing through it.
		side.Background(sidebarSurface)
	}
	side.Children(func() {
		titleBarBox := ui.Box(c.Key("sidebar-titlebar")).FillWidth().Height(barHeight).Shrink(0)
		if a.isDesktopPlatform() {
			titleBarBox.DragWindow()
		}
		titleBarBox.Children(func() {
			// The brand lives in the title bar beside the native traffic
			// lights, so the sidebar header starts with search.
			bar := c.TitleBar()
			brandLeft := float32(16)
			if phoneRoot {
				brandLeft = 14
			} else if a.isDesktopPlatform() && (a.compactNavA.compactWorkspace || a.prefs.Interface.Layout == 1) && bar.Left > 0 {
				brandLeft = bar.Left + 8
			}
			brandH := a.touchControlSize(c, 28)
			brand := ui.ButtonBase(c.Key("sidebar-brand-row")).Absolute().Left(brandLeft).Top(max(0, (barHeight-brandH)/2)).
				Height(brandH).Padding(0, 6, 0, 0).Radius(8).Gap(func() float32 {
				if phoneRoot {
					return 8
				}
				return 6
			}()).AlignItems(ui.Center).TabStop(false).FocusRing(false).Label("Kong")
			kit.ApplyTouchPressScale(c, brand, 0.96, a.agentMotionDisabled(c))
			brand.Children(func() {
				if phoneRoot {
					kit.RenderPixelKongMark(c, 18, t.Dark, p, a.agentAnySessionRunning(), a.agentMotionDisabled(c))
					ui.Text(c, "Kong").FontSize(20).FontWeight(700).TextColor(p.Text).SingleLine()
				} else {
					kit.RenderPixelKongMark(c, 14, t.Dark, p, a.agentAnySessionRunning(), a.agentMotionDisabled(c))
					ui.Text(c, "Kong").FontSize(14).FontWeight(500).TextColor(p.Text).SingleLine()
				}
			})
			brand.OnClick(func() {
				if a.agent.sidebarShelves.sidebarListScroll.Y > 1 {
					a.touchHapticLight(c)
					if a.agentMotionDisabled(c) {
						a.agent.sidebarShelves.sidebarListScroll.Y = 0
					} else {
						a.agent.sidebarShelves.sidebarListScroll.ScrollTo(0, 0, a.agentScrollGlideAnim())
					}
					c.Invalidate()
				}
			})
			if phoneRoot {
				size := a.touchControlSize(c, 44)
				tx := a.tx(c)
				newBtn := ui.ButtonBase(c.Key("sidebar-top-new-chat")).Absolute().Top((barHeight-size)/2).Right(10).
					Size(size, size).Radius(12).Center().Shrink(0).
					Label(tx.SidebarNewChat()).Tooltip(tx.SidebarNewChat())
				kit.ApplyTouchPressScale(c, newBtn, 0.92, a.agentMotionDisabled(c))
				pillBg := p.Accent.Alpha(0.14)
				iconCol := p.Accent
				if newBtn.Pressed() {
					pillBg = p.Accent.Alpha(0.24)
				}
				newBtn.Children(func() {
					ui.Box(c).Size(36, 36).Radius(11).Center().Background(pillBg).Children(func() {
						agentSquarePenIcon.StandardView(c, iconCol)
					})
				})
				newBtn.OnClick(func() {
					a.touchHapticSelection(c)
					a.agent.sidebarSearch.projectFilterOpen = false
					a.triggerShortcutNewSession()
				})
				if a.agent.sidebarShelves.sidebarListScroll.Y > 4 {
					ui.Box(c.Key("phone-root-nav-hairline")).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).
						Background(p.Border.Alpha(0.65)).IgnoreInput(true)
				}
			} else if a.compactNavA.compactWorkspace {
				size := a.touchControlSize(c, 28)
				if a.useTouchUI(c) {
					tx := a.tx(c)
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
						kit.ApplyTouchPressScale(c, newBtn, 0.92, a.agentMotionDisabled(c))
						newBtn.Children(func() { agentSquarePenIcon.StandardView(c, col) })
						newBtn.OnClick(func() {
							a.touchHapticSelection(c)
							a.compactNavA.compactSidebarOpen = false
							a.triggerShortcutNewSession()
						})
						a.compactSidebarToggle(c, p, true)
					})
				} else {
					a.compactSidebarToggle(c, p, true).Absolute().Top((barHeight - size) / 2).Right(8)
				}
			} else if a.useTouchUI(c) {
				size := a.touchControlSize(c, 28)
				tx := a.tx(c)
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
				kit.ApplyTouchPressScale(c, newBtn, 0.92, a.agentMotionDisabled(c))
				newBtn.Children(func() { agentSquarePenIcon.StandardView(c, col) })
				newBtn.OnClick(func() {
					a.touchHapticSelection(c)
					a.triggerShortcutNewSession()
				})
			}
		})
		topPadding := float32(2)
		if a.winLifecycle.fullScreen {
			// Keep the search header below the revealed native traffic-light capsule in macOS full screen.
			topPadding = 30
		}
		a.renderAgentSidebarBody(c, t, p, m, wl, topPadding)
		// The reference app separates the glass sidebar from the pane with a one point line
		// in both schemes: a lit line in dark mode and a subtle dark hairline
		// in light mode reinforcing the sidebar's tonal step.
		edge, edgeWidth := a.sidebarEdgeColor(t.Dark, p)
		if edge.A > 0 && !a.compactNavA.compactWorkspace {
			divider := ui.Box(c.Key("sidebar-edge")).Absolute().Top(0).Bottom(0).Width(edgeWidth).Background(edge)
			if a.prefs.Interface.Layout == 2 && !a.compactNavA.compactWorkspace {
				divider.Left(0)
			} else {
				divider.Right(0)
			}
		}
	})
}

func (a *app) windowTabRow(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, w *WorkspaceWindow, label string, icon kit.IconRef) {
	tx := a.tx(c)
	wl := a.ensureLayout()
	active := wl.ActiveWindowID == w.ID
	glass := a.material == 0
	inSidebar := a.prefs.Interface.Layout != 0
	canClose := len(wl.Windows) > 1

	closeSize := float32(22)
	if a.useTouchUI(c) {
		closeSize = max(float32(22), min(m.RowHeight-4, 30))
	}
	closeInset := (m.RowHeight - closeSize) / 2

	row := ui.Row(c.Key("nav-row-" + w.ID)).Height(m.RowHeight).Radius(m.RowRadius).AlignItems(ui.Center).Shrink(0)
	rowHovered := row.Hovered()
	showClose := canClose && (rowHovered || a.useTouchUI(c))

	rightPad := float32(10)
	if showClose || (!inSidebar && canClose) {
		rightPad = closeInset + closeSize + 4
	}

	row.Children(func() {
		b := ui.ButtonBase(c.Key("nav-"+w.ID)).FillHeight().Padding(0, rightPad, 0, 10).Radius(m.RowRadius).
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
				_, _, _, selectedSurface := a.mainSurfaces(t, p)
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
			chrome := a.material == 0
			if a.prefs.Interface.TabIcons > 0 {
				// The reference app draws each session icon as a small terminal badge: a face
				// that contrasts with the row and a shell glyph inside. The glyph
				// keeps the theme's own text color even over the glass material,
				// where the label beside it is quieted.
				color := p.Text
				if a.prefs.Interface.TabColor != "Never" && (a.prefs.Interface.TabColor == "Always" || active && c.WindowActive()) {
					color = p.Accent
				}
				kit.TabBadge(c, a.term.ResolvedShellDark(t.Dark), icon, color)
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
			wl.ActiveWindowID = w.ID
			a.recordWorkspaceNav()
		})

		if showClose {
			closeLabel := tx.LayoutCloseTab()
			cb := ui.ButtonBase(c.Key("nav-close-"+w.ID)).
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
				wl.closeWindow(w.ID)
				a.syncAgentAttachments()
			})
		}
	})
}

func (a *app) toggle(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, h, sidebarWidth float32, bar ui.TitleBar) {
	tx := a.tx(c)
	safeTop, _, _, safeLeft := c.SafeArea()
	label := tx.HideSidebar()
	if a.collapsed {
		label = tx.ShowSidebar()
	}
	collapsedLeft := float32(8)
	if bar.Left > 0 {
		collapsedLeft = max(float32(bar.Left)+8, 84)
	}
	if !a.isDesktopPlatform() {
		collapsedLeft = 8
	} else if a.winLifecycle.fullScreen {
		collapsedLeft = 4
	}
	toggleWidth := a.touchControlSize(c, 28)
	left := collapsedLeft
	if a.prefs.Interface.Layout == 1 {
		left = max(collapsedLeft, sidebarWidth-toggleWidth-8)
	}
	th := a.touchControlSize(c, max(float32(26), m.ControlHeight))
	top := (h - th) / 2
	tip := label
	if sc := a.shortcutDisplayFor("client.sidebar.toggle"); sc != "" {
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
	if a.material == 0 {
		iconColor = p.Text.Alpha(kit.ChromeMuted(t.Dark))
	}
	if b.Hovered() || b.Pressed() {
		iconColor = p.Text
	}
	b.Children(func() { kit.SidebarIcon.StandardView(c, iconColor) })
	b.OnClick(func() { a.toggleSidebar() })
}

func (a *app) resizeSidebar(c *ui.Context, h float32) {
	tx := a.tx(c)
	vp := a.viewport
	safeTop, safeRight, hwBottom, safeLeft := vp.SafeTop, vp.SafeRight, vp.HWBottom, vp.SafeLeft
	contentW := max(float32(0), vp.WindowW-safeLeft-safeRight)
	sideW := a.effectiveSidebarWidth(contentW)
	gripW := float32(8)
	if a.useTouchUI(c) {
		gripW = 28
	}
	x := safeLeft + sideW - gripW/2
	if a.prefs.Interface.Layout == 2 {
		x = vp.WindowW - safeRight - sideW - gripW/2
	}
	grip := ui.Box(c.Key("sidebar-divider")).Bind(&a.sidebarDrag.sidebarHandle).Absolute().Left(x).
		Top(safeTop + h).Bottom(hwBottom + 8).Width(gripW).Cursor(ui.CursorResizeEW).Label(tx.ResizeSidebar()).Focusable()
	direction := float32(1)
	if a.prefs.Interface.Layout == 2 {
		direction = -1
	}
	if dx, _, held := grip.Dragged(); held {
		if !a.sidebarDrag.sidebarDragging {
			a.sidebarDrag.sidebarDragging = true
			a.sidebarDrag.sidebarDragBase = sideW
			a.sidebarDrag.sidebarDragTotal = 0
		}
		a.sidebarDrag.sidebarDragTotal += dx
		a.sidebarWidth = min(float32(380), max(float32(220), a.sidebarDrag.sidebarDragBase+a.sidebarDrag.sidebarDragTotal*direction))
	}
	if _, _, ended := grip.DragEnded(); ended {
		a.sidebarDrag.sidebarDragging = false
		a.sidebarDrag.sidebarDragTotal = 0
		a.preferencesChanged()
	}
	resize := func(delta float32) {
		a.sidebarWidth = min(float32(380), max(float32(220), a.effectiveSidebarWidth(contentW)+delta*direction))
		a.preferencesChanged()
	}
	grip.OnShortcut(0, ui.KeyLeft, func() { resize(-8) })
	grip.OnShortcut(0, ui.KeyRight, func() { resize(8) })
}

// effectiveSidebarWidth is the width the sidebar is laid out at. The stored
// preference survives so widening the window restores the user's choice, while
// narrow windows cap the sidebar at sidebarWidthRatioMax of the window so the
// main area keeps usable room. sidebarWidthFloor keeps the sidebar readable
// when the window is extremely narrow.
func (a *app) effectiveSidebarWidth(winW float32) float32 {
	pref := a.sidebarWidth
	if pref <= 0 {
		pref = kit.Metrics(a.density == 1).SidebarWidth
	}
	if winW <= 0 {
		return pref
	}
	return min(pref, max(sidebarWidthFloor, winW*sidebarWidthRatioMax))
}

// group is a flat tonal card inside pane content. Theme surfaces step toward
// the text color like the settings cards; glass panes follow the same light
// ladder, where a card sits a quiet step below the pane in both schemes. Over
// the material the card is a translucent wash, so the pane keeps its
// transmission under it.
func (a *app) group(c *ui.Context, t *ui.Theme, p kit.Palette, children func()) {
	var card ui.Color
	if a.material == 0 && a.prefs.Interface.GlassPanes {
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

func divider(c *ui.Context, p kit.Palette) { ui.Box(c).Height(1).Margin(0, 10).Background(p.Border) }

func (a *app) syncMainWindowMaterial() {
	if a.win == nil || a.win.IsDestroyed() {
		return
	}
	target := mygo.VibrancyNone
	if a.material == 0 {
		target = mygo.VibrancyHUD
	}
	if a.winLifecycle.appliedVibrancy != target {
		a.win.SetVibrancy(target)
		a.winLifecycle.appliedVibrancy = target
	}
}

// ensureMainWindow recreates a closed primary window while retaining the
// application model. Opening Settings alone does not create a primary window.
func (a *app) ensureMainWindow() *mygo.Window {
	if a.win != nil && !a.win.IsDestroyed() {
		return a.win
	}
	w := mygo.NewWindow(mygo.WindowOptions{
		Title: a.msg().AppName(), Width: 1360, Height: 840, MinWidth: mainWindowMinWidth, MinHeight: 556,
		TitleBarStyle: mygo.TitleBarHidden, TitleBarHeight: defaultTitleBarHeight,
		TrafficLightPosition: &mygo.Point{X: mainTrafficLightX, Y: mainTrafficLightY}, Transparent: true, StateKey: "main", Hidden: true, Content: ui.View(a.view),
		Page: mygo.PageOptions{DevTools: mygo.DevToolsEnabled},
	})
	// Keep native glass and UI materials stable without changing input focus.
	w.SetActiveAppearance(true)
	a.win = w
	a.winLifecycle.appliedVibrancy = ""
	a.syncMainWindowMaterial()
	if chrome := a.ensureWindowChrome(); chrome != nil {
		if err := chrome.Configure(w, func() {
			a.winLifecycle.fullScreen = false
			w.Invalidate()
		}); err != nil {
			log.Printf("Configure native window chrome: %v", err)
		}
	}
	if a.shell().MetalHUDWanted() {
		a.shell().SyncMetalHUDMainWindow(w)
	}
	a.winLifecycle.fullScreen = w.IsFullScreen()
	a.winLifecycle.windowMinimized = w.IsMinimized()
	a.winLifecycle.windowUnfocused = !w.IsFocused()
	w.OnBlur(func() {
		a.winLifecycle.windowUnfocused = true
	})
	w.OnFocus(func() {
		a.winLifecycle.windowUnfocused = false
		a.markVisibleActiveSessionRead()
		w.Invalidate()
	})
	w.OnMinimize(func() {
		a.winLifecycle.windowMinimized = true
		w.Invalidate()
	})
	w.OnRestore(func() {
		a.winLifecycle.windowMinimized = false
		a.markVisibleActiveSessionRead()
		w.Invalidate()
	})
	w.OnEnterFullScreen(func() {
		a.winLifecycle.fullScreen = true
		a.settings.Window.OnFullScreenSpace = false
		w.Invalidate()
	})
	w.OnLeaveFullScreen(func() {
		a.winLifecycle.fullScreen = false
		a.subsystems.extUI.SyncActionFullScreenSpaces()
		if a.settings.Window.OnFullScreenSpace {
			a.settings.Window.OnFullScreenSpace = false
			a.syncSettingsFullScreenSpace()
			if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() {
				a.winLifecycle.settingsWin.ShowInactive()
			}
		}
		w.Invalidate()
	})
	w.OnClosed(func() {
		a.voice().StopAllAudioAndRecording()
		if a.win == w {
			a.win = nil
			a.subsystems.extUI.CloseMobilePreview()
			a.subsystems.extUI.CloseAllInlineArtideck()
			a.winLifecycle.windowMinimized = false
			a.winLifecycle.windowUnfocused = false
			a.winLifecycle.appliedVibrancy = ""
		}
	})
	return w
}

func (a *app) openMainWindow() {
	a.backgrounded = false
	a.winLifecycle.windowMinimized = false
	a.winLifecycle.windowUnfocused = false
	a.shell().UpdateDockVisibility()
	w := a.ensureMainWindow()
	w.Show()
	w.Focus()
	a.markVisibleActiveSessionRead()
}

// trackpadSwipeDX maps horizontal trackpad InputScroll travel into Kong's
// physical-gesture convention (negative = fingers moved right, positive =
// fingers moved left), regardless of whether macOS Natural Scrolling is on or off.
func trackpadSwipeDX(ev ui.InputEvent) float32 {
	if ev.ScrollDirection == ui.ScrollDirectionTraditional {
		return -ev.DX
	}
	return ev.DX
}

func (a *app) toggleSidebar() {
	if a.usesPhoneSessionRoot() {
		a.compactNavA.phoneOnSessionList = !a.compactNavA.phoneOnSessionList
		a.compactNavB.phoneRootPopOffset = ui.Point{}
		if !a.compactNavA.phoneOnSessionList {
			a.markVisibleActiveSessionRead()
		}
		a.refreshMain()
		return
	}
	if a.compactNavA.compactWorkspace {
		a.compactNavA.compactSidebarOpen = !a.compactNavA.compactSidebarOpen
		if !a.compactNavA.compactSidebarOpen {
			a.markVisibleActiveSessionRead()
		}
		a.refreshMain()
		return
	}
	if a.win != nil && !a.prefs.Interface.PreserveWidth && a.prefs.Interface.Layout != 0 && !a.win.IsFullScreen() {
		w, h := a.win.Size()
		next := a.sidebarWindowWidth(w)
		if next != w {
			a.win.SetSize(next, h)
		}
	} else {
		a.sidebarDrag.sidebarWindowResize = 0
	}
	a.collapsed = !a.collapsed
	a.refreshMain()
}

// sidebarWindowWidth preserves the actual size change across a collapse/expand
// pair, keeping automatic resizing in the docked layout.
func (a *app) sidebarWindowWidth(width int) int {
	if a.collapsed {
		width += a.sidebarDrag.sidebarWindowResize
		a.sidebarDrag.sidebarWindowResize = 0
		return width
	}
	zoom := a.resolvedUIZoom()
	scaledSidebar := int(math.Round(float64(a.effectiveSidebarWidth(float32(width)) * zoom)))
	dockedFloor := max(mainWindowAutoResizeFloor, int(math.Ceil(float64(kit.CompactWorkspaceWidth*zoom))))
	a.sidebarDrag.sidebarWindowResize = min(scaledSidebar, max(0, width-dockedFloor))
	return width - a.sidebarDrag.sidebarWindowResize
}
