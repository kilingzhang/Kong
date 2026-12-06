package gateway_test

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/client/gateway"
	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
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
	if len(list) != 1 || list[0].Token != "secret-bearer-token-123" {
		t.Fatalf("unexpected reloaded gateways: %+v", list)
	}
}

func TestMobileIngressFixedSelectionNeverAutoJumpsToAnotherHostOnOffline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	startNode := func() (*kongd.Server, *kongrpc.Client, string, func()) {
		dir := t.TempDir()
		srv, err := kongd.NewServer(daemonctl.Config{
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

		var cli *kongrpc.Client
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			c, cErr := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
				Config: daemonctl.Config{StateDir: dir},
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

		var st kongproto.ServerStatus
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
	store := gateway.NewBootstrapGatewayStore(filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName), secrets)
	_ = store.Put(gateway.BootstrapGateway{ID: "gw-a", Label: "Selected Mac A", Endpoints: []string{tcpA}, Token: tokA})
	_ = store.Put(gateway.BootstrapGateway{ID: "gw-b", Label: "Other Mac B", Endpoints: []string{tcpB}, Token: tokB})
	_ = store.SetSelectedGatewayID("gw-a")

	sel1, ok := gateway.ResolveSelectedBootstrapGateway(ctx, store, nil)
	if !ok || sel1.ID != "gw-a" {
		t.Fatalf("expected fixed selected gateway gw-a, got %+v", sel1)
	}
	conn1, _, _, err := gateway.DialSingleBootstrapGateway(ctx, sel1, store, nil, nil)
	if err != nil {
		t.Fatalf("dial gw-a: %v", err)
	}
	_ = conn1.Close(ctx)

	stopA()
	sel2, ok := gateway.ResolveSelectedBootstrapGateway(ctx, store, nil)
	if !ok || sel2.ID != "gw-a" {
		t.Fatalf("expected SelectedGatewayID to stay fixed on gw-a after disconnect, got %+v", sel2)
	}
	if _, _, _, err := gateway.DialSingleBootstrapGateway(ctx, sel2, store, nil, nil); err == nil {
		t.Fatalf("expected dial to offline gw-a to fail rather than silently jumping to gw-b")
	}

	_ = store.SetSelectedGatewayID("gw-b")
	sel3, ok := gateway.ResolveSelectedBootstrapGateway(ctx, store, nil)
	if !ok || sel3.ID != "gw-b" {
		t.Fatalf("expected user-selected gw-b, got %+v", sel3)
	}
	conn3, _, _, err := gateway.DialSingleBootstrapGateway(ctx, sel3, store, nil, nil)
	if err != nil {
		t.Fatalf("dial gw-b after explicit user switch: %v", err)
	}
	_ = conn3.Close(ctx)
}

func TestBootstrapStorePutPreservesMetadataAndCanonicalizesHostIDSelection(t *testing.T) {
	secrets := &memBootstrapSecrets{}
	storePath := filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName)
	store := gateway.NewBootstrapGatewayStore(storePath, secrets)

	if err := store.Put(gateway.BootstrapGateway{
		ID:            "paired:studio",
		HostID:        "hostid:studio",
		Label:         "Mac Studio",
		Endpoints:     []string{"https://192.168.1.50:8421"},
		Preferred:     true,
		LastConnected: 1_700_000_123_000,
		Token:         "tok-1",
		RelayURL:      "relay-secret-1",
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
		Endpoints: []string{"https://192.168.1.50:8421"},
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
	if got.Token != "tok-1" || got.RelayURL != "relay-secret-1" {
		t.Fatalf("Put lost secrets across ID change: token=%q relay=%q", got.Token, got.RelayURL)
	}
	if rawRelay, err := secrets.Get("icloud:hostid:studio:relay"); err != nil || string(rawRelay) != "relay-secret-1" {
		t.Fatalf("expected :relay secret migrated to new ID, got %q err=%v", string(rawRelay), err)
	}
}

func TestBootstrapStoreRoutePoliciesSurviveRefreshAndExplicitReset(t *testing.T) {
	store := gateway.NewBootstrapGatewayStore(
		filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName), &memBootstrapSecrets{})
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "paired:studio",
		HostID:    "hostid:studio",
		Label:     "Mac Studio",
		Endpoints: []string{"https://192.168.1.50:8421"},
		Token:     "tok-1",
		RoutePolicy: kongproto.HostRoutePolicy{
			Mode:    kongproto.HostRouteModeFixed,
			Channel: kongproto.HostRouteChannelP2P,
		},
		P2PPolicy: kongproto.HostP2PPolicy{
			Mode:     kongproto.HostP2PRouteModeRelayOnly,
			RelayURL: "https://relay-a.example:7842/",
		},
	}); err != nil {
		t.Fatal(err)
	}

	// An iCloud refresh carries no local policy and must not reset it.
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "icloud:hostid:studio",
		HostID:    "hostid:studio",
		Endpoints: []string{"https://192.168.1.50:8421"},
		Source:    "icloud",
	}); err != nil {
		t.Fatal(err)
	}
	list := store.List()
	if len(list) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(list))
	}
	if got := list[0].RoutePolicy; got.FixedChannel() != kongproto.HostRouteChannelP2P {
		t.Fatalf("refresh reset route policy: %+v", got)
	}
	if !list[0].P2PPolicy.RelayOnly() {
		t.Fatalf("refresh reset P2P policy: %+v", list[0].P2PPolicy)
	}

	// An explicit Auto choice must replace the stored policy.
	if err := store.Put(gateway.BootstrapGateway{
		ID:          "icloud:hostid:studio",
		HostID:      "hostid:studio",
		Endpoints:   []string{"https://192.168.1.50:8421"},
		RoutePolicy: kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeAuto},
		P2PPolicy:   kongproto.HostP2PPolicy{Mode: kongproto.HostP2PRouteModeAuto},
	}); err != nil {
		t.Fatal(err)
	}
	list = store.List()
	if list[0].RoutePolicy.FixedChannel() != "" || list[0].P2PPolicy.RelayOnly() {
		t.Fatalf("explicit auto did not reset policies: %+v / %+v", list[0].RoutePolicy, list[0].P2PPolicy)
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
		Endpoints:         []string{"https://10.0.0.10:8421"},
		Source:            "icloud",
		Card:              initialCard,
		RoutePolicy:       kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeFixed, Channel: kongproto.HostRouteChannelLAN},
		P2PPolicy:         kongproto.HostP2PPolicy{Mode: kongproto.HostP2PRouteModeRelayOnly, RelayURL: "https://relay-a.example:7842/"},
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
		Endpoints: []string{"https://10.0.0.20:8421"},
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
		Endpoints: []string{"https://10.0.0.30:8421"},
		Source:    "icloud",
		Card:      &kongproto.NodeCard{HostID: "hostid:mac-2", Label: "Studio Old"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "icloud:hostid:mac-2",
		HostID:    "hostid:mac-2",
		Label:     "Studio New",
		Endpoints: []string{"https://10.0.0.30:8421"},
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
	if got1.RoutePolicy.FixedChannel() != kongproto.HostRouteChannelLAN || !got1.P2PPolicy.RelayOnly() {
		t.Fatalf("iCloud refresh reset route/p2p policy: %+v / %+v", got1.RoutePolicy, got1.P2PPolicy)
	}
	if got1.RemoteDesktopMode != kongproto.RemoteDesktopModeAppleShare || got1.AppleShareAddr != "10.0.0.10:5900" || got1.AppleShareUser != "dev" {
		t.Fatalf("iCloud refresh reset Apple Share settings: %+v", got1)
	}
	if got2.Label != "Studio New" {
		t.Fatalf("expected uncustomized iCloud label to follow remote rename to Studio New, got %q", got2.Label)
	}
}
