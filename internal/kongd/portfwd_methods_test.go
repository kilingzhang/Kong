//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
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
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/portfwd"
)

func newPortfwdTestServer(t *testing.T, extra daemonctl.Config) (*Server, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "kong-pf-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	cfg := extra
	cfg.StateDir = dir
	cfg.DisableMCPHTTP = true
	srv, err := NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	return srv, dir
}

func startEchoTCPServer(t *testing.T) (int, net.Listener) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf, rErr := io.ReadAll(conn)
				if rErr == nil {
					_, _ = conn.Write(append([]byte("echo:"), buf...))
				}
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, ln
}

func TestPortfwdTicketPolicyOwnPortSingleUseAndExpiry(t *testing.T) {
	srv, _ := newPortfwdTestServer(t, daemonctl.Config{})

	uid := os.Getuid()
	localP := kongproto.Principal{Kind: kongproto.PrincipalKindLocal, Transport: "unix", UID: &uid}
	pairedA := kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionPairedBearer, PairedClientID: "dev-a"}
	pairedB := kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionPairedBearer, PairedClientID: "dev-b"}
	unverified := kongproto.Principal{Kind: "stranger"}

	// 1. Unauthenticated caller cannot mint a ticket.
	rawPayload, _ := json.Marshal(map[string]any{"target_host": "127.0.0.1", "target_port": 9000})
	if _, apiErr := srv.portfwdTicket(context.Background(), unverified, rawPayload); apiErr == nil || apiErr.Status != 403 {
		t.Fatalf("expected 403 for unverified caller, got %v", apiErr)
	}

	// 2. Own listening port is refused.
	srv.mu.Lock()
	srv.listeners = append(srv.listeners, kongproto.ListenerInfo{Addresses: []string{"127.0.0.1:19421"}})
	srv.mu.Unlock()
	ownPayload, _ := json.Marshal(map[string]any{"target_host": "127.0.0.1", "target_port": 19421})
	if _, apiErr := srv.portfwdTicket(context.Background(), localP, ownPayload); apiErr == nil || apiErr.Status != 403 {
		t.Fatalf("expected 403 for own listening port, got %v", apiErr)
	}

	// 3. LAN IP is rejected by default (PortForwardAllowLAN == false), allowed after opt-in.
	lanPayload, _ := json.Marshal(map[string]any{"target_host": "192.168.1.55", "target_port": 5432})
	if _, apiErr := srv.portfwdTicket(context.Background(), localP, lanPayload); apiErr == nil || apiErr.Status != 403 {
		t.Fatalf("expected 403 for LAN IP when PortForwardAllowLAN=false, got %v", apiErr)
	}
	subjLocal := srv.remoteHost.Subject(localP)
	subjLocal.kind = remoteHostSubjectLocalUI
	if err := srv.remoteHost.SetSettings(subjLocal, kongproto.RemoteHostSettings{PortForwardAllowLAN: true}); err != nil {
		t.Fatalf("SetSettings: %v", err)
	}
	if !srv.remoteHost.PortForwardAllowLAN() {
		t.Fatal("expected PortForwardAllowLAN() == true after SetSettings")
	}
	if _, apiErr := srv.portfwdTicket(context.Background(), localP, lanPayload); apiErr != nil {
		t.Fatalf("expected LAN IP allowed after opt-in, got %v", apiErr)
	}

	// 4. Cloud metadata IP is ALWAYS rejected even with PortForwardAllowLAN=true.
	metaPayload, _ := json.Marshal(map[string]any{"target_host": "169.254.169.254", "target_port": 80})
	if _, apiErr := srv.portfwdTicket(context.Background(), localP, metaPayload); apiErr == nil || apiErr.Status != 403 {
		t.Fatalf("expected 403 for 169.254.169.254, got %v", apiErr)
	}

	// 5. Single-use ticket bound to (principalKey, targetHost, targetPort).
	res, apiErr := srv.portfwdTicket(context.Background(), pairedA, rawPayload)
	if apiErr != nil {
		t.Fatalf("portfwdTicket(pairedA): %v", apiErr)
	}
	tkt := res.(kongproto.PortForwardTicket)
	if tkt.Ticket == "" || tkt.TargetHost != "127.0.0.1" || tkt.TargetPort != 9000 {
		t.Fatalf("unexpected ticket: %+v", tkt)
	}
	pm := srv.portfwdState()
	now := time.Now()
	if _, ok := pm.consumeTicket(tkt.Ticket, portfwdPrincipalKey(pairedB), "127.0.0.1", 9000, now); ok {
		t.Fatal("pairedB must not consume pairedA ticket")
	}
	if _, ok := pm.consumeTicket(tkt.Ticket, portfwdPrincipalKey(pairedA), "127.0.0.1", 9001, now); ok {
		t.Fatal("mismatched port must not consume ticket")
	}
	if _, ok := pm.consumeTicket(tkt.Ticket, portfwdPrincipalKey(pairedA), "127.0.0.1", 9000, now.Add(16*time.Second)); ok {
		t.Fatal("expired ticket must be rejected")
	}
	// Re-issue and verify single-use consumption.
	res2, apiErr := srv.portfwdTicket(context.Background(), pairedA, rawPayload)
	if apiErr != nil {
		t.Fatalf("re-issue: %v", apiErr)
	}
	tkt2 := res2.(kongproto.PortForwardTicket)
	if _, ok := pm.consumeTicket(tkt2.Ticket, portfwdPrincipalKey(pairedA), "127.0.0.1", 9000, now); !ok {
		t.Fatal("first valid consume should succeed")
	}
	if _, ok := pm.consumeTicket(tkt2.Ticket, portfwdPrincipalKey(pairedA), "127.0.0.1", 9000, now); ok {
		t.Fatal("second consume of single-use ticket must fail")
	}
}

func TestPortfwdHTTPTunnelUpgradeHalfCloseCapTimeoutAndAudit(t *testing.T) {
	srv, _ := newPortfwdTestServer(t, daemonctl.Config{})
	targetPort, _ := startEchoTCPServer(t)

	sumA, err := srv.transports.pairing.create(kongproto.HostCard{
		HostID:         srv.hostID,
		Label:          "Host",
		Endpoints:      []string{"https://127.0.0.1:8421"},
		TLSFingerprint: srv.network.TLSFingerprint,
	})
	if err != nil {
		t.Fatalf("create pairing: %v", err)
	}
	tokA, _, _, err := srv.transports.pairing.exchangeSummary(sumA.Bundle.Token, "Client A", nil)
	if err != nil {
		t.Fatalf("exchangeSummary A: %v", err)
	}
	credA, ok := srv.transports.pairing.markAuthenticated(tokA)
	if !ok {
		t.Fatal("markAuthenticated A failed")
	}
	pA := kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionPairedBearer, PairedClientID: credA.ID}

	// Serve via pairing_remote_serve.go's remoteServeHandler.
	httpSrv := httptest.NewServer(srv.remoteServeHandler(func(*http.Request) (kongproto.Principal, error) {
		return pA, nil
	}))
	defer httpSrv.Close()

	// Issue ticket for pA -> targetPort.
	payload, _ := json.Marshal(map[string]any{"target_host": "127.0.0.1", "target_port": targetPort})
	rawTkt, apiErr := srv.portfwdTicket(context.Background(), pA, payload)
	if apiErr != nil {
		t.Fatalf("portfwdTicket: %v", apiErr)
	}
	tkt := rawTkt.(kongproto.PortForwardTicket)

	rawConn, err := net.Dial("tcp", strings.TrimPrefix(httpSrv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	hdr := http.Header{"Authorization": []string{"Bearer " + tokA}}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	tunnelPath := "/api/portfwd/tunnel?ticket=" + tkt.Ticket + "&target_host=127.0.0.1&target_port=" + strconv.Itoa(targetPort)
	tunConn, err := portfwd.ClientUpgrade(ctx, rawConn, tunnelPath, "localhost", hdr)
	if err != nil {
		t.Fatalf("ClientUpgrade: %v", err)
	}

	const secretPayload = "SECRET-TCP-PAYLOAD-MUST-NOT-BE-LOGGED"
	_, _ = io.WriteString(tunConn, secretPayload)
	if cw, ok := tunConn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
	got, err := io.ReadAll(tunConn)
	_ = tunConn.Close()
	if err != nil || string(got) != "echo:"+secretPayload {
		t.Fatalf("tunnel roundtrip = (%q, %v), want echo:%s", string(got), err, secretPayload)
	}

	// Verify audit records contain connect & close and ZERO TCP payload.
	auditPath := filepath.Join(srv.cfg.StateDir, remoteHostAuditFileName)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rawAudit, rErr := os.ReadFile(auditPath)
		if rErr == nil && strings.Contains(string(rawAudit), "portfwd.connect") && strings.Contains(string(rawAudit), "portfwd.close") {
			if strings.Contains(string(rawAudit), secretPayload) {
				t.Fatalf("audit log leaked TCP payload: %s", string(rawAudit))
			}
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	rawAudit, err := os.ReadFile(auditPath)
	if err != nil || !strings.Contains(string(rawAudit), "portfwd.connect") || !strings.Contains(string(rawAudit), "portfwd.close") {
		t.Fatalf("expected portfwd.connect and portfwd.close in %s, err=%v content=%q", auditPath, err, string(rawAudit))
	}

	// Verify active stream cap (128) rejects 129th connection with 429.
	pm := srv.portfwdState()
	rawTktCap, _ := srv.portfwdTicket(context.Background(), pA, payload)
	tktCap := rawTktCap.(kongproto.PortForwardTicket)
	pm.activeStreams.Store(portfwd.DefaultMaxConcurrentStreams)
	rawConn2, err := net.Dial("tcp", strings.TrimPrefix(httpSrv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := portfwd.ClientUpgrade(ctx, rawConn2, "/api/portfwd/tunnel?ticket="+tktCap.Ticket, "localhost", hdr); err == nil || !strings.Contains(err.Error(), "429") {
		pm.activeStreams.Store(0)
		t.Fatalf("expected HTTP 429 at stream cap, got %v", err)
	}
	pm.activeStreams.Store(0)

	// Verify configurable idle timeout closes silent tunnel.
	silentLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silentLn.Close()
	go func() {
		for {
			c, aErr := silentLn.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(io.Discard, conn)
			}(c)
		}
	}()
	silentPort := silentLn.Addr().(*net.TCPAddr).Port
	srv.SetPortForwardIdleTimeout(70 * time.Millisecond)
	silentPayload, _ := json.Marshal(map[string]any{"target_host": "127.0.0.1", "target_port": silentPort})
	rawIdleTkt, apiErr := srv.portfwdTicket(context.Background(), pA, silentPayload)
	if apiErr != nil {
		t.Fatalf("silent ticket: %v", apiErr)
	}
	idleTkt := rawIdleTkt.(kongproto.PortForwardTicket)
	rawConn3, err := net.Dial("tcp", strings.TrimPrefix(httpSrv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	idleConn, err := portfwd.ClientUpgrade(ctx, rawConn3, "/api/portfwd/tunnel?ticket="+idleTkt.Ticket, "localhost", hdr)
	if err != nil {
		t.Fatalf("idle tunnel upgrade: %v", err)
	}
	defer idleConn.Close()
	_ = idleConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 8)
	if _, rErr := idleConn.Read(buf); rErr == nil {
		t.Fatal("expected idle tunnel to close after 70ms idle timeout")
	}
}

func TestPortfwdMeshProxyAllowlistAndSingleHopForwarding(t *testing.T) {
	if !isAllowedMeshProxyPath("/api/portfwd/tunnel") {
		t.Fatal("expected /api/portfwd/tunnel in isAllowedMeshProxyPath")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Spin up two servers: Ingress A -> Target B over DirectListenAddr (uses pairing_remote_serve.go).
	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{DirectListenAddr: "127.0.0.1:0"})
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{DirectListenAddr: "127.0.0.1:0"})

	srvA.mu.Lock()
	stA := srvA.statusLocked(nil)
	srvA.mu.Unlock()
	srvB.mu.Lock()
	stB := srvB.statusLocked(nil)
	srvB.mu.Unlock()
	if len(stA.Network.LANAddresses) == 0 || len(stB.Network.LANAddresses) == 0 {
		t.Fatalf("expected DirectListenAddr LAN endpoints: A=%+v B=%+v", stA.Network, stB.Network)
	}
	lanA := stA.Network.LANAddresses[0]
	lanB := stB.Network.LANAddresses[0]

	connectUnix := func(dir string) *kongrpc.Client {
		sock := filepath.Join(dir, "s.sock")
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config:   daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: "unix://" + sock},
			Endpoint: "unix://" + sock,
		})
		if err != nil {
			t.Fatalf("connect unix %s: %v", dir, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli
	}
	unixA := connectUnix(dirA)
	unixB := connectUnix(dirB)

	tokBforA, _, err := unixB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatal(err)
	}
	tokClientA, _, err := unixA.MintPairedClient(ctx, "Client")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := unixA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:             "host:node-b",
			Label:          "Node B",
			Endpoints:      []string{lanB},
			TLSFingerprint: stB.Network.TLSFingerprint,
			Token:          tokBforA,
		},
	}); err != nil {
		t.Fatalf("hosts.put B on A: %v", err)
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := srvA.transports.peerHub.PeerClient("host:node-b"); ok {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if _, ok := srvA.transports.peerHub.PeerClient("host:node-b"); !ok {
		t.Fatal("peerHub A did not connect to Node B in time")
	}

	// Target TCP echo server running on Node B.
	targetPort, _ := startEchoTCPServer(t)

	// Connect client directly to Server A's DirectListenAddr (pairing_remote_serve.go)
	// and forward through PeerHub single-hop (/api/mesh/node/host:node-b/api/portfwd/tunnel) to Node B!
	remoteCli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint:       lanA,
		TLSFingerprint: stA.Network.TLSFingerprint,
		BearerToken:    tokClientA,
	})
	if err != nil {
		t.Fatalf("connect client to A LAN: %v", err)
	}
	defer remoteCli.Close(ctx)

	tkt, err := remoteCli.PortForwardTicket(ctx, "host:node-b", "127.0.0.1", targetPort)
	if err != nil {
		t.Fatalf("PortForwardTicket over PeerHub: %v", err)
	}
	tunConn, err := kongrpc.OpenPortForwardTunnel(ctx, remoteCli, "host:node-b", tkt.TargetHost, tkt.TargetPort, tkt.Ticket)
	if err != nil {
		t.Fatalf("OpenPortForwardTunnel over mesh proxy: %v", err)
	}
	_, _ = io.WriteString(tunConn, "mesh-hop-ok")
	if cw, ok := tunConn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
	resp, err := io.ReadAll(tunConn)
	_ = tunConn.Close()
	if err != nil || string(resp) != "echo:mesh-hop-ok" {
		t.Fatalf("mesh tunnel = (%q, %v), want echo:mesh-hop-ok", string(resp), err)
	}

	// Also verify portfwd.open / portfwd.list / portfwd.close on Server A targeting Node B!
	opened, err := unixA.PortForwardOpen(ctx, kongproto.PortForwardSpec{
		RuleID:     "mesh-rule-1",
		LocalBind:  "127.0.0.1:0",
		TargetHost: "127.0.0.1",
		TargetPort: targetPort,
		NodeID:     "host:node-b",
	})
	if err != nil {
		t.Fatalf("PortForwardOpen: %v", err)
	}
	c, err := net.Dial("tcp", opened.LocalAddr)
	if err != nil {
		t.Fatalf("dial local forward addr %s: %v", opened.LocalAddr, err)
	}
	_, _ = io.WriteString(c, "via-listener")
	_ = c.(*net.TCPConn).CloseWrite()
	out, err := io.ReadAll(c)
	_ = c.Close()
	if err != nil || string(out) != "echo:via-listener" {
		t.Fatalf("listener forward = (%q, %v), want echo:via-listener", string(out), err)
	}
	rules, err := unixA.PortForwardList(ctx, "")
	if err != nil || len(rules) != 1 || rules[0].RuleID != "mesh-rule-1" || rules[0].TotalStreams != 1 {
		t.Fatalf("PortForwardList = (%+v, %v)", rules, err)
	}
	if err := unixA.PortForwardClose(ctx, "mesh-rule-1"); err != nil {
		t.Fatalf("PortForwardClose: %v", err)
	}
	rulesAfter, err := unixA.PortForwardList(ctx, "")
	if err != nil || len(rulesAfter) != 0 {
		t.Fatalf("PortForwardList after close = (%+v, %v)", rulesAfter, err)
	}
}

func TestPortfwdLocalServerHTTPHandlerTunnelUpgrade(t *testing.T) {
	srv, _ := newPortfwdTestServer(t, daemonctl.Config{})
	targetPort, _ := startEchoTCPServer(t)

	uid := os.Getuid()
	localHandler := srv.buildServerHTTPHandler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := kongproto.Principal{Kind: kongproto.PrincipalKindLocal, Transport: "unix", UID: &uid}
		ctx := context.WithValue(r.Context(), ctxKeyPrincipal{}, p)
		localHandler.ServeHTTP(w, r.WithContext(ctx))
	}))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint:          ts.URL,
		KeepAliveInterval: -1,
	})
	if err != nil {
		t.Fatalf("ConnectControl over buildServerHTTPHandler: %v", err)
	}
	defer cli.Close(context.Background())

	tkt, err := cli.PortForwardTicket(ctx, "", "127.0.0.1", targetPort)
	if err != nil {
		t.Fatalf("PortForwardTicket: %v", err)
	}
	tunConn, err := kongrpc.OpenPortForwardTunnel(ctx, cli, "", tkt.TargetHost, tkt.TargetPort, tkt.Ticket)
	if err != nil {
		t.Fatalf("OpenPortForwardTunnel over local server handler: %v", err)
	}
	_, _ = io.WriteString(tunConn, "local-mux-ok")
	if cw, ok := tunConn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
	got, err := io.ReadAll(tunConn)
	_ = tunConn.Close()
	if err != nil || string(got) != "echo:local-mux-ok" {
		t.Fatalf("local mux portfwd tunnel = (%q, %v), want echo:local-mux-ok", string(got), err)
	}
}
