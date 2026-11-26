package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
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
	reviewLinks    *ryugiMessageLinks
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
	ArtifactCard        *agentsvc.ArtifactCardMeta
	ExtensionEvent      *agentsvc.ExtensionEventMeta
	ExtensionOverlays   map[string]*agentsvc.TurnItemOverlay
	ApprovalOutcome     string
	HandlerAttribution  string
	CompactedFromTokens int64
	CompactedToTokens   int64
	ScheduledTaskID     string
	ScheduledTaskTitle  string
	FreshContext        bool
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
	ryugiReviewItems           map[string]*agentRenderItem
	latestRyugiReview          *agentRenderItem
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
	workingNotified            bool
	contentSeq                 uint64
	renderEpoch                uint64
	hydrated                   bool
	needsHydrate               bool
	hydrating                  bool
	forceRefreshing            bool
	hydrateAttempt             int
	hydrateError               bool
	attachInFlight             bool
	attachOp                   uint64
	attachSeq                  uint64
	detachTimer                *time.Timer
	attachDebounceTimer        *time.Timer
	lastViewedAt               time.Time
	cachedServerInstanceID     string
	cachedSessionUpdatedAt     int64
	cacheDirty                 bool
	turnStatus                 map[string]string
	truncated                  bool
	olderBusy                  bool
	olderError                 bool
	olderDeferredActiveTurnID  string
	olderUnsupportedGen        uint64
	pullUnsupportedGen         uint64
	activeItemPulls            int
	turnOmitted                map[string]*agentTurnOmittedState
	oldestLoadedTurnID         string
	activeTurnID               string
	sideChatCompletedTurnID    string
	turnError                  string
	turnErrorResetAt           string
	retryNotice                string
	retryAttempt               int
	retryMax                   int
	retryDelayMs               int64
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
	schedPromptExpanded        map[string]bool
	toolSectionOffsets         map[string][]float32
	disclosureExpandSeq        uint64
	turnStartedAtMs            map[string]int64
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
	savedDraft                    string
	savedEngineOverride           string
	savedModelOverride            string
	savedEffortOverride           string
	savedSandboxOverride          string
	savedContextWindowOverride    string
	savedAlwaysThinkingOverride   *bool
	savedUltracodeOverride        *bool
	savedProviderInstanceOverride string
	savedScrollY                  float32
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
	cachedTurnLabels    []string
	cachedTraceSeq      uint64
	cachedTraceLen      int
	cachedTraceFirst    *agentRenderItem
	cachedTraceLast     *agentRenderItem
	cachedTraceActiveID string
	cachedTraceStatus   string
	cachedTraceSummary  map[string]agentTurnTraceSummary
	cachedTraceGroups   map[string][]agentTimelineGroup

	cachedResourceDiagnosis agentResourceDiagnosis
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
	disclosureAnchorKey       string
	disclosureAnchorTargetY   float32
	disclosureAnchorCurrentY  float32
	disclosureAnchorObserved  bool
	disclosureAnchorFrames    int
	streamingActive           bool
	pendingChipLabel          string
	pendingChipError          bool
	pinnedBottom              bool
	engineOverride            string
	modelOverride             string
	effortOverride            string
	sandboxOverride           string
	contextWindowOverride     string
	alwaysThinkingOverride    *bool
	ultracodeOverride         *bool
	providerInstanceOverride  string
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
	transBusy                 bool
	transReqSeq               uint64
	transErr                  string
	transFailedDraft          string
	transFailedSteer          bool
	transScopeMenuOpen        bool
	transExprExpanded         map[string]bool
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
	composerSelStart          int
	composerSelEnd            int
	composerSelTracked        bool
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
	wsBranchHold              string
	wsBranchHoldUntil         time.Time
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
	tdScriptModalOpen           bool
	tdScriptIcon                string
	tdScriptDeleteConfirm       bool
	tdScriptRunOnWorktreeCreate bool
	tdScriptAsync               bool
	wtMode                      string
	wtBaseBranch                string
	wtStartFromRemote           *bool
	wtExistingPath              string
	wtExistingBranch            string
	wtSelectedRepos             []string
	wtReposQuery                string
	wtActiveRepoPath            string
	wtModeMenuOpen              bool
	wtBaseMenuOpen              bool
	wtReposMenuOpen             bool
	wtCompactNarrow             bool
	wtSetupDetailsOpen          bool
	tdCommitDialogOpen        bool
	tdCommitEditFiles         bool
	tdCommitExcluded          map[string]bool
	tdCardScroll              ui.ScrollState
	tdCommitFilesScroll       ui.ScrollState
	tdBranchScroll            ui.ScrollState
	chatPaneBounds            ui.Rect
	tdCardCoreKey             string
	tdCardCoreFullH           float32
	tdCardCoreCompactH        float32
	tdLineageSessionID        string
	tdPrevAgentsExpanded      bool
	tdActiveVisibleCount      int
	tdPrevVisibleCount        int
	tdSideChatsVisibleCount   int
	tdActiveScroll            ui.ScrollState
	tdPrevScroll              ui.ScrollState
	tdSideChatsScroll         ui.ScrollState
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
	codeLinkCacheServerID     string
	codeLinkCache             map[string]agentCodeLinkCacheEntry
	citationMessageIDs        map[uint64]string
	citationMessageElementIDs map[string][]uint64
	itemBounds                map[string]ui.Rect
	chatViewportBounds        ui.Rect
	chatColHandle             ui.Handle
	chatColID                 uint64
	hasChatSelection          bool
	chatSelectionText         string
	transSelectionPopup       *agentTranslationSelectionPopup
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
	citationPendingRevealAlt  *assistantCitation
	citationHighlight         assistantCitation
	citationHighlightAlt      *assistantCitation
	citationHighlightUntil    time.Time
	citationComment           *agentCitationCommentState
	citationCommentHandle     ui.Handle
	composerCitationRects     []ui.Rect
	draftRestoredKey          string
	lastSyncedDraft           composerDraftSnapshot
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
	summary     kongd.FSGitSummaryOutput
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
	borrowedFP     *filePreviewPane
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
	index agentsvc.IndexSnapshot
	// indexLoaded reports that the local server's codex index has arrived
	// since the last connect. Until then the session list is empty, so
	// restart policies must not treat that emptiness as "no running turns".
	indexLoaded           bool
	lookupRev             uint64
	lookupSessLen         int
	lookupProjLen         int
	lookupSessFirstID     string
	lookupSessLastID      string
	lookupProjFirstID     string
	lookupProjLastID      string
	sessionIdxByID        map[string]int
	projectIdxByID        map[string]int
	daemon                   agentsvc.DaemonStatus
	daemonLoaded             bool
	daemonLoading            bool
	daemonUpdatedAt          time.Time
	daemonErr                string
	antigravity              agentsvc.AntigravityStatus
	antigravityLoaded        bool
	antigravityLoading       bool
	antigravityUpdatedAt     time.Time
	antigravityAutoRefreshed bool
	antigravityErr           string
	antigravityCallbackIn string
	antigravityAutoOpened string
	agySettings           antigravitySettingsFormState
	claude                agentsvc.ClaudeStatus
	claudeLoaded          bool
	claudeSettings        claudeSettingsFormState
	sessions              map[string]*agentSessionView
	panes                 map[string]*agentPaneView
	collapsedProjects     map[string]bool
	selectedProjectID     string
	selectedProjectAuto   bool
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
	scheduledExpanded       bool
	olderExpanded           bool
	settledExpanded         bool
	sidebarRecentSessionID  string
	sidebarRecentPosition   int
	sidebarListScroll       ui.ScrollState
	sidebarSearchScroll     ui.ScrollState
	paletteScroll           ui.ScrollState
	sidebarBucketsCache     sidebarBucketsCacheState
	paletteCache            quickPaletteCacheState
	rollbackConfirm         agentRollbackConfirm
	sideChatDeleteConfirm   agentSideChatDeleteConfirm
	orphanWTConfirm         agentOrphanWorktreeConfirm
	stopTaskConfirmKey      string
	stopTaskConfirmAt       time.Time
	imagePreview            agentImagePreview
	imageEditor             agentImageEditor
	imageEditorOriginals    map[string]agentsvc.MediaInput
	videoPreview            agentVideoPreview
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
	attached                map[string]bool
	replayingEvents         int
	opSeq                   uint64
	codeLinkStatCache       map[string]bool
	remoteCodeLinkStatCache map[string]*agentRemoteStatEntry
	gitBranchCache         map[string]*agentGitBranchEntry
	gitSummaryCache        map[string]*agentGitSummaryEntry
	imageThumbCache        map[string]*agentThumbEntry
	skillsByProject        map[string][]agentsvc.SkillMeta
	skillsLoading          map[string]bool
	skillsCacheGen         map[string]uint64
	worktreeSetupBySession   map[string]*agentsvc.WorktreeSetupSnapshot
	worktreeSettings         *agentsvc.WorktreeSettings
	worktreeSettingsByServer map[string]*agentsvc.WorktreeSettings
	lastWorktreeByProject    map[string]lastWorktreeChoice
	worktreeActionHooks      *worktreeUIActionHooks
	wtSettingsTargetServerID string
	wtSettingsScopeProjectID string
	wtSettingsDirDraft       string
	wtSettingsDirInited      bool
	wtSettingsPrefixDraft    string
	wtSettingsPrefixInited   bool
	wtSettingsInstrDraft     string
	wtSettingsInstrInited    bool
	wtSettingsAfterDaysDraft   string
	wtSettingsAfterDaysInited  bool
	wtSettingsSettledDraft     string
	wtSettingsSettledInited    bool
	wtSettingsCreationAdvOpen  bool
	wtSettingsCleanupAdvOpen   bool
	wtSettingsHydrated         bool
	wtSettingsLoading        bool
	wtCleanupBusy            bool
	wtLastCleanupReport      *agentsvc.WorktreeCleanupReport
	selectedReposByProject   map[string][]string
	reqInFlight            map[string]bool
	queueDecks             map[string]*agentQueueDeckUIState
	pendingOps             map[string]agentPendingOp
	actionNotices          map[string]agentActionNotice
	stateDir               string
	scheduledTasks         map[string]*scheduledTasksServerState
	localOptimistic        int
	cosmosSeedOverride     uint64
	voiceRecorderFactory   func() agentVoiceRecorder
	voice                  agentVoiceState
	streamHaptics          mobileStreamHapticsState
	outbox                 mobileOutboxState
	reviewComments         mobileReviewCommentState
	audioPlayback          agentAudioPlaybackState
	inlineVideo            agentInlineVideoState
	inlineMediaStats       map[string]agentInlineMediaStat
	audioMetaMu            sync.Mutex
	audioMetaCache         map[string]agentAudioMeta
	remoteAudioMu          sync.Mutex
	remoteAudioCache       map[string]string
	remoteAudioLoading     map[string]bool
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
	extBinaries              map[string]agentsvc.CodexBinaryState
	extBinaryLoaded          map[string]bool
	extBinaryReqBusy         map[string]bool
	extBinaryLoading         bool
	extBinariesByServer       map[string]map[string]agentsvc.CodexBinaryState
	extBinariesServerLoaded   map[string]bool
	extBinariesServerLoading  map[string]bool
	extBinariesServerFailedAt map[string]time.Time
	extModels                map[string][]agentsvc.ModelOption
	extModelsLoaded          map[string]bool
	extModelsLoading         map[string]bool
	extModelsFailedAt        map[string]time.Time
	extConfirmOpen         bool
	extConfirmCancel       ui.Handle
	extConfirmDriver       string
	extMoreExpanded        bool
	kongCLI                agentsvc.KongCLICommandState
	kongCLILoaded          bool
	kongCLILoading         bool
	kongCLIReqBusy         bool
	kongCLIErrFallback     string
	binarySettingsScroll   ui.ScrollState
	binaryDispatchMain     func(func())
	dismissedSuggestions   map[string]bool
	experimentalSyncSeq    uint64
	archivePolicySyncSeq   uint64
	sidebarRefresh         ui.RefreshState
	sidebarRefreshSeq      uint64
	profiles               []agentsvc.ExecutionProfile
	prefetchActive         map[string]bool
	composerDrafts         composerDraftsState
}

func newAgentFrontendState() agentFrontendState {
	return agentFrontendState{
		sessions:             make(map[string]*agentSessionView),
		panes:                make(map[string]*agentPaneView),
		collapsedProjects:    make(map[string]bool),
		projectFilterIDs:     make(map[string]bool),
		navIndex:             -1,
		attached:                make(map[string]bool),
		codeLinkStatCache:       make(map[string]bool),
		remoteCodeLinkStatCache: make(map[string]*agentRemoteStatEntry),
		gitBranchCache:       make(map[string]*agentGitBranchEntry),
		gitSummaryCache:      make(map[string]*agentGitSummaryEntry),
		imageThumbCache:      make(map[string]*agentThumbEntry),
		skillsByProject:      make(map[string][]agentsvc.SkillMeta),
		skillsLoading:        make(map[string]bool),
		skillsCacheGen:       make(map[string]uint64),
		reqInFlight:          make(map[string]bool),
		pendingOps:           make(map[string]agentPendingOp),
		actionNotices:        make(map[string]agentActionNotice),
		audioMetaCache:       make(map[string]agentAudioMeta),
		extBinaries:              make(map[string]agentsvc.CodexBinaryState),
		extBinaryLoaded:          make(map[string]bool),
		extBinaryReqBusy:         make(map[string]bool),
		extBinariesByServer:       make(map[string]map[string]agentsvc.CodexBinaryState),
		extBinariesServerLoaded:   make(map[string]bool),
		extBinariesServerLoading:  make(map[string]bool),
		extBinariesServerFailedAt: make(map[string]time.Time),
		extModels:                make(map[string][]agentsvc.ModelOption),
		extModelsLoaded:          make(map[string]bool),
		extModelsLoading:         make(map[string]bool),
		extModelsFailedAt:        make(map[string]time.Time),
		dismissedSuggestions: make(map[string]bool),
		restartContinueSent:  make(map[string]int64),
		prefetchActive:       make(map[string]bool),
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
		turnStartedAtMs:    make(map[string]int64),
		turnDurationMs:     make(map[string]int64),
		turnCompletedAtMs:  make(map[string]int64),
		turnStatus:         make(map[string]string),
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

func (a *app) ensureAgentLookupMaps() {
	if a == nil {
		return
	}
	sessions := a.agent.index.Sessions
	projects := a.agent.index.Projects
	sFirst, sLast := "", ""
	if len(sessions) > 0 {
		sFirst = sessions[0].ID
		sLast = sessions[len(sessions)-1].ID
	}
	pFirst, pLast := "", ""
	if len(projects) > 0 {
		pFirst = projects[0].ID
		pLast = projects[len(projects)-1].ID
	}
	if a.agent.sessionIdxByID != nil &&
		a.agent.projectIdxByID != nil &&
		a.agent.lookupRev == a.agent.index.Revision &&
		a.agent.lookupSessLen == len(sessions) &&
		a.agent.lookupProjLen == len(projects) &&
		a.agent.lookupSessFirstID == sFirst &&
		a.agent.lookupSessLastID == sLast &&
		a.agent.lookupProjFirstID == pFirst &&
		a.agent.lookupProjLastID == pLast {
		return
	}
	if a.agent.sessionIdxByID == nil {
		a.agent.sessionIdxByID = make(map[string]int, len(sessions))
	} else {
		clear(a.agent.sessionIdxByID)
	}
	for i := range sessions {
		a.agent.sessionIdxByID[sessions[i].ID] = i
	}
	if a.agent.projectIdxByID == nil {
		a.agent.projectIdxByID = make(map[string]int, len(projects))
	} else {
		clear(a.agent.projectIdxByID)
	}
	for i := range projects {
		a.agent.projectIdxByID[projects[i].ID] = i
	}
	a.agent.lookupRev = a.agent.index.Revision
	a.agent.lookupSessLen = len(sessions)
	a.agent.lookupProjLen = len(projects)
	a.agent.lookupSessFirstID = sFirst
	a.agent.lookupSessLastID = sLast
	a.agent.lookupProjFirstID = pFirst
	a.agent.lookupProjLastID = pLast
}

func (a *app) agentFindProject(projectID string) (agentsvc.Project, bool) {
	if projectID == "" {
		return agentsvc.Project{}, false
	}
	a.ensureAgentLookupMaps()
	if idx, ok := a.agent.projectIdxByID[projectID]; ok && idx >= 0 && idx < len(a.agent.index.Projects) && a.agent.index.Projects[idx].ID == projectID {
		return a.agent.index.Projects[idx], true
	}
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
	a.ensureAgentLookupMaps()
	if idx, ok := a.agent.sessionIdxByID[sessionID]; ok && idx >= 0 && idx < len(a.agent.index.Sessions) && a.agent.index.Sessions[idx].ID == sessionID {
		return a.agent.index.Sessions[idx], true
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
	hasPendingBg := false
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
				hasPendingBg = status == "idle" && (s.BackgroundTaskCount > 0 || s.BackgroundWakeupPending)
				if !hasPendingBg {
					s.TurnStartedAt = nil
				}
				if status == "interrupted" || visibleActive || hasPendingBg {
					s.HasUnread = false
				} else if (wasRunning || status == "error") && !s.IsHiddenChild() {
					s.HasUnread = true
				}
			}
			break
		}
	}
	if status != "running" && !hasPendingBg {
		if sv := a.agent.sessions[sessionID]; sv != nil {
			sv.workingNotified = false
		}
		a.clearActivityIfPresent(agentWorkingActivityID(sessionID))
		a.maybeApplyUpdateWhenIdle()
	}
	a.syncMobileLiveActivity()
}

// setAgentSessionBackgroundState updates both the merged agent index and the
// owning host's backing index snapshot so a concurrent rebuildMergedAgentIndex
// triggered by another host cannot clobber background task counts from turn_completed.
func (a *app) setAgentSessionBackgroundState(sessionID string, count int, wakeupPending bool) {
	if sessionID == "" {
		return
	}
	update := func(sessions []agentsvc.Session) {
		for i := range sessions {
			if sessions[i].ID == sessionID {
				sessions[i].BackgroundTaskCount = count
				sessions[i].BackgroundWakeupPending = wakeupPending
				if (count > 0 || wakeupPending) && sessions[i].Status == "idle" {
					sessions[i].Status = "running"
				}
				break
			}
		}
	}
	update(a.agent.index.Sessions)
	ownerSID, _ := splitServerEntityID(sessionID)
	a.gw.mu.Lock()
	if ownerSID == localServerID {
		update(a.gw.localAgentIndex.Sessions)
	} else if st := a.gw.nodes[ownerSID]; st != nil {
		update(st.agentIndex.Sessions)
	}
	a.gw.mu.Unlock()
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
	a.reconcileAgentServerConnected(bootIndex, sameEpoch, true)
}

func (a *app) reconcileAgentServerConnected(bootIndex agentsvc.IndexSnapshot, sameEpoch, refreshRuntimes bool) {
	a.recordLocalAgentIndex(bootIndex)
	for _, sess := range bootIndex.Sessions {
		if sess.HasActiveWork() {
			sv := a.agent.ensureSessionView(sess.ID)
			sv.workingNotified = true
		}
	}
	// Clear the entire attach set because reconnect establishes a fresh ingress
	// WebSocket where both local agentSubs and peerHub remoteSubs start empty.
	clear(a.agent.attached)
	clear(a.agent.skillsLoading)
	clear(a.agent.reqInFlight)
	for id, sv := range a.agent.sessions {
		if sv == nil {
			continue
		}
		sv.stopDetachTimer()
		sv.attachOp++
		sv.attachInFlight = false
		sv.hydrating = false
		if ownerSID, _ := splitServerEntityID(id); ownerSID == localServerID {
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
	if refreshRuntimes {
		a.refreshCodexStatusAsync()
		a.refreshClaudeStatusAsync()
		a.refreshAntigravityStatusAsync()
		a.refreshIntegrationsRuntimesAsync()
		a.refreshAgentExperimentalStatusAsync()
		a.refreshAgentArchivePolicyAsync()
	}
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
	clear(a.agent.attached)
	clear(a.agent.skillsLoading)
	clear(a.agent.reqInFlight)
	a.clearAgentPendingOps()
	a.clearAgentActionNotices()
	for id, sv := range a.agent.sessions {
		if sv == nil {
			continue
		}
		sv.stopDetachTimer()
		sv.attachOp++
		sv.attachInFlight = false
		sv.hydrating = false
		if ownerSID, _ := splitServerEntityID(id); ownerSID == localServerID {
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
				a.gw.mu.RLock()
				prevLocalRev = a.gw.localAgentIndex.Revision
				a.gw.mu.RUnlock()
			}
			if snap.Revision > 0 && snap.Revision < prevLocalRev {
				return false
			}
			a.recordLocalAgentIndex(snap)
			a.pruneStaleBlockSessions()
			a.syncAgentAttachments()
			return true
		}
	case "agent_index_delta":
		var delta agentsvc.IndexDelta
		if json.Unmarshal(raw, &delta) == nil {
			curLocal := a.agent.index
			if a.hasRemoteHosts() {
				a.gw.mu.RLock()
				curLocal = a.gw.localAgentIndex
				a.gw.mu.RUnlock()
			}
			if delta.Revision > 0 && delta.Revision <= curLocal.Revision {
				return false
			}
			next, ok := agentsvc.ApplyIndexDelta(curLocal, delta)
			if !ok {
				a.resyncAgentIndexAsync(localServerID)
				return false
			}
			a.recordLocalAgentIndex(next)
			a.pruneStaleBlockSessions()
			a.syncAgentAttachments()
			return true
		}
	case "agent_session_event":
		var sev agentsvc.SessionEvent
		if json.Unmarshal(raw, &sev) == nil {
			a.applyAgentSessionEvent(sev)
			return a.agentSessionEventRequiresRedraw(sev)
		}
	case "agent_session_events_batch":
		var batch []agentsvc.SessionEvent
		if json.Unmarshal(raw, &batch) == nil {
			needRedraw := false
			for _, sev := range batch {
				a.applyAgentSessionEvent(sev)
				if a.agentSessionEventRequiresRedraw(sev) {
					needRedraw = true
				}
			}
			return needRedraw
		}
	case "agent_title_event":
		var tev agentsvc.TitleEvent
		if json.Unmarshal(raw, &tev) == nil {
			a.handleAgentTitleEvent(tev)
			return true
		}
	case "agent/swarmBoardDelta":
		var notif AgentSwarmBoardDeltaNotification
		if json.Unmarshal(raw, &notif) == nil && notif.SessionID != "" {
			a.applyAgentSwarmBoardDelta(notif.SessionID, notif.Delta)
			return true
		}
	case "worktree_setup_changed":
		var ev struct {
			SessionID string                          `json:"session_id"`
			Snapshot  *agentsvc.WorktreeSetupSnapshot `json:"snapshot"`
		}
		if json.Unmarshal(raw, &ev) == nil && strings.TrimSpace(ev.SessionID) != "" {
			a.setAgentWorktreeSetupSnapshot(ev.SessionID, ev.Snapshot)
			return true
		}
	case "worktree_settings_changed":
		var settings agentsvc.WorktreeSettings
		if json.Unmarshal(raw, &settings) == nil {
			cp := settings
			a.agent.worktreeSettings = &cp
			return true
		}
	case "provider_binary_changed":
		var st agentsvc.CodexBinaryState
		if json.Unmarshal(raw, &st) == nil {
			return a.applyLocalProviderBinaryState(st)
		}
	case "provider_status_changed":
		var snap agentsvc.ProviderStatusSnapshot
		if json.Unmarshal(raw, &snap) == nil {
			return a.applyProviderStatusSnapshot(localServerID, snap)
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
	case "agent_archive_policy_changed":
		var cfg agentsvc.ArchivePolicyConfig
		if json.Unmarshal(raw, &cfg) == nil {
			a.applyAgentArchivePolicy(cfg)
			return true
		}
	case "agent_scheduled_tasks_changed":
		return a.handleScheduledTasksServerEvent(localServerID, raw)
	}
	return false
}

func (a *app) applyProviderStatusSnapshot(serverID string, snap agentsvc.ProviderStatusSnapshot) bool {
	switch agentsvc.NormalizeEngine(snap.Driver) {
	case agentsvc.EngineCodex:
		if st, ok := agentsvc.DecodeProviderStatusDetail[agentsvc.DaemonStatus](snap); ok {
			a.applyCodexStatus(serverID, st)
			return true
		}
	case agentsvc.EngineAntigravity:
		if st, ok := agentsvc.DecodeProviderStatusDetail[agentsvc.AntigravityStatus](snap); ok {
			a.applyAntigravityStatus(serverID, st)
			return true
		}
	case agentsvc.EngineClaude:
		if st, ok := agentsvc.DecodeProviderStatusDetail[agentsvc.ClaudeStatus](snap); ok {
			a.applyClaudeStatus(serverID, st)
			return true
		}
	}
	return false
}

func (a *app) applyLocalProviderBinaryState(st agentsvc.CodexBinaryState) bool {
	switch agentsvc.NormalizeEngine(st.Driver) {
	case agentsvc.EngineCodex:
		a.applyCodexBinaryState(st)
		return true
	case agentsvc.EngineAntigravity:
		a.applyAntigravityBinaryState(st)
		return true
	default:
		if st.Driver != "" {
			a.applyExternalCLIBinaryState(st)
			return true
		}
	}
	return false
}

func (a *app) applyAgentIndex(snap agentsvc.IndexSnapshot) {
	a.agent.index = snap
	a.settings.archiveCache.valid = false
	if len(snap.Profiles) > 0 {
		a.agent.profiles = snap.Profiles
	}
	if a.agent.selectedProjectID != "" {
		if _, ok := a.agentFindProject(a.agent.selectedProjectID); !ok {
			a.agent.selectedProjectID = ""
			a.agent.selectedProjectAuto = false
		}
	}
	if a.agent.selectedProjectID == "" || a.agent.selectedProjectAuto {
		if defProj, ok := a.agentDefaultProject(); ok {
			a.agent.selectedProjectID = defProj.ID
			lastID := a.rememberedNewSessionProjectID()
			a.agent.selectedProjectAuto = !(lastID != "" && defProj.ID == lastID)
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
		prevOrc := sv.orchestrator
		sv.orchestrator = sess.Schedulers.Orchestrator.Clone()
		if sv.orchestrator != nil && prevOrc != nil &&
			strings.EqualFold(sv.orchestrator.Phase, prevOrc.Phase) &&
			len(prevOrc.ActivePlan) > len(sv.orchestrator.ActivePlan) &&
			strings.HasPrefix(prevOrc.ActivePlan, sv.orchestrator.ActivePlan) {
			sv.orchestrator.ActivePlan = prevOrc.ActivePlan
		}
		if sv.orchestrator == nil || !sv.orchestrator.Enabled || !strings.EqualFold(sv.orchestrator.Phase, "execute") {
			sv.orchestratorSoftGateNotice = ""
		}
		if sess.Schedulers.Goal != nil {
			sv.goal = sess.Schedulers.Goal.Clone()
		}
		if sess.Schedulers.Swarm != nil && strings.TrimSpace(sess.Schedulers.Swarm.SwarmID) != "" && sv.swarmBoard == nil && a.hasAttachedServerForSession(sess.ID) {
			a.requestSwarmBoardDeltaOnce(sess.ID, sess.Schedulers.Swarm.SwarmID, 0)
		}
		if sess.Status != "" && !sess.HasActiveWork() {
			sv.workingNotified = false
			a.clearActivityIfPresent(agentWorkingActivityID(sess.ID))
		}
		if sess.Status != "" && sess.Status != "running" {
			sv.compacting = false
			clearAgentSessionRetry(sv)
			// The backend no longer considers this session running, so any
			// in-flight items belong to a turn that ended without a
			// turn_completed event (for example a server restart mid-turn).
			finalizeAgentStaleTurnItemsForSession(sv, sess)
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
	a.flushPendingSessionDeepLink()
	a.syncMobileLiveActivity()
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
	if sess, ok := a.agentFindSession(activeID); ok && sess.HasUnread && !sess.HasActiveWork() {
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
	a.pruneStaleRightPanelSideChats()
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
	prevSessionID := blk.SessionID
	if pv := a.agent.panes[blk.ID]; pv != nil {
		prevSV := a.agent.ensureSessionView(prevSessionID)
		applyAgentPaneDraftToSession(prevSV, pv)
		a.savePersistedPaneDraft(blk, pv, "")
	}
	blk.SessionID = ""
	if pv := a.agent.panes[blk.ID]; pv != nil {
		pv.clearDraftAll()
		// The pane is a draft again; let the next render restore the
		// project's remembered selection instead of keeping the stale
		// binding that would skip the restore.
		pv.composerSelProject = ""
		projID := a.agentDraftProjectIDForPane(blk, pv, "")
		a.restorePersistedUnboundDraftToPane(projID, pv)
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

	if blk.SessionID != sessionID && a.agentVoiceIsActive(blk.ID) {
		a.agentCancelVoiceRecord(blk.ID)
		a.agentCancelVoiceDictation(blk.ID)
	}
	if blk.SessionID != "" && blk.SessionID != sessionID {
		prevSV := a.agent.ensureSessionView(blk.SessionID)
		applyAgentPaneDraftToSession(prevSV, pv)
		a.savePersistedPaneDraft(blk, pv, "")
	} else if blk.SessionID == "" && !pv.creatingSession {
		prevProjID := a.agentDraftProjectIDForPane(blk, pv, "")
		a.savePersistedPaneDraft(blk, pv, prevProjID)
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
		if sid != localServerID {
			a.ensureModelCatalogsForServerAsync(sid)
		}
	} else if draftProjectID != "" {
		sid, _ := splitServerEntityID(draftProjectID)
		blk.ServerID = sid
		if sid != localServerID {
			a.ensureModelCatalogsForServerAsync(sid)
		}
	}
	if sessionID == "" {
		if draftProjectID != "" {
			pv.targetProjectID = draftProjectID
		}
		a.saveComposerSelectionIfChanged(pv)
		pv.composerSelProject = ""
		pv.resetComposerTransientM2()
		pv.clearDraftAll()
		pv.pinnedBottom = true
		pv.holdScrollFrames = 0
		pv.disclosureAnimating = false
		pv.scroll.Y = math.MaxFloat32
		targetProjID := a.agentDraftProjectIDForPane(blk, pv, draftProjectID)
		a.restorePersistedUnboundDraftToPane(targetProjID, pv)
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
		if !sv.hasSavedPaneState {
			a.restorePersistedSessionDraftToView(sessionID, sv)
		}
		if sv.hasSavedPaneState {
			restoreAgentPaneDraftFromSession(pv, sv)
		} else {
			pv.clearDraftAll()
			pv.pinnedBottom = true
			pv.scroll.Y = math.MaxFloat32
		}
		sessKey := agentSessionDraftKey(sessionID)
		pv.draftRestoredKey = sessKey
		pv.lastSyncedDraft = captureComposerDraftSnapshot(sessKey, pv)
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
	if isDraftSideChatBlock(blk) {
		if parent, ok := a.agentFindSession(blk.OwnerSessionID); ok {
			if proj, ok := a.agentFindProject(parent.ProjectID); ok {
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
	return a.agentDefaultProject()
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
	if projSID != localServerID {
		a.ensureModelCatalogsForServerAsync(projSID)
	}
	a.gw.mu.Lock()
	// Switch the sidebar's active project cleanly.
	a.gw.mu.Unlock()
	a.pinOtherUnboundPaneProjects(blockID)
	a.agent.selectedProjectID = projectID
	a.agent.selectedProjectAuto = false
	a.setRememberedNewSessionProjectID(projectID)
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
			wasDraft := blk.SessionID == ""
			oldProjID := ""
			if wasDraft {
				oldProjID = a.agentDraftProjectIDForPane(blk, pv, "")
			}
			hasCarried := agentPaneHasPersistableDraft(pv)
			draft := pv.draft
			draftSandbox := ""
			if wasDraft {
				draftSandbox = pv.sandboxOverride
			}
			atts := cloneAgentStrings(pv.attachments)
			media := cloneAgentMedia(pv.media)
			skills := cloneAgentSkills(pv.selectedSkills)
			mentions := cloneAgentMentions(pv.mentions)
			reqActiveID := pv.reqActiveID
			reqQuestionIdx := pv.reqQuestionIdx
			reqScopeSession := pv.reqScopeSession
			reqDraftAnswers := cloneAgentStringSliceMap(pv.reqDraftAnswers)
			reqOtherSelected := cloneAgentBoolMap(pv.reqOtherSelected)
			reqOtherText := cloneAgentStringMap(pv.reqOtherText)
			reqMultiSelect := cloneAgentBoolMap(pv.reqMultiSelect)
			a.switchChatBlockToDraft(blk, projectID)
			if hasCarried {
				pv.draft = draft
				pv.sandboxOverride = draftSandbox
				pv.attachments = atts
				pv.media = media
				pv.selectedSkills = skills
				pv.mentions = mentions
				pv.reqActiveID = reqActiveID
				pv.reqQuestionIdx = reqQuestionIdx
				pv.reqScopeSession = reqScopeSession
				pv.reqDraftAnswers = reqDraftAnswers
				pv.reqOtherSelected = reqOtherSelected
				pv.reqOtherText = reqOtherText
				pv.reqMultiSelect = reqMultiSelect
				if wasDraft && oldProjID != projectID {
					a.clearPersistedComposerDraftByKey(agentUnboundDraftKey(oldProjID))
				}
				a.savePersistedPaneDraft(blk, pv, projectID)
			} else if draftSandbox != "" {
				pv.sandboxOverride = draftSandbox
			}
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

// agentCachedGitBranchForProject resolves local branches directly from .git/HEAD
// without spawning subprocesses, and returns only the cached branch for remote
// projects so sidebar lists never trigger background fs.git_info storms.
func (a *app) agentCachedGitBranchForProject(proj agentsvc.Project) (string, bool) {
	sid, _ := splitServerEntityID(proj.ID)
	cleanRoot := strings.TrimSpace(proj.RootPath)
	if cleanRoot == "" {
		return "", false
	}
	normSID := normalizeServerID(sid)
	if !a.usesGatewayFS(normSID) {
		return a.agentGitBranchForServer(normSID, cleanRoot)
	}
	if a.agent.gitBranchCache == nil {
		return "", false
	}
	if entry := a.agent.gitBranchCache[qualifyServerEntityID(normSID, cleanRoot)]; entry != nil {
		return entry.branch, entry.isRepo
	}
	return "", false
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
	remoteFS := a.usesGatewayFS(sid)
	cacheKey := qualifyServerEntityID(sid, cleanRoot)
	if a.agent.gitBranchCache == nil {
		a.agent.gitBranchCache = make(map[string]*agentGitBranchEntry)
	}
	entry := a.agent.gitBranchCache[cacheKey]
	now := time.Now()
	if entry != nil {
		if !entry.nextCheckAt.IsZero() && now.Before(entry.nextCheckAt) {
			return entry.branch, entry.isRepo
		}
		ttl := 5 * time.Second
		if remoteFS {
			ttl = 60 * time.Second
		}
		if entry.nextCheckAt.IsZero() && !entry.checkedAt.IsZero() && now.Sub(entry.checkedAt) < ttl {
			return entry.branch, entry.isRepo
		}
	}
	if !a.runtimeReady && !remoteFS {
		branch, isRepo := resolveGitBranchFromDisk(cleanRoot)
		a.agent.gitBranchCache[cacheKey] = &agentGitBranchEntry{
			branch:      branch,
			isRepo:      isRepo,
			checkedAt:   now,
			nextCheckAt: now.Add(5 * time.Second),
		}
		return branch, isRepo
	}
	if remoteFS && !a.hasControlBackendFor(sid) {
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
			var fetchErr error
			if remoteFS || a.hasControlBackendFor(sid) {
				if a.hasControlBackendFor(sid) {
					ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
					var info kongd.FSGitInfoOutput
					_, err := a.callServerNode(ctx, sid, "fs.git_info", kongd.FSGitInfoInput{Path: target, BranchOnly: true}, &info)
					cancel()
					if err == nil {
						branch = info.Branch
						isRepo = info.IsRepo
					} else {
						fetchErr = err
					}
				} else {
					fetchErr = hostNotConnectedError{serverID: sid}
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
				doneAt := time.Now()
				prev := a.agent.gitBranchCache[key]
				if remoteFS && fetchErr != nil {
					fails := 1
					prevBranch := ""
					prevRepo := false
					if prev != nil {
						fails = prev.failCount + 1
						prevBranch = prev.branch
						prevRepo = prev.isRepo
					}
					backoff := 30 * time.Second
					for i := 1; i < fails && backoff < 5*time.Minute; i++ {
						backoff *= 2
					}
					if backoff > 5*time.Minute {
						backoff = 5 * time.Minute
					}
					// Preserve previously known branch on transient remote error/timeout
					// and back off instead of hammering the remote host every 5 seconds.
					a.agent.gitBranchCache[key] = &agentGitBranchEntry{
						branch:      prevBranch,
						isRepo:      prevRepo,
						checkedAt:   doneAt,
						nextCheckAt: doneAt.Add(backoff),
						failCount:   fails,
						loading:     false,
					}
					return
				}
				hadResult := prev != nil && !prev.checkedAt.IsZero()
				changed := (hadResult && (prev.branch != branch || prev.isRepo != isRepo)) || (!hadResult && isRepo)
				nextTTL := 5 * time.Second
				if remoteFS {
					nextTTL = 60 * time.Second
				}
				a.agent.gitBranchCache[key] = &agentGitBranchEntry{
					branch:      branch,
					isRepo:      isRepo,
					checkedAt:   doneAt,
					nextCheckAt: doneAt.Add(nextTTL),
					failCount:   0,
					loading:     false,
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
			if updated := a.agent.gitBranchCache[cacheKey]; updated != nil {
				entry = updated
			}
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
	a.enterPhoneThreadView()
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
		a.agent.selectedProjectAuto = false
	}
	return blk
}

func (a *app) applyCodexStatus(serverID string, st agentsvc.DaemonStatus) {
	sid := normalizeServerID(serverID)
	now := time.Now()
	if sid == localServerID {
		if len(st.Models) == 0 && st.Error != "" && len(a.agent.daemon.Models) > 0 {
			st.Models = a.agent.daemon.Models
		}
		a.agent.daemonErr = ""
		a.agent.daemon = st
		a.agent.daemonLoaded = true
		a.agent.daemonLoading = false
		a.agent.daemonUpdatedAt = now
		return
	}
	a.gw.mu.Lock()
	if cur := a.gw.nodes[sid]; cur != nil {
		if len(st.Models) == 0 && st.Error != "" && len(cur.daemonStatus.Models) > 0 {
			st.Models = cur.daemonStatus.Models
		}
		cur.daemonStatus = st
		cur.daemonLoaded = true
		cur.daemonLoading = false
		cur.daemonUpdatedAt = now
	}
	a.gw.mu.Unlock()
}

func (a *app) codexStatusForServer(serverID string) (agentsvc.DaemonStatus, bool) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.daemon, a.agent.daemonLoaded || len(a.agent.daemon.Models) > 0
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if cur := a.gw.nodes[sid]; cur != nil {
		return cur.daemonStatus, cur.daemonLoaded || len(cur.daemonStatus.Models) > 0
	}
	return agentsvc.DaemonStatus{}, false
}

func (a *app) codexLoadingForServer(serverID string) bool {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.daemonLoading
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if cur := a.gw.nodes[sid]; cur != nil {
		return cur.daemonLoading
	}
	return false
}

func (a *app) codexStatusStaleForServer(serverID string, maxAge time.Duration) bool {
	sid := normalizeServerID(serverID)
	var updatedAt time.Time
	if sid == localServerID {
		updatedAt = a.agent.daemonUpdatedAt
	} else {
		a.gw.mu.RLock()
		if cur := a.gw.nodes[sid]; cur != nil {
			updatedAt = cur.daemonUpdatedAt
		}
		a.gw.mu.RUnlock()
	}
	return updatedAt.IsZero() || time.Since(updatedAt) >= maxAge
}

func (a *app) refreshCodexStatusAsync() {
	a.refreshCodexStatusForServerAsync(localServerID)
}

// ensureModelCatalogsForServerAsync refreshes missing or stale engine model
// catalogs for serverID on demand (when selecting a remote project/session,
// opening the model picker, or reconnecting an active pane's peer).
func (a *app) ensureModelCatalogsForServerAsync(serverID string) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		return
	}
	if cxSt, ok := a.codexStatusForServer(sid); !ok || len(cxSt.Models) == 0 || a.codexStatusStaleForServer(sid, 60*time.Second) {
		a.refreshCodexStatusForServerAsync(sid)
	}
	if agySt, ok := a.antigravityStatusForServer(sid); !ok || !agySt.Account.SignedIn || len(agySt.Models) == 0 || a.antigravityStatusStaleForServer(sid, 60*time.Second) {
		a.refreshAntigravityStatusForServerAsync(sid)
	}
	if clSt, ok := a.claudeStatusForServer(sid); !ok || !clSt.Probed || len(clSt.Models) == 0 {
		a.refreshClaudeStatusForServerAsync(sid, false)
	}
	if sid != localServerID {
		a.ensureExtCLIMaps()
		if !a.agent.extBinariesServerLoaded[sid] {
			a.refreshExternalCLIBinariesForServerAsync(sid)
		}
	}
}

// ensureModelCatalogForScopeAsync triggers a targeted catalog refresh when the
// user switches to an agent tab or Favorites inside the model picker.
func (a *app) ensureModelCatalogForScopeAsync(serverID, scope string) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		return
	}
	switch scope {
	case "", composerScopeFavorites:
		a.ensureModelCatalogsForServerAsync(sid)
	case composerScopeOrchestration:
		return
	case agentsvc.EngineCodex:
		if cxSt, ok := a.codexStatusForServer(sid); !ok || len(cxSt.Models) == 0 || a.codexStatusStaleForServer(sid, 60*time.Second) {
			a.refreshCodexStatusForServerAsync(sid)
		}
	case agentsvc.EngineAntigravity:
		if agySt, ok := a.antigravityStatusForServer(sid); !ok || !agySt.Account.SignedIn || len(agySt.Models) == 0 || a.antigravityStatusStaleForServer(sid, 60*time.Second) {
			a.refreshAntigravityStatusForServerAsync(sid)
		}
	case agentsvc.EngineClaude:
		if clSt, ok := a.claudeStatusForServer(sid); !ok || !clSt.Probed || len(clSt.Models) == 0 {
			a.refreshClaudeStatusForServerAsync(sid, false)
		}
	default:
		if isSecondaryOptionalCLIDriver(scope) {
			a.ensureExtCLIMaps()
			if sid != localServerID && !a.agent.extBinariesServerLoaded[sid] {
				a.refreshExternalCLIBinariesForServerAsync(sid)
			}
			key := a.externalEngineModelsKey(sid, scope)
			if !a.agent.extModelsLoaded[key] && !a.agent.extModelsLoading[key] {
				a.refreshExternalEngineModelsAsync(sid, scope, false)
			}
		}
	}
}

func (a *app) hasOpenPaneForServer(serverID string) bool {
	sid := normalizeServerID(serverID)
	if a == nil || a.layout == nil {
		return false
	}
	for _, blk := range a.layout.Blocks {
		if blk == nil || blk.Kind != blockKindAgentChat {
			continue
		}
		if a.blockWorkspaceServerID(blk) == sid {
			return true
		}
		if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
			if psid, _ := splitServerEntityID(proj.ID); psid == sid {
				return true
			}
		}
	}
	return false
}

func (a *app) refreshCodexStatusForServerAsync(serverID string) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		return
	}
	alreadyHasModels := false
	if sid == localServerID {
		if a.agent.daemonLoading {
			return
		}
		alreadyHasModels = len(a.agent.daemon.Models) > 0
		a.agent.daemonLoading = true
	} else {
		a.gw.mu.Lock()
		cur := a.gw.nodes[sid]
		if cur == nil || cur.daemonLoading {
			a.gw.mu.Unlock()
			return
		}
		alreadyHasModels = len(cur.daemonStatus.Models) > 0
		cur.daemonLoading = true
		a.gw.mu.Unlock()
	}
	gen := a.serverGenFor(sid)
	cachedTimeout := 3 * time.Second
	liveTimeout := 12 * time.Second
	if sid != localServerID {
		cachedTimeout = 8 * time.Second
		liveTimeout = 25 * time.Second
	}
	a.runAgentRPC(func() {
		// Stage 1 (SWR fast path): fetch disk/memory cached Codex models immediately
		// without waiting for codex app-server cold startup when client has no models yet.
		if !alreadyHasModels {
			fastCtx, fastCancel := context.WithTimeout(context.Background(), cachedTimeout)
			var cachedSnap agentsvc.ProviderStatusSnapshot
			_, cacheErr := a.callServerNode(fastCtx, sid, "provider.status", map[string]any{
				"driver": agentsvc.EngineCodex,
				"cached": true,
			}, &cachedSnap)
			fastCancel()
			cached, _ := agentsvc.DecodeProviderStatusDetail[agentsvc.DaemonStatus](cachedSnap)
			if cacheErr == nil && len(cached.Models) > 0 {
				snap := cached
				applyCached := func() {
					if a.serverGenFor(sid) != gen {
						return
					}
					if sid == localServerID {
						if len(a.agent.daemon.Models) == 0 {
							a.agent.daemon = snap
							a.agent.daemonLoaded = true
						}
					} else {
						a.gw.mu.Lock()
						if cur := a.gw.nodes[sid]; cur != nil && len(cur.daemonStatus.Models) == 0 {
							cur.daemonStatus = snap
							cur.daemonLoaded = true
						}
						a.gw.mu.Unlock()
					}
					a.invalidateAllWindows()
				}
				if a.runtimeReady {
					mygo.RunOnMain(applyCached)
				} else {
					applyCached()
				}
			}
		}

		// Stage 2: live provider.status refresh for Codex.
		ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
		defer cancel()
		var liveSnap agentsvc.ProviderStatusSnapshot
		_, err := a.callServerNode(ctx, sid, "provider.status", map[string]any{
			"driver": agentsvc.EngineCodex,
		}, &liveSnap)
		st, _ := agentsvc.DecodeProviderStatusDetail[agentsvc.DaemonStatus](liveSnap)
		apply := func() {
			if a.serverGenFor(sid) != gen {
				if sid != localServerID {
					a.gw.mu.Lock()
					if cur := a.gw.nodes[sid]; cur != nil {
						cur.daemonLoading = false
					}
					a.gw.mu.Unlock()
				}
				return
			}
			if sid == localServerID {
				a.agent.daemonLoading = false
				if err != nil {
					a.agent.daemonErr = err.Error()
				} else {
					a.applyCodexStatus(sid, st)
				}
			} else {
				a.gw.mu.Lock()
				if cur := a.gw.nodes[sid]; cur != nil {
					cur.daemonLoading = false
				}
				a.gw.mu.Unlock()
				if err == nil {
					a.applyCodexStatus(sid, st)
				}
			}
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	})
}

func (a *app) applyAntigravityStatus(serverID string, st agentsvc.AntigravityStatus) {
	sid := normalizeServerID(serverID)
	now := time.Now()
	if sid == localServerID {
		a.agent.antigravity = st
		a.agent.antigravityLoaded = true
		a.agent.antigravityLoading = false
		a.agent.antigravityUpdatedAt = now
		a.agent.antigravityErr = ""
		if st.AuthState.Phase != agentsvc.AntigravityAuthPhaseWaiting && st.AuthState.Phase != agentsvc.AntigravityAuthPhaseVerifying {
			a.agent.antigravityCallbackIn = ""
			a.agent.agySettings.callbackURL = ""
			a.agent.antigravityAutoOpened = ""
		}
		return
	}
	a.gw.mu.Lock()
	if cur := a.gw.nodes[sid]; cur != nil {
		cur.antigravityStatus = st
		cur.antigravityLoaded = true
		cur.antigravityLoading = false
		cur.antigravityUpdatedAt = now
	}
	a.gw.mu.Unlock()
	if st.AuthState.Phase != agentsvc.AntigravityAuthPhaseWaiting && st.AuthState.Phase != agentsvc.AntigravityAuthPhaseVerifying {
		if r := a.remoteDeviceSettings(sid); r != nil {
			r.agyForm.callbackURL = ""
		}
	}
}

func (a *app) antigravityStatusForServer(serverID string) (agentsvc.AntigravityStatus, bool) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.antigravity, a.agent.antigravityLoaded
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if cur := a.gw.nodes[sid]; cur != nil {
		return cur.antigravityStatus, cur.antigravityLoaded
	}
	return agentsvc.AntigravityStatus{}, false
}

func (a *app) antigravityLoadingForServer(serverID string) bool {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.antigravityLoading
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if cur := a.gw.nodes[sid]; cur != nil {
		return cur.antigravityLoading
	}
	return false
}

func (a *app) antigravityStatusStaleForServer(serverID string, maxAge time.Duration) bool {
	sid := normalizeServerID(serverID)
	var updatedAt time.Time
	if sid == localServerID {
		updatedAt = a.agent.antigravityUpdatedAt
	} else {
		a.gw.mu.RLock()
		if cur := a.gw.nodes[sid]; cur != nil {
			updatedAt = cur.antigravityUpdatedAt
		}
		a.gw.mu.RUnlock()
	}
	return updatedAt.IsZero() || time.Since(updatedAt) >= maxAge
}

func (a *app) refreshAntigravityStatusAsync() {
	a.refreshAntigravityStatusForServerAsync(localServerID)
}

func (a *app) refreshAntigravityStatusForServerAsync(serverID string) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		return
	}
	if sid == localServerID {
		if a.agent.antigravityLoading {
			return
		}
		a.agent.antigravityLoading = true
	} else {
		a.gw.mu.Lock()
		cur := a.gw.nodes[sid]
		if cur == nil || cur.antigravityLoading {
			a.gw.mu.Unlock()
			return
		}
		cur.antigravityLoading = true
		a.gw.mu.Unlock()
	}
	gen := a.serverGenFor(sid)
	statusTimeout := 12 * time.Second
	refreshTimeout := 30 * time.Second
	if sid != localServerID {
		statusTimeout = 20 * time.Second
		refreshTimeout = 45 * time.Second
	}
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), statusTimeout)
		defer cancel()
		var stSnap agentsvc.ProviderStatusSnapshot
		_, err := a.callServerNode(ctx, sid, "provider.status", map[string]any{
			"driver": agentsvc.EngineAntigravity,
		}, &stSnap)
		st, _ := agentsvc.DecodeProviderStatusDetail[agentsvc.AntigravityStatus](stSnap)
		// If Antigravity is installed and signed in on this server, but its cold-start
		// in-memory/disk model cache is empty, self-heal via provider.refresh
		// instead of leaving the picker permanently empty. Apply the initial status first
		// (keeping loading=true) and clear antigravityAutoRefreshed if the refresh fails
		// so a transient P2P/Tailscale timeout never locks the server empty.
		shouldAutoDiscover := err == nil && st.Installed && st.Account.SignedIn && len(st.Models) == 0
		resetAutoRefresh := false
		if shouldAutoDiscover {
			alreadyTried := false
			if sid == localServerID {
				alreadyTried = a.agent.antigravityAutoRefreshed
				if !alreadyTried {
					a.agent.antigravityAutoRefreshed = true
				}
			} else {
				a.gw.mu.Lock()
				if cur := a.gw.nodes[sid]; cur != nil && cur.gen == gen {
					alreadyTried = cur.antigravityAutoRefreshed
					if !alreadyTried {
						cur.antigravityAutoRefreshed = true
					}
				} else {
					alreadyTried = true
				}
				a.gw.mu.Unlock()
			}
			if !alreadyTried {
				initialSnap := st
				applyInitial := func() {
					if a.serverGenFor(sid) != gen {
						return
					}
					if sid == localServerID {
						if len(a.agent.antigravity.Models) == 0 {
							a.agent.antigravity = initialSnap
							a.agent.antigravityLoaded = true
						}
					} else {
						a.gw.mu.Lock()
						if cur := a.gw.nodes[sid]; cur != nil && len(cur.antigravityStatus.Models) == 0 {
							cur.antigravityStatus = initialSnap
							cur.antigravityLoaded = true
						}
						a.gw.mu.Unlock()
					}
					a.invalidateAllWindows()
				}
				if a.runtimeReady {
					mygo.RunOnMain(applyInitial)
				} else {
					applyInitial()
				}

				refCtx, refCancel := context.WithTimeout(context.Background(), refreshTimeout)
				var refSnap agentsvc.ProviderStatusSnapshot
				_, refErr := a.callServerNode(refCtx, sid, "provider.refresh", map[string]any{
					"driver":         agentsvc.EngineAntigravity,
					"refresh_models": true,
				}, &refSnap)
				refCancel()
				refreshed, _ := agentsvc.DecodeProviderStatusDetail[agentsvc.AntigravityStatus](refSnap)
				if refErr == nil && (len(refreshed.Models) > 0 || refreshed.Installed) {
					st = refreshed
				}
				if refErr != nil || len(st.Models) == 0 {
					// Allow retry on next open/scope switch instead of staying empty forever.
					resetAutoRefresh = true
				}
			}
		}
		apply := func() {
			if a.serverGenFor(sid) != gen {
				if sid != localServerID {
					a.gw.mu.Lock()
					if cur := a.gw.nodes[sid]; cur != nil {
						cur.antigravityLoading = false
					}
					a.gw.mu.Unlock()
				}
				return
			}
			if sid == localServerID {
				a.agent.antigravityLoading = false
				if resetAutoRefresh {
					a.agent.antigravityAutoRefreshed = false
				}
				if err != nil {
					a.agent.antigravityErr = err.Error()
				} else {
					a.applyAntigravityStatus(sid, st)
				}
			} else {
				a.gw.mu.Lock()
				if cur := a.gw.nodes[sid]; cur != nil {
					cur.antigravityLoading = false
					if resetAutoRefresh {
						cur.antigravityAutoRefreshed = false
					}
				}
				a.gw.mu.Unlock()
				if err == nil {
					a.applyAntigravityStatus(sid, st)
				}
			}
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	})
}

func (sv *agentSessionView) stopDetachTimer() {
	if sv != nil && sv.detachTimer != nil {
		sv.detachTimer.Stop()
		sv.detachTimer = nil
	}
	if sv != nil && sv.attachDebounceTimer != nil {
		sv.attachDebounceTimer.Stop()
		sv.attachDebounceTimer = nil
	}
}

func (a *app) hasInFlightRemoteAttachForServer(ownerSID, excludeSessionID string) bool {
	if normalizeServerID(ownerSID) == localServerID {
		return false
	}
	for id, view := range a.agent.sessions {
		if view == nil || id == excludeSessionID || !view.attachInFlight {
			continue
		}
		if sid, _ := splitServerEntityID(id); sid == ownerSID {
			return true
		}
	}
	return false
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

	if a.isInlineTestGateway() {
		for sid := range a.agent.attached {
			if _, need := desired[sid]; !need {
				sv := a.agent.ensureSessionView(sid)
				sv.stopDetachTimer()
				delete(a.agent.attached, sid)
				sv.attachSeq++
			}
		}
		now := time.Now()
		for sid := range desired {
			sv := a.agent.ensureSessionView(sid)
			sv.lastViewedAt = now
			sv.stopDetachTimer()
			ownerSID, _ := splitServerEntityID(sid)
			if !a.hasControlBackendFor(ownerSID) {
				continue
			}
			a.agent.attached[sid] = true
			if !sv.hydrated || sv.needsHydrate {
				var hyd agentsvc.HydrateResult
				if _, err := a.callAgentRPC(context.Background(), ownerSID, "agent.session.attach", map[string]any{
					"session_id": sid,
					"hydrate":    true,
				}, &hyd); err == nil {
					a.applyAgentHydrateResult(hyd)
				} else {
					sv.hydrateError = true
					sv.turnError = err.Error()
					sv.contentSeq++
					a.invalidateAllWindows()
				}
			}
		}
		return
	}

	if a.runtimeReady {
		for _, sid := range a.selectHotSessionsToDetach(desired) {
			sv := a.agent.ensureSessionView(sid)
			sv.stopDetachTimer()
			delete(a.agent.attached, sid)
			sv.attachSeq++
			a.agentDetachSession(sid)
		}
	} else {
		for sid := range a.agent.attached {
			if _, need := desired[sid]; !need {
				sv := a.agent.ensureSessionView(sid)
				sv.stopDetachTimer()
				delete(a.agent.attached, sid)
				sv.attachSeq++
				a.agentDetachSession(sid)
			}
		}
	}

	now := time.Now()
	for sid := range desired {
		sv := a.agent.ensureSessionView(sid)
		sv.lastViewedAt = now
		sv.stopDetachTimer()
		if !sv.hydrated {
			// Stateless client hydrates directly from authoritative server state (zero local session_cache disk files).
		}
		if a.agent.attached[sid] {
			if sv.hydrated && !sv.hydrating {
				a.agentScheduleAutoItemPulls(sid, sv)
			}
			continue
		}
		ownerSID, _ := splitServerEntityID(sid)
		if !a.hasControlBackendFor(ownerSID) {
			if a.runtimeReady && ownerSID != localServerID {
				a.wakeIdleRemoteHostConnect(ownerSID)
			}
			continue
		}
		a.agent.attached[sid] = true
		sv.attachSeq++
		hydrate := !sv.hydrated || sv.needsHydrate
		if a.runtimeReady && ownerSID != localServerID && hydrate && a.hasInFlightRemoteAttachForServer(ownerSID, sid) {
			sessionID := sid
			seq := sv.attachSeq
			gen := a.serverGenFor(ownerSID)
			if !sv.hydrated {
				sv.hydrating = true
				sv.contentSeq++
				a.invalidateAllWindows()
			}
			sv.attachDebounceTimer = time.AfterFunc(remoteAgentSwitchDebounce, func() {
				mygo.RunOnMain(func() {
					view := a.agent.ensureSessionView(sessionID)
					view.attachDebounceTimer = nil
					if a.serverGenFor(ownerSID) != gen || !a.agent.attached[sessionID] || view.attachSeq != seq {
						return
					}
					a.agentAttachSession(sessionID, !view.hydrated || view.needsHydrate)
				})
			})
			continue
		}
		a.agentAttachSession(sid, hydrate)
	}
}

func (a *app) agentDetachSession(sessionID string) {
	if sessionID == "" {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if !a.hasControlBackendFor(ownerSID) {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.attachInFlight {
		return
	}
	sv.attachInFlight = true
	sv.attachOp++
	op := sv.attachOp
	gen := a.serverGenFor(ownerSID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, _ = a.callAgentRPC(ctx, ownerSID, "agent.session.detach", map[string]any{"session_id": sessionID}, nil)
		a.runHubUIUpdate(func() {
			view := a.agent.ensureSessionView(sessionID)
			if view.attachOp != op {
				return
			}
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
// Both initial hydration and subsequent re-attach sync retry automatically with
// a short backoff so a cold codex app-server, a just-restarted Kong server, or a
// transient remote-relay stall recovers without user action.
func (a *app) agentAttachSession(sessionID string, hydrate bool) {
	if sessionID == "" {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if !a.hasControlBackendFor(ownerSID) {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.attachInFlight {
		return
	}
	sv.attachInFlight = true
	sv.attachOp++
	op := sv.attachOp
	seq := sv.attachSeq
	hasAfterSeq := !hydrate && sv.hydrated
	afterSeq := sv.lastSeq
	knownTurns := buildKnownTurnFingerprints(sv)
	clearedBanner := false
	if sv.hydrateError || sv.hydrateAttempt >= agentAttachMaxAttempts {
		// A fresh attach (reselected session or manual retry) gets a full retry
		// budget and clears any stale attach-failure banner.
		sv.hydrateAttempt = 0
		if sv.hydrateError {
			sv.hydrateError = false
			sv.turnError = ""
			sv.contentSeq++
			clearedBanner = true
		}
	}
	if hydrate && !sv.hydrated {
		sv.hydrating = true
		sv.contentSeq++
		a.invalidateAllWindows()
	} else if clearedBanner {
		a.invalidateAllWindows()
	}
	gen := a.serverGenFor(ownerSID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentAttachTimeoutForServer(ownerSID))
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
		if len(knownTurns) > 0 {
			reqParams["known_turns"] = knownTurns
		}
		_, rpcGen, err := a.callAgentRPCWithGeneration(ctx, ownerSID, "agent.session.attach", reqParams, &res)
		a.runHubUIUpdate(func() {
			view := a.agent.ensureSessionView(sessionID)
			if view.attachOp != op {
				return
			}
			view.attachInFlight = false
			expectedGen := gen
			if ownerSID != localServerID && rpcGen != 0 {
				expectedGen = rpcGen
			}
			if a.serverGenFor(ownerSID) != expectedGen {
				view.hydrating = false
				return
			}
			stillAttached := a.agent.attached[sessionID]
			if err != nil {
				if !stillAttached {
					view.hydrating = false
					a.agentDetachSession(sessionID)
					a.invalidateAllWindows()
					return
				}
				a.agentAttachFailed(sessionID, hydrate, err)
				return
			}
			wasHydrateError := view.hydrateError
			view.hydrateAttempt = 0
			view.hydrateError = false
			view.hydrating = false
			if wasHydrateError {
				view.turnError = ""
				view.contentSeq++
			}
			// Always cache a successfully downloaded hydrate/replay result even if
			// the user switched away while it was in flight so switching back is instant.
			if hydrate || (hasAfterSeq && !res.Replayed) || len(res.Turns) > 0 || res.SupplementalItems != nil || res.Truncated || res.IncrementalPrefixTurns > 0 {
				a.applyAgentHydrateResult(res)
				a.invalidateAllWindows()
			} else {
				// Replaying buffered session events catches up the chat timeline;
				// preserve the authoritative index entry so historical turn_completed
				// events cannot temporarily flip sidebar Running/Recents state.
				savedIdx := -1
				var savedSess agentsvc.Session
				for i := range a.agent.index.Sessions {
					if a.agent.index.Sessions[i].ID == sessionID {
						savedIdx = i
						savedSess = a.agent.index.Sessions[i]
						break
					}
				}
				replayedAny := false
				a.agent.replayingEvents++
				for _, rev := range res.ReplayedEvents {
					a.applyAgentSessionEvent(rev)
					replayedAny = true
				}
				a.agent.replayingEvents--
				if savedIdx >= 0 && savedIdx < len(a.agent.index.Sessions) && a.agent.index.Sessions[savedIdx].ID == sessionID {
					a.agent.index.Sessions[savedIdx] = savedSess
				}
				if a.applyAgentAttachResult(sessionID, res) || replayedAny || wasHydrateError {
					a.invalidateAllWindows()
				}
			}
			if !stillAttached {
				a.agentDetachSession(sessionID)
				return
			}
			if view.attachSeq != seq && (!view.hydrated || view.needsHydrate) {
				a.agentAttachSession(sessionID, true)
			}
		})
	}()
}

func isPermanentAgentAttachError(err error) bool {
	var apiErr *kongd.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status == 400 || apiErr.Status == 404
	}
	return false
}

// codexAttachFailed keeps the session usable through automatic retries and turns
// the failure into an actionable banner with a manual retry after the last attempt.
func (a *app) agentAttachFailed(sessionID string, hydrate bool, err error) {
	sv := a.agent.ensureSessionView(sessionID)
	if _, stillAttached := a.agent.attached[sessionID]; !stillAttached {
		sv.hydrating = false
		a.invalidateAllWindows()
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if ownerSID != localServerID && !a.hasControlBackendFor(ownerSID) {
		// The remote host is currently disconnected or reconnecting; the composer
		// banner already communicates host connectivity and reconnect re-attaches.
		delete(a.agent.attached, sessionID)
		sv.hydrating = false
		sv.contentSeq++
		a.invalidateAllWindows()
		return
	}
	if isPermanentAgentAttachError(err) {
		sv.hydrateAttempt = agentAttachMaxAttempts
	} else {
		sv.hydrateAttempt++
	}
	if sv.hydrateAttempt >= agentAttachMaxAttempts {
		sv.hydrating = false
		sv.hydrateError = true
		sv.turnError = a.formatAppError(err)
		sv.contentSeq++
		a.recordDiag("session", "hydrate_failed", map[string]any{
			"session_id": sessionID,
			"attempts":   sv.hydrateAttempt,
			"hydrated":   sv.hydrated,
			"error":      err.Error(),
		})
		a.invalidateAllWindows()
		return
	}
	sv.contentSeq++
	a.invalidateAllWindows()
	gen := a.serverGenFor(ownerSID)
	seq := sv.attachSeq
	delay := time.Duration(sv.hydrateAttempt) * agentAttachRetryDelay
	time.AfterFunc(delay, func() {
		mygo.RunOnMain(func() {
			if a.serverGenFor(ownerSID) != gen {
				return
			}
			view := a.agent.ensureSessionView(sessionID)
			if _, stillAttached := a.agent.attached[sessionID]; !stillAttached || view.attachSeq != seq {
				view.hydrating = false
				a.invalidateAllWindows()
				return
			}
			if !a.hasControlBackendFor(ownerSID) {
				view.hydrating = false
				if ownerSID != localServerID {
					delete(a.agent.attached, sessionID)
				}
				a.invalidateAllWindows()
				return
			}
			a.agentAttachSession(sessionID, hydrate || !view.hydrated || view.needsHydrate)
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
	if !a.hasControlBackendFor(ownerSID) {
		// Keep the banner until the connection is back and hydration can
		// actually run again; reconnect re-attaches automatically.
		if ownerSID == localServerID && platformDesktop {
			a.connectServerAsync()
		} else if ownerSID != localServerID {
			a.connectRemoteHostAsync(ownerSID)
		}
		return
	}
	if a.isInlineTestGateway() {
		sv.hydrateAttempt = 0
		sv.hydrateError = false
		sv.turnError = ""
		sv.contentSeq++
		a.syncAgentAttachments()
		a.invalidateAllWindows()
		return
	}
	sv.hydrateAttempt = 0
	sv.hydrateError = false
	sv.turnError = ""
	sv.attachSeq++
	sv.contentSeq++
	a.agent.attached[sessionID] = true
	a.agentAttachSession(sessionID, true)
	a.invalidateAllWindows()
}

// agentForceRefreshSession forces a full server fetch of the latest messages and
// state for sessionID, then clears cached layout/markdown state and re-renders
// the timeline from the authoritative response.
func (a *app) agentForceRefreshSession(sessionID string) {
	if sessionID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.forceRefreshing {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if !a.hasControlBackendFor(ownerSID) {
		sv.needsHydrate = true
		sv.hydrateAttempt = 0
		sv.hydrateError = false
		sv.turnError = ""
		sv.contentSeq++
		if ownerSID == localServerID && platformDesktop {
			a.connectServerAsync()
		} else if ownerSID != localServerID {
			a.connectRemoteHostAsync(ownerSID)
		}
		a.invalidateAllWindows()
		return
	}
	if a.isInlineTestGateway() {
		sv.hydrateAttempt = 0
		sv.hydrateError = false
		sv.turnError = ""
		var hyd agentsvc.HydrateResult
		_, err := a.callAgentRPC(context.Background(), ownerSID, "agent.session.refresh", map[string]any{
			"session_id": sessionID,
		}, &hyd)
		if err != nil {
			sv.hydrateError = true
			sv.turnError = a.formatAppError(err)
			sv.contentSeq++
			a.invalidateAllWindows()
			return
		}
		a.applyAgentHydrateResultWithMode(hyd, true)
		a.invalidateAllWindows()
		return
	}

	sv.attachInFlight = true
	sv.forceRefreshing = true
	sv.attachOp++
	sv.attachSeq++
	op := sv.attachOp
	sv.hydrateAttempt = 0
	sv.hydrateError = false
	sv.turnError = ""
	sv.needsHydrate = false
	sv.contentSeq++
	a.agent.attached[sessionID] = true
	a.invalidateAllWindows()

	gen := a.serverGenFor(ownerSID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentAttachTimeoutForServer(ownerSID))
		defer cancel()
		var res agentsvc.HydrateResult
		_, rpcGen, err := a.callAgentRPCWithGeneration(ctx, ownerSID, "agent.session.refresh", map[string]any{
			"session_id": sessionID,
		}, &res)
		if err != nil && agentErrIsMethodNotFound(err) {
			res = agentsvc.HydrateResult{}
			_, rpcGen, err = a.callAgentRPCWithGeneration(ctx, ownerSID, "agent.session.attach", map[string]any{
				"session_id": sessionID,
				"hydrate":    true,
			}, &res)
		}
		mygo.RunOnMain(func() {
			view := a.agent.ensureSessionView(sessionID)
			if view.attachOp != op {
				return
			}
			view.attachInFlight = false
			view.forceRefreshing = false
			expectedGen := gen
			if ownerSID != localServerID && rpcGen != 0 {
				expectedGen = rpcGen
			}
			if a.serverGenFor(ownerSID) != expectedGen {
				view.hydrating = false
				a.invalidateAllWindows()
				return
			}
			if !a.agent.attached[sessionID] {
				view.hydrating = false
				a.agentDetachSession(sessionID)
				a.invalidateAllWindows()
				return
			}
			if err != nil {
				a.agentAttachFailed(sessionID, true, err)
				return
			}
			view.hydrateAttempt = 0
			view.hydrateError = false
			view.hydrating = false
			a.applyAgentHydrateResultWithMode(res, true)
			a.invalidateAllWindows()
		})
	}()
}

func (sv *agentSessionView) resetRenderCaches() {
	if sv == nil {
		return
	}
	sv.renderEpoch++
	sv.turnMetaCacheSeq = 0
	sv.cachedTurnsSeq = 0
	sv.cachedDisplayTurns = nil
	sv.cachedTurnLabels = nil
	sv.cachedTraceSeq = 0
	sv.cachedTraceSummary = nil
	sv.cachedTraceGroups = nil
	clear(sv.toolCompactHeights)
	clear(sv.userMsgMeasured)
	clear(sv.userMsgOverflow)
	clear(sv.diagTraceSig)
	clear(sv.diagStaleTools)
}

func (a *app) isSessionDisplayedInAnyPane(sessionID string) bool {
	if a == nil || sessionID == "" || a.layout == nil {
		return false
	}
	for _, blk := range a.layout.Blocks {
		if blk != nil && blk.SessionID == sessionID {
			return true
		}
	}
	return false
}

func (a *app) resetSessionPaneRenderCaches(sessionID string) {
	if sessionID == "" {
		return
	}
	var blocks map[string]*UIBlock
	if a.layout != nil {
		blocks = a.layout.Blocks
	}
	for blockID, pv := range a.agent.panes {
		if pv == nil {
			continue
		}
		matches := pv.lastSessionID == sessionID
		if !matches && blocks != nil {
			if blk := blocks[blockID]; blk != nil && blk.SessionID == sessionID {
				matches = true
			}
		}
		if !matches {
			continue
		}
		clear(pv.turnHeights)
		clear(pv.turnHeightSegCounts)
		clear(pv.codeLinkCache)
		pv.mdOptsKeyLight = agentMdOptsKey{}
		pv.mdOptsKeyDark = agentMdOptsKey{}
		pv.traceMdOptsKeyLight = agentMdOptsKey{}
		pv.traceMdOptsKeyDark = agentMdOptsKey{}
		pv.cardMdOptsKeyLight = agentMdOptsKey{}
		pv.cardMdOptsKeyDark = agentMdOptsKey{}
		pv.lastMaxY = 0
	}
}

func (a *app) agentPaneHasComposerContent(blockID string) bool {
	if blockID == "" {
		return false
	}
	pv := a.agent.panes[blockID]
	if pv == nil {
		return false
	}
	return strings.TrimSpace(pv.draft) != "" ||
		len(pv.attachments) > 0 ||
		len(pv.media) > 0 ||
		len(pv.selectedSkills) > 0 ||
		len(pv.mentions) > 0
}

func (a *app) agentCanRetryTurnError(blk *UIBlock, sessionID string, sv *agentSessionView) bool {
	if sv == nil || sv.turnError == "" || sv.hydrating {
		return false
	}
	if sv.hydrateError {
		return true
	}
	if sv.attachInFlight {
		return false
	}
	if a.runtimeReady && !a.agent.attached[sessionID] {
		return true
	}
	if sv.status == "running" || sv.activeTurnID != "" {
		return false
	}
	if sess, ok := a.agentFindSession(sessionID); ok && sess.IsProviderNativeSubagent() {
		return false
	}
	if blk != nil && blk.SessionID == sessionID {
		if a.agentPaneHasComposerContent(blk.ID) {
			return true
		}
		if canResume, _, _ := a.agentSessionResumeState(blk, sv); canResume {
			return true
		}
	}
	return false
}

// agentRetryTurnError handles the Retry button on the bottom error banner for
// both session attach/hydrate failures and failed turns so a session never gets
// stranded on an unrecoverable error banner.
func (a *app) agentRetryTurnError(blockID, sessionID string) {
	if sessionID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.hydrating {
		return
	}
	if sv.hydrateError {
		sv.attachInFlight = false
		a.agentRetryHydrateSession(sessionID)
		return
	}
	if sv.attachInFlight {
		return
	}
	if a.runtimeReady && !a.agent.attached[sessionID] {
		a.agentRetryHydrateSession(sessionID)
		return
	}
	if sv.status == "running" || sv.activeTurnID != "" {
		return
	}
	if sess, ok := a.agentFindSession(sessionID); ok && sess.IsProviderNativeSubagent() {
		return
	}
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil || blk.SessionID != sessionID {
		a.agentRetryHydrateSession(sessionID)
		return
	}
	if a.agentPaneHasComposerContent(blockID) {
		pv := a.agent.ensurePaneView(blockID)
		if pv.transBusy {
			return
		}
		text := pv.draft
		sv.turnError = ""
		sv.contentSeq++
		a.agentSubmitOrSteerMode(blockID, text, false)
		a.invalidateAllWindows()
		return
	}
	if canResume, _, _ := a.agentSessionResumeState(blk, sv); canResume {
		a.agentResumeSession(blockID, a.msg().AgentContinuePrompt())
		return
	}
	a.agentRetryHydrateSession(sessionID)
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
	if !a.hasControlBackendFor(ownerSID) {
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
		_, err := a.callAgentRPC(ctx, ownerSID, "agent.session.older_turns", map[string]any{
			"session_id":     sessionID,
			"before_turn_id": before,
		}, &res)
		finish := func() {
			view := a.agent.ensureSessionView(sessionID)
			view.olderBusy = false
			if a.serverGenFor(ownerSID) != gen {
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
	sv.olderDeferredActiveTurnID = ""
	sess, _ := a.agentFindSession(sessionID)
	seen := make(map[string]bool, len(sv.items))
	for _, existing := range sv.items {
		if existing != nil && existing.ID != "" {
			seen[existing.ID] = true
		}
	}
	added := make([]*agentRenderItem, 0, len(res.Turns)*2)
	for _, t := range res.Turns {
		if t.TurnID != "" && t.StartedAtMs > 0 {
			if sv.turnStartedAtMs == nil {
				sv.turnStartedAtMs = make(map[string]int64)
			}
			sv.turnStartedAtMs[t.TurnID] = t.StartedAtMs
		}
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
	if len(added) == 0 {
		if !res.HasMore && sv.activeTurnID != "" && sv.oldestLoadedTurnID == sv.activeTurnID {
			sv.olderDeferredActiveTurnID = sv.activeTurnID
		} else {
			sv.truncated = res.HasMore
			sv.olderDeferredActiveTurnID = ""
		}
		sv.contentSeq++
		a.invalidateAllWindows()
		return
	}
	sv.truncated = res.HasMore
	sv.olderDeferredActiveTurnID = ""
	sv.items = append(added, sv.items...)
	sv.rebuildItemIndexes()
	sv.contentSeq++
	a.agentScheduleAutoItemPulls(sessionID, sv)
	a.markAgentPanesPrependAnchor(sessionID)
	a.invalidateAllWindows()
}

func (sv *agentSessionView) olderAutoDeferred() bool {
	return sv != nil && sv.olderDeferredActiveTurnID != "" && sv.activeTurnID != "" && sv.olderDeferredActiveTurnID == sv.activeTurnID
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
	if !a.hasControlBackendFor(ownerSID) {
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
		_, err := a.callAgentRPC(ctx, ownerSID, "agent.session.turn_items", map[string]any{
			"session_id":     sessionID,
			"turn_id":        turnID,
			"before_item_id": beforeItemID,
		}, &res)
		finish := func() {
			view := a.agent.ensureSessionView(sessionID)
			curOm := view.turnOmitted[turnID]
			if curOm != nil {
				curOm.Busy = false
			}
			if a.serverGenFor(ownerSID) != gen {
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
	if !a.hasControlBackendFor(ownerSID) {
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
			_, pullErr = a.callAgentRPC(ctx, ownerSID, "agent.session.item_detail", map[string]any{
				"session_id": sessionID,
				"turn_id":    effTurnID,
				"item_id":    itemID,
				"offset":     offset,
				"max_bytes":  chunkSize,
			}, &chunkRes)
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
			if a.serverGenFor(ownerSID) != gen {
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
		if strings.TrimSpace(src.Text) != "" && src.ExtensionOverlays != nil {
			if ov := src.ExtensionOverlays[translationPluginID]; ov != nil && ov.Kind == "user_translation" {
				preferText = !assistantCitationProviderForm(src.Text) || assistantCitationProviderForm(dst.Text)
			} else {
				preferText = agentPreferIncomingUserText(dst.Text, src.Text)
			}
		} else {
			preferText = agentPreferIncomingUserText(dst.Text, src.Text)
		}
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
	if len(src.ExtensionOverlays) > 0 {
		if dst.ExtensionOverlays == nil {
			dst.ExtensionOverlays = make(map[string]*agentsvc.TurnItemOverlay, len(src.ExtensionOverlays))
		}
		for k, v := range src.ExtensionOverlays {
			if v != nil {
				dst.ExtensionOverlays[k] = v.Clone()
			}
		}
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
	if src.ScheduledTaskID != "" {
		dst.ScheduledTaskID = src.ScheduledTaskID
	}
	if src.ScheduledTaskTitle != "" {
		dst.ScheduledTaskTitle = src.ScheduledTaskTitle
	}
	if src.FreshContext {
		dst.FreshContext = true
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
	a.applyAgentHydrateResultWithOptions(res, false, false)
}

func (a *app) applyAgentHydrateResultWithMode(res agentsvc.HydrateResult, force bool) {
	a.applyAgentHydrateResultWithOptions(res, force, false)
}

func (a *app) applyAgentHydrateResultWithOptions(res agentsvc.HydrateResult, force, fromDiskCache bool) {
	if res.Session.ID == "" {
		return
	}
	sv := a.agent.ensureSessionView(res.Session.ID)
	beforeItems := len(sv.items)
	prevItems := sv.items
	prevTruncated := sv.truncated
	prevOldestTurnID := sv.oldestLoadedTurnID
	hasEarlier := agentHydrateHasEarlierTurns(res)
	incrementalNoChange := !force && res.IncrementalPrefixTurns > 0 && len(res.Turns) == 0 && len(sv.items) > 0
	supplemental := res.SupplementalItems != nil && len(res.Turns) == 0
	sv.hydrated = true
	sv.sideChatCompletedTurnID = ""
	if res.Session.SideChat != nil {
		sv.sideChatCompletedTurnID = res.Session.SideChat.CompletedTurnID
	}
	sv.needsHydrate = false
	sv.hydrating = false
	sv.forceRefreshing = false
	sv.hydrateAttempt = 0
	sv.hydrateError = false
	sv.olderBusy = false
	sv.olderError = false
	sv.olderDeferredActiveTurnID = ""
	if supplemental && res.LastSeq < sv.lastSeq {
		// Stream events can arrive while a refresh is in flight. Apply any
		// missing durable items without rolling back the stream cursor or status.
		if sv.mergeSupplementalHistory(res.SupplementalItems) {
			sv.contentSeq++
		}
		a.recordAgentHydrateDiag(res, sv, beforeItems, true)
		return
	}
	if incrementalNoChange || supplemental {
		sv.truncated = prevTruncated
		sv.oldestLoadedTurnID = prevOldestTurnID
	} else if len(res.Turns) > 0 {
		sv.truncated = hasEarlier
		sv.oldestLoadedTurnID = firstAgentTurnID(res.Turns)
	} else if hasEarlier {
		sv.truncated = true
	} else {
		sv.truncated = false
	}
	if force {
		sv.lastSeq = res.LastSeq
		for i := range a.agent.index.Sessions {
			if a.agent.index.Sessions[i].ID == res.Session.ID {
				a.agent.index.Sessions[i] = res.Session
				break
			}
		}
	} else if res.LastSeq > sv.lastSeq {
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
	if force && res.Session.Schedulers.Swarm != nil && strings.TrimSpace(res.Session.Schedulers.Swarm.SwarmID) != "" {
		sv.swarmBoard = nil
		sv.swarmDeltaLastAfterSeq = 0
		sv.swarmDeltaRequestedZero = false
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
	attachChanged := a.applyAgentAttachResult(res.Session.ID, res)

	if supplemental {
		attachChanged = sv.mergeSupplementalHistory(res.SupplementalItems) || attachChanged
	}
	if supplemental || (!force && len(res.Turns) == 0 && len(sv.items) > 0) {
		// Preserve locally streamed/optimistic items if backend hasn't flushed turn to disk yet,
		// or when server confirmed via IncrementalPrefixTurns that cached turns are already identical.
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
			itTrim := strings.TrimSpace(agentUserMessageText(it.Text, res.Session))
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
				sameTurnRootUser := cand.Phase != "steer" && it.Phase != "steer" && turnID != "" && cand.TurnID == turnID
				if itTrim != "" && strings.TrimSpace(cand.Text) != "" && !sameTurnRootUser && !agentUserItemMatchesOptimisticText(cand.Text, itTrim, it.ExtensionOverlays, res.Session) {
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
	// re-hydrate or turn-level incremental sync returns only the newest suffix.
	preservedOlderTurns := make(map[string]bool)
	if !force && len(prevItems) > 0 && len(res.Turns) > 0 && (hasEarlier || res.IncrementalPrefixTurns > 0) {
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
		if t.TurnID != "" {
			if sv.turnStatus == nil {
				sv.turnStatus = make(map[string]string)
			}
			if t.Status != "" {
				sv.turnStatus[t.TurnID] = t.Status
			}
		}
		if t.TurnID != "" && t.StartedAtMs > 0 {
			if sv.turnStartedAtMs == nil {
				sv.turnStartedAtMs = make(map[string]int64)
			}
			sv.turnStartedAtMs[t.TurnID] = t.StartedAtMs
		}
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
			var prev *agentRenderItem
			if !force {
				prev = matchPrevItem(t.TurnID, matchItem)
			}
			itemText := matchItem.Text
			ri := agentRenderItemFromHydrate(t, it, itemText)
			if prev != nil {
				if prev.uiKey != "" {
					ri.uiKey = prev.uiKey
				}
				if prev.SentAtMs > 0 && ri.SentAtMs <= 0 && ri.Kind == "user" {
					ri.SentAtMs = prev.SentAtMs
				}
				if prev.StartedAtMs > 0 && ri.StartedAtMs <= 0 {
					ri.StartedAtMs = prev.StartedAtMs
				}
				if prev.CompletedAtMs > 0 && ri.CompletedAtMs <= 0 {
					ri.CompletedAtMs = prev.CompletedAtMs
				}
				if prev.DurationMs > 0 && ri.DurationMs <= 0 {
					ri.DurationMs = prev.DurationMs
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
				if len(prev.ExtensionOverlays) > 0 {
					if ri.ExtensionOverlays == nil {
						ri.ExtensionOverlays = make(map[string]*agentsvc.TurnItemOverlay, len(prev.ExtensionOverlays))
					}
					for k, ov := range prev.ExtensionOverlays {
						if ov != nil && ri.ExtensionOverlays[k] == nil {
							ri.ExtensionOverlays[k] = ov.Clone()
						}
					}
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
				sv.promptSuggestion = nil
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
	if len(hydratedSchedEvents) > 0 || force {
		sv.schedulerEvents = hydratedSchedEvents
	}
	sv.pendingItemApprovals = nil
	recomputeAgentBackgroundRunningTools(sv)
	// Persisted turns can still carry "running" items when the server died
	// mid-turn; settle them against the authoritative session status.
	finalizeAgentStaleTurnItemsForSession(sv, res.Session)
	if force {
		sv.resetRenderCaches()
		a.resetSessionPaneRenderCaches(res.Session.ID)
	}
	sv.contentSeq++
	if !fromDiskCache {
		if a.agentSessionVisible(res.Session.ID) {
			a.agentScheduleAutoItemPulls(res.Session.ID, sv)
		}
	}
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
	var sentAt int64
	if it.Kind == "user" {
		sentAt = it.StartedAtMs
		if sentAt <= 0 {
			sentAt = t.StartedAtMs
		}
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
		ScheduledTaskID:     it.ScheduledTaskID,
		ScheduledTaskTitle:  it.ScheduledTaskTitle,
		FreshContext:        it.FreshContext,
		DetailTruncated:     it.DetailTruncated,
		HasDetail:           it.HasDetail,
		SchedulerEvent:      cloneSchedulerEventMeta(it.SchedulerEvent),
		ArtifactCard:        it.ArtifactCard.Clone(),
		ExtensionEvent:      it.ExtensionEvent.Clone(),
		ExtensionOverlays:   agentsvc.CloneOverlayMap(it.ExtensionOverlays),
	}
}

// Merge by durable item ID. Existing provider rows keep their order and their
// local streaming state, even when a manual refresh has no provider history.
func (sv *agentSessionView) mergeSupplementalHistory(entries []agentsvc.SupplementalHistoryItem) bool {
	if len(entries) == 0 {
		return false
	}
	changed := false
	var added []*agentRenderItem
	for _, entry := range entries {
		it := entry.Item
		if it.ID == "" || (it.ArtifactCard == nil && it.ExtensionEvent == nil) {
			continue
		}
		if existing := sv.lookupRenderItem("", it.ID); existing != nil {
			if existing.Kind != it.Kind || (existing.ArtifactCard != nil && it.ArtifactCard != nil &&
				existing.ArtifactCard.UpdatedAtMs > it.ArtifactCard.UpdatedAtMs) {
				continue
			}
			if existing.Text == it.Text && existing.Status == it.Status &&
				reflect.DeepEqual(existing.ArtifactCard, it.ArtifactCard) && reflect.DeepEqual(existing.ExtensionEvent, it.ExtensionEvent) {
				continue
			}
			existing.Text, existing.Status = it.Text, it.Status
			existing.ArtifactCard, existing.ExtensionEvent = it.ArtifactCard.Clone(), it.ExtensionEvent.Clone()
			changed = true
			continue
		}
		row := agentRenderItemFromHydrate(agentsvc.HydrateTurn{TurnID: entry.TurnID}, it, it.Text)
		sv.indexRenderItem(row)
		added = append(added, row)
	}
	if len(added) == 0 {
		return changed
	}

	// Bound each insertion to its original turn when that turn is loaded.
	// Items delivered between turns are placed by their creation timestamp.
	type span struct{ start, end int }
	spans := make(map[string]*span)
	for i, row := range sv.items {
		if row == nil || row.TurnID == "" {
			continue
		}
		r := spans[row.TurnID]
		if r == nil {
			r = &span{start: i}
			spans[row.TurnID] = r
		}
		r.end = i + 1
	}
	at := func(row *agentRenderItem) int64 {
		return max(row.SentAtMs, row.StartedAtMs, row.CompletedAtMs)
	}
	slices.SortStableFunc(added, func(a, b *agentRenderItem) int { return cmp.Compare(at(a), at(b)) })
	before := make(map[int][]*agentRenderItem)
	outside := &span{end: len(sv.items)}
	for _, row := range added {
		r, knownTurn := spans[row.TurnID]
		if !knownTurn {
			r = outside
		}
		pos := r.end
		if timestamp := at(row); timestamp > 0 {
			for i := r.start; i < r.end; i++ {
				other := sv.items[i]
				if other != nil && (!knownTurn || other.Kind != "user" || other.Phase == "steer") && at(other) > timestamp {
					pos = i
					break
				}
			}
			r.start = pos
		}
		before[pos] = append(before[pos], row)
	}
	merged := make([]*agentRenderItem, 0, len(sv.items)+len(added))
	for i, row := range sv.items {
		merged = append(merged, before[i]...)
		merged = append(merged, row)
	}
	sv.items = append(merged, before[len(sv.items)]...)
	return true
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
	sv.cacheDirty = true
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
		a.syncMobileLiveActivity()
		return
	case "request_resolved":
		a.applyAgentRequestResolved(sv, ev)
		a.syncMobileLiveActivity()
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
	case agentsvc.SessionEventArtifactNotified, agentsvc.SessionEventExtensionEvent:
		a.applyAgentExtensionTimelineEvent(sv, ev)
		return
	case agentsvc.SessionEventExtensionOverlay:
		a.applyAgentExtensionOverlayEvent(sv, ev)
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
			sess, hasSess := a.agentFindSession(ev.SessionID)
			if txt != "" && tid != "" && sv.activeTurnID == "" && sv.status != "running" && !(hasSess && sess.HasActiveWork()) && !sv.interrupted && sv.status != "error" && (sv.latestTurnID == "" || sv.latestTurnID == tid) {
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
		nowMs := time.Now().UnixMilli()
		ri := &agentRenderItem{
			ID:     itemID,
			TurnID: turnID,
			Kind:   kind,
			Status: "running",
		}
		if kind == "user" {
			ri.SentAtMs = nowMs
		} else {
			ri.StartedAtMs = nowMs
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
			if sv.turnStartedAtMs == nil {
				sv.turnStartedAtMs = make(map[string]int64)
			}
			if sv.turnStartedAtMs[ev.TurnID] <= 0 {
				sv.turnStartedAtMs[ev.TurnID] = time.Now().UnixMilli()
			}
		}
		sv.promptSuggestion = nil
		sv.turnError = ""
		sv.interrupted = false
		shouldNotifyWorking := a.agent.replayingEvents == 0 && !sv.workingNotified
		sv.status = "running"
		a.setAgentSessionStatus(ev.SessionID, "running", "")
		if shouldNotifyWorking && a.notifyAgentTurnStarted(ev.SessionID) {
			sv.workingNotified = true
		}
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
				if ri.SentAtMs <= 0 {
					if sess, ok := a.agentFindSession(ev.SessionID); ok && sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 && (ev.TurnID == "" || sv.activeTurnID == "" || ev.TurnID == sv.activeTurnID) {
						ri.SentAtMs = *sess.TurnStartedAt
					} else {
						ri.SentAtMs = time.Now().UnixMilli()
					}
				}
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
		ri.Background = false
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
		if ri.Kind == "assistant" || ri.Kind == "commentary" {
			a.observeCompletedTurnItemForTranslation(ev.SessionID, "", sv, ri)
		}
		if ri.Kind == "thought" {
			a.recordAgentThoughtCompletedDiag(sv, ev, ri, thoughtWasRunning)
		} else if a.isSessionDisplayedInAnyPane(ev.SessionID) {
			ownerSID, _ := splitServerEntityID(ev.SessionID)
			a.invalidateImageThumbFreshnessForServer(ownerSID)
		}
		a.settleOvertakenAgentThoughts(sv, ev)

	case "turn_completed":
		if a.isSessionDisplayedInAnyPane(ev.SessionID) {
			ownerSID, _ := splitServerEntityID(ev.SessionID)
			a.invalidateImageThumbFreshnessForServer(ownerSID)
		}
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
			completedAtMs := ev.CompletedAtMs
			if completedAtMs <= 0 {
				completedAtMs = time.Now().UnixMilli()
			}
			sv.turnCompletedAtMs[ev.TurnID] = completedAtMs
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
			sv.turnErrorResetAt = strings.TrimSpace(ev.ResetAt)
			a.recordDiag("session", "turn_error", map[string]any{
				"session_id": ev.SessionID,
				"turn_id":    ev.TurnID,
				"status":     ev.Status,
				"error":      ev.Error,
				"reset_at":   ev.ResetAt,
			})
		} else if ev.Status != "failed" {
			sv.turnError = ""
			sv.turnErrorResetAt = ""
		} else {
			lastErr = sv.turnError
		}
		if ev.BackgroundTaskCount > 0 || ev.BackgroundWakeupPending || !ev.WillContinue {
			a.setAgentSessionBackgroundState(ev.SessionID, ev.BackgroundTaskCount, ev.BackgroundWakeupPending)
		}
		if ev.WillContinue || (nextSessStatus == "idle" && (ev.BackgroundTaskCount > 0 || ev.BackgroundWakeupPending)) {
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
		if ev.TurnID != "" {
			if sv.turnStatus == nil {
				sv.turnStatus = make(map[string]string)
			}
			if ev.Status != "" {
				sv.turnStatus[ev.TurnID] = ev.Status
			} else {
				sv.turnStatus[ev.TurnID] = "completed"
			}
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
			if ev.RetryAttempt > 0 {
				attempt = ev.RetryAttempt
			}
			if ev.RetryMaxAttempts > 0 {
				maxAttempts = ev.RetryMaxAttempts
			}
			if ev.WillRetry || (isReconnect && (sv.status == "running" || sv.activeTurnID != "")) {
				sv.retryNotice = ev.Error
				sv.retryAttempt = attempt
				sv.retryMax = maxAttempts
				sv.retryDelayMs = ev.RetryDelayMs
				a.recordDiag("session", "reconnecting", map[string]any{
					"session_id": ev.SessionID,
					"turn_id":    ev.TurnID,
					"attempt":    attempt,
					"max":        maxAttempts,
					"delay_ms":   ev.RetryDelayMs,
					"will_retry": ev.WillRetry,
					"detail":     ev.Error,
				})
			} else {
				clearAgentSessionRetry(sv)
				if sv.activeTurnID == "" {
					sv.compacting = false
				}
				sv.turnError = ev.Error
				sv.turnErrorResetAt = strings.TrimSpace(ev.ResetAt)
				a.recordDiag("session", "error", map[string]any{
					"session_id": ev.SessionID,
					"turn_id":    ev.TurnID,
					"error":      ev.Error,
					"reset_at":   ev.ResetAt,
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
			if existing.StartedAtMs <= 0 && ti.StartedAtMs > 0 {
				existing.StartedAtMs = ti.StartedAtMs
			}
			if existing.CompletedAtMs <= 0 && ti.CompletedAtMs > 0 {
				existing.CompletedAtMs = ti.CompletedAtMs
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
			if ti.Status == "failed" || ti.Status == "interrupted" || ti.Status == "completed" {
				if ti.Status == "failed" || ti.Status == "interrupted" {
					if existing.Status == "" || existing.Status == "running" || existing.Status == "completed" {
						existing.Status = ti.Status
					}
				} else if existing.Status == "" || existing.Status == "running" {
					existing.Status = "completed"
				}
				existing.Completed = true
				existing.Background = false
				if len(sv.diagStaleTools) > 0 {
					delete(sv.diagStaleTools, existing.ID)
				}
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
			if len(ti.ExtensionOverlays) > 0 {
				if existing.ExtensionOverlays == nil {
					existing.ExtensionOverlays = make(map[string]*agentsvc.TurnItemOverlay, len(ti.ExtensionOverlays))
				}
				for k, ov := range ti.ExtensionOverlays {
					if ov != nil {
						existing.ExtensionOverlays[k] = ov.Clone()
					}
				}
			}
			applyPendingItemApproval(sv, existing)
			if existing.Kind == "user" {
				a.bindRealUserItemOverlay(ev.SessionID, existing)
			}
			if (existing.Kind == "assistant" || existing.Kind == "commentary") && existing.Completed {
				a.observeCompletedTurnItemForTranslation(ev.SessionID, "", sv, existing)
			}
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
		var sentAtMs int64
		if ti.Kind == "user" {
			sentAtMs = ti.StartedAtMs
			if sentAtMs <= 0 {
				sentAtMs = turnStartMs
			}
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
			SentAtMs:            sentAtMs,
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
			ScheduledTaskID:     ti.ScheduledTaskID,
			ScheduledTaskTitle:  ti.ScheduledTaskTitle,
			FreshContext:        ti.FreshContext,
			ExtensionOverlays:   agentsvc.CloneOverlayMap(ti.ExtensionOverlays),
		}
		if ri.Kind == "compaction" && ri.Completed {
			noteAgentClientCompactionCompleted(sv, ri)
		}
		applyPendingItemApproval(sv, ri)
		sv.items = slices.Insert(sv.items, insIdx, ri)
		sv.indexRenderItem(ri)
		if ri.Kind == "user" {
			a.bindRealUserItemOverlay(ev.SessionID, ri)
		}
		if (ri.Kind == "assistant" || ri.Kind == "commentary") && ri.Completed {
			a.observeCompletedTurnItemForTranslation(ev.SessionID, "", sv, ri)
		}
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
	if it.Completed {
		return false
	}
	return it.Status == "" || it.Status == "running"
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
		stepAt := it.StartedAtMs
		if stepAt <= 0 {
			stepAt = it.SentAtMs
		}
		if it.Kind == "thought" && !it.Completed && completedLater {
			it.Completed = true
			if it.Status == "" || it.Status == "running" {
				it.Status = "completed"
			}
			// The next item starting is the closest evidence of when this thought
			// ended. Without that timestamp keep the duration unknown rather than
			// reporting the whole gap as thinking time.
			if it.DurationMs <= 0 && stepAt > 0 && nextAt > stepAt && nextAt <= now.UnixMilli() {
				it.DurationMs = nextAt - stepAt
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
		nextAt = stepAt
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
	return finalizeAgentStaleTurnItemsWithBg(sv, sessionStatus, true)
}

func finalizeAgentStaleTurnItemsForSession(sv *agentSessionView, sess agentsvc.Session) bool {
	preserveBg := true
	driver := strings.ToLower(strings.TrimSpace(sess.UserSelection.Driver))
	if th, ok := sess.ActiveThread(); ok && strings.TrimSpace(th.Driver) != "" {
		driver = strings.ToLower(strings.TrimSpace(th.Driver))
	}
	if sess.Status == "idle" &&
		(driver == agentsvc.DriverACP || driver == agentsvc.DriverClaude) &&
		sess.BackgroundTaskCount == 0 && !sess.BackgroundWakeupPending {
		preserveBg = false
	}
	return finalizeAgentStaleTurnItemsWithBg(sv, sess.Status, preserveBg)
}

func finalizeAgentStaleTurnItemsWithBg(sv *agentSessionView, sessionStatus string, preserveBackgroundOnIdle bool) bool {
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
		// Background commands survive a normally completed turn when the
		// backend may still be running them; interrupted, errored, or
		// background-empty idle sessions settle their leftovers instead.
		if sessionStatus == "idle" && preserveBackgroundOnIdle && agentItemBackgroundRunning(it) {
			continue
		}
		it.Completed = true
		it.Background = false
		if it.Status == "" || it.Status == "running" {
			it.Status = itemStatus
		}
		if len(sv.diagStaleTools) > 0 {
			delete(sv.diagStaleTools, it.ID)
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
	videoExts := []string{"mp4", "mov", "m4v", "webm", "mkv", "avi", "mpg", "mpeg", "3gp", "ogv", "m2ts"}
	audioExts := []string{"wav", "mp3", "m4a", "aac", "ogg", "oga", "flac", "webm", "opus", "mpga", "mpeg"}
	docCodeExts := []string{
		"pdf", "txt", "md", "markdown", "json", "jsonl", "yaml", "yml", "toml", "xml", "csv", "tsv", "log",
		"go", "py", "js", "jsx", "ts", "tsx", "rs", "java", "kt", "swift", "c", "h", "cpp", "hpp", "cc",
		"cs", "rb", "php", "sh", "zsh", "bash", "sql", "html", "css", "scss", "proto", "diff", "patch", "env", "ini", "conf",
	}
	allExts := make([]string, 0, len(imageExts)+len(videoExts)+len(audioExts)+len(docCodeExts))
	seen := make(map[string]struct{}, len(imageExts)+len(videoExts)+len(audioExts)+len(docCodeExts))
	for _, group := range [][]string{imageExts, videoExts, audioExts, docCodeExts} {
		for _, ext := range group {
			if _, ok := seen[ext]; ok {
				continue
			}
			seen[ext] = struct{}{}
			allExts = append(allExts, ext)
		}
	}
	return []mygo.FileFilter{
		{
			Name:       tx.AgentFilterAllSupported(),
			Extensions: allExts,
			MIMETypes:  []string{"image/*", "video/*", "audio/*", "text/*"},
		},
		{
			Name:       tx.AgentFilterImages(),
			Extensions: imageExts,
			MIMETypes:  []string{"image/*"},
		},
		{
			Name:       tx.FilePreviewVideoTitle(),
			Extensions: videoExts,
			MIMETypes:  []string{"video/*"},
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

func agentAttachmentOpenFilters(tx locales.Messages, desktop bool) []mygo.FileFilter {
	// Mobile document pickers (iOS UIDocumentPickerViewController, Android ACTION_OPEN_DOCUMENT)
	// cannot fall back to an "All Files" dropdown when given a strict extension allowlist,
	// so passing nil unlocks every file type (archives, Office docs, extensionless files, etc.).
	if !desktop {
		return nil
	}
	return agentAttachmentFileFilters(tx)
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
	filters := agentAttachmentOpenFilters(tx, a.isDesktopPlatform())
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
	if sid != localServerID && a.hasControlBackendFor(sid) {
		return sid
	}
	for _, host := range a.remoteHostsSnapshot() {
		if !host.Disabled && a.hasControlBackendFor(host.ID) {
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
	gen := a.serverGenFor(localServerID)
	a.runAgentRPC(func() {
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
		a.agentRunMain(func() {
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
			a.agent.selectedProjectAuto = false
			a.setRememberedNewSessionProjectID(out.Project.ID)
			if bindSessionIntoBlockID != "" {
				a.agentSelectProjectForPane(bindSessionIntoBlockID, out.Project.ID)
			} else {
				a.invalidateAllWindows()
			}
		})
	})
}

func (a *app) agentRemoveProject(projectID string) {
	sid, _ := splitServerEntityID(projectID)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.project.remove", map[string]any{"project_id": projectID}, &out)
		a.agentRunMain(func() {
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
	})
}

func (a *app) agentSetProjectPinned(projectID string, pinned bool) {
	if projectID == "" {
		return
	}
	sid, _ := splitServerEntityID(projectID)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.project.pin", map[string]any{
			"project_id": projectID,
			"pinned":     pinned,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen || err != nil {
				return
			}
			a.recordServerAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
		})
	})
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
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.project.scripts.set", map[string]any{
			"project_id": projectID,
			"scripts":    scripts,
		}, &out)
		a.agentRunMain(func() {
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
	})
}

func (a *app) agentSetSessionPinned(sessionID string, pinned bool) {
	if sessionID == "" {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.pin", map[string]any{
			"session_id": sessionID,
			"pinned":     pinned,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen || err != nil {
				return
			}
			a.recordServerAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
		})
	})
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
	found, prevSettled, prevPinned, prevPinOrder := applyLocal()
	if found {
		a.invalidateAllWindows()
	}
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.settle", map[string]any{
			"session_id": sessionID,
			"settled":    settled,
		}, &out)
		a.agentRunMain(func() {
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
	})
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
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.pin_move", map[string]any{
			"session_id": sessionID,
			"delta":      delta,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen || err != nil {
				return
			}
			a.recordServerAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
		})
	})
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
	if runtime.GOOS == "darwin" && !a.hasCreationProject() && matches(virtualCreation) {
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
	if a.usesPhoneSessionRoot() {
		a.phoneOnSessionList = true
	} else if a.compactWorkspace {
		a.compactSidebarOpen = true
	} else if a.collapsed {
		a.toggleSidebar()
	}
	a.agent.searchPendingFocus = true
	a.agent.searchHandle.Focus()
	a.invalidateAllWindows()
	return true
}

func isLocalAgentProjectID(projectID string) bool {
	sid, _ := splitServerEntityID(projectID)
	return sid == localServerID
}

func (a *app) firstLocalUserProject(inScope func(string) bool) (agentsvc.Project, bool) {
	userProjs := a.agentUserProjects()
	for _, proj := range userProjs {
		if isLocalAgentProjectID(proj.ID) && !proj.IsCreation() && (inScope == nil || inScope(proj.ID)) {
			return proj, true
		}
	}
	for _, proj := range userProjs {
		if isLocalAgentProjectID(proj.ID) && (inScope == nil || inScope(proj.ID)) {
			return proj, true
		}
	}
	return agentsvc.Project{}, false
}

func (a *app) agentDefaultProject() (agentsvc.Project, bool) {
	if lastID := a.rememberedNewSessionProjectID(); lastID != "" {
		if proj, ok := a.agentFindProject(lastID); ok {
			return proj, true
		}
	}
	if proj, ok := a.firstLocalUserProject(nil); ok {
		return proj, true
	}
	if userProjs := a.agentUserProjects(); len(userProjs) > 0 {
		return userProjs[0], true
	}
	return agentsvc.Project{}, false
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
	if defProj, ok := a.agentDefaultProject(); ok {
		a.agentCreateSession(defProj.ID, "")
		return
	}
	a.agentOpenProjectPicker("")
}

func (a *app) agentPreferredNewSessionProject() (agentsvc.Project, bool) {
	inScope := func(projectID string) bool {
		sid, _ := splitServerEntityID(projectID)
		return a.agentIsMachineInScope(sid) && a.agentIsProjectInScope(projectID)
	}

	if len(a.agent.projectFilterIDs) == 1 {
		for pid := range a.agent.projectFilterIDs {
			if proj, ok := a.agentFindProject(pid); ok && inScope(proj.ID) {
				return proj, true
			}
		}
	}

	var activeTermProj agentsvc.Project
	var hasActiveTermProj bool
	var activeChatBlk *UIBlock
	if wl := a.ensureLayout(); wl != nil {
		if win := wl.activeWindow(); win != nil {
			blk := wl.Blocks[win.FocusedBlockID]
			if blk != nil && blk.Kind == blockKindTerminal && blk.ProjectID != "" {
				if proj, ok := a.agentFindProject(blk.ProjectID); ok && inScope(proj.ID) {
					activeTermProj, hasActiveTermProj = proj, true
				}
			}
			if blk == nil || blk.Kind != blockKindAgentChat {
				blk = a.primaryChatBlockInWindow(win)
			}
			activeChatBlk = blk
		}
	}

	// Keep New Session inside Creation Mode when invoked from an active Creation Mode session.
	if activeChatBlk != nil && activeChatBlk.SessionID != "" {
		if sess, ok := a.agentFindSession(activeChatBlk.SessionID); ok {
			if proj, ok := a.agentFindProject(sess.ProjectID); ok && proj.IsCreation() && inScope(proj.ID) {
				return proj, true
			}
		}
	}

	// Prefer the user's last explicitly chosen New Session project when in scope.
	if lastID := a.rememberedNewSessionProjectID(); lastID != "" && inScope(lastID) {
		if proj, ok := a.agentFindProject(lastID); ok {
			return proj, true
		}
	}

	// Default to a local project when no prior choice has been recorded.
	if hasActiveTermProj && isLocalAgentProjectID(activeTermProj.ID) {
		return activeTermProj, true
	}
	if activeChatBlk != nil {
		if proj, ok := a.agentPaneProject(activeChatBlk); ok && inScope(proj.ID) && isLocalAgentProjectID(proj.ID) {
			return proj, true
		}
	}
	if a.agent.selectedProjectID != "" && inScope(a.agent.selectedProjectID) && isLocalAgentProjectID(a.agent.selectedProjectID) {
		if proj, ok := a.agentFindProject(a.agent.selectedProjectID); ok {
			return proj, true
		}
	}
	if proj, ok := a.firstLocalUserProject(inScope); ok {
		return proj, true
	}

	// Fallback when no local project is available in scope (e.g. remote-only or remote machine filter).
	if hasActiveTermProj {
		return activeTermProj, true
	}
	if activeChatBlk != nil {
		if proj, ok := a.agentPaneProject(activeChatBlk); ok && inScope(proj.ID) {
			return proj, true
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
	if blk != nil && blk.Kind == blockKindRightPanel {
		if scBlk := a.activeRightPanelSideChatBlock(blk); scBlk != nil && scBlk.SessionID != "" {
			blk = scBlk
		}
	}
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
	pv.modelOverride = ""
	pv.effortOverride = ""
	pv.pendingOrchestrationID = ""
	pv.cosmos = cosmosDirectorState{}
	pv.emptyFluid = onboardingFluidState{}
	pv.targetProjectID = projectID
	a.agent.selectedProjectID = projectID
	a.agent.selectedProjectAuto = false
	a.enterPhoneThreadView()
	a.recordWorkspaceNav()
	a.syncAgentAttachments()
	pv.composerHandle.Focus()
	a.invalidateAllWindows()
}

func (a *app) agentRenameSession(sessionID, title string) {
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.rename", map[string]any{
			"session_id": sessionID,
			"title":      title,
		}, &out)
		a.agentRunMain(func() {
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
	})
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
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.regenerate_title", map[string]any{
			"session_id": sessionID,
		}, &out)
		a.agentRunMain(func() {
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
	})
}

func (a *app) agentArchiveSession(sessionID string) {
	a.agentStopAllAudioAndRecording()
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.archive", map[string]any{"session_id": sessionID}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.queueErrorToast(err)
				return
			}
			a.agentCleanupSessionPastedImages(sessionID)
			a.deletePersistedSessionDrafts(sessionID)
			a.closeTerminalsForSession(sessionID)
			a.recordServerAgentIndex(sid, out.Index)
			a.pruneStaleBlockSessions()
			a.syncAgentAttachments()
			a.invalidateAllWindows()
		})
	})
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
	a.bindCreatedAgentSessionAndStartTurnM2WithAttachAndResult(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier, atts, media, skills, mentions, sess, snap, alreadyAttached, lastSeq, prebuiltOpt, false, "")
}

func (a *app) bindCreatedAgentSessionAndStartTurnM2WithAttachAndResult(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier string, atts []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput, sess agentsvc.Session, snap agentsvc.IndexSnapshot, alreadyAttached bool, lastSeq uint64, prebuiltOpt *agentRenderItem, turnStarted bool, startedTurnID string) {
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
	a.agent.selectedProjectAuto = false
	a.setRememberedNewSessionProjectID(projectID)
	a.agentEnsureProjectRevealed(projectID)
	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydrated = true
	sv.needsHydrate = false
	if lastSeq > sv.lastSeq {
		sv.lastSeq = lastSeq
	}
	if alreadyAttached {
		ownerSID, _ := splitServerEntityID(sess.ID)
		if a.hasControlBackendFor(ownerSID) {
			a.agent.attached[sess.ID] = true
		}
	}
	if blockID != "" {
		if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID == "" {
			if pv != nil {
				pv.draft = ""
				pv.attachments = nil
				pv.media = nil
				pv.selectedSkills = nil
				pv.mentions = nil
			}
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
	if turnStarted {
		sv.turnError = ""
		sv.hydrateError = false
		sv.hydrateAttempt = 0
		sv.interrupted = false
		if startedTurnID != "" {
			hasServerUser := false
			for _, it := range sv.items {
				if it != nil && it.Kind == "user" && !it.optimistic {
					hasServerUser = true
					break
				}
			}
			if !hasServerUser {
				optItem := prebuiltOpt
				if optItem == nil {
					cleanMedia, cleanAtts := agentNormalizeMediaAndAttachments(media, atts)
					cleanSkills := agentCleanSkills(skills)
					cleanMentions := agentPruneMentions(prompt, mentions)
					optItem = a.newOptimisticAgentUserItem(prompt, strings.TrimSpace(prompt), cleanAtts, cleanMedia, cleanSkills, cleanMentions)
				}
				if optItem.ExtensionOverlays != nil && optItem.ExtensionOverlays[translationPluginID] != nil {
					ov := optItem.ExtensionOverlays[translationPluginID]
					a.persistTranslationOverlayAsync(sess.ID, "", a.userOverlayContentHash(ov, prompt), *ov)
				} else {
					a.attachAndPersistPendingUserOverlay(sess.ID, blockID, prompt, optItem)
				}
				optItem.TurnID = startedTurnID
				sv.items = append(sv.items, optItem)
				sv.indexRenderItem(optItem)
				sv.contentSeq++
			} else if uOv := a.consumePendingUserOverlay(sess.ID, blockID, prompt); uOv != nil {
				boundID := ""
				for _, it := range sv.items {
					if it != nil && it.Kind == "user" && !it.optimistic && strings.TrimSpace(it.Text) == strings.TrimSpace(prompt) {
						if it.ExtensionOverlays == nil {
							it.ExtensionOverlays = make(map[string]*agentsvc.TurnItemOverlay, 1)
						}
						it.ExtensionOverlays[translationPluginID] = uOv.Clone()
						boundID = it.ID
						sv.contentSeq++
						break
					}
				}
				a.persistTranslationOverlayAsync(sess.ID, boundID, a.userOverlayContentHash(uOv, prompt), *uOv)
			}
			if sv.activeTurnID == "" && (sv.status == "" || sv.status == "running") {
				sv.activeTurnID = startedTurnID
				if sv.status == "" && (sess.Status == "" || sess.Status == "running") {
					sv.status = "running"
				}
			}
			if pv != nil {
				pv.pinnedBottom = true
				pv.holdScrollFrames = 0
				pv.scroll.Y = math.MaxFloat32
			}
		} else {
			a.finishAgentGoalCommand(sess.ID, prompt, sv)
		}
		a.invalidateAllWindows()
	} else if pendingOrch == orchestrationIDOrchestrator {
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
		if blockID != "" {
			if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID == sess.ID {
				a.savePersistedPaneDraft(blk, pv, "")
			}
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
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := a.callAgentRPC(ctx, sid, "agent.turn.interrupt", map[string]any{"session_id": sessionID}, nil)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen || err == nil {
				return
			}
			a.agent.ensureSessionView(sessionID).turnError = err.Error()
			a.showAgentActionFailure(sessionID, err.Error())
			a.invalidateAllWindows()
		})
	})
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

func (a *app) configureAgentMarkdownLinks(opts *markdown.Options, pv *agentPaneView, c *ui.Context, blockID, serverID, projectRoot string, remoteFS bool, tx locales.Messages) {
	services := c.Services()
	dark := c.Theme().Dark
	p := a.themePalette(dark, uiColors(dark))
	sid := normalizeServerID(serverID)
	if sid == localServerID && serverID == "" {
		sid = a.blockWorkspaceServerIDByID(blockID)
	}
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
	a.configureMarkdownRichTokens(opts, getServices, getTx, dark, p)
	opts.LinkIcon = func(dest string, size float32) (markdown.InlineObject, bool) {
		return agentMarkdownFileLinkIcon(dest, projectRoot, size, dark, p)
	}
	opts.LinkColor = func(dest string) (ui.Color, bool) {
		return agentMarkdownFileLinkColor(dest, projectRoot, dark, p)
	}
	opts.OnLink = func(dest string) {
		if dest == "" {
			return
		}
		services := getServices()
		if a.openAgentRyugiArtifactLink(blockID, sid, dest) {
			services.Invalidate()
			return
		}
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
			if pv.codeLinkCacheRoot != projectRoot || pv.codeLinkCacheRemoteFS != remoteFS || pv.codeLinkCacheServerID != sid {
				clear(pv.codeLinkCache)
				pv.codeLinkCacheRoot = projectRoot
				pv.codeLinkCacheRemoteFS = remoteFS
				pv.codeLinkCacheServerID = sid
			}
			if cached, ok := pv.codeLinkCache[code]; ok {
				return cached.url, cached.ok
			}
		}
		target, ok := resolveInlineCodeFileTarget(code, projectRoot, nil)
		if !ok {
			if pv != nil {
				a.cacheAgentCodeLink(pv, code, "", false)
			}
			return "", false
		}
		exists, pending := a.agentCachedFileExistsForServer(sid, target.Path)
		encoded := ""
		if exists {
			encoded = encodeFilePreviewURL(target)
		}
		if pv != nil && !pending {
			a.cacheAgentCodeLink(pv, code, encoded, exists)
		}
		return encoded, exists
	}
	opts.LinkMenu = func(m *ui.Menu, dest string) {
		services := getServices()
		curTx := getTx()
		if target, ok := parseFilePreviewTarget(dest, projectRoot); ok {
			if m.Item(curTx.FilePreviewOpenSplit()).Chosen() {
				a.openFilePreviewFromBlock(blockID, projectRoot, target)
				services.Invalidate()
			}
			if !remoteFS && a.isDesktopPlatform() {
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
				if a.openAgentRyugiArtifactLink(blockID, sid, dest) {
					services.Invalidate()
				} else if a.runtimeReady {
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
		var localClient *kongd.Client
		if sid == localServerID && a.server.connected {
			localClient = a.activeKongdClient()
		}
		opts.LoadImage = a.newMarkdownImageLoader(sid, localClient, projectRoot, remoteFS)
		a.configureMarkdownMediaBlock(opts, sid, blockID, projectRoot, remoteFS)
	}
}

func acquireAgentMarkdownOptionsSlot(slot **markdown.Options, cachedKey *agentMdOptsKey, blockID, serverID, projectRoot string, remoteFS, wrapCode bool) *markdown.Options {
	if *slot == nil || (cachedKey.inited && (cachedKey.blockID != blockID || cachedKey.serverID != serverID || cachedKey.projectRoot != projectRoot || cachedKey.remoteFS != remoteFS)) {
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
		th.TableBorder = text.Alpha(0.12)
		th.TableHeader = text.Alpha(0.072)
		th.TableStripe = text.Alpha(0.012)
	} else {
		th.TableBorder = text.Alpha(0.11)
		th.TableHeader = text.Alpha(0.048)
		th.TableStripe = text.Alpha(0.008)
	}
	th.TableRadius = 10
	th.TableFillWidth = !compactViewport && !compactExcerpt
	switch {
	case compactExcerpt:
		th.TableRadius = 7
		th.TableCellPadding = [2]float32{0.50, 0.34}
		th.TableMaxColumn = 13.5
	case compactViewport:
		th.TableRadius = 8
		th.TableCellPadding = [2]float32{0.62, 0.44}
		th.TableMaxColumn = 14.5
	default:
		th.TableCellPadding = [2]float32{0.95, 0.72}
		th.TableMaxColumn = 18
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
	serverID := normalizeServerID(a.blockWorkspaceServerIDByID(blockID))
	remoteFS := a.usesGatewayFS(serverID)
	key := agentMdOptsKey{
		inited:      true,
		dark:        t.Dark,
		uiFont:      a.uiFontFamily(),
		monoFont:    a.monoFontFamily(),
		fontSize:    a.contentFontSize(),
		lineHeight:  a.proseLineHeight(),
		blockID:     blockID,
		serverID:    serverID,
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
		opts = acquireAgentMarkdownOptionsSlot(slot, cachedKey, blockID, serverID, projectRoot, remoteFS, false)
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
	codeBg := p.Text.Alpha(0.052)
	ruleCol := p.Text.Alpha(0.10)
	if t.Dark {
		codeBg = p.Text.Alpha(0.095)
		ruleCol = p.Text.Alpha(0.12)
	}
	opts.Theme = &markdown.Theme{
		Font:                key.uiFont,
		CodeFont:            key.monoFont,
		FontSize:            key.fontSize,
		LineHeight:          key.lineHeight,
		CodeLineHeight:      max(1.25, key.lineHeight-0.07),
		CodeSize:            0.87,
		Text:                p.Text,
		Strong:              p.Text,
		StrongWeight:        600,
		Muted:               tones.Secondary,
		Link:                p.Accent.Mix(p.Text, 0.12),
		LinkWeight:          500,
		Code:                p.Text.Alpha(0.88),
		CodeBackground:      codeBg,
		CodeBlockBackground: tones.CardBg,
		CodeBlockBorder:     tones.CardBorder,
		CodeBlockRadius:     12,
		CodeBlockPadding:    0.86,
		BlockSpacing:        0.74,
		ItemSpacing:         0.34,
		ListIndent:          1.48,
		Rule:                ruleCol,
		QuoteBar:            p.Accent.Alpha(0.55),
		QuoteText:           tones.Secondary,
		Headings: [6]markdown.HeadingStyle{
			{Size: 1.30, Weight: 600, Color: p.Text, Top: 1.25, Bottom: 0.42},
			{Size: 1.18, Weight: 600, Color: p.Text, Top: 1.15, Bottom: 0.38},
			{Size: 1.08, Weight: 600, Color: p.Text, Top: 1.00, Bottom: 0.32},
			{Size: 1.02, Weight: 600, Color: p.Text, Top: 0.80, Bottom: 0.24},
			{Size: 0.98, Weight: 500, Color: p.Text, Top: 0.64, Bottom: 0.20},
			{Size: 0.94, Weight: 500, Color: tones.Secondary, Top: 0.54, Bottom: 0.18},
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
		opts.Code = map[string]func(*ui.Context, *markdown.CodeBlockView){
			"mermaid": func(mc *ui.Context, b *markdown.CodeBlockView) {
				curDark := mc.Theme().Dark
				curP := a.themePalette(curDark, uiColors(curDark))
				a.renderMermaidBlock(mc, curP, b)
			},
		}
	}
	a.configureAgentMarkdownLinks(opts, pv, c, blockID, serverID, projectRoot, remoteFS, tx)
	if cachedKey != nil {
		*cachedKey = key
	}
	return opts
}

func (a *app) agentTraceMarkdownOptions(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, pv *agentPaneView, blockID, projectRoot string, tx locales.Messages) *markdown.Options {
	serverID := normalizeServerID(a.blockWorkspaceServerIDByID(blockID))
	remoteFS := a.usesGatewayFS(serverID)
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
		serverID:        serverID,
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
		opts = acquireAgentMarkdownOptionsSlot(slot, cachedKey, blockID, serverID, projectRoot, remoteFS, false)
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
	a.configureAgentMarkdownLinks(opts, pv, c, blockID, serverID, projectRoot, remoteFS, tx)
	a.configureMarkdownCodeBlock(opts, blockID)
	if cachedKey != nil {
		*cachedKey = key
	}
	return opts
}

func (a *app) agentCardMarkdownOptions(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, ct agentCardPalette, pv *agentPaneView, blockID, projectRoot string, tx locales.Messages) *markdown.Options {
	serverID := normalizeServerID(a.blockWorkspaceServerIDByID(blockID))
	remoteFS := a.usesGatewayFS(serverID)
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
		serverID:        serverID,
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
		opts = acquireAgentMarkdownOptionsSlot(slot, cachedKey, blockID, serverID, projectRoot, remoteFS, true)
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
	a.configureAgentMarkdownLinks(opts, pv, c, blockID, serverID, projectRoot, remoteFS, tx)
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
	if pv.creatingSession || a.agentVoiceIsActive(blk.ID) {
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
	if !ok || sess.IsCreation() || sess.HasActiveWork() {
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

func (a *app) applyAgentHydratePromptSuggestion(sv *agentSessionView, res agentsvc.HydrateResult, statusAuthoritative bool) bool {
	if sv == nil {
		return false
	}
	if !a.prefs.Developer.PromptSuggestions {
		if sv.promptSuggestion != nil {
			sv.promptSuggestion = nil
			return true
		}
		return false
	}
	if statusAuthoritative && (res.ActiveTurnID != "" || sv.status == "running" || res.Session.HasActiveWork() || len(res.QueuedTurns) > 0 || sv.interrupted || sv.status == "error") {
		if sv.promptSuggestion != nil {
			sv.promptSuggestion = nil
			return true
		}
		return false
	}
	if res.PromptSuggestion != nil &&
		strings.TrimSpace(res.PromptSuggestion.Text) != "" &&
		strings.TrimSpace(res.PromptSuggestion.TurnID) != "" {
		tid := strings.TrimSpace(res.PromptSuggestion.TurnID)
		txt := strings.TrimSpace(res.PromptSuggestion.Text)
		if len(res.Turns) == 0 || sv.latestTurnID == "" || sv.latestTurnID == tid {
			changed := sv.promptSuggestion == nil || sv.promptSuggestion.TurnID != tid || sv.promptSuggestion.Text != txt
			sv.promptSuggestion = &agentsvc.PromptSuggestion{
				TurnID: tid,
				Text:   txt,
			}
			if len(res.Turns) == 0 && (sv.latestTurnID == "" || statusAuthoritative) {
				sv.latestTurnID = tid
			} else if sv.latestTurnID == "" {
				sv.latestTurnID = tid
			}
			return changed
		}
		return false
	}
	if sv.promptSuggestion != nil {
		lastTurnID := ""
		if nTurns := len(res.Turns); nTurns > 0 {
			lastTurnID = strings.TrimSpace(res.Turns[nTurns-1].TurnID)
		}
		if (lastTurnID != "" && lastTurnID != sv.promptSuggestion.TurnID) ||
			(sv.latestTurnID != "" && sv.latestTurnID != sv.promptSuggestion.TurnID) {
			sv.promptSuggestion = nil
			return true
		}
	}
	return false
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
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	cfg := agentsvc.ExperimentalConfig{PromptSuggestions: enabled}
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = a.callServerNode(ctx, localServerID, "agent.experimental.configure", cfg, nil)
	})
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
	if !a.hasControlBackendFor(localServerID) && !a.server.connected {
		return
	}
	client := a.activeKongdClient()
	seq := a.agent.experimentalSyncSeq
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var (
			st  agentsvc.ExperimentalState
			err error
		)
		if client != nil {
			st, err = agentExperimentalStatusFetch(ctx, client)
		} else {
			_, err = a.callServerNode(ctx, localServerID, "agent.experimental.status", nil, &st)
		}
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

func (a *app) syncAgentArchivePolicySettings() {
	if a == nil {
		return
	}
	a.agent.archivePolicySyncSeq++
	cfg := agentsvc.NormalizeArchivePolicyConfig(agentsvc.ArchivePolicyConfig{
		SettledAfter: a.prefs.Archive.AutoArchiveSettledAfter,
	})
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out agentsvc.ArchivePolicyConfig
		if _, err := a.callServerNode(ctx, localServerID, "agent.archive_policy.configure", cfg, &out); err == nil {
			var idx agentsvc.IndexSnapshot
			if _, idxErr := a.callServerNode(ctx, localServerID, "agent.index.list", nil, &idx); idxErr == nil {
				a.agentRunMain(func() {
					a.recordLocalAgentIndex(idx)
					a.pruneStaleBlockSessions()
					a.invalidateAllWindows()
				})
			}
		}
	})
}

var agentArchivePolicyFetch = func(ctx context.Context, client *kongd.Client) (agentsvc.ArchivePolicyConfig, error) {
	var cfg agentsvc.ArchivePolicyConfig
	_, err := client.Call(ctx, "agent.archive_policy.status", nil, &cfg)
	return cfg, err
}

func (a *app) refreshAgentArchivePolicyAsync() {
	if a == nil {
		return
	}
	if !a.hasControlBackendFor(localServerID) && !a.server.connected {
		return
	}
	client := a.activeKongdClient()
	seq := a.agent.archivePolicySyncSeq
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var (
			cfg agentsvc.ArchivePolicyConfig
			err error
		)
		if client != nil {
			cfg, err = agentArchivePolicyFetch(ctx, client)
		} else {
			_, err = a.callServerNode(ctx, localServerID, "agent.archive_policy.status", nil, &cfg)
		}
		if err != nil {
			return
		}
		agentExperimentalRunOnMain(func() {
			if a.server.gen != gen || a.agent.archivePolicySyncSeq != seq {
				return
			}
			a.applyAgentArchivePolicy(cfg)
		})
	}()
}

func (a *app) applyAgentArchivePolicy(cfg agentsvc.ArchivePolicyConfig) {
	if a == nil {
		return
	}
	a.agent.archivePolicySyncSeq++
	norm := agentsvc.NormalizeArchivePolicyConfig(cfg)
	if a.prefs.Archive.AutoArchiveSettledAfter != norm.SettledAfter {
		a.prefs.Archive.AutoArchiveSettledAfter = norm.SettledAfter
		a.preferencesChanged()
	}
}
