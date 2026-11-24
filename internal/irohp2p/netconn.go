package irohp2p

import (
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/egoist/mygo/native"
)

type irohAddr string

func (a irohAddr) Network() string { return "iroh" }
func (a irohAddr) String() string  { return string(a) }

// StreamConn adapts an irohp2p.BiStream into a standard Go net.Conn with full
// Read/Write deadline and concurrent Close semantics suitable for net/http and WebSockets.
type StreamConn struct {
	stream     BiStream
	localAddr  net.Addr
	remoteAddr net.Addr

	mu            sync.Mutex
	closed        bool
	inRead        int
	inWrite       int
	readBuf       []byte
	readDeadline  time.Time
	writeDeadline time.Time
}

// NewStreamConn wraps stream as a net.Conn labeled with localID and remoteID.
func NewStreamConn(stream BiStream, localID, remoteID string) *StreamConn {
	if localID == "" {
		localID = "iroh-local"
	}
	if remoteID == "" {
		remoteID = "iroh-remote"
	}
	return &StreamConn{
		stream:     stream,
		localAddr:  irohAddr(localID),
		remoteAddr: irohAddr(remoteID),
	}
}

func (c *StreamConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return 0, net.ErrClosed
		}
		if len(c.readBuf) > 0 {
			n := copy(p, c.readBuf)
			c.readBuf = c.readBuf[n:]
			if len(c.readBuf) == 0 {
				c.readBuf = nil
			}
			c.mu.Unlock()
			return n, nil
		}
		dl := c.readDeadline
		c.inRead++
		c.mu.Unlock()

		timeoutMs := int64(-1)
		if !dl.IsZero() {
			rem := time.Until(dl)
			if rem <= 0 {
				c.mu.Lock()
				c.inRead--
				c.mu.Unlock()
				return 0, os.ErrDeadlineExceeded
			}
			timeoutMs = rem.Milliseconds()
			if timeoutMs <= 0 {
				timeoutMs = 1
			}
		}
		want := len(p)
		if want > 262144 {
			want = 262144
		}
		chunk, err := c.stream.Read(want, timeoutMs)
		c.mu.Lock()
		c.inRead--
		c.mu.Unlock()
		if len(chunk) > 0 {
			n := copy(p, chunk)
			if n < len(chunk) {
				c.mu.Lock()
				c.readBuf = append(c.readBuf, chunk[n:]...)
				c.mu.Unlock()
			}
			return n, nil
		}
		if err != nil {
			if errors.Is(err, ErrWoken) {
				continue
			}
			if errors.Is(err, ErrEOF) {
				return 0, io.EOF
			}
			if errors.Is(err, ErrTimeout) {
				return 0, os.ErrDeadlineExceeded
			}
			if errors.Is(err, native.ErrClosed) {
				return 0, net.ErrClosed
			}
			return 0, err
		}
	}
}

func (c *StreamConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	written := 0
	for written < len(p) {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return written, net.ErrClosed
		}
		dl := c.writeDeadline
		c.inWrite++
		c.mu.Unlock()

		timeoutMs := int64(-1)
		if !dl.IsZero() {
			rem := time.Until(dl)
			if rem <= 0 {
				c.mu.Lock()
				c.inWrite--
				c.mu.Unlock()
				return written, os.ErrDeadlineExceeded
			}
			timeoutMs = rem.Milliseconds()
			if timeoutMs <= 0 {
				timeoutMs = 1
			}
		}
		chunk := p[written:]
		if len(chunk) > 262144 {
			chunk = chunk[:262144]
		}
		n, err := c.stream.Write(chunk, timeoutMs)
		c.mu.Lock()
		c.inWrite--
		c.mu.Unlock()
		if n > 0 {
			written += n
		}
		if err != nil {
			if errors.Is(err, ErrWoken) {
				continue
			}
			if errors.Is(err, ErrTimeout) {
				return written, os.ErrDeadlineExceeded
			}
			if errors.Is(err, native.ErrClosed) {
				return written, net.ErrClosed
			}
			return written, err
		}
		if n == 0 {
			return written, io.ErrShortWrite
		}
	}
	return written, nil
}

func (c *StreamConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.readBuf = nil
	c.mu.Unlock()
	c.stream.WakeRead()
	c.stream.WakeWrite()
	return c.stream.Close()
}

func (c *StreamConn) LocalAddr() net.Addr  { return c.localAddr }
func (c *StreamConn) RemoteAddr() net.Addr { return c.remoteAddr }

// SetPriority configures the underlying QUIC send-stream priority (higher sends first).
func (c *StreamConn) SetPriority(priority int) error {
	return c.stream.SetPriority(priority)
}

// Reset abruptly cancels the send half via QUIC RESET_STREAM.
func (c *StreamConn) Reset(code uint32) error {
	return c.stream.Reset(code)
}

// StopSending requests the peer stop sending via QUIC STOP_SENDING.
func (c *StreamConn) StopSending(code uint32) error {
	return c.stream.StopSending(code)
}

// CloseWrite half-closes the send side of the QUIC stream.
func (c *StreamConn) CloseWrite() error {
	return c.stream.CloseWrite()
}

func (c *StreamConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.writeDeadline = t
	wakeR := c.inRead > 0
	wakeW := c.inWrite > 0
	c.mu.Unlock()
	if wakeR {
		c.stream.WakeRead()
	}
	if wakeW {
		c.stream.WakeWrite()
	}
	return nil
}

func (c *StreamConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	wakeR := c.inRead > 0
	c.mu.Unlock()
	if wakeR {
		c.stream.WakeRead()
	}
	return nil
}

func (c *StreamConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeDeadline = t
	wakeW := c.inWrite > 0
	c.mu.Unlock()
	if wakeW {
		c.stream.WakeWrite()
	}
	return nil
}
