//go:build !ios && !android

package room

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"pgregory.net/rapid"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongdb"
)

// fakeHost is the organizer's whole view of Kong in tests. It embeds a nil
// SchedulerHost, so any call beyond looking up and marking sessions and
// waking them panics: the organizer starts no session, resolves no model,
// and calls no model itself (docs/specs/hive.md 12).
type fakeHost struct {
	agentsvc.SchedulerHost
	t        failer
	dir      string
	mu       sync.Mutex
	sessions map[string]*agentproto.Session
	pending  []fakeWake
	renewed  []string // sessions whose asks the person's words renewed
}

func (h *fakeHost) RenewAsks(sessionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.renewed = append(h.renewed, sessionID)
}

type fakeWake struct{ sessionID, prompt string }

// failer is what *testing.T and *rapid.T share.
type failer interface {
	Helper()
	Fatal(args ...any)
	Fatalf(format string, args ...any)
}

func newFakeHost(t testing.TB, sessions ...string) *fakeHost {
	h := &fakeHost{t: t, dir: t.TempDir(), sessions: map[string]*agentproto.Session{}}
	for _, id := range sessions {
		h.sessions[id] = &agentproto.Session{ID: id, Status: "idle"}
	}
	return h
}

func (h *fakeHost) StateDir() string { return h.dir }

func (h *fakeHost) Gateway() agentsvc.MCPGateway { return nil }

func (h *fakeHost) FindSession(id string) (agentproto.Session, agentproto.Project, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[id]
	if !ok {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	return agentproto.CloneSession(*s), agentproto.Project{}, true
}

func (h *fakeHost) UpdateSession(id string, fn func(*agentproto.Session)) (agentproto.Session, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[id]
	if !ok {
		return agentproto.Session{}, agentsvc.ErrSessionNotFound
	}
	fn(s)
	return agentproto.CloneSession(*s), nil
}

// WakeSession queues the wake. A second wake for a session whose first has
// not started yet would wake it twice for one thing.
func (h *fakeHost) WakeSession(_ context.Context, id, prompt string, _ *agentproto.ExecutionProfile, _ *agentproto.HandoffBundle) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, w := range h.pending {
		if w.sessionID == id {
			h.t.Fatalf("%s woken again before its last wake started", id)
		}
	}
	if !agentproto.IsSystemEventPrompt(prompt) {
		h.t.Fatalf("a room wake is not a system event: %q", prompt)
	}
	h.pending = append(h.pending, fakeWake{id, prompt})
	return nil
}

func (h *fakeHost) next() (fakeWake, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.pending) == 0 {
		return fakeWake{}, false
	}
	w := h.pending[0]
	h.pending = h.pending[1:]
	return w, true
}

func (h *fakeHost) setStatus(id, status string) {
	h.mu.Lock()
	h.sessions[id].Status = status
	h.mu.Unlock()
}

func (h *fakeHost) session(id string) *agentproto.Session {
	s, _, _ := h.FindSession(id)
	return &s
}

func newModule(t testing.TB, h *fakeHost) *Module {
	m := startModule(t, h)
	t.Cleanup(func() { _ = m.db.Close() })
	return m
}

func startModule(t failer, h *fakeHost) *Module {
	db, err := kongdb.OpenStateDir(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	m := New(h, Options{DB: db})
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m
}

// turn runs one member turn: it starts (the room brief is built), the
// member acts, and the turn ends with status.
func turn(t failer, h *fakeHost, m *Module, sessionID string, act func(brief string), status, reply string) {
	h.setStatus(sessionID, "running")
	plan := &agentsvc.TurnPlan{IsSchedulerTurn: true}
	if err := m.BeforeTurnStart(context.Background(), h.session(sessionID), plan); err != nil {
		t.Fatal(err)
	}
	brief := strings.Join(plan.UserTurnContext, "\n")
	if act != nil {
		act(brief)
	}
	h.setStatus(sessionID, "idle")
	if err := m.OnSessionIdle(context.Background(), h.session(sessionID), agentsvc.TurnOutcome{Status: status, AssistantItemText: reply}); err != nil {
		t.Fatal(err)
	}
}

func (m *Module) offerFor(roomID, member string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for task, to := range m.rooms[roomID].offer {
		if to == member {
			return task
		}
	}
	return ""
}

func (m *Module) rounds(roomID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rooms[roomID].rounds
}

// TestProp_OrganizerKeepsEveryTaskSomewhere is Group 2's check
// (docs/specs/hive.md 10): members take, finish, give back, ask, talk, fail,
// and stop at random. Whenever the room falls quiet and is not waiting for
// the person, every task is done, asking the person, or free but stopped at
// for the person; nothing is left held by a member that stopped. Nobody is
// woken twice for one thing, the organizer makes no model call, and no
// more than 60 wakes happen without the person.
func TestProp_OrganizerKeepsEveryTaskSomewhere(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		n := rapid.IntRange(1, 4).Draw(rt, "members")
		var sessions []string
		for i := range n {
			sessions = append(sessions, fmt.Sprintf("s%d", i+1))
		}
		h := newFakeHost(t, sessions...)
		h.t = rt
		m := startModule(rt, h)
		defer m.db.Close()
		var specs []MemberSpec
		for _, s := range sessions {
			specs = append(specs, MemberSpec{SessionID: s, Agent: rapid.SampledFrom(genAgents).Draw(rt, "agent")})
		}
		room, err := m.Open(context.Background(), OpenOptions{ProjectID: "p", Title: "Fix uploads", Goal: "Stop timeouts", Members: specs, Opening: "Please fix the uploads"})
		if err != nil {
			rt.Fatalf("open: %v", err)
		}
		id := room.ID
		memberOf := map[string]string{}
		for _, mem := range room.Members {
			memberOf[mem.SessionID] = mem.ID
		}
		var adds []agentproto.RoomTaskAdd
		for i := range rapid.IntRange(1, 5).Draw(rt, "tasks") {
			add := agentproto.RoomTaskAdd{Title: fmt.Sprintf("Part %d", i+1)}
			if i > 0 && rapid.IntRange(0, 2).Draw(rt, "needs") == 0 {
				add.Needs = []string{fmt.Sprintf("t%d", rapid.IntRange(1, i).Draw(rt, "need"))}
			}
			if rapid.Bool().Draw(rt, "changes") {
				add.Changes = []string{rapid.SampledFrom(genPaths[:4]).Draw(rt, "path")}
			}
			adds = append(adds, add)
		}
		if _, err := m.AddTasks(context.Background(), id, agentproto.RoomAuthorPerson, adds); err != nil {
			rt.Fatalf("add tasks: %v", err)
		}
		sinceperson := 0
		for step := 0; step < 400; step++ {
			w, ok := h.next()
			if !ok {
				checkQuiet(rt, m, id)
				if !personActs(rt, m, id) {
					break
				}
				sinceperson = 0
				continue
			}
			sinceperson++
			if sinceperson > maxRounds+1 {
				rt.Fatalf("%d wakes without the person", sinceperson)
			}
			member := memberOf[w.sessionID]
			status := rapid.SampledFrom([]string{"completed", "completed", "completed", "completed", "completed", "completed", "failed", "interrupted"}).Draw(rt, "status")
			turn(rt, h, m, w.sessionID, func(brief string) {
				if !strings.Contains(brief, "<kong_room>") {
					rt.Fatalf("a member's turn has no room brief")
				}
				memberActs(rt, m, id, member, brief)
			}, status, rapid.SampledFrom([]string{"", "PASS", "Done: it works"}).Draw(rt, "reply"))
		}
	})
}

// memberActs does what a member might do in a turn.
func memberActs(rt *rapid.T, m *Module, roomID, member, brief string) {
	ctx := context.Background()
	if task := m.offerFor(roomID, member); task != "" {
		if !strings.Contains(brief, "Kong offers you task "+task) {
			rt.Fatalf("offered %s but the brief does not say so:\n%s", task, brief)
		}
		if rapid.IntRange(0, 3).Draw(rt, "take") > 0 {
			_ = m.ChangeTask(ctx, roomID, member, agentproto.RoomTaskChange{Task: task, Action: agentproto.RoomTaskTake})
		}
	}
	room, _ := m.Room(roomID)
	for _, t := range room.Tasks {
		if t.Holder != member || t.State != agentproto.RoomTaskDoing {
			continue
		}
		c := agentproto.RoomTaskChange{Task: t.ID}
		switch rapid.IntRange(0, 9).Draw(rt, "work") {
		case 0, 1, 2, 3:
			c.Action, c.Result = agentproto.RoomTaskFinish, "Done: "+t.Title
		case 4:
			c.Action, c.Reason = agentproto.RoomTaskDrop, "stuck"
		case 5:
			c.Action, c.Question = agentproto.RoomTaskAsk, "Which endpoint?"
		case 6:
			c.Action, c.Step = agentproto.RoomTaskStep, "testing"
		default:
			continue // stops while holding it
		}
		_ = m.ChangeTask(ctx, roomID, member, c)
	}
	switch rapid.IntRange(0, 9).Draw(rt, "extra") {
	case 0:
		other := rapid.SampledFrom(room.Members).Draw(rt, "other")
		_ = m.Say(ctx, roomID, member, agentproto.RoomSay{Text: "@" + other.Name + " can you look?"})
	case 1:
		_, _ = m.AddTasks(ctx, roomID, member, []agentproto.RoomTaskAdd{{Title: "Follow up"}})
	}
}

// personActs is the person stepping in once the room is quiet. It reports
// false when there is nothing left for the person to do.
func personActs(rt *rapid.T, m *Module, roomID string) bool {
	ctx := context.Background()
	room, _ := m.Room(roomID)
	for _, t := range room.Tasks {
		if t.State == agentproto.RoomTaskAsking {
			return m.ChangeTask(ctx, roomID, agentproto.RoomAuthorPerson, agentproto.RoomTaskChange{Task: t.ID, Action: agentproto.RoomTaskAnswer, Answer: "the new one"}) == nil
		}
	}
	if room.State == agentproto.RoomStatePaused || slices.ContainsFunc(room.Tasks, func(t agentproto.RoomTask) bool { return t.Waiting }) {
		if rapid.IntRange(0, 2).Draw(rt, "person_stops") == 0 {
			return false
		}
		return m.Say(ctx, roomID, agentproto.RoomAuthorPerson, agentproto.RoomSay{Text: "Keep going"}) == nil
	}
	return false
}

// checkQuiet holds whenever nobody is woken and nobody works.
func checkQuiet(rt *rapid.T, m *Module, roomID string) {
	room, _ := m.Room(roomID)
	if room.State != agentproto.RoomStateWorking {
		return
	}
	m.mu.Lock()
	s := m.rooms[roomID].state.Clone()
	m.mu.Unlock()
	for i := range s.tasks {
		t := &s.tasks[i]
		switch t.State {
		case agentproto.RoomTaskDone, agentproto.RoomTaskAsking:
		case agentproto.RoomTaskDoing:
			rt.Fatalf("quiet room, but %s is still held by %s", t.ID, t.Holder)
		case agentproto.RoomTaskOpen:
			if _, blocked := s.overlapping(t); t.Waiting || !s.needsMet(t) || blocked {
				continue
			}
			if !slices.ContainsFunc(s.members, func(mem agentproto.RoomMember) bool { return s.canWork(mem.ID) && (t.For == "" || t.For == mem.ID) }) {
				continue
			}
			m.mu.Lock()
			lr := m.rooms[roomID]
			dump := fmt.Sprintf("offer=%v passed=%v given=%v queued=%v rounds=%d", lr.offer, lr.passed, lr.given, lr.queued, lr.rounds)
			m.mu.Unlock()
			var tasks []string
			for _, o := range s.tasks {
				tasks = append(tasks, fmt.Sprintf("%s:%s:%s:needs%v:ch%v:w%v", o.ID, o.State, o.Holder, o.Needs, o.Changes, o.Waiting))
			}
			var mems []string
			for _, mem := range s.members {
				mems = append(mems, fmt.Sprintf("%s:left%v:trouble%q", mem.ID, mem.Left, mem.Trouble))
			}
			rt.Fatalf("quiet room, but free task %s was never settled\ntasks %v\nmembers %v\n%s", t.ID, tasks, mems, dump)
		}
	}
}

func openTestRoom(t *testing.T, h *fakeHost, m *Module, sessions ...string) agentproto.Room {
	t.Helper()
	var specs []MemberSpec
	for _, s := range sessions {
		specs = append(specs, MemberSpec{SessionID: s, Agent: "codex"})
	}
	room, err := m.Open(context.Background(), OpenOptions{ProjectID: "p", Title: "Fix uploads", Goal: "Stop timeouts", Members: specs})
	if err != nil {
		t.Fatal(err)
	}
	return room
}

func TestOpenWakesTheOpenerWithTheSplit(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1", "s2")
	if room.Members[0].Name == "" || room.Members[0].Name == room.Members[1].Name {
		t.Fatalf("members need their own names: %+v", room.Members)
	}
	if b := h.session("s1").Schedulers.Room; b == nil || b.RoomID != room.ID || b.MemberID != "m1" {
		t.Fatalf("s1 is not marked as m1 of the room: %+v", b)
	}
	w, ok := h.next()
	if !ok || w.sessionID != "s1" {
		t.Fatalf("the opener is woken first, got %+v", w)
	}
	if _, more := h.next(); more {
		t.Fatalf("only the opener starts by default")
	}
	turn(t, h, m, "s1", func(brief string) {
		if !strings.Contains(brief, "You are the opener") {
			t.Fatalf("the opener is told to split the job:\n%s", brief)
		}
		if _, err := m.AddTasks(context.Background(), room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Client side", Changes: []string{"client"}}, {Title: "Server side", Changes: []string{"server"}}}); err != nil {
			t.Fatal(err)
		}
		if err := m.ChangeTask(context.Background(), room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake}); err != nil {
			t.Fatal(err)
		}
	}, "completed", "")
	// The other member is offered the free part while the opener works on its own.
	if w, ok := h.next(); !ok || w.sessionID != "s2" {
		t.Fatalf("the free part is offered to s2, got %+v", w)
	}
	if got := m.offerFor(room.ID, "m2"); got != "t2" {
		t.Fatalf("offer for m2 = %q, want t2", got)
	}
}

func TestATaskNobodyTakesGoesToOneMemberThenThePerson(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1", "s2")
	turn(t, h, m, "s1", func(string) {
		_, _ = m.AddTasks(context.Background(), room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Hard part"}})
	}, "completed", "")
	// Offered to each member once; both let it go by.
	var offered []string
	for {
		w, ok := h.next()
		if !ok {
			break
		}
		offered = append(offered, w.sessionID)
		turn(t, h, m, w.sessionID, nil, "completed", "")
		if len(offered) > 4 {
			break
		}
	}
	r, _ := m.Room(room.ID)
	t1 := r.Tasks[0]
	// Then given to one member once; it stops twice holding it; the room stops at it.
	if !t1.Waiting || t1.State != agentproto.RoomTaskOpen {
		t.Fatalf("after everybody let it go and the given member could not do it, it waits for the person: %+v (wakes %v)", t1, offered)
	}
	if !slices.Contains(offered, "s1") || !slices.Contains(offered, "s2") {
		t.Fatalf("each member is offered the task: %v", offered)
	}
}

func TestStoppingAMemberPausesTheRoom(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1", "s2")
	h.next()
	turn(t, h, m, "s1", nil, "interrupted", "")
	if r, _ := m.Room(room.ID); r.State != agentproto.RoomStatePaused {
		t.Fatalf("state %s after the person stopped a member, want paused", r.State)
	}
	_, _ = m.AddTasks(context.Background(), room.ID, agentproto.RoomAuthorPerson, []agentproto.RoomTaskAdd{{Title: "Part"}})
	if _, ok := h.next(); ok {
		t.Fatalf("a paused room wakes nobody")
	}
	if err := m.Say(context.Background(), room.ID, agentproto.RoomAuthorPerson, agentproto.RoomSay{Text: "Go on"}); err != nil {
		t.Fatal(err)
	}
	if r, _ := m.Room(room.ID); r.State != agentproto.RoomStateWorking {
		t.Fatalf("the person speaking lets the room go on, got %s", r.State)
	}
}

func TestTheRoomPausesAfterSixtyRoundsWithoutThePerson(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1", "s2")
	names := map[string]string{"s1": room.Members[1].Name, "s2": room.Members[0].Name}
	ids := map[string]string{"s1": "m1", "s2": "m2"}
	wakes := 0
	for {
		w, ok := h.next()
		if !ok {
			break
		}
		wakes++
		if wakes > 200 {
			t.Fatalf("the room never paused")
		}
		// Two members keep waking each other.
		turn(t, h, m, w.sessionID, func(string) {
			_ = m.Say(context.Background(), room.ID, ids[w.sessionID], agentproto.RoomSay{Text: "@" + names[w.sessionID] + " your turn"})
		}, "completed", "")
	}
	r, _ := m.Room(room.ID)
	if wakes != maxRounds || r.State != agentproto.RoomStatePaused || !strings.Contains(r.PausedWhy, "60 rounds") {
		t.Fatalf("%d wakes, state %s (%q); want %d wakes then a pause", wakes, r.State, r.PausedWhy, maxRounds)
	}
	if err := m.Say(context.Background(), room.ID, agentproto.RoomAuthorPerson, agentproto.RoomSay{Text: "Carry on", To: "m1"}); err != nil {
		t.Fatal(err)
	}
	if m.rounds(room.ID) != 1 {
		t.Fatalf("the person speaking starts the count over: %d", m.rounds(room.ID))
	}
	// The reply to the person goes back to the person; PASS does not.
	w, _ := h.next()
	turn(t, h, m, w.sessionID, nil, "completed", "Carrying on: next I fix the retry")
	rows, _ := m.db.LoadRoomRecords(room.ID, 0, 0)
	last, _ := DecodeRecord(rows[len(rows)-1])
	if last.Kind != agentproto.RoomRecordSay || last.Say.To != agentproto.RoomAuthorPerson || last.Author != "m1" {
		t.Fatalf("the member's reply goes back to the person, last record %+v", last)
	}
}

func TestRoomsComeBackAfterARestart(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1", "s2")
	h.next()
	turn(t, h, m, "s1", func(string) {
		_, _ = m.AddTasks(context.Background(), room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Part"}})
		_ = m.ChangeTask(context.Background(), room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
		h.setStatus("s1", "running")
	}, "completed", "")
	want, _ := m.Room(room.ID)
	h.pending = nil

	// Kong restarts while m1 holds t1; its turn never ended.
	h.setStatus("s1", "idle")
	m2 := New(h, Options{DB: m.db})
	if err := m2.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, ok := m2.Room(room.ID)
	if !ok || got.LastSeq != want.LastSeq || got.Tasks[0].Holder != "m1" {
		t.Fatalf("room after restart %+v, want %+v", got, want)
	}
	if w, ok := h.next(); !ok || w.sessionID != "s1" {
		t.Fatalf("the member whose task the restart interrupted is reminded once, got %+v", w)
	}
}

func TestInviteAddsMembersWhoGetTheFreeWork(t *testing.T) {
	h := newFakeHost(t, "s1", "s2", "s3")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1")
	h.next()
	turn(t, h, m, "s1", func(string) {
		_, _ = m.AddTasks(context.Background(), room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "One", Changes: []string{"a"}}, {Title: "Two", Changes: []string{"b"}}})
		_ = m.ChangeTask(context.Background(), room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
		if _, err := m.Invite(context.Background(), room.ID, "m1", []MemberSpec{{SessionID: "s2", Agent: "kimi"}}); err != nil {
			t.Fatal(err)
		}
	}, "completed", "")
	if _, err := m.Invite(context.Background(), room.ID, "m2", []MemberSpec{{SessionID: "s3", Agent: "gemini"}}); err == nil {
		t.Fatalf("a member that is not the opener cannot add members")
	}
	if b := h.session("s2").Schedulers.Room; b == nil || b.MemberID != "m2" {
		t.Fatalf("s2 is not marked as m2: %+v", b)
	}
	if got := m.offerFor(room.ID, "m2"); got != "t2" {
		t.Fatalf("the new member is offered the free task, got %q", got)
	}
}
