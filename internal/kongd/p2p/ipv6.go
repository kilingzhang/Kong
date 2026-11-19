package p2p

import (
	"net"
	"sort"
	"strings"
)

// IsVirtualOrNonP2PInterface filters out virtual bridges, tunnels, containers, and Apple AWDL/anpi links.
func IsVirtualOrNonP2PInterface(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return true
	}
	for _, prefix := range []string{
		"lo", "utun", "ipsec", "gif", "stf",
		"bridge", "vmenet", "anpi", "ap", "awdl", "llw", "feth", "pktap", "xhc", "p2p",
		"docker", "br-", "veth", "virbr", "vmnet", "vboxnet", "podman",
		"cni", "flannel", "cali", "cilium", "kube",
		"tailscale", "wg", "zt", "tun", "tap", "ppp", "colima", "orb",
	} {
		if strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}

// IsGlobalUnicastIPv6 returns true only for routable global unicast IPv6 (2000::/3),
// excluding loopback, link-local (fe80::/10), ULA/private (fc00::/7 including Tailscale fd7a::),
// multicast, and IPv4-mapped addresses.
func IsGlobalUnicastIPv6(ip net.IP) bool {
	if ip == nil || ip.To4() != nil {
		return false
	}
	ip16 := ip.To16()
	if len(ip16) != net.IPv6len {
		return false
	}
	if ip16.IsLoopback() || ip16.IsLinkLocalUnicast() || ip16.IsLinkLocalMulticast() || ip16.IsMulticast() || ip16.IsUnspecified() {
		return false
	}
	// Exclude ULA fc00::/7 (including Tailscale fd7a:115c:a1e0::/48)
	if ip16[0]&0xfe == 0xfc {
		return false
	}
	// Global unicast 2000::/3
	return ip16[0]&0xe0 == 0x20
}

// EnumerateGlobalIPv6s returns sorted routable global IPv6 addresses bound on physical network interfaces.
func EnumerateGlobalIPv6s() []net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var ips []net.IP
	seen := make(map[string]struct{})
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagPointToPoint != 0 {
			continue
		}
		if IsVirtualOrNonP2PInterface(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, raw := range addrs {
			var ip net.IP
			switch v := raw.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if !IsGlobalUnicastIPv6(ip) {
				continue
			}
			key := ip.String()
			if _, ok := seen[key]; !ok {
				seen[key] = struct{}{}
				ips = append(ips, append(net.IP(nil), ip.To16()...))
			}
		}
	}
	sort.Slice(ips, func(i, j int) bool { return ips[i].String() < ips[j].String() })
	return ips
}

// EnumeratePrivateLANIPv4s returns physical LAN IPv4 addresses (excluding virtual bridges and 192.168.64.0/23).
func EnumeratePrivateLANIPv4s() []net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var ips []net.IP
	seen := make(map[string]struct{})
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagPointToPoint != 0 {
			continue
		}
		if IsVirtualOrNonP2PInterface(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, raw := range addrs {
			var ip net.IP
			switch v := raw.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			ip4 := ip.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsMulticast() {
				continue
			}
			if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
				continue
			}
			if ip4[0] == 192 && ip4[1] == 168 && (ip4[2] == 64 || ip4[2] == 65) {
				continue
			}
			isPriv := ip4[0] == 10 || (ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31) || (ip4[0] == 192 && ip4[1] == 168)
			if !isPriv {
				continue
			}
			key := ip4.String()
			if _, ok := seen[key]; !ok {
				seen[key] = struct{}{}
				ips = append(ips, append(net.IP(nil), ip4...))
			}
		}
	}
	sort.Slice(ips, func(i, j int) bool { return ips[i].String() < ips[j].String() })
	return ips
}
