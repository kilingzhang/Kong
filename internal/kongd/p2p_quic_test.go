package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"kong/internal/kongd/p2p"
	"kong/internal/kongd/relay"
)

func TestQUICDirectConnectPinnedTLSAndAuth(t *testing.T) {
	dir := t.TempDir()
	srv, err := NewServer(Config{
		StateDir:      dir,
		P2PListenAddr: "127.0.0.1:0",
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

	// Connect locally over Unix socket to inspect P2P port + fingerprint + mint paired bearer token.
	localCtx, cancelLocal := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelLocal()
	var localCli *Client
	var boot BootstrapOutput
	for i := 0; i < 40; i++ {
		localCli, boot, err = Connect(localCtx, ClientOptions{
			Config:    Config{StateDir: dir},
			AutoStart: false,
		})
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("local connect: %v", err)
	}
	defer localCli.Close(context.Background())

	p2pPort := boot.ServerStatus.Network.P2PPort
	fp := boot.ServerStatus.Network.TLSFingerprint
	if p2pPort <= 0 || fp == "" {
		t.Fatalf("expected active P2P QUIC port & fingerprint, got port=%d fp=%q", p2pPort, fp)
	}
	if len(boot.ServerStatus.Network.P2PAddresses) == 0 || !strings.HasPrefix(boot.ServerStatus.Network.P2PAddresses[0], "p2p://") {
		t.Fatalf("expected canonical p2p:// address, got %v", boot.ServerStatus.Network.P2PAddresses)
	}

	tok, _, err := localCli.MintPairedClient(localCtx, "quic-test-peer")
	if err != nil {
		t.Fatalf("MintPairedClient: %v", err)
	}
	quicEP := fmt.Sprintf("quic://127.0.0.1:%d", p2pPort)

	// 1. Valid pinned SPKI fingerprint + valid Bearer token -> connects and multiplexes RPC + HTTP.
	qCli, qBoot, err := Connect(localCtx, ClientOptions{
		Endpoint:       quicEP,
		TLSFingerprint: fp,
		BearerToken:    tok,
	})
	if err != nil {
		t.Fatalf("QUIC connect with valid fingerprint & token failed: %v", err)
	}
	defer qCli.Close(context.Background())

	if qCli.ResolvedTransport() != "p2p" {
		t.Fatalf("expected ResolvedTransport=p2p, got %q", qCli.ResolvedTransport())
	}
	if qBoot.ServerStatus.HostID != boot.ServerStatus.HostID {
		t.Fatalf("host ID mismatch: got %q want %q", qBoot.ServerStatus.HostID, boot.ServerStatus.HostID)
	}

	// Verify HTTPClient opens a second stream over the SAME multiplexed QUIC connection!
	hc, baseURL := qCli.HTTPClient(3 * time.Second)
	req, _ := http.NewRequestWithContext(localCtx, http.MethodGet, baseURL+"/api/status", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("multiplexed HTTP over QUIC failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("expected HTTP 200 over QUIC stream, got %d", resp.StatusCode)
	}

	// 2. Wrong SPKI fingerprint MUST be rejected 100% of the time.
	wrongFP := "sha256:" + strings.Repeat("0", 64)
	if badCli, _, err := Connect(localCtx, ClientOptions{
		Endpoint:       quicEP,
		TLSFingerprint: wrongFP,
		BearerToken:    tok,
	}); err == nil {
		badCli.Close(context.Background())
		t.Fatalf("expected forged TLS fingerprint to be rejected over QUIC")
	}

	// 3. Missing/wrong Bearer token MUST be rejected.
	if badCli, _, err := Connect(localCtx, ClientOptions{
		Endpoint:       quicEP,
		TLSFingerprint: fp,
		BearerToken:    "invalid-token",
	}); err == nil {
		badCli.Close(context.Background())
		t.Fatalf("expected invalid bearer token to be rejected over QUIC")
	}

	// 4. Verify p2p.accept_offer validates HMAC and returns signed PunchAnswer.
	key := p2p.DerivePunchKey(tok)
	offer := p2p.PunchOffer{
		SessionID:    "fedcba9876543210fedcba9876543210",
		FromHostID:   "hostid:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		TargetHostID: boot.ServerStatus.HostID,
		NATType:      p2p.NATCone,
		Candidates:   []p2p.Candidate{{Kind: "lan", Addr: "127.0.0.1:9999", Priority: 50}},
		SentAtUnix:   time.Now().Unix(),
	}
	offer.HMAC = p2p.SignOffer(offer, key)

	ans, err := localCli.AcceptP2POffer(localCtx, offer, tok)
	if err != nil {
		t.Fatalf("AcceptP2POffer valid: %v", err)
	}
	if !p2p.VerifyAnswer(ans, key, time.Now()) {
		t.Fatalf("returned PunchAnswer HMAC invalid")
	}
	if len(ans.Candidates) == 0 {
		t.Fatalf("expected at least one local candidate in PunchAnswer")
	}

	// Tampered HMAC must be rejected.
	badOffer := offer
	badOffer.HMAC = strings.Repeat("a", 64)
	if _, err := localCli.AcceptP2POffer(localCtx, badOffer, tok); err == nil {
		t.Fatalf("expected forged offer HMAC to be rejected")
	}
}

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
	srv, err := NewServer(Config{StateDir: dir}, nil)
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
	var localCli *Client
	var boot BootstrapOutput
	for i := 0; i < 40; i++ {
		localCli, boot, err = Connect(ctx, ClientOptions{Config: Config{StateDir: dir}})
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
		var st ServerStatus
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

	// 3. Remote client connects through p2p:// + P2PDial using DialKongRelayTLS with pinned SPKI!
	rCli, rBoot, err := Connect(ctx, ClientOptions{
		Endpoint:       FormatP2PEndpoint(hostID),
		TLSFingerprint: fp,
		BearerToken:    tok,
		P2PDial: func(dCtx context.Context) (P2PDialResult, error) {
			return P2PDialResult{
				PathKind: "relay",
				RawDial: func(sCtx context.Context) (net.Conn, error) {
					return DialKongRelayTLS(sCtx, relayCfg, hostID, fp)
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
	if badCli, _, err := Connect(ctx, ClientOptions{
		Endpoint:       FormatP2PEndpoint(hostID),
		TLSFingerprint: wrongFP,
		BearerToken:    tok,
		P2PDial: func(dCtx context.Context) (P2PDialResult, error) {
			return P2PDialResult{
				PathKind: "relay",
				RawDial: func(sCtx context.Context) (net.Conn, error) {
					return DialKongRelayTLS(sCtx, relayCfg, hostID, wrongFP)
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
	var st ServerStatus
	if _, err := localCli.Call(ctx, "server.status", nil, &st); err != nil || st.Network.RelayState != "disabled" {
		t.Fatalf("expected disabled relay state after clearing URL, got %q (err=%v)", st.Network.RelayState, err)
	}
}

func TestP2PAndRelayReject6DigitPINButAllowFullPairingToken(t *testing.T) {
	// Start relay + Kong server with LAN, P2P QUIC, and Relay all active.
	rs := relay.NewServer("pin-test-relay-secret", nil)
	relayHTTP := httptest.NewServer(rs.Handler())
	defer relayHTTP.Close()
	relayURL := strings.Replace(relayHTTP.URL, "http://", "kong-relay://pin-test-relay-secret@", 1) + "?insecure=1"
	relayCfg, err := relay.ParseURL(relayURL)
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}

	dir := t.TempDir()
	srv, err := NewServer(Config{
		StateDir:         dir,
		DirectListenAddr: "127.0.0.1:0",
		P2PListenAddr:    "127.0.0.1:0",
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
	var localCli *Client
	var boot BootstrapOutput
	for i := 0; i < 40; i++ {
		localCli, boot, err = Connect(ctx, ClientOptions{Config: Config{StateDir: dir}})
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
		var st ServerStatus
		if _, sErr := localCli.Call(ctx, "server.status", nil, &st); sErr == nil && st.Network.RelayState == "connected" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	// Start a live pairing session (generates both a 6-digit PIN and a 64-hex token).
	info, err := localCli.CreatePairing(ctx)
	if err != nil {
		t.Fatalf("CreatePairing: %v", err)
	}
	if len(info.PIN) != 6 || len(info.Bundle.Token) < 32 {
		t.Fatalf("unexpected pairing info: pin=%q tokenLen=%d", info.PIN, len(info.Bundle.Token))
	}

	fp := boot.ServerStatus.Network.TLSFingerprint
	hostID := boot.ServerStatus.HostID
	quicEP := fmt.Sprintf("quic://127.0.0.1:%d", boot.ServerStatus.Network.P2PPort)

	postExchange := func(hc *http.Client, baseURL string, body map[string]string) int {
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/pair/exchange", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatalf("POST /api/pair/exchange (%s): %v", baseURL, err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	// Build a QUIC HTTP client over the P2P listener.
	qCli := &Client{
		endpoint: quicEP,
		opts:     ClientOptions{Endpoint: quicEP, TLSFingerprint: fp},
	}
	defer qCli.Close(context.Background())
	quicHC, quicBase := qCli.HTTPClient(4 * time.Second)

	// 1. 6-digit PIN over public QUIC P2P MUST be rejected (403).
	if code := postExchange(quicHC, quicBase, map[string]string{"pin": info.PIN, "label": "attacker"}); code != 403 {
		t.Fatalf("expected 403 for 6-digit PIN over P2P QUIC, got %d", code)
	}
	// 2. Smuggling 6-digit PIN inside "token" over P2P QUIC MUST also be rejected (403).
	if code := postExchange(quicHC, quicBase, map[string]string{"token": info.PIN, "label": "attacker"}); code != 403 {
		t.Fatalf("expected 403 for short PIN in token field over P2P QUIC, got %d", code)
	}

	// 3. 6-digit PIN over Relay MUST be rejected (403).
	relayHC := &http.Client{
		Timeout: 4 * time.Second,
		Transport: &http.Transport{
			DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
				return DialKongRelayTLS(dCtx, relayCfg, hostID, fp)
			},
		},
	}
	if code := postExchange(relayHC, "http://localhost", map[string]string{"pin": info.PIN, "label": "attacker"}); code != 403 {
		t.Fatalf("expected 403 for 6-digit PIN over Relay, got %d", code)
	}

	// 4. Full 64-hex pairing token over P2P QUIC MUST still succeed (200).
	if code := postExchange(quicHC, quicBase, map[string]string{"token": info.Bundle.Token, "label": "trusted-peer"}); code != 200 {
		t.Fatalf("expected 200 for full 64-hex token over P2P QUIC, got %d", code)
	}
}

func TestP2PHandshakeRateLimiterEngagesRetryUnderBurst(t *testing.T) {
	lim := newP2PRateLimiter()
	now := time.Now()
	for i := 0; i < p2pHandshakeBurst; i++ {
		if !lim.Allow(now) {
			t.Fatalf("expected burst slot %d to be allowed", i)
		}
	}
	if lim.Allow(now) {
		t.Fatalf("expected handshake beyond burst limit to engage QUIC Retry")
	}
	// After 1 second, tokens refill and allow new handshakes again.
	if !lim.Allow(now.Add(time.Second)) {
		t.Fatalf("expected rate limiter to refill after 1s")
	}
}
