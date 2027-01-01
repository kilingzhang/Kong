package threaddetails

import (
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/live"
)

// BranchState holds workspace popover and branch-picker state for a pane.
type BranchState struct {
	WorkspacePopoverOpen bool
	WorkspacePopoverView string // "", "open_in", "script_form", "branches", "git_menu", "git_action"
	BranchQuery          string
	Branches             []kongrpc.FSGitBranchItem
	BranchesLoading      bool
	BranchesErr          string
	BranchesRoot         string
	CheckoutBusy         bool
	BranchHold           string
	BranchHoldUntil      time.Time
	ScriptEditID         string
	ScriptName           string
	ScriptCmd            string
	ScriptErr            string
	ScriptBusy           bool
}

// CommitState holds workspace git commit and PR form state for a pane.
type CommitState struct {
	GitActionMode    string // "commit_push", "commit", "create_pr"
	GitMsg           string
	GitMsgDirty      bool
	GitMsgGenLoading bool
	GitMsgGenKey     string
	GitStageAll      bool
	PRTitle          string
	PRBase           string
	PRDraft          bool
	GitBusy          bool
	GitErr           string
}

// MenusAState tracks open menu popovers inside the thread details card.
type MenusAState struct {
	OpenMenu           string // "", "open_in", "scripts", "branch", "git_actions", "visibility"
	OpenInMenuOpen     bool
	ScriptsMenuOpen    bool
	BranchMenuOpen     bool
	GitActionsMenuOpen bool
	VisibilityMenuOpen bool
}

// MenusBState tracks script modal flags, remote branch start, and previous agents toggle.
type MenusBState struct {
	StartFromRemote           bool
	ScriptModalOpen           bool
	ScriptIcon                string
	ScriptDeleteConfirm       bool
	ScriptRunOnWorktreeCreate bool
	ScriptAsync               bool
	PrevAgentsExpanded        bool
}

// LayoutState tracks scroll offsets, dialog visibility, and card density measurements.
type LayoutState struct {
	CommitDialogOpen      bool
	CommitEditFiles       bool
	CommitExcluded        map[string]bool
	CardScroll            ui.ScrollState
	CommitFilesScroll     ui.ScrollState
	BranchScroll          ui.ScrollState
	ChatPane              ui.Signal[ui.Size] // How much room the chat has, as its pane tells.
	CardCoreKey           string
	CardCoreFullH         float32
	CardCoreCompactH      float32
	LineageSessionID      string
	ActiveVisibleCount    int
	PrevVisibleCount      int
	SideChatsVisibleCount int
	RunsVisibleCount      int
	ActiveScroll          ui.ScrollState
	PrevScroll            ui.ScrollState
	SideChatsScroll       ui.ScrollState
	RunsScroll            ui.ScrollState
	WorkflowExpanded      map[string]bool
	WorkflowPhaseOpen     map[string]bool
}

// PaneState bundles pointers to a pane's thread-details state sub-structs.
type PaneState struct {
	Branch *BranchState
	Commit *CommitState
	MenusA *MenusAState
	MenusB *MenusBState
	Layout *LayoutState
}

// Valid reports whether all sub-state pointers are populated.
func (s PaneState) Valid() bool {
	return s.Branch != nil && s.Commit != nil && s.MenusA != nil && s.MenusB != nil && s.Layout != nil
}

// CloseAllMenus closes every anchored thread-details menu popover.
func (s PaneState) CloseAllMenus() {
	if s.MenusA == nil {
		return
	}
	s.MenusA.OpenMenu = ""
	s.MenusA.OpenInMenuOpen = false
	s.MenusA.ScriptsMenuOpen = false
	s.MenusA.BranchMenuOpen = false
	s.MenusA.GitActionsMenuOpen = false
	s.MenusA.VisibilityMenuOpen = false
}

// AnyMenuOpen reports whether any thread-details menu popover is currently open.
func (s PaneState) AnyMenuOpen() bool {
	if s.MenusA == nil {
		return false
	}
	return s.MenusA.OpenInMenuOpen || s.MenusA.ScriptsMenuOpen ||
		s.MenusA.BranchMenuOpen || s.MenusA.GitActionsMenuOpen || s.MenusA.VisibilityMenuOpen
}

// DismissTransient closes open menus and the narrow workspace popover.
func (s PaneState) DismissTransient() {
	s.CloseAllMenus()
	if s.Branch != nil {
		s.Branch.WorkspacePopoverOpen = false
	}
}

// LocalDevServerEntry describes a listening localhost port of a chat.
type LocalDevServerEntry struct {
	PID     int
	Port    int
	Command string
	// Managed servers are listed under Services, with their logs.
	Managed bool
}

// LocalServersCacheState caches the servers of one chat in one folder.
type LocalServersCacheState struct {
	Loading   bool
	CheckedAt time.Time
	// Status is the chat's when it was asked: a turn that ends may have left a
	// server behind.
	Status   string
	Servers  []LocalDevServerEntry
	Stopping map[int]bool // by PID
	stops    int          // an answer from before a stop is out of date
}

// SessionServicesCacheState caches the managed service listing for one session.
type SessionServicesCacheState struct {
	Loading   bool
	CheckedAt time.Time
	Services  []agentproto.SessionService
}

// SessionServiceUIState tracks per-service log expansion and request state.
type SessionServiceUIState struct {
	LogsOpen    map[string]bool
	Logs        map[string]kongrpc.SessionServiceLogsOutput
	LogsLoading map[string]bool
	LogsErr     map[string]string
	StopBusy    map[string]bool
}

// OpenInApp describes a host application option for opening the project root.
type OpenInApp struct {
	ID   string
	Name string
	Icon kit.IconRef
}

// MenuActionItem describes a single entry or separator in an adaptive context menu.
type MenuActionItem struct {
	Label     string
	Icon      *kit.IconRef
	Disabled  bool
	Checked   bool
	Separator bool
	Run       func()
}

// BlockRef carries read-only metadata for a workspace block.
type BlockRef struct {
	ID        string
	ProjectID string
	SessionID string
}

// SessionViewInfo exposes session render state needed by thread-details sections.
type SessionViewInfo struct {
	Status          string
	ForceRefreshing bool
	TokenUsage      *agentproto.TokenUsageSnapshot
}

// HeaderPane is what the buttons of a chat's header show of their pane.
type HeaderPane struct {
	TermOpen             bool
	RightPanelOpen       bool
	HiddenRightPanelTabs int
	Zoomed               bool
	CanClose             bool
}

// HeaderActionsArgs configures the buttons of a chat's header.
type HeaderActionsArgs struct {
	Theme            *ui.Theme
	Palette          kit.Palette
	Tx               locales.Messages
	Block            func() BlockRef
	Pane             func() HeaderPane
	HeaderActionTone style.Color
	ActionGap        func() float32
	LeafW            func() float32
	OnClosePane      func()
	OnToggleZoom     func()
}

// ResidentOverlayArgs configures the resident inline thread-details card and modal layer.
type ResidentOverlayArgs struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Tx      locales.Messages
	Block   func() BlockRef
	PaneW   func() float32
}

// BranchPickerArgs configures external rendering of the branch picker popover.
type BranchPickerArgs struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Tones   kit.AgentTones
	Surface kit.AgentSurfaceSpec
	Tx      locales.Messages
	Block   BlockRef
	State   PaneState
	SID     string
	Root    string
	Summary kongrpc.FSGitSummaryOutput
}

// WorkflowLineageRowArgs configures rendering a workflow lineage item from host code.
type WorkflowLineageRowArgs struct {
	Palette kit.Palette
	Tones   kit.AgentTones
	Surface kit.AgentSurfaceSpec
	Tx      locales.Messages
	BlockID string
	Session agentproto.Session
}

// WorktreeRepoSwitcherArgs configures rendering a multi-repo switcher inside the branch row.
type WorktreeRepoSwitcherArgs struct {
	Palette   kit.Palette
	Tones     kit.AgentTones
	Surface   kit.AgentSurfaceSpec
	Tx        locales.Messages
	BlockID   string
	RepoPaths []string
}

type cardArgs struct {
	t       *ui.Theme
	p       kit.Palette
	tx      locales.Messages
	blk     func() BlockRef
	st      func() PaneState
	density func() Density
	inSheet bool
}

// ctrlArgs is what the parts of the card know. A part is given what it needs
// (known), and what it does not need tells nothing.
type ctrlArgs struct {
	t           *ui.Theme
	p           kit.Palette
	tones       kit.AgentTones
	surf        kit.AgentSurfaceSpec
	tx          locales.Messages
	blk         func() BlockRef
	st          func() PaneState
	sid         string
	root        func() string
	proj        func() agentproto.Project
	hasProj     func() bool
	sum         func() kongrpc.FSGitSummaryOutput
	sumLoading  func() bool
	fileScripts func() []kongrpc.FSFileScriptItem
}

// known has the functions that were not given tell nothing.
func (a ctrlArgs) known() ctrlArgs {
	if a.root == nil {
		a.root = live.Just("")
	}
	if a.proj == nil {
		a.proj = live.Just(agentproto.Project{})
	}
	if a.hasProj == nil {
		a.hasProj = live.Just(false)
	}
	if a.sum == nil {
		a.sum = live.Just(kongrpc.FSGitSummaryOutput{})
	}
	if a.sumLoading == nil {
		a.sumLoading = live.Just(false)
	}
	if a.fileScripts == nil {
		a.fileScripts = live.Just([]kongrpc.FSFileScriptItem(nil))
	}
	return a
}

// ProjectScriptIconRef maps a normalized script icon name to its UI glyph reference.
func ProjectScriptIconRef(icon string) kit.IconRef {
	switch agentproto.NormalizeProjectScriptIcon(icon) {
	case "test":
		return kit.ScriptTestIcon
	case "lint":
		return kit.ScriptLintIcon
	case "configure":
		return kit.ScriptConfigIcon
	case "build":
		return kit.ScriptBuildIcon
	case "debug":
		return kit.ScriptDebugIcon
	default:
		return kit.ScriptPlayIcon
	}
}

// GitActionLabel returns the localized action button title for a git operation mode.
func GitActionLabel(tx locales.Messages, mode, site string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "commit":
		return tx.WorkspaceGitActionCommit()
	case "push":
		return tx.TdGitActionPush()
	case "pull":
		return tx.WorkspaceGitActionPull()
	case "create_pr":
		return tx.WorkspaceGitActionCreatePR(site)
	default:
		return tx.WorkspaceGitActionCommitPush()
	}
}

// GitActionIcon returns the icon for a git operation mode.
func GitActionIcon(mode string) kit.IconRef {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "commit":
		return kit.WSCommitIcon
	case "create_pr":
		return kit.WSPullRequestIcon
	default:
		return kit.WSCloudUploadIcon
	}
}

// ItemLabel returns the localized toggle label for a thread-details visibility item ID.
func ItemLabel(tx locales.Messages, id string) string {
	switch id {
	case "runContext":
		return tx.TdItemRunContext()
	case "openIn":
		return tx.TdItemOpenIn()
	case "scripts":
		return tx.TdItemScripts()
	case "branch":
		return tx.TdItemBranch()
	case "gitActions":
		return tx.TdItemGitActions()
	case "diff":
		return tx.TdItemDiff()
	case "tasks":
		return tx.IssuesTitle()
	case "servers":
		return tx.TdItemServers()
	case "automations":
		return tx.TdItemAutomations()
	case "lineage":
		return tx.HelpersTitle()
	case "sideChats":
		return tx.TdItemSideChats()
	case "usageLimits":
		return tx.TdItemUsageLimits()
	case "contextWindow":
		return tx.TdItemContextWindow()
	default:
		return id
	}
}
