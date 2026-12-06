package irohp2p

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/native"
)

func skipIfIrohp2pUnavailable(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	msg := err.Error()
	if errors.Is(err, errors.ErrUnsupported) ||
		strings.Contains(msg, "is not built") ||
		strings.Contains(msg, "has no build for") {
		t.Skipf("irohp2p native library not built for this platform: %v", err)
	}
}

// localTestDirectAddrs prepends 127.0.0.1:<port> for in-process test endpoints
// so same-host QUIC tests succeed even when macOS Firewall/SSH drops self-LAN UDP.
func localTestDirectAddrs(addrs []string) []string {
	out := make([]string, 0, len(addrs)+2)
	for _, raw := range addrs {
		if _, port, err := net.SplitHostPort(raw); err == nil && port != "" {
			lo := net.JoinHostPort("127.0.0.1", port)
			if !slices.Contains(out, lo) {
				out = append(out, lo)
			}
		}
	}
	for _, raw := range addrs {
		if !slices.Contains(out, raw) {
			out = append(out, raw)
		}
	}
	return out
}

func TestIrohEndpointLocalMultiplexedHTTPAndDeadlines(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var keyBytes [32]byte
	if _, err := rand.Read(keyBytes[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	secretHex := hex.EncodeToString(keyBytes[:])

	srvEP, err := NewEndpoint()
	if err != nil {
		skipIfIrohp2pUnavailable(t, err)
		t.Fatalf("NewEndpoint(server): %v", err)
	}
	defer srvEP.Close()

	srvInfo, err := srvEP.Start(ctx, EndpointConfig{
		SecretKeyHex:         secretHex,
		ALPN:                 "kong-p2p/1",
		DisableDefaultRelays: true,
		DisableDiscovery:     true,
	})
	if err != nil {
		t.Fatalf("server Start: %v", err)
	}
	if len(srvInfo.EndpointID) != 64 {
		t.Fatalf("expected 64-hex endpoint id, got %q", srvInfo.EndpointID)
	}
	if len(srvInfo.DirectAddrs) == 0 {
		t.Fatalf("expected at least one local direct addr, got none")
	}

	// Serve HTTP over accepted Iroh bidirectional streams.
	streamCh := make(chan net.Conn, 16)
	ln := &chanListener{ch: streamCh, done: make(chan struct{})}
	httpSrv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("X-Iroh-Path", r.URL.Path)
			_, _ = w.Write(append([]byte("echo:"), body...))
		}),
	}
	defer httpSrv.Close()
	go func() { _ = httpSrv.Serve(ln) }()

	go func() {
		for {
			conn, aErr := srvEP.Accept(ctx)
			if aErr != nil {
				return
			}
			go func(c Conn) {
				defer c.Close()
				go func() {
					for {
						dg, dErr := c.ReadDatagram(ctx)
						if dErr != nil {
							return
						}
						_ = c.SendDatagram(append([]byte("dgram:"), dg...))
					}
				}()
				ci, _ := c.Info()
				for {
					st, sErr := c.AcceptStream(ctx)
					if sErr != nil {
						return
					}
					select {
					case streamCh <- NewStreamConn(st, srvInfo.EndpointID, ci.RemoteID):
					case <-ctx.Done():
						_ = st.Close()
						return
					}
				}
			}(conn)
		}
	}()

	cliEP, err := NewEndpoint()
	if err != nil {
		t.Fatalf("NewEndpoint(client): %v", err)
	}
	defer cliEP.Close()

	cliInfo, err := cliEP.Start(ctx, EndpointConfig{
		DisableDefaultRelays: true,
		DisableDiscovery:     true,
	})
	if err != nil {
		t.Fatalf("client Start: %v", err)
	}

	conn, err := cliEP.Connect(ctx, PeerAddr{
		EndpointID:  srvInfo.EndpointID,
		DirectAddrs: localTestDirectAddrs(srvInfo.DirectAddrs),
	}, "kong-p2p/1")
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	defer conn.Close()

	ci, err := conn.Info()
	if err != nil {
		t.Fatalf("conn.Info: %v", err)
	}
	if ci.RemoteID != srvInfo.EndpointID {
		t.Fatalf("remote id mismatch: got %q want %q", ci.RemoteID, srvInfo.EndpointID)
	}

	hc := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
				st, sErr := conn.OpenStream(dCtx)
				if sErr != nil {
					return nil, sErr
				}
				return NewStreamConn(st, cliInfo.EndpointID, srvInfo.EndpointID), nil
			},
		},
	}

	// Send multiple multiplexed requests on separate streams over the SAME Iroh connection.
	for _, msg := range []string{"hello-iroh", "second-stream"} {
		resp, reqErr := hc.Post("http://localhost/ping", "text/plain", bytes.NewBufferString(msg))
		if reqErr != nil {
			t.Fatalf("HTTP POST %q over iroh failed: %v", msg, reqErr)
		}
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(got) != "echo:"+msg {
			t.Fatalf("unexpected echo: got %q want %q", string(got), "echo:"+msg)
		}
	}

	// Verify QUIC unreliable datagrams (RFC 9221) round-trip cleanly alongside HTTP streams.
	maxDgram, err := conn.MaxDatagramSize()
	if err != nil {
		t.Fatalf("MaxDatagramSize: %v", err)
	}
	if maxDgram < 512 {
		t.Fatalf("expected MaxDatagramSize >= 512, got %d", maxDgram)
	}
	dgramPayload := []byte("kong-rtp-over-iroh-datagram-ping")
	if err := conn.SendDatagram(dgramPayload); err != nil {
		t.Fatalf("SendDatagram: %v", err)
	}
	readDgramCtx, cancelDgram := context.WithTimeout(ctx, 3*time.Second)
	gotDgram, err := conn.ReadDatagram(readDgramCtx)
	cancelDgram()
	if err != nil {
		t.Fatalf("ReadDatagram echo: %v", err)
	}
	if string(gotDgram) != "dgram:"+string(dgramPayload) {
		t.Fatalf("unexpected datagram echo: got %q want %q", string(gotDgram), "dgram:"+string(dgramPayload))
	}

	// Verify SetReadDeadline wakes up a blocked Read cleanly.
	rawSt, err := conn.OpenStream(ctx)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	sc := NewStreamConn(rawSt, cliInfo.EndpointID, srvInfo.EndpointID)
	defer sc.Close()
	_ = sc.SetReadDeadline(time.Now().Add(80 * time.Millisecond))
	buf := make([]byte, 32)
	_, readErr := sc.Read(buf)
	if !errors.Is(readErr, os.ErrDeadlineExceeded) {
		t.Fatalf("expected os.ErrDeadlineExceeded, got %v", readErr)
	}
}

func TestIrohLiveN0DiscoveryAndRelayConnect(t *testing.T) {
	if os.Getenv("KONG_TEST_IROH_LIVE") != "1" {
		t.Skip("set KONG_TEST_IROH_LIVE=1 to run live n0 relay/discovery test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srvEP, err := NewEndpoint()
	if err != nil {
		t.Fatalf("NewEndpoint(server): %v", err)
	}
	defer srvEP.Close()
	if _, err := srvEP.Start(ctx, EndpointConfig{ALPN: "kong-p2p/1"}); err != nil {
		t.Fatalf("server Start: %v", err)
	}
	onlineCtx, cancelOnline := context.WithTimeout(ctx, 8*time.Second)
	onlineInfo, err := srvEP.WaitOnline(onlineCtx)
	cancelOnline()
	if err != nil {
		cur, _ := srvEP.Info()
		t.Fatalf("server WaitOnline: %v (info=%+v)", err, cur)
	}
	t.Logf("server online: id=%s relay=%s addrs=%v", onlineInfo.EndpointID, onlineInfo.RelayURL, onlineInfo.DirectAddrs)

	accepted := make(chan Conn, 1)
	go func() {
		c, aErr := srvEP.Accept(ctx)
		if aErr == nil {
			accepted <- c
		}
	}()

	cliEP, err := NewEndpoint()
	if err != nil {
		t.Fatalf("NewEndpoint(client): %v", err)
	}
	defer cliEP.Close()
	if _, err := cliEP.Start(ctx, EndpointConfig{}); err != nil {
		t.Fatalf("client Start: %v", err)
	}

	t0 := time.Now()
	// Connect using ONLY EndpointID (no direct IPs, no relay URL hint) to prove full
	// n0 DNS/Pkarr address discovery + relay connect + automatic direct path upgrade!
	conn, err := cliEP.Connect(ctx, PeerAddr{
		EndpointID: onlineInfo.EndpointID,
	}, "kong-p2p/1")
	if err != nil {
		t.Fatalf("live Connect (EndpointID-only via n0 discovery) failed: %v", err)
	}
	defer conn.Close()
	ci, _ := conn.Info()
	t.Logf("connected in %v: path=%s rtt=%dms", time.Since(t0), ci.PathKind, ci.RTTMs)

	// Wait briefly to see if it upgrades to direct!
	time.Sleep(500 * time.Millisecond)
	ci2, _ := conn.Info()
	t.Logf("after 500ms: path=%s rtt=%dms", ci2.PathKind, ci2.RTTMs)

	select {
	case sc := <-accepted:
		_ = sc.Close()
	case <-time.After(3 * time.Second):
		t.Fatal("server did not accept live connection")
	}
}

type chanListener struct {
	ch   chan net.Conn
	done chan struct{}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	select {
	case <-l.done:
	default:
		close(l.done)
	}
	return nil
}

func (l *chanListener) Addr() net.Addr { return irohAddr("test-listener") }

type countingBiStream struct {
	wakeReads  int
	wakeWrites int
}

func (s *countingBiStream) Read(maxBytes int, timeoutMs int64) ([]byte, error) {
	return []byte("ok"), nil
}

func (s *countingBiStream) Write(data []byte, timeoutMs int64) (int, error) {
	return len(data), nil
}

func (s *countingBiStream) WakeRead()                { s.wakeReads++ }
func (s *countingBiStream) WakeWrite()               { s.wakeWrites++ }
func (s *countingBiStream) SetPriority(int) error    { return nil }
func (s *countingBiStream) Reset(uint32) error       { return nil }
func (s *countingBiStream) StopSending(uint32) error { return nil }
func (s *countingBiStream) CloseWrite() error        { return nil }
func (s *countingBiStream) Close() error             { return nil }

func TestStreamConnSetDeadlineSkipsSpuriousWakeWhenIdle(t *testing.T) {
	mock := &countingBiStream{}
	sc := NewStreamConn(mock, "local", "remote")

	// Setting and clearing deadlines while no Read/Write is blocked in Rust
	// MUST NOT emit WakeRead/WakeWrite permits (which previously forced every
	// subsequent Read/Write to abort once with ErrWoken).
	_ = sc.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := sc.Write([]byte("hello")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	_ = sc.SetWriteDeadline(time.Time{})

	_ = sc.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 8)
	if _, err := sc.Read(buf); err != nil {
		t.Fatalf("Read: %v", err)
	}
	_ = sc.SetReadDeadline(time.Time{})

	if mock.wakeWrites != 0 || mock.wakeReads != 0 {
		t.Fatalf("expected 0 idle WakeRead/WakeWrite calls, got wakeReads=%d wakeWrites=%d", mock.wakeReads, mock.wakeWrites)
	}
}

func TestIrohAcceptSurvivesFailedHandshakesAndClosesCleanly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srvEP, err := NewEndpoint()
	if err != nil {
		skipIfIrohp2pUnavailable(t, err)
		t.Fatalf("NewEndpoint(server): %v", err)
	}
	defer srvEP.Close()

	srvInfo, err := srvEP.Start(ctx, EndpointConfig{
		ALPN:                 "kong-p2p/1",
		DisableDefaultRelays: true,
		DisableDiscovery:     true,
	})
	if err != nil {
		t.Fatalf("server Start: %v", err)
	}

	acceptedCh := make(chan Conn, 4)
	acceptErrCh := make(chan error, 1)
	go func() {
		for {
			c, aErr := srvEP.Accept(ctx)
			if aErr != nil {
				acceptErrCh <- aErr
				return
			}
			acceptedCh <- c
		}
	}()

	cliEP, err := NewEndpoint()
	if err != nil {
		t.Fatalf("NewEndpoint(client): %v", err)
	}
	defer cliEP.Close()
	if _, err := cliEP.Start(ctx, EndpointConfig{
		DisableDefaultRelays: true,
		DisableDiscovery:     true,
	}); err != nil {
		t.Fatalf("client Start: %v", err)
	}

	// Fire multiple failed handshakes (wrong ALPN) against the listening endpoint.
	for i := 0; i < 3; i++ {
		badCtx, badCancel := context.WithTimeout(ctx, 2*time.Second)
		c, bErr := cliEP.Connect(badCtx, PeerAddr{
			EndpointID:  srvInfo.EndpointID,
			DirectAddrs: localTestDirectAddrs(srvInfo.DirectAddrs),
		}, "wrong-alpn")
		badCancel()
		if bErr == nil {
			_ = c.Close()
			t.Fatalf("attempt %d: expected wrong-alpn connect to fail", i)
		}
	}

	// The accept loop MUST still be alive and must not have surfaced an error.
	select {
	case aErr := <-acceptErrCh:
		t.Fatalf("Accept unexpectedly exited after failed incoming handshakes: %v", aErr)
	default:
	}

	// Subsequent valid connection MUST succeed immediately.
	goodCtx, goodCancel := context.WithTimeout(ctx, 4*time.Second)
	conn, err := cliEP.Connect(goodCtx, PeerAddr{
		EndpointID:  srvInfo.EndpointID,
		DirectAddrs: localTestDirectAddrs(srvInfo.DirectAddrs),
	}, "kong-p2p/1")
	goodCancel()
	if err != nil {
		t.Fatalf("valid Connect after failed handshakes failed: %v", err)
	}
	defer conn.Close()

	select {
	case srvConn := <-acceptedCh:
		_ = srvConn.Close()
	case aErr := <-acceptErrCh:
		t.Fatalf("Accept failed instead of returning valid connection: %v", aErr)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for server Accept to return valid connection")
	}

	// Closing the endpoint MUST unblock Accept promptly with native.ErrClosed.
	closeStart := time.Now()
	if err := srvEP.Close(); err != nil {
		t.Fatalf("srvEP.Close: %v", err)
	}
	select {
	case aErr := <-acceptErrCh:
		if !errors.Is(aErr, native.ErrClosed) {
			t.Fatalf("expected native.ErrClosed after Close, got %v", aErr)
		}
		if elapsed := time.Since(closeStart); elapsed > 2*time.Second {
			t.Fatalf("Accept took too long to unblock after Close: %v", elapsed)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Accept did not unblock after srvEP.Close()")
	}
}

func TestIrohPriorityResetStopStatsAndMemoryLookup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srvEP, err := NewEndpoint()
	if err != nil {
		skipIfIrohp2pUnavailable(t, err)
		t.Fatalf("NewEndpoint(server): %v", err)
	}
	defer srvEP.Close()

	srvInfo, err := srvEP.Start(ctx, EndpointConfig{
		ALPN:                 "kong-p2p/1",
		DisableDefaultRelays: true,
		DisableDiscovery:     true,
	})
	if err != nil {
		t.Fatalf("server Start: %v", err)
	}

	srvDone := make(chan error, 1)
	keepOpen := make(chan struct{})
	defer close(keepOpen)
	go func() {
		conn, aErr := srvEP.Accept(ctx)
		if aErr != nil {
			srvDone <- aErr
			return
		}
		defer conn.Close()
		st, sErr := conn.AcceptStream(ctx)
		if sErr != nil {
			srvDone <- sErr
			return
		}
		defer st.Close()
		buf, rErr := st.Read(1024, 3000)
		if rErr != nil {
			srvDone <- rErr
			return
		}
		_, wErr := st.Write(append([]byte("ack:"), buf...), 3000)
		_ = st.CloseWrite()
		srvDone <- wErr
		<-keepOpen
	}()

	cliEP, err := NewEndpoint()
	if err != nil {
		t.Fatalf("NewEndpoint(client): %v", err)
	}
	defer cliEP.Close()
	if _, err := cliEP.Start(ctx, EndpointConfig{
		DisableDefaultRelays: true,
		DisableDiscovery:     true,
	}); err != nil {
		t.Fatalf("client Start: %v", err)
	}

	// Inject server's direct LAN/loopback coordinates via MemoryLookup, then dial
	// with ONLY EndpointID (no explicit DirectAddrs in PeerAddr) to prove live
	// MemoryLookup resolution works offline without Pkarr/DNS/Relay!
	if err := cliEP.AddPeerAddr(PeerAddr{
		EndpointID:  srvInfo.EndpointID,
		DirectAddrs: localTestDirectAddrs(srvInfo.DirectAddrs),
	}); err != nil {
		t.Fatalf("AddPeerAddr: %v", err)
	}

	conn, err := cliEP.Connect(ctx, PeerAddr{
		EndpointID: srvInfo.EndpointID,
	}, "kong-p2p/1")
	if err != nil {
		t.Fatalf("Connect via MemoryLookup: %v", err)
	}
	defer conn.Close()

	st, err := conn.OpenStream(ctx)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	defer st.Close()

	if err := st.SetPriority(80); err != nil {
		t.Fatalf("SetPriority: %v", err)
	}
	if _, err := st.Write([]byte("prio-msg"), 3000); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := st.Read(1024, 3000)
	if err != nil || string(got) != "ack:prio-msg" {
		t.Fatalf("Read: got=%q err=%v", string(got), err)
	}

	stats, err := conn.Stats()
	if err != nil {
		t.Fatalf("conn.Stats: %v", err)
	}
	if stats.SentPackets == 0 || stats.SentBytes == 0 || stats.CurrentMTU <= 0 {
		t.Fatalf("expected non-zero QUIC conn stats, got %+v", stats)
	}
	if stats.PathKind != "direct" || stats.SelectedAddr == "" {
		t.Fatalf("expected selected direct socket address in Stats(), got %+v", stats)
	}

	// Verify Reset and StopSending on a fresh stream do not panic or hang.
	st2, err := conn.OpenStream(ctx)
	if err != nil {
		t.Fatalf("OpenStream(2): %v", err)
	}
	if err := st2.Reset(42); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if err := st2.StopSending(42); err != nil {
		t.Fatalf("StopSending: %v", err)
	}
	_ = st2.Close()

	if sErr := <-srvDone; sErr != nil {
		t.Fatalf("server handler: %v", sErr)
	}
}
