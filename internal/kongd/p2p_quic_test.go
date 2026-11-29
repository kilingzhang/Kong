package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/transport/relay"

	"github.com/egoist/mygo/native"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

func TestKongServerOverKongRelayEndToEndPinnedTLS(t *testing.T) {
	// 1. Start a self-hosted kong relay server.
	rs := relay.NewServer("my-vps-relay-secret", nil)
	relayHTTP := httptest.NewServer(rs.Handler())
	defer relayHTTP.Close()
	relayURL := strings.Replace(relayHTTP.URL, "http://", "kong-relay://my-vps-relay-secret@", 1) + "?insecure=1"
	relayCfg, err := relay.ParseURL(relayURL)
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}

	// 2. Start a Kong server with NO LAN/P2P port exposed at all; enable RelayURL via settings!
	dir := t.TempDir()
	srv, err := NewServer(daemonctl.Config{StateDir: dir}, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	runCtx, cancelRun := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() { doneCh <- srv.Run(runCtx) }()
	defer func() {
		cancelRun()
		<-doneCh
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var localCli *kongrpc.Client
	var boot kongrpc.BootstrapOutput
	for i := 0; i < 40; i++ {
		localCli, boot, err = kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: dir}})
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("local connect: %v", err)
	}
	defer localCli.Close(context.Background())

	if boot.ServerStatus.Network.RelayState != "disabled" && boot.ServerStatus.Network.RelayState != "" {
		t.Fatalf("expected disabled relay state before configuration, got %q", boot.ServerStatus.Network.RelayState)
	}

	tok, _, err := localCli.MintPairedClient(ctx, "relay-peer")
	if err != nil {
		t.Fatalf("MintPairedClient: %v", err)
	}

	settings := boot.ServerStatus.Settings
	settings.RelayURL = relayURL
	if _, err := localCli.UpdateSettings(ctx, settings); err != nil {
		t.Fatalf("UpdateSettings(RelayURL): %v", err)
	}

	// Wait for host to register on relay.
	registered := false
	for i := 0; i < 40; i++ {
		var st kongproto.ServerStatus
		if _, sErr := localCli.Call(ctx, "server.status", nil, &st); sErr == nil && st.Network.RelayState == "connected" {
			registered = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !registered {
		t.Fatalf("Kong server did not register on relay in time")
	}

	fp := boot.ServerStatus.Network.TLSFingerprint
	hostID := boot.ServerStatus.HostID

	// 3. Remote client connects through relay:// + P2PDial using DialKongRelayTLS with pinned SPKI!
	rCli, rBoot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Endpoint:       kongproto.FormatRelayEndpoint(hostID),
		TLSFingerprint: fp,
		BearerToken:    tok,
		P2PDial: func(dCtx context.Context) (meshconn.P2PDialResult, error) {
			return meshconn.P2PDialResult{
				PathKind: "relay",
				RawDial: func(sCtx context.Context) (net.Conn, error) {
					return kongrpc.DialKongRelayTLS(sCtx, relayCfg, hostID, fp)
				},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("Connect over kong-relay end-to-end TLS failed: %v", err)
	}
	defer rCli.Close(context.Background())
	if rCli.ResolvedTransport() != "relay" {
		t.Fatalf("expected ResolvedTransport=relay, got %q", rCli.ResolvedTransport())
	}
	if rBoot.ServerStatus.HostID != hostID {
		t.Fatalf("host ID mismatch over relay: got %q want %q", rBoot.ServerStatus.HostID, hostID)
	}

	// 4. Forged TLS fingerprint MUST be rejected even over a valid relay token!
	wrongFP := "sha256:" + strings.Repeat("f", 64)
	if badCli, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Endpoint:       kongproto.FormatRelayEndpoint(hostID),
		TLSFingerprint: wrongFP,
		BearerToken:    tok,
		P2PDial: func(dCtx context.Context) (meshconn.P2PDialResult, error) {
			return meshconn.P2PDialResult{
				PathKind: "relay",
				RawDial: func(sCtx context.Context) (net.Conn, error) {
					return kongrpc.DialKongRelayTLS(sCtx, relayCfg, hostID, wrongFP)
				},
			}, nil
		},
	}); err == nil {
		badCli.Close(context.Background())
		t.Fatalf("expected forged host TLS fingerprint to be rejected over relay")
	}

	// 5. Clearing RelayURL disconnects cleanly and returns to disabled.
	settings.RelayURL = ""
	if _, err := localCli.UpdateSettings(ctx, settings); err != nil {
		t.Fatalf("clear RelayURL: %v", err)
	}
	var st kongproto.ServerStatus
	if _, err := localCli.Call(ctx, "server.status", nil, &st); err != nil || st.Network.RelayState != "disabled" {
		t.Fatalf("expected disabled relay state after clearing URL, got %q (err=%v)", st.Network.RelayState, err)
	}
}

func TestRelayRejects6DigitPINButAllowsFullPairingToken(t *testing.T) {
	rs := relay.NewServer("pin-test-relay-secret", nil)
	relayHTTP := httptest.NewServer(rs.Handler())
	defer relayHTTP.Close()
	relayURL := strings.Replace(relayHTTP.URL, "http://", "kong-relay://pin-test-relay-secret@", 1) + "?insecure=1"
	relayCfg, err := relay.ParseURL(relayURL)
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}

	dir := t.TempDir()
	srv, err := NewServer(daemonctl.Config{
		StateDir:         dir,
		DirectListenAddr: "127.0.0.1:0",
	}, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	runCtx, cancelRun := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() { doneCh <- srv.Run(runCtx) }()
	defer func() {
		cancelRun()
		<-doneCh
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var localCli *kongrpc.Client
	var boot kongrpc.BootstrapOutput
	for i := 0; i < 40; i++ {
		localCli, boot, err = kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: dir}})
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("local connect: %v", err)
	}
	defer localCli.Close(context.Background())

	settings := boot.ServerStatus.Settings
	settings.RelayURL = relayURL
	if _, err := localCli.UpdateSettings(ctx, settings); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	for i := 0; i < 40; i++ {
		var st kongproto.ServerStatus
		if _, sErr := localCli.Call(ctx, "server.status", nil, &st); sErr == nil && st.Network.RelayState == "connected" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	info, err := localCli.CreatePairing(ctx)
	if err != nil {
		t.Fatalf("CreatePairing: %v", err)
	}
	if len(info.PIN) != 6 || len(info.Bundle.Token) < 32 {
		t.Fatalf("unexpected pairing info: pin=%q tokenLen=%d", info.PIN, len(info.Bundle.Token))
	}

	fp := boot.ServerStatus.Network.TLSFingerprint
	hostID := boot.ServerStatus.HostID
	relayHC := &http.Client{
		Timeout: 4 * time.Second,
		Transport: &http.Transport{
			DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
				return kongrpc.DialKongRelayTLS(dCtx, relayCfg, hostID, fp)
			},
		},
	}

	postExchange := func(body map[string]string) int {
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/api/pair/exchange", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		resp, err := relayHC.Do(req)
		if err != nil {
			t.Fatalf("POST /api/pair/exchange over relay: %v", err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	if code := postExchange(map[string]string{"pin": info.PIN, "label": "attacker"}); code != 403 {
		t.Fatalf("expected 403 for 6-digit PIN over Relay, got %d", code)
	}
	if code := postExchange(map[string]string{"token": info.PIN, "label": "attacker"}); code != 403 {
		t.Fatalf("expected 403 for short PIN in token field over Relay, got %d", code)
	}
	if code := postExchange(map[string]string{"token": info.Bundle.Token, "label": "trusted-peer"}); code != 200 {
		t.Fatalf("expected 200 for full 64-hex token over Relay, got %d", code)
	}
}

func TestIrohP2PEndToEndServerAndClientMultiplexedAndFullRoutePairing(t *testing.T) {
	probeEP, err := irohp2p.NewEndpoint()
	if err != nil {
		t.Skipf("irohp2p unavailable on this host: %v", err)
	}
	_ = probeEP.Close()

	// Note: NO DirectListenAddr (no LAN!) — proves Iroh P2P alone supports CreatePairing & full-route QR exchange!
	dir := t.TempDir()
	srv, err := NewServer(daemonctl.Config{
		StateDir:                dir,
		IrohP2PEnabled:          true,
		IrohDisableDefaultRelay: true,
		IrohDisableDiscovery:    true,
	}, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	runCtx, cancelRun := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() { doneCh <- srv.Run(runCtx) }()
	defer func() {
		cancelRun()
		<-doneCh
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var localCli *kongrpc.Client
	var boot kongrpc.BootstrapOutput
	for i := 0; i < 40; i++ {
		localCli, boot, err = kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: dir}})
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("local connect: %v", err)
	}
	defer localCli.Close(context.Background())

	irohID := boot.ServerStatus.Network.IrohEndpointID
	if !kongproto.IsIrohEndpointID(irohID) {
		t.Fatalf("expected 64-hex IrohEndpointID in server status, got %q", irohID)
	}
	wantEP := kongproto.FormatIrohP2PEndpoint(irohID)
	if len(boot.ServerStatus.Network.P2PAddresses) == 0 || boot.ServerStatus.Network.P2PAddresses[0] != wantEP {
		t.Fatalf("expected P2PAddresses=[%q], got %v", wantEP, boot.ServerStatus.Network.P2PAddresses)
	}
	directAddrs := srv.transports.p2p.IrohInfo().DirectAddrs
	if len(directAddrs) == 0 {
		t.Fatalf("expected server iroh endpoint direct addrs")
	}
	directAddrs = localTestIrohDirectAddrs(directAddrs)

	// 1. CreatePairing MUST succeed with Iroh P2P alone and include p2p://<64-hex> in the bundle!
	pairInfo, err := localCli.CreatePairing(ctx)
	if err != nil {
		t.Fatalf("CreatePairing with Iroh P2P only: %v", err)
	}
	if len(pairInfo.Bundle.Endpoints) == 0 || pairInfo.Bundle.Endpoints[0] != wantEP {
		t.Fatalf("expected PairingBundle.Endpoints=[%q], got %v", wantEP, pairInfo.Bundle.Endpoints)
	}

	cliEP, err := irohp2p.NewEndpoint()
	if err != nil {
		t.Fatalf("NewEndpoint(client): %v", err)
	}
	defer cliEP.Close()
	if _, err := cliEP.Start(ctx, irohp2p.EndpointConfig{
		DisableDefaultRelays: true,
		DisableDiscovery:     true,
	}); err != nil {
		t.Fatalf("client iroh Start: %v", err)
	}

	// 2. Redeem pairing bundle directly over Iroh P2P using HTTPClientForOptions!
	pairHC, pairBase, err := kongrpc.HTTPClientForOptions(kongrpc.ClientOptions{
		Endpoint: wantEP,
		P2PDial: func(dCtx context.Context) (meshconn.P2PDialResult, error) {
			return meshconn.DialIrohP2P(dCtx, cliEP, meshconn.IrohDialOptions{
				EndpointID:  irohID,
				DirectAddrs: directAddrs,
			})
		},
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("HTTPClientForOptions(p2p://): %v", err)
	}
	// 2a. 6-digit PIN MUST still be rejected (403) over Iroh P2P!
	rawPin, _ := json.Marshal(map[string]string{"pin": pairInfo.PIN, "label": "attacker"})
	pinReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, pairBase+"/api/pair/exchange", bytes.NewReader(rawPin))
	pinReq.Header.Set("Content-Type", "application/json")
	pinResp, err := pairHC.Do(pinReq)
	if err != nil {
		t.Fatalf("POST /api/pair/exchange pin over Iroh: %v", err)
	}
	pinResp.Body.Close()
	if pinResp.StatusCode != 403 {
		t.Fatalf("expected 403 for 6-digit PIN over Iroh P2P, got %d", pinResp.StatusCode)
	}
	// 2b. Full 64-hex pairing token succeeds over Iroh P2P and mints a live bearer token!
	rawTok, _ := json.Marshal(map[string]string{"token": pairInfo.Bundle.Token, "label": "iroh-qr-peer"})
	tokReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, pairBase+"/api/pair/exchange", bytes.NewReader(rawTok))
	tokReq.Header.Set("Content-Type", "application/json")
	tokResp, err := pairHC.Do(tokReq)
	if err != nil {
		t.Fatalf("POST /api/pair/exchange token over Iroh: %v", err)
	}
	var ex kongproto.PairExchangeResult
	if err := json.NewDecoder(tokResp.Body).Decode(&ex); err != nil {
		tokResp.Body.Close()
		t.Fatalf("decode PairExchangeResult: %v", err)
	}
	tokResp.Body.Close()
	if tokResp.StatusCode != 200 || ex.Token == "" {
		t.Fatalf("expected 200 and non-empty paired token over Iroh P2P, got status=%d", tokResp.StatusCode)
	}

	// 2c. A failed/wrong-ALPN handshake MUST NOT kill the server's acceptIrohLoop.
	badCtx, badCancel := context.WithTimeout(ctx, 2*time.Second)
	if badConn, bErr := cliEP.Connect(badCtx, irohp2p.PeerAddr{
		EndpointID:  irohID,
		DirectAddrs: directAddrs,
	}, "wrong-alpn"); bErr == nil {
		_ = badConn.Close()
		badCancel()
		t.Fatalf("expected wrong-alpn handshake to be rejected")
	}
	badCancel()

	// 3. Connect with minted token over Iroh p2p://<64-hex>, verify multiplexed RPC + HTTP + live IrohPathInfo.
	remoteCli, remoteBoot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Endpoint:    wantEP,
		BearerToken: ex.Token,
		P2PDial: func(dCtx context.Context) (meshconn.P2PDialResult, error) {
			return meshconn.DialIrohP2P(dCtx, cliEP, meshconn.IrohDialOptions{
				EndpointID:  irohID,
				DirectAddrs: directAddrs,
			})
		},
	})
	if err != nil {
		t.Fatalf("Connect over Iroh P2P failed: %v", err)
	}
	defer remoteCli.Close(context.Background())

	if remoteCli.ResolvedTransport() != "p2p" {
		t.Fatalf("expected ResolvedTransport=p2p, got %q", remoteCli.ResolvedTransport())
	}
	if pathInfo, ok := remoteCli.IrohPathInfo(); !ok || pathInfo.RemoteID != irohID {
		t.Fatalf("expected live IrohPathInfo with remoteID=%q, got ok=%v info=%+v", irohID, ok, pathInfo)
	}
	if remoteBoot.ServerStatus.HostID != boot.ServerStatus.HostID {
		t.Fatalf("host ID mismatch: got %q want %q", remoteBoot.ServerStatus.HostID, boot.ServerStatus.HostID)
	}

	hc, baseURL := remoteCli.HTTPClient(4 * time.Second)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/status", nil)
	req.Header.Set("Authorization", "Bearer "+ex.Token)
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("multiplexed HTTP over Iroh failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("expected HTTP 200 over Iroh stream, got %d", resp.StatusCode)
	}

	// 4. Invalid Bearer token MUST be rejected over Iroh P2P.
	if badCli, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Endpoint:    wantEP,
		BearerToken: "wrong-token",
		P2PDial: func(dCtx context.Context) (meshconn.P2PDialResult, error) {
			return meshconn.DialIrohP2P(dCtx, cliEP, meshconn.IrohDialOptions{
				EndpointID:  irohID,
				DirectAddrs: directAddrs,
			})
		},
	}); err == nil {
		badCli.Close(context.Background())
		t.Fatalf("expected invalid bearer token to be rejected over Iroh P2P")
	}
}

func TestIrohMultiRelayValidationAndPairingHintRoundTrip(t *testing.T) {
	// Multiple comma/whitespace-separated custom iroh-relay URLs must pass validation.
	validCfg := defaultServerSettings()
	validCfg.IrohRelayURL = " https://relay-sz.example.com/ , https://relay-hk.example.com/relay "
	validCfg.IrohDisablePublicDiscovery = true
	if err := validateServerSettings(validCfg); err != nil {
		t.Fatalf("validateServerSettings(multi-relay): %v", err)
	}

	// Reject malformed entry inside multi-relay list.
	badCfg := defaultServerSettings()
	badCfg.IrohRelayURL = "https://relay-sz.example.com, ftp://bad.example.com"
	if err := validateServerSettings(badCfg); err == nil {
		t.Fatalf("expected invalid scheme in multi-relay list to fail validation")
	}

	// PairingBundle must carry and preserve IrohRelayURL hint through encode/parse.
	token := strings.Repeat("a", 64)
	ep := kongproto.FormatIrohP2PEndpoint(strings.Repeat("b", 64))
	code, err := kongrpc.EncodePairingCode(kongproto.PairingBundle{
		HostID:       "hostid:test",
		Label:        "Domestic Mac",
		Endpoints:    []string{ep},
		Token:        token,
		IrohRelayURL: "https://relay-sz.example.com",
	})
	if err != nil {
		t.Fatalf("EncodePairingCode: %v", err)
	}
	parsed, err := kongrpc.ParsePairingCode(code)
	if err != nil {
		t.Fatalf("ParsePairingCode: %v", err)
	}
	if parsed.IrohRelayURL != "https://relay-sz.example.com" {
		t.Fatalf("parsed IrohRelayURL = %q, want %q", parsed.IrohRelayURL, "https://relay-sz.example.com")
	}
}

type fakeAcceptIrohEndpoint struct {
	calls atomic.Int32
	conn  irohp2p.Conn
}

func (f *fakeAcceptIrohEndpoint) Start(context.Context, irohp2p.EndpointConfig) (irohp2p.EndpointInfo, error) {
	return irohp2p.EndpointInfo{}, nil
}
func (f *fakeAcceptIrohEndpoint) Info() (irohp2p.EndpointInfo, error) {
	return irohp2p.EndpointInfo{}, nil
}
func (f *fakeAcceptIrohEndpoint) WaitOnline(context.Context) (irohp2p.EndpointInfo, error) {
	return irohp2p.EndpointInfo{}, nil
}
func (f *fakeAcceptIrohEndpoint) Accept(context.Context) (irohp2p.Conn, error) {
	switch f.calls.Add(1) {
	case 1, 2:
		return nil, errors.New("accept iroh connection: transient handshake failure")
	case 3:
		return f.conn, nil
	default:
		return nil, native.ErrClosed
	}
}
func (f *fakeAcceptIrohEndpoint) Connect(context.Context, irohp2p.PeerAddr, string) (irohp2p.Conn, error) {
	return nil, errors.ErrUnsupported
}
func (f *fakeAcceptIrohEndpoint) AddPeerAddr(irohp2p.PeerAddr) error { return nil }
func (f *fakeAcceptIrohEndpoint) NetworkChanged() error              { return nil }
func (f *fakeAcceptIrohEndpoint) Close() error                       { return nil }

type fakeAcceptIrohConn struct {
	accepted atomic.Bool
}

func (f *fakeAcceptIrohConn) Info() (irohp2p.ConnInfo, error) {
	return irohp2p.ConnInfo{RemoteID: "remote-peer", PathKind: "direct"}, nil
}
func (f *fakeAcceptIrohConn) Stats() (irohp2p.ConnStats, error) {
	return irohp2p.ConnStats{PathKind: "direct"}, nil
}
func (f *fakeAcceptIrohConn) OpenStream(context.Context) (irohp2p.BiStream, error) {
	return nil, errors.ErrUnsupported
}
func (f *fakeAcceptIrohConn) AcceptStream(context.Context) (irohp2p.BiStream, error) {
	if f.accepted.CompareAndSwap(false, true) {
		return &fakeAcceptBiStream{}, nil
	}
	return nil, native.ErrClosed
}
func (f *fakeAcceptIrohConn) SendDatagram([]byte) error { return nil }
func (f *fakeAcceptIrohConn) ReadDatagram(context.Context) ([]byte, error) {
	return nil, native.ErrClosed
}
func (f *fakeAcceptIrohConn) MaxDatagramSize() (int, error) { return 0, nil }
func (f *fakeAcceptIrohConn) Close() error                  { return nil }

type fakeAcceptBiStream struct{}

func (s *fakeAcceptBiStream) Read(int, int64) ([]byte, error)  { return nil, irohp2p.ErrEOF }
func (s *fakeAcceptBiStream) Write([]byte, int64) (int, error) { return 0, irohp2p.ErrEOF }
func (s *fakeAcceptBiStream) WakeRead()                        {}
func (s *fakeAcceptBiStream) WakeWrite()                       {}
func (s *fakeAcceptBiStream) SetPriority(int) error            { return nil }
func (s *fakeAcceptBiStream) Reset(uint32) error               { return nil }
func (s *fakeAcceptBiStream) StopSending(uint32) error         { return nil }
func (s *fakeAcceptBiStream) CloseWrite() error                { return nil }
func (s *fakeAcceptBiStream) Close() error                     { return nil }

func TestAcceptIrohLoopSurvivesTransientAcceptErrors(t *testing.T) {
	fakeConn := &fakeAcceptIrohConn{}
	fakeEP := &fakeAcceptIrohEndpoint{conn: fakeConn}
	svc := &p2pListenerService{irohEP: fakeEP}
	streamLn := newStreamListener(&net.UDPAddr{IP: net.IPv4zero, Port: 0})
	defer streamLn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.acceptIrohLoop(ctx, fakeEP, "local-peer", streamLn)
	}()

	gotConn, err := streamLn.Accept()
	if err != nil {
		t.Fatalf("expected stream from connection after transient accept errors, got err: %v", err)
	}
	_ = gotConn.Close()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("acceptIrohLoop did not exit cleanly after native.ErrClosed")
	}
	if calls := fakeEP.calls.Load(); calls < 4 {
		t.Fatalf("expected acceptIrohLoop to retry past transient errors until ErrClosed, got %d calls", calls)
	}
}

// localTestIrohDirectAddrs prepends 127.0.0.1:<port> for in-process Iroh P2P
// tests so same-host QUIC dials succeed when macOS Firewall/SSH drops self-LAN UDP.
func localTestIrohDirectAddrs(addrs []string) []string {
	out := make([]string, 0, len(addrs)+2)
	seen := make(map[string]struct{}, len(addrs)+2)
	for _, raw := range addrs {
		if _, port, err := net.SplitHostPort(raw); err == nil && port != "" {
			lo := net.JoinHostPort("127.0.0.1", port)
			if _, ok := seen[lo]; !ok {
				seen[lo] = struct{}{}
				out = append(out, lo)
			}
		}
	}
	for _, raw := range addrs {
		if _, ok := seen[raw]; !ok {
			seen[raw] = struct{}{}
			out = append(out, raw)
		}
	}
	return out
}
