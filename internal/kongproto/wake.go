package kongproto

import (
	"net"
	"strings"
)

// SharedWakeTargets are the interfaces in targets that a computer with the
// interfaces in local can wake: both are on the same IPv4 network, which is as
// far as a wake-on-LAN packet goes.
func SharedWakeTargets(local, targets []WOLTarget) []WOLTarget {
	here := make(map[string]bool, len(local))
	for _, t := range local {
		if network := wakeNetwork(t.Broadcast); network != "" {
			here[network] = true
		}
	}
	var out []WOLTarget
	for _, t := range targets {
		if network := wakeNetwork(t.Broadcast); here[network] {
			out = append(out, WOLTarget{
				MAC:       strings.ToLower(strings.TrimSpace(t.MAC)),
				Broadcast: network,
				Interface: strings.TrimSpace(t.Interface),
			})
		}
	}
	return out
}

// wakeNetwork is a network's own broadcast address, or "" for the address that
// every network answers to, which tells no two of them apart.
func wakeNetwork(broadcast string) string {
	ip := net.ParseIP(strings.TrimSpace(broadcast)).To4()
	if ip == nil || ip.Equal(net.IPv4bcast) || ip.IsUnspecified() || ip.IsLoopback() {
		return ""
	}
	return ip.String()
}
