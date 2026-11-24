package kongd

import "encoding/json"

// DevicePreferencesDocument is the persisted client preferences mirror hosted
// by kongd so any interconnected device can inspect and update this device's
// full app preferences (appearance, themes, workspace, terminal, shortcuts,
// notifications, general, advanced) or sync them globally.
type DevicePreferencesDocument struct {
	Preferences     json.RawMessage `json:"preferences,omitempty"`
	MergeShared     bool            `json:"merge_shared,omitempty"`
	UpdatedAtUnixMs int64           `json:"updated_at_unix_ms,omitempty"`
	Revision        uint64          `json:"revision,omitempty"`
	SourceClientID  string          `json:"source_client_id,omitempty"`
}

// DevicePreferencesSetInput updates this device's mirrored preferences document.
type DevicePreferencesSetInput struct {
	Preferences    json.RawMessage `json:"preferences"`
	MergeShared    bool            `json:"merge_shared,omitempty"`
	SourceClientID string          `json:"source_client_id,omitempty"`
}
