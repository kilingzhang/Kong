package kongproto

import "strings"

// RemoteDesktopMode selects whether Remote Desktop connects through Kong
// Server or directly to macOS Screen Sharing (Apple RFB).
type RemoteDesktopMode string

const (
	RemoteDesktopModeAuto       RemoteDesktopMode = "auto"
	RemoteDesktopModeKong       RemoteDesktopMode = "kong"
	RemoteDesktopModeAppleShare RemoteDesktopMode = "appleshare"
)

// NormalizeRemoteDesktopMode canonicalizes empty or unknown mode values to
// RemoteDesktopModeAuto, preserving explicit Kong or Apple Screen Sharing modes.
func NormalizeRemoteDesktopMode(m RemoteDesktopMode) RemoteDesktopMode {
	switch strings.ToLower(strings.TrimSpace(string(m))) {
	case string(RemoteDesktopModeKong):
		return RemoteDesktopModeKong
	case string(RemoteDesktopModeAppleShare):
		return RemoteDesktopModeAppleShare
	default:
		return RemoteDesktopModeAuto
	}
}

// HostRecord describes a configured remote Kong host in the server-authoritative overlay directory.
type HostRecord struct {
	ID                             string            `json:"id"`
	Label                          string            `json:"label"`
	Endpoints                      []string          `json:"endpoints"`
	HostID                         string            `json:"host_id,omitempty"`
	TLSFingerprint                 string            `json:"tls_fingerprint,omitempty"`
	Icon                           string            `json:"icon,omitempty"`
	SSHAgent                       string            `json:"ssh_agent,omitempty"`
	Token                          string            `json:"token,omitempty"`
	RelayURL                       string            `json:"relay_url,omitempty"`
	IrohRelayURL                   string            `json:"iroh_relay_url,omitempty"`
	IrohDirectAddrs                []string          `json:"iroh_direct_addrs,omitempty"`
	Disabled                       bool              `json:"disabled,omitempty"`
	AuthFailed                     bool              `json:"auth_failed,omitempty"`
	AuthError                      string            `json:"auth_error,omitempty"`
	Card                           *NodeCard         `json:"card,omitempty"`
	Source                         string            `json:"source,omitempty"`
	UpdatedAt                      string            `json:"updated_at,omitempty"`
	RegistryManaged                bool              `json:"registry_managed,omitempty"`
	RegistryAccount                string            `json:"registry_account,omitempty"`
	RegistryCredentialVersion      string            `json:"registry_credential_version,omitempty"`
	RegistryCredentialIssuedAtUnix int64             `json:"registry_credential_issued_at_unix,omitempty"`
	TransportSelections            []string          `json:"transport_selections,omitempty"`
	RoutePolicy                    HostRoutePolicy   `json:"route_policy,omitempty"`
	P2PPolicy                      HostP2PPolicy     `json:"p2p_policy,omitempty"`
	RemoteDesktopMode              RemoteDesktopMode `json:"remote_desktop_mode,omitempty"`
	AppleShareAddr                 string            `json:"apple_share_addr,omitempty"`
	AppleShareUser                 string            `json:"apple_share_user,omitempty"`
}

type HostsListOutput struct {
	Hosts       []HostRecord `json:"hosts"`
	Hash        string       `json:"hash"`
	Diagnostics []string     `json:"diagnostics,omitempty"`
}

type HostsPutInput struct {
	Host HostRecord `json:"host"`
}

type HostsPutOutput struct {
	Host    HostRecord   `json:"host"`
	Hosts   []HostRecord `json:"hosts"`
	Hash    string       `json:"hash"`
	Changed bool         `json:"changed,omitempty"`
}

type HostsRemoveInput struct {
	ID    string `json:"id,omitempty"`
	Label string `json:"label,omitempty"`
}

type HostsRemoveOutput struct {
	Removed bool         `json:"removed"`
	Hosts   []HostRecord `json:"hosts"`
	Hash    string       `json:"hash"`
}
