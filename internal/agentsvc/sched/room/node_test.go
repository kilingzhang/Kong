//go:build !ios && !android

package room

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// A hive that does a node of a Workflow run (docs/specs/workflows.md 3.3).

func TestAHiveForANodeComesAgainWithItsChats(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "node")
	h.sessions["node"].ProjectID = "p1"
	h.sessions["node"].UserSelection = agentproto.NewUserSelectionProfile("codex", "gpt-6.1", "", "")
	c := newGitCopies(t, h)
	var rested []string
	m := moduleWith(t, h, Options{Copies: c, OnRested: func(id, _ string, _ agentproto.RoomTurnEnd) { rested = append(rested, id) }})
	st := &starts{h: h}
	m.startMember = st.start

	first, err := m.OpenForNode(ctx, NodeOpen{Lead: "node", Title: "Fix · Build", Goal: "Build it", With: []With{{Agent: "claude"}, {Agent: "codex"}}})
	if err != nil {
		t.Fatal(err)
	}
	if first.Home != "node" || first.Files != agentproto.RoomFilesOwn || len(first.Members) != 3 || first.Members[1].SessionID != "started-1" || first.Members[2].SessionID != "started-2" {
		t.Fatalf("the hive of a node: %+v", first)
	}
	if m.AtRest(first.ID) {
		t.Fatal("its lead is about to split the job")
	}
	mustNext(t, h, "node")
	turn(t, h, m, "node", func(string) {
		if m.AtRest(first.ID) {
			t.Fatal("its lead is in a turn")
		}
	}, "completed", "")
	if !slices.Contains(rested, first.ID) {
		t.Fatalf("whoever has it do a node hears that a turn ended: %v", rested)
	}
	if err := m.End(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if !m.AtRest(first.ID) {
		t.Fatal("a hive that is over rests")
	}
	drain(h)

	// The next round: the first member fits and is there, the second is asked
	// for as another agent now, and a third is new.
	again, err := m.OpenForNode(ctx, NodeOpen{Lead: "node", Title: "Fix · Build", Goal: "Still open", After: first.ID, With: []With{{Agent: "claude"}, {Agent: "kimi"}, {}}})
	if err != nil {
		t.Fatal(err)
	}
	var chats []string
	for _, mem := range again.Members {
		chats = append(chats, mem.SessionID)
	}
	if got := strings.Join(chats, " "); got != "node started-1 started-3 started-4" {
		t.Fatalf("who sits in the second hive: %s", got)
	}
	if again.Members[1].Name != first.Members[1].Name {
		t.Fatalf("a chat keeps its name: %s, then %s", first.Members[1].Name, again.Members[1].Name)
	}
	if err := m.End(ctx, again.ID); err != nil {
		t.Fatal(err)
	}

	// Under another lead nobody comes again.
	h.mu.Lock()
	other := *h.sessions["node"]
	other.ID = "other"
	h.sessions["other"] = &other
	h.mu.Unlock()
	third, err := m.OpenForNode(ctx, NodeOpen{Lead: "other", Title: "Fix · Build", Goal: "Again", After: again.ID, With: []With{{Agent: "claude"}}})
	if err != nil {
		t.Fatal(err)
	}
	if third.Members[1].SessionID != "started-5" {
		t.Fatalf("another lead has another hive: %s", third.Members[1].SessionID)
	}

	// Nor does one that is asked for with another model, was archived, or
	// sits in another hive by now.
	drain(h)
	now := time.Now().UnixMilli()
	h.mu.Lock()
	h.sessions["started-3"].ArchivedAt = &now
	h.mu.Unlock()
	if _, err := m.OpenForNode(ctx, NodeOpen{Lead: "started-4", Title: "Else", Goal: "Else", With: []With{{Agent: "claude"}}}); err != nil {
		t.Fatal(err)
	}
	fourth, err := m.OpenForNode(ctx, NodeOpen{Lead: "node", Title: "Fix · Build", Goal: "Again", After: again.ID, With: []With{{Agent: "claude", Model: "sonnet"}, {Agent: "kimi"}, {}}})
	if err != nil {
		t.Fatal(err)
	}
	chats = nil
	for _, mem := range fourth.Members {
		chats = append(chats, mem.SessionID)
	}
	if got := strings.Join(chats, " "); got != "node started-7 started-8 started-9" {
		t.Fatalf("who sits in the last hive: %s", got)
	}
}

// A member that is asked for on another computer than before does not come
// again: a new one does, over there.
func TestAMemberComesAgainOnlyOnItsComputer(t *testing.T) {
	h := newFakeHost(t, "node")
	h.sessions["node"].ProjectID = "p1"
	h.sessions["node"].UserSelection = agentproto.NewUserSelectionProfile("codex", "gpt-6.1", "", "")
	pcs := &fakeComputers{reach: map[string]bool{"win": true}, agents: map[string][]string{"": {"codex"}, "win": {"codex"}}}
	m := moduleWith(t, h, Options{Copies: newGitCopies(t, h), Computers: pcs})
	m.startMember = (&starts{h: h}).start
	before := agentproto.Room{Home: "node", Members: []agentproto.RoomMember{
		{SessionID: "node"}, {SessionID: "node", Agent: "codex"}, {SessionID: "node", Agent: "codex", Computer: "win", ComputerName: "Tower"},
	}}
	for _, c := range []struct {
		place int
		at    string
		again bool
	}{{1, "", true}, {1, "win", false}, {2, "win", true}, {2, "", false}} {
		if _, ok := m.sitsAgain(before, c.place, With{Agent: "codex", Computer: c.at}); ok != c.again {
			t.Errorf("member %d asked for on %q comes again: %v", c.place, c.at, ok)
		}
	}
}

func TestAFinishedHiveIsLeftToRest(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	m := newModule(t, h)
	r := openTestRoom(t, h, m, "s1", "s2")
	m.mu.Lock()
	err := m.commitLocked(m.rooms[r.ID],
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordReview, Review: &agentproto.RoomReview{Reviewer: "m1"}},
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordFinished, Finished: &agentproto.RoomFinished{Conclusion: "Done."}},
	)
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Halt(context.Background(), r.ID); err != nil || len(h.stopped) != 0 {
		t.Fatalf("a run that is paused leaves it alone: %v, stopped %v", err, h.stopped)
	}
	if got := roomNow(t, m, r.ID).State; got != agentproto.RoomStateFinished {
		t.Fatalf("it is %s", got)
	}
}

func TestAHiveStandsWithTheRunItWorksFor(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "node")
	h.sessions["node"].ProjectID = "p1"
	m, _ := withStarter(t, h)
	r, err := m.OpenForNode(ctx, NodeOpen{Lead: "node", Title: "Fix · Build", Goal: "Build it", With: []With{{Agent: "claude"}, {Agent: "claude"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := WaitsForPerson(roomNow(t, m, r.ID), false); got != "" {
		t.Fatalf("a hive at work waits for nobody: %q", got)
	}
	mustNext(t, h, "node")
	if err := m.BeforeTurnStart(ctx, h.session("node"), &agentsvc.TurnPlan{IsSchedulerTurn: true}); err != nil {
		t.Fatal(err)
	}
	if err := m.Halt(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if now := roomNow(t, m, r.ID); now.State != agentproto.RoomStatePaused || now.PausedWhy != agentproto.RoomWhyRunPaused.Text() {
		t.Fatalf("it stands with the run: %s %q", now.State, now.PausedWhy)
	}
	if !slices.Equal(h.stopped, []string{"node"}) {
		t.Fatalf("the turn that runs is stopped, and nothing else: %v", h.stopped)
	}
	if got := WaitsForPerson(roomNow(t, m, r.ID), true); got != agentproto.RoomWhyRunPaused.Text() {
		t.Fatalf("what it waits for: %q", got)
	}
	if err := m.Halt(ctx, r.ID); err != nil {
		t.Fatalf("it may be told twice: %v", err)
	}
	if err := m.Resume(ctx, r.ID); err != nil {
		t.Fatal(err)
	}

	// A question to the person is what the node waits for, also while others work.
	if _, err := m.AddTasks(ctx, r.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Port", ChangesNothing: true}}); err != nil {
		t.Fatal(err)
	}
	mustChange(t, m, r.ID, "m2", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
	mustChange(t, m, r.ID, "m2", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskAsk, Question: "Which port?"})
	now := roomNow(t, m, r.ID)
	if got, want := WaitsForPerson(now, false), now.Members[1].Name+" asks: Which port?"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestWhatAHiveWaitsForThePersonFor(t *testing.T) {
	ada := []agentproto.RoomMember{{ID: "m1", Name: "Ada"}}
	open := agentproto.RoomTask{Title: "Sign it", State: agentproto.RoomTaskOpen, Waiting: true, Reason: "nobody in the room could do it"}
	for name, c := range map[string]struct {
		room agentproto.Room
		busy bool
		want string
	}{
		"at work":            {room: agentproto.Room{State: agentproto.RoomStateWorking, Tasks: []agentproto.RoomTask{open}}, busy: true},
		"a task nobody took": {room: agentproto.Room{State: agentproto.RoomStateWorking, Tasks: []agentproto.RoomTask{open}}, want: "the task Sign it waits: nobody in the room could do it"},
		"a word to them":     {room: agentproto.Room{State: agentproto.RoomStateWorking, Members: ada, AskedBy: "m1"}, want: "Ada waits for your answer"},
		"a word, at work":    {room: agentproto.Room{State: agentproto.RoomStateWorking, Members: ada, AskedBy: "m1"}, busy: true},
		"paused":             {room: agentproto.Room{State: agentproto.RoomStatePaused, PausedWhy: "you stopped Ada"}, busy: true, want: "you stopped Ada"},
	} {
		if got := WaitsForPerson(c.room, !c.busy); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestMembersShareTheFolderOfTheChatThatOpensARoom(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "lead")
	c := newGitCopies(t, h)
	tree := filepath.Join(t.TempDir(), "tree")
	h.sessions["lead"].ProjectID, h.sessions["lead"].WorktreePath = "p1", tree
	m := moduleWith(t, h, Options{Copies: c})
	st := &starts{h: h}
	m.startMember = st.start
	c.noGive["started-2"] = true

	shared, err := m.OpenByPerson(ctx, PersonOpen{ProjectID: "p1", SessionID: "lead", Goal: "Tidy up", Files: agentproto.RoomFilesShared, With: []With{{Agent: "claude"}, {Agent: "claude"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := h.session("started-1").WorktreePath; got != tree {
		t.Fatalf("a member works where the chat that opened the room does: %q", got)
	}
	if mem := roomNow(t, m, shared.ID).Members[2]; !strings.Contains(mem.Trouble, "its computer is away") {
		t.Fatalf("one that cannot come there says why: %+v", mem)
	}
	added, err := m.PersonInvite(ctx, shared.ID, []With{{Agent: "claude"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := h.session(added[0].SessionID).WorktreePath; got != tree {
		t.Fatalf("so does one that joins later: %q", got)
	}
	if err := m.End(ctx, shared.ID); err != nil {
		t.Fatal(err)
	}
	if got := h.session("lead").WorktreePath; got != tree {
		t.Fatalf("the end moves nobody: %q", got)
	}
	drain(h)

	// Each on their own look at the same code too.
	each, err := m.OpenByPerson(ctx, PersonOpen{ProjectID: "p1", SessionID: "lead", Goal: "Is it right?", Mode: agentproto.RoomModeEach, With: []With{{Agent: "claude"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := h.session(each.Members[1].SessionID).WorktreePath; got != tree {
		t.Fatalf("a member that only looks sees the same folder: %q", got)
	}
}

// The team that a node shows in its drawing is the one in its hive, in every
// round of it.
func TestAHiveForANodeHasTheTeamOfTheNode(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "node")
	h.sessions["node"].ProjectID = "p1"
	m := moduleWith(t, h, Options{Copies: newGitCopies(t, h)})
	m.startMember = (&starts{h: h}).start
	names := agentproto.RoomMemberNames("build")
	open := func(after string, with ...With) agentproto.Room {
		t.Helper()
		r, err := m.OpenForNode(ctx, NodeOpen{Lead: "node", Title: "Build", Goal: "Build it", After: after, With: with, Name: names[0], NamesFrom: "build"})
		if err != nil {
			t.Fatal(err)
		}
		if r.NameSeed() != "build" {
			t.Fatalf("characters come from %q", r.NameSeed())
		}
		if err := m.End(ctx, r.ID); err != nil {
			t.Fatal(err)
		}
		drain(h)
		return r
	}
	first := open("", With{Agent: "claude", Name: names[1]}, With{Agent: "codex", Name: names[2]})
	for i, mem := range first.Members {
		if mem.Name != names[i] {
			t.Fatalf("member %d is called %s, not %s", i, mem.Name, names[i])
		}
	}
	// One was taken out of the drawing meanwhile and another one came.
	second := open(first.ID, With{Agent: "codex", Name: names[2]}, With{Agent: "codex", Name: names[4]})
	if got := second.Members[1]; got.Name != names[2] || got.SessionID != first.Members[2].SessionID {
		t.Fatalf("%s came as %+v", names[2], got)
	}
	if got := second.Members[2]; got.Name != names[4] || got.SessionID == first.Members[1].SessionID || got.SessionID == first.Members[2].SessionID {
		t.Fatalf("somebody new came as %+v", got)
	}
}
