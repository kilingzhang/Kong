package meshconn

import (
	"bufio"
	"context"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
)

// quicConn is one QUIC connection of a device-to-device link. The link
// manager replaces it when the link reconnects; the link handle above it
// stays the same.
type quicConn struct {
	conn      irohp2p.Conn
	localID   string
	remoteID  string
	initiator string // device key of the side that dialed
	createdAt time.Time

	// control is the connection's control stream, controlR reads it, and
	// peer is the hello the other device sent on it, once it came.
	control  Stream
	controlR *bufio.Reader
	peer     atomic.Pointer[kongproto.Hello]
	// sendMu orders the frames written on the control stream.
	sendMu sync.Mutex

	// streams counts the open request streams (not the control stream);
	// idleSince is when it last fell to zero.
	streamsMu sync.Mutex
	streams   int
	idleSince time.Time

	once sync.Once
	done chan struct{}
}

// controlWriteTimeout bounds writing one control frame.
const controlWriteTimeout = 2 * time.Second

// sendControl writes one frame on the control stream.
func (c *quicConn) sendControl(f controlFrame) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.control == nil || c.closed() {
		return ErrLinkDown
	}
	_ = c.control.SetWriteDeadline(time.Now().Add(controlWriteTimeout))
	err := writeControl(c.control, f)
	_ = c.control.SetWriteDeadline(time.Time{})
	return err
}

func newQUICConn(conn irohp2p.Conn, localID, remoteID, initiator string) *quicConn {
	now := time.Now()
	return &quicConn{
		conn:      conn,
		localID:   localID,
		remoteID:  remoteID,
		initiator: initiator,
		createdAt: now,
		idleSince: now,
		done:      make(chan struct{}),
	}
}

// track counts a request stream of this connection while it is open.
func (c *quicConn) track(s Stream) Stream {
	c.streamsMu.Lock()
	c.streams++
	c.streamsMu.Unlock()
	return &connStream{Stream: s, c: c}
}

func (c *quicConn) streamEnded() {
	c.streamsMu.Lock()
	c.streams--
	if c.streams == 0 {
		c.idleSince = time.Now()
	}
	c.streamsMu.Unlock()
}

// idleFor reports how long the connection has had no open request stream.
func (c *quicConn) idleFor(now time.Time) time.Duration {
	c.streamsMu.Lock()
	defer c.streamsMu.Unlock()
	if c.streams > 0 {
		return 0
	}
	return now.Sub(c.idleSince)
}

// connStream is a request stream counted by its connection while open.
type connStream struct {
	Stream
	c    *quicConn
	once sync.Once
}

func (s *connStream) Close() error {
	err := s.Stream.Close()
	s.once.Do(s.c.streamEnded)
	return err
}

func (s *connStream) Reset() error {
	err := s.Stream.Reset()
	s.once.Do(s.c.streamEnded)
	return err
}

// Unwrap returns the stream, so lane changes reach it.
func (s *connStream) Unwrap() net.Conn { return s.Stream }

func (c *quicConn) openStream(ctx context.Context, lane kongproto.Lane) (Stream, error) {
	select {
	case <-c.done:
		return nil, ErrLinkDown
	default:
	}
	bi, err := c.conn.OpenStream(ctx)
	if err != nil {
		return nil, err
	}
	s := quicStream{irohp2p.NewStreamConn(bi, c.localID, c.remoteID)}
	_ = s.SetPriority(lane.Policy().Priority)
	return s, nil
}

func (c *quicConn) acceptStream(ctx context.Context) (Stream, error) {
	bi, err := c.conn.AcceptStream(ctx)
	if err != nil {
		return nil, err
	}
	return quicStream{irohp2p.NewStreamConn(bi, c.localID, c.remoteID)}, nil
}

func (c *quicConn) close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.conn.Close()
	})
}

// replace closes the connection, telling the other device that another one
// between the two takes its place.
func (c *quicConn) replace() {
	c.once.Do(func() {
		close(c.done)
		_ = c.conn.CloseReplaced()
	})
}

func (c *quicConn) closed() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

type quicStream struct{ *irohp2p.StreamConn }

// Reset cancels both halves: RESET_STREAM for what we send, STOP_SENDING
// for what the other side sends.
func (s quicStream) Reset() error {
	_ = s.StreamConn.StopSending(0)
	err := s.StreamConn.Reset(0)
	_ = s.StreamConn.Close()
	return err
}
