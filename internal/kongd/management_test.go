package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/daemonctl"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeTailnet struct {
	denied         bool
	ownerPrincipal *kongproto.Principal
	applied        kongproto.ServerSettings
	discoverPeers  func(context.Context) ([]kongproto.DiscoveredHost, error)
}

func (f *fakeTailnet) Apply(_ context.Context, v kongproto.ServerSettings) error {
	f.applied = v
	return nil
}
func (*fakeTailnet) Login(context.Context) (string, error)    { return "https://login.example/auth", nil }
func (*fakeTailnet) Logout(context.Context) error             { return nil }
func (*fakeTailnet) Rename(_ context.Context, _ string) error { return nil }
func (*fakeTailnet) Close()                                   {}
func (f *fakeTailnet) DiscoverPeers(ctx context.Context) ([]kongproto.DiscoveredHost, error) {
	if f.discoverPeers != nil {
		return f.discoverPeers(ctx)
	}
	return nil, nil
}
func (*fakeTailnet) RefreshAddresses() error                   { return nil }
func (*fakeTailnet) RefreshStatusOnce(context.Context)         {}
func (*fakeTailnet) PeerLinkInfo([]string) tailnetPeerLinkInfo { return tailnetPeerLinkInfo{} }
func (f *fakeTailnet) Authorize(context.Context, string) (kongproto.Principal, error) {
	if f.denied {
		return kongproto.Principal{}, errors.New("denied")
	}
	if f.ownerPrincipal != nil {
		return *f.ownerPrincipal, nil
	}
	return kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tsnet", Path: "tailscale"}, nil
}
func managementServer(t *testing.T) *Server {
	t.Helper()
	s, e := NewServer(daemonctl.Config{StateDir: t.TempDir()}, log.New(io.Discard, "", 0))
	if e != nil {
		t.Fatal(e)
	}
	s.transports.tailnet = &fakeTailnet{}
	return s
}
func requestJSON(t *testing.T, h http.Handler, method, path, principal string, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	if principal == "" {
		uid := os.Getuid()
		r = r.WithContext(context.WithValue(r.Context(), ctxKeyPrincipal{}, kongproto.Principal{Kind: "peer", Transport: "unix", UID: &uid}))
	}
	if principal != "" {
		r = r.WithContext(context.WithValue(r.Context(), principalKey{}, principal))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestPairingSingleUseExpirationPersistence(t *testing.T) {
	dir := t.TempDir()
	p := newPairingService(dir)
	card := kongproto.HostCard{Label: "Kong", Endpoints: []string{"https://kong.tail.example"}}
	info, e := p.create(card)
	if e != nil {
		t.Fatal(e)
	}
	nonce := info.Bundle.Token
	token, e := p.exchange(nonce, "Phone")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = p.exchange(nonce, "Phone"); e == nil {
		t.Fatal("pairing code reused")
	}
	id := p.authenticate(token)
	if id == "" || p.authenticate("wrong") != "" {
		t.Fatal("credential authentication failed")
	}
	if newPairingService(dir).authenticate(token) != id {
		t.Fatal("credential did not survive reload")
	}
	rows, _ := p.db.ListPairedDevices()
	if len(rows) != 1 || rows[0].TokenPlaintext != "" || rows[0].TokenSHA256 == token || rows[0].TokenSHA256 == nonce {
		t.Fatalf("paired credential row leaked plaintext secret: %+v", rows)
	}
	fi, _ := os.Stat(filepath.Join(dir, "kong.db"))
	if fi.Mode().Perm() != 0600 {
		t.Fatalf("mode %o", fi.Mode().Perm())
	}
	info, _ = p.create(card)
	p.expires = time.Now().Add(-time.Second)
	if _, e = p.exchange(info.Bundle.Token, ""); e == nil {
		t.Fatal("expired nonce accepted")
	}
	info, _ = p.create(card)
	p.cancel()
	if _, e = p.exchange(info.Bundle.Token, ""); e == nil {
		t.Fatal("cancelled nonce accepted")
	}
}
func TestPairingFailsClosedOnCorruptStore(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "kong.db"), []byte("not-a-valid-sqlite-header-at-all"), 0600)
	p := newPairingService(dir)
	if _, err := p.create(kongproto.HostCard{Label: "Kong", Endpoints: []string{"https://server.example"}}); err == nil {
		t.Fatal("corrupt store accepted")
	}
}

func TestClientOwnershipAndRemoteRedaction(t *testing.T) {
	s := managementServer(t)
	uid := os.Getuid()
	s.clients["desktop"] = &clientState{ID: "desktop", Principal: kongproto.Principal{Kind: "peer", Transport: "unix", UID: &uid}, Info: &kongproto.ClientSelfInfo{Label: "Desktop"}}
	s.network = kongproto.NetworkStatus{AuthURL: "https://secret.example", Address: "https://remote.example"}
	s.listeners = []kongproto.ListenerInfo{{Endpoint: "unix:///secret/socket"}}
	w := requestJSON(t, http.HandlerFunc(s.handleClientPreferences), "PUT", "/api/client/preferences", "alice", kongproto.ClientPreferences{ClientID: "desktop", RemoteControl: true})
	if w.Code != 404 {
		t.Fatal("paired identity changed local client", w.Code)
	}
	r := httptest.NewRequest("GET", "/api/status", nil)
	r = r.WithContext(context.WithValue(r.Context(), principalKey{}, "alice"))
	probe := s.probeStatus()
	s.mu.Lock()
	st := s.statusForRequestLocked(r, probe)
	s.mu.Unlock()
	if st.SocketPath != "" || st.Network.AuthURL != "" || st.PID != 0 || st.ResponsiblePath != "" || len(st.Listeners) != 0 || st.You != nil {
		t.Fatal("remote status leaked local metadata", st)
	}
}
func TestCommandPermissionAcknowledgementAndOwnership(t *testing.T) {
	s := managementServer(t)
	uid := os.Getuid()
	cl := &clientState{ID: "target", Principal: kongproto.Principal{Kind: "peer", Transport: "unix", UID: &uid}}
	cc := newControlConn(nil, kongproto.CurrentAPIRevision, cl.Principal, cl)
	cl.ActiveConn = cc
	s.clients[cl.ID] = cl
	cmd := kongproto.ClientCommand{TargetID: cl.ID, Action: "app.show"}
	h := http.HandlerFunc(s.handleClientCommand)
	if w := requestJSON(t, h, "POST", "/api/clients/command", "alice", cmd); w.Code != 403 {
		t.Fatal(w.Code)
	}
	cl.RemoteControl = true
	w := requestJSON(t, h, "POST", "/api/clients/command", "alice", cmd)
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	var result kongproto.CommandResult
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	var ev kongproto.EventMessage
	_ = json.Unmarshal(<-cc.outCh, &ev)
	var delivered kongproto.ClientCommand
	_ = json.Unmarshal(ev.Payload.Payload, &delivered)
	if ev.Seq != 1 || ev.Payload.Type != "remote_command" || delivered.ID != result.ID {
		t.Fatal("command not delivered on sequenced control channel", ev)
	}
	rh := http.HandlerFunc(s.handleCommandResult)
	if w = requestJSON(t, rh, "GET", "/api/clients/command/result?id="+result.ID, "bob", nil); w.Code != 404 {
		t.Fatal("result visible to another requester")
	}
	ack := map[string]string{"id": result.ID, "client_id": "target", "error": ""}
	if w = requestJSON(t, rh, "POST", "/api/clients/command/result", "alice", ack); w.Code != 404 {
		t.Fatal("remote requester acknowledged target command")
	}
	if w = requestJSON(t, rh, "POST", "/api/clients/command/result", "", ack); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = requestJSON(t, rh, "POST", "/api/clients/command/result", "", ack); w.Code != 409 {
		t.Fatal("duplicate acknowledgement accepted")
	}
	w = requestJSON(t, rh, "GET", "/api/clients/command/result?id="+result.ID, "alice", nil)
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	if result.State != "completed" {
		t.Fatal(result)
	}
	cmd.Action = "exec"
	if w = requestJSON(t, h, "POST", "/api/clients/command", "alice", cmd); w.Code != 400 {
		t.Fatal("arbitrary action accepted")
	}
}
func TestSettingsValidatePersistAndControlURLGuard(t *testing.T) {
	s := managementServer(t)
	v := s.settings
	v.Hostname = "kong-test"
	v.RestrictAccount = true
	w := requestJSON(t, http.HandlerFunc(s.handleSettings), "PUT", "/api/settings", "", v)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	reloaded, e := NewServer(s.cfg, nil)
	if e != nil || !reloaded.settings.Equal(v) {
		t.Fatal("settings not persisted", e)
	}
	v.Hostname = "Invalid"
	if w = requestJSON(t, http.HandlerFunc(s.handleSettings), "PUT", "/api/settings", "", v); w.Code != 400 {
		t.Fatal(w.Code)
	}
	v = s.settings
	s.network.SignedIn = true
	v.ControlURL = "https://other.example"
	if w = requestJSON(t, http.HandlerFunc(s.handleSettings), "PUT", "/api/settings", "", v); w.Code != 409 {
		t.Fatal(w.Code)
	}
}
func TestRemoteRoutesDenyUnpairedAndPrivilegedAccess(t *testing.T) {
	s := managementServer(t)
	h := s.remoteHandler()
	for _, path := range []string{"/api/status", "/api/control", "/api/data"} {
		if w := requestJSON(t, h, "GET", path, "", nil); w.Code != 401 {
			t.Fatal(path, w.Code)
		}
	}
	pair, _ := s.transports.pairing.create(kongproto.HostCard{Label: "Remote", Endpoints: []string{"https://remote.example"}})
	token, _ := s.transports.pairing.exchange(pair.Bundle.Token, "browser")
	for _, path := range []string{"/api/bootstrap", "/api/events", "/api/call", "/api/settings", "/api/pairing", "/api/network/login", "/api/client/preferences"} {
		r := httptest.NewRequest("POST", path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 404 {
			t.Fatal(path, w.Code)
		}
	}
	r := httptest.NewRequest("GET", "/api/control", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUpgradeRequired {
		t.Fatalf("expected 426 on authenticated non-WS /api/control, got %d", w.Code)
	}
	s.transports.tailnet.(*fakeTailnet).denied = true
	if w := requestJSON(t, h, "GET", "/", "", nil); w.Code != 403 {
		t.Fatal("identity check bypassed")
	}
}
func TestManagementHTTPRequiresSameUserUnixPeer(t *testing.T) {
	s := managementServer(t)
	mux := http.NewServeMux()
	s.registerManagementRoutes(mux)
	for _, p := range []kongproto.Principal{{Kind: "anonymous", Transport: "tcp"}, {Kind: "peer", Transport: "tcp"}, {Kind: "peer", Transport: "unix"}} {
		r := httptest.NewRequest("POST", "/api/network/login", nil)
		r = r.WithContext(context.WithValue(r.Context(), ctxKeyPrincipal{}, p))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("untrusted management admitted", p, w.Code)
		}
	}
	uid := os.Getuid() + 1
	r := httptest.NewRequest("POST", "/api/network/login", nil)
	r = r.WithContext(context.WithValue(r.Context(), ctxKeyPrincipal{}, kongproto.Principal{Kind: "peer", Transport: "unix", UID: &uid}))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("other Unix user admitted")
	}
}
func runningManagementServer(t *testing.T) *Server {
	t.Helper()
	s := managementServer(t)
	s.cfg.ExtraListeners = []string{"tcp://127.0.0.1:0"}
	s.cfg.AllowAnonymous = true
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(runCtx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	for {
		if _, err := daemonctl.ProbeStatus(ctx, s.cfg.SocketPath); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	return s
}
func TestClientManagementAPIsOverControlRPC(t *testing.T) {
	s := runningManagementServer(t)
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	commands := make(chan kongrpc.SequencedEvent, 2)
	c, boot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: s.cfg, ClientLabel: "Desktop", RemoteControl: true, OnEvent: func(ev kongrpc.SequencedEvent) {
		if ev.Type == "remote_command" {
			commands <- ev
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(context.Background())
	st, err := c.GetStatus(ctx)
	if err != nil || len(st.Clients) != 1 || !st.Clients[0].RemoteControl || st.APIRevision != kongproto.CurrentAPIRevision {
		t.Fatal(st, err)
	}
	st, err = c.UpdateClientPreferences(ctx, "Renamed desktop", false)
	if err != nil || st.Clients[0].Label != "Renamed desktop" || st.Clients[0].RemoteControl {
		t.Fatal(st, err)
	}
	settings := st.Settings
	settings.Hostname = "kong-management-test"
	st, err = c.UpdateSettings(ctx, settings)
	if err != nil || !st.Settings.Equal(settings) {
		t.Fatal(st, err)
	}
	authURL, err := c.Login(ctx)
	if err != nil || authURL != "https://login.example/auth" {
		t.Fatal(authURL, err)
	}
	s.mu.Lock()
	s.network.Address = "https://kong.tail.example"
	s.network.AuthURL = "https://secret.example"
	s.mu.Unlock()
	pair, err := c.CreatePairing(ctx)
	if err != nil || !strings.HasPrefix(pair.Code, "kong://pair?b=") || len(pair.PIN) != 6 {
		t.Fatal(pair, err)
	}
	if err = c.CancelPairing(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = c.UpdateClientPreferences(ctx, "Desktop", true); err != nil {
		t.Fatal(err)
	}
	w := requestJSON(t, http.HandlerFunc(s.handleClientCommand), "POST", "/api/clients/command", "alice", kongproto.ClientCommand{TargetID: boot.ClientID, Action: "app.show"})
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	var command kongproto.ClientCommand
	select {
	case ev := <-commands:
		if ev.Seq == 0 {
			t.Fatal("unsequenced command")
		}
		_ = json.Unmarshal(ev.Data, &command)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err = c.AckCommand(ctx, command.ID, errors.New("Window unavailable.")); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	result := s.commandResults[command.ID]
	s.mu.Unlock()
	if result.State != "failed" || result.Error != "Window unavailable." {
		t.Fatal(result)
	}
	other, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: s.cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close(context.Background())
	if _, err = other.CallRaw(ctx, "management.client.preferences", kongproto.ClientPreferences{ClientID: boot.ClientID, RemoteControl: false}); err == nil {
		t.Fatal("client changed another client's preferences")
	}
	if err = other.AckCommand(ctx, command.ID, nil); err == nil {
		t.Fatal("another client acknowledged target command")
	}
	s.mu.Lock()
	endpoint := s.listeners[1].Endpoint
	s.mu.Unlock()
	tcp, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: s.cfg, Endpoint: endpoint})
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close(context.Background())
	if _, err = tcp.GetStatus(ctx); err == nil {
		t.Fatal("anonymous TCP obtained privileged management status")
	}
	if _, err = tcp.Login(ctx); err == nil {
		t.Fatal("anonymous TCP triggered login")
	}
	raw, err := tcp.CallRaw(ctx, "server.status", nil)
	if err != nil {
		t.Fatal(err)
	}
	var public kongproto.ServerStatus
	_ = json.Unmarshal(raw, &public)
	if public.Network.AuthURL != "" {
		t.Fatal("public status leaked auth URL")
	}
	if err = c.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	st, err = c.GetStatus(ctx)
	if err != nil || st.Settings.TailscaleEnabled {
		t.Fatal(st, err)
	}
}

func TestServerStoppingEventArrivesBeforeDisconnect(t *testing.T) {
	s := runningManagementServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	observed := make(chan string, 4)
	c, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: s.cfg, OnEvent: func(ev kongrpc.SequencedEvent) {
		if ev.Type == "server_stopping" {
			observed <- "stopping"
		}
	}, OnDisconnect: func(error) { observed <- "disconnected" }})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(context.Background())
	if _, err = c.CallRaw(ctx, "server.stop", nil); err != nil {
		t.Fatal("shutdown response lost", err)
	}
	select {
	case event := <-observed:
		if event != "stopping" {
			t.Fatal("control closed before stopping event", event)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestDefaultServerSettingsClampsLongHostname(t *testing.T) {
	for _, raw := range []string{
		"",
		"---",
		"runnervm-macos-26-arm64-4c13900b-7299-4532-a84b-0139a53d8e19.runner.internal",
		strings.Repeat("a", 58) + "-bcdefghij",
		strings.Repeat("a", 80),
	} {
		cfg := defaultServerSettingsForHostname(raw)
		if err := validateServerSettings(cfg); err != nil {
			t.Fatalf("defaultServerSettingsForHostname(%q) produced invalid hostname %q: %v", raw, cfg.Hostname, err)
		}
		if len(cfg.Hostname) == 0 || len(cfg.Hostname) > 63 {
			t.Fatalf("hostname %q length out of [1,63]: %d", cfg.Hostname, len(cfg.Hostname))
		}
	}
}

func TestPairedCredentialLabelProtectionAndRepair(t *testing.T) {
	if got := observedPairedDeviceLabel(&kongproto.ClientSelfInfo{Kind: "mesh_peer", Label: "Mac Studio"}); got != "" {
		t.Fatalf("expected mesh_peer label to be ignored, got %q", got)
	}
	if got := observedPairedDeviceLabel(&kongproto.ClientSelfInfo{Kind: "app", Label: "kongd-peer:hostid:1234"}); got != "" {
		t.Fatalf("expected kongd-peer label to be ignored, got %q", got)
	}
	if got := observedPairedDeviceLabel(&kongproto.ClientSelfInfo{Kind: "app", Label: "iPhone 17"}); got != "iPhone 17" {
		t.Fatalf("expected iPhone 17 label, got %q", got)
	}
	if got := observedPairedDeviceLabel(&kongproto.ClientSelfInfo{Kind: "app", Label: "Kong-Kong-iPhone 17"}); got != "iPhone 17" {
		t.Fatalf("expected stripped iPhone 17 label, got %q", got)
	}
	if got := summaryFromCredential(pairedCredential{Label: "Kong-Studio Mac"}).Label; got != "Studio Mac" {
		t.Fatalf("expected stripped summary label Studio Mac, got %q", got)
	}

	p := newPairingService(t.TempDir())
	_, shared, _, err := p.ensureSharedICloudToken("iCloud Mesh", "")
	if err != nil {
		t.Fatalf("ensureSharedICloudToken: %v", err)
	}
	if !shared.IsSharedICloud() || shared.Kind != "icloud" {
		t.Fatalf("unexpected shared iCloud summary: %+v", shared)
	}
	if updated, changed, err := p.updatePairedDevice(shared.ID, "iPhone 17", ""); err != nil || changed || updated.Label != "iCloud Mesh" {
		t.Fatalf("shared iCloud credential must not be renamed: updated=%+v changed=%v err=%v", updated, changed, err)
	}

	_, manual, err := p.mint("Kong Mobile")
	if err != nil {
		t.Fatalf("mint manual: %v", err)
	}
	if manual.IsSharedICloud() || manual.Kind != "paired" {
		t.Fatalf("unexpected manual summary: %+v", manual)
	}
	if updated, changed, err := p.updatePairedDevice(manual.ID, "kongd-peer:hostid:abc", ""); err != nil || changed || updated.ID != "" {
		t.Fatalf("internal peer label must be ignored: updated=%+v changed=%v err=%v", updated, changed, err)
	}
	if cur, ok := p.pairedCredentialByID(manual.ID); !ok || cur.Label != "Kong Mobile" {
		t.Fatalf("expected manual credential label to remain Kong Mobile, got %+v (ok=%v)", cur, ok)
	}
	if updated, changed, err := p.updatePairedDevice(manual.ID, "iPhone 17", ""); err != nil || !changed || updated.Label != "iPhone 17" {
		t.Fatalf("real client label must update generic manual credential: updated=%+v changed=%v err=%v", updated, changed, err)
	}

	// Pre-seed corrupted shared iCloud label + legacy per-device iCloud rows + manual row.
	dir := t.TempDir()
	db, err := kongdb.OpenStateDir(dir)
	if err != nil {
		t.Fatalf("OpenStateDir: %v", err)
	}
	sharedToken := randomHex(32)
	sharedHash := secretHash(sharedToken)
	manualToken := randomHex(32)
	if err := db.ReplacePairedDevices([]kongdb.PairedDeviceRow{
		{
			ID:             "shared-1",
			TokenSHA256:    sharedHash,
			TokenPlaintext: sharedToken,
			Kind:           "icloud",
			DeviceID:       "",
			Label:          "kongd-peer:hostid:294ce8dcb5ea37356201ba9b13882535",
			ScreenView:     true,
			DesktopControl: true,
			AuthzVersion:   1,
			CreatedAtMs:    2000,
			LastSeenAtMs:   3000,
		},
		{
			ID:             "legacy-1",
			TokenSHA256:    secretHash(randomHex(32)),
			Kind:           "icloud",
			DeviceID:       "client:abc",
			Label:          "kongd-peer:hostid:294ce8dcb5ea37356201ba9b13882535",
			ScreenView:     true,
			DesktopControl: true,
			AuthzVersion:   1,
			CreatedAtMs:    1500,
		},
		{
			ID:             "legacy-2",
			TokenSHA256:    secretHash(randomHex(32)),
			Kind:           "icloud",
			DeviceID:       "client:def",
			Label:          "kong-game",
			ScreenView:     true,
			DesktopControl: false,
			AuthzVersion:   3,
			CreatedAtMs:    1200,
		},
		{
			ID:             "manual-1",
			TokenSHA256:    secretHash(manualToken),
			Kind:           "paired",
			DeviceID:       "",
			Label:          "Kong Mobile",
			ScreenView:     true,
			DesktopControl: true,
			AuthzVersion:   3,
			CreatedAtMs:    2500,
		},
	}); err != nil {
		t.Fatalf("ReplacePairedDevices: %v", err)
	}

	reloaded := newPairingService(dir)
	list, err := reloaded.list()
	if err != nil {
		t.Fatalf("list reloaded: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 credentials after pruning legacy iCloud rows, got %d: %+v", len(list), list)
	}
	if list[0].ID != "shared-1" || !list[0].IsSharedICloud() || list[0].Label != "iCloud Mesh" || list[0].LastSeenAt.UnixMilli() != 3000 {
		t.Fatalf("expected repaired shared iCloud entry first, got %+v", list[0])
	}
	if list[1].ID != "manual-1" || list[1].Label != "Kong Mobile" || list[1].IsSharedICloud() {
		t.Fatalf("expected manual credential second, got %+v", list[1])
	}
	if reloaded.authenticate(sharedToken) != "shared-1" {
		t.Fatalf("shared iCloud token stopped authenticating after repair")
	}

	rows, err := db.ListPairedDevices()
	if err != nil || len(rows) != 2 {
		t.Fatalf("persisted rows after repair = %+v (err=%v)", rows, err)
	}
	var foundPlain bool
	for _, r := range rows {
		if r.ID == "shared-1" {
			foundPlain = r.TokenPlaintext == sharedToken && r.TokenSHA256 == sharedHash && r.Label == "iCloud Mesh"
		}
	}
	if !foundPlain {
		t.Fatalf("shared-1 did not preserve token_plaintext/label in SQLite: %+v", rows)
	}

	if _, ok := reloaded.markAuthenticated(manualToken); !ok {
		t.Fatalf("markAuthenticated manualToken failed")
	}
	afterAuth, _ := reloaded.list()
	if afterAuth[1].LastSeenAt.IsZero() {
		t.Fatalf("expected LastSeenAt recorded after markAuthenticated, got %+v", afterAuth[1])
	}

	revokedIDs, err := reloaded.revokeAllICloud()
	if err != nil || len(revokedIDs) != 1 || revokedIDs[0] != "shared-1" {
		t.Fatalf("revokeAllICloud = (%v, %v), want [shared-1]", revokedIDs, err)
	}
	afterRevoke, _ := reloaded.list()
	if len(afterRevoke) != 1 || afterRevoke[0].ID != "manual-1" {
		t.Fatalf("expected only manual-1 after revokeAllICloud, got %+v", afterRevoke)
	}
}

func TestCurrentHostLabelStripsKongPrefixWithoutChangingSettingsHostname(t *testing.T) {
	s := &Server{}
	s.settings.Hostname = "Kong-Kong-dev"
	if got := s.currentHostLabelLocked(); got != "dev" {
		t.Fatalf("currentHostLabelLocked = %q, want dev", got)
	}
	if s.settings.Hostname != "Kong-Kong-dev" {
		t.Fatalf("settings hostname was mutated: %q", s.settings.Hostname)
	}
}

func TestSharedICloudPairedDeviceRoster(t *testing.T) {
	stateDir := t.TempDir()
	pairing := newPairingService(stateDir)
	sharedToken, shared, _, err := pairing.ensureSharedICloudToken("iCloud Mesh", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pairing.db.Close() })
	manualToken, manual, err := pairing.mint("iCloud Mesh")
	if err != nil {
		t.Fatal(err)
	}
	remoteHost, err := NewRemoteHostManager(RemoteHostManagerOptions{StateDir: stateDir, DeviceLookup: pairing.pairedCredentialByID})
	if err != nil {
		t.Fatal(err)
	}
	observer := &clientState{ID: "observer"}
	observer.ActiveConn = newControlConn(nil, kongproto.CurrentAPIRevision, kongproto.Principal{}, observer)
	s := &Server{
		cfg:        daemonctl.Config{StateDir: stateDir, AllowAnonymous: true},
		remoteHost: remoteHost,
		transports: networkTransportRuntime{pairing: pairing},
		clients:    map[string]*clientState{observer.ID: observer},
		tokens:     make(map[string]string),
	}
	exited := make(chan struct{}, 12)
	server := httptest.NewServer(s.withBearerUpgrade(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.handleControlWS(w, r)
		exited <- struct{}{}
	})))
	t.Cleanup(server.Close)
	addr := server.Listener.Addr().String()
	connect := func(token, reconnect string, info kongproto.ClientSelfInfo, wantChanges int) (*kongrpc.WSConn, kongproto.WelcomeClient) {
		t.Helper()
		ws, client := connectPairedRosterClient(t, addr, token, reconnect, info)
		assertPairedRosterEvents(t, observer.ActiveConn, wantChanges)
		return ws, client
	}
	waitForExit := func() {
		t.Helper()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			t.Fatal("control handler did not exit")
		}
	}

	mac := kongproto.ClientSelfInfo{Kind: "app", Label: " Studio\nMac\x00 ", Platform: " Darwin ", AppInstanceID: "studio-1"}
	_, first := connect(sharedToken, "", mac, 1)
	macWS, replacement := connect(sharedToken, first.ReconnectToken, mac, 0)
	if !replacement.Resumed || replacement.ID != first.ID {
		t.Fatal("expected the original control client to resume")
	}
	waitForExit()
	assertPairedRosterEvents(t, observer.ActiveConn, 0)
	duplicate, _ := connect(sharedToken, "", kongproto.ClientSelfInfo{
		Kind: "app", Label: "Localhost", Platform: "macos", AppInstanceID: "studio-1",
	}, 0)
	connect(sharedToken, "", kongproto.ClientSelfInfo{
		Kind: "app", Label: "Studio Mac", Platform: "macos", AppInstanceID: "studio-2",
	}, 1)
	_, browser := connect(sharedToken, "", kongproto.ClientSelfInfo{
		Kind: "browser", Label: "kongd-peer:hostid:internal", Platform: " WEB ",
	}, 1)
	_, oversized := connect(sharedToken, "", kongproto.ClientSelfInfo{
		Kind: "app", Label: " localhost ", Platform: "private-platform", AppInstanceID: strings.Repeat("x", 512),
	}, 1)
	connect(sharedToken, "", kongproto.ClientSelfInfo{Kind: "mesh_peer", Label: "Mesh peer"}, 0)
	connect(sharedToken, "", kongproto.ClientSelfInfo{Kind: "cli", Label: "CLI client"}, 0)
	connect("invalid-bearer", "", kongproto.ClientSelfInfo{Kind: "app", Label: "Unauthenticated"}, 0)
	connect(manualToken, "", kongproto.ClientSelfInfo{Kind: "app", Label: "Localhost"}, 0)

	findRoster := func(method string, body any, wantCredentials int) kongproto.PairedClientSummary {
		t.Helper()
		w := requestJSON(t, http.HandlerFunc(s.handlePairedClients), method, "/api/pairing/clients", "", body)
		var out struct {
			Clients []kongproto.PairedClientSummary `json:"clients"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK || len(out.Clients) != wantCredentials {
			t.Fatalf("%s paired clients: status=%d, body=%s, error=%v", method, w.Code, w.Body, err)
		}
		var sharedSummary kongproto.PairedClientSummary
		for _, client := range out.Clients {
			if client.ID == shared.ID {
				sharedSummary = client
			} else if client.ConnectedDevices != nil {
				t.Errorf("%s returned a roster for a manual credential: %+v", method, client)
			}
		}
		if sharedSummary.ID == "" || sharedSummary.Label != "iCloud Mesh" {
			t.Fatalf("%s returned an unexpected shared credential: %+v", method, sharedSummary)
		}
		return sharedSummary
	}
	assertRoster := func(summary kongproto.PairedClientSummary, wantNamed int) {
		t.Helper()
		named := 0
		seen := make(map[string]bool)
		for _, device := range summary.ConnectedDevices {
			if device.ID == "" || seen[device.ID] {
				t.Fatalf("empty or duplicate roster ID: %+v", summary.ConnectedDevices)
			}
			seen[device.ID] = true
			switch {
			case device.ID == browser.ID && device.Label == "" && device.Platform == "web":
			case device.ID == oversized.ID && device.Label == "" && device.Platform == "":
			case device.Label == "Studio Mac" && device.Platform == "macos":
				named++
			default:
				t.Errorf("unexpected device on roster: %+v", device)
			}
		}
		if named != wantNamed || !seen[browser.ID] || !seen[oversized.ID] || len(seen) != wantNamed+2 {
			t.Fatalf("unexpected shared iCloud roster: %+v", summary.ConnectedDevices)
		}
	}

	assertRoster(findRoster(http.MethodGet, nil, 2), 2)
	patched := findRoster(http.MethodPatch, map[string]any{"client_id": shared.ID, "host_screen_view": true}, 2)
	assertRoster(patched, 2)
	if !patched.HostScreenView || patched.HostDesktopControl || patched.AuthzVersion != shared.AuthzVersion+1 {
		t.Fatalf("PATCH did not apply permissions to the shared credential: %+v", patched)
	}
	assertPairedRosterEvents(t, observer.ActiveConn, 0)
	assertRoster(findRoster(http.MethodDelete, map[string]string{"id": manual.ID}, 1), 2)
	waitForExit()
	assertPairedRosterEvents(t, observer.ActiveConn, 0)

	_ = duplicate.CloseWithStatus(kongproto.WSCloseNormal, "")
	waitForExit()
	assertPairedRosterEvents(t, observer.ActiveConn, 0)
	_ = macWS.ForceClose()
	waitForExit()
	assertPairedRosterEvents(t, observer.ActiveConn, 1)
	assertRoster(findRoster(http.MethodGet, nil, 1), 1)
}

func connectPairedRosterClient(t *testing.T, addr, token, reconnect string, info kongproto.ClientSelfInfo) (*kongrpc.WSConn, kongproto.WelcomeClient) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, err := kongrpc.DialWebSocketWithOptions(ctx, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}, "/api/control", kongrpc.WsDialOptions{
		Host: addr, Subprotocol: kongproto.ControlProtocol, Headers: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.ForceClose() })
	deadline, _ := ctx.Deadline()
	_ = ws.SetReadDeadline(deadline)
	write := func(value any) {
		t.Helper()
		frame, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := ws.WriteText(frame); err != nil {
			t.Fatal(err)
		}
	}
	read := func(value any) {
		t.Helper()
		_, frame, err := ws.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(frame, value); err != nil {
			t.Fatal(err)
		}
	}
	rev := kongproto.CurrentAPIRevision
	write(kongproto.HelloMessage{
		Type: "hello", Protocol: kongproto.ControlProtocol, APIRevision: &rev, ReconnectToken: reconnect, ClientInfo: &info,
	})
	var welcome kongproto.WelcomeMessage
	read(&welcome)
	if welcome.Type != "welcome" || welcome.Client == nil {
		t.Fatal("expected control welcome with a client ID")
	}
	// A response confirms the server is through the connection lifecycle before checking events.
	write(kongproto.RequestMessage{Type: "request", ID: "ready", Method: "management.pairing.list"})
	for {
		var response kongproto.ResponseMessage
		read(&response)
		if response.Type == "response" && response.ID == "ready" {
			return ws, *welcome.Client
		}
	}
}

func assertPairedRosterEvents(t *testing.T, observer *controlConn, want int) {
	t.Helper()
	count := 0
	for len(observer.outCh) > 0 {
		var event kongproto.EventMessage
		if err := json.Unmarshal(<-observer.outCh, &event); err != nil {
			t.Fatal(err)
		}
		if event.Payload.Type != "paired_device_connections_changed" {
			continue
		}
		if data := string(event.Payload.Payload); data != "" && data != "null" {
			t.Errorf("unexpected roster event data: %s", data)
		}
		count++
	}
	if count != want {
		t.Fatalf("received %d roster change events, want %d", count, want)
	}
}
