package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

type stubGatewayClient struct {
	callFn func(ctx context.Context, nodeID, method string, params, out any) error
}

func (c *stubGatewayClient) CallNode(ctx context.Context, nodeID, method string, params, out any) error {
	return c.callFn(ctx, nodeID, method, params, out)
}
func (c *stubGatewayClient) CallNodeRaw(context.Context, string, string, any) (json.RawMessage, error) {
	return nil, nil
}
func (c *stubGatewayClient) Bootstrap(context.Context) (kongrpc.BootstrapOutput, error) {
	return kongrpc.BootstrapOutput{}, nil
}
func (c *stubGatewayClient) DialRaw(context.Context) (net.Conn, error) { return nil, nil }
func (c *stubGatewayClient) PrepareNodeHTTPRequest(*http.Request)      {}
func (c *stubGatewayClient) RawClient() *kongrpc.Client                { return nil }
func (c *stubGatewayClient) HostID() string                            { return "host:local" }
func (c *stubGatewayClient) Endpoint() string                          { return "" }
func (c *stubGatewayClient) Connected() bool                           { return true }
func (c *stubGatewayClient) SupportsFeature(string) bool               { return true }
func (c *stubGatewayClient) Close(context.Context) error               { return nil }

type fakeProfileSyncHost struct {
	gw         Client
	prefs      prefs.Preferences
	configs    map[string]kongproto.NodeConfig
	applied    int
	favs       []string
	nonInline  bool
	asyncRPC   bool
	deferUI    bool
	mu         sync.Mutex
	deferredUI []func()
}

func (h *fakeProfileSyncHost) Gateway() Client {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.gw
}
func (h *fakeProfileSyncHost) Prefs() *prefs.Preferences { return &h.prefs }
func (h *fakeProfileSyncHost) IsInlineTestGateway() bool { return !h.nonInline }
func (h *fakeProfileSyncHost) RunAgentRPC(fn func()) {
	if h.asyncRPC {
		go fn()
		return
	}
	fn()
}
func (h *fakeProfileSyncHost) PostUIUpdate(fn func()) {
	if h.deferUI {
		h.mu.Lock()
		h.deferredUI = append(h.deferredUI, fn)
		h.mu.Unlock()
		return
	}
	fn()
}
func (h *fakeProfileSyncHost) drainDeferredUI() {
	for {
		h.mu.Lock()
		if len(h.deferredUI) == 0 {
			h.mu.Unlock()
			return
		}
		fn := h.deferredUI[0]
		h.deferredUI = h.deferredUI[1:]
		h.mu.Unlock()
		fn()
	}
}
func (h *fakeProfileSyncHost) TargetNodeID(id string) string {
	if id == LocalServerID {
		return ""
	}
	return id
}
func (h *fakeProfileSyncHost) StoreNodeConfig(id string, nc kongproto.NodeConfig) {
	h.mu.Lock()
	if h.configs == nil {
		h.configs = make(map[string]kongproto.NodeConfig)
	}
	h.configs[id] = nc
	h.mu.Unlock()
}
func (h *fakeProfileSyncHost) NodeConfigFor(id string) (kongproto.NodeConfig, bool) {
	h.mu.Lock()
	nc, ok := h.configs[id]
	h.mu.Unlock()
	return nc, ok
}
func (h *fakeProfileSyncHost) HasControlBackendFor(string) bool { return true }
func (h *fakeProfileSyncHost) OnLocalNodeConfigUpdated(nc kongproto.NodeConfig) {
	ApplyLocalNodeConfigToPrefs(&h.prefs, nc)
	h.favs = append([]string(nil), nc.Integrations.FavoriteModels...)
}
func (h *fakeProfileSyncHost) OnMeshProfileAppliedLive(kongproto.MeshProfile) { h.applied++ }
func (h *fakeProfileSyncHost) InvalidateSettingsAndAllWindows()               {}

func TestProfileSyncApplyPushAndNodeConfig(t *testing.T) {
	var methods []string
	host := &fakeProfileSyncHost{
		prefs:   prefs.Default(),
		configs: make(map[string]kongproto.NodeConfig),
		gw: &stubGatewayClient{
			callFn: func(_ context.Context, nodeID, method string, params, out any) error {
				methods = append(methods, method)
				switch method {
				case "config.mesh.set":
					req := params.(map[string]any)["profile"].(kongproto.MeshProfile)
					req.Revision = 5
					*out.(*kongproto.MeshProfile) = req
				case "config.node.set":
					req := params.(kongproto.NodeConfigSetInput).Config
					req.Version = 2
					*out.(*kongproto.NodeConfig) = req
				}
				return nil
			},
		},
	}

	ps := NewProfileSync(host)
	initMP := kongproto.DefaultMeshProfile()
	initMP.Revision = 1
	ps.ApplyServerLive(initMP)
	if !ps.Loaded() || host.applied != 1 {
		t.Fatalf("expected initial ApplyServerLive to hydrate profile: loaded=%v applied=%d", ps.Loaded(), host.applied)
	}

	host.prefs.Interface.FollowUpBehavior = "queue"
	ps.PushMeshProfileAsync()
	if ps.Current().Revision != 5 || ps.Current().Interface.FollowUpBehavior != "queue" {
		t.Fatalf("expected inline push to update revision and follow-up behavior, got %+v", ps.Current())
	}

	var doneNC kongproto.NodeConfig
	ps.PushNodeConfigAsync(LocalServerID, kongproto.NodeConfig{
		Integrations: kongproto.NodeIntegrationsConfig{FavoriteModels: []string{"codex:gpt-5"}},
	}, nil, false, func(nc kongproto.NodeConfig, err error) {
		if err != nil {
			t.Fatalf("PushNodeConfigAsync err: %v", err)
		}
		doneNC = nc
	})
	if doneNC.Version != 2 || len(host.favs) != 1 || host.favs[0] != "codex:gpt-5" {
		t.Fatalf("expected NodeConfig pushed and favs updated, nc=%+v favs=%v", doneNC, host.favs)
	}
	if len(methods) != 2 || methods[0] != "config.mesh.set" || methods[1] != "config.node.set" {
		t.Fatalf("unexpected RPC sequence: %v", methods)
	}
}

func TestProfileSyncPrefsChangeBeforeHydrationSurvivesServerProfile(t *testing.T) {
	var pushed int
	host := &fakeProfileSyncHost{
		prefs:   prefs.Default(),
		configs: make(map[string]kongproto.NodeConfig),
		gw: &stubGatewayClient{
			callFn: func(_ context.Context, _ string, method string, params, out any) error {
				if method == "config.mesh.set" {
					pushed++
					req := params.(map[string]any)["profile"].(kongproto.MeshProfile)
					req.Revision = 8
					*out.(*kongproto.MeshProfile) = req
				}
				return nil
			},
		},
	}
	ps := NewProfileSync(host)
	host.prefs.Interface.FontSize = 17
	ps.PushMeshProfileAsync()
	if ps.Loaded() {
		t.Fatal("PushMeshProfileAsync must not mark the profile loaded")
	}

	serverMP := kongproto.DefaultMeshProfile()
	serverMP.Revision = 7
	serverMP.Interface.FontSize = 13
	ps.ApplyServerLive(serverMP)

	if !ps.Loaded() {
		t.Fatal("ApplyServerLive should hydrate the profile")
	}
	if got := host.prefs.Interface.FontSize; got != 17 {
		t.Fatalf("local change before hydration was overwritten: font size = %v, want 17", got)
	}
	if pushed == 0 {
		t.Fatal("pending pre-hydration change was not pushed after hydration")
	}
}

func TestProfileSyncReconciledServerResponses(t *testing.T) {
	for _, nonInline := range []bool{false, true} {
		mode := "inline"
		if nonInline {
			mode = "async"
		}
		t.Run(mode+"/older-server-drops-groups", func(t *testing.T) {
			initMP := kongproto.DefaultMeshProfile()
			initMP.Revision = 804
			host := &fakeProfileSyncHost{
				prefs:     prefs.Default(),
				configs:   make(map[string]kongproto.NodeConfig),
				nonInline: nonInline,
				deferUI:   nonInline,
				gw: &stubGatewayClient{
					callFn: func(_ context.Context, _ string, method string, _ any, out any) error {
						if method != "config.mesh.set" {
							t.Fatalf("unexpected method %q", method)
						}
						// Simulate older server ignoring unknown sidebar_session_groups and returning unchanged rev.
						*out.(*kongproto.MeshProfile) = initMP
						return nil
					},
				},
			}
			ps := NewProfileSync(host)
			ps.ApplyServerLive(initMP)
			beforeApplied := host.applied

			host.prefs.Interface.SidebarSessionGroups = map[string]string{"sess-child": "sess-root"}
			ps.PushMeshProfileAsync()
			host.drainDeferredUI()

			if len(host.prefs.Interface.SidebarSessionGroups) != 0 {
				t.Fatalf("expected rejected groups reverted in prefs, got %+v", host.prefs.Interface.SidebarSessionGroups)
			}
			if len(ps.Current().Interface.SidebarSessionGroups) != 0 {
				t.Fatalf("expected rejected groups reverted in ps.Current(), got %+v", ps.Current().Interface.SidebarSessionGroups)
			}
			if host.applied != beforeApplied+1 {
				t.Fatalf("expected OnMeshProfileAppliedLive to fire once, got delta=%d", host.applied-beforeApplied)
			}
		})

		t.Run(mode+"/concurrent-peer-edit-reconciles", func(t *testing.T) {
			initMP := kongproto.DefaultMeshProfile()
			initMP.Revision = 10
			host := &fakeProfileSyncHost{
				prefs:     prefs.Default(),
				configs:   make(map[string]kongproto.NodeConfig),
				nonInline: nonInline,
				deferUI:   nonInline,
				gw: &stubGatewayClient{
					callFn: func(_ context.Context, _ string, method string, params, out any) error {
						if method != "config.mesh.set" {
							t.Fatalf("unexpected method %q", method)
						}
						req := params.(map[string]any)["profile"].(kongproto.MeshProfile)
						req.Revision = 12
						req.Interface.FontSize = 18
						*out.(*kongproto.MeshProfile) = req
						return nil
					},
				},
			}
			ps := NewProfileSync(host)
			ps.ApplyServerLive(initMP)
			beforeApplied := host.applied

			wantGroups := map[string]string{"sess-child": "sess-root"}
			host.prefs.Interface.SidebarSessionGroups = maps.Clone(wantGroups)
			ps.PushMeshProfileAsync()
			host.drainDeferredUI()

			if host.prefs.Interface.FontSize != 18 || !maps.Equal(host.prefs.Interface.SidebarSessionGroups, wantGroups) {
				t.Fatalf("expected reconciled FontSize=18 and groups=%+v, got font=%v groups=%+v",
					wantGroups, host.prefs.Interface.FontSize, host.prefs.Interface.SidebarSessionGroups)
			}
			if ps.Current().Revision != 12 || ps.Current().Interface.FontSize != 18 {
				t.Fatalf("expected ps.Current() updated to reconciled rev 12/font 18, got %+v", ps.Current())
			}
			if host.applied != beforeApplied+1 {
				t.Fatalf("expected OnMeshProfileAppliedLive to fire once, got delta=%d", host.applied-beforeApplied)
			}
		})
	}

	t.Run("async/stale-reconciled-callback-does-not-clobber-newer-local-edit", func(t *testing.T) {
		initMP := kongproto.DefaultMeshProfile()
		initMP.Revision = 20
		var callIdx atomic.Int32
		host := &fakeProfileSyncHost{
			prefs:     prefs.Default(),
			configs:   make(map[string]kongproto.NodeConfig),
			nonInline: true,
			deferUI:   true,
			gw: &stubGatewayClient{
				callFn: func(_ context.Context, _ string, method string, params, out any) error {
					n := callIdx.Add(1)
					if n == 1 {
						// Older server drops groups on push 1.
						*out.(*kongproto.MeshProfile) = initMP
						return nil
					}
					req := params.(map[string]any)["profile"].(kongproto.MeshProfile)
					req.Revision = 21
					*out.(*kongproto.MeshProfile) = req
					return nil
				},
			},
		}
		ps := NewProfileSync(host)
		ps.ApplyServerLive(initMP)

		// First edit triggers RPC 1 returning reconciled server profile, queued as deferred UI callback.
		host.prefs.Interface.SidebarSessionGroups = map[string]string{"sess-child": "sess-root"}
		ps.PushMeshProfileAsync()
		host.mu.Lock()
		nDef := len(host.deferredUI)
		host.mu.Unlock()
		if nDef != 1 {
			t.Fatalf("expected 1 deferred UI update, got %d", nDef)
		}

		// Before deferred UI callback runs, user makes a newer local edit (FontSize=17) and pushes.
		host.prefs.Interface.FontSize = 17
		ps.PushMeshProfileAsync()

		// Now drain the stale deferred callback from push 1; it must not overwrite FontSize=17.
		host.drainDeferredUI()

		if host.prefs.Interface.FontSize != 17 {
			t.Fatalf("stale reconciled callback overwrote newer local edit: FontSize=%v, want 17", host.prefs.Interface.FontSize)
		}
		if ps.Current().Interface.FontSize != 17 {
			t.Fatalf("stale reconciled callback overwrote ps.Current(): FontSize=%v, want 17", ps.Current().Interface.FontSize)
		}
	})
}

func TestProfileSyncOfflineDirtyRecoveryAndNodeConfigSerialization(t *testing.T) {
	// 1. Offline / failed MeshProfile edits mark dirty, survive reconnect, reconcile, and FlushPending pushes them.
	initMP := kongproto.DefaultMeshProfile()
	initMP.Revision = 10

	failPush := true
	var pushed []kongproto.MeshProfile
	gw := &stubGatewayClient{
		callFn: func(_ context.Context, _ string, method string, params, out any) error {
			if method == "config.mesh.set" {
				if failPush {
					return errors.New("temporary offline")
				}
				req := params.(map[string]any)["profile"].(kongproto.MeshProfile)
				req.Revision = 15
				pushed = append(pushed, req)
				*out.(*kongproto.MeshProfile) = req
			}
			return nil
		},
	}
	host := &fakeProfileSyncHost{
		prefs:   prefs.Default(),
		configs: make(map[string]kongproto.NodeConfig),
		gw:      gw,
	}
	ps := NewProfileSync(host)
	ps.ApplyServerLive(initMP)

	host.prefs.Interface.FollowUpBehavior = "steer"
	ps.PushMeshProfileAsync()
	// RPC failed; edit again while offline (`gw = nil`).
	host.mu.Lock()
	host.gw = nil
	host.mu.Unlock()
	host.prefs.Usage.Metric = "tokens"
	ps.PushMeshProfileAsync()

	// Reconnect receives a server update (FontSize=19) at Revision=12.
	// ApplyServerLive should merge local dirty edits on top of rev 12 and push via FlushPending.
	failPush = false
	host.mu.Lock()
	host.gw = gw
	host.mu.Unlock()

	remoteMP := initMP
	remoteMP.Revision = 12
	remoteMP.Interface.FontSize = 19
	ps.ApplyServerLive(remoteMP)

	if len(pushed) != 1 {
		t.Fatalf("expected FlushPending via ApplyServerLive to push once, got %d", len(pushed))
	}
	if pushed[0].Interface.FollowUpBehavior != "steer" || pushed[0].Usage.Metric != "tokens" || pushed[0].Interface.FontSize != 19 {
		t.Fatalf("expected reconciled dirty edits + server FontSize=19, got %+v", pushed[0])
	}

	// 2. MutateNodeConfigAsync fetches uncached NodeConfig first, serializes concurrent edits,
	//    and sends APIKey/ClearAPIKey inside Config.Translation without leaking plaintext into cache.
	serverNC := kongproto.DefaultNodeConfig(kongproto.ServerSettings{Hostname: "mac-studio"})
	serverNC.Integrations.ClaudeBinaryPath = "/opt/bin/claude"
	serverNC.Proxy.Mode = kongproto.ProxyModeManual
	serverNC.Proxy.URL = "http://127.0.0.1:7890"
	var rpcMu sync.Mutex
	var gotKey string
	var gotClear bool
	firstSetStarted := make(chan struct{})
	allowFirstSetFinish := make(chan struct{})
	setCalls := 0
	var doneWG sync.WaitGroup

	nodeGW := &stubGatewayClient{
		callFn: func(_ context.Context, _ string, method string, params, out any) error {
			switch method {
			case "config.node.get":
				rpcMu.Lock()
				*out.(*kongproto.NodeConfig) = serverNC
				rpcMu.Unlock()
			case "config.node.set":
				in := params.(kongproto.NodeConfigSetInput).Config
				rpcMu.Lock()
				setCalls++
				n := setCalls
				rpcMu.Unlock()
				if n == 1 {
					close(firstSetStarted)
					<-allowFirstSetFinish
				}
				rpcMu.Lock()
				if in.Translation.APIKey != "" {
					gotKey = in.Translation.APIKey
					in.Translation.HasAPIKey = true
					in.Translation.APIKey = ""
				}
				if in.Translation.ClearAPIKey {
					gotClear = true
					in.Translation.HasAPIKey = false
					in.Translation.ClearAPIKey = false
				}
				in.Revision++
				serverNC = in
				*out.(*kongproto.NodeConfig) = in
				rpcMu.Unlock()
			}
			return nil
		},
	}
	asyncHost := &fakeProfileSyncHost{
		prefs:     prefs.Default(),
		configs:   make(map[string]kongproto.NodeConfig),
		gw:        nodeGW,
		nonInline: true,
		asyncRPC:  true,
	}
	ps2 := NewProfileSync(asyncHost)

	apiKeyVal := "sk-live-secret"
	doneWG.Add(2)
	// First mutation sets API key on uncached node (must fetch ClaudeBinaryPath & Proxy first!).
	ps2.MutateNodeConfigAsync("remote-b", func(nc *kongproto.NodeConfig) {
		nc.Translation.Enabled = true
	}, &apiKeyVal, false, func(out kongproto.NodeConfig, err error) {
		defer doneWG.Done()
		if err != nil {
			t.Fatalf("first MutateNodeConfigAsync err: %v", err)
		}
	})
	<-firstSetStarted
	// Second concurrent mutation on same uncached node changes terminal shell; must queue behind first!
	ps2.MutateNodeConfigAsync("remote-b", func(nc *kongproto.NodeConfig) {
		nc.Terminal.ShellMode = "zsh"
	}, nil, false, func(out kongproto.NodeConfig, err error) {
		defer doneWG.Done()
		if err != nil {
			t.Fatalf("second MutateNodeConfigAsync err: %v", err)
		}
	})
	close(allowFirstSetFinish)
	doneWG.Wait()

	cachedNC, ok := asyncHost.NodeConfigFor("remote-b")
	if !ok || !cachedNC.Translation.Enabled || !cachedNC.Translation.HasAPIKey || cachedNC.Translation.APIKey != "" ||
		cachedNC.Terminal.ShellMode != "zsh" || cachedNC.Integrations.ClaudeBinaryPath != "/opt/bin/claude" ||
		cachedNC.Proxy.URL != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected serialized/hydrated NodeConfig after concurrent edits: ok=%v nc=%+v", ok, cachedNC)
	}
	if gotKey != "sk-live-secret" || gotClear {
		t.Fatalf("unexpected APIKey wire values: gotKey=%q gotClear=%v", gotKey, gotClear)
	}

	// Clear API key cleanly.
	doneWG.Add(1)
	ps2.MutateNodeConfigAsync("remote-b", nil, nil, true, func(out kongproto.NodeConfig, err error) {
		defer doneWG.Done()
		if err != nil || out.Translation.HasAPIKey {
			t.Fatalf("clear APIKey failed: err=%v out=%+v", err, out.Translation)
		}
	})
	doneWG.Wait()
	if !gotClear {
		t.Fatal("expected Config.Translation.ClearAPIKey=true sent over wire")
	}

	// Verify AI provider & SystemOne write-only secrets pass once on wire and never remain cached.
	var gotAIKey, gotSysTok string
	aiGW := &stubGatewayClient{
		callFn: func(_ context.Context, _ string, method string, params, out any) error {
			switch method {
			case "config.node.get":
				rpcMu.Lock()
				*out.(*kongproto.NodeConfig) = kongproto.CloneNodeConfig(serverNC)
				rpcMu.Unlock()
			case "config.node.set":
				in := kongproto.CloneNodeConfig(params.(kongproto.NodeConfigSetInput).Config)
				rpcMu.Lock()
				if len(in.AI.Providers) > 0 && in.AI.Providers[0].APIKey != "" {
					gotAIKey = in.AI.Providers[0].APIKey
					in.AI.Providers[0].HasAPIKey = true
					in.AI.Providers[0].APIKey = ""
				}
				if in.AI.SystemOne.Token != "" {
					gotSysTok = in.AI.SystemOne.Token
					in.AI.SystemOne.HasToken = true
					in.AI.SystemOne.Token = ""
				}
				in.Revision++
				serverNC = kongproto.CloneNodeConfig(in)
				*out.(*kongproto.NodeConfig) = in
				rpcMu.Unlock()
			}
			return nil
		},
	}
	aiHost := &fakeProfileSyncHost{
		prefs:     prefs.Default(),
		configs:   map[string]kongproto.NodeConfig{"remote-ai": kongproto.CloneNodeConfig(serverNC)},
		gw:        aiGW,
		nonInline: true,
		asyncRPC:  true,
	}
	psAI := NewProfileSync(aiHost)
	doneWG.Add(1)
	psAI.MutateNodeConfigAsync("remote-ai", func(nc *kongproto.NodeConfig) {
		nc.AI.Providers = []kongproto.AIProviderConfig{{
			ID:      "magpie",
			Name:    "Magpie",
			Enabled: true,
			BaseURL: "http://127.0.0.1:3425/v1",
			APIKey:  "sk-ai-wire-secret",
		}}
		nc.AI.SystemOne = kongproto.SystemOneConfig{
			Enabled:  true,
			Endpoint: kongproto.DefaultSystemOneURL,
			Token:    "sys-wire-secret",
		}
	}, nil, false, func(out kongproto.NodeConfig, err error) {
		defer doneWG.Done()
		if err != nil {
			t.Fatalf("MutateNodeConfigAsync AI secrets err: %v", err)
		}
	})
	doneWG.Wait()
	if gotAIKey != "sk-ai-wire-secret" || gotSysTok != "sys-wire-secret" {
		t.Fatalf("expected AI secrets transmitted once over wire, got ai=%q sys=%q", gotAIKey, gotSysTok)
	}
	cachedAI, ok := aiHost.NodeConfigFor("remote-ai")
	if !ok || len(cachedAI.AI.Providers) != 1 || !cachedAI.AI.Providers[0].HasAPIKey ||
		cachedAI.AI.Providers[0].APIKey != "" || !cachedAI.AI.SystemOne.HasToken || cachedAI.AI.SystemOne.Token != "" {
		t.Fatalf("expected secrets stripped from cached NodeConfig, got %+v", cachedAI.AI)
	}
}

func TestProfileSyncPreservesStreamRevealWhenOlderServerOmitsFields(t *testing.T) {
	host := &fakeProfileSyncHost{
		prefs: prefs.Default(),
		gw: &stubGatewayClient{
			callFn: func(_ context.Context, _ string, method string, params, out any) error {
				if method == "config.mesh.set" {
					req := params.(map[string]any)["profile"].(kongproto.MeshProfile)
					// Simulate an older Kong Server that drops unknown stream reveal fields.
					req.Interface.StreamRevealEffect = ""
					req.Interface.StreamRevealUnit = ""
					req.Revision++
					*out.(*kongproto.MeshProfile) = req
				}
				return nil
			},
		},
	}
	ps := NewProfileSync(host)
	initial := kongproto.DefaultMeshProfile()
	initial.Revision = 1
	initial.Interface.StreamRevealEffect = ""
	initial.Interface.StreamRevealUnit = ""
	ps.ApplyServerLive(initial)

	host.prefs.Interface.StreamRevealEffect = prefs.StreamRevealDecode
	host.prefs.Interface.StreamRevealUnit = prefs.StreamRevealUnitPhrase
	ps.PushMeshProfileAsync()

	if got := host.prefs.Interface.StreamRevealEffect; got != prefs.StreamRevealDecode {
		t.Fatalf("older server reset StreamRevealEffect to %q, want %q", got, prefs.StreamRevealDecode)
	}
	if got := host.prefs.Interface.StreamRevealUnit; got != prefs.StreamRevealUnitPhrase {
		t.Fatalf("older server reset StreamRevealUnit to %q, want %q", got, prefs.StreamRevealUnitPhrase)
	}
	if ps.dirty {
		t.Fatal("expected ProfileSync not to loop dirty when only unsupported stream reveal fields were omitted")
	}

	// An authoritative newer server explicitly sending a normalized value must still apply.
	auth := kongproto.DefaultMeshProfile()
	auth.Revision = 5
	auth.Interface.StreamRevealEffect = prefs.StreamRevealRise
	auth.Interface.StreamRevealUnit = prefs.StreamRevealUnitWord
	ps.ApplyServerLive(auth)
	if got := host.prefs.Interface.StreamRevealEffect; got != prefs.StreamRevealRise {
		t.Fatalf("expected authoritative server effect %q, got %q", prefs.StreamRevealRise, got)
	}
}
