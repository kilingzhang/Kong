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
	s.procState.idlePinStartedAt = time.Now().Add(-(protocol.DefaultMaxIdlePinDuration + time.Minute))

	// With proc nil, onIdleTimeout is a no-op; verify clearing logic directly via forceClearStaleBgTask
	// and verify idlePinStartedAt cap condition matches DefaultMaxIdlePinDuration.
	if time.Since(s.procState.idlePinStartedAt) < protocol.DefaultMaxIdlePinDuration {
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
