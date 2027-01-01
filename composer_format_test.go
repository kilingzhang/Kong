package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

const typedMessage = "Look at **every open task** and write a *short* report with `gh pr list`.\n" +
	"- Read the notes from last week, including everything that people wrote below them, so that nothing is asked twice, by anyone\n" +
	"- 核对**上周**的记录\n" +
	"- [ ] Ask Sam\n" +
	"> Keep it short.\n" +
	"```go\nfmt.Println(\"hello\")\n```\n" +
	"The end"

// sentText is what the last call of method was given as key.
func sentText(gw *FakeGateway, method, key string) string {
	text := ""
	for _, call := range gw.Calls() {
		if call.Method != method {
			continue
		}
		var in map[string]any
		_ = json.Unmarshal(call.Params, &in)
		text, _ = in[key].(string)
	}
	return text
}

func composerFormatApp(t *testing.T) (*app, *FakeGateway, *ui.Tester) {
	t.Helper()
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	gw := a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("ledger", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Reports", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	a.chatCtrl().State.EnsureSessionView(sess.ID).Hydration.Hydrated = true
	a.chatCtrl().State.StatCaches.SkillsByProject[proj.ID] = []agentproto.SkillMeta{{Name: "slides", Description: "Build slide decks", Enabled: true}}
	tt := newTester(t, a)
	tt.Frame()
	focusedPane(a).CompFocus.ComposerHandle.Focus()
	tt.Frame()
	tt.Frame()
	return a, gw, tt.Tester
}

// TestTheMessageBoxFormatsWhatIsTyped types a message with Markdown in the box
// of a chat: a list goes on, a box can be ticked, a skill stays the chip it is,
// and what is sent is what was typed.
func TestTheMessageBoxFormatsWhatIsTyped(t *testing.T) {
	a, gw, tt := composerFormatApp(t)
	gw.Handle("agent.turn.start", func(context.Context, string, json.RawMessage) (any, error) {
		return map[string]any{"turn_id": "t1"}, nil
	})
	pv := focusedPane(a)
	draft := func(want string) {
		t.Helper()
		tt.Frame()
		if pv.Draft != want {
			t.Fatalf("the box holds %q, want %q", pv.Draft, want)
		}
	}

	tt.Type("- **one**")
	tt.Key(ui.Shift, ui.KeyEnter)
	draft("- **one**\n- ")
	// The dot goes as one, and comes back as one.
	tt.Key(0, ui.KeyBackspace)
	draft("- **one**\n")
	tt.Key(ui.Cmd, ui.KeyZ)
	draft("- **one**\n- ")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	draft("")

	tt.Type(typedMessage)
	draft(typedMessage)
	tt.Frame()
	snapshotBothSchemes(t, a, tt, "ink-chat")

	// The panel of the code stands out beside the text.
	field, ok := tt.AccessByRole(ui.RoleTextField, a.msg().AgentComposerPlaceholder())
	if !ok {
		t.Fatal("no message box")
	}
	img, beside := tt.Image(), 0
	x := int(field.Bounds.X) - 4
	card := img.RGBAAt(x, int(field.Bounds.Y)+1)
	for y := int(field.Bounds.Y) + 1; y < int(field.Bounds.Y+field.Bounds.H); y++ {
		if img.RGBAAt(x, y) != card {
			beside++
		}
	}
	if beside < 30 {
		t.Errorf("the panel of the code shows on %d points beside the text", beside)
	}

	// A click ticks the box of the item, and the caret stays at the end.
	tick, ok := tt.AccessByRole(ui.RoleCheckBox, "Ask Sam")
	if !ok {
		t.Fatal("no box to tick in the message")
	}
	tt.ClickAt(tick.Bounds.X+tick.Bounds.W/2, tick.Bounds.Y+tick.Bounds.H/2)
	draft(strings.Replace(typedMessage, "[ ]", "[x]", 1))
	tt.Type("!")
	draft(strings.Replace(typedMessage, "[ ]", "[x]", 1) + "!")

	// A skill among the words is a chip still.
	pv.Draft = "$slides **plan** the deck\n- one"
	tt.Frame()
	tt.Frame()
	if n := len(pv.ComposerChips.Rects); n != 1 {
		t.Fatalf("%d chips beside formatted words", n)
	}
	snapshotBothSchemes(t, a, tt, "ink-chat-skill")

	// While an input method composes, nothing is sent and nothing is lost.
	pv.Draft = "看**重点**"
	tt.Frame()
	pv.CompFocus.ComposerHandle.Focus()
	tt.Key(ui.Cmd, ui.KeyDown)
	tt.Compose("ni hao", 6)
	tt.Frame()
	draft("看**重点**")
	tt.Compose("", 0)
	tt.Type("你好")
	draft("看**重点**你好")

	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(typedMessage)
	draft(typedMessage)
	tt.Key(0, ui.KeyEnter)
	for range 200 {
		tt.Frame()
		if gw.CallCount("agent.turn.start") > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := sentText(gw, "agent.turn.start", "prompt"); got != typedMessage {
		t.Fatalf("it sent %q, want %q", got, typedMessage)
	}
	draft("")
}

// TestTheMessageBoxStaysAsHigh: with much code the box is told how high its text
// is, and that is as high as it finds itself.
func TestTheMessageBoxStaysAsHigh(t *testing.T) {
	a, _, tt := composerFormatApp(t)
	pv := focusedPane(a)
	high := func(code int) float32 {
		pv.Draft = "- a\n- b\n`" + strings.Repeat("x", code) + "`\nthe end"
		for range 3 {
			tt.Frame()
		}
		field, ok := tt.AccessByRole(ui.RoleTextField, a.msg().AgentComposerPlaceholder())
		if !ok {
			t.Fatal("no message box")
		}
		return field.Bounds.H
	}
	if few, many := high(20), high(45); few < 60 || few != many {
		t.Fatalf("four lines are %g high with little code and %g with much", few, many)
	}
}

func TestTheMessageBoxOfAPhoneFormats(t *testing.T) {
	a, _, _, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Scheme = 1
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	tt := newPhoneTester(a, 393, 852)
	pv.Draft = "看**重点** and `code`"
	tt.Frame()
	tt.Frame()
	snapshotBothSchemes(t, a, tt, "ink-phone-rest")
	pv.Draft = ""
	tt.Frame()
	if err := tt.Click(a.msg().AgentComposerPlaceholder()); err != nil {
		t.Fatal(err)
	}
	advanceAndFrame(tt, 24*time.Millisecond, 14)
	tt.Type("- one")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if pv.Draft != "- one\n- " {
		t.Fatalf("Return on a phone left %q", pv.Draft)
	}
	tt.Type(strings.TrimPrefix(typedMessage, "Look at "))
	advanceAndFrame(tt, 24*time.Millisecond, 14)
	snapshotBothSchemes(t, a, tt, "ink-phone-open")
}

func TestTheMessageBoxOfANewChatFormats(t *testing.T) {
	a, _, tt := composerFormatApp(t)
	a.chatCtrl().BindActivePaneToSession("")
	pv := focusedPane(a)
	pv.Draft = typedMessage
	for range 4 {
		tt.Frame()
	}
	snapshotBothSchemes(t, a, tt, "ink-new-chat")
}

// TestTheMessageBoxOfAHiveFormats does the same in a hive, where a name after an
// @ still opens the card.
func TestTheMessageBoxOfAHiveFormats(t *testing.T) {
	rt := newRoomUITest(t, 1280, 860)
	rt.gw.Handle("agent.room.say", func(context.Context, string, json.RawMessage) (any, error) { return map[string]any{}, nil })
	r, records := rt.workingRoom()
	for i := range r.Tasks {
		if r.Tasks[i].State == agentproto.RoomTaskAsking {
			r.Tasks[i].State, r.Tasks[i].Question = agentproto.RoomTaskDoing, ""
		}
	}
	rt.put(r, records)
	rt.a.openRoom(r.ID)
	rt.settle()
	if err := rt.tt.Click(rt.a.msg().RoomComposerLabel()); err != nil {
		t.Fatal(err)
	}
	rt.settle()
	rt.tt.Type("-")
	rt.tt.Frame()
	rt.tt.Type("**one**")
	rt.tt.Key(ui.Shift, ui.KeyEnter)
	rt.settle()
	if got := rt.composed(); got != "- **one**\n- " {
		t.Fatalf("the list goes on as %q", got)
	}
	rt.tt.Type("ask @ly")
	rt.settle()
	if !rt.inView("Lyra") {
		t.Fatal("an @ in a list offers nobody")
	}
	rt.tt.Key(0, ui.KeyEnter)
	rt.settle()
	if got := rt.composed(); got != "- **one**\n- ask @Lyra " {
		t.Fatalf("a pick left %q", got)
	}
	rt.tt.Key(ui.Cmd, ui.KeyA)
	rt.tt.Type(typedMessage)
	rt.settle()
	rt.snapshot("ink")
	rt.tt.SetDark(true)
	rt.settle()
	rt.snapshot("ink-dark")
	rt.tt.SetDark(false)
	rt.tt.Key(0, ui.KeyEnter)
	for range 200 {
		rt.tt.Frame()
		if rt.gw.CallCount("agent.room.say") > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := sentText(rt.gw, "agent.room.say", "text"); got != typedMessage {
		t.Fatalf("it sent %q, want %q", got, typedMessage)
	}
	if got := rt.composed(); got != "" {
		t.Fatalf("after sending the box holds %q", got)
	}
}
