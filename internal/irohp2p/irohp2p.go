// Package irohp2p embeds the Iroh (Rust) hybrid P2P QUIC transport via MyGo's
// native module bridge. Iroh provides Ed25519-authenticated end-to-end encrypted
// QUIC connections with instant relay connectivity, simultaneous UDP hole
// punching, automatic relay-to-direct path upgrade, and network handoff.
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
)

// EndpointConfig configures an Iroh hybrid P2P endpoint.
type EndpointConfig struct {
	// SecretKeyHex is an optional 32-byte Ed25519 secret key encoded as 64 hex chars.
	// When empty, an ephemeral keypair is generated.
	SecretKeyHex string
	// ALPN is the QUIC ALPN protocol identifier (e.g. "kong-p2p/1").
	ALPN string
	// RelayURL optionally adds one or more comma/whitespace-separated custom
	// iroh-relay HTTPS URLs. Unless DisableDefaultRelays is true, custom relays
	// are merged with default global relays so Iroh benchmarks all relays and
	// automatically picks the lowest-latency home relay (e.g. domestic in CN,
	// global overseas).
	RelayURL string
	// ProxyURL optionally routes relay/discovery HTTPS traffic through an explicit HTTP(S) proxy.
	ProxyURL string
	// DisableDefaultRelays disables n0 default relays (primarily for isolated local tests).
	DisableDefaultRelays bool
	// DisableDiscovery disables DNS/Pkarr discovery (primarily for isolated local tests).
	DisableDiscovery bool
	// ClearIPTransports removes direct UDP/IP transports. When true, every path
	// on this endpoint must traverse an Iroh relay, which is used for per-peer
	// relay-only P2P dials.
	ClearIPTransports bool
}

// EndpointInfo summarizes an active Iroh endpoint's identity and observed coordinates.
type EndpointInfo struct {
	EndpointID     string   // 64-char lowercase hex Ed25519 public key
	RelayURL       string   // active home relay URL, if connected
	RelayConnected bool     // true when connected to at least one home relay
	RelayError     string   // most recent home relay connection error, if any
	DirectAddrs    []string // observed UDP socket addresses (ip:port)
}

// PeerAddr identifies a remote Iroh peer plus optional direct/relay hints.
type PeerAddr struct {
	EndpointID  string
	RelayURL    string
	DirectAddrs []string
}

// ConnInfo reports the live path metadata of an established Iroh connection.
type ConnInfo struct {
	RemoteID     string
	PathKind     string // "direct", "relay", or "mixed"
	RTTMs        int64
	SelectedAddr string // selected UDP socket ip:port or relay URL
	RelayURL     string // attached Iroh relay URL on this connection
}

// ConnStats reports live transport counters and path telemetry for blackhole
// detection, congestion monitoring, and adaptive bitrate control.
type ConnStats struct {
	PathKind           string // "direct", "relay", or "p2p"
	RTTMs              int64
	SelectedAddr       string
	RelayURL           string
	SentPackets        uint64
	LostPackets        uint64
	SentBytes          uint64
	LostBytes          uint64
	UDPBytesTx         uint64
	UDPBytesRx         uint64
	CurrentMTU         int64
	BandwidthEstimate  uint64 // bits/sec from BBRv3 when available, else 0
	BlackHolesDetected uint64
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
	SendDatagram(data []byte) error
	// ReadDatagram waits for the next unreliable QUIC datagram on this connection.
	ReadDatagram(ctx context.Context) ([]byte, error)
	// MaxDatagramSize returns the current maximum datagram payload size in bytes, or 0 if unsupported.
	MaxDatagramSize() (int, error)
	Close() error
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
