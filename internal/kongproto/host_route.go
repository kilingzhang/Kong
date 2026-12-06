package kongproto

import "strings"

// Host route channel identifiers stored in HostRoutePolicy.
const (
	HostRouteChannelLAN       = "lan"
	HostRouteChannelTailscale = "tailscale"
	HostRouteChannelP2P       = "p2p"
	HostRouteChannelRelay     = "relay"
	HostRouteChannelSSH       = "ssh"
)

// HostRouteMode selects whether Kong chooses the best route automatically or
// uses exactly one fixed channel.
type HostRouteMode string

const (
	HostRouteModeAuto  HostRouteMode = "auto"
	HostRouteModeFixed HostRouteMode = "fixed"
)

// HostRoutePolicy is this device's outbound route preference for one peer.
// Mode Auto keeps the existing LAN -> Tailscale -> P2P -> Relay ordering and
// background path upgrades. Mode Fixed disables automatic switching and only
// dials Channel.
type HostRoutePolicy struct {
	Mode    HostRouteMode `json:"mode,omitempty"`
	Channel string        `json:"channel,omitempty"`
}

// IsHostRouteChannel reports whether channel is a supported route identifier.
func IsHostRouteChannel(channel string) bool {
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case HostRouteChannelLAN, HostRouteChannelTailscale, HostRouteChannelP2P, HostRouteChannelRelay, HostRouteChannelSSH:
		return true
	default:
		return false
	}
}

// NormalizeHostRoutePolicy canonicalizes empty or invalid policies to Auto.
// A Fixed policy without a valid channel also falls back to Auto so a damaged
// record can never strand a device with no dialable route.
func NormalizeHostRoutePolicy(in HostRoutePolicy) HostRoutePolicy {
	mode := HostRouteMode(strings.ToLower(strings.TrimSpace(string(in.Mode))))
	channel := strings.ToLower(strings.TrimSpace(in.Channel))
	switch mode {
	case HostRouteModeFixed:
		if !IsHostRouteChannel(channel) {
			return HostRoutePolicy{Mode: HostRouteModeAuto}
		}
		return HostRoutePolicy{Mode: HostRouteModeFixed, Channel: channel}
	case HostRouteModeAuto:
		return HostRoutePolicy{Mode: HostRouteModeAuto}
	default:
		return HostRoutePolicy{Mode: HostRouteModeAuto}
	}
}

// FixedChannel returns the pinned channel when the policy is Fixed.
func (p HostRoutePolicy) FixedChannel() string {
	norm := NormalizeHostRoutePolicy(p)
	if norm.Mode != HostRouteModeFixed {
		return ""
	}
	return norm.Channel
}

// HostP2PRouteMode selects the Iroh path policy for a peer's P2P channel.
type HostP2PRouteMode string

const (
	HostP2PRouteModeAuto      HostP2PRouteMode = "auto"
	HostP2PRouteModeRelayOnly HostP2PRouteMode = "relay_only"
)

// HostP2PPolicy controls how the P2P channel reaches one peer. RelayOnly
// disables UDP direct paths for this peer and uses RelayURL (or the peer's
// advertised relay when empty).
type HostP2PPolicy struct {
	Mode     HostP2PRouteMode `json:"mode,omitempty"`
	RelayURL string           `json:"relay_url,omitempty"`
}

// NormalizeHostP2PPolicy canonicalizes unknown modes to Auto.
func NormalizeHostP2PPolicy(in HostP2PPolicy) HostP2PPolicy {
	mode := HostP2PRouteMode(strings.ToLower(strings.TrimSpace(string(in.Mode))))
	switch mode {
	case HostP2PRouteModeRelayOnly:
		return HostP2PPolicy{Mode: HostP2PRouteModeRelayOnly, RelayURL: strings.TrimSpace(in.RelayURL)}
	default:
		return HostP2PPolicy{Mode: HostP2PRouteModeAuto, RelayURL: strings.TrimSpace(in.RelayURL)}
	}
}

// RelayOnly reports whether the P2P channel must avoid direct UDP paths.
func (p HostP2PPolicy) RelayOnly() bool {
	return NormalizeHostP2PPolicy(p).Mode == HostP2PRouteModeRelayOnly
}
