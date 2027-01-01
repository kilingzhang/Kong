package kit

// ModelPickerUI is the popover state of one model field.
type ModelPickerUI struct {
	Open bool
	// ListOpen shows the models instead of the effort, on a computer.
	ListOpen bool
	Query    string
	// Scope is the agent whose models show, or the favorites. Empty stands for
	// the agent that is picked.
	Scope string
	// Expanded shows all models of a long list.
	Expanded bool
}

// Close closes the popover and clears its search.
func (p *ModelPickerUI) Close() {
	p.Open = false
	p.ListOpen = false
	p.Query = ""
}

// Reset closes the popover and returns its filters to the engine's defaults.
func (p *ModelPickerUI) Reset(engine string) {
	p.Close()
	p.Scope = engine
	p.Expanded = false
}

// ModelRuntimeFieldsOpts points the shared model and runtime mode fields at a form's draft.
type ModelRuntimeFieldsOpts struct {
	// Key keeps the popover and runtime select of different forms apart.
	// A nil RuntimeMode hides the Runtime mode field.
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
}
