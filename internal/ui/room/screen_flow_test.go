package room

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func TestConversationStaysAtItsEndAndHoldsStillAboveIt(t *testing.T) {
	x := openPane(t, "long")
	x.shows("A long message goes on")
	x.comes("long", say("m3", "Right at the end.", ""))
	x.settle()
	x.shows("Right at the end.")
	x.hides(tx.AgentJumpToLatest(), "1 new")

	// Away from the end nothing moves, and the pill counts what came in.
	middle := ui.Point{X: 450, Y: 300}
	for range 12 {
		x.Scroll(middle, 0, -200)
	}
	x.settle()
	x.hides("Right at the end.")
	at, ok := x.Find("Message 27 says something about the work, and why it is done that way.")
	if !ok {
		t.Fatalf("not in the middle of the conversation: %q", x.Texts())
	}
	x.comes("long", say("m3", "One more word.", ""))
	x.comes("long", say("m2", "And another one.", ""))
	x.settle()
	if now, _ := x.Find("Message 27 says something about the work, and why it is done that way."); now != at {
		t.Errorf("the message moved from %v to %v as others came in", at, now)
	}
	x.shows("2 new")
	x.hides("And another one.")
	x.click(tx.AgentJumpToLatest())
	x.settle()
	x.shows("And another one.")
	x.hides("2 new")
}

func TestSayingSomethingShowsItAtOnceAndOnce(t *testing.T) {
	x := openPane(t, "working")
	x.click(tx.RoomComposerLabel())
	x.Type("Thanks, go on")
	x.Key(0, ui.KeyEnter)
	x.Frame()
	if n := x.times("Thanks, go on"); n != 1 {
		t.Fatalf("the message shows %d times before the computer has it, want once in the conversation: %q", n, x.Texts())
	}
	x.rooms.run()
	if want := []string{"say text=Thanks, go on"}; !slices.Equal(x.rooms.calls, want) {
		t.Errorf("calls = %q, want %q", x.rooms.calls, want)
	}
	x.comes("working", say(agentproto.RoomAuthorPerson, "Thanks, go on", ""))
	x.settle()
	if n := x.times("Thanks, go on"); n != 1 {
		t.Errorf("the message shows %d times once the computer has it: %q", n, x.Texts())
	}

	// What does not get there goes back into the message box.
	x.rooms.fails = errors.New("not in reach")
	x.Type("Are you there?")
	x.Key(0, ui.KeyEnter)
	x.settle()
	if got := x.ctrl.pane("b1", "room-working").composer.draft; got != "Are you there?" {
		t.Errorf("the message box has %q after the message failed", got)
	}
	if len(x.host.log) != 1 || !strings.Contains(x.host.log[0], "not in reach") {
		t.Errorf("told the person %q", x.host.log)
	}
}

// times is how many texts on screen are exactly s.
func (x *screen) times(s string) int {
	n := 0
	for _, text := range x.Texts() {
		if text == s {
			n++
		}
	}
	return n
}

func TestAtSignPicksAMember(t *testing.T) {
	x := openPane(t, "working")
	x.click(tx.RoomComposerLabel())
	draft := func() string { return x.ctrl.pane("b1", "room-working").composer.draft }
	x.Type("Look at this @ly")
	x.settle()
	x.Key(0, ui.KeyEnter)
	x.settle()
	if draft() != "Look at this @Lyra " {
		t.Fatalf("the message box has %q", draft())
	}
	x.Type("please")
	if draft() != "Look at this @Lyra please" {
		t.Errorf("typing goes on as %q", draft())
	}
	x.Key(0, ui.KeyEnter)
	x.settle()
	if want := "say to=m2 text=Look at this @Lyra please"; !slices.Contains(x.rooms.calls, want) {
		t.Errorf("calls = %q, want %q", x.rooms.calls, want)
	}
}

func TestQuestionsCloseWithoutDoingAnything(t *testing.T) {
	x := openPane(t, "working")
	st := x.ctrl.pane("b1", "room-working")
	st.confirmEnd = true
	x.settle()
	x.shows(tx.RoomEndTitle())
	x.click(tx.RoomCancel())
	x.settle()
	x.hides(tx.RoomEndTitle())

	st.confirmRemove = removing{open: true, member: "m3"}
	x.settle()
	x.shows(tx.RoomRemoveTitleFmt("Orin"))
	x.click(tx.RoomCancel())
	x.settle()
	x.hides(tx.RoomRemoveTitleFmt("Orin"))
	if len(x.rooms.calls) != 0 {
		t.Errorf("calls = %q after two times no", x.rooms.calls)
	}
}

func TestDetailsFollowTheHive(t *testing.T) {
	x := open(t, 1180, 1400, func(ctrl *Controller, th *ui.Theme, p kit.Palette) {
		ctrl.Render(Args{Theme: th, Palette: p, Tx: tx, BlockID: "b1", RoomKey: "room-working", PaneW: live.Just(float32(1180))})
	}, "working")
	x.ctrl.pane("b1", "room-working").shown.details = true
	x.settle()
	x.shows("Write the tests", "Tasks · 1 of 4 done", "golint ./...")

	// A task opens in place, and follows what becomes of it.
	x.click("Write the tests")
	x.settle()
	x.shows(tx.RoomViewInRoom())
	x.comes("working", task("m2", "t4", agentproto.RoomTaskTake, agentproto.RoomTaskChange{Member: "m2"}))
	x.comes("working", task("m2", "t4", agentproto.RoomTaskFinish, agentproto.RoomTaskChange{Result: "Twelve tests, all fine."}))
	x.settle()
	x.shows("Tasks · 2 of 4 done", "Twelve tests, all fine.")

	x.click(tx.RoomAddTask())
	x.Type("Tell the bank")
	x.Key(0, ui.KeyEnter)
	x.settle()
	if want := "task action=add"; !slices.Contains(x.rooms.calls, want) {
		t.Errorf("calls = %q, want %q", x.rooms.calls, want)
	}

	// A member's line leads to its work, and back.
	x.panel("Orin")
	x.shows(tx.RoomOpenFullChat())
	x.click(tx.RoomOpenFullChat())
	if want := []string{"open s3"}; !slices.Equal(x.host.log, want) {
		t.Errorf("opened %q, want %q", x.host.log, want)
	}
	x.panel(tx.RoomDetails())
	x.shows("Tasks · 2 of 4 done")
	x.hides(tx.RoomOpenFullChat())
}

// panel clicks the button name in the details, not one in the conversation.
func (x *screen) panel(name string) {
	x.t.Helper()
	for _, a := range x.AccessAll() {
		if a.Role == ui.RoleButton && a.Name == name && a.Bounds.X > 860 {
			x.ClickAt(ui.Point{X: a.Bounds.X + a.Bounds.W/2, Y: a.Bounds.Y + a.Bounds.H/2})
			x.settle()
			return
		}
	}
	x.t.Fatalf("no button %q in the details; on screen: %q", name, x.Texts())
}

func TestMinutesGoOnWithoutNews(t *testing.T) {
	x := openPane(t, "working")
	x.shows("7 min")
	for range 3 {
		x.pass(time.Minute)
	}
	x.Frame()
	x.shows("10 min")
	x.hides("7 min")
}

func TestHivePaneLetsGoOfARoomThatIsGone(t *testing.T) {
	x := openPane(t, "working")
	delete(x.rooms.rooms, "room-working")
	x.host.rooms.HandleServerEvent("local", []byte(`{"id":"room-working","state":"deleted"}`))
	x.settle()
	x.shows(tx.RoomMissingDesc())
	x.hides("Good. Please round to cents.")
}

// startScreen is a message box that starts a hive.
func startScreen(t *testing.T) (*screen, kit.HivePlace) {
	at := kit.HivePlace{BlockID: "b1", ProjectID: "proj"}
	x := open(t, 760, 640, func(ctrl *Controller, th *ui.Theme, p kit.Palette) {
		box := kit.HiveBox{Palette: p, Surface: kit.AgentSurfaces(1, th, p), Tx: tx, BlockID: "b1", Place: live.Just(at), Height: 28}
		ui.Column().Style(s.Width(s.Fill), s.Padding(300, 20, 20, 20)).Children(func() {
			ctrl.RenderHiveTeam(box)
			ui.Row().Children(func() { ctrl.RenderHiveWays(box) })
		})
	})
	x.hides(tx.RoomModeSplit())
	if !x.ctrl.StartHive(at, "", false) {
		t.Fatal("no hive starts there")
	}
	x.settle()
	return x, at
}

// The card to add somebody asks every other computer once which agents it has,
// however much changes while it is open: an answer is a change too.
func TestAddCardAsksAComputerOnce(t *testing.T) {
	x, _ := startScreen(t)
	x.host.loads = nil
	x.click(tx.RoomStartAdd())
	asked := len(x.host.loads)
	for range 5 {
		live.Changed()
		x.settle()
	}
	if asked == 0 || len(x.host.loads) != asked {
		t.Errorf("asked %d times at first, then %q", asked, x.host.loads)
	}
}

func TestTeamOfANewHive(t *testing.T) {
	x, at := startScreen(t)
	names := func() (out []string) {
		for _, d := range x.ctrl.startAt(at).team {
			out = append(out, d.name)
		}
		return out
	}
	was := names()
	if len(was) != 2 {
		t.Fatalf("the hive starts with %q, want both agents that are signed in", was)
	}
	x.shows(was...)

	// One more comes in from the card, in sight at once.
	x.click(tx.RoomStartAdd())
	x.settle()
	x.shows(tx.RoomStartAddHint(), tx.RoomStartSignedOut())
	x.click("Claude")
	x.settle()
	if len(names()) != 3 {
		t.Fatalf("the team is %q after one more", names())
	}
	x.shows(names()...)
	x.hides(tx.RoomStartAddHint())

	// Its card changes where it runs, and the row says what is wrong there.
	x.click(names()[2])
	x.settle()
	x.click("Mini")
	x.settle()
	x.shows("Mini · File access is off", tx.RunElsewhereSetUp())
	if x.ctrl.HiveCanStart(tx, at) {
		t.Error("the hive can start with a member that cannot work")
	}
	x.Key(0, ui.KeyEscape)
	x.settle()
	third := names()[2]
	x.click(tx.RoomStartLeaveFmt(third))
	x.settle()
	x.hides(third, "Mini · File access is off")
	x.shows(was...)
	if !x.ctrl.HiveCanStart(tx, at) {
		t.Error("the hive cannot start without it")
	}

	// With too few left the row goes, and keeps them for the next time.
	x.click(tx.RoomStartLeaveFmt(was[1]))
	x.settle()
	x.hides(was...)
	x.ctrl.StartHive(at, "", false)
	x.settle()
	x.shows(was...)
}

func TestHowAHiveWorks(t *testing.T) {
	x, at := startScreen(t)
	x.shows(tx.RoomModeSplit())
	x.click(tx.RoomModeSplit())
	x.settle()
	x.click(tx.RoomModeEach())
	x.settle()
	if st := x.ctrl.startAt(at); !st.each {
		t.Error("they do not answer each alone")
	}
	x.hides(tx.RoomFilesLabel())
	if x.HivePlaceholder(at) != tx.RoomStartEachPlaceholder() {
		t.Error("the message box still asks for one job")
	}
	x.Key(0, ui.KeyEscape)
	x.settle()
	x.click(tx.RoomKeepGoingLabel())
	if st := x.ctrl.startAt(at); !st.keepGoing {
		t.Error("the hive does not go on until it is done")
	}
}

func (x *screen) HivePlaceholder(at kit.HivePlace) string { return x.ctrl.HivePlaceholder(tx, at) }

func TestWakeRowOpensToTheWholeLine(t *testing.T) {
	long := strings.Repeat("It has other dates in it and I am not sure which is right. ", 6)
	x := open(t, 520, 300, func(ctrl *Controller, th *ui.Theme, p kit.Palette) {
		ctrl.RenderWakeRow(WakeRowArgs{Palette: p, Tones: kit.AgentChatTones(1, th, p), Tx: tx, SessionID: "s2", Key: "k",
			Detail: agentproto.RoomWakeNote{From: "Jade", Text: long}.Detail(), Time: live.Just("10:20"), AtMs: live.Just(testNow.UnixMilli())})
	}, "working")
	x.hides(tx.RoomViewInRoom())
	x.click("Jade")
	x.settle()
	x.shows(tx.RoomViewInRoom())
	x.click("Jade")
	x.settle()
	x.hides(tx.RoomViewInRoom())
}

func TestBotCardFollowsItsHive(t *testing.T) {
	x := open(t, 560, 420, func(ctrl *Controller, th *ui.Theme, p kit.Palette) {
		ctrl.RenderBotCard(BotCardArgs{Theme: th, Palette: p, Tones: kit.AgentChatTones(1, th, p), Tx: tx, RoomKey: "room-bot", Title: "A room", FontSize: live.Just(float32(14))})
	}, "bot")
	x.shows("Ledger import", "Lyra", "1 of 4 done")
	for i, id := range []string{"t2", "t4"} {
		m := fmt.Sprintf("m%d", 3-i)
		if id != "t2" {
			x.comes("bot", task(m, id, agentproto.RoomTaskTake, agentproto.RoomTaskChange{Member: m}))
		}
		x.comes("bot", task(m, id, agentproto.RoomTaskFinish, agentproto.RoomTaskChange{Result: "Done."}))
	}
	x.settle()
	x.shows("3 of 4 done")
}
