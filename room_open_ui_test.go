package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// hiveStartPair is a Mac with Codex alone and build-box with Codex and Claude
// Code, beside a Mac whose file access is off and a PC that cannot open
// another computer's files.
func hiveStartPair(t *testing.T, sessions ...agentproto.Session) (*devicePair, chan map[string]any) {
	t.Helper()
	var others []kongrpc.MeshNodeSummary
	for label, status := range map[string]string{
		"studio": kongproto.AttachedWorkspaceStatusFSKitDisabled, "old-pc": kongproto.AttachedWorkspaceStatusUnsupportedOS,
	} {
		card := kongproto.NodeCard{HostID: "hostid:" + label, Label: label}
		card.Capabilities.AttachedWorkspaceStatus = status
		others = append(others, kongrpc.MeshNodeSummary{ID: "host:" + label, HostID: card.HostID, Label: label, Online: true, NodeCard: &card})
	}
	d := newDevicePairWith(t, others, sessions...)
	opens := make(chan map[string]any, 1)
	d.gw.Handle("agent.room.open", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in map[string]any
		_ = json.Unmarshal(raw, &in)
		opens <- in
		return nil, context.Canceled
	})
	return d, opens
}

// heldRooms holds what the app asks a hive's computer until the test lets it
// answer.
type heldRooms struct {
	*scheduledTasksHost
	held []func()
}

func (h *heldRooms) RunAgentRPC(fn func()) { h.held = append(h.held, fn) }

func (h *heldRooms) answer() {
	held := h.held
	h.held = nil
	for _, fn := range held {
		fn()
	}
}

func (d *devicePair) holdRooms() *heldRooms {
	h := &heldRooms{scheduledTasksHost: &scheduledTasksHost{a: d.a}}
	d.a.chatCtrl().State.Rooms = agentchat.NewRoomsController(h)
	return h
}

// until draws until ok holds.
func (d *devicePair) until(what string, ok func() bool) {
	d.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			d.Fatalf("never: %s; texts=%v", what, d.tt.Texts())
		}
		time.Sleep(5 * time.Millisecond)
		d.tt.Frame()
	}
}

// person is somebody in the row of a message box that starts a hive: a name,
// and the agent it runs on, after its computer when that is another one.
type person struct {
	name, runs string
	bounds     ui.Rect
}

func (d *devicePair) team() (out []person) {
	d.tt.Frame()
	for _, info := range d.tt.AccessAll() {
		words := strings.Split(info.Description, " · ")
		if info.Role == ui.RolePopUpButton && info.Bounds.H > 0 && slices.Contains([]string{"Codex", "Claude", "Antigravity"}, words[len(words)-1]) {
			out = append(out, person{info.Name, info.Description, info.Bounds})
		}
	}
	return out
}

func (d *devicePair) runs() string {
	var out []string
	for _, p := range d.team() {
		out = append(out, p.runs)
	}
	return strings.Join(out, ", ")
}

func (d *devicePair) settle() {
	for range 5 {
		d.tt.Advance(100 * time.Millisecond)
		d.tt.Frame()
	}
}

// openCard opens the card of person i of the row.
func (d *devicePair) openCard(i int) person {
	d.Helper()
	p := d.team()[i]
	d.tt.ClickAt(ui.Point{X: p.bounds.X + p.bounds.W/2, Y: p.bounds.Y + p.bounds.H/2})
	d.settle()
	return p
}

func (d *devicePair) press(role ui.AccessRole, name string) {
	d.Helper()
	info, ok := d.tt.AccessByRole(role, name)
	if !ok {
		d.Fatalf("no %v %q on screen; texts=%v", role, name, d.tt.Texts())
	}
	d.tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
	d.settle()
}

// box is what the chat's message box holds, by its label.
func (d *devicePair) box(label string) (string, bool) {
	d.tt.Frame()
	info, ok := d.tt.AccessByRole(ui.RoleTextField, label)
	return info.Value, ok
}

func (d *devicePair) asked(opens chan map[string]any) map[string]any {
	d.Helper()
	select {
	case in := <-opens:
		return in
	case <-time.After(3 * time.Second):
		d.Fatal("Send asked for no hive")
	}
	return nil
}

// with is what a hive was asked for besides its first member, name:agent and
// the computer.
func with(in map[string]any) string {
	var out []string
	list, _ := in["with"].([]any)
	for _, raw := range list {
		w, _ := raw.(map[string]any)
		line := fmt.Sprint(w["name"], ":", w["agent"])
		if w["computer"] != nil {
			line += fmt.Sprint("@", w["computer"])
		}
		out = append(out, line)
	}
	return strings.Join(out, " ")
}

// TestTheMessageBoxStartsAHive: the message box of a new chat shows who will
// work on the message, each with its agent, model and computer, and what shows
// is what the hive is asked for. The hive is on screen as soon as it is sent
// (docs/specs/hive.md 7.1).
func TestTheMessageBoxStartsAHive(t *testing.T) {
	d, opens := hiveStartPair(t)
	tx := d.a.tx()
	d.settle()
	ways := 0
	for _, info := range d.tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == tx.RoomOpenTitle() {
			ways++
		}
	}
	if ways != 1 || !d.tt.HasText(tx.RoomHiveWord()) {
		t.Fatalf("a new chat offers %d ways to a hive, want the one in its box; texts=%v", ways, d.tt.Texts())
	}
	d.press(ui.RoleButton, tx.RoomOpenTitle())
	d.until("two people on the project's computer", func() bool { return d.runs() == "Codex, Codex" })
	d.settle()
	d.snapshot("hive-start-row")
	if _, ok := d.box(tx.RoomStartPlaceholder()); !ok || !d.tt.HasText(tx.RoomLeadTag()) {
		t.Fatalf("the box does not say what to write, or who leads; texts=%v", d.tt.Texts())
	}

	// A press beside the people leaves the keyboard with the message.
	last := d.team()[1].bounds
	d.tt.ClickAt(ui.Point{X: last.X + last.W + 160, Y: last.Y + last.H/2})
	d.tt.Type("x")
	if said, _ := d.box(tx.RoomStartPlaceholder()); said != "x" {
		t.Fatalf("a press beside the people took the keyboard away: the box holds %q", said)
	}
	d.tt.Key(0, ui.KeyBackspace)

	second := d.openCard(1)
	if !d.tt.HasText("studio · "+tx.RunElsewhereNeedsAccess()) && !d.tt.HasText(tx.RoomStartOther()) {
		t.Fatalf("the card says nothing about %s; texts=%v", second.name, d.tt.Texts())
	}
	d.press(ui.RoleRadio, "build-box")
	d.until("it moved to build-box", func() bool { return d.runs() == "Codex, build-box · Codex" })
	d.until("build-box says what it runs", func() bool { _, ok := d.tt.AccessByRole(ui.RoleRadio, "Claude"); return ok })
	d.press(ui.RoleRadio, "Claude")
	d.until("it runs on Claude there", func() bool { return d.runs() == "Codex, build-box · Claude" })
	d.snapshot("hive-start-card")
	d.tt.Key(0, ui.KeyEscape)
	d.settle()
	if d.tt.HasText(tx.RoomStartOther()) {
		t.Fatal("Escape leaves the card up")
	}

	d.press(ui.RolePopUpButton, tx.RoomStartAdd())
	d.snapshot("hive-start-add")
	d.press(ui.RoleButton, "Codex")
	d.until("a third one", func() bool { return len(d.team()) == 3 })
	team := d.team()

	d.press(ui.RolePopUpButton, tx.RoomModeSplit())
	d.press(ui.RoleRadio, tx.RoomFilesOwn())
	d.snapshot("hive-start-how")
	d.tt.Key(0, ui.KeyEscape)
	d.settle()
	d.press(ui.RoleCheckBox, tx.RoomKeepGoingLabel())

	// Back to one agent and to the hive again: the people and the choices are
	// as the person left them.
	before := d.runs()
	d.tt.Key(0, ui.KeyEscape)
	d.settle()
	if _, ok := d.box(tx.AgentComposerPlaceholder()); !ok || len(d.team()) != 0 {
		t.Fatalf("Escape does not go back to one agent; texts=%v", d.tt.Texts())
	}
	d.press(ui.RoleButton, tx.RoomOpenTitle())
	if back := d.team(); d.runs() != before || back[0].name != team[0].name || back[2].name != team[2].name {
		t.Fatalf("the hive came back as %s, it was %s", d.runs(), before)
	}
	if on, ok := d.tt.AccessByRole(ui.RoleCheckBox, tx.RoomKeepGoingLabel()); !ok || !on.Checked {
		t.Fatal("the hive forgot to keep going until done")
	}

	// It is for the task the person picked for the new chat.
	ref := agentproto.IssueRef{Device: "hostid:studio", ID: "issue-1", Number: 1, Title: "A ledger"}
	for _, blk := range d.a.wsCtrl().EnsureLayout().Blocks {
		d.a.chatCtrl().State.EnsurePaneView(blk.ID).Issue = &ref
	}
	d.tt.Type("Build the ledger")
	d.tt.Frame()
	d.tt.Key(0, ui.KeyEnter)
	in := d.asked(opens)
	if issue, _ := in["issue"].(map[string]any); issue["id"] != ref.ID || issue["device"] != ref.Device {
		t.Fatalf("the hive is for the task %v", in["issue"])
	}
	want := team[0].name + ":codex " + team[1].name + ":claude@" + deviceTestHostID + " " + team[2].name + ":codex"
	if got := with(in); got != want {
		t.Fatalf("the hive was asked for %q, want %q", got, want)
	}
	if in["goal"] != "Build the ledger" || in["files"] != agentproto.RoomFilesOwn || in["keep_going"] != true || !agentproto.ValidRoomID(fmt.Sprint(in["id"])) {
		t.Fatalf("the hive was asked for as %v", in)
	}
}

// TestAHiveThatCannotStartGivesTheMessageBack: the hive shows at once, and
// when its computer says no, the chat is back with the reason, the message, and
// the same people.
func TestAHiveThatCannotStartGivesTheMessageBack(t *testing.T) {
	d, _ := hiveStartPair(t)
	rooms := d.holdRooms()
	d.gw.Handle("agent.room.open", func(context.Context, string, json.RawMessage) (any, error) {
		return nil, errors.New("the project's folder is gone")
	})
	tx := d.a.tx()
	d.settle()
	d.press(ui.RoleTextField, tx.AgentComposerPlaceholder())
	d.tt.Type("/hive ")
	d.settle()
	d.until("the row of people", func() bool { return len(d.team()) == 2 })
	if text, _ := d.box(tx.RoomStartPlaceholder()); text != "" {
		t.Fatalf("/hive left %q in the box", text)
	}
	before := d.team()
	d.tt.Type("Build the ledger")
	d.settle()
	d.tt.Key(0, ui.KeyEnter)
	d.until("the hive with the message", func() bool { return d.blk.RoomID != "" && d.tt.HasText("Build the ledger") })
	d.settle()
	d.snapshot("hive-starting")
	if !d.tt.HasText(before[0].name) || !d.tt.HasText(tx.RoomStartCalling()) {
		t.Fatalf("the hive does not show who is on the way; texts=%v", d.tt.Texts())
	}
	rooms.answer()
	d.until("the chat again", func() bool { return d.blk.RoomID == "" })
	d.settle()
	d.snapshot("hive-start-failed")
	if text, _ := d.box(tx.RoomStartPlaceholder()); text != "Build the ledger" {
		t.Fatalf("the box holds %q after the hive could not start", text)
	}
	if after := d.team(); len(after) != 2 || after[0].name != before[0].name || !d.tt.HasText("the project's folder is gone") {
		t.Fatalf("the people or the reason are gone; texts=%v", d.tt.Texts())
	}

	// Escape goes back to one agent, with the message where it was.
	d.tt.Key(0, ui.KeyEscape)
	d.settle()
	if text, ok := d.box(tx.AgentComposerPlaceholder()); !ok || text != "Build the ledger" || len(d.team()) != 0 {
		t.Fatalf("Escape does not go back to one agent: %q", text)
	}
}

// TestAHiveSaysWhatKeepsSomebodyOff: a computer without file access can be
// picked for its Set Up, and nothing starts until that is done.
func TestAHiveSaysWhatKeepsSomebodyOff(t *testing.T) {
	d, opens := hiveStartPair(t)
	asked := make(chan string, 1)
	d.gw.Handle("wsfs.open_settings", func(_ context.Context, node string, _ json.RawMessage) (any, error) {
		asked <- node
		return kongproto.WSFSOpenSettingsOutput{Opened: true}, nil
	})
	tx := d.a.tx()
	d.settle()
	d.press(ui.RoleButton, tx.RoomOpenTitle())
	d.until("the row", func() bool { return len(d.team()) == 2 })
	d.openCard(1)
	if off, ok := d.tt.AccessByRole(ui.RoleRadio, "old-pc"); !ok || !off.Disabled {
		t.Fatal("a computer that cannot open the files can be picked")
	}
	d.press(ui.RoleRadio, "studio")
	d.tt.Key(0, ui.KeyEscape)
	d.until("Set Up shows", func() bool { _, ok := d.tt.AccessByRole(ui.RoleButton, tx.RunElsewhereSetUp()); return ok })
	d.settle()
	d.snapshot("hive-start-needs-access")
	d.tt.Type("Build the ledger")
	d.settle()
	d.tt.Key(0, ui.KeyEnter)
	select {
	case in := <-opens:
		t.Fatalf("somebody who cannot start was asked for: %v", in)
	case <-time.After(100 * time.Millisecond):
	}
	d.press(ui.RoleButton, tx.RunElsewhereSetUp())
	select {
	case node := <-asked:
		if node != "host:studio" {
			t.Fatalf("Set Up went to %s", node)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Set Up asked nobody")
	}
	// The system there asks now, which the line says until file access is on.
	d.until("the line says where to go on", func() bool { return d.tt.HasText(tx.DevicePlacementSetupWaitingFmt("studio")) })
}

// TestAChatGrowsIntoAHive: the chat's agent stays, first and with what was
// said, and beside it comes another agent the computer has. The message box
// sends to the chat again after Escape.
func TestAChatGrowsIntoAHive(t *testing.T) {
	sess := agentproto.Session{ID: "s1", ProjectID: deviceTestProj, Title: "Ledger", Status: "idle", UserSelection: agentproto.NewUserSelectionProfile("claude", "", "", "")}
	d, opens := hiveStartPair(t, sess)
	tx := d.a.tx()
	d.settle()
	d.press(ui.RoleButton, tx.RoomOpenTitle())
	d.until("the chat's agent and another", func() bool { return d.runs() == "Claude, Codex" })
	first := d.openCard(0)
	if !d.tt.HasText(tx.RoomStartOwnFmt(first.name)) || d.tt.HasText(tx.RoomStartAgent()) {
		t.Fatalf("the card does not say that %s is this chat; texts=%v", first.name, d.tt.Texts())
	}
	d.snapshot("hive-start-chat")
	if _, ok := d.tt.AccessByRole(ui.RoleButton, tx.RoomStartLeaveFmt(first.name)); ok {
		t.Fatalf("%s is this chat, and can be taken out", first.name)
	}
	d.tt.Key(0, ui.KeyEscape)
	d.settle()
	other := d.team()[1]
	rooms := d.holdRooms()
	d.tt.Type("Build the ledger")
	d.settle()
	d.press(ui.RoleButton, tx.AgentSend())
	// The chat's row is the hive's before its computer has answered.
	if rows := (&sidebarHost{a: d.a}).SidebarRooms(); len(rows) != 1 || !strings.HasSuffix(rows[0].Home, "s1") || len(rows[0].Looks) != 2 {
		t.Fatalf("the sidebar shows the hive on its way as %+v", rows)
	}
	// The cursor went along with the message box.
	d.settle()
	d.tt.Type("Then the docs")
	if next, _ := d.box(tx.RoomComposerLabel()); next != "Then the docs" {
		t.Fatalf("the hive's box holds %q, not what was typed after sending", next)
	}
	go rooms.answer()
	in := d.asked(opens)
	if got := with(in); got != other.name+":codex" || in["session_id"] == nil {
		t.Fatalf("the chat's hive was asked for as %v", in)
	}
}

// TestTakingSomebodyOutOfTheRow: each person has a cross that takes them out
// at once. With too few left for a hive the box is an ordinary chat's again,
// with the text as it was, and the people are there when the person comes back.
func TestTakingSomebodyOutOfTheRow(t *testing.T) {
	d, opens := hiveStartPair(t)
	tx := d.a.tx()
	d.settle()
	d.press(ui.RoleButton, tx.RoomOpenTitle())
	d.until("the first two", func() bool { return len(d.team()) == 2 })
	d.press(ui.RolePopUpButton, tx.RoomStartAdd())
	d.press(ui.RoleButton, "Codex")
	d.until("one more", func() bool { return len(d.team()) == 3 })
	d.tt.Type("Build the ledger")
	team := d.team()
	d.press(ui.RoleButton, tx.RoomStartLeaveFmt(team[1].name))
	if left := d.team(); len(left) != 2 || left[0].name != team[0].name || left[1].name != team[2].name {
		t.Fatalf("taking %s out left %+v", team[1].name, left)
	}
	d.press(ui.RoleButton, tx.RoomStartLeaveFmt(team[2].name))
	if text, ok := d.box(tx.AgentComposerPlaceholder()); !ok || text != "Build the ledger" || len(d.team()) != 0 {
		t.Fatalf("one person left is no ordinary chat: box %q, %v; texts=%v", text, ok, d.tt.Texts())
	}
	d.press(ui.RoleButton, tx.RoomOpenTitle())
	if back := d.team(); len(back) != 2 || back[0].name != team[0].name || back[1].name != team[2].name {
		t.Fatalf("the hive came back with %+v", back)
	}
	d.tt.Key(0, ui.KeyEnter)
	if got, want := with(d.asked(opens)), team[0].name+":codex "+team[2].name+":codex"; got != want {
		t.Fatalf("the hive was asked for %q, want %q", got, want)
	}
}

// TestAMemberGoesFromTheList: the list of members takes one out in a click,
// and asks first only when that stops it in its work.
func TestAMemberGoesFromTheList(t *testing.T) {
	d, rooms, h := hiveOnScreen(t)
	tx := d.a.tx()
	var asked []string
	d.gw.Handle("agent.room.members", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct{ Action, Member string }
		_ = json.Unmarshal(raw, &in)
		asked = append(asked, in.Action+" "+in.Member)
		return map[string]any{}, nil
	})
	h.room.Members = append(slices.Clone(h.room.Members), agentproto.RoomMember{ID: "m3", Name: "Orin", SessionID: "bot-work-3", Agent: "codex"})
	raw, _ := json.Marshal(h.room)
	d.a.rooms().HandleServerEvent(localServerID, raw)
	d.settle()
	d.press(ui.RoleButton, tx.RoomTasksTitle())
	d.press(ui.RoleButton, tx.RoomStartLeaveFmt("Orin"))
	rooms.answer()
	d.settle()
	if !slices.Equal(asked, []string{"remove m3"}) {
		t.Fatalf("Orin, who does nothing, goes at once; asked %v", asked)
	}
	d.press(ui.RoleButton, tx.RoomStartLeaveFmt("Mira"))
	if !d.tt.HasText(tx.RoomRemoveTaskFmt("Mira", "Raise the proxy limit")) || len(asked) != 1 || len(rooms.held) != 0 {
		t.Fatalf("Mira goes without asking what that stops; asked %v, texts=%v", asked, d.tt.Texts())
	}
	d.press(ui.RoleButton, tx.RoomRemoveMember())
	rooms.answer()
	d.settle()
	if !slices.Equal(asked, []string{"remove m3", "remove m2"}) || d.tt.HasText(tx.RoomRemoveTitleFmt("Mira")) {
		t.Fatalf("after the answer asked %v; texts=%v", asked, d.tt.Texts())
	}
}

// TestTheRowNeverKeepsAnAgentTheComputerLacks: people who came before the
// computer said what it has start on Codex, and go over to what is there once
// that is known.
func TestTheRowNeverKeepsAnAgentTheComputerLacks(t *testing.T) {
	d, opens := hiveStartPair(t)
	tx := d.a.tx()
	d.settle()
	d.press(ui.RoleButton, tx.RoomOpenTitle())
	d.until("the first two", func() bool { return len(d.team()) == 2 })
	d.press(ui.RolePopUpButton, tx.RoomStartAdd())
	d.press(ui.RoleButton, "Codex")
	d.until("one more", func() bool { return len(d.team()) == 3 })

	stat := &d.a.chatCtrl().State.ProviderStat
	stat.Daemon, stat.DaemonLoaded = agentproto.DaemonStatus{}, true
	stat.Antigravity.Installed, stat.AntigravityLoaded = true, true
	d.until("everybody on Antigravity", func() bool { return d.runs() == "Antigravity, Antigravity, Antigravity" })
	d.tt.Type("Build the ledger")
	d.settle()
	d.tt.Key(0, ui.KeyEnter)
	if got := with(d.asked(opens)); strings.Count(got, ":antigravity") != 3 {
		t.Fatalf("the hive was asked for %q", got)
	}
}

// servedHive is a hive as its computer has it.
type servedHive struct {
	room agentproto.Room
	recs []agentproto.RoomRecord
}

// hiveOnScreen shows a working hive whose computer answers when the test lets
// it.
func hiveOnScreen(t *testing.T, sessions ...agentproto.Session) (*devicePair, *heldRooms, *servedHive) {
	d := newDevicePairWith(t, nil, sessions...)
	rooms := d.holdRooms()
	room := botRoom(agentproto.RoomStateWorking)
	room.Bot, room.Lead, room.ProjectID, room.Tasks = "", "m1", deviceTestProj, slices.Clone(room.Tasks)
	room.Tasks[1].State, room.Tasks[1].Question = agentproto.RoomTaskDoing, ""
	h := &servedHive{room: room, recs: botRoomRecords(room)}
	h.room.LastSeq = int64(len(h.recs))
	d.gw.Handle("agent.room.list", func(_ context.Context, node string, _ json.RawMessage) (any, error) {
		if node == deviceTestNodeID {
			return map[string]any{}, nil
		}
		return map[string]any{"rooms": []agentproto.Room{h.room}}, nil
	})
	d.gw.Handle("agent.room.delta", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			After int64 `json:"after_seq"`
		}
		_ = json.Unmarshal(raw, &in)
		return agentproto.RoomDelta{RoomID: botRoomTestID, AfterSeq: in.After, Records: h.recs[min(int(in.After), len(h.recs)):], Room: &h.room}, nil
	})
	raw, _ := json.Marshal(h.room)
	d.a.rooms().HandleServerEvent(localServerID, raw)
	d.a.openRoom(d.a.rooms().Rooms()[0].Key)
	d.until("the conversation", func() bool { rooms.answer(); return len(d.a.rooms().Rooms()[0].Records) > 0 })
	return d, rooms, h
}

// TestWhatThePersonSaysShowsAtOnce: a message on its way stands in the
// conversation, with who reads it, and comes back to the composer when the
// hive's computer does not take it (docs/specs/hive.md 7.2).
func TestWhatThePersonSaysShowsAtOnce(t *testing.T) {
	d, rooms, h := hiveOnScreen(t)
	a, gw, tt, tx := d.a, d.gw, d.tt, d.a.tx()
	var refused error
	gw.Handle("agent.room.say", func(context.Context, string, json.RawMessage) (any, error) { return map[string]any{}, refused })
	say := func(text string) {
		t.Helper()
		if err := tt.Click(tx.RoomComposerLabel()); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Type(text)
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		d.settle()
		if in, _ := tt.AccessNamed(tx.RoomComposerLabel()); in.Value != "" || !tt.HasText(text) || !tt.HasText(tx.RoomActivityReading()) {
			t.Fatalf("the message is not in the conversation at once, with who reads it; texts=%v", tt.Texts())
		}
	}

	say("Keep staging as it is")
	refused = errors.New("offline")
	rooms.answer()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		tt.Frame()
		if in, _ := tt.AccessNamed(tx.RoomComposerLabel()); in.Value == "Keep staging as it is" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a message that did not get there is lost")
		}
	}

	// Its record takes the place of the message, which shows once.
	tt.Key(0, ui.KeyEnter)
	d.settle()
	refused = nil
	rooms.answer()
	h.recs = append(h.recs, agentproto.RoomRecord{
		Seq: int64(len(h.recs) + 1), AtMs: time.Now().UnixMilli(), Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordSay,
		Say: &agentproto.RoomSay{Text: "Keep staging as it is"},
	})
	h.room.LastSeq = int64(len(h.recs))
	raw, _ := json.Marshal(h.room)
	a.rooms().HandleServerEvent(localServerID, raw)
	d.until("its record", func() bool { rooms.answer(); return a.rooms().Rooms()[0].ReadSeq == h.room.LastSeq })
	d.settle()
	if n := countTestText(tt.Tester, "Keep staging as it is"); n != 1 {
		t.Fatalf("the message shows %d times; texts=%v", n, tt.Texts())
	}
}

// TestSomebodyNewJoinsFromTheComposer: the button in the composer shows who
// would join, as the row a hive starts with, and Escape puts it away. A
// computer that says no leaves the row there, saying why
// (docs/specs/hive.md 7.2).
func TestSomebodyNewJoinsFromTheComposer(t *testing.T) {
	d, rooms, h := hiveOnScreen(t)
	tx := d.a.tx()
	refused := errors.New("no seat left")
	var asked map[string]any
	d.gw.Handle("agent.room.members", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		_ = json.Unmarshal(raw, &asked)
		return map[string]any{}, refused
	})
	d.press(ui.RoleButton, tx.RoomAddMembers())
	d.until("who would join", func() bool { rooms.answer(); return len(d.team()) == 1 })
	for _, m := range h.room.Members {
		if m.Name == d.team()[0].name {
			t.Fatalf("somebody new is called %s, as a member is", m.Name)
		}
	}
	// Escape does it whether or not the person writes in the composer.
	for _, writes := range []bool{false, true} {
		if writes {
			d.press(ui.RoleButton, tx.RoomAddMembers())
			d.press(ui.RoleTextField, tx.RoomComposerLabel())
		}
		d.tt.Key(0, ui.KeyEscape)
		d.settle()
		if len(d.team()) != 0 || d.tt.HasText(tx.RoomInviteDesc()) {
			t.Fatalf("Escape leaves the row there, writing %v; texts=%v", writes, d.tt.Texts())
		}
	}

	// So does taking out the only one in it.
	d.press(ui.RoleButton, tx.RoomAddMembers())
	d.press(ui.RoleButton, tx.RoomStartLeaveFmt(d.team()[0].name))
	if len(d.team()) != 0 || d.tt.HasText(tx.RoomInviteDesc()) {
		t.Fatalf("the row stays with nobody in it; texts=%v", d.tt.Texts())
	}

	d.press(ui.RoleButton, tx.RoomAddMembers())
	who := d.team()[0]
	d.press(ui.RoleButton, tx.RoomInviteOK())
	rooms.answer()
	d.settle()
	if asked["action"] != "invite" || with(asked) != who.name+":codex" {
		t.Fatalf("%s was asked in as %v", who.name, asked)
	}
	if len(d.team()) != 1 || !d.tt.HasText("no seat left") {
		t.Fatalf("the row does not say why %s cannot join; texts=%v", who.name, d.tt.Texts())
	}
	refused = nil
	d.press(ui.RoleButton, tx.RoomInviteOK())
	rooms.answer()
	d.settle()
	if len(d.team()) != 0 {
		t.Fatal("the row stays once its people have joined")
	}
}
