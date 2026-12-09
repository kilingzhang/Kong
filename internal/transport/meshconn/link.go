package meshconn

import (
	"context"
	"errors"
	"net"
	"sync/atomic"

	"kong/internal/kongproto"
)

// A link is the only connection between two Kong endpoints. Everything
// between them travels on it: requests, live updates, files and screen video.
// There are three kinds:
//
//   - QUIC: every device-to-device pair, phone included. Its paths (direct,
//     tailnet, relay) are measured and chosen inside the connection.
//   - Local: an app or CLI and its own server; a stream is one Unix socket
//     connection, authenticated by peer credentials.
//   - SSH: a server reached by plain SSH; a stream is one SSH channel to the
//     remote server's socket.
//
// The session layer is written only against Link and Stream. Every request,
// subscription and bulk transfer opens its own independent, flow-controlled,
// cancellable stream. Liveness belongs to the link: the session layer keeps
// no heartbeat.

// Stream is one independent, flow-controlled stream on a link.
type Stream interface {
	net.Conn
	// CloseWrite finishes the sending half; the other side reads EOF.
	CloseWrite() error
	// Reset abandons the stream in both directions at once. The other side
	// sees an error, never a clean EOF, and treats it as a cancel.
	Reset() error
}

// LinkState is where a link is in its life.
type LinkState uint8

const (
	// LinkConnecting: the link is being dialed or redialed.
	LinkConnecting LinkState = iota + 1
	// LinkUp: the link carries streams.
	LinkUp
	// LinkRestarting: the other device announced a planned restart.
	LinkRestarting
	// LinkUpdateRequired: the other device speaks another protocol number.
	LinkUpdateRequired
	// LinkDown: no live path; redial runs on the reconnect schedule.
	LinkDown
)

func (s LinkState) String() string {
	switch s {
	case LinkConnecting:
		return "connecting"
	case LinkUp:
		return "up"
	case LinkRestarting:
		return "restarting"
	case LinkUpdateRequired:
		return "update_required"
	case LinkDown:
		return "down"
	}
	return "unknown"
}

// Link is the single connection between this endpoint and one other.
type Link interface {
	// OpenStream opens a new stream sent at the lane's priority.
	OpenStream(ctx context.Context, lane kongproto.Lane) (Stream, error)
	// AcceptStream waits for the next stream the other end opens.
	AcceptStream(ctx context.Context) (Stream, error)
	// SendDatagram sends one unreliable datagram (screen video and audio).
	SendDatagram(b []byte) error
	// ReadDatagram waits for the next datagram.
	ReadDatagram(ctx context.Context) ([]byte, error)
	// MaxDatagramSize is the largest datagram payload, or 0 without datagrams.
	MaxDatagramSize() int
	// State is where the link is in its life.
	State() LinkState
	// Peer names the other end: its device key, or "local".
	Peer() string
	// Kind is "quic", "local" or "ssh".
	Kind() string
	// Road names the road the link travels now. It takes a new value
	// whenever the link comes up or changes path, and keeps it while the
	// link stays on the same road. It is 0 while there is none, and always
	// for a link on the same machine.
	Road() uint64
	// Done is closed once the link can carry no more streams.
	Done() <-chan struct{}
	// Close tears the link down; open streams fail.
	Close() error
}

// roads numbers every road any link of this process takes, so two links, or
// the links of a replaced endpoint, never share a road number.
var roads atomic.Uint64

func nextRoad() uint64 { return roads.Add(1) }

var (
	// ErrLinkDown is returned when a stream is opened on a link that is gone.
	ErrLinkDown = errors.New("link down")
	// ErrNoDatagrams is returned by links that carry no datagrams.
	ErrNoDatagrams = errors.New("link carries no datagrams")
	// ErrNoAccept is returned by links whose other end never opens streams.
	ErrNoAccept = errors.New("link accepts no streams")
)

type laneKey struct{}

// WithLane returns ctx carrying the lane a stream opened under it uses.
func WithLane(ctx context.Context, lane kongproto.Lane) context.Context {
	return context.WithValue(ctx, laneKey{}, lane)
}

// LaneFrom returns the lane carried by ctx, or LaneNormal.
func LaneFrom(ctx context.Context) kongproto.Lane {
	if l, ok := ctx.Value(laneKey{}).(kongproto.Lane); ok && l != 0 {
		return l
	}
	return kongproto.LaneNormal
}
