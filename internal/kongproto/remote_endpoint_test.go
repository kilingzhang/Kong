package kongproto

import (
	"reflect"
	"testing"
)

func TestEndpointsForTransportsRequiresExplicitSelection(t *testing.T) {
	endpoints := []string{
		"https://10.0.0.8:8421",
		"https://studio.tail.ts.net",
		"p2p://hostid:peer",
	}
	if got := EndpointsForTransports(endpoints, nil); got != nil {
		t.Fatalf("empty selection returned %v, want nil", got)
	}
	if got, want := EndpointsForTransports(endpoints, []string{"tailscale"}), []string{"https://studio.tail.ts.net"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tailscale endpoints = %v, want %v", got, want)
	}
	if got, want := EndpointsForTransports(endpoints, []string{"lan", "p2p", "lan"}), []string{"https://10.0.0.8:8421", "p2p://hostid:peer"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("selected endpoints = %v, want %v", got, want)
	}
}

func TestTransportForEndpointRecognizesTailscaleCGNATAndRelay(t *testing.T) {
	tests := []struct {
		endpoint string
		want     string
	}{
		{"https://100.64.0.3:8421", "tailscale"},
		{"https://100.127.255.254:8421", "tailscale"},
		{"https://100.128.0.1:8421", "https"},
		{"https://[fd7a:115c:a1e0::3]:8421", "tailscale"},
		{"relay://hostid:peer", "relay"},
		{"p2p://hostid:peer", "p2p"},
	}
	for _, tt := range tests {
		if got := TransportForEndpoint(tt.endpoint); got != tt.want {
			t.Errorf("TransportForEndpoint(%q) = %q, want %q", tt.endpoint, got, tt.want)
		}
	}
}

func TestHostInSubnetRoutes(t *testing.T) {
	routes := []string{"192.168.50.0/24", "fd00:1::/64", "not-a-prefix"}
	tests := []struct {
		host string
		want bool
	}{
		{"192.168.50.20", true},
		{"192.168.51.20", false},
		{"fd00:1::5", true},
		{"[fd00:1::5]", true},
		{"fd00:2::5", false},
		{"nas.example.com", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := HostInSubnetRoutes(tt.host, routes); got != tt.want {
			t.Errorf("HostInSubnetRoutes(%q) = %v, want %v", tt.host, got, tt.want)
		}
	}
	if HostInSubnetRoutes("192.168.50.20", nil) {
		t.Fatal("empty routes matched")
	}
}

func TestRelayEndpointRoundTripAndExplicitSelection(t *testing.T) {
	const hostID = "hostid:0123456789abcdef"
	endpoint := FormatRelayEndpoint(hostID)
	if endpoint != "relay://0123456789abcdef" {
		t.Fatalf("FormatRelayEndpoint = %q", endpoint)
	}
	parsed, ok := ParseRelayEndpoint(endpoint)
	if !ok || parsed != hostID {
		t.Fatalf("ParseRelayEndpoint(%q) = (%q, %v)", endpoint, parsed, ok)
	}
	if err := ValidateRemoteEndpoint(endpoint); err != nil {
		t.Fatalf("ValidateRemoteEndpoint(%q): %v", endpoint, err)
	}
	got := EndpointsForTransports(
		[]string{"https://100.64.0.3:8421", "p2p://hostid:peer", endpoint},
		[]string{"relay"},
	)
	if !reflect.DeepEqual(got, []string{endpoint}) {
		t.Fatalf("relay selection = %v, want only %q", got, endpoint)
	}
}
