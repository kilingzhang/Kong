package kongd

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"kong/internal/kongproto"
)

func TestHostDiscoveryAllowsSlowTailscaleProbe(t *testing.T) {
	s := managementServer(t)
	fake := s.transports.tailnet.(*fakeTailnet)
	fake.discoverPeers = func(ctx context.Context) ([]kongproto.DiscoveredHost, error) {
		select {
		case <-time.After(time.Second):
			return []kongproto.DiscoveredHost{testTailnetPeer("hostid:slow-tailscale", "kong-dev-remote", "ab", "100.64.0.9")}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	s.mu.Lock()
	discover := s.goMethods["hosts.discover"].handler
	s.mu.Unlock()
	out, apiErr := discover(context.Background(), kongproto.Principal{Kind: "internal", Transport: "internal"}, nil)
	if apiErr != nil {
		t.Fatalf("hosts.discover: %v", apiErr)
	}
	result := out.(kongproto.HostsDiscoverOutput)
	if len(result.Hosts) != 1 || result.Hosts[0].HostID != "hostid:slow-tailscale" {
		t.Fatalf("slow Tailscale result was lost: %+v", result.Hosts)
	}
}

// One device of the tailnet that never answers must not hold back the ones
// that did.
func TestHostDiscoveryDoesNotWaitForASilentTailscaleDevice(t *testing.T) {
	s := managementServer(t)
	fake := s.transports.tailnet.(*fakeTailnet)
	fake.discoverPeers = func(ctx context.Context) ([]kongproto.DiscoveredHost, error) {
		<-ctx.Done()
		return []kongproto.DiscoveredHost{testTailnetPeer("hostid:answered", "kong-dev-remote", "ab", "100.64.0.9")}, nil
	}
	s.mu.Lock()
	discover := s.goMethods["hosts.discover"].handler
	s.mu.Unlock()
	started := time.Now()
	out, apiErr := discover(context.Background(), kongproto.Principal{Kind: "internal", Transport: "internal"}, nil)
	if apiErr != nil {
		t.Fatalf("hosts.discover: %v", apiErr)
	}
	if took := time.Since(started); took > 5*time.Second {
		t.Fatalf("the search took %v", took)
	}
	if hosts := out.(kongproto.HostsDiscoverOutput).Hosts; len(hosts) != 1 || hosts[0].HostID != "hostid:answered" {
		t.Fatalf("the device that answered was lost: %+v", hosts)
	}
}

func TestHostDiscoveryTailscaleFailureDoesNotCancelLAN(t *testing.T) {
	s := managementServer(t)
	fake := s.transports.tailnet.(*fakeTailnet)
	fake.discoverPeers = func(context.Context) ([]kongproto.DiscoveredHost, error) {
		return nil, context.DeadlineExceeded
	}
	responder, err := newMDNSResponder("127.0.0.1:0")
	if err != nil {
		t.Fatalf("newMDNSResponder: %v", err)
	}
	defer responder.Close()
	responder.Update(MDNSAdvertisement{
		HostID:          "hostid:lan-only",
		Label:           "LAN only",
		IrohEndpointID:  testDeviceKey(0x28),
		IrohDirectAddrs: []string{"192.168.32.28:51820"},
		Port:            51820,
		IPv4s:           []net.IP{net.IPv4(192, 168, 32, 28)},
	})
	s.cfg.MDNSDiscoverAddr = responder.Addr()

	s.mu.Lock()
	discover := s.goMethods["hosts.discover"].handler
	s.mu.Unlock()
	out, apiErr := discover(context.Background(), kongproto.Principal{Kind: "internal", Transport: "internal"}, nil)
	if apiErr != nil {
		t.Fatalf("hosts.discover: %v", apiErr)
	}
	result := out.(kongproto.HostsDiscoverOutput)
	if len(result.Hosts) != 1 || result.Hosts[0].HostID != "hostid:lan-only" || result.Hosts[0].Source != "lan" {
		t.Fatalf("Tailscale failure hid the LAN result: %+v", result.Hosts)
	}
}

func TestHostDiscoveryPrincipalAuthorization(t *testing.T) {
	s := managementServer(t)
	s.mu.Lock()
	discover := s.goMethods["hosts.discover"].handler
	s.mu.Unlock()

	for _, tc := range []struct {
		name      string
		principal kongproto.Principal
		wantErr   bool
	}{
		{
			name:      "your_device",
			principal: deviceTestPrincipal(testDeviceKey(0x44)),
		},
		{
			name:      "external_tailscale",
			principal: kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionTailscale, Transport: "tsnet"},
		},
		{
			name:      "anonymous",
			principal: kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tcp"},
			wantErr:   true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, apiErr := discover(context.Background(), tc.principal, nil)
			if tc.wantErr {
				if apiErr == nil || apiErr.Status != 403 {
					t.Fatalf("expected 403 refused for %s, got %v", tc.name, apiErr)
				}
				return
			}
			if apiErr != nil {
				t.Fatalf("unexpected error for %s: %v", tc.name, apiErr)
			}
		})
	}
}

func TestMDNSBuildResponsePacksGreedyIDADirectAddrs(t *testing.T) {
	addrs := make([]string, 0, 12)
	for i := 1; i <= 12; i++ {
		addrs = append(addrs, "203.0.113."+string(rune('0'+i/10))+string(rune('0'+i%10))+":51820")
	}
	// Duplicate leading address to check dedup + greedy cap <= 220 bytes.
	addrs = append([]string{addrs[0]}, addrs...)
	pkt, err := buildMDNSResponse(MDNSAdvertisement{
		HostID:          "hostid:mdns-pack",
		Label:           "Pack Mac",
		Port:            8421,
		IrohDirectAddrs: addrs,
	}, []net.IP{net.IPv4(192, 168, 1, 20)})
	if err != nil {
		t.Fatalf("buildMDNSResponse: %v", err)
	}
	var p dnsmessage.Parser
	if _, err := p.Start(pkt); err != nil {
		t.Fatalf("Parser.Start: %v", err)
	}
	if err := p.SkipAllQuestions(); err != nil {
		t.Fatalf("SkipAllQuestions: %v", err)
	}
	if err := p.SkipAllAnswers(); err != nil {
		t.Fatalf("SkipAllAnswers: %v", err)
	}
	if err := p.SkipAllAuthorities(); err != nil {
		t.Fatalf("SkipAllAuthorities: %v", err)
	}
	var ida string
	for {
		hdr, aErr := p.AdditionalHeader()
		if aErr == dnsmessage.ErrSectionDone {
			break
		}
		if aErr != nil {
			t.Fatalf("AdditionalHeader: %v", aErr)
		}
		if hdr.Type == dnsmessage.TypeTXT {
			txt, tErr := p.TXTResource()
			if tErr != nil {
				t.Fatalf("TXTResource: %v", tErr)
			}
			for _, s := range txt.TXT {
				if strings.HasPrefix(s, "ida=") {
					ida = strings.TrimPrefix(s, "ida=")
				}
			}
		} else {
			_ = p.SkipAdditional()
		}
	}
	if ida == "" || len(ida) > 220 {
		t.Fatalf("expected non-empty greedy ida <= 220 bytes, got len=%d %q", len(ida), ida)
	}
	if !strings.Contains(ida, "203.0.113.01:51820") || strings.Contains(ida, "203.0.113.12:51820") {
		t.Fatalf("unexpected packed ida contents: %q", ida)
	}
}

// Nearby is every device found that is not one of the user's devices; a
// removed device the account still shows is offered back without a code.
func TestHostDiscoveryShowsNearbyDevicesNotInTheList(t *testing.T) {
	s := managementServer(t)
	member := testTailnetPeer("hostid:member", "game", "a1", "100.64.0.11")
	stranger := testTailnetPeer("hostid:stranger", "office-mac", "a2", "100.64.0.12")
	s.transports.tailnet.(*fakeTailnet).discoverPeers = func(context.Context) ([]kongproto.DiscoveredHost, error) {
		return []kongproto.DiscoveredHost{member, stranger}, nil
	}
	list := s.devicesList()
	list.add(member.IrohEndpointID, "game", "macos", kongproto.DeviceAddedNearby)

	removedKey := strings.Repeat("a3", 32)
	removedCard := kongproto.NodeCard{Version: kongproto.NodeCardVersion, HostID: "hostid:removed", Label: "studio",
		Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: removedKey}}}
	list.addByAccount(removedKey, "studio", "macos", kongproto.DeviceAddedICloud)
	if _, err := list.remove(removedKey); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.transports.hosts.put(kongproto.HostRecord{
		ID: "icloud:hostid:removed", HostID: "hostid:removed", Label: "studio", Source: "icloud", RegistryManaged: true,
		Endpoints: []string{kongproto.FormatIrohP2PEndpoint(removedKey)}, Card: &removedCard,
	}); err != nil {
		t.Fatal(err)
	}

	s.mu.Lock()
	discover := s.goMethods["hosts.discover"].handler
	s.mu.Unlock()
	out, apiErr := discover(context.Background(), localTestPrincipal(), nil)
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	byHost := map[string]kongproto.DiscoveredHost{}
	for _, h := range out.(kongproto.HostsDiscoverOutput).Hosts {
		byHost[h.HostID] = h
	}
	if _, ok := byHost["hostid:member"]; ok {
		t.Fatal("one of the user's devices is listed as nearby")
	}
	if h, ok := byHost["hostid:stranger"]; !ok || h.Vouched {
		t.Fatalf("a device that needs a code = %+v (found %v)", h, ok)
	}
	if h, ok := byHost["hostid:removed"]; !ok || !h.Vouched || h.Source != "icloud" {
		t.Fatalf("a removed iCloud device = %+v (found %v)", h, ok)
	}
}
