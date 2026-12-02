package kongrpc

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/portfwd"
)

type priorityRecordConn struct {
	net.Conn
	priority *atomic.Int64
}

func (c *priorityRecordConn) SetPriority(p int) error {
	c.priority.Store(int64(p))
	return nil
}

func (c *priorityRecordConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func TestOpenPortForwardTunnelDirectAndMeshRoutes(t *testing.T) {
	var seenMu sync.Mutex
	var seenPath, seenTicket, seenHost, seenPort, seenAuth string
	var gotPriority atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMu.Lock()
		seenPath = r.URL.Path
		seenTicket = r.URL.Query().Get("ticket")
		seenHost = r.URL.Query().Get("target_host")
		seenPort = r.URL.Query().Get("target_port")
		seenAuth = r.Header.Get("Authorization")
		seenMu.Unlock()

		if seenTicket == "bad-ticket" {
			http.Error(w, "invalid ticket", http.StatusForbidden)
			return
		}
		conn, err := portfwd.ServeUpgrade(w, r)
		if err != nil {
			return
		}
		defer conn.Close()
		all, _ := io.ReadAll(conn)
		_, _ = conn.Write(append([]byte("srv:"), all...))
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	cli := &Client{
		endpoint: "http://" + addr,
		opts: ClientOptions{
			BearerToken: "secret-tok",
			CustomDial: func(ctx context.Context) (net.Conn, error) {
				raw, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", addr)
				if err != nil {
					return nil, err
				}
				return &priorityRecordConn{Conn: raw, priority: &gotPriority}, nil
			},
		},
		status: kongproto.ServerStatus{HostID: "host-self"},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// 1. Empty nodeID dials /api/portfwd/tunnel directly and applies interactive priority.
	c1, err := OpenPortForwardTunnel(ctx, cli, "", "127.0.0.1", 5432, "tkt-1")
	if err != nil {
		t.Fatalf("OpenPortForwardTunnel local: %v", err)
	}
	if _, err := io.WriteString(c1, "ping"); err != nil {
		t.Fatal(err)
	}
	if cw, ok := c1.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
	resp, err := io.ReadAll(c1)
	_ = c1.Close()
	if err != nil || string(resp) != "srv:ping" {
		t.Fatalf("tunnel roundtrip = (%q, %v), want srv:ping", string(resp), err)
	}
	if gotPriority.Load() != int64(meshconn.IrohStreamPriorityInteractive) {
		t.Fatalf("stream priority = %d, want %d", gotPriority.Load(), meshconn.IrohStreamPriorityInteractive)
	}
	seenMu.Lock()
	if seenPath != "/api/portfwd/tunnel" || seenTicket != "tkt-1" || seenHost != "127.0.0.1" || seenPort != "5432" || seenAuth != "Bearer secret-tok" {
		seenMu.Unlock()
		t.Fatalf("unexpected direct request metadata: path=%q ticket=%q host=%q port=%q auth=%q", seenPath, seenTicket, seenHost, seenPort, seenAuth)
	}
	seenMu.Unlock()

	// 2. Remote nodeID routes through /api/mesh/node/<nodeID>/api/portfwd/tunnel.
	c2, err := OpenPortForwardTunnel(ctx, cli, "node-b", "192.168.1.50", 6379, "tkt-2")
	if err != nil {
		t.Fatalf("OpenPortForwardTunnel remote: %v", err)
	}
	_ = c2.Close()
	seenMu.Lock()
	if seenPath != "/api/mesh/node/node-b/api/portfwd/tunnel" || seenHost != "192.168.1.50" || seenPort != "6379" {
		seenMu.Unlock()
		t.Fatalf("unexpected remote request metadata: path=%q host=%q port=%q", seenPath, seenHost, seenPort)
	}
	seenMu.Unlock()

	// 3. Matching ServerHostID resolves locally without mesh proxy prefix.
	c3, err := OpenPortForwardTunnel(ctx, cli, "host-self", "::1", 8080, "tkt-3")
	if err != nil {
		t.Fatalf("OpenPortForwardTunnel self hostID: %v", err)
	}
	_ = c3.Close()
	seenMu.Lock()
	if seenPath != "/api/portfwd/tunnel" {
		seenMu.Unlock()
		t.Fatalf("expected direct path for own hostID, got %q", seenPath)
	}
	seenMu.Unlock()

	// 4. Rejects non-101 error and disallowed targets before dialing.
	if _, err := OpenPortForwardTunnel(ctx, cli, "", "127.0.0.1", 5432, "bad-ticket"); err == nil {
		t.Fatal("expected HTTP 403 tunnel error")
	}
	if _, err := OpenPortForwardTunnel(ctx, cli, "", "169.254.169.254", 80, "tkt"); err == nil {
		t.Fatal("expected metadata IP to be rejected")
	}
	if _, err := OpenPortForwardTunnel(ctx, nil, "", "127.0.0.1", 80, "tkt"); err == nil {
		t.Fatal("expected nil client to fail")
	}
}

func TestPortForwardRPCsAndDialFunc(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/control", func(w http.ResponseWriter, r *http.Request) {
		ws, err := UpgradeWebSocketWithOptions(w, r, WsUpgradeOptions{
			AllowedSubprotocols: []string{kongproto.ControlProtocol},
		})
		if err != nil {
			return
		}
		defer ws.ForceClose()
		_, _, err = ws.ReadMessage()
		if err != nil {
			return
		}
		welcome, _ := json.Marshal(kongproto.WelcomeMessage{
			Type:        "welcome",
			APIRevision: kongproto.CurrentAPIRevision,
			Client:      &kongproto.WelcomeClient{ID: "cli-1", ReconnectToken: "rt-1"},
		})
		_ = ws.WriteText(welcome)

		for {
			_, raw, rErr := ws.ReadMessage()
			if rErr != nil {
				return
			}
			var req kongproto.RequestMessage
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			var payload any
			switch req.Method {
			case "portfwd.ticket":
				payload = kongproto.PortForwardTicket{
					Ticket:      "tkt-rpc-1",
					TargetHost:  "127.0.0.1",
					TargetPort:  9000,
					ExpiresAtMs: time.Now().Add(15 * time.Second).UnixMilli(),
				}
			case "portfwd.list":
				payload = []kongproto.PortForwardRuleStatus{{
					RuleID: "r1", LocalAddr: "127.0.0.1:9000", TargetHost: "127.0.0.1", TargetPort: 9000,
				}}
			case "portfwd.open":
				payload = kongproto.PortForwardRuleStatus{
					RuleID: "r1", LocalAddr: "127.0.0.1:9000", TargetHost: "127.0.0.1", TargetPort: 9000,
				}
			case "portfwd.close":
				payload = map[string]bool{"ok": true}
			}
			b, _ := json.Marshal(payload)
			resp, _ := json.Marshal(kongproto.ResponseMessage{
				Type:    "response",
				ID:      req.ID,
				Seq:     1,
				Payload: b,
			})
			_ = ws.WriteText(resp)
		}
	})
	mux.HandleFunc("/api/mesh/node/node-b/api/portfwd/tunnel", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ticket") != "tkt-rpc-1" {
			http.Error(w, "bad ticket", http.StatusForbidden)
			return
		}
		conn, err := portfwd.ServeUpgrade(w, r)
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(conn, conn)
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cli, err := ConnectControl(ctx, ClientOptions{
		Endpoint:          ts.URL,
		KeepAliveInterval: -1,
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer cli.Close(ctx)

	opened, err := cli.PortForwardOpen(ctx, kongproto.PortForwardSpec{
		RuleID: "r1", TargetHost: "127.0.0.1", TargetPort: 9000, NodeID: "node-b",
	})
	if err != nil || opened.RuleID != "r1" {
		t.Fatalf("PortForwardOpen = (%+v, %v)", opened, err)
	}
	list, err := cli.PortForwardList(ctx, "")
	if err != nil || len(list) != 1 || list[0].RuleID != "r1" {
		t.Fatalf("PortForwardList = (%+v, %v)", list, err)
	}

	dialFn := PortForwardDialFunc(cli)
	conn, err := dialFn(ctx, kongproto.PortForwardSpec{
		NodeID:     "node-b",
		TargetHost: "127.0.0.1",
		TargetPort: 9000,
	})
	if err != nil {
		t.Fatalf("PortForwardDialFunc: %v", err)
	}
	_, _ = io.WriteString(conn, "hello-dial")
	if cw, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
	got, err := io.ReadAll(conn)
	_ = conn.Close()
	if err != nil || string(got) != "hello-dial" {
		t.Fatalf("dialFn echo = (%q, %v), want hello-dial", string(got), err)
	}

	if err := cli.PortForwardClose(ctx, "r1"); err != nil {
		t.Fatalf("PortForwardClose: %v", err)
	}
}
