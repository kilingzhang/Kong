package kongd

import (
	"slices"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// TestTheAppsHearWhatANodeIsDoing: what the agent of a node says between its
// steps goes along with its chat to the apps, until its turn ends. The words
// of an ordinary chat do not.
func TestTheAppsHearWhatANodeIsDoing(t *testing.T) {
	b := newFlowBench(t)
	var created struct {
		Session agentproto.Session `json:"session"`
	}
	callInto(t, b.ctx, b.hs.rpc, "agent.session.create", map[string]any{"project_id": b.projectID, "engine": agentproto.EngineFake, "title": "Chat"}, &created)
	chat := created.Session
	b.hs.engine.setHold(true)
	var begun struct {
		Flow agentproto.Flow `json:"flow"`
	}
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin", agentproto.FlowBegin{
		Change: "doing", Template: flow.BuiltInSmallFix, Wanted: "Fix the typo in the title.", ProjectID: b.projectID, Who: agentproto.FlowAgent{Agent: agentproto.EngineFake},
	}, &begun)
	builder := b.working(begun.Flow.ID, "build", 1)

	doing := func(id string) string {
		index := b.hs.agent.Index()
		if i := slices.IndexFunc(index.Sessions, func(s agentproto.Session) bool { return s.ID == id }); i >= 0 {
			return index.Sessions[i].Doing
		}
		return ""
	}
	say := func(id, phase, text string) {
		b.hs.agent.EmitSessionEvent(agentproto.SessionEvent{Type: "item_completed", SessionID: id, TurnID: "t", ItemID: "i-" + text,
			Item: &agentproto.TurnItem{ID: "i-" + text, Kind: "assistant", Phase: phase, Text: text, Status: "completed"}})
	}
	revision := b.hs.agent.Index().Revision
	say(chat.ID, "commentary", "Reading the code.")
	say(builder, "commentary", "\n**Changing** the `title` now.\n\nThen the tests.")
	eventually(t, "the words of the node", func() bool { return doing(builder) == "Changing the title now." })
	eventually(t, "the apps to be told", func() bool { return b.hs.agent.Index().Revision > revision })
	if got := doing(chat.ID); got != "" {
		t.Fatalf("an ordinary chat says %q", got)
	}
	// What came of the work is not what it does.
	say(builder, "", "The title is right.")
	say(builder, "commentary", "Running the tests.")
	eventually(t, "the next words of the node", func() bool { return doing(builder) == "Running the tests." })
	b.hs.engine.endHeldTurn("completed")
	eventually(t, "the words to go with the turn", func() bool { return doing(builder) == "" })
}
