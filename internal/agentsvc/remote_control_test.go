//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// allows asks whether a chat may use remote control, as the tool does.
func (w *askWorld) allows(sessionID string, again bool) <-chan error {
	out := make(chan error, 1)
	go func() {
		out <- w.svc.AllowRemoteControl(context.Background(), sessionID, "The firewall asks about the game.", again)
	}()
	return out
}

func (w *askWorld) asked(sessionID string) agentproto.PendingRequest {
	w.t.Helper()
	var open []agentproto.PendingRequest
	waitUntilWake(w.t, 3*time.Second, func() bool {
		open = w.svc.PendingRequests(sessionID)
		return len(open) == 1
	}, "the user was not asked")
	return open[0]
}

func (w *askWorld) says(req agentproto.PendingRequest, action string) {
	w.t.Helper()
	if err := w.svc.RespondRequest(context.Background(), req.SessionID, req.ID, agentproto.RequestDecision{Action: action, HandlerAttribution: "user"}); err != nil {
		w.t.Fatal(err)
	}
}

func got(t *testing.T, what string, ch <-chan error, want error) {
	t.Helper()
	select {
	case err := <-ch:
		if !errors.Is(err, want) {
			t.Fatalf("%s: %v, want %v", what, err, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("%s: still waits", what)
	}
}

func TestRemoteControlIsAskedOnceForAChat(t *testing.T) {
	w := newAskWorld(t)
	chat := w.root("Game")
	helper := w.ask(chat.ID, "Build")
	w.turn(helper)

	// A helper and its chat stop together. One question comes.
	first := w.allows(helper, false)
	card := w.asked(helper)
	if card.Kind != agentproto.PendingRequestPermissions || card.ToolName != agentproto.CtrlMCPToolRemoteControl || card.Reason != "The firewall asks about the game." || !card.OnlyUser {
		t.Fatalf("the card = %+v", card)
	}
	second := w.allows(chat.ID, false)
	time.Sleep(50 * time.Millisecond)
	if n := len(w.svc.PendingRequests(chat.ID)); n != 0 {
		t.Fatalf("the chat asks as well: %d", n)
	}
	w.says(card, "accept")
	got(t, "the helper", first, nil)
	got(t, "the chat", second, nil)

	// The answer holds for the chat and for every helper it starts later.
	late := w.ask(chat.ID, "Test")
	w.turn(late)
	for name, id := range map[string]string{"the chat": chat.ID, "the helper": helper, "a later helper": late} {
		got(t, name, w.allows(id, false), nil)
	}

	// Another chat asks for itself.
	other := w.root("Site")
	again := w.allows(other.ID, false)
	w.says(w.asked(other.ID), "accept")
	got(t, "another chat", again, nil)
}

func TestANoToRemoteControlStays(t *testing.T) {
	w := newAskWorld(t)
	chat := w.root("Game")
	first := w.allows(chat.ID, false)
	w.says(w.asked(chat.ID), "decline")
	got(t, "the first time", first, ErrRemoteControlDeclined)
	got(t, "later", w.allows(chat.ID, false), ErrRemoteControlDeclined)

	// The user changed their mind and told the chat so.
	again := w.allows(chat.ID, true)
	w.says(w.asked(chat.ID), "accept")
	got(t, "asked again", again, nil)
	got(t, "from then on", w.allows(chat.ID, false), nil)
}

func TestOnlyTheUserAllowsRemoteControl(t *testing.T) {
	w := newAskWorld(t)
	lead := w.root("Lead")
	w.mode(lead.ID, agentproto.RuntimeModeFullAccess)
	child := w.ask(lead.ID, "Build")
	w.turn(child)
	w.mode(child, agentproto.RuntimeModeFullAccess)
	w.end(lead.ID, "Started it", "completed")

	waits := w.allows(child, false)
	card := w.asked(child)
	if _, err := w.answer(lead.ID, map[string]any{"session_id": child, "request_id": card.ID, "decision": "allow"}); !errors.Is(err, ErrCapabilityDenied) {
		t.Errorf("the leading chat answered: %v", err)
	}
	if err := w.svc.RespondRequest(AsAgentCall(context.Background()), child, card.ID, agentproto.RequestDecision{Action: "accept"}); !errors.Is(err, ErrCapabilityDenied) {
		t.Errorf("an agent answered with Kong's general tool: %v", err)
	}
	time.Sleep(leadGather + 200*time.Millisecond)
	w.stillAsleep(lead.ID, 1, "a question for the user")
	w.says(card, "accept")
	got(t, "after the user's yes", waits, nil)
}

func TestAnUnansweredRemoteControlQuestionComesBack(t *testing.T) {
	w := newAskWorld(t)
	chat := w.root("Game")
	ctx, stop := context.WithCancel(context.Background())
	out := make(chan error, 1)
	go func() { out <- w.svc.AllowRemoteControl(ctx, chat.ID, "A popup", false) }()
	w.asked(chat.ID)
	stop()
	select {
	case err := <-out:
		if err == nil || errors.Is(err, ErrRemoteControlDeclined) {
			t.Fatalf("a turn that ended = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the question outlived the turn")
	}
	if sess, _, _ := w.svc.store.FindSessionAny(chat.ID); sess.RemoteControl != "" {
		t.Fatalf("saved %q without an answer", sess.RemoteControl)
	}
	waits := w.allows(chat.ID, false)
	w.says(w.asked(chat.ID), "accept")
	got(t, "the next time", waits, nil)
}

func TestABotAsksForRemoteControlToo(t *testing.T) {
	e := &cardEnv{botEnv: newBotEnv(t, nil)}
	e.setMode(t, agentproto.RuntimeModeFullAccess)
	end := e.begin(t, "Install the driver")
	defer end()
	chat := e.bot.ChatSessionID
	allow := func() error {
		return e.svc.AllowRemoteControl(context.Background(), chat, "The installer asks for a permission.", false)
	}
	if err := allow(); err == nil || errors.Is(err, ErrRemoteControlDeclined) {
		t.Fatalf("before an answer: %v", err)
	}
	e.answer(t, e.card(t), agentproto.RequestDecision{Action: "accept", HandlerAttribution: "user"})
	for range 3 {
		if err := allow(); err != nil {
			t.Fatalf("after the yes: %v", err)
		}
	}
}

func TestAComputerPasswordNeverShows(t *testing.T) {
	w := newAskWorld(t)
	chat := w.root("Game")
	type reply struct {
		password string
		err      error
	}
	ask := func(q ComputerPasswordQuestion) <-chan reply {
		out := make(chan reply, 1)
		go func() {
			password, err := w.svc.AskComputerPassword(context.Background(), chat.ID, q)
			out <- reply{password, err}
		}()
		return out
	}
	out := ask(ComputerPasswordQuestion{Computer: "Mini"})
	card := w.asked(chat.ID)
	if len(card.Questions) != 1 || !card.Questions[0].IsSecret || !strings.Contains(card.Questions[0].Question, "Mini") || !card.OnlyUser {
		t.Fatalf("the question = %+v", card)
	}
	if err := w.svc.RespondRequest(context.Background(), chat.ID, card.ID, agentproto.RequestDecision{Action: "accept", Answers: map[string][]string{"password": {" open sesame "}}}); err != nil {
		t.Fatal(err)
	}
	if r := <-out; r.err != nil || r.password != " open sesame " {
		t.Fatalf("got %+v", r)
	}
	history, err := w.svc.ReadThreadHistory(context.Background(), "", ThreadReadRequest{ThreadID: chat.ID, View: "activity"})
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(history); strings.Contains(string(raw), "sesame") {
		t.Errorf("the chat keeps the password: %s", raw)
	}

	out = ask(ComputerPasswordQuestion{Computer: "Mini", Refused: true})
	w.says(w.asked(chat.ID), "cancel")
	if r := <-out; !errors.Is(r.err, ErrNoComputerPassword) {
		t.Fatalf("without an answer: %+v", r)
	}
}

func TestAStepShowsItsPicture(t *testing.T) {
	out := "Done.\n" + agentproto.RemoteControlPictureLine + "/tmp/media/remote-1.jpg"
	for name, c := range map[string]struct {
		item agentproto.TurnItem
		want string
	}{
		"codex":        {agentproto.TurnItem{Kind: "mcp_tool", ToolName: "remote_control", Output: out}, "/tmp/media/remote-1.jpg"},
		"claude":       {agentproto.TurnItem{Kind: "mcp_tool", ToolName: "mcp__kong__remote_control", Output: out}, "/tmp/media/remote-1.jpg"},
		"another tool": {agentproto.TurnItem{Kind: "mcp_tool", ToolName: "remote_exec", Output: out}, ""},
		"no picture":   {agentproto.TurnItem{Kind: "mcp_tool", ToolName: "remote_control", Output: "Refused"}, ""},
	} {
		showRemoteControlPicture(&c.item)
		path := ""
		if len(c.item.Media) == 1 {
			path = c.item.Media[0].Path
		}
		if path != c.want {
			t.Errorf("%s: %q, want %q", name, path, c.want)
		}
	}
}
