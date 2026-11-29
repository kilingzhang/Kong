package fakeagent

// Capabilities declares feature support exposed by a configured fake client.
type Capabilities struct {
	SupportsNonDestructiveSteer   bool
	SupportsInSessionModelSwitch  bool
	SupportsDynamicMCP            bool
	SupportsNativeFork            bool
	SupportsManualCompact         bool
	SupportsNativeReview          bool
	SupportsTurnRollback          bool
	SupportsBackgroundTasks       bool
	SupportsStopTask              bool
	SupportsExternalHistoryImport bool
	SupportsRuntimeModeLimits     bool
	SupportsMCPOAuth              bool
	SupportsFastMode              bool
	SupportsPromptUltrathink      bool
	PreserveBackgroundOnIdle      bool
}

// DefaultCapabilities returns a full-featured baseline suitable for fake UI and session tests.
func DefaultCapabilities() Capabilities {
	return Capabilities{
		SupportsNonDestructiveSteer:  true,
		SupportsInSessionModelSwitch: true,
		SupportsDynamicMCP:           true,
		SupportsNativeFork:           true,
		SupportsManualCompact:        true,
		SupportsNativeReview:         true,
		SupportsTurnRollback:         true,
		SupportsBackgroundTasks:      true,
		SupportsStopTask:             true,
		SupportsRuntimeModeLimits:    true,
		SupportsFastMode:             true,
		SupportsPromptUltrathink:     true,
	}
}

// ModelInfo describes one selectable model exposed by the fake SDK.
type ModelInfo struct {
	ID                     string
	Model                  string
	DisplayName            string
	IsDefault              bool
	DefaultEffort          string
	SupportedEfforts       []string
	ContextWindows         []string
	DefaultContextWindow   string
	ServiceTiers           []string
	InputModalities        []string
	SupportsThinkingToggle bool
	SupportsUltracode      bool
}

// SlashCommand describes a provider-defined slash command exposed for composer autocomplete.
type SlashCommand struct {
	Name         string
	Description  string
	ArgumentHint string
}

// MediaItem describes a multimodal attachment passed on a turn input.
type MediaItem struct {
	Kind       string
	Path       string
	URL        string
	Name       string
	MimeType   string
	DurationMs int64
}

// TurnInput describes a user turn or steer message sent to a fake session.
type TurnInput struct {
	SessionID      string
	TurnID         string
	Prompt         string
	Model          string
	Effort         string
	ServiceTier    string
	ContextWindow  string
	AlwaysThinking *bool
	Ultracode      bool
	RuntimeMode    string
	Media          []MediaItem
	Skills         []string
	Mentions       []string
}

// CommandAction describes one structured sub-action performed inside a shell command.
type CommandAction struct {
	Kind    string
	Path    string
	Name    string
	Query   string
	Command string
}

// FileDiff describes one file change inside a file_change step or approval request.
type FileDiff struct {
	Path      string
	Kind      string // "add", "delete", "update"
	MovePath  string
	Additions int
	Deletions int
	Diff      string
}

// InteractionKind identifies a blocking interaction request raised during a turn.
type InteractionKind string

const (
	InteractionCommandExecution InteractionKind = "commandExecution"
	InteractionFileChange       InteractionKind = "fileChange"
	InteractionPermissions      InteractionKind = "permissions"
	InteractionUserInput        InteractionKind = "userInput"
	InteractionMCPElicitation   InteractionKind = "mcpElicitation"
	InteractionDynamicToolCall  InteractionKind = "dynamicToolCall"
)

// QuestionOption represents one choice inside an InteractionUserInput question.
type QuestionOption struct {
	Label       string
	Description string
	Preview     string
}

// Question represents a user-input question requested mid-turn.
type Question struct {
	ID            string
	Header        string
	Question      string
	IsOther       bool
	IsSecret      bool
	IsMultiSelect bool
	Optional      bool
	Options       []QuestionOption
}

// ElicitationOption represents a selectable value inside an MCP elicitation field.
type ElicitationOption struct {
	Value string
	Label string
}

// ElicitationField describes a schema field inside an MCP elicitation request.
type ElicitationField struct {
	Name        string
	Title       string
	Description string
	Type        string
	Format      string
	Required    bool
	IsSecret    bool
	Options     []ElicitationOption
}

// InteractionRequest represents a synchronous request needing a client/UI decision.
type InteractionRequest struct {
	ID                  string
	Kind                InteractionKind
	SessionID           string
	TurnID              string
	ItemID              string
	Reason              string
	Command             string
	Cwd                 string
	GrantRoot           string
	AllowSessionScope   bool
	SessionScopeWarning string
	Changes             []FileDiff
	Questions           []Question
	ServerName          string
	ElicitationMode     string
	ElicitationURL      string
	ElicitationFields   []ElicitationField
	ToolName            string
	ToolArguments       string
}

// InteractionDecision resolves a blocking InteractionRequest.
type InteractionDecision struct {
	Action     string // "accept", "acceptForSession", "acceptWithRule", "decline", "cancel"
	GrantScope string
	Answers    map[string][]string
	SteerInput *TurnInput
}

// ParentSubagentMeta links a child session back to the parent session/turn/step that spawned it.
type ParentSubagentMeta struct {
	ParentSessionID string
	ParentTurnID    string
	SubagentID      string
	AgentPath       string
	Role            string
	TaskType        string
	Title           string
}

// Event is implemented by all typed events emitted from fakeagent turns.
type Event interface {
	fakeEvent()
}

type TurnStartedEvent struct {
	SessionID string
	TurnID    string
	Prompt    string
}

func (TurnStartedEvent) fakeEvent() {}

type ThoughtDeltaEvent struct {
	SessionID string
	TurnID    string
	ItemID    string
	Summary   string
	Delta     string
}

func (ThoughtDeltaEvent) fakeEvent() {}

type ThoughtCompletedEvent struct {
	SessionID  string
	TurnID     string
	ItemID     string
	Summary    string
	Text       string
	DurationMs int64
}

func (ThoughtCompletedEvent) fakeEvent() {}

type TextDeltaEvent struct {
	SessionID string
	TurnID    string
	ItemID    string
	Phase     string
	Delta     string
}

func (TextDeltaEvent) fakeEvent() {}

// CitationEntry describes a source file span cited by an assistant message.
type CitationEntry struct {
	Path      string
	LineStart int
	LineEnd   int
	Note      string
}

type TextCompletedEvent struct {
	SessionID string
	TurnID    string
	ItemID    string
	Phase     string
	Text      string
	Citations []CitationEntry
}

func (TextCompletedEvent) fakeEvent() {}

type CommandEvent struct {
	SessionID  string
	TurnID     string
	ItemID     string
	ProcessID  string
	Command    string
	Cwd        string
	Output     string
	Status     string // "running", "completed", "failed", "interrupted"
	ExitCode   *int32
	DurationMs int64
	Background bool
	Actions    []CommandAction
}

func (CommandEvent) fakeEvent() {}

// CommandOutputDeltaEvent streams incremental stdout/stderr output for a command step.
type CommandOutputDeltaEvent struct {
	SessionID string
	TurnID    string
	ItemID    string
	Delta     string
}

func (CommandOutputDeltaEvent) fakeEvent() {}

type FileChangeEvent struct {
	SessionID string
	TurnID    string
	ItemID    string
	Status    string // "running", "completed", "failed", "declined"
	Changes   []FileDiff
}

func (FileChangeEvent) fakeEvent() {}

type MCPToolEvent struct {
	SessionID  string
	TurnID     string
	ItemID     string
	Server     string
	Tool       string
	Query      string
	Output     string
	Status     string // "running", "completed", "failed"
	DurationMs int64
}

func (MCPToolEvent) fakeEvent() {}

type WebSearchEvent struct {
	SessionID  string
	TurnID     string
	ItemID     string
	Query      string
	Output     string
	Status     string // "running", "completed", "failed"
	DurationMs int64
}

func (WebSearchEvent) fakeEvent() {}

type PlanEvent struct {
	SessionID string
	TurnID    string
	ItemID    string
	Source    string
	Text      string
	Status    string
}

func (PlanEvent) fakeEvent() {}

// ImageViewEvent emits a workspace image view step update.
type ImageViewEvent struct {
	SessionID string
	TurnID    string
	ItemID    string
	Path      string
	Status    string
}

func (ImageViewEvent) fakeEvent() {}

// MCPAuthRequiredEvent notifies the UI that an external MCP server requires OAuth sign-in.
type MCPAuthRequiredEvent struct {
	SessionID  string
	TurnID     string
	ServerName string
}

func (MCPAuthRequiredEvent) fakeEvent() {}

type SubagentEvent struct {
	SessionID      string
	TurnID         string
	ItemID         string
	SubagentID     string
	ChildSessionID string
	ChildThreadID  string
	AgentPath      string
	Title          string
	TaskType       string
	Role           string
	Status         string // "spawning", "running", "completed", "failed", "interrupted"
	Prompt         string
	Result         string
	Model          string
	Effort         string
	StartedAtMs    int64
	CompletedAtMs  int64
}

func (SubagentEvent) fakeEvent() {}

type CompactionEvent struct {
	SessionID           string
	TurnID              string
	ItemID              string
	CompactedFromTokens int64
	CompactedToTokens   int64
}

func (CompactionEvent) fakeEvent() {}

type TokenUsageEvent struct {
	SessionID         string
	TurnID            string
	InputTokens       int64
	OutputTokens      int64
	CachedInputTokens int64
	ContextWindow     int64
}

func (TokenUsageEvent) fakeEvent() {}

type PromptSuggestionEvent struct {
	SessionID string
	TurnID    string
	Text      string
}

func (PromptSuggestionEvent) fakeEvent() {}

type RateLimitWarningEvent struct {
	SessionID  string
	TurnID     string
	Message    string
	WarningKey string
	ResetAt    string
}

func (RateLimitWarningEvent) fakeEvent() {}

type TurnCompletedEvent struct {
	SessionID      string
	TurnID         string
	Status         string // "completed", "failed", "interrupted"
	ErrorMessage   string
	ErrorActionURL string
}

func (TurnCompletedEvent) fakeEvent() {}

// SteerReceivedEvent notifies listeners that an active turn accepted a mid-turn user steer.
type SteerReceivedEvent struct {
	SessionID string
	TurnID    string
	ItemID    string
	Input     TurnInput
}

func (SteerReceivedEvent) fakeEvent() {}

// InteractionCancelledEvent notifies listeners that a blocking interaction was cancelled.
type InteractionCancelledEvent struct {
	SessionID string
	TurnID    string
	ItemID    string
	RequestID string
	Kind      InteractionKind
	Reason    string // "steered", "interrupted", "closed"
}

func (InteractionCancelledEvent) fakeEvent() {}

// BackgroundTasksChangedEvent notifies listeners whenever running background tasks change.
type BackgroundTasksChangedEvent struct {
	SessionID    string
	TurnID       string
	RunningCount int
	TaskID       string
	Action       string // "started", "completed", "stopped"
}

func (BackgroundTasksChangedEvent) fakeEvent() {}

// EventSessionID extracts the SessionID carried by any typed fakeagent Event.
func EventSessionID(raw Event) string {
	switch ev := raw.(type) {
	case TurnStartedEvent:
		return ev.SessionID
	case ThoughtDeltaEvent:
		return ev.SessionID
	case ThoughtCompletedEvent:
		return ev.SessionID
	case TextDeltaEvent:
		return ev.SessionID
	case TextCompletedEvent:
		return ev.SessionID
	case CommandEvent:
		return ev.SessionID
	case CommandOutputDeltaEvent:
		return ev.SessionID
	case FileChangeEvent:
		return ev.SessionID
	case MCPToolEvent:
		return ev.SessionID
	case WebSearchEvent:
		return ev.SessionID
	case PlanEvent:
		return ev.SessionID
	case ImageViewEvent:
		return ev.SessionID
	case MCPAuthRequiredEvent:
		return ev.SessionID
	case SubagentEvent:
		return ev.SessionID
	case CompactionEvent:
		return ev.SessionID
	case TokenUsageEvent:
		return ev.SessionID
	case PromptSuggestionEvent:
		return ev.SessionID
	case RateLimitWarningEvent:
		return ev.SessionID
	case TurnCompletedEvent:
		return ev.SessionID
	case SteerReceivedEvent:
		return ev.SessionID
	case InteractionCancelledEvent:
		return ev.SessionID
	case BackgroundTasksChangedEvent:
		return ev.SessionID
	default:
		return ""
	}
}
