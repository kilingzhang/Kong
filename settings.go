package main

import (
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/locales"
)

const settingsSidebarWidth float32 = 212

type settingsCategory struct {
	id        string
	gapBefore bool
}

var settingsCategories = []settingsCategory{
	{"devices", false},
	{"general", true},
	{"appearance", false},
	{"workspace", false},
	{"integrations", true},
	{"terminal", false},
	{"shortcuts", false},
	{"notifications", false},
	{"archive", true},
	{"advanced", true},
}

func settingsCategoryIndex(id string) int {
	for i, category := range settingsCategories {
		if category.id == id {
			return i
		}
	}
	return 0
}

func settingsCategoryHasSliders(id string) bool {
	switch id {
	case "general", "appearance", "workspace", "advanced":
		return true
	default:
		return false
	}
}

func settingsCategoryTitle(tx locales.Messages, id string) string {
	switch id {
	case "devices":
		return tx.CatDevices()
	case "general":
		return tx.CatGeneral()
	case "appearance":
		return tx.CatAppearance()
	case "workspace":
		return tx.CatWorkspace()
	case "interface":
		return tx.CatInterface()
	case "themes":
		return tx.CatThemes()
	case "terminal":
		return tx.CatTerminal()
	case "shortcuts":
		return tx.CatShortcuts()
	case "integrations":
		return tx.CatIntegrations()
	case "notifications":
		return tx.CatNotifications()
	case "creation":
		return tx.CatCreation()
	case "labs":
		return tx.CatLabs()
	case "logs":
		return tx.CatLogs()
	case "advanced":
		return tx.CatAdvanced()
	case "archive":
		return tx.CatArchive()
	default:
		return id
	}
}

func settingsCategoryKeywords(tx locales.Messages, id string) string {
	switch id {
	case "devices":
		return tx.SearchKeywordsDevices()
	case "general":
		return tx.SearchKeywordsGeneral()
	case "appearance":
		return tx.SearchKeywordsAppearance()
	case "workspace":
		return tx.SearchKeywordsWorkspace()
	case "interface":
		return tx.SearchKeywordsInterface()
	case "themes":
		return tx.SearchKeywordsThemes()
	case "terminal":
		return tx.SearchKeywordsTerminal()
	case "shortcuts":
		return tx.SearchKeywordsShortcuts()
	case "integrations":
		return tx.SearchKeywordsIntegrations()
	case "notifications":
		return tx.SearchKeywordsNotifications()
	case "creation":
		return tx.SearchKeywordsCreation()
	case "labs":
		return tx.SearchKeywordsLabs()
	case "logs":
		return tx.SearchKeywordsLogs()
	case "advanced":
		return tx.SearchKeywordsAdvanced()
	case "archive":
		return tx.SearchKeywordsArchive()
	default:
		return ""
	}
}

type settingsState struct {
	subpage         string
	historySubpages []string
	selected        int
	query           string
	history         []int
	position        int
	searchHandle    ui.Handle
	detailScroll    ui.ScrollState
	unavailable     bool
	hostname        string
	// resetConfirmOpen asks before every setting returns to its default, and
	// resetDoneUntil keeps the "back to defaults" note up for a moment.
	resetConfirmOpen   bool
	resetConfirmCancel ui.Handle
	resetDoneUntil     time.Time
	// archiveQuery filters archived threads by title, project, or ID. The
	// selection only holds threads visible under that query, so batch actions
	// always match what the page shows.
	archiveQuery      string
	archiveSelected   map[string]bool
	archiveDeleteOpen bool
	archiveDeleteIDs  []string
	// onFullScreenSpace tells that the settings window was created on the
	// main window's full-screen Space.
	onFullScreenSpace bool
	inWindowOpen      bool
	showCategories    bool
	wasStacked        bool
	profiles          executionProfilesSettingsState
}

func newSettingsState() settingsState {
	return settingsState{
		selected:        0,
		history:         []int{0},
		historySubpages: []string{""},
		hostname:        "kong",
		archiveSelected: map[string]bool{},
	}
}

func (s *settingsState) navigate(index int) {
	if index < 0 || index >= len(settingsCategories) || !settingsCategoryAvailable(settingsCategories[index]) ||
		index == s.selected && s.subpage == "" {
		return
	}
	s.history = append(s.history[:s.position+1], index)
	s.historySubpages = append(s.historySubpages[:s.position+1], "")
	s.subpage = ""
	s.position++
	s.selected = index
}

func (s *settingsState) moveHistory(delta int) {
	next := s.position + delta
	if next < 0 || next >= len(s.history) {
		return
	}
	s.position = next
	s.selected = s.history[next]
	s.subpage = s.historySubpages[next]
	s.query = ""
}

func (s *settingsState) matches(category settingsCategory, tx locales.Messages) bool {
	q := strings.ToLower(strings.TrimSpace(s.query))
	if q == "" {
		return true
	}
	var b strings.Builder
	b.WriteString(category.id)
	b.WriteByte(' ')
	b.WriteString(settingsCategoryTitle(tx, category.id))
	b.WriteByte(' ')
	b.WriteString(settingsCategoryKeywords(tx, category.id))
	for _, loc := range supportedCatalogLocales() {
		ltx := locales.In(loc)
		b.WriteByte(' ')
		b.WriteString(settingsCategoryTitle(ltx, category.id))
		b.WriteByte(' ')
		b.WriteString(settingsCategoryKeywords(ltx, category.id))
	}
	return strings.Contains(strings.ToLower(b.String()), q)
}

func (a *app) settingsWindowOptions() mygo.WindowOptions {
	return mygo.WindowOptions{
		Title: a.msg().SettingsTitle(), Width: 900, Height: 556, MinWidth: 760, MinHeight: 470,
		TitleBarStyle: mygo.TitleBarHiddenInset, TitleBarHeight: 52,
		TrafficLightPosition: &mygo.Point{X: 20, Y: 20}, DisableMinimize: true,
		DisableFullScreen: true, Transparent: true, StateKey: "settings", Content: ui.View(a.settingsView),
		Page: mygo.PageOptions{DevTools: mygo.DevToolsEnabled},
	}
}

// mainWindowFullScreen reports whether the main window is in full screen.
func (a *app) mainWindowFullScreen() bool {
	return a.win != nil && !a.win.IsDestroyed() && a.win.IsFullScreen()
}

// syncSettingsFullScreenSpace lets the settings window join the main window's
// full-screen Space while it is in full screen, so that it shows above the
// main window instead of on another Space. The window stays independent: a
// child window would keep macOS from giving the main window a Space of its
// own when it enters full screen while Settings is open.
func (a *app) syncSettingsFullScreenSpace() {
	w := a.settingsWin
	if w == nil || w.IsDestroyed() {
		return
	}
	w.SetVisibleOnAllWorkspaces(a.mainWindowFullScreen())
}

func (a *app) refreshMain() {
	if a.win != nil && !a.win.IsDestroyed() {
		a.syncMainWindowMaterial()
		a.win.Invalidate()
	}
}

func (a *app) applicationMenu() *mygo.Menu {
	m := a.msg()
	return a.attachShortcutMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu, Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout, Label: m.MenuAboutKong()},
			a.checkUpdatesMenuItem(),
			{ID: "welcome-guide", Label: m.MenuWelcomeGuide(), Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				a.reopenOnboarding()
			}},
			{ID: "screensaver", Label: m.MenuScreensaver(), Checked: a.screensaver.open, Accelerator: a.shortcutMenuAccelerator("client.screensaver"), Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				a.toggleScreensaver()
			}},
			{ID: "usage", Label: m.MenuUsage(), Accelerator: a.shortcutMenuAccelerator("client.usage.open"), Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				a.toggleUsage()
			}},
			mygo.Separator(),
			a.settingsMenuItem(),
			mygo.Separator(), {Role: mygo.RoleServices}, mygo.Separator(),
			{Role: mygo.RoleHide}, {Role: mygo.RoleHideOthers}, {Role: mygo.RoleUnhide}, mygo.Separator(), {Role: mygo.RoleQuit},
		}},
		// File > Close is Kong's own item: it gives ⌘W to the focused pane,
		// and to the main window only when that pane was the last one.
		{Label: m.MenuFile(), Submenu: []*mygo.MenuItem{
			{ID: closePaneMenuItemID, Label: m.MenuClosePane(), Accelerator: a.shortcutMenuAccelerator("client.close"),
				Click: func(_ *mygo.MenuItem, w *mygo.Window) {
					a.performCloseShortcut(w)
				}},
		}},
		{Role: mygo.RoleEditMenu}, {Role: mygo.RoleViewMenu}, {Role: mygo.RoleWindowMenu},
	}))
}

// settingsColors follows the measured the reference app surface ladder: the sidebar holds
// the theme background, content steps away from it, and cards step further.
func settingsColors(dark bool) (canvas, sidebar, card ui.Color) {
	p := uiColors(dark)
	sidebar, content, card, _, _, _, _, _ := appSettingsSurfaces(dark, p)
	return content, sidebar, card
}

func (a *app) settingsView(c *ui.Context) {
	t, p, m := a.applyTheme(c)
	_, content, _, _, _, _, _, _ := appSettingsSurfaces(t.Dark, p)
	// As in the main window, the panel of the developer tools sits right of
	// the content under the root, so the rounded clip goes on the content.
	c.Root().Background(content).Radius(m.WindowRadius)
	a.renderSettingsContent(c, p, m, false, false)
	a.renderSettingsOverlays(c, p)
	a.renderGlobalRemoteModals(c, p, true)
	a.renderWindowPillToasts(c, p)
}

func (a *app) isSettingsCategoryAvailable(category settingsCategory) bool {
	if a.isDesktopPlatform() {
		return true
	}
	switch category.id {
	case "integrations", "shortcuts":
		return false
	default:
		return true
	}
}

func (a *app) renderInWindowSettings(c *ui.Context, p uiPalette) {
	s := &a.settings
	if !s.inWindowOpen {
		s.wasStacked = false
		return
	}
	tx := a.tx(c)
	vp := a.viewport
	if vp.WindowW == 0 {
		vp = a.updateViewportProfile(c)
	}
	phoneStack := vp.IsCompactOrShort()
	stacked := phoneStack || vp.UsableW < 680
	if stacked && !s.wasStacked {
		s.showCategories = true
	}
	s.wasStacked = stacked
	m := uiMetrics(a.density == 1)
	_, content, _, _, _, _, _, _ := appSettingsSurfaces(c.Theme().Dark, p)
	dialog := ui.DialogBase(c.Key("settings-in-window"), &s.inWindowOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, .48))
		var panelW, panelH float32
		if phoneStack {
			backdrop.Background(ui.RGBA(0, 0, 0, 0)).Padding(0).AlignItems(ui.Stretch).Justify(ui.Start)
			panel.Fill().Radius(0).Clip().Background(content)
		} else {
			_, _ = a.configureAdaptiveDialog(c, backdrop, panel, 900)
			panelW = min(float32(900), max(float32(300), vp.UsableW-32))
			panelH = min(float32(680), max(float32(280), vp.WindowH-vp.SafeTop-vp.SafeBottom-24))
			panel.Width(panelW).Height(panelH).Radius(m.WindowRadius).Clip().Background(content).
				Border(1, p.Border).Shadow(0, 20, 52, 0, ui.RGBA(0, 0, 0, 0.30))
		}
		if stacked && s.showCategories && a.useTouchUI(c) {
			swipeW := max(float32(280), vp.UsableW)
			if !phoneStack && panelW > 0 {
				swipeW = panelW
			}
			panel.Draggable(&a.settingsBackOffset, ui.DraggableOptions{
				Axis:      ui.Horizontal,
				Bounds:    &ui.Rect{W: swipeW},
				Rigid:     true,
				Snap:      ui.Nearest(ui.Point{}, ui.Point{X: swipeW}),
				Animation: a.gestureDragAnim(c),
			})
			dragX := panel.DragOffset().X
			if !panel.Dragging() && a.settingsBackOffset.X >= swipeW*0.5 &&
				(!panel.Transitioning() || dragX >= swipeW*0.78) {
				a.settingsBackOffset = ui.Point{}
				s.inWindowOpen = false
				a.cancelShortcutRecording()
				a.touchHapticLight(c)
				c.Invalidate()
				return
			}
			if dragX > 0.5 {
				scrimMax := float32(0.48)
				if phoneStack {
					scrimMax = 0.36
				}
				backdrop.Background(ui.RGBA(0, 0, 0, scrimMax*max(0, 1-dragX/max(1, swipeW))))
			}
		} else if !stacked || !a.useTouchUI(c) {
			a.settingsBackOffset = ui.Point{}
		}
		panel.Children(func() {
			col := ui.Column(c).Fill()
			if phoneStack {
				col.Padding(vp.SafeTop, vp.SafeRight, vp.SafeBottom, vp.SafeLeft)
			}
			col.Children(func() {
				headerH := a.touchControlSize(c, 44)
				if phoneStack {
					headerH = max(headerH, 48)
				}
				hdr := ui.Row(c.Key("settings-in-window-hdr")).FillWidth().Height(headerH).Shrink(0).
					Padding(0, 14).AlignItems(ui.Center).Gap(8)
				if stacked && !s.showCategories && a.useTouchUI(c) && settingsCategoryHasSliders(settingsCategories[s.selected].id) {
					hdrDragSt := ui.Local(c.Root(), "settings-hdr-back-drag", func() ui.Point { return ui.Point{} })
					swipeW := max(float32(280), vp.UsableW)
					if !phoneStack && panelW > 0 {
						swipeW = panelW
					}
					hdr.Draggable(hdrDragSt, ui.DraggableOptions{
						Axis:      ui.Horizontal,
						Bounds:    &ui.Rect{W: swipeW},
						Rigid:     true,
						Snap:      ui.Nearest(ui.Point{}, ui.Point{X: swipeW}),
						Animation: a.gestureDragAnim(c),
					})
					hdrDragX := hdr.DragOffset().X
					if !hdr.Dragging() && hdrDragSt.X >= swipeW*0.5 &&
						(!hdr.Transitioning() || hdrDragX >= swipeW*0.78) {
						*hdrDragSt = ui.Point{}
						if s.subpage != "" {
							s.navigate(s.selected)
							a.shortcutSettingsDidNavigate()
						} else {
							s.showCategories = true
						}
						a.touchHapticLight(c)
						c.Invalidate()
					} else if hdrDragX > 0 {
						col.Translate(hdrDragX, 0)
						hdr.Translate(-hdrDragX, 0)
					}
				}
				hdr.Children(func() {
					if stacked && !s.showCategories {
						backLabel := tx.SettingsTitle()
						if s.subpage != "" {
							backLabel = settingsCategoryTitle(tx, settingsCategories[s.selected].id)
						}
						backBtn := ui.ButtonBase(c.Key("settings-stack-back")).
							MinHeight(a.touchControlSize(c, 36)).Padding(0, 8).Radius(7).Gap(4).
							AlignItems(ui.Center).Shrink(0).Label(tx.NavBack())
						if backBtn.Pressed() {
							backBtn.Background(p.Pressed)
						} else if backBtn.Hovered() {
							backBtn.Background(p.Hover)
						}
						backBtn.Children(func() {
							navBackIcon.standardView(c, p.Accent)
							ui.Text(c, backLabel).FontSize(13.5).FontWeight(500).TextColor(p.Accent).SingleLine().MaxWidth(110).Ellipsis("…")
						})
						backBtn.OnClick(func() {
							if s.subpage != "" {
								s.navigate(s.selected)
								a.shortcutSettingsDidNavigate()
							} else {
								s.showCategories = true
							}
						})
					}
					titleText := tx.SettingsTitle()
					if stacked && !s.showCategories {
						titleText = s.pageTitle(tx)
					}
					if stacked && !s.showCategories {
						titleBtn := ui.ButtonBase(c.Key("settings-stack-title-top")).Grow(1).MinWidth(0).Height(headerH).
							Center().TabStop(false).FocusRing(false).Label(titleText)
						titleBtn.Children(func() {
							ui.Text(c, titleText).FontSize(16.5).FontWeight(600).
								TextColor(p.Text).SingleLine().Ellipsis("…").TextAlign(ui.Center)
						})
						titleBtn.OnClick(func() {
							var target *ui.ScrollState
							switch settingsCategories[s.selected].id {
							case "devices":
								target = &a.server.scroll
							case "integrations":
								target = &a.agent.binarySettingsScroll
							case "advanced", "creation":
								target = &a.creation.settingsScroll
							default:
								target = &s.detailScroll
							}
							if target != nil && target.Y > 1 {
								if a.agentMotionDisabled(c) {
									target.Y = 0
								} else {
									target.ScrollTo(0, 0, a.agentScrollGlideAnim())
								}
								c.Invalidate()
							}
						})
					} else {
						ui.Text(c, titleText).Grow(1).MinWidth(0).FontSize(16.5).FontWeight(600).
							TextColor(p.Text).SingleLine().Ellipsis("…")
					}
					settingsButton(c, "settings-done", p, tx.SettingsDone()).MinHeight(a.touchControlSize(c, 36)).OnClick(func() {
						s.inWindowOpen = false
						a.cancelShortcutRecording()
					})
				})
				ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(p.Border)
				ui.Column(c).Grow(1).MinHeight(0).Children(func() {
					a.renderSettingsContent(c, p, m, true, stacked)
				})
			})
		})
	})
	if dialog.Dismissed() {
		a.cancelShortcutRecording()
	}
	a.renderSettingsOverlays(c, p)
}

func (a *app) renderSettingsContent(c *ui.Context, p uiPalette, m UIMetrics, inWindow, stacked bool) {
	tx := a.tx(c)
	sidebar, _, card, search, selected, _, _, _ := appSettingsSurfaces(c.Theme().Dark, p)
	s := &a.settings
	c.OnShortcut(ui.Super, ui.KeyF, func() { s.searchHandle.Focus(c) })
	if !inWindow {
		a.registerShortcuts(c)
	}
	c.OnShortcut(ui.Alt, ui.KeyLeft, func() { s.moveHistory(-1); a.shortcutSettingsDidNavigate() })
	c.OnShortcut(ui.Alt, ui.KeyRight, func() { s.moveHistory(1); a.shortcutSettingsDidNavigate() })
	ui.Row(c).Fill().Radius(m.WindowRadius).Clip().AlignItems(ui.Stretch).Children(func() {
		if !stacked || s.showCategories {
			categoryList := ui.Column(c.Key("settings-sidebar")).Width(settingsSidebarWidth).Shrink(0).Background(sidebar)
			if stacked {
				categoryList.FillWidth()
			}
			categoryList.Children(func() {
				if inWindow {
					ui.Box(c).Height(13).Shrink(0)
				} else {
					ui.Box(c).Height(46).Shrink(0).DragWindow()
				}
				ui.Row(c).Height(a.touchControlSize(c, m.SettingsSearchHeight)).Margin(2, 12, 8, 12).Padding(0, 9).Gap(6).AlignItems(ui.Center).Radius(8).
					Background(search).Border(1, p.Text.Alpha(.09)).Children(func() {
					searchIcon.standardView(c, p.Muted)
					ui.TextInput(c.Key("settings-search"), &s.query).Bind(&s.searchHandle).Label(tx.SettingsSearchPlaceholder()).Placeholder(tx.SettingsSearchPlaceholder()).Grow(1).MinWidth(0).
						Background(ui.Color{}).Border(0, ui.Color{}).Padding(0).FontSize(12.5).OnSubmit(func() {
						for i, category := range settingsCategories {
							if a.isSettingsCategoryAvailable(category) && s.matches(category, tx) {
								s.navigate(i)
								s.showCategories = false
								a.shortcutSettingsDidNavigate()
								if category.id == "integrations" {
									a.refreshIntegrationsRuntimesAsync()
									a.autoCheckCLIRuntimesAsync()
								}
								break
							}
						}
					})
					if s.query != "" {
						clearBtn := ui.ButtonBase(c.Key("settings-search-clear")).Size(a.touchControlSize(c, 18), a.touchControlSize(c, 18)).Radius(9).Center().Shrink(0).Label(tx.SettingsClearSearch())
						if clearBtn.Hovered() {
							clearBtn.Background(p.Hover)
						}
						clearBtn.Children(func() { closeIcon.standardView(c, p.Muted) })
						clearBtn.OnClick(func() {
							s.query = ""
							s.searchHandle.Focus(c)
						})
					}
				})
				ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
					ui.Column(c).Padding(6, 10, 14, 10).Gap(2).Role(ui.RoleTabList).Label(tx.SettingsCategoriesLabel()).Children(func() {
						matches := 0
						rowMinH := m.SettingsCategoryRow
						if (inWindow && stacked) || a.useTouchUI(c) {
							rowMinH = max(rowMinH, 48)
						}
						for index, category := range settingsCategories {
							if !a.isSettingsCategoryAvailable(category) || !s.matches(category, tx) {
								continue
							}
							matches++
							if category.gapBefore && s.query == "" {
								ui.Box(c).Height(10)
							}
							title := settingsCategoryTitle(tx, category.id)
							row := ui.ButtonBase(c.Key(category.id)).Label(title).Role(ui.RoleTab).AccessSelected(s.selected == index && !stacked).
								MinHeight(rowMinH).Padding(6, 8).Radius(7).Gap(9).AlignItems(ui.Center).Justify(ui.Start)
							if s.selected == index && (!stacked || !s.showCategories) {
								row.Background(selected)
							} else if row.Hovered() {
								row.Background(p.Hover)
							}
							row.Children(func() {
								settingsCategoryIcon(c, category, 22)
								label := ui.Text(c, title).FontSize(m.FontSize).TextColor(p.Text).SingleLine().Grow(1)
								if s.selected == index && (!stacked || !s.showCategories) {
									label.FontWeight(600)
								}
								if index == 0 && a.isDesktopPlatform() {
									dotColor := p.Muted.Alpha(.45)
									switch {
									case a.server.connected:
										dotColor = p.Success
									case a.server.connecting:
										dotColor = p.Warning
									}
									ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
										ui.Box(c).Size(6, 6).Radius(3).Background(dotColor).Shrink(0)
										ui.Text(c, a.serverSidebarSubtitle(tx)).FontSize(11).TextColor(p.Muted).SingleLine()
									})
								}
								if stacked {
									forwardIcon.standardView(c, p.Muted)
								}
							})
							row.OnClick(func() {
								s.navigate(index)
								s.showCategories = false
								a.shortcutSettingsDidNavigate()
								if category.id == "devices" {
									a.discoverRemoteHostsAsync()
									a.ensureHostCapStatus(true)
								} else if category.id == "integrations" {
									a.refreshIntegrationsRuntimesAsync()
									a.autoCheckCLIRuntimesAsync()
								}
							})
						}
						if matches == 0 {
							ui.Text(c, tx.SettingsNoMatches()).FontSize(12).TextColor(p.Muted).Padding(12, 4)
						}
					})
				})
			})
		}
		if stacked && s.showCategories {
			return
		}
		sepColor := p.Text.Alpha(.08)
		if c.Preferences().HighContrast {
			sepColor = p.Border
		}
		if !stacked {
			ui.Box(c).Width(1).FillHeight().Shrink(0).Background(sepColor)
		}
		contentCol := ui.Column(c.Key("settings-content")).Grow(1).MinWidth(0)
		hasSliders := settingsCategoryHasSliders(settingsCategories[s.selected].id)
		doStackBack := func() {
			if s.subpage != "" {
				s.navigate(s.selected)
				a.shortcutSettingsDidNavigate()
			} else {
				s.showCategories = true
			}
			a.touchHapticLight(c)
			c.Invalidate()
		}
		availBackW := max(float32(280), a.viewport.UsableW)
		if stacked && !s.showCategories {
			for _, touch := range contentCol.Touches() {
				if touch.Phase == ui.TouchEnded && touch.StartX >= 0 && touch.StartX <= 36 {
					dx := touch.X - touch.StartX
					dy := touch.Y - touch.StartY
					absDY := max(dy, -dy)
					if dx >= compactSidebarTravel && dx > 1.5*absDY {
						doStackBack()
						break
					}
				}
			}
			if a.useTouchUI(c) && !hasSliders {
				contentCol.Draggable(&a.settingsBackOffset, ui.DraggableOptions{
					Axis:      ui.Horizontal,
					Bounds:    &ui.Rect{W: availBackW},
					Rigid:     true,
					Snap:      ui.Nearest(ui.Point{}, ui.Point{X: availBackW}),
					Animation: a.gestureDragAnim(c),
				})
				dragX := contentCol.DragOffset().X
				if !contentCol.Dragging() && a.settingsBackOffset.X >= availBackW*0.5 &&
					(!contentCol.Transitioning() || dragX >= availBackW*0.78) {
					a.settingsBackOffset = ui.Point{}
					doStackBack()
				}
			}
		}
		contentCol.Children(func() {
			if stacked && !s.showCategories && a.useTouchUI(c) && hasSliders {
				edgeBack := ui.Box(c.Key("settings-slider-edge-back")).Absolute().Left(0).Top(0).Bottom(0).
					Width(gestureSettingsEdgeWidth).ZIndex(25)
				edgeBack.Draggable(&a.settingsBackOffset, ui.DraggableOptions{
					Axis:      ui.Horizontal,
					Bounds:    &ui.Rect{W: availBackW},
					Rigid:     true,
					Snap:      ui.Nearest(ui.Point{}, ui.Point{X: availBackW}),
					Animation: a.gestureDragAnim(c),
				})
				edgeDragX := edgeBack.DragOffset().X
				if !edgeBack.Dragging() && a.settingsBackOffset.X >= availBackW*0.5 &&
					(!edgeBack.Transitioning() || edgeDragX >= availBackW*0.78) {
					a.settingsBackOffset = ui.Point{}
					doStackBack()
				} else if edgeDragX > 0 {
					contentCol.Translate(edgeDragX, 0)
					edgeBack.Translate(-edgeDragX, 0)
				}
			}
			if !(inWindow && stacked) {
				header := ui.Row(c).Height(m.SettingsTitleRowHeight).Shrink(0).Padding(0, 24).Gap(12).AlignItems(ui.Center)
				if !inWindow {
					header.DragWindow()
				}
				header.Children(func() {
					if stacked {
						settingsButton(c, "settings-show-categories", p, tx.SettingsCategoriesLabel()).
							MinHeight(36).OnClick(func() { s.showCategories = true })
					} else {
						history := ui.Row(c).Width(55).Height(26).AlignItems(ui.Center).Radius(7).
							Background(card).Border(1, p.Text.Alpha(.10)).Shrink(0)
						history.Children(func() {
							disableMotion := a.pillMotionDisabled(c)
							settingsHistoryButton(c, "history-back", tx.SettingsBack(), backIcon, s.position == 0, func() { s.moveHistory(-1); a.shortcutSettingsDidNavigate() }, p, disableMotion)
							ui.Box(c).Width(1).Height(12).AlignSelf(ui.Center).Background(p.Text.Alpha(.10))
							settingsHistoryButton(c, "history-forward", tx.SettingsForward(), forwardIcon, s.position+1 >= len(s.history), func() { s.moveHistory(1); a.shortcutSettingsDidNavigate() }, p, disableMotion)
						})
					}
					if s.subpage != "" {
						parentTitle := settingsCategoryTitle(tx, settingsCategories[s.selected].id)
						ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
							crumb := ui.ButtonBase(c.Key("settings-breadcrumb-parent")).Label(parentTitle).
								Height(26).Padding(0, 6).Radius(6).Center()
							if crumb.Hovered() {
								crumb.Background(p.Hover)
							}
							crumb.Children(func() {
								ui.Text(c, parentTitle).FontSize(14).TextColor(p.Muted).SingleLine()
							})
							crumb.OnClick(func() { s.navigate(s.selected); a.shortcutSettingsDidNavigate() })
							forwardIcon.standardView(c, p.Muted.Alpha(.55))
							ui.Text(c, s.pageTitle(tx)).FontSize(15).FontWeight(600).TextColor(p.Text).SingleLine()
						})
					} else {
						ui.Text(c, s.pageTitle(tx)).FontSize(15).FontWeight(600).TextColor(p.Text).SingleLine()
					}
					ui.Box(c).Grow(1)
					if settingsCategories[s.selected].id == "shortcuts" {
						a.shortcutConfigurationMenu(c)
					}
				})
				headerRule := p.Text.Alpha(.065)
				if c.Preferences().HighContrast {
					headerRule = p.Border
				}
				ui.Box(c).Height(1).FillWidth().Shrink(0).Background(headerRule)
			}
			scroller := ui.Scroll(c.Key(settingsCategories[s.selected].id + "/" + s.subpage)).Grow(1).MinHeight(0)
			if settingsCategories[s.selected].id == "devices" {
				scroller.TrackScroll(&a.server.scroll)
			} else if settingsCategories[s.selected].id == "integrations" {
				scroller.TrackScroll(&a.agent.binarySettingsScroll)
			} else if settingsCategories[s.selected].id == "advanced" || settingsCategories[s.selected].id == "creation" {
				scroller.TrackScroll(&a.creation.settingsScroll)
			} else {
				scroller.TrackScroll(&s.detailScroll)
			}
			bodyPadX := float32(24)
			if stacked {
				bodyPadX = 14
			}
			scroller.Children(func() {
				ui.Column(c).FillWidth().Padding(18, bodyPadX, 34, bodyPadX).AlignItems(ui.Center).Children(func() {
					ui.Column(c).FillWidth().MaxWidth(680).Gap(0).Children(func() {
						a.settingsBody(c, p, card)
					})
				})
			})
			// Errors float below the header instead of sitting at the top of the
			// scrolled page: they stay visible on long pages and never shift the
			// control the user just used.
			if errText := displayHomeText(a.settingsErrorText(tx)); errText != "" {
				errTop := m.SettingsTitleRowHeight + 1
				if inWindow && stacked {
					errTop = 8
				}
				ui.Row(c).Absolute().Left(0).Right(0).Top(errTop).ZIndex(30).
					Justify(ui.Center).Padding(8, 24).Children(func() {
					bar := ui.Row(c.Key("settings-error-banner")).FillWidth().MaxWidth(680).Padding(8, 12).Radius(9).Gap(8).
						AlignItems(ui.Center).Background(card).Border(1, p.Danger.Alpha(.32)).
						Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.12))
					bar.Children(func() {
						ui.Text(c, errText).FontSize(12).TextColor(p.Danger).Grow(1).MinWidth(0)
						dismiss := ui.ButtonBase(c.Key("settings-error-dismiss")).Size(20, 20).Radius(5).Center().Shrink(0).
							Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
						if dismiss.Hovered() {
							dismiss.Background(p.Hover)
						}
						dismiss.Children(func() {
							closeIcon.standardView(c, p.Danger)
						})
						dismiss.OnClick(func() {
							a.clearSettingsError()
							a.invalidateAllWindows()
						})
					})
				})
			}
		})
	})
}

func (a *app) renderSettingsOverlays(c *ui.Context, p uiPalette) {
	a.serverConfirmation(c, p)
	a.serverUpdateOverlay(c, p)
	a.serverPairingDialog(c, p)
	a.pinPairingDialog(c, p)
	a.cloudImportDialog(c, p)
	if a.isDesktopPlatform() {
		a.remoteSSHImportDialog(c, p)
		a.tailnetSignInDialog(c, p)
	}
	a.codexBinaryConfirmation(c, p)
	a.antigravityBinaryConfirmation(c, p)
	a.externalCLIUninstallConfirmation(c, p)
	a.settingsResetConfirmation(c, p)
	a.archiveDeleteConfirmation(c, p)
	a.renderThemeEditorDialog(c)
}

func settingsCategoryAvailable(category settingsCategory) bool {
	if platformDesktop {
		return true
	}
	switch category.id {
	case "integrations", "shortcuts":
		return false
	default:
		return true
	}
}

func settingsCategoryIcon(c *ui.Context, category settingsCategory, size float32) {
	if size <= 24 {
		t := c.Theme()
		glyph := size * .68
		ui.Box(c).Size(size, size).Radius(6).Shrink(0).Center().
			Background(t.Text.Alpha(.055)).Border(.5, t.Text.Alpha(.085)).Children(func() {
			if category.id == "archive" {
				agentArchiveIcon.view(c, glyph, t.Text.Mix(t.TextMuted, .28))
				return
			}
			ui.Image(c, kubaiIcon(category.id)).Size(glyph, glyph)
		})
		return
	}
	if category.id == "archive" {
		agentArchiveIcon.standardView(c, c.Theme().Text).Shrink(0)
		return
	}
	ui.Image(c, kubaiIcon(category.id)).Size(size, size).Shrink(0)
}

func settingsHistoryButton(c *ui.Context, key, label string, icon iconRef, disabled bool, action func(), p uiPalette, disableMotion bool) {
	b := ui.ButtonBase(c.Key(key)).Size(27, 26).Shrink(0).Center().Radius(6).Label(label).Disabled(disabled)
	if b.Hovered() && !disabled {
		b.Background(p.Hover)
	}
	pressTarget := float32(1)
	if b.Pressed() && !disabled {
		b.Background(p.Pressed)
		pressTarget = 0.94
	}
	var pressScale float32 = 1
	if disableMotion {
		pressScale = b.Jump("pill-press", pressTarget)
	} else {
		pressScale = b.AnimateTo("pill-press", pressTarget, pillPressAnim)
	}
	if pressScale != 1 {
		b.Scale(pressScale, pressScale)
	}
	color := p.Text
	if disabled {
		color = p.Muted.Alpha(.45)
	}
	b.Children(func() { icon.standardView(c, color) })
	b.OnClick(action)
}

func settingsCard(c *ui.Context, color ui.Color, body func()) {
	t := c.Theme()
	border := t.Text.Alpha(.075)
	if t.Dark {
		border = t.Text.Alpha(.085)
	}
	if c.Preferences().HighContrast {
		border = t.Border
	}
	ui.Column(c).FillWidth().Radius(13).Background(color).Border(1, border).Padding(2, 16).Children(body)
}

func settingsCardGap(c *ui.Context) {
	ui.Box(c).Height(13)
}

func settingsRow(c *ui.Context, p uiPalette, title, detail string, control func()) {
	row := ui.Row(c).MinHeight(uiMetrics(false).SettingsRowHeight).Padding(9, 0).Gap(16).AlignItems(ui.Center)
	labelMinW := float32(0)
	if isPhoneWorkspace(c) {
		row.Wrap().GapX(16).GapY(8)
		labelMinW = 176
	}
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(labelMinW).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(13).TextColor(p.Text)
			if detail != "" {
				ui.Text(c, detail).FontSize(11.5).TextColor(p.Muted)
			}
		})
		if control != nil {
			control()
		}
	})
}

func settingsRule(c *ui.Context, p uiPalette) {
	color := p.Text.Alpha(.075)
	if c.Preferences().HighContrast {
		color = p.Border
	}
	ui.Box(c).Height(1).FillWidth().Shrink(0).Background(color)
}

func settingsHeading(c *ui.Context, p uiPalette, title string, first ...bool) {
	m := uiMetrics(false)
	top := m.SettingsHeadingTop
	if len(first) > 0 && first[0] {
		top = 0
	}
	ui.Text(c, title).FontSize(13).TextColor(p.Text).FontWeight(600).Margin(top, 0, m.SettingsHeadingGap, 0)
}

func settingsHeadingRow(c *ui.Context, p uiPalette, title string, trailing func(), first ...bool) {
	m := uiMetrics(false)
	top := m.SettingsHeadingTop
	if len(first) > 0 && first[0] {
		top = 0
	}
	ui.Row(c).FillWidth().Margin(top, 0, m.SettingsHeadingGap, 0).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(13).TextColor(p.Text).FontWeight(600)
		if trailing != nil {
			trailing()
		}
	})
}

func settingsFootnote(c *ui.Context, p uiPalette, text string) {
	ui.Text(c, text).FontSize(11.5).TextColor(p.Muted).Margin(8, 0, 0, 0)
}

func settingsDisclosureCustomRow(c *ui.Context, key string, p uiPalette, label string, onClick func(), body func()) {
	row := ui.ButtonBase(c.Key(key)).Label(label).FillWidth().MinHeight(uiMetrics(false).SettingsRowHeight).
		Padding(9, 8).Margin(0, -8).Radius(7).Gap(10).AlignItems(ui.Center).Justify(ui.Start)
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		body()
		forwardIcon.standardView(c, p.Muted)
	})
	row.OnClick(onClick)
}

func settingsUnavailable(c *ui.Context, label string) {
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(t)
	ui.Button(c, label).Height(26).MinWidth(104).Padding(0, 12).FontSize(12).Radius(7).
		Background(trackColor).Border(1, t.Text.Alpha(.09)).Disabled(true)
}

func (a *app) settingsBody(c *ui.Context, p uiPalette, card ui.Color) {
	s := &a.settings
	switch settingsCategories[s.selected].id {
	case "devices":
		a.devicesSettings(c, p, card)
	case "general":
		a.generalSettings(c, p, card)
	case "appearance":
		a.appearanceSettings(c, p, card)
	case "workspace":
		a.workspaceSettings(c, p, card)
	case "integrations":
		a.integrationSettings(c, p, card)
	case "terminal":
		a.terminalSettings(c, p, card)
	case "shortcuts":
		a.shortcutSettings(c, p, card)
	case "notifications":
		a.notificationSettings(c, p, card)
	case "archive":
		a.archiveSettings(c, p, card)
	case "advanced":
		a.advancedSettings(c, p, card)
	}
}

func (s *settingsState) navigateSubpage(page string) {
	if s.subpage == page {
		return
	}
	s.history = append(s.history[:s.position+1], s.selected)
	s.historySubpages = append(s.historySubpages[:s.position+1], page)
	s.position++
	s.subpage = page
}
func (s *settingsState) pageTitle(tx locales.Messages) string {
	switch s.subpage {
	case "":
		return settingsCategoryTitle(tx, settingsCategories[s.selected].id)
	case "tabs":
		return tx.SubpageTabsTitle()
	case "panes":
		return tx.SubpagePanesTitle()
	case "typography":
		return tx.SubpageTypographyTitle()
	case "working":
		return tx.NotifStatusWorking()
	case "blocked":
		return tx.NotifStatusBlocked()
	case "error":
		return tx.NotifStatusError()
	case "done":
		return tx.NotifStatusDone()
	case "creative_workshop":
		return tx.CreationSubpageWorkshop()
	case "updates":
		return tx.UpdatesHeading()
	default:
		return strings.ToUpper(s.subpage[:1]) + s.subpage[1:]
	}
}
