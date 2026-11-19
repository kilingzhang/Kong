package agentsvc

import (
	"context"
	"io"
	"strings"
)

// NormalizeEngine maps raw or empty engine strings to a supported runtime identifier.
func NormalizeEngine(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case EngineAntigravity:
		return EngineAntigravity
	default:
		return EngineCodex
	}
}

// Antigravity authentication method identifiers matching `agy acp` initialize authMethods.
const (
	AntigravityAuthOAuthPersonal = "oauth-personal"
	AntigravityAuthOAuthBusiness = "oauth-business"
	AntigravityAuthGeminiAPIKey  = "gemini-api-key"
	AntigravityAuthAgentPlatform = "agent-platform"
)

// NormalizeAntigravityAuthMethod returns a canonical Antigravity auth method ID.
func NormalizeAntigravityAuthMethod(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case AntigravityAuthOAuthBusiness:
		return AntigravityAuthOAuthBusiness
	case AntigravityAuthGeminiAPIKey:
		return AntigravityAuthGeminiAPIKey
	case AntigravityAuthAgentPlatform:
		return AntigravityAuthAgentPlatform
	default:
		return AntigravityAuthOAuthPersonal
	}
}

// AntigravityAuthPhase values describe the active interactive sign-in flow state.
const (
	AntigravityAuthPhaseIdle      = "idle"
	AntigravityAuthPhaseStarting  = "starting"
	AntigravityAuthPhaseWaiting   = "waiting"
	AntigravityAuthPhaseVerifying = "verifying"
	AntigravityAuthPhaseSucceeded = "succeeded"
	AntigravityAuthPhaseFailed    = "failed"
	AntigravityAuthPhaseCancelled = "cancelled"
)

// AntigravityAuthConfig configures how Kong authenticates `agy acp`.
type AntigravityAuthConfig struct {
	Method      string `json:"method"`
	APIKey      string `json:"api_key,omitempty"`
	ClearAPIKey bool   `json:"clear_api_key,omitempty"`
	HasAPIKey   bool   `json:"has_api_key,omitempty"`
	GCPProject  string `json:"gcp_project,omitempty"`
	GCPLocation string `json:"gcp_location,omitempty"`
}

// Redacted returns a copy safe for IPC status snapshots with raw API keys stripped.
func (c AntigravityAuthConfig) Redacted() AntigravityAuthConfig {
	out := c
	if strings.TrimSpace(out.APIKey) != "" {
		out.HasAPIKey = true
	}
	out.APIKey = ""
	out.ClearAPIKey = false
	out.Method = NormalizeAntigravityAuthMethod(out.Method)
	return out
}

// AntigravityAuthState reports an interactive OAuth sign-in flow in progress or recently settled.
type AntigravityAuthState struct {
	Phase            string `json:"phase"`
	FlowID           string `json:"flow_id,omitempty"`
	AuthorizationURL string `json:"authorization_url,omitempty"`
	ExpiresAt        int64  `json:"expires_at,omitempty"`
	Message          string `json:"message,omitempty"`
}

// AntigravityStatus summarizes Antigravity ACP health, auth state, account status, and models.
type AntigravityStatus struct {
	Running       bool                  `json:"running"`
	Installed     bool                  `json:"installed"`
	BinaryPath    string                `json:"binary_path,omitempty"`
	ServerVersion string                `json:"server_version,omitempty"`
	Error         string                `json:"error,omitempty"`
	AuthConfig    AntigravityAuthConfig `json:"auth_config"`
	AuthState     AntigravityAuthState  `json:"auth_state"`
	Account       AccountStatus         `json:"account"`
	Models        []ModelOption         `json:"models,omitempty"`
	SlashCommands []string              `json:"slash_commands,omitempty"`
}

// AntigravitySpawnSpec describes an `agy acp` process launch request.
type AntigravitySpawnSpec struct {
	ExecutablePath string
	Args           []string
	Dir            string
	ProfileDir     string
	ACPDir         string
	TmpDir         string
	Env            []string
}

// AntigravityStdioPipes abstracts a spawned ACP process or an in-memory test double.
type AntigravityStdioPipes struct {
	Stdin         io.WriteCloser
	Stdout        io.ReadCloser
	Stderr        io.ReadCloser
	ServerVersion string
	Wait          func() error
	Kill          func() error
}

// AntigravityConnFactory overrides spawning `agy acp` subprocesses in deterministic unit/UI tests.
type AntigravityConnFactory func(ctx context.Context, spec AntigravitySpawnSpec) (AntigravityStdioPipes, error)

// AntigravityMCPKeyValue represents a header or environment entry in an ACP MCP server descriptor.
type AntigravityMCPKeyValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// AntigravityMCPServer describes one MCP server injected into ACP session/new, session/resume, or session/load.
// Matches EffectAcpSchema.McpServer across stdio, http, sse, and acp transports.
type AntigravityMCPServer struct {
	Type     string                   `json:"type,omitempty"` // "", "stdio", "http", "sse", "acp"
	Name     string                   `json:"name"`
	Command  string                   `json:"command,omitempty"`
	Args     []string                 `json:"args,omitempty"`
	Env      []AntigravityMCPKeyValue `json:"env,omitempty"`
	URL      string                   `json:"url,omitempty"`
	Headers  []AntigravityMCPKeyValue `json:"headers,omitempty"`
	ServerID string                   `json:"serverId,omitempty"`
	Meta     map[string]any           `json:"_meta,omitempty"`
}

// AntigravitySessionMCPConfig supplies transport variants for capability-negotiated MCP injection,
// matching T3 Code AcpSessionRuntime (acp > http when MCPOverHTTP > stdio fallback).
type AntigravitySessionMCPConfig struct {
	StdioServers []AntigravityMCPServer
	HTTPServers  []AntigravityMCPServer
	ACPServers   []AntigravityMCPServer
	MCPOverHTTP  bool
}

// AntigravityMCPProvider resolves per-session MCP servers for conversational Antigravity sessions.
// Disposable helper runtimes (login, logout, model refresh) never call this and always pass mcpServers=[].
type AntigravityMCPProvider func(ctx context.Context, sess Session, proj Project) AntigravitySessionMCPConfig
