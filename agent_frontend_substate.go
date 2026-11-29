package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/voice"
	"sync"
	"time"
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

type agentSidebarSearchState struct {
	selectedProjectID     string
	selectedProjectAuto   bool
	renamingSessionID     string
	renamingSessionSource string
	renameOriginalTitle   string
	renameDraft           string
	searchHighlightIdx    int
	searchHandle          ui.Handle
	searchPendingFocus    bool
	// searchShown is the match scrolled into view as the highlight moved to
	// it, and searchShownQuery the query it was found under: the match
	// highlighted shows once, so the wheel scrolls on past it, and the
	// first again as the query changes.
	searchShown               string
	searchShownQuery          string
	projectFilterIDs          map[string]bool
	machineFilterIDs          map[string]bool
	machineFilterPicking      bool
	projectFilterOpen         bool
	projectFilterQuery        string
	sidebarHeaderHandle       ui.Handle
	projectFilterBtnHandle    ui.Handle
	projectFilterSearchHandle ui.Handle
	projectFilterPendingFocus bool
	projectFilterHighlight    int
	projectFilterOpenedAt     time.Time
	// projectFilterShown scrolls the highlighted row into view as the
	// highlight moves to it, and projectFilterShownQuery the query it was
	// found under, as searchShown does for the sidebar's search.
	projectFilterShown      string
	projectFilterShownQuery string
}

type agentSidebarShelfState struct {
	workingExpanded           bool
	scheduledExpanded         bool
	olderExpanded             bool
	settledExpanded           bool
	sidebarRecentSessionID    string
	sidebarRecentPosition     int
	keepActiveUnreadSessionID string
	sidebarListScroll         ui.ScrollState
	sidebarSearchScroll       ui.ScrollState
	sidebarBucketsCache       sidebarBucketsCacheState
	hoveredSessionID          string
	hoveredProjectID          string
	sidebarHoverCardID        string
	sidebarHoverCardSince     time.Time
	sidebarHoverCardAnchor    ui.Handle
	sidebarRefresh            ui.RefreshState
	sidebarRefreshSeq         uint64
}

type agentPaletteNavState struct {
	paletteScroll         ui.ScrollState
	paletteCache          quickPaletteCacheState
	paletteOpen           bool
	paletteQuery          string
	paletteHighlight      int
	palettePreferCommands bool
	paletteInputHandle    ui.Handle
	palettePendingFocus   bool
	// paletteShown is the entry scrolled into view as the highlight moved
	// to it, and paletteShownQuery the query it was found under: the entry
	// highlighted then scrolls into view once, so the wheel scrolls on
	// past it, and the first entry again as the query changes.
	paletteShown      string
	paletteShownQuery string
	navHistory        []workspaceNavEntry
	navIndex          int
	navApplying       bool
	swipeDir          int // -1 back, +1 forward, 0 idle
	swipeDist         float32
	swipeY            float32
	swipeTime         time.Time
	swipeLocked       bool
	swipeIgnored      bool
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
	imageThumbCache         map[string]*agentThumbEntry
	skillsByProject         map[string][]agentproto.SkillMeta
	skillsLoading           map[string]bool
	skillsCacheGen          map[string]uint64
	runtimeModeLimits       map[string]*agentRuntimeModeLimitEntry
	audioMetaMu             sync.Mutex
	audioMetaCache          map[string]agentAudioMeta
	remoteAudioMu           sync.Mutex
	remoteAudioCache        map[string]string
	remoteAudioLoading      map[string]bool
}

type agentWorktreeDraftState struct {
	worktreeSetupBySession    map[string]*agentproto.WorktreeSetupSnapshot
	worktreeSettings          *agentproto.WorktreeSettings
	worktreeSettingsByServer  map[string]*agentproto.WorktreeSettings
	lastWorktreeByProject     map[string]lastWorktreeChoice
	worktreeActionHooks       *worktreeUIActionHooks
	wtSettingsTargetServerID  string
	wtSettingsScopeProjectID  string
	wtSettingsDirDraft        string
	wtSettingsDirInited       bool
	wtSettingsPrefixDraft     string
	wtSettingsPrefixInited    bool
	wtSettingsInstrDraft      string
	wtSettingsInstrInited     bool
	wtSettingsAfterDaysDraft  string
	wtSettingsAfterDaysInited bool
	wtSettingsSettledDraft    string
	wtSettingsSettledInited   bool
}

type agentWorktreeCleanupState struct {
	wtSettingsCreationAdvOpen bool
	wtSettingsCleanupAdvOpen  bool
	wtSettingsHydrated        bool
	wtSettingsLoading         bool
	wtCleanupBusy             bool
	wtLastCleanupReport       *agentproto.WorktreeCleanupReport
	selectedReposByProject    map[string][]string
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
	binaryConfirmOpen     bool
	binaryConfirmCancel   ui.Handle
	restartContinueSent   map[string]int64
	binarySettingsScroll  ui.ScrollState
	binaryDispatchMain    func(func())
}

type agentAgyBinUIState struct {
	agyBinaryLoaded  bool
	agyBinaryLoading bool
	agyBinaryReqBusy bool
	agyConfirmOpen   bool
	agyConfirmCancel ui.Handle
	extBinaryLoading bool
	extConfirmOpen   bool
	extConfirmCancel ui.Handle
	extConfirmDriver string
}

type agentExtCLIBinUIState struct {
	extMoreExpanded           bool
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
	sideChatDeleteConfirm agentSideChatDeleteConfirm
	orphanWTConfirm       agentOrphanWorktreeConfirm
	stopTaskConfirmKey    string
	stopTaskConfirmAt     time.Time
	imagePreview          agentImagePreview
	imageEditor           agentImageEditor
	imageEditorOriginals  map[string]agentproto.MediaInput
	videoPreview          agentVideoPreview
	voiceRecorderFactory  func() voice.Recorder
	voice                 agentVoiceState
	streamHaptics         mobileStreamHapticsState
	outbox                mobileOutboxState
	reviewComments        mobileReviewCommentState
	audioPlayback         agentAudioPlaybackState
	inlineVideo           agentInlineVideoState
	inlineMediaStats      map[string]agentInlineMediaStat
}
