// Package irohp2p embeds the Iroh (Rust) QUIC transport via MyGo's native
// module bridge. It carries the one link between two devices: an
// Ed25519-authenticated, end-to-end encrypted QUIC connection whose paths
// (direct, tailnet, relay) are measured and chosen inside the connection.
package irohp2p

import (
	"context"

	"github.com/egoist/mygo/native"
)

var (
	// ErrEOF indicates the remote peer cleanly finished the stream.
	ErrEOF = native.NewError("eof")
	// ErrTimeout indicates a stream read or write deadline expired.
	ErrTimeout = native.NewError("timeout")
	// ErrWoken indicates a blocked read or write was woken due to a deadline change.
	ErrWoken = native.NewError("woken")
	// ErrReplaced indicates the other device closed the connection because it
	// keeps another one between the two devices.
	ErrReplaced = native.NewError("replaced")
)

// EndpointConfig configures an Iroh hybrid P2P endpoint.
type EndpointConfig struct {
	// SecretKeyHex is an optional 32-byte Ed25519 secret key encoded as 64 hex chars.
	// When empty, an ephemeral keypair is generated.
	SecretKeyHex string
	// ALPN is the QUIC ALPN protocol identifier (e.g. "kong-p2p/1").
	ALPN string
	// RelayURL lists the owner's relays, comma/whitespace-separated iroh-relay
	// HTTPS URLs. The endpoint holds every one of them: it stays connected to
	// each, so other devices can reach it through any of them. Unless
	// DisableDefaultRelays is true they are merged with the default global
	// relays, and the nearest relay overall is held as well.
	RelayURL string
	// ProxyURL optionally routes relay/discovery HTTPS traffic through an explicit HTTP(S) proxy.
	ProxyURL string
	// DisableDefaultRelays disables n0 default relays (primarily for isolated local tests).
	DisableDefaultRelays bool
	// DisableDiscovery disables DNS/Pkarr discovery (primarily for isolated local tests).
	DisableDiscovery bool
	// PinPhysical keeps one direct socket on each physical interface, pinned
	// to it, so the link never enters a VPN, a proxy's TUN, or the Tailscale
	// interface by accident, and reaches devices on every network the
	// computer is on. It is off only in tests that connect over loopback.
	PinPhysical bool
}

// TailnetConfig says how the tailnet path reaches the Tailscale network.
// All empty turns the tailnet path off.
type TailnetConfig struct {
	// Bind is this device's tailnet address ("ip:port") to bind a socket to,
	// when the system's Tailscale is used.
	Bind string
	// Gateway is the loopback address ("ip:port") of the embedded Tailscale
	// node's packet gateway, when Kong's own node is used.
	Gateway string
	// Addr is this device's tailnet address ("ip:port") that peers send to,
	// with Gateway.
	Addr string
}

// TailnetInfo reports the tailnet path's local side.
type TailnetInfo struct {
	// Addr is this device's tailnet address that peers send to.
	Addr string
	// LocalSocket is the loopback address this side sends from in gateway
	// mode; the gateway accepts packets only from it.
	LocalSocket string
}

// PathInfo describes one path of a connection.
type PathInfo struct {
	Kind         string // "direct", "tailnet", or "relay"
	Addr         string // remote socket address, tailnet address, or relay URL
	RTTMs        int64
	LossPermille int64 // packets lost per thousand over the last 10 s
	Selected     bool  // carries the traffic
	Alive        bool  // received a packet within the last 3 s
}

// EndpointInfo summarizes an active Iroh endpoint's identity and observed coordinates.
type EndpointInfo struct {
	EndpointID string // 64-char lowercase hex Ed25519 public key
	// Relays are the relays the endpoint holds: the home relay, the nearest
	// overall, first, then each of the owner's relays.
	Relays      []RelayInfo
	DirectAddrs []string // observed UDP socket addresses (ip:port)
}

// RelayInfo is one relay an endpoint holds.
type RelayInfo struct {
	URL       string
	Connected bool
	LatencyMs int64  // round trip the last network check measured; 0 before one
	Error     string // the last connection error while not connected
}

// PeerAddr identifies a remote device plus its known roads.
type PeerAddr struct {
	EndpointID string
	// Relays are the URLs of the relays the device holds; the link opens a
	// path through each.
	Relays       []string
	DirectAddrs  []string
	TailnetAddrs []string // tailnet socket addresses ("ip:port")
}

// ConnInfo reports the live path metadata of an established Iroh connection.
type ConnInfo struct {
	RemoteID     string
	PathKind     string // kind of the selected path: "direct", "tailnet", or "relay"
	RTTMs        int64
	SelectedAddr string // selected UDP socket ip:port, tailnet address, or relay URL
	Paths        []PathInfo
	// The selector's last change of path for this device: why, and what the
	// path left and the path taken measured when it decided. MoveReason is
	// empty before the first, else "first", "dead", "lan", "screen", "cheaper"
	// or "worse".
	MoveReason           string
	MoveAgoMs            int64 // milliseconds since the move
	MoveFromKind         string
	MoveFromAddr         string
	MoveFromRTTMs        int64
	MoveFromLossPermille int64
	MoveToKind           string
	MoveToAddr           string
	MoveToRTTMs          int64
	MoveToLossPermille   int64
	// MoveHoldMs is how long a cheaper path had to stay cheaper before the
	// move (zero for a move that is not held).
	MoveHoldMs int64
}

// ConnStats reports live transport counters and path telemetry for blackhole
// detection, congestion monitoring, and adaptive bitrate control.
type ConnStats struct {
	PathKind           string // kind of the selected path: "direct", "tailnet", or "relay"
	RTTMs              int64
	SelectedAddr       string
	SentPackets        uint64
	LostPackets        uint64
	SentBytes          uint64
	LostBytes          uint64
	UDPBytesTx         uint64
	UDPBytesRx         uint64
	CurrentMTU         int64
	BlackHolesDetected uint64
	// What the selected path carries now, for media that sets its own rate:
	// the congestion control's estimate of the path's rate in bit/s and the
	// bytes it lets be in flight, the last round trip before smoothing, and
	// the bytes of datagrams handed to the link that it has not sent yet.
	BandwidthBps         uint64
	WindowBytes          uint64
	RTTSampleUs          int64
	DatagramBacklogBytes int64
}

// Endpoint manages a single Iroh hybrid P2P QUIC endpoint.
//
//mygo:native
type Endpoint interface {
	Start(ctx context.Context, cfg EndpointConfig) (EndpointInfo, error)
	Info() (EndpointInfo, error)
	WaitOnline(ctx context.Context) (EndpointInfo, error)
	Accept(ctx context.Context) (Conn, error)
	Connect(ctx context.Context, peer PeerAddr, alpn string) (Conn, error)
	// AddPeerAddr injects newly discovered direct/relay coordinates into the
	// endpoint's in-memory lookup so live or subsequent connections can upgrade
	// to direct UDP without tearing down existing sessions.
	AddPeerAddr(peer PeerAddr) error
	// SetTailnet switches how the tailnet path reaches the Tailscale network.
	SetTailnet(ctx context.Context, cfg TailnetConfig) (TailnetInfo, error)
	NetworkChanged() error
	Close() error
}

// Conn is an authenticated, multiplexed end-to-end encrypted Iroh QUIC connection.
type Conn interface {
	Info() (ConnInfo, error)
	Stats() (ConnStats, error)
	OpenStream(ctx context.Context) (BiStream, error)
	AcceptStream(ctx context.Context) (BiStream, error)
	// SendDatagram sends one unreliable, unordered QUIC datagram (RFC 9221) with zero head-of-line blocking.
	// One that begins with a zero byte is taken for one of FillRoad's and never read.
	SendDatagram(data []byte) error
	// ReadDatagram waits for the next unreliable QUIC datagram on this connection.
	ReadDatagram(ctx context.Context) ([]byte, error)
	// MaxDatagramSize returns the current maximum datagram payload size in bytes, or 0 if unsupported.
	MaxDatagramSize() (int, error)
	// FillRoad keeps the road that carries the connection busy for ms
	// milliseconds, with datagrams of nothing while there is too little else to
	// send, so that bps leave in all and BandwidthBps shows what the road
	// carries. A few milliseconds' worth of them wait here at most, and the
	// other device drops them. Zero ends it.
	FillRoad(ms, bps int64) error
	// CarryScreen has the connection take a road that carries bps bit/s for the
	// next 10 s, if there is one. The pictures of a screen go as datagrams, and
	// those take the road that carries the connection, the one answered soonest
	// and often a thin one. carries is what that road turned out to carry when
	// that is less, else zero.
	CarryScreen(bps, carries int64) error
	// CloseReplaced closes the connection and tells the other device that
	// another connection between the two takes its place: its stream opens
	// and accepts end with ErrReplaced.
	CloseReplaced() error
	Close() error
}

// FaultRule changes what one road delivers. For the in-process mesh test
// only; production never sets one.
type FaultRule struct {
	Road         string // "direct" or "tailnet"
	IP           string // destination IP the rule applies to; "" for every IP
	Port         int    // destination port the rule applies to; 0 for every port
	LossPermille int    // packets dropped per thousand, spread evenly
	LossBurst    int    // drop them at random in runs of this mean length instead; 0 for evenly
	Blocked      bool   // drop every packet
	DelayMs      int64  // added one-way delay
	JitterMs     int64  // up to this much more delay per packet, at random; packets keep their order
	RateKbps     int64  // bottleneck rate in kbit/s, each destination with its own queue; 0 for none
	QueueMs      int64  // longest wait in the bottleneck queue before a packet is dropped; 0 for no limit
	// RepliesOnly passes a packet only on a flow its destination opened,
	// after the destination sent to the sender, as a Tailscale node does with
	// a packet its ACL refuses. Tailnet road only.
	RepliesOnly bool
}

// Faults injects loss, blocking and delay into the roads of every endpoint
// in this process, for the mesh test.
//
//mygo:native
type Faults interface {
	// Set replaces every rule; an empty list removes fault injection.
	Set(rules []FaultRule) error
}

// BiStream is a bidirectional QUIC stream multiplexed over an Iroh Conn.
type BiStream interface {
	Read(maxBytes int, timeoutMs int64) ([]byte, error)
	Write(data []byte, timeoutMs int64) (int, error)
	WakeRead()
	WakeWrite()
	// SetPriority sets the QUIC send stream priority (higher values are sent first).
	SetPriority(priority int) error
	// Reset abruptly terminates the send half with a QUIC RESET_STREAM error code.
	Reset(code uint32) error
	// StopSending asks the peer to stop transmitting on the receive half (QUIC STOP_SENDING).
	StopSending(code uint32) error
	CloseWrite() error
	Close() error
}
