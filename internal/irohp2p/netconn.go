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
		c.mu.Unlock()

		timeoutMs := int64(-1)
		if !dl.IsZero() {
			rem := time.Until(dl)
			if rem <= 0 {
				return 0, os.ErrDeadlineExceeded
			}
			timeoutMs = rem.Milliseconds()
			if timeoutMs <= 0 {
				timeoutMs = 1
			}
		}
		want := len(p)
		if want > 65536 {
			want = 65536
		}
		chunk, err := c.stream.Read(want, timeoutMs)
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
		c.mu.Unlock()

		timeoutMs := int64(-1)
		if !dl.IsZero() {
			rem := time.Until(dl)
			if rem <= 0 {
				return written, os.ErrDeadlineExceeded
			}
			timeoutMs = rem.Milliseconds()
			if timeoutMs <= 0 {
				timeoutMs = 1
			}
		}
		chunk := p[written:]
		if len(chunk) > 65536 {
			chunk = chunk[:65536]
		}
		n, err := c.stream.Write(chunk, timeoutMs)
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

func (c *StreamConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.writeDeadline = t
	c.mu.Unlock()
	c.stream.WakeRead()
	c.stream.WakeWrite()
	return nil
}

func (c *StreamConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.mu.Unlock()
	c.stream.WakeRead()
	return nil
}

func (c *StreamConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeDeadline = t
	c.mu.Unlock()
	c.stream.WakeWrite()
	return nil
}
