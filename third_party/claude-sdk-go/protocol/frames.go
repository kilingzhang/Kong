package protocol

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ControlRequestEnvelope wraps an incoming or outgoing bidirectional control request.
type ControlRequestEnvelope struct {
	Type      string          `json:"type"`
	RequestID string          `json:"request_id"`
	Request   json.RawMessage `json:"request"`
}

// ControlResponsePayload holds the result or error body inside a control_response frame.
type ControlResponsePayload struct {
	Subtype   string          `json:"subtype"` // "success" | "error"
	RequestID string          `json:"request_id"`
	Response  json.RawMessage `json:"response,omitempty"`
	Error     string          `json:"error,omitempty"`
}

// ControlResponseEnvelope wraps a control_response NDJSON frame.
type ControlResponseEnvelope struct {
	Type     string                 `json:"type"`
	Response ControlResponsePayload `json:"response"`
}

// SettingsReadback decodes the effective settings returned by `get_settings`.
type SettingsReadback struct {
	Effective struct {
		Model                 string `json:"model,omitempty"`
		EffortLevel           string `json:"effortLevel,omitempty"`
		ShowThinkingSummaries *bool  `json:"showThinkingSummaries,omitempty"`
	} `json:"effective"`
}

// SettingsReadbackMismatchError reports that `get_settings` readback after a hot-switch
// contradicted the requested model or effort level.
type SettingsReadbackMismatchError struct {
	Field    string
	Expected string
	Actual   string
}

func (e *SettingsReadbackMismatchError) Error() string {
	return fmt.Sprintf("claude get_settings readback mismatch for %s: expected %q, got %q", e.Field, e.Expected, e.Actual)
}

// MCPServerInfo describes an MCP server entry in `system` (`init`) or `mcp_status` responses.
type MCPServerInfo struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Scope  string `json:"scope,omitempty"`
}

// InitModelOption describes a model entry advertised by Claude CLI in `initialize` responses.
type InitModelOption struct {
	Value       string `json:"value"`
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Name        string `json:"name"`
}

// SystemInitFrame decodes core fields of Claude's `system` (`subtype: "init"`) frame.
type SystemInitFrame struct {
	SessionID      string            `json:"session_id"`
	Model          string            `json:"model"`
	PermissionMode string            `json:"permissionMode"`
	Capabilities   map[string]bool   `json:"capabilities,omitempty"`
	Models         []InitModelOption `json:"models,omitempty"`
	MCPServers     []MCPServerInfo   `json:"mcp_servers,omitempty"`
}

// TaskStartedFrame decodes `system` (`subtype: "task_started"`) subagent/background task frames.
type TaskStartedFrame struct {
	TaskID         string `json:"task_id"`
	ToolUseID      string `json:"tool_use_id"`
	SessionID      string `json:"session_id"`
	TaskType       string `json:"task_type"`
	Description    string `json:"description"`
	Prompt         string `json:"prompt"`
	SubagentType   string `json:"subagent_type"`
	WorkflowName   string `json:"workflow_name,omitempty"`
	RunID          string `json:"run_id,omitempty"`
	SpawnDepth     *int   `json:"spawn_depth,omitempty"`
	IsBackgrounded bool   `json:"is_backgrounded"`
	OutputFile     string `json:"output_file"`
}

// UsageIteration represents a single entry inside `usage.iterations`.
type UsageIteration struct {
	Type                     string `json:"type"`
	InputTokens              int64  `json:"input_tokens"`
	CacheCreationInputTokens int64  `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64  `json:"cache_read_input_tokens"`
	OutputTokens             int64  `json:"output_tokens"`
}

// ResultFrameOutputTokensDetails breaks down specialized output tokens such as thinking.
type ResultFrameOutputTokensDetails struct {
	ThinkingTokens int64 `json:"thinking_tokens"`
}

// ResultFrameUsage captures token counts on assistant and result frames.
type ResultFrameUsage struct {
	InputTokens              *int64                          `json:"input_tokens"`
	CacheCreationInputTokens int64                           `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64                           `json:"cache_read_input_tokens"`
	OutputTokens             *int64                          `json:"output_tokens"`
	Iterations               []UsageIteration                `json:"iterations,omitempty"`
	OutputTokensDetails      *ResultFrameOutputTokensDetails `json:"output_tokens_details,omitempty"`
}

// ResultOrigin identifies why a terminal result frame was emitted (e.g., peer message, wake timer).
type ResultOrigin struct {
	Kind string `json:"kind,omitempty"`
}

// ResultFrame decodes Claude's `type: "result"` frame.
type ResultFrame struct {
	UUID             string            `json:"uuid,omitempty"`
	Subtype          string            `json:"subtype"`
	IsError          bool              `json:"is_error"`
	Result           string            `json:"result"`
	Errors           []string          `json:"errors"`
	TerminalReason   string            `json:"terminal_reason,omitempty"`
	APIErrorStatus   int               `json:"api_error_status,omitempty"`
	LocalCommand     string            `json:"local_command,omitempty"`
	Origin           *ResultOrigin     `json:"origin,omitempty"`
	NumTurns         *int              `json:"num_turns,omitempty"`
	DurationAPIMs    int64             `json:"duration_api_ms,omitempty"`
	SessionID        string            `json:"session_id"`
	UserMessageUUID  string            `json:"user_message_uuid,omitempty"`
	UserMessageUUIDs []string          `json:"user_message_uuids,omitempty"`
	ModelUsage       json.RawMessage   `json:"modelUsage,omitempty"`
	Usage            *ResultFrameUsage `json:"usage"`
}

// HasEchoedUUID reports whether the result frame echoes a user_message_uuid or user_message_uuids entry.
func (r *ResultFrame) HasEchoedUUID() bool {
	if r == nil {
		return false
	}
	if strings.TrimSpace(r.UserMessageUUID) != "" {
		return true
	}
	for _, u := range r.UserMessageUUIDs {
		if strings.TrimSpace(u) != "" {
			return true
		}
	}
	return false
}

// ExtractRenameTitle extracts the new session title when LocalCommand == "rename".
func (r *ResultFrame) ExtractRenameTitle() string {
	if r == nil || !strings.EqualFold(strings.TrimSpace(r.LocalCommand), "rename") {
		return ""
	}
	return ExtractRenameResultTitle(r.Result)
}

// ExtractRenameResultTitle parses a rename confirmation string produced by `/rename`.
func ExtractRenameResultTitle(result string) string {
	trimmed := strings.TrimSpace(result)
	if trimmed == "" {
		return ""
	}
	for _, prefix := range []string{"Session renamed to:", "Renamed session to:", "Session renamed to "} {
		if idx := strings.Index(trimmed, prefix); idx >= 0 {
			cand := strings.TrimSpace(trimmed[idx+len(prefix):])
			cand = strings.Trim(cand, `"'`+"`")
			if cand != "" {
				return cand
			}
		}
	}
	return ""
}

// HasMessageIteration reports whether usage.iterations contains at least one `"message"` entry.
func HasMessageIteration(iterations []UsageIteration) bool {
	for _, it := range iterations {
		if it.Type == "message" {
			return true
		}
	}
	return false
}

// ExtractContextTokens computes single-step context occupancy from the last `"message"` entry
// in usage.iterations, falling back to top-level usage so advisor passes do not double-count.
func ExtractContextTokens(
	iterations []UsageIteration,
	fallbackIn, fallbackCacheCreate, fallbackCacheRead, fallbackOut int64,
) (contextTokens, cachedTokens, outputTokens int64) {
	for i := len(iterations) - 1; i >= 0; i-- {
		it := iterations[i]
		if it.Type != "message" {
			continue
		}
		cached := max(it.CacheReadInputTokens, 0)
		total := max(it.InputTokens, 0) + max(it.CacheCreationInputTokens, 0) + cached
		return total, min(cached, total), max(it.OutputTokens, 0)
	}
	cached := max(fallbackCacheRead, 0)
	total := max(fallbackIn, 0) + max(fallbackCacheCreate, 0) + cached
	return total, min(cached, total), max(fallbackOut, 0)
}

var progressThinkingModelRE = regexp.MustCompile(`(?i)claude-[a-z]+-(\d+)(?:[.-](\d{1,2}))?(?:\D|$)`)

// WritesUpdatesAsThinking reports whether the given model writes pre-tool progress lines as a
// second thinking block immediately before tool_use (Claude 5.1+ / version >= 5.1).
func WritesUpdatesAsThinking(model string) bool {
	m := progressThinkingModelRE.FindStringSubmatch(strings.TrimSpace(model))
	if len(m) < 2 {
		return false
	}
	major, _ := strconv.Atoi(m[1])
	minor := 0
	if len(m) >= 3 && m[2] != "" {
		minor, _ = strconv.Atoi(m[2])
	}
	return major > 5 || (major == 5 && minor >= 1)
}

var (
	claudeSleepTimerStartRE  = regexp.MustCompile(`^[ \t\n]*sleep(?:[ \t]+(?:(?:\.?\d[\w.]*|\$\(\([\d\s+*/%-]+\)\)|\$\{\w+(?::?[-=]\d[\w.]*)?\}|\$\w+)|"(?:\.?\d[\w.]*|\$\(\([\d\s+*/%-]+\)\)|\$\{\w+(?::?[-=]\d[\w.]*)?\}|\$\w+)"|'\.?\d[\w.]*'))+[ \t]*(?:$|;|&&|\n)`)
	claudeSleepTimerReportRE = regexp.MustCompile(`^[ \t]*(?:$|(?:date|echo|printf|true|:)(?:[ \t]|$))`)
)

// IsSleepTimerCommand reports whether a shell command is a sleep/delay timer (`sleep`,
// `start-sleep`, `timeout`), including multi-duration GNU sleep (`sleep 1m 30s`),
// leading-dot fractional durations (`sleep .5m`), quoted operands, and optional benign
// trailing report commands (`; date`, `&& printf done`).
func IsSleepTimerCommand(raw string) bool {
	if m := claudeSleepTimerStartRE.FindStringIndex(raw); m != nil {
		rest := strings.TrimRight(raw[m[1]:], "\r\n")
		if strings.ContainsAny(rest, ";|&`\n\r") || strings.Contains(rest, "$(") {
			return false
		}
		return claudeSleepTimerReportRE.MatchString(rest)
	}
	cmd := strings.TrimSpace(raw)
	if cmd == "" || strings.ContainsAny(cmd, ";|&`\n") {
		return false
	}
	fields := strings.Fields(cmd)
	if len(fields) < 2 {
		return false
	}
	switch strings.ToLower(fields[0]) {
	case "start-sleep":
		return true
	case "timeout":
		return len(fields) == 2 || (len(fields) == 3 && strings.EqualFold(fields[1], "/t"))
	default:
		return false
	}
}
