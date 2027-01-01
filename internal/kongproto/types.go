package kongproto

import (
	"encoding/json"
	"fmt"
	"time"
)

type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status"`
	// RetryAfterMs tells an overloaded caller when to try again.
	RetryAfterMs int64 `json:"retry_after_ms,omitempty"`
	// Paused marks an overloaded error of a caller that stopped calling a
	// device which left several calls unanswered.
	Paused bool `json:"paused,omitempty"`
	// Device, Road and RoadMs belong to a transport error: the device that
	// did not answer, and the path its link took then ("lan", "direct",
	// "tailnet", "relay", "ssh") with that path's delay. The client whose
	// hop failed fills them, and a forwarder passes them on. The error of a
	// chat that is on another computer, or needs one, names it in Device.
	Device string `json:"device,omitempty"`
	Road   string `json:"road,omitempty"`
	RoadMs int64  `json:"road_ms,omitempty"`
	// Removed is the caller's own removed entry when a device turns away
	// one it removed, so a device that was off when it was removed learns
	// of it the next time it dials (docs/specs/devices.md 2.4).
	Removed *DeviceEntry `json:"removed,omitempty"`
}

// Error is a transport error's sentence, else the code, status and message.
func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	if IsTransportErrorCode(e.Code) {
		return TransportText(e)
	}
	return e.Detail()
}

// Detail is the error's code, status and message, for logs and diagnostics.
func (e *APIError) Detail() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("%s (%d): %s", e.Code, e.Status, e.Message)
}

// Text is what people read of the error: a transport error's sentence,
// else the message the handler gave.
func (e *APIError) Text() string {
	if e == nil {
		return ""
	}
	if IsTransportErrorCode(e.Code) || e.Message == "" {
		return e.Error()
	}
	return e.Message
}

func NewAPIError(code string, status int, msg string) *APIError {
	return &APIError{Code: code, Message: msg, Status: status}
}

// Principal describes how the server authenticated a caller on a transport.
type Principal struct {
	Kind          string `json:"kind"` // "peer", "local", "external", "anonymous", "internal"
	Admission     string `json:"admission,omitempty"`
	Transport     string `json:"transport"`      // "unix", "lan", "tsnet", "tailnet", "tailnet-serve", "p2p", "relay", "tcp", "internal"
	Path          string `json:"path,omitempty"` // "unix", "lan", "tailscale", "tailnet", "tailnet-serve", "p2p", "relay", "tcp", "internal"
	Display       string `json:"display"`
	RemoteAddr    string `json:"remote_addr,omitempty"`
	UID           *int   `json:"uid,omitempty"`
	GID           *int   `json:"gid,omitempty"`
	PID           *int   `json:"pid,omitempty"`
	TailnetLogin  string `json:"tailnet_login,omitempty"`
	TailnetUserID int64  `json:"tailnet_user_id,omitempty"`
	TailnetNode   string `json:"tailnet_node,omitempty"`
	// DeviceKey is the device key of the caller when it is another device:
	// the key its link verified, or the key of the device that forwarded the
	// request. See docs/specs/devices.md.
	DeviceKey string `json:"device_key,omitempty"`
}

// ListenerInfo describes an active server endpoint and its admission rule.
type ListenerInfo struct {
	Endpoint  string   `json:"endpoint"`
	Addresses []string `json:"addresses,omitempty"`
	Transport string   `json:"transport"`
	Admission string   `json:"admission,omitempty"`
	Primary   bool     `json:"primary,omitempty"`
}

// --- Session wire types (see session_wire.go) ---

type ClientSelfInfo struct {
	RemoteControl bool     `json:"remote_control,omitempty"`
	Kind          string   `json:"kind,omitempty"`     // "app", "browser", "cli", "agent", "other"
	Platform      string   `json:"platform,omitempty"` // "macos", "linux", "windows", "web", "ios", "android"
	Name          string   `json:"name,omitempty"`
	Version       string   `json:"version,omitempty"`
	Label         string   `json:"label,omitempty"`
	Actions       []string `json:"actions,omitempty"`
	AppInstanceID string   `json:"app_instance_id,omitempty"`
}

type ControlEvent struct {
	Type    string          `json:"type"`
	NodeID  string          `json:"node_id,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type EventMessage struct {
	Type    string       `json:"type"` // "event"
	Seq     uint64       `json:"seq"`
	Payload ControlEvent `json:"payload"`
}

type ConfigSummary struct {
	Generation   uint64 `json:"generation"`
	ScriptEngine string `json:"script_engine"` // "moejs"
}

type ServerStatus struct {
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
	// FoldersInUse counts the sessions whose agent works right now in a folder
	// mounted from another computer. Replacing Kong.app on a Mac takes those
	// folders away for a moment, so an install by hand waits for zero.
	FoldersInUse int `json:"folders_in_use"`
	// ScreenViewers counts live remote screen subscriptions and ControlLeases
	// counts held desktop control leases. Both keep the server from restarting
	// mid-share without an explicit confirmation.
	ScreenViewers int               `json:"screen_viewers"`
	ControlLeases int               `json:"control_leases"`
	Capabilities  *NodeCapabilities `json:"capabilities,omitempty"`
	NodeCard      *NodeCard         `json:"node_card,omitempty"`
	Proxy         *ProxyStatus      `json:"proxy,omitempty"`
	// Features lists what this server build and host can do; the events
	// welcome carries the same list.
	Features []string `json:"features,omitempty"`
}

type StateSnapshot struct {
	Revision  uint64         `json:"revision"`
	Data      map[string]any `json:"data"`
	UpdatedAt time.Time      `json:"updated_at"`
}

// AgentIndexListInput configures agent.index.list.
type AgentIndexListInput struct {
	OmitArchived bool `json:"omit_archived,omitempty"`
	// Known is what the caller has of the index; the reply then only has
	// what is newer.
	Known PeerIndexCursor `json:"known,omitzero"`
}

// AgentArchivedListInput configures agent.index.archived.list. Without an owner
// it lists the whole archive.
type AgentArchivedListInput struct {
	// OwnerKind and OwnerID name what the chats belong to: a "session", a
	// "schedule" or a "bot" with its ID.
	OwnerKind string `json:"owner_kind,omitempty"`
	OwnerID   string `json:"owner_id,omitempty"`
	// OwnerDevice is the computer of a session that is not on this one.
	OwnerDevice string `json:"owner_device,omitempty"`
	// Limit is how many come back, those archived last first. Total counts all.
	Limit int `json:"limit,omitempty"`
}

// PeerIndexCursor is how much of an agent index a client has: the newest
// revision, and the server process it comes from.
type PeerIndexCursor struct {
	InstanceID string `json:"instance_id,omitempty"`
	Revision   uint64 `json:"revision,omitempty"`
}

type MethodDoc struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Ordered     bool   `json:"ordered,omitempty"`
}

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

// RuntimeRecord is written atomically while a server instance is alive.
type RuntimeRecord struct {
	Endpoint   string `json:"endpoint"`
	PID        int    `json:"pid"`
	InstanceID string `json:"instance_id"`
	Version    string `json:"version"`
	StartedAt  string `json:"started_at"`
}

// CustomIrohRelay describes a user-owned self-hosted iroh-relay node.
// It is personal configuration (never official infrastructure) and can be
// toggled on/off individually, labeled with a friendly name, and synced
// privately across the user's own devices via iCloud.
type CustomIrohRelay struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	URL     string `json:"url"`
	Token   string `json:"token,omitempty"`
	Enabled bool   `json:"enabled"`
}
