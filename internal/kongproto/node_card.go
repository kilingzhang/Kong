package kongproto

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/url"
	"strings"
	"time"
)

const NodeCardVersion = 1

const (
	// NodePresenceStaleThreshold marks an online/legacy NodeCard offline when no
	// heartbeat or card refresh arrived within 3x HostHeartbeatInterval.
	NodePresenceStaleThreshold = 15 * time.Minute

	// NodePresenceRestartGrace limits how long a peer stays in "restarting" before
	// degrading to offline.
	NodePresenceRestartGrace = 90 * time.Second
)

// NodePresenceState describes the self-reported or derived liveness of a Kong host.
type NodePresenceState string

const (
	NodePresenceUnknown    NodePresenceState = ""
	NodePresenceOnline     NodePresenceState = "online"
	NodePresenceRestarting NodePresenceState = "restarting"
	NodePresenceSleeping   NodePresenceState = "sleeping"
	NodePresenceStopped    NodePresenceState = "stopped"
	NodePresenceOffline    NodePresenceState = "offline"
)

const (
	StopReasonStopping   = "stopping"
	StopReasonShutdown   = "shutdown"
	StopReasonRestarting = "restarting"
)

// NodePresence carries liveness metadata inside NodeCard and CloudKit sync rows.
type NodePresence struct {
	State          NodePresenceState `json:"state,omitempty"`
	Epoch          string            `json:"epoch,omitempty"`
	HeartbeatAtMs  int64             `json:"heartbeat_at_ms,omitempty"`
	StateChangedMs int64             `json:"state_changed_ms,omitempty"`
	Reason         string            `json:"reason,omitempty"`
}

// ServerStoppingEvent is the payload carried by "server_stopping" control events.
type ServerStoppingEvent struct {
	Reason      string            `json:"reason,omitempty"`
	State       NodePresenceState `json:"state,omitempty"`
	Epoch       string            `json:"epoch,omitempty"`
	ChangedAtMs int64             `json:"changed_at_ms,omitempty"`
}

// ServerPresenceEvent is the payload carried by "server_presence_changed" events.
type ServerPresenceEvent struct {
	State       NodePresenceState `json:"state"`
	Reason      string            `json:"reason,omitempty"`
	Epoch       string            `json:"epoch,omitempty"`
	ChangedAtMs int64             `json:"changed_at_ms,omitempty"`
}

// IsDormantPresenceState reports whether state means the peer is known offline/asleep
// and should not be continuously polled in the background.
func IsDormantPresenceState(st NodePresenceState) bool {
	switch st {
	case NodePresenceStopped, NodePresenceSleeping, NodePresenceOffline:
		return true
	default:
		return false
	}
}

func NormalizeNodePresenceState(raw NodePresenceState) NodePresenceState {
	switch NodePresenceState(strings.ToLower(strings.TrimSpace(string(raw)))) {
	case NodePresenceOnline:
		return NodePresenceOnline
	case NodePresenceRestarting:
		return NodePresenceRestarting
	case NodePresenceSleeping:
		return NodePresenceSleeping
	case NodePresenceStopped:
		return NodePresenceStopped
	case NodePresenceOffline:
		return NodePresenceOffline
	default:
		return NodePresenceUnknown
	}
}

// NodeCard describes a Kong Server's identity, server capabilities, and per-channel reachability.
type NodeCard struct {
	Version      int                 `json:"version"`
	HostID       string              `json:"host_id"`
	Label        string              `json:"label"`
	Platform     string              `json:"platform"`
	TLSFP        string              `json:"tls_fp"`
	MachineSlot  string              `json:"machine_slot,omitempty"`
	Hardware     *DeviceHardware     `json:"hardware,omitempty"`
	Labels       []string            `json:"labels,omitempty"`
	Capabilities NodeCapabilities    `json:"capabilities"`
	Channels     NodeChannelManifest `json:"channels"`
	WOLTargets   []WOLTarget         `json:"wol_targets,omitempty"`
	Presence     NodePresence        `json:"presence,omitempty"`
	UpdatedAtMs  int64               `json:"updated_at_ms"`
}

// WOLTarget identifies one physical LAN interface eligible for same-subnet Wake-on-LAN.
type WOLTarget struct {
	MAC       string `json:"mac"`
	Broadcast string `json:"broadcast"`
	Interface string `json:"interface,omitempty"`
}

// NodeCapabilities describes what server-side features a node supports so clients render matching controls.
//
//archlint:allow ARCH-STATE signed Ed25519 NodeCard JSON wire payload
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

func PlatformSlugForGOOS(goos string) string {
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
	out.Platform = PlatformSlugForGOOS(out.Platform)
	if out.Platform == "" && out.Capabilities.OS != "" {
		out.Platform = PlatformSlugForGOOS(out.Capabilities.OS)
	}
	if fp, ok := NormalizeTLSFingerprint(out.TLSFP); ok {
		out.TLSFP = fp
	} else {
		out.TLSFP = strings.TrimSpace(out.TLSFP)
	}
	out.MachineSlot = strings.ToLower(strings.TrimSpace(out.MachineSlot))
	out.Labels = NormalizeDeviceLabels(out.Labels)
	if out.Hardware != nil {
		hardware := *out.Hardware
		out.Hardware = &hardware
	}
	if out.Capabilities.SupportsRemoteDesktop || out.Capabilities.RemoteDesktopEnabled {
		out.Capabilities.SupportsRemoteDesktop = true
		out.Capabilities.RemoteDesktopEnabled = true
	}
	out.Channels.LAN.Endpoints = cleanHTTPSChannelEndpoints(out.Channels.LAN.Endpoints)
	out.Channels.Tailscale.DNSName = trimDNSNameRoot(out.Channels.Tailscale.DNSName)
	out.Channels.Tailscale.Endpoints = cleanHTTPSChannelEndpoints(out.Channels.Tailscale.Endpoints)
	// Re-bucket any Tailscale/Headscale MagicDNS endpoints that were previously
	// placed under LAN (e.g., custom Headscale *.ts.<domain> endpoints).
	if len(out.Channels.LAN.Endpoints) > 0 {
		var keptLAN []string
		for _, ep := range out.Channels.LAN.Endpoints {
			if u, uErr := url.Parse(ep); uErr == nil && IsLikelyTailscaleHost(u.Hostname()) {
				out.Channels.Tailscale.Enabled = true
				out.Channels.Tailscale.Endpoints = AppendUniqueString(out.Channels.Tailscale.Endpoints, ep)
				if net.ParseIP(u.Hostname()) == nil && out.Channels.Tailscale.DNSName == "" {
					out.Channels.Tailscale.DNSName = trimDNSNameRoot(u.Hostname())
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
	out.Presence.State = NormalizeNodePresenceState(out.Presence.State)
	out.Presence.Epoch = strings.TrimSpace(out.Presence.Epoch)
	out.Presence.Reason = strings.TrimSpace(out.Presence.Reason)
	if out.Presence.HeartbeatAtMs < 0 {
		out.Presence.HeartbeatAtMs = 0
	}
	if out.Presence.StateChangedMs < 0 {
		out.Presence.StateChangedMs = 0
	}
	return out
}

// trimDNSNameRoot drops surrounding space and every trailing root dot, so a
// name reads the same however often the card is normalized.
func trimDNSNameRoot(name string) string {
	return strings.TrimRight(strings.TrimSpace(name), ". ")
}

// EffectivePresence evaluates the card's reported presence plus heartbeat
// freshness against now. Cards without timestamps keep NodePresenceUnknown for
// legacy/manual compatibility.
func (c NodeCard) EffectivePresence(now time.Time) (state NodePresenceState, lastSeenMs int64, reason string) {
	norm := c.Normalized()
	lastSeenMs = max(norm.Presence.HeartbeatAtMs, norm.UpdatedAtMs)
	state = norm.Presence.State
	reason = norm.Presence.Reason
	switch state {
	case NodePresenceStopped, NodePresenceSleeping, NodePresenceOffline:
		return state, lastSeenMs, reason
	case NodePresenceRestarting:
		if norm.Presence.StateChangedMs > 0 && now.Sub(time.UnixMilli(norm.Presence.StateChangedMs)) > NodePresenceRestartGrace {
			return NodePresenceOffline, lastSeenMs, "timeout"
		}
		return NodePresenceRestarting, lastSeenMs, reason
	case NodePresenceOnline:
		if lastSeenMs > 0 && now.Sub(time.UnixMilli(lastSeenMs)) > NodePresenceStaleThreshold {
			return NodePresenceOffline, lastSeenMs, "stale_heartbeat"
		}
		return NodePresenceOnline, lastSeenMs, ""
	default:
		if norm.UpdatedAtMs > 0 && now.Sub(time.UnixMilli(norm.UpdatedAtMs)) > NodePresenceStaleThreshold {
			return NodePresenceOffline, lastSeenMs, "stale_heartbeat"
		}
		return NodePresenceUnknown, lastSeenMs, ""
	}
}

func cleanHTTPSChannelEndpoints(raw []string) []string {
	var out []string
	for _, ep := range raw {
		ep = strings.TrimSpace(ep)
		if ep == "" {
			continue
		}
		if ValidateRemoteEndpoint(ep) == nil || strings.HasPrefix(ep, "tcp://") {
			out = AppendUniqueString(out, ep)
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
			eps = AppendUniqueString(eps, ep)
		}
	}
	if norm.Channels.Tailscale.Enabled {
		for _, ep := range norm.Channels.Tailscale.Endpoints {
			eps = AppendUniqueString(eps, ep)
		}
	}
	if norm.Channels.P2P.Enabled && IsIrohEndpointID(norm.Channels.P2P.EndpointID) {
		if ep := FormatIrohP2PEndpoint(norm.Channels.P2P.EndpointID); ep != "" {
			eps = AppendUniqueString(eps, ep)
		}
	}
	if norm.Channels.Relay.Enabled && norm.Channels.Relay.Endpoint != "" {
		eps = AppendUniqueString(eps, norm.Channels.Relay.Endpoint)
	}
	return SortEndpointsByPreference(eps)
}

func (c NodeCard) ContentDigest() string {
	cp := c.Normalized()
	cp.UpdatedAtMs = 0
	cp.Presence.HeartbeatAtMs = 0
	cp.Presence.StateChangedMs = 0
	raw, _ := json.Marshal(cp)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func IsLikelyTailscaleHost(host string) bool {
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
		if IsLikelyTailscaleHost(u.Hostname()) {
			card.Channels.Tailscale.Enabled = true
			card.Channels.Tailscale.Endpoints = AppendUniqueString(card.Channels.Tailscale.Endpoints, ep)
			if net.ParseIP(u.Hostname()) == nil && card.Channels.Tailscale.DNSName == "" {
				card.Channels.Tailscale.DNSName = u.Hostname()
			}
		} else {
			card.Channels.LAN.Enabled = true
			card.Channels.LAN.Endpoints = AppendUniqueString(card.Channels.LAN.Endpoints, ep)
		}
	}
	if strings.TrimSpace(r.RelayURL) != "" && card.HostID != "" && !card.Channels.Relay.Enabled {
		card.Channels.Relay.Enabled = true
		card.Channels.Relay.Endpoint = "relay://" + card.HostID
	}
	return card.Normalized()
}

// IsSupersededSelfNodeCard reports whether peerCard is an older, orphaned
// CloudKit record previously published by this same Kong installation under a
// different HostID (for example after recreating kong.db or node_identity).
func IsSupersededSelfNodeCard(selfCard, peerCard NodeCard, peerUpdatedAtMs int64) bool {
	selfNorm := selfCard.Normalized()
	peerNorm := peerCard.Normalized()
	if selfNorm.HostID == "" || peerNorm.HostID == "" {
		return false
	}
	if strings.EqualFold(selfNorm.HostID, peerNorm.HostID) {
		return false
	}
	if selfNorm.TLSFP != "" && peerNorm.TLSFP != "" && strings.EqualFold(selfNorm.TLSFP, peerNorm.TLSFP) {
		return true
	}
	if selfNorm.Channels.P2P.EndpointID != "" &&
		peerNorm.Channels.P2P.EndpointID != "" &&
		strings.EqualFold(selfNorm.Channels.P2P.EndpointID, peerNorm.Channels.P2P.EndpointID) {
		return true
	}
	selfUpdated := selfNorm.UpdatedAtMs
	peerUpdated := max(peerNorm.UpdatedAtMs, peerUpdatedAtMs)
	if selfUpdated <= 0 || peerUpdated <= 0 || peerUpdated >= selfUpdated {
		return false
	}
	if selfNorm.MachineSlot != "" &&
		peerNorm.MachineSlot != "" &&
		strings.EqualFold(selfNorm.MachineSlot, peerNorm.MachineSlot) {
		return true
	}
	if !sharesNonLoopbackLANEndpoint(selfNorm.Channels.LAN.Endpoints, peerNorm.Channels.LAN.Endpoints) {
		return false
	}
	if selfNorm.Platform != "" && peerNorm.Platform != "" && !strings.EqualFold(selfNorm.Platform, peerNorm.Platform) {
		return false
	}
	return sameHostIdentityName(selfNorm, peerNorm)
}

func normalizedNonLoopbackLANKey(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	host := strings.Trim(strings.TrimSpace(u.Hostname()), "[]")
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() {
		return ""
	}
	port := strings.TrimSpace(u.Port())
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "https", "wss":
			port = "443"
		case "http", "ws":
			port = "80"
		default:
			return ""
		}
	}
	return strings.ToLower(u.Scheme) + "://" + ip.String() + ":" + port
}

func sharesNonLoopbackLANEndpoint(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	seen := make(map[string]struct{}, len(a))
	for _, ep := range a {
		if k := normalizedNonLoopbackLANKey(ep); k != "" {
			seen[k] = struct{}{}
		}
	}
	if len(seen) == 0 {
		return false
	}
	for _, ep := range b {
		if k := normalizedNonLoopbackLANKey(ep); k != "" {
			if _, ok := seen[k]; ok {
				return true
			}
		}
	}
	return false
}

func normalizeComparableHostname(raw string) string {
	h := strings.ToLower(strings.TrimSpace(raw))
	h = strings.TrimSuffix(h, ".")
	h = strings.TrimSuffix(h, ".local")
	return strings.TrimSpace(h)
}

func sameHostIdentityName(a, b NodeCard) bool {
	ha := normalizeComparableHostname(a.Capabilities.Hostname)
	hb := normalizeComparableHostname(b.Capabilities.Hostname)
	if ha != "" && hb != "" {
		return ha == hb
	}
	la := strings.TrimSpace(a.Label)
	lb := strings.TrimSpace(b.Label)
	return la != "" && lb != "" && strings.EqualFold(la, lb)
}
