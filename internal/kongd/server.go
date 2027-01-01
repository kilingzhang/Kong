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
	"kong/internal/lightvideo"
	"kong/internal/resourcediag"
	"kong/internal/termsvc"
	"kong/internal/transport/appleshare"
	"kong/internal/transport/netproxy"
	"kong/internal/usagesvc"
	"log"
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

// clientState is one client of this server: who it is, what it opted into,
// and the outbox its events wait in. It outlives any one events stream; it
// ends when the client closes, or when it has had no events stream for its
// grace period.
type clientState struct {
	RemoteControl bool
	ID            string
	// Epoch names this incarnation of the state; a client that sees it
	// change knows its events and subscriptions were lost.
	Epoch     string
	Principal kongproto.Principal
	Info      *kongproto.ClientSelfInfo
	features  map[string]bool
	out       *eventOutbox
	// stream is the events stream draining the outbox now, or nil. Guarded
	// by Server.mu.
	stream         *eventsStream
	DisconnectedAt time.Time
	// connectedAt is when the current events stream opened.
	connectedAt time.Time
}

// eventsStream is one open events stream of a client.
type eventsStream struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func newClientState(id string, p kongproto.Principal, info *kongproto.ClientSelfInfo, features []string) *clientState {
	cl := &clientState{
		ID:        id,
		Epoch:     randomHex(8),
		Principal: p,
		Info:      info,
		out:       newEventOutbox(),
	}
	cl.setFeatures(features)
	return cl
}

func (cl *clientState) setFeatures(features []string) {
	cl.features = nil
	for _, f := range features {
		if f = strings.TrimSpace(f); f != "" {
			if cl.features == nil {
				cl.features = make(map[string]bool, len(features))
			}
			cl.features[f] = true
		}
	}
}

// connected reports whether the client has an events stream now. The
// caller holds Server.mu.
func (cl *clientState) connected() bool {
	return cl != nil && cl.stream != nil
}

func (cl *clientState) supportsFeature(name string) bool {
	return cl != nil && cl.features[name]
}

func (cl *clientState) enqueueEvent(evType string, rawPayload json.RawMessage) {
	cl.enqueueNodeEvent("", evType, rawPayload)
}

func (cl *clientState) enqueueNodeEvent(nodeID, evType string, rawPayload json.RawMessage) {
	if cl == nil || cl.out == nil {
		return
	}
	cl.out.push(nodeID, evType, rawPayload)
}

func (cl *clientState) clearSessionResync(sessionID string) {
	if cl == nil || cl.out == nil || sessionID == "" {
		return
	}
	cl.out.clearResync(sessionID)
}

// Server is the persistent, business-agnostic Kong control daemon.
type Server struct {
	resources    *resourcediag.Recorder
	protection   *hostResourceProtection
	managementMu sync.Mutex
	settings     kongproto.ServerSettings
	network      kongproto.NetworkStatus
	transports   networkTransportRuntime
	// rpcAdmission enforces lane limits on incoming requests and keeps the
	// replies of requests sent with an idempotency key.
	rpcAdmission rpcAdmission
	remoteHost   *RemoteHostManager
	// appleShareRelayPorts points the Screen Sharing relay somewhere other
	// than this Mac's own Screen Sharing, in tests.
	appleShareRelayPorts appleshare.RelayPorts
	overlays             *OverlayStore
	translator           *translatePlugin
	aiProviders          *aiprovider.Registry
	db                   *kongdb.DB
	commandResults       map[string]kongproto.CommandResult
	cfg                  daemonctl.Config
	hostID               string
	machineSlot          string
	instanceID           string
	responsiblePath      string
	startedAt            time.Time
	logger               *log.Logger
	tickets              *dataTicketStore
	meshSync             meshSyncState
	mu                   sync.Mutex
	configGen            uint64
	goMethods            map[string]goMethodEntry
	modules              []ServerModule
	// yourDevices is this device's copy of the user's devices list; see
	// devicesList.
	yourDevices     yourDevicesSlot
	listeners       []kongproto.ListenerInfo
	clients         map[string]*clientState
	pendingPerforms map[string]pendingPerformEntry
	agentSubState   agentSubscriptionState
	agent           *agentsvc.Service
	sched           *SchedulingRuntime
	usage           *usagesvc.Service
	quotas          usageLimitsState
	terms           *termsvc.Service
	devices         *devicesvc.Service
	docs            configDocStore
	meshProfile     kongproto.MeshProfile
	nodeConfig      kongproto.NodeConfig
	creation        creationRuntime
	lifecycle       serverLifecycleState
	evidence        meshEvidence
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
	// Videos makes lighter versions of video files; nil offers none.
	Videos          *lightvideo.Service
	RemoteHostEnv   *kongproto.RemoteHostEnvironment
	LocalUIVerifier kongproto.RemoteHostLocalUIVerifier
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
	if deps.Videos == nil {
		deps.Videos = lightvideo.New(nil)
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
		pendingPerforms: make(map[string]pendingPerformEntry),
		quotas:          usageLimitsState{retime: make(chan struct{}, 1)},
		transports: networkTransportRuntime{
			hosts: newHostStoreWithDB(resolved.StateDir, db),
		},
		agentSubState: agentSubscriptionState{
			agentSubs:  make(map[string]map[*clientState]struct{}),
			clientSubs: make(map[*clientState]map[string]struct{}),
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
	s.resources.SetMemoryFuncs(s.serverMemory, s.releaseMemory)
	if err := s.configureResourceProtection(); err != nil {
		return nil, fmt.Errorf("resource protection configuration: %w", err)
	}
	var recordResource func(resourcediag.Event)
	if s.resources != nil {
		recordResource = s.resources.Record
	}

	s.loadAgentIndexLog()
	agentSvc, err := agentsvc.New(s.buildAgentServiceOptions(db, resolved, exePath, recordResource))
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	s.agent = agentSvc
	s.applyMeshProfileSideEffects(s.MeshProfileSnapshot())
	s.publishAgentIndex(agentSvc.Index())

	schedRuntime, err := AttachSchedulingRuntime(agentSvc, SchedulingRuntimeOptions{
		KongExecutable:         exePath,
		Drivers:                deps.AgentDrivers,
		Worktrees:              deps.WorktreeManager,
		DisableMCPHTTP:         resolved.DisableMCPHTTP,
		ClaudeProbe:            deps.ClaudeProbe,
		AntigravityConnFactory: deps.AntigravityConnFactory,
		Rooms:                  RoomRuntimeOptions{DB: db, Computers: roomComputers{s: s}, OnChanged: s.noteRoomChanged},
	})
	if err != nil {
		_ = agentSvc.Close()
		return nil, err
	}
	s.sched = schedRuntime
	agentSvc.SetIssueListener(s.noteIssueChanged)
	agentSvc.SetFlowListener(s.noteFlowChanged, s.noteFlowShelfChanged)

	if err := s.initUsageAndTerminalServices(resolved, hostID, recordResource); err != nil {
		return nil, err
	}
	s.registerCoreModulesAndDevices(db, resolved, logger)
	if err := s.initNetworkServices(resolved, logger); err != nil {
		return nil, err
	}
	agentSvc.ReconcilePendingSessionWakes()
	agentSvc.StartPuttingAway()
	if s.sched != nil && s.sched.Room != nil {
		if err := s.sched.Room.Start(agentSvc.SchedulerContext()); err != nil {
			logger.Printf("rooms: %v", err)
		}
		agentSvc.TellRoomsOfRestart()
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
		s.quotas.accounts, _ = kongproto.UpsertProviderAccountLimit(s.quotas.accounts, lim)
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
	stored := kongproto.CloneProviderAccountLimits(s.quotas.accounts)
	s.mu.Unlock()
	for _, lim := range stored {
		out, _ = kongproto.UpsertProviderAccountLimit(out, lim)
	}
	return out
}
