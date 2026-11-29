package main

import (
	"context"
	"encoding/json"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"kong/internal/applecloud"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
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

type fakeMobileICloudBackend struct {
	mu         sync.Mutex
	status     applecloud.AccountStatus
	deviceName string
	entries    []applecloud.CloudNodeEntry
}

func (f *fakeMobileICloudBackend) Status(context.Context) (applecloud.AccountStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status, nil
}

func (f *fakeMobileICloudBackend) DeviceName(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deviceName, nil
}

func (f *fakeMobileICloudBackend) FetchNodeCards(_ context.Context, _ string, _ bool) ([]applecloud.CloudNodeEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]applecloud.CloudNodeEntry, len(f.entries))
	copy(out, f.entries)
	return out, nil
}

func (f *fakeMobileICloudBackend) WatchNetwork(context.Context) iter.Seq2[string, error] {
	return func(func(string, error) bool) {}
}

func TestMobileICloudSingleTableNodeCardSyncAndZeroQR(t *testing.T) {
	dir := t.TempDir()
	secrets := &memBootstrapSecrets{}
	store := gateway.NewBootstrapGatewayStore(filepath.Join(dir, gateway.BootstrapGatewaysFileName), secrets)

	validFP := "sha256:" + strings.Repeat("ab", 32)
	cardBytes, _ := json.Marshal(kongproto.NodeCard{
		Version: kongproto.NodeCardVersion,
		HostID:  "hostid:mac-studio-01",
		Label:   "Mac Studio",
		TLSFP:   validFP,
		Channels: kongproto.NodeChannelManifest{
			LAN: kongproto.LANChannelInfo{Enabled: true, Endpoints: []string{"https://127.0.0.1:8421"}},
		},
	})
	backend := &fakeMobileICloudBackend{
		status: applecloud.AccountStatus{
			State:        "available",
			ContainerID:  "iCloud.app.kong",
			AccountScope: "acct-scope-1",
		},
		deviceName: "iPhone 17 Pro",
		entries: []applecloud.CloudNodeEntry{{
			HostID:       "hostid:mac-studio-01",
			NodeCardJSON: string(cardBytes),
			AccessToken:  "icloud-bearer-token-xyz",
			RelaySecret:  "kong-relay://tok@relay.example:8443",
			UpdatedAtMs:  1700000000000,
		}},
	}

	a := newApp()
	a.subsystems.onboarding.open = true
	a.gw.mu.Lock()
	a.gw.bootstrapStore = store
	a.gw.mu.Unlock()
	a.subsystems.cloudMesh.mu.Lock()
	a.subsystems.cloudMesh.backend = backend
	a.subsystems.cloudMesh.mu.Unlock()

	sel, ok := gateway.ResolveSelectedBootstrapGateway(context.Background(), store, a.fetchICloudPeerHosts)
	if !ok || sel.HostID != "hostid:mac-studio-01" {
		t.Fatalf("expected synced KongMeshZone NodeCard selected, got ok=%v gw=%+v", ok, sel)
	}
	var dialedToken string
	conn, _, _, err := gateway.DialSingleBootstrapGateway(
		context.Background(),
		sel,
		store,
		func(context.Context) meshconn.LocalNetSnapshot {
			return meshconn.LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true, PathSignature: "sig:home"}
		},
		func(_ context.Context, gw gateway.BootstrapGateway, _, _ string) (gateway.Client, error) {
			dialedToken = gw.Token
			return newFakeGateway(gw.HostID), nil
		},
	)
	if err != nil {
		t.Fatalf("DialSingleBootstrapGateway failed: %v", err)
	}
	_ = conn.Close(context.Background())
	if dialedToken != "icloud-bearer-token-xyz" {
		t.Fatalf("expected synced iCloud bearer token, got %q", dialedToken)
	}

	rawJSON, err := os.ReadFile(filepath.Join(dir, gateway.BootstrapGatewaysFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), "icloud-bearer-token-xyz") {
		t.Fatalf("iCloud bearer token leaked to bootstrap_gateways.json")
	}

	mp := kongproto.DefaultMeshProfile()
	mp.Interface.OnboardingCompleted = true
	a.applyServerMeshProfileLive(mp)
	if !a.subsystems.onboarding.open {
		t.Fatalf("expected mobile onboarding to stay per-device and ignore MeshProfile OnboardingCompleted")
	}

	emptyStore := gateway.NewBootstrapGatewayStore(filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName), &memBootstrapSecrets{})
	if _, ok := gateway.ResolveSelectedBootstrapGateway(context.Background(), emptyStore, func(context.Context) []applecloud.CloudNodeEntry {
		return []applecloud.CloudNodeEntry{{
			HostID:       "hostid:pending",
			NodeCardJSON: string(cardBytes),
			AccessToken:  "",
		}}
	}); ok {
		t.Fatalf("expected unauthorized iCloud peer to be skipped")
	}
}
