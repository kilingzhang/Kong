package kongd

import (
	"kong/internal/agentsvc"
	"kong/internal/termsvc"
)

// MeshNodeSummary describes one node visible in the mesh (either the ingress
// server itself or a direct peer), including live or cached session indexes
// and per-channel health so a single-connection client renders the entire mesh.
type MeshNodeSummary struct {
	ID              string                            `json:"id"`
	HostID          string                            `json:"host_id,omitempty"`
	Label           string                            `json:"label"`
	IsIngress       bool                              `json:"is_ingress,omitempty"`
	IsLocalMachine  bool                              `json:"is_local_machine,omitempty"`
	Online               bool                              `json:"online"`
	Connecting           bool                              `json:"connecting,omitempty"`
	Direct               bool                              `json:"direct,omitempty"`
	ActiveRoute          string                            `json:"active_route,omitempty"`
	ActiveEndpoint       string                            `json:"active_endpoint,omitempty"`
	IrohPathKind         string                            `json:"iroh_path_kind,omitempty"`
	RTTMs                int                               `json:"rtt_ms,omitempty"`
	DisconnectCount      int                               `json:"disconnect_count,omitempty"`
	LastDisconnectReason string                            `json:"last_disconnect_reason,omitempty"`
	AuthFailed           bool                              `json:"auth_failed,omitempty"`
	AuthError       string                            `json:"auth_error,omitempty"`
	LastError       string                            `json:"last_error,omitempty"`
	ChannelStatuses []ChannelStatus                   `json:"channel_statuses,omitempty"`
	Endpoints       []string                          `json:"endpoints,omitempty"`
	TLSFingerprint  string                            `json:"tls_fingerprint,omitempty"`
	IrohRelayURL    string                            `json:"iroh_relay_url,omitempty"`
	IrohDirectAddrs []string                          `json:"iroh_direct_addrs,omitempty"`
	Capabilities    *NodeCapabilities                 `json:"capabilities,omitempty"`
	NodeCard        *NodeCard                         `json:"node_card,omitempty"`
	TranslateReady  bool                              `json:"translate_ready,omitempty"`
	AllowMeshBorrow bool                              `json:"allow_mesh_borrow,omitempty"`
	AgentIndex      agentsvc.IndexSnapshot            `json:"agent_index"`
	Terminals       []termsvc.SessionInfo             `json:"terminals,omitempty"`
	Drafts          map[string]agentsvc.ComposerDraft `json:"drafts,omitempty"`
	NodeConfig      *NodeConfig                       `json:"node_config,omitempty"`
	Extensions      []ExtensionStatusInfo             `json:"extensions,omitempty"`
}

// MeshNodesListOutput is returned by `mesh.nodes.list` and broadcast via `mesh_nodes_changed`.
type MeshNodesListOutput struct {
	IngressHostID string            `json:"ingress_host_id"`
	Nodes         []MeshNodeSummary `json:"nodes"`
}

// MeshProfileSyncInput / Output synchronize MeshProfile between mesh peers.
type MeshProfileSyncInput struct {
	Profile   MeshProfile `json:"profile"`
	Forwarded bool        `json:"forwarded,omitempty"`
}

type MeshProfileSyncOutput struct {
	Profile MeshProfile `json:"profile"`
	Changed bool        `json:"changed"`
}
