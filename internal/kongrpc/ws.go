package kongrpc

import (
	"bufio"
	"bytes"
	"compress/flate"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"kong/internal/kongproto"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// wsMaxDataFrameBytes caps individual RFC 6455 data frame sizes so control
// frames (Ping/Pong/Close) can interleave cleanly during large session views
// over high-latency relay links without head-of-line blocking keepalives.
const wsMaxDataFrameBytes = 64 * 1024

const (
	wsOpContinuation = 0x0
	WsOpText         = 0x1
	wsOpBinary       = 0x2
	wsOpClose        = 0x8
	wsOpPing         = 0x9
	wsOpPong         = 0xA
)

type WSCloseError struct {
	Code   uint16
	Reason string
}

type wsHandshakeError struct {
	status int
	body   string
}

func (e *wsHandshakeError) Error() string {
	return fmt.Sprintf("websocket handshake HTTP %d: %s", e.status, e.body)
}

func (e *wsHandshakeError) HTTPStatus() int { return e.status }

// Unwrap returns the server's own error, when it answered with one.
func (e *wsHandshakeError) Unwrap() error {
	var apiErr kongproto.APIError
	if json.Unmarshal([]byte(e.body), &apiErr) != nil || apiErr.Code == "" {
		return nil
	}
	return &apiErr
}

func (e *WSCloseError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("websocket closed (%d): %s", e.Code, e.Reason)
	}
	return fmt.Sprintf("websocket closed (%d)", e.Code)
}

var ErrWSFrameTooLarge = errors.New("websocket frame exceeds message limit")

// RFC 7692 sync-flush tail + BFINAL=1 empty stored block so compress/flate reaches clean EOF.
var (
	wsDeflateTail    = []byte{0x00, 0x00, 0xff, 0xff}
	wsInflateTrailer = []byte{0x00, 0x00, 0xff, 0xff, 0x01, 0x00, 0x00, 0xff, 0xff}
)

var flateWriterPool = sync.Pool{
	New: func() any {
		w, _ := flate.NewWriter(io.Discard, 4)
		return w
	},
}

var flateReaderPool = sync.Pool{
	New: func() any {
		return flate.NewReader(bytes.NewReader(nil))
	},
}

type WsUpgradeOptions struct {
	AllowedSubprotocols []string
	AllowedOrigins      []string
	Principal           kongproto.Principal
	DisableCompression  bool
}

type WsDialOptions struct {
	Host               string
	Headers            http.Header
	Subprotocol        string
	DisableCompression bool
}

// WSConn is an RFC 6455 full-duplex WebSocket connection with RFC 7692 stateless permessage-deflate.
type WSConn struct {
	conn        net.Conn
	br          *bufio.Reader
	isClient    bool
	subprotocol string
	compress    bool
	maxBytes    int
	principal   kongproto.Principal

	msgWriteGate  chan struct{}
	writeGate     chan struct{}
	pingMu        sync.Mutex
	closeOnce     sync.Once
	closedCh      chan struct{}
	pongCh        chan struct{}
	lastReadUnix  atomic.Int64
	lastWriteUnix atomic.Int64
	writing       atomic.Int32
	wireBytesRx   atomic.Uint64
	wireBytesTx   atomic.Uint64
}

func NewWSConn(conn net.Conn, br *bufio.Reader, isClient bool, subprotocol string, compress bool, maxBytes int, principal kongproto.Principal) *WSConn {
	if br == nil {
		br = bufio.NewReaderSize(conn, 32*1024)
	}
	if maxBytes <= 0 {
		maxBytes = kongproto.MaxMessageBytes
	}
	now := time.Now().UnixNano()
	ws := &WSConn{
		conn:         conn,
		br:           br,
		isClient:     isClient,
		subprotocol:  subprotocol,
		compress:     compress,
		maxBytes:     maxBytes,
		principal:    principal,
		msgWriteGate: make(chan struct{}, 1),
		writeGate:    make(chan struct{}, 1),
		closedCh:     make(chan struct{}),
		pongCh:       make(chan struct{}, 1),
	}
	ws.lastReadUnix.Store(now)
	ws.lastWriteUnix.Store(now)
	return ws
}

func computeWSAccept(key string) string {
	h := sha1.New()
	_, _ = io.WriteString(h, key)
	_, _ = io.WriteString(h, wsGUID)
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func parseSubprotocols(r *http.Request) []string {
	var out []string
	for _, hdr := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, p := range strings.Split(hdr, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func negotiatePermessageDeflate(headers []string) bool {
	for _, hdr := range headers {
		for _, ext := range strings.Split(hdr, ",") {
			parts := strings.Split(ext, ";")
			name := strings.TrimSpace(parts[0])
			if !strings.EqualFold(name, "permessage-deflate") {
				continue
			}
			valid := true
			for _, rawParam := range parts[1:] {
				param := strings.TrimSpace(rawParam)
				if param == "" {
					continue
				}
				k, _, _ := strings.Cut(param, "=")
				switch strings.ToLower(strings.TrimSpace(k)) {
				case "client_no_context_takeover", "server_no_context_takeover", "client_max_window_bits", "server_max_window_bits":
				default:
					valid = false
				}
			}
			if valid {
				return true
			}
		}
	}
	return false
}

func normalizeOriginHost(scheme, hostport string) string {
	hostport = strings.ToLower(strings.TrimSpace(hostport))
	if h, p, err := net.SplitHostPort(hostport); err == nil {
		if (scheme == "https" && p == "443") || (scheme == "http" && p == "80") {
			return h
		}
		return net.JoinHostPort(h, p)
	}
	return hostport
}

// CheckRequestOrigin reports whether a browser may make r: a request without
// an Origin (native clients), from the server's own origin, or from an origin
// matching allowedPatterns. It keeps other web pages from driving the server
// through a visitor's browser.
func CheckRequestOrigin(r *http.Request, allowedPatterns []string) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		// Non-browser clients (CLI, desktop, iOS native) do not send Origin.
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	reqScheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		reqScheme = "https"
	}
	if normalizeOriginHost(u.Scheme, u.Host) == normalizeOriginHost(reqScheme, r.Host) {
		return true
	}
	originNorm := strings.ToLower(u.Scheme + "://" + u.Host)
	hostLower := strings.ToLower(u.Host)
	hostnameLower := strings.ToLower(u.Hostname())
	for _, rawPat := range allowedPatterns {
		pat := strings.ToLower(strings.TrimSpace(rawPat))
		if pat == "" {
			continue
		}
		if pat == "*" {
			return true
		}
		if strings.Contains(pat, "://") {
			if ok, _ := path.Match(pat, originNorm); ok {
				return true
			}
			continue
		}
		if ok, _ := path.Match(pat, hostLower); ok {
			return true
		}
		if ok, _ := path.Match(pat, hostnameLower); ok {
			return true
		}
	}
	return false
}

func UpgradeWebSocketWithOptions(w http.ResponseWriter, r *http.Request, opts WsUpgradeOptions) (*WSConn, error) {
	if !CheckRequestOrigin(r, opts.AllowedOrigins) {
		http.Error(w, "forbidden websocket origin", http.StatusForbidden)
		return nil, errors.New("forbidden websocket origin")
	}
	if !headerContainsToken(r.Header, "Connection", "upgrade") || !headerContainsToken(r.Header, "Upgrade", "websocket") {
		http.Error(w, "websocket upgrade required", http.StatusUpgradeRequired)
		return nil, errors.New("missing websocket upgrade headers")
	}
	if r.Header.Get("Sec-WebSocket-Version") != "13" {
		w.Header().Set("Sec-WebSocket-Version", "13")
		http.Error(w, "unsupported websocket version", http.StatusBadRequest)
		return nil, errors.New("unsupported websocket version")
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		http.Error(w, "missing Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, errors.New("missing Sec-WebSocket-Key")
	}

	offered := parseSubprotocols(r)
	selected := ""
	if len(opts.AllowedSubprotocols) > 0 {
		for _, cand := range offered {
			for _, allow := range opts.AllowedSubprotocols {
				if cand == allow {
					selected = cand
					break
				}
			}
			if selected != "" {
				break
			}
		}
	} else if len(offered) > 0 {
		selected = offered[0]
	}

	useCompress := !opts.DisableCompression && negotiatePermessageDeflate(r.Header.Values("Sec-WebSocket-Extensions"))

	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking unsupported", http.StatusInternalServerError)
		return nil, errors.New("http hijacker unsupported")
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}

	var resp strings.Builder
	resp.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	resp.WriteString("Upgrade: websocket\r\n")
	resp.WriteString("Connection: Upgrade\r\n")
	resp.WriteString("Sec-WebSocket-Accept: " + computeWSAccept(key) + "\r\n")
	if selected != "" {
		resp.WriteString("Sec-WebSocket-Protocol: " + selected + "\r\n")
	}
	if useCompress {
		resp.WriteString("Sec-WebSocket-Extensions: permessage-deflate; server_no_context_takeover; client_no_context_takeover\r\n")
	}
	resp.WriteString("\r\n")
	if _, err := rw.WriteString(resp.String()); err != nil {
		conn.Close()
		return nil, err
	}
	if err := rw.Flush(); err != nil {
		conn.Close()
		return nil, err
	}

	_ = conn.SetDeadline(time.Time{})
	return NewWSConn(conn, rw.Reader, false, selected, useCompress, kongproto.MaxMessageBytes, opts.Principal), nil
}

func DialWebSocketWithOptions(ctx context.Context, dialFn func(ctx context.Context) (net.Conn, error), reqPath string, opts WsDialOptions) (*WSConn, error) {
	conn, err := dialFn(ctx)
	if err != nil {
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	}

	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	key := base64.StdEncoding.EncodeToString(keyBytes[:])

	hostHdr := strings.TrimSpace(opts.Host)
	if hostHdr == "" {
		hostHdr = "localhost"
	}

	var req strings.Builder
	req.WriteString("GET " + reqPath + " HTTP/1.1\r\n")
	req.WriteString("Host: " + hostHdr + "\r\n")
	req.WriteString("Upgrade: websocket\r\n")
	req.WriteString("Connection: Upgrade\r\n")
	req.WriteString("Sec-WebSocket-Version: 13\r\n")
	req.WriteString("Sec-WebSocket-Key: " + key + "\r\n")
	if opts.Subprotocol != "" {
		req.WriteString("Sec-WebSocket-Protocol: " + opts.Subprotocol + "\r\n")
	}
	if !opts.DisableCompression {
		req.WriteString("Sec-WebSocket-Extensions: permessage-deflate; client_no_context_takeover; server_no_context_takeover\r\n")
	}
	for k, vals := range opts.Headers {
		switch strings.ToLower(k) {
		case "host", "upgrade", "connection", "sec-websocket-version", "sec-websocket-key", "sec-websocket-protocol", "sec-websocket-extensions":
			continue
		}
		for _, v := range vals {
			if strings.ContainsAny(v, "\r\n") {
				continue
			}
			req.WriteString(k + ": " + v + "\r\n")
		}
	}
	req.WriteString("\r\n")

	if _, err := io.WriteString(conn, req.String()); err != nil {
		conn.Close()
		return nil, err
	}

	br := bufio.NewReaderSize(conn, 32*1024)
	httpResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		conn.Close()
		return nil, err
	}
	if httpResp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(io.LimitReader(httpResp.Body, 2048))
		httpResp.Body.Close()
		conn.Close()
		return nil, &wsHandshakeError{status: httpResp.StatusCode, body: strings.TrimSpace(string(body))}
	}
	if httpResp.Header.Get("Sec-WebSocket-Accept") != computeWSAccept(key) {
		conn.Close()
		return nil, errors.New("invalid Sec-WebSocket-Accept")
	}
	_ = conn.SetDeadline(time.Time{})
	negotiated := strings.TrimSpace(httpResp.Header.Get("Sec-WebSocket-Protocol"))
	compressed := !opts.DisableCompression && negotiatePermessageDeflate(httpResp.Header.Values("Sec-WebSocket-Extensions"))
	return NewWSConn(conn, br, true, negotiated, compressed, kongproto.MaxMessageBytes, kongproto.Principal{}), nil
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

// Helper avoiding any nil map panic.
func (c *WSConn) Subprotocol() string               { return c.subprotocol }
func (c *WSConn) Compressed() bool                  { return c.compress }
func (c *WSConn) Principal() kongproto.Principal    { return c.principal }
func (c *WSConn) SetReadDeadline(t time.Time) error { return c.conn.SetReadDeadline(t) }

// WireBytes returns the cumulative WebSocket wire bytes written and read.
func (c *WSConn) WireBytes() (tx, rx uint64) {
	if c == nil {
		return 0, 0
	}
	return c.wireBytesTx.Load(), c.wireBytesRx.Load()
}

// ReadMessage reads the next complete Text or Binary message, automatically
// answering Ping frames and returning *WSCloseError on Close frames.
func (c *WSConn) ReadMessage() (opcode byte, payload []byte, err error) {
	var msgOp byte
	var msgCompressed bool
	var buf []byte

	for {
		fin, rsv1, op, frameData, rErr := c.readFrame()
		if rErr != nil {
			return 0, nil, rErr
		}
		switch op {
		case wsOpPing:
			if wErr := c.writeFrame(wsOpPong, false, frameData); wErr != nil {
				_ = c.ForceClose()
				return 0, nil, wErr
			}
			continue
		case wsOpPong:
			select {
			case c.pongCh <- struct{}{}:
			default:
			}
			continue
		case wsOpClose:
			code := kongproto.WSCloseNormal
			reason := ""
			if len(frameData) >= 2 {
				code = binary.BigEndian.Uint16(frameData[:2])
				reason = string(frameData[2:])
			}
			_ = c.CloseWithStatus(code, "")
			return wsOpClose, nil, &WSCloseError{Code: code, Reason: reason}
		case WsOpText, wsOpBinary:
			if msgOp != 0 {
				_ = c.CloseWithStatus(kongproto.WSCloseProtocolError, "protocol error")
				return 0, nil, errors.New("unexpected data opcode during fragmented message")
			}
			msgOp = op
			msgCompressed = rsv1
			if fin {
				return c.finishReadMessage(msgOp, msgCompressed, frameData)
			}
			buf = append(buf[:0], frameData...)
		case wsOpContinuation:
			if msgOp == 0 || rsv1 {
				_ = c.CloseWithStatus(kongproto.WSCloseProtocolError, "protocol error")
				return 0, nil, errors.New("unexpected continuation frame")
			}
			if len(buf)+len(frameData) > c.maxBytes {
				_ = c.CloseWithStatus(kongproto.WSCloseMessageTooBig, fmt.Sprintf("read limited at %d", c.maxBytes))
				return 0, nil, ErrWSFrameTooLarge
			}
			buf = append(buf, frameData...)
			if fin {
				return c.finishReadMessage(msgOp, msgCompressed, buf)
			}
		default:
			_ = c.CloseWithStatus(kongproto.WSCloseProtocolError, "protocol error")
			return 0, nil, errors.New("unsupported websocket opcode")
		}
	}
}

func (c *WSConn) finishReadMessage(msgOp byte, compressed bool, data []byte) (byte, []byte, error) {
	if compressed {
		out, err := c.inflatePayload(data)
		if err != nil {
			if errors.Is(err, ErrWSFrameTooLarge) {
				_ = c.CloseWithStatus(kongproto.WSCloseMessageTooBig, fmt.Sprintf("read limited at %d", c.maxBytes))
				return 0, nil, ErrWSFrameTooLarge
			}
			_ = c.CloseWithStatus(kongproto.WSCloseProtocolError, "invalid deflate payload")
			return 0, nil, err
		}
		data = out
	}
	if msgOp == WsOpText && !utf8.Valid(data) {
		_ = c.CloseWithStatus(kongproto.WSCloseInvalidUTF8, "protocol error")
		return 0, nil, &WSCloseError{Code: kongproto.WSCloseInvalidUTF8, Reason: "protocol error"}
	}
	return msgOp, data, nil
}

func (c *WSConn) inflatePayload(data []byte) ([]byte, error) {
	mr := io.MultiReader(bytes.NewReader(data), bytes.NewReader(wsInflateTrailer))
	fr := flateReaderPool.Get().(io.ReadCloser)
	resettable := false
	if r, ok := fr.(flate.Resetter); ok {
		resettable = true
		if err := r.Reset(mr, nil); err != nil {
			_ = r.Reset(bytes.NewReader(nil), nil)
			flateReaderPool.Put(fr)
			return nil, err
		}
	} else {
		fr = flate.NewReader(mr)
	}
	out, err := io.ReadAll(io.LimitReader(fr, int64(c.maxBytes)+1))
	if resettable {
		_ = fr.(flate.Resetter).Reset(bytes.NewReader(nil), nil)
		flateReaderPool.Put(fr)
	} else {
		_ = fr.Close()
	}
	if err != nil {
		return nil, err
	}
	if len(out) > c.maxBytes {
		return nil, ErrWSFrameTooLarge
	}
	return out, nil
}

func deflatePayload(data []byte) ([]byte, bool) {
	if len(data) < 128 {
		return data, false
	}
	var buf bytes.Buffer
	buf.Grow(len(data) / 2)
	fw := flateWriterPool.Get().(*flate.Writer)
	fw.Reset(&buf)
	_, err := fw.Write(data)
	if err == nil {
		err = fw.Flush()
	}
	fw.Reset(io.Discard)
	flateWriterPool.Put(fw)
	if err != nil {
		return data, false
	}
	b := buf.Bytes()
	if bytes.HasSuffix(b, wsDeflateTail) {
		b = b[:len(b)-len(wsDeflateTail)]
	}
	if len(b) >= len(data) {
		return data, false
	}
	return b, true
}

func (c *WSConn) readFrame() (fin bool, rsv1 bool, op byte, payload []byte, err error) {
	var hdr [2]byte
	if _, err = io.ReadFull(c.br, hdr[:]); err != nil {
		return false, false, 0, nil, err
	}
	fin = hdr[0]&0x80 != 0
	rsv1 = hdr[0]&0x40 != 0
	rsv23 := hdr[0] & 0x30
	op = hdr[0] & 0x0F
	if rsv23 != 0 || (rsv1 && (!c.compress || op >= 0x8)) {
		_ = c.CloseWithStatus(kongproto.WSCloseProtocolError, "protocol error")
		return false, false, 0, nil, errors.New("reserved websocket bits set")
	}
	masked := hdr[1]&0x80 != 0
	if !c.isClient && !masked {
		_ = c.CloseWithStatus(kongproto.WSCloseProtocolError, "protocol error")
		return false, false, 0, nil, errors.New("unmasked client frame")
	}

	wireBytes := uint64(2)
	length := uint64(hdr[1] & 0x7F)
	switch length {
	case 126:
		var ext [2]byte
		if _, err = io.ReadFull(c.br, ext[:]); err != nil {
			return false, false, 0, nil, err
		}
		wireBytes += 2
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err = io.ReadFull(c.br, ext[:]); err != nil {
			return false, false, 0, nil, err
		}
		wireBytes += 8
		length = binary.BigEndian.Uint64(ext[:])
	}

	if op >= 0x8 && (!fin || length > 125) {
		_ = c.CloseWithStatus(kongproto.WSCloseProtocolError, "protocol error")
		return false, false, 0, nil, errors.New("invalid control frame")
	}
	if length > uint64(c.maxBytes) {
		_ = c.CloseWithStatus(kongproto.WSCloseMessageTooBig, fmt.Sprintf("read limited at %d", c.maxBytes))
		return false, false, 0, nil, ErrWSFrameTooLarge
	}

	var maskKey [4]byte
	if masked {
		if _, err = io.ReadFull(c.br, maskKey[:]); err != nil {
			return false, false, 0, nil, err
		}
		wireBytes += 4
	}

	payload = make([]byte, int(length))
	if length > 0 {
		if _, err = io.ReadFull(c.br, payload); err != nil {
			return false, false, 0, nil, err
		}
		wireBytes += length
	}
	if masked {
		for i := range payload {
			payload[i] ^= maskKey[i&3]
		}
	}
	c.wireBytesRx.Add(wireBytes)
	c.lastReadUnix.Store(time.Now().UnixNano())
	return fin, rsv1, op, payload, nil
}

func (c *WSConn) WriteText(data []byte) error {
	return c.writeText(context.Background(), data)
}

func (c *WSConn) writeText(ctx context.Context, data []byte) error {
	if len(data) > c.maxBytes {
		return ErrWSFrameTooLarge
	}
	rsv1 := false
	if c.compress {
		data, rsv1 = deflatePayload(data)
	}
	return c.writeDataMessage(ctx, WsOpText, rsv1, data)
}

func (c *WSConn) WriteBinary(data []byte) error {
	if len(data) > c.maxBytes {
		return ErrWSFrameTooLarge
	}
	rsv1 := false
	if c.compress {
		data, rsv1 = deflatePayload(data)
	}
	return c.writeDataMessage(context.Background(), wsOpBinary, rsv1, data)
}

// writeDataMessage serializes multi-frame data messages with msgWriteGate while
// acquiring writeGate per 64 KiB fragment so Ping/Pong/Close control frames can
// interleave immediately between fragments (RFC 6455 §5.4 / RFC 7692 §6.1).
func (c *WSConn) writeDataMessage(ctx context.Context, op byte, rsv1 bool, payload []byte) error {
	select {
	case c.msgWriteGate <- struct{}{}:
		defer func() { <-c.msgWriteGate }()
	case <-ctx.Done():
		return ctx.Err()
	case <-c.closedCh:
		return net.ErrClosed
	}
	if len(payload) <= wsMaxDataFrameBytes {
		return c.writeRawFrameContext(ctx, true, op, rsv1, payload)
	}
	first := true
	for offset := 0; offset < len(payload); offset += wsMaxDataFrameBytes {
		end := min(offset+wsMaxDataFrameBytes, len(payload))
		fin := end >= len(payload)
		frameOp := byte(wsOpContinuation)
		frameRSV1 := false
		if first {
			frameOp = op
			frameRSV1 = rsv1
			first = false
		}
		if err := c.writeRawFrameContext(ctx, fin, frameOp, frameRSV1, payload[offset:end]); err != nil {
			if offset > 0 {
				// A previous fragment was already emitted on the wire; closing
				// prevents a subsequent frame from corrupting RFC 6455 framing.
				_ = c.ForceClose()
			}
			return err
		}
	}
	return nil
}

func (c *WSConn) Ping() error {
	return c.writeFrame(wsOpPing, false, nil)
}

func (c *WSConn) ClosedChan() <-chan struct{} {
	return c.closedCh
}

func (c *WSConn) LastReadAt() time.Time {
	return time.Unix(0, c.lastReadUnix.Load())
}

// PingPong sends one WebSocket Ping frame and waits for the matching Pong
// frame (or context cancellation / connection closure). Concurrent callers are
// serialized so Pong notifications never race.
func (c *WSConn) PingPong(ctx context.Context) error {
	c.pingMu.Lock()
	defer c.pingMu.Unlock()

	select {
	case <-c.closedCh:
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	// Drain any stale Pong before sending a new Ping.
	select {
	case <-c.pongCh:
	default:
	}

	if err := c.writeFrameContext(ctx, wsOpPing, false, nil); err != nil {
		return err
	}

	select {
	case <-c.pongCh:
		return nil
	case <-c.closedCh:
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *WSConn) writeFrame(op byte, rsv1 bool, payload []byte) error {
	return c.writeRawFrameContext(context.Background(), true, op, rsv1, payload)
}

func (c *WSConn) writeFrameContext(ctx context.Context, op byte, rsv1 bool, payload []byte) error {
	return c.writeRawFrameContext(ctx, true, op, rsv1, payload)
}

func (c *WSConn) writeRawFrameContext(ctx context.Context, fin bool, op byte, rsv1 bool, payload []byte) error {
	select {
	case c.writeGate <- struct{}{}:
		defer func() { <-c.writeGate }()
	case <-ctx.Done():
		return ctx.Err()
	case <-c.closedCh:
		return net.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	select {
	case <-c.closedCh:
		return net.ErrClosed
	default:
	}

	c.writing.Add(1)
	defer c.writing.Add(-1)

	hdr := make([]byte, 0, 14)
	first := op
	if fin {
		first |= 0x80
	}
	if rsv1 {
		first |= 0x40
	}
	hdr = append(hdr, first)

	maskBit := byte(0)
	if c.isClient {
		maskBit = 0x80
	}

	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, maskBit|byte(n))
	case n <= 65535:
		hdr = append(hdr, maskBit|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, maskBit|127,
			byte(uint64(n)>>56), byte(uint64(n)>>48), byte(uint64(n)>>40), byte(uint64(n)>>32),
			byte(uint64(n)>>24), byte(uint64(n)>>16), byte(uint64(n)>>8), byte(uint64(n)))
	}

	deadline := time.Now().Add(15 * time.Second)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = c.conn.SetWriteDeadline(deadline)
	defer c.conn.SetWriteDeadline(time.Time{})

	var err error
	if c.isClient {
		var maskKey [4]byte
		_, _ = rand.Read(maskKey[:])
		hdr = append(hdr, maskKey[:]...)
		masked := make([]byte, len(hdr)+n)
		copy(masked, hdr)
		dst := masked[len(hdr):]
		for i := 0; i < n; i++ {
			dst[i] = payload[i] ^ maskKey[i&3]
		}
		_, err = c.conn.Write(masked)
	} else if n == 0 {
		_, err = c.conn.Write(hdr)
	} else if n <= 65536 {
		combined := make([]byte, len(hdr)+n)
		copy(combined, hdr)
		copy(combined[len(hdr):], payload)
		_, err = c.conn.Write(combined)
	} else {
		if _, err = c.conn.Write(hdr); err == nil {
			_, err = c.conn.Write(payload)
		}
	}
	if err == nil {
		c.wireBytesTx.Add(uint64(len(hdr) + n))
		c.lastWriteUnix.Store(time.Now().UnixNano())
	}
	return err
}

// CloseWithStatus sends a WebSocket close frame with status & reason and closes the underlying transport.
func (c *WSConn) CloseWithStatus(code uint16, reason string) error {
	var err error
	c.closeOnce.Do(func() {
		if len(reason) > 123 {
			reason = reason[:123]
		}
		frame := make([]byte, 2+len(reason))
		binary.BigEndian.PutUint16(frame[:2], code)
		copy(frame[2:], reason)
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = c.writeFrameContext(closeCtx, wsOpClose, false, frame)
		cancel()
		close(c.closedCh)
		err = c.conn.Close()
	})
	return err
}

// ForceClose drops the underlying transport WITHOUT sending a WebSocket close frame
// (used for hello timeout or testing abnormal disconnects that trigger the 60s grace period).
func (c *WSConn) ForceClose() error {
	var err error
	c.closeOnce.Do(func() {
		close(c.closedCh)
		err = c.conn.Close()
	})
	return err
}
