//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
)

// servesNewBots lets the fake server make Bots, and returns what was asked.
func servesNewBots(a *app, gw *FakeGateway) *[]agentproto.BotUpsertInput {
	var asked []agentproto.BotUpsertInput
	gw.Handle("agent.bots.upsert", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.BotUpsertInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		asked = append(asked, in)
		made := testBot("b9", *in.Name, 9, func(v *agentproto.BotView) { v.Primary = in.Primary })
		var list []agentproto.BotView
		for _, e := range a.bots().All() {
			list = append(list, e.BotView)
		}
		seedPhoneBots(a, gw, append(list, made)...)
		return made, nil
	})
	return &asked
}

// TestDesktopFirstStart meets the main Bot: the Bots side opens on its hello,
// and the Bot is made only once the user is happy with it.
func TestDesktopFirstStart(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedPhoneBots(a, gw)
	asked := servesNewBots(a, gw)
	tt.Frame()
	a.showSide(true)
	for range 4 {
		tt.Frame()
	}
	if !tt.HasText(tx.BotsMeetMainHello()) || !tt.HasText(tx.BotsMeetMainAsk()) {
		t.Fatalf("the main Bot does not say hello; texts=%v", tt.Texts())
	}
	if len(*asked) != 0 {
		t.Fatalf("a Bot was made before the user agreed: %+v", *asked)
	}
	clickNamed(t, tt, ui.RoleButton, tx.BotsMeetDone())
	for range 6 {
		tt.Frame()
	}
	if len(*asked) != 1 || !(*asked)[0].Primary || *(*asked)[0].Name != tx.BotsAssistantName() {
		t.Fatalf("asked = %+v", *asked)
	}
	if got := a.wsCtrl().EnsureLayout().BotChatBlock().SessionID; got != "chat-b9" {
		t.Fatalf("the chat of the new Bot should show, got %q", got)
	}
	if !tt.HasText(tx.BotsMessagePlaceholder(tx.BotsAssistantName())) {
		t.Fatalf("no way to write to it; texts=%v", tt.Texts())
	}
}

// TestDesktopSides turns between Bots and Sessions. Each side keeps its place.
func TestDesktopSides(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedPhoneBots(a, gw, testAssistant(), testBot("b2", "Triage", 2, nil))
	tt.Frame()
	tt.Frame()
	a.chatCtrl().BindWorkspaceSession("sess-1", "")
	for range 4 {
		tt.Frame()
	}
	side := func() string {
		t.Helper()
		wl := a.wsCtrl().EnsureLayout()
		if wl.InBots() {
			return "bots " + wl.BotChatBlock().SessionID
		}
		return "sessions " + phoneFocusedChatSession(a)
	}
	turn := func(name string) {
		t.Helper()
		clickNamed(t, tt, ui.RoleRadio, name)
		for range 4 {
			tt.Frame()
		}
	}
	if got := side(); got != "sessions sess-1" {
		t.Fatalf("started at %q", got)
	}
	turn(tx.BotsTitle())
	if got := side(); got != "bots chat-b1" || tt.HasText("Fix the release script") {
		t.Fatalf("on the Bots side: %q, texts=%v", got, tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, "Triage")
	turn(tx.BotsSideSessions())
	if got := side(); got != "sessions sess-1" || !tt.HasText("Fix the release script") {
		t.Fatalf("back in Sessions: %q, texts=%v", got, tt.Texts())
	}
	turn(tx.BotsTitle())
	if got := side(); got != "bots chat-b2" {
		t.Fatalf("back on the Bots side: %q", got)
	}
	// The next start opens where the user was.
	if got := prefs.DevicePreferencesFrom(a.prefs).Interface.StartSide; got != kit.WindowKindBots {
		t.Fatalf("remembered side = %q", got)
	}
	a.layout = nil
	a.openLastSide()
	tt.Frame()
	tt.Frame()
	if got := side(); got != "bots chat-b1" {
		t.Fatalf("after a restart: %q", got)
	}

	// The shortcut for the side panel opens the Bot's own.
	h := &shortcutsHost{a: a}
	for _, open := range []bool{true, false} {
		if !h.ToggleRightPanel() {
			t.Fatal("the shortcut does nothing")
		}
		tt.Frame()
		tt.Frame()
		if tt.HasText(tx.BotsNotifications()) != open {
			t.Fatalf("the profile should be open: %v; texts=%v", open, tt.Texts())
		}
	}
}

// TestMobileBotsTab follows the phone from the list into a chat, its profile,
// and back, and to a new Bot.
func TestMobileBotsTab(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	seedPhoneBots(a, gw, testAssistant(), testBot("b2", "Triage", 2, func(v *agentproto.BotView) { v.LatestText = "Three new issues." }))
	openPhoneBotsTab(t, a, tt)
	if !tt.HasText("Assistant") || !tt.HasText("Three new issues.") {
		t.Fatalf("texts=%v", tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, "Triage")
	for range 6 {
		tt.Frame()
	}
	if got := phoneFocusedChatSession(a); got != "chat-b2" || !tt.HasText(tx.BotsMessagePlaceholder("Triage")) {
		t.Fatalf("chat = %q, texts=%v", got, tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, "Triage")
	if !tt.HasText(tx.BotsNotifications()) {
		t.Fatalf("the name should open the profile; texts=%v", tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, tx.BotsProfileClose())

	a.wsCtrl().NavA.PhoneOnSessionList = true
	for range 4 {
		tt.Frame()
	}
	clickNamed(t, tt, ui.RoleButton, tx.BotsNewBot())
	for range 6 {
		tt.Frame()
	}
	if !tt.HasText(tx.BotsMeetHello()) {
		t.Fatalf("a new Bot should say hello; texts=%v", tt.Texts())
	}
}
