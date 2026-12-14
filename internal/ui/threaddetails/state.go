package threaddetails

import (
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// BranchState holds workspace popover and branch-picker state for a pane.
type BranchState struct {
	WorkspacePopoverOpen     bool
	WorkspacePopoverOpenedAt time.Time
	WorkspacePopoverView     string // "", "env", "open_in", "script_form", "branches", "git_menu", "git_action"
	EnvQuery                 string
	BranchQuery              string
	Branches                 []kongrpc.FSGitBranchItem
	BranchesLoading          bool
	BranchesErr              string
	BranchesRoot             string
	CheckoutBusy             bool
	BranchHold               string
	BranchHoldUntil          time.Time
	ScriptEditID             string
	ScriptName               string
	ScriptCmd                string
	ScriptErr                string
	ScriptBusy               bool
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
	OpenMenu           string // "", "env", "open_in", "scripts", "branch", "git_actions", "visibility"
	EnvMenuOpen        bool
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
	ChatPaneBounds        ui.Rect
	CardCoreKey           string
	CardCoreFullH         float32
	CardCoreCompactH      float32
	LineageSessionID      string
	ActiveVisibleCount    int
	PrevVisibleCount      int
	SideChatsVisibleCount int
	ActiveScroll          ui.ScrollState
	PrevScroll            ui.ScrollState
	SideChatsScroll       ui.ScrollState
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
	s.MenusA.EnvMenuOpen = false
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
	return s.MenusA.EnvMenuOpen || s.MenusA.OpenInMenuOpen || s.MenusA.ScriptsMenuOpen ||
		s.MenusA.BranchMenuOpen || s.MenusA.GitActionsMenuOpen || s.MenusA.VisibilityMenuOpen
}

// DismissTransient closes open menus and the narrow workspace popover.
func (s PaneState) DismissTransient() {
	s.CloseAllMenus()
	if s.Branch != nil {
		s.Branch.WorkspacePopoverOpen = false
	}
}

// LocalDevServerEntry describes a listening localhost port detected for a project.
type LocalDevServerEntry struct {
	PID     int
	Port    int
	Command string
}

// LocalServersCacheState caches recent workspace port-listing RPC results.
type LocalServersCacheState struct {
	Loading   bool
	CheckedAt time.Time
	RootKey   string
	Servers   []LocalDevServerEntry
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

// EnvOption describes an execution host environment entry.
type EnvOption struct {
	ServerID string
	Label    string
	IsLocal  bool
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

// AdaptiveDialogPanelOpts configures dialog panel styling for desktop modals and mobile sheets.
type AdaptiveDialogPanelOpts struct {
	Sheet         bool
	BorderColor   ui.Color
	DesktopRadius float32
	TopPad        float32
	HorizPad      float32
	BottomPad     float32
}

// AdaptiveSheetGestureArgs configures drag-to-dismiss behavior for adaptive mobile sheets.
type AdaptiveSheetGestureArgs struct {
	Key              string
	Sheet            bool
	Open             *bool
	OnDismiss        func()
	BaseAlpha        float32
	BorderColor      ui.Color
	DragHeaderHeight float32
	TrackUnderlay    bool
}

// BlockRef carries read-only metadata for a workspace block.
type BlockRef struct {
	ID         string
	ProjectID  string
	SessionID  string
	LastBounds ui.Rect
}

// SessionViewInfo exposes session render state needed by thread-details sections.
type SessionViewInfo struct {
	Status          string
	HasItems        bool
	ForceRefreshing bool
	Orchestrator    *agentproto.OrchestratorState
	TokenUsage      *agentproto.TokenUsageSnapshot
}

// HeaderActionsArgs configures rendering of chat header workspace actions.
type HeaderActionsArgs struct {
	Theme                *ui.Theme
	Palette              kit.Palette
	Tx                   locales.Messages
	Block                BlockRef
	HeaderActionTone     ui.Color
	ActionGap            float32
	CanClosePane         bool
	TermOpen             bool
	RightPanelOpen       bool
	LeafW                float32
	HiddenRightPanelTabs int
	OnClosePane          func()
	ShowUnzoom           bool
	OnToggleZoom         func()
	// ChatOnly keeps only unzoom and close, for a chat with no workspace.
	ChatOnly bool
}

// ResidentOverlayArgs configures the resident inline thread-details card and modal layer.
type ResidentOverlayArgs struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Tx      locales.Messages
	Block   BlockRef
	PaneW   float32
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
	blk     BlockRef
	st      PaneState
	density Density
	inSheet bool
}

type ctrlArgs struct {
	t           *ui.Theme
	p           kit.Palette
	tones       kit.AgentTones
	surf        kit.AgentSurfaceSpec
	tx          locales.Messages
	blk         BlockRef
	st          PaneState
	sid         string
	root        string
	proj        agentproto.Project
	hasProj     bool
	sum         kongrpc.FSGitSummaryOutput
	sumLoading  bool
	fileScripts []kongrpc.FSFileScriptItem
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
func GitActionLabel(tx locales.Messages, mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "commit":
		return tx.WorkspaceGitActionCommit()
	case "push":
		return tx.TdGitActionPush()
	case "pull":
		return tx.WorkspaceGitActionPull()
	case "create_pr":
		return tx.WorkspaceGitActionCreatePR()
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
	case "servers":
		return tx.TdItemServers()
	case "automations":
		return tx.TdItemAutomations()
	case "lineage":
		return tx.TdItemLineage()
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
