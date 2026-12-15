package gateway

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
)

// An event between two turns carries no turn. The saved copy keeps it, or an
// answered card would ask again after a restart.
func TestCacheKeepsEventsBetweenTurns(t *testing.T) {
	event := func(id string) *agentchat.RenderItem {
		return &agentchat.RenderItem{ID: id, Kind: "scheduler_event", Status: "completed", Completed: true, SchedulerEvent: &agentproto.SchedulerEventMeta{Module: agentproto.SchedulerModuleBot}}
	}
	says := func(turnID, id string) *agentchat.RenderItem {
		return &agentchat.RenderItem{ID: id, TurnID: turnID, Kind: "assistant", Text: id, Status: "completed", Completed: true}
	}
	res := buildCachedHydrateResultFromView(&agentchat.SessionCore{Items: []*agentchat.RenderItem{
		event("first"), says("t1", "a1"), event("between"), {ID: "note", Kind: "notification"}, says("t2", "a2"), event("last"),
	}}, agentproto.Session{ID: "s1"})
	var got []string
	for _, turn := range res.Turns {
		for _, it := range turn.Items {
			got = append(got, turn.TurnID+"/"+it.ID)
		}
	}
	if want := "t1/first t1/a1 t1/between t2/a2 t2/last"; strings.Join(got, " ") != want {
		t.Fatalf("got %v\nwant %s", got, want)
	}
}
