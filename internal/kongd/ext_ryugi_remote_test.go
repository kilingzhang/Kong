//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

func TestRyugiPreviewOverAuthenticatedRemoteGateway(t *testing.T) {
	const secret = "ryugi-remote-test-secret"
	const token = "ryugi-gateway-client-token"
	t.Setenv("CLAUDE_USAGE_LIMITS_DISABLE", "1")
	srv, _, stateDir := startPhase1TestServer(t, Config{
		DisableMCPHTTP:    true,
		LoginServerSecret: secret,
		ExtraListeners:    []string{"login-server://127.0.0.1:0"},
	})
	project, _, err := srv.agent.AddProject("Remote artifact", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	worktree := t.TempDir()
	session, _, err := srv.agent.CreateSessionWithOptions(agentsvc.CreateSessionOptions{
		ProjectID: project.ID, Engine: agentsvc.EngineCodex, WorktreePath: worktree,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.extMgr.mu.Lock()
	srv.extMgr.index.Items["ryugi"] = ExtensionRecord{
		ID: "ryugi", Enabled: true, State: ExtStateActive,
		GrantedPermissions: []string{ExtPermServiceLocalHTTP, ExtPermFSProjectDotDirPfx + ".ryugi", ExtPermSessionReviewWake},
	}
	srv.extMgr.mu.Unlock()

	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "ryugi-key" {
			http.Error(w, "missing Ryugi key", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" ||
			r.Header.Get("X-Kong-Ext-Ticket") != "" || r.Header.Get("X-Kong-Device-Cert") != "" ||
			r.Header.Get(HeaderLoginSignature) != "" || r.Header.Get(HeaderLoginUser) != "" {
			http.Error(w, "Kong credentials forwarded to Ryugi", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/api/status":
			fmt.Fprint(w, `{"pid":1234}`)
		case "/api/agent/subscribe":
			var body map[string]string
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil ||
				body["host"] != "kong" || body["session"] != session.ID || body["project"] != worktree ||
				body["artifact"] != "document/remote-plan" {
				http.Error(w, "incorrect Ryugi review subscription", http.StatusBadRequest)
				return
			}
			fmt.Fprint(w, `{"subscribed":true}`)
		case "/document/remote-plan", "/document/aBcd249pX8":
			fmt.Fprint(w, "remote worktree document")
		case "/ws":
			ws, err := upgradeWebSocket(w, r, nil, Principal{})
			if err == nil {
				defer ws.ForceClose()
				if _, message, err := ws.ReadMessage(); err == nil {
					_ = ws.WriteText(message)
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer hub.Close()
	for _, root := range []string{project.RootPath, worktree} {
		stateFile := filepath.Join(root, ".ryugi", "artifacts", ".state", "server-info")
		if err := os.MkdirAll(filepath.Dir(stateFile), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(stateFile, []byte(fmt.Sprintf(`{"url":%q}`, hub.URL+"/?key=ryugi-key")), 0600); err != nil {
			t.Fatal(err)
		}
	}
	artifactDir := filepath.Join(worktree, ".ryugi", "artifacts", "document", "remote-plan")
	if err := os.MkdirAll(artifactDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifactDir, ".artifact-id"), []byte("aBcd249pX8\n"), 0600); err != nil {
		t.Fatal(err)
	}

	srv.mu.Lock()
	var loginAddress string
	for _, listener := range srv.listeners {
		if listener.Transport == "login-server" {
			loginAddress = listener.Addresses[0]
		}
	}
	srv.mu.Unlock()
	gateway, err := NewLoginServerGateway(LoginServerGatewayOptions{
		UpstreamEndpoint: "tcp://" + loginAddress,
		Secret:           secret,
		StaticTokens:     map[string]string{token: "ryugi-user"},
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := httptest.NewUnstartedServer(nil)
	gatewayHost := remote.Listener.Addr().String()
	remote.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != gatewayHost || r.Header.Get("Cookie") != "" {
			http.Error(w, "invalid gateway host or leaked browser cookie", http.StatusBadRequest)
			return
		}
		gateway.ServeHTTP(w, r)
	})
	remote.Start()
	defer remote.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cli, err := ConnectControl(ctx, ClientOptions{
		Config: Config{StateDir: stateDir}, Endpoint: remote.URL, BearerToken: token,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(ctx)

	input := PluginIssueViewTicketInput{
		PluginID: "ryugi", SessionID: session.ID, ProjectRoot: t.TempDir(),
		RouteKind: "hub", Subpath: "document/aBcd249pX8",
	}
	var ticket PluginIssueViewTicketOutput
	if _, err := cli.Call(ctx, "plugin.view_ticket", input, &ticket); err == nil {
		t.Fatal("remote ticket accepted an unrelated project root")
	}
	input.ProjectRoot = project.RootPath // Existing cards persisted the parent project path.
	if _, err := cli.Call(ctx, "plugin.view_ticket", input, &ticket); err != nil {
		t.Fatal(err)
	}
	if ticket.ProjectRoot != worktree || ticket.Ticket == "" {
		t.Fatalf("expected worktree-scoped ticket, got project %q and available=%t", ticket.ProjectRoot, ticket.Ticket != "")
	}

	client, base := cli.HTTPClient(3 * time.Second)
	defer client.CloseIdleConnections()
	fetch := func(prepare bool, ticketValue string, status int, expected string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+ticket.TargetPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		if prepare {
			req.Header.Set("Cookie", "browser-session=plain")
			req.Header.Set("Authorization", "Bearer browser-session")
			cli.PrepareExtensionHTTPRequest(req)
		} else {
			req.Host = gatewayHost
		}
		if ticketValue != "" {
			req.Header.Set("X-Kong-Ext-Ticket", ticketValue)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status || !strings.Contains(string(body), expected) {
			t.Fatalf("HTTP %d response %q (%v), wanted HTTP %d containing %q", resp.StatusCode, body, err, status, expected)
		}
	}
	fetch(false, ticket.Ticket, http.StatusUnauthorized, "authentication required")
	fetch(true, "", http.StatusForbidden, "extension view ticket required")
	fetch(true, ticket.Ticket, http.StatusOK, "remote worktree document")

	wsPath := ticket.HubPrefix + "ws"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+wsPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	cli.PrepareExtensionHTTPRequest(request)
	request.Header.Set("X-Kong-Ext-Ticket", ticket.Ticket)
	ws, err := dialWebSocketWithOptions(ctx, cli.DialRaw, wsPath, wsDialOptions{Host: request.Host, Headers: request.Header})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.ForceClose()
	if err := ws.WriteText([]byte("remote reply")); err != nil {
		t.Fatal(err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = ws.SetReadDeadline(deadline)
	}
	if _, message, err := ws.ReadMessage(); err != nil || string(message) != "remote reply" {
		t.Fatalf("unexpected gateway WebSocket reply %q (%v)", message, err)
	}
}
