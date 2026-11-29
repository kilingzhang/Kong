package protocol

import (
	"encoding/json"
	"slices"
	"strings"
)

// PermissionOption describes one selectable response choice in `session/request_permission`.
type PermissionOption struct {
	OptionID string         `json:"optionId"`
	Name     string         `json:"name"`
	Kind     string         `json:"kind"`
	Meta     map[string]any `json:"_meta,omitempty"`
}

// PermissionToolCall summarizes the tool call requesting user approval.
type PermissionToolCall struct {
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title,omitempty"`
	Kind       string          `json:"kind,omitempty"`
	Status     string          `json:"status,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	Content    json.RawMessage `json:"content,omitempty"`
	Locations  []ToolLocation  `json:"locations,omitempty"`
}

// PermissionRequest is the inbound `session/request_permission` params payload.
type PermissionRequest struct {
	SessionID string             `json:"sessionId"`
	ToolCall  PermissionToolCall `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
}

// PermissionDecision holds a host's normalized decision and optional user answers.
type PermissionDecision struct {
	Action  string
	Answers map[string][]string
}

// PickOptionByKind returns the first non-empty OptionID matching one of kinds in order.
func PickOptionByKind(options []PermissionOption, kinds ...string) string {
	for _, want := range kinds {
		for _, opt := range options {
			if strings.EqualFold(strings.TrimSpace(opt.Kind), want) && strings.TrimSpace(opt.OptionID) != "" {
				return opt.OptionID
			}
		}
	}
	return ""
}

// BuildPermissionOutcome maps dec and advertised options to an ACP `session/request_permission` response map.
func BuildPermissionOutcome(dec PermissionDecision, options []PermissionOption) map[string]any {
	action := strings.ToLower(strings.TrimSpace(dec.Action))
	wrap := func(outcome map[string]any) map[string]any {
		res := map[string]any{"outcome": outcome}
		if len(dec.Answers) > 0 {
			res["_meta"] = map[string]any{"answers": dec.Answers}
		}
		return res
	}
	switch action {
	case "allow", "accept", "approve", "allow_once", "answered":
		if optID := PickOptionByKind(options, "allow_once", "allow_always"); optID != "" {
			return wrap(map[string]any{"outcome": "selected", "optionId": optID})
		}
		if len(dec.Answers) > 0 && len(options) > 0 && strings.TrimSpace(options[0].OptionID) != "" {
			return wrap(map[string]any{"outcome": "selected", "optionId": strings.TrimSpace(options[0].OptionID)})
		}
	case "allow_session", "accept_session", "allow_always":
		if optID := PickOptionByKind(options, "allow_always", "allow_once"); optID != "" {
			return wrap(map[string]any{"outcome": "selected", "optionId": optID})
		}
	case "deny", "decline", "reject":
		if optID := PickOptionByKind(options, "reject_once", "reject_always"); optID != "" {
			return wrap(map[string]any{"outcome": "selected", "optionId": optID})
		}
	}
	return wrap(map[string]any{"outcome": "cancelled"})
}

// ElicitationRequest is the inbound `elicitation/create` params payload.
type ElicitationRequest struct {
	SessionID       string          `json:"sessionId,omitempty"`
	Mode            string          `json:"mode,omitempty"`
	Message         string          `json:"message"`
	ElicitationID   string          `json:"elicitationId,omitempty"`
	URL             string          `json:"url,omitempty"`
	RequestedSchema json.RawMessage `json:"requestedSchema,omitempty"`
}

// ElicitationQuestion describes one normalized user-input prompt entry derived from JSON Schema.
type ElicitationQuestion struct {
	ID       string              `json:"id"`
	Header   string              `json:"header"`
	Question string              `json:"question"`
	Options  []map[string]string `json:"options"`
}

// BuildElicitationQuestions translates an ACP JSON Schema `requestedSchema` into question entries.
func BuildElicitationQuestions(defaultID, message string, schemaRaw json.RawMessage) []ElicitationQuestion {
	var schema struct {
		Properties map[string]struct {
			Title       string   `json:"title"`
			Description string   `json:"description"`
			Enum        []string `json:"enum"`
		} `json:"properties"`
	}
	if len(schemaRaw) > 0 && json.Unmarshal(schemaRaw, &schema) == nil && len(schema.Properties) > 0 {
		keys := make([]string, 0, len(schema.Properties))
		for k := range schema.Properties {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		out := make([]ElicitationQuestion, 0, len(keys))
		for _, k := range keys {
			prop := schema.Properties[k]
			header := strings.TrimSpace(prop.Title)
			if header == "" {
				header = k
			}
			qText := strings.TrimSpace(prop.Description)
			if qText == "" {
				qText = message
			}
			opts := make([]map[string]string, 0, len(prop.Enum))
			for _, v := range prop.Enum {
				opts = append(opts, map[string]string{"label": v})
			}
			out = append(out, ElicitationQuestion{
				ID:       k,
				Header:   header,
				Question: qText,
				Options:  opts,
			})
		}
		return out
	}
	return []ElicitationQuestion{{
		ID:       defaultID,
		Header:   "Input",
		Question: message,
		Options:  []map[string]string{},
	}}
}

// BuildElicitationResponse formats an `elicitation/create` JSON-RPC result payload.
func BuildElicitationResponse(action string, answers map[string][]string) map[string]any {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "decline", "deny", "reject":
		return map[string]any{"action": "decline"}
	case "cancel":
		return map[string]any{"action": "cancel"}
	}
	content := make(map[string]any, len(answers))
	for k, vals := range answers {
		if len(vals) == 1 {
			content[k] = vals[0]
		} else if len(vals) > 1 {
			content[k] = vals
		}
	}
	return map[string]any{
		"action":  "accept",
		"content": content,
	}
}
