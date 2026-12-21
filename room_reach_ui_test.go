package main

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

// settle draws until the motion of the last action is over.
func (rt *roomUITest) settle() {
	rt.t.Helper()
	for range 6 {
		rt.tt.Frame()
		rt.tt.Advance(100 * time.Millisecond)
	}
	rt.tt.Frame()
}

// composed is what the room's composer holds.
func (rt *roomUITest) composed() string {
	rt.t.Helper()
	info, ok := rt.tt.Access(rt.a.msg().RoomComposerLabel())
	if !ok {
		rt.t.Fatal("no composer on screen")
	}
	return info.Value
}

// inView reports whether a button named name shows.
func (rt *roomUITest) inView(name string) bool {
	rt.tt.Frame()
	info, ok := rt.tt.AccessByRole(ui.RoleButton, name)
	return ok && info.Bounds.H > 0
}

// longRoom is the working room with more said than one screen holds.
func (rt *roomUITest) longRoom() (agentproto.Room, []agentproto.RoomRecord) {
	r, recs := rt.workingRoom()
	for i := range 14 {
		recs = append(recs, agentproto.RoomRecord{Author: []string{"m1", "m2"}[i%2], Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{
			Text: "Progress note " + strings.Repeat("with a few more words ", 8),
		}})
	}
	return r, recs
}

func TestRoomOffersTheWayBackToItsEnd(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.longRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	jump := rt.a.msg().AgentJumpToLatest()
	if rt.inView(jump) {
		t.Fatal("the way back shows while the end does")
	}
	rt.tt.Wheel(550, 300, 0, -900)
	rt.settle()
	if !rt.inView(jump) {
		t.Fatal("scrolled up, the room offers no way back")
	}
	if rt.tt.HasText(rt.a.msg().RoomNewMessagesFmt(1)) {
		t.Error("nothing new came, and the button counts a message")
	}
	recs = append(recs, agentproto.RoomRecord{Author: "m2", Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "The sums are in."}})
	rt.put(r, recs)
	rt.settle()
	rt.see(rt.a.msg().RoomNewMessagesFmt(1))
	rt.snapshot("jump-light")
	rt.click(ui.RoleButton, jump)
	rt.settle()
	rt.see("The sums are in.")
	if rt.inView(jump) {
		t.Fatal("back at the end, the button stays")
	}
}

func TestRoomSuggestsWhoToWriteTo(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.workingRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.msg()
	if err := rt.tt.Click(tx.RoomComposerLabel()); err != nil {
		t.Fatal(err)
	}
	rt.tt.Frame()
	rt.tt.Type("@")
	rt.settle()
	for _, name := range []string{"Jade", "Lyra", "Orin"} {
		if !rt.inView(tx.RoomToFmt(name)) {
			t.Fatalf("\"@\" does not suggest %s", name)
		}
	}
	rt.snapshot("mentions-light")
	rt.tt.Key(0, ui.KeyDown)
	rt.tt.Frame()
	rt.tt.Key(0, ui.KeyTab)
	rt.settle()
	rt.tt.Type("hello")
	rt.settle()
	if got := rt.composed(); got != "@Lyra hello" {
		t.Fatalf("picking with the keys left %q", got)
	}
	if rt.inView(tx.RoomToFmt("Lyra")) {
		t.Error("the suggestions stay after the name is in")
	}
	rt.see("→ Lyra")

	// A click picks too, and Escape puts the list away.
	for range len("@Lyra hello") {
		rt.tt.Key(0, ui.KeyBackspace)
	}
	rt.tt.Type("@o")
	rt.settle()
	rt.click(ui.RoleButton, tx.RoomToFmt("Orin"))
	rt.tt.Type("hi")
	rt.settle()
	if got := rt.composed(); got != "@Orin hi" {
		t.Fatalf("picking with a click left %q", got)
	}
	for range len("@Orin hi") {
		rt.tt.Key(0, ui.KeyBackspace)
	}
	rt.tt.Type("@")
	rt.settle()
	rt.tt.Key(0, ui.KeyEscape)
	rt.settle()
	if rt.inView(tx.RoomToFmt("Jade")) {
		t.Error("Escape leaves the suggestions up")
	}
}

// openMemberMenu clicks a member's logo or name.
func (rt *roomUITest) openMemberMenu(name string) {
	rt.t.Helper()
	info, ok := rt.tt.Access(rt.a.msg().RoomMemberOptionsFmt(name))
	if !ok {
		rt.t.Fatalf("no menu for %s on screen", name)
	}
	rt.tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
	rt.tt.Frame()
}

func TestRoomMemberOffersWhatToDoWithIt(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.workingRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.msg()
	rt.openMemberMenu("Jade")
	rt.settle()
	rt.snapshot("member-menu-light")
	if err := rt.tt.ChooseMenuItem(tx.RoomTalkTo()); err != nil {
		t.Fatalf("member menu: %v %v", err, rt.tt.Menu())
	}
	rt.settle()
	rt.tt.Type("ping")
	rt.settle()
	if got := rt.composed(); got != "@Jade ping" {
		t.Fatalf("\"Talk to\" then typing left %q", got)
	}
	rt.openMemberMenu("Orin")
	rt.settle()
	if err := rt.tt.ChooseMenuItem(tx.RoomTalkTo()); err != nil {
		t.Fatalf("member menu: %v %v", err, rt.tt.Menu())
	}
	rt.settle()
	if got := rt.composed(); got != "@Orin ping" {
		t.Fatalf("talking to another member left %q", got)
	}
	rt.openMemberMenu("Lyra")
	rt.settle()
	if err := rt.tt.ChooseMenuItem(tx.RoomOpenSession()); err != nil {
		t.Fatalf("member menu: %v %v", err, rt.tt.Menu())
	}
	rt.settle()
	ws := rt.a.wsCtrl().EnsureLayout()
	if blk := ws.Blocks[ws.ActiveWindow().FocusedBlockID]; blk == nil || blk.SessionID != rt.ids[1] {
		t.Fatalf("Open session did not open Lyra's chat: %+v", blk)
	}
}

func TestRoomTaskOpensToAllItSays(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.longRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.msg()
	rt.click(ui.RoleButton, tx.RoomTasksTitle())
	rt.settle()
	rt.click(ui.RoleButton, "Parse the CSV")
	rt.settle()
	rt.see("It skips the header and blank lines.", "go test ./ledger/...", "ledger/parse_test.go", "Merged as 4f2a9c1")
	rt.snapshot("task-open-light")
	rt.click(ui.RoleButton, tx.RoomViewInRoom())
	rt.settle()
	rt.snapshot("task-jumped-light")
	if !rt.inView(tx.AgentJumpToLatest()) {
		t.Fatal("\"View in room\" did not leave the end for the result")
	}
	if _, ok := rt.tt.Find("Finished Parse the CSV"); !ok {
		t.Fatal("\"View in room\" does not show where the task finished")
	}
	if rt.tt.HasText(tx.RoomViewInRoom()) {
		t.Error("the task list stays open over the conversation it went to")
	}
}

func TestRoomTimelineGoesToItsMoment(t *testing.T) {
	rt := newRoomUITest(t, 1440, 760)
	r, recs := rt.longRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.msg()
	rt.click(ui.RoleButton, tx.RoomDetails())
	rt.settle()
	joined := "Jade, Lyra and Orin joined"
	info, ok := rt.tt.AccessByRole(ui.RoleButton, joined)
	if !ok {
		t.Fatal("the timeline line is not a button")
	}
	// The details may need scrolling to their end.
	rt.tt.Wheel(info.Bounds.X+10, 400, 0, 4000)
	rt.settle()
	rt.snapshot("timeline-light")
	rt.click(ui.RoleButton, joined)
	rt.settle()
	rt.snapshot("timeline-jumped-light")
	if !rt.inView(tx.AgentJumpToLatest()) {
		t.Fatal("the timeline line did not take the room to its moment")
	}
}

func TestMemberChatLeadsBackToTheRoom(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.longRoom()
	rt.put(r, recs)
	tx := rt.a.msg()
	now := time.Now().UnixMilli()
	note := agentproto.RoomWakeNote{From: "Jade", Text: "I'll parse rows into a `Txn` struct first. You can build the sums on top of it."}
	sess, ok := rt.a.chatCtrl().AgentFindSession(rt.ids[1])
	if !ok {
		t.Fatal("no session for Lyra")
	}
	rt.a.chatCtrl().ApplyAgentHydrateResultWithMode(agentproto.HydrateResult{
		Session: sess,
		Turns: []agentproto.HydrateTurn{{TurnID: "t1", Status: "completed", StartedAtMs: now - 5000, CompletedAtMs: now, Items: []agentproto.TurnItem{
			{ID: "u1", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceRoomWake, Text: r.Title, Cwd: note.Detail()},
			{ID: "a1", Kind: "assistant", Text: "On it."},
		}}},
	}, true)
	rt.a.chatCtrl().BindActivePaneToSession(rt.ids[1])
	waiting := func(text string) agentproto.PendingSystemEvent {
		return agentproto.PendingSystemEvent{ID: text, CreatedAtMs: now, Kind: agentproto.TurnItemSourceRoomWake, Title: r.Title,
			Detail: agentproto.RoomWakeNote{From: "Jade", Text: text}.Detail()}
	}
	rt.a.chatCtrl().State.EnsureSessionView(rt.ids[1]).Sched.PendingSystemEvents = []agentproto.PendingSystemEvent{waiting("One"), waiting("Two")}
	rt.settle()
	rt.see(tx.RoomWakesWaitingFmt("Lyra", 2))
	if rt.tt.HasText(tx.SysNotifPendingDeckHint()) {
		t.Error("the waiting list keeps the hint beside its own title")
	}
	rt.snapshot("member-waiting-light")

	// The row reads as plain words: the message's code marks are gone.
	label := tx.RoomWakeLabelFmt("Jade", "I'll parse rows into a Txn struct first. You can build the sums on top of it.")
	row, ok := rt.tt.AccessByRole(ui.RoleButton, label)
	if !ok {
		t.Fatal("no wake row in Lyra's chat")
	}
	rt.tt.ClickAt(row.Bounds.X+40, row.Bounds.Y+row.Bounds.H/2)
	rt.settle()
	rt.snapshot("member-wake-open-light")
	rt.click(ui.RoleButton, tx.RoomViewInRoom())
	rt.settle()
	rt.snapshot("member-wake-jumped-light")
	ws := rt.a.wsCtrl().EnsureLayout()
	if blk := ws.Blocks[ws.ActiveWindow().FocusedBlockID]; blk == nil || blk.RoomID != r.ID {
		t.Fatalf("\"View in room\" did not open the room: %+v", blk)
	}
	if !rt.inView(tx.AgentJumpToLatest()) {
		t.Fatal("\"View in room\" left the room at its end")
	}
	if !hasAccessContaining(rt.tt, "struct first") {
		t.Fatal("\"View in room\" does not show the message")
	}
}
