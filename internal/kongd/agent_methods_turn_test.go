//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"testing"
)

func TestAgentTurnStartPayloadPreservesForcedSelection(t *testing.T) {
	var in agentTurnStartPayload
	if err := json.Unmarshal([]byte(`{
		"session_id": "sess-1",
		"prompt": "switch",
		"engine": "codex",
		"model": "",
		"force_model": true,
		"force_selection_switch": true,
		"extra_context": "ctx"
	}`), &in); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	opts := in.turnOptions()
	if !opts.ForceModel {
		t.Fatal("force_model was dropped before the turn service")
	}
	if !opts.ForceSelectionSwitch {
		t.Fatal("force_selection_switch was dropped before the turn service")
	}
	if opts.Model != "" {
		t.Fatalf("model = %q, want authoritative empty selection", opts.Model)
	}
	if len(opts.UserTurnContext) != 1 || opts.UserTurnContext[0] != "ctx" {
		t.Fatalf("extra context = %#v, want [ctx]", opts.UserTurnContext)
	}
}
