package kongrpc

import (
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
)

// MeshNodeSummary describes one node visible in the mesh (either the ingress
// server itself or a direct peer), including live or cached session indexes
// and per-channel health so a single-connection client renders the entire mesh.
//
//archlint:allow ARCH-STATE flat JSON-RPC wire summary payload
type MeshNodeSummary struct {
	ID                   string                              `json:"id"`
	HostID               string                              `json:"host_id,omitempty"`
	InstanceID           string                              `json:"instance_id,omitempty"`
	Label                string                              `json:"label"`
	IsIngress            bool                                `json:"is_ingress,omitempty"`
	IsLocalMachine       bool                                `json:"is_local_machine,omitempty"`
	Online               bool                                `json:"online"`
	Connecting           bool                                `json:"connecting,omitempty"`
	Direct               bool                                `json:"direct,omitempty"`
	ActiveRoute          string                              `json:"active_route,omitempty"`
	ActiveEndpoint       string                              `json:"active_endpoint,omitempty"`
	IrohPathKind         string                              `json:"iroh_path_kind,omitempty"`
	TailscaleRelay       string                              `json:"tailscale_relay,omitempty"`
	TailscaleDirectAddr  string                              `json:"tailscale_direct_addr,omitempty"`
	RTTMs                int                                 `json:"rtt_ms,omitempty"`
	DisconnectCount      int                                 `json:"disconnect_count,omitempty"`
	LastDisconnectReason string                              `json:"last_disconnect_reason,omitempty"`
	PresenceState        kongproto.NodePresenceState         `json:"presence_state,omitempty"`
	PresenceReason       string                              `json:"presence_reason,omitempty"`
	LastSeenAtMs         int64                               `json:"last_seen_at_ms,omitempty"`
	Dormant              bool                                `json:"dormant,omitempty"`
	AuthFailed           bool                                `json:"auth_failed,omitempty"`
	AuthError            string                              `json:"auth_error,omitempty"`
	LastError            string                              `json:"last_error,omitempty"`
	ChannelStatuses      []meshconn.ChannelStatus            `json:"channel_statuses,omitempty"`
	Endpoints            []string                            `json:"endpoints,omitempty"`
	TLSFingerprint       string                              `json:"tls_fingerprint,omitempty"`
	IrohRelayURL         string                              `json:"iroh_relay_url,omitempty"`
	IrohDirectAddrs      []string                            `json:"iroh_direct_addrs,omitempty"`
	Capabilities         *kongproto.NodeCapabilities         `json:"capabilities,omitempty"`
	NodeCard             *kongproto.NodeCard                 `json:"node_card,omitempty"`
	TranslateReady       bool                                `json:"translate_ready,omitempty"`
	AllowMeshBorrow      bool                                `json:"allow_mesh_borrow,omitempty"`
	AgentIndex           agentproto.IndexSnapshot            `json:"agent_index"`
	AgentIndexUnchanged  bool                                `json:"agent_index_unchanged,omitempty"`
	AgentIndexDeltas     []agentproto.IndexDelta             `json:"agent_index_deltas,omitempty"`
	Terminals            []kongproto.SessionInfo             `json:"terminals,omitempty"`
	Drafts               map[string]agentproto.ComposerDraft `json:"drafts"`
	NodeConfig           *kongproto.NodeConfig               `json:"node_config,omitempty"`
	Extensions           []ExtensionStatusInfo               `json:"extensions,omitempty"`
	AccountLimits        []kongproto.ProviderAccountLimits   `json:"account_limits,omitempty"`
}

// MeshNodesListInput configures mesh.nodes.list. When StatusOnly is true, heavy
// per-node AgentIndex/Terminals/Drafts/Extensions fields are omitted.
type MeshNodesListInput struct {
	StatusOnly bool `json:"status_only,omitempty"`
}

// MeshNodesListOutput is returned by `mesh.nodes.list` and broadcast via `mesh_nodes_changed`.
type MeshNodesListOutput struct {
	IngressHostID string            `json:"ingress_host_id"`
	Nodes         []MeshNodeSummary `json:"nodes"`
}

// MeshProfileSyncInput / Output synchronize MeshProfile between mesh peers.
type MeshProfileSyncInput struct {
	Profile      kongproto.MeshProfile `json:"profile"`
	Forwarded    bool                  `json:"forwarded,omitempty"`
	SenderHostID string                `json:"sender_host_id,omitempty"`
	Hops         int                   `json:"hops,omitempty"`
}

type MeshProfileSyncOutput struct {
	Profile kongproto.MeshProfile `json:"profile"`
	Changed bool                  `json:"changed"`
}

// MeshPeersReconcileInput optionally targets one peer (or all disconnected peers)
// for a manual reconnect and CloudKit credential refresh.
type MeshPeersReconcileInput struct {
	HostID    string `json:"host_id,omitempty"`
	Retry     bool   `json:"retry,omitempty"`
	ProbeOnce bool   `json:"probe_once,omitempty"`
}

// LinkDirectionStats reports live transport path, latency, and byte counters
// for one direction (outbound or inbound) of a peer control link.
type LinkDirectionStats struct {
	Connected           bool   `json:"connected"`
	SharedBidirectional bool   `json:"shared_bidirectional,omitempty"`
	Transport           string `json:"transport,omitempty"`
	PathKind            string `json:"path_kind,omitempty"`
	RelayNode           string `json:"relay_node,omitempty"`
	RemoteAddr          string `json:"remote_addr,omitempty"`
	RTTMs               int    `json:"rtt_ms,omitempty"`
	TxBytes             uint64 `json:"tx_bytes,omitempty"`
	RxBytes             uint64 `json:"rx_bytes,omitempty"`
	ConnectedAtMs       int64  `json:"connected_at_ms,omitempty"`
	CurrentMTU          int64  `json:"current_mtu,omitempty"`
	SentPackets         uint64 `json:"sent_packets,omitempty"`
	LostPackets         uint64 `json:"lost_packets,omitempty"`
	BandwidthEstBps     uint64 `json:"bandwidth_est_bps,omitempty"`
}

// MeshPeerLinkStats summarizes both outbound and inbound control links for one peer.
type MeshPeerLinkStats struct {
	ID         string             `json:"id"`
	HostID     string             `json:"host_id,omitempty"`
	Label      string             `json:"label"`
	Online     bool               `json:"online"`
	Connecting bool               `json:"connecting,omitempty"`
	Outbound   LinkDirectionStats `json:"outbound"`
	Inbound    LinkDirectionStats `json:"inbound"`
	LastError  string             `json:"last_error,omitempty"`
}

// MeshLinksStatsOutput is returned on demand by `mesh.links.stats`.
type MeshLinksStatsOutput struct {
	SampledAtMs   int64               `json:"sampled_at_ms"`
	IngressHostID string              `json:"ingress_host_id,omitempty"`
	IngressLabel  string              `json:"ingress_label,omitempty"`
	Peers         []MeshPeerLinkStats `json:"peers"`
}

// MeshTailscaleBootstrapInput requests a peer-scoped token and full channel manifest
// over an already Tailscale-authenticated control link.
type MeshTailscaleBootstrapInput struct {
	PeerHostID string `json:"peer_host_id"`
	PeerLabel  string `json:"peer_label,omitempty"`
}

// MeshTailscaleBootstrapOutput carries a scoped peer token and full NodeCard
// (LAN, Tailscale, P2P, Relay) for automatic multi-channel upgrade.
type MeshTailscaleBootstrapOutput struct {
	Token string             `json:"token"`
	Card  kongproto.NodeCard `json:"card"`
}
