package main

import (
	"context"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/kilingzhang/fake-agent-sdk-go/fakeagent"
	"kong/internal/agentproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

// roomUITest is an app with three member sessions and a room drawn from
// records, as a computer would send them.
type roomUITest struct {
	t    *testing.T
	a    *app
	tt   *testpreview.Tester
	proj agentproto.Project
	ids  []string
}

func newRoomUITest(t *testing.T, w, h int) *roomUITest {
	harness := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(harness.svc)
	proj, _, err := harness.svc.AddProject("ledger", harness.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	rt := &roomUITest{t: t, a: a, proj: proj}
	var snap agentproto.IndexSnapshot
	// The first is the chat the group grew out of; Kong started the others.
	for _, title := range []string{"Ledger CLI", "Lyra · Ledger CLI", "Orin · Ledger CLI"} {
		sess, s, err := harness.svc.CreateSession(proj.ID, title, "", "")
		if err != nil {
			t.Fatal(err)
		}
		rt.ids, snap = append(rt.ids, sess.ID), s
	}
	// Lyra is in a turn, started 75 seconds ago.
	started := time.Now().Add(-75 * time.Second).UnixMilli()
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == rt.ids[1] {
			snap.Sessions[i].Status = "running"
			snap.Sessions[i].TurnStartedAt = &started
		}
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	rt.tt = testpreview.NewTester(t, a.view, w, h)
	rt.tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	// Let the store's first look for rooms come back before a room is put in.
	rt.tt.Frame()
	for range 4 {
		rt.tt.Advance(100 * time.Millisecond)
		rt.tt.Frame()
	}
	return rt
}

const roomUITestID = "room-1700000000000-1"

// put gives the app a room and its records, as agent_room_changed and
// agent.room.delta would.
func (rt *roomUITest) put(r agentproto.Room, records []agentproto.RoomRecord) {
	rt.t.Helper()
	at := time.Now().Add(-20 * time.Minute).UnixMilli()
	for i := range records {
		records[i].Seq = int64(i + 1)
		records[i].AtMs = at + int64(i)*45_000
	}
	r.LastSeq = int64(len(records))
	r.ChangedMs = time.Now().UnixMilli()
	raw, _ := json.Marshal(r)
	if !rt.a.rooms().HandleServerEvent(localServerID, raw) {
		rt.t.Fatal("the room was not taken")
	}
	e, ok := rt.a.rooms().Room(r.ID)
	if !ok {
		rt.t.Fatal("the room is not in the store")
	}
	e.Records, e.ReadSeq = records, r.LastSeq
}

func (rt *roomUITest) snapshot(name string) {
	rt.t.Helper()
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		return
	}
	rt.tt.Frame()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		rt.t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "room-"+name+".png"))
	if err != nil {
		rt.t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, rt.tt.Image()); err != nil {
		rt.t.Fatal(err)
	}
}

func (rt *roomUITest) click(role ui.Role, name string) {
	rt.t.Helper()
	info, ok := rt.tt.AccessByRole(role, name)
	if !ok {
		rt.t.Fatalf("no %v %q on screen", role, name)
	}
	rt.tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
	rt.tt.Frame()
	rt.tt.Advance(400 * time.Millisecond)
	rt.tt.Frame()
}

// sidebarRow reports whether the sidebar shows a row named name.
func (rt *roomUITest) sidebarRow(name string) bool {
	rt.tt.Frame()
	info, ok := rt.tt.AccessByRole(ui.RoleButton, name)
	return ok && info.Bounds.X < 290
}

func hasPlaceholder(tt *testpreview.Tester, text string) bool {
	for _, info := range tt.AccessAll() {
		if strings.Contains(info.Placeholder, text) {
			return true
		}
	}
	return false
}

func (rt *roomUITest) see(texts ...string) {
	rt.t.Helper()
	rt.tt.Frame()
	for _, text := range texts {
		if !hasAccessContaining(rt.tt, text) && !rt.tt.HasText(text) {
			rt.t.Errorf("%q is not on screen", text)
		}
	}
}

// workingRoom is a split room part way: one task done and merged, one in
// progress, one free, and one question for the person.
func (rt *roomUITest) workingRoom() (agentproto.Room, []agentproto.RoomRecord) {
	members := []agentproto.RoomMember{
		{ID: "m1", Name: "Jade", SessionID: rt.ids[0], Agent: "codex", Model: "gpt-5.5", Done: 1},
		{ID: "m2", Name: "Lyra", SessionID: rt.ids[1], Agent: "codex", Model: "gpt-5.5-mini"},
		{ID: "m3", Name: "Orin", SessionID: rt.ids[2], Agent: "opencode"},
	}
	r := agentproto.Room{
		ID: roomUITestID, ProjectID: rt.proj.ID, Title: "Ledger CLI", Mode: agentproto.RoomModeSplit, Files: agentproto.RoomFilesOwn,
		Goal:       "Build a small ledger CLI: read a CSV of transactions, sum them by category, and print a report. Add tests.",
		BaseBranch: "main", Branch: "kong/" + roomUITestID, State: agentproto.RoomStateWorking, Members: members, Lead: "m1", Home: rt.ids[0],
		Tasks: []agentproto.RoomTask{
			{ID: "t1", Title: "Parse the CSV", State: agentproto.RoomTaskDone, Holder: "m1", Result: "Parsed rows into `Txn{Date, Category, Amount}`.",
				Checks: []agentproto.RoomCheck{{Task: "t1", Member: "m1", Command: "go test ./ledger/...", Passed: true}},
				Merged: true, Commit: "4f2a9c1e77", Changed: []string{"ledger/parse.go", "ledger/parse_test.go"}},
			{ID: "t2", Title: "Sum by category", State: agentproto.RoomTaskDoing, Holder: "m2", Step: "Grouping rows by category"},
			{ID: "t3", Title: "Print the report", State: agentproto.RoomTaskOpen},
			{ID: "t4", Title: "Write tests", State: agentproto.RoomTaskAsking, Holder: "m3",
				Question: "Should the totals round to cents, or keep full precision?", Options: []string{"Round to cents", "Keep full precision"}},
		},
		OpenedAtMs: time.Now().Add(-20 * time.Minute).UnixMilli(),
	}
	you, kong := agentproto.RoomAuthorPerson, agentproto.RoomAuthorKong
	task := func(author, id, action string, ch agentproto.RoomTaskChange) agentproto.RoomRecord {
		ch.Task, ch.Action = id, action
		return agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordTask, Task: &ch}
	}
	recs := []agentproto.RoomRecord{
		{Author: you, Kind: agentproto.RoomRecordOpen, Open: &agentproto.RoomOpen{Goal: r.Goal, Title: r.Title}},
		{Author: kong, Kind: agentproto.RoomRecordMember, Member: &members[0]},
		{Author: kong, Kind: agentproto.RoomRecordMember, Member: &members[1]},
		{Author: kong, Kind: agentproto.RoomRecordMember, Member: &members[2]},
		{Author: "m1", Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: "t1", Title: "Parse the CSV"}},
		{Author: "m1", Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: "t2", Title: "Sum by category"}},
		{Author: "m1", Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: "t3", Title: "Print the report"}},
		{Author: "m1", Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: "t4", Title: "Write tests"}},
		task("m1", "t1", agentproto.RoomTaskTake, agentproto.RoomTaskChange{}),
		task("m2", "t2", agentproto.RoomTaskTake, agentproto.RoomTaskChange{}),
		{Author: "m1", Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "I'll parse rows into a `Txn` struct first. You can build the sums on top of it.", To: "m2"}},
		task("m1", "t1", agentproto.RoomTaskStep, agentproto.RoomTaskChange{Step: "Reading the sample file"}),
		task("m1", "t1", agentproto.RoomTaskFinish, agentproto.RoomTaskChange{Result: "Parsed rows into `Txn{Date, Category, Amount}`. It skips the header and blank lines.\n\n- `ledger/parse.go`\n- `ledger/parse_test.go`"}),
		{Author: kong, Kind: agentproto.RoomRecordMerged, Merged: &agentproto.RoomMerged{Task: "t1", Commit: "4f2a9c1e77"}},
		task("m3", "t4", agentproto.RoomTaskTake, agentproto.RoomTaskChange{}),
		task("m3", "t4", agentproto.RoomTaskAsk, agentproto.RoomTaskChange{Question: r.Tasks[3].Question, Options: r.Tasks[3].Options}),
		{Author: you, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "Looks good so far. Keep the report plain text."}},
		{Author: "m2", Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "Got it, plain text. Sums are next.", To: you}},
		task("m2", "t2", agentproto.RoomTaskStep, agentproto.RoomTaskChange{Step: "Grouping rows by category"}),
	}
	return r, recs
}

func TestRoomPaneShowsTheGroupChat(t *testing.T) {
	rt := newRoomUITest(t, 1440, 900)
	r, recs := rt.workingRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.tt.Frame()
	rt.tt.Advance(600 * time.Millisecond)

	blk := rt.a.wsCtrl().EnsureLayout().Blocks[rt.a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if blk == nil || blk.RoomID != r.ID || blk.SessionID != rt.ids[0] {
		t.Fatalf("the active pane does not show the group in its chat: %+v", blk)
	}
	rt.see(
		"Build a small ledger CLI",        // the person's goal
		"Lyra and Orin joined",            // the chat's own agent was there already
		"Jade added tasks: Parse the CSV", // added tasks folded
		"Jade took Parse the CSV",
		"Finished Parse the CSV",
		"go test ./ledger/...",
		"Merged as 4f2a9c1",
		"Orin asks about Write tests", // waiting on you
		"Round to cents",
		"Who's doing what",
		"Tasks",
		"Message the hive",
		"Ledger CLI", // the chat's title in the header
		"Lead",
		"Jade replies · the others see it next time they act", // the person's word went to the lead
	)
	if !rt.sidebarRow("Ledger CLI") {
		t.Error("the sidebar has no row for the group's chat")
	}
	// The group is one row: its members' chats show nowhere else.
	for _, member := range []string{"Lyra · Ledger CLI", "Orin · Ledger CLI"} {
		if rt.sidebarRow(member) {
			t.Errorf("%q shows in the sidebar beside its group", member)
		}
	}
	rt.see("Orin asks about Write tests") // what waits on the person, on the row too
	rt.snapshot("working-light")

	rt.click(ui.RoleButton, "Who's doing what")
	rt.click(ui.RoleButton, "Tasks")
	rt.see("Grouping rows by category", "Give to")
	// Orin's question shows in Waiting on you, so Who's doing what leaves
	// Orin out.
	inPane := func(name string) bool {
		for _, info := range rt.tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == name && info.Bounds.X > 290 {
				return true
			}
		}
		return false
	}
	if !inPane("Lyra") || !inPane("Jade") || inPane("Orin") {
		t.Errorf("Who's doing what: Lyra %v, Jade %v, Orin %v; want Lyra and Jade only", inPane("Lyra"), inPane("Jade"), inPane("Orin"))
	}
	rt.snapshot("cards-open-light")

	rt.click(ui.RoleButton, "Details")
	rt.see("Summary", "Tasks done: 1 of 4", "1 question waits for your answer", "Members", "Changes", "Timeline")
	rt.snapshot("details-light")

	rt.tt.SetDark(true)
	rt.tt.Frame()
	rt.tt.Advance(400 * time.Millisecond)
	rt.snapshot("details-dark")
	rt.click(ui.RoleButton, "Close details")
	rt.snapshot("cards-open-dark")
	rt.tt.SetDark(false)

	// A member's own chat names its room and what it does there.
	rt.a.chatCtrl().BindActivePaneToSession(rt.ids[1])
	rt.tt.Frame()
	rt.tt.Advance(400 * time.Millisecond)
	rt.see("In Ledger CLI")
	rt.snapshot("member-chat-light")
	rt.click(ui.RoleButton, "Open hive")
	if blk := rt.a.wsCtrl().EnsureLayout().Blocks[rt.a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]; blk == nil || blk.RoomID != r.ID {
		t.Fatal("Open room did not show the room")
	}

	// Opening the group's chat any other way shows the group too.
	rt.a.chatCtrl().BindActivePaneToSession(rt.ids[1])
	rt.tt.Frame()
	rt.a.chatCtrl().BindActivePaneToSession(rt.ids[0])
	rt.tt.Frame()
	focused := func() *kit.UIBlock {
		return rt.a.wsCtrl().EnsureLayout().Blocks[rt.a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	}
	if blk := focused(); blk == nil || blk.RoomID != r.ID {
		t.Fatal("the group's chat opened as a plain chat")
	}
	// Open full chat steps out to the lead's own transcript, which leads
	// back to the group.
	rt.a.chatCtrl().OpenFullChat(rt.ids[0])
	rt.tt.Frame()
	rt.tt.Advance(400 * time.Millisecond)
	if blk := focused(); blk == nil || blk.RoomID != "" || blk.SessionID != rt.ids[0] {
		t.Fatalf("Open full chat did not show the lead's chat: %+v", blk)
	}
	rt.see(rt.a.msg().RoomBackToGroup())
	rt.snapshot("lead-chat-light")
	rt.click(ui.RoleButton, rt.a.msg().RoomBackToGroup())
	if blk := focused(); blk == nil || blk.RoomID != r.ID || blk.SessionID != rt.ids[0] {
		t.Fatalf("Back to the hive did not show the group: %+v", blk)
	}

	// An ended group hands its chat back: the chat opens as itself, its row
	// is the chat's own, and its line says the hive ended and still leads to
	// it, without naming the chat inside itself.
	r.State = agentproto.RoomStateEnded
	rt.put(r, recs)
	rt.a.chatCtrl().BindActivePaneToSession(rt.ids[1])
	rt.tt.Frame()
	rt.a.chatCtrl().BindActivePaneToSession(rt.ids[0])
	rt.tt.Frame()
	rt.tt.Advance(400 * time.Millisecond)
	if blk := focused(); blk == nil || blk.RoomID != "" || blk.SessionID != rt.ids[0] {
		t.Fatalf("an ended group still holds its chat: %+v", blk)
	}
	rt.see(rt.a.msg().RoomEndedLine(), rt.a.msg().RoomOpenRoom())
	if rt.tt.HasText("In Ledger CLI") {
		t.Error("the ended hive's own chat names itself as the hive it is in")
	}
	if !rt.sidebarRow("Ledger CLI") {
		t.Error("the chat lost its sidebar row when its group ended")
	}
	rt.snapshot("ended-chat-light")
}

// TestRoomFeedLetsGoOnASmallScroll checks that the wheel and the touchpad
// leave the end of a room however little each step moves.
func TestRoomFeedLetsGoOnASmallScroll(t *testing.T) {
	for name, scroll := range map[string]func(*testpreview.Tester){
		"wheel":    func(tt *testpreview.Tester) { tt.Wheel(740, 400, 0, -12) },
		"touchpad": func(tt *testpreview.Tester) { tt.Scroll(740, 400, 0, -6) },
	} {
		t.Run(name, func(t *testing.T) {
			rt := newRoomUITest(t, 1440, 900)
			r, recs := rt.workingRoom()
			for i := range 30 {
				recs = append(recs, agentproto.RoomRecord{Author: "m" + strconv.Itoa(1+i%3), Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "The sums now group by category."}})
			}
			recs = append(recs, agentproto.RoomRecord{Author: "m2", Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "The last line."}})
			rt.put(r, recs)
			rt.a.openRoom(r.ID)
			settle := func() {
				for range 4 {
					rt.tt.Advance(100 * time.Millisecond)
					rt.tt.Frame()
				}
			}
			settle()
			lastLine := func() float32 {
				at, ok := rt.tt.Find("The last line.")
				if !ok {
					t.Fatalf("the last line is not drawn; texts=%v", rt.tt.Texts())
				}
				return at.Y
			}
			end := lastLine()
			for range 3 {
				scroll(rt.tt)
				settle()
			}
			if got := lastLine(); got <= end {
				t.Fatalf("the feed stayed at its end: last line at %v, was %v", got, end)
			}
		})
	}
}

// TestRoomFeedFollowsItsEnd checks that a room read at its end stays at its
// end while messages come in, also when more come while it glides there.
func TestRoomFeedFollowsItsEnd(t *testing.T) {
	rt := newRoomUITest(t, 1440, 900)
	r, recs := rt.workingRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	for range 4 {
		rt.tt.Advance(200 * time.Millisecond)
		rt.tt.Frame()
	}
	long := strings.Repeat("The sums now group by category and keep the order of first appearance. ", 6)
	say := func(text string) agentproto.RoomRecord {
		return agentproto.RoomRecord{Author: "m2", Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: text}}
	}
	// One message, then two more before the glide to the first ends.
	recs = append(recs, say("First: "+long))
	rt.put(r, recs)
	rt.tt.Frame()
	rt.tt.Advance(60 * time.Millisecond)
	rt.tt.Frame()
	recs = append(recs, say("Second: "+long), say("Last one: the report prints plain text."))
	rt.put(r, recs)
	for range 8 {
		rt.tt.Advance(150 * time.Millisecond)
		rt.tt.Frame()
	}
	at, ok := rt.tt.Find("Last one: the report prints plain text.")
	if !ok {
		t.Fatalf("the last message is not drawn; texts=%v", rt.tt.Texts())
	}
	composer, ok := rt.tt.Find("Message everyone, or start with @name for one")
	if !ok {
		composer = ui.Rect{Y: 900}
	}
	if at.Y <= 0 || at.Y+at.H > composer.Y {
		t.Fatalf("the feed stopped short of its end: last message at %+v, composer at %+v", at, composer)
	}

	// Scrolled up by the person, it stays where they are when more comes.
	rt.tt.Scroll(800, 400, 0, -600)
	for range 4 {
		rt.tt.Advance(150 * time.Millisecond)
		rt.tt.Frame()
	}
	before, _ := rt.tt.Find("Last one: the report prints plain text.")
	recs = append(recs, say("After you looked up: "+long))
	rt.put(r, recs)
	for range 6 {
		rt.tt.Advance(150 * time.Millisecond)
		rt.tt.Frame()
	}
	if after, ok := rt.tt.Find("Last one: the report prints plain text."); before.Y+before.H <= composer.Y || !ok || after.Y != before.Y {
		t.Fatalf("the feed moved under a person who scrolled up: before %+v, after %+v (composer at %v)", before, after, composer.Y)
	}
}

// TestShortRoomFollowsAsItGrows checks a room that starts short enough to
// fit: when a member speaks and the bar below grows to say it waits on the
// person, the feed moves to show the whole message.
func TestShortRoomFollowsAsItGrows(t *testing.T) {
	rt := newRoomUITest(t, 1024, 700)
	members := []agentproto.RoomMember{
		{ID: "m1", Name: "Jade", SessionID: rt.ids[0], Agent: "codex"},
		{ID: "m2", Name: "Opal", SessionID: rt.ids[2], Agent: "codex"},
	}
	r := agentproto.Room{
		ID: roomUITestID, ProjectID: rt.proj.ID, Title: "Undone", Lead: "m1", Home: rt.ids[0], Mode: agentproto.RoomModeSplit, Files: agentproto.RoomFilesShared,
		Goal: "Add an undone command. Ask me one question first.", State: agentproto.RoomStateWorking,
		Members: members, OpenedAtMs: time.Now().Add(-5 * time.Minute).UnixMilli(),
	}
	recs := []agentproto.RoomRecord{
		{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordOpen, Open: &agentproto.RoomOpen{Goal: r.Goal, Title: r.Title}},
		{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &members[0]},
		{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &members[1]},
	}
	// Both stopped at first, as when their agent could not start.
	for i := range members {
		members[i].Trouble = "Custom executable did not report a valid Codex version"
		recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTrouble, Trouble: &agentproto.RoomTrouble{Member: members[i].ID, Why: members[i].Trouble}})
	}
	r.Members = slices.Clone(members)
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	for range 4 {
		rt.tt.Advance(200 * time.Millisecond)
		rt.tt.Frame()
	}
	// The person speaks and both go on.
	for i := range members {
		members[i].Trouble = ""
	}
	r.Members = slices.Clone(members)
	recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "Codex is fixed now, please go on."}})
	rt.put(r, recs)
	for range 6 {
		rt.tt.Advance(150 * time.Millisecond)
		rt.tt.Frame()
	}
	ask := func(author, text string) agentproto.RoomRecord {
		return agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: text, To: agentproto.RoomAuthorPerson}}
	}
	long := strings.Repeat("Should it print a warning, or stay silent and leave the item as it is? ", 3)
	for i, line := range []string{"First question. " + long, "Second question. " + long, "Third question. " + long, "Last: warning or silent?"} {
		recs = append(recs, ask(members[i%2].ID, line))
		r.AskedBy = members[i%2].ID
		rt.put(r, recs)
		// The one frame the change asks for, then only those the app asks
		// for, as a window draws.
		rt.tt.Frame()
		rt.tt.Advance(time.Second)
	}
	at, ok := rt.tt.Find("Last: warning or silent?")
	if !ok {
		t.Fatalf("the last message is not drawn; texts=%v", rt.tt.Texts())
	}
	if !rt.tt.HasText("Jade waits for your answer") && !rt.tt.HasText("Opal waits for your answer") {
		t.Fatalf("the room does not say it waits; texts=%v", rt.tt.Texts())
	}
	// The line above the composer that waits on the person ends in Reply,
	// the lowest Reply in the pane.
	var bar ui.Rect
	for _, info := range rt.tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "Reply" && info.Bounds.X > 290 && info.Bounds.Y > bar.Y {
			bar = info.Bounds
		}
	}
	if bar.H == 0 {
		t.Fatal("the line that waits on the person has no Reply")
	}
	if at.Y+at.H > bar.Y-8 {
		t.Fatalf("the feed stopped short of its end: last message at %+v, the bar at %+v", at, bar)
	}
}

// TestRoomWaitsForThePersonsAnswer checks a member that said something to
// the person and stopped: the room waits on the person, not "Idle".
func TestRoomWaitsForThePersonsAnswer(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	members := []agentproto.RoomMember{
		{ID: "m1", Name: "Jade", SessionID: rt.ids[0], Agent: "codex"},
		{ID: "m3", Name: "Orin", SessionID: rt.ids[2], Agent: "codex"},
	}
	r := agentproto.Room{
		ID: roomUITestID, ProjectID: rt.proj.ID, Title: "Priorities", Lead: "m1", Home: rt.ids[0], Mode: agentproto.RoomModeSplit, Files: agentproto.RoomFilesShared,
		Goal: "Add a priority to to-do items. Ask me which letters to use first.", State: agentproto.RoomStateWorking,
		Members: members, AskedBy: "m1", OpenedAtMs: time.Now().Add(-5 * time.Minute).UnixMilli(),
	}
	rt.put(r, []agentproto.RoomRecord{
		{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordOpen, Open: &agentproto.RoomOpen{Goal: r.Goal, Title: r.Title}},
		{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &members[0]},
		{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &members[1]},
		{Author: "m1", Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "Which letters mark high, normal and low?", To: agentproto.RoomAuthorPerson}},
	})
	rt.a.openRoom(r.ID)
	rt.tt.Frame()
	rt.tt.Advance(600 * time.Millisecond)
	rt.see("Jade waits for your answer")
	if rows := (&sidebarHost{a: rt.a}).SidebarRooms(); len(rows) != 1 || rows[0].Waiting != 1 {
		t.Fatalf("the sidebar does not count the room as waiting on the person: %+v", rows)
	}
	rt.snapshot("waits-for-answer-light")

	// A pause of the person's own is no news to them; one Kong made is.
	tx := rt.a.msg()
	e, _ := rt.a.rooms().Room(r.ID)
	e.State, e.PausedBy, e.AskedBy = agentproto.RoomStatePaused, agentproto.RoomAuthorPerson, ""
	if n := rt.a.roomUI().NeedsYou(e, tx); n != 0 {
		t.Errorf("a room the person paused flags %d things", n)
	}
	e.PausedBy = agentproto.RoomAuthorKong
	if n := rt.a.roomUI().NeedsYou(e, tx); n != 1 {
		t.Errorf("a room Kong paused flags %d things, want 1", n)
	}
	e.State, e.PausedBy, e.AskedBy = agentproto.RoomStateWorking, "", "m1"
	var reply ui.AccessInfo
	for _, info := range rt.tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "Reply" && info.Bounds.Y > reply.Bounds.Y {
			reply = info
		}
	}
	rt.tt.ClickAt(reply.Bounds.X+reply.Bounds.W/2, reply.Bounds.Y+reply.Bounds.H/2)
	rt.tt.Frame()
	if !rt.addressed("Jade") {
		t.Error("Reply does not start the answer to Jade")
	}
	rt.tt.Frame()
	if !rt.tt.Focused(rt.a.msg().RoomComposerLabel()) {
		t.Error("Reply leaves the caret out of the composer, so typing goes nowhere")
	}
}

func TestRoomPaneShowsAFinishedRoom(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.workingRoom()
	r.State = agentproto.RoomStateFinished
	r.Conclusion = "The ledger CLI reads the CSV, sums by category in cents, and prints a plain text report. All tests pass."
	r.Checks = []agentproto.RoomCheck{{Member: "m3", Command: "go test ./...", Passed: true}, {Member: "m3", Command: "go vet ./...", Passed: true}}
	for i := range r.Tasks {
		r.Tasks[i].State, r.Tasks[i].Question, r.Tasks[i].Options = agentproto.RoomTaskDone, "", nil
	}
	r.Tasks[2].Holder = "m2"
	r.Reviewer = "m3"
	recs = append(recs,
		agentproto.RoomRecord{Author: "m3", Kind: agentproto.RoomRecordReview, Review: &agentproto.RoomReview{Reviewer: "m3"}},
		agentproto.RoomRecord{Author: "m3", Kind: agentproto.RoomRecordFinished, Finished: &agentproto.RoomFinished{Conclusion: r.Conclusion}},
	)
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.tt.Frame()
	rt.tt.Advance(600 * time.Millisecond)
	// The conclusion closes the round: what led up to it folds under it.
	rt.see("Conclusion", "View changes", "Bring into main", "How it went · 1 task · 1 message")
	if rt.tt.HasText("Got it, plain text. Sums are next.") {
		t.Error("a concluded round still shows the messages that led up to it")
	}
	if !hasPlaceholder(rt.tt, "Message Jade") {
		t.Error("a finished group does not let the person go on with the lead")
	}
	if hasAccessContaining(rt.tt, "Who's doing what") {
		t.Error("a finished room still shows who is doing what")
	}
	rt.snapshot("finished-light")

	// Details say what each member did, as the overview does.
	rt.click(ui.RoleButton, "Details")
	rt.see("Reviewed the work", "Done with 1 task")
	if hasAccessContaining(rt.tt, "Idle") || rt.tt.HasText("Codex · Idle") {
		t.Error("a member of a finished room shows as idle")
	}
	rt.click(ui.RoleButton, "Details")

	// A member's own chat says how the room came out.
	rt.a.chatCtrl().BindActivePaneToSession(rt.ids[1])
	rt.tt.Frame()
	rt.tt.Advance(400 * time.Millisecond)
	rt.see("In Ledger CLI", "Finished: The ledger CLI reads the CSV")
	rt.snapshot("finished-member-chat-light")
	rt.a.openRoom(r.ID)
	rt.tt.Frame()
	rt.tt.Advance(400 * time.Millisecond)
	rt.tt.SetDark(true)
	rt.tt.Frame()
	rt.tt.Advance(400 * time.Millisecond)
	rt.snapshot("finished-dark")

	rt.tt.SetDark(false)

	// Delete hive, from the group's row in the sidebar, asks first.
	var row ui.AccessInfo
	found := false
	for _, info := range rt.tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "Ledger CLI" && info.Bounds.X < 290 {
			row, found = info, true
		}
	}
	if !found {
		t.Fatal("the sidebar has no row for the group")
	}
	rt.tt.RightClickAt(row.Bounds.X+row.Bounds.W/2, row.Bounds.Y+row.Bounds.H/2)
	rt.tt.Frame()
	if err := rt.tt.ChooseMenuItem("Delete hive"); err != nil {
		t.Fatalf("room row menu: %v %v", err, rt.tt.Menu())
	}
	rt.tt.Frame()
	rt.tt.Advance(400 * time.Millisecond)
	rt.see("Delete this hive?", "The chats Kong started for its members move to Archive")
	rt.snapshot("delete-confirm-light")
	rt.click(ui.RoleButton, "Cancel")
	if rt.tt.HasText("Delete this hive?") {
		t.Fatal("Cancel leaves the question open")
	}
	if _, ok := rt.a.rooms().Room(r.ID); !ok {
		t.Fatal("Cancel deleted the room")
	}
}

func TestWorkTogetherOpensTheRoomSheet(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	rt.a.roomUI().OpenNew(rt.proj.ID, "", "Build the ledger")
	rt.tt.Frame()
	rt.tt.Advance(500 * time.Millisecond)
	rt.see("Start a hive", "What should they do?", "Codex", "Split the work", "Kong picks", "Start")
	rt.snapshot("sheet-light")
	rt.tt.SetDark(true)
	rt.tt.Frame()
	rt.tt.Advance(400 * time.Millisecond)
	rt.snapshot("sheet-dark")
	rt.click(ui.RoleButton, "Cancel")
	if rt.a.roomUI().SheetOpen() {
		t.Fatal("Cancel did not close the sheet")
	}
}

func TestRoomPaneFitsAPhone(t *testing.T) {
	rt := newRoomUITest(t, 390, 844)
	rt.tt.SetInsets(47, 0, 34, 0)
	r, recs := rt.workingRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.tt.Frame()
	rt.tt.Advance(600 * time.Millisecond)
	rt.see("Orin asks about Write tests", "Round to cents", "Tasks")
	// One bar: the phone's header names the room and says how it is, and the
	// room draws none of its own.
	rt.see("Working · 1 of 4 done")
	if _, ok := rt.tt.AccessByRole(ui.RoleButton, "Details"); ok {
		t.Error("the room draws a second bar under the phone's header")
	}
	rt.snapshot("phone-light")

	rt.click(ui.RoleButton, rt.a.msg().LayoutPaneActions())
	rt.see("Pause", "Details", "End hive")
	rt.snapshot("phone-menu-light")
	rt.tt.Key(0, ui.KeyEscape)
	rt.tt.Frame()
	rt.tt.Advance(600 * time.Millisecond)

	rt.click(ui.RoleButton, "Ledger CLI")
	rt.see("Summary", "Members", "Timeline")
	rt.snapshot("phone-details-light")
	rt.click(ui.RoleButton, "Close details")

	rt.tt.SetDark(true)
	rt.click(ui.RoleButton, "Tasks")
	rt.see("Give to")
	rt.snapshot("phone-tasks-dark")

	rt.a.roomUI().OpenNew(rt.proj.ID, "", "Build the ledger")
	rt.tt.Frame()
	rt.tt.Advance(500 * time.Millisecond)
	rt.see("What should they do?", "Start")
	rt.snapshot("phone-sheet-dark")
}

func TestOverviewShowsARoomAsOneCard(t *testing.T) {
	rt := newRoomUITest(t, 1440, 900)
	r, recs := rt.workingRoom()
	rt.put(r, recs)
	rt.a.ToggleSessionOverview()
	if !rt.a.sessionOverviewOpen() {
		t.Fatal("the overview did not open")
	}
	rt.tt.Frame()
	rt.tt.Advance(400 * time.Millisecond)
	rt.see("Ledger CLI", "3 agents", "1 of 4 done", "Orin asks about Write tests", "Jade", "Done with 1 task")
	for _, member := range []string{"Jade · Ledger CLI", "Lyra · Ledger CLI", "Orin · Ledger CLI"} {
		if _, ok := rt.tt.AccessByRole(ui.RoleButton, member); ok {
			t.Errorf("%q has a card of its own beside its room", member)
		}
	}
	rt.snapshot("overview-light")
	rt.tt.SetDark(true)
	rt.tt.Frame()
	rt.tt.Advance(600 * time.Millisecond)
	rt.snapshot("overview-dark")
	rt.tt.SetDark(false)

	// Once the room ends, its members still show under it, not as cards of
	// their own.
	r.State, r.Reviewer = agentproto.RoomStateEnded, "m3"
	rt.put(r, recs)
	rt.tt.Frame()
	rt.tt.Advance(400 * time.Millisecond)
	rt.see("Ledger CLI", "Ended", "Done with 1 task", "Did no tasks", "Reviewed the work")
	if rt.tt.HasText("Done with 0 tasks") {
		t.Error("a member that did no task is \"Done with 0 tasks\"")
	}
	for _, member := range []string{"Jade · Ledger CLI", "Lyra · Ledger CLI", "Orin · Ledger CLI"} {
		if _, ok := rt.tt.AccessByRole(ui.RoleButton, member); ok {
			t.Errorf("%q has a card of its own once its room ended", member)
		}
	}
	rt.snapshot("overview-ended-light")

	rt.click(ui.RoleButton, "Ledger CLI")
	if rt.a.sessionOverviewOpen() {
		t.Fatal("picking the room did not close the overview")
	}
	if blk := rt.a.wsCtrl().EnsureLayout().Blocks[rt.a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]; blk == nil || blk.RoomID != r.ID {
		t.Fatal("picking the room in the overview did not open it")
	}
}

func TestLastReplyOffersAnotherAgentsCheck(t *testing.T) {
	harness := newFakeAgentServiceHarness(t, fakeagent.ClientConfig{})
	harness.sdk.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		ctrl.EmitTextDelta("msg-1", "final_answer", "The ledger sums by category now.")
		ctrl.CompleteText("msg-1", "final_answer", "The ledger sums by category now.")
		ctrl.Complete()
	})
	a := newApp()
	a.prefs.Interface.Language = "en"
	harness.bindApp(t, a)
	proj, _, err := harness.svc.AddProject("ledger", harness.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap := harness.createSession(t, proj.ID, "Ledger", "", "")
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	a.agentStartTurn(sess.ID, blkID, "Sum the ledger by category", "", "")
	harness.waitForEvent(t, a, tt, "turn_completed")
	tt.Advance(600 * time.Millisecond)
	tt.Frame()

	tx := a.msg()
	info, ok := findAccessContaining(tt, tx.AgentCheckReply())
	if !ok {
		var names []string
		for _, i := range tt.AccessAll() {
			if i.Role == ui.RoleButton {
				names = append(names, i.Name)
			}
		}
		t.Fatalf("the last reply does not offer another agent's check; buttons: %q", names)
	}
	tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	menu := strings.Join(tt.Menu(), "\n")
	if !strings.Contains(menu, tx.AgentCheckReplyKongPicks()) || !strings.Contains(menu, "Codex") {
		t.Fatalf("the check menu offers %q", tt.Menu())
	}
	tt.CloseMenu()
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		f, err := os.Create(filepath.Join(dir, "room-check-reply-footer.png"))
		if err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}
}

// TestTaskQuestionStandsForItsAsker checks that a member whose task asks the
// person shows that question once, not also as "waits for your answer".
func TestTaskQuestionStandsForItsAsker(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.workingRoom()
	r.AskedBy = "m3" // Orin, whose task asks the person
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.tt.Frame()
	rt.tt.Advance(600 * time.Millisecond)
	rt.see("Orin asks about Write tests")
	if rt.tt.HasText("Orin waits for your answer") {
		t.Error("Orin's question shows twice above the composer")
	}
	e, _ := rt.a.rooms().Room(r.ID)
	if n := rt.a.roomUI().NeedsYou(e, rt.a.msg()); n != 1 {
		t.Errorf("the room flags %d things, want Orin's one question", n)
	}
}
