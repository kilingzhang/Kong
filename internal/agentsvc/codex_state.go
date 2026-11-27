//go:build !ios && !android

package agentsvc

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/usagesvc"
)

func newCodexRuntimeState(opts Options, configuredVer string, initialProfile CodexProtocolProfile) codexRuntimeState {
	return codexRuntimeState{
		proc: codexProcState{
			configuredServerVersion: configuredVer,
			serverProfile:           initialProfile,
			processFactory:          opts.ProcessFactory,
			loadedThreads:           make(map[string]bool),
			sharedMCPBySession:      make(map[sharedMCPThreadKey]sharedMCPAttachment),
			sessionMCPTokenBySess:   make(map[string]sharedMCPToken),
			devInstrBySession:       make(map[string]codexDevInstrAttachment),
		},
		catalog: codexCatalogState{
			onStatusChange: opts.OnCodexStatusChanged,
		},
		bin: codexBinaryState{
			releaseFeedURL: strings.TrimSpace(opts.ReleaseFeedURL),
			onStateChanged: opts.OnBinaryStateChanged,
			phase:          BinaryPhaseIdle,
			probeCache:     make(map[string]cachedBinaryProbe),
		},
	}
}

// codexRuntimeState groups all Codex-specific process, catalog, binary, and rate-limit
// state previously flattened directly onto Service.
type codexRuntimeState struct {
	proc       codexProcState
	catalog    codexCatalogState
	bin        codexBinaryState
	rateLimits codexRateLimitsState
}

type codexProcState struct {
	mu                      sync.Mutex
	proc                    *appserver.Process
	needsRecycle            bool
	forceRecycle            bool
	childStderr             *stderrTail
	codexPath               string
	configuredServerVersion string
	serverProfile           CodexProtocolProfile
	unsubs                  []func()
	loadedThreads           map[string]bool
	sharedMCPBySession      map[sharedMCPThreadKey]sharedMCPAttachment
	sessionMCPTokenBySess   map[string]sharedMCPToken
	devInstrBySession       map[string]codexDevInstrAttachment
	extraSkillRoots         []string
	extraSkillRootsSet      bool
	processFactory          func(ctx context.Context) (*appserver.Process, string, error)
}

type codexCatalogState struct {
	mu             sync.RWMutex
	modelsLoaded   bool
	cachedModels   []ModelOption
	cachedAccount  AccountStatus
	cachedBinPath  string
	cachedVersion  string
	lastBroadcast  string
	onStatusChange func(DaemonStatus)
}

type codexBinaryState struct {
	releaseFeedURL string
	onStateChanged func(CodexBinaryState)
	mu             sync.Mutex
	cfg            CodexBinaryConfig
	cachedLatest   string
	cachedAsset    *CodexReleaseAsset
	lastCheckedAt  int64
	phase          string
	operationID    string
	targetVersion  string
	downloaded     int64
	totalBytes     int64
	progressLine   string
	errorKind      string
	errorDetail    string
	lastBroadcast  string
	opCancel       context.CancelFunc
	autoTimer      *time.Timer
	probeMu        sync.Mutex
	probeCache     map[string]cachedBinaryProbe
}

type codexRateLimitsState struct {
	mu        sync.Mutex
	probed    bool
	snapshot  *protocol.RateLimitSnapshot
	account   *protocol.ChatgptAccount
	accountID string
	authMode  string
	checked   time.Time
	credits   *usagesvc.ResetCredits
	err       string
}
