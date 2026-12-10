package main

import (
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	chat "kong/internal/ui/chat"
)

func TestGoalCompletionFooterRendersSummaryMarkdown(t *testing.T) {
	_, a, tt, _, sess, _ := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	tt.SetSize(1280, 900)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Goal = &agentproto.GoalState{
		Status: "complete", Objective: "Ship goal summary rendering",
		UsedTurns: 1, TimeUsedSeconds: 46,
	}
	detail := "Summary: **Alpha token** `beta token`\n- gamma token\nEvidence: **Delta token** `epsilon token`"
	items := []*chat.AgentRenderItem{
		{ID: "u-goal-md", TurnID: "t-goal-md", Kind: "user", Completed: true, Status: "completed", Text: "Finish it"},
		{
			ID: "se-goal-md", TurnID: "t-goal-md", Kind: "scheduler_event", Completed: true, Status: "completed",
			Text: "Goal completed", Output: detail,
			SchedulerEvent: &agentproto.SchedulerEventMeta{
				EventKind: "goal_completed", Title: "Goal completed", Detail: detail,
			},
		},
		{ID: "a-goal-md", TurnID: "t-goal-md", Kind: "assistant", Completed: true, Status: "completed", Text: "Done."},
	}
	sv.Items = items
	for _, it := range items {
		sv.IndexRenderItem(it)
	}
	sv.Disclosures.ExpandedTools = map[string]bool{
		"session-goal-completion-" + sess.ID: true,
	}
	sv.ContentSeq++
	tt.Frame()

	assertMarkdownRendered(t, tt,
		[]string{"**Alpha token**", "`beta token`", "**Delta token**", "`epsilon token`"},
		[]string{"Alpha token", "beta token", "gamma token", "Delta token", "epsilon token"},
	)
	saveSchedulingRenderSnapshot(t, tt, "goal-summary-markdown-footer")
}

func TestGoalObjectiveRendersMarkdown(t *testing.T) {
	_, a, tt, _, sess, _ := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	tt.SetSize(1280, 900)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Goal = &agentproto.GoalState{
		Status: "active", Objective: "Ship **Alpha token** with `beta token`",
	}
	sv.ContentSeq++
	tt.Frame()

	assertMarkdownRendered(t, tt,
		[]string{"**Alpha token**", "`beta token`"},
		[]string{"Alpha token", "beta token"},
	)
	saveSchedulingRenderSnapshot(t, tt, "goal-objective-markdown")
}

func TestGoalCompletedSchedulerCardRendersSummaryMarkdown(t *testing.T) {
	_, a, tt, _, sess, _ := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	tt.SetSize(1280, 900)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Goal = &agentproto.GoalState{Status: "active", Objective: "Render scheduler goal event"}
	detail := "Summary: **Zeta token** `eta token`\nEvidence: **Theta token** `iota token`"
	item := &chat.AgentRenderItem{
		ID: "se-sched-md", TurnID: "t-sched-md", Kind: "scheduler_event", Completed: true, Status: "completed",
		Text: "Goal completed", Output: detail,
		SchedulerEvent: &agentproto.SchedulerEventMeta{
			EventKind: "goal_completed", Title: "Goal completed", Detail: detail,
		},
	}
	items := []*chat.AgentRenderItem{
		{ID: "u-sched-md", TurnID: "t-sched-md", Kind: "user", Completed: true, Status: "completed", Text: "Finish it"},
		item,
		{ID: "a-sched-md", TurnID: "t-sched-md", Kind: "assistant", Completed: true, Status: "completed", Text: "Done."},
	}
	sv.Items = items
	for _, it := range items {
		sv.IndexRenderItem(it)
	}
	sv.Disclosures.ExpandedTools = map[string]bool{item.ID: true}
	sv.ContentSeq++
	tt.Frame()

	assertMarkdownRendered(t, tt,
		[]string{"**Zeta token**", "`eta token`", "**Theta token**", "`iota token`"},
		[]string{"Zeta token", "eta token", "Theta token", "iota token"},
	)
	saveSchedulingRenderSnapshot(t, tt, "goal-summary-markdown-scheduler-card")
}

func assertMarkdownRendered(t *testing.T, tt interface {
	Frame()
	HasText(string) bool
	Texts() []string
}, raw, rendered []string) {
	t.Helper()
	tt.Frame()
	for _, s := range raw {
		if tt.HasText(s) {
			t.Fatalf("raw Markdown %q still shows; texts=%v", s, tt.Texts())
		}
	}
	for _, s := range rendered {
		if !tt.HasText(s) {
			t.Fatalf("rendered Markdown %q is missing; texts=%v", s, tt.Texts())
		}
	}
}
