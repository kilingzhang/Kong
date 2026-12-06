//go:build !ios && !android

package servercli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/portfwd"
)

func TestParsePortForwardArg(t *testing.T) {
	cases := []struct {
		raw        string
		wantBind   string
		wantHost   string
		wantPort   int
		shouldFail bool
	}{
		{raw: "5432:127.0.0.1:5432", wantBind: "127.0.0.1:5432", wantHost: "127.0.0.1", wantPort: 5432},
		{raw: "0:127.0.0.1:6379", wantBind: "127.0.0.1:0", wantHost: "127.0.0.1", wantPort: 6379},
		{raw: "15432:[::1]:5432", wantBind: "127.0.0.1:15432", wantHost: "::1", wantPort: 5432},
		{raw: "[::1]:15432:[::1]:5432", wantBind: "[::1]:15432", wantHost: "::1", wantPort: 5432},
		{raw: "127.0.0.1:18080:192.168.1.10:8080", wantBind: "127.0.0.1:18080", wantHost: "192.168.1.10", wantPort: 8080},
		{raw: "15432:5432", wantBind: "127.0.0.1:15432", wantHost: "127.0.0.1", wantPort: 5432},
		{raw: "5432", wantBind: "127.0.0.1:5432", wantHost: "127.0.0.1", wantPort: 5432},
		{raw: "", shouldFail: true},
		{raw: "0.0.0.0:5432:127.0.0.1:5432", shouldFail: true},
		{raw: "5432:169.254.169.254:80", shouldFail: true},
		{raw: "5432:127.0.0.1:0", shouldFail: true},
		{raw: "[::1:5432:5432", shouldFail: true},
	}
	for _, tc := range cases {
		bind, host, port, err := ParsePortForwardArg(tc.raw)
		if tc.shouldFail {
			if err == nil {
				t.Fatalf("ParsePortForwardArg(%q) succeeded (%q, %q, %d), expected error", tc.raw, bind, host, port)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ParsePortForwardArg(%q) unexpected err: %v", tc.raw, err)
		}
		if bind != tc.wantBind || host != tc.wantHost || port != tc.wantPort {
			t.Fatalf("ParsePortForwardArg(%q) = (%q, %q, %d), want (%q, %q, %d)",
				tc.raw, bind, host, port, tc.wantBind, tc.wantHost, tc.wantPort)
		}
	}
}

func TestRunPortForwardSessionForwardsAndCleansUpOnCancel(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/control", func(w http.ResponseWriter, r *http.Request) {
		ws, err := kongrpc.UpgradeWebSocketWithOptions(w, r, kongrpc.WsUpgradeOptions{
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
			Client:      &kongproto.WelcomeClient{ID: "cli-pf", ReconnectToken: "rt-pf"},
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
			if req.Method == "portfwd.ticket" {
				b, _ := json.Marshal(kongproto.PortForwardTicket{
					Ticket:      "tkt-cli",
					TargetHost:  "127.0.0.1",
					TargetPort:  9999,
					ExpiresAtMs: time.Now().Add(15 * time.Second).UnixMilli(),
				})
				resp, _ := json.Marshal(kongproto.ResponseMessage{
					Type: "response", ID: req.ID, Seq: 1, Payload: b,
				})
				_ = ws.WriteText(resp)
			}
		}
	})
	mux.HandleFunc("/api/portfwd/tunnel", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ticket") != "tkt-cli" {
			http.Error(w, "bad ticket", http.StatusForbidden)
			return
		}
		conn, err := portfwd.ServeUpgrade(w, r)
		if err != nil {
			return
		}
		defer conn.Close()
		all, _ := io.ReadAll(conn)
		_, _ = conn.Write(append([]byte("cli:"), all...))
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer dialCancel()
	cli, err := kongrpc.ConnectControl(dialCtx, kongrpc.ClientOptions{
		Endpoint:          ts.URL,
		KeepAliveInterval: -1,
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer cli.Close(context.Background())

	sessCtx, sessCancel := context.WithCancel(context.Background())
	readyCh := make(chan kongproto.PortForwardRuleStatus, 1)
	doneCh := make(chan error, 1)
	var outBuf bytes.Buffer
	go func() {
		doneCh <- RunPortForwardSession(sessCtx, cli, PortForwardCLIOptions{
			LocalBind:  "127.0.0.1:0",
			TargetHost: "127.0.0.1",
			TargetPort: 9999,
			JSON:       true,
			OnReady: func(st kongproto.PortForwardRuleStatus) {
				readyCh <- st
			},
		}, &outBuf, io.Discard)
	}()

	var st kongproto.PortForwardRuleStatus
	select {
	case st = <-readyCh:
	case <-time.After(3 * time.Second):
		sessCancel()
		t.Fatal("timed out waiting for listener ready")
	}

	c, err := net.Dial("tcp", st.LocalAddr)
	if err != nil {
		sessCancel()
		t.Fatalf("dial local forward %s: %v", st.LocalAddr, err)
	}
	_, _ = io.WriteString(c, "hello-cli")
	_ = c.(*net.TCPConn).CloseWrite()
	resp, err := io.ReadAll(c)
	_ = c.Close()
	if err != nil || string(resp) != "cli:hello-cli" {
		sessCancel()
		t.Fatalf("forwarded roundtrip = (%q, %v), want cli:hello-cli", string(resp), err)
	}

	sessCancel()
	if err := <-doneCh; err != nil {
		t.Fatalf("RunPortForwardSession returned err: %v", err)
	}
	if _, err := net.DialTimeout("tcp", st.LocalAddr, 300*time.Millisecond); err == nil {
		t.Fatal("expected listener to close after context cancellation")
	}
}
