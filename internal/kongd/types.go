package kongd

import (
	"encoding/json"
	"fmt"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongnet/mesh"
	"kong/internal/termsvc"
)

const TerminalDataSubprotocol = "kong.terminal.v1"

// Error codes aligned with the control API specification.
const (
	ErrCodeBadRequest        = "bad_request"
	ErrCodeNotFound          = "not_found"
	ErrCodeMethodNotFound    = "method_not_found"
	ErrCodeConflict          = "conflict"
	ErrCodeNotSupported      = "not_supported"
	ErrCodeRefused           = "refused"
	ErrCodeClientUnavailable = "client_unavailable"
	ErrCodeTooLarge          = "too_large"
	ErrCodeRevisionTooLow    = "revision_too_low"
	ErrCodeTimeout           = "timeout"
	ErrCodeInternal          = "internal"
)

type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("%s (%d): %s", e.Code, e.Status, e.Message)
}

func NewAPIError(code string, status int, msg string) *APIError {
	return &APIError{Code: code, Message: msg, Status: status}
}

// Admission kinds reported on ListenerInfo and Principal.
const (
	AdmissionPeerCredentials     = "peer_credentials"
	AdmissionTailscaleOwner      = "tailscale_owner"
	AdmissionTailscaleIdentified = "tailscale_identified"
	AdmissionPairedBearer        = "paired_bearer"
	AdmissionLoginServer         = "login_server"
	AdmissionAnonymous           = "anonymous"
)

// Principal describes how the server authenticated a caller on a transport.
type Principal struct {
	Kind           string `json:"kind"` // "peer", "tailscale_owner", "tailscale_identified", "paired_bearer", "login_server", "anonymous", "internal"
	Admission      string `json:"admission,omitempty"`
	Transport      string `json:"transport"`      // "unix", "tcp", "tsnet", "tailnet", "tailnet-serve", "login-server", "internal"
	Path           string `json:"path,omitempty"` // "unix", "tailscale", "tailnet", "tailnet-serve", "login-server", "tcp", "internal"
	Display        string `json:"display"`
	RemoteAddr     string `json:"remote_addr,omitempty"`
	UID            *int   `json:"uid,omitempty"`
	GID            *int   `json:"gid,omitempty"`
	PID            *int   `json:"pid,omitempty"`
	TailnetLogin   string `json:"tailnet_login,omitempty"`
	TailnetUserID  int64  `json:"tailnet_user_id,omitempty"`
	TailnetNode    string `json:"tailnet_node,omitempty"`
	PairedClientID string `json:"paired_client_id,omitempty"`
	LoginUser      string `json:"login_user,omitempty"`
}

// ListenerInfo describes an active server endpoint and its admission rule.
type ListenerInfo struct {
	Endpoint  string   `json:"endpoint"`
	Addresses []string `json:"addresses,omitempty"`
	Transport string   `json:"transport"`
	Admission string   `json:"admission,omitempty"`
	Primary   bool     `json:"primary,omitempty"`
}

type ConfigSummary struct {
	Generation   uint64 `json:"generation"`
	ScriptEngine string `json:"script_engine"` // "moejs"
	PluginCount  int    `json:"plugin_count"`
}

type ServerStatus struct {
	APIRevision     int            `json:"api_revision"`
	HostID          string         `json:"host_id,omitempty"`
	HostLabel       string         `json:"host_label,omitempty"`
	Settings        ServerSettings `json:"settings"`
	Network         NetworkStatus  `json:"network"`
	Clients         []ClientInfo   `json:"clients"`
	Running         bool           `json:"running"`
	PID             int            `json:"pid"`
	InstanceID      string         `json:"instance_id"`
	Version         string         `json:"version"`
	ResponsiblePath string         `json:"responsible_path,omitempty"`
	Endpoint        string         `json:"endpoint"`
	SocketPath      string         `json:"socket_path"`
	// StateDir names the directory this daemon serves, so a caller can tell
	// its own server from a stray instance holding the same socket path.
	StateDir      string         `json:"state_dir,omitempty"`
	StartedAt     time.Time      `json:"started_at"`
	UptimeSec     int64          `json:"uptime_sec"`
	ExitEmpty     bool           `json:"exit_empty"`
	ClientCount   int            `json:"client_count"`
	Config        ConfigSummary  `json:"config"`
	Listeners     []ListenerInfo `json:"listeners,omitempty"`
	You           *Principal     `json:"you,omitempty"`
	StateRevision uint64         `json:"state_revision"`
	// ServerDomain identifies the running server's source inputs so a client
	// can tell a UI-only app update from one that also needs a server restart.
	ServerDomain string `json:"server_domain,omitempty"`
	// ActiveTurns counts sessions with a running or starting turn, which a
	// server restart would interrupt.
	ActiveTurns int `json:"active_turns"`
	// ScreenViewers counts live remote screen subscriptions and ControlLeases
	// counts held desktop control leases. Both keep the server from restarting
	// mid-share without an explicit confirmation.
	ScreenViewers int                    `json:"screen_viewers"`
	ControlLeases int                    `json:"control_leases"`
	Capabilities  *mesh.NodeCapabilities `json:"capabilities,omitempty"`
}

type VersionInfo struct {
	Version        string `json:"version"`
	ControlProto   string `json:"control_protocol"`
	APIMinRevision int    `json:"api_min_revision"`
	APIMaxRevision int    `json:"api_server_revision"`
	ScriptRuntime  string `json:"script_runtime"`
}

type WhoAmIOutput struct {
	You             Principal `json:"you"`
	HostID          string    `json:"host_id,omitempty"`
	ServerUID       int       `json:"server_uid"`
	ServerPID       int       `json:"server_pid"`
	ResponsiblePath string    `json:"responsible_path,omitempty"`
}

// --- Control Connection Wire Protocol (`kong.control.v1`) ---

type ClientSelfInfo struct {
	RemoteControl bool     `json:"remote_control,omitempty"`
	Kind          string   `json:"kind,omitempty"`     // "app", "cli", "agent", "other"
	Platform      string   `json:"platform,omitempty"` // "macos", "linux", "windows", "web", "ios"
	Name          string   `json:"name,omitempty"`
	Version       string   `json:"version,omitempty"`
	Label         string   `json:"label,omitempty"`
	Actions       []string `json:"actions,omitempty"`
}

type HelloMessage struct {
	Type           string          `json:"type"` // "hello"
	Protocol       string          `json:"protocol"`
	APIRevision    *int            `json:"api_revision,omitempty"`
	APIMinRevision *int            `json:"api_min_revision,omitempty"`
	ReconnectToken string          `json:"reconnect_token,omitempty"`
	Features       []string        `json:"features,omitempty"`
	ClientInfo     *ClientSelfInfo `json:"client_info,omitempty"`
}

type ConnectionLimits struct {
	MaxMessageBytes int `json:"max_message_bytes"`
}

type WelcomeClient struct {
	ID             string `json:"id"`
	ReconnectToken string `json:"reconnect_token"`
	Resumed        bool   `json:"resumed"`
}

type WelcomeMessage struct {
	Type              string           `json:"type"` // "welcome"
	Protocol          string           `json:"protocol"`
	Limits            ConnectionLimits `json:"limits"`
	Client            *WelcomeClient   `json:"client,omitempty"`
	Features          []string         `json:"features,omitempty"`
	APIRevision       int              `json:"api_revision"`
	APIServerRevision int              `json:"api_server_revision"`
	APIMinRevision    int              `json:"api_min_revision"`
}

type RequestMessage struct {
	Type    string          `json:"type"` // "request"
	ID      string          `json:"id"`
	Method  string          `json:"method"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type ResponseMessage struct {
	Type    string          `json:"type"` // "response"
	ID      string          `json:"id"`
	Seq     uint64          `json:"seq"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   *APIError       `json:"error,omitempty"`
}

type ControlEvent struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type EventMessage struct {
	Type    string       `json:"type"` // "event"
	Seq     uint64       `json:"seq"`
	Payload ControlEvent `json:"payload"`
}

// ChunkMessage carries one base64-encoded slice of a control JSON message
// whose serialized length exceeded MaxMessageBytes.
type ChunkMessage struct {
	Type  string `json:"type"` // "chunk"
	ID    string `json:"id"`
	Index int    `json:"index"`
	Total int    `json:"total"`
	Data  string `json:"data"`
}

// --- Shared State Snapshot & Bootstrap ---

type StateSnapshot struct {
	Revision  uint64         `json:"revision"`
	Data      map[string]any `json:"data"`
	UpdatedAt time.Time      `json:"updated_at"`
}

type BootstrapInput struct {
	WantDataTickets bool `json:"want_data_tickets,omitempty"`
	// Lite omits heavyweight desktop-only fields (hosts, extension catalog,
	// plugins, and shared key-value state) for remote multi-host connections
	// and fast-resume reconnects that only consume server_status, agent_index,
	// terminals, and data_tickets.
	Lite bool `json:"lite,omitempty"`
}

type BootstrapOutput struct {
	ClientID     string                 `json:"client_id"`
	ServerStatus ServerStatus           `json:"server_status"`
	State        StateSnapshot          `json:"state"`
	Plugins      []PluginInfo           `json:"plugins,omitempty"`
	Extensions   []ExtensionStatusInfo  `json:"extensions,omitempty"`
	ExtCatalog   []OfficialCatalogEntry `json:"ext_catalog,omitempty"`
	AgentIndex   agentsvc.IndexSnapshot `json:"agent_index"`
	Terminals    []termsvc.SessionInfo  `json:"terminals,omitempty"`
	DataTickets  map[string]string      `json:"data_tickets,omitempty"`
	Hosts        []HostRecord           `json:"hosts,omitempty"`
}

// --- Introspection, Plugins & moejs Scripting Models ---

type MethodDoc struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Ordered     bool   `json:"ordered,omitempty"`
}

type PluginInfo struct {
	ID             string            `json:"id,omitempty"`
	Name           string            `json:"name"`
	Runtime        string            `json:"runtime"` // "go", "moejs", or "bundle"
	Version        string            `json:"version,omitempty"`
	Enabled        *bool             `json:"enabled,omitempty"`
	State          string            `json:"state,omitempty"`
	UpstreamAuthor string            `json:"upstream_author,omitempty"`
	Homepage       string            `json:"homepage,omitempty"`
	SourcePath     string            `json:"source_path,omitempty"`
	Description    string            `json:"description,omitempty"`
	Methods        map[string]string `json:"methods,omitempty"`
	Events         []string          `json:"events,omitempty"`
}

type ScriptSource struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

type ScriptDiagnostic struct {
	Severity string `json:"severity"` // "warning" or "error"
	Source   string `json:"source,omitempty"`
	Message  string `json:"message"`
	Key      string `json:"key,omitempty"`
	Action   string `json:"action,omitempty"`
}

type SetScriptInput struct {
	Scripts []ScriptSource `json:"scripts"`
}

type SetScriptOutput struct {
	Bindings    []string           `json:"bindings,omitempty"`
	Diagnostics []ScriptDiagnostic `json:"diagnostics,omitempty"`
}

type KeymapEntry struct {
	Key    string `json:"key"`
	Action string `json:"action"`
	Source string `json:"source"` // "builtin", "config", "client"
}

// --- Reverse RPC (`client.perform` -> `client_perform_requested` -> `client.reply`) ---

type ClientSummary struct {
	ClientID  string          `json:"client_id"`
	Connected bool            `json:"connected"`
	Info      *ClientSelfInfo `json:"info,omitempty"`
	Principal Principal       `json:"principal"`
}

type ClientPerformInput struct {
	ClientID string          `json:"client_id,omitempty"`
	Action   string          `json:"action"`
	Args     json.RawMessage `json:"args,omitempty"`
}

type ClientPerformEvent struct {
	RequestID string          `json:"request_id"`
	Action    string          `json:"action"`
	Args      json.RawMessage `json:"args,omitempty"`
	Requester ClientSummary   `json:"requester"`
}

type ClientReplyInput struct {
	RequestID string          `json:"request_id"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     string          `json:"error,omitempty"`
}

type StartResult struct {
	Started bool         `json:"started"`
	Adopted bool         `json:"adopted"`
	Status  ServerStatus `json:"status"`
}

type P2PProbeInput struct {
	Force bool `json:"force,omitempty"`
}
