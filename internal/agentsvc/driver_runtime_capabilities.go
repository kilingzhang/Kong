//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md
package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"time"
)

// ChatGPTAuthTokensRefreshParams carries vendor-free ChatGPT OAuth refresh parameters.
type ChatGPTAuthTokensRefreshParams struct {
	Reason            string
	PreviousAccountID string
}

// ChatGPTAuthTokensRefreshResult carries refreshed ChatGPT OAuth tokens back to a driver.
type ChatGPTAuthTokensRefreshResult struct {
	AccessToken      string
	ChatGPTAccountID string
	ChatGPTPlanType  *string
}

// AuthTokensRefreshHandler supplies fresh ChatGPT OAuth tokens when requested by a driver.
type AuthTokensRefreshHandler func(ctx context.Context, params ChatGPTAuthTokensRefreshParams) (ChatGPTAuthTokensRefreshResult, error)

// AttestationHandler supplies a client attestation token when requested by a driver.
type AttestationHandler func(ctx context.Context) (string, error)

// DynamicToolHandler handles a server->client dynamic tool call request programmatically.
type DynamicToolHandler func(ctx context.Context, sessionID, callID, tool string, arguments any) (text string, success bool, err error)

// HostManagedTurnSession marks an embedded ProviderSession whose turn lifecycle is driven
// directly by Service's in-process runtime (currently Antigravity ACP) rather than
// Service's shared persistAndDispatchDriverTurn / handleDriverSessionEvent pipeline.
type HostManagedTurnSession interface {
	UsesHostManagedTurnLifecycle() bool
}

func usesHostManagedTurnLifecycle(ps ProviderSession) bool {
	if ps == nil {
		return false
	}
	hm, ok := ps.(HostManagedTurnSession)
	return ok && hm.UsesHostManagedTurnLifecycle()
}

// ThreadSampleRequest configures a side-effect-free thread/sample text request on a driver.
type ThreadSampleRequest struct {
	RequestID      string
	SessionID      string
	ThreadID       string
	ExpectedTurnID string
	Prompt         string
	Effort         string
	Cwd            string
	Model          string
}

// ThreadSampleResult holds the decoded result from SamplingDriver.SampleThreadText.
type ThreadSampleResult struct {
	ResponseID   string
	SourceTurnID string
	Text         string
}

// SubagentThreadHeader carries vendor-free metadata read from a child subagent thread.
type SubagentThreadHeader struct {
	ThreadID       string
	ParentThreadID string
	Name           string
	Path           string
	AgentPath      string
	Role           string
	Nickname       string
	Model          string
	Effort         string
	Status         string
	ModelProvider  string
}

// CodexRateLimitWindowData carries raw quota window values from a provider account probe.
type CodexRateLimitWindowData struct {
	WindowDurationMins int64
	UsedPercent        float64
	ResetsAt           *int64
}

// CodexRateLimitCreditsData carries raw credits balance fields from a rate-limit snapshot.
type CodexRateLimitCreditsData struct {
	HasCredits bool
	Unlimited  bool
	Balance    string
}

// CodexResetCreditsData carries reset-credit availability and expiry timestamps.
type CodexResetCreditsData struct {
	AvailableCount int
	NextExpiresAt  *int64
}

// CodexRateLimitsData transports vendor-free Codex quota/account snapshot data to Service.
type CodexRateLimitsData struct {
	DriverID                   string
	Probed                     bool
	HasSnapshot                bool
	CheckedAt                  time.Time
	AuthMode                   string
	AccountID                  string
	Email                      string
	WorkspaceName              string
	PlanType                   string
	Primary                    *CodexRateLimitWindowData
	Secondary                  *CodexRateLimitWindowData
	IndividualRemainingPercent *float64
	IndividualResetsAt         *int64
	Credits                    *CodexRateLimitCreditsData
	ResetCredits               *CodexResetCreditsData
	SubscriptionSharing        bool
	Error                      string
}

// DaemonStatusProvider exposes shared daemon process health, cached status, and protocol profile.
type DaemonStatusProvider interface {
	DaemonStatus(ctx context.Context) agentproto.DaemonStatus
	CachedDaemonStatus() agentproto.DaemonStatus
	ProtocolProfile() agentproto.CodexProtocolProfile
	EnsureProcessReady(ctx context.Context) error
	IsThreadLoaded(threadID string) bool
}

// ProcessRecycleController coordinates binary upgrade recycle checks with a driver's shared process.
type ProcessRecycleController interface {
	RunningProcessInfo() (running bool, binPath string, forceRecycle bool)
	NotifyBinaryPathChanged(binPath string, resolveFailed, forceRecycle bool) bool
	RecycleIdleProcess(onlyIfInside string) (recycled bool, deferred bool)
	HasPendingRecycle() bool
}

// HistoryPageProvider supplies paginated older turns and single-turn detail hydration.
type HistoryPageProvider interface {
	LoadOlderTurns(ctx context.Context, sess agentproto.Session, proj agentproto.Project, beforeTurnID string, budget int) (agentproto.OlderTurnsResult, error)
	LoadSingleHydratedTurn(ctx context.Context, sess agentproto.Session, proj agentproto.Project, turnID, itemID string, textCap, outputCap int) (agentproto.HydrateTurn, bool, error)
}

// SessionRollbackDriver rewinds upstream thread turns by count or target turn ID.
type SessionRollbackDriver interface {
	RollbackSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, numTurns uint32) (agentproto.HydrateResult, error)
	RevertSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, beforeTurnID string) (agentproto.HydrateResult, error)
	RewindNativeThread(ctx context.Context, sess agentproto.Session, proj agentproto.Project, beforeTurnID string, numTurns uint32) bool
}

// WorkspaceFileSearcher executes native driver workspace fuzzy file search.
type WorkspaceFileSearcher interface {
	SearchFiles(ctx context.Context, roots []string, query string, limit int) ([]agentproto.FuzzyFileHit, error)
}

// SkillRootsSyncDriver synchronizes active extension skill directories with a live driver process.
type SkillRootsSyncDriver interface {
	SyncExtensionSkillRoots(ctx context.Context, roots []string)
}

// SkillsReloadProvider lists per-project or union skills with explicit reload control.
type SkillsReloadProvider interface {
	ListProjectSkillsReload(ctx context.Context, cwd string, forceReload bool) ([]agentproto.SkillMeta, error)
	ListUnionProjectSkills(ctx context.Context, proj agentproto.Project, forceReload bool) ([]agentproto.SkillMeta, error)
}

// SamplingDriver executes and cancels side-effect-free thread text sampling (titles, prompt suggestions, handoffs).
type SamplingDriver interface {
	SampleThreadText(ctx context.Context, req ThreadSampleRequest) (ThreadSampleResult, error)
	CancelThreadSample(reqID string)
	LatestCompletedTurnID(ctx context.Context, sess agentproto.Session, proj agentproto.Project) (string, error)
}

// SessionLifecycleObserver mirrors session rename, archive, unarchive, and deletion upstream on supported drivers.
type SessionLifecycleObserver interface {
	OnSessionRenamed(ctx context.Context, sess agentproto.Session, title string)
	OnSessionArchived(ctx context.Context, sess agentproto.Session)
	OnSessionUnarchived(ctx context.Context, sess agentproto.Session)
	OnSessionDeleted(ctx context.Context, sess agentproto.Session)
}

// SubagentTurnController interrupts child subagent turns and fetches subagent thread headers.
type SubagentTurnController interface {
	InterruptChildThreadTurn(ctx context.Context, threadID, turnID string) error
	ReadSubagentThreadHeader(ctx context.Context, childThreadID string) (SubagentThreadHeader, bool)
}

// ResourceAbortDriver aborts an overloaded session's active turn, background terminals, and verifies resumability.
type ResourceAbortDriver interface {
	AbortSessionResources(ctx context.Context, sessionID, threadID, turnID string) error
	VerifyThreadResumable(ctx context.Context, sess agentproto.Session, proj agentproto.Project) error
}

// AccountRateLimitsProvider probes account rate limits and redeems reset credits without leaking SDK types.
type AccountRateLimitsProvider interface {
	ProbeAccountRateLimits(ctx context.Context, refresh bool) CodexRateLimitsData
	ConsumeResetCredit(ctx context.Context, requestID string) (string, error)
}

// RolloutPathResolver resolves the live JSONL rollout file path for a native thread ID.
type RolloutPathResolver interface {
	ResolveThreadRolloutPath(ctx context.Context, threadID string) (string, bool)
}

// CompactionHistoryDriver injects synthetic Responses API compaction items upstream.
type CompactionHistoryDriver interface {
	InjectCompactionItems(ctx context.Context, threadID string, items []json.RawMessage) error
}

// CachedUsageLimitsProvider supplies cached or synthetic provider account usage windows (e.g. Claude, Fake).
type CachedUsageLimitsProvider interface {
	CachedUsageLimits() []kongproto.ProviderAccountLimits
}

// UsageLimitsProber supplies official live provider account usage windows on demand (e.g. Antigravity).
type UsageLimitsProber interface {
	ProbeUsageLimits(ctx context.Context, refresh bool) []kongproto.ProviderAccountLimits
}

// InstanceConfigDirResolver exposes per-instance config directories stored by a provider driver.
type InstanceConfigDirResolver interface {
	ResolveConfigDirForInstance(instanceID string) string
	AllConfigDirs() []string
}

// SessionTitleGenerator generates a concise session title from persisted conversation turns.
type SessionTitleGenerator interface {
	GenerateSessionTitle(ctx context.Context, sess agentproto.Session, force bool) (string, error)
}

// ResumeAnchorProvider resolves the native resume UUID anchor corresponding to keptTurnCount turns.
type ResumeAnchorProvider interface {
	ResolveResumeSessionAt(sess agentproto.Session, keptTurnCount int) string
}

// ProbeCacheInvalidator clears cached probe state when external extensions or skills change.
type ProbeCacheInvalidator interface {
	InvalidateProbeCache()
}

// BinaryChangeObserver reacts when the managed CLI binary configuration, path, or state changes.
type BinaryChangeObserver interface {
	OnExternalCLIBinaryChanged()
	OnExternalCLIBinaryStateChanged(st agentproto.ProviderBinaryState)
}

// TurnSettledObserver reacts after a session turn completes (e.g. arming idle compaction).
type TurnSettledObserver interface {
	OnTurnSettled(sess agentproto.Session)
}

// ThreadGoalDriver manages session goal persistence/sync on native driver threads.
type ThreadGoalDriver interface {
	GetThreadGoal(ctx context.Context, sess agentproto.Session) (*agentproto.GoalState, error)
	SetThreadGoal(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ThreadGoalSetOptions) (*agentproto.GoalState, string, error)
	ClearThreadGoal(ctx context.Context, sess agentproto.Session) error
}

// ThreadItemInjector appends raw Responses API items upstream onto a driver thread.
type ThreadItemInjector interface {
	InjectThreadItems(ctx context.Context, sess agentproto.Session, proj agentproto.Project, items []json.RawMessage) (string, error)
}

// ReviewStarter launches a native inline code review turn on a session thread.
type ReviewStarter interface {
	StartReview(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ReviewStartOptions) (agentproto.Session, string, error)
}

// SessionBackgroundSnapshot carries a driver's active detached background-task state for one session.
type SessionBackgroundSnapshot struct {
	Count          int
	StalledSinceMs int64
	WakeupPending  bool
	Stall          *agentproto.SessionStallState
}

// BackgroundWorkProvider exposes driver-owned detached background work and pending-wakeup polling.
type BackgroundWorkProvider interface {
	HasBackgroundWorkForSession(sessionID string, now time.Time) bool
	BackgroundStateForSession(sessionID string, now time.Time) SessionBackgroundSnapshot
	BackgroundStatesBySession() map[string]SessionBackgroundSnapshot
	ActiveSessions(now time.Time) []string
	EnsurePendingWakeupQueueWatcher(sessionID string)
}

// DriverHistoryHook overlays detached tool outputs, repairs hydrated token usage, and clears driver thread caches on rewind.
type DriverHistoryHook interface {
	OverlayDetachedToolOutputs(threadID string, turns []agentproto.HydrateTurn)
	HealHydratedTokenUsage(sess agentproto.Session, turns []agentproto.HydrateTurn)
	OnThreadRewound(oldThreadID string)
}

// PendingRequestObserver reacts when an interactive pending request is answered for a session.
type PendingRequestObserver interface {
	OnAnsweredInputRecorded(req agentproto.PendingRequest, item agentproto.TurnItem)
}

// TurnStallTaskLogStat captures stat info observed for an active turn's log file or command output.
type TurnStallTaskLogStat struct {
	Size        int64
	ModTimeNano int64
}

// TurnStallProbeResult reports active-turn activity observed by TurnStallInspector.
type TurnStallProbeResult struct {
	IsAntigravity         bool
	HasOpenNonDaemonTools bool
	ActiveCommand         string
	Grew                  bool
	InitialModTime        time.Time
	LogPaths              map[string]string
	LogStats              map[string]TurnStallTaskLogStat
	ChildSteps            map[string]int64
}

// TurnStallInspector lets turnStallMonitor inspect driver-managed active turns without touching driver internals.
type TurnStallInspector interface {
	ProbeActiveTurnActivity(sessionID string, cachedPaths map[string]string, cachedStats map[string]TurnStallTaskLogStat, cachedChildren map[string]int64, now time.Time) TurnStallProbeResult
	TimeoutActiveTurn(sessionID, turnID, kind, reason string) bool
	ExtendDetachedTools(sessionID string, now time.Time, d time.Duration) bool
}

// ThreadLoadedChecker reports whether a native thread ID is currently loaded in a driver runtime.
type ThreadLoadedChecker interface {
	IsThreadLoaded(threadID string) bool
}

// CustomConnAntigravityDriver marks an Antigravity driver initialized with a test/custom transport factory.
type CustomConnAntigravityDriver interface {
	HasCustomConnFactory() bool
}
