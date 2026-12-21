package room

import (
	"slices"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
)

func TestRevealPathOpensTheFoldsARecordStandsUnder(t *testing.T) {
	rows := []feedRow{
		{kind: rowRound, seq: 1, inner: []feedRow{
			{kind: rowPerson, seq: 1},
			{kind: rowFinished, seq: 6, answers: []feedRow{{kind: rowMember, seq: 3}}, work: []feedRow{{kind: rowSystem, seq: 4}}},
		}},
		{kind: rowMember, seq: 8},
	}
	for _, tc := range []struct {
		seq, at int64
		folds   []string
	}{
		{1, 1, []string{"round-1"}},
		{3, 3, []string{"round-1", "answers-6"}},
		{5, 4, []string{"round-1", "work-6"}}, // a record with no row of its own
		{6, 6, []string{"round-1"}},
		{9, 8, nil},
	} {
		at, folds := revealPath(rows, tc.seq)
		if at != tc.at || !slices.Equal(folds, tc.folds) {
			t.Errorf("record %d: row %d under %v, want row %d under %v", tc.seq, at, folds, tc.at, tc.folds)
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
