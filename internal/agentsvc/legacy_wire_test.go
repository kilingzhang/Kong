package agentsvc

import (
	"encoding/json"
	"testing"
)

func TestIndexSnapshotUnmarshalAcceptsLegacyV1Sessions(t *testing.T) {
	raw := []byte(`{
  "projects": [{"id": "proj-1", "name": "Demo", "root_path": "/tmp/demo", "created_at": 1, "updated_at": 2}],
  "sessions": [
    {
      "id": "sess-root",
      "project_id": "proj-1",
      "thread_id": "thr-root",
      "title": "Root",
      "engine": "antigravity",
      "model": "gemini-4-carbon",
      "reasoning_effort": "high",
      "sandbox_mode": "danger-full-access",
      "goal": {"objective": "Ship", "status": "active", "tokensUsed": 12, "tokenBudget": 500},
      "status": "idle",
      "created_at": 10,
      "updated_at": 20
    },
    {
      "id": "sess-side",
      "project_id": "proj-1",
      "parent_session_id": "sess-root",
      "side_chat": true,
      "side_chat_retained": true,
      "side_chat_forked": true,
      "side_chat_own_turn_ids": ["turn-side"],
      "merge_back_pending": true,
      "sandbox_mode": "read-only",
      "status": "idle",
      "created_at": 30,
      "updated_at": 40
    }
  ],
  "archived_sessions": [
    {
      "id": "sess-archived",
      "project_id": "proj-1",
      "side_chat": false,
      "status": "idle",
      "created_at": 50,
      "updated_at": 60
    }
  ],
  "revision": 7
}`)

	var snap IndexSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("unmarshal legacy index: %v", err)
	}
	if snap.Revision != 7 || len(snap.Projects) != 1 || len(snap.Sessions) != 2 || len(snap.ArchivedSessions) != 1 {
		t.Fatalf("unexpected snapshot shape: %+v", snap)
	}

	root := snap.Sessions[0]
	if root.Lineage.Kind != LineageKindRoot || root.RuntimeMode != RuntimeModeFullAccess {
		t.Fatalf("root session was not lifted to v2: %+v", root)
	}
	if root.UserSelection.Driver != DriverACP || root.UserSelection.ProviderInstanceID != "acp:antigravity" {
		t.Fatalf("legacy engine was not mapped: %+v", root.UserSelection)
	}
	if root.ActiveNativeThreadID() != "thr-root" {
		t.Fatalf("legacy thread_id was not bound: %+v", root.ProviderThreads)
	}
	if root.Schedulers.Goal == nil || root.Schedulers.Goal.MaxTokens != 500 || root.Schedulers.Goal.UsedTokens != 12 {
		t.Fatalf("legacy goal was not migrated: %+v", root.Schedulers.Goal)
	}

	side := snap.Sessions[1]
	if side.Lineage.Kind != LineageKindSideChatRetained || side.SideChat == nil {
		t.Fatalf("legacy side chat lineage was not migrated: %+v", side)
	}
	if !side.SideChat.ForkedFromParent || !side.SideChat.MergeBackPending || side.SideChat.MergeBackSourceSessionID != "" {
		t.Fatalf("legacy side chat state was not migrated: %+v", side.SideChat)
	}
	if len(side.SideChat.OwnTurnIDs) != 1 || side.SideChat.OwnTurnIDs[0] != "turn-side" {
		t.Fatalf("legacy side chat turns were not migrated: %+v", side.SideChat)
	}
	if side.RuntimeMode != RuntimeModeReadOnly {
		t.Fatalf("legacy runtime mode was not preserved: %q", side.RuntimeMode)
	}
	if snap.ArchivedSessions[0].Lineage.Kind != LineageKindRoot {
		t.Fatalf("archived legacy session was not normalized: %+v", snap.ArchivedSessions[0])
	}
}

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
		t.Fatalf("corrupt v2 session must not fall back to a legacy shape: %+v", snap.Sessions)
	}
}

func TestSessionUnmarshalAcceptsLegacyV1(t *testing.T) {
	raw := []byte(`{
  "id": "sess-side",
  "project_id": "proj-1",
  "parent_session_id": "sess-root",
  "side_chat": true,
  "side_chat_retained": true,
  "thread_id": "thr-side",
  "branch": "feature/demo",
  "title_pending": true,
  "engine": "claude",
  "model": "opus",
  "sandbox_mode": "workspace-write",
  "status": "idle",
  "created_at": 10,
  "updated_at": 20
}`)

	var sess Session
	if err := json.Unmarshal(raw, &sess); err != nil {
		t.Fatalf("unmarshal legacy session: %v", err)
	}
	if sess.ID != "sess-side" || sess.Lineage.Kind != LineageKindSideChatRetained {
		t.Fatalf("legacy session was not lifted: %+v", sess)
	}
	if sess.Lineage.ParentSessionID != "sess-root" || sess.ActiveNativeThreadID() != "thr-side" {
		t.Fatalf("legacy lineage or thread was lost: %+v", sess)
	}
	if sess.Branch != "feature/demo" || !sess.TitlePending {
		t.Fatalf("legacy branch or title state was lost: %+v", sess)
	}
	if sess.UserSelection.Driver != DriverClaude || sess.RuntimeMode != RuntimeModeWorkspaceWrite {
		t.Fatalf("legacy profile was not lifted: %+v", sess)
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
		t.Fatalf("v2 markers must take precedence over a legacy side_chat bool: %+v", sess)
	}
}

func TestHydrateResultUnmarshalAcceptsLegacySession(t *testing.T) {
	raw := []byte(`{
  "session": {
    "id": "sess-root",
    "project_id": "proj-1",
    "thread_id": "thr-root",
    "engine": "antigravity",
    "model": "gemini-4-carbon",
    "sandbox_mode": "read-only",
    "status": "idle",
    "created_at": 10,
    "updated_at": 20
  },
  "turns": [{"turn_id": "turn-1", "status": "completed", "items": []}],
  "has_earlier_turns": false,
  "last_seq": 42
}`)

	var out HydrateResult
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal legacy hydrate result: %v", err)
	}
	if out.Session.Lineage.Kind != LineageKindRoot || out.Session.ActiveNativeThreadID() != "thr-root" {
		t.Fatalf("hydrate session was not lifted: %+v", out.Session)
	}
	if out.Session.RuntimeMode != RuntimeModeReadOnly || out.Session.UserSelection.Driver != DriverACP {
		t.Fatalf("hydrate session profile was not lifted: %+v", out.Session)
	}
	if len(out.Turns) != 1 || out.Turns[0].TurnID != "turn-1" || out.LastSeq != 42 {
		t.Fatalf("hydrate payload was altered: %+v", out)
	}
}
