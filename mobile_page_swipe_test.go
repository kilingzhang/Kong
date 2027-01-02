//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/imageeditor"
	"kong/internal/kongrpc"
	"kong/internal/ui/chat"
	"kong/internal/ui/chat/media"
	worktreeui "kong/internal/ui/chat/worktree"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/internal/ui/workspace"
)

// phoneFinger moves a finger over a phone, frame by frame.
type phoneFinger struct{ tt *ui.Tester }

// newPhoneFinger shows a on a phone with motion on.
func newPhoneFinger(a *app, height float32) phoneFinger {
	a.motion = 0
	a.prefs.Interface.Motion = 0
	desktop := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &desktop
	tt := ui.NewTesterWith(a.inWindow(), 390, height, ui.TesterOptions{Now: time.Now(), Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 34, 0)
	f := phoneFinger{tt}
	f.frames(4)
	return f
}

func (f phoneFinger) frames(n int) {
	for range n {
		f.tt.Advance(16 * time.Millisecond)
		f.tt.Frame()
	}
}

// drag moves a finger from x, y by dx, dy and holds it there.
func (f phoneFinger) drag(x, y, dx, dy float32) {
	f.tt.FingerDown(ui.Point{X: x, Y: y})
	f.frames(3)
	const steps = 10
	for i := 1; i <= steps; i++ {
		f.tt.Advance(16 * time.Millisecond)
		f.tt.FingerMove(ui.Point{X: x + dx*float32(i)/steps, Y: y + dy*float32(i)/steps})
		f.tt.Frame()
	}
}

func (f phoneFinger) swipe(x, y, dx, dy float32) {
	f.drag(x, y, dx, dy)
	f.tt.FingerUp(ui.Point{X: x + dx, Y: y + dy})
	f.frames(28)
}

// tap presses the button named name.
func (f phoneFinger) tap(t *testing.T, name string) {
	t.Helper()
	info, ok := f.tt.AccessByRole(ui.RoleButton, name)
	if !ok {
		t.Fatalf("no button %q; texts=%v", name, f.tt.Texts())
	}
	x, y := info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2
	f.tt.FingerDown(ui.Point{X: x, Y: y})
	f.frames(2)
	f.tt.FingerUp(ui.Point{X: x, Y: y})
	f.frames(28)
}

// The places on a page a swipe may start from.
var swipeStarts = []struct {
	name     string
	x, y, dx float32
}{{"the middle", 130, 480, 230}, {"the edge", 6, 420, 240}, {"a flick", 60, 300, 120}}

// TestPhoneGroupDetailsSwipeGoesBackOneStep swipes from a member's work to the
// details, from there to the group, and from the group to the list.
func TestPhoneGroupDetailsSwipeGoesBackOneStep(t *testing.T) {
	rt := newRoomUITest(t, 390, 844)
	r, records := rt.workingRoom()
	rt.put(r, records)
	f := newPhoneFinger(rt.a, 844)
	rt.a.openRoom(r.ID)
	rt.a.wsCtrl().EnterPhoneThreadView()
	f.frames(30)
	tx, blk := rt.a.tx(), rt.a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	at := func() string {
		_, member := f.tt.AccessByRole(ui.RoleButton, tx.RoomDetails())
		_, details := f.tt.AccessByRole(ui.RoleButton, tx.RoomDetailsClose())
		switch {
		case rt.a.wsCtrl().NavA.PhoneOnSessionList:
			return "list"
		case member:
			return "member"
		case details:
			return "details"
		}
		return "group"
	}
	want := func(when, page string) {
		t.Helper()
		if got := at(); got != page {
			t.Fatalf("%s: on the %s, want the %s; texts=%v", when, got, page, f.tt.Texts())
		}
	}
	dir := os.Getenv("KONG_RENDER_DIR")
	for _, from := range swipeStarts {
		rt.a.roomUI().ShowDetails(blk, r.ID)
		f.frames(4)
		want("opened", "details")
		for _, info := range f.tt.AccessAll() {
			if info.Role == ui.RoleButton && len(info.Name) >= 4 && info.Name[:4] == "Lyra" && info.Bounds.Y > 0 && info.Bounds.Y < 780 {
				f.tap(t, info.Name)
				break
			}
		}
		want("after opening a member", "member")
		f.drag(from.x, from.y, from.dx*.6, 4)
		savePhoneSnapshotPNG(t, dir, "swipe-group-member", f.tt)
		f.tt.FingerUp(ui.Point{X: from.x + from.dx*.6, Y: from.y + 4})
		f.frames(28)
		if at() == "member" {
			f.swipe(from.x, from.y, from.dx, 4)
		}
		want("from the member by "+from.name, "details")
		f.swipe(from.x, from.y, from.dx, 4)
		want("from the details by "+from.name, "group")
	}
	f.swipe(6, 420, 240, 4)
	want("from the group", "list")
}

// newBotFinger is the main Bot's chat on a phone, with a routine first in its
// profile.
func newBotFinger(t *testing.T, page *agentproto.BotScreen) (*botsScene, phoneFinger) {
	t.Helper()
	s := newPhoneBotsScene(t, nil)
	s.withReview()
	s.gw.Handle("agent.bots.today", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.BotTodayResult{Done: []agentproto.BotTodayRow{{Kind: agentproto.BotTodayRoutine, Status: agentproto.BotReportMessage, Title: "Morning brief", Text: "The landlord wants an answer about the window.", AtMs: s.at(8, 31)}}}, nil
	})
	s.gw.Handle("agent.bots.memories", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.BotMemoriesResult{Memories: []agentproto.BotMemory{{ID: "1", Content: "Vegetarian, and black coffee only before three", SaidAtMs: s.at(9, 0)}}}, nil
	})
	if page != nil {
		s.browses(*page)
	}
	openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()...)
	f := newPhoneFinger(s.a, 844)
	s.tt = f.tt
	s.settle()
	f.frames(10)
	return s, f
}

// TestPhoneBotProfileSwipeGoesBackOneStep swipes from each page of a Bot's
// profile to the one its Back button leads to, and from the Bot to its chat.
func TestPhoneBotProfileSwipeGoesBackOneStep(t *testing.T) {
	s, f := newBotFinger(t, nil)
	tx, bots, dir := s.a.tx(), s.a.botsUI(), os.Getenv("KONG_RENDER_DIR")
	button := func(name string) bool {
		in, ok := f.tt.AccessByRole(ui.RoleButton, name)
		return ok && in.Bounds.Y >= 0 && in.Bounds.Y < 844
	}
	const routine = "Weekly greenhouse review"
	at := func() string {
		switch {
		case button(tx.BotsSave()):
			return "form"
		case button(tx.BotsRoutineEdit()):
			return "routine"
		case button(tx.BotsBack()):
			return "inside"
		case button(tx.BotsMoreActions("Assistant")):
			return "bot"
		}
		return "chat"
	}
	want := func(when, page string) {
		t.Helper()
		if got := at(); got != page {
			t.Fatalf("%s: on the %s, want the %s; texts=%v", when, got, page, f.tt.Texts())
		}
	}
	for _, from := range swipeStarts {
		bots.SetProfileOpen(true)
		f.frames(40)
		s.settle()
		want("opened", "bot")
		inside := 0
		for _, name := range []string{tx.BotsToday(), tx.BotsMemory(), tx.BotsLife()} {
			if !button(name) {
				continue
			}
			inside++
			f.tap(t, name)
			want("after opening "+name, "inside")
			f.drag(from.x, from.y, 150, 4)
			savePhoneSnapshotPNG(t, dir, "swipe-bot-"+name, f.tt)
			f.tt.FingerUp(ui.Point{X: from.x + 150, Y: from.y + 4})
			f.frames(28)
			if at() == "inside" {
				f.swipe(from.x, from.y, from.dx, 4)
			}
			want("from "+name+" by "+from.name, "bot")
		}
		if inside == 0 {
			t.Fatalf("the Bot has no page to open; texts=%v", f.tt.Texts())
		}
		f.tap(t, routine)
		want("after opening the routine", "routine")
		f.tap(t, tx.BotsRoutineEdit())
		want("after Edit", "form")
		f.swipe(from.x, from.y, from.dx, 4)
		want("from the form by "+from.name, "routine")
		f.swipe(from.x, from.y, from.dx, 4)
		want("from the routine by "+from.name, "bot")
		f.swipe(from.x, from.y, from.dx, 4)
		want("from the Bot by "+from.name, "chat")
	}
}

// TestPhoneBotScreenSwipeGoesBack swipes a Bot's screen away. While the user
// has control the page has every finger but the ones from the edge, and none of
// them taps it.
func TestPhoneBotScreenSwipeGoesBack(t *testing.T) {
	for _, mine := range []bool{false, true} {
		page := agentproto.BotScreen{URL: "https://www.booking.com/lisbon", Title: "Hotels in Lisbon", LastUsedMs: 9, User: mine}
		s, f := newBotFinger(t, &page)
		var events []agentproto.BotScreenEvent
		s.gw.Handle("agent.bots.screens.input", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
			var in agentproto.BotScreenInput
			_ = json.Unmarshal(params, &in)
			events = append(events, in.Events...)
			return agentproto.BotScreenInputResult{}, nil
		})
		tx := s.a.tx()
		open := func() bool {
			_, ok := f.tt.AccessNamed(tx.BotsComputerStage())
			return ok
		}
		for _, from := range swipeStarts {
			s.a.botsUI().OpenScreen("chat-b1", "chat-b1", false)
			s.settle()
			f.frames(30)
			if !open() {
				t.Fatalf("the screen did not open; texts=%v", f.tt.Texts())
			}
			f.drag(from.x, from.y, 150, 4)
			savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "swipe-bot-screen", f.tt)
			f.tt.FingerUp(ui.Point{X: from.x + 150, Y: from.y + 4})
			f.frames(28)
			if open() {
				f.swipe(from.x, from.y, from.dx, 4)
			}
			s.settle()
			if leaves := !mine || from.x < 28; open() == leaves {
				t.Fatalf("mine=%v: a swipe from %s leaves the screen: %v, want %v", mine, from.name, !open(), leaves)
			}
		}
		if !open() {
			continue
		}
		// The quickest drag: two places, and up.
		f.tt.FingerDown(ui.Point{X: 200, Y: 400})
		f.tt.FingerMove(ui.Point{X: 200, Y: 340})
		f.tt.FingerUp(ui.Point{X: 200, Y: 300})
		f.frames(30)
		s.settle()
		taps := func() (n int) {
			for _, ev := range events {
				if ev.Do == "down" {
					n++
				}
			}
			return n
		}
		if n := taps(); n != 0 {
			t.Fatalf("a drag tapped the page %d times: %+v", n, events)
		}
		f.tt.FingerDown(ui.Point{X: 200, Y: 400})
		f.frames(3)
		f.tt.FingerUp(ui.Point{X: 201, Y: 401})
		s.settle()
		if n := taps(); n != 1 {
			t.Fatalf("a tap reached the page %d times", n)
		}
	}
}

// pageSwipes are the places on a page a swipe may start from, its header too.
var pageSwipes = []struct {
	name     string
	x, y, dx float32
}{{"the middle", 130, 480, 230}, {"the header", 130, 84, 230}, {"the edge", 6, 420, 240}, {"a flick", 60, 300, 120}}

// newChatFinger is a chat on the phone, with something in it that scrolls
// sideways.
func newChatFinger(t *testing.T) (*app, phoneFinger, *chat.SessionView) {
	t.Helper()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a, svc, proj, _, _, sv := newMobileAdaptiveTestApp(t, false)
	t.Cleanup(a.term.Shutdown)
	setupWT2GatewayGitAndFS(t, a, a.setTestAgentService(svc), proj.RootPath, "main", 2)
	sv.Items[len(sv.Items)-1].Text = "Here is the line:\n\n```go\nfunc main() { fmt.Println(\"" + strings.Repeat("a long line of code ", 12) + "\") }\n```\n\nand the numbers:\n\n| Day | Morning temperature | Evening temperature | Rain over the day | Wind |\n|---|---|---|---|---|\n| Monday | twelve degrees | nine degrees | four millimetres | calm |\n\nThat is all."
	sv.ContentSeq++
	f := newPhoneFinger(a, 844)
	f.frames(20)
	return a, f, sv
}

// TestPhoneChatSwipeGoesBackFromAnywhere swipes from a chat to the list, and
// leaves what scrolls sideways in it alone.
func TestPhoneChatSwipeGoesBackFromAnywhere(t *testing.T) {
	a, f, _ := newChatFinger(t)
	ws := a.wsCtrl()
	dir := os.Getenv("KONG_RENDER_DIR")
	savePhoneSnapshotPNG(t, dir, "chat-rest", f.tt)
	for _, from := range pageSwipes {
		ws.EnterPhoneThreadView()
		f.frames(40)
		if ws.NavA.PhoneOnSessionList {
			t.Fatal("the chat does not show")
		}
		f.drag(from.x, from.y, 150, 4)
		savePhoneSnapshotPNG(t, dir, "swipe-chat", f.tt)
		f.tt.FingerCancel()
		f.frames(30)
		if ws.NavA.PhoneOnSessionList {
			t.Fatal("a swipe the system took away left the chat")
		}
		f.swipe(from.x, from.y, from.dx, 4)
		if !ws.NavA.PhoneOnSessionList {
			t.Errorf("a swipe from %s did not go back to the list", from.name)
		}
	}
	ws.EnterPhoneThreadView()
	f.frames(40)
	const column = "Evening temperature"
	box, ok := f.tt.Find(column)
	if !ok {
		t.Fatalf("no table; texts=%v", f.tt.Texts())
	}
	y := box.Y + box.H/2
	f.swipe(300, y, -200, 3)
	if moved, _ := f.tt.Find(column); moved.X > box.X-40 {
		t.Errorf("the table did not scroll: %v to %v", box, moved)
	}
	f.swipe(100, y, 220, 3)
	if ws.NavA.PhoneOnSessionList {
		t.Fatal("a drag across the table left the chat")
	}
	// The keyboard is up: what is typed keeps the finger, but at the edge.
	f.tt.SetInsets(59, 0, 336, 0)
	f.frames(10)
	f.swipe(130, 300, 230, 4)
	if ws.NavA.PhoneOnSessionList {
		t.Fatal("a swipe from the middle left the chat while typing")
	}
	f.swipe(6, 300, 240, 4)
	if !ws.NavA.PhoneOnSessionList {
		t.Error("a swipe from the edge did not go back while typing")
	}
}

// TestPhoneTaskSwipeGoesBackOneStep swipes from a chat over a task to the task,
// and from there to the list.
func TestPhoneTaskSwipeGoesBackOneStep(t *testing.T) {
	a, _, _, tx := newPhoneTasksTestApp(t)
	f := newPhoneFinger(a, 844)
	ws := a.wsCtrl()
	clickNamed(t, f.tt, ui.RoleTab, tx.IssuesTitle())
	settle := func() { settleTasks(f.tt); f.frames(30) }
	settle()
	press := func(text string) {
		t.Helper()
		box, ok := f.tt.Find(text)
		if !ok {
			t.Fatalf("no %q; texts=%v", text, f.tt.Texts())
		}
		f.tt.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2})
		settle()
	}
	const about = "It happens now and then."
	for _, from := range pageSwipes {
		press("The phone app closes after signing in")
		press("Fix the release script")
		if got := ws.ChatBesideTasks(); got != "sess-1" || f.tt.HasText(about) {
			t.Fatalf("chat = %q; texts=%v", got, f.tt.Texts())
		}
		f.drag(from.x, from.y, 150, 4)
		savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "swipe-task-chat", f.tt)
		f.tt.FingerCancel()
		f.frames(30)
		f.swipe(from.x, from.y, from.dx, 4)
		if ws.NavA.PhoneOnSessionList || !f.tt.HasText(about) {
			t.Fatalf("a swipe from %s on the chat should lead to its task; texts=%v", from.name, f.tt.Texts())
		}
		f.swipe(from.x, from.y, from.dx, 4)
		if !ws.NavA.PhoneOnSessionList || ws.PhoneShell.Tab != kit.PhoneTabTasks {
			t.Fatalf("a swipe from %s on the task should lead to the list; texts=%v", from.name, f.tt.Texts())
		}
		settle()
	}
}

// TestPhoneWorkspaceSwipeGoesBack swipes from the Workspace to its chat. A tab
// that shows another computer's screen keeps the finger but at the edge.
func TestPhoneWorkspaceSwipeGoesBack(t *testing.T) {
	a, f, _ := newChatFinger(t)
	ws, tx := a.wsCtrl(), a.tx()
	win := ws.EnsureLayout().ActiveWindow()
	chatID := win.FocusedBlockID
	rpID := ws.EnsureWorkspaceRightPanelOpen(chatID)
	for _, tab := range []struct {
		kind, target string
		edge         bool
	}{{"diff", "HEAD", false}, {workspace.RPKindDevice, "", true}} {
		ws.OpenRightPanelSurfaceInPane(rpID, chatID, tab.kind, tab.target, nil)
		for _, from := range pageSwipes {
			win.FocusedBlockID = rpID
			f.frames(40)
			if _, ok := f.tt.AccessByRole(ui.RoleButton, tx.NavBack()); !ok {
				t.Fatalf("%s: the Workspace does not show; texts=%v", tab.kind, f.tt.Texts())
			}
			f.drag(from.x, from.y, 150, 4)
			savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "swipe-workspace-"+tab.kind, f.tt)
			f.tt.FingerCancel()
			f.frames(30)
			f.swipe(from.x, from.y, from.dx, 4)
			back := win.FocusedBlockID == chatID
			if want := !tab.edge || from.x < 28; back != want {
				t.Errorf("%s: a swipe from %s goes back to the chat: %v, want %v", tab.kind, from.name, back, want)
			}
		}
	}
}

// TestASimulatorPanelAsksOnceAfterAFailure: a computer that cannot tell its
// simulators is asked again by the user, and not over and over.
func TestASimulatorPanelAsksOnceAfterAFailure(t *testing.T) {
	a, f, _ := newChatFinger(t)
	gw := a.gwMgr().Gateway().(*FakeGateway)
	gw.Handle("device.state", func(context.Context, string, json.RawMessage) (any, error) {
		return nil, errors.New("no simulators here")
	})
	ws := a.wsCtrl()
	win := ws.EnsureLayout().ActiveWindow()
	chatID := win.FocusedBlockID
	rpID := ws.EnsureWorkspaceRightPanelOpen(chatID)
	ws.OpenRightPanelSurfaceInPane(rpID, chatID, workspace.RPKindDevice, "", nil)
	win.FocusedBlockID = rpID
	f.frames(40)
	if !f.tt.HasText("no simulators here") {
		t.Fatalf("the panel does not say what went wrong; texts=%v", f.tt.Texts())
	}
	if n := gw.CallCount("device.state"); n != 1 {
		t.Fatalf("the computer was asked %d times", n)
	}
}

// TestPhoneLongDiffSwipesBackFromTheEdge swipes back over a diff whose lines are
// longer than the phone is wide: a finger elsewhere on it reads them.
func TestPhoneLongDiffSwipesBackFromTheEdge(t *testing.T) {
	a, f, _ := newChatFinger(t)
	a.gwMgr().Gateway().(*FakeGateway).Handle("fs.git_diff", func(context.Context, string, json.RawMessage) (any, error) {
		line := "+var names = \"" + strings.Repeat("a long line of code ", 9) + "\"\n"
		return kongrpc.FSGitDiffOutput{IsRepo: true, Diff: "diff --git a/pkg/filea.go b/pkg/filea.go\n--- a/pkg/filea.go\n+++ b/pkg/filea.go\n@@ -1,1 +1,41 @@\n package demo\n" + strings.Repeat(line, 40)}, nil
	})
	ws := a.wsCtrl()
	win := ws.EnsureLayout().ActiveWindow()
	chatID := win.FocusedBlockID
	rpID := ws.EnsureWorkspaceRightPanelOpen(chatID)
	ws.OpenRightPanelSurfaceInPane(rpID, chatID, "diff", "HEAD", nil)
	win.FocusedBlockID = rpID
	f.frames(60)
	f.swipe(250, 520, -160, 3)
	f.swipe(130, 520, 120, 3)
	if win.FocusedBlockID != rpID {
		t.Fatal("reading a long line left the diff")
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "long-diff", f.tt)
	f.frames(90) // until the lines stand still: a finger that stops them holds them
	f.swipe(4, 520, 240, 3)
	if win.FocusedBlockID != chatID {
		t.Fatal("a swipe from the edge did not go back")
	}
}

// TestPhoneBrowserSwipeCloses swipes pages of the phone's browser away, one
// after the other, and then the browser.
func TestPhoneBrowserSwipeCloses(t *testing.T) {
	a, f, _ := newChatFinger(t)
	b := a.subsystems.browser
	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	for _, from := range pageSwipes {
		for _, url := range []string{"https://example.com/first", "https://example.org/second"} {
			if !b.Open(win.FocusedBlockID, localServerID, url) {
				t.Fatal("the page did not open")
			}
			f.frames(6)
		}
		second, first := b.MobilePreview, b.MobilePreviewBack[0]
		if f.tt.HasText("Verify mobile layout") {
			t.Fatal("the chat draws under a page that covers it")
		}
		f.swipe(from.x, from.y, from.dx, 4)
		if b.MobilePreview != first || second == first {
			t.Fatalf("a swipe from %s should show the page before", from.name)
		}
		f.drag(from.x, from.y, 150, 4)
		f.frames(2)
		if !f.tt.HasText("Verify mobile layout") {
			t.Fatalf("the chat does not show beside the page; texts=%v", f.tt.Texts())
		}
		savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "swipe-browser", f.tt)
		f.tt.FingerCancel()
		f.frames(30)
		if b.MobilePreview != first || f.tt.HasText("Verify mobile layout") {
			t.Fatal("a swipe the system took away should leave the page as it was")
		}
		f.swipe(from.x, from.y, from.dx, 4)
		if b.MobilePreview != nil || a.wsCtrl().NavA.PhoneOnSessionList || !f.tt.HasText("Verify mobile layout") {
			t.Fatalf("a swipe from %s should close the browser over its chat; texts=%v", from.name, f.tt.Texts())
		}
	}
}

// TestPhoneOverlaysSwipeAway swipes away what covers a chat: Usage, a video and
// the picture editor, as long as leaving that loses nothing.
func TestPhoneOverlaysSwipeAway(t *testing.T) {
	a, f, _ := newChatFinger(t)
	dir := os.Getenv("KONG_RENDER_DIR")
	stays := func(when string) {
		t.Helper()
		if a.wsCtrl().NavA.PhoneOnSessionList {
			t.Fatalf("%s: the swipe also left the chat", when)
		}
	}
	for _, from := range pageSwipes {
		a.usage.Open = true
		f.frames(30)
		f.drag(from.x, from.y, 150, 4)
		savePhoneSnapshotPNG(t, dir, "swipe-usage", f.tt)
		f.tt.FingerCancel()
		f.frames(30)
		if !a.usage.Open {
			t.Fatal("a swipe the system took away closed Usage")
		}
		f.swipe(from.x, from.y, from.dx, 4)
		if a.usage.Open {
			t.Errorf("a swipe from %s did not close Usage", from.name)
		}
		stays("Usage")

		a.media().OpenVideoPreview(media.VideoPreviewOpenOpts{Path: "/tmp/none.mp4", Title: "none.mp4"})
		f.frames(30)
		f.drag(from.x, from.y, 150, 4)
		savePhoneSnapshotPNG(t, dir, "swipe-video", f.tt)
		f.tt.FingerCancel()
		f.frames(30)
		f.swipe(from.x, from.y, from.dx, 4)
		if a.media().VideoPreview.Open {
			t.Errorf("a swipe from %s did not close the video", from.name)
		}
		stays("video")
	}
	edit := func() *media.EditorState {
		a.media().Editor = media.EditorState{Open: true, WorkingRGBA: image.NewRGBA(image.Rect(0, 0, 400, 300)), Crop: imageeditor.FullNormRect()}
		f.frames(30)
		return &a.media().Editor
	}
	edit()
	f.swipe(130, 480, 230, 4)
	if !a.media().Editor.Open {
		t.Fatal("a drag on the picture closed the editor")
	}
	edit()
	f.drag(6, 420, 150, 4)
	savePhoneSnapshotPNG(t, dir, "swipe-editor", f.tt)
	f.tt.FingerCancel()
	f.frames(30)
	f.swipe(6, 420, 240, 4)
	if a.media().Editor.Open {
		t.Error("a swipe from the edge did not close the editor")
	}
	edit().Rotation = 90
	f.frames(4)
	f.swipe(6, 420, 240, 4)
	if !a.media().Editor.Open {
		t.Error("a swipe dropped a changed picture")
	}
	stays("editor")
}

// pullDown drags the sheet named by the text title down, from its header.
func (f phoneFinger) pullDown(t *testing.T, title, shot string) {
	t.Helper()
	box, ok := f.tt.Find(title)
	if !ok {
		t.Fatalf("no sheet %q; texts=%v", title, f.tt.Texts())
	}
	f.drag(195, box.Y+4, 1, 24)
	f.frames(12) // held still, for the sheet not to be thrown
	f.tt.FingerUp(ui.Point{X: 196, Y: box.Y + 28})
	f.frames(30)
	if _, ok := f.tt.Find(title); !ok {
		t.Fatalf("a short pull closed %q", title)
	}
	f.drag(195, box.Y+4, 2, 90)
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), shot, f.tt)
	f.tt.FingerUp(ui.Point{X: 197, Y: box.Y + 94})
	f.frames(30)
	if _, ok := f.tt.Find(title); !ok {
		return
	}
	f.swipe(195, box.Y+4, 2, 260)
}

// TestPhoneSheetsPullDown closes the dialogs that stand at the bottom of the
// phone by pulling them down.
func TestPhoneSheetsPullDown(t *testing.T) {
	a, f, _ := newChatFinger(t)
	tx := a.tx()
	confirm := &a.chatCtrl().State.MediaModals.OrphanWTConfirm
	*confirm = worktreeui.OrphanConfirm{Open: true, Action: "delete", SessionID: "none", WorktreePath: "/tmp/none"}
	f.frames(30)
	f.pullDown(t, tx.WtOrphanDeleteTitle(), "pull-worktree")
	if confirm.Open {
		t.Error("the worktree's confirmation stays")
	}
	*confirm = worktreeui.OrphanConfirm{Open: true, Action: "archive", SessionID: "none", SessionIDs: []string{"none", "child"}, ChildCount: 1}
	f.frames(30)
	f.pullDown(t, tx.AgentArchiveFamilyTitle(1), "pull-archive")
	if confirm.Open {
		t.Error("the confirmation before archiving stays")
	}

	s := a.settingsCtrl()
	s.Navigate(settingsui.CategoryIndex("scheduled_tasks"))
	s.OpenOnPage()
	f.frames(30)
	s.OpenEditScheduledTaskEditor(localServerID, agentproto.ScheduledTask{ID: "t1", Title: "Night build"})
	f.frames(30)
	f.pullDown(t, tx.SchedTaskEditorEditTitle(), "pull-schedule")
	if s.SchedTasks.EditorUI.EditorOpen {
		t.Error("the editor of a scheduled task stays")
	}
	openDeliveries(f, s)
	f.pullDown(t, tx.SchedTaskDeliveriesTitleFmt("Night build"), "pull-deliveries")
	if s.SchedTasks.DelivUI.DeliveriesOpen {
		t.Error("the deliveries stay")
	}
	if !a.settings.Window.InWindowOpen || a.settings.Nav.ShowCategories {
		t.Error("pulling a sheet down also left the page")
	}
}

// openDeliveries shows two deliveries of a scheduled task.
func openDeliveries(f phoneFinger, s *settingsui.Controller) {
	s.OpenScheduledTaskDeliveries(localServerID, agentproto.ScheduledTask{ID: "t1", Title: "Night build"})
	f.frames(10)
	d := &s.SchedTasks.DelivUI
	d.DeliveriesReqSeq++
	d.DeliveriesLoading, d.DeliveriesErr = false, ""
	at := agentproto.FormatScheduledISO(time.Now().Add(-time.Hour))
	d.Deliveries = []agentproto.ScheduledTaskWebhookDeliverySummary{
		{ID: "d1", TaskID: "t1", Method: "POST", ReceivedAt: at, Outcome: "delivered", BodyBytes: 120},
		{ID: "d2", TaskID: "t1", Method: "PUT", ReceivedAt: at, Outcome: "delivered", BodyBytes: 12},
	}
	f.frames(30)
}

// sheetSwipes are the places on a sheet a swipe may start from.
var sheetSwipes = []struct {
	name     string
	x, y, dx float32
}{{"the middle", 130, 640, 230}, {"the edge", 6, 640, 240}, {"a flick", 60, 620, 120}}

// swipesPart opens a part of a sheet with open, and swipes it aside: first gives
// the way, then goes back to the part it was opened from.
func (f phoneFinger) swipesPart(t *testing.T, name string, open func(), inside, sheet func() bool) {
	t.Helper()
	for _, from := range sheetSwipes {
		open()
		f.frames(30)
		if !inside() {
			t.Fatalf("%s: the part did not open; texts=%v", name, f.tt.Texts())
		}
		f.drag(from.x, from.y, 150, 4)
		savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "part-"+name, f.tt)
		f.tt.FingerCancel()
		f.frames(30)
		if !inside() {
			t.Fatalf("%s: a swipe the system took away went back", name)
		}
		f.swipe(from.x, from.y, from.dx, 4)
		if inside() || !sheet() {
			t.Fatalf("%s: a swipe from %s goes back: %v, and leaves the sheet: %v; texts=%v", name, from.name, !inside(), !sheet(), f.tt.Texts())
		}
	}
}

// TestPhoneSheetPartsSwipeBack swipes back inside a sheet that has more than one
// part.
func TestPhoneSheetPartsSwipeBack(t *testing.T) {
	a, f, _ := newChatFinger(t)
	s := a.settingsCtrl()
	s.Navigate(settingsui.CategoryIndex("scheduled_tasks"))
	s.OpenOnPage()
	f.frames(30)
	openDeliveries(f, s)
	d := &s.SchedTasks.DelivUI
	f.swipesPart(t, "deliveries", func() {
		d.SelectedDeliveryID = "d1"
		d.SelectedDelivery = &agentproto.ScheduledTaskWebhookDelivery{ScheduledTaskWebhookDeliverySummary: d.Deliveries[0], Body: `{"ref": "refs/heads/main"}`, RenderedPrompt: "Build main."}
	}, func() bool { return d.SelectedDeliveryID != "" }, func() bool { return d.DeliveriesOpen })
	if !f.tt.HasText("PUT") {
		t.Errorf("the list is not back; texts=%v", f.tt.Texts())
	}
}

// TestPhoneTaskFilterSwipesBack swipes from the values of a filter to all of
// them.
func TestPhoneTaskFilterSwipesBack(t *testing.T) {
	a, _, _, tx := newPhoneTasksTestApp(t)
	f := newPhoneFinger(a, 844)
	clickNamed(t, f.tt, ui.RoleTab, tx.IssuesTitle())
	settleTasks(f.tt)
	f.frames(30)
	f.tap(t, tx.IssuesFilter())
	in := func() bool { _, ok := f.tt.AccessByRole(ui.RoleButton, tx.NavBack()); return ok }
	f.swipesPart(t, "filter", func() { f.tap(t, tx.IssueStage()) }, in, func() bool { return f.tt.HasText(tx.IssuePriority()) })
}
