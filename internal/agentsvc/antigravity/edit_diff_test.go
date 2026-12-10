//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAntigravityToolPayloadSanitization(t *testing.T) {
	raw, err := json.Marshal(map[string]any{
		"combinedOutput":   "ok output",
		"formatted_output": "ok output",
		"inlineImg":        "data:image/png;base64,AAAA",
		"imgBlock": map[string]any{
			"type":     "image",
			"mimeType": "image/png",
			"data":     "BBBB",
			"blob":     "CCCC",
		},
		"longText": strings.Repeat("x", agyToolTextLimit+500) + "TAIL_MARKER",
	})
	if err != nil {
		t.Fatal(err)
	}
	cleanRaw := sanitizeAntigravityJSONPayload(raw, agyPayloadTextBudget)
	var out map[string]any
	if err := json.Unmarshal(cleanRaw, &out); err != nil {
		t.Fatal(err)
	}
	if _, exists := out["formatted_output"]; exists {
		t.Fatalf("expected duplicate formatted_output to be stripped, got %+v", out)
	}
	if _, exists := out["inlineImg"]; exists {
		t.Fatalf("expected data:image/ string to be stripped, got %+v", out)
	}
	if img, ok := out["imgBlock"].(map[string]any); ok {
		if _, hasData := img["data"]; hasData {
			t.Fatalf("expected image data to be stripped")
		}
		if _, hasBlob := img["blob"]; hasBlob {
			t.Fatalf("expected image blob to be stripped")
		}
	}
	longVal, _ := out["longText"].(string)
	if !strings.HasPrefix(longVal, agyToolTextTruncated) || !strings.HasSuffix(longVal, "TAIL_MARKER") {
		t.Fatalf("expected bounded tail text with truncation header, got prefix=%q suffix=%q", longVal[:min(40, len(longVal))], longVal[max(0, len(longVal)-20):])
	}
}

func TestAntigravityLocatedEditDiffAndOmission(t *testing.T) {
	dir := t.TempDir()
	targetPath := filepath.Join(dir, "sample.go")
	var lines []string
	for i := 1; i <= 50; i++ {
		lines = append(lines, strings.Repeat(" ", 0)+"line "+itoaSimple(i))
	}
	lines[41] = "const answer = 41"
	preContent := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(targetPath, []byte(preContent), 0o600); err != nil {
		t.Fatal(err)
	}

	rawInput, _ := json.Marshal(map[string]any{
		"target_content":      "const answer = 41",
		"replacement_content": "const answer = 42",
		"start_line":          40,
		"end_line":            45,
	})
	patch, omitted, ok := buildAntigravityLocatedPatch(targetPath, rawInput, nil, preContent, true)
	if !ok || omitted {
		t.Fatalf("expected located patch, got ok=%v omitted=%v patch=%q", ok, omitted, patch)
	}
	if !strings.Contains(patch, "@@ -39,") {
		t.Fatalf("expected hunk with real pre-edit context line 39, got:\n%s", patch)
	}
	if !strings.Contains(patch, "-const answer = 41") || !strings.Contains(patch, "+const answer = 42") {
		t.Fatalf("expected diff lines in patch, got:\n%s", patch)
	}

	// Truncated snippet must omit diff instead of rendering truncation marker as file content.
	cutInput, _ := json.Marshal(map[string]any{
		"TargetContent":      agyToolTextTruncated + "const answer = 41",
		"ReplacementContent": "const answer = 42",
	})
	_, cutOmitted, cutOK := buildAntigravityLocatedPatch(targetPath, cutInput, nil, preContent, true)
	if !cutOK || !cutOmitted {
		t.Fatalf("expected truncated input to return omitted=true, got ok=%v omitted=%v", cutOK, cutOmitted)
	}
}

func TestAntigravitySecurityWarningExtraction(t *testing.T) {
	opt := agyPermissionOption{
		OptionID: "allow-always",
		Kind:     "allow_always",
		Meta: map[string]any{
			"agy.security.warning": map[string]any{
				"title":   "Shell access",
				"message": "Allows running arbitrary shell commands for the rest of this thread.",
			},
		},
	}
	got := extractAntigravitySecurityWarning(opt)
	if got != "Allows running arbitrary shell commands for the rest of this thread." {
		t.Fatalf("unexpected security warning: %q", got)
	}
}

func TestAntigravityPlanChecklistSubagentLiveToolsAndGoalHydrate(t *testing.T) {
	stateDir := t.TempDir()
	repoDir := t.TempDir()
	var events []agentproto.SessionEvent
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:     stateDir,
		Version:      "test",
		PurePATHOnly: true,
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			events = append(events, ev)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	drv := NewDriver(Options{Service: svc})
	svc.RegisterDriver(drv)
	t.Cleanup(func() {
		_ = drv.Close()
		_ = svc.Close()
	})
	proj, _, err := svc.AddProject("AgyAlign", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Agy Align Session",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Verify Goal survives hydrateAntigravitySession.
	if _, err := svc.SetThreadGoal(context.Background(), agentproto.ThreadGoalSetOptions{
		SessionID: sess.ID,
		Objective: "Ship full alignment",
		Status:    "active",
	}); err != nil {
		t.Fatal(err)
	}
	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if hyd.Goal == nil || hyd.Goal.Objective != "Ship full alignment" {
		t.Fatalf("expected Goal to be hydrated for Antigravity session, got %+v", hyd.Goal)
	}

	// Verify StartReview rejects Antigravity sessions explicitly.
	if _, _, err := svc.StartReview(context.Background(), agentproto.ReviewStartOptions{
		SessionID:  sess.ID,
		TargetKind: "uncommittedChanges",
	}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "codex") {
		t.Fatalf("expected StartReview to reject Antigravity session, got err=%v", err)
	}

	ts := &agyActiveTurnState{
		sessionID:      sess.ID,
		threadID:       "agy-thread-1",
		turnID:         "turn-1",
		projectRoot:    repoDir,
		startedAtMs:    1000,
		toolIdxByID:    make(map[string]int),
		editPatchCache: make(map[string]agyCachedEditDiff),
		doneCh:         make(chan struct{}),
	}
	mustAgyDriver(t, svc).agy.rt.mu.Lock()
	mustAgyDriver(t, svc).agy.rt.activeTurns = map[string]*agyActiveTurnState{"agy-thread-1": ts}
	mustAgyDriver(t, svc).agy.rt.mu.Unlock()

	// 1. Plan update -> turn_plan_updated with Source: "checklist".
	mustAgyDriver(t, svc).handleAntigravitySessionUpdate(agySessionNotification{
		SessionID: "agy-thread-1",
		Update: json.RawMessage(`{
			"sessionUpdate": "plan",
			"entries": [
				{"content": "Inspect runtime", "status": "completed"},
				{"content": "Patch UI", "status": "in_progress"}
			]
		}`),
	})

	// 2. Live subagent tool call -> subagent_updated with Kind: "subagent".
	mustAgyDriver(t, svc).handleAntigravityToolUpdate(ts, json.RawMessage(`{
		"sessionUpdate": "tool_call",
		"toolCallId": "call-sub-1",
		"title": "Running invoke_subagent",
		"status": "in_progress",
		"rawInput": {"Subagents": [{"Role": "Code Reviewer", "Prompt": "Audit diff"}]}
	}`))

	// 3. Compaction summary streaming chunks emit intermediate updates.
	mustAgyDriver(t, svc).handleAntigravityCompactionItem(ts, "cmp-1", "in_progress", "Part 1 ")
	mustAgyDriver(t, svc).handleAntigravityCompactionItem(ts, "cmp-1", "in_progress", "Part 2")

	// 4. list_files & web_search open_page mapping.
	listTitle := "Running list_dir"
	listKind := "read"
	listItem, _, _ := mergeAntigravityToolItemWithEditCache(agentproto.TurnItem{ID: "t-list", Kind: "command", Status: "running"}, agyRawToolUpdate{
		ToolCallID: "t-list",
		Title:      &listTitle,
		Kind:       &listKind,
		RawInput:   json.RawMessage(`{"DirectoryPath": "/tmp/demo"}`),
	}, repoDir, nil)
	if len(listItem.Actions) != 1 || listItem.Actions[0].Kind != "list_files" {
		t.Fatalf("expected list_files action, got %+v", listItem.Actions)
	}

	openTitle := "Running read_url_content"
	openKind := "fetch"
	openItem, _, _ := mergeAntigravityToolItemWithEditCache(agentproto.TurnItem{ID: "t-web", Kind: "command", Status: "running"}, agyRawToolUpdate{
		ToolCallID: "t-web",
		Title:      &openTitle,
		Kind:       &openKind,
		RawInput:   json.RawMessage(`{"Url": "https://example.com/docs"}`),
	}, repoDir, nil)
	if openItem.Kind != "web_search" || openItem.Source != "open_page" || openItem.Query != "https://example.com/docs" {
		t.Fatalf("expected web_search open_page item, got %+v", openItem)
	}

	sawPlan := false
	sawSubagent := false
	compactionStarts := 0
	for _, ev := range events {
		if ev.Type == "turn_plan_updated" && ev.Item != nil && ev.Item.Source == "checklist" && ev.Item.Status == "completed" {
			sawPlan = true
		}
		if ev.Type == "subagent_updated" && ev.Item != nil && ev.Item.Kind == "subagent" && len(ev.Item.Subagents) == 1 && ev.Item.Subagents[0].Role == "Code Reviewer" {
			sawSubagent = true
		}
		if ev.Type == "item_started" && ev.Item != nil && ev.Item.Kind == "compaction" {
			compactionStarts++
		}
	}
	if !sawPlan {
		t.Fatalf("expected turn_plan_updated checklist event, got %+v", events)
	}
	if !sawSubagent {
		t.Fatalf("expected live subagent_updated event, got %+v", events)
	}
	if compactionStarts < 2 {
		t.Fatalf("expected intermediate compaction chunk event (>=2), got %d", compactionStarts)
	}
}

func itoaSimple(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [16]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestAntigravityImagePathNewFileAndTranscriptParsing(t *testing.T) {
	if got := normalizeAntigravityLocalImagePath("file:///tmp/my%20shot.png"); got != "/tmp/my shot.png" {
		t.Fatalf("expected decoded file URL path, got %q", got)
	}
	if got := normalizeAntigravityLocalImagePath("file://localhost/tmp/a.png"); got != "/tmp/a.png" {
		t.Fatalf("expected decoded localhost file URL, got %q", got)
	}
	if got := normalizeAntigravityLocalImagePath("https://example.com/a.png"); got != "" {
		t.Fatalf("expected remote https image path to be rejected, got %q", got)
	}

	// write_to_file on non-existent target produces an "add" diff preview.
	dir := t.TempDir()
	newFile := filepath.Join(dir, "hello.go")
	editKind := "edit"
	editStatus := "in_progress"
	item, patch, _ := mergeAntigravityToolItemWithEditCache(
		agentproto.TurnItem{ID: "call-new", Kind: "command", Status: "running"},
		agyRawToolUpdate{
			ToolCallID: "call-new",
			Kind:       &editKind,
			Status:     &editStatus,
			RawInput:   json.RawMessage(`{"TargetFile":"` + newFile + `","CodeContent":"package main\nfunc hi() {}\n"}`),
		},
		dir,
		nil,
	)
	if item.Kind != "file_change" || len(item.Changes) != 1 || item.Changes[0].Kind != "add" || item.Changes[0].Additions != 2 {
		t.Fatalf("expected add file_change for write_to_file, got %+v", item)
	}
	if !strings.Contains(patch, "+++ b/hello.go") {
		t.Fatalf("expected unified add patch, got %q", patch)
	}

	// Transcript JSONL with double-JSON-encoded string arguments, SYSTEM_MESSAGE, and error.
	trPath := filepath.Join(dir, "transcript.jsonl")
	trContent := strings.Join([]string{
		`{"step_index":0,"type":"SYSTEM_MESSAGE","content":"Launch wrapper prompt"}`,
		`{"step_index":1,"type":"USER_INPUT","content":"Audit README"}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","thinking":"Checking files","tool_calls":[{"name":"view_file","args":{"AbsolutePath":"\"/repo/README.md\""}},{"name":"list_dir","args":{"DirectoryPath":"\"/repo/docs\""}},{"name":"read_url_content","args":{"Url":"\"https://example.com/spec\""}}],"content":"Audit finished with 0 issues."}`,
	}, "\n") + "\n"
	if err := os.WriteFile(trPath, []byte(trContent), 0o600); err != nil {
		t.Fatal(err)
	}
	turns := parseAntigravityTranscriptJSONL(trPath, "conv-1")
	if len(turns) != 1 {
		t.Fatalf("expected 1 turn from transcript, got %d", len(turns))
	}
	var sawRead, sawList, sawOpenPage, sawAssistant bool
	for _, it := range turns[0].Items {
		if it.Kind == "command" && len(it.Actions) == 1 && it.Actions[0].Kind == "read" && it.Actions[0].Path == "/repo/README.md" {
			sawRead = true
		}
		if it.Kind == "command" && len(it.Actions) == 1 && it.Actions[0].Kind == "list_files" && it.Actions[0].Path == "/repo/docs" {
			sawList = true
		}
		if it.Kind == "web_search" && it.Source == "open_page" && it.Query == "https://example.com/spec" {
			sawOpenPage = true
		}
		if it.Kind == "assistant" && strings.Contains(it.Text, "Audit finished") {
			sawAssistant = true
		}
	}
	if !sawRead || !sawList || !sawOpenPage || !sawAssistant {
		t.Fatalf("unexpected transcript items: read=%v list=%v openPage=%v assistant=%v items=%+v", sawRead, sawList, sawOpenPage, sawAssistant, turns[0].Items)
	}
}

func TestAntigravityCQuotedPatchPathAndLargeNewFileDiff(t *testing.T) {
	// C-quoted git patch with empty e.Path / fallbackPath must decode octal UTF-8 filename and emit diff --git header.
	rawContent, err := json.Marshal([]map[string]any{{
		"type":    "diff",
		"oldText": "old\n",
		"newText": "new\n",
		"patch": map[string]any{
			"text": "diff --git \"a/\\344\\270\\255/f 1.go\" \"b/\\344\\270\\255/f 1.go\"\n--- \"a/\\344\\270\\255/f 1.go\"\n+++ \"b/\\344\\270\\255/f 1.go\"\n@@ -1 +1 @@\n-old\n+new\n",
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	changes, unified := extractAntigravityDiffContent(rawContent, "", "")
	if len(changes) != 1 || changes[0].Path != "中/f 1.go" {
		t.Fatalf("expected unquoted UTF-8 path, got %+v", changes)
	}
	if files, adds, dels := agentproto.ParseDiffLineStats(unified); files != 1 || adds != 1 || dels != 1 {
		t.Fatalf("ParseDiffLineStats = (%d, %d, %d), want (1, 1, 1); diff:\n%s", files, adds, dels, unified)
	}

	// New file diff > 8 KB (previously agyToolTextLimit) and < 64 KB must no longer be silently dropped.
	var bigLines strings.Builder
	for i := 0; i < 400; i++ {
		bigLines.WriteString("const paddedLineValue = 12345678901234567890\n")
	}
	rawInput, _ := json.Marshal(map[string]any{
		"TargetFile":  "/repo/big.go",
		"CodeContent": bigLines.String(),
	})
	diffBody, addCount, omitted, matched := buildAntigravityNewFileDiff("big.go", rawInput)
	if !matched || omitted || addCount != 400 || diffBody == "" {
		t.Fatalf("expected large new file diff retained: matched=%v omitted=%v add=%d diffLen=%d", matched, omitted, addCount, len(diffBody))
	}
}

func TestAntigravityUsageUpdateEmitsStepAndContextWindowFallback(t *testing.T) {
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	drv := NewDriver(Options{Service: svc})
	svc.RegisterDriver(drv)
	defer drv.Close()

	proj, _, err := svc.AddProject("agy-usage", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Usage",
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-2.5-pro",
	})
	if err != nil {
		t.Fatal(err)
	}

	ts := &agyActiveTurnState{
		sessionID: sess.ID,
		threadID:  "thr-agy-usage",
		turnID:    "turn-agy-usage",
	}
	drv.applyAntigravityUsageUpdate(ts, 1234, 0)

	u := svc.TokenUsageForSession(sess.ID)
	if u == nil || u.LastTurnTotalTokens != 1234 {
		t.Fatalf("expected LastTurnTotalTokens=1234, got %+v", u)
	}
	if u.ModelContextWindow == nil || *u.ModelContextWindow != 1_000_000 {
		t.Fatalf("expected gemini fallback ModelContextWindow=1000000, got %+v", u.ModelContextWindow)
	}
	if got := svc.ResolveSessionModelContextWindow(sess.ID); got != 1_000_000 {
		t.Fatalf("ResolveSessionModelContextWindow = %d, want 1000000", got)
	}
}
