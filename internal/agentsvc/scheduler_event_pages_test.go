package agentsvc

import (
	"testing"

	"kong/internal/agentproto"
)

func pageTestEvent(id, turnID string, at int64) persistedSchedulerEvent {
	return persistedSchedulerEvent{ID: id, TurnID: turnID, Meta: agentproto.SchedulerEventMeta{
		Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventReport, TargetTurnID: turnID, CreatedAtMs: at,
	}}
}

func pageTestTurn(id string, start, end int64) agentproto.HydrateTurn {
	return agentproto.HydrateTurn{TurnID: id, Status: "completed", StartedAtMs: start, CompletedAtMs: end,
		Items: []agentproto.TurnItem{{ID: id + "-user", Kind: "user"}}}
}

// pageTestLayout lists each turn with the events it shows, in order.
func pageTestLayout(turns []agentproto.HydrateTurn) [][]string {
	var out [][]string
	for _, tr := range turns {
		row := []string{tr.TurnID}
		for _, it := range tr.Items {
			if it.Kind == "scheduler_event" {
				row = append(row, it.ID)
			}
		}
		out = append(out, row)
	}
	return out
}

func sameLayout(a, b [][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if len(a[i]) != len(b[i]) {
			return false
		}
		for j := range a[i] {
			if a[i][j] != b[i][j] {
				return false
			}
		}
	}
	return true
}

func TestSchedulerEventsStayOnTheirPage(t *testing.T) {
	// t3 is an old turn: on an older page, held by the client, or gone with
	// a cleared context. t9 and t10 are the loaded turns.
	records := []persistedSchedulerEvent{
		pageTestEvent("old-report", "t3", 3_000),
		pageTestEvent("divider", "", 6_000),
		pageTestEvent("t9-report", "t9", 9_500),
		pageTestEvent("late-divider", "", 11_500),
	}
	loaded := func() []agentproto.HydrateTurn {
		return []agentproto.HydrateTurn{pageTestTurn("t9", 9_000, 9_200), pageTestTurn("t10", 10_000, 12_000)}
	}
	for _, c := range []struct {
		name  string
		turns []agentproto.HydrateTurn
		page  SchedulerEventPage
		want  [][]string
	}{
		{
			// A turn made for a held turn's event makes the client drop every turn after it.
			name: "the client holds every turn", turns: nil, page: SchedulerEventPage{},
			want: nil,
		},
		{
			name: "newer turns after the held ones, or a page with older pages behind it", turns: loaded(), page: SchedulerEventPage{},
			want: [][]string{{"t9", "t9-report"}, {"t10", "late-divider"}},
		},
		{
			// The old report stands before the new turns; the divider after it shows with it.
			name: "the whole history, after a cleared context", turns: loaded(), page: SchedulerEventPage{Complete: true},
			want: [][]string{{"t3", "old-report", "divider"}, {"t9", "t9-report"}, {"t10", "late-divider"}},
		},
	} {
		got := pageTestLayout(overlaySchedulerEventsOnPage(records, c.turns, c.page))
		if !sameLayout(got, c.want) {
			t.Errorf("%s:\n got %v\nwant %v", c.name, got, c.want)
		}
	}

	// Right after a cleared context, before any new turn, the old events still show.
	got := pageTestLayout(overlaySchedulerEventsOnPage(records[:2], nil, SchedulerEventPage{Complete: true}))
	if want := [][]string{{"t3", "old-report", "divider"}}; !sameLayout(got, want) {
		t.Errorf("cleared, no new turn:\n got %v\nwant %v", got, want)
	}

	// An older page keeps its own events and leaves the newer pages' events to them.
	older := []agentproto.HydrateTurn{pageTestTurn("t3", 2_900, 3_200), pageTestTurn("t4", 4_000, 6_500)}
	got = pageTestLayout(overlaySchedulerEventsOnPage(records, older, SchedulerEventPage{Complete: true, BeforeMs: 9_000}))
	want := [][]string{{"t3", "old-report"}, {"t4", "divider"}}
	if !sameLayout(got, want) {
		t.Errorf("older page:\n got %v\nwant %v", got, want)
	}
}

func TestEventOlderThanEveryTurnStandsAtItsTime(t *testing.T) {
	turns := []agentproto.HydrateTurn{pageTestTurn("t9", 9_000, 9_900), pageTestTurn("t10", 10_000, 11_000)}
	got := pageTestLayout(overlaySchedulerEventRecords([]persistedSchedulerEvent{pageTestEvent("gone", "t3", 3_000)}, turns))
	want := [][]string{{"t3", "gone"}, {"t9"}, {"t10"}}
	if !sameLayout(got, want) {
		t.Fatalf("got %v, want the event before the turns, not in the newest one", got)
	}
}

// A turn that Kong's end cut off has no end of its own. What happens days
// later is not part of it.
func TestEventAfterACutOffTurnStaysWhereItHappened(t *testing.T) {
	turns := []agentproto.HydrateTurn{pageTestTurn("cut", 1_000, 0), pageTestTurn("t9", 9_000, 9_900), pageTestTurn("t20", 20_000, 21_000)}
	got := pageTestLayout(overlaySchedulerEventRecords([]persistedSchedulerEvent{pageTestEvent("in-cut", "", 4_000), pageTestEvent("allowed", "", 20_500)}, turns))
	want := [][]string{{"cut", "in-cut"}, {"t9"}, {"t20", "allowed"}}
	if !sameLayout(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
}
