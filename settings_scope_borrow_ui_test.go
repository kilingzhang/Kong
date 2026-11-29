package main

import (
	"context"
	"encoding/json"
	settingsui "kong/internal/ui/settings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func TestGroup6SettingsTwoTierScopeTranslationBorrowAndIngressStrip(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.prefs.Translation.Enabled = true

	var mu sync.Mutex
	var savedNodeID string
	var savedBorrow bool
	var savedNodeCalls int

	fg := newFakeGateway("host:mac-a")
	fg.SetBootstrap(kongrpc.BootstrapOutput{
		ServerStatus: kongproto.ServerStatus{
			Running: true,
			HostID:  "host:mac-a",
			Version: kongproto.Version,
		},
		MeshNodes: []kongrpc.MeshNodeSummary{
			{ID: "host:mac-a", Label: "Mac A", Online: true, IsIngress: true},
			{ID: "mac-studio", Label: "Mac Studio", Online: true, ActiveRoute: "lan", RTTMs: 12},
		},
	})
	studioNC := kongproto.DefaultNodeConfig(kongproto.ServerSettings{})
	studioNC.Translation.BaseURL = "http://127.0.0.1:3425/v1"
	studioNC.Translation.AllowMeshBorrow = false

	fg.HandleNode("mac-studio", "config.node.get", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return studioNC, nil
	})
	fg.HandleNode("mac-studio", "config.node.set", func(_ context.Context, nodeID string, params json.RawMessage) (any, error) {
		var in kongproto.NodeConfigSetInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		mu.Lock()
		studioNC = in.Config
		savedNodeID = nodeID
		savedBorrow = in.Config.Translation.AllowMeshBorrow
		savedNodeCalls++
		mu.Unlock()
		return in.Config, nil
	})
	a.setTestGateway(fg)
	a.gwMgr().StoreNodeConfig("mac-studio", studioNC)

	// 1. Personal settings page ("general"): no mesh-synced banner and no offline device warning.
	a.settings.Navigate(settingsui.CategoryIndex("general"))
	tt := testpreview.NewTester(t, a.settingsView, 920, 680)
	tt.Frame()
	if tt.HasText("Synced across all devices in your mesh") {
		t.Fatalf("did not expect mesh-synced scope hint banner on personal settings page, got %v", tt.Texts())
	}
	saveSettingsRedesignPNG(t, tt.Image(), "group6-personal-mesh-synced.png")

	// 2. Node-scoped Translation backend page targeting remote "mac-studio":
	//    shows node backend heading, Base URL, API Key, Allow Mesh Borrowing switch, and sends config.node.set to mac-studio.
	a.settingsCtrl().SelectSettingsTargetDevice("mac-studio")
	a.settings.Navigate(settingsui.CategoryIndex("tools"))
	a.settings.NavigateSubpage("plugin_translation")
	tt.Frame()
	for _, want := range []string{
		"Mac Studio Translation Backend",
		"Allow Mesh Borrowing",
		"Test Connection",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing translation node backend label %q in %v", want, tt.Texts())
		}
	}
	if err := tt.Click("Allow Mesh Borrowing"); err != nil {
		t.Fatalf("click Allow Mesh Borrowing switch: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := savedNodeCalls
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	gotNode, gotBorrow, gotCalls := savedNodeID, savedBorrow, savedNodeCalls
	mu.Unlock()
	if gotCalls == 0 || gotNode != "mac-studio" || !gotBorrow {
		t.Fatalf("expected config.node.set(mac-studio, allow_mesh_borrow=true), got calls=%d node=%q borrow=%v", gotCalls, gotNode, gotBorrow)
	}
	tt.Frame()
	saveSettingsRedesignPNG(t, tt.Image(), "group6-translation-node-borrow.png")

	// 3. Mobile Active Ingress Gateway status strip & explicit switcher popover (no Auto racing).
	mobileDesktop := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &mobileDesktop
	a.gwMgr().ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{
		{ID: "mac-studio", HostID: "mac-studio", Label: "Mac Studio", Online: true, IsIngress: true, ActiveRoute: "lan", RTTMs: 12, Endpoints: []string{"https://192.168.1.50:8421"}},
		{ID: "host:mac-a", HostID: "mac-a", Label: "Mac A", Online: true, ActiveRoute: "lan", Endpoints: []string{"https://192.168.1.51:8421"}},
	})
	a.gw.Mu.Lock()
	a.gw.ActiveGatewayID = "mac-studio"
	a.gw.ActiveGatewayLabel = "Mac Studio"
	a.gw.ActiveGatewayRoute = "lan"
	a.gw.ActiveGatewayRTTMs = 12
	a.gw.Mu.Unlock()

	a.settingsCtrl().SelectSettingsTargetDevice(localServerID)
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	a.settings.NavigateSubpage("")
	mobileView := func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		_, _, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		ui.Column(c).FillWidth().Padding(16).Children(func() {
			a.subsystems.devices.RenderDevicesSettings(c, p, card)
		})
	}
	mtt := testpreview.NewTester(t, mobileView, 420, 1200)
	mtt.Frame()
	for _, want := range []string{"Active Ingress Gateway", "Mac Studio", "LAN · 12 ms", "Switch"} {
		if !mtt.HasText(want) {
			t.Fatalf("missing ingress gateway strip text %q in %v", want, mtt.Texts())
		}
	}
	if err := mtt.Click("Switch"); err != nil {
		t.Fatalf("click Switch gateway button: %v", err)
	}
	mtt.Frame()
	if !mtt.HasText("Mac A") {
		t.Fatalf("expected switcher popover to list explicit server %q, got %v", "Mac A", mtt.Texts())
	}
	saveSettingsRedesignPNG(t, mtt.Image(), "group6-ingress-gateway-strip.png")
}
