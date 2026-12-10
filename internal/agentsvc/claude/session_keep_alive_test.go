package claude

import (
	"testing"

	"github.com/kilingzhang/claude-sdk-go/protocol"

	"kong/internal/agentproto"
)

// Claude Code 2.1.333+ heartbeats while a long wait is in progress. The heartbeat proves
// the request is alive, so it must satisfy the timer that interrupts an unanswered prompt.
func TestClaudeKeepAliveSatisfiesUnansweredTimer(t *testing.T) {
	fp := newAlignmentFakeProc()
	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
	})
	defer drv.Close()

	newStartedSession := func(t *testing.T) (*Session, *int) {
		t.Helper()
		emitted := 0
		s := &Session{
			driver:         drv,
			sessionID:      "sess-ka",
			nativeThreadID: "native-ka",
			onEvent:        func(agentproto.SessionEvent) { emitted++ },
		}
		s.mu.Lock()
		s.turn.activeTurnID = "turn-ka"
		s.turn.activePromptUUID = "cmd-ka"
		s.mu.Unlock()
		s.handleClaudeCommandLifecycle("cmd-ka", "started")
		if !unansweredTimerArmed(s) {
			t.Fatal("expected the unanswered timer to arm when the prompt starts")
		}
		return s, &emitted
	}

	t.Run("top-level heartbeat satisfies the timer", func(t *testing.T) {
		s, emitted := newStartedSession(t)
		s.handleSDKEvent(mustDecodeFrame(t, `{"type":"keep_alive","session_id":"native-ka"}`))
		if unansweredTimerArmed(s) {
			t.Fatal("expected the keep_alive heartbeat to stop the unanswered timer")
		}
		if *emitted != 0 {
			t.Fatalf("a heartbeat must not emit session events, got %d", *emitted)
		}
	})

	t.Run("nested heartbeat leaves the timer armed", func(t *testing.T) {
		s, _ := newStartedSession(t)
		s.handleSDKEvent(mustDecodeFrame(t, `{"type":"keep_alive","session_id":"native-ka","parent_tool_use_id":"toolu_1"}`))
		if !unansweredTimerArmed(s) {
			t.Fatal("expected a nested keep_alive heartbeat to leave the unanswered timer armed")
		}
		s.mu.Lock()
		s.stopUnansweredTimerLocked()
		s.mu.Unlock()
	})
}

func mustDecodeFrame(t *testing.T, line string) protocol.Event {
	t.Helper()
	ev, err := protocol.DecodeFrame([]byte(line))
	if err != nil {
		t.Fatalf("DecodeFrame(%s): %v", line, err)
	}
	return ev
}

func unansweredTimerArmed(s *Session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turn.unansweredTimer != nil
}
