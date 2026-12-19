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

func TestBootstrapStoreLegacyMigrationKeepsNoToken(t *testing.T) {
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
	if strings.Contains(string(raw), "secret-bearer-token-123") || len(secrets.data) != 0 {
		t.Fatalf("a bearer token was kept: %s, keychain %v", string(raw), secrets.data)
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
	if len(list) != 1 || list[0].Source != "join" ||
		len(list[0].Endpoints) != 1 || list[0].Endpoints[0] != "p2p://"+strings.Repeat("9a", 32) {
		t.Fatalf("unexpected reloaded gateways (a host without a device key cannot be reached): %+v", list)
	}
	if _, err := os.Stat(filepath.Join(dir, "icloud-registry.json")); !os.IsNotExist(err) {
		t.Fatalf("expected legacy icloud-registry.json to be removed, stat err=%v", err)
	}
}

// The phone goes through the pinned computer, else the one it went
// through last (or was just sent to), else the one it last had a session
// with (docs/specs/devices.md 3.10). Resolving never moves it on its own.
func TestResolveBootstrapGatewayPinnedThenSelectedThenLastUsed(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName)
	store := gateway.NewBootstrapGatewayStore(path, &memBootstrapSecrets{})
	_ = store.Put(gateway.BootstrapGateway{ID: "gw-a", Label: "Mac A", Endpoints: []string{testDeviceEP("a1")}, LastConnected: 100})
	_ = store.Put(gateway.BootstrapGateway{ID: "gw-b", Label: "Mac B", Endpoints: []string{testDeviceEP("b2")}, LastConnected: 300})
	_ = store.Put(gateway.BootstrapGateway{ID: "gw-c", Label: "Mac C", Endpoints: []string{testDeviceEP("c3")}, LastConnected: 200})
	_ = store.SetSelectedGatewayID("")

	if sel, ok := gateway.ResolveSelectedBootstrapGateway(ctx, store, nil); !ok || sel.ID != "gw-b" {
		t.Fatalf("with nothing selected, want the last used gw-b, got %+v", sel)
	}
	if got := store.SelectedGatewayID(); got != "gw-b" {
		t.Fatalf("the pick was not kept: selected %q", got)
	}
	_ = store.SetSelectedGatewayID("gw-a")
	for i := 0; i < 3; i++ {
		if sel, ok := gateway.ResolveSelectedBootstrapGateway(ctx, store, nil); !ok || sel.ID != "gw-a" {
			t.Fatalf("selection moved off gw-a: %+v", sel)
		}
	}

	_ = store.SetPinnedGatewayID("gw-c")
	if sel, ok := gateway.ResolveSelectedBootstrapGateway(ctx, store, nil); !ok || sel.ID != "gw-c" {
		t.Fatalf("want the pinned gw-c, got %+v", sel)
	}
	if got := store.SelectedGatewayID(); got != "gw-c" {
		t.Fatalf("the pinned computer is not the selected one: %q", got)
	}

	reloaded := gateway.NewBootstrapGatewayStore(path, &memBootstrapSecrets{})
	if err := reloaded.Load(); err != nil {
		t.Fatal(err)
	}
	if got := reloaded.PinnedGatewayID(); got != "gw-c" {
		t.Fatalf("pin did not survive a restart: %q", got)
	}

	_ = reloaded.Remove("gw-c")
	if got := reloaded.PinnedGatewayID(); got != "" {
		t.Fatalf("a removed computer stayed pinned: %q", got)
	}
	if sel, ok := gateway.ResolveSelectedBootstrapGateway(ctx, reloaded, nil); !ok || sel.ID == "gw-c" {
		t.Fatalf("resolved a removed computer: %+v", sel)
	}
}

func testDeviceEP(seed string) string {
	return kongproto.FormatIrohP2PEndpoint(strings.Repeat(seed, 32))
}

// A store written before gateways were reached by device key alone moves
// each gateway to its device endpoint and deletes its Kong relay secret and
// its bearer token.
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
	if len(list) != 1 || len(list[0].Endpoints) != 1 || list[0].Endpoints[0] != kongproto.FormatIrohP2PEndpoint(key) {
		t.Fatalf("migrated gateways = %+v", list)
	}
	if len(secrets.data) != 0 {
		t.Fatalf("secrets survived the migration: %v", secrets.data)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), `"version": 4`) {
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
		LastConnected: 1_700_000_123_000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetSelectedGatewayID("hostid:studio"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetPinnedGatewayID("paired:studio"); err != nil {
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
	if got := store.PinnedGatewayID(); got != "icloud:hostid:studio" {
		t.Fatalf("PinnedGatewayID = %q, want it to follow the computer to icloud:hostid:studio", got)
	}
	list := store.List()
	if len(list) != 1 {
		t.Fatalf("expected 1 merged entry, got %d", len(list))
	}
	got := list[0]
	if got.Label != "Mac Studio" || got.LastConnected != 1_700_000_123_000 {
		t.Fatalf("Put clobbered existing metadata: %+v", got)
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
	})
	_ = store.Put(gateway.BootstrapGateway{
		ID:        "icloud:hostid:stale",
		HostID:    "hostid:stale",
		Label:     "Removed Mac",
		Endpoints: []string{testDeviceEP("b2")},
		Source:    "icloud",
	})
	_ = store.Put(gateway.BootstrapGateway{
		ID:        "paired:hostid:manual",
		HostID:    "hostid:manual",
		Label:     "Paired Mac",
		Endpoints: []string{testDeviceEP("c3")},
		Source:    "join",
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
		t.Fatalf("expected live iCloud + code gateways kept (2 total), got %+v", store.List())
	}
}

// Phones and tablets of the account publish their cards to the zone so the
// computers add them; they are not gateways.
func TestResolveSelectedBootstrapGatewaySkipsPhonesInTheZone(t *testing.T) {
	store := gateway.NewBootstrapGatewayStore(filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName), &memBootstrapSecrets{})
	phone, err := json.Marshal(kongproto.NodeCard{
		Version:  1,
		HostID:   "hostid:phone",
		Label:    "iPhone",
		Platform: "ios",
		Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: strings.Repeat("d4", 32)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if sel, ok := gateway.ResolveSelectedBootstrapGateway(context.Background(), store, func(context.Context) []applecloud.CloudNodeEntry {
		return []applecloud.CloudNodeEntry{{HostID: "hostid:phone", NodeCardJSON: string(phone)}}
	}); ok || len(store.List()) != 0 {
		t.Fatalf("a phone became a gateway: %+v, %+v", sel, store.List())
	}
}
