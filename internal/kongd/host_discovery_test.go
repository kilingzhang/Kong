package kongd

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestHostDiscoveryAllowsSlowTailscaleProbe(t *testing.T) {
	s := managementServer(t)
	fake := s.tailnet.(*fakeTailnet)
	fake.discoverPeers = func(ctx context.Context) ([]DiscoveredHost, error) {
		select {
		case <-time.After(time.Second):
			return []DiscoveredHost{{
				HostID:    "hostid:slow-tailscale",
				Label:     "kong-dev-remote",
				Endpoints: []string{"https://kong-dev-remote.ts.example"},
				Source:    "tailscale",
			}}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	s.mu.Lock()
	discover := s.goMethods["hosts.discover"].handler
	s.mu.Unlock()
	out, apiErr := discover(context.Background(), Principal{Kind: "internal", Transport: "internal"}, nil)
	if apiErr != nil {
		t.Fatalf("hosts.discover: %v", apiErr)
	}
	result := out.(HostsDiscoverOutput)
	if len(result.Hosts) != 1 || result.Hosts[0].HostID != "hostid:slow-tailscale" {
		t.Fatalf("slow Tailscale result was lost: %+v", result.Hosts)
	}
}

func TestHostDiscoveryTailscaleFailureDoesNotCancelLAN(t *testing.T) {
	s := managementServer(t)
	fake := s.tailnet.(*fakeTailnet)
	fake.discoverPeers = func(context.Context) ([]DiscoveredHost, error) {
		return nil, context.DeadlineExceeded
	}
	responder, err := newMDNSResponder("127.0.0.1:0")
	if err != nil {
		t.Fatalf("newMDNSResponder: %v", err)
	}
	defer responder.Close()
	responder.Update(MDNSAdvertisement{
		HostID: "hostid:lan-only",
		Label:  "LAN only",
		Port:   8421,
		IPv4s:  []net.IP{net.IPv4(192, 168, 32, 28)},
	})
	s.cfg.MDNSDiscoverAddr = responder.Addr()

	s.mu.Lock()
	discover := s.goMethods["hosts.discover"].handler
	s.mu.Unlock()
	out, apiErr := discover(context.Background(), Principal{Kind: "internal", Transport: "internal"}, nil)
	if apiErr != nil {
		t.Fatalf("hosts.discover: %v", apiErr)
	}
	result := out.(HostsDiscoverOutput)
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
		principal Principal
		wantErr   bool
	}{
		{
			name:      "external_paired_bearer",
			principal: Principal{Kind: PrincipalKindExternal, Admission: AdmissionPairedBearer, Transport: "lan", PairedClientID: "c1"},
		},
		{
			name:      "external_tailscale",
			principal: Principal{Kind: PrincipalKindExternal, Admission: AdmissionTailscale, Transport: "tsnet"},
		},
		{
			name:      "anonymous",
			principal: Principal{Kind: "anonymous", Admission: AdmissionAnonymous, Transport: "tcp"},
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
