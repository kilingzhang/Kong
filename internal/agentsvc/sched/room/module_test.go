//go:build !ios && !android

package room

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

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
	failed   []string // sessions whose waiting asks failed
	stopped  []string // sessions whose turn Kong stopped
	updated  []string // sessions Kong changed
	root     string   // the project's folder
}

func (h *fakeHost) InterruptSession(_ context.Context, sessionID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopped = append(h.stopped, sessionID)
	return nil
}

func (h *fakeHost) FailAsksTo(sessionID, _ string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failed = append(h.failed, sessionID)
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
	return agentproto.CloneSession(*s), agentproto.Project{ID: s.ProjectID, RootPath: h.root}, true
}

func (h *fakeHost) UpdateSession(id string, fn func(*agentproto.Session)) (agentproto.Session, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[id]
	if !ok {
		return agentproto.Session{}, agentsvc.ErrSessionNotFound
	}
	h.updated = append(h.updated, id)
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
	turnOutcome(t, h, m, sessionID, act, agentsvc.TurnOutcome{Status: status, AssistantItemText: reply})
}

// turnOutcome is turn with everything the turn did, as Kong observed it.
func turnOutcome(t failer, h *fakeHost, m *Module, sessionID string, act func(brief string), outcome agentsvc.TurnOutcome) {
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
	if err := m.OnSessionIdle(context.Background(), h.session(sessionID), outcome); err != nil {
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
	if m.concludes(roomID, member, "") {
		if !strings.Contains(brief, "you review the whole") {
			rt.Fatalf("%s reviews, but its brief does not say so:\n%s", member, brief)
		}
		if rapid.IntRange(0, 2).Draw(rt, "finish_review") > 0 {
			if _, err := m.FinishReview(ctx, roomID, member, "It holds together\nEvery part is in"); err != nil {
				rt.Fatalf("the reviewer could not finish: %v", err)
			}
			return
		}
	}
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
		_, _ = m.AddTasks(ctx, roomID, member, []agentproto.RoomTaskAdd{{Title: "Follow up", Changes: []string{"follow"}}})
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

// checkQuiet holds whenever nobody is woken and nobody works. A room whose
// tasks are all done is reviewed; a review nobody works on was handed on or
// paused the room.
func checkQuiet(rt *rapid.T, m *Module, roomID string) {
	room, _ := m.Room(roomID)
	if room.State == agentproto.RoomStateReviewing {
		rt.Fatalf("quiet room, but %s neither finished the review nor was it handed on", room.Reviewer)
	}
	if room.State != agentproto.RoomStateWorking {
		return
	}
	if len(room.Tasks) > 0 && !slices.ContainsFunc(room.Tasks, func(t agentproto.RoomTask) bool { return t.State != agentproto.RoomTaskDone }) {
		rt.Fatalf("quiet room, but every task is done and nobody reviews the whole")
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
		_, _ = m.AddTasks(context.Background(), room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Hard part", Changes: []string{"hard"}}})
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
	// A member that says PASS in the room instead says nothing.
	if err := m.Say(context.Background(), room.ID, "m2", agentproto.RoomSay{Text: " pass "}); err != nil {
		t.Fatal(err)
	}
	if r, _ := m.Room(room.ID); r.LastSeq != last.Seq {
		t.Fatalf("PASS is no message: last seq %d, want %d", r.LastSeq, last.Seq)
	}
}

func TestRoomsComeBackAfterARestart(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1", "s2")
	h.next()
	turn(t, h, m, "s1", func(string) {
		_, _ = m.AddTasks(context.Background(), room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Part", Changes: []string{"part"}}})
		_ = m.ChangeTask(context.Background(), room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
		h.setStatus("s1", "running")
	}, "completed", "")
	want, _ := m.Room(room.ID)
	h.pending = nil

	// Kong restarts while m1 holds t1; its turn never ended.
	h.setStatus("s1", "idle")
	h.updated = nil
	m2 := New(h, Options{DB: m.db})
	if err := m2.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(h.updated) != 0 {
		t.Fatalf("members already in the room are left as they are, so they do not move up the sidebar: %v", h.updated)
	}
	got, ok := m2.Room(room.ID)
	if !ok || got.LastSeq != want.LastSeq || got.Tasks[0].Holder != "m1" {
		t.Fatalf("room after restart %+v, want %+v", got, want)
	}
	if w, ok := h.next(); !ok || w.sessionID != "s1" {
		t.Fatalf("the member whose task the restart interrupted is reminded once, got %+v", w)
	}
	// The checks it runs from then on are still its task's.
	turnOutcome(t, h, m2, "s1", nil, agentsvc.TurnOutcome{Status: "completed", TurnItems: []agentproto.TurnItem{
		command("go test ./...", 0, ""),
	}})
	if got, _ := m2.Room(room.ID); len(got.Tasks[0].Checks) != 1 {
		t.Fatalf("a check after a restart counts for the task under way: %+v", got.Tasks[0].Checks)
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

// An ended room is no longer organized, but it stays whole wherever it shows:
// what Kong announces at the end, the list, and the list after a restart all
// carry its members and the Bot that opened it.
func TestAnEndedRoomStaysWhole(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "s1", "s2")
	db, err := kongdb.OpenStateDir(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	var announced []agentproto.Room
	var m *Module
	m = New(h, Options{DB: db, OnChanged: func(id string) {
		// Kong reads the room after the change, once the module let go.
		go func() {
			if r, ok := m.Room(id); ok {
				h.mu.Lock()
				announced = append(announced, r)
				h.mu.Unlock()
			}
		}()
	}})
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	room, err := m.Open(ctx, OpenOptions{ProjectID: "p", Title: "Fix uploads", Goal: "Stop timeouts", Bot: "bot-1", Members: []MemberSpec{
		{SessionID: "s1", Agent: "codex"}, {SessionID: "s2", Agent: "codex"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.End(ctx, room.ID); err != nil {
		t.Fatal(err)
	}
	whole := func(where string, r agentproto.Room) {
		t.Helper()
		if r.State != agentproto.RoomStateEnded || len(r.Members) != 2 || r.Bot != "bot-1" {
			t.Fatalf("%s: %s with %d members, bot %q; want the ended room whole", where, r.State, len(r.Members), r.Bot)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		h.mu.Lock()
		var last agentproto.Room
		if len(announced) > 0 {
			last = announced[len(announced)-1]
		}
		h.mu.Unlock()
		if last.State == agentproto.RoomStateEnded {
			whole("announced", last)
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the end is never announced")
		}
		time.Sleep(10 * time.Millisecond)
	}
	rooms, err := m.Rooms("")
	if err != nil || len(rooms) != 1 {
		t.Fatalf("rooms: %+v %v", rooms, err)
	}
	whole("listed", rooms[0])
	_ = db.Close()

	again := newModule(t, h)
	rooms, err = again.Rooms("")
	if err != nil || len(rooms) != 1 {
		t.Fatalf("rooms after a restart: %+v %v", rooms, err)
	}
	whole("listed after a restart", rooms[0])
	if _, _, bound := again.RoomOf("s1"); bound {
		t.Fatal("an ended room binds its members again after a restart")
	}
}

func TestDeletedRoomIsGoneForGood(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "s1", "s2", "s3", "s4")
	m := newModule(t, h)
	going, err := m.Open(ctx, OpenOptions{ProjectID: "p", Title: "Fix uploads", Goal: "Stop timeouts", Members: []MemberSpec{
		{SessionID: "s1", Agent: "codex"}, {SessionID: "s2", Agent: "codex"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	ended, err := m.Open(ctx, OpenOptions{ProjectID: "p", Title: "Old work", Goal: "Done", Members: []MemberSpec{
		{SessionID: "s3", Agent: "codex"}, {SessionID: "s4", Agent: "codex"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.End(ctx, ended.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{going.ID, ended.ID} {
		r, err := m.Delete(ctx, id)
		if err != nil || r.ID != id || len(r.Members) != 2 {
			t.Fatalf("delete %s: %+v %v", id, r, err)
		}
		if _, ok := m.Room(id); ok {
			t.Fatalf("%s still shows after it was deleted", id)
		}
	}
	if _, err := m.Delete(ctx, going.ID); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("deleting twice: %v, want ErrNoRoom", err)
	}
	if _, _, bound := m.RoomOf("s1"); bound {
		t.Fatal("a deleted room keeps its members")
	}
	if s, _, _ := h.FindSession("s1"); s.Schedulers.Room != nil {
		t.Fatal("a member's session still names the deleted room")
	}
	if rooms, err := m.Rooms(""); err != nil || len(rooms) != 0 {
		t.Fatalf("rooms: %+v %v", rooms, err)
	}
	if rooms, err := newModule(t, h).Rooms(""); err != nil || len(rooms) != 0 {
		t.Fatalf("rooms after a restart: %+v %v", rooms, err)
	}
}

func TestRoomTitlesFromTheGoalAreShort(t *testing.T) {
	for goal, want := range map[string]string{
		"Build a small ledger CLI: read a CSV of transactions, sum them by category, and print a report.": "Build a small ledger CLI",
		"fix the upload timeouts\nThey started last week.":                                                "Fix the upload timeouts",
		"Make the settings page load faster on old phones without changing how it looks":                  "Make the settings page load…",
		"修复上传超时，然后补上测试":                                                                                   "修复上传超时",
		"Refactor": "Refactor",
		"Say in one sentence what greet.py does. Change no files.": "Say in one sentence what…",
		"Bump Go to 1.27.5, then rebuild":                          "Bump Go to 1.27.5",
		"todo.json or SQLite? Say why":                             "todo.json or SQLite",
		"iPhone layout breaks":                                     "iPhone layout breaks",
		"done 命令删掉的任务要不要放进回收站？各自说说理由。":                             "done 命令删掉的任务要不要放进回收站",
	} {
		if got := shortTitle(goal); got != want {
			t.Errorf("shortTitle(%q) = %q, want %q", goal, got, want)
		}
	}
}

// A member that stops without putting anything in the room, when the room
// has no tasks and nobody works, is reminded once; the second time the room
// pauses for the person instead of showing Working with nothing going on.
func TestARoomThatStandsStillPausesForThePerson(t *testing.T) {
	h := newFakeHost(t, "s1")
	m := newModule(t, h)
	room, err := m.Open(context.Background(), OpenOptions{ProjectID: "p", Title: "Explain greet", Goal: "Say what greet.py does", Members: []MemberSpec{{SessionID: "s1", Agent: "codex"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := h.next(); !ok {
		t.Fatal("the opener is not woken")
	}
	// It answers in its own chat and uses none of the room's tools.
	turn(t, h, m, "s1", nil, "completed", "greet.py says hello.")
	w, ok := h.next()
	if !ok || !strings.Contains(w.prompt, "nothing on its list") {
		t.Fatalf("wake = %+v, %v; want one reminder", w, ok)
	}
	turn(t, h, m, "s1", nil, "completed", "Done.")
	if w, ok := h.next(); ok {
		t.Fatalf("woken again: %q", w.prompt)
	}
	r, _ := m.Room(room.ID)
	if r.State != agentproto.RoomStatePaused || r.PausedBy != agentproto.RoomAuthorKong || !strings.Contains(r.PausedWhy, "stopped twice") {
		t.Fatalf("room %s, paused by %q: %q; want it paused for the person", r.State, r.PausedBy, r.PausedWhy)
	}
}

func TestThePersonsPlainWordGoesToTheLeadOnly(t *testing.T) {
	h := newFakeHost(t, "s1", "s2", "s3")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1", "s2", "s3")
	if room.Lead != "m1" || room.Home != "s1" {
		t.Fatalf("the room lives in its first member's chat, which leads: lead %q home %q", room.Lead, room.Home)
	}
	w, _ := h.next()
	turn(t, h, m, w.sessionID, func(brief string) {
		if !strings.Contains(brief, "You are the lead") {
			t.Fatalf("the lead is told it hears the person's plain words:\n%s", brief)
		}
	}, "completed", "")
	ctx := context.Background()
	woken := func() []string {
		var out []string
		for {
			w, ok := h.next()
			if !ok {
				return out
			}
			out = append(out, w.sessionID)
			turn(t, h, m, w.sessionID, nil, "completed", "")
		}
	}
	woken()

	if err := m.PersonSay(ctx, room.ID, "", agentproto.RoomSay{Text: "Check the tray icon"}); err != nil {
		t.Fatal(err)
	}
	if got := woken(); !slices.Equal(got, []string{"s1"}) {
		t.Fatalf("a plain word wakes the lead alone, woke %v", got)
	}
	// The others read the person's words to the lead the next time they look.
	if out := fmt.Sprint(call(t, m, "s3", ToolRead, `{}`)); !strings.Contains(out, "The person to "+room.Members[0].Name+", the lead: Check the tray icon") {
		t.Fatalf("a member sees what the person told the lead: %s", out)
	}
	if err := m.PersonSay(ctx, room.ID, room.Members[1].Name, agentproto.RoomSay{Text: "Look at Windows"}); err != nil {
		t.Fatal(err)
	}
	if got := woken(); !slices.Equal(got, []string{"s2"}) {
		t.Fatalf("a word to one member wakes that member, woke %v", got)
	}
	if err := m.PersonSay(ctx, room.ID, "everyone", agentproto.RoomSay{Text: "Anything else?"}); err != nil {
		t.Fatal(err)
	}
	got := woken()
	slices.Sort(got)
	if !slices.Equal(got, []string{"s1", "s2", "s3"}) {
		t.Fatalf("a word to everyone wakes every member, woke %v", got)
	}

}

func TestTalkingToTheLeadKeepsAFinishedRoomFinished(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1", "s2")
	ctx := context.Background()
	m.mu.Lock()
	lr := m.rooms[room.ID]
	recs := []agentproto.RoomRecord{
		{Author: "m1", Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: "t1", Title: "Fix it"}},
		{Author: "m1", Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake}},
		{Author: "m1", Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskFinish, Result: "Fixed."}},
		{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordReview, Review: &agentproto.RoomReview{Reviewer: "m2", Tasks: []string{"t1"}}},
		{Author: "m2", Kind: agentproto.RoomRecordFinished, Finished: &agentproto.RoomFinished{Conclusion: "Done."}},
	}
	if err := m.commitLocked(lr, recs...); err != nil {
		m.mu.Unlock()
		t.Fatal(err)
	}
	m.mu.Unlock()
	if err := m.PersonSay(ctx, room.ID, "", agentproto.RoomSay{Text: "Now add a release note"}); err != nil {
		t.Fatal(err)
	}
	if r, _ := m.Room(room.ID); r.State != agentproto.RoomStateFinished {
		t.Fatalf("talking to the lead after the job keeps the room finished, got %s", r.State)
	}
	if err := m.PersonRemove(ctx, room.ID, "m1", ""); !errors.Is(err, ErrDenied) {
		t.Fatalf("the lead is the chat itself and is not removed: %v", err)
	}
	if err := m.PersonSay(ctx, room.ID, "everyone", agentproto.RoomSay{Text: "One more round, please"}); err != nil {
		t.Fatal(err)
	}
	if r, _ := m.Room(room.ID); r.State != agentproto.RoomStateWorking {
		t.Fatalf("a word to every member takes the room up again, got %s", r.State)
	}
}
