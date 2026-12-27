package settings

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

const SidebarWidth float32 = 212

type Category struct {
	ID        string
	GapBefore bool
}

var Categories = []Category{
	{ID: "general", GapBefore: false},
	{ID: "appearance", GapBefore: false},
	{ID: "bots", GapBefore: true},
	{ID: "agents", GapBefore: false},
	{ID: "sessions", GapBefore: false},
	{ID: "scheduled_tasks", GapBefore: false},
	{ID: "tools", GapBefore: false},
	{ID: "devices", GapBefore: true},
	{ID: "advanced", GapBefore: false},
}

func CategoryIndex(id string) int {
	for i, category := range Categories {
		if category.ID == id {
			return i
		}
	}
	return 0
}

func categoryTitle(tx locales.Messages, id string) string {
	switch id {
	case "devices":
		return tx.CatDevices()
	case "general":
		return tx.CatGeneral()
	case "bots":
		return tx.CatBots()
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

func categoryKeywords(tx locales.Messages, id string) string {
	switch id {
	case "devices":
		return tx.SearchKeywordsDevices()
	case "general":
		return tx.SearchKeywordsGeneral()
	case "bots":
		return tx.SearchKeywordsBots()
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

// categoryAvailable reports whether Settings has a category here. The scheduled
// tasks have a page of their own in the main window, except on a phone.
func (s *Controller) categoryAvailable(category Category) bool {
	return category.ID != "scheduled_tasks" || s.schedulesInSettings()
}

func categoryIcon(c *ui.Context, category Category, size float32) {
	if size <= 24 {
		t := c.Theme()
		glyph := size * .68
		ui.Box(c).Size(size, size).Radius(6).Shrink(0).Center().
			Background(t.Text.Alpha(.055)).Border(.5, t.Text.Alpha(.085)).Children(func() {
			ui.Image(c, kit.KubaiIcon(category.ID)).Size(glyph, glyph)
		})
		return
	}
	ui.Image(c, kit.KubaiIcon(category.ID)).Size(size, size).Shrink(0)
}

// isNodeScopedPage reports whether the active settings page configures
// node-scoped backend/device state rather than purely local client preferences.
func (s *Controller) isNodeScopedPage(catID, subpage string) bool {
	switch catID {
	case "agents", "scheduled_tasks", "tools", "advanced":
		return true
	case "general":
		// A phone lists its own permissions, so it offers no computer to pick:
		// its "local" target is the computer it is connected to.
		return subpage == "permissions" && s.host.PlatformDesktop()
	case "bots":
		return oneComputersPage(subpage)
	case "sessions":
		return subpage == ResourceProtectionPage || subpage == "import_history" || subpage == "worktrees" || subpage == "archive"
	default:
		return false
	}
}

func subpageParent(subpage string) string {
	switch subpage {
	case "working", "blocked", "error", "done":
		return "notifications"
	}
	// A device's own pages sit under its page: device:{id}/sharing.
	if strings.HasPrefix(subpage, devicePagePrefix) {
		if i := strings.Index(subpage, "/"); i > 0 {
			return subpage[:i]
		}
	}
	return ""
}

// devicePagePrefix starts the Devices subpages of one device
// (internal/ui/devices DevicePageSubpage).
const devicePagePrefix = "device:"

func subpageDepth(subpage string) int {
	if subpage == "" {
		return 0
	}
	if subpageParent(subpage) != "" {
		return 2
	}
	return 1
}

type NavState struct {
	Selected        int
	Position        int
	Subpage         string
	Query           string
	Hostname        string
	History         []int
	HistorySubpages []string
	// HistoryTargets is the device each history page belongs to: empty for
	// this device's, a server ID for a page opened from another device's
	// page.
	HistoryTargets []string
	SearchHandle   ui.Handle
	ListScroll     ui.ScrollState
	ShowCategories bool
	WasStacked     bool
	Unavailable    bool
	// scrolls is how far down each page is.
	scrolls map[pageRef]*ui.ScrollState
	// swipedBack is set once a swipe has taken the page away; the next
	// frame goes back.
	swipedBack bool
	// peeking is set while the page Back goes to is drawn beneath the
	// current one. What a page does when the user comes to it waits for
	// the page itself.
	peeking bool
}

// pageRef names a page of Settings: the list of settings, or a category or
// one of its subpages, for a device as setSettingsTarget takes it.
type pageRef struct {
	list    bool
	index   int
	subpage string
	target  string
}

type WindowState struct {
	InWindowOpen      bool
	OnFullScreenSpace bool
	ThemeStripMode    string // "", "light", or "dark"
}

// ScopeState is whose settings the current page shows: empty for this
// device's, or the server ID of the device whose page opened it.
type ScopeState struct {
	TargetServerID string
}

type ResetConfirmState struct {
	Open       bool
	Target     string
	Cancel     ui.Handle
	DoneUntil  time.Time
	DoneTarget string
}

type ArchiveRestorePrompt struct {
	Open      bool
	ParentID  string
	FamilyIDs []string
}

type ArchiveFilterState struct {
	Query      string
	Selected   map[string]bool
	DeleteOpen bool
	DeleteIDs  []string
	Restore    ArchiveRestorePrompt
}

type StackNavState struct {
	primed       bool
	lastDepth    int
	dir          int // +1 push (slide in from right), -1 pop (slide out to right)
	animating    bool
	skipNextAnim bool
}

// Controller owns the Settings shell state and renders core settings views
// through a Host port.
type Controller struct {
	host                   Host
	Nav                    NavState
	Window                 WindowState
	Scope                  ScopeState
	ResetConfirm           ResetConfirmState
	ArchiveFilter          ArchiveFilterState
	ArchiveCache           ArchiveCacheState
	HistoryImport          HistoryImportState
	HistoryImportsByServer map[string]*HistoryImportState
	ResourceProtection     ResourceProtectionState
	Worktrees              WorktreesUIState
	TerminalCursorSeg      int
	ThemeEditor            ThemeEditorState
	Profiles               ExecutionProfilesState
	SchedTasks             ScheduledTasksState
	Bots                   BotsSettingsState
	CLIRuntimes            CLIRuntimesUIState
	AgentRuntimeRestart    map[string]*agentRuntimeRestartUIState
	PiProviders            map[string]*PiProviderUIState
	CodexAuth              CodexAuthUIState
	CodexHooks             map[string]*agentchat.HooksTargetState
	AIProviders            AIProvidersUIState
	RemoteDevices          map[string]*RemoteDeviceSettingsState
	DefaultOpener          DefaultOpenerState
	searchIndex            map[string]string
	fonts                  fontsState
	listFonts              func(done func([]ui.FontFamily))
}

func New(host Host) *Controller {
	s := &Controller{
		host: host,
		Nav: NavState{
			Selected:        0,
			History:         []int{0},
			HistorySubpages: []string{""},
			HistoryTargets:  []string{""},
			Hostname:        "kong",
		},
		ArchiveFilter: ArchiveFilterState{
			Selected: map[string]bool{},
		},
		HistoryImportsByServer: map[string]*HistoryImportState{},
		RemoteDevices:          map[string]*RemoteDeviceSettingsState{},
		CodexAuth: CodexAuthUIState{
			Busy: make(map[string]bool),
			Err:  make(map[string]string),
		},
	}
	s.listFonts = s.systemFonts
	return s
}

func (s *Controller) ClearTransientDialogs() {
	s.Bots.Keys = botKeysState{}
	s.ArchiveFilter.Query = ""
	s.ArchiveFilter.Selected = map[string]bool{}
	s.ArchiveFilter.DeleteOpen = false
	s.ArchiveFilter.DeleteIDs = nil
	s.ArchiveCache.Valid = false
	s.ResetConfirm.Open = false
	s.ResetConfirm.Target = ""
	s.Profiles.ClosePicker()
	if s.schedulesInSettings() {
		s.SchedTasks.clearTransient()
	}
	s.CLIRuntimes.CodexConfirmOpen = false
	s.CLIRuntimes.AgyConfirmOpen = false
	s.CLIRuntimes.ExtConfirmOpen = false
	s.CLIRuntimes.ExtConfirmDriver = ""
	s.AIProviders.ClearTransient()
}

func (s *Controller) InvalidateArchiveCache() {
	s.ArchiveCache.Valid = false
}

func (s *Controller) SyncHydratedWorktreeDraft(target string, cp agentproto.WorktreeSettings) {
	if s.Worktrees.Draft.TargetServerID == "" || s.Worktrees.Draft.TargetServerID == target {
		s.Worktrees.Hydrated = true
		s.Worktrees.Draft.DirDraft = cp.WorktreesDirectory
		s.Worktrees.Draft.DirInited = true
		s.Worktrees.Draft.PrefixDraft = cp.BranchNamePrefix
		s.Worktrees.Draft.PrefixInited = true
		s.Worktrees.Draft.InstrDraft = cp.BranchNameInstructions
		s.Worktrees.Draft.InstrInited = true
	}
}

// Navigate opens one of this device's categories.
func (s *Controller) Navigate(index int) {
	s.navigateTo(index, "", "")
}

// navigateTo pushes a page onto the history. target is the device whose
// settings it shows, as setSettingsTarget takes it.
func (s *Controller) navigateTo(index int, subpage, target string) {
	if index < 0 || index >= len(Categories) || !s.categoryAvailable(Categories[index]) {
		return
	}
	target = strings.TrimSpace(target)
	if index == s.Nav.Selected && subpage == s.Nav.Subpage && target == s.Scope.TargetServerID {
		return
	}
	s.SchedTasks.EditorUI.WaitingFor = ""
	if to := (pageRef{index: index, subpage: subpage, target: target}); !s.leadsHere(to) {
		delete(s.Nav.scrolls, to) // opened anew, from its top
	}
	next := s.Nav.Position + 1
	s.Nav.History = append(s.Nav.History[:next], index)
	s.Nav.HistorySubpages = append(s.Nav.HistorySubpages[:next], subpage)
	s.Nav.HistoryTargets = append(s.historyTargets(next), target)
	s.Nav.Position = next
	s.Nav.Selected = index
	s.Nav.Subpage = subpage
	s.setSettingsTarget(target)
}

// historyTargets is the history's targets up to n, padded for histories
// built without them.
func (s *Controller) historyTargets(n int) []string {
	t := s.Nav.HistoryTargets
	if len(t) > n {
		return t[:n]
	}
	for len(t) < n {
		t = append(t, "")
	}
	return t
}

func (s *Controller) moveHistory(delta int) {
	next := s.Nav.Position + delta
	if next < 0 || next >= len(s.Nav.History) {
		return
	}
	s.SchedTasks.EditorUI.WaitingFor = ""
	s.Nav.Position = next
	s.Nav.Selected = s.Nav.History[next]
	s.Nav.Subpage = s.Nav.HistorySubpages[next]
	s.Nav.Query = ""
	s.setSettingsTarget(s.historyTargets(next + 1)[next])
}

func (s *Controller) navigateUp() {
	s.SchedTasks.EditorUI.WaitingFor = ""
	up := s.pageAbove()
	if up.list {
		s.Nav.ShowCategories = true
		return
	}
	left := s.Scope.TargetServerID
	s.navigateTo(up.index, up.subpage, up.target)
	if up.target != left {
		s.RefreshActiveSettingsTargetData(false)
	}
}

func (s *Controller) currentPage() pageRef {
	return pageRef{index: s.Nav.Selected, subpage: s.Nav.Subpage, target: s.Scope.TargetServerID}
}

// pageAbove is where Back goes from the current page.
func (s *Controller) pageAbove() pageRef {
	if s.Nav.Subpage != "" {
		return pageRef{index: s.Nav.Selected, subpage: subpageParent(s.Nav.Subpage), target: s.Scope.TargetServerID}
	}
	if target, ok := s.pathDevice(); ok {
		// Up from a device path's category is that device's page.
		return pageRef{index: CategoryIndex("devices"), subpage: devicePagePrefix + kit.NormalizeServerID(target)}
	}
	return pageRef{list: true}
}

// leadsHere reports whether the path to the current page goes through to.
func (s *Controller) leadsHere(to pageRef) bool {
	return to == s.pageAbove() ||
		to.index == s.Nav.Selected && to.target == s.Scope.TargetServerID && to.subpage == "" && s.Nav.Subpage != ""
}

// pageDepth is how many steps the current page is from the list of
// settings.
func (s *Controller) pageDepth() int {
	if s.Nav.ShowCategories {
		return 0
	}
	depth := 1 + subpageDepth(s.Nav.Subpage)
	if _, ok := s.pathDevice(); ok {
		depth += 2 // Devices and the device's page
	}
	return depth
}

// PageScroll is how far down the current page is. Each page keeps its own
// place, so going back shows the page as it was left.
func (s *Controller) PageScroll() *ui.ScrollState {
	page := s.currentPage()
	if page.subpage == "" {
		if own := s.host.CategoryScrollState(Categories[page.index].ID); own != nil {
			return own
		}
	}
	st := s.Nav.scrolls[page]
	if st == nil {
		if s.Nav.scrolls == nil {
			s.Nav.scrolls = map[pageRef]*ui.ScrollState{}
		}
		st = &ui.ScrollState{}
		s.Nav.scrolls[page] = st
	}
	return st
}

// NavigateSubpage opens a page of the current category, for the same
// device.
func (s *Controller) NavigateSubpage(page string) {
	if s.Nav.Subpage == page {
		return
	}
	s.navigateTo(s.Nav.Selected, page, s.Scope.TargetServerID)
}

func (s *Controller) indexedCategorySearchText(catID string) string {
	if s.searchIndex == nil {
		locs := prefs.SupportedCatalogLocales()
		m := make(map[string]string, len(Categories)+4)
		buildFor := func(id string) string {
			var b strings.Builder
			b.WriteString(id)
			for _, loc := range locs {
				ltx := locales.In(loc)
				b.WriteByte(' ')
				b.WriteString(categoryTitle(ltx, id))
				b.WriteByte(' ')
				b.WriteString(categoryKeywords(ltx, id))
			}
			return strings.ToLower(b.String())
		}
		for _, c := range Categories {
			m[c.ID] = buildFor(c.ID)
		}
		s.searchIndex = m
	}
	return s.searchIndex[catID]
}

func (s *Controller) Matches(category Category, tx locales.Messages) bool {
	if !s.categoryAvailable(category) {
		return false
	}
	q := strings.ToLower(strings.TrimSpace(s.Nav.Query))
	if q == "" {
		return true
	}
	if idx := s.indexedCategorySearchText(category.ID); idx != "" && strings.Contains(idx, q) {
		return true
	}
	return strings.Contains(strings.ToLower(categoryTitle(tx, category.ID)), q) ||
		strings.Contains(strings.ToLower(categoryKeywords(tx, category.ID)), q)
}

func (s *Controller) pageTitle(tx locales.Messages) string {
	return s.subpageTitle(tx, s.Nav.Subpage)
}

func (s *Controller) subpageTitle(tx locales.Messages, subpage string) string {
	switch subpage {
	case "":
		return categoryTitle(tx, Categories[s.Nav.Selected].ID)
	case "notifications":
		return tx.CatNotifications()
	case "permissions":
		return tx.PermTitle()
	case "default_opener":
		return tx.DefaultOpenerTitle()
	case "working", "blocked", "error", "done":
		return notifStatusTitle(tx, subpage)
	case "shortcuts":
		return tx.CatShortcuts()
	case "updates":
		return tx.UpdatesHeading()
	case "network":
		return tx.DevicesNetworkTitle()
	case "general_advanced", "appearance_advanced", "agents_advanced", "sessions_advanced", "system_advanced":
		return tx.SettingsAdvancedOptions()
	case "agent_codex":
		return tx.CodexBinTitle()
	case "agent_claude":
		return tx.ClaudeBinTitle()
	case "agent_antigravity":
		return tx.AgyBinTitle()
	case "agent_pi":
		return tx.PiBinTitle()
	case "agent_opencode", "agent_grok", "agent_cursor", "agent_kimi":
		return kit.ExternalCLIRuntimeName(tx, strings.TrimPrefix(subpage, agentPagePrefix))
	case "agent_profiles":
		return tx.SchedProfilesBuiltInHeading()
	case "agent_ai_providers":
		return tx.AiProvidersTitle()
	case "agent_systemone":
		return tx.SystemOneTitle()
	case botsComputerPage, botsInboxPage, botsScreenPage, botsAttentionPage:
		// The page is one computer's: its name says whose.
		return s.SettingsTargetLabel(tx, s.EffectiveSettingsTarget())
	case "archive":
		return tx.CatArchive()
	case "import_history":
		return tx.HistoryImportHeading()
	case "worktrees":
		return tx.CatWorktrees()
	case "translation":
		return tx.ExtTransName()
	case "mobile_devices":
		return tx.DevSettingsHeading()
	case "terminal":
		return tx.CatTerminal()
	case "shared_desktop":
		return tx.RemoteDesktopTitle()
	case "creative_workshop":
		return tx.CreationSubpageWorkshop()
	case ResourceProtectionPage:
		return tx.ResourceProtectionSettingsTitle()
	default:
		if strings.HasPrefix(subpage, devicePagePrefix) {
			return s.host.DevicesPageTitle(tx, subpage)
		}
		return strings.ToUpper(subpage[:1]) + subpage[1:]
	}
}

func (s *Controller) RenderView(c *ui.Context) {
	t, p, m := s.host.ApplyTheme(c)
	_, content, _, _, _, _, _, _ := kit.AppSettingsSurfaces(t.Dark, p)
	c.Root().Background(content).Radius(m.WindowRadius)
	s.renderContent(c, p, m, false, false, pageSwipe{})
	s.renderOverlays(c, p)
	s.host.RenderStandaloneChromeOverlays(c, t, p)
}

func (s *Controller) renderContent(c *ui.Context, p kit.Palette, m kit.UIMetrics, inWindow, stacked bool, swipe pageSwipe) {
	tx := s.host.Tx(c)
	sidebar, contentBg, card, search, selected, _, _, _ := kit.AppSettingsSurfaces(c.Theme().Dark, p)
	c.OnShortcut(ui.Cmd, ui.KeyF, func() { s.Nav.SearchHandle.Focus(c) })
	if !inWindow {
		s.host.RegisterShortcuts(c)
	}
	c.OnShortcut(ui.Alt, ui.KeyLeft, func() {
		s.moveHistory(-1)
		s.host.ShortcutSettingsDidNavigate()
		s.RefreshActiveSettingsTargetData(false)
	})
	c.OnShortcut(ui.Alt, ui.KeyRight, func() {
		s.moveHistory(1)
		s.host.ShortcutSettingsDidNavigate()
		s.RefreshActiveSettingsTargetData(false)
	})

	rootRow := ui.Row(c.Key("settings-content-row")).Fill().AlignItems(ui.Stretch)
	if stacked {
		rootRow.Clip()
	}
	availBackW := max(float32(280), s.host.Viewport().UsableW)
	if swipe.width > 0 {
		availBackW = swipe.width
	}
	nav, navProgress := s.computeStackNav(c, rootRow, stacked)
	sc := &navRenderCtx{
		p: p, m: m, tx: tx, s: s, nav: nav,
		sidebar: sidebar, contentBg: contentBg, card: card, search: search, selected: selected,
		availBackW: availBackW, navProgress: navProgress, swipeX: swipe.x,
		inWindow: inWindow, stacked: stacked,
	}

	if stacked {
		kit.ResetPhoneModalUnderlayProgress(c)
	}
	rootRow.Children(func() {
		if !stacked || s.Nav.ShowCategories {
			catEl := s.renderCategorySidebar(c, sc, "", true)
			if stacked && nav.animating && nav.dir < 0 {
				catEl.Cache().Translate(-availBackW*0.22*navProgress, 0)
			}
		}
		if stacked && s.Nav.ShowCategories {
			if nav.animating && nav.dir < 0 && navProgress > 0.01 {
				ui.Box(c.Key("settings-pop-scrim")).Absolute().Fill().IgnoreInput(true).
					Background(ui.RGBA(0, 0, 0, 0.14*navProgress))
			}
			return
		}
		if !stacked {
			sepColor := p.Text.Alpha(.08)
			if c.Preferences().HighContrast {
				sepColor = p.Border
			}
			ui.Box(c).Width(1).FillHeight().Shrink(0).Background(sepColor)
		}
		var underlay ui.Element
		if stacked {
			underlay = ui.Column(c.Key("settings-stack-underlay")).Absolute().Fill().ZIndex(0).IgnoreInput(true)
		}
		s.renderDetailColumn(c, sc, underlay)
	})
	if stacked {
		kit.ApplyCupertinoUnderlayTransform(c, rootRow, kit.MaxPhoneModalUnderlayProgress(c))
	}
}

func (s *Controller) renderOverlays(c *ui.Context, p kit.Palette) {
	s.host.RenderSettingsOverlaysExtra(c, p, s.Window.InWindowOpen)
	s.codexBinaryConfirmation(c, p)
	s.antigravityBinaryConfirmation(c, p)
	s.externalCLIUninstallConfirmation(c, p)
	s.renderThemeEditorDialog(c)
	if s.schedulesInSettings() {
		s.scheduledTasksOverlays(c, p)
	}
	s.resetConfirmation(c, p)
	s.archiveDeleteConfirmation(c, p)
	s.archiveRestoreConfirmation(c, p)
	s.importMemoryDialog(c, p)
}

func (s *Controller) RenderAdvancedSubpageRow(c *ui.Context, p kit.Palette, card ui.Color, key, subpage, hint string) {
	tx := s.host.Tx(c)
	kit.SettingsCardGap(c)
	kit.SettingsCard(c, card, func() {
		kit.SettingsDrillRow(c, "settings-advanced-subpage-"+key, p, tx.SettingsAdvancedOptions(), hint, "", func() {
			s.NavigateSubpage(subpage)
		})
	})
}

func (s *Controller) RenderBody(c *ui.Context, p kit.Palette, card ui.Color) {
	catID := Categories[s.Nav.Selected].ID
	resourceProtection := catID == "sessions" && s.host.TargetSupportsResourceProtection(s.EffectiveSettingsTarget())
	if resourceProtection && s.Nav.Subpage == ResourceProtectionPage {
		s.renderResourceProtectionSettings(c, p, card)
		return
	}
	switch catID {
	case "general":
		s.generalSettings(c, p, card)
	case "appearance":
		s.appearanceSettings(c, p, card)
	case "bots":
		s.botsSettings(c, p, card)
	case "agents":
		s.agentsSettings(c, p, card)
	case "sessions":
		s.sessionsSettings(c, p, card)
	case "scheduled_tasks":
		s.scheduledTasksSettings(c, p, card)
	case "tools":
		s.toolsSettings(c, p, card)
	case "devices":
		s.host.RenderDevicesCategory(c, p, card)
	case "advanced":
		s.advancedSettings(c, p, card)
	}
}
