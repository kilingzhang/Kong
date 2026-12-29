package gateway

import (
	"testing"

	"kong/internal/client/prefs"
)

func TestThreadDetailsDefaultItems(t *testing.T) {
	g := &Manager{prefs: &prefs.Preferences{}}
	for id, want := range map[string]bool{
		"runContext": true, "branch": true, "gitActions": true, "diff": true, "tasks": true, "automations": true, "lineage": true, "sideChats": true,
		"openIn": true, "scripts": true, "usageLimits": true,
		"servers": false, "contextWindow": false,
	} {
		if got := g.IsThreadDetailsItemVisible(id); got != want {
			t.Errorf("%s shown by default = %v, want %v", id, got, want)
		}
	}
	if !g.IsDefaultThreadDetailsVisibility() {
		t.Error("the defaults are not the default")
	}
}
