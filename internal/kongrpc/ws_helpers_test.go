package kongrpc

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"kong/internal/kongproto"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func upgradeWebSocket(w http.ResponseWriter, r *http.Request, allowedSubprotocols []string, principal kongproto.Principal) (*WSConn, error) {
	return UpgradeWebSocketWithOptions(w, r, WsUpgradeOptions{
		AllowedSubprotocols: allowedSubprotocols,
		Principal:           principal,
	})
}

func dialWebSocket(ctx context.Context, dialFn func(ctx context.Context) (net.Conn, error), reqPath string, subprotocol string) (*WSConn, error) {
	return DialWebSocketWithOptions(ctx, dialFn, reqPath, WsDialOptions{Subprotocol: subprotocol})
}

func TestWSPooledInflateDeflateRoundTripAndMaxBytes(t *testing.T) {
	srvConnCh := make(chan *WSConn, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgradeWebSocket(w, r, nil, kongproto.Principal{Kind: "internal"})
		if err != nil {
			t.Errorf("upgradeWebSocket: %v", err)
			return
		}
		srvConnCh <- ws
	}))
	defer ts.Close()

	addr := strings.TrimPrefix(ts.URL, "http://")
	cliWS, err := dialWebSocket(context.Background(), func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}, "/", "")
	if err != nil {
		t.Fatalf("dialWebSocket: %v", err)
	}
	defer cliWS.ForceClose()
	srvWS := <-srvConnCh
	defer srvWS.ForceClose()

	for i := 0; i < 6; i++ {
		msg := bytes.Repeat([]byte("frame-"+string(rune('A'+i))+"-"), 128)
		if err := cliWS.WriteText(msg); err != nil {
			t.Fatalf("WriteText %d: %v", i, err)
		}
		op, got, err := srvWS.ReadMessage()
		if err != nil {
			t.Fatalf("ReadMessage %d: %v", i, err)
		}
		if op != WsOpText || !bytes.Equal(got, msg) {
			t.Fatalf("roundtrip mismatch at %d: len=%d want=%d", i, len(got), len(msg))
		}
	}

	// Oversized inflated frame must trigger errWSFrameTooLarge cleanly.
	srvWS.maxBytes = 64
	if _, err := srvWS.inflatePayload(func() []byte {
		comp, ok := deflatePayload(bytes.Repeat([]byte("abcdef123456"), 32))
		if !ok {
			t.Fatal("expected compressible payload")
		}
		return comp
	}()); !errors.Is(err, ErrWSFrameTooLarge) {
		t.Fatalf("expected errWSFrameTooLarge, got %v", err)
	}
}

func TestProxyRawWebSocketRelayHandshake401Callback(t *testing.T) {
	var attempts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("X-Auth-Status", "stale")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("bad ticket"))
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Errorf("upstream missing hijacker")
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			t.Errorf("upstream hijack: %v", err)
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		line, _ := rw.ReadString('\n')
		_, _ = io.WriteString(conn, "echo:"+line)
	}))
	defer upstream.Close()
	upstreamAddr := strings.TrimPrefix(upstream.URL, "http://")

	var mu sync.Mutex
	var statuses []int
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ProxyRawWebSocket(w, r, RawWebSocketProxyOptions{
			Dial: func(ctx context.Context) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp", upstreamAddr)
			},
			DialTimeout:    2 * time.Second,
			DialErrMsg:     "dial failed",
			UpstreamHost:   "localhost",
			UpstreamPath:   r.URL.Path,
			RelayHandshake: true,
			OnHandshakeResponse: func(statusCode int) {
				mu.Lock()
				statuses = append(statuses, statusCode)
				mu.Unlock()
			},
		})
	}))
	defer proxy.Close()
	proxyAddr := strings.TrimPrefix(proxy.URL, "http://")

	dialAndHandshake := func() (*http.Response, net.Conn, *bufio.Reader) {
		t.Helper()
		conn, err := net.DialTimeout("tcp", proxyAddr, 2*time.Second)
		if err != nil {
			t.Fatalf("dial proxy: %v", err)
		}
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		_, _ = io.WriteString(conn, "GET /ws HTTP/1.1\r\nHost: "+proxyAddr+"\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
		if err != nil {
			conn.Close()
			t.Fatalf("read response: %v", err)
		}
		return resp, conn, br
	}

	// First attempt receives 401 without hijacking, preserving headers/body and triggering callback.
	resp1, conn1, _ := dialAndHandshake()
	body1, _ := io.ReadAll(resp1.Body)
	resp1.Body.Close()
	conn1.Close()
	if resp1.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on first WS handshake, got %d", resp1.StatusCode)
	}
	if resp1.Header.Get("X-Auth-Status") != "stale" || string(body1) != "bad ticket" {
		t.Fatalf("unexpected 401 response header=%q body=%q", resp1.Header.Get("X-Auth-Status"), string(body1))
	}

	// Second attempt succeeds with 101 tunnel.
	resp2, conn2, br2 := dialAndHandshake()
	defer conn2.Close()
	if resp2.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected 101 on second WS handshake, got %d", resp2.StatusCode)
	}
	_, _ = io.WriteString(conn2, "ping\n")
	line, err := br2.ReadString('\n')
	if err != nil || line != "echo:ping\n" {
		t.Fatalf("unexpected tunnel echo: %q err=%v", line, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(statuses) != 2 || statuses[0] != http.StatusUnauthorized || statuses[1] != http.StatusSwitchingProtocols {
		t.Fatalf("unexpected OnHandshakeResponse statuses: %v", statuses)
	}
}

func TestWSConnWireBytesTracksExactFrameLengths(t *testing.T) {
	cRaw, sRaw := net.Pipe()
	defer cRaw.Close()
	defer sRaw.Close()

	cWS := NewWSConn(cRaw, bufio.NewReader(cRaw), true, "", false, 1<<20, kongproto.Principal{})
	sWS := NewWSConn(sRaw, bufio.NewReader(sRaw), false, "", false, 1<<20, kongproto.Principal{})

	errCh := make(chan error, 2)
	go func() {
		op, payload, err := sWS.ReadMessage()
		if err != nil {
			errCh <- err
			return
		}
		if op != WsOpText || string(payload) != "hello" {
			errCh <- errors.New("unexpected server text payload")
			return
		}
		errCh <- sWS.WriteBinary(bytes.Repeat([]byte("x"), 200))
	}()

	if err := cWS.WriteText([]byte("hello")); err != nil {
		t.Fatalf("client WriteText: %v", err)
	}
	op, payload, err := cWS.ReadMessage()
	if err != nil {
		t.Fatalf("client ReadMessage: %v", err)
	}
	if op != wsOpBinary || len(payload) != 200 {
		t.Fatalf("unexpected binary reply op=%d len=%d", op, len(payload))
	}
	if err := <-errCh; err != nil {
		t.Fatalf("server side error: %v", err)
	}

	cTx, cRx := cWS.WireBytes()
	sTx, sRx := sWS.WireBytes()
	// Client text frame: 2 header + 4 mask + 5 payload = 11 bytes.
	// Server binary frame (len=200): 2 header + 2 extended length + 200 payload = 204 bytes.
	if cTx != 11 || sRx != 11 {
		t.Fatalf("unexpected client->server wire bytes: cTx=%d sRx=%d (want 11)", cTx, sRx)
	}
	if sTx != 204 || cRx != 204 {
		t.Fatalf("unexpected server->client wire bytes: sTx=%d cRx=%d (want 204)", sTx, cRx)
	}
}

func TestClientLinkStats(t *testing.T) {
	cRaw, sRaw := net.Pipe()
	defer cRaw.Close()
	defer sRaw.Close()

	cWS := NewWSConn(cRaw, bufio.NewReader(cRaw), true, "", false, 1<<20, kongproto.Principal{})
	sWS := NewWSConn(sRaw, bufio.NewReader(sRaw), false, "", false, 1<<20, kongproto.Principal{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _ = sWS.ReadMessage()
	}()
	if err := cWS.WriteText([]byte("ping")); err != nil {
		t.Fatalf("WriteText: %v", err)
	}
	<-done

	cli := &Client{
		endpoint: "tailnet://mac-studio",
		ws:       cWS,
	}
	cli.connectedAtUnix.Store(1700000123000)

	// Zero socket counters fall back to WSConn wire bytes.
	st := cli.LinkStats()
	if st.Transport != "tailscale" || st.ConnectedAtMs != 1700000123000 {
		t.Fatalf("unexpected LinkStats metadata: %+v", st)
	}
	if st.TxBytes != 10 { // 2 + 4 + 4
		t.Fatalf("expected fallback WSConn TxBytes=10, got %d", st.TxBytes)
	}

	// Non-zero socket counters take precedence.
	cli.txBytes.Store(4096)
	cli.rxBytes.Store(8192)
	st2 := cli.LinkStats()
	if st2.TxBytes != 4096 || st2.RxBytes != 8192 {
		t.Fatalf("expected atomic socket counters 4096/8192, got %d/%d", st2.TxBytes, st2.RxBytes)
	}

	// wrapCountingConn / countingNetConn tracks Read and Write bytes directly onto Client counters.
	rawA, rawB := net.Pipe()
	defer rawA.Close()
	defer rawB.Close()
	c3 := &Client{endpoint: "ws://127.0.0.1:7633/ws"}
	cc := c3.wrapCountingConn(rawA)
	go func() {
		buf := make([]byte, 5)
		_, _ = io.ReadFull(rawB, buf)
		_, _ = rawB.Write([]byte("world!"))
	}()
	if _, err := cc.Write([]byte("hello")); err != nil {
		t.Fatalf("counting write: %v", err)
	}
	reply := make([]byte, 6)
	if _, err := io.ReadFull(cc, reply); err != nil {
		t.Fatalf("counting read: %v", err)
	}
	st3 := c3.LinkStats()
	if st3.TxBytes != 5 || st3.RxBytes != 6 {
		t.Fatalf("expected wrapped tx=5 rx=6, got tx=%d rx=%d", st3.TxBytes, st3.RxBytes)
	}
}
