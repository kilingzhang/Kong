//go:build !ios && !android

package kongd

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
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
)

func TestNodeProxyCrossNodeHTTPWebSocketSSRFAndMediaRange(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Spin up Ingress A and Target B.
	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpB := findTCPListenerEndpoint(t, srvB)
	_, portBStr, _ := net.SplitHostPort(strings.TrimPrefix(tcpB, "tcp://"))
	kongdPortB, _ := strconv.Atoi(portBStr)

	connectLocal := func(dir string) *kongrpc.Client {
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config: daemonctl.Config{
				StateDir:   dir,
				SocketPath: filepath.Join(dir, "s.sock"),
				Endpoint:   "unix://" + filepath.Join(dir, "s.sock"),
			},
		})
		if err != nil {
			t.Fatalf("connect %s: %v", dir, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli
	}
	cliA := connectLocal(dirA)
	cliB := connectLocal(dirB)

	tokBforA, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}
	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        "host:node-b",
			Label:     "Dev Node B",
			Endpoints: []string{tcpB},
			Token:     tokBforA,
		},
	}); err != nil {
		t.Fatalf("hosts.put B on A: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliA, "host:node-b")

	// Start a mock Vite-like dev server listening on 127.0.0.1:<port> supporting HTTP + WebSocket echo.
	devServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", 500)
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: mock-ok\r\n\r\n")
			line, _ := rw.ReadString('\n')
			_, _ = io.WriteString(conn, "echo-from-b:"+line)
			return
		}
		w.Header().Set("X-Served-By", "dev-server-on-node-b")
		w.Header().Set("Content-Type", "text/plain")
		_, _ = fmt.Fprintf(w, "hello-b path=%s q=%s host=%s ticket=%q",
			r.URL.Path, r.URL.RawQuery, r.Host, r.Header.Get(loopbackTicketHeader))
	}))
	defer devServer.Close()
	_, devPortStr, _ := net.SplitHostPort(strings.TrimPrefix(devServer.URL, "http://"))
	devPort, _ := strconv.Atoi(devPortStr)

	// 1. SSRF Guard: workspace.loopback_ticket refuses kongd B's own listening TCP port (403).
	var forbiddenTicket kongrpc.LoopbackTicketOutput
	if _, err := cliA.CallNode(ctx, "host:node-b", "workspace.loopback_ticket", kongrpc.LoopbackTicketInput{Port: kongdPortB}, &forbiddenTicket); err == nil {
		t.Fatalf("expected 403 error requesting ticket for kongd B own listening port %d", kongdPortB)
	}

	// 2. Issue valid loopback ticket on Node B via Ingress A.
	var ticketOut kongrpc.LoopbackTicketOutput
	if _, err := cliA.CallNode(ctx, "host:node-b", "workspace.loopback_ticket", kongrpc.LoopbackTicketInput{Port: devPort}, &ticketOut); err != nil {
		t.Fatalf("CallNode workspace.loopback_ticket on B: %v", err)
	}
	if ticketOut.Ticket == "" || ticketOut.Port != devPort {
		t.Fatalf("unexpected loopback ticket output: %+v", ticketOut)
	}

	httpClientA := &http.Client{
		Transport: &http.Transport{
			DialContext: func(c context.Context, _, _ string) (net.Conn, error) {
				return cliA.DialRaw(c)
			},
		},
	}

	// 3. Cross-node HTTP request through Ingress A -> Target B -> devServer.
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("http://localhost/api/mesh/node/host:node-b/api/node/loopback/%d/app/index.html?v=42", devPort), nil)
	cliA.PrepareExtensionHTTPRequest(req)
	req.Header.Set(loopbackTicketHeader, ticketOut.Ticket)
	resp, err := httpClientA.Do(req)
	if err != nil {
		t.Fatalf("cross-node loopback GET failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, string(body))
	}
	if resp.Header.Get("X-Served-By") != "dev-server-on-node-b" {
		t.Fatalf("missing upstream header: %v", resp.Header)
	}
	if !strings.Contains(string(body), "hello-b path=/app/index.html q=v=42") || !strings.Contains(string(body), `ticket=""`) {
		t.Fatalf("unexpected proxied body (ticket header must be stripped before reaching dev server): %s", string(body))
	}

	// 4. Security checks:
	// 4a. Missing ticket -> 401 Unauthorized.
	reqNoTicket, _ := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("http://localhost/api/mesh/node/host:node-b/api/node/loopback/%d/", devPort), nil)
	cliA.PrepareExtensionHTTPRequest(reqNoTicket)
	rNoTok, err := httpClientA.Do(reqNoTicket)
	if err != nil {
		t.Fatalf("no-ticket request failed: %v", err)
	}
	rNoTok.Body.Close()
	if rNoTok.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without ticket, got %d", rNoTok.StatusCode)
	}

	// 4b. Targeting /api/control via loopback proxy -> 403 Forbidden.
	reqCtrl, _ := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("http://localhost/api/mesh/node/host:node-b/api/node/loopback/%d/api/control", devPort), nil)
	cliA.PrepareExtensionHTTPRequest(reqCtrl)
	reqCtrl.Header.Set(loopbackTicketHeader, ticketOut.Ticket)
	rCtrl, err := httpClientA.Do(reqCtrl)
	if err != nil {
		t.Fatalf("control-path probe failed: %v", err)
	}
	rCtrl.Body.Close()
	if rCtrl.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 targeting /api/control via loopback proxy, got %d", rCtrl.StatusCode)
	}

	// 4c. Targeting kongd B's own listening port directly -> 403 Forbidden.
	reqOwnPort, _ := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("http://localhost/api/mesh/node/host:node-b/api/node/loopback/%d/api/status", kongdPortB), nil)
	cliA.PrepareExtensionHTTPRequest(reqOwnPort)
	reqOwnPort.Header.Set(loopbackTicketHeader, ticketOut.Ticket)
	rOwn, err := httpClientA.Do(reqOwnPort)
	if err != nil {
		t.Fatalf("own-port probe failed: %v", err)
	}
	rOwn.Body.Close()
	if rOwn.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 targeting kongd B own port %d, got %d", kongdPortB, rOwn.StatusCode)
	}

	// 4d. Disallowed mesh proxy inner path (/api/control) -> 403 Forbidden.
	reqBadMesh, _ := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://localhost/api/mesh/node/host:node-b/api/control", nil)
	cliA.PrepareExtensionHTTPRequest(reqBadMesh)
	rBadMesh, err := httpClientA.Do(reqBadMesh)
	if err != nil {
		t.Fatalf("disallowed mesh path probe failed: %v", err)
	}
	rBadMesh.Body.Close()
	if rBadMesh.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed mesh path /api/control, got %d", rBadMesh.StatusCode)
	}

	// 5. Cross-node WebSocket Upgrade + full-duplex echo through A -> B -> devServer.
	wsConn, err := cliA.DialRaw(ctx)
	if err != nil {
		t.Fatalf("DialRaw to A for WS: %v", err)
	}
	defer wsConn.Close()
	_ = wsConn.SetDeadline(time.Now().Add(5 * time.Second))
	wsPath := fmt.Sprintf("/api/mesh/node/host:node-b/api/node/loopback/%d/hmr", devPort)
	_, err = io.WriteString(wsConn, fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: localhost\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n%s: %s\r\n\r\n",
		wsPath, loopbackTicketHeader, ticketOut.Ticket,
	))
	if err != nil {
		t.Fatalf("write WS upgrade: %v", err)
	}
	wsReader := bufio.NewReader(wsConn)
	wsResp, err := http.ReadResponse(wsReader, &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("read WS upgrade response: %v", err)
	}
	if wsResp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected 101 Switching Protocols, got %d", wsResp.StatusCode)
	}
	if _, err := io.WriteString(wsConn, "ping-hmr\n"); err != nil {
		t.Fatalf("write WS payload: %v", err)
	}
	echoLine, err := wsReader.ReadString('\n')
	if err != nil {
		t.Fatalf("read WS echo: %v", err)
	}
	if echoLine != "echo-from-b:ping-hmr\n" {
		t.Fatalf("unexpected WS echo: %q", echoLine)
	}

	// 6. Cross-node Range media download (206 Partial Content) from a project on Node B via Ingress A.
	projB := t.TempDir()
	if _, _, err := srvB.agent.AddProject("MediaProjB", projB); err != nil {
		t.Fatalf("add project on B: %v", err)
	}
	mediaFile := filepath.Join(projB, "sample.bin")
	if err := os.WriteFile(mediaFile, []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"), 0644); err != nil {
		t.Fatalf("write media file: %v", err)
	}
	reqRange, _ := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://localhost/api/mesh/node/host:node-b/api/fs/download?path="+url.QueryEscape(mediaFile), nil)
	cliA.PrepareExtensionHTTPRequest(reqRange)
	reqRange.Header.Set("Range", "bytes=10-15")
	rRange, err := httpClientA.Do(reqRange)
	if err != nil {
		t.Fatalf("cross-node media Range GET failed: %v", err)
	}
	rangeBytes, _ := io.ReadAll(rRange.Body)
	rRange.Body.Close()
	if rRange.StatusCode != http.StatusPartialContent || string(rangeBytes) != "ABCDEF" {
		t.Fatalf("expected 206 'ABCDEF', got %d %q", rRange.StatusCode, string(rangeBytes))
	}

	// 7. workspace.ports.list RPC works cross-node and validates bad workspace.ports.stop PID.
	var portsOut kongrpc.WorkspacePortsListOutput
	if _, err := cliA.CallNode(ctx, "host:node-b", "workspace.ports.list", kongrpc.WorkspacePortsListInput{RootPath: projB}, &portsOut); err != nil {
		t.Fatalf("workspace.ports.list on B failed: %v", err)
	}
	var stopResp json.RawMessage
	if _, err := cliA.CallNode(ctx, "host:node-b", "workspace.ports.stop", kongrpc.WorkspacePortStopInput{RootPath: projB, PID: 999999}, &stopResp); err == nil {
		t.Fatalf("expected workspace.ports.stop for non-owned PID to fail")
	}

	// 8. Self-node passthrough on /api/mesh/node/<srvA.hostID>/... works cleanly without error.
	_ = srvA
	var localTicket kongrpc.LoopbackTicketOutput
	if _, err := cliA.Call(ctx, "workspace.loopback_ticket", kongrpc.LoopbackTicketInput{Port: devPort}, &localTicket); err != nil {
		t.Fatalf("local loopback_ticket on A failed: %v", err)
	}
	reqSelf, _ := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("http://localhost/api/mesh/node/%s/api/node/loopback/%d/self-check", srvA.hostID, devPort), nil)
	cliA.PrepareExtensionHTTPRequest(reqSelf)
	reqSelf.Header.Set(loopbackTicketHeader, localTicket.Ticket)
	rSelf, err := httpClientA.Do(reqSelf)
	if err != nil {
		t.Fatalf("self-node mesh passthrough failed: %v", err)
	}
	selfBody, _ := io.ReadAll(rSelf.Body)
	rSelf.Body.Close()
	if rSelf.StatusCode != http.StatusOK || !strings.Contains(string(selfBody), "path=/self-check") {
		t.Fatalf("unexpected self-node passthrough response: %d %s", rSelf.StatusCode, string(selfBody))
	}

	// 9. Cross-node raw binary attachment upload through /api/mesh/node/host:node-b/api/fs/upload (no Base64 RPC fallback).
	uploadPayload := make([]byte, kongrpc.MaxUploadChunkBytes+32768)
	for i := range uploadPayload {
		uploadPayload[i] = byte((i*29 + 11) & 0xff)
	}
	uploadSrc := filepath.Join(t.TempDir(), "mesh-clip.mp4")
	if err := os.WriteFile(uploadSrc, uploadPayload, 0o600); err != nil {
		t.Fatalf("write upload source: %v", err)
	}
	directRemotePath, err := cliA.UploadNodeAttachmentFile(ctx, "host:node-b", uploadSrc, "mesh-clip.mp4", "video/mp4")
	if err != nil {
		t.Fatalf("UploadNodeAttachmentFile cross-node failed: path=%q err=%v", directRemotePath, err)
	}
	if !strings.HasPrefix(directRemotePath, dirB) {
		t.Fatalf("expected uploaded file stored in node B state dir %q, got %q", dirB, directRemotePath)
	}
	gotUploaded, err := os.ReadFile(directRemotePath)
	if err != nil || string(gotUploaded) != string(uploadPayload) {
		t.Fatalf("cross-node uploaded payload mismatch: len=%d err=%v", len(gotUploaded), err)
	}
}

func TestNodeProxyReusesLoopbackAndPeerHTTPTransports(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpB := findTCPListenerEndpoint(t, srvB)

	connectLocal := func(dir string) *kongrpc.Client {
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config: daemonctl.Config{
				StateDir:   dir,
				SocketPath: filepath.Join(dir, "s.sock"),
				Endpoint:   "unix://" + filepath.Join(dir, "s.sock"),
			},
		})
		if err != nil {
			t.Fatalf("connect %s: %v", dir, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli
	}
	cliA := connectLocal(dirA)
	cliB := connectLocal(dirB)
	tokBforA, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}
	rec := kongproto.HostRecord{
		ID:        "host:node-b",
		Label:     "Dev Node B",
		Endpoints: []string{tcpB},
		Token:     tokBforA,
	}
	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{Host: rec}); err != nil {
		t.Fatalf("hosts.put B on A: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliA, rec.ID)

	trLB1 := srvA.loopbackHTTPTransport()
	trLB2 := srvA.loopbackHTTPTransport()
	if trLB1 == nil || trLB1 != trLB2 {
		t.Fatalf("expected shared loopback transport, got %p vs %p", trLB1, trLB2)
	}
	trDH1 := srvA.deviceHubHTTPTransport()
	trDH2 := srvA.deviceHubHTTPTransport()
	if trDH1 == nil || trDH1 != trDH2 {
		t.Fatalf("expected shared device hub transport, got %p vs %p", trDH1, trDH2)
	}

	_, trPeer1, ok1 := srvA.transports.peerHub.PeerProxyTransport(rec.ID)
	_, trPeer2, ok2 := srvA.transports.peerHub.PeerProxyTransport(rec.ID)
	if !ok1 || !ok2 || trPeer1 == nil || trPeer1 != trPeer2 {
		t.Fatalf("expected pooled peer proxy transport reuse, got ok=(%v,%v) ptrs=(%p,%p)", ok1, ok2, trPeer1, trPeer2)
	}
}
