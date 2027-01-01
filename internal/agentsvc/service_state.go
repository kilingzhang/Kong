//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/filehistory"
	"kong/internal/binmgr"
	"kong/internal/kongproto"
	"sync"
	"sync/atomic"
	"time"
)

type serviceEndpoints struct {
	socketPath string
	endpoint   string
}

// elsewhereState is for chats whose agent and project are on two computers
// (docs/specs/chat-home.md).
type elsewhereState struct {
	selectTaskDevice func(context.Context, kongproto.DeviceRequirements, string) (string, error)
	directory        sessionDirectory
	notes            peerNotes
	folders          borrowedFolders
	borrowed         borrowedProjects
	mountPaths       mountPathTable
	files            lentFiles
}

type turnRuntimeState struct {
	runtimeMu               sync.Mutex
	activeTurnBySession     map[string]string
	startingTurnBySession   map[string]*pendingTurnStart
	turnStartGates          map[string]chan struct{}
	rollingBack             sync.Map           // sessions whose messages are being rolled back
	fileHistory             *filehistory.Store // nil without a state folder
	startTimeout            time.Duration
	turnStartedAt           map[turnKey]time.Time
	thoughtStartedAt        map[itemKey]time.Time
	liveFileChanges         map[itemKey][]agentproto.FileChangeMeta
	runningCompactions      map[turnKey][]string
	stepTimingBySession     map[string]*stepTimingState
	turnDiffBySession       map[string]string
	warningsBySession       map[string][]string
	dismissedWarnBySess     map[string]map[string]bool
	modelRerouteBySession   map[string]string
	experimentalCfg         agentproto.ExperimentalConfig
	promptSuggestions       map[string]agentproto.PromptSuggestion
	pendingDriverSugg       map[string]agentproto.PromptSuggestion
	inFlightSamples         map[string]*inFlightPromptSample
	lastTurnPromptBySession map[string]lastTurnUserPrompt
	abortedStartInterrupt   map[string]time.Time
	clientTurnFlights       map[string]*clientTurnFlight
	clientTurnRecords       map[string]clientTurnRecord
	sampleSeq               atomic.Uint64
	titleSamples            map[string]*inFlightTitleSample
	titleAttempts           map[string]int
	titleWait               time.Duration // see sessionTitleWait
	mcpAppContext           mcpAppModelContextState

	// turnClientMu guards turnClientMessages alone, so stamping an event never
	// waits on or nests inside runtimeMu.
	turnClientMu       sync.Mutex
	turnClientMessages map[string]turnClientMessage
}

type lastTurnUserPrompt struct {
	TurnID         string
	Text           string
	HasAttachments bool
}

type hookRegistryState struct {
	hookMu               sync.RWMutex
	dynamicTools         map[string]DynamicToolHandler
	authRefreshHandler   AuthTokensRefreshHandler
	switcher             *ProviderSwitchService
	drivers              map[string]ProviderDriver
	hookChain            HookChain
	mcpGateway           MCPGateway
	worktreeMgr          WorktreeManager
	ownCopies            OwnCopies
	recentCommandsBySess map[string][]agentproto.CommandSummary
	touchedFilesBySess   map[string][]string
	slashHandlers        []SlashCommandHandler
	sessionExtraEnv      func(ctx context.Context, sess agentproto.Session, profile agentproto.ExecutionProfile) (map[string]string, error)
	attachedHooks        AttachedWorkspaceHooks
	warmHandoff          atomic.Bool
}

type providerSessionPool struct {
	providerMu       sync.Mutex
	providerSessions map[string]*managedProviderSession
	hydrateFlightsMu sync.Mutex
	hydrateFlights   map[string]*hydrateFlight
}

type pendingRequestStore struct {
	// forLeads is what the chats here are about to be told of the requests of
	// the chats they lead (lead.go).
	forLeads      leadNotices
	remoteControl remoteControlAsks
	reqMu         sync.Mutex
	reqClosed     bool
	pendingReqs   map[string]*pendingRequestEntry
	// settling is what Kong looks at for a Bot right now, before any card exists.
	settling map[*settlingRequest]struct{}
	// questionSaveMu orders the writes of the open question cards.
	questionSaveMu sync.Mutex
}

type schedCoordinatorState struct {
	schedMu                     sync.Mutex
	turnTrackBySess             map[string]*activeTurnTracking
	turnEpochBySess             map[string]uint64
	turnActiveBySess            map[string]bool
	approvalGrantsBySess        map[string]map[string]bool
	cycleStartedAtBySess        map[string]int64
	heldCompletionBySess        map[string]heldTurnCompletion
	missingReplyContinuesBySess map[string]int
	deferredBgUnreadBySess      map[string]string
	crossEngineSteerBySess      map[string]*crossEngineSteerHandoff
	schedCtx                    context.Context
	schedCancel                 context.CancelFunc
	schedWG                     workCount
	schedEventsMu               sync.Mutex
	schedEventsBySess           map[string][]persistedSchedulerEvent
	proposals                   *sessionProposalStore
	asks                        askRegistry // docs/specs/hive.md 5
	flows                       flowDesk    // docs/specs/workflows.md
	triage                      *turnTriageService
	usageLimitRecovery          *usageLimitRecoveryWorker
}

type tokenTelemetryState struct {
	tokenMu                   sync.Mutex
	tokenUsageBySession       map[string]agentproto.TokenUsageSnapshot
	speedBySession            map[string]*sessionSpeedTracker
	preCompactTokensBySession map[string]int64
	loose                     []looseThreadUse            // conversations without a session, oldest first
	rolloutHeads              map[string]codexRolloutHead // heads of Codex records, by file
	// usageSinceMs is when Kong began to count what bots use, once read.
	usageSinceMs   int64
	usageSinceRead bool
	turnSpeedMu    sync.Mutex
	turnSpeedByKey map[turnKey]kongproto.Speed
}

type itemStreamState struct {
	itemMetaMu                 sync.Mutex
	itemMetaBySess             map[string]map[string]trackedItemMeta
	pendingCompactToItemBySess map[string]string
	injectedDevItemsBySess     map[string][]json.RawMessage
	awaitingContextRestore     map[string]bool
	steeredMarkers             map[string][]steeredTurnMarker
	answeredInputsBySess       map[string][]agentproto.AnsweredInputRecord
	streamMu                   sync.Mutex
	streamBySession            map[string]*sessionStreamState
	replay                     streamReplayCache
	cmdOutput                  *CommandOutputHub
}

type turnQueueState struct {
	queueMu           sync.Mutex
	queuedBySession   map[string][]agentproto.QueuedTurn
	queuedMetaByID    map[string]agentproto.TurnOptions
	pendingSysEvents  map[string][]pendingSystemEventRecord
	drainingBySession map[string]bool
	// drainMissed has the chats whose next message was asked for while the turn
	// before it was still being started.
	drainMissed map[string]bool
	joined      map[string][]*joinedNotice // what went into a running turn, by chat
	folders     folderWaits
	beforeSend  TurnPromptTransform
	translating translationsAhead
}

type subagentRuntimeState struct {
	subagentMu                sync.RWMutex
	parentThreadByChild       map[string]string
	subagentEntries           map[string]*liveSubagentEntry
	pendingChildTurns         map[string]*pendingChildTurn
	interruptedNativeTurns    map[string]int64
	wokenSubagents            map[string]int64
	subagentBackfillInFlight  map[string]bool
	wakeAttrByTurn            map[string]agentproto.SubagentStateMeta
	pendingWakes              map[string][]pendingSubagentWake
	wakeSeq                   uint64
	disableSubagentParentWake bool
}

type serviceProbeState struct {
	brewLists                       homebrewLists
	toolEnvMu                       sync.Mutex
	toolConfigBySession             map[string]string
	shellProbeMu                    sync.Mutex
	shellProbed                     bool
	shellProbedPath                 string
	binaryAutoCheckStartupDelay     time.Duration
	binaryAutoCheckIntervalOverride time.Duration
	purePATHOnly                    bool
}

type backgroundRecoveryState struct {
	mu     sync.Mutex
	frozen bool
}

type archiveSweepState struct {
	autoArchiveMu        sync.Mutex
	autoArchiveSweepMu   sync.Mutex
	autoArchiveCfg       agentproto.ArchivePolicyConfig
	autoArchiveTimer     *time.Timer
	sidebarSessionGroups map[string]string
	helpers              helperSweepState
}

type worktreeServiceState struct {
	worktreeSetupTracker    *WorktreeSetupTracker
	worktreeLaunchMu        sync.Mutex
	worktreeLaunches        map[string]*worktreeLaunchState
	worktreeHandoffInFlight map[string]bool
	worktreeSetupPTY        SetupScriptPTY
	lentSetups              map[string]*lentSetup
	onWorktreeSetupChanged  func(sessionID string, snap *agentproto.WorktreeSetupSnapshot)
	worktreeTurnDispatcher  func(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) error
	worktreeBranchGenerator WorktreeBranchTextGenFunc
}

type serviceEventCallbacks struct {
	onIndexChanged          func(agentproto.IndexSnapshot)
	onSessionIndexChanged   func(agentproto.Session, uint64) bool
	onSessionArchived       func(sessionID string)
	onSessionEvent          func(agentproto.SessionEvent)
	onTitleEvent            func(agentproto.TitleEvent)
	onBinaryStateChanged    func(agentproto.ProviderBinaryState)
	onProviderStatusChanged func(agentproto.ProviderStatusSnapshot)
	onRateLimitsUpdated     func(kongproto.ProviderAccountLimits)
	onScheduledTasksChanged func(agentproto.ScheduledTaskListResult)
	onBotsChanged           func(agentproto.BotListResult)
	onBotNotice             func(agentproto.BotNotice)
	onBotDeviceCall         func(agentproto.BotDeviceCall)
	onBotScreen             func(agentproto.BotScreen)
	sendBotAlert            func(context.Context, agentproto.BotNotice) (retry bool, err error)
	onFlowNotice            func(agentproto.FlowNotice)
	sendFlowAlert           func(context.Context, agentproto.FlowNotice) (retry bool, err error)
	onDraftChanged          func(agentproto.DraftEvent)
	webhookBaseURLFn        func() string
}

// codexHostState holds host-side persisted configuration, cached model/account metadata,
// rate-limit cache, binary lifecycle state, and mock transport injection for tests.
// Live app-server process, listener, and thread ownership live in internal/agentsvc/codex.
type codexHostState struct {
	bin                     codexBinaryState
	catalog                 codexCatalogState
	limits                  codexRateLimitsState
	mcp                     codexMCPState
	configuredServerVersion string
	transportFactory        CodexMockTransportFactory
}

type codexMCPState struct {
	mu              sync.Mutex
	sharedBySession map[sharedMCPThreadKey]sharedMCPAttachment
	tokenBySession  map[string]sharedMCPToken
}

func newCodexHostState(opts Options, configuredVer string) codexHostState {
	return codexHostState{
		bin: codexBinaryState{
			releaseFeedURL: opts.ReleaseFeedURL,
			onStateChanged: opts.OnBinaryStateChanged,
			dedup:          &binmgr.BroadcastDedup{},
			auto:           &binmgr.AutoCheckScheduler{},
			probeCache:     make(map[string]cachedBinaryProbe),
		},
		catalog: codexCatalogState{
			onStatusChange: opts.OnCodexStatusChanged,
		},
		mcp: codexMCPState{
			sharedBySession: make(map[sharedMCPThreadKey]sharedMCPAttachment),
			tokenBySession:  make(map[string]sharedMCPToken),
		},
		configuredServerVersion: configuredVer,
		transportFactory:        opts.CodexTransportFactory,
	}
}

type codexBinaryState struct {
	releaseFeedURL string
	onStateChanged func(agentproto.ProviderBinaryState)
	mu             sync.Mutex
	cfg            agentproto.ProviderBinaryConfig
	cachedLatest   string
	cachedAsset    *agentproto.ProviderReleaseAsset
	lastCheckedAt  int64
	op             BinaryOpTracker
	dedup          *binmgr.BroadcastDedup
	auto           *binmgr.AutoCheckScheduler
	probeMu        sync.Mutex
	probeCache     map[string]cachedBinaryProbe
}

type codexRateLimitsState struct {
	mu           sync.Mutex
	probed       bool
	data         CodexRateLimitsData
	authFailedAt time.Time
	authError    string
}

func (s *Service) clearAllSharedMCPAttachments() {
	if s == nil {
		return
	}
	s.codex.mcp.mu.Lock()
	s.codex.mcp.sharedBySession = make(map[sharedMCPThreadKey]sharedMCPAttachment)
	s.codex.mcp.tokenBySession = make(map[string]sharedMCPToken)
	s.codex.mcp.mu.Unlock()
}
