package chat

import (
	"slices"
	"strings"
	"testing"
)

// The render log is always on, and its lines go to disk: a reply that streams
// in, or an agent that has shown nothing yet, must not write one for each time
// the window is built.
func TestRenderDiagnosticsOnlyTellChanges(t *testing.T) {
	host := newFakeChatHost()
	host.diagEnabled = true
	a := &Controller{Host: host}
	sv := &SessionView{}
	answer := &AgentRenderItem{Kind: "agentMessage"}
	draw := func(running bool) {
		a.RecordAgentTraceRenderDiag(AgentTraceDiagArgs{SessionID: "s", Sv: sv, TraceKey: "turn", Seg: AgentTurnSegment{TurnID: "turn", AnswerItem: answer}, Running: running})
	}
	draw(true)
	for range 50 {
		answer.Text += strings.Repeat("word ", 3)
		draw(true)
	}
	draw(false)
	if want := []string{"render/turn_trace", "render/turn_trace", "render/turn_trace"}; !slices.Equal(host.diags, want) {
		t.Errorf("a streamed answer wrote %d lines, want one for its start, its first text and its end", len(host.diags))
	}

	host.diags = nil
	for range 50 {
		a.recordAgentTurnSkippedDiag("s", sv, AgentTurnSegment{TurnID: "next"}, 1)
	}
	if len(host.diags) != 1 {
		t.Errorf("a turn without anything to show wrote %d lines for 50 drawings, want 1", len(host.diags))
	}
}
