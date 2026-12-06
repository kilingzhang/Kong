package nodebridge_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
)

func TestCloseExtServerPluginKeepsOtherHosts(t *testing.T) {
	var bridge nodebridge.Bridge
	t.Cleanup(func() { bridge.CloseExtPlugin("") })
	open := func(serverID string) string {
		t.Helper()
		rawURL, err := bridge.EnsureExtOriginURL(func(string) *kongrpc.Client { return nil },
			serverID, kongrpc.PluginIssueViewTicketInput{PluginID: "artideck", ProjectRoot: "/project", RouteKind: "hub", Subpath: "/document/test"}, kongrpc.PluginIssueViewTicketOutput{Ticket: "test-ticket"})
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(rawURL)
		if err != nil {
			t.Fatal(err)
		}
		return u.Host
	}
	local := open("local")
	remote := open("remote-host")

	bridge.CloseExtServerPlugin("local", "artideck")
	if conn, err := net.DialTimeout("tcp", local, time.Second); err == nil {
		conn.Close()
		t.Fatal("local extension origin is still listening")
	}
	conn, err := net.DialTimeout("tcp", remote, time.Second)
	if err != nil {
		t.Fatalf("remote extension origin closed with local one: %v", err)
	}
	conn.Close()
}

func TestArtideckPreviewUsesResolvedTarget(t *testing.T) {
	var bridge nodebridge.Bridge
	t.Cleanup(func() { bridge.CloseExtPlugin("") })
	request := kongrpc.PluginIssueViewTicketInput{
		PluginID: "artideck", ProjectRoot: "/viewer", RouteKind: "hub", Subpath: "document/opaqueID",
	}
	ticket := kongrpc.PluginIssueViewTicketOutput{
		ProjectRoot: "/source", TargetPath: "/ext/artideck/hub/document/shared-plan", Ticket: "test-ticket",
	}
	rawURL, err := bridge.EnsureExtOriginURL(func(string) *kongrpc.Client { return nil }, "local", request, ticket)
	if err != nil {
		t.Fatal(err)
	}
	if u, err := url.Parse(rawURL); err != nil || u.Path != "/document/shared-plan" {
		t.Fatalf("preview opened %q instead of the document slug", rawURL)
	}
	if !bridge.HasExtInstance([3]string{"local", "artideck", "/source"}) {
		t.Fatal("preview did not use the source workspace's origin")
	}
}

func TestBrowserLocaleMappingAndPreloadScript(t *testing.T) {
	for _, tc := range []struct {
		in         string
		wantTag    string
		wantHeader string
		wantLangs  []string
	}{
		{"zh-Hans", "zh-CN", "zh-CN,zh;q=0.9,en;q=0.8", []string{"zh-CN", "zh"}},
		{"zh-CN", "zh-CN", "zh-CN,zh;q=0.9,en;q=0.8", []string{"zh-CN", "zh"}},
		{"zh", "zh-CN", "zh-CN,zh;q=0.9,en;q=0.8", []string{"zh-CN", "zh"}},
		{"en", "en-US", "en-US,en;q=0.9", []string{"en-US", "en"}},
		{"en-GB", "en-US", "en-US,en;q=0.9", []string{"en-US", "en"}},
		{"", "en-US", "en-US,en;q=0.9", []string{"en-US", "en"}},
	} {
		tag, header, langs := nodebridge.BrowserLocale(tc.in)
		if tag != tc.wantTag || header != tc.wantHeader || len(langs) != len(tc.wantLangs) {
			t.Fatalf("BrowserLocale(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.in, tag, header, langs, tc.wantTag, tc.wantHeader, tc.wantLangs)
		}
		script := nodebridge.LocalePreloadScript(tc.in)
		if !strings.Contains(script, fmt.Sprintf("const lang = %q;", tc.wantTag)) {
			t.Fatalf("preload script for %q missing lang %q:\n%s", tc.in, tc.wantTag, script)
		}
		if !strings.Contains(script, "Navigator.prototype") || !strings.Contains(script, `"languages"`) {
			t.Fatalf("preload script for %q missing Navigator language override:\n%s", tc.in, script)
		}
		if !strings.Contains(script, "crypto.randomUUID") {
			t.Fatalf("preload script for %q missing crypto.randomUUID fallback:\n%s", tc.in, script)
		}
		if !strings.Contains(script, "[data-local-shell-bar]") {
			t.Fatalf("preload script for %q missing compact shell bar suppression:\n%s", tc.in, script)
		}
	}
}

func TestExtBridgeHTTPAndWS403InvalidatesAndRenewsTicket(t *testing.T) {
	stateDir := t.TempDir()
	verDir := filepath.Join(stateDir, "extensions", "artideck", "versions", "0.1.0")
	if err := os.MkdirAll(verDir, 0o755); err != nil {
		t.Fatalf("mkdir version dir: %v", err)
	}
	mfBytes, err := json.Marshal(kongrpc.ExtensionManifest{
		SchemaVersion: kongrpc.ExtensionSchemaVersion,
		Mechanism:     "plugin",
		Runtime:       "builtin",
		ID:            "artideck",
		Name:          "Artideck",
		Version:       "0.1.0",
	})
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(verDir, "plugin.json"), mfBytes, 0o644); err != nil {
		t.Fatalf("write plugin.json: %v", err)
	}
	if err := os.Symlink(filepath.Join("versions", "0.1.0"), filepath.Join(stateDir, "extensions", "artideck", "current")); err != nil {
		t.Fatalf("symlink current bundle: %v", err)
	}
	workshopDir := filepath.Join(stateDir, "workshop")
	if err := os.MkdirAll(workshopDir, 0o755); err != nil {
		t.Fatalf("mkdir workshop dir: %v", err)
	}
	idxBytes, err := json.Marshal(kongrpc.ExtensionsIndex{
		SchemaVersion: 1,
		Items: map[string]kongrpc.ExtensionRecord{
			"artideck": {
				ID:             "artideck",
				Name:           "Artideck",
				CurrentVersion: "0.1.0",
				Enabled:        true,
				State:          kongrpc.ExtStateActive,
			},
		},
		UpdatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("marshal extensions index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workshopDir, "extensions_index.json"), idxBytes, 0o600); err != nil {
		t.Fatalf("write extensions_index.json: %v", err)
	}

	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir})
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	srv, err := kongd.NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	runCtx, runCancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Run(runCtx) }()
	t.Cleanup(func() {
		srv.Shutdown()
		runCancel()
		select {
		case <-errCh:
		case <-time.After(3 * time.Second):
		}
	})

	deadline := time.Now().Add(5 * time.Second)
	var cli *kongrpc.Client
	for time.Now().Before(deadline) {
		c, cErr := kongrpc.ConnectControl(context.Background(), kongrpc.ClientOptions{Config: cfg})
		if cErr == nil {
			cli = c
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cli == nil {
		t.Fatalf("timed out connecting to test kongd at %s", cfg.SocketPath)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	projDir := t.TempDir()
	if _, err := cli.CallRaw(ctx, "agent.project.add", map[string]string{"name": "ExtProj", "root_path": projDir}); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}

	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") && r.URL.Path == "/ws" {
			hj, ok := w.(http.Hijacker)
			if !ok {
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
			msg, _ := rw.ReadString('\n')
			_, _ = io.WriteString(conn, "ext-ws:"+msg)
			return
		}
		if r.URL.Path == "/document/test" {
			_, _ = io.WriteString(w, "ext-doc-ok")
			return
		}
		http.NotFound(w, r)
	}))
	defer hub.Close()

	stateFile := filepath.Join(projDir, ".artideck", "artifacts", ".state", "server-info")
	if err := os.MkdirAll(filepath.Dir(stateFile), 0o700); err != nil {
		t.Fatalf("mkdir artideck state: %v", err)
	}
	infoBytes, _ := json.Marshal(map[string]string{"url": hub.URL})
	if err := os.WriteFile(stateFile, infoBytes, 0o600); err != nil {
		t.Fatalf("write server-info: %v", err)
	}

	req := kongrpc.PluginIssueViewTicketInput{
		PluginID:    "artideck",
		ProjectRoot: projDir,
		RouteKind:   "hub",
		Subpath:     "document/test",
	}
	var ticket kongrpc.PluginIssueViewTicketOutput
	if _, err := cli.Call(ctx, "plugin.view_ticket", req, &ticket); err != nil {
		t.Fatalf("plugin.view_ticket: %v", err)
	}
	if ticket.Ticket == "" {
		t.Fatal("expected initial non-empty extension view ticket")
	}

	var bridge nodebridge.Bridge
	t.Cleanup(func() { bridge.CloseExtPlugin("") })
	rawURL, err := bridge.EnsureExtOriginURL(func(string) *kongrpc.Client { return cli }, "local", req, ticket)
	if err != nil {
		t.Fatalf("EnsureExtOriginURL: %v", err)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse ext URL %q: %v", rawURL, err)
	}
	scope := ticket.ProjectRoot
	if scope == "" {
		scope = projDir
	}
	key := [3]string{"local", "artideck", scope}

	// 1. HTTP 403 clears cached ticket, then subsequent GET renews and succeeds.
	bridge.ExpireExtTicketForTest(key, "stale-ext-http", time.Now().Add(time.Hour).UnixMilli())
	resp1, err := http.Get(rawURL)
	if err != nil {
		t.Fatalf("HTTP GET with stale ticket: %v", err)
	}
	resp1.Body.Close()
	if resp1.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on stale ext HTTP ticket, got %d", resp1.StatusCode)
	}
	if got := bridge.ExtTicketFor(key); got != "" {
		t.Fatalf("expected cached ext ticket cleared after HTTP 403, got %q", got)
	}

	resp2, err := http.Get(rawURL)
	if err != nil {
		t.Fatalf("HTTP GET after renewal: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || string(body2) != "ext-doc-ok" {
		t.Fatalf("expected 200 ext-doc-ok after HTTP renewal, got %d %q", resp2.StatusCode, string(body2))
	}
	t2 := bridge.ExtTicketFor(key)
	if t2 == "" || t2 == "stale-ext-http" {
		t.Fatalf("expected renewed ticket after HTTP recovery, got %q", t2)
	}

	// 2. WebSocket 403 clears cached ticket, then subsequent WS renews and completes handshake.
	dialExtWS := func() (*http.Response, net.Conn, *bufio.Reader) {
		t.Helper()
		conn, err := net.DialTimeout("tcp", u.Host, 3*time.Second)
		if err != nil {
			t.Fatalf("dial ext proxy %s: %v", u.Host, err)
		}
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		wsReq := "GET /ws HTTP/1.1\r\n" +
			"Host: " + u.Host + "\r\n" +
			"Origin: http://" + u.Host + "\r\n" +
			"Connection: Upgrade\r\n" +
			"Upgrade: websocket\r\n" +
			"Sec-WebSocket-Version: 13\r\n" +
			"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n"
		if _, err := io.WriteString(conn, wsReq); err != nil {
			conn.Close()
			t.Fatalf("write ext WS request: %v", err)
		}
		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
		if err != nil {
			conn.Close()
			t.Fatalf("read ext WS response: %v", err)
		}
		return resp, conn, br
	}

	bridge.ExpireExtTicketForTest(key, "stale-ext-ws", time.Now().Add(time.Hour).UnixMilli())
	wsResp1, wsConn1, _ := dialExtWS()
	wsResp1.Body.Close()
	wsConn1.Close()
	if wsResp1.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on stale ext WS ticket, got %d", wsResp1.StatusCode)
	}
	if got := bridge.ExtTicketFor(key); got != "" {
		t.Fatalf("expected cached ext ticket cleared after WS 403, got %q", got)
	}

	wsResp2, wsConn2, wsBR2 := dialExtWS()
	defer wsConn2.Close()
	if wsResp2.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected 101 on renewed ext WS handshake, got %d", wsResp2.StatusCode)
	}
	_, _ = io.WriteString(wsConn2, "hi\n")
	line, err := wsBR2.ReadString('\n')
	if err != nil || line != "ext-ws:hi\n" {
		t.Fatalf("unexpected ext WS echo %q err=%v", line, err)
	}
	t3 := bridge.ExtTicketFor(key)
	if t3 == "" || t3 == "stale-ext-ws" {
		t.Fatalf("expected renewed ticket after WS recovery, got %q", t3)
	}
}
