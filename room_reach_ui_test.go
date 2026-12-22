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

// addressed reports whether the composer's To chip names name.
func (rt *roomUITest) addressed(name string) bool {
	rt.tt.Frame()
	info, ok := rt.tt.AccessByRole(ui.RolePopUpButton, rt.a.msg().RoomToFmt(name))
	return ok && info.Bounds.H > 0
}

// TestRoomAtCardPicksWhoToWriteTo checks the To chip and the @ card: a
// message goes to the lead unless the person picks a member or everyone,
// with the keys, a click, or the chip (docs/specs/hive.md 7.2).
func TestRoomAtCardPicksWhoToWriteTo(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.workingRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.msg()
	if !rt.addressed("Jade") || !hasPlaceholder(rt.tt, tx.RoomComposerLeadFmt("Jade")) {
		t.Fatal("a new message does not go to the lead")
	}
	if err := rt.tt.Click(tx.RoomComposerLabel()); err != nil {
		t.Fatal(err)
	}
	rt.tt.Frame()
	rt.tt.Type("@")
	rt.settle()
	rt.see(tx.RoomCardInGroup(), tx.RoomCardEveryone(), tx.RoomCardAdd(), tx.RoomCardEveryoneDescFmt(3))
	for _, name := range []string{"Jade", "Lyra", "Orin"} {
		if !rt.inView(name) {
			t.Fatalf("\"@\" does not offer %s", name)
		}
	}
	// Each line's actions are controls of their own.
	found := false
	for _, info := range rt.tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.HasPrefix(info.Name, "Add Codex · ") && strings.HasSuffix(info.Name, " only") {
			found = true
		}
	}
	if !found {
		t.Error("the default agent has no Add only of its own")
	}
	rt.snapshot("at-card-light")
	rt.tt.Key(0, ui.KeyDown)
	rt.tt.Frame()
	rt.tt.Key(0, ui.KeyEnter)
	rt.settle()
	if got := rt.composed(); got != "" {
		t.Fatalf("picking with the keys left %q in the message", got)
	}
	if !rt.addressed("Lyra") || !hasPlaceholder(rt.tt, tx.RoomComposerToFmt("Lyra")) {
		t.Fatal("picking Lyra with the keys does not address the message to her")
	}
	if rt.tt.HasText(tx.RoomCardInGroup()) {
		t.Error("the card stays after a pick")
	}
	rt.tt.Type("hello")
	rt.settle()
	if got := rt.composed(); got != "hello" {
		t.Fatalf("typing after the pick left %q", got)
	}
	// Backspace in an empty message goes back to the lead.
	for range len("hello") + 1 {
		rt.tt.Key(0, ui.KeyBackspace)
		rt.tt.Frame()
	}
	if !rt.addressed("Jade") {
		t.Fatal("Backspace in an empty message does not go back to the lead")
	}

	// An @ after words filters the card, and a click picks.
	rt.tt.Type("check this @or")
	rt.settle()
	if rt.inView("Lyra") {
		t.Error("\"@or\" still offers Lyra")
	}
	rt.click(ui.RoleButton, "Orin")
	rt.settle()
	if got := rt.composed(); got != "check this " {
		t.Fatalf("picking with a click left %q", got)
	}
	if !rt.addressed("Orin") {
		t.Fatal("clicking Orin does not address the message to Orin")
	}

	// Escape puts the card away; the chip opens it, and Everyone is a pick.
	rt.tt.Type("@")
	rt.settle()
	rt.tt.Key(0, ui.KeyEscape)
	rt.settle()
	if rt.tt.HasText(tx.RoomCardInGroup()) {
		t.Error("Escape leaves the card up")
	}
	rt.click(ui.RolePopUpButton, tx.RoomToFmt("Orin"))
	rt.settle()
	rt.click(ui.RoleButton, tx.RoomCardEveryone())
	rt.settle()
	if !rt.addressed(tx.RoomCardEveryone()) {
		t.Fatal("picking Everyone does not address the message to everyone")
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
	if got := rt.composed(); got != "ping" || !rt.addressed("Jade") {
		t.Fatalf("\"Talk to\" then typing left %q", got)
	}
	rt.openMemberMenu("Orin")
	rt.settle()
	if err := rt.tt.ChooseMenuItem(tx.RoomTalkTo()); err != nil {
		t.Fatalf("member menu: %v %v", err, rt.tt.Menu())
	}
	rt.settle()
	if got := rt.composed(); got != "ping" || !rt.addressed("Orin") {
		t.Fatalf("talking to another member left %q", got)
	}
	// See work shows what the member does, beside the conversation.
	rt.openMemberMenu("Lyra")
	rt.settle()
	if err := rt.tt.ChooseMenuItem(tx.RoomCardSeeWork()); err != nil {
		t.Fatalf("member menu: %v %v", err, rt.tt.Menu())
	}
	rt.settle()
	rt.see("Sum by category", tx.RoomMessageFmt("Lyra"), tx.RoomOpenFullChat())
	rt.snapshot("member-work-light")
	rt.click(ui.RoleButton, tx.RoomDetailsClose())
	rt.openMemberMenu("Lyra")
	rt.settle()
	if err := rt.tt.ChooseMenuItem(tx.RoomOpenFullChat()); err != nil {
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
		t.Fatal("\"View in hive\" did not leave the end for the result")
	}
	if _, ok := rt.tt.Find("Finished Parse the CSV"); !ok {
		t.Fatal("\"View in hive\" does not show where the task finished")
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
	joined := "Lyra and Orin joined"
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
		t.Fatalf("\"View in hive\" did not open the room: %+v", blk)
	}
	if !rt.inView(tx.AgentJumpToLatest()) {
		t.Fatal("\"View in hive\" left the room at its end")
	}
	if !hasAccessContaining(rt.tt, "struct first") {
		t.Fatal("\"View in hive\" does not show the message")
	}
}
