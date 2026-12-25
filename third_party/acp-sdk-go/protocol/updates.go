package protocol

import (
	"bytes"
	"encoding/json"
	"strings"
)

// SessionNotification is the wire `session/update` params envelope.
type SessionNotification struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

// SessionUpdateEvent is a sealed interface implemented by every decoded `session/update` payload.
type SessionUpdateEvent interface {
	acpSessionUpdate()
	SessionID() string
	UpdateKind() string
}

// ThoughtChunkUpdate represents `sessionUpdate: "agent_thought_chunk"`.
type ThoughtChunkUpdate struct {
	SessID string
	Text   string
}

func (ThoughtChunkUpdate) acpSessionUpdate()    {}
func (u ThoughtChunkUpdate) SessionID() string  { return u.SessID }
func (u ThoughtChunkUpdate) UpdateKind() string { return "agent_thought_chunk" }

// MessageChunkUpdate represents `sessionUpdate: "agent_message_chunk"`.
type MessageChunkUpdate struct {
	SessID string
	Text   string
}

func (MessageChunkUpdate) acpSessionUpdate()    {}
func (u MessageChunkUpdate) SessionID() string  { return u.SessID }
func (u MessageChunkUpdate) UpdateKind() string { return "agent_message_chunk" }

// UserMessageChunkUpdate represents `sessionUpdate: "user_message_chunk"`.
type UserMessageChunkUpdate struct {
	SessID string
	Text   string
}

func (UserMessageChunkUpdate) acpSessionUpdate()    {}
func (u UserMessageChunkUpdate) SessionID() string  { return u.SessID }
func (u UserMessageChunkUpdate) UpdateKind() string { return "user_message_chunk" }

// ToolLocation references a file path touched or referenced by a tool call.
type ToolLocation struct {
	Path string `json:"path"`
	Line *int   `json:"line,omitempty"`
}

// ToolCallUpdate represents `sessionUpdate: "tool_call"` (IsInitial=true) and `"tool_call_update"` (IsInitial=false).
type ToolCallUpdate struct {
	SessID     string
	IsInitial  bool
	ToolCallID string
	Title      string
	Kind       string
	Status     string
	RawInput   json.RawMessage
	RawOutput  json.RawMessage
	Content    json.RawMessage
	Locations  []ToolLocation
}

func (ToolCallUpdate) acpSessionUpdate() {}
func (u ToolCallUpdate) SessionID() string {
	return u.SessID
}
func (u ToolCallUpdate) UpdateKind() string {
	if u.IsInitial {
		return "tool_call"
	}
	return "tool_call_update"
}

// ParseToolRawInput extracts command string and cwd from a tool call `rawInput` JSON payload.
// Supports both string and string-array `command` representations.
func ParseToolRawInput(raw json.RawMessage) (command, cwd string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", ""
	}
	var obj struct {
		Command json.RawMessage `json:"command"`
		Cmd     json.RawMessage `json:"cmd"`
		Cwd     string          `json:"cwd"`
	}
	if json.Unmarshal(trimmed, &obj) != nil {
		return "", ""
	}
	decodeCmd := func(r json.RawMessage) string {
		b := bytes.TrimSpace(r)
		if len(b) == 0 || bytes.Equal(b, []byte("null")) {
			return ""
		}
		if b[0] == '"' {
			var s string
			if json.Unmarshal(b, &s) == nil {
				return strings.TrimSpace(s)
			}
		}
		if b[0] == '[' {
			var argv []string
			if json.Unmarshal(b, &argv) == nil && len(argv) > 0 {
				return strings.TrimSpace(strings.Join(argv, " "))
			}
		}
		return ""
	}
	cmd := decodeCmd(obj.Command)
	if cmd == "" {
		cmd = decodeCmd(obj.Cmd)
	}
	return cmd, strings.TrimSpace(obj.Cwd)
}

// ExtractToolContentText extracts readable text from ACP tool call `content` entries,
// unwrapping ACP's `{type: "content", content: {type: "text", text: "..."}}` envelope (#45236).
func ExtractToolContentText(raw json.RawMessage) string {
	return extractToolContentTextDepth(raw, 0)
}

func extractToolContentTextDepth(raw json.RawMessage, depth int) string {
	if depth > 4 {
		return ""
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '[' {
		var items []json.RawMessage
		if json.Unmarshal(trimmed, &items) != nil {
			return ""
		}
		parts := make([]string, 0, len(items))
		for _, item := range items {
			if t := extractToolContentTextDepth(item, depth+1); t != "" {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, "\n")
	}
	if trimmed[0] != '{' {
		return ""
	}
	var blk struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		URI      string          `json:"uri"`
		Content  json.RawMessage `json:"content"`
		Resource *struct {
			Text string `json:"text"`
			URI  string `json:"uri"`
		} `json:"resource"`
	}
	if json.Unmarshal(trimmed, &blk) != nil {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(blk.Type)) {
	case "text":
		return blk.Text
	case "content":
		return extractToolContentTextDepth(blk.Content, depth+1)
	case "resource_link":
		return strings.TrimSpace(blk.URI)
	case "resource":
		if blk.Resource != nil {
			if blk.Resource.Text != "" {
				return blk.Resource.Text
			}
			return strings.TrimSpace(blk.Resource.URI)
		}
	case "image":
		return "[image]"
	default:
		if len(blk.Content) > 0 {
			if t := extractToolContentTextDepth(blk.Content, depth+1); t != "" {
				return t
			}
		}
	}
	return ""
}

// ParseToolRawOutput extracts output text, stderr text, and optional exit code from `rawOutput`.
func ParseToolRawOutput(raw json.RawMessage) (output, stderr string, exitCode *int32) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", "", nil
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s, "", nil
		}
	}
	if trimmed[0] == '[' {
		if extracted := ExtractToolContentText(trimmed); extracted != "" {
			return extracted, "", nil
		}
		return string(trimmed), "", nil
	}
	if trimmed[0] == '{' {
		var obj struct {
			Output   string          `json:"output"`
			Text     string          `json:"text"`
			Stdout   string          `json:"stdout"`
			Stderr   string          `json:"stderr"`
			Content  json.RawMessage `json:"content"`
			ExitCode *int32          `json:"exitCode"`
			ExitSnk  *int32          `json:"exit_code"`
		}
		if json.Unmarshal(trimmed, &obj) == nil {
			ec := obj.ExitCode
			if ec == nil {
				ec = obj.ExitSnk
			}
			out := obj.Output
			if out == "" {
				out = obj.Text
			}
			if out == "" {
				switch {
				case obj.Stdout != "" && obj.Stderr != "":
					out = obj.Stdout + "\n" + obj.Stderr
				case obj.Stdout != "":
					out = obj.Stdout
				case obj.Stderr != "":
					out = obj.Stderr
				}
			}
			if out == "" && len(obj.Content) > 0 {
				out = ExtractToolContentText(obj.Content)
			}
			if out == "" {
				out = ExtractToolContentText(trimmed)
			}
			if out == "" {
				out = string(trimmed)
			}
			return out, obj.Stderr, ec
		}
	}
	return string(trimmed), "", nil
}

// PromptUsage captures token accounting attached to `session/prompt` results.
type PromptUsage struct {
	InputTokens       int64 `json:"inputTokens,omitempty"`
	OutputTokens      int64 `json:"outputTokens,omitempty"`
	CachedReadTokens  int64 `json:"cachedReadTokens,omitempty"`
	CachedWriteTokens int64 `json:"cachedWriteTokens,omitempty"`
	ThoughtTokens     int64 `json:"thoughtTokens,omitempty"`
	TotalTokens       int64 `json:"totalTokens,omitempty"`
}

// PromptResult is returned when a `session/prompt` RPC finishes.
type PromptResult struct {
	StopReason string       `json:"stopReason"`
	Usage      *PromptUsage `json:"usage,omitempty"`
}

// NormalizePromptUsage reconciles uncached vs inclusive ACP/Anthropic token accounting conventions.
func NormalizePromptUsage(u *PromptUsage) (inTok, cachedTok, outTok, reasonTok, totalTok int64) {
	if u == nil {
		return 0, 0, 0, 0, 0
	}
	rawIn := max(u.InputTokens, 0)
	cachedTok = max(u.CachedReadTokens, 0)
	cacheWrite := max(u.CachedWriteTokens, 0)
	rawOut := max(u.OutputTokens, 0)
	rawThought := max(u.ThoughtTokens, 0)

	if cachedTok > 0 {
		if (u.TotalTokens > 0 && rawIn+cachedTok+rawOut <= u.TotalTokens+64) || rawIn < cachedTok {
			inTok = rawIn + cachedTok + cacheWrite
		} else {
			inTok = rawIn
		}
	} else {
		inTok = rawIn + cacheWrite
	}
	cachedTok = min(cachedTok, inTok)

	outTok = rawOut
	if rawThought > 0 {
		if rawThought > outTok || (u.TotalTokens > 0 && inTok+rawOut+rawThought <= u.TotalTokens+64 && inTok+rawOut < u.TotalTokens) {
			outTok = rawOut + rawThought
		}
	}
	reasonTok = min(rawThought, outTok)
	totalTok = inTok + outTok
	if totalTok <= 0 && u.TotalTokens > 0 {
		totalTok = u.TotalTokens
	}
	return inTok, cachedTok, outTok, reasonTok, totalTok
}

// UsageUpdate represents `sessionUpdate: "usage_update"`.
type UsageUpdate struct {
	SessID            string
	Used              int64
	Size              int64
	UsedTokens        int64
	TotalTokens       int64
	InputTokens       int64
	OutputTokens      int64
	CachedReadTokens  int64
	CachedWriteTokens int64
	ThoughtTokens     int64
}

func (UsageUpdate) acpSessionUpdate()    {}
func (u UsageUpdate) SessionID() string  { return u.SessID }
func (u UsageUpdate) UpdateKind() string { return "usage_update" }

// ConfigOptionUpdate represents `sessionUpdate: "config_option_update"`.
type ConfigOptionUpdate struct {
	SessID        string
	ConfigOptions []ConfigOption
}

func (ConfigOptionUpdate) acpSessionUpdate()    {}
func (u ConfigOptionUpdate) SessionID() string  { return u.SessID }
func (u ConfigOptionUpdate) UpdateKind() string { return "config_option_update" }

// CurrentModeUpdate represents `sessionUpdate: "current_mode_update"`.
type CurrentModeUpdate struct {
	SessID string
	ModeID string
}

func (CurrentModeUpdate) acpSessionUpdate()    {}
func (u CurrentModeUpdate) SessionID() string  { return u.SessID }
func (u CurrentModeUpdate) UpdateKind() string { return "current_mode_update" }

// AvailableCommand is one command an agent announces. Name starts with a slash.
type AvailableCommand struct {
	Name        string
	Description string
	InputHint   string
}

// AvailableCommandsUpdate represents `sessionUpdate: "available_commands_update"`.
type AvailableCommandsUpdate struct {
	SessID   string
	Commands []AvailableCommand
}

// Names returns the command names in the order the agent announced them.
func (u AvailableCommandsUpdate) Names() []string {
	names := make([]string, 0, len(u.Commands))
	for _, cmd := range u.Commands {
		names = append(names, cmd.Name)
	}
	return names
}

func (AvailableCommandsUpdate) acpSessionUpdate()    {}
func (u AvailableCommandsUpdate) SessionID() string  { return u.SessID }
func (u AvailableCommandsUpdate) UpdateKind() string { return "available_commands_update" }

// PlanEntry represents one step inside a `plan` session update.
type PlanEntry struct {
	Content  string `json:"content"`
	Status   string `json:"status"`
	Priority string `json:"priority,omitempty"`
}

// PlanUpdate represents `sessionUpdate: "plan"`.
type PlanUpdate struct {
	SessID  string
	Entries []PlanEntry
}

func (PlanUpdate) acpSessionUpdate()    {}
func (u PlanUpdate) SessionID() string  { return u.SessID }
func (u PlanUpdate) UpdateKind() string { return "plan" }

// FormatChecklist formats active plan entries as Markdown checklist lines (`- [ ]`, `- [-]`, `- [x]`),
// skipping cancelled or skipped items.
func (u PlanUpdate) FormatChecklist() string {
	var lines []string
	for _, e := range u.Entries {
		text := strings.TrimSpace(e.Content)
		if text == "" {
			continue
		}
		mark := "[ ]"
		switch strings.ToLower(strings.TrimSpace(e.Status)) {
		case "cancelled", "canceled", "skipped":
			continue
		case "completed", "done":
			mark = "[x]"
		case "in_progress", "inprogress", "running":
			mark = "[-]"
		}
		lines = append(lines, "- "+mark+" "+text)
	}
	return strings.Join(lines, "\n")
}

// UnknownSessionUpdate preserves any unrecognized `sessionUpdate` kind.
type UnknownSessionUpdate struct {
	SessID string
	Kind   string
	Raw    json.RawMessage
}

func (UnknownSessionUpdate) acpSessionUpdate()    {}
func (u UnknownSessionUpdate) SessionID() string  { return u.SessID }
func (u UnknownSessionUpdate) UpdateKind() string { return u.Kind }

// DecodeSessionNotification decodes a `session/update` notification into a typed SessionUpdateEvent.
func DecodeSessionNotification(notif SessionNotification) (SessionUpdateEvent, error) {
	return DecodeSessionUpdate(notif.SessionID, notif.Update)
}

// DecodeSessionUpdate decodes a raw `update` object from `session/update`.
func DecodeSessionUpdate(sessionID string, raw json.RawMessage) (SessionUpdateEvent, error) {
	var head struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, err
	}
	kind := strings.TrimSpace(head.SessionUpdate)
	switch kind {
	case "agent_thought_chunk":
		text, err := extractChunkText(raw)
		if err != nil {
			return nil, err
		}
		return ThoughtChunkUpdate{SessID: sessionID, Text: text}, nil
	case "agent_message_chunk":
		text, err := extractChunkText(raw)
		if err != nil {
			return nil, err
		}
		return MessageChunkUpdate{SessID: sessionID, Text: text}, nil
	case "user_message_chunk":
		text, err := extractChunkText(raw)
		if err != nil {
			return nil, err
		}
		return UserMessageChunkUpdate{SessID: sessionID, Text: text}, nil
	case "tool_call", "tool_call_update":
		var tc struct {
			ToolCallID string          `json:"toolCallId"`
			Title      string          `json:"title"`
			Kind       string          `json:"kind"`
			Status     string          `json:"status"`
			RawInput   json.RawMessage `json:"rawInput"`
			RawOutput  json.RawMessage `json:"rawOutput"`
			Content    json.RawMessage `json:"content"`
			Locations  []ToolLocation  `json:"locations"`
		}
		if err := json.Unmarshal(raw, &tc); err != nil {
			return nil, err
		}
		return ToolCallUpdate{
			SessID:     sessionID,
			IsInitial:  kind == "tool_call",
			ToolCallID: strings.TrimSpace(tc.ToolCallID),
			Title:      tc.Title,
			Kind:       tc.Kind,
			Status:     tc.Status,
			RawInput:   append(json.RawMessage(nil), tc.RawInput...),
			RawOutput:  append(json.RawMessage(nil), tc.RawOutput...),
			Content:    append(json.RawMessage(nil), tc.Content...),
			Locations:  tc.Locations,
		}, nil
	case "usage_update":
		var u struct {
			Used              int64 `json:"used"`
			Size              int64 `json:"size"`
			UsedTokens        int64 `json:"usedTokens"`
			TotalTokens       int64 `json:"totalTokens"`
			InputTokens       int64 `json:"inputTokens"`
			OutputTokens      int64 `json:"outputTokens"`
			CachedReadTokens  int64 `json:"cachedReadTokens"`
			CachedWriteTokens int64 `json:"cachedWriteTokens"`
			ThoughtTokens     int64 `json:"thoughtTokens"`
		}
		if err := json.Unmarshal(raw, &u); err != nil {
			return nil, err
		}
		return UsageUpdate{
			SessID:            sessionID,
			Used:              u.Used,
			Size:              u.Size,
			UsedTokens:        u.UsedTokens,
			TotalTokens:       u.TotalTokens,
			InputTokens:       u.InputTokens,
			OutputTokens:      u.OutputTokens,
			CachedReadTokens:  u.CachedReadTokens,
			CachedWriteTokens: u.CachedWriteTokens,
			ThoughtTokens:     u.ThoughtTokens,
		}, nil
	case "config_option_update":
		var upd struct {
			ConfigOptions []ConfigOption `json:"configOptions"`
		}
		if err := json.Unmarshal(raw, &upd); err != nil {
			return nil, err
		}
		return ConfigOptionUpdate{SessID: sessionID, ConfigOptions: upd.ConfigOptions}, nil
	case "current_mode_update":
		var upd struct {
			CurrentModeID string `json:"currentModeId"`
			ModeID        string `json:"modeId"`
		}
		if err := json.Unmarshal(raw, &upd); err != nil {
			return nil, err
		}
		mode := strings.TrimSpace(upd.CurrentModeID)
		if mode == "" {
			mode = strings.TrimSpace(upd.ModeID)
		}
		return CurrentModeUpdate{SessID: sessionID, ModeID: mode}, nil
	case "available_commands_update":
		var upd struct {
			AvailableCommands []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
				Input       *struct {
					Hint string `json:"hint"`
				} `json:"input"`
			} `json:"availableCommands"`
		}
		if err := json.Unmarshal(raw, &upd); err != nil {
			return nil, err
		}
		cmds := make([]AvailableCommand, 0, len(upd.AvailableCommands))
		seen := make(map[string]bool, len(upd.AvailableCommands))
		for _, cmd := range upd.AvailableCommands {
			name := strings.TrimPrefix(strings.TrimSpace(cmd.Name), "/")
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			out := AvailableCommand{Name: "/" + name, Description: strings.TrimSpace(cmd.Description)}
			if cmd.Input != nil {
				out.InputHint = strings.TrimSpace(cmd.Input.Hint)
			}
			cmds = append(cmds, out)
		}
		return AvailableCommandsUpdate{SessID: sessionID, Commands: cmds}, nil
	case "plan":
		var upd struct {
			Entries []PlanEntry `json:"entries"`
		}
		if err := json.Unmarshal(raw, &upd); err != nil {
			return nil, err
		}
		return PlanUpdate{SessID: sessionID, Entries: upd.Entries}, nil
	default:
		return UnknownSessionUpdate{
			SessID: sessionID,
			Kind:   kind,
			Raw:    append(json.RawMessage(nil), raw...),
		}, nil
	}
}

func extractChunkText(raw json.RawMessage) (string, error) {
	var env struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", err
	}
	trimmed := bytes.TrimSpace(env.Content)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	if trimmed[0] == '[' {
		var parts []struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(trimmed, &parts); err != nil {
			return "", err
		}
		var sb strings.Builder
		for _, p := range parts {
			sb.WriteString(p.Text)
		}
		return sb.String(), nil
	}
	var obj struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return "", err
	}
	return obj.Text, nil
}
