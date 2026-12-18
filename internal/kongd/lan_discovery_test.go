package kongd

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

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
	if got.HostID != "host-mdns-1" || got.Label != "Studio Mac" || got.IrohEndpointID != key || got.Source != "lan" {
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
