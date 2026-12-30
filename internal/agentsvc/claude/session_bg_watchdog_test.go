//go:build !ios && !android

package claude

import (
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/resourcediag"
	"sync"
	"testing"
	"time"
)

// The limit on a background task's whole run used to stop it in the middle of
// a wait the user had chosen.
func TestClaudeBackgroundTaskOutlivesItsLimitWhileTheUserWaits(t *testing.T) {
	now := time.Now()
	started := now.Add(-40 * time.Minute)
	s := &Session{sessionID: "sess-long-wait"}
	s.tasks.activeBgTasks = map[string]string{"bg": "train.py"}
	s.tasks.bgTaskStartedAt = map[string]time.Time{"bg": started}
	t.Cleanup(func() {
		s.mu.Lock()
		s.stopBgWatchdogLocked()
		s.mu.Unlock()
	})
	if !s.ExtendBackgroundTasks(now, 2*time.Hour) {
		t.Fatal("expected the wait to be taken")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	wake, ok := s.bgTaskDeadlineLocked("bg", now, 10*time.Minute, 45*time.Minute, true)
	if !ok || wake != 2*time.Hour {
		t.Fatalf("the next check comes after %v (%v), want the end of the wait", wake, ok)
	}
	end := now.Add(2 * time.Hour)
	wake, ok = s.bgTaskDeadlineLocked("bg", end, 10*time.Minute, 45*time.Minute, false)
	if !ok || wake != 15*time.Minute {
		t.Fatalf("after the wait the task stops in %v (%v), want 15m to answer the warning", wake, ok)
	}
}

// A bot's background task is warned about when silent, and never stopped, neither
// for its silence nor for how long it runs.
func TestClaudeBackgroundTaskOfABotIsNeverStopped(t *testing.T) {
	for _, never := range []bool{true, false} {
		now := time.Now()
		s := &Session{sessionID: "sess-bot", neverTimesOut: never}
		s.tasks.activeBgTasks = map[string]string{"bg": "train.py"}
		s.tasks.bgTaskStartedAt = map[string]time.Time{"bg": now.Add(-24 * time.Hour)}
		s.tasks.bgTaskLastActivityAt = map[string]time.Time{"bg": now.Add(-23 * time.Hour)}
		s.mu.Lock()
		s.tasks.bgWatchdogGen = 7
		s.mu.Unlock()
		s.onBgWatchdogTick(7)
		s.mu.Lock()
		running, warned := len(s.tasks.activeBgTasks) == 1, s.tasks.bgTaskStall != nil
		noStopAhead := s.tasks.bgWatchdogTimer == nil
		s.stopBgWatchdogLocked()
		s.mu.Unlock()
		if running != never {
			t.Errorf("never times out %v: still running %v after a silent day", never, running)
		}
		if never && (!warned || !noStopAhead) {
			t.Errorf("a bot's silent task: warned %v, no stop ahead %v", warned, noStopAhead)
		}
	}
}

func TestClaudeBackgroundTaskWatchdogWarnsSnoozesAndAutoStops(t *testing.T) {
	if claudeDetachedTaskMaxDuration != 45*time.Minute {
		t.Fatalf("claudeDetachedTaskMaxDuration = %v, want 45m", claudeDetachedTaskMaxDuration)
	}
	_, defaultTimeout, _ := agentsvc.DetachedStallPolicy(resourcediag.SessionActivity{}, false)
	if defaultTimeout != 45*time.Minute {
		t.Fatalf("DetachedStallPolicy default timeout = %v, want 45m", defaultTimeout)
	}

	prevMax := claudeDetachedTaskMaxDuration
	prevPolicy := claudeDetachedStallPolicyFn
	claudeDetachedTaskMaxDuration = 400 * time.Millisecond
	claudeDetachedStallPolicyFn = func(resourcediag.SessionActivity, bool) (time.Duration, time.Duration, string) {
		return 40 * time.Millisecond, 150 * time.Millisecond, agentproto.StallKindSilentOutput
	}
	t.Cleanup(func() {
		claudeDetachedTaskMaxDuration = prevMax
		claudeDetachedStallPolicyFn = prevPolicy
	})

	var mu sync.Mutex
	var events []agentproto.SessionEvent
	s := &Session{
		sessionID:      "sess-claude-bg-watchdog",
		nativeThreadID: "native-claude-bg-1",
		onEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	}
	t.Cleanup(func() {
		s.mu.Lock()
		s.stopBgWatchdogLocked()
		s.mu.Unlock()
	})

	// Seed a background task while session is idle (turn finished).
	s.handleTaskStartedFrame("turn-1", "native-claude-bg-1", protocol.TaskStartedFrame{
		TaskID:         "bg-task-1",
		TaskType:       "local_bash",
		Description:    "go test ./...",
		IsBackgrounded: true,
	})
	if s.RunningBackgroundTaskCount() != 1 {
		t.Fatalf("expected 1 running bg task, got %d", s.RunningBackgroundTaskCount())
	}

	// Wait for stall warning to trigger.
	deadline := time.Now().Add(2 * time.Second)
	var warned bool
	for time.Now().Before(deadline) {
		sinceMs, stall := s.BackgroundTaskStallState()
		if sinceMs > 0 && stall != nil {
			warned = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !warned {
		t.Fatal("expected Claude background task watchdog to emit stall warning")
	}

	// Extending clears stall warning immediately.
	if !s.ExtendBackgroundTasks(time.Now(), 80*time.Millisecond) {
		t.Fatal("expected ExtendBackgroundTasks to return true")
	}
	if sinceMs, stall := s.BackgroundTaskStallState(); sinceMs != 0 || stall != nil {
		t.Fatalf("expected ExtendBackgroundTasks to clear stall state, got (%d, %+v)", sinceMs, stall)
	}

	// Eventually watchdog hits timeout/maxDuration and clears the orphaned background task.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if s.RunningBackgroundTaskCount() == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := s.RunningBackgroundTaskCount(); got != 0 {
		t.Fatalf("expected Claude background task watchdog to clear stale task, still have %d", got)
	}

	mu.Lock()
	var sawZero bool
	for _, ev := range events {
		if ev.Type == "background_tasks_changed" && ev.BackgroundTaskCount == 0 {
			sawZero = true
		}
	}
	mu.Unlock()
	if !sawZero {
		t.Fatalf("expected background_tasks_changed count=0 event, got %+v", events)
	}
}

func TestClaudeIdleTimeoutCapsNativeBgPin(t *testing.T) {
	var mu sync.Mutex
	var events []agentproto.SessionEvent
	s := &Session{
		sessionID:      "sess-claude-idle-cap",
		nativeThreadID: "native-claude-idle-1",
		driver:         &Driver{idleTimeout: 50 * time.Millisecond},
		onEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	}
	s.tasks.activeBgTasks = map[string]string{"bg-stuck": "stuck job"}
	s.idleReaper().SetPinStartedAt(time.Now().Add(-(protocol.DefaultMaxIdlePinDuration + time.Minute)))

	// With proc nil, IdleServiceReaper closes as a no-op; verify clearing logic directly via forceClearStaleBgTask
	// and verify idlePinStartedAt cap condition matches DefaultMaxIdlePinDuration.
	if time.Since(s.idleReaper().PinStartedAt()) < protocol.DefaultMaxIdlePinDuration {
		t.Fatal("expected idle pin age to exceed DefaultMaxIdlePinDuration")
	}
	s.forceClearStaleBgTask("bg-stuck", "native-claude-idle-1")
	if s.RunningBackgroundTaskCount() != 0 {
		t.Fatalf("expected stale bg task cleared, got %d", s.RunningBackgroundTaskCount())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) == 0 || events[len(events)-1].Type != "background_tasks_changed" || events[len(events)-1].BackgroundTaskCount != 0 {
		t.Fatalf("expected background_tasks_changed(0), got %+v", events)
	}
}

func TestClaudeBackgroundTaskItemIDNamesStalledThenEarliestCommand(t *testing.T) {
	prevPolicy := claudeDetachedStallPolicyFn
	claudeDetachedStallPolicyFn = func(resourcediag.SessionActivity, bool) (time.Duration, time.Duration, string) {
		return 40 * time.Millisecond, time.Hour, agentproto.StallKindSilentOutput
	}
	t.Cleanup(func() { claudeDetachedStallPolicyFn = prevPolicy })

	s := &Session{
		sessionID:      "sess-claude-bg-item",
		nativeThreadID: "native-claude-bg-item",
		onEvent:        func(agentproto.SessionEvent) {},
	}
	t.Cleanup(func() {
		s.mu.Lock()
		s.stopBgWatchdogLocked()
		s.mu.Unlock()
	})
	startCommand := func(taskID, toolUseID string) {
		s.handleTaskStartedFrame("turn-1", "native-claude-bg-item", protocol.TaskStartedFrame{
			TaskID: taskID, ToolUseID: toolUseID, TaskType: "local_bash", IsBackgrounded: true,
		})
	}

	startCommand("bg-early", "toolu_early")
	startCommand("bg-late", "toolu_late")
	// A background subagent maps to a tool_use ID too, but it has no command step.
	s.mu.Lock()
	s.tasks.activeBgTasks["bg-agent"] = "helper"
	s.tasks.subagents = map[string]*claudeSubagentRecord{"bg-agent": {taskID: "bg-agent"}}
	s.tasks.toolUseToTaskID["toolu_agent"] = "bg-agent"
	s.mu.Unlock()

	// Without a stall the earliest started command wins.
	if got := s.BackgroundTaskItemID(); got != "toolu_early" {
		t.Fatalf("BackgroundTaskItemID before stall = %q, want toolu_early", got)
	}

	// Fresh output on the first command leaves the second as the stalled task.
	time.Sleep(5 * time.Millisecond)
	s.noteBgTaskActivity("bg-early", time.Now())
	deadline := time.Now().Add(2 * time.Second)
	var stall *agentproto.SessionStallState
	for time.Now().Before(deadline) {
		if _, st := s.BackgroundTaskStallState(); st != nil {
			stall = st
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if stall == nil {
		t.Fatal("expected the second background command to stall")
	}
	if stall.ItemID != "toolu_late" {
		t.Fatalf("stall ItemID = %q, want toolu_late", stall.ItemID)
	}
	if got := s.BackgroundTaskItemID(); got != "toolu_late" {
		t.Fatalf("BackgroundTaskItemID while stalled = %q, want toolu_late", got)
	}

	// Extending clears the stall, so the earliest started command is named again.
	if !s.ExtendBackgroundTasks(time.Now(), time.Hour) {
		t.Fatal("expected ExtendBackgroundTasks to return true")
	}
	if got := s.BackgroundTaskItemID(); got != "toolu_early" {
		t.Fatalf("BackgroundTaskItemID after extend = %q, want toolu_early", got)
	}

	s.mu.Lock()
	s.tasks.activeBgTasks = nil
	s.mu.Unlock()
	if got := s.BackgroundTaskItemID(); got != "" {
		t.Fatalf("BackgroundTaskItemID without tasks = %q, want empty", got)
	}
}
