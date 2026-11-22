package usagesvc

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func execTestSQLite(t *testing.T, dbPath string, statements ...string) {
	t.Helper()
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI required to build SQLite test fixtures")
	}
	var sql string
	for _, stmt := range statements {
		sql += stmt + "\n"
	}
	cmd := exec.Command("sqlite3", dbPath, sql)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 %s: %v\n%s", dbPath, err, string(out))
	}
}

func TestAntigravityTurnOutcomeAndSubagentInspection(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conv-test-01.db")

	quotaPayload := []byte("\x0a\x99\x01Error 429, Message: Resource has been exhausted [reason:QUOTA_EXHAUSTED quotaResetDelay:1h30m], Status: RESOURCE_EXHAUSTED")
	upstreamPayload := []byte("Error 503, Message: Upstream backend temporarily unavailable, Status: UNAVAILABLE")

	// Build step_type == 127 (invoke_subagent) protobuf payload:
	// top field 5 -> field 4 -> field 1 = toolCallId ("call-sub-1")
	// top field 143 -> field 9 (spec: field 2 = role, field 3 = prompt) + field 10 (result: field 1 = convId, field 2 = logURI)
	tcMeta := testProtoBytesField(5, testProtoBytesField(4, testProtoBytesField(1, []byte("call-sub-1"))))
	specMsg := append(
		testProtoBytesField(2, []byte("Database Debugger")),
		testProtoBytesField(3, []byte("Check query latency"))...,
	)
	resMsg := append(
		testProtoBytesField(1, []byte("child-conv-99")),
		testProtoBytesField(2, []byte("file:///tmp/child-conv-99.jsonl"))...,
	)
	invokeBody := append(
		testProtoBytesField(9, specMsg),
		testProtoBytesField(10, resMsg)...,
	)
	subagentPayload := append(tcMeta, testProtoBytesField(143, invokeBody)...)

	execTestSQLite(t, dbPath,
		"PRAGMA journal_mode=WAL;",
		"CREATE TABLE steps (idx integer PRIMARY KEY, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, metadata blob, step_payload blob);",
		"INSERT INTO steps (idx, step_type, step_payload) VALUES (0, 1, X'00');",
		"INSERT INTO steps (idx, step_type, step_payload) VALUES (1, 127, X'"+hex.EncodeToString(subagentPayload)+"');",
		"INSERT INTO steps (idx, step_type, step_payload) VALUES (2, 17, X'"+hex.EncodeToString(quotaPayload)+"');",
	)

	maxIdx, err := InspectAntigravityMaxStepIndex(dbPath)
	if err != nil || maxIdx != 2 {
		t.Fatalf("InspectAntigravityMaxStepIndex = (%d, %v), want (2, nil)", maxIdx, err)
	}

	now := time.Date(2026, 11, 19, 2, 0, 0, 0, time.UTC)
	outcome := InspectAntigravityTurnOutcome(dbPath, 0, "end_turn", now)
	if outcome == nil {
		t.Fatal("expected quota outcome for step_type=17")
	}
	if outcome.Class != "usage_limit" || outcome.Code != "RESOURCE_EXHAUSTED" || !outcome.Retryable {
		t.Fatalf("unexpected quota outcome: %+v", outcome)
	}
	if outcome.ResetAt != "2026-11-19T03:30:00Z" {
		t.Fatalf("ResetAt = %q, want 2026-11-19T03:30:00Z", outcome.ResetAt)
	}

	launches, err := InspectAntigravitySubagentRecords(dbPath, 0)
	if err != nil {
		t.Fatalf("InspectAntigravitySubagentRecords: %v", err)
	}
	if len(launches) != 1 ||
		launches[0].ToolCallID != "call-sub-1" ||
		launches[0].ConversationID != "child-conv-99" ||
		launches[0].Role != "Database Debugger" ||
		launches[0].Prompt != "Check query latency" {
		t.Fatalf("unexpected subagent launches: %+v", launches)
	}

	// Verify afterStepIdx filtering skips prior steps and handles a 503 provider error.
	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, step_payload) VALUES (3, 17, X'"+hex.EncodeToString(upstreamPayload)+"');",
	)
	outcome503 := InspectAntigravityTurnOutcome(dbPath, 2, "end_turn", now)
	if outcome503 == nil || outcome503.Class != "provider_error" || outcome503.Code != "UNAVAILABLE" || !outcome503.Retryable {
		t.Fatalf("unexpected 503 outcome: %+v", outcome503)
	}

	// Verify stopReason == "refusal" maps cleanly even without a DB file.
	refusal := InspectAntigravityTurnOutcome(filepath.Join(dir, "missing.db"), -1, "refusal", now)
	if refusal == nil || refusal.Class != "usage_limit" || refusal.Code != "QUOTA_EXHAUSTED" {
		t.Fatalf("unexpected refusal outcome: %+v", refusal)
	}
}

func TestScanAntigravityConversationSummaries(t *testing.T) {
	stateDir := t.TempDir()
	homeDir := t.TempDir()
	wsAlpha := filepath.Join(t.TempDir(), "alpha")
	wsBeta := filepath.Join(t.TempDir(), "beta")
	_ = os.MkdirAll(wsAlpha, 0755)
	_ = os.MkdirAll(wsBeta, 0755)

	cliDir := filepath.Join(homeDir, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(cliDir, 0755); err != nil {
		t.Fatal(err)
	}
	sumDB := filepath.Join(cliDir, "conversation_summaries.db")
	wsJSON, _ := json.Marshal([]string{"file://" + wsAlpha})
	execTestSQLite(t, sumDB,
		"CREATE TABLE conversation_summaries (conversation_id text PRIMARY KEY, title text, preview text, step_count integer, last_modified_time text, workspace_uris text, parent_conversation_id text, agent_name text, app_data_dir text);",
		"INSERT INTO conversation_summaries VALUES ('conv-alpha-1', 'Refactor auth handler', 'Updated token refresh', 12, '2026-11-18T10:00:00Z', '"+string(wsJSON)+"', '', 'main', '');",
	)

	acpConvDir := filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp", "conversations")
	if err := os.MkdirAll(acpConvDir, 0755); err != nil {
		t.Fatal(err)
	}
	metaRaw, _ := json.Marshal(map[string]any{
		"cwd":       wsBeta,
		"title":     "Add ACP streaming tests",
		"createdAt": "2026-11-19T01:00:00Z",
		"updatedAt": "2026-11-19T02:00:00Z",
	})
	if err := os.WriteFile(filepath.Join(acpConvDir, "conv-beta-2.meta"), metaRaw, 0600); err != nil {
		t.Fatal(err)
	}

	summaries, err := ScanAntigravityConversationSummaries(stateDir, homeDir)
	if err != nil {
		t.Fatalf("ScanAntigravityConversationSummaries: %v", err)
	}
	if len(summaries) != 2 {
		t.Fatalf("expected 2 summaries, got %+v", summaries)
	}
	if summaries[0].ConversationID != "conv-beta-2" || summaries[0].Title != "Add ACP streaming tests" {
		t.Fatalf("expected newest meta summary first, got %+v", summaries[0])
	}
	if summaries[1].ConversationID != "conv-alpha-1" || len(summaries[1].WorkspacePaths) != 1 || summaries[1].WorkspacePaths[0] != filepath.Clean(wsAlpha) {
		t.Fatalf("unexpected SQLite summary: %+v", summaries[1])
	}
}

func TestInspectAntigravityConversationBusy(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conv-busy.db")

	if busy, known := InspectAntigravityConversationBusy(filepath.Join(dir, "missing.db"), -1); busy || known {
		t.Fatalf("missing db = (%v, %v), want (false, false)", busy, known)
	}

	plannerNoTools := testProtoBytesField(20, testProtoBytesField(1, []byte("done text")))
	plannerWithTools := testProtoBytesField(20, append(
		testProtoBytesField(1, []byte("")),
		testProtoBytesField(7, testProtoBytesField(1, []byte("call_1")))...,
	))

	// 1. Background command running at idx=1 (status=2), followed by completed PLANNER_RESPONSE with 0 tool calls at idx=2 (status=3) -> IDLE.
	execTestSQLite(t, dbPath,
		"PRAGMA journal_mode=WAL;",
		"CREATE TABLE steps (idx integer PRIMARY KEY, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, metadata blob, step_payload blob);",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (0, 14, 3, X'00');",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (1, 132, 2, X'00');",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (2, 15, 3, X'"+hex.EncodeToString(plannerNoTools)+"');",
	)
	if busy, known := InspectAntigravityConversationBusy(dbPath, 0); busy || !known {
		t.Fatalf("post-bg interim planner = (%v, %v), want (false, true)", busy, known)
	}

	// 2. Background task finishes -> SYSTEM_MESSAGE arrives at idx=3 -> BUSY (waiting for model wakeup).
	execTestSQLite(t, dbPath,
		"UPDATE steps SET status = 3 WHERE idx = 1;",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (3, 101, 3, X'00');",
	)
	if busy, known := InspectAntigravityConversationBusy(dbPath, 2); !busy || !known {
		t.Fatalf("after wakeup system message = (%v, %v), want (true, true)", busy, known)
	}

	// 3. Model is actively generating PLANNER_RESPONSE (status=8 GENERATING) at idx=4 -> BUSY.
	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (4, 15, 8, X'"+hex.EncodeToString(plannerNoTools)+"');",
	)
	if busy, known := InspectAntigravityConversationBusy(dbPath, 2); !busy || !known {
		t.Fatalf("generating planner = (%v, %v), want (true, true)", busy, known)
	}

	// 4. Planner finishes with tool_calls (status=3) and tool step at idx=5 completes (status=3) -> still BUSY until model responds to tool output.
	execTestSQLite(t, dbPath,
		"UPDATE steps SET status = 3, step_payload = X'"+hex.EncodeToString(plannerWithTools)+"' WHERE idx = 4;",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (5, 132, 3, X'00');",
	)
	if busy, known := InspectAntigravityConversationBusy(dbPath, 2); !busy || !known {
		t.Fatalf("after tool completion awaiting final planner = (%v, %v), want (true, true)", busy, known)
	}

	// 5. Final PLANNER_RESPONSE (status=3, 0 tool_calls) at idx=6 -> IDLE.
	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (6, 15, 3, X'"+hex.EncodeToString(plannerNoTools)+"');",
	)
	if busy, known := InspectAntigravityConversationBusy(dbPath, 2); busy || !known {
		t.Fatalf("final planner done = (%v, %v), want (false, true)", busy, known)
	}
}
