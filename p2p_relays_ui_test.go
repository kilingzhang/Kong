package main

import (
	"context"
	"encoding/json"
	"iter"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/applecloud"
	"kong/internal/kongd"
	"kong/internal/kongd/p2p"
	"kong/internal/testpreview"
)

type fakePersonalRelaysCloudBackend struct {
	storedJSON string
	putCount   int
}

func (f *fakePersonalRelaysCloudBackend) Status(context.Context) (applecloud.AccountStatus, error) {
	return applecloud.AccountStatus{State: "available", AccountScope: "scope-test"}, nil
}
func (f *fakePersonalRelaysCloudBackend) FetchPeerHosts(context.Context, string, []string) ([]applecloud.CloudPeerHost, error) {
	return nil, nil
}
func (f *fakePersonalRelaysCloudBackend) RequestPeerCredential(context.Context, string, string, string, string) error {
	return nil
}
func (f *fakePersonalRelaysCloudBackend) RevokePeerCredentialRequest(context.Context, string, string) error {
	return nil
}
func (f *fakePersonalRelaysCloudBackend) WatchNetwork(context.Context) iter.Seq2[string, error] {
	return func(func(string, error) bool) {}
}
func (f *fakePersonalRelaysCloudBackend) PutPersonalRelaysJSON(_ context.Context, payloadJSON string) error {
	f.storedJSON = payloadJSON
	f.putCount++
	return nil
}
func (f *fakePersonalRelaysCloudBackend) FetchPersonalRelaysJSON(context.Context) (string, error) {
	return f.storedJSON, nil
}

func TestPersonalIrohRelaysLifecycleAndICloudSync(t *testing.T) {
	prefPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefPath)
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.server.draftReady = true
	a.server.draft = kongd.ServerSettings{LANEnabled: true, P2PEnabled: true}

	// Add two named personal relays via editor workflow.
	a.openAddPersonalIrohRelay()
	a.server.p2pRelayDraftName = "示例中继 · 甲地"
	a.server.p2pRelayDraftURL = "https://203.0.113.10:7842/"
	a.savePersonalIrohRelayDraft()
	if a.server.p2pRelayEditorOpen {
		t.Fatalf("expected editor closed after valid save, err=%q", a.server.p2pRelayDraftErr)
	}

	a.openAddPersonalIrohRelay()
	a.server.p2pRelayDraftName = "示例中继 · 乙地"
	a.server.p2pRelayDraftURL = "https://198.51.100.20:7842/"
	a.savePersonalIrohRelayDraft()

	if len(a.prefs.Network.IrohRelays) != 2 {
		t.Fatalf("expected 2 personal relays, got %+v", a.prefs.Network.IrohRelays)
	}
	if want := "https://203.0.113.10:7842/, https://198.51.100.20:7842/"; a.server.draft.IrohRelayURL != want {
		t.Fatalf("draft.IrohRelayURL = %q, want %q", a.server.draft.IrohRelayURL, want)
	}

	// Disable one relay without deleting it.
	szID := a.prefs.Network.IrohRelays[0].ID
	a.togglePersonalIrohRelay(szID, false)
	if a.server.draft.IrohRelayURL != "https://198.51.100.20:7842/" {
		t.Fatalf("expected only enabled relay in CSV, got %q", a.server.draft.IrohRelayURL)
	}

	// Sync up to fake private iCloud store.
	cloud := &fakePersonalRelaysCloudBackend{}
	a.syncPersonalIrohRelaysWithCloud(context.Background(), cloud)
	if cloud.putCount != 1 || cloud.storedJSON == "" {
		t.Fatalf("expected local relays pushed to private iCloud store, putCount=%d", cloud.putCount)
	}

	// Simulate a second device (e.g. iPhone or 117) pulling the private relay list from iCloud.
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "device2-prefs.json"))
	b := newApp()
	b.server.draftReady = true
	b.syncPersonalIrohRelaysWithCloud(context.Background(), cloud)
	if len(b.prefs.Network.IrohRelays) != 2 {
		t.Fatalf("device B expected 2 synced relays from iCloud, got %+v", b.prefs.Network.IrohRelays)
	}
	if b.prefs.Network.IrohRelays[0].Name != "示例中继 · 甲地" || b.prefs.Network.IrohRelays[0].Enabled {
		t.Fatalf("device B did not preserve name/enabled state: %+v", b.prefs.Network.IrohRelays[0])
	}
	if b.formatIrohRelayDisplay("https://198.51.100.20:7842/") != "示例中继 · 乙地" {
		t.Fatalf("device B alias formatting failed: %q", b.formatIrohRelayDisplay("https://198.51.100.20:7842/"))
	}

	// Simulate a newer edit on cloud overriding device B.
	newerPayload, _ := json.Marshal(cloudPersonalRelaysPayload{
		SchemaVersion:        1,
		UpdatedAtUnix:        b.prefs.Network.IrohRelaysUpdatedAtUnix + 100,
		DisableDefaultRelays: true,
		Relays: []kongd.CustomIrohRelay{
			{ID: "rel-tx", Name: "示例中继 · 乙地", URL: "https://198.51.100.20:7842/", Enabled: true},
		},
	})
	cloud.storedJSON = string(newerPayload)
	b.syncPersonalIrohRelaysWithCloud(context.Background(), cloud)
	if len(b.prefs.Network.IrohRelays) != 1 || !b.prefs.Network.IrohDisableDefaultRelays {
		t.Fatalf("device B did not adopt newer cloud snapshot: relays=%+v disableDef=%t", b.prefs.Network.IrohRelays, b.prefs.Network.IrohDisableDefaultRelays)
	}
}

func TestPersonalIrohRelaysSettingsAndDiagnosticsUI(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.server.connected = true
	a.server.draftReady = true
	a.server.advancedOpen = true
	a.cloudMesh.status = applecloud.AccountStatus{State: "available"}
	relays := []kongd.CustomIrohRelay{
		{ID: "rel-sz", Name: "示例中继 · 甲地", URL: "https://203.0.113.10:7842/", Enabled: true},
		{ID: "rel-tx", Name: "示例中继 · 乙地", URL: "https://198.51.100.20:7842/", Enabled: true},
	}
	a.prefs.Network.IrohRelays = relays
	a.prefs.Network.IrohRelaysUpdatedAtUnix = 1795400000
	a.server.draft = kongd.ServerSettings{
		LANEnabled:    true,
		P2PEnabled:    true,
		IrohRelays:    relays,
		IrohRelayURL:  "https://203.0.113.10:7842/, https://198.51.100.20:7842/",
		TailscaleMode: "off",
	}
	a.server.status = kongd.ServerStatus{
		HostID:    "hostid:localmac",
		HostLabel: "MacBook Pro",
		Settings:  a.server.draft,
		Network: kongd.NetworkStatus{
			LANAddresses:       []string{"https://192.168.1.20:8421"},
			P2PEnabled:         true,
			IrohEndpointID:     strings.Repeat("ab", 32),
			IrohRelayURL:       "https://198.51.100.20:7842/",
			IrohHasPublicAddr:  true,
			IrohRelayConnected: true,
			P2PAddresses:       []string{"p2p://" + strings.Repeat("ab", 32)},
		},
	}
	a.server.p2pProbe = p2p.ProbeResult{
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

	tt := testpreview.NewTester(t, a.settingsView, 920, 1520)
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
	a.server.p2pDiagOpen = true
	a.server.p2pDiagManageRelays = true
	a.openAddPersonalIrohRelay()
	a.server.p2pRelayTestResult = &p2p.RelayProbeResult{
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
