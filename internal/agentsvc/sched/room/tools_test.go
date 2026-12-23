//go:build !ios && !android

package room

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// starts is a MemberStarter that adds idle sessions to the fake host and
// remembers what it was asked for.
type starts struct {
	h     *fakeHost
	calls []startCall
}

type startCall struct {
	caller string
	with   With
	title  string
}

func (st *starts) start(_ context.Context, caller Opener, w With, title string) (agentproto.Session, error) {
	st.calls = append(st.calls, startCall{caller: caller.ID, with: w, title: title})
	agent := w.Agent
	if agent == "" {
		agent = "codex"
	}
	sess := &agentproto.Session{
		ID:            fmt.Sprintf("started-%d", len(st.calls)),
		ProjectID:     caller.ProjectID,
		Title:         title,
		Status:        "idle",
		UserSelection: agentproto.NewUserSelectionProfile(agent, w.Model, "", ""),
		Lineage:       agentproto.SessionLineage{Kind: agentproto.LineageKindRoomMember, SpawnedBySessionID: caller.ID},
		BotID:         caller.BotID,
	}
	st.h.mu.Lock()
	st.h.sessions[sess.ID] = sess
	st.h.mu.Unlock()
	return agentproto.CloneSession(*sess), nil
}

func withStarter(t testing.TB, h *fakeHost) (*Module, *starts) {
	m := newModule(t, h)
	st := &starts{h: h}
	m.startMember = st.start
	return m, st
}

func call(t *testing.T, m *Module, sessionID, tool, args string) map[string]any {
	t.Helper()
	raw, err := m.HandleTool(context.Background(), sessionID, tool, json.RawMessage(args))
	if err != nil {
		t.Fatalf("%s %s: %v", tool, args, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s reply %s: %v", tool, raw, err)
	}
	return out
}

func TestRoomOpenStartsTheMembersItNames(t *testing.T) {
	h := newFakeHost(t, "lead")
	h.sessions["lead"].ProjectID = "p1"
	h.sessions["lead"].Title = "Login bug"
	m, st := withStarter(t, h)

	out := call(t, m, "lead", ToolOpen, `{"title":"Fix login","goal":"Stop the login timeout","with":[{},{"agent":"claude","model":"opus","name":"Ada"}]}`)
	// The turn that opened the room has none of its tools: it ends, and the
	// opener is woken with them.
	if res := fmt.Sprint(out["result"]); !strings.Contains(res, "You are the opener") || !strings.Contains(res, "End your turn now") || out["room"] != nil {
		t.Fatalf("the opener is told to end this turn: %v", out)
	}
	if len(st.calls) != 2 || st.calls[0].with.Agent != "" || st.calls[1].with.Agent != "claude" || st.calls[1].with.Model != "opus" {
		t.Fatalf("started %+v", st.calls)
	}
	for _, c := range st.calls {
		if c.caller != "lead" || c.title != "Fix login" {
			t.Fatalf("a member started for %q titled %q", c.caller, c.title)
		}
	}
	roomID, member, ok := m.RoomOf("lead")
	if !ok || member != "m1" {
		t.Fatalf("the caller is %q in %q, not the opener", member, roomID)
	}
	room, _ := m.Room(roomID)
	if len(room.Members) != 3 || room.Opener != "m1" || room.Members[2].Name != "Ada" || room.Members[2].Agent != "claude" {
		t.Fatalf("members %+v", room.Members)
	}
	if got := h.session("lead").Title; got != "Login bug" {
		t.Fatalf("the opener's own chat was renamed to %q", got)
	}
	for _, mem := range room.Members[1:] {
		s := h.session(mem.SessionID)
		if s.Title != mem.Name+" · Fix login" || s.Schedulers.Room == nil || s.Schedulers.Room.MemberID != mem.ID {
			t.Fatalf("member session %+v", s)
		}
	}
	if w, ok := h.next(); ok {
		t.Fatalf("%s was woken; the opener is in its turn and nobody else starts", w.sessionID)
	}
}

func TestRoomToolsRefuseWhoMayNotUseThem(t *testing.T) {
	h := newFakeHost(t, "a", "b", "loner", "bot", "aside")
	h.sessions["bot"].BotID = "bot-1"
	h.sessions["aside"].Lineage.Kind = agentproto.LineageKindSideChatFleeting
	m, _ := withStarter(t, h)
	open(t, m, "a", "b")

	for _, c := range []struct{ who, tool, args string }{
		{"loner", ToolSay, `{"text":"hi"}`},
		{"loner", ToolTask, `{"action":"take"}`},
		{"loner", ToolRead, `{}`},
		{"a", ToolOpen, `{"title":"x","goal":"y","with":[{}]}`},
		{"bot", ToolOpen, `{"title":"x","goal":"y","with":[{}]}`},
		{"aside", ToolOpen, `{"title":"x","goal":"y","with":[{}]}`},
		{"b", ToolInvite, `{"with":[{}]}`},
	} {
		if _, err := m.HandleTool(context.Background(), c.who, c.tool, json.RawMessage(c.args)); err == nil {
			t.Errorf("%s may %s", c.who, c.tool)
		}
	}
	for _, args := range []string{
		`{"title":"x","goal":"y","with":[{"computer":"game"}]}`,
		`{"title":"x","goal":"y","with":[{"work":"executor"}]}`,
		`{"title":"x","goal":"y","with":[{}],"colour":"red"}`,
	} {
		if _, err := m.HandleTool(context.Background(), "loner", ToolOpen, json.RawMessage(args)); err == nil {
			t.Errorf("room_open took %s", args)
		}
	}
	long, _ := json.Marshal(map[string]any{"action": "add", "tasks": []map[string]string{{"title": "Delete command, wait, four words at most, so let me count them again"}}})
	if _, err := m.HandleTool(context.Background(), "a", ToolTask, long); err == nil || !strings.Contains(err.Error(), "four words") {
		t.Errorf("a task title that is no title is taken: %v", err)
	}
	if _, err := m.HandleTool(context.Background(), "loner", ToolSay, json.RawMessage(`{"text":"hi"}`)); !errors.Is(err, ErrDenied) {
		t.Fatalf("a session outside rooms is told %v", err)
	}
}

// open opens a room of existing sessions, the first one the opener.
func open(t *testing.T, m *Module, sessions ...string) agentproto.Room {
	t.Helper()
	var specs []MemberSpec
	for _, s := range sessions {
		specs = append(specs, MemberSpec{SessionID: s, Agent: "codex"})
	}
	room, err := m.Open(context.Background(), OpenOptions{ProjectID: "p1", Title: "Fix uploads", Goal: "Stop the upload timeouts", Members: specs})
	if err != nil {
		t.Fatal(err)
	}
	return room
}

// TestAMemberSeesDetailsOnlyForTasksItMayWorkOn is half of Group 3's check
// (docs/specs/hive.md 10).
func TestAMemberSeesDetailsOnlyForTasksItMayWorkOn(t *testing.T) {
	h := newFakeHost(t, "s1", "s2", "s3")
	m, _ := withStarter(t, h)
	room := open(t, m, "s1", "s2", "s3")
	name := map[string]string{}
	for _, mem := range room.Members {
		name[mem.ID] = mem.Name
	}
	call(t, m, "s1", ToolTask, fmt.Sprintf(`{"action":"add","tasks":[
		{"title":"Server fix","details":"SECRET-SERVER","for":%q,"changes":["server"]},
		{"title":"Client fix","details":"SECRET-CLIENT","changes":["client"]}]}`, name["m2"]))

	details := func(who, task string) string {
		out := call(t, m, who, ToolRead, fmt.Sprintf(`{"task":%q}`, task))
		b, _ := json.Marshal(out["task"])
		var got agentproto.RoomTask
		_ = json.Unmarshal(b, &got)
		return got.Details
	}
	for _, c := range []struct{ who, task, want string }{
		{"s2", "t1", "SECRET-SERVER"}, // for it
		{"s3", "t1", ""},              // for somebody else
		{"s1", "t1", ""},              // added it, but it is for somebody else
		{"s3", "t2", "SECRET-CLIENT"}, // free for anybody
	} {
		if got := details(c.who, c.task); got != c.want {
			t.Errorf("%s reads %s details %q, want %q", c.who, c.task, got, c.want)
		}
	}

	call(t, m, "s3", ToolTask, `{"action":"take","task":"t2"}`)
	if got := details("s3", "t2"); got != "SECRET-CLIENT" {
		t.Fatalf("the holder reads %q", got)
	}
	if got := details("s1", "t2"); got != "" {
		t.Fatalf("once taken, others still read %q", got)
	}

	// Nothing else s3 is shown carries the details of a task for m2.
	seen := fmt.Sprint(call(t, m, "s3", ToolRead, `{}`), call(t, m, "s3", ToolSay, `{"text":"on it"}`))
	for seq := int64(1); seq <= room.LastSeq+8; seq++ {
		if raw, err := m.HandleTool(context.Background(), "s3", ToolRead, json.RawMessage(fmt.Sprintf(`{"seq":%d}`, seq))); err == nil {
			seen += string(raw)
		}
	}
	turn(t, h, m, "s3", func(brief string) { seen += brief }, "completed", "")
	if strings.Contains(seen, "SECRET-SERVER") {
		t.Fatalf("s3 saw the details of a task for another member:\n%s", seen)
	}
}

func TestSayingIsLimitedPerMember(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	now := time.Unix(1_800_000_000, 0)
	m := newModule(t, h)
	m.now = func() time.Time { return now }
	open(t, m, "s1", "s2")
	for i := range sayLimit {
		call(t, m, "s1", ToolSay, fmt.Sprintf(`{"text":"note %d"}`, i))
	}
	if _, err := m.HandleTool(context.Background(), "s1", ToolSay, json.RawMessage(`{"text":"one more"}`)); err == nil {
		t.Fatalf("message %d in %s went through", sayLimit+1, sayWindow)
	}
	call(t, m, "s2", ToolSay, `{"text":"the other member still may"}`)
	now = now.Add(sayWindow)
	call(t, m, "s1", ToolSay, `{"text":"later"}`)
}

// The person's device picks the id, so that the hive shows there at once under
// the names it will have.
func TestAHiveTakesTheIDAndTheNamesItIsAskedFor(t *testing.T) {
	h := newFakeHost(t)
	m, _ := withStarter(t, h)
	ctx, id := context.Background(), agentproto.NewRoomID(1000, 7)
	names := agentproto.RoomMemberNames(id)
	ask := PersonOpen{ID: id, ProjectID: "p1", Goal: "Fix it", With: []With{{Agent: "codex", Name: names[0]}, {Agent: "claude", Name: names[2]}}}
	room, err := m.OpenByPerson(ctx, ask)
	if err != nil {
		t.Fatal(err)
	}
	if room.ID != id || room.Members[0].Name != names[0] || room.Members[1].Name != names[2] {
		t.Fatalf("room %s with %s and %s, want %s with %s and %s", room.ID, room.Members[0].Name, room.Members[1].Name, id, names[0], names[2])
	}
	if _, err := m.OpenByPerson(ctx, ask); err == nil {
		t.Fatal("the same hive opened twice")
	}
	ask.ID = "../elsewhere"
	if _, err := m.OpenByPerson(ctx, ask); err == nil {
		t.Fatalf("%q opened as an id", ask.ID)
	}
}

func TestThePersonRunsARoomFromTheApp(t *testing.T) {
	h := newFakeHost(t)
	m, st := withStarter(t, h)
	ctx := context.Background()

	room, err := m.OpenByPerson(ctx, PersonOpen{ProjectID: "p1", Goal: "Make the build faster\nIt takes ten minutes", With: []With{{Agent: "codex"}, {Agent: "codex"}, {Agent: "claude"}}})
	if err != nil {
		t.Fatal(err)
	}
	if room.Title != "Make the build faster" || len(room.Members) != 3 || room.Opener != "m1" {
		t.Fatalf("room %+v", room)
	}
	if len(st.calls) != 3 || st.calls[0].caller != "" {
		t.Fatalf("started %+v", st.calls)
	}
	if w, ok := h.next(); !ok || w.sessionID != room.Members[0].SessionID {
		t.Fatalf("the opener was not woken to split the job: %+v", w)
	}

	m2, m3 := room.Members[1], room.Members[2]
	if err := m.PersonSay(ctx, room.ID, m2.Name, agentproto.RoomSay{Text: "Look at the cache first"}); err != nil {
		t.Fatal(err)
	}
	if w, ok := h.next(); !ok || w.sessionID != m2.SessionID {
		t.Fatalf("a message to %s woke %+v", m2.Name, w)
	}
	if err := m.PersonSay(ctx, room.ID, "Nobody", agentproto.RoomSay{Text: "hi"}); err == nil {
		t.Fatal("a message to nobody went through")
	}
	if _, err := m.AddTasks(ctx, room.ID, agentproto.RoomAuthorPerson, []agentproto.RoomTaskAdd{{Title: "Cache deps", Changes: []string{"ci"}}}); err != nil {
		t.Fatal(err)
	}
	for _, ok := h.next(); ok; _, ok = h.next() {
	}
	if err := m.PersonAssign(ctx, room.ID, "t1", m3.Name); err != nil {
		t.Fatal(err)
	}
	if r, _ := m.Room(room.ID); r.Tasks[0].Holder != m3.ID || r.Tasks[0].State != agentproto.RoomTaskDoing {
		t.Fatalf("given task %+v", r.Tasks[0])
	}
	if err := m.PersonRemove(ctx, room.ID, m3.ID, ""); err != nil {
		t.Fatal(err)
	}
	r, _ := m.Room(room.ID)
	if !r.Members[2].Left || r.Tasks[0].Holder != "" || r.Tasks[0].State != agentproto.RoomTaskOpen {
		t.Fatalf("after removing %s: %+v %+v", m3.Name, r.Members[2], r.Tasks[0])
	}
	if s := h.session(m3.SessionID); s.Schedulers.Room != nil {
		t.Fatal("a removed member's session is still bound to the room")
	}
	added, err := m.PersonInvite(ctx, room.ID, []With{{Agent: "codex", Name: "Quill"}})
	if err != nil || len(added) != 1 || added[0].Name != "Quill" {
		t.Fatalf("invite: %+v %v", added, err)
	}
	if last := st.calls[len(st.calls)-1]; last.caller != room.Members[0].SessionID {
		t.Fatalf("an invited member starts as %q, not like the opener", last.caller)
	}

	if err := m.Pause(room.ID, "lunch"); err != nil {
		t.Fatal(err)
	}
	if err := m.End(ctx, room.ID); err != nil {
		t.Fatal(err)
	}
	rooms, err := m.Rooms("p1")
	if err != nil || len(rooms) != 1 || rooms[0].State != agentproto.RoomStateEnded {
		t.Fatalf("rooms after the end: %+v %v", rooms, err)
	}
	if other, _ := m.Rooms("p2"); len(other) != 0 {
		t.Fatalf("another project lists %+v", other)
	}

	// Frames of at most 600 bytes carry every record once, in order; the
	// last one carries the room.
	var after int64
	var got []agentproto.RoomRecord
	for frames := 0; ; frames++ {
		d, err := m.Delta(room.ID, after, 600)
		if err != nil {
			t.Fatal(err)
		}
		if frames > 100 || len(d.Records) == 0 {
			t.Fatalf("frame %d after #%d: %+v", frames, after, d)
		}
		got = append(got, d.Records...)
		after = d.Records[len(d.Records)-1].Seq
		if !d.More {
			if d.Room == nil || d.Room.State != agentproto.RoomStateEnded || d.Room.LastSeq != after {
				t.Fatalf("last frame's room %+v", d.Room)
			}
			if frames == 0 {
				t.Fatal("600 bytes held every record")
			}
			break
		}
		if d.Room != nil {
			t.Fatal("a frame with more to come carries the room")
		}
	}
	for i, rec := range got {
		if rec.Seq != int64(i+1) {
			t.Fatalf("record %d is #%d", i, rec.Seq)
		}
	}
	if _, err := m.Delta("room-none", 0, 0); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("an unknown room gives %v", err)
	}
}

// TestThePersonSpeakingDuringATurnReachesTheMember: a message that comes
// while a member's turn runs wakes it once more after that turn, and only the
// reply of the turn that saw it goes back to the person.
func TestThePersonSpeakingDuringATurnReachesTheMember(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	m := newModule(t, h)
	ctx := context.Background()
	room := open(t, m, "s1", "s2")
	if w, ok := h.next(); !ok || w.sessionID != "s1" {
		t.Fatalf("the opener was not woken: %+v", w)
	}

	turn(t, h, m, "s1", func(string) {
		if err := m.PersonSay(ctx, room.ID, "m1", agentproto.RoomSay{Text: "Please hurry"}); err != nil {
			t.Fatal(err)
		}
	}, "completed", "Splitting the job now")
	w, ok := h.next()
	if !ok || w.sessionID != "s1" || !strings.Contains(w.prompt, "Please hurry") {
		t.Fatalf("the member was not woken again for the message: %+v", w)
	}
	if _, ok := h.next(); ok {
		t.Fatal("more than one wake for one message")
	}
	h.mu.Lock()
	renewed := slices.Clone(h.renewed)
	h.mu.Unlock()
	if len(renewed) != 0 {
		t.Fatalf("asks renewed before the member heard the person: %q", renewed)
	}
	var brief string
	turn(t, h, m, "s1", func(b string) { brief = b }, "completed", "Hurrying")
	if !strings.Contains(brief, "Please hurry") {
		t.Fatalf("the next turn does not show the message:\n%s", brief)
	}
	h.mu.Lock()
	renewed = slices.Clone(h.renewed)
	h.mu.Unlock()
	if !slices.Equal(renewed, []string{"s1"}) {
		t.Fatalf("hearing the person should renew the member's asks once, got %q", renewed)
	}
	var replies []string
	d, _ := m.Delta(room.ID, 0, 0)
	for _, rec := range d.Records {
		if rec.Kind == agentproto.RoomRecordSay && rec.Author == "m1" && rec.Say.To == agentproto.RoomAuthorPerson {
			replies = append(replies, rec.Say.Text)
		}
	}
	if len(replies) != 1 || replies[0] != "Hurrying" {
		t.Fatalf("replies to the person: %q", replies)
	}
}

// TestAMemberThatAnswersThePersonInTheRoomRepliesOnce: when the woken member
// answers with room_say, its turn's last words are not posted to the person
// too; a message to another member is no answer, so they still are.
func TestAMemberThatAnswersThePersonInTheRoomRepliesOnce(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	m := newModule(t, h)
	ctx := context.Background()
	room := open(t, m, "s1", "s2")
	h.next() // the opener's first wake is this turn
	turn(t, h, m, "s1", nil, "completed", "Splitting the job now")
	for _, ok := h.next(); ok; _, ok = h.next() {
	}
	replies := func() []string {
		var out []string
		d, _ := m.Delta(room.ID, 0, 0)
		for _, rec := range d.Records {
			if rec.Kind == agentproto.RoomRecordSay && rec.Author == "m1" {
				out = append(out, rec.Say.Text)
			}
		}
		return out
	}

	for _, to := range []string{"", agentproto.RoomAuthorPerson} {
		if err := m.PersonSay(ctx, room.ID, "m1", agentproto.RoomSay{Text: "Two decimals, please"}); err != nil {
			t.Fatal(err)
		}
		before := len(replies())
		turn(t, h, m, "s1", func(string) {
			call(t, m, "s1", ToolSay, `{"text":"Already two decimals","to":"`+to+`"}`)
		}, "completed", "Already covered: two decimals")
		if got := replies()[before:]; !slices.Equal(got, []string{"Already two decimals"}) {
			t.Fatalf("answered with room_say to %q, the person got %q", to, got)
		}
		for _, ok := h.next(); ok; _, ok = h.next() {
		}
	}

	if err := m.PersonSay(ctx, room.ID, "m1", agentproto.RoomSay{Text: "Ask the other one"}); err != nil {
		t.Fatal(err)
	}
	before := len(replies())
	turn(t, h, m, "s1", func(string) {
		call(t, m, "s1", ToolSay, `{"text":"Can you check the totals?","to":"m2"}`)
	}, "completed", "Asked m2 to check")
	if got := replies()[before:]; !slices.Equal(got, []string{"Can you check the totals?", "Asked m2 to check"}) {
		t.Fatalf("after a message to another member, the person got %q", got)
	}
}
