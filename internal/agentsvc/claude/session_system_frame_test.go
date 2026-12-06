//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/transport"
)

func TestClaudeTaskStartedAndProgressT3Alignment(t *testing.T) {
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
		SessionID:   "sess-task-filter",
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

	turnID, err := ps.StartTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "run checks"})
	if err != nil {
		t.Fatalf("StartTurn failed: %v", err)
	}

	// 1. Subagent foreground local_bash task_started/task_progress with an unknown tool_use_id
	// must NOT insert toolUseToTaskID, start a tail, or emit command_output_delta.
	fp.emit(map[string]any{
		"type":            "system",
		"subtype":         "task_started",
		"task_id":         "sub-bash-task-1",
		"tool_use_id":     "toolu_sub_bash_unknown",
		"task_type":       "local_bash",
		"is_backgrounded": false,
		"session_id":      "native-task-filter-1",
	})
	fp.emit(map[string]any{
		"type":        "system",
		"subtype":     "task_progress",
		"task_id":     "sub-bash-task-1",
		"tool_use_id": "toolu_sub_bash_unknown",
		"description": "LEAKED_SUBAGENT_BASH_PROGRESS",
	})

	// 2. Main-session Bash tool_use followed by task_started starts a task tail, records
	// ignoredTaskIds so task_progress NEVER emits command_output_delta, and stops tail on tool_result.
	fp.emit(map[string]any{
		"type": "assistant",
		"uuid": "asst-main-bash-1",
		"message": map[string]any{
			"id":    "msg-main-bash-1",
			"model": "claude-opus-4-6",
			"content": []map[string]any{
				{"type": "tool_use", "id": "toolu_main_bash_1", "name": "Bash", "input": map[string]any{"command": "echo hi"}},
			},
		},
	})
	fp.emit(map[string]any{
		"type":            "system",
		"subtype":         "task_started",
		"task_id":         "main-bash-task-1",
		"tool_use_id":     "toolu_main_bash_1",
		"task_type":       "local_bash",
		"is_backgrounded": false,
		"session_id":      "native-task-filter-1",
	})
	fp.emit(map[string]any{
		"type":        "system",
		"subtype":     "task_progress",
		"task_id":     "main-bash-task-1",
		"tool_use_id": "toolu_main_bash_1",
		"description": "MAIN_PROGRESS_MUST_NOT_EMIT",
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cs.mu.Lock()
		hasTail := cs.tasks.taskTails["toolu_main_bash_1"] != nil
		ignored := cs.tasks.ignoredTaskIds["main-bash-task-1"] && cs.tasks.ignoredTaskIds["sub-bash-task-1"]
		_, subTailExists := cs.tasks.taskTails["toolu_sub_bash_unknown"]
		_, subMapped := cs.tasks.toolUseToTaskID["toolu_sub_bash_unknown"]
		cs.mu.Unlock()
		if subTailExists || subMapped {
			t.Fatalf("subagent local_bash polluted parent state: subTail=%v subMapped=%v", subTailExists, subMapped)
		}
		if hasTail && ignored {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Complete main Bash tool_use; its tail must stop. Start a second Bash and an MCP tool
	// without tool_result and verify turn completion settles both leftover tools before turn_completed.
	fp.emit(map[string]any{
		"type": "user",
		"message": map[string]any{
			"content": []map[string]any{
				{"type": "tool_result", "tool_use_id": "toolu_main_bash_1", "content": "hi"},
			},
		},
	})
	fp.emit(map[string]any{
		"type": "assistant",
		"uuid": "asst-leftover-1",
		"message": map[string]any{
			"id":    "msg-leftover-1",
			"model": "claude-opus-4-6",
			"content": []map[string]any{
				{"type": "tool_use", "id": "toolu_leftover_bash", "name": "Bash", "input": map[string]any{"command": "sleep 5"}},
				{"type": "tool_use", "id": "toolu_leftover_mcp", "name": "mcp__demo__ping", "input": map[string]any{}},
			},
		},
	})
	fp.emit(map[string]any{
		"type":    "result",
		"subtype": "error_during_execution",
		"errors":  []string{"boom"},
	})

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := false
		for _, ev := range events {
			if ev.Type == "turn_completed" && ev.TurnID == turnID {
				done = true
				break
			}
		}
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	turnEndIdx := -1
	settledByID := make(map[string]string)
	settledIdxByID := make(map[string]int)
	for idx, ev := range events {
		if ev.Type == "command_output_delta" {
			t.Fatalf("unexpected command_output_delta from task_progress or unknown tool: %+v", ev)
		}
		if ev.Type == "item_completed" {
			settledByID[ev.ItemID] = ev.Status
			settledIdxByID[ev.ItemID] = idx
		}
		if ev.Type == "turn_completed" && ev.TurnID == turnID {
			turnEndIdx = idx
		}
	}
	if turnEndIdx < 0 {
		t.Fatal("expected turn_completed event")
	}
	for _, id := range []string{"toolu_leftover_bash", "toolu_leftover_mcp"} {
		if settledByID[id] != "failed" {
			t.Fatalf("expected leftover tool %s settled as failed on failed turn end, got %q", id, settledByID[id])
		}
		if settledIdxByID[id] > turnEndIdx {
			t.Fatalf("expected leftover tool %s settled before turn_completed (%d > %d)", id, settledIdxByID[id], turnEndIdx)
		}
	}
}

func TestClaudeSubagentForegroundBashTailsToChildSessionAndStops(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("CLAUDE_CODE_TMPDIR", tmp)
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

	proj, _, err := svc.AddProject("SubBashTail", tmp)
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
	if _, _, err := svc.StartTurnWithOptions(ctx, rootSess.ID, "Run subagent bash", agentproto.TurnOptions{Engine: agentproto.EngineClaude}); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 2*time.Second, "process pipe", func() bool {
		fp.mu.Lock()
		defer fp.mu.Unlock()
		return fp.outW != nil
	})
	const nativeID = "native-sub-bash-1"
	fp.emit(map[string]any{"type": "system", "subtype": "init", "session_id": nativeID})
	fp.emit(map[string]any{
		"type":          "system",
		"subtype":       "task_started",
		"task_id":       "sub-1",
		"tool_use_id":   "toolu_sub_1",
		"session_id":    nativeID,
		"task_type":     "local_agent",
		"subagent_type": "Explore",
		"description":   "Run subagent command",
	})
	var subSess agentproto.Session
	waitForCondition(t, 3*time.Second, "subagent child session", func() bool {
		for _, s := range svc.Index().Sessions {
			if s.ProviderSubagent != nil && s.ProviderSubagent.SubagentID == "claude:sub-1" {
				subSess = s
				return true
			}
		}
		return false
	})

	fp.emit(map[string]any{
		"type":               "assistant",
		"uuid":               "sub-asst-bash-1",
		"parent_tool_use_id": "toolu_sub_1",
		"message": map[string]any{
			"id":    "sub-msg-bash-1",
			"model": "claude-haiku-4-5",
			"content": []map[string]any{
				{"type": "tool_use", "id": "sub-bash-1", "name": "Bash", "input": map[string]any{"command": "echo child"}},
			},
		},
	})
	waitForCondition(t, 3*time.Second, "subagent bash item started", func() bool {
		h, _ := svc.HydrateSession(ctx, subSess.ID)
		return len(h.Turns) > 0 && len(h.Turns[0].Items) >= 2
	})

	taskOutRoot := filepath.Join(tmp, fmt.Sprintf("claude-%d", os.Getuid()), "proj", nativeID, "tasks")
	if err := os.MkdirAll(taskOutRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskOutRoot, "sub-bash-task.output"), []byte("SUBAGENT_LIVE_STDOUT\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fp.emit(map[string]any{
		"type":            "system",
		"subtype":         "task_started",
		"task_id":         "sub-bash-task",
		"tool_use_id":     "sub-bash-1",
		"session_id":      nativeID,
		"task_type":       "local_bash",
		"is_backgrounded": false,
	})

	waitForCondition(t, 3*time.Second, "live subagent bash delta on child session", func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, ev := range events {
			if ev.Type == "command_output_delta" && ev.SessionID == subSess.ID && ev.ItemID == "sub-bash-1" && strings.Contains(ev.Delta, "SUBAGENT_LIVE_STDOUT") {
				return true
			}
		}
		return false
	})

	fp.emit(map[string]any{
		"type":               "user",
		"parent_tool_use_id": "toolu_sub_1",
		"message": map[string]any{
			"content": []map[string]any{
				{"type": "tool_result", "tool_use_id": "sub-bash-1", "content": "SUBAGENT_LIVE_STDOUT"},
			},
		},
	})
	waitForCondition(t, 3*time.Second, "subagent bash tool_result stops tail", func() bool {
		var csRaw *Session
		drv.mu.RLock()
		for cand := range drv.sessions {
			if cand != nil && cand.sessionID == rootSess.ID {
				csRaw = cand
				break
			}
		}
		drv.mu.RUnlock()
		if csRaw == nil {
			return false
		}
		csRaw.mu.Lock()
		defer csRaw.mu.Unlock()
		return csRaw.tasks.taskTails["sub-bash-1"] == nil
	})

	mu.Lock()
	for _, ev := range events {
		if ev.Type == "command_output_delta" && ev.SessionID == rootSess.ID && ev.ItemID == "sub-bash-1" {
			mu.Unlock()
			t.Fatalf("subagent foreground bash delta leaked onto root session: %+v", ev)
		}
	}
	mu.Unlock()
}

func TestClaudeExitSettlesLeftoverInFlightToolsAndBackgroundTaskItemIDs(t *testing.T) {
	var (
		mu     sync.Mutex
		events []agentproto.SessionEvent
	)
	fp := newAlignmentFakeProc()
	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
	})
	defer drv.Close()

	ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:   "sess-exit-leftover",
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

	cs.mu.Lock()
	cs.tasks.activeBgTasks = map[string]string{
		"bg-z":     "second",
		"bg-a":     "first",
		"bg-agent": "subagent",
	}
	cs.tasks.subagents = map[string]*claudeSubagentRecord{"bg-agent": {taskID: "bg-agent"}}
	cs.tasks.toolUseToTaskID = map[string]string{
		"toolu_z":     "bg-z",
		"toolu_a":     "bg-a",
		"toolu_agent": "bg-agent",
	}
	cs.mu.Unlock()

	if got := cs.BackgroundTaskItemIDs(); !slices.Equal(got, []string{"toolu_a", "toolu_z"}) {
		t.Fatalf("BackgroundTaskItemIDs = %v, want [toolu_a toolu_z]", got)
	}

	turnID, err := ps.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{Prompt: "interrupt on close"})
	if err != nil {
		t.Fatalf("StartTurn failed: %v", err)
	}
	fp.emit(map[string]any{
		"type": "assistant",
		"uuid": "asst-exit-1",
		"message": map[string]any{
			"id":    "msg-exit-1",
			"model": "claude-opus-4-6",
			"content": []map[string]any{
				{"type": "tool_use", "id": "toolu_exit_1", "name": "Bash", "input": map[string]any{"command": "sleep 10"}},
			},
		},
	})
	waitForCondition(t, 2*time.Second, "tool registered in flight", func() bool {
		cs.mu.Lock()
		defer cs.mu.Unlock()
		_, ok := cs.tasks.inFlightTools["toolu_exit_1"]
		return ok
	})

	if err := ps.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	waitForCondition(t, 2*time.Second, "turn_completed after close", func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, ev := range events {
			if ev.Type == "turn_completed" && ev.TurnID == turnID {
				return true
			}
		}
		return false
	})

	mu.Lock()
	defer mu.Unlock()
	settledIdx, turnEndIdx := -1, -1
	var settledStatus string
	for idx, ev := range events {
		if ev.Type == "item_completed" && ev.ItemID == "toolu_exit_1" {
			settledIdx = idx
			settledStatus = ev.Status
		}
		if ev.Type == "turn_completed" && ev.TurnID == turnID {
			turnEndIdx = idx
		}
	}
	if settledIdx < 0 || turnEndIdx < 0 || settledIdx > turnEndIdx || settledStatus != "interrupted" {
		t.Fatalf("expected leftover tool settled as interrupted before turn_completed: settledIdx=%d turnEndIdx=%d status=%q", settledIdx, turnEndIdx, settledStatus)
	}
}

func TestClaudeTaskProgressUpdatesBgActivityWithoutLeakingDelta(t *testing.T) {
	var (
		mu     sync.Mutex
		events []agentproto.SessionEvent
	)
	s := &Session{
		sessionID:      "sess-bg-progress-note",
		nativeThreadID: "native-bg-progress",
		onEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	}
	s.tasks.activeBgTasks = map[string]string{"bg-1": "sleep 30"}
	s.tasks.bgTaskStalledSinceMs = time.Now().Add(-time.Minute).UnixMilli()
	s.tasks.bgTaskStall = &agentproto.SessionStallState{Kind: agentproto.StallKindSilentOutput, ItemID: "toolu_bg_1"}
	s.tasks.toolUseToTaskID = map[string]string{"toolu_bg_1": "bg-1"}
	s.tasks.inFlightTools = map[string]inFlightClaudeTool{
		"toolu_todo": {ToolName: "TodoWrite", RawInput: json.RawMessage(`{}`)},
	}

	s.handleTaskProgressFrame("turn-2", "native-bg-progress", protocol.TaskProgressFrame{
		TaskID:      "bg-1",
		ToolUseID:   "toolu_bg_1",
		Description: "still working",
	})
	s.handleTaskProgressFrame("turn-2", "native-bg-progress", protocol.TaskProgressFrame{
		TaskID:      "unknown-task",
		Description: "unknown task output",
	})

	if sinceMs, stall := s.BackgroundTaskStallState(); sinceMs != 0 || stall != nil {
		t.Fatalf("expected background stall cleared by task_progress, got sinceMs=%d stall=%+v", sinceMs, stall)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, ev := range events {
		if ev.Type == "command_output_delta" {
			t.Fatalf("expected zero command_output_delta from task_progress, got %+v", ev)
		}
	}
	_ = transport.TaskOutputRoot
}
