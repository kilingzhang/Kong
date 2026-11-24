//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"kong/internal/agentsvc"
	_ "kong/internal/fdlimit"
	"kong/internal/kongnet/mesh"
	"kong/internal/resourcediag"
	"kong/internal/termsvc"
	"kong/internal/usagesvc"
)

const (
	reconnectGracePeriod          = 60 * time.Second
	exitEmptyReconnectGracePeriod = 5 * time.Second
	exitEmptyIdleGracePeriod      = 1500 * time.Millisecond
	exitEmptyStartupGracePeriod   = 10 * time.Second
	exitEmptyReapInterval         = 1 * time.Second
	mobileReconnectGracePeriod    = 5 * time.Minute
	helloTimeout                  = 5 * time.Second
	keepalivePingEvery            = 25 * time.Second
	keepalivePongWait             = 15 * time.Second
)

type exitEmptyTiming struct {
	reapInterval      time.Duration
	cleanEmptyGrace   time.Duration
	abnormalDropGrace time.Duration
	startupGrace      time.Duration
}

func (s *Server) exitEmptyPolicy() exitEmptyTiming {
	p := exitEmptyTiming{
		reapInterval:      exitEmptyReapInterval,
		cleanEmptyGrace:   exitEmptyIdleGracePeriod,
		abnormalDropGrace: exitEmptyReconnectGracePeriod,
		startupGrace:      exitEmptyStartupGracePeriod,
	}
	if s.exitEmptyOverrides.reapInterval > 0 {
		p.reapInterval = s.exitEmptyOverrides.reapInterval
	}
	if s.exitEmptyOverrides.cleanEmptyGrace > 0 {
		p.cleanEmptyGrace = s.exitEmptyOverrides.cleanEmptyGrace
	}
	if s.exitEmptyOverrides.abnormalDropGrace > 0 {
		p.abnormalDropGrace = s.exitEmptyOverrides.abnormalDropGrace
	}
	if s.exitEmptyOverrides.startupGrace > 0 {
		p.startupGrace = s.exitEmptyOverrides.startupGrace
	}
	return p
}

func (s *Server) reconnectGracePeriodFor(cl *clientState) time.Duration {
	if cl != nil && cl.Info != nil {
		switch strings.ToLower(strings.TrimSpace(cl.Info.Platform)) {
		case "ios", "android":
			return mobileReconnectGracePeriod
		}
	}
	if s != nil && s.cfg.ExitEmpty {
		return s.exitEmptyPolicy().abnormalDropGrace
	}
	return reconnectGracePeriod
}

type ctxKeyPrincipal struct{}
type shutdownAfterResponseKey struct{}

func principalFromContext(ctx context.Context) Principal {
	if p, ok := ctx.Value(ctxKeyPrincipal{}).(Principal); ok {
		return p
	}
	return Principal{Kind: "anonymous", Transport: "unknown", Display: "anonymous"}
}

// MethodHandler handles a custom Go RPC method registered on Server.
type MethodHandler func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError)

type goMethodEntry struct {
	description string
	ordered     bool
	handler     MethodHandler
}

type clientState struct {
	RemoteControl  bool
	ID             string
	ReconnectToken string
	Principal      Principal
	Info           *ClientSelfInfo
	Script         *scriptBundle
	ActiveConn     *controlConn
	DisconnectedAt time.Time
}

type orderedWork struct {
	ctx context.Context
	req controlRequest
}

type controlRequest struct {
	RequestMessage
	admittedAt time.Time
}

type controlConn struct {
	ws        *WSConn
	rev       int
	compat    *CompatGraph
	principal Principal
	client    *clientState
	logger    *log.Logger
	features  map[string]bool

	mu              sync.Mutex
	seq             uint64
	chunkSeq        uint64
	backlogBytes    int
	closed          bool
	failureReported bool
	inflight        map[string]struct{}
	outCh           chan []byte
	orderedCh       chan orderedWork
	doneCh          chan struct{}
}

func newControlConn(ws *WSConn, rev int, compat *CompatGraph, p Principal, cl *clientState, features ...string) *controlConn {
	var featMap map[string]bool
	if len(features) > 0 {
		featMap = make(map[string]bool, len(features))
		for _, f := range features {
			if f = strings.TrimSpace(f); f != "" {
				featMap[f] = true
			}
		}
	}
	return &controlConn{
		ws:        ws,
		rev:       rev,
		compat:    compat,
		principal: p,
		client:    cl,
		features:  featMap,
		inflight:  make(map[string]struct{}),
		outCh:     make(chan []byte, 512),
		orderedCh: make(chan orderedWork, 128),
		doneCh:    make(chan struct{}),
	}
}

func (cc *controlConn) supportsFeature(name string) bool {
	return cc != nil && cc.features[name]
}

func (cc *controlConn) enqueueFramesLocked(frames [][]byte) (string, bool) {
	totalBytes := 0
	for _, f := range frames {
		totalBytes += len(f)
	}
	// Allow a single chunked transfer into an empty queue even if its encoded
	// chunks exceed MaxEventBacklog, while still enforcing MaxEventBacklog when
	// frames are already piling up on a stalled consumer.
	allowSingleOversized := len(frames) > 1 && cc.backlogBytes == 0
	if !allowSingleOversized && cc.backlogBytes+totalBytes > MaxEventBacklog {
		return "outbound_backlog_bytes", false
	}
	if len(cc.outCh)+len(frames) > cap(cc.outCh) {
		return "outbound_backlog_frames", false
	}
	for _, f := range frames {
		cc.outCh <- f
	}
	cc.backlogBytes += totalBytes
	return "", true
}

func (cc *controlConn) currentSeq() uint64 {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	return cc.seq
}

func (cc *controlConn) enqueueEvent(evType string, rawPayload json.RawMessage) {
	if cc.compat != nil {
		downgraded, keep := cc.compat.DowngradeEvent(cc.rev, evType, rawPayload)
		if !keep {
			return
		}
		rawPayload = downgraded
	}
	cc.mu.Lock()
	if cc.closed {
		cc.mu.Unlock()
		return
	}
	cc.seq++
	msg := EventMessage{
		Type: "event",
		Seq:  cc.seq,
		Payload: ControlEvent{
			Type:    evType,
			Payload: rawPayload,
		},
	}
	encoded, err := json.Marshal(msg)
	if err != nil {
		cc.mu.Unlock()
		return
	}
	var frames [][]byte
	if len(encoded) > MaxMessageBytes {
		if cc.supportsFeature(FeatureChunkedMessages) && len(encoded) <= MaxChunkedMessageBytes {
			cc.chunkSeq++
			chunkID := fmt.Sprintf("ev-%d", cc.chunkSeq)
			chunked, cErr := encodeChunkedFrames(chunkID, encoded)
			if cErr != nil {
				cc.closed = true
				pending := len(cc.inflight)
				cc.mu.Unlock()
				cc.logConnectionFailure("event_enqueue", "event_too_large", WSCloseMessageTooBig, pending)
				_ = cc.ws.CloseWithStatus(WSCloseMessageTooBig, "event exceeds message limit")
				return
			}
			frames = chunked
		} else {
			cc.closed = true
			pending := len(cc.inflight)
			cc.mu.Unlock()
			cc.logConnectionFailure("event_enqueue", "event_too_large", WSCloseMessageTooBig, pending)
			_ = cc.ws.CloseWithStatus(WSCloseMessageTooBig, "event exceeds message limit")
			return
		}
	} else {
		frames = [][]byte{encoded}
	}
	if reason, ok := cc.enqueueFramesLocked(frames); !ok {
		cc.closed = true
		pending := len(cc.inflight)
		cc.mu.Unlock()
		cc.logConnectionFailure("event_enqueue", reason, WSClosePolicyViolation, pending)
		_ = cc.ws.CloseWithStatus(WSClosePolicyViolation, "event backlog exceeded")
		return
	}
	cc.mu.Unlock()
}

func (s *Server) sendResponse(cc *controlConn, req controlRequest, resp ResponseMessage) {
	encoded, err := json.Marshal(resp)
	if err != nil {
		s.logRequestFailure(cc, req, "response_encode", "invalid_response", ErrCodeInternal, http.StatusInternalServerError)
		return
	}
	var frames [][]byte
	if len(encoded) > MaxMessageBytes {
		if cc.supportsFeature(FeatureChunkedMessages) && len(encoded) <= MaxChunkedMessageBytes {
			cc.mu.Lock()
			cc.chunkSeq++
			chunkID := fmt.Sprintf("resp-%d", cc.chunkSeq)
			cc.mu.Unlock()
			chunked, cErr := encodeChunkedFrames(chunkID, encoded)
			if cErr == nil {
				frames = chunked
			}
		}
		if frames == nil {
			s.logRequestFailure(cc, req, "response_encode", "response_too_large", ErrCodeTooLarge, http.StatusRequestEntityTooLarge)
			resp = ResponseMessage{
				Type:  "response",
				ID:    resp.ID,
				Seq:   resp.Seq,
				Error: NewAPIError(ErrCodeTooLarge, 413, "response exceeds max_message_bytes"),
			}
			encoded, _ = json.Marshal(resp)
			frames = [][]byte{encoded}
		}
	} else {
		frames = [][]byte{encoded}
	}
	cc.mu.Lock()
	if cc.closed {
		cc.mu.Unlock()
		return
	}
	if reason, ok := cc.enqueueFramesLocked(frames); !ok {
		cc.closed = true
		cc.mu.Unlock()
		s.logRequestFailure(cc, req, "response_enqueue", reason, ErrCodeClientUnavailable, 0)
		_ = cc.ws.CloseWithStatus(WSClosePolicyViolation, "event backlog exceeded")
		return
	}
	cc.mu.Unlock()
}

// Server is the persistent, business-agnostic Kong control & extension daemon.
type Server struct {
	resources            *resourcediag.Recorder
	protection           *hostResourceProtection
	managementMu         sync.Mutex
	settings             ServerSettings
	network              NetworkStatus
	tailnet              tailnetBackend
	direct               *directListenerService
	p2p                  *p2pListenerService
	relay                *relayClientManager
	liveActivity         *liveActivityPusher
	mdns                 *mdnsResponder
	pairing              *pairingService
	remoteHost           *RemoteHostManager
	extMgr               *ExtensionManager
	overlays             *OverlayStore
	commandResults       map[string]CommandResult
	cfg                  Config
	hostID               string
	instanceID           string
	responsiblePath      string
	startedAt            time.Time
	logger               *log.Logger
	compat               *CompatGraph
	hosts                *hostStore
	tickets              *dataTicketStore
	meshBackend          meshRegistrarBackend
	meshRegistrar        *meshRegistrar
	meshRoster           *mesh.RosterStore
	lanDiscovery         *mesh.LANDiscovery
	meshSecretMu         sync.Mutex
	icloudExchangeWindow time.Time
	icloudExchangeCount  int

	mu                sync.Mutex
	configGen         uint64
	stateRev          uint64
	stateData         map[string]any
	stateUpdatedAt    time.Time
	goMethods         map[string]goMethodEntry
	jsPlugins         map[string]*MoeJSPlugin // pluginName -> plugin
	pluginDiags       []ScriptDiagnostic
	scriptDiags       []ScriptDiagnostic
	serverScript      *scriptBundle
	listeners         []ListenerInfo
	clients           map[string]*clientState
	tokens            map[string]string // reconnectToken -> clientID
	pendingPerforms   map[string]pendingPerformEntry
	lastWireIndex     agentsvc.IndexSnapshot
	lastWireMaxRev    uint64
	hasLastWireIndex  bool
	agent             *agentsvc.Service
	sched             *SchedulingRuntime
	usage             *usagesvc.Service
	terms             *termsvc.Service
	agentSubMu        sync.RWMutex
	agentSubs         map[string]map[*controlConn]struct{}
	connSubs          map[*controlConn]map[string]struct{}
	swarmDeltaMu      sync.Mutex
	swarmDeltaDigests map[string][32]byte
	devicePrefsMu     sync.Mutex
	devicePrefsLoaded bool
	devicePrefs       DevicePreferencesDocument
	creation            creationRuntime
	stopping            bool
	shutdownCh          chan struct{}
	stopOnce            sync.Once
	sawClient           bool
	emptySince          time.Time
	listenStartedAt     time.Time
	exitEmptyOverrides  exitEmptyTiming

	ryugiUpdateRequests chan struct{}
	ryugiUpdateContext  context.Context
	ryugiUpdateCancel   context.CancelFunc
}

func NewServer(cfg Config, logger *log.Logger) (*Server, error) {
	resolved, err := ResolveConfig(cfg)
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = log.New(os.Stderr, "", log.LstdFlags)
	}
	exePath, _ := os.Executable()
	hostID, err := loadOrCreateHostID(resolved.StateDir)
	if err != nil {
		return nil, err
	}

	s := &Server{
		cfg:             resolved,
		hostID:          hostID,
		instanceID:      randomHex(16),
		responsiblePath: exePath,
		startedAt:       time.Now().UTC(),
		logger:          logger,
		compat:          defaultCompatGraph,
		hosts:           newHostStore(resolved.StateDir),
		tickets:         newDataTicketStore(),
		configGen:       1,
		stateRev:        1,
		stateData:       make(map[string]any),
		stateUpdatedAt:  time.Now().UTC(),
		goMethods:       make(map[string]goMethodEntry),
		jsPlugins:       make(map[string]*MoeJSPlugin),
		clients:         make(map[string]*clientState),
		tokens:          make(map[string]string),
		pendingPerforms: make(map[string]pendingPerformEntry),
		agentSubs:       make(map[string]map[*controlConn]struct{}),
		connSubs:        make(map[*controlConn]map[string]struct{}),
		shutdownCh:      make(chan struct{}),
	}
	if rs, rErr := mesh.NewRosterStore(filepath.Join(resolved.StateDir, "mesh-roster.json")); rErr == nil {
		s.meshRoster = rs
	}
	if err := s.loadPersistentState(); err != nil {
		return nil, err
	}
	if err := s.loadServerSettings(); err != nil {
		return nil, err
	}
	s.resources = resourcediag.New(resolved.StateDir, s.localResourceUIPIDs, func(err error) {
		logger.Printf("resource diagnostics: %v", err)
	})
	if err := s.configureResourceProtection(); err != nil {
		return nil, fmt.Errorf("resource protection configuration: %w", err)
	}
	var markers *resourcediag.SessionMarkers
	if s.protection != nil {
		markers = s.protection.markers
	}
	var recordResource func(resourcediag.Event)
	if s.resources != nil {
		recordResource = s.resources.Record
	}
	agentSvc, err := agentsvc.New(agentsvc.Options{
		ResourceEvent:          recordResource,
		ResourceMarkers:        markers,
		ResourceToolHelper:     exePath,
		StateDir:               resolved.StateDir,
		ServerSocketPath:       resolved.SocketPath,
		ServerEndpoint:         resolved.Endpoint,
		Version:                Version,
		ProcessFactory:         resolved.CodexProcessFactory,
		AntigravityConnFactory: resolved.AntigravityConnFactory,
		ClaudeProbeFunc:        resolved.ClaudeProbe,
		OnIndexChanged: func(snap agentsvc.IndexSnapshot) {
			wireSnap := agentsvc.ProjectIndexForWire(snap)
			s.mu.Lock()
			s.broadcastAgentIndexLocked(wireSnap)
			s.mu.Unlock()
			if s.liveActivity != nil {
				s.liveActivity.NotifyIndex(wireSnap)
			}
		},
		OnSessionArchived: func(sessionID string) {
			s.dropSessionSubscribers(sessionID)
			if s.terms != nil {
				s.terms.CloseByAgentSession(sessionID)
			}
		},
		OnSessionEvent: func(ev agentsvc.SessionEvent) {
			s.emitAgentSessionEvent(ev)
			s.handleAgentSessionEventForCreation(ev)
			if s.liveActivity != nil {
				s.liveActivity.NotifySessionEvent(ev)
			}
		},
		OnTitleEvent: func(ev agentsvc.TitleEvent) {
			s.mu.Lock()
			s.broadcastAllLocked("agent_title_event", ev)
			s.mu.Unlock()
		},
		// Field diagnostics land in the server log, which the app's diagnostics
		// bundle already ships. Records carry ids, kinds, counts, and statuses
		// only, never message text.
		Diag: s.logDiagnostic,
		OnBinaryStateChanged: func(st agentsvc.CodexBinaryState) {
			s.mu.Lock()
			s.broadcastAllLocked("codex_binary_changed", st)
			s.mu.Unlock()
		},
		OnCodexStatusChanged: func(st agentsvc.DaemonStatus) {
			s.mu.Lock()
			s.broadcastAllLocked("codex_status_changed", st)
			s.mu.Unlock()
		},
		OnAntigravityBinaryStateChanged: func(st agentsvc.CodexBinaryState) {
			s.mu.Lock()
			s.broadcastAllLocked("antigravity_binary_changed", st)
			s.mu.Unlock()
		},
		OnAntigravityStatusChanged: func(st agentsvc.AntigravityStatus) {
			s.mu.Lock()
			s.broadcastAllLocked("antigravity_status_changed", st)
			s.mu.Unlock()
		},
		OnClaudeStatusChanged: func(st agentsvc.ClaudeStatus) {
			s.mu.Lock()
			s.broadcastAllLocked("claude_status_changed", st)
			s.mu.Unlock()
		},
		OnExternalCLIBinaryStateChanged: func(st agentsvc.CodexBinaryState) {
			s.mu.Lock()
			s.broadcastAllLocked("external_cli_changed", st)
			s.mu.Unlock()
		},
		OnKongCLIStateChanged: func(st agentsvc.KongCLICommandState) {
			s.mu.Lock()
			s.broadcastAllLocked("kong_cli_changed", st)
			s.mu.Unlock()
		},
		OnRateLimitsUpdated: func(lim usagesvc.ProviderAccountLimits) {
			s.mu.Lock()
			s.broadcastAllLocked("account_rate_limits_updated", lim)
			s.mu.Unlock()
		},
		OnScheduledTasksChanged: func(res agentsvc.ScheduledTaskListResult) {
			s.mu.Lock()
			s.broadcastAllLocked("agent_scheduled_tasks_changed", res)
			s.mu.Unlock()
		},
		WebhookBaseURLFunc: s.scheduledTaskWebhookBaseURL,
	})
	if err != nil {
		return nil, err
	}
	s.agent = agentSvc
	s.lastWireIndex = agentsvc.ProjectIndexForWire(agentSvc.Index())
	s.lastWireMaxRev = s.lastWireIndex.Revision
	s.hasLastWireIndex = true
	schedRuntime, err := AttachSchedulingRuntime(agentSvc, SchedulingRuntimeOptions{
		KongExecutable: exePath,
		Drivers:        resolved.AgentDrivers,
		Worktrees:      resolved.WorktreeManager,
		DisableMCPHTTP: resolved.DisableMCPHTTP,
		RemoteDialer:   s.dialRemoteAgentHost,
	})
	if err != nil {
		_ = agentSvc.Close()
		return nil, err
	}
	s.sched = schedRuntime
	usageSvc, err := usagesvc.New(usagesvc.Options{
		StateDir:             resolved.StateDir,
		HostID:               hostID,
		AllowNetworkFetch:    resolved.CodexProcessFactory == nil,
		ClaudeBinaryResolver: agentSvc.ResolveClaudeBinaryPath,
		ClaudeConfigDirs:     agentSvc.ClaudeConfigDirs,
		GrokBinaryResolver: func(ctx context.Context) string {
			return agentSvc.ResolveExternalCLIBinaryPath(ctx, agentsvc.EngineGrok)
		},
		ServiceTierResolver: func(sessionID, turnID, model string) usagesvc.Speed {
			return agentSvc.ResolveTurnSpeed(sessionID, turnID, model)
		},
		LimitsProvider: func(ctx context.Context, refresh bool) []usagesvc.ProviderAccountLimits {
			list := []usagesvc.ProviderAccountLimits{agentSvc.UsageLimits(ctx, refresh)}
			if claudeLims := agentSvc.ClaudeUsageLimitsSnapshots(); len(claudeLims) > 0 {
				list = append(list, claudeLims...)
			}
			return list
		},
		CodexRedeemFunc: func(ctx context.Context, requestID string) (string, error) {
			return agentSvc.ConsumeResetCredit(ctx, requestID)
		},
	})
	if err != nil {
		return nil, err
	}
	s.usage = usageSvc
	s.terms = termsvc.NewServiceWithResourceEvents(
		func(list []termsvc.SessionInfo) {
			s.mu.Lock()
			s.broadcastAllLocked("terminal_index_changed", map[string]any{"terminals": list})
			s.mu.Unlock()
		},
		func(ev termsvc.Event) {
			s.mu.Lock()
			s.broadcastAllLocked("terminal_event", ev)
			s.mu.Unlock()
		},
		recordResource,
	)
	if s.protection != nil {
		s.terms.ConfigureToolLaunch(s.resourceTerminalCommand, s.resources.RecordToolLimitExit)
	}
	s.registerResourceProtectionMethods()
	s.registerTerminalMethods()
	s.wireWorktreeRuntime()
	s.registerWorktreeMethods()
	s.registerHostMethods()
	s.registerFSMethods()
	s.registerSSHMethods()
	s.registerP2PMethods()
	s.registerDevicePrefsMethods()
	s.liveActivity = newLiveActivityPusher(s)
	s.registerLiveActivityMethods()
	s.network.State = "disabled"
	directSvc, tlsFP, err := newDirectListenerService(s)
	if err != nil {
		return nil, err
	}
	s.direct = directSvc
	s.p2p = newP2PListenerService(s, directSvc.cert, tlsFP)
	s.relay = newRelayClientManager(s)
	s.network.TLSFingerprint = tlsFP
	s.tailnet = newTailnetService(s)
	s.pairing = newPairingService(s.cfg.ServerDir())
	remoteHostEnv := RemoteHostEnvironment{}
	if resolved.RemoteHostEnv != nil {
		remoteHostEnv = *resolved.RemoteHostEnv
	}
	if remoteHostEnv.Backend == nil {
		remoteHostEnv.Backend = remoteHostBackendFor(resolved)
	}
	if resolved.LocalUIVerifier == nil {
		resolved.LocalUIVerifier = newRemoteHostLocalUIVerifier(remoteHostEnv.Backend)
	}
	if remoteHostEnv.Permissions == nil {
		remoteHostEnv.Permissions = remoteHostDefaultPermissions()
	}
	if remoteHostEnv.Indicator == nil {
		remoteHostEnv.Indicator = remoteHostDefaultIndicator(resolved.ServerUI)
	}
	remoteHostMgr, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir:        resolved.StateDir,
		ServerDir:       resolved.ServerDir(),
		ServerUI:        resolved.ServerUI,
		Env:             remoteHostEnv,
		Logger:          logger,
		LocalUIVerifier: resolved.LocalUIVerifier,
		DeviceLookup:    s.pairing.pairedCredentialByID,
	})
	if err != nil {
		return nil, err
	}
	s.remoteHost = remoteHostMgr
	s.registerRemoteHostMethods()
	extMgr, err := NewExtensionManager(ExtensionManagerOptions{
		Config: resolved,
		Logger: logger,
		Agent:  agentSvc,
		MergedPathFunc: func() string {
			return agentSvc.MergedRuntimePath(context.Background())
		},
		OnSkillsChanged: func() {
			agentSvc.InvalidateAllExtensionCaches()
		},
		OnChanged: func() {
			if s.extMgr == nil {
				return
			}
			snap := s.extMgr.CatalogSnapshot(context.Background())
			s.mu.Lock()
			snap.Plugins = s.listPluginsLocked()
			s.broadcastAllLocked("extensions_changed", snap)
			s.mu.Unlock()
		},
	})
	if err != nil {
		_ = agentSvc.Close()
		return nil, err
	}
	s.extMgr = extMgr
	if overlayStore, oErr := NewOverlayStore(filepath.Join(resolved.ExtensionsDataDir(), "overlays"), defaultOverlayMaxEntries); oErr == nil {
		s.overlays = overlayStore
	} else {
		logger.Printf("warning: failed to initialize overlay store: %v", oErr)
	}
	s.ryugiUpdateRequests = make(chan struct{}, 1)
	s.ryugiUpdateContext, s.ryugiUpdateCancel = context.WithCancel(context.Background())
	agentSvc.SetExtensionBridge(extMgr)
	s.registerExtensionMethods()
	s.commandResults = make(map[string]CommandResult)
	s.reloadPluginsAndConfigLocked()
	return s, nil
}

// RegisterMethod registers a native Go RPC method directly on the server.
func (s *Server) RegisterMethod(name, description string, ordered bool, handler MethodHandler) {
	s.mu.Lock()
	s.goMethods[name] = goMethodEntry{
		description: description,
		ordered:     ordered,
		handler:     handler,
	}
	s.mu.Unlock()
}

// RegisterJSPlugin compiles and registers a sandboxed moejs JS/TS plugin from source code.
func (s *Server) RegisterJSPlugin(name, source string) (PluginInfo, error) {
	var pluginName string
	p, err := NewMoeJSPlugin(name, source, "", nil, func(ev string, payload any) {
		s.mu.Lock()
		s.broadcastAllLocked("plugin_event", map[string]any{
			"plugin": pluginName,
			"event":  ev,
			"data":   payload,
		})
		s.mu.Unlock()
	}, s.logger)
	if err != nil {
		return PluginInfo{}, err
	}
	pluginName = p.Info().Name
	s.mu.Lock()
	s.jsPlugins[pluginName] = p
	info := p.Info()
	s.broadcastAllLocked("plugin_changed", info)
	s.mu.Unlock()
	return info, nil
}

func (s *Server) reloadPluginsAndConfigLocked() {
	_ = os.MkdirAll(s.cfg.PluginsDir(), 0700)
	filePlugins, pDiags := LoadMoeJSPluginsDir(s.cfg.PluginsDir(), func(pluginName string) func(string, any) {
		return func(ev string, payload any) {
			s.mu.Lock()
			s.broadcastAllLocked("plugin_event", map[string]any{
				"plugin": pluginName,
				"event":  ev,
				"data":   payload,
			})
			s.mu.Unlock()
		}
	}, s.logger)

	for name, p := range s.jsPlugins {
		if p.Info().SourcePath != "" {
			delete(s.jsPlugins, name)
		}
	}
	for _, p := range filePlugins {
		s.jsPlugins[p.Info().Name] = p
	}
	s.pluginDiags = pDiags

	srvScript, sDiags := LoadServerConfigScript(s.cfg.StateDir, s.internalScriptCall, s.logger)
	s.serverScript = srvScript
	s.scriptDiags = sDiags
}

func (s *Server) listPluginsLocked() []PluginInfo {
	out := make([]PluginInfo, 0, len(s.jsPlugins)+1)
	if len(s.goMethods) > 0 {
		methods := make(map[string]string, len(s.goMethods))
		for k, v := range s.goMethods {
			methods[k] = v.description
		}
		out = append(out, PluginInfo{
			Name:        "go.host",
			Runtime:     "go",
			Description: "Native Go methods registered on the server",
			Methods:     methods,
		})
	}
	for _, p := range s.jsPlugins {
		out = append(out, p.Info())
	}
	if s.extMgr != nil {
		out = append(out, s.extMgr.ListAsPluginInfos()...)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Runtime != out[j].Runtime {
			return out[i].Runtime < out[j].Runtime
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (s *Server) internalScriptCall(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	uid := os.Getuid()
	gid := os.Getgid()
	pid := os.Getpid()
	sysPrincipal := Principal{
		Kind:      "peer",
		Transport: "internal",
		Display:   "server-script",
		UID:       &uid,
		GID:       &gid,
		PID:       &pid,
	}
	return s.dispatchMethod(ctx, nil, sysPrincipal, method, payload)
}

// validateSocketOwnership keeps a daemon from binding or unlinking a socket
// that belongs to another state directory. Every legitimate local daemon
// listens inside its own state dir (or on the short /tmp fallback derived from
// it), so anything else means the discovery env vars resolved to a stranger's
// endpoint, which is exactly how a test once hijacked the daily server.
func (s *Server) validateSocketOwnership() error {
	sock := filepath.Clean(strings.TrimSpace(s.cfg.SocketPath))
	dir := filepath.Clean(strings.TrimSpace(s.cfg.StateDir))
	if dir == "." || dir == "" {
		return nil // embedded runs without a state dir cannot be checked
	}
	if sameStateDir(filepath.Dir(sock), dir) {
		return nil
	}
	short := filepath.Join(os.TempDir(), "kong-"+sha256Hex(dir)[:16]+".sock")
	if sock == short {
		return nil
	}
	return fmt.Errorf("refusing to listen on %s: %w (state dir %q)", sock, ErrForeignServer, dir)
}

func (s *Server) Run(ctx context.Context) error {
	if err := s.validateSocketOwnership(); err != nil {
		return err
	}
	if err := os.MkdirAll(s.cfg.ServerDir(), 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.cfg.SocketPath), 0700); err != nil {
		return err
	}
	if _, err := os.Lstat(s.cfg.SocketPath); err == nil {
		probeCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
		_, probeErr := ProbeStatus(probeCtx, s.cfg.SocketPath)
		cancel()
		if probeErr == nil {
			return fmt.Errorf("server already running at %s", s.cfg.SocketPath)
		}
		_ = os.Remove(s.cfg.SocketPath)
	}

	unixLn, err := net.Listen("unix", s.cfg.SocketPath)
	if err != nil {
		return fmt.Errorf("listen %s: %w", s.cfg.SocketPath, err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(s.cfg.SocketPath, 0600)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/control", s.handleControlWS)
	mux.HandleFunc("/api/data", s.handleDataWS)
	mux.HandleFunc("/api/host/stream", s.handleHostStream)
	mux.HandleFunc("/api/status", s.handleHTTPStatus)
	mux.HandleFunc("/api/help", s.handleHTTPHelp)
	mux.HandleFunc("/llms.txt", s.handleHTTPLLMsTxt)
	mux.HandleFunc("/api/pair/exchange", s.handlePairExchange)
	mux.HandleFunc("/api/icloud/exchange", s.handleICloudExchange)
	mux.HandleFunc("/api/fs/upload", s.handleFSUploadBinary)
	mux.HandleFunc("/api/fs/download", s.handleFSDownloadBinary)
	mux.HandleFunc("/api/fs/image", s.handleFSImagePreview)
	mux.HandleFunc("/api/hooks/", s.handleScheduledTaskWebhook)
	mux.HandleFunc("/ext/", s.handleExtHTTP)
	mux.HandleFunc("/", http.NotFound)
	s.registerManagementRoutes(mux)
	wrappedMux := s.withBearerUpgrade(mux)

	type boundListener struct {
		ln          net.Listener
		connKind    string
		handler     http.Handler
		cleanupPath string
	}
	bound := []boundListener{{
		ln:       unixLn,
		connKind: "unix",
		handler:  wrappedMux,
	}}
	closeBound := func() {
		for _, b := range bound {
			_ = b.ln.Close()
			if b.cleanupPath != "" {
				_ = os.Remove(b.cleanupPath)
			}
		}
	}

	s.mu.Lock()
	s.listeners = []ListenerInfo{{
		Endpoint:  s.cfg.Endpoint,
		Addresses: []string{s.cfg.SocketPath},
		Transport: "unix",
		Admission: AdmissionPeerCredentials,
		Primary:   true,
	}}
	for _, rawExtra := range s.cfg.ExtraListeners {
		extra := strings.TrimSpace(rawExtra)
		if extra == "" {
			continue
		}
		switch {
		case strings.HasPrefix(extra, "tailnet-serve://"):
			sockPath, pErr := parseExtraUnixPath(strings.TrimPrefix(extra, "tailnet-serve://"))
			if pErr != nil {
				s.mu.Unlock()
				closeBound()
				return fmt.Errorf("extra-listen %s: %w", extra, pErr)
			}
			uLn, lErr := listenPrivateUnixSocket(sockPath)
			if lErr != nil {
				s.mu.Unlock()
				closeBound()
				return fmt.Errorf("extra-listen %s: %w", extra, lErr)
			}
			bound = append(bound, boundListener{
				ln:          uLn,
				connKind:    "unix",
				cleanupPath: sockPath,
				handler: s.remoteServeHandler(func(r *http.Request) (Principal, error) {
					return AuthorizeTailnetServeUnix(r.Context(), s, r, principalFromContext(r.Context()))
				}),
			})
			s.listeners = append(s.listeners, ListenerInfo{
				Endpoint:  "tailnet-serve://unix" + sockPath,
				Addresses: []string{sockPath},
				Transport: "tailnet-serve",
				Admission: AdmissionTailscaleOwner,
			})

		case strings.HasPrefix(extra, "tailnet://"):
			addr := strings.TrimPrefix(extra, "tailnet://")
			tLn, lErr := net.Listen("tcp", addr)
			if lErr != nil {
				s.mu.Unlock()
				closeBound()
				return fmt.Errorf("extra-listen %s: %w", extra, lErr)
			}
			bound = append(bound, boundListener{
				ln:       tLn,
				connKind: "tcp",
				handler: s.remoteServeHandler(func(r *http.Request) (Principal, error) {
					return AuthorizeHostTailscaledTCP(r.Context(), s, r.RemoteAddr)
				}),
			})
			s.listeners = append(s.listeners, ListenerInfo{
				Endpoint:  "tailnet://" + tLn.Addr().String(),
				Addresses: []string{tLn.Addr().String()},
				Transport: "tailnet",
				Admission: AdmissionTailscaleOwner,
			})

		case strings.HasPrefix(extra, "login-server://"):
			rest := strings.TrimPrefix(extra, "login-server://")
			if strings.HasPrefix(rest, "unix/") || strings.HasPrefix(rest, "/") {
				sockPath, pErr := parseExtraUnixPath(rest)
				if pErr != nil {
					s.mu.Unlock()
					closeBound()
					return fmt.Errorf("extra-listen %s: %w", extra, pErr)
				}
				uLn, lErr := listenPrivateUnixSocket(sockPath)
				if lErr != nil {
					s.mu.Unlock()
					closeBound()
					return fmt.Errorf("extra-listen %s: %w", extra, lErr)
				}
				bound = append(bound, boundListener{
					ln:          uLn,
					connKind:    "unix",
					cleanupPath: sockPath,
					handler: s.remoteServeHandler(func(r *http.Request) (Principal, error) {
						return VerifyLoginServerRequest(r, principalFromContext(r.Context()), "login-server-unix", s.loginServerSecret(), time.Now())
					}),
				})
				s.listeners = append(s.listeners, ListenerInfo{
					Endpoint:  "login-server://unix" + sockPath,
					Addresses: []string{sockPath},
					Transport: "login-server",
					Admission: AdmissionLoginServer,
				})
			} else {
				addr := strings.TrimPrefix(rest, "tcp://")
				tLn, lErr := net.Listen("tcp", addr)
				if lErr != nil {
					s.mu.Unlock()
					closeBound()
					return fmt.Errorf("extra-listen %s: %w", extra, lErr)
				}
				bound = append(bound, boundListener{
					ln:       tLn,
					connKind: "tcp",
					handler: s.remoteServeHandler(func(r *http.Request) (Principal, error) {
						return VerifyLoginServerRequest(r, principalFromContext(r.Context()), "login-server-tcp", s.loginServerSecret(), time.Now())
					}),
				})
				s.listeners = append(s.listeners, ListenerInfo{
					Endpoint:  "login-server://" + tLn.Addr().String(),
					Addresses: []string{tLn.Addr().String()},
					Transport: "login-server",
					Admission: AdmissionLoginServer,
				})
			}

		default:
			addr := strings.TrimPrefix(extra, "tcp://")
			tLn, lErr := net.Listen("tcp", addr)
			if lErr != nil {
				s.mu.Unlock()
				closeBound()
				return fmt.Errorf("extra-listen %s: %w", extra, lErr)
			}
			bound = append(bound, boundListener{
				ln:       tLn,
				connKind: "tcp",
				handler:  wrappedMux,
			})
			adm := "none"
			if s.cfg.AllowAnonymous {
				adm = AdmissionAnonymous
			}
			s.listeners = append(s.listeners, ListenerInfo{
				Endpoint:  "tcp://" + tLn.Addr().String(),
				Addresses: []string{tLn.Addr().String()},
				Transport: "tcp",
				Admission: adm,
			})
		}
	}
	s.mu.Unlock()

	rec := RuntimeRecord{
		Endpoint:   s.cfg.Endpoint,
		PID:        os.Getpid(),
		InstanceID: s.instanceID,
		Version:    Version,
		StartedAt:  s.startedAt.Format(time.RFC3339),
	}
	if recBytes, err := json.Marshal(rec); err == nil {
		_ = writeFileAtomic(s.cfg.RuntimePath(), append(recBytes, '\n'), 0600)
	}

	defer s.direct.Close()
	defer s.relay.Close()
	defer s.p2p.Close()
	defer s.closeMDNS()
	defer s.stopLANDiscovery()
	defer s.tailnet.Close()
	s.reconcileDirectAndAddresses()
	s.startLANDiscovery(ctx)
	if s.settings.TailscaleEnabled && s.settings.TailscaleMode != "off" {
		v := s.settings
		go func() {
			s.managementMu.Lock()
			defer s.managementMu.Unlock()
			if err := s.tailnet.Apply(ctx, v); err != nil {
				s.setNetworkError(err)
			}
			s.reconcileDirectAndAddresses()
		}()
	}

	serveErr := make(chan error, len(bound)+2)
	stopResourceProtection := s.startResourceProtection(ctx)
	var httpServers []*http.Server
	for _, b := range bound {
		connKind := b.connKind
		srv := &http.Server{
			Handler:           b.handler,
			ReadHeaderTimeout: 10 * time.Second,
			ConnContext: func(baseCtx context.Context, c net.Conn) context.Context {
				return context.WithValue(baseCtx, ctxKeyPrincipal{}, identifyConn(c, connKind))
			},
		}
		httpServers = append(httpServers, srv)
		go func(hs *http.Server, l net.Listener) {
			if err := hs.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
				serveErr <- err
			}
		}(srv, b.ln)
	}

	s.signalReady()
	s.startMeshRegistrar(ctx)
	ryugiUpdateDone := make(chan struct{})
	go func() {
		defer close(ryugiUpdateDone)
		s.runRyugiUpdates(s.ryugiUpdateContext)
	}()
	s.logger.Printf("kong server listening endpoint=%s pid=%d instance_id=%s",
		s.cfg.Endpoint, os.Getpid(), s.instanceID)

	s.mu.Lock()
	s.listenStartedAt = time.Now()
	s.mu.Unlock()
	reapInterval := 10 * time.Second
	if s.cfg.ExitEmpty {
		reapInterval = s.exitEmptyPolicy().reapInterval
	}
	reapTicker := time.NewTicker(reapInterval)
	defer reapTicker.Stop()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	var exitErr error
	for done := false; !done; {
		select {
		case <-ctx.Done():
			done = true
		case <-sigCh:
			done = true
		case <-s.shutdownCh:
			done = true
		case err := <-serveErr:
			exitErr = err
			done = true
		case <-reapTicker.C:
			s.reapExpired()
		}
	}

	s.ryugiUpdateCancel()
	<-ryugiUpdateDone
	s.closeAllConnections()
	s.stopMeshRegistrar()
	s.shutdownCreation()
	if s.terms != nil {
		_ = s.terms.Close()
	}
	stopResourceProtection()
	if s.agent != nil {
		_ = s.agent.Close()
	}
	if s.protection != nil {
		s.protection.markers.Close()
	}
	if s.remoteHost != nil {
		s.remoteHost.Close()
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	for _, hs := range httpServers {
		_ = hs.Shutdown(shutCtx)
	}
	cancel()
	for _, b := range bound {
		if b.cleanupPath != "" {
			_ = os.Remove(b.cleanupPath)
		}
	}
	s.cleanupRuntimeFiles()
	return exitErr
}

func (s *Server) loginServerSecret() string {
	if sec := strings.TrimSpace(s.cfg.LoginServerSecret); sec != "" {
		return sec
	}
	return strings.TrimSpace(os.Getenv(EnvLoginServerSecret))
}

func parseExtraUnixPath(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "unix/") {
		s = "/" + strings.TrimLeft(strings.TrimPrefix(s, "unix/"), "/")
	}
	if !strings.HasPrefix(s, "/") && !filepath.IsAbs(s) {
		return "", fmt.Errorf("unix listener path must be absolute: %q", raw)
	}
	return filepath.Clean(s), nil
}

func listenPrivateUnixSocket(sockPath string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(sockPath), 0700); err != nil {
		return nil, err
	}
	if st, err := os.Lstat(sockPath); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("refusing to overwrite non-socket file %s", sockPath)
		}
		_ = os.Remove(sockPath)
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(sockPath, 0600); err != nil {
			_ = ln.Close()
			_ = os.Remove(sockPath)
			return nil, err
		}
	}
	return ln, nil
}

func (s *Server) withBearerUpgrade(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := principalFromContext(r.Context())
		if p.Kind == "anonymous" && s.pairing != nil {
			if tok, fromCookie := extractBearerOrSessionCookie(r); tok != "" {
				if !fromCookie || r.Method == http.MethodGet || r.Method == http.MethodHead || checkWebSocketOrigin(r, s.cfg.WebSocketOriginPatterns) {
					if cred, ok := s.pairing.authenticateInfo(tok); ok {
						disp := cred.Label
						if disp == "" {
							disp = "paired:" + cred.ID[:8]
						}
						p = Principal{
							Kind:           "paired_bearer",
							Admission:      AdmissionPairedBearer,
							Transport:      p.Transport,
							Path:           p.Path,
							Display:        disp,
							RemoteAddr:     r.RemoteAddr,
							PairedClientID: cred.ID,
						}
						ctx := context.WithValue(r.Context(), ctxKeyPrincipal{}, p)
						ctx = context.WithValue(ctx, principalKey{}, cred.ID)
						r = r.WithContext(ctx)
					}
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) triggerShutdown() {
	s.stopOnce.Do(func() {
		if s.ryugiUpdateCancel != nil {
			s.ryugiUpdateCancel()
		}
		if s.liveActivity != nil {
			s.liveActivity.Close()
		}
		if s.extMgr != nil {
			shCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			s.extMgr.ShutdownAll(shCtx)
			cancel()
		}
		close(s.shutdownCh)
	})
}

// Shutdown asks the server to stop and unwind. It is safe to call more than
// once and from any goroutine.
func (s *Server) Shutdown() {
	s.triggerShutdown()
}

func (s *Server) closeAllConnections() {
	s.mu.Lock()
	s.stopping = true
	var conns []*controlConn
	for _, cl := range s.clients {
		if cl.ActiveConn != nil {
			cl.ActiveConn.enqueueEvent("server_stopping", json.RawMessage(`{}`))
			conns = append(conns, cl.ActiveConn)
		}
	}
	s.mu.Unlock()

	flushCtx, flushCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer flushCancel()
	for _, cc := range conns {
		cc.flushOutgoing(flushCtx)
	}
	for _, cc := range conns {
		_ = cc.ws.CloseWithStatus(WSCloseGoingAway, "server shutting down")
	}
}

func (s *Server) cleanupRuntimeFiles() {
	if rec, err := ReadRuntimeRecord(s.cfg.RuntimePath()); err == nil && rec.InstanceID == s.instanceID {
		_ = os.Remove(s.cfg.RuntimePath())
		_ = os.Remove(s.cfg.SocketPath)
	}
}

func (s *Server) signalReady() {
	readyPath := strings.TrimSpace(os.Getenv(EnvReadyPath))
	if readyPath == "" {
		return
	}
	if f, err := os.OpenFile(readyPath, os.O_WRONLY, 0); err == nil {
		_, _ = f.WriteString("ready\n")
		_ = f.Close()
	}
}

func (s *Server) checkAdmission(p Principal) bool {
	if p.Transport == "internal" {
		return true
	}
	switch p.Kind {
	case "peer":
		return p.UID != nil && *p.UID == os.Getuid()
	case "tailscale_owner":
		return true
	case "tailscale_identified":
		s.mu.Lock()
		serverTagged := len(s.network.Tags) > 0 || strings.TrimSpace(s.settings.AdvertiseTags) != ""
		allowMembers := s.settings.AllowTailnetMembers && (!s.settings.RestrictAccount || serverTagged)
		s.mu.Unlock()
		return allowMembers
	case "paired_bearer":
		return p.PairedClientID != ""
	case "login_server":
		return p.LoginUser != ""
	default:
		return s.cfg.AllowAnonymous
	}
}

func (s *Server) samePrincipalIdentity(a, b Principal) bool {
	if a.Kind == "" || a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case "peer":
		return a.UID != nil && b.UID != nil && *a.UID == *b.UID && a.Transport == b.Transport
	case "tailscale_owner", "tailscale_identified":
		if (a.TailnetUserID == 0 && a.TailnetLogin == "") ||
			(b.TailnetUserID == 0 && b.TailnetLogin == "") {
			return a.TailnetNode != "" && a.TailnetNode == b.TailnetNode
		}
		if a.TailnetUserID != 0 && b.TailnetUserID != 0 {
			return a.TailnetUserID == b.TailnetUserID
		}
		if a.TailnetLogin != "" || b.TailnetLogin != "" {
			return a.TailnetLogin != "" && a.TailnetLogin == b.TailnetLogin
		}
		return a.TailnetNode != "" && a.TailnetNode == b.TailnetNode
	case "paired_bearer":
		return a.PairedClientID != "" && a.PairedClientID == b.PairedClientID
	case "login_server":
		return a.LoginUser != "" && a.LoginUser == b.LoginUser
	case "anonymous":
		return s.cfg.AllowAnonymous
	default:
		return false
	}
}

func (s *Server) handleHTTPStatus(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !s.checkAdmission(p) {
		s.logControlHandshakeFailure(p, "admission", "forbidden", http.StatusForbidden, 0)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	s.mu.Lock()
	st := s.statusLocked(&p)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(st)
}

func (s *Server) handleHTTPHelp(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !s.checkAdmission(p) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.buildHelpObject())
}

func (s *Server) handleHTTPLLMsTxt(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !s.checkAdmission(p) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	_, _ = w.Write([]byte(s.renderLLMsTxt()))
}

func (s *Server) handleControlWS(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !s.checkAdmission(p) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	ws, err := upgradeWebSocketWithOptions(w, r, wsUpgradeOptions{
		AllowedSubprotocols: []string{ControlProtocol},
		AllowedOrigins:      s.cfg.WebSocketOriginPatterns,
		Principal:           p,
	})
	if err != nil {
		reason, status := controlUpgradeFailure(err)
		s.logControlHandshakeFailure(p, "upgrade", reason, status, 0)
		return
	}
	if ws.Subprotocol() != ControlProtocol {
		s.logControlHandshakeFailure(p, "upgrade", "control_subprotocol_required", 0, WSCloseProtocolError)
		_ = ws.CloseWithStatus(WSCloseProtocolError, "subprotocol kong.control.v1 required")
		return
	}

	_ = ws.SetReadDeadline(time.Now().Add(helloTimeout))
	op, rawHello, err := ws.ReadMessage()
	_ = ws.SetReadDeadline(time.Time{})
	if err != nil {
		reason, closeCode := controlTransportFailure(err)
		s.logControlHandshakeFailure(p, "hello_read", reason, 0, closeCode)
		_ = ws.ForceClose()
		return
	}
	if op != wsOpText {
		s.logControlHandshakeFailure(p, "hello_decode", "text_required", 0, WSCloseUnsupportedData)
		_ = ws.CloseWithStatus(WSCloseUnsupportedData, "protocol error")
		return
	}

	var hello HelloMessage
	if err := json.Unmarshal(rawHello, &hello); err != nil || hello.Type != "hello" || hello.Protocol != ControlProtocol {
		s.logControlHandshakeFailure(p, "hello_decode", "invalid_hello", 0, WSCloseProtocolError)
		_ = ws.CloseWithStatus(WSCloseProtocolError, "protocol error")
		return
	}

	rev, err := s.compat.Negotiate(hello)
	if err != nil {
		s.logControlHandshakeFailure(p, "negotiate", "incompatible_api_revision", 0, WSClosePolicyViolation)
		_ = ws.CloseWithStatus(WSClosePolicyViolation, err.Error())
		return
	}

	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		_ = ws.CloseWithStatus(WSCloseGoingAway, "server shutting down")
		return
	}

	var cl *clientState
	resumed := false
	var oldConn *controlConn

	if hello.ReconnectToken != "" {
		if cid, ok := s.tokens[hello.ReconnectToken]; ok {
			if existing, exists := s.clients[cid]; exists && s.samePrincipalIdentity(existing.Principal, p) {
				delete(s.tokens, hello.ReconnectToken)
				cl = existing
				resumed = true
				oldConn = cl.ActiveConn
			}
		}
	}

	newTok := randomHex(24)
	if cl == nil {
		cl = &clientState{
			ID:        "client:" + randomHex(12),
			Principal: p,
			Info:      hello.ClientInfo,
		}
		s.clients[cl.ID] = cl
	} else {
		cl.Principal = p
		if hello.ClientInfo != nil {
			cl.Info = hello.ClientInfo
		}
		cl.DisconnectedAt = time.Time{}
	}
	if hello.ClientInfo != nil {
		cl.RemoteControl = sameUserManagement(p) && hello.ClientInfo.RemoteControl
	}
	cl.ReconnectToken = newTok
	s.tokens[newTok] = cl.ID
	s.sawClient = true
	s.emptySince = time.Time{}

	cc := newControlConn(ws, rev, s.compat, p, cl, hello.Features...)
	cc.logger = s.logger
	cl.ActiveConn = cc
	s.mu.Unlock()

	if oldConn != nil && oldConn != cc {
		_ = oldConn.ws.CloseWithStatus(WSCloseGoingAway, "replaced by reconnect")
	}

	welcome := WelcomeMessage{
		Type:     "welcome",
		Protocol: ControlProtocol,
		Limits:   ConnectionLimits{MaxMessageBytes: MaxMessageBytes},
		Client: &WelcomeClient{
			ID:             cl.ID,
			ReconnectToken: newTok,
			Resumed:        resumed,
		},
		Features:          s.welcomeFeatures(),
		APIRevision:       rev,
		APIServerRevision: s.compat.MaxRev,
		APIMinRevision:    s.compat.MinRev,
	}
	welcomeBytes, _ := json.Marshal(welcome)
	if err := ws.WriteText(welcomeBytes); err != nil {
		reason, closeCode := controlTransportFailure(err)
		cc.logConnectionFailure("welcome_write", reason, closeCode, 0)
		s.onControlConnExit(cc, false)
		return
	}

	s.mu.Lock()
	if !resumed {
		s.broadcastAllLocked("client_joined", s.clientSummaryLocked(cl))
	} else {
		s.broadcastAllLocked("client_changed", s.clientSummaryLocked(cl))
	}
	s.mu.Unlock()

	if p.PairedClientID != "" && s.pairing != nil && hello.ClientInfo != nil {
		if obs := observedPairedDeviceLabel(hello.ClientInfo); obs != "" {
			if updated, changed, err := s.pairing.updateLabelIfGeneric(p.PairedClientID, obs); err == nil && changed {
				s.mu.Lock()
				s.broadcastAllLocked("pairing_changed", map[string]any{"paired_client": updated})
				s.mu.Unlock()
			}
		}
	}

	s.serveControlConn(cc)
}

// welcomeFeatures lists what this server build and host can actually do. The
// remoteHost entries appear only when the native desktop backend is present, so a
// client can hide desktop sharing instead of failing at the first call.
func (s *Server) welcomeFeatures() []string {
	features := []string{
		"moejs_plugins", "moejs_scripts", "extension_bundles", "compat_translator", "reverse_rpc",
		"permessage_deflate", "data_tickets", "hosts_overlay", "workspace_fs",
		FeatureChunkedMessages, FeatureAgentIndexDelta,
	}
	if s.remoteHost != nil {
		features = append(features, FeatureRemoteHostV1, FeatureRemoteHostPermissionsV1)
	}
	if s.remoteHost != nil && s.remoteHost.NativeAvailable() {
		features = append(features,
			FeatureRemoteHostStreamV1, FeatureRemoteHostInputV1,
			FeatureRemoteHostHEVCV1, FeatureRemoteHostIrohRTPV1)
	}
	return features
}

func (s *Server) serveControlConn(cc *controlConn) {
	connCtx, cancelConn := context.WithCancel(context.Background())
	defer cancelConn()

	go func() {
		for {
			select {
			case <-cc.doneCh:
				return
			case frame := <-cc.outCh:
				err := cc.ws.WriteText(frame)
				if err != nil && !errors.Is(err, net.ErrClosed) {
					reason, closeCode := controlTransportFailure(err)
					cc.logConnectionFailureOnce("write", reason, closeCode)
				}
				cc.mu.Lock()
				cc.backlogBytes = max(0, cc.backlogBytes-len(frame))
				if err != nil {
					cc.closed = true
				}
				cc.mu.Unlock()
				if err != nil {
					_ = cc.ws.ForceClose()
					return
				}
			}
		}
	}()

	go func() {
		for {
			select {
			case <-cc.doneCh:
				return
			case work := <-cc.orderedCh:
				s.executeRequest(work.ctx, cc, work.req)
			}
		}
	}()

	go func() {
		ticker := time.NewTicker(keepalivePingEvery)
		defer ticker.Stop()
		maxConsecutiveTimeouts := 1
		if cc.principal.Transport != "" && cc.principal.Transport != "unix" && cc.principal.Transport != "internal" {
			// Remote links (P2P, relay, Tailscale/WAN, SSH) can see brief >15s jitter spikes;
			// require two consecutive missed pongs before closing the session.
			maxConsecutiveTimeouts = 2
		}
		consecutiveTimeouts := 0
		for {
			select {
			case <-cc.doneCh:
				return
			case <-ticker.C:
				// Skip probing when client traffic just arrived recently.
				if time.Since(cc.ws.LastReadAt()) < keepalivePingEvery/2 {
					consecutiveTimeouts = 0
					continue
				}
				pCtx, pCancel := context.WithTimeout(connCtx, keepalivePongWait)
				err := cc.ws.PingPong(pCtx)
				pCancel()
				if err != nil {
					if errors.Is(err, context.DeadlineExceeded) {
						// Do not drop an active connection if inbound frames arrived
						// while Pong was queued behind a large response on a slow link.
						if time.Since(cc.ws.LastReadAt()) < keepalivePongWait {
							consecutiveTimeouts = 0
							continue
						}
						consecutiveTimeouts++
						if consecutiveTimeouts < maxConsecutiveTimeouts {
							continue
						}
						cc.logConnectionFailureOnce("keepalive_pong", "timeout", WSCloseGoingAway)
						_ = cc.ws.CloseWithStatus(WSCloseGoingAway, "keepalive timeout")
					} else if !errors.Is(err, net.ErrClosed) && !errors.Is(err, context.Canceled) {
						reason, closeCode := controlTransportFailure(err)
						cc.logConnectionFailureOnce("keepalive_ping", reason, closeCode)
					}
					return
				}
				consecutiveTimeouts = 0
			}
		}
	}()

	cleanClose := false
	var reqReassembler chunkReassembler
	for {
		op, raw, err := cc.ws.ReadMessage()
		if err != nil {
			var ce *WSCloseError
			if errors.As(err, &ce) && ce.Code == WSCloseNormal {
				cleanClose = true
			} else {
				cc.logReadFailure(err)
			}
			break
		}
		if op != wsOpText {
			cc.logConnectionFailureOnce("request_decode", "text_required", WSCloseUnsupportedData)
			_ = cc.ws.CloseWithStatus(WSCloseUnsupportedData, "protocol error")
			break
		}

		var peek struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &peek); err != nil {
			cc.logConnectionFailureOnce("request_decode", "invalid_request", WSCloseProtocolError)
			_ = cc.ws.CloseWithStatus(WSCloseProtocolError, "protocol error")
			break
		}
		if peek.Type == "chunk" {
			var chunk ChunkMessage
			if err := json.Unmarshal(raw, &chunk); err != nil {
				cc.logConnectionFailureOnce("request_decode", "invalid_chunk", WSCloseProtocolError)
				_ = cc.ws.CloseWithStatus(WSCloseProtocolError, "protocol error")
				break
			}
			assembled, ready, aErr := reqReassembler.add(chunk)
			if aErr != nil {
				closeCode := WSCloseProtocolError
				if errors.Is(aErr, errChunkedMessageTooLarge) {
					closeCode = WSCloseMessageTooBig
				}
				cc.logConnectionFailureOnce("request_decode", "chunk_reassemble", closeCode)
				_ = cc.ws.CloseWithStatus(closeCode, aErr.Error())
				break
			}
			if !ready {
				continue
			}
			raw = assembled
		}

		var req controlRequest
		if err := json.Unmarshal(raw, &req.RequestMessage); err != nil || req.Type != "request" || req.ID == "" || req.Method == "" {
			cc.logConnectionFailureOnce("request_decode", "invalid_request", WSCloseProtocolError)
			_ = cc.ws.CloseWithStatus(WSCloseProtocolError, "protocol error")
			break
		}

		cc.mu.Lock()
		if _, dup := cc.inflight[req.ID]; dup {
			cc.mu.Unlock()
			s.logRequestFailure(cc, req, "request_admission", "duplicate_request_id", ErrCodeConflict, 0)
			_ = cc.ws.CloseWithStatus(WSCloseProtocolError, "duplicate request id")
			break
		}
		cc.inflight[req.ID] = struct{}{}
		cc.mu.Unlock()
		req.admittedAt = time.Now()

		if s.isOrderedMethod(req.Method) {
			select {
			case cc.orderedCh <- orderedWork{ctx: connCtx, req: req}:
			case <-connCtx.Done():
				break
			}
		} else {
			go s.executeRequest(connCtx, cc, req)
		}
	}

	close(cc.doneCh)
	cc.mu.Lock()
	cc.closed = true
	cc.mu.Unlock()
	s.onControlConnExit(cc, cleanClose)
}

func (s *Server) isOrderedMethod(method string) bool {
	if orderedMethods[method] {
		return true
	}
	s.mu.Lock()
	entry, ok := s.goMethods[method]
	s.mu.Unlock()
	return ok && entry.ordered
}

func (s *Server) onControlConnExit(cc *controlConn, cleanClose bool) {
	s.detachAllAgentSessions(cc)

	s.mu.Lock()
	defer s.mu.Unlock()

	cl := cc.client
	if cl == nil || cl.ActiveConn != cc {
		return
	}
	cl.ActiveConn = nil
	s.failClientCommandsLocked(cl.ID)

	if cleanClose {
		s.removeClientLocked(cl)
	} else {
		cl.DisconnectedAt = time.Now()
		s.broadcastAllLocked("client_changed", s.clientSummaryLocked(cl))
	}
}

func (s *Server) removeClientLocked(cl *clientState) {
	delete(s.tokens, cl.ReconnectToken)
	delete(s.clients, cl.ID)
	if len(s.clients) == 0 {
		s.emptySince = time.Now()
	}
	s.broadcastAllLocked("client_left", map[string]any{"client_id": cl.ID})
}

func (s *Server) shouldExitEmptyLocked(now time.Time) bool {
	if !s.cfg.ExitEmpty || len(s.clients) > 0 {
		return false
	}
	policy := s.exitEmptyPolicy()
	if s.sawClient {
		return !s.emptySince.IsZero() && now.Sub(s.emptySince) >= policy.cleanEmptyGrace
	}
	return !s.listenStartedAt.IsZero() && now.Sub(s.listenStartedAt) >= policy.startupGrace
}

func (s *Server) reapExpired() {
	s.tickets.prune()
	if s.remoteHost != nil {
		s.remoteHost.Reap()
		s.remoteHost.CheckSecurity()
	}
	s.mu.Lock()
	now := time.Now()
	for _, cl := range s.clients {
		if cl.ActiveConn == nil && !cl.DisconnectedAt.IsZero() && now.Sub(cl.DisconnectedAt) >= s.reconnectGracePeriodFor(cl) {
			s.removeClientLocked(cl)
		}
	}
	shouldExit := s.shouldExitEmptyLocked(now)
	s.mu.Unlock()
	if shouldExit {
		s.triggerShutdown()
	}
}

func (s *Server) executeRequest(ctx context.Context, cc *controlConn, req controlRequest) {
	shutdownAfterResponse := false
	ctx = context.WithValue(ctx, shutdownAfterResponseKey{}, &shutdownAfterResponse)
	defer func() {
		cc.mu.Lock()
		delete(cc.inflight, req.ID)
		cc.mu.Unlock()
	}()

	watermark := cc.currentSeq()

	payload := req.Payload
	if cc.compat != nil {
		var compatErr *APIError
		payload, compatErr = cc.compat.UpgradeRequest(cc.rev, req.Method, payload)
		if compatErr != nil {
			s.logRequestFailure(cc, req, "request_compat", "", compatErr.Code, compatErr.Status)
			s.sendResponse(cc, req, ResponseMessage{
				Type:  "response",
				ID:    req.ID,
				Seq:   watermark,
				Error: compatErr,
			})
			return
		}
	}

	resPayload, apiErr := s.dispatchMethod(ctx, cc, cc.principal, req.Method, payload)
	if apiErr != nil {
		reason := ""
		if errors.Is(ctx.Err(), context.Canceled) {
			reason = "connection_canceled"
		}
		s.logRequestFailure(cc, req, "dispatch", reason, apiErr.Code, apiErr.Status)
		s.sendResponse(cc, req, ResponseMessage{
			Type:  "response",
			ID:    req.ID,
			Seq:   watermark,
			Error: apiErr,
		})
		return
	}
	if cc.compat != nil {
		resPayload = cc.compat.DowngradeResponse(cc.rev, req.Method, resPayload)
	}
	if len(resPayload) == 0 {
		resPayload = json.RawMessage("{}")
	}
	s.sendResponse(cc, req, ResponseMessage{
		Type:    "response",
		ID:      req.ID,
		Seq:     watermark,
		Payload: resPayload,
	})
	if shutdownAfterResponse {
		go s.triggerShutdown()
	}
}

func sameUID(a, b *int) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

// flushOutgoing preserves the final stopping event before a normal shutdown close.
func (cc *controlConn) flushOutgoing(ctx context.Context) {
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		cc.mu.Lock()
		pending := cc.backlogBytes
		closed := cc.closed
		cc.mu.Unlock()
		if pending == 0 || closed {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
