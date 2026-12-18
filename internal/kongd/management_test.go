package kongd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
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
func (*fakeTailnet) RefreshAddresses() error { return nil }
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

// namedDevicePrincipal stands for another one of the user's devices, named
// so a test can tell two of them apart.
func namedDevicePrincipal(name string) kongproto.Principal {
	sum := sha256.Sum256([]byte(name))
	return deviceTestPrincipal(hex.EncodeToString(sum[:]))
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
		r = r.WithContext(context.WithValue(r.Context(), ctxKeyPrincipal{}, namedDevicePrincipal(principal)))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestClientOwnershipAndRemoteRedaction(t *testing.T) {
	s := managementServer(t)
	uid := os.Getuid()
	s.clients["desktop"] = &clientState{ID: "desktop", Principal: kongproto.Principal{Kind: "peer", Transport: "unix", UID: &uid}, Info: &kongproto.ClientSelfInfo{Label: "Desktop"}}
	s.network = kongproto.NetworkStatus{AuthURL: "https://secret.example", Address: "https://remote.example"}
	s.listeners = []kongproto.ListenerInfo{{Endpoint: "unix:///secret/socket"}}
	w := requestJSON(t, http.HandlerFunc(s.handleClientPreferences), "PUT", "/api/client/preferences", "alice", kongproto.ClientPreferences{ClientID: "desktop", RemoteControl: true})
	if w.Code != 404 {
		t.Fatal("another device changed a local client's preferences", w.Code)
	}
	r := httptest.NewRequest("GET", "/api/status", nil)
	r = r.WithContext(context.WithValue(r.Context(), ctxKeyPrincipal{}, namedDevicePrincipal("alice")))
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
	cc := newTestConn("target", kongproto.Principal{Kind: "peer", Transport: "unix", UID: &uid}, nil)
	cl := cc.cl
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
	frame, _ := cc.recv(5 * time.Second)
	_ = json.Unmarshal(frame, &ev)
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

// The listeners other devices reach refuse a device that is not one of the
// user's devices, and keep the local user's routes and methods local.
func TestRemoteRoutesRefuseOtherDevicesAndKeepLocalOnlyPaths(t *testing.T) {
	s := managementServer(t)
	h := s.remoteServeHandler(func(r *http.Request) (kongproto.Principal, error) {
		key := r.Header.Get("X-Test-Device")
		p := kongproto.Principal{Transport: "link", Path: "lan", RemoteAddr: "p2p://" + key}
		return s.linkPrincipal(p, key), nil
	})
	call := func(method, path, key string) int {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("X-Test-Device", key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	stranger := testDeviceKey(0x71)
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/status"},
		{"GET", "/api/data"},
		{"POST", kongproto.EventsPath},
		{"POST", kongproto.RPCPathPrefix + "server.status"},
	} {
		if code := call(route.method, route.path, stranger); code != http.StatusForbidden {
			t.Fatalf("%s from a device that is not yours: %d, want 403", route.path, code)
		}
	}

	yours := testDeviceKey(0x72)
	s.devicesList().add(yours, "Studio", "macos", kongproto.DeviceAddedCode)
	for _, path := range []string{"/api/control", "/api/bootstrap", "/api/call", "/api/settings", "/api/pairing", "/api/network/login", "/api/client/preferences"} {
		if code := call("POST", path, yours); code != http.StatusNotFound {
			t.Fatal(path, code)
		}
	}
	// One of your devices reaches the session endpoints, but not methods only
	// the server's own user may call.
	if code := call("POST", kongproto.EventsPath, yours); code != http.StatusBadRequest {
		t.Fatalf("events open without a body: %d, want 400", code)
	}
	if code := call("POST", kongproto.RPCPathPrefix+"server.stop", yours); code != http.StatusForbidden {
		t.Fatalf("server.stop from another device: %d, want 403", code)
	}

	if _, err := s.devicesList().remove(yours); err != nil {
		t.Fatal(err)
	}
	if code := call("POST", kongproto.RPCPathPrefix+"server.status", yours); code != http.StatusForbidden {
		t.Fatalf("a removed device still reaches the server: %d, want 403", code)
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
	if err != nil || len(st.Clients) != 1 || !st.Clients[0].RemoteControl {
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
	s.network.IrohEndpointID = testDeviceKey(0x31)
	s.network.AuthURL = "https://secret.example"
	s.mu.Unlock()
	code, err := c.DevicesCode(ctx)
	if err != nil || !strings.HasPrefix(code.Link, "kong://join?b=") || !kongproto.ValidJoinCode(code.Code) {
		t.Fatal(code, err)
	}
	if err = c.DevicesCodeCancel(ctx); err != nil {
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
