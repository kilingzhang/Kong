package chat

import (
	"testing"

	"kong/internal/agentproto"
	translationui "kong/internal/ui/chat/translation"
)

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
