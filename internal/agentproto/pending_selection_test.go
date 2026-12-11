package agentproto

import (
	"encoding/json"
	"testing"
)

func TestPendingSelectionSurvivesCloneWireAndJSON(t *testing.T) {
	sess := Session{
		ID:            "sess-1",
		UserSelection: ExecutionProfile{Driver: DriverCodex, ProviderInstanceID: "codex:default", Model: "gpt-a"},
		PendingSelection: &ExecutionProfile{
			Driver: DriverClaude, ProviderInstanceID: "claude:default", Model: "claude-b", Effort: "high",
		},
	}

	clone := CloneSession(sess)
	if clone.PendingSelection == nil || clone.PendingSelection.Model != "claude-b" {
		t.Fatalf("expected CloneSession to keep pending selection, got %+v", clone.PendingSelection)
	}
	clone.PendingSelection.Model = "claude-c"
	if sess.PendingSelection.Model != "claude-b" {
		t.Fatal("expected CloneSession to deep-copy pending selection")
	}

	wire := ProjectSessionForWire(sess)
	if wire.PendingSelection == nil || wire.PendingSelection.Model != "claude-b" {
		t.Fatalf("expected wire session to keep pending selection, got %+v", wire.PendingSelection)
	}

	data, err := json.Marshal(sess)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded Session
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if decoded.PendingSelection == nil || decoded.PendingSelection.Model != "claude-b" {
		t.Fatalf("expected JSON round-trip to keep pending selection, got %+v", decoded.PendingSelection)
	}
}
