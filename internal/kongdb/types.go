package kongdb

import "errors"

// FileName is the canonical SQLite database filename under <StateDir>/kong.db.
const FileName = "kong.db"

// CurrentSchemaVersion is the active kong.db schema migration version.
const CurrentSchemaVersion = 9

// ErrUnsupported indicates SQLite server storage is unavailable on mobile client builds.
var ErrUnsupported = errors.New("kongdb is unsupported on mobile client builds")

// NodeIdentity mirrors the singleton row (singleton = 1) in node_identity.
type NodeIdentity struct {
	HostID             string
	IrohSecretHex      string
	ICloudAccountScope string
	ICloudTokenID      string
	CreatedAtMs        int64
	UpdatedAtMs        int64
}

// PeerNodeRow mirrors one row in peer_nodes.
type PeerNodeRow struct {
	ID           string
	HostID       string
	Label        string
	Source       string // "icloud" | "paired" | "ssh"
	NodeCardJSON string
	SSHEndpoint  string
	SSHAgent     string
	AccessToken  string
	Disabled     bool
	AuthFailed   bool
	AuthError    string
	CreatedAtMs  int64
	UpdatedAtMs  int64
}

// DeviceRow mirrors one row in devices: one entry of the user's devices list.
// See kongproto.DeviceEntry for the merge rules.
type DeviceRow struct {
	Key       string
	Name      string
	Kind      string
	InfoAtMs  int64
	Removed   bool
	AddedVia  string
	StateAtMs int64
	ChangedBy string
}

// PairedDeviceRow mirrors one row in paired_devices.
type PairedDeviceRow struct {
	ID               string
	TokenSHA256      string
	TokenPlaintext   string
	Kind             string // "icloud" | "paired"
	DeviceID         string
	PairingDeviceKey string
	LinkEndpoint     string
	Label            string
	ScreenView       bool
	DesktopControl   bool
	RemoteExec       bool
	AuthzVersion     int
	CreatedAtMs      int64
	LastSeenAtMs     int64
}

// ConfigRow mirrors one row in configs.
type ConfigRow struct {
	Key          string
	Revision     int64
	OriginHostID string
	UpdatedAtMs  int64
	ValueJSON    string
}

// ProjectRow mirrors one row in projects.
type ProjectRow struct {
	ID          string
	Name        string
	RootPath    string
	SortOrder   int
	Archived    bool
	DataJSON    string
	UpdatedAtMs int64
}

// SessionRow mirrors one row in sessions.
type SessionRow struct {
	ID          string
	ProjectID   string
	Provider    string
	Status      string
	Archived    bool
	Background  bool
	SortOrder   int
	DataJSON    string
	UpdatedAtMs int64
}

// ExecutionProfileRow mirrors one row in execution_profiles.
type ExecutionProfileRow struct {
	ID          string
	DataJSON    string
	UpdatedAtMs int64
}

// AgentStoreMeta persists global agent store metadata in configs['agent_store_meta'].
type AgentStoreMeta struct {
	Revision             uint64   `json:"revision"`
	DismissedWarnings    []string `json:"dismissed_warnings,omitempty"`
	BackgroundSessionIDs []string `json:"background_session_ids,omitempty"`
}

// AgentStoreState bundles all persisted agent index tables for atomic load/save.
type AgentStoreState struct {
	Meta        AgentStoreMeta
	Projects    []ProjectRow
	Sessions    []SessionRow
	Profiles    []ExecutionProfileRow
	UpdatedAtMs int64
}

// DraftRow mirrors one row in drafts.
type DraftRow struct {
	Key         string
	SessionID   string
	ProjectID   string
	DataJSON    string
	UpdatedAtMs int64
}

// TurnOverlayRow mirrors one row in turn_overlays.
type TurnOverlayRow struct {
	ScopeID     string
	ItemID      string
	DataJSON    string
	UpdatedAtMs int64
}

// TranslationCacheRow mirrors one row in translation_cache.
type TranslationCacheRow struct {
	CacheKey     string
	Op           string
	Learning     bool
	Translated   string
	ReadingText  string
	PhrasesJSON  string
	BatchJSON    string
	ProviderKey  string
	Model        string
	CreatedAtMs  int64
	LastUsedAtMs int64
}

// ScheduledTaskRow mirrors one row in scheduled_tasks.
type ScheduledTaskRow struct {
	ID          string
	ProjectID   string
	Enabled     bool
	DataJSON    string
	UpdatedAtMs int64
}

// BotRow mirrors one row in bots.
type BotRow struct {
	ID            string
	Name          string
	Enabled       bool
	ChatSessionID string
	ProjectID     string
	DataJSON      string
	UpdatedAtMs   int64
}

// BotMemoryRow mirrors one row of the old bot_memory table. BotID is empty for
// the facts about the user that all bots shared.
type BotMemoryRow struct {
	ID        string
	BotID     string
	SavedBy   string
	Kind      string
	Text      string
	CreatedMs int64
	UpdatedMs int64
}

// BotRoutineRow mirrors one row in bot_routines.
type BotRoutineRow struct {
	ID        string
	BotID     string
	DataJSON  string
	UpdatedMs int64
}

// BotSessionMarkRow mirrors one row in bot_session_marks: what bots last saw of a session.
type BotSessionMarkRow struct {
	SessionID string
	DataJSON  string
	UpdatedMs int64
}

// WorktreeLeaseRow mirrors one row in worktree_leases.
type WorktreeLeaseRow struct {
	ID          string
	ProjectID   string
	SessionID   string
	DataJSON    string
	UpdatedAtMs int64
}

// LiveActivityDeviceRow mirrors one row in liveactivity_devices.
type LiveActivityDeviceRow struct {
	DeviceID    string
	DataJSON    string
	UpdatedAtMs int64
}
