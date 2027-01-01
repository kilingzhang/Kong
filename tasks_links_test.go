package main

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"

	"github.com/egoist/mygo/ui"
)

// openTaskTabs are the tasks that stand as tabs beside the chats.
func openTaskTabs(a *app) (ids []string) {
	for _, rp := range a.wsCtrl().RightPanels {
		for _, s := range rp.Surfaces {
			if s.Kind == workspace.RPKindTask {
				ids = append(ids, s.IssueID)
			}
		}
	}
	slices.Sort(ids)
	return ids
}

// talkOfTasks has the first chat speak of its tasks, and shows it.
func talkOfTasks(a *app, tt *ui.Tester, asked, answer string) {
	sayIn(a, "sess-1", asked, answer)
	a.chatCtrl().BindWorkspaceSession("sess-1", "")
	settleTasks(tt)
}

func sayIn(a *app, sessionID, asked, answer string) {
	sv := a.chatCtrl().State.EnsureSessionView(sessionID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u", TurnID: "turn", Kind: "user", Text: asked, Status: "completed", Completed: true},
		{ID: "a", TurnID: "turn", Kind: "assistant", Text: answer, Status: "completed", Completed: true},
	}
	sv.ContentSeq++
}

// TestTaskNamesInAChatOpenTheTask: an agent writes the name of a task as a link
// to its address. That link did nothing. It opens the task beside the chat, as
// a name without a link does, in the agent's words, in code, and in the user's.
func TestTaskNamesInAChatOpenTheTask(t *testing.T) {
	a, _, tt, tx := newTasksTestApp(t)
	a.server.Status.HostLabel = "studio"
	press := func(role ui.AccessRole, name string, nth int) {
		t.Helper()
		var at []ui.AccessInfo
		for _, n := range tt.AccessAll() {
			if n.Role == role && n.Name == name {
				at = append(at, n)
			}
		}
		if len(at) <= nth {
			t.Fatalf("%d of %q show, want more than %d", len(at), name, nth)
		}
		b := at[nth].Bounds
		tt.ClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})
		settleTasks(tt)
	}
	address := agentproto.IssueURI(agentproto.IssueRef{Device: taskTestDevice, ID: "i1"})
	talkOfTasks(a, tt, "Go on with T-2 · studio, please",
		"The result is in [T-1 · studio]("+address+").\n\nThe pictures belong to T-2 · studio, and `T-1 · studio` is the other one. T-9 · studio is no task.")
	links := 0
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleLink {
			links++
		}
	}
	if links != 4 {
		t.Fatalf("%d names are links, want 4; texts=%v", links, tt.Texts())
	}
	for i, one := range []struct {
		name string
		nth  int
		want string
	}{{"T-1 · studio", 0, "i1"}, {"T-1 · studio", 1, "i1"}, {"T-2 · studio", 0, "i2"}, {"T-2 · studio", 1, "i2"}} {
		press(ui.RoleLink, one.name, one.nth)
		if got := openTaskTabs(a); !slices.Equal(got, []string{one.want}) {
			t.Fatalf("%d: beside the chat: %q, want %s", i, got, one.want)
		}
		if a.wsCtrl().EnsureLayout().InTasks() || phoneFocusedChatSession(a) != "sess-1" {
			t.Fatalf("%d: the chat is gone", i)
		}
		if win := a.wsCtrl().EnsureLayout().ActiveWindow(); a.wsCtrl().RightPanels[win.FocusedBlockID] == nil {
			t.Fatalf("%d: the task is not the pane in use, but %q", i, win.FocusedBlockID)
		}
		if i == 0 {
			shotTasks(tt, "link-opened")
		}
		for id, rp := range a.wsCtrl().RightPanels {
			for _, s := range slices.Clone(rp.Surfaces) {
				a.wsCtrl().CloseRightPanelSurface(id, rp, s.ID)
			}
		}
		settleTasks(tt)
	}

	// Resting on it tells what it is, and not where its address leads.
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleLink && n.Name == "T-1 · studio" {
			tt.MoveTo(ui.Point{X: n.Bounds.X + n.Bounds.W/2, Y: n.Bounds.Y + n.Bounds.H/2})
			break
		}
	}
	settleTasks(tt)
	tt.Advance(2 * time.Second)
	waitTasks(t, tt, "tip", func() bool { return tt.HasText("T-1 · studio · " + tx.IssueStageBuild()) })
	if !tt.HasText("The phone app closes after signing in") || tt.HasText(address) {
		t.Fatalf("the tip says %v", tt.Texts())
	}
	shotTasks(tt, "link-tip")

	// One that is gone says so.
	a.openTaskLink("", agentproto.IssueURI(agentproto.IssueRef{Device: taskTestDevice, ID: "gone"}))
	settleTasks(tt)
	if !tt.HasText(tx.IssueGone()) {
		t.Fatalf("nothing says that the task is gone; texts=%v", tt.Texts())
	}
}

// TestALinkToNoTaskIsText: an agent can write a link to a task that is not
// there, or no longer. Only its words show then, and they become a link once the
// task is known.
func TestALinkToNoTaskIsText(t *testing.T) {
	a, _, tt, _ := newTasksTestApp(t)
	a.server.Status.HostLabel = "studio"
	ref := agentproto.IssueRef{Device: taskTestDevice, ID: "i9"}
	address := agentproto.IssueURI(ref)
	links := func(name string) (n int) {
		for _, e := range tt.AccessAll() {
			if e.Role == ui.RoleLink && e.Name == name {
				n++
			}
		}
		return n
	}
	talkOfTasks(a, tt, "Is it in [T-9 · studio]("+address+")?",
		"It is in [T-9 · studio]("+address+"), and **[the shop]("+address+")** too.\n\n```kong-ui\n<Row><Link href=\""+address+"\">The ledger</Link></Row>\n```\n")
	names := map[string]int{"T-9 · studio": 2, "the shop": 1, "The ledger": 1}
	check := func(when string, there bool) {
		t.Helper()
		settleTasks(tt)
		for name, want := range names {
			if !there {
				want = 0
			}
			if got := links(name); got != want {
				t.Errorf("%s: %d links to %q, want %d", when, got, name, want)
			}
		}
		if !tt.HasText("T-9 · studio") || !tt.HasText("The ledger") || tt.HasText(address) {
			t.Errorf("%s: texts=%v", when, tt.Texts())
		}
		shotTasks(tt, "link-"+when)
	}
	news := func(seq, deletedAtMs int64) {
		t.Helper()
		raw, err := json.Marshal(agentproto.IssueSummary{ID: ref.ID, Home: ref.Device, Number: 9, Title: "A ledger for the shop", State: agentproto.IssueOpenState, LastSeq: seq, DeletedAtMs: deletedAtMs})
		if err != nil || !a.issues().HandleServerEvent(localServerID, raw) {
			t.Fatalf("the task was not taken: %v", err)
		}
	}
	check("unknown", false)
	news(1, 0)
	check("known", true)
	news(2, time.Now().UnixMilli())
	check("deleted", false)
}

// TestTaskNamesOnATask: a name in the text of a task turns the page to that
// task, and beside a chat it opens there.
func TestTaskNamesOnATask(t *testing.T) {
	a, h, tt, _ := newTasksTestApp(t)
	a.server.Status.HostLabel = "studio"
	text := "Goes with T-2 · studio."
	if err := h.add("i1", agentproto.IssueRecord{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Description: &text}}); err != nil {
		t.Fatal(err)
	}
	a.showTasks("i1")
	waitTasks(t, tt, "text of the task", func() bool { return tt.HasText("Goes with") })
	clickNamed(t, tt, ui.RoleLink, "T-2 · studio")
	settleTasks(tt)
	if got := a.issuesUI().Shown(); got != "i2" || !a.wsCtrl().EnsureLayout().InTasks() {
		t.Fatalf("the page shows %q", got)
	}

	talkOfTasks(a, tt, "Go on", "This is T-1 · studio.")
	clickNamed(t, tt, ui.RoleLink, "T-1 · studio")
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleLink, "T-2 · studio")
	settleTasks(tt)
	if got := openTaskTabs(a); !slices.Equal(got, []string{"i1", "i2"}) || a.wsCtrl().EnsureLayout().InTasks() {
		t.Fatalf("beside the chat: %q", got)
	}
}

// TestTaskNamesOnAPhone: the task is the next screen, with the way back.
func TestTaskNamesOnAPhone(t *testing.T) {
	a, _, tt, _ := newPhoneTasksTestApp(t)
	a.server.Status.HostLabel = "studio"
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabSessions
	talkOfTasks(a, tt, "How far is it?", "The result is in T-1 · studio.")
	shotTasks(tt, "link-phone-chat")
	clickNamed(t, tt, ui.RoleLink, "T-1 · studio")
	settleTasks(tt)
	if !tt.HasText("It happens now and then.") || tt.HasText("The result is in") {
		t.Fatalf("the task does not show; texts=%v", tt.Texts())
	}
	shotTasks(tt, "link-phone-task")
}

// TestTaskNamesInABotsChat: in the words of a Bot, and in a card it answers with.
func TestTaskNamesInABotsChat(t *testing.T) {
	a, _, tt, _ := newTasksTestApp(t)
	a.server.Status.HostLabel = "studio"
	address := agentproto.IssueURI(agentproto.IssueRef{Device: taskTestDevice, ID: "i2"})
	chatID := kit.QualifyServerEntityID(localServerID, "chat-b1")
	sayIn(a, chatID, "What is open?", "First T-1 · studio.\n\n```kong-ui\n<Row><Link href=\""+address+"\">The screenshots</Link></Row>\n```\n")
	a.openBotChat(chatID)
	settleTasks(tt)
	for i, name := range []string{"T-1 · studio", "The screenshots"} {
		waitTasks(t, tt, "link", func() bool { _, ok := tt.AccessByRole(ui.RoleLink, name); return ok })
		clickNamed(t, tt, ui.RoleLink, name)
		settleTasks(tt)
		if got := openTaskTabs(a); !slices.Equal(got, []string{"i1", "i2"}[:i+1]) || a.wsCtrl().EnsureLayout().InTasks() {
			t.Fatalf("after %q, beside the chat of the Bot: %q", name, got)
		}
	}
	if win := a.wsCtrl().EnsureLayout().ActiveWindow(); a.wsCtrl().RightPanels[win.FocusedBlockID] == nil {
		t.Fatalf("the task is not the pane in use, but %q", win.FocusedBlockID)
	}
	shotTasks(tt, "link-bot")
}

// TestTaskNamesInAHive: what is said in a group chat opens tasks beside it.
func TestTaskNamesInAHive(t *testing.T) {
	rt := newRoomUITest(t, 1280, 820)
	rt.a.server.Status.HostID, rt.a.server.Status.HostLabel = taskTestDevice, "studio"
	raw, err := json.Marshal(agentproto.IssueSummary{ID: "i7", Home: taskTestDevice, Number: 7, Title: "A ledger for the shop", State: agentproto.IssueOpenState, LastSeq: 1})
	if err != nil || !rt.a.issues().HandleServerEvent(localServerID, raw) {
		t.Fatalf("the task was not taken: %v", err)
	}
	r, records := rt.workingRoom()
	records = append(records,
		agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "It is all for T-7 · studio."}},
		agentproto.RoomRecord{Author: "m2", Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "I wrote it down there.", To: agentproto.RoomAuthorPerson}})
	rt.put(r, records)
	rt.a.openRoom(roomUITestID)
	rt.settle()
	rt.click(ui.RoleLink, "T-7 · studio")
	rt.settle()
	if got := openTaskTabs(rt.a); !slices.Equal(got, []string{"i7"}) || rt.a.wsCtrl().EnsureLayout().InTasks() {
		t.Fatalf("beside the hive: %q", got)
	}
	rt.snapshot("link-hive")
}
