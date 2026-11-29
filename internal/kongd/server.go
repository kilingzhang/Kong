//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentsvc"
	"kong/internal/devicesvc"
	_ "kong/internal/fdlimit"
	"kong/internal/kongdb"
	"kong/internal/kongrpc"
	"kong/internal/resourcediag"
	"kong/internal/termsvc"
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

func principalFromContext(ctx context.Context) kongrpc.Principal {
	if p, ok := ctx.Value(ctxKeyPrincipal{}).(kongrpc.Principal); ok {
		return p
	}
	return kongrpc.Principal{Kind: "anonymous", Transport: "unknown", Display: "anonymous"}
}

// MethodHandler handles a custom Go RPC method registered on Server.
type MethodHandler func(ctx context.Context, p kongrpc.Principal, payload json.RawMessage) (any, *kongrpc.APIError)

type goMethodEntry struct {
	description string
	ordered     bool
	handler     MethodHandler
}

type clientState struct {
	RemoteControl  bool
	ID             string
	ReconnectToken string
	Principal      kongrpc.Principal
	Info           *kongrpc.ClientSelfInfo
	ActiveConn     *controlConn
	DisconnectedAt time.Time
}

type orderedWork struct {
	ctx context.Context
	req controlRequest
}

type controlRequest struct {
	kongrpc.RequestMessage
	admittedAt time.Time
}

type controlConn struct {
	ws        *kongrpc.WSConn
	rev       int
	principal kongrpc.Principal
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

func newControlConn(ws *kongrpc.WSConn, rev int, p kongrpc.Principal, cl *clientState, features ...string) *controlConn {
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
	if !allowSingleOversized && cc.backlogBytes+totalBytes > kongrpc.MaxEventBacklog {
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

func (cc *controlConn) enqueueNodeEvent(nodeID, evType string, rawPayload json.RawMessage) {
	cc.mu.Lock()
	if cc.closed {
		cc.mu.Unlock()
		return
	}
	cc.seq++
	msg := kongrpc.EventMessage{
		Type: "event",
		Seq:  cc.seq,
		Payload: kongrpc.ControlEvent{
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
	if len(encoded) > kongrpc.MaxMessageBytes {
		if cc.supportsFeature(kongrpc.FeatureChunkedMessages) && len(encoded) <= kongrpc.MaxChunkedMessageBytes {
			cc.chunkSeq++
			chunkID := fmt.Sprintf("ev-%d", cc.chunkSeq)
			chunked, cErr := kongrpc.EncodeChunkedFrames(chunkID, encoded)
			if cErr != nil {
				cc.closed = true
				pending := len(cc.inflight)
				cc.mu.Unlock()
				cc.logConnectionFailure("event_enqueue", "event_too_large", kongrpc.WSCloseMessageTooBig, pending)
				_ = cc.ws.CloseWithStatus(kongrpc.WSCloseMessageTooBig, "event exceeds message limit")
				return
			}
			frames = chunked
		} else {
			cc.closed = true
			pending := len(cc.inflight)
			cc.mu.Unlock()
			cc.logConnectionFailure("event_enqueue", "event_too_large", kongrpc.WSCloseMessageTooBig, pending)
			_ = cc.ws.CloseWithStatus(kongrpc.WSCloseMessageTooBig, "event exceeds message limit")
			return
		}
	} else {
		frames = [][]byte{encoded}
	}
	if reason, ok := cc.enqueueFramesLocked(frames); !ok {
		cc.closed = true
		pending := len(cc.inflight)
		cc.mu.Unlock()
		cc.logConnectionFailure("event_enqueue", reason, kongrpc.WSClosePolicyViolation, pending)
		_ = cc.ws.CloseWithStatus(kongrpc.WSClosePolicyViolation, "event backlog exceeded")
		return
	}
	cc.mu.Unlock()
}

func (s *Server) sendResponse(cc *controlConn, req controlRequest, resp kongrpc.ResponseMessage) {
	encoded, err := json.Marshal(resp)
	if err != nil {
		s.logRequestFailure(cc, req, "response_encode", "invalid_response", kongrpc.ErrCodeInternal, http.StatusInternalServerError)
		return
	}
	var frames [][]byte
	if len(encoded) > kongrpc.MaxMessageBytes {
		if cc.supportsFeature(kongrpc.FeatureChunkedMessages) && len(encoded) <= kongrpc.MaxChunkedMessageBytes {
			cc.mu.Lock()
			cc.chunkSeq++
			chunkID := fmt.Sprintf("resp-%d", cc.chunkSeq)
			cc.mu.Unlock()
			chunked, cErr := kongrpc.EncodeChunkedFrames(chunkID, encoded)
			if cErr == nil {
				frames = chunked
			}
		}
		if frames == nil {
			s.logRequestFailure(cc, req, "response_encode", "response_too_large", kongrpc.ErrCodeTooLarge, http.StatusRequestEntityTooLarge)
			resp = kongrpc.ResponseMessage{
				Type:  "response",
				ID:    resp.ID,
				Seq:   resp.Seq,
				Error: kongrpc.NewAPIError(kongrpc.ErrCodeTooLarge, 413, "response exceeds max_message_bytes"),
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
		s.logRequestFailure(cc, req, "response_enqueue", reason, kongrpc.ErrCodeClientUnavailable, 0)
		_ = cc.ws.CloseWithStatus(kongrpc.WSClosePolicyViolation, "event backlog exceeded")
		return
	}
	cc.mu.Unlock()
}

// Server is the persistent, business-agnostic Kong control & extension daemon.
type Server struct {
	resources       *resourcediag.Recorder
	protection      *hostResourceProtection
	managementMu    sync.Mutex
	settings        kongrpc.ServerSettings
	network         kongrpc.NetworkStatus
	transports      networkTransportRuntime
	remoteHost      *RemoteHostManager
	extMgr          *ExtensionManager
	overlays        *OverlayStore
	translator      *translatePlugin
	db              *kongdb.DB
	commandResults  map[string]kongrpc.CommandResult
	cfg             kongrpc.Config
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
	listeners       []kongrpc.ListenerInfo
	clients         map[string]*clientState
	tokens          map[string]string // reconnectToken -> clientID
	pendingPerforms map[string]pendingPerformEntry
	agentSubState   agentSubscriptionState
	agent           *agentsvc.Service
	sched           *SchedulingRuntime
	usage           *usagesvc.Service
	terms           *termsvc.Service
	devices         *devicesvc.Service
	docs            configDocStore
	meshProfile     kongrpc.MeshProfile
	nodeConfig      kongrpc.NodeConfig
	creation        creationRuntime
	lifecycle       serverLifecycleState
}

func NewServer(cfg kongrpc.Config, logger *log.Logger) (*Server, error) {
	resolved, err := kongrpc.ResolveConfig(cfg)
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
	idRow, _, err := ensureNodeIdentity(db)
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
	}
	if err := s.loadServerSettings(); err != nil {
		_ = db.Close()
		return nil, err
	}
	s.pruneObsoletePreSQLiteFiles()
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
	s.agentSubState.lastWireIndex = agentsvc.ProjectIndexForWire(agentSvc.Index())
	s.agentSubState.lastWireMaxRev = s.agentSubState.lastWireIndex.Revision
	s.agentSubState.hasLastWireIndex = true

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

	if err := s.initUsageAndTerminalServices(resolved, hostID, recordResource); err != nil {
		return nil, err
	}
	s.registerCoreModulesAndDevices(db, resolved, logger)
	if err := s.initNetworkAndExtensions(resolved, logger); err != nil {
		return nil, err
	}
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
