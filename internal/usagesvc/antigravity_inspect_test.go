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

func TestAntigravityGenericStep132SubagentInspectionAndWaitingState(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conv-15x.db")

	buildKV := func(k, v string) []byte {
		return append(testProtoBytesField(1, []byte(k)), testProtoBytesField(2, []byte(v))...)
	}

	// Step 1: agy 1.5.14 step_type=132 (Step_Generic) with google.protobuf.Any InvokeSubagent payload.
	tc1 := append(testProtoBytesField(1, []byte("call_generic_1")), testProtoBytesField(2, []byte("invoke_subagent"))...)
	meta1 := testProtoBytesField(5, testProtoBytesField(4, tc1))
	spec1 := append(
		testProtoBytesField(1, []byte("self")),
		append(testProtoBytesField(2, []byte("Mobile Auditor")), testProtoBytesField(3, []byte("Audit mobile UI"))...)...,
	)
	res1 := append(
		testProtoBytesField(1, []byte("44cfc098-17d1-415b-ac86-5b0fe308cc68")),
		testProtoBytesField(2, []byte("file:///tmp/44cfc098/transcript.jsonl"))...,
	)
	anyVal1 := append(testProtoBytesField(1, spec1), testProtoBytesField(2, res1)...)
	anyMsg1 := append(
		testProtoBytesField(1, []byte(agyInvokeSubagentTypeURL)),
		testProtoBytesField(2, anyVal1)...,
	)
	genericRes1 := append(
		testProtoBytesField(1, []byte("Created At: 2026-11-22T18:59:50+08:00\nCreated the following subagent:\n{\"conversationId\":\"44cfc098-17d1-415b-ac86-5b0fe308cc68\"}\nThe subagent will send you a message.")),
		testProtoBytesField(6, anyMsg1)...,
	)
	genericBody1 := append(
		testProtoBytesField(1, buildKV("Role", "Mobile Auditor")),
		testProtoBytesField(2, genericRes1)...,
	)
	payload1 := append(meta1, testProtoBytesField(140, genericBody1)...)

	// Step 2: step_type=132 JSON text fallback without Any payload (plural subagents array).
	tc2 := append(testProtoBytesField(1, []byte("call_generic_2")), testProtoBytesField(2, []byte("invoke_subagent"))...)
	meta2 := testProtoBytesField(5, testProtoBytesField(4, tc2))
	genericRes2 := testProtoBytesField(1, []byte("Created the following subagents:\n[{\"conversationId\":\"child-batch-1\",\"logAbsoluteUri\":\"file:///tmp/b1.jsonl\"},{\"conversationId\":\"child-batch-2\",\"logAbsoluteUri\":\"file:///tmp/b2.jsonl\"}]\nDone."))
	genericBody2 := append(
		append(testProtoBytesField(1, buildKV("Role", "Batch Worker")), testProtoBytesField(1, buildKV("Prompt", "Inspect batch"))...),
		testProtoBytesField(2, genericRes2)...,
	)
	payload2 := append(meta2, testProtoBytesField(140, genericBody2)...)

	// Step 3: unrelated generic step (run_command) must NOT be treated as a subagent launch.
	tc3 := append(testProtoBytesField(1, []byte("call_cmd_3")), testProtoBytesField(2, []byte("run_command"))...)
	meta3 := testProtoBytesField(5, testProtoBytesField(4, tc3))
	genericBody3 := testProtoBytesField(2, testProtoBytesField(1, []byte("hello world")))
	payload3 := append(meta3, testProtoBytesField(140, genericBody3)...)

	execTestSQLite(t, dbPath,
		"PRAGMA journal_mode=WAL;",
		"CREATE TABLE steps (idx integer PRIMARY KEY, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, metadata blob, step_payload blob);",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (0, 14, 3, X'00');",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (1, 132, 3, X'"+hex.EncodeToString(payload1)+"');",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (2, 132, 3, X'"+hex.EncodeToString(payload2)+"');",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (3, 132, 3, X'"+hex.EncodeToString(payload3)+"');",
	)

	launches, err := InspectAntigravitySubagentRecords(dbPath, 0)
	if err != nil {
		t.Fatalf("InspectAntigravitySubagentRecords: %v", err)
	}
	if len(launches) != 3 {
		t.Fatalf("expected 3 subagent launches from step_type=132, got %+v", launches)
	}
	if launches[0].ToolCallID != "call_generic_1" ||
		launches[0].ConversationID != "44cfc098-17d1-415b-ac86-5b0fe308cc68" ||
		launches[0].Role != "Mobile Auditor" ||
		launches[0].Prompt != "Audit mobile UI" {
		t.Fatalf("unexpected launch[0]: %+v", launches[0])
	}
	if launches[1].ToolCallID != "call_generic_2" || launches[1].ConversationID != "child-batch-1" || launches[1].Role != "Batch Worker" {
		t.Fatalf("unexpected launch[1]: %+v", launches[1])
	}
	if launches[2].ToolCallID != "call_generic_2" || launches[2].ConversationID != "child-batch-2" || launches[2].Prompt != "Inspect batch" {
		t.Fatalf("unexpected launch[2]: %+v", launches[2])
	}

	// Verify InspectAntigravityConversationState distinguishes WAITING(9), error(17), and settled idle.
	childDB := filepath.Join(dir, "child-waiting.db")
	plannerWithTools := testProtoBytesField(20, append(
		testProtoBytesField(1, []byte("")),
		testProtoBytesField(7, testProtoBytesField(1, []byte("call_run_cmd")))...,
	))
	plannerNoTools := testProtoBytesField(20, testProtoBytesField(1, []byte("all done")))
	execTestSQLite(t, childDB,
		"PRAGMA journal_mode=WAL;",
		"CREATE TABLE steps (idx integer PRIMARY KEY, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, metadata blob, step_payload blob);",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (0, 14, 3, X'00');",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (1, 15, 3, X'"+hex.EncodeToString(plannerWithTools)+"');",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (2, 132, 9, X'00');",
	)
	stWaiting := InspectAntigravityConversationState(childDB, -1)
	if !stWaiting.Known || !stWaiting.Busy || !stWaiting.WaitingApproval || stWaiting.Failed || stWaiting.MaxStepIdx != 2 {
		t.Fatalf("unexpected waiting state: %+v", stWaiting)
	}

	execTestSQLite(t, childDB,
		"UPDATE steps SET status = 3 WHERE idx = 2;",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (3, 15, 3, X'"+hex.EncodeToString(plannerNoTools)+"');",
	)
	stDone := InspectAntigravityConversationState(childDB, -1)
	if !stDone.Known || stDone.Busy || stDone.WaitingApproval || stDone.Failed || stDone.MaxStepIdx != 3 {
		t.Fatalf("unexpected done state: %+v", stDone)
	}

	execTestSQLite(t, childDB,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (4, 17, 4, X'00');",
	)
	stErr := InspectAntigravityConversationState(childDB, -1)
	if !stErr.Known || stErr.Busy || stErr.WaitingApproval || !stErr.Failed || stErr.MaxStepIdx != 4 {
		t.Fatalf("unexpected failed state: %+v", stErr)
	}
}

func TestAntigravityTurnOutcomeStructuredProtobufErrors(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conv-proto-errors.db")
	now := time.Date(2026, 11, 22, 15, 55, 22, 0, time.UTC)

	wrapErrStep := func(details []byte) []byte {
		return testProtoBytesField(24, testProtoBytesField(3, details))
	}

	// 1. Real 401 UNAUTHENTICATED protobuf payload (e.g. OAuth token expiry mid-flight).
	unauthMsg := "UNAUTHENTICATED (code 401): Request had invalid authentication credentials. Expected OAuth 2 access token, login cookie or other valid authentication credential."
	unauthJSON := `{"error":{"code":401,"message":"Request had invalid authentication credentials.","status":"UNAUTHENTICATED"}}`
	unauthDetails := append(testProtoBytesField(1, []byte("Agent execution terminated due to error.")),
		testProtoBytesField(2, []byte(unauthMsg))...)
	unauthDetails = append(unauthDetails, testProtoBytesField(5, []byte(unauthJSON))...)
	unauthDetails = append(unauthDetails, testProtoVarintField(7, 401)...)
	unauthPayload := wrapErrStep(unauthDetails)

	// 2. Real transient TCP reset payload.
	resetMsg := `API error (attempt 1): request failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse": read tcp 198.18.0.1:50181->198.18.0.135:443: read: connection reset by peer`
	resetPayload := wrapErrStep(testProtoBytesField(2, []byte(resetMsg)))

	// 3. Real stream interrupted payload.
	interruptedMsg := "The stream was interrupted. Please continue the task you were working on."
	interruptedPayload := wrapErrStep(testProtoBytesField(2, []byte(interruptedMsg)))

	// 4. JSON-only 429 RESOURCE_EXHAUSTED payload (without legacy "Error 429, Message:" string).
	rateJSON := `{"error":{"code":429,"message":"Rate limit exceeded","status":"RESOURCE_EXHAUSTED"}}`
	rateDetails := append(testProtoBytesField(5, []byte(rateJSON)), testProtoVarintField(7, 429)...)
	ratePayload := wrapErrStep(rateDetails)

	// 5. Empty error step still falls back to generic message.
	emptyPayload := []byte{0x00}

	execTestSQLite(t, dbPath,
		"PRAGMA journal_mode=WAL;",
		"CREATE TABLE steps (idx integer PRIMARY KEY, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, metadata blob, step_payload blob);",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (1, 17, 3, X'"+hex.EncodeToString(unauthPayload)+"');",
	)

	out401 := InspectAntigravityTurnOutcome(dbPath, 0, "end_turn", now)
	if out401 == nil || out401.Class != "provider_error" || out401.Code != "UNAUTHENTICATED" || out401.Retryable || out401.ReachedModel || out401.ResumePrompt != "" || out401.Message != unauthMsg {
		t.Fatalf("unexpected start-of-turn 401 outcome: %+v", out401)
	}

	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (2, 17, 3, X'"+hex.EncodeToString(resetPayload)+"');",
	)
	outReset := InspectAntigravityTurnOutcome(dbPath, 1, "end_turn", now)
	if outReset == nil || outReset.Class != "provider_error" || !outReset.Retryable || outReset.ResumePrompt != "continue" || outReset.Message != resetMsg {
		t.Fatalf("unexpected connection-reset outcome: %+v", outReset)
	}

	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (3, 17, 3, X'"+hex.EncodeToString(interruptedPayload)+"');",
	)
	outInt := InspectAntigravityTurnOutcome(dbPath, 2, "end_turn", now)
	if outInt == nil || outInt.Class != "provider_error" || !outInt.Retryable || outInt.ResumePrompt != "continue" || outInt.Message != interruptedMsg {
		t.Fatalf("unexpected stream-interrupted outcome: %+v", outInt)
	}

	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (4, 17, 3, X'"+hex.EncodeToString(ratePayload)+"');",
	)
	outRate := InspectAntigravityTurnOutcome(dbPath, 3, "end_turn", now)
	if outRate == nil || outRate.Class != "usage_limit" || outRate.Code != "RESOURCE_EXHAUSTED" || !outRate.Retryable || outRate.ResumePrompt != "" || outRate.Message != "RESOURCE_EXHAUSTED (code 429): Rate limit exceeded" {
		t.Fatalf("unexpected JSON 429 outcome: %+v", outRate)
	}

	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (5, 17, 3, X'"+hex.EncodeToString(emptyPayload)+"');",
	)
	outEmpty := InspectAntigravityTurnOutcome(dbPath, 4, "end_turn", now)
	if outEmpty == nil || outEmpty.Class != "provider_error" || outEmpty.Retryable || outEmpty.ResumePrompt != "" || outEmpty.Message != "Antigravity stopped this turn because of an error." {
		t.Fatalf("unexpected fallback outcome: %+v", outEmpty)
	}

	// 6. Mid-turn 401 UNAUTHENTICATED (after step_type=15 PLANNER_RESPONSE in this turn) -> Retryable + ResumePrompt="continue".
	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (6, 15, 3, X'00');",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (7, 17, 3, X'"+hex.EncodeToString(unauthPayload)+"');",
	)
	outMid401 := InspectAntigravityTurnOutcome(dbPath, 5, "end_turn", now)
	if outMid401 == nil || outMid401.Class != "provider_error" || outMid401.Code != "UNAUTHENTICATED" || !outMid401.ReachedModel || !outMid401.Retryable || outMid401.ResumePrompt != "continue" {
		t.Fatalf("unexpected mid-turn 401 outcome: %+v", outMid401)
	}

	// 7. Start-of-turn 404 NOT_FOUND (not retryable) vs mid-turn 404 NOT_FOUND (retryable + ResumePrompt="continue").
	notFoundDetails := append(
		testProtoBytesField(2, []byte("NOT_FOUND (code 404): Requested entity was not found.")),
		testProtoVarintField(7, 404)...,
	)
	notFoundPayload := wrapErrStep(notFoundDetails)
	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (8, 17, 3, X'"+hex.EncodeToString(notFoundPayload)+"');",
	)
	outStart404 := InspectAntigravityTurnOutcome(dbPath, 7, "end_turn", now)
	if outStart404 == nil || outStart404.Code != "NOT_FOUND" || outStart404.Retryable || outStart404.ResumePrompt != "" {
		t.Fatalf("unexpected start-of-turn 404 outcome: %+v", outStart404)
	}
	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (9, 15, 3, X'00');",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (10, 17, 3, X'"+hex.EncodeToString(notFoundPayload)+"');",
	)
	outMid404 := InspectAntigravityTurnOutcome(dbPath, 8, "end_turn", now)
	if outMid404 == nil || outMid404.Code != "NOT_FOUND" || !outMid404.ReachedModel || !outMid404.Retryable || outMid404.ResumePrompt != "continue" {
		t.Fatalf("unexpected mid-turn 404 outcome: %+v", outMid404)
	}

	// 8. Antigravity 1.5 JSON 429 QUOTA_EXHAUSTED with details metadata quotaResetTimeStamp.
	quota15JSON := `{"error":{"code":429,"message":"Individual quota reached.","status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED","metadata":{"quotaResetDelay":"11m36s","quotaResetTimeStamp":"2026-11-26T11:05:00Z"}}]}}`
	quota15Payload := wrapErrStep(append(testProtoBytesField(5, []byte(quota15JSON)), testProtoVarintField(7, 429)...))
	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (11, 17, 3, X'"+hex.EncodeToString(quota15Payload)+"');",
	)
	outQuota15 := InspectAntigravityTurnOutcome(dbPath, 10, "end_turn", now)
	if outQuota15 == nil || outQuota15.Class != "usage_limit" || outQuota15.Code != "RESOURCE_EXHAUSTED" || !outQuota15.Retryable || outQuota15.ResetAt != "2026-11-26T11:05:00Z" {
		t.Fatalf("unexpected 1.5 JSON quota outcome: %+v", outQuota15)
	}

	// 9. 400 INVALID_ARGUMENT whose diagnostic text mentions reason:QUOTA_EXHAUSTED must NOT be misclassified as usage_limit.
	badArgJSON := `{"error":{"code":400,"message":"Invalid argument: reason:QUOTA_EXHAUSTED.","status":"INVALID_ARGUMENT"}}`
	badArgPayload := wrapErrStep(append(
		testProtoBytesField(2, []byte("INVALID_ARGUMENT (code 400): Invalid argument: reason:QUOTA_EXHAUSTED.")),
		append(testProtoBytesField(5, []byte(badArgJSON)), testProtoVarintField(7, 400)...)...,
	))
	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (12, 17, 3, X'"+hex.EncodeToString(badArgPayload)+"');",
	)
	outBadArg := InspectAntigravityTurnOutcome(dbPath, 11, "end_turn", now)
	if outBadArg == nil || outBadArg.Class != "provider_error" || outBadArg.Code != "INVALID_ARGUMENT" || outBadArg.Retryable || outBadArg.ResetAt != "" {
		t.Fatalf("unexpected 400 INVALID_ARGUMENT outcome (false quota classification): %+v", outBadArg)
	}

	// 10. INVALID_THINKING_SIGNATURE marks ThreadBroken=true so next turn starts fresh with history context.
	sigPayload := wrapErrStep(testProtoBytesField(2, []byte("INVALID_ARGUMENT (code 400): messages.4.content.0.thinking.signature: Field required")))
	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (13, 17, 3, X'"+hex.EncodeToString(sigPayload)+"');",
	)
	outSig := InspectAntigravityTurnOutcome(dbPath, 12, "end_turn", now)
	if outSig == nil || outSig.Code != "INVALID_THINKING_SIGNATURE" || !outSig.ThreadBroken || !outSig.Retryable || outSig.ResumePrompt != "" {
		t.Fatalf("unexpected INVALID_THINKING_SIGNATURE outcome: %+v", outSig)
	}
}

func TestInspectAntigravityConversationStateInternalRetryAndRunningBackgroundTools(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conv-retry-bg.db")

	wrapErrStep := func(msg string) []byte {
		return testProtoBytesField(24, testProtoBytesField(3, testProtoBytesField(2, []byte(msg))))
	}
	plannerNoTools := testProtoBytesField(20, testProtoBytesField(1, []byte("waiting for test result")))
	bgMeta := testProtoBytesField(4, testProtoBytesField(1, []byte("call_bg_running")))
	doneMeta := testProtoBytesField(4, testProtoBytesField(1, []byte("call_bg_done")))
	taskDetails := testProtoBytesField(2, []byte("file:///tmp/task-421.log"))
	retryErr := wrapErrStep("A response attempt was discarded because it contained an improperly formatted function call: Malformed function call\nPlease use a properly formatted function call\nRetries remaining: 3")
	exhaustedErr := wrapErrStep("A response attempt was discarded because it contained an improperly formatted function call: Malformed function call\nRetries remaining: 0")

	// 1. Background task running (idx=1, status=2, task_details set), failed planner (idx=2, status=7),
	//    and internal retry error (idx=3, Retries remaining: 3) -> Busy=true, Failed=false!
	execTestSQLite(t, dbPath,
		"PRAGMA journal_mode=WAL;",
		"CREATE TABLE steps (idx integer PRIMARY KEY, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, metadata blob, task_details blob, step_payload blob);",
		"INSERT INTO steps (idx, step_type, status, metadata, task_details, step_payload) VALUES (0, 132, 3, X'"+hex.EncodeToString(doneMeta)+"', X'"+hex.EncodeToString(taskDetails)+"', X'00');",
		"INSERT INTO steps (idx, step_type, status, metadata, task_details, step_payload) VALUES (1, 132, 2, X'"+hex.EncodeToString(bgMeta)+"', X'"+hex.EncodeToString(taskDetails)+"', X'00');",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (2, 15, 7, X'"+hex.EncodeToString(plannerNoTools)+"');",
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (3, 17, 3, X'"+hex.EncodeToString(retryErr)+"');",
	)
	stRetrying := InspectAntigravityConversationState(dbPath, -1)
	if !stRetrying.Known || !stRetrying.Busy || stRetrying.Failed {
		t.Fatalf("expected internal retry error (Retries remaining: 3) to stay Busy=true Failed=false, got %+v", stRetrying)
	}
	runningTools := InspectAntigravityRunningBackgroundTools(dbPath, -1)
	if !runningTools["call_bg_running"] || runningTools["call_bg_done"] || len(runningTools) != 1 {
		t.Fatalf("unexpected running background tools: %+v", runningTools)
	}

	// 2. Once retries are exhausted (Retries remaining: 0), state becomes Failed=true, Busy=false.
	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (4, 17, 3, X'"+hex.EncodeToString(exhaustedErr)+"');",
	)
	stExhausted := InspectAntigravityConversationState(dbPath, -1)
	if !stExhausted.Known || stExhausted.Busy || !stExhausted.Failed {
		t.Fatalf("expected Retries remaining: 0 to report Failed=true Busy=false, got %+v", stExhausted)
	}

	// 3. Once the retried PLANNER_RESPONSE finishes cleanly (idx=5, 0 tools), state settles idle.
	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (5, 15, 3, X'"+hex.EncodeToString(plannerNoTools)+"');",
	)
	stSettled := InspectAntigravityConversationState(dbPath, -1)
	if !stSettled.Known || stSettled.Busy || stSettled.Failed {
		t.Fatalf("expected post-retry completed planner to settle idle, got %+v", stSettled)
	}
}

func TestLoadAntigravityConversationUsageStepSpeed(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conv-speed.db")

	makeTS := func(sec, ns int64) []byte {
		var out []byte
		out = append(out, testProtoVarintField(1, sec)...)
		if ns != 0 {
			out = append(out, testProtoVarintField(2, ns)...)
		}
		return out
	}
	makeMeta := func(createdSec, createdNs, finGenSec, finGenNs, completedSec, completedNs int64, uncached, cached, outTok, reason int64, id, model string) string {
		var usage []byte
		usage = append(usage, testProtoVarintField(2, uncached)...)
		usage = append(usage, testProtoVarintField(3, outTok)...)
		usage = append(usage, testProtoVarintField(5, cached)...)
		usage = append(usage, testProtoVarintField(9, reason)...)
		usage = append(usage, testProtoBytesField(11, []byte(id))...)

		var meta []byte
		meta = append(meta, testProtoBytesField(1, makeTS(createdSec, createdNs))...)
		if finGenSec > 0 || finGenNs > 0 {
			meta = append(meta, testProtoBytesField(7, makeTS(finGenSec, finGenNs))...)
		}
		if completedSec > 0 || completedNs > 0 {
			meta = append(meta, testProtoBytesField(8, makeTS(completedSec, completedNs))...)
		}
		meta = append(meta, testProtoBytesField(9, usage)...)
		if model != "" {
			meta = append(meta, testProtoBytesField(24, testProtoBytesField(12, []byte(model)))...)
		}
		return hex.EncodeToString(meta)
	}

	execTestSQLite(t, dbPath,
		"PRAGMA journal_mode=WAL;",
		"CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER NOT NULL DEFAULT 0, status INTEGER NOT NULL DEFAULT 0, metadata BLOB);",
		// idx=1: DONE with finishedGeneratingAt (2.5s), completedAt much later after tool wait (10s) -> must use 2.5s.
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (1, 15, 3, X'"+makeMeta(1000, 0, 1002, 500_000_000, 1010, 0, 1000, 500, 250, 50, "id-1", "claude-sonnet-4-6")+"');",
		// idx=2: DONE without finishedGeneratingAt, falls back to completedAt (1.25s).
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (2, 15, 3, X'"+makeMeta(2000, 0, 0, 0, 2001, 250_000_000, 1100, 500, 125, 0, "id-2", "claude-sonnet-4-6")+"');",
		// idx=3: CLEARED with finishedGeneratingAt -> trusts finishedGeneratingAt (3.0s).
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (3, 15, 5, X'"+makeMeta(3000, 0, 3003, 0, 3020, 0, 1200, 500, 300, 0, "id-3", "claude-sonnet-4-6")+"');",
		// idx=4: CLEARED without finishedGeneratingAt -> must NOT use completedAt (0ns).
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (4, 15, 5, X'"+makeMeta(4000, 0, 0, 0, 4050, 0, 1300, 500, 200, 0, "id-4", "claude-sonnet-4-6")+"');",
		// idx=5: ERROR step -> DurationNs=0.
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (5, 15, 7, X'"+makeMeta(5000, 0, 5002, 0, 5002, 0, 1400, 500, 200, 0, "id-5", "claude-sonnet-4-6")+"');",
		// idx=6: Compaction step (step_type=23) -> IsCompaction=true.
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (6, 23, 3, X'"+makeMeta(6000, 0, 6004, 0, 6004, 0, 1500, 500, 400, 0, "id-6", "claude-sonnet-4-6")+"');",
		// idx=7: Image-gen step (step_type=91) -> IsImageGen=true.
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (7, 91, 3, X'"+makeMeta(7000, 0, 7005, 0, 7005, 0, 1600, 500, 500, 0, "id-7", "claude-sonnet-4-6")+"');",
		// idx=8,9: Duplicate response ID sharing usage -> takes max DurationNs (3s) & ORs IsCompaction.
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (8, 15, 3, X'"+makeMeta(8000, 0, 8001, 0, 8001, 0, 1700, 500, 100, 0, "id-dup", "claude-sonnet-4-6")+"');",
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (9, 23, 3, X'"+makeMeta(8000, 0, 8003, 0, 8003, 0, 1700, 500, 100, 0, "id-dup", "claude-sonnet-4-6")+"');",
	)

	steps, err := LoadAntigravityConversationUsage(dbPath)
	if err != nil {
		t.Fatalf("LoadAntigravityConversationUsage: %v", err)
	}
	if len(steps) != 8 {
		t.Fatalf("expected 8 deduplicated steps, got %d (%+v)", len(steps), steps)
	}
	wantDur := []int64{
		2_500_000_000,
		1_250_000_000,
		3_000_000_000,
		0,
		0,
		4_000_000_000,
		5_000_000_000,
		3_000_000_000,
	}
	for i, w := range wantDur {
		if steps[i].DurationNs != w {
			t.Fatalf("step %d (idx=%d) DurationNs = %d, want %d", i, steps[i].StepIdx, steps[i].DurationNs, w)
		}
	}
	if !steps[5].IsCompaction || steps[5].IsImageGen {
		t.Fatalf("expected step 5 IsCompaction=true IsImageGen=false, got %+v", steps[5])
	}
	if !steps[6].IsImageGen || steps[6].IsCompaction {
		t.Fatalf("expected step 6 IsImageGen=true IsCompaction=false, got %+v", steps[6])
	}
	if !steps[7].IsCompaction {
		t.Fatalf("expected deduplicated step 7 IsCompaction=true via OR merge, got %+v", steps[7])
	}
}

func TestInspectAntigravityVerificationURLAndResetsIn(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conv-verify.db")
	now := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)

	wrapErrStep := func(details []byte) []byte {
		return testProtoBytesField(24, testProtoBytesField(3, details))
	}
	execTestSQLite(t, dbPath,
		"PRAGMA journal_mode=WAL;",
		"CREATE TABLE steps (idx integer PRIMARY KEY, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, step_payload blob);",
	)

	makeVerifyBody := func(urlStr string, compact bool) string {
		details := map[string]any{
			"@type":  "type.googleapis.com/google.rpc.ErrorInfo",
			"domain": "cloudcode-pa.googleapis.com",
			"reason": "VALIDATION_REQUIRED",
		}
		if urlStr != "" {
			details["metadata"] = map[string]any{"validation_url": urlStr}
		}
		env := map[string]any{
			"error": map[string]any{
				"code":    403,
				"status":  "PERMISSION_DENIED",
				"message": "Verify your account to continue.",
				"details": []any{details},
			},
		}
		var b []byte
		if compact {
			b, _ = json.Marshal(env)
		} else {
			b, _ = json.MarshalIndent(env, "", "  ")
		}
		return string(b)
	}

	v3URL := "https://accounts.google.com/v3/signin/continue?plt=fixture&flowName=GlifWebSignIn"
	classicURL := "https://accounts.google.com/signin/continue?sarp=1&scc=1&plt=fixture&flowName=GlifWebSignIn"
	cases := []struct {
		url      string
		compact  bool
		accepted bool
	}{
		{url: v3URL, compact: false, accepted: true},
		{url: classicURL, compact: true, accepted: true},
		{url: "", compact: false, accepted: false},
		{url: "https://accounts.google.com.example.invalid/v3/signin/continue?plt=fixture", compact: false, accepted: false},
		{url: "https://accounts.google.com/v3/signin/continue?plt=fixture\x07", compact: false, accepted: false},
	}
	for i, tc := range cases {
		body := makeVerifyBody(tc.url, tc.compact)
		payload := wrapErrStep(testProtoBytesField(2, []byte("PERMISSION_DENIED (code 403): Verify your account to continue.\x1aHTTP 403 Forbidden\n\n"+body+"\n")))
		idx := i + 1
		execTestSQLite(t, dbPath,
			"INSERT INTO steps (idx, step_type, status, step_payload) VALUES ("+string(rune('0'+idx))+", 17, 3, X'"+hex.EncodeToString(payload)+"');",
		)
		out := InspectAntigravityTurnOutcome(dbPath, int64(idx-1), "end_turn", now)
		wantURL := ""
		if tc.accepted {
			wantURL = tc.url
		}
		if out == nil || out.Class != "permission_error" || out.Code != "VALIDATION_REQUIRED" || out.Retryable || out.VerificationURL != wantURL {
			t.Fatalf("case %d (%q): unexpected outcome %+v (wantURL=%q)", i, tc.url, out, wantURL)
		}
	}

	// PLANNER_RESPONSE (step_type=15) mentioning verification error must not trigger error outcome.
	plannerPayload := wrapErrStep(testProtoBytesField(2, []byte(makeVerifyBody(v3URL, false))))
	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (6, 15, 3, X'"+hex.EncodeToString(plannerPayload)+"');",
	)
	if out := InspectAntigravityTurnOutcome(dbPath, 5, "end_turn", now); out != nil {
		t.Fatalf("expected nil outcome for planner response, got %+v", out)
	}

	// #42339: Antigravity 1.5 "Resets in 4m42s." without structured details preserves ResetAt.
	resetsInPayload := wrapErrStep(testProtoBytesField(2, []byte("RESOURCE_EXHAUSTED (code 429): Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 4m42s.")))
	execTestSQLite(t, dbPath,
		"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (7, 17, 3, X'"+hex.EncodeToString(resetsInPayload)+"');",
	)
	outReset := InspectAntigravityTurnOutcome(dbPath, 6, "end_turn", now)
	if outReset == nil || outReset.Class != "usage_limit" || outReset.ResetAt != "2026-11-26T00:04:42Z" {
		t.Fatalf("expected ResetAt 2026-11-26T00:04:42Z for Resets in 4m42s, got %+v", outReset)
	}
	if got := extractAntigravityResetAt("Resets in 4m42sx", now); got != "" {
		t.Fatalf("expected invalid boundary duration not to match, got %q", got)
	}
	if got := extractAntigravityResetAt("Resets in 4m42s.5", now); got != "" {
		t.Fatalf("expected trailing fractional boundary not to match, got %q", got)
	}
}

func TestInspectAntigravitySwarmMembersAndDetachedLaunches(t *testing.T) {
	profile := t.TempDir()
	dbPath := filepath.Join(profile, "conversations", "root-conv-1.db")
	brainGen := filepath.Join(profile, "brain", "root-conv-1", ".system_generated")
	for _, sub := range []string{"subagents", "inbox", "swarm"} {
		if err := os.MkdirAll(filepath.Join(brainGen, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	membersJSON := `{
		"members": {
			"coordinator": {"conversation_id": "root-conv-1", "role": "coordinator"},
			"worker-1": {"conversation_id": "child-swarm-1", "role": "worker", "phase": "WORKING", "wake_mode": "poll"},
			"worker-2": {"conversation_id": "child-swarm-2", "role": "worker", "desired_state": "KILLED"},
			"monitor": {"conversation_id": "child-swarm-3", "role": "monitor", "wake_mode": "mentions"}
		}
	}`
	if err := os.WriteFile(filepath.Join(brainGen, "swarm", "members.json"), []byte(membersJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	members, err := InspectAntigravitySwarmMembers(dbPath)
	if err != nil {
		t.Fatalf("InspectAntigravitySwarmMembers: %v", err)
	}
	if len(members) != 3 || members["child-swarm-1"].Killed || members["child-swarm-1"].Parked {
		t.Fatalf("unexpected active swarm member map: %+v", members)
	}
	if !members["child-swarm-2"].Killed || !members["child-swarm-3"].Parked {
		t.Fatalf("expected child-swarm-2 Killed and child-swarm-3 Parked, got %+v", members)
	}

	argsBatch, _ := json.Marshal(map[string]any{
		"action": "add",
		"name":   "worker",
		"brief":  "Audit module",
		"tasks":  []string{"Part 1", "Part 2"},
	})
	writeWorker := func(childID, descRole, promptMsg string) {
		subDoc, _ := json.Marshal(map[string]any{
			"subagentDescriptor": map[string]any{"role": descRole},
		})
		_ = os.WriteFile(filepath.Join(brainGen, "subagents", childID+".json"), subDoc, 0o600)
		inboxDoc, _ := json.Marshal([]map[string]any{{
			"sender":  "root-conv-1",
			"content": promptMsg,
			"sourceMetadata": map[string]any{
				"tool": map[string]any{
					"conversationId": "root-conv-1",
					"toolCall": map[string]any{
						"id":            "call-swarm-batch",
						"name":          "swarm",
						"argumentsJson": string(argsBatch),
					},
				},
			},
		}})
		_ = os.WriteFile(filepath.Join(brainGen, "inbox", childID+".json"), inboxDoc, 0o600)
	}
	// Write in reverse order to verify natural role sort order.
	writeWorker("child-swarm-2", "Swarm Worker (worker-2)", "Audit module\n\nPart 2")
	writeWorker("child-swarm-1", "Swarm Worker (worker-1)", "Audit module\n\nPart 1")

	launches, err := InspectAntigravityDetachedSwarmLaunches(dbPath, []string{"call-swarm-batch"})
	if err != nil {
		t.Fatalf("InspectAntigravityDetachedSwarmLaunches: %v", err)
	}
	if len(launches) != 2 || launches[0].ConversationID != "child-swarm-1" || launches[0].Role != "@worker-1" || launches[1].Role != "@worker-2" {
		t.Fatalf("unexpected detached swarm launches: %+v", launches)
	}
}
