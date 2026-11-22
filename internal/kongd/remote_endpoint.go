package kongd

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

var ErrInvalidRemoteEndpoint = errors.New("invalid remote Kong server address")

// IsIrohEndpointID reports whether raw is a 64-character hexadecimal Ed25519 Iroh EndpointId.
func IsIrohEndpointID(raw string) bool {
	s := strings.TrimSpace(raw)
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// FormatIrohP2PEndpoint converts a 64-hex Iroh EndpointId into a canonical "p2p://<hex64>" URI.
func FormatIrohP2PEndpoint(endpointID string) string {
	id := strings.ToLower(strings.TrimSpace(endpointID))
	if !IsIrohEndpointID(id) {
		return ""
	}
	return "p2p://" + id
}

// FormatP2PEndpoint converts a host ID ("hostid:<hex>") or 64-hex Iroh EndpointId into a canonical "p2p://..." URI.
func FormatP2PEndpoint(hostID string) string {
	id := strings.TrimSpace(hostID)
	if IsIrohEndpointID(id) {
		return "p2p://" + strings.ToLower(id)
	}
	id = strings.TrimPrefix(id, "hostid:")
	if id == "" {
		return ""
	}
	return "p2p://" + id
}

// ParseP2PTarget extracts either an Iroh EndpointId (64-hex) or a legacy HostID ("hostid:<hex>")
// from a "p2p://..." endpoint.
func ParseP2PTarget(endpoint string) (irohID string, legacyHostID string, ok bool) {
	ep := strings.TrimSpace(endpoint)
	if !strings.HasPrefix(ep, "p2p://") {
		return "", "", false
	}
	rest := strings.TrimRight(strings.TrimSpace(strings.TrimPrefix(ep, "p2p://")), "/")
	if rest == "" || strings.ContainsAny(rest, " /?#") {
		return "", "", false
	}
	if IsIrohEndpointID(rest) {
		return strings.ToLower(rest), "", true
	}
	if strings.HasPrefix(rest, "hostid:") {
		return "", rest, true
	}
	return "", "hostid:" + rest, true
}

// ParseP2PEndpoint extracts the canonical target identifier from a "p2p://..." endpoint.
// For 64-hex Iroh endpoints it returns the lowercase 64-hex EndpointId; for legacy host IDs
// it returns "hostid:<hex>".
func ParseP2PEndpoint(endpoint string) (string, bool) {
	irohID, legacyHID, ok := ParseP2PTarget(endpoint)
	if !ok {
		return "", false
	}
	if irohID != "" {
		return irohID, true
	}
	return legacyHID, true
}

// FormatRelayEndpoint converts a host ID into the stable logical relay endpoint.
// The relay server coordinates and credentials are kept separately in the host secret.
func FormatRelayEndpoint(hostID string) string {
	id := strings.TrimSpace(hostID)
	id = strings.TrimPrefix(id, "hostid:")
	if id == "" {
		return ""
	}
	return "relay://" + id
}

// ParseRelayEndpoint extracts the canonical host identity from a logical relay endpoint.
func ParseRelayEndpoint(endpoint string) (string, bool) {
	ep := strings.TrimSpace(endpoint)
	if !strings.HasPrefix(ep, "relay://") {
		return "", false
	}
	rest := strings.TrimRight(strings.TrimSpace(strings.TrimPrefix(ep, "relay://")), "/")
	if rest == "" || strings.ContainsAny(rest, " /?#") {
		return "", false
	}
	if strings.HasPrefix(rest, "hostid:") {
		return rest, true
	}
	return "hostid:" + rest, true
}

// EndpointCarriesEncryption reports whether an endpoint uses an encrypted
// transport (TLS, Iroh P2P, Kong Relay, SSH, Tailscale, or local Unix socket).
func EndpointCarriesEncryption(endpoint string) bool {
	ep := strings.ToLower(strings.TrimSpace(endpoint))
	switch {
	case ep == "":
		return false
	case strings.HasPrefix(ep, "wss://"), strings.HasPrefix(ep, "https://"),
		strings.HasPrefix(ep, "p2p://"), strings.HasPrefix(ep, "relay://"),
		strings.HasPrefix(ep, "ssh://"), strings.HasPrefix(ep, "unix://"),
		strings.HasPrefix(ep, "tailscale://"), strings.HasPrefix(ep, "tsnet://"):
		return true
	default:
		return false
	}
}

// ValidateRemoteEndpoint checks the direct network transports supported on mobile and desktop.
func ValidateRemoteEndpoint(endpoint string) error {
	if _, ok := ParseP2PEndpoint(endpoint); ok {
		return nil
	}
	if _, ok := ParseRelayEndpoint(endpoint); ok {
		return nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return ErrInvalidRemoteEndpoint
	}
	switch u.Scheme {
	case "https", "wss", "http", "ws", "tcp":
		return nil
	default:
		return ErrInvalidRemoteEndpoint
	}
}

// TransportForEndpoint returns the stable connection-method name used by the
// device registry and local transport selections.
func TransportForEndpoint(endpoint string) string {
	ep := strings.ToLower(strings.TrimSpace(endpoint))
	switch {
	case strings.HasPrefix(ep, "unix://"):
		return "local"
	case strings.HasPrefix(ep, "ssh://"):
		return "ssh"
	case strings.HasPrefix(ep, "p2p://"):
		return "p2p"
	case strings.HasPrefix(ep, "relay://"):
		return "relay"
	case strings.HasPrefix(ep, "tailnet://"), strings.HasPrefix(ep, "tailnet-serve://"):
		return "tailscale"
	case strings.HasPrefix(ep, "https://"), strings.HasPrefix(ep, "wss://"):
		u, err := url.Parse(ep)
		if err != nil {
			return "https"
		}
		host := strings.ToLower(strings.Trim(u.Hostname(), "[]"))
		if host == "ts.net" ||
			strings.HasSuffix(host, ".ts.net") ||
			strings.Contains(host, ".ts.") ||
			strings.HasSuffix(host, ".tailscale.net") ||
			strings.Contains(host, ".tailnet.") ||
			strings.HasSuffix(host, ".local") {
			if strings.HasSuffix(host, ".local") {
				return "lan"
			}
			return "tailscale"
		}
		if idx := strings.IndexByte(host, '%'); idx > 0 {
			host = host[:idx]
		}
		if ip := net.ParseIP(host); ip != nil {
			if ip4 := ip.To4(); ip4 != nil && ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
				return "tailscale"
			}
			if ip16 := ip.To16(); ip16 != nil &&
				ip16[0] == 0xfd &&
				ip16[1] == 0x7a &&
				ip16[2] == 0x11 &&
				ip16[3] == 0x5c &&
				ip16[4] == 0xa1 &&
				ip16[5] == 0xe0 {
				return "tailscale"
			}
			if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
				return "lan"
			}
		}
		return "https"
	default:
		if strings.Contains(ep, ".ts.net") {
			return "tailscale"
		}
		return "tcp"
	}
}

// NormalizeTransportSelections removes duplicates and unsupported values while
// preserving the order in which the user selected each connection method.
func NormalizeTransportSelections(in []string) []string {
	out := make([]string, 0, len(in))
	for _, raw := range in {
		transport := strings.ToLower(strings.TrimSpace(raw))
		switch transport {
		case "lan", "tailscale", "p2p", "relay", "ssh", "https", "tcp", "local":
			out = appendUniqueString(out, transport)
		}
	}
	return out
}

func transportsForEndpoints(endpoints []string) []string {
	out := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		out = appendUniqueString(out, TransportForEndpoint(endpoint))
	}
	return out
}

// EndpointsForTransports returns the advertised endpoints belonging to the
// caller's explicit transport selections.
func EndpointsForTransports(endpoints, selections []string) []string {
	normalized := NormalizeTransportSelections(selections)
	if len(normalized) == 0 {
		return nil
	}
	selected := make(map[string]struct{}, len(normalized))
	for _, transport := range normalized {
		selected[transport] = struct{}{}
	}
	out := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		if _, ok := selected[TransportForEndpoint(endpoint)]; ok {
			out = appendUniqueString(out, endpoint)
		}
	}
	return out
}

// TransportTier groups transport kinds into staggered dial tiers shared by desktop,
// mobile, and CLI clients:
//   - Tier 0: local / LAN (zero-cost, lowest latency, dialed immediately)
//   - Tier 1: cross-network direct/hybrid (Tailscale, Iroh P2P, public HTTPS/TCP)
//   - Tier 2: fallback / ops tunnels (self-hosted Kong Relay, SSH)
func TransportTier(transport string) int {
	switch strings.ToLower(strings.TrimSpace(transport)) {
	case "local", "lan":
		return 0
	case "tailscale", "p2p", "https", "tcp":
		return 1
	case "relay", "ssh":
		return 2
	default:
		return 1
	}
}

func transportPreferenceRank(transport string) int {
	switch strings.ToLower(strings.TrimSpace(transport)) {
	case "local":
		return 0
	case "lan":
		return 1
	case "tailscale":
		return 2
	case "p2p":
		return 3
	case "https":
		return 4
	case "tcp":
		return 5
	case "relay":
		return 6
	case "ssh":
		return 7
	default:
		return 8
	}
}

// SortEndpointsByPreference returns a deduplicated copy of endpoints ordered from
// lowest-cost / lowest-latency transport to fallback transports, preserving relative
// order within the same transport kind.
func SortEndpointsByPreference(endpoints []string) []string {
	dedup := make([]string, 0, len(endpoints))
	for _, raw := range endpoints {
		ep := strings.TrimSpace(raw)
		if ep == "" {
			continue
		}
		dedup = appendUniqueString(dedup, ep)
	}
	// Stable insertion sort (endpoints has <= 16 entries).
	for i := 1; i < len(dedup); i++ {
		cur := dedup[i]
		curRank := transportPreferenceRank(TransportForEndpoint(cur))
		j := i - 1
		for j >= 0 && transportPreferenceRank(TransportForEndpoint(dedup[j])) > curRank {
			dedup[j+1] = dedup[j]
			j--
		}
		dedup[j+1] = cur
	}
	return dedup
}
