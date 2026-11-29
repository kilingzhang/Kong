//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/usagesvc"
	"sync"
	"sync/atomic"
	"time"
)

type turnRuntimeState struct {
	runtimeMu             sync.Mutex
	activeTurnBySession   map[string]string
	startingTurnBySession map[string]*pendingTurnStart
	turnStartedAt         map[turnKey]time.Time
	thoughtStartedAt      map[itemKey]time.Time
	liveFileChanges       map[itemKey][]FileChangeMeta
	runningCompactions    map[turnKey][]string
	stepTimingBySession   map[string]*stepTimingState
	turnDiffBySession     map[string]string
	warningsBySession     map[string][]string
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
}

type hookRegistryState struct {
	hookMu                sync.RWMutex
	dynamicTools          map[string]DynamicToolHandler
	authRefreshHandler    AuthTokensRefreshHandler
	attestationHandler    AttestationHandler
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
}

type providerSessionPool struct {
	providerMu       sync.Mutex
	providerSessions map[string]*managedProviderSession
	hydrateFlightsMu sync.Mutex
	hydrateFlights   map[string]*hydrateFlight
}

type pendingRequestStore struct {
	reqMu       sync.Mutex
	reqClosed   bool
	pendingReqs map[string]*pendingRequestEntry
}

type schedCoordinatorState struct {
	schedMu                sync.Mutex
	turnTrackBySess        map[string]*activeTurnTracking
	turnEpochBySess        map[string]uint64
	turnActiveBySess       map[string]bool
	cycleStartedAtBySess   map[string]int64
	heldCompletionBySess   map[string]heldTurnCompletion
	deferredBgUnreadBySess map[string]string
	crossEngineSteerBySess map[string]*crossEngineSteerHandoff
	schedLoopCount         map[string]int
	schedCtx               context.Context
	schedCancel            context.CancelFunc
	schedWG                sync.WaitGroup
	schedEventsMu          sync.Mutex
	schedEventsBySess      map[string][]persistedSchedulerEvent
}

type tokenTelemetryState struct {
	tokenMu                   sync.Mutex
	tokenUsageBySession       map[string]TokenUsageSnapshot
	speedBySession            map[string]*sessionSpeedTracker
	preCompactTokensBySession map[string]int64
	fakeLimits                *usagesvc.ProviderAccountLimits
	turnSpeedMu               sync.Mutex
	turnSpeedByKey            map[turnKey]usagesvc.Speed
}

type itemStreamState struct {
	itemMetaMu                 sync.Mutex
	itemMetaBySess             map[string]map[string]trackedItemMeta
	pendingCompactToItemBySess map[string]string
	injectedDevItemsBySess     map[string][]json.RawMessage
	awaitingContextRestore     map[string]bool
	steeredMarkers             map[string][]steeredTurnMarker
	answeredInputsBySess       map[string][]AnsweredInputRecord
	streamMu                   sync.Mutex
	streamBySession            map[string]*sessionStreamState
}

type turnQueueState struct {
	queueMu           sync.Mutex
	queuedBySession   map[string][]QueuedTurn
	queuedMetaByID    map[string]TurnOptions
	drainingBySession map[string]bool
	beforeSend        QueuedTurnPromptTransform
}

type subagentRuntimeState struct {
	subagentMu                sync.RWMutex
	parentThreadByChild       map[string]string
	subagentEntries           map[string]*liveSubagentEntry
	pendingChildTurns         map[string]*pendingChildTurn
	interruptedNativeTurns    map[string]int64
	wokenSubagents            map[string]int64
	subagentBackfillInFlight  map[string]bool
	wakeAttrByTurn            map[string]SubagentStateMeta
	pendingWakes              map[string][]pendingSubagentWake
	wakeSeq                   uint64
	disableSubagentParentWake bool
}

type serviceProbeState struct {
	toolEnvMu                       sync.Mutex
	toolConfigBySession             map[string]string
	shellProbeMu                    sync.Mutex
	shellProbed                     bool
	shellProbedPath                 string
	binaryAutoCheckStartupDelay     time.Duration
	binaryAutoCheckIntervalOverride time.Duration
	purePATHOnly                    bool
}

type bgSearchRecoveryState struct {
	backgroundRecoveryMu     sync.Mutex
	backgroundRecoveryFrozen bool
	searchMu                 sync.Mutex
	searchInFlight           map[string]*inFlightFileSearch
}

type archiveSweepState struct {
	autoArchiveMu      sync.Mutex
	autoArchiveSweepMu sync.Mutex
	autoArchiveCfg     ArchivePolicyConfig
	autoArchiveTimer   *time.Timer
}

type worktreeServiceState struct {
	worktreeSetupTracker    *WorktreeSetupTracker
	worktreeLaunchMu        sync.Mutex
	worktreeLaunches        map[string]*worktreeLaunchState
	worktreeHandoffInFlight map[string]bool
	worktreeSetupPTY        SetupScriptPTY
	onWorktreeSetupChanged  func(sessionID string, snap *WorktreeSetupSnapshot)
	worktreeTurnDispatcher  func(ctx context.Context, sessionID, prompt string, opts TurnOptions) error
	worktreeBranchGenerator WorktreeBranchTextGenFunc
}

type serviceEventCallbacks struct {
	onIndexChanged          func(IndexSnapshot)
	onSessionArchived       func(sessionID string)
	onSessionEvent          func(SessionEvent)
	onTitleEvent            func(TitleEvent)
	onProviderStatusChanged func(ProviderStatusSnapshot)
	onRateLimitsUpdated     func(usagesvc.ProviderAccountLimits)
	onScheduledTasksChanged func(ScheduledTaskListResult)
	onDraftChanged          func(DraftEvent)
	webhookBaseURLFn        func() string
}
