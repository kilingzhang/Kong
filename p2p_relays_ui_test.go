package main

import (
	"context"
	"encoding/json"
	settingsui "kong/internal/ui/settings"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/applecloud"
	"kong/internal/kongproto"
	"kong/internal/testpreview"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
)

func TestPersonalIrohRelaysLifecycle(t *testing.T) {
	prefPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefPath)
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.server.PrefsSync.DraftReady = true
	a.server.PrefsSync.Draft = kongproto.ServerSettings{LANEnabled: true, P2PEnabled: true}

	// Add two named personal relays via editor workflow.
	a.subsystems.devices.OpenAddPersonalIrohRelay()
	a.subsystems.devices.P2PDiag.P2PRelayDraftName = "示例中继 · 甲地"
	a.subsystems.devices.P2PDiag.P2PRelayDraftURL = "https://203.0.113.10:7842/"
	a.subsystems.devices.SavePersonalIrohRelayDraft()
	if a.subsystems.devices.P2PDiag.P2PRelayEditorOpen {
		t.Fatalf("expected editor closed after valid save, err=%q", a.subsystems.devices.P2PDiag.P2PRelayDraftErr)
	}

	a.subsystems.devices.OpenAddPersonalIrohRelay()
	a.subsystems.devices.P2PDiag.P2PRelayDraftName = "示例中继 · 乙地"
	a.subsystems.devices.P2PDiag.P2PRelayDraftURL = "https://198.51.100.20:7842/"
	a.subsystems.devices.SavePersonalIrohRelayDraft()

	if len(a.prefs.Network.IrohRelays) != 2 {
		t.Fatalf("expected 2 personal relays, got %+v", a.prefs.Network.IrohRelays)
	}
	if want := "https://203.0.113.10:7842/, https://198.51.100.20:7842/"; a.server.PrefsSync.Draft.IrohRelayURL != want {
		t.Fatalf("draft.IrohRelayURL = %q, want %q", a.server.PrefsSync.Draft.IrohRelayURL, want)
	}

	// Disable one relay without deleting it.
	szID := a.prefs.Network.IrohRelays[0].ID
	a.subsystems.devices.TogglePersonalIrohRelay(szID, false)
	if a.server.PrefsSync.Draft.IrohRelayURL != "https://198.51.100.20:7842/" {
		t.Fatalf("expected only enabled relay in CSV, got %q", a.server.PrefsSync.Draft.IrohRelayURL)
	}
	if a.subsystems.devices.FormatIrohRelayDisplay("https://198.51.100.20:7842/") != "示例中继 · 乙地" {
		t.Fatalf("alias formatting failed: %q", a.subsystems.devices.FormatIrohRelayDisplay("https://198.51.100.20:7842/"))
	}
}

func TestPersonalIrohRelaysSettingsAndDiagnosticsUI(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.Connected = true
	a.server.PrefsSync.DraftReady = true
	cm := a.cloudMesh()
	cm.Mu.Lock()
	cm.Status = applecloud.AccountStatus{State: "available"}
	cm.Mu.Unlock()
	relays := []kongproto.CustomIrohRelay{
		{ID: "rel-sz", Name: "示例中继 · 甲地", URL: "https://203.0.113.10:7842/", Enabled: true},
		{ID: "rel-tx", Name: "示例中继 · 乙地", URL: "https://198.51.100.20:7842/", Enabled: true},
	}
	a.prefs.Network.IrohRelays = relays
	a.prefs.Network.IrohRelaysUpdatedAtUnix = 1795400000
	a.server.PrefsSync.Draft = kongproto.ServerSettings{
		LANEnabled:    true,
		P2PEnabled:    true,
		IrohRelays:    relays,
		IrohRelayURL:  "https://203.0.113.10:7842/, https://198.51.100.20:7842/",
		TailscaleMode: "off",
	}
	a.server.Status = kongproto.ServerStatus{
		HostID:    "hostid:localmac",
		HostLabel: "MacBook Pro",
		Settings:  a.server.PrefsSync.Draft,
		Network: kongproto.NetworkStatus{
			LANAddresses:       []string{"https://192.168.1.20:8421"},
			P2PEnabled:         true,
			IrohEndpointID:     strings.Repeat("ab", 32),
			IrohRelayURL:       "https://198.51.100.20:7842/",
			IrohHasPublicAddr:  true,
			IrohRelayConnected: true,
			P2PAddresses:       []string{"p2p://" + strings.Repeat("ab", 32)},
		},
	}
	a.subsystems.devices.P2PDiag.P2PProbe = p2p.ProbeResult{
		IrohEndpointID: strings.Repeat("ab", 32),
		IrohRelayURL:   "https://198.51.100.20:7842/",
		RelayConnected: true,
		HasPublicAddr:  true,
		HolePunchReady: true,
		PublicAddrs:    []string{"203.0.113.30:12479"},
		RelayProbes: []p2p.RelayProbeResult{
			{URL: "https://203.0.113.10:7842/", Reachable: true, RTTMs: 52, ResolvedIP: "203.0.113.10"},
			{URL: "https://198.51.100.20:7842/", Reachable: true, RTTMs: 43, ResolvedIP: "198.51.100.20"},
			{URL: "https://aps1-1.relay.n0.iroh.link/", Reachable: true, RTTMs: 185, ResolvedIP: "15.235.209.167"},
		},
	}

	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	a.settings.NavigateSubpage("network_advanced")
	tt := testpreview.NewTester(t, a.settingsView, 920, 1700)
	for _, want := range []string{
		"Iroh 已就绪 · 示例中继 · 乙地",
		"示例中继 · 甲地",
		"示例中继 · 乙地",
		"https://203.0.113.10:7842/",
		"https://198.51.100.20:7842/",
		"43 ms",
		"52 ms",
		"当前",
		"与全球默认中继合并",
		"通过 iCloud 在你的设备间私有同步",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing Settings personal relay text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "personal-relays-settings-zh.png")

	// Open diagnostics modal + toggle inline Manage Relays editor.
	a.subsystems.devices.P2PDiag.P2PDiagOpen = true
	a.subsystems.devices.P2PDiag.P2PDiagManageRelays = true
	a.subsystems.devices.OpenAddPersonalIrohRelay()
	a.subsystems.devices.P2PDiag.P2PRelayTestResult = &p2p.RelayProbeResult{
		URL:       "https://198.51.100.20:7842/",
		Reachable: true,
		RTTMs:     43,
	}
	tt.Frame()
	for _, want := range []string{
		"管理中继",
		"自建",
		"连接正常 · 43 ms",
		"测试连接",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing Diagnostics personal relay text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "personal-relays-diag-zh.png")

	// Verify English live switching.
	a.prefs.Interface.Language = "en"
	tt.Frame()
	for _, want := range []string{
		"Manage Relays",
		"Personal",
		"Reachable · 43 ms",
		"Merge with Default Global Relays",
		"Synced privately across your devices via iCloud",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing English personal relay text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "personal-relays-diag-en.png")
}

func TestMobileReceivesAndSyncsPersonalIrohRelaysViaMeshProfile(t *testing.T) {
	a := newApp()
	a.persistSettings = true
	mobile := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &mobile
	gw := newFakeGateway("host:mac-dev")
	var pushedRelays []kongproto.CustomIrohRelay
	gw.Handle("config.mesh.set", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in kongproto.MeshProfileSetInput
		_ = json.Unmarshal(params, &in)
		pushedRelays = append([]kongproto.CustomIrohRelay(nil), in.Profile.Network.IrohRelays...)
		in.Profile.Revision++
		return in.Profile, nil
	})
	a.setTestGateway(gw)

	// 1. Mobile receives MeshProfile pushed by ingress gateway -> personalIrohRelaysSnapshot returns synced relays.
	mp := kongproto.DefaultMeshProfile()
	mp.Revision = 3
	mp.Network = kongproto.MeshNetworkConfig{
		IrohRelays: []kongproto.CustomIrohRelay{
			{ID: "r-sz", Name: "示例中继 · 甲地", URL: "https://203.0.113.10:7842/", Enabled: true},
			{ID: "r-gz", Name: "示例中继 · 乙地", URL: "https://198.51.100.20:7842/", Enabled: true},
		},
		IrohRelaysUpdatedAtUnix: 1795552488,
	}
	a.applyServerMeshProfileLive(mp)

	got, disableDef := a.subsystems.devices.PersonalIrohRelaysSnapshot()
	if disableDef || len(got) != 2 || got[0].Name != "示例中继 · 甲地" || got[1].Name != "示例中继 · 乙地" {
		t.Fatalf("expected mobile to see 2 synced relays from MeshProfile, got relays=%+v disableDef=%v", got, disableDef)
	}

	// 2. Mobile edits relay list -> pushes updated Network.IrohRelays back to ingress gateway via config.mesh.set.
	if err := a.subsystems.devices.CommitPersonalIrohRelays(got[:1], true); err != nil {
		t.Fatalf("CommitPersonalIrohRelays: %v", err)
	}
	if len(pushedRelays) != 1 || pushedRelays[0].Name != "示例中继 · 甲地" {
		t.Fatalf("expected mobile edit to push 1 relay via config.mesh.set, got %+v", pushedRelays)
	}
}
