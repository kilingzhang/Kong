package agentchat

import (
	"kong/internal/agentproto"
	"sync"
	"time"
)

// PendingReplace represents a pending inline text replacement inside the composer input.
type PendingReplace struct {
	Start    int
	End      int
	Text     string
	HasPre   bool
	PreText  string
	PostText string
}

// PaneDraft captures the transient composer and request-deck state persisted across switches.
type PaneDraft struct {
	Draft                    string
	EngineOverride           string
	ModelOverride            string
	EffortOverride           string
	SandboxOverride          string
	ContextWindowOverride    string
	AlwaysThinkingOverride   *bool
	UltracodeOverride        *bool
	ProviderInstanceOverride string
	Attachments              []string
	Media                    []agentproto.MediaInput
	SelectedSkills           []agentproto.SkillInput
	Mentions                 []agentproto.MentionInput
	ReqQuestionIdx           int
	ReqActiveID              string
	ReqScopeSession          bool
	ReqDraftAnswers          map[string][]string
	ReqOtherSelected         map[string]bool
	ReqOtherText             map[string]string
	ReqMultiSelect           map[string]bool
}

// RenderDetailMeta holds lazy-loaded or compaction token detail metadata for a RenderItem.
type RenderDetailMeta struct {
	CompactedFromTokens int64
	CompactedToTokens   int64
	ScheduledTaskID     string
	ScheduledTaskTitle  string
	FreshContext        bool
	DetailTruncated     bool
	HasDetail           bool
	FoundCount          int
	DetailLoading       bool
	DetailError         bool
	AskedAhead          bool // it was asked for before anyone opened it
}

// RenderBotMessage is what a message in a bot's chat carries besides its text.
type RenderBotMessage struct {
	Quote string // the message it answers, when others came after that
	// Unasked is set on a message the bot sent of its own accord: the decision
	// behind it, by its ID, and the reason the bot gave.
	Unasked *agentproto.BotEventDetail
}

// RenderItem represents a single normalized timeline entry in client view state.
type RenderItem struct {
	ID        string
	TurnID    string
	Kind      string // "user", "thought", "commentary", "assistant", "command", "file_change", "mcp_tool", "web_search", "plan", "image_view", "collab", "subagent", "compaction"
	Phase     string
	Source    string
	ProcessID string
	Text      string
	RenderBotMessage
	ThoughtSummary     string
	ThoughtText        string
	Command            string
	Cwd                string
	Output             string
	ExitCode           *int32
	Actions            []agentproto.CommandActionMeta
	Changes            []agentproto.FileChangeMeta
	ToolServer         string
	ToolName           string
	McpApp             *agentproto.McpAppMeta
	Query              string
	Status             string // "running", "completed", "interrupted", "failed", "declined"
	StartedAtMs        int64
	CompletedAtMs      int64
	DurationMs         int64
	SentAtMs           int64
	Completed          bool
	Background         bool
	Attachments        []string
	Media              []agentproto.MediaInput
	Skills             []agentproto.SkillInput
	Mentions           []agentproto.MentionInput
	Citations          *agentproto.MemoryCitationMeta
	Subagents          []agentproto.SubagentStateMeta
	SystemEvents       []agentproto.PendingSystemEvent
	SchedulerEvent     *agentproto.SchedulerEventMeta
	SessionProposal    *agentproto.SessionProposalMeta
	AnsweredInput      *agentproto.AnsweredInputRecord
	ExtensionOverlays  map[string]*agentproto.TurnItemOverlay
	ApprovalOutcome    string
	HandlerAttribution string
	DetailMeta         RenderDetailMeta
	StartedAt          time.Time
	UIKey              string
	Optimistic         bool
	// ClientMessageID identifies a user message across the client's copy
	// (optimistic bubble or outbox entry) and the server's.
	ClientMessageID string
}

// PendingItemApproval records a locally resolved item approval waiting for reconciliation.
type PendingItemApproval struct {
	Outcome     string
	Attribution string
}

// AnsweredUserInput captures a resolved AskUserQuestion submission for timeline cards.
type AnsweredUserInput struct {
	SessionID         string
	Questions         []agentproto.PendingQuestion
	Answers           map[string][]string
	ExtensionOverlays map[string]*agentproto.TurnItemOverlay
	At                time.Time
	TurnID            string
	ItemID            string
}

// TurnSegment represents one grouped segment of a conversational turn.
type TurnSegment struct {
	TurnID           string
	UserItem         *RenderItem
	CompactionItem   *RenderItem
	NotificationItem *RenderItem
	TraceItems       []*RenderItem
	AnswerItem       *RenderItem
	IsActive         bool
	IsPostAnswerTail bool
}

// TimelineGroupKind identifies contiguous groups inside a turn trace.
type TimelineGroupKind int

const (
	TimelineThinking TimelineGroupKind = iota
	TimelineTools
	TimelineSubagents
	TimelineSchedulerEvent
	TimelineAnsweredInput
	TimelineText
)

// TimelineGroup is one renderable group of chronologically adjacent trace items.
type TimelineGroup struct {
	Kind       TimelineGroupKind
	Key        string
	Items      []*RenderItem
	Running    bool
	DurationMs int64
}

// TurnTraceSummary aggregates counts and elapsed time for a collapsed turn trace header.
type TurnTraceSummary struct {
	AnyTraceRunning    bool
	HasExpandableSteps bool
	ToolCount          int
	CompactionCount    int
	FailedHookCount    int
	ReadCount          int
	EditCount          int
	TraceDurMs         int64
	Show               bool
}

// ResourceDiagnosis identifies a resource-protection diagnostic turn/incident pair.
type ResourceDiagnosis struct {
	TurnID     string
	IncidentID string
}

// TurnSubmitRequest describes an outbound user turn or steering submission.
type TurnSubmitRequest struct {
	SessionID       string
	ProjectID       string
	BlockID         string
	Prompt          string
	ClientMessageID string
	Engine          string
	Model           string
	Effort          string
	SandboxMode     string
	ServiceTier     string
	Attachments     []string
	Media           []agentproto.MediaInput
	Skills          []agentproto.SkillInput
	Mentions        []agentproto.MentionInput
	PrebuiltOpt     *RenderItem
	PreserveDraft   bool
	SkipTranslation bool
	OnStart         func(error)
	// Workflow has the message start a run instead of a turn.
	Workflow *FlowTurn
}

// CreatedSessionBind holds initial session/index state returned when creating a session on send.
type CreatedSessionBind struct {
	Session         agentproto.Session
	Index           *agentproto.IndexSnapshot
	AlreadyAttached bool
	LastSeq         uint64
	PrebuiltOpt     *RenderItem
	TurnStarted     bool
	StartedTurnID   string
	// Message is set when the message started a run of a Workflow. No turn
	// answers it.
	Message *agentproto.FlowMessage
}

// ComposerDraftsState tracks locally edited and synced persisted composer drafts.
type ComposerDraftsState struct {
	Loaded        bool
	Entries       map[string]PersistedDraft
	PendingKeys   map[string]bool
	InFlightKeys  map[string]int
	LastLocalAtMs map[string]int64
	// Saving has the computers whose drafts are being saved, and whether to
	// look for changes again after that. SavedAt is when a save last began.
	Saving  map[string]bool
	SavedAt time.Time
	Timer   *time.Timer
	WriteMu sync.Mutex
	NowFn   func() time.Time
}

// SkillToken identifies a valid "$skill" reference span inside a composer draft.
type SkillToken struct {
	Start int
	End   int
	Name  string
	Desc  string
	Path  string
}

// SessionHydrateFlags tracks cache/refresh modifiers for session hydration.
type SessionHydrateFlags struct {
	DiskCacheOnly   bool
	CacheMissed     bool // the client's cache has no copy to show while its computer is away
	ForceRefreshing bool
	DeferredLiveSeq uint64
}

// SessionHydrateState owns hydration lifecycle, retry notice, and attach sequence state.
type SessionHydrateState struct {
	Hydrated       bool
	NeedsHydrate   bool
	Hydrating      bool
	HydrateError   bool
	AttachInFlight bool
	AttachOp       uint64
	AttachSeq      uint64
	SessionHydrateFlags
	// LoadedContentSeq is the ContentSeq at which history last came into a
	// view that had none of its own yet.
	LoadedContentSeq    uint64
	RepairTurns         map[string]bool
	DetachTimer         *time.Timer
	AttachDebounceTimer *time.Timer
	LastViewedAt        time.Time
	RetryNotice         string
	RetryAttempt        int
	RetryMax            int
	RetryDelayMs        int64
}

// SessionOlderPullState tracks incremental loading of older turns and item details.
type SessionOlderPullState struct {
	OlderBusy  bool
	OlderError bool
	// AheadAfter is when history may load ahead again after it failed to.
	AheadAfter                time.Time
	OlderDeferredActiveTurnID string
	OlderUnsupportedGen       uint64
	PullUnsupportedGen        uint64
	OlderPullSeq              uint64
	Refreshes                 uint64 // counts the refreshes that replaced every step
	ActiveItemPulls           int
	OldestLoadedTurnID        string
	PendingOlder              *agentproto.OlderTurnsResult
	// EarlierSteps holds the turns too large for one page whose earlier steps
	// are not loaded, by turn ID. StepsTurnID names the turn whose steps are
	// being loaded, and is empty while older turns are.
	EarlierSteps map[string]*EarlierStepsState
	StepsTurnID  string
}

// EarlierStepsState is where the loaded steps of one large turn begin.
type EarlierStepsState struct {
	// Failed stops these steps loading by themselves until asked again.
	Failed bool
	Before string // the oldest loaded step: the rest come before it
	// Ahead is set once a page of these steps loaded without being asked for.
	// The rest wait until someone scrolls up to them.
	Ahead bool
	// Drawn and ScrollY note where the pane was when the control for loading
	// them was last drawn, so that only scrolling up to it loads them.
	Drawn   bool
	ScrollY float32
}

// SessionDisclosureCore owns headless expansion, answered-input, and timing maps for a session.
type SessionDisclosureCore struct {
	ExpandedThoughts    map[string]bool
	WorkedFor           map[string]bool
	AnsweredUserInputs  map[string]AnsweredUserInput
	ExpandedUserMsgs    map[string]bool
	UserMsgOverflow     map[string]bool
	UserMsgMeasured     map[string]bool
	ExpandedTools       map[string]bool
	ExpandedToolFull    map[string]bool
	ToolCompactHeights  map[string]float32
	ToolNavOpen         map[string]*bool
	SchedPromptExpanded map[string]bool
	ToolSectionOffsets  map[string][]float32
	DisclosureExpandSeq uint64
	TurnStartedAtMs     map[string]int64
	TurnDurationMs      map[string]int64
	TurnCompletedAtMs   map[string]int64
	TraceWasRunning     map[string]bool
	TraceCompletedAt    map[string]time.Time
	TraceLiveElapsedMs  map[string]int64
	TraceAutoInherited  map[string]bool
	CopiedItemID        string
	CopiedToolKey       string
	CopiedToolAt        time.Time
}

// SessionSavedPaneState preserves per-session pane draft/override state when detaching a pane.
type SessionSavedPaneState struct {
	SavedDraft                    string
	SavedEngineOverride           string
	SavedModelOverride            string
	SavedEffortOverride           string
	SavedSandboxOverride          string
	SavedContextWindowOverride    string
	SavedAlwaysThinkingOverride   *bool
	SavedUltracodeOverride        *bool
	SavedProviderInstanceOverride string
	SavedAttachments              []string
	SavedMedia                    []agentproto.MediaInput
	SavedSelectedSkills           []agentproto.SkillInput
	SavedMentions                 []agentproto.MentionInput
	SavedReqQuestionIdx           int
	SavedReqActiveID              string
	SavedReqScopeSession          bool
	SavedReqDraftAnswers          map[string][]string
	SavedReqOtherSelected         map[string]bool
	SavedReqOtherText             map[string]string
	SavedReqMultiSelect           map[string]bool
	HasSavedPaneState             bool
}

// SessionSchedCore owns headless scheduler and queued-turn state for a session.
type SessionSchedCore struct {
	OrchestratorSoftGateNotice string
	SchedulerEvents            []agentproto.SchedulerEventMeta
	QueuedTurns                []agentproto.QueuedTurn
	PendingSystemEvents        []agentproto.PendingSystemEvent
	QueueEventSeq              uint64
	QueueOpInFlight            map[string]bool
	OptQueueActions            map[string]string
	OptQueueActionBlock        map[string]string
}

// SessionTurnCache caches computed display segments, trace groups, and turn metadata.
type SessionTurnCache struct {
	CachedServerInstanceID  string
	CachedSessionUpdatedAt  int64
	TurnMetaCacheSeq        uint64
	TurnMetaCacheLen        int
	TurnMetaFirst           *RenderItem
	TurnMetaLast            *RenderItem
	TurnFirstUserPtr        map[string]*RenderItem
	TurnFirstUserID         map[string]string
	TurnStartMsCache        map[string]int64
	TurnStepSumMsCache      map[string]int64
	TurnRestartMsCache      map[string][]int64 // when work restarted inside a turn: steers sent, answers finished
	TurnRelayChainCache     map[string][]string
	TurnRealUserCache       map[string]bool
	TurnTrailingRootID      string
	CachedTurnsSeq          uint64
	CachedTurnsLen          int
	CachedTurnsFirst        *RenderItem
	CachedTurnsLast         *RenderItem
	CachedTurnsActiveID     string
	CachedTurnsAnsweredLen  int
	CachedDisplayTurns      [][]TurnSegment
	CachedTurnLabels        []string
	CachedTraceSeq          uint64
	CachedTraceLen          int
	CachedTraceFirst        *RenderItem
	CachedTraceLast         *RenderItem
	CachedTraceActiveID     string
	CachedTraceStatus       string
	CachedTraceSummary      map[string]TurnTraceSummary
	CachedTraceGroups       map[string][]TimelineGroup
	CachedResourceDiagnosis ResourceDiagnosis
}

// SessionStartupState tracks Codex thread resume/MCP startup banner state.
type SessionStartupState struct {
	Phase  string
	Detail string
}

// SessionDiagState tracks deduplication signatures and stale-tool timers for session render diagnostics.
type SessionDiagState struct {
	TraceSig   map[string]string
	StaleTools map[string]time.Time
}

// SessionCore owns the headless timeline items, status, turn caches, and disclosure maps of a session.
type SessionCore struct {
	Items                     []*RenderItem
	ItemByID                  map[string]*RenderItem
	ItemByTurnAndID           map[string]*RenderItem
	pendingBackgroundCommands pendingBackgroundCommands
	LastSeq                   uint64
	PendingItemApprovals      map[string]PendingItemApproval
	PendingRequests           []agentproto.PendingRequest
	TokenUsage                *agentproto.TokenUsageSnapshot
	PreCompactTokens          int64
	Compacting                bool
	CompactedAt               time.Time
	Status                    string
	WorkingNotified           bool
	ContentSeq                uint64
	RenderEpoch               uint64
	Hydration                 SessionHydrateState
	TurnCache                 SessionTurnCache
	CacheDirty                bool
	TurnStatus                map[string]string
	TurnServerItemCount       map[string]int
	Truncated                 bool
	OlderPull                 SessionOlderPullState
	ActiveTurnID              string
	SideChatCompletedTurnID   string
	TurnError                 string
	TurnErrorResetAt          string
	TurnErrorActionURL        string
	dismissedTurnError        turnErrorDismissal
	Interrupted               bool
	Disclosures               SessionDisclosureCore
	CopiedAt                  time.Time
	SavedPane                 SessionSavedPaneState
	TurnDiff                  string
	Goal                      *agentproto.GoalState
	Orchestrator              *agentproto.OrchestratorState
	Sched                     SessionSchedCore
	Warnings                  []string
	ModelReroute              string
	Startup                   SessionStartupState
	PromptSuggestion          *agentproto.PromptSuggestion
	LatestTurnID              string
	RewindInFlight            int
	RolledBackDraft           string // what the last rollback put in the composer
	Diag                      SessionDiagState
}
