package servercli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

func TestStateMigrateUpgradesV1CreatesBackupAndIsIdempotent(t *testing.T) {
	stateDir := t.TempDir()
	repoDir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	v1Raw := `{
  "version": 1,
  "revision": 42,
  "dismissed_warnings": ["warn-a"],
  "projects": [
    {"id": "proj-1", "name": "Demo", "root_path": ` + quoteJSON(repoDir) + `, "created_at": 1700000000000, "updated_at": 1700000000000}
  ],
  "sessions": [
    {
      "id": "sess-root-default",
      "project_id": "proj-1",
      "thread_id": "thr-codex-root",
      "title": "Root Empty Sandbox",
      "model": "gpt-5.4",
      "reasoning_effort": "high",
      "sandbox_mode": "",
      "merge_back_pending": true,
      "merge_back_digest": "- User: side note",
      "goal": {"objective": "Ship Wave 0", "status": "active", "tokensUsed": 1200, "tokenBudget": 50000},
      "status": "idle",
      "created_at": 1700000001000,
      "updated_at": 1700000002000
    },
    {
      "id": "sess-danger",
      "project_id": "proj-1",
      "thread_id": "thr-agy-1",
      "engine": "antigravity",
      "model": "gemini-4-carbon",
      "sandbox_mode": "danger-full-access",
      "status": "idle",
      "created_at": 1700000003000,
      "updated_at": 1700000004000
    },
    {
      "id": "sess-ws",
      "project_id": "proj-1",
      "sandbox_mode": "workspace-write",
      "status": "idle",
      "created_at": 1700000005000,
      "updated_at": 1700000006000
    },
    {
      "id": "sess-ro-side",
      "project_id": "proj-1",
      "parent_session_id": "sess-root-default",
      "side_chat": true,
      "side_chat_retained": true,
      "fork_pending": false,
      "side_chat_forked": true,
      "side_chat_own_turn_ids": ["turn-sc-1"],
      "sandbox_mode": "read-only",
      "status": "idle",
      "created_at": 1700000007000,
      "updated_at": 1700000008000
    },
    {
      "id": "sess-sub",
      "project_id": "proj-1",
      "parent_session_id": "sess-root-default",
      "thread_id": "thr-sub-1",
      "subagent": true,
      "subagent_origin": "provider_native",
      "subagent_status": "completed",
      "subagent_prompt": "Check imports",
      "subagent_result": "Zero cycles",
      "status": "idle",
      "created_at": 1700000009000,
      "updated_at": 1700000010000
    }
  ]
}`
	storePath := filepath.Join(stateDir, "agent_store.json")
	if err := os.WriteFile(storePath, []byte(v1Raw), 0o600); err != nil {
		t.Fatal(err)
	}

	fixedNow := func() time.Time {
		return time.Date(2026, 11, 19, 7, 30, 0, 0, time.UTC)
	}
	res1, err := MigrateStateDir(stateDir, fixedNow)
	if err != nil {
		t.Fatalf("MigrateStateDir 1: %v", err)
	}
	if res1.Status != "migrated" || res1.SchemaVersion != 2 || res1.MigratedSessions != 5 {
		t.Fatalf("unexpected migration result: %+v", res1)
	}

	// Backup exists and preserves exact original v1 bytes.
	backupBytes, err := os.ReadFile(filepath.Join(res1.BackupDir, "agent_store.json"))
	if err != nil {
		t.Fatalf("read backup file: %v", err)
	}
	if string(backupBytes) != v1Raw {
		t.Fatal("backup file contents do not match original v1 store")
	}

	// Verify Store loads migrated Schema v2 sessions with exact field semantics.
	store, err := agentsvc.NewStore(storePath)
	if err != nil {
		t.Fatalf("agentsvc.NewStore on migrated file: %v", err)
	}
	rootSess, _, ok := store.FindSession("sess-root-default")
	if !ok || rootSess.RuntimeMode != agentsvc.RuntimeModeFullAccess || rootSess.ActiveNativeThreadID() != "thr-codex-root" {
		t.Fatalf("unexpected migrated root session: %+v", rootSess)
	}
	if rootSess.Schedulers.Goal == nil || rootSess.Schedulers.Goal.MaxTokens != 50000 || rootSess.SideChat == nil || !rootSess.SideChat.MergeBackPending {
		t.Fatalf("expected goal and merge-back state preserved on root, got %+v", rootSess)
	}

	agySess, _, ok := store.FindSession("sess-danger")
	if !ok || agySess.RuntimeMode != agentsvc.RuntimeModeFullAccess || agySess.UserSelection.Driver != agentsvc.DriverACP || agySess.UserSelection.ProviderInstanceID != "acp:antigravity" {
		t.Fatalf("unexpected migrated antigravity session: %+v", agySess)
	}

	wsSess, _, ok := store.FindSession("sess-ws")
	if !ok || wsSess.RuntimeMode != agentsvc.RuntimeModeWorkspaceWrite {
		t.Fatalf("expected explicit workspace-write preserved, got %+v", wsSess)
	}

	sideSess, _, ok := store.FindSessionAny("sess-ro-side")
	if !ok || sideSess.RuntimeMode != agentsvc.RuntimeModeReadOnly || sideSess.Lineage.Kind != agentsvc.LineageKindSideChatRetained || sideSess.SideChat == nil || !sideSess.SideChat.ForkedFromParent {
		t.Fatalf("unexpected migrated sidechat session: %+v", sideSess)
	}

	subSess, _, ok := store.FindSessionAny("sess-sub")
	if !ok || !subSess.IsSubagent() || subSess.ProviderSubagent == nil || subSess.ProviderSubagent.Result != "Zero cycles" {
		t.Fatalf("unexpected migrated subagent session: %+v", subSess)
	}

	migratedBytes, err := os.ReadFile(storePath)
	if err != nil {
		t.Fatal(err)
	}

	// 2. Second run via CLI Run() must be strictly idempotent (exit 0, no rewrite, no second backup folder).
	handled, code := Run([]string{"kong", "state", "migrate", "--state-dir", stateDir, "--json"})
	if !handled || code != 0 {
		t.Fatalf("expected handled=true code=0 on second run, got handled=%v code=%d", handled, code)
	}
	afterBytes, err := os.ReadFile(storePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterBytes) != string(migratedBytes) {
		t.Fatal("second migration run rewrote an already-v2 agent_store.json")
	}
	backups, err := os.ReadDir(filepath.Join(stateDir, "backups"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("expected exactly 1 backup directory after idempotent re-run, got %d (err=%v)", len(backups), err)
	}
}

func TestStateMigrateUpgradesLegacyCodexStoreJSON(t *testing.T) {
	stateDir := t.TempDir()
	legacyPath := filepath.Join(stateDir, "codex_store.json")
	if err := os.WriteFile(legacyPath, []byte(`{"version":1,"revision":3,"projects":[],"sessions":[{"id":"s-legacy","project_id":"p-1","sandbox_mode":"danger-full-access","status":"idle","created_at":100,"updated_at":100}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	handled, code := Run([]string{"kong", "state", "migrate", "--state-dir", stateDir})
	if !handled || code != 0 {
		t.Fatalf("expected handled=true code=0, got (%v, %d)", handled, code)
	}
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("expected legacy codex_store.json moved out after migration, stat err=%v", err)
	}
	if _, err := agentsvc.NewStore(filepath.Join(stateDir, "agent_store.json")); err != nil {
		t.Fatalf("NewStore on migrated codex_store.json output: %v", err)
	}
}

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
