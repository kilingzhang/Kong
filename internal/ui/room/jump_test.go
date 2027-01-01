package room

import (
	"testing"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
)

func TestRevealGoesToTheRowThatShowsARecord(t *testing.T) {
	lines := linesOf([]feedRow{{seq: 1}, {seq: 4}, {seq: 8}})
	// A record with no row of its own is shown by the row before it.
	for seq, want := range map[int64]int64{0: 0, 1: 1, 3: 1, 4: 4, 7: 4, 9: 8} {
		if got := revealRow(lines, seq); got != want {
			t.Errorf("record %d: row %d, want row %d", seq, got, want)
		}
	}
}

func TestWakeRecordFindsWhatAWakeCameFrom(t *testing.T) {
	long := "The first line says it all.\n\nAnd there is more below."
	e := &agentchat.RoomEntry{Room: agentproto.Room{
		Members: []agentproto.RoomMember{{ID: "m1", Name: "Jade"}},
		Tasks:   []agentproto.RoomTask{{ID: "t1", Title: "Fix it"}},
	}, Records: []agentproto.RoomRecord{
		{Seq: 1, AtMs: 1000, Author: "m1", Say: &agentproto.RoomSay{Text: long}},
		{Seq: 2, AtMs: 2000, Author: "kong", TaskAdd: &agentproto.RoomTaskAdd{ID: "t1"}},
		{Seq: 3, AtMs: 3000, Author: agentproto.RoomAuthorPerson, Say: &agentproto.RoomSay{Text: "go"}},
		{Seq: 4, AtMs: 4000, Author: "kong", Review: &agentproto.RoomReview{}},
		{Seq: 5, AtMs: 90_000, Author: "m1", Say: &agentproto.RoomSay{Text: long}},
	}}
	for _, tc := range []struct {
		name string
		note agentproto.RoomWakeNote
		at   int64
		want int64
	}{
		{"a member's message, not a later one that says the same", agentproto.RoomWakeNote{From: "Jade", Text: "The first line says it all."}, 1500, 1},
		{"the person's message", agentproto.RoomWakeNote{From: agentproto.RoomAuthorPerson, Text: "go"}, 3000, 3},
		{"a task Kong names", agentproto.KongWake(agentproto.RoomWakeTaskFree, "Fix it"), 2500, 2},
		{"the review", agentproto.KongWake(agentproto.RoomWakeReview, ""), 4000, 4},
		{"nothing to match: the moment of the wake", agentproto.KongWake(agentproto.RoomWakeStandStill, ""), 3000, 4},
		{"no time and nothing to match: the end", agentproto.RoomWakeNote{}, 0, 5},
	} {
		if got := wakeRecord(e, tc.note, tc.at); got != tc.want {
			t.Errorf("%s: record %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestUnseenCountsWhatIsWorthGoingBackFor(t *testing.T) {
	records := []agentproto.RoomRecord{
		{Seq: 1, Author: "m1", Say: &agentproto.RoomSay{Text: "seen"}},
		{Seq: 2, Author: "m1", Say: &agentproto.RoomSay{Text: "new"}},
		{Seq: 3, Author: agentproto.RoomAuthorPerson, Say: &agentproto.RoomSay{Text: "own"}},
		{Seq: 4, Author: "m1", Task: &agentproto.RoomTaskChange{Action: agentproto.RoomTaskStep}},
		{Seq: 5, Author: "m1", Task: &agentproto.RoomTaskChange{Action: agentproto.RoomTaskAsk}},
		{Seq: 6, Author: "kong", Finished: &agentproto.RoomFinished{}},
	}
	if n := unseen(records, 1); n != 3 {
		t.Errorf("unseen = %d, want the message, the question and the conclusion", n)
	}
}
