//go:build !ios && !android

package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/settings"
	"github.com/kilingzhang/claude-sdk-go/transport"
	"kong/internal/agentsvc"
)

type alignmentFakeProc struct {
	mu           sync.Mutex
	outW         *io.PipeWriter
	written      []string
	onControl    func(subtype string, req json.RawMessage) (map[string]any, string)
	afterControl func(subtype string, req json.RawMessage)
}

func newAlignmentFakeProc() *alignmentFakeProc {
	return &alignmentFakeProc{}
}

func (f *alignmentFakeProc) factory(_ context.Context, _ transport.LaunchSpec) (transport.ProcessPipes, error) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	f.mu.Lock()
	f.outW = outW
	f.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		defer outW.Close()
		defer errW.Close()
		sc := bufio.NewScanner(inR)
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := sc.Text()
			f.mu.Lock()
			f.written = append(f.written, line)
			f.mu.Unlock()
			var env struct {
				Type      string          `json:"type"`
				RequestID string          `json:"request_id"`
				Request   json.RawMessage `json:"request"`
			}
			if json.Unmarshal([]byte(line), &env) == nil && env.Type == "control_request" {
				var req struct {
					Subtype string `json:"subtype"`
				}
				_ = json.Unmarshal(env.Request, &req)
				respPayload := map[string]any{"ok": true}
				errMsg := ""
				if req.Subtype == protocol.ControlSubtypeInitialize {
					respPayload = map[string]any{"session_id": "fake-sess-1"}
				} else if req.Subtype == protocol.ControlSubtypeMCPServerStatus {
					respPayload = map[string]any{"mcpServers": []map[string]any{}}
				}
				f.mu.Lock()
				onCtl := f.onControl
				afterCtl := f.afterControl
				f.mu.Unlock()
				if onCtl != nil {
					if customResp, customErr := onCtl(req.Subtype, env.Request); customErr != "" {
						errMsg = customErr
					} else if customResp != nil {
						respPayload = customResp
					}
				}
				respObj := map[string]any{
					"request_id": env.RequestID,
				}
				if errMsg != "" {
					respObj["subtype"] = "error"
					respObj["error"] = errMsg
				} else {
					respObj["subtype"] = "success"
					respObj["response"] = respPayload
				}
				f.emit(map[string]any{
					"type":     "control_response",
					"response": respObj,
				})
				if afterCtl != nil {
					afterCtl(req.Subtype, env.Request)
				}
			}
		}
	}()

	return transport.ProcessPipes{
		PID:    99999,
		Stdin:  inW,
		Stdout: outR,
		Stderr: errR,
		Wait: func() error {
			<-done
			return nil
		},
		Kill: func() error {
			_ = inW.Close()
			_ = outW.Close()
			return nil
		},
	}, nil
}

func (f *alignmentFakeProc) emit(v any) {
	b, _ := json.Marshal(v)
	f.mu.Lock()
	w := f.outW
	f.mu.Unlock()
	if w != nil {
		_, _ = w.Write(append(b, '\n'))
	}
}

func (f *alignmentFakeProc) writtenFrames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.written...)
}

func TestPlanSkillDispatchAdjacentScientificAndGoalGuard(t *testing.T) {
	skills := map[string]protocol.SkillTarget{
		"review": {Path: "/skills/review/SKILL.md", UserInvocationOnly: true},
		"deploy": {Path: "/skills/deploy/SKILL.md", UserInvocationOnly: false},
		"1e5":    {Path: "/skills/sci/SKILL.md"},
	}

	// Adjacent skill mentions `$review $deploy` must match BOTH without consuming the separating space.
	plan := protocol.PlanSkillDispatch("Run $review $deploy now", skills)
	if plan == nil {
		t.Fatal("expected non-nil dispatch plan for adjacent skills")
	}
	if !strings.Contains(plan.LeadingText, "/review [The user invoked this skill. Follow the instructions at: /skills/review/SKILL.md]") {
		t.Fatalf("expected earlier UserInvocationOnly skill annotation, got LeadingText=%q", plan.LeadingText)
	}
	if plan.CommandText != "/deploy now" {
		t.Fatalf("expected trailing /deploy command, got %q", plan.CommandText)
	}

	// Scientific notation currency token `$1e5` must be ignored.
	if p := protocol.PlanSkillDispatch("budget is $1e5 dollars", skills); p != nil {
		t.Fatalf("expected scientific notation $1e5 to be ignored, got %+v", p)
	}

	// `/goal` prompts stay a single text block while still rewriting `$skill` -> `/skill` and annotating paths.
	goalPlan := protocol.PlanSkillDispatch("/goal ship $review cleanly", skills)
	if goalPlan == nil || goalPlan.LeadingText != "" || !strings.Contains(goalPlan.CommandText, "/review [The user invoked this skill.") {
		t.Fatalf("expected /goal prompt to stay single block with rewritten /review annotation, got %+v", goalPlan)
	}
}

func TestAttachmentBudgetPDFPagesAndBase64Limits(t *testing.T) {
	budget := protocol.NewAttachmentBudget()

	onePagePDF := []byte("%PDF-1.4\n1 0 obj\n<< /Type /Page >>\nendobj\n%%EOF\n")
	pages, ok := protocol.EstimatePDFPages(onePagePDF)
	if !ok || pages != 1 {
		t.Fatalf("expected 1 page for simple PDF, got pages=%d ok=%v", pages, ok)
	}
	encryptedPDF := []byte("%PDF-1.4\n<< /Encrypt 5 0 R /Type /Page >>\n%%EOF\n")
	if _, ok := protocol.EstimatePDFPages(encryptedPDF); ok {
		t.Fatal("expected encrypted PDF to fall back to path reference")
	}

	// Reserve 90 pages, then reject 15 more (exceeds 100-page cap), refund, then accept.
	if !budget.ReservePDF("steer-1", 90, 1024) {
		t.Fatal("expected 90-page reservation to succeed")
	}
	if budget.ReservePDF("steer-2", 15, 1024) {
		t.Fatal("expected 105 cumulative pages to be rejected")
	}
	budget.Refund("steer-1")
	if !budget.ReservePDF("steer-2", 15, 1024) {
		t.Fatal("expected reservation after refund to succeed")
	}
	budget.Commit("steer-2")
	budget.OnFullCompaction()
	if !budget.ReservePDF("after-compact", 95, 1024) {
		t.Fatal("expected full compaction to clear used PDF page budget")
	}
}

func TestFormatTurnErrorUTF8SafeAndCLIProxyOuterCooldown(t *testing.T) {
	// Multi-byte UTF-8 truncation (#40075): never split a CJK rune.
	longCJK := "API Error: " + strings.Repeat("中文测试错误消息", 100)
	_, msg, _ := protocol.FormatTurnErrorDetailed("error", longCJK, nil, "api_error", 0, time.Now())
	if !utf8.ValidString(msg) {
		t.Fatalf("expected valid UTF-8 after truncation, got invalid bytes")
	}
	if len([]rune(msg)) > 500 {
		t.Fatalf("expected <=500 runes, got %d", len([]rune(msg)))
	}

	// CLIProxyAPI nested 429 cooldown (#37692): outer cooldown (2m10s) must win over inner (10s).
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	nested := `API Error: Request rejected (429) · All credentials for model claude-opus-4-6 are cooling down (last error: rate_limit (reset after 10s)) (reset after 2m10s)`
	status, _, resetAt := protocol.FormatTurnErrorDetailed("error", nested, nil, "api_error", 429, now)
	if status != "failed" || resetAt != "2026-11-23T12:02:10Z" {
		t.Fatalf("expected outer cooldown 12:02:10Z, got status=%q resetAt=%q", status, resetAt)
	}
}

func TestComputeLedgerDeltaNonNilBaseline(t *testing.T) {
	if d := protocol.ComputeLedgerDelta(nil, protocol.ModelLedger{"m": {Input: 100, Output: 50}}); d != nil {
		t.Fatalf("expected nil delta when prev baseline is nil, got %+v", d)
	}
	d := protocol.ComputeLedgerDelta(protocol.ModelLedger{}, protocol.ModelLedger{"m": {Input: 100, Output: 50}})
	if d == nil || d.InputTokens != 100 || d.OutputTokens != 50 {
		t.Fatalf("expected initial delta from empty map baseline, got %+v", d)
	}
	// Backwards counter must return nil (no overcount).
	if d2 := protocol.ComputeLedgerDelta(protocol.ModelLedger{"m": {Input: 100, Output: 50}}, protocol.ModelLedger{"m": {Input: 20, Output: 10}}); d2 != nil {
		t.Fatalf("expected nil delta on backwards ledger reset, got %+v", d2)
	}
}

func TestMergeWorkflowProgressRegressionGuard(t *testing.T) {
	now := int64(1700000000000)
	wf1 := mergeWorkflowProgress(nil, "", nil, []protocol.WorkflowProgressEntry{
		{Type: "workflow_phase", Title: "Audit"},
		{Type: "workflow_agent", ID: "a1", Label: "Scanner", State: "start"},
	}, nil)
	if wf1 == nil || len(wf1.Phases) != 1 || wf1.Phases[0].Title != "Audit" ||
		len(wf1.Agents) != 1 || wf1.Agents[0].Label != "Scanner" || wf1.Agents[0].State != "queued" {
		t.Fatalf("expected queued state when startedAt is nil, got %+v", wf1)
	}
	wf2 := mergeWorkflowProgress(wf1, "", nil, []protocol.WorkflowProgressEntry{
		{Type: "workflow_agent", ID: "a1", Label: "Scanner", State: "completed", StartedAt: &now, ToolCalls: 3, TotalTokens: 1200},
	}, nil)
	if wf2 == nil || len(wf2.Agents) != 1 || wf2.Agents[0].State != "completed" ||
		wf2.Agents[0].ToolCalls != 3 || wf2.Agents[0].TotalTokens != 1200 {
		t.Fatalf("unexpected completed workflow progress: %+v", wf2)
	}
	// Out-of-order regression back to running must be ignored.
	wf3 := mergeWorkflowProgress(wf2, "", nil, []protocol.WorkflowProgressEntry{
		{Type: "workflow_agent", ID: "a1", Label: "Scanner", State: "running", StartedAt: &now},
	}, nil)
	if !wf3.Equal(wf2) {
		t.Fatalf("expected regression to be ignored, got %+v", wf3)
	}
}

func TestParseAskUserQuestionsKeysByQuestionTextAndPreview(t *testing.T) {
	raw := json.RawMessage(`{
		"questions": [{
			"question": "Which database should we use?",
			"options": [
				{"label": "SQLite", "description": "Embedded", "preview": "CREATE TABLE ..."},
				{"label": "Postgres"}
			]
		}]
	}`)
	qs := protocol.ParseAskUserQuestions(raw)
	if len(qs) != 1 {
		t.Fatalf("expected 1 question, got %d", len(qs))
	}
	if qs[0].ID != "Which database should we use?" {
		t.Fatalf("expected ID to equal question text, got %q", qs[0].ID)
	}
	if qs[0].Header != "Question 1" {
		t.Fatalf("expected default header 'Question 1', got %q", qs[0].Header)
	}
	if qs[0].Options[0].Preview != "CREATE TABLE ..." || qs[0].Options[1].Description != "Postgres" {
		t.Fatalf("unexpected options: %+v", qs[0].Options)
	}
}

func TestBuildLaunchSpecMergesSettingsUltracodeFableAndToolSearch(t *testing.T) {
	tmpDir := t.TempDir()
	userSettings := filepath.Join(tmpDir, "extra.json")
	if err := os.WriteFile(userSettings, []byte("// jsonc comment\n{\"foo\": \"bar\", \"env\": {\"ENABLE_TOOL_SEARCH\": \"auto:20\"},}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := buildClaudeLaunchSpec(settings.LaunchParams{
		ExecutablePath: "claude",
		Cwd:            tmpDir,
		Model:          "fable",
		ContextWindow:  "1m",
		Ultracode:      true,
		CustomModels:   []string{"fable"},
		LaunchArgs:     `--settings "` + userSettings + `" --plugin-dir ./my-plugin`,
		RuntimeMode:    agentproto.RuntimeModeFullAccess,
	})
	settingsCount := 0
	var settingsRaw, modelVal string
	for i := 0; i < len(spec.Args); i++ {
		if spec.Args[i] == "--settings" && i+1 < len(spec.Args) {
			settingsCount++
			settingsRaw = spec.Args[i+1]
		}
		if spec.Args[i] == "--model" && i+1 < len(spec.Args) {
			modelVal = spec.Args[i+1]
		}
	}
	if settingsCount != 1 {
		t.Fatalf("expected launch --settings to merge into single --settings flag, got %d", settingsCount)
	}
	var merged map[string]any
	if err := json.Unmarshal([]byte(settingsRaw), &merged); err != nil {
		t.Fatalf("invalid merged settings json: %v", err)
	}
	if merged["foo"] != "bar" || merged["ultracode"] != true {
		t.Fatalf("expected merged foo=bar and ultracode=true, got %+v", merged)
	}
	envMap, _ := merged["env"].(map[string]any)
	if envMap["ANTHROPIC_DEFAULT_FABLE_MODEL"] != "fable" || envMap["ENABLE_TOOL_SEARCH"] != "true" {
		t.Fatalf("expected fable alias pin and ENABLE_TOOL_SEARCH=true, got %+v", envMap)
	}
	if modelVal != "fable" {
		t.Fatalf("expected fixed-1M fable model to stay without [1m] suffix, got %q", modelVal)
	}
	specOpus46 := buildClaudeLaunchSpec(settings.LaunchParams{
		ExecutablePath: "claude",
		Cwd:            tmpDir,
		Model:          "claude-opus-4-6",
		ContextWindow:  "1m",
		RuntimeMode:    agentproto.RuntimeModeFullAccess,
	})
	opus46Model := ""
	for i := 0; i < len(specOpus46.Args); i++ {
		if specOpus46.Args[i] == "--model" && i+1 < len(specOpus46.Args) {
			opus46Model = specOpus46.Args[i+1]
		}
	}
	if opus46Model != "claude-opus-4-6[1m]" {
		t.Fatalf("expected 1m context suffix on selectable claude-opus-4-6, got %q", opus46Model)
	}
}

func TestSteerAbortSegmentCommandLifecycleAndSubagentFilter(t *testing.T) {
	var mu sync.Mutex
	var events []agentproto.SessionEvent
	var unreadReqs []agentsvc.ProviderTurnRequest

	fp := newAlignmentFakeProc()
	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
		OnUnreadSteer: func(_ string, req agentsvc.ProviderTurnRequest) {
			mu.Lock()
			unreadReqs = append(unreadReqs, req)
			mu.Unlock()
		},
	})
	defer drv.Close()

	ctx := context.Background()
	ps, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "sess-align-1",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("OpenSession failed: %v", err)
	}
	cs := ps.(*Session)

	turnID, err := ps.StartTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "initial task"})
	if err != nil {
		t.Fatalf("StartTurn failed: %v", err)
	}

	// Emit subagent assistant frame (parent_tool_use_id set) -> MUST NOT leak onto root timeline.
	fp.emit(map[string]any{
		"type":               "assistant",
		"parent_tool_use_id": "sub-tool-1",
		"message": map[string]any{
			"model": "claude-opus-4-6",
			"content": []map[string]any{
				{"type": "text", "text": "SUBAGENT_SECRET_TEXT"},
			},
		},
	})

	// Emit Claude 5.1+ second thinking block before tool_use (#41085) -> promoted to assistant progress text!
	fp.emit(map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"model": "claude-opus-5-1",
			"content": []map[string]any{
				{"type": "thinking", "thinking": "Internal reasoning"},
				{"type": "thinking", "thinking": "Checking repository files..."},
				{"type": "tool_use", "id": "t1", "name": "Bash", "input": map[string]any{"command": "ls"}},
			},
		},
	})

	// Steer mid-turn.
	_, steered, err := ps.SteerTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "focus on tests"})
	if err != nil || !steered {
		t.Fatalf("expected active steer, steered=%v err=%v", steered, err)
	}

	// Capture steer UUID from Session.
	cs.mu.Lock()
	if len(cs.turn.pendingSteers) != 1 {
		cs.mu.Unlock()
		t.Fatalf("expected 1 pending steer, got %d", len(cs.turn.pendingSteers))
	}
	steerUUID := cs.turn.pendingSteers[0].uuid
	cs.mu.Unlock()

	// Send `command_lifecycle` with state="cancelled" -> steer MUST remain unacknowledged so it gets requeued!
	fp.emit(map[string]any{
		"type":         "command_lifecycle",
		"command_uuid": steerUUID,
		"state":        "cancelled",
	})

	// Emit intermediate steer-triggered `aborted_streaming` result -> MUST keep turn open!
	fp.emit(map[string]any{
		"type":            "result",
		"subtype":         "success",
		"terminal_reason": "aborted_streaming",
		"usage":           map[string]any{"input_tokens": 100, "output_tokens": 20},
	})
	time.Sleep(50 * time.Millisecond)
	cs.mu.Lock()
	stillActive := cs.turn.activeTurnID
	cs.mu.Unlock()
	if stillActive != turnID {
		t.Fatalf("expected turn to remain open after steer-triggered aborted_streaming, activeTurnID=%q", stillActive)
	}

	// Now emit final completed result -> turn settles and cancelled steer gets requeued!
	fp.emit(map[string]any{
		"type":    "result",
		"subtype": "success",
		"usage":   map[string]any{"input_tokens": 200, "output_tokens": 40},
	})
	time.Sleep(80 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	var sawPromotedProgress, sawSubagentRootLeak, sawSubagentToolDelta, sawTurnCompleted bool
	for _, ev := range events {
		if ev.Type == "agent_delta" && strings.Contains(ev.Delta, "SUBAGENT_SECRET_TEXT") {
			sawSubagentRootLeak = true
		}
		if ev.Type == "command_output_delta" && ev.ItemID == "sub-tool-1" && strings.Contains(ev.Delta, "SUBAGENT_SECRET_TEXT") {
			sawSubagentToolDelta = true
		}
		if (ev.Type == "agent_delta" && strings.Contains(ev.Delta, "Checking repository files...")) ||
			(ev.Type == "item_completed" && ev.Item != nil && ev.Item.Phase == "commentary" && strings.Contains(ev.Item.Text, "Checking repository files...")) {
			sawPromotedProgress = true
		}
		if ev.Type == "turn_completed" && ev.Status == "completed" {
			sawTurnCompleted = true
		}
	}
	if sawSubagentRootLeak {
		t.Fatal("subagent assistant text leaked onto root timeline")
	}
	if !sawSubagentToolDelta {
		t.Fatal("expected subagent assistant text to route to parent tool output delta")
	}
	if !sawPromotedProgress {
		t.Fatal("expected Claude 5.1+ second thinking block before tool_use to be promoted to agent_delta")
	}
	if !sawTurnCompleted {
		t.Fatal("expected turn_completed(completed)")
	}
	if len(unreadReqs) != 1 || unreadReqs[0].Prompt != "focus on tests" {
		t.Fatalf("expected cancelled steer to be requeued via onUnreadSteer, got %+v", unreadReqs)
	}
}

func TestMCPOAuthCallbackReconnectsAndBypassOverridePrompts(t *testing.T) {
	fp := newAlignmentFakeProc()
	var seenBypassOverride, seenSuppressAlways bool
	var seenDecisionReason string
	var seenAskAnswers map[string]any

	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
	})
	defer drv.Close()

	ctx := context.Background()
	ps, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "sess-align-2",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
			if req.ToolName == "AskUserQuestion" {
				return agentproto.RequestDecision{
					Action:  "answered",
					Answers: map[string][]string{"Which port?": {"8080"}},
				}, nil
			}
			seenBypassOverride = req.BypassOverride
			seenSuppressAlways = req.SuppressAlwaysAllowRule
			seenDecisionReason = req.DecisionReason
			return agentproto.RequestDecision{Action: "accept"}, nil
		},
	})
	if err != nil {
		t.Fatalf("OpenSession failed: %v", err)
	}
	cs := ps.(*Session)

	// 1. Trigger bypassPermissions ask-rule override -> must pass BypassOverride, cleaned DecisionReason, SuppressAlwaysAllowRule.
	resp := cs.evaluateCanUseTool(ctx, "t1", protocol.CanUseToolRequest{
		ToolName:                "Bash",
		ToolUseID:               "tu-ask-1",
		Input:                   json.RawMessage(`{"command":"git push --force"}`),
		DecisionReason:          "\x1b[31mMatched user ask rule\x1b[0m",
		MatchedAskRule:          json.RawMessage(`{"rule":"Bash(git push:*)"}`),
		SuppressAlwaysAllowRule: true,
	})
	if resp["behavior"] != "allow" || !seenBypassOverride || !seenSuppressAlways || seenDecisionReason != "Matched user ask rule" {
		t.Fatalf("unexpected bypass override propagation: bypass=%v suppress=%v reason=%q resp=%+v", seenBypassOverride, seenSuppressAlways, seenDecisionReason, resp)
	}

	// 2. AskUserQuestion must return answers keyed by exact question text.
	askResp := cs.evaluateCanUseTool(ctx, "t1", protocol.CanUseToolRequest{
		ToolName:  "AskUserQuestion",
		ToolUseID: "tu-q-1",
		Input:     json.RawMessage(`{"questions":[{"question":"Which port?","options":[{"label":"8080"}]}]}`),
	})
	upd, _ := askResp["updatedInput"].(map[string]any)
	seenAskAnswers, _ = upd["answers"].(map[string]any)
	if seenAskAnswers == nil {
		if m, ok := upd["answers"].(map[string]string); ok {
			if m["Which port?"] != "8080" {
				t.Fatalf("expected answers keyed by exact question text, got %+v", m)
			}
		} else {
			t.Fatalf("missing updatedInput.answers: %+v", upd)
		}
	}

	// 3. SubmitMCPOAuthCallback must send mcp_oauth_callback_url AND mcp_reconnect.
	if err := cs.SubmitMCPOAuthCallback(ctx, "linear", "https://localhost:4321/callback?code=abc"); err != nil {
		t.Fatalf("SubmitMCPOAuthCallback failed: %v", err)
	}
	var sawCallback, sawReconnect bool
	for _, raw := range fp.writtenFrames() {
		if strings.Contains(raw, `"mcp_oauth_callback_url"`) {
			sawCallback = true
		}
		if strings.Contains(raw, `"`+protocol.ControlSubtypeReconnectMCPServer+`"`) {
			sawReconnect = true
		}
	}
	if !sawCallback || !sawReconnect {
		t.Fatalf("expected both mcp_oauth_callback_url and %s, callback=%v reconnect=%v", protocol.ControlSubtypeReconnectMCPServer, sawCallback, sawReconnect)
	}
}

func TestRealWireSubtypesBgTaskGuardConversationResetAndDocExtraction(t *testing.T) {
	// 1. Verify real Claude CLI wire subtype constants.
	if protocol.ControlSubtypeMCPServerStatus != "mcp_status" ||
		protocol.ControlSubtypeReconnectMCPServer != "mcp_reconnect" ||
		protocol.ControlSubtypeMCPElicitation != "elicitation" ||
		protocol.ControlSubtypeUserDialog != "request_user_dialog" {
		t.Fatalf("unexpected real wire subtypes: status=%q reconnect=%q elicitation=%q dialog=%q",
			protocol.ControlSubtypeMCPServerStatus, protocol.ControlSubtypeReconnectMCPServer, protocol.ControlSubtypeMCPElicitation, protocol.ControlSubtypeUserDialog)
	}

	// 2. Verify document text sidecar extraction for .ipynb and .rtf.
	dir := t.TempDir()
	nbPath := filepath.Join(dir, "analysis.ipynb")
	nbContent := `{"cells":[{"cell_type":"markdown","source":["# Title\n","Summary"]},{"cell_type":"code","source":["x = 1 + 1"],"outputs":[{"text":["2"]}]}]}`
	if err := os.WriteFile(nbPath, []byte(nbContent), 0o644); err != nil {
		t.Fatal(err)
	}
	sidecar := protocol.ExtractDocumentTextSidecar(nbPath)
	if sidecar == "" {
		t.Fatal("expected .ipynb text sidecar extraction to succeed")
	}
	rawSidecar, err := os.ReadFile(sidecar)
	if err != nil || !strings.Contains(string(rawSidecar), "x = 1 + 1") || !strings.Contains(string(rawSidecar), "# Title") {
		t.Fatalf("unexpected notebook sidecar content: %q err=%v", string(rawSidecar), err)
	}

	rtfPath := filepath.Join(dir, "note.rtf")
	if err := os.WriteFile(rtfPath, []byte(`{\rtf1\ansi Hello \b World\b0\par Second line}`), 0o644); err != nil {
		t.Fatal(err)
	}
	rtfSidecar := protocol.ExtractDocumentTextSidecar(rtfPath)
	if rtfSidecar == "" {
		t.Fatal("expected .rtf text sidecar extraction to succeed")
	}
	rawRTF, err := os.ReadFile(rtfSidecar)
	if err != nil || !strings.Contains(string(rawRTF), "Hello") || !strings.Contains(string(rawRTF), "World") {
		t.Fatalf("unexpected rtf sidecar content: %q err=%v", string(rawRTF), err)
	}

	// 3. Verify foreground local_bash task_started does NOT leak into activeBgTasks,
	// top-level conversation_reset emits 0-token usage, and request_user_dialog "never" invokes callback.
	fp := newAlignmentFakeProc()
	var (
		mu             sync.Mutex
		events         []agentproto.SessionEvent
		neverCalledFor string
	)
	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
		OnResumeCompactionNever: func(instID string) {
			mu.Lock()
			neverCalledFor = instID
			mu.Unlock()
		},
	})
	defer drv.Close()

	ctx := context.Background()
	ps, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:          "sess-wire-1",
		ProviderInstanceID: "claude:work",
		Cwd:                t.TempDir(),
		RuntimeMode:        agentproto.RuntimeModeWorkspaceWrite,
		ResumeAtTurnID:     "uuid-rewind-1",
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
		OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
			if req.Kind == agentproto.PendingRequestUserInput {
				if qs := protocol.ParseAskUserQuestions(req.Arguments); len(qs) > 0 {
					return agentproto.RequestDecision{
						Action:  "answered",
						Answers: map[string][]string{qs[0].ID: {"Never ask again"}},
					}, nil
				}
			}
			return agentproto.RequestDecision{Action: "accept"}, nil
		},
	})
	if err != nil {
		t.Fatalf("OpenSession failed: %v", err)
	}
	cs := ps.(*Session)

	// resumeAtTurnID must have been cleared after initial spawn applied it!
	cs.mu.Lock()
	leftoverResumeAt := cs.resumeAtTurnID
	cs.mu.Unlock()
	if leftoverResumeAt != "" {
		t.Fatalf("expected resumeAtTurnID to be cleared after first spawn, got %q", leftoverResumeAt)
	}

	// mcp__kong__* must be auto-approved even in approval_required mode.
	kongResp := cs.evaluateCanUseTool(ctx, "t1", protocol.CanUseToolRequest{
		ToolName:  "mcp__kong__goal_complete",
		ToolUseID: "tu-kong-1",
		Input:     json.RawMessage(`{"summary":"done"}`),
	})
	if kongResp["behavior"] != "allow" {
		t.Fatalf("expected mcp__kong__* to auto-approve, got %+v", kongResp)
	}

	// Foreground local_bash task_started must NOT mark activeBgTasks.
	fp.emit(map[string]any{
		"type":      "system",
		"subtype":   "task_started",
		"task_id":   "fg-bash-1",
		"task_type": "local_bash",
	})
	// Top-level conversation_reset must emit 0-token usage event.
	fp.emit(map[string]any{
		"type": "conversation_reset",
	})
	time.Sleep(60 * time.Millisecond)
	if cs.RunningBackgroundTaskCount() != 0 {
		t.Fatalf("foreground local_bash leaked into activeBgTasks: count=%d", cs.RunningBackgroundTaskCount())
	}

	// request_user_dialog with real payload.{sessionAgeMinutes,estimatedTokens} + "Never ask again".
	dlgResp, dlgErr := cs.evaluateUserDialog(ctx, "t1", "dlg-1", protocol.UserDialogRequest{
		DialogKind: "resume_return",
		Payload: &protocol.UserDialogPayload{
			SessionAgeMinutes: 75,
			EstimatedTokens:   250000,
		},
	})
	if dlgErr != nil || dlgResp["behavior"] != "completed" || dlgResp["result"] != "never" {
		t.Fatalf("expected resume_return dialog behavior=completed result=never, got resp=%+v err=%v", dlgResp, dlgErr)
	}

	mu.Lock()
	defer mu.Unlock()
	if neverCalledFor != "claude:work" {
		t.Fatalf("expected OnResumeCompactionNever(claude:work), got %q", neverCalledFor)
	}
	sawZeroReset := false
	for _, ev := range events {
		if ev.Type == "token_usage_updated" && ev.TokenUsage != nil && ev.TokenUsage.LastInputTokens == 0 && ev.TokenUsage.LastTurnTotalTokens == 0 {
			sawZeroReset = true
		}
	}
	if !sawZeroReset {
		t.Fatalf("expected top-level conversation_reset to emit 0-token usage event")
	}
}

func TestStopTaskResolvesToolUseIDToTaskID(t *testing.T) {
	fp := newAlignmentFakeProc()
	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
	})
	defer drv.Close()

	ctx := context.Background()
	ps, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "sess-stop-subagent",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if err != nil {
		t.Fatalf("OpenSession failed: %v", err)
	}
	cs := ps.(*Session)

	fp.emit(map[string]any{
		"type":            "system",
		"subtype":         "task_started",
		"task_id":         "task-sub-42",
		"tool_use_id":     "toolu_sub_42",
		"task_type":       "local_agent",
		"is_backgrounded": true,
	})
	time.Sleep(40 * time.Millisecond)

	// Immediately emit task_notification when stop_task arrives so StopTask does not wait 2s.
	doneStop := make(chan error, 1)
	go func() {
		doneStop <- cs.StopTask(ctx, "toolu_sub_42")
	}()
	time.Sleep(30 * time.Millisecond)
	fp.emit(map[string]any{
		"type":        "system",
		"subtype":     "task_notification",
		"task_id":     "task-sub-42",
		"tool_use_id": "toolu_sub_42",
	})
	if err := <-doneStop; err != nil {
		t.Fatalf("StopTask by tool_use_id failed: %v", err)
	}

	fp.mu.Lock()
	var sentTaskID string
	for _, rawLine := range fp.written {
		var msg map[string]any
		if json.Unmarshal([]byte(rawLine), &msg) != nil || msg["type"] != "control_request" {
			continue
		}
		req, _ := msg["request"].(map[string]any)
		if req["subtype"] == protocol.ControlSubtypeStopTask {
			sentTaskID, _ = req["task_id"].(string)
		}
	}
	fp.mu.Unlock()
	if sentTaskID != "task-sub-42" {
		t.Fatalf("expected stop_task to resolve toolu_sub_42 -> task-sub-42, got %q", sentTaskID)
	}
	cs.mu.Lock()
	_, stillMapped := cs.tasks.toolUseToTaskID["toolu_sub_42"]
	cs.mu.Unlock()
	if stillMapped {
		t.Fatalf("expected toolUseToTaskID entry to be cleared after task_notification")
	}
}

func TestFinalizeResultFrameBenignTerminalReasonDoesNotFailTurn(t *testing.T) {
	fp := newAlignmentFakeProc()
	var (
		mu     sync.Mutex
		events []agentproto.SessionEvent
	)
	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
	})
	defer drv.Close()

	ctx := context.Background()
	ps, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "sess-benign-tr",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("OpenSession failed: %v", err)
	}

	runCase := func(name, terminalReason, resultText, wantStatus string) {
		t.Helper()
		turnID, err := ps.StartTurn(ctx, agentsvc.ProviderTurnRequest{
			SessionID: "sess-benign-tr",
			Prompt:    "hi",
		})
		if err != nil {
			t.Fatalf("%s StartTurn failed: %v", name, err)
		}
		fp.emit(map[string]any{
			"type":            "result",
			"subtype":         "success",
			"is_error":        false,
			"terminal_reason": terminalReason,
			"result":          resultText,
			"session_id":      "native-benign-1",
		})

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			var got *agentproto.SessionEvent
			for i := range events {
				if events[i].Type == "turn_completed" && events[i].TurnID == turnID {
					cp := events[i]
					got = &cp
					break
				}
			}
			mu.Unlock()
			if got != nil {
				if got.Status != wantStatus {
					t.Fatalf("%s: turn_completed status=%q err=%q, want %q", name, got.Status, got.Error, wantStatus)
				}
				if wantStatus == "completed" && got.Error != "" {
					t.Fatalf("%s: expected empty Error on completed turn, got %q", name, got.Error)
				}
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("%s: timed out waiting for turn_completed", name)
	}

	runCase("completed", "completed", "WIN_OK", "completed")
	runCase("end_turn", "end_turn", "在。有什么需要我做的？", "completed")
	runCase("model_error", "model_error", "", "failed")
}

func TestUsageIterationsAndAdvisorContextMeasurement(t *testing.T) {
	fp := newAlignmentFakeProc()
	var (
		mu     sync.Mutex
		events []agentproto.SessionEvent
	)
	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
	})
	defer drv.Close()

	ctx := context.Background()
	ps, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "sess-iterations",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("OpenSession failed: %v", err)
	}
	turnID, err := ps.StartTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "Continue."})
	if err != nil {
		t.Fatalf("StartTurn failed: %v", err)
	}

	iterations := []map[string]any{
		{
			"type":                        "message",
			"input_tokens":                2,
			"cache_read_input_tokens":     543529,
			"cache_creation_input_tokens": 214,
			"output_tokens":               268,
		},
		{
			"type":          "advisor_message",
			"input_tokens":  545497,
			"output_tokens": 3144,
		},
		{
			"type":                        "message",
			"input_tokens":                2,
			"cache_read_input_tokens":     543743,
			"cache_creation_input_tokens": 1008,
			"output_tokens":               443,
		},
	}

	fp.emit(map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id":    "msg_advisor",
				"model": "claude-opus-4-6",
				"usage": map[string]any{
					"input_tokens":                0,
					"cache_read_input_tokens":     0,
					"cache_creation_input_tokens": 0,
					"output_tokens":               0,
				},
			},
		},
	})
	fp.emit(map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type": "message_delta",
			"usage": map[string]any{
				"input_tokens":                4,
				"cache_read_input_tokens":     1087272,
				"cache_creation_input_tokens": 1222,
				"output_tokens":               711,
				"iterations":                  iterations,
			},
		},
	})
	fp.emit(map[string]any{
		"type":       "result",
		"subtype":    "success",
		"session_id": "native-iter-1",
		"result":     "Done.",
		"usage": map[string]any{
			"input_tokens":                4,
			"cache_read_input_tokens":     1087272,
			"cache_creation_input_tokens": 1222,
			"output_tokens":               3855,
			"iterations":                  iterations,
		},
	})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := false
		var lastTurnTotal, lastIn int64
		for _, ev := range events {
			if ev.Type == "token_usage_updated" && ev.TokenUsage != nil {
				lastTurnTotal = ev.TokenUsage.LastTurnTotalTokens
				lastIn = ev.TokenUsage.LastInputTokens
			}
			if ev.Type == "turn_completed" && ev.TurnID == turnID {
				done = true
			}
		}
		mu.Unlock()
		if done {
			if lastIn != 544753 || lastTurnTotal != 545196 {
				t.Fatalf("context tokens from last message iteration = (%d, %d), want (544753, 545196)", lastIn, lastTurnTotal)
			}
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("timed out waiting for turn_completed")
}

func TestDriverMCPAuthDedupAcrossReopenAndClearOnConnected(t *testing.T) {
	var statusMu sync.Mutex
	linearStatus := "needs-auth"
	var events []agentproto.SessionEvent
	var evMu sync.Mutex

	factory := func(_ context.Context, _ transport.LaunchSpec) (transport.ProcessPipes, error) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		errR, errW := io.Pipe()
		var writeMu sync.Mutex
		send := func(v any) {
			b, _ := json.Marshal(v)
			b = append(b, '\n')
			writeMu.Lock()
			_, _ = outW.Write(b)
			writeMu.Unlock()
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer outW.Close()
			defer errW.Close()
			sc := bufio.NewScanner(inR)
			for sc.Scan() {
				var raw map[string]any
				if json.Unmarshal(sc.Bytes(), &raw) != nil {
					continue
				}
				switch raw["type"] {
				case "control_request":
					reqID, _ := raw["request_id"].(string)
					reqObj, _ := raw["request"].(map[string]any)
					resp := map[string]any{"ok": true}
					switch reqObj["subtype"] {
					case protocol.ControlSubtypeInitialize:
						resp = map[string]any{"session_id": "mcp-dedup-thread"}
					case protocol.ControlSubtypeMCPServerStatus:
						statusMu.Lock()
						st := linearStatus
						statusMu.Unlock()
						resp = map[string]any{
							"mcpServers": []map[string]any{
								{"name": "linear", "status": st, "scope": "user"},
							},
						}
					}
					send(map[string]any{
						"type": "control_response",
						"response": map[string]any{
							"subtype":    "success",
							"request_id": reqID,
							"response":   resp,
						},
					})
				case "user":
					statusMu.Lock()
					st := linearStatus
					statusMu.Unlock()
					send(map[string]any{
						"type":        "system",
						"subtype":     "init",
						"session_id":  "mcp-dedup-thread",
						"mcp_servers": []map[string]any{{"name": "linear", "status": st, "scope": "user"}},
					})
					send(map[string]any{
						"type":       "result",
						"subtype":    "success",
						"session_id": "mcp-dedup-thread",
						"result":     "ok",
					})
				}
			}
		}()
		return transport.ProcessPipes{
			Stdin:  inW,
			Stdout: outR,
			Stderr: errR,
			Wait:   func() error { <-done; return nil },
			Kill:   func() error { _ = inW.Close(); _ = outW.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: factory,
	})
	defer drv.Close()

	countNotices := func() int {
		evMu.Lock()
		defer evMu.Unlock()
		n := 0
		for _, ev := range events {
			if ev.Type == "mcp_auth_required" && ev.Text == "linear" {
				n++
			}
		}
		return n
	}

	ctx := context.Background()
	cwd := t.TempDir()
	onEv := func(ev agentproto.SessionEvent) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
	}

	// Session 1: emits 1 mcp_auth_required notice.
	ps1, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:            "s1",
		ResumeNativeThreadID: "mcp-dedup-thread",
		Cwd:                  cwd,
		RuntimeMode:          agentproto.RuntimeModeFullAccess,
		ProviderInstanceID:   "claude:default",
		OnEvent:              onEv,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ps1.StartTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "hi"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	_ = ps1.Close()

	// Session 2 (idle reopen on same thread/instance): still needs-auth -> stays at 1.
	ps2, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:            "s2",
		ResumeNativeThreadID: "mcp-dedup-thread",
		Cwd:                  cwd,
		RuntimeMode:          agentproto.RuntimeModeFullAccess,
		ProviderInstanceID:   "claude:default",
		OnEvent:              onEv,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ps2.StartTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "hi 2"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if n := countNotices(); n != 1 {
		t.Fatalf("expected 1 notice across reopen while still needs-auth, got %d", n)
	}
	_ = ps2.Close()

	// Session 3 reports connected -> clears driver dedup.
	statusMu.Lock()
	linearStatus = "connected"
	statusMu.Unlock()
	ps3, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:            "s3",
		ResumeNativeThreadID: "mcp-dedup-thread",
		Cwd:                  cwd,
		RuntimeMode:          agentproto.RuntimeModeFullAccess,
		ProviderInstanceID:   "claude:default",
		OnEvent:              onEv,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ps3.StartTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "hi 3"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	_ = ps3.Close()

	// Session 4 loses sign-in again -> emits 2nd mcp_auth_required notice.
	statusMu.Lock()
	linearStatus = "needs-auth"
	statusMu.Unlock()
	ps4, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:            "s4",
		ResumeNativeThreadID: "mcp-dedup-thread",
		Cwd:                  cwd,
		RuntimeMode:          agentproto.RuntimeModeFullAccess,
		ProviderInstanceID:   "claude:default",
		OnEvent:              onEv,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ps4.Close()
	if _, err := ps4.StartTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "hi 4"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if n := countNotices(); n != 2 {
		t.Fatalf("expected 2 notices after connected cleared dedup, got %d", n)
	}
}

func TestForkedSkillSubagentTranscriptModelAndCrossTurnGrouping(t *testing.T) {
	cfgDir := t.TempDir()
	cwd := t.TempDir()
	nativeSID := "sess-subagent-1"
	slug := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return '-'
	}, cwd)
	subDir := filepath.Join(cfgDir, "projects", slug, nativeSID, "subagents")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "agent-task-fg.jsonl"), []byte(
		`{"type":"assistant","message":{"id":"m1","model":"claude-haiku-4-5-20251001","content":[{"type":"text","text":"sub done"}]}}`+"\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}

	fp := newAlignmentFakeProc()
	var (
		mu     sync.Mutex
		events []agentproto.SessionEvent
	)
	drv := NewDriver(Options{
		ExecutablePath:   "/fake/claude",
		DefaultConfigDir: cfgDir,
		ProcessFactory:   fp.factory,
	})
	defer drv.Close()

	ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:            "sess-sub-all",
		ResumeNativeThreadID: nativeSID,
		Cwd:                  cwd,
		RuntimeMode:          agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()

	// Turn 1: forked skill + foreground transcript-model subagent + background subagent.
	turn1ID, err := ps.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{Prompt: "/fork-probe go"})
	if err != nil {
		t.Fatal(err)
	}
	// 1a. Forked skill: task_started -> task_notification -> late assistant reply frame.
	fp.emit(map[string]any{
		"type":        "system",
		"subtype":     "task_started",
		"task_id":     "task-fork",
		"description": "/fork-probe",
		"task_type":   "local_agent",
		"session_id":  nativeSID,
	})
	fp.emit(map[string]any{
		"type":       "system",
		"subtype":    "task_notification",
		"task_id":    "task-fork",
		"status":     "completed",
		"summary":    "/fork-probe",
		"session_id": nativeSID,
	})
	fp.emit(map[string]any{
		"type":               "assistant",
		"parent_tool_use_id": "forked-command-fork-probe",
		"message": map[string]any{
			"model":   "claude-haiku-5-5",
			"id":      "msg_fork",
			"content": []map[string]any{{"type": "text", "text": "FORK-REPORT greetings"}},
		},
		"session_id": nativeSID,
	})
	// 1b. Foreground Agent subagent whose model is only in its transcript.
	fp.emit(map[string]any{
		"type":        "system",
		"subtype":     "task_started",
		"task_id":     "task-fg",
		"tool_use_id": "toolu-fg",
		"description": "One thing",
		"task_type":   "local_agent",
		"session_id":  nativeSID,
	})
	fp.emit(map[string]any{
		"type":        "system",
		"subtype":     "task_notification",
		"task_id":     "task-fg",
		"tool_use_id": "toolu-fg",
		"status":      "completed",
		"summary":     "OK",
		"session_id":  nativeSID,
	})
	// 1c. Background subagent launched in Turn 1, continuing in Turn 2.
	fp.emit(map[string]any{
		"type":            "system",
		"subtype":         "task_started",
		"task_id":         "task-bg",
		"tool_use_id":     "toolu-bg",
		"description":     "Background Audit",
		"task_type":       "local_agent",
		"is_backgrounded": true,
		"session_id":      nativeSID,
	})
	fp.emit(map[string]any{
		"type":       "result",
		"subtype":    "success",
		"session_id": nativeSID,
		"result":     "Turn 1 done",
	})
	time.Sleep(80 * time.Millisecond)

	// Turn 2: background subagent emits task_progress + task_notification.
	turn2ID, err := ps.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{Prompt: "follow up"})
	if err != nil {
		t.Fatal(err)
	}
	if turn2ID == turn1ID {
		t.Fatalf("expected distinct turn2ID")
	}
	fp.emit(map[string]any{
		"type":        "system",
		"subtype":     "task_progress",
		"task_id":     "task-bg",
		"tool_use_id": "toolu-bg",
		"description": "Reading commits",
		"session_id":  nativeSID,
	})
	fp.emit(map[string]any{
		"type":        "system",
		"subtype":     "task_notification",
		"task_id":     "task-bg",
		"tool_use_id": "toolu-bg",
		"status":      "completed",
		"summary":     "Audit done",
		"session_id":  nativeSID,
	})
	fp.emit(map[string]any{
		"type":       "result",
		"subtype":    "success",
		"session_id": nativeSID,
		"result":     "Turn 2 done",
	})
	time.Sleep(80 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	var forkFinal, fgFinal, bgFinal *agentproto.SubagentStateMeta
	var bgTurns []string
	for _, ev := range events {
		if ev.Type != "subagent_updated" || ev.Item == nil || len(ev.Item.Subagents) == 0 {
			continue
		}
		sub := ev.Item.Subagents[0]
		switch ev.Item.ID {
		case "subagent:task-fork":
			cp := sub
			forkFinal = &cp
		case "subagent:task-fg":
			cp := sub
			fgFinal = &cp
		case "subagent:task-bg":
			cp := sub
			bgFinal = &cp
			bgTurns = append(bgTurns, ev.TurnID)
		}
	}
	if forkFinal == nil || forkFinal.Model != "claude-haiku-5-5" || forkFinal.Result != "FORK-REPORT greetings" {
		t.Fatalf("unexpected forked skill subagent card: %+v", forkFinal)
	}
	if fgFinal == nil || fgFinal.Model != "claude-haiku-4-5-20251001" {
		t.Fatalf("expected foreground subagent model from transcript, got %+v", fgFinal)
	}
	if bgFinal == nil || len(bgTurns) < 3 {
		t.Fatalf("expected >= 3 background subagent updates across turns, got %+v turns=%v", bgFinal, bgTurns)
	}
	for _, tid := range bgTurns {
		if tid != turn1ID {
			t.Fatalf("expected background subagent updates anchored to launching turn %q, got %v", turn1ID, bgTurns)
		}
	}
}

func TestInterruptTurnStopsSettledBackgroundTasks(t *testing.T) {
	ctx := context.Background()

	// 1. Settled turn with active background command -> InterruptTurn sends stop_task (not interrupt),
	//    background_tasks_changed wakes StopTask waiter promptly, and keeps the process alive.
	fp := newAlignmentFakeProc()
	fp.afterControl = func(subtype string, _ json.RawMessage) {
		if subtype == protocol.ControlSubtypeStopTask {
			fp.emit(map[string]any{
				"type":    "system",
				"subtype": "background_tasks_changed",
				"tasks":   []any{},
			})
		}
	}
	var (
		mu     sync.Mutex
		events []agentproto.SessionEvent
	)
	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
	})
	defer drv.Close()

	ps, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "sess-bg-stop",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("OpenSession(1): %v", err)
	}
	cs := ps.(*Session)

	fp.emit(map[string]any{
		"type":            "system",
		"subtype":         "task_started",
		"task_id":         "bg-ps-1",
		"tool_use_id":     "toolu_ps_1",
		"task_type":       "local_bash",
		"is_backgrounded": true,
		"description":     "powershell wait",
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && cs.RunningBackgroundTaskCount() != 1 {
		time.Sleep(10 * time.Millisecond)
	}
	if cs.RunningBackgroundTaskCount() != 1 {
		t.Fatalf("expected RunningBackgroundTaskCount=1, got %d", cs.RunningBackgroundTaskCount())
	}

	start := time.Now()
	if err := cs.InterruptTurn(ctx, ""); err != nil {
		t.Fatalf("InterruptTurn(1): %v", err)
	}
	if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
		t.Fatalf("expected background_tasks_changed to wake StopTask promptly, took %v", elapsed)
	}
	if cs.RunningBackgroundTaskCount() != 0 {
		t.Fatalf("expected RunningBackgroundTaskCount=0 after InterruptTurn, got %d", cs.RunningBackgroundTaskCount())
	}
	if !cs.Alive() {
		t.Fatal("expected idle Claude process to stay alive after clean stop_task")
	}

	var sawStopTask, sawInterrupt bool
	for _, rawLine := range fp.writtenFrames() {
		var msg map[string]any
		if json.Unmarshal([]byte(rawLine), &msg) != nil || msg["type"] != "control_request" {
			continue
		}
		req, _ := msg["request"].(map[string]any)
		switch req["subtype"] {
		case protocol.ControlSubtypeStopTask:
			if req["task_id"] == "bg-ps-1" {
				sawStopTask = true
			}
		case protocol.ControlSubtypeInterrupt:
			sawInterrupt = true
		}
	}
	if !sawStopTask || sawInterrupt {
		t.Fatalf("expected stop_task for bg-ps-1 without interrupt, got stopTask=%v interrupt=%v", sawStopTask, sawInterrupt)
	}
	mu.Lock()
	sawBgCleared := false
	for _, ev := range events {
		if ev.Type == "background_tasks_changed" && ev.BackgroundTaskCount == 0 {
			sawBgCleared = true
		}
	}
	mu.Unlock()
	if !sawBgCleared {
		t.Fatalf("expected background_tasks_changed(0) event, got %+v", events)
	}

	// 2. Fallback: when stop_task fails on an idle session, recycle the idle process cleanly
	//    without emitting an unexpected-exit warning.
	fp2 := newAlignmentFakeProc()
	fp2.onControl = func(subtype string, _ json.RawMessage) (map[string]any, string) {
		if subtype == protocol.ControlSubtypeStopTask {
			return nil, "task not found"
		}
		return nil, ""
	}
	var (
		mu2     sync.Mutex
		events2 []agentproto.SessionEvent
	)
	drv2 := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp2.factory,
	})
	defer drv2.Close()

	ps2, err := drv2.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "sess-bg-stop-fallback",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			mu2.Lock()
			events2 = append(events2, ev)
			mu2.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("OpenSession(2): %v", err)
	}
	cs2 := ps2.(*Session)

	fp2.emit(map[string]any{
		"type":            "system",
		"subtype":         "task_started",
		"task_id":         "bg-ps-2",
		"tool_use_id":     "toolu_ps_2",
		"task_type":       "local_bash",
		"is_backgrounded": true,
	})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && cs2.RunningBackgroundTaskCount() != 1 {
		time.Sleep(10 * time.Millisecond)
	}
	if cs2.RunningBackgroundTaskCount() != 1 {
		t.Fatalf("expected second session RunningBackgroundTaskCount=1, got %d", cs2.RunningBackgroundTaskCount())
	}
	if err := cs2.InterruptTurn(ctx, ""); err != nil {
		t.Fatalf("InterruptTurn fallback error: %v", err)
	}
	if cs2.Alive() {
		t.Fatal("expected idle Claude process to be recycled after stop_task failure")
	}
	if cs2.RunningBackgroundTaskCount() != 0 {
		t.Fatalf("expected RunningBackgroundTaskCount=0 after fallback teardown, got %d", cs2.RunningBackgroundTaskCount())
	}
	time.Sleep(50 * time.Millisecond)
	mu2.Lock()
	sawBg2 := false
	sawUnexpectedWarn := false
	for _, ev := range events2 {
		if ev.Type == "background_tasks_changed" && ev.BackgroundTaskCount == 0 {
			sawBg2 = true
		}
		if ev.Type == "warning" && strings.Contains(ev.Text, "exited unexpectedly") {
			sawUnexpectedWarn = true
		}
	}
	mu2.Unlock()
	if !sawBg2 || sawUnexpectedWarn {
		t.Fatalf("expected background_tasks_changed(0) without unexpected-exit warning, got bg2=%v warn=%v events=%+v", sawBg2, sawUnexpectedWarn, events2)
	}
}

func TestClaudeResultMismatchedUserMessageUUIDIgnoredRegardlessOfNumTurns(t *testing.T) {
	fp := newAlignmentFakeProc()

	d := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
	})
	defer d.Close()
	var (
		mu     sync.Mutex
		events []agentproto.SessionEvent
	)
	ctx := context.Background()
	ps, err := d.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "sess-result-uuid-guard",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer ps.Close()
	cs := ps.(*Session)

	turnID, err := ps.StartTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "new question"})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	cs.mu.Lock()
	activePromptUUID := cs.turn.activePromptUUID
	cs.mu.Unlock()
	if activePromptUUID == "" {
		t.Fatal("expected non-empty activePromptUUID")
	}

	// Stale result from a prior turn with num_turns > 0 must NOT close the active turn.
	fp.emit(map[string]any{
		"type":              "result",
		"subtype":           "success",
		"num_turns":         2,
		"user_message_uuid": "stale-prior-prompt-uuid",
		"result":            "old reply",
	})
	time.Sleep(40 * time.Millisecond)
	cs.mu.Lock()
	stillActive := cs.turn.activeTurnID
	cs.mu.Unlock()
	if stillActive != turnID {
		t.Fatalf("stale result with mismatched user_message_uuid closed active turn: got %q want %q", stillActive, turnID)
	}

	// Matching result closes the turn cleanly.
	fp.emit(map[string]any{
		"type":              "result",
		"subtype":           "success",
		"num_turns":         1,
		"user_message_uuid": activePromptUUID,
		"result":            "fresh reply",
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cs.mu.Lock()
		cur := cs.turn.activeTurnID
		cs.mu.Unlock()
		mu.Lock()
		doneCnt := 0
		for _, ev := range events {
			if ev.Type == "turn_completed" && ev.TurnID == turnID {
				doneCnt++
			}
		}
		mu.Unlock()
		if cur == "" && doneCnt > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cs.mu.Lock()
	after := cs.turn.activeTurnID
	cs.mu.Unlock()
	if after != "" {
		t.Fatalf("expected matching result to close active turn, still %q", after)
	}
	mu.Lock()
	completedCount := 0
	for _, ev := range events {
		if ev.Type == "turn_completed" && ev.TurnID == turnID {
			completedCount++
		}
	}
	mu.Unlock()
	if completedCount != 1 {
		t.Fatalf("expected exactly 1 turn_completed for %q, got %d", turnID, completedCount)
	}
}

func TestClaude51StreamedThinkingPromotionDoesNotDuplicateThought(t *testing.T) {
	fp := newAlignmentFakeProc()

	d := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
	})
	defer d.Close()
	var (
		mu     sync.Mutex
		events []agentproto.SessionEvent
	)
	ctx := context.Background()
	ps, err := d.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "sess-claude51-dedup",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		Profile:     agentproto.ExecutionProfile{Model: "claude-opus-5-5"},
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer ps.Close()

	if _, err := ps.StartTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "inspect repo"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	// Stream message 1: thinking #1 -> thinking #2 (deferred) -> tool_use (cross-frame assistant frames).
	fp.emit(map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type":    "message_start",
			"message": map[string]any{"id": "msg_1", "model": "claude-opus-5-5"},
		},
	})
	fp.emit(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking"}},
	})
	fp.emit(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "Internal reasoning 1"}},
	})
	fp.emit(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_stop", "index": 0},
	})
	fp.emit(map[string]any{
		"type": "assistant",
		"uuid": "asst-1a",
		"message": map[string]any{
			"id": "msg_1", "model": "claude-opus-5-5",
			"content": []map[string]any{{"type": "thinking", "thinking": "Internal reasoning 1"}},
		},
	})
	fp.emit(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_start", "index": 1, "content_block": map[string]any{"type": "thinking"}},
	})
	fp.emit(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "thinking_delta", "thinking": "Checking repository status..."}},
	})
	fp.emit(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_stop", "index": 1},
	})
	fp.emit(map[string]any{
		"type": "assistant",
		"uuid": "asst-1b",
		"message": map[string]any{
			"id": "msg_1", "model": "claude-opus-5-5",
			"content": []map[string]any{{"type": "thinking", "thinking": "Checking repository status..."}},
		},
	})
	fp.emit(map[string]any{
		"type": "assistant",
		"uuid": "asst-1c",
		"message": map[string]any{
			"id": "msg_1", "model": "claude-opus-5-5",
			"content": []map[string]any{{"type": "tool_use", "id": "tool_1", "name": "Bash", "input": map[string]any{"command": "git status"}}},
		},
	})

	// Stream message 2: thinking #1 -> thinking #2 -> text (NO tool_use, so thinking #2 must flush once as thought).
	fp.emit(map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type":    "message_start",
			"message": map[string]any{"id": "msg_2", "model": "claude-opus-5-5"},
		},
	})
	fp.emit(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking"}},
	})
	fp.emit(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "Reasoning before answer"}},
	})
	fp.emit(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_stop", "index": 0},
	})
	fp.emit(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_start", "index": 1, "content_block": map[string]any{"type": "thinking"}},
	})
	fp.emit(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "thinking_delta", "thinking": "Second thought without tool"}},
	})
	fp.emit(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_stop", "index": 1},
	})
	fp.emit(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_start", "index": 2, "content_block": map[string]any{"type": "text"}},
	})
	fp.emit(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_delta", "index": 2, "delta": map[string]any{"type": "text_delta", "text": "All clean."}},
	})
	fp.emit(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_stop", "index": 2},
	})
	fp.emit(map[string]any{
		"type":    "result",
		"subtype": "success",
	})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := false
		for _, ev := range events {
			if ev.Type == "turn_completed" {
				done = true
				break
			}
		}
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	var promotedThoughtCount, promotedCommentaryCount, fallbackThoughtCount, fallbackCommentaryCount int
	for _, ev := range events {
		if ev.Type == "reasoning_text_delta" && strings.Contains(ev.Delta, "Checking repository status...") {
			promotedThoughtCount++
		}
		if ev.Type == "item_completed" && ev.Item != nil {
			if ev.Item.Kind == "thought" && (strings.Contains(ev.Item.ThoughtText, "Checking repository status...") || strings.Contains(ev.Item.Text, "Checking repository status...")) {
				promotedThoughtCount++
			}
			if ev.Item.Kind == "assistant" && ev.Item.Phase == "commentary" && strings.Contains(ev.Item.Text, "Checking repository status...") {
				promotedCommentaryCount++
			}
			if ev.Item.Kind == "thought" && (strings.Contains(ev.Item.ThoughtText, "Second thought without tool") || strings.Contains(ev.Item.Text, "Second thought without tool")) {
				fallbackThoughtCount++
			}
			if ev.Item.Kind == "assistant" && ev.Item.Phase == "commentary" && strings.Contains(ev.Item.Text, "Second thought without tool") {
				fallbackCommentaryCount++
			}
		}
	}
	if promotedThoughtCount != 0 || promotedCommentaryCount != 1 {
		t.Fatalf("expected promoted pre-tool thinking emitted 0x thought and 1x commentary, got thought=%d commentary=%d", promotedThoughtCount, promotedCommentaryCount)
	}
	if fallbackThoughtCount != 1 || fallbackCommentaryCount != 0 {
		t.Fatalf("expected non-tool 2nd thinking emitted 1x thought and 0x commentary, got thought=%d commentary=%d", fallbackThoughtCount, fallbackCommentaryCount)
	}
}
