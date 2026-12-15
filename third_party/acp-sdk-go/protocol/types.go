package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	DefaultProtocolVersion      = 1
	MaxJSONRPCLineBytes         = 16 * 1024 * 1024
	DefaultInitTimeout          = 30 * time.Second
	DefaultRPCTimeout           = 30 * time.Second
	DefaultClientVersion        = "0.2.12"
	DefaultProcessGroupKillWait = 150 * time.Millisecond
)

const (
	RuntimeModeFullAccess     = "full-access"
	RuntimeModeReadOnly       = "read-only"
	RuntimeModeWorkspaceWrite = "workspace-write"
	RuntimeModeAuto           = "auto"
	// RuntimeModeReviewed asks the host before every action that is not plain reading.
	RuntimeModeReviewed = "reviewed"
)

// NormalizeRuntimeMode maps canonical or alias runtime modes to one of Kong's canonical modes.
func NormalizeRuntimeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case RuntimeModeReadOnly, "read_only", "readonly":
		return RuntimeModeReadOnly
	case RuntimeModeWorkspaceWrite, "workspace_write":
		return RuntimeModeWorkspaceWrite
	case RuntimeModeAuto:
		return RuntimeModeAuto
	case RuntimeModeReviewed:
		return RuntimeModeReviewed
	case RuntimeModeFullAccess, "full_access", "danger-full-access", "":
		return RuntimeModeFullAccess
	default:
		return RuntimeModeFullAccess
	}
}

// RPCError represents a JSON-RPC 2.0 error returned by an ACP server.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.Message) != "" {
		return fmt.Sprintf("ACP error %d: %s", e.Code, e.Message)
	}
	return fmt.Sprintf("ACP error %d", e.Code)
}

// IsMethodNotFound reports whether err represents a JSON-RPC -32601 or unsupported method error.
func IsMethodNotFound(err error) bool {
	var rpcErr *RPCError
	if errors.As(err, &rpcErr) && rpcErr != nil {
		if rpcErr.Code == -32601 {
			return true
		}
		lower := strings.ToLower(rpcErr.Message)
		return strings.Contains(lower, "method not found") || strings.Contains(lower, "unsupported")
	}
	return false
}

// PromptCapabilities describes optional media and context content blocks accepted by `session/prompt`.
type PromptCapabilities struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
}

// InitializeParams holds outbound `initialize` request parameters.
type InitializeParams struct {
	ProtocolVersion    int            `json:"protocolVersion"`
	ClientCapabilities map[string]any `json:"clientCapabilities,omitempty"`
	ClientInfo         map[string]any `json:"clientInfo,omitempty"`
}

// InitializeResult captures agent capabilities and metadata returned from `initialize`.
type InitializeResult struct {
	ProtocolVersion   int `json:"protocolVersion"`
	AgentCapabilities struct {
		LoadSession         bool               `json:"loadSession"`
		PromptCapabilities  PromptCapabilities `json:"promptCapabilities"`
		SessionCapabilities struct {
			Resume map[string]any `json:"resume"`
			Fork   map[string]any `json:"fork"`
			List   map[string]any `json:"list"`
		} `json:"sessionCapabilities"`
		MCPCapabilities struct {
			HTTP bool `json:"http"`
			SSE  bool `json:"sse"`
		} `json:"mcpCapabilities"`
		Meta map[string]any `json:"_meta"`
	} `json:"agentCapabilities"`
	AgentInfo struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"agentInfo"`
}

// ConfigChoice represents a selectable option value in an ACP config option.
type ConfigChoice struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ConfigOption describes an ACP session configuration entry (model, thought level, service tier, etc.).
type ConfigOption struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	Category     string          `json:"category,omitempty"`
	Type         string          `json:"type"`
	CurrentValue string          `json:"currentValue,omitempty"`
	Options      json.RawMessage `json:"options,omitempty"`
}

// Choices extracts flat or grouped selectable options from ConfigOption.Options.
func (o ConfigOption) Choices() []ConfigChoice {
	if len(o.Options) == 0 {
		return nil
	}
	var rawEntries []map[string]json.RawMessage
	if err := json.Unmarshal(o.Options, &rawEntries); err != nil {
		return nil
	}
	var out []ConfigChoice
	for _, entry := range rawEntries {
		if _, hasVal := entry["value"]; hasVal {
			var c ConfigChoice
			b, _ := json.Marshal(entry)
			if json.Unmarshal(b, &c) == nil && (strings.TrimSpace(c.Value) != "" || strings.TrimSpace(c.Name) != "") {
				out = append(out, c)
			}
			continue
		}
		if nestedRaw, hasNested := entry["options"]; hasNested {
			var nested []ConfigChoice
			if json.Unmarshal(nestedRaw, &nested) == nil {
				for _, c := range nested {
					if strings.TrimSpace(c.Value) != "" || strings.TrimSpace(c.Name) != "" {
						out = append(out, c)
					}
				}
			}
		}
	}
	return out
}

// ConfigIDSet identifies standard config option IDs and advertised defaults.
type ConfigIDSet struct {
	ModelConfigID       string
	EffortConfigID      string
	ServiceTierConfigID string
	DefaultModel        string
	DefaultEffort       string
}

// ResolveConfigIDs inspects ConfigOption entries to locate model, reasoning effort, and service tier IDs.
func ResolveConfigIDs(opts []ConfigOption) ConfigIDSet {
	var out ConfigIDSet
	for _, opt := range opts {
		cat := strings.ToLower(strings.TrimSpace(opt.Category))
		id := strings.ToLower(strings.TrimSpace(opt.ID))
		switch {
		case cat == "model" || id == "model" || id == "model_id":
			out.ModelConfigID = opt.ID
			if out.DefaultModel == "" && strings.TrimSpace(opt.CurrentValue) != "" {
				out.DefaultModel = strings.TrimSpace(opt.CurrentValue)
			}
		case cat == "thought_level" || cat == "reasoning" || cat == "thinking" ||
			id == "reasoning_effort" || id == "effort" || id == "thought_level":
			out.EffortConfigID = opt.ID
			if out.DefaultEffort == "" && strings.TrimSpace(opt.CurrentValue) != "" {
				out.DefaultEffort = strings.TrimSpace(opt.CurrentValue)
			}
		case cat == "service_tier" || id == "service_tier":
			out.ServiceTierConfigID = opt.ID
		}
	}
	return out
}

// SetConfigResult is returned from `session/set_model` or `session/set_config_option`.
type SetConfigResult struct {
	ConfigOptions []ConfigOption `json:"configOptions,omitempty"`
}

// AvailableModel describes a model listed in `SessionResult.Models`.
type AvailableModel struct {
	ModelID     string `json:"modelId"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ModelsState captures available models and current active model returned by session open RPCs.
type ModelsState struct {
	CurrentModelID  string           `json:"currentModelId"`
	AvailableModels []AvailableModel `json:"availableModels"`
}

// AvailableMode describes a permission/interaction mode returned by session open RPCs.
type AvailableMode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ModesState captures available modes and current mode ID returned by session open RPCs.
type ModesState struct {
	CurrentModeID  string          `json:"currentModeId"`
	AvailableModes []AvailableMode `json:"availableModes"`
}

// SessionResult captures `session/new`, `session/resume`, `session/load`, or `session/fork` responses.
type SessionResult struct {
	SessionID     string         `json:"sessionId"`
	ConfigOptions []ConfigOption `json:"configOptions,omitempty"`
	Models        *ModelsState   `json:"models,omitempty"`
	Modes         *ModesState    `json:"modes,omitempty"`
}

// ExtractedModel is a normalized model catalog entry advertised by an ACP server.
type ExtractedModel struct {
	ID          string
	DisplayName string
	IsDefault   bool
}

// ExtractModels extracts advertised models from `SessionResult.Models` or `ConfigOptions`.
func ExtractModels(res SessionResult) []ExtractedModel {
	var out []ExtractedModel
	if res.Models != nil && len(res.Models.AvailableModels) > 0 {
		for _, m := range res.Models.AvailableModels {
			if strings.TrimSpace(m.ModelID) == "" {
				continue
			}
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = m.ModelID
			}
			out = append(out, ExtractedModel{
				ID:          m.ModelID,
				DisplayName: name,
				IsDefault:   m.ModelID == res.Models.CurrentModelID,
			})
		}
		return out
	}
	for _, opt := range res.ConfigOptions {
		cat := strings.ToLower(strings.TrimSpace(opt.Category))
		id := strings.ToLower(strings.TrimSpace(opt.ID))
		if cat != "model" && id != "model" && id != "model_id" {
			continue
		}
		for _, ch := range opt.Choices() {
			if strings.TrimSpace(ch.Value) == "" {
				continue
			}
			name := strings.TrimSpace(ch.Name)
			if name == "" {
				name = ch.Value
			}
			out = append(out, ExtractedModel{
				ID:          ch.Value,
				DisplayName: name,
				IsDefault:   ch.Value == opt.CurrentValue,
			})
		}
	}
	return out
}

// PickModeForRuntime selects the best matching advertised ACP mode for a normalized runtimeMode.
func PickModeForRuntime(available []string, runtimeMode string) string {
	if len(available) == 0 {
		return ""
	}
	var prefs []string
	switch NormalizeRuntimeMode(runtimeMode) {
	case RuntimeModeFullAccess:
		prefs = []string{"yolo", "full-access", "full_access", "always-approve", "always_approve", "bypasspermissions", "bypass", "agent", "code"}
	case RuntimeModeReadOnly:
		prefs = []string{"plan", "ask", "read-only", "read_only", "readonly"}
	case RuntimeModeReviewed:
		prefs = []string{"default", "normal", "agent", "code"}
	default:
		prefs = []string{"workspace-write", "workspace_write", "default", "normal", "edit"}
	}
	for _, want := range prefs {
		for _, avail := range available {
			if strings.EqualFold(strings.TrimSpace(avail), want) {
				return strings.TrimSpace(avail)
			}
		}
	}
	return ""
}

// MCPServerEnvVar represents one ACP stdio MCP server environment binding.
type MCPServerEnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// MCPServerStdio describes an ACP stdio MCP server entry passed on session open or set_mcp_servers.
type MCPServerStdio struct {
	Type    string            `json:"type,omitempty"`
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     []MCPServerEnvVar `json:"env"`
}

// BuildHTTPMCPServer builds an ACP native HTTP MCP server descriptor when endpointURL is non-empty.
func BuildHTTPMCPServer(name, endpointURL, bearerToken string) (map[string]any, bool) {
	ep := strings.TrimSpace(endpointURL)
	if ep == "" {
		return nil, false
	}
	srvName := strings.TrimSpace(name)
	if srvName == "" {
		srvName = "kong"
	}
	headers := make([]map[string]string, 0, 1)
	if tok := strings.TrimSpace(bearerToken); tok != "" {
		headers = append(headers, map[string]string{
			"name":  "Authorization",
			"value": "Bearer " + tok,
		})
	}
	return map[string]any{
		"type":    "http",
		"name":    srvName,
		"url":     ep,
		"headers": headers,
	}, true
}
