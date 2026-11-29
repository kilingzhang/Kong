package agentsvc

import (
	"encoding/json"
	"kong/internal/agentproto"
	"testing"
)

func TestIndexSnapshotUnmarshalKeepsV2Sessions(t *testing.T) {
	in := agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Demo", RootPath: "/tmp/demo"}},
		Sessions: []agentproto.Session{{
			ID:        "sess-v2",
			ProjectID: "proj-1",
			Lineage:   agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
			SideChat:  &agentproto.SideChatState{CompletedTurnID: "turn-1"},
			UserSelection: agentproto.ExecutionProfile{
				ID:                 agentproto.ProfileSlotInherit,
				ProviderInstanceID: "codex:default",
				Driver:             agentproto.DriverCodex,
			},
			RuntimeMode:     agentproto.RuntimeModeWorkspaceWrite,
			ProviderThreads: []agentproto.ProviderThreadBinding{{Ref: "pt-1", Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default", NativeThreadID: "thr-1"}},
			ActiveThreadRef: "pt-1",
			Status:          "idle",
		}},
		Revision: 9,
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out agentproto.IndexSnapshot
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal v2 index: %v", err)
	}
	if out.Revision != 9 || len(out.Sessions) != 1 {
		t.Fatalf("unexpected v2 snapshot: %+v", out)
	}
	got := out.Sessions[0]
	if got.Lineage.Kind != agentproto.LineageKindRoot || got.SideChat == nil || got.SideChat.CompletedTurnID != "turn-1" {
		t.Fatalf("v2 side chat was altered: %+v", got)
	}
	if got.ActiveNativeThreadID() != "thr-1" || got.RuntimeMode != agentproto.RuntimeModeWorkspaceWrite {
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

	var snap agentproto.IndexSnapshot
	err := json.Unmarshal(raw, &snap)
	if err == nil {
		t.Fatalf("corrupt v2 session must not decode: %+v", snap.Sessions)
	}
}

func TestSessionUnmarshalKeepsV2(t *testing.T) {
	in := agentproto.Session{
		ID:        "sess-v2",
		ProjectID: "proj-1",
		Lineage:   agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
		SideChat:  &agentproto.SideChatState{MergeBackPending: true},
		UserSelection: agentproto.ExecutionProfile{
			ID:                 agentproto.ProfileSlotInherit,
			ProviderInstanceID: "codex:default",
			Driver:             agentproto.DriverCodex,
		},
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		ProviderThreads: []agentproto.ProviderThreadBinding{{
			Ref:                "pt-1",
			Driver:             agentproto.DriverCodex,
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
	var out agentproto.Session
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

	var sess agentproto.Session
	if err := json.Unmarshal(raw, &sess); err == nil {
		t.Fatalf("legacy side_chat bool must be rejected: %+v", sess)
	}
}
