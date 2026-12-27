package kit

import "time"

// ModelPickerUI is the popover state of one model field.
type ModelPickerUI struct {
	Open           bool
	ListOpen       bool
	Query          string
	Scope          string
	FavOnly        bool
	Expanded       bool
	OpenedAt       time.Time
	StageChangedAt time.Time
}

// Close closes the popover and clears its search.
func (p *ModelPickerUI) Close() {
	p.Open = false
	p.ListOpen = false
	p.Query = ""
	p.OpenedAt = time.Time{}
}

// Reset closes the popover and returns its filters to the engine's defaults.
func (p *ModelPickerUI) Reset(engine string) {
	p.Close()
	p.Scope = engine
	p.FavOnly = false
	p.Expanded = false
}

// ModelRuntimeFieldsOpts points the shared model and runtime mode fields at a form's draft.
type ModelRuntimeFieldsOpts struct {
	// Key keeps the popover and runtime select of different forms apart.
	// A nil RuntimeMode hides the Runtime mode field. NameAgent heads the model
	// with the agent it belongs to; Bare leaves the heading out, where the
	// place says whose model it is.
	Key         string
	ServerID    string
	Cwd         string
	Engine      *string
	Model       *string
	Effort      *string
	ServiceTier *string
	RuntimeMode *string
	Picker      *ModelPickerUI
	Disabled    bool
	NameAgent   bool
	Bare        bool
}
