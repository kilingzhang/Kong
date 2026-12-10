//go:build !ios && !android

package swarm

import (
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"
)

// ModuleID is the canonical SchedulerModule identifier for the built-in Swarm scheduler.
const ModuleID = "swarm"

// Swarm execution mode identifiers.
const (
	ModeAdaptive = "adaptive"
	ModeStrict   = "strict"
	ModeAuto     = "auto"
)

// Swarm worker archetype identifiers.
const (
	ArchetypeResearch      = "research"
	ArchetypeScopedEdit    = "scoped_edit"
	ArchetypeComplexModule = "complex_module"
	ArchetypeVerify        = "verify"
)

// Derived live member status identifiers matching agentsvc.SwarmMemberStatus.DerivedStatus.
const (
	StatusWorking              = "working"
	StatusWaitingOnCoordinator = "waiting_on_coordinator"
	StatusNeedsYou             = "needs_you"
	StatusIdle                 = "idle"
	StatusDone                 = "done"
	StatusKilled               = "killed"
)

// SwarmBoardMessage.Kind values.
const (
	MessageKindMessage = "message"
	MessageKindBrief   = "brief"
	MessageKindDone    = "done"
	MessageKindAlert   = "alert"
)

// Wire and board operational bounds.
const (
	// MaxBoardDeltaBytes is the strict upper bound on serialized SwarmBoardDelta JSON frames (32 KiB)
	// so kongd MaxMessageBytes and MaxEventBacklog limits are never tripped.
	MaxBoardDeltaBytes = 32 * 1024

	// DefaultRateLimitMax and DefaultRateLimitWindow govern per-member sliding-window post limits.
	DefaultRateLimitMax    = 20
	DefaultRateLimitWindow = 10 * time.Second

	// DefaultReadLimit and MaxReadLimit bound swarm_board page sizes.
	DefaultReadLimit = 20
	MaxReadLimit     = 200

	// DefaultContextMaxBytes bounds the unread board slice injected during BeforeTurnStart.
	DefaultContextMaxBytes = 16 * 1024

	// ParkGuardKey is the kernel idempotency guard key for Swarm ParkGuard [31].
	ParkGuardKey = "swarm_park"

	// ScopedEditPromoteFailureThreshold is the number of consecutive verification command failures
	// required to hot-promote an adaptive scoped_edit worker to Orchestrator plan_review.
	ScopedEditPromoteFailureThreshold = 2
)

// Swarm control tool names exposed via MCPGateway.
const (
	ToolSwarmManage      = "swarm_manage"
	ToolSwarmPost = "swarm_post"
	ToolSwarmBoard   = "swarm_board"
	ToolSwarmWait        = "swarm_wait"
)

// Sentinel errors returned by Swarm board and control tool operations.
var (
	ErrCapabilityDenied = errors.New("capability_denied")
	ErrRateLimited      = errors.New("swarm_rate_limited")
	ErrSwarmNotFound    = errors.New("swarm not found")
	ErrMemberNotFound   = errors.New("swarm member not found")
	ErrMemberExists     = errors.New("swarm member already exists")
	ErrInvalidArgument  = errors.New("invalid swarm argument")
)

// NormalizeMode maps raw or empty mode strings to ModeAdaptive or ModeStrict.
func NormalizeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ModeStrict:
		return ModeStrict
	case ModeAdaptive, ModeAuto, "":
		return ModeAdaptive
	default:
		return ModeAdaptive
	}
}

// NormalizeArchetype validates and normalizes a worker archetype string.
// An empty value defaults to ArchetypeScopedEdit.
func NormalizeArchetype(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ArchetypeScopedEdit, nil
	case ArchetypeResearch:
		return ArchetypeResearch, nil
	case ArchetypeScopedEdit:
		return ArchetypeScopedEdit, nil
	case ArchetypeComplexModule:
		return ArchetypeComplexModule, nil
	case ArchetypeVerify:
		return ArchetypeVerify, nil
	default:
		return "", errors.New("unsupported archetype: " + strings.TrimSpace(raw))
	}
}

// MemberRecord persists static and lifecycle roster metadata for one Swarm member in members.json.
type MemberRecord struct {
	Name            string                      `json:"name"`
	SessionID       string                      `json:"session_id"`
	Role            string                      `json:"role"` // "coordinator" | "worker" | "verifier"
	Archetype       string                      `json:"archetype,omitempty"`
	Mode            string                      `json:"mode"` // "adaptive" | "strict"
	Profile         agentproto.ExecutionProfile `json:"profile"`
	WorktreeLeaseID string                      `json:"worktree_lease_id,omitempty"`
	SpawnedBy       string                      `json:"spawned_by,omitempty"`
	Channels        []string                    `json:"channels,omitempty"`
	Killed          bool                        `json:"killed,omitempty"`
	OrcPromoted     bool                        `json:"orc_promoted,omitempty"`
	CreatedAtMs     int64                       `json:"created_at_ms"`
	UpdatedAtMs     int64                       `json:"updated_at_ms"`
}

// Clone returns a deep copy of MemberRecord.
func (m MemberRecord) Clone() MemberRecord {
	m.Profile = m.Profile.Clone()
	m.Channels = slices.Clone(m.Channels)
	return m
}

// ScreenshotEntry represents one ordered visual artifact extracted from a "Screenshot: <path> | <caption>" board post.
type ScreenshotEntry struct {
	Seq         int64  `json:"seq"`
	Sender      string `json:"sender"`
	Path        string `json:"path"`
	Caption     string `json:"caption,omitempty"`
	CreatedAtMs int64  `json:"created_at_ms"`
}

// MemberRuntimeState captures live runtime session indicators injected during board state derivation.
type MemberRuntimeState struct {
	Found                bool
	Status               string // "idle" | "running" | "error" | "interrupted" | "archived"
	InterruptedByRestart bool
	ActiveWork           bool // backend tasks, pending wakeup, or starting turn still in flight
	PendingCount         int
	PendingApprovalCount int
	LastReadSeq          int64
	LastError            string
	Profile              *agentproto.ExecutionProfile
	OrcEnabled           bool
}

// BoardSnapshot holds the live narrator-free state derived from plan.json, members.json, board.jsonl,
// and optional live session runtime indicators.
type BoardSnapshot struct {
	SwarmID              string                         `json:"swarm_id"`
	HeadSeq              int64                          `json:"head_seq"`
	Plan                 *agentproto.SwarmPlan          `json:"plan,omitempty"`
	Members              []agentproto.SwarmMemberStatus `json:"members,omitempty"`
	Screenshots          []ScreenshotEntry              `json:"screenshots,omitempty"`
	NeedsYouReason       string                         `json:"needs_you_reason,omitempty"`
	WaitingOnCoordinator []string                       `json:"waiting_on_coordinator,omitempty"`
}

// StartOptions configures starting a new Swarm collaboration on a root Coordinator session.
type StartOptions struct {
	SwarmID string
	Goal    string
	Mode    string // "adaptive" (default) | "strict"
	Tasks   []agentproto.SwarmTask
	Threads []agentproto.SwarmThreadMeta
}

// ManageArgs defines JSON arguments for the swarm_manage control tool.
type ManageArgs struct {
	Action    string                `json:"action"` // "add" | "status" | "models" | "model" | "kill" | "title" | "end" | "plan" | "mode"
	Name      string                `json:"name,omitempty"`
	Brief     string                `json:"brief,omitempty"`
	Archetype string                `json:"archetype,omitempty"`
	Mode      string                `json:"mode,omitempty"`      // "auto" | "adaptive" | "strict"
	Workspace string                `json:"workspace,omitempty"` // "inherit" | "share" | "branch"
	Profile   string                `json:"profile,omitempty"`
	Model     string                `json:"model,omitempty"`
	Effort    string                `json:"effort,omitempty"`
	Author    string                `json:"author,omitempty"`
	Fork      string                `json:"fork,omitempty"`
	N         int                   `json:"n,omitempty"`
	Tasks     []string              `json:"tasks,omitempty"`
	Channels  []string              `json:"channels,omitempty"`
	Title           string                `json:"title,omitempty"`
	ServerID        string                `json:"server_id,omitempty"`
	WorkspaceAttach string                `json:"workspace_attach,omitempty"`
	Plan            *agentproto.SwarmPlan `json:"plan,omitempty"`
}

// ManageResult is the JSON payload returned by swarm_manage.
type ManageResult struct {
	Action  string                         `json:"action"`
	SwarmID string                         `json:"swarm_id"`
	Mode    string                         `json:"mode,omitempty"`
	Title   string                         `json:"title,omitempty"`
	Added   []agentproto.SwarmMemberStatus `json:"added,omitempty"`
	Member  *agentproto.SwarmMemberStatus  `json:"member,omitempty"`
	Members []agentproto.SwarmMemberStatus `json:"members,omitempty"`
	Plan    *agentproto.SwarmPlan          `json:"plan,omitempty"`
	Seqs    []int64                        `json:"seqs,omitempty"`
	Ended   bool                           `json:"ended,omitempty"`
}

// PostMessageArgs defines JSON arguments for swarm_post.
type PostMessageArgs struct {
	Text string `json:"text"`
}

// PostMessageResult is the JSON payload returned by swarm_post.
type PostMessageResult struct {
	Message agentproto.SwarmBoardMessage `json:"message"`
	Woken   []string                     `json:"woken,omitempty"`
}

// ReadBoardArgs defines JSON arguments for swarm_board.
type ReadBoardArgs struct {
	Since int64   `json:"since,omitempty"`
	Limit int     `json:"limit,omitempty"`
	Seqs  []int64 `json:"seqs,omitempty"`
}

// ReadBoardResult is the JSON payload returned by swarm_board.
type ReadBoardResult struct {
	SwarmID     string                         `json:"swarm_id"`
	Messages    []agentproto.SwarmBoardMessage `json:"messages"`
	HeadSeq     int64                          `json:"head_seq"`
	HasMore     bool                           `json:"has_more,omitempty"`
	LastReadSeq int64                          `json:"last_read_seq"`
}

// WaitArgs defines JSON arguments for swarm_wait.
type WaitArgs struct {
	Since        int64 `json:"since"`
	MentionsOnly *bool `json:"mentions_only,omitempty"`
}

// WaitResult is the JSON payload returned by swarm_wait.
type WaitResult struct {
	SwarmID     string                         `json:"swarm_id"`
	Parked      bool                           `json:"parked"`
	HeadSeq     int64                          `json:"head_seq"`
	LastReadSeq int64                          `json:"last_read_seq"`
	Messages    []agentproto.SwarmBoardMessage `json:"messages,omitempty"`
}

// ToolDescriptors returns the ToolDescriptor metadata for the four Swarm control tools.
func ToolDescriptors() []agentproto.ToolDescriptor {
	return []agentproto.ToolDescriptor{
		{
			Name:        ToolSwarmManage,
			Description: "Manage Swarm collaboration members, archetypes, models, plan, mode, title, and lifecycle.",
			InputSchema: json.RawMessage(`{"type":"object","required":["action"],"properties":{"action":{"type":"string","enum":["add","status","models","model","kill","title","end","plan","mode"]},"name":{"type":"string"},"brief":{"type":"string"},"archetype":{"type":"string","enum":["research","scoped_edit","complex_module","verify"]},"mode":{"type":"string","enum":["auto","adaptive","strict"]},"workspace":{"type":"string","enum":["inherit","share","branch"]},"profile":{"type":"string"},"model":{"type":"string"},"effort":{"type":"string"},"author":{"type":"string"},"fork":{"type":"string"},"n":{"type":"integer"},"tasks":{"type":"array","items":{"type":"string"}},"channels":{"type":"array","items":{"type":"string"}},"title":{"type":"string"}}}`),
		},
		{
			Name:        ToolSwarmPost,
			Description: "Post a message to the shared Swarm message board. Mentions (@name, @prefix, @all, @#channel) wake recipients.",
			InputSchema: json.RawMessage(`{"type":"object","required":["text"],"properties":{"text":{"type":"string"}}}`),
		},
		{
			Name:        ToolSwarmBoard,
			Description: "Read messages from the shared Swarm message board using since cursor, limit, or explicit seqs.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"since":{"type":"integer"},"limit":{"type":"integer"},"seqs":{"type":"array","items":{"type":"integer"}}}}`),
		},
		{
			Name:        ToolSwarmWait,
			Description: "Park until a matching message arrives after the given sequence number.",
			InputSchema: json.RawMessage(`{"type":"object","required":["since"],"properties":{"since":{"type":"integer"},"mentions_only":{"type":"boolean"}}}`),
		},
	}
}
