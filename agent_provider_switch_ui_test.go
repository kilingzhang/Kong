package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	"testing"

	"kong/internal/agentsvc"
)

func TestAgentTimelineProviderSwitchCardRendersLocalized(t *testing.T) {
	_, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	_ = blkID
	tt.SetSize(1100, 740)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{
			ID: "u1", TurnID: "t1", Kind: "user", Text: "Plan the refactor", Completed: true, Status: "completed",
		},
		{
			ID: "a1", TurnID: "t1", Kind: "assistant", Text: "Here is the plan.", Completed: true, Status: "completed",
		},
		{
			ID: "sw1", TurnID: "t2", Kind: "scheduler_event", Completed: true, Status: "completed",
			SchedulerEvent: &agentproto.SchedulerEventMeta{
				Module:       "switch",
				EventKind:    agentproto.EventKindProviderSwitch,
				ReasonCode:   "full_thread_summary",
				FromPhase:    agentproto.EngineCodex,
				ToPhase:      agentproto.EngineClaude,
				ToSlot:       "claude-opus-4-6",
				TargetTurnID: "t2",
			},
		},
		{
			ID: "u2", TurnID: "t2", Kind: "user", Text: "Implement step 1", Completed: true, Status: "completed",
		},
		{
			ID: "a2", TurnID: "t2", Kind: "assistant", Text: "Done with step 1.", Completed: true, Status: "completed",
		},
	}
	sv.ContentSeq++

	// English locale check.
	a.prefs.Interface.Language = "en"
	tt.Frame()
	if !tt.HasText("Switched from Codex to Claude") {
		t.Fatalf("expected English provider_switch card title, texts=%v", tt.Texts())
	}
	if !tt.HasText("Carried conversation context") {
		t.Fatalf("expected English handoff strategy preview, texts=%v", tt.Texts())
	}
	if !tt.HasText("claude-opus-4-6") {
		t.Fatalf("expected target model badge on provider_switch card, texts=%v", tt.Texts())
	}

	// Live switch to Simplified Chinese + delta handoff card check.
	sv.Items[2].SchedulerEvent.ReasonCode = "delta_since_target_last_seen"
	sv.ContentSeq++
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if !tt.HasText("已从 Codex 切换至 Claude") {
		t.Fatalf("expected Chinese provider_switch card title, texts=%v", tt.Texts())
	}
	if !tt.HasText("已恢复原线程并同步最新进展") {
		t.Fatalf("expected Chinese delta handoff preview, texts=%v", tt.Texts())
	}
}
