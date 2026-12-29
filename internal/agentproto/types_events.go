package agentproto

import (
	"encoding/json"
	"strings"
	"time"
)

// Canonical TurnItem kind and source identifiers emitted across streaming and hydration.
const (
	TurnItemKindNotification      = "notification"
	TurnItemKindAnsweredInput     = "answered_input"
	TurnItemSourceSubagentWake    = "subagent_wake"
	TurnItemSourceWorktreeHandoff = "worktree_handoff"
	// TurnItemSourceAnswerHidden identifies an answer that provider safety moderation hid.
	TurnItemSourceAnswerHidden = "answer_hidden"
	// TurnItemSourceAnswerBlocked identifies an answer that provider safety moderation blocked.
	TurnItemSourceAnswerBlocked = "answer_blocked"
	// TurnItemSourceAnswerWellbeing identifies an answer that provider safety moderation hid
	// and replaced with a wellbeing helpline note. The provider sends no note text, so the
	// client writes it.
	TurnItemSourceAnswerWellbeing = "answer_wellbeing"
	// TurnItemSourceProviderRetry marks a transient provider retry notice. Retry state is
	// shown once in the connection banner instead of as timeline history.
	TurnItemSourceProviderRetry = "provider_retry"
	// TurnItemSourceWellbeingPrompt marks a presented answer that carries a wellbeing
	// helpline note about the user's prompt.
	TurnItemSourceWellbeingPrompt = "wellbeing_prompt"
	// TurnItemSourceWellbeingAnswer marks a presented answer that carries a wellbeing
	// helpline note about the answer itself.
	TurnItemSourceWellbeingAnswer = "wellbeing_answer"
)

// IsRestrictedAnswer reports a notification item that replaces an answer the provider's
// safety moderation hid or blocked. The provider still sends the raw answer text and leaves
// it to clients not to present it, so a restricted item never carries that text. An answer
// replaced by a wellbeing helpline note is restricted as well.
func IsRestrictedAnswer(ti TurnItem) bool {
	if ti.Kind != TurnItemKindNotification {
		return false
	}
	return ti.Source == TurnItemSourceAnswerHidden || ti.Source == TurnItemSourceAnswerBlocked ||
		ti.Source == TurnItemSourceAnswerWellbeing
}

// IsProviderRetryNotice reports a transient retry row that must not appear in the timeline.
func IsProviderRetryNotice(ti TurnItem) bool {
	return ti.Kind == TurnItemKindNotification && ti.Source == TurnItemSourceProviderRetry
}

// AnsweredInputTurnItemID returns the canonical TurnItem.ID for an answered PendingRequestUserInput card.
func AnsweredInputTurnItemID(requestID string) string {
	id := strings.TrimSpace(requestID)
	if id == "" {
		return ""
	}
	return "answered-input:" + id
}

// PendingRequestOverlayItemID returns the synthetic overlay target ID for a pending request.
func PendingRequestOverlayItemID(requestID string) string {
	id := strings.TrimSpace(requestID)
	if id == "" {
		return ""
	}
	return "pending-request:" + id
}

// TurnItem is one rendered message, thought, tool step, notification, or scheduler_event card inside a hydrated turn.
type TurnItem struct {
	ID                  string                      `json:"id"`
	Kind                string                      `json:"kind"` // "user", "notification", "answered_input", "thought", "commentary", "assistant", "command", "file_change", "mcp_tool", "web_search", "plan", "image_view", "collab", "subagent", "compaction", "scheduler_event"
	Phase               string                      `json:"phase,omitempty"`
	Delivery            string                      `json:"delivery,omitempty"`
	Source              string                      `json:"source,omitempty"`
	ProcessID           string                      `json:"process_id,omitempty"`
	Text                string                      `json:"text,omitempty"`
	ThoughtSummary      string                      `json:"thought_summary,omitempty"`
	ThoughtText         string                      `json:"thought_text,omitempty"`
	Command             string                      `json:"command,omitempty"`
	Cwd                 string                      `json:"cwd,omitempty"`
	Output              string                      `json:"output,omitempty"`
	ExitCode            *int32                      `json:"exit_code,omitempty"`
	Actions             []CommandActionMeta         `json:"actions,omitempty"`
	Changes             []FileChangeMeta            `json:"changes,omitempty"`
	ToolServer          string                      `json:"tool_server,omitempty"`
	ToolName            string                      `json:"tool_name,omitempty"`
	McpApp              *McpAppMeta                 `json:"mcp_app,omitempty"`
	Query               string                      `json:"query,omitempty"`
	Status              string                      `json:"status,omitempty"`
	StartedAtMs         int64                       `json:"started_at_ms,omitempty"`
	CompletedAtMs       int64                       `json:"completed_at_ms,omitempty"`
	DurationMs          int64                       `json:"duration_ms,omitempty"`
	Attachments         []string                    `json:"attachments,omitempty"`
	Media               []MediaInput                `json:"media,omitempty"`
	Skills              []SkillInput                `json:"skills,omitempty"`
	Mentions            []MentionInput              `json:"mentions,omitempty"`
	Citations           *MemoryCitationMeta         `json:"citations,omitempty"`
	Subagents           []SubagentStateMeta         `json:"subagents,omitempty"`
	SystemEvents        []PendingSystemEvent        `json:"system_events,omitempty"`
	SchedulerEvent      *SchedulerEventMeta         `json:"scheduler_event,omitempty"`
	SessionProposal     *SessionProposalMeta        `json:"session_proposal,omitempty"`
	AnsweredInput       *AnsweredInputRecord        `json:"answered_input,omitempty"`
	ExtensionOverlays   map[string]*TurnItemOverlay `json:"extension_overlays,omitempty"`
	ApprovalOutcome     string                      `json:"approvalOutcome,omitempty"`
	HandlerAttribution  string                      `json:"handlerAttribution,omitempty"`
	CompactedFromTokens int64                       `json:"compacted_from_tokens,omitempty"`
	CompactedToTokens   int64                       `json:"compacted_to_tokens,omitempty"`
	ScheduledTaskID     string                      `json:"scheduled_task_id,omitempty"`
	ScheduledTaskTitle  string                      `json:"scheduled_task_title,omitempty"`
	FreshContext        bool                        `json:"fresh_context,omitempty"`
	DetailTruncated     bool                        `json:"detail_truncated,omitempty"`
	HasDetail           bool                        `json:"has_detail,omitempty"`
	// FoundCount is what a search matched or a listing holds, for a step whose
	// output was left out.
	FoundCount int `json:"found_count,omitempty"`
	// ClientMessageID is the client_message_id of the send that started this
	// turn, on its opening user item. A client matches it to its own copy of
	// the message (optimistic bubble or outbox entry) and shows one.
	ClientMessageID string `json:"client_message_id,omitempty"`
}

// NativeAnchor is a turn's own position in the agent's saved conversation. A
// branch uses it as it is; a missing anchor is never replaced by a count or a
// nearby position.
type NativeAnchor struct {
	// ThreadID is the native thread the positions belong to.
	ThreadID string `json:"thread_id"`
	// Start is the turn's prompt, for agents that branch before a message
	// (Pi entry ID, Grok prompt index).
	Start string `json:"start,omitempty"`
	// End is the turn's last message, for agents that branch after one (Claude
	// message ID, Antigravity message ID, Codex turn ID).
	End string `json:"end,omitempty"`
}

// HydrateTurn contains one turn reconstructed from provider history.
type HydrateTurn struct {
	TurnID        string     `json:"turn_id"`
	Status        string     `json:"status"`
	StartedAtMs   int64      `json:"started_at_ms,omitempty"`
	CompletedAtMs int64      `json:"completed_at_ms,omitempty"`
	DurationMs    int64      `json:"duration_ms,omitempty"`
	ErrorMessage  string     `json:"error_message,omitempty"`
	ErrorClass    string     `json:"error_class,omitempty"`
	ErrorResetAt  string     `json:"error_reset_at,omitempty"`
	PromptDropped bool       `json:"prompt_dropped,omitempty"`
	Items         []TurnItem `json:"items"`
	// EarlierStepsBefore is set on a turn too large for one page, which
	// carries its prompt and newest steps: the ID of the oldest step carried,
	// before which the rest load.
	EarlierStepsBefore string `json:"earlier_steps_before,omitempty"`
	// ItemCount is how many items such a turn has in all.
	ItemCount int `json:"item_count,omitempty"`
	// Anchor is nil when the agent did not report the turn's position.
	Anchor *NativeAnchor `json:"anchor,omitempty"`
}

// WholeCount is how many items the turn has, carried or not.
func (t HydrateTurn) WholeCount() int { return max(t.ItemCount, len(t.Items)) }

// PromptSuggestion holds a predicted next user message tied to a completed turn.
type PromptSuggestion struct {
	TurnID string `json:"turn_id"`
	Text   string `json:"text"`
}

// ExperimentalConfig persists opt-in experimental runtime switches on kongd.
type ExperimentalConfig struct {
	PromptSuggestions bool `json:"prompt_suggestions"`
}

// ExperimentalState reports active experimental switches and runtime support.
type ExperimentalState struct {
	Config                   ExperimentalConfig `json:"config"`
	SupportsPromptSuggestion bool               `json:"supports_prompt_suggestion"`
}

// Settled-session auto-archive retention options.
const (
	AutoArchiveSettledOff = "off"
	AutoArchiveSettled3d  = "3d"
	AutoArchiveSettled7d  = "7d"
	AutoArchiveSettled30d = "30d"

	DefaultAutoArchiveSettledAfter = AutoArchiveSettled3d
)

// ArchivePolicyConfig persists automatic archive retention rules on kongd.
type ArchivePolicyConfig struct {
	SettledAfter string `json:"settled_after"`
}

// NormalizeAutoArchiveSettledAfter canonicalizes the settled-session auto-archive retention value.
// Empty or unknown values default to "3d".
func NormalizeAutoArchiveSettledAfter(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case AutoArchiveSettledOff, "never", "disabled", "none", "0":
		return AutoArchiveSettledOff
	case AutoArchiveSettled3d, "3", "72h":
		return AutoArchiveSettled3d
	case AutoArchiveSettled7d, "7", "168h":
		return AutoArchiveSettled7d
	case AutoArchiveSettled30d, "30", "720h":
		return AutoArchiveSettled30d
	default:
		return DefaultAutoArchiveSettledAfter
	}
}

// NormalizeArchivePolicyConfig canonicalizes cfg with defaults.
func NormalizeArchivePolicyConfig(cfg ArchivePolicyConfig) ArchivePolicyConfig {
	return ArchivePolicyConfig{
		SettledAfter: NormalizeAutoArchiveSettledAfter(cfg.SettledAfter),
	}
}

// AutoArchiveSettledDuration returns the retention duration for a policy, or 0 when disabled ("off").
func AutoArchiveSettledDuration(policy string) time.Duration {
	switch NormalizeAutoArchiveSettledAfter(policy) {
	case AutoArchiveSettledOff:
		return 0
	case AutoArchiveSettled7d:
		return 7 * 24 * time.Hour
	case AutoArchiveSettled30d:
		return 30 * 24 * time.Hour
	default:
		return 3 * 24 * time.Hour
	}
}

// PendingSystemEvent represents a system-initiated notification waiting to run
// after the session's active turn finishes, kept separate from the human input queue.
type PendingSystemEvent struct {
	ID              string `json:"id"`
	CreatedAtMs     int64  `json:"created_at_ms"`
	Kind            string `json:"kind"`                        // TurnItemSource* (e.g. session_wake, session_message, extension_event, worktree_handoff, scheduler_relay)
	Status          string `json:"status,omitempty"`            // completed | failed | interrupted | ...
	Title           string `json:"title,omitempty"`             // Clean display title (never raw XML)
	SourceSessionID string `json:"source_session_id,omitempty"` // Optional session ID for "Open session"
	Detail          string `json:"detail,omitempty"`            // Extension source, branch/path, or status detail
	Body            string `json:"body,omitempty"`              // Clean expandable detail body
	CanSteer        bool   `json:"can_steer,omitempty"`         // The user may have it join the running turn (agent.turn.queue.steer)
	CanRemove       bool   `json:"can_remove,omitempty"`        // The user may delete it before the agent reads it (agent.turn.queue.remove)
}

// ClonePendingSystemEventSlice returns a copy of events (preserving nil for empty slices).
func ClonePendingSystemEventSlice(events []PendingSystemEvent) []PendingSystemEvent {
	if len(events) == 0 {
		return nil
	}
	out := make([]PendingSystemEvent, len(events))
	copy(out, events)
	return out
}

// QueuedTurn represents a user message queued while a session turn is running.
type QueuedTurn struct {
	ID              string         `json:"id"`
	CreatedAtMs     int64          `json:"created_at_ms"`
	Prompt          string         `json:"prompt"`
	ClientMessageID string         `json:"client_message_id,omitempty"`
	Engine          string         `json:"engine,omitempty"`
	Model           string         `json:"model,omitempty"`
	ReasoningEffort string         `json:"reasoning_effort,omitempty"`
	RuntimeMode     string         `json:"runtime_mode,omitempty"`
	ServiceTier     string         `json:"service_tier,omitempty"`
	Attachments     []string       `json:"attachments,omitempty"`
	Media           []MediaInput   `json:"media,omitempty"`
	Skills          []SkillInput   `json:"skills,omitempty"`
	Mentions        []MentionInput `json:"mentions,omitempty"`
	Priority        bool           `json:"priority,omitempty"`
	ScheduledTaskID string         `json:"scheduled_task_id,omitempty"`
	FreshContext    bool           `json:"fresh_context,omitempty"`
	ExtraContext    string         `json:"extra_context,omitempty"`
	SkipTranslation bool           `json:"skip_translation,omitempty"`
}

// EnqueueTurnResult reports the outcome of queueing a follow-up turn.
type EnqueueTurnResult struct {
	Session     Session      `json:"session"`
	Queued      *QueuedTurn  `json:"queued,omitempty"`
	QueuedTurns []QueuedTurn `json:"queued_turns"`
	Dispatched  bool         `json:"dispatched,omitempty"`
	TurnID      string       `json:"turn_id,omitempty"`
	// Replayed marks the outcome of an earlier request with the same
	// client_message_id. The message already exists on the server, so the
	// client drops its own optimistic copy instead of showing it twice. So it
	// is with light talk that a bot answered without starting a turn.
	Replayed bool `json:"replayed,omitempty"`
}

// SteerQueuedTurnResult reports the outcome of promoting a queued item into Turn.Steer (or starting it if idle).
type SteerQueuedTurnResult struct {
	Session     Session      `json:"session"`
	TurnID      string       `json:"turn_id"`
	Steered     bool         `json:"steered"`
	QueuedTurns []QueuedTurn `json:"queued_turns"`
}

// KnownTurnFingerprint summarizes one cached turn held by a client so
// agent.session.attach can omit unchanged historical turns on re-hydration.
type KnownTurnFingerprint struct {
	TurnID         string `json:"turn_id"`
	Status         string `json:"status"`
	ItemCount      int    `json:"item_count"`
	OverlayVersion *int64 `json:"overlay_version,omitempty"`
}

// SupplementalHistoryItem is a durable timeline item with its original turn,
// when known. It can be merged even when provider history is unavailable.
type SupplementalHistoryItem struct {
	TurnID string   `json:"turn_id,omitempty"`
	Item   TurnItem `json:"item"`
}

// HydrateResult contains bounded turn history for attaching a chat pane.
type HydrateResult struct {
	Session                Session               `json:"session"`
	Turns                  []HydrateTurn         `json:"turns"`
	Truncated              bool                  `json:"truncated,omitempty"`
	HasEarlierTurns        *bool                 `json:"has_earlier_turns,omitempty"`
	PreviousTurnID         string                `json:"previous_turn_id,omitempty"`
	IncrementalPrefixTurns int                   `json:"incremental_prefix_turns,omitempty"`
	Replayed               bool                  `json:"replayed,omitempty"`
	ReplayedEvents         []SessionEvent        `json:"replayed_events,omitempty"`
	ActiveTurnID           string                `json:"active_turn_id,omitempty"`
	LastSeq                uint64                `json:"last_seq,omitempty"`
	PendingRequests        []PendingRequest      `json:"pendingRequests,omitempty"`
	AnsweredInputs         []AnsweredInputRecord `json:"answeredInputs,omitempty"`
	QueuedTurns            []QueuedTurn          `json:"queued_turns,omitempty"`
	PendingSystemEvents    []PendingSystemEvent  `json:"pending_system_events,omitempty"`
	TokenUsage             *TokenUsageSnapshot   `json:"tokenUsage,omitempty"`
	TurnDiff               string                `json:"turnDiff,omitempty"`
	Goal                   *GoalState            `json:"goal,omitempty"`
	Warnings               []string              `json:"warnings,omitempty"`
	ModelReroute           string                `json:"modelReroute,omitempty"`
	PromptSuggestion       *PromptSuggestion     `json:"promptSuggestion,omitempty"`

	// A non-nil slice is an additive response, including when it is empty.
	SupplementalItems []SupplementalHistoryItem `json:"supplemental_items,omitzero"`
}

// SessionEventChunk carries multi-part chunk framing metadata for large stream deltas.
type SessionEventChunk struct {
	ChunkIndex int `json:"chunk_index,omitempty"`
	ChunkTotal int `json:"chunk_total,omitempty"`
}

// SessionEventErrorMeta carries warning/verification/reset metadata attached to error or warning events.
type SessionEventErrorMeta struct {
	WarningKey      string `json:"warning_key,omitempty"`
	VerificationURL string `json:"verification_url,omitempty"`
	ResetAt         string `json:"reset_at,omitempty"`
	ErrorClass      string `json:"error_class,omitempty"`
}

// SessionEventRetry carries retry backoff metadata for transient provider errors.
type SessionEventRetry struct {
	WillRetry        bool  `json:"will_retry,omitempty"`
	RetryAttempt     int   `json:"retry_attempt,omitempty"`
	RetryMaxAttempts int   `json:"retry_max_attempts,omitempty"`
	RetryDelayMs     int64 `json:"retry_delay_ms,omitempty"`
}

// SessionEventExtensions carries optional overlay payloads.
type SessionEventExtensions struct {
	Overlay *TurnItemOverlay `json:"overlay,omitempty"`
}

// SessionEvent is a live streamed update emitted to attached session subscribers.
type SessionEvent struct {
	Seq       uint64 `json:"seq,omitempty"`
	SessionID string `json:"session_id"`
	ThreadID  string `json:"thread_id,omitempty"`
	TurnID    string `json:"turn_id,omitempty"`
	ItemID    string `json:"item_id,omitempty"`
	Type      string `json:"type"`
	Phase     string `json:"phase,omitempty"`
	SessionEventChunk
	Delta          string `json:"delta,omitempty"`
	Text           string `json:"text,omitempty"`
	ThoughtSummary string `json:"thought_summary,omitempty"`
	ThoughtText    string `json:"thought_text,omitempty"`
	SummaryIndex   int64  `json:"summary_index,omitempty"`
	DurationMs     int64  `json:"duration_ms,omitempty"`
	CompletedAtMs  int64  `json:"completed_at_ms,omitempty"`
	Status         string `json:"status,omitempty"`
	Title          string `json:"title,omitempty"`
	Error          string `json:"error,omitempty"`
	SessionEventErrorMeta
	SessionEventRetry
	WillContinue            bool                 `json:"will_continue,omitempty"`
	PromptDropped           bool                 `json:"prompt_dropped,omitempty"`
	DiscardSteerIDs         []string             `json:"discard_steer_ids,omitempty"`
	DiscardItemIDs          []string             `json:"discard_item_ids,omitempty"`
	BackgroundTaskCount     int                  `json:"background_task_count,omitempty"`
	BackgroundWakeupPending bool                 `json:"background_wakeup_pending,omitempty"`
	Item                    *TurnItem            `json:"item,omitempty"`
	TurnItems               []TurnItem           `json:"turn_items,omitempty"`
	QueuedTurns             []QueuedTurn         `json:"queued_turns,omitempty"`
	PendingSystemEvents     []PendingSystemEvent `json:"pending_system_events,omitempty"`
	Request                 *PendingRequest      `json:"request,omitempty"`
	RequestID               string               `json:"requestId,omitempty"`
	RequestKind             PendingRequestKind   `json:"requestKind,omitempty"`
	Outcome                 string               `json:"outcome,omitempty"`
	HandlerAttribution      string               `json:"handlerAttribution,omitempty"`
	TokenUsage              *TokenUsageSnapshot  `json:"tokenUsage,omitempty"`
	Goal                    *GoalState           `json:"goal,omitempty"`
	SchedulerEvent          *SchedulerEventMeta  `json:"scheduler_event,omitempty"`
	SessionEventExtensions
	RawEvent json.RawMessage `json:"rawEvent,omitempty"`
}

// BinaryMode values select how Kong resolves external CLI binaries.
const (
	BinaryModeAuto    = "auto"
	BinaryModeManaged = "managed"
	BinaryModeCustom  = "custom"
)

// BinaryChannel selects the release stream used when checking for updates.
const (
	BinaryChannelStable = "stable"
	BinaryChannelBeta   = "beta"
)

// BinaryPhase values describe the active lifecycle state of CLI binary operations.
const (
	BinaryPhaseIdle        = "idle"
	BinaryPhaseChecking    = "checking"
	BinaryPhaseDownloading = "downloading"
	BinaryPhaseExtracting  = "extracting"
	BinaryPhaseVerifying   = "verifying"
	BinaryPhaseUpdating    = "updating"
	BinaryPhaseRemoving    = "removing"
	BinaryPhaseSucceeded   = "succeeded"
	BinaryPhaseFailed      = "failed"
	BinaryPhaseCancelled   = "cancelled"
)

// BinarySource values identify who installed or provides the active CLI binary.
const (
	BinarySourceManaged  = "managed"
	BinarySourceHomebrew = "homebrew"
	BinarySourceNpm      = "npm"
	BinarySourcePnpm     = "pnpm"
	BinarySourceBun      = "bun"
	BinarySourceYarn     = "yarn"
	BinarySourceVolta    = "volta"
	BinarySourceMise     = "mise"
	BinarySourceNative   = "native"
	BinarySourceVitePlus = "viteplus"
	BinarySourceSystem   = "system"
	BinarySourceCustom   = "custom"

	BinaryUpdatePolicyAuto   = "auto"   // Auto-check and update when idle (default)
	BinaryUpdatePolicyManual = "manual" // Manual check only

	DefaultBinaryCheckIntervalHours = 1
	MinBinaryCheckIntervalHours     = 1
	MaxBinaryCheckIntervalHours     = 24
)

// ProviderBinaryConfig persists user-configured CLI binary selection and update preferences.
type ProviderBinaryConfig struct {
	Mode               string  `json:"mode"` // "auto", "managed", "custom"
	CustomBinaryPath   string  `json:"custom_binary_path,omitempty"`
	Channel            string  `json:"channel"`                        // "stable", "beta"
	UpdatePolicy       string  `json:"update_policy,omitempty"`        // "auto", "manual"
	CheckIntervalHours float64 `json:"check_interval_hours,omitempty"` // 1..24, default 1
}

// ProviderReleaseAsset describes a downloadable Codex package release archive for a host target.
type ProviderReleaseAsset struct {
	Version      string `json:"version"`
	Target       string `json:"target"`
	URL          string `json:"url"`
	SHA256       string `json:"sha256,omitempty"`
	ArchiveBytes int64  `json:"archive_bytes,omitempty"`
}

// AntigravityReleaseAsset describes a verified Google Antigravity CLI release package.
type AntigravityReleaseAsset struct {
	Version        string `json:"version"`
	Target         string `json:"target"`
	URL            string `json:"url"`
	SHA512         string `json:"sha512,omitempty"`
	SHA256         string `json:"sha256,omitempty"`
	ArchiveBytes   int64  `json:"archive_bytes,omitempty"`
	Format         string `json:"format,omitempty"`          // "tar.gz" or "executable"
	ExecutableName string `json:"executable_name,omitempty"` // "antigravity" or "agy.exe"
}

// ProviderInstallOptions configures an on-demand managed Codex CLI installation.
type ProviderInstallOptions struct {
	Version   string `json:"version,omitempty"`
	Reinstall bool   `json:"reinstall,omitempty"`
}

// ExternalCLIAuth values classify passive authentication readiness for optional external CLIs.
const (
	ExternalCLIAuthAuthenticated   = "authenticated"
	ExternalCLIAuthUnauthenticated = "unauthenticated"
)

// ProviderBinaryState reports resolved binary metadata, compatibility, updates, and operation progress.
//
//archlint:allow ARCH-STATE flat JSON-RPC binary status wire payload
type ProviderBinaryState struct {
	Driver                string               `json:"driver"` // "codex"
	Config                ProviderBinaryConfig `json:"config"`
	Installed             bool                 `json:"installed"`
	ExecutablePath        string               `json:"executable_path,omitempty"`
	RealExecutablePath    string               `json:"real_executable_path,omitempty"`
	Source                string               `json:"source,omitempty"`
	InstalledVersion      string               `json:"installed_version,omitempty"`
	AuthStatus            string               `json:"auth_status,omitempty"` // "", "authenticated", "unauthenticated"
	ManagedInstalled      bool                 `json:"managed_installed"`
	ManagedVersion        string               `json:"managed_version,omitempty"`
	ManagedExecutablePath string               `json:"managed_executable_path,omitempty"`
	Compatibility         string               `json:"compatibility,omitempty"` // "supported", "legacy", "unavailable"
	ProtocolMode          string               `json:"protocol_mode,omitempty"` // "v2", "legacy"
	LatestVersion         string               `json:"latest_version,omitempty"`
	UpdateAvailable       bool                 `json:"update_available"`
	UpdateCommand         string               `json:"update_command,omitempty"`
	CanInstallManaged     bool                 `json:"can_install_managed"`
	CanUpdate             bool                 `json:"can_update"`
	CanRemoveManaged      bool                 `json:"can_remove_managed"`
	CanRemove             bool                 `json:"can_remove,omitempty"`
	RemoveCommand         string               `json:"remove_command,omitempty"`
	RemoveBin             string               `json:"-"`
	RemoveArgs            []string             `json:"-"`
	RemoveEnv             []string             `json:"-"`
	RemovePaths           []string             `json:"-"`
	ActiveSessionCount    int                  `json:"active_session_count"`
	DaemonRunning         bool                 `json:"daemon_running"`
	DaemonBinaryPath      string               `json:"daemon_binary_path,omitempty"`
	RestartRequired       bool                 `json:"restart_required"`
	Phase                 string               `json:"phase"`
	OperationID           string               `json:"operation_id,omitempty"`
	TargetVersion         string               `json:"target_version,omitempty"`
	DownloadedBytes       int64                `json:"downloaded_bytes"`
	TotalBytes            int64                `json:"total_bytes"`
	ProgressLine          string               `json:"progress_line,omitempty"`
	ErrorKind             string               `json:"error_kind,omitempty"`
	ErrorDetail           string               `json:"error_detail,omitempty"`
	LastCheckedAt         int64                `json:"last_checked_at,omitempty"`
}

// KongCLIPathSetup describes the shell startup configuration file where Kong's CLI folder can be added to PATH.
type KongCLIPathSetup struct {
	File  string `json:"file"`
	Added bool   `json:"added"`
}

// KongCLICommandState reports installation and PATH status for Kong's own `kong` command-line tool.
type KongCLICommandState struct {
	Supported     bool              `json:"supported"`
	InstalledPath string            `json:"installed_path"`
	OnPath        bool              `json:"on_path"`
	LauncherPath  string            `json:"launcher_path,omitempty"`
	ShadowedBy    string            `json:"shadowed_by"`
	PathSetup     *KongCLIPathSetup `json:"path_setup"`
	ErrorKind     string            `json:"error_kind,omitempty"`
	ErrorPath     string            `json:"error_path,omitempty"`
	ErrorDetail   string            `json:"error_detail,omitempty"`
}

// ClonePendingRequest returns a deep copy of r with all slice and pointer fields cloned.
func ClonePendingRequest(r PendingRequest) PendingRequest {
	cp := r
	cp.Card = CloneRequestCard(r.Card)
	if len(r.ExecpolicyAmendment) > 0 {
		cp.ExecpolicyAmendment = append([]string(nil), r.ExecpolicyAmendment...)
	}
	if r.NetworkPolicyAmendment != nil {
		nr := *r.NetworkPolicyAmendment
		cp.NetworkPolicyAmendment = &nr
	}
	if len(r.Changes) > 0 {
		cp.Changes = append([]FileChangeSummary(nil), r.Changes...)
	}
	if r.Permissions != nil {
		p := *r.Permissions
		p.ReadRoots = append([]string(nil), p.ReadRoots...)
		p.WriteRoots = append([]string(nil), p.WriteRoots...)
		p.NetworkHosts = append([]string(nil), p.NetworkHosts...)
		p.MacOSSummary = append([]string(nil), p.MacOSSummary...)
		cp.Permissions = &p
	}
	if len(r.Questions) > 0 {
		qs := make([]PendingQuestion, len(r.Questions))
		for i, q := range r.Questions {
			qc := q
			if len(q.Options) > 0 {
				qc.Options = append([]PendingQuestionOption(nil), q.Options...)
			}
			qs[i] = qc
		}
		cp.Questions = qs
	}
	if len(r.ElicitationFields) > 0 {
		fs := make([]ElicitationField, len(r.ElicitationFields))
		for i, f := range r.ElicitationFields {
			fc := f
			if len(f.Options) > 0 {
				fc.Options = append([]ElicitationOption(nil), f.Options...)
			}
			if len(f.Default) > 0 {
				fc.Default = append([]string(nil), f.Default...)
			}
			if f.MinValue != nil {
				v := *f.MinValue
				fc.MinValue = &v
			}
			if f.MaxValue != nil {
				v := *f.MaxValue
				fc.MaxValue = &v
			}
			if f.MinLength != nil {
				v := *f.MinLength
				fc.MinLength = &v
			}
			if f.MaxLength != nil {
				v := *f.MaxLength
				fc.MaxLength = &v
			}
			if f.MinItems != nil {
				v := *f.MinItems
				fc.MinItems = &v
			}
			if f.MaxItems != nil {
				v := *f.MaxItems
				fc.MaxItems = &v
			}
			fs[i] = fc
		}
		cp.ElicitationFields = fs
	}
	cp.ExtensionOverlays = CloneOverlayMap(r.ExtensionOverlays)
	return cp
}

// CloneTokenUsage returns a copy of u (including ModelContextWindow), or nil when u is nil.
func CloneTokenUsage(u *TokenUsageSnapshot) *TokenUsageSnapshot {
	if u == nil {
		return nil
	}
	cp := *u
	if u.ModelContextWindow != nil {
		v := *u.ModelContextWindow
		cp.ModelContextWindow = &v
	}
	return &cp
}
