package kongproto

// HostRecord describes a configured remote Kong host in the server-authoritative overlay directory.
type HostRecord struct {
	ID                             string    `json:"id"`
	Label                          string    `json:"label"`
	Endpoints                      []string  `json:"endpoints"`
	HostID                         string    `json:"host_id,omitempty"`
	TLSFingerprint                 string    `json:"tls_fingerprint,omitempty"`
	Icon                           string    `json:"icon,omitempty"`
	SSHAgent                       string    `json:"ssh_agent,omitempty"`
	Token                          string    `json:"token,omitempty"`
	RelayURL                       string    `json:"relay_url,omitempty"`
	IrohRelayURL                   string    `json:"iroh_relay_url,omitempty"`
	IrohDirectAddrs                []string  `json:"iroh_direct_addrs,omitempty"`
	Disabled                       bool      `json:"disabled,omitempty"`
	AuthFailed                     bool      `json:"auth_failed,omitempty"`
	AuthError                      string    `json:"auth_error,omitempty"`
	Card                           *NodeCard `json:"card,omitempty"`
	Source                         string    `json:"source,omitempty"`
	UpdatedAt                      string    `json:"updated_at,omitempty"`
	RegistryManaged                bool      `json:"registry_managed,omitempty"`
	RegistryAccount                string    `json:"registry_account,omitempty"`
	RegistryCredentialVersion      string    `json:"registry_credential_version,omitempty"`
	RegistryCredentialIssuedAtUnix int64     `json:"registry_credential_issued_at_unix,omitempty"`
	TransportSelections            []string  `json:"transport_selections,omitempty"`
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
