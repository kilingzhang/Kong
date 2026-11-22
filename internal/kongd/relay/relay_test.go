package relay

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
