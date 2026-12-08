//go:build !kong_core && !kong_no_tailscale

package kongd

import (
	"net"
	"testing"
)

func TestSmallMTUInterfacesMatch(t *testing.T) {
	const needed = 1360
	ifaces := []net.Interface{
		{Name: "utun3", MTU: 1000, Flags: net.FlagUp | net.FlagPointToPoint | net.FlagMulticast | net.FlagRunning},
		{Name: "en0", MTU: 1500, Flags: net.FlagUp | net.FlagBroadcast | net.FlagMulticast | net.FlagRunning},
		{Name: "eth0", MTU: 1280, Flags: net.FlagUp | net.FlagBroadcast | net.FlagMulticast | net.FlagRunning},
		{Name: "lo0", MTU: 16384, Flags: net.FlagUp | net.FlagLoopback | net.FlagRunning},
		{Name: "ppp0", MTU: 1400, Flags: net.FlagUp | net.FlagPointToPoint | net.FlagMulticast},
		{Name: "en5", MTU: 1200, Flags: net.FlagBroadcast | net.FlagMulticast},
		{Name: "en6", MTU: 0, Flags: net.FlagUp | net.FlagBroadcast},
		{Name: "en7", MTU: needed, Flags: net.FlagUp | net.FlagBroadcast},
		{Name: "en8", MTU: needed - 1, Flags: net.FlagUp | net.FlagBroadcast},
		// Tailscale's adapter on Windows: not point-to-point, MTU 1280.
		{Name: "Tailscale", MTU: 1280, Flags: net.FlagUp | net.FlagMulticast | net.FlagRunning},
		{Name: "tailscale6", MTU: 1280, Flags: net.FlagUp | net.FlagMulticast | net.FlagRunning},
	}
	addrs := map[string][]net.Addr{
		"eth0":       {&net.IPNet{IP: net.ParseIP("192.168.64.2"), Mask: net.CIDRMask(24, 32)}},
		"Tailscale":  {&net.IPNet{IP: net.ParseIP("100.101.102.103"), Mask: net.CIDRMask(32, 32)}},
		"tailscale6": {&net.IPNet{IP: net.ParseIP("fd7a:115c:a1e0::1234"), Mask: net.CIDRMask(128, 128)}},
	}

	var got []string
	for _, iface := range smallMTUInterfaces(ifaces, needed, func(i net.Interface) []net.Addr { return addrs[i.Name] }) {
		got = append(got, iface.Name)
	}
	want := []string{"eth0", "en8"}
	if len(got) != len(want) {
		t.Fatalf("smallMTUInterfaces names = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("smallMTUInterfaces names = %v, want %v", got, want)
		}
	}
}

func TestSmallMTURecommendedMTU(t *testing.T) {
	cases := []struct {
		name string
		mtus []int
		want int
	}{
		{name: "container default", mtus: []int{1280}, want: 1200},
		{name: "smallest wins", mtus: []int{1350, 1300, 1340}, want: 1220},
		{name: "floor at Tailscale minimum", mtus: []int{1000}, want: 1200},
		{name: "no interfaces", mtus: nil, want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ifaces := make([]net.Interface, 0, len(tc.mtus))
			for _, mtu := range tc.mtus {
				ifaces = append(ifaces, net.Interface{MTU: mtu})
			}
			if got := smallMTURecommendedMTU(ifaces); got != tc.want {
				t.Fatalf("smallMTURecommendedMTU(%v) = %d, want %d", tc.mtus, got, tc.want)
			}
		})
	}
}
