//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/apphub"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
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
	a.showSide(kit.WindowKindBots)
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
		clickNamed(t, tt, ui.RoleTab, name)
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
	turn(tx.MobileTabSessions())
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

	// Going back leaves nothing of it in the list, and the next one is new.
	if err := tt.Click(tx.BotsFieldName()); err != nil {
		t.Fatal(err)
	}
	tt.Type("Scout")
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	for range 6 {
		tt.Frame()
	}
	if tt.HasText("Scout") || tt.HasText(tx.BotsSayHello()) {
		t.Fatalf("a Bot that is not saved should not be in the list; texts=%v", tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, tx.BotsNewBot())
	for range 6 {
		tt.Frame()
	}
	if name, ok := tt.AccessByRole(ui.RoleTextField, tx.BotsFieldName()); !ok || name.Value != "" {
		t.Fatalf("the next new Bot should start without a name; field=%+v", name)
	}
}

// TestPhoneConnectApps goes from the phone's Bots tab to Connect apps and the
// page of an app.
func TestPhoneConnectApps(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	gw.Handle("agent.apps.list", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.BotAppListResult{Catalog: apphub.Catalog()}, nil
	})
	seedPhoneBots(a, gw, testAssistant())
	openPhoneBotsTab(t, a, tt)
	settle := func() {
		for range 6 {
			tt.Frame()
		}
	}
	settle()
	if !tt.HasText(tx.BotsAppsHint()) {
		t.Fatalf("the list should end with Connect apps; texts=%v", tt.Texts())
	}
	snapshotBothSchemes(t, a, tt, "scene-phone-13-bots")
	clickNamed(t, tt, ui.RoleButton, tx.BotsApps())
	settle()
	if !tt.HasText("Notion") {
		t.Fatalf("Connect apps should list the apps; texts=%v", tt.Texts())
	}
	snapshotBothSchemes(t, a, tt, "scene-phone-13-apps")
	if err := tt.Click(tx.BotsAppsSearch()); err != nil {
		t.Fatal(err)
	}
	tt.Type("linear")
	settle()
	clickNamed(t, tt, ui.RoleButton, "Linear")
	settle()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.BotsAppsConnect()); !ok {
		t.Fatalf("an app's page should have Connect; texts=%v", tt.Texts())
	}
	snapshotBothSchemes(t, a, tt, "scene-phone-13-app")

	for _, e := range apphub.Catalog() {
		if locales.In("zh-Hans").AppAbout(e.ID, "") == "" {
			t.Errorf("%s is described in English only", e.Name)
		}
	}
}

// TestPhoneNewSessionAfterABotsChat starts a session from the phone's home
// right after a Bot's chat. It opens on a page of its own, and the Bot's chat
// stays as it was.
func TestPhoneNewSessionAfterABotsChat(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	gw.Handle("provider.status", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.BuildCodexProviderStatusSnapshot(agentproto.DaemonStatus{
			Running: true, CodexPath: "/usr/local/bin/codex", Account: agentproto.AccountStatus{SignedIn: true},
		}), nil
	})
	seedPhoneBots(a, gw, testAssistant())
	openPhoneBotsTab(t, a, tt)
	settle := func() {
		for range 6 {
			tt.Frame()
		}
	}
	wl := a.wsCtrl().EnsureLayout()
	a.openBotChat("chat-b1")
	settle()
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	settle()
	if a.wsCtrl().PhoneShell.Tab != kit.PhoneTabBots || !wl.InBots() {
		t.Fatalf("coming back from a Bot shows the Bots tab: tab=%v", a.wsCtrl().PhoneShell.Tab)
	}

	opensSession := func(how string) {
		t.Helper()
		settle()
		blk := a.chatCtrl().PrimaryChatBlockInWindow(wl.ActiveWindow())
		if wl.InBots() || blk == nil || blk.SessionID != "" || a.wsCtrl().NavA.PhoneOnSessionList {
			t.Fatalf("%s: a new session should open on its own page: bots=%v block=%+v texts=%v", how, wl.InBots(), blk, tt.Texts())
		}
		if got := a.chatCtrl().State.EnsurePaneView(blk.ID).TargetProjectID; got != "proj-1" {
			t.Fatalf("%s: the session's project = %q", how, got)
		}
		if tt.HasText(tx.BotsMessagePlaceholder("Assistant")) {
			t.Fatalf("%s: the Bot's chat shows instead; texts=%v", how, tt.Texts())
		}
		if bot := wl.BotChatBlock(); bot == nil || bot.SessionID != "chat-b1" {
			t.Fatalf("%s: the Bot's chat should stay as it was: %+v", how, bot)
		}
	}
	clickNamed(t, tt, ui.RoleTab, tx.MobileTabSessions())
	clickNamed(t, tt, ui.RoleButton, tx.MobileNewTaskOrb())
	settle()
	clickSheetButton(t, tt, tx.AgentNewSession())
	opensSession("the button")
	snapshotBothSchemes(t, a, tt, "scene-phone-14-new-session")

	// Nothing else puts a session in the place of a Bot's chat either.
	a.openBotChat("chat-b1")
	settle()
	a.chatCtrl().AgentCreateSession("proj-1", wl.BotChatBlock().ID)
	opensSession("a command in the Bot's chat")

	// The other tabs open what they open among the sessions.
	a.openBotChat("chat-b1")
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	settle()
	clickNamed(t, tt, ui.RoleTab, tx.MobileTabSessions())
	settle()
	if wl.InBots() {
		t.Fatal("the Sessions tab should leave the Bots side")
	}
}

// TestOfflineBotsChat: a Bot whose computer is off still opens as a chat with
// the Bot. Its session never arrived, and the start page of a new session must
// not stand in for it.
func TestOfflineBotsChat(t *testing.T) {
	s := newBotsScene(t, 1180, 760, nil)
	a, tx := s.a, s.a.msg()
	a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: []kongproto.HostRecord{{
		ID: "studio", HostID: "studio", Label: "Studio", Card: &kongproto.NodeCard{HostID: "studio", Label: "Studio"},
	}}})
	a.bots().ApplyList("studio", agentproto.BotListResult{Bots: []agentproto.BotView{testBot("s1", "Gardener", 1, nil)}})
	a.openBotChat(kit.QualifyServerEntityID("studio", "chat-s1"))
	s.frames(8)
	if !s.tt.HasText(tx.BotsMessagePlaceholder("Gardener")) || s.tt.HasText(tx.AgentEmptySessionReady()) {
		t.Fatalf("a Bot on an offline computer should show its own chat; texts=%v", s.tt.Texts())
	}
}
