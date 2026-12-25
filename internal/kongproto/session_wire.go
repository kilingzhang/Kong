package kongproto

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

// Session protocol: every request is one HTTP/1.1 exchange on its own stream
// (a link stream or a local socket connection), and a client's events arrive
// on one long-lived events stream that resumes from its cursor.
//
// A request is `POST /api/rpc/<method>` with the params as its JSON body. The
// reply is 200 with the result as JSON, or an error status with an APIError.
// Closing the stream cancels the request on every hop.
const (
	RPCPathPrefix = "/api/rpc/"
	EventsPath    = "/api/events"

	// MaxRequestBytes bounds the params of one request.
	MaxRequestBytes = 16 << 20
	// MaxUploadTotalBytes is the largest attachment, which leaves room for
	// videos taken with a phone.
	MaxUploadTotalBytes = 128 << 20
)

// ErrOutdatedServer reports a server on this machine from before this
// protocol (Kong 0.2.58 and older). It still answers /api/status, which
// carries its build and running turns, but has no events stream and takes no
// request, so the only way to replace it is to end its process.
var ErrOutdatedServer = errors.New("the Kong Server running on this computer is an older version and must restart to update")

// Request headers.
const (
	// HeaderBudgetMs is the time left until the reply must start, in
	// milliseconds. It shrinks at every hop; the handler's context ends with it.
	HeaderBudgetMs = "Kong-Budget-Ms"
	// HeaderLane names the lane the request travels in.
	HeaderLane = "Kong-Lane"
	// HeaderClient names the calling client, whose events stream receives
	// what the request subscribes to.
	HeaderClient = "Kong-Client"
	// HeaderNode names the mesh node the request is for; empty is the server
	// that receives it.
	HeaderNode = "Kong-Node"
	// HeaderForwarded marks a request a server forwarded for one of its
	// clients. A forwarded request runs as an external caller and is never
	// forwarded again.
	HeaderForwarded = "Kong-Forwarded"
	// HeaderOmitIndex leaves the agent index out of the reply to a request
	// that changes it. Every forwarded request carries it: the changes reach
	// the forwarding server's clients as events.
	HeaderOmitIndex = "Kong-Omit-Index"
)

// HeaderHandlerMs is a reply header: how long the handler of the device that
// answered ran, in milliseconds. Forwarders pass it on unchanged, so the
// caller can tell the other device's time from the network's.
const HeaderHandlerMs = "Kong-Handler-Ms"

// Transport error codes. These are the only errors the session layer itself
// produces; everything else comes from the handler.
const (
	ErrCodeDeadlineExceeded  = "deadline_exceeded"
	ErrCodeStalled           = "stalled"
	ErrCodeCancelled         = "cancelled"
	ErrCodeLinkLost          = "link_lost"
	ErrCodeRestarting        = "restarting"
	ErrCodeOverloaded        = "overloaded"
	ErrCodeUnsupportedByPeer = "unsupported_by_peer"
	ErrCodeUpdateRequired    = "update_required"
)

// IsTransportErrorCode reports whether code is one of the transport errors.
func IsTransportErrorCode(code string) bool {
	switch code {
	case ErrCodeDeadlineExceeded, ErrCodeStalled, ErrCodeCancelled, ErrCodeLinkLost, ErrCodeRestarting,
		ErrCodeOverloaded, ErrCodeUnsupportedByPeer, ErrCodeUpdateRequired:
		return true
	}
	return false
}

// OutcomeUnknown reports whether err leaves open if the other side did what it
// was asked: the request may have arrived, and only the answer is missing.
func OutcomeUnknown(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	apiErr, ok := AsAPIError(err)
	if !ok {
		return false
	}
	switch apiErr.Code {
	case ErrCodeStalled, ErrCodeCancelled, ErrCodeLinkLost, ErrCodeRestarting:
		return true
	}
	return false
}

// ErrDeadlineExceeded is the APIError a caller gets when no reply started
// within the request's budget.
func ErrDeadlineExceeded(msg string) *APIError {
	return &APIError{Code: ErrCodeDeadlineExceeded, Status: http.StatusGatewayTimeout, Message: msg}
}

// ErrStalled is the APIError a caller gets when a reply that had started
// stopped arriving for ReplyStallTimeout.
func ErrStalled(msg string) *APIError {
	return &APIError{Code: ErrCodeStalled, Status: http.StatusGatewayTimeout, Message: msg}
}

// ErrLinkLost is the APIError a caller gets when the stream to the other
// device broke before the reply.
func ErrLinkLost(msg string) *APIError {
	return &APIError{Code: ErrCodeLinkLost, Status: http.StatusBadGateway, Message: msg}
}

// EventsOpen is the body of `POST /api/events`, which opens (or reopens) the
// events stream of a client. The reply streams one JSON value per line:
// an EventsWelcome first, then EventMessage frames with increasing seq, and an
// EventsReset whenever events had to be dropped.
type EventsOpen struct {
	// ClientID is chosen by the client and kept for its whole life.
	ClientID string `json:"client_id"`
	// Cursor is the seq of the last event the client received; 0 on first
	// open.
	Cursor uint64 `json:"cursor,omitempty"`
	// Epoch is the welcome epoch the cursor belongs to.
	Epoch    string          `json:"epoch,omitempty"`
	Info     *ClientSelfInfo `json:"info,omitempty"`
	Features []string        `json:"features,omitempty"`
	// Bootstrap is the `server.bootstrap` request of a client that wants the
	// server's state with its events. It goes with every open, because only
	// the server knows whether the stream resumes; when it does not, the
	// reply follows the welcome as an EventsBootstrap.
	Bootstrap json.RawMessage `json:"bootstrap,omitempty"`
}

// EventsWelcome is the first frame of an events stream.
type EventsWelcome struct {
	Type     string `json:"type"` // "welcome"
	ClientID string `json:"client_id"`
	// Epoch changes whenever the server lost the client's state (a restart,
	// or the client was away longer than its grace period). A client whose
	// epoch changed must fetch its state again.
	Epoch string `json:"epoch"`
	// Resumed is true when every event after the cursor follows; false means
	// events were lost and the client must fetch its state again.
	Resumed bool `json:"resumed"`
	// Seq is the seq the stream continues after: the cursor when resumed,
	// otherwise the newest seq the server had. The client takes it as its
	// cursor.
	Seq uint64 `json:"seq"`
	// Bootstrap is true when an EventsBootstrap comes next.
	Bootstrap  bool     `json:"bootstrap,omitempty"`
	InstanceID string   `json:"instance_id,omitempty"`
	Features   []string `json:"features,omitempty"`
	// Hello states the server's build and the methods it serves. A client
	// fails a call to any other method itself, without sending it.
	Hello *Hello `json:"hello,omitempty"`
}

// EventsBootstrap brings a client that has no state, or lost events, the
// server's state: the reply to the `server.bootstrap` request its open
// carried. Asked for this way it costs no round trip of its own, and the
// client has it before every event that follows.
type EventsBootstrap struct {
	Type  string          `json:"type"` // "bootstrap"
	Reply json.RawMessage `json:"reply"`
}

// EventsReset is sent in place of events that had to be dropped for a client
// that did not keep up. The client must fetch its state again.
type EventsReset struct {
	Type string `json:"type"` // "reset"
}

// Frame types on an events stream.
const (
	EventsFrameWelcome   = "welcome"
	EventsFrameBootstrap = "bootstrap"
	EventsFrameEvent     = "event"
	EventsFrameReset     = "reset"
)

// Is lets errors.Is match a deadline or cancel the session layer reported
// against the context errors callers already check for.
func (e *APIError) Is(target error) bool {
	if e == nil {
		return false
	}
	switch target {
	case context.DeadlineExceeded:
		return e.Code == ErrCodeDeadlineExceeded
	case context.Canceled:
		return e.Code == ErrCodeCancelled
	}
	return false
}

// AsAPIError returns err as an APIError when it is one.
func AsAPIError(err error) (*APIError, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr != nil {
		return apiErr, true
	}
	return nil, false
}

// IsLinkLost reports whether err is a request that failed because its link
// or stream went away.
func IsLinkLost(err error) bool {
	apiErr, ok := AsAPIError(err)
	return ok && apiErr.Code == ErrCodeLinkLost
}

// Media from another device reaches an app on a computer through its
// server's link to that device. The app opens one datagram channel on its
// local link: `POST /api/link/datagrams` upgraded to LinkDatagramsProtocol,
// then datagrams both ways, each a 2-byte big-endian length and the bytes.
// The server passes the datagrams of each media session (by its tag) between
// the channel and the link the session's host stream went out on.
const (
	LinkDatagramsPath     = "/api/link/datagrams"
	LinkDatagramsProtocol = "kong-datagrams"
)

// EventMeshLinkChanged reports the server's link to another device: when it
// comes up or goes down, switches path, or its delay or loss moves.
const EventMeshLinkChanged = "mesh_link_changed"

// MeshLinkStatus is the server's link to one device, the payload of
// EventMeshLinkChanged.
type MeshLinkStatus struct {
	NodeID    string `json:"node_id,omitempty"`
	DeviceKey string `json:"device_key"`
	// State is "connecting", "up", "restarting", "update_required" or "down".
	State string `json:"state"`
	// Path is "lan", "direct", "tailnet" or "relay" while the link is up.
	Path         string `json:"path,omitempty"`
	RTTMs        int64  `json:"rtt_ms,omitempty"`
	LossPermille int64  `json:"loss_permille,omitempty"`
}

// MeshNodeStatus is the reply of mesh.link.status: the server's link to the
// device, and while the device is there how it introduced itself. An app that
// is about to use the device knows it from this without asking over the link.
type MeshNodeStatus struct {
	MeshLinkStatus
	Hello    *Hello   `json:"hello,omitempty"`
	Features []string `json:"features,omitempty"`
}

// MeshLinkStatusInput names the device of mesh.link.status.
type MeshLinkStatusInput struct {
	NodeID string `json:"node_id"`
}
