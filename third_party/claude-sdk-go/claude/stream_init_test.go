package claude

import (
	"encoding/json"
	"testing"
)

func TestApplyInitPayloadKeepsRichFieldsAcrossSparseSystemInit(t *testing.T) {
	s := &Session{}
	s.applyInitPayload(json.RawMessage(`{
		"session_id": "native-1",
		"models": [{"value": "claude-opus-4-6"}, {"value": "claude-sonnet-4-6"}],
		"capabilities": {"mcp": true, "prompt_suggestions": true}
	}`))
	// Streams may follow the initialize response with a bare system/init frame
	// that only repeats the session ID; it must not erase models or capabilities.
	s.applyInitPayload(json.RawMessage(`{"session_id": "native-1"}`))

	info := s.InitInfo()
	if info == nil {
		t.Fatal("InitInfo = nil, want merged init payload")
	}
	if len(info.Models) != 2 {
		t.Fatalf("models = %+v, want 2 entries", info.Models)
	}
	if !info.Capabilities["mcp"] || !info.Capabilities["prompt_suggestions"] {
		t.Fatalf("capabilities = %+v, want mcp and prompt_suggestions preserved", info.Capabilities)
	}

	// A later frame carrying its own models replaces the previous list while
	// retaining fields it does not mention.
	s.applyInitPayload(json.RawMessage(`{"models": [{"value": "claude-haiku-4-5"}]}`))
	info = s.InitInfo()
	if len(info.Models) != 1 || info.Models[0].Value != "claude-haiku-4-5" {
		t.Fatalf("models after update = %+v, want the later list", info.Models)
	}
	if info.SessionID != "native-1" {
		t.Fatalf("session ID = %q, want preserved native-1", info.SessionID)
	}
}
