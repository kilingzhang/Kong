package kongd

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// A pairing code is exchanged by a caller the tailnet refuses (a stranger
// on the account-restricted server); the token it gets admits it as a paired
// device, a tailnet owner presenting the same token keeps its tailnet
// admission, and both the exchange and a revoke reach the local app at once.
func TestPairingExchangeAdmissionAndEvents(t *testing.T) {
	srv, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pairedEv := make(chan kongrpc.SequencedEvent, 4)
	sock := filepath.Join(dir, "s.sock")
	localCli, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: "unix://" + sock},
		Endpoint:    "unix://" + sock,
		ClientLabel: "local-ui",
		ClientKind:  "app",
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.Type == "pairing_changed" {
				pairedEv <- ev
			}
		},
	})
	if err != nil {
		t.Fatalf("local connect: %v", err)
	}
	defer localCli.Close(ctx)

	srv.mu.Lock()
	srv.settings.RestrictAccount = true
	srv.settings.AllowTailnetMembers = false
	srv.mu.Unlock()

	pairInfo, err := srv.transports.pairing.create(testPairingCard("Test Host"), fullDeviceGrants())
	if err != nil {
		t.Fatalf("create pairing: %v", err)
	}

	// The stranger: a device on a link with no account standing here.
	stranger := httptest.NewTLSServer(srv.remoteServeHandler(srv.authorizeLinkRequest))
	defer stranger.Close()
	exResp, err := stranger.Client().Post(stranger.URL+"/api/pair/exchange", "application/json",
		strings.NewReader(`{"token":"`+pairInfo.Bundle.Token+`","label":"iPhone 17"}`))
	if err != nil {
		t.Fatalf("POST /api/pair/exchange: %v", err)
	}
	var exOut struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(exResp.Body).Decode(&exOut)
	exResp.Body.Close()
	if exResp.StatusCode != http.StatusOK || exOut.Token == "" {
		t.Fatalf("expected /api/pair/exchange 200 with token, got status=%d out=%+v", exResp.StatusCode, exOut)
	}
	select {
	case ev := <-pairedEv:
		if !strings.Contains(string(ev.Data), "iPhone 17") {
			t.Fatalf("unexpected pairing_changed payload: %s", ev.Data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected pairing_changed event after exchange")
	}

	strangerCli, strangerBoot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: t.TempDir()},
		Endpoint:    stranger.URL,
		TLSConfig:   stranger.Client().Transport.(*http.Transport).TLSClientConfig,
		BearerToken: exOut.Token,
		ClientLabel: "iPhone 17",
		ClientKind:  "ios",
	})
	if err != nil {
		t.Fatalf("Connect with the paired token: %v", err)
	}
	defer strangerCli.Close(ctx)
	if strangerBoot.ServerStatus.You == nil || strangerBoot.ServerStatus.You.Admission != kongproto.AdmissionPairedBearer {
		t.Fatalf("expected paired_bearer, got %+v", strangerBoot.ServerStatus.You)
	}

	// A tailnet owner presenting the paired token keeps its tailnet admission.
	owner := httptest.NewUnstartedServer(srv.remoteServeHandler(func(*http.Request) (kongproto.Principal, error) {
		return kongproto.Principal{
			Kind:          kongproto.PrincipalKindExternal,
			Admission:     kongproto.AdmissionTailscale,
			Transport:     "tsnet",
			Path:          "tailscale",
			TailnetLogin:  "owner@example.com",
			TailnetUserID: 101,
		}, nil
	}))
	owner.StartTLS()
	defer owner.Close()
	ownerCli, ownerBoot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: t.TempDir()},
		Endpoint:    owner.URL,
		BearerToken: exOut.Token,
		TLSConfig:   owner.Client().Transport.(*http.Transport).TLSClientConfig,
		ClientLabel: "owner-mac",
	})
	if err != nil {
		t.Fatalf("owner Connect with paired token: %v", err)
	}
	if ownerBoot.ServerStatus.You == nil || ownerBoot.ServerStatus.You.Kind != kongproto.PrincipalKindExternal || ownerBoot.ServerStatus.You.Admission != kongproto.AdmissionTailscale {
		ownerCli.Close(ctx)
		t.Fatalf("expected external principal with tailscale admission, got %+v", ownerBoot.ServerStatus.You)
	}
	ownerCli.Close(ctx)

	clients, err := localCli.ListPairedClients(ctx)
	if err != nil || len(clients) != 1 {
		t.Fatalf("ListPairedClients: %v %+v", err, clients)
	}
	if _, err := localCli.RevokePairedClient(ctx, clients[0].ID); err != nil {
		t.Fatalf("RevokePairedClient: %v", err)
	}
	select {
	case ev := <-pairedEv:
		if !strings.Contains(string(ev.Data), clients[0].ID) {
			t.Fatalf("unexpected pairing_changed revoke payload: %s", ev.Data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected pairing_changed event after revoke")
	}
}

func TestMDNSDiscoverLoopback(t *testing.T) {
	resp, err := newMDNSResponder("127.0.0.1:0")
	if err != nil {
		t.Fatalf("newMDNSResponder: %v", err)
	}
	defer resp.Close()
	key := strings.Repeat("5a", 32)
	resp.Update(MDNSAdvertisement{
		HostID:         "host-mdns-1",
		Label:          "Studio Mac",
		IrohEndpointID: key,
		Port:           51820,
		IPv4s:          []net.IP{net.IPv4(192, 168, 1, 42)},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	hosts, err := DiscoverLANHosts(ctx, resp.Addr())
	if err != nil {
		t.Fatalf("DiscoverLANHosts: %v", err)
	}
	if len(hosts) != 1 {
		t.Fatalf("expected 1 discovered LAN host, got %+v", hosts)
	}
	got := hosts[0]
	if got.HostID != "host-mdns-1" || got.Label != "Studio Mac" || got.IrohEndpointID != key || got.Source != "lan" || !got.RequiresPairing {
		t.Fatalf("unexpected mDNS host metadata: %+v", got)
	}
	if len(got.Endpoints) != 1 || got.Endpoints[0] != kongproto.FormatIrohP2PEndpoint(key) {
		t.Fatalf("unexpected mDNS endpoints: %+v", got.Endpoints)
	}
	if len(got.IrohDirectAddrs) != 1 || got.IrohDirectAddrs[0] != "192.168.1.42:51820" {
		t.Fatalf("unexpected mDNS link addresses: %+v", got.IrohDirectAddrs)
	}

	// An announcement without a device key cannot be linked to.
	resp.Update(MDNSAdvertisement{HostID: "host-mdns-2", Label: "Old Mac", Port: 8421, IPv4s: []net.IP{net.IPv4(192, 168, 1, 43)}})
	ctx2, cancel2 := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel2()
	if hosts, _ := DiscoverLANHosts(ctx2, resp.Addr()); len(hosts) != 0 {
		t.Fatalf("a keyless announcement was discovered: %+v", hosts)
	}
}

func TestDiscoverLANHostsCapsLongContextDeadline(t *testing.T) {
	// Even when callers pass an 8s outer discovery context (like mobile UI),
	// DiscoverLANHosts must cap the UDP listen window to defaultMDNSScan.
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	start := time.Now()
	_, err := DiscoverLANHosts(ctx, "127.0.0.1:1")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("DiscoverLANHosts: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("DiscoverLANHosts blocked for %v with 8s parent deadline; expected <= ~%v", elapsed, defaultMDNSScan)
	}
}

func waitConnectLocal(t *testing.T, ctx context.Context, stateDir, endpoint string) (*kongrpc.Client, kongrpc.BootstrapOutput) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		c, b, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: stateDir}, Endpoint: endpoint})
		if err == nil {
			return c, b
		}
		lastErr = err
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("connect local %s timed out: %v", endpoint, lastErr)
	return nil, kongrpc.BootstrapOutput{}
}

// Server B pairs with server A over the device link: by PIN after four
// misses, then again by code into the same record; five misses burn both
// the PIN and the code.
func TestPairingPINFiveStrikeLockoutAndHostsPairDedup(t *testing.T) {
	srvA, dirA, cardA := startLinkedTestServer(t, daemonctl.Config{})
	srvB, dirB, _ := startLinkedTestServer(t, daemonctl.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cliA, _ := waitConnectLocal(t, ctx, dirA, srvA.cfg.Endpoint)
	defer cliA.Close(ctx)
	cliB, _ := waitConnectLocal(t, ctx, dirB, srvB.cfg.Endpoint)
	defer cliB.Close(ctx)

	rejectedCode, err := kongrpc.EncodePairingCode(kongproto.PairingBundle{
		Card:   &cardA,
		HostID: cardA.HostID,
		Label:  cardA.Label,
		Token:  strings.Repeat("0", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cliB.PairHost(ctx, kongproto.HostsPairInput{Code: rejectedCode, Label: "Client B"}); err == nil {
		t.Fatal("expected a validly encoded but rejected pairing code to return an error")
	}
	if before, err := cliB.ListHosts(ctx); err != nil || len(before.Hosts) != 0 {
		t.Fatalf("rejected pairing code wrote a host record: %+v (%v)", before.Hosts, err)
	}

	pair1, err := cliA.CreatePairing(ctx)
	if err != nil {
		t.Fatalf("CreatePairing 1: %v", err)
	}
	if len(pair1.PIN) != 6 || !kongrpc.ValidPairingPIN(pair1.PIN) {
		t.Fatalf("expected 6-digit PIN, got %q", pair1.PIN)
	}
	wrongPIN := "000000"
	if pair1.PIN == wrongPIN {
		wrongPIN = "111111"
	}
	for i := 0; i < 4; i++ {
		if _, err := cliB.PairHost(ctx, kongproto.HostsPairInput{Card: &cardA, PIN: wrongPIN, Label: "Client B"}); err == nil {
			t.Fatalf("attempt %d unexpectedly succeeded with wrong PIN", i+1)
		}
	}
	deviceKey := newPairingDeviceTestKey(t)
	put1, err := cliB.PairHost(ctx, kongproto.HostsPairInput{
		Card:            &cardA,
		PIN:             pair1.PIN,
		Label:           "Client B",
		Device:          kongproto.SignPairingDevice(deviceKey, kongproto.PairingProofExchange, pair1.PIN),
		HostID:          cardA.HostID,
		Source:          "lan",
		RegistryManaged: true,
	})
	if err != nil {
		t.Fatalf("PairHost PIN failed after 4 misses: %v", err)
	}
	if put1.Host.HostID != cardA.HostID ||
		len(put1.Host.Endpoints) != 1 || put1.Host.Endpoints[0] != kongproto.FormatIrohP2PEndpoint(cardA.DeviceKey()) ||
		put1.Host.Source != "lan" || !put1.Host.RegistryManaged || put1.Host.Token == "" {
		t.Fatalf("unexpected paired host from hosts.pair PIN: %+v", put1.Host)
	}

	pair2, err := cliA.CreatePairing(ctx)
	if err != nil {
		t.Fatalf("CreatePairing 2: %v", err)
	}
	put2, err := cliB.PairHost(ctx, kongproto.HostsPairInput{
		Code:   pair2.Code,
		Label:  "Client B",
		Device: kongproto.SignPairingDevice(deviceKey, kongproto.PairingProofExchange, pair2.Bundle.Token),
	})
	if err != nil {
		t.Fatalf("PairHost Code: %v", err)
	}
	if len(put2.Hosts) != 1 || put2.Host.ID != put1.Host.ID {
		t.Fatalf("expected re-pairing same HostID to update in-place without duplicates: len=%d id1=%s id2=%s", len(put2.Hosts), put1.Host.ID, put2.Host.ID)
	}
	pairedList, err := cliA.ListPairedClients(ctx)
	if err != nil || len(pairedList) != 1 || put2.Host.Token == "" || put1.Host.Token == put2.Host.Token {
		t.Fatalf("expected only the new manual pairing on the receiving host: rows=%d, err=%v", len(pairedList), err)
	}

	pair3, err := cliA.CreatePairing(ctx)
	if err != nil {
		t.Fatalf("CreatePairing 3: %v", err)
	}
	wrong3 := "000000"
	if pair3.PIN == wrong3 {
		wrong3 = "111111"
	}
	for i := 0; i < 5; i++ {
		if _, err := cliB.PairHost(ctx, kongproto.HostsPairInput{Card: &cardA, PIN: wrong3, Label: "Attacker"}); err == nil {
			t.Fatalf("miss %d unexpectedly succeeded", i+1)
		}
	}
	if _, err := cliB.PairHost(ctx, kongproto.HostsPairInput{Card: &cardA, PIN: pair3.PIN, Label: "Legit"}); err == nil {
		t.Fatal("expected real PIN to be invalidated after 5 wrong attempts")
	}
	if _, err := cliB.PairHost(ctx, kongproto.HostsPairInput{Code: pair3.Code, Label: "Legit"}); err == nil {
		t.Fatal("expected the pairing code to be invalidated after 5 wrong PIN attempts")
	}
}

func TestVirtualBridgeInterfacesAndSubnetsExcludedFromLAN(t *testing.T) {
	for _, excluded := range []string{
		"lo0", "bridge0", "bridge100", "vmenet0", "anpi0", "ap1",
		"awdl0", "llw0", "utun10", "docker0", "br-1234abcd",
		"vmnet1", "vboxnet0", "tailscale0", "wg0", "feth0", "orb0",
		"vEthernet (WSL)", "vEthernet (Default Switch)",
		"VMware Network Adapter VMnet8", "VirtualBox Host-Only Network",
		"Wintun Userspace Tunnel", "WireGuard Tunnel", "Loopback Pseudo-Interface 1",
	} {
		if !kongproto.IsVirtualOrNonLANInterface(excluded) {
			t.Fatalf("expected virtual/non-LAN interface %q to be excluded", excluded)
		}
	}
	for _, allowed := range []string{"en0", "en1", "eth0", "wlan0", "Wi-Fi", "WLAN", "Ethernet", "以太网"} {
		if kongproto.IsVirtualOrNonLANInterface(allowed) {
			t.Fatalf("expected real LAN interface %q to be allowed", allowed)
		}
	}
	for _, blockedIP := range []string{"192.168.64.1", "192.168.64.12", "192.168.65.1", "192.168.65.254"} {
		if !isVirtualBridgeIPv4(net.ParseIP(blockedIP)) {
			t.Fatalf("expected VM/container bridge IP %s to be excluded", blockedIP)
		}
	}
	for _, okIP := range []string{"192.168.199.179", "192.168.31.241", "10.0.0.231", "172.16.0.10"} {
		if isVirtualBridgeIPv4(net.ParseIP(okIP)) {
			t.Fatalf("expected normal private LAN IP %s not to be treated as virtual bridge", okIP)
		}
	}
}
