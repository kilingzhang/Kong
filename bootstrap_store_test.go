package main

import (
	"slices"
)

import (
	"context"
	"encoding/json"
	"io"
	"iter"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/applecloud"
	"kong/internal/kongd"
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
			"endpoints": ["https://192.168.1.10:8421"],
			"iroh_direct_addrs": ["192.168.1.10:49152"],
			"token": "secret-bearer-token-123"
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

	secrets := &memBootstrapSecrets{}
	storePath := filepath.Join(dir, bootstrapGatewaysFileName)
	store := newBootstrapGatewayStore(storePath, secrets)
	n, err := MigrateLegacyMobileFiles(dir, store)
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

	store2 := newBootstrapGatewayStore(storePath, secrets)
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
	if len(list) != 1 || list[0].Token != "secret-bearer-token-123" {
		t.Fatalf("unexpected reloaded gateways: %+v", list)
	}
}

func TestMobileIngressFixedSelectionNeverAutoJumpsToAnotherHostOnOffline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	startNode := func() (*kongd.Server, *kongd.Client, string, func()) {
		dir := t.TempDir()
		srv, err := kongd.NewServer(kongd.Config{
			StateDir:       dir,
			ExtraListeners: []string{"tcp://127.0.0.1:0"},
		}, log.New(io.Discard, "", 0))
		if err != nil {
			t.Fatalf("NewServer: %v", err)
		}
		runCtx, runCancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = srv.Run(runCtx)
		}()
		stop := func() {
			srv.Shutdown()
			runCancel()
			<-done
		}
		t.Cleanup(stop)

		var cli *kongd.Client
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			c, cErr := kongd.ConnectControl(ctx, kongd.ClientOptions{
				Config: kongd.Config{StateDir: dir},
			})
			if cErr == nil {
				cli = c
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if cli == nil {
			t.Fatal("timed out connecting to test kongd")
		}
		t.Cleanup(func() { cli.Close(context.Background()) })

		var st kongd.ServerStatus
		if _, err := cli.Call(ctx, "server.status", struct{}{}, &st); err != nil {
			t.Fatalf("server.status: %v", err)
		}
		var tcpEP string
		for _, li := range st.Listeners {
			if li.Transport == "tcp" && len(li.Addresses) > 0 {
				tcpEP = "tcp://" + li.Addresses[0]
				break
			}
		}
		return srv, cli, tcpEP, stop
	}

	_, cliA, tcpA, stopA := startNode()
	_, cliB, tcpB, _ := startNode()

	tokA, _, _ := cliA.MintPairedClient(ctx, "iPhone")
	tokB, _, _ := cliB.MintPairedClient(ctx, "iPhone")

	secrets := &memBootstrapSecrets{}
	store := newBootstrapGatewayStore(filepath.Join(t.TempDir(), bootstrapGatewaysFileName), secrets)
	_ = store.Put(BootstrapGateway{ID: "gw-a", Label: "Selected Mac A", Endpoints: []string{tcpA}, Token: tokA})
	_ = store.Put(BootstrapGateway{ID: "gw-b", Label: "Other Mac B", Endpoints: []string{tcpB}, Token: tokB})
	_ = store.SetSelectedGatewayID("gw-a")

	// 1. ResolveSelectedBootstrapGateway strictly returns gw-a.
	sel1, ok := ResolveSelectedBootstrapGateway(ctx, store, nil)
	if !ok || sel1.ID != "gw-a" {
		t.Fatalf("expected fixed selected gateway gw-a, got %+v", sel1)
	}
	conn1, _, _, err := DialSingleBootstrapGateway(ctx, sel1, store, nil, nil)
	if err != nil {
		t.Fatalf("dial gw-a: %v", err)
	}
	_ = conn1.Close(ctx)

	// 2. Shut down Mac A while Mac B is online: mobile MUST stay pinned to gw-a and MUST NOT jump to gw-b!
	stopA()
	sel2, ok := ResolveSelectedBootstrapGateway(ctx, store, nil)
	if !ok || sel2.ID != "gw-a" {
		t.Fatalf("expected SelectedGatewayID to stay fixed on gw-a after disconnect, got %+v", sel2)
	}
	if _, _, _, err := DialSingleBootstrapGateway(ctx, sel2, store, nil, nil); err == nil {
		t.Fatalf("expected dial to offline gw-a to fail rather than silently jumping to gw-b")
	}

	// 3. Only explicit user selection switches to gw-b!
	_ = store.SetSelectedGatewayID("gw-b")
	sel3, ok := ResolveSelectedBootstrapGateway(ctx, store, nil)
	if !ok || sel3.ID != "gw-b" {
		t.Fatalf("expected user-selected gw-b, got %+v", sel3)
	}
	conn3, _, _, err := DialSingleBootstrapGateway(ctx, sel3, store, nil, nil)
	if err != nil {
		t.Fatalf("dial gw-b after explicit user switch: %v", err)
	}
	_ = conn3.Close(ctx)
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
	store := newBootstrapGatewayStore(filepath.Join(dir, bootstrapGatewaysFileName), secrets)

	validFP := "sha256:" + strings.Repeat("ab", 32)
	cardBytes, _ := json.Marshal(kongd.NodeCard{
		Version: kongd.NodeCardVersion,
		HostID:  "hostid:mac-studio-01",
		Label:   "Mac Studio",
		TLSFP:   validFP,
		Channels: kongd.NodeChannelManifest{
			LAN: kongd.LANChannelInfo{Enabled: true, Endpoints: []string{"https://127.0.0.1:8421"}},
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

	sel, ok := ResolveSelectedBootstrapGateway(context.Background(), store, a.fetchICloudPeerHosts)
	if !ok || sel.HostID != "hostid:mac-studio-01" {
		t.Fatalf("expected synced KongMeshZone NodeCard selected, got ok=%v gw=%+v", ok, sel)
	}
	var dialedToken string
	conn, _, _, err := DialSingleBootstrapGateway(
		context.Background(),
		sel,
		store,
		func(context.Context) kongd.LocalNetSnapshot {
			return kongd.LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true, PathSignature: "sig:home"}
		},
		func(_ context.Context, gw BootstrapGateway, _, _ string) (GatewayClient, error) {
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

	rawJSON, err := os.ReadFile(filepath.Join(dir, bootstrapGatewaysFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), "icloud-bearer-token-xyz") {
		t.Fatalf("iCloud bearer token leaked to bootstrap_gateways.json")
	}

	mp := kongd.DefaultMeshProfile()
	mp.Interface.OnboardingCompleted = true
	a.applyServerMeshProfileLive(mp)
	if !a.subsystems.onboarding.open {
		t.Fatalf("expected mobile onboarding to stay per-device and ignore MeshProfile OnboardingCompleted")
	}

	// Verify unauthorized iCloud peers (AccessToken == "") are skipped instead of dialing with empty token.
	emptyStore := newBootstrapGatewayStore(filepath.Join(t.TempDir(), bootstrapGatewaysFileName), &memBootstrapSecrets{})
	if _, ok := ResolveSelectedBootstrapGateway(context.Background(), emptyStore, func(context.Context) []applecloud.CloudNodeEntry {
		return []applecloud.CloudNodeEntry{{
			HostID:       "hostid:pending",
			NodeCardJSON: string(cardBytes),
			AccessToken:  "",
		}}
	}); ok {
		t.Fatalf("expected unauthorized iCloud peer to be skipped")
	}
}

// DialSingleBootstrapGateway dials ONLY the specified gateway across its own eligible
// channels via HostConnector, never racing or jumping to any other host.
func DialSingleBootstrapGateway(
	ctx context.Context,
	gw BootstrapGateway,
	store *BootstrapGatewayStore,
	localNet func(ctx context.Context) kongd.LocalNetSnapshot,
	dialFn func(ctx context.Context, gw BootstrapGateway, channel, endpoint string) (GatewayClient, error),
) (GatewayClient, string, int64, error) {
	if dialFn == nil {
		dialFn = func(dCtx context.Context, g BootstrapGateway, _, ep string) (GatewayClient, error) {
			cli, err := kongd.ConnectControl(dCtx, kongd.ClientOptions{
				Endpoint:        ep,
				BearerToken:     g.Token,
				RelayURL:        g.RelayURL,
				TLSFingerprint:  g.TLSFingerprint,
				IrohRelayURL:    g.IrohRelayURL,
				IrohDirectAddrs: slices.Clone(g.IrohDirectAddrs),
				ClientLabel:     "Kong",
				ClientKind:      "app",
			})
			if err != nil {
				return nil, err
			}
			return wrapKongdClient(cli), nil
		}
	}
	hc := kongd.NewHostConnector(kongd.HostConnectorConfig[GatewayClient]{
		InitialInput: dialInputForBootstrapGateway(gw),
		Source:       gw.Source,
		LocalNet:     localNet,
		DialEndpoint: func(dCtx context.Context, channel, endpoint string) (GatewayClient, error) {
			return dialFn(dCtx, gw, channel, endpoint)
		},
		CloseConn: func(c GatewayClient) {
			if c != nil {
				_ = c.Close(context.Background())
			}
		},
	})
	out, hardAuth, err := hc.DialOnce(ctx)
	if err != nil {
		if hardAuth && store != nil {
			store.SetAuthFailure(gw.ID, true, err.Error())
		}
		return nil, "", 0, err
	}
	if store != nil {
		gw.AuthFailed = false
		gw.AuthError = ""
		gw.LastConnected = time.Now().UnixMilli()
		_ = store.Put(gw)
	}
	return out.Conn, out.Endpoint, int64(out.RTTMs), nil
}
