package settings

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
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
	{ID: "agents", GapBefore: true},
	{ID: "sessions", GapBefore: false},
	{ID: "scheduled_tasks", GapBefore: false},
	{ID: "tools", GapBefore: false},
	{ID: "devices", GapBefore: true},
	{ID: "advanced", GapBefore: false},
}

func CategoryIndex(id string) int {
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
	for i, category := range Categories {
		if category.ID == id {
			return i
		}
	}
	return 0
}

func categoryHasSliders(id string) bool {
	return id == "appearance"
}

func categoryTitle(tx locales.Messages, id string) string {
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

func categoryKeywords(tx locales.Messages, id string) string {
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

func categoryAvailable(_ Category) bool {
	return true
}

func categoryIcon(c *ui.Context, category Category, size float32) {
	if size <= 24 {
		t := c.Theme()
		glyph := size * .68
		ui.Box(c).Size(size, size).Radius(6).Shrink(0).Center().
			Background(t.Text.Alpha(.055)).Border(.5, t.Text.Alpha(.085)).Children(func() {
			if category.ID == "archive" {
				kit.AgentArchiveIcon.View(c, glyph, t.Text.Mix(t.TextMuted, .28))
				return
			}
			if category.ID == "worktrees" {
				kit.AgentBranchIcon.View(c, glyph, t.Text.Mix(t.TextMuted, .28))
				return
			}
			ui.Image(c, kit.KubaiIcon(category.ID)).Size(glyph, glyph)
		})
		return
	}
	if category.ID == "archive" || category.ID == "worktrees" {
		t := c.Theme()
		ic := kit.AgentArchiveIcon
		if category.ID == "worktrees" {
			ic = kit.AgentBranchIcon
		}
		ui.Box(c).Size(size, size).Radius(7).Shrink(0).Center().
			Background(t.Text.Alpha(.065)).Border(.5, t.Text.Alpha(.095)).Children(func() {
			ic.View(c, size*0.64, t.Text.Mix(t.TextMuted, .22))
		})
		return
	}
	ui.Image(c, kit.KubaiIcon(category.ID)).Size(size, size).Shrink(0)
}

// IsNodeScopedPage reports whether the active settings page configures
// node-scoped backend/device state rather than purely local client preferences.
func IsNodeScopedPage(catID, subpage string) bool {
	switch catID {
	case "devices", "agents", "integrations", "scheduled_tasks", "tools", "advanced":
		return true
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
	default:
		return ""
	}
}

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
	SearchHandle    ui.Handle
	DetailScroll    ui.ScrollState
	ShowCategories  bool
	WasStacked      bool
	Unavailable     bool
}

type WindowState struct {
	InWindowOpen      bool
	OnFullScreenSpace bool
	ThemeStripMode    string // "", "light", or "dark"
}

type ScopeState struct {
	TargetServerID       string
	TargetRevision       uint64
	HeaderTargetMenuOpen bool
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
	lastShowCat  bool
	lastSubpage  string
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
	CLIRuntimes            CLIRuntimesUIState
	RemoteDevices          map[string]*RemoteDeviceSettingsState
	BinarySettingsScroll   ui.ScrollState
	ConfirmExtUninstallID  string
	artideckLANPicker      artideckLANPickerState
	artideckLANQR          artideckLANQRState
	searchIndex            map[string]string
}

func New(host Host) *Controller {
	return &Controller{
		host: host,
		Nav: NavState{
			Selected:        0,
			History:         []int{0},
			HistorySubpages: []string{""},
			Hostname:        "kong",
		},
		ArchiveFilter: ArchiveFilterState{
			Selected: map[string]bool{},
		},
		HistoryImportsByServer: map[string]*HistoryImportState{},
		RemoteDevices:          map[string]*RemoteDeviceSettingsState{},
	}
}

func (s *Controller) ClearTransientDialogs() {
	s.ArchiveFilter.Query = ""
	s.ArchiveFilter.Selected = map[string]bool{}
	s.ArchiveFilter.DeleteOpen = false
	s.ArchiveFilter.DeleteIDs = nil
	s.ArchiveCache.Valid = false
	s.ResetConfirm.Open = false
	s.ResetConfirm.Target = ""
	s.Profiles.ClosePicker()
	s.SchedTasks.FilterProjectID = ""
	s.SchedTasks.ClosePicker()
	s.SchedTasks.EditorUI.EditorOpen = false
	s.SchedTasks.EditorUI.EditorSaving = false
	s.SchedTasks.EditorUI.EditorSaveSeq++
	s.SchedTasks.DelivUI.DeliveriesOpen = false
	s.SchedTasks.DelivUI.DeliveriesLoading = false
	s.SchedTasks.DelivUI.DeliveriesDeleting = false
	s.SchedTasks.DelivUI.DeliveriesConfirmClear = false
	s.SchedTasks.DelivUI.DeliveriesConfirmDeleteID = ""
	s.SchedTasks.DelivUI.DeliveriesActionErr = ""
	s.SchedTasks.DelivUI.DeliveriesReqSeq++
	s.SchedTasks.DeleteOpen = false
	s.SchedTasks.RotateOpen = false
	s.CLIRuntimes.CodexConfirmOpen = false
	s.CLIRuntimes.AgyConfirmOpen = false
	s.CLIRuntimes.ExtConfirmOpen = false
	s.CLIRuntimes.ExtConfirmDriver = ""
	s.ConfirmExtUninstallID = ""
	s.artideckLANPicker = artideckLANPickerState{}
	s.artideckLANQR = artideckLANQRState{}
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

func (s *Controller) Navigate(index int) {
	if index < 0 || index >= len(Categories) || !categoryAvailable(Categories[index]) ||
		(index == s.Nav.Selected && s.Nav.Subpage == "") {
		return
	}
	s.Nav.History = append(s.Nav.History[:s.Nav.Position+1], index)
	s.Nav.HistorySubpages = append(s.Nav.HistorySubpages[:s.Nav.Position+1], "")
	s.Nav.Subpage = ""
	s.Nav.Position++
	s.Nav.Selected = index
}

func (s *Controller) moveHistory(delta int) {
	next := s.Nav.Position + delta
	if next < 0 || next >= len(s.Nav.History) {
		return
	}
	s.Nav.Position = next
	s.Nav.Selected = s.Nav.History[next]
	s.Nav.Subpage = s.Nav.HistorySubpages[next]
	s.Nav.Query = ""
}

func (s *Controller) navigateUp() {
	if s.Nav.Subpage == "" {
		s.Nav.ShowCategories = true
		return
	}
	if parent := subpageParent(s.Nav.Subpage); parent != "" {
		s.NavigateSubpage(parent)
		return
	}
	s.Navigate(s.Nav.Selected)
}

func (s *Controller) NavigateSubpage(page string) {
	if s.Nav.Subpage == page {
		return
	}
	s.Nav.History = append(s.Nav.History[:s.Nav.Position+1], s.Nav.Selected)
	s.Nav.HistorySubpages = append(s.Nav.HistorySubpages[:s.Nav.Position+1], page)
	s.Nav.Position++
	s.Nav.Subpage = page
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
	case "plugin_artideck":
		return "Artideck"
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
	case ResourceProtectionPage:
		return tx.ResourceProtectionSettingsTitle()
	default:
		return strings.ToUpper(subpage[:1]) + subpage[1:]
	}
}

func (s *Controller) RenderView(c *ui.Context) {
	t, p, m := s.host.ApplyTheme(c)
	_, content, _, _, _, _, _, _ := kit.AppSettingsSurfaces(t.Dark, p)
	c.Root().Background(content).Radius(m.WindowRadius)
	s.renderContent(c, p, m, false, false)
	s.renderOverlays(c, p)
	s.host.RenderStandaloneChromeOverlays(c, t, p)
}

func (s *Controller) renderContent(c *ui.Context, p kit.Palette, m kit.UIMetrics, inWindow, stacked bool) {
	tx := s.host.Tx(c)
	sidebar, contentBg, card, search, selected, _, _, _ := kit.AppSettingsSurfaces(c.Theme().Dark, p)
	c.OnShortcut(ui.Cmd, ui.KeyF, func() { s.Nav.SearchHandle.Focus(c) })
	if !inWindow {
		s.host.RegisterShortcuts(c)
	}
	c.OnShortcut(ui.Alt, ui.KeyLeft, func() { s.moveHistory(-1); s.host.ShortcutSettingsDidNavigate(); s.RefreshActiveSettingsTargetData(false) })
	c.OnShortcut(ui.Alt, ui.KeyRight, func() { s.moveHistory(1); s.host.ShortcutSettingsDidNavigate(); s.RefreshActiveSettingsTargetData(false) })

	rootRow := ui.Row(c.Key("settings-content-row")).Fill().AlignItems(ui.Stretch)
	if stacked {
		rootRow.Clip()
	}
	availBackW := max(float32(280), s.host.Viewport().UsableW)
	nav, navProgress := s.computeStackNav(c, rootRow, stacked)
	sc := &navRenderCtx{
		p: p, m: m, tx: tx, s: s, nav: nav,
		sidebar: sidebar, contentBg: contentBg, card: card, search: search, selected: selected,
		availBackW: availBackW, navProgress: navProgress,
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
		var underlayWrap ui.Element
		hasUnderlay := stacked && s.Nav.Subpage == ""
		if hasUnderlay {
			underlayWrap = ui.Column(c.Key("settings-stack-underlay")).Absolute().Fill().ZIndex(0).IgnoreInput(true)
		}
		s.renderDetailColumn(c, sc, underlayWrap, hasUnderlay)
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
	s.scheduledTasksOverlays(c, p)
	s.resetConfirmation(c, p)
	s.archiveDeleteConfirmation(c, p)
	s.archiveRestoreConfirmation(c, p)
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

func (s *Controller) categoryScrollState(catID string) *ui.ScrollState {
	if catID == "agents" {
		return &s.BinarySettingsScroll
	}
	return s.host.CategoryScrollState(catID)
}

func (s *Controller) RenderBody(c *ui.Context, p kit.Palette, card ui.Color) {
	catID := Categories[s.Nav.Selected].ID
	s.RenderSettingsTargetBanner(c, p, card, s.host.Tx(c))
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
