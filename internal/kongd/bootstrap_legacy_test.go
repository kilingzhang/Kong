package kongd

import (
	"encoding/json"
	"testing"

	"kong/internal/agentsvc"
)

func TestBootstrapOutputAcceptsLegacySideChatBool(t *testing.T) {
	raw := []byte(`{
  "client_id": "legacy-client",
  "server_status": {"api_revision": 1, "version": "0.2.9"},
  "state": {"revision": 1},
  "agent_index": {
    "projects": [{"id": "proj-1", "name": "Demo", "root_path": "/tmp/demo"}],
    "sessions": [
      {"id": "sess-root", "project_id": "proj-1", "thread_id": "thr-root", "status": "idle"},
      {"id": "sess-side", "project_id": "proj-1", "parent_session_id": "sess-root", "side_chat": true, "status": "idle"}
    ],
    "revision": 3
  }
}`)

	var boot BootstrapOutput
	if err := json.Unmarshal(raw, &boot); err != nil {
		t.Fatalf("legacy bootstrap must decode: %v", err)
	}
	if len(boot.AgentIndex.Sessions) != 2 {
		t.Fatalf("expected 2 sessions, got %+v", boot.AgentIndex.Sessions)
	}
	root := boot.AgentIndex.Sessions[0]
	if root.Lineage.Kind != agentsvc.LineageKindRoot || root.ActiveNativeThreadID() != "thr-root" {
		t.Fatalf("legacy root session was not upgraded: %+v", root)
	}
	side := boot.AgentIndex.Sessions[1]
	if side.Lineage.Kind != agentsvc.LineageKindSideChatFleeting || side.SideChat == nil {
		t.Fatalf("legacy side chat was not upgraded: %+v", side)
	}
}
