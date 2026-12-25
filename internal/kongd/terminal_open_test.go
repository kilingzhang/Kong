//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// A terminal on another computer opens with one request, whether it exists or
// not, and what keeps it from beginning comes back in words.
func TestTerminalBeginsWithItsStream(t *testing.T) {
	srvA, dirA, _ := startLinkedTestServer(t, daemonctl.Config{})
	srvB, _, cardB := startLinkedTestServer(t, daemonctl.Config{})
	makeTestDevices(t, srvA, srvB)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sock := filepath.Join(dirA, "s.sock")
	cfg := daemonctl.Config{StateDir: dirA, SocketPath: sock, Endpoint: "unix://" + sock}
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: cfg, Endpoint: cfg.Endpoint})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })
	const node = "host:shell"
	if _, err := cli.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{Host: kongproto.HostRecord{
		ID: node, Label: "Shell", Endpoints: []string{deviceEndpoint(cardB)}, Card: &cardB,
	}}); err != nil {
		t.Fatal(err)
	}
	waitForMeshNodeOnline(t, ctx, cli, node)

	start := kongproto.CreateParams{ID: "term-one", ProjectID: "p1", Cwd: t.TempDir(), Command: []string{"/bin/sh", "-c", "echo ready; exec cat"}}
	open := func() (*kongrpc.StreamConn, kongproto.SessionInfo) {
		t.Helper()
		conn, info, err := cli.OpenNodeTerminal(ctx, node, start, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn, info
	}
	first, begun := open()
	if begun.ID != start.ID || begun.ProjectID != "p1" || begun.Cwd != start.Cwd {
		t.Fatalf("began %+v", begun)
	}
	var shown strings.Builder
	for buf := make([]byte, 4096); !strings.Contains(shown.String(), "ready"); {
		n, err := first.Read(buf)
		if err != nil {
			t.Fatalf("read %q, then %v", shown.String(), err)
		}
		shown.Write(buf[:n])
	}
	if _, again := open(); again.CreatedAt != begun.CreatedAt {
		t.Fatalf("a second viewer got another terminal: %+v, want %+v", again, begun)
	}
	if got := len(srvB.terms.List()); got != 1 {
		t.Fatalf("%d terminals after two viewers of one", got)
	}

	start.ID, start.Cwd = "term-two", filepath.Join(start.Cwd, "missing")
	_, _, err = cli.OpenNodeTerminal(ctx, node, start, nil)
	if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeBadRequest || !strings.Contains(apiErr.Error(), "missing") {
		t.Fatalf("a terminal in a missing folder: %v", err)
	}
}

// Streams that begin something with the request itself refuse the pages of
// other sites before they begin it, whoever's connection the page came by.
func TestStreamsBeginNothingForOtherSites(t *testing.T) {
	srv, _, _ := startPhase1TestServer(t, daemonctl.Config{})
	env := newRemoteHostTestEnv(t, true)
	srv.remoteHost = env.mgr
	owner := kongproto.Principal{Kind: "peer", Admission: kongproto.AdmissionPeerCredentials, Transport: "unix", Path: "unix", UID: intPtr(501), PID: intPtr(4242)}

	terminal, _ := json.Marshal(kongproto.CreateParams{Cwd: t.TempDir(), Command: []string{"/bin/sh", "-c", "sleep 30"}})
	screen, _ := json.Marshal(kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display"}})
	for path, handle := range map[string]http.HandlerFunc{
		"/api/data?terminal_id=term-evil&create=" + url.QueryEscape(string(terminal)): srv.handleDataWS,
		"/api/host/stream?start=" + url.QueryEscape(string(screen)):                   srv.handleHostStream,
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req = req.WithContext(context.WithValue(req.Context(), ctxKeyPrincipal{}, owner))
		req.Header.Set("Origin", "https://evil.attacker.invalid")
		rec := httptest.NewRecorder()
		handle(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", path, rec.Code)
		}
	}
	if list := srv.terms.List(); len(list) != 0 {
		t.Errorf("a page of another site began %+v", list)
	}
	env.mgr.mu.Lock()
	defer env.mgr.mu.Unlock()
	if len(env.mgr.sessions) != 0 {
		t.Errorf("a page of another site began %d screen sessions", len(env.mgr.sessions))
	}
}
