package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
	"runtime"
	"strings"
	"time"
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
	resetConfirm    settingsResetConfirmState
	archiveFilter   settingsArchiveFilterState
	archiveCache    archiveSettingsCacheState
	// onFullScreenSpace tells that the settings window was created on the
	// main window's full-screen Space.
	onFullScreenSpace  bool
	inWindowOpen       bool
	showCategories     bool
	wasStacked         bool
	profiles           executionProfilesSettingsState
	schedTasks         scheduledTasksSettingsState
	resourceProtection resourceProtectionSettingsState
	themeStripMode     string // "", "light", or "dark"
	// Target device scope for Settings ("local" or "<hostID>").
	targetServerID       string
	headerTargetMenuOpen bool
	remoteDevices        map[string]*remoteDeviceSettingsState
}

type settingsResetConfirmState struct {
	// resetConfirmOpen asks before every setting returns to its default, and
	// resetDoneUntil keeps the "back to defaults" note up for a moment.
	resetConfirmOpen   bool
	resetConfirmTarget string
	resetConfirmCancel ui.Handle
	resetDoneUntil     time.Time
	resetDoneTarget    string
}

type settingsArchiveFilterState struct {
	// archiveQuery filters archived threads by title, project, or ID. The
	// selection only holds threads visible under that query, so batch actions
	// always match what the page shows.
	archiveQuery      string
	archiveSelected   map[string]bool
	archiveDeleteOpen bool
	archiveDeleteIDs  []string
}

func newSettingsState() settingsState {
	return settingsState{
		selected:        0,
		history:         []int{0},
		historySubpages: []string{""},
		hostname:        "kong",
		archiveFilter: settingsArchiveFilterState{
			archiveSelected: map[string]bool{},
		},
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
	for _, loc := range prefs.SupportedCatalogLocales() {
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
	a.syncWindowFullScreenSpace(a.winLifecycle.settingsWin)
}

// syncWindowFullScreenSpace lets an independent window (Settings, an
// extension action) join the main window's full-screen Space as an ordinary
// window while it is in full screen, instead of being taken full screen with
// it. It also drops that behavior again once the main window leaves full
// screen, so the window goes back to its own Space.
func (a *app) syncWindowFullScreenSpace(w *mygo.Window) {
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
		{ID: "screensaver", Label: m.MenuScreensaver(), Checked: a.subsystems.screensaver.open, Accelerator: a.shortcutMenuAccelerator("client.screensaver"), Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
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

func (a *app) settingsView(c *ui.Context) {
	t, p, m := a.applyTheme(c)
	_, content, _, _, _, _, _, _ := kit.AppSettingsSurfaces(t.Dark, p)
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

type inWindowSettingsHeaderOpts struct {
	p          kit.Palette
	tx         locales.Messages
	vp         kit.ViewportProfile
	panelW     float32
	stacked    bool
	phoneStack bool
}

func (a *app) bindInWindowSettingsSwipeDismiss(c *ui.Context, backdrop, panel ui.Element, opts inWindowSettingsHeaderOpts) bool {
	s := &a.settings
	if !opts.stacked || !s.showCategories || !a.useTouchUI(c) {
		if !opts.stacked || !a.useTouchUI(c) {
			a.compactNavB.settingsBackOffset = ui.Point{}
		}
		return false
	}
	swipeW := max(float32(280), opts.vp.UsableW)
	if !opts.phoneStack && opts.panelW > 0 {
		swipeW = opts.panelW
	}
	panel.Draggable(&a.compactNavB.settingsBackOffset, ui.DraggableOptions{
		Axis:      ui.Horizontal,
		Bounds:    &ui.Rect{W: swipeW},
		Rigid:     true,
		Snap:      ui.Nearest(ui.Point{}, ui.Point{X: swipeW}),
		Animation: a.gestureNavAnim(c),
	})
	dragX := panel.DragOffset().X
	if !panel.Dragging() && a.compactNavB.settingsBackOffset.X >= swipeW*0.5 &&
		(!panel.Transitioning() || dragX >= swipeW*0.92) {
		a.compactNavB.settingsBackOffset = ui.Point{}
		s.inWindowOpen = false
		a.cancelShortcutRecording()
		a.markVisibleActiveSessionRead()
		backdrop.Background(ui.RGBA(0, 0, 0, 0)).Transition(ui.ElementTransition{Duration: -1})
		panel.Opacity(0).Transition(ui.ElementTransition{Duration: -1})
		a.touchHapticLight(c)
		c.Invalidate()
		return true
	}
	if dragX > 0.5 {
		scrimMax := float32(0.48)
		if opts.phoneStack {
			scrimMax = 0.36
		}
		backdrop.Background(ui.RGBA(0, 0, 0, scrimMax*max(0, 1-dragX/max(1, swipeW))))
		panel.Shadow(-8, 0, 26, 0, ui.RGBA(0, 0, 0, 0.24))
	}
	return false
}

func (a *app) renderInWindowSettingsHeader(c *ui.Context, col ui.Element, opts inWindowSettingsHeaderOpts) {
	s := &a.settings
	p, tx := opts.p, opts.tx
	headerH := a.touchControlSize(c, 44)
	if opts.phoneStack {
		headerH = max(headerH, 54)
	} else if a.useTouchUI(c) {
		headerH = max(headerH, 52)
	}
	hdrPadL, hdrPadR := float32(16), float32(16)
	if opts.stacked && !s.showCategories {
		hdrPadL = 10
	}
	hdr := ui.Row(c.Key("settings-in-window-hdr")).FillWidth().Height(headerH).Shrink(0).
		Padding(0, hdrPadR, 0, hdrPadL).AlignItems(ui.Center).Gap(8)
	if opts.stacked && !s.showCategories && a.useTouchUI(c) && settingsCategoryHasSliders(settingsCategories[s.selected].id) {
		hdrDragSt := ui.Local(c.Root(), "settings-hdr-back-drag", func() ui.Point { return ui.Point{} })
		swipeW := max(float32(280), opts.vp.UsableW)
		if !opts.phoneStack && opts.panelW > 0 {
			swipeW = opts.panelW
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
		if opts.stacked && !s.showCategories {
			backLabel := tx.SettingsTitle()
			if parentSub := settingsSubpageParent(s.subpage); parentSub != "" {
				backLabel = s.subpageTitle(tx, parentSub)
			} else if s.subpage != "" {
				backLabel = settingsCategoryTitle(tx, settingsCategories[s.selected].id)
			}
			backBtn := ui.ButtonBase(c.Key("settings-stack-back")).
				MinHeight(a.touchControlSize(c, 36)).AlignItems(ui.Center).Shrink(0).Label(tx.NavBack())
			kit.ApplyTouchPressScale(c, backBtn, 0.94, a.agentMotionDisabled(c))
			backBtn.Children(func() {
				pill := ui.Row(c).Height(32).Padding(0, 10, 0, 6).Radius(16).Gap(4).AlignItems(ui.Center)
				if backBtn.Pressed() {
					pill.Background(p.Pressed)
				} else if kit.TouchHover(c, backBtn) {
					pill.Background(p.Hover)
				}
				pill.Children(func() {
					kit.NavBackIcon.StandardView(c, p.Accent)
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
		if opts.stacked && !s.showCategories {
			titleText = s.pageTitle(tx)
		}
		if opts.stacked && !s.showCategories {
			titleBtn := ui.ButtonBase(c.Key("settings-stack-title-top")).Grow(1).MinWidth(0).Height(headerH).
				Center().TabStop(false).FocusRing(false).Label(titleText)
			kit.ApplyTouchPressScale(c, titleBtn, 0.97, a.agentMotionDisabled(c))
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
					target = &a.agent.binCodex.binarySettingsScroll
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
		if opts.stacked && !s.showCategories && isNodeScopedSettingsPage(settingsCategories[s.selected].id, s.subpage) && len(a.settingsDeviceTargets(tx)) > 1 {
			a.renderSettingsTargetHeaderPill(c, p, tx)
		} else {
			kit.SettingsHeaderActionButton(c, "settings-done", p, tx.SettingsDone()).OnClick(func() {
				s.inWindowOpen = false
				a.cancelShortcutRecording()
				a.markVisibleActiveSessionRead()
			})
		}
	})
}

func (a *app) renderInWindowSettings(c *ui.Context, p kit.Palette) {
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
	m := kit.Metrics(a.density == 1)
	_, content, _, _, _, _, _, _ := kit.AppSettingsSurfaces(c.Theme().Dark, p)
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
		hdrOpts := inWindowSettingsHeaderOpts{p: p, tx: tx, vp: vp, panelW: panelW, stacked: stacked, phoneStack: phoneStack}
		if a.bindInWindowSettingsSwipeDismiss(c, backdrop, panel, hdrOpts) {
			return
		}
		panel.Children(func() {
			col := ui.Column(c).Fill()
			if phoneStack {
				col.Padding(vp.SafeTop, vp.SafeRight, 0, vp.SafeLeft)
			}
			col.Children(func() {
				a.renderInWindowSettingsHeader(c, col, hdrOpts)
				ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(p.Border)
				ui.Column(c).Grow(1).MinHeight(0).Children(func() {
					a.renderSettingsContent(c, p, m, true, stacked)
				})
			})
		})
	})
	if dialog.Dismissed() {
		a.cancelShortcutRecording()
		a.markVisibleActiveSessionRead()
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
