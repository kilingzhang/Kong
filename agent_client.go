package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"strings"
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

type agentPendingReplace struct {
	Start    int
	End      int
	Text     string
	HasPre   bool
	PreText  string
	PostText string
}

type agentPaneDraft struct {
	draft                    string
	engineOverride           string
	modelOverride            string
	effortOverride           string
	sandboxOverride          string
	contextWindowOverride    string
	alwaysThinkingOverride   *bool
	ultracodeOverride        *bool
	providerInstanceOverride string
	scrollY                  float32
	pinnedBottom             bool
	attachments              []string
	media                    []agentproto.MediaInput
	selectedSkills           []agentproto.SkillInput
	mentions                 []agentproto.MentionInput
	reqQuestionIdx           int
	reqActiveID              string
	reqScopeSession          bool
	reqDraftAnswers          map[string][]string
	reqOtherSelected         map[string]bool
	reqOtherText             map[string]string
	reqMultiSelect           map[string]bool
}

type agentRenderItem struct {
	reviewLinks    *artideckMessageLinks
	ID             string
	TurnID         string
	Kind           string // "user", "thought", "commentary", "assistant", "command", "file_change", "mcp_tool", "web_search", "plan", "image_view", "collab", "subagent", "compaction"
	Phase          string
	Source         string
	ProcessID      string
	Text           string
	ThoughtSummary string
	ThoughtText    string
	Command        string
	Cwd            string
	Output         string
	ExitCode       *int32
	Actions        []agentproto.CommandActionMeta
	Changes        []agentproto.FileChangeMeta
	ToolServer     string
	ToolName       string
	Query          string
	Status         string // "running", "completed", "interrupted", "failed", "declined"
	StartedAtMs    int64
	CompletedAtMs  int64
	DurationMs     int64
	SentAtMs       int64
	Completed      bool
	// Background marks a command that outlived its tool step: the model has
	// already moved on while the process keeps running in its PTY session.
	Background         bool
	Attachments        []string
	Media              []agentproto.MediaInput
	Skills             []agentproto.SkillInput
	Mentions           []agentproto.MentionInput
	Citations          *agentproto.MemoryCitationMeta
	Subagents          []agentproto.SubagentStateMeta
	SchedulerEvent     *agentproto.SchedulerEventMeta
	ArtifactCard       *agentproto.ArtifactCardMeta
	ExtensionEvent     *agentproto.ExtensionEventMeta
	AnsweredInput      *agentproto.AnsweredInputRecord
	ExtensionOverlays  map[string]*agentproto.TurnItemOverlay
	ApprovalOutcome    string
	HandlerAttribution string
	detailMeta         agentRenderDetailMeta
	StartedAt          time.Time
	uiKey              string
	optimistic         bool
}

type agentRenderDetailMeta struct {
	CompactedFromTokens int64
	CompactedToTokens   int64
	ScheduledTaskID     string
	ScheduledTaskTitle  string
	FreshContext        bool
	DetailTruncated     bool
	HasDetail           bool
	DetailLoading       bool
	DetailError         bool
}

type agentTurnOmittedState struct {
	Count        int
	BeforeItemID string
	Busy         bool
	Error        bool
}

type agentPendingItemApproval struct {
	outcome     string
	attribution string
}

type agentSessionView struct {
	artideckReviewItems     map[string]*agentRenderItem
	latestArtideckReview    *agentRenderItem
	items                   []*agentRenderItem
	itemByID                map[string]*agentRenderItem
	itemByTurnAndID         map[string]*agentRenderItem
	lastSeq                 uint64
	pendingItemApprovals    map[string]agentPendingItemApproval
	pendingRequests         []agentproto.PendingRequest
	tokenUsage              *agentproto.TokenUsageSnapshot
	preCompactTokens        int64
	compacting              bool
	compactedAt             time.Time
	status                  string
	workingNotified         bool
	contentSeq              uint64
	renderEpoch             uint64
	hydration               agentSessionHydrateState
	turnCache               agentSessionTurnCache
	cacheDirty              bool
	turnStatus              map[string]string
	turnServerItemCount     map[string]int
	truncated               bool
	olderPull               agentSessionOlderPullState
	activeTurnID            string
	sideChatCompletedTurnID string
	turnError               string
	turnErrorResetAt        string
	turnErrorActionURL      string
	interrupted             bool
	disclosures             agentSessionDisclosureState
	copiedAt                time.Time
	savedPane               agentSessionSavedPaneState
	turnDiff                string
	goal                    *agentproto.GoalState
	orchestrator            *agentproto.OrchestratorState
	schedUI                 agentSessionSchedUIState
	warnings                []string
	modelReroute            string
	promptSuggestion        *agentproto.PromptSuggestion
	latestTurnID            string
	rewindInFlight          int
	diagTraceSig            map[string]string
	diagStaleTools          map[string]time.Time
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

func (sv *agentSessionView) setTurnError(msg, resetAt, actionURL string) {
	if sv == nil {
		return
	}
	sv.turnError = msg
	sv.turnErrorResetAt = strings.TrimSpace(resetAt)
	sv.turnErrorActionURL = strings.TrimSpace(actionURL)
}

func (sv *agentSessionView) clearTurnError() {
	if sv == nil {
		return
	}
	sv.turnError = ""
	sv.turnErrorResetAt = ""
	sv.turnErrorActionURL = ""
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
	cosmos                   cosmosDirectorState
	emptyFluid               onboardingFluidState
	compFocus                paneComposerFocusState
	transUI                  paneTranslationState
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

type agentThumbEntry struct {
	loaded       bool
	loading      bool
	revalidating bool
	ok           bool
	isPreview    bool
	remoteSID    string
	remotePath   string
	src          ui.ImageSource
	gifData      []byte
	w            int
	h            int
	origW        int
	origH        int
	size         int64
	contentHash  [32]byte
	hasHash      bool
	checkedAt    time.Time
	lastUsedAt   time.Time
}

// codexImagePreview holds the image shown in the workspace lightbox shared by
// chat attachments and file preview panes.
type agentImagePreview struct {
	open             bool
	inSettingsWindow bool
	src              ui.ImageSource
	label            string
	width            int
	height           int
	size             int64
	zoom             float32
	scroll           ui.ScrollState
	gifPlayer        *ui.VideoPlayer
	cancelGIF        func()
	cancelFullRes    func()
	upgradingFullRes bool
	editTarget       *agentImageEditTarget
}

// agentVideoPreview holds the video shown in the workspace lightbox/fullscreen
// overlay shared by inline Markdown videos and split file preview panes.
type agentVideoPreview struct {
	open           bool
	title          string
	path           string
	modTime        time.Time
	size           int64
	blockID        string
	baseDir        string
	player         *ui.VideoPlayer
	borrowedInline bool
	borrowedReturn func(muted, loop bool)
	fullscreen     bool
	errMsg         string
	muted          bool
	loop           bool
}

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
	scheduledTasks       map[string]*scheduledTasksServerState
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
			projectFilterIDs: make(map[string]bool),
			machineFilterIDs: make(map[string]bool),
		},
		paletteNav: agentPaletteNavState{
			navIndex: -1,
		},
		statCaches: agentFrontendCaches{
			codeLinkStatCache:       make(map[string]bool),
			remoteCodeLinkStatCache: make(map[string]*agentRemoteStatEntry),
			gitBranchCache:          make(map[string]*agentGitBranchEntry),
			gitSummaryCache:         make(map[string]*agentGitSummaryEntry),
			imageThumbCache:         make(map[string]*agentThumbEntry),
			skillsByProject:         make(map[string][]agentproto.SkillMeta),
			skillsLoading:           make(map[string]bool),
			skillsCacheGen:          make(map[string]uint64),
			runtimeModeLimits:       make(map[string]*agentRuntimeModeLimitEntry),
			audioMetaCache:          make(map[string]agentAudioMeta),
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
