//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/locales"
)

func newBotsDesktopTestApp(t *testing.T) (*app, *FakeGateway, *ui.Tester, locales.Messages) {
	t.Helper()
	scrubMobileHomeTestEnv(t)
	a := newApp()
	gw := newFakeGateway(localServerID)
	a.setTestGateway(gw)
	// Editors that pick a model refresh provider catalogs.
	gw.Handle("provider.status", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			Driver string `json:"driver"`
		}
		_ = json.Unmarshal(raw, &in)
		if agentproto.NormalizeEngine(in.Driver) == agentproto.EngineCodex {
			return agentproto.BuildCodexProviderStatusSnapshot(agentproto.DaemonStatus{
				Running: true, CodexPath: "/usr/local/bin/codex", Account: agentproto.AccountStatus{SignedIn: true},
			}), nil
		}
		return agentproto.ProviderStatusSnapshot{Driver: in.Driver, Installed: true, BinaryPath: "/usr/local/bin/" + in.Driver}, nil
	})
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	desktop := true
	a.wsCtrl().NavB.PlatformDesktopOverride = &desktop
	a.wsCtrl().EnsureLayout()
	tt := ui.NewTesterWith(func(c *ui.Context) {
		a.wsCtrl().UpdateViewportProfile(c)
		a.view(c)
	}, 1280, 820, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.SetWindowActive(true)
	return a, gw, tt, a.msg()
}

// testAssistant is the primary bot the desktop and phone tests seed.
func testAssistant() agentproto.BotView {
	return testBot("b1", "Assistant", 1, func(v *agentproto.BotView) { v.Primary = true })
}

// testRoutines are a schedule the bot keeps and a paused webhook.
func testRoutines() []agentproto.BotRoutineView {
	now := time.Now()
	return []agentproto.BotRoutineView{
		{BotRoutine: agentproto.BotRoutine{ID: "rt_brief", BotID: "b1", Name: "Morning brief", Enabled: true,
			Instruction: "Tell me what needs me, what finished, and what is still running.",
			Triggers:    []agentproto.BotTrigger{{Type: agentproto.BotTriggerSchedule, TimeOfDay: "08:30"}}},
			NextRunAtMs: now.Add(20 * time.Hour).UnixMilli()},
		{BotRoutine: agentproto.BotRoutine{ID: "rt_deploy", BotID: "b1", Name: "Deploy watch", Instruction: "Read the deploy result and tell me when it failed.",
			Triggers: []agentproto.BotTrigger{{Type: agentproto.BotTriggerWebhook}}}},
	}
}

func clickNamed(t *testing.T, tt *ui.Tester, role ui.Role, name string) {
	t.Helper()
	clickAccessCenter(t, tt, role, name)
	tt.Frame()
	tt.Frame()
}

// openDesktopBotChat opens the primary bot's chat with the given history.
func openDesktopBotChat(a *app, gw *FakeGateway, tt *ui.Tester, activeTurnID string, history ...agentproto.HydrateTurn) {
	gw.Handle("agent.session.attach", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var req struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(params, &req)
		sess, _ := a.chatCtrl().AgentFindSessionAny(kit.QualifyServerEntityID(localServerID, req.SessionID))
		if activeTurnID != "" {
			sess.Status = "running"
		}
		return agentproto.HydrateResult{Session: sess, LastSeq: 9, Turns: history, ActiveTurnID: activeTurnID}, nil
	})
	tt.Frame()
	tt.Frame()
	a.openBotChat(kit.QualifyServerEntityID(localServerID, "chat-b1"))
	for range 6 {
		tt.Frame()
	}
}

// snapshotBothSchemes saves the window in light and dark.
func snapshotBothSchemes(t *testing.T, a *app, tt *ui.Tester, name string) {
	t.Helper()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), name, tt)
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), name+"-dark", tt)
	a.prefs.Interface.Scheme = 1
	tt.Frame()
	tt.Frame()
}

// rightmostAccess finds the rightmost element named label, which is the one
// in a dialog or the right panel when the sidebar shows the same words.
func rightmostAccess(tt *ui.Tester, label string) ui.AccessInfo {
	var best ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Name == label && info.Bounds.W > 0 && info.Bounds.X >= best.Bounds.X {
			best = info
		}
	}
	return best
}

// botRoutineTurn is one routine run in a bot chat's history: the hidden
// prompt, the work, the last message, and the report the turn ended with.
func botRoutineTurn(turnID string, at time.Time, status, text string, extra ...agentproto.TurnItem) agentproto.HydrateTurn {
	ms := at.UnixMilli()
	turn := agentproto.HydrateTurn{TurnID: turnID, Status: "completed", Items: []agentproto.TurnItem{
		{ID: turnID + "-start", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceBotRoutine,
			Status: "completed", Text: "Morning brief", Output: "Look at my sessions and tell me what changed.", StartedAtMs: ms},
		{ID: turnID + "-cmd", Kind: "command", Status: "completed", Command: "git log " + turnID, StartedAtMs: ms, CompletedAtMs: ms + 800},
		{ID: turnID + "-tool", Kind: "mcp_tool", Status: "completed", ToolServer: "kong-ctrlmcp", ToolName: "bot_report", StartedAtMs: ms + 900},
		{ID: turnID + "-last", Kind: "assistant", Status: "completed", Text: "Reported " + turnID + ".", CompletedAtMs: ms + 1000},
	}}
	turn.Items = append(turn.Items, extra...)
	turn.Items = append(turn.Items, agentproto.TurnItem{ID: turnID + "-report", Kind: "scheduler_event", Status: "completed", SchedulerEvent: &agentproto.SchedulerEventMeta{
		Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventReport, TargetTurnID: turnID, CreatedAtMs: ms + 1100,
		Bot: &agentproto.BotEventDetail{BotID: "b1", Status: status, Text: text, RoutineID: "rt_brief", RoutineName: "Morning brief"},
	}})
	return turn
}

// TestDesktopBotChatReadsAsAConversation checks what a bot's chat shows of the
// turns it started on its own: its messages and its offers, with the prompts
// and quiet runs left out and the work folded.
func TestDesktopBotChatReadsAsAConversation(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	offer := agentproto.BotOffer{ID: "of_1", Kind: agentproto.BotOfferWork, Title: "Draft the release notes", Detail: "Forty commits landed since the last release.", State: agentproto.BotOfferOpen}
	assistant := testAssistant()
	assistant.Offers = []agentproto.BotOffer{offer}
	seedPhoneBots(a, gw, assistant)
	var answers []agentproto.BotOfferAnswerInput
	gw.Handle("agent.bots.offers.answer", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.BotOfferAnswerInput
		_ = json.Unmarshal(params, &in)
		answers = append(answers, in)
		return map[string]any{"ok": true}, nil
	})
	day := time.Now()
	at := func(h int) time.Time { return time.Date(day.Year(), day.Month(), day.Day(), h, 0, 0, 0, time.Local) }
	openDesktopBotChat(a, gw, tt, "",
		agentproto.HydrateTurn{TurnID: "t0", Status: "completed", Items: []agentproto.TurnItem{
			{ID: "t0-user", Kind: "user", Status: "completed", Text: "Check on the release every hour.", StartedAtMs: at(7).UnixMilli()},
			{ID: "t0-last", Kind: "assistant", Status: "completed", Text: "I will tell you when something needs you."},
		}},
		botRoutineTurn("t1", at(8), agentproto.BotReportQuiet, ""),
		botRoutineTurn("t2", at(9), agentproto.BotReportNeedsYou, "The release waits for your review.\n\n- Tests pass\n- One question about the changelog"),
		botRoutineTurn("t3", at(10), agentproto.BotReportMessage, "", agentproto.TurnItem{ID: "t3-offer", Kind: "scheduler_event", Status: "completed", SchedulerEvent: &agentproto.SchedulerEventMeta{
			Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventOffer, CreatedAtMs: at(10).UnixMilli(), Bot: &agentproto.BotEventDetail{BotID: "b1", Offer: &offer},
		}}),
	)
	for _, want := range []string{"I will tell you when something needs you.", "The release waits for your review.", "Reported t3.", offer.Title, offer.Detail} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q; texts=%v", want, tt.Texts())
		}
	}
	// What came from a routine stands under its name, once per run worth telling.
	if n := countTestText(tt, "Morning brief"); n != 4 { // a line and its label, twice
		t.Fatalf("two runs had something to say, the routine's name shows %d times; texts=%v", n, tt.Texts())
	}
	for _, hidden := range []string{"Look at my sessions and tell me what changed.", "Reported t1.", "Reported t2.", "git log t1", "git log t2", "bot_report"} {
		if tt.HasText(hidden) {
			t.Fatalf("%q should not show; texts=%v", hidden, tt.Texts())
		}
	}
	snapshotBothSchemes(t, a, tt, "desktop-bot-chat")

	clickNamed(t, tt, ui.RoleButton, tx.BotsOfferYes())
	if len(answers) != 1 || answers[0] != (agentproto.BotOfferAnswerInput{BotID: "b1", OfferID: "of_1", Accept: true}) || !tt.HasText(tx.BotsOfferSaidYes()) {
		t.Fatalf("answers = %+v; texts=%v", answers, tt.Texts())
	}
}

// TestDesktopBotChatLiveRun checks that a running routine shows its name and,
// at the end of the chat, that the Bot works.
func TestDesktopBotChatLiveRun(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	assistant := testAssistant()
	assistant.State = agentproto.BotStateWorking
	seedPhoneBots(a, gw, assistant)
	start := time.Now().Add(-90 * time.Second).UnixMilli()
	openDesktopBotChat(a, gw, tt, "t2",
		botRoutineTurn("t1", time.Now().Add(-3*time.Hour), agentproto.BotReportMessage, "Two PRs merged overnight."),
		agentproto.HydrateTurn{TurnID: "t2", Status: "in_progress", Items: []agentproto.TurnItem{
			{ID: "t2-start", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceBotRoutine,
				Status: "completed", Text: "Release check", Output: "Check the release.", StartedAtMs: start},
			{ID: "t2-cmd", Kind: "command", Status: "in_progress", Command: "gh run list --limit 5", StartedAtMs: start + 1000},
		}},
	)
	if !tt.HasText("Release check") || !tt.HasText("Two PRs merged overnight.") {
		t.Fatalf("expected the routine's name under the last message; texts=%v", tt.Texts())
	}
	for _, hidden := range []string{"gh run list --limit 5", tx.BotsSuggestNeedsMe()} {
		if tt.HasText(hidden) {
			t.Fatalf("%q should not show while a routine runs; texts=%v", hidden, tt.Texts())
		}
	}
	if msg, ok := tt.Find("Two PRs merged overnight."); !ok || msg.Y < 40 {
		t.Fatalf("a running routine should leave the last message in view, got %+v", msg)
	}
	if n := countTestText(tt, tx.BotsStateWorking()); n != 2 { // its label and its text
		t.Fatalf("the chat says Working %d times; texts=%v", n, tt.Texts())
	}
	snapshotBothSchemes(t, a, tt, "desktop-bot-chat-live")
}

// TestDesktopBotChatSuggestions checks the empty chat's suggestions and that
// one sends its prompt.
func TestDesktopBotChatSuggestions(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedPhoneBots(a, gw, testAssistant())
	var sent []string
	gw.Handle("agent.turn.start", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in struct {
			Prompt string `json:"prompt"`
		}
		_ = json.Unmarshal(params, &in)
		sent = append(sent, in.Prompt)
		return map[string]any{"turn_id": "t-user"}, nil
	})
	openDesktopBotChat(a, gw, tt, "")
	for _, want := range []string{tx.BotsSuggestNeedsMe(), tx.BotsSuggestBrief(), tx.BotsSuggestFailures()} {
		if !tt.HasText(want) {
			t.Fatalf("the empty chat misses %q; texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText(tx.AgentEmptySessionReady()) {
		t.Fatalf("a bot chat must not show the plain empty label; texts=%v", tt.Texts())
	}
	// They are the user's to say, so they stand on the user's side.
	field, _ := tt.AccessByRole(ui.RoleTextField, tx.BotsMessagePlaceholder(testAssistant().Name))
	last, _ := tt.AccessByRole(ui.RoleButton, tx.BotsSuggestFailures())
	if right := field.Bounds.X + field.Bounds.W; last.Bounds.X+last.Bounds.W < right-120 {
		t.Errorf("the suggestions end at %v, the field at %v", last.Bounds.X+last.Bounds.W, right)
	}
	snapshotBothSchemes(t, a, tt, "desktop-bot-chat-empty")
	clickNamed(t, tt, ui.RoleButton, tx.BotsSuggestNeedsMe())
	for range 4 {
		tt.Frame()
	}
	if len(sent) != 1 || !strings.Contains(sent[0], tx.BotsSuggestNeedsMe()) {
		t.Fatalf("a suggestion should send its prompt, sent=%q", sent)
	}
}

// TestDesktopImportMemoryReachesThePrimaryBotsChat follows Import memory in
// the real window: Settings, Bots, Start import, paste, Add to memory, which
// closes Settings and sends the answer in the primary bot's chat.
func TestDesktopImportMemoryReachesThePrimaryBotsChat(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedPhoneBots(a, gw, testAssistant())
	type turn struct {
		SessionID string `json:"session_id"`
		Prompt    string `json:"prompt"`
	}
	var sent []turn
	gw.Handle("agent.turn.start", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in turn
		_ = json.Unmarshal(params, &in)
		sent = append(sent, in)
		return map[string]any{"turn_id": "t-user"}, nil
	})
	tt.Frame()
	tt.Frame()
	tt.SetSize(1280, 1100)
	a.settingsCtrl().Navigate(settingsui.CategoryIndex("bots"))
	a.settingsCtrl().OpenInWindow()
	for range 4 {
		tt.Frame()
	}
	snapshotBothSchemes(t, a, tt, "desktop-settings-bots")
	// Import memory is the last card of the page.
	tt.Wheel(760, 620, 0, 4000)
	for range 40 {
		tt.Frame()
	}
	snapshotBothSchemes(t, a, tt, "desktop-settings-bots-end")
	clickNamed(t, tt, ui.RoleButton, tx.BotsImportMemoryStart())
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-import-memory", tt)
	box, ok := tt.AccessByRole(ui.RoleTextField, tx.BotsImportMemoryStepPaste())
	if !ok {
		t.Fatalf("missing the answer box; texts=%v", tt.Texts())
	}
	tt.ClickAt(box.Bounds.X+box.Bounds.W/2, box.Bounds.Y+box.Bounds.H/2)
	tt.Type("Lives in Shanghai.")
	tt.Frame()
	clickNamed(t, tt, ui.RoleButton, tx.BotsImportMemoryAdd())
	for range 6 {
		tt.Frame()
	}
	if len(sent) != 1 || sent[0].SessionID != "chat-b1" || !strings.Contains(sent[0].Prompt, tx.BotsImportMemoryMessage("Lives in Shanghai.")) {
		t.Fatalf("expected one message in the primary bot's chat, got %+v", sent)
	}
	if a.settings.Window.InWindowOpen || phoneFocusedChatSession(a) != "chat-b1" {
		t.Fatalf("expected Settings closed and the chat open; texts=%v", tt.Texts())
	}
}

// TestBotChatRaisesNoWorkingNotice checks that a bot chat starting a turn
// raises no "working" notice (pop-up, sound, system notification, Dock
// badge), while an ordinary session still does.
func TestBotChatRaisesNoWorkingNotice(t *testing.T) {
	a, gw, _, _ := newBotsDesktopTestApp(t)
	seedPhoneBots(a, gw, testAssistant())
	host := &shellHost{a: a}
	if _, ok := host.SessionNotifyTarget(kit.QualifyServerEntityID(localServerID, "chat-b1")); ok {
		t.Fatal("a bot's chat must not raise a working notice")
	}
	if body, ok := host.SessionNotifyTarget(kit.QualifyServerEntityID(localServerID, "sess-1")); !ok || body != "Fix the release script" {
		t.Fatalf("an ordinary session's working notice = (%q, %v), want its title", body, ok)
	}
}

// botHelloTurn is a new primary bot's first turn: the hidden hello prompt, a
// look at the sessions, and, once done, the hello itself.
func botHelloTurn(at time.Time, reply string) agentproto.HydrateTurn {
	ms := at.UnixMilli()
	turn := agentproto.HydrateTurn{TurnID: "t-hello", Status: "in_progress", Items: []agentproto.TurnItem{
		{ID: "t-hello-prompt", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceBotHello,
			Status: "completed", Text: "Hello", Output: "You were just started, and the user is looking at this chat. Say hello.", StartedAtMs: ms},
		{ID: "t-hello-tool", Kind: "mcp_tool", Status: "completed", ToolServer: "kong-ctrlmcp", ToolName: "session_list",
			StartedAtMs: ms + 400, CompletedAtMs: ms + 900},
	}}
	if reply != "" {
		turn.Status = "completed"
		turn.Items = append(turn.Items, agentproto.TurnItem{ID: "t-hello-reply", Kind: "assistant", Status: "completed", Text: reply, CompletedAtMs: ms + 6000})
	}
	return turn
}

// TestDesktopBotChatHello checks a new primary bot's first turn: the hidden
// prompt never shows, the chat shows the bot at work, and the hello lands as
// a plain message.
func TestDesktopBotChatHello(t *testing.T) {
	const hello = "Hi, I'm Assistant. I keep an eye on your sessions on all your computers and tell you only what needs you. " +
		"I check in every 15 minutes and send a morning brief at 08:30.\n\nNothing needs you right now. What should I keep an eye on?"
	for _, tc := range []struct {
		name  string
		reply string
	}{{"running", ""}, {"done", hello}} {
		t.Run(tc.name, func(t *testing.T) {
			a, gw, tt, tx := newBotsDesktopTestApp(t)
			assistant := testAssistant()
			if tc.reply == "" {
				assistant.State = agentproto.BotStateWorking
			}
			seedPhoneBots(a, gw, assistant)
			turn := botHelloTurn(time.Now().Add(-8*time.Second), tc.reply)
			gw.Handle("agent.session.attach", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
				var req struct {
					SessionID string `json:"session_id"`
				}
				_ = json.Unmarshal(params, &req)
				sess, _ := a.chatCtrl().AgentFindSessionAny(kit.QualifyServerEntityID(localServerID, req.SessionID))
				res := agentproto.HydrateResult{Session: sess, LastSeq: 9, Turns: []agentproto.HydrateTurn{turn}}
				if tc.reply == "" {
					res.Session.Status = "running"
					res.ActiveTurnID = turn.TurnID
				}
				return res, nil
			})
			tt.Frame()
			tt.Frame()
			a.chatCtrl().BindWorkspaceSession(kit.QualifyServerEntityID(localServerID, "chat-b1"), "")
			for i := 0; i < 6; i++ {
				tt.Frame()
			}
			for _, hidden := range []string{"Hello", "You were just started, and the user is looking at this chat. Say hello."} {
				if tt.HasText(hidden) {
					t.Fatalf("the hello turn shows %q; texts=%v", hidden, tt.Texts())
				}
			}
			if tc.reply == "" && !tt.HasText(tx.AgentWorkingLive()) {
				t.Fatalf("the chat should show the bot at work; texts=%v", tt.Texts())
			}
			if tc.reply != "" {
				if !tt.HasText("Nothing needs you right now. What should I keep an eye on?") {
					t.Fatalf("the hello should show as a message; texts=%v", tt.Texts())
				}
				// A settled hello is only its message: no steps or work row.
				if tt.HasText(tx.AgentWorkingLive()) || countTestText(tt, "session_list") > 0 || hasVisibleAccess(tt, "Listed sessions") {
					t.Fatalf("the settled hello shows its work; texts=%v", tt.Texts())
				}
			}
			savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-hello-"+tc.name, tt)
			a.prefs.Interface.Language = "zh-Hans"
			tt.Frame()
			tt.Frame()
			savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-hello-"+tc.name+"-zh", tt)
			a.prefs.Interface.Language = "en"
			a.prefs.Interface.Scheme = 2
			tt.Frame()
			tt.Frame()
			savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-hello-"+tc.name+"-dark", tt)
		})
	}
}

// hasVisibleAccess reports whether an on-screen element is named name.
func hasVisibleAccess(tt *ui.Tester, name string) bool {
	for _, info := range tt.AccessAll() {
		if info.Name == name && info.Bounds.W > 0 {
			return true
		}
	}
	return false
}

// TestDesktopBotChatComposerTalksToTheBot checks that a bot chat shows a plain
// conversation: no model, folder, or workspace tools, a placeholder that
// names the bot, and a message sent while the bot works steers that work.
func TestDesktopBotChatComposerTalksToTheBot(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	assistant := testAssistant()
	assistant.State = agentproto.BotStateWorking
	seedPhoneBots(a, gw, assistant)
	start := time.Now().Add(-40 * time.Second).UnixMilli()
	var steered []string
	gw.Handle("agent.turn.steer", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in struct {
			Prompt string `json:"prompt"`
		}
		_ = json.Unmarshal(params, &in)
		steered = append(steered, in.Prompt)
		return map[string]any{"turn_id": "t2", "steered": true}, nil
	})
	openDesktopBotChat(a, gw, tt, "t2",
		botRoutineTurn("t1", time.Now().Add(-3*time.Hour), agentproto.BotReportMessage, "Two PRs merged overnight."),
		agentproto.HydrateTurn{TurnID: "t2", Status: "in_progress", Items: []agentproto.TurnItem{
			{ID: "t2-start", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceBotRoutine,
				Status: "completed", Text: "Morning brief", Output: "Write my morning brief.", StartedAtMs: start},
			{ID: "t2-cmd", Kind: "command", Status: "completed", Command: "kong session list", StartedAtMs: start + 1000},
			{ID: "t2-steer", Kind: "user", Phase: "steer", Text: "Move the brief to 9 from tomorrow", StartedAtMs: start + 20000},
			{ID: "t2-answer", Kind: "assistant", Status: "completed", Text: "Done. The brief runs at 09:00 from tomorrow.", StartedAtMs: start + 30000},
		}},
	)
	placeholder := tx.BotsMessagePlaceholder("Assistant")
	if !tt.HasText(placeholder) || tt.HasText(tx.AgentComposerPlaceholder()) {
		t.Fatalf("the composer should invite a message to the bot; texts=%v", tt.Texts())
	}
	if tt.HasText("Default Model") {
		t.Fatalf("a bot chat shows no model picker; texts=%v", tt.Texts())
	}
	for _, tool := range []string{tx.WorkspaceForceRefreshTooltip(), tx.WorkspaceMenuTooltip(), tx.WorkspaceToggleTerminalTooltip(), tx.WorkspaceToggleChangesTooltip()} {
		if hasVisibleAccess(tt, tool) {
			t.Fatalf("a bot chat header shows the workspace tool %q", tool)
		}
	}
	if !hasVisibleAccess(tt, tx.BotsScreen()) {
		t.Fatal("the bot chat header misses the screen")
	}
	// A message the user steered into the routine, and the reply, stay in
	// the conversation while the routine's own steps stay out.
	for _, want := range []string{"Move the brief to 9 from tomorrow", "Done. The brief runs at 09:00 from tomorrow."} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in the running routine; texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText("kong session list") {
		t.Fatalf("the routine's steps should stay out; texts=%v", tt.Texts())
	}
	// Every message in a bot chat steers, so none is marked as one.
	if tt.HasText(tx.AgentSteeredBadge()) {
		t.Fatalf("a bot chat marks no message as steered; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-steered", tt)

	inBounds, ok := tt.Find(placeholder)
	if !ok {
		t.Fatalf("missing the composer placeholder; texts=%v", tt.Texts())
	}
	tt.ClickAt(inBounds.X+16, inBounds.Y+inBounds.H/2)
	tt.Frame()
	tt.Type("Also skip weekends")
	tt.Frame()
	if hasVisibleAccess(tt, tx.AgentQueueButton()) {
		t.Fatalf("a bot chat offers no queue")
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-typing-while-working", tt)
	tt.Key(0, ui.KeyEnter)
	for i := 0; i < 4; i++ {
		tt.Frame()
	}
	if len(steered) != 1 || !strings.Contains(steered[0], "Also skip weekends") || gw.CallCount("agent.turn.enqueue") != 0 {
		t.Fatalf("a message sent while the bot works should steer it: steered=%q enqueued=%d", steered, gw.CallCount("agent.turn.enqueue"))
	}
}

// TestBotNoticeOpensItsChat shows a bot's message as Kong's own notice, counts
// the bot once in the Dock badge, and opens the chat from the notice.
func TestBotNoticeOpensItsChat(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedPhoneBots(a, gw, testAssistant(), testBot("b2", "Researcher", 2, func(v *agentproto.BotView) { v.UnreadCount = 1 }))
	tt.Frame()
	tt.Frame()
	a.showBotNotice(agentproto.BotNotice{BotID: "b2", ChatSessionID: "chat-b2", Title: "Researcher", Text: "Which account should I use?", NeedsYou: true})
	tt.Frame()
	if texts := strings.Join(tt.Texts(), "\n"); !strings.Contains(texts, "Which account should I use?") {
		t.Fatalf("the notice is missing; texts=%v", tt.Texts())
	}
	snapshotBothSchemes(t, a, tt, "desktop-bot-notice")
	ev, ok := a.shell().Notices.Events["bot-b2"]
	if !ok || ev.Status != "blocked" || !ev.Bot {
		t.Fatalf("notice = %+v, want one that waits for the user", ev)
	}
	if n := (&shellHost{a: a}).UnreadBotCount(); n != 1 {
		t.Fatalf("unread bots = %d, want 1", n)
	}
	clickNamed(t, tt, ui.RoleButton, tx.BotsOpenChat())
	if got := phoneFocusedChatSession(a); got != "chat-b2" {
		t.Fatalf("the notice opened %q, want the bot's chat", got)
	}

	// The system's notification opens it too, also before the list is here.
	a.subsystems.botNotices.openWhenHere = "b1"
	a.openNoticedBot()
	if got := phoneFocusedChatSession(a); got != "chat-b1" {
		t.Fatalf("the system notification opened %q, want the bot's chat", got)
	}
	a.showBotNotice(agentproto.BotNotice{BotID: "b2", Clear: true})
	if _, ok := a.shell().Notices.Events["bot-b2"]; ok {
		t.Fatal("the notice stayed after the bot was read")
	}
}

// TestBotApprovalCardInTheChat shows what Auto Review left to the user above
// the composer of the bot's chat, opens the rule that stopped it, and answers
// with Always allow.
func TestBotApprovalCardInTheChat(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedBotHost(a, gw, nil, nil, testAssistant())
	review := agentproto.BotReviewSettings{UpdatedAtMs: 5, Rules: []agentproto.BotReviewRule{{ID: "r1", Text: "push to main", Action: agentproto.BotReviewAskFirst}}}
	a.bots().ApplyList(localServerID, agentproto.BotListResult{Bots: []agentproto.BotView{testAssistant()}, Review: review})
	var decision agentproto.RequestDecision
	gw.Handle("agent.request.respond", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in struct {
			Decision agentproto.RequestDecision `json:"decision"`
		}
		err := json.Unmarshal(params, &in)
		decision = in.Decision
		return map[string]any{"ok": true}, err
	})
	nowMs := time.Now().UnixMilli()
	denied := agentproto.BotReviewRecord{Outcome: agentproto.BotReviewDenied, Title: "Delete the old branches", Detail: "git push origin --delete old-nav old-footer"}
	openDesktopBotChat(a, gw, tt, "turn-1", agentproto.HydrateTurn{
		TurnID: "turn-1", Status: "in_progress", Items: []agentproto.TurnItem{
			{ID: "u1", Kind: "user", Text: "Clean up the website repository and publish it", Status: "completed"},
			{ID: "c1", Kind: "command", Command: "git status", Status: "completed", ApprovalOutcome: "accepted", HandlerAttribution: agentproto.HandledByAutoReview},
			{ID: "e1", Kind: "scheduler_event", Status: "completed", SchedulerEvent: &agentproto.SchedulerEventMeta{
				Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventReview, Title: denied.Title, TargetTurnID: "turn-1", CreatedAtMs: nowMs,
				Bot: &agentproto.BotEventDetail{BotID: "b1", Review: &denied},
			}},
			{ID: "a1", Kind: "commentary", Text: "I kept those branches. The site builds, so I can publish it now.", Status: "completed"},
		},
	})
	chat := kit.QualifyServerEntityID(localServerID, "chat-b1")
	ask := func(req agentproto.PendingRequest) {
		t.Helper()
		req.SessionID = "chat-b1"
		sv := a.chatCtrl().State.EnsureSessionView(chat)
		sv.PendingRequests = []agentproto.PendingRequest{req}
		for range 4 {
			tt.Frame()
		}
	}
	ask(agentproto.PendingRequest{ID: "q1", Kind: agentproto.PendingRequestCommandExecution, Command: "git push origin main", Cwd: "/Users/sam/site", Review: &agentproto.RequestReview{
		Title: "Publish the website", Why: "A push to main puts the site online.", Warnings: []string{agentproto.BotReviewCannotUndo}, Rule: "Push to the main branch of the website repository",
	}})
	for _, want := range []string{"Publish the website", "A push to main puts the site online.", tx.BotsReviewCannotUndo(), denied.Title, tx.BotsReviewDenied()} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q, texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText(tx.AgentReqOutcomeAccepted()) {
		t.Fatal("what Auto Review let run reads as an approval")
	}
	snapshotBothSchemes(t, a, tt, "desktop-bots-approval")
	clickNamed(t, tt, ui.RoleButton, tx.BotsReviewAlwaysAllow())
	if decision.Action != "accept" || !decision.AlwaysAllow || decision.HandlerAttribution != "user" {
		t.Fatalf("decision = %+v", decision)
	}

	ask(agentproto.PendingRequest{ID: "q2", Kind: agentproto.PendingRequestCommandExecution, Command: "git push origin main", Review: &agentproto.RequestReview{
		Title: "Publish the website", AskRuleID: "r1", AskRule: "push to main",
	}})
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.BotsReviewRuleEdit()); !ok {
		t.Fatalf("no way to the rule that stopped the bot, texts=%v", tt.Texts())
	}
}

// TestNoNewSessionInTheBotsFolder keeps sessions of the user's own out of the
// hidden project of the bots, also while a bot's chat is open.
func TestNoNewSessionInTheBotsFolder(t *testing.T) {
	for _, c := range []struct {
		name     string
		projects []agentproto.Project
		want     string
	}{
		{"with a project", []agentproto.Project{{ID: "p1", Name: "Alpha", RootPath: "/tmp/alpha"}}, "p1"},
		{"without one", nil, ""},
	} {
		a, gw, tt, _ := newBotsDesktopTestApp(t)
		seedBotHost(a, gw, c.projects, nil, testAssistant())
		openDesktopBotChat(a, gw, tt, "")
		chat := a.chatCtrl()
		proj, _ := chat.AgentPreferredNewSessionProject()
		if _, id := kit.SplitServerEntityID(proj.ID); id != c.want {
			t.Errorf("%s: a new session starts in %q, want %q", c.name, id, c.want)
		}
		layout := a.wsCtrl().EnsureLayout()
		blk := chat.PrimaryChatBlockInWindow(layout.ActiveWindow())
		chat.SwitchChatBlockToDraft(blk, "")
		proj, _ = chat.AgentPaneProject(blk)
		if _, id := kit.SplitServerEntityID(proj.ID); id != c.want {
			t.Errorf("%s: the empty pane shows project %q, want %q", c.name, id, c.want)
		}
	}
}

func TestFailedBotTurnShowsItsErrorInView(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedBotHost(a, gw, nil, nil, testAssistant())
	var history []agentproto.HydrateTurn
	for i := range 4 {
		id := string(rune('a' + i))
		history = append(history, agentproto.HydrateTurn{TurnID: "t-" + id, Status: "completed", Items: []agentproto.TurnItem{
			{ID: "u-" + id, Kind: "user", Text: "Question " + id},
			{ID: "r-" + id, Kind: "assistant", Text: strings.Repeat("A long answer. ", 120)},
		}})
	}
	gw.Handle("agent.turn.start", func(context.Context, string, json.RawMessage) (any, error) {
		return map[string]any{"turn_id": "t-failed"}, nil
	})
	openDesktopBotChat(a, gw, tt, "", history...)
	chat := a.chatCtrl()
	blk := chat.PrimaryChatBlockInWindow(a.wsCtrl().EnsureLayout().ActiveWindow())
	pv := chat.State.EnsurePaneView(blk.ID)
	chat.AgentSubmitPrompt(blk.ID, "Please read this picture", false)
	for range 4 {
		tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
	const failure = "unexpected status 402 Payment Required"
	for _, ev := range []agentproto.SessionEvent{
		{Type: "turn_started", TurnID: "t-failed"},
		{Type: "item_completed", TurnID: "t-failed", ItemID: "u-failed", Status: "user", Text: "Please read this picture"},
		{Type: "error", TurnID: "t-failed", Error: failure},
		{Type: "turn_completed", TurnID: "t-failed", Status: "failed", Error: failure, WillContinue: true},
	} {
		ev.SessionID = blk.SessionID
		chat.ApplyAgentSessionEvent(ev)
		for range 3 {
			tt.Frame()
		}
	}
	// The server settles a bot's turn before it calls the session failed, and
	// says so only in the session list.
	snap := chat.State.Index
	snap.Sessions = slices.Clone(snap.Sessions)
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == blk.SessionID {
			snap.Sessions[i].Status, snap.Sessions[i].LastError = "error", failure
		}
	}
	chat.ApplyAgentIndex(snap)
	for range 3 {
		tt.Frame()
	}
	vp := pv.MdLayout.ChatViewportBounds
	retry, ok := tt.Find(tx.AgentRetryAction())
	if !ok || retry.Y+retry.H > vp.Y+vp.H {
		t.Fatalf("the error is out of view: %+v in %+v, pin %q, bottom %v, y %.0f of %.0f", retry, vp, pv.ScrollAnchor.PinnedTopStageKey, pv.Creating.PinnedBottom, pv.Scroll.Y, pv.Scroll.MaxY)
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "bots-failed-turn", tt)
}
