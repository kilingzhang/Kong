//go:build !ios && !android

package claude

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kilingzhang/claude-sdk-go/protocol"
)

// A background task that a subagent launched has its notice delivered to that subagent, so
// it is never main-thread wake evidence, whichever frame reports its end first (T3 Code #50390).
func TestSubagentOwnedBackgroundTaskNeverWakesRoot(t *testing.T) {
	fp := newAlignmentFakeProc()
	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
	})
	defer drv.Close()

	newIdleSession := func(t *testing.T) *Session {
		t.Helper()
		cs := &Session{
			driver:         drv,
			sessionID:      "sess-owned-root",
			nativeThreadID: "native-owned-root",
		}
		t.Cleanup(func() {
			cs.mu.Lock()
			cs.clearBackgroundTasksLocked()
			cs.mu.Unlock()
		})
		return cs
	}
	startOwned := mustDecodeFrame(t, `{"type":"system","subtype":"task_started","task_id":"bg-owned","tool_use_id":"toolu_bg_owned","task_type":"local_bash","description":"git log -5","is_backgrounded":true,"parent_task_id":"task-agent-1","owned_by_subagent":true}`)
	startRoot := mustDecodeFrame(t, `{"type":"system","subtype":"task_started","task_id":"bg-root","tool_use_id":"toolu_bg_root","task_type":"local_bash","description":"make test","is_backgrounded":true}`)
	ownedLevelEntry := `{"task_id":"bg-owned","task_type":"local_bash","parent_task_id":"task-agent-1"}`
	rootLevelEntry := `{"task_id":"bg-root","task_type":"local_bash"}`
	level := func(t *testing.T, entries ...string) protocol.Event {
		t.Helper()
		return mustDecodeFrame(t, fmt.Sprintf(`{"type":"system","subtype":"background_tasks_changed","tasks":[%s]}`, strings.Join(entries, ",")))
	}
	notify := func(t *testing.T, taskID, toolUseID, extra string) protocol.Event {
		t.Helper()
		return mustDecodeFrame(t, fmt.Sprintf(`{"type":"system","subtype":"task_notification","task_id":%q,"tool_use_id":%q,"status":"completed"%s}`, taskID, toolUseID, extra))
	}
	assertNoWake := func(t *testing.T, cs *Session) {
		t.Helper()
		if cs.HasPendingBackgroundWakeup() {
			t.Fatal("a subagent-owned task must not arm a main-thread wake")
		}
	}
	heldWakes := func(cs *Session) map[string]bool {
		cs.mu.Lock()
		defer cs.mu.Unlock()
		held := make(map[string]bool, len(cs.tasks.heldWakeNotifications))
		for tid := range cs.tasks.heldWakeNotifications {
			held[tid] = true
		}
		return held
	}

	t.Run("notice then level while idle", func(t *testing.T) {
		cs := newIdleSession(t)
		cs.handleSystemEvent(startOwned)
		cs.handleSystemEvent(level(t, ownedLevelEntry))
		cs.handleSystemEvent(notify(t, "bg-owned", "toolu_bg_owned", `,"owned_by_subagent":true`))
		assertNoWake(t, cs)
		cs.handleSystemEvent(level(t))
		assertNoWake(t, cs)
		if cs.RunningBackgroundTaskCount() != 0 {
			t.Fatal("expected the finished task to leave the background set")
		}
	})

	t.Run("level then notice while idle", func(t *testing.T) {
		cs := newIdleSession(t)
		cs.handleSystemEvent(startOwned)
		cs.handleSystemEvent(level(t, ownedLevelEntry))
		cs.handleSystemEvent(level(t))
		assertNoWake(t, cs)
		cs.handleSystemEvent(notify(t, "bg-owned", "toolu_bg_owned", `,"owned_by_subagent":true`))
		assertNoWake(t, cs)
	})

	t.Run("ownership learned at launch covers an unmarked notice", func(t *testing.T) {
		cs := newIdleSession(t)
		cs.handleSystemEvent(startOwned)
		cs.handleSystemEvent(level(t, `{"task_id":"bg-owned","task_type":"local_bash"}`))
		cs.handleSystemEvent(notify(t, "bg-owned", "toolu_bg_owned", ""))
		assertNoWake(t, cs)
		cs.handleSystemEvent(level(t))
		assertNoWake(t, cs)
	})

	t.Run("main-thread task still wakes the root", func(t *testing.T) {
		cs := newIdleSession(t)
		cs.handleSystemEvent(startRoot)
		cs.handleSystemEvent(level(t, rootLevelEntry))
		cs.handleSystemEvent(notify(t, "bg-root", "toolu_bg_root", ""))
		if !cs.HasPendingBackgroundWakeup() {
			t.Fatal("expected a finished main-thread task to arm the wake")
		}
	})

	t.Run("main-thread task leaving a mixed level still wakes the root", func(t *testing.T) {
		cs := newIdleSession(t)
		cs.handleSystemEvent(level(t, rootLevelEntry, ownedLevelEntry))
		cs.handleSystemEvent(level(t, rootLevelEntry))
		assertNoWake(t, cs)
		cs.handleSystemEvent(level(t))
		if !cs.HasPendingBackgroundWakeup() {
			t.Fatal("expected the main-thread task leaving the level to arm the wake")
		}
	})

	t.Run("held wake for an active turn", func(t *testing.T) {
		cs := newIdleSession(t)
		cs.mu.Lock()
		cs.turn.activeTurnID = "turn-owned"
		cs.mu.Unlock()
		cs.handleSystemEvent(startOwned)
		cs.handleSystemEvent(notify(t, "bg-owned", "toolu_bg_owned", `,"owned_by_subagent":true`))
		if held := heldWakes(cs); len(held) != 0 {
			t.Fatalf("a subagent-owned notice must not be held as wake evidence, got %v", held)
		}

		cs.mu.Lock()
		cs.turn.activeTurnID = "turn-root"
		cs.mu.Unlock()
		cs.handleSystemEvent(startRoot)
		cs.handleSystemEvent(notify(t, "bg-root", "toolu_bg_root", ""))
		if held := heldWakes(cs); len(held) != 1 || !held["bg-root"] {
			t.Fatalf("expected the main-thread notice to be held as wake evidence, got %v", held)
		}
	})
}
