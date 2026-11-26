package main

import (
	"runtime"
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
	{"general", false},
	{"appearance", false},
	{"agents", true},
	{"sessions", false},
	{"scheduled_tasks", false},
	{"tools", false},
	{"devices", true},
	{"advanced", false},
}

func settingsCategoryIndex(id string) int {
	switch id {
	case "integrations":
		id = "agents"
	case "workspace", "worktrees", "archive":
		id = "sessions"
	case "terminal":
		id = "tools"
	case "notifications", "shortcuts":
		id = "general"
	case "system", "creation", "labs", "logs":
		id = "advanced"
	}
	for i, category := range settingsCategories {
		if category.id == id {
			return i
		}
	}
	return 0
}

func settingsCategoryHasSliders(id string) bool {
	switch id {
	case "appearance":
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
	case "agents":
		return tx.CatAgents()
	case "sessions":
		return tx.CatSessions()
	case "tools":
		return tx.CatTools()
	case "scheduled_tasks":
		return tx.CatScheduledTasks()
	case "advanced":
		return tx.CatAdvanced()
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
	case "agents":
		return tx.SearchKeywordsAgents()
	case "sessions":
		return tx.SearchKeywordsSessions()
	case "tools":
		return tx.SearchKeywordsTools()
	case "scheduled_tasks":
		return tx.SearchKeywordsScheduledTasks()
	case "advanced":
		return tx.SearchKeywordsAdvanced()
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
	resetConfirmTarget string
	resetConfirmCancel ui.Handle
	resetDoneUntil     time.Time
	resetDoneTarget    string
	// archiveQuery filters archived threads by title, project, or ID. The
	// selection only holds threads visible under that query, so batch actions
	// always match what the page shows.
	archiveQuery      string
	archiveSelected   map[string]bool
	archiveDeleteOpen bool
	archiveDeleteIDs  []string
	archiveCache      archiveSettingsCacheState
	// onFullScreenSpace tells that the settings window was created on the
	// main window's full-screen Space.
	onFullScreenSpace bool
	inWindowOpen      bool
	showCategories    bool
	wasStacked        bool
	profiles          executionProfilesSettingsState
	schedTasks        scheduledTasksSettingsState

	resourceProtection resourceProtectionSettingsState
	themeStripMode     string // "", "light", or "dark"

	// Target device scope for Settings ("local" or "<hostID>").
	targetServerID       string
	headerTargetMenuOpen bool
	remoteDevices        map[string]*remoteDeviceSettingsState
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
	appSubmenu := []*mygo.MenuItem{
		{Role: mygo.RoleAbout, Label: m.MenuAboutKong()},
		a.checkUpdatesMenuItem(),
		{ID: "welcome-guide", Label: m.MenuWelcomeGuide(), Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
			a.reopenOnboarding()
		}},
		{ID: "send-feedback", Label: m.MenuSendFeedback(), Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
			a.openFeedbackDialog(false, false)
		}},
		{ID: "screensaver", Label: m.MenuScreensaver(), Checked: a.screensaver.open, Accelerator: a.shortcutMenuAccelerator("client.screensaver"), Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
			a.toggleScreensaver()
		}},
		{ID: "usage", Label: m.MenuUsage(), Accelerator: a.shortcutMenuAccelerator("client.usage.open"), Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
			a.toggleUsage()
		}},
		mygo.Separator(),
		a.settingsMenuItem(),
		mygo.Separator(),
	}
	if runtime.GOOS == "darwin" {
		appSubmenu = append(appSubmenu,
			&mygo.MenuItem{Role: mygo.RoleServices}, mygo.Separator(),
			&mygo.MenuItem{Role: mygo.RoleHide}, &mygo.MenuItem{Role: mygo.RoleHideOthers}, &mygo.MenuItem{Role: mygo.RoleUnhide}, mygo.Separator(),
		)
	}
	appSubmenu = append(appSubmenu, &mygo.MenuItem{Role: mygo.RoleQuit})
	return a.attachShortcutMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu, Submenu: appSubmenu},
		// File > Close is Kong's own item: it gives ⌘W/Ctrl+W to the focused pane,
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
	a.renderFeedbackOverlay(c, p, true)
	a.agentImagePreviewOverlayForWindow(c, t, p, true)
	a.agentImageEditorOverlayForWindow(c, t, p, true)
	a.renderWindowPillToasts(c, p)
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
				Animation: a.gestureNavAnim(c),
			})
			dragX := panel.DragOffset().X
			if !panel.Dragging() && a.settingsBackOffset.X >= swipeW*0.5 &&
				(!panel.Transitioning() || dragX >= swipeW*0.92) {
				a.settingsBackOffset = ui.Point{}
				s.inWindowOpen = false
				a.cancelShortcutRecording()
				backdrop.Background(ui.RGBA(0, 0, 0, 0)).Transition(ui.ElementTransition{Duration: -1})
				panel.Opacity(0).Transition(ui.ElementTransition{Duration: -1})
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
				panel.Shadow(-8, 0, 26, 0, ui.RGBA(0, 0, 0, 0.24))
			}
		} else if !stacked || !a.useTouchUI(c) {
			a.settingsBackOffset = ui.Point{}
		}
		panel.Children(func() {
			col := ui.Column(c).Fill()
			if phoneStack {
				col.Padding(vp.SafeTop, vp.SafeRight, 0, vp.SafeLeft)
			}
			col.Children(func() {
				headerH := a.touchControlSize(c, 44)
				if phoneStack {
					headerH = max(headerH, 54)
				} else if a.useTouchUI(c) {
					headerH = max(headerH, 52)
				}
				hdrPadL, hdrPadR := float32(16), float32(16)
				if stacked && !s.showCategories {
					hdrPadL = 10
				}
				hdr := ui.Row(c.Key("settings-in-window-hdr")).FillWidth().Height(headerH).Shrink(0).
					Padding(0, hdrPadR, 0, hdrPadL).AlignItems(ui.Center).Gap(8)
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
						Animation: a.gestureNavAnim(c),
					})
					hdrDragX := hdr.DragOffset().X
					if !hdr.Dragging() && hdrDragSt.X >= swipeW*0.5 &&
						(!hdr.Transitioning() || hdrDragX >= swipeW*0.92) {
						*hdrDragSt = ui.Point{}
						s.navigateUp()
						a.shortcutSettingsDidNavigate()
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
						if parentSub := settingsSubpageParent(s.subpage); parentSub != "" {
							backLabel = s.subpageTitle(tx, parentSub)
						} else if s.subpage != "" {
							backLabel = settingsCategoryTitle(tx, settingsCategories[s.selected].id)
						}
						backBtn := ui.ButtonBase(c.Key("settings-stack-back")).
							MinHeight(a.touchControlSize(c, 36)).AlignItems(ui.Center).Shrink(0).Label(tx.NavBack())
						applyTouchPressScale(c, backBtn, 0.94, a.agentMotionDisabled(c))
						backBtn.Children(func() {
							pill := ui.Row(c).Height(32).Padding(0, 10, 0, 6).Radius(16).Gap(4).AlignItems(ui.Center)
							if backBtn.Pressed() {
								pill.Background(p.Pressed)
							} else if touchHover(c, backBtn) {
								pill.Background(p.Hover)
							}
							pill.Children(func() {
								navBackIcon.standardView(c, p.Accent)
								ui.Text(c, backLabel).FontSize(14).FontWeight(500).TextColor(p.Accent).SingleLine().MaxWidth(110).Ellipsis("…")
							})
						})
						backBtn.OnClick(func() {
							a.touchHapticLight(c)
							s.navigateUp()
							a.shortcutSettingsDidNavigate()
						})
					}
					titleText := tx.SettingsTitle()
					if stacked && !s.showCategories {
						titleText = s.pageTitle(tx)
					}
					if stacked && !s.showCategories {
						titleBtn := ui.ButtonBase(c.Key("settings-stack-title-top")).Grow(1).MinWidth(0).Height(headerH).
							Center().TabStop(false).FocusRing(false).Label(titleText)
						applyTouchPressScale(c, titleBtn, 0.97, a.agentMotionDisabled(c))
						titleBtn.Children(func() {
							ui.Text(c, titleText).FontSize(17).FontWeight(600).
								TextColor(p.Text).SingleLine().Ellipsis("…").TextAlign(ui.Center)
						})
						titleBtn.OnClick(func() {
							var target *ui.ScrollState
							switch settingsCategories[s.selected].id {
							case "devices":
								target = &a.server.scroll
							case "agents":
								target = &a.agent.binarySettingsScroll
							case "advanced", "creation":
								target = &a.creation.settingsScroll
							default:
								target = &s.detailScroll
							}
							if target != nil && target.Y > 1 {
								a.touchHapticLight(c)
								if a.agentMotionDisabled(c) {
									target.Y = 0
								} else {
									target.ScrollTo(0, 0, a.agentScrollGlideAnim())
								}
								c.Invalidate()
							}
						})
					} else {
						ui.Text(c, titleText).Grow(1).MinWidth(0).FontSize(17).FontWeight(600).
							TextColor(p.Text).SingleLine().Ellipsis("…")
					}
					if stacked && !s.showCategories && isNodeScopedSettingsPage(settingsCategories[s.selected].id, s.subpage) && len(a.settingsDeviceTargets(tx)) > 1 {
						a.renderSettingsTargetHeaderPill(c, p, tx)
					} else {
						settingsHeaderActionButton(c, "settings-done", p, tx.SettingsDone()).OnClick(func() {
							s.inWindowOpen = false
							a.cancelShortcutRecording()
						})
					}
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

type settingsStackNavState struct {
	primed       bool
	lastShowCat  bool
	lastSubpage  string
	dir          int // +1 push (slide in from right), -1 pop (slide out to right)
	animating    bool
	skipNextAnim bool
}

func (a *app) renderSettingsContent(c *ui.Context, p uiPalette, m UIMetrics, inWindow, stacked bool) {
	tx := a.tx(c)
	sidebar, contentBg, card, search, selected, _, _, _ := appSettingsSurfaces(c.Theme().Dark, p)
	s := &a.settings
	c.OnShortcut(ui.Cmd, ui.KeyF, func() { s.searchHandle.Focus(c) })
	if !inWindow {
		a.registerShortcuts(c)
	}
	c.OnShortcut(ui.Alt, ui.KeyLeft, func() { s.moveHistory(-1); a.shortcutSettingsDidNavigate(); a.refreshActiveSettingsTargetData(false) })
	c.OnShortcut(ui.Alt, ui.KeyRight, func() { s.moveHistory(1); a.shortcutSettingsDidNavigate(); a.refreshActiveSettingsTargetData(false) })

	disableMotion := a.agentMotionDisabled(c) || c.Instant()
	availBackW := max(float32(280), a.viewport.UsableW)
	nav := ui.Local(c.Root(), "settings-stack-nav", func() settingsStackNavState { return settingsStackNavState{} })
	if !stacked {
		*nav = settingsStackNavState{}
	} else {
		if !nav.primed {
			nav.primed = true
			nav.lastShowCat = s.showCategories
			nav.lastSubpage = s.subpage
		} else if s.showCategories != nav.lastShowCat || s.subpage != nav.lastSubpage {
			if nav.skipNextAnim || disableMotion {
				nav.skipNextAnim = false
				nav.animating = false
			} else {
				if nav.lastShowCat && !s.showCategories {
					nav.dir = 1
					nav.animating = true
				} else if !nav.lastShowCat && s.showCategories {
					nav.dir = -1
					nav.animating = true
				} else if settingsSubpageDepth(s.subpage) > settingsSubpageDepth(nav.lastSubpage) {
					nav.dir = 1
					nav.animating = true
				} else if settingsSubpageDepth(s.subpage) < settingsSubpageDepth(nav.lastSubpage) {
					nav.dir = -1
					nav.animating = true
				}
			}
			nav.lastShowCat = s.showCategories
			nav.lastSubpage = s.subpage
		}
	}

	// Omit rounded .Clip() on the full-window desktop settings root (macOS
	// NSWindow clips the window corners natively, avoiding full-window CPU
	// ClipMask fallback); keep rectangular Clip() only for stacked mobile slides.
	rootRow := ui.Row(c.Key("settings-content-row")).Fill().AlignItems(ui.Stretch)
	if stacked {
		rootRow.Clip()
	}
	var navProgress float32 = 1
	if stacked && nav.animating {
		if nav.dir > 0 {
			navProgress = rootRow.AnimateTo("settings-stack-slide", 1, a.gestureNavAnim(c))
			if navProgress >= 0.995 {
				navProgress = 1
				nav.animating = false
			}
		} else {
			navProgress = rootRow.AnimateTo("settings-stack-slide", 0, a.gestureNavAnim(c))
			if navProgress <= 0.005 {
				navProgress = 0
				nav.animating = false
			}
		}
	} else if stacked {
		if s.showCategories {
			navProgress = rootRow.Jump("settings-stack-slide", 0)
		} else {
			navProgress = rootRow.Jump("settings-stack-slide", 1)
		}
	}

	renderCategoryList := func(keySuffix string, interactive bool) ui.Element {
		categoryList := ui.Column(c.Key("settings-sidebar" + keySuffix)).Width(settingsSidebarWidth).Shrink(0).Background(sidebar)
		if stacked {
			categoryList.FillWidth()
		}
		if !interactive {
			categoryList.IgnoreInput(true)
		}
		categoryList.Children(func() {
			if inWindow {
				topGap := float32(13)
				if stacked {
					topGap = 12
				}
				ui.Box(c).Height(topGap).Shrink(0)
			} else {
				topGap := float32(46)
				if runtime.GOOS != "darwin" && c.TitleBar().Left == 0 {
					topGap = 14
				}
				ui.Box(c).Height(topGap).Shrink(0).DragWindow()
			}
			searchMarginTop, searchMarginX, searchPadX, searchRadius := float32(2), float32(12), float32(9), float32(8)
			searchFontSize := float32(12.5)
			if stacked {
				searchMarginTop = 0
				searchMarginX = 16
				searchPadX = 11
				searchRadius = 10
				if a.useTouchUI(c) {
					searchFontSize = 14
				}
			}
			ui.Row(c).Height(a.touchControlSize(c, m.SettingsSearchHeight)).Margin(searchMarginTop, searchMarginX, 8, searchMarginX).Padding(0, searchPadX).Gap(6).AlignItems(ui.Center).Radius(searchRadius).
				Background(search).Border(1, p.Text.Alpha(.09)).Children(func() {
				searchIcon.standardView(c, p.Muted)
				if interactive {
					ui.TextInput(c.Key("settings-search"), &s.query).Bind(&s.searchHandle).Label(tx.SettingsSearchPlaceholder()).Placeholder(tx.SettingsSearchPlaceholder()).Grow(1).MinWidth(0).
						Background(ui.Color{}).Border(0, ui.Color{}).Padding(0).FontSize(searchFontSize).OnSubmit(func() {
						for i, category := range settingsCategories {
							if s.matches(category, tx) {
								a.touchHapticSelection(c)
								s.navigate(i)
								s.showCategories = false
								a.shortcutSettingsDidNavigate()
								a.refreshActiveSettingsTargetData(false)
								if category.id == "agents" {
									target := a.effectiveSettingsTarget()
									if a.hasControlBackendFor(target) {
										a.autoCheckCLIRuntimesForServerAsync(target)
									}
								}
								break
							}
						}
					})
				} else {
					ph := s.query
					phCol := p.Text
					if ph == "" {
						ph = tx.SettingsSearchPlaceholder()
						phCol = p.Muted
					}
					ui.Text(c, ph).FontSize(searchFontSize).TextColor(phCol).SingleLine().Grow(1).MinWidth(0)
				}
				if interactive && s.query != "" {
					clearBtn := ui.ButtonBase(c.Key("settings-search-clear")).Size(a.touchControlSize(c, 18), a.touchControlSize(c, 18)).Radius(9).Center().Shrink(0).Label(tx.SettingsClearSearch())
					if !a.agentMotionDisabled(c) {
						clearBtn.Transition(ui.ElementTransition{
							Duration:     115 * time.Millisecond,
							ExitDuration: 90 * time.Millisecond,
							Ease:         motionEaseOut,
							Enter:        &ui.Motion{Scale: 0.8, Opacity: 0},
							Exit:         &ui.Motion{Scale: 0.8, Opacity: 0},
						})
					}
					if clearBtn.Pressed() {
						clearBtn.Background(p.Pressed)
					} else if touchHover(c, clearBtn) {
						clearBtn.Background(p.Hover)
					}
					applyTouchPressScale(c, clearBtn, 0.92, a.agentMotionDisabled(c))
					clearBtn.Children(func() { closeIcon.standardView(c, p.Muted) })
					clearBtn.OnClick(func() {
						a.touchHapticLight(c)
						s.query = ""
						s.searchHandle.Focus(c)
					})
				}
			})
			listPadTop, listPadX, listPadBot := float32(4), float32(10), float32(14)
			rowPadX, rowRadius := float32(10), float32(8)
			if stacked {
				listPadTop, listPadX, listPadBot = 4, 8, max(float32(16), a.viewport.SafeBottom+12)
				rowPadX, rowRadius = 8, 10
			}
			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).Padding(listPadTop, listPadX, listPadBot, listPadX).Gap(2).Role(ui.RoleTabList).Label(tx.SettingsCategoriesLabel()).Children(func() {
					matches := 0
					rowMinH := m.SettingsCategoryRow
					if (inWindow && stacked) || a.useTouchUI(c) {
						rowMinH = max(rowMinH, 48)
					}

					for index, category := range settingsCategories {
						if !s.matches(category, tx) {
							continue
						}
						matches++
						if category.gapBefore && s.query == "" {
							ui.Box(c).Height(10)
						}
						title := settingsCategoryTitle(tx, category.id)
						row := ui.ButtonBase(c.Key(category.id+keySuffix)).Label(title).Role(ui.RoleTab).AccessSelected(s.selected == index && !stacked).
							MinHeight(rowMinH).Padding(6, rowPadX).Radius(rowRadius).Gap(10).AlignItems(ui.Center).Justify(ui.Start)
						if s.selected == index && (!stacked || !s.showCategories) {
							row.Background(selected)
						} else if interactive && row.Pressed() {
							row.Background(p.Pressed)
						} else if interactive && touchHover(c, row) {
							row.Background(p.Hover)
						}
						if interactive {
							applyTouchPressScale(c, row, 0.985, a.agentMotionDisabled(c))
						}
						row.Children(func() {
							settingsCategoryIcon(c, category, 22)
							label := ui.Text(c, title).FontSize(m.FontSize).TextColor(p.Text).SingleLine().Grow(1)
							if s.selected == index && (!stacked || !s.showCategories) {
								label.FontWeight(600)
							}
							if category.id == "devices" {
								targetID := a.effectiveSettingsTarget()
								dotColor := p.Muted.Alpha(.45)
								switch {
								case targetID == localServerID && (a.isDesktopPlatform() || a.hasIngressGatewayTarget()):
									switch {
									case a.server.connected:
										dotColor = p.Success
									case a.server.connecting:
										dotColor = p.Warning
									}
								case targetID != localServerID:
									if conn, ok := a.remoteConnSnapshot(targetID); ok && conn.connected {
										dotColor = p.Success
									} else if ok && conn.connecting {
										dotColor = p.Warning
									}
								}
								ui.Box(c).Size(6, 6).Radius(3).Background(dotColor).Shrink(0)
							}
							if stacked {
								forwardIcon.standardView(c, p.Muted)
							}
						})
						if interactive {
							catID := category.id
							idx := index
							row.OnClick(func() {
								a.touchHapticSelection(c)
								s.navigate(idx)
								s.showCategories = false
								a.shortcutSettingsDidNavigate()
								a.refreshActiveSettingsTargetData(false)
								if catID == "agents" {
									target := a.effectiveSettingsTarget()
									if a.hasControlBackendFor(target) {
										a.autoCheckCLIRuntimesForServerAsync(target)
									}
								}
							})
						}
					}

					if matches == 0 {
						ui.Text(c, tx.SettingsNoMatches()).FontSize(12).TextColor(p.Muted).Padding(12, 4)
					}
				})
			})
		})
		return categoryList
	}

	rootRow.Children(func() {
		if !stacked || s.showCategories {
			catEl := renderCategoryList("", true)
			if stacked && nav.animating && nav.dir < 0 {
				// Popping back to category list: parallax glide from -22% -> 0.
				catEl.Translate(-availBackW*0.22*navProgress, 0)
			}
		}
		if stacked && s.showCategories {
			if nav.animating && nav.dir < 0 && navProgress > 0.01 {
				// Faint scrim fading out as the category list settles in.
				ui.Box(c.Key("settings-pop-scrim")).Absolute().Fill().IgnoreInput(true).
					Background(ui.RGBA(0, 0, 0, 0.14*navProgress))
			}
			return
		}
		sepColor := p.Text.Alpha(.08)
		if c.Preferences().HighContrast {
			sepColor = p.Border
		}
		if !stacked {
			ui.Box(c).Width(1).FillHeight().Shrink(0).Background(sepColor)
		}
		var underlayWrap ui.Element
		hasUnderlay := stacked && s.subpage == ""
		if hasUnderlay {
			// Parallax underlay stays tucked behind detail content (ZIndex 0 < contentCol ZIndex 2)
			// during push animation and live interactive swipe-back gestures.
			underlayWrap = ui.Box(c.Key("settings-stack-underlay")).Absolute().Fill().ZIndex(0).IgnoreInput(true)
		}
		contentCol := ui.Column(c.Key("settings-content")).Grow(1).MinWidth(0).ZIndex(2).Background(contentBg)
		hasSliders := settingsCategoryHasSliders(settingsCategories[s.selected].id)
		doStackBack := func(fromGesture bool) {
			if fromGesture {
				nav.skipNextAnim = true
			}
			if s.subpage != "" {
				s.navigate(s.selected)
				a.shortcutSettingsDidNavigate()
			} else {
				s.showCategories = true
			}
			a.touchHapticLight(c)
			c.Invalidate()
		}
		var liveDragX float32
		if stacked && !s.showCategories {
			if touches := contentCol.Touches(); len(touches) > 0 {
				for _, touch := range touches {
					if touch.Phase == ui.TouchEnded && touch.StartX >= 0 && touch.StartX <= 36 {
						dx := touch.X - touch.StartX
						dy := touch.Y - touch.StartY
						absDY := max(dy, -dy)
						if dx >= compactSidebarTravel && dx > 1.5*absDY {
							doStackBack(true)
							break
						}
					}
				}
			}
			if a.useTouchUI(c) && !hasSliders {
				contentCol.Draggable(&a.settingsBackOffset, ui.DraggableOptions{
					Axis:      ui.Horizontal,
					Bounds:    &ui.Rect{W: availBackW},
					Rigid:     true,
					Snap:      ui.Nearest(ui.Point{}, ui.Point{X: availBackW}),
					Animation: a.gestureNavAnim(c),
				})
				dragX := contentCol.DragOffset().X
				liveDragX = dragX
				if !contentCol.Dragging() && a.settingsBackOffset.X >= availBackW*0.5 &&
					(!contentCol.Transitioning() || dragX >= availBackW*0.92) {
					a.settingsBackOffset = ui.Point{}
					doStackBack(true)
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
					Animation: a.gestureNavAnim(c),
				})
				edgeDragX := edgeBack.DragOffset().X
				if edgeDragX > liveDragX {
					liveDragX = edgeDragX
				}
				if !edgeBack.Dragging() && a.settingsBackOffset.X >= availBackW*0.5 &&
					(!edgeBack.Transitioning() || edgeDragX >= availBackW*0.92) {
					a.settingsBackOffset = ui.Point{}
					doStackBack(true)
				} else if edgeDragX > 0 {
					contentCol.Translate(edgeDragX, 0)
					edgeBack.Translate(-edgeDragX, 0)
				}
			}
			if !(inWindow && stacked) {
				hdrPadRight := float32(24)
				if !inWindow {
					if barR := float32(c.TitleBar().Right); barR > 0 {
						hdrPadRight = max(hdrPadRight, barR+12)
					}
				}
				header := ui.Row(c).FillWidth().Height(m.SettingsTitleRowHeight).Shrink(0).Padding(0, hdrPadRight, 0, 24).Gap(12).AlignItems(ui.Center)
				if !inWindow {
					header.DragWindow()
				}
				header.Children(func() {
					if stacked {
						settingsHeaderActionButton(c, "settings-show-categories", p, tx.SettingsCategoriesLabel()).
							OnClick(func() { s.showCategories = true })
					} else {
						history := ui.Row(c).Width(55).Height(26).AlignItems(ui.Center).Radius(7).
							Background(card).Border(1, p.Text.Alpha(.10)).Shrink(0)
						history.Children(func() {
							disableMotion := a.pillMotionDisabled(c)
							settingsHistoryButton(c, "history-back", tx.SettingsBack(), backIcon, s.position == 0, func() { s.moveHistory(-1); a.shortcutSettingsDidNavigate(); a.refreshActiveSettingsTargetData(false) }, p, disableMotion)
							ui.Box(c).Width(1).Height(12).AlignSelf(ui.Center).Background(p.Text.Alpha(.10))
							settingsHistoryButton(c, "history-forward", tx.SettingsForward(), forwardIcon, s.position+1 >= len(s.history), func() { s.moveHistory(1); a.shortcutSettingsDidNavigate(); a.refreshActiveSettingsTargetData(false) }, p, disableMotion)
						})
					}
					if s.subpage != "" {
						catID := settingsCategories[s.selected].id
						parentTitle := settingsCategoryTitle(tx, catID)
						parentSub := settingsSubpageParent(s.subpage)
						ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
							crumb := ui.ButtonBase(c.Key("settings-breadcrumb-parent-"+catID)).Label(parentTitle).
								Height(26).Padding(0, 6).Radius(6).Center().Shrink(0)
							if touchHover(c, crumb) {
								crumb.Background(p.Hover)
							}
							crumb.Children(func() {
								ui.Text(c, parentTitle).FontSize(14).TextColor(p.Muted).SingleLine().Shrink(0)
							})
							crumb.OnClick(func() { s.navigate(s.selected); a.shortcutSettingsDidNavigate() })
							forwardIcon.standardView(c, p.Muted.Alpha(.55))
							if parentSub != "" {
								midTitle := s.subpageTitle(tx, parentSub)
								mid := ui.ButtonBase(c.Key("settings-breadcrumb-sub-"+parentSub)).Label(midTitle).
									Height(26).Padding(0, 6).Radius(6).Center().Shrink(0)
								if touchHover(c, mid) {
									mid.Background(p.Hover)
								}
								mid.Children(func() {
									ui.Text(c, midTitle).FontSize(14).TextColor(p.Muted).SingleLine().Shrink(0)
								})
								mid.OnClick(func() { s.navigateSubpage(parentSub); a.shortcutSettingsDidNavigate() })
								forwardIcon.standardView(c, p.Muted.Alpha(.55))
							}
							ui.Text(c, s.pageTitle(tx)).FontSize(15).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
						})
					} else {
						ui.Text(c, s.pageTitle(tx)).FontSize(15).FontWeight(600).TextColor(p.Text).SingleLine()
					}
					ui.Box(c).Grow(1)
					if isNodeScopedSettingsPage(settingsCategories[s.selected].id, s.subpage) && len(a.settingsDeviceTargets(tx)) > 1 {
						a.renderSettingsTargetHeaderPill(c, p, tx)
					}
					if settingsCategories[s.selected].id == "general" && s.subpage == "shortcuts" {
						a.shortcutConfigurationMenu(c)
					}
				})
				headerRule := p.Text.Alpha(.065)
				if c.Preferences().HighContrast {
					headerRule = p.Border
				}
				ui.Box(c).Height(1).FillWidth().Shrink(0).Background(headerRule)
			}
			scroller := ui.Scroll(c.Key(a.effectiveSettingsTarget() + "/" + settingsCategories[s.selected].id + "/" + s.subpage)).Grow(1).MinHeight(0)
			if settingsCategories[s.selected].id == "devices" && s.subpage == "" {
				scroller.TrackScroll(&a.server.scroll)
			} else if settingsCategories[s.selected].id == "agents" {
				scroller.TrackScroll(&a.agent.binarySettingsScroll)
			} else if settingsCategories[s.selected].id == "advanced" || settingsCategories[s.selected].id == "creation" {
				scroller.TrackScroll(&a.creation.settingsScroll)
			} else {
				scroller.TrackScroll(&s.detailScroll)
			}
			bodyPadX := float32(24)
			bodyPadBot := float32(34)
			if stacked {
				bodyPadX = 16
				bodyPadBot = max(bodyPadBot, a.viewport.SafeBottom+20)
			}
			scroller.Children(func() {
				ui.Column(c).FillWidth().Padding(18, bodyPadX, bodyPadBot, bodyPadX).AlignItems(ui.Center).Children(func() {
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
					Justify(ui.Center).Padding(8, bodyPadX).Children(func() {
					bar := ui.Row(c.Key("settings-error-banner")).FillWidth().MaxWidth(680).Padding(8, 12).Radius(9).Gap(8).
						AlignItems(ui.Center).Background(card).Border(1, p.Danger.Alpha(.32)).
						Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.12))
					if !a.agentMotionDisabled(c) {
						bar.Transition(ui.ElementTransition{
							Duration:     175 * time.Millisecond,
							ExitDuration: 120 * time.Millisecond,
							Ease:         motionEaseOut,
							Enter:        &ui.Motion{Y: -10, Scale: 0.98, Opacity: 0},
							Exit:         &ui.Motion{Y: -8, Opacity: 0},
						})
					}
					bar.Children(func() {
						ui.Text(c, errText).FontSize(12).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
						dismissSz := a.touchControlSize(c, 20)
						dismiss := ui.ButtonBase(c.Key("settings-error-dismiss")).Size(dismissSz, dismissSz).Radius(7).Center().Shrink(0).
							Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
						if dismiss.Pressed() {
							dismiss.Background(p.Pressed)
						} else if touchHover(c, dismiss) {
							dismiss.Background(p.Hover)
						}
						applyTouchPressScale(c, dismiss, 0.92, a.agentMotionDisabled(c))
						dismiss.Children(func() {
							closeIcon.standardView(c, p.Danger)
						})
						dismiss.OnClick(func() {
							a.touchHapticLight(c)
							a.clearSettingsError()
							a.invalidateAllWindows()
						})
					})
				})
			}
		})
		// Apply iOS push-in parallax & live interactive swipe-back peek underlay.
		if stacked {
			pushActive := nav.animating && nav.dir > 0 && navProgress < 0.995
			dragFrac := max(float32(0), min(1, liveDragX/max(1, availBackW)))
			if pushActive {
				slideX := (1 - navProgress) * availBackW
				contentCol.Translate(slideX, 0).Shadow(-8, 0, 24, 0, ui.RGBA(0, 0, 0, 0.22*(1-navProgress*0.5)))
			} else if dragFrac > 0.002 {
				contentCol.Shadow(-8, 0, 24, 0, ui.RGBA(0, 0, 0, 0.24*(1-dragFrac*0.6)))
			}
			if hasUnderlay && (pushActive || dragFrac > 0.002) {
				underlayFrac := dragFrac
				if pushActive {
					underlayFrac = 1 - navProgress
				}
				underlayWrap.Children(func() {
					peek := renderCategoryList("-peek", false)
					peek.Fill().Translate(-availBackW*0.22*(1-underlayFrac), 0)
					ui.Box(c.Key("settings-stack-underlay-scrim")).Absolute().Fill().ZIndex(1).IgnoreInput(true).
						Background(ui.RGBA(0, 0, 0, 0.16*(1-underlayFrac)))
				})
			}
		}
	})
}

func (a *app) renderSettingsOverlays(c *ui.Context, p uiPalette) {
	a.serverConfirmation(c, p)
	a.serverUpdateOverlay(c, p)
	a.serverPairingDialog(c, p)
	a.serverP2PDiagnosticsDialog(c, p)
	a.pinPairingDialog(c, p)
	a.cloudImportDialog(c, p)
	if a.targetSupportsSSHOutbound(a.effectiveSettingsTarget()) {
		a.remoteSSHImportDialog(c, p)
	}
	if a.targetSupportsTailscale(a.effectiveSettingsTarget()) {
		a.tailnetSignInDialog(c, p)
	}
	a.codexBinaryConfirmation(c, p)
	a.antigravityBinaryConfirmation(c, p)
	a.externalCLIUninstallConfirmation(c, p)
	a.settingsResetConfirmation(c, p)
	a.renderThemeEditorDialog(c)
	a.archiveDeleteConfirmation(c, p)
	if !a.settings.inWindowOpen {
		t := c.Theme()
		a.renderOrphanWorktreeDeleteModal(c, t, p, a.agentChatTones(t, p), a.agentSurfaces(t, p), a.tx(c))
	}
	a.scheduledTasksOverlays(c, p)
}

func settingsCategoryAvailable(_ settingsCategory) bool {
	return true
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
			if category.id == "worktrees" {
				agentBranchIcon.view(c, glyph, t.Text.Mix(t.TextMuted, .28))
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
	if category.id == "worktrees" {
		agentBranchIcon.standardView(c, c.Theme().Text).Shrink(0)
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

func settingsTagBadge(c *ui.Context, p uiPalette, label string, monoFont ...string) {
	t := c.Theme()
	ui.Row(c).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Shrink(0).
		Background(p.SurfaceSubtle).Border(0.5, t.Text.Alpha(.10)).Children(func() {
		txt := ui.Text(c, label).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
		if len(monoFont) > 0 && monoFont[0] != "" {
			txt.Font(monoFont[0])
		}
	})
}

func settingsDisclosureCustomRow(c *ui.Context, key string, p uiPalette, label string, onClick func(), body func()) {
	minH := uiMetrics(false).SettingsRowHeight
	if usesTouchControls(c) {
		minH = max(minH, 48)
	}
	// Inset hover pill inside settingsCard (Padding(2, 16), Radius(13)):
	// Margin(3, -10) without FillWidth lets Column stretch expand symmetrically
	// to 6px from the card edges, keeping 3px clearance from settingsRule
	// hairlines, concentric 8px corners, and exact text/control alignment.
	row := ui.ButtonBase(c.Key(key)).Label(label).AlignSelf(ui.Stretch).MinHeight(minH-6).
		Margin(3, -10).Padding(6, 10).Radius(8).Gap(10).AlignItems(ui.Center).Justify(ui.Start)
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if touchHover(c, row) {
		row.Background(p.Hover)
	}
	applyTouchPressScale(c, row, 0.985, c.Preferences().ReduceMotion)
	row.Children(func() {
		body()
		forwardIcon.standardView(c, p.Muted)
	})
	row.OnClick(func() {
		playTouchHapticSelection(c)
		if onClick != nil {
			onClick()
		}
	})
}

func settingsDrillRow(c *ui.Context, key string, p uiPalette, title, detail, summary string, onClick func()) {
	settingsDisclosureCustomRow(c, key, p, title, onClick, func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(13).TextColor(p.Text).SingleLine().Ellipsis("…")
			if detail != "" {
				ui.Text(c, detail).FontSize(11.5).TextColor(p.Muted)
			}
		})
		if summary != "" {
			ui.Text(c, summary).FontSize(12).TextColor(p.Muted).SingleLine().Shrink(0)
		}
	})
}

func (a *app) settingsAdvancedSubpageRow(c *ui.Context, p uiPalette, card ui.Color, key, subpage, hint string) {
	tx := a.tx(c)
	settingsCardGap(c)
	settingsCard(c, card, func() {
		settingsDrillRow(c, "settings-advanced-subpage-"+key, p, tx.SettingsAdvancedOptions(), hint, "", func() {
			a.settings.navigateSubpage(subpage)
		})
	})
}

func settingsUnavailable(c *ui.Context, label string) {
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(t)
	h := workspaceControlSize(c, 26)
	padX := float32(12)
	r := float32(7)
	fontSize := float32(12)
	if usesTouchControls(c) {
		h = max(h, 38)
		padX = 14
		r = 9
		fontSize = 13.5
	}
	b := ui.ButtonBase(c).Label(label).Height(h).MinWidth(104).Padding(0, padX).Radius(r).Center().Shrink(0).
		Background(trackColor).Border(1, t.Text.Alpha(.09)).Disabled(true)
	b.Children(func() {
		ui.Text(c, label).FontSize(fontSize).SingleLine().TextColor(t.Text.Alpha(.45))
	})
}

func (a *app) settingsBody(c *ui.Context, p uiPalette, card ui.Color) {
	s := &a.settings
	catID := settingsCategories[s.selected].id
	a.renderSettingsTargetBanner(c, p, card, a.tx(c))
	resourceProtection := catID == "sessions" && a.targetSupportsResourceProtection(a.effectiveSettingsTarget())
	if resourceProtection && s.subpage == resourceProtectionSettingsPage {
		a.renderResourceProtectionSettings(c, p, card)
		return
	}
	switch catID {
	case "general":
		a.generalSettings(c, p, card)
	case "appearance":
		a.appearanceSettings(c, p, card)
	case "agents":
		a.agentsSettings(c, p, card)
	case "sessions":
		a.sessionsSettings(c, p, card)
	case "scheduled_tasks":
		a.scheduledTasksSettings(c, p, card)
	case "tools":
		a.toolsSettings(c, p, card)
	case "devices":
		a.devicesSettings(c, p, card)
	case "advanced":
		a.advancedSettings(c, p, card)
	}
}

func settingsSubpageParent(subpage string) string {
	switch subpage {
	case "working", "blocked", "error", "done":
		return "notifications"
	default:
		return ""
	}
}

func settingsSubpageDepth(subpage string) int {
	if subpage == "" {
		return 0
	}
	if settingsSubpageParent(subpage) != "" {
		return 2
	}
	return 1
}

func (s *settingsState) navigateUp() {
	if s.subpage == "" {
		s.showCategories = true
		return
	}
	if parent := settingsSubpageParent(s.subpage); parent != "" {
		s.navigateSubpage(parent)
		return
	}
	s.navigate(s.selected)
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
	return s.subpageTitle(tx, s.subpage)
}

func (s *settingsState) subpageTitle(tx locales.Messages, subpage string) string {
	switch subpage {
	case "":
		return settingsCategoryTitle(tx, settingsCategories[s.selected].id)
	case "notifications":
		return tx.CatNotifications()
	case "working", "blocked", "error", "done":
		return notifStatusTitle(tx, subpage)
	case "shortcuts":
		return tx.CatShortcuts()
	case "updates":
		return tx.UpdatesHeading()
	case "general_advanced", "appearance_advanced", "agents_advanced", "sessions_advanced", "network_advanced", "system_advanced":
		return tx.SettingsAdvancedOptions()
	case "agent_codex":
		return tx.CodexBinTitle()
	case "agent_claude":
		return tx.ClaudeBinTitle()
	case "agent_antigravity":
		return tx.AgyBinTitle()
	case "agent_profiles":
		return tx.SchedProfilesBuiltInHeading()
	case "archive":
		return tx.CatArchive()
	case "import_history":
		return tx.HistoryImportHeading()
	case "worktrees":
		return tx.CatWorktrees()
	case "plugin_ryugi":
		return "Ryugi"
	case "plugin_translation":
		return tx.ExtTransName()
	case "mobile_devices":
		return tx.DevSettingsHeading()
	case "terminal":
		return tx.CatTerminal()
	case "shared_desktop":
		return tx.RemoteDesktopTitle()
	case "paired_devices":
		return tx.ServerPairedDevices()
	case "tabs":
		return tx.SubpageTabsTitle()
	case "panes":
		return tx.SubpagePanesTitle()
	case "typography":
		return tx.SubpageTypographyTitle()
	case "creative_workshop":
		return tx.CreationSubpageWorkshop()
	case resourceProtectionSettingsPage:
		return tx.ResourceProtectionSettingsTitle()
	default:
		return strings.ToUpper(subpage[:1]) + subpage[1:]
	}
}
