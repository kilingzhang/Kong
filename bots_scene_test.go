//go:build !ios && !android

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

// botsScene is a day with a few Bots, as the pictures of the Bots side show it.
type botsScene struct {
	a   *app
	gw  *FakeGateway
	tt  *ui.Tester
	day time.Time
}

func (s *botsScene) at(h, m int) int64 {
	return s.day.Add(time.Duration(h*60+m) * time.Minute).UnixMilli()
}

func botSays(id, text string, ms int64) agentproto.TurnItem {
	return agentproto.TurnItem{ID: id, Kind: "assistant", Status: "completed", Text: text, CompletedAtMs: ms}
}

func botNotes(id, text string, ms int64) agentproto.TurnItem {
	return agentproto.TurnItem{ID: id, Kind: "assistant", Phase: "commentary", Status: "completed", Text: text, CompletedAtMs: ms}
}

func userWrites(id, text string, ms int64) agentproto.TurnItem {
	return agentproto.TurnItem{ID: id, Kind: "user", Status: "completed", Text: text, StartedAtMs: ms}
}

// botUses is a step with one of the Bot's tools.
func botUses(id, tool, status string, args map[string]any, ms int64) agentproto.TurnItem {
	raw, _ := json.Marshal(args)
	it := agentproto.TurnItem{ID: id, Kind: "mcp_tool", Status: status, ToolServer: "kong-ctrlmcp", ToolName: tool, Query: string(raw), StartedAtMs: ms}
	if status == "completed" {
		it.CompletedAtMs = ms + 900
	}
	return it
}

// botShows is a card in the chat.
func botShows(id, kind string, ms int64, d agentproto.BotEventDetail) agentproto.TurnItem {
	d.BotID = "b1"
	return agentproto.TurnItem{ID: id, Kind: "scheduler_event", Status: "completed", SchedulerEvent: &agentproto.SchedulerEventMeta{
		Module: agentproto.SchedulerModuleBot, EventKind: kind, CreatedAtMs: ms, Bot: &d,
	}}
}

// team is the main Bot and four others, each in another state.
func (s *botsScene) team(change func(*agentproto.BotView)) []agentproto.BotView {
	look := func(shape, color string) agentproto.BotAvatar {
		return agentproto.BotAvatar{Shape: shape, Color: color}
	}
	main := testAssistant()
	main.Avatar, main.Routines = look("cat", "violet"), testRoutines()
	main.LatestText, main.LatestAtMs = "Both done. I'll nudge you Thursday morning.", s.at(8, 42)
	if change != nil {
		change(&main)
	}
	return []agentproto.BotView{
		main,
		testBot("b2", "Courier", 2, func(v *agentproto.BotView) {
			v.Avatar, v.State, v.AttentionCount = look("robot", "blue"), agentproto.BotStateNeedsYou, 1
			v.LatestText, v.LatestAtMs = "A reply to Mira is ready for you", s.at(9, 52)
		}),
		testBot("b3", "Scout", 3, func(v *agentproto.BotView) {
			v.Avatar, v.State = look("fox", "orange"), agentproto.BotStateWorking
			v.LatestText, v.LatestAtMs = "Reading up on heat pumps", s.at(9, 41)
		}),
		testBot("b4", "Ledger", 4, func(v *agentproto.BotView) {
			v.Avatar, v.UnreadCount = look("owl", "teal"), 1
			v.LatestText, v.LatestAtMs = "All 6 receipts of November are sorted", s.at(-8, 0)
		}),
		testBot("b5", "Fern", 5, func(v *agentproto.BotView) {
			v.Avatar = look("sprout", "green")
			v.LatestText, v.LatestAtMs = "The plants are watered", s.at(-40, 0)
		}),
	}
}

// morning is the chat's history: a routine's message and an errand.
func (s *botsScene) morning() []agentproto.HydrateTurn {
	return []agentproto.HydrateTurn{
		{TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{
			{ID: "t1-start", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceBotRoutine, Status: "completed",
				Text: "Morning brief", Output: "Tell me what needs me.", StartedAtMs: s.at(8, 30)},
			botUses("t1-mail", "app_call", "completed", map[string]any{"app": "Gmail", "tool": "search_messages"}, s.at(8, 30)),
			botSays("t1-last", "Good morning. Two things need you today.\n\nThe landlord wants an answer about the window, and the printer's invoice is due on Friday.", s.at(8, 31)),
		}},
		{TurnID: "t2", Status: "completed", Items: []agentproto.TurnItem{
			userWrites("t2-user", "Tell the landlord Tuesday after 3 works. Remind me about the invoice on Thursday.", s.at(8, 40)),
			botUses("t2-mail", "app_call", "completed", map[string]any{"app": "Gmail", "tool": "send_email", "recipient_name": "the landlord"}, s.at(8, 41)),
			botUses("t2-rem", "personal_apps", "completed", map[string]any{"app": "reminders", "action": "add", "args": map[string]any{"title": "Pay the printer's invoice"}}, s.at(8, 41)),
			botSays("t2-last", "Both done. I'll nudge you Thursday morning.", s.at(8, 42)),
		}},
	}
}

// waits opens the chat of a Bot that has ended its turn with a card open: an
// action that needs an OK, or a question.
func (s *botsScene) waits(question bool) {
	said := "The notes are sorted and the draft for Mira is done. Sending it waits for your OK."
	card := agentproto.PendingRequest{ID: "ok_1", Kind: agentproto.PendingRequestDynamicToolCall, ServerName: "Gmail", ToolName: "send_email",
		ToolArguments: `{"to":["mira@example.com"],"subject":"Saturday","body":"Saturday at 3 works. I'll bring the keys."}`,
		Card:          &agentproto.RequestCard{Title: "Email Mira about Saturday", Why: "It goes out in your name."}}
	if question {
		said = "The notes are sorted. For the draft to Mira I need to know one thing."
		card = agentproto.PendingRequest{ID: "ok_2", Kind: agentproto.PendingRequestUserInput, Questions: []agentproto.PendingQuestion{{
			ID: "q", Header: "Saturday", Question: "When should you meet Mira?", Options: []agentproto.PendingQuestionOption{{Label: "At 3"}, {Label: "At 5"}},
		}}}
	}
	openDesktopBotChat(s.a, s.gw, s.tt, "", append(s.morning(), agentproto.HydrateTurn{TurnID: "t3", Status: "completed", Items: []agentproto.TurnItem{
		userWrites("t3-user", "Sort my notes and answer Mira", s.at(10, 12)),
		botSays("t3-last", said, s.at(10, 14)),
	}})...)
	s.asks(card)
}

// asks has the Bot of the open chat wait for the user.
func (s *botsScene) asks(cards ...agentproto.PendingRequest) *chat.SessionView {
	sv := s.a.chatCtrl().State.EnsureSessionView(kit.QualifyServerEntityID(localServerID, "chat-b1"))
	for i := range cards {
		cards[i].SessionID, cards[i].Parked = "chat-b1", true
	}
	sv.PendingRequests = cards
	s.frames(6)
	return sv
}

// search is the errand after it, as it looks while the Bot works.
func (s *botsScene) search(status string) []agentproto.TurnItem {
	return []agentproto.TurnItem{
		userWrites("t3-user", "Find me a hotel in Lisbon, 12 to 15 May. Under €150 a night, and I want to walk to the old town.", s.at(10, 12)),
		botNotes("t3-note", "On it. I'll bring you the best three.", s.at(10, 12)),
		botUses("t3-b1", "browser", status, map[string]any{"action": "open", "address": "https://www.booking.com/lisbon"}, s.at(10, 13)),
	}
}

func (s *botsScene) hotel() []agentproto.HydrateTurn {
	items := append(s.search("completed"),
		botUses("t3-b2", "browser", "completed", map[string]any{"action": "open", "address": "https://www.hostelworld.com/lisbon"}, s.at(10, 13)),
		botUses("t3-b3", "browser", "completed", map[string]any{"action": "open", "address": "https://maps.example.com/lisbon"}, s.at(10, 14)),
		botSays("t3-last", "These fit best. I'd take the first one: quiet street and free to cancel.\n\n| Hotel | Night | To the old town |\n|---|---|---|\n| Casa do Largo | €138 | 8 min |\n| Jardim 21 | €124 | 11 min |\n| Rua Nova Rooms | €149 | 3 min |", s.at(10, 16)),
	)
	return append(s.morning(), agentproto.HydrateTurn{TurnID: "t3", Status: "completed", Items: items})
}

// pays is the moment the Bot needs the user to pay.
func (s *botsScene) pays(state string) []agentproto.HydrateTurn {
	return append(s.hotel(), agentproto.HydrateTurn{TurnID: "t4", Status: "completed", Items: []agentproto.TurnItem{
		userWrites("t4-user", "Casa do Largo, please", s.at(10, 20)),
		botUses("t4-b1", "browser", "completed", map[string]any{"action": "open", "address": "https://www.booking.com/pay"}, s.at(10, 21)),
		botSays("t4-last", "Good choice, it's still free. Everything is filled in, only the payment is yours to do.", s.at(10, 22)),
		botShows("t4-hand", agentproto.BotEventHandover, s.at(10, 22), agentproto.BotEventDetail{Handover: &agentproto.BotHandover{
			ID: "hand_1", SessionID: "chat-b1", Reason: "Pay for Casa do Largo, 3 nights, €414", Site: "www.booking.com", State: state, CreatedAtMs: s.at(10, 22),
		}}),
	}})
}

// paid is the chat after the user has paid.
func (s *botsScene) paid() []agentproto.HydrateTurn {
	back := userWrites("t5-user", "I have taken care of it. You can go on.", s.at(10, 25))
	back.ClientMessageID = "hand_1"
	return append(s.pays(agentproto.BotAskDone), agentproto.HydrateTurn{TurnID: "t5", Status: "completed", Items: []agentproto.TurnItem{
		back,
		botUses("t5-cal", "personal_apps", "completed", map[string]any{"app": "calendar", "action": "add", "args": map[string]any{"title": "Lisbon, 12 to 15 May"}}, s.at(10, 26)),
		botSays("t5-last", "Booked. The confirmation is in your mail. Want me to look for flights too?", s.at(10, 26)),
	}})
}

// serveUserPicture gives the user's account a picture: a pale moon on blue.
func serveUserPicture(t *testing.T, gw *FakeGateway) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 230, 230))
	for y := range 230 {
		for x := range 230 {
			tone := color.RGBA{R: 38, G: 62, B: 110, A: 255}
			if dx, dy := x-115, y-115; dx*dx+dy*dy < 84*84 {
				tone = color.RGBA{R: 214, G: 232, B: 240, A: 255}
			}
			img.Set(x, y, tone)
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	gw.Handle("agent.bots.user_picture.get", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.BotAvatarImage{Hash: "moon", Data: data.Bytes()}, nil
	})
}

func newBotsScene(t *testing.T, w, h float32, change func(*agentproto.BotView)) *botsScene {
	t.Helper()
	a, gw, tt, _ := newBotsDesktopTestApp(t)
	tt.Resize(w, h)
	tt.SetScale(1.5)
	now := time.Now()
	s := &botsScene{a: a, gw: gw, tt: tt, day: time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)}
	serveUserPicture(t, gw)
	seedPhoneBots(a, gw, s.team(change)...)
	return s
}

// screen puts a page in the main Bot's browser.
func (s *botsScene) screen(scr agentproto.BotScreen) {
	s.gw.Handle("agent.bots.screens.list", func(context.Context, string, json.RawMessage) (any, error) {
		return map[string]any{"screens": []agentproto.BotScreen{scr}}, nil
	})
}

// agent moves the main Bot from Codex to another agent and model.
func (s *botsScene) agent(t *testing.T, name string) {
	t.Helper()
	tx := s.a.tx()
	medium := " · " + kit.AgentEffortLabel(tx, "medium")
	s.a.chatCtrl().State.ProviderStat.Daemon.Models = []agentproto.ModelOption{
		{Model: "gpt-6", DisplayName: "GPT-6", IsDefault: true, DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"}},
	}
	s.a.chatCtrl().ApplyAntigravityStatus(localServerID, agentproto.AntigravityStatus{Installed: true, Account: agentproto.AccountStatus{SignedIn: true}, Models: []agentproto.ModelOption{
		{Model: "gemini-4-neon", DisplayName: "Gemini 4 Neon", IsDefault: true, DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"}},
		{Model: "gemini-4-argon", DisplayName: "Gemini 4 Argon", DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium"}},
	}})
	var saved agentproto.BotUpsertInput
	s.gw.Handle("agent.bots.upsert", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		return agentproto.BotView{}, json.Unmarshal(params, &saved)
	})
	e, _ := s.a.bots().Primary()
	s.a.botsUI().OpenAgent(e)
	s.frames(3)
	if !s.tt.HasText(tx.BotsAgentDesc(e.Name)) || !s.tt.HasText(tx.ComposerEngineCodex()) {
		t.Fatalf("the dialog should say what the Bot runs on: %v", s.tt.Texts())
	}
	s.shot(t, name)
	clickNamed(t, s.tt, ui.RoleButton, tx.AgentModelDefault()+medium)
	s.frames(4)
	if _, ok := s.tt.AccessByRole(ui.RoleButton, tx.ComposerEngineAntigravity()); !ok { // the Mac lists agents one step further in
		clickNamed(t, s.tt, ui.RoleButton, tx.AgentModelDefault())
		s.frames(4)
	}
	clickNamed(t, s.tt, ui.RoleButton, tx.ComposerEngineAntigravity())
	s.frames(4)
	s.shot(t, name+"-open")
	clickNamed(t, s.tt, ui.RoleListItem, "Gemini 4 Argon")
	s.frames(4)
	// On the phone a pick closes the list, and so does Done. The Mac keeps it
	// open for the effort until Escape. The dialog stays in either case.
	listOpen := func() bool {
		s.frames(4)
		_, open := s.tt.AccessByRole(ui.RoleSlider, tx.AgentEffortGroupLabel())
		if !s.tt.HasText(tx.BotsAgentDesc(e.Name)) {
			t.Fatalf("the dialog closed with the list: %v", s.tt.Texts())
		}
		return open
	}
	if strings.HasPrefix(name, "phone") {
		if listOpen() {
			t.Fatal("a pick should close the list")
		}
		clickNamed(t, s.tt, ui.RoleButton, "Gemini 4 Argon"+medium)
		s.frames(4)
		clickNamed(t, s.tt, ui.RoleButton, tx.AgentImageEditorDone())
	} else {
		s.tt.Key(0, ui.KeyEscape)
	}
	if listOpen() {
		t.Fatal("the list stays open")
	}
	s.shot(t, name+"-picked")
	if !s.tt.HasText(tx.ComposerEngineAntigravity()) {
		t.Fatalf("the dialog should name the new agent: %v", s.tt.Texts())
	}
	if saved.ID != e.ID || saved.Profile == nil || saved.Profile.ProviderInstanceID != "acp:antigravity" || saved.Profile.Model != "gemini-4-argon" {
		t.Fatalf("saved %+v", saved)
	}

	// The other agents stand beside it, one press away.
	saved = agentproto.BotUpsertInput{}
	clickNamed(t, s.tt, ui.RoleRadio, tx.ComposerEngineCodex())
	s.frames(8)
	if saved.Profile == nil || saved.Profile.Driver != agentproto.DriverCodex || saved.Profile.Model != "" {
		t.Fatalf("saved %+v", saved)
	}
}

func (s *botsScene) frames(n int) {
	for range n {
		s.tt.Frame()
	}
}

// shot saves the window in light and dark.
func (s *botsScene) shot(t *testing.T, name string) {
	t.Helper()
	s.frames(6)
	snapshotBothSchemes(t, s.a, s.tt, "scene-"+name)
}

// TestBotsScenes draws the Bots side of the Mac app in its main states.
func TestBotsScenes(t *testing.T) {
	working := func(v *agentproto.BotView) { v.State = agentproto.BotStateWorking }
	needs := func(v *agentproto.BotView) { v.State, v.AttentionCount = agentproto.BotStateNeedsYou, 1 }
	t.Run("rest", func(t *testing.T) {
		s := newBotsScene(t, 1060, 640, nil)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()...)
		s.shot(t, "01-rest")
	})
	t.Run("work", func(t *testing.T) {
		s := newBotsScene(t, 1060, 640, working)
		openDesktopBotChat(s.a, s.gw, s.tt, "t3", append(s.morning(), agentproto.HydrateTurn{TurnID: "t3", Status: "in_progress", Items: s.search("in_progress")})...)
		s.shot(t, "02-work")
	})
	t.Run("results", func(t *testing.T) {
		s := newBotsScene(t, 1060, 640, nil)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.hotel()...)
		s.a.botsUI().SetProfileOpen(true)
		s.shot(t, "03-results")
	})
	t.Run("needs", func(t *testing.T) {
		s := newBotsScene(t, 1060, 640, needs)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.pays(agentproto.BotAskOpen)...)
		s.shot(t, "04-need")
	})
	t.Run("waits", func(t *testing.T) {
		for name, question := range map[string]bool{"04-ok": false, "04-question": true} {
			s := newBotsScene(t, 1060, 640, needs)
			s.waits(question)
			s.shot(t, name)
		}
	})
	t.Run("agent", func(t *testing.T) {
		s := newBotsScene(t, 1060, 640, nil)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()...)
		s.a.botsUI().SetProfileOpen(true)
		s.agent(t, "07-agent")
	})
	t.Run("back", func(t *testing.T) {
		s := newBotsScene(t, 1060, 640, nil)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.paid()...)
		s.shot(t, "06-back")
	})
	t.Run("meet", func(t *testing.T) {
		a, gw, tt, _ := newBotsDesktopTestApp(t)
		tt.Resize(1060, 640)
		tt.SetScale(1.5)
		seedBotHost(a, gw, nil, nil)
		s := &botsScene{a: a, gw: gw, tt: tt}
		s.frames(3)
		a.botsUI().MeetNew()
		s.shot(t, "08-first")
	})
}

// newPhoneBotsScene is the same day on the phone, with the Bots tab open.
func newPhoneBotsScene(t *testing.T, change func(*agentproto.BotView)) *botsScene {
	t.Helper()
	a, gw, tt, _ := newMobileHomeTestApp(t)
	now := time.Now()
	s := &botsScene{a: a, gw: gw, tt: tt, day: time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)}
	serveUserPicture(t, gw)
	seedPhoneBots(a, gw, s.team(change)...)
	openPhoneBotsTab(t, a, tt)
	return s
}

// TestPhoneBotsScenes draws the Bots side of the phone app in its main states.
func TestPhoneBotsScenes(t *testing.T) {
	needs := func(v *agentproto.BotView) { v.State, v.AttentionCount = agentproto.BotStateNeedsYou, 1 }
	t.Run("list", func(t *testing.T) {
		s := newPhoneBotsScene(t, needs)
		s.shot(t, "phone-1-list")
	})
	t.Run("chat", func(t *testing.T) {
		s := newPhoneBotsScene(t, nil)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()...)
		s.shot(t, "phone-2-chat")
		s.a.botsUI().SetProfileOpen(true)
		s.shot(t, "phone-3-profile")
		clickNamed(t, s.tt, ui.RoleButton, s.a.tx().BotsMoreActions("Assistant"))
		s.shot(t, "phone-3-menu")
		if err := s.tt.Click(s.a.tx().BotsStartOver()); err != nil {
			t.Fatal(err)
		}
		s.shot(t, "phone-3-start-over")
	})
	t.Run("needs", func(t *testing.T) {
		s := newPhoneBotsScene(t, needs)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.pays(agentproto.BotAskOpen)...)
		s.shot(t, "phone-4-need")
	})
	t.Run("waits", func(t *testing.T) {
		for name, question := range map[string]bool{"phone-4-ok": false, "phone-4-question": true} {
			s := newPhoneBotsScene(t, needs)
			s.waits(question)
			s.shot(t, name)
		}
	})
	t.Run("agent", func(t *testing.T) {
		s := newPhoneBotsScene(t, nil)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()...)
		s.agent(t, "phone-7-agent")
	})
	t.Run("meet", func(t *testing.T) {
		a, gw, tt, _ := newMobileHomeTestApp(t)
		seedPhoneBots(a, gw)
		openPhoneBotsTab(t, a, tt)
		s := &botsScene{a: a, gw: gw, tt: tt}
		s.shot(t, "phone-5-empty")
		a.botsUI().MeetNew()
		s.shot(t, "phone-6-first")
	})
}
