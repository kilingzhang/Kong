package protocol

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestGenerateUUIDv4Format(t *testing.T) {
	u1 := GenerateUUIDv4()
	u2 := GenerateUUIDv4()
	if len(u1) != 36 || u1 == u2 {
		t.Fatalf("unexpected uuids: %q %q", u1, u2)
	}
	if u1[14] != '4' {
		t.Fatalf("expected version 4 marker, got %q", u1)
	}
}

func TestInferPluginCommandName(t *testing.T) {
	if got := InferPluginCommandName("outline", "/repo/.agents/skills/outline/SKILL.md"); got != AgentsPluginCommandPrefix+"outline" {
		t.Fatalf("InferPluginCommandName(.agents) = %q, want %q", got, AgentsPluginCommandPrefix+"outline")
	}
	if got := InferPluginCommandName("outline", "/state/extensions-runtime/claude-agents-view/global/skills/outline/SKILL.md"); got != AgentsPluginCommandPrefix+"outline" {
		t.Fatalf("InferPluginCommandName(plugin view) = %q, want %q", got, AgentsPluginCommandPrefix+"outline")
	}
	if got := InferPluginCommandName("lang-refactor", "/home/me/.claude/skills/lang-refactor/SKILL.md"); got != "" {
		t.Fatalf("InferPluginCommandName(native) = %q, want empty", got)
	}
}

func TestWritesUpdatesAsThinking(t *testing.T) {
	cases := map[string]bool{
		"claude-sonnet-4-6":      false,
		"claude-opus-4-7":        false,
		"claude-sonnet-5-0":      false,
		"claude-sonnet-5-1":      true,
		"claude-opus-5-2[1m]":    true,
		"claude-haiku-6-0":       true,
		"custom-gateway-unknown": false,
	}
	for model, want := range cases {
		if got := WritesUpdatesAsThinking(model); got != want {
			t.Fatalf("WritesUpdatesAsThinking(%q) = %v, want %v", model, got, want)
		}
	}
}

func TestIsSleepTimerCommand(t *testing.T) {
	for _, cmd := range []string{
		"sleep 5",
		"sleep 2.5m",
		"sleep .5m",
		"sleep .5m; date",
		"sleep '.5m' && echo ok",
		"sleep 1m 30s && printf done",
		"sleep 0.01s 0.02s && printf done",
		"sleep \"$DELAY\" && true",
		"sleep $((60*2)) && :",
		"start-sleep -Seconds 10",
		"timeout 30",
		"timeout /t 10",
	} {
		if !IsSleepTimerCommand(cmd) {
			t.Fatalf("expected %q to be detected as sleep command", cmd)
		}
	}
	for _, cmd := range []string{
		"",
		"sleep .",
		"sleep foo",
		"echo sleep 5",
		"sleep 5 && rm -rf /tmp/x",
		"sleep 5 && echo ok && rm -rf /tmp/x",
		"sleep 5 | cat",
	} {
		if IsSleepTimerCommand(cmd) {
			t.Fatalf("expected %q NOT to be detected as pure sleep command", cmd)
		}
	}
}

func TestExtractContextTokensPrefersLastMessageIteration(t *testing.T) {
	iters := []UsageIteration{
		{Type: "message", InputTokens: 100, CacheCreationInputTokens: 20, CacheReadInputTokens: 30, OutputTokens: 10},
		{Type: "advisor_message", InputTokens: 999, OutputTokens: 50},
		{Type: "message", InputTokens: 200, CacheCreationInputTokens: 50, CacheReadInputTokens: 40, OutputTokens: 25},
	}
	ctxTok, cachedTok, outTok := ExtractContextTokens(iters, 1, 2, 3, 4)
	if ctxTok != 290 || cachedTok != 40 || outTok != 25 {
		t.Fatalf("got (%d, %d, %d), want (290, 40, 25)", ctxTok, cachedTok, outTok)
	}
	if !HasMessageIteration(iters) {
		t.Fatal("expected HasMessageIteration true")
	}

	ctxTok2, cachedTok2, outTok2 := ExtractContextTokens([]UsageIteration{{Type: "advisor_message", InputTokens: 10}}, 10, 5, 2, 7)
	if ctxTok2 != 17 || cachedTok2 != 2 || outTok2 != 7 {
		t.Fatalf("fallback got (%d, %d, %d), want (17, 2, 7)", ctxTok2, cachedTok2, outTok2)
	}
}

func TestPermissionHelpersAndAskUserQuestions(t *testing.T) {
	if !IsDangerousRemovalDecisionReason("\x1b[31mDangerous rm detected\x1b[0m") {
		t.Fatal("expected ANSI-wrapped dangerous rm reason to match")
	}
	if got := ParseExitPlanMode(json.RawMessage(`{"plan":"  # Step 1  "}`)); got != "# Step 1" {
		t.Fatalf("ParseExitPlanMode = %q", got)
	}

	resp := BuildPermissionResponse("Bash", "toolu_1", map[string]any{"command": "ls"}, []map[string]any{
		{"type": "setMode", "mode": "acceptEdits"},
		{"type": "addRules", "rules": []map[string]any{{"toolName": "Bash"}}},
	}, PermissionDecision{
		Action: "acceptForSession",
	})
	if resp["behavior"] != "allow" || resp["decisionClassification"] != "user_permanent" {
		t.Fatalf("unexpected allow response: %#v", resp)
	}
	if ups := ToSessionPermissionUpdatesFiltered("Bash", []map[string]any{{"type": "setMode"}}, true); len(ups) != 1 || ups[0]["type"] != "addRules" {
		t.Fatalf("expected filtered fallback addRules, got %#v", ups)
	}

	qs := ParseAskUserQuestions(json.RawMessage(`{"questions":[{"question":"Pick target?","options":[{"label":"macOS","preview":"arm64"}]}]}`))
	if len(qs) != 1 || qs[0].ID != "Pick target?" || qs[0].Header != "Question 1" || qs[0].Options[0].Preview != "arm64" {
		t.Fatalf("unexpected parsed questions: %#v", qs)
	}
}

func TestDetectGitPushRepoHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX execute bit test")
	}
	dir := t.TempDir()
	hooksDir := filepath.Join(dir, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(hooksDir, "pre-push")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := DetectGitPushRepoHooks(dir, "git push origin main"); len(got) != 1 || got[0] != "pre-push" {
		t.Fatalf("DetectGitPushRepoHooks = %#v, want [pre-push]", got)
	}
	if got := DetectGitPushRepoHooks(dir, "git push --no-verify origin main"); len(got) != 0 {
		t.Fatalf("expected --no-verify to return no hooks, got %#v", got)
	}
}

func TestLedgerDeltaAndFormatTurnErrorDetailed(t *testing.T) {
	l1, wins := ParseModelLedger(json.RawMessage(`{"claude-opus-4-7":{"inputTokens":10,"cacheReadInputTokens":5,"cacheCreationInputTokens":2,"outputTokens":8,"contextWindow":200000}}`))
	l2, _ := ParseModelLedger(json.RawMessage(`{"claude-opus-4-7":{"inputTokens":20,"cacheReadInputTokens":10,"cacheCreationInputTokens":2,"outputTokens":15,"contextWindow":200000}}`))
	if wins["claude-opus-4-7"] != 200000 {
		t.Fatalf("expected contextWindow 200000, got %#v", wins)
	}
	if d := ComputeLedgerDelta(nil, l1); d != nil {
		t.Fatal("expected nil delta when prev is nil")
	}
	d := ComputeLedgerDelta(l1, l2)
	if d == nil || d.InputTokens != 15 || d.OutputTokens != 7 {
		t.Fatalf("unexpected delta: %#v", d)
	}

	longCJK := strings.Repeat("中", 600)
	_, msg, _ := FormatTurnErrorDetailed("error", longCJK, nil, "api_error", 403, time.Now())
	if !utf8.ValidString(msg) || len([]rune(msg)) != 500 {
		t.Fatalf("expected valid 500-rune UTF-8 string, valid=%v len=%d", utf8.ValidString(msg), len([]rune(msg)))
	}

	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	raw429 := "API Error: Request rejected (429) · All credentials for model claude-sonnet: (reset after 1s) outer (reset after 1m)"
	status, _, resetAt := FormatTurnErrorDetailed("error", raw429, nil, "api_error", 429, now)
	if status != "failed" || resetAt != "2026-11-27T10:01:00Z" {
		t.Fatalf("status=%q resetAt=%q, want failed / +1m", status, resetAt)
	}
}

func TestDecodeFrameAllTypesAndSubtypes(t *testing.T) {
	lines := []string{
		`{"type":"control_request","request_id":"req-1","request":{"subtype":"can_use_tool"}}`,
		`{"type":"control_cancel_request","request_id":"req-1"}`,
		`{"type":"control_response","response":{"request_id":"req-2","subtype":"success","response":{}}}`,
		`{"type":"command_lifecycle","command_uuid":"cmd-1","state":"started","session_id":"s1"}`,
		`{"type":"conversation_reset","session_id":"s1"}`,
		`{"type":"keep_alive","session_id":"s1"}`,
		`{"type":"system","subtype":"init","session_id":"s1","model":"claude-sonnet-4-6"}`,
		`{"type":"system","subtype":"status","status":"requesting","permissionMode":"default"}`,
		`{"type":"system","subtype":"session_title_changed","title":"Renamed"}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"t1"}]}`,
		`{"type":"system","subtype":"model_refusal_fallback","message":"fallback notice"}`,
		`{"type":"system","subtype":"ui_panes","focus_pane_id":"pane-1"}`,
		`{"type":"system","subtype":"compact_boundary","compact_metadata":{"trigger":"auto","pre_tokens":12000}}`,
		`{"type":"system","subtype":"task_started","task_id":"t1","tool_use_id":"toolu_1"}`,
		`{"type":"system","subtype":"task_progress","task_id":"t1","usage":{"tool_uses":2,"total_tokens":50}}`,
		`{"type":"system","subtype":"task_notification","task_id":"t1","status":"completed"}`,
		`{"type":"system","subtype":"task_updated","task_id":"t1","patch":{"status":"completed"}}`,
		`{"type":"system","subtype":"api_retry","attempt":1,"max_attempts":3,"retry_delay_ms":500}`,
		`{"type":"system","subtype":"hook_started","hook_id":"h1","hook_name":"pre-tool"}`,
		`{"type":"system","subtype":"commands_changed","commands":[{"name":"/plan"}]}`,
		`{"type":"system","subtype":"thinking_tokens","estimated_tokens":42,"estimated_tokens_delta":12}`,
		`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","utilization":0.9}}`,
		`{"type":"prompt_suggestion","suggestion":"Run go test"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}}`,
		`{"type":"result","subtype":"success","uuid":"res-1","session_id":"s1","user_message_uuid":"u-1","result":"done"}`,
	}

	for _, line := range lines {
		ev, err := DecodeFrame([]byte(line))
		if err != nil {
			t.Fatalf("DecodeFrame(%s): %v", line, err)
		}
		switch ev.(type) {
		case UnknownFrameEvent, UnknownSystemEvent:
			t.Fatalf("unexpected unknown event %T for %s", ev, line)
		}
		if res, ok := ev.(ResultEvent); ok {
			if !res.Frame.HasEchoedUUID() || res.Frame.UUID != "res-1" {
				t.Fatalf("unexpected ResultEvent frame: %+v", res.Frame)
			}
		}
	}

	// Claude Code 2.1.333+ heartbeats while a long wait is in progress; a start-up
	// mark is the only field the line may carry.
	for _, line := range []string{
		`{"type":"keep_alive","session_id":"s1"}`,
		`{"type":"keep_alive","startup_mark":"query_started"}`,
	} {
		ev, err := DecodeFrame([]byte(line))
		if err != nil {
			t.Fatalf("DecodeFrame(%s): %v", line, err)
		}
		keepAlive, ok := ev.(KeepAliveEvent)
		if !ok || keepAlive.EventType() != "keep_alive" {
			t.Fatalf("DecodeFrame(%s) = %T, want KeepAliveEvent", line, ev)
		}
	}
}

// Claude Code 2.1.339+ tags a subagent-owned background task and its notice, and an ask
// for a call that auto mode could not safety-check allows that one call only.
func TestDecodeTaskOwnershipAndAutoModeUncheckedAsk(t *testing.T) {
	started, err := DecodeFrame([]byte(`{"type":"system","subtype":"task_started","task_id":"bg-1","tool_use_id":"toolu_bg","task_type":"local_bash","description":"git log -5","is_backgrounded":true,"parent_task_id":"agent-1","owned_by_subagent":true}`))
	if err != nil {
		t.Fatalf("DecodeFrame(task_started): %v", err)
	}
	startedEvent, ok := started.(TaskStartedEvent)
	if !ok || startedEvent.Frame.ParentTaskID != "agent-1" || !startedEvent.Frame.OwnedBySubagent || !startedEvent.Frame.IsBackgrounded {
		t.Fatalf("unexpected task_started event: %+v", startedEvent.Frame)
	}

	owned, err := DecodeFrame([]byte(`{"type":"system","subtype":"task_notification","task_id":"bg-1","tool_use_id":"toolu_bg","status":"completed","owned_by_subagent":true}`))
	if err != nil {
		t.Fatalf("DecodeFrame(task_notification): %v", err)
	}
	ownedEvent, ok := owned.(TaskNotificationEvent)
	if !ok || !ownedEvent.Frame.OwnedBySubagent {
		t.Fatalf("expected an owned task_notification event, got %+v", owned)
	}

	root, err := DecodeFrame([]byte(`{"type":"system","subtype":"task_notification","task_id":"bg-2","status":"completed"}`))
	if err != nil {
		t.Fatalf("DecodeFrame(root task_notification): %v", err)
	}
	rootEvent, ok := root.(TaskNotificationEvent)
	if !ok || rootEvent.Frame.OwnedBySubagent {
		t.Fatalf("a main-thread notice must not decode as subagent-owned, got %+v", rootEvent.Frame)
	}

	var ask CanUseToolRequest
	rawAsk := `{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"toolu_1","input":{"command":"ls"},"auto_mode_unchecked":true}`
	if err := json.Unmarshal([]byte(rawAsk), &ask); err != nil {
		t.Fatalf("unmarshal can_use_tool: %v", err)
	}
	if !ask.AutoModeUnchecked || !ask.AllowCoversSingleCall() {
		t.Fatalf("an unchecked ask must allow this call only, got %+v", ask)
	}
	if (CanUseToolRequest{ToolName: "Bash"}).AllowCoversSingleCall() {
		t.Fatal("an ordinary ask must keep its session-scope choices")
	}
}

func TestPermissionDecisionSingleCallDropsSessionScope(t *testing.T) {
	answers := map[string][]string{"feedback": {"not this time"}}
	for _, action := range []string{"acceptforsession", "accept_for_session", "allow_session", "ACCEPTFORSESSION", "accept", "deny"} {
		dec := PermissionDecision{Action: action, GrantScope: "session", Answers: answers}.SingleCall()
		want := "accept"
		if action == "deny" {
			want = "deny"
		}
		if dec.Action != want {
			t.Fatalf("SingleCall(%q) = %q", action, dec.Action)
		}
		if dec.GrantScope != "" {
			t.Fatalf("SingleCall(%q) must drop the grant scope, got %q", action, dec.GrantScope)
		}
	}
	resp := BuildPermissionResponse("Bash", "toolu_1", nil, []map[string]any{{"type": "addRules"}},
		PermissionDecision{Action: "deny", GrantScope: "session", Answers: answers}.SingleCall())
	if resp["behavior"] != "deny" || resp["message"] != "The user declined this tool call and said:\nnot this time" {
		t.Fatalf("a narrowed deny must keep its feedback, got %+v", resp)
	}
}

func TestToolsDialogsWorkflowBudgetSkillsAndSidecars(t *testing.T) {
	changes := ExtractToolFileChanges("Edit", json.RawMessage(`{"file_path":"a.go","old_string":"a\nb","new_string":"a\nc\nd"}`))
	if len(changes) != 1 || changes[0].Additions != 3 || changes[0].Deletions != 2 {
		t.Fatalf("ExtractToolFileChanges = %+v", changes)
	}
	adds, dels := CountUnifiedDiffLines("--- a\n+++ b\n-old\n+new1\n+new2\n")
	if adds != 2 || dels != 1 {
		t.Fatalf("CountUnifiedDiffLines = (%d, %d)", adds, dels)
	}
	if md := ExtractTodosMarkdown(json.RawMessage(`{"todos":[{"content":"ship","status":"completed"}]}`)); !strings.Contains(md, "- [x] ship") {
		t.Fatalf("ExtractTodosMarkdown = %q", md)
	}

	var checklist TaskChecklistState
	md1 := checklist.Apply("taskcreate", json.RawMessage(`{"subject":"Build SDK"}`), json.RawMessage(`{"task":{"id":"1","subject":"Build SDK","status":"pending"}}`))
	md2 := checklist.Apply("taskupdate", json.RawMessage(`{"taskId":"1","status":"completed"}`), nil)
	if !strings.Contains(md1, "- [ ] Build SDK") || !strings.Contains(md2, "- [x] Build SDK") {
		t.Fatalf("unexpected checklist progression:\n%s\n%s", md1, md2)
	}
	if !IsExternalMCPAuthCandidate("local-fs", "") || IsExternalMCPAuthCandidate("claude.ai Notion", "") || IsExternalMCPAuthCandidate("notion", "claudeai") {
		t.Fatal("unexpected IsExternalMCPAuthCandidate result")
	}

	schema := StripSchemaDefaults(map[string]any{
		"properties": map[string]any{
			"count":   map[string]any{"type": "integer", "default": 3},
			"default": map[string]any{"type": "boolean"},
		},
	})
	form := BuildMCPElicitationFormContent(schema, map[string][]string{
		"count":   {"7"},
		"default": {"true"},
	})
	if form["count"] != int64(7) || form["default"] != true {
		t.Fatalf("BuildMCPElicitationFormContent = %#v", form)
	}
	dlg := UserDialogRequest{
		DialogKind: "resume_return",
		Payload:    &UserDialogPayload{SessionAgeMinutes: 75, EstimatedTokens: 12345},
	}
	if q := dlg.FormatResumeReturnQuestion(); !strings.Contains(q, "1h 15m") || !strings.Contains(q, "12,345") {
		t.Fatalf("FormatResumeReturnQuestion = %q", q)
	}

	pIdx := 0
	aIdx := 0
	wf := MergeWorkflowProgress(nil, "build-pipeline", &WorkflowRunHandles{RunID: "run-1"}, []WorkflowProgressEntry{
		{Type: "workflow_phase", Index: &pIdx, Title: "Phase 1"},
		{Type: "workflow_agent", Index: &aIdx, PhaseIndex: &pIdx, Label: "worker-1", State: "running", Attempt: 1},
	}, &TaskUsage{TotalTokens: 100, ToolUses: 2, DurationMs: 500})
	if wf == nil || wf.RunHandles.RunID != "run-1" || len(wf.Phases) != 1 || len(wf.Agents) != 1 || wf.TotalTokens != 100 {
		t.Fatalf("unexpected workflow state: %+v", wf)
	}

	b := NewAttachmentBudget()
	if !b.ReservePDF("turn-1", 10, 1024) {
		t.Fatal("ReservePDF failed unexpectedly")
	}
	b.Commit("turn-1")
	b.BeginCompaction()
	b.OnFullCompaction()
	if snap := b.Snapshot(); snap.UsedPages != 0 || snap.UsedBytes != 0 {
		t.Fatalf("expected budget reset after compaction, got %+v", snap)
	}

	disp := PlanSkillDispatch("fix bug $deploy prod", map[string]SkillTarget{
		"deploy": {Path: "/skills/deploy/SKILL.md", CommandName: "deploy"},
	})
	if disp == nil || disp.LeadingText != "fix bug" || disp.CommandText != "/deploy prod" {
		t.Fatalf("PlanSkillDispatch = %+v", disp)
	}

	loopSkills := map[string]SkillTarget{
		"lang-refactor": {Path: "/repo/.agents/skills/lang-refactor/SKILL.md"},
	}
	loopPrompt := "/loop 10m Refactor the project in Rust"
	injected := InjectUnmentionedChipSkills(loopPrompt, 0, []string{"lang-refactor"}, loopSkills)
	if injected != "/loop 10m $lang-refactor Refactor the project in Rust" {
		t.Fatalf("expected /loop interval before chip, got %q", injected)
	}
	loopDisp := PlanSkillDispatchFrom(injected, 0, loopSkills)
	if loopDisp == nil || loopDisp.LeadingText != "/loop 10m /lang-refactor Refactor the project in Rust" || loopDisp.CommandText != "" {
		t.Fatalf("expected /loop to stay leading, got %+v", loopDisp)
	}
	multiSkills := map[string]SkillTarget{
		"lang-refactor": {Path: "/repo/.agents/skills/lang-refactor/SKILL.md"},
		"review":        {Path: "/repo/.agents/skills/review/SKILL.md"},
	}
	multiInjected := InjectUnmentionedChipSkills("/loop 10m Refactor and review", 0, []string{"lang-refactor", "review"}, multiSkills)
	if multiInjected != "/loop 10m $lang-refactor $review Refactor and review" {
		t.Fatalf("expected multiple chips after the /loop interval, got %q", multiInjected)
	}
	multiDisp := PlanSkillDispatchFrom(multiInjected, 0, multiSkills)
	if multiDisp == nil || multiDisp.LeadingText != "/loop 10m /lang-refactor /review Refactor and review" || multiDisp.CommandText != "" {
		t.Fatalf("expected multiple /loop chips to stay in place, got %+v", multiDisp)
	}

	plainSlash := "/review-pr 1234"
	if got := InjectUnmentionedChipSkills(plainSlash, 0, []string{"lang-refactor"}, loopSkills); got != plainSlash {
		t.Fatalf("expected explicit slash command to stay untouched, got %q", got)
	}
	if disp := PlanSkillDispatchFrom("/review-pr $lang-refactor 1234", 0, loopSkills); disp != nil {
		t.Fatalf("expected explicit slash command dispatch to stay untouched, got %+v", disp)
	}

	nbPath := filepath.Join(t.TempDir(), "sample.ipynb")
	nbJSON := `{"cells":[{"cell_type":"markdown","source":["# Title\n"]},{"cell_type":"code","source":["print(1)"]}]}`
	if err := os.WriteFile(nbPath, []byte(nbJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	sidecar := ExtractDocumentTextSidecar(nbPath)
	if sidecar == "" {
		t.Fatal("expected non-empty ExtractDocumentTextSidecar path")
	}
	defer func() { _ = os.Remove(sidecar) }()
	sidecarRaw, err := os.ReadFile(sidecar)
	if err != nil {
		t.Fatalf("read sidecar %s: %v", sidecar, err)
	}
	if !strings.Contains(string(sidecarRaw), "# Title") || !strings.Contains(string(sidecarRaw), "print(1)") {
		t.Fatalf("sidecar content = %q", string(sidecarRaw))
	}

	if !ShouldRestoreModelLedgerOnResume("2.1.280") || !ShouldRestoreModelLedgerOnResume("v2.2.0-rc1") {
		t.Fatal("expected ShouldRestoreModelLedgerOnResume true for >= 2.1.280")
	}
	if ShouldRestoreModelLedgerOnResume("2.1.279") || ShouldRestoreModelLedgerOnResume("") {
		t.Fatal("expected ShouldRestoreModelLedgerOnResume false for < 2.1.280 or empty")
	}

	pngHdr := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0}
	if got := ResolveImageMime(pngHdr, "", "misleading.txt"); got != "image/png" {
		t.Fatalf("ResolveImageMime PNG bytes = %q, want image/png", got)
	}
	if got := ResolveImageMime([]byte("GIF89a..."), "image/png", "photo.jpg"); got != "image/gif" {
		t.Fatalf("ResolveImageMime GIF bytes = %q, want image/gif", got)
	}
}
