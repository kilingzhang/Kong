//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/aiprovider"
	"kong/internal/daemonctl"
	"kong/internal/devicesvc"
	_ "kong/internal/fdlimit"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/resourcediag"
	"kong/internal/termsvc"
	"kong/internal/transport/netproxy"
	"kong/internal/usagesvc"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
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
	keepalivePongWaitRemote       = 20 * time.Second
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
	if s.lifecycle.exitEmptyOverrides.reapInterval > 0 {
		p.reapInterval = s.lifecycle.exitEmptyOverrides.reapInterval
	}
	if s.lifecycle.exitEmptyOverrides.cleanEmptyGrace > 0 {
		p.cleanEmptyGrace = s.lifecycle.exitEmptyOverrides.cleanEmptyGrace
	}
	if s.lifecycle.exitEmptyOverrides.abnormalDropGrace > 0 {
		p.abnormalDropGrace = s.lifecycle.exitEmptyOverrides.abnormalDropGrace
	}
	if s.lifecycle.exitEmptyOverrides.startupGrace > 0 {
		p.startupGrace = s.lifecycle.exitEmptyOverrides.startupGrace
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

func principalFromContext(ctx context.Context) kongproto.Principal {
	if p, ok := ctx.Value(ctxKeyPrincipal{}).(kongproto.Principal); ok {
		return p
	}
	return kongproto.Principal{Kind: "anonymous", Transport: "unknown", Display: "anonymous"}
}

// MethodHandler handles a custom Go RPC method registered on Server.
type MethodHandler func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError)

type goMethodEntry struct {
	handler MethodHandler
}

type clientState struct {
	RemoteControl  bool
	ID             string
	ReconnectToken string
	Principal      kongproto.Principal
	Info           *kongproto.ClientSelfInfo
	ActiveConn     *controlConn
	DisconnectedAt time.Time
}

type orderedWork struct {
	ctx context.Context
	req controlRequest
}

type controlRequest struct {
	kongproto.RequestMessage
	admittedAt time.Time
}

type controlConn struct {
	ws          *kongrpc.WSConn
	rev         int
	principal   kongproto.Principal
	client      *clientState
	logger      *log.Logger
	features    map[string]bool
	connectedAt time.Time

	mu              sync.Mutex
	seq             uint64
	chunkSeq        uint64
	backlogBytes    int
	closed          bool
	failureReported bool
	inflight        map[string]struct{}
	resyncSessions  map[string]bool
	outCh           chan []byte
	orderedCh       chan orderedWork
	doneCh          chan struct{}
}

func newControlConn(ws *kongrpc.WSConn, rev int, p kongproto.Principal, cl *clientState, features ...string) *controlConn {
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
		ws:          ws,
		rev:         rev,
		principal:   p,
		client:      cl,
		features:    featMap,
		connectedAt: time.Now(),
		inflight:    make(map[string]struct{}),
		outCh:       make(chan []byte, 512),
		orderedCh:   make(chan orderedWork, 128),
		doneCh:      make(chan struct{}),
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
	if !allowSingleOversized && cc.backlogBytes+totalBytes > kongproto.MaxEventBacklog {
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
	cc.enqueueNodeEvent("", evType, rawPayload)
}

func (cc *controlConn) clearSessionResync(sessionID string) {
	if cc == nil || sessionID == "" {
		return
	}
	cc.mu.Lock()
	delete(cc.resyncSessions, sessionID)
	cc.mu.Unlock()
}

func droppableSessionEventID(evType string, raw json.RawMessage) (string, bool) {
	if evType != "agent_session_event" || len(raw) == 0 {
		return "", false
	}
	var meta struct {
		SessionID string `json:"session_id"`
		Type      string `json:"type"`
	}
	if json.Unmarshal(raw, &meta) != nil || meta.SessionID == "" {
		return "", false
	}
	switch meta.Type {
	case "agent_delta", "assistant_delta", "reasoning_summary_delta", "reasoning_text_delta",
		"command_output_delta", "file_change_delta", "plan_delta":
		return meta.SessionID, true
	default:
		return "", false
	}
}

func (cc *controlConn) encodeResyncFrameLocked(nodeID, sessionID string) []byte {
	payload, err := json.Marshal(agentproto.SessionEvent{
		Type:      "stream_resync_required",
		SessionID: sessionID,
	})
	if err != nil {
		return nil
	}
	msg := kongproto.EventMessage{
		Type: "event",
		Seq:  cc.seq,
		Payload: kongproto.ControlEvent{
			Type:    "agent_session_event",
			NodeID:  nodeID,
			Payload: payload,
		},
	}
	encoded, err := json.Marshal(msg)
	if err != nil || len(encoded) > kongproto.MaxMessageBytes {
		return nil
	}
	return encoded
}

func (cc *controlConn) enqueueNodeEvent(nodeID, evType string, rawPayload json.RawMessage) {
	droppableSessID, isDroppable := droppableSessionEventID(evType, rawPayload)
	cc.mu.Lock()
	if cc.closed {
		cc.mu.Unlock()
		return
	}
	if isDroppable && cc.resyncSessions[droppableSessID] {
		cc.mu.Unlock()
		return
	}
	cc.seq++
	msg := kongproto.EventMessage{
		Type: "event",
		Seq:  cc.seq,
		Payload: kongproto.ControlEvent{
			Type:    evType,
			NodeID:  nodeID,
			Payload: rawPayload,
		},
	}
	encoded, err := json.Marshal(msg)
	if err != nil {
		cc.mu.Unlock()
		return
	}
	var frames [][]byte
	if len(encoded) > kongproto.MaxMessageBytes {
		if cc.supportsFeature(kongproto.FeatureChunkedMessages) && len(encoded) <= kongproto.MaxChunkedMessageBytes {
			cc.chunkSeq++
			chunkID := fmt.Sprintf("ev-%d", cc.chunkSeq)
			chunked, cErr := kongproto.EncodeChunkedFrames(chunkID, encoded)
			if cErr != nil {
				cc.closed = true
				pending := len(cc.inflight)
				cc.mu.Unlock()
				cc.logConnectionFailure("event_enqueue", "event_too_large", kongproto.WSCloseMessageTooBig, pending)
				_ = cc.ws.CloseWithStatus(kongproto.WSCloseMessageTooBig, "event exceeds message limit")
				return
			}
			frames = chunked
		} else {
			cc.closed = true
			pending := len(cc.inflight)
			cc.mu.Unlock()
			cc.logConnectionFailure("event_enqueue", "event_too_large", kongproto.WSCloseMessageTooBig, pending)
			_ = cc.ws.CloseWithStatus(kongproto.WSCloseMessageTooBig, "event exceeds message limit")
			return
		}
	} else {
		frames = [][]byte{encoded}
	}
	if reason, ok := cc.enqueueFramesLocked(frames); !ok {
		if isDroppable {
			if cc.resyncSessions == nil {
				cc.resyncSessions = make(map[string]bool)
			}
			firstDrop := !cc.resyncSessions[droppableSessID]
			cc.resyncSessions[droppableSessID] = true
			if firstDrop {
				if resyncFrame := cc.encodeResyncFrameLocked(nodeID, droppableSessID); len(resyncFrame) > 0 {
					select {
					case cc.outCh <- resyncFrame:
						cc.backlogBytes += len(resyncFrame)
					default:
					}
				}
			}
			cc.mu.Unlock()
			return
		}
		cc.closed = true
		pending := len(cc.inflight)
		cc.mu.Unlock()
		cc.logConnectionFailure("event_enqueue", reason, kongproto.WSClosePolicyViolation, pending)
		_ = cc.ws.CloseWithStatus(kongproto.WSClosePolicyViolation, "event backlog exceeded")
		return
	}
	cc.mu.Unlock()
}

func (s *Server) sendResponse(cc *controlConn, req controlRequest, resp kongproto.ResponseMessage) {
	encoded, err := json.Marshal(resp)
	if err != nil {
		s.logRequestFailure(cc, req, "response_encode", "invalid_response", kongproto.ErrCodeInternal, http.StatusInternalServerError)
		return
	}
	var frames [][]byte
	if len(encoded) > kongproto.MaxMessageBytes {
		if cc.supportsFeature(kongproto.FeatureChunkedMessages) && len(encoded) <= kongproto.MaxChunkedMessageBytes {
			cc.mu.Lock()
			cc.chunkSeq++
			chunkID := fmt.Sprintf("resp-%d", cc.chunkSeq)
			cc.mu.Unlock()
			chunked, cErr := kongproto.EncodeChunkedFrames(chunkID, encoded)
			if cErr == nil {
				frames = chunked
			}
		}
		if frames == nil {
			s.logRequestFailure(cc, req, "response_encode", "response_too_large", kongproto.ErrCodeTooLarge, http.StatusRequestEntityTooLarge)
			resp = kongproto.ResponseMessage{
				Type:  "response",
				ID:    resp.ID,
				Seq:   resp.Seq,
				Error: kongproto.NewAPIError(kongproto.ErrCodeTooLarge, 413, "response exceeds max_message_bytes"),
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
		s.logRequestFailure(cc, req, "response_enqueue", reason, kongproto.ErrCodeClientUnavailable, 0)
		_ = cc.ws.CloseWithStatus(kongproto.WSClosePolicyViolation, "event backlog exceeded")
		return
	}
	cc.mu.Unlock()
}

// Server is the persistent, business-agnostic Kong control daemon.
type Server struct {
	resources       *resourcediag.Recorder
	protection      *hostResourceProtection
	managementMu    sync.Mutex
	settings        kongproto.ServerSettings
	network         kongproto.NetworkStatus
	transports      networkTransportRuntime
	remoteHost      *RemoteHostManager
	overlays        *OverlayStore
	translator      *translatePlugin
	aiProviders     *aiprovider.Registry
	db              *kongdb.DB
	commandResults  map[string]kongproto.CommandResult
	cfg             daemonctl.Config
	hostID          string
	machineSlot     string
	instanceID      string
	responsiblePath string
	startedAt       time.Time
	logger          *log.Logger
	tickets         *dataTicketStore
	meshSync        meshSyncState
	meshOptOut      meshOptOutState
	mu              sync.Mutex
	configGen       uint64
	goMethods       map[string]goMethodEntry
	modules         []ServerModule
	listeners       []kongproto.ListenerInfo
	clients         map[string]*clientState
	tokens          map[string]string // reconnectToken -> clientID
	pendingPerforms map[string]pendingPerformEntry
	agentSubState   agentSubscriptionState
	agent           *agentsvc.Service
	sched           *SchedulingRuntime
	usage           *usagesvc.Service
	accountLimits   []kongproto.ProviderAccountLimits
	terms           *termsvc.Service
	devices         *devicesvc.Service
	docs            configDocStore
	meshProfile     kongproto.MeshProfile
	nodeConfig      kongproto.NodeConfig
	creation        creationRuntime
	lifecycle       serverLifecycleState
	deps            ServerDeps
}

// ServerDeps supplies server-only provider factories and native remote-host
// callbacks so daemon configuration stays decoupled from server domain types.
type ServerDeps struct {
	CodexTransportFactory  agentsvc.CodexMockTransportFactory
	AntigravityConnFactory agentproto.AntigravityConnFactory
	ClaudeProbe            agentproto.ClaudeProbeFunc
	AgentDrivers           map[string]agentsvc.ProviderDriver
	WorktreeManager        agentsvc.WorktreeManager
	RemoteHostFactory      func() (kongproto.RemoteHostBackend, error)
	RemoteHostEnv          *kongproto.RemoteHostEnvironment
	LocalUIVerifier        kongproto.RemoteHostLocalUIVerifier
}

// ServerOption configures optional dependencies passed to NewServer.
type ServerOption func(*ServerDeps)

// WithServerDeps installs server-side runtime factories and overrides.
func WithServerDeps(deps ServerDeps) ServerOption {
	return func(d *ServerDeps) {
		*d = deps
	}
}

func NewServer(cfg daemonctl.Config, logger *log.Logger, opts ...ServerOption) (*Server, error) {
	var deps ServerDeps
	for _, opt := range opts {
		if opt != nil {
			opt(&deps)
		}
	}
	resolved, err := daemonctl.ResolveConfig(cfg)
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = log.New(os.Stderr, "", log.LstdFlags)
	}
	exePath, _ := os.Executable()
	db, err := kongdb.OpenStateDir(resolved.StateDir)
	if err != nil {
		return nil, err
	}
	idRow, err := ensureNodeIdentity(db)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	hostID := idRow.HostID
	machineSlot := strings.ToLower(strings.TrimSpace(resolved.MachineSlot))
	if machineSlot == "" {
		machineSlot = machineSlotForStateDir(resolved.StateDir)
	}

	s := &Server{
		db:              db,
		cfg:             resolved,
		hostID:          hostID,
		machineSlot:     machineSlot,
		instanceID:      randomHex(16),
		responsiblePath: exePath,
		startedAt:       time.Now().UTC(),
		logger:          logger,
		tickets:         newDataTicketStore(),
		configGen:       1,
		goMethods:       make(map[string]goMethodEntry),
		clients:         make(map[string]*clientState),
		tokens:          make(map[string]string),
		pendingPerforms: make(map[string]pendingPerformEntry),
		transports: networkTransportRuntime{
			hosts: newHostStoreWithDB(resolved.StateDir, db),
		},
		agentSubState: agentSubscriptionState{
			agentSubs: make(map[string]map[*controlConn]struct{}),
			connSubs:  make(map[*controlConn]map[string]struct{}),
		},
		lifecycle: serverLifecycleState{
			shutdownCh: make(chan struct{}),
		},
		deps: deps,
	}
	if err := s.loadServerSettings(); err != nil {
		_ = db.Close()
		return nil, err
	}
	s.aiProviders = aiprovider.NewRegistry(nil)
	s.syncAIProviderRegistry()
	netproxy.InstallDefaultTransport()
	netproxy.ApplyConfig(s.RedactedNodeConfig().Proxy)
	s.pruneObsoletePreSQLiteFiles()
	if err := s.initDeviceInventory(); err != nil {
		_ = db.Close()
		return nil, err
	}
	s.resources = resourcediag.New(resolved.StateDir, s.localResourceUIPIDs, func(err error) {
		logger.Printf("resource diagnostics: %v", err)
	})
	s.resources.SetEnabledFunc(func() bool {
		return s.MeshProfileSnapshot().Developer.Enabled
	})
	if err := s.configureResourceProtection(); err != nil {
		return nil, fmt.Errorf("resource protection configuration: %w", err)
	}
	var recordResource func(resourcediag.Event)
	if s.resources != nil {
		recordResource = s.resources.Record
	}

	agentSvc, err := agentsvc.New(s.buildAgentServiceOptions(db, resolved, exePath, recordResource))
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	s.agent = agentSvc
	s.applyMeshProfileSideEffects(s.MeshProfileSnapshot())
	s.agentSubState.lastWireIndex = agentproto.ProjectIndexForWire(agentSvc.Index())
	s.agentSubState.lastWireMaxRev = s.agentSubState.lastWireIndex.Revision
	s.agentSubState.hasLastWireIndex = true

	schedRuntime, err := AttachSchedulingRuntime(agentSvc, SchedulingRuntimeOptions{
		KongExecutable:         exePath,
		Drivers:                deps.AgentDrivers,
		Worktrees:              deps.WorktreeManager,
		DisableMCPHTTP:         resolved.DisableMCPHTTP,
		RemoteDialer:           s.dialRemoteAgentHost,
		ClaudeProbe:            deps.ClaudeProbe,
		AntigravityConnFactory: deps.AntigravityConnFactory,
	})
	if err != nil {
		_ = agentSvc.Close()
		return nil, err
	}
	s.sched = schedRuntime

	if err := s.initUsageAndTerminalServices(resolved, hostID, recordResource); err != nil {
		return nil, err
	}
	s.registerCoreModulesAndDevices(db, resolved, logger)
	if err := s.initNetworkServices(resolved, logger); err != nil {
		return nil, err
	}
	agentSvc.ReconcilePendingSessionWakes()
	if s.sched != nil && s.sched.Swarm != nil {
		s.sched.Swarm.ReconcilePendingSwarms(agentSvc.SchedulerContext(), 0)
	}
	return s, nil
}

// RegisterMethod registers a native Go RPC method directly on the server.
// RegisterMethod binds a handler to a method declared in kongproto's method
// table. Lane, deadline, ordering and description come from that table; a
// method missing from it is a programming error.
func (s *Server) RegisterMethod(name string, handler MethodHandler) {
	if _, ok := kongproto.LookupMethod(name); !ok {
		panic("kongd: RegisterMethod: method " + name + " is not declared in kongproto's method table")
	}
	s.mu.Lock()
	s.goMethods[name] = goMethodEntry{handler: handler}
	s.mu.Unlock()
}

func (s *Server) recordAccountLimitsLocked(list ...kongproto.ProviderAccountLimits) {
	if s == nil {
		return
	}
	for _, lim := range list {
		s.accountLimits, _ = kongproto.UpsertProviderAccountLimit(s.accountLimits, lim)
	}
}

// cachedAccountLimits returns already-cached quota limits across usagesvc,
// agent drivers, and live server events without spawning subprocesses or
// network probes. Callers must NOT hold s.mu.
func (s *Server) cachedAccountLimits() []kongproto.ProviderAccountLimits {
	if s == nil {
		return nil
	}
	var out []kongproto.ProviderAccountLimits
	if s.usage != nil {
		for _, lim := range s.usage.CachedLimits() {
			out, _ = kongproto.UpsertProviderAccountLimit(out, lim)
		}
	}
	if s.agent != nil {
		for _, lim := range s.agent.CachedDriverUsageLimits() {
			out, _ = kongproto.UpsertProviderAccountLimit(out, lim)
		}
	}
	s.mu.Lock()
	stored := kongproto.CloneProviderAccountLimits(s.accountLimits)
	s.mu.Unlock()
	for _, lim := range stored {
		out, _ = kongproto.UpsertProviderAccountLimit(out, lim)
	}
	return out
}
