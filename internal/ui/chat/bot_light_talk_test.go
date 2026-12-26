package chat

import (
	"testing"

	"kong/internal/agentproto"
)

// A bot answers light talk without a turn. The app shows the message once,
// below the last turn, and stops waiting.
func TestLightTalkShowsOnceAndLeavesTheChatIdle(t *testing.T) {
	for _, eventFirst := range []bool{true, false} {
		ctrl, _ := newTestChatController(newFakeChatHost())
		idle := agentproto.Session{ID: "sess-1", ProjectID: "proj-1", Status: "idle"}
		ctrl.State.Index = agentproto.IndexSnapshot{Sessions: []agentproto.Session{idle}}
		sv := ctrl.State.EnsureSessionView("sess-1")
		sv.Disclosures.TurnCompletedAtMs = map[string]int64{"t1": 5}
		sv.Status = "running"
		opt := &AgentRenderItem{ID: "opt", UIKey: "opt", Kind: "user", Text: "you there?", ClientMessageID: "m1", Optimistic: true}
		sv.Items = []*AgentRenderItem{userSays("t1", "Paint the shed"), {ID: "t1-last", TurnID: "t1", Kind: "assistant", Text: "Done.", Completed: true}, opt}
		for _, it := range sv.Items {
			sv.IndexRenderItem(it)
		}
		event := func() {
			ctrl.applyAgentItemCompletedEvent(sv, agentproto.SessionEvent{
				Type: "item_completed", SessionID: "sess-1", TurnID: "t1", ItemID: "steer-1", Phase: "steer", Text: "you there?", Status: "user",
				Item: &agentproto.TurnItem{ID: "steer-1", Kind: "user", Phase: "steer", Text: "you there?", Source: agentproto.TurnItemSourceBotAside, ClientMessageID: "m1"},
			}, "user")
		}
		if eventFirst {
			event()
		}
		ctrl.settleReplayedAgentTurn(SubmittedTurnOutcome{
			Req: AgentTurnSubmitRequest{SessionID: "sess-1", ClientMessageID: "m1"}, Sv: sv, optID: "opt", outSession: idle, OutTurnID: "t1", Replayed: true,
		})
		if !eventFirst {
			event()
		}
		side := botReport("t1", agentproto.BotReportMessage, "right here")
		side.SchedulerEvent.EventKind = agentproto.BotEventSideReply
		sv.Items = append(sv.Items, side)

		if sv.Status != "idle" || sv.ActiveTurnID != "" {
			t.Fatalf("event first %v: the chat is %q in turn %q", eventFirst, sv.Status, sv.ActiveTurnID)
		}
		got := projectBotTurns(sv.Items, "")
		if len(got) != 4 || got[1].Text != "Done." || got[2].Text != "you there?" || !isBotAside(got[2]) || got[3].Text != "right here" || got[3].Quote != "" {
			t.Fatalf("event first %v: the chat shows %s", eventFirst, rowsOf(got))
		}
	}
}
