package chat

import (
	"testing"
	"time"

	"kong/internal/agentproto"
	translationui "kong/internal/ui/chat/translation"
)

func agentDisplayTurnSettled(sv *SessionView, turn []AgentTurnSegment) bool {
	return agentDisplayTurnSettledMode(sv, turn, true)
}

func TestAgentDisplayTurnSettledTransientOverlaysAndDetailLoading(t *testing.T) {
	sv := NewAgentSessionView()
	user := &AgentRenderItem{
		ID:        "u1",
		TurnID:    "t1",
		Kind:      "user",
		Completed: true,
		Status:    "completed",
		Text:      "Explain this output",
	}
	trace := &AgentRenderItem{
		ID:        "tr1",
		TurnID:    "t1",
		Kind:      "command",
		Completed: true,
		Status:    "completed",
		Command:   "echo ok",
	}
	answer := &AgentRenderItem{
		ID:        "a1",
		TurnID:    "t1",
		Kind:      "assistant",
		Phase:     "final_answer",
		Completed: true,
		Status:    "completed",
		Text:      "Done.",
	}
	turn := []AgentTurnSegment{
		{TurnID: "t1", UserItem: user},
		{TurnID: "t1", TraceItems: []*AgentRenderItem{trace}, AnswerItem: answer},
	}

	if !agentDisplayTurnSettled(sv, turn) {
		t.Fatal("expected completed turn with no transient overlays or loading details to be settled")
	}

	answer.ExtensionOverlays = map[string]*agentproto.TurnItemOverlay{
		translationui.PluginID: {
			PluginID: translationui.PluginID,
			Kind:     "assistant_translation",
			Status:   "translating",
		},
	}
	if agentDisplayTurnSettled(sv, turn) {
		t.Fatal("expected turn with active translating overlay on answer to remain unsettled")
	}
	answer.ExtensionOverlays[translationui.PluginID].Status = "ready"
	if !agentDisplayTurnSettled(sv, turn) {
		t.Fatal("expected turn with ready translation overlay to be settled")
	}

	trace.ExtensionOverlays = map[string]*agentproto.TurnItemOverlay{
		translationui.PluginID: {
			PluginID: translationui.PluginID,
			Kind:     "reasoning_translation",
			Status:   "translating",
		},
	}
	if agentDisplayTurnSettled(sv, turn) {
		t.Fatal("expected turn with active translating overlay on trace item to remain unsettled")
	}
	trace.ExtensionOverlays = nil

	answer.DetailMeta.DetailLoading = true
	if agentDisplayTurnSettled(sv, turn) {
		t.Fatal("expected turn with answer DetailLoading to remain unsettled")
	}
	answer.DetailMeta.DetailLoading = false

	trace.DetailMeta.DetailLoading = true
	if agentDisplayTurnSettled(sv, turn) {
		t.Fatal("expected turn with trace item DetailLoading to remain unsettled")
	}
	trace.DetailMeta.DetailLoading = false
	if !agentDisplayTurnSettled(sv, turn) {
		t.Fatal("expected turn to settle again after DetailLoading clears")
	}
}

func TestAgentDisplayTurnSettledScopesCopyAndTraceGlint(t *testing.T) {
	sv := NewAgentSessionView()
	turn1 := []AgentTurnSegment{
		{
			TurnID:   "t1",
			UserItem: &AgentRenderItem{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "First prompt"},
		},
		{
			TurnID:     "t1",
			TraceItems: []*AgentRenderItem{{ID: "tr1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", Command: "pwd"}},
			AnswerItem: &AgentRenderItem{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "First answer"},
		},
	}
	turn2 := []AgentTurnSegment{
		{
			TurnID:   "t2",
			UserItem: &AgentRenderItem{ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed", Text: "Second prompt"},
		},
		{
			TurnID:     "t2",
			TraceItems: []*AgentRenderItem{{ID: "tr2", TurnID: "t2", Kind: "command", Completed: true, Status: "completed", Command: "ls"}},
			AnswerItem: &AgentRenderItem{ID: "a2", TurnID: "t2", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Second answer"},
		},
	}

	if !agentDisplayTurnSettled(sv, turn1) || !agentDisplayTurnSettled(sv, turn2) {
		t.Fatal("expected both turns initially settled")
	}

	sv.Disclosures.CopiedItemID = "a2"
	if !agentDisplayTurnSettled(sv, turn1) {
		t.Fatal("copy feedback on turn2 must not un-settle turn1")
	}
	if agentDisplayTurnSettled(sv, turn2) {
		t.Fatal("copy feedback on a2 must keep turn2 unsettled")
	}

	sv.Disclosures.CopiedItemID = ""
	sv.Disclosures.TraceCompletedAt = map[string]time.Time{"t2-1": time.Now()}
	if !agentDisplayTurnSettled(sv, turn1) {
		t.Fatal("trace completion glint on turn2 must not un-settle turn1")
	}
	if agentDisplayTurnSettled(sv, turn2) {
		t.Fatal("trace completion glint on turn2 must keep turn2 unsettled")
	}

	// Long unmeasured user prompt settles when requireUserMsgMeasured=false (off-screen collapse pass).
	turn1[0].UserItem.Text = "A long unmeasured user prompt " + "more words to trigger measurement candidate check in trace segments"
	if !agentDisplayTurnSettledMode(sv, turn1, false) {
		t.Fatal("expected unmeasured turn to settle when requireUserMsgMeasured is false")
	}
}
