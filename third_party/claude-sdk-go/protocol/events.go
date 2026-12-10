package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// FrameMeta captures envelope metadata common across incoming Claude CLI NDJSON frames.
type FrameMeta struct {
	Type             string          `json:"type"`
	Subtype          string          `json:"subtype,omitempty"`
	SessionID        string          `json:"session_id,omitempty"`
	UUID             string          `json:"uuid,omitempty"`
	ParentToolUseID  string          `json:"parent_tool_use_id,omitempty"`
	UserMessageUUID  string          `json:"user_message_uuid,omitempty"`
	UserMessageUUIDs []string        `json:"user_message_uuids,omitempty"`
	Raw              json.RawMessage `json:"-"`
}

// Event is a sealed typed event decoded from a Claude Code `stream-json` NDJSON frame.
type Event interface {
	EventType() string
	Meta() FrameMeta
	isClaudeEvent()
}

// ControlRequestEvent wraps a CLI-initiated bidirectional control request (`can_use_tool`, `elicitation`, `request_user_dialog`, hooks).
type ControlRequestEvent struct {
	MetaData FrameMeta
	Envelope ControlRequestEnvelope
	Subtype  string
}

func (e ControlRequestEvent) EventType() string { return "control_request" }
func (e ControlRequestEvent) Meta() FrameMeta   { return e.MetaData }
func (ControlRequestEvent) isClaudeEvent()      {}

// ControlCancelRequestEvent requests cancellation of an earlier inbound `control_request`.
type ControlCancelRequestEvent struct {
	MetaData  FrameMeta
	RequestID string
}

func (e ControlCancelRequestEvent) EventType() string { return "control_cancel_request" }
func (e ControlCancelRequestEvent) Meta() FrameMeta   { return e.MetaData }
func (ControlCancelRequestEvent) isClaudeEvent()      {}

// ControlResponseEvent wraps a `control_response` NDJSON frame.
type ControlResponseEvent struct {
	MetaData FrameMeta
	Envelope ControlResponseEnvelope
}

func (e ControlResponseEvent) EventType() string { return "control_response" }
func (e ControlResponseEvent) Meta() FrameMeta   { return e.MetaData }
func (ControlResponseEvent) isClaudeEvent()      {}

// CommandLifecycleEvent reports queue/start/completion/cancellation state transitions for user prompts and steers.
type CommandLifecycleEvent struct {
	MetaData    FrameMeta
	CommandUUID string
	State       string
}

func (e CommandLifecycleEvent) EventType() string { return "command_lifecycle" }
func (e CommandLifecycleEvent) Meta() FrameMeta   { return e.MetaData }
func (CommandLifecycleEvent) isClaudeEvent()      {}

// ConversationResetEvent signals a top-level or system-scoped conversation context reset.
type ConversationResetEvent struct {
	MetaData FrameMeta
}

func (e ConversationResetEvent) EventType() string { return "conversation_reset" }
func (e ConversationResetEvent) Meta() FrameMeta   { return e.MetaData }
func (ConversationResetEvent) isClaudeEvent()      {}

// KeepAliveEvent carries a `keep_alive` liveness heartbeat. Claude Code emits it
// periodically, for example while a long-running control request is in progress.
// It has no payload and is never conversation content.
type KeepAliveEvent struct {
	MetaData FrameMeta
}

func (e KeepAliveEvent) EventType() string { return "keep_alive" }
func (e KeepAliveEvent) Meta() FrameMeta   { return e.MetaData }
func (KeepAliveEvent) isClaudeEvent()      {}

// SystemInitEvent carries `system` (`subtype: "init"`) session initialization metadata.
type SystemInitEvent struct {
	MetaData FrameMeta
	Frame    SystemInitFrame
}

func (e SystemInitEvent) EventType() string { return "system:init" }
func (e SystemInitEvent) Meta() FrameMeta   { return e.MetaData }
func (SystemInitEvent) isClaudeEvent()      {}

// SystemStatusEvent carries `system` (`subtype: "status"`) updates for permission mode, requesting, or compaction.
type SystemStatusEvent struct {
	MetaData       FrameMeta
	Status         *string
	CompactResult  *string
	CompactError   string
	PermissionMode string
}

func (e SystemStatusEvent) EventType() string { return "system:status" }
func (e SystemStatusEvent) Meta() FrameMeta   { return e.MetaData }
func (SystemStatusEvent) isClaudeEvent()      {}

// ResolveCompactionFinalStatus maps `compact_result`, interrupt state, and error text to `"completed"`, `"interrupted"`, or `"failed"`.
func (e SystemStatusEvent) ResolveCompactionFinalStatus(wasUserInterrupted bool) string {
	compactRes := ""
	if e.CompactResult != nil {
		compactRes = strings.ToLower(strings.TrimSpace(*e.CompactResult))
	}
	errTxt := strings.TrimSpace(e.CompactError)
	if compactRes == "failed" {
		if wasUserInterrupted {
			return "interrupted"
		}
		return "failed"
	}
	if compactRes != "success" {
		if wasUserInterrupted || errTxt == "" {
			return "interrupted"
		}
		return "failed"
	}
	return "completed"
}

// SystemTitleChangedEvent carries `system` (`subtype: "session_title_changed"`).
type SystemTitleChangedEvent struct {
	MetaData FrameMeta
	Title    string
}

func (e SystemTitleChangedEvent) EventType() string { return "system:session_title_changed" }
func (e SystemTitleChangedEvent) Meta() FrameMeta   { return e.MetaData }
func (SystemTitleChangedEvent) isClaudeEvent()      {}

// BackgroundTaskInfo describes one active CLI background task inside `system` (`subtype: "background_tasks_changed"`).
type BackgroundTaskInfo struct {
	TaskID   string `json:"task_id"`
	ID       string `json:"id"`
	TaskType string `json:"task_type"`
	Type     string `json:"type"`
	// ParentTaskID names the subagent task that launched this entry. It is absent when
	// the main thread launched the task or the launcher is no longer tracked.
	ParentTaskID string `json:"parent_task_id,omitempty"`
	Description  string `json:"description"`
	Command      string `json:"command"`
}

// EffectiveID returns the normalized task identifier.
func (t BackgroundTaskInfo) EffectiveID() string {
	if s := strings.TrimSpace(t.TaskID); s != "" {
		return s
	}
	return strings.TrimSpace(t.ID)
}

// EffectiveDescription returns the trimmed description or fallback command string.
func (t BackgroundTaskInfo) EffectiveDescription() string {
	if s := strings.TrimSpace(t.Description); s != "" {
		return s
	}
	return strings.TrimSpace(t.Command)
}

// EffectiveType returns the lowercased task type string.
func (t BackgroundTaskInfo) EffectiveType() string {
	if s := strings.ToLower(strings.TrimSpace(t.TaskType)); s != "" {
		return s
	}
	return strings.ToLower(strings.TrimSpace(t.Type))
}

// IsMonitor reports whether this task is a background file/process monitor.
func (t BackgroundTaskInfo) IsMonitor() bool {
	return strings.Contains(t.EffectiveType(), "monitor")
}

// IsWakeup reports whether this task is a scheduled wakeup or pure sleep timer.
func (t BackgroundTaskInfo) IsWakeup() bool {
	tt := t.EffectiveType()
	if strings.Contains(tt, "wakeup") || strings.Contains(tt, "schedule") {
		return true
	}
	cmd := strings.TrimSpace(t.Command)
	if cmd == "" {
		cmd = strings.TrimSpace(t.Description)
	}
	return IsSleepTimerCommand(cmd)
}

// BackgroundTasksChangedEvent carries `system` (`subtype: "background_tasks_changed"`).
type BackgroundTasksChangedEvent struct {
	MetaData FrameMeta
	Tasks    []BackgroundTaskInfo
}

func (e BackgroundTasksChangedEvent) EventType() string { return "system:background_tasks_changed" }
func (e BackgroundTasksChangedEvent) Meta() FrameMeta   { return e.MetaData }
func (BackgroundTasksChangedEvent) isClaudeEvent()      {}

// SystemInformationalEvent carries `system` (`subtype: "informational"` or `"model_refusal_fallback"`).
type SystemInformationalEvent struct {
	MetaData            FrameMeta
	Message             string
	Text                string
	PreventContinuation bool
}

func (e SystemInformationalEvent) EventType() string { return "system:" + e.MetaData.Subtype }
func (e SystemInformationalEvent) Meta() FrameMeta   { return e.MetaData }
func (SystemInformationalEvent) isClaudeEvent()      {}

// EffectiveMessage returns trimmed Message or Text.
func (e SystemInformationalEvent) EffectiveMessage() string {
	if s := strings.TrimSpace(e.Message); s != "" {
		return s
	}
	return strings.TrimSpace(e.Text)
}

// ShouldEmitWarning reports whether the message should be surfaced to the user,
// suppressing passive `"Stop says:"` hook messages unless `prevent_continuation` is set.
func (e SystemInformationalEvent) ShouldEmitWarning() bool {
	msg := e.EffectiveMessage()
	return msg != "" && (e.PreventContinuation || !strings.HasPrefix(msg, "Stop says:"))
}

// SystemUIPanesEvent carries `system` (`subtype: "ui_panes"`).
type SystemUIPanesEvent struct {
	MetaData         FrameMeta
	FocusRequestedID string
}

func (e SystemUIPanesEvent) EventType() string { return "system:ui_panes" }
func (e SystemUIPanesEvent) Meta() FrameMeta   { return e.MetaData }
func (SystemUIPanesEvent) isClaudeEvent()      {}

// CompactBoundaryMetadata carries token counts and partial preservation metadata for `compact_boundary`.
type CompactBoundaryMetadata struct {
	PreTokens         int64           `json:"pre_tokens"`
	PostTokens        int64           `json:"post_tokens"`
	PreservedSegment  json.RawMessage `json:"preserved_segment,omitempty"`
	PreservedMessages json.RawMessage `json:"preserved_messages,omitempty"`
}

// IsPartial reports whether the compaction retained part of the prior turn segment or messages.
func (m *CompactBoundaryMetadata) IsPartial() bool {
	if m == nil {
		return false
	}
	return len(bytes.TrimSpace(m.PreservedSegment)) > 0 || len(bytes.TrimSpace(m.PreservedMessages)) > 0
}

// CompactBoundaryEvent carries `system` (`subtype: "compact_boundary"`).
type CompactBoundaryEvent struct {
	MetaData        FrameMeta
	CompactMetadata *CompactBoundaryMetadata
}

func (e CompactBoundaryEvent) EventType() string { return "system:compact_boundary" }
func (e CompactBoundaryEvent) Meta() FrameMeta   { return e.MetaData }
func (CompactBoundaryEvent) isClaudeEvent()      {}

// TaskStartedEvent carries `system` (`subtype: "task_started"`).
type TaskStartedEvent struct {
	MetaData FrameMeta
	Frame    TaskStartedFrame
}

func (e TaskStartedEvent) EventType() string { return "system:task_started" }
func (e TaskStartedEvent) Meta() FrameMeta   { return e.MetaData }
func (TaskStartedEvent) isClaudeEvent()      {}

// TaskProgressFrame decodes `system` (`subtype: "task_progress"`) frames.
type TaskProgressFrame struct {
	TaskID           string                  `json:"task_id"`
	ToolUseID        string                  `json:"tool_use_id"`
	Description      string                  `json:"description"`
	WorkflowProgress []WorkflowProgressEntry `json:"workflow_progress,omitempty"`
	Usage            *TaskUsage              `json:"usage,omitempty"`
}

// TaskProgressEvent carries `system` (`subtype: "task_progress"`).
type TaskProgressEvent struct {
	MetaData FrameMeta
	Frame    TaskProgressFrame
}

func (e TaskProgressEvent) EventType() string { return "system:task_progress" }
func (e TaskProgressEvent) Meta() FrameMeta   { return e.MetaData }
func (TaskProgressEvent) isClaudeEvent()      {}

// TaskNotificationFrame decodes `system` (`subtype: "task_notification"`) frames.
type TaskNotificationFrame struct {
	TaskID    string `json:"task_id"`
	ToolUseID string `json:"tool_use_id"`
	Status    string `json:"status"`
	Summary   string `json:"summary"`
	// OwnedBySubagent marks a notice that Claude Code delivered to the subagent that
	// launched the task, so the main thread does not replay it and must not wake for it.
	OwnedBySubagent bool       `json:"owned_by_subagent,omitempty"`
	OutputFile      string     `json:"output_file"`
	Usage           *TaskUsage `json:"usage,omitempty"`
}

// TaskNotificationEvent carries `system` (`subtype: "task_notification"`).
type TaskNotificationEvent struct {
	MetaData FrameMeta
	Frame    TaskNotificationFrame
}

func (e TaskNotificationEvent) EventType() string { return "system:task_notification" }
func (e TaskNotificationEvent) Meta() FrameMeta   { return e.MetaData }
func (TaskNotificationEvent) isClaudeEvent()      {}

// ScheduledTaskFireEvent carries `system` (`subtype: "scheduled_task_fire"`),
// emitted when a session cron or self-paced wakeup fires.
type ScheduledTaskFireEvent struct {
	MetaData FrameMeta
	TaskID   string `json:"taskId"`
	Cron     string `json:"cron"`
	CronKind string `json:"cronKind"`
	TaskKind string `json:"taskKind"`
	Prompt   string `json:"prompt"`
	Content  string `json:"content"`
}

func (e ScheduledTaskFireEvent) EventType() string { return "system:scheduled_task_fire" }
func (e ScheduledTaskFireEvent) Meta() FrameMeta   { return e.MetaData }
func (ScheduledTaskFireEvent) isClaudeEvent()      {}

// SessionCronCarryTask is one job inside a `session_cron_carry` attachment.
type SessionCronCarryTask struct {
	ID        string `json:"id"`
	Cron      string `json:"cron"`
	Prompt    string `json:"prompt"`
	CreatedAt int64  `json:"createdAt"`
	Recurring bool   `json:"recurring"`
}

// SessionCronCarryEvent carries transcript attachment metadata that rehydrates
// live session cron jobs after compaction or resume.
type SessionCronCarryEvent struct {
	MetaData FrameMeta
	Tasks    []SessionCronCarryTask
}

func (e SessionCronCarryEvent) EventType() string { return "attachment:session_cron_carry" }
func (e SessionCronCarryEvent) Meta() FrameMeta   { return e.MetaData }
func (SessionCronCarryEvent) isClaudeEvent()      {}

// TaskUpdatedEvent carries `system` (`subtype: "task_updated"`).
type TaskUpdatedEvent struct {
	MetaData FrameMeta
	TaskID   string          `json:"task_id"`
	Patch    json.RawMessage `json:"patch,omitempty"`
}

func (e TaskUpdatedEvent) EventType() string { return "system:task_updated" }
func (e TaskUpdatedEvent) Meta() FrameMeta   { return e.MetaData }
func (TaskUpdatedEvent) isClaudeEvent()      {}

// APIRetryEvent carries `system` (`subtype: "api_retry"`).
type APIRetryEvent struct {
	MetaData     FrameMeta
	Error        string
	Message      string
	Attempt      int
	MaxAttempts  int
	MaxRetries   int
	RetryDelayMs int64
}

func (e APIRetryEvent) EventType() string { return "system:api_retry" }
func (e APIRetryEvent) Meta() FrameMeta   { return e.MetaData }
func (APIRetryEvent) isClaudeEvent()      {}

// EffectiveMessage returns Message if non-empty, otherwise Error.
func (e APIRetryEvent) EffectiveMessage() string {
	if s := strings.TrimSpace(e.Message); s != "" {
		return s
	}
	return strings.TrimSpace(e.Error)
}

// EffectiveMaxAttempts returns MaxAttempts if positive, otherwise MaxRetries.
func (e APIRetryEvent) EffectiveMaxAttempts() int {
	if e.MaxAttempts != 0 {
		return e.MaxAttempts
	}
	return e.MaxRetries
}

// SystemHookEvent carries `system` (`subtype: "hook_started"` or `"hook_response"`).
type SystemHookEvent struct {
	MetaData  FrameMeta
	HookID    string
	HookName  string
	HookEvent string
	Outcome   string
	ExitCode  *int
}

func (e SystemHookEvent) EventType() string { return "system:" + e.MetaData.Subtype }
func (e SystemHookEvent) Meta() FrameMeta   { return e.MetaData }
func (SystemHookEvent) isClaudeEvent()      {}

// CommandsChangedEvent carries `system` (`subtype: "commands_changed"`).
type CommandsChangedEvent struct {
	MetaData FrameMeta
	Commands json.RawMessage `json:"commands,omitempty"`
}

func (e CommandsChangedEvent) EventType() string { return "system:commands_changed" }
func (e CommandsChangedEvent) Meta() FrameMeta   { return e.MetaData }
func (CommandsChangedEvent) isClaudeEvent()      {}

// ThinkingTokensEvent carries `system` (`subtype: "thinking_tokens"`).
type ThinkingTokensEvent struct {
	MetaData             FrameMeta
	EstimatedTokens      int64 `json:"estimated_tokens"`
	EstimatedTokensDelta int64 `json:"estimated_tokens_delta"`
}

func (e ThinkingTokensEvent) EventType() string { return "system:thinking_tokens" }
func (e ThinkingTokensEvent) Meta() FrameMeta   { return e.MetaData }
func (ThinkingTokensEvent) isClaudeEvent()      {}

// UnknownSystemEvent wraps an unrecognized `system` subtype without dropping its metadata.
type UnknownSystemEvent struct {
	MetaData FrameMeta
}

func (e UnknownSystemEvent) EventType() string { return "system:" + e.MetaData.Subtype }
func (e UnknownSystemEvent) Meta() FrameMeta   { return e.MetaData }
func (UnknownSystemEvent) isClaudeEvent()      {}

// RateLimitInfo decodes the quota bucket info in a `rate_limit_event` frame or API error parameter.
type RateLimitInfo struct {
	Status         string   `json:"status"`
	RateLimitType  string   `json:"rateLimitType"`
	ResetsAt       *float64 `json:"resetsAt"`
	OverageStatus  string   `json:"overageStatus"`
	IsUsingOverage bool     `json:"isUsingOverage"`
	OverageInUse   bool     `json:"overageInUse"`
}

// EffectiveLimitType returns RateLimitType trimmed, defaulting to `"unknown"`.
func (r *RateLimitInfo) EffectiveLimitType() string {
	if r == nil {
		return "unknown"
	}
	if s := strings.TrimSpace(r.RateLimitType); s != "" {
		return s
	}
	return "unknown"
}

// IsOverageAllowed reports whether traffic is still allowed or falling back to overage capacity.
func (r *RateLimitInfo) IsOverageAllowed() bool {
	if r == nil {
		return false
	}
	return r.OverageStatus == "allowed" ||
		r.OverageStatus == "allowed_warning" ||
		r.IsUsingOverage ||
		r.OverageInUse
}

// ResetsAtUnix returns the integer Unix timestamp (seconds) if provided and positive.
func (r *RateLimitInfo) ResetsAtUnix() int64 {
	if r == nil || r.ResetsAt == nil || *r.ResetsAt <= 0 {
		return 0
	}
	return int64(*r.ResetsAt)
}

// FormatUsageLimitNotice formats a user-facing rate-limit notice matching Claude quota buckets.
func FormatUsageLimitNotice(limitType string, resetsAtUnix int64, scopedName string, now time.Time) string {
	label := "Claude usage limit"
	switch limitType {
	case "five_hour":
		label = "Claude 5-hour session limit"
	case "seven_day":
		label = "Claude weekly limit"
	case "seven_day_overage_included":
		if strings.TrimSpace(scopedName) != "" {
			label = fmt.Sprintf("Claude weekly %s limit", strings.TrimSpace(scopedName))
		} else {
			label = "Claude weekly model limit"
		}
	}
	if resetsAtUnix > 0 {
		rem := time.Unix(resetsAtUnix, 0).Sub(now)
		if rem > time.Minute {
			hours := int(rem.Hours())
			mins := int(rem.Minutes()) % 60
			if hours >= 24 {
				days := hours / 24
				remHours := hours % 24
				return fmt.Sprintf("%s reached · resets in %dd %dh. Waiting for window to reopen (or press Stop).", label, days, remHours)
			}
			if hours > 0 {
				return fmt.Sprintf("%s reached · resets in %dh %dm. Waiting for window to reopen (or press Stop).", label, hours, mins)
			}
			return fmt.Sprintf("%s reached · resets in %dm. Waiting for window to reopen (or press Stop).", label, mins)
		}
	}
	return fmt.Sprintf("%s reached. Waiting for window to reopen (or press Stop).", label)
}

// RateLimitEvent carries a `rate_limit_event` NDJSON frame.
type RateLimitEvent struct {
	MetaData      FrameMeta
	RateLimitInfo *RateLimitInfo
}

func (e RateLimitEvent) EventType() string { return "rate_limit_event" }
func (e RateLimitEvent) Meta() FrameMeta   { return e.MetaData }
func (RateLimitEvent) isClaudeEvent()      {}

// PromptSuggestionEvent carries a `prompt_suggestion` NDJSON frame.
type PromptSuggestionEvent struct {
	MetaData   FrameMeta
	Suggestion string
	Text       string
}

func (e PromptSuggestionEvent) EventType() string { return "prompt_suggestion" }
func (e PromptSuggestionEvent) Meta() FrameMeta   { return e.MetaData }
func (PromptSuggestionEvent) isClaudeEvent()      {}

// EffectiveText returns trimmed Suggestion or fallback Text.
func (e PromptSuggestionEvent) EffectiveText() string {
	if s := strings.TrimSpace(e.Suggestion); s != "" {
		return s
	}
	return strings.TrimSpace(e.Text)
}

// StreamCacheCreation breaks down ephemeral prompt-cache write tokens by TTL tier.
type StreamCacheCreation struct {
	Ephemeral1hInputTokens int64 `json:"ephemeral_1h_input_tokens"`
	Ephemeral5mInputTokens int64 `json:"ephemeral_5m_input_tokens"`
}

// StreamMessageUsage captures step-level usage attached to `stream_event.event.message` or `assistant.message`.
type StreamMessageUsage struct {
	InputTokens              int64                           `json:"input_tokens"`
	CacheCreationInputTokens int64                           `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64                           `json:"cache_read_input_tokens"`
	OutputTokens             int64                           `json:"output_tokens"`
	Iterations               []UsageIteration                `json:"iterations,omitempty"`
	CacheCreation            *StreamCacheCreation            `json:"cache_creation,omitempty"`
	OutputTokensDetails      *ResultFrameOutputTokensDetails `json:"output_tokens_details,omitempty"`
}

// StreamDeltaUsage captures incremental `message_delta` token usage fields.
type StreamDeltaUsage struct {
	InputTokens              *int64                          `json:"input_tokens,omitempty"`
	CacheCreationInputTokens *int64                          `json:"cache_creation_input_tokens,omitempty"`
	CacheReadInputTokens     *int64                          `json:"cache_read_input_tokens,omitempty"`
	OutputTokens             int64                           `json:"output_tokens"`
	Iterations               []UsageIteration                `json:"iterations,omitempty"`
	OutputTokensDetails      *ResultFrameOutputTokensDetails `json:"output_tokens_details,omitempty"`
}

// StreamMessage describes `stream_event.event.message`.
type StreamMessage struct {
	ID    string              `json:"id,omitempty"`
	Model string              `json:"model"`
	Usage *StreamMessageUsage `json:"usage"`
}

// StreamContentBlock describes `stream_event.event.content_block`.
type StreamContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Thinking string `json:"thinking"`
}

// StreamDelta describes `stream_event.event.delta`.
type StreamDelta struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Thinking string `json:"thinking"`
}

// StreamInnerEvent describes the Anthropic SDK `stream_event.event` object.
type StreamInnerEvent struct {
	Type         string              `json:"type"`
	Index        int                 `json:"index"`
	ContentBlock *StreamContentBlock `json:"content_block,omitempty"`
	Message      *StreamMessage      `json:"message"`
	Usage        *StreamDeltaUsage   `json:"usage,omitempty"`
	Delta        StreamDelta         `json:"delta"`
}

// StreamEvent carries a `stream_event` NDJSON frame.
type StreamEvent struct {
	MetaData FrameMeta
	Event    StreamInnerEvent
}

func (e StreamEvent) EventType() string { return "stream_event" }
func (e StreamEvent) Meta() FrameMeta   { return e.MetaData }
func (StreamEvent) isClaudeEvent()      {}

// AssistantAPIErrorParams holds optional rate_limit_info attached to an `assistant` error frame.
type AssistantAPIErrorParams struct {
	RateLimitInfo json.RawMessage `json:"rate_limit_info,omitempty"`
}

// AssistantMessage describes the payload under `assistant.message`.
type AssistantMessage struct {
	ID      string              `json:"id,omitempty"`
	Model   string              `json:"model,omitempty"`
	Usage   *StreamMessageUsage `json:"usage,omitempty"`
	Content []ContentBlock      `json:"content"`
}

// AssistantEvent carries an `assistant` NDJSON frame.
type AssistantEvent struct {
	MetaData           FrameMeta
	LocalCommandSource string
	LocalCommand       string
	Error              string
	Message            AssistantMessage
	ToolUseResult      json.RawMessage
	ToolResultMeta     json.RawMessage
	APIErrorParams     *AssistantAPIErrorParams
}

func (e AssistantEvent) EventType() string { return "assistant" }
func (e AssistantEvent) Meta() FrameMeta   { return e.MetaData }
func (AssistantEvent) isClaudeEvent()      {}

// UserMessagePayload holds the `message` envelope inside a `user` NDJSON frame.
type UserMessagePayload struct {
	Role    string          `json:"role,omitempty"`
	Content json.RawMessage `json:"content,omitempty"`
}

// UserEvent carries a `user` NDJSON frame (prompt echo or tool results).
type UserEvent struct {
	MetaData       FrameMeta
	IsSynthetic    bool
	Message        UserMessagePayload
	ToolUseResult  json.RawMessage
	ToolResultMeta json.RawMessage
}

func (e UserEvent) EventType() string { return "user" }
func (e UserEvent) Meta() FrameMeta   { return e.MetaData }
func (UserEvent) isClaudeEvent()      {}

// DecodeToolResults extracts `ToolResultBlock` elements when `Message.Content` is a JSON block array.
func (e UserEvent) DecodeToolResults() ([]ToolResultBlock, bool) {
	trimmed := bytes.TrimSpace(e.Message.Content)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, false
	}
	var blocks []ToolResultBlock
	if json.Unmarshal(trimmed, &blocks) != nil {
		return nil, false
	}
	return blocks, true
}

// ResultEvent carries a terminal `result` NDJSON frame.
type ResultEvent struct {
	MetaData FrameMeta
	Frame    ResultFrame
}

func (e ResultEvent) EventType() string { return "result" }
func (e ResultEvent) Meta() FrameMeta   { return e.MetaData }
func (ResultEvent) isClaudeEvent()      {}

// UnknownFrameEvent wraps an unrecognized top-level frame type without failing decoding.
type UnknownFrameEvent struct {
	MetaData FrameMeta
}

func (e UnknownFrameEvent) EventType() string { return e.MetaData.Type }
func (e UnknownFrameEvent) Meta() FrameMeta   { return e.MetaData }
func (UnknownFrameEvent) isClaudeEvent()      {}

// DecodeFrame parses one raw Claude Code `stream-json` NDJSON line into a typed Event.
func DecodeFrame(line []byte) (Event, error) {
	trimmed := bytes.TrimSpace(line)
	var meta FrameMeta
	if err := json.Unmarshal(trimmed, &meta); err != nil {
		return nil, err
	}
	meta.Raw = append(json.RawMessage(nil), trimmed...)

	switch meta.Type {
	case "control_request":
		var env ControlRequestEnvelope
		if err := json.Unmarshal(trimmed, &env); err != nil {
			return nil, err
		}
		var sub struct {
			Subtype string `json:"subtype"`
		}
		_ = json.Unmarshal(env.Request, &sub)
		return ControlRequestEvent{MetaData: meta, Envelope: env, Subtype: sub.Subtype}, nil

	case "control_cancel_request":
		var f struct {
			RequestID string `json:"request_id"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return ControlCancelRequestEvent{MetaData: meta, RequestID: strings.TrimSpace(f.RequestID)}, nil

	case "control_response":
		var env ControlResponseEnvelope
		if err := json.Unmarshal(trimmed, &env); err != nil {
			return nil, err
		}
		return ControlResponseEvent{MetaData: meta, Envelope: env}, nil

	case "command_lifecycle":
		var f struct {
			CommandUUID string `json:"command_uuid"`
			State       string `json:"state"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return CommandLifecycleEvent{
			MetaData:    meta,
			CommandUUID: strings.TrimSpace(f.CommandUUID),
			State:       strings.ToLower(strings.TrimSpace(f.State)),
		}, nil

	case "conversation_reset":
		return ConversationResetEvent{MetaData: meta}, nil

	case "keep_alive":
		return KeepAliveEvent{MetaData: meta}, nil

	case "system":
		return decodeSystemFrame(meta, trimmed)

	case "rate_limit_event":
		var f struct {
			RateLimitInfo *RateLimitInfo `json:"rate_limit_info"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return RateLimitEvent{MetaData: meta, RateLimitInfo: f.RateLimitInfo}, nil

	case "prompt_suggestion":
		var f struct {
			Suggestion string `json:"suggestion"`
			Text       string `json:"text"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return PromptSuggestionEvent{MetaData: meta, Suggestion: f.Suggestion, Text: f.Text}, nil

	case "attachment":
		var f struct {
			Attachment struct {
				Type  string                 `json:"type"`
				Tasks []SessionCronCarryTask `json:"tasks"`
			} `json:"attachment"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		if f.Attachment.Type == "session_cron_carry" {
			return SessionCronCarryEvent{MetaData: meta, Tasks: f.Attachment.Tasks}, nil
		}
		return UnknownFrameEvent{MetaData: meta}, nil

	case "stream_event":
		var f struct {
			Event StreamInnerEvent `json:"event"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return StreamEvent{MetaData: meta, Event: f.Event}, nil

	case "assistant":
		var f struct {
			LocalCommandSource string                   `json:"local_command_source,omitempty"`
			LocalCommand       string                   `json:"local_command,omitempty"`
			Error              string                   `json:"error,omitempty"`
			Message            AssistantMessage         `json:"message"`
			ToolUseResult      json.RawMessage          `json:"tool_use_result,omitempty"`
			ToolResultMeta     json.RawMessage          `json:"tool_result_meta,omitempty"`
			APIErrorParams     *AssistantAPIErrorParams `json:"api_error_params,omitempty"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return AssistantEvent{
			MetaData:           meta,
			LocalCommandSource: f.LocalCommandSource,
			LocalCommand:       f.LocalCommand,
			Error:              f.Error,
			Message:            f.Message,
			ToolUseResult:      f.ToolUseResult,
			ToolResultMeta:     f.ToolResultMeta,
			APIErrorParams:     f.APIErrorParams,
		}, nil

	case "user":
		var f struct {
			IsSynthetic    bool               `json:"isSynthetic"`
			Message        UserMessagePayload `json:"message"`
			ToolUseResult  json.RawMessage    `json:"tool_use_result,omitempty"`
			ToolResultMeta json.RawMessage    `json:"tool_result_meta,omitempty"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return UserEvent{
			MetaData:       meta,
			IsSynthetic:    f.IsSynthetic,
			Message:        f.Message,
			ToolUseResult:  f.ToolUseResult,
			ToolResultMeta: f.ToolResultMeta,
		}, nil

	case "result":
		var rf ResultFrame
		if err := json.Unmarshal(trimmed, &rf); err != nil {
			return nil, err
		}
		return ResultEvent{MetaData: meta, Frame: rf}, nil

	default:
		return UnknownFrameEvent{MetaData: meta}, nil
	}
}

func decodeSystemFrame(meta FrameMeta, trimmed []byte) (Event, error) {
	switch meta.Subtype {
	case "init":
		var f SystemInitFrame
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return SystemInitEvent{MetaData: meta, Frame: f}, nil

	case "status":
		var f struct {
			Status         *string `json:"status"`
			CompactResult  *string `json:"compact_result"`
			CompactError   string  `json:"compact_error"`
			PermissionMode string  `json:"permissionMode"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return SystemStatusEvent{
			MetaData:       meta,
			Status:         f.Status,
			CompactResult:  f.CompactResult,
			CompactError:   f.CompactError,
			PermissionMode: f.PermissionMode,
		}, nil

	case "conversation_reset":
		return ConversationResetEvent{MetaData: meta}, nil

	case "session_title_changed":
		var f struct {
			Title string `json:"title"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return SystemTitleChangedEvent{MetaData: meta, Title: strings.TrimSpace(f.Title)}, nil

	case "background_tasks_changed":
		var f struct {
			Tasks []BackgroundTaskInfo `json:"tasks"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return BackgroundTasksChangedEvent{MetaData: meta, Tasks: f.Tasks}, nil

	case "informational", "model_refusal_fallback":
		var f struct {
			Message             string `json:"message"`
			Text                string `json:"text"`
			PreventContinuation bool   `json:"prevent_continuation"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return SystemInformationalEvent{
			MetaData:            meta,
			Message:             f.Message,
			Text:                f.Text,
			PreventContinuation: f.PreventContinuation,
		}, nil

	case "ui_panes":
		var f struct {
			FocusRequestedID string `json:"focus_requested_id"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return SystemUIPanesEvent{MetaData: meta, FocusRequestedID: strings.TrimSpace(f.FocusRequestedID)}, nil

	case "compact_boundary":
		var f struct {
			CompactMetadata *CompactBoundaryMetadata `json:"compact_metadata"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return CompactBoundaryEvent{MetaData: meta, CompactMetadata: f.CompactMetadata}, nil

	case "task_started":
		var f TaskStartedFrame
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return TaskStartedEvent{MetaData: meta, Frame: f}, nil

	case "task_progress":
		var f TaskProgressFrame
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return TaskProgressEvent{MetaData: meta, Frame: f}, nil

	case "task_notification":
		var f TaskNotificationFrame
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return TaskNotificationEvent{MetaData: meta, Frame: f}, nil

	case "scheduled_task_fire":
		var f struct {
			TaskID   string `json:"taskId"`
			Cron     string `json:"cron"`
			CronKind string `json:"cronKind"`
			TaskKind string `json:"taskKind"`
			Prompt   string `json:"prompt"`
			Content  string `json:"content"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return ScheduledTaskFireEvent{
			MetaData: meta,
			TaskID:   strings.TrimSpace(f.TaskID),
			Cron:     strings.TrimSpace(f.Cron),
			CronKind: strings.TrimSpace(f.CronKind),
			TaskKind: strings.TrimSpace(f.TaskKind),
			Prompt:   f.Prompt,
			Content:  f.Content,
		}, nil

	case "task_updated":
		var f struct {
			TaskID string          `json:"task_id"`
			Patch  json.RawMessage `json:"patch,omitempty"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return TaskUpdatedEvent{MetaData: meta, TaskID: strings.TrimSpace(f.TaskID), Patch: f.Patch}, nil

	case "api_retry":
		var f struct {
			Error        string `json:"error"`
			Message      string `json:"message"`
			Attempt      int    `json:"attempt"`
			MaxAttempts  int    `json:"max_attempts"`
			MaxRetries   int    `json:"max_retries"`
			RetryDelayMs int64  `json:"retry_delay_ms"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return APIRetryEvent{
			MetaData:     meta,
			Error:        f.Error,
			Message:      f.Message,
			Attempt:      f.Attempt,
			MaxAttempts:  f.MaxAttempts,
			MaxRetries:   f.MaxRetries,
			RetryDelayMs: f.RetryDelayMs,
		}, nil

	case "hook_started", "hook_response":
		var f struct {
			HookID    string `json:"hook_id"`
			HookName  string `json:"hook_name"`
			HookEvent string `json:"hook_event"`
			Outcome   string `json:"outcome"`
			ExitCode  *int   `json:"exit_code"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return SystemHookEvent{
			MetaData:  meta,
			HookID:    f.HookID,
			HookName:  f.HookName,
			HookEvent: f.HookEvent,
			Outcome:   f.Outcome,
			ExitCode:  f.ExitCode,
		}, nil

	case "commands_changed":
		var f struct {
			Commands json.RawMessage `json:"commands,omitempty"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return CommandsChangedEvent{MetaData: meta, Commands: f.Commands}, nil

	case "thinking_tokens":
		var f struct {
			EstimatedTokens      int64 `json:"estimated_tokens"`
			EstimatedTokensDelta int64 `json:"estimated_tokens_delta"`
		}
		if err := json.Unmarshal(trimmed, &f); err != nil {
			return nil, err
		}
		return ThinkingTokensEvent{
			MetaData:             meta,
			EstimatedTokens:      f.EstimatedTokens,
			EstimatedTokensDelta: f.EstimatedTokensDelta,
		}, nil

	default:
		return UnknownSystemEvent{MetaData: meta}, nil
	}
}
