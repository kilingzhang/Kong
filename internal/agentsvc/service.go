//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/filehistory"
	"kong/internal/agentsvc/services"
	"kong/internal/aiprovider"
	_ "kong/internal/fdlimit"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/resourcediag"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

const (
	turnRPCWaitTimeout      = 30 * time.Second
	maxModelListPages       = 10
	autoTitleMaxRunes       = 44
	maxItemOutputBytes      = 64 * 1024
	maxHydrateItemTextBytes = 256 * 1024
	maxPullItemTextBytes    = 8 * 1024 * 1024
	maxPullItemOutputBytes  = 512 * 1024
)

// Options configures a Codex service instance owned by kongd.
//
//archlint:allow ARCH-STATE public service dependency-injection configuration
type Options struct {
	SelectTaskDevice    func(context.Context, kongproto.DeviceRequirements, string) (string, error)
	CreationModeEnabled func() bool

	StateDir      string
	DB            *kongdb.DB
	Version       string
	ServerVersion string
	// ServerSocketPath and ServerEndpoint let managed children reach the
	// server instance that spawned them, even when it was started by hand
	// with an isolated state directory instead of inheriting KONG_SERVER*.
	ServerSocketPath string
	ServerEndpoint   string
	OnIndexChanged   func(agentproto.IndexSnapshot)
	// OnSessionIndexChanged handles a committed update to one active session.
	// Return false to request a full index, for example after a revision gap.
	OnSessionIndexChanged           func(agentproto.Session, uint64) bool
	OnSessionArchived               func(sessionID string)
	OnSessionEvent                  func(agentproto.SessionEvent)
	OnTitleEvent                    func(agentproto.TitleEvent)
	OnBinaryStateChanged            func(agentproto.ProviderBinaryState)
	OnCodexStatusChanged            func(agentproto.DaemonStatus)
	OnProviderStatusChanged         func(agentproto.ProviderStatusSnapshot)
	OnExternalCLIBinaryStateChanged func(agentproto.ProviderBinaryState)
	OnKongCLIStateChanged           func(agentproto.KongCLICommandState)
	OnRateLimitsUpdated             func(kongproto.ProviderAccountLimits)
	OnScheduledTasksChanged         func(agentproto.ScheduledTaskListResult)
	OnBotsChanged                   func(agentproto.BotListResult)
	// OnBotNotice tells open apps to show or take back a bot's notice.
	OnBotNotice func(agentproto.BotNotice)
	// OnBotDeviceCall asks an open app to use one of its device's own apps.
	OnBotDeviceCall func(agentproto.BotDeviceCall)
	// OnBotScreen says that a bot's screen in its browser changed, or, for one
	// without a session, what this computer keeps for bots.
	OnBotScreen func(agentproto.BotScreen)
	// SendBotAlert puts a bot's notice on the user's phone, in place of the
	// bot's last one. retry says a failure may pass.
	SendBotAlert func(context.Context, agentproto.BotNotice) (retry bool, err error)
	// OnFlowNotice and SendFlowAlert do the same for a run that needs the user
	// and that no chat follows.
	OnFlowNotice       func(agentproto.FlowNotice)
	SendFlowAlert      func(context.Context, agentproto.FlowNotice) (retry bool, err error)
	OnDraftChanged     func(agentproto.DraftEvent)
	WebhookBaseURLFunc func() string
	// ResourceEvent observes provider process and work lifecycle transitions.
	// The callback should return promptly.
	ResourceEvent   func(resourcediag.Event)
	ResourceMarkers *resourcediag.SessionMarkers
	// ResourceToolHelper points to the Kong CLI for short-lived native helpers.
	ResourceToolHelper string
	// SessionResourceActivity returns recent verified process-tree telemetry for a session.
	SessionResourceActivity func(sessionID string) (resourcediag.SessionActivity, bool)

	// Diag receives low-noise records about hydration and turn outcomes so a
	// field report can explain sessions that render empty. Fields must never
	// carry user message text, only ids, kinds, counts, and status strings.
	Diag                            func(category, event string, fields map[string]any)
	ReleaseFeedURL                  string
	NPMRegistryURL                  string
	ClaudeReleasesURL               string
	ExternalInstallCommands         map[string][]string
	KongCLIHomeDir                  string
	KongCLIBundledExecutable        string
	BinaryAutoCheckStartupDelay     time.Duration
	BinaryAutoCheckIntervalOverride time.Duration
	HTTPClient                      *http.Client
	PurePATHOnly                    bool
	// CodexTransportFactory overrides spawning `codex app-server` (primarily for unit tests).
	CodexTransportFactory CodexMockTransportFactory
	// Optional multi-engine drivers, HookChain, MCPGateway, and WorktreeManager wired by kongd.
	Drivers    map[string]ProviderDriver
	HookChain  HookChain
	MCPGateway MCPGateway
	Worktrees  WorktreeManager
	// Now optionally overrides the wall clock for deterministic tests.
	Now func() time.Time
	// Locale optionally returns the current UI BCP 47 locale tag (for example "zh-Hans" or "en")
	// used for localized automatic prompts. Empty defaults to the catalog source locale ("en").
	Locale func() string
	// Optional AI provider registry injected by kongd (replaces static SystemOne endpoint when enabled).
	AIProviders *aiprovider.Registry
	// Optional System One (TypeSafe Jev) endpoint and bearer token for post-turn urgency triage.
	SystemOneEndpoint string
	SystemOneToken    string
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
	startSent          bool
	completedTurnIDs   map[string]bool
	diagnosisID        string
	clientMessageID    string
	priorActiveTurnID  string
	priorTurnStartedAt *int64
}

// Service manages Codex projects, sessions, lazy shared app-server lifecycle,
// and real-time streamed turn events for kongd.
type Service struct {
	creationModeEnabled func() bool

	db                *kongdb.DB
	store             *Store
	stateDir          string
	batcher           *DeltaBatcher
	version           string
	now               func() time.Time
	callbacks         serviceEventCallbacks
	diag              func(category, event string, fields map[string]any)
	resourceEvent     func(resourcediag.Event)
	resourceMarkers   *resourcediag.SessionMarkers
	resourceActions   resourceActionsState
	stallMonitor      *turnStallMonitor
	locale            func() string
	sessionServices   *services.Manager
	recovery          backgroundRecoveryState
	closed            atomic.Bool
	endpoints         serviceEndpoints
	envProbes         serviceProbeState
	codex             codexHostState
	extCLI            extCLIRuntimeState
	kongCLI           kongCLIState
	turnRT            turnRuntimeState
	dismissedWarnings map[string]bool
	hooks             hookRegistryState
	providers         providerSessionPool
	sched             schedCoordinatorState
	reqs              pendingRequestStore
	tokens            tokenTelemetryState
	streams           itemStreamState
	queue             turnQueueState
	subagents         subagentRuntimeState
	skills            skillCatalogCache
	httpClient        *http.Client
	aiProviders       *aiprovider.Registry
	localHist         localHistoryStore
	archiveSweep      archiveSweepState
	drafts            *draftStore
	schedTasks        *scheduledTaskManager
	bots              *botManager
	wt                worktreeServiceState
	sessionSearch     sessionSearchState
	elsewhere         elsewhereState
	issues            issueDesk
}

// New constructs a Service backed by persistent metadata in <opts.StateDir>/kong.db.
func New(opts Options) (*Service, error) {
	db, store, dismissedWarnings, recoveredSessions, err := openServiceStore(opts)
	if err != nil {
		return nil, err
	}
	configuredVer := strings.TrimSpace(opts.ServerVersion)
	svc := &Service{
		elsewhere:           elsewhereState{selectTaskDevice: opts.SelectTaskDevice},
		creationModeEnabled: opts.CreationModeEnabled,

		db:              db,
		store:           store,
		stateDir:        opts.StateDir,
		version:         strings.TrimSpace(opts.Version),
		now:             opts.Now,
		drafts:          newDraftStoreWithDB(db, opts.Now),
		diag:            opts.Diag,
		resourceEvent:   opts.ResourceEvent,
		resourceMarkers: opts.ResourceMarkers,
		resourceActions: resourceActionsState{toolHelper: opts.ResourceToolHelper},
		locale:          opts.Locale,
		endpoints: serviceEndpoints{
			socketPath: strings.TrimSpace(opts.ServerSocketPath),
			endpoint:   strings.TrimSpace(opts.ServerEndpoint),
		},
		codex:             newCodexHostState(opts, configuredVer),
		extCLI:            newExtCLIRuntimeState(opts),
		kongCLI:           newKongCLIState(opts),
		dismissedWarnings: dismissedWarnings,
		httpClient:        opts.HTTPClient,
		aiProviders:       opts.AIProviders,
		callbacks: serviceEventCallbacks{
			onIndexChanged:          opts.OnIndexChanged,
			onSessionIndexChanged:   opts.OnSessionIndexChanged,
			onSessionArchived:       opts.OnSessionArchived,
			onSessionEvent:          opts.OnSessionEvent,
			onTitleEvent:            opts.OnTitleEvent,
			onBinaryStateChanged:    opts.OnBinaryStateChanged,
			onProviderStatusChanged: opts.OnProviderStatusChanged,
			onDraftChanged:          opts.OnDraftChanged,
			onRateLimitsUpdated:     opts.OnRateLimitsUpdated,
			onScheduledTasksChanged: opts.OnScheduledTasksChanged,
			onBotsChanged:           opts.OnBotsChanged,
			onBotNotice:             opts.OnBotNotice,
			onBotDeviceCall:         opts.OnBotDeviceCall,
			onBotScreen:             opts.OnBotScreen,
			sendBotAlert:            opts.SendBotAlert,
			onFlowNotice:            opts.OnFlowNotice,
			sendFlowAlert:           opts.SendFlowAlert,
			webhookBaseURLFn:        opts.WebhookBaseURLFunc,
		},
		envProbes: serviceProbeState{
			toolConfigBySession:             make(map[string]string),
			binaryAutoCheckStartupDelay:     opts.BinaryAutoCheckStartupDelay,
			binaryAutoCheckIntervalOverride: opts.BinaryAutoCheckIntervalOverride,
			purePATHOnly:                    opts.PurePATHOnly || os.Getenv("KONG_CODEX_PURE_PATH") == "1",
		},
	}
	svc.initRuntimeState(opts)
	if strings.TrimSpace(opts.StateDir) != "" {
		svc.turnRT.fileHistory = filehistory.New(opts.StateDir)
	}
	svc.initSessionSearch()
	svc.recoverRollbacks()
	svc.recoverFileRollbacks()
	svc.loadUnsettledFiles()
	if err := svc.openIssues(); err != nil {
		return nil, err
	}
	if err := svc.openFlows(); err != nil {
		return nil, err
	}
	svc.startRuntime(opts, recoveredSessions)
	if err := svc.startSessionServices(opts); err != nil {
		return nil, err
	}
	return svc, nil
}

// openServiceStore opens the service database and recovers the previous process's work markers.
func openServiceStore(opts Options) (*kongdb.DB, *Store, map[string]bool, []agentproto.Session, error) {
	var db *kongdb.DB
	if opts.DB != nil {
		db = opts.DB.Clone()
	} else if strings.TrimSpace(opts.StateDir) != "" {
		opened, err := kongdb.OpenStateDir(opts.StateDir)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		db = opened
	}
	store, err := NewStoreWithDB(db)
	if err != nil {
		if db != nil {
			_ = db.Close()
		}
		return nil, nil, nil, nil, err
	}
	if opts.Now != nil {
		store.now = opts.Now
	}
	// A fresh process owns none of the previous process's foreground or background work.
	recoveredSessions, _ := store.RecoverRunningSessions()
	dismissedWarnings := make(map[string]bool)
	for _, key := range store.DismissedWarningKeys() {
		dismissedWarnings[key] = true
	}
	return db, store, dismissedWarnings, recoveredSessions, nil
}

// initRuntimeState fills the in-memory maps and sub-states New needs before any work runs.
func (svc *Service) initRuntimeState(opts Options) {
	svc.turnRT = turnRuntimeState{
		activeTurnBySession:   make(map[string]string),
		startingTurnBySession: make(map[string]*pendingTurnStart),
		turnStartGates:        make(map[string]chan struct{}),
		turnStartedAt:         make(map[turnKey]time.Time),
		thoughtStartedAt:      make(map[itemKey]time.Time),
		liveFileChanges:       make(map[itemKey][]agentproto.FileChangeMeta),
		runningCompactions:    make(map[turnKey][]string),
		stepTimingBySession:   make(map[string]*stepTimingState),
		turnDiffBySession:     make(map[string]string),
		warningsBySession:     make(map[string][]string),
		dismissedWarnBySess:   make(map[string]map[string]bool),
		modelRerouteBySession: make(map[string]string),
		promptSuggestions:     make(map[string]agentproto.PromptSuggestion),
		inFlightSamples:       make(map[string]*inFlightPromptSample),
		titleSamples:          make(map[string]*inFlightTitleSample),
		titleAttempts:         make(map[string]int),
		titleWait:             sessionTitleWait,
	}
	svc.reqs = pendingRequestStore{
		pendingReqs: make(map[string]*pendingRequestEntry),
	}
	svc.tokens = tokenTelemetryState{
		tokenUsageBySession:       make(map[string]agentproto.TokenUsageSnapshot),
		preCompactTokensBySession: make(map[string]int64),
	}
	svc.streams = itemStreamState{
		itemMetaBySess:             make(map[string]map[string]trackedItemMeta),
		pendingCompactToItemBySess: make(map[string]string),
		injectedDevItemsBySess:     make(map[string][]json.RawMessage),
		awaitingContextRestore:     make(map[string]bool),
		steeredMarkers:             make(map[string][]steeredTurnMarker),
		answeredInputsBySess:       make(map[string][]agentproto.AnsweredInputRecord),
		streamBySession:            make(map[string]*sessionStreamState),
		cmdOutput:                  NewCommandOutputHub(),
	}
	svc.queue = turnQueueState{
		queuedBySession:   make(map[string][]agentproto.QueuedTurn),
		pendingSysEvents:  make(map[string][]pendingSystemEventRecord),
		drainingBySession: make(map[string]bool),
	}
	svc.subagents = subagentRuntimeState{
		parentThreadByChild: make(map[string]string),
	}
	svc.hooks = hookRegistryState{
		dynamicTools:         make(map[string]DynamicToolHandler),
		switcher:             NewProviderSwitchService(),
		drivers:              make(map[string]ProviderDriver),
		hookChain:            opts.HookChain,
		mcpGateway:           opts.MCPGateway,
		worktreeMgr:          opts.Worktrees,
		recentCommandsBySess: make(map[string][]agentproto.CommandSummary),
		touchedFilesBySess:   make(map[string][]string),
	}
	svc.providers = providerSessionPool{
		providerSessions: make(map[string]*managedProviderSession),
	}
	svc.sched = schedCoordinatorState{
		turnTrackBySess: make(map[string]*activeTurnTracking),
	}
	svc.wt = worktreeServiceState{
		worktreeLaunches: make(map[string]*worktreeLaunchState),
	}
}

// startRuntime wires the background coordinators and starts the recovery work.
func (svc *Service) startRuntime(opts Options, recoveredSessions []agentproto.Session) {
	svc.wt.worktreeSetupTracker = NewWorktreeSetupTracker(func(sessionID string, snap *agentproto.WorktreeSetupSnapshot) {
		svc.wt.worktreeLaunchMu.Lock()
		cb := svc.wt.onWorktreeSetupChanged
		svc.wt.worktreeLaunchMu.Unlock()
		if cb != nil {
			cb(sessionID, snap)
		}
	})
	svc.sched.schedCtx, svc.sched.schedCancel = context.WithCancel(context.Background())
	svc.restoreProtectedQueues()
	svc.restoreFolderWaits()
	svc.restoreMessageQuestions()
	for name, drv := range opts.Drivers {
		if drv == nil {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(drv.Name()))
		}
		if key != "" {
			svc.hooks.drivers[key] = drv
		}
	}
	if svc.version == "" {
		svc.version = "0.2.12"
	}
	svc.batcher = NewDeltaBatcher(func(ev agentproto.SessionEvent) {
		svc.deliverSessionEvent(ev)
	})
	svc.stallMonitor = newTurnStallMonitor(svc, opts.SessionResourceActivity)
	svc.sched.triage = newTurnTriageService(svc, opts)
	svc.sched.usageLimitRecovery = newUsageLimitRecoveryWorker(svc)
	svc.sched.usageLimitRecovery.rearmFromStore()
	svc.settleRecoveredLocalTurns(recoveredSessions)
	svc.initBinaryManager()
	svc.initCodexModelsCache()
	svc.initExternalCLIManager()
	svc.initExperimentalConfig()
	svc.initAutoArchivePolicy()
	svc.initScheduledTasks()
	svc.initBots()
}

// startSessionServices creates and reconciles the per-session service manager.
func (svc *Service) startSessionServices(opts Options) error {
	sessionServices, err := services.NewManager(services.Options{
		StateDir: opts.StateDir,
		Now:      opts.Now,
		EnvForSession: func(sessionID string) []string {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			env, _ := svc.BuildBaseEnvironment(ctx)
			for key, value := range svc.sessionToolEnvironment(sessionID) {
				env = append(env, key+"="+value)
			}
			return env
		},
		Diag: func(category, event string, fields map[string]any) {
			svc.diagEvent(category, event, fields)
		},
		OnChanged: func(sessionID string, list []agentproto.SessionService) {
			live := 0
			for _, item := range list {
				if item.State == agentproto.SessionServiceRunning || item.State == agentproto.SessionServiceStarting {
					live++
				}
			}
			if svc.loanServicesChanged(sessionID, live) {
				return
			}
			_, _, _ = svc.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
				if st.ActiveServiceCount == live {
					return false
				}
				st.ActiveServiceCount = live
				return true
			})
		},
		OnEnded:     svc.noteScriptEnded,
		KeepOnClose: true,
	})
	if err != nil {
		return err
	}
	svc.sessionServices = sessionServices
	svc.reconcileSessionServices()
	return nil
}

// Index returns the current projects and sessions, including archived sessions.
func (s *Service) Index() agentproto.IndexSnapshot {
	return s.withPendingCounts(s.store.Snapshot())
}

// ActiveIndex excludes archived sessions without building the archive list.
func (s *Service) ActiveIndex() agentproto.IndexSnapshot {
	return s.withPendingCounts(s.store.snapshotActive())
}

// AddProject registers a workspace directory in the local project index.
func (s *Service) AddProject(name, rootPath string) (agentproto.Project, agentproto.IndexSnapshot, error) {
	proj, snap, created, err := s.store.AddProject(name, rootPath)
	if err != nil {
		return agentproto.Project{}, agentproto.IndexSnapshot{}, err
	}
	snap = s.withPendingCounts(snap)
	if created {
		s.notifyIndexChanged(snap)
	}
	return proj, snap, nil
}

// RemoveProject archives a project and its sessions from active views.
func (s *Service) RemoveProject(projectID string) (agentproto.IndexSnapshot, error) {
	var projectSessionIDs []string
	for _, sess := range s.store.Snapshot().Sessions {
		if sess.ProjectID == projectID && sess.ArchivedAt == nil {
			projectSessionIDs = append(projectSessionIDs, sess.ID)
		}
	}
	// Route every affected session through the normal archive path first. It
	// stops managed services, closes the provider session, cancels turns and
	// hooks, clears streams and media, and pauses goals. Removing the project
	// directly would leave all of that runtime state behind.
	for _, sessionID := range projectSessionIDs {
		sess, _, ok := s.store.FindSessionAny(sessionID)
		if !ok || sess.ArchivedAt != nil {
			continue
		}
		if _, err := s.archiveSession(context.Background(), sessionID, false); err != nil && !errors.Is(err, ErrSessionNotFound) {
			s.notifyIndexChanged(s.store.Snapshot())
			return agentproto.IndexSnapshot{}, err
		}
	}
	s.removeProjectLoans(context.Background(), projectID)
	snap, err := s.store.RemoveProject(projectID)
	if err != nil {
		return agentproto.IndexSnapshot{}, err
	}
	activeSessions := make(map[string]struct{}, len(snap.Sessions))
	for _, sess := range snap.Sessions {
		activeSessions[sess.ID] = struct{}{}
	}
	s.cancelPendingWhere("cancelled", false, func(r agentproto.PendingRequest) bool {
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
func (s *Service) SetProjectPinned(projectID string, pinned bool) (agentproto.Project, agentproto.IndexSnapshot, error) {
	proj, snap, err := s.store.SetProjectPinned(projectID, pinned)
	if err != nil {
		return agentproto.Project{}, agentproto.IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return proj, snap, nil
}

// SetProjectScripts updates the configured scripts of an active project and broadcasts the updated snapshot.
func (s *Service) SetProjectScripts(projectID string, scripts []agentproto.ProjectScript) (agentproto.Project, agentproto.IndexSnapshot, error) {
	proj, snap, err := s.store.SetProjectScripts(projectID, scripts)
	if err != nil {
		return agentproto.Project{}, agentproto.IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return proj, snap, nil
}

// SetSessionPinned pins or unpins an active session and broadcasts the updated snapshot.
func (s *Service) SetSessionPinned(sessionID string, pinned bool) (agentproto.Session, agentproto.IndexSnapshot, error) {
	sess, snap, err := s.store.SetSessionPinned(sessionID, pinned)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if sess.ScheduledTaskID != "" {
		s.rescheduleScheduledTasks()
	}
	s.notifyIndexChanged(snap)
	return sess, snap, nil
}

// SetSessionShowInSessions takes a chat that something else owns into the user's
// list or out of it, and broadcasts the updated snapshot.
func (s *Service) SetSessionShowInSessions(sessionID string, show bool) (agentproto.Session, agentproto.IndexSnapshot, error) {
	sess, snap, err := s.store.SetSessionShowInSessions(sessionID, show)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	s.rescheduleAutoArchive()
	s.notifyIndexChanged(snap)
	if !show {
		s.settleHelper(sess.ID) // it may have been done for long
	}
	return sess, snap, nil
}

// NoteUserWrote takes a chat into the user's list in which they wrote: it is
// a conversation of theirs from then on. Work of a Bot stays with the Bot until
// they move it (docs/specs/bots.md 5).
func (s *Service) NoteUserWrote(sessionID, prompt string) {
	sess, _, ok := s.store.FindSession(strings.TrimSpace(sessionID))
	if !ok || sess.BotID != "" || agentproto.InUserList(&sess) || !agentproto.MayShowInList(&sess) ||
		turnOriginForPrompt(prompt, false) != TurnOriginUser {
		return
	}
	if _, snap, err := s.store.SetSessionShowInSessions(sess.ID, true); err == nil {
		s.notifyIndexChanged(snap)
	}
}

// SetSessionsSettled marks or clears settled state across sessionIDs atomically and broadcasts one snapshot.
func (s *Service) SetSessionsSettled(sessionIDs []string, settled bool) ([]agentproto.Session, agentproto.IndexSnapshot, error) {
	sessions, snap, err := s.store.SetSessionsSettled(sessionIDs, settled)
	if err != nil {
		return nil, agentproto.IndexSnapshot{}, err
	}
	if settled && s.sched.usageLimitRecovery != nil {
		for _, id := range sessionIDs {
			s.sched.usageLimitRecovery.cancelTimer(id)
		}
	}
	s.rescheduleAutoArchive()
	for i := range sessions {
		if sessions[i].ScheduledTaskID != "" {
			s.rescheduleScheduledTasks()
			break
		}
	}
	s.notifyIndexChanged(snap)
	if settled {
		s.giveBackSettled(sessions)
	} else {
		for _, sess := range sessions {
			s.tellProjectHost(sess, false)
		}
	}
	return sessions, snap, nil
}

// SetSessionSettled marks or clears a session's settled state and broadcasts the snapshot.
func (s *Service) SetSessionSettled(sessionID string, settled bool) (agentproto.Session, agentproto.IndexSnapshot, error) {
	sessions, snap, err := s.SetSessionsSettled([]string{sessionID}, settled)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	return sessions[0], snap, nil
}

// MovePinnedSession reorders a pinned session within the pinned section and broadcasts the snapshot.
func (s *Service) MovePinnedSession(sessionID string, delta int) (agentproto.Session, agentproto.IndexSnapshot, error) {
	sess, snap, err := s.store.MovePinnedSession(sessionID, delta)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return sess, snap, nil
}

// CreateSession creates a new idle Codex session under projectID.
func (s *Service) CreateSession(projectID, title, model, effort string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	return s.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       projectID,
		Title:           title,
		Model:           model,
		ReasoningEffort: effort,
	})
}

// CreateSessionWithSandbox creates a new idle session under projectID with an initial RuntimeMode.
func (s *Service) CreateSessionWithSandbox(projectID, title, model, effort, runtimeMode string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	return s.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       projectID,
		Title:           title,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     runtimeMode,
	})
}

// CreateSessionWithOptions creates a new idle session with explicit role & runtime options.
func (s *Service) CreateSessionWithOptions(opts agentproto.CreateSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	return s.CreateSessionWithContext(context.Background(), opts)
}

func (s *Service) CreateSessionWithContext(ctx context.Context, opts agentproto.CreateSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	proj, _ := s.store.FindProject(opts.ProjectID)
	// A chat is made on the computer that runs its agent.
	selection := opts.Selection()
	if at := s.otherDevice(selection.ServerID); at != "" {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, fmt.Errorf("%w: a chat for %s has to be made there", ErrTaskDeviceUnavailable, at)
	}
	selection.ServerID, selection.DeviceRequirements = "", nil
	opts.UserSelection = &selection
	if opts.ProjectHost != "" {
		var err error
		if proj, err = s.ensureProjectReference(ctx, opts.ProjectHost, opts.ProjectID); err != nil {
			return agentproto.Session{}, agentproto.IndexSnapshot{}, err
		}
	}
	lineage := agentproto.SessionLineage{Role: strings.TrimSpace(opts.Role)}
	if opts.Lineage != nil && opts.Lineage.Role != "" {
		lineage = *opts.Lineage
	}
	if err := s.CheckCreationPolicy(agentproto.Session{Lineage: lineage}, proj); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	sess, snap, err := s.store.CreateSessionWithOptions(opts)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	s.linkIssue(sess, issueWhy{})
	return sess, snap, nil
}

// FindSession looks up an active session and its parent project.
func (s *Service) FindSession(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	return s.store.FindSession(sessionID)
}

// SessionHasActiveWork checks one session using the same live background state as Index.
func (s *Service) SessionHasActiveWork(sessionID string) bool {
	sess, _, ok := s.store.FindSession(strings.TrimSpace(sessionID))
	if !ok {
		lent, _, _ := s.LentSession(sessionID)
		return lent.HasActiveWork()
	}
	s.applySessionBackgroundState(&sess, s.backgroundTaskStateForSession(sess.ID))
	return sess.HasActiveWork()
}

// EnsureCreationSession ensures the isolated Creation Mode system project and active creation session exist.
func (s *Service) EnsureCreationSession(projectName, repoDir, title string, createNew bool) (agentproto.Project, agentproto.Session, agentproto.IndexSnapshot, error) {
	if !s.creationEnabled() {
		return agentproto.Project{}, agentproto.Session{}, agentproto.IndexSnapshot{}, ErrCreationModeDisabled
	}
	proj, snap, err := s.store.EnsureCreationProject(projectName, repoDir)
	if err != nil {
		return agentproto.Project{}, agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if !createNew {
		if existing, ok := s.store.FindLatestSessionByRole(agentproto.SessionRoleCreation); ok && existing.ProjectID == proj.ID {
			s.notifyIndexChanged(snap)
			return proj, existing, snap, nil
		}
	}
	sess, snap2, err := s.store.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     title,
		Role:      agentproto.SessionRoleCreation,
	})
	if err != nil {
		return agentproto.Project{}, agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap2)
	return proj, sess, snap2, nil
}

// RenameSession gives a session the title the user or an agent chose, here and
// upstream if backed by a thread.
func (s *Service) RenameSession(ctx context.Context, sessionID, title string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	return s.renameSession(ctx, sessionID, title, false)
}

func (s *Service) renameSession(ctx context.Context, sessionID, title string, written bool) (agentproto.Session, agentproto.IndexSnapshot, error) {
	cleanTitle := strings.TrimSpace(title)
	if cleanTitle == "" {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("session title must not be empty")
	}
	// A manual rename wins over any title sample still in flight.
	s.cancelSessionTitleSample(sessionID)
	sess, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		st.SetTitle(cleanTitle, written)
	})
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID != "" {
		if drv, ok := s.DriverForProfile(sess.UserSelection); ok && drv != nil {
			if obs, ok := drv.(SessionLifecycleObserver); ok {
				obs.OnSessionRenamed(ctx, sess, cleanTitle)
			}
		}
	}
	type renameSession interface {
		RenameSession(ctx context.Context, title string) error
	}
	if ps := s.activeProviderSession(sess.ID); ps != nil {
		if rs, ok := ps.(renameSession); ok {
			rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_ = rs.RenameSession(rpcCtx, cleanTitle)
			cancel()
		}
	}
	s.notifyIndexChanged(snap)
	s.emitEvent(agentproto.SessionEvent{
		Type:      "thread_name_updated",
		SessionID: sess.ID,
		ThreadID:  threadID,
		Title:     cleanTitle,
	})
	return sess, snap, nil
}

// ArchiveSession marks a session archived locally and archives the upstream Codex thread if running.
func (s *Service) ArchiveSession(ctx context.Context, sessionID string) (agentproto.IndexSnapshot, error) {
	return s.archiveSession(ctx, sessionID, true)
}

func (s *Service) archiveSession(ctx context.Context, sessionID string, notify bool) (agentproto.IndexSnapshot, error) {
	for _, childID := range s.store.ChildSessionIDs(sessionID) {
		if _, err := s.archiveSession(ctx, childID, notify); err != nil && !errors.Is(err, ErrSessionNotFound) {
			return agentproto.IndexSnapshot{}, err
		}
	}
	nowMs := s.currentTime().UnixMilli()
	pausedGoal := false
	sess, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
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
		st.UsageLimitRecovery = nil
		st.PinnedByService = false
		if g := st.Schedulers.Goal; g != nil && agentproto.NormalizeThreadGoalStatus(g.Status) == "active" {
			g.Status = "paused"
			g.UpdatedAt = nowMs / 1000
			pausedGoal = true
		}
	})
	if err != nil {
		return agentproto.IndexSnapshot{}, err
	}
	if pausedGoal {
		s.EmitGoalState(sessionID, sess.Schedulers.Goal)
	}
	s.cancelUsageLimitRecovery(sessionID)
	s.cancelPendingRequestsForSession(sessionID, "cancelled")
	s.dropMessageQuestions(sessionID)
	s.clearActiveTurn(sessionID)
	s.clearTurnCycleStartedAt(sessionID)
	s.asksSessionGone(sessionID, "its session was archived")
	s.StopSessionServicesForSession(ctx, sessionID)
	s.closeLiveProviderSession(sessionID)
	s.takeTurnTracking(sessionID)
	s.clearTurnSlotState(sessionID)
	if gw := s.Gateway(); gw != nil {
		gw.RevokeSession(sessionID)
	}
	if hc := s.HookChain(); hc != nil {
		hc.ResetSessionWatermarks(sessionID)
	}
	s.clearSessionRuntimeMeta(sessionID)
	s.clearSessionExtraRuntime(sessionID)
	s.stallMonitor.untrack(sessionID)
	s.clearSessionStreamState(sessionID)
	s.cleanupSessionMediaDir(sessionID)
	s.letGoOfFolder(sessionID)
	s.giveBackProjectFolder(sess)
	s.tellProjectHost(sess, false)
	s.envProbes.toolEnvMu.Lock()
	delete(s.envProbes.toolConfigBySession, sessionID)
	s.envProbes.toolEnvMu.Unlock()
	if s.callbacks.onSessionArchived != nil {
		s.callbacks.onSessionArchived(sessionID)
	}
	if drv, ok := s.DriverForProfile(sess.UserSelection); ok && drv != nil {
		if obs, ok := drv.(SessionLifecycleObserver); ok {
			obs.OnSessionArchived(ctx, sess)
		}
	}
	if s.resourceMarkers != nil {
		s.resourceMarkers.ForgetSession(sessionID)
	}
	if strings.TrimSpace(sess.WorktreePath) != "" && !sess.IsHiddenChild() {
		NewWorktreeCleanupService(s).OnSessionArchived(ctx, sess)
	}
	snap = s.withPendingCounts(s.store.Snapshot())
	if notify {
		s.notifyIndexChanged(snap)
	}
	return snap, nil
}

// ProtocolProfile returns the negotiated Codex app-server protocol profile.
func (s *Service) ProtocolProfile() agentproto.CodexProtocolProfile {
	if drv, ok := s.DriverForEngine(agentproto.EngineCodex); ok && drv != nil {
		if ds, ok := drv.(DaemonStatusProvider); ok {
			return ds.ProtocolProfile()
		}
	}
	return BuildProtocolProfile(agentproto.ParseCodexServerVersion("", s.codex.configuredServerVersion))
}

// CachedStatus returns a zero-subprocess Codex status snapshot from in-memory
// or disk-persisted model/account caches so UI model pickers populate immediately
// without waiting for codex app-server cold startup.
func (s *Service) CachedStatus(ctx context.Context) agentproto.DaemonStatus {
	_ = ctx
	if drv, ok := s.DriverForEngine(agentproto.EngineCodex); ok && drv != nil {
		if ds, ok := drv.(DaemonStatusProvider); ok {
			return ds.CachedDaemonStatus()
		}
	}
	s.codex.catalog.mu.RLock()
	models := agentproto.CloneModelOptions(s.codex.catalog.cachedModels)
	acct := s.codex.catalog.cachedAccount
	cachedPath := s.codex.catalog.cachedBinPath
	cachedVer := s.codex.catalog.cachedVersion
	s.codex.catalog.mu.RUnlock()
	profile := s.ProtocolProfile()
	ver := profile.Version.Raw
	if ver == "" {
		ver = cachedVer
	}
	return agentproto.DaemonStatus{
		Running:       false,
		CodexPath:     cachedPath,
		ServerVersion: ver,
		ProtocolMode:  profile.Mode,
		Account:       acct,
		Models:        models,
	}
}

// Status reports shared Codex app-server health, account info, and available models.
func (s *Service) Status(ctx context.Context) agentproto.DaemonStatus {
	if drv, ok := s.DriverForEngine(agentproto.EngineCodex); ok && drv != nil {
		if ds, ok := drv.(DaemonStatusProvider); ok {
			return ds.DaemonStatus(ctx)
		}
	}
	st := s.CachedStatus(ctx)
	st.Error = "codex driver unavailable"
	return st
}

func codexResumeEffortConfig(effort string) json.RawMessage {
	return buildCodexThreadConfig(effort, "", "")
}

func buildCodexThreadConfig(effort, mcpEndpoint, mcpToken string) json.RawMessage {
	return buildCodexThreadConfigWithShellEnv(effort, mcpEndpoint, mcpToken, nil)
}

// recordToolConfig remembers which tool environment one thread was configured
// with.
func (s *Service) recordToolConfig(sessionID, threadID, sig string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	s.envProbes.toolEnvMu.Lock()
	if s.envProbes.toolConfigBySession == nil {
		s.envProbes.toolConfigBySession = make(map[string]string)
	}
	s.envProbes.toolConfigBySession[sid] = strings.TrimSpace(threadID) + "|" + sig
	s.envProbes.toolEnvMu.Unlock()
}

// toolConfigCurrent reports whether the loaded thread already carries the
// current tool environment for this session.
func (s *Service) toolConfigCurrent(sessionID, threadID, sig string, shellEnv map[string]string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return true
	}
	s.envProbes.toolEnvMu.Lock()
	got, ok := s.envProbes.toolConfigBySession[sid]
	s.envProbes.toolEnvMu.Unlock()
	if !ok {
		return shellEnv["KONG_ZSH_RESOURCE_MARKER"] == "" && s.borrowedProject(sid) == nil
	}
	return got == strings.TrimSpace(threadID)+"|"+sig
}

// resetThreadToolConfigs forgets which threads already carry a tool
// environment. A recycled app-server process has no loaded threads, so every
// session must be configured again before its next turn.
func (s *Service) resetThreadToolConfigs() {
	s.envProbes.toolEnvMu.Lock()
	s.envProbes.toolConfigBySession = make(map[string]string)
	s.envProbes.toolEnvMu.Unlock()
}

// StartTurn ensures a backing Codex thread exists/resumes, records prompt defaults, and starts a turn.
func (s *Service) StartTurn(ctx context.Context, sessionID, prompt, model, effort string) (agentproto.Session, string, error) {
	return s.StartTurnWithOptions(ctx, sessionID, prompt, agentproto.TurnOptions{Model: model, ReasoningEffort: effort})
}

// StartTurnWithSandbox ensures a backing thread exists/resumes with runtime policy applied and starts a turn.
func (s *Service) StartTurnWithSandbox(ctx context.Context, sessionID, prompt, model, effort, runtimeMode string) (agentproto.Session, string, error) {
	return s.StartTurnWithOptions(ctx, sessionID, prompt, agentproto.TurnOptions{Model: model, ReasoningEffort: effort, RuntimeMode: runtimeMode})
}
