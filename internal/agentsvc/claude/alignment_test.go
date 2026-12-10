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

	if p := protocol.PlanSkillDispatch("budget is $1e5 dollars", skills); p != nil {
		t.Fatalf("expected scientific notation $1e5 to be ignored, got %+v", p)
	}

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

	longCJK := "API Error: " + strings.Repeat("中文测试错误消息", 100)
	_, msg, _ := protocol.FormatTurnErrorDetailed("error", longCJK, nil, "api_error", 0, time.Now())
	if !utf8.ValidString(msg) {
		t.Fatalf("expected valid UTF-8 after truncation, got invalid bytes")
	}
	if len([]rune(msg)) > 500 {
		t.Fatalf("expected <=500 runes, got %d", len([]rune(msg)))
	}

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

	_, steered, err := ps.SteerTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "focus on tests"})
	if err != nil || !steered {
		t.Fatalf("expected active steer, steered=%v err=%v", steered, err)
	}

	cs.mu.Lock()
	if len(cs.turn.pendingSteers) != 1 {
		cs.mu.Unlock()
		t.Fatalf("expected 1 pending steer, got %d", len(cs.turn.pendingSteers))
	}
	steerUUID := cs.turn.pendingSteers[0].uuid
	cs.mu.Unlock()

	fp.emit(map[string]any{
		"type":         "command_lifecycle",
		"command_uuid": steerUUID,
		"state":        "cancelled",
	})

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

// An ask for a call that auto mode could not safety-check allows that call only: the approval
// offers no standing rule, and a session-scoped answer is narrowed to a single accept.
func TestAutoModeUncheckedAskAllowsSingleCallOnly(t *testing.T) {
	fp := newAlignmentFakeProc()
	var seenSuppressAlways bool
	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
	})
	defer drv.Close()

	ctx := context.Background()
	ps, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "sess-auto-unchecked",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
			seenSuppressAlways = req.SuppressAlwaysAllowRule
			return agentproto.RequestDecision{Action: "acceptforsession", GrantScope: "session"}, nil
		},
	})
	if err != nil {
		t.Fatalf("OpenSession failed: %v", err)
	}
	cs := ps.(*Session)
	cs.mu.Lock()
	cs.mcp.activePermissionMode = "auto"
	cs.mu.Unlock()
	suggestions := []map[string]any{{
		"type":     "addRules",
		"rules":    []map[string]any{{"toolName": "Bash", "ruleContent": "ls"}},
		"behavior": "allow",
	}}

	resp := cs.evaluateCanUseTool(ctx, "t1", protocol.CanUseToolRequest{
		ToolName:          "Bash",
		ToolUseID:         "toolu-unchecked",
		Input:             json.RawMessage(`{"command":"ls"}`),
		Suggestions:       suggestions,
		AutoModeUnchecked: true,
	})
	if !seenSuppressAlways {
		t.Fatal("expected an unchecked ask to suppress the always-allow choice")
	}
	if resp["behavior"] != "allow" || resp["decisionClassification"] != "user_temporary" {
		t.Fatalf("expected a single-call allow, got %+v", resp)
	}
	if _, hasRules := resp["updatedPermissions"]; hasRules {
		t.Fatalf("an unchecked allow must not carry permission updates, got %+v", resp["updatedPermissions"])
	}

	resp = cs.evaluateCanUseTool(ctx, "t1", protocol.CanUseToolRequest{
		ToolName:    "Bash",
		ToolUseID:   "toolu-plain",
		Input:       json.RawMessage(`{"command":"ls"}`),
		Suggestions: suggestions,
	})
	if seenSuppressAlways {
		t.Fatal("an ordinary ask must keep the always-allow choice")
	}
	if resp["decisionClassification"] != "user_permanent" || resp["updatedPermissions"] == nil {
		t.Fatalf("expected an ordinary ask to keep its session rule, got %+v", resp)
	}
}

func TestRealWireSubtypesBgTaskGuardConversationResetAndDocExtraction(t *testing.T) {

	if protocol.ControlSubtypeMCPServerStatus != "mcp_status" ||
		protocol.ControlSubtypeReconnectMCPServer != "mcp_reconnect" ||
		protocol.ControlSubtypeMCPElicitation != "elicitation" ||
		protocol.ControlSubtypeUserDialog != "request_user_dialog" {
		t.Fatalf("unexpected real wire subtypes: status=%q reconnect=%q elicitation=%q dialog=%q",
			protocol.ControlSubtypeMCPServerStatus, protocol.ControlSubtypeReconnectMCPServer, protocol.ControlSubtypeMCPElicitation, protocol.ControlSubtypeUserDialog)
	}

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

	cs.mu.Lock()
	leftoverResumeAt := cs.resumeAtTurnID
	cs.mu.Unlock()
	if leftoverResumeAt != "" {
		t.Fatalf("expected resumeAtTurnID to be cleared after first spawn, got %q", leftoverResumeAt)
	}

	kongResp := cs.evaluateCanUseTool(ctx, "t1", protocol.CanUseToolRequest{
		ToolName:  "mcp__kong__goal_complete",
		ToolUseID: "tu-kong-1",
		Input:     json.RawMessage(`{"summary":"done"}`),
	})
	if kongResp["behavior"] != "allow" {
		t.Fatalf("expected mcp__kong__* to auto-approve, got %+v", kongResp)
	}

	fp.emit(map[string]any{
		"type":      "system",
		"subtype":   "task_started",
		"task_id":   "fg-bash-1",
		"task_type": "local_bash",
	})

	fp.emit(map[string]any{
		"type": "conversation_reset",
	})
	time.Sleep(60 * time.Millisecond)
	if cs.RunningBackgroundTaskCount() != 0 {
		t.Fatalf("foreground local_bash leaked into activeBgTasks: count=%d", cs.RunningBackgroundTaskCount())
	}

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

func TestClaude1MReportedContextWindowAndSteeredDeferredThinking(t *testing.T) {
	// #46029: custom gateway Claude model tagged [1m] learns reported window from stripped key,
	// while non-Claude gateway models keeping [1m] still match verbatim.
	sess := &Session{
		model: "anthropic/claude-opus-5-5[1m]",
	}
	sess.mu.Lock()
	cw := sess.resolveContextWindowLocked(map[string]int64{
		"anthropic/claude-opus-5-5": 750_000,
	})
	sess.mu.Unlock()
	if cw == nil || *cw != 750_000 {
		t.Fatalf("expected stripped reported context window 750000 for custom [1m] model, got %v", cw)
	}

	// #42674: user question after leading <local-command-stdout> block is preserved for history & title.
	cleaned, isBare := cleanClaudeTranscriptUserTextWithKind("<local-command-stdout>Exit code 0</local-command-stdout>\nExplain the startup crash")
	if isBare || cleaned != "Explain the startup crash" {
		t.Fatalf("cleanClaudeTranscriptUserTextWithKind = (%q, %v), want (%q, false)", cleaned, isBare, "Explain the startup crash")
	}
	if onlyOut, _ := cleanClaudeTranscriptUserTextWithKind("<local-command-stdout>Exit code 0</local-command-stdout>"); onlyOut != "" {
		t.Fatalf("expected standalone local-command-stdout stripped to empty, got %q", onlyOut)
	}

	// #45599: steered-aborted segment closes buffered deferred thinking as interrupted instead of leaking.
	var (
		mu     sync.Mutex
		events []agentproto.SessionEvent
	)
	streamSess := &Session{
		sessionID:      "sess-steer-think",
		nativeThreadID: "native-steer-think",
		onEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	}
	streamSess.mu.Lock()
	streamSess.turn.activeTurnID = "turn-steer-1"
	streamSess.turn.wasSteered = true
	streamSess.stream.deferredThinkingText = "half-baked thought before steer"
	streamSess.finishSteeredAbortedSegmentLocked(&protocol.ResultFrame{
		Subtype:        "success",
		TerminalReason: "aborted_streaming",
	}, nil)

	streamSess.mu.Lock()
	leakedDeferred := streamSess.stream.deferredThinkingText
	streamSess.mu.Unlock()
	if leakedDeferred != "" {
		t.Fatalf("expected deferredThinkingText cleared on steered abort, got %q", leakedDeferred)
	}
	mu.Lock()
	defer mu.Unlock()
	sawInterruptedThought := false
	for _, ev := range events {
		if ev.Type == "item_completed" && ev.Item != nil && ev.Item.Kind == "thought" && ev.Item.Status == "interrupted" && strings.Contains(ev.Item.ThoughtText, "half-baked thought") {
			sawInterruptedThought = true
		}
	}
	if !sawInterruptedThought {
		t.Fatalf("expected deferred thinking closed as interrupted on steered abort, got events=%+v", events)
	}
}
