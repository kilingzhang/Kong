//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"sync"
	"testing"
	"time"
)

func TestAutonomousWakeupTurnAfterBackgroundTaskCompletion(t *testing.T) {
	ctx := context.Background()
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

	ps, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "sess-wakeup-1",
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
	cs := ps.(*Session)

	// 1. User Turn 1 launches a background bash task and finishes with a result frame.
	turn1ID, err := cs.StartTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "run gateway test"})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	fp.emit(map[string]any{
		"type":            "system",
		"subtype":         "task_started",
		"task_id":         "bg-video-1",
		"tool_use_id":     "toolu_bg_video_1",
		"task_type":       "local_bash",
		"is_backgrounded": true,
		"description":     "run gateway video test",
	})
	fp.emit(map[string]any{
		"type":    "result",
		"subtype": "success",
		"result":  "I'll report back when the video is done.",
	})

	waitUntil := func(cond func() bool, msg string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal(msg)
	}

	waitUntil(func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, ev := range events {
			if ev.Type == "turn_completed" && ev.TurnID == turn1ID {
				return true
			}
		}
		return false
	}, "expected turn 1 turn_completed")

	if cs.RunningBackgroundTaskCount() != 1 {
		t.Fatalf("expected RunningBackgroundTaskCount=1 after turn 1, got %d", cs.RunningBackgroundTaskCount())
	}

	// 2. Background task finishes -> RunningBackgroundTaskCount drops to 0, wakeup pending arms.
	fp.emit(map[string]any{
		"type":        "system",
		"subtype":     "task_notification",
		"task_id":     "bg-video-1",
		"tool_use_id": "toolu_bg_video_1",
		"status":      "completed",
		"summary":     "video done",
	})
	waitUntil(func() bool {
		return cs.RunningBackgroundTaskCount() == 0 && cs.HasPendingBackgroundWakeup()
	}, "expected RunningBackgroundTaskCount=0 and HasPendingBackgroundWakeup=true after task_notification")

	// 3. Claude wakes up autonomously (without StartTurn) and streams text + thinking + result.
	fp.emit(map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id":    "msg_wakeup_1",
				"model": "claude-opus-5-5",
			},
		},
	})
	fp.emit(map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type":          "content_block_start",
			"index":         0,
			"content_block": map[string]any{"type": "text", "text": ""},
		},
	})
	fp.emit(map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type":  "content_block_delta",
			"index": 0,
			"delta": map[string]any{"type": "text_delta", "text": "The gateway test is done."},
		},
	})
	fp.emit(map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type":  "content_block_stop",
			"index": 0,
		},
	})
	fp.emit(map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type":          "content_block_start",
			"index":         1,
			"content_block": map[string]any{"type": "thinking", "thinking": ""},
		},
	})
	fp.emit(map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type":  "content_block_delta",
			"index": 1,
			"delta": map[string]any{"type": "thinking_delta", "thinking": "Tracing three problems"},
		},
	})

	var turn2ID string
	waitUntil(func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, ev := range events {
			if ev.Type == "reasoning_text_delta" && ev.Delta == "Tracing three problems" {
				turn2ID = ev.TurnID
				return true
			}
		}
		return false
	}, "expected reasoning_text_delta from autonomous wakeup")

	if turn2ID == "" || turn2ID == turn1ID {
		t.Fatalf("expected distinct non-empty autonomous wakeup turnID, got %q (turn1=%q)", turn2ID, turn1ID)
	}
	if cs.HasPendingBackgroundWakeup() {
		t.Fatal("expected HasPendingBackgroundWakeup=false once autonomous wakeup turn started")
	}

	// Verify InterruptTurn during the autonomous wakeup sends control_request interrupt.
	fp.afterControl = func(subtype string, _ json.RawMessage) {
		if subtype == protocol.ControlSubtypeInterrupt {
			fp.emit(map[string]any{
				"type":            "result",
				"subtype":         "error_during_execution",
				"is_error":        true,
				"terminal_reason": "aborted_streaming",
			})
		}
	}
	if err := cs.InterruptTurn(ctx, turn2ID); err != nil {
		t.Fatalf("InterruptTurn during autonomous wakeup: %v", err)
	}

	var sawInterrupt bool
	for _, rawLine := range fp.writtenFrames() {
		var msg map[string]any
		if json.Unmarshal([]byte(rawLine), &msg) == nil && msg["type"] == "control_request" {
			if req, _ := msg["request"].(map[string]any); req["subtype"] == protocol.ControlSubtypeInterrupt {
				sawInterrupt = true
			}
		}
	}
	if !sawInterrupt {
		t.Fatal("expected InterruptTurn during autonomous wakeup to send control_request interrupt")
	}

	mu.Lock()
	defer mu.Unlock()
	turn2StartIdx := -1
	agentDeltaIdx := -1
	turn2EndIdx := -1
	var sawWakeupPendingBgEvent bool
	for i, ev := range events {
		if ev.Type == "background_tasks_changed" && ev.BackgroundTaskCount == 0 && ev.BackgroundWakeupPending {
			sawWakeupPendingBgEvent = true
		}
		if ev.Type == "turn_started" && ev.TurnID == turn2ID && turn2StartIdx < 0 {
			turn2StartIdx = i
		}
		if ev.Type == "agent_delta" && ev.Delta == "The gateway test is done." {
			if ev.TurnID != turn2ID {
				t.Fatalf("expected agent_delta TurnID=%q, got %q", turn2ID, ev.TurnID)
			}
			agentDeltaIdx = i
		}
		if ev.Type == "turn_completed" && ev.TurnID == turn2ID {
			turn2EndIdx = i
		}
	}
	if !sawWakeupPendingBgEvent {
		t.Fatalf("expected background_tasks_changed(0, wakeupPending=true), got events=%+v", events)
	}
	if turn2StartIdx < 0 || agentDeltaIdx < 0 || turn2StartIdx > agentDeltaIdx {
		t.Fatalf("expected turn_started (%d) before agent_delta (%d)", turn2StartIdx, agentDeltaIdx)
	}
	if turn2EndIdx < 0 || turn2EndIdx < agentDeltaIdx {
		t.Fatalf("expected turn_completed (%d) after agent_delta (%d)", turn2EndIdx, agentDeltaIdx)
	}
}

func TestPendingBackgroundWakeupGraceExpiryAndSubagentIsolation(t *testing.T) {
	prevGrace := claudeOutOfTurnWakeupGrace
	claudeOutOfTurnWakeupGrace = 80 * time.Millisecond
	t.Cleanup(func() { claudeOutOfTurnWakeupGrace = prevGrace })

	ctx := context.Background()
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

	ps, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "sess-wakeup-grace",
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
	cs := ps.(*Session)

	// Subagent frames arriving while idle must NOT start an autonomous root turn.
	fp.emit(map[string]any{
		"type":               "assistant",
		"parent_tool_use_id": "toolu-bg-subagent",
		"message": map[string]any{
			"id":      "msg_sub_1",
			"model":   "claude-sonnet-4-6",
			"content": []map[string]any{{"type": "text", "text": "subagent progress"}},
		},
	})
	time.Sleep(40 * time.Millisecond)
	mu.Lock()
	for _, ev := range events {
		if ev.Type == "turn_started" {
			mu.Unlock()
			t.Fatalf("subagent assistant frame must not open autonomous root turn: %+v", ev)
		}
	}
	mu.Unlock()

	// Background task finishes with no subsequent wakeup -> grace expires and clears wakeupPending.
	fp.emit(map[string]any{
		"type":            "system",
		"subtype":         "task_started",
		"task_id":         "bg-silent-1",
		"task_type":       "local_bash",
		"is_backgrounded": true,
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && cs.RunningBackgroundTaskCount() != 1 {
		time.Sleep(10 * time.Millisecond)
	}
	fp.emit(map[string]any{
		"type":    "system",
		"subtype": "task_notification",
		"task_id": "bg-silent-1",
		"status":  "completed",
	})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !cs.HasPendingBackgroundWakeup() {
		time.Sleep(10 * time.Millisecond)
	}
	if !cs.HasPendingBackgroundWakeup() {
		t.Fatal("expected HasPendingBackgroundWakeup=true immediately after task_notification")
	}

	// Wait for grace window to expire cleanly.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && cs.HasPendingBackgroundWakeup() {
		time.Sleep(10 * time.Millisecond)
	}
	if cs.HasPendingBackgroundWakeup() {
		t.Fatal("expected HasPendingBackgroundWakeup=false after grace expiry")
	}
	deadline = time.Now().Add(1 * time.Second)
	sawCleared := false
	for time.Now().Before(deadline) {
		mu.Lock()
		for _, ev := range events {
			if ev.Type == "background_tasks_changed" && ev.BackgroundTaskCount == 0 && !ev.BackgroundWakeupPending {
				sawCleared = true
				break
			}
		}
		mu.Unlock()
		if sawCleared {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !sawCleared {
		t.Fatalf("expected background_tasks_changed(0, wakeupPending=false) after grace expiry, got %+v", events)
	}
}
