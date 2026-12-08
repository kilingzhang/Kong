//go:build !ios && !android

package kongd

import (
	"net"
	"net/netip"
	"sort"

	"kong/internal/kongproto"
)

func isTailscaleIP(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	return ok && kongproto.IsTailnetAddr(a.Unmap())
}

// isVirtualBridgeIPv4 excludes host-only VM and container subnets that other
// machines cannot reach (Apple Virtualization 192.168.64.0/24, Docker
// Desktop, OrbStack and Lima 192.168.65.0/24).
func isVirtualBridgeIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	return ip4 != nil && ip4[0] == 192 && ip4[1] == 168 && (ip4[2] == 64 || ip4[2] == 65)
}

func isPrivateLANIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsMulticast() || isTailscaleIP(ip4) {
		return false
	}
	return ip4.IsPrivate()
}

type lanIPv4Address struct {
	iface  string
	prefix netip.Prefix // address plus the interface's prefix length
}

// lanIPv4Inventory lists this machine's private IPv4 addresses on physical
// interfaces.
func lanIPv4Inventory() []lanIPv4Address {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var addresses []lanIPv4Address
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagPointToPoint != 0 {
			continue
		}
		if kongproto.IsVirtualOrNonLANInterface(iface.Name) {
			continue
		}
		ifAddrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, raw := range ifAddrs {
			var ip net.IP
			bits := 32
			switch v := raw.(type) {
			case *net.IPNet:
				ip = v.IP
				bits, _ = v.Mask.Size()
			case *net.IPAddr:
				ip = v.IP
			}
			if bits < 1 || bits > 32 || !isPrivateLANIPv4(ip) || isVirtualBridgeIPv4(ip) {
				continue
			}
			addr, _ := netip.AddrFromSlice(ip.To4())
			addresses = append(addresses, lanIPv4Address{iface.Name, netip.PrefixFrom(addr, bits)})
		}
	}
	return addresses
}

func enumerateLANIPv4s() []net.IP {
	var ips []net.IP
	seen := make(map[netip.Addr]struct{})
	for _, entry := range lanIPv4Inventory() {
		ip := entry.prefix.Addr()
		if _, ok := seen[ip]; !ok {
			seen[ip] = struct{}{}
			ips = append(ips, ip.AsSlice())
		}
	}
	sort.Slice(ips, func(i, j int) bool { return ips[i].String() < ips[j].String() })
	return ips
}
