package prefs

import (
	"maps"
	"slices"
)

// TaskPreferences is how this device shows the Tasks page (docs/specs/tasks.md
// 10.2). The zero value is how the page starts.
type TaskPreferences struct {
	// Board shows the board in place of the list.
	Board bool `json:"board,omitempty"`
	// Group and Order say how open tasks are grouped, and ordered in a group.
	Group     string `json:"group,omitempty"`
	Order     string `json:"order,omitempty"`
	ShowEmpty bool   `json:"showEmpty,omitempty"`
	// Parts are the parts of a row the user turned on or off.
	Parts map[string]bool `json:"parts,omitempty"`
	// Filters are the values a property may have, by property.
	Filters map[string][]string `json:"filters,omitempty"`
	// Folded are the groups that show their band alone.
	Folded []string `json:"folded,omitempty"`
	// Home is the device a new task was kept on last.
	Home string `json:"home,omitempty"`
}

// Clone copies t, so that changing the copy leaves t as it is.
func (t TaskPreferences) Clone() TaskPreferences {
	t.Parts = maps.Clone(t.Parts)
	t.Folded = slices.Clone(t.Folded)
	filters := t.Filters
	if t.Filters = nil; len(filters) > 0 {
		t.Filters = make(map[string][]string, len(filters))
		for k, v := range filters {
			t.Filters[k] = slices.Clone(v)
		}
	}
	return t
}

// WorkflowPreferences is how this device shows the Workflow page
// (docs/specs/workflows.md 4.8).
type WorkflowPreferences struct {
	// TalkShut keeps the chat beside the canvas away until the user asks for it.
	TalkShut bool `json:"talkShut,omitempty"`
}
