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
	"testing"
	"time"
)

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
		if errors.Is(err, errors.ErrUnsupported) {
			t.Skip("irohp2p native library not built for this platform")
		}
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
		DirectAddrs: srvInfo.DirectAddrs,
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
