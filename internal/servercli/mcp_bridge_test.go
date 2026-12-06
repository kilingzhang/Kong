//go:build !ios && !android

package servercli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestRunMCPStdioBridgeJSONAndSessionPropagation(t *testing.T) {
	var mu sync.Mutex
	var seenAuth []string
	var seenSessionIDs []string
	var seenProtoVersions []string
	var seenMethods []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		seenAuth = append(seenAuth, r.Header.Get("Authorization"))
		seenSessionIDs = append(seenSessionIDs, r.Header.Get("Mcp-Session-Id"))
		seenProtoVersions = append(seenProtoVersions, r.Header.Get("Mcp-Protocol-Version"))
		seenMethods = append(seenMethods, body.Method)
		mu.Unlock()

		switch body.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Mcp-Session-Id", "sess-mcp-42")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{}}}`, string(body.ID))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"goal_complete"}]}}`, string(body.ID))
		case "tools/call":
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			_, _ = fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progress\":50}}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			_, _ = fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"ok\"}]}}\n\n", string(body.ID))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"goal_complete","arguments":{}}}`,
		`not-valid-json`,
		`{"jsonrpc":"2.0","id":4,"method":"boom","params":{}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	err := RunMCPStdioBridge(context.Background(), MCPBridgeOptions{
		Endpoint:      srv.URL + "/mcp",
		Authorization: "secret-token-123",
		Input:         strings.NewReader(input),
		Output:        &out,
		HTTPClient:    srv.Client(),
	})
	if err != nil {
		t.Fatalf("RunMCPStdioBridge: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seenMethods) != 5 {
		t.Fatalf("seenMethods = %v, want 5 forwarded RPCs", seenMethods)
	}
	if seenMethods[0] != "initialize" || seenMethods[1] != "notifications/initialized" {
		t.Fatalf("handshake methods out of order: %v", seenMethods)
	}
	for i, auth := range seenAuth {
		if auth != "Bearer secret-token-123" {
			t.Fatalf("req[%d] Authorization = %q, want Bearer secret-token-123", i, auth)
		}
	}
	// After initialize completes, every subsequent request must carry Mcp-Session-Id & Mcp-Protocol-Version.
	for i := 1; i < len(seenMethods); i++ {
		if seenSessionIDs[i] != "sess-mcp-42" {
			t.Fatalf("req[%d] (%s) Mcp-Session-Id = %q, want sess-mcp-42", i, seenMethods[i], seenSessionIDs[i])
		}
		if seenProtoVersions[i] != "2025-06-18" {
			t.Fatalf("req[%d] (%s) Mcp-Protocol-Version = %q, want 2025-06-18", i, seenMethods[i], seenProtoVersions[i])
		}
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 6 {
		t.Fatalf("got %d output frames, want 6:\n%s", len(lines), out.String())
	}

	var gotInit, gotList, gotProgress, gotCall, gotParseErr, gotHTTPErr bool
	for _, line := range lines {
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("invalid output JSON %q: %v", line, err)
		}
		if msg["method"] == "notifications/progress" {
			gotProgress = true
			continue
		}
		id, _ := msg["id"].(float64)
		switch int(id) {
		case 1:
			gotInit = true
		case 2:
			gotList = true
		case 3:
			gotCall = true
		case 4:
			if errObj, ok := msg["error"].(map[string]any); ok && strings.Contains(fmt.Sprint(errObj["message"]), "500") {
				gotHTTPErr = true
			}
		case 0:
			if errObj, ok := msg["error"].(map[string]any); ok && errObj["code"] == float64(-32700) {
				gotParseErr = true
			}
		}
	}
	if !gotInit || !gotList || !gotProgress || !gotCall || !gotParseErr || !gotHTTPErr {
		t.Fatalf("missing expected frames: init=%v list=%v progress=%v call=%v parseErr=%v httpErr=%v\noutput:\n%s",
			gotInit, gotList, gotProgress, gotCall, gotParseErr, gotHTTPErr, out.String())
	}
}

func TestDispatchInternalMCPBridgeValidation(t *testing.T) {
	t.Setenv("KONG_MCP_ENDPOINT", "")
	t.Setenv("KONG_MCP_TOKEN", "")

	matched, code := Run([]string{"kong", "__internal", "mcp-bridge"})
	if !matched || code != 2 {
		t.Fatalf("Run(missing endpoint) = (%v, %d), want (true, 2)", matched, code)
	}

	matched, code = Run([]string{"kong", "__internal", "mcp-bridge", "--endpoint", "http://127.0.0.1:9999/mcp", "--token-env", "KONG_TEST_MISSING_TOKEN"})
	if !matched || code != 2 {
		t.Fatalf("Run(missing token env) = (%v, %d), want (true, 2)", matched, code)
	}
}
