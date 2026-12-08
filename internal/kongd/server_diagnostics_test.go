//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestControlRPCServerDiagnostics(t *testing.T) {
	const privateInput = "private-input-example"
	const privateError = "private-provider-error-example"
	const privateHello = "private-reconnect-token-example"
	const privateFrame = "private-frame-example"

	var output bytes.Buffer
	s := &Server{
		cfg:       daemonctl.Config{AllowAnonymous: true},
		logger:    log.New(&output, "", 0),
		goMethods: make(map[string]goMethodEntry),
		clients:   make(map[string]*clientState),
		tokens:    make(map[string]string),
	}
	s.RegisterMethod("remotehost.request", func(context.Context, kongproto.Principal, json.RawMessage) (any, *kongproto.APIError) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, privateError)
	})
	s.RegisterMethod("remotehost.status", func(context.Context, kongproto.Principal, json.RawMessage) (any, *kongproto.APIError) {
		return nil, nil
	})

	done := make(chan struct{})
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		s.handleControlWS(w, r)
	}))
	defer httpServer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, err := kongrpc.DialWebSocketWithOptions(ctx, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", httpServer.Listener.Addr().String())
	}, "/api/control", kongrpc.WsDialOptions{Host: httpServer.Listener.Addr().String(), Subprotocol: kongproto.ControlProtocol})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.ForceClose()
	deadline, _ := ctx.Deadline()
	_ = ws.SetReadDeadline(deadline)

	write := func(value any) {
		t.Helper()
		frame, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := ws.WriteText(frame); err != nil {
			t.Fatal(err)
		}
	}
	read := func(value any) {
		t.Helper()
		_, frame, err := ws.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(frame, value); err != nil {
			t.Fatal(err)
		}
	}
	call := func(id, method string, payload json.RawMessage) kongproto.ResponseMessage {
		t.Helper()
		write(kongproto.RequestMessage{Type: "request", ID: id, Method: method, Payload: payload})
		for {
			var response kongproto.ResponseMessage
			read(&response)
			if response.Type == "event" {
				continue
			}
			if response.Type != "response" || response.ID != id {
				t.Fatalf("unexpected response type or ID: %s %s", response.Type, response.ID)
			}
			return response
		}
	}

	rev := kongproto.CurrentAPIRevision
	write(kongproto.HelloMessage{Type: "hello", Protocol: kongproto.ControlProtocol, APIRevision: &rev, ReconnectToken: privateHello})
	var welcome kongproto.WelcomeMessage
	read(&welcome)
	if welcome.Type != "welcome" || welcome.Client == nil || welcome.APIRevision != rev {
		t.Fatal("control handshake did not negotiate current revision")
	}
	response := call("1", "remotehost.request", json.RawMessage(`{"input":"`+privateInput+`"}`))
	if response.Error == nil || response.Error.Code != kongproto.ErrCodeBadRequest || response.Error.Message != privateError {
		t.Fatal("dispatch error changed on the wire")
	}
	if response = call("2", "remotehost.status", nil); response.Error != nil {
		t.Fatal("successful RPC returned a wire error")
	}
	if err := ws.WriteText([]byte(`{"type":"request","payload":"` + privateFrame + `"`)); err != nil {
		t.Fatal(err)
	}
	_, _, err = ws.ReadMessage()
	var closeErr *kongrpc.WSCloseError
	if !errors.As(err, &closeErr) || closeErr.Code != kongproto.WSCloseProtocolError {
		t.Fatalf("malformed RPC did not produce a protocol close: %v", err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("control handler did not exit")
	}

	for _, secret := range []string{privateInput, privateError, privateHello, privateFrame, welcome.Client.ReconnectToken} {
		if strings.Contains(output.String(), secret) {
			t.Fatal("control diagnostics included private data")
		}
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected one diagnostic per failure, got %d", len(lines))
	}
	for i, want := range []struct {
		event, stage, id, method, code string
	}{
		{"request_failed", "dispatch", "1", "remotehost.request", kongproto.ErrCodeBadRequest},
		{"connection_failed", "request_decode", "", "", ""},
	} {
		raw, ok := strings.CutPrefix(lines[i], "diag ")
		var entry struct {
			Category string         `json:"category"`
			Event    string         `json:"event"`
			Fields   map[string]any `json:"fields"`
		}
		if !ok || json.Unmarshal([]byte(raw), &entry) != nil {
			t.Fatalf("diagnostic %d is not a server JSON record", i)
		}
		if entry.Category != "control_rpc" || entry.Event != want.event || entry.Fields["stage"] != want.stage || entry.Fields["client_id"] != welcome.Client.ID {
			t.Fatalf("unexpected diagnostic envelope: %+v", entry)
		}
		if want.id != "" && (entry.Fields["request_id"] != want.id || entry.Fields["method"] != want.method || entry.Fields["code"] != want.code || entry.Fields["status"] != float64(400) || entry.Fields["duration_ms"] == nil) {
			t.Fatalf("unlinked request diagnostic: %+v", entry)
		}
		if want.id == "" && entry.Fields["close_code"] != float64(kongproto.WSCloseProtocolError) {
			t.Fatalf("unclassified protocol failure: %+v", entry)
		}
	}
}

func TestVerboseAgentItemDiagnosticsSuppressedByDefault(t *testing.T) {
	var output bytes.Buffer
	logger := log.New(&output, "", 0)

	t.Setenv("KONG_VERBOSE_AGENT_DIAG", "")
	for _, ev := range []string{"item.started", "item.completed", "sdk.item_completed_raw"} {
		logServerDiagnostic(logger, "agent", ev, map[string]any{"session_id": "s1", "kind": "command"})
	}
	if output.Len() != 0 {
		t.Fatalf("expected non-error verbose agent item logs to be suppressed, got: %s", output.String())
	}

	logServerDiagnostic(logger, "agent", "item.completed", map[string]any{"session_id": "s1", "status": "failed"})
	logServerDiagnostic(logger, "agent", "sdk.item_completed_raw", map[string]any{"session_id": "s1", "error": "boom"})
	if lines := strings.Split(strings.TrimSpace(output.String()), "\n"); len(lines) != 2 {
		t.Fatalf("expected error/failed agent item diagnostics to remain enabled, got %d lines: %s", len(lines), output.String())
	}

	output.Reset()
	t.Setenv("KONG_VERBOSE_AGENT_DIAG", "1")
	logServerDiagnostic(logger, "agent", "item.started", map[string]any{"session_id": "s1", "kind": "command"})
	if output.Len() == 0 {
		t.Fatal("expected KONG_VERBOSE_AGENT_DIAG=1 to emit item.started diagnostic")
	}
}
