//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"testing"

	"kong/internal/agentproto"
)

// TestBotWorkHasTheBotsMode: a bot has one mode, its chat's, and the work it
// runs follows it, whatever the work asks for and whoever changes it.
func TestBotWorkHasTheBotsMode(t *testing.T) {
	e := newCardEnv(t)
	mode := func(id string) string {
		t.Helper()
		sess, _, ok := e.svc.store.FindSession(id)
		if !ok {
			t.Fatalf("no session %s", id)
		}
		return sess.RuntimeMode
	}
	if got := e.view(t, e.bot.ID).RuntimeMode; got != agentproto.RuntimeModeWorkspaceWrite {
		t.Fatalf("the bot shows mode %q", got)
	}
	end := e.begin(t, "Build")
	work, endWork := e.startWork(t, "Build")
	endWork()
	end()
	if got := mode(work); got != agentproto.RuntimeModeWorkspaceWrite {
		t.Fatalf("new work runs in mode %q", got)
	}

	// Changed in the bot's dialog.
	e.setMode(t, agentproto.RuntimeModeReadOnly)
	if mode(e.bot.ChatSessionID) != agentproto.RuntimeModeReadOnly || mode(work) != agentproto.RuntimeModeReadOnly {
		t.Fatalf("chat %q, work %q", mode(e.bot.ChatSessionID), mode(work))
	}
	// Changed in the chat, as for any session.
	chat := e.chat(t)
	if _, _, err := e.svc.SetSessionSelectionFull(chat.ID, agentproto.SessionSelectionUpdate{RuntimeMode: agentproto.RuntimeModeAuto}); err != nil {
		t.Fatal(err)
	}
	if got := mode(work); got != agentproto.RuntimeModeAuto {
		t.Fatalf("work runs in mode %q", got)
	}

	// No bot raises its own mode.
	if _, err := e.svc.HandleSessionUpdateMCP(context.Background(), chat.ID, json.RawMessage(`{"session_id":"`+work+`","runtime_mode":"full-access"}`)); err == nil || mode(work) != agentproto.RuntimeModeAuto {
		t.Fatalf("session_update = %v, work runs in mode %q", err, mode(work))
	}
	for _, bad := range []string{"", "sometimes", agentproto.RuntimeModeReviewed} {
		if _, err := e.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: e.bot.ID, RuntimeMode: &bad}); err == nil {
			t.Fatalf("a bot took mode %q", bad)
		}
	}
}

// TestBotModeChangedDuringATurnStays: a turn that started before the change
// does not put the old mode back.
func TestBotModeChangedDuringATurnStays(t *testing.T) {
	e := newCardEnv(t)
	chat := e.chat(t)
	e.driver.push(botTurnStep{reply: "Done.", during: func(string) {
		e.setMode(t, agentproto.RuntimeModeReadOnly)
	}})
	e.begin(t, "Build")()
	if got := e.chat(t).RuntimeMode; got != agentproto.RuntimeModeReadOnly {
		t.Fatalf("after the turn the mode is %q", got)
	}
	if got := chat.RuntimeModeFor(agentproto.RuntimeModeFullAccess); got != agentproto.RuntimeModeWorkspaceWrite {
		t.Fatalf("a turn asked for more and got %q", got)
	}
}

// TestBotAsksOnAComputerThatIsNotFree: on a computer the user does not let bots
// use by themselves, the engine asks Kong before it acts, whatever the mode.
// The bot's mode stays what it was.
func TestBotAsksOnAComputerThatIsNotFree(t *testing.T) {
	e := &cardEnv{botEnv: newBotEnv(t, nil)}
	(&otherComputers{}).install(e.svc)
	runsIn := func() string {
		t.Helper()
		e.driver.mu.Lock()
		defer e.driver.mu.Unlock()
		return e.driver.opened[len(e.driver.opened)-1].RuntimeMode
	}
	e.begin(t, "Look around")()
	if got := runsIn(); got != agentproto.RuntimeModeFullAccess {
		t.Fatalf("on a free computer the engine runs in mode %q", got)
	}
	if _, err := e.svc.SetBotComputerAccess(agentproto.BotsAsk); err != nil {
		t.Fatal(err)
	}
	e.begin(t, "Look again")()
	if got := runsIn(); got != agentproto.RuntimeModeReviewed {
		t.Fatalf("on a computer to ask about, the engine runs in mode %q", got)
	}
	if got := e.chat(t).RuntimeMode; got != agentproto.RuntimeModeFullAccess {
		t.Fatalf("the bot's mode became %q", got)
	}
	if _, err := e.svc.SetBotComputerAccess(agentproto.BotsFree); err != nil {
		t.Fatal(err)
	}
	e.begin(t, "And again")()
	if got := runsIn(); got != agentproto.RuntimeModeFullAccess {
		t.Fatalf("free again, the engine runs in mode %q", got)
	}
}

// TestBotSessionsLeaveKongsReview moves what an older Kong ran under its own
// Auto Review to a mode.
func TestBotSessionsLeaveKongsReview(t *testing.T) {
	for _, tc := range []struct{ meta, mode string }{
		{`{}`, agentproto.RuntimeModeFullAccess},
		{`{"review":{"on":false}}`, agentproto.RuntimeModeFullAccess},
		{`{"review":{"on":true}}`, agentproto.RuntimeModeAuto},
	} {
		e := newBotEnv(t, nil)
		e.svc.setBotSessionMode(e.bot.ChatSessionID, agentproto.RuntimeModeReviewed)
		e.svc.leaveReviewedMode(tc.meta)
		if got := e.chat(t).RuntimeMode; got != tc.mode {
			t.Errorf("with %s the bot is in mode %q, want %q", tc.meta, got, tc.mode)
		}
	}
}
