//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestControlRPCServerDiagnostics(t *testing.T) {
	const privateInput = "private-input-example"
	const privateError = "private-provider-error-example"

	var output bytes.Buffer
	s := &Server{
		cfg:       daemonctl.Config{AllowAnonymous: true},
		logger:    log.New(&output, "", 0),
		goMethods: make(map[string]goMethodEntry),
		clients:   make(map[string]*clientState),
	}
	s.RegisterMethod("remotehost.request", func(context.Context, kongproto.Principal, json.RawMessage) (any, *kongproto.APIError) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, privateError)
	})
	s.RegisterMethod("remotehost.status", func(context.Context, kongproto.Principal, json.RawMessage) (any, *kongproto.APIError) {
		return nil, nil
	})
	mux := http.NewServeMux()
	mux.HandleFunc(kongproto.RPCPathPrefix, s.handleRPC)
	mux.HandleFunc(kongproto.EventsPath, s.handleEvents)
	httpServer := httptest.NewServer(mux)
	// Registered first so it runs after the events stream below is dropped.
	t.Cleanup(httpServer.Close)

	ev, status := openTestEvents(t, nil, httpServer.URL, "", kongproto.EventsOpen{ClientID: "client:diag"})
	if ev == nil {
		t.Fatalf("open events: status %d", status)
	}
	clientID := ev.welcome.ClientID

	status, body := postTestRPC(t, nil, httpServer.URL, "", clientID, "remotehost.request", json.RawMessage(`{"input":"`+privateInput+`"}`), nil)
	var apiErr kongproto.APIError
	if status != 400 || json.Unmarshal(body, &apiErr) != nil || apiErr.Code != kongproto.ErrCodeBadRequest || apiErr.Message != privateError {
		t.Fatalf("dispatch error changed on the wire: %d %s", status, body)
	}
	if status, body := postTestRPC(t, nil, httpServer.URL, "", clientID, "remotehost.status", nil, nil); status != 200 {
		t.Fatalf("successful request returned %d %s", status, body)
	}
	if status, _ := postTestRPC(t, nil, httpServer.URL, "", clientID, "remotehost.status", nil, http.Header{"Origin": {"https://evil.attacker.invalid"}}); status != 403 {
		t.Fatalf("cross-site request returned %d", status)
	}

	if strings.Contains(output.String(), privateInput) || strings.Contains(output.String(), privateError) {
		t.Fatal("request diagnostics included private data")
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected one diagnostic per failure, got %d: %s", len(lines), output.String())
	}
	for i, want := range []struct {
		event, stage, method, code string
	}{
		{"request_failed", "dispatch", "remotehost.request", kongproto.ErrCodeBadRequest},
		{"connection_failed", "origin", "", ""},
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
		if entry.Category != "control_rpc" || entry.Event != want.event || entry.Fields["stage"] != want.stage {
			t.Fatalf("unexpected diagnostic envelope: %+v", entry)
		}
		if want.method != "" && (entry.Fields["client_id"] != clientID || entry.Fields["method"] != want.method || entry.Fields["code"] != want.code || entry.Fields["status"] != float64(400) || entry.Fields["duration_ms"] == nil) {
			t.Fatalf("unlinked request diagnostic: %+v", entry)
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

func TestRequestsAUserWaitsForAreTimed(t *testing.T) {
	var output bytes.Buffer
	s := &Server{logger: log.New(&output, "", 0)}
	req := rpcRequest{Method: "agent.session.fork", admittedAt: time.Now().Add(-3 * time.Second)}
	s.logRequestTiming(&clientState{ID: "client:a"}, kongproto.Principal{Transport: "unix"}, req, 42)
	var entry struct {
		Event  string         `json:"event"`
		Fields map[string]any `json:"fields"`
	}
	raw, _ := strings.CutPrefix(strings.TrimSpace(output.String()), "diag ")
	if err := json.Unmarshal([]byte(raw), &entry); err != nil {
		t.Fatalf("%v: %s", err, output.String())
	}
	if ms, _ := entry.Fields["duration_ms"].(float64); entry.Event != "request_timing" || ms < 3000 || entry.Fields["method"] != req.Method || entry.Fields["reply_bytes"] != float64(42) {
		t.Fatalf("entry = %+v", entry)
	}
	output.Reset()
	req.Method = "fs.stat"
	s.logRequestTiming(nil, kongproto.Principal{}, req, 0)
	if output.Len() != 0 {
		t.Fatalf("a routine request was logged: %s", output.String())
	}
	for _, method := range timedMethods {
		if _, ok := kongproto.LookupMethod(method); !ok {
			t.Errorf("%s is not a method", method)
		}
	}
}
