package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	home "kong/internal/agentsvc/issues"
	"kong/internal/ui/kit"
	"kong/locales"
)

const taskTestDevice = "hostid:tasktest"

// taskHome keeps tasks as their device does, by the same rules.
type taskHome struct {
	a      *app
	gw     *FakeGateway
	states map[string]*home.State
	mu     sync.Mutex
	calls  []string
	// created gets the parameters of a chat that is started.
	created chan map[string]any
}

// wait waits until a call was made.
func (h *taskHome) wait(t *testing.T, call string) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		h.mu.Lock()
		found := slices.ContainsFunc(h.calls, func(s string) bool { return strings.HasPrefix(s, call) })
		h.mu.Unlock()
		if found {
			return
		}
	}
	t.Fatalf("no call %q, calls: %q", call, h.calls)
}

func (h *taskHome) createdFor(t *testing.T) map[string]any {
	t.Helper()
	select {
	case in := <-h.created:
		return in
	case <-time.After(3 * time.Second):
		t.Fatal("no chat was started")
		return nil
	}
}

func (h *taskHome) add(id string, r agentproto.IssueRecord) error {
	st := h.states[id]
	if st == nil {
		st = home.NewState(id)
	}
	next := st.Clone()
	r.Seq, r.AtMs, r.By = st.LastSeq()+1, time.Now().UnixMilli(), agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	if err := next.Apply(r); err != nil {
		return err
	}
	h.states[id] = next
	return nil
}

func (h *taskHome) view(id string) agentproto.Issue {
	is := h.states[id].View()
	is.Home = taskTestDevice
	return is
}

// newTasksTestApp is the app with two chats and two tasks: T-1 is worked on by
// the first chat, and T-2 by none.
func newTasksTestApp(t *testing.T) (*app, *taskHome, *ui.Tester, locales.Messages) {
	t.Helper()
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	return a, serveTasks(t, a, gw, tt), tt, tx
}

// newPhoneTasksTestApp is the same on a phone.
func newPhoneTasksTestApp(t *testing.T) (*app, *taskHome, *ui.Tester, locales.Messages) {
	t.Helper()
	a, gw, tt, tx := newMobileHomeTestApp(t)
	return a, serveTasks(t, a, gw, tt), tt, tx
}

func serveTasks(t *testing.T, a *app, gw *FakeGateway, tt *ui.Tester) *taskHome {
	t.Helper()
	a.server.Status.HostID = taskTestDevice
	seedPhoneBots(a, gw, testAssistant())
	for i := range a.chatCtrl().State.Index.Sessions {
		a.chatCtrl().State.Index.Sessions[i].MessageCount = 2
	}
	h := &taskHome{a: a, gw: gw, states: map[string]*home.State{}, created: make(chan map[string]any, 1)}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	project := &agentproto.IssueProject{Device: taskTestDevice, ID: "proj-1", Name: "Kong", Repo: "https://github.com/acme/kong"}
	must(h.add("i1", agentproto.IssueRecord{Kind: agentproto.IssueRecordOpen, Open: &agentproto.IssueOpen{
		Number: 1, Title: "The phone app closes after signing in", Project: project, Stage: agentproto.IssueStageBuild, Priority: agentproto.IssuePriorityHigh,
		Description: "It happens now and then.\n\n- [x] Find out why\n- [ ] Try it on a real phone",
	}}))
	must(h.add("i1", agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{
		Resource: agentproto.Resource{Kind: agentproto.ResourceSession, Device: taskTestDevice, ID: "sess-1"}, Relation: agentproto.RelationWorksOn, From: agentproto.LinkFromRequest,
		ResourceSeen: agentproto.ResourceSeen{Title: "Fix the release script", State: agentproto.SeenIdle, Agent: agentproto.EngineCodex},
	}}))
	must(h.add("i2", agentproto.IssueRecord{Kind: agentproto.IssueRecordOpen, Open: &agentproto.IssueOpen{Number: 2, Title: "New screenshots for the website"}}))
	handle := func(method string, fn func(raw json.RawMessage) (any, error)) {
		gw.Handle(method, func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
			if !strings.HasSuffix(method, ".list") && !strings.HasSuffix(method, ".get") {
				h.mu.Lock()
				h.calls = append(h.calls, strings.TrimPrefix(method, "agent.")+" "+string(raw))
				h.mu.Unlock()
			}
			return fn(raw)
		})
	}
	handle("agent.issue.list", func(json.RawMessage) (any, error) {
		var out agentproto.IssueListOutput
		for _, id := range slices.Sorted(func(yield func(string) bool) {
			for id := range h.states {
				if !yield(id) {
					return
				}
			}
		}) {
			out.Issues = append(out.Issues, h.view(id).IssueSummary)
		}
		return out, nil
	})
	handle("agent.issue.get", func(raw json.RawMessage) (any, error) {
		var in agentproto.IssueGetInput
		_ = json.Unmarshal(raw, &in)
		if h.states[in.ID] == nil {
			return nil, errors.New("no such task")
		}
		return agentproto.IssueOutput{Issue: h.view(in.ID)}, nil
	})
	handle("agent.issue.change", func(raw json.RawMessage) (any, error) {
		var in agentproto.IssueChangeInput
		_ = json.Unmarshal(raw, &in)
		for _, r := range in.Records {
			if err := h.add(in.ID, r); err != nil {
				return nil, err
			}
		}
		return agentproto.IssueOutput{Issue: h.view(in.ID)}, nil
	})
	handle("agent.issue.create", func(raw json.RawMessage) (any, error) {
		var in agentproto.IssueCreateInput
		_ = json.Unmarshal(raw, &in)
		id := fmt.Sprintf("i%d", len(h.states)+1)
		in.Open.Number = int64(len(h.states) + 1)
		if err := h.add(id, agentproto.IssueRecord{Kind: agentproto.IssueRecordOpen, Open: &in.Open}); err != nil {
			return nil, err
		}
		return agentproto.IssueOutput{Issue: h.view(id)}, nil
	})
	// bind has the chat work on a task, as its index says after that.
	bind := func(ref *agentproto.IssueRef) agentproto.IssueBindOutput {
		snap := a.chatCtrl().State.Index
		snap.Sessions = slices.Clone(snap.Sessions)
		snap.Revision++
		var out agentproto.IssueBindOutput
		for i := range snap.Sessions {
			if snap.Sessions[i].ID == "sess-1" {
				if snap.Sessions[i].Issue = nil; ref != nil {
					snap.Sessions[i].Issue = &agentproto.IssueBinding{IssueRef: *ref, SinceMs: time.Now().UnixMilli()}
				}
				out.Session = snap.Sessions[i]
			}
		}
		a.gwMgr().RecordLocalAgentIndex(snap)
		return out
	}
	handle("agent.issue.bind", func(raw json.RawMessage) (any, error) {
		var in agentproto.IssueBindInput
		_ = json.Unmarshal(raw, &in)
		return bind(&in.Issue), nil
	})
	handle("agent.issue.analyze", func(json.RawMessage) (any, error) {
		return agentproto.IssueAnalysis{
			SessionID: "sess-1", Turns: []agentproto.IssueTurnMark{{AtMs: 1, Text: "What needs me today?"}},
			Stretches: []agentproto.IssueStretch{{From: 1, To: 1, Name: "Repair of the sign-in", Issue: h.view("i1").Ref(), Relation: agentproto.RelationWorksOn, Sure: true, Why: "It is about signing in."}},
		}, nil
	})
	handle("agent.issue.accept", func(json.RawMessage) (any, error) {
		return agentproto.IssueAcceptOutput{Undo: agentproto.IssueUndo{SessionID: "sess-1"}}, nil
	})
	gw.Handle("agent.session.create", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in map[string]any
		_ = json.Unmarshal(raw, &in)
		h.created <- in
		// The chat has begun, as its server's index and its task say after that.
		title, _ := in["title"].(string)
		sess := agentproto.Session{ID: "sess-new", ProjectID: "proj-1", Title: title, Status: "running", MessageCount: 1, UpdatedAt: time.Now().UnixMilli()}
		if ref, _ := in["issue"].(map[string]any); ref != nil {
			id, _ := ref["id"].(string)
			sess.Issue = &agentproto.IssueBinding{IssueRef: h.view(id).Ref()}
			if err := h.add(id, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{
				Resource: agentproto.Resource{Kind: agentproto.ResourceSession, Device: taskTestDevice, ID: sess.ID}, Relation: agentproto.RelationWorksOn, From: agentproto.LinkFromRequest,
				ResourceSeen: agentproto.ResourceSeen{Title: title, State: agentproto.SeenRunning, Agent: agentproto.EngineCodex},
			}}); err != nil {
				return nil, err
			}
		}
		snap := a.chatCtrl().State.Index
		snap.Sessions = append(slices.Clone(snap.Sessions), sess)
		snap.Revision++
		return map[string]any{"session": sess, "index": snap, "turn_started": true, "turn_id": "turn-new"}, nil
	})
	settleTasks(tt)
	return h
}

func settleTasks(tt *ui.Tester) {
	for range 6 {
		tt.Frame()
	}
}

func waitTasks(t *testing.T, tt *ui.Tester, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no %s: %v", what, tt.Texts())
		}
		tt.Frame()
	}
	settleTasks(tt)
}

func shotTasks(tt *ui.Tester, name string) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	tt.SetScale(2)
	settleTasks(tt)
	if f, err := os.Create(filepath.Join(dir, name+".png")); err == nil {
		_ = png.Encode(f, tt.Image())
		_ = f.Close()
	}
	tt.SetScale(1)
	settleTasks(tt)
}

// TestTasksSide turns to the tasks, opens one, reads its chat beside it, and
// goes back the way it came.
func TestTasksSide(t *testing.T) {
	a, _, tt, tx := newTasksTestApp(t)
	a.chatCtrl().BindWorkspaceSession("sess-1", "")
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleTab, tx.IssuesTitle())
	settleTasks(tt)
	for _, want := range []string{"The phone app closes after signing in", "New screenshots for the website"} {
		if !tt.HasText(want) {
			t.Fatalf("%q does not show; texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText("Fix the release script") {
		t.Fatal("the list of chats still shows beside the tasks")
	}
	shotTasks(tt, "root-tasks-list")
	press := func(text string) {
		t.Helper()
		box, ok := tt.Find(text)
		if !ok {
			t.Fatalf("no %q to press; texts=%v", text, tt.Texts())
		}
		tt.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2})
		settleTasks(tt)
	}
	press("The phone app closes after signing in")
	if a.issuesUI().Shown() != "i1" || !tt.HasText("It happens now and then.") {
		t.Fatalf("the task does not show; texts=%v", tt.Texts())
	}
	shotTasks(tt, "root-task-page")
	press("Fix the release script")
	if got := a.wsCtrl().ChatBesideTasks(); got != "sess-1" || !a.wsCtrl().EnsureLayout().InTasks() {
		t.Fatalf("beside the task: %q", got)
	}
	shotTasks(tt, "root-task-with-chat")

	where := func() string {
		wl := a.wsCtrl().EnsureLayout()
		if wl.InTasks() {
			return "tasks " + a.issuesUI().Shown()
		}
		return "chat " + phoneFocusedChatSession(a)
	}
	for _, want := range []string{"tasks ", "chat sess-1"} {
		if !a.chatCtrl().NavigateHistory(-1) {
			t.Fatal("there is no way back")
		}
		settleTasks(tt)
		if got := where(); got != want {
			t.Fatalf("back at %q, want %q", got, want)
		}
	}
	swipe := func(dx float32) {
		t.Helper()
		for _, step := range []struct {
			dx    float32
			phase ui.ScrollPhase
		}{{0, ui.ScrollBegan}, {dx, ui.ScrollMoved}, {dx, ui.ScrollMoved}, {0, ui.ScrollEnded}} {
			tt.SendScroll(ui.Point{X: 700, Y: 360}, ui.ScrollEvent{DX: step.dx, Precise: true, Phase: step.phase, Traditional: true})
		}
		settleTasks(tt)
	}
	for _, want := range []string{"tasks ", "tasks i1"} {
		if swipe(-50); where() != want {
			t.Fatalf("a swipe forward goes to %q, want %q", where(), want)
		}
	}
	if swipe(50); where() != "tasks " {
		t.Fatalf("a swipe back goes to %q", where())
	}
	a.chatCtrl().NavigateHistory(1)
	settleTasks(tt)

	// The next start opens on the tasks.
	if got := a.prefs.Interface.StartSide; got != kit.WindowKindTasks {
		t.Fatalf("remembered side = %q", got)
	}
}

// TestTheWorkOfABotOnATask: a chat that a Bot started is in no list of chats,
// but the task it works on shows and opens it.
func TestTheWorkOfABotOnATask(t *testing.T) {
	a, _, tt, _ := newTasksTestApp(t)
	for i := range a.chatCtrl().State.Index.Sessions {
		if sess := &a.chatCtrl().State.Index.Sessions[i]; sess.ID == "sess-1" {
			sess.BotID = "bot-1"
		}
	}
	a.showTasks("i1")
	settleTasks(tt)
	box, ok := tt.Find("Fix the release script")
	if !ok {
		t.Fatalf("the task does not show the chat; texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2})
	settleTasks(tt)
	if got := a.wsCtrl().ChatBesideTasks(); got != "sess-1" || !a.wsCtrl().EnsureLayout().InTasks() {
		t.Fatalf("beside the task: %q", got)
	}
	shotTasks(tt, "root-task-with-bot-work")
}

// TestStartChatFromATask opens a new chat beside the task. The task goes along
// with its first message, and what was written for the project stays.
func TestStartChatFromATask(t *testing.T) {
	a, h, tt, _ := newTasksTestApp(t)
	a.showTasks("i1")
	settleTasks(tt)
	e, _ := a.issues().Get("i1")
	(&issuesUIHost{a: a}).StartChat(e, "")
	settleTasks(tt)
	block := a.wsCtrl().DraftBesideTasks()
	if block == "" || !a.wsCtrl().EnsureLayout().InTasks() {
		t.Fatal("no new chat beside the task")
	}
	pv := a.chatCtrl().State.Panes[block]
	if pv == nil || pv.Issue == nil || pv.Issue.ID != "i1" || pv.TargetProjectID != "proj-1" {
		t.Fatalf("the new chat is for %+v", pv)
	}
	shotTasks(tt, "root-task-new-chat")
	a.chatCtrl().AgentSubmitOrSteer(block, "Find out why it closes")
	if got, _ := h.createdFor(t)["issue"].(map[string]any); got["id"] != "i1" || got["device"] != taskTestDevice {
		t.Fatalf("the chat was started for %v", got)
	}
}

// TestWorkANewTaskOut: one press makes the task, shows it, opens a chat for it
// beside it, and sends what the user wrote.
func TestWorkANewTaskOut(t *testing.T) {
	a, h, tt, tx := newTasksTestApp(t)
	a.showTasks("")
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.IssuesNew())
	settleTasks(tt)
	tt.Type("Remember me on the sign-in page")
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.IssueProject())
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, "Kong")
	settleTasks(tt)
	shotTasks(tt, "root-task-talk-dialog")
	clickNamed(t, tt, ui.RoleButton, tx.IssueTalk())
	h.wait(t, "issue.create")
	settleTasks(tt)
	created := h.createdFor(t)
	if got, _ := created["issue"].(map[string]any); got["id"] != "i3" || got["device"] != taskTestDevice {
		t.Fatalf("the chat was started for %v", got)
	}
	raw, _ := json.Marshal(created)
	if !strings.Contains(string(raw), "Remember me on the sign-in page") || !strings.Contains(string(raw), tx.IssueTalkFirst()[:40]) {
		t.Fatalf("the chat was started with %s", raw)
	}
	waitTasks(t, tt, "chat beside the task", func() bool { return a.wsCtrl().ChatBesideTasks() == "sess-new" })
	if a.issuesUI().Shown() != "i3" || !a.wsCtrl().EnsureLayout().InTasks() {
		t.Fatalf("the task does not show beside the chat; shown = %q", a.issuesUI().Shown())
	}
	if !tt.HasText(tx.IssueTalkFirst()[:20]) && !strings.Contains(strings.Join(tt.Texts(), "\n"), tx.IssueTalkFirst()[:40]) {
		t.Fatalf("the chat does not show what was sent; texts=%v", tt.Texts())
	}
	// The task's home says that the chat works on it now.
	raw, _ = json.Marshal(h.view("i3").IssueSummary)
	a.issues().HandleServerEvent(localServerID, raw)
	waitTasks(t, tt, "chat on the task", func() bool {
		e, _ := a.issues().Get("i3")
		return len(e.Links) == 1 && e.Links[0].ID == "sess-new"
	})
	shotTasks(tt, "root-task-talk")
}

// TestTaskInTheMessageBox: an @ in the message box finds a task by a word of its
// title and writes its name.
func TestTaskInTheMessageBox(t *testing.T) {
	a, _, tt, _ := newTasksTestApp(t)
	a.chatCtrl().BindWorkspaceSession("sess-1", "")
	settleTasks(tt)
	pane := a.chatCtrl().State.Panes[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	box := pane.ComposerPlace()
	tt.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/3})
	settleTasks(tt)
	tt.Type("Go on with @phone")
	settleTasks(tt)
	if !tt.HasText("The phone app closes after signing in") {
		t.Fatalf("the task is not offered; draft %q, texts=%v", pane.Draft, tt.Texts())
	}
	shotTasks(tt, "root-task-mention")
	tt.Key(0, ui.KeyEnter)
	settleTasks(tt)
	name := agentproto.TaskName(1, (&issuesUIHost{a: a}).DeviceLabel(taskTestDevice))
	if want := "Go on with " + name + " "; name == "" || pane.Draft != want {
		t.Fatalf("draft = %q, want %q", pane.Draft, want)
	}
}

// TestHashInTheMessageBox: a # lists the open tasks at once, a word after it
// narrows them, and a #123 that is no task is sent as it was typed.
func TestHashInTheMessageBox(t *testing.T) {
	a, _, tt, tx := newTasksTestApp(t)
	a.chatCtrl().BindWorkspaceSession("sess-1", "")
	settleTasks(tt)
	pane := a.chatCtrl().State.Panes[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	box := pane.ComposerPlace()
	tt.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/3})
	settleTasks(tt)
	shotTasks(tt, "root-task-hash-placeholder")
	tt.Type("Go on with #")
	settleTasks(tt)
	if !tt.HasText(tx.IssuesTitle()) || !tt.HasText("The phone app closes after signing in") {
		t.Fatalf("a # lists no tasks; draft %q, texts=%v", pane.Draft, tt.Texts())
	}
	shotTasks(tt, "root-task-hash")
	tt.Type("9999")
	settleTasks(tt)
	if pane.TriggerUI.ComposerTriggerKind != "" {
		t.Fatal("a number that no task has keeps the list open, and Return from sending")
	}
	for range "9999" {
		tt.Key(0, ui.KeyBackspace)
	}
	tt.Type("phone")
	settleTasks(tt)
	tt.Key(0, ui.KeyEnter)
	settleTasks(tt)
	name := agentproto.TaskName(1, (&issuesUIHost{a: a}).DeviceLabel(taskTestDevice))
	if want := "Go on with " + name + " "; name == "" || pane.Draft != want {
		t.Fatalf("draft = %q, want %q", pane.Draft, want)
	}
	// The name is a card, which one Backspace takes away.
	if len(pane.ComposerCards()) != 1 {
		t.Fatalf("the task has %d cards in the message box", len(pane.ComposerCards()))
	}
	shotTasks(tt, "root-task-card")
	tt.Key(0, ui.KeyBackspace)
	tt.Key(0, ui.KeyBackspace)
	settleTasks(tt)
	if pane.Draft != "Go on with " || len(pane.ComposerCards()) != 0 {
		t.Fatalf("after Backspace: %q with %d cards", pane.Draft, len(pane.ComposerCards()))
	}
}

// TestPhoneNamesATaskFromThePlus: on a phone the + of the message box offers a
// task next to a file, a skill, and a command, and a finger picks one.
func TestPhoneNamesATaskFromThePlus(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	serveTasks(t, a, gw, tt)
	settleTasks(tt)
	showAllPhoneSessions(a)
	settleTasks(tt)
	press := func(text string) {
		t.Helper()
		at, ok := tt.Find(text)
		if !ok {
			t.Fatalf("no %q to press; texts=%v", text, tt.Texts())
		}
		tt.ClickAt(ui.Point{X: at.X + at.W/2, Y: at.Y + at.H/2})
		settleTasks(tt)
	}
	press("Fix the release script")
	waitTasks(t, tt, "the chat", func() bool { return !a.wsCtrl().NavA.PhoneOnSessionList })
	pane := a.chatCtrl().State.Panes[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	card := pane.ComposerPlace()
	tt.ClickAt(ui.Point{X: card.X + card.W/2, Y: card.Y + card.H/3})
	settleTasks(tt)
	shotTasks(tt, "phone-task-placeholder")
	clickNamed(t, tt, ui.RoleButton, tx.AgentComposerActionsLabel())
	waitTasks(t, tt, "the sheet of the +", func() bool { return tt.HasText(tx.AgentComposerMentionTask()) })
	shotTasks(tt, "phone-task-plus")
	press(tx.AgentComposerMentionTask())
	waitTasks(t, tt, "the tasks", func() bool { return tt.HasText("The phone app closes after signing in") })
	shotTasks(tt, "phone-task-hash")
	press("The phone app closes after signing in")
	name := agentproto.TaskName(1, (&issuesUIHost{a: a}).DeviceLabel(taskTestDevice))
	if want := name + " "; name == "" || pane.Draft != want {
		t.Fatalf("draft = %q, want %q", pane.Draft, want)
	}
}

// TestTaskBesideAChat shows a task as a tab next to the chat that works on it.
func TestTaskBesideAChat(t *testing.T) {
	a, _, tt, _ := newTasksTestApp(t)
	a.chatCtrl().BindWorkspaceSession("sess-1", "")
	settleTasks(tt)
	(&issuesUIHost{a: a}).OpenBeside("sess-1", "i1")
	settleTasks(tt)
	if a.wsCtrl().EnsureLayout().InTasks() || !tt.HasText("It happens now and then.") {
		t.Fatalf("the task does not show beside the chat; texts=%v", tt.Texts())
	}
	shotTasks(tt, "root-task-beside-chat")
}

// TestChatNamesItsTask links a chat to a task from its header, and opens the
// task from there.
func TestChatNamesItsTask(t *testing.T) {
	a, h, tt, tx := newTasksTestApp(t)
	a.chatCtrl().BindWorkspaceSession("sess-1", "")
	settleTasks(tt)
	shotTasks(tt, "root-chat-no-task")
	clickNamed(t, tt, ui.RolePopUpButton, tx.IssueNone())
	settleTasks(tt)
	shotTasks(tt, "root-chat-pick-task")
	tt.Type("screenshots")
	settleTasks(tt)
	tt.Key(0, ui.KeyEnter)
	settleTasks(tt)
	h.wait(t, `issue.bind {"session_id":"sess-1","issue":{"device":"`+taskTestDevice+`","id":"i2"`)
	settleTasks(tt)
	name := agentproto.TaskName(2, (&issuesUIHost{a: a}).DeviceLabel(taskTestDevice))
	shotTasks(tt, "root-chat-task")
	clickNamed(t, tt, ui.RoleButton, name)
	settleTasks(tt)
	if a.wsCtrl().EnsureLayout().InTasks() || !tt.HasText(tx.IssueProperties()) && !tt.HasText(tx.IssueTimeline()) {
		t.Fatalf("the task does not open beside the chat; texts=%v", tt.Texts())
	}
	shotTasks(tt, "root-chat-task-open")
}

// TestLinkAutomaticallyBesideAChat asks for a proposal in the picker of a chat
// and accepts it in the tab beside the chat.
func TestLinkAutomaticallyBesideAChat(t *testing.T) {
	a, h, tt, tx := newTasksTestApp(t)
	a.chatCtrl().BindWorkspaceSession("sess-1", "")
	settleTasks(tt)
	clickNamed(t, tt, ui.RolePopUpButton, tx.IssueNone())
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.IssueLinkAutomatically())
	h.wait(t, `issue.analyze {"session_id":"sess-1"}`)
	settleTasks(tt)
	if !tt.HasText(tx.IssueAutoHead()) || !tt.HasText("Repair of the sign-in") {
		t.Fatalf("no proposal shows; texts=%v", tt.Texts())
	}
	shotTasks(tt, "root-link-automatically")
	clickNamed(t, tt, ui.RoleButton, tx.IssueAutoAccept())
	h.wait(t, `issue.accept {"session_id":"sess-1"`)
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.IssueDialogClose())
	settleTasks(tt)
	if tt.HasText(tx.IssueAutoDone()) || tt.HasText(tx.IssueAutoText()) {
		t.Fatalf("the tab is still there; texts=%v", tt.Texts())
	}
}

// TestDraftKeepsItsTextWithATask picks a task for a new chat that has text
// already. The text is still the project's draft until it is sent.
func TestDraftKeepsItsTextWithATask(t *testing.T) {
	a, h, tt, tx := newTasksTestApp(t)
	a.chatCtrl().AgentCreateSession("proj-1", "")
	settleTasks(tt)
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Draft = "Take new pictures"
	settleTasks(tt)
	clickNamed(t, tt, ui.RolePopUpButton, tx.IssueNone())
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, "The phone app closes after signing in")
	settleTasks(tt)
	if pv.Issue == nil || pv.Issue.ID != "i1" || pv.Draft != "Take new pictures" {
		t.Fatalf("the new chat is for %+v with %q", pv.Issue, pv.Draft)
	}
	shotTasks(tt, "root-draft-task")
	a.chatCtrl().AgentSubmitOrSteer(blk.ID, pv.Draft)
	if got, _ := h.createdFor(t)["issue"].(map[string]any); got["id"] != "i1" {
		t.Fatalf("the chat was started for %v", got)
	}
}

// TestPhoneTasks goes from the Tasks tab to a task, to one of its chats, and
// back the same way, and writes a new task down.
func TestPhoneTasks(t *testing.T) {
	a, h, tt, tx := newPhoneTasksTestApp(t)
	ws := a.wsCtrl()
	tt.Frame()
	clickNamed(t, tt, ui.RoleTab, tx.IssuesTitle())
	settleTasks(tt)
	press := func(text string) {
		t.Helper()
		box, ok := tt.Find(text)
		if !ok {
			t.Fatalf("no %q to press; texts=%v", text, tt.Texts())
		}
		tt.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2})
		settleTasks(tt)
	}
	back := func() {
		t.Helper()
		clickNamed(t, tt, ui.RoleButton, tx.NavBack())
		settleTasks(tt)
	}
	if !tt.HasText("The phone app closes after signing in") || !tt.HasText("New screenshots for the website") {
		t.Fatalf("the tasks do not show; texts=%v", tt.Texts())
	}
	shotTasks(tt, "phone-root-list")
	press("The phone app closes after signing in")
	if ws.NavA.PhoneOnSessionList || !ws.EnsureLayout().InTasks() || !tt.HasText("It happens now and then.") {
		t.Fatalf("the task does not show; texts=%v", tt.Texts())
	}
	shotTasks(tt, "phone-root-task")
	press("Fix the release script")
	if got := ws.ChatBesideTasks(); got != "sess-1" || tt.HasText("It happens now and then.") {
		t.Fatalf("chat = %q, texts=%v", got, tt.Texts())
	}
	shotTasks(tt, "phone-root-chat")
	back()
	if !tt.HasText("It happens now and then.") {
		t.Fatalf("back from the chat; texts=%v", tt.Texts())
	}
	back()
	if !ws.NavA.PhoneOnSessionList || ws.PhoneShell.Tab != kit.PhoneTabTasks || !tt.HasText("New screenshots for the website") {
		t.Fatalf("back from the task; texts=%v", tt.Texts())
	}

	clickNamed(t, tt, ui.RoleButton, tx.IssuesNew())
	settleTasks(tt)
	shotTasks(tt, "phone-root-new")
	if !tt.HasText(tx.IssueHome()) {
		t.Fatalf("a new task should say which computer keeps it; texts=%v", tt.Texts())
	}
	tt.Type("Export a chat")
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.IssueCreateShort())
	h.wait(t, "issue.create")
	settleTasks(tt)
	if !tt.HasText("Export a chat") || !ws.NavA.PhoneOnSessionList {
		t.Fatalf("the new task does not show in the list; texts=%v", tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, tx.IssuesOpenOne())
	settleTasks(tt)
	if a.issuesUI().Shown() != "i3" || ws.NavA.PhoneOnSessionList {
		t.Fatalf("the new task should open; shown = %q", a.issuesUI().Shown())
	}
	clickNamed(t, tt, ui.RoleButton, tx.IssuesMore())
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.IssueDelete())
	h.wait(t, "issue.change")
	settleTasks(tt)
	if !ws.NavA.PhoneOnSessionList || !tt.HasText(tx.IssuesUndo()) {
		t.Fatalf("deleting a task goes back to the list and offers Undo; texts=%v", tt.Texts())
	}

	// A task that goes away for good leaves no empty screen behind.
	press("New screenshots for the website")
	if ws.NavA.PhoneOnSessionList || a.issuesUI().Shown() != "i2" {
		t.Fatalf("the task does not open; texts=%v", tt.Texts())
	}
	delete(h.states, "i2")
	a.issues().ForgetServers()
	settleTasks(tt)
	if !ws.NavA.PhoneOnSessionList || !tt.HasText("The phone app closes after signing in") {
		t.Fatalf("the list does not come back; texts=%v", tt.Texts())
	}
}

// TestPhoneWorksANewTaskOut: on a phone the chat of a new task opens over it, and
// the arrow leads back to the task.
func TestPhoneWorksANewTaskOut(t *testing.T) {
	a, h, tt, tx := newPhoneTasksTestApp(t)
	ws := a.wsCtrl()
	tt.Frame()
	clickNamed(t, tt, ui.RoleTab, tx.IssuesTitle())
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.IssuesNew())
	settleTasks(tt)
	tt.Type("Remember me on the sign-in page")
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.IssueProject())
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, "Kong")
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.IssueTalk())
	h.wait(t, "issue.create")
	settleTasks(tt)
	if got, _ := h.createdFor(t)["issue"].(map[string]any); got["id"] != "i3" {
		t.Fatalf("the chat was started for %v", got)
	}
	waitTasks(t, tt, "chat of the task", func() bool { return ws.ChatBesideTasks() == "sess-new" })
	shotTasks(tt, "phone-root-talk")
	if ws.NavA.PhoneOnSessionList || !strings.Contains(strings.Join(tt.Texts(), "\n"), tx.IssueTalkFirst()[:20]) {
		t.Fatalf("the chat does not show; texts=%v", tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, tx.NavBack())
	settleTasks(tt)
	shotTasks(tt, "phone-root-talk-back")
	if a.issuesUI().Shown() != "i3" || ws.NavA.PhoneOnSessionList || !tt.HasText(tx.IssueMadeByYou()) {
		t.Fatalf("back from the chat; shown = %q, texts=%v", a.issuesUI().Shown(), tt.Texts())
	}
}

// TestPhoneStartsAChatFromTheMenuOfATask: the dots of a task on the phone open a
// new chat for it over the task, and the arrow leads back.
func TestPhoneStartsAChatFromTheMenuOfATask(t *testing.T) {
	a, h, tt, tx := newPhoneTasksTestApp(t)
	ws := a.wsCtrl()
	tt.Frame()
	clickNamed(t, tt, ui.RoleTab, tx.IssuesTitle())
	settleTasks(tt)
	a.showTasks("i1")
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.IssuesMore())
	settleTasks(tt)
	shotTasks(tt, "phone-root-task-menu")
	clickNamed(t, tt, ui.RoleButton, tx.IssueStartChat())
	settleTasks(tt)
	shotTasks(tt, "phone-root-task-new-chat")
	block := ws.DraftBesideTasks()
	pv := a.chatCtrl().State.Panes[block]
	if block == "" || pv == nil || pv.Issue == nil || pv.Issue.ID != "i1" || pv.TargetProjectID != "proj-1" {
		t.Fatalf("the new chat is for %+v in %q; texts=%v", pv, block, tt.Texts())
	}
	if tt.HasText("It happens now and then.") {
		t.Fatalf("the task still lies over the new chat; texts=%v", tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, tx.NavBack())
	settleTasks(tt)
	if a.issuesUI().Shown() != "i1" || ws.NavA.PhoneOnSessionList || !tt.HasText("It happens now and then.") {
		t.Fatalf("back from the new chat; shown = %q, texts=%v", a.issuesUI().Shown(), tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, tx.IssuesMore())
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.IssueStartChat())
	settleTasks(tt)
	a.chatCtrl().AgentSubmitOrSteer(ws.DraftBesideTasks(), "Find out why it closes")
	if got, _ := h.createdFor(t)["issue"].(map[string]any); got["id"] != "i1" || got["device"] != taskTestDevice {
		t.Fatalf("the chat was started for %v", got)
	}
}

// TestPhoneChatNamesItsTask goes from a chat's details to its task and back.
func TestPhoneChatNamesItsTask(t *testing.T) {
	a, _, tt, tx := newPhoneTasksTestApp(t)
	ws := a.wsCtrl()
	a.chatCtrl().BindActivePaneToSession("sess-1")
	settleTasks(tt)
	if ws.NavA.PhoneOnSessionList {
		t.Fatal("the chat does not show")
	}
	clickNamed(t, tt, ui.RoleButton, "Fix the release script")
	settleTasks(tt)
	shotTasks(tt, "phone-root-details")
	clickNamed(t, tt, ui.RoleButton, "The phone app closes after signing in")
	settleTasks(tt)
	shotTasks(tt, "phone-root-chat-task")
	if !tt.HasText("It happens now and then.") {
		t.Fatalf("the task does not show; texts=%v", tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, tx.NavBack())
	settleTasks(tt)
	if tt.HasText("It happens now and then.") || !tt.HasText("What needs me today?") {
		t.Fatalf("back from the task; texts=%v", tt.Texts())
	}
}

// TestTabletTasks shows the tasks on an iPad: with the column of sides where the
// window is wide, and behind the sidebar button where it is tall.
func TestTabletTasks(t *testing.T) {
	a, _, tt, tx := newPhoneTasksTestApp(t)
	ws := a.wsCtrl()
	at := func(w, h float32) {
		tt.Resize(w, h)
		tt.SetInsets(24, 0, 20, 0)
		settleTasks(tt)
	}
	at(1194, 834)
	a.showTasks("")
	settleTasks(tt)
	if !ws.EnsureLayout().InTasks() || !tt.HasText("New screenshots for the website") {
		t.Fatalf("the tasks do not show; texts=%v", tt.Texts())
	}
	shotTasks(tt, "ipad-wide-list")
	a.showTasks("i1")
	settleTasks(tt)
	shotTasks(tt, "ipad-wide-task")
	(&issuesUIHost{a: a}).OpenChat("sess-1")
	settleTasks(tt)
	shotTasks(tt, "ipad-wide-chat")
	at(834, 1194)
	shotTasks(tt, "ipad-tall-chat")
	ws.PopToPrimaryPane()
	settleTasks(tt)
	shotTasks(tt, "ipad-tall-task")
	clickNamed(t, tt, ui.RoleButton, tx.WorkspaceToggleChangesTooltip())
	if !ws.IsSlideOverInspectorOpen(ws.EnsureLayout().ActiveWindow()) {
		t.Fatal("the button does not bring the chat back")
	}
	clickNamed(t, tt, ui.RoleButton, tx.WorkspaceToggleChangesTooltip())
	shotTasks(tt, "ipad-tall-folded")
	a.showTasks("")
	settleTasks(tt)
	shotTasks(tt, "ipad-tall-list")
	ws.NavA.CompactSidebarOpen = true
	settleTasks(tt)
	shotTasks(tt, "ipad-tall-column")
	if _, ok := tt.AccessByRole(ui.RoleTab, tx.MobileTabSessions()); !ok {
		t.Fatalf("the column does not open; texts=%v", tt.Texts())
	}
}

// TestNarrowTasks shows the tasks in a narrow window of a computer, where the
// column of sides opens from the sidebar button.
func TestNarrowTasks(t *testing.T) {
	a, _, tt, tx := newTasksTestApp(t)
	tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
	for _, w := range []float32{740, 540, 400} {
		tt.Resize(w, 760)
		settleTasks(tt)
		a.showTasks("")
		settleTasks(tt)
		if !tt.HasText("New screenshots for the website") {
			t.Fatalf("%.0f: the tasks do not show; texts=%v", w, tt.Texts())
		}
		shotTasks(tt, fmt.Sprintf("narrow-%.0f-list", w))
		a.showTasks("i1")
		settleTasks(tt)
		shotTasks(tt, fmt.Sprintf("narrow-%.0f-task", w))
		(&issuesUIHost{a: a}).OpenChat("sess-1")
		settleTasks(tt)
		if !tt.HasText("Two PRs are ready for review. Nothing else needs you.") {
			t.Fatalf("%.0f: the chat does not show; texts=%v", w, tt.Texts())
		}
		shotTasks(tt, fmt.Sprintf("narrow-%.0f-chat", w))
		back := tx.WorkspaceToggleChangesTooltip()
		if a.wsCtrl().UsesPhoneSessionRoot() {
			back = tx.NavBack() // the chat is a page of its own
		}
		clickNamed(t, tt, ui.RoleButton, back)
		settleTasks(tt)
		if tt.HasText("Two PRs are ready for review. Nothing else needs you.") {
			t.Fatalf("%.0f: the chat does not go away", w)
		}
	}
}

// TestPhoneLinkAutomatically has Kong look through a chat from its details on a
// phone, and goes back to the chat.
func TestPhoneLinkAutomatically(t *testing.T) {
	a, h, tt, tx := newPhoneTasksTestApp(t)
	a.chatCtrl().BindActivePaneToSession("sess-1")
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, "Fix the release script")
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.IssueTakeUp())
	settleTasks(tt)
	shotTasks(tt, "phone-root-pick")
	clickNamed(t, tt, ui.RoleButton, tx.IssueLinkAutomatically())
	h.wait(t, `issue.analyze {"session_id":"sess-1"}`)
	settleTasks(tt)
	if !tt.HasText("Repair of the sign-in") {
		t.Fatalf("no proposal shows; texts=%v", tt.Texts())
	}
	shotTasks(tt, "phone-root-automatic")
	clickNamed(t, tt, ui.RoleButton, tx.IssueAutoAccept())
	h.wait(t, `issue.accept {"session_id":"sess-1"`)
	settleTasks(tt)
	shotTasks(tt, "phone-root-automatic-done")
	clickNamed(t, tt, ui.RoleButton, tx.IssueDialogClose())
	settleTasks(tt)
	if tt.HasText(tx.IssueAutoDone()) || !tt.HasText("What needs me today?") {
		t.Fatalf("the chat does not come back; texts=%v", tt.Texts())
	}
}

// TestAHiveShowsTheTaskOfItsChat: the task stands next to the title of a hive,
// as it does in the chat the hive lives in, and in the hive's details apart from
// the hive's own list.
func TestAHiveShowsTheTaskOfItsChat(t *testing.T) {
	a, _, tt, tx := newTasksTestApp(t)
	ref := agentproto.IssueRef{Device: taskTestDevice, ID: "i1", Number: 1, Title: "The phone app closes after signing in"}
	index := &a.chatCtrl().State.Index
	for i := range index.Sessions {
		if s := &index.Sessions[i]; s.ID == "sess-1" {
			s.Schedulers.Room = &agentproto.RoomBinding{RoomID: "room-1", MemberID: agentproto.RoomHomeMember}
			s.Issue = &agentproto.IssueBinding{IssueRef: ref}
		}
	}
	members := []agentproto.RoomMember{{ID: "m1", Name: "Jade", SessionID: "sess-1", Agent: "codex"}, {ID: "m2", Name: "Lyra", SessionID: "sess-2", Agent: "codex"}}
	raw, _ := json.Marshal(agentproto.Room{
		ID: "room-1", ProjectID: "proj-1", Title: "Fix the sign-in", Goal: "Fix the sign-in", Mode: agentproto.RoomModeSplit, State: agentproto.RoomStateWorking,
		Members: members, Lead: "m1", Home: "sess-1", Tasks: []agentproto.RoomTask{{ID: "t1", Title: "Find the cause", State: agentproto.RoomTaskDoing, Holder: "m2"}},
		LastSeq: 1, ChangedMs: time.Now().UnixMilli(),
	})
	if !a.rooms().HandleServerEvent(localServerID, raw) {
		t.Fatal("the hive was not taken")
	}
	e, _ := a.rooms().Room("room-1")
	e.Records = []agentproto.RoomRecord{{Seq: 1, Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordOpen, Open: &agentproto.RoomOpen{Goal: "Fix the sign-in", Title: "Fix the sign-in"}}}
	e.ReadSeq = 1
	a.chatCtrl().BindWorkspaceSession("sess-1", "")
	a.openRoom(e.Key)
	settleTasks(tt)
	name := agentproto.TaskName(1, (&issuesUIHost{a: a}).DeviceLabel(taskTestDevice))
	clickNamed(t, tt, ui.RoleButton, tx.RoomDetails())
	settleTasks(tt)
	if !tt.HasText(tx.IssueOfHive()) || !tt.HasText(ref.Title) {
		t.Fatalf("the hive's details do not show its task; texts=%v", tt.Texts())
	}
	shotTasks(tt, "root-hive-task")
	clickNamed(t, tt, ui.RoleButton, name)
	settleTasks(tt)
	if !tt.HasText("It happens now and then.") {
		t.Fatalf("the task does not open beside its hive; texts=%v", tt.Texts())
	}
	shotTasks(tt, "root-hive-task-beside")
}

// TestAScheduleWorksOnATask shows the task of a schedule in the list of
// schedules, and picks one in the editor.
func TestAScheduleWorksOnATask(t *testing.T) {
	a, h, tt, tx := newTasksTestApp(t)
	at := time.Now()
	ref := h.view("i1").Ref()
	daily := agentproto.ScheduledTask{
		ID: "daily", Title: "Try the build", Prompt: "Build main and try it.", Enabled: true, ProjectID: "proj-1", Engine: agentproto.EngineCodex,
		Schedule:  agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "09:00"},
		NextRunAt: agentproto.FormatScheduledISO(at.Add(3 * time.Hour)), LastRunAt: agentproto.FormatScheduledISO(at.Add(-time.Hour)),
		LastRunStatus: agentproto.ScheduledRunStatusSkipped, LastRunError: "The task T-1 · dev-remote is closed, so this did not run.", Issue: &agentproto.ScheduledIssue{Ref: &ref},
	}
	saved := make(chan agentproto.ScheduledTaskUpsertInput, 4)
	h.gw.Handle("agent.scheduled_tasks.list", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.ScheduledTaskListResult{Tasks: []agentproto.ScheduledTask{daily}}, nil
	})
	h.gw.Handle("agent.scheduled_tasks.upsert", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in agentproto.ScheduledTaskUpsertInput
		_ = json.Unmarshal(raw, &in)
		saved <- in
		return daily, nil
	})
	settings := a.settingsCtrl()
	clickNamed(t, tt, ui.RoleTab, tx.SidesSchedules())
	waitTasks(t, tt, "the schedule in the list", func() bool { return tt.HasText("Try the build") && tt.HasText(tx.SchedTaskRunStatusSkipped()) })
	shotTasks(tt, "root-schedules")

	edit := func() {
		t.Helper()
		clickNamed(t, tt, ui.RoleListItem, daily.Title)
		settleTasks(tt)
	}
	pick := func(find, name string) agentproto.ScheduledTaskUpsertInput {
		t.Helper()
		field := ""
		for _, n := range tt.AccessAll() {
			if n.Role == ui.RolePopUpButton && strings.HasPrefix(n.Name, tx.SchedTaskFieldIssue()+": ") {
				field = n.Name
			}
		}
		clickNamed(t, tt, ui.RolePopUpButton, field)
		settleTasks(tt)
		shotTasks(tt, "root-schedule-pick")
		tt.Type(find)
		settleTasks(tt)
		if err := tt.Click(name); err != nil {
			t.Fatalf("no %q among %v", name, tt.Texts())
		}
		settleTasks(tt)
		shotTasks(tt, "root-schedule-edit")
		clickNamed(t, tt, ui.RoleButton, tx.SchedTaskSaveAction())
		select {
		case in := <-saved:
			waitTasks(t, tt, "the editor to close", func() bool { return !settings.SchedTasks.EditorUI.EditorOpen })
			return in
		case <-time.After(3 * time.Second):
			t.Fatal("nothing was saved")
			return agentproto.ScheduledTaskUpsertInput{}
		}
	}
	edit()
	if !tt.HasText(tx.SchedTaskIssueHint()) {
		t.Errorf("the editor does not say what the task means: %v", tt.Texts())
	}
	if in := pick("screenshots", "New screenshots for the website"); in.Issue == nil || in.Issue.Ref == nil || in.Issue.Ref.ID != "i2" || in.Issue.Ref.Device != taskTestDevice {
		t.Errorf("saved %+v", in.Issue)
	}
	edit()
	if in := pick("", tx.SchedTaskIssueNew()); in.Issue == nil || !in.Issue.New || in.Issue.Ref != nil {
		t.Errorf("saved %+v for new tasks", in.Issue)
	}
	edit()
	if in := pick("", tx.IssueNone()); in.Issue == nil || in.Issue.New || in.Issue.Ref != nil {
		t.Errorf("saved %+v for no task", in.Issue)
	}

	tag := ""
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleButton && strings.HasPrefix(n.Name, "T-1 · ") {
			tag = n.Name
		}
	}
	clickNamed(t, tt, ui.RoleButton, tag)
	settleTasks(tt)
	if !a.wsCtrl().EnsureLayout().InTasks() || a.issuesUI().Shown() != "i1" {
		t.Errorf("the tag opens %q", a.issuesUI().Shown())
	}
}

// TestATaskIsCalledTheSameEverywhere: a computer that has another name in Kong
// than in macOS is called by its Kong name, as the user's other computers and
// the agents call it.
func TestATaskIsCalledTheSameEverywhere(t *testing.T) {
	a, _, _, _ := newTasksTestApp(t)
	a.server.Status.HostLabel = "studio"
	h := &issuesUIHost{a: a}
	if got := h.DeviceLabel(taskTestDevice); got != "studio" {
		t.Errorf("the page calls this computer %q", got)
	}
	if all := h.Devices(); len(all) == 0 || all[0].Label != "studio" {
		t.Errorf("a new task offers %+v", all)
	}
}
