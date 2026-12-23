//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"strings"

	"kong/internal/resourcediag"
)

// StdioPipes carries in-memory or spawned stdio streams so cross-driver compliance and host tests
// can attach deterministic NDJSON / JSON-RPC peers without importing vendor SDK transport packages.
type StdioPipes struct {
	PID           int
	Stdin         io.WriteCloser
	Stdout        io.ReadCloser
	Stderr        io.ReadCloser
	ServerVersion string
	Wait          func() error
	Kill          func() error
}

// StdioPipeFactory overrides child process pipe creation for stdio-based ProviderDrivers.
type StdioPipeFactory func(ctx context.Context, exe string, args []string, dir string, env []string) (StdioPipes, error)

// ErrUnsupportedCapability indicates an underlying provider/ACP binary does not implement
// an optional catalog operation (e.g. skill or tool listing), avoiding fabricated empty lists.
var ErrUnsupportedCapability = errors.New("capability unsupported by provider")

// ErrDynamicMCPNotSupported indicates a live ProviderSession cannot attach or update MCP servers
// in place and must be reopened/reloaded so control tools (e.g. goal_complete) are exposed.
var ErrDynamicMCPNotSupported = errors.New("dynamic mcp server update not supported")

// ErrSteerNeedsOwnTurn indicates a steer prompt contains skills that must start their own turn
// rather than injecting mid-turn into a live session.
var ErrSteerNeedsOwnTurn = errors.New("Skills can't join a running turn; this message will run when the turn ends.")

// ErrTurnStartAbortedBeforeSend indicates a turn start was interrupted before dispatch on the wire.
var ErrTurnStartAbortedBeforeSend = errors.New("turn start interrupted before dispatch")

// ErrTurnInProgress reports that the provider still owns an active turn for the session.
var ErrTurnInProgress = errors.New("session already has an active turn")

// IsTurnInProgressError reports whether err means a turn is already running.
// Providers phrase this differently, and the host must treat every phrasing as
// the same retryable state instead of as a failed turn.
func IsTurnInProgressError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrTurnInProgress) {
		return true
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	for _, needle := range []string{
		"already has an active turn",
		"turn is already in progress",
		"session turn already active",
		"turn already in progress",
		"agent is already processing",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// ErrDriverClosed indicates a ProviderDriver has already been closed and cannot open or drive sessions.
var ErrDriverClosed = errors.New("provider driver is closed")

// TransitionKind classifies how ProviderSwitchService transitions a session's provider runtime before a turn.
type TransitionKind string

const (
	TransitionReuse                TransitionKind = "reuse"
	TransitionSwitchModelInSession TransitionKind = "switch_model_in_session"
	TransitionRestartAndResume     TransitionKind = "restart_and_resume"
	TransitionCreateWithHandoff    TransitionKind = "create_with_handoff"
)

// ProviderTurnRequest supplies the prompt, effective parameters, and optional context/handoff for a turn.
type ProviderTurnRequest struct {
	SessionID            string
	TurnIDHint           string
	ClientMessageID      string
	OnTurnStartSent      func() bool
	Prompt               string
	RawPrompt            string
	TitleSeed            string
	Model                string
	ForceModel           bool
	Effort               string
	ServiceTier          string
	ContextWindow        string
	AlwaysThinking       *bool
	Ultracode            bool
	RuntimeMode          string
	RuntimeModeOverride  string
	DeveloperInstr       string
	AppendPrompt         string
	PromptPrefix         string
	AppendContext        []string
	UserTurnContext      []string
	Handoff              *agentproto.HandoffBundle
	Attachments          []string
	Media                []agentproto.MediaInput
	Skills               []agentproto.SkillInput
	Mentions             []agentproto.MentionInput
	AllowedTools         []string
	DisallowedTools      []string
	Profile              agentproto.ExecutionProfile
	ProfileOverride      *agentproto.ExecutionProfile
	IsSchedulerTurn      bool
	IsScheduledOverride  bool
	ResourceDiagnosticID string
	MCPEndpointURL       string
	MCPBearerToken       string
	ToolsSignature       string
	ExtraContext         string
}

// ProviderForkOptions configures branching an existing native provider session.
type ProviderForkOptions struct {
	SourceNativeThreadID string
	LastTurnID           string
	ExcludeTurns         bool
	Cwd                  string
	Model                string
	Effort               string
	RuntimeMode          string
}

// ProviderSessionConfig configures opening or resuming a live ProviderSession.
type ProviderSessionConfig struct {
	SessionID              string
	ProviderInstanceID     string
	Cwd                    string
	RuntimeMode            string // "full-access" | "workspace-write" | "read-only"
	Profile                agentproto.ExecutionProfile
	ResumeNativeThreadID   string
	ResumeAtTurnID         string
	ForkFromNativeThreadID string
	DeveloperInstructions  string
	MCPEndpointURL         string
	MCPBearerToken         string
	DynamicTools           []agentproto.ToolDescriptor
	ExtraEnv               map[string]string
	AttachedWorkspace      *kongproto.WorkspaceAttachment
	// Project is what the project sets up for the agent, when another computer
	// holds the project.
	Project               *BorrowedProject
	DelegatedTaskWillWake func() bool // guards 30m idle exit when child tasks will wake parent
	ResourceEvent         func(resourcediag.Event)
	OnEvent               func(agentproto.SessionEvent)
	OnStep                func(StepEvent)
	OnApproval            func(ctx context.Context, req ApprovalRequest) (agentproto.RequestDecision, error)
}

// ProviderSession represents an open vendor session (Claude stream-json, Codex app-server thread, or ACP stdio).
type ProviderSession interface {
	Driver() string
	ProviderInstanceID() string
	NativeThreadID() string
	Cwd() string
	RuntimeMode() string
	CurrentModel() string
	CurrentEffort() string
	Alive() bool
	SwitchModelInSession(ctx context.Context, model, effort, serviceTier string) error
	AttachMCP(ctx context.Context, endpointURL, bearerToken string) error
	StartTurn(ctx context.Context, req ProviderTurnRequest) (turnID string, err error)
	SteerTurn(ctx context.Context, req ProviderTurnRequest) (turnID string, steered bool, err error)
	InterruptTurn(ctx context.Context, turnID string) error
	ForkSession(ctx context.Context, opts ProviderForkOptions) (newNativeThreadID string, err error)
	Close() error
}

// ProviderDriver manages vendor session creation, model/skill discovery, and lifecycle teardown.
type ProviderDriver interface {
	Name() string
	OpenSession(ctx context.Context, cfg ProviderSessionConfig) (ProviderSession, error)
	ListModels(ctx context.Context, providerInstanceID string) ([]agentproto.ModelOption, error)
	ListSkills(ctx context.Context, cwd string) ([]agentproto.SkillMeta, error)
	Close() error
}

// WorktreeLease describes an isolated git worktree managed by Kong.
type WorktreeLease struct {
	ID             string `json:"id"`
	ProjectID      string `json:"project_id"`
	ProjectRoot    string `json:"project_root"`
	SessionID      string `json:"session_id,omitempty"`
	MemberName     string `json:"member_name,omitempty"`
	Origin         string `json:"origin,omitempty"` // "session" | "room" | "scheduled" | "creation"
	Path           string `json:"path"`
	TaskFolderRoot string `json:"task_folder_root,omitempty"`
	Branch         string `json:"branch"`
	BaseRef        string `json:"base_ref,omitempty"`
	BaseSHA        string `json:"base_sha,omitempty"`
	CreatedAt      int64  `json:"created_at"`
}

// WorktreeAcquireOptions configures leasing an isolated git worktree.
type WorktreeAcquireOptions struct {
	ProjectID          string
	ProjectRoot        string
	SessionID          string
	MemberName         string
	Origin             string
	Branch             string
	BaseRef            string
	StartFromOrigin    bool
	WorktreesDirectory string
	UseBranchHashPath  bool
	Path               string
}

// WorktreeStatus summarizes batched git status metadata for a leased worktree.
type WorktreeStatus struct {
	LeaseID      string   `json:"lease_id"`
	Path         string   `json:"path"`
	Branch       string   `json:"branch"`
	HeadSHA      string   `json:"head_sha,omitempty"`
	Dirty        bool     `json:"dirty"`
	TouchedFiles []string `json:"touched_files,omitempty"`
}

// WorktreeManager manages isolated git worktree leases with single-batch metadata sampling and go.mod relative symlinks.
type WorktreeManager interface {
	Acquire(ctx context.Context, opts WorktreeAcquireOptions) (WorktreeLease, error)
	Get(leaseID string) (WorktreeLease, bool)
	ListByProject(projectID string) []WorktreeLease
	SampleStatuses(ctx context.Context, projectID string) (map[string]WorktreeStatus, error)
	Release(ctx context.Context, leaseID string, force bool) error
	ReclaimOrphans(ctx context.Context, activeLeaseIDs map[string]bool) ([]string, error)
}

// MCPGateway manages the dynamically scoped internal control tool gateway (loopback Bearer HTTP /mcp + Codex fast path).
type MCPGateway interface {
	AttachSession(sess *agentproto.Session) (endpointURL string, bearerToken string, err error)
	RevokeSession(sessionID string)
	VisibleTools(sess *agentproto.Session) []agentproto.ToolDescriptor
	GateToolsUntil(sessionID string, allowedTools []string)
	ClearToolGate(sessionID string)
	NotifyToolsChanged(sessionID string)
	IsToolGated(sessionID, toolName string) (gated bool, reason string)
	CallTool(ctx context.Context, callerSessionID, toolName string, args json.RawMessage) (json.RawMessage, error)
}
