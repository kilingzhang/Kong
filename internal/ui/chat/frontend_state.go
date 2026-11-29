package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	companionui "kong/internal/ui/chat/companion"
	sidebarui "kong/internal/ui/chat/sidebar"
	worktreeui "kong/internal/ui/chat/worktree"
	"time"
)

type agentProviderStatusState = agentchat.ProviderStatusState

type agentSidebarSearchState = sidebarui.SearchState

type agentSidebarShelfState = sidebarui.ShelfState

type agentPaletteNavState struct {
	sidebarui.PaletteState
	NavHistory   []WorkspaceNavEntry
	NavIndex     int
	navApplying  bool
	SwipeDir     int // -1 back, +1 forward, 0 idle
	SwipeDist    float32
	SwipeY       float32
	SwipeTime    time.Time
	SwipeLocked  bool
	SwipeIgnored bool
}

type agentFrontendCaches struct {
	lookupRev               uint64
	lookupSessLen           int
	lookupProjLen           int
	lookupSessFirstID       string
	lookupSessLastID        string
	lookupProjFirstID       string
	lookupProjLastID        string
	SessionIdxByID          map[string]int
	projectIdxByID          map[string]int
	CodeLinkStatCache       map[string]bool
	RemoteCodeLinkStatCache map[string]*AgentRemoteStatEntry
	GitBranchCache          map[string]*AgentGitBranchEntry
	GitSummaryCache         map[string]*agentGitSummaryEntry
	SkillsByProject         map[string][]agentproto.SkillMeta
	SkillsLoading           map[string]bool
	SkillsCacheGen          map[string]uint64
	runtimeModeLimits       map[string]*agentRuntimeModeLimitEntry
}

type agentWorktreeDraftState = worktreeui.DraftState

type agentWorktreeCleanupState struct {
	wtCleanupBusy          bool
	wtLastCleanupReport    *agentproto.WorktreeCleanupReport
	SelectedReposByProject map[string][]string
}

type agentCodexBinUIState = agentchat.CodexBinUIState

type agentAgyBinUIState = agentchat.AgyBinUIState

type agentExtCLIBinUIState = gateway.ExtCLIBinState

type agentMediaOverlayState struct {
	RollbackConfirm       AgentRollbackConfirm
	SideChatDeleteConfirm companionui.SideChatDeleteConfirm
	OrphanWTConfirm       worktreeui.OrphanConfirm
	stopTaskConfirmKey    string
	stopTaskConfirmAt     time.Time
	ImageEditorOriginals  map[string]agentproto.MediaInput
	StreamHaptics         mobileStreamHapticsState
}
