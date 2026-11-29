//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadCodexWireTraceMultiModelIncrementalAndCompaction(t *testing.T) {
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")
	t.Setenv("KONG_STATE_DIR", "")

	stateDir := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("wire-proj", stateDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Wire Trace Test",
		Engine:    agentproto.EngineCodex,
		Model:     "gpt-5.4",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	threadID := "019d9999-aaaa-7bbb-8ccc-111122223333"
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverCodex, "codex:default", "local", threadID, 0)
	}); err != nil {
		t.Fatalf("bind thread: %v", err)
	}

	rolloutPath := filepath.Join(stateDir, "rollout-test-"+threadID+".jsonl")
	b64Payload := strings.Repeat("A", 900)
	initialLines := []string{
		`{"timestamp":"2026-11-21T01:00:00Z","type":"turn_context","payload":{"turn_id":"turn-1","model":"gpt-5.4","effort":"high"}}`,
		`{"timestamp":"2026-11-21T01:00:01Z","type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"<kong_scheduler_context>\n<plan>Phase 1 plan</plan>\n</kong_scheduler_context>"}]}}`,
		`{"timestamp":"2026-11-21T01:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Fix the bug"}]}}`,
		`{"timestamp":"2026-11-21T01:00:03Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":258400,"last_token_usage":{"input_tokens":20000,"cached_input_tokens":15000,"output_tokens":500},"total_token_usage":{"input_tokens":20000,"cached_input_tokens":15000,"output_tokens":500}}}}`,
		// Exact duplicate total_token_usage (Codex emits duplicate token_count heartbeats): must NOT double count!
		`{"timestamp":"2026-11-21T01:00:04Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":258400,"last_token_usage":{"input_tokens":20000,"cached_input_tokens":15000,"output_tokens":500},"total_token_usage":{"input_tokens":20000,"cached_input_tokens":15000,"output_tokens":500}}}}`,
		// Empty reasoning summary [] must be skipped cleanly.
		`{"timestamp":"2026-11-21T01:00:04.5Z","type":"response_item","payload":{"type":"reasoning","summary":[]}}`,
		`{"timestamp":"2026-11-21T01:00:05Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"call_1","arguments":"{\"cmd\":\"ls -la\"}"}}`,
		`{"timestamp":"2026-11-21T01:00:06Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call_1","output":"{\"data\":\"` + b64Payload + `\",\"ok\":true}"}}`,
		`{"timestamp":"2026-11-21T01:00:07Z","type":"turn_context","payload":{"turn_id":"turn-2","model":"gpt-5.4-mini","effort":"medium"}}`,
		`{"timestamp":"2026-11-21T01:00:08Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":258400,"last_token_usage":{"input_tokens":35000,"cached_input_tokens":28000,"output_tokens":1000},"total_token_usage":{"input_tokens":55000,"cached_input_tokens":43000,"output_tokens":1500}}}}`,
		`{"timestamp":"2026-11-21T01:00:09Z","type":"compacted","payload":{"message":"","replacement_history":[{"type":"message","role":"developer","content":[{"type":"input_text","text":"<kong_scheduler_context>latest plan</kong_scheduler_context>"}]},{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for /repo\nrules"}]},{"type":"compaction","encrypted_content":"` + strings.Repeat("Z", 1200) + `"}]}}`,
		`{"timestamp":"2026-11-21T01:00:10Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":258400,"last_token_usage":{"input_tokens":18000,"cached_input_tokens":10000,"output_tokens":400},"total_token_usage":{"input_tokens":73000,"cached_input_tokens":53000,"output_tokens":1900}}}}`,
	}
	if err := os.WriteFile(rolloutPath, []byte(strings.Join(initialLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write rollout: %v", err)
	}
	recordCodexRolloutPath(threadID, rolloutPath)
	svc.recordCodexWireRPC(sess.ID, threadID, "thread/start", "gpt-5.4", "high", "thread/start (developerInstructions)", "<kong_scheduler_context>init</kong_scheduler_context>")

	// 1. Full initial load
	snap, err := svc.LoadCodexWireTrace(context.Background(), sess.ID, 0, 250)
	if err != nil {
		t.Fatalf("LoadCodexWireTrace initial: %v", err)
	}
	if snap.ThreadID != threadID {
		t.Fatalf("ThreadID = %q, want %q", snap.ThreadID, threadID)
	}
	if snap.ContextWindow != 258400 || snap.CurrentTokens != 18400 {
		t.Fatalf("context = %d/%d, want 18400/258400", snap.CurrentTokens, snap.ContextWindow)
	}
	if snap.CompactionCount != 1 {
		t.Fatalf("CompactionCount = %d, want 1", snap.CompactionCount)
	}
	if len(snap.ModelStats) != 2 {
		b, _ := json.Marshal(snap.ModelStats)
		t.Fatalf("expected 2 models, got %d: %s", len(snap.ModelStats), string(b))
	}
	// Verify gpt-5.4 had 1 call (duplicate heartbeat NOT double-counted!)
	m0 := snap.ModelStats[0]
	if m0.Model != "gpt-5.4" || m0.Calls != 1 || m0.InputTokens != 20000 || m0.CachedInputTokens != 15000 || m0.UncachedInputTokens != 5000 || m0.OutputTokens != 500 {
		t.Fatalf("unexpected gpt-5.4 stats: %+v", m0)
	}
	if m0.CacheHitRate < 0.74 || m0.CacheHitRate > 0.76 {
		t.Fatalf("gpt-5.4 CacheHitRate = %.4f, want 0.75", m0.CacheHitRate)
	}
	if m0.CostUSD <= 0 || m0.CacheSavingsUSD <= 0 {
		t.Fatalf("expected positive CostUSD & CacheSavingsUSD for gpt-5.4, got %+v", m0)
	}
	// Verify gpt-5.4-mini had 2 calls (35k + 18k = 53k input, 28k + 10k = 38k cached, 1k + 400 = 1400 out)
	m1 := snap.ModelStats[1]
	if m1.Model != "gpt-5.4-mini" || m1.Calls != 2 || m1.InputTokens != 53000 || m1.CachedInputTokens != 38000 || m1.OutputTokens != 1400 {
		t.Fatalf("unexpected gpt-5.4-mini stats: %+v", m1)
	}

	// Verify base64 scrubbing, compaction breakdown, and RPC merge inside Turns (snap.Entries is intentionally omitted when Turns is populated)
	if len(snap.Entries) != 0 {
		t.Fatalf("expected snap.Entries to be omitted when Turns is populated to prevent duplicate payload bloat, got %d", len(snap.Entries))
	}
	var foundBase64Scrubbed, foundCompaction, foundRPC bool
	for _, tr := range snap.Turns {
		for _, e := range tr.Entries {
			if e.Kind == "tool_output" {
				if strings.Contains(e.Content, b64Payload) {
					t.Fatalf("base64 payload was NOT scrubbed from tool_output")
				}
				if strings.Contains(e.Content, "[base64 omitted:") {
					foundBase64Scrubbed = true
				}
			}
			if e.Kind == "compaction" {
				foundCompaction = true
				if e.CompactionPreTok != 36000 || e.CompactionPostTok != 18000 {
					t.Fatalf("compaction pre/post = %d/%d, want 36000/18000", e.CompactionPreTok, e.CompactionPostTok)
				}
				if len(e.CompactionSummary) < 3 {
					t.Fatalf("expected >=3 compaction breakdown buckets, got %+v", e.CompactionSummary)
				}
			}
			if e.Kind == "rpc" && strings.Contains(e.Title, "thread/start") {
				foundRPC = true
			}
		}
	}
	if !foundBase64Scrubbed || !foundCompaction || !foundRPC {
		t.Fatalf("missing expected entries: base64=%v compaction=%v rpc=%v", foundBase64Scrubbed, foundCompaction, foundRPC)
	}
	// Verify Turn-level summaries, CallID pairing, and empty reasoning filtering
	if len(snap.Turns) != 2 {
		t.Fatalf("expected 2 turns, got %d", len(snap.Turns))
	}
	if snap.Turns[0].Index != 1 || snap.Turns[0].TurnID != "turn-1" || snap.Turns[0].ToolCalls != 1 || snap.Turns[0].DeveloperCount != 1 || snap.Turns[0].ReasoningCount != 0 {
		t.Fatalf("unexpected Turn #1 summary: %+v", snap.Turns[0])
	}
	if snap.Turns[0].PromptPreview != "Fix the bug" {
		t.Fatalf("Turn #1 PromptPreview = %q, want %q", snap.Turns[0].PromptPreview, "Fix the bug")
	}
	if snap.Turns[1].Index != 2 || snap.Turns[1].TurnID != "turn-2" || snap.Turns[1].CompactionCount != 1 || snap.Turns[1].CompactionPostTok != 18000 {
		t.Fatalf("unexpected Turn #2 summary: %+v", snap.Turns[1])
	}
	var pairedCallIDs int
	for _, e := range snap.Turns[0].Entries {
		if e.CallID == "call_1" {
			pairedCallIDs++
		}
	}
	if pairedCallIDs != 2 {
		t.Fatalf("expected both tool_call and tool_output in Turn #1 to carry CallID=call_1, got %d", pairedCallIDs)
	}

	// 2. Unchanged incremental poll must return Unchanged=true and empty Entries
	unchangedSnap, err := svc.LoadCodexWireTrace(context.Background(), sess.ID, snap.FileOffset, 250)
	if err != nil {
		t.Fatalf("LoadCodexWireTrace unchanged: %v", err)
	}
	if !unchangedSnap.Unchanged || len(unchangedSnap.Entries) != 0 {
		t.Fatalf("expected Unchanged=true with 0 entries, got Unchanged=%v entries=%d", unchangedSnap.Unchanged, len(unchangedSnap.Entries))
	}

	// 3. Append a new assistant message + token_count and verify incremental tail read
	f, err := os.OpenFile(rolloutPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open append: %v", err)
	}
	appendLines := strings.Join([]string{
		`{"timestamp":"2026-11-21T01:00:11Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"All done."}]}}`,
		`{"timestamp":"2026-11-21T01:00:12Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":258400,"last_token_usage":{"input_tokens":19500,"cached_input_tokens":18000,"output_tokens":120},"total_token_usage":{"input_tokens":92500,"cached_input_tokens":71000,"output_tokens":2020}}}}`,
	}, "\n") + "\n"
	if _, err := f.WriteString(appendLines); err != nil {
		_ = f.Close()
		t.Fatalf("append write: %v", err)
	}
	_ = f.Close()

	incSnap, err := svc.LoadCodexWireTrace(context.Background(), sess.ID, snap.FileOffset, 250)
	if err != nil {
		t.Fatalf("LoadCodexWireTrace incremental: %v", err)
	}
	if incSnap.Unchanged {
		t.Fatalf("expected Unchanged=false after append")
	}
	if incSnap.FileOffset <= snap.FileOffset {
		t.Fatalf("expected FileOffset to advance (%d -> %d)", snap.FileOffset, incSnap.FileOffset)
	}
	if incSnap.CurrentTokens != 19620 {
		t.Fatalf("CurrentTokens = %d, want 19620", incSnap.CurrentTokens)
	}
	// gpt-5.4-mini should now have 3 calls and 53000 + 19500 = 72500 input tokens (not double counted)
	if incSnap.ModelStats[1].Calls != 3 || incSnap.ModelStats[1].InputTokens != 72500 {
		t.Fatalf("incremental gpt-5.4-mini stats wrong: %+v", incSnap.ModelStats[1])
	}
}

func TestLoadCodexWireTraceStaysBelow1MiBAndLoadsOlderTurnOnDemand(t *testing.T) {
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")
	t.Setenv("KONG_STATE_DIR", "")

	stateDir := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("wire-big", stateDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Large Rollout Budget Test",
		Engine:    agentproto.EngineCodex,
		Model:     "gpt-5.4",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	threadID := "019dffff-aaaa-7bbb-8ccc-999988887777"
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverCodex, "codex:default", "local", threadID, 0)
	}); err != nil {
		t.Fatalf("bind thread: %v", err)
	}

	// Build a 60-turn rollout with ~24 KiB per turn (~1.5+ MiB total raw content)
	bigText := strings.Repeat("log-line-payload-0123456789abcdef\n", 700)
	var b strings.Builder
	for i := 1; i <= 60; i++ {
		tid := "turn-" + string(rune('0'+(i/10))) + string(rune('0'+(i%10)))
		ts := "2026-11-21T02:" + string(rune('0'+(i/10))) + string(rune('0'+(i%10))) + ":00Z"
		rec1, _ := json.Marshal(map[string]any{
			"timestamp": ts,
			"type":      "turn_context",
			"payload":   map[string]any{"turn_id": tid, "model": "gpt-5.4", "effort": "high"},
		})
		rec2, _ := json.Marshal(map[string]any{
			"timestamp": ts,
			"type":      "response_item",
			"payload":   map[string]any{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": "Prompt for " + tid}}},
		})
		rec3, _ := json.Marshal(map[string]any{
			"timestamp": ts,
			"type":      "response_item",
			"payload":   map[string]any{"type": "function_call", "name": "exec_command", "call_id": "c_" + tid, "arguments": `{"cmd":"cat huge.log"}`},
		})
		rec4, _ := json.Marshal(map[string]any{
			"timestamp": ts,
			"type":      "response_item",
			"payload":   map[string]any{"type": "function_call_output", "call_id": "c_" + tid, "output": "MARKER_" + tid + "\n" + bigText},
		})
		b.Write(rec1)
		b.WriteByte('\n')
		b.Write(rec2)
		b.WriteByte('\n')
		b.Write(rec3)
		b.WriteByte('\n')
		b.Write(rec4)
		b.WriteByte('\n')
	}
	rolloutPath := filepath.Join(stateDir, "rollout-big-"+threadID+".jsonl")
	if err := os.WriteFile(rolloutPath, []byte(b.String()), 0o600); err != nil {
		t.Fatalf("write rollout: %v", err)
	}
	recordCodexRolloutPath(threadID, rolloutPath)

	snap, err := svc.LoadCodexWireTrace(context.Background(), sess.ID, 0, 250)
	if err != nil {
		t.Fatalf("LoadCodexWireTrace: %v", err)
	}
	encoded, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snap: %v", err)
	}
	if len(encoded) > 750*1024 {
		t.Fatalf("overview JSON = %d bytes, exceeds safe 750 KiB budget (kongd MaxMessageBytes is 1 MiB)", len(encoded))
	}
	if len(snap.Turns) != 60 {
		t.Fatalf("expected all 60 turn summaries, got %d", len(snap.Turns))
	}
	if !snap.Turns[0].EntriesTrimmed || len(snap.Turns[0].Entries) != 0 {
		t.Fatalf("expected oldest turn #1 to have EntriesTrimmed=true in overview")
	}

	// Now load trimmed Turn #1 on demand via file-offset seek!
	detail, err := svc.LoadCodexWireTraceTurn(context.Background(), sess.ID, 1)
	if err != nil {
		t.Fatalf("LoadCodexWireTraceTurn(1): %v", err)
	}
	detailJSON, _ := json.Marshal(detail)
	if len(detailJSON) > 750*1024 {
		t.Fatalf("turn detail JSON = %d bytes, exceeds safe 750 KiB budget", len(detailJSON))
	}
	var foundFullMarker bool
	for _, e := range detail.Entries {
		if e.Kind == "tool_output" && strings.Contains(e.Content, "MARKER_turn-01") && len(e.Content) > 10000 {
			foundFullMarker = true
		}
	}
	if !foundFullMarker {
		t.Fatalf("expected on-demand LoadCodexWireTraceTurn(1) to recover full 24KB tool_output for turn-01, got %d entries", len(detail.Entries))
	}
}

func TestLoadCodexWireTraceMultiSegmentAndCarryOverGuard(t *testing.T) {
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")
	t.Setenv("KONG_STATE_DIR", "")

	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	stateDir := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("wire-seg", stateDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}

	// Case 1: Thread spans 2 segments across 2 days (base segment + _<seg> continuation segment).
	tid := "01a1f806-aaaa-7bbb-8ccc-000000000001"
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Multi Segment Session",
		Engine:    agentproto.EngineCodex,
		Model:     "gpt-5.4",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverCodex, "codex:default", "local", tid, 0)
	}); err != nil {
		t.Fatalf("bind: %v", err)
	}

	day1 := filepath.Join(codexHome, "sessions", "2026", "11", "20")
	day2 := filepath.Join(codexHome, "sessions", "2026", "11", "21")
	_ = os.MkdirAll(day1, 0o755)
	_ = os.MkdirAll(day2, 0o755)

	seg1 := filepath.Join(day1, "rollout-2026-11-20T16-15-09-"+tid+".jsonl")
	seg2 := filepath.Join(day2, "rollout-2026-11-21T04-26-31-"+tid+"_01a1faa3-seg2.jsonl")

	seg1Lines := strings.Join([]string{
		`{"timestamp":"2026-11-20T16:15:10Z","type":"turn_context","payload":{"turn_id":"turn-seg1","model":"auto/deepseek-v4.1-flash","effort":"medium"}}`,
		`{"timestamp":"2026-11-20T16:15:11Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Seg1 deepseek work"}]}}`,
		`{"timestamp":"2026-11-20T16:15:12Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":258400,"last_token_usage":{"input_tokens":180000,"cached_input_tokens":170000,"output_tokens":1000,"total_tokens":181000},"total_token_usage":{"input_tokens":400000000,"cached_input_tokens":380000000,"output_tokens":1400000,"total_tokens":401400000}}}}`,
	}, "\n") + "\n"
	seg2Lines := strings.Join([]string{
		`{"timestamp":"2026-11-21T04:26:32Z","type":"turn_context","payload":{"turn_id":"turn-seg2","model":"gpt-5.4","effort":"high"}}`,
		`{"timestamp":"2026-11-21T04:26:33Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Seg2 gpt-5.4 follow-up"}]}}`,
		`{"timestamp":"2026-11-21T04:26:35Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":258400,"last_token_usage":{"input_tokens":200000,"cached_input_tokens":198000,"output_tokens":500,"total_tokens":200500},"total_token_usage":{"input_tokens":400200000,"cached_input_tokens":380198000,"output_tokens":1400500,"total_tokens":401600500}}}}`,
	}, "\n") + "\n"

	if err := os.WriteFile(seg1, []byte(seg1Lines), 0o600); err != nil {
		t.Fatalf("write seg1: %v", err)
	}
	if err := os.WriteFile(seg2, []byte(seg2Lines), 0o600); err != nil {
		t.Fatalf("write seg2: %v", err)
	}
	// Simulate Thread.Resume recording ONLY the latest continuation segment seg2!
	recordCodexRolloutPath(tid, seg2)

	snap, err := svc.LoadCodexWireTrace(context.Background(), sess.ID, 0, 250)
	if err != nil {
		t.Fatalf("LoadCodexWireTrace: %v", err)
	}
	if len(snap.Turns) != 2 {
		t.Fatalf("expected 2 stitched turns across seg1+seg2, got %d", len(snap.Turns))
	}
	if len(snap.ModelStats) != 2 {
		t.Fatalf("expected 2 models (deepseek + gpt-5.4), got %+v", snap.ModelStats)
	}
	var gptStats *agentproto.CodexWireModelStats
	for i := range snap.ModelStats {
		if snap.ModelStats[i].Model == "gpt-5.4" {
			gptStats = &snap.ModelStats[i]
		}
	}
	if gptStats == nil || gptStats.InputTokens != 200000 || gptStats.CachedInputTokens != 198000 || gptStats.OutputTokens != 500 {
		t.Fatalf("gpt-5.4 must ONLY be billed for seg2's 200K delta, NOT seg1's 400M! got %+v", gptStats)
	}
	if gptStats.CostUSD > 1.0 {
		t.Fatalf("expected small gpt-5.4 cost (< $1) for 200K (99%% cached), got $%.2f", gptStats.CostUSD)
	}

	// Verify on-demand seek works on Turn #1 (in seg1) AND Turn #2 (in seg2)
	d1, err := svc.LoadCodexWireTraceTurn(context.Background(), sess.ID, 1)
	if err != nil || len(d1.Entries) == 0 {
		t.Fatalf("LoadCodexWireTraceTurn(1) from seg1 failed: err=%v len=%d", err, len(d1.Entries))
	}
	d2, err := svc.LoadCodexWireTraceTurn(context.Background(), sess.ID, 2)
	if err != nil || len(d2.Entries) == 0 {
		t.Fatalf("LoadCodexWireTraceTurn(2) from seg2 failed: err=%v len=%d", err, len(d2.Entries))
	}

	// Case 2: Orphaned continuation segment (base segment missing on disk) must NOT bill 500M carry-over!
	tidOrphan := "01a1f806-aaaa-7bbb-8ccc-000000000002"
	sess2, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Orphan Continuation Session",
		Engine:    agentproto.EngineCodex,
		Model:     "gpt-5.4",
	})
	if err != nil {
		t.Fatalf("CreateSession2: %v", err)
	}
	if _, _, err := svc.store.UpdateSession(sess2.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverCodex, "codex:default", "local", tidOrphan, 0)
	}); err != nil {
		t.Fatalf("bind2: %v", err)
	}
	orphanSeg := filepath.Join(day2, "rollout-2026-11-21T04-28-00-"+tidOrphan+"_orphan.jsonl")
	orphanLines := strings.Join([]string{
		`{"timestamp":"2026-11-21T04:28:01Z","type":"turn_context","payload":{"turn_id":"turn-orphan","model":"gpt-5.4","effort":"high"}}`,
		`{"timestamp":"2026-11-21T04:28:02Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":258400,"last_token_usage":{"input_tokens":180000,"cached_input_tokens":178000,"output_tokens":400,"total_tokens":180400},"total_token_usage":{"input_tokens":500180000,"cached_input_tokens":480178000,"output_tokens":1500400,"total_tokens":501680400}}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(orphanSeg, []byte(orphanLines), 0o600); err != nil {
		t.Fatalf("write orphan: %v", err)
	}
	snap2, err := svc.LoadCodexWireTrace(context.Background(), sess2.ID, 0, 250)
	if err != nil {
		t.Fatalf("LoadCodexWireTrace orphan: %v", err)
	}
	if len(snap2.ModelStats) != 1 || snap2.ModelStats[0].InputTokens != 180000 {
		t.Fatalf("expected carry-over guard to bill only 180K last_token_usage, got %+v", snap2.ModelStats)
	}
}

func TestLoadCodexWireTraceSingleModelEstimatesAndDiagnostics(t *testing.T) {
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")
	t.Setenv("KONG_STATE_DIR", "")
	t.Setenv("CODEX_HOME", t.TempDir())

	stateDir := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	proj, _, err := svc.AddProject("wire-mixed", stateDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Mixed Strategy Session",
		Engine:    agentproto.EngineCodex,
		Model:     "gpt-5.4",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	tid := "01a1fa99-0000-7000-8000-000000000001"
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverCodex, "codex:default", "local", tid, 0)
	}); err != nil {
		t.Fatalf("bind: %v", err)
	}

	// Turn 1: gpt-5.4 (100K input, 90K cached, 2K output)
	// Turn 2: switch to gpt-5.4-mini with cache drop (120K input, 20K cached -> 16.7% cache hit!)
	// Turn 3: switch back to gpt-5.4 with high cache (120K input, 115K cached, 1K output)
	rollout := filepath.Join(stateDir, "rollout-mixed-"+tid+".jsonl")
	lines := strings.Join([]string{
		`{"timestamp":"2026-11-21T04:00:00Z","type":"turn_context","payload":{"turn_id":"t1","model":"gpt-5.4","effort":"high"}}`,
		`{"timestamp":"2026-11-21T04:00:01Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":258400,"last_token_usage":{"input_tokens":100000,"cached_input_tokens":90000,"output_tokens":2000,"total_tokens":102000},"total_token_usage":{"input_tokens":100000,"cached_input_tokens":90000,"output_tokens":2000,"total_tokens":102000}}}}`,
		`{"timestamp":"2026-11-21T04:01:00Z","type":"turn_context","payload":{"turn_id":"t2","model":"gpt-5.4-mini","effort":"medium"}}`,
		`{"timestamp":"2026-11-21T04:01:02Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":258400,"last_token_usage":{"input_tokens":120000,"cached_input_tokens":20000,"output_tokens":3000,"total_tokens":123000},"total_token_usage":{"input_tokens":220000,"cached_input_tokens":110000,"output_tokens":5000,"total_tokens":225000}}}}`,
		`{"timestamp":"2026-11-21T04:02:00Z","type":"turn_context","payload":{"turn_id":"t3","model":"gpt-5.4","effort":"high"}}`,
		`{"timestamp":"2026-11-21T04:02:02Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":258400,"last_token_usage":{"input_tokens":120000,"cached_input_tokens":115000,"output_tokens":1000,"total_tokens":121000},"total_token_usage":{"input_tokens":340000,"cached_input_tokens":225000,"output_tokens":6000,"total_tokens":346000}}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(rollout, []byte(lines), 0o600); err != nil {
		t.Fatalf("write rollout: %v", err)
	}
	recordCodexRolloutPath(tid, rollout)

	snap, err := svc.LoadCodexWireTrace(context.Background(), sess.ID, 0, 250)
	if err != nil {
		t.Fatalf("LoadCodexWireTrace: %v", err)
	}
	if snap.Diagnostics.HasUnpricedModels || snap.Diagnostics.AllUnpriced {
		t.Fatalf("expected all-priced mixed session, got diag=%+v", snap.Diagnostics)
	}
	if snap.Diagnostics.ModelSwitchCount != 2 {
		t.Fatalf("expected 2 model switches, got %d", snap.Diagnostics.ModelSwitchCount)
	}
	if snap.Diagnostics.SwitchCacheDrops != 1 {
		t.Fatalf("expected 1 switch cache drop (<50%%), got %d", snap.Diagnostics.SwitchCacheDrops)
	}
	if snap.Diagnostics.LowCacheTurnCount != 1 {
		t.Fatalf("expected 1 low-cache turn (<70%%), got %d", snap.Diagnostics.LowCacheTurnCount)
	}
	if snap.Diagnostics.SwitchedTurnCount != 2 {
		t.Fatalf("expected 2 switched turns, got %d", snap.Diagnostics.SwitchedTurnCount)
	}
	if len(snap.SingleModelEstimates) != 2 {
		t.Fatalf("expected single-model estimates ONLY for the 2 models used in this session, got %+v", snap.SingleModelEstimates)
	}
	// Both estimates must be the two in-session models with valid HasDelta:
	// All-on-gpt-5.4 is MORE expensive than mixed (DeltaUSD > 0), all-on-gpt-5.4-mini is CHEAPER (DeltaUSD < 0).
	var est54, estMini *agentproto.CodexWireSingleModelEstimate
	for i := range snap.SingleModelEstimates {
		e := &snap.SingleModelEstimates[i]
		if e.Model == "gpt-5.4" {
			est54 = e
		}
		if e.Model == "gpt-5.4-mini" {
			estMini = e
		}
	}
	if est54 == nil || !est54.InSession || !est54.HasDelta || est54.DeltaUSD <= 0 {
		t.Fatalf("expected all-in gpt-5.4 to be more expensive than mixed run, got %+v (actual=%.4f)", est54, snap.TotalCostUSD)
	}
	if estMini == nil || !estMini.InSession || !estMini.HasDelta || estMini.DeltaUSD >= 0 || estMini.DeltaPct <= -100 || estMini.DeltaPct >= 0 {
		t.Fatalf("expected all-in gpt-5.4-mini to be cheaper than mixed run with bounded DeltaPct in (-100,0), got %+v (actual=%.4f)", estMini, snap.TotalCostUSD)
	}
}

func TestLoadAntigravityWireTraceTranscriptAndTurnDetail(t *testing.T) {
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")
	t.Setenv("KONG_STATE_DIR", "")

	agyDir := t.TempDir()
	t.Setenv("ANTIGRAVITY_DATA_DIR", agyDir)

	stateDir := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	proj, _, err := svc.AddProject("agy-wire", stateDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	tid := "agy-conv-12345678"
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "AGY Wire Test",
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-argon",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "local", tid, 0)
	}); err != nil {
		t.Fatalf("bind: %v", err)
	}

	logDir := filepath.Join(agyDir, "brain", tid, ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatalf("mkdir logDir: %v", err)
	}
	transcriptLines := strings.Join([]string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-21T11:00:00Z","content":"<USER_REQUEST>\n检查一下 agy 协议检视\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nfoo\n</ADDITIONAL_METADATA>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-21T11:00:02Z","thinking":"Inspecting files","tool_calls":[{"id":"call_1","name":"read_file","args":{"Path":"/tmp/a.go"}}],"content":""}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-11-21T11:00:03Z","content":"package main\nfunc main() {}"}`,
		`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-21T11:00:05Z","content":"已经检查完成。"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(logDir, "transcript_full.jsonl"), []byte(transcriptLines), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}

	snap, err := svc.LoadCodexWireTrace(context.Background(), sess.ID, 0, 250)
	if err != nil {
		t.Fatalf("LoadCodexWireTrace(agy): %v", err)
	}
	if snap.ThreadID != tid {
		t.Fatalf("expected threadID %q, got %q", tid, snap.ThreadID)
	}
	if len(snap.Turns) != 1 {
		t.Fatalf("expected 1 turn from AGY transcript, got %d (%+v)", len(snap.Turns), snap.Turns)
	}
	tr := snap.Turns[0]
	if tr.PromptPreview != "检查一下 agy 协议检视" {
		t.Fatalf("expected stripped USER_REQUEST prompt preview, got %q", tr.PromptPreview)
	}
	if tr.ToolCalls != 1 || tr.ReasoningCount != 1 {
		t.Fatalf("expected 1 tool call and 1 reasoning entry, got tools=%d think=%d", tr.ToolCalls, tr.ReasoningCount)
	}
	var pairedOutput bool
	for _, e := range tr.Entries {
		if e.Kind == "tool_output" && e.CallID == "call_1" && e.ToolName == "read_file" {
			pairedOutput = true
		}
	}
	if !pairedOutput {
		t.Fatalf("expected GENERIC step to pair with call_1/read_file as tool_output, entries=%+v", tr.Entries)
	}

	// Incremental unchanged check via FileOffset fingerprint
	snap2, err := svc.LoadCodexWireTrace(context.Background(), sess.ID, snap.FileOffset, 250)
	if err != nil {
		t.Fatalf("LoadCodexWireTrace(agy unchanged): %v", err)
	}
	if !snap2.Unchanged {
		t.Fatalf("expected Unchanged=true on identical AGY fingerprint")
	}

	// On-demand turn detail check
	detail, err := svc.LoadCodexWireTraceTurn(context.Background(), sess.ID, tr.Index)
	if err != nil || len(detail.Entries) == 0 {
		t.Fatalf("LoadCodexWireTraceTurn(agy) failed: err=%v len=%d", err, len(detail.Entries))
	}
}
