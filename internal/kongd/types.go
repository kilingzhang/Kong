package kongd

import (
	"encoding/json"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/termsvc"
)

const TerminalDataSubprotocol = kongproto.TerminalDataSubprotocol

// Error codes re-exported from kongproto.
const (
	ErrCodeBadRequest        = kongproto.ErrCodeBadRequest
	ErrCodeNotFound          = kongproto.ErrCodeNotFound
	ErrCodeMethodNotFound    = kongproto.ErrCodeMethodNotFound
	ErrCodeConflict          = kongproto.ErrCodeConflict
	ErrCodeNotSupported      = kongproto.ErrCodeNotSupported
	ErrCodeRefused           = kongproto.ErrCodeRefused
	ErrCodeClientUnavailable = kongproto.ErrCodeClientUnavailable
	ErrCodeTooLarge          = kongproto.ErrCodeTooLarge
	ErrCodeRevisionTooLow    = kongproto.ErrCodeRevisionTooLow
	ErrCodeTimeout           = kongproto.ErrCodeTimeout
	ErrCodeInternal          = kongproto.ErrCodeInternal
)

type APIError = kongproto.APIError

func NewAPIError(code string, status int, msg string) *APIError {
	return kongproto.NewAPIError(code, status, msg)
}

type PrincipalTier = kongproto.PrincipalTier

const (
	PrincipalLocal    = kongproto.PrincipalLocal
	PrincipalExternal = kongproto.PrincipalExternal

	PrincipalKindLocal    = kongproto.PrincipalKindLocal
	PrincipalKindExternal = kongproto.PrincipalKindExternal
)

const (
	AdmissionPeerCredentials = kongproto.AdmissionPeerCredentials
	AdmissionTailscale       = kongproto.AdmissionTailscale
	AdmissionPairedBearer    = kongproto.AdmissionPairedBearer
	AdmissionAnonymous       = kongproto.AdmissionAnonymous
)

type Principal = kongproto.Principal
type ListenerInfo = kongproto.ListenerInfo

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
	ScreenViewers int               `json:"screen_viewers"`
	ControlLeases int               `json:"control_leases"`
	Capabilities  *NodeCapabilities `json:"capabilities,omitempty"`
	NodeCard      *NodeCard         `json:"node_card,omitempty"`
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

// --- Control Connection Wire Protocol (`kong.control.v1`, re-exported from kongproto) ---

type ClientSelfInfo = kongproto.ClientSelfInfo
type HelloMessage = kongproto.HelloMessage
type ConnectionLimits = kongproto.ConnectionLimits
type WelcomeClient = kongproto.WelcomeClient
type WelcomeMessage = kongproto.WelcomeMessage
type RequestMessage = kongproto.RequestMessage
type ResponseMessage = kongproto.ResponseMessage
type ControlEvent = kongproto.ControlEvent
type EventMessage = kongproto.EventMessage
type ChunkMessage = kongproto.ChunkMessage

// --- Shared State Snapshot & Bootstrap ---

type StateSnapshot struct {
	Revision  uint64         `json:"revision"`
	Data      map[string]any `json:"data"`
	UpdatedAt time.Time      `json:"updated_at"`
}

// AgentIndexListInput configures agent.index.list payload projection.
type AgentIndexListInput struct {
	OmitArchived bool `json:"omit_archived,omitempty"`
}

// PeerIndexCursor identifies a client's cached AgentIndex watermark for one
// mesh peer so server.bootstrap can skip unchanged peer indexes or return only
// incremental deltas.
type PeerIndexCursor struct {
	InstanceID string `json:"instance_id,omitempty"`
	Revision   uint64 `json:"revision,omitempty"`
}

type BootstrapInput struct {
	WantDataTickets bool `json:"want_data_tickets,omitempty"`
	// Lite omits heavyweight desktop-only fields (hosts, extension catalog,
	// plugins, and shared key-value state) for remote multi-host connections
	// and fast-resume reconnects that only consume server_status, agent_index,
	// terminals, and data_tickets.
	Lite bool `json:"lite,omitempty"`
	// PeerOnly omits transitive mesh_nodes and desktop-only directory fields
	// when one kongd server bootstraps a direct peer connection, preventing
	// N-way agent_index amplification across the mesh.
	PeerOnly bool `json:"peer_only,omitempty"`
	// OmitArchived omits ArchivedSessions from AgentIndex (and peer MeshNodes)
	// so clients can fetch archived sessions on demand when the archive view opens.
	OmitArchived bool `json:"omit_archived,omitempty"`
	// KnownIndexRevision and KnownInstanceID let reconnecting clients and peers
	// skip re-transferring AgentIndex (or receive incremental AgentIndexDeltas)
	// when the server's process instance matches.
	KnownIndexRevision uint64 `json:"known_index_revision,omitempty"`
	KnownInstanceID    string `json:"known_instance_id,omitempty"`
	// KnownPeerRevisions maps peer node IDs (or HostIDs) to the client's cached
	// (InstanceID, Revision) so server.bootstrap skips unchanged peer indexes or
	// sends incremental AgentIndexDeltas inside MeshNodes.
	KnownPeerRevisions map[string]PeerIndexCursor `json:"known_peer_revisions,omitempty"`
}

type BootstrapOutput struct {
	ClientID            string                            `json:"client_id"`
	ServerStatus        ServerStatus                      `json:"server_status"`
	State               StateSnapshot                     `json:"state"`
	Plugins             []PluginInfo                      `json:"plugins,omitempty"`
	Extensions          []ExtensionStatusInfo             `json:"extensions,omitempty"`
	ExtCatalog          []OfficialCatalogEntry            `json:"ext_catalog,omitempty"`
	AgentIndex          agentsvc.IndexSnapshot            `json:"agent_index"`
	AgentIndexUnchanged bool                              `json:"agent_index_unchanged,omitempty"`
	AgentIndexDeltas    []agentsvc.IndexDelta             `json:"agent_index_deltas,omitempty"`
	Terminals           []termsvc.SessionInfo             `json:"terminals,omitempty"`
	DataTickets         map[string]string                 `json:"data_tickets,omitempty"`
	Hosts               []HostRecord                      `json:"hosts,omitempty"`
	MeshProfile         *MeshProfile                      `json:"mesh_profile,omitempty"`
	NodeConfig          *NodeConfig                       `json:"node_config,omitempty"`
	WorkspaceLayout     *WorkspaceLayoutDocument          `json:"workspace_layout,omitempty"`
	Drafts              map[string]agentsvc.ComposerDraft `json:"drafts,omitempty"`
	MeshNodes           []MeshNodeSummary                 `json:"mesh_nodes,omitempty"`
}

// --- Introspection & Extension Models ---

type MethodDoc struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Ordered     bool   `json:"ordered,omitempty"`
}

type PluginInfo struct {
	ID             string            `json:"id,omitempty"`
	Name           string            `json:"name"`
	Runtime        string            `json:"runtime"` // "go" or "bundle"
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
