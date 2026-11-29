package gateway

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"testing"

	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

type stubGatewayClient struct {
	callFn func(ctx context.Context, nodeID, method string, params, out any) (uint64, error)
}

func (c *stubGatewayClient) CallNode(ctx context.Context, nodeID, method string, params, out any) (uint64, error) {
	return c.callFn(ctx, nodeID, method, params, out)
}
func (c *stubGatewayClient) CallNodeRaw(context.Context, string, string, any) (json.RawMessage, uint64, error) {
	return nil, 0, nil
}
func (c *stubGatewayClient) Bootstrap(context.Context) (kongrpc.BootstrapOutput, error) {
	return kongrpc.BootstrapOutput{}, nil
}
func (c *stubGatewayClient) DialRaw(context.Context) (net.Conn, error)      { return nil, nil }
func (c *stubGatewayClient) PrepareExtensionHTTPRequest(*http.Request)       {}
func (c *stubGatewayClient) RawClient() *kongrpc.Client                      { return nil }
func (c *stubGatewayClient) HostID() string                                  { return "host:local" }
func (c *stubGatewayClient) Endpoint() string                                { return "" }
func (c *stubGatewayClient) Connected() bool                                 { return true }
func (c *stubGatewayClient) SupportsFeature(string) bool                     { return true }
func (c *stubGatewayClient) Close(context.Context) error                     { return nil }

type fakeProfileSyncHost struct {
	gw      Client
	prefs   prefs.Preferences
	configs map[string]kongproto.NodeConfig
	applied int
	favs    []string
}

func (h *fakeProfileSyncHost) Gateway() Client                           { return h.gw }
func (h *fakeProfileSyncHost) Prefs() *prefs.Preferences               { return &h.prefs }
func (h *fakeProfileSyncHost) IsInlineTestGateway() bool                 { return true }
func (h *fakeProfileSyncHost) RunAgentRPC(fn func())                     { fn() }
func (h *fakeProfileSyncHost) PostUIUpdate(fn func())                    { fn() }
func (h *fakeProfileSyncHost) TargetNodeID(id string) string {
	if id == LocalServerID {
		return ""
	}
	return id
}
func (h *fakeProfileSyncHost) StoreNodeConfig(id string, nc kongproto.NodeConfig) {
	h.configs[id] = nc
}
func (h *fakeProfileSyncHost) NodeConfigFor(id string) (kongproto.NodeConfig, bool) {
	nc, ok := h.configs[id]
	return nc, ok
}
func (h *fakeProfileSyncHost) HasControlBackendFor(string) bool     { return true }
func (h *fakeProfileSyncHost) OnFavoriteModelsUpdated(f []string)   { h.favs = append([]string(nil), f...) }
func (h *fakeProfileSyncHost) OnMeshProfileAppliedLive(kongproto.MeshProfile) { h.applied++ }
func (h *fakeProfileSyncHost) InvalidateSettingsAndAllWindows()     {}

func TestProfileSyncApplyPushAndNodeConfig(t *testing.T) {
	var methods []string
	host := &fakeProfileSyncHost{
		prefs:   prefs.Default(),
		configs: make(map[string]kongproto.NodeConfig),
		gw: &stubGatewayClient{
			callFn: func(_ context.Context, nodeID, method string, params, out any) (uint64, error) {
				methods = append(methods, method)
				switch method {
				case "config.mesh.set":
					req := params.(map[string]any)["profile"].(kongproto.MeshProfile)
					req.Revision = 5
					*out.(*kongproto.MeshProfile) = req
				case "config.node.set":
					req := params.(map[string]any)["config"].(kongproto.NodeConfig)
					req.Version = 2
					*out.(*kongproto.NodeConfig) = req
				}
				return 1, nil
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

	host.prefs.Developer.MinimalStream = true
	ps.PushMeshProfileAsync()
	if ps.Current().Revision != 5 || !ps.Current().Developer.MinimalStream {
		t.Fatalf("expected inline push to update revision and flag, got %+v", ps.Current())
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
