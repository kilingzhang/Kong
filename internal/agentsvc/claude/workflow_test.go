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

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/transport"
	"kong/internal/agentsvc"
)

type wfTestFakeProc struct {
	mu      sync.Mutex
	outW    *io.PipeWriter
	inR     *io.PipeReader
	errW    *io.PipeWriter
	written []string
}

func (f *wfTestFakeProc) factory(_ context.Context, _ transport.LaunchSpec) (transport.ProcessPipes, error) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	f.mu.Lock()
	f.outW = outW
	f.inR = inR
	f.errW = errW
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
				if req.Subtype == protocol.ControlSubtypeInitialize {
					respPayload = map[string]any{"session_id": "claude-wf-sess-1"}
				} else if req.Subtype == protocol.ControlSubtypeMCPServerStatus {
					respPayload = map[string]any{"mcpServers": []map[string]any{}}
				}
				f.emit(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "success",
						"request_id": env.RequestID,
						"response":   respPayload,
					},
				})
			}
		}
	}()

	return transport.ProcessPipes{
		PID:    88888,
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

func (f *wfTestFakeProc) emit(v any) {
	b, _ := json.Marshal(v)
	f.mu.Lock()
	w := f.outW
	f.mu.Unlock()
	if w != nil {
		_, _ = w.Write(append(b, '\n'))
	}
}

func (f *wfTestFakeProc) closeOut() {
	f.mu.Lock()
	w := f.outW
	inR := f.inR
	errW := f.errW
	f.mu.Unlock()
	if inR != nil {
		_ = inR.Close()
	}
	if w != nil {
		_ = w.Close()
	}
	if errW != nil {
		_ = errW.Close()
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestClaudeWorkflowRunHandlesAndSettleHelpers(t *testing.T) {
	rawWF := json.RawMessage(`{"taskType":"local_workflow","runId":"run-1","transcriptDir":"/tmp/tx","scriptPath":"/tmp/s.js"}`)
	handles := protocol.ParseWorkflowRunHandles(rawWF)
	if handles == nil || handles.RunID != "run-1" || handles.TranscriptDir != "/tmp/tx" || handles.ScriptPath != "/tmp/s.js" {
		t.Fatalf("unexpected ParseWorkflowRunHandles result: %+v", handles)
	}
	if protocol.ParseWorkflowRunHandles(json.RawMessage(`{"taskType":"local_agent","runId":"r"}`)) != nil {
		t.Fatal("non-workflow taskType must return nil RunHandles")
	}

	if !protocol.IsSubagentAsyncLaunchAck(json.RawMessage(`{"isAsync":true,"status":"async_launched"}`), nil) {
		t.Fatal("expected isAsync launch ACK detection")
	}
	if !protocol.IsSubagentAsyncLaunchAck(nil, json.RawMessage(`"Async agent launched successfully. agentId: a1"`)) {
		t.Fatal("expected async launch text detection")
	}
	resumeAck := json.RawMessage(`{"success":true,"message":"Resuming agent a44c0ed","resumedAgentId":"a44c0ed810da9e4f3"}`)
	if !protocol.IsSubagentAsyncLaunchAck(resumeAck, nil) {
		t.Fatal("expected SendMessage resume ACK detection")
	}
	if !protocol.IsSubagentAsyncLaunchAck(nil, json.RawMessage(`"{\"success\":true,\"message\":\"Resuming agent a44c0ed\"}"`)) {
		t.Fatal("expected text-encoded SendMessage resume ACK detection")
	}
	if protocol.ToolResultSettlesSubagent(false, resumeAck, nil) {
		t.Fatal("SendMessage resume ACK must not settle subagent")
	}
	if protocol.ToolResultSettlesSubagent(false, rawWF, nil) {
		t.Fatal("local_workflow handle ACK must not settle subagent")
	}
	if protocol.ToolResultSettlesSubagent(false, json.RawMessage(`{"status":"async_launched"}`), nil) {
		t.Fatal("async_launched ACK must not settle subagent")
	}
	if !protocol.ToolResultSettlesSubagent(false, nil, json.RawMessage(`"Final subagent answer."`)) {
		t.Fatal("synchronous final text must settle subagent")
	}
	if !protocol.ToolResultSettlesSubagent(true, json.RawMessage(`{"status":"async_launched"}`), nil) {
		t.Fatal("error tool_result must always settle subagent")
	}
}

func TestClaudeWorkflowLifecycleTranscriptsAndGuards(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "claude-cfg")
	txDir := filepath.Join(cfgDir, "projects", "demo", "run-wf-1", "subagents")
	if err := os.MkdirAll(txDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secretPath := filepath.Join(tmp, "secret-outside.txt")
	if err := os.WriteFile(secretPath, []byte(`{"type":"assistant","uuid":"evil-1","message":{"content":[{"type":"text","text":"SECRET_SHOULD_NOT_ESCAPE"}]}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Symlink escape inside transcriptDir pointing outside CLAUDE_CONFIG_DIR/projects.
	if err := os.Symlink(secretPath, filepath.Join(txDir, "agent-evil1.jsonl")); err != nil {
		t.Fatal(err)
	}
	// Contained transcript inside CLAUDE_CONFIG_DIR/projects.
	goodTxPath := filepath.Join(txDir, "agent-scan1.jsonl")
	goodLines := strings.Join([]string{
		`{"type":"assistant","uuid":"m-1","timestamp":"2026-11-27T10:00:00Z","message":{"id":"msg1","model":"claude-haiku-4-5","effort":"low","content":[{"type":"thinking","thinking":"Scanning modules"},{"type":"tool_use","id":"mtool-1","name":"Bash","input":{"command":"ls -la"}}]}}`,
		`{"type":"user","uuid":"m-2","timestamp":"2026-11-27T10:00:01Z","message":{"content":[{"type":"tool_result","tool_use_id":"mtool-1","content":"ok"}]}}`,
		`{"type":"assistant","uuid":"m-3","timestamp":"2026-11-27T10:00:02Z","message":{"id":"msg2","model":"claude-haiku-4-5","stop_reason":"end_turn","content":[{"type":"text","text":"Scanner completed cleanly."}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(goodTxPath, []byte(goodLines), 0o644); err != nil {
		t.Fatal(err)
	}

	var (
		mu     sync.Mutex
		events []agentproto.SessionEvent
	)
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	fp := &wfTestFakeProc{}
	drv := NewDriver(Options{
		Service:          svc,
		ExecutablePath:   "/fake/claude",
		DefaultConfigDir: cfgDir,
		BaseEnv:          []string{"PATH=/usr/bin:/bin", "CLAUDE_CONFIG_DIR=" + cfgDir},
		ProcessFactory:   fp.factory,
	})
	svc.RegisterDriver(drv)

	proj, _, err := svc.AddProject("WorkflowDemo", tmp)
	if err != nil {
		t.Fatal(err)
	}
	rootSess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Root Claude",
		Engine:    agentproto.EngineClaude,
		Model:     "claude-sonnet-4-6",
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	_, turnID, err := svc.StartTurnWithOptions(ctx, rootSess.ID, "Run security audit workflow", agentproto.TurnOptions{
		Engine: agentproto.EngineClaude,
		Model:  "claude-sonnet-4-6",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Wait for factory process pipe to be bound.
	waitForCondition(t, 2*time.Second, "process start", func() bool {
		fp.mu.Lock()
		defer fp.mu.Unlock()
		return fp.outW != nil
	})

	fp.emit(map[string]any{"type": "system", "subtype": "init", "session_id": "claude-wf-sess-1"})
	// 1. Agent tool_use must NOT emit mcp_tool item_started.
	fp.emit(map[string]any{
		"type": "assistant",
		"uuid": "root-asst-1",
		"message": map[string]any{
			"id":    "root-msg-1",
			"model": "claude-sonnet-4-6",
			"content": []map[string]any{{
				"type":  "tool_use",
				"id":    "toolu_agent_wf",
				"name":  "Agent",
				"input": map[string]any{"description": "Security Audit", "prompt": "const a = 1;"},
			}},
		},
	})
	// 2. task_started local_workflow creates coordinator session with workflow_script opening item.
	fp.emit(map[string]any{
		"type":          "system",
		"subtype":       "task_started",
		"task_id":       "wf-task-1",
		"tool_use_id":   "toolu_agent_wf",
		"session_id":    "claude-wf-sess-1",
		"task_type":     "local_workflow",
		"workflow_name": "Security Audit",
		"description":   "Security Audit",
		"prompt":        "await run('scan');",
	})
	// 3. Tool result with RunHandles must attach handles and NOT emit mcp_tool item_completed.
	fp.emit(map[string]any{
		"type": "user",
		"message": map[string]any{
			"content": []map[string]any{{
				"type":        "tool_result",
				"tool_use_id": "toolu_agent_wf",
				"content":     `{"taskType":"local_workflow"}`,
			}},
		},
		"tool_use_result": map[string]any{
			"taskType":      "local_workflow",
			"runId":         "run-wf-1",
			"transcriptDir": txDir,
			"scriptPath":    filepath.Join(txDir, "workflow.js"),
		},
	})
	// 4. task_progress with structured phase & agents (contained scan1 + symlink-escaped evil1).
	now := time.Now().UnixMilli()
	phaseIdx := 0
	fp.emit(map[string]any{
		"type":        "system",
		"subtype":     "task_progress",
		"task_id":     "wf-task-1",
		"tool_use_id": "toolu_agent_wf",
		"workflow_progress": []map[string]any{
			{"type": "workflow_phase", "index": 0, "title": "Discovery"},
			{"type": "workflow_agent", "index": 0, "phaseIndex": phaseIdx, "agentId": "scan1", "label": "Scanner", "state": "running", "startedAt": now},
			{"type": "workflow_agent", "index": 1, "phaseIndex": phaseIdx, "agentId": "evil1", "label": "Escaped", "state": "running", "startedAt": now},
		},
	})

	var coordSess, scanMemberSess, evilMemberSess agentproto.Session
	waitForCondition(t, 4*time.Second, "coordinator and member sessions", func() bool {
		snap := svc.Index()
		coordSess = agentproto.Session{}
		scanMemberSess = agentproto.Session{}
		evilMemberSess = agentproto.Session{}
		for _, s := range snap.Sessions {
			if s.ProviderSubagent == nil {
				continue
			}
			if s.ProviderSubagent.SubagentID == "claude:wf-task-1" {
				coordSess = s
			} else if s.ProviderSubagent.TaskType == "workflow_member" && s.Title == "Scanner" {
				scanMemberSess = s
			} else if s.ProviderSubagent.TaskType == "workflow_member" && s.Title == "Escaped" {
				evilMemberSess = s
			}
		}
		return coordSess.ID != "" && scanMemberSess.ID != "" && evilMemberSess.ID != ""
	})

	if coordSess.ProviderSubagent.TaskType != "local_workflow" || !strings.HasPrefix(coordSess.Title, "Workflow · Security Audit") {
		t.Fatalf("unexpected coordinator session meta: %+v", coordSess)
	}
	coordHyd, err := svc.HydrateSession(ctx, coordSess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(coordHyd.Turns) == 0 || len(coordHyd.Turns[0].Items) == 0 || coordHyd.Turns[0].Items[0].Source != "workflow_script" {
		t.Fatalf("expected coordinator opening workflow_script item, got %+v", coordHyd.Turns)
	}

	// Verify Scanner child transcript projected cleanly while symlink-escaped Evil did not leak.
	waitForCondition(t, 3*time.Second, "scanner transcript hydration", func() bool {
		h, hErr := svc.HydrateSession(ctx, scanMemberSess.ID)
		return hErr == nil && len(h.Turns) > 0 && len(h.Turns[0].Items) >= 4
	})
	scanHyd, _ := svc.HydrateSession(ctx, scanMemberSess.ID)
	var kinds []string
	var sawScannerReply bool
	for _, it := range scanHyd.Turns[0].Items {
		kinds = append(kinds, it.Kind)
		if it.Kind == "assistant" && strings.Contains(it.Text, "Scanner completed cleanly.") {
			sawScannerReply = true
		}
	}
	if !sawScannerReply || len(kinds) < 4 {
		t.Fatalf("expected chronological transcript items (user/thought/command/assistant), got kinds=%v items=%+v", kinds, scanHyd.Turns[0].Items)
	}
	evilHyd, _ := svc.HydrateSession(ctx, evilMemberSess.ID)
	for _, turn := range evilHyd.Turns {
		for _, it := range turn.Items {
			if strings.Contains(it.Text, "SECRET_SHOULD_NOT_ESCAPE") {
				t.Fatal("symlink-escaped transcript outside CLAUDE_CONFIG_DIR/projects was read!")
			}
		}
	}

	// 5. StopTask -> failed notification becomes interrupted + cancels running members + finishes root turn cleanly.
	go func() {
		time.Sleep(30 * time.Millisecond)
		fp.emit(map[string]any{
			"type":        "system",
			"subtype":     "task_notification",
			"task_id":     "wf-task-1",
			"tool_use_id": "toolu_agent_wf",
			"status":      "failed",
			"summary":     "Stopped during discovery",
			"usage":       map[string]any{"total_tokens": 4200, "tool_uses": 7, "duration_ms": 1500},
		})
	}()
	if err := svc.ProviderTaskStop(ctx, agentproto.DriverClaude, rootSess.ID, "wf-task-1"); err != nil {
		t.Fatalf("ProviderTaskStop: %v", err)
	}

	// 6. Late task_progress attempting to flip member/coordinator back to running must be ignored.
	fp.emit(map[string]any{
		"type":        "system",
		"subtype":     "task_progress",
		"task_id":     "wf-task-1",
		"tool_use_id": "toolu_agent_wf",
		"workflow_progress": []map[string]any{
			{"type": "workflow_agent", "index": 0, "phaseIndex": phaseIdx, "agentId": "scan1", "label": "Scanner", "state": "running", "startedAt": now},
		},
	})
	fp.emit(map[string]any{
		"type":       "result",
		"subtype":    "success",
		"session_id": "claude-wf-sess-1",
	})

	waitForCondition(t, 3*time.Second, "root turn completion and interrupted workflow", func() bool {
		cs, _, ok := svc.FindSession(coordSess.ID)
		return ok && cs.ProviderSubagent != nil && cs.ProviderSubagent.Status == agentproto.SubagentStatusInterrupted
	})
	finalCoord, _, _ := svc.FindSession(coordSess.ID)
	if finalCoord.ProviderSubagent.Workflow == nil || finalCoord.ProviderSubagent.Workflow.TotalTokens != 4200 {
		t.Fatalf("expected workflow aggregate usage persisted on coordinator, got %+v", finalCoord.ProviderSubagent.Workflow)
	}
	if len(finalCoord.ProviderSubagent.Workflow.Agents) != 2 || finalCoord.ProviderSubagent.Workflow.Agents[0].State != "cancelled" {
		t.Fatalf("expected running workflow members settled as cancelled, got %+v", finalCoord.ProviderSubagent.Workflow)
	}

	// Ensure no Agent mcp_tool items were emitted on root timeline.
	mu.Lock()
	defer mu.Unlock()
	for _, ev := range events {
		if (ev.Type == "item_started" || ev.Type == "item_completed") && ev.ItemID == "toolu_agent_wf" {
			t.Fatalf("Agent tool_use leaked onto timeline as mcp_tool event: %+v", ev)
		}
		_ = turnID
	}
}

func TestClaudeWorkflowProcessExitSettlesAndOrdinarySubagentRouting(t *testing.T) {
	tmp := t.TempDir()
	var (
		mu     sync.Mutex
		events []agentproto.SessionEvent
	)
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	fp := &wfTestFakeProc{}
	drv := NewDriver(Options{
		Service:          svc,
		ExecutablePath:   "/fake/claude",
		DefaultConfigDir: filepath.Join(tmp, "cfg"),
		ProcessFactory:   fp.factory,
	})
	svc.RegisterDriver(drv)

	proj, _, err := svc.AddProject("SubRouteDemo", tmp)
	if err != nil {
		t.Fatal(err)
	}
	rootSess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Root",
		Engine:    agentproto.EngineClaude,
		Model:     "claude-sonnet-4-6",
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if _, _, err := svc.StartTurnWithOptions(ctx, rootSess.ID, "Run helper agent", agentproto.TurnOptions{Engine: agentproto.EngineClaude}); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 2*time.Second, "process pipe", func() bool {
		fp.mu.Lock()
		defer fp.mu.Unlock()
		return fp.outW != nil
	})
	fp.emit(map[string]any{"type": "system", "subtype": "init", "session_id": "claude-sub-1"})

	// Start registered local_agent.
	fp.emit(map[string]any{
		"type":          "system",
		"subtype":       "task_started",
		"task_id":       "sub-1",
		"tool_use_id":   "toolu_sub_1",
		"session_id":    "claude-sub-1",
		"task_type":     "local_agent",
		"subagent_type": "Explore",
		"description":   "Inspect handlers",
		"prompt":        "Find route handlers",
	})
	var subSess agentproto.Session
	waitForCondition(t, 3*time.Second, "ordinary subagent child session", func() bool {
		for _, s := range svc.Index().Sessions {
			if s.ProviderSubagent != nil && s.ProviderSubagent.SubagentID == "claude:sub-1" {
				subSess = s
				return true
			}
		}
		return false
	})

	// ParentToolUseID frames for registered subagent route to child session transcript.
	fp.emit(map[string]any{
		"type":               "assistant",
		"uuid":               "sub-asst-u1",
		"parent_tool_use_id": "toolu_sub_1",
		"message": map[string]any{
			"id":    "sub-msg-1",
			"model": "claude-haiku-4-5",
			"content": []map[string]any{
				{"type": "tool_use", "id": "sub-bash-1", "name": "Bash", "input": map[string]any{"command": "pwd"}},
				{"type": "text", "text": "Checking working directory"},
			},
		},
	})
	fp.emit(map[string]any{
		"type":               "user",
		"parent_tool_use_id": "toolu_sub_1",
		"message": map[string]any{
			"content": []map[string]any{
				{"type": "tool_result", "tool_use_id": "sub-bash-1", "content": "/tmp"},
			},
		},
	})
	// Unregistered parent_tool_use_id preserves legacy command_output_delta fallback.
	fp.emit(map[string]any{
		"type":               "assistant",
		"parent_tool_use_id": "unregistered-tool",
		"message": map[string]any{
			"content": []map[string]any{{"type": "text", "text": "LEGACY_DELTA"}},
		},
	})

	waitForCondition(t, 3*time.Second, "child transcript and legacy fallback delta", func() bool {
		h, _ := svc.HydrateSession(ctx, subSess.ID)
		hasChild := len(h.Turns) > 0 && len(h.Turns[0].Items) >= 3
		mu.Lock()
		var hasDelta bool
		for _, ev := range events {
			if ev.Type == "command_output_delta" && ev.ItemID == "unregistered-tool" && strings.Contains(ev.Delta, "LEGACY_DELTA") {
				hasDelta = true
				break
			}
		}
		mu.Unlock()
		return hasChild && hasDelta
	})

	// Unexpected process exit must settle active sub-1 as failed.
	fp.closeOut()
	waitForCondition(t, 3*time.Second, "unexpected exit settles active subagent as failed", func() bool {
		cur, _, ok := svc.FindSession(subSess.ID)
		return ok && cur.ProviderSubagent != nil && cur.ProviderSubagent.Status == agentproto.SubagentStatusFailed
	})
}
