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

// Reading far back must not make the copy of a chat grow until opening it from
// the copy is slow.
func TestACopyHoldsTheNewestTurns(t *testing.T) {
	step := func(turnID, id string, bytes int) *agentchat.RenderItem {
		return &agentchat.RenderItem{ID: id, TurnID: turnID, Kind: "command", Output: strings.Repeat("x", bytes), Status: "completed", Completed: true}
	}
	event := &agentchat.RenderItem{ID: "event", Kind: "scheduler_event", Status: "completed", Completed: true, SchedulerEvent: &agentproto.SchedulerEventMeta{Module: agentproto.SchedulerModuleBot}}
	turnIDs := func(res agentproto.HydrateResult) (got []string) {
		for _, turn := range res.Turns {
			for _, it := range turn.Items {
				got = append(got, turn.TurnID+"/"+it.ID)
			}
		}
		return got
	}
	const third = cachedHistoryBytes / 3
	for _, c := range []struct {
		name    string
		items   []*agentchat.RenderItem
		want    string
		earlier bool
	}{
		{"all of a short chat", []*agentchat.RenderItem{event, step("t1", "a", 10), step("t2", "b", 10)}, "t1/event t1/a t2/b", false},
		{"turns stay whole", []*agentchat.RenderItem{
			step("t1", "a", 10), step("t2", "b", third), step("t2", "c", third), event, step("t3", "d", third), step("t3", "e", third),
		}, "t2/b t2/c t2/event t3/d t3/e", true},
		{"an event stays with the turn before it", []*agentchat.RenderItem{
			step("t1", "a", 10), event, step("t2", "b", 2*third), step("t2", "c", 2*third),
		}, "t2/b t2/c", true},
		{"the newest turn always", []*agentchat.RenderItem{step("t1", "a", 10), step("t2", "b", 2*cachedHistoryBytes)}, "t2/b", true},
	} {
		res := buildCachedHydrateResultFromView(&agentchat.SessionCore{Items: c.items}, agentproto.Session{ID: "s1"})
		if got := strings.Join(turnIDs(res), " "); got != c.want {
			t.Errorf("%s: the copy holds %s, want %s", c.name, got, c.want)
		}
		if res.Truncated != c.earlier || res.HasEarlierTurns == nil || *res.HasEarlierTurns != c.earlier {
			t.Errorf("%s: says there is more before it: %v, want %v", c.name, res.Truncated, c.earlier)
		}
	}
}
