package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"kong/internal/cosmos"
	"kong/internal/kongrpc"
	toolcards "kong/internal/ui/chat/toolcards"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"time"
)

const agentMaxClientOutputBytes = 64 * 1024

const (
	// codexAttachTimeout bounds one codex.session.attach round trip. It stays
	// longer than the server's internal 15s hydrate budget so the server's
	// descriptive error can reach the UI before the client gives up.
	agentAttachTimeout = 20 * time.Second
	// remoteAgentAttachTimeout gives high-latency P2P/relay links enough room
	// for server hydration plus transfer of a bounded 450 KiB hydrate payload.
	remoteAgentAttachTimeout = 30 * time.Second
	// remoteAgentDetachGrace keeps recently-viewed remote sessions subscribed
	// briefly after switching away so flipping back and forth is instant with
	// zero detach/re-attach round trips or missed live events.
	remoteAgentDetachGrace = 5 * time.Second
	// remoteAgentSwitchDebounce delays uncached remote hydrations briefly only
	// when another attach on the same host is already in flight, avoiding piles
	// of 450 KiB payloads while rapidly clicking or arrow-keying through sessions.
	remoteAgentSwitchDebounce = 120 * time.Millisecond
	// codexAttachMaxAttempts is the total number of hydration attempts
	// (initial try plus automatic retries) before asking the user to retry.
	agentAttachMaxAttempts = 3
	agentAttachRetryDelay  = 900 * time.Millisecond
)

func agentAttachTimeoutForServer(ownerSID string) time.Duration {
	if normalizeServerID(ownerSID) != localServerID {
		return remoteAgentAttachTimeout
	}
	return agentAttachTimeout
}

type agentPendingReplace = agentchat.PendingReplace
type agentPaneDraft = agentchat.PaneDraft
type agentRenderItem = agentchat.RenderItem
type agentRenderDetailMeta = agentchat.RenderDetailMeta
type agentTurnOmittedState = agentchat.TurnOmittedState
type agentPendingItemApproval = agentchat.PendingItemApproval

type agentSessionView struct {
	agentchat.SessionCore
	toolScrolls        map[string]*ui.ScrollState
	timelineGroups     map[string]*agentTimelineGroupState
	orchestratorPaneUI *orchestratorPaneUIState
	swarmBoard         *agentSwarmBoardView
	swarmBoardUI       *swarmBoardUIState
}

type agentMdOptsKey struct {
	inited          bool
	dark            bool
	uiFont          string
	monoFont        string
	fontSize        float32
	lineHeight      float32
	blockID         string
	serverID        string
	projectRoot     string
	remoteFS        bool
	compactViewport bool
	textColor       ui.Color
	mutedColor      ui.Color
	accentColor     ui.Color
	cardBg          ui.Color
	cardBorder      ui.Color
	cardSubHeader   ui.Color
	cardHeaderBg    ui.Color
	cardFooterBg    ui.Color
	cardSep         ui.Color
	cardBadgeBg     ui.Color
}

type agentCodeLinkCacheEntry struct {
	url string
	ok  bool
}

type agentRemoteStatEntry struct {
	exists      bool
	loaded      bool
	loading     bool
	checkedAt   time.Time
	nextCheckAt time.Time
	failCount   int
}

type agentRuntimeModeLimitEntry struct {
	supported []string
	limits    []agentproto.RuntimeModeLimit
	fetchedAt time.Time
	inFlight  bool
}

type agentPaneView struct {
	draft                    string
	scroll                   ui.ScrollState
	composerH                float32
	scrollAnchor             paneScrollAnchorState
	creating                 paneCreatingSessionState
	pickerUI                 paneModelPickerState
	alwaysThinkingOverride   *bool
	ultracodeOverride        *bool
	providerInstanceOverride string
	composerSelProject       string
	composerSelApplied       prefs.ComposerProjectSelection
	targetProjectID          string
	projectPickerVal         string
	cosmos                   cosmos.DirectorState
	emptyFluid               kit.PixelFluidState
	compFocus                paneComposerFocusState
	transUI                  translationui.PaneState
	pendingOrchestrationID   string
	lastSendAt               time.Time
	turnMinimapY             []float32
	turnMinimapLabels        []string
	lastRenderedEffort       string
	prevRenderedEffort       string
	lastRenderedEffortSess   string
	lastRenderedEffortLoc    string
	effortChangedAt          time.Time
	effortSlider             agentEffortSliderState
	attachments              []string
	media                    []agentproto.MediaInput
	triggerUI                paneTriggerSearchState
	selectedSkills           []agentproto.SkillInput
	mentions                 []agentproto.MentionInput
	skillCard                agentSkillCardState
	reqDeck                  paneReqDeckInputState
	wsGitA                   paneWorkspaceBranchState
	wsGitB                   paneWorkspaceCommitState
	tdMenusA                 paneDetailsMenuAState
	tdMenusB                 paneDetailsMenuBState
	wtPicker                 paneWorktreePickerState
	tdLayout                 paneDetailsLayoutState
	mdLayout                 paneMarkdownLayoutCache
	citations                paneCitationState
}

type agentGitBranchEntry struct {
	branch      string
	isRepo      bool
	checkedAt   time.Time
	nextCheckAt time.Time
	failCount   int
	loading     bool
}

type agentGitSummaryEntry struct {
	summary     kongrpc.FSGitSummaryOutput
	checkedAt   time.Time
	nextCheckAt time.Time
	failCount   int
	loading     bool
	err         string
	gen         uint64
}

type agentThumbEntry = toolcards.ThumbEntry

type workspaceNavEntry struct {
	WindowID          string
	BlockID           string
	Kind              string // "session", "draft", "file"
	SessionID         string
	ProjectID         string
	FilePath          string
	FileServerID      string
	FileProjectRoot   string
	TargetLine        int
	TargetEndLine     int
	TargetCol         int
	TurnDiffSessionID string
}

type agentFrontendState struct {
	index agentproto.IndexSnapshot
	// indexLoaded reports that the local server's codex index has arrived
	// since the last connect. Until then the session list is empty, so
	// restart policies must not treat that emptiness as "no running turns".
	indexLoaded          bool
	statCaches           agentFrontendCaches
	providerStat         agentProviderStatusState
	claude               agentproto.ClaudeStatus
	sessions             map[string]*agentSessionView
	panes                map[string]*agentPaneView
	collapsedProjects    map[string]bool
	sidebarSearch        agentSidebarSearchState
	searchQuery          string
	sidebarShelves       agentSidebarShelfState
	paletteNav           agentPaletteNavState
	mediaModals          agentMediaOverlayState
	attached             map[string]bool
	replayingEvents      int
	opSeq                uint64
	wtPrefsA             agentWorktreeDraftState
	wtPrefsB             agentWorktreeCleanupState
	reqInFlight          map[string]bool
	queueDecks           map[string]*agentQueueDeckUIState
	approvalDecks        map[string]*agentDeckUIState
	pendingOps           map[string]agentPendingOp
	actionNotices        map[string]agentActionNotice
	stateDir             string
	scheduledTasks       *agentchat.ScheduledTasksController
	localOptimistic      int
	cosmosSeedOverride   uint64
	binCodex             agentCodexBinUIState
	agyBinary            agentproto.ProviderBinaryState
	binExtA              agentAgyBinUIState
	binExtB              agentExtCLIBinUIState
	kongCLI              agentproto.KongCLICommandState
	kongCLILoaded        bool
	kongCLILoading       bool
	kongCLIReqBusy       bool
	kongCLIErrFallback   string
	dismissedSuggestions map[string]bool
	experimentalSyncSeq  uint64
	archivePolicySyncSeq uint64
	profiles             []agentproto.ExecutionProfile
	prefetchActive       map[string]bool
	composerDrafts       composerDraftsState
}

func newAgentFrontendState() agentFrontendState {
	return agentFrontendState{
		sessions:             make(map[string]*agentSessionView),
		panes:                make(map[string]*agentPaneView),
		collapsedProjects:    make(map[string]bool),
		attached:             make(map[string]bool),
		reqInFlight:          make(map[string]bool),
		pendingOps:           make(map[string]agentPendingOp),
		actionNotices:        make(map[string]agentActionNotice),
		dismissedSuggestions: make(map[string]bool),
		prefetchActive:       make(map[string]bool),
		sidebarSearch: agentSidebarSearchState{
			ProjectFilterIDs: make(map[string]bool),
			MachineFilterIDs: make(map[string]bool),
		},
		paletteNav: agentPaletteNavState{
			navIndex: -1,
		},
		statCaches: agentFrontendCaches{
			codeLinkStatCache:       make(map[string]bool),
			remoteCodeLinkStatCache: make(map[string]*agentRemoteStatEntry),
			gitBranchCache:          make(map[string]*agentGitBranchEntry),
			gitSummaryCache:         make(map[string]*agentGitSummaryEntry),
			skillsByProject:         make(map[string][]agentproto.SkillMeta),
			skillsLoading:           make(map[string]bool),
			skillsCacheGen:          make(map[string]uint64),
			runtimeModeLimits:       make(map[string]*agentRuntimeModeLimitEntry),
		},
		binExtB: agentExtCLIBinUIState{
			extBinaries:               make(map[string]agentproto.ProviderBinaryState),
			extBinaryLoaded:           make(map[string]bool),
			extBinaryReqBusy:          make(map[string]bool),
			extBinariesByServer:       make(map[string]map[string]agentproto.ProviderBinaryState),
			extBinariesServerLoaded:   make(map[string]bool),
			extBinariesServerLoading:  make(map[string]bool),
			extBinariesServerFailedAt: make(map[string]time.Time),
			extModels:                 make(map[string][]agentproto.ModelOption),
			extModelsLoaded:           make(map[string]bool),
			extModelsLoading:          make(map[string]bool),
			extModelsFailedAt:         make(map[string]time.Time),
		},
		binCodex: agentCodexBinUIState{
			restartContinueSent: make(map[string]int64),
		},
	}
}
