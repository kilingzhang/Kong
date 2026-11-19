package p2p

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

// ALPN identifies Kong's QUIC P2P transport protocol during TLS 1.3 handshake.
const ALPN = "kong-p2p/1"

// NATType classifies observed UDP NAT mapping behavior from multi-STUN probes.
type NATType string

const (
	NATUnknown   NATType = "unknown"
	NATPublic    NATType = "public"
	NATCone      NATType = "cone"
	NATSymmetric NATType = "symmetric"
)

// Candidate is a reachable or punchable UDP address advertised during P2P rendezvous.
type Candidate struct {
	Kind     string `json:"kind"` // "ipv6", "upnp", "srflx", "lan", "relay"
	Addr     string `json:"addr"` // host:port
	Priority int    `json:"priority"`
}

// ProbeResult summarizes a host's on-demand P2P network probe.
type ProbeResult struct {
	NATType         NATType     `json:"nat_type"`
	PublicAddr      string      `json:"public_addr,omitempty"`
	UPnPAddr        string      `json:"upnp_addr,omitempty"`
	IPv6Addrs       []string    `json:"ipv6_addrs,omitempty"`
	PublicEndpoints []string    `json:"public_endpoints,omitempty"` // static quic:// endpoints (IPv6 / UPnP / public IPv4)
	Candidates      []Candidate `json:"candidates,omitempty"`
	ProbedAt        time.Time   `json:"probed_at"`
}

// PunchOffer is sent by a dialer over iCloud KVS to initiate simultaneous UDP hole punching.
type PunchOffer struct {
	SessionID    string      `json:"session_id"`
	FromHostID   string      `json:"from_host_id"`
	TargetHostID string      `json:"target_host_id"`
	NATType      NATType     `json:"nat_type"`
	Candidates   []Candidate `json:"candidates"`
	SentAtUnix   int64       `json:"sent_at_unix"`
	HMAC         string      `json:"hmac"`
}

// PunchAnswer is sent back by the target server over iCloud KVS after launching outbound punch packets.
type PunchAnswer struct {
	SessionID  string      `json:"session_id"`
	FromHostID string      `json:"from_host_id"`
	NATType    NATType     `json:"nat_type"`
	Candidates []Candidate `json:"candidates"`
	SentAtUnix int64       `json:"sent_at_unix"`
	HMAC       string      `json:"hmac"`
}

// DerivePunchKey derives a 32-byte domain-separated HMAC key from a host's pairing bearer token.
func DerivePunchKey(bearerToken string) []byte {
	sum := sha256.Sum256([]byte("kong-p2p-punch-v1:" + strings.TrimSpace(bearerToken)))
	return sum[:]
}

// SessionIDBytes converts an arbitrary session ID string into a fixed 16-byte wire identifier.
func SessionIDBytes(sessionID string) [16]byte {
	var out [16]byte
	if b, err := hex.DecodeString(strings.TrimSpace(sessionID)); err == nil && len(b) == 16 {
		copy(out[:], b)
		return out
	}
	sum := sha256.Sum256([]byte(sessionID))
	copy(out[:], sum[:16])
	return out
}

// StreamConn wraps a bidirectional *quic.Stream as a standard net.Conn suitable for
// Kong's HTTP/1.1 + WebSocket control, terminal, and file transports.
type StreamConn struct {
	stream     *quic.Stream
	localAddr  net.Addr
	remoteAddr net.Addr

	closeOnce sync.Once
}

// NewStreamConn adapts a *quic.Stream and its parent connection's addresses into a net.Conn.
func NewStreamConn(stream *quic.Stream, localAddr, remoteAddr net.Addr) *StreamConn {
	return &StreamConn{
		stream:     stream,
		localAddr:  localAddr,
		remoteAddr: remoteAddr,
	}
}

func (c *StreamConn) Read(p []byte) (int, error)  { return c.stream.Read(p) }
func (c *StreamConn) Write(p []byte) (int, error) { return c.stream.Write(p) }

// Close sends a clean stream FIN for pending outbound writes and cancels reading
// so any concurrent reader unblocks immediately (matching TCP net.Conn semantics).
func (c *StreamConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		err = c.stream.Close()
		c.stream.CancelRead(0)
	})
	return err
}

func (c *StreamConn) LocalAddr() net.Addr                { return c.localAddr }
func (c *StreamConn) RemoteAddr() net.Addr               { return c.remoteAddr }
func (c *StreamConn) SetDeadline(t time.Time) error      { return c.stream.SetDeadline(t) }
func (c *StreamConn) SetReadDeadline(t time.Time) error  { return c.stream.SetReadDeadline(t) }
func (c *StreamConn) SetWriteDeadline(t time.Time) error { return c.stream.SetWriteDeadline(t) }
