package cloudmesh

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/applecloud"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

type fakePeerBackend struct {
	status   applecloud.AccountStatus
	entries  []applecloud.CloudNodeEntry
	fetchErr error
	put      []applecloud.CloudNodeEntry
}

func (b *fakePeerBackend) Status(context.Context) (applecloud.AccountStatus, error) {
	return b.status, nil
}
func (b *fakePeerBackend) DeviceName(context.Context) (string, error) { return "Test Mac", nil }
func (b *fakePeerBackend) FetchNodeCards(context.Context, string, bool) ([]applecloud.CloudNodeEntry, error) {
	if b.fetchErr != nil {
		return nil, b.fetchErr
	}
	return b.entries, nil
}
func (b *fakePeerBackend) PutNodeCard(_ context.Context, entry applecloud.CloudNodeEntry) error {
	b.put = append(b.put, entry)
	return nil
}
func (b *fakePeerBackend) WatchNetwork(context.Context) iter.Seq2[string, error] {
	return func(func(string, error) bool) {}
}

type fakeCloudHost struct {
	desktopPlatform bool
	desktopBuild    bool
	store           *gateway.BootstrapGatewayStore
}

func (h *fakeCloudHost) WithE2E() bool                                  { return false }
func (h *fakeCloudHost) IsDesktopBuild() bool                           { return h.desktopBuild }
func (h *fakeCloudHost) IsDesktopPlatform() bool                        { return h.desktopPlatform }
func (h *fakeCloudHost) StateDir() string                               { return "" }
func (h *fakeCloudHost) AllowQuit() bool                                { return false }
func (h *fakeCloudHost) BootstrapStore() *gateway.BootstrapGatewayStore { return h.store }
func (h *fakeCloudHost) LocalHostNodeCard() (string, *kongproto.NodeCard) {
	return "", nil
}
func (h *fakeCloudHost) OnDidBecomeActive(func()) func()        { return func() {} }
func (h *fakeCloudHost) HasLocalControlBackend() bool           { return false }
func (h *fakeCloudHost) ActiveKongdClient() *kongrpc.Client     { return nil }
func (h *fakeCloudHost) PostUIUpdate(fn func())                 { fn() }
func (h *fakeCloudHost) OnConnectionWake(string)                {}
func (h *fakeCloudHost) NotifyNetworkPathChanged()              {}
func (h *fakeCloudHost) UpdateMobileIngressFromBootstrapStore() {}
func (h *fakeCloudHost) TriggerMobileAutoConnectIfNeeded()      {}
func (h *fakeCloudHost) InvalidateAllWindows()                  {}

var (
	testPeerKey1 = strings.Repeat("a", 64)
	testPeerKey2 = strings.Repeat("b", 64)
)

func TestFetchPeerHostsPopulatesRegistryAndStore(t *testing.T) {
	store := gateway.NewBootstrapGatewayStore(filepath.Join(t.TempDir(), "bootstrap.json"), nil)
	card := kongproto.NodeCard{
		HostID: "hostid:peer-1",
		Label:  "Work Mac",
		Channels: kongproto.NodeChannelManifest{
			P2P: kongproto.P2PChannelInfo{EndpointID: testPeerKey1},
		},
	}.Normalized()
	rawCard, _ := json.Marshal(card)

	ctrl := NewController(&fakeCloudHost{store: store})
	ctrl.Backend = &fakePeerBackend{
		status: applecloud.AccountStatus{State: "available", AccountScope: "acct-1"},
		entries: []applecloud.CloudNodeEntry{{
			HostID:       "hostid:peer-1",
			NodeCardJSON: string(rawCard),
		}},
	}

	got := ctrl.FetchPeerHosts(context.Background())
	if len(got) != 1 {
		t.Fatalf("expected 1 peer entry, got %d", len(got))
	}
	reg := ctrl.RegistrySnapshot()
	if len(reg) != 1 || reg[0].HostID != "hostid:peer-1" || len(ctrl.DiscoveredHosts()) != 1 {
		t.Fatalf("unexpected cloud registry snapshot: %+v", reg)
	}
	if list := store.List(); len(list) != 1 || list[0].ID != "icloud:hostid:peer-1" ||
		!slices.Equal(list[0].Endpoints, []string{kongproto.FormatIrohP2PEndpoint(testPeerKey1)}) {
		t.Fatalf("expected bootstrap store updated with the device key, got %+v", list)
	}
}

func TestTriggerSyncRetriesAfterFailedCycle(t *testing.T) {
	oldBackoff := syncRetryBackoff
	syncRetryBackoff = [...]time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 30 * time.Millisecond}
	defer func() { syncRetryBackoff = oldBackoff }()

	backend := &flakyPeerBackend{failures: 1}
	ctrl := NewController(&fakeCloudHost{})
	ctrl.Backend = backend
	ctrl.started = true
	t.Cleanup(ctrl.StopRuntime)

	ctrl.TriggerSync()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, _, _, lastErr := ctrl.StatusSnapshot(); lastErr == "" && backend.callCount() >= 2 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("expected a retried sync cycle to succeed, calls=%d", backend.callCount())
}

func TestTriggerSyncKeepsRetryingThroughLongCloudKitOutage(t *testing.T) {
	oldBackoff := syncRetryBackoff
	syncRetryBackoff = [...]time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 30 * time.Millisecond}
	defer func() { syncRetryBackoff = oldBackoff }()

	// A freshly installed app can see CloudKit stay unavailable for minutes while
	// cloudd initializes; the retry chain must outlast the old three attempts.
	backend := &flakyPeerBackend{failures: 6}
	ctrl := NewController(&fakeCloudHost{})
	ctrl.Backend = backend
	ctrl.started = true
	t.Cleanup(ctrl.StopRuntime)

	ctrl.TriggerSync()

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if _, _, _, lastErr := ctrl.StatusSnapshot(); lastErr == "" && backend.callCount() >= 7 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("expected the retry chain to outlast a long outage, calls=%d", backend.callCount())
}

// flakyPeerBackend fails Status a fixed number of times before reporting an available account.
type flakyPeerBackend struct {
	mu       sync.Mutex
	failures int
	calls    int
}

func (b *flakyPeerBackend) Status(context.Context) (applecloud.AccountStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	if b.failures > 0 {
		b.failures--
		return applecloud.AccountStatus{}, errors.New("cloudkit temporarily unavailable")
	}
	return applecloud.AccountStatus{State: "available", AccountScope: "acct-1"}, nil
}
func (b *flakyPeerBackend) DeviceName(context.Context) (string, error) { return "Test Phone", nil }
func (b *flakyPeerBackend) FetchNodeCards(context.Context, string, bool) ([]applecloud.CloudNodeEntry, error) {
	return nil, nil
}
func (b *flakyPeerBackend) PutNodeCard(context.Context, applecloud.CloudNodeEntry) error {
	return nil
}
func (b *flakyPeerBackend) WatchNetwork(context.Context) iter.Seq2[string, error] {
	return func(func(string, error) bool) {}
}
func (b *flakyPeerBackend) callCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

func TestFetchPeerHostsMigratesLegacyAccountScopeWithoutWipingStore(t *testing.T) {
	store := gateway.NewBootstrapGatewayStore(filepath.Join(t.TempDir(), "bootstrap.json"), nil)
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "icloud:hostid:peer-1",
		HostID:    "hostid:peer-1",
		Label:     "Work Mac",
		Endpoints: []string{kongproto.FormatIrohP2PEndpoint(testPeerKey1)},
		Source:    "icloud",
	}); err != nil {
		t.Fatalf("seed bootstrap store: %v", err)
	}

	ctrl := NewController(&fakeCloudHost{store: store})
	ctrl.accountScope = "legacy-ubiq-1"
	ctrl.Backend = &fakePeerBackend{
		status: applecloud.AccountStatus{
			State:              "available",
			AccountScope:       "ck-acct-1",
			LegacyAccountScope: "legacy-ubiq-1",
		},
	}

	_ = ctrl.FetchPeerHosts(context.Background())
	if list := store.List(); len(list) != 1 || list[0].ID != "icloud:hostid:peer-1" {
		t.Fatalf("expected legacy-to-cloudkit scope upgrade to preserve iCloud bootstrap store, got %+v", list)
	}
	if ctrl.accountScope != "ck-acct-1" {
		t.Fatalf("expected accountScope upgraded to ck-acct-1, got %q", ctrl.accountScope)
	}
}

type noopCloudSecrets struct{}

func (noopCloudSecrets) Delete(string) error { return nil }

func TestFetchPeerHostsSeedsRegistryFromBootstrapStoreOnError(t *testing.T) {
	store := gateway.NewBootstrapGatewayStore(filepath.Join(t.TempDir(), "bootstrap.json"), noopCloudSecrets{})
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "icloud:hostid:peer-1",
		HostID:    "hostid:peer-1",
		Label:     "Studio Mac",
		Endpoints: []string{kongproto.FormatIrohP2PEndpoint(testPeerKey1)},
		Source:    "icloud",
	}); err != nil {
		t.Fatalf("seed icloud gateway: %v", err)
	}
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "paired:hostid:peer-2",
		HostID:    "hostid:peer-2",
		Label:     "Mac added with a code",
		Endpoints: []string{kongproto.FormatIrohP2PEndpoint(testPeerKey2)},
		Source:    "code",
	}); err != nil {
		t.Fatalf("seed code gateway: %v", err)
	}

	ctrl := NewController(&fakeCloudHost{store: store})
	ctrl.Backend = &fakePeerBackend{
		status:   applecloud.AccountStatus{State: "available", AccountScope: "ck-acct-1"},
		fetchErr: errors.New("cloudkit offline"),
	}

	got := ctrl.FetchPeerHosts(context.Background())
	if got != nil {
		t.Fatalf("expected nil return on FetchNodeCards error, got %+v", got)
	}
	reg := ctrl.RegistrySnapshot()
	if len(reg) != 1 || reg[0].HostID != "hostid:peer-1" {
		t.Fatalf("expected cached icloud bootstrap entry in Registry fallback, got %+v", reg)
	}
}

// A phone publishes its card to the account's zone once, so the account's
// computers add it; phones in the zone are not gateways.
func TestPhonePublishesItsCardAndSkipsPhones(t *testing.T) {
	gateway.EnsureClientIrohIdentity(t.TempDir())
	key := gateway.ClientDeviceKey()
	if key == "" {
		t.Fatal("no client device key")
	}
	otherPhone, _ := json.Marshal(kongproto.NodeCard{
		HostID:   "hostid:ipad",
		Label:    "iPad",
		Platform: "ios",
		Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: testPeerKey2}},
	}.Normalized())
	store := gateway.NewBootstrapGatewayStore(filepath.Join(t.TempDir(), "bootstrap.json"), noopCloudSecrets{})
	backend := &fakePeerBackend{
		status:  applecloud.AccountStatus{State: "available", AccountScope: "ck-acct-1"},
		entries: []applecloud.CloudNodeEntry{{HostID: "hostid:ipad", NodeCardJSON: string(otherPhone)}},
	}
	ctrl := NewController(&fakeCloudHost{store: store})
	ctrl.Backend = backend

	_ = ctrl.FetchPeerHosts(context.Background())
	_ = ctrl.FetchPeerHosts(context.Background())
	if len(backend.put) != 1 {
		t.Fatalf("published %d times, want once", len(backend.put))
	}
	var card kongproto.NodeCard
	if err := json.Unmarshal([]byte(backend.put[0].NodeCardJSON), &card); err != nil {
		t.Fatal(err)
	}
	if card.DeviceKey() != key || card.Platform != kongproto.PlatformSlugForGOOS(runtime.GOOS) || card.HostID != backend.put[0].HostID || card.Label != "Test Mac" {
		t.Fatalf("published card = %+v", card)
	}
	if len(store.List()) != 0 || len(ctrl.RegistrySnapshot()) != 0 {
		t.Fatalf("a phone became a gateway: %+v", store.List())
	}
}
