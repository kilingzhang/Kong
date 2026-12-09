package p2p

import (
	"time"

	"kong/internal/kongproto"
)

// ALPN identifies Kong's Iroh hybrid P2P QUIC transport protocol during TLS 1.3 handshake.
const ALPN = "kong-p2p/1"

// Diagnostic warning codes surfaced by ProbeResult.Warnings.
const (
	WarnRelayDisconnected    = "relay_disconnected"
	WarnFakeIPTUNBlockingQAD = "fake_ip_tun_blocking_qad"
	WarnNoPublicUDPAddr      = "no_public_udp_addr"
	WarnHighRelayLatency     = "high_relay_latency"
)

// RelayProbeResult reports on-demand HTTPS reachability and latency for one Iroh relay.
type RelayProbeResult struct {
	URL        string `json:"url"`
	Reachable  bool   `json:"reachable"`
	RTTMs      int64  `json:"rtt_ms,omitempty"`
	ResolvedIP string `json:"resolved_ip,omitempty"`
	FakeIP     bool   `json:"fake_ip,omitempty"`
	Error      string `json:"error,omitempty"`
}

// ProbeResult summarizes a host's on-demand Iroh P2P reachability status and diagnostics.
type ProbeResult struct {
	IrohEndpointID string `json:"iroh_endpoint_id,omitempty"`
	// Relays are the relays the endpoint holds, its home relay first.
	Relays            []kongproto.IrohRelayStatus `json:"relays,omitempty"`
	DirectAddrs       []string                    `json:"direct_addrs,omitempty"`
	PublicAddrs       []string                    `json:"public_addrs,omitempty"`
	HasPublicAddr     bool                        `json:"has_public_addr"`
	FakeIPTUNDetected bool                        `json:"fake_ip_tun_detected,omitempty"`
	ActiveProxyURL    string                      `json:"active_proxy_url,omitempty"`
	HolePunchReady    bool                        `json:"hole_punch_ready"`
	Warnings          []string                    `json:"warnings,omitempty"`
	RelayProbes       []RelayProbeResult          `json:"relay_probes,omitempty"`
	ProbedAt          time.Time                   `json:"probed_at"`
}
