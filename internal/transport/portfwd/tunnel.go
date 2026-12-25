package portfwd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrIdleTimeout is returned by PipeHalfClose when a stream exceeds idleTimeout with no I/O.
	ErrIdleTimeout = errors.New("portfwd: tunnel idle timeout")

	// ErrUpgradeRequired is returned when an HTTP request does not request kong.portfwd.v1 upgrade.
	ErrUpgradeRequired = errors.New("portfwd: kong.portfwd.v1 upgrade required")
)

// BufferedConn wraps a hijacked or upgraded net.Conn that already has unread
// bytes buffered in a *bufio.Reader, while preserving NetConn and CloseWrite.
type BufferedConn struct {
	net.Conn
	readMu sync.Mutex
	br     *bufio.Reader
}

// NewBufferedConn returns conn directly when br has no buffered bytes, or wraps it
// so buffered bytes are drained before reading directly from conn.
func NewBufferedConn(conn net.Conn, br *bufio.Reader) net.Conn {
	if br == nil || br.Buffered() == 0 {
		return conn
	}
	return &BufferedConn{Conn: conn, br: br}
}

// NetConn returns the underlying net.Conn wrapped by BufferedConn.
func (c *BufferedConn) NetConn() net.Conn {
	return c.Conn
}

// Read drains any buffered bytes from br before reading directly from Conn.
func (c *BufferedConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	if c.br != nil && c.br.Buffered() > 0 {
		n, err := c.br.Read(p)
		if c.br.Buffered() == 0 {
			c.br = nil
		}
		c.readMu.Unlock()
		return n, err
	}
	c.br = nil
	c.readMu.Unlock()
	return c.Conn.Read(p)
}

// CloseWrite half-closes the write side of the wrapped connection when supported.
func (c *BufferedConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return errors.ErrUnsupported
}

func headerContainsToken(h http.Header, key, token string) bool {
	for _, v := range h.Values(key) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

// ValidateUpgradeRequest verifies that r is an HTTP/1.1 Upgrade request for kong.portfwd.v1.
func ValidateUpgradeRequest(r *http.Request) error {
	if r == nil {
		return ErrUpgradeRequired
	}
	if !headerContainsToken(r.Header, "Connection", "upgrade") || !headerContainsToken(r.Header, "Upgrade", UpgradeProtocol) {
		return ErrUpgradeRequired
	}
	return nil
}

// WriteUpgradeRequest writes an HTTP/1.1 Upgrade request for kong.portfwd.v1
// to w, with what the client says first, if anything, as its body.
func WriteUpgradeRequest(w io.Writer, reqPath, host string, headers http.Header, first []byte) error {
	if w == nil {
		return errors.New("portfwd: nil writer")
	}
	target := strings.TrimSpace(reqPath)
	if target == "" {
		target = "/api/portfwd/tunnel"
	}
	if strings.ContainsAny(target, "\r\n") {
		return errors.New("portfwd: invalid request path")
	}
	hostHdr := strings.TrimSpace(host)
	if hostHdr == "" {
		hostHdr = "localhost"
	}
	if strings.ContainsAny(hostHdr, "\r\n") {
		return errors.New("portfwd: invalid host header")
	}

	var buf strings.Builder
	buf.WriteString("GET " + target + " HTTP/1.1\r\n")
	buf.WriteString("Host: " + hostHdr + "\r\n")
	buf.WriteString("Connection: Upgrade\r\n")
	buf.WriteString("Upgrade: " + UpgradeProtocol + "\r\n")
	for k, vals := range headers {
		switch strings.ToLower(k) {
		case "host", "connection", "upgrade", "content-length":
			continue
		}
		if strings.ContainsAny(k, "\r\n:") {
			continue
		}
		for _, v := range vals {
			if strings.ContainsAny(v, "\r\n") {
				continue
			}
			buf.WriteString(k + ": " + v + "\r\n")
		}
	}
	if len(first) > 0 {
		buf.WriteString("Content-Length: " + strconv.Itoa(len(first)) + "\r\n")
	}
	buf.WriteString("\r\n")
	_, err := w.Write(append([]byte(buf.String()), first...))
	return err
}

// ClientUpgrade writes the kong.portfwd.v1 upgrade request on conn, verifies the
// server's HTTP 101 Switching Protocols response, and returns the raw tunnel conn.
// What the client says first, if it is known already, goes along with the
// request: the tunnel delivers it before anything written to the returned
// conn, one trip earlier.
func ClientUpgrade(ctx context.Context, conn net.Conn, reqPath, host string, headers http.Header, first []byte) (net.Conn, error) {
	if conn == nil {
		return nil, errors.New("portfwd: nil connection")
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	}
	if err := WriteUpgradeRequest(conn, reqPath, host, headers, first); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReaderSize(conn, 32*1024)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		_ = resp.Body.Close()
		_ = conn.Close()
		err := fmt.Errorf("portfwd: tunnel handshake HTTP %d", resp.StatusCode)
		if msg := strings.TrimSpace(string(body)); msg != "" {
			err = fmt.Errorf("%w: %s", err, msg)
		}
		if reason := resp.Header.Get(BrowseReasonHeader); reason != "" {
			err = &BrowseError{Reason: BrowseReason(reason), Err: err}
		}
		return nil, err
	}
	if !headerContainsToken(resp.Header, "Upgrade", UpgradeProtocol) {
		_ = resp.Body.Close()
		_ = conn.Close()
		return nil, fmt.Errorf("portfwd: unexpected upgrade protocol %q", resp.Header.Get("Upgrade"))
	}
	_ = conn.SetDeadline(time.Time{})
	return NewBufferedConn(conn, br), nil
}

// ServeUpgrade validates a kong.portfwd.v1 HTTP upgrade request, hijacks the
// underlying connection via http.Hijacker, and sends HTTP 101 Switching Protocols.
// The body of the request is what the client says first. Nobody read it, so the
// returned conn delivers it before anything that follows.
func ServeUpgrade(w http.ResponseWriter, r *http.Request) (net.Conn, error) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return nil, fmt.Errorf("portfwd: method %s not allowed", r.Method)
	}
	if err := ValidateUpgradeRequest(r); err != nil {
		w.Header().Set("Upgrade", UpgradeProtocol)
		w.Header().Set("Connection", "Upgrade")
		http.Error(w, "upgrade to "+UpgradeProtocol+" required", http.StatusUpgradeRequired)
		return nil, err
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "http hijacker unsupported", http.StatusInternalServerError)
		return nil, errors.New("portfwd: http hijacker unsupported")
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	var resp strings.Builder
	resp.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	resp.WriteString("Upgrade: " + UpgradeProtocol + "\r\n")
	resp.WriteString("Connection: Upgrade\r\n")
	resp.WriteString("\r\n")
	if _, err := rw.WriteString(resp.String()); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return NewBufferedConn(conn, rw.Reader), nil
}

// PipeHalfClose bids full-duplex raw byte copying between a and b, propagating
// clean EOF via CloseWrite() and enforcing idleTimeout across both directions.
func PipeHalfClose(a, b net.Conn, idleTimeout time.Duration) error {
	if a == nil || b == nil {
		return errors.New("portfwd: nil connection")
	}
	defer func() {
		_ = a.Close()
		_ = b.Close()
	}()

	var lastActive atomic.Int64
	lastActive.Store(time.Now().UnixNano())
	var timedOut atomic.Bool

	done := make(chan struct{})
	defer close(done)

	if idleTimeout > 0 {
		go runIdleWatchdog(done, idleTimeout, &lastActive, &timedOut, a, b)
	}

	errCh := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		errCh <- copyHalfClose(b, a, &lastActive, a, b)
	}()
	go func() {
		defer wg.Done()
		errCh <- copyHalfClose(a, b, &lastActive, a, b)
	}()
	wg.Wait()
	close(errCh)

	if timedOut.Load() {
		return ErrIdleTimeout
	}
	for err := range errCh {
		if err != nil && !errors.Is(err, net.ErrClosed) {
			return err
		}
	}
	return nil
}

func runIdleWatchdog(
	done <-chan struct{},
	idleTimeout time.Duration,
	lastActive *atomic.Int64,
	timedOut *atomic.Bool,
	a, b net.Conn,
) {
	timer := time.NewTimer(idleTimeout)
	defer timer.Stop()
	for {
		select {
		case <-done:
			return
		case <-timer.C:
			last := time.Unix(0, lastActive.Load())
			rem := idleTimeout - time.Since(last)
			if rem <= 0 {
				timedOut.Store(true)
				_ = a.Close()
				_ = b.Close()
				return
			}
			timer.Reset(rem)
		}
	}
}

func copyHalfClose(dst, src net.Conn, lastActive *atomic.Int64, a, b net.Conn) error {
	buf := make([]byte, 32*1024)
	for {
		n, rErr := src.Read(buf)
		if n > 0 {
			lastActive.Store(time.Now().UnixNano())
			if wErr := writeFull(dst, buf[:n]); wErr != nil {
				_ = a.Close()
				_ = b.Close()
				return wErr
			}
			lastActive.Store(time.Now().UnixNano())
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) {
				closeWriteOrClose(dst)
				return nil
			}
			_ = a.Close()
			_ = b.Close()
			return rErr
		}
	}
}

func writeFull(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func closeWriteOrClose(conn net.Conn) {
	if cw, ok := conn.(interface{ CloseWrite() error }); ok {
		if err := cw.CloseWrite(); !errors.Is(err, errors.ErrUnsupported) {
			return
		}
	}
	_ = conn.Close()
}
