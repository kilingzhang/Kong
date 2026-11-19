package kongd

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
)

func startMockTailscaledUnix(t *testing.T, ownerID tailcfg.UserID, ownerLogin string, peerFn func(remote string) (*apitype.WhoIsResponse, int)) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "kong-tsd-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockPath := filepath.Join(dir, "tailscaled.sock")

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	mux := http.NewServeMux()
	mux.HandleFunc("/localapi/v0/status", func(w http.ResponseWriter, _ *http.Request) {
		st := &ipnstate.Status{
			BackendState: "Running",
			HaveNodeKey:  true,
			CertDomains:  []string{"kong-box.tail.ts.net"},
			Self: &ipnstate.PeerStatus{
				ID:       "self-node",
				DNSName:  "kong-box.tail.ts.net.",
				HostName: "kong-box",
				UserID:   ownerID,
			},
			CurrentTailnet: &ipnstate.TailnetStatus{
				Name:            "tail.ts.net",
				MagicDNSSuffix:  "tail.ts.net",
				MagicDNSEnabled: true,
			},
			User: map[tailcfg.UserID]tailcfg.UserProfile{
				ownerID: {
					ID:          ownerID,
					LoginName:   ownerLogin,
					DisplayName: "Owner",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(st)
	})
	mux.HandleFunc("/localapi/v0/whois", func(w http.ResponseWriter, r *http.Request) {
		addr := r.URL.Query().Get("addr")
		who, code := peerFn(addr)
		if code != 0 && code != http.StatusOK {
			http.Error(w, "not found", code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(who)
	})
	mux.HandleFunc("/localapi/v0/prefs", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	})

	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sockPath
}

func TestPairingCookieFlowWithoutEmbeddedWebUI(t *testing.T) {
	// The embedded Web Workbench is gone: the root path must not serve UI.
	srv, _, dir := startPhase1TestServer(t, Config{
		ExtraListeners: []string{"tcp://127.0.0.1:0"},
	})
	tcpEp := findTCPListenerEndpoint(t, srv)
	httpBase := "http://" + strings.TrimPrefix(tcpEp, "tcp://")

	respRoot, err := http.Get(httpBase + "/")
	if err != nil {
		t.Fatal(err)
	}
	respRoot.Body.Close()
	if respRoot.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on / after removing the embedded Web Workbench, got %d", respRoot.StatusCode)
	}

	srv.mu.Lock()
	srv.network.Address = "https://kong.tail.example"
	srv.mu.Unlock()
	pairInfo, err := srv.pairing.create(HostCard{Label: "Host", Endpoints: []string{"https://kong.tail.example"}})
	if err != nil {
		t.Fatal(err)
	}
	nonce := pairInfo.Bundle.Token

	exReq, _ := http.NewRequest(http.MethodPost, httpBase+"/api/pair/exchange", strings.NewReader(`{"token":"`+nonce+`","label":"Safari iPad"}`))
	exReq.Header.Set("Content-Type", "application/json")
	exResp, err := http.DefaultClient.Do(exReq)
	if err != nil {
		t.Fatal(err)
	}
	defer exResp.Body.Close()
	if exResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(exResp.Body)
		t.Fatalf("pair exchange failed (%d): %s", exResp.StatusCode, b)
	}
	cookies := exResp.Cookies()
	var sessionCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == sessionCookieHTTP || c.Name == sessionCookieHost {
			sessionCookie = c
			break
		}
	}
	if sessionCookie == nil || !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("expected HttpOnly SameSite=Strict session cookie, got %+v", cookies)
	}

	// Authenticate /api/status using ONLY the session cookie (same-origin GET)
	stReq, _ := http.NewRequest(http.MethodGet, httpBase+"/api/status", nil)
	stReq.AddCookie(sessionCookie)
	stResp, err := http.DefaultClient.Do(stReq)
	if err != nil {
		t.Fatal(err)
	}
	stResp.Body.Close()
	if stResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on cookie-authenticated /api/status, got %d", stResp.StatusCode)
	}
	_ = dir
}

func TestHostTailscaledListenersRejectHeaderSpoofAndEnforceServeUnix(t *testing.T) {
	const ownerUID = tailcfg.UserID(101)
	const memberUID = tailcfg.UserID(202)
	var currentCaller atomic.Int32 // 0 = unknown/untrusted, 1 = owner, 2 = tailnet member

	tsdSock := startMockTailscaledUnix(t, ownerUID, "owner@example.com", func(remote string) (*apitype.WhoIsResponse, int) {
		switch currentCaller.Load() {
		case 1:
			return &apitype.WhoIsResponse{
				Node: &tailcfg.Node{
					ID:   1,
					Name: "laptop.tail.ts.net.",
					User: ownerUID,
				},
				UserProfile: &tailcfg.UserProfile{
					ID:        ownerUID,
					LoginName: "owner@example.com",
				},
			}, 200
		case 2:
			return &apitype.WhoIsResponse{
				Node: &tailcfg.Node{
					ID:   2,
					Name: "teammate.tail.ts.net.",
					User: memberUID,
				},
				UserProfile: &tailcfg.UserProfile{
					ID:        memberUID,
					LoginName: "member@example.com",
				},
			}, 200
		default:
			return nil, 404
		}
	})

	serveUnixDir, err := os.MkdirTemp("/tmp", "kong-tsserve-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(serveUnixDir)
	serveSock := filepath.Join(serveUnixDir, "serve.sock")

	srv, _, dir := startPhase1TestServer(t, Config{
		TailscaledSocket: tsdSock,
		ExtraListeners: []string{
			"tailnet://127.0.0.1:0",
			"tailnet-serve://unix" + serveSock,
		},
	})
	_ = dir

	// Verify 0600 permissions on tailnet-serve Unix socket.
	stInfo, err := os.Stat(serveSock)
	if err != nil {
		t.Fatal(err)
	}
	if stInfo.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on tailnet-serve socket, got %o", stInfo.Mode().Perm())
	}

	var tailnetAddr string
	srv.mu.Lock()
	srv.settings.TailscaleEnabled = true
	srv.settings.TailscaleMode = "tailscaled"
	srv.settings.Serve = true
	srv.settings.RestrictAccount = true
	for _, ln := range srv.listeners {
		if ln.Transport == "tailnet" && len(ln.Addresses) > 0 {
			tailnetAddr = ln.Addresses[0]
		}
	}
	srv.mu.Unlock()
	if tailnetAddr == "" {
		t.Fatal("missing tailnet:// listener")
	}
	if err := srv.tailnet.Apply(context.Background(), srv.settings); err != nil {
		t.Fatalf("tailnet Apply(tailscaled): %v", err)
	}

	// 1. SECURITY: Unverified TCP caller sending spoofed `Tailscale-User-Login: owner@example.com` on `tailnet://` MUST be rejected (403)!
	currentCaller.Store(0)
	spoofReq, _ := http.NewRequest(http.MethodGet, "http://"+tailnetAddr+"/api/status", nil)
	spoofReq.Header.Set("Tailscale-User-Login", "owner@example.com")
	spoofResp, err := http.DefaultClient.Do(spoofReq)
	if err != nil {
		t.Fatal(err)
	}
	spoofResp.Body.Close()
	if spoofResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for spoofed Tailscale-User-Login on tailnet:// TCP, got %d", spoofResp.StatusCode)
	}

	// 2. Owner verified via WhoIs on `tailnet://` succeeds!
	currentCaller.Store(1)
	ownerResp, err := http.Get("http://" + tailnetAddr + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	ownerResp.Body.Close()
	if ownerResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for WhoIs-verified tailscale_owner on tailnet://, got %d", ownerResp.StatusCode)
	}

	// 3. Different tailnet member is rejected while RestrictAccount == true, then admitted once AllowTailnetMembers == true && RestrictAccount == false!
	currentCaller.Store(2)
	memDenyResp, err := http.Get("http://" + tailnetAddr + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	memDenyResp.Body.Close()
	if memDenyResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for non-owner while RestrictAccount=true, got %d", memDenyResp.StatusCode)
	}

	srv.mu.Lock()
	srv.settings.RestrictAccount = false
	srv.settings.AllowTailnetMembers = true
	srv.mu.Unlock()
	_ = srv.tailnet.Apply(context.Background(), srv.settings)

	memAllowResp, err := http.Get("http://" + tailnetAddr + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	memAllowResp.Body.Close()
	if memAllowResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for tailscale_identified member when AllowTailnetMembers=true, got %d", memAllowResp.StatusCode)
	}

	// 4. `tailnet-serve://unix/<path>` admits owner via `Tailscale-User-Login` over the 0600 same-UID Unix socket!
	unixClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", serveSock)
			},
		},
	}
	serveReq, _ := http.NewRequest(http.MethodGet, "http://localhost/api/status", nil)
	serveReq.Header.Set("Tailscale-User-Login", "owner@example.com")
	serveResp, err := unixClient.Do(serveReq)
	if err != nil {
		t.Fatal(err)
	}
	serveResp.Body.Close()
	if serveResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 over 0600 tailnet-serve unix socket, got %d", serveResp.StatusCode)
	}
}

func TestLoginServerGatewayHMACAndWebSocketProxy(t *testing.T) {
	const sharedSecret = "super-secret-hmac-key-for-login-server"
	srv, _, dir := startPhase1TestServer(t, Config{
		LoginServerSecret: sharedSecret,
		ExtraListeners:    []string{"login-server://127.0.0.1:0"},
	})

	var loginListenerAddr string
	srv.mu.Lock()
	for _, ln := range srv.listeners {
		if ln.Transport == "login-server" && len(ln.Addresses) > 0 {
			loginListenerAddr = ln.Addresses[0]
		}
	}
	srv.mu.Unlock()
	if loginListenerAddr == "" {
		t.Fatal("missing login-server listener")
	}

	// 1. Direct unsigned or forged request to login-server TCP listener MUST fail with 403!
	forgedReq, _ := http.NewRequest(http.MethodGet, "http://"+loginListenerAddr+"/api/status", nil)
	forgedReq.Header.Set(HeaderLoginUser, "alice@corp.example")
	forgedResp, err := http.DefaultClient.Do(forgedReq)
	if err != nil {
		t.Fatal(err)
	}
	forgedResp.Body.Close()
	if forgedResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on unsigned login-server request, got %d", forgedResp.StatusCode)
	}

	// 2. Expired timestamp (> 60s skew) MUST fail with 403!
	expiredReq, _ := http.NewRequest(http.MethodGet, "http://"+loginListenerAddr+"/api/status", nil)
	SignLoginServerHeaders(expiredReq.Header, http.MethodGet, loginListenerAddr, "/api/status", "alice@corp.example", "Alice", sharedSecret, time.Now().Add(-5*time.Minute))
	expiredResp, err := http.DefaultClient.Do(expiredReq)
	if err != nil {
		t.Fatal(err)
	}
	expiredResp.Body.Close()
	if expiredResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on replay/expired login-server signature, got %d", expiredResp.StatusCode)
	}

	// 3. Spin up NewLoginServerGateway in front of login-server:// and connect a full `kong.control.v1` WebSocket client through it!
	gw, err := NewLoginServerGateway(LoginServerGatewayOptions{
		UpstreamEndpoint: "tcp://" + loginListenerAddr,
		Secret:           sharedSecret,
		StaticTokens:     map[string]string{"idp-session-tok": "alice@corp.example"},
	})
	if err != nil {
		t.Fatal(err)
	}
	gwServer := httptest.NewServer(gw)
	defer gwServer.Close()

	// Unauthenticated request to gateway -> 401
	unauthResp, err := http.Get(gwServer.URL + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated gateway request, got %d", unauthResp.StatusCode)
	}

	// Connect full kongd.Client over WebSocket through LoginServerGateway!
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	cli, boot, err := Connect(ctx, ClientOptions{
		Config:      Config{StateDir: dir, Endpoint: gwServer.URL},
		Endpoint:    gwServer.URL,
		BearerToken: "idp-session-tok",
		ClientLabel: "SSO Browser",
		ClientKind:  "web",
	})
	if err != nil {
		t.Fatalf("Connect through LoginServerGateway failed: %v", err)
	}
	defer cli.Close(ctx)

	if boot.ServerStatus.You == nil || boot.ServerStatus.You.Kind != "login_server" || boot.ServerStatus.You.LoginUser != "alice@corp.example" {
		t.Fatalf("expected login_server principal for alice@corp.example, got %+v", boot.ServerStatus.You)
	}

	// Verify privilege ceiling: login_server principal CANNOT stop server!
	if _, err := cli.CallRaw(ctx, "server.stop", nil); err == nil {
		t.Fatal("expected login_server principal to be refused on server.stop")
	}
}
