package kongproto

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"slices"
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

// NodeCard describes a Kong Server's identity, server capabilities, and the
// roads its device link is reached on.
type NodeCard struct {
	Version      int                 `json:"version"`
	HostID       string              `json:"host_id"`
	Label        string              `json:"label"`
	Platform     string              `json:"platform"`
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
	OS                         string `json:"os"`
	Arch                       string `json:"arch"`
	Hostname                   string `json:"hostname,omitempty"`
	SupportsSSHOutbound        bool   `json:"supports_ssh_outbound"`
	SupportsTailscale          bool   `json:"supports_tailscale"`
	SupportsRemoteDesktop      bool   `json:"supports_remote_desktop"`
	RemoteDesktopEnabled       bool   `json:"remote_desktop_enabled,omitempty"`
	ScreenCaptureReady         bool   `json:"screen_capture_ready,omitempty"`
	AccessibilityReady         bool   `json:"accessibility_ready,omitempty"`
	SupportsResourceProtection bool   `json:"supports_resource_protection"`
	SupportsKongCLI            bool   `json:"supports_kong_cli"`
	SupportsCreationMode       bool   `json:"supports_creation_mode"`
	SupportsAttachedWorkspace  bool   `json:"supports_attached_workspace,omitempty"`
	AttachedWorkspaceStatus    string `json:"attached_workspace_status,omitempty"`
	// OpenFilesLow is set while Kong there has nearly used up the files it may
	// have open. Without any left it can start no program.
	OpenFilesLow bool     `json:"open_files_low,omitempty"`
	Features     []string `json:"features,omitempty"`
}

// MountStatus is whether the device can open another computer's project
// files: AttachedWorkspaceStatusReady, also for one that does not say, or
// what keeps it from it.
func (c NodeCapabilities) MountStatus() string {
	if len(c.Features) > 0 && !slices.Contains(c.Features, FeatureChatHome) {
		return AttachedWorkspaceStatusOldKong
	}
	status := strings.TrimSpace(c.AttachedWorkspaceStatus)
	if c.SupportsAttachedWorkspace || status == "" {
		return AttachedWorkspaceStatusReady
	}
	return status
}

// NodeChannelManifest lists the roads a device's one link is reached on.
// The device key (P2P.EndpointID) is the device's identity.
type NodeChannelManifest struct {
	Tailscale TailscaleChannelInfo `json:"tailscale"`
	P2P       P2PChannelInfo       `json:"p2p"`
}

// TailscaleChannelInfo is the device's tailnet road.
type TailscaleChannelInfo struct {
	DNSName string `json:"dns_name,omitempty"`
	// Addrs are the tailnet road's addresses ("ip:7843"): the link's tailnet
	// path and the introduction service.
	Addrs []string `json:"addrs,omitempty"`
}

// P2PChannelInfo is the device key and the direct and relay roads to it.
type P2PChannelInfo struct {
	EndpointID string `json:"endpoint_id,omitempty"`
	// RelayURLs are the relays the device holds, its home relay first; a link
	// opens a path through each.
	RelayURLs []string `json:"relay_urls,omitempty"`
	// RelayURL is the home relay alone, the only relay a device before 0.2.61
	// reads. Normalized keeps it equal to the first of RelayURLs, and fills
	// RelayURLs from it for a card from such a device. Delete it once no
	// device before 0.2.61 is left.
	RelayURL    string   `json:"relay_url,omitempty"`
	DirectAddrs []string `json:"direct_addrs,omitempty"`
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
	out.Channels.Tailscale.DNSName = trimDNSNameRoot(out.Channels.Tailscale.DNSName)
	out.Channels.Tailscale.Addrs = out.Channels.Tailscale.LinkAddrs()
	out.Channels.P2P.EndpointID = strings.ToLower(strings.TrimSpace(out.Channels.P2P.EndpointID))
	if !IsIrohEndpointID(out.Channels.P2P.EndpointID) {
		out.Channels.P2P.EndpointID = ""
	}
	out.Channels.P2P.RelayURLs = UniqueTrimmedStrings(slices.Concat(out.Channels.P2P.RelayURLs, []string{out.Channels.P2P.RelayURL}))
	out.Channels.P2P.RelayURL = ""
	if len(out.Channels.P2P.RelayURLs) > 0 {
		out.Channels.P2P.RelayURL = out.Channels.P2P.RelayURLs[0]
	}
	out.Channels.P2P.DirectAddrs = FilterPublishableIrohDirectAddrs(out.Channels.P2P.DirectAddrs)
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

// DeviceKey is the device's key, or "" for a card that predates it.
func (c NodeCard) DeviceKey() string {
	key := strings.ToLower(strings.TrimSpace(c.Channels.P2P.EndpointID))
	if !IsIrohEndpointID(key) {
		return ""
	}
	return key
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

// NodeCardFromHostRecord returns the record's card, or one made from its
// device endpoint and roads.
func NodeCardFromHostRecord(r HostRecord) NodeCard {
	card := NodeCard{Version: NodeCardVersion}
	if r.Card != nil {
		card = *r.Card
	}
	if card.HostID == "" {
		card.HostID = strings.TrimSpace(r.HostID)
	}
	if card.Label == "" {
		card.Label = strings.TrimSpace(r.Label)
	}
	if card.Channels.P2P.EndpointID == "" {
		for _, ep := range r.Endpoints {
			if key, ok := ParseP2PEndpoint(ep); ok {
				card.Channels.P2P.EndpointID = key
				break
			}
		}
	}
	if len(card.Channels.P2P.RelayURLs) == 0 {
		card.Channels.P2P.RelayURLs = slices.Clone(r.IrohRelayURLs)
	}
	if len(card.Channels.P2P.DirectAddrs) == 0 && len(r.IrohDirectAddrs) > 0 {
		card.Channels.P2P.DirectAddrs = append([]string(nil), r.IrohDirectAddrs...)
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
	if !sharesRoadEndpoint(selfNorm, peerNorm) {
		return false
	}
	if selfNorm.Platform != "" && peerNorm.Platform != "" && !strings.EqualFold(selfNorm.Platform, peerNorm.Platform) {
		return false
	}
	return sameHostIdentityName(selfNorm, peerNorm)
}

// sharesRoadEndpoint reports whether two cards name the same private or
// tailnet address and port among their roads: the same socket, so the same
// installation. A shared address alone is not enough, since several Kong
// installations can run on one machine.
func sharesRoadEndpoint(a, b NodeCard) bool {
	hosts := func(c NodeCard) map[string]bool {
		out := map[string]bool{}
		for _, raw := range append(append([]string(nil), c.Channels.P2P.DirectAddrs...), c.Channels.Tailscale.Addrs...) {
			ap, err := netip.ParseAddrPort(strings.TrimSpace(raw))
			if err != nil {
				continue
			}
			ip := ap.Addr().Unmap()
			if ip.IsLoopback() || ip.IsUnspecified() || !(ip.IsPrivate() || IsTailnetAddr(ip)) {
				continue
			}
			out[netip.AddrPortFrom(ip, ap.Port()).String()] = true
		}
		return out
	}
	ha := hosts(a)
	for h := range hosts(b) {
		if ha[h] {
			return true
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
