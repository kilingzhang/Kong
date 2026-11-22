package p2p

import "time"

// ALPN identifies Kong's Iroh hybrid P2P QUIC transport protocol during TLS 1.3 handshake.
const ALPN = "kong-p2p/1"

// ProbeResult summarizes a host's on-demand Iroh P2P reachability status.
type ProbeResult struct {
	IrohEndpointID string    `json:"iroh_endpoint_id,omitempty"`
	IrohRelayURL   string    `json:"iroh_relay_url,omitempty"`
	RelayConnected bool      `json:"relay_connected,omitempty"`
	RelayError     string    `json:"relay_error,omitempty"`
	DirectAddrs    []string  `json:"direct_addrs,omitempty"`
	ProbedAt       time.Time `json:"probed_at"`
}
