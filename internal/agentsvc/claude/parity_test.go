//go:build !ios && !android

package claude

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/settings"
	"github.com/kilingzhang/claude-sdk-go/transport"
	"kong/internal/agentsvc"
)

func buildClaudeUserContent(req agentsvc.ProviderTurnRequest, skillTargets map[string]protocol.SkillTarget) any {
	return buildClaudeUserContentWithBudget(req, skillTargets, nil, "")
}

func TestPlanSkillDispatchAndMultimodalContent(t *testing.T) {
	tmpDir := t.TempDir()
	imgPath := filepath.Join(tmpDir, "shot.png")
	pdfPath := filepath.Join(tmpDir, "spec.pdf")
	// Minimal PNG header + PDF header bytes.
	if err := os.WriteFile(imgPath, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\n1 0 obj\n<< /Type /Page >>\nendobj\n%%EOF\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	skills := map[string]protocol.SkillTarget{
		"review": {Path: "/skills/review/SKILL.md", UserInvocationOnly: false},
		"deploy": {Path: "/skills/deploy/SKILL.md", UserInvocationOnly: true},
	}

	// Trailing $skill mention splits into leading text + trailing /skill block.
	plan := protocol.PlanSkillDispatch("Please check main.go $review --strict", skills)
	if plan == nil || !strings.Contains(plan.LeadingText, "Please check main.go") || plan.CommandText != "/review --strict" {
		t.Fatalf("unexpected trailing skill dispatch: %+v", plan)
	}

	// Earlier user-invocation-only skill gets path annotation while last $skill becomes trailing command.
	planTwo := protocol.PlanSkillDispatch("Use $deploy first then $review --strict", skills)
	if planTwo == nil || !strings.Contains(planTwo.LeadingText, "/skills/deploy/SKILL.md") || planTwo.CommandText != "/review --strict" {
		t.Fatalf("expected user-invocation-only path hint, got: %+v", planTwo)
	}

	// Extension shorthand $artideck rewrites to plugin-namespaced /artideck:artifacts, and popup chip req.Skills
	// without inline $ in Prompt still dispatches /artideck:artifacts on Claude wire.
	skillsWithArtideck := map[string]protocol.SkillTarget{
		"artideck":  {Path: "/tmp/extensions/artideck/current/skills/artifacts/SKILL.md", CommandName: "artideck:artifacts"},
		"artifacts": {Path: "/tmp/extensions/artideck/current/skills/artifacts/SKILL.md", CommandName: "artideck:artifacts"},
	}
	planArtideck := protocol.PlanSkillDispatch("$artideck 画一个架构页", skillsWithArtideck)
	if planArtideck == nil || planArtideck.CommandText != "/artideck:artifacts 画一个架构页" {
		t.Fatalf("expected $artideck -> /artideck:artifacts, got %+v", planArtideck)
	}
	chipRaw := buildClaudeUserContent(agentsvc.ProviderTurnRequest{
		Prompt: "画一个架构页",
		Skills: []agentproto.SkillInput{{
			Name: "artifacts",
			Path: "/tmp/extensions/artideck/current/skills/artifacts/SKILL.md",
		}},
	}, nil)
	if chipStr, ok := chipRaw.(string); !ok || chipStr != "/artideck:artifacts 画一个架构页" {
		t.Fatalf("expected chip req.Skills to dispatch '/artideck:artifacts 画一个架构页', got %#v", chipRaw)
	}

	// Multimodal content with image + PDF + file attachment + trailing $skill.
	req := agentsvc.ProviderTurnRequest{
		Prompt: "Inspect this $review",
		Media: []agentproto.MediaInput{
			{Kind: agentproto.MediaKindLocalImage, Path: imgPath, MimeType: "image/png"},
			{Kind: agentproto.MediaKindFile, Path: pdfPath, MimeType: "application/pdf"},
		},
		Attachments: []string{filepath.Join(tmpDir, "notes.md")},
	}
	raw := buildClaudeUserContent(req, skills)
	blocks, ok := raw.([]map[string]any)
	if !ok {
		t.Fatalf("expected structured block slice, got %T (%#v)", raw, raw)
	}
	var sawImage, sawPDF, sawFileRef, sawTrailingSkill bool
	for _, blk := range blocks {
		switch blk["type"] {
		case "image":
			src, _ := blk["source"].(map[string]any)
			if src["type"] == "base64" && src["media_type"] == "image/png" {
				if _, err := base64.StdEncoding.DecodeString(src["data"].(string)); err == nil {
					sawImage = true
				}
			}
		case "document":
			src, _ := blk["source"].(map[string]any)
			if src["type"] == "base64" && src["media_type"] == "application/pdf" {
				sawPDF = true
			}
		case "text":
			txt, _ := blk["text"].(string)
			if strings.Contains(txt, "notes.md") {
				sawFileRef = true
			}
			if strings.TrimSpace(txt) == "/review" {
				sawTrailingSkill = true
			}
		}
	}
	if !sawImage || !sawPDF || !sawFileRef || !sawTrailingSkill {
		t.Fatalf("missing multimodal parts: image=%v pdf=%v fileRef=%v skill=%v blocks=%#v", sawImage, sawPDF, sawFileRef, sawTrailingSkill, blocks)
	}
}

func TestModelLedgerDeltaAndFormatTurnError(t *testing.T) {
	raw1 := json.RawMessage(`{
		"claude-opus-4-6": {"inputTokens": 1000, "outputTokens": 200, "cacheReadInputTokens": 300, "cacheCreationInputTokens": 50, "contextWindow": 200000},
		"claude-haiku-4-5": {"inputTokens": 400, "outputTokens": 100, "contextWindow": 200000}
	}`)
	raw2 := json.RawMessage(`{
		"claude-opus-4-6": {"inputTokens": 1500, "outputTokens": 350, "cacheReadInputTokens": 500, "cacheCreationInputTokens": 100, "contextWindow": 200000},
		"claude-haiku-4-5": {"inputTokens": 400, "outputTokens": 100, "contextWindow": 200000}
	}`)
	ledger1, ctxWins := protocol.ParseModelLedger(raw1)
	if ctxWins["claude-opus-4-6"] != 200000 {
		t.Fatalf("expected context window 200000, got %+v", ctxWins)
	}
	ledger2, _ := protocol.ParseModelLedger(raw2)
	delta := protocol.ComputeLedgerDelta(ledger1, ledger2)
	if delta == nil {
		t.Fatal("expected non-nil delta")
	}
	if delta.InputTokens != 750 || delta.OutputTokens != 150 {
		t.Fatalf("unexpected ledger delta (expected Input=500+200+50=750, Output=150): %+v", delta)
	}

	status, msg := protocol.FormatTurnError("error_during_execution", "", nil, "aborted_tools")
	if status != "interrupted" {
		t.Fatalf("expected interrupted for aborted_tools, got status=%q msg=%q", status, msg)
	}
	status, msg = protocol.FormatTurnError("error_during_execution", "", nil, "prompt_too_long")
	if status != "failed" || !strings.Contains(strings.ToLower(msg), "context") {
		t.Fatalf("expected context error for prompt_too_long, got status=%q msg=%q", status, msg)
	}
}

func TestTailTaskOutputLiveStreamAndFinalFlush(t *testing.T) {
	root := t.TempDir()
	sessionID := "sess-tail-1"
	taskID := "task-abc"
	outDir := filepath.Join(root, "-workspace-slug", sessionID, "tasks")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(outDir, taskID+".output")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var chunks []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		transport.TailTaskOutput(ctx, root, sessionID, taskID, func(chunk string) {
			mu.Lock()
			chunks = append(chunks, chunk)
			mu.Unlock()
		})
	}()

	// Write file slightly after TailTaskOutput starts to test retry location.
	time.Sleep(60 * time.Millisecond)
	if err := os.WriteFile(outPath, []byte("line 1: hello 世界\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Wait for first poll to pick up line 1.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		joined := strings.Join(chunks, "")
		mu.Unlock()
		if strings.Contains(joined, "line 1: hello 世界") {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	// Append final line and immediately cancel to verify final flush before exit.
	f, err := os.OpenFile(outPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("line 2: final flush\n")
	_ = f.Close()
	cancel()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("TailTaskOutput did not stop promptly on cancel")
	}

	mu.Lock()
	joined := strings.Join(chunks, "")
	mu.Unlock()
	if !strings.Contains(joined, "line 1: hello 世界") || !strings.Contains(joined, "line 2: final flush") {
		t.Fatalf("unexpected tailed output: %q", joined)
	}
}

func TestBuildPermissionResponseAndBypassPolicy(t *testing.T) {
	// acceptForSession includes updatedPermissions and decisionClassification.
	suggestions := []map[string]any{
		{"type": "addRules", "rules": []map[string]any{{"toolName": "Bash"}}},
	}
	resp := protocol.BuildPermissionResponse("Bash", "toolu_1", map[string]any{"command": "ls"}, suggestions, protocol.PermissionDecision{
		Action:     "acceptForSession",
		GrantScope: "session",
	})
	if resp["behavior"] != "allow" {
		t.Fatalf("expected allow, got %#v", resp)
	}
	if resp["decisionClassification"] != "user_permanent" {
		t.Fatalf("expected user_permanent classification, got %#v", resp)
	}
	if _, ok := resp["updatedPermissions"]; !ok {
		t.Fatalf("expected updatedPermissions in response: %#v", resp)
	}

	// Cancel sets interrupt: true.
	cancelResp := protocol.BuildPermissionResponse("Bash", "toolu_2", nil, nil, protocol.PermissionDecision{
		Action:  "cancel",
		Answers: map[string][]string{"feedback": {"Stop now"}},
	})
	if cancelResp["behavior"] != "deny" || cancelResp["interrupt"] != true || !strings.Contains(cancelResp["message"].(string), "Stop now") {
		t.Fatalf("unexpected cancel response: %#v", cancelResp)
	}

	// Dangerous rm guard detection.
	if !protocol.IsDangerousRemovalDecisionReason("Dangerous removal of /tmp/foo") {
		t.Fatal("expected dangerous removal reason to be flagged")
	}
	if protocol.IsDangerousRemovalDecisionReason("Reading file contents") {
		t.Fatal("unexpected dangerous removal flag for safe reason")
	}

	// Enterprise policy downgrade: disableBypassPermissionsMode -> auto, and with disableAutoMode -> acceptEdits.
	cfgDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte(`{"permissions":{"disableBypassPermissionsMode":"disable"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	avail := settings.ResolveBypassAvailability(cfgDir, t.TempDir())
	if !avail.BypassDisabled || avail.AutoDisabled {
		t.Fatalf("expected bypass disabled / auto enabled, got %+v", avail)
	}
	mode, dangerous := settings.RuntimeModeToPermissionModeWithPolicy(agentproto.RuntimeModeFullAccess, avail)
	if mode != "auto" || dangerous {
		t.Fatalf("expected fallback to auto (dangerous=false) when bypass is disabled, got mode=%q dangerous=%v", mode, dangerous)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte(`{"permissions":{"disableBypassPermissionsMode":"disable","disableAutoMode":"disable"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	avail2 := settings.ResolveBypassAvailability(cfgDir, t.TempDir())
	mode2, dangerous2 := settings.RuntimeModeToPermissionModeWithPolicy(agentproto.RuntimeModeFullAccess, avail2)
	if mode2 != "default" || dangerous2 {
		t.Fatalf("expected fallback to default (dangerous=false) when both bypass and auto are disabled, got mode=%q dangerous=%v", mode2, dangerous2)
	}
}

func TestDriverExitPlanModeSteerCompactionAndLedger(t *testing.T) {
	var (
		mu            sync.Mutex
		controlReqs   []map[string]any
		controlResps  []protocol.ControlResponsePayload
		userMsgs      []map[string]any
		events        []agentproto.SessionEvent
		rateLimitHits int
	)

	factory := func(_ context.Context, spec transport.LaunchSpec) (transport.ProcessPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer serverIn.Close()
			defer serverOut.Close()
			var writeMu sync.Mutex
			send := func(v any) {
				raw, _ := json.Marshal(v)
				raw = append(raw, '\n')
				writeMu.Lock()
				_, _ = serverOut.Write(raw)
				writeMu.Unlock()
			}
			canUseReply := make(chan protocol.ControlResponsePayload, 4)
			sc := bufio.NewScanner(serverIn)
			sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
			turnNum := 0
			for sc.Scan() {
				var raw map[string]any
				if json.Unmarshal(sc.Bytes(), &raw) != nil {
					continue
				}
				switch raw["type"] {
				case "control_response":
					var env protocol.ControlResponseEnvelope
					if json.Unmarshal(sc.Bytes(), &env) == nil {
						mu.Lock()
						controlResps = append(controlResps, env.Response)
						mu.Unlock()
						select {
						case canUseReply <- env.Response:
						default:
						}
					}
				case "control_request":
					reqID, _ := raw["request_id"].(string)
					reqObj, _ := raw["request"].(map[string]any)
					subtype, _ := reqObj["subtype"].(string)
					mu.Lock()
					controlReqs = append(controlReqs, reqObj)
					mu.Unlock()
					switch subtype {
					case protocol.ControlSubtypeInitialize:
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{"session_id": "claude-parity-1"},
							},
						})
						send(map[string]any{"type": "system", "subtype": "init", "session_id": "claude-parity-1"})
					default:
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{},
							},
						})
					}
				case "user":
					mu.Lock()
					userMsgs = append(userMsgs, raw)
					mu.Unlock()
					// Ignore steer messages (priority: "next") as separate turns in this mock.
					if p, _ := raw["priority"].(string); p == "next" {
						continue
					}
					turnNum++
					curTurn := turnNum
					go func() {
						if curTurn == 1 {
							// Emit compaction status + compact_boundary + rate_limit_event + ExitPlanMode + dangerous rm + ledger result.
							send(map[string]any{"type": "system", "subtype": "status", "status": "compacting", "session_id": "claude-parity-1"})
							send(map[string]any{
								"type":             "system",
								"subtype":          "compact_boundary",
								"session_id":       "claude-parity-1",
								"compact_metadata": map[string]any{"trigger": "auto", "pre_tokens": 120000},
							})
							send(map[string]any{
								"type":            "rate_limit_event",
								"rate_limit_info": map[string]any{"status": "allowed_warning", "utilization": 0.85},
							})
							// Dangerous rm in bypassPermissions mode should be auto-denied without matched_ask_rule.
							send(map[string]any{
								"type":       "control_request",
								"request_id": "cli-danger-rm",
								"request": map[string]any{
									"subtype":         "can_use_tool",
									"tool_name":       "Bash",
									"tool_use_id":     "toolu_rm_1",
									"decision_reason": "Dangerous removal of /tmp/foo",
									"input":           map[string]any{"command": "rm -rf /tmp/foo"},
								},
							})
							<-canUseReply

							send(map[string]any{
								"type":       "control_request",
								"request_id": "cli-exit-plan",
								"request": map[string]any{
									"subtype":     "can_use_tool",
									"tool_name":   "ExitPlanMode",
									"tool_use_id": "toolu_plan_1",
									"input":       map[string]any{"plan": "1. Add tests\n2. Ship it"},
								},
							})
							<-canUseReply

							send(map[string]any{
								"type": "assistant",
								"uuid": "asst-todo-1",
								"message": map[string]any{
									"id":    "msg-todo-1",
									"role":  "assistant",
									"model": "claude-sonnet-4-6",
									"content": []map[string]any{
										{
											"type": "tool_use",
											"id":   "toolu_todo_1",
											"name": "TodoWrite",
											"input": map[string]any{
												"todos": []map[string]any{
													{"content": "Inspect code", "status": "completed"},
													{"content": "Write tests", "status": "in_progress"},
												},
											},
										},
									},
								},
							})
							send(map[string]any{
								"type": "user",
								"message": map[string]any{
									"content": []map[string]any{
										{
											"type":        "tool_result",
											"tool_use_id": "toolu_todo_1",
											"content":     "Todos have been modified successfully",
										},
									},
								},
							})

							// Register a foreground Agent task so SteerTurn triggers background_tasks.
							send(map[string]any{
								"type":        "system",
								"subtype":     "task_started",
								"task_id":     "sub-1",
								"tool_use_id": "toolu_agent_fg",
								"task_type":   "local_agent",
								"description": "Explore codebase",
							})
							// Give test a brief window to call SteerTurn before finishing turn 1.
							time.Sleep(180 * time.Millisecond)

							send(map[string]any{
								"type":       "prompt_suggestion",
								"suggestion": "Run the full verification suite",
							})
							send(map[string]any{
								"type":       "result",
								"subtype":    "success",
								"session_id": "claude-parity-1",
								"modelUsage": map[string]any{
									"claude-opus-4-6": map[string]any{
										"inputTokens":          1000,
										"outputTokens":         250,
										"cacheReadInputTokens": 400,
										"contextWindow":        200000,
									},
								},
							})
						} else {
							send(map[string]any{
								"type":       "result",
								"subtype":    "success",
								"session_id": "claude-parity-1",
								"usage":      map[string]any{"input_tokens": 50, "output_tokens": 20},
							})
						}
					}()
				}
			}
		}()
		return transport.ProcessPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { wg.Wait(); return nil },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{
		ExecutablePath: "/usr/local/bin/claude",
		ProcessFactory: factory,
		OnRateLimitEvent: func(json.RawMessage) {
			mu.Lock()
			rateLimitHits++
			mu.Unlock()
		},
	})
	defer drv.Close()

	turn1Done := make(chan struct{})
	turn2Done := make(chan struct{})
	completedTurns := 0

	ctx := context.Background()
	sess, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "s-parity",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		Profile: agentproto.ExecutionProfile{
			Driver: agentproto.DriverClaude,
			Model:  "claude-opus-4-6",
		},
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			if ev.Type == "turn_completed" {
				completedTurns++
				ct := completedTurns
				mu.Unlock()
				if ct == 1 {
					close(turn1Done)
				} else if ct == 2 {
					close(turn2Done)
				}
				return
			}
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	if _, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{
		SessionID: "s-parity",
		Prompt:    "Plan this feature",
	}); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}

	// Wait briefly for the foreground Agent tool to register, then steer.
	time.Sleep(90 * time.Millisecond)
	if _, _, err := sess.SteerTurn(ctx, agentsvc.ProviderTurnRequest{
		SessionID: "s-parity",
		Prompt:    "Also check edge cases",
	}); err != nil {
		t.Fatalf("SteerTurn: %v", err)
	}

	select {
	case <-turn1Done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for turn 1")
	}

	// Start turn 2 to verify ExitPlanMode triggers set_permission_mode restoration.
	if _, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{
		SessionID: "s-parity",
		Prompt:    "Implement the plan",
	}); err != nil {
		t.Fatalf("StartTurn 2: %v", err)
	}
	select {
	case <-turn2Done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for turn 2")
	}

	// Rename session via control request.
	if cs, ok := sess.(*Session); ok {
		if err := cs.RenameSession(ctx, "Parity Test Session"); err != nil {
			t.Fatalf("RenameSession: %v", err)
		}
	}

	mu.Lock()
	defer mu.Unlock()

	var sawPlanItem, sawTodoChecklist, sawTodoMCPTool, sawCompactionStarted, sawCompactionDone, sawSuggestion, sawLedgerWindow bool
	for _, ev := range events {
		if ev.Type == "item_completed" && ev.Item != nil && ev.Item.Kind == "plan" && ev.Item.Source == "proposed" && strings.Contains(ev.Item.Text, "Add tests") {
			sawPlanItem = true
		}
		if (ev.Type == "turn_plan_updated" || ev.Type == "item_completed") && ev.Item != nil && ev.Item.Kind == "plan" && ev.Item.Source == "checklist" && ev.Item.Status == "completed" && strings.Contains(ev.Item.Text, "Inspect code") && strings.Contains(ev.Item.Text, "Write tests") {
			sawTodoChecklist = true
		}
		if ev.Item != nil && ev.Item.Kind == "mcp_tool" && strings.EqualFold(ev.Item.ToolName, "TodoWrite") {
			sawTodoMCPTool = true
		}
		if ev.Type == "item_started" && ev.Item != nil && ev.Item.Kind == "compaction" {
			sawCompactionStarted = true
		}
		if ev.Type == "item_completed" && ev.Item != nil && ev.Item.Kind == "compaction" {
			sawCompactionDone = true
		}
		if ev.Type == "prompt_suggestion" && strings.Contains(ev.Text, "verification suite") {
			sawSuggestion = true
		}
		if ev.Type == "token_usage_updated" && ev.TokenUsage != nil && ev.TokenUsage.ModelContextWindow != nil && *ev.TokenUsage.ModelContextWindow == 200000 && ev.TokenUsage.InputTokens == 1400 {
			sawLedgerWindow = true
		}
	}
	if !sawPlanItem || !sawTodoChecklist || sawTodoMCPTool || !sawCompactionStarted || !sawCompactionDone || !sawSuggestion || !sawLedgerWindow || rateLimitHits == 0 {
		t.Fatalf("missing expected parity events: plan=%v todoChecklist=%v todoMCP=%v compactStart=%v compactDone=%v suggestion=%v ledger=%v rateLimits=%d",
			sawPlanItem, sawTodoChecklist, sawTodoMCPTool, sawCompactionStarted, sawCompactionDone, sawSuggestion, sawLedgerWindow, rateLimitHits)
	}

	// Verify ExitPlanMode and dangerous rm both returned deny control_responses.
	denyCount := 0
	for _, cr := range controlResps {
		var respMap map[string]any
		if json.Unmarshal(cr.Response, &respMap) == nil && respMap["behavior"] == "deny" {
			denyCount++
		}
	}
	if denyCount < 2 {
		t.Fatalf("expected at least 2 deny control responses (ExitPlanMode + dangerous rm), got %d (%#v)", denyCount, controlResps)
	}

	// Verify SteerTurn sent priority:"next" and uuid.
	sawSteer := false
	for _, um := range userMsgs {
		uuidStr, _ := um["uuid"].(string)
		if um["priority"] == "next" && strings.TrimSpace(uuidStr) != "" {
			sawSteer = true
		}
	}
	if !sawSteer {
		t.Fatalf("expected steer user message with priority=next and uuid, got %#v", userMsgs)
	}

	// Verify background_tasks, set_permission_mode, and rename_session were sent.
	var sawBgTasks, sawSetPermMode, sawRename bool
	for _, req := range controlReqs {
		switch req["subtype"] {
		case protocol.ControlSubtypeBackgroundTasks:
			sawBgTasks = true
		case protocol.ControlSubtypeSetPermissionMode:
			sawSetPermMode = true
		case protocol.ControlSubtypeRenameSession:
			if req["title"] == "Parity Test Session" {
				sawRename = true
			}
		}
	}
	if !sawBgTasks || !sawSetPermMode || !sawRename {
		t.Fatalf("missing expected control requests: bgTasks=%v setPermMode=%v rename=%v", sawBgTasks, sawSetPermMode, sawRename)
	}
}

func TestLaunchSpecAutoCompactThinkingDisplayAndLaunchArgs(t *testing.T) {
	tmpDir := t.TempDir()
	promptFile := filepath.Join(tmpDir, "extra.txt")
	if err := os.WriteFile(promptFile, []byte("Follow repo style.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := buildClaudeLaunchSpec(settings.LaunchParams{
		ExecutablePath:    "/usr/local/bin/claude",
		Cwd:               tmpDir,
		Model:             "claude-opus-4-6",
		AutoCompactWindow: 300000,
		LaunchArgs:        `--chrome --add-dir extra_sub --append-system-prompt-file "` + promptFile + `"`,
		RuntimeMode:       agentproto.RuntimeModeFullAccess,
	})
	joined := strings.Join(spec.Args, " ")
	for _, want := range []string{
		"--thinking-display summarized",
		`"autoCompactWindow":300000`,
		`"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"300000"`,
		"--chrome",
		"--add-dir " + filepath.Join(tmpDir, "extra_sub"),
		"Follow repo style.",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in launch args: %s", want, joined)
		}
	}
}

func TestFormatTurnErrorDetailedAllReasonsAndCooldowns(t *testing.T) {
	now := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)

	st, msg, _ := protocol.FormatTurnErrorDetailed("success", "", nil, "", 529, now)
	if st != "failed" || !strings.Contains(msg, "529") {
		t.Fatalf("expected 529 overload error, got st=%q msg=%q", st, msg)
	}

	st, msg, resetAt := protocol.FormatTurnErrorDetailed(
		"success",
		`API Error: 503 [gateway] [429]: {"type":"error","error":{"type":"rate_limit_error","message":"limit"}} (reset after 1h 30m 0s)`,
		nil,
		"api_error",
		503,
		now,
	)
	if st != "failed" || !strings.Contains(strings.ToLower(msg), "rate limit") || resetAt != "2026-11-21T11:30:00Z" {
		t.Fatalf("expected 503->429 cooldown parse, got st=%q msg=%q resetAt=%q", st, msg, resetAt)
	}

	for reason, wantSubstr := range map[string]string{
		"malformed_tool_use_exhausted":      "malformed tool calls",
		"budget_exhausted":                  "budget",
		"structured_output_retry_exhausted": "structured output",
		"tool_deferred_unavailable":         "deferred tool",
		"turn_setup_failed":                 "could not start",
		"blocking_limit":                    "context window",
		"rapid_refill_breaker":              "refilled too quickly",
		"image_error":                       "image",
		"model_error":                       "model returned an error",
	} {
		s, m, _ := protocol.FormatTurnErrorDetailed("success", "", nil, reason, 0, now)
		if s != "failed" || !strings.Contains(strings.ToLower(m), wantSubstr) {
			t.Errorf("reason=%q -> st=%q msg=%q, want %q", reason, s, m, wantSubstr)
		}
	}
}

func TestDriverRateLimitNoticeTaskProgressExtendedToolsUnreadSteerAndMCPOAuth(t *testing.T) {
	var (
		mu           sync.Mutex
		events       []agentproto.SessionEvent
		unreadSteers []agentsvc.ProviderTurnRequest
	)

	factory := func(_ context.Context, _ transport.LaunchSpec) (transport.ProcessPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer serverIn.Close()
			defer serverOut.Close()
			var writeMu sync.Mutex
			send := func(v any) {
				raw, _ := json.Marshal(v)
				raw = append(raw, '\n')
				writeMu.Lock()
				_, _ = serverOut.Write(raw)
				writeMu.Unlock()
			}
			sc := bufio.NewScanner(serverIn)
			sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
			for sc.Scan() {
				var raw map[string]any
				if json.Unmarshal(sc.Bytes(), &raw) != nil {
					continue
				}
				switch raw["type"] {
				case "control_request":
					reqID, _ := raw["request_id"].(string)
					reqObj, _ := raw["request"].(map[string]any)
					subtype, _ := reqObj["subtype"].(string)
					switch subtype {
					case protocol.ControlSubtypeInitialize:
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{"session_id": "claude-p0-1"},
							},
						})
					case protocol.ControlSubtypeMCPServerStatus:
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   []map[string]any{{"name": "linear", "status": "needs-auth"}},
							},
						})
					case protocol.ControlSubtypeMCPAuthenticate:
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{"authUrl": "https://linear.app/oauth/authorize"},
							},
						})
					default:
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{},
							},
						})
					}
				case "user":
					if raw["priority"] == "next" {
						// Intentionally do NOT echo this steer UUID to test unread steer recovery.
						continue
					}
					promptUUID, _ := raw["uuid"].(string)
					go func() {
						if promptUUID != "" {
							// Echo initial prompt UUID so the driver knows this CLI supports prompt echoing.
							send(map[string]any{
								"type": "user",
								"uuid": promptUUID,
							})
						}
						resetUnix := float64(time.Now().Add(45 * time.Minute).Unix())
						// 1. Rejected rate_limit_event -> warning notice with countdown.
						send(map[string]any{
							"type": "rate_limit_event",
							"rate_limit_info": map[string]any{
								"status":        "rejected",
								"rateLimitType": "five_hour",
								"utilization":   1.0,
								"resetsAt":      resetUnix,
							},
						})
						// 2. task_progress workflow snapshot.
						send(map[string]any{
							"type":        "system",
							"subtype":     "task_progress",
							"task_id":     "wf-1",
							"tool_use_id": "toolu_wf_1",
							"workflow_progress": []map[string]any{
								{"type": "workflow_phase", "title": "Research"},
								{"type": "workflow_agent", "label": "Explorer", "state": "done"},
							},
						})
						// 3. Extended web_search_tool_result with error inner block.
						send(map[string]any{
							"type": "user",
							"message": map[string]any{
								"content": []map[string]any{
									{
										"type":        "web_search_tool_result",
										"tool_use_id": "toolu_ws_1",
										"content":     map[string]any{"type": "web_search_tool_result_error", "error_code": "unavailable"},
									},
								},
							},
						})
						// Wait for steer to arrive before finishing turn without reading it.
						time.Sleep(120 * time.Millisecond)
						send(map[string]any{
							"type":       "result",
							"subtype":    "success",
							"session_id": "claude-p0-1",
						})
					}()
				}
			}
		}()
		return transport.ProcessPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { wg.Wait(); return nil },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{
		ExecutablePath: "/usr/local/bin/claude",
		ProcessFactory: factory,
		OnUnreadSteer: func(_ string, req agentsvc.ProviderTurnRequest) {
			mu.Lock()
			unreadSteers = append(unreadSteers, req)
			mu.Unlock()
		},
	})
	defer drv.Close()

	turnDone := make(chan struct{})
	ctx := context.Background()
	sess, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "s-p0",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			if ev.Type == "turn_completed" {
				close(turnDone)
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	// Exercise MCP OAuth control helpers.
	cs := sess.(*Session)
	servers, err := cs.proc.MCPServerStatus(ctx)
	if err != nil || len(servers) != 1 || servers[0].Name != "linear" || servers[0].Status != "needs-auth" {
		t.Fatalf("unexpected MCPServerStatus: servers=%+v err=%v", servers, err)
	}
	authURL, err := cs.AuthenticateMCPServer(ctx, "linear")
	if err != nil || authURL != "https://linear.app/oauth/authorize" {
		t.Fatalf("unexpected AuthenticateMCPServer: url=%q err=%v", authURL, err)
	}
	if err := cs.SubmitMCPOAuthCallback(ctx, "linear", "http://127.0.0.1:9999/cb?code=ok"); err != nil {
		t.Fatalf("SubmitMCPOAuthCallback: %v", err)
	}

	if _, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: "s-p0", Prompt: "Start"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	time.Sleep(40 * time.Millisecond)
	if _, _, err := sess.SteerTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: "s-p0", Prompt: "Unread follow-up"}); err != nil {
		t.Fatalf("SteerTurn: %v", err)
	}

	select {
	case <-turnDone:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for turn_completed")
	}

	mu.Lock()
	defer mu.Unlock()
	var sawRateLimitWarning, sawStructuredWorkflow, sawWebSearchErr bool
	for _, ev := range events {
		if ev.Type == "warning" && strings.Contains(ev.Text, "5-hour session limit") {
			sawRateLimitWarning = true
		}
		if ev.Type == "subagent_updated" && ev.ItemID == "subagent:wf-1" && ev.Item != nil && len(ev.Item.Subagents) == 1 {
			sub := ev.Item.Subagents[0]
			if sub.TaskType == "local_workflow" && sub.Workflow != nil &&
				len(sub.Workflow.Phases) == 1 && sub.Workflow.Phases[0].Title == "Research" &&
				len(sub.Workflow.Agents) == 1 && sub.Workflow.Agents[0].Label == "Explorer" &&
				sub.Workflow.Agents[0].State == "completed" {
				sawStructuredWorkflow = true
			}
		}
		if ev.Type == "item_completed" && ev.ItemID == "toolu_ws_1" && ev.Status == "failed" {
			sawWebSearchErr = true
		}
	}
	if !sawRateLimitWarning || !sawStructuredWorkflow || !sawWebSearchErr {
		t.Fatalf("missing P0/P1 events: rateLimitWarn=%v workflow=%v webSearchErr=%v", sawRateLimitWarning, sawStructuredWorkflow, sawWebSearchErr)
	}
	if len(unreadSteers) != 1 || unreadSteers[0].Prompt != "Unread follow-up" {
		t.Fatalf("expected unread steer recovery, got %+v", unreadSteers)
	}
}

func TestDriverStopTaskBackgroundGuardAutoMCPAuthAndCrashSteerRecovery(t *testing.T) {
	var (
		mu             sync.Mutex
		events         []agentproto.SessionEvent
		unreadOnCrash  []agentsvc.ProviderTurnRequest
		stoppedTaskIDs []string
		killServer     func()
	)

	factory := func(_ context.Context, _ transport.LaunchSpec) (transport.ProcessPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		var wg sync.WaitGroup
		wg.Add(1)
		killServer = func() {
			_ = serverOut.Close()
			_ = serverIn.Close()
		}
		go func() {
			defer wg.Done()
			defer serverIn.Close()
			defer serverOut.Close()
			var writeMu sync.Mutex
			send := func(v any) {
				raw, _ := json.Marshal(v)
				raw = append(raw, '\n')
				writeMu.Lock()
				_, _ = serverOut.Write(raw)
				writeMu.Unlock()
			}
			sc := bufio.NewScanner(serverIn)
			sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
			for sc.Scan() {
				var raw map[string]any
				if json.Unmarshal(sc.Bytes(), &raw) != nil {
					continue
				}
				switch raw["type"] {
				case "control_request":
					reqID, _ := raw["request_id"].(string)
					reqObj, _ := raw["request"].(map[string]any)
					subtype, _ := reqObj["subtype"].(string)
					switch subtype {
					case protocol.ControlSubtypeInitialize:
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{"session_id": "claude-gap5"},
							},
						})
					case protocol.ControlSubtypeMCPServerStatus:
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   []map[string]any{{"name": "kong", "status": "connected"}, {"name": "notion", "status": "needs-auth"}},
							},
						})
					case protocol.ControlSubtypeStopTask:
						tid, _ := reqObj["task_id"].(string)
						mu.Lock()
						stoppedTaskIDs = append(stoppedTaskIDs, tid)
						mu.Unlock()
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{},
							},
						})
					default:
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{},
							},
						})
					}
				case "user":
					if raw["priority"] == "next" {
						// Simulate unexpected crash right after steer arrives without echoing it.
						go func() {
							time.Sleep(30 * time.Millisecond)
							killServer()
						}()
						continue
					}
					go func() {
						send(map[string]any{
							"type":            "system",
							"subtype":         "task_started",
							"task_id":         "bg-cmd-1",
							"tool_use_id":     "toolu_bg_1",
							"task_type":       "local_bash",
							"is_backgrounded": true,
							"description":     "Running build",
						})
					}()
				}
			}
		}()
		return transport.ProcessPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { wg.Wait(); return errors.New("unexpected exit") },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{
		ExecutablePath: "/usr/local/bin/claude",
		ProcessFactory: factory,
		OnUnreadSteer: func(_ string, req agentsvc.ProviderTurnRequest) {
			mu.Lock()
			unreadOnCrash = append(unreadOnCrash, req)
			mu.Unlock()
		},
	})
	defer drv.Close()

	mcpAuthCh := make(chan string, 2)
	turnEndedCh := make(chan struct{}, 2)
	ctx := context.Background()
	sess, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "s-gap5",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			if ev.Type == "mcp_auth_required" {
				mcpAuthCh <- ev.Text
			}
			if ev.Type == "turn_completed" {
				turnEndedCh <- struct{}{}
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	// 1. Verify boot-time external MCP needs-auth event emitted for "notion" (and skips "kong").
	select {
	case srvName := <-mcpAuthCh:
		if srvName != "notion" {
			t.Fatalf("expected mcp_auth_required for notion, got %q", srvName)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected mcp_auth_required event on boot")
	}

	// 2. Start turn -> task_started activates HasRunningBackgroundTasks; StopTask clears it.
	if _, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: "s-gap5", Prompt: "Build"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	cs := sess.(*Session)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !cs.HasRunningBackgroundTasks() {
		time.Sleep(15 * time.Millisecond)
	}
	if !cs.HasRunningBackgroundTasks() {
		t.Fatal("expected HasRunningBackgroundTasks() == true after task_started")
	}
	if err := cs.StopTask(ctx, "bg-cmd-1"); err != nil {
		t.Fatalf("StopTask: %v", err)
	}
	if cs.HasRunningBackgroundTasks() {
		t.Fatal("expected HasRunningBackgroundTasks() == false after StopTask")
	}

	// 3. Steer -> server crashes unexpectedly -> unread steer must be recovered via OnUnreadSteer.
	if _, _, err := sess.SteerTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: "s-gap5", Prompt: "Survive crash"}); err != nil {
		t.Fatalf("SteerTurn: %v", err)
	}
	select {
	case <-turnEndedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("expected turn_completed on crash")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(stoppedTaskIDs) != 1 || stoppedTaskIDs[0] != "bg-cmd-1" {
		t.Fatalf("expected stop_task for bg-cmd-1, got %+v", stoppedTaskIDs)
	}
	if len(unreadOnCrash) != 1 || unreadOnCrash[0].Prompt != "Survive crash" {
		t.Fatalf("expected unread steer recovered on unexpected exit, got %+v", unreadOnCrash)
	}
}

func TestCustomModelAliasPinningPerInstance(t *testing.T) {
	// 1. Custom model alias pinning only activates when model is explicitly in CustomModels.
	if alias := settings.PinnedCustomModelAlias("sonnet", nil); alias != "" {
		t.Fatalf("expected no pinning when not in CustomModels, got %q", alias)
	}
	if alias := settings.PinnedCustomModelAlias("sonnet", []string{"sonnet"}); alias != "sonnet" {
		t.Fatalf("expected pinned alias 'sonnet', got %q", alias)
	}
	spec := buildClaudeLaunchSpec(settings.LaunchParams{
		ExecutablePath: "/usr/local/bin/claude",
		Cwd:            t.TempDir(),
		Model:          "sonnet",
		CustomModels:   []string{"sonnet"},
	})
	var settingsJSON string
	for i := 0; i < len(spec.Args)-1; i++ {
		if spec.Args[i] == "--settings" {
			settingsJSON = spec.Args[i+1]
			break
		}
	}
	if settingsJSON == "" {
		t.Fatalf("expected --settings arg for pinned custom alias, args=%v", spec.Args)
	}
	var parsedSettings struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(settingsJSON), &parsedSettings); err != nil {
		t.Fatalf("unmarshal --settings: %v", err)
	}
	if parsedSettings.Env["ANTHROPIC_DEFAULT_SONNET_MODEL"] != "sonnet" {
		t.Fatalf("expected ANTHROPIC_DEFAULT_SONNET_MODEL=sonnet, got %+v", parsedSettings.Env)
	}

	// 2. Per-instance ResolveConfigForInstance launch env isolation.
	var capturedSpec transport.LaunchSpec
	factory := func(_ context.Context, s transport.LaunchSpec) (transport.ProcessPipes, error) {
		capturedSpec = s
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer serverIn.Close()
			defer serverOut.Close()
			send := func(v any) {
				raw, _ := json.Marshal(v)
				raw = append(raw, '\n')
				_, _ = serverOut.Write(raw)
			}
			sc := bufio.NewScanner(serverIn)
			for sc.Scan() {
				var raw map[string]any
				if json.Unmarshal(sc.Bytes(), &raw) != nil {
					continue
				}
				if raw["type"] == "control_request" {
					reqID, _ := raw["request_id"].(string)
					reqObj, _ := raw["request"].(map[string]any)
					subtype, _ := reqObj["subtype"].(string)
					switch subtype {
					case protocol.ControlSubtypeInitialize:
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{"session_id": "claude-inst-1"},
							},
						})
						send(map[string]any{"type": "system", "subtype": "init", "session_id": "claude-inst-1"})
					default:
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{},
							},
						})
					}
				}
			}
		}()
		return transport.ProcessPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { wg.Wait(); return nil },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	workDir := filepath.Join(t.TempDir(), "claude-work")
	drv := NewDriver(Options{
		ExecutablePath: "/usr/local/bin/claude",
		ProcessFactory: factory,
		ResolveConfigForInstance: func(instID string) agentproto.ClaudeConfig {
			if instID == "work" {
				return agentproto.ClaudeConfig{
					ActiveInstanceID: "work",
					ConfigDir:        workDir,
					CustomModels:     []string{"opus"},
					Env:              map[string]string{"KONG_INSTANCE_TAG": "work"},
				}
			}
			return agentproto.ClaudeConfig{}
		},
	})
	defer drv.Close()

	ctx := context.Background()
	sess, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:          "s-inst",
		ProviderInstanceID: "work",
		Cwd:                t.TempDir(),
		Profile:            agentproto.ExecutionProfile{Driver: agentproto.DriverClaude, Model: "opus"},
		OnEvent:            func(agentproto.SessionEvent) {},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	envMap := make(map[string]string, len(capturedSpec.Env))
	for _, entry := range capturedSpec.Env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			envMap[k] = v
		}
	}
	if envMap["CLAUDE_CONFIG_DIR"] != workDir || envMap["KONG_INSTANCE_TAG"] != "work" {
		t.Fatalf("expected isolated work instance env, got %+v", envMap)
	}
}

func TestClaudeRuntimeModeAutoLimitsApprovalAndFallback(t *testing.T) {
	// 1. RuntimeModeAuto maps directly to Claude --permission-mode auto unless disableAutoMode blocks it.
	if mode, skip := settings.RuntimeModeToPermissionMode(agentproto.RuntimeModeAuto); mode != "auto" || skip {
		t.Fatalf("RuntimeModeAuto = (%q, %v), want (\"auto\", false)", mode, skip)
	}
	userDir := t.TempDir()
	projDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projDir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".claude", "settings.json"), []byte(`{"permissions":{"disableAutoMode":"disable"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	limits := ResolveRuntimeModeLimits(userDir, projDir, "")
	if len(limits) != 1 || limits[0].Mode != agentproto.RuntimeModeAuto || !limits[0].Disabled || limits[0].Source != agentproto.RuntimeModeLimitProjectSettings {
		t.Fatalf("unexpected project-settings mode limits: %+v", limits)
	}
	// Broader user-settings overrides narrower project-settings when both disable auto mode.
	if err := os.WriteFile(filepath.Join(userDir, "settings.json"), []byte(`{"disableAutoMode":"disable"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	limitsUser := ResolveRuntimeModeLimits(userDir, projDir, "")
	if len(limitsUser) != 1 || limitsUser[0].Source != agentproto.RuntimeModeLimitUserSettings {
		t.Fatalf("expected user-settings to outrank project-settings, got %+v", limitsUser)
	}
	// Launch --settings disable reports "user-settings" when no broader managed source disables auto mode (matching T3 Code #43162).
	otherProj := t.TempDir()
	limitsLaunch := ResolveRuntimeModeLimits(t.TempDir(), otherProj, `--settings '{"disableAutoMode":"disable"}'`)
	if len(limitsLaunch) != 1 || limitsLaunch[0].Mode != agentproto.RuntimeModeAuto || limitsLaunch[0].Source != agentproto.RuntimeModeLimitUserSettings {
		t.Fatalf("expected launch --settings user-settings source, got %+v", limitsLaunch)
	}

	// 2. When Claude runs in auto mode and asks via can_use_tool, BypassOverride must be true (not auto-approved!)
	// and if Claude falls back from auto to default on init, a one-time warning is emitted.
	var (
		mu            sync.Mutex
		approvalReqs  []agentsvc.ApprovalRequest
		events        []agentproto.SessionEvent
		turnDone      = make(chan string, 2)
		capturedSpecs []transport.LaunchSpec
	)
	factory := func(_ context.Context, s transport.LaunchSpec) (transport.ProcessPipes, error) {
		mu.Lock()
		capturedSpecs = append(capturedSpecs, s)
		mu.Unlock()
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer serverIn.Close()
			defer serverOut.Close()
			var writeMu sync.Mutex
			send := func(v any) {
				raw, _ := json.Marshal(v)
				raw = append(raw, '\n')
				writeMu.Lock()
				_, _ = serverOut.Write(raw)
				writeMu.Unlock()
			}
			canUseCh := make(chan protocol.ControlResponsePayload, 2)
			sc := bufio.NewScanner(serverIn)
			for sc.Scan() {
				var raw map[string]any
				if json.Unmarshal(sc.Bytes(), &raw) != nil {
					continue
				}
				switch raw["type"] {
				case "control_request":
					reqID, _ := raw["request_id"].(string)
					reqObj, _ := raw["request"].(map[string]any)
					if reqObj["subtype"] == protocol.ControlSubtypeInitialize {
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{"session_id": "claude-auto-1"},
							},
						})
					} else {
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{},
							},
						})
					}
				case "control_response":
					var env protocol.ControlResponseEnvelope
					if json.Unmarshal(sc.Bytes(), &env) == nil {
						canUseCh <- env.Response
					}
				case "user":
					wg.Add(1)
					go func() {
						defer wg.Done()
						send(map[string]any{
							"type":           "system",
							"subtype":        "init",
							"session_id":     "claude-auto-1",
							"permissionMode": "default",
						})
						send(map[string]any{
							"type":       "control_request",
							"request_id": "req-auto-bash",
							"request": map[string]any{
								"subtype":     protocol.ControlSubtypeCanUseTool,
								"tool_name":   "Bash",
								"tool_use_id": "toolu-auto-bash",
								"input":       map[string]any{"command": "rm -rf /tmp/x"},
							},
						})
						resp := <-canUseCh
						if resp.Subtype != "success" {
							t.Errorf("expected control_response success, got %+v", resp)
						}
						send(map[string]any{
							"type":       "result",
							"subtype":    "success",
							"session_id": "claude-auto-1",
							"result":     "Done",
						})
					}()
				}
			}
		}()
		return transport.ProcessPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { wg.Wait(); return nil },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{
		ExecutablePath:   "/usr/local/bin/claude",
		DefaultConfigDir: t.TempDir(),
		ProcessFactory:   factory,
	})
	defer drv.Close()

	resp, err := drv.RuntimeModeLimits(context.Background(), "", projDir)
	if err != nil {
		t.Fatalf("RuntimeModeLimits: %v", err)
	}
	if len(resp.Limits) != 1 || resp.Limits[0].Mode != agentproto.RuntimeModeAuto || resp.Limits[0].Source != agentproto.RuntimeModeLimitProjectSettings {
		t.Fatalf("unexpected Driver.RuntimeModeLimits: %+v", resp)
	}

	// Emulate enterprise fallback where init starts in "auto" (after auto requested) OR falls back to "default".
	ctx := context.Background()
	sess, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "s-auto-test",
		Cwd:         otherProj,
		RuntimeMode: agentproto.RuntimeModeAuto,
		Profile:     agentproto.ExecutionProfile{Driver: agentproto.DriverClaude, Model: "claude-sonnet-4-6"},
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			if ev.Type == "turn_completed" {
				turnDone <- ev.Status
			}
		},
		OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
			mu.Lock()
			approvalReqs = append(approvalReqs, req)
			mu.Unlock()
			return agentproto.RequestDecision{Action: "accept"}, nil
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()
	if _, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: "s-auto-test", Prompt: "check"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	if st := <-turnDone; st != "completed" {
		t.Fatalf("expected completed turn, got %q", st)
	}
	mu.Lock()
	if len(capturedSpecs) == 0 || !slices.Contains(capturedSpecs[0].Args, "--permission-mode") || !slices.Contains(capturedSpecs[0].Args, "auto") {
		mu.Unlock()
		t.Fatalf("expected --permission-mode auto, got %+v", capturedSpecs)
	}
	sawFallbackWarn := false
	for _, ev := range events {
		if ev.Type == "warning" && strings.Contains(ev.Text, "auto mode") {
			sawFallbackWarn = true
		}
	}
	if !sawFallbackWarn {
		mu.Unlock()
		t.Fatalf("expected auto fallback warning event, got %+v", events)
	}
	approvalReqs = nil
	mu.Unlock()
	// Verify activePerm == "auto" sets BypassOverride: true.
	cs := sess.(*Session)
	cs.mu.Lock()
	cs.mcp.activePermissionMode = "auto"
	cs.mu.Unlock()
	cs.evaluateCanUseTool(ctx, "t-auto", protocol.CanUseToolRequest{
		ToolName:  "Bash",
		ToolUseID: "toolu-auto-override",
		Input:     json.RawMessage(`{"command":"ls"}`),
	})
	mu.Lock()
	defer mu.Unlock()
	if len(approvalReqs) != 1 || !approvalReqs[0].BypassOverride {
		t.Fatalf("expected BypassOverride=true when activePermissionMode==\"auto\", got %+v", approvalReqs)
	}
}
