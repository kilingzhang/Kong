//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	_ "kong/internal/fdlimit"
	"kong/internal/kongdb"
	"kong/internal/resourcediag"
	"kong/internal/usagesvc"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	hydrateBudgetBytes      = 450 * 1024
	turnRPCWaitTimeout      = 30 * time.Second
	maxModelListPages       = 10
	autoTitleMaxRunes       = 44
	maxItemOutputBytes      = 64 * 1024
	maxHydrateItemTextBytes = 256 * 1024
	maxPullItemTextBytes    = 8 * 1024 * 1024
	maxPullItemOutputBytes  = 512 * 1024
	itemDetailChunkDefault  = 384 * 1024
	itemDetailChunkMax      = 512 * 1024
)

// Options configures a Codex service instance owned by kongd.
//
//archlint:allow ARCH-STATE public service dependency-injection configuration
type Options struct {
	StateDir      string
	DB            *kongdb.DB
	Version       string
	ServerVersion string
	// ServerSocketPath and ServerEndpoint let managed children reach the
	// server instance that spawned them, even when it was started by hand
	// with an isolated state directory instead of inheriting KONG_SERVER*.
	ServerSocketPath                string
	ServerEndpoint                  string
	OnIndexChanged                  func(IndexSnapshot)
	OnSessionArchived               func(sessionID string)
	OnSessionEvent                  func(SessionEvent)
	OnTitleEvent                    func(TitleEvent)
	OnBinaryStateChanged            func(CodexBinaryState)
	OnCodexStatusChanged            func(DaemonStatus)
	OnAntigravityBinaryStateChanged func(CodexBinaryState)
	OnAntigravityStatusChanged      func(AntigravityStatus)
	OnClaudeStatusChanged           func(ClaudeStatus)
	ClaudeProbeFunc                 ClaudeProbeFunc
	OnExternalCLIBinaryStateChanged func(CodexBinaryState)
	OnKongCLIStateChanged           func(KongCLICommandState)
	OnRateLimitsUpdated             func(usagesvc.ProviderAccountLimits)
	OnScheduledTasksChanged         func(ScheduledTaskListResult)
	OnDraftChanged                  func(DraftEvent)
	WebhookBaseURLFunc              func() string
	// ResourceEvent observes provider process and work lifecycle transitions.
	// The callback should return promptly.
	ResourceEvent   func(resourcediag.Event)
	ResourceMarkers *resourcediag.SessionMarkers
	// ResourceToolHelper points to the Kong CLI for short-lived native helpers.
	ResourceToolHelper string

	// Diag receives low-noise records about hydration and turn outcomes so a
	// field report can explain sessions that render empty. Fields must never
	// carry user message text, only ids, kinds, counts, and status strings.
	Diag                            func(category, event string, fields map[string]any)
	ReleaseFeedURL                  string
	AntigravityReleaseFeedURL       string
	NPMRegistryURL                  string
	ClaudeReleasesURL               string
	ExternalInstallCommands         map[string][]string
	KongCLIHomeDir                  string
	KongCLIBundledExecutable        string
	BinaryAutoCheckStartupDelay     time.Duration
	BinaryAutoCheckIntervalOverride time.Duration
	HTTPClient                      *http.Client
	PurePATHOnly                    bool
	// ProcessFactory overrides spawning `codex app-server` (primarily for unit tests).
	ProcessFactory func(ctx context.Context) (*appserver.Process, string, error)
	// AntigravityConnFactory overrides spawning `agy acp` (primarily for deterministic unit/UI tests).
	AntigravityConnFactory AntigravityConnFactory
	// Optional multi-engine drivers, HookChain, MCPGateway, and WorktreeManager wired by kongd.
	Drivers    map[string]ProviderDriver
	HookChain  HookChain
	MCPGateway MCPGateway
	Worktrees  WorktreeManager
	// AntigravityMCPProvider resolves capability-negotiated per-session MCP servers for conversational Antigravity sessions.
	AntigravityMCPProvider AntigravityMCPProvider
	// Now optionally overrides the wall clock for deterministic tests.
	Now func() time.Time
	// Locale optionally returns the current UI BCP 47 locale tag (for example "zh-Hans" or "en")
	// used for localized automatic prompts. Empty defaults to the catalog source locale ("en").
	Locale func() string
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
	completedTurnIDs   map[string]bool
	diagnosisID        string
}

// Service manages Codex projects, sessions, lazy shared app-server lifecycle,
// and real-time streamed turn events for kongd.
type Service struct {
	db                 *kongdb.DB
	store              *Store
	stateDir           string
	batcher            *DeltaBatcher
	version            string
	now                func() time.Time
	callbacks          serviceEventCallbacks
	diag               func(category, event string, fields map[string]any)
	resourceEvent      func(resourcediag.Event)
	resourceMarkers    *resourcediag.SessionMarkers
	resourceToolHelper string
	resourceActionsMu  sync.RWMutex
	resourceActions    ResourceProtectionActions
	locale             func() string
	firstMessages      firstUserMessageCache
	bgSearch           bgSearchRecoveryState
	closed             bool
	serverSocketPath   string
	serverEndpoint     string
	envProbes          serviceProbeState
	codex              codexRuntimeState
	agy                antigravityState
	claude             claudeRuntimeState
	extCLI             extCLIRuntimeState
	kongCLI            kongCLIState
	turnRT             turnRuntimeState
	dismissedWarnings  map[string]bool
	hooks              hookRegistryState
	profiles           *ProfileRegistry
	providers          providerSessionPool
	sched              schedCoordinatorState
	reqs               pendingRequestStore
	tokens             tokenTelemetryState
	streams            itemStreamState
	queue              turnQueueState
	subagents          subagentRuntimeState
	skills             skillCatalogCache
	extInbox           *extensionSessionInbox
	httpClient         *http.Client
	localHist          localHistoryStore
	archiveSweep       archiveSweepState
	drafts             *draftStore
	schedTasks         *scheduledTaskManager
	wt                 worktreeServiceState
}

// New constructs a Service backed by persistent metadata in <opts.StateDir>/kong.db.
func New(opts Options) (*Service, error) {
	var db *kongdb.DB
	if opts.DB != nil {
		db = opts.DB.Clone()
	} else if strings.TrimSpace(opts.StateDir) != "" {
		opened, err := kongdb.OpenStateDir(opts.StateDir)
		if err != nil {
			return nil, err
		}
		db = opened
	}
	store, err := NewStoreWithDB(db)
	if err != nil {
		if db != nil {
			_ = db.Close()
		}
		return nil, err
	}
	if opts.Now != nil {
		store.now = opts.Now
	}
	// A fresh process owns none of the previous process's foreground or background work.
	_, _ = store.RecoverRunningSessions()
	dismissedWarnings := make(map[string]bool)
	for _, key := range store.DismissedWarningKeys() {
		dismissedWarnings[key] = true
	}
	configuredVer := strings.TrimSpace(opts.ServerVersion)
	initialProfile := BuildProtocolProfile(ParseCodexServerVersion("", configuredVer))
	svc := &Service{
		db:                 db,
		store:              store,
		stateDir:           opts.StateDir,
		version:            strings.TrimSpace(opts.Version),
		now:                opts.Now,
		drafts:             newDraftStoreWithDB(db, opts.Now),
		diag:               opts.Diag,
		resourceEvent:      opts.ResourceEvent,
		resourceMarkers:    opts.ResourceMarkers,
		resourceToolHelper: opts.ResourceToolHelper,
		locale:             opts.Locale,
		serverSocketPath:   strings.TrimSpace(opts.ServerSocketPath),
		serverEndpoint:     strings.TrimSpace(opts.ServerEndpoint),
		codex:              newCodexRuntimeState(opts, configuredVer, initialProfile),
		agy:                newAntigravityState(opts),
		claude:             newClaudeRuntimeState(opts),
		extCLI:             newExtCLIRuntimeState(opts),
		kongCLI:            newKongCLIState(opts),
		extInbox:           newExtensionSessionInbox(),
		dismissedWarnings:  dismissedWarnings,
		httpClient:         opts.HTTPClient,
		profiles:           NewProfileRegistry(store.Profiles()...),
		callbacks: serviceEventCallbacks{
			onIndexChanged:          opts.OnIndexChanged,
			onSessionArchived:       opts.OnSessionArchived,
			onSessionEvent:          opts.OnSessionEvent,
			onTitleEvent:            opts.OnTitleEvent,
			onDraftChanged:          opts.OnDraftChanged,
			onRateLimitsUpdated:     opts.OnRateLimitsUpdated,
			onScheduledTasksChanged: opts.OnScheduledTasksChanged,
			webhookBaseURLFn:        opts.WebhookBaseURLFunc,
		},
		envProbes: serviceProbeState{
			toolConfigBySession:             make(map[string]string),
			binaryAutoCheckStartupDelay:     opts.BinaryAutoCheckStartupDelay,
			binaryAutoCheckIntervalOverride: opts.BinaryAutoCheckIntervalOverride,
			purePATHOnly:                    opts.PurePATHOnly || os.Getenv("KONG_CODEX_PURE_PATH") == "1",
		},
		turnRT: turnRuntimeState{
			activeTurnBySession:   make(map[string]string),
			startingTurnBySession: make(map[string]*pendingTurnStart),
			turnStartedAt:         make(map[turnKey]time.Time),
			thoughtStartedAt:      make(map[itemKey]time.Time),
			liveFileChanges:       make(map[itemKey][]FileChangeMeta),
			runningCompactions:    make(map[turnKey][]string),
			stepTimingBySession:   make(map[string]*stepTimingState),
			turnDiffBySession:     make(map[string]string),
			warningsBySession:     make(map[string][]string),
			dismissedWarnBySess:   make(map[string]map[string]bool),
			modelRerouteBySession: make(map[string]string),
			promptSuggestions:     make(map[string]PromptSuggestion),
			inFlightSamples:       make(map[string]*inFlightPromptSample),
			titleSamples:          make(map[string]*inFlightTitleSample),
			titleAttempts:         make(map[string]int),
		},
		reqs: pendingRequestStore{
			pendingReqs: make(map[string]*pendingRequestEntry),
		},
		tokens: tokenTelemetryState{
			tokenUsageBySession:       make(map[string]TokenUsageSnapshot),
			preCompactTokensBySession: make(map[string]int64),
		},
		streams: itemStreamState{
			itemMetaBySess:             make(map[string]map[string]trackedItemMeta),
			pendingCompactToItemBySess: make(map[string]string),
			injectedDevItemsBySess:     make(map[string][]json.RawMessage),
			awaitingContextRestore:     make(map[string]bool),
			steeredMarkers:             make(map[string][]steeredTurnMarker),
			answeredInputsBySess:       make(map[string][]AnsweredInputRecord),
			streamBySession:            make(map[string]*sessionStreamState),
		},
		queue: turnQueueState{
			queuedBySession:   make(map[string][]QueuedTurn),
			drainingBySession: make(map[string]bool),
		},
		subagents: subagentRuntimeState{
			parentThreadByChild: make(map[string]string),
		},
		hooks: hookRegistryState{
			dynamicTools:          make(map[string]DynamicToolHandler),
			switcher:              NewProviderSwitchService(),
			drivers:               make(map[string]ProviderDriver),
			hookChain:             opts.HookChain,
			mcpGateway:            opts.MCPGateway,
			worktreeMgr:           opts.Worktrees,
			recentCommandsBySess:  make(map[string][]CommandSummary),
			touchedFilesBySess:    make(map[string][]string),
			maxSchedContinuations: defaultMaxSchedulerContinuations,
		},
		bgSearch: bgSearchRecoveryState{
			searchInFlight: make(map[string]*inFlightFileSearch),
		},
		providers: providerSessionPool{
			providerSessions: make(map[string]*managedProviderSession),
		},
		sched: schedCoordinatorState{
			turnTrackBySess: make(map[string]*activeTurnTracking),
			schedLoopCount:  make(map[string]int),
		},
		wt: worktreeServiceState{
			worktreeLaunches: make(map[string]*worktreeLaunchState),
		},
	}
	svc.wt.worktreeSetupTracker = NewWorktreeSetupTracker(func(sessionID string, snap *WorktreeSetupSnapshot) {
		svc.wt.worktreeLaunchMu.Lock()
		cb := svc.wt.onWorktreeSetupChanged
		svc.wt.worktreeLaunchMu.Unlock()
		if cb != nil {
			cb(sessionID, snap)
		}
	})
	svc.sched.schedCtx, svc.sched.schedCancel = context.WithCancel(context.Background())
	svc.restoreProtectedQueues()
	svc.hooks.drivers[DriverCodex] = newBuiltinCodexDriver(svc)
	svc.hooks.drivers[DriverAntigravity] = NewAntigravityDriver(svc)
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
	svc.batcher = NewDeltaBatcher(func(ev SessionEvent) {
		svc.deliverSessionEvent(ev)
	})
	svc.initBinaryManager()
	svc.initCodexModelsCache()
	svc.initAntigravityBinaryManager()
	svc.initAntigravityRuntimeManager()
	svc.initClaudeRuntime()
	svc.initExternalCLIManager()
	svc.initExperimentalConfig()
	svc.initAutoArchivePolicy()
	svc.initScheduledTasks()
	return svc, nil
}

// Index returns the current active project and session snapshot.
func (s *Service) Index() IndexSnapshot {
	return s.withPendingCounts(s.store.Snapshot())
}

// AddProject registers a workspace directory in the local project index.
func (s *Service) AddProject(name, rootPath string) (Project, IndexSnapshot, error) {
	proj, snap, created, err := s.store.AddProject(name, rootPath)
	if err != nil {
		return Project{}, IndexSnapshot{}, err
	}
	snap = s.withPendingCounts(snap)
	if created {
		s.notifyIndexChanged(snap)
	}
	return proj, snap, nil
}

// RemoveProject archives a project and its sessions from active views.
func (s *Service) RemoveProject(projectID string) (IndexSnapshot, error) {
	snap, err := s.store.RemoveProject(projectID)
	if err != nil {
		return IndexSnapshot{}, err
	}
	activeSessions := make(map[string]struct{}, len(snap.Sessions))
	for _, sess := range snap.Sessions {
		activeSessions[sess.ID] = struct{}{}
	}
	s.cancelPendingWhere("cancelled", false, func(r PendingRequest) bool {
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
func (s *Service) SetProjectPinned(projectID string, pinned bool) (Project, IndexSnapshot, error) {
	proj, snap, err := s.store.SetProjectPinned(projectID, pinned)
	if err != nil {
		return Project{}, IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return proj, snap, nil
}

// SetProjectScripts updates the configured scripts of an active project and broadcasts the updated snapshot.
func (s *Service) SetProjectScripts(projectID string, scripts []ProjectScript) (Project, IndexSnapshot, error) {
	proj, snap, err := s.store.SetProjectScripts(projectID, scripts)
	if err != nil {
		return Project{}, IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return proj, snap, nil
}

// SetSessionPinned pins or unpins an active session and broadcasts the updated snapshot.
func (s *Service) SetSessionPinned(sessionID string, pinned bool) (Session, IndexSnapshot, error) {
	sess, snap, err := s.store.SetSessionPinned(sessionID, pinned)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if sess.ScheduledTaskID != "" {
		s.rescheduleScheduledTasks()
	}
	s.notifyIndexChanged(snap)
	return sess, snap, nil
}

// SetSessionSettled marks or clears a session's settled state and broadcasts the snapshot.
func (s *Service) SetSessionSettled(sessionID string, settled bool) (Session, IndexSnapshot, error) {
	sess, snap, err := s.store.SetSessionSettled(sessionID, settled)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	s.rescheduleAutoArchive()
	if sess.ScheduledTaskID != "" {
		s.rescheduleScheduledTasks()
	}
	s.notifyIndexChanged(snap)
	return sess, snap, nil
}

// MovePinnedSession reorders a pinned session within the pinned section and broadcasts the snapshot.
func (s *Service) MovePinnedSession(sessionID string, delta int) (Session, IndexSnapshot, error) {
	sess, snap, err := s.store.MovePinnedSession(sessionID, delta)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return sess, snap, nil
}

// CreateSession creates a new idle Codex session under projectID.
func (s *Service) CreateSession(projectID, title, model, effort string) (Session, IndexSnapshot, error) {
	return s.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID:       projectID,
		Title:           title,
		Model:           model,
		ReasoningEffort: effort,
	})
}

// CreateSessionWithSandbox creates a new idle session under projectID with an initial RuntimeMode.
func (s *Service) CreateSessionWithSandbox(projectID, title, model, effort, runtimeMode string) (Session, IndexSnapshot, error) {
	return s.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID:       projectID,
		Title:           title,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     runtimeMode,
	})
}

// CreateSessionWithOptions creates a new idle session with explicit role & runtime options.
func (s *Service) CreateSessionWithOptions(opts CreateSessionOptions) (Session, IndexSnapshot, error) {
	sess, snap, err := s.store.CreateSessionWithOptions(opts)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return sess, snap, nil
}

// FindSession looks up an active session and its parent project.
func (s *Service) FindSession(sessionID string) (Session, Project, bool) {
	return s.store.FindSession(sessionID)
}

// EnsureCreationSession ensures the isolated Creation Mode system project and active creation session exist.
func (s *Service) EnsureCreationSession(projectName, repoDir, title string, createNew bool) (Project, Session, IndexSnapshot, error) {
	proj, snap, err := s.store.EnsureCreationProject(projectName, repoDir)
	if err != nil {
		return Project{}, Session{}, IndexSnapshot{}, err
	}
	if !createNew {
		if existing, ok := s.store.FindLatestSessionByRole(SessionRoleCreation); ok && existing.ProjectID == proj.ID {
			s.notifyIndexChanged(snap)
			return proj, existing, snap, nil
		}
	}
	sess, snap2, err := s.store.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     title,
		Role:      SessionRoleCreation,
	})
	if err != nil {
		return Project{}, Session{}, IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap2)
	return proj, sess, snap2, nil
}

// RenameSession updates a session's display title locally and upstream if backed by a thread.
func (s *Service) RenameSession(ctx context.Context, sessionID, title string) (Session, IndexSnapshot, error) {
	cleanTitle := strings.TrimSpace(title)
	if cleanTitle == "" {
		return Session{}, IndexSnapshot{}, errors.New("session title must not be empty")
	}
	// A manual rename wins over any title sample still in flight.
	s.cancelSessionTitleSample(sessionID)
	sess, snap, err := s.store.UpdateSession(sessionID, func(st *Session) {
		st.Title = cleanTitle
		st.TitleAuto = false
		st.TitlePending = false
	})
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID != "" && sess.EffectiveEngine() == EngineCodex {
		if proc, _, ok := s.currentProc(); ok {
			rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, _ = proc.Client.Thread.SetName(rpcCtx, protocol.ThreadSetNameParams{
				ThreadID: threadID,
				Name:     cleanTitle,
			})
			cancel()
		}
	} else if sess.EffectiveEngine() == EngineClaude {
		type claudeRenameSession interface {
			RenameSession(ctx context.Context, title string) error
		}
		if ps := s.activeProviderSession(sess.ID); ps != nil {
			if rs, ok := ps.(claudeRenameSession); ok {
				rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				_ = rs.RenameSession(rpcCtx, cleanTitle)
				cancel()
			}
		}
	}
	s.notifyIndexChanged(snap)
	s.emitEvent(SessionEvent{
		Type:      "thread_name_updated",
		SessionID: sess.ID,
		ThreadID:  threadID,
		Title:     cleanTitle,
	})
	return sess, snap, nil
}

// ArchiveSession marks a session archived locally and archives the upstream Codex thread if running.
func (s *Service) ArchiveSession(ctx context.Context, sessionID string) (IndexSnapshot, error) {
	for _, childID := range s.store.ChildSessionIDs(sessionID) {
		if _, err := s.ArchiveSession(ctx, childID); err != nil && !errors.Is(err, ErrSessionNotFound) {
			return IndexSnapshot{}, err
		}
	}
	nowMs := s.currentTime().UnixMilli()
	pausedGoal := false
	sess, snap, err := s.store.UpdateSession(sessionID, func(st *Session) {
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
		if g := st.Schedulers.Goal; g != nil && NormalizeThreadGoalStatus(g.Status) == "active" {
			g.Status = "paused"
			g.UpdatedAt = nowMs / 1000
			pausedGoal = true
		}
	})
	if err != nil {
		return IndexSnapshot{}, err
	}
	if pausedGoal {
		s.EmitGoalState(sessionID, sess.Schedulers.Goal)
	}
	s.cancelPendingRequestsForSession(sessionID, "cancelled")
	s.clearActiveTurn(sessionID)
	s.clearTurnCycleStartedAt(sessionID)
	s.closeLiveProviderSession(sessionID)
	s.takeTurnTracking(sessionID)
	s.clearTurnSlotState(sessionID)
	s.resetSchedulerLoopCount(sessionID)
	if gw := s.Gateway(); gw != nil {
		gw.RevokeSession(sessionID)
	}
	if hc := s.HookChain(); hc != nil {
		hc.ResetSessionWatermarks(sessionID)
	}
	s.clearSessionRuntimeMeta(sessionID)
	s.clearSessionExtraRuntime(sessionID)
	s.clearSessionStreamState(sessionID)
	s.cleanupSessionMediaDir(sessionID)
	s.envProbes.toolEnvMu.Lock()
	delete(s.envProbes.toolConfigBySession, sessionID)
	s.envProbes.toolEnvMu.Unlock()
	if s.callbacks.onSessionArchived != nil {
		s.callbacks.onSessionArchived(sessionID)
	}
	if sess.EffectiveEngine() == EngineAntigravity {
		s.cleanupAntigravitySessionRuntime(ctx, sessionID, sess.ActiveNativeThreadID())
	} else if threadID := sess.ActiveNativeThreadID(); threadID != "" && sess.EffectiveEngine() == EngineCodex {
		if proc, _, ok := s.currentProc(); ok {
			rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, _ = proc.Client.Thread.Archive(rpcCtx, protocol.ThreadArchiveParams{
				ThreadID: threadID,
			})
			cancel()
		}
	}
	if s.resourceMarkers != nil {
		s.resourceMarkers.ForgetSession(sessionID)
	}
	if strings.TrimSpace(sess.WorktreePath) != "" && !sess.IsHiddenChild() {
		NewWorktreeCleanupService(s).OnSessionArchived(ctx, sess)
	}
	s.rescheduleAutoArchive()
	snap = s.withPendingCounts(s.store.Snapshot())
	s.notifyIndexChanged(snap)
	return snap, nil
}

// ProtocolProfile returns the negotiated Codex app-server protocol profile.
func (s *Service) ProtocolProfile() CodexProtocolProfile {
	s.codex.proc.mu.Lock()
	defer s.codex.proc.mu.Unlock()
	if s.codex.proc.serverProfile.Mode == "" {
		return BuildProtocolProfile(ParseCodexServerVersion("", s.codex.proc.configuredServerVersion))
	}
	return s.codex.proc.serverProfile
}

// CachedStatus returns a zero-subprocess Codex status snapshot from in-memory
// or disk-persisted model/account caches so UI model pickers populate immediately
// without waiting for codex app-server cold startup.
func (s *Service) CachedStatus(ctx context.Context) DaemonStatus {
	_ = ctx
	s.codex.proc.mu.Lock()
	running := s.codex.proc.proc != nil
	binPath := s.codex.proc.codexPath
	profile := s.codex.proc.serverProfile
	s.codex.proc.mu.Unlock()

	s.codex.catalog.mu.RLock()
	models := cloneModelOptions(s.codex.catalog.cachedModels)
	acct := s.codex.catalog.cachedAccount
	cachedPath := s.codex.catalog.cachedBinPath
	cachedVer := s.codex.catalog.cachedVersion
	s.codex.catalog.mu.RUnlock()

	if binPath == "" {
		binPath = cachedPath
	}
	ver := profile.Version.Raw
	if ver == "" {
		ver = cachedVer
	}
	return DaemonStatus{
		Running:       running,
		CodexPath:     binPath,
		ServerVersion: ver,
		ProtocolMode:  profile.Mode,
		Account:       acct,
		Models:        models,
	}
}

// Status reports shared Codex app-server health, account info, and available models.
func (s *Service) Status(ctx context.Context) DaemonStatus {
	proc, binPath, err := s.ensureProcess(ctx)
	if err != nil {
		s.codex.catalog.mu.RLock()
		cachedModels := cloneModelOptions(s.codex.catalog.cachedModels)
		cachedAcct := s.codex.catalog.cachedAccount
		s.codex.catalog.mu.RUnlock()
		return DaemonStatus{
			Running:   false,
			CodexPath: binPath,
			Account:   cachedAcct,
			Models:    cachedModels,
			Error:     err.Error(),
		}
	}
	profile := s.ProtocolProfile()
	status := DaemonStatus{
		Running:       true,
		CodexPath:     binPath,
		ServerVersion: profile.Version.Raw,
		ProtocolMode:  profile.Mode,
	}

	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if acctResp, err := proc.Client.Account.Get(rpcCtx, protocol.GetAccountParams{}); err == nil {
		status.Account = summarizeAccount(acctResp)
	} else {
		s.codex.catalog.mu.RLock()
		status.Account = s.codex.catalog.cachedAccount
		s.codex.catalog.mu.RUnlock()
	}
	models, err := listAllModels(rpcCtx, proc.Client)
	if err != nil && status.Error == "" {
		status.Error = err.Error()
		s.codex.catalog.mu.RLock()
		models = cloneModelOptions(s.codex.catalog.cachedModels)
		s.codex.catalog.mu.RUnlock()
	} else if err == nil {
		s.recordCodexStatusCache(status.CodexPath, status.ServerVersion, status.Account, models)
	}
	status.Models = models
	s.maybeBroadcastCodexStatus(status)
	return status
}

func codexResumeEffortConfig(effort string) json.RawMessage {
	return buildCodexThreadConfig(effort, "", "")
}

func buildCodexThreadConfig(effort, mcpEndpoint, mcpToken string) json.RawMessage {
	return buildCodexThreadConfigWithShellEnv(effort, mcpEndpoint, mcpToken, nil)
}

// buildCodexThreadConfigWithShellEnv adds the managed-tool environment for one
// session. Codex applies shell_environment_policy.set per thread, so each
// session's Kong server and project variables travel with its own thread
// instead of the shared app-server process.
func buildCodexThreadConfigWithShellEnv(effort, mcpEndpoint, mcpToken string, shellEnv map[string]string) json.RawMessage {
	cfg := make(map[string]any, 2)
	if eff := strings.TrimSpace(effort); eff != "" {
		cfg["model_reasoning_effort"] = eff
	}
	if ep := strings.TrimSpace(mcpEndpoint); ep != "" && strings.TrimSpace(mcpToken) != "" {
		cfg["mcp_servers"] = map[string]any{
			"kong-ctrlmcp": map[string]any{
				"url": ep,
				"http_headers": map[string]string{
					"Authorization": "Bearer " + strings.TrimSpace(mcpToken),
				},
			},
		}
	}
	if len(shellEnv) > 0 {
		set := make(map[string]string, len(shellEnv))
		for k, v := range shellEnv {
			set[k] = v
		}
		cfg["shell_environment_policy"] = map[string]any{"set": set}
	}
	if len(cfg) == 0 {
		return nil
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil
	}
	return b
}

// sessionToolConfig resolves the environment overrides for one session along
// with a stable signature of the result, so a thread that is already loaded
// gets resumed when its environment changed.
func (s *Service) sessionToolEnvironment(sessionID string) map[string]string {
	sid := strings.TrimSpace(sessionID)
	out := make(map[string]string, 6)
	if sid != "" {
		out["KONG_SESSION_ID"] = sid
		if session, proj, ok := s.store.FindSessionAny(sid); ok && strings.TrimSpace(proj.RootPath) != "" {
			out["KONG_PROJECT_ID"] = proj.ID
			out["KONG_PROJECT_ROOT"] = firstNonEmptyString(session.WorktreePath, proj.RootPath)
		}
	}
	if s.stateDir != "" {
		out["KONG_STATE_DIR"] = s.stateDir
	}
	if s.serverSocketPath != "" {
		out["KONG_SERVER_SOCK"] = s.serverSocketPath
	}
	if s.serverEndpoint != "" {
		out["KONG_SERVER"] = s.serverEndpoint
	}
	for k, v := range s.extensionAgentEnv() {
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

func (s *Service) sessionToolConfig(sessionID string) (map[string]string, string) {
	out := s.sessionToolEnvironment(sessionID)
	s.addCodexResourceMarker(out, strings.TrimSpace(sessionID))
	if len(out) == 0 {
		return nil, ""
	}
	keys := make([]string, 0, len(out))
	for k := range out {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(out[k])
		b.WriteByte(0)
	}
	return out, b.String()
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
		return shellEnv["KONG_ZSH_RESOURCE_MARKER"] == ""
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

func protocolSandboxConfig(mode string) (protocol.SandboxMode, protocol.SandboxPolicy, protocol.AskForApproval) {
	switch NormalizeRuntimeMode(mode) {
	case RuntimeModeReadOnly:
		return protocol.SandboxModeReadOnly, protocol.SandboxPolicyReadOnly{}, protocol.AskForApproval(protocol.ApprovalPolicyOnRequest)
	case RuntimeModeWorkspaceWrite:
		return protocol.SandboxModeWorkspaceWrite, protocol.SandboxPolicyWorkspaceWrite{}, protocol.AskForApproval(protocol.ApprovalPolicyOnRequest)
	default:
		return protocol.SandboxModeDangerFullAccess, protocol.SandboxPolicyDangerFullAccess{}, protocol.AskForApproval(protocol.ApprovalPolicyNever)
	}
}

// StartTurn ensures a backing Codex thread exists/resumes, records prompt defaults, and starts a turn.
func (s *Service) StartTurn(ctx context.Context, sessionID, prompt, model, effort string) (Session, string, error) {
	return s.StartTurnWithOptions(ctx, sessionID, prompt, TurnOptions{Model: model, ReasoningEffort: effort})
}

// StartTurnWithSandbox ensures a backing thread exists/resumes with runtime policy applied and starts a turn.
func (s *Service) StartTurnWithSandbox(ctx context.Context, sessionID, prompt, model, effort, runtimeMode string) (Session, string, error) {
	return s.StartTurnWithOptions(ctx, sessionID, prompt, TurnOptions{Model: model, ReasoningEffort: effort, RuntimeMode: runtimeMode})
}
