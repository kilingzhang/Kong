package main

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	companionui "kong/internal/ui/chat/companion"
	sidebarui "kong/internal/ui/chat/sidebar"
	worktreeui "kong/internal/ui/chat/worktree"
	"time"

	"github.com/egoist/mygo/ui"
)

type agentProviderStatusState struct {
	catalog                  agentchat.ProviderCatalog
	daemon                   agentproto.DaemonStatus
	daemonLoaded             bool
	daemonLoading            bool
	daemonUpdatedAt          time.Time
	daemonErr                string
	antigravity              agentproto.AntigravityStatus
	antigravityLoaded        bool
	antigravityLoading       bool
	antigravityUpdatedAt     time.Time
	antigravityAutoRefreshed bool
	antigravityErr           string
	antigravityCallbackIn    string
	antigravityAutoOpened    string
	agySettings              antigravitySettingsFormState
	claudeLoaded             bool
	claudeSettings           claudeSettingsFormState
}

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

type agentCodexBinUIState struct {
	binary                agentproto.ProviderBinaryState
	binaryLoaded          bool
	binaryLoading         bool
	binaryReqBusy         bool
	binaryModeDraft       string
	binaryCustomPathDraft string
	binaryPathDirty       bool
	binaryCopiedUntil     time.Time
	restartContinueSent   map[string]int64
	binarySettingsScroll  ui.ScrollState
	binaryDispatchMain    func(func())
}

type agentAgyBinUIState struct {
	agyBinaryLoaded  bool
	agyBinaryLoading bool
	agyBinaryReqBusy bool
	extBinaryLoading bool
}

type agentExtCLIBinUIState struct {
	extBinaries               map[string]agentproto.ProviderBinaryState
	extBinaryLoaded           map[string]bool
	extBinaryReqBusy          map[string]bool
	extBinariesByServer       map[string]map[string]agentproto.ProviderBinaryState
	extBinariesServerLoaded   map[string]bool
	extBinariesServerLoading  map[string]bool
	extBinariesServerFailedAt map[string]time.Time
	extModels                 map[string][]agentproto.ModelOption
	extModelsLoaded           map[string]bool
	extModelsLoading          map[string]bool
	extModelsFailedAt         map[string]time.Time
}

type agentMediaOverlayState struct {
	rollbackConfirm       agentRollbackConfirm
	sideChatDeleteConfirm companionui.SideChatDeleteConfirm
	orphanWTConfirm       worktreeui.OrphanConfirm
	stopTaskConfirmKey    string
	stopTaskConfirmAt     time.Time
	imageEditorOriginals  map[string]agentproto.MediaInput
	streamHaptics         mobileStreamHapticsState
}
