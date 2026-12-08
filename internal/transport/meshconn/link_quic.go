package meshconn

import (
	"bufio"
	"context"
	"sync"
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
	// peer is the hello the other device sent on it.
	control  Stream
	controlR *bufio.Reader
	peer     kongproto.Hello
	// sendMu orders the frames written on the control stream.
	sendMu sync.Mutex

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
	return &quicConn{
		conn:      conn,
		localID:   localID,
		remoteID:  remoteID,
		initiator: initiator,
		createdAt: time.Now(),
		done:      make(chan struct{}),
	}
}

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
