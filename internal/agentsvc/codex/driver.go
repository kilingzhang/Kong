//go:build !ios && !android

package codex

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
	"kong/internal/resourcediag"
)

const defaultRPCTimeout = 30 * time.Second

// DynamicToolHandler handles a registered dynamic tool call inside Driver.
type DynamicToolHandler func(ctx context.Context, params protocol.DynamicToolCallParams) (protocol.DynamicToolCallResponse, error)

var (
	_ agentsvc.ProviderDriver            = (*Driver)(nil)
	_ agentsvc.ProviderSession           = (*Session)(nil)
	_ agentsvc.CapabilitiesProvider      = (*Driver)(nil)
	_ agentsvc.StatusProvider            = (*Driver)(nil)
	_ agentsvc.BinaryManagerProvider     = (*Driver)(nil)
	_ agentsvc.HistoryProvider           = (*Driver)(nil)
	_ agentsvc.HistoryPageProvider       = (*Driver)(nil)
	_ agentsvc.SessionForkDriver         = (*Driver)(nil)
	_ agentsvc.SessionRollbackDriver     = (*Driver)(nil)
	_ agentsvc.HandoffSampler            = (*Driver)(nil)
	_ agentsvc.CompactableDriver         = (*Driver)(nil)
	_ agentsvc.SessionInterruptDriver    = (*Driver)(nil)
	_ agentsvc.ExternalSessionProvider   = (*Driver)(nil)
	_ agentsvc.DaemonStatusProvider      = (*Driver)(nil)
	_ agentsvc.ProcessRecycleController  = (*Driver)(nil)
	_ agentsvc.WorkspaceFileSearcher     = (*Driver)(nil)
	_ agentsvc.SkillsReloadProvider      = (*Driver)(nil)
	_ agentsvc.SamplingDriver            = (*Driver)(nil)
	_ agentsvc.SessionLifecycleObserver  = (*Driver)(nil)
	_ agentsvc.SubagentTurnController    = (*Driver)(nil)
	_ agentsvc.ResourceAbortDriver       = (*Driver)(nil)
	_ agentsvc.AccountRateLimitsProvider = (*Driver)(nil)
	_ agentsvc.RolloutPathResolver       = (*Driver)(nil)
	_ agentsvc.CompactionHistoryDriver   = (*Driver)(nil)
	_ agentsvc.ThreadGoalDriver          = (*Driver)(nil)
	_ agentsvc.ThreadItemInjector        = (*Driver)(nil)
	_ agentsvc.ReviewStarter             = (*Driver)(nil)
	_ agentsvc.AuthProvider              = (*Driver)(nil)
	_ agentsvc.HooksProvider             = (*Driver)(nil)
)

// Options configures the shared-app-server Codex ProviderDriver.
type Options struct {
	Service          *agentsvc.Service
	ResourceEvent    func(resourcediag.Event)
	ProcessProvider  func(ctx context.Context) (*appserver.Process, int, error)
	ProcessTableFunc func(ctx context.Context) ([]agentsvc.ProcessEntry, error)
	KillFunc         func(pid int, sig syscall.Signal) error
}

type attachedClientState struct {
	unsubs []func()
}

type driverCatalogState struct {
	modelsLoaded bool
	cachedModels []agentproto.ModelOption
	lastAccount  agentproto.AccountStatus
}

// turnDiffTracker owns the per-thread turn diff state behind its own lock so
// notification handlers can record applied changes independent of Driver.mu.
type turnDiffTracker struct {
	mu       sync.Mutex
	byThread map[string]*agentsvc.TurnDiffAccumulator
}

// Driver implements agentsvc.ProviderDriver and all optional Codex capabilities over a shared app-server.
type Driver struct {
	svc           *agentsvc.Service
	resourceEvent func(resourcediag.Event)
	procFn        func(ctx context.Context) (*appserver.Process, int, error)
	psFn          func(ctx context.Context) ([]agentsvc.ProcessEntry, error)
	killFn        func(pid int, sig syscall.Signal) error
	serviceProbe  func(rootPID int) agentsvc.ServiceProbeState

	mu                        sync.RWMutex
	closed                    bool
	rpcTimeout                time.Duration
	servicePinned             bool
	servicePinRecheck         *time.Timer
	servicePinRecheckInterval time.Duration
	procState                 driverProcState
	catalog                   driverCatalogState
	authState                 agentproto.CodexAuthState
	credentialCleanupAt       time.Time
	attachedClients           map[*protocol.Client]*attachedClientState
	sessionsByThread          map[string]*Session
	sessionsByID              map[string]*Session
	parentByChildThread       map[string]string
	turnDiffs                 turnDiffTracker
	turnTrack                 codexTurnTracker
	dynamicTools              map[string]DynamicToolHandler
}

// NewDriver constructs a Codex ProviderDriver backed by opts.Service or opts.ProcessProvider.
func NewDriver(opts Options) *Driver {
	initVer := ""
	if opts.Service != nil {
		initVer = opts.Service.ConfiguredCodexServerVersion()
	}
	d := &Driver{
		svc:                 opts.Service,
		resourceEvent:       opts.ResourceEvent,
		procFn:              opts.ProcessProvider,
		psFn:                opts.ProcessTableFunc,
		killFn:              opts.KillFunc,
		attachedClients:     make(map[*protocol.Client]*attachedClientState),
		sessionsByThread:    make(map[string]*Session),
		sessionsByID:        make(map[string]*Session),
		parentByChildThread: make(map[string]string),
		turnDiffs:           turnDiffTracker{byThread: make(map[string]*agentsvc.TurnDiffAccumulator)},
		dynamicTools:        make(map[string]DynamicToolHandler),
		authState:           agentproto.CodexAuthState{Phase: agentproto.CodexAuthPhaseIdle},
		procState: driverProcState{
			serverProfile:       agentsvc.BuildProtocolProfile(agentproto.ParseCodexServerVersion("", initVer)),
			loadedThreads:       make(map[string]bool),
			pendingLocalReverts: make(map[string]time.Time),
		},
	}
	if d.psFn == nil {
		d.psFn = agentsvc.SampleProcessTable
	}
	if d.killFn == nil {
		d.killFn = agentsvc.DefaultKillProcess
	}
	return d
}

// Name returns `"codex"`.
func (d *Driver) Name() string {
	return agentproto.DriverCodex
}

func (d *Driver) ensureClientReady(ctx context.Context, proc *appserver.Process) error {
	if proc == nil || proc.Client == nil {
		return errors.New("codex app-server client unavailable")
	}
	if proc.OwnsTransport() && d.svc == nil {
		if _, err := proc.Initialize(ctx); err != nil {
			return err
		}
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return errors.New("codex driver closed")
	}
	if _, already := d.attachedClients[proc.Client]; already {
		d.mu.Unlock()
		return nil
	}
	d.attachedClients[proc.Client] = &attachedClientState{}
	profile := d.procState.serverProfile
	d.mu.Unlock()

	proc.Client.SetApprovalHandlers(d.buildApprovalHandlers(profile.AcceptLegacyApprovals))
	unsubs := d.attachClientListeners(proc.Client, profile.AcceptLegacyNotifs)

	d.mu.Lock()
	if d.closed {
		delete(d.attachedClients, proc.Client)
		d.mu.Unlock()
		for _, u := range unsubs {
			if u != nil {
				u()
			}
		}
		return errors.New("codex driver closed")
	}
	d.attachedClients[proc.Client] = &attachedClientState{unsubs: unsubs}
	d.mu.Unlock()
	return nil
}

func (d *Driver) registerSession(sess *Session) {
	if sess == nil {
		return
	}
	d.mu.Lock()
	if d.sessionsByID == nil {
		d.sessionsByID = make(map[string]*Session)
	}
	if d.sessionsByThread == nil {
		d.sessionsByThread = make(map[string]*Session)
	}
	if sess.sessionID != "" {
		d.sessionsByID[sess.sessionID] = sess
	}
	if sess.nativeThreadID != "" {
		d.sessionsByThread[sess.nativeThreadID] = sess
	}
	d.mu.Unlock()
}

func (d *Driver) registerChildThread(parentThreadID, childThreadID string) {
	parent := strings.TrimSpace(parentThreadID)
	child := strings.TrimSpace(childThreadID)
	if parent == "" || child == "" || parent == child {
		return
	}
	d.mu.Lock()
	if d.parentByChildThread == nil {
		d.parentByChildThread = make(map[string]string)
	}
	d.parentByChildThread[child] = parent
	d.mu.Unlock()
}

func (d *Driver) descendantChildThreads(parentThreadID string) []string {
	parent := strings.TrimSpace(parentThreadID)
	if parent == "" {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if len(d.parentByChildThread) == 0 {
		return nil
	}
	childrenByParent := make(map[string][]string)
	for child, p := range d.parentByChildThread {
		if p != "" && child != "" && child != p {
			childrenByParent[p] = append(childrenByParent[p], child)
		}
	}
	seen := make(map[string]bool)
	var out []string
	queue := append([]string(nil), childrenByParent[parent]...)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if seen[cur] || cur == parent {
			continue
		}
		seen[cur] = true
		out = append(out, cur)
		queue = append(queue, childrenByParent[cur]...)
	}
	return out
}

func (d *Driver) resolveSessionByThreadID(threadID string) (*Session, bool) {
	cur := strings.TrimSpace(threadID)
	if cur == "" {
		return nil, false
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if s, ok := d.sessionsByThread[cur]; ok && s != nil {
		return s, false
	}
	for depth := 0; depth < 8; depth++ {
		parent := d.parentByChildThread[cur]
		if parent == "" || parent == cur {
			return nil, false
		}
		if s, ok := d.sessionsByThread[parent]; ok && s != nil {
			return s, true
		}
		cur = parent
	}
	return nil, false
}

func (d *Driver) resolveSessionByIDOrThread(sessionID, threadID string) *Session {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if sid := strings.TrimSpace(sessionID); sid != "" {
		if s := d.sessionsByID[sid]; s != nil {
			return s
		}
	}
	if tid := strings.TrimSpace(threadID); tid != "" {
		if s := d.sessionsByThread[tid]; s != nil {
			return s
		}
	}
	return nil
}

// OpenSession opens, forks, or resumes a Codex native thread on the shared app-server.
func (d *Driver) OpenSession(ctx context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	if d.svc != nil {
		if sess, proj, ok := d.svc.FindSessionByID(cfg.SessionID); ok {
			if err := d.svc.CheckCreationPolicy(sess, proj); err != nil {
				return nil, err
			}
		}
	}
	instID := agentsvc.FirstNonEmptyTrimmed(strings.TrimSpace(cfg.ProviderInstanceID), "codex:default")
	mode := agentproto.NormalizeRuntimeMode(cfg.RuntimeMode)
	if d.svc != nil {
		d.mu.RLock()
		closed := d.closed
		d.mu.RUnlock()
		if closed {
			return nil, errors.New("codex driver closed")
		}
		sess := &Session{
			driver:             d,
			sessionID:          strings.TrimSpace(cfg.SessionID),
			providerInstanceID: instID,
			serverID:           strings.TrimSpace(cfg.ServerID),
			nativeThreadID:     strings.TrimSpace(cfg.ResumeNativeThreadID),
			cwd:                strings.TrimSpace(cfg.Cwd),
			runtimeMode:        mode,
			model:              strings.TrimSpace(cfg.Profile.Model),
			effort:             strings.TrimSpace(cfg.Profile.Effort),
			serviceTier:        strings.TrimSpace(cfg.Profile.ServiceTier),
			developerInstr:     strings.TrimSpace(cfg.DeveloperInstructions),
			mcpEndpointURL:     strings.TrimSpace(cfg.MCPEndpointURL),
			mcpBearerToken:     strings.TrimSpace(cfg.MCPBearerToken),
			toolsSig:           agentsvc.VisibleToolsSignature(cfg.DynamicTools),
			onEvent:            cfg.OnEvent,
			onStep:             cfg.OnStep,
			onApproval:         cfg.OnApproval,
			liveItems:          make(map[string]*liveItemTrack),
			alive:              true,
		}
		d.registerSession(sess)
		return sess, nil
	}

	proc, _, rootPID, err := d.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	if err := d.ensureClientReady(rpcCtx, proc); err != nil {
		return nil, err
	}
	sandboxMode, _, approvalPolicy := ProtocolPoliciesForRuntimeMode(mode)
	var devInstr *string
	if trimmed := strings.TrimSpace(cfg.DeveloperInstructions); trimmed != "" {
		devInstr = protocol.Ptr(trimmed)
	}
	nativeThreadID, model, effort, err := d.openStandaloneNativeThread(rpcCtx, proc, cfg, openThreadSpec{
		cwd:            strings.TrimSpace(cfg.Cwd),
		model:          strings.TrimSpace(cfg.Profile.Model),
		effort:         strings.TrimSpace(cfg.Profile.Effort),
		devInstr:       devInstr,
		sandboxMode:    sandboxMode,
		approvalPolicy: approvalPolicy,
	})
	if err != nil {
		return nil, err
	}
	sess := &Session{
		driver:             d,
		sessionID:          strings.TrimSpace(cfg.SessionID),
		providerInstanceID: instID,
		serverID:           strings.TrimSpace(cfg.ServerID),
		nativeThreadID:     nativeThreadID,
		cwd:                strings.TrimSpace(cfg.Cwd),
		runtimeMode:        mode,
		model:              model,
		effort:             effort,
		serviceTier:        strings.TrimSpace(cfg.Profile.ServiceTier),
		developerInstr:     strings.TrimSpace(cfg.DeveloperInstructions),
		mcpEndpointURL:     strings.TrimSpace(cfg.MCPEndpointURL),
		mcpBearerToken:     strings.TrimSpace(cfg.MCPBearerToken),
		toolsSig:           agentsvc.VisibleToolsSignature(cfg.DynamicTools),
		rootPID:            rootPID,
		onEvent:            cfg.OnEvent,
		onStep:             cfg.OnStep,
		onApproval:         cfg.OnApproval,
		liveItems:          make(map[string]*liveItemTrack),
		alive:              true,
	}
	d.registerSession(sess)
	return sess, nil
}

// Close marks the driver closed, detaches listeners, and closes the shared process.
func (d *Driver) Close() error {
	d.setCodexServicePinned(false)
	d.stopCodexServicePinRecheck()
	d.mu.Lock()
	d.closed = true
	attached := d.attachedClients
	d.attachedClients = nil
	proc := d.procState.proc
	rootPID := d.procState.rootPID
	cliMarker := d.procState.cliMarker
	unsubs := d.procState.unsubs
	killFn := d.killFn
	psFn := d.psFn
	d.procState.proc = nil
	d.procState.rootPID = 0
	d.procState.cliMarker = ""
	d.procState.startedAtUnix = 0
	d.procState.unsubs = nil
	d.procState.loadedThreads = nil
	d.procState.pendingLocalReverts = nil
	closedWaiters := d.clearThreadClosedWaitersLocked()
	d.mu.Unlock()
	d.turnDiffs.clearAll()

	for _, ch := range closedWaiters {
		close(ch)
	}

	for _, st := range attached {
		if st == nil {
			continue
		}
		for _, u := range st.unsubs {
			if u != nil {
				u()
			}
		}
	}
	for _, u := range unsubs {
		if u != nil {
			u()
		}
	}
	var closeErr error
	if proc != nil {
		closeErr = proc.Close()
	}
	agentsvc.ReapDaemonTree(context.Background(), rootPID, cliMarker, psFn, killFn)
	return closeErr
}
