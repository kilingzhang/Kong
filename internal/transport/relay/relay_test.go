package relay

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestParseRelayURL(t *testing.T) {
	cfg, err := ParseURL("kong-relay://secret123@relay.example.com:8443?fp=sha256:" + strings.Repeat("a", 64))
	if err != nil {
		t.Fatalf("ParseURL kong-relay: %v", err)
	}
	if cfg.Kind != KindKongRelay || cfg.Token != "secret123" || cfg.Host != "relay.example.com:8443" || !cfg.UseTLS {
		t.Fatalf("unexpected kong-relay config: %+v", cfg)
	}

	if _, err := ParseURL("turn://alice:pass456@turn.example.com:3478"); err == nil {
		t.Fatalf("expected legacy turn:// scheme to be rejected")
	}

	if _, err := ParseURL("ftp://bad.example.com"); err == nil {
		t.Fatalf("expected invalid scheme error")
	}
}

func TestKongRelayEndToEndBytePipeAndAuth(t *testing.T) {
	srv := NewServer("super-secret-relay-token", nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	relayURL := strings.Replace(ts.URL, "http://", "kong-relay://super-secret-relay-token@", 1) + "?insecure=1"
	cfg, err := ParseURL(relayURL)
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}

	hostCtx, cancelHost := context.WithCancel(context.Background())
	defer cancelHost()
	ready := make(chan struct{})
	go func() {
		_ = RunHostSession(hostCtx, cfg, "hostid:1111222233334444", func() {
			close(ready)
		}, func(conn net.Conn) {
			defer conn.Close()
			buf := make([]byte, 128)
			n, err := conn.Read(buf)
			if err != nil && err != io.EOF {
				return
			}
			_, _ = conn.Write(append([]byte("relayed:"), buf[:n]...))
		})
	}()

	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatalf("relay host registration timed out")
	}

	// 1. Valid token -> dials host and exchanges opaque bytes cleanly.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cConn, err := DialKongRelay(ctx, cfg, "hostid:1111222233334444")
	if err != nil {
		t.Fatalf("DialKongRelay valid: %v", err)
	}
	defer cConn.Close()
	if _, err := cConn.Write([]byte("ciphertext-payload")); err != nil {
		t.Fatalf("write relayed: %v", err)
	}
	reply := make([]byte, 128)
	n, err := cConn.Read(reply)
	if err != nil && err != io.EOF {
		t.Fatalf("read relayed: %v", err)
	}
	if !bytes.Equal(reply[:n], []byte("relayed:ciphertext-payload")) {
		t.Fatalf("unexpected relay reply: %q", string(reply[:n]))
	}

	// 2. Wrong relay token MUST fail with 401.
	badCfg := cfg
	badCfg.Token = "wrong-token"
	if badConn, err := DialKongRelay(ctx, badCfg, "hostid:1111222233334444"); err == nil {
		badConn.Close()
		t.Fatalf("expected invalid relay token to fail")
	}

	// 3. Unknown host_id MUST fail.
	if badConn, err := DialKongRelay(ctx, cfg, "hostid:9999999999999999"); err == nil {
		badConn.Close()
		t.Fatalf("expected unregistered host_id to fail")
	}
}

func TestRelayNetConnWriteDeadline(t *testing.T) {
	srv := NewServer("tok", nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	relayURL := strings.Replace(ts.URL, "http://", "kong-relay://tok@", 1) + "?insecure=1"
	cfg, err := ParseURL(relayURL)
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}

	hostCtx, hostCancel := context.WithCancel(context.Background())
	defer hostCancel()
	ready := make(chan struct{})
	go func() {
		_ = RunHostSession(hostCtx, cfg, "hostid:deadbeef", func() {
			select {
			case <-ready:
			default:
				close(ready)
			}
		}, func(conn net.Conn) {
			defer conn.Close()
			buf := make([]byte, 64)
			_, _ = conn.Read(buf)
		})
	}()
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatalf("relay host registration timed out")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cConn, err := DialKongRelay(ctx, cfg, "hostid:deadbeef")
	if err != nil {
		t.Fatalf("DialKongRelay: %v", err)
	}
	defer cConn.Close()

	// An already-expired write deadline must immediately fail with os.ErrDeadlineExceeded.
	if err := cConn.SetWriteDeadline(time.Now().Add(-10 * time.Millisecond)); err != nil {
		t.Fatalf("SetWriteDeadline: %v", err)
	}
	if _, err := cConn.Write([]byte("blocked")); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Write with past deadline: got %v, want os.ErrDeadlineExceeded", err)
	}

	// Clearing the deadline allows writes to succeed again.
	if err := cConn.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatalf("clear SetWriteDeadline: %v", err)
	}
	if _, err := cConn.Write([]byte("ok")); err != nil {
		t.Fatalf("Write after clearing deadline: %v", err)
	}
}

func TestKongRelayDeadHostPingAndStaleSendAcceptEvictionAndLargeSplice(t *testing.T) {
	srv := NewServer("tok", nil)
	srv.hostPingInterval = 25 * time.Millisecond
	srv.hostPingTimeout = 25 * time.Millisecond
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Half-open registered host that never runs a read loop gets evicted by ping timeout.
	relayURL := strings.Replace(ts.URL, "http://", "kong-relay://tok@", 1) + "?insecure=1"
	cfg, err := ParseURL(relayURL)
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}
	hostID := "hostid:dead-ping"
	wsURL := strings.Replace(ts.URL, "http://", "ws://", 1) + "/relay/host?host_id=" + hostID
	ws, _, err := websocket.Dial(context.Background(), wsURL, relayDialOptions(cfg))
	if err != nil {
		t.Fatalf("Dial host: %v", err)
	}
	defer ws.CloseNow()

	evicted := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		_, exists := srv.hosts[hostID]
		srv.mu.Unlock()
		if !exists {
			evicted = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !evicted {
		t.Fatalf("expected unreadable half-open host %s to be evicted via ping timeout", hostID)
	}

	// 2. Active host + large 128KB direct-splice round-trip.
	hostCtx, cancelHost := context.WithCancel(context.Background())
	defer cancelHost()
	ready := make(chan struct{})
	go func() {
		_ = RunHostSession(hostCtx, cfg, "hostid:splice-ok", func() {
			select {
			case <-ready:
			default:
				close(ready)
			}
		}, func(conn net.Conn) {
			defer conn.Close()
			_, _ = io.Copy(conn, conn)
		})
	}()
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("host ready timeout")
	}

	dCtx, dCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dCancel()
	cConn, err := DialKongRelay(dCtx, cfg, "hostid:splice-ok")
	if err != nil {
		t.Fatalf("DialKongRelay: %v", err)
	}
	defer cConn.Close()
	payload := bytes.Repeat([]byte("kong-relay-splice-"), 8192)
	errCh := make(chan error, 1)
	go func() {
		_, wErr := cConn.Write(payload)
		if uc, ok := cConn.(interface{ CloseWrite() error }); ok {
			_ = uc.CloseWrite()
		}
		errCh <- wErr
	}()
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(cConn, got); err != nil {
		t.Fatalf("ReadFull spliced payload: %v", err)
	}
	if wErr := <-errCh; wErr != nil {
		t.Fatalf("Write payload: %v", wErr)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("spliced 128KB payload mismatch")
	}

	// 3. Failed sendAccept evicts the stale registered host immediately.
	staleWS, _, err := websocket.Dial(context.Background(), strings.Replace(ts.URL, "http://", "ws://", 1)+"/relay/host?host_id=hostid:tmp-unused", relayDialOptions(cfg))
	if err != nil {
		t.Fatalf("Dial stale WS: %v", err)
	}
	_ = staleWS.CloseNow()
	srv.mu.Lock()
	srv.hosts["hostid:stale-accept"] = &registeredHost{
		hostID: "hostid:stale-accept",
		ws:     staleWS,
		closed: make(chan struct{}),
	}
	srv.mu.Unlock()
	if dConn, dErr := DialKongRelay(dCtx, cfg, "hostid:stale-accept"); dErr == nil {
		defer dConn.Close()
		var buf [16]byte
		if _, rErr := dConn.Read(buf[:]); rErr == nil {
			t.Fatal("expected stale host conn read to fail after sendAccept error")
		}
	}
	srv.mu.Lock()
	_, stillExists := srv.hosts["hostid:stale-accept"]
	srv.mu.Unlock()
	if stillExists {
		t.Fatal("expected failed sendAccept to evict hostid:stale-accept")
	}
}
