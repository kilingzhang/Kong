package protocol

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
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
	case "allow", "accept", "approve", "allow_once", "answered",
		"acceptforsession", "accept_for_session", "accept_session", "allow_session":
		// The host remembers a session's answer: an agent may keep its own
		// "always" for the whole project, or for good.
		if optID := PickOptionByKind(options, "allow_once", "allow_always"); optID != "" {
			return wrap(map[string]any{"outcome": "selected", "optionId": optID})
		}
		if len(dec.Answers) > 0 && len(options) > 0 && strings.TrimSpace(options[0].OptionID) != "" {
			return wrap(map[string]any{"outcome": "selected", "optionId": strings.TrimSpace(options[0].OptionID)})
		}
	case "allow_always":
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
	ID          string              `json:"id"`
	Header      string              `json:"header"`
	Question    string              `json:"question"`
	Type        string              `json:"type,omitempty"`
	Required    bool                `json:"required,omitempty"`
	MultiSelect bool                `json:"multiSelect,omitempty"`
	AllowOther  bool                `json:"allowOther,omitempty"`
	Options     []map[string]string `json:"options"`
}

type elicitationSchemaOption struct {
	Const       *string `json:"const"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
}

type elicitationSchemaProperty struct {
	Type        string                    `json:"type"`
	Title       string                    `json:"title"`
	Description string                    `json:"description"`
	Enum        []string                  `json:"enum"`
	OneOf       []elicitationSchemaOption `json:"oneOf"`
	MinLength   *int                      `json:"minLength"`
	Items       *struct {
		Enum  []string                  `json:"enum"`
		AnyOf []elicitationSchemaOption `json:"anyOf"`
		OneOf []elicitationSchemaOption `json:"oneOf"`
	} `json:"items"`
}

type parsedElicitationField struct {
	id          string
	kind        string // "text" | "boolean" | "number" | "integer" | "choice" | "multiChoice"
	allowsEmpty bool
	required    bool
	values      map[string]bool
	options     []map[string]string
	prop        elicitationSchemaProperty
}

func parseElicitationTitledOptions(entries []elicitationSchemaOption) ([]map[string]string, map[string]bool) {
	opts := make([]map[string]string, 0, len(entries))
	vals := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry.Const == nil {
			continue
		}
		val := *entry.Const
		label := strings.TrimSpace(entry.Title)
		if label == "" {
			label = strings.TrimSpace(val)
		}
		if label == "" {
			// Preserve titled choices whose const and title are both empty (#46733).
			quoted, _ := json.Marshal(val)
			label = string(quoted)
		}
		opt := map[string]string{"label": label, "value": val}
		if desc := strings.TrimSpace(entry.Description); desc != "" {
			opt["description"] = desc
		}
		opts = append(opts, opt)
		vals[val] = true
	}
	return opts, vals
}

func parseElicitationSchema(schemaRaw json.RawMessage) (ordered []parsedElicitationField, byID map[string]parsedElicitationField, companions map[string]string, ok bool) {
	if len(schemaRaw) == 0 {
		return nil, nil, nil, false
	}
	var doc struct {
		Properties map[string]elicitationSchemaProperty `json:"properties"`
		Required   []string                             `json:"required"`
	}
	if json.Unmarshal(schemaRaw, &doc) != nil || len(doc.Properties) == 0 {
		return nil, nil, nil, false
	}
	reqSet := make(map[string]bool, len(doc.Required))
	for _, r := range doc.Required {
		reqSet[r] = true
	}
	keys := make([]string, 0, len(doc.Properties))
	for k := range doc.Properties {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	byID = make(map[string]parsedElicitationField, len(keys))
	ordered = make([]parsedElicitationField, 0, len(keys))
	for _, k := range keys {
		prop := doc.Properties[k]
		f := parsedElicitationField{
			id:          k,
			kind:        "text",
			allowsEmpty: prop.MinLength == nil || *prop.MinLength <= 0,
			required:    reqSet[k],
			prop:        prop,
		}
		switch strings.ToLower(strings.TrimSpace(prop.Type)) {
		case "boolean":
			f.kind = "boolean"
		case "integer":
			f.kind = "integer"
		case "number":
			f.kind = "number"
		case "array":
			f.kind = "multiChoice"
			if prop.Items != nil {
				if len(prop.Items.AnyOf) > 0 {
					f.options, f.values = parseElicitationTitledOptions(prop.Items.AnyOf)
				} else if len(prop.Items.OneOf) > 0 {
					f.options, f.values = parseElicitationTitledOptions(prop.Items.OneOf)
				} else if len(prop.Items.Enum) > 0 {
					f.values = make(map[string]bool, len(prop.Items.Enum))
					for _, v := range prop.Items.Enum {
						f.options = append(f.options, map[string]string{"label": v, "value": v})
						f.values[v] = true
					}
				}
			}
		default:
			if len(prop.OneOf) > 0 {
				f.kind = "choice"
				f.options, f.values = parseElicitationTitledOptions(prop.OneOf)
			} else if len(prop.Enum) > 0 {
				f.kind = "choice"
				f.values = make(map[string]bool, len(prop.Enum))
				for _, v := range prop.Enum {
					f.options = append(f.options, map[string]string{"label": v, "value": v})
					f.values[v] = true
				}
			}
		}
		byID[k] = f
		ordered = append(ordered, f)
	}

	// Fold optional `<id>__other` or `<id>_other` text companion into optional choice/multiChoice `<id>` (#43233).
	companions = make(map[string]string)
	for _, f := range ordered {
		if (f.kind != "choice" && f.kind != "multiChoice") || f.required {
			continue
		}
		for _, cand := range []string{f.id + "__other", f.id + "_other"} {
			if comp, exists := byID[cand]; exists && comp.kind == "text" && !comp.required {
				companions[f.id] = cand
				break
			}
		}
	}
	return ordered, byID, companions, true
}

// BuildElicitationQuestions translates an ACP JSON Schema `requestedSchema` into question entries.
func BuildElicitationQuestions(defaultID, message string, schemaRaw json.RawMessage) []ElicitationQuestion {
	ordered, _, companions, ok := parseElicitationSchema(schemaRaw)
	if ok {
		hiddenCompanions := make(map[string]bool, len(companions))
		for _, compID := range companions {
			hiddenCompanions[compID] = true
		}
		out := make([]ElicitationQuestion, 0, len(ordered))
		for _, f := range ordered {
			if hiddenCompanions[f.id] {
				continue
			}
			header := strings.TrimSpace(f.prop.Title)
			if header == "" {
				header = f.id
			}
			qText := strings.TrimSpace(f.prop.Description)
			if qText == "" {
				qText = message
			}
			opts := f.options
			if opts == nil {
				opts = []map[string]string{}
			}
			_, allowOther := companions[f.id]
			out = append(out, ElicitationQuestion{
				ID:          f.id,
				Header:      header,
				Question:    qText,
				Type:        f.kind,
				Required:    f.required,
				MultiSelect: f.kind == "multiChoice",
				AllowOther:  allowOther,
				Options:     opts,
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

// BuildElicitationResponse formats an `elicitation/create` JSON-RPC result payload without schema coercion.
func BuildElicitationResponse(action string, answers map[string][]string) map[string]any {
	return BuildElicitationResponseWithSchema(action, answers, nil)
}

// BuildElicitationResponseWithSchema formats an `elicitation/create` JSON-RPC result payload,
// coercing typed fields, omitting skipped optional blank values (#46667/#43380/#43251), and
// routing free-text answers to folded `<id>__other`/`<id>_other` companion fields (#43233).
func BuildElicitationResponseWithSchema(action string, answers map[string][]string, schemaRaw json.RawMessage) map[string]any {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "decline", "deny", "reject":
		return map[string]any{"action": "decline"}
	case "cancel":
		return map[string]any{"action": "cancel"}
	}
	ordered, byID, companions, hasSchema := parseElicitationSchema(schemaRaw)
	if !hasSchema {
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

	content := make(map[string]any, len(answers))
	for _, f := range ordered {
		vals, present := answers[f.id]
		if !present || len(vals) == 0 {
			continue
		}
		first := vals[0]
		switch f.kind {
		case "text":
			// Omit skipped optional text when schema forbids empty string (minLength > 0, #46667).
			if !f.required && !f.allowsEmpty && strings.TrimSpace(first) == "" {
				continue
			}
			content[f.id] = first
		case "boolean":
			low := strings.ToLower(strings.TrimSpace(first))
			if low == "true" {
				content[f.id] = true
			} else if low == "false" {
				content[f.id] = false
			}
		case "integer":
			if trimmed := strings.TrimSpace(first); trimmed != "" {
				if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
					content[f.id] = n
				}
			}
		case "number":
			if trimmed := strings.TrimSpace(first); trimmed != "" {
				if n, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
					content[f.id] = n
				}
			}
		case "choice":
			if f.values[first] {
				content[f.id] = first
			} else if compID, ok := companions[f.id]; ok {
				comp := byID[compID]
				if strings.TrimSpace(first) != "" && (first != "" || comp.allowsEmpty) {
					content[compID] = first
				}
			} else if first != "" {
				content[f.id] = first
			}
		case "multiChoice":
			selected := make([]string, 0, len(vals))
			var custom []string
			for _, v := range vals {
				trimmed := strings.TrimSpace(v)
				if trimmed == "" && !f.values[v] {
					continue
				}
				if len(f.values) == 0 || f.values[v] {
					if !slices.Contains(selected, v) {
						selected = append(selected, v)
					}
				} else if _, hasComp := companions[f.id]; hasComp {
					custom = append(custom, trimmed)
				} else if !slices.Contains(selected, trimmed) {
					selected = append(selected, trimmed)
				}
			}
			if len(selected) > 0 || (f.required && len(custom) == 0) {
				content[f.id] = selected
			}
			if len(custom) > 0 {
				if compID, ok := companions[f.id]; ok {
					content[compID] = strings.Join(custom, "\n")
				}
			}
		}
	}
	return map[string]any{
		"action":  "accept",
		"content": content,
	}
}
