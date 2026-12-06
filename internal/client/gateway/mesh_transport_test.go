package gateway

import (
	"testing"

	"kong/internal/kongproto"
)

func TestSubnetRoutedPrivateEndpointIsTailscale(t *testing.T) {
	tests := []struct {
		endpoint string
		routes   []string
		want     string
	}{
		{"https://192.168.50.20:8421", []string{"192.168.50.0/24", "fd00:1::/64"}, "tailscale"},
		{"https://[fd00:1::5]:8421", []string{"192.168.50.0/24", "fd00:1::/64"}, "tailscale"},
		{"https://192.168.51.20:8421", []string{"192.168.50.0/24", "fd00:1::/64"}, "lan"},
		{"https://192.168.50.20:8421", nil, "lan"},
	}
	for _, tt := range tests {
		net := kongproto.NetworkStatus{SubnetRoutes: tt.routes}
		if got := ClassifyEndpointTransportWithNetwork(tt.endpoint, net); got != tt.want {
			t.Errorf("ClassifyEndpointTransportWithNetwork(%q) = %q, want %q", tt.endpoint, got, tt.want)
		}
	}
}

func TestSubnetRoutesDoNotOverridePublicOrTailnetAddresses(t *testing.T) {
	localNet := kongproto.NetworkStatus{
		DNSName:      "studio.tail1234.ts.net",
		SubnetRoutes: []string{"192.168.50.0/24"},
	}
	tests := []struct {
		endpoint string
		want     string
	}{
		{"https://100.64.0.3:8421", "tailscale"},
		{"https://studio.tail1234.ts.net:8421", "tailscale"},
		{"https://nas.example.com:8421", "https"},
		{"ssh://192.168.50.20:22", "ssh"},
	}
	for _, tt := range tests {
		if got := ClassifyEndpointTransportWithNetwork(tt.endpoint, localNet); got != tt.want {
			t.Errorf("ClassifyEndpointTransportWithNetwork(%q) = %q, want %q", tt.endpoint, got, tt.want)
		}
	}
}

func TestBuildInitialRouteStatesMarksSubnetRoutedEndpoints(t *testing.T) {
	localNet := kongproto.NetworkStatus{SubnetRoutes: []string{"192.168.50.0/24"}}
	routes := BuildInitialRouteStates([]string{
		"https://192.168.50.20:8421",
		"https://192.168.60.20:8421",
		"https://100.64.0.3:8421",
	}, localNet)
	if len(routes) != 3 {
		t.Fatalf("routes = %d, want 3", len(routes))
	}
	if !routes[0].SubnetRouted || routes[0].Transport != "tailscale" {
		t.Fatalf("subnet route = %+v, want tailscale with SubnetRouted", routes[0])
	}
	if routes[1].SubnetRouted || routes[1].Transport != "lan" {
		t.Fatalf("local route = %+v, want lan without SubnetRouted", routes[1])
	}
	if routes[2].SubnetRouted || routes[2].Transport != "tailscale" {
		t.Fatalf("tailnet route = %+v, want tailscale without SubnetRouted", routes[2])
	}
}

func TestHostTailnetSubnetRoutedRespectsActiveTransport(t *testing.T) {
	g := &Manager{
		srv: &ServerRuntime{
			Status: kongproto.ServerStatus{
				Network: kongproto.NetworkStatus{
					SubnetRoutes: []string{"192.168.50.0/24"},
				},
			},
		},
	}
	rec := kongproto.HostRecord{Endpoints: []string{"https://192.168.50.20:8421"}}
	tests := []struct {
		name       string
		conn       ServerConnState
		wantKind   string
		wantSubnet bool
	}{
		{
			name: "connected via lan channel subnet route",
			conn: ServerConnState{
				Connected:      true,
				TransportKind:  "lan",
				ActiveEndpoint: "https://192.168.50.20:8421",
			},
			wantKind:   "tailscale",
			wantSubnet: true,
		},
		{
			name: "connected via p2p ignores subnet endpoint fallback",
			conn: ServerConnState{
				Connected:     true,
				TransportKind: "p2p",
			},
			wantKind:   "p2p",
			wantSubnet: false,
		},
		{
			name: "connected via direct tailscale empty active endpoint",
			conn: ServerConnState{
				Connected:     true,
				TransportKind: "tailscale",
			},
			wantKind:   "tailscale",
			wantSubnet: false,
		},
		{
			name: "connected via direct tailscale ip",
			conn: ServerConnState{
				Connected:      true,
				TransportKind:  "tailscale",
				ActiveEndpoint: "https://100.64.0.3:8421",
			},
			wantKind:   "tailscale",
			wantSubnet: false,
		},
		{
			name: "connected via relay with subnet active endpoint",
			conn: ServerConnState{
				Connected:      true,
				ActiveEndpoint: "https://192.168.50.20:8421",
				Status: kongproto.ServerStatus{
					You: &kongproto.Principal{Transport: "relay"},
				},
			},
			wantKind:   "relay",
			wantSubnet: false,
		},
		{
			name: "disconnected falls back to first endpoint",
			conn: ServerConnState{
				Connected: false,
			},
			wantKind:   "tailscale",
			wantSubnet: true,
		},
		{
			name: "disconnected lan upgrades to subnet tailscale",
			conn: ServerConnState{
				Connected:     false,
				TransportKind: "lan",
			},
			wantKind:   "tailscale",
			wantSubnet: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := g.HostTransportKind(rec, tt.conn); got != tt.wantKind {
				t.Fatalf("HostTransportKind() = %q, want %q", got, tt.wantKind)
			}
			if got := g.HostTailnetSubnetRouted(rec, tt.conn); got != tt.wantSubnet {
				t.Fatalf("HostTailnetSubnetRouted() = %v, want %v", got, tt.wantSubnet)
			}
		})
	}
}
