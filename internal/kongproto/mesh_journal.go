package kongproto

// LinkJournalEntry is one entry of a device's link journal: a link coming
// up or going down, a path change, a restart notice, a protocol mismatch, a
// pause of calls to one method, or a flood alarm. Metadata only.
type LinkJournalEntry struct {
	AtMs int64 `json:"at_ms"`
	// Count and LastAtMs fold repeats: the same event and reason for the
	// same device in a row, such as every failed redial of a device that
	// is off.
	Count    int   `json:"count,omitempty"`
	LastAtMs int64 `json:"last_at_ms,omitempty"`
	// Device is the other device's key.
	Device string `json:"device"`
	// Event is "up", "down", "path_changed", "measured", "restarting",
	// "update_required", "paused" or "flood_detected".
	Event string `json:"event"`
	State string `json:"state,omitempty"`
	// Reason says why: for "path_changed" "dead", "cheaper", "worse", "lan",
	// "screen" or "first" (see PathMove); for "paused" the error code of the
	// failure that paused the calls.
	Reason       string `json:"reason,omitempty"`
	Path         string `json:"path,omitempty"`
	RTTMs        int64  `json:"rtt_ms,omitempty"`
	LossPermille int64  `json:"loss_permille,omitempty"`
	// PeerBuild and PeerKind come from the other device's hello ("up").
	PeerBuild string `json:"peer_build,omitempty"`
	PeerKind  string `json:"peer_kind,omitempty"`
	// Method is the method a "paused" or "flood_detected" entry is about.
	Method string `json:"method,omitempty"`
	// PausedMs is how long a "paused" entry's calls are refused.
	PausedMs int64 `json:"paused_ms,omitempty"`
	// Move is what a "path_changed" left and took.
	Move *PathMove `json:"move,omitempty"`
}

// PathMove is the road a link left and the road it took, each as the path
// selector measured it when it decided to move.
type PathMove struct {
	// From is empty for a link's first path.
	From PathRoad `json:"from,omitzero"`
	To   PathRoad `json:"to"`
	// HoldMs is how long the road taken had to stay cheaper first; zero
	// for a move that is not held (dead, worse, lan, screen, first).
	HoldMs int64 `json:"hold_ms,omitempty"`
}

// PathRoad is one road of a move. A road not in use is measured as it
// would carry the link: its RTT is the round trip it would have.
type PathRoad struct {
	// Path is "lan", "direct", "tailnet" or "relay".
	Path         string `json:"path"`
	Addr         string `json:"addr,omitempty"`
	RTTMs        int64  `json:"rtt_ms"`
	LossPermille int64  `json:"loss_permille,omitempty"`
}

// RequestJournalEntry is a request to another device that failed, or took
// longer than 2 s or half its deadline, and where its time went.
type RequestJournalEntry struct {
	AtMs       int64  `json:"at_ms"`
	Device     string `json:"device"`
	DeviceKind string `json:"device_kind,omitempty"`
	Method     string `json:"method"`
	Lane       string `json:"lane"`
	DurationMs int64  `json:"duration_ms"`
	DeadlineMs int64  `json:"deadline_ms,omitempty"`
	// Outcome is "ok" for a slow request that succeeded, otherwise the
	// error code.
	Outcome string `json:"outcome"`
	Path    string `json:"path,omitempty"`
	// QueuedMs is how long the request waited for its lane.
	QueuedMs int64 `json:"queued_ms,omitempty"`
	// StreamWaitMs is how long it then waited for a stream on the link. A
	// request that waited here never reached the other device.
	StreamWaitMs int64 `json:"stream_wait_ms,omitempty"`
	// ReplyStartMs is when the reply began, from the start; zero when no
	// reply came.
	ReplyStartMs int64 `json:"reply_start_ms,omitempty"`
	// HandlerMs is how long the other device's handler ran, by its own
	// account (the reply's Kong-Handler-Ms).
	HandlerMs int64 `json:"handler_ms,omitempty"`
	// ReplyBytes is how many bytes of the reply arrived.
	ReplyBytes int64 `json:"reply_bytes,omitempty"`
}

// MeshJournal is the link and request journal of one device.
type MeshJournal struct {
	// Device is the device's key; Label and Kind name it.
	Device   string                `json:"device"`
	Label    string                `json:"label,omitempty"`
	Kind     string                `json:"kind,omitempty"`
	Links    []LinkJournalEntry    `json:"links"`
	Requests []RequestJournalEntry `json:"requests"`
	// UploadedAtMs is when a phone last uploaded this journal.
	UploadedAtMs int64 `json:"uploaded_at_ms,omitempty"`
}

// MeshLinksJournalOutput is returned by mesh.links.journal: this device's
// journal and the journals phones uploaded to it.
type MeshLinksJournalOutput struct {
	SampledAtMs int64         `json:"sampled_at_ms"`
	Self        MeshJournal   `json:"self"`
	Phones      []MeshJournal `json:"phones,omitempty"`
}

// MeshJournalUploadInput carries a phone's whole journal to a computer.
type MeshJournalUploadInput struct {
	Journal MeshJournal `json:"journal"`
}
