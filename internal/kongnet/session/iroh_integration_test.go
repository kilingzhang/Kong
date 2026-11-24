package session

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"kong/internal/irohp2p"
)

// localLoopbackDirectAddrs prepends 127.0.0.1:<port> for in-process Iroh QUIC
// tests so same-host dials succeed when macOS Firewall/SSH drops self-LAN UDP.
func localLoopbackDirectAddrs(addrs []string) []string {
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

func TestSessionOverLiveIrohQUIC(t *testing.T) {
	srvEP, err := irohp2p.NewEndpoint()
	if err != nil {
		t.Skipf("irohp2p native unavailable: %v", err)
	}
	defer srvEP.Close()
	cliEP, err := irohp2p.NewEndpoint()
	if err != nil {
		t.Fatalf("NewEndpoint client: %v", err)
	}
	defer cliEP.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	srvInfo, err := srvEP.Start(ctx, irohp2p.EndpointConfig{
		ALPN:                 ALPN,
		DisableDefaultRelays: true,
		DisableDiscovery:     true,
	})
	if err != nil {
		t.Fatalf("srvEP.Start: %v", err)
	}
	if _, err := cliEP.Start(ctx, irohp2p.EndpointConfig{
		ALPN:                 ALPN,
		DisableDefaultRelays: true,
		DisableDiscovery:     true,
	}); err != nil {
		t.Fatalf("cliEP.Start: %v", err)
	}

	serverReady := make(chan *Session, 1)
	go func() {
		conn, aErr := srvEP.Accept(ctx)
		if aErr != nil {
			return
		}
		sess := NewSession(NewIrohMux(conn), Options{})
		sess.RegisterHandler("echo.binary", func(_ context.Context, req RequestContext) ResponseResult {
			data, rErr := io.ReadAll(req.Body)
			if rErr != nil {
				return ResponseResult{Status: 500, ErrorMessage: rErr.Error()}
			}
			meta, _ := json.Marshal(map[string]any{"len": len(data)})
			return ResponseResult{Status: 200, Meta: meta, BodyBytes: data}
		})
		sess.StartServer()
		serverReady <- sess
	}()

	cliConn, err := cliEP.Connect(ctx, irohp2p.PeerAddr{
		EndpointID:  srvInfo.EndpointID,
		DirectAddrs: localLoopbackDirectAddrs(srvInfo.DirectAddrs),
	}, ALPN)
	if err != nil {
		t.Fatalf("cliEP.Connect: %v", err)
	}
	cliSess := NewSession(NewIrohMux(cliConn), Options{})
	defer cliSess.Close()

	if err := cliSess.StartClient(ctx, "live-client"); err != nil {
		t.Fatalf("StartClient over Iroh QUIC: %v", err)
	}
	srvSess := <-serverReady
	defer srvSess.Close()

	payload := bytes.Repeat([]byte("KONGNET-IROH-QUIC-"), 4096)
	hdr, respBody, err := cliSess.Invoke(ctx, RequestHeader{
		Method:     "echo.binary",
		Priority:   PriorityBulk,
		BodyLength: int64(len(payload)),
	}, bytes.NewReader(payload))
	if err != nil || hdr.Status != 200 {
		t.Fatalf("Invoke over Iroh QUIC failed: hdr=%+v err=%v", hdr, err)
	}
	if !bytes.Equal(respBody, payload) {
		t.Fatalf("payload mismatch: got %d want %d", len(respBody), len(payload))
	}
	if st, ok := cliSess.Stats(); !ok || st.CurrentMTU < 1200 {
		t.Fatalf("unexpected live Iroh session stats: ok=%v stats=%+v", ok, st)
	}
}
