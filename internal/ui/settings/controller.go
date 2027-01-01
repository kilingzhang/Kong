package settings

import (
	"strings"
	"time"

	"github.com/egoist/mygo/style"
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

func categoryIcon(category Category, size float32) {
	if size <= 24 {
		glyph := size * .68
		ui.Box().Style(style.Width(size), style.Height(size), style.Radius(6), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center), style.Background(style.Palette.
			Text.Alpha(.055)), style.BorderWidth(.5), style.BorderColor(style.Palette.
			Text.Alpha(.085))).Children(func() {
			ui.Image(kit.KubaiIcon(category.ID)).Style(style.Width(glyph), style.Height(glyph))
		})
		return
	}
	ui.Image(kit.KubaiIcon(category.ID)).Style(style.Width(size), style.Height(size), style.NoShrink(true))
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
	ListScroll     ui.ScrollState
	ShowCategories bool
	// scrolls is how far down each page is.
	scrolls map[pageRef]*ui.ScrollState
}

// pageRef names a page of Settings: the list of settings, or a category or
// one of its subpages, for a device as setSettingsTarget takes it.
type pageRef struct {
	list    bool
	index   int
	subpage string
	target  string
}

func (at pageRef) category() string { return Categories[at.index].ID }

type WindowState struct {
	InWindowOpen      bool
	OnFullScreenSpace bool
	ThemeStripMode    string // "", "light", or "dark"
	// MoreThemes tells that a phone shows all themes below its cards.
	MoreThemes bool
}

// ScopeState is whose settings the current page shows: empty for this
// device's, or the server ID of the device whose page opened it.
type ScopeState struct {
	TargetServerID string
}

type ResetConfirmState struct {
	Open       bool
	Target     string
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
	Selected   threadPicks
	DeleteOpen bool
	DeleteIDs  []string
	Restore    ArchiveRestorePrompt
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
	archived               *archiveLists
	archiveChanges         uint64
	HistoryImport          HistoryImportState
	HistoryImportsByServer map[string]*HistoryImportState
	ResourceProtection     ResourceProtectionState
	Worktrees              WorktreesUIState
	ThemeEditor            ThemeEditorState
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
	reveal                 revealSample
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
	s.ArchiveFilter.Selected = nil
	s.ArchiveFilter.DeleteOpen = false
	s.ArchiveFilter.DeleteIDs = nil
	s.ResetConfirm.Open = false
	s.ResetConfirm.Target = ""
	if s.schedulesInSettings() {
		s.SchedTasks.clearTransient()
	}
	s.CLIRuntimes.UninstallingOpen = false
	s.AIProviders.ClearTransient()
}

// InvalidateArchiveCache has the list of archived chats made anew, as they or
// their projects changed.
func (s *Controller) InvalidateArchiveCache() { s.archiveChanges++ }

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
	s.goTo(pageRef{index: index})
}

// goTo pushes a page onto the history.
func (s *Controller) goTo(to pageRef) {
	if to.index < 0 || to.index >= len(Categories) || !s.categoryAvailable(Categories[to.index]) {
		return
	}
	to.target = strings.TrimSpace(to.target)
	if to == s.currentPage() {
		return
	}
	s.SchedTasks.EditorUI.WaitingFor = ""
	if !s.leadsHere(to) {
		delete(s.Nav.scrolls, to) // opened anew, from its top
	}
	next := s.Nav.Position + 1
	s.Nav.History = append(s.Nav.History[:next], to.index)
	s.Nav.HistorySubpages = append(s.Nav.HistorySubpages[:next], to.subpage)
	s.Nav.HistoryTargets = append(s.historyTargets(next), to.target)
	s.Nav.Position = next
	s.Nav.Selected = to.index
	s.Nav.Subpage = to.subpage
	s.setSettingsTarget(to.target)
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
	up := s.pageAbove(s.currentPage())
	if up.list {
		s.Nav.ShowCategories = true
		return
	}
	left := s.Scope.TargetServerID
	s.goTo(up)
	if up.target != left {
		s.RefreshActiveSettingsTargetData(false)
	}
}

func (s *Controller) currentPage() pageRef {
	return pageRef{index: s.Nav.Selected, subpage: s.Nav.Subpage, target: s.Scope.TargetServerID}
}

// pageAbove is where Back goes from a page.
func (s *Controller) pageAbove(at pageRef) pageRef {
	if at.subpage != "" {
		return pageRef{index: at.index, subpage: subpageParent(at.subpage), target: at.target}
	}
	if target, ok := s.pathDevice(at); ok {
		// Up from a device path's category is that device's page.
		return devicePage(target)
	}
	return pageRef{list: true}
}

// leadsHere reports whether the path to the current page goes through to.
func (s *Controller) leadsHere(to pageRef) bool {
	at := s.currentPage()
	return to == s.pageAbove(at) || at.subpage != "" && to == pageRef{index: at.index, target: at.target}
}

// scrollOf is how far down a page is. Each page keeps its own place, so
// going back shows the page as it was left.
func (s *Controller) scrollOf(at pageRef) *ui.ScrollState {
	if at.subpage == "" {
		if own := s.host.CategoryScrollState(at.category()); own != nil {
			return own
		}
	}
	st := s.Nav.scrolls[at]
	if st == nil {
		if s.Nav.scrolls == nil {
			s.Nav.scrolls = map[pageRef]*ui.ScrollState{}
		}
		st = &ui.ScrollState{}
		s.Nav.scrolls[at] = st
	}
	return st
}

// PageScroll is how far down the current page is.
func (s *Controller) PageScroll() *ui.ScrollState { return s.scrollOf(s.currentPage()) }

// NavigateSubpage opens a page of the current category, for the same
// device.
func (s *Controller) NavigateSubpage(page string) {
	to := s.currentPage()
	to.subpage = page
	s.goTo(to)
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

func (s *Controller) pageTitle(tx locales.Messages, at pageRef) string {
	if at.list {
		return tx.SettingsTitle()
	}
	switch subpage := at.subpage; subpage {
	case "":
		return categoryTitle(tx, at.category())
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
	case "agent_ai_providers":
		return tx.AiProvidersTitle()
	case "agent_systemone":
		return tx.SystemOneTitle()
	case botsComputerPage, botsInboxPage, botsScreenPage, botsAttentionPage:
		// The page is one computer's: its name says whose.
		return s.SettingsTargetLabel(tx, s.resolveTarget(at.target))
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

func (s *Controller) RenderAdvancedSubpageRow(p kit.Palette, card style.Color, key, subpage, hint string) {
	tx := s.host.Tx()
	kit.SettingsCardGap()
	kit.SettingsCard(card, func() {
		kit.SettingsDrillRow("settings-advanced-subpage-"+key, p, tx.SettingsAdvancedOptions(), hint, "", func() {
			s.NavigateSubpage(subpage)
		})
	})
}
