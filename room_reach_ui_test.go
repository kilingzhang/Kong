package main

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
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
	info, ok := rt.tt.AccessNamed(rt.a.tx().RoomComposerLabel())
	if !ok {
		rt.t.Fatal("no composer on screen")
	}
	return info.Value
}

// composer is where the room's composer stands.
func (rt *roomUITest) composer() ui.Rect {
	rt.t.Helper()
	info, ok := rt.tt.AccessNamed(rt.a.tx().RoomComposerLabel())
	if !ok {
		rt.t.Fatal("no composer on screen")
	}
	return info.Bounds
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
	jump := rt.a.tx().AgentJumpToLatest()
	if rt.inView(jump) {
		t.Fatal("the way back shows while the end does")
	}
	rt.tt.Wheel(ui.Point{X: 550, Y: 300}, 0, -900, false, 0)
	rt.settle()
	if !rt.inView(jump) {
		t.Fatal("scrolled up, the room offers no way back")
	}
	if rt.tt.HasText(rt.a.tx().RoomNewMessagesFmt(1)) {
		t.Error("nothing new came, and the button counts a message")
	}
	recs = append(recs, agentproto.RoomRecord{Author: "m2", Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "The sums are in."}})
	rt.put(r, recs)
	rt.settle()
	rt.see(rt.a.tx().RoomNewMessagesFmt(1))
	rt.snapshot("jump-light")
	rt.click(ui.RoleButton, jump)
	rt.settle()
	rt.see("The sums are in.")
	if rt.inView(jump) {
		t.Fatal("back at the end, the button stays")
	}
}

// TestTheWayBackLandsAtTheEnd checks the button from a place whose messages
// below were never drawn, so their heights are guesses when the glide starts.
func TestTheWayBackLandsAtTheEnd(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.longRoom()
	for i := range 40 {
		recs = append(recs, agentproto.RoomRecord{Author: []string{"m1", "m2"}[i/3%2], Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{
			Text: strings.Repeat("A longer note about how this part went and what is left of it. ", 1+i%7),
		}})
	}
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	first := int64(0)
	rt.a.roomUI().ShowRecord(r.ID, func(e *agentchat.RoomEntry) int64 { first = e.Records[2].Seq; return first })
	rt.settle()
	jump := rt.a.tx().AgentJumpToLatest()
	if first == 0 || !rt.inView(jump) {
		t.Fatal("the conversation did not go to its start")
	}
	rt.click(ui.RoleButton, jump)
	rt.settle()
	rt.settle()
	if rt.inView(jump) {
		t.Fatal("the way back stopped before the end")
	}
}

// TestRoomAtCardPicksWhoToWriteTo checks the @ card: an @ in the message
// offers the members and everyone, and a pick puts the name in the message
// (docs/specs/hive.md 7.2).
func TestRoomAtCardPicksWhoToWriteTo(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.workingRoom()
	// Nobody asks, so a plain message goes to the lead.
	r.Tasks[3].State, r.Tasks[3].Question, r.Tasks[3].Options = agentproto.RoomTaskDoing, "", nil
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.tx()
	if !rt.hints(tx.RoomComposerPlaceholder()) {
		t.Fatal("the message box does not say that an @ names somebody")
	}
	if err := rt.tt.Click(tx.RoomComposerLabel()); err != nil {
		t.Fatal(err)
	}
	rt.tt.Frame()
	rt.tt.Type("@")
	rt.settle()
	rt.see(tx.RoomCardEveryone(), tx.RoomCardEveryoneDescFmt(3), tx.RoomAddMembers())
	for _, name := range []string{"Jade", "Lyra", "Orin"} {
		if !rt.inView(name) {
			t.Fatalf("\"@\" does not offer %s", name)
		}
	}
	rt.snapshot("at-card-light")
	rt.tt.SetDark(true)
	rt.settle()
	rt.snapshot("at-card-dark")
	rt.tt.SetDark(false)
	rt.tt.Key(0, ui.KeyDown)
	rt.tt.Frame()
	rt.tt.Key(0, ui.KeyEnter)
	rt.settle()
	if got := rt.composed(); got != "@Lyra " {
		t.Fatalf("picking with the keys left %q in the message", got)
	}
	if rt.inView(tx.RoomCardEveryone()) {
		t.Error("the card stays after a pick")
	}

	// An @ after words filters the card, and a click picks a second one.
	rt.tt.Type("check this with @or")
	rt.settle()
	if rt.inView("Lyra") {
		t.Error("\"@or\" still offers Lyra")
	}
	rt.click(ui.RoleButton, "Orin")
	rt.settle()
	if got := rt.composed(); got != "@Lyra check this with @Orin " {
		t.Fatalf("picking with a click left %q", got)
	}

	// Escape puts the card away until more is typed, and Everyone is a pick.
	rt.tt.Type("@")
	rt.settle()
	rt.tt.Key(0, ui.KeyEscape)
	rt.settle()
	if rt.inView(tx.RoomCardEveryone()) {
		t.Error("Escape leaves the card up")
	}
	for range len("@Lyra check this with @Orin @") {
		rt.tt.Key(0, ui.KeyBackspace)
	}
	rt.settle()
	rt.tt.Type("@")
	rt.settle()
	var last ui.Rect
	for _, info := range rt.tt.AccessAll() {
		// The card's line, rather than the button in the composer.
		if info.Name == tx.RoomAddMembers() && info.Bounds.W > 100 {
			last = info.Bounds
		}
	}
	if gap := rt.composer().Y - (last.Y + last.H); last.H == 0 || gap < 8 || gap > 40 {
		t.Errorf("the card ends %v above the message, away from what opened it", gap)
	}
	rt.click(ui.RoleButton, tx.RoomCardEveryone())
	rt.settle()
	if got := rt.composed(); got != "@Everyone " {
		t.Fatalf("picking Everyone left %q", got)
	}
}

// TestTheAtCardOpensWhereverAnAtIsTyped: after any character, anywhere in the
// message, with the full-width @ of a Chinese input method, and again after
// Escape put it away.
func TestTheAtCardOpensWhereverAnAtIsTyped(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.workingRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.tx()
	if err := rt.tt.Click(tx.RoomComposerLabel()); err != nil {
		t.Fatal(err)
	}
	rt.tt.Frame()
	open := func() bool { return rt.inView(tx.RoomCardEveryone()) }
	empty := func() {
		rt.tt.Key(ui.Cmd, ui.KeyA)
		rt.tt.Key(0, ui.KeyBackspace)
		rt.settle()
	}
	for _, tc := range []struct{ before, at, after, want string }{
		{"", "@", "", "@Lyra "},
		{"请", "@", "", "请@Lyra "},
		{"看下 README", "@", "", "看下 README @Lyra "},
		{"第2", "@", "", "第2 @Lyra "},
		{"", "＠", "", "@Lyra "},
		{"请", "@", "看一下", "请@Lyra 看一下"},
		{"ask ", "@", " to check", "ask @Lyra to check"},
	} {
		rt.tt.Type(tc.before + tc.after)
		rt.settle()
		for range []rune(tc.after) {
			rt.tt.Key(0, ui.KeyLeft)
		}
		rt.tt.Type(tc.at)
		rt.settle()
		if !open() {
			t.Errorf("%q%s%q opens no card", tc.before, tc.at, tc.after)
		}
		rt.tt.Key(0, ui.KeyDown)
		rt.tt.Key(0, ui.KeyEnter)
		rt.settle()
		if got := rt.composed(); got != tc.want {
			t.Errorf("a pick after %q%s%q left %q, want %q", tc.before, tc.at, tc.after, got, tc.want)
		}
		if open() {
			t.Errorf("the card stays after a pick in %q", tc.want)
		}
		empty()
	}

	rt.tt.Type("@")
	rt.settle()
	rt.tt.Key(0, ui.KeyEscape)
	rt.settle()
	if open() {
		t.Error("Escape leaves the card up")
	}
	rt.tt.Key(0, ui.KeyBackspace)
	rt.tt.Type("@")
	rt.settle()
	if !open() {
		t.Error("an @ typed again after Escape opens no card")
	}
	empty()

	// An email address is no name, and the arrows go through a message with
	// names in it without opening the card.
	rt.tt.Type("me@example.com")
	rt.settle()
	if open() || rt.inView(tx.RoomAddMembers()+"…") {
		t.Error("an email address opens the card")
	}
	empty()
	rt.tt.Type("@Lyra go on")
	rt.settle()
	for range len("ra go on") {
		rt.tt.Key(0, ui.KeyLeft)
		rt.settle()
	}
	for _, info := range rt.tt.AccessAll() {
		if info.Name == "Lyra" && info.Selected {
			t.Error("the caret in a name opens the card")
		}
	}
}

// TestAPlainMessageAnswersWhoAsked checks that the composer says so, and leads
// to the question; a name turns the message to somebody else.
func TestAPlainMessageAnswersWhoAsked(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.longRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.tx()
	replying := tx.RoomReplyingFmt("Orin")
	if !rt.hints(replying) {
		t.Fatal("the message box does not say that a message answers Orin")
	}
	rt.typeAt()
	rt.snapshot("recipient-card-light")
	rt.click(ui.RoleButton, tx.RoomCardQuestionFmt("Orin"))
	rt.settle()
	rt.snapshot("question-jumped-light")
	if !rt.inView("Round to cents") {
		t.Fatal("the card does not lead to Orin's question")
	}
	if got := rt.composed(); got != "" || !rt.hints(replying) {
		t.Fatalf("the @ that opened the card stays in the message: %q", got)
	}
}

// typeAt types an @ in the message box.
func (rt *roomUITest) typeAt() {
	rt.t.Helper()
	if err := rt.tt.Click(rt.a.tx().RoomComposerLabel()); err != nil {
		rt.t.Fatal(err)
	}
	rt.tt.Frame()
	rt.tt.Type("@")
	rt.settle()
}

// openMemberMenu clicks a member's character or name.
func (rt *roomUITest) openMemberMenu(name string) {
	rt.t.Helper()
	info, ok := rt.tt.AccessNamed(rt.a.tx().RoomMemberOptionsFmt(name))
	if !ok {
		rt.t.Fatalf("no menu for %s on screen", name)
	}
	rt.tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
	rt.tt.Frame()
}

func TestRoomMemberOffersWhatToDoWithIt(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.workingRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.tx()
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
	if got := rt.composed(); got != "@Orin @Jade ping" {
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
	// Lyra's chat leads to the hive it is in, and offers to start no other one
	// before that hive has ended.
	rt.see(tx.RoomOpenRoom())
	for _, state := range []string{agentproto.RoomStateWorking, agentproto.RoomStateFinished, agentproto.RoomStateEnded} {
		r.State = state
		rt.put(r, recs)
		rt.settle()
		_, offers := rt.tt.AccessByRole(ui.RoleButton, tx.RoomOpenTitle())
		if want := state == agentproto.RoomStateEnded; offers != want {
			t.Errorf("the hive is %s: its member's chat offers to start one: %v, want %v", state, offers, want)
		}
	}
}

func TestRoomTaskOpensToAllItSays(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.longRoom()
	r.Tasks[0].Result = "Parsed rows into `Txn{Date, Category, Amount}`.\n\nIt skips the header and blank lines."
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.tx()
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
	if _, ok := rt.tt.Find("Finished “Parse the CSV”"); !ok {
		t.Fatal("\"View in hive\" does not show where the task finished")
	}
	if rt.tt.HasText(tx.RoomViewInRoom()) {
		t.Error("the task list stays open over the conversation it went to")
	}
}

// TestATaskThatNeedsOthersSaysSo checks that a task nobody can start yet is
// not offered to be handed out, and says what it waits for.
func TestATaskThatNeedsOthersSaysSo(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.workingRoom()
	r.Tasks[2].Needs = []string{"t1", "t2"}
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.tx()
	rt.click(ui.RoleButton, tx.RoomTasksTitle())
	rt.settle()
	rt.see(tx.RoomTaskNeedsFmt(tx.RoomTaskQuoteFmt("Sum by category")))
	if rt.tt.HasText(tx.RoomGiveTo()) {
		t.Fatal("a task that needs another done first is offered to be handed out")
	}
	r.Tasks[1].State = agentproto.RoomTaskDone
	rt.put(r, recs)
	rt.settle()
	rt.see(tx.RoomGiveTo())
}

// TestAHiveRaisesNoWorkingNotice checks that its members, who wake each other
// all the time, raise no "working" notice over the chat.
func TestAHiveRaisesNoWorkingNotice(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.workingRoom()
	host := &shellHost{a: rt.a}
	if _, ok := host.SessionNotifyTarget(rt.ids[0]); !ok {
		t.Fatal("an ordinary session raises no working notice")
	}
	rt.put(r, recs)
	if _, ok := host.SessionNotifyTarget(rt.ids[0]); ok {
		t.Fatal("a member of a hive raises a working notice")
	}
}

// TestOnlyWhoeverIsAtWorkTypes: a member that waits for the person's answer, or
// is in a paused hive, does not show as typing, though its turn still ends
// (docs/specs/hive.md 7.2).
func TestOnlyWhoeverIsAtWorkTypes(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	tx := rt.a.tx()
	types := func(name string) bool {
		info, ok := rt.tt.AccessByRole(ui.RoleButton, tx.RoomOpenSessionOfFmt(name))
		return ok && info.Bounds.H > 0
	}
	for i := range rt.snap.Sessions {
		rt.snap.Sessions[i].Status = "running"
	}
	rt.a.chatCtrl().ApplyAgentIndex(rt.snap)
	r, recs := rt.workingRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	if !types("Lyra") || types("Orin") {
		t.Fatalf("Lyra works and types: %v; Orin asked and types: %v", types("Lyra"), types("Orin"))
	}
	// The sidebar names the same people: once Orin has its answer, both.
	r.Tasks[3].State = agentproto.RoomTaskDone
	rt.put(r, recs)
	rt.settle()
	e, _ := rt.a.rooms().Room(r.ID)
	if got, want := rt.a.roomUI().SidebarStatus(e, tx), tx.RoomSidebarWorkingFmt(tx.RoomNamesAndFmt("Lyra", "Orin"))+" · "+tx.RoomTasksProgressFmt("2", "4"); got != want {
		t.Fatalf("the sidebar says %q, want %q", got, want)
	}
	r.State, r.PausedBy = agentproto.RoomStatePaused, agentproto.RoomAuthorPerson
	rt.put(r, recs)
	rt.settle()
	if types("Lyra") {
		t.Fatal("somebody types in a paused hive")
	}
}

func TestRoomTimelineGoesToItsMoment(t *testing.T) {
	rt := newRoomUITest(t, 1440, 760)
	r, recs := rt.longRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.tx()
	rt.click(ui.RoleButton, tx.RoomDetails())
	rt.settle()
	joined := "Lyra and Orin joined"
	info, ok := rt.tt.AccessByRole(ui.RoleButton, joined)
	if !ok {
		t.Fatal("the timeline line is not a button")
	}
	// The details may need scrolling to their end.
	rt.tt.Wheel(ui.Point{X: info.Bounds.X + 10, Y: 400}, 0, 4000, false, 0)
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
	tx := rt.a.tx()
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
	rt.tt.ClickAt(ui.Point{X: row.Bounds.X + 40, Y: row.Bounds.Y + row.Bounds.H/2})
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

// TestRoomEndSaysWhatStands checks the end of the chat, in Chinese: what the
// person has to act on stands there until they do, and is told once
// (docs/specs/hive.md 7.2).
func TestRoomEndSaysWhatStands(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	rt.a.prefs.Interface.Language = "zh-Hans"
	r, recs := rt.workingRoom()
	tx := rt.a.tx()
	r.Members[2].Trouble = "OpenCode 登录过期"
	r.Tasks[3].State, r.Tasks[3].Question, r.Tasks[3].Options, r.Tasks[3].Holder = agentproto.RoomTaskOpen, "", nil, ""
	r.Tasks[2].Waiting, r.Tasks[2].Reason = true, "没有成员能打开这个项目"
	recs = append(recs,
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTrouble, Trouble: &agentproto.RoomTrouble{Member: "m3", Why: r.Members[2].Trouble}},
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "@Lyra 金额先保留两位小数，@Orin 的测试等它登录好再写。"}},
	)
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	rt.see("OpenCode 登录过期", "没有成员能打开这个项目", tx.RoomGiveTo())
	if n := countTestText(rt.tt.Tester, tx.RoomActivityTroubleFmt(r.Members[2].Trouble)); n != 1 {
		t.Errorf("the trouble shows %d times", n)
	}
	rt.click(ui.RoleButton, tx.RoomOpenSessionOfFmt("Lyra"))
	rt.settle()
	if rt.inView(tx.RoomComposerLabel()) {
		t.Error("a tap on who is at work does not open its chat")
	}
	rt.a.openRoom(r.ID)
	rt.settle()
	rt.snapshot("stands-zh-light")

	r.State, r.PausedBy = agentproto.RoomStatePaused, agentproto.RoomAuthorPerson
	rt.put(r, append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{On: true}}))
	rt.settle()
	if n := countTestText(rt.tt.Tester, tx.RoomPausedByYou()); n != 1 {
		t.Errorf("the pause shows %d times; texts=%v", n, rt.tt.Texts())
	}
	rt.see(tx.RoomGoOn())
	rt.tt.SetDark(true)
	rt.settle()
	rt.snapshot("paused-zh-dark")
}

// TestALongHiveDrawsWhatIsInView: a hive that said a lot draws only what is in
// view, stays at its end as more comes, and still reaches any moment.
func TestALongHiveDrawsWhatIsInView(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.workingRoom()
	say := func(text string) {
		recs = append(recs, agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: text}})
	}
	for i := range 600 {
		say("Note " + strconv.Itoa(i) + " with a few more words, and then a few more.")
	}
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	if !rt.tt.HasText("Note 599 with a few more words, and then a few more.") {
		t.Fatal("a long hive does not open at its end")
	}
	drawn := 0
	for _, text := range rt.tt.Texts() {
		if strings.HasPrefix(text, "Note ") {
			drawn++
		}
	}
	if drawn > 40 {
		t.Fatalf("%d of 600 messages are drawn", drawn)
	}

	tx := rt.a.tx()
	rt.typeAt()
	rt.click(ui.RoleButton, tx.RoomCardQuestionFmt("Orin"))
	rt.settle()
	if !rt.inView("Round to cents") {
		t.Fatal("the card does not lead to a question far up")
	}
	// What comes in leaves the person where they are, and is counted.
	say("One more thing.")
	rt.put(r, recs)
	rt.settle()
	if !rt.inView("Round to cents") || !rt.tt.HasText(tx.RoomNewMessagesFmt(1)) {
		t.Fatalf("a message that came in moved the person, or is not counted; texts=%v", rt.tt.Texts())
	}
	rt.click(ui.RoleButton, tx.AgentJumpToLatest())
	rt.settle()
	rt.settle()
	if !rt.tt.HasText("One more thing.") || rt.inView(tx.AgentJumpToLatest()) {
		t.Fatalf("the way back does not reach the end; texts=%v", rt.tt.Texts())
	}
}

// TestTheHiveKeepsItsPlaceBesideAPanel checks that a panel opened beside the
// hive, which makes its messages wrap at another width, leaves the
// conversation where it was: at its end, or at the message on screen.
// TestComingBackToAHiveShowsItsEnd: a hive left at its end shows its end when
// the person comes back from another hive in the same pane, whatever was said
// meanwhile.
func TestComingBackToAHiveShowsItsEnd(t *testing.T) {
	rt := newRoomUITest(t, 960, 690)
	r, recs := rt.workingRoom()
	other, theirs := rt.longRoom()
	other.ID, other.Home, other.Lead = "room-1700000000000-2", rt.ids[2], "m3"
	other.Members = []agentproto.RoomMember{{ID: "m3", Name: "Nova", SessionID: rt.ids[2], Agent: "codex"}}
	other.Tasks = nil
	for i := range theirs {
		theirs[i].Task, theirs[i].Kind = nil, agentproto.RoomRecordSay
		theirs[i].Say = &agentproto.RoomSay{Text: strings.Repeat("Another hive says this. ", 6)}
		theirs[i].Author = "m3"
	}
	rt.put(r, recs)
	rt.put(other, theirs)
	pill := rt.a.tx().AgentJumpToLatest()
	for i, more := range []int{0, 2, 12, 60} {
		for j := range more {
			recs = append(recs, agentproto.RoomRecord{Author: []string{"m1", "m2"}[j%2], Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{
				Text: "Note " + strconv.Itoa(j) + strings.Repeat(" with a few more words", 4+j%5*6),
			}})
		}
		rt.put(r, recs)
		for _, id := range []string{r.ID, other.ID} {
			rt.a.openRoom(id)
			rt.settle()
			rt.settle()
			if rt.inView(pill) {
				t.Fatalf("round %d, %d more messages: %s does not show its end", i, more, id)
			}
		}
	}
}

func TestTheHiveKeepsItsPlaceBesideAPanel(t *testing.T) {
	rt := newRoomUITest(t, 960, 690)
	r, recs := rt.workingRoom()
	for i := range 40 {
		recs = append(recs, agentproto.RoomRecord{Author: []string{"m1", "m2"}[i%2], Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{
			Text: "Note " + strconv.Itoa(i) + strings.Repeat(" with a few more words", 4+i%5*6),
		}})
	}
	r.State = agentproto.RoomStateFinished
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	pill := rt.a.tx().AgentJumpToLatest()
	block := rt.a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	title := "Everything the hive changed so far"
	panel := func(open bool) {
		t.Helper()
		if open {
			(&roomUIHost{a: rt.a}).ShowDiff(block, title, agentproto.RoomDiff{RoomID: r.ID, Patch: "--- a/a.py\n+++ b/a.py\n@@ -1 +1 @@\n-a\n+b\n"})
		} else {
			(&threadDetailsHost{a: rt.a}).ToggleRightPanel(block)
		}
		rt.settle()
		rt.settle()
	}
	panel(true)
	if rt.inView(pill) {
		t.Fatal("a panel beside the hive took the conversation away from its end")
	}
	// The tab's long title gives way to the buttons beside it.
	closeTab, _ := rt.tt.AccessByRole(ui.RoleButton, rt.a.tx().RpTabClose()+" "+title)
	grow, _ := rt.tt.AccessByRole(ui.RoleButton, rt.a.tx().RpMaximizeTooltip())
	if closeTab.Bounds.W == 0 || grow.Bounds.W == 0 || closeTab.Bounds.X+closeTab.Bounds.W > grow.Bounds.X {
		t.Errorf("the tab lies under the panel's buttons: %+v %+v", closeTab.Bounds, grow.Bounds)
	}
	rt.snapshot("beside-panel")
	panel(false)
	if rt.inView(pill) {
		t.Fatal("closing the panel took the conversation away from its end")
	}

	rt.a.roomUI().ShowRecord(r.ID, func(e *agentchat.RoomEntry) int64 { return e.Records[len(e.Records)-20].Seq })
	rt.settle()
	shows := func() bool { return hasAccessContaining(rt.tt, "Note 20 ") }
	if !shows() {
		t.Fatal("the conversation did not go to the message")
	}
	panel(true)
	if !shows() {
		t.Fatal("a panel beside the hive took the conversation away from its message")
	}
}

// TestKongsReasonsAreInThePersonsLanguage checks that why a hive paused, why a
// member stopped and why a task waits read in the person's language, though
// the members' records have them in English.
func TestKongsReasonsAreInThePersonsLanguage(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	rt.a.prefs.Interface.Language = "zh-Hans"
	r, recs := rt.workingRoom()
	r.State, r.PausedBy, r.PausedWhy = agentproto.RoomStatePaused, agentproto.RoomAuthorKong, agentproto.RoomWhyRounds.Text("60")
	r.Members[2].Trouble = agentproto.RoomWhyTurnFailed.Text()
	r.Tasks[2].Waiting, r.Tasks[2].Reason = true, agentproto.RoomWhyNobodyCould.Text()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.tx()
	rt.see(
		tx.RoomPausedWhyFmt(tx.RoomWhyRoundsFmt("60")),
		tx.RoomActivityTroubleFmt(tx.RoomWhyTurnFailed()),
		tx.RoomWaitsWhyFmt(tx.RoomTaskQuoteFmt("Print the report"), tx.RoomWhyNobodyCould()),
	)
	for _, english := range []string{"rounds without you", "turn failed", "nobody in the room"} {
		if hasTextContaining(rt.tt.Tester, english) || hasAccessContaining(rt.tt, english) {
			t.Errorf("%q shows in English", english)
		}
	}
}

// TestTheTaskListKeepsAChoiceWhileTasksFinish checks that a task finished by
// somebody meanwhile, which changes the count over the list, loses neither
// whom the person picks from an open menu nor a title being typed.
func TestTheTaskListKeepsAChoiceWhileTasksFinish(t *testing.T) {
	rt := newRoomUITest(t, 1440, 900)
	r, recs := rt.workingRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.tx()
	rt.click(ui.RoleButton, tx.RoomTasksTitle())
	if err := rt.tt.Click(tx.RoomAddTask()); err != nil {
		t.Fatal(err)
	}
	rt.tt.Type("Docs")
	if err := rt.tt.Click(tx.RoomGiveTo()); err != nil {
		t.Fatal(err)
	}
	r.Tasks[1].State = agentproto.RoomTaskDone
	rt.put(r, recs)
	rt.settle()
	if err := rt.tt.ChooseMenuItem("Lyra"); err != nil {
		t.Fatal(err)
	}
	rt.settle()
	// The computer knows no such hive, so the choice comes back as an error.
	rt.see(tx.RoomActionFailed())
	if err := rt.tt.Click(tx.RoomAddTask()); err != nil {
		t.Fatal(err)
	}
	r.Tasks[2].State, r.Tasks[2].Holder = agentproto.RoomTaskDone, "m2"
	rt.put(r, recs)
	rt.settle()
	rt.tt.Type(" too")
	rt.settle()
	if info, _ := rt.tt.AccessNamed(tx.RoomAddTask()); !strings.Contains(info.Value, "Docs") || !strings.Contains(info.Value, "too") {
		t.Fatalf("the title being typed was lost: %q", info.Value)
	}
}

// TestTheHivesChangesNameTheirFiles checks that what a hive changed in several
// files is read one file at a time, each picked by its name.
func TestTheHivesChangesNameTheirFiles(t *testing.T) {
	rt := newRoomUITest(t, 1440, 900)
	r, recs := rt.workingRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	(&roomUIHost{a: rt.a}).ShowDiff(rt.a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID, "The ledger", agentproto.RoomDiff{RoomID: r.ID, Patch: strings.Join([]string{
		"diff --git a/README.md b/README.md", "index 1..2 100644", "--- a/README.md", "+++ b/README.md",
		"@@ -1,2 +1,2 @@", " # Ledger", "-Reads nothing", "+Reads the CSV",
		"diff --git a/ledger_test.py b/ledger_test.py", "new file mode 100644", "index 0..3", "--- /dev/null", "+++ b/ledger_test.py",
		"@@ -0,0 +1,2 @@", "+import ledger", "+assert ledger.total() == 3", "",
	}, "\n")})
	rt.settle()
	rt.settle()
	rt.see("README.md", "ledger_test.py", "+Reads the CSV")
	if hasTextContaining(rt.tt.Tester, "import ledger") || hasTextContaining(rt.tt.Tester, "new file mode") {
		t.Fatal("the files run together")
	}
	rt.snapshot("changes")
	rt.click(ui.RoleButton, "ledger_test.py")
	rt.settle()
	rt.see("+import ledger")
	if hasTextContaining(rt.tt.Tester, "Reads the CSV") {
		t.Fatal("picking a file leaves the other one on screen")
	}
	rt.snapshot("changes-second")
}

// TestTheComputerStandsByTheNameWhenTheyDiffer checks that a member on another
// computer than the project's shows which, and that nobody does while all are
// on one.
func TestTheComputerStandsByTheNameWhenTheyDiffer(t *testing.T) {
	rt := newRoomUITest(t, 1440, 900)
	r, recs := rt.workingRoom()
	last := len(r.Members) - 1
	r.Members[last].Computer, r.Members[last].ComputerName = "srv-mini", "Mac mini"
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	rt.see("Mac mini")
	for i := range r.Members {
		r.Members[i].Computer, r.Members[i].ComputerName = "srv-mini", "Mac mini"
	}
	rt.put(r, recs)
	rt.settle()
	if hasTextContaining(rt.tt.Tester, "Mac mini") {
		t.Fatal("the computer is named though all members are on it")
	}
}
