package gateway_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/applecloud"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
)

type memBootstrapSecrets struct {
	data map[string][]byte
}

func (m *memBootstrapSecrets) Get(account string) ([]byte, error) {
	if v, ok := m.data[account]; ok {
		return append([]byte(nil), v...), nil
	}
	return nil, os.ErrNotExist
}

func (m *memBootstrapSecrets) Set(account string, value []byte) error {
	if m.data == nil {
		m.data = make(map[string][]byte)
	}
	m.data[account] = append([]byte(nil), value...)
	return nil
}

func (m *memBootstrapSecrets) Delete(account string) error {
	delete(m.data, account)
	return nil
}

func TestBootstrapStoreKeychainSeparationAndLegacyMigration(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hosts.json"), []byte(`{
		"hosts": [{
			"id": "host:home-mac",
			"host_id": "hostid:home",
			"label": "Home Mac",
			"endpoints": ["https://192.168.1.10:8421", "p2p://`+strings.Repeat("9a", 32)+`"],
			"iroh_direct_addrs": ["192.168.1.10:49152"],
			"token": "secret-bearer-token-123"
		}, {
			"id": "host:keyless",
			"host_id": "hostid:keyless",
			"label": "Old Mac",
			"endpoints": ["https://192.168.1.11:8421"],
			"token": "keyless-token"
		}]
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "preferences.json"), []byte(`{"interface":{"onboardingCompleted":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "composer_drafts.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "icloud-registry.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}

	secrets := &memBootstrapSecrets{}
	storePath := filepath.Join(dir, gateway.BootstrapGatewaysFileName)
	store := gateway.NewBootstrapGatewayStore(storePath, secrets)
	n, err := gateway.MigrateLegacyMobileFiles(dir, store)
	if err != nil || n != 1 {
		t.Fatalf("MigrateLegacyMobileFiles: n=%d err=%v", n, err)
	}
	raw, err := os.ReadFile(storePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret-bearer-token-123") {
		t.Fatalf("bearer token leaked into bootstrap_gateways.json: %s", string(raw))
	}

	store2 := gateway.NewBootstrapGatewayStore(storePath, secrets)
	if err := store2.Load(); err != nil {
		t.Fatal(err)
	}
	if !store2.OnboardingDismissed() {
		t.Fatalf("expected onboarding_dismissed=true after legacy migration")
	}
	if store2.SelectedGatewayID() != "host:home-mac" {
		t.Fatalf("expected sole gateway pinned as selected_gateway_id, got %q", store2.SelectedGatewayID())
	}
	list := store2.List()
	if len(list) != 1 || list[0].Token != "secret-bearer-token-123" ||
		len(list[0].Endpoints) != 1 || list[0].Endpoints[0] != "p2p://"+strings.Repeat("9a", 32) {
		t.Fatalf("unexpected reloaded gateways (a host without a device key cannot be reached): %+v", list)
	}
	if _, err := os.Stat(filepath.Join(dir, "icloud-registry.json")); !os.IsNotExist(err) {
		t.Fatalf("expected legacy icloud-registry.json to be removed, stat err=%v", err)
	}
}

func TestMobileIngressFixedSelectionNeverAutoJumpsToAnotherHost(t *testing.T) {
	ctx := context.Background()
	store := gateway.NewBootstrapGatewayStore(filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName), &memBootstrapSecrets{})
	_ = store.Put(gateway.BootstrapGateway{ID: "gw-a", Label: "Selected Mac A", Endpoints: []string{testDeviceEP("a1")}, Token: "tok-a"})
	_ = store.Put(gateway.BootstrapGateway{ID: "gw-b", Label: "Other Mac B", Endpoints: []string{testDeviceEP("b2")}, Token: "tok-b"})
	_ = store.SetSelectedGatewayID("gw-a")

	for i := 0; i < 3; i++ {
		sel, ok := gateway.ResolveSelectedBootstrapGateway(ctx, store, nil)
		if !ok || sel.ID != "gw-a" {
			t.Fatalf("selection moved off gw-a: %+v", sel)
		}
	}
	_ = store.SetSelectedGatewayID("gw-b")
	if sel, ok := gateway.ResolveSelectedBootstrapGateway(ctx, store, nil); !ok || sel.ID != "gw-b" {
		t.Fatalf("expected user-selected gw-b, got %+v", sel)
	}
}

func testDeviceEP(seed string) string {
	return kongproto.FormatIrohP2PEndpoint(strings.Repeat(seed, 32))
}

// A store written before gateways were reached by device key moves each
// gateway to its device endpoint and deletes its Kong relay secret.
func TestBootstrapStoreMigratesToDeviceEndpoints(t *testing.T) {
	key := strings.Repeat("c3", 32)
	path := filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName)
	if err := os.WriteFile(path, []byte(`{
		"version": 2,
		"selected_gateway_id": "gw-a",
		"gateways": [{
			"id": "gw-a",
			"host_id": "hostid:a",
			"label": "Mac A",
			"endpoints": ["https://192.168.1.10:8421", "relay://a"],
			"card": {"version": 1, "host_id": "hostid:a", "channels": {"p2p": {"endpoint_id": "`+key+`"}}}
		}]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	secrets := &memBootstrapSecrets{}
	_ = secrets.Set("gw-a", []byte("tok-a"))
	_ = secrets.Set("gw-a:relay", []byte("kong-relay://secret@relay.example"))

	store := gateway.NewBootstrapGatewayStore(path, secrets)
	if err := store.Load(); err != nil {
		t.Fatal(err)
	}
	list := store.List()
	if len(list) != 1 || len(list[0].Endpoints) != 1 || list[0].Endpoints[0] != kongproto.FormatIrohP2PEndpoint(key) || list[0].Token != "tok-a" {
		t.Fatalf("migrated gateways = %+v", list)
	}
	if _, err := secrets.Get("gw-a:relay"); err == nil {
		t.Fatal("the Kong relay secret survived the migration")
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), `"version": 3`) && !strings.Contains(string(raw), `"version":3`) {
		t.Fatalf("migrated store was not saved at the new version: %s (%v)", raw, err)
	}
}

func TestBootstrapStorePutPreservesMetadataAndCanonicalizesHostIDSelection(t *testing.T) {
	secrets := &memBootstrapSecrets{}
	storePath := filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName)
	store := gateway.NewBootstrapGatewayStore(storePath, secrets)

	if err := store.Put(gateway.BootstrapGateway{
		ID:            "paired:studio",
		HostID:        "hostid:studio",
		Label:         "Mac Studio",
		Endpoints:     []string{testDeviceEP("d4")},
		Preferred:     true,
		LastConnected: 1_700_000_123_000,
		Token:         "tok-1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetSelectedGatewayID("hostid:studio"); err != nil {
		t.Fatal(err)
	}

	// Simulate an iCloud refresh with an updated ID for the same HostID and empty label/flags/lastConnected.
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "icloud:hostid:studio",
		HostID:    "hostid:studio",
		Endpoints: []string{testDeviceEP("d4")},
		Source:    "icloud",
	}); err != nil {
		t.Fatal(err)
	}
	if got := store.SelectedGatewayID(); got != "icloud:hostid:studio" {
		t.Fatalf("SelectedGatewayID = %q, want canonical icloud:hostid:studio", got)
	}
	list := store.List()
	if len(list) != 1 {
		t.Fatalf("expected 1 merged entry, got %d", len(list))
	}
	got := list[0]
	if got.Label != "Mac Studio" || !got.Preferred || got.LastConnected != 1_700_000_123_000 {
		t.Fatalf("Put clobbered existing metadata: %+v", got)
	}
	if got.Token != "tok-1" {
		t.Fatalf("Put lost the token across ID change: %q", got.Token)
	}
	if rawTok, err := secrets.Get("icloud:hostid:studio"); err != nil || string(rawTok) != "tok-1" {
		t.Fatalf("expected the token moved to the new ID, got %q err=%v", string(rawTok), err)
	}
}

func TestBootstrapStoreBackgroundKeepAlivePersistence(t *testing.T) {
	secrets := &memBootstrapSecrets{}
	storePath := filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName)
	store := gateway.NewBootstrapGatewayStore(storePath, secrets)
	if !store.BackgroundKeepAlive() {
		t.Fatal("expected BackgroundKeepAlive to default to true")
	}
	if err := store.SetBackgroundKeepAlive(false); err != nil {
		t.Fatalf("SetBackgroundKeepAlive(false): %v", err)
	}
	reloaded := gateway.NewBootstrapGatewayStore(storePath, secrets)
	if err := reloaded.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if reloaded.BackgroundKeepAlive() {
		t.Fatal("expected reloaded BackgroundKeepAlive=false after persistence")
	}
	if err := reloaded.SetBackgroundKeepAlive(true); err != nil {
		t.Fatalf("SetBackgroundKeepAlive(true): %v", err)
	}
	reloaded2 := gateway.NewBootstrapGatewayStore(storePath, secrets)
	if err := reloaded2.Load(); err != nil {
		t.Fatalf("Load 2: %v", err)
	}
	if !reloaded2.BackgroundKeepAlive() {
		t.Fatal("expected reloaded2 BackgroundKeepAlive=true after persistence")
	}
}

func TestBootstrapStoreICloudPutPreservesCustomLabelAndSettings(t *testing.T) {
	store := gateway.NewBootstrapGatewayStore(
		filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName), &memBootstrapSecrets{})

	initialCard := &kongproto.NodeCard{
		HostID: "hostid:mac-1",
		Label:  "Mac-mini",
	}
	if err := store.Put(gateway.BootstrapGateway{
		ID:                "icloud:hostid:mac-1",
		HostID:            "hostid:mac-1",
		Label:             "My Custom Mac",
		Endpoints:         []string{testDeviceEP("e5")},
		Source:            "icloud",
		Card:              initialCard,
		RemoteDesktopMode: kongproto.RemoteDesktopModeAppleShare,
		AppleShareAddr:    "10.0.0.10:5900",
		AppleShareUser:    "dev",
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate an iCloud refresh supplying the remote NodeCard label.
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "icloud:hostid:mac-1",
		HostID:    "hostid:mac-1",
		Label:     "Mac-mini-Renamed",
		Endpoints: []string{testDeviceEP("e5")},
		Source:    "icloud",
		Card:      &kongproto.NodeCard{HostID: "hostid:mac-1", Label: "Mac-mini-Renamed"},
	}); err != nil {
		t.Fatal(err)
	}

	// Also seed an uncustomized iCloud gateway matching its card label.
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "icloud:hostid:mac-2",
		HostID:    "hostid:mac-2",
		Label:     "Studio Old",
		Endpoints: []string{testDeviceEP("f6")},
		Source:    "icloud",
		Card:      &kongproto.NodeCard{HostID: "hostid:mac-2", Label: "Studio Old"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "icloud:hostid:mac-2",
		HostID:    "hostid:mac-2",
		Label:     "Studio New",
		Endpoints: []string{testDeviceEP("f6")},
		Source:    "icloud",
		Card:      &kongproto.NodeCard{HostID: "hostid:mac-2", Label: "Studio New"},
	}); err != nil {
		t.Fatal(err)
	}

	list := store.List()
	if len(list) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(list))
	}
	var got1, got2 gateway.BootstrapGateway
	for _, g := range list {
		if g.HostID == "hostid:mac-1" {
			got1 = g
		} else if g.HostID == "hostid:mac-2" {
			got2 = g
		}
	}
	if got1.Label != "My Custom Mac" {
		t.Fatalf("iCloud refresh overwrote custom label: got %q", got1.Label)
	}
	if got1.RemoteDesktopMode != kongproto.RemoteDesktopModeAppleShare || got1.AppleShareAddr != "10.0.0.10:5900" || got1.AppleShareUser != "dev" {
		t.Fatalf("iCloud refresh reset Apple Share settings: %+v", got1)
	}
	if got2.Label != "Studio New" {
		t.Fatalf("expected uncustomized iCloud label to follow remote rename to Studio New, got %q", got2.Label)
	}
}

func TestResolveSelectedBootstrapGatewayPrunesStaleICloudOnLiveSnapshotOnly(t *testing.T) {
	ctx := context.Background()
	secrets := &memBootstrapSecrets{}
	storePath := filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName)
	store := gateway.NewBootstrapGatewayStore(storePath, secrets)

	_ = store.Put(gateway.BootstrapGateway{
		ID:        "icloud:hostid:keep",
		HostID:    "hostid:keep",
		Label:     "Keep Mac",
		Endpoints: []string{testDeviceEP("a1")},
		Source:    "icloud",
		Token:     "tok-keep",
	})
	_ = store.Put(gateway.BootstrapGateway{
		ID:        "icloud:hostid:stale",
		HostID:    "hostid:stale",
		Label:     "Removed Mac",
		Endpoints: []string{testDeviceEP("b2")},
		Source:    "icloud",
		Token:     "tok-stale",
	})
	_ = store.Put(gateway.BootstrapGateway{
		ID:        "paired:hostid:manual",
		HostID:    "hostid:manual",
		Label:     "Paired Mac",
		Endpoints: []string{testDeviceEP("c3")},
		Source:    "paired",
		Token:     "tok-paired",
	})
	_ = store.SetSelectedGatewayID("icloud:hostid:stale")

	// Empty iCloud snapshot (e.g. offline/error) must NOT prune cached iCloud entries.
	if sel, ok := gateway.ResolveSelectedBootstrapGateway(ctx, store, func(context.Context) []applecloud.CloudNodeEntry {
		return nil
	}); !ok || sel.ID != "icloud:hostid:stale" {
		t.Fatalf("offline iCloud fetch should keep cached selection, got ok=%v sel=%+v", ok, sel)
	}
	if len(store.List()) != 3 {
		t.Fatalf("expected all 3 gateways kept on empty iCloud fetch, got %d", len(store.List()))
	}

	// Non-empty live iCloud snapshot prunes removed iCloud entries and keeps paired ones.
	cardBytes, err := json.Marshal(kongproto.NodeCard{
		Version: 1,
		HostID:  "hostid:keep",
		Label:   "Keep Mac",
		Channels: kongproto.NodeChannelManifest{
			P2P: kongproto.P2PChannelInfo{EndpointID: strings.Repeat("a1", 32)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sel, ok := gateway.ResolveSelectedBootstrapGateway(ctx, store, func(context.Context) []applecloud.CloudNodeEntry {
		return []applecloud.CloudNodeEntry{{
			HostID:       "hostid:keep",
			NodeCardJSON: string(cardBytes),
			AccessToken:  "tok-keep-fresh",
		}}
	})
	if !ok || sel.ID == "icloud:hostid:stale" {
		t.Fatalf("expected selection moved off removed iCloud gateway, got ok=%v sel=%+v", ok, sel)
	}
	for _, g := range store.List() {
		if g.ID == "icloud:hostid:stale" {
			t.Fatalf("stale iCloud gateway survived live CloudKit snapshot: %+v", store.List())
		}
	}
	if len(store.List()) != 2 {
		t.Fatalf("expected live iCloud + paired gateways kept (2 total), got %+v", store.List())
	}
	if _, err := secrets.Get("icloud:hostid:stale"); err == nil {
		t.Fatal("expected removed iCloud gateway secret to be deleted from keychain")
	}
}

func TestBootstrapStoreHostIDChangeMovesKeychainToken(t *testing.T) {
	dir := t.TempDir()
	secrets := &memBootstrapSecrets{}
	store := gateway.NewBootstrapGatewayStore(filepath.Join(dir, gateway.BootstrapGatewaysFileName), secrets)

	if err := store.Put(gateway.BootstrapGateway{
		ID:        "host:old-id",
		HostID:    "hostid:home",
		Label:     "Home Mac",
		Source:    "paired",
		Token:     "tok-old-account",
		Endpoints: []string{"https://192.168.1.10:8421"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "host:new-id",
		HostID:    "hostid:home",
		Endpoints: []string{"https://192.168.1.10:8421"},
	}); err != nil {
		t.Fatal(err)
	}

	list := store.List()
	if len(list) != 1 || list[0].ID != "host:new-id" {
		t.Fatalf("rename should replace the entry, got %+v", list)
	}
	if raw, err := secrets.Get("host:new-id"); err != nil || string(raw) != "tok-old-account" {
		t.Fatalf("token not moved to new account: raw=%q err=%v", raw, err)
	}
	if _, err := secrets.Get("host:old-id"); err == nil {
		t.Fatal("old Keychain account still exists after host ID change")
	}
	if err := store.Load(); err != nil {
		t.Fatal(err)
	}
	list = store.List()
	if len(list) != 1 || list[0].Token != "tok-old-account" {
		t.Fatalf("reloaded entry lost the token: %+v", list)
	}
}
