package main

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
	navHistory   []workspaceNavEntry
	navIndex     int
	navApplying  bool
	swipeDir     int // -1 back, +1 forward, 0 idle
	swipeDist    float32
	swipeY       float32
	swipeTime    time.Time
	swipeLocked  bool
	swipeIgnored bool
}

type agentFrontendCaches struct {
	lookupRev               uint64
	lookupSessLen           int
	lookupProjLen           int
	lookupSessFirstID       string
	lookupSessLastID        string
	lookupProjFirstID       string
	lookupProjLastID        string
	sessionIdxByID          map[string]int
	projectIdxByID          map[string]int
	codeLinkStatCache       map[string]bool
	remoteCodeLinkStatCache map[string]*agentRemoteStatEntry
	gitBranchCache          map[string]*agentGitBranchEntry
	gitSummaryCache         map[string]*agentGitSummaryEntry
	skillsByProject         map[string][]agentproto.SkillMeta
	skillsLoading           map[string]bool
	skillsCacheGen          map[string]uint64
	runtimeModeLimits       map[string]*agentRuntimeModeLimitEntry
}

type agentWorktreeDraftState = worktreeui.DraftState

type agentWorktreeCleanupState struct {
	wtCleanupBusy          bool
	wtLastCleanupReport    *agentproto.WorktreeCleanupReport
	selectedReposByProject map[string][]string
}

type agentCodexBinUIState = agentchat.CodexBinUIState

type agentAgyBinUIState = agentchat.AgyBinUIState

type agentExtCLIBinUIState = gateway.ExtCLIBinState

type agentMediaOverlayState struct {
	rollbackConfirm       agentRollbackConfirm
	sideChatDeleteConfirm companionui.SideChatDeleteConfirm
	orphanWTConfirm       worktreeui.OrphanConfirm
	stopTaskConfirmKey    string
	stopTaskConfirmAt     time.Time
	imageEditorOriginals  map[string]agentproto.MediaInput
	streamHaptics         mobileStreamHapticsState
}
