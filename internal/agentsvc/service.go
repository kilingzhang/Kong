//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/binmgr"
	_ "kong/internal/fdlimit"
	"kong/internal/kongdb"
	"kong/internal/redact"
	"kong/internal/resourcediag"
	"kong/internal/usagesvc"
)

const (
	hydrateBudgetBytes      = 450 * 1024
	turnRPCWaitTimeout      = 30 * time.Second
	maxModelListPages       = 10
	autoTitleMaxRunes       = 44
	maxItemOutputBytes      = 64 * 1024
	maxHydrateItemTextBytes = 256 * 1024
	maxPullItemTextBytes    = 8 * 1024 * 1024
	maxPullItemOutputBytes  = 512 * 1024
	itemDetailChunkDefault  = 384 * 1024
	itemDetailChunkMax      = 512 * 1024
)

// Options configures a Codex service instance owned by kongd.
type Options struct {
	StateDir      string
	DB            *kongdb.DB
	Version       string
	ServerVersion string
	// ServerSocketPath and ServerEndpoint let managed children reach the
	// server instance that spawned them, even when it was started by hand
	// with an isolated state directory instead of inheriting KONG_SERVER*.
	ServerSocketPath                string
	ServerEndpoint                  string
	OnIndexChanged                  func(IndexSnapshot)
	OnSessionArchived               func(sessionID string)
	OnSessionEvent                  func(SessionEvent)
	OnTitleEvent                    func(TitleEvent)
	OnBinaryStateChanged            func(CodexBinaryState)
	OnCodexStatusChanged            func(DaemonStatus)
	OnAntigravityBinaryStateChanged func(CodexBinaryState)
	OnAntigravityStatusChanged      func(AntigravityStatus)
	OnClaudeStatusChanged           func(ClaudeStatus)
	ClaudeProbeFunc                 ClaudeProbeFunc
	OnExternalCLIBinaryStateChanged func(CodexBinaryState)
	OnKongCLIStateChanged           func(KongCLICommandState)
	OnRateLimitsUpdated             func(usagesvc.ProviderAccountLimits)
	OnScheduledTasksChanged         func(ScheduledTaskListResult)
	OnDraftChanged                  func(DraftEvent)
	WebhookBaseURLFunc              func() string
	// ResourceEvent observes provider process and work lifecycle transitions.
	// The callback should return promptly.
	ResourceEvent   func(resourcediag.Event)
	ResourceMarkers *resourcediag.SessionMarkers
	// ResourceToolHelper points to the Kong CLI for short-lived native helpers.
	ResourceToolHelper string

	// Diag receives low-noise records about hydration and turn outcomes so a
	// field report can explain sessions that render empty. Fields must never
	// carry user message text, only ids, kinds, counts, and status strings.
	Diag                            func(category, event string, fields map[string]any)
	ReleaseFeedURL                  string
	AntigravityReleaseFeedURL       string
	NPMRegistryURL                  string
	ClaudeReleasesURL               string
	ExternalInstallCommands         map[string][]string
	KongCLIHomeDir                  string
	KongCLIBundledExecutable        string
	BinaryAutoCheckStartupDelay     time.Duration
	BinaryAutoCheckIntervalOverride time.Duration
	HTTPClient                      *http.Client
	PurePATHOnly                    bool
	// ProcessFactory overrides spawning `codex app-server` (primarily for unit tests).
	ProcessFactory func(ctx context.Context) (*appserver.Process, string, error)
	// AntigravityConnFactory overrides spawning `agy acp` (primarily for deterministic unit/UI tests).
	AntigravityConnFactory AntigravityConnFactory
	// Optional multi-engine drivers, HookChain, MCPGateway, and WorktreeManager wired by kongd.
	Drivers    map[string]ProviderDriver
	HookChain  HookChain
	MCPGateway MCPGateway
	Worktrees  WorktreeManager
	// AntigravityMCPProvider resolves capability-negotiated per-session MCP servers for conversational Antigravity sessions.
	AntigravityMCPProvider AntigravityMCPProvider
	// Now optionally overrides the wall clock for deterministic tests.
	Now func() time.Time
	// Locale optionally returns the current UI BCP 47 locale tag (for example "zh-Hans" or "en")
	// used for localized automatic prompts. Empty defaults to the catalog source locale ("en").
	Locale func() string
}

type turnKey struct {
	sessionID string
	turnID    string
}

type itemKey struct {
	sessionID string
	turnID    string
	itemID    string
}

type pendingTurnStart struct {
	interruptRequested bool
	completedTurnIDs   map[string]bool
	diagnosisID        string
}

// outputDeltaKind tells model-generated stream content apart for decode timing:
// answer text, reasoning text, or a plan body. Tool output is never streamed
// content.
type outputDeltaKind uint8

const (
	outputDeltaText outputDeltaKind = iota
	outputDeltaReasoning
	outputDeltaPlan
)

// decodeMark is how many content bytes had streamed by a moment, recorded once
// per delta so a held-back reply that lands in one burst can be told from one
// written as it streamed (magpie's usage.DecodeOf flow check).
type decodeMark struct {
	at  time.Time
	sum int
}

// turnInferenceState tracks the streamed output of the model response being
// generated: when the request went out, when content and answer text first
// arrived, how its bytes were spread, and when its stream ended. The decode
// window runs from the answer's first token to the stream's end, so input
// prefill and time-to-first-token stay out of the rate.
type turnInferenceState struct {
	requestedAt      time.Time
	contentFirstAt   time.Time
	firstTextAt      time.Time
	firstReasoningAt time.Time
	contentLastAt    time.Time
	contentBytes     int
	marks            []decodeMark
	textDeltas       int
	liveEmittedAt    time.Time
}

// Service manages Codex projects, sessions, lazy shared app-server lifecycle,
// and real-time streamed turn events for kongd.
type Service struct {
	db                 *kongdb.DB
	store              *Store
	stateDir           string
	batcher            *DeltaBatcher
	version            string
	now                func() time.Time
	onIndexChanged     func(IndexSnapshot)
	onSessionArchived  func(sessionID string)
	onSessionEvent     func(SessionEvent)
	onTitleEvent       func(TitleEvent)
	diag               func(category, event string, fields map[string]any)
	resourceEvent      func(resourcediag.Event)
	resourceMarkers    *resourcediag.SessionMarkers
	resourceToolHelper string
	resourceActionsMu  sync.RWMutex
	resourceActions    ResourceProtectionActions
	locale             func() string
	processFactory     func(ctx context.Context) (*appserver.Process, string, error)
	firstMessages      firstUserMessageCache

	backgroundRecoveryMu     sync.Mutex
	backgroundRecoveryFrozen bool

	procMu                  sync.Mutex
	closed                  bool
	proc                    *appserver.Process
	procNeedsRecycle        bool
	procForceRecycle        bool
	childStderr             *stderrTail
	codexPath               string
	configuredServerVersion string
	serverProfile           CodexProtocolProfile
	unsubs                  []func()
	loadedThreads           map[string]bool
	sharedMCPBySession      map[sharedMCPThreadKey]sharedMCPAttachment
	sessionMCPTokenBySess   map[string]sharedMCPToken
	devInstrBySession       map[string]codexDevInstrAttachment
	codexExtraSkillRoots    []string
	codexExtraSkillRootsSet bool
	serverSocketPath        string
	serverEndpoint          string
	toolEnvMu               sync.Mutex
	toolConfigBySession     map[string]string

	runtimeMu             sync.Mutex
	activeTurnBySession   map[string]string
	startingTurnBySession map[string]*pendingTurnStart
	turnStartedAt         map[turnKey]time.Time
	thoughtStartedAt      map[itemKey]time.Time
	liveFileChanges       map[itemKey][]FileChangeMeta
	runningCompactions    map[turnKey][]string
	inferenceBySession    map[string]*turnInferenceState
	turnDiffBySession     map[string]string
	warningsBySession     map[string][]string
	dismissedWarnings     map[string]bool
	dismissedWarnBySess   map[string]map[string]bool
	modelRerouteBySession map[string]string
	experimentalCfg       ExperimentalConfig
	promptSuggestions     map[string]PromptSuggestion
	pendingDriverSugg     map[string]PromptSuggestion
	inFlightSamples       map[string]*inFlightPromptSample
	sampleSeq             atomic.Uint64
	titleSamples          map[string]*inFlightTitleSample
	titleAttempts         map[string]int
	titleSeq              atomic.Uint64

	hookMu                sync.RWMutex
	dynamicTools          map[string]DynamicToolHandler
	authRefreshHandler    AuthTokensRefreshHandler
	attestationHandler    AttestationHandler
	profiles              *ProfileRegistry
	switcher              *ProviderSwitchService
	drivers               map[string]ProviderDriver
	hookChain             HookChain
	mcpGateway            MCPGateway
	worktreeMgr           WorktreeManager
	recentCommandsBySess  map[string][]CommandSummary
	touchedFilesBySess    map[string][]string
	slashHandlers         []SlashCommandHandler
	interjectionHandlers  []UserInterjectionHandler
	maxSchedContinuations int
	warmHandoff           atomic.Bool

	providerMu       sync.Mutex
	providerSessions map[string]*managedProviderSession

	hydrateFlightsMu sync.Mutex
	hydrateFlights   map[string]*hydrateFlight

	schedMu              sync.Mutex
	turnTrackBySess      map[string]*activeTurnTracking
	turnEpochBySess      map[string]uint64
	turnActiveBySess     map[string]bool
	cycleStartedAtBySess map[string]int64
	heldCompletionBySess map[string]heldTurnCompletion
	schedLoopCount       map[string]int
	schedCtx             context.Context
	schedCancel          context.CancelFunc
	schedWG              sync.WaitGroup

	reqMu       sync.Mutex
	reqClosed   bool
	pendingReqs map[string]*pendingRequestEntry

	tokenMu                   sync.Mutex
	tokenUsageBySession       map[string]TokenUsageSnapshot
	preCompactTokensBySession map[string]int64

	itemMetaMu                 sync.Mutex
	itemMetaBySess             map[string]map[string]trackedItemMeta
	pendingCompactToItemBySess map[string]string
	injectedDevItemsBySess     map[string][]json.RawMessage
	awaitingContextRestore     map[string]bool
	steeredMarkers             map[string][]steeredTurnMarker
	answeredInputsBySess       map[string][]AnsweredInputRecord

	streamMu        sync.Mutex
	streamBySession map[string]*sessionStreamState

	queueMu           sync.Mutex
	queuedBySession   map[string][]QueuedTurn
	queuedMetaByID    map[string]TurnOptions
	drainingBySession map[string]bool

	subagentMu                sync.RWMutex
	parentThreadByChild       map[string]string
	subagentEntries           map[string]*liveSubagentEntry
	pendingChildTurns         map[string]*pendingChildTurn
	interruptedNativeTurns    map[string]int64
	wokenSubagents            map[string]int64
	subagentBackfillInFlight  map[string]bool
	disableSubagentParentWake bool

	skills   skillCatalogCache
	extInbox *extensionSessionInbox

	agentModelsMu       sync.RWMutex
	agentModelsLoaded   bool
	agentCachedModels   []ModelOption
	codexCachedAccount  AccountStatus
	codexCachedBinPath  string
	codexCachedVersion  string
	codexLastBroadcast  string
	onCodexStatusChange func(DaemonStatus)

	searchMu       sync.Mutex
	searchInFlight map[string]*inFlightFileSearch

	httpClient                      *http.Client
	releaseFeedURL                  string
	binaryAutoCheckStartupDelay     time.Duration
	binaryAutoCheckIntervalOverride time.Duration
	purePATHOnly                    bool
	onBinaryStateChanged            func(CodexBinaryState)

	binMu            sync.Mutex
	binCfg           CodexBinaryConfig
	binCachedLatest  string
	binCachedAsset   *CodexReleaseAsset
	binLastCheckedAt int64
	binPhase         string
	binOperationID   string
	binTargetVersion string
	binDownloaded    int64
	binTotalBytes    int64
	binProgressLine  string
	binErrorKind     string
	binErrorDetail   string
	binLastBroadcast string
	binOpCancel      context.CancelFunc
	binAutoTimer     *time.Timer

	binProbeMu    sync.Mutex
	binProbeCache map[string]cachedBinaryProbe

	agyReleaseFeedURL       string
	onAgyBinaryStateChanged func(CodexBinaryState)
	agyMu                   sync.Mutex
	agyCfg                  CodexBinaryConfig
	agyCachedLatest         string
	agyCachedAsset          *AntigravityReleaseAsset
	agyLastCheckedAt        int64
	agyPhase                string
	agyOperationID          string
	agyTargetVersion        string
	agyDownloaded           int64
	agyTotalBytes           int64
	agyProgressLine         string
	agyErrorKind            string
	agyErrorDetail          string
	agyLastBroadcast        string
	agyOpCancel             context.CancelFunc
	agyAutoTimer            *time.Timer
	agyLeases               map[string]int

	agyProbes     *binmgr.ProbeCache
	agyProbeCount atomic.Int64

	agySpawnMu              sync.Mutex
	agyRuntimeMu            sync.Mutex
	agyRuntimeClosing       bool
	agyHistMu               sync.Mutex
	schedEventsMu           sync.Mutex
	schedEventsBySess       map[string][]persistedSchedulerEvent
	agyAuth                 persistedAntigravityAuth
	agyAuthState            AntigravityAuthState
	agyAuthSignedInMem      bool
	agyLoginFlow            *activeAntigravityLoginFlow
	agyClient               *agyACPClient
	agyRestrictedClient     *agyACPClient
	agySkipPermsUnsupported bool
	agyLoadedSessions       map[string]agyLoadedSessionMeta
	agyWakeupFlushPending   int
	agyActiveTurns          map[string]*agyActiveTurnState
	agyDetachedTools        map[string]map[string]*agyDetachedToolRef
	agyLoadingSessions      map[string]int
	agyFinishing            map[string]chan struct{}
	agySessionApprovals     map[string]agySessionApprovalMemory
	agyCachedModels         []ModelOption
	agySlashCommands        []string
	agyLastErr              string
	agyLastStatusBroadcast  string
	onAgyStatusChanged      func(AntigravityStatus)
	agyConnFactory          AntigravityConnFactory
	agyMCPProvider          AntigravityMCPProvider
	agyMemHistory           map[string]persistedAntigravitySessionData
	agyMemHistoryStamp      map[string]sessionDiskFileStamp
	agyHistSaveGen          uint64

	claudeMu                sync.Mutex
	claudeHistMu            sync.Mutex
	claudeCfg               ClaudeConfig
	claudeAuthState         ClaudeAuthState
	claudeLoginFlow         *activeClaudeLoginFlow
	claudeCachedProbe       *ClaudeStatus
	claudeProbedAt          time.Time
	claudeProbedKey         string
	claudeProbesByInstance  map[string]*claudeInstanceProbeEntry
	claudeStatusRefreshes   map[string]*claudeStatusRefresh
	claudeRuntimeClosed     bool
	claudeFirstProbeDone    chan struct{}
	claudeFirstProbeClosed  bool
	claudeTextOnlyModels    map[string]bool
	claudeLastErr           string
	claudeLastBroadcast     string
	onClaudeStatusChanged   func(ClaudeStatus)
	claudeProbeFunc         ClaudeProbeFunc
	claudeMemHistory        map[string]persistedClaudeSessionData
	claudeMemHistoryStamp   map[string]sessionDiskFileStamp
	claudeHistSaveGen       uint64
	claudeIdleCompactTimers map[string]*time.Timer

	acpHistMu          sync.Mutex
	acpMemHistory      map[string]persistedACPSessionData
	acpMemHistoryStamp map[string]sessionDiskFileStamp
	acpHistSaveGen     uint64

	npmRegistryURL         string
	claudeReleasesURL      string
	extInstallCmds         map[string][]string
	onExtCLIStateChanged   func(CodexBinaryState)
	extCLIMu               sync.Mutex
	extCLIRuntimes         map[string]*extCLIRuntimeEntry
	extCLIUpdatePolicy     string
	extCLICheckIntervalHrs float64
	extCLIAutoTimer        *time.Timer
	extCLILastBroadcast    map[string]string
	extCLIProbes           *binmgr.ProbeCache
	extModelsMu            sync.Mutex
	extModelsCache         map[string]cachedExtEngineModels
	extModelsDiskLoaded    bool

	kongCLIMu            sync.Mutex
	kongCLIHomeDir       string
	kongCLIBundledExe    string
	onKongCLIStateChange func(KongCLICommandState)
	kongCLILastBroadcast string
	kongCLIErrKind       string
	kongCLIErrPath       string
	kongCLIErrDetail     string

	shellProbeMu    sync.Mutex
	shellProbed     bool
	shellProbedPath string

	onRateLimitsUpdated func(usagesvc.ProviderAccountLimits)
	rateLimitsMu        sync.Mutex
	rateLimitsProbed    bool
	rateLimitsSnapshot  *protocol.RateLimitSnapshot
	rateLimitsAccount   *protocol.ChatgptAccount
	rateLimitsAccountID string
	rateLimitsAuthMode  string
	rateLimitsChecked   time.Time
	rateLimitsCredits   *usagesvc.ResetCredits
	rateLimitsErr       string

	turnSpeedMu    sync.Mutex
	turnSpeedByKey map[turnKey]usagesvc.Speed

	autoArchiveMu      sync.Mutex
	autoArchiveSweepMu sync.Mutex
	autoArchiveCfg     ArchivePolicyConfig
	autoArchiveTimer   *time.Timer

	onScheduledTasksChanged func(ScheduledTaskListResult)
	onDraftChanged          func(DraftEvent)
	drafts                  *draftStore
	webhookBaseURLFn        func() string
	schedTasks              *scheduledTaskManager

	worktreeSetupTracker    *WorktreeSetupTracker
	worktreeLaunchMu        sync.Mutex
	worktreeLaunches        map[string]*worktreeLaunchState
	worktreeHandoffInFlight map[string]bool
	worktreeSetupPTY        SetupScriptPTY
	onWorktreeSetupChanged  func(sessionID string, snap *WorktreeSetupSnapshot)
	worktreeTurnDispatcher  func(ctx context.Context, sessionID, prompt string, opts TurnOptions) error
	worktreeBranchGenerator WorktreeBranchTextGenFunc
}

// New constructs a Service backed by persistent metadata in <opts.StateDir>/kong.db.
func New(opts Options) (*Service, error) {
	var db *kongdb.DB
	if opts.DB != nil {
		db = opts.DB.Clone()
	} else if strings.TrimSpace(opts.StateDir) != "" {
		opened, err := kongdb.OpenStateDir(opts.StateDir)
		if err != nil {
			return nil, err
		}
		db = opened
	}
	store, err := NewStoreWithDB(db)
	if err != nil {
		if db != nil {
			_ = db.Close()
		}
		return nil, err
	}
	if opts.Now != nil {
		store.now = opts.Now
	}
	// A fresh process owns none of the previous process's foreground or background work.
	_, _ = store.RecoverRunningSessions()
	dismissedWarnings := make(map[string]bool)
	for _, key := range store.DismissedWarningKeys() {
		dismissedWarnings[key] = true
	}
	configuredVer := strings.TrimSpace(opts.ServerVersion)
	initialProfile := BuildProtocolProfile(ParseCodexServerVersion("", configuredVer))
	svc := &Service{
		db:                              db,
		store:                           store,
		stateDir:                        opts.StateDir,
		version:                         strings.TrimSpace(opts.Version),
		now:                             opts.Now,
		configuredServerVersion:         configuredVer,
		serverProfile:                   initialProfile,
		onIndexChanged:                  opts.OnIndexChanged,
		onSessionArchived:               opts.OnSessionArchived,
		onSessionEvent:                  opts.OnSessionEvent,
		onTitleEvent:                    opts.OnTitleEvent,
		onDraftChanged:                  opts.OnDraftChanged,
		drafts:                          newDraftStoreWithDB(db, opts.Now),
		diag:                            opts.Diag,
		resourceEvent:                   opts.ResourceEvent,
		resourceMarkers:                 opts.ResourceMarkers,
		resourceToolHelper:              opts.ResourceToolHelper,
		locale:                          opts.Locale,
		processFactory:                  opts.ProcessFactory,
		loadedThreads:                   make(map[string]bool),
		sharedMCPBySession:              make(map[sharedMCPThreadKey]sharedMCPAttachment),
		sessionMCPTokenBySess:           make(map[string]sharedMCPToken),
		devInstrBySession:               make(map[string]codexDevInstrAttachment),
		serverSocketPath:                strings.TrimSpace(opts.ServerSocketPath),
		serverEndpoint:                  strings.TrimSpace(opts.ServerEndpoint),
		toolConfigBySession:             make(map[string]string),
		activeTurnBySession:             make(map[string]string),
		startingTurnBySession:           make(map[string]*pendingTurnStart),
		turnStartedAt:                   make(map[turnKey]time.Time),
		thoughtStartedAt:                make(map[itemKey]time.Time),
		liveFileChanges:                 make(map[itemKey][]FileChangeMeta),
		runningCompactions:              make(map[turnKey][]string),
		inferenceBySession:              make(map[string]*turnInferenceState),
		pendingReqs:                     make(map[string]*pendingRequestEntry),
		tokenUsageBySession:             make(map[string]TokenUsageSnapshot),
		preCompactTokensBySession:       make(map[string]int64),
		itemMetaBySess:                  make(map[string]map[string]trackedItemMeta),
		pendingCompactToItemBySess:      make(map[string]string),
		injectedDevItemsBySess:          make(map[string][]json.RawMessage),
		awaitingContextRestore:          make(map[string]bool),
		steeredMarkers:                  make(map[string][]steeredTurnMarker),
		answeredInputsBySess:            make(map[string][]AnsweredInputRecord),
		streamBySession:                 make(map[string]*sessionStreamState),
		queuedBySession:                 make(map[string][]QueuedTurn),
		drainingBySession:               make(map[string]bool),
		parentThreadByChild:             make(map[string]string),
		extInbox:                        newExtensionSessionInbox(),
		turnDiffBySession:               make(map[string]string),
		warningsBySession:               make(map[string][]string),
		dismissedWarnings:               dismissedWarnings,
		dismissedWarnBySess:             make(map[string]map[string]bool),
		modelRerouteBySession:           make(map[string]string),
		promptSuggestions:               make(map[string]PromptSuggestion),
		inFlightSamples:                 make(map[string]*inFlightPromptSample),
		titleSamples:                    make(map[string]*inFlightTitleSample),
		titleAttempts:                   make(map[string]int),
		dynamicTools:                    make(map[string]DynamicToolHandler),
		searchInFlight:                  make(map[string]*inFlightFileSearch),
		httpClient:                      opts.HTTPClient,
		releaseFeedURL:                  strings.TrimSpace(opts.ReleaseFeedURL),
		agyReleaseFeedURL:               strings.TrimSpace(opts.AntigravityReleaseFeedURL),
		npmRegistryURL:                  strings.TrimSpace(opts.NPMRegistryURL),
		claudeReleasesURL:               strings.TrimSpace(opts.ClaudeReleasesURL),
		extInstallCmds:                  opts.ExternalInstallCommands,
		binaryAutoCheckStartupDelay:     opts.BinaryAutoCheckStartupDelay,
		binaryAutoCheckIntervalOverride: opts.BinaryAutoCheckIntervalOverride,
		purePATHOnly:                    opts.PurePATHOnly || os.Getenv("KONG_CODEX_PURE_PATH") == "1",
		onBinaryStateChanged:            opts.OnBinaryStateChanged,
		onCodexStatusChange:             opts.OnCodexStatusChanged,
		onAgyBinaryStateChanged:         opts.OnAntigravityBinaryStateChanged,
		onAgyStatusChanged:              opts.OnAntigravityStatusChanged,
		onClaudeStatusChanged:           opts.OnClaudeStatusChanged,
		claudeProbeFunc:                 opts.ClaudeProbeFunc,
		agyConnFactory:                  opts.AntigravityConnFactory,
		agyMCPProvider:                  opts.AntigravityMCPProvider,
		onExtCLIStateChanged:            opts.OnExternalCLIBinaryStateChanged,
		onKongCLIStateChange:            opts.OnKongCLIStateChanged,
		kongCLIHomeDir:                  strings.TrimSpace(opts.KongCLIHomeDir),
		kongCLIBundledExe:               strings.TrimSpace(opts.KongCLIBundledExecutable),
		onRateLimitsUpdated:             opts.OnRateLimitsUpdated,
		onScheduledTasksChanged:         opts.OnScheduledTasksChanged,
		webhookBaseURLFn:                opts.WebhookBaseURLFunc,
		binPhase:                        BinaryPhaseIdle,
		binProbeCache:                   make(map[string]cachedBinaryProbe),
		agyPhase:                        BinaryPhaseIdle,
		agyLeases:                       make(map[string]int),
		agyProbes:                       binmgr.NewProbeCache(antigravityMaxPersistedProbes),
		agyLoadedSessions:               make(map[string]agyLoadedSessionMeta),
		agyActiveTurns:                  make(map[string]*agyActiveTurnState),
		agySessionApprovals:             make(map[string]agySessionApprovalMemory),
		agyMemHistory:                   make(map[string]persistedAntigravitySessionData),
		extCLIRuntimes:                  make(map[string]*extCLIRuntimeEntry),
		extCLILastBroadcast:             make(map[string]string),
		extCLIProbes:                    binmgr.NewProbeCache(externalCLIMaxPersistedKeys),
		profiles:                        NewProfileRegistry(store.Profiles()...),
		switcher:                        NewProviderSwitchService(),
		drivers:                         make(map[string]ProviderDriver),
		hookChain:                       opts.HookChain,
		mcpGateway:                      opts.MCPGateway,
		worktreeMgr:                     opts.Worktrees,
		recentCommandsBySess:            make(map[string][]CommandSummary),
		touchedFilesBySess:              make(map[string][]string),
		maxSchedContinuations:           defaultMaxSchedulerContinuations,
		providerSessions:                make(map[string]*managedProviderSession),
		turnTrackBySess:                 make(map[string]*activeTurnTracking),
		schedLoopCount:                  make(map[string]int),
		worktreeLaunches:                make(map[string]*worktreeLaunchState),
	}
	svc.worktreeSetupTracker = NewWorktreeSetupTracker(func(sessionID string, snap *WorktreeSetupSnapshot) {
		svc.worktreeLaunchMu.Lock()
		cb := svc.onWorktreeSetupChanged
		svc.worktreeLaunchMu.Unlock()
		if cb != nil {
			cb(sessionID, snap)
		}
	})
	svc.schedCtx, svc.schedCancel = context.WithCancel(context.Background())
	svc.restoreProtectedQueues()
	svc.drivers[DriverAntigravity] = NewAntigravityDriver(svc)
	for name, drv := range opts.Drivers {
		if drv == nil {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(drv.Name()))
		}
		if key != "" {
			svc.drivers[key] = drv
		}
	}
	if svc.version == "" {
		svc.version = "0.2.12"
	}
	svc.batcher = NewDeltaBatcher(func(ev SessionEvent) {
		svc.deliverSessionEvent(ev)
	})
	svc.initBinaryManager()
	svc.initCodexModelsCache()
	svc.initAntigravityBinaryManager()
	svc.initAntigravityRuntimeManager()
	svc.initClaudeRuntime()
	svc.initExternalCLIManager()
	svc.initExperimentalConfig()
	svc.initAutoArchivePolicy()
	svc.initScheduledTasks()
	return svc, nil
}

// Index returns the current active project and session snapshot.
func (s *Service) Index() IndexSnapshot {
	return s.withPendingCounts(s.store.Snapshot())
}

// AddProject registers a workspace directory in the local project index.
func (s *Service) AddProject(name, rootPath string) (Project, IndexSnapshot, error) {
	proj, snap, created, err := s.store.AddProject(name, rootPath)
	if err != nil {
		return Project{}, IndexSnapshot{}, err
	}
	snap = s.withPendingCounts(snap)
	if created {
		s.notifyIndexChanged(snap)
	}
	return proj, snap, nil
}

// RemoveProject archives a project and its sessions from active views.
func (s *Service) RemoveProject(projectID string) (IndexSnapshot, error) {
	snap, err := s.store.RemoveProject(projectID)
	if err != nil {
		return IndexSnapshot{}, err
	}
	activeSessions := make(map[string]struct{}, len(snap.Sessions))
	for _, sess := range snap.Sessions {
		activeSessions[sess.ID] = struct{}{}
	}
	s.cancelPendingWhere("cancelled", false, func(r PendingRequest) bool {
		_, stillActive := activeSessions[r.SessionID]
		return !stillActive
	})
	snap = s.withPendingCounts(snap)
	s.DeleteScheduledTasksForProject(projectID)
	s.rescheduleAutoArchive()
	s.notifyIndexChanged(snap)
	return snap, nil
}

// SetProjectPinned pins or unpins an active project and broadcasts the updated snapshot.
func (s *Service) SetProjectPinned(projectID string, pinned bool) (Project, IndexSnapshot, error) {
	proj, snap, err := s.store.SetProjectPinned(projectID, pinned)
	if err != nil {
		return Project{}, IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return proj, snap, nil
}

// SetProjectScripts updates the configured scripts of an active project and broadcasts the updated snapshot.
func (s *Service) SetProjectScripts(projectID string, scripts []ProjectScript) (Project, IndexSnapshot, error) {
	proj, snap, err := s.store.SetProjectScripts(projectID, scripts)
	if err != nil {
		return Project{}, IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return proj, snap, nil
}

// SetSessionPinned pins or unpins an active session and broadcasts the updated snapshot.
func (s *Service) SetSessionPinned(sessionID string, pinned bool) (Session, IndexSnapshot, error) {
	sess, snap, err := s.store.SetSessionPinned(sessionID, pinned)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if sess.ScheduledTaskID != "" {
		s.rescheduleScheduledTasks()
	}
	s.notifyIndexChanged(snap)
	return sess, snap, nil
}

// SetSessionSettled marks or clears a session's settled state and broadcasts the snapshot.
func (s *Service) SetSessionSettled(sessionID string, settled bool) (Session, IndexSnapshot, error) {
	sess, snap, err := s.store.SetSessionSettled(sessionID, settled)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	s.rescheduleAutoArchive()
	if sess.ScheduledTaskID != "" {
		s.rescheduleScheduledTasks()
	}
	s.notifyIndexChanged(snap)
	return sess, snap, nil
}

// MovePinnedSession reorders a pinned session within the pinned section and broadcasts the snapshot.
func (s *Service) MovePinnedSession(sessionID string, delta int) (Session, IndexSnapshot, error) {
	sess, snap, err := s.store.MovePinnedSession(sessionID, delta)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return sess, snap, nil
}

// CreateSession creates a new idle Codex session under projectID.
func (s *Service) CreateSession(projectID, title, model, effort string) (Session, IndexSnapshot, error) {
	return s.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID:       projectID,
		Title:           title,
		Model:           model,
		ReasoningEffort: effort,
	})
}

// CreateSessionWithSandbox creates a new idle session under projectID with an initial RuntimeMode.
func (s *Service) CreateSessionWithSandbox(projectID, title, model, effort, runtimeMode string) (Session, IndexSnapshot, error) {
	return s.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID:       projectID,
		Title:           title,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     runtimeMode,
	})
}

// CreateSessionWithOptions creates a new idle session with explicit role & runtime options.
func (s *Service) CreateSessionWithOptions(opts CreateSessionOptions) (Session, IndexSnapshot, error) {
	sess, snap, err := s.store.CreateSessionWithOptions(opts)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return sess, snap, nil
}

// FindSession looks up an active session and its parent project.
func (s *Service) FindSession(sessionID string) (Session, Project, bool) {
	return s.store.FindSession(sessionID)
}

// EnsureCreationSession ensures the isolated Creation Mode system project and active creation session exist.
func (s *Service) EnsureCreationSession(projectName, repoDir, title string, createNew bool) (Project, Session, IndexSnapshot, error) {
	proj, snap, err := s.store.EnsureCreationProject(projectName, repoDir)
	if err != nil {
		return Project{}, Session{}, IndexSnapshot{}, err
	}
	if !createNew {
		if existing, ok := s.store.FindLatestSessionByRole(SessionRoleCreation); ok && existing.ProjectID == proj.ID {
			s.notifyIndexChanged(snap)
			return proj, existing, snap, nil
		}
	}
	sess, snap2, err := s.store.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     title,
		Role:      SessionRoleCreation,
	})
	if err != nil {
		return Project{}, Session{}, IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap2)
	return proj, sess, snap2, nil
}

// RenameSession updates a session's display title locally and upstream if backed by a thread.
func (s *Service) RenameSession(ctx context.Context, sessionID, title string) (Session, IndexSnapshot, error) {
	cleanTitle := strings.TrimSpace(title)
	if cleanTitle == "" {
		return Session{}, IndexSnapshot{}, errors.New("session title must not be empty")
	}
	// A manual rename wins over any title sample still in flight.
	s.cancelSessionTitleSample(sessionID)
	sess, snap, err := s.store.UpdateSession(sessionID, func(st *Session) {
		st.Title = cleanTitle
		st.TitleAuto = false
		st.TitlePending = false
	})
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID != "" && sess.EffectiveEngine() == EngineCodex {
		if proc, _, ok := s.currentProc(); ok {
			rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, _ = proc.Client.Thread.SetName(rpcCtx, protocol.ThreadSetNameParams{
				ThreadID: threadID,
				Name:     cleanTitle,
			})
			cancel()
		}
	} else if sess.EffectiveEngine() == EngineClaude {
		type claudeRenameSession interface {
			RenameSession(ctx context.Context, title string) error
		}
		if ps := s.activeProviderSession(sess.ID); ps != nil {
			if rs, ok := ps.(claudeRenameSession); ok {
				rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				_ = rs.RenameSession(rpcCtx, cleanTitle)
				cancel()
			}
		}
	}
	s.notifyIndexChanged(snap)
	s.emitEvent(SessionEvent{
		Type:      "thread_name_updated",
		SessionID: sess.ID,
		ThreadID:  threadID,
		Title:     cleanTitle,
	})
	return sess, snap, nil
}

// ArchiveSession marks a session archived locally and archives the upstream Codex thread if running.
func (s *Service) ArchiveSession(ctx context.Context, sessionID string) (IndexSnapshot, error) {
	for _, childID := range s.store.ChildSessionIDs(sessionID) {
		if _, err := s.ArchiveSession(ctx, childID); err != nil && !errors.Is(err, ErrSessionNotFound) {
			return IndexSnapshot{}, err
		}
	}
	nowMs := s.currentTime().UnixMilli()
	pausedGoal := false
	sess, snap, err := s.store.UpdateSession(sessionID, func(st *Session) {
		st.ArchivedAt = &nowMs
		st.Status = "archived"
		st.TurnStartedAt = nil
		st.PinnedAt = nil
		st.PinOrderKey = ""
		if st.SettledAt != nil && (st.LastSettledAt == nil || *st.SettledAt > *st.LastSettledAt) {
			preserved := *st.SettledAt
			st.LastSettledAt = &preserved
		}
		st.SettledAt = nil
		if g := st.Schedulers.Goal; g != nil && NormalizeThreadGoalStatus(g.Status) == "active" {
			g.Status = "paused"
			g.UpdatedAt = nowMs / 1000
			pausedGoal = true
		}
	})
	if err != nil {
		return IndexSnapshot{}, err
	}
	if pausedGoal {
		s.EmitGoalState(sessionID, sess.Schedulers.Goal)
	}
	s.cancelPendingRequestsForSession(sessionID, "cancelled")
	s.clearActiveTurn(sessionID)
	s.clearTurnCycleStartedAt(sessionID)
	s.closeLiveProviderSession(sessionID)
	s.takeTurnTracking(sessionID)
	s.clearTurnSlotState(sessionID)
	s.resetSchedulerLoopCount(sessionID)
	if gw := s.Gateway(); gw != nil {
		gw.RevokeSession(sessionID)
	}
	if hc := s.HookChain(); hc != nil {
		hc.ResetSessionWatermarks(sessionID)
	}
	s.clearSessionRuntimeMeta(sessionID)
	s.clearSessionExtraRuntime(sessionID)
	s.clearSessionStreamState(sessionID)
	s.cleanupSessionMediaDir(sessionID)
	s.toolEnvMu.Lock()
	delete(s.toolConfigBySession, sessionID)
	s.toolEnvMu.Unlock()
	if s.onSessionArchived != nil {
		s.onSessionArchived(sessionID)
	}
	if sess.EffectiveEngine() == EngineAntigravity {
		s.cleanupAntigravitySessionRuntime(ctx, sessionID, sess.ActiveNativeThreadID())
	} else if threadID := sess.ActiveNativeThreadID(); threadID != "" && sess.EffectiveEngine() == EngineCodex {
		if proc, _, ok := s.currentProc(); ok {
			rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, _ = proc.Client.Thread.Archive(rpcCtx, protocol.ThreadArchiveParams{
				ThreadID: threadID,
			})
			cancel()
		}
	}
	if s.resourceMarkers != nil {
		s.resourceMarkers.ForgetSession(sessionID)
	}
	if strings.TrimSpace(sess.WorktreePath) != "" && !sess.IsHiddenChild() {
		NewWorktreeCleanupService(s).OnSessionArchived(ctx, sess)
	}
	s.rescheduleAutoArchive()
	snap = s.withPendingCounts(s.store.Snapshot())
	s.notifyIndexChanged(snap)
	return snap, nil
}

// ProtocolProfile returns the negotiated Codex app-server protocol profile.
func (s *Service) ProtocolProfile() CodexProtocolProfile {
	s.procMu.Lock()
	defer s.procMu.Unlock()
	if s.serverProfile.Mode == "" {
		return BuildProtocolProfile(ParseCodexServerVersion("", s.configuredServerVersion))
	}
	return s.serverProfile
}

// CachedStatus returns a zero-subprocess Codex status snapshot from in-memory
// or disk-persisted model/account caches so UI model pickers populate immediately
// without waiting for codex app-server cold startup.
func (s *Service) CachedStatus(ctx context.Context) DaemonStatus {
	_ = ctx
	s.procMu.Lock()
	running := s.proc != nil
	binPath := s.codexPath
	profile := s.serverProfile
	s.procMu.Unlock()

	s.agentModelsMu.RLock()
	models := cloneModelOptions(s.agentCachedModels)
	acct := s.codexCachedAccount
	cachedPath := s.codexCachedBinPath
	cachedVer := s.codexCachedVersion
	s.agentModelsMu.RUnlock()

	if binPath == "" {
		binPath = cachedPath
	}
	ver := profile.Version.Raw
	if ver == "" {
		ver = cachedVer
	}
	return DaemonStatus{
		Running:       running,
		CodexPath:     binPath,
		ServerVersion: ver,
		ProtocolMode:  profile.Mode,
		Account:       acct,
		Models:        models,
	}
}

// Status reports shared Codex app-server health, account info, and available models.
func (s *Service) Status(ctx context.Context) DaemonStatus {
	proc, binPath, err := s.ensureProcess(ctx)
	if err != nil {
		s.agentModelsMu.RLock()
		cachedModels := cloneModelOptions(s.agentCachedModels)
		cachedAcct := s.codexCachedAccount
		s.agentModelsMu.RUnlock()
		return DaemonStatus{
			Running:   false,
			CodexPath: binPath,
			Account:   cachedAcct,
			Models:    cachedModels,
			Error:     err.Error(),
		}
	}
	profile := s.ProtocolProfile()
	status := DaemonStatus{
		Running:       true,
		CodexPath:     binPath,
		ServerVersion: profile.Version.Raw,
		ProtocolMode:  profile.Mode,
	}

	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if acctResp, err := proc.Client.Account.Get(rpcCtx, protocol.GetAccountParams{}); err == nil {
		status.Account = summarizeAccount(acctResp)
	} else {
		s.agentModelsMu.RLock()
		status.Account = s.codexCachedAccount
		s.agentModelsMu.RUnlock()
	}
	models, err := listAllModels(rpcCtx, proc.Client)
	if err != nil && status.Error == "" {
		status.Error = err.Error()
		s.agentModelsMu.RLock()
		models = cloneModelOptions(s.agentCachedModels)
		s.agentModelsMu.RUnlock()
	} else if err == nil {
		s.recordCodexStatusCache(status.CodexPath, status.ServerVersion, status.Account, models)
	}
	status.Models = models
	s.maybeBroadcastCodexStatus(status)
	return status
}

func codexResumeEffortConfig(effort string) json.RawMessage {
	return buildCodexThreadConfig(effort, "", "")
}

func buildCodexThreadConfig(effort, mcpEndpoint, mcpToken string) json.RawMessage {
	return buildCodexThreadConfigWithShellEnv(effort, mcpEndpoint, mcpToken, nil)
}

// buildCodexThreadConfigWithShellEnv adds the managed-tool environment for one
// session. Codex applies shell_environment_policy.set per thread, so each
// session's Kong server and project variables travel with its own thread
// instead of the shared app-server process.
func buildCodexThreadConfigWithShellEnv(effort, mcpEndpoint, mcpToken string, shellEnv map[string]string) json.RawMessage {
	cfg := make(map[string]any, 2)
	if eff := strings.TrimSpace(effort); eff != "" {
		cfg["model_reasoning_effort"] = eff
	}
	if ep := strings.TrimSpace(mcpEndpoint); ep != "" && strings.TrimSpace(mcpToken) != "" {
		cfg["mcp_servers"] = map[string]any{
			"kong-ctrlmcp": map[string]any{
				"url": ep,
				"http_headers": map[string]string{
					"Authorization": "Bearer " + strings.TrimSpace(mcpToken),
				},
			},
		}
	}
	if len(shellEnv) > 0 {
		set := make(map[string]string, len(shellEnv))
		for k, v := range shellEnv {
			set[k] = v
		}
		cfg["shell_environment_policy"] = map[string]any{"set": set}
	}
	if len(cfg) == 0 {
		return nil
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil
	}
	return b
}

// sessionToolConfig resolves the environment overrides for one session along
// with a stable signature of the result, so a thread that is already loaded
// gets resumed when its environment changed.
func (s *Service) sessionToolEnvironment(sessionID string) map[string]string {
	sid := strings.TrimSpace(sessionID)
	out := make(map[string]string, 6)
	if sid != "" {
		out["KONG_SESSION_ID"] = sid
		if session, proj, ok := s.store.FindSessionAny(sid); ok && strings.TrimSpace(proj.RootPath) != "" {
			out["KONG_PROJECT_ID"] = proj.ID
			out["KONG_PROJECT_ROOT"] = firstNonEmptyString(session.WorktreePath, proj.RootPath)
		}
	}
	if s.stateDir != "" {
		out["KONG_STATE_DIR"] = s.stateDir
	}
	if s.serverSocketPath != "" {
		out["KONG_SERVER_SOCK"] = s.serverSocketPath
	}
	if s.serverEndpoint != "" {
		out["KONG_SERVER"] = s.serverEndpoint
	}
	for k, v := range s.extensionAgentEnv() {
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

func (s *Service) sessionToolConfig(sessionID string) (map[string]string, string) {
	out := s.sessionToolEnvironment(sessionID)
	s.addCodexResourceMarker(out, strings.TrimSpace(sessionID))
	if len(out) == 0 {
		return nil, ""
	}
	keys := make([]string, 0, len(out))
	for k := range out {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(out[k])
		b.WriteByte(0)
	}
	return out, b.String()
}

// recordToolConfig remembers which tool environment one thread was configured
// with.
func (s *Service) recordToolConfig(sessionID, threadID, sig string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	s.toolEnvMu.Lock()
	if s.toolConfigBySession == nil {
		s.toolConfigBySession = make(map[string]string)
	}
	s.toolConfigBySession[sid] = strings.TrimSpace(threadID) + "|" + sig
	s.toolEnvMu.Unlock()
}

// toolConfigCurrent reports whether the loaded thread already carries the
// current tool environment for this session.
func (s *Service) toolConfigCurrent(sessionID, threadID, sig string, shellEnv map[string]string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return true
	}
	s.toolEnvMu.Lock()
	got, ok := s.toolConfigBySession[sid]
	s.toolEnvMu.Unlock()
	if !ok {
		return shellEnv["KONG_ZSH_RESOURCE_MARKER"] == ""
	}
	return got == strings.TrimSpace(threadID)+"|"+sig
}

// resetThreadToolConfigs forgets which threads already carry a tool
// environment. A recycled app-server process has no loaded threads, so every
// session must be configured again before its next turn.
func (s *Service) resetThreadToolConfigs() {
	s.toolEnvMu.Lock()
	s.toolConfigBySession = make(map[string]string)
	s.toolEnvMu.Unlock()
}

func protocolSandboxConfig(mode string) (protocol.SandboxMode, protocol.SandboxPolicy, protocol.AskForApproval) {
	switch NormalizeRuntimeMode(mode) {
	case RuntimeModeReadOnly:
		return protocol.SandboxModeReadOnly, protocol.SandboxPolicyReadOnly{}, protocol.AskForApproval(protocol.ApprovalPolicyOnRequest)
	case RuntimeModeWorkspaceWrite:
		return protocol.SandboxModeWorkspaceWrite, protocol.SandboxPolicyWorkspaceWrite{}, protocol.AskForApproval(protocol.ApprovalPolicyOnRequest)
	default:
		return protocol.SandboxModeDangerFullAccess, protocol.SandboxPolicyDangerFullAccess{}, protocol.AskForApproval(protocol.ApprovalPolicyNever)
	}
}

// StartTurn ensures a backing Codex thread exists/resumes, records prompt defaults, and starts a turn.
func (s *Service) StartTurn(ctx context.Context, sessionID, prompt, model, effort string) (Session, string, error) {
	return s.StartTurnWithOptions(ctx, sessionID, prompt, TurnOptions{Model: model, ReasoningEffort: effort})
}

// StartTurnWithSandbox ensures a backing thread exists/resumes with runtime policy applied and starts a turn.
func (s *Service) StartTurnWithSandbox(ctx context.Context, sessionID, prompt, model, effort, runtimeMode string) (Session, string, error) {
	return s.StartTurnWithOptions(ctx, sessionID, prompt, TurnOptions{Model: model, ReasoningEffort: effort, RuntimeMode: runtimeMode})
}

// StartTurnWithOptions starts a turn with optional service tier, file/image/audio attachments, skills, and mentions.
func (s *Service) StartTurnWithOptions(ctx context.Context, sessionID, prompt string, opts TurnOptions) (Session, string, error) {
	if !s.resourceTurnAllowed(sessionID, opts.resourceDiagnosticID) {
		return Session{}, "", ErrResourcePaused
	}
	s.consumeRestartInterruption(sessionID)
	return s.startTurnWithScheduling(ctx, sessionID, prompt, opts)
}

// consumeRestartInterruption clears the one-shot restart marker as soon as any
// new turn is requested, including a manual Continue that fails before start.
func (s *Service) consumeRestartInterruption(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	sess, _, ok := s.store.FindSession(sid)
	if !ok || !sess.InterruptedByRestart {
		return
	}
	if _, snap, err := s.store.UpdateSession(sid, func(st *Session) {
		st.InterruptedByRestart = false
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
}

func (s *Service) startTurnWithOptionsRaw(ctx context.Context, sessionID, prompt string, opts TurnOptions) (Session, string, error) {
	return s.executeScheduledOrDirectTurn(ctx, sessionID, prompt, opts)
}

func (s *Service) startCodexTurn(
	ctx context.Context,
	sess Session,
	proj Project,
	cwd string,
	prompt string,
	opts TurnOptions,
	plan TurnPlan,
	effProfile ExecutionProfile,
	effRuntime string,
	handoff *HandoffBundle,
	isScheduledOverride bool,
	mcpEndpoint string,
	mcpToken string,
	toolsSig string,
) (Session, string, error) {
	sessionID := sess.ID
	trimmedPrompt := strings.TrimSpace(prompt)
	cleanAttachments, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	if cwd == "" {
		cwd = proj.RootPath
	}

	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		s.diagOperationFailure("turn.start_failed", "appserver", sess, err)
		_, snap, _ := s.store.UpdateSession(sessionID, func(st *Session) {
			st.Status = "error"
			st.LastError = err.Error()
		})
		s.notifyIndexChanged(snap)
		return Session{}, "", err
	}

	effModel := strings.TrimSpace(effProfile.Model)
	if effModel == "" && sess.EffectiveEngine() == EngineCodex {
		effModel = sess.UserSelection.Model
	}
	effReasoning := strings.TrimSpace(effProfile.Effort)
	if effReasoning == "" && sess.EffectiveEngine() == EngineCodex {
		effReasoning = sess.UserSelection.Effort
	}
	effRuntime = NormalizeRuntimeMode(effRuntime)

	codexProj := proj
	codexProj.RootPath = cwd

	rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	defer cancel()

	devInstr, hasScheduledDevInstr := s.composeCodexDeveloperInstructions(sess, codexProj, plan, effProfile)
	keepExistingDevInstr := !hasScheduledDevInstr && hasActiveSchedulerReusingDevInstr(sess)

	threadID, resolvedModel, resolvedEffort, err := s.ensureThreadForSessionWithMCP(
		rpcCtx,
		proc,
		sess,
		codexProj,
		effModel,
		effReasoning,
		effRuntime,
		mcpEndpoint,
		mcpToken,
		toolsSig,
		devInstr,
		keepExistingDevInstr,
	)
	if err != nil {
		_, snap, _ := s.store.UpdateSession(sessionID, func(st *Session) {
			st.Status = "error"
			st.LastError = err.Error()
		})
		s.notifyIndexChanged(snap)
		return Session{}, "", err
	}
	if opts.resourceDiagnosticID != "" && threadID != sess.ActiveNativeThreadID() {
		return Session{}, "", errors.New("Codex resumed a different native thread")
	}
	// Reload sess if ensureThreadForSession updated side-chat state (e.g. ForkedFromParent / ContextDigest).
	if latestSess, _, ok := s.store.FindSession(sessionID); ok {
		sess = latestSess
	}

	cleanMedia = s.prepareSessionMediaForSend(sessionID, cleanMedia)
	cleanAttachments = syncAttachmentsFromMedia(cleanMedia)
	_ = cleanAttachments

	autoTitle := sess.Title
	if strings.TrimSpace(autoTitle) == "" {
		titleSeed := firstNonEmptyString(opts.TitleSeed, opts.titleSeed)
		if titleSeed == "" {
			titleSeed = trimmedPrompt
		}
		if titleSeed == "" && len(cleanMedia) > 0 {
			basePath := ""
			if cleanMedia[0].Path != "" {
				basePath = filepath.Base(cleanMedia[0].Path)
			}
			titleSeed = firstNonEmptyString(cleanMedia[0].Name, basePath, cleanMedia[0].URL, cleanMedia[0].FileID)
		} else if titleSeed == "" && len(cleanMentions) > 0 {
			titleSeed = cleanMentions[0].Name
		} else if titleSeed == "" && len(cleanSkills) > 0 {
			titleSeed = cleanSkills[0].Name
		}
		autoTitle = deriveSessionTitle(titleSeed)
	}

	nowMs := time.Now().UnixMilli()
	turnStartedAt := s.resolveTurnStartedAt(sessionID, opts.IsSchedulerTurn, nowMs)
	persistUserModel := !isScheduledOverride
	persistRuntimeMode := strings.TrimSpace(plan.RuntimeModeOverride) == ""
	updated, snap, err := s.store.UpdateSession(sessionID, func(st *Session) {
		st.BindProviderThread(DriverCodex, firstNonEmptyString(effProfile.ProviderInstanceID, "codex:default"), effProfile.ServerID, threadID, nowMs)
		st.Status = "running"
		st.InterruptedByRestart = false
		st.AwaitingInput = false
		st.HasUnread = false
		if st.LastUnreadKey != "" {
			st.AckedUnreadKey = st.LastUnreadKey
		}
		st.TurnStartedAt = &turnStartedAt
		st.SettledAt = nil
		st.LastError = ""
		if persistRuntimeMode {
			st.RuntimeMode = effRuntime
		}
		if persistUserModel {
			engineChanged := st.EffectiveEngine() != EngineCodex
			st.UserSelection.Driver = DriverCodex
			st.UserSelection.ProviderInstanceID = firstNonEmptyString(effProfile.ProviderInstanceID, "codex:default")
			if resolvedModel != "" {
				st.UserSelection.Model = resolvedModel
			} else if effModel != "" || engineChanged {
				st.UserSelection.Model = effModel
			}
			if resolvedEffort != "" {
				st.UserSelection.Effort = resolvedEffort
			} else if effReasoning != "" || engineChanged {
				st.UserSelection.Effort = effReasoning
			}
			if strings.TrimSpace(effProfile.ServiceTier) != "" || engineChanged {
				st.UserSelection.ServiceTier = strings.TrimSpace(effProfile.ServiceTier)
			}
		}
		if st.Title == "" && autoTitle != "" {
			st.Title = autoTitle
			st.TitleAuto = true
		}
		if handoff != nil && !isNativeSlashCommandPrompt(prompt) {
			st.PendingHandoff = nil
		}
	})
	if err != nil {
		s.diagOperationFailure("turn.start_failed", "persist_start", sess, err)
		return Session{}, "", err
	}
	updated.PendingCount = s.pendingCountForSession(sessionID)
	s.notifyIndexChanged(snap)

	// Persistent scheduler context (plan.AppendContext) and effProfile.AppendPrompt were already
	// delivered via ThreadStart/ThreadResume DeveloperInstructions (role: developer). Single-turn
	// guidance (plan.UserTurnContext, e.g. plan_review) stays in the user turn input so Codex keeps
	// its thread-level DeveloperInstructions stable across plan <-> plan_review cycles (matching
	// Claude/Antigravity and preserving prompt KV cache).
	promptPlan := plan
	promptPlan.AppendContext = slices.Clone(plan.UserTurnContext)
	providerPrompt := buildScheduledPrompt(prompt, promptPlan, handoff)
	mergeBackPrefix := ""
	if updated.SideChat != nil && updated.SideChat.MergeBackPending && strings.TrimSpace(updated.SideChat.MergeBackDigest) != "" {
		mergeBackPrefix = makeMergeBackPrefix(updated.SideChat.MergeBackDigest)
		providerPrompt = mergeBackPrefix + conversationContextSeparator + providerPrompt
	}
	if updated.IsSideChat() && (updated.SideChat == nil || !updated.SideChat.ContextDelivered) {
		if sideContext := sideChatInlineContext(updated); sideContext != "" {
			providerPrompt = sideContext + conversationContextSeparator + providerPrompt
		}
	}

	_, sandboxPolicy, approvalPolicy := protocolSandboxConfig(effRuntime)
	summaryMode := protocol.ReasoningSummaryModeAuto
	inputs := buildTurnInputs(providerPrompt, cleanMedia, cleanSkills, cleanMentions)
	params := protocol.TurnStartParams{
		ThreadID:       threadID,
		Cwd:            protocol.Ptr(cwd),
		ApprovalPolicy: &approvalPolicy,
		SandboxPolicy:  &sandboxPolicy,
		Summary:        &protocol.ReasoningSummaryWrapper{Value: summaryMode},
		Input:          inputs,
	}
	turnModel := firstNonEmptyString(effModel, updated.UserSelection.Model)
	turnEffort := firstNonEmptyString(effReasoning, updated.UserSelection.Effort)
	if turnModel != "" {
		params.Model = protocol.Ptr(turnModel)
	}
	if turnEffort != "" {
		re := protocol.ReasoningEffort(turnEffort)
		params.Effort = &re
	}
	appliedFast := false
	effTier := firstNonEmptyString(effProfile.ServiceTier, opts.ServiceTier)
	switch strings.ToLower(strings.TrimSpace(effTier)) {
	case string(protocol.ServiceTierFast), "priority":
		if s.agentModelSupportsFast(rpcCtx, proc, turnModel) {
			st := protocol.ServiceTierFast
			params.ServiceTier = protocol.OptionalNullable[protocol.ServiceTier]{Present: true, Value: &st}
			appliedFast = true
		} else {
			params.ServiceTier = protocol.OptionalNullable[protocol.ServiceTier]{Present: true}
		}
	case "default", "standard", "none":
		params.ServiceTier = protocol.OptionalNullable[protocol.ServiceTier]{Present: true}
	}

	pending := s.beginTurnStart(sessionID, opts.resourceDiagnosticID)
	if pending == nil {
		return Session{}, "", ErrResourcePaused
	}
	s.recordCodexWireRPC(sessionID, threadID, "turn/start", turnModel, turnEffort, "turn/start", providerPrompt)
	turnResp, err := proc.Client.Turn.Start(rpcCtx, params)
	if err != nil {
		s.diagOperationFailure("turn.start_failed", "turn/start", updated, err)
		if opts.resourceDiagnosticID == "" && !s.resourceTurnAllowed(sessionID, "") {
			err = errors.Join(err, errResourceTurnStartUnconfirmed, s.markResourceTurnStartUnconfirmed(sessionID))
		}
		s.abortTurnStart(sessionID, pending)
		if opts.resourceDiagnosticID != "" || errors.Is(err, errResourceTurnStartUnconfirmed) || !s.resourceTurnAllowed(sessionID, "") {
			return Session{}, "", err
		}
		return s.handleSynchronousStartError(ctx, sessionID, prompt, effProfile, opts.IsSchedulerTurn, err)
	}
	s.setTurnTrackingID(sessionID, turnResp.Turn.ID)

	if wantInterrupt := s.finishTurnStart(sessionID, pending, turnResp.Turn.ID); wantInterrupt && threadID != "" && turnResp.Turn.ID != "" {
		intCtx, intCancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, _ = proc.Client.Turn.Interrupt(intCtx, protocol.TurnInterruptParams{
			ThreadID: threadID,
			TurnID:   turnResp.Turn.ID,
		})
		intCancel()
	}
	if appliedFast {
		s.recordTurnSpeed(sessionID, turnResp.Turn.ID, usagesvc.SpeedFast)
	} else if params.ServiceTier.Present {
		s.recordTurnSpeed(sessionID, turnResp.Turn.ID, usagesvc.SpeedStandard)
	}
	_, turnSnap, turnSnapErr := s.store.UpdateSession(sessionID, func(st *Session) {
		st.MessageCount++
		if mergeBackPrefix != "" {
			sc := st.EnsureSideChatState()
			if updated.SideChat != nil && sc.MergeBackSourceSessionID == updated.SideChat.MergeBackSourceSessionID && sc.MergeBackDigest == updated.SideChat.MergeBackDigest {
				sc.MergeBackPending = false
				sc.MergeBackDigest = ""
				sc.MergeBackSourceSessionID = ""
			}
			if sc.MergeBackPrefix != "" && !slices.Contains(sc.MergeBackPrefixes, sc.MergeBackPrefix) {
				sc.MergeBackPrefixes = append(sc.MergeBackPrefixes, sc.MergeBackPrefix)
			}
			sc.MergeBackPrefix = mergeBackPrefix
			if !slices.Contains(sc.MergeBackPrefixes, mergeBackPrefix) {
				sc.MergeBackPrefixes = append(sc.MergeBackPrefixes, mergeBackPrefix)
			}
		}
		if st.IsSideChat() {
			sc := st.EnsureSideChatState()
			if turnID := turnResp.Turn.ID; turnID != "" && !slices.Contains(sc.OwnTurnIDs, turnID) {
				sc.OwnTurnIDs = append(sc.OwnTurnIDs, turnID)
			}
			sc.ContextDelivered = true
			sc.ForkPending = false
		}
	})
	if turnSnapErr == nil {
		s.notifyIndexChanged(turnSnap)
	} else {
		s.diagOperationFailure("turn.persistence_failed", "commit_started_turn", updated, turnSnapErr)
	}
	return updated, turnResp.Turn.ID, nil
}

// InterruptTurn cancels the currently running turn and any open blocking requests for sessionID, if any.
func (s *Service) InterruptTurn(ctx context.Context, sessionID string) error {
	return s.interruptTurn(ctx, sessionID, true)
}

func (s *Service) interruptTurn(ctx context.Context, sessionID string, pauseGoal bool) error {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	if sess.ResourcePaused() {
		return ErrResourcePaused
	}
	if sess.IsSubagent() {
		return s.interruptSubagentChild(ctx, sess)
	}
	pauseActiveGoal := func() {
		if !pauseGoal {
			return
		}
		if sess.Schedulers.Goal == nil || NormalizeThreadGoalStatus(sess.Schedulers.Goal.Status) != "active" {
			return
		}
		if s.hasRegisteredSlashHandlers() || s.hasLiveProviderSession(sessionID) {
			if updated, snap, err := s.store.UpdateSession(sessionID, func(st *Session) {
				if st.Schedulers.Goal != nil && NormalizeThreadGoalStatus(st.Schedulers.Goal.Status) == "active" {
					st.Schedulers.Goal.Status = "paused"
					st.Schedulers.Goal.UpdatedAt = time.Now().Unix()
				}
			}); err == nil {
				s.notifyIndexChanged(s.withPendingCounts(snap))
				s.NotifyToolsChanged(sessionID)
				s.EmitGoalState(sessionID, updated.Schedulers.Goal)
			}
			return
		}
		if _, err := s.SetThreadGoal(ctx, ThreadGoalSetOptions{
			SessionID: sessionID,
			Status:    "paused",
		}); err != nil {
			s.diagEvent("agent", "goal.pause_failed", map[string]any{
				"session_id": sessionID,
				"error":      redact.Line(err.Error()),
			})
		}
	}
	if handled, err := s.interruptLiveProviderSession(ctx, sessionID); handled {
		pauseActiveGoal()
		return err
	}
	if sess.EffectiveEngine() == EngineAntigravity {
		err := s.interruptAntigravityTurn(ctx, sess)
		pauseActiveGoal()
		return err
	}
	activeTurn := s.activeTurn(sessionID)
	threadID := sess.ActiveNativeThreadID()
	if threadID != "" {
		s.markAncestorTurnInterrupted(threadID, activeTurn)
	}
	s.cancelPendingRequestsForSession(sessionID, "cancelled")
	turnID, queued := s.activeOrRequestInterrupt(sessionID)
	for _, descID := range s.store.DescendantSessionIDs(sessionID) {
		if desc, _, found := s.store.FindSession(descID); found && desc.ProviderSubagent != nil && IsSubagentActiveStatus(desc.ProviderSubagent.Status) {
			_ = s.interruptSubagentChild(ctx, desc)
		}
	}
	if queued || threadID == "" || turnID == "" {
		pauseActiveGoal()
		return nil
	}
	proc, _, ok := s.currentProc()
	if !ok {
		pauseActiveGoal()
		return nil
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := proc.Client.Turn.Interrupt(rpcCtx, protocol.TurnInterruptParams{
		ThreadID: threadID,
		TurnID:   turnID,
	})
	pauseActiveGoal()
	return err
}

type sessionDiskFileStamp struct {
	modTimeUnixNano int64
	size            int64
}

const maxCachedSessionDiskHistories = 64

type hydrateFlight struct {
	done chan struct{}
	res  HydrateResult
	err  error
}

func cloneHydrateResult(src HydrateResult) HydrateResult {
	cp := src
	cp.SupplementalItems = slices.Clone(src.SupplementalItems)
	for i := range cp.SupplementalItems {
		cp.SupplementalItems[i].Item = cloneTurnItem(cp.SupplementalItems[i].Item)
	}
	if len(src.Turns) > 0 {
		cp.Turns = make([]HydrateTurn, len(src.Turns))
		for i, t := range src.Turns {
			cp.Turns[i] = cloneTurnForBudget(t)
		}
	}
	if len(src.PendingRequests) > 0 {
		cp.PendingRequests = make([]PendingRequest, len(src.PendingRequests))
		for i, r := range src.PendingRequests {
			cp.PendingRequests[i] = clonePendingRequest(r)
		}
	}
	if len(src.AnsweredInputs) > 0 {
		cp.AnsweredInputs = append([]AnsweredInputRecord(nil), src.AnsweredInputs...)
	}
	if len(src.QueuedTurns) > 0 {
		cp.QueuedTurns = append([]QueuedTurn(nil), src.QueuedTurns...)
	}
	if src.TokenUsage != nil {
		cp.TokenUsage = cloneTokenUsage(src.TokenUsage)
	}
	if src.Goal != nil {
		cp.Goal = cloneGoal(src.Goal)
	}
	if len(src.Warnings) > 0 {
		cp.Warnings = append([]string(nil), src.Warnings...)
	}
	if src.HasEarlierTurns != nil {
		v := *src.HasEarlierTurns
		cp.HasEarlierTurns = &v
	}
	if src.PromptSuggestion != nil {
		ps := *src.PromptSuggestion
		cp.PromptSuggestion = &ps
	}
	if len(src.ReplayedEvents) > 0 {
		cp.ReplayedEvents = make([]SessionEvent, len(src.ReplayedEvents))
		for i, ev := range src.ReplayedEvents {
			cp.ReplayedEvents[i] = cloneSessionEventForReplay(ev)
		}
	}
	return cp
}

// HydrateSession loads bounded turn history, open requests, and token usage for a session via Codex thread/read.
// Concurrent hydrates for the same session share one in-flight execution so rapid switches or multi-client
// refreshes do not duplicate provider RPCs or rollout disk scans.
func (s *Service) HydrateSession(ctx context.Context, sessionID string) (HydrateResult, error) {
	if strings.TrimSpace(sessionID) == "" {
		return HydrateResult{}, ErrSessionNotFound
	}
	s.hydrateFlightsMu.Lock()
	if s.hydrateFlights == nil {
		s.hydrateFlights = make(map[string]*hydrateFlight)
	}
	if flight, ok := s.hydrateFlights[sessionID]; ok {
		s.hydrateFlightsMu.Unlock()
		select {
		case <-flight.done:
			if flight.err != nil {
				return HydrateResult{}, flight.err
			}
			return cloneHydrateResult(flight.res), nil
		case <-ctx.Done():
			return HydrateResult{}, ctx.Err()
		}
	}
	flight := &hydrateFlight{done: make(chan struct{})}
	s.hydrateFlights[sessionID] = flight
	s.hydrateFlightsMu.Unlock()

	// Run the shared hydration with a detached bounded context so one caller
	// disconnecting mid-flight cannot abort a shared hydrate for another waiter.
	flightCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	go func() {
		defer cancel()
		res, err := s.hydrateSessionOnce(flightCtx, sessionID, nil)
		if err == nil {
			s.DecorateHydrateResultAttribution(&res)
		}
		flight.res = res
		flight.err = err
		s.hydrateFlightsMu.Lock()
		if s.hydrateFlights[sessionID] == flight {
			delete(s.hydrateFlights, sessionID)
		}
		s.hydrateFlightsMu.Unlock()
		close(flight.done)
	}()

	select {
	case <-flight.done:
		if flight.err != nil {
			return HydrateResult{}, flight.err
		}
		return cloneHydrateResult(flight.res), nil
	case <-ctx.Done():
		return HydrateResult{}, ctx.Err()
	}
}

// HydrateSessionWithKnownTurns hydrates a session while skipping already-known
// settled historical turns. For paginated Codex threads, known turns are pushed
// down into pagination so the server avoids unnecessary thread/items/list RPCs;
// other engines reuse singleflight + in-memory validated history caches and trim
// the wire payload via TrimHydrateResultForKnownTurns.
func (s *Service) HydrateSessionWithKnownTurns(ctx context.Context, sessionID string, known []KnownTurnFingerprint) (HydrateResult, error) {
	if len(known) == 0 {
		return s.HydrateSession(ctx, sessionID)
	}
	if sess, _, ok := s.store.FindSession(sessionID); ok &&
		sess.EffectiveEngine() == EngineCodex &&
		len(sess.DistinctProviderEngines()) <= 1 &&
		!sess.IsSideChat() &&
		!s.hasLiveProviderSession(sessionID) &&
		sess.NativeThreadIDForEngine(EngineCodex) != "" &&
		s.ProtocolProfile().UsePaginatedHydration {
		res, err := s.hydrateSessionOnce(ctx, sessionID, known)
		if err != nil {
			return HydrateResult{}, err
		}
		s.DecorateHydrateResultAttribution(&res)
		if res.IncrementalPrefixTurns == 0 {
			TrimHydrateResultForKnownTurns(&res, known)
		}
		return res, nil
	}
	res, err := s.HydrateSession(ctx, sessionID)
	if err != nil {
		return HydrateResult{}, err
	}
	TrimHydrateResultForKnownTurns(&res, known)
	return res, nil
}

// hydrateWithoutProviderHistory keeps the authoritative Turns field empty for
// older clients. The additive field carries recent durable cards within the
// normal attach budget and does not create provider paging cursors.
func (s *Service) hydrateWithoutProviderHistory(res HydrateResult) HydrateResult {
	res.SupplementalItems = []SupplementalHistoryItem{}
	trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	records := s.loadPersistedSchedulerEvents(res.Session.ID)
	if len(records) == 0 {
		return res
	}
	baseSize, _ := fullHydrateResultSize(&res)
	remaining := hydrateBudgetBytes - baseSize
	for i := len(records) - 1; i >= 0; i-- {
		rec := records[i]
		if rec.Item == nil || (rec.Item.ArtifactCard == nil && rec.Item.ExtensionEvent == nil && rec.Meta.Module != "resource_protection") {
			continue
		}
		entry := SupplementalHistoryItem{TurnID: rec.TurnID, Item: *rec.Item}
		data, err := json.Marshal(entry)
		if err != nil || len(data) > hydrateBudgetBytes-baseSize {
			continue
		}
		if len(data)+1 > remaining {
			break
		}
		remaining -= len(data) + 1
		entry.Item = cloneTurnItem(entry.Item)
		res.SupplementalItems = append(res.SupplementalItems, entry)
	}
	slices.Reverse(res.SupplementalItems)
	return res
}

func (s *Service) hydrateSessionOnce(ctx context.Context, sessionID string, known []KnownTurnFingerprint) (HydrateResult, error) {
	started := time.Now()
	s.FlushSession(sessionID)
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return HydrateResult{}, ErrSessionNotFound
	}
	if len(sess.DistinctProviderEngines()) > 1 {
		return s.hydrateMultiEngineSession(ctx, sess, proj)
	}
	if sess.EffectiveEngine() == EngineAntigravity && !s.hasLiveProviderSession(sessionID) {
		return s.hydrateAntigravitySession(ctx, sess)
	}
	if sess.EffectiveEngine() == EngineClaude {
		return s.hydrateClaudeSession(ctx, sess)
	}
	if s.isGenericACPSession(sess) {
		return s.hydrateACPSession(ctx, sess)
	}
	sess.PendingCount = s.pendingCountForSession(sessionID)
	res := HydrateResult{
		Session:         sess,
		ActiveTurnID:    s.activeTurn(sessionID),
		PendingRequests: s.PendingRequests(sessionID),
		AnsweredInputs:  s.answeredInputsForSession(sessionID),
		QueuedTurns:     s.QueuedTurns(sessionID),
		TokenUsage:      s.tokenUsageForSession(sessionID),
		Goal:            cloneGoal(sess.Schedulers.Goal),
		LastSeq:         s.SessionLastSeq(sessionID),
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" || (sess.EffectiveEngine() != EngineCodex && sess.EffectiveEngine() != EngineAntigravity) || s.hasLiveProviderSession(sessionID) {
		return s.hydrateWithoutProviderHistory(res), nil
	}

	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return HydrateResult{}, err
	}

	rpcCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	profile := s.ProtocolProfile()
	var (
		rawTurns           []protocol.Turn
		paginatedTruncated bool
		paginatedPrevID    string
		incrementalPrefix  int
		rolloutPath        string
		historyMode        protocol.ThreadHistoryMode
		ephemeral          bool
		preview            string
		threadName         string
	)
	readParams := protocol.ThreadReadParams{
		ThreadID: threadID,
	}
	if !profile.UsePaginatedHydration {
		readParams.IncludeTurns = protocol.Ptr(true)
	}
	readResp, err := proc.Client.Thread.Read(rpcCtx, readParams)
	if err != nil && !s.isThreadLoaded(threadID) {
		sandbox, _, approval := protocolSandboxConfig(sess.RuntimeMode)
		resumeParams := protocol.ThreadResumeParams{
			ThreadID:       threadID,
			Cwd:            protocol.Ptr(proj.RootPath),
			ApprovalPolicy: &approval,
			Sandbox:        &sandbox,
		}
		if profile.UsePaginatedHydration {
			resumeParams.ExcludeTurns = protocol.Ptr(true)
		}
		if sess.UserSelection.Model != "" {
			resumeParams.Model = protocol.Ptr(sess.UserSelection.Model)
		}
		if cfg := codexResumeEffortConfig(sess.UserSelection.Effort); len(cfg) > 0 {
			resumeParams.Config = cfg
		}
		if resumeResp, rErr := proc.Client.Thread.Resume(rpcCtx, resumeParams); rErr == nil {
			s.markThreadLoaded(resumeResp.Thread.ID)
			rawTurns = resumeResp.Thread.Turns
			historyMode = resumeResp.Thread.HistoryMode
			ephemeral = resumeResp.Thread.Ephemeral
			preview = resumeResp.Thread.Preview
			threadName = derefString(resumeResp.Thread.Name)
			if resumeResp.Thread.Path != nil {
				rolloutPath = *resumeResp.Thread.Path
				recordCodexRolloutPath(threadID, rolloutPath)
			}
			err = nil
		} else {
			err = fmt.Errorf("%v (resume: %w)", err, rErr)
		}
	} else if err == nil {
		rawTurns = readResp.Thread.Turns
		historyMode = readResp.Thread.HistoryMode
		ephemeral = readResp.Thread.Ephemeral
		preview = readResp.Thread.Preview
		threadName = derefString(readResp.Thread.Name)
		if readResp.Thread.Path != nil {
			rolloutPath = *readResp.Thread.Path
			recordCodexRolloutPath(threadID, rolloutPath)
		}
	}
	if err == nil && len(rawTurns) == 0 && profile.UsePaginatedHydration {
		switch {
		case !ephemeral && historyMode == protocol.ThreadHistoryModePaginated:
			if len(known) > 0 && !sess.IsSideChat() {
				rawTurns, paginatedTruncated, paginatedPrevID, incrementalPrefix = s.hydratePaginatedTurnsWithKnown(rpcCtx, proc, threadID, known)
			} else {
				rawTurns, paginatedTruncated, paginatedPrevID = s.hydratePaginatedTurnsWithPrev(rpcCtx, proc, threadID)
			}
		case ephemeral:
			if fullResp, fErr := proc.Client.Thread.Read(rpcCtx, protocol.ThreadReadParams{
				ThreadID:     threadID,
				IncludeTurns: protocol.Ptr(true),
			}); fErr == nil {
				rawTurns = fullResp.Thread.Turns
				if fullResp.Thread.Path != nil {
					rolloutPath = *fullResp.Thread.Path
					recordCodexRolloutPath(threadID, rolloutPath)
				}
			}
		case historyMode == protocol.ThreadHistoryModeLegacy && (strings.TrimSpace(preview) != "" || rolloutPath != ""):
			if fullResp, fErr := proc.Client.Thread.Read(rpcCtx, protocol.ThreadReadParams{
				ThreadID:     threadID,
				IncludeTurns: protocol.Ptr(true),
			}); fErr == nil {
				rawTurns = fullResp.Thread.Turns
				if fullResp.Thread.Path != nil {
					rolloutPath = *fullResp.Thread.Path
					recordCodexRolloutPath(threadID, rolloutPath)
				}
			}
		}
	}
	if err != nil {
		fields := map[string]any{
			"session_id": sess.ID,
			"thread_id":  threadID,
			"error":      redact.Line(err.Error()),
			"elapsed_ms": time.Since(started).Milliseconds(),
		}
		if isNoRolloutError(err) {
			fields["no_rollout"] = true
			res.LastSeq = s.SessionLastSeq(sessionID)
			s.diagEvent("agent", "thread.hydrate", fields)
			return s.hydrateWithoutProviderHistory(res), nil
		}
		s.diagEvent("agent", "thread.hydrate_error", fields)
		return HydrateResult{}, fmt.Errorf("hydrate thread %s: %w", threadID, err)
	}

	if preview != "" && strings.TrimSpace(threadName) == "" && !res.Session.IsSideChat() && !res.Session.IsCreation() && !res.Session.TitleAuto {
		if derived := deriveSessionTitle(preview); derived != "" && strings.TrimSpace(res.Session.Title) == derived {
			if _, snap, uErr := s.store.UpdateSession(sessionID, func(st *Session) {
				st.TitleAuto = true
			}); uErr == nil {
				res.Session.TitleAuto = true
				s.notifyIndexChanged(snap)
			}
		}
	}

	s.FlushSession(sessionID)
	turns := convertTurns(rawTurns)
	s.enrichHydratedTurns(sessionID, threadID, rawTurns, turns)
	s.overlayHydratedTurnMeta(sessionID, rawTurns, turns)
	s.foldHydratedSubagentItemsWithRollout(sess, rolloutPath, rawTurns, turns)
	hydrateCompactionItemsFromRollout(rolloutPath, turns)
	turns, res.ActiveTurnID = s.overlayLiveStreamOnHydrate(sessionID, res.ActiveTurnID, turns)
	turns = s.overlayPersistedSchedulerEvents(sessionID, turns)
	if current, _, ok := s.store.FindSession(sessionID); ok && current.ActiveNativeThreadID() == threadID {
		res.Session = current
	}
	turns, res.Session = s.hydrateSubagentInputItemsFromRollout(res.Session, rolloutPath, res.ActiveTurnID, turns)
	hasEarlierTurns := paginatedTruncated
	if res.Session.IsSideChat() && res.Session.SideChat != nil && res.Session.SideChat.ForkedFromParent {
		turns = filterSideChatTurns(turns, res.Session)
		ownCount := max(res.Session.MessageCount, len(res.Session.SideChat.OwnTurnIDs))
		paginatedTruncated = paginatedTruncated && len(turns) > 0 && len(turns) < ownCount
		if !paginatedTruncated || !sideChatOwnsTurn(res.Session, paginatedPrevID) {
			paginatedPrevID = ""
		}
		if !sideChatOwnsTurn(res.Session, res.ActiveTurnID) {
			res.ActiveTurnID = ""
		}
	}
	if res.Session.IsSideChat() {
		sc := res.Session.EnsureSideChatState()
		if latest := latestSideChatCompletedTurn(turns); latest >= 0 {
			sc.CompletedTurnID = turns[latest].TurnID
		} else if !hasEarlierTurns {
			sc.CompletedTurnID = ""
		}
	}
	if res.ActiveTurnID == "" && len(turns) > 0 {
		last := turns[len(turns)-1]
		if last.Status == string(protocol.TurnStatusInProgress) {
			res.ActiveTurnID = last.TurnID
		}
	}
	stripConversationContextFromTurns(turns, res.Session)
	res.Turns = turns
	res.Truncated = paginatedTruncated
	hasEarlier := paginatedTruncated
	res.HasEarlierTurns = &hasEarlier
	res.PreviousTurnID = paginatedPrevID
	res.IncrementalPrefixTurns = incrementalPrefix
	res.Session.PendingCount = s.pendingCountForSession(sessionID)
	res.PendingRequests = s.PendingRequests(sessionID)
	res.AnsweredInputs = s.answeredInputsForSession(sessionID)
	res.QueuedTurns = s.QueuedTurns(sessionID)
	s.hydrateTokenUsageFromRollout(sessionID, rolloutPath)
	res.TokenUsage = s.tokenUsageForSession(sessionID)
	res.TurnDiff = s.sessionTurnDiff(sessionID)
	res.Goal = cloneGoal(res.Session.Schedulers.Goal)
	res.Warnings = s.sessionWarnings(sessionID)
	res.ModelReroute = s.sessionModelReroute(sessionID)
	res.LastSeq = s.SessionLastSeq(sessionID)
	res.PromptSuggestion = s.PromptSuggestionForHydrate(sessionID, res)
	turnsBeforeTrim := len(res.Turns)
	trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	if s.restoreViewedImagesFromRollout(rpcCtx, sessionID, rolloutPath, res.Turns) {
		trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	}
	if res.IncrementalPrefixTurns > 0 && len(res.Turns) < turnsBeforeTrim {
		res.IncrementalPrefixTurns = 0
	}
	if threadID != "" {
		s.diagEvent("agent", "thread.hydrate", diagHydrateFields(sess, res, historyMode, ephemeral, rolloutPath, time.Since(started).Milliseconds()))
	}
	return res, nil
}

// Close shuts down the delta batcher, pending requests, binary operations, and shared codex app-server child process cleanly.
func (s *Service) Close() error {
	s.reqMu.Lock()
	s.reqClosed = true
	s.reqMu.Unlock()
	s.checkpointBackgroundWork(true)
	s.closeBinaryManager()
	s.closeAntigravityBinaryManager()
	s.closeAntigravityRuntime()
	s.closeClaudeRuntime()
	s.closeExternalCLIManager()
	s.cancelAllPromptSuggestions()
	s.cancelAllSessionTitleSamples()
	s.procMu.Lock()
	if s.closed {
		s.procMu.Unlock()
		return nil
	}
	s.closed = true
	proc := s.proc
	unsubs := s.unsubs
	s.proc = nil
	s.procNeedsRecycle = false
	s.procForceRecycle = false
	s.unsubs = nil
	s.loadedThreads = make(map[string]bool)
	s.sharedMCPBySession = make(map[sharedMCPThreadKey]sharedMCPAttachment)
	s.sessionMCPTokenBySess = make(map[string]sharedMCPToken)
	s.devInstrBySession = make(map[string]codexDevInstrAttachment)
	s.procMu.Unlock()
	if s.resourceMarkers != nil {
		s.agySpawnMu.Lock()
		if profileDir := s.antigravityProfileRootDir(); profileDir != "" {
			_ = updateAntigravityResourceHook(profileDir, false)
		}
		s.agySpawnMu.Unlock()
	}
	s.closeAutoArchiveManager()
	s.closeScheduledTasksManager()
	s.clearCachedCodexModels()
	s.resetThreadToolConfigs()

	s.cancelAllPendingRequests("cancelled")

	for _, unsub := range unsubs {
		if unsub != nil {
			unsub()
		}
	}
	s.closeSchedulerRuntime()
	s.batcher.Close()
	if s.drafts != nil {
		_ = s.drafts.Close()
	}
	if closer, ok := s.worktreeMgr.(interface{ Close() error }); ok && closer != nil {
		_ = closer.Close()
	}
	_ = s.store.Close()
	if s.db != nil {
		_ = s.db.Close()
	}
	if proc != nil {
		return proc.Close()
	}
	return nil
}

func (s *Service) readConfigJSON(key string, out any) bool {
	if s == nil || s.db == nil {
		return false
	}
	_, ok, err := s.db.GetConfigJSON(key, out)
	return err == nil && ok
}

func (s *Service) writeConfigJSON(key string, val any) error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.PutConfigJSON(key, 1, "", s.currentTime().UnixMilli(), val)
}

func (s *Service) deleteConfigKey(key string) {
	if s == nil || s.db == nil {
		return
	}
	_ = s.db.DeleteConfig(key)
}

func (s *Service) currentProc() (*appserver.Process, string, bool) {
	s.procMu.Lock()
	defer s.procMu.Unlock()
	if s.closed || s.proc == nil {
		return nil, s.codexPath, false
	}
	return s.proc, s.codexPath, true
}

func (s *Service) ensureProcess(ctx context.Context) (*appserver.Process, string, error) {
	s.procMu.Lock()
	if s.closed {
		s.procMu.Unlock()
		return nil, "", errors.New("codex service closed")
	}
	if s.proc != nil {
		proc, bin := s.proc, s.codexPath
		s.procMu.Unlock()
		return proc, bin, nil
	}
	s.procMu.Unlock()

	var (
		proc    *appserver.Process
		binPath string
		profile CodexProtocolProfile
		stderr  *stderrTail
		err     error
	)
	if s.processFactory != nil {
		proc, binPath, err = s.processFactory(ctx)
		profile = BuildProtocolProfile(ParseCodexServerVersion("", s.configuredServerVersion))
	} else {
		proc, binPath, profile, stderr, err = s.spawnRealProcess(ctx)
	}
	if err != nil {
		return nil, binPath, err
	}

	s.procMu.Lock()
	if s.closed {
		s.procMu.Unlock()
		_ = proc.Close()
		return nil, binPath, errors.New("codex service closed")
	}
	if s.proc != nil {
		// Another goroutine raced and initialized the shared process first.
		existing, existingBin := s.proc, s.codexPath
		s.procMu.Unlock()
		_ = proc.Close()
		return existing, existingBin, nil
	}

	unsubs := s.registerListeners(proc.Client, profile)
	s.proc = proc
	s.procNeedsRecycle = false
	s.procForceRecycle = false
	s.childStderr = stderr
	s.serverProfile = profile
	if binPath != "" {
		s.codexPath = binPath
	}
	s.unsubs = unsubs
	s.loadedThreads = make(map[string]bool)
	s.sharedMCPBySession = make(map[sharedMCPThreadKey]sharedMCPAttachment)
	s.sessionMCPTokenBySess = make(map[string]sharedMCPToken)
	s.devInstrBySession = make(map[string]codexDevInstrAttachment)
	s.codexExtraSkillRoots = nil
	s.codexExtraSkillRootsSet = false
	finalPath := s.codexPath
	s.procMu.Unlock()
	if s.processFactory == nil && s.resourceEvent != nil && proc.PID() > 0 {
		s.resourceEvent(resourcediag.Event{Kind: "root_start", Group: EngineCodex, PID: proc.PID()})
	}
	s.clearCachedCodexModels()
	s.resetThreadToolConfigs()
	s.syncCodexExtensionSkillRootsOnProc(ctx, proc, s.CodexExtensionSkillRoots(""))

	if s.processFactory == nil {
		go s.watchProcess(proc)
	}
	return proc, finalPath, nil
}

func (s *Service) spawnRealProcess(ctx context.Context) (*appserver.Process, string, CodexProtocolProfile, *stderrTail, error) {
	binPath, env, err := s.resolveRuntimeEnvironment(ctx)
	if err != nil {
		return nil, "", CodexProtocolProfile{}, nil, err
	}
	probed := s.probeBinaryVersionCached(ctx, binPath, env)
	// Keep the tail of the child's stderr: provider failures and engine panics
	// land there, and the process exits before anything else can capture them.
	stderr := newStderrTail(8192)
	proc, err := appserver.StartProcess(ctx, &appserver.ProcessOptions{
		BinaryPath:       binPath,
		Env:              env,
		InitializeParams: BuildInitializeParams(s.version, probed),
		Stderr:           stderr,
		ClientOptions: []appserver.ClientOption{
			// Typed-notification decode failures are otherwise swallowed: the SDK
			// reports them through this callback, and without it a dropped
			// item.completed looks exactly like the engine never sending one.
			appserver.WithHandlerErrorCallback(func(method string, handlerErr error) {
				s.diagEvent("agent", "sdk.handler_error", map[string]any{
					"method": method,
					"error":  redact.Line(handlerErr.Error()),
				})
			}),
		},
	})
	if err != nil {
		return nil, binPath, CodexProtocolProfile{}, stderr, fmt.Errorf("start codex app-server: %w", err)
	}
	initCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	initResp, err := proc.Initialize(initCtx)
	if err != nil {
		_ = proc.Close()
		return nil, binPath, CodexProtocolProfile{}, stderr, fmt.Errorf("initialize codex app-server: %w", err)
	}
	ver := ParseCodexServerVersion(initResp.UserAgent, probed.Raw)
	profile := BuildProtocolProfile(ver)
	s.diagEvent("agent", "appserver.start", map[string]any{
		"binary":      redact.Line(binPath),
		"cli_version": strings.TrimSpace(probed.Raw),
		"user_agent":  redact.Line(initResp.UserAgent),
		"mode":        profile.Mode,
		"server_ver":  ver.Raw,
		"paginated":   profile.UsePaginatedHydration,
	})
	return proc, binPath, profile, stderr, nil
}

func (s *Service) watchProcess(proc *appserver.Process) {
	waitErr := proc.Wait()
	if s.resourceEvent != nil && proc.PID() > 0 {
		s.resourceEvent(resourcediag.Event{Kind: "root_exit", Group: EngineCodex, PID: proc.PID()})
	}

	s.procMu.Lock()
	wasCurrent := s.proc == proc && !s.closed
	var unsubs []func()
	var stderrTail *stderrTail
	if wasCurrent {
		s.proc = nil
		s.procNeedsRecycle = false
		s.procForceRecycle = false
		stderrTail = s.childStderr
		s.childStderr = nil
		unsubs = s.unsubs
		s.unsubs = nil
		s.loadedThreads = make(map[string]bool)
		s.sharedMCPBySession = make(map[sharedMCPThreadKey]sharedMCPAttachment)
		s.sessionMCPTokenBySess = make(map[string]sharedMCPToken)
		s.devInstrBySession = make(map[string]codexDevInstrAttachment)
		s.codexExtraSkillRoots = nil
		s.codexExtraSkillRootsSet = false
	}
	s.procMu.Unlock()
	if wasCurrent {
		s.clearCachedCodexModels()
		s.resetThreadToolConfigs()
	}

	for _, unsub := range unsubs {
		if unsub != nil {
			unsub()
		}
	}
	if !wasCurrent {
		return
	}

	s.cancelAllPendingRequests("cancelled")
	s.invalidateSkillsCache()

	errMsg := "codex app-server exited"
	if waitErr != nil {
		errMsg = fmt.Sprintf("codex app-server exited: %v", waitErr)
	}
	exitFields := map[string]any{
		"was_current": wasCurrent,
		"clean":       waitErr == nil,
		"error":       redact.Line(errMsg),
	}
	if tail := strings.TrimSpace(stderrTail.Tail()); tail != "" {
		exitFields["stderr_tail"] = redact.Line(truncateUTF8Bytes(tail, 4096))
	}
	s.diagEvent("agent", "appserver.exit", exitFields)
	snap, failed := s.store.FailRunningSessions(errMsg)
	for _, sess := range failed {
		turnID := s.activeTurn(sess.ID)
		threadID := sess.ActiveNativeThreadID()
		if turnID != "" {
			s.batcher.FlushTurn(sess.ID, turnID)
		}
		s.settleAbortedCompactionItems(sess.ID, threadID, turnID, "failed")
		_ = s.clearActiveTurn(sess.ID)
		s.emitEvent(SessionEvent{
			Type:      "error",
			SessionID: sess.ID,
			ThreadID:  threadID,
			TurnID:    turnID,
			Error:     errMsg,
		})
		s.emitEvent(SessionEvent{
			Type:      "turn_completed",
			SessionID: sess.ID,
			ThreadID:  threadID,
			TurnID:    turnID,
			Status:    string(protocol.TurnStatusFailed),
			Error:     errMsg,
		})
	}
	s.resetAllRuntimeMaps()
	if len(failed) > 0 {
		s.notifyIndexChanged(snap)
	}
	for _, sess := range failed {
		if r := sess.ResourceProtection; r != nil && r.Engine == EngineCodex && r.Phase == ResourceProtectionDiagnosing {
			_ = s.failResourceProtection(r, "diagnosis_connection_closed", nil)
		}
	}
}

type codexDevInstrAttachment struct {
	threadID string
	text     string
}

func hasActiveSchedulerReusingDevInstr(sess Session) bool {
	if sess.Schedulers.Orchestrator != nil && sess.Schedulers.Orchestrator.Enabled {
		return true
	}
	if sess.Schedulers.Goal != nil && strings.EqualFold(strings.TrimSpace(sess.Schedulers.Goal.Status), "active") {
		return true
	}
	if sess.Schedulers.Swarm != nil && strings.TrimSpace(sess.Schedulers.Swarm.SwarmID) != "" {
		return true
	}
	return false
}

func (s *Service) composeCodexDeveloperInstructions(sess Session, proj Project, plan TurnPlan, effProfile ExecutionProfile) (string, bool) {
	var parts []string
	if sess.IsCreation() {
		if base := strings.TrimSpace(BuildCreationDeveloperInstructions(s.stateDir, proj.RootPath, os.Getenv("KONG_CREATION_HELPERS_DIR"))); base != "" {
			parts = append(parts, base)
		}
	}
	hasScheduled := false
	var ctxBlocks []string
	for _, blk := range plan.AppendContext {
		if t := strings.TrimSpace(blk); t != "" && !slices.Contains(ctxBlocks, t) {
			ctxBlocks = append(ctxBlocks, t)
		}
	}
	if ap := strings.TrimSpace(effProfile.AppendPrompt); ap != "" && !slices.Contains(ctxBlocks, ap) {
		ctxBlocks = append(ctxBlocks, ap)
	}
	if len(ctxBlocks) > 0 {
		hasScheduled = true
		parts = append(parts, schedulerContextOpenTag+"\n"+strings.Join(ctxBlocks, "\n\n")+"\n"+schedulerContextCloseTag)
	}
	return strings.Join(parts, "\n\n"), hasScheduled
}

func (s *Service) recordCodexDevInstr(sessionID, threadID, text string) {
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(threadID)
	if sid == "" || tid == "" {
		return
	}
	s.procMu.Lock()
	if s.devInstrBySession == nil {
		s.devInstrBySession = make(map[string]codexDevInstrAttachment)
	}
	if text == "" {
		delete(s.devInstrBySession, sid)
	} else {
		s.devInstrBySession[sid] = codexDevInstrAttachment{threadID: tid, text: text}
	}
	s.procMu.Unlock()
}

func (s *Service) codexDevInstrFor(sessionID, threadID string) (string, bool) {
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(threadID)
	if sid == "" || tid == "" {
		return "", false
	}
	s.procMu.Lock()
	att, ok := s.devInstrBySession[sid]
	s.procMu.Unlock()
	if !ok || att.threadID != tid {
		return "", false
	}
	return att.text, true
}

func (s *Service) ensureThreadForSession(
	ctx context.Context,
	proc *appserver.Process,
	sess Session,
	proj Project,
	model string,
	effort string,
	runtimeMode string,
) (threadID string, resolvedModel string, resolvedEffort string, err error) {
	baseDevInstr := ""
	if sess.IsCreation() {
		baseDevInstr = strings.TrimSpace(BuildCreationDeveloperInstructions(s.stateDir, proj.RootPath, os.Getenv("KONG_CREATION_HELPERS_DIR")))
	}
	return s.ensureThreadForSessionWithMCP(ctx, proc, sess, proj, model, effort, runtimeMode, "", "", "", baseDevInstr, false)
}

func (s *Service) ensureThreadForSessionWithMCP(
	ctx context.Context,
	proc *appserver.Process,
	sess Session,
	proj Project,
	model string,
	effort string,
	runtimeMode string,
	mcpEndpoint string,
	mcpToken string,
	toolsSig string,
	devInstr string,
	keepExistingDevInstr bool,
) (threadID string, resolvedModel string, resolvedEffort string, err error) {
	sandbox, _, approval := protocolSandboxConfig(runtimeMode)
	devInstr = strings.TrimSpace(devInstr)
	var developerInstructions *string
	if devInstr != "" {
		developerInstructions = protocol.Ptr(devInstr)
	}
	// The session tool environment (Kong session, project, and server endpoint)
	// is applied per thread, because one codex app-server process serves every
	// Agent session.
	shellEnv, toolSig := s.sessionToolConfig(sess.ID)

	curThreadID := sess.NativeThreadIDForEngine(EngineCodex)
	if curThreadID == "" {
		if sess.IsSideChat() && sess.SideChat != nil && sess.SideChat.ForkPending && strings.TrimSpace(sess.Lineage.ParentSessionID) != "" {
			if parent, _, ok := s.store.FindSession(sess.Lineage.ParentSessionID); ok && parent.ActiveNativeThreadID() != "" && parent.Status != "running" && !s.hasBackgroundWorkForSession(parent.ID, time.Now()) && len(s.QueuedTurns(parent.ID)) == 0 {
				forkParams := protocol.ThreadForkParams{
					ThreadID:              parent.ActiveNativeThreadID(),
					Cwd:                   protocol.Ptr(proj.RootPath),
					DeveloperInstructions: developerInstructions,
					ApprovalPolicy:        &approval,
					Sandbox:               &sandbox,
				}
				if s.ProtocolProfile().UsePaginatedHydration {
					forkParams.ExcludeTurns = protocol.Ptr(true)
				}
				if model != "" {
					forkParams.Model = protocol.Ptr(model)
				}
				if cfg := buildCodexThreadConfigWithShellEnv("", "", "", shellEnv); len(cfg) > 0 {
					forkParams.Config = cfg
				}
				resp, forkErr := proc.Client.Thread.Fork(ctx, forkParams)
				if forkErr == nil {
					s.markThreadLoaded(resp.Thread.ID)
					if resp.Thread.Path != nil {
						recordCodexRolloutPath(resp.Thread.ID, *resp.Thread.Path)
					}
					s.recordToolConfig(sess.ID, resp.Thread.ID, toolSig)
					s.recordCodexDevInstr(sess.ID, resp.Thread.ID, devInstr)
					s.recordCodexWireRPC(sess.ID, resp.Thread.ID, "thread/fork", firstNonEmptyString(resp.Model, model), effort, "thread/fork (developerInstructions)", devInstr)
					if _, _, updateErr := s.store.UpdateSession(sess.ID, func(st *Session) {
						st.BindProviderThread(DriverCodex, "codex:default", st.UserSelection.ServerID, resp.Thread.ID, 0)
						sc := st.EnsureSideChatState()
						sc.ForkPending = false
						sc.ForkedFromParent = true
						sc.ContextFraming = sideChatFraming
					}); updateErr != nil {
						s.diagOperationFailure("thread.prepare_failed", "persist_fork", sess, updateErr)
						return "", "", "", updateErr
					}
					if resp.ReasoningEffort != nil && effort == "" {
						effort = string(*resp.ReasoningEffort)
					}
					if resp.Model != "" && model == "" {
						model = resp.Model
					}
					return resp.Thread.ID, model, effort, nil
				}
				s.diagOperationFailure("sidechat.fork_fallback", "thread/fork", sess, forkErr)
			}
		}
		if sess.IsSideChat() && (sess.SideChat == nil || (!sess.SideChat.ContextDelivered && sess.SideChat.ContextDigest == "")) {
			framing, digest := s.buildSideChatContext(ctx, sess)
			if _, _, err := s.store.UpdateSession(sess.ID, func(st *Session) {
				sc := st.EnsureSideChatState()
				sc.ContextFraming = framing
				sc.ContextDigest = digest
			}); err != nil {
				s.diagOperationFailure("thread.prepare_failed", "persist_sidechat_context", sess, err)
				return "", "", "", err
			}
		}
		params := protocol.ThreadStartParams{
			Cwd:                   protocol.Ptr(proj.RootPath),
			DeveloperInstructions: developerInstructions,
			ApprovalPolicy:        &approval,
			Sandbox:               &sandbox,
		}
		if model != "" {
			params.Model = protocol.Ptr(model)
		}
		if cfg := buildCodexThreadConfigWithShellEnv("", mcpEndpoint, mcpToken, shellEnv); len(cfg) > 0 {
			params.Config = cfg
		}
		resp, err := proc.Client.Thread.Start(ctx, params)
		if err != nil {
			s.diagOperationFailure("thread.prepare_failed", "thread/start", sess, err)
			return "", "", "", err
		}
		s.markThreadLoaded(resp.Thread.ID)
		if resp.Thread.Path != nil {
			recordCodexRolloutPath(resp.Thread.ID, *resp.Thread.Path)
		}
		s.recordToolConfig(sess.ID, resp.Thread.ID, toolSig)
		s.recordCodexDevInstr(sess.ID, resp.Thread.ID, devInstr)
		s.recordCodexWireRPC(sess.ID, resp.Thread.ID, "thread/start", firstNonEmptyString(resp.Model, model), effort, "thread/start (developerInstructions)", devInstr)
		if mcpEndpoint != "" && mcpToken != "" {
			s.recordSharedMCPAttachment(sess.ID, resp.Thread.ID, mcpEndpoint, mcpToken, toolsSig)
		}
		if resp.ReasoningEffort != nil && effort == "" {
			effort = string(*resp.ReasoningEffort)
		}
		if resp.Model != "" && model == "" {
			model = resp.Model
		}
		return resp.Thread.ID, model, effort, nil
	}

	loaded := s.isThreadLoaded(curThreadID)
	mcpCurrent := s.isSharedMCPAttached(sess.ID, curThreadID, mcpEndpoint, mcpToken, toolsSig)
	toolCfgCurrent := s.toolConfigCurrent(sess.ID, curThreadID, toolSig, shellEnv)
	prevDevInstr, hasPrevDevInstr := s.codexDevInstrFor(sess.ID, curThreadID)
	effectiveDevInstr := devInstr
	devInstrCurrent := true
	if loaded {
		if keepExistingDevInstr && hasPrevDevInstr && prevDevInstr != "" {
			effectiveDevInstr = prevDevInstr
			devInstrCurrent = true
		} else {
			devInstrCurrent = (hasPrevDevInstr && prevDevInstr == effectiveDevInstr) || (!hasPrevDevInstr && effectiveDevInstr == "")
		}
	}
	if loaded && mcpCurrent && toolCfgCurrent && devInstrCurrent {
		return curThreadID, model, effort, nil
	}
	// codex app-server caches each loaded thread's MCP tool list and developer
	// instructions in memory and does not re-fetch tools/list when thread/resume
	// targets an already-loaded thread. Unsubscribe first so thread/resume reloads
	// the thread cleanly with the updated tool catalog and developer instructions.
	if loaded && (!mcpCurrent || !toolCfgCurrent || !devInstrCurrent) {
		var reasons []string
		if !mcpCurrent {
			reasons = append(reasons, "mcp_changed")
		}
		if !toolCfgCurrent {
			reasons = append(reasons, "tool_cfg_changed")
		}
		if !devInstrCurrent {
			reasons = append(reasons, "developer_instructions_changed")
		}
		s.recordCodexWireRPC(sess.ID, curThreadID, "thread/unsubscribe", model, effort, "thread/unsubscribe ("+strings.Join(reasons, ", ")+")", "Reload thread before thread/resume: "+strings.Join(reasons, ", "))
		if _, uErr := proc.Client.Thread.Unsubscribe(ctx, protocol.ThreadUnsubscribeParams{
			ThreadID: curThreadID,
		}); uErr != nil {
			s.diagOperationFailure("thread.unsubscribe_before_resume", "thread/unsubscribe", sess, uErr)
		}
		s.unmarkThreadLoaded(curThreadID)
	}
	var resumeDevInstr *string
	if effectiveDevInstr != "" {
		resumeDevInstr = protocol.Ptr(effectiveDevInstr)
	} else if hasPrevDevInstr && prevDevInstr != "" {
		empty := ""
		resumeDevInstr = &empty
	}
	resumeParams := protocol.ThreadResumeParams{
		ThreadID:              curThreadID,
		Cwd:                   protocol.Ptr(proj.RootPath),
		DeveloperInstructions: resumeDevInstr,
		ApprovalPolicy:        &approval,
		Sandbox:               &sandbox,
	}
	if s.ProtocolProfile().UsePaginatedHydration {
		resumeParams.ExcludeTurns = protocol.Ptr(true)
	}
	if model != "" {
		resumeParams.Model = protocol.Ptr(model)
	}
	if cfg := buildCodexThreadConfigWithShellEnv(effort, mcpEndpoint, mcpToken, shellEnv); len(cfg) > 0 {
		resumeParams.Config = cfg
	}
	resp, err := proc.Client.Thread.Resume(ctx, resumeParams)
	if err != nil {
		s.diagOperationFailure("thread.prepare_failed", "thread/resume", sess, err)
		return "", "", "", err
	}
	if resp.Thread.ID != curThreadID {
		return "", "", "", errors.New("Codex resumed a different native thread")
	}
	s.markThreadLoaded(resp.Thread.ID)
	if resp.Thread.Path != nil {
		recordCodexRolloutPath(resp.Thread.ID, *resp.Thread.Path)
	}
	s.recordToolConfig(sess.ID, resp.Thread.ID, toolSig)
	s.recordCodexDevInstr(sess.ID, resp.Thread.ID, effectiveDevInstr)
	resumeRPCBody := effectiveDevInstr
	if resumeRPCBody == "" && resumeDevInstr != nil {
		resumeRPCBody = "(developerInstructions cleared)"
	}
	s.recordCodexWireRPC(sess.ID, resp.Thread.ID, "thread/resume", firstNonEmptyString(resp.Model, model), effort, "thread/resume (developerInstructions)", resumeRPCBody)
	if mcpEndpoint != "" && mcpToken != "" {
		s.recordSharedMCPAttachment(sess.ID, resp.Thread.ID, mcpEndpoint, mcpToken, toolsSig)
	} else {
		s.clearSharedMCPAttachment(sess.ID)
	}
	if resp.ReasoningEffort != nil && effort == "" {
		effort = string(*resp.ReasoningEffort)
	}
	if resp.Model != "" && model == "" {
		model = resp.Model
	}
	return resp.Thread.ID, model, effort, nil
}

func (s *Service) isThreadLoaded(threadID string) bool {
	s.procMu.Lock()
	defer s.procMu.Unlock()
	return s.loadedThreads[threadID]
}

func (s *Service) markThreadLoaded(threadID string) {
	s.procMu.Lock()
	defer s.procMu.Unlock()
	s.loadedThreads[threadID] = true
}

func (s *Service) registerListeners(client *protocol.Client, profile CodexProtocolProfile) []func() {
	s.bindApprovalHandlers(client, profile)

	unsubs := []func(){
		client.AddTurnStartedListener(func(n protocol.TurnStartedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				s.registerPendingChildTurn(n.ThreadID, n.Turn.ID)
				return
			}
			s.recordResourceSessionEvent(EngineCodex, SessionEvent{
				Type: "turn_started", SessionID: sess.ID, TurnID: n.Turn.ID,
			})
			if sess.IsSubagent() {
				s.handleChildTurnStarted(sess, n)
				return
			}
			s.clearInterruptedThreadMarker(n.ThreadID)
			wantInterrupt := s.onNotificationTurnStarted(sess.ID, n.Turn.ID)
			var existingOwnTurns []string
			if sess.SideChat != nil {
				existingOwnTurns = sess.SideChat.OwnTurnIDs
			}
			recordOwnTurn := sess.IsSideChat() && n.Turn.ID != "" && !slices.Contains(existingOwnTurns, n.Turn.ID)
			if recordOwnTurn || sess.Status != "running" || sess.HasUnread || sess.LastError != "" || sess.TurnStartedAt == nil || sess.SettledAt != nil {
				if _, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
					if recordOwnTurn {
						sc := st.EnsureSideChatState()
						if !slices.Contains(sc.OwnTurnIDs, n.Turn.ID) {
							sc.OwnTurnIDs = append(sc.OwnTurnIDs, n.Turn.ID)
						}
					}
					st.Status = "running"
					st.InterruptedByRestart = false
					st.AwaitingInput = false
					st.HasUnread = false
					if st.LastUnreadKey != "" {
						st.AckedUnreadKey = st.LastUnreadKey
					}
					if st.TurnStartedAt == nil {
						v := time.Now().UnixMilli()
						if cycleStart := s.currentTurnCycleStartedAt(sess.ID); cycleStart > 0 {
							v = cycleStart
						}
						st.TurnStartedAt = &v
					}
					st.SettledAt = nil
					st.LastError = ""
				}); err == nil {
					s.notifyIndexChanged(snap)
				}
			}
			s.emitEvent(SessionEvent{
				Type:      "turn_started",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.Turn.ID,
				Status:    string(n.Turn.Status),
			})
			if wantInterrupt && n.Turn.ID != "" {
				if curProc, _, ok := s.currentProc(); ok {
					go func(c *protocol.Client, threadID, turnID string) {
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						_, _ = c.Turn.Interrupt(ctx, protocol.TurnInterruptParams{
							ThreadID: threadID,
							TurnID:   turnID,
						})
					}(curProc.Client, n.ThreadID, n.Turn.ID)
				}
			}
		}),
		client.AddItemStartedListener(func(n protocol.ItemStartedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			if s.handleParentSubagentWireItem(sess, n.ThreadID, n.TurnID, n.Item.Value) {
				return
			}
			clientID := userMessageClientID(n.Item.Value)
			ti, ok := convertThreadItem(n.Item.Value)
			if !ok {
				return
			}
			if ti.Kind == "user" && clientID != "" && s.isSteeredClientID(sess.ID, clientID) {
				return
			}
			s.enrichSessionThreadItem(sess.ID, n.ThreadID, n.Item.Value, &ti)
			if ti.Kind == "user" {
				ti.Text = StripConversationContext(ti.Text, sess)
			}
			if ti.Kind != "user" && ti.ID != "" {
				s.markThoughtStarted(sess.ID, n.TurnID, ti.ID)
			}
			if ti.StartedAtMs <= 0 {
				ti.StartedAtMs = time.Now().UnixMilli()
			}
			if itemStartsAtResponseEnd(ti.Kind) {
				s.closeDecodeWindowAtToolStart(sess.ID, time.Now())
			}
			if ti.Kind == "file_change" && ti.ID != "" {
				s.setLiveFileChanges(sess.ID, n.TurnID, ti.ID, ti.Changes)
			}
			s.applyTrackedItemMeta(sess.ID, n.TurnID, clientID, &ti)
			if ti.Kind == "compaction" {
				ti.Status = "running"
				s.noteCompactionItemStarted(sess.ID, &ti)
				s.markCompactionItemRunning(sess.ID, n.TurnID, ti.ID)
			}
			s.diagEvent("agent", "item.started", map[string]any{
				"session_id":  sess.ID,
				"thread_id":   n.ThreadID,
				"turn_id":     n.TurnID,
				"item_id":     ti.ID,
				"kind":        ti.Kind,
				"duration_ms": ti.DurationMs,
			})
			if sess.IsSubagent() {
				s.reportSubagentProgress(sess, ti)
			}
			tiCopy := ti
			s.emitResourceSessionEvent(EngineCodex, SessionEvent{
				Type:               "item_started",
				SessionID:          sess.ID,
				ThreadID:           n.ThreadID,
				TurnID:             n.TurnID,
				ItemID:             ti.ID,
				Status:             ti.Kind,
				Phase:              ti.Phase,
				Text:               ti.Text,
				ThoughtSummary:     ti.ThoughtSummary,
				ThoughtText:        ti.ThoughtText,
				DurationMs:         ti.DurationMs,
				HandlerAttribution: ti.HandlerAttribution,
				Item:               &tiCopy,
			})
		}),
		client.AddReasoningSummaryPartAddedListener(func(n protocol.ReasoningSummaryPartAddedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			s.batcher.Add(SessionEvent{
				Type:         "reasoning_summary_part",
				SessionID:    sess.ID,
				ThreadID:     n.ThreadID,
				TurnID:       n.TurnID,
				ItemID:       n.ItemID,
				SummaryIndex: n.SummaryIndex,
			})
		}),
		client.AddReasoningSummaryTextDeltaListener(func(n protocol.ReasoningSummaryTextDeltaNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			s.noteOutputDelta(sess.ID, outputDeltaReasoning, len(n.Delta), time.Now())
			s.batcher.Add(SessionEvent{
				Type:         "reasoning_summary_delta",
				SessionID:    sess.ID,
				ThreadID:     n.ThreadID,
				TurnID:       n.TurnID,
				ItemID:       n.ItemID,
				SummaryIndex: n.SummaryIndex,
				Delta:        n.Delta,
			})
		}),
		client.AddReasoningTextDeltaListener(func(n protocol.ReasoningTextDeltaNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			s.noteOutputDelta(sess.ID, outputDeltaReasoning, len(n.Delta), time.Now())
			sep := s.noteReasoningContentChunk(sess.ID, n.TurnID, n.ItemID, n.ContentIndex)
			s.batcher.Add(SessionEvent{
				Type:      "reasoning_text_delta",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				ItemID:    n.ItemID,
				Delta:     sep + n.Delta,
			})
		}),
		client.AddAgentMessageDeltaListener(func(n protocol.AgentMessageDeltaNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			ev := SessionEvent{
				Type:      "agent_delta",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				ItemID:    n.ItemID,
				Delta:     n.Delta,
			}
			if phase, kind := s.lookupLiveItemPhaseAndKind(sess.ID, n.TurnID, n.ItemID); phase != "" || kind != "" {
				ev.Phase = phase
				ev.Status = kind
			}
			if rate, push := s.noteOutputDelta(sess.ID, outputDeltaText, len(n.Delta), time.Now()); push {
				s.pushOutputRate(sess.ID, n.ThreadID, &rate)
			}
			s.batcher.Add(ev)
		}),
		client.AddPlanDeltaListener(func(n protocol.PlanDeltaNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			s.batcher.Add(SessionEvent{
				Type:      "plan_delta",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				ItemID:    n.ItemID,
				Delta:     n.Delta,
			})
		}),
		client.AddCommandExecutionOutputDeltaListener(func(n protocol.CommandExecutionOutputDeltaNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			s.batcher.Add(SessionEvent{
				Type:      "command_output_delta",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				ItemID:    n.ItemID,
				Delta:     n.Delta,
			})
		}),
		client.AddFileChangePatchUpdatedListener(func(n protocol.FileChangePatchUpdatedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			ti := TurnItem{ID: n.ItemID, Kind: "file_change", Changes: convertFileChanges(n.Changes)}
			s.setLiveFileChanges(sess.ID, n.TurnID, n.ItemID, ti.Changes)
			s.emitEvent(SessionEvent{
				Type:      "file_change_updated",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				ItemID:    n.ItemID,
				Item:      &ti,
			})
		}),
		client.AddMcpToolCallProgressListener(func(n protocol.McpToolCallProgressNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			s.emitEvent(SessionEvent{
				Type:      "mcp_progress",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				ItemID:    n.ItemID,
				Text:      n.Message,
			})
		}),
		client.AddItemCompletedListener(func(n protocol.ItemCompletedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			itemID := threadItemID(n.Item.Value)
			if itemID != "" {
				s.batcher.FlushItem(sess.ID, n.TurnID, itemID)
			}
			if s.handleParentSubagentWireItem(sess, n.ThreadID, n.TurnID, n.Item.Value) {
				return
			}
			clientID := userMessageClientID(n.Item.Value)
			ti, ok := convertThreadItem(n.Item.Value)
			if !ok {
				return
			}
			if ti.Kind == "user" && clientID != "" && s.isSteeredClientID(sess.ID, clientID) {
				return
			}
			s.enrichSessionThreadItem(sess.ID, n.ThreadID, n.Item.Value, &ti)
			if ti.Kind == "user" {
				ti.Text = StripConversationContext(ti.Text, sess)
			}
			if ti.Kind != "user" && ti.ID != "" {
				elapsedMs := s.takeThoughtDurationMs(sess.ID, n.TurnID, ti.ID)
				if ti.DurationMs <= 0 {
					ti.DurationMs = elapsedMs
				}
			}
			if ti.CompletedAtMs <= 0 {
				ti.CompletedAtMs = time.Now().UnixMilli()
			}
			if ti.Kind == "file_change" && ti.ID != "" {
				s.deleteLiveFileChanges(sess.ID, n.TurnID, ti.ID)
			}
			s.applyTrackedItemMeta(sess.ID, n.TurnID, clientID, &ti)
			if ti.Kind == "compaction" {
				s.unmarkCompactionItemRunning(sess.ID, n.TurnID, ti.ID)
				s.noteCompactionItemCompleted(sess.ID, &ti)
				s.noteCompactionContextRestoreNeeded(sess.ID)
				s.observeStep(context.Background(), sess.ID, StepEvent{
					TurnID: n.TurnID,
					ItemID: ti.ID,
					Kind:   StepKindCompaction,
				})
			}
			s.diagEvent("agent", "item.completed", map[string]any{
				"session_id":  sess.ID,
				"thread_id":   n.ThreadID,
				"turn_id":     n.TurnID,
				"item_id":     ti.ID,
				"kind":        ti.Kind,
				"duration_ms": ti.DurationMs,
			})
			if sess.IsSubagent() {
				s.reportSubagentProgress(sess, ti)
			}
			switch ti.Kind {
			case "command":
				s.observeStep(context.Background(), sess.ID, StepEvent{
					TurnID:     n.TurnID,
					ItemID:     ti.ID,
					Kind:       StepKindCommand,
					Command:    ti.Command,
					Cwd:        ti.Cwd,
					ExitCode:   ti.ExitCode,
					Output:     ti.Output,
					StderrTail: ti.Output,
					DurationMs: ti.DurationMs,
				})
			case "file_change":
				s.observeStep(context.Background(), sess.ID, StepEvent{
					TurnID:  n.TurnID,
					ItemID:  ti.ID,
					Kind:    StepKindFileChange,
					Changes: slices.Clone(ti.Changes),
				})
			case "mcp_tool":
				s.observeStep(context.Background(), sess.ID, StepEvent{
					TurnID:   n.TurnID,
					ItemID:   ti.ID,
					Kind:     StepKindToolCall,
					ToolName: ti.ToolName,
					Output:   ti.Output,
				})
			}
			tiCopy := ti
			s.emitResourceSessionEvent(EngineCodex, SessionEvent{
				Type:               "item_completed",
				SessionID:          sess.ID,
				ThreadID:           n.ThreadID,
				TurnID:             n.TurnID,
				ItemID:             ti.ID,
				Status:             ti.Kind,
				Phase:              ti.Phase,
				Text:               ti.Text,
				ThoughtSummary:     ti.ThoughtSummary,
				ThoughtText:        ti.ThoughtText,
				DurationMs:         ti.DurationMs,
				HandlerAttribution: ti.HandlerAttribution,
				Item:               &tiCopy,
			})
		}),
		client.AddTurnCompletedListener(func(n protocol.TurnCompletedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			s.recordResourceSessionEvent(EngineCodex, SessionEvent{
				Type: "turn_completed", SessionID: sess.ID, TurnID: n.Turn.ID,
			})
			s.batcher.FlushTurn(sess.ID, n.Turn.ID)
			s.cancelPendingRequestsForTurn(sess.ID, n.Turn.ID, "cancelled")
			s.settleAbortedCompactionItems(sess.ID, n.ThreadID, n.Turn.ID, compactionTerminalStatusFromTurn(n.Turn.Status))
			elapsedMs := s.completeTurnRuntime(sess.ID, n.Turn.ID)
			durMs := elapsedMs
			if n.Turn.DurationMs != nil && *n.Turn.DurationMs > 0 {
				durMs = *n.Turn.DurationMs
			}

			nextStatus := mapTurnStatusToSessionStatus(n.Turn.Status)
			errMsg := ""
			if n.Turn.Error != nil {
				errMsg = n.Turn.Error.Message
			}
			// Field diagnostics: record what the backend actually produced for
			// this turn. Sessions that render as "Worked for Ns" with no reply
			// can then be traced to a missing final agent item here.
			var completedTurnItems []TurnItem
			if turnTurns := convertTurns([]protocol.Turn{n.Turn}); len(turnTurns) == 1 {
				s.enrichHydratedTurns(sess.ID, n.ThreadID, []protocol.Turn{n.Turn}, turnTurns)
				s.overlayHydratedTurnMeta(sess.ID, []protocol.Turn{n.Turn}, turnTurns)
				s.foldHydratedSubagentItems(sess, []protocol.Turn{n.Turn}, turnTurns)
				stripConversationContextFromTurns(turnTurns, sess)
				kinds, hasAnswer, answerLen, lastKind := diagTurnItemStats(turnTurns[0].Items)
				fields := map[string]any{
					"session_id":    sess.ID,
					"thread_id":     n.ThreadID,
					"turn_id":       n.Turn.ID,
					"status":        string(n.Turn.Status),
					"duration_ms":   durMs,
					"items":         len(turnTurns[0].Items),
					"item_kinds":    kinds,
					"has_answer":    hasAnswer,
					"last_kind":     lastKind,
					"turns_persist": true,
				}
				if hasAnswer {
					fields["answer_len"] = answerLen
				}
				if errMsg != "" {
					fields["error"] = redact.Line(errMsg)
				}
				s.diagEvent("agent", "turn.completed", fields)
				if n.Turn.Status == protocol.TurnStatusCompleted && !hasAnswer && len(turnTurns[0].Items) > 0 {
					s.diagEvent("agent", "turn.answer_missing", fields)
				}
				if len(turnTurns[0].Items) > 0 {
					if trimmed, _ := trimHydrateTurnsToBudget(sess, "", turnTurns, 256*1024); len(trimmed) == 1 {
						completedTurnItems = trimmed[0].Items
					}
				}
			}
			restoreItems := s.takePendingContextRestoreItems(sess.ID)
			willDrainQueue := (!sess.IsSubagent() || !sess.IsProviderNativeSubagent()) &&
				s.hasQueuedTurns(sess.ID) &&
				(n.Turn.Status == protocol.TurnStatusCompleted ||
					(n.Turn.Status == protocol.TurnStatusInterrupted && s.hasQueuedPriorityTurn(sess.ID)))
			tr := s.takeTurnTrackingForCompletion(sess.ID, n.Turn.ID)
			codexOutcomeStatus := "completed"
			switch n.Turn.Status {
			case protocol.TurnStatusFailed:
				codexOutcomeStatus = "failed"
			case protocol.TurnStatusInterrupted:
				codexOutcomeStatus = "interrupted"
			}
			codexOutcome := s.buildTurnOutcome(sess.ID, n.Turn.ID, codexOutcomeStatus, errMsg, durMs, tr, sess)
			if codexOutcome.AssistantText == "" {
				for _, item := range completedTurnItems {
					if item.Kind == "assistant" && item.Text != "" {
						codexOutcome.AssistantText = item.Text
					}
				}
			}
			resourcePaused := !s.resourceTurnAllowed(sess.ID, "")
			willDrainQueue = willDrainQueue && !resourcePaused
			schedHandlesPostTurn := !resourcePaused && s.HookChain() != nil && (!allSchedulersNil(&sess) || codexOutcome.IsRateLimited || codexOutcome.IsTransientFault)
			if !schedHandlesPostTurn {
				s.clearTurnCycleStartedAt(sess.ID)
			}
			holdRunning := s.beginPostTurnSettlement(turnCompletionState{
				sessionID:      sess.ID,
				turnID:         n.Turn.ID,
				turnStatus:     codexOutcomeStatus,
				terminalStatus: nextStatus,
				errMsg:         errMsg,
				suppressUnread: n.Turn.Status == protocol.TurnStatusInterrupted || willDrainQueue || sess.IsHiddenChild(),
				markSideChat:   n.Turn.Status == protocol.TurnStatusCompleted,
			}, willDrainQueue, schedHandlesPostTurn)
			var resourceAnswer string
			if tr != nil && tr.resourceDiagnosticID != "" {
				resourceAnswer = resourceDiagnosticAnswer(completedTurnItems)
				if resourceAnswer == "" {
					resourceAnswer = s.liveResourceDiagnosticAnswer(sess.ID, n.Turn.ID)
				}
			}
			s.emitEvent(SessionEvent{
				Type:         "turn_completed",
				SessionID:    sess.ID,
				ThreadID:     n.ThreadID,
				TurnID:       n.Turn.ID,
				Status:       string(n.Turn.Status),
				DurationMs:   durMs,
				Error:        errMsg,
				WillContinue: holdRunning,
				TurnItems:    completedTurnItems,
			})
			s.pushOutputRate(sess.ID, n.ThreadID, nil)
			if resourcePaused || !s.resourceTurnAllowed(sess.ID, "") {
				if tr != nil && tr.resourceDiagnosticID != "" {
					codexOutcome.Status = string(n.Turn.Status)
					codexOutcome.AssistantText = resourceAnswer
					go s.completeResourceDiagnostic(sess.ID, n.ThreadID, tr.resourceDiagnosticID, codexOutcome)
				}
				return
			}
			if sess.IsSubagent() {
				s.handleChildTurnCompleted(sess, n.Turn.Status, completedTurnItems, errMsg)
			}
			if schedHandlesPostTurn {
				retryPrompt := ""
				if tr != nil {
					retryPrompt = tr.prompt
				}
				if len(restoreItems) > 0 {
					go s.restoreCompactedDeveloperContext(sess.ID, n.ThreadID, restoreItems)
					restoreItems = nil
				}
				s.scheduleTurnSettled(sess.ID, codexOutcome, retryPrompt, willDrainQueue)
			} else {
				if s.hasPendingDaemonRecycle() {
					if willDrainQueue || sess.IsSubagent() || n.Turn.Status != protocol.TurnStatusCompleted || n.Turn.ID == "" {
						s.invalidatePromptSuggestion(sess.ID)
					}
					go s.runPostTurnWithDeferredRecycle(sess, n.ThreadID, n.Turn.ID, n.Turn.Status, willDrainQueue, restoreItems)
				} else {
					if !sess.IsSubagent() && n.Turn.Status == protocol.TurnStatusCompleted && n.Turn.ID != "" {
						titleStarted := s.maybeGenerateSessionTitle(sess, n.ThreadID, n.Turn.ID)
						if willDrainQueue {
							s.invalidatePromptSuggestion(sess.ID)
							if len(restoreItems) > 0 {
								go func(sessID, threadID string, items []json.RawMessage) {
									s.restoreCompactedDeveloperContext(sessID, threadID, items)
									s.drainNextQueuedTurn(sessID)
								}(sess.ID, n.ThreadID, restoreItems)
								restoreItems = nil
							} else {
								go s.drainNextQueuedTurn(sess.ID)
							}
						} else if !titleStarted {
							s.maybeSamplePromptSuggestion(sess, n.ThreadID, n.Turn.ID)
						}
					} else if willDrainQueue {
						s.invalidatePromptSuggestion(sess.ID)
						if len(restoreItems) > 0 {
							go func(sessID, threadID string, items []json.RawMessage) {
								s.restoreCompactedDeveloperContext(sessID, threadID, items)
								s.drainNextQueuedTurn(sessID)
							}(sess.ID, n.ThreadID, restoreItems)
							restoreItems = nil
						} else {
							go s.drainNextQueuedTurn(sess.ID)
						}
					} else {
						s.invalidatePromptSuggestion(sess.ID)
					}
					if len(restoreItems) > 0 {
						go s.restoreCompactedDeveloperContext(sess.ID, n.ThreadID, restoreItems)
					}
				}
			}
		}),
		client.AddThreadTokenUsageUpdatedListener(func(n protocol.ThreadTokenUsageUpdatedNotification) {
			s.recordTokenUsage(n.ThreadID, n.TokenUsage)
		}),
		func() func() {
			client.OnAccountRateLimitsUpdated(func(n protocol.AccountRateLimitsUpdatedNotification) {
				s.handleAccountRateLimitsUpdated(n)
			})
			return func() { client.OnAccountRateLimitsUpdated(nil) }
		}(),
		client.AddSkillsChangedListener(func(protocol.SkillsChangedNotification) {
			s.invalidateSkillsCache()
		}),
		client.AddThreadNameUpdatedListener(func(n protocol.ThreadNameUpdatedNotification) {
			if n.ThreadName == nil || strings.TrimSpace(*n.ThreadName) == "" {
				return
			}
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			newTitle := strings.TrimSpace(*n.ThreadName)
			if sess.IsSubagent() {
				s.updateSubagentTitleAndEmit(sess, newTitle)
				return
			}
			if _, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
				st.Title = newTitle
				st.TitleAuto = false
				st.TitlePending = false
			}); err == nil {
				s.notifyIndexChanged(snap)
			}
			s.emitEvent(SessionEvent{
				Type:      "thread_name_updated",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				Title:     newTitle,
			})
		}),
		client.AddErrorListener(func(n protocol.ErrorNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			s.emitEvent(SessionEvent{
				Type:      "error",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				Error:     n.Error.Message,
				WillRetry: n.WillRetry,
			})
		}),
	}
	if profile.AcceptLegacyNotifs {
		unsubs = append(unsubs,
			client.AddFileChangeOutputDeltaListener(func(n protocol.FileChangeOutputDeltaNotification) {
				sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
				if !ok {
					return
				}
				s.batcher.Add(SessionEvent{
					Type:      "file_change_delta",
					SessionID: sess.ID,
					ThreadID:  n.ThreadID,
					TurnID:    n.TurnID,
					ItemID:    n.ItemID,
					Delta:     n.Delta,
				})
			}),
			client.AddContextCompactedListener(func(n protocol.ContextCompactedNotification) {
				sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
				if !ok {
					return
				}
				s.emitEvent(SessionEvent{
					Type:      "compacted",
					SessionID: sess.ID,
					ThreadID:  n.ThreadID,
					TurnID:    n.TurnID,
					Status:    "completed",
				})
			}),
		)
	}
	// Raw boundary record: this listener sees item/completed before the typed
	// decoder runs, so it separates "the engine never sent it" from "the SDK
	// decoded it and handed it over".
	unsubs = append(unsubs, client.AddNotificationListener(protocol.NotifyItemCompleted, func(_ context.Context, notif protocol.Notification) {
		var raw struct {
			ThreadID string `json:"threadId"`
			TurnID   string `json:"turnId"`
			Item     struct {
				ID   string `json:"id"`
				Type string `json:"type"`
			} `json:"item"`
		}
		if err := json.Unmarshal(notif.Params, &raw); err != nil {
			s.diagEvent("agent", "sdk.item_completed_raw", map[string]any{
				"decode_error": redact.Line(err.Error()),
			})
			return
		}
		s.diagEvent("agent", "sdk.item_completed_raw", map[string]any{
			"thread_id": raw.ThreadID,
			"turn_id":   raw.TurnID,
			"item_id":   raw.Item.ID,
			"item_type": raw.Item.Type,
		})
	}))
	unsubs = append(unsubs, s.registerBatch1Listeners(client)...)
	return unsubs
}

func (s *Service) setActiveTurn(sessionID, turnID string) {
	if turnID == "" {
		return
	}
	s.runtimeMu.Lock()
	if p := s.startingTurnBySession[sessionID]; p == nil || !p.completedTurnIDs[turnID] {
		s.activeTurnBySession[sessionID] = turnID
	}
	s.runtimeMu.Unlock()
}

func (s *Service) beginTurnStart(sessionID string, diagnosisIDs ...string) *pendingTurnStart {
	p := &pendingTurnStart{completedTurnIDs: make(map[string]bool)}
	diagnosisID := ""
	if len(diagnosisIDs) > 0 {
		diagnosisID = diagnosisIDs[0]
	}
	p.diagnosisID = diagnosisID
	s.runtimeMu.Lock()
	if !s.resourceTurnAllowed(sessionID, diagnosisID) {
		s.runtimeMu.Unlock()
		return nil
	}
	s.startingTurnBySession[sessionID] = p
	s.resetTurnInferenceLocked(sessionID, time.Now())
	cancelJob := s.invalidatePromptSuggestionLocked(sessionID, true)
	s.runtimeMu.Unlock()
	s.finishCancelPromptSample(cancelJob)
	return p
}

func (s *Service) runPostTurnWithDeferredRecycle(
	sess Session,
	threadID, turnID string,
	status protocol.TurnStatus,
	willDrainQueue bool,
	restoreItems []json.RawMessage,
) {
	if !s.resourceTurnAllowed(sess.ID, "") {
		return
	}
	_ = s.maybeRecycleDeferredDaemon()
	if !sess.IsSubagent() && status == protocol.TurnStatusCompleted && turnID != "" {
		titleStarted := s.maybeGenerateSessionTitle(sess, threadID, turnID)
		if willDrainQueue {
			if len(restoreItems) > 0 {
				s.restoreCompactedDeveloperContext(sess.ID, threadID, restoreItems)
				restoreItems = nil
			}
			s.drainNextQueuedTurn(sess.ID)
		} else if !titleStarted {
			s.maybeSamplePromptSuggestion(sess, threadID, turnID)
		}
	} else if willDrainQueue {
		if len(restoreItems) > 0 {
			s.restoreCompactedDeveloperContext(sess.ID, threadID, restoreItems)
			restoreItems = nil
		}
		s.drainNextQueuedTurn(sess.ID)
	}
	if len(restoreItems) > 0 {
		s.restoreCompactedDeveloperContext(sess.ID, threadID, restoreItems)
	}
}

func (s *Service) abortTurnStart(sessionID string, p *pendingTurnStart) {
	s.runtimeMu.Lock()
	if s.startingTurnBySession[sessionID] == p {
		delete(s.startingTurnBySession, sessionID)
	}
	turnID := s.activeTurnBySession[sessionID]
	delete(s.activeTurnBySession, sessionID)
	delete(s.inferenceBySession, sessionID)
	idle := len(s.activeTurnBySession) == 0 && len(s.startingTurnBySession) == 0
	s.runtimeMu.Unlock()
	s.recordClearedResourceTurn(sessionID, turnID)
	if idle && s.resourceTurnAllowed(sessionID, "") {
		s.maybeRecycleDeferredDaemonAsync()
	}
}

func (s *Service) finishTurnStart(sessionID string, p *pendingTurnStart, turnID string) bool {
	s.runtimeMu.Lock()
	if s.startingTurnBySession[sessionID] == p {
		delete(s.startingTurnBySession, sessionID)
	}
	if p != nil && turnID != "" && p.completedTurnIDs[turnID] {
		idle := len(s.activeTurnBySession) == 0 && len(s.startingTurnBySession) == 0
		s.runtimeMu.Unlock()
		if idle && s.resourceTurnAllowed(sessionID, "") {
			s.maybeRecycleDeferredDaemonAsync()
		}
		return false
	}
	if turnID != "" {
		s.activeTurnBySession[sessionID] = turnID
		k := turnKey{sessionID: sessionID, turnID: turnID}
		if _, exists := s.turnStartedAt[k]; !exists {
			s.turnStartedAt[k] = time.Now()
		}
		s.resetTurnInferenceLocked(sessionID, time.Now())
	}
	idle := len(s.activeTurnBySession) == 0 && len(s.startingTurnBySession) == 0
	interrupt := p != nil && p.interruptRequested && turnID != ""
	s.runtimeMu.Unlock()
	if idle && s.resourceTurnAllowed(sessionID, "") {
		s.maybeRecycleDeferredDaemonAsync()
	}
	return interrupt
}

func (s *Service) activeOrRequestInterrupt(sessionID string) (turnID string, queued bool) {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	if tid := s.activeTurnBySession[sessionID]; tid != "" {
		return tid, false
	}
	if p := s.startingTurnBySession[sessionID]; p != nil {
		p.interruptRequested = true
		return "", true
	}
	return "", false
}

func (s *Service) onNotificationTurnStarted(sessionID, turnID string) bool {
	s.runtimeMu.Lock()
	p := s.startingTurnBySession[sessionID]
	diagnosisID := ""
	if p != nil {
		diagnosisID = p.diagnosisID
	}
	alreadyDone := p != nil && turnID != "" && p.completedTurnIDs[turnID]
	if turnID != "" && !alreadyDone {
		s.activeTurnBySession[sessionID] = turnID
		k := turnKey{sessionID: sessionID, turnID: turnID}
		if _, exists := s.turnStartedAt[k]; !exists {
			s.turnStartedAt[k] = time.Now()
		}
		s.resetTurnInferenceLocked(sessionID, time.Now())
	}
	cancelJob := s.invalidatePromptSuggestionLocked(sessionID, true)
	interrupt := false
	if p != nil && p.interruptRequested && !alreadyDone {
		p.interruptRequested = false
		interrupt = true
	}
	s.runtimeMu.Unlock()
	if diagnosisID != "" && !alreadyDone {
		s.setResourceDiagnosticTrackingID(sessionID, diagnosisID, turnID)
	}
	s.finishCancelPromptSample(cancelJob)
	return interrupt
}

func (s *Service) hasActiveOrStartingTurn(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	return s.activeTurnBySession[sessionID] != "" || s.startingTurnBySession[sessionID] != nil
}

func (s *Service) startOutOfTurnRuntime(sessionID, turnID string) {
	if sessionID == "" || turnID == "" {
		return
	}
	now := time.Now()
	s.runtimeMu.Lock()
	s.activeTurnBySession[sessionID] = turnID
	k := turnKey{sessionID: sessionID, turnID: turnID}
	if _, exists := s.turnStartedAt[k]; !exists {
		s.turnStartedAt[k] = now
	}
	s.resetTurnInferenceLocked(sessionID, now)
	cancelJob := s.invalidatePromptSuggestionLocked(sessionID, true)
	s.runtimeMu.Unlock()
	s.finishCancelPromptSample(cancelJob)
}

func (s *Service) completeTurnRuntime(sessionID, turnID string) int64 {
	return s.completeTurnRuntimeWithEpoch(sessionID, turnID, 0)
}

func (s *Service) completeTurnRuntimeWithEpoch(sessionID, turnID string, slotEpoch uint64) int64 {
	s.runtimeMu.Lock()
	if p := s.startingTurnBySession[sessionID]; p != nil && turnID != "" {
		p.completedTurnIDs[turnID] = true
		p.interruptRequested = false
	}
	if s.activeTurnBySession[sessionID] == turnID {
		delete(s.activeTurnBySession, sessionID)
	}
	delete(s.inferenceBySession, sessionID)
	k := turnKey{sessionID: sessionID, turnID: turnID}
	started, ok := s.turnStartedAt[k]
	delete(s.turnStartedAt, k)
	for tk := range s.turnStartedAt {
		if tk.sessionID == sessionID && (turnID == "" || tk.turnID == turnID) {
			delete(s.turnStartedAt, tk)
		}
	}
	for ik := range s.thoughtStartedAt {
		if ik.sessionID == sessionID && (turnID == "" || ik.turnID == turnID) {
			delete(s.thoughtStartedAt, ik)
		}
	}
	for ik := range s.liveFileChanges {
		if ik.sessionID == sessionID && (turnID == "" || ik.turnID == turnID) {
			delete(s.liveFileChanges, ik)
		}
	}
	s.runtimeMu.Unlock()
	if slotEpoch > 0 {
		s.releaseTurnSlotIfEpoch(sessionID, slotEpoch)
	} else {
		s.releaseTurnSlot(sessionID)
	}
	if !ok {
		return 0
	}
	if ms := time.Since(started).Milliseconds(); ms > 0 {
		return ms
	}
	return 1
}

func (s *Service) resetAllRuntimeMaps() {
	s.runtimeMu.Lock()
	s.activeTurnBySession = make(map[string]string)
	s.startingTurnBySession = make(map[string]*pendingTurnStart)
	s.turnStartedAt = make(map[turnKey]time.Time)
	s.thoughtStartedAt = make(map[itemKey]time.Time)
	s.liveFileChanges = make(map[itemKey][]FileChangeMeta)
	s.runningCompactions = make(map[turnKey][]string)
	s.inferenceBySession = make(map[string]*turnInferenceState)
	s.turnDiffBySession = make(map[string]string)
	s.warningsBySession = make(map[string][]string)
	s.dismissedWarnBySess = make(map[string]map[string]bool)
	s.modelRerouteBySession = make(map[string]string)
	cancelJobs := s.takeAllPromptSamplesLocked(true)
	s.runtimeMu.Unlock()
	s.itemMetaMu.Lock()
	s.injectedDevItemsBySess = make(map[string][]json.RawMessage)
	s.awaitingContextRestore = make(map[string]bool)
	s.itemMetaMu.Unlock()
	s.resetAllStreamState()
	s.finishCancelPromptSamples(cancelJobs)
}

// itemStartsAtResponseEnd reports whether an item is created the moment the
// model response that requested it finishes streaming. Tool outputs are
// excluded on purpose: they appear after the tool has already run, so treating
// their start as the response end would count execution time as decode time.
func itemStartsAtResponseEnd(kind string) bool {
	switch kind {
	case "command", "file_change", "mcp_tool", "web_search", "collab", "image_gen", "sleep":
		return true
	default:
		return false
	}
}

// Rate bounds and held-reply guards, matching magpie's usage.DecodeWindow and
// usage.DecodeOf (internal/usage/usage.go) so the same reply reads the same
// rate in both apps.
const (
	// minDecodeWindow is the shortest streamed span a rate is divided by.
	minDecodeWindow = 100 * time.Millisecond
	// maxDecodeSpeed is the fastest a vendor is trusted to write, in tokens a
	// second. A faster reading means the content came before the window opened.
	maxDecodeSpeed = 10000
	// heldShare tells a reply let go in a burst: its content arrived in less
	// than a quarter of its window.
	heldShare = 4
	// heldWindowMs: a window under a second after a wait four times longer than
	// it is too short a sample to tell a rate by.
	heldWindowMs = 1000
	// thinkPace: an answer written over twenty times faster than the reasoning
	// that came before it was written while that reasoning streamed, and held.
	thinkPace = 20
	// liveRateInterval is how often a running answer rate is pushed to the UI.
	liveRateInterval = 250 * time.Millisecond
	// liveRateMinWindow is the least streamed time a running rate is shown
	// over, so the first number is a sample rather than the opening burst.
	liveRateMinWindow = time.Second
)

// resetTurnInferenceLocked drops any streamed output window left over from a
// previous response so a new turn starts from a clean measurement.
func (s *Service) resetTurnInferenceLocked(sessionID string, now time.Time) {
	if sessionID == "" {
		return
	}
	if s.inferenceBySession == nil {
		s.inferenceBySession = make(map[string]*turnInferenceState)
	}
	s.inferenceBySession[sessionID] = &turnInferenceState{requestedAt: now}
}

// noteOutputDelta records streamed model content so the finished response can
// be scored by its decode window rather than by the whole turn wall time,
// which is dominated by input prefill. Marks carry cumulative content bytes so
// a reply the vendor held back and released in a burst can be told apart.
func (s *Service) noteOutputDelta(sessionID string, kind outputDeltaKind, size int, at time.Time) (float64, bool) {
	if sessionID == "" || size <= 0 {
		return 0, false
	}
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	st := s.inferenceBySession[sessionID]
	if st == nil {
		return 0, false
	}
	firstContent := st.contentFirstAt.IsZero()
	if firstContent {
		st.contentFirstAt = at
	}
	switch kind {
	case outputDeltaText:
		if st.firstTextAt.IsZero() {
			st.firstTextAt = at
		}
		st.textDeltas++
	case outputDeltaReasoning:
		if st.firstReasoningAt.IsZero() {
			st.firstReasoningAt = at
		}
	}
	st.contentLastAt = at
	st.contentBytes += size
	if n := len(st.marks); n > 0 && st.marks[n-1].at.Equal(at) {
		st.marks[n-1].sum = st.contentBytes
	} else {
		st.marks = append(st.marks, decodeMark{at: at, sum: st.contentBytes})
	}
	if firstContent {
		// A new response started: its measured rate is not known yet. Emit no
		// rate so the session keeps showing the last one measured.
		return 0, false
	}
	return st.liveRateLocked(at)
}

// liveRateLocked is the running answer rate while a reply streams: text deltas
// so far over the time since the first one, pushed to the UI a few times a
// second so the pill moves as the model writes. The measured value replaces it
// when the response's usage arrives.
func (st *turnInferenceState) liveRateLocked(now time.Time) (float64, bool) {
	if st.firstTextAt.IsZero() || st.textDeltas <= 0 {
		return 0, false
	}
	elapsed := now.Sub(st.firstTextAt)
	if elapsed < liveRateMinWindow {
		return 0, false
	}
	if !st.liveEmittedAt.IsZero() && now.Sub(st.liveEmittedAt) < liveRateInterval {
		return 0, false
	}
	if int64(st.textDeltas)*1000 > maxDecodeSpeed*elapsed.Milliseconds() {
		return 0, false
	}
	st.liveEmittedAt = now
	return computeRoundedTokensPerSec(int64(st.textDeltas), elapsed), true
}

// pushOutputRate sends the stored token snapshot with a running rate (nil to
// restore the measured one). The stored snapshot is left alone, so a live
// value never becomes the session's last measured usage.
func (s *Service) pushOutputRate(sessionID, threadID string, rate *float64) {
	if sessionID == "" {
		return
	}
	s.tokenMu.Lock()
	snap, ok := s.tokenUsageBySession[sessionID]
	s.tokenMu.Unlock()
	if !ok {
		return
	}
	if rate != nil {
		snap.TokensPerSecond = *rate
	}
	ev := snap
	s.emitEvent(SessionEvent{
		Type:       "token_usage_updated",
		SessionID:  sessionID,
		ThreadID:   threadID,
		TokenUsage: &ev,
	})
}

// closeDecodeWindowAtToolStart marks the response end for responses that finish
// with a tool call, whose argument tokens stream no content deltas.
func (s *Service) closeDecodeWindowAtToolStart(sessionID string, at time.Time) {
	if sessionID == "" {
		return
	}
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	st := s.inferenceBySession[sessionID]
	if st == nil {
		return
	}
	if at.After(st.contentLastAt) {
		st.contentLastAt = at
	}
}

// resetDecodeWindowAfterTool clears any unconsumed pre-tool decode timestamps once a tool
// finishes so multi-step turns do not include tool execution wall time in the next model
// step's output rate window.
func (s *Service) resetDecodeWindowAfterTool(sessionID string, now time.Time) {
	if sessionID == "" {
		return
	}
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	st := s.inferenceBySession[sessionID]
	if st == nil || st.contentFirstAt.IsZero() {
		return
	}
	*st = turnInferenceState{requestedAt: now}
}

// seedTokenUsageIfAbsent populates the in-memory token usage map from persisted session
// history on hydrate so subsequent turns preserve prior context window & cumulative totals.
func (s *Service) seedTokenUsageIfAbsent(sessionID string, usage *TokenUsageSnapshot) {
	if sessionID == "" || usage == nil {
		return
	}
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	if s.tokenUsageBySession == nil {
		s.tokenUsageBySession = make(map[string]TokenUsageSnapshot)
	}
	if _, exists := s.tokenUsageBySession[sessionID]; !exists {
		s.tokenUsageBySession[sessionID] = *cloneTokenUsage(usage)
	}
}

// decodeFlowMs is the time a reply's content took to come from from, following
// magpie's firstToken.flowMs: the span of its middle 80% of bytes, scaled to
// the whole. A reply that streamed evenly gets about its window; one released
// in a burst gets next to none, and tells no rate. 0 when untold.
func decodeFlowMs(marks []decodeMark, from time.Time) int64 {
	if from.IsZero() || len(marks) == 0 {
		return 0
	}
	base := 0
	for _, m := range marks {
		if !m.at.Before(from) {
			break
		}
		base = m.sum
	}
	total := marks[len(marks)-1].sum - base
	if total <= 0 {
		return 0
	}
	at := func(share int) time.Time {
		for _, m := range marks {
			if m.at.Before(from) {
				continue
			}
			if (m.sum-base)*100 >= total*share {
				return m.at
			}
		}
		return marks[len(marks)-1].at
	}
	span := at(90).Sub(at(10))
	return max(span.Milliseconds()*10/8, 1)
}

// consumeOutputRateWindow returns the output token count and decode window for
// the response that just completed, then clears the window for the next one.
// It follows magpie's usage.DecodeOf: reasoning stays out of the counted
// tokens when an answer came, the window starts at the answer's first token,
// and replies written before their window opened, released in a burst, or
// too short to sample tell no rate.
func (s *Service) consumeOutputRateWindow(sessionID string, outputTokens, reasoningTokens int64, now time.Time) (int64, time.Duration) {
	if sessionID == "" {
		return 0, 0
	}
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	st := s.inferenceBySession[sessionID]
	if st == nil {
		return 0, 0
	}
	requestedAt := st.requestedAt
	ttft := st.contentFirstAt
	firstText := st.firstTextAt
	firstReasoning := st.firstReasoningAt
	end := st.contentLastAt
	marks := st.marks
	*st = turnInferenceState{requestedAt: now}
	if ttft.IsZero() || end.IsZero() || outputTokens <= 0 {
		return 0, 0
	}

	// Reasoning is written before the stream shows an answer, so it counts only
	// when it is the sole visible output. Hidden reasoning with no answer text
	// leaves nothing to divide by the answer window.
	think := reasoningTokens
	hasText := !firstText.IsZero()
	visibleReasoning := think > 0 && !hasText && !firstReasoning.IsZero() &&
		!firstReasoning.Before(ttft) && think <= outputTokens
	tokens := outputTokens
	from := ttft
	switch {
	case think > 0 && !visibleReasoning:
		tokens = outputTokens - think
		from = firstText
	case visibleReasoning:
		from = firstReasoning
	}
	if tokens <= 0 || from.IsZero() {
		return 0, 0
	}
	w := end.Sub(from)
	if w < minDecodeWindow {
		return 0, 0
	}
	if tokens*1000 > maxDecodeSpeed*w.Milliseconds() {
		return 0, 0
	}
	flow := decodeFlowMs(marks, from)
	if visibleReasoning && flow <= 0 {
		return 0, 0
	}
	if flow > 0 && flow*heldShare < w.Milliseconds() {
		return 0, 0
	}
	if w.Milliseconds() < heldWindowMs && from.Sub(requestedAt).Milliseconds() > heldShare*w.Milliseconds() {
		return 0, 0
	}
	if think > 0 && hasText && tokens*firstText.Sub(ttft).Milliseconds() > thinkPace*think*w.Milliseconds() {
		return 0, 0
	}
	return tokens, w
}

func (s *Service) activeTurn(sessionID string) string {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	return s.activeTurnBySession[sessionID]
}

func (s *Service) clearActiveTurn(sessionID string) string {
	s.runtimeMu.Lock()
	tid := s.activeTurnBySession[sessionID]
	delete(s.activeTurnBySession, sessionID)
	delete(s.startingTurnBySession, sessionID)
	for tk := range s.turnStartedAt {
		if tk.sessionID == sessionID {
			delete(s.turnStartedAt, tk)
		}
	}
	for ik := range s.thoughtStartedAt {
		if ik.sessionID == sessionID {
			delete(s.thoughtStartedAt, ik)
		}
	}
	for ik := range s.liveFileChanges {
		if ik.sessionID == sessionID {
			delete(s.liveFileChanges, ik)
		}
	}
	for tk := range s.runningCompactions {
		if tk.sessionID == sessionID {
			delete(s.runningCompactions, tk)
		}
	}
	cancelJob := s.invalidatePromptSuggestionLocked(sessionID, true)
	idle := len(s.activeTurnBySession) == 0 && len(s.startingTurnBySession) == 0
	s.runtimeMu.Unlock()
	s.recordClearedResourceTurn(sessionID, tid)
	s.finishCancelPromptSample(cancelJob)
	if idle {
		s.maybeRecycleDeferredDaemonAsync()
	}
	return tid
}

func (s *Service) setLiveFileChanges(sessionID, turnID, itemID string, changes []FileChangeMeta) {
	if sessionID == "" || itemID == "" || len(changes) == 0 {
		return
	}
	copied := append([]FileChangeMeta(nil), changes...)
	s.runtimeMu.Lock()
	if s.liveFileChanges == nil {
		s.liveFileChanges = make(map[itemKey][]FileChangeMeta)
	}
	s.liveFileChanges[itemKey{sessionID: sessionID, turnID: turnID, itemID: itemID}] = copied
	s.runtimeMu.Unlock()
}

func (s *Service) lookupLiveFileChanges(sessionID, turnID, itemID string) []FileChangeMeta {
	if sessionID == "" || itemID == "" {
		return nil
	}
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	if ch := s.liveFileChanges[itemKey{sessionID: sessionID, turnID: turnID, itemID: itemID}]; len(ch) > 0 {
		return append([]FileChangeMeta(nil), ch...)
	}
	for ik, ch := range s.liveFileChanges {
		if ik.sessionID == sessionID && ik.itemID == itemID && len(ch) > 0 {
			return append([]FileChangeMeta(nil), ch...)
		}
	}
	return nil
}

func (s *Service) deleteLiveFileChanges(sessionID, turnID, itemID string) {
	if sessionID == "" || itemID == "" {
		return
	}
	s.runtimeMu.Lock()
	if turnID != "" {
		delete(s.liveFileChanges, itemKey{sessionID: sessionID, turnID: turnID, itemID: itemID})
	} else {
		for ik := range s.liveFileChanges {
			if ik.sessionID == sessionID && ik.itemID == itemID {
				delete(s.liveFileChanges, ik)
			}
		}
	}
	s.runtimeMu.Unlock()
}

func (s *Service) markThoughtStarted(sessionID, turnID, itemID string) {
	s.runtimeMu.Lock()
	k := itemKey{sessionID: sessionID, turnID: turnID, itemID: itemID}
	if _, exists := s.thoughtStartedAt[k]; !exists {
		s.thoughtStartedAt[k] = time.Now()
	}
	s.runtimeMu.Unlock()
}

func (s *Service) takeThoughtDurationMs(sessionID, turnID, itemID string) int64 {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	k := itemKey{sessionID: sessionID, turnID: turnID, itemID: itemID}
	started, ok := s.thoughtStartedAt[k]
	delete(s.thoughtStartedAt, k)
	if !ok {
		return 0
	}
	if ms := time.Since(started).Milliseconds(); ms > 0 {
		return ms
	}
	return 1
}

// checkpointBackgroundWork records only session membership. Task counts, stalls, and
// wakeup timers belong to the live process. Serialize sampling with the write so an
// older event cannot overwrite a newer transition. Freeze before provider teardown.
func (s *Service) checkpointBackgroundWork(shuttingDown bool) {
	if s.db == nil {
		return
	}
	s.backgroundRecoveryMu.Lock()
	defer s.backgroundRecoveryMu.Unlock()
	if s.backgroundRecoveryFrozen {
		return
	}
	s.backgroundRecoveryFrozen = shuttingDown
	states := s.backgroundTaskStatesBySession()
	if err := s.store.setBackgroundSessionIDs(slices.Sorted(maps.Keys(states))); err != nil {
		s.diagEvent("agent", "background_recovery.persist_failed", map[string]any{"error": err.Error()})
	}
}

func (s *Service) notifyBackgroundWorkChanged() {
	s.checkpointBackgroundWork(false)
	s.notifyIndexChanged(s.store.Snapshot())
}

func (s *Service) notifyIndexChanged(snap IndexSnapshot) {
	if s.onIndexChanged != nil {
		s.onIndexChanged(s.withPendingCounts(snap))
	}
}

func (s *Service) emitEvent(ev SessionEvent) {
	if s.batcher != nil {
		s.batcher.EmitOrdered(ev)
		return
	}
	s.deliverSessionEvent(ev)
}

// diagEvent records a low-noise diagnostic record. It is a no-op unless a Diag
// sink is configured, so callers may invoke it freely from event handlers.
func (s *Service) diagEvent(category, event string, fields map[string]any) {
	if s == nil || s.diag == nil {
		return
	}
	s.diag(category, event, fields)
}

// diagTurnItemStats summarizes one turn's items without exposing any text: item
// kinds, whether a final assistant answer exists, and that answer's byte length.
// It also returns the last item kind so a missing answer is easy to spot.
func diagTurnItemStats(items []TurnItem) (kinds map[string]int, hasAnswer bool, answerLen int, lastKind string) {
	kinds = make(map[string]int)
	answerLen = -1
	for i := range items {
		it := &items[i]
		kind := it.Kind
		if kind == "" {
			kind = "unknown"
		}
		kinds[kind]++
		lastKind = kind
		if kind == "assistant" && it.Phase != "commentary" {
			hasAnswer = true
			answerLen = len(it.Text)
		}
	}
	return kinds, hasAnswer, answerLen, lastKind
}

// diagHydrateFields builds the record logged for each hydrate so an empty
// transcript can be explained from the diagnostics bundle alone.
func diagHydrateFields(sess Session, res HydrateResult, historyMode protocol.ThreadHistoryMode, ephemeral bool, rolloutPath string, elapsedMs int64) map[string]any {
	kinds := make(map[string]int)
	items := 0
	for i := range res.Turns {
		k, _, _, _ := diagTurnItemStats(res.Turns[i].Items)
		for key, v := range k {
			kinds[key] += v
		}
		items += len(res.Turns[i].Items)
	}
	fields := map[string]any{
		"session_id":   sess.ID,
		"thread_id":    sess.ActiveNativeThreadID(),
		"turns":        len(res.Turns),
		"items":        items,
		"item_kinds":   kinds,
		"active_turn":  res.ActiveTurnID,
		"status":       res.Session.Status,
		"history_mode": string(historyMode),
		"ephemeral":    ephemeral,
		"rollout":      rolloutPath != "",
		"truncated":    res.Truncated,
		"elapsed_ms":   elapsedMs,
	}
	if n := len(res.Turns); n > 0 {
		last := res.Turns[n-1]
		k, hasAnswer, answerLen, lastKind := diagTurnItemStats(last.Items)
		fields["last_turn_id"] = last.TurnID
		fields["last_turn_status"] = last.Status
		fields["last_turn_items"] = len(last.Items)
		fields["last_turn_item_kinds"] = k
		fields["last_turn_has_answer"] = hasAnswer
		fields["last_turn_last_kind"] = lastKind
		if hasAnswer {
			fields["last_turn_answer_len"] = answerLen
		}
	}
	return fields
}

func summarizeAccount(resp protocol.GetAccountResponse) AccountStatus {
	out := AccountStatus{
		RequiresOpenaiAuth: resp.RequiresOpenaiAuth,
	}
	if resp.Account == nil || resp.Account.Value == nil {
		return out
	}
	switch acc := resp.Account.Value.(type) {
	case *protocol.ChatgptAccount:
		out.SignedIn = true
		out.AuthMode = "chatgpt"
		if acc.Email != nil && *acc.Email != "" {
			out.AccountLabel = *acc.Email
		} else if acc.WorkspaceName != nil && *acc.WorkspaceName != "" {
			out.AccountLabel = *acc.WorkspaceName
		}
	case *protocol.ApiKeyAccount:
		out.SignedIn = true
		out.AuthMode = "apiKey"
	case *protocol.AmazonBedrockAccount:
		out.SignedIn = true
		out.AuthMode = "bedrock"
	case *protocol.GcpAccount:
		out.SignedIn = true
		out.AuthMode = "gcp"
	}
	return out
}

const codexModelsCacheConfigKey = "codex_models_cache"

type persistedCodexModelsCache struct {
	CodexPath     string        `json:"codex_path,omitempty"`
	ServerVersion string        `json:"server_version,omitempty"`
	Account       AccountStatus `json:"account,omitempty"`
	Models        []ModelOption `json:"models,omitempty"`
	UpdatedAt     int64         `json:"updated_at,omitempty"`
}

func (s *Service) initCodexModelsCache() {
	var cached persistedCodexModelsCache
	if !s.readConfigJSON(codexModelsCacheConfigKey, &cached) {
		return
	}
	s.agentModelsMu.Lock()
	if len(cached.Models) > 0 {
		s.agentCachedModels = cloneModelOptions(cached.Models)
		s.agentModelsLoaded = true
	}
	s.codexCachedAccount = cached.Account
	s.codexCachedBinPath = strings.TrimSpace(cached.CodexPath)
	s.codexCachedVersion = strings.TrimSpace(cached.ServerVersion)
	s.agentModelsMu.Unlock()
}

func (s *Service) saveCodexModelsCacheLocked() {
	if len(s.agentCachedModels) == 0 {
		return
	}
	doc := persistedCodexModelsCache{
		CodexPath:     s.codexCachedBinPath,
		ServerVersion: s.codexCachedVersion,
		Account:       s.codexCachedAccount,
		Models:        cloneModelOptions(s.agentCachedModels),
		UpdatedAt:     time.Now().UnixMilli(),
	}
	_ = s.writeConfigJSON(codexModelsCacheConfigKey, doc)
}

func (s *Service) recordCodexStatusCache(binPath, serverVer string, acct AccountStatus, models []ModelOption) {
	s.agentModelsMu.Lock()
	s.agentCachedModels = cloneModelOptions(models)
	s.agentModelsLoaded = true
	if strings.TrimSpace(binPath) != "" {
		s.codexCachedBinPath = strings.TrimSpace(binPath)
	}
	if strings.TrimSpace(serverVer) != "" {
		s.codexCachedVersion = strings.TrimSpace(serverVer)
	}
	s.codexCachedAccount = acct
	s.saveCodexModelsCacheLocked()
	s.agentModelsMu.Unlock()
}

func (s *Service) maybeBroadcastCodexStatus(status DaemonStatus) {
	cb := s.onCodexStatusChange
	if cb == nil {
		return
	}
	fpBytes, err := json.Marshal(status)
	if err != nil {
		return
	}
	fp := string(fpBytes)
	s.agentModelsMu.Lock()
	if s.codexLastBroadcast == fp {
		s.agentModelsMu.Unlock()
		return
	}
	s.codexLastBroadcast = fp
	s.agentModelsMu.Unlock()
	cb(status)
}

func (s *Service) setCachedCodexModels(models []ModelOption) {
	s.agentModelsMu.Lock()
	s.agentCachedModels = cloneModelOptions(models)
	s.agentModelsLoaded = true
	s.saveCodexModelsCacheLocked()
	s.agentModelsMu.Unlock()
}

func (s *Service) clearCachedCodexModels() {
	s.agentModelsMu.Lock()
	s.agentCachedModels = nil
	s.agentModelsLoaded = false
	s.agentModelsMu.Unlock()
}

func (s *Service) agentModelSupportsFast(ctx context.Context, proc *appserver.Process, modelID string) bool {
	s.agentModelsMu.RLock()
	loaded := s.agentModelsLoaded
	cached := s.agentCachedModels
	if loaded {
		m, ok := FindModelOption(cached, modelID)
		s.agentModelsMu.RUnlock()
		if ok {
			return m.SupportsFast()
		}
		return true
	}
	s.agentModelsMu.RUnlock()

	if proc != nil && proc.Client != nil {
		listCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		models, err := listAllModels(listCtx, proc.Client)
		cancel()
		if err == nil {
			s.setCachedCodexModels(models)
			if m, ok := FindModelOption(models, modelID); ok {
				return m.SupportsFast()
			}
		}
	}
	return true
}

func listAllModels(ctx context.Context, client *protocol.Client) ([]ModelOption, error) {
	var all []ModelOption
	var cursor *string
	for page := 0; page < maxModelListPages; page++ {
		resp, err := client.Model.List(ctx, protocol.ModelListParams{
			Cursor: cursor,
		})
		if err != nil {
			return all, err
		}
		for _, m := range resp.Data {
			if m.Hidden {
				continue
			}
			opt := ModelOption{
				ID:                     m.ID,
				Model:                  m.Model,
				DisplayName:            m.DisplayName,
				IsDefault:              m.IsDefault,
				DefaultReasoningEffort: string(m.DefaultReasoningEffort),
			}
			for _, re := range m.SupportedReasoningEfforts {
				opt.SupportedEfforts = append(opt.SupportedEfforts, string(re.ReasoningEffort))
			}
			if m.InputModalities == nil {
				opt.InputModalities = []string{string(protocol.InputModalityText), string(protocol.InputModalityImage)}
			} else {
				opt.InputModalities = make([]string, len(m.InputModalities))
				for i, mod := range m.InputModalities {
					opt.InputModalities[i] = string(mod)
				}
			}
			if m.ServiceTiers != nil || m.AdditionalSpeedTiers != nil {
				seenTiers := make(map[string]bool, len(m.ServiceTiers)+len(m.AdditionalSpeedTiers))
				tiers := make([]string, 0, len(m.ServiceTiers)+len(m.AdditionalSpeedTiers))
				for _, st := range m.ServiceTiers {
					id := strings.ToLower(strings.TrimSpace(st.ID))
					if id != "" && !seenTiers[id] {
						seenTiers[id] = true
						tiers = append(tiers, id)
					}
				}
				for _, raw := range m.AdditionalSpeedTiers {
					id := strings.ToLower(strings.TrimSpace(raw))
					if id != "" && !seenTiers[id] {
						seenTiers[id] = true
						tiers = append(tiers, id)
					}
				}
				opt.ServiceTiers = tiers
			}
			all = append(all, opt)
		}
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			break
		}
		cursor = resp.NextCursor
	}
	return all, nil
}

func (s *Service) enrichHydratedTurns(sessionID, threadID string, rawTurns []protocol.Turn, turns []HydrateTurn) {
	if len(rawTurns) == 0 || len(turns) == 0 {
		return
	}
	rawByTurnAndID := make(map[string]protocol.ThreadItem)
	for _, rt := range rawTurns {
		for _, wrapped := range rt.Items {
			if wrapped.Value == nil {
				continue
			}
			if id := threadItemID(wrapped.Value); id != "" {
				rawByTurnAndID[streamItemMapKey(rt.ID, id)] = wrapped.Value
			}
		}
	}
	for i := range turns {
		tid := turns[i].TurnID
		for j := range turns[i].Items {
			it := &turns[i].Items[j]
			if raw, ok := rawByTurnAndID[streamItemMapKey(tid, it.ID)]; ok {
				s.enrichSessionThreadItem(sessionID, threadID, raw, it)
			}
		}
	}
}

func convertTurns(turns []protocol.Turn) []HydrateTurn {
	return convertTurnsWithLimits(turns, maxHydrateItemTextBytes, maxItemOutputBytes)
}

func convertTurnsWithLimits(turns []protocol.Turn, textCap, outputCap int) []HydrateTurn {
	if len(turns) == 0 {
		return nil
	}
	out := make([]HydrateTurn, 0, len(turns))
	for _, t := range turns {
		ht := HydrateTurn{
			TurnID: t.ID,
			Status: string(t.Status),
		}
		if t.StartedAt != nil && *t.StartedAt > 0 {
			// Turn.StartedAt is Unix seconds in Codex Thread payloads.
			ht.StartedAtMs = *t.StartedAt * 1000
		}
		if t.CompletedAt != nil && *t.CompletedAt > 0 {
			ht.CompletedAtMs = *t.CompletedAt * 1000
		}
		if t.DurationMs != nil && *t.DurationMs > 0 {
			ht.DurationMs = *t.DurationMs
		} else if t.StartedAt != nil && t.CompletedAt != nil && *t.CompletedAt > *t.StartedAt {
			// Turn.StartedAt / CompletedAt are Unix seconds in Codex Thread payloads.
			ht.DurationMs = (*t.CompletedAt - *t.StartedAt) * 1000
		}
		if ht.CompletedAtMs == 0 && ht.StartedAtMs > 0 && ht.DurationMs > 0 {
			ht.CompletedAtMs = ht.StartedAtMs + ht.DurationMs
		}
		if t.Error != nil {
			ht.ErrorMessage = t.Error.Message
		}
		inProgress := t.Status == protocol.TurnStatusInProgress
		lastItemIdx := len(t.Items) - 1
		userCount := 0
		for rawIdx, wrapped := range t.Items {
			ti, ok := convertThreadItemWithLimits(wrapped.Value, textCap, outputCap)
			if !ok {
				continue
			}
			if ti.Kind == "user" {
				userCount++
				if userCount > 1 && ti.Phase == "" {
					ti.Phase = "steer"
				}
			} else if inProgress && ti.Status == "completed" && !threadItemHasCompletedTimestamp(wrapped.Value) &&
				(rawIdx == lastItemIdx || threadItemHasUnfinishedStart(wrapped.Value)) {
				ti.Status = "running"
			} else if (t.Status == protocol.TurnStatusFailed || t.Status == protocol.TurnStatusInterrupted) &&
				ti.Kind == "compaction" && threadItemHasUnfinishedStart(wrapped.Value) {
				ti.Status = compactionTerminalStatusFromTurn(t.Status)
			}
			ht.Items = append(ht.Items, ti)
		}
		out = append(out, ht)
	}
	return out
}

func threadItemHasCompletedTimestamp(raw protocol.ThreadItem) bool {
	switch it := raw.(type) {
	case *protocol.ReasoningThreadItem:
		return it != nil && it.CompletedAtMs != nil
	case *protocol.AgentMessageThreadItem:
		return it != nil && it.CompletedAtMs != nil
	case *protocol.PlanThreadItem:
		return it != nil && it.CompletedAtMs != nil
	case *protocol.WebSearchThreadItem:
		return it != nil && it.CompletedAtMs != nil
	case *protocol.ImageViewThreadItem:
		return it != nil && it.CompletedAtMs != nil
	case *protocol.ContextCompactionThreadItem:
		return it != nil && it.CompletedAtMs != nil
	default:
		return true
	}
}

func threadItemHasUnfinishedStart(raw protocol.ThreadItem) bool {
	switch it := raw.(type) {
	case *protocol.ReasoningThreadItem:
		return it != nil && it.StartedAtMs != nil && it.CompletedAtMs == nil
	case *protocol.AgentMessageThreadItem:
		return it != nil && it.StartedAtMs != nil && it.CompletedAtMs == nil
	case *protocol.PlanThreadItem:
		return it != nil && it.StartedAtMs != nil && it.CompletedAtMs == nil
	case *protocol.WebSearchThreadItem:
		return it != nil && it.StartedAtMs != nil && it.CompletedAtMs == nil
	case *protocol.ImageViewThreadItem:
		return it != nil && it.StartedAtMs != nil && it.CompletedAtMs == nil
	case *protocol.ContextCompactionThreadItem:
		return it != nil && it.StartedAtMs != nil && it.CompletedAtMs == nil
	default:
		return false
	}
}

func convertThreadItem(raw protocol.ThreadItem) (TurnItem, bool) {
	return convertThreadItemWithLimits(raw, maxHydrateItemTextBytes, maxItemOutputBytes)
}

func convertThreadItemWithLimits(raw protocol.ThreadItem, textCap, outputCap int) (TurnItem, bool) {
	switch it := raw.(type) {
	case *protocol.UserMessageThreadItem:
		media, attachments, skills := userInputsMediaAndSkills(it.Content)
		rawText := joinUserInputs(it.Content)
		return TurnItem{
			ID:              it.ID,
			Kind:            "user",
			Text:            truncateUTF8Bytes(rawText, textCap),
			Attachments:     attachments,
			Media:           media,
			Skills:          skills,
			Mentions:        extractUserInputMentions(it.Content),
			Status:          "completed",
			DetailTruncated: textCap > 0 && len(rawText) > textCap,
		}, true
	case *protocol.ReasoningThreadItem:
		rawSum := joinNonEmpty(it.Summary, "\n\n")
		rawTxt := joinNonEmpty(it.Content, "\n")
		return TurnItem{
			ID:              it.ID,
			Kind:            "thought",
			ThoughtSummary:  truncateUTF8Bytes(rawSum, textCap),
			ThoughtText:     truncateUTF8Bytes(rawTxt, textCap),
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          "completed",
			DetailTruncated: textCap > 0 && (len(rawSum) > textCap || len(rawTxt) > textCap),
			HasDetail:       strings.TrimSpace(rawSum) != "" || strings.TrimSpace(rawTxt) != "",
		}, true
	case *protocol.AgentMessageThreadItem:
		phase := ""
		if it.Phase != nil {
			phase = string(*it.Phase)
		}
		kind := "assistant"
		if phase == string(protocol.MessagePhaseCommentary) {
			kind = "commentary"
		}
		return TurnItem{
			ID:              it.ID,
			Kind:            kind,
			Phase:           phase,
			Text:            truncateUTF8Bytes(it.Text, textCap),
			Citations:       convertMemoryCitation(it.MemoryCitation),
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          "completed",
			DetailTruncated: textCap > 0 && len(it.Text) > textCap,
		}, true
	case *protocol.CommandExecutionThreadItem:
		durMs := durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs)
		if it.DurationMs != nil && *it.DurationMs > 0 {
			durMs = *it.DurationMs
		}
		var exitCode *int32
		if it.ExitCode != nil {
			v := *it.ExitCode
			exitCode = &v
		}
		output := ""
		rawOut := ""
		if it.AggregatedOutput != nil {
			rawOut = *it.AggregatedOutput
			output = truncateHeadTailUTF8Bytes(rawOut, outputCap)
		}
		source := ""
		if it.Source != nil {
			source = string(*it.Source)
		}
		return TurnItem{
			ID:              it.ID,
			Kind:            "command",
			Source:          source,
			ProcessID:       strings.TrimSpace(derefString(it.ProcessId)),
			Command:         unwrapShellCommand(it.Command),
			Cwd:             it.Cwd,
			Output:          output,
			ExitCode:        exitCode,
			Actions:         convertCommandActions(it.CommandActions),
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durMs,
			Status:          mapCommandStatus(it.Status),
			DetailTruncated: outputCap > 0 && len(rawOut) > outputCap,
			HasDetail:       strings.TrimSpace(rawOut) != "",
		}, true
	case *protocol.FileChangeThreadItem:
		changes, diffTrunc := convertFileChangesWithLimit(it.Changes, outputCap)
		hasDiff := len(changes) > 1
		if !hasDiff {
			for _, ch := range changes {
				if strings.TrimSpace(ch.Diff) != "" {
					hasDiff = true
					break
				}
			}
		}
		return TurnItem{
			ID:              it.ID,
			Kind:            "file_change",
			Changes:         changes,
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          mapPatchStatus(it.Status),
			DetailTruncated: diffTrunc,
			HasDetail:       hasDiff,
		}, true
	case *protocol.PlanThreadItem:
		return TurnItem{
			ID:              it.ID,
			Kind:            "plan",
			Source:          "proposed",
			Text:            truncateUTF8Bytes(it.Text, textCap),
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          "completed",
			DetailTruncated: textCap > 0 && len(it.Text) > textCap,
			HasDetail:       strings.TrimSpace(it.Text) != "",
		}, true
	case *protocol.McpToolCallThreadItem:
		durMs := durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs)
		if it.DurationMs != nil && *it.DurationMs > 0 {
			durMs = *it.DurationMs
		}
		text := ""
		rawText := ""
		if it.Error != nil && it.Error.Message != "" {
			rawText = it.Error.Message
			text = rawText
		} else if it.Result != nil {
			rawText = summarizeMcpResult(it.Result)
			text = truncateHeadTailUTF8Bytes(rawText, outputCap)
		}
		query := formatToolArgumentsJSON(it.Arguments)
		return TurnItem{
			ID:              it.ID,
			Kind:            "mcp_tool",
			ToolServer:      it.Server,
			ToolName:        it.Tool,
			Query:           query,
			Text:            text,
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durMs,
			Status:          mapMcpStatus(it.Status),
			DetailTruncated: outputCap > 0 && len(rawText) > outputCap,
			HasDetail:       strings.TrimSpace(query) != "" || strings.TrimSpace(rawText) != "",
		}, true
	case *protocol.DynamicToolCallThreadItem:
		durMs := durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs)
		if it.DurationMs != nil && *it.DurationMs > 0 {
			durMs = *it.DurationMs
		}
		ns := ""
		if it.Namespace != nil {
			ns = *it.Namespace
		}
		rawText := summarizeDynamicToolContent(it.ContentItems)
		query := formatToolArgumentsJSON(it.Arguments)
		media := extractDynamicToolMedia(it.ContentItems)
		return TurnItem{
			ID:              it.ID,
			Kind:            "mcp_tool",
			Source:          "dynamic",
			ToolServer:      ns,
			ToolName:        it.Tool,
			Query:           query,
			Text:            truncateHeadTailUTF8Bytes(rawText, outputCap),
			Media:           media,
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durMs,
			Status:          mapDynamicToolStatus(it.Status, it.Success),
			DetailTruncated: outputCap > 0 && len(rawText) > outputCap,
			HasDetail:       strings.TrimSpace(query) != "" || strings.TrimSpace(rawText) != "" || len(media) > 0,
		}, true
	case *protocol.WebSearchThreadItem:
		query := strings.TrimSpace(it.Query)
		if query == "" && it.Action != nil {
			query = extractWebSearchActionQuery(it.Action.Value)
		}
		rawOut := formatWebSearchDetails(it, query)
		return TurnItem{
			ID:              it.ID,
			Kind:            "web_search",
			Source:          webSearchActionKind(it.Action),
			Query:           query,
			Output:          truncateHeadTailUTF8Bytes(rawOut, outputCap),
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          "completed",
			DetailTruncated: outputCap > 0 && len(rawOut) > outputCap,
			HasDetail:       strings.TrimSpace(rawOut) != "",
		}, true
	case *protocol.ImageViewThreadItem:
		return TurnItem{
			ID:            it.ID,
			Kind:          "image_view",
			Query:         it.Path,
			StartedAtMs:   derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs: derefInt64Ptr(it.CompletedAtMs),
			DurationMs:    durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:        "completed",
			HasDetail:     strings.TrimSpace(it.Path) != "",
		}, true
	case *protocol.CollabAgentToolCallThreadItem:
		prompt := ""
		if it.Prompt != nil {
			prompt = *it.Prompt
		}
		modelName := ""
		if it.Model != nil {
			modelName = strings.TrimSpace(*it.Model)
		}
		rawOut := formatCollabAgentStates(it.AgentsStates)
		subs := extractSubagentStates(it)
		return TurnItem{
			ID:              it.ID,
			Kind:            "collab",
			ToolName:        string(it.Tool),
			Query:           modelName,
			Text:            prompt,
			Output:          truncateHeadTailUTF8Bytes(rawOut, outputCap),
			Subagents:       subs,
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          mapCollabToolStatus(it.Status),
			DetailTruncated: outputCap > 0 && len(rawOut) > outputCap,
			HasDetail:       strings.TrimSpace(prompt) != "" || strings.TrimSpace(rawOut) != "" || len(subs) > 0,
		}, true
	case *protocol.SubAgentActivityThreadItem:
		status := "completed"
		switch it.Kind {
		case protocol.SubAgentActivityKindStarted, protocol.SubAgentActivityKindInteracted:
			status = "running"
		case protocol.SubAgentActivityKindInterrupted:
			status = "interrupted"
		}
		return TurnItem{
			ID:            it.ID,
			Kind:          "collab",
			ToolName:      it.AgentPath,
			StartedAtMs:   derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs: derefInt64Ptr(it.CompletedAtMs),
			DurationMs:    durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:        status,
		}, true
	case *protocol.ContextCompactionThreadItem:
		return TurnItem{
			ID:            it.ID,
			Kind:          "compaction",
			StartedAtMs:   derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs: derefInt64Ptr(it.CompletedAtMs),
			DurationMs:    durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:        "completed",
		}, true
	default:
		return convertExtraThreadItem(raw)
	}
}

func convertMemoryCitation(mc *protocol.MemoryCitation) *MemoryCitationMeta {
	if mc == nil || (len(mc.Entries) == 0 && len(mc.ThreadIDs) == 0) {
		return nil
	}
	out := &MemoryCitationMeta{}
	for _, e := range mc.Entries {
		path := strings.TrimSpace(e.Path)
		note := strings.TrimSpace(e.Note)
		if path == "" && note == "" {
			continue
		}
		out.Entries = append(out.Entries, MemoryCitationEntryMeta{
			Path:      path,
			LineStart: int(e.LineStart),
			LineEnd:   int(e.LineEnd),
			Note:      note,
		})
	}
	for _, tid := range mc.ThreadIDs {
		if s := strings.TrimSpace(tid); s != "" {
			out.ThreadIDs = append(out.ThreadIDs, s)
		}
	}
	if len(out.Entries) == 0 && len(out.ThreadIDs) == 0 {
		return nil
	}
	return out
}

func webSearchActionKind(wrapper *protocol.WebSearchActionWrapper) string {
	if wrapper == nil || wrapper.Value == nil {
		return "search"
	}
	switch wrapper.Value.(type) {
	case *protocol.OpenPageWebSearchAction:
		return "open_page"
	case *protocol.FindInPageWebSearchAction:
		return "find_in_page"
	case *protocol.SearchWebSearchAction:
		return "search"
	default:
		return "search"
	}
}

func extractDynamicToolMedia(items []protocol.DynamicToolCallOutputContentItemWrapper) []MediaInput {
	if len(items) == 0 {
		return nil
	}
	var out []MediaInput
	for _, w := range items {
		switch v := w.Value.(type) {
		case *protocol.InputImageDynamicToolCallOutputContentItem:
			if v == nil {
				continue
			}
			u := strings.TrimSpace(v.ImageURL)
			if u == "" {
				continue
			}
			low := strings.ToLower(u)
			if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "data:") {
				out = append(out, MediaInput{Kind: MediaKindImage, URL: u})
			} else {
				out = append(out, MediaInput{Kind: MediaKindLocalImage, Path: u, Name: baseNamePreservingURI(u)})
			}
		case *protocol.InputAudioDynamicToolCallOutputContentItem:
			if v == nil {
				continue
			}
			u := strings.TrimSpace(v.AudioURL)
			if u == "" {
				continue
			}
			low := strings.ToLower(u)
			if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "data:") {
				out = append(out, MediaInput{Kind: MediaKindAudio, URL: u})
			} else {
				out = append(out, MediaInput{Kind: MediaKindLocalAudio, Path: u, Name: baseNamePreservingURI(u)})
			}
		}
	}
	return out
}

func convertCommandActions(actions []protocol.CommandActionWrapper) []CommandActionMeta {
	if len(actions) == 0 {
		return nil
	}
	out := make([]CommandActionMeta, 0, len(actions))
	for _, w := range actions {
		switch a := w.Value.(type) {
		case *protocol.ReadCommandAction:
			out = append(out, CommandActionMeta{
				Kind:    "read",
				Name:    a.Name,
				Path:    a.Path,
				Command: unwrapShellCommand(a.Command),
			})
		case *protocol.ListFilesCommandAction:
			path := ""
			if a.Path != nil {
				path = *a.Path
			}
			out = append(out, CommandActionMeta{
				Kind:    "list_files",
				Path:    path,
				Command: unwrapShellCommand(a.Command),
			})
		case *protocol.SearchCommandAction:
			path, query := "", ""
			if a.Path != nil {
				path = *a.Path
			}
			if a.Query != nil {
				query = *a.Query
			}
			out = append(out, CommandActionMeta{
				Kind:    "search",
				Query:   query,
				Path:    path,
				Command: unwrapShellCommand(a.Command),
			})
		case *protocol.UnknownCommandAction:
			out = append(out, CommandActionMeta{
				Kind:    "unknown",
				Command: unwrapShellCommand(a.Command),
			})
		}
	}
	return out
}

func convertFileChanges(changes []protocol.FileUpdateChange) []FileChangeMeta {
	out, _ := convertFileChangesWithLimit(changes, maxItemOutputBytes)
	return out
}

func convertFileChangesWithLimit(changes []protocol.FileUpdateChange, diffCap int) ([]FileChangeMeta, bool) {
	if len(changes) == 0 {
		return nil, false
	}
	out := make([]FileChangeMeta, 0, len(changes))
	anyTrunc := false
	for _, ch := range changes {
		kind := "update"
		movePath := ""
		switch k := ch.Kind.Value.(type) {
		case *protocol.AddPatchChangeKind:
			kind = "add"
		case *protocol.DeletePatchChangeKind:
			kind = "delete"
		case *protocol.UpdatePatchChangeKind:
			kind = "update"
			if k.MovePath != nil {
				movePath = *k.MovePath
			}
		}
		diff, add, del, trunc := normalizeFileChangeDiffWithLimit(kind, ch.Diff, false, diffCap)
		if trunc {
			anyTrunc = true
		}
		out = append(out, FileChangeMeta{
			Path:      ch.Path,
			Kind:      kind,
			MovePath:  movePath,
			Additions: add,
			Deletions: del,
			Diff:      diff,
		})
	}
	return out, anyTrunc
}

func summarizeMcpResult(res *protocol.McpToolCallResult) string {
	if res == nil {
		return ""
	}
	var parts []string
	for _, item := range res.Content {
		if m, ok := item.(map[string]any); ok {
			if txt, ok := m["text"].(string); ok && strings.TrimSpace(txt) != "" {
				parts = append(parts, txt)
			}
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n")
	}
	if res.StructuredContent != nil {
		if s := formatToolArgumentsJSON(res.StructuredContent); s != "" {
			return s
		}
	}
	if len(res.Content) > 0 {
		return formatToolArgumentsJSON(res.Content)
	}
	return ""
}

func formatToolArgumentsJSON(args any) string {
	if args == nil {
		return ""
	}
	if s, ok := args.(string); ok {
		trimmed := strings.TrimSpace(s)
		switch trimmed {
		case "", "{}", "[]", "null":
			return ""
		}
		var parsed any
		if json.Unmarshal([]byte(trimmed), &parsed) == nil && parsed != nil {
			if pretty := formatToolArgumentsJSON(parsed); pretty != "" {
				return pretty
			}
		}
		return truncateHeadTailUTF8Bytes(trimmed, maxItemOutputBytes)
	}
	compact, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	raw := strings.TrimSpace(string(compact))
	switch raw {
	case "", "{}", "[]", "null":
		return ""
	}
	if len(raw) > 64 {
		if indented, err := json.MarshalIndent(args, "", "  "); err == nil {
			return truncateHeadTailUTF8Bytes(string(indented), maxItemOutputBytes)
		}
	}
	return truncateHeadTailUTF8Bytes(raw, maxItemOutputBytes)
}

func summarizeDynamicToolContent(items []protocol.DynamicToolCallOutputContentItemWrapper) string {
	if len(items) == 0 {
		return ""
	}
	var parts []string
	for _, w := range items {
		if txt, ok := w.Value.(*protocol.InputTextDynamicToolCallOutputContentItem); ok && txt != nil {
			if s := strings.TrimSpace(txt.Text); s != "" {
				parts = append(parts, s)
			}
		}
	}
	return strings.Join(parts, "\n")
}

func formatWebSearchDetails(it *protocol.WebSearchThreadItem, primaryQuery string) string {
	if it == nil {
		return ""
	}
	var lines []string
	if it.Action != nil {
		switch act := it.Action.Value.(type) {
		case *protocol.SearchWebSearchAction:
			if act.Queries != nil {
				for _, q := range *act.Queries {
					q = strings.TrimSpace(q)
					if q != "" && q != primaryQuery {
						lines = append(lines, q)
					}
				}
			}
		case *protocol.OpenPageWebSearchAction:
			if act.URL != nil {
				if u := strings.TrimSpace(*act.URL); u != "" && u != primaryQuery {
					lines = append(lines, u)
				}
			}
		case *protocol.FindInPageWebSearchAction:
			if act.URL != nil && strings.TrimSpace(*act.URL) != "" && strings.TrimSpace(*act.URL) != primaryQuery {
				lines = append(lines, strings.TrimSpace(*act.URL))
			}
		}
	}
	if it.Results != nil {
		for _, raw := range *it.Results {
			var obj map[string]any
			if json.Unmarshal(raw, &obj) != nil {
				var str string
				if json.Unmarshal(raw, &str) == nil {
					str = strings.ReplaceAll(strings.ReplaceAll(str, "\r\n", "\n"), "\r", "\n")
					for _, line := range strings.Split(str, "\n") {
						if s := strings.TrimRight(line, " \t"); strings.TrimSpace(s) != "" {
							lines = append(lines, s)
						}
					}
					continue
				}
				if s := strings.TrimSpace(string(raw)); s != "" {
					lines = append(lines, s)
				}
				continue
			}
			firstStr := func(keys ...string) string {
				for _, k := range keys {
					if v, ok := obj[k].(string); ok {
						if strings.TrimSpace(v) != "" {
							return v
						}
					}
				}
				return ""
			}
			title := strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(strings.TrimSpace(firstStr("title", "name")))
			url := strings.TrimSpace(firstStr("url", "link"))
			snippet := firstStr("snippet", "description", "summary", "text", "content")
			switch {
			case title != "" && url != "":
				lines = append(lines, title+" — "+url)
			case url != "":
				lines = append(lines, url)
			case title != "":
				lines = append(lines, title)
			}
			if snippet != "" {
				norm := strings.ReplaceAll(strings.ReplaceAll(snippet, "\r\n", "\n"), "\r", "\n")
				for _, sl := range strings.Split(norm, "\n") {
					trimmedRight := strings.TrimRight(sl, " \t")
					if strings.TrimSpace(trimmedRight) != "" {
						lines = append(lines, "  "+trimmedRight)
					}
				}
			}
		}
	}
	return strings.Join(lines, "\n")
}

func formatCollabAgentStates(states map[string]protocol.CollabAgentState) string {
	if len(states) == 0 {
		return ""
	}
	keys := make([]string, 0, len(states))
	for k := range states {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var lines []string
	for _, k := range keys {
		st := states[k]
		head := fmt.Sprintf("%s: %s", k, st.Status)
		if st.Message != nil && strings.TrimSpace(*st.Message) != "" {
			lines = append(lines, head+" — "+strings.TrimSpace(*st.Message))
		} else {
			lines = append(lines, head)
		}
	}
	return strings.Join(lines, "\n")
}

func extractWebSearchActionQuery(act protocol.WebSearchAction) string {
	switch a := act.(type) {
	case *protocol.SearchWebSearchAction:
		if a.Query != nil && strings.TrimSpace(*a.Query) != "" {
			return strings.TrimSpace(*a.Query)
		}
		if a.Queries != nil && len(*a.Queries) > 0 {
			return strings.TrimSpace((*a.Queries)[0])
		}
	case *protocol.OpenPageWebSearchAction:
		if a.URL != nil {
			return strings.TrimSpace(*a.URL)
		}
	case *protocol.FindInPageWebSearchAction:
		if a.Pattern != nil && strings.TrimSpace(*a.Pattern) != "" {
			return strings.TrimSpace(*a.Pattern)
		}
		if a.URL != nil {
			return strings.TrimSpace(*a.URL)
		}
	}
	return ""
}

func formatTurnPlanText(explanation *string, steps []protocol.TurnPlanStep) string {
	var b strings.Builder
	if explanation != nil && strings.TrimSpace(*explanation) != "" {
		b.WriteString(strings.TrimSpace(*explanation))
	}
	for _, st := range steps {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		marker := "[ ] "
		switch st.Status {
		case protocol.TurnPlanStepStatusCompleted:
			marker = "[x] "
		case protocol.TurnPlanStepStatusInProgress:
			marker = "[›] "
		}
		b.WriteString(marker)
		b.WriteString(strings.TrimSpace(st.Step))
	}
	return b.String()
}

func mapCommandStatus(st protocol.CommandExecutionStatus) string {
	switch st {
	case protocol.CommandExecutionStatusInProgress:
		return "running"
	case protocol.CommandExecutionStatusFailed:
		return "failed"
	case protocol.CommandExecutionStatusDeclined:
		return "declined"
	default:
		return "completed"
	}
}

func mapPatchStatus(st protocol.PatchApplyStatus) string {
	switch st {
	case protocol.PatchApplyStatusInProgress:
		return "running"
	case protocol.PatchApplyStatusFailed:
		return "failed"
	case protocol.PatchApplyStatusDeclined:
		return "declined"
	default:
		return "completed"
	}
}

func mapMcpStatus(st protocol.McpToolCallStatus) string {
	switch st {
	case protocol.McpToolCallStatusInProgress:
		return "running"
	case protocol.McpToolCallStatusFailed:
		return "failed"
	default:
		return "completed"
	}
}

func mapDynamicToolStatus(st protocol.DynamicToolCallStatus, success *bool) string {
	switch st {
	case protocol.DynamicToolCallStatusInProgress:
		return "running"
	case protocol.DynamicToolCallStatusFailed:
		return "failed"
	default:
		if success != nil && !*success {
			return "failed"
		}
		return "completed"
	}
}

func mapCollabToolStatus(st protocol.CollabAgentToolCallStatus) string {
	switch st {
	case protocol.CollabAgentToolCallStatusInProgress:
		return "running"
	case protocol.CollabAgentToolCallStatusFailed:
		return "failed"
	case protocol.CollabAgentToolCallStatusInterrupted:
		return "interrupted"
	default:
		return "completed"
	}
}

func countDiffLines(diff string) (add, del int) {
	if diff == "" {
		return 0, 0
	}
	for _, line := range strings.Split(diff, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			add++
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			del++
		}
	}
	return add, del
}

func isUnifiedDiffText(clean, kind string) bool {
	lines := strings.Split(clean, "\n")
	for _, line := range lines {
		if strings.HasPrefix(line, "@@ ") ||
			strings.HasPrefix(line, "diff --git ") ||
			strings.HasPrefix(line, "--- ") ||
			strings.HasPrefix(line, "+++ ") {
			return true
		}
	}
	if kind != "add" && kind != "delete" {
		return false
	}
	nonEmpty := 0
	for _, line := range lines {
		if line == "" {
			continue
		}
		nonEmpty++
		switch kind {
		case "add":
			if !strings.HasPrefix(line, "+") || strings.HasPrefix(line, "+ ") {
				return false
			}
		case "delete":
			if !strings.HasPrefix(line, "-") || strings.HasPrefix(line, "- ") {
				return false
			}
		}
	}
	return nonEmpty > 0
}

func normalizeFileChangeDiff(kind, raw string, rawIsPlainContent bool) (normalized string, add, del int) {
	normalized, add, del, _ = normalizeFileChangeDiffWithLimit(kind, raw, rawIsPlainContent, maxItemOutputBytes)
	return normalized, add, del
}

func normalizeFileChangeDiffWithLimit(kind, raw string, rawIsPlainContent bool, diffCap int) (normalized string, add, del int, truncated bool) {
	if raw == "" {
		return "", 0, 0, false
	}
	clean := strings.ReplaceAll(raw, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "\n")

	if kind != "add" && kind != "delete" {
		if idx := strings.LastIndex(clean, "\n\nMoved to: "); idx >= 0 && !strings.Contains(clean[idx+2:], "\n") {
			clean = strings.TrimRight(clean[:idx], "\n")
		} else if strings.HasPrefix(clean, "Moved to: ") && !strings.Contains(clean, "\n") {
			clean = ""
		}
		add, del = countDiffLines(clean)
		return truncateUTF8Bytes(clean, diffCap), add, del, diffCap > 0 && len(clean) > diffCap
	}

	if !rawIsPlainContent && isUnifiedDiffText(clean, kind) {
		add, del = countDiffLines(clean)
		hasHunk := strings.HasPrefix(clean, "@@ ") || strings.Contains(clean, "\n@@ ")
		if !hasHunk {
			body := strings.TrimSuffix(clean, "\n")
			if kind == "add" {
				clean = fmt.Sprintf("@@ -0,0 +1,%d @@\n%s", max(1, add), body)
			} else {
				clean = fmt.Sprintf("@@ -1,%d +0,0 @@\n%s", max(1, del), body)
			}
		}
		return truncateUTF8Bytes(clean, diffCap), add, del, diffCap > 0 && len(clean) > diffCap
	}

	trimmed := strings.TrimSuffix(clean, "\n")
	lines := strings.Split(trimmed, "\n")
	var b strings.Builder
	if kind == "add" {
		add = len(lines)
		fmt.Fprintf(&b, "@@ -0,0 +1,%d @@", add)
		for _, ln := range lines {
			b.WriteByte('\n')
			b.WriteByte('+')
			b.WriteString(ln)
		}
	} else {
		del = len(lines)
		fmt.Fprintf(&b, "@@ -1,%d +0,0 @@", del)
		for _, ln := range lines {
			b.WriteByte('\n')
			b.WriteByte('-')
			b.WriteString(ln)
		}
	}
	full := b.String()
	return truncateUTF8Bytes(full, diffCap), add, del, diffCap > 0 && len(full) > diffCap
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimRight(s[:cut], " \t\r\n") + "\n…"
}

func unwrapShellCommand(cmd string) string {
	return UnwrapShellCommand(cmd)
}

func unwrapShellArgv(argv []string) string {
	args := argv
	if len(args) > 0 && filepath.Base(strings.TrimSpace(args[0])) == "env" {
		args = args[1:]
	}
	if len(args) >= 3 && isRecognizedShell(args[0]) {
		flag := strings.TrimSpace(args[1])
		switch {
		case (flag == "-lc" || flag == "-c" || flag == "-ilc" || flag == "-ic") && len(args) == 3:
			return strings.TrimSpace(args[2])
		case flag == "-l" && len(args) == 4 && strings.TrimSpace(args[2]) == "-c":
			return strings.TrimSpace(args[3])
		}
	}
	return UnwrapShellCommand(strings.Join(argv, " "))
}

func isNoRolloutError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no rollout") || strings.Contains(msg, "not materialized yet")
}

func fullHydrateResultSize(res *HydrateResult) (int, bool) {
	if res == nil {
		return 0, false
	}
	encoded, err := json.Marshal(*res)
	if err != nil {
		return 0, false
	}
	return len(encoded), true
}

func cloneTurnForBudget(t HydrateTurn) HydrateTurn {
	cloned := t
	cloned.Items = make([]TurnItem, len(t.Items))
	for i, it := range t.Items {
		cloned.Items[i] = cloneTurnItem(it)
	}
	return cloned
}

func isPrimaryTurnProseKind(kind string) bool {
	switch kind {
	case "user", "assistant", "commentary", "plan", "compaction", "scheduler_event":
		return true
	default:
		return false
	}
}

func markExpandableItemDetails(items []TurnItem) {
	for i := range items {
		it := &items[i]
		if it.HasDetail {
			continue
		}
		switch it.Kind {
		case "thought":
			it.HasDetail = strings.TrimSpace(it.ThoughtSummary) != "" || strings.TrimSpace(it.ThoughtText) != ""
		case "command":
			it.HasDetail = strings.TrimSpace(it.Output) != ""
		case "file_change":
			if len(it.Changes) > 1 {
				it.HasDetail = true
				continue
			}
			for _, ch := range it.Changes {
				if strings.TrimSpace(ch.Diff) != "" {
					it.HasDetail = true
					break
				}
			}
		case "mcp_tool":
			it.HasDetail = strings.TrimSpace(it.Query) != "" || strings.TrimSpace(it.Output) != "" || strings.TrimSpace(it.Text) != "" || len(it.Media) > 0
		case "web_search":
			it.HasDetail = strings.TrimSpace(it.Output) != ""
		case "collab":
			it.HasDetail = strings.TrimSpace(it.Text) != "" || strings.TrimSpace(it.Output) != "" || len(it.Subagents) > 0
		case "plan":
			it.HasDetail = strings.TrimSpace(it.Text) != ""
		}
	}
}

// shrinkTurnTraceFields tightens collapsed tool/thought detail payloads while
// leaving user prompts, assistant answers, commentary, plans, and compaction
// dividers untouched.
func shrinkTurnTraceFields(items []TurnItem, traceLimit, outputLimit, diffLimit, maxChanges int) {
	for i := range items {
		it := &items[i]
		for j := range it.Media {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(it.Media[j].URL)), "data:") && len(it.Media[j].URL) > 1024 {
				it.Media[j].URL = ""
				it.DetailTruncated = true
			}
		}
		if isPrimaryTurnProseKind(it.Kind) {
			continue
		}
		if len(it.Text) > traceLimit {
			if traceLimit <= 0 {
				it.Text = ""
			} else {
				it.Text = truncateUTF8Bytes(it.Text, traceLimit)
			}
			it.DetailTruncated = true
		}
		if outputLimit <= 0 {
			if it.ThoughtText != "" {
				it.ThoughtText = ""
				it.DetailTruncated = true
			}
			if len(it.ThoughtSummary) > 160 {
				it.ThoughtSummary = truncateUTF8Bytes(it.ThoughtSummary, 160)
				it.DetailTruncated = true
			}
			if it.Output != "" {
				it.Output = ""
				it.DetailTruncated = true
			}
		} else {
			if len(it.ThoughtText) > traceLimit {
				it.ThoughtText = truncateUTF8Bytes(it.ThoughtText, traceLimit)
				it.DetailTruncated = true
			}
			if len(it.ThoughtSummary) > traceLimit {
				it.ThoughtSummary = truncateUTF8Bytes(it.ThoughtSummary, traceLimit)
				it.DetailTruncated = true
			}
			if len(it.Output) > outputLimit {
				it.Output = truncateHeadTailUTF8Bytes(it.Output, outputLimit)
				it.DetailTruncated = true
			}
		}
		if len(it.Command) > max(256, traceLimit) {
			it.Command = truncateUTF8Bytes(it.Command, max(256, traceLimit))
			it.DetailTruncated = true
		}
		if len(it.Query) > max(256, traceLimit) {
			it.Query = truncateUTF8Bytes(it.Query, max(256, traceLimit))
			it.DetailTruncated = true
		}
		if maxChanges > 0 && len(it.Changes) > maxChanges {
			var extraAdd, extraDel int
			for _, dropped := range it.Changes[maxChanges:] {
				extraAdd += dropped.Additions
				extraDel += dropped.Deletions
			}
			it.Changes = it.Changes[:maxChanges]
			if maxChanges > 0 && (extraAdd > 0 || extraDel > 0) {
				it.Changes[maxChanges-1].Additions += extraAdd
				it.Changes[maxChanges-1].Deletions += extraDel
			}
			it.DetailTruncated = true
		}
		for j := range it.Changes {
			if diffLimit <= 0 {
				if it.Changes[j].Diff != "" {
					it.Changes[j].Diff = ""
					it.DetailTruncated = true
				}
			} else if len(it.Changes[j].Diff) > diffLimit {
				it.Changes[j].Diff = truncateUTF8Bytes(it.Changes[j].Diff, diffLimit)
				it.DetailTruncated = true
			}
		}
	}
}

func shrinkTurnProseFields(items []TurnItem, textLimit int) {
	for i := range items {
		it := &items[i]
		if !isPrimaryTurnProseKind(it.Kind) {
			continue
		}
		if len(it.Text) > textLimit {
			it.Text = truncateUTF8Bytes(it.Text, textLimit)
			it.DetailTruncated = true
		}
	}
}

func shrinkTurnItemFields(items []TurnItem, textLimit, diffLimit, maxChanges int) {
	shrinkTurnTraceFields(items, textLimit, textLimit, diffLimit, maxChanges)
	shrinkTurnProseFields(items, textLimit)
}

func trimHydrateResultToBudget(res *HydrateResult, budget int) {
	if res == nil || budget <= 0 {
		return
	}
	if len(res.TurnDiff) > maxTurnDiffBytes {
		res.TurnDiff = truncateHeadTailUTF8Bytes(res.TurnDiff, maxTurnDiffBytes)
	}
	if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
		return
	}
	if len(res.TurnDiff) > 64*1024 {
		res.TurnDiff = truncateHeadTailUTF8Bytes(res.TurnDiff, 64*1024)
		if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
			return
		}
	}

	if n := len(res.Turns); n > 1 {
		origTurns := res.Turns
		res.Truncated = true
		hasEarlier := true
		res.HasEarlierTurns = &hasEarlier
		res.Turns = origTurns[n-1:]
		res.PreviousTurnID = origTurns[n-2].TurnID
		if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
			lo, hi := 1, n-1
			for lo < hi {
				mid := lo + (hi-lo)/2
				res.Turns = origTurns[mid:]
				if msz, mok := fullHydrateResultSize(res); !mok || msz <= budget {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			res.Turns = origTurns[lo:]
			res.PreviousTurnID = origTurns[lo-1].TurnID
			return
		}
	}

	if len(res.Turns) == 1 {
		if res.HasEarlierTurns == nil {
			noEarlier := false
			res.HasEarlierTurns = &noEarlier
		}
		res.Truncated = true
		single := cloneTurnForBudget(res.Turns[0])
		markExpandableItemDetails(single.Items)
		res.Turns = []HydrateTurn{single}

		// Phase 1: shrink and strip collapsed tool/thought payloads first while
		// keeping user prompts, assistant answers, commentary, plans, and
		// compaction dividers completely intact.
		traceSteps := []struct {
			traceLimit  int
			outputLimit int
			diffLimit   int
			maxChanges  int
		}{
			{64 * 1024, 64 * 1024, 32 * 1024, 64},
			{16 * 1024, 16 * 1024, 8 * 1024, 32},
			{4 * 1024, 4 * 1024, 2 * 1024, 16},
			{1024, 1024, 512, 8},
			{256, 0, 0, 4},
		}
		for _, st := range traceSteps {
			shrinkTurnTraceFields(res.Turns[0].Items, st.traceLimit, st.outputLimit, st.diffLimit, st.maxChanges)
			if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
				return
			}
		}

		// Phase 1b: if single oversized prose messages alone exceed a large fraction
		// of the transport budget (e.g., 600 KiB user + 600 KiB assistant), cap
		// only those oversized prose fields before dropping trace step headers.
		if budget >= 8*1024 {
			for _, proseCap := range []int{budget / 2, budget / 3} {
				shrinkTurnProseFields(res.Turns[0].Items, proseCap)
				if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
					return
				}
			}
		}

		// Phase 2: omit oldest middle trace items when item headers themselves
		// exceed budget, recording the omitted count and boundary for pull paging.
		items := res.Turns[0].Items
		prefixEnd := 0
		for prefixEnd < len(items) && items[prefixEnd].Kind == "user" {
			prefixEnd++
		}
		suffixStart := len(items)
		if suffixStart > prefixEnd && items[suffixStart-1].Kind == "assistant" {
			suffixStart--
		}
		mid := items[prefixEnd:suffixStart]
		omitted := res.Turns[0].OmittedItems
		for len(mid) > 0 {
			drop := 1
			if len(mid) > 8 {
				drop = len(mid) / 2
			}
			mid = mid[drop:]
			omitted += drop
			rebuilt := make([]TurnItem, 0, prefixEnd+len(mid)+(len(items)-suffixStart))
			rebuilt = append(rebuilt, items[:prefixEnd]...)
			rebuilt = append(rebuilt, mid...)
			rebuilt = append(rebuilt, items[suffixStart:]...)
			res.Turns[0].Items = rebuilt
			res.Turns[0].ItemsTruncated = true
			res.Turns[0].OmittedItems = omitted
			switch {
			case len(mid) > 0:
				res.Turns[0].OmittedBefore = mid[0].ID
			case suffixStart < len(items):
				res.Turns[0].OmittedBefore = items[suffixStart].ID
			default:
				res.Turns[0].OmittedBefore = ""
			}
			if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
				return
			}
		}

		// Phase 3: final prose fallback for tiny budgets (e.g. unit-test 4 KiB pages).
		for _, proseCap := range []int{16 * 1024, 4 * 1024, 1024, 256, 64} {
			shrinkTurnItemFields(res.Turns[0].Items, proseCap, min(32, proseCap/2), 2)
			if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
				return
			}
		}
	}

	// Phase 4: trim auxiliary diff/answered payloads if non-turn fields push over budget.
	for _, diffCap := range []int{16 * 1024, 4 * 1024, 0} {
		if len(res.TurnDiff) > diffCap {
			if diffCap == 0 {
				res.TurnDiff = ""
			} else {
				res.TurnDiff = truncateHeadTailUTF8Bytes(res.TurnDiff, diffCap)
			}
			if sz, ok := fullHydrateResultSize(res); !ok || sz <= budget {
				return
			}
		}
	}
	if len(res.AnsweredInputs) > 8 {
		res.AnsweredInputs = res.AnsweredInputs[len(res.AnsweredInputs)-8:]
	}
}

func trimHydrateTurnsToBudget(sess Session, activeTurnID string, turns []HydrateTurn, budget int) ([]HydrateTurn, bool) {
	if len(turns) == 0 || budget <= 0 {
		return turns, false
	}
	res := HydrateResult{
		Session:      sess,
		Turns:        turns,
		ActiveTurnID: activeTurnID,
	}
	trimHydrateResultToBudget(&res, budget)
	return res.Turns, res.Truncated
}

func joinUserInputs(inputs []protocol.UserInput) string {
	var parts []string
	for _, in := range inputs {
		if v, ok := in.(*protocol.TextUserInput); ok && v != nil && v.Text != "" {
			parts = append(parts, v.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func threadItemID(item protocol.ThreadItem) string {
	switch it := item.(type) {
	case *protocol.UserMessageThreadItem:
		return it.ID
	case *protocol.ReasoningThreadItem:
		return it.ID
	case *protocol.AgentMessageThreadItem:
		return it.ID
	case *protocol.CommandExecutionThreadItem:
		return it.ID
	case *protocol.FileChangeThreadItem:
		return it.ID
	case *protocol.PlanThreadItem:
		return it.ID
	case *protocol.McpToolCallThreadItem:
		return it.ID
	case *protocol.DynamicToolCallThreadItem:
		return it.ID
	case *protocol.WebSearchThreadItem:
		return it.ID
	case *protocol.ImageViewThreadItem:
		return it.ID
	case *protocol.CollabAgentToolCallThreadItem:
		return it.ID
	case *protocol.SubAgentActivityThreadItem:
		return it.ID
	case *protocol.ContextCompactionThreadItem:
		return it.ID
	default:
		return extraThreadItemID(item)
	}
}

func joinNonEmpty(parts []string, sep string) string {
	filtered := parts[:0:0]
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			filtered = append(filtered, p)
		}
	}
	return strings.Join(filtered, sep)
}

func durationFromMsPtrs(startMs, endMs *int64) int64 {
	if startMs == nil || endMs == nil || *endMs <= *startMs {
		return 0
	}
	return *endMs - *startMs
}

func mapTurnStatusToSessionStatus(status protocol.TurnStatus) string {
	switch status {
	case protocol.TurnStatusInterrupted:
		return "interrupted"
	case protocol.TurnStatusFailed:
		return "error"
	case protocol.TurnStatusInProgress:
		return "running"
	default:
		return "idle"
	}
}

func deriveSessionTitle(prompt string) string {
	firstLine := prompt
	if idx := strings.IndexAny(firstLine, "\r\n"); idx >= 0 {
		firstLine = firstLine[:idx]
	}
	return capSessionTitle(strings.TrimSpace(firstLine))
}

// capSessionTitle trims a title to the shared rune budget and marks the cut.
// Placeholder titles and generated titles use the same limit.
func capSessionTitle(title string) string {
	if utf8.RuneCountInString(title) <= autoTitleMaxRunes {
		return title
	}
	runes := []rune(title)
	return strings.TrimSpace(string(runes[:autoTitleMaxRunes-1])) + "…"
}
