package kongproto

import (
	"slices"
	"time"
)

//archlint:allow ARCH-STATE flat JSON-RPC management wire schema
type ServerSettings struct {
	IrohRelayURL               string            `json:"iroh_relay_url,omitempty"`
	IrohRelays                 []CustomIrohRelay `json:"iroh_relays,omitempty"`
	IrohDisableDefaultRelays   bool              `json:"iroh_disable_default_relays,omitempty"`
	IrohDisablePublicDiscovery bool              `json:"iroh_disable_public_discovery,omitempty"`
	APNSRelayURL               string            `json:"apns_relay_url,omitempty"`
	APNSRelayToken             string            `json:"apns_relay_token,omitempty"`
	TailscaleEnabled           bool              `json:"tailscale_enabled"`
	TailscaleMode              string            `json:"tailscale_mode,omitempty"` // "auto" (default), "tsnet", "tailscaled", "off"
	Serve                      bool              `json:"serve"`
	RestrictAccount            bool              `json:"restrict_account"`
	AllowTailnetMembers        bool              `json:"allow_tailnet_members,omitempty"`
	Hostname                   string            `json:"hostname"`
	ControlURL                 string            `json:"control_url"`
	AdvertiseTags              string            `json:"advertise_tags,omitempty"`
	AuthKey                    string            `json:"auth_key,omitempty"`
}

// Equal reports whether a and b represent identical ServerSettings values,
// treating nil and empty IrohRelays slices as equivalent.
func (a ServerSettings) Equal(b ServerSettings) bool {
	return a.IrohRelayURL == b.IrohRelayURL &&
		slices.Equal(a.IrohRelays, b.IrohRelays) &&
		a.IrohDisableDefaultRelays == b.IrohDisableDefaultRelays &&
		a.IrohDisablePublicDiscovery == b.IrohDisablePublicDiscovery &&
		a.APNSRelayURL == b.APNSRelayURL &&
		a.APNSRelayToken == b.APNSRelayToken &&
		a.TailscaleEnabled == b.TailscaleEnabled &&
		a.TailscaleMode == b.TailscaleMode &&
		a.Serve == b.Serve &&
		a.RestrictAccount == b.RestrictAccount &&
		a.AllowTailnetMembers == b.AllowTailnetMembers &&
		a.Hostname == b.Hostname &&
		a.ControlURL == b.ControlURL &&
		a.AdvertiseTags == b.AdvertiseTags &&
		a.AuthKey == b.AuthKey
}

// SmallMTUInterface names an ordinary network link whose MTU cannot carry a
// full-size Tailscale WireGuard packet.
type SmallMTUInterface struct {
	Name string `json:"name"`
	MTU  int    `json:"mtu"`
}

//archlint:allow ARCH-STATE flat JSON-RPC management wire schema
type NetworkStatus struct {
	State               string              `json:"state"`
	ActiveTailscaleMode string              `json:"active_tailscale_mode,omitempty"`
	SignedIn            bool                `json:"signed_in"`
	NeedsMachineAuth    bool                `json:"needs_machine_auth,omitempty"`
	SmallMTUWarning     bool                `json:"small_mtu_warning,omitempty"`
	SmallMTURequired    int                 `json:"small_mtu_required,omitempty"`
	SmallMTURecommended int                 `json:"small_mtu_recommended,omitempty"`
	SmallMTUInterfaces  []SmallMTUInterface `json:"small_mtu_interfaces,omitempty"`
	TailscaleAddresses  []string            `json:"tailscale_addresses,omitempty"`
	P2PAddresses        []string            `json:"p2p_addresses,omitempty"`
	IrohEndpointID      string              `json:"iroh_endpoint_id,omitempty"`
	IrohRelays          []IrohRelayStatus   `json:"iroh_relays,omitempty"`
	IrohDirectAddrs     []string            `json:"iroh_direct_addrs,omitempty"`
	IrohHasPublicAddr   bool                `json:"iroh_has_public_addr,omitempty"`
	IrohFakeIPTUN       bool                `json:"iroh_fake_ip_tun,omitempty"`
	Address             string              `json:"address,omitempty"`
	AuthURL             string              `json:"auth_url,omitempty"`
	LoginName           string              `json:"login_name,omitempty"`
	DNSName             string              `json:"dns_name,omitempty"`
	UserID              int64               `json:"user_id,omitempty"`
	Tags                []string            `json:"tags,omitempty"`
	// SubnetRoutes lists approved routes advertised by other tailnet peers and
	// not already attached to this host.
	SubnetRoutes []string `json:"subnet_routes,omitempty"`
	Error        string   `json:"error,omitempty"`
}

type ClientInfo struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Connected     bool   `json:"connected"`
	RemoteControl bool   `json:"remote_control"`
}

type ClientPreferences struct {
	ClientID      string `json:"client_id"`
	Label         string `json:"label"`
	RemoteControl bool   `json:"remote_control"`
}

type ClientCommand struct {
	ID       string `json:"id"`
	TargetID string `json:"target_id"`
	Action   string `json:"action"`
	Argument string `json:"argument,omitempty"`
}

type CommandResult struct {
	Requester string    `json:"-"`
	ID        string    `json:"id"`
	TargetID  string    `json:"target_id"`
	State     string    `json:"state"`
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// IrohRelayStatus is one relay a device holds: every computer holds each of
// the owner's relays and the nearest relay overall.
type IrohRelayStatus struct {
	URL       string `json:"url"`
	Connected bool   `json:"connected,omitempty"`
	// LatencyMs is the round trip the last network check measured; 0
	// before one.
	LatencyMs int64  `json:"latency_ms,omitempty"`
	Error     string `json:"error,omitempty"`
}

// IrohRelayURLs returns the URLs of relays, in order.
func IrohRelayURLs(relays []IrohRelayStatus) []string {
	out := make([]string, 0, len(relays))
	for _, r := range relays {
		out = append(out, r.URL)
	}
	return out
}

// IrohRelaysConnected reports whether any of relays is connected.
func IrohRelaysConnected(relays []IrohRelayStatus) bool {
	for _, r := range relays {
		if r.Connected {
			return true
		}
	}
	return false
}
