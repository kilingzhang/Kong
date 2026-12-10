//go:build !ios && !android

package antigravity

import (
	"kong/internal/agentproto"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/binmgr"
)

func newAntigravityState(opts Options) antigravityState {
	return antigravityState{
		bin: antigravityBinaryState{
			releaseFeedURL:       strings.TrimSpace(opts.ReleaseFeedURL),
			onBinaryStateChanged: opts.OnBinaryStateChanged,
			op:                   agentsvc.BinaryOpTracker{Phase: agentproto.BinaryPhaseIdle},
			dedup:                &binmgr.BroadcastDedup{},
			auto:                 &binmgr.AutoCheckScheduler{},
			leases:               make(map[string]int),
			probes:               binmgr.NewProbeCache(antigravityMaxPersistedProbes),
		},
		auth: antigravityAuthState{
			onStatusChanged: opts.OnStatusChanged,
		},
		rt: antigravityClientRuntime{
			loadedSessions:   make(map[string]agyLoadedSessionMeta),
			activeTurns:      make(map[string]*agyActiveTurnState),
			sessionApprovals: make(map[string]agySessionApprovalMemory),
			connFactory:      opts.ConnFactory,
			mcpProvider:      opts.MCPProvider,
		},
	}
}

// antigravityState groups all Antigravity-specific binary, auth, and ACP runtime state
// previously flattened directly onto Service.
type antigravityState struct {
	bin   antigravityBinaryState
	auth  antigravityAuthState
	rt    antigravityClientRuntime
	quota antigravityQuotaState
}

type antigravityBinaryState struct {
	releaseFeedURL       string
	onBinaryStateChanged func(agentproto.ProviderBinaryState)
	mu                   sync.Mutex
	cfg                  agentproto.ProviderBinaryConfig
	cachedLatest         string
	cachedAsset          *agentproto.AntigravityReleaseAsset
	lastCheckedAt        int64
	op                   agentsvc.BinaryOpTracker
	dedup                *binmgr.BroadcastDedup
	auto                 *binmgr.AutoCheckScheduler
	leases               map[string]int
	probes               *binmgr.ProbeCache
	probeCount           atomic.Int64
}

type antigravityAuthState struct {
	persisted           persistedAntigravityAuth
	state               agentproto.AntigravityAuthState
	signedInMem         bool
	loginFlow           *activeAntigravityLoginFlow
	lastErr             string
	lastStatusBroadcast string
	onStatusChanged     func(agentproto.AntigravityStatus)
}

type antigravityClientRuntime struct {
	spawnMu               sync.Mutex
	mu                    sync.Mutex
	closing               bool
	client                *agyACPClient
	restrictedClient      *agyACPClient
	skipPermsUnsupported  bool
	loadedSessions        map[string]agyLoadedSessionMeta
	wakeupFlushPending    int
	activeTurns           map[string]*agyActiveTurnState
	detachedTools         map[string]map[string]*agyDetachedToolRef
	loadingSessions       map[string]int
	finishing             map[string]chan struct{}
	sessionApprovals      map[string]agySessionApprovalMemory
	cachedModels          []agentproto.ModelOption
	slashCommands         []string
	supportedRuntimeModes map[string][]string
	connFactory           agentproto.AntigravityConnFactory
	mcpProvider           agentproto.AntigravityMCPProvider
	serviceProbe          func(rootPID int) agentsvc.ServiceProbeState
	restartPending        bool
	servicePinRecheck     *time.Timer
}

type agyManagedActiveRecord struct {
	Version string `json:"version"`
}
