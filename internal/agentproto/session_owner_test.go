package agentproto

import (
	"fmt"
	"slices"
	"testing"
)

func helper(id, of string) Session {
	return Session{ID: id, Status: "idle", MessageCount: 2, CreatedAt: 1, Lineage: SessionLineage{Kind: LineageKindRoot, SpawnedBySessionID: of, ReportsBack: true}}
}

func working(s Session, since int64) Session {
	s.Status, s.TurnStartedAt = "running", &since
	return s
}

func inRow(r *SessionRows, id string) []string {
	var out []string
	for _, s := range r.InRow(id) {
		out = append(out, s.ID)
	}
	return out
}

// One line for each origin of docs/specs/session-list.md 3.
func TestWhoOwnsAChat(t *testing.T) {
	home := func(s Session) Session {
		s.Schedulers.Room = &RoomBinding{RoomID: "room", MemberID: RoomHomeMember}
		return s
	}
	node := func(s Session, seat FlowSeat) Session {
		s.Lineage.Kind, s.Schedulers.Flow = LineageKindFlowNode, &seat
		return s
	}
	for _, tc := range []struct {
		name string
		s    Session
		want SessionOwner
		list bool
	}{
		{"the user's own", Session{ID: "s"}, SessionOwner{Kind: OwnerUser}, true},
		{"a fork", Session{ID: "s", Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "a"}}, SessionOwner{Kind: OwnerUser}, true},
		{"opened by an agent that waits", helper("s", "a"), SessionOwner{OwnerSession, "a"}, false},
		{"opened by an agent that does not", Session{ID: "s", Lineage: SessionLineage{Kind: LineageKindRoot, SpawnedBySessionID: "a"}}, SessionOwner{Kind: OwnerUser}, true},
		{"the user's own that an agent asked", Session{ID: "s", Lineage: SessionLineage{Kind: LineageKindRoot, SpawnedBySessionID: "a", WakeParentSessionID: "a"}}, SessionOwner{Kind: OwnerUser}, true},
		{"a member of a hive", Session{ID: "s", Lineage: SessionLineage{Kind: LineageKindRoomMember, SpawnedBySessionID: "a"}}, SessionOwner{OwnerSession, "a"}, false},
		{"a member of a hive that names no chat", Session{ID: "s", Lineage: SessionLineage{Kind: LineageKindRoomMember}, Schedulers: SessionSchedulers{Room: &RoomBinding{RoomID: "r", MemberID: "m2"}}}, SessionOwner{Kind: OwnerSession}, false},
		{"the chat a hive lives in", home(Session{ID: "s", Lineage: SessionLineage{Kind: LineageKindRoomMember}}), SessionOwner{Kind: OwnerUser}, true},
		{"the same chat when the hive is over", Session{ID: "s", Lineage: SessionLineage{Kind: LineageKindRoomMember}}, SessionOwner{Kind: OwnerUser}, true},
		{"a helper that opened a hive", home(helper("s", "a")), SessionOwner{OwnerSession, "a"}, false},
		{"a node of a run started in a chat", node(Session{ID: "s", Lineage: SessionLineage{SpawnedBySessionID: "a"}}, FlowSeat{Flow: "f"}), SessionOwner{OwnerSession, "a"}, false},
		{"a node that has a hive", home(node(Session{ID: "s", Lineage: SessionLineage{SpawnedBySessionID: "a"}}, FlowSeat{Flow: "f"})), SessionOwner{OwnerSession, "a"}, false},
		{"a node of a run nobody's chat started", node(Session{ID: "s"}, FlowSeat{Flow: "f"}), SessionOwner{OwnerFlow, "f"}, false},
		{"a node of a run a schedule started", node(Session{ID: "s"}, FlowSeat{Flow: "f", Schedule: "t"}), SessionOwner{OwnerSchedule, "t"}, false},
		{"a run of a schedule", Session{ID: "s", ScheduledTaskID: "t"}, SessionOwner{OwnerSchedule, "t"}, false},
		{"work of a Bot", Session{ID: "s", BotID: "b", Lineage: SessionLineage{Kind: LineageKindRoot, SpawnedBySessionID: "chat"}}, SessionOwner{OwnerBot, "b"}, false},
		{"a Bot's chat", Session{ID: "s", BotID: "b", Lineage: SessionLineage{Kind: LineageKindBot}}, SessionOwner{OwnerBot, "b"}, false},
		{"an engine's own subagent", Session{ID: "s", Lineage: SessionLineage{Kind: LineageKindSubagent, ParentSessionID: "a"}}, SessionOwner{OwnerSession, "a"}, false},
		{"a side chat", Session{ID: "s", Lineage: SessionLineage{Kind: LineageKindSideChatFleeting, ParentSessionID: "a"}}, SessionOwner{OwnerSession, "a"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := OwnerOf(&tc.s); got != tc.want {
				t.Errorf("owner = %+v, want %+v", got, tc.want)
			}
			if got := InUserList(&tc.s); got != tc.list {
				t.Errorf("in the list = %v, want %v", got, tc.list)
			}
			tc.s.ShowInSessions = true
			may := tc.want.Kind != OwnerUser && !tc.s.IsHiddenChild() && !tc.s.IsBotChat()
			if got := MayShowInList(&tc.s); got != may {
				t.Errorf("can be taken into the list = %v, want %v", got, may)
			}
			if got := InUserList(&tc.s); got != (tc.list || may) {
				t.Errorf("in the list once taken there = %v, want %v", got, tc.list || may)
			}
		})
	}
}

func TestARowForEveryJob(t *testing.T) {
	settled := int64(9)
	run := func(id string, at int64) Session {
		return Session{ID: id, CreatedAt: at, ScheduledTaskID: "nightly"}
	}
	earlier := run("run-2", 20)
	earlier.HasUnread = true
	old := run("run-9", 90)
	old.SettledAt = &settled
	shown := helper("shown", "lead")
	shown.ShowInSessions = true
	asks := helper("asks", "part")
	asks.PendingCount, asks.PendingApprovalCount = 2, 1
	sub := Session{ID: "sub", ProviderSubagent: &ProviderSubagentMeta{Status: SubagentStatusRunning}, Lineage: SessionLineage{Kind: LineageKindSubagent, ParentSessionID: "part"}}
	since := int64(50)
	sub.ProviderSubagent.StartedAt = &since
	done := helper("done", "lead")
	done.UpdatedAt = 60
	before := helper("before", "lead")
	before.UpdatedAt = 40 // finished before any of those at work began
	fresh := helper("fresh", "lead")
	fresh.MessageCount, fresh.UpdatedAt = 0, 70 // opened, has not begun
	lost := helper("lost", "gone")
	lostAsks := helper("lost-asks", "gone")
	lostAsks.PendingCount = 1
	flow := Session{ID: "flow", PendingCount: 1, Lineage: SessionLineage{Kind: LineageKindFlowNode}, Schedulers: SessionSchedulers{Flow: &FlowSeat{Flow: "f"}}}
	botWork := Session{ID: "bot-work", BotID: "b", PendingCount: 1}

	r := RowsOf([]Session{
		{ID: "lead"}, working(helper("part", "lead"), 55), asks, sub, done, before, fresh, shown, working(helper("under-shown", "shown"), 5),
		run("run-1", 10), earlier, run("run-3", 30), old, lost, lostAsks, flow, botWork,
	})
	for id, want := range map[string]string{
		"lead": "lead", "part": "lead", "asks": "lead", "sub": "lead", "shown": "shown", "under-shown": "shown",
		"run-1": "run-3", "run-2": "run-3", "run-3": "run-3", "run-9": "run-3",
		"lost": "", "lost-asks": "lost-asks", "flow": "flow", "bot-work": "", "unknown": "",
	} {
		if got := r.Row(id); got != want {
			t.Errorf("the row of %s = %q, want %q", id, got, want)
		}
		if s := r.byID[id]; s != nil && r.Has(s) != (want == id) {
			t.Errorf("%s has a row of its own = %v, want %v", id, !(want == id), want == id)
		}
	}
	h := r.Helpers("lead")
	if h.Working != 1 || h.All != 2 || h.SinceMs != 55 {
		t.Errorf("at work = %d of %d since %d, want 1 of 2 since 55, without the subagent of a helper", h.Working, h.All, h.SinceMs)
	}
	if h.Waiting != 2 || h.Approvals != 1 || h.WaitingID != "asks" {
		t.Errorf("waiting = %+v", h)
	}
	if h := r.Helpers("shown"); h.Working != 1 || h.All != 1 {
		t.Errorf("a helper with a row counts its own helpers: %+v", h)
	}
	if h := r.Helpers("run-3"); !h.Unread || h.Working != 0 {
		t.Errorf("the row of a schedule tells of its earlier runs: %+v", h)
	}
	if got, want := inRow(r, "lead"), []string{"part", "asks", "sub", "done", "before", "fresh"}; !slices.Equal(got, want) {
		t.Errorf("in the row = %v, want %v", got, want)
	}
	var all []string
	for _, s := range r.OwnedBy(SessionOwner{OwnerSession, "lead"}) {
		all = append(all, s.ID)
	}
	if want := []string{"part", "asks", "done", "before", "fresh", "shown"}; !slices.Equal(all, want) {
		t.Errorf("helpers = %v, want %v", all, want)
	}
}

// The question of a helper reaches the user also when what it belongs to is
// settled, and for no longer than it is open.
// The archive has a row for every job too, and for what lost its owner.
func TestTheRowsOfTheArchive(t *testing.T) {
	put := func(s Session, at int64) Session {
		s.CreatedAt, s.ArchivedAt = at, &at
		return s
	}
	run := func(id, schedule string) Session { return Session{ID: id, ScheduledTaskID: schedule} }
	mine := helper("mine", "lead")
	mine.ShowInSessions = true
	archived := []Session{
		put(Session{ID: "own"}, 1), put(Session{ID: "lead"}, 1), put(mine, 1),
		put(helper("part", "lead"), 1), put(helper("of-an-open-chat", "open"), 1), put(helper("lost", "gone"), 1),
		put(run("old", "nightly"), 1), put(run("new", "nightly"), 2), put(run("earlier", "weekly"), 1),
		put(Session{ID: "work", BotID: "b"}, 1),
		put(Session{ID: "sub", Lineage: SessionLineage{Kind: LineageKindSubagent, ParentSessionID: "gone"}}, 1),
	}
	hasRow := ArchiveRows([]Session{{ID: "open"}, run("this-week", "weekly")}, archived)
	var got []string
	for i := range archived {
		if hasRow(&archived[i]) {
			got = append(got, archived[i].ID)
		}
	}
	if want := []string{"own", "lead", "mine", "lost", "new"}; !slices.Equal(got, want) {
		t.Fatalf("rows of the archive = %v, want %v", got, want)
	}
}

// An owner finds its helpers in the archive of the computer that keeps them, also
// when the owner itself is on another one with a chat of the same name.
func TestTheArchiveOfAnOwner(t *testing.T) {
	put := func(s Session, at int64) Session {
		s.ArchivedAt = &at
		return s
	}
	away := func(s Session, device string) Session {
		s.Lineage.SpawnedByDevice = device
		return s
	}
	mine := helper("mine", "lead")
	mine.ShowInSessions = true
	sessions := []Session{{ID: "lead"}, helper("open", "lead")}
	archived := []Session{
		put(helper("first", "lead"), 1), put(helper("last", "lead"), 3), put(helper("of-open", "open"), 2),
		put(mine, 1), put(helper("of-mine", "mine"), 1),
		put(away(helper("for-win", "lead"), "win"), 1), put(helper("of-for-win", "for-win"), 2),
		put(Session{ID: "sub", Lineage: SessionLineage{Kind: LineageKindSubagent, ParentSessionID: "lead"}}, 1),
		put(Session{ID: "sub-of-first", Lineage: SessionLineage{Kind: LineageKindSubagent, ParentSessionID: "first"}}, 1),
		put(Session{ID: "run", ScheduledTaskID: "nightly"}, 1), put(Session{ID: "work", BotID: "b"}, 1),
	}
	for _, tc := range []struct {
		owner SessionOwner
		home  string
		want  []string
	}{
		{SessionOwner{OwnerSession, "lead"}, "", []string{"last", "of-open", "first", "mine", "sub"}},
		{SessionOwner{OwnerSession, "lead"}, "win", []string{"of-for-win", "for-win"}},
		{SessionOwner{OwnerSession, "lead"}, "mac", nil},
		{SessionOwner{OwnerSchedule, "nightly"}, "", []string{"run"}},
		{SessionOwner{OwnerBot, "b"}, "", []string{"work"}},
	} {
		var got []string
		for _, s := range ArchivedOf(tc.owner, tc.home, sessions, archived) {
			got = append(got, s.ID)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("archive of %v on %q = %v, want %v", tc.owner, tc.home, got, tc.want)
		}
	}
}

func TestAHelperOfASettledChatAsks(t *testing.T) {
	settled := int64(9)
	asks := helper("asks", "lead")
	asks.PendingCount = 1
	sessions := []Session{{ID: "lead", SettledAt: &settled}, asks}
	if got := RowsOf(sessions).Row("asks"); got != "asks" {
		t.Errorf("the row of a question under a settled chat = %q, want its own", got)
	}
	sessions[1].PendingCount = 0
	if got := RowsOf(sessions).Row("asks"); got != "lead" {
		t.Errorf("the row after the answer = %q, want lead", got)
	}
}

// Owners that go in a circle end somewhere.
func TestOwnersInACircle(t *testing.T) {
	r := RowsOf([]Session{helper("a", "b"), helper("b", "a"), helper("c", "c")})
	if got := r.Row("a"); got != "" {
		t.Errorf("row = %q, want none", got)
	}
	if got := r.Row("c"); got != "c" {
		t.Errorf("a chat that names itself is the user's: %q", got)
	}
	if got := r.OwnedBy(SessionOwner{OwnerSession, "x"}); len(got) != 0 {
		t.Errorf("helpers = %v", got)
	}
}

// Chats of other computers name their owner with its computer, as the app does.
func TestAnOwnerOnAnotherComputer(t *testing.T) {
	r := RowsOf([]Session{{ID: "lead"}, working(helper("@win/part", "lead"), 3), {ID: "@win/lead"}, working(helper("own", "@win/lead"), 3)})
	if got := r.Row("@win/part"); got != "lead" {
		t.Errorf("row = %q, want lead", got)
	}
	if got := r.Row("own"); got != "@win/lead" {
		t.Errorf("row = %q, want @win/lead", got)
	}
}

func TestHelpersGoWithTheirRow(t *testing.T) {
	settled := int64(9)
	done := helper("done", "lead")
	done.SettledAt = &settled
	asks := helper("asks", "lead")
	asks.PendingCount = 1
	shown := helper("shown", "lead")
	shown.ShowInSessions = true
	sessions := []Session{
		{ID: "lead"}, helper("idle", "lead"), working(helper("busy", "lead"), 1), asks, done, shown,
		{ID: "copy", Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "lead"}}, helper("of-copy", "copy"),
		{ID: "run-1", CreatedAt: 1, ScheduledTaskID: "t", HasUnread: true}, {ID: "run-2", CreatedAt: 2, ScheduledTaskID: "t"},
		{ID: "sub", Lineage: SessionLineage{Kind: LineageKindSubagent, ParentSessionID: "lead"}},
	}
	for _, tc := range []struct {
		name string
		got  []string
		want []string
	}{
		{"settle", ResolveSessionFamilySettleIDs(sessions, nil, "lead"), []string{"lead", "copy", "idle", "of-copy"}},
		{"archive", ResolveSessionFamilyArchiveIDs(sessions, nil, "lead"), []string{"lead", "copy", "idle", "busy", "asks", "done", "of-copy"}},
		{"settle one helper", ResolveSessionFamilySettleIDs(sessions, nil, "idle"), []string{"idle"}},
		{"settle a schedule", ResolveSessionFamilySettleIDs(sessions, nil, "run-2"), []string{"run-2", "run-1"}},
		{"read a schedule", ResolveSessionFamilyUnreadIDs(sessions, nil, "run-2"), []string{"run-1"}},
		{"still at work", ResolveSessionFamilyActiveChildIDs(sessions, nil, "lead"), []string{"idle", "busy", "asks", "done", "copy"}},
	} {
		if !slices.Equal(tc.got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, tc.got, tc.want)
		}
	}
}

// Five thousand chats, half of them helpers, as the user's computers hold.
func BenchmarkRowsOf(b *testing.B) {
	sessions := make([]Session, 0, 5000)
	for i := range 2500 {
		id := fmt.Sprintf("chat-%d", i)
		h := helper(fmt.Sprintf("helper-%d", i), fmt.Sprintf("chat-%d", i/20))
		sessions = append(sessions, Session{ID: id, CreatedAt: int64(i)}, h)
	}
	b.ReportAllocs()
	for b.Loop() {
		RowsOf(sessions)
	}
}

// Reading the newest run of a schedule is reading the schedule: what earlier
// runs had to say before that marks the row no more.
func TestReadingTheNewestRunReadsTheSchedule(t *testing.T) {
	read := int64(200)
	runs := []Session{
		{ID: "old", ScheduledTaskID: "nightly", CreatedAt: 10, UpdatedAt: 100, HasUnread: true},
		{ID: "new", ScheduledTaskID: "nightly", CreatedAt: 150, UpdatedAt: 160},
	}
	if !RowsOf(runs).Helpers("new").Unread {
		t.Error("an unread earlier run does not mark the schedule's row")
	}
	runs[1].LastReadAt = &read
	if RowsOf(runs).Helpers("new").Unread {
		t.Error("the row stays marked after the user read the newest run")
	}
	runs[0].UpdatedAt = 300
	if !RowsOf(runs).Helpers("new").Unread {
		t.Error("an earlier run that ended later does not mark the row")
	}
}

func TestFlowStepAt(t *testing.T) {
	for _, c := range []struct {
		steps  string
		at, of int
	}{{"", 0, 0}, {"n...", 1, 4}, {"ddn.", 3, 4}, {"dw", 2, 2}, {"dddd", 4, 4}, {"....", 1, 4}, {"dd..", 2, 4}} {
		if at, of := FlowStepAt(c.steps); at != c.at || of != c.of {
			t.Errorf("FlowStepAt(%q) = %d of %d, want %d of %d", c.steps, at, of, c.at, c.of)
		}
	}
}
