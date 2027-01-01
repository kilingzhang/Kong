package kongdb

import "errors"

// FileName is the canonical SQLite database filename under <StateDir>/kong.db.
const FileName = "kong.db"

// CurrentSchemaVersion is the active kong.db schema migration version.
const CurrentSchemaVersion = 22

// ErrUnsupported indicates SQLite server storage is unavailable on mobile client builds.
var ErrUnsupported = errors.New("kongdb is unsupported on mobile client builds")

// NodeIdentity mirrors the singleton row (singleton = 1) in node_identity.
type NodeIdentity struct {
	HostID        string
	IrohSecretHex string
	CreatedAtMs   int64
	UpdatedAtMs   int64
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
	Disabled     bool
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

// BotLogRow mirrors one row in bot_log: one thing a bot did on its own.
type BotLogRow struct {
	ID        int64
	BotID     string
	AtMs      int64
	Kind      string
	Status    string
	Title     string
	Text      string
	TurnID    string
	RoutineID string
}

// BotTalkRow mirrors one row in bot_talk: one message of a bot's chat.
type BotTalkRow struct {
	AtMs int64
	Who  string // BotTalkUser, or empty for the bot
	Text string
}

// BotTalkUser is who a message of the user is from.
const BotTalkUser = "user"

// BotMemoryEntry mirrors one row in bot_memories: one thing a bot remembers.
type BotMemoryEntry struct {
	ID        string
	BotID     string
	Content   string
	Temporary bool
	Source    string
	SaidAtMs  int64
	SavedAtMs int64
	Uses      int
}

// BotMemoryArchive says why a memory goes to the archive, and which one took
// its place.
type BotMemoryArchive struct{ ID, Reason, Into string }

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

// RoomRow mirrors one row in rooms: a summary of the room its records make.
type RoomRow struct {
	ID          string
	ProjectID   string
	Title       string
	State       string
	LastSeq     int64
	CreatedAtMs int64
	UpdatedAtMs int64
}

// RoomRecordRow mirrors one row in room_records.
type RoomRecordRow struct {
	Seq      int64
	AtMs     int64
	Author   string
	Kind     string
	BodyJSON string
}

// IssueRow mirrors one row in issues: a summary of the issue its records make.
type IssueRow struct {
	ID            string
	Number        int64
	ProjectDevice string
	ProjectID     string
	Title         string
	State         string
	MovedTo       string
	SummaryJSON   string
	LastSeq       int64
	CreatedAtMs   int64
	UpdatedAtMs   int64
	ClosedAtMs    int64
	DeletedAtMs   int64
}

// IssueRecordRow mirrors one row in issue_records.
type IssueRecordRow struct {
	Seq      int64
	AtMs     int64
	Author   string
	ChangeID string
	Kind     string
	BodyJSON string
}

// IssueLinkRow mirrors one row in issue_links: what an issue links, for
// finding the issues of a resource.
type IssueLinkRow struct {
	IssueID  string
	LinkID   string
	Kind     string
	Device   string
	Resource string
	Relation string
}

// FlowRow mirrors one row in flows: a summary of the run its records make.
type FlowRow struct {
	ID              string
	OwnerKind       string
	OwnerDevice     string
	OwnerID         string
	TemplateID      string
	TemplateVersion int
	State           string
	SummaryJSON     string
	LastSeq         int64
	StartedAtMs     int64
	UpdatedAtMs     int64
	EndedAtMs       int64
}

// FlowRecordRow mirrors one row in flow_records.
type FlowRecordRow struct {
	Seq      int64
	AtMs     int64
	Author   string
	ChangeID string
	Kind     string
	BodyJSON string
}

// FlowTemplateRow mirrors one row in flow_templates: one version of a
// Workflow the user keeps.
type FlowTemplateRow struct {
	ID            string
	Version       int
	ProjectDevice string
	ProjectID     string
	Name          string
	BodyJSON      string
	ChangedAtMs   int64
	DeletedAtMs   int64
}

// FlowDeclinedRow mirrors one row in flow_declined: a change the runs of a
// Workflow made that the user did not want in it. ProjectID is set where the
// offer was to a project's own version.
type FlowDeclinedRow struct {
	TemplateID string
	ProjectID  string
	Habit      string
	AtMs       int64
}

// FlowFollowedRow mirrors one row in flows_followed: the last word of a run on
// another computer that belongs to a chat or a Bot here.
type FlowFollowedRow struct {
	FlowID   string
	BodyJSON string
	AtMs     int64
}

// FlowKindRow mirrors one row in flow_kinds: one version of a kind of node
// the user made.
type FlowKindRow struct {
	ID          string
	Version     int
	Name        string
	BodyJSON    string
	ChangedAtMs int64
	DeletedAtMs int64
}

// IssueChangeRow mirrors one row in issue_changes: one file a session changed,
// and what it held then. Repo is the folder that all working folders of the
// repository share, Folder the one the session worked in, and Path the file's
// place in it. A commit that names an issue without any such change has a row
// without a path.
type IssueChangeRow struct {
	ID            int64
	Repo          string
	Folder        string
	Path          string
	Blob          string
	SessionDevice string
	SessionID     string
	TurnID        string
	AtMs          int64
	IssueDevice   string
	IssueID       string
	CommitID      string
}

// IssueChangeQuery picks rows of the ledger by what is set in it.
type IssueChangeQuery struct {
	Repo          string
	Folder        string
	Path          string
	SessionDevice string
	SessionID     string
	IssueID       string
	CommitID      string
	// Open picks only what is in no commit yet.
	Open bool
}

// LentWorkspaceRow is one chat on another computer that works on a project of
// this one.
type LentWorkspaceRow struct {
	SessionID   string
	ChatHost    string
	ProjectID   string
	State       string
	DataJSON    string
	UpdatedAtMs int64
}

// PeerNoteRow is a note that waits until another computer confirms it.
type PeerNoteRow struct {
	Seq         int64
	Device      string
	Kind        string
	BodyJSON    string
	CreatedAtMs int64
}

// BotActivityRow is a span of what the user did on a screen.
type BotActivityRow struct {
	ID        string
	Device    string
	StartMs   int64
	EndMs     int64
	Status    string
	Attempts  int
	RetryMs   int64
	DataJSON  string
	WordsJSON string // empty in a list
}

// BotUsageRow mirrors one row in bot_usage: what one owner used of a bot's
// tokens on one day.
type BotUsageRow struct {
	Day    string // "YYYY-MM-DD" in the bots' time zone
	BotID  string
	Kind   string
	Owner  string
	Calls  int64
	Tokens int64
	Input  int64
	Cached int64
	Output int64
}

// BotConvRow mirrors one row in bot_convs: one conversation of a talker.
type BotConvRow struct {
	ID       int64
	BotID    string
	Thread   string
	StartMs  int64
	EndMs    int64 // 0 while it goes on
	Tokens   int64 // its size after the last turn
	Summary  string
	ToldJSON string
}

// BotPlaceRow mirrors one row in bot_places: how far a reader has read a source.
type BotPlaceRow struct {
	Reader string
	Source string
	Mark   string
	AtMs   int64
}

// SessionDigestRow mirrors one row in session_digests.
type SessionDigestRow struct {
	SessionID string
	Text      string
	Position  int64
	AtMs      int64
}

// UserTraceRow mirrors one row in user_traces: one thing the user did.
type UserTraceRow struct {
	ID      int64
	AtMs    int64
	Device  string
	Kind    string
	Subject string
	Detail  string
}

// UserWordsRow mirrors one row in user_words: a message the user wrote.
type UserWordsRow struct {
	ID        int64
	AtMs      int64
	SessionID string
	BotID     string // written to this bot
	Text      string
}

// InterestRow mirrors one row in interests: something the user cares about.
type InterestRow struct {
	ID        string
	ChangedMs int64
	DataJSON  string
}

// OwnWorkRow mirrors one row in bot_own_work: a piece of work a bot carries on
// of its own accord.
type OwnWorkRow struct {
	ID       string
	BotID    string
	MadeMs   int64
	DataJSON string
}

// BotSayingRow mirrors one row in bot_sayings: something a bot wanted to say
// on its own.
type BotSayingRow struct {
	ID       string
	BotID    string
	AtMs     int64
	State    string
	Subject  string
	DataJSON string
}
