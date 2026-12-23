//go:build !ios && !android

package room

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func memberNow(t *testing.T, m *Module, roomID, id string) agentproto.RoomMember {
	t.Helper()
	for _, mem := range roomNow(t, m, roomID).Members {
		if mem.ID == id {
			return mem
		}
	}
	t.Fatalf("no member %s", id)
	return agentproto.RoomMember{}
}

func outOfQuota(t *testing.T, h *fakeHost, m *Module, session string) {
	t.Helper()
	turnOutcome(t, h, m, session, nil, agentsvc.TurnOutcome{Status: "failed", IsRateLimited: true, ErrorText: "usage limit reached, resets at 18:00"})
}

func TestAStandInHearsThePersonWhileTheLeadIsStuck(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "s1", "s2", "s3")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1", "s2", "s3")
	drain(h)
	say := func(to, text string) []string {
		t.Helper()
		if err := m.PersonSay(ctx, room.ID, to, agentproto.RoomSay{Text: text}); err != nil {
			t.Fatal(err)
		}
		return drain(h)
	}
	if r := roomNow(t, m, room.ID); r.Lead != "m1" || r.StandIn != "" {
		t.Fatalf("nobody stands in for a lead that works: %+v", r)
	}

	outOfQuota(t, h, m, "s1")
	// The next member splits the job instead.
	if woke := drain(h); !slices.Equal(woke, []string{"s2"}) {
		t.Fatalf("m2 goes on without the lead: %v", woke)
	}
	turn(t, h, m, "s2", nil, "completed", "")
	if r := roomNow(t, m, room.ID); r.Lead != "m1" || r.StandIn != "m2" {
		t.Fatalf("m2 stands in, and m1 stays the lead: lead %q, stand-in %q", r.Lead, r.StandIn)
	}
	if why, args := agentproto.ParseRoomWhy(memberNow(t, m, room.ID, "m1").Stuck); why != agentproto.RoomWhyNoQuota || !slices.Equal(args, []string{"usage limit reached, resets at 18:00"}) {
		t.Fatalf("why the lead is stuck: %v %q", why, args)
	}

	drain(h)
	turn(t, h, m, "s2", nil, "completed", "")
	drain(h)

	// Again and again: the person's words do not go back to the stuck lead.
	for _, text := range []string{"How far are we?", "And the tests?"} {
		if woke := say("", text); !slices.Equal(woke, []string{"s2"}) {
			t.Fatalf("a plain message wakes the stand-in alone: %v", woke)
		}
		turn(t, h, m, "s2", func(brief string) {
			if !strings.Contains(brief, "the lead, cannot go on for now") {
				t.Fatalf("the stand-in is not told that it hears the person:\n%s", brief)
			}
		}, "completed", "Halfway.")
		drain(h)
	}

	// The person can try the lead again. What comes of it shows whether it is back.
	if woke := say("m1", "Are you there?"); !slices.Equal(woke, []string{"s1"}) {
		t.Fatalf("the lead itself hears what is said to it: %v", woke)
	}
	if r := roomNow(t, m, room.ID); r.StandIn != "" {
		t.Fatalf("nobody stands in while the lead is tried again, not %q", r.StandIn)
	}
	outOfQuota(t, h, m, "s1")
	drain(h)
	turn(t, h, m, "s2", nil, "completed", "")
	drain(h)
	if r := roomNow(t, m, room.ID); r.StandIn != "m2" {
		t.Fatalf("still stuck: m2 stands in again, not %q", r.StandIn)
	}

	// A turn it gets through brings it back, also one without a word.
	turn(t, h, m, "s1", nil, "completed", "")
	drain(h)
	if r := roomNow(t, m, room.ID); r.StandIn != "" || memberNow(t, m, room.ID, "m1").Stuck != "" {
		t.Fatalf("the lead is back: %+v", r)
	}
	if woke := say("", "Go on"); !slices.Equal(woke, []string{"s1"}) {
		t.Fatalf("the lead hears the person again: %v", woke)
	}
	if st, err := Load(m.db, room.ID); err != nil || st.standIn() != "" {
		t.Fatalf("the room reads back from its records: %v", err)
	}
}

func TestTheLeadIsTriedAgainWhenEverybodyIsStuck(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1", "s2")
	drain(h)
	outOfQuota(t, h, m, "s1")
	drain(h)
	outOfQuota(t, h, m, "s2")
	drain(h)
	outOfQuota(t, h, m, "s1")
	drain(h)
	if r := roomNow(t, m, room.ID); r.StandIn != "" {
		t.Fatalf("a stuck member does not stand in: %q", r.StandIn)
	}
	if err := m.PersonSay(context.Background(), room.ID, "", agentproto.RoomSay{Text: "Anybody?"}); err != nil {
		t.Fatal(err)
	}
	if woke := drain(h); !slices.Equal(woke, []string{"s1"}) {
		t.Fatalf("the lead is tried again: %v", woke)
	}
	if memberNow(t, m, room.ID, "m1").Stuck != "" || memberNow(t, m, room.ID, "m2").Stuck == "" {
		t.Fatal("only the member that is tried again may go on")
	}
}

func TestTakingTheLastHelperOutEndsTheHive(t *testing.T) {
	ctx := context.Background()
	for _, reviewing := range []bool{false, true} {
		h := newFakeHost(t, "s1", "s2")
		m := newModule(t, h)
		room := openTestRoom(t, h, m, "s1", "s2")
		drain(h)
		if reviewing {
			reviewBy(t, m, room.ID, "m2")
		}
		turn(t, h, m, "s2", func(string) {
			if err := m.PersonRemove(ctx, room.ID, "m2", ""); err != nil {
				t.Fatal(err)
			}
		}, "interrupted", "")
		if r := roomNow(t, m, room.ID); r.State != agentproto.RoomStateEnded {
			t.Fatalf("a chat alone is no hive (reviewing: %v): %s", reviewing, r.State)
		}
		if !slices.Equal(h.stopped, []string{"s2"}) {
			t.Fatalf("the helper stops what it was doing: %v", h.stopped)
		}
		for _, s := range []string{"s1", "s2"} {
			if h.session(s).Schedulers.Room != nil {
				t.Fatalf("%s is an ordinary chat again", s)
			}
		}
		if woke := drain(h); len(woke) > 0 {
			t.Fatalf("nobody is woken for a hive that ended: %v", woke)
		}
	}
}

// reviewBy takes a room of two or more to its review, by reviewer.
func reviewBy(t *testing.T, m *Module, roomID, reviewer string) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.commitLocked(m.rooms[roomID],
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: "t1", Title: "Fix it"}},
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake}},
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskFinish, Result: "Fixed."}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordReview, Review: &agentproto.RoomReview{Reviewer: reviewer, Tasks: []string{"t1"}}},
	); err != nil {
		t.Fatal(err)
	}
}

func TestARemovedReviewerHandsTheReviewOn(t *testing.T) {
	h := newFakeHost(t, "s1", "s2", "s3")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1", "s2", "s3")
	drain(h)
	reviewBy(t, m, room.ID, "m2")
	if err := m.PersonRemove(context.Background(), room.ID, "m2", ""); err != nil {
		t.Fatal(err)
	}
	if r := roomNow(t, m, room.ID); !memberNow(t, m, room.ID, "m2").Left || r.Reviewer != "m3" {
		t.Fatalf("m3 reviews now, not %q", r.Reviewer)
	}
	if woke := drain(h); !slices.Equal(woke, []string{"s3"}) {
		t.Fatalf("the new reviewer is woken: %v", woke)
	}
}

// TestTheChatGoesBackToItsFolderWhenItsHiveEnds: an ordinary chat works where
// the project is, with what the person merged, unless its copy has work that
// is nowhere else.
func TestTheChatGoesBackToItsFolderWhenItsHiveEnds(t *testing.T) {
	ctx := context.Background()
	open := func() (*fakeHost, *Module, agentproto.Room, string) {
		h := newFakeHost(t, "s1", "s2")
		m := moduleWith(t, h, Options{Copies: newGitCopies(t, h)})
		room := openTestRoom(t, h, m, "s1", "s2")
		drain(h)
		return h, m, room, h.session("s1").WorktreePath
	}
	end := func(m *Module, room agentproto.Room) {
		t.Helper()
		if err := m.End(ctx, room.ID); err != nil {
			t.Fatal(err)
		}
	}

	h, m, room, _ := open()
	helper := h.session("s2").WorktreePath
	if err := m.PersonRemove(ctx, room.ID, "m2", ""); err != nil {
		t.Fatal(err)
	}
	if at := h.session("s1").WorktreePath; at != "" {
		t.Fatalf("the chat is back in the project's folder, not in %q", at)
	}
	if h.session("s2").WorktreePath != helper {
		t.Fatal("the helper's chat keeps its copy")
	}

	h, m, room, own := open()
	writeT(t, own, "half.txt", "half done\n")
	end(m, room)
	if at := h.session("s1").WorktreePath; at != own {
		t.Fatalf("a chat with work of its own stays with it, not in %q", at)
	}

	// A turn that still runs works in the copy until it ends.
	for _, writes := range []bool{false, true} {
		h, m, room, own = open()
		turn(t, h, m, "s1", func(string) {
			end(m, room)
			if at := h.session("s1").WorktreePath; at != own {
				t.Fatalf("the folder changed under a running turn: %q", at)
			}
			if writes {
				writeT(t, own, "late.txt", "after the end\n")
			}
		}, "completed", "")
		c := m.copies.(*gitCopies)
		for deadline := time.Now().Add(5 * time.Second); c.backs.Load() == 0; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("nobody looks after the chat once its turn is over")
			}
		}
		want := ""
		if writes {
			want = own
		}
		if !slices.Equal(h.stopped, []string{"s1"}) {
			t.Fatalf("ending the hive stops who is in a turn: %v", h.stopped)
		}
		if at := h.session("s1").WorktreePath; at != want {
			t.Fatalf("after the turn (it wrote: %v) the chat works in %q, not %q", writes, at, want)
		}
	}

	h, m, room, _ = open()
	if _, err := m.Delete(ctx, room.ID); err != nil {
		t.Fatal(err)
	}
	if at := h.session("s1").WorktreePath; at != "" {
		t.Fatalf("a deleted hive gives its chat back too, not in %q", at)
	}
}
