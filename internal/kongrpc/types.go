package kongrpc

import (
	"encoding/json"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// BootstrapInput configures server.bootstrap payload projection.
type BootstrapInput struct {
	WantDataTickets bool `json:"want_data_tickets,omitempty"`
	// Lite omits heavyweight desktop-only fields (hosts, extension catalog,
	// plugins, and shared key-value state) for remote multi-host connections
	// and fast-resume reconnects that only consume server_status, agent_index,
	// terminals, and data_tickets.
	Lite bool `json:"lite,omitempty"`
	// PeerOnly omits transitive mesh_nodes and desktop-only directory fields
	// when one kongd server bootstraps a direct peer connection, preventing
	// N-way agent_index amplification across the mesh.
	PeerOnly bool `json:"peer_only,omitempty"`
	// OmitArchived omits ArchivedSessions from AgentIndex (and peer MeshNodes)
	// so clients can fetch archived sessions on demand when the archive view opens.
	OmitArchived bool `json:"omit_archived,omitempty"`
	// KnownIndexRevision and KnownInstanceID let reconnecting clients and peers
	// skip re-transferring AgentIndex (or receive incremental AgentIndexDeltas)
	// when the server's process instance matches.
	KnownIndexRevision uint64 `json:"known_index_revision,omitempty"`
	KnownInstanceID    string `json:"known_instance_id,omitempty"`
	// KnownPeerRevisions maps peer node IDs (or HostIDs) to the client's cached
	// (InstanceID, Revision) so server.bootstrap skips unchanged peer indexes or
	// sends incremental AgentIndexDeltas inside MeshNodes.
	KnownPeerRevisions map[string]kongproto.PeerIndexCursor `json:"known_peer_revisions,omitempty"`
	// NeedLegacyDevicePreferences asks the ingress server for the raw MeshProfile
	// snapshot captured before screen/notification/shortcut/update/terminal
	// interaction/remote-desktop/composer settings moved to per-device storage.
	// A client requests it once, adopts the moved values locally, and stops.
	NeedLegacyDevicePreferences bool `json:"need_legacy_device_preferences,omitempty"`
}

type BootstrapOutput struct {
	ClientID            string                              `json:"client_id"`
	ServerStatus        kongproto.ServerStatus              `json:"server_status"`
	State               kongproto.StateSnapshot             `json:"state"`
	Plugins             []kongproto.PluginInfo              `json:"plugins,omitempty"`
	Extensions          []ExtensionStatusInfo               `json:"extensions,omitempty"`
	ExtCatalog          []OfficialCatalogEntry              `json:"ext_catalog,omitempty"`
	AgentIndex          agentproto.IndexSnapshot            `json:"agent_index"`
	AgentIndexUnchanged bool                                `json:"agent_index_unchanged,omitempty"`
	AgentIndexDeltas    []agentproto.IndexDelta             `json:"agent_index_deltas,omitempty"`
	Terminals           []kongproto.SessionInfo             `json:"terminals,omitempty"`
	DataTickets         map[string]string                   `json:"data_tickets,omitempty"`
	Hosts               []kongproto.HostRecord              `json:"hosts,omitempty"`
	MeshProfile         *kongproto.MeshProfile              `json:"mesh_profile,omitempty"`
	NodeConfig          *kongproto.NodeConfig               `json:"node_config,omitempty"`
	WorkspaceLayout     *kongproto.WorkspaceLayoutDocument  `json:"workspace_layout,omitempty"`
	Drafts              map[string]agentproto.ComposerDraft `json:"drafts"`
	MeshNodes           []MeshNodeSummary                   `json:"mesh_nodes,omitempty"`
	AccountLimits       []kongproto.ProviderAccountLimits   `json:"account_limits,omitempty"`
	// LegacyDevicePreferences carries the pre-migration MeshProfile JSON for a
	// client that still needs its one-time per-device settings adoption.
	LegacyDevicePreferences json.RawMessage `json:"legacy_device_preferences,omitempty"`
}
