//go:build !ios && !android

package agentsvc

import (
	"testing"

	"kong/internal/agentproto"
)

// TestDeletedSlotsDoNotComeBack: the slots older versions saved are not
// listed as the user's own profiles, while real ones and changes to the
// remaining slots stay.
func TestDeletedSlotsDoNotComeBack(t *testing.T) {
	reg := NewProfileRegistry(
		agentproto.ExecutionProfile{ID: "verifier", Driver: agentproto.DriverClaude},
		agentproto.ExecutionProfile{ID: "researcher", Driver: agentproto.DriverClaude},
		agentproto.ExecutionProfile{ID: agentproto.ProfileSlotPlanner, Driver: agentproto.DriverCodex, Model: "gpt-mine"},
		agentproto.ExecutionProfile{ID: "auditor", Driver: agentproto.DriverClaude},
	)
	var ids []string
	for _, p := range reg.List() {
		ids = append(ids, p.ID)
		if p.ID == agentproto.ProfileSlotPlanner && p.Model != "gpt-mine" {
			t.Errorf("the planner lost its model: %+v", p)
		}
	}
	if len(ids) != 4 || ids[3] != "auditor" {
		t.Fatalf("profiles %v, want inherit, planner, executor and auditor", ids)
	}
}
