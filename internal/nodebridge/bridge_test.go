package nodebridge_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
)

func TestParseLocalhostURL(t *testing.T) {
	cases := []struct {
		in      string
		port    int
		subpath string
		ok      bool
	}{
		{"http://localhost:5173/dashboard?tab=1#top", 5173, "/dashboard?tab=1#top", true},
		{"http://127.0.0.1:3000", 3000, "/", true},
		{"https://[::1]:8443/api", 8443, "/api", true},
		{"http://localhost/", 80, "/", true},
		{"https://example.com:5173/", 0, "", false},
		{"ws://localhost:5173/", 0, "", false},
	}
	for _, tc := range cases {
		p, sub, ok := nodebridge.ParseLocalhostURL(tc.in)
		if ok != tc.ok || p != tc.port || sub != tc.subpath {
			t.Errorf("ParseLocalhostURL(%q) = (%d, %q, %v), want (%d, %q, %v)",
				tc.in, p, sub, ok, tc.port, tc.subpath, tc.ok)
		}
	}
}

// bridgeTestDevice is how another test server reaches one on its device
// link.
type bridgeTestDevice struct {
	endpoint    string
	directAddrs []string
}

// startBridgeTestKongd runs a test server. With linked, its device link is
// up on local addresses only (no relay, no discovery), and the test is
// skipped on a machine with no local address to link on.
func startBridgeTestKongd(t *testing.T, linked bool) (*kongd.Server, *kongrpc.Client, bridgeTestDevice) {
	t.Helper()
	dir := t.TempDir()
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:                dir,
		IrohP2PEnabled:          linked,
		IrohDisableDefaultRelay: linked,
		IrohDisableDiscovery:    linked,
	})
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
		c, cErr := kongrpc.ConnectControl(context.Background(), kongrpc.ClientOptions{
			Config: cfg,
		})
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

	if !linked {
		return srv, cli, bridgeTestDevice{}
	}
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		var st kongproto.ServerStatus
		if err := cli.Call(context.Background(), "server.status", struct{}{}, &st); err != nil {
			t.Fatalf("server.status: %v", err)
		}
		if st.Network.IrohEndpointID != "" && len(st.Network.IrohDirectAddrs) > 0 {
			return srv, cli, bridgeTestDevice{
				endpoint:    kongproto.FormatIrohP2PEndpoint(st.Network.IrohEndpointID),
				directAddrs: st.Network.IrohDirectAddrs,
			}
		}
	}
	t.Skip("no device link with a local address on this machine")
	return nil, nil, bridgeTestDevice{}
}

func TestNodeBridgeEndToEndLoopbackWSAndMediaCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	_, cliA, _ := startBridgeTestKongd(t, true)
	_, cliB, devB := startBridgeTestKongd(t, true)

	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:              "host:target-b",
			Label:           "Target B",
			Endpoints:       []string{devB.endpoint},
			IrohDirectAddrs: devB.directAddrs,
		},
	}); err != nil {
		t.Fatalf("hosts.put B on A: %v", err)
	}
	// A and B become one another's devices: B shows a code, A joins with
	// its link.
	codeB, err := cliB.DevicesLink(ctx)
	if err != nil {
		t.Fatalf("devices link on B: %v", err)
	}
	if _, err := cliA.DevicesJoin(ctx, kongproto.DevicesJoinInput{Link: codeB.Link}); err != nil {
		t.Fatalf("A joins B: %v", err)
	}

	// Wait until target-b is online in A's mesh.
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		var list kongrpc.MeshNodesListOutput
		if err := cliA.Call(ctx, "mesh.nodes.list", struct{}{}, &list); err == nil {
			online := false
			for _, n := range list.Nodes {
				if n.ID == "host:target-b" && n.Online {
					online = true
					break
				}
			}
			if online {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Spin up mock localhost web app on B.
	devApp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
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
			_, _ = io.WriteString(conn, "bridge-ws:"+msg)
			return
		}
		_, _ = fmt.Fprintf(w, "node-b-webapp path=%s lang=%s", r.URL.Path, r.Header.Get("Accept-Language"))
	}))
	defer devApp.Close()
	_, pStr, _ := net.SplitHostPort(strings.TrimPrefix(devApp.URL, "http://"))
	devPort, _ := strconv.Atoi(pStr)

	var bridge nodebridge.Bridge
	bridge.SetLocale("zh-Hans")
	if bridge.ActiveListenerCount() != 0 {
		t.Fatalf("idle bridge must open 0 ports, got %d", bridge.ActiveListenerCount())
	}

	gateway := func() *kongrpc.Client { return cliA }

	// 1. Open bridged URL for target-b's localhost:<devPort>.
	localURL, err := bridge.EnsureLoopbackPortURL(gateway, "host:target-b", devPort, "/preview")
	if err != nil {
		t.Fatalf("EnsureLoopbackPortURL: %v", err)
	}
	if bridge.LoopbackPortCount() != 1 || bridge.ActiveListenerCount() != 1 {
		t.Fatalf("expected 1 active loopback listener, got ports=%d total=%d", bridge.LoopbackPortCount(), bridge.ActiveListenerCount())
	}
	resp, err := http.Get(localURL)
	if err != nil {
		t.Fatalf("GET bridged URL %s: %v", localURL, err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "node-b-webapp path=/preview") || !strings.Contains(string(body), "zh-CN") {
		t.Fatalf("unexpected bridged HTTP response: %d %q", resp.StatusCode, string(body))
	}

	// 2. WebSocket through the same client-local Origin.
	rawAddr := strings.TrimPrefix(strings.Split(localURL, "/preview")[0], "http://")
	wsConn, err := net.DialTimeout("tcp", rawAddr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial bridged ws addr %s: %v", rawAddr, err)
	}
	defer wsConn.Close()
	_ = wsConn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(wsConn, "GET /hmr HTTP/1.1\r\nHost: "+rawAddr+"\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
	wsR := bufio.NewReader(wsConn)
	wsResp, err := http.ReadResponse(wsR, &http.Request{Method: http.MethodGet})
	if err != nil || wsResp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected 101 through NodeWebBridge, got resp=%v err=%v", wsResp, err)
	}
	_, _ = io.WriteString(wsConn, "hello-vite\n")
	gotLine, err := wsR.ReadString('\n')
	if err != nil || gotLine != "bridge-ws:hello-vite\n" {
		t.Fatalf("unexpected bridged WS echo: %q err=%v", gotLine, err)
	}

	// 3. Cross-node MediaStreamURL Range streaming through A -> B.
	projDir := t.TempDir()
	if _, err := cliB.CallRaw(ctx, "agent.project.add", map[string]string{"name": "BridgeProj", "root_path": projDir}); err != nil {
		t.Fatalf("add project on B: %v", err)
	}
	vidPath := filepath.Join(projDir, "clip.mp4")
	if err := os.WriteFile(vidPath, []byte("abcdefghijklmnopqrstuvwxyz"), 0644); err != nil {
		t.Fatalf("write clip: %v", err)
	}
	mediaURL := bridge.MediaStreamURL(gateway, plainFiles{gateway}, "host:target-b", vidPath)
	if mediaURL == "" {
		t.Fatalf("expected non-empty MediaStreamURL")
	}
	mReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, mediaURL, nil)
	mReq.Header.Set("Range", "bytes=3-7")
	mResp, err := http.DefaultClient.Do(mReq)
	if err != nil {
		t.Fatalf("Range GET via MediaStreamURL: %v", err)
	}
	mBody, _ := io.ReadAll(mResp.Body)
	mResp.Body.Close()
	if mResp.StatusCode != http.StatusPartialContent || string(mBody) != "defgh" {
		t.Fatalf("expected 206 'defgh', got %d %q", mResp.StatusCode, string(mBody))
	}

	// 4. CloseLoopbackPort and CloseAll release every open listener cleanly.
	bridge.CloseLoopbackPort("host:target-b", devPort)
	if bridge.LoopbackPortCount() != 0 {
		t.Fatalf("expected 0 loopback port listeners after CloseLoopbackPort, got %d", bridge.LoopbackPortCount())
	}
	bridge.CloseAll()
	if bridge.ActiveListenerCount() != 0 {
		t.Fatalf("expected 0 active listeners after CloseAll, got %d", bridge.ActiveListenerCount())
	}
}

func dialBridgeWSUpgrade(t *testing.T, addr, reqPath string) (*http.Response, net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	req := "GET " + reqPath + " HTTP/1.1\r\n" +
		"Host: " + addr + "\r\n" +
		"Connection: Upgrade\r\n" +
		"Upgrade: websocket\r\n" +
		"Sec-WebSocket-Version: 13\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		conn.Close()
		t.Fatalf("write WS upgrade request: %v", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		conn.Close()
		t.Fatalf("read WS upgrade response: %v", err)
	}
	return resp, conn, br
}

func TestLoopbackPortProxyWS401InvalidatesTicket(t *testing.T) {
	_, cli, _ := startBridgeTestKongd(t, false)

	devApp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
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
			_, _ = io.WriteString(conn, "echo:"+msg)
			return
		}
		_, _ = fmt.Fprint(w, "ok")
	}))
	defer devApp.Close()
	_, pStr, _ := net.SplitHostPort(strings.TrimPrefix(devApp.URL, "http://"))
	devPort, _ := strconv.Atoi(pStr)

	var b nodebridge.Bridge
	t.Cleanup(b.CloseAll)
	gateway := func() *kongrpc.Client { return cli }

	localURL, err := b.EnsureLoopbackPortURL(gateway, "", devPort, "/hmr")
	if err != nil {
		t.Fatalf("EnsureLoopbackPortURL: %v", err)
	}
	u, err := url.Parse(localURL)
	if err != nil {
		t.Fatalf("parse URL %q: %v", localURL, err)
	}

	// Warm up a valid cached ticket through WebSocket upgrade.
	resp1, conn1, br1 := dialBridgeWSUpgrade(t, u.Host, "/hmr")
	if resp1.StatusCode != http.StatusSwitchingProtocols {
		conn1.Close()
		t.Fatalf("expected initial 101, got %d", resp1.StatusCode)
	}
	_, _ = io.WriteString(conn1, "hello\n")
	line, err := br1.ReadString('\n')
	conn1.Close()
	if err != nil || line != "echo:hello\n" {
		t.Fatalf("unexpected initial WS echo %q err=%v", line, err)
	}

	origTicket := b.LoopbackTicketForTest("", devPort)
	if origTicket == "" {
		t.Fatalf("expected cached loopback ticket after initial upgrade")
	}
	b.InvalidateLoopbackTicketForTest("", devPort, "different-ticket")
	if got := b.LoopbackTicketForTest("", devPort); got != origTicket {
		t.Fatalf("InvalidateLoopbackTicketForTest cleared non-matching ticket: got %q want %q", got, origTicket)
	}

	// Inject a stale unexpired ticket so upstream kongd rejects the WS handshake with 401.
	b.SetLoopbackTicketForTest("", devPort, "stale-lb-ticket", time.Now().Add(time.Hour).UnixMilli())
	resp2, conn2, _ := dialBridgeWSUpgrade(t, u.Host, "/hmr")
	resp2.Body.Close()
	conn2.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on stale loopback WS ticket, got %d", resp2.StatusCode)
	}
	if got := b.LoopbackTicketForTest("", devPort); got != "" {
		t.Fatalf("expected cached loopback ticket cleared after WS 401, still have %q", got)
	}

	// Next WS upgrade automatically renews a valid ticket and succeeds.
	resp3, conn3, br3 := dialBridgeWSUpgrade(t, u.Host, "/hmr")
	defer conn3.Close()
	if resp3.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected 101 after renewal, got %d", resp3.StatusCode)
	}
	_, _ = io.WriteString(conn3, "renewed\n")
	line3, err := br3.ReadString('\n')
	if err != nil || line3 != "echo:renewed\n" {
		t.Fatalf("unexpected renewed WS echo %q err=%v", line3, err)
	}
	if cur := b.LoopbackTicketForTest("", devPort); cur == "" || cur == "stale-lb-ticket" {
		t.Fatalf("expected renewed valid loopback ticket, got %q", cur)
	}
}

func TestDeviceLoopbackProxyWS401InvalidatesTicket(t *testing.T) {
	_, cli, _ := startBridgeTestKongd(t, false)

	var b nodebridge.Bridge
	t.Cleanup(b.CloseAll)
	gateway := func() *kongrpc.Client { return cli }

	viewerURL, err := b.EnsureDeviceViewerURL(gateway, nodebridge.DeviceViewerParams{
		DeviceID: "SIM-1",
		Platform: kongproto.PlatformIOS,
		Name:     "Test iPhone",
	})
	if err != nil {
		t.Fatalf("EnsureDeviceViewerURL: %v", err)
	}
	u, err := url.Parse(viewerURL)
	if err != nil {
		t.Fatalf("parse URL %q: %v", viewerURL, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	origTicket, err := b.EnsureDeviceTicketForTest(ctx, cli, "")
	if err != nil || origTicket == "" {
		t.Fatalf("initial EnsureDeviceTicketForTest failed: ticket=%q err=%v", origTicket, err)
	}
	b.InvalidateDeviceTicketForTest("", "different-device-ticket")
	if got := b.DeviceTicketForTest(""); got != origTicket {
		t.Fatalf("InvalidateDeviceTicketForTest cleared non-matching device ticket: got %q want %q", got, origTicket)
	}

	// Overwrite with an unexpired stale ticket and send a WS upgrade through /api/device-hub/*.
	b.SetDeviceTicketForTest("", "stale-device-ticket", time.Now().Add(time.Hour).UnixMilli())
	resp, conn, _ := dialBridgeWSUpgrade(t, u.Host, kongproto.HubRoutePrefix+"/vendor/serve-sim/helper/ws?device=SIM-1")
	resp.Body.Close()
	conn.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on stale device WS ticket, got %d", resp.StatusCode)
	}
	if got := b.DeviceTicketForTest(""); got != "" {
		t.Fatalf("expected cached device ticket cleared after WS 401, still have %q", got)
	}

	renewed, err := b.EnsureDeviceTicketForTest(ctx, cli, "")
	if err != nil || renewed == "" || renewed == "stale-device-ticket" {
		t.Fatalf("expected renewed device ticket, got %q err=%v", renewed, err)
	}
}

// plainFiles keeps nothing.
type plainFiles struct{ client nodebridge.GatewayProvider }

func (p plainFiles) ReadFile(ctx context.Context, ask kongrpc.FileAsk, dst io.Writer, road func(io.Writer) io.Writer) (kongrpc.FileSent, error) {
	return p.client().ReadNodeFile(ctx, ask, road(dst))
}

func (p plainFiles) ReadVideoPiece(ctx context.Context, node, path, part string, dst io.Writer, road func(io.Writer) io.Writer) error {
	_, err := p.client().ReadVideoPart(ctx, node, path, part, "", road(dst))
	return err
}
