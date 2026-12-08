package kongproto

// LinkJournalEntry is one entry of a device's link journal: a link coming
// up or going down, a path change, a restart notice, a protocol mismatch,
// or a flood alarm. Metadata only.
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
	// "update_required" or "flood_detected".
	Event        string `json:"event"`
	State        string `json:"state,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Path         string `json:"path,omitempty"`
	RTTMs        int64  `json:"rtt_ms,omitempty"`
	LossPermille int64  `json:"loss_permille,omitempty"`
	// PeerBuild and PeerKind come from the other device's hello ("up").
	PeerBuild string `json:"peer_build,omitempty"`
	PeerKind  string `json:"peer_kind,omitempty"`
	// Method is the method a flood_detected alarm is about.
	Method string `json:"method,omitempty"`
}

// RequestJournalEntry is a request to another device that failed, or took
// longer than 2 s or half its deadline.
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
