package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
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

type indexDerivedCache struct {
	valid               bool
	indexRev            uint64
	mutSeq              uint64
	gwStateRev          uint64
	sessLen             int
	projLen             int
	archLen             int
	sessFirstID         string
	sessLastID          string
	projFirstID         string
	projLastID          string
	archFirstID         string
	archLastID          string
	hasHiddenSessions   bool
	userProjects        []agentproto.Project
	visibleSessions     []agentproto.Session
	visibleArchived     []agentproto.Session
	rows                *agentproto.SessionRows
	owned               map[agentproto.SessionOwner][]*agentproto.Session
	subagentCountsValid bool
	subagentCountsSeq   uint64
	subagentCountsLen   int
	subagentCounts      map[string]int
}

type matchingSessionsCache struct {
	valid       bool
	query       string
	indexRev    uint64
	mutSeq      uint64
	gwStateRev  uint64
	offlineHash uint64
	filter      sessionSearchFilter
	searchRev   uint64
	sessLen     int
	projLen     int
	filtXOR     uint64
	sessSeqXOR  uint64
	matches     []agentproto.Session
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
	indexMutSeq             uint64
	pendingReqSeq           uint64
	derived                 indexDerivedCache
	search                  matchingSessionsCache
	CodeLinkStatCache       map[string]pathfmt.PathKind
	RemoteCodeLinkStatCache map[string]*AgentRemoteStatEntry
	GitBranchCache          map[string]*AgentGitBranchEntry
	GitBranchCacheRev       uint64
	GitSummaryCache         map[string]*agentGitSummaryEntry
	SkillsByProject         map[string][]agentproto.SkillMeta
	SkillsLoading           map[string]bool
	HooksByTarget           map[string]*agentchat.HooksTargetState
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
	StopConfirm           AgentStopConfirm
	SwitchConfirm         AgentSwitchConfirm
	SideChatDeleteConfirm companionui.SideChatDeleteConfirm
	OrphanWTConfirm       worktreeui.OrphanConfirm
	stopTaskConfirmKey    string
	stopTaskConfirmAt     time.Time
	ImageEditorOriginals  map[string]agentproto.MediaInput
	StreamHaptics         mobileStreamHapticsState
}
