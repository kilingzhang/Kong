package session

import (
	"context"
	"io"
	"time"

	"kong/internal/irohp2p"
)

const (
	// ALPN is the KongNet multiplexed priority session ALPN negotiated over Iroh QUIC.
	ALPN = "kongnet"
)

// Priority lanes mapped directly onto QUIC SendStream::set_priority and
// server-side execution semaphores. Higher values are scheduled first.
const (
	PriorityControl     = 100 // P0: Hello, Cancel, Revoke, Lease, Keepalive
	PriorityInteractive = 80  // P1: Interactive RPC, Terminal input, RemoteView input
	PriorityActive      = 60  // P2: Active Agent session deltas, active PTY output
	PriorityBackground  = 40  // P3: Background Agent sessions, telemetry
	PriorityBulk        = 20  // P4: Raw binary file/attachment upload & download
)

// Wire reset/stop-sending application error codes.
const (
	ErrCodeNormal       uint32 = 0
	ErrCodeCanceled     uint32 = 1
	ErrCodeOverloaded   uint32 = 2
	ErrCodeProtocol     uint32 = 3
	ErrCodeUnauthorized uint32 = 4
)

// TransportStats exposes link-level telemetry from the underlying QUIC or
// simulated transport for blackhole detection and observability.
type TransportStats struct {
	PathKind           string
	RTTMs              int64
	CurrentMTU         int
	SentPackets        uint64
	LostPackets        uint64
	BlackHolesDetected uint64
	BandwidthBps       uint64
}

// Stream is a bidirectional multiplexed stream supporting priority and abrupt
// cancellation (QUIC RESET_STREAM / STOP_SENDING).
type Stream interface {
	io.ReadWriteCloser
	CloseWrite() error
	SetPriority(priority int) error
	Reset(code uint32) error
	StopSending(code uint32) error
	SetDeadline(t time.Time) error
	SetReadDeadline(t time.Time) error
	SetWriteDeadline(t time.Time) error
}

// Multiplexer abstracts an authenticated bidirectional stream multiplexer
// (Iroh QUIC in production, deterministic priority simulator in tests).
type Multiplexer interface {
	OpenStream(ctx context.Context) (Stream, error)
	AcceptStream(ctx context.Context) (Stream, error)
	RemotePeerID() string
	Stats() (TransportStats, bool)
	Close() error
}

// IrohMux adapts an irohp2p.Conn into a session.Multiplexer.
type IrohMux struct {
	conn     irohp2p.Conn
	remoteID string
}

func NewIrohMux(conn irohp2p.Conn) *IrohMux {
	rid := ""
	if info, err := conn.Info(); err == nil {
		rid = info.RemoteID
	}
	return &IrohMux{conn: conn, remoteID: rid}
}

func (m *IrohMux) OpenStream(ctx context.Context) (Stream, error) {
	bs, err := m.conn.OpenStream(ctx)
	if err != nil {
		return nil, err
	}
	return &irohStreamAdapter{sc: irohp2p.NewStreamConn(bs, "", m.remoteID)}, nil
}

func (m *IrohMux) AcceptStream(ctx context.Context) (Stream, error) {
	bs, err := m.conn.AcceptStream(ctx)
	if err != nil {
		return nil, err
	}
	return &irohStreamAdapter{sc: irohp2p.NewStreamConn(bs, "", m.remoteID)}, nil
}

func (m *IrohMux) RemotePeerID() string {
	if m.remoteID != "" {
		return m.remoteID
	}
	if info, err := m.conn.Info(); err == nil {
		return info.RemoteID
	}
	return ""
}

func (m *IrohMux) Stats() (TransportStats, bool) {
	st, err := m.conn.Stats()
	if err != nil {
		return TransportStats{}, false
	}
	return TransportStats{
		PathKind:           st.PathKind,
		RTTMs:              st.RTTMs,
		CurrentMTU:         int(st.CurrentMTU),
		SentPackets:        st.SentPackets,
		LostPackets:        st.LostPackets,
		BlackHolesDetected: st.BlackHolesDetected,
		BandwidthBps:       st.BandwidthEstimate,
	}, true
}

func (m *IrohMux) Close() error {
	return m.conn.Close()
}

type irohStreamAdapter struct {
	sc *irohp2p.StreamConn
}

func (a *irohStreamAdapter) Read(p []byte) (int, error)         { return a.sc.Read(p) }
func (a *irohStreamAdapter) Write(p []byte) (int, error)        { return a.sc.Write(p) }
func (a *irohStreamAdapter) Close() error                       { return a.sc.Close() }
func (a *irohStreamAdapter) CloseWrite() error                  { return a.sc.CloseWrite() }
func (a *irohStreamAdapter) SetPriority(p int) error            { return a.sc.SetPriority(p) }
func (a *irohStreamAdapter) Reset(code uint32) error            { return a.sc.Reset(code) }
func (a *irohStreamAdapter) StopSending(code uint32) error      { return a.sc.StopSending(code) }
func (a *irohStreamAdapter) SetDeadline(t time.Time) error      { return a.sc.SetDeadline(t) }
func (a *irohStreamAdapter) SetReadDeadline(t time.Time) error  { return a.sc.SetReadDeadline(t) }
func (a *irohStreamAdapter) SetWriteDeadline(t time.Time) error { return a.sc.SetWriteDeadline(t) }
