package kongproto

import (
	"encoding/hex"
	"net/netip"
	"strings"
)

const tlsFingerprintPrefix = "sha256:"

// NormalizeTLSFingerprint validates and normalizes a "sha256:<64-hex>" fingerprint string.
func NormalizeTLSFingerprint(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", true
	}
	if !strings.HasPrefix(s, tlsFingerprintPrefix) {
		return "", false
	}
	hexPart := strings.TrimPrefix(s, tlsFingerprintPrefix)
	if len(hexPart) != 64 {
		return "", false
	}
	if _, err := hex.DecodeString(hexPart); err != nil {
		return "", false
	}
	return s, true
}

var (
	rfc2544FakeIPPrefix = netip.MustParsePrefix("198.18.0.0/15")
	rfc6598CGNATPrefix  = netip.MustParsePrefix("100.64.0.0/10")
)

// IsFakeIPAddress reports whether addr falls inside 198.18.0.0/15 (RFC 2544,
// commonly allocated by Clash/Mihomo/Stash/Surge TUN Fake-IP stacks).
func IsFakeIPAddress(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.Is4() && rfc2544FakeIPPrefix.Contains(addr)
}

func isPublicRoutableAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsLoopback() || addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	if addr.Is4() && (rfc2544FakeIPPrefix.Contains(addr) || rfc6598CGNATPrefix.Contains(addr)) {
		return false
	}
	return true
}

// ClassifyIrohDirectAddrs inspects observed Iroh UDP socket addresses (ip:port)
// to separate globally routable public reflexive addresses from LAN/virtual ones
// and detect Fake-IP TUN interfaces (198.18.0.0/15).
func ClassifyIrohDirectAddrs(addrs []string) (publicAddrs []string, fakeIPTUN bool) {
	seen := make(map[string]struct{}, len(addrs))
	for _, raw := range addrs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		var addr netip.Addr
		if ap, err := netip.ParseAddrPort(trimmed); err == nil {
			addr = ap.Addr()
		} else if ip, err := netip.ParseAddr(trimmed); err == nil {
			addr = ip
		} else {
			continue
		}
		if IsFakeIPAddress(addr) {
			fakeIPTUN = true
			continue
		}
		if isPublicRoutableAddr(addr) {
			if _, dup := seen[trimmed]; !dup {
				seen[trimmed] = struct{}{}
				publicAddrs = append(publicAddrs, trimmed)
			}
		}
	}
	return publicAddrs, fakeIPTUN
}

func isUnpublishableIrohDirectAddr(addr netip.Addr) bool {
	return isUndialableIrohDirectAddr(addr) || addr.Unmap().IsLoopback()
}

func isUndialableIrohDirectAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() {
		return false
	}
	return IsFakeIPAddress(addr) ||
		rfc6598CGNATPrefix.Contains(addr) ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified()
}

func filterIrohDirectAddrs(addrs []string, reject func(netip.Addr) bool) []string {
	cleaned := UniqueTrimmedStrings(addrs)
	if len(cleaned) == 0 {
		return nil
	}
	out := make([]string, 0, len(cleaned))
	for _, raw := range cleaned {
		var addr netip.Addr
		if ap, err := netip.ParseAddrPort(raw); err == nil {
			addr = ap.Addr()
		} else if ip, err := netip.ParseAddr(raw); err == nil {
			addr = ip
		}
		if reject(addr) {
			continue
		}
		out = append(out, raw)
	}
	return out
}

func FilterPublishableIrohDirectAddrs(addrs []string) []string {
	return filterIrohDirectAddrs(addrs, isUnpublishableIrohDirectAddr)
}

// FilterDialableIrohDirectAddrs strips CGNAT, Fake-IP TUN, link-local,
// multicast, and unspecified hints while keeping loopback for local tests.
func FilterDialableIrohDirectAddrs(addrs []string) []string {
	return filterIrohDirectAddrs(addrs, isUndialableIrohDirectAddr)
}
