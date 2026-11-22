package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/locales"
)

const agentMaxClientOutputBytes = 64 * 1024

const (
	// codexAttachTimeout bounds one codex.session.attach round trip. It stays
	// longer than the server's internal 15s hydrate budget so the server's
	// descriptive error can reach the UI before the client gives up.
	agentAttachTimeout = 20 * time.Second
	// codexAttachMaxAttempts is the total number of hydration attempts
	// (initial try plus automatic retries) before asking the user to retry.
	agentAttachMaxAttempts = 3
	agentAttachRetryDelay  = 900 * time.Millisecond
)

type agentPendingReplace struct {
	Start int
	End   int
	Text  string
}

type agentPaneDraft struct {
	draft            string
	modelOverride    string
	effortOverride   string
	sandboxOverride  string
	scrollY          float32
	pinnedBottom     bool
	attachments      []string
	media            []agentsvc.MediaInput
	selectedSkills   []agentsvc.SkillInput
	mentions         []agentsvc.MentionInput
	reqQuestionIdx   int
	reqActiveID      string
	reqScopeSession  bool
	reqDraftAnswers  map[string][]string
	reqOtherSelected map[string]bool
	reqOtherText     map[string]string
	reqMultiSelect   map[string]bool
}

type agentRenderItem struct {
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
	Actions        []agentsvc.CommandActionMeta
	Changes        []agentsvc.FileChangeMeta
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
	Background          bool
	Attachments         []string
	Media               []agentsvc.MediaInput
	Skills              []agentsvc.SkillInput
	Mentions            []agentsvc.MentionInput
	Citations           *agentsvc.MemoryCitationMeta
	Subagents           []agentsvc.SubagentStateMeta
	SchedulerEvent      *agentsvc.SchedulerEventMeta
	ApprovalOutcome     string
	HandlerAttribution  string
	CompactedFromTokens int64
	CompactedToTokens   int64
	DetailTruncated     bool
	HasDetail           bool
	DetailLoading       bool
	DetailError         bool
	StartedAt           time.Time
	uiKey               string
	optimistic          bool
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
	items                      []*agentRenderItem
	itemByID                   map[string]*agentRenderItem
	itemByTurnAndID            map[string]*agentRenderItem
	lastSeq                    uint64
	pendingItemApprovals       map[string]agentPendingItemApproval
	pendingRequests            []agentsvc.PendingRequest
	tokenUsage                 *agentsvc.TokenUsageSnapshot
	preCompactTokens           int64
	compacting                 bool
	compactedAt                time.Time
	status                     string
	contentSeq                 uint64
	hydrated                   bool
	needsHydrate               bool
	hydrating                  bool
	hydrateAttempt             int
	hydrateError               bool
	attachInFlight             bool
	attachSeq                  uint64
	truncated                  bool
	olderBusy                  bool
	olderError                 bool
	olderUnsupportedGen        uint64
	pullUnsupportedGen         uint64
	activeItemPulls            int
	turnOmitted                map[string]*agentTurnOmittedState
	oldestLoadedTurnID         string
	activeTurnID               string
	sideChatCompletedTurnID    string
	turnError                  string
	retryNotice                string
	retryAttempt               int
	retryMax                   int
	interrupted                bool
	expandedThoughts           map[string]bool
	timelineGroups             map[string]*agentTimelineGroupState
	workedFor                  map[string]bool
	answeredUserInputs         map[string]agentAnsweredUserInput
	expandedUserMsgs           map[string]bool
	userMsgOverflow            map[string]bool
	userMsgMeasured            map[string]bool
	expandedTools              map[string]bool
	expandedToolFull           map[string]bool
	toolCompactHeights         map[string]float32
	toolScrolls                map[string]*ui.ScrollState
	toolNavOpen                map[string]*bool
	toolSectionOffsets         map[string][]float32
	disclosureExpandSeq        uint64
	turnDurationMs             map[string]int64
	turnCompletedAtMs          map[string]int64
	traceWasRunning            map[string]bool
	traceCompletedAt           map[string]time.Time
	traceLiveElapsedMs         map[string]int64
	traceAutoInherited         map[string]bool
	copiedItemID               string
	copiedAt                   time.Time
	copiedToolKey              string
	copiedToolAt               time.Time
	savedDraft                 string
	savedModelOverride         string
	savedEffortOverride        string
	savedSandboxOverride       string
	savedScrollY               float32
	savedPinnedBottom          bool
	savedAttachments           []string
	savedMedia                 []agentsvc.MediaInput
	savedSelectedSkills        []agentsvc.SkillInput
	savedMentions              []agentsvc.MentionInput
	savedReqQuestionIdx        int
	savedReqActiveID           string
	savedReqScopeSession       bool
	savedReqDraftAnswers       map[string][]string
	savedReqOtherSelected      map[string]bool
	savedReqOtherText          map[string]string
	savedReqMultiSelect        map[string]bool
	hasSavedPaneState          bool
	turnDiff                   string
	goal                       *agentsvc.GoalState
	orchestrator               *agentsvc.OrchestratorState
	orchestratorSoftGateNotice string
	orchestratorPaneUI         *orchestratorPaneUIState
	wireInspectorUI            *wireInspectorUIState
	schedulerEvents            []agentsvc.SchedulerEventMeta
	swarmBoard                 *agentSwarmBoardView
	swarmBoardUI               *swarmBoardUIState
	swarmDeltaInFlight         bool
	swarmDeltaRequestedZero    bool
	swarmDeltaLastAfterSeq     int64
	warnings                   []string
	modelReroute               string
	promptSuggestion           *agentsvc.PromptSuggestion
	latestTurnID               string
	rewindInFlight             int
	diagTraceSig               map[string]string
	diagStaleTools             map[string]time.Time
	queuedTurns                []agentsvc.QueuedTurn
	queueEventSeq              uint64
	queueOpInFlight            map[string]bool
	optQueueActions            map[string]string
	optQueueActionBlock        map[string]string

	turnMetaCacheSeq    uint64
	turnMetaCacheLen    int
	turnMetaFirst       *agentRenderItem
	turnMetaLast        *agentRenderItem
	turnFirstUserPtr    map[string]*agentRenderItem
	turnFirstUserID     map[string]string
	turnStartMsCache    map[string]int64
	turnStepSumMsCache  map[string]int64
	turnHasSteerCache   map[string]bool
	turnHasFinalCache   map[string]bool
	turnRelayChainCache map[string][]string
	turnRealUserCache   map[string]bool
	turnTrailingRootID  string
	cachedTurnsSeq      uint64
	cachedTurnsLen      int
	cachedTurnsFirst    *agentRenderItem
	cachedTurnsLast     *agentRenderItem
	cachedTurnsActiveID string
	cachedDisplayTurns  [][]agentTurnSegment
	cachedTraceSeq      uint64
	cachedTraceLen      int
	cachedTraceFirst    *agentRenderItem
	cachedTraceLast     *agentRenderItem
	cachedTraceActiveID string
	cachedTraceStatus   string
	cachedTraceSummary  map[string]agentTurnTraceSummary
	cachedTraceGroups   map[string][]agentTimelineGroup
}

type agentMdOptsKey struct {
	inited          bool
	dark            bool
	uiFont          string
	monoFont        string
	fontSize        float32
	lineHeight      float32
	blockID         string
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

type agentPaneView struct {
	draft                     string
	scroll                    ui.ScrollState
	composerH                 float32
	lastMaxY                  float32
	lastViewportH             float32
	lastSessionID             string
	lastContentSeq            uint64
	lastDisclosureSeq         uint64
	prependAnchor             bool
	prependAnchorY            float32
	prependAnchorMaxY         float32
	holdScrollFrames          int
	disclosureAnimating       bool
	streamingActive           bool
	pendingChipLabel          string
	pendingChipError          bool
	pinnedBottom              bool
	engineOverride            string
	modelOverride             string
	effortOverride            string
	sandboxOverride           string
	composerSelProject        string
	composerSelApplied        composerProjectSelection
	targetProjectID           string
	projectPickerVal          string
	cosmos                    cosmosDirectorState
	emptyFluid                onboardingFluidState
	creatingSession           bool
	creatingProjectID         string
	creatingModel             string
	creatingEffort            string
	creatingSandbox           string
	creatingOptItem           *agentRenderItem
	creatingSessionView       *agentSessionView
	composerHandle            ui.Handle
	composerFocusBind         bool
	composerFocused           bool
	composerExpanded          bool
	touchFocusTracked         bool
	touchFocusAnchorY         float32
	composerPtrOver           bool
	composerPtrX              float32
	composerPtrY              float32
	composerPtrMovedAt        time.Time
	composerPtrSettled        bool
	modelPickerOpen           bool
	modelPickerOpenedAt       time.Time
	modelPickerQuery          string
	modelPickerFavOnly        bool
	modelPickerScope          string
	modelPickerStageChangedAt time.Time
	modelPickerExpanded       bool
	modelListOpen             bool
	pendingOrchestrationID    string
	lastSendAt                time.Time
	turnMinimapY              []float32
	turnMinimapLabels         []string
	lastRenderedEffort        string
	prevRenderedEffort        string
	lastRenderedEffortSess    string
	lastRenderedEffortLoc     string
	effortChangedAt           time.Time
	effortSlider              agentEffortSliderState
	fastMode                  bool
	fastModeInited            bool
	attachments               []string
	media                     []agentsvc.MediaInput
	micDenied                 bool
	micDeniedMsg              string
	selectedSkills            []agentsvc.SkillInput
	mentions                  []agentsvc.MentionInput
	skillCard                 agentSkillCardState
	composerTriggerKind       string // "", "@", "$", "/"
	composerTriggerStart      int
	composerTriggerEnd        int
	composerTriggerQuery      string
	composerTriggerIdx        int
	composerTriggerShown      string
	fileHits                  []agentsvc.FuzzyFileHit
	fileSearchLoading         bool
	fileSearchSeq             uint64
	pendingTextReplace        *agentPendingReplace
	reqQuestionIdx            int
	reqActiveID               string
	reqScopeSession           bool
	reqDraftAnswers           map[string][]string
	reqOtherSelected          map[string]bool
	reqOtherText              map[string]string
	reqMultiSelect            map[string]bool
	reqSubmitting             bool
	contextPopoverOpen        bool
	creationPopoverOpen       bool
	workspacePopoverOpen      bool
	workspacePopoverOpenedAt  time.Time
	workspacePopoverView      string // "", "env", "open_in", "script_form", "branches", "git_menu", "git_action"
	wsEnvQuery                string
	wsBranchQuery             string
	wsBranches                []kongd.FSGitBranchItem
	wsBranchesLoading         bool
	wsBranchesErr             string
	wsBranchesRoot            string
	wsCheckoutBusy            bool
	wsScriptEditID            string
	wsScriptName              string
	wsScriptCmd               string
	wsScriptErr               string
	wsScriptBusy              bool
	wsGitActionMode           string // "commit_push", "commit", "create_pr"
	wsGitMsg                  string
	wsGitMsgDirty             bool
	wsGitMsgGenLoading        bool
	wsGitMsgGenKey            string
	wsGitStageAll             bool
	wsPRTitle                 string
	wsPRBase                  string
	wsPRDraft                 bool
	wsGitBusy                 bool
	wsGitErr                  string
	tdOpenMenu                string // "", "env", "open_in", "scripts", "branch", "git_actions", "visibility"
	tdEnvMenuOpen             bool
	tdOpenInMenuOpen          bool
	tdScriptsMenuOpen         bool
	tdBranchMenuOpen          bool
	tdGitActionsMenuOpen      bool
	tdVisibilityMenuOpen      bool
	tdStartFromRemote         bool
	tdScriptModalOpen         bool
	tdScriptIcon              string
	tdScriptDeleteConfirm     bool
	tdCommitDialogOpen        bool
	tdCommitEditFiles         bool
	tdCommitExcluded          map[string]bool
	tdCardScroll              ui.ScrollState
	tdCommitFilesScroll       ui.ScrollState
	tdBranchScroll            ui.ScrollState
	reviewPopoverOpen         bool
	reviewError               string
	reviewOpenedAt            time.Time
	reviewTargetKind          string
	reviewBranch              string
	reviewCommitSHA           string
	reviewInstructions        string
	mdOptsLight               *markdown.Options
	mdOptsDark                *markdown.Options
	traceMdOptsLight          *markdown.Options
	traceMdOptsDark           *markdown.Options
	cardMdOptsLight           *markdown.Options
	cardMdOptsDark            *markdown.Options
	mdOptsKeyLight            agentMdOptsKey
	mdOptsKeyDark             agentMdOptsKey
	traceMdOptsKeyLight       agentMdOptsKey
	traceMdOptsKeyDark        agentMdOptsKey
	cardMdOptsKeyLight        agentMdOptsKey
	cardMdOptsKeyDark         agentMdOptsKey
	mdFrameServices           ui.Services
	mdFrameTx                 locales.Messages
	codeLinkCacheRoot         string
	codeLinkCacheRemoteFS     bool
	codeLinkCache             map[string]agentCodeLinkCacheEntry
	citationMessageIDs        map[uint64]string
	citationMessageElementIDs map[string]uint64
	itemBounds                map[string]ui.Rect
	chatViewportBounds        ui.Rect
	chatColHandle             ui.Handle
	chatColID                 uint64
	hasChatSelection          bool
	turnHeights               map[string]float32
	turnHeightSegCounts       map[string]int
	turnHeightsW              float32
	turnHeightsFontSize       float32
	turnHeightsLineHeight     float32
	turnHeightsDiscSeq        uint64
	turnHeightsToggleSig      int
	turnHeightsTouch          bool
	seenTurnKeys              map[string]int
	seenTraceKeys             map[string]int
	seenAnswered              map[string]bool
	lastRenderedScrollY       float32
	scrollMoving              bool
	citationSelection         *agentCitationSelection
	citationPendingReveal     *assistantCitation
	citationHighlight         assistantCitation
	citationHighlightUntil    time.Time
	citationComment           *agentCitationCommentState
	citationCommentHandle     ui.Handle
	composerCitationRects     []ui.Rect
}

type agentGitBranchEntry struct {
	branch    string
	isRepo    bool
	checkedAt time.Time
	loading   bool
}

type agentGitSummaryEntry struct {
	summary   kongd.FSGitSummaryOutput
	checkedAt time.Time
	loading   bool
	err       string
	gen       uint64
}

type agentThumbEntry struct {
	loaded  bool
	loading bool
	ok      bool
	src     ui.ImageSource
	gifData []byte
	w       int
	h       int
	size    int64
}

// codexImagePreview holds the image shown in the workspace lightbox shared by
// chat attachments and file preview panes.
type agentImagePreview struct {
	open      bool
	src       ui.ImageSource
	label     string
	width     int
	height    int
	size      int64
	zoom      float32
	scroll    ui.ScrollState
	gifPlayer *ui.VideoPlayer
	cancelGIF func()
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
	index agentsvc.IndexSnapshot
	// indexLoaded reports that the local server's codex index has arrived
	// since the last connect. Until then the session list is empty, so
	// restart policies must not treat that emptiness as "no running turns".
	indexLoaded           bool
	daemon                agentsvc.DaemonStatus
	daemonLoaded          bool
	daemonLoading         bool
	daemonErr             string
	antigravity           agentsvc.AntigravityStatus
	antigravityLoaded     bool
	antigravityLoading    bool
	antigravityErr        string
	antigravityCallbackIn string
	antigravityAutoOpened string
	agySettings           antigravitySettingsFormState
	claude                agentsvc.ClaudeStatus
	claudeLoaded          bool
	claudeLoading         bool
	claudeErr             string
	claudeSettings        claudeSettingsFormState
	sessions              map[string]*agentSessionView
	panes                 map[string]*agentPaneView
	collapsedProjects     map[string]bool
	selectedProjectID     string
	renamingSessionID     string
	renamingSessionSource string
	renameOriginalTitle   string
	renameDraft           string
	searchQuery           string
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
	machineFilterID           string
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
	workingExpanded         bool
	olderExpanded           bool
	settledExpanded         bool
	sidebarRecentSessionID  string
	sidebarRecentPosition   int
	sidebarListScroll       ui.ScrollState
	sidebarSearchScroll     ui.ScrollState
	rollbackConfirm         agentRollbackConfirm
	sideChatDeleteConfirm   agentSideChatDeleteConfirm
	imagePreview            agentImagePreview
	paletteOpen             bool
	paletteQuery            string
	paletteHighlight        int
	palettePreferCommands   bool
	paletteInputHandle      ui.Handle
	palettePendingFocus     bool
	// paletteShown is the entry scrolled into view as the highlight moved
	// to it, and paletteShownQuery the query it was found under: the entry
	// highlighted then scrolls into view once, so the wheel scrolls on
	// past it, and the first entry again as the query changes.
	paletteShown           string
	paletteShownQuery      string
	hoveredSessionID       string
	hoveredProjectID       string
	sidebarHoverCardID     string
	sidebarHoverCardSince  time.Time
	sidebarHoverCardAnchor ui.Handle
	navHistory             []workspaceNavEntry
	navIndex               int
	navApplying            bool
	swipeDir               int // -1 back, +1 forward, 0 idle
	swipeDist              float32
	swipeY                 float32
	swipeTime              time.Time
	swipeLocked            bool
	swipeIgnored           bool
	attached               map[string]bool
	opSeq                  uint64
	codeLinkStatCache      map[string]bool
	gitBranchCache         map[string]*agentGitBranchEntry
	gitSummaryCache        map[string]*agentGitSummaryEntry
	imageThumbCache        map[string]*agentThumbEntry
	skillsByProject        map[string][]agentsvc.SkillMeta
	skillsLoading          map[string]bool
	reqInFlight            map[string]bool
	queueDecks             map[string]*agentQueueDeckUIState
	pendingOps             map[string]agentPendingOp
	actionNotices          map[string]agentActionNotice
	stateDir               string
	localSvc               localAgentService
	localOptimistic        int
	cosmosSeedOverride     uint64
	voiceRecorderFactory   func() agentVoiceRecorder
	voice                  agentVoiceState
	audioPlayback          agentAudioPlaybackState
	audioMetaMu            sync.Mutex
	audioMetaCache         map[string]agentAudioMeta
	binary                 agentsvc.CodexBinaryState
	binaryLoaded           bool
	binaryLoading          bool
	binaryReqBusy          bool
	binaryModeDraft        string
	binaryCustomPathDraft  string
	binaryPathDirty        bool
	binaryCopiedUntil      time.Time
	binaryConfirmOpen      bool
	binaryConfirmCancel    ui.Handle
	restartContinueSent    map[string]int64
	agyBinary              agentsvc.CodexBinaryState
	agyBinaryLoaded        bool
	agyBinaryLoading       bool
	agyBinaryReqBusy       bool
	agyConfirmOpen         bool
	agyConfirmCancel       ui.Handle
	extBinaries            map[string]agentsvc.CodexBinaryState
	extBinaryLoaded        map[string]bool
	extBinaryReqBusy       map[string]bool
	extBinaryLoading       bool
	extConfirmOpen         bool
	extConfirmCancel       ui.Handle
	extConfirmDriver       string
	extMoreExpanded        bool
	kongCLI                agentsvc.KongCLICommandState
	kongCLILoaded          bool
	kongCLILoading         bool
	kongCLIReqBusy         bool
	kongCLIErrText         string
	binarySettingsScroll   ui.ScrollState
	binaryDispatchMain     func(func())
	dismissedSuggestions   map[string]bool
	experimentalSyncSeq    uint64
	sidebarRefresh         ui.RefreshState
	sidebarRefreshSeq      uint64
	profiles               []agentsvc.ExecutionProfile
}

func newAgentFrontendState() agentFrontendState {
	return agentFrontendState{
		sessions:             make(map[string]*agentSessionView),
		panes:                make(map[string]*agentPaneView),
		collapsedProjects:    make(map[string]bool),
		projectFilterIDs:     make(map[string]bool),
		navIndex:             -1,
		attached:             make(map[string]bool),
		codeLinkStatCache:    make(map[string]bool),
		gitBranchCache:       make(map[string]*agentGitBranchEntry),
		gitSummaryCache:      make(map[string]*agentGitSummaryEntry),
		imageThumbCache:      make(map[string]*agentThumbEntry),
		skillsByProject:      make(map[string][]agentsvc.SkillMeta),
		skillsLoading:        make(map[string]bool),
		reqInFlight:          make(map[string]bool),
		pendingOps:           make(map[string]agentPendingOp),
		actionNotices:        make(map[string]agentActionNotice),
		audioMetaCache:       make(map[string]agentAudioMeta),
		extBinaries:          make(map[string]agentsvc.CodexBinaryState),
		extBinaryLoaded:      make(map[string]bool),
		extBinaryReqBusy:     make(map[string]bool),
		dismissedSuggestions: make(map[string]bool),
		restartContinueSent:  make(map[string]int64),
	}
}

func newAgentSessionView() *agentSessionView {
	return &agentSessionView{
		itemByID:           make(map[string]*agentRenderItem),
		itemByTurnAndID:    make(map[string]*agentRenderItem),
		expandedThoughts:   make(map[string]bool),
		expandedTools:      make(map[string]bool),
		expandedToolFull:   make(map[string]bool),
		toolCompactHeights: make(map[string]float32),
		toolScrolls:        make(map[string]*ui.ScrollState),
		toolNavOpen:        make(map[string]*bool),
		toolSectionOffsets: make(map[string][]float32),
		turnDurationMs:     make(map[string]int64),
		turnCompletedAtMs:  make(map[string]int64),
	}
}

func (s *agentFrontendState) ensureSessionView(sessionID string) *agentSessionView {
	sv := s.sessions[sessionID]
	if sv == nil {
		sv = newAgentSessionView()
		s.sessions[sessionID] = sv
	}
	return sv
}

func agentTurnItemMapKey(turnID, itemID string) string {
	if itemID == "" {
		return ""
	}
	if turnID == "" {
		return ":" + itemID
	}
	return turnID + "\x00" + itemID
}

func agentItemKey(it *agentRenderItem) string {
	if it == nil {
		return ""
	}
	if it.uiKey != "" {
		return it.uiKey
	}
	if it.ID != "" {
		it.uiKey = it.ID
	}
	return it.uiKey
}

func (sv *agentSessionView) indexRenderItem(it *agentRenderItem) {
	if sv == nil || it == nil {
		return
	}
	if it.ID == "" {
		_ = agentItemKey(it)
		return
	}
	if sv.itemByID == nil {
		sv.itemByID = make(map[string]*agentRenderItem)
	}
	if sv.itemByTurnAndID == nil {
		sv.itemByTurnAndID = make(map[string]*agentRenderItem)
	}
	if it.uiKey == "" {
		if existing := sv.itemByID[it.ID]; existing != nil && existing != it &&
			existing.TurnID != "" && it.TurnID != "" && existing.TurnID != it.TurnID {
			it.uiKey = it.TurnID + ":" + it.ID
		} else {
			it.uiKey = it.ID
		}
	}
	sv.itemByID[it.ID] = it
	if it.TurnID != "" {
		sv.itemByTurnAndID[agentTurnItemMapKey(it.TurnID, it.ID)] = it
	}
	sv.itemByTurnAndID[agentTurnItemMapKey("", it.ID)] = it
}

func (sv *agentSessionView) unindexRenderItemID(turnID, itemID string) {
	if sv == nil || itemID == "" {
		return
	}
	if sv.itemByID != nil {
		delete(sv.itemByID, itemID)
	}
	if sv.itemByTurnAndID != nil {
		if turnID != "" {
			delete(sv.itemByTurnAndID, agentTurnItemMapKey(turnID, itemID))
		}
		delete(sv.itemByTurnAndID, agentTurnItemMapKey("", itemID))
	}
}

func (sv *agentSessionView) lookupRenderItem(turnID, itemID string) *agentRenderItem {
	if sv == nil || itemID == "" {
		return nil
	}
	if sv.itemByTurnAndID != nil {
		if turnID != "" {
			if hit := sv.itemByTurnAndID[agentTurnItemMapKey(turnID, itemID)]; hit != nil {
				return hit
			}
			// Fall back to an item without a TurnID (e.g. optimistic item before turn_started).
			if unscoped := sv.itemByTurnAndID[agentTurnItemMapKey("", itemID)]; unscoped != nil && (unscoped.TurnID == "" || unscoped.TurnID == turnID) {
				return unscoped
			}
		} else if hit := sv.itemByTurnAndID[agentTurnItemMapKey("", itemID)]; hit != nil {
			return hit
		}
	}
	if sv.itemByID != nil {
		if hit := sv.itemByID[itemID]; hit != nil && (turnID == "" || hit.TurnID == "" || hit.TurnID == turnID) {
			return hit
		}
	}
	return nil
}

func (sv *agentSessionView) isToolExpanded(it *agentRenderItem) bool {
	if sv == nil || it == nil || len(sv.expandedTools) == 0 {
		return false
	}
	if k := agentItemKey(it); k != "" && sv.expandedTools[k] {
		return true
	}
	return it.ID != "" && sv.expandedTools[it.ID]
}

func (sv *agentSessionView) setToolExpanded(it *agentRenderItem, expanded bool) {
	if sv == nil || it == nil {
		return
	}
	if sv.expandedTools == nil {
		sv.expandedTools = make(map[string]bool)
	}
	if k := agentItemKey(it); k != "" {
		sv.expandedTools[k] = expanded
	}
	if it.ID != "" {
		sv.expandedTools[it.ID] = expanded
	}
}

func (sv *agentSessionView) isToolFullExpanded(it *agentRenderItem) bool {
	if sv == nil || it == nil || len(sv.expandedToolFull) == 0 {
		return false
	}
	if k := agentItemKey(it); k != "" && sv.expandedToolFull[k] {
		return true
	}
	return it.ID != "" && sv.expandedToolFull[it.ID]
}

func (sv *agentSessionView) setToolFullExpanded(it *agentRenderItem, full bool) {
	if sv == nil || it == nil {
		return
	}
	if sv.expandedToolFull == nil {
		sv.expandedToolFull = make(map[string]bool)
	}
	k := agentItemKey(it)
	if full {
		if k != "" {
			sv.expandedToolFull[k] = true
		}
		if it.ID != "" {
			sv.expandedToolFull[it.ID] = true
		}
	} else {
		if k != "" {
			delete(sv.expandedToolFull, k)
		}
		if it.ID != "" {
			delete(sv.expandedToolFull, it.ID)
		}
	}
}

func (sv *agentSessionView) toolScrollState(itemID string) *ui.ScrollState {
	if sv.toolScrolls == nil {
		sv.toolScrolls = make(map[string]*ui.ScrollState)
	}
	st := sv.toolScrolls[itemID]
	if st == nil {
		st = &ui.ScrollState{}
		sv.toolScrolls[itemID] = st
	}
	return st
}

func (sv *agentSessionView) toolNavOpenPtr(navKey string) *bool {
	if sv.toolNavOpen == nil {
		sv.toolNavOpen = make(map[string]*bool)
	}
	ptr := sv.toolNavOpen[navKey]
	if ptr == nil {
		b := false
		ptr = &b
		sv.toolNavOpen[navKey] = ptr
	}
	return ptr
}

func (sv *agentSessionView) toggleToolNav(navKey string) {
	ptr := sv.toolNavOpenPtr(navKey)
	next := !*ptr
	if next {
		for _, other := range sv.toolNavOpen {
			if other != nil {
				*other = false
			}
		}
	}
	*ptr = next
}

func (sv *agentSessionView) closeToolNavsForItem(itemID string) {
	prefix := itemID + ":"
	for k, ptr := range sv.toolNavOpen {
		if strings.HasPrefix(k, prefix) && ptr != nil {
			*ptr = false
		}
	}
	delete(sv.toolSectionOffsets, itemID)
}

func (sv *agentSessionView) setToolSectionOffsets(itemID string, offsets []float32) {
	if sv.toolSectionOffsets == nil {
		sv.toolSectionOffsets = make(map[string][]float32)
	}
	cp := make([]float32, len(offsets))
	copy(cp, offsets)
	sv.toolSectionOffsets[itemID] = cp
}

func (sv *agentSessionView) getToolSectionOffset(itemID string, idx int) float32 {
	if sv.toolSectionOffsets == nil {
		return 0
	}
	offs := sv.toolSectionOffsets[itemID]
	if idx < 0 || idx >= len(offs) || offs[idx] < 0 {
		return 0
	}
	return offs[idx]
}

func (s *agentFrontendState) ensurePaneView(blockID string) *agentPaneView {
	pv := s.panes[blockID]
	if pv == nil {
		pv = &agentPaneView{
			pinnedBottom: true,
		}
		s.panes[blockID] = pv
	}
	return pv
}

func (a *app) agentUserProjects() []agentsvc.Project {
	out := make([]agentsvc.Project, len(a.agent.index.Projects))
	copy(out, a.agent.index.Projects)
	return out
}

func (a *app) agentFindProject(projectID string) (agentsvc.Project, bool) {
	for _, p := range a.agent.index.Projects {
		if p.ID == projectID {
			return p, true
		}
	}
	return agentsvc.Project{}, false
}

func (a *app) agentFindSession(sessionID string) (agentsvc.Session, bool) {
	if sessionID == "" {
		return agentsvc.Session{}, false
	}
	for _, s := range a.agent.index.Sessions {
		if s.ID == sessionID {
			return s, true
		}
	}
	return agentsvc.Session{}, false
}

func (a *app) setAgentSessionStatus(sessionID, status, lastError string) {
	if sessionID == "" || status == "" {
		return
	}
	nowMs := time.Now().UnixMilli()
	visibleActive := !a.backgrounded && !a.screensaver.open && !a.onboarding.open && a.activeSidebarSessionID(nil) == sessionID
	for i := range a.agent.index.Sessions {
		if a.agent.index.Sessions[i].ID == sessionID {
			s := &a.agent.index.Sessions[i]
			wasRunning := s.Status == "running"
			s.Status = status
			s.LastError = lastError
			if status == "running" {
				if s.TurnStartedAt == nil {
					t := nowMs
					s.TurnStartedAt = &t
				}
				s.SettledAt = nil
				s.HasUnread = false
			} else {
				if status != "idle" || s.BackgroundTaskCount <= 0 {
					s.TurnStartedAt = nil
				}
				if status == "interrupted" || visibleActive {
					s.HasUnread = false
				} else if (wasRunning || status == "error") && !s.IsHiddenChild() {
					s.HasUnread = true
				}
			}
			break
		}
	}
	if status != "running" {
		a.clearActivityIfPresent(agentWorkingActivityID(sessionID))
		a.maybeApplyUpdateWhenIdle()
	}
}

func (a *app) agentSessionsForProject(projectID string) []agentsvc.Session {
	var out []agentsvc.Session
	for _, s := range a.agent.index.Sessions {
		if s.ProjectID == projectID {
			out = append(out, s)
		}
	}
	return out
}

func (a *app) onAgentServerConnected(bootIndex agentsvc.IndexSnapshot, sameEpoch bool) {
	a.recordLocalAgentIndex(bootIndex)
	// Clear prior local attach set because reconnect establishes a fresh WebSocket subscription state.
	for id := range a.agent.attached {
		if ownerSID, _ := splitServerEntityID(id); ownerSID == localServerID {
			delete(a.agent.attached, id)
		}
	}
	for pid := range a.agent.skillsLoading {
		if ownerSID, _ := splitServerEntityID(pid); ownerSID == localServerID {
			delete(a.agent.skillsLoading, pid)
		}
	}
	clear(a.agent.reqInFlight)
	for id, sv := range a.agent.sessions {
		if sv == nil {
			continue
		}
		if ownerSID, _ := splitServerEntityID(id); ownerSID == localServerID {
			sv.attachInFlight = false
			sv.hydrating = false
			if sameEpoch && sv.hydrated {
				sv.needsHydrate = false
			} else {
				sv.lastSeq = 0
				if sv.hydrated {
					sv.needsHydrate = true
				}
			}
		}
	}
	a.refreshCodexStatusAsync()
	a.refreshClaudeStatusAsync()
	a.refreshAntigravityStatusAsync()
	a.refreshIntegrationsRuntimesAsync()
	a.refreshAgentExperimentalStatusAsync()
	a.syncAgentAttachments()
	if !sameEpoch {
		a.agentAutoContinueRestartedSessions(localServerID)
	}
	a.invalidateAllWindows()
	// The index is now available, so a server update held back during the
	// cold-start window can be evaluated against real session state.
	a.maybeAdvanceServerUpdate()
}

func (a *app) onAgentServerDisconnected() {
	a.agent.indexLoaded = false
	for id := range a.agent.attached {
		if ownerSID, _ := splitServerEntityID(id); ownerSID == localServerID {
			delete(a.agent.attached, id)
		}
	}
	for pid := range a.agent.skillsLoading {
		if ownerSID, _ := splitServerEntityID(pid); ownerSID == localServerID {
			delete(a.agent.skillsLoading, pid)
		}
	}
	clear(a.agent.reqInFlight)
	a.clearAgentPendingOps()
	a.clearAgentActionNotices()
	for id, sv := range a.agent.sessions {
		if sv == nil {
			continue
		}
		if ownerSID, _ := splitServerEntityID(id); ownerSID == localServerID {
			sv.attachInFlight = false
			sv.hydrating = false
			if sv.hydrated {
				sv.needsHydrate = true
			}
		}
	}
	a.resetInFlightAgentM2State()
	a.agent.daemon.Running = false
	a.agent.antigravity.Running = false
}

func (a *app) handleAgentServerEvent(evType string, raw json.RawMessage) bool {
	switch evType {
	case "agent_index_changed":
		var snap agentsvc.IndexSnapshot
		if json.Unmarshal(raw, &snap) == nil {
			prevLocalRev := a.agent.index.Revision
			if a.hasRemoteHosts() {
				a.hub.mu.RLock()
				prevLocalRev = a.hub.localAgentIndex.Revision
				a.hub.mu.RUnlock()
			}
			if snap.Revision > 0 && snap.Revision < prevLocalRev {
				return false
			}
			a.recordLocalAgentIndex(snap)
			a.pruneStaleBlockSessions()
			a.syncAgentAttachments()
			return true
		}
	case "agent_session_event":
		var sev agentsvc.SessionEvent
		if json.Unmarshal(raw, &sev) == nil {
			a.applyAgentSessionEvent(sev)
			return true
		}
	case "agent_session_events_batch":
		var batch []agentsvc.SessionEvent
		if json.Unmarshal(raw, &batch) == nil {
			for _, sev := range batch {
				a.applyAgentSessionEvent(sev)
			}
			return true
		}
	case "agent/swarmBoardDelta":
		var notif AgentSwarmBoardDeltaNotification
		if json.Unmarshal(raw, &notif) == nil && notif.SessionID != "" {
			a.applyAgentSwarmBoardDelta(notif.SessionID, notif.Delta)
			return true
		}
	case "codex_binary_changed":
		var st agentsvc.CodexBinaryState
		if json.Unmarshal(raw, &st) == nil {
			a.applyCodexBinaryState(st)
			return true
		}
	case "antigravity_binary_changed":
		var st agentsvc.CodexBinaryState
		if json.Unmarshal(raw, &st) == nil {
			a.applyAntigravityBinaryState(st)
			return true
		}
	case "antigravity_status_changed":
		var st agentsvc.AntigravityStatus
		if json.Unmarshal(raw, &st) == nil {
			a.applyAntigravityStatus(localServerID, st)
			return true
		}
	case "claude_status_changed":
		var st agentsvc.ClaudeStatus
		if json.Unmarshal(raw, &st) == nil {
			a.applyClaudeStatus(localServerID, st)
			return true
		}
	case "external_cli_changed":
		var st agentsvc.CodexBinaryState
		if json.Unmarshal(raw, &st) == nil {
			a.applyExternalCLIBinaryState(st)
			return true
		}
	case "kong_cli_changed":
		var st agentsvc.KongCLICommandState
		if json.Unmarshal(raw, &st) == nil {
			a.applyKongCLIState(st)
			return true
		}
	case "agent_experimental_changed":
		var st agentsvc.ExperimentalState
		if json.Unmarshal(raw, &st) == nil {
			a.applyAgentExperimentalState(st)
			return true
		}
	}
	return false
}

func (a *app) applyAgentIndex(snap agentsvc.IndexSnapshot) {
	a.agent.index = snap
	if len(snap.Profiles) > 0 {
		a.agent.profiles = snap.Profiles
	}
	if a.agent.selectedProjectID != "" {
		if _, ok := a.agentFindProject(a.agent.selectedProjectID); !ok {
			a.agent.selectedProjectID = ""
		}
	}
	if a.agent.selectedProjectID == "" {
		if userProjs := a.agentUserProjects(); len(userProjs) > 0 {
			a.agent.selectedProjectID = userProjs[0].ID
		}
	}
	for _, pv := range a.agent.panes {
		if pv != nil && pv.targetProjectID != "" {
			if _, ok := a.agentFindProject(pv.targetProjectID); !ok {
				pv.targetProjectID = ""
			}
		}
	}
	for pid := range a.agent.projectFilterIDs {
		if _, ok := a.agentFindProject(pid); !ok {
			delete(a.agent.projectFilterIDs, pid)
		}
	}
	for _, sess := range snap.Sessions {
		sv := a.agent.ensureSessionView(sess.ID)
		sv.status = sess.Status
		sv.orchestrator = sess.Schedulers.Orchestrator.Clone()
		if sv.orchestrator == nil || !sv.orchestrator.Enabled || !strings.EqualFold(sv.orchestrator.Phase, "execute") {
			sv.orchestratorSoftGateNotice = ""
		}
		if sess.Schedulers.Goal != nil {
			sv.goal = sess.Schedulers.Goal.Clone()
		}
		if sess.Schedulers.Swarm != nil && strings.TrimSpace(sess.Schedulers.Swarm.SwarmID) != "" && sv.swarmBoard == nil && a.hasAttachedServerForSession(sess.ID) {
			a.requestSwarmBoardDeltaOnce(sess.ID, sess.Schedulers.Swarm.SwarmID, 0)
		}
		if sess.Status != "" && sess.Status != "running" {
			a.clearActivityIfPresent(agentWorkingActivityID(sess.ID))
			sv.compacting = false
			clearAgentSessionRetry(sv)
			// The backend no longer considers this session running, so any
			// in-flight items belong to a turn that ended without a
			// turn_completed event (for example a server restart mid-turn).
			finalizeAgentStaleTurnItems(sv, sess.Status)
		}
		if sess.LastError != "" {
			sv.turnError = sess.LastError
		} else if a.agent.attached[sess.ID] && !sv.hydrateError && (sess.Status == "running" || sess.Status == "idle") {
			sv.turnError = ""
		}
	}
	a.pruneWorkspaceNavHistory()
	if a.agent.navIndex < 0 {
		a.recordWorkspaceNav()
	}
	a.markVisibleActiveSessionRead()
	a.maybeApplyUpdateWhenIdle()
}

func (a *app) activeSidebarSessionID(wl *workspaceLayout) string {
	if wl == nil {
		wl = a.ensureLayout()
	}
	win := wl.activeWindow()
	if win == nil {
		return ""
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil {
		return ""
	}
	if blk.Kind == blockKindAgentChat && blk.SessionID != "" {
		return blk.SessionID
	}
	if blk.AgentSessionID != "" {
		return blk.AgentSessionID
	}
	if chatBlk := a.primaryChatBlockInWindow(win); chatBlk != nil {
		return chatBlk.SessionID
	}
	return ""
}

func (a *app) markVisibleActiveSessionRead() {
	if a.backgrounded || a.screensaver.open || a.onboarding.open {
		return
	}
	activeID := a.activeSidebarSessionID(nil)
	if activeID == "" {
		return
	}
	if sess, ok := a.agentFindSession(activeID); ok && sess.HasUnread && sess.Status != "running" {
		a.agentMarkSessionRead(activeID)
	}
}

func (a *app) pruneStaleBlockSessions() {
	wl := a.ensureLayout()
	var staleTermSessions []string
	for _, blk := range wl.Blocks {
		if blk == nil {
			continue
		}
		if blk.Kind == blockKindTerminal && blk.AgentSessionID != "" {
			if _, ok := a.agentFindSession(blk.AgentSessionID); !ok {
				if !slices.Contains(staleTermSessions, blk.AgentSessionID) {
					staleTermSessions = append(staleTermSessions, blk.AgentSessionID)
				}
			}
		}
	}
	for k, stash := range a.term.sessionLayouts {
		a.pruneParkedSideChatPanes(k, stash)
		if sid, ok := strings.CutPrefix(k, "sess:"); ok && sid != "" {
			if _, exists := a.agentFindSession(sid); !exists {
				if !slices.Contains(staleTermSessions, sid) {
					staleTermSessions = append(staleTermSessions, sid)
				}
			}
		}
	}
	for _, sid := range staleTermSessions {
		a.closeTerminalsForSession(sid)
	}
	for _, blk := range wl.Blocks {
		if blk != nil && a.pruneSideChatTabs(blk) {
			a.closeSideChatPaneBlock(blk)
			continue
		}
		a.clearStaleChatBlockSession(blk)
	}
}

func (a *app) clearStaleChatBlockSession(blk *UIBlock) {
	if blk == nil || blk.Kind != blockKindAgentChat || blk.SessionID == "" {
		return
	}
	if _, ok := a.agentFindSession(blk.SessionID); ok {
		return
	}
	blk.SessionID = ""
	if pv := a.agent.panes[blk.ID]; pv != nil {
		pv.clearDraftAll()
		// The pane is a draft again; let the next render restore the
		// project's remembered selection instead of keeping the stale
		// binding that would skip the restore.
		pv.composerSelProject = ""
	}
}

// codexUnbindSessionPanes turns every chat pane showing sessionID back into a
// fresh draft for that session's project, so settling a session returns the
// content area to the New Session screen. Split panes parked with the session
// stay recoverable when it is reopened.
func (a *app) agentUnbindSessionPanes(sessionID string) {
	if sessionID == "" {
		return
	}
	projectID := ""
	if sess, ok := a.agentFindSession(sessionID); ok {
		projectID = sess.ProjectID
	}
	wl := a.ensureLayout()
	var targets []*UIBlock
	for _, blk := range wl.Blocks {
		if blk != nil && blk.Kind == blockKindAgentChat && blk.SessionID == sessionID {
			targets = append(targets, blk)
		}
	}
	for _, blk := range targets {
		a.switchChatBlockToDraft(blk, projectID)
	}
}

func (a *app) switchBlockSession(blk *UIBlock, sessionID string) {
	a.switchBlockSessionWithDraftProject(blk, sessionID, "")
}

func (a *app) switchChatBlockToDraft(blk *UIBlock, draftProjectID string) {
	a.switchBlockSessionWithDraftProject(blk, "", draftProjectID)
}

func (a *app) switchBlockSessionWithDraftProject(blk *UIBlock, sessionID, draftProjectID string) {
	if blk == nil || blk.Kind != blockKindAgentChat {
		return
	}
	pv := a.agent.ensurePaneView(blk.ID)
	prevSessionID := blk.SessionID
	prevOwnerKey := a.chatBlockOwnerKey(blk, prevSessionID, "")
	nextOwnerKey := a.chatBlockOwnerKey(blk, sessionID, draftProjectID)
	isCompanion := a.isCompanionBlock(blk)
	if !isCompanion && sessionID != "" {
		if s, ok := a.agentFindSession(sessionID); ok && s.IsHiddenChild() {
			isCompanion = true
		}
	}

	if blk.SessionID != sessionID && a.agentVoiceIsRecording(blk.ID) {
		a.agentCancelVoiceRecord(blk.ID)
	}
	if blk.SessionID != "" && blk.SessionID != sessionID {
		prevSV := a.agent.ensureSessionView(blk.SessionID)
		applyAgentPaneDraftToSession(prevSV, pv)
	}
	if !isCompanion && prevOwnerKey != nextOwnerKey {
		if win := a.ensureLayout().windowContainingBlock(blk.ID); win != nil {
			a.stashSessionPanesForChatBlock(win, blk, prevSessionID, prevOwnerKey)
		}
	}
	if prevSessionID != sessionID && !slices.Contains(blk.SideChatTabs, sessionID) {
		blk.SideChatTabs = nil
	}
	blk.SessionID = sessionID
	if sessionID != "" {
		sid, _ := splitServerEntityID(sessionID)
		blk.ServerID = sid
	} else if draftProjectID != "" {
		sid, _ := splitServerEntityID(draftProjectID)
		blk.ServerID = sid
	}
	if sessionID == "" {
		if draftProjectID != "" {
			pv.targetProjectID = draftProjectID
		}
		a.saveComposerSelectionIfChanged(pv)
		pv.composerSelProject = ""
		pv.clearDraftAll()
		pv.pinnedBottom = true
		pv.holdScrollFrames = 0
		pv.disclosureAnimating = false
		pv.scroll.Y = math.MaxFloat32
		if !isCompanion && prevOwnerKey != nextOwnerKey {
			if win := a.ensureLayout().windowContainingBlock(blk.ID); win != nil {
				a.restoreSessionPanesForChatBlock(win, blk, nextOwnerKey)
			}
		}
		return
	}
	if prevSessionID == "" {
		a.saveComposerSelectionIfChanged(pv)
	}
	pv.composerSelProject = ""
	if prevSessionID != sessionID || pv.lastSessionID != sessionID {
		sv := a.agent.ensureSessionView(sessionID)
		pv.lastDisclosureSeq = sv.disclosureExpandSeq
		pv.holdScrollFrames = 0
		pv.disclosureAnimating = false
		pv.resetComposerTransientM2()
		if sv.hasSavedPaneState {
			restoreAgentPaneDraftFromSession(pv, sv)
		} else {
			pv.clearDraftAll()
			pv.pinnedBottom = true
			pv.scroll.Y = math.MaxFloat32
		}
	}
	if !isCompanion && prevOwnerKey != nextOwnerKey {
		if win := a.ensureLayout().windowContainingBlock(blk.ID); win != nil {
			a.restoreSessionPanesForChatBlock(win, blk, nextOwnerKey)
		}
	}
}

func (a *app) agentPaneProject(blk *UIBlock) (agentsvc.Project, bool) {
	if blk != nil && blk.Kind != blockKindAgentChat {
		return agentsvc.Project{}, false
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			if proj, ok := a.agentFindProject(sess.ProjectID); ok {
				return proj, true
			}
		}
	}
	if blk != nil {
		if pv := a.agent.panes[blk.ID]; pv != nil && pv.targetProjectID != "" {
			if proj, ok := a.agentFindProject(pv.targetProjectID); ok {
				return proj, true
			}
		}
	}
	if a.agent.selectedProjectID != "" {
		if proj, ok := a.agentFindProject(a.agent.selectedProjectID); ok {
			return proj, true
		}
	}
	if userProjs := a.agentUserProjects(); len(userProjs) > 0 {
		return userProjs[0], true
	}
	return agentsvc.Project{}, false
}

func (a *app) pinOtherUnboundPaneProjects(exceptBlockID string) {
	wl := a.ensureLayout()
	for id, blk := range wl.Blocks {
		if id == exceptBlockID || blk == nil || blk.Kind != blockKindAgentChat || blk.SessionID != "" {
			continue
		}
		pv := a.agent.ensurePaneView(id)
		if pv.targetProjectID == "" {
			if cur, ok := a.agentPaneProject(blk); ok {
				pv.targetProjectID = cur.ID
			}
		}
	}
}

func (a *app) agentSelectProjectForPane(blockID, projectID string) {
	if projectID == "" {
		return
	}
	if _, ok := a.agentFindProject(projectID); !ok {
		return
	}
	projSID, _ := splitServerEntityID(projectID)
	a.hub.mu.Lock()
	a.hub.activeServerID = projSID
	a.hub.mu.Unlock()
	a.pinOtherUnboundPaneProjects(blockID)
	a.agent.selectedProjectID = projectID
	delete(a.agent.collapsedProjects, projectID)
	if blockID != "" {
		pv := a.agent.ensurePaneView(blockID)
		blk := a.ensureLayout().Blocks[blockID]
		needDraftSwitch := false
		if blk != nil && blk.Kind == blockKindAgentChat {
			if blk.SessionID != "" {
				if sess, ok := a.agentFindSession(blk.SessionID); !ok || sess.ProjectID != projectID {
					needDraftSwitch = true
				}
			} else if pv.targetProjectID != "" && pv.targetProjectID != projectID {
				needDraftSwitch = true
			} else {
				blk.ServerID = projSID
			}
		}
		if needDraftSwitch {
			draft := pv.draft
			draftSandbox := ""
			if blk.SessionID == "" {
				draftSandbox = pv.sandboxOverride
			}
			atts := cloneAgentStrings(pv.attachments)
			media := cloneAgentMedia(pv.media)
			skills := cloneAgentSkills(pv.selectedSkills)
			mentions := cloneAgentMentions(pv.mentions)
			a.switchChatBlockToDraft(blk, projectID)
			pv.draft = draft
			pv.sandboxOverride = draftSandbox
			pv.attachments = atts
			pv.media = media
			pv.selectedSkills = skills
			pv.mentions = mentions
			a.syncAgentAttachments()
		}
		pv.targetProjectID = projectID
	}
	a.invalidateAllWindows()
	a.recordWorkspaceNav()
}

func (a *app) agentGitBranchForProject(proj agentsvc.Project) (string, bool) {
	sid, _ := splitServerEntityID(proj.ID)
	return a.agentGitBranchForServer(sid, proj.RootPath)
}

func (a *app) agentGitBranch(rootPath string) (string, bool) {
	return a.agentGitBranchForServer(localServerID, rootPath)
}

func (a *app) agentGitBranchForServer(serverID, rootPath string) (string, bool) {
	cleanRoot := strings.TrimSpace(rootPath)
	if cleanRoot == "" {
		return "", false
	}
	sid := normalizeServerID(serverID)
	remoteFS := a.shouldUseRemoteFS(sid)
	cacheKey := qualifyServerEntityID(sid, cleanRoot)
	if a.agent.gitBranchCache == nil {
		a.agent.gitBranchCache = make(map[string]*agentGitBranchEntry)
	}
	entry := a.agent.gitBranchCache[cacheKey]
	const ttl = 5 * time.Second
	if entry != nil && !entry.checkedAt.IsZero() && time.Since(entry.checkedAt) < ttl {
		return entry.branch, entry.isRepo
	}
	if !a.runtimeReady && !remoteFS {
		branch, isRepo := resolveGitBranchFromDisk(cleanRoot)
		a.agent.gitBranchCache[cacheKey] = &agentGitBranchEntry{
			branch:    branch,
			isRepo:    isRepo,
			checkedAt: time.Now(),
		}
		return branch, isRepo
	}
	if remoteFS && a.serverClientFor(sid) == nil {
		if entry != nil {
			return entry.branch, entry.isRepo
		}
		return "", false
	}
	if entry == nil {
		entry = &agentGitBranchEntry{}
		a.agent.gitBranchCache[cacheKey] = entry
	}
	if !entry.loading {
		entry.loading = true
		gen := a.serverGenFor(sid)
		run := func(target, key string) {
			var branch string
			var isRepo bool
			if remoteFS {
				if client := a.serverClientFor(sid); client != nil {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					info, err := client.FSGitInfo(ctx, target)
					cancel()
					if err == nil {
						branch = info.Branch
						isRepo = info.IsRepo
					}
				}
			} else {
				branch, isRepo = resolveGitBranchFromDisk(target)
			}
			finish := func() {
				if a.agent.gitBranchCache == nil {
					a.agent.gitBranchCache = make(map[string]*agentGitBranchEntry)
				}
				if remoteFS && a.serverGenFor(sid) != gen {
					if cur := a.agent.gitBranchCache[key]; cur != nil {
						cur.loading = false
					}
					return
				}
				prev := a.agent.gitBranchCache[key]
				hadResult := prev != nil && !prev.checkedAt.IsZero()
				changed := (hadResult && (prev.branch != branch || prev.isRepo != isRepo)) || (!hadResult && isRepo)
				a.agent.gitBranchCache[key] = &agentGitBranchEntry{
					branch:    branch,
					isRepo:    isRepo,
					checkedAt: time.Now(),
					loading:   false,
				}
				if changed {
					a.invalidateAllWindows()
				}
			}
			if a.runtimeReady {
				mygo.RunOnMain(finish)
			} else {
				finish()
			}
		}
		if a.runtimeReady {
			go run(cleanRoot, cacheKey)
		} else {
			run(cleanRoot, cacheKey)
		}
	}
	return entry.branch, entry.isRepo
}

func resolveGitBranchFromDisk(rootPath string) (string, bool) {
	dir := filepath.Clean(rootPath)
	for range 12 {
		dotGit := filepath.Join(dir, ".git")
		info, err := os.Stat(dotGit)
		if err == nil {
			gitDir := dotGit
			if !info.IsDir() {
				raw, readErr := readSmallFileHead(dotGit, 4096)
				if readErr != nil {
					return "", false
				}
				line := strings.TrimSpace(raw)
				const prefix = "gitdir:"
				if !strings.HasPrefix(strings.ToLower(line), prefix) {
					return "", false
				}
				target := strings.TrimSpace(line[len(prefix):])
				if target == "" {
					return "", false
				}
				if !filepath.IsAbs(target) {
					target = filepath.Clean(filepath.Join(dir, target))
				}
				gitDir = target
			}
			headRaw, headErr := readSmallFileHead(filepath.Join(gitDir, "HEAD"), 4096)
			if headErr != nil {
				return "", false
			}
			headLine := strings.TrimSpace(headRaw)
			if strings.HasPrefix(headLine, "ref:") {
				ref := strings.TrimSpace(strings.TrimPrefix(headLine, "ref:"))
				if strings.HasPrefix(ref, "refs/heads/") {
					return strings.TrimPrefix(ref, "refs/heads/"), true
				}
				if ref != "" {
					return path.Base(ref), true
				}
				return "", false
			}
			if len(headLine) >= 7 {
				return headLine[:7], true
			}
			return "", false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", false
}

func readSmallFileHead(p string, limit int64) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return "", err
	}
	return string(buf), nil
}

func (a *app) chatBlockForSessionInWindow(win *WorkspaceWindow, sessionID string) *UIBlock {
	if sessionID == "" {
		return nil
	}
	wl := a.ensureLayout()
	for _, id := range leafBlockIDsInWindow(win) {
		if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindAgentChat && blk.SessionID == sessionID {
			return blk
		}
	}
	return nil
}

func (a *app) focusedWorkspaceChat(win *WorkspaceWindow) *UIBlock {
	if win == nil {
		return nil
	}
	return a.owningChatBlockInWindow(win, a.ensureLayout().Blocks[win.FocusedBlockID])
}

func (a *app) isSideChatBlock(blk *UIBlock) bool {
	return a.isCompanionBlock(blk)
}

func (a *app) ensureChatTargetInActiveWindow() (*WorkspaceWindow, *UIBlock) {
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil {
		return nil, nil
	}
	if chat := a.focusedWorkspaceChat(win); chat != nil {
		if wl.focusWorkspaceBlock(win, chat.ID) {
			return win, chat
		}
	}
	var blk *UIBlock
	var sideChatFallback *UIBlock
	var fallback *UIBlock
	for _, pass := range []bool{true, false} {
		for _, l := range win.Layers {
			if pass && l.Minimized {
				continue
			}
			var ids []string
			collectLeafBlockIDs(l.Layout, &ids)
			for _, id := range ids {
				b := wl.Blocks[id]
				if b == nil {
					continue
				}
				if b.Kind == blockKindAgentChat {
					if a.isSideChatBlock(b) {
						if sideChatFallback == nil {
							sideChatFallback = b
						}
						continue
					}
					blk = b
					break
				}
				if b.Kind == blockKindFilePreview && fallback == nil {
					fallback = b
				}
			}
			if blk != nil {
				break
			}
		}
		if blk != nil {
			break
		}
	}
	if blk == nil && sideChatFallback != nil {
		if b := wl.Blocks[win.FocusedBlockID]; b != nil && b.Kind == blockKindAgentChat {
			blk = b
		} else {
			blk = sideChatFallback
		}
	}
	if blk == nil && fallback != nil {
		blk = fallback
		blk.Kind = blockKindAgentChat
		blk.FilePath = ""
		a.destroyFilePreviewPane(blk.ID)
	}
	if blk == nil {
		for _, w := range wl.Windows {
			if w == win {
				continue
			}
			if chat := a.primaryChatBlockInWindow(w); chat != nil {
				wl.ActiveWindowID = w.ID
				win = w
				blk = chat
				break
			}
		}
	}
	if blk == nil {
		orphanSessID := ""
		for _, id := range leafBlockIDsInWindow(win) {
			if b := wl.Blocks[id]; b != nil && b.Kind == blockKindTerminal && b.AgentSessionID != "" {
				orphanSessID = b.AgentSessionID
				break
			}
		}
		if orphanSessID != "" {
			blk = wl.createBlock(blockKindAgentChat)
			blk.SessionID = orphanSessID
			var tiledLayer *WindowLayer
			for _, l := range win.Layers {
				if l.Kind == layerKindTiled {
					tiledLayer = l
					break
				}
			}
			if tiledLayer == nil {
				win.Layers = append([]*WindowLayer{{
					ID:     wl.allocID("layer"),
					Kind:   layerKindTiled,
					Bounds: [4]float32{0, 0, 1, 1},
					Layout: &SplitNode{ID: wl.allocID("leaf"), BlockID: blk.ID},
				}}, win.Layers...)
			} else if tiledLayer.Layout == nil {
				tiledLayer.Layout = &SplitNode{ID: wl.allocID("leaf"), BlockID: blk.ID}
			} else {
				tiledLayer.Layout = &SplitNode{
					ID:        wl.allocID("split"),
					Direction: "horizontal",
					Percent:   50,
					First:     &SplitNode{ID: wl.allocID("leaf"), BlockID: blk.ID},
					Second:    tiledLayer.Layout,
				}
			}
		} else {
			win = wl.addWindow(blockKindAgentChat)
			blk = wl.Blocks[win.FocusedBlockID]
		}
	}
	if blk != nil {
		wl.focusWorkspaceBlock(win, blk.ID)
	}
	return win, blk
}

func (a *app) workspaceChatTarget(preferredBlockID string) (*WorkspaceWindow, *UIBlock) {
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if blk := wl.Blocks[preferredBlockID]; blk != nil && blk.Kind == blockKindAgentChat &&
		!a.isSideChatBlock(blk) && wl.focusWorkspaceBlock(win, blk.ID) {
		return win, blk
	}
	return a.ensureChatTargetInActiveWindow()
}

func (a *app) bindActivePaneToSession(sessionID string) {
	a.bindWorkspaceSession(sessionID, "")
}

func (a *app) bindWorkspaceSession(sessionID, preferredBlockID string) {
	if sess, ok := a.agentFindSession(sessionID); ok && sess.IsHiddenChild() {
		rootID := a.agentRootCompanionParentID(sess.ID)
		parent, found := a.agentFindSession(rootID)
		if !found || parent.IsHiddenChild() || parent.ArchivedAt != nil {
			return
		}
		if blk := a.bindWorkspaceChat(parent.ID, preferredBlockID); blk != nil {
			if sess.IsSubagent() {
				a.agentOpenSubagentPane(sessionID, blk.ID)
			} else {
				a.agentOpenSideChatPane(sessionID, blk.ID)
			}
		} else {
			return
		}
	} else if a.bindWorkspaceChat(sessionID, preferredBlockID) == nil {
		return
	}
	a.recordWorkspaceNav()
	a.syncAgentAttachments()
	a.invalidateAllWindows()
}

func (a *app) bindWorkspaceChat(sessionID, preferredBlockID string) *UIBlock {
	wl := a.ensureLayout()
	activeWin := wl.activeWindow()
	if activeWin == nil {
		return nil
	}
	windows := make([]*WorkspaceWindow, 0, len(wl.Windows))
	windows = append(windows, activeWin)
	for _, w := range wl.Windows {
		if w != activeWin {
			windows = append(windows, w)
		}
	}
	var win, minimizedWin *WorkspaceWindow
	var blk, minimizedBlock *UIBlock
findVisible:
	for _, w := range windows {
		for _, l := range w.Layers {
			var ids []string
			collectLeafBlockIDs(l.Layout, &ids)
			for _, bid := range ids {
				if b := wl.Blocks[bid]; b != nil && b.Kind == blockKindAgentChat && b.SessionID == sessionID {
					if l.Minimized {
						if minimizedBlock == nil {
							minimizedWin, minimizedBlock = w, b
						}
						continue
					}
					win, blk = w, b
					break findVisible
				}
			}
		}
	}
	if blk == nil {
		win, blk = minimizedWin, minimizedBlock
	}
	switched := blk == nil
	if switched {
		_, blk = a.workspaceChatTarget(preferredBlockID)
		if blk == nil {
			return nil
		}
		a.switchBlockSession(blk, sessionID)
	} else {
		wl.focusWorkspaceBlock(win, blk.ID)
	}
	if sess, ok := a.agentFindSession(sessionID); ok {
		if switched {
			a.recordDiag("session", "selected", map[string]any{
				"session_id": sess.ID,
				"thread_id":  sess.ActiveNativeThreadID(),
				"block_id":   blk.ID,
				"status":     sess.Status,
			})
		}
		if sess.HasUnread {
			a.agentMarkSessionRead(sessionID)
		}
		a.agentEnsureProjectRevealed(sess.ProjectID)
		a.agent.selectedProjectID = sess.ProjectID
	}
	return blk
}

func (a *app) refreshCodexStatusAsync() {
	client := a.server.client
	if client == nil || !a.server.connected {
		return
	}
	a.agent.daemonLoading = true
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var st agentsvc.DaemonStatus
		_, err := client.Call(ctx, "codex.status", nil, &st)
		mygo.RunOnMain(func() {
			if a.server.gen != gen {
				return
			}
			a.agent.daemonLoading = false
			if err != nil {
				a.agent.daemonErr = err.Error()
			} else {
				a.agent.daemonErr = ""
				a.agent.daemon = st
				a.agent.daemonLoaded = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) applyAntigravityStatus(serverID string, st agentsvc.AntigravityStatus) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		a.agent.antigravity = st
		a.agent.antigravityLoaded = true
		a.agent.antigravityLoading = false
		a.agent.antigravityErr = ""
		if st.AuthState.Phase != agentsvc.AntigravityAuthPhaseWaiting && st.AuthState.Phase != agentsvc.AntigravityAuthPhaseVerifying {
			a.agent.antigravityCallbackIn = ""
			a.agent.agySettings.callbackURL = ""
			a.agent.antigravityAutoOpened = ""
		}
		return
	}
	a.hub.mu.Lock()
	if cur := a.hub.conns[sid]; cur != nil {
		cur.antigravityStatus = st
		cur.antigravityLoaded = true
	}
	a.hub.mu.Unlock()
}

func (a *app) antigravityStatusForServer(serverID string) (agentsvc.AntigravityStatus, bool) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.antigravity, a.agent.antigravityLoaded
	}
	a.hub.mu.RLock()
	defer a.hub.mu.RUnlock()
	if cur := a.hub.conns[sid]; cur != nil {
		return cur.antigravityStatus, cur.antigravityLoaded
	}
	return agentsvc.AntigravityStatus{}, false
}

func (a *app) refreshAntigravityStatusAsync() {
	a.refreshAntigravityStatusForServerAsync(localServerID)
}

func (a *app) refreshAntigravityStatusForServerAsync(serverID string) {
	sid := normalizeServerID(serverID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			a.applyAntigravityStatus(sid, svc.AntigravityStatus(context.Background()))
			a.invalidateAllWindows()
		}
		return
	}
	client := a.serverClientFor(sid)
	if client == nil {
		return
	}
	if sid == localServerID {
		a.agent.antigravityLoading = true
	}
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var st agentsvc.AntigravityStatus
		_, err := client.Call(ctx, "antigravity.status", nil, &st)
		apply := func() {
			if sid == localServerID && a.server.gen != gen {
				return
			}
			if sid == localServerID {
				a.agent.antigravityLoading = false
				if err != nil {
					a.agent.antigravityErr = err.Error()
				} else {
					a.applyAntigravityStatus(sid, st)
				}
			} else if err == nil {
				a.applyAntigravityStatus(sid, st)
			}
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) agentUseLocalFallback(serverID string) bool {
	return platformDesktop && (!a.runtimeReady || a.agent.localSvc != nil) &&
		normalizeServerID(serverID) == localServerID &&
		a.serverClientFor(localServerID) == nil
}

func (a *app) syncAgentAttachments() {
	wl := a.ensureLayout()
	desired := make(map[string]struct{})
	for _, blk := range wl.Blocks {
		if blk != nil && blk.SessionID != "" {
			if _, ok := a.agentFindSession(blk.SessionID); ok {
				desired[blk.SessionID] = struct{}{}
			}
		}
	}

	if !a.runtimeReady && a.agent.localSvc != nil && a.serverClientFor(localServerID) == nil {
		for sid := range desired {
			if ownerSID, _ := splitServerEntityID(sid); ownerSID == localServerID {
				sv := a.agent.ensureSessionView(sid)
				if !sv.hydrated || sv.needsHydrate {
					if hyd, err := a.agent.localSvc.HydrateSession(context.Background(), sid); err == nil {
						a.applyAgentHydrateResult(hyd)
					} else {
						sv.turnError = err.Error()
						sv.contentSeq++
						a.invalidateAllWindows()
					}
				}
			}
		}
	}

	for sid := range a.agent.attached {
		if _, need := desired[sid]; !need {
			delete(a.agent.attached, sid)
			sv := a.agent.ensureSessionView(sid)
			sv.attachSeq++
			a.agentDetachSession(sid)
		}
	}

	for sid := range desired {
		if a.agent.attached[sid] {
			continue
		}
		ownerSID, _ := splitServerEntityID(sid)
		if a.serverClientFor(ownerSID) == nil {
			continue
		}
		a.agent.attached[sid] = true
		sv := a.agent.ensureSessionView(sid)
		sv.attachSeq++
		hydrate := !sv.hydrated || sv.needsHydrate
		a.agentAttachSession(sid, hydrate)
	}
}

func (a *app) agentDetachSession(sessionID string) {
	if sessionID == "" {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if a.serverClientFor(ownerSID) == nil {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.attachInFlight {
		return
	}
	sv.attachInFlight = true
	gen := a.serverGenFor(ownerSID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, _ = a.callAgentRPC(ctx, ownerSID, "agent.session.detach", map[string]any{"session_id": sessionID}, nil)
		mygo.RunOnMain(func() {
			view := a.agent.ensureSessionView(sessionID)
			view.attachInFlight = false
			if a.serverGenFor(ownerSID) != gen {
				return
			}
			if a.agent.attached[sessionID] {
				a.agentAttachSession(sessionID, !view.hydrated || view.needsHydrate)
			}
		})
	}()
}

// codexAttachSession subscribes this app to a session and hydrates its history.
// Initial hydration retries automatically with a short backoff so a cold
// codex app-server or a just-restarted Kong server recovers without user action.
func (a *app) agentAttachSession(sessionID string, hydrate bool) {
	if sessionID == "" {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if a.serverClientFor(ownerSID) == nil {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.attachInFlight {
		return
	}
	sv.attachInFlight = true
	seq := sv.attachSeq
	hasAfterSeq := !hydrate && sv.hydrated
	afterSeq := sv.lastSeq
	if hydrate && !sv.hydrated {
		// A fresh attach (reselected session or manual retry) gets a full retry
		// budget and replaces the stale failure banner with the loading state.
		if sv.hydrateError || sv.hydrateAttempt >= agentAttachMaxAttempts {
			sv.hydrateAttempt = 0
			sv.hydrateError = false
			sv.turnError = ""
		}
		sv.hydrating = true
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	gen := a.serverGenFor(ownerSID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentAttachTimeout)
		defer cancel()
		var res agentsvc.HydrateResult
		reqParams := map[string]any{
			"session_id": sessionID,
			"hydrate":    hydrate,
		}
		if hasAfterSeq {
			reqParams["after_seq"] = afterSeq
			reqParams["batch_replay"] = true
		}
		_, err := a.callAgentRPC(ctx, ownerSID, "agent.session.attach", reqParams, &res)
		mygo.RunOnMain(func() {
			view := a.agent.ensureSessionView(sessionID)
			view.attachInFlight = false
			if a.serverGenFor(ownerSID) != gen {
				view.hydrating = false
				return
			}
			if !a.agent.attached[sessionID] {
				view.hydrating = false
				a.agentDetachSession(sessionID)
				a.invalidateAllWindows()
				return
			}
			if err != nil {
				a.agentAttachFailed(sessionID, hydrate, err)
				return
			}
			view.hydrateAttempt = 0
			view.hydrateError = false
			view.hydrating = false
			if hydrate || (hasAfterSeq && !res.Replayed) || len(res.Turns) > 0 || res.Truncated {
				a.applyAgentHydrateResult(res)
				a.invalidateAllWindows()
			} else {
				replayedAny := false
				for _, rev := range res.ReplayedEvents {
					a.applyAgentSessionEvent(rev)
					replayedAny = true
				}
				if a.applyAgentAttachResult(sessionID, res) || replayedAny {
					a.invalidateAllWindows()
				}
			}
			if view.attachSeq != seq && (!view.hydrated || view.needsHydrate) {
				a.agentAttachSession(sessionID, true)
			}
		})
	}()
}

// codexAttachFailed keeps the loading state through automatic retries and turns
// the failure into an actionable banner with a manual retry after the last attempt.
func (a *app) agentAttachFailed(sessionID string, hydrate bool, err error) {
	sv := a.agent.ensureSessionView(sessionID)
	if !hydrate || sv.hydrated {
		delete(a.agent.attached, sessionID)
		sv.hydrating = false
		sv.turnError = err.Error()
		sv.contentSeq++
		a.invalidateAllWindows()
		return
	}
	if _, stillAttached := a.agent.attached[sessionID]; !stillAttached {
		sv.hydrating = false
		a.invalidateAllWindows()
		return
	}
	sv.hydrateAttempt++
	if sv.hydrateAttempt >= agentAttachMaxAttempts {
		sv.hydrating = false
		sv.hydrateError = true
		sv.turnError = err.Error()
		sv.contentSeq++
		a.recordDiag("session", "hydrate_failed", map[string]any{
			"session_id": sessionID,
			"attempts":   sv.hydrateAttempt,
			"error":      err.Error(),
		})
		a.invalidateAllWindows()
		return
	}
	sv.contentSeq++
	a.invalidateAllWindows()
	ownerSID, _ := splitServerEntityID(sessionID)
	gen := a.serverGenFor(ownerSID)
	delay := time.Duration(sv.hydrateAttempt) * agentAttachRetryDelay
	time.AfterFunc(delay, func() {
		mygo.RunOnMain(func() {
			if a.serverGenFor(ownerSID) != gen {
				return
			}
			view := a.agent.ensureSessionView(sessionID)
			if _, stillAttached := a.agent.attached[sessionID]; !stillAttached || view.hydrated {
				view.hydrating = false
				a.invalidateAllWindows()
				return
			}
			a.agentAttachSession(sessionID, true)
		})
	})
}

// codexRetryHydrateSession restarts history hydration after the automatic
// attempts are exhausted, driven by the banner's retry action.
func (a *app) agentRetryHydrateSession(sessionID string) {
	if sessionID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.attachInFlight {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if a.serverClientFor(ownerSID) == nil {
		// Keep the banner until the connection is back and hydration can
		// actually run again; reconnect re-attaches automatically.
		if ownerSID == localServerID && !a.runtimeReady && a.agent.localSvc != nil {
			sv.hydrateAttempt = 0
			sv.hydrateError = false
			sv.turnError = ""
			sv.contentSeq++
			a.syncAgentAttachments()
			a.invalidateAllWindows()
		}
		return
	}
	sv.hydrateAttempt = 0
	sv.hydrateError = false
	sv.turnError = ""
	sv.contentSeq++
	a.agent.attached[sessionID] = true
	a.agentAttachSession(sessionID, true)
	a.invalidateAllWindows()
}

// codexLoadOlderSession fetches one page of turns older than the oldest turn
// currently rendered. The initial hydrate is capped by a transport budget, so
// long sessions page the rest of their persisted history on demand.
func (a *app) agentLoadOlderSession(sessionID string) {
	if sessionID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.olderBusy || !sv.truncated || a.agentOlderUnsupported(sessionID, sv) {
		return
	}
	before := sv.oldestLoadedTurnID
	if before == "" {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	localSvc := a.agent.localSvc
	useLocal := a.serverClientFor(ownerSID) == nil
	if useLocal && !(ownerSID == localServerID && localSvc != nil) {
		return
	}
	sv.olderBusy = true
	sv.olderError = false
	sv.contentSeq++
	a.invalidateAllWindows()
	gen := a.serverGenFor(ownerSID)
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var res agentsvc.OlderTurnsResult
		var err error
		if useLocal {
			res, err = localSvc.LoadOlderTurns(ctx, sessionID, before, 0)
		} else {
			_, err = a.callAgentRPC(ctx, ownerSID, "agent.session.older_turns", map[string]any{
				"session_id":     sessionID,
				"before_turn_id": before,
			}, &res)
		}
		finish := func() {
			view := a.agent.ensureSessionView(sessionID)
			view.olderBusy = false
			if !useLocal && a.serverGenFor(ownerSID) != gen {
				a.invalidateAllWindows()
				return
			}
			if err != nil {
				if agentErrIsMethodNotFound(err) {
					// The app updated before its server did: older-turn paging
					// starts working once the server restarts on the new build.
					// Recording the server generation lets the control recover
					// by itself after that restart, without a stale error state.
					view.olderUnsupportedGen = a.serverGenFor(ownerSID)
					view.contentSeq++
					a.invalidateAllWindows()
					a.queueToast("info", a.msg().AgentHistoryNeedsServerUpdate(), "")
					return
				}
				view.olderError = true
				view.contentSeq++
				a.invalidateAllWindows()
				a.queueErrorToast(err)
				return
			}
			a.applyAgentOlderTurns(sessionID, res)
		}
		if a.runtimeReady {
			mygo.RunOnMain(finish)
		} else {
			finish()
		}
	}
	if a.runtimeReady {
		go run()
	} else {
		run()
	}
}

// applyCodexOlderTurns prepends a fetched page to the rendered timeline and
// keeps the visible scroll position anchored on the previously visible turns.
func (a *app) applyAgentOlderTurns(sessionID string, res agentsvc.OlderTurnsResult) {
	sv := a.agent.ensureSessionView(sessionID)
	sv.olderBusy = false
	sv.olderError = false
	sess, _ := a.agentFindSession(sessionID)
	seen := make(map[string]bool, len(sv.items))
	for _, existing := range sv.items {
		if existing != nil && existing.ID != "" {
			seen[existing.ID] = true
		}
	}
	added := make([]*agentRenderItem, 0, len(res.Turns)*2)
	for _, t := range res.Turns {
		if t.TurnID != "" && t.DurationMs > 0 {
			sv.turnDurationMs[t.TurnID] = t.DurationMs
		}
		if t.TurnID != "" && t.CompletedAtMs > 0 {
			sv.turnCompletedAtMs[t.TurnID] = t.CompletedAtMs
		}
		sv.setTurnOmittedFromHydrateTurn(t)
		for _, it := range t.Items {
			if it.ID != "" && seen[it.ID] {
				continue
			}
			text := it.Text
			if it.Kind == "user" {
				text = agentUserMessageText(text, sess)
			}
			ri := agentRenderItemFromHydrate(t, it, text)
			if ri.uiKey == "" && ri.ID != "" {
				ri.uiKey = ri.ID
			}
			_ = agentItemKey(ri)
			applyPendingItemApproval(sv, ri)
			added = append(added, ri)
			if it.ID != "" {
				seen[it.ID] = true
			}
		}
	}
	if oldest := firstAgentTurnID(res.Turns); oldest != "" {
		sv.oldestLoadedTurnID = oldest
	}
	sv.truncated = res.HasMore
	if len(added) == 0 {
		sv.contentSeq++
		a.invalidateAllWindows()
		return
	}
	sv.items = append(added, sv.items...)
	sv.rebuildItemIndexes()
	sv.contentSeq++
	a.agentScheduleAutoItemPulls(sessionID, sv)
	a.markAgentPanesPrependAnchor(sessionID)
	a.invalidateAllWindows()
}

func (sv *agentSessionView) setTurnOmittedFromHydrateTurn(t agentsvc.HydrateTurn) {
	if sv == nil || t.TurnID == "" {
		return
	}
	if t.ItemsTruncated && t.OmittedItems > 0 {
		if sv.turnOmitted == nil {
			sv.turnOmitted = make(map[string]*agentTurnOmittedState)
		}
		existing := sv.turnOmitted[t.TurnID]
		if existing != nil {
			existing.Count = t.OmittedItems
			existing.BeforeItemID = t.OmittedBefore
			existing.Busy = false
			existing.Error = false
			return
		}
		sv.turnOmitted[t.TurnID] = &agentTurnOmittedState{
			Count:        t.OmittedItems,
			BeforeItemID: t.OmittedBefore,
		}
		return
	}
	if sv.turnOmitted != nil {
		delete(sv.turnOmitted, t.TurnID)
	}
}

func agentHydrateHasEarlierTurns(res agentsvc.HydrateResult) bool {
	if res.HasEarlierTurns != nil {
		return *res.HasEarlierTurns
	}
	return res.Truncated
}

// codexErrIsMethodNotFound reports whether err is the server's structured
// method_not_found response, which a newer app sees while the running server
// predates the method it is calling.
func agentErrIsMethodNotFound(err error) bool {
	var apiErr *kongd.APIError
	return errors.As(err, &apiErr) && apiErr.Code == kongd.ErrCodeMethodNotFound
}

// codexOlderUnsupported reports whether the server that owns sessionID answered
// older-turn paging with method_not_found on the current connection. The check
// is scoped to that server generation, so it clears by itself when the server
// restarts or reconnects on a newer build.
func (a *app) agentOlderUnsupported(sessionID string, sv *agentSessionView) bool {
	if sv == nil || sv.olderUnsupportedGen == 0 {
		return false
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	return a.serverGenFor(ownerSID) == sv.olderUnsupportedGen
}

func (a *app) agentPullUnsupported(sessionID string, sv *agentSessionView) bool {
	if sv == nil || sv.pullUnsupportedGen == 0 {
		return false
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	return a.serverGenFor(ownerSID) == sv.pullUnsupportedGen
}

// codexLoadTurnItems pulls one page of omitted intermediate steps inside turnID.
func (a *app) agentLoadTurnItems(sessionID, turnID string) {
	if sessionID == "" || turnID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	om := sv.turnOmitted[turnID]
	if om == nil || om.Count <= 0 || om.Busy || a.agentPullUnsupported(sessionID, sv) {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	localSvc := a.agent.localSvc
	useLocal := a.serverClientFor(ownerSID) == nil
	if useLocal && !(ownerSID == localServerID && localSvc != nil) {
		return
	}
	beforeItemID := om.BeforeItemID
	om.Busy = true
	om.Error = false
	sv.contentSeq++
	a.invalidateAllWindows()
	gen := a.serverGenFor(ownerSID)
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var res agentsvc.TurnItemsPageResult
		var err error
		if useLocal {
			res, err = localSvc.LoadTurnItems(ctx, sessionID, turnID, beforeItemID, 0)
		} else {
			_, err = a.callAgentRPC(ctx, ownerSID, "agent.session.turn_items", map[string]any{
				"session_id":     sessionID,
				"turn_id":        turnID,
				"before_item_id": beforeItemID,
			}, &res)
		}
		finish := func() {
			view := a.agent.ensureSessionView(sessionID)
			curOm := view.turnOmitted[turnID]
			if curOm != nil {
				curOm.Busy = false
			}
			if !useLocal && a.serverGenFor(ownerSID) != gen {
				a.invalidateAllWindows()
				return
			}
			if err != nil {
				if agentErrIsMethodNotFound(err) {
					view.pullUnsupportedGen = a.serverGenFor(ownerSID)
					view.contentSeq++
					a.invalidateAllWindows()
					a.queueToast("info", a.msg().AgentHistoryNeedsServerUpdate(), "")
					return
				}
				if curOm != nil {
					curOm.Error = true
				}
				view.contentSeq++
				a.invalidateAllWindows()
				a.queueErrorToast(err)
				return
			}
			a.applyAgentTurnItems(sessionID, turnID, beforeItemID, res)
		}
		if a.runtimeReady {
			mygo.RunOnMain(finish)
		} else {
			finish()
		}
	}
	if a.runtimeReady {
		go run()
	} else {
		run()
	}
}

func (a *app) applyAgentTurnItems(sessionID, turnID, requestedBeforeID string, res agentsvc.TurnItemsPageResult) {
	sv := a.agent.ensureSessionView(sessionID)
	sess, _ := a.agentFindSession(sessionID)
	seen := make(map[string]bool, len(sv.items))
	for _, existing := range sv.items {
		if existing != nil && existing.ID != "" {
			seen[existing.ID] = true
		}
	}
	synthTurn := agentsvc.HydrateTurn{TurnID: turnID, Status: "completed"}
	added := make([]*agentRenderItem, 0, len(res.Items))
	for _, it := range res.Items {
		if it.ID != "" && seen[it.ID] {
			continue
		}
		text := it.Text
		if it.Kind == "user" {
			text = agentUserMessageText(text, sess)
		}
		ri := agentRenderItemFromHydrate(synthTurn, it, text)
		if ri.uiKey == "" && ri.ID != "" {
			ri.uiKey = ri.ID
		}
		_ = agentItemKey(ri)
		applyPendingItemApproval(sv, ri)
		added = append(added, ri)
		if it.ID != "" {
			seen[it.ID] = true
		}
	}
	if res.HasMore && res.OmittedItems > 0 {
		if sv.turnOmitted == nil {
			sv.turnOmitted = make(map[string]*agentTurnOmittedState)
		}
		sv.turnOmitted[turnID] = &agentTurnOmittedState{
			Count:        res.OmittedItems,
			BeforeItemID: res.OmittedBefore,
		}
	} else if sv.turnOmitted != nil {
		delete(sv.turnOmitted, turnID)
	}
	if len(added) == 0 {
		sv.contentSeq++
		a.invalidateAllWindows()
		return
	}

	insertIdx := -1
	if requestedBeforeID != "" {
		for idx, existing := range sv.items {
			if existing != nil && existing.TurnID == turnID && existing.ID == requestedBeforeID {
				insertIdx = idx
				break
			}
		}
	}
	if insertIdx < 0 {
		lastUserIdx := -1
		firstNonUserIdx := -1
		for idx, existing := range sv.items {
			if existing == nil || existing.TurnID != turnID {
				continue
			}
			if existing.Kind == "user" {
				lastUserIdx = idx
			} else if firstNonUserIdx < 0 {
				firstNonUserIdx = idx
			}
		}
		switch {
		case firstNonUserIdx >= 0:
			insertIdx = firstNonUserIdx
		case lastUserIdx >= 0:
			insertIdx = lastUserIdx + 1
		default:
			insertIdx = len(sv.items)
		}
	}
	merged := make([]*agentRenderItem, 0, len(sv.items)+len(added))
	merged = append(merged, sv.items[:insertIdx]...)
	merged = append(merged, added...)
	merged = append(merged, sv.items[insertIdx:]...)
	sv.items = merged
	sv.rebuildItemIndexes()
	sv.contentSeq++
	a.agentScheduleAutoItemPulls(sessionID, sv)
	a.invalidateAllWindows()
}

// codexPullItemDetailDeferred starts an item detail pull without mutating
// contentSeq synchronously inside a UI build pass.
func (a *app) agentPullItemDetailDeferred(sessionID, turnID, itemID string) {
	a.agentStartItemDetailPull(sessionID, turnID, itemID, false)
}

// codexPullItemDetail pulls the full untruncated TurnItem in bounded chunks.
func (a *app) agentPullItemDetail(sessionID, turnID, itemID string) {
	a.agentStartItemDetailPull(sessionID, turnID, itemID, true)
}

func (a *app) agentStartItemDetailPull(sessionID, turnID, itemID string, notifyImmediate bool) {
	if sessionID == "" || itemID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if a.agentPullUnsupported(sessionID, sv) {
		return
	}
	target := sv.lookupRenderItem(turnID, itemID)
	if target == nil || !target.DetailTruncated || target.DetailLoading {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	localSvc := a.agent.localSvc
	useLocal := a.serverClientFor(ownerSID) == nil
	if useLocal && !(ownerSID == localServerID && localSvc != nil) {
		return
	}
	target.DetailLoading = true
	target.DetailError = false
	sv.activeItemPulls++
	if notifyImmediate {
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	gen := a.serverGenFor(ownerSID)
	effTurnID := firstNonEmpty(turnID, target.TurnID)
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		const chunkSize = 384 * 1024
		const maxChunks = 32
		var rawBuf []byte
		offset := 0
		var pullErr error
		for chunkIdx := 0; chunkIdx < maxChunks; chunkIdx++ {
			var chunkRes agentsvc.ItemDetailChunkResult
			if useLocal {
				chunkRes, pullErr = localSvc.LoadItemDetail(ctx, sessionID, effTurnID, itemID, offset, chunkSize)
			} else {
				_, pullErr = a.callAgentRPC(ctx, ownerSID, "agent.session.item_detail", map[string]any{
					"session_id": sessionID,
					"turn_id":    effTurnID,
					"item_id":    itemID,
					"offset":     offset,
					"max_bytes":  chunkSize,
				}, &chunkRes)
			}
			if pullErr != nil {
				break
			}
			if len(rawBuf) == 0 && chunkRes.TotalBytes > 0 && chunkRes.TotalBytes <= 12*1024*1024 {
				rawBuf = make([]byte, 0, chunkRes.TotalBytes)
			}
			rawBuf = append(rawBuf, chunkRes.Chunk...)
			if !chunkRes.HasMore || chunkRes.NextOffset <= offset {
				break
			}
			offset = chunkRes.NextOffset
		}
		var fullItem agentsvc.TurnItem
		if pullErr == nil {
			if len(rawBuf) == 0 {
				pullErr = errors.New("empty item payload")
			} else {
				pullErr = json.Unmarshal(rawBuf, &fullItem)
			}
		}
		finish := func() {
			view := a.agent.ensureSessionView(sessionID)
			view.activeItemPulls = max(0, view.activeItemPulls-1)
			cur := view.lookupRenderItem(effTurnID, itemID)
			if cur != nil {
				cur.DetailLoading = false
			}
			if !useLocal && a.serverGenFor(ownerSID) != gen {
				a.invalidateAllWindows()
				return
			}
			if pullErr != nil {
				if agentErrIsMethodNotFound(pullErr) {
					view.pullUnsupportedGen = a.serverGenFor(ownerSID)
					if cur != nil {
						cur.DetailError = true
					}
					view.contentSeq++
					a.invalidateAllWindows()
					return
				}
				if cur != nil {
					cur.DetailError = true
				}
				view.contentSeq++
				a.invalidateAllWindows()
				return
			}
			if cur != nil {
				sess, _ := a.agentFindSession(sessionID)
				applyPulledTurnItemDetail(cur, fullItem, sess)
			}
			view.contentSeq++
			a.agentScheduleAutoItemPulls(sessionID, view)
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
			mygo.RunOnMain(finish)
		} else {
			finish()
		}
	}
	if a.runtimeReady {
		go run()
	} else {
		run()
	}
}

func applyPulledTurnItemDetail(dst *agentRenderItem, full agentsvc.TurnItem, sess agentsvc.Session) {
	if dst == nil {
		return
	}
	text := full.Text
	if dst.Kind == "user" {
		text = agentUserMessageText(text, sess)
	}
	if text != "" || full.Text == "" {
		dst.Text = text
	}
	if full.ThoughtSummary != "" || dst.ThoughtSummary == "" || agentTextLooksTruncated(dst.ThoughtSummary) {
		dst.ThoughtSummary = full.ThoughtSummary
	}
	if full.ThoughtText != "" || dst.ThoughtText == "" || agentTextLooksTruncated(dst.ThoughtText) {
		dst.ThoughtText = full.ThoughtText
	}
	if full.Command != "" {
		dst.Command = agentsvc.UnwrapShellCommand(full.Command)
	}
	if full.Cwd != "" {
		dst.Cwd = full.Cwd
	}
	if full.Output != "" || agentTextLooksTruncated(dst.Output) {
		dst.Output = full.Output
	}
	if full.Query != "" {
		dst.Query = full.Query
	}
	if len(full.Actions) > 0 {
		acts := append([]agentsvc.CommandActionMeta(nil), full.Actions...)
		for i := range acts {
			if acts[i].Command != "" {
				acts[i].Command = agentsvc.UnwrapShellCommand(acts[i].Command)
			}
		}
		dst.Actions = acts
	}
	if len(full.Changes) > 0 {
		dst.Changes = append([]agentsvc.FileChangeMeta(nil), full.Changes...)
	}
	if len(full.Attachments) > 0 {
		dst.Attachments = cloneAgentStrings(full.Attachments)
	}
	if len(full.Media) > 0 {
		dst.Media = cloneAgentMedia(full.Media)
	}
	if len(full.Skills) > 0 {
		dst.Skills = cloneAgentSkills(full.Skills)
	}
	if len(full.Mentions) > 0 {
		dst.Mentions = cloneAgentMentions(full.Mentions)
	}
	if full.Citations != nil {
		dst.Citations = cloneAgentCitations(full.Citations)
	}
	if len(full.Subagents) > 0 {
		dst.Subagents = cloneAgentSubagents(full.Subagents)
	}
	dst.HasDetail = dst.HasDetail || full.HasDetail
	dst.DetailTruncated = false
	dst.DetailError = false
}

func agentIsAutoPullProseKind(kind string) bool {
	switch kind {
	case "user", "assistant", "commentary", "plan":
		return true
	default:
		return false
	}
}

func (a *app) agentScheduleAutoItemPulls(sessionID string, sv *agentSessionView) {
	if sessionID == "" || sv == nil || a.agentPullUnsupported(sessionID, sv) {
		return
	}
	const maxConcurrentAutoPulls = 2
	for i := len(sv.items) - 1; i >= 0 && sv.activeItemPulls < maxConcurrentAutoPulls; i-- {
		it := sv.items[i]
		if it == nil || it.ID == "" || !it.Completed || it.Status == "running" {
			continue
		}
		if !agentIsAutoPullProseKind(it.Kind) {
			continue
		}
		if !it.DetailTruncated || it.DetailLoading || it.DetailError {
			continue
		}
		a.agentStartItemDetailPull(sessionID, it.TurnID, it.ID, false)
	}
}

// markCodexPanesPrependAnchor remembers where each pane showing sessionID was
// scrolled before older turns were inserted above its content.
func (a *app) markAgentPanesPrependAnchor(sessionID string) {
	for _, pv := range a.agent.panes {
		if pv == nil || pv.lastSessionID != sessionID {
			continue
		}
		pv.prependAnchor = true
		pv.prependAnchorY = pv.scroll.Y
		pv.prependAnchorMaxY = pv.scroll.MaxY
	}
}

func cloneAgentCitations(c *agentsvc.MemoryCitationMeta) *agentsvc.MemoryCitationMeta {
	if c == nil {
		return nil
	}
	out := &agentsvc.MemoryCitationMeta{
		ThreadIDs: append([]string(nil), c.ThreadIDs...),
	}
	if len(c.Entries) > 0 {
		out.Entries = append([]agentsvc.MemoryCitationEntryMeta(nil), c.Entries...)
	}
	return out
}

func cloneAgentSubagents(in []agentsvc.SubagentStateMeta) []agentsvc.SubagentStateMeta {
	if len(in) == 0 {
		return nil
	}
	return append([]agentsvc.SubagentStateMeta(nil), in...)
}

func agentResolveEventItemKind(sv *agentSessionView, ev agentsvc.SessionEvent) string {
	switch ev.Status {
	case "", "running", "completed", "failed", "interrupted", "declined":
		if ev.Item != nil && ev.Item.Kind != "" {
			return ev.Item.Kind
		}
		if sv != nil && ev.ItemID != "" {
			if existing := sv.lookupRenderItem(ev.TurnID, ev.ItemID); existing != nil && existing.Kind != "" {
				return existing.Kind
			}
		}
		return "assistant"
	default:
		return ev.Status
	}
}

func agentTextLooksTruncated(s string) bool {
	return strings.HasSuffix(s, "\n…") || strings.Contains(s, "\n…\n") || strings.Contains(s, "… [truncated]")
}

func agentShouldPreferIncomingText(cur, incoming string) bool {
	if strings.TrimSpace(incoming) == "" {
		return false
	}
	if strings.TrimSpace(cur) == "" {
		return true
	}
	if agentTextLooksTruncated(incoming) && len(cur) > len(incoming) {
		return false
	}
	return len(incoming) >= len(cur)
}

func copyTurnItemMeta(dst *agentRenderItem, src *agentsvc.TurnItem) {
	if dst == nil || src == nil {
		return
	}
	if src.Phase != "" {
		dst.Phase = src.Phase
	}
	if src.Source != "" {
		dst.Source = src.Source
	}
	if src.ProcessID != "" {
		dst.ProcessID = src.ProcessID
	}
	if src.Command != "" {
		dst.Command = agentsvc.UnwrapShellCommand(src.Command)
	}
	if src.Cwd != "" {
		dst.Cwd = src.Cwd
	}
	if src.Output != "" {
		if dst.Output == "" || !agentTextLooksTruncated(src.Output) || len(src.Output) >= len(dst.Output) {
			dst.Output = src.Output
		}
	}
	if src.ExitCode != nil {
		v := *src.ExitCode
		dst.ExitCode = &v
	}
	if len(src.Actions) > 0 {
		acts := append([]agentsvc.CommandActionMeta(nil), src.Actions...)
		for i := range acts {
			if acts[i].Command != "" {
				acts[i].Command = agentsvc.UnwrapShellCommand(acts[i].Command)
			}
		}
		dst.Actions = acts
	}
	if len(src.Changes) > 0 {
		dst.Changes = append([]agentsvc.FileChangeMeta(nil), src.Changes...)
	}
	if src.ToolServer != "" {
		dst.ToolServer = src.ToolServer
	}
	if src.ToolName != "" {
		dst.ToolName = src.ToolName
	}
	if src.Query != "" {
		dst.Query = src.Query
	}
	preferText := agentShouldPreferIncomingText(dst.Text, src.Text)
	if dst.Kind == "user" {
		preferText = agentPreferIncomingUserText(dst.Text, src.Text)
	}
	if preferText {
		dst.Text = src.Text
	}
	if agentShouldPreferIncomingText(dst.ThoughtSummary, src.ThoughtSummary) {
		dst.ThoughtSummary = src.ThoughtSummary
	}
	if agentShouldPreferIncomingText(dst.ThoughtText, src.ThoughtText) {
		dst.ThoughtText = src.ThoughtText
	}
	if src.DurationMs > 0 {
		dst.DurationMs = src.DurationMs
	}
	if len(src.Attachments) > 0 {
		dst.Attachments = cloneAgentStrings(src.Attachments)
	}
	if len(src.Media) > 0 {
		dst.Media = cloneAgentMedia(src.Media)
	}
	if len(src.Skills) > 0 {
		dst.Skills = cloneAgentSkills(src.Skills)
	}
	if len(src.Mentions) > 0 {
		dst.Mentions = cloneAgentMentions(src.Mentions)
	}
	if src.Citations != nil {
		dst.Citations = cloneAgentCitations(src.Citations)
	}
	if len(src.Subagents) > 0 {
		dst.Subagents = cloneAgentSubagents(src.Subagents)
	}
	if src.StartedAtMs > 0 {
		dst.StartedAtMs = src.StartedAtMs
		if dst.Kind == "user" && dst.SentAtMs <= 0 {
			dst.SentAtMs = src.StartedAtMs
		}
	}
	if src.CompletedAtMs > 0 {
		dst.CompletedAtMs = src.CompletedAtMs
	}
	if src.DurationMs > 0 {
		dst.DurationMs = src.DurationMs
	}
	if src.ApprovalOutcome != "" {
		dst.ApprovalOutcome = src.ApprovalOutcome
	}
	if src.HandlerAttribution != "" {
		dst.HandlerAttribution = src.HandlerAttribution
	}
	if src.CompactedFromTokens > 0 {
		dst.CompactedFromTokens = src.CompactedFromTokens
	}
	if src.CompactedToTokens > 0 {
		dst.CompactedToTokens = src.CompactedToTokens
	}
	if src.HasDetail {
		dst.HasDetail = true
	}
	if !src.DetailTruncated && dst.DetailTruncated {
		dst.DetailTruncated = false
		dst.DetailLoading = false
		dst.DetailError = false
	}
}

func appendBoundedOutput(cur, delta string) string {
	if delta == "" {
		return cur
	}
	if len(cur)+len(delta) <= agentMaxClientOutputBytes {
		return cur + delta
	}
	combined := cur + delta
	const marker = "\n…\n"
	if agentMaxClientOutputBytes <= len(marker)+16 {
		cut := agentMaxClientOutputBytes
		for cut > 0 && !utf8.RuneStart(combined[cut]) {
			cut--
		}
		return combined[:cut]
	}
	budget := agentMaxClientOutputBytes - len(marker)
	headLen := budget / 2
	tailLen := budget - headLen
	for headLen > 0 && !utf8.RuneStart(combined[headLen]) {
		headLen--
	}
	tailStart := len(combined) - tailLen
	for tailStart < len(combined) && !utf8.RuneStart(combined[tailStart]) {
		tailStart++
	}
	return combined[:headLen] + marker + combined[tailStart:]
}

func (a *app) applyAgentHydrateResult(res agentsvc.HydrateResult) {
	if res.Session.ID == "" {
		return
	}
	sv := a.agent.ensureSessionView(res.Session.ID)
	beforeItems := len(sv.items)
	prevItems := sv.items
	prevTruncated := sv.truncated
	prevOldestTurnID := sv.oldestLoadedTurnID
	hasEarlier := agentHydrateHasEarlierTurns(res)
	sv.hydrated = true
	sv.sideChatCompletedTurnID = ""
	if res.Session.SideChat != nil {
		sv.sideChatCompletedTurnID = res.Session.SideChat.CompletedTurnID
	}
	sv.needsHydrate = false
	sv.hydrating = false
	sv.hydrateAttempt = 0
	sv.hydrateError = false
	sv.olderBusy = false
	sv.olderError = false
	if len(res.Turns) > 0 {
		sv.truncated = hasEarlier
		sv.oldestLoadedTurnID = firstAgentTurnID(res.Turns)
	} else if hasEarlier {
		sv.truncated = true
	} else {
		sv.truncated = false
	}
	if res.LastSeq > sv.lastSeq {
		sv.lastSeq = res.LastSeq
	}
	// Hydration is authoritative: clear a stale active turn left over from a
	// turn that ended while the client was disconnected.
	sv.activeTurnID = res.ActiveTurnID
	if res.Session.Status != "" {
		sv.status = res.Session.Status
		if res.Session.Status != "running" {
			sv.compacting = false
			clearAgentSessionRetry(sv)
		}
	}
	sv.turnError = res.Session.LastError
	sv.interrupted = res.Session.Status == "interrupted"
	sv.turnDiff = res.TurnDiff
	a.syncTurnDiffPreviewPanes(res.Session.ID, res.TurnDiff)
	sv.goal = cloneThreadGoal(res.Goal)
	if sv.goal == nil && res.Session.Schedulers.Goal != nil {
		sv.goal = res.Session.Schedulers.Goal.Clone()
	}
	sv.orchestrator = res.Session.Schedulers.Orchestrator.Clone()
	if sv.orchestrator == nil || !sv.orchestrator.Enabled || !strings.EqualFold(sv.orchestrator.Phase, "execute") {
		sv.orchestratorSoftGateNotice = ""
	}
	if res.Session.Schedulers.Swarm != nil && strings.TrimSpace(res.Session.Schedulers.Swarm.SwarmID) != "" && sv.swarmBoard == nil && a.hasAttachedServerForSession(res.Session.ID) {
		a.requestSwarmBoardDeltaOnce(res.Session.ID, res.Session.Schedulers.Swarm.SwarmID, 0)
	}
	if len(res.Warnings) > 0 {
		sv.warnings = append([]string(nil), res.Warnings...)
	} else {
		sv.warnings = nil
	}
	sv.modelReroute = res.ModelReroute
	if nTurns := len(res.Turns); nTurns > 0 && res.Turns[nTurns-1].TurnID != "" {
		sv.latestTurnID = res.Turns[nTurns-1].TurnID
	}
	if a.prefs.Developer.PromptSuggestions &&
		res.PromptSuggestion != nil &&
		strings.TrimSpace(res.PromptSuggestion.Text) != "" &&
		strings.TrimSpace(res.PromptSuggestion.TurnID) != "" &&
		res.ActiveTurnID == "" &&
		sv.status != "running" {
		sv.promptSuggestion = &agentsvc.PromptSuggestion{
			TurnID: strings.TrimSpace(res.PromptSuggestion.TurnID),
			Text:   strings.TrimSpace(res.PromptSuggestion.Text),
		}
		if sv.latestTurnID == "" {
			sv.latestTurnID = sv.promptSuggestion.TurnID
		}
	} else if !a.prefs.Developer.PromptSuggestions || res.ActiveTurnID != "" || sv.status == "running" || len(res.Turns) > 0 {
		sv.promptSuggestion = nil
	}
	attachChanged := a.applyAgentAttachResult(res.Session.ID, res)

	if len(res.Turns) == 0 && len(sv.items) > 0 {
		// Preserve locally streamed/optimistic items if backend hasn't flushed turn to disk yet.
		if attachChanged {
			sv.contentSeq++
		}
		a.recordAgentHydrateDiag(res, sv, beforeItems, true)
		return
	}

	prevUsed := make([]bool, len(prevItems))
	matchPrevItem := func(turnID string, it agentsvc.TurnItem) *agentRenderItem {
		if it.ID != "" {
			if p := sv.lookupRenderItem(turnID, it.ID); p != nil {
				for idx, cand := range prevItems {
					if cand == p {
						prevUsed[idx] = true
						break
					}
				}
				return p
			}
		}
		if it.Kind == "user" {
			itTrim := strings.TrimSpace(it.Text)
			for idx, cand := range prevItems {
				if prevUsed[idx] || cand == nil || !cand.optimistic || cand.Kind != "user" {
					continue
				}
				if cand.TurnID != "" && turnID != "" && cand.TurnID != turnID {
					continue
				}
				if (cand.Phase == "steer") != (it.Phase == "steer") {
					continue
				}
				if itTrim != "" && strings.TrimSpace(cand.Text) != "" && strings.TrimSpace(cand.Text) != itTrim {
					continue
				}
				prevUsed[idx] = true
				return cand
			}
		}
		return nil
	}

	var items []*agentRenderItem
	byID := make(map[string]*agentRenderItem)
	byTurnAndID := make(map[string]*agentRenderItem)

	// Preserve contiguous already-loaded earlier turns in memory when a bounded
	// re-hydrate returns only the newest suffix of the same thread.
	preservedOlderTurns := make(map[string]bool)
	if len(prevItems) > 0 && len(res.Turns) > 0 && hasEarlier {
		newTurnSet := make(map[string]bool, len(res.Turns))
		for _, t := range res.Turns {
			if t.TurnID != "" {
				newTurnSet[t.TurnID] = true
			}
		}
		firstNewTurnID := res.Turns[0].TurnID
		var olderPrefix []*agentRenderItem
		lastOlderTurnID := ""
		sawOverlap := false
		for idx, cand := range prevItems {
			if cand == nil || cand.optimistic {
				continue
			}
			if cand.TurnID != "" && newTurnSet[cand.TurnID] {
				if cand.TurnID == firstNewTurnID {
					sawOverlap = true
				}
				break
			}
			if cand.TurnID == "" {
				olderPrefix = nil
				break
			}
			olderPrefix = append(olderPrefix, cand)
			lastOlderTurnID = cand.TurnID
			_ = idx
		}
		if len(olderPrefix) > 0 && (sawOverlap || (res.PreviousTurnID != "" && lastOlderTurnID == res.PreviousTurnID)) {
			for idx, cand := range prevItems {
				if cand == nil || cand.optimistic {
					continue
				}
				if cand.TurnID != "" && newTurnSet[cand.TurnID] {
					break
				}
				prevUsed[idx] = true
			}
			for _, cand := range olderPrefix {
				_ = agentItemKey(cand)
				items = append(items, cand)
				if cand.TurnID != "" {
					preservedOlderTurns[cand.TurnID] = true
				}
				if cand.ID != "" {
					byID[cand.ID] = cand
					if cand.TurnID != "" {
						byTurnAndID[agentTurnItemMapKey(cand.TurnID, cand.ID)] = cand
					}
					byTurnAndID[agentTurnItemMapKey("", cand.ID)] = cand
				}
			}
			if prevOldestTurnID != "" {
				sv.oldestLoadedTurnID = prevOldestTurnID
			} else if olderPrefix[0].TurnID != "" {
				sv.oldestLoadedTurnID = olderPrefix[0].TurnID
			}
			sv.truncated = prevTruncated
		}
	}
	if sv.turnOmitted != nil {
		for tid := range sv.turnOmitted {
			if !preservedOlderTurns[tid] {
				delete(sv.turnOmitted, tid)
			}
		}
	}

	for turnIdx, t := range res.Turns {
		if t.TurnID != "" && t.DurationMs > 0 {
			sv.turnDurationMs[t.TurnID] = t.DurationMs
		}
		if t.TurnID != "" && t.CompletedAtMs > 0 {
			sv.turnCompletedAtMs[t.TurnID] = t.CompletedAtMs
		}
		sv.setTurnOmittedFromHydrateTurn(t)
		var lastTurnAssistant *agentRenderItem
		for _, it := range t.Items {
			matchItem := it
			if it.Kind == "user" {
				matchItem.Text = agentUserMessageText(it.Text, res.Session)
			}
			prev := matchPrevItem(t.TurnID, matchItem)
			itemText := matchItem.Text
			ri := agentRenderItemFromHydrate(t, it, itemText)
			if prev != nil {
				if prev.uiKey != "" {
					ri.uiKey = prev.uiKey
				}
				if prev.SentAtMs > 0 && ri.SentAtMs <= 0 {
					ri.SentAtMs = prev.SentAtMs
				}
				if ri.DetailTruncated && !prev.DetailTruncated {
					ri.Text = prev.Text
					ri.ThoughtSummary = prev.ThoughtSummary
					ri.ThoughtText = prev.ThoughtText
					ri.Output = prev.Output
					if len(prev.Changes) > 0 {
						ri.Changes = append([]agentsvc.FileChangeMeta(nil), prev.Changes...)
					}
					ri.DetailTruncated = false
					ri.HasDetail = ri.HasDetail || prev.HasDetail
				} else {
					if ri.DetailTruncated && prev.DetailLoading {
						ri.DetailLoading = true
					}
					preferIncoming := agentShouldPreferIncomingText(prev.Text, ri.Text)
					if it.Kind == "user" {
						preferIncoming = agentPreferIncomingUserText(prev.Text, ri.Text)
					}
					if !preferIncoming {
						ri.Text = prev.Text
					}
					if !agentShouldPreferIncomingText(prev.ThoughtSummary, ri.ThoughtSummary) {
						ri.ThoughtSummary = prev.ThoughtSummary
					}
					if !agentShouldPreferIncomingText(prev.ThoughtText, ri.ThoughtText) {
						ri.ThoughtText = prev.ThoughtText
					}
					if prev.Output != "" && (ri.Output == "" || (strings.HasSuffix(ri.Output, "\n…") && len(prev.Output) > len(ri.Output))) {
						ri.Output = prev.Output
					}
				}
				if len(ri.Mentions) == 0 && len(prev.Mentions) > 0 {
					ri.Mentions = cloneAgentMentions(prev.Mentions)
				}
				if len(ri.Skills) == 0 && len(prev.Skills) > 0 {
					ri.Skills = cloneAgentSkills(prev.Skills)
				}
				if len(ri.Media) == 0 && len(prev.Media) > 0 {
					ri.Media = cloneAgentMedia(prev.Media)
				}
				if len(ri.Attachments) == 0 && len(prev.Attachments) > 0 {
					ri.Attachments = cloneAgentStrings(prev.Attachments)
				}
				if ri.ApprovalOutcome == "" && prev.ApprovalOutcome != "" {
					ri.ApprovalOutcome = prev.ApprovalOutcome
				}
				if ri.HandlerAttribution == "" && prev.HandlerAttribution != "" {
					ri.HandlerAttribution = prev.HandlerAttribution
				}
				if ri.Kind == "compaction" {
					if ri.CompactedFromTokens <= 0 && prev.CompactedFromTokens > 0 {
						ri.CompactedFromTokens = prev.CompactedFromTokens
					}
					if ri.CompactedToTokens <= 0 && prev.CompactedToTokens > 0 {
						ri.CompactedToTokens = prev.CompactedToTokens
					}
					if ri.DurationMs <= 0 && prev.DurationMs > 0 {
						ri.DurationMs = prev.DurationMs
					}
				}
			}
			if ri.uiKey == "" && ri.ID != "" {
				if existing := byID[ri.ID]; existing != nil && existing != ri &&
					existing.TurnID != "" && ri.TurnID != "" && existing.TurnID != ri.TurnID {
					ri.uiKey = ri.TurnID + ":" + ri.ID
				} else {
					ri.uiKey = ri.ID
				}
			}
			_ = agentItemKey(ri)
			if ri.Kind == "compaction" && len(items) > 0 {
				last := items[len(items)-1]
				if last != nil && last.Kind == "compaction" && (last.TurnID == ri.TurnID || last.TurnID == "" || ri.TurnID == "") {
					if last.CompactedFromTokens <= 0 && ri.CompactedFromTokens > 0 {
						last.CompactedFromTokens = ri.CompactedFromTokens
					}
					if last.CompactedToTokens <= 0 && ri.CompactedToTokens > 0 {
						last.CompactedToTokens = ri.CompactedToTokens
					}
					if last.DurationMs <= 0 && ri.DurationMs > 0 {
						last.DurationMs = ri.DurationMs
					}
					if ri.Completed {
						last.Completed = true
						last.Status = "completed"
					}
					continue
				}
			}
			applyPendingItemApproval(sv, ri)
			if ri.Kind == "assistant" && ri.Phase != "commentary" {
				lastTurnAssistant = ri
			}
			items = append(items, ri)
			if ri.ID != "" {
				byID[ri.ID] = ri
				if ri.TurnID != "" {
					byTurnAndID[agentTurnItemMapKey(ri.TurnID, ri.ID)] = ri
				}
				byTurnAndID[agentTurnItemMapKey("", ri.ID)] = ri
			}
		}
		if t.Status == "interrupted" {
			if lastTurnAssistant != nil {
				lastTurnAssistant.Status = "interrupted"
				lastTurnAssistant.Completed = true
			}
			if turnIdx == len(res.Turns)-1 && res.ActiveTurnID == "" && sv.status != "running" {
				sv.interrupted = true
			}
		} else if turnIdx == len(res.Turns)-1 && t.Status != "" && res.Session.Status != "interrupted" {
			sv.interrupted = false
		}
		if turnIdx == len(res.Turns)-1 && res.ActiveTurnID == "" && sv.status != "running" {
			if t.ErrorMessage != "" {
				sv.turnError = t.ErrorMessage
			} else if t.Status == "completed" && res.Session.LastError == "" {
				sv.turnError = ""
			}
		}
	}
	// Preserve any unmatched optimistic user prompt or steer sent while hydrate was in flight.
	if sv.status == "running" || res.ActiveTurnID != "" {
		for idx, prev := range prevItems {
			if prevUsed[idx] || prev == nil || !prev.optimistic || prev.Kind != "user" {
				continue
			}
			if prev.TurnID != "" && res.ActiveTurnID != "" && prev.TurnID != res.ActiveTurnID {
				continue
			}
			_ = agentItemKey(prev)
			items = append(items, prev)
			if prev.ID != "" {
				byID[prev.ID] = prev
				if prev.TurnID != "" {
					byTurnAndID[agentTurnItemMapKey(prev.TurnID, prev.ID)] = prev
				}
				byTurnAndID[agentTurnItemMapKey("", prev.ID)] = prev
			}
		}
	}
	sv.items = items
	sv.itemByID = byID
	sv.itemByTurnAndID = byTurnAndID
	var hydratedSchedEvents []agentsvc.SchedulerEventMeta
	for _, ri := range items {
		if ri != nil && ri.Kind == "scheduler_event" && ri.SchedulerEvent != nil {
			hydratedSchedEvents = append(hydratedSchedEvents, *ri.SchedulerEvent)
		}
	}
	if len(hydratedSchedEvents) > 0 {
		sv.schedulerEvents = hydratedSchedEvents
	}
	sv.pendingItemApprovals = nil
	recomputeAgentBackgroundRunningTools(sv)
	// Persisted turns can still carry "running" items when the server died
	// mid-turn; settle them against the authoritative session status.
	finalizeAgentStaleTurnItems(sv, res.Session.Status)
	sv.contentSeq++
	a.agentScheduleAutoItemPulls(res.Session.ID, sv)
	a.recordAgentHydrateDiag(res, sv, beforeItems, false)
}

// codexRenderItemFromHydrate maps one hydrated turn item into the render
// model shared by full hydration and on-demand older-history paging. text is
// the display text after session-specific restoration.
func agentRenderItemFromHydrate(t agentsvc.HydrateTurn, it agentsvc.TurnItem, text string) *agentRenderItem {
	var exitCode *int32
	if it.ExitCode != nil {
		v := *it.ExitCode
		exitCode = &v
	}
	status := it.Status
	completed := status != "running"
	if t.Status == "interrupted" && (status == "" || status == "running" || status == "inProgress") {
		status = "interrupted"
		completed = true
	}
	acts := append([]agentsvc.CommandActionMeta(nil), it.Actions...)
	for i := range acts {
		if acts[i].Command != "" {
			acts[i].Command = agentsvc.UnwrapShellCommand(acts[i].Command)
		}
	}
	sentAt := t.StartedAtMs
	if sentAt <= 0 && it.Kind == "user" {
		sentAt = it.StartedAtMs
	}
	return &agentRenderItem{
		ID:                  it.ID,
		TurnID:              t.TurnID,
		Kind:                it.Kind,
		Phase:               it.Phase,
		Source:              it.Source,
		ProcessID:           it.ProcessID,
		Text:                text,
		ThoughtSummary:      it.ThoughtSummary,
		ThoughtText:         it.ThoughtText,
		Command:             agentsvc.UnwrapShellCommand(it.Command),
		Cwd:                 it.Cwd,
		Output:              it.Output,
		ExitCode:            exitCode,
		Actions:             acts,
		Changes:             append([]agentsvc.FileChangeMeta(nil), it.Changes...),
		ToolServer:          it.ToolServer,
		ToolName:            it.ToolName,
		Query:               it.Query,
		Status:              status,
		StartedAtMs:         it.StartedAtMs,
		CompletedAtMs:       it.CompletedAtMs,
		DurationMs:          it.DurationMs,
		SentAtMs:            sentAt,
		Completed:           completed,
		Attachments:         cloneAgentStrings(it.Attachments),
		Media:               cloneAgentMedia(it.Media),
		Skills:              cloneAgentSkills(it.Skills),
		Mentions:            cloneAgentMentions(it.Mentions),
		Citations:           cloneAgentCitations(it.Citations),
		Subagents:           cloneAgentSubagents(it.Subagents),
		ApprovalOutcome:     it.ApprovalOutcome,
		HandlerAttribution:  it.HandlerAttribution,
		CompactedFromTokens: it.CompactedFromTokens,
		CompactedToTokens:   it.CompactedToTokens,
		DetailTruncated:     it.DetailTruncated,
		HasDetail:           it.HasDetail,
		SchedulerEvent:      cloneSchedulerEventMeta(it.SchedulerEvent),
	}
}

func cloneSchedulerEventMeta(ev *agentsvc.SchedulerEventMeta) *agentsvc.SchedulerEventMeta {
	if ev == nil {
		return nil
	}
	cp := *ev
	return &cp
}

func firstAgentTurnID(turns []agentsvc.HydrateTurn) string {
	for _, t := range turns {
		if t.TurnID != "" {
			return t.TurnID
		}
	}
	return ""
}

func (sv *agentSessionView) rebuildItemIndexes() {
	sv.itemByID = make(map[string]*agentRenderItem, len(sv.items))
	sv.itemByTurnAndID = make(map[string]*agentRenderItem, len(sv.items))
	for _, ri := range sv.items {
		sv.indexRenderItem(ri)
	}
}

func applyPendingItemApproval(sv *agentSessionView, ri *agentRenderItem) {
	if sv == nil || ri == nil || ri.ID == "" || len(sv.pendingItemApprovals) == 0 {
		return
	}
	pend, ok := sv.pendingItemApprovals[ri.ID]
	if !ok {
		return
	}
	if ri.ApprovalOutcome == "" && pend.outcome != "" {
		ri.ApprovalOutcome = pend.outcome
	}
	if ri.HandlerAttribution == "" && pend.attribution != "" {
		ri.HandlerAttribution = pend.attribution
	}
	delete(sv.pendingItemApprovals, ri.ID)
}

func (a *app) applyAgentSessionEvent(ev agentsvc.SessionEvent) {
	if ev.SessionID == "" {
		return
	}
	sv := a.agent.ensureSessionView(ev.SessionID)
	if ev.Seq > 0 {
		if ev.Seq <= sv.lastSeq {
			return
		}
		sv.lastSeq = ev.Seq
	}
	if agentModelStepKind(ev.Status) && (ev.Type == "item_started" || ev.Type == "item_completed") {
		a.recordAgentRunningToolsDiag(sv, ev)
		markAgentBackgroundRunningTools(sv, ev.TurnID)
	} else if ev.Type == "turn_plan_updated" {
		markAgentBackgroundRunningTools(sv, ev.TurnID)
	}
	switch ev.Type {
	case "queue_updated", "queued_turn_dispatched", "queued_turn_failed":
		a.applyAgentQueueSessionEvent(sv, ev)
		return
	case "request_opened":
		a.applyAgentRequestOpened(sv, ev)
		return
	case "request_resolved":
		a.applyAgentRequestResolved(sv, ev)
		return
	case "token_usage_updated":
		a.applyAgentTokenUsageUpdated(sv, ev)
		return
	case "compacted":
		a.applyAgentCompacted(sv, ev)
		return
	case "turn_diff_updated":
		sv.turnDiff = ev.Text
		a.syncTurnDiffPreviewPanes(ev.SessionID, ev.Text)
		return
	case "thread_reverted":
		sv.turnDiff = ""
		a.syncTurnDiffPreviewPanes(ev.SessionID, "")
		sv.promptSuggestion = nil
		if sv.rewindInFlight > 0 {
			return
		}
		a.agentRehydrateSessionWithReset(ev.SessionID, true)
		return
	case "thread_goal_updated":
		sv.goal = cloneThreadGoal(ev.Goal)
		return
	case "thread_goal_cleared":
		sv.goal = nil
		return
	case "scheduler_event":
		a.applyAgentSchedulerEvent(sv, ev)
		return
	case "swarm_board_delta":
		if ev.SwarmDelta != nil {
			a.applyAgentSwarmBoardDelta(ev.SessionID, *ev.SwarmDelta)
		}
		return
	case "warning_dismissed":
		key := strings.TrimSpace(ev.WarningKey)
		if key == "" {
			key = agentsvc.SessionWarningKey(ev.Text)
		}
		if key == "" {
			return
		}
		kept := make([]string, 0, len(sv.warnings))
		for _, existing := range sv.warnings {
			if agentsvc.SessionWarningKey(existing) != key {
				kept = append(kept, existing)
			}
		}
		sv.warnings = kept
		return
	case "mcp_auth_required":
		a.recordClaudeMCPAuthRequired(ev.SessionID, ev.Text)
		return
	case "warning", "guardian_warning":
		if msg := strings.TrimSpace(ev.Text); msg != "" {
			key := agentsvc.SessionWarningKey(msg)
			dup := false
			for _, existing := range sv.warnings {
				if agentsvc.SessionWarningKey(existing) == key {
					dup = true
					break
				}
			}
			if !dup {
				sv.warnings = append(sv.warnings, msg)
			}
		}
		return
	case "model_rerouted":
		if msg := strings.TrimSpace(ev.Text); msg != "" {
			sv.modelReroute = msg
		}
		return
	case "prompt_suggestion":
		if a.prefs.Developer.PromptSuggestions {
			txt := strings.TrimSpace(ev.Text)
			tid := strings.TrimSpace(ev.TurnID)
			if txt != "" && tid != "" && sv.activeTurnID == "" && sv.status != "running" && !sv.interrupted && sv.status != "error" && (sv.latestTurnID == "" || sv.latestTurnID == tid) {
				sv.promptSuggestion = &agentsvc.PromptSuggestion{TurnID: tid, Text: txt}
				if sv.latestTurnID == "" {
					sv.latestTurnID = tid
				}
			}
		}
		return
	case "guardian_review":
		return
	case "thread_name_updated":
	default:
		sv.contentSeq++
	}

	findOrCreate := func(itemID, turnID, kind string) *agentRenderItem {
		if itemID != "" {
			if existing := sv.lookupRenderItem(turnID, itemID); existing != nil {
				if turnID != "" && existing.TurnID == "" {
					existing.TurnID = turnID
					sv.indexRenderItem(existing)
				}
				applyPendingItemApproval(sv, existing)
				return existing
			}
		}
		if kind == "compaction" && len(sv.items) > 0 {
			if last := sv.items[len(sv.items)-1]; last != nil && last.Kind == "compaction" && (last.TurnID == turnID || last.TurnID == "" || turnID == "") {
				if itemID != "" && last.ID != itemID {
					sv.unindexRenderItemID(last.TurnID, last.ID)
					last.ID = itemID
				}
				if turnID != "" && last.TurnID == "" {
					last.TurnID = turnID
				}
				sv.indexRenderItem(last)
				return last
			}
		}
		ri := &agentRenderItem{
			ID:       itemID,
			TurnID:   turnID,
			Kind:     kind,
			Status:   "running",
			SentAtMs: time.Now().UnixMilli(),
		}
		if ri.ID == "" {
			a.agent.localOptimistic++
			ri.ID = fmt.Sprintf("evt-item-%d", a.agent.localOptimistic)
		}
		applyPendingItemApproval(sv, ri)
		sv.items = append(sv.items, ri)
		sv.indexRenderItem(ri)
		return ri
	}

	if ev.Type != "error" && ev.Type != "thread_name_updated" {
		clearAgentSessionRetry(sv)
	}
	var itemKind string
	if ev.Type == "item_started" || ev.Type == "item_completed" {
		itemKind = agentResolveEventItemKind(sv, ev)
		if itemKind == "user" {
			sess, _ := a.agentFindSession(ev.SessionID)
			text := ev.Text
			if text == "" && ev.Item != nil {
				text = ev.Item.Text
			}
			// Compare the server echo and the optimistic row in the same form.
			ev.Text = agentUserMessageText(text, sess)
			if ev.Item != nil && ev.Item.Text != "" {
				itemText := ev.Text
				if ev.Item.Text != text {
					itemText = agentUserMessageText(ev.Item.Text, sess)
				}
				if itemText != ev.Item.Text {
					item := *ev.Item
					item.Text = itemText
					ev.Item = &item
				}
			}
		}
	}

	switch ev.Type {
	case "turn_started":
		sv.activeTurnID = ev.TurnID
		if ev.TurnID != "" {
			sv.latestTurnID = ev.TurnID
		}
		sv.promptSuggestion = nil
		sv.turnError = ""
		sv.interrupted = false
		sv.status = "running"
		a.setAgentSessionStatus(ev.SessionID, "running", "")
		a.notifyAgentTurnStarted(ev.SessionID)
		for _, it := range sv.items {
			if it.optimistic && it.TurnID == "" && it.Phase != "steer" {
				it.TurnID = ev.TurnID
				sv.indexRenderItem(it)
				break
			}
		}
		// A new turn proves any earlier turn is over. Items from that turn
		// that never received item_completed (server restart mid-turn) must
		// not keep spinning behind the new turn.
		for _, it := range sv.items {
			if it == nil || it.Completed || it.TurnID == "" || ev.TurnID == "" || it.TurnID == ev.TurnID {
				continue
			}
			// A background command or active subagent outlives its origin turn;
			// starting a wakeup continuation or follow-up turn must not mark it interrupted.
			if agentItemBackgroundRunning(it) {
				continue
			}
			it.Completed = true
			if it.Status == "" || it.Status == "running" {
				it.Status = "interrupted"
			}
		}

	case "item_started":
		kind := itemKind
		if kind == "user" {
			if !a.applyAgentUserEventItem(sv, ev) {
				ri := findOrCreate(ev.ItemID, ev.TurnID, "user")
				if ev.Phase != "" {
					ri.Phase = ev.Phase
				}
				if ev.Text != "" {
					ri.Text = ev.Text
				}
				copyTurnItemMeta(ri, ev.Item)
				ri.Status = "completed"
				ri.Completed = true
			}
			return
		}
		ri := findOrCreate(ev.ItemID, ev.TurnID, kind)
		ri.Kind = kind
		if ev.Phase != "" {
			ri.Phase = ev.Phase
		}
		if agentShouldPreferIncomingText(ri.Text, ev.Text) {
			ri.Text = ev.Text
		}
		copyTurnItemMeta(ri, ev.Item)
		wasCompleted := ri.Completed
		if ri.Kind == "subagent" && ev.Item != nil && ev.Item.Status != "" {
			ri.Status = ev.Item.Status
			ri.Completed = agentsvc.IsSubagentSettledStatus(ri.Status)
		} else {
			ri.Status = "running"
			ri.Completed = false
		}
		if ri.Kind == "compaction" {
			sv.compacting = false
			noteAgentClientCompactionStarted(sv, ri)
		}
		if wasCompleted && ri.Kind != "subagent" {
			// Item events arriving out of order would leave a row spinning with
			// no further completion coming, so record the inversion itself.
			a.recordAgentItemRestartedDiag(sv, ev, ri)
		}

	case "subagent_updated":
		targetID := ev.ItemID
		if ev.Item != nil && ev.Item.ID != "" {
			targetID = ev.Item.ID
		}
		ri := findOrCreate(targetID, ev.TurnID, "subagent")
		ri.Kind = "subagent"
		if ev.Item != nil && ev.Item.Text != "" {
			ri.Text = ev.Item.Text
		} else if ev.Text != "" {
			ri.Text = ev.Text
		}
		copyTurnItemMeta(ri, ev.Item)
		nextStatus := firstNonEmptyString(ev.Status, ri.Status)
		if ev.Item != nil && ev.Item.Status != "" {
			nextStatus = ev.Item.Status
		}
		if nextStatus != "" {
			ri.Status = nextStatus
		}
		ri.Completed = agentsvc.IsSubagentSettledStatus(ri.Status)

	case "reasoning_summary_part":
		ri := findOrCreate(ev.ItemID, ev.TurnID, "thought")
		if ev.SummaryIndex > 0 && ri.ThoughtSummary != "" && !strings.HasSuffix(ri.ThoughtSummary, "\n\n") {
			ri.ThoughtSummary += "\n\n"
		}

	case "reasoning_summary_delta":
		ri := findOrCreate(ev.ItemID, ev.TurnID, "thought")
		ri.ThoughtSummary += ev.Delta

	case "reasoning_text_delta":
		ri := findOrCreate(ev.ItemID, ev.TurnID, "thought")
		ri.ThoughtText += ev.Delta

	case "agent_delta":
		kind := "assistant"
		if ev.Status == "commentary" {
			kind = "commentary"
		}
		ri := findOrCreate(ev.ItemID, ev.TurnID, kind)
		if ev.Status == "commentary" {
			ri.Kind = "commentary"
		}
		if ev.Phase != "" {
			ri.Phase = ev.Phase
		}
		ri.Text += ev.Delta

	case "command_output_delta":
		ri := findOrCreate(ev.ItemID, ev.TurnID, "command")
		ri.Output = appendBoundedOutput(ri.Output, ev.Delta)

	case "file_change_delta":
		ri := findOrCreate(ev.ItemID, ev.TurnID, "file_change")
		ri.Output = appendBoundedOutput(ri.Output, ev.Delta)

	case "file_change_updated":
		ri := findOrCreate(ev.ItemID, ev.TurnID, "file_change")
		copyTurnItemMeta(ri, ev.Item)
		a.syncFilePreviewAfterFileChange(ev.SessionID, ri.Changes, false)

	case "plan_delta":
		ri := findOrCreate(ev.ItemID, ev.TurnID, "plan")
		if ri.Source == "" {
			ri.Source = "proposed"
		}
		ri.Text += ev.Delta

	case "turn_plan_updated":
		ri := findOrCreate(ev.ItemID, ev.TurnID, "plan")
		if ri.Source == "" {
			ri.Source = "checklist"
		}
		copyTurnItemMeta(ri, ev.Item)
		if ev.Text != "" {
			ri.Text = ev.Text
		}
		planStatus := ""
		if ev.Item != nil && ev.Item.Status != "" {
			planStatus = ev.Item.Status
		} else if ev.Status != "" {
			planStatus = ev.Status
		}
		if planStatus == "running" || planStatus == "inProgress" || planStatus == "pending" {
			ri.Completed = false
			ri.Status = "running"
		} else {
			ri.Completed = true
			ri.Status = "completed"
		}

	case "mcp_progress":
		ri := findOrCreate(ev.ItemID, ev.TurnID, "mcp_tool")
		if ev.Text != "" {
			ri.Text = ev.Text
		}

	case "item_completed":
		kind := itemKind
		if kind == "user" {
			applied := a.applyAgentUserEventItem(sv, ev)
			if ev.Phase == "steer" {
				a.recordAgentSteerDiag(sv, ev)
			}
			if applied {
				return
			}
		}
		ri := findOrCreate(ev.ItemID, ev.TurnID, kind)
		ri.Kind = kind
		thoughtWasRunning := ri.Kind == "thought" && (!ri.Completed || ri.Status == "running")
		a.recordAgentToolSettledDiag(sv, ev, ri)
		if ev.Phase != "" {
			ri.Phase = ev.Phase
		}
		ri.Completed = true
		if ev.DurationMs > 0 {
			ri.DurationMs = ev.DurationMs
		}
		if agentShouldPreferIncomingText(ri.ThoughtSummary, ev.ThoughtSummary) {
			ri.ThoughtSummary = ev.ThoughtSummary
		}
		if agentShouldPreferIncomingText(ri.ThoughtText, ev.ThoughtText) {
			ri.ThoughtText = ev.ThoughtText
		}
		if agentShouldPreferIncomingText(ri.Text, ev.Text) {
			ri.Text = ev.Text
		}
		if ev.Item != nil {
			copyTurnItemMeta(ri, ev.Item)
			if ev.Item.Status != "" && ev.Item.Status != "running" {
				ri.Status = ev.Item.Status
			} else {
				ri.Status = "completed"
			}
		} else {
			ri.Status = "completed"
		}
		if ri.Kind == "compaction" {
			sv.compacting = false
			noteAgentClientCompactionCompleted(sv, ri)
		}
		if ri.Kind == "file_change" {
			a.syncFilePreviewAfterFileChange(ev.SessionID, ri.Changes, true)
		}
		if ri.Kind == "assistant" {
			a.recordAgentAnswerItemDiag(sv, ev, ri)
		}
		if ri.Kind == "thought" {
			a.recordAgentThoughtCompletedDiag(sv, ev, ri, thoughtWasRunning)
		}
		a.settleOvertakenAgentThoughts(sv, ev)

	case "turn_completed":
		a.recordAgentTurnEndLeftoversDiag(sv, ev)
		if ev.Status == "completed" {
			if sess, ok := a.agentFindSession(ev.SessionID); ok && sess.IsSideChat() {
				sv.sideChatCompletedTurnID = ev.TurnID
			}
		}
		sv.compacting = false
		if ev.TurnID != "" && ev.DurationMs > 0 {
			sv.turnDurationMs[ev.TurnID] = ev.DurationMs
		}
		if ev.TurnID != "" {
			sv.turnCompletedAtMs[ev.TurnID] = time.Now().UnixMilli()
			sv.latestTurnID = ev.TurnID
		}
		if ev.TurnID == "" || sv.activeTurnID == ev.TurnID {
			sv.activeTurnID = ""
		}
		sv.interrupted = false
		nextSessStatus := "idle"
		switch ev.Status {
		case "interrupted":
			sv.interrupted = true
			nextSessStatus = "interrupted"
		case "failed":
			nextSessStatus = "error"
		}
		if ev.Status != "completed" {
			sv.promptSuggestion = nil
		}
		lastErr := ev.Error
		if ev.Error != "" {
			sv.turnError = ev.Error
			a.recordDiag("session", "turn_error", map[string]any{
				"session_id": ev.SessionID,
				"turn_id":    ev.TurnID,
				"status":     ev.Status,
				"error":      ev.Error,
			})
		} else if ev.Status != "failed" {
			sv.turnError = ""
		} else {
			lastErr = sv.turnError
		}
		if ev.WillContinue {
			sv.status = "running"
			a.setAgentSessionStatus(ev.SessionID, "running", "")
		} else {
			sv.status = nextSessStatus
			a.setAgentSessionStatus(ev.SessionID, nextSessStatus, lastErr)
		}
		a.reconcileAgentTurnCompletedItems(sv, ev)
		var lastTurnAssistant *agentRenderItem
		for _, it := range sv.items {
			if ev.TurnID == "" || it.TurnID == "" || it.TurnID == ev.TurnID {
				// A background command outlives a normally completed turn; keep
				// it running until the engine reports the process exit. An
				// interrupted or failed turn settles its leftovers instead.
				if ev.Status == "completed" && agentItemBackgroundRunning(it) {
					continue
				}
				if !it.Completed {
					it.Completed = true
					if it.Status == "" || it.Status == "running" {
						if ev.Status == "interrupted" {
							it.Status = "interrupted"
						} else if ev.Status == "failed" && it.Kind == "compaction" {
							it.Status = "failed"
						} else {
							it.Status = "completed"
						}
					}
					if it.Kind == "compaction" {
						noteAgentClientCompactionCompleted(sv, it)
					}
				}
				if it.Kind == "assistant" && it.Phase != "commentary" {
					lastTurnAssistant = it
				}
			}
		}
		if ev.Status == "interrupted" && lastTurnAssistant != nil {
			lastTurnAssistant.Status = "interrupted"
			lastTurnAssistant.Completed = true
		}
		a.recordAgentTurnCompletedDiag(sv, ev)
		a.refreshGitStateAfterTurn(ev.SessionID)

	case "thread_name_updated":
		if ev.Title != "" {
			for i := range a.agent.index.Sessions {
				if a.agent.index.Sessions[i].ID == ev.SessionID {
					a.agent.index.Sessions[i].Title = ev.Title
					break
				}
			}
		}

	case "error":
		if ev.Error != "" {
			attempt, maxAttempts, _, isReconnect := parseAgentReconnectProgress(ev.Error)
			if ev.WillRetry || (isReconnect && (sv.status == "running" || sv.activeTurnID != "")) {
				sv.retryNotice = ev.Error
				sv.retryAttempt = attempt
				sv.retryMax = maxAttempts
				a.recordDiag("session", "reconnecting", map[string]any{
					"session_id": ev.SessionID,
					"turn_id":    ev.TurnID,
					"attempt":    attempt,
					"max":        maxAttempts,
					"will_retry": ev.WillRetry,
					"detail":     ev.Error,
				})
			} else {
				clearAgentSessionRetry(sv)
				if sv.activeTurnID == "" {
					sv.compacting = false
				}
				sv.turnError = ev.Error
				a.recordDiag("session", "error", map[string]any{
					"session_id": ev.SessionID,
					"turn_id":    ev.TurnID,
					"error":      ev.Error,
				})
			}
		}
	}
	a.maybeScheduleWireInspectorRefresh(ev.SessionID, ev.Type)
}

func (a *app) reconcileAgentTurnCompletedItems(sv *agentSessionView, ev agentsvc.SessionEvent) {
	if sv == nil || ev.TurnID == "" || len(ev.TurnItems) == 0 {
		return
	}
	if sv.itemByID == nil {
		sv.itemByID = make(map[string]*agentRenderItem, len(sv.items)+len(ev.TurnItems))
	}
	if sv.itemByTurnAndID == nil {
		sv.itemByTurnAndID = make(map[string]*agentRenderItem, len(sv.items)*2+len(ev.TurnItems)*2)
	}
	for _, it := range sv.items {
		if it != nil {
			sv.indexRenderItem(it)
		}
	}
	sess, _ := a.agentFindSession(ev.SessionID)
	items := ev.TurnItems
	cloned := false
	for i, item := range items {
		if item.Kind != "user" {
			continue
		}
		if text := agentUserMessageText(item.Text, sess); text != item.Text {
			if !cloned {
				items = slices.Clone(items)
				cloned = true
			}
			items[i].Text = text
		}
	}

	findExisting := func(ti agentsvc.TurnItem) (int, *agentRenderItem) {
		if ti.ID != "" {
			if existing := sv.lookupRenderItem(ev.TurnID, ti.ID); existing != nil {
				for idx, it := range sv.items {
					if it == existing {
						return idx, existing
					}
				}
			}
		}
		if ti.Kind == "user" {
			tiTrim := strings.TrimSpace(ti.Text)
			for idx, it := range sv.items {
				if it == nil || it.Kind != "user" {
					continue
				}
				if it.TurnID != ev.TurnID && !(it.optimistic && it.TurnID == "") {
					continue
				}
				if (it.Phase == "steer") != (ti.Phase == "steer") && !(it.optimistic && ti.Phase == "") {
					continue
				}
				if it.optimistic || (tiTrim != "" && strings.TrimSpace(it.Text) == tiTrim) {
					if it.optimistic && ti.ID != "" && sv.lookupRenderItem(ev.TurnID, ti.ID) == nil {
						_ = agentItemKey(it)
						sv.unindexRenderItemID(it.TurnID, it.ID)
						it.ID = ti.ID
						it.TurnID = ev.TurnID
						it.optimistic = false
						sv.indexRenderItem(it)
					}
					return idx, it
				}
			}
		}
		return -1, nil
	}

	var turnStartMs int64
	minInsertIdx := -1
	for idx, it := range sv.items {
		if it != nil && it.TurnID == ev.TurnID {
			if minInsertIdx < 0 {
				minInsertIdx = idx
			}
			if it.Kind == "user" && it.SentAtMs > 0 && turnStartMs == 0 {
				turnStartMs = it.SentAtMs
			}
		}
	}
	if minInsertIdx < 0 {
		minInsertIdx = len(sv.items)
	}

	for i, ti := range items {
		if idx, existing := findExisting(ti); existing != nil {
			if existing.TurnID == "" {
				existing.TurnID = ev.TurnID
				sv.indexRenderItem(existing)
			}
			if existing.Phase == "" && ti.Phase != "" {
				existing.Phase = ti.Phase
			}
			if existing.Source == "" && ti.Source != "" {
				existing.Source = ti.Source
			}
			if existing.ProcessID == "" && ti.ProcessID != "" {
				existing.ProcessID = ti.ProcessID
			}
			if ti.Kind == "commentary" && existing.Kind == "assistant" {
				existing.Kind = "commentary"
			}
			preferIncoming := agentShouldPreferIncomingText(existing.Text, ti.Text)
			if ti.Kind == "user" {
				preferIncoming = agentPreferIncomingUserText(existing.Text, ti.Text)
			}
			if preferIncoming {
				existing.Text = ti.Text
			}
			if agentShouldPreferIncomingText(existing.ThoughtSummary, ti.ThoughtSummary) {
				existing.ThoughtSummary = ti.ThoughtSummary
			}
			if agentShouldPreferIncomingText(existing.ThoughtText, ti.ThoughtText) {
				existing.ThoughtText = ti.ThoughtText
			}
			if existing.Command == "" && ti.Command != "" {
				existing.Command = agentsvc.UnwrapShellCommand(ti.Command)
			}
			if existing.Cwd == "" && ti.Cwd != "" {
				existing.Cwd = ti.Cwd
			}
			if existing.Output == "" && ti.Output != "" {
				existing.Output = ti.Output
			}
			if existing.ExitCode == nil && ti.ExitCode != nil {
				v := *ti.ExitCode
				existing.ExitCode = &v
			}
			if len(existing.Actions) == 0 && len(ti.Actions) > 0 {
				acts := append([]agentsvc.CommandActionMeta(nil), ti.Actions...)
				for k := range acts {
					if acts[k].Command != "" {
						acts[k].Command = agentsvc.UnwrapShellCommand(acts[k].Command)
					}
				}
				existing.Actions = acts
			}
			if len(existing.Changes) == 0 && len(ti.Changes) > 0 {
				existing.Changes = append([]agentsvc.FileChangeMeta(nil), ti.Changes...)
			}
			if existing.ToolServer == "" && ti.ToolServer != "" {
				existing.ToolServer = ti.ToolServer
			}
			if existing.ToolName == "" && ti.ToolName != "" {
				existing.ToolName = ti.ToolName
			}
			if existing.Query == "" && ti.Query != "" {
				existing.Query = ti.Query
			}
			if existing.DurationMs <= 0 && ti.DurationMs > 0 {
				existing.DurationMs = ti.DurationMs
			}
			if existing.CompactedFromTokens <= 0 && ti.CompactedFromTokens > 0 {
				existing.CompactedFromTokens = ti.CompactedFromTokens
			}
			if existing.Status != "failed" && existing.Status != "interrupted" &&
				existing.CompactedToTokens <= 0 && ti.CompactedToTokens > 0 {
				existing.CompactedToTokens = ti.CompactedToTokens
			}
			if (ti.Status == "failed" || ti.Status == "interrupted") &&
				(existing.Status == "" || existing.Status == "running" || existing.Status == "completed") {
				existing.Status = ti.Status
			}
			if ti.Kind == "subagent" {
				if ti.Text != "" {
					existing.Text = ti.Text
				}
				if ti.StartedAtMs > 0 {
					existing.StartedAtMs = ti.StartedAtMs
				}
				if ti.CompletedAtMs > 0 {
					existing.CompletedAtMs = ti.CompletedAtMs
				}
				if ti.DurationMs > 0 {
					existing.DurationMs = ti.DurationMs
				}
				if ti.Status != "" {
					existing.Status = ti.Status
					existing.Completed = agentsvc.IsSubagentSettledStatus(ti.Status)
				}
			}
			if len(existing.Attachments) == 0 && len(ti.Attachments) > 0 {
				existing.Attachments = cloneAgentStrings(ti.Attachments)
			}
			if len(existing.Media) == 0 && len(ti.Media) > 0 {
				existing.Media = cloneAgentMedia(ti.Media)
			}
			if len(existing.Skills) == 0 && len(ti.Skills) > 0 {
				existing.Skills = cloneAgentSkills(ti.Skills)
			}
			if len(existing.Mentions) == 0 && len(ti.Mentions) > 0 {
				existing.Mentions = cloneAgentMentions(ti.Mentions)
			}
			if existing.Citations == nil && ti.Citations != nil {
				existing.Citations = cloneAgentCitations(ti.Citations)
			}
			if len(ti.Subagents) > 0 {
				existing.Subagents = cloneAgentSubagents(ti.Subagents)
			}
			applyPendingItemApproval(sv, existing)
			if idx+1 > minInsertIdx {
				minInsertIdx = idx + 1
			}
			continue
		}

		insIdx := -1
		for j := i + 1; j < len(items); j++ {
			if laterIdx, later := findExisting(items[j]); later != nil && laterIdx >= minInsertIdx {
				insIdx = laterIdx
				break
			}
		}
		if insIdx < 0 {
			afterTurnIdx := -1
			for idx, it := range sv.items {
				if it != nil && it.TurnID == ev.TurnID {
					afterTurnIdx = idx + 1
				}
			}
			if afterTurnIdx >= 0 {
				insIdx = max(minInsertIdx, afterTurnIdx)
			} else {
				insIdx = max(minInsertIdx, len(sv.items))
			}
		}
		if insIdx > len(sv.items) {
			insIdx = len(sv.items)
		}

		var exitCode *int32
		if ti.ExitCode != nil {
			v := *ti.ExitCode
			exitCode = &v
		}
		status := ti.Status
		isBackgroundCmd := false
		if ev.Status == "completed" && ti.Kind == "command" && status == "running" {
			for j := i + 1; j < len(items); j++ {
				if agentModelStepKind(items[j].Kind) {
					isBackgroundCmd = true
					break
				}
			}
		}
		if ti.Kind != "subagent" && !isBackgroundCmd && (status == "" || status == "running") {
			if ev.Status == "interrupted" {
				status = "interrupted"
			} else if ev.Status == "failed" && ti.Kind == "compaction" {
				status = "failed"
			} else {
				status = "completed"
			}
		} else if ti.Kind == "subagent" && status == "" {
			status = "completed"
		}
		acts := append([]agentsvc.CommandActionMeta(nil), ti.Actions...)
		for k := range acts {
			if acts[k].Command != "" {
				acts[k].Command = agentsvc.UnwrapShellCommand(acts[k].Command)
			}
		}
		id := ti.ID
		if id == "" {
			a.agent.localOptimistic++
			id = fmt.Sprintf("evt-item-%d", a.agent.localOptimistic)
		}
		ri := &agentRenderItem{
			ID:                  id,
			TurnID:              ev.TurnID,
			Kind:                ti.Kind,
			Phase:               ti.Phase,
			Source:              ti.Source,
			ProcessID:           ti.ProcessID,
			Text:                ti.Text,
			ThoughtSummary:      ti.ThoughtSummary,
			ThoughtText:         ti.ThoughtText,
			Command:             agentsvc.UnwrapShellCommand(ti.Command),
			Cwd:                 ti.Cwd,
			Output:              ti.Output,
			ExitCode:            exitCode,
			Actions:             acts,
			Changes:             append([]agentsvc.FileChangeMeta(nil), ti.Changes...),
			ToolServer:          ti.ToolServer,
			ToolName:            ti.ToolName,
			Query:               ti.Query,
			Status:              status,
			Background:          isBackgroundCmd,
			StartedAtMs:         ti.StartedAtMs,
			CompletedAtMs:       ti.CompletedAtMs,
			DurationMs:          ti.DurationMs,
			SentAtMs:            turnStartMs,
			Completed:           status != "running" && !(ti.Kind == "subagent" && agentsvc.IsSubagentActiveStatus(status)),
			Attachments:         cloneAgentStrings(ti.Attachments),
			Media:               cloneAgentMedia(ti.Media),
			Skills:              cloneAgentSkills(ti.Skills),
			Mentions:            cloneAgentMentions(ti.Mentions),
			Citations:           cloneAgentCitations(ti.Citations),
			Subagents:           cloneAgentSubagents(ti.Subagents),
			ApprovalOutcome:     ti.ApprovalOutcome,
			HandlerAttribution:  ti.HandlerAttribution,
			CompactedFromTokens: ti.CompactedFromTokens,
			CompactedToTokens:   ti.CompactedToTokens,
		}
		if ri.Kind == "compaction" && ri.Completed {
			noteAgentClientCompactionCompleted(sv, ri)
		}
		applyPendingItemApproval(sv, ri)
		sv.items = slices.Insert(sv.items, insIdx, ri)
		sv.indexRenderItem(ri)
		minInsertIdx = insIdx + 1
	}
}

// codexModelStepKind reports item kinds that begin a new model step. At that
// point every tool call of the previous step has returned, so a command from
// that step that is still running must be a background PTY session the engine
// yielded to the model.
func agentModelStepKind(kind string) bool {
	switch kind {
	case "thought", "assistant", "commentary", "plan":
		return true
	}
	return false
}

// codexItemBackgroundRunning reports a command that outlived its tool step and
// is still running in a background PTY session.
func agentItemBackgroundRunning(it *agentRenderItem) bool {
	if it == nil {
		return false
	}
	if it.Kind == "subagent" {
		return agentsvc.IsSubagentActiveStatus(it.Status)
	}
	if it.Kind != "command" || !it.Background {
		return false
	}
	return !it.Completed || it.Status == "running"
}

// markCodexBackgroundRunningTools flags running commands of a turn as running
// in the background. The model has already moved past their tool step.
func markAgentBackgroundRunningTools(sv *agentSessionView, turnID string) bool {
	if sv == nil {
		return false
	}
	changed := false
	for _, it := range sv.items {
		if it == nil || it.Background || it.Kind != "command" || it.Completed {
			continue
		}
		if it.Status != "" && it.Status != "running" {
			continue
		}
		if turnID != "" && it.TurnID != "" && it.TurnID != turnID {
			continue
		}
		it.Background = true
		changed = true
	}
	return changed
}

// recomputeCodexBackgroundRunningTools rebuilds the background flag from item
// order after a hydrate: a still-running command is background when a later
// reasoning or answer item of the same turn exists.
func recomputeAgentBackgroundRunningTools(sv *agentSessionView) {
	if sv == nil {
		return
	}
	seenModel := make(map[string]bool)
	for i := len(sv.items) - 1; i >= 0; i-- {
		it := sv.items[i]
		if it == nil {
			continue
		}
		if agentModelStepKind(it.Kind) {
			seenModel[it.TurnID] = true
			continue
		}
		if it.Kind == "command" && !it.Completed && (it.Status == "" || it.Status == "running") && seenModel[it.TurnID] {
			it.Background = true
		}
	}
}

// codexStaleThought describes a thought item that a later item overtook while
// the view still reported it as running.
type agentStaleThought struct {
	ItemID     string
	TurnID     string
	NextKind   string
	DurationMs int64
}

// settleCodexOvertakenThoughts completes thought items that a later item has
// already overtaken. A thought is settled only when a newer step of the same
// turn has itself completed: at that point the model had provably moved past
// the thought, so a still-running flag means its item_completed notification
// was lost rather than a reasoning block still streaming. A newer step that
// merely started is not enough, which keeps a genuinely live thought intact.
func settleAgentOvertakenThoughts(sv *agentSessionView, now time.Time) []agentStaleThought {
	if sv == nil || len(sv.items) < 2 {
		return nil
	}
	var settled []agentStaleThought
	completedLater := false
	nextKind := ""
	var nextAt int64
	for i := len(sv.items) - 1; i >= 0; i-- {
		it := sv.items[i]
		if it == nil || it.Kind == "user" {
			// A mid-turn steer may land while the model is still thinking, so a
			// user item never proves the current thought is over.
			continue
		}
		if it.Kind == "thought" && !it.Completed && completedLater {
			it.Completed = true
			if it.Status == "" || it.Status == "running" {
				it.Status = "completed"
			}
			// The next item starting is the closest evidence of when this thought
			// ended. Without that timestamp keep the duration unknown rather than
			// reporting the whole gap as thinking time.
			if it.DurationMs <= 0 && it.SentAtMs > 0 && nextAt > it.SentAtMs && nextAt <= now.UnixMilli() {
				it.DurationMs = nextAt - it.SentAtMs
			}
			settled = append(settled, agentStaleThought{
				ItemID:     it.ID,
				TurnID:     it.TurnID,
				NextKind:   nextKind,
				DurationMs: it.DurationMs,
			})
		} else if it.Completed && it.Status != "running" {
			completedLater = true
		}
		nextKind = it.Kind
		nextAt = it.SentAtMs
	}
	return settled
}

// settleOvertakenCodexThoughts reconciles the view after an item update and
// records how often a missing thought completion had to be repaired.
func (a *app) settleOvertakenAgentThoughts(sv *agentSessionView, ev agentsvc.SessionEvent) {
	settled := settleAgentOvertakenThoughts(sv, time.Now())
	if len(settled) == 0 {
		return
	}
	a.recordAgentOvertakenThoughtsDiag(ev.SessionID, ev.ThreadID, settled, len(sv.items))
}

// finalizeCodexStaleTurnItems settles in-flight turn items once the backend
// reports that the session is no longer running. A turn can end without a
// turn_completed event when the server restarts or the connection drops
// mid-turn; without this reconciliation its tool cards and live trace header
// would keep showing "running" forever.
func finalizeAgentStaleTurnItems(sv *agentSessionView, sessionStatus string) bool {
	if sv == nil || sessionStatus == "" || sessionStatus == "running" {
		return false
	}
	changed := false
	if sv.activeTurnID != "" {
		sv.activeTurnID = ""
		changed = true
	}
	itemStatus := "completed"
	if sessionStatus == "interrupted" {
		if !sv.interrupted {
			sv.interrupted = true
			changed = true
		}
		itemStatus = "interrupted"
	}
	for _, it := range sv.items {
		if it == nil || it.Completed {
			continue
		}
		// Background commands survive a normally completed turn; keep them
		// running until the engine reports the process exit. Interrupted or
		// errored sessions settle their leftovers instead.
		if sessionStatus == "idle" && agentItemBackgroundRunning(it) {
			continue
		}
		it.Completed = true
		if it.Status == "" || it.Status == "running" {
			it.Status = itemStatus
		}
		changed = true
	}
	return changed
}

func clearAgentSessionRetry(sv *agentSessionView) {
	if sv == nil {
		return
	}
	sv.retryNotice = ""
	sv.retryAttempt = 0
	sv.retryMax = 0
}

func parseAgentReconnectProgress(msg string) (attempt, max int, detail string, isReconnect bool) {
	trimmed := strings.TrimSpace(msg)
	if len(trimmed) < len("reconnecting") || !strings.EqualFold(trimmed[:len("reconnecting")], "reconnecting") {
		return 0, 0, "", false
	}
	rest := strings.TrimSpace(trimmed[len("reconnecting"):])
	rest = strings.TrimLeft(rest, ".…:- \t")
	cand := rest
	if strings.HasPrefix(cand, "(") {
		cand = strings.TrimSpace(cand[1:])
	}
	if slash := strings.IndexByte(cand, '/'); slash > 0 {
		aStr := cand[:slash]
		after := cand[slash+1:]
		end := 0
		for end < len(after) && after[end] >= '0' && after[end] <= '9' {
			end++
		}
		if end > 0 {
			aVal, errA := strconv.Atoi(aStr)
			mVal, errM := strconv.Atoi(after[:end])
			if errA == nil && errM == nil && aVal > 0 && mVal > 0 {
				tail := strings.TrimSpace(after[end:])
				tail = strings.TrimLeft(tail, ").…:- \t")
				return aVal, mVal, tail, true
			}
		}
	}
	return 0, 0, rest, true
}

func (a *app) agentPaneFastMode(pv *agentPaneView) bool {
	if pv == nil {
		return a.prefs.Interface.FastMode
	}
	if !pv.fastModeInited {
		pv.fastMode = a.prefs.Interface.FastMode
		pv.fastModeInited = true
	}
	return pv.fastMode
}

func (a *app) agentSetPaneFastMode(pv *agentPaneView, fast bool) {
	if pv != nil {
		pv.fastMode = fast
		pv.fastModeInited = true
	}
	if a.prefs.Interface.FastMode != fast {
		a.prefs.Interface.FastMode = fast
		a.preferencesChanged()
		return
	}
	a.invalidateAllWindows()
}

func agentAttachmentFileFilters(tx locales.Messages) []mygo.FileFilter {
	imageExts := []string{"png", "jpg", "jpeg", "webp", "gif", "bmp", "tif", "tiff", "svg"}
	audioExts := []string{"wav", "mp3", "m4a", "aac", "ogg", "oga", "flac", "webm", "opus", "mpga", "mpeg"}
	docCodeExts := []string{
		"pdf", "txt", "md", "markdown", "json", "jsonl", "yaml", "yml", "toml", "xml", "csv", "tsv", "log",
		"go", "py", "js", "jsx", "ts", "tsx", "rs", "java", "kt", "swift", "c", "h", "cpp", "hpp", "cc",
		"cs", "rb", "php", "sh", "zsh", "bash", "sql", "html", "css", "scss", "proto", "diff", "patch", "env", "ini", "conf",
	}
	allExts := make([]string, 0, len(imageExts)+len(audioExts)+len(docCodeExts))
	allExts = append(allExts, imageExts...)
	allExts = append(allExts, audioExts...)
	allExts = append(allExts, docCodeExts...)
	return []mygo.FileFilter{
		{
			Name:       tx.AgentFilterAllSupported(),
			Extensions: allExts,
			MIMETypes:  []string{"image/*", "audio/*", "text/*"},
		},
		{
			Name:       tx.AgentFilterImages(),
			Extensions: imageExts,
			MIMETypes:  []string{"image/*"},
		},
		{
			Name:       tx.AgentFilterAudio(),
			Extensions: audioExts,
			MIMETypes:  []string{"audio/*"},
		},
		{
			Name:       tx.AgentFilterDocsCode(),
			Extensions: docCodeExts,
			MIMETypes:  []string{"text/*"},
		},
	}
}

func (a *app) agentAttachFiles(blockID string, paths ...string) {
	if blockID == "" || len(paths) == 0 {
		return
	}
	items := make([]agentsvc.MediaInput, 0, len(paths))
	for _, raw := range paths {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		items = append(items, agentClassifyLocalMedia(clean))
	}
	a.agentAttachMedia(blockID, items...)
}

func (a *app) agentRemoveAttachment(blockID string, idx int) {
	pv := a.agent.panes[blockID]
	if pv == nil || idx < 0 || idx >= len(pv.attachments) {
		return
	}
	removed := pv.attachments[idx]
	pv.attachments = append(pv.attachments[:idx], pv.attachments[idx+1:]...)
	if len(pv.attachments) == 0 {
		pv.attachments = nil
	}
	if len(pv.media) > 0 && removed != "" {
		filtered := make([]agentsvc.MediaInput, 0, len(pv.media))
		for _, m := range pv.media {
			if m.Path != removed {
				filtered = append(filtered, m)
			}
		}
		if len(filtered) == 0 {
			pv.media = nil
		} else {
			pv.media = filtered
		}
	}
	a.invalidateAllWindows()
}

func (a *app) agentOpenAttachmentPicker(blockID string) {
	tx := a.msg()
	defaultPath := ""
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
		if p, ok := a.agentPaneProject(blk); ok {
			defaultPath = p.RootPath
		}
	}
	if defaultPath == "" {
		if p, ok := a.agentFindProject(a.agent.selectedProjectID); ok {
			defaultPath = p.RootPath
		}
	}
	filters := agentAttachmentFileFilters(tx)
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      a.win,
			Title:       tx.AgentAttachFiles(),
			DefaultPath: defaultPath,
			Filters:     filters,
			Multiple:    true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		a.agentRunOnMain(func() {
			a.agentAttachFiles(blockID, paths...)
		})
	}()
}

func (a *app) agentOpenProjectPicker(targetBlockID string) {
	a.agentOpenProjectPickerWithDone(targetBlockID, nil)
}

func (a *app) agentOpenProjectPickerWithDone(targetBlockID string, onPicked func()) {
	if !platformDesktop {
		sid := a.connectedProjectPickerServer(targetBlockID)
		if sid == "" {
			a.compactSidebarOpen = false
			a.showDevicesSettings()
			return
		}
		a.compactSidebarOpen = false
		a.openRemoteFolderPicker(sid, func(chosenSID, chosenPath string) {
			a.addRemoteProjectForBlock(chosenSID, chosenPath, targetBlockID)
			if onPicked != nil {
				onPicked()
			}
		})
		return
	}
	tx := a.msg()
	defaultPath := ""
	if p, ok := a.agentFindProject(a.agent.selectedProjectID); ok {
		defaultPath = p.RootPath
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            a.win,
			Title:             tx.AgentAddProjectDialogTitle(),
			DefaultPath:       defaultPath,
			ButtonLabel:       tx.AgentAddProjectDialogConfirm(),
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		chosen := paths[0]
		mygo.RunOnMain(func() {
			a.agentAddProject(filepath.Base(chosen), chosen, targetBlockID)
			if onPicked != nil {
				onPicked()
			}
		})
	}()
}

func (a *app) connectedProjectPickerServer(targetBlockID string) string {
	sid := a.blockWorkspaceServerIDByID(targetBlockID)
	if sid == localServerID {
		sid, _ = splitServerEntityID(a.agent.selectedProjectID)
	}
	if sid != localServerID && a.serverClientFor(sid) != nil {
		return sid
	}
	for _, host := range a.remoteHostsSnapshot() {
		if !host.Disabled && a.serverClientFor(host.ID) != nil {
			return host.ID
		}
	}
	return ""
}

// codexAddDroppedProjectPaths normalizes dropped Finder folders (or parent
// folders of dropped files) and adds each unique directory, binding the first
// valid workspace into targetBlockID.
func (a *app) agentAddDroppedProjectPaths(targetBlockID string, paths []string) bool {
	if !platformDesktop {
		return false
	}
	seen := make(map[string]struct{}, len(paths))
	added := false
	for _, raw := range paths {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		clean := filepath.Clean(trimmed)
		if clean == "" || clean == "." {
			continue
		}
		info, err := os.Stat(clean)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			clean = filepath.Dir(clean)
			dInfo, err := os.Stat(clean)
			if err != nil || !dInfo.IsDir() {
				continue
			}
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		bindID := targetBlockID
		targetBlockID = ""
		a.agentAddProject(filepath.Base(clean), clean, bindID)
		added = true
	}
	return added
}

func (a *app) agentAddProject(name, rootPath, bindSessionIntoBlockID string) {
	if a.agentUseLocalFallback(localServerID) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			proj, snap, err := svc.AddProject(name, rootPath)
			if err != nil {
				a.agent.daemonErr = err.Error()
				// During onboarding the workspace behind the overlay is hidden, so
				// the same failure also surfaces as a toast over the step.
				a.queueErrorToast(err)
				a.invalidateAllWindows()
				return
			}
			a.agent.daemonErr = ""
			a.recordLocalAgentIndex(snap)
			a.agent.selectedProjectID = proj.ID
			if bindSessionIntoBlockID != "" {
				a.agentSelectProjectForPane(bindSessionIntoBlockID, proj.ID)
			}
			a.invalidateAllWindows()
		}
		return
	}

	gen := a.serverGenFor(localServerID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Project agentsvc.Project       `json:"project"`
			Index   agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, localServerID, "agent.project.add", map[string]any{
			"name":      name,
			"root_path": rootPath,
		}, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(localServerID) != gen {
				return
			}
			if err != nil {
				a.agent.daemonErr = err.Error()
				a.queueErrorToast(err)
				a.invalidateAllWindows()
				return
			}
			a.agent.daemonErr = ""
			a.recordLocalAgentIndex(out.Index)
			a.agent.selectedProjectID = out.Project.ID
			if bindSessionIntoBlockID != "" {
				a.agentSelectProjectForPane(bindSessionIntoBlockID, out.Project.ID)
			} else {
				a.invalidateAllWindows()
			}
		})
	}()
}

func (a *app) agentRemoveProject(projectID string) {
	sid, _ := splitServerEntityID(projectID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			if snap, err := svc.RemoveProject(projectID); err == nil {
				a.recordLocalAgentIndex(snap)
				a.pruneStaleBlockSessions()
				a.invalidateAllWindows()
			} else {
				a.queueErrorToast(err)
			}
		}
		return
	}
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.project.remove", map[string]any{"project_id": projectID}, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.queueErrorToast(err)
				return
			}
			a.recordServerAgentIndex(sid, out.Index)
			a.pruneStaleBlockSessions()
			a.syncAgentAttachments()
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentSetProjectPinned(projectID string, pinned bool) {
	if projectID == "" {
		return
	}
	sid, _ := splitServerEntityID(projectID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			if _, snap, err := svc.SetProjectPinned(projectID, pinned); err == nil {
				a.recordLocalAgentIndex(snap)
				a.invalidateAllWindows()
			}
		}
		return
	}
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.project.pin", map[string]any{
			"project_id": projectID,
			"pinned":     pinned,
		}, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen || err != nil {
				return
			}
			a.recordServerAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentToggleProjectPin(projectID string) {
	if proj, ok := a.agentFindProject(projectID); ok {
		a.agentSetProjectPinned(projectID, proj.PinnedAt == nil)
	}
}

func (a *app) agentSetProjectScripts(projectID string, scripts []agentsvc.ProjectScript, done func(error)) {
	if projectID == "" {
		if done != nil {
			done(errors.New("project_id is required"))
		}
		return
	}
	sid, _ := splitServerEntityID(projectID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			_, snap, err := svc.SetProjectScripts(projectID, scripts)
			if err == nil {
				a.recordLocalAgentIndex(snap)
				a.invalidateAllWindows()
			}
			if done != nil {
				done(err)
			}
		} else if done != nil {
			done(errors.New("agent service unavailable"))
		}
		return
	}
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.project.scripts.set", map[string]any{
			"project_id": projectID,
			"scripts":    scripts,
		}, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.recordServerAgentIndex(sid, out.Index)
				a.invalidateAllWindows()
			}
			if done != nil {
				done(err)
			}
		})
	}()
}

func (a *app) agentSetSessionPinned(sessionID string, pinned bool) {
	if sessionID == "" {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			if _, snap, err := svc.SetSessionPinned(sessionID, pinned); err == nil {
				a.recordLocalAgentIndex(snap)
				a.invalidateAllWindows()
			}
		}
		return
	}
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.pin", map[string]any{
			"session_id": sessionID,
			"pinned":     pinned,
		}, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen || err != nil {
				return
			}
			a.recordServerAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentToggleSessionPin(sessionID string) {
	if sess, ok := a.agentFindSession(sessionID); ok {
		a.agentSetSessionPinned(sessionID, sess.PinnedAt == nil)
	}
}

func (a *app) agentSetSessionSettled(sessionID string, settled bool) {
	if sessionID == "" {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	applyLocal := func() (found bool, prevSettled, prevPinned *int64, prevPinOrder string) {
		nowMs := time.Now().UnixMilli()
		for i := range a.agent.index.Sessions {
			if a.agent.index.Sessions[i].ID == sessionID {
				s := &a.agent.index.Sessions[i]
				found = true
				prevSettled = s.SettledAt
				prevPinned = s.PinnedAt
				prevPinOrder = s.PinOrderKey
				if settled {
					t := nowMs
					s.SettledAt = &t
					s.PinnedAt = nil
					s.PinOrderKey = ""
				} else {
					s.SettledAt = nil
				}
				break
			}
		}
		return found, prevSettled, prevPinned, prevPinOrder
	}
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			if _, snap, err := svc.SetSessionSettled(sessionID, settled); err == nil {
				a.recordLocalAgentIndex(snap)
				if settled {
					a.agentUnbindSessionPanes(sessionID)
				}
				a.invalidateAllWindows()
				return
			}
		}
		if found, _, _, _ := applyLocal(); found {
			if settled {
				a.agentUnbindSessionPanes(sessionID)
			}
			a.invalidateAllWindows()
		}
		return
	}
	found, prevSettled, prevPinned, prevPinOrder := applyLocal()
	if found {
		a.invalidateAllWindows()
	}
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.settle", map[string]any{
			"session_id": sessionID,
			"settled":    settled,
		}, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				if found {
					for i := range a.agent.index.Sessions {
						if a.agent.index.Sessions[i].ID == sessionID {
							a.agent.index.Sessions[i].SettledAt = prevSettled
							a.agent.index.Sessions[i].PinnedAt = prevPinned
							a.agent.index.Sessions[i].PinOrderKey = prevPinOrder
							break
						}
					}
					a.invalidateAllWindows()
				}
				return
			}
			a.recordServerAgentIndex(sid, out.Index)
			if settled {
				a.agentUnbindSessionPanes(sessionID)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentToggleSessionSettled(sessionID string) {
	if sess, ok := a.agentFindSession(sessionID); ok {
		a.agentSetSessionSettled(sessionID, sess.SettledAt == nil)
	}
}

func (a *app) agentMovePinnedSession(sessionID string, delta int) {
	if sessionID == "" || delta == 0 {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			if _, snap, err := svc.MovePinnedSession(sessionID, delta); err == nil {
				a.recordLocalAgentIndex(snap)
				a.invalidateAllWindows()
			}
		}
		return
	}
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.pin_move", map[string]any{
			"session_id": sessionID,
			"delta":      delta,
		}, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen || err != nil {
				return
			}
			a.recordServerAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) toggleActiveOrSelectedPin() bool {
	if a.agent.hoveredSessionID != "" {
		if _, ok := a.agentFindSession(a.agent.hoveredSessionID); ok {
			a.agentToggleSessionPin(a.agent.hoveredSessionID)
			return true
		}
	}
	if a.agent.hoveredProjectID != "" {
		if _, ok := a.agentFindProject(a.agent.hoveredProjectID); ok {
			a.agentToggleProjectPin(a.agent.hoveredProjectID)
			return true
		}
	}
	win := a.ensureLayout().activeWindow()
	if win == nil {
		return false
	}
	blk := a.ensureLayout().Blocks[win.FocusedBlockID]
	if blk == nil || blk.Kind != blockKindAgentChat {
		if blk != nil && blk.AgentSessionID != "" {
			a.agentToggleSessionPin(blk.AgentSessionID)
			return true
		}
		blk = a.primaryChatBlockInWindow(win)
	}
	if blk != nil && blk.SessionID != "" {
		a.agentToggleSessionPin(blk.SessionID)
		return true
	}
	if proj, ok := a.agentPaneProject(blk); ok {
		a.agentToggleProjectPin(proj.ID)
		return true
	}
	return false
}

func (a *app) primaryChatBlockInWindow(win *WorkspaceWindow) *UIBlock {
	if win == nil {
		return nil
	}
	wl := a.ensureLayout()
	var fallback *UIBlock
	for _, layer := range win.Layers {
		if layer.Minimized {
			continue
		}
		var ids []string
		collectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			if b := wl.Blocks[id]; b != nil && b.Kind == blockKindAgentChat {
				if !a.isCompanionBlock(b) {
					return b
				}
				if fallback == nil {
					fallback = b
				}
			}
		}
	}
	return fallback
}

func (a *app) agentIsProjectInScope(projectID string) bool {
	if len(a.agent.projectFilterIDs) == 0 {
		return true
	}
	return a.agent.projectFilterIDs[projectID]
}

func (a *app) agentIsMachineInScope(serverID string) bool {
	return a.agent.machineFilterID == "" || a.agent.machineFilterID == serverID
}

func agentSessionServerID(sess agentsvc.Session) string {
	sid, _ := splitServerEntityID(sess.ID)
	if sid == localServerID {
		sid, _ = splitServerEntityID(sess.ProjectID)
	}
	return sid
}

func (a *app) agentIsSessionInScope(sess agentsvc.Session) bool {
	return a.agentIsProjectInScope(sess.ProjectID) && a.agentIsMachineInScope(agentSessionServerID(sess))
}

func (a *app) agentSelectMachineFilter(serverID string) {
	if a.agent.machineFilterID == serverID {
		return
	}
	a.agent.machineFilterID = serverID
	a.agent.sidebarRecentSessionID = ""
	for projectID := range a.agent.projectFilterIDs {
		sid, _ := splitServerEntityID(projectID)
		if !a.agentIsMachineInScope(sid) {
			delete(a.agent.projectFilterIDs, projectID)
		}
	}
	a.agent.searchHighlightIdx = 0
	a.agent.searchShown = ""
}

func (s *agentFrontendState) resetProjectFilterSearch() {
	s.projectFilterQuery = ""
	s.projectFilterHighlight = -1
	s.projectFilterShown = ""
}

func (a *app) agentClearProjectFilter() {
	if len(a.agent.projectFilterIDs) == 0 {
		return
	}
	clear(a.agent.projectFilterIDs)
	a.agent.sidebarRecentSessionID = ""
}

func (a *app) agentClearSidebarFilters() {
	a.agentClearProjectFilter()
	a.agentSelectMachineFilter("")
	a.agent.searchHighlightIdx = 0
	a.agent.searchShown = ""
}

func (a *app) agentSelectProjectFilter(projectID string, multi bool) {
	if projectID == virtualCreationProjectID {
		a.agent.projectFilterOpen = false
		a.openCreationSession(false)
		return
	}
	a.agent.sidebarRecentSessionID = ""
	if a.agent.projectFilterIDs == nil {
		a.agent.projectFilterIDs = make(map[string]bool)
	}
	if projectID == "" {
		clear(a.agent.projectFilterIDs)
		a.agent.projectFilterOpen = false
		return
	}
	if multi {
		if a.agent.projectFilterIDs[projectID] {
			delete(a.agent.projectFilterIDs, projectID)
		} else {
			a.agent.projectFilterIDs[projectID] = true
		}
		return
	}
	if len(a.agent.projectFilterIDs) == 1 && a.agent.projectFilterIDs[projectID] {
		clear(a.agent.projectFilterIDs)
	} else {
		clear(a.agent.projectFilterIDs)
		a.agent.projectFilterIDs[projectID] = true
		delete(a.agent.collapsedProjects, projectID)
	}
	a.agent.projectFilterOpen = false
}

func (a *app) agentEnsureProjectRevealed(projectID string) {
	if projectID == "" {
		return
	}
	if !a.agentIsProjectInScope(projectID) {
		a.agentClearProjectFilter()
	}
	if sid, _ := splitServerEntityID(projectID); !a.agentIsMachineInScope(sid) {
		a.agentSelectMachineFilter("")
	}
	delete(a.agent.collapsedProjects, projectID)
}

func (a *app) agentPinnedSessions(serverID string) []agentsvc.Session {
	var list []agentsvc.Session
	for _, s := range a.agent.index.Sessions {
		if s.PinnedAt == nil {
			continue
		}
		if sid, _ := splitServerEntityID(s.ID); sid == serverID {
			list = append(list, s)
		}
	}
	slices.SortStableFunc(list, agentsvc.ComparePinnedSessions)
	return list
}

func (a *app) agentPinnedSessionMoveBounds(sessionID string) (canUp, canDown bool) {
	sid, _ := splitServerEntityID(sessionID)
	pinned := a.agentPinnedSessions(sid)
	for i, s := range pinned {
		if s.ID == sessionID {
			return i > 0, i < len(pinned)-1
		}
	}
	return false, false
}

func (a *app) agentFilteredProjects(query string) []agentsvc.Project {
	q := strings.ToLower(strings.TrimSpace(query))
	matches := func(proj agentsvc.Project) bool {
		if q == "" {
			return true
		}
		if strings.Contains(strings.ToLower(proj.Name), q) ||
			strings.Contains(strings.ToLower(proj.RootPath), q) {
			return true
		}
		return strings.Contains(strings.ToLower(a.projectDisplayName(a.msg(), proj)), q)
	}
	var out []agentsvc.Project
	for _, proj := range a.agentUserProjects() {
		if matches(proj) {
			out = append(out, proj)
		}
	}
	virtualCreation := agentsvc.Project{
		ID:   virtualCreationProjectID,
		Name: agentsvc.CreationProjectName,
		Meta: map[string]string{agentsvc.ProjectMetaSystemKey: agentsvc.SessionRoleCreation},
	}
	if !a.hasCreationProject() && matches(virtualCreation) {
		out = append(out, virtualCreation)
	}
	return out
}

func (a *app) agentSessionMatchesQuery(sess agentsvc.Session, proj agentsvc.Project, q string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	title := strings.ToLower(strings.TrimSpace(sess.Title))
	if strings.Contains(title, q) ||
		strings.Contains(strings.ToLower(sess.ID), q) ||
		strings.Contains(strings.ToLower(sess.ActiveNativeThreadID()), q) ||
		strings.Contains(strings.ToLower(proj.Name), q) ||
		strings.Contains(strings.ToLower(filepath.Base(proj.RootPath)), q) ||
		strings.Contains(strings.ToLower(a.projectDisplayName(a.msg(), proj)), q) {
		return true
	}
	if sv := a.agent.sessions[sess.ID]; sv != nil {
		for _, item := range sv.items {
			if strings.Contains(strings.ToLower(item.Text), q) ||
				strings.Contains(strings.ToLower(item.Command), q) ||
				strings.Contains(strings.ToLower(item.Query), q) ||
				strings.Contains(strings.ToLower(item.ThoughtSummary), q) {
				return true
			}
		}
	}
	return false
}

func (a *app) agentMatchingSessions(query string) []agentsvc.Session {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	var pinnedMatches, restMatches []agentsvc.Session
	for _, sess := range a.agent.index.Sessions {
		if sess.IsHiddenChild() {
			continue
		}
		idMatch := strings.Contains(strings.ToLower(sess.ID), q) || strings.Contains(strings.ToLower(sess.ActiveNativeThreadID()), q)
		if isUntouchedEmptySession(sess) && !idMatch {
			continue
		}
		if !a.agentIsSessionInScope(sess) {
			continue
		}
		proj, ok := a.agentFindProject(sess.ProjectID)
		if !ok {
			continue
		}
		if a.agentSessionMatchesQuery(sess, proj, q) {
			if sess.PinnedAt != nil {
				pinnedMatches = append(pinnedMatches, sess)
			} else {
				restMatches = append(restMatches, sess)
			}
		}
	}
	pinnedMatches = agentsvc.SortPinnedSessions(pinnedMatches)
	return append(pinnedMatches, restMatches...)
}

func (a *app) focusSidebarSearch() bool {
	if a.compactWorkspace {
		a.compactSidebarOpen = true
	} else if a.collapsed {
		a.toggleSidebar()
	}
	a.agent.searchPendingFocus = true
	a.agent.searchHandle.Focus()
	a.invalidateAllWindows()
	return true
}

func (a *app) triggerShortcutNewSession() {
	proj, ok := a.agentPreferredNewSessionProject()
	if ok {
		a.agentCreateSession(proj.ID, "")
		return
	}
	if sid := a.agent.machineFilterID; sid != "" {
		a.openRemoteProjectPicker(sid, "")
		return
	}
	userProjs := a.agentUserProjects()
	if len(userProjs) == 0 {
		a.agentOpenProjectPicker("")
		return
	}
	a.agentCreateSession(userProjs[0].ID, "")
}

func (a *app) agentPreferredNewSessionProject() (agentsvc.Project, bool) {
	inScope := func(projectID string) bool {
		sid, _ := splitServerEntityID(projectID)
		return a.agentIsMachineInScope(sid) && a.agentIsProjectInScope(projectID)
	}
	if wl := a.ensureLayout(); wl != nil {
		if win := wl.activeWindow(); win != nil {
			blk := wl.Blocks[win.FocusedBlockID]
			if blk != nil && blk.Kind == blockKindTerminal && blk.ProjectID != "" {
				if proj, ok := a.agentFindProject(blk.ProjectID); ok && inScope(proj.ID) {
					return proj, true
				}
			}
			if blk == nil || blk.Kind != blockKindAgentChat {
				blk = a.primaryChatBlockInWindow(win)
			}
			if proj, ok := a.agentPaneProject(blk); ok && inScope(proj.ID) {
				return proj, true
			}
		}
	}
	if len(a.agent.projectFilterIDs) == 1 {
		for pid := range a.agent.projectFilterIDs {
			if proj, ok := a.agentFindProject(pid); ok && inScope(proj.ID) {
				return proj, true
			}
		}
	}
	if a.agent.selectedProjectID != "" && inScope(a.agent.selectedProjectID) {
		if proj, ok := a.agentFindProject(a.agent.selectedProjectID); ok {
			return proj, true
		}
	}
	for _, proj := range a.agentUserProjects() {
		if inScope(proj.ID) {
			return proj, true
		}
	}
	return agentsvc.Project{}, false
}

func (a *app) agentScopedFilterProjects() []agentsvc.Project {
	if len(a.agent.projectFilterIDs) == 0 {
		return nil
	}
	var out []agentsvc.Project
	for _, proj := range a.agentUserProjects() {
		if a.agent.projectFilterIDs[proj.ID] {
			out = append(out, proj)
		}
	}
	return out
}

func (a *app) currentWorkspaceNavEntry() (workspaceNavEntry, bool) {
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil {
		return workspaceNavEntry{}, false
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk != nil && blk.Kind == blockKindFilePreview && blk.FilePath != "" {
		entry := workspaceNavEntry{
			WindowID:          win.ID,
			Kind:              "file",
			FilePath:          blk.FilePath,
			FileServerID:      serverIDForBlock(blk),
			TurnDiffSessionID: blk.TurnDiffSessionID,
		}
		if fp := a.filePreviews[blk.ID]; fp != nil {
			entry.FileProjectRoot = fp.projectRoot
			entry.TargetLine = fp.targetLine
			entry.TargetEndLine = fp.targetEndLine
			entry.TargetCol = fp.targetCol
		}
		return entry, true
	}
	if blk == nil || blk.Kind != blockKindAgentChat || (a.isCompanionBlock(blk) && blk.SessionID == "") {
		blk = a.focusedWorkspaceChat(win)
	}
	if blk == nil {
		blk = a.primaryChatBlockInWindow(win)
	}
	blockID := ""
	if blk != nil {
		blockID = blk.ID
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			if sess.IsHiddenChild() {
				blockID = ""
				rootID := a.agentRootCompanionParentID(sess.ID)
				if parent := a.chatBlockForSessionInWindow(win, rootID); parent != nil {
					blockID = parent.ID
				}
			}
			return workspaceNavEntry{
				WindowID:  win.ID,
				BlockID:   blockID,
				Kind:      "session",
				SessionID: sess.ID,
				ProjectID: sess.ProjectID,
			}, true
		}
	}
	if proj, ok := a.agentPaneProject(blk); ok {
		return workspaceNavEntry{
			WindowID:  win.ID,
			BlockID:   blockID,
			Kind:      "draft",
			ProjectID: proj.ID,
		}, true
	}
	return workspaceNavEntry{}, false
}

func (a *app) navEntryValid(e workspaceNavEntry) bool {
	switch e.Kind {
	case "session":
		sess, ok := a.agentFindSession(e.SessionID)
		if !ok || !sess.IsHiddenChild() {
			return ok
		}
		parent, ok := a.agentFindSession(a.agentRootCompanionParentID(sess.ID))
		return ok && !parent.IsHiddenChild() && parent.ArchivedAt == nil
	case "draft":
		_, ok := a.agentFindProject(e.ProjectID)
		return ok
	case "file":
		if e.TurnDiffSessionID != "" {
			_, ok := a.agentFindSession(e.TurnDiffSessionID)
			return ok
		}
		return e.FilePath != ""
	default:
		return false
	}
}

func navEntriesEqual(a, b workspaceNavEntry) bool {
	return a == b
}

func (a *app) recordWorkspaceNav() {
	if a.agent.navApplying {
		return
	}
	entry, ok := a.currentWorkspaceNavEntry()
	if !ok {
		return
	}
	if a.agent.navIndex >= 0 && a.agent.navIndex < len(a.agent.navHistory) {
		if navEntriesEqual(a.agent.navHistory[a.agent.navIndex], entry) {
			return
		}
		a.agent.navHistory = a.agent.navHistory[:a.agent.navIndex+1]
	} else {
		a.agent.navHistory = nil
		a.agent.navIndex = -1
	}
	a.agent.navHistory = append(a.agent.navHistory, entry)
	const maxNavHistory = 64
	if len(a.agent.navHistory) > maxNavHistory {
		drop := len(a.agent.navHistory) - maxNavHistory
		a.agent.navHistory = append([]workspaceNavEntry(nil), a.agent.navHistory[drop:]...)
	}
	a.agent.navIndex = len(a.agent.navHistory) - 1
}

func (a *app) pruneWorkspaceNavHistory() {
	if len(a.agent.navHistory) == 0 {
		a.agent.navIndex = -1
		return
	}
	filtered := make([]workspaceNavEntry, 0, len(a.agent.navHistory))
	newIdx := -1
	for i, e := range a.agent.navHistory {
		if !a.navEntryValid(e) {
			continue
		}
		if len(filtered) > 0 && navEntriesEqual(filtered[len(filtered)-1], e) {
			if i == a.agent.navIndex {
				newIdx = len(filtered) - 1
			}
			continue
		}
		filtered = append(filtered, e)
		if i <= a.agent.navIndex {
			newIdx = len(filtered) - 1
		}
	}
	a.agent.navHistory = filtered
	if len(filtered) == 0 {
		a.agent.navIndex = -1
		return
	}
	if newIdx < 0 {
		newIdx = 0
	}
	a.agent.navIndex = newIdx
}

func (a *app) canNavigateHistory(dir int) bool {
	if dir < 0 {
		return a.agent.navIndex > 0
	}
	if dir > 0 {
		return a.agent.navIndex >= 0 && a.agent.navIndex+1 < len(a.agent.navHistory)
	}
	return false
}

func (a *app) navigateHistory(dir int) bool {
	if dir < 0 {
		return a.jumpToNavHistory(a.agent.navIndex - 1)
	}
	if dir > 0 {
		return a.jumpToNavHistory(a.agent.navIndex + 1)
	}
	return false
}

func (a *app) jumpToNavHistory(idx int) bool {
	if idx < 0 || idx >= len(a.agent.navHistory) || idx == a.agent.navIndex {
		return false
	}
	target := a.agent.navHistory[idx]
	if !a.navEntryValid(target) {
		a.pruneWorkspaceNavHistory()
		return false
	}
	a.agent.navIndex = idx
	a.applyNavEntry(target)
	return true
}

func (a *app) applyNavEntry(e workspaceNavEntry) {
	a.agent.navApplying = true
	defer func() { a.agent.navApplying = false }()

	wl := a.ensureLayout()
	if e.WindowID != "" {
		for _, w := range wl.Windows {
			if w.ID == e.WindowID {
				wl.ActiveWindowID = w.ID
				break
			}
		}
	}
	win := wl.activeWindow()
	if win == nil {
		return
	}

	switch e.Kind {
	case "session":
		a.agentEnsureProjectRevealed(e.ProjectID)
		a.bindWorkspaceSession(e.SessionID, e.BlockID)
	case "draft":
		a.agentEnsureProjectRevealed(e.ProjectID)
		_, blk := a.workspaceChatTarget(e.BlockID)
		if blk != nil {
			pv := a.agent.ensurePaneView(blk.ID)
			a.pinOtherUnboundPaneProjects(blk.ID)
			a.switchChatBlockToDraft(blk, e.ProjectID)
			pv.targetProjectID = e.ProjectID
			a.agent.selectedProjectID = e.ProjectID
			a.syncAgentAttachments()
			a.invalidateAllWindows()
		}
	case "file":
		if e.TurnDiffSessionID != "" {
			diff := ""
			if sv := a.agent.sessions[e.TurnDiffSessionID]; sv != nil {
				diff = sv.turnDiff
			}
			a.openFilePreviewFromBlock("", e.FileProjectRoot, filePreviewTarget{
				ServerID:          e.FileServerID,
				Path:              a.msg().AgentTurnDiffTitle(),
				Diff:              diff,
				DiffKind:          "update",
				PreferDiff:        true,
				TurnDiffSessionID: e.TurnDiffSessionID,
			})
			return
		}
		a.openFilePreviewFromBlock("", e.FileProjectRoot, filePreviewTarget{
			ServerID: e.FileServerID,
			Path:     e.FilePath,
			Line:     e.TargetLine,
			EndLine:  e.TargetEndLine,
			Col:      e.TargetCol,
		})
	}
}

func (a *app) navEntryLabel(tx locales.Messages, e workspaceNavEntry) string {
	switch e.Kind {
	case "session":
		if sess, ok := a.agentFindSession(e.SessionID); ok {
			title := strings.TrimSpace(sess.Title)
			if title == "" {
				title = tx.AgentUntitledSession()
			}
			if proj, ok := a.agentFindProject(sess.ProjectID); ok {
				return a.projectDisplayName(tx, proj) + " / " + title
			}
			return title
		}
	case "draft":
		if proj, ok := a.agentFindProject(e.ProjectID); ok {
			return a.projectDisplayName(tx, proj) + " / " + tx.AgentNewSession()
		}
	case "file":
		if e.TurnDiffSessionID != "" {
			return tx.AgentTurnDiffTitle()
		}
		base := filepath.Base(e.FilePath)
		if e.TargetLine > 0 {
			return fmt.Sprintf("%s:%d", base, e.TargetLine)
		}
		return base
	}
	return tx.AgentPaneTitle()
}

func isUntouchedEmptySession(s agentsvc.Session) bool {
	return strings.TrimSpace(s.ActiveNativeThreadID()) == "" &&
		strings.TrimSpace(s.Title) == "" &&
		(s.Status == "" || s.Status == "idle") &&
		s.PinnedAt == nil &&
		s.SettledAt == nil &&
		s.ArchivedAt == nil &&
		strings.TrimSpace(s.LastError) == ""
}

func derivePromptSessionTitle(prompt string) string {
	const maxRunes = 44
	firstLine := ""
	for _, line := range strings.Split(agentSessionTitleText(prompt), "\n") {
		if trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r")); trimmed != "" {
			firstLine = trimmed
			break
		}
	}
	if firstLine == "" {
		return ""
	}
	if utf8.RuneCountInString(firstLine) <= maxRunes {
		return firstLine
	}
	runes := []rune(firstLine)
	return strings.TrimSpace(string(runes[:maxRunes-1])) + "…"
}

func (a *app) agentCreateSession(projectID, bindBlockID string) {
	if projectID == "" {
		return
	}
	if projectID == virtualCreationProjectID {
		if bindBlockID != "" {
			if wl := a.ensureLayout(); wl != nil {
				if win := wl.activeWindow(); win != nil {
					win.FocusedBlockID = bindBlockID
				}
			}
		}
		a.openCreationSession(true)
		return
	}
	if _, ok := a.agentFindProject(projectID); !ok {
		return
	}
	a.agentEnsureProjectRevealed(projectID)

	wl := a.ensureLayout()
	var win *WorkspaceWindow
	var blk *UIBlock
	if bindBlockID != "" {
		blk = wl.Blocks[bindBlockID]
		if blk == nil {
			return
		}
		win = wl.windowContainingBlock(bindBlockID)
		if win != nil {
			wl.ActiveWindowID = win.ID
		} else {
			win = wl.activeWindow()
		}
		if blk.Kind == blockKindFilePreview {
			blk.Kind = blockKindAgentChat
			blk.FilePath = ""
			a.destroyFilePreviewPane(blk.ID)
		}
		if win != nil {
			win.FocusedBlockID = blk.ID
			if win.ZoomedBlockID != "" && win.ZoomedBlockID != blk.ID {
				win.ZoomedBlockID = ""
			}
		}
	} else {
		win, blk = a.ensureChatTargetInActiveWindow()
		if blk == nil {
			return
		}
	}

	// Preserve existing unbound panes' target projects before updating the global default.
	a.pinOtherUnboundPaneProjects(blk.ID)
	a.switchChatBlockToDraft(blk, projectID)
	pv := a.agent.ensurePaneView(blk.ID)
	pv.draft = ""
	pv.modelOverride = ""
	pv.effortOverride = ""
	pv.sandboxOverride = ""
	pv.pendingOrchestrationID = ""
	pv.cosmos = cosmosDirectorState{}
	pv.emptyFluid = onboardingFluidState{}
	pv.targetProjectID = projectID
	a.agent.selectedProjectID = projectID
	a.recordWorkspaceNav()
	a.syncAgentAttachments()
	pv.composerHandle.Focus()
	a.invalidateAllWindows()
}

func (a *app) agentRenameSession(sessionID, title string) {
	sid, _ := splitServerEntityID(sessionID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			if _, snap, err := svc.RenameSession(context.Background(), sessionID, title); err == nil {
				a.recordLocalAgentIndex(snap)
				a.invalidateAllWindows()
			} else {
				a.queueErrorToast(err)
			}
		}
		return
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.rename", map[string]any{
			"session_id": sessionID,
			"title":      title,
		}, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.queueErrorToast(err)
				return
			}
			a.recordServerAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
		})
	}()
}

const agentTitleRegenToastID = "codex-title-regen"

// handleCodexTitleEvent reports the outcome of a title regeneration the user
// asked for, so a failure or a no-op does not look like nothing happened.
func (a *app) handleAgentTitleEvent(ev agentsvc.TitleEvent) {
	apply := func() {
		if ev.Kind != agentsvc.TitleEventSingle {
			return
		}
		a.closeToastID(agentTitleRegenToastID)
		switch ev.Status {
		case agentsvc.TitleStatusFailed:
			a.queueToast("error", a.msg().NotifStatusError(), ev.Error)
		case agentsvc.TitleStatusUnchanged:
			a.queueToast("info", a.msg().AgentTitleUnchangedToast(), "")
		}
	}
	if a.runtimeReady {
		mygo.RunOnMain(apply)
	} else {
		apply()
	}
}

// codexTitleRegenBlockedReason says why Regenerate Title cannot run right now;
// an empty reason means the action is available.
func agentTitleRegenBlockedReason(tx locales.Messages, sess agentsvc.Session, turnRunning bool) string {
	switch {
	case sess.TitlePending:
		return tx.AgentTitleRegenBlockedPending()
	case turnRunning:
		return tx.AgentTitleRegenBlockedRunning()
	case sess.ArchivedAt != nil:
		return tx.AgentTitleRegenBlockedArchived()
	case sess.IsCreation():
		return tx.AgentTitleRegenBlockedCreation()
	case strings.TrimSpace(sess.ActiveNativeThreadID()) == "":
		return tx.AgentTitleRegenBlockedNoThread()
	}
	return ""
}

func (a *app) agentRegenerateSessionTitle(sessionID string) {
	if sessionID == "" {
		return
	}
	// The sample can take a while to start, so confirm the click right away.
	a.queueToastID(agentTitleRegenToastID, "info", a.msg().AgentRegeneratingTitle(), "", 60*time.Second)
	sid, _ := splitServerEntityID(sessionID)
	if a.agentUseLocalFallback(sid) {
		svc := a.ensureLocalAgentSvc()
		if svc == nil {
			a.closeToastID(agentTitleRegenToastID)
			a.queueErrorToast(errors.New("Codex service is not available"))
			return
		}
		if _, snap, err := svc.RegenerateSessionTitle(context.Background(), sessionID); err == nil {
			a.recordLocalAgentIndex(snap)
			a.invalidateAllWindows()
		} else {
			a.closeToastID(agentTitleRegenToastID)
			a.queueErrorToast(err)
		}
		return
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.regenerate_title", map[string]any{
			"session_id": sessionID,
		}, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.closeToastID(agentTitleRegenToastID)
				a.queueErrorToast(err)
				return
			}
			a.recordServerAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentArchiveSession(sessionID string) {
	a.agentStopAllAudioAndRecording()
	sid, _ := splitServerEntityID(sessionID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			if snap, err := svc.ArchiveSession(context.Background(), sessionID); err == nil {
				a.agentCleanupSessionPastedImages(sessionID)
				a.closeTerminalsForSession(sessionID)
				a.recordLocalAgentIndex(snap)
				a.pruneStaleBlockSessions()
				a.invalidateAllWindows()
			} else {
				a.queueErrorToast(err)
			}
		}
		return
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.archive", map[string]any{"session_id": sessionID}, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.queueErrorToast(err)
				return
			}
			a.agentCleanupSessionPastedImages(sessionID)
			a.closeTerminalsForSession(sessionID)
			a.recordServerAgentIndex(sid, out.Index)
			a.pruneStaleBlockSessions()
			a.syncAgentAttachments()
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentStartTurn(sessionID, blockID, prompt, model, effort string) {
	a.agentStartTurnWithOptions(sessionID, blockID, prompt, model, effort, "", "", nil)
}

func (a *app) agentStartTurnWithSandbox(sessionID, blockID, prompt, model, effort, sandboxMode string) {
	a.agentStartTurnWithOptions(sessionID, blockID, prompt, model, effort, sandboxMode, "", nil)
}

func (a *app) agentStartTurnWithOptions(sessionID, blockID, prompt, model, effort, sandboxMode, serviceTier string, attachments []string) {
	var media []agentsvc.MediaInput
	var skills []agentsvc.SkillInput
	var mentions []agentsvc.MentionInput
	if pv := a.agent.panes[blockID]; pv != nil {
		media = cloneAgentMedia(pv.media)
		skills = cloneAgentSkills(pv.selectedSkills)
		mentions = agentPruneMentions(prompt, pv.mentions)
	}
	a.agentStartTurnM2(sessionID, blockID, prompt, model, effort, sandboxMode, serviceTier, attachments, media, skills, mentions)
}

func (a *app) agentCreateAndStartTurn(projectID, blockID, prompt, model, effort, sandboxMode string) {
	a.agentCreateAndStartTurnWithOptions(projectID, blockID, prompt, model, effort, sandboxMode, "", nil)
}

func (a *app) bindCreatedAgentSessionAndStartTurn(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier string, atts []string, sess agentsvc.Session, snap agentsvc.IndexSnapshot) {
	a.bindCreatedAgentSessionAndStartTurnM2(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier, atts, nil, nil, nil, sess, snap)
}

func (a *app) bindCreatedAgentSessionAndStartTurnM2(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier string, atts []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput, sess agentsvc.Session, snap agentsvc.IndexSnapshot) {
	a.bindCreatedAgentSessionAndStartTurnM2WithAttach(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier, atts, media, skills, mentions, sess, snap, false, 0, nil)
}

func (a *app) bindCreatedAgentSessionAndStartTurnM2WithAttach(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier string, atts []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput, sess agentsvc.Session, snap agentsvc.IndexSnapshot, alreadyAttached bool, lastSeq uint64, prebuiltOpt *agentRenderItem) {
	var pv *agentPaneView
	var pendingDraft string
	var pendingAtts []string
	var pendingMedia []agentsvc.MediaInput
	var pendingSkills []agentsvc.SkillInput
	var pendingMentions []agentsvc.MentionInput
	var pendingOrch string
	if blockID != "" {
		pv = a.agent.ensurePaneView(blockID)
		pendingDraft = pv.draft
		pendingAtts = cloneAgentStrings(pv.attachments)
		pendingMedia = cloneAgentMedia(pv.media)
		pendingSkills = cloneAgentSkills(pv.selectedSkills)
		pendingMentions = cloneAgentMentions(pv.mentions)
		pendingOrch = pv.pendingOrchestrationID
		pv.pendingOrchestrationID = ""
	}
	projSID, _ := splitServerEntityID(projectID)
	a.recordServerAgentIndex(projSID, snap)
	a.agent.selectedProjectID = projectID
	a.agentEnsureProjectRevealed(projectID)
	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydrated = true
	sv.needsHydrate = false
	if lastSeq > sv.lastSeq {
		sv.lastSeq = lastSeq
	}
	if alreadyAttached {
		ownerSID, _ := splitServerEntityID(sess.ID)
		if a.serverClientFor(ownerSID) != nil {
			a.agent.attached[sess.ID] = true
		}
	}
	if blockID != "" {
		if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID == "" {
			a.promoteDraftPanesToSession(blk, sess.ID)
			a.switchBlockSession(blk, sess.ID)
			pane := a.agent.ensurePaneView(blockID)
			pane.modelOverride = model
			pane.effortOverride = effort
			pane.sandboxOverride = sandboxMode
			pane.composerHandle.Focus()
			if win := a.ensureLayout().windowContainingBlock(blockID); win != nil &&
				a.agent.navIndex >= 0 && a.agent.navIndex < len(a.agent.navHistory) &&
				a.agent.navHistory[a.agent.navIndex].Kind == "draft" &&
				a.agent.navHistory[a.agent.navIndex].WindowID == win.ID &&
				a.agent.navHistory[a.agent.navIndex].BlockID == blockID {
				a.agent.navHistory[a.agent.navIndex] = workspaceNavEntry{
					WindowID:  win.ID,
					BlockID:   blockID,
					Kind:      "session",
					SessionID: sess.ID,
					ProjectID: projectID,
				}
			} else {
				a.recordWorkspaceNav()
			}
		}
	} else {
		a.bindActivePaneToSession(sess.ID)
	}
	a.syncAgentAttachments()
	startTurn := func() {
		a.agentStartTurnM2WithOptItem(sess.ID, blockID, prompt, model, effort, sandboxMode, serviceTier, atts, media, skills, mentions, prebuiltOpt)
	}
	if pendingOrch == orchestrationIDOrchestrator {
		sv.orchestrator = &agentsvc.OrchestratorState{
			Enabled:      true,
			Phase:        "plan",
			PlannerSlot:  agentsvc.ProfileSlotPlanner,
			ExecutorSlot: agentsvc.ProfileSlotExecutor,
		}
		if a.hasAttachedServerForSession(sess.ID) {
			a.agentOrchestratorEnable(sess.ID, agentsvc.ProfileSlotPlanner, agentsvc.ProfileSlotExecutor, func(_ AgentOrchestratorStatusResult, _ error) {
				startTurn()
			})
		} else {
			startTurn()
		}
	} else {
		startTurn()
	}
	if pv != nil {
		if pendingDraft != "" {
			pv.draft = pendingDraft
		}
		if len(pendingAtts) > 0 {
			pv.attachments = pendingAtts
		}
		if len(pendingMedia) > 0 {
			pv.media = pendingMedia
		}
		if len(pendingSkills) > 0 {
			pv.selectedSkills = pendingSkills
		}
		if len(pendingMentions) > 0 {
			pv.mentions = pendingMentions
		}
	}
}

func (a *app) agentCreateAndStartTurnWithOptions(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier string, attachments []string) {
	var media []agentsvc.MediaInput
	var skills []agentsvc.SkillInput
	var mentions []agentsvc.MentionInput
	if pv := a.agent.panes[blockID]; pv != nil {
		media = cloneAgentMedia(pv.media)
		skills = cloneAgentSkills(pv.selectedSkills)
		mentions = agentPruneMentions(prompt, pv.mentions)
	}
	a.agentCreateAndStartTurnM2(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier, attachments, media, skills, mentions)
}

func (a *app) agentInterruptTurn(sessionID string) {
	if sessionID == "" {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			_ = svc.InterruptTurn(context.Background(), sessionID)
			a.invalidateAllWindows()
		}
		return
	}
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := a.callAgentRPC(ctx, sid, "agent.turn.interrupt", map[string]any{"session_id": sessionID}, nil)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen || err == nil {
				return
			}
			a.agent.ensureSessionView(sessionID).turnError = err.Error()
			a.showAgentActionFailure(sessionID, err.Error())
			a.invalidateAllWindows()
		})
	}()
}

var (
	agentStreamReveal = &markdown.Reveal{
		Unit:    markdown.ByWord,
		CatchUp: 150 * time.Millisecond,
		Fade:    140 * time.Millisecond,
	}
	agentInstantReveal = &markdown.Reveal{
		Unit: markdown.AtOnce,
		Fade: -1,
	}
)

func (a *app) configureAgentMarkdownLinks(opts *markdown.Options, pv *agentPaneView, c *ui.Context, blockID, projectRoot string, remoteFS bool, tx locales.Messages) {
	services := c.Services()
	if pv != nil {
		pv.mdFrameServices = services
		pv.mdFrameTx = tx
	}
	getServices := func() ui.Services {
		if pv != nil {
			return pv.mdFrameServices
		}
		return services
	}
	getTx := func() locales.Messages {
		if pv != nil {
			return pv.mdFrameTx
		}
		return tx
	}
	opts.OnLink = func(dest string) {
		if dest == "" {
			return
		}
		services := getServices()
		if target, ok := parseFilePreviewTarget(dest, projectRoot); ok {
			a.openFilePreviewFromBlock(blockID, projectRoot, target)
			services.Invalidate()
			return
		}
		if a.runtimeReady {
			go func() { _ = mygo.Shell.OpenExternal(dest) }()
		}
	}
	opts.CodeLink = func(code string) (string, bool) {
		if pv != nil {
			if pv.codeLinkCacheRoot != projectRoot || pv.codeLinkCacheRemoteFS != remoteFS {
				clear(pv.codeLinkCache)
				pv.codeLinkCacheRoot = projectRoot
				pv.codeLinkCacheRemoteFS = remoteFS
			}
			if cached, ok := pv.codeLinkCache[code]; ok {
				return cached.url, cached.ok
			}
		}
		existsFn := a.agentCachedFileExists
		if remoteFS {
			existsFn = func(string) bool { return false }
		}
		target, ok := resolveInlineCodeFileTarget(code, projectRoot, existsFn)
		encoded := ""
		if ok {
			encoded = encodeFilePreviewURL(target)
		}
		if pv != nil {
			if pv.codeLinkCache == nil {
				pv.codeLinkCache = make(map[string]agentCodeLinkCacheEntry, 64)
			}
			if len(pv.codeLinkCache) >= 2048 {
				clear(pv.codeLinkCache)
			}
			pv.codeLinkCache[code] = agentCodeLinkCacheEntry{url: encoded, ok: ok}
		}
		return encoded, ok
	}
	opts.LinkMenu = func(m *ui.Menu, dest string) {
		services := getServices()
		curTx := getTx()
		if target, ok := parseFilePreviewTarget(dest, projectRoot); ok {
			if m.Item(curTx.FilePreviewOpenSplit()).Chosen() {
				a.openFilePreviewFromBlock(blockID, projectRoot, target)
				services.Invalidate()
			}
			if !remoteFS {
				if m.Item(curTx.FilePreviewOpenExternal()).Chosen() {
					if a.runtimeReady {
						go func(p string) { _ = mygo.Shell.OpenPath(p) }(target.Path)
					}
				}
				if m.Item(curTx.FilePreviewRevealInFinder()).Chosen() {
					if a.runtimeReady {
						go func(p string) { mygo.Shell.ShowItemInFolder(p) }(target.Path)
					}
				}
			}
			if m.Item(curTx.AgentCopyPath()).Chosen() {
				services.WriteClipboard(target.Path)
			}
			if target.Line > 0 {
				if m.Item(curTx.FilePreviewCopyPathWithLine()).Chosen() {
					services.WriteClipboard(target.FormatPathWithLine())
				}
			}
		} else {
			if m.Item(curTx.AgentOpenURL()).Chosen() {
				if a.runtimeReady {
					go func() { _ = mygo.Shell.OpenExternal(dest) }()
				}
			}
			if m.Item(curTx.AgentCopyURL()).Chosen() {
				services.WriteClipboard(dest)
			}
		}
		m.Separator()
		m.EditItems()
	}
	if pv != nil {
		serverID := a.blockWorkspaceServerIDByID(blockID)
		var localClient *kongd.Client
		if normalizeServerID(serverID) == localServerID && a.server.connected {
			localClient = a.server.client
		}
		opts.LoadImage = a.newMarkdownImageLoader(serverID, localClient, projectRoot, remoteFS)
	}
}

func acquireAgentMarkdownOptionsSlot(slot **markdown.Options, cachedKey *agentMdOptsKey, blockID, projectRoot string, remoteFS, wrapCode bool) *markdown.Options {
	if *slot == nil || (cachedKey.inited && (cachedKey.blockID != blockID || cachedKey.projectRoot != projectRoot || cachedKey.remoteFS != remoteFS)) {
		*slot = &markdown.Options{
			ShareSelection: true,
			WrapCode:       wrapCode,
		}
	}
	return *slot
}

func applyMarkdownTableTheme(th *markdown.Theme, dark bool, text, border ui.Color, compactViewport, compactExcerpt bool) {
	if th == nil {
		return
	}
	if border != (ui.Color{}) {
		th.TableBorder = border
	}
	if dark {
		th.TableHeader = text.Alpha(0.075)
		th.TableStripe = text.Alpha(0.025)
	} else {
		th.TableHeader = text.Alpha(0.05)
		th.TableStripe = text.Alpha(0.018)
	}
	switch {
	case compactExcerpt:
		th.TableCellPadding = [2]float32{0.50, 0.34}
		th.TableMaxColumn = 13.5
	case compactViewport:
		th.TableCellPadding = [2]float32{0.62, 0.44}
		th.TableMaxColumn = 14.5
	default:
		th.TableCellPadding = [2]float32{0.72, 0.48}
	}
}

type agentMarkdownStyle uint8

const (
	agentMarkdownChatStyle agentMarkdownStyle = iota
	agentMarkdownExcerptStyle
)

func (a *app) agentMarkdownOptions(c *ui.Context, t *ui.Theme, pv *agentPaneView, blockID, projectRoot string, tx locales.Messages, style agentMarkdownStyle) *markdown.Options {
	p := a.themePalette(t.Dark, uiColors(t.Dark))
	tones := a.agentChatTones(t, p)
	remoteFS := a.shouldUseRemoteFS(a.blockWorkspaceServerIDByID(blockID))
	key := agentMdOptsKey{
		inited:      true,
		dark:        t.Dark,
		uiFont:      a.uiFontFamily(),
		monoFont:    a.monoFontFamily(),
		fontSize:    a.contentFontSize(),
		lineHeight:  a.proseLineHeight(),
		blockID:     blockID,
		projectRoot: projectRoot,
		remoteFS:    remoteFS,
		textColor:   p.Text,
		mutedColor:  tones.Secondary,
		accentColor: p.Accent,
		cardBg:      tones.CardBg,
		cardBorder:  tones.CardBorder,
	}
	compact := style == agentMarkdownExcerptStyle
	compactViewport := !compact && a.viewport.IsCompact()
	key.compactViewport = compactViewport
	if compact {
		key.fontSize = a.scaledDocFont(11)
		key.lineHeight = max(1.25, a.proseLineHeight()-0.18)
		pv = nil
	}
	var opts *markdown.Options
	var cachedKey *agentMdOptsKey
	if pv != nil {
		slot := &pv.mdOptsLight
		cachedKey = &pv.mdOptsKeyLight
		if t.Dark {
			slot = &pv.mdOptsDark
			cachedKey = &pv.mdOptsKeyDark
		}
		opts = acquireAgentMarkdownOptionsSlot(slot, cachedKey, blockID, projectRoot, remoteFS, false)
		pv.mdFrameServices = c.Services()
		pv.mdFrameTx = tx
	} else {
		opts = &markdown.Options{
			ShareSelection: !compact,
			WrapCode:       compact,
		}
	}
	if !compact {
		opts.WrapCode = compactViewport
	}
	if compact || a.agentMotionDisabled(c) {
		opts.Reveal = agentInstantReveal
	} else {
		opts.Reveal = agentStreamReveal
	}
	if cachedKey != nil && *cachedKey == key && opts.Theme != nil {
		return opts
	}
	codeBg := p.Text.Alpha(0.06)
	if t.Dark {
		codeBg = p.Text.Alpha(0.10)
	}
	opts.Theme = &markdown.Theme{
		Font:                key.uiFont,
		CodeFont:            key.monoFont,
		FontSize:            key.fontSize,
		LineHeight:          key.lineHeight,
		CodeLineHeight:      max(1.25, key.lineHeight-0.07),
		CodeSize:            0.92,
		Text:                p.Text,
		Strong:              p.Text,
		StrongWeight:        600,
		Muted:               tones.Secondary,
		Link:                p.Accent.Mix(p.Text, 0.12),
		LinkWeight:          500,
		Code:                p.Text,
		CodeBackground:      codeBg,
		CodeBlockBackground: tones.CardBg,
		CodeBlockBorder:     tones.CardBorder,
		CodeBlockRadius:     12,
		CodeBlockPadding:    0.86,
		BlockSpacing:        0.62,
		ItemSpacing:         0.30,
		ListIndent:          1.15,
		QuoteBar:            p.Accent.Alpha(0.55),
		QuoteText:           tones.Secondary,
		Headings: [6]markdown.HeadingStyle{
			{Size: 1.26, Weight: 600, Color: p.Text, Top: 0.92, Bottom: 0.34},
			{Size: 1.16, Weight: 600, Color: p.Text, Top: 0.80, Bottom: 0.30},
			{Size: 1.08, Weight: 600, Color: p.Text, Top: 0.68, Bottom: 0.26},
			{Size: 1.02, Weight: 600, Color: p.Text, Top: 0.56, Bottom: 0.22},
			{Size: 0.98, Weight: 500, Color: p.Text, Top: 0.48, Bottom: 0.18},
			{Size: 0.94, Weight: 500, Color: tones.Secondary, Top: 0.42, Bottom: 0.16},
		},
	}
	applyMarkdownTableTheme(opts.Theme, t.Dark, p.Text, tones.CardBorder, compactViewport, compact)
	if compact {
		opts.Theme.BlockSpacing = 0.3
		opts.Theme.ItemSpacing = 0.14
		for i := range opts.Theme.Headings {
			opts.Theme.Headings[i].Top *= 0.5
			opts.Theme.Headings[i].Bottom *= 0.7
		}
	} else {
		if compactViewport {
			opts.Theme.CodeSize = 0.86
			opts.Theme.CodeBlockPadding = 0.70
		}
		a.configureMarkdownCodeBlock(opts, blockID)
	}
	a.configureAgentMarkdownLinks(opts, pv, c, blockID, projectRoot, remoteFS, tx)
	if cachedKey != nil {
		*cachedKey = key
	}
	return opts
}

func (a *app) agentTraceMarkdownOptions(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, pv *agentPaneView, blockID, projectRoot string, tx locales.Messages) *markdown.Options {
	remoteFS := a.shouldUseRemoteFS(a.blockWorkspaceServerIDByID(blockID))
	compactViewport := a.viewport.IsCompact()
	fontSize := max(12, a.scaledDocFont(12.5))
	lineHeight := max(1.42, a.proseLineHeight()-0.06)
	key := agentMdOptsKey{
		inited:          true,
		dark:            t.Dark,
		uiFont:          a.uiFontFamily(),
		monoFont:        a.monoFontFamily(),
		fontSize:        fontSize,
		lineHeight:      lineHeight,
		blockID:         blockID,
		projectRoot:     projectRoot,
		remoteFS:        remoteFS,
		compactViewport: compactViewport,
		textColor:       p.Text,
		mutedColor:      tones.Secondary,
		accentColor:     p.Accent,
		cardBg:          tones.CardBg,
		cardBorder:      tones.CardBorder,
	}
	var opts *markdown.Options
	var cachedKey *agentMdOptsKey
	if pv != nil {
		slot := &pv.traceMdOptsLight
		cachedKey = &pv.traceMdOptsKeyLight
		if t.Dark {
			slot = &pv.traceMdOptsDark
			cachedKey = &pv.traceMdOptsKeyDark
		}
		opts = acquireAgentMarkdownOptionsSlot(slot, cachedKey, blockID, projectRoot, remoteFS, false)
		pv.mdFrameServices = c.Services()
		pv.mdFrameTx = tx
	} else {
		opts = &markdown.Options{
			ShareSelection: true,
		}
	}
	opts.Reveal = nil
	if cachedKey != nil && *cachedKey == key && opts.Theme != nil {
		return opts
	}
	opts.Theme = &markdown.Theme{
		Font:                key.uiFont,
		CodeFont:            key.monoFont,
		FontSize:            fontSize,
		LineHeight:          lineHeight,
		CodeLineHeight:      max(1.28, a.proseLineHeight()-0.12),
		CodeSize:            0.92,
		Text:                tones.Secondary,
		Strong:              p.Text.Mix(tones.Secondary, 0.25),
		Muted:               tones.Tertiary,
		Link:                p.Accent,
		Code:                p.Text.Alpha(0.86),
		CodeBackground:      tones.CardBg,
		CodeBlockBackground: tones.CardBg,
		CodeBlockBorder:     tones.CardBorder,
		CodeBlockRadius:     12,
		CodeBlockPadding:    0.86,
		BlockSpacing:        0.5,
		ItemSpacing:         0.28,
		ListIndent:          1.15,
		QuoteBar:            tones.Rail,
		QuoteText:           tones.Secondary,
	}
	applyMarkdownTableTheme(opts.Theme, t.Dark, p.Text, tones.CardBorder, compactViewport, false)
	a.configureAgentMarkdownLinks(opts, pv, c, blockID, projectRoot, remoteFS, tx)
	a.configureMarkdownCodeBlock(opts, blockID)
	if cachedKey != nil {
		*cachedKey = key
	}
	return opts
}

func (a *app) agentCardMarkdownOptions(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, ct agentCardPalette, pv *agentPaneView, blockID, projectRoot string, tx locales.Messages) *markdown.Options {
	remoteFS := a.shouldUseRemoteFS(a.blockWorkspaceServerIDByID(blockID))
	compactViewport := a.viewport.IsCompact()
	fontSize := a.scaledDocFont(11.5)
	lineHeight := max(1.25, a.proseLineHeight()-0.08)
	key := agentMdOptsKey{
		inited:          true,
		dark:            t.Dark,
		uiFont:          a.uiFontFamily(),
		monoFont:        a.monoFontFamily(),
		fontSize:        fontSize,
		lineHeight:      lineHeight,
		blockID:         blockID,
		projectRoot:     projectRoot,
		remoteFS:        remoteFS,
		compactViewport: compactViewport,
		textColor:       p.Text,
		mutedColor:      tones.Secondary,
		accentColor:     p.Accent,
		cardSubHeader:   ct.SubHeaderBg,
		cardHeaderBg:    ct.HeaderBg,
		cardFooterBg:    ct.FooterBg,
		cardSep:         ct.Sep,
		cardBadgeBg:     ct.BadgeBg,
	}
	var opts *markdown.Options
	var cachedKey *agentMdOptsKey
	if pv != nil {
		slot := &pv.cardMdOptsLight
		cachedKey = &pv.cardMdOptsKeyLight
		if t.Dark {
			slot = &pv.cardMdOptsDark
			cachedKey = &pv.cardMdOptsKeyDark
		}
		opts = acquireAgentMarkdownOptionsSlot(slot, cachedKey, blockID, projectRoot, remoteFS, true)
		pv.mdFrameServices = c.Services()
		pv.mdFrameTx = tx
	} else {
		opts = &markdown.Options{
			ShareSelection: true,
			WrapCode:       true,
		}
	}
	opts.Reveal = nil
	opts.WrapCode = true
	if cachedKey != nil && *cachedKey == key && opts.Theme != nil {
		return opts
	}
	opts.Theme = &markdown.Theme{
		Font:                key.uiFont,
		FontSize:            fontSize,
		CodeFont:            key.monoFont,
		LineHeight:          lineHeight,
		CodeLineHeight:      max(1.20, a.proseLineHeight()-0.16),
		CodeSize:            0.90,
		Text:                p.Text.Alpha(0.88),
		Strong:              p.Text,
		StrongWeight:        600,
		Muted:               tones.Secondary,
		Link:                p.Accent,
		Code:                p.Text.Alpha(0.92),
		CodeBackground:      ct.BadgeBg,
		CodeBlockBackground: ct.SubHeaderBg,
		CodeBlockBorder:     ct.Sep,
		CodeBlockRadius:     6,
		CodeBlockPadding:    0.55,
		BlockSpacing:        0.38,
		ItemSpacing:         0.14,
		ListIndent:          1.30,
		Rule:                ct.Sep,
		QuoteBar:            p.Accent.Alpha(0.55),
		QuoteText:           tones.Secondary,
		TableBorder:         ct.Sep,
		TableHeader:         ct.HeaderBg,
		TableStripe:         ct.FooterBg,
		TableCellPadding:    [2]float32{0.62, 0.42},
		Headings: [6]markdown.HeadingStyle{
			{Size: 1.16, Weight: 600, Color: p.Text, Top: 0.48, Bottom: 0.20},
			{Size: 1.10, Weight: 600, Color: p.Text, Top: 0.44, Bottom: 0.18},
			{Size: 1.05, Weight: 600, Color: p.Text, Top: 0.38, Bottom: 0.14},
			{Size: 1.00, Weight: 600, Color: p.Text, Top: 0.32, Bottom: 0.12},
			{Size: 0.97, Weight: 500, Color: p.Text, Top: 0.28, Bottom: 0.10},
			{Size: 0.94, Weight: 500, Color: tones.Secondary, Top: 0.28, Bottom: 0.10},
		},
	}
	if compactViewport {
		opts.Theme.TableCellPadding = [2]float32{0.56, 0.38}
		opts.Theme.TableMaxColumn = 13.5
	}
	a.configureAgentMarkdownLinks(opts, pv, c, blockID, projectRoot, remoteFS, tx)
	a.configureMarkdownCodeBlock(opts, blockID)
	if cachedKey != nil {
		*cachedKey = key
	}
	return opts
}

func agentPromptSuggestionDismissKey(sessionID, turnID string) string {
	return sessionID + "\x00" + turnID
}

func (a *app) agentIsPromptSuggestionDismissed(sessionID, turnID string) bool {
	if a == nil || sessionID == "" || turnID == "" || len(a.agent.dismissedSuggestions) == 0 {
		return false
	}
	return a.agent.dismissedSuggestions[agentPromptSuggestionDismissKey(sessionID, turnID)]
}

func (a *app) agentDismissPromptSuggestion(sessionID, turnID string) {
	if a == nil || sessionID == "" || turnID == "" {
		return
	}
	if a.agent.dismissedSuggestions == nil {
		a.agent.dismissedSuggestions = make(map[string]bool)
	}
	a.agent.dismissedSuggestions[agentPromptSuggestionDismissKey(sessionID, turnID)] = true
}

func (a *app) agentOfferedPromptSuggestion(blk *UIBlock, pv *agentPaneView, sv *agentSessionView, running, isDraft bool) string {
	if a == nil || !a.prefs.Developer.PromptSuggestions || isDraft || running {
		return ""
	}
	if blk == nil || blk.SessionID == "" || pv == nil || sv == nil {
		return ""
	}
	if pv.creatingSession || a.agentVoiceIsRecording(blk.ID) {
		return ""
	}
	if pv.draft != "" || agentHasSendableContent(pv) || len(sv.pendingRequests) > 0 || len(sv.queuedTurns) > 0 {
		return ""
	}
	if pv.modelPickerOpen || pv.reviewPopoverOpen || pv.contextPopoverOpen || pv.creationPopoverOpen || pv.workspacePopoverOpen || pv.tdCommitDialogOpen || pv.tdScriptModalOpen {
		return ""
	}
	if sv.activeTurnID != "" || sv.status == "running" || sv.interrupted || sv.status == "interrupted" || sv.status == "error" {
		return ""
	}
	sess, ok := a.agentFindSession(blk.SessionID)
	if !ok || sess.IsCreation() || sess.Status == "running" {
		return ""
	}
	if sv.promptSuggestion == nil {
		return ""
	}
	tid := strings.TrimSpace(sv.promptSuggestion.TurnID)
	text := strings.TrimSpace(sv.promptSuggestion.Text)
	if tid == "" || text == "" {
		return ""
	}
	if sv.latestTurnID != "" && sv.latestTurnID != tid {
		return ""
	}
	if a.agentIsPromptSuggestionDismissed(blk.SessionID, tid) {
		return ""
	}
	return text
}

func (a *app) clearAllPromptSuggestions() {
	if a == nil {
		return
	}
	for _, sv := range a.agent.sessions {
		if sv != nil {
			sv.promptSuggestion = nil
		}
	}
}

func (a *app) syncAgentExperimentalSettings() {
	if a == nil {
		return
	}
	a.agent.experimentalSyncSeq++
	enabled := a.prefs.Developer.PromptSuggestions
	if !enabled {
		a.clearAllPromptSuggestions()
	}
	if a.agent.localSvc != nil {
		a.agent.localSvc.SetPromptSuggestionsEnabled(enabled)
	}
	client := a.server.client
	if client == nil || !a.server.connected {
		return
	}
	cfg := agentsvc.ExperimentalConfig{PromptSuggestions: enabled}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = client.Call(ctx, "agent.experimental.configure", cfg, nil)
	}()
}

// agentExperimentalStatusFetch is swapped in tests to make the pull-on-connect
// race deterministic; it always targets the local server client.
var agentExperimentalStatusFetch = func(ctx context.Context, client *kongd.Client) (agentsvc.ExperimentalState, error) {
	var st agentsvc.ExperimentalState
	_, err := client.Call(ctx, "agent.experimental.status", nil, &st)
	return st, err
}

var agentExperimentalRunOnMain = mygo.RunOnMain

// refreshAgentExperimentalStatusAsync pulls the local server's experimental
// switches. The server stays authoritative across reconnects; a stale response
// is dropped when the user has toggled a switch in the meantime.
func (a *app) refreshAgentExperimentalStatusAsync() {
	if a == nil {
		return
	}
	client := a.server.client
	if client == nil || !a.server.connected {
		return
	}
	seq := a.agent.experimentalSyncSeq
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, err := agentExperimentalStatusFetch(ctx, client)
		if err != nil {
			return
		}
		agentExperimentalRunOnMain(func() {
			if a.server.gen != gen || a.agent.experimentalSyncSeq != seq {
				return
			}
			a.applyAgentExperimentalState(st)
		})
	}()
}

func (a *app) applyAgentExperimentalState(st agentsvc.ExperimentalState) {
	if a == nil {
		return
	}
	a.agent.experimentalSyncSeq++
	if !st.Config.PromptSuggestions {
		a.clearAllPromptSuggestions()
	}
	if a.prefs.Developer.PromptSuggestions != st.Config.PromptSuggestions {
		a.prefs.Developer.PromptSuggestions = st.Config.PromptSuggestions
		a.preferencesChanged()
	}
}
