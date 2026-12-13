package kongproto

import (
	"strings"
	"time"
)

// PairingBundle is the compact JSON payload carried inside a kong://pair?b=... code.
// The card carries the device key and the roads to it.
type PairingBundle struct {
	Version int       `json:"v"`
	Card    *NodeCard `json:"card,omitempty"`
	HostID  string    `json:"hid,omitempty"`
	Label   string    `json:"lbl"`
	Token   string    `json:"tok"`
	// Purpose marks the pairing invitation type (such as general or icloud).
	// Remote-host screen view and control are controlled per paired device.
	Purpose string `json:"pur,omitempty"`
}

// PairingInfo describes an active short-lived pairing session (QR/deep-link bundle and 6-digit PIN).
type PairingInfo struct {
	Code      string        `json:"code"`
	PIN       string        `json:"pin"`
	Bundle    PairingBundle `json:"bundle"`
	ExpiresAt time.Time     `json:"expires_at"`
	Purpose   string        `json:"purpose,omitempty"`
}

// PairExchangeInput is the body of POST /api/pair/exchange.
type PairExchangeInput struct {
	Token string `json:"token,omitempty"`
	PIN   string `json:"pin,omitempty"`
	Label string `json:"label"`
}

// PairExchangeResult is returned by POST /api/pair/exchange on successful pairing.
type PairExchangeResult struct {
	Card        NodeCard `json:"card"`
	AccessToken string   `json:"access_token"`
	Token       string   `json:"token"`
	// DesktopDeviceID is set only for a desktop-purpose exchange.
	DesktopDeviceID string `json:"desktop_device_id,omitempty"`
}

// HostsPairInput pairs with a remote Kong host using either a pairing
// code/bundle or its card (device key and roads) + 6-digit PIN.
type HostsPairInput struct {
	Code            string              `json:"code,omitempty"`
	Card            *NodeCard           `json:"card,omitempty"`
	PIN             string              `json:"pin,omitempty"`
	Label           string              `json:"label,omitempty"`
	Device          *PairingDeviceProof `json:"device,omitempty"`
	HostID          string              `json:"host_id,omitempty"`
	Source          string              `json:"source,omitempty"`
	RegistryManaged bool                `json:"registry_managed,omitempty"`
}

// HostsAutoPairInput asks the local owner's computer to pair with a host
// over the device link without a PIN. The computer asks with the credential
// it already holds on that host, and the host issues one that holds no more.
// A computer that holds none there is refused.
type HostsAutoPairInput struct {
	HostID string              `json:"host_id,omitempty"`
	Card   *NodeCard           `json:"card,omitempty"`
	Label  string              `json:"label,omitempty"`
	Device *PairingDeviceProof `json:"device,omitempty"`
}

// HostsAutoPairOutput returns the saved host record and the credential the
// host issued. The token is separate from Host.Token because a paired caller
// receives host records with secrets redacted.
type HostsAutoPairOutput struct {
	Host  HostRecord `json:"host"`
	Token string     `json:"token,omitempty"`
}

// Pairing purposes. Paired devices share one unified identity and gain
// screen view / desktop control only when enabled on the Mac host.
const (
	PairingPurposeGeneral = "general"
	PairingPurposeICloud  = "icloud"
)

// PairedDeviceConnection describes a device currently using a shared iCloud credential.
type PairedDeviceConnection struct {
	ID       string `json:"id"`
	Label    string `json:"label,omitempty"`
	Platform string `json:"platform,omitempty"`
}

// PairedClientSummary describes a paired client credential stored on the server.
type PairedClientSummary struct {
	ID                 string    `json:"id"`
	Label              string    `json:"label"`
	Kind               string    `json:"kind,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
	LastSeenAt         time.Time `json:"last_seen_at,omitempty"`
	Purpose            string    `json:"purpose,omitempty"`
	DesktopDeviceID    string    `json:"desktop_device_id,omitempty"`
	ICloudPeerID       string    `json:"icloud_peer_id,omitempty"`
	HostScreenView     bool      `json:"host_screen_view"`
	HostDesktopControl bool      `json:"host_desktop_control"`
	RemoteExec         bool      `json:"remote_exec"`
	AuthzVersion       int       `json:"authz_version,omitempty"`
	// AutoPaired reports a credential issued over the device link without a
	// PIN to a device that already held a credential here. Its grants stay
	// per-device; the flag only explains where it came from in the device
	// list.
	AutoPaired       bool                     `json:"auto_paired,omitempty"`
	ConnectedDevices []PairedDeviceConnection `json:"connected_devices,omitempty"`
}

// IsGenericPairedClientLabel reports whether a label is a placeholder for a device name.
func IsGenericPairedClientLabel(label string) bool {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "", "kong", "kong.app", "kong desktop", "kong mobile", "icloud mesh", "localhost",
		"kong-cli", "kong-update", "kong-stop", "kong-activation", "kongd-remote-driver":
		return true
	default:
		return false
	}
}

// IsSharedICloud reports whether this entry is the host's single shared
// same-account iCloud Mesh credential rather than a manually paired client
// or a legacy per-device iCloud credential.
func (s PairedClientSummary) IsSharedICloud() bool {
	if strings.TrimSpace(s.ICloudPeerID) != "" {
		return false
	}
	if kind := strings.TrimSpace(s.Kind); kind != "" {
		return strings.EqualFold(kind, PairingPurposeICloud)
	}
	return strings.EqualFold(strings.TrimSpace(s.Label), "iCloud Mesh")
}
