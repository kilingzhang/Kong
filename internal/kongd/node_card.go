package kongd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/url"
	"strings"
)

const NodeCardVersion = 1

// NodeCard describes a Kong Server's identity, server capabilities, and per-channel reachability.
type NodeCard struct {
	Version      int                 `json:"version"`
	HostID       string              `json:"host_id"`
	Label        string              `json:"label"`
	Platform     string              `json:"platform"`
	TLSFP        string              `json:"tls_fp"`
	Capabilities NodeCapabilities    `json:"capabilities"`
	Channels     NodeChannelManifest `json:"channels"`
	UpdatedAtMs  int64               `json:"updated_at_ms"`
}

// NodeCapabilities describes what server-side features a node supports so clients render matching controls.
type NodeCapabilities struct {
	OS                         string   `json:"os"`
	Arch                       string   `json:"arch"`
	Hostname                   string   `json:"hostname,omitempty"`
	SupportsSSHOutbound        bool     `json:"supports_ssh_outbound"`
	SupportsTailscale          bool     `json:"supports_tailscale"`
	SupportsRemoteDesktop      bool     `json:"supports_remote_desktop"`
	RemoteDesktopEnabled       bool     `json:"remote_desktop_enabled,omitempty"`
	ScreenCaptureReady         bool     `json:"screen_capture_ready,omitempty"`
	AccessibilityReady         bool     `json:"accessibility_ready,omitempty"`
	SupportsResourceProtection bool     `json:"supports_resource_protection"`
	SupportsKongCLI            bool     `json:"supports_kong_cli"`
	SupportsCreationMode       bool     `json:"supports_creation_mode"`
	Features                   []string `json:"features,omitempty"`
}

// NodeChannelManifest records each channel's explicit enabled switch and public connection coordinates.
type NodeChannelManifest struct {
	LAN       LANChannelInfo       `json:"lan"`
	Tailscale TailscaleChannelInfo `json:"tailscale"`
	P2P       P2PChannelInfo       `json:"p2p"`
	Relay     RelayChannelInfo     `json:"relay"`
}

type LANChannelInfo struct {
	Enabled   bool     `json:"enabled"`
	Endpoints []string `json:"endpoints,omitempty"`
}

type TailscaleChannelInfo struct {
	Enabled   bool     `json:"enabled"`
	DNSName   string   `json:"dns_name,omitempty"`
	Endpoints []string `json:"endpoints,omitempty"`
}

type P2PChannelInfo struct {
	Enabled     bool     `json:"enabled"`
	EndpointID  string   `json:"endpoint_id,omitempty"`
	RelayURL    string   `json:"relay_url,omitempty"`
	DirectAddrs []string `json:"direct_addrs,omitempty"`
}

type RelayChannelInfo struct {
	Enabled  bool   `json:"enabled"`
	Endpoint string `json:"endpoint,omitempty"`
}

func platformSlugForGOOS(goos string) string {
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "darwin", "macos":
		return "macos"
	case "linux":
		return "linux"
	case "windows":
		return "windows"
	default:
		return strings.ToLower(strings.TrimSpace(goos))
	}
}

// Normalized returns a cleaned copy of c with canonical fingerprint, deduplicated endpoints, and synced aliases.
func (c NodeCard) Normalized() NodeCard {
	out := c
	if out.Version <= 0 {
		out.Version = NodeCardVersion
	}
	out.HostID = strings.TrimSpace(out.HostID)
	out.Label = strings.TrimSpace(out.Label)
	out.Platform = platformSlugForGOOS(out.Platform)
	if out.Platform == "" && out.Capabilities.OS != "" {
		out.Platform = platformSlugForGOOS(out.Capabilities.OS)
	}
	if fp, ok := NormalizeTLSFingerprint(out.TLSFP); ok {
		out.TLSFP = fp
	} else {
		out.TLSFP = strings.TrimSpace(out.TLSFP)
	}
	if out.Capabilities.SupportsRemoteDesktop || out.Capabilities.RemoteDesktopEnabled {
		out.Capabilities.SupportsRemoteDesktop = true
		out.Capabilities.RemoteDesktopEnabled = true
	}
	out.Channels.LAN.Endpoints = cleanHTTPSChannelEndpoints(out.Channels.LAN.Endpoints)
	out.Channels.Tailscale.DNSName = strings.TrimSuffix(strings.TrimSpace(out.Channels.Tailscale.DNSName), ".")
	out.Channels.Tailscale.Endpoints = cleanHTTPSChannelEndpoints(out.Channels.Tailscale.Endpoints)
	// Re-bucket any Tailscale/Headscale MagicDNS endpoints that were previously
	// placed under LAN (e.g., custom Headscale *.ts.<domain> endpoints).
	if len(out.Channels.LAN.Endpoints) > 0 {
		var keptLAN []string
		for _, ep := range out.Channels.LAN.Endpoints {
			if u, uErr := url.Parse(ep); uErr == nil && isLikelyTailscaleHost(u.Hostname()) {
				out.Channels.Tailscale.Enabled = true
				out.Channels.Tailscale.Endpoints = appendUniqueString(out.Channels.Tailscale.Endpoints, ep)
				if net.ParseIP(u.Hostname()) == nil && out.Channels.Tailscale.DNSName == "" {
					out.Channels.Tailscale.DNSName = u.Hostname()
				}
				continue
			}
			keptLAN = append(keptLAN, ep)
		}
		out.Channels.LAN.Endpoints = keptLAN
		if len(keptLAN) == 0 {
			out.Channels.LAN.Enabled = false
		}
	}
	out.Channels.P2P.EndpointID = strings.ToLower(strings.TrimSpace(out.Channels.P2P.EndpointID))
	out.Channels.P2P.RelayURL = strings.TrimSpace(out.Channels.P2P.RelayURL)
	out.Channels.P2P.DirectAddrs = FilterPublishableIrohDirectAddrs(out.Channels.P2P.DirectAddrs)
	out.Channels.Relay.Endpoint = strings.TrimSpace(out.Channels.Relay.Endpoint)
	if out.Channels.Relay.Enabled && out.Channels.Relay.Endpoint == "" && out.HostID != "" {
		out.Channels.Relay.Endpoint = "relay://" + out.HostID
	}
	return out
}

func cleanHTTPSChannelEndpoints(raw []string) []string {
	var out []string
	for _, ep := range raw {
		ep = strings.TrimSpace(ep)
		if ep == "" {
			continue
		}
		if ValidateRemoteEndpoint(ep) == nil || strings.HasPrefix(ep, "tcp://") {
			out = appendUniqueString(out, ep)
		}
	}
	return out
}

// AllEndpoints returns the ordered list of dialable endpoints across enabled channels.
func (c NodeCard) AllEndpoints() []string {
	norm := c.Normalized()
	var eps []string
	if norm.Channels.LAN.Enabled {
		for _, ep := range norm.Channels.LAN.Endpoints {
			eps = appendUniqueString(eps, ep)
		}
	}
	if norm.Channels.Tailscale.Enabled {
		for _, ep := range norm.Channels.Tailscale.Endpoints {
			eps = appendUniqueString(eps, ep)
		}
	}
	if norm.Channels.P2P.Enabled && IsIrohEndpointID(norm.Channels.P2P.EndpointID) {
		if ep := FormatIrohP2PEndpoint(norm.Channels.P2P.EndpointID); ep != "" {
			eps = appendUniqueString(eps, ep)
		}
	}
	if norm.Channels.Relay.Enabled && norm.Channels.Relay.Endpoint != "" {
		eps = appendUniqueString(eps, norm.Channels.Relay.Endpoint)
	}
	return SortEndpointsByPreference(eps)
}

func (c NodeCard) contentDigest() string {
	cp := c.Normalized()
	cp.UpdatedAtMs = 0
	raw, _ := json.Marshal(cp)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func isLikelyTailscaleHost(host string) bool {
	h := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if h == "" {
		return false
	}
	if ip := net.ParseIP(h); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			return ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127
		}
		return len(ip) == net.IPv6len && ip[0] == 0xfd && ip[1] == 0x7a && ip[2] == 0x11 && ip[3] == 0x5c && ip[4] == 0xa1 && ip[5] == 0xe0
	}
	return h == "ts.net" ||
		strings.HasSuffix(h, ".ts.net") ||
		strings.Contains(h, ".ts.") ||
		strings.HasSuffix(h, ".tailscale.net") ||
		strings.Contains(h, ".tailnet.") ||
		strings.Contains(h, ".tail")
}

// NodeCardFromHostRecord extracts or synthesizes a canonical NodeCard from r.
func NodeCardFromHostRecord(r HostRecord) NodeCard {
	if r.Card != nil && (r.Card.HostID != "" || r.Card.Label != "" ||
		len(r.Card.Channels.LAN.Endpoints) > 0 ||
		len(r.Card.Channels.Tailscale.Endpoints) > 0 ||
		r.Card.Channels.P2P.EndpointID != "" ||
		r.Card.Channels.Relay.Endpoint != "") {
		cp := *r.Card
		if cp.HostID == "" {
			cp.HostID = r.HostID
		}
		if cp.Label == "" {
			cp.Label = r.Label
		}
		if cp.TLSFP == "" {
			cp.TLSFP = r.TLSFingerprint
		}
		if cp.Channels.P2P.RelayURL == "" && r.IrohRelayURL != "" {
			cp.Channels.P2P.RelayURL = r.IrohRelayURL
		}
		if len(cp.Channels.P2P.DirectAddrs) == 0 && len(r.IrohDirectAddrs) > 0 {
			cp.Channels.P2P.DirectAddrs = append([]string(nil), r.IrohDirectAddrs...)
		}
		return cp.Normalized()
	}

	card := NodeCard{
		Version: NodeCardVersion,
		HostID:  strings.TrimSpace(r.HostID),
		Label:   strings.TrimSpace(r.Label),
		TLSFP:   strings.TrimSpace(r.TLSFingerprint),
	}
	for _, rawEP := range r.Endpoints {
		ep := strings.TrimSpace(rawEP)
		if ep == "" {
			continue
		}
		if irohID, _, ok := ParseP2PTarget(ep); ok && irohID != "" {
			card.Channels.P2P.Enabled = true
			card.Channels.P2P.EndpointID = irohID
			card.Channels.P2P.RelayURL = strings.TrimSpace(r.IrohRelayURL)
			card.Channels.P2P.DirectAddrs = FilterPublishableIrohDirectAddrs(r.IrohDirectAddrs)
			continue
		}
		if _, ok := ParseRelayEndpoint(ep); ok {
			card.Channels.Relay.Enabled = true
			card.Channels.Relay.Endpoint = ep
			continue
		}
		u, err := url.Parse(ep)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "wss" && u.Scheme != "ws" && u.Scheme != "tcp") {
			continue
		}
		if isLikelyTailscaleHost(u.Hostname()) {
			card.Channels.Tailscale.Enabled = true
			card.Channels.Tailscale.Endpoints = appendUniqueString(card.Channels.Tailscale.Endpoints, ep)
			if net.ParseIP(u.Hostname()) == nil && card.Channels.Tailscale.DNSName == "" {
				card.Channels.Tailscale.DNSName = u.Hostname()
			}
		} else {
			card.Channels.LAN.Enabled = true
			card.Channels.LAN.Endpoints = appendUniqueString(card.Channels.LAN.Endpoints, ep)
		}
	}
	if strings.TrimSpace(r.RelayURL) != "" && card.HostID != "" && !card.Channels.Relay.Enabled {
		card.Channels.Relay.Enabled = true
		card.Channels.Relay.Endpoint = "relay://" + card.HostID
	}
	return card.Normalized()
}
