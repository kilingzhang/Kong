package kongproto

import "strings"

func IsVirtualOrNonLANInterface(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return true
	}
	for _, prefix := range []string{
		"lo", "utun", "ipsec", "gif", "stf",
		"bridge", "vmenet", "vethernet", "anpi", "ap", "awdl", "llw", "feth", "pktap", "xhc", "p2p",
		"docker", "br-", "veth", "virbr", "vmnet", "vmware", "vboxnet", "virtualbox", "podman", "hyper-v",
		"cni", "flannel", "cali", "cilium", "kube",
		"tailscale", "wg", "wireguard", "wintun", "zt", "tun", "tap", "ppp", "colima", "orb",
		"isatap", "teredo", "npcap",
	} {
		if strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}

func AppendUniqueString(list []string, item string) []string {
	for _, existing := range list {
		if existing == item {
			return list
		}
	}
	return append(list, item)
}

func UniqueTrimmedStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
