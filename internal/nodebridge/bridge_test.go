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

func startBridgeTestKongd(t *testing.T) (*kongd.Server, *kongrpc.Client, string) {
	t.Helper()
	dir := t.TempDir()
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:       dir,
		ExtraListeners: []string{"tcp://127.0.0.1:0"},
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

	var st kongproto.ServerStatus
	if _, err := cli.Call(context.Background(), "server.status", struct{}{}, &st); err != nil {
		t.Fatalf("server.status: %v", err)
	}
	var tcpEndpoint string
	for _, li := range st.Listeners {
		if li.Transport == "tcp" && len(li.Addresses) > 0 {
			tcpEndpoint = "tcp://" + li.Addresses[0]
			break
		}
	}
	if tcpEndpoint == "" {
		t.Fatalf("no tcp listener found on test kongd")
	}
	return srv, cli, tcpEndpoint
}

func TestNodeBridgeEndToEndLoopbackWSAndMediaCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	_, cliA, _ := startBridgeTestKongd(t)
	_, cliB, tcpB := startBridgeTestKongd(t)

	tokBforA, _, err := cliB.MintPairedClient(ctx, "Ingress A")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}
	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        "host:target-b",
			Label:     "Target B",
			Endpoints: []string{tcpB},
			Token:     tokBforA,
		},
	}); err != nil {
		t.Fatalf("hosts.put B on A: %v", err)
	}

	// Wait until target-b is online in A's mesh.
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		var list kongrpc.MeshNodesListOutput
		if _, err := cliA.Call(ctx, "mesh.nodes.list", struct{}{}, &list); err == nil {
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
	mediaURL := bridge.MediaStreamURL(gateway, "host:target-b", vidPath)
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
