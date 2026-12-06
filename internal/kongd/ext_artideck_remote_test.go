//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

func TestArtideckPreviewOverAuthenticatedRemoteGateway(t *testing.T) {
	t.Setenv("CLAUDE_USAGE_LIMITS_DISABLE", "1")
	srv, _, stateDir := startPhase1TestServer(t, daemonctl.Config{
		DisableMCPHTTP:   true,
		DirectListenAddr: "127.0.0.1:0",
	})
	token, _, err := srv.transports.pairing.mint("Remote Artideck Client")
	if err != nil {
		t.Fatal(err)
	}
	project, _, err := srv.agent.AddProject("Remote artifact", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	worktree := t.TempDir()
	session, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID, Engine: agentproto.EngineCodex, WorktreePath: worktree,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.extMgr.mu.Lock()
	srv.extMgr.index.Items["artideck"] = kongrpc.ExtensionRecord{
		ID: "artideck", Enabled: true, State: kongrpc.ExtStateActive,
		GrantedPermissions: []string{kongrpc.ExtPermServiceLocalHTTP, kongrpc.ExtPermFSProjectDotDirPfx + ".artideck", kongrpc.ExtPermSessionReviewWake},
	}
	srv.extMgr.mu.Unlock()

	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "artideck-key" {
			http.Error(w, "missing Artideck key", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" ||
			r.Header.Get("X-Kong-Ext-Ticket") != "" {
			http.Error(w, "Kong credentials forwarded to Artideck", http.StatusBadRequest)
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
				http.Error(w, "incorrect Artideck review subscription", http.StatusBadRequest)
				return
			}
			fmt.Fprint(w, `{"subscribed":true}`)
		case "/document/remote-plan", "/document/aBcd249pX8":
			fmt.Fprint(w, "remote worktree document")
		case "/ws":
			ws, err := kongrpc.UpgradeWebSocketWithOptions(w, r, kongrpc.WsUpgradeOptions{})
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
		stateFile := filepath.Join(root, ".artideck", "artifacts", ".state", "server-info")
		if err := os.MkdirAll(filepath.Dir(stateFile), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(stateFile, []byte(fmt.Sprintf(`{"url":%q}`, hub.URL+"/?key=artideck-key")), 0600); err != nil {
			t.Fatal(err)
		}
	}
	artifactDir := filepath.Join(worktree, ".artideck", "artifacts", "document", "remote-plan")
	if err := os.MkdirAll(artifactDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifactDir, ".artifact-id"), []byte("aBcd249pX8\n"), 0600); err != nil {
		t.Fatal(err)
	}

	srv.mu.Lock()
	lanEP := srv.network.LANAddresses[0]
	fp := srv.network.TLSFingerprint
	srv.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{StateDir: stateDir}, Endpoint: lanEP, TLSFingerprint: fp, BearerToken: token,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(ctx)

	input := kongrpc.PluginIssueViewTicketInput{
		PluginID: "artideck", SessionID: session.ID, ProjectRoot: t.TempDir(),
		RouteKind: "hub", Subpath: "document/aBcd249pX8",
	}
	var ticket kongrpc.PluginIssueViewTicketOutput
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
	fetch(false, ticket.Ticket, http.StatusUnauthorized, "Pair this client")
	fetch(true, "", http.StatusForbidden, "extension view ticket required")
	fetch(true, ticket.Ticket, http.StatusOK, "remote worktree document")

	wsPath := ticket.HubPrefix + "ws"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+wsPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	cli.PrepareExtensionHTTPRequest(request)
	request.Header.Set("X-Kong-Ext-Ticket", ticket.Ticket)
	ws, err := kongrpc.DialWebSocketWithOptions(ctx, cli.DialRaw, wsPath, kongrpc.WsDialOptions{Host: request.Host, Headers: request.Header})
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
	assertRemoteArtideckPreviewDoesNotDiscover(ctx, t, srv, cli, input)
}

func assertRemoteArtideckPreviewDoesNotDiscover(ctx context.Context, t *testing.T, srv *Server, cli *kongrpc.Client, in kongrpc.PluginIssueViewTicketInput) {
	t.Helper()
	other, _, err := srv.agent.AddProject("Other registered project", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	in.Subpath = "document/not-in-this-session"
	if err := os.MkdirAll(filepath.Join(other.RootPath, ".artideck", "artifacts", in.Subpath), 0700); err != nil {
		t.Fatal(err)
	}
	var out kongrpc.PluginIssueViewTicketOutput
	if _, err := cli.Call(ctx, "plugin.view_ticket", in, &out); err != nil {
		t.Fatal(err)
	}
	if out.ProjectRoot != in.ProjectRoot {
		t.Fatal("a remote preview should not discover the document in another project")
	}
	in.ProjectRoot = other.RootPath
	if _, err := cli.Call(ctx, "plugin.view_ticket", in, nil); err == nil {
		t.Fatal("remote ticket accepted another registered project with the viewing session")
	} else if apiErr, ok := err.(*kongproto.APIError); !ok || apiErr.Status != http.StatusForbidden {
		t.Fatalf("expected a source access refusal, got %v", err)
	}
}
