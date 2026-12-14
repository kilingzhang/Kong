package chat

import "testing"

// TestTurnRestartsFollowSegments checks when work inside a turn restarts its
// clock, on both the plain scan and the cached one a long timeline uses.
func TestTurnRestartsFollowSegments(t *testing.T) {
	at := func(s int) int64 { return int64(1_000_000_000 + s*1000) }
	user := &AgentRenderItem{ID: "u1", Kind: "user", TurnID: "t1", SentAtMs: at(0)}
	// A steer before the turn produced anything stays inside the turn's own
	// span, as T3 Code folds it.
	early := &AgentRenderItem{ID: "s0", Kind: "user", Phase: "steer", TurnID: "t1", SentAtMs: at(1)}
	// A progress note kept inside the work, as Claude and ACP agents write
	// them, is not an answer.
	note := &AgentRenderItem{ID: "n1", Kind: "assistant", TurnID: "t1", Text: "Let me look at the config.", Completed: true, Status: "completed", StartedAtMs: at(2), CompletedAtMs: at(3)}
	cmd := &AgentRenderItem{ID: "c1", Kind: "command", TurnID: "t1", Completed: true, Status: "completed", StartedAtMs: at(4), CompletedAtMs: at(9)}
	answer := &AgentRenderItem{ID: "a1", Kind: "assistant", Phase: "final_answer", TurnID: "t1", Text: "It reads the old path.", Completed: true, Status: "completed", StartedAtMs: at(10), CompletedAtMs: at(12)}
	// A steer after output starts its own span.
	late := &AgentRenderItem{ID: "s1", Kind: "user", Phase: "steer", TurnID: "t1", SentAtMs: at(20)}
	cmd2 := &AgentRenderItem{ID: "c2", Kind: "command", TurnID: "t1", Completed: true, Status: "completed", StartedAtMs: at(22), CompletedAtMs: at(30)}

	cases := []struct {
		name  string
		items []*AgentRenderItem
		atMs  int64
		want  int64
	}{
		{"an early steer is not a restart", []*AgentRenderItem{user, early, note, cmd}, at(8), 0},
		{"a progress note is not a restart", []*AgentRenderItem{user, note, cmd}, at(8), 0},
		{"an answer restarts", []*AgentRenderItem{user, note, cmd, answer}, at(15), at(12)},
		{"a later steer restarts", []*AgentRenderItem{user, note, cmd, answer, late, cmd2}, at(25), at(20)},
	}
	for _, tc := range cases {
		for _, cached := range []bool{false, true} {
			sv := &SessionView{}
			sv.Items = tc.items
			if cached {
				sv.ContentSeq = 1
			}
			if got := agentTurnRestartBeforeMs(sv, "t1", tc.atMs); got != tc.want {
				t.Errorf("%s (cached %v): restart = %d, want %d", tc.name, cached, got, tc.want)
			}
		}
	}
}
