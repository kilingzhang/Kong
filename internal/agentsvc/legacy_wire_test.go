package agentsvc

import (
	"encoding/json"
	"testing"
)

func TestIndexSnapshotUnmarshalKeepsV2Sessions(t *testing.T) {
	in := IndexSnapshot{
		Projects: []Project{{ID: "proj-1", Name: "Demo", RootPath: "/tmp/demo"}},
		Sessions: []Session{{
			ID:        "sess-v2",
			ProjectID: "proj-1",
			Lineage:   SessionLineage{Kind: LineageKindRoot},
			SideChat:  &SideChatState{CompletedTurnID: "turn-1"},
			UserSelection: ExecutionProfile{
				ID:                 ProfileSlotInherit,
				ProviderInstanceID: "codex:default",
				Driver:             DriverCodex,
			},
			RuntimeMode:     RuntimeModeWorkspaceWrite,
			ProviderThreads: []ProviderThreadBinding{{Ref: "pt-1", Driver: DriverCodex, ProviderInstanceID: "codex:default", NativeThreadID: "thr-1"}},
			ActiveThreadRef: "pt-1",
			Status:          "idle",
		}},
		Revision: 9,
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out IndexSnapshot
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal v2 index: %v", err)
	}
	if out.Revision != 9 || len(out.Sessions) != 1 {
		t.Fatalf("unexpected v2 snapshot: %+v", out)
	}
	got := out.Sessions[0]
	if got.Lineage.Kind != LineageKindRoot || got.SideChat == nil || got.SideChat.CompletedTurnID != "turn-1" {
		t.Fatalf("v2 side chat was altered: %+v", got)
	}
	if got.ActiveNativeThreadID() != "thr-1" || got.RuntimeMode != RuntimeModeWorkspaceWrite {
		t.Fatalf("v2 session was altered: %+v", got)
	}
}

func TestIndexSnapshotUnmarshalRejectsCorruptV2Sessions(t *testing.T) {
	raw := []byte(`{
  "sessions": [
    {"id": "sess-v2", "project_id": "proj-1", "user_selection": "broken", "status": "idle"}
  ],
  "revision": 9
}`)

	var snap IndexSnapshot
	err := json.Unmarshal(raw, &snap)
	if err == nil {
		t.Fatalf("corrupt v2 session must not decode: %+v", snap.Sessions)
	}
}

func TestSessionUnmarshalKeepsV2(t *testing.T) {
	in := Session{
		ID:        "sess-v2",
		ProjectID: "proj-1",
		Lineage:   SessionLineage{Kind: LineageKindRoot},
		SideChat:  &SideChatState{MergeBackPending: true},
		UserSelection: ExecutionProfile{
			ID:                 ProfileSlotInherit,
			ProviderInstanceID: "codex:default",
			Driver:             DriverCodex,
		},
		RuntimeMode: RuntimeModeWorkspaceWrite,
		ProviderThreads: []ProviderThreadBinding{{
			Ref:                "pt-1",
			Driver:             DriverCodex,
			ProviderInstanceID: "codex:default",
			NativeThreadID:     "thr-1",
		}},
		ActiveThreadRef: "pt-1",
		Status:          "idle",
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out Session
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal v2 session: %v", err)
	}
	if out.SideChat == nil || !out.SideChat.MergeBackPending || out.ActiveNativeThreadID() != "thr-1" {
		t.Fatalf("v2 session was altered: %+v", out)
	}
}

func TestSessionUnmarshalRejectsMixedV2AndLegacyShapes(t *testing.T) {
	raw := []byte(`{
  "id": "sess-mixed",
  "lineage": {"kind": "root"},
  "side_chat": true,
  "status": "idle"
}`)

	var sess Session
	if err := json.Unmarshal(raw, &sess); err == nil {
		t.Fatalf("legacy side_chat bool must be rejected: %+v", sess)
	}
}
