package protocol

import (
	"fmt"
	"strconv"
	"strings"
)

// MCPElicitationRequest decodes an incoming `elicitation` / `mcp_elicitation` control request.
type MCPElicitationRequest struct {
	ServerName         string         `json:"serverName"`
	MCPServerName      string         `json:"mcp_server_name"`
	DisplayName        string         `json:"display_name"`
	Title              string         `json:"title"`
	Description        string         `json:"description"`
	Message            string         `json:"message"`
	Mode               string         `json:"mode"`
	URL                string         `json:"url"`
	RequestedSchema    map[string]any `json:"requestedSchema"`
	RequestedSchemaSnk map[string]any `json:"requested_schema"`
}

// EffectiveServerName returns the server identifier preferring `mcp_server_name`, `serverName`, then `display_name`.
func (r MCPElicitationRequest) EffectiveServerName() string {
	for _, v := range []string{r.MCPServerName, r.ServerName, r.DisplayName} {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// EffectiveMessage returns the user-facing prompt preferring `message`, `description`, then `title`.
func (r MCPElicitationRequest) EffectiveMessage() string {
	for _, v := range []string{r.Message, r.Description, r.Title} {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// EffectiveSchema returns `requested_schema` if non-empty, otherwise `requestedSchema`.
func (r MCPElicitationRequest) EffectiveSchema() map[string]any {
	if len(r.RequestedSchemaSnk) > 0 {
		return r.RequestedSchemaSnk
	}
	return r.RequestedSchema
}

// EffectiveMode returns the lowercased elicitation mode (e.g. "form", "url").
func (r MCPElicitationRequest) EffectiveMode() string {
	return strings.ToLower(strings.TrimSpace(r.Mode))
}

// StripSchemaDefaults removes `"default"` only from each property schema under `schema["properties"]`,
// preserving any legitimate form property literally named `"default"`.
func StripSchemaDefaults(schema map[string]any) map[string]any {
	if schema == nil {
		return nil
	}
	out := make(map[string]any, len(schema))
	for k, v := range schema {
		if k == "properties" {
			if props, ok := v.(map[string]any); ok {
				cleanProps := make(map[string]any, len(props))
				for propName, propVal := range props {
					if propMap, okMap := propVal.(map[string]any); okMap {
						cp := make(map[string]any, len(propMap))
						for pk, pv := range propMap {
							if pk == "default" {
								continue
							}
							cp[pk] = pv
						}
						cleanProps[propName] = cp
					} else {
						cleanProps[propName] = propVal
					}
				}
				out[k] = cleanProps
				continue
			}
		}
		out[k] = v
	}
	return out
}

// BuildMCPElicitationFormContent coerces answer strings into typed JSON form values using schema property types.
func BuildMCPElicitationFormContent(schema map[string]any, answers map[string][]string) map[string]any {
	content := make(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	for fieldName, vals := range answers {
		if len(vals) == 0 {
			continue
		}
		rawVal := strings.TrimSpace(vals[0])
		propSchema, _ := props[fieldName].(map[string]any)
		fieldType, _ := propSchema["type"].(string)
		switch strings.ToLower(strings.TrimSpace(fieldType)) {
		case "boolean":
			content[fieldName] = strings.EqualFold(rawVal, "true") || rawVal == "1" || strings.EqualFold(rawVal, "yes")
		case "integer":
			if n, err := strconv.ParseInt(rawVal, 10, 64); err == nil {
				content[fieldName] = n
			}
		case "number":
			if f, err := strconv.ParseFloat(rawVal, 64); err == nil {
				content[fieldName] = f
			}
		case "array":
			content[fieldName] = vals
		default:
			content[fieldName] = rawVal
		}
	}
	return content
}

// UserDialogPayload carries nested timing and token estimates in `request_user_dialog` frames.
type UserDialogPayload struct {
	SessionAgeMinutes int   `json:"sessionAgeMinutes"`
	EstimatedTokens   int64 `json:"estimatedTokens"`
}

// UserDialogRequest decodes an incoming `request_user_dialog` / `user_dialog` control request.
type UserDialogRequest struct {
	DialogKind  string             `json:"dialog_kind"`
	DialogKindC string             `json:"dialogKind"`
	DialogType  string             `json:"dialog_type"`
	Kind        string             `json:"kind"`
	TokenCount  int64              `json:"token_count"`
	IdleMinutes int                `json:"idle_minutes"`
	Message     string             `json:"message"`
	Payload     *UserDialogPayload `json:"payload"`
}

// EffectiveKind returns the lowercased dialog kind across wire field variants.
func (r UserDialogRequest) EffectiveKind() string {
	for _, v := range []string{r.DialogKind, r.DialogKindC, r.DialogType, r.Kind} {
		if s := strings.ToLower(strings.TrimSpace(v)); s != "" {
			return s
		}
	}
	return ""
}

// EffectiveAgeAndTokens resolves idle duration in minutes and estimated context tokens.
func (r UserDialogRequest) EffectiveAgeAndTokens() (ageMinutes int, estimatedTokens int64) {
	ageMinutes = r.IdleMinutes
	estimatedTokens = r.TokenCount
	if r.Payload != nil {
		if r.Payload.SessionAgeMinutes > 0 {
			ageMinutes = r.Payload.SessionAgeMinutes
		}
		if r.Payload.EstimatedTokens > 0 {
			estimatedTokens = r.Payload.EstimatedTokens
		}
	}
	return ageMinutes, estimatedTokens
}

// FormatResumeReturnQuestion builds the prompt question presented for `resume_return` dialogs.
func (r UserDialogRequest) FormatResumeReturnQuestion() string {
	if q := strings.TrimSpace(r.Message); q != "" {
		return q
	}
	ageMins, estTokens := r.EffectiveAgeAndTokens()
	if estTokens > 0 && ageMins > 0 {
		return fmt.Sprintf("This session has been idle for %s with ~%s tokens in context. Compact it before continuing?", FormatSessionAgeMinutes(ageMins), FormatCommaInt64(estTokens))
	}
	return "This session's prompt cache has expired. Compact conversation history before continuing?"
}

// FormatCommaInt64 formats an integer with comma thousands separators.
func FormatCommaInt64(n int64) string {
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		return s
	}
	var out strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		out.WriteString(s[:rem])
		if len(s) > rem {
			out.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			out.WriteByte(',')
		}
		out.WriteString(s[i : i+3])
	}
	return out.String()
}

// FormatSessionAgeMinutes formats idle minutes into `Xh Ym`, `Xh`, or `Ym`.
func FormatSessionAgeMinutes(mins int) string {
	if mins >= 60 {
		h := mins / 60
		m := mins % 60
		if m > 0 {
			return fmt.Sprintf("%dh %dm", h, m)
		}
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dm", mins)
}
