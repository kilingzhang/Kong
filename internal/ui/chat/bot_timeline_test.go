package chat

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// routineTurn is a turn a routine started: the hidden prompt, a command, the
// say call, and the bot's last message.
func routineTurn(turnID, lastMessage string) []*AgentRenderItem {
	return []*AgentRenderItem{
		{ID: turnID + "-start", TurnID: turnID, Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceBotRoutine, Text: "Morning brief"},
		{ID: turnID + "-cmd", TurnID: turnID, Kind: "command", Command: "git status", Status: "completed"},
		// Codex runs say on the direct entry of Kong's server.
		{ID: turnID + "-tool", TurnID: turnID, Kind: "mcp_tool", ToolServer: "kong-ctrlmcp-direct", ToolName: agentproto.CtrlMCPToolBotSay, Status: "completed"},
		{ID: turnID + "-last", TurnID: turnID, Kind: "assistant", Text: lastMessage, Completed: true, Status: "completed"},
	}
}

func botReport(turnID, status, text string) *AgentRenderItem {
	return &AgentRenderItem{ID: turnID + "-report", TurnID: turnID, Kind: "scheduler_event", SchedulerEvent: &agentproto.SchedulerEventMeta{
		Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventReport, TargetTurnID: turnID, CreatedAtMs: 1000,
		Bot: &agentproto.BotEventDetail{BotID: "b1", Status: status, Text: text, RoutineName: "Morning brief"},
	}}
}

func botOfferEvent(turnID string, o agentproto.BotOffer) *AgentRenderItem {
	return &AgentRenderItem{ID: turnID + "-offer-" + o.ID, TurnID: turnID, Kind: "scheduler_event", SchedulerEvent: &agentproto.SchedulerEventMeta{
		Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventOffer, CreatedAtMs: 1000,
		Bot: &agentproto.BotEventDetail{BotID: "b1", Offer: &o},
	}}
}

func botCardEvent(turnID, id string, rec agentproto.BotCardRecord) *AgentRenderItem {
	return &AgentRenderItem{ID: id, TurnID: turnID, Kind: "scheduler_event", SchedulerEvent: &agentproto.SchedulerEventMeta{
		Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventCard, Title: rec.Title, TargetTurnID: turnID, CreatedAtMs: 1000,
		Bot: &agentproto.BotEventDetail{BotID: "b1", Card: &rec},
	}}
}

func userSays(turnID, text string) *AgentRenderItem {
	return &AgentRenderItem{ID: turnID + "-user", TurnID: turnID, Kind: "user", Text: text}
}

// rowsOf names the rows a projection shows.
func rowsOf(items []*AgentRenderItem) string {
	var out []string
	for _, it := range items {
		name := it.ID
		if it.Source == botLiveRunSource {
			name = "live:" + it.Text
		} else if it.Source == botAutoStartSource {
			name = "start:" + it.TurnID
		} else if it.Phase != "" {
			name += "(" + it.Phase + ")"
		}
		out = append(out, name)
	}
	return strings.Join(out, " ")
}

// Talk beside a check-in shows with its answer and leaves the check-in hidden.
// A message that went into the check-in opens it.
func TestTalkBesideATurnOfItsOwn(t *testing.T) {
	aside := userSays("t1", "hey")
	aside.Source = agentproto.TurnItemSourceBotAside
	reply := &AgentRenderItem{ID: "side", TurnID: "t1", Kind: "scheduler_event", SchedulerEvent: &agentproto.SchedulerEventMeta{
		Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventSideReply, TargetTurnID: "t1",
		Bot: &agentproto.BotEventDetail{BotID: "b1", Status: agentproto.BotReportMessage, Text: "hey!"},
	}}
	turn := routineTurn("t1", "Nothing new.")
	items := slices.Concat(turn[:2], []*AgentRenderItem{aside, reply}, turn[2:])
	if got := rowsOf(projectBotTurns(slices.Concat(items, []*AgentRenderItem{botReport("t1", agentproto.BotReportQuiet, "")}), "")); got != "start:t1 t1-user bot-message-side" {
		t.Errorf("after a quiet one the chat shows %q", got)
	}
	if got := rowsOf(projectBotTurns(items, "t1")); got != "live:Morning brief t1-user bot-message-side" {
		t.Errorf("while it runs the chat shows %q", got)
	}
	aside.Source = ""
	if got := rowsOf(projectBotTurns(items, "t1")); !strings.HasSuffix(got, "t1-last") {
		t.Errorf("once the turn has the message the chat shows %q", got)
	}
}

// What Kong tells the bot in the middle of a turn is no message of the user's.
// Antigravity lists it as one, which would open a check-in's work.
func TestKongsNoteToTheBotNeverShows(t *testing.T) {
	note := userSays("t1", "<kong_scheduler_context>\nThe build is green.\n</kong_scheduler_context>")
	turn := routineTurn("t1", "Nothing new.")
	items := slices.Concat(turn[:2], []*AgentRenderItem{note}, turn[2:])
	if got, want := rowsOf(projectBotTurns(items, "t1")), rowsOf(projectBotTurns(turn, "t1")); got != want {
		t.Errorf("while it runs the chat shows %q, want %q", got, want)
	}
	asked := []*AgentRenderItem{userSays("t2", "Paint the shed"), {ID: "note", TurnID: "t2", Kind: "user", Text: note.Text}, {ID: "answer", TurnID: "t2", Kind: "assistant", Text: "Done."}}
	if got := rowsOf(projectBotTurns(asked, "")); got != "t2-user answer" {
		t.Errorf("the user's turn shows %q", got)
	}
}

// A message a bot wrote at the end of a turn nobody asked for, without
// deciding with say, is the turn's own: it shows once, and offers its reason.
func TestUnaskedTurnMessageOffersItsReason(t *testing.T) {
	report := botReport("t1", agentproto.BotReportMessage, "")
	report.SchedulerEvent.Bot.SayingID, report.SchedulerEvent.Bot.Why = "say-1", "Its work ended with this message."
	out := projectBotTurns(slices.Concat(routineTurn("t1", "The deploy failed."), []*AgentRenderItem{report}), "")
	if got := rowsOf(out); got != "start:t1 t1-cmd t1-last" {
		t.Fatalf("the chat shows %q", got)
	}
	if last := out[len(out)-1]; last.Unasked == nil || last.Unasked.SayingID != "say-1" {
		t.Fatalf("the message does not name its record: %+v", last.Unasked)
	}
	// A turn the user asked for offers none.
	asked := []*AgentRenderItem{userSays("t0", "What needs me?"), {ID: "t0-last", TurnID: "t0", Kind: "assistant", Text: "Nothing yet.", Completed: true}}
	for _, it := range projectBotTurns(slices.Concat(asked, routineTurn("t1", "The deploy failed."), []*AgentRenderItem{report}), "") {
		if it.TurnID == "t0" && it.Unasked != nil {
			t.Fatalf("an answer offers a reason: %s", it.ID)
		}
	}
}

func TestProjectBotTurns(t *testing.T) {
	asked := []*AgentRenderItem{userSays("t0", "What needs me?"), {ID: "t0-last", TurnID: "t0", Kind: "assistant", Text: "Nothing yet.", Completed: true}}
	offer := agentproto.BotOffer{ID: "o1", Kind: agentproto.BotOfferWork, Title: "Clean up old branches"}
	join := func(parts ...[]*AgentRenderItem) []*AgentRenderItem { return slices.Concat(parts...) }
	one := func(it *AgentRenderItem) []*AgentRenderItem { return []*AgentRenderItem{it} }
	work := func(turn, id string) *AgentRenderItem {
		return &AgentRenderItem{ID: id, TurnID: turn, Kind: "command"}
	}

	for _, tc := range []struct {
		name   string
		items  []*AgentRenderItem
		active string
		want   string
	}{
		{"a chat without any of this stays as it is", asked, "", "t0-user t0-last"},
		{"a quiet turn leaves nothing",
			join(asked, routineTurn("t1", "Nothing new"), one(botReport("t1", agentproto.BotReportQuiet, ""))), "",
			"t0-user t0-last"},
		{"the last message shows when the report has none",
			join(asked, routineTurn("t1", "Two PRs merged"), one(botReport("t1", agentproto.BotReportMessage, ""))), "",
			"t0-user t0-last start:t1 t1-cmd t1-last"},
		{"the report's message shows in place of the last one",
			join(routineTurn("t1", "Done."), one(botReport("t1", agentproto.BotReportNeedsYou, "The release is blocked"))), "",
			"start:t1 t1-cmd t1-last(commentary) bot-message-t1-report"},
		{"a turn that ended without a report reads as a message too",
			routineTurn("t1", "Two PRs merged"), "", "start:t1 t1-cmd t1-last"},
		{"a running turn is one row",
			join(asked, routineTurn("t1", "")[:2]), "t1", "t0-user t0-last live:Morning brief"},
		{"everything shows from the user's message on",
			join(routineTurn("t1", "")[:2], one(userSays("t1", "And the website?")), one(&AgentRenderItem{ID: "t1-cmd2", TurnID: "t1", Kind: "command"})), "t1",
			"t1-user t1-cmd2"},
		{"a quiet report does not hide what the user was told",
			join(routineTurn("t1", "")[:2], one(userSays("t1", "Hi")), one(&AgentRenderItem{ID: "t1-hi", TurnID: "t1", Kind: "assistant", Text: "Hi!", Completed: true}), one(botReport("t1", agentproto.BotReportQuiet, ""))), "",
			"t1-user t1-hi"},
		{"an offer follows the turn that made it",
			join(asked[:1], one(botOfferEvent("t0", offer)), asked[1:], one(userSays("t2", "Thanks"))), "",
			"t0-user t0-last bot-offer-o1 t2-user"},
		{"an offer shows after a quiet turn",
			join(routineTurn("t1", ""), one(botOfferEvent("t1", offer)), one(botReport("t1", agentproto.BotReportQuiet, ""))), "",
			"bot-offer-o1"},
		{"how a card ended stays where it happened",
			join(asked[:1], one(botCardEvent("t0", "r1", agentproto.BotCardRecord{Outcome: agentproto.BotCardDenied})), asked[1:]), "",
			"t0-user bot-card-r1 t0-last"},
		{"after the turn it stands between the work and the answer",
			join(asked[:1], one(work("t0", "a")), one(botCardEvent("t0", "r1", agentproto.BotCardRecord{Outcome: agentproto.BotCardDenied})), one(work("t0", "b")), asked[1:]), "",
			"t0-user a b bot-card-r1 t0-last"},
		{"while the turn runs it stays in its place",
			join(asked[:1], one(work("t0", "a")), one(botCardEvent("t0", "r1", agentproto.BotCardRecord{Outcome: agentproto.BotCardDenied})), one(work("t0", "b"))), "t0",
			"t0-user a bot-card-r1 b"},
		{"a run the user wrote into before it said anything leaves nothing",
			join(routineTurn("t1", "")[:2], one(userSays("t1", "Hi")), one(work("t1", "a")), one(&AgentRenderItem{ID: "t1-hi", TurnID: "t1", Kind: "assistant", Text: "Hi!", Completed: true})), "",
			"t1-user a t1-hi"},
		{"a quiet turn still shows what was stopped",
			join(asked, routineTurn("t1", "")[:2], one(botCardEvent("t1", "r1", agentproto.BotCardRecord{Outcome: agentproto.BotCardExpired})), routineTurn("t1", "")[2:], one(botReport("t1", agentproto.BotReportQuiet, ""))), "",
			"t0-user t0-last start:t1 bot-card-r1"},
		{"a running turn shows it under its one row",
			join(routineTurn("t1", "")[:2], one(botCardEvent("t1", "r1", agentproto.BotCardRecord{Outcome: agentproto.BotCardExpired}))), "t1",
			"live:Morning brief bot-card-r1"},
		{"what Kong wrote for the user when they handed back is a line",
			join(asked, one(&AgentRenderItem{ID: "t2-user", TurnID: "t2", Kind: "user", Text: "I am done in your browser.", ClientMessageID: agentproto.BotHandoverIDPrefix + "1"}), one(work("t2", "t2-cmd"))), "",
			"t0-user t0-last start:t2 t2-cmd"},
		{"what Kong wrote for the user when they saved a key does not show",
			join(asked, one(&AgentRenderItem{ID: "t2-user", TurnID: "t2", Kind: "user", Text: "I saved it.", ClientMessageID: agentproto.BotSecretIDPrefix + "1"}), one(work("t2", "t2-cmd"))), "",
			"t0-user t0-last start:t2 t2-cmd"},
		{"a turn the user started shows its work",
			join(asked[:1], one(&AgentRenderItem{ID: "t0-cmd", TurnID: "t0", Kind: "command"})), "t0", "t0-user t0-cmd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := rowsOf(projectBotTurns(tc.items, tc.active)); got != tc.want {
				t.Fatalf("rows = %s\nwant   %s", got, tc.want)
			}
		})
	}
}

// TestNewChatDividerStaysBetweenTheChats covers history after New chat, which
// files the old reports and the divider in one turn.
func TestNewChatDividerStaysBetweenTheChats(t *testing.T) {
	report := botReport("gone", agentproto.BotReportNeedsYou, "The release is blocked")
	report.TurnID = "old"
	items := []*AgentRenderItem{
		report,
		{ID: "divider", TurnID: "old", Kind: "scheduler_event", SchedulerEvent: &agentproto.SchedulerEventMeta{
			Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventNewChat, CreatedAtMs: 2000,
		}},
		userSays("new", "Rename the CI bot"),
	}
	if got, want := rowsOf(projectBotTurns(items, "")), "start:gone bot-message-gone-report divider new-user"; got != want {
		t.Fatalf("rows = %s, want %s", got, want)
	}
}

// botChatHost gives the bot chat rows a bot on this computer.
type botChatHost struct {
	*fakeChatHost
	bots   *agentchat.BotsController
	toasts []string
}

func (h *botChatHost) Bots() *agentchat.BotsController    { return h.bots }
func (h *botChatHost) ScaledDocFont(size float32) float32 { return size }
func (h *botChatHost) MonoFontFamily() string             { return kit.SystemCodeFont }
func (h *botChatHost) QueueToast(kind, title, detail string) {
	h.toasts = append(h.toasts, title+": "+detail)
}

// drawBotRows draws rows of the projection as the chat does.
func drawBotRows(ctrl *Controller, tx locales.Messages, sv *SessionView, items func() []*AgentRenderItem) {
	cp := testPane(ctrl, &kit.UIBlock{ID: "blk", SessionID: "chat-b1"}, 560)
	cp.Tx, cp.Sv, cp.Bot = tx, sv, true
	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(20), style.Background(cp.P.Canvas)).Children(func() {
		live.Each(func() []botLine {
			turn := make([]AgentTurnSegment, len(items()))
			for i, it := range items() {
				turn[i].NotificationItem = it
			}
			return cp.botLines(botTurnAt{Key: "t", Turn: turn, Latest: true, Seen: map[string]bool{}})
		}, func(line botLine) botLineKey { return line.Key }, cp.botLine)
	})
}

// offerServer is the computer the bot lives on.
type offerServer struct {
	list    agentproto.BotListResult
	answers []agentproto.BotOfferAnswerInput
}

func (*offerServer) NormalizeServerID(string) string            { return kit.LocalServerID }
func (*offerServer) QualifyServerEntityID(_, raw string) string { return raw }
func (*offerServer) HasControlBackendFor(string) bool           { return true }
func (*offerServer) ServerIDs() []string                        { return []string{kit.LocalServerID} }
func (*offerServer) ServerLabel(sid string) string              { return sid }
func (*offerServer) RunAgentRPC(fn func())                      { fn() }
func (*offerServer) PostUIUpdate(fn func())                     { fn() }
func (*offerServer) InvalidateAllWindows()                      {}
func (s *offerServer) CallServerNode(_ context.Context, _, _ string, params, out any) error {
	if in, ok := params.(agentproto.BotOfferAnswerInput); ok {
		s.answers = append(s.answers, in)
	}
	if list, ok := out.(*agentproto.BotListResult); ok {
		*list = s.list
	}
	return nil
}

func TestBotChatRowsAndOfferAnswers(t *testing.T) {
	tx := locales.In("en")
	work := agentproto.BotOffer{ID: "o1", Kind: agentproto.BotOfferWork, Title: "Clean up old branches", Detail: "Nine branches were merged more than a month ago. I can delete them on this computer and on GitHub.", State: agentproto.BotOfferOpen}
	routine := agentproto.BotOffer{ID: "o2", Kind: agentproto.BotOfferRoutine, Title: "A morning brief", State: agentproto.BotOfferOpen, Routine: &agentproto.BotRoutine{
		Name: "Morning brief", Instruction: "Tell me what needs me, what finished, and what is still running.",
		Triggers: []agentproto.BotTrigger{{Type: agentproto.BotTriggerSchedule, TimeOfDay: "08:30", Weekdays: []int{1, 2, 3, 4, 5}}},
	}}
	past := agentproto.BotOffer{ID: "o3", Kind: agentproto.BotOfferWork, Title: "Update the changelog", State: agentproto.BotOfferDismissed}
	server := &offerServer{list: agentproto.BotListResult{TimeZone: "Asia/Shanghai", Bots: []agentproto.BotView{{
		Bot: agentproto.Bot{ID: "b1", Name: "Assistant", Primary: true, ChatSessionID: "chat-b1"}, Offers: []agentproto.BotOffer{past, work, routine},
	}}}}
	host := &botChatHost{fakeChatHost: newFakeChatHost(), bots: agentchat.NewBotsController(server)}
	ctrl, _ := newTestChatController(host.fakeChatHost)
	ctrl.Host = host
	items := projectBotTurns([]*AgentRenderItem{
		botOfferEvent("t1", past), botOfferEvent("t1", work), botOfferEvent("t1", routine), routineTurn("t2", "")[0],
	}, "t2")
	sv := &SessionView{}
	tt := ui.NewTester(func() { drawBotRows(ctrl, tx, sv, live.Just(items)) }, 600, 560)
	shot := func(name string) {
		dir := os.Getenv("KONG_RENDER_DIR")
		if dir == "" {
			return
		}
		tt.Advance(time.Second)
		if f, err := os.Create(filepath.Join(dir, name)); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}
	tt.Frame()
	tt.Frame()
	shot("bot-offers-light.png")
	for _, want := range []string{"Morning brief", tx.BotsOfferRoutine(), work.Detail, routine.Routine.Instruction, tx.BotsOfferSaidNo()} {
		if !tt.HasText(want) {
			t.Fatalf("%q is missing, texts=%v", want, tt.Texts())
		}
	}

	if err := tt.Click(tx.BotsOfferYes()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(tx.BotsOfferDismiss()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	want := []agentproto.BotOfferAnswerInput{{BotID: "b1", OfferID: "o1", Accept: true}, {BotID: "b1", OfferID: "o2"}}
	if !slices.Equal(server.answers, want) {
		t.Fatalf("answers = %+v, want %+v", server.answers, want)
	}
	for _, label := range []string{tx.BotsOfferSaidYes(), tx.BotsOfferDismissed()} {
		if !tt.HasText(label) {
			t.Fatalf("an answered offer should say %q, texts=%v", label, tt.Texts())
		}
	}
	for _, label := range []string{tx.BotsOfferYes(), tx.BotsOfferAdd()} {
		if _, ok := tt.AccessByRole(ui.RoleButton, label); ok {
			t.Fatalf("an answered offer still has its %q button", label)
		}
	}
	if len(host.toasts) != 0 {
		t.Fatalf("toasts = %q", host.toasts)
	}
	tt.SetDark(true)
	tt.Frame()
	shot("bot-offers-dark.png")
}

// TestBotCardRows shows how each kind of card ends in the chat.
func TestBotCardRows(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		tx := locales.In(lang)
		records := []agentproto.BotCardRecord{
			{Outcome: agentproto.BotCardAllowed, Title: "git push origin main", Detail: "git push origin main", Why: "It publishes three commits."},
			{Outcome: agentproto.BotCardSaved, Title: "Run the tests", Detail: "go test ./...", Computer: &agentproto.CardComputer{ID: "laptop", Name: "Sam's laptop"}},
			{Outcome: agentproto.BotCardDenied, Title: "Delete the old backups", Detail: "rm -rf ~/backups/2024\nrm -rf ~/backups/2025"},
			{Outcome: agentproto.BotCardClosed, Title: "Email the receipt to finance", Detail: "gmail: send_email"},
		}
		var events []*AgentRenderItem
		for i, rec := range records {
			events = append(events, botCardEvent("t1", "r"+string(rune('1'+i)), rec))
		}
		server := &offerServer{list: agentproto.BotListResult{Bots: []agentproto.BotView{{Bot: agentproto.Bot{ID: "b1", ChatSessionID: "chat-b1"}}}}}
		host := &botChatHost{fakeChatHost: newFakeChatHost(), bots: agentchat.NewBotsController(server)}
		ctrl, _ := newTestChatController(host.fakeChatHost)
		ctrl.Host = host
		items := projectBotTurns(events, "")
		sv := &SessionView{}
		tt := ui.NewTester(func() { drawBotRows(ctrl, tx, sv, live.Just(items)) }, 560, 560)
		shot := func(name string) {
			dir := os.Getenv("KONG_RENDER_DIR")
			if dir == "" {
				return
			}
			tt.Advance(time.Second)
			if f, err := os.Create(filepath.Join(dir, "bot-cards-"+lang+name+".png")); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
		tt.Frame()
		shot("")
		line := func(i int, outcome string) string { return records[i].Title + " · " + outcome }
		for _, want := range []string{
			line(0, tx.BotsCardAllowedOnce()), line(1, tx.BotsComputerOpened("Sam's laptop")), line(2, tx.BotsCardDenied()), line(3, tx.BotsCardExpired()),
		} {
			if !tt.HasText(want) {
				t.Errorf("%q is missing, texts=%v", want, tt.Texts())
			}
		}
		if tt.HasText(records[0].Why) {
			t.Error("the reason waits for a click")
		}
		if err := tt.Click(line(0, tx.BotsCardAllowedOnce())); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Frame()
		if !tt.HasText(records[0].Why) || !tt.HasText(records[0].Detail) {
			t.Errorf("a click shows what was asked and why, texts=%v", tt.Texts())
		}
		tt.SetDark(true)
		tt.Frame()
		shot("-dark")
	}
}

// TestBotPresencePassesOverHooks keeps a running hook of the model from
// reading as the bot's own work.
func TestBotPresencePassesOverHooks(t *testing.T) {
	sv := &SessionView{ActiveTurnID: "t1", Items: []*AgentRenderItem{
		userSays("t1", "Are you there?"),
		{ID: "h1", TurnID: "t1", Kind: "hook", Status: "in_progress", ToolName: "sessionStart"},
	}}
	if doing, step := botPresence(locales.In("en"), "", sv); doing != kit.BotThinks || step != "" {
		t.Fatalf("presence = %v %q, want only thinking", doing, step)
	}
}

// A quick answer beside a turn shows while the turn runs, also one that Kong
// started, and stays where it was said.
func TestSideReplyShowsWhileTheTurnRuns(t *testing.T) {
	side := botReport("t1", agentproto.BotReportMessage, "nearly there")
	side.SchedulerEvent.EventKind = agentproto.BotEventSideReply
	items := []*AgentRenderItem{userSays("t1", "Paint the shed"), userSays("t1", "how is it going?"), side}
	for _, active := range []string{"t1", ""} {
		got := projectBotTurns(items, active)
		if len(got) != 3 || !isBotAnswer(got[2]) || got[2].Text != "nearly there" || got[2].TurnID != "t1" {
			t.Fatalf("with %q running the chat shows %s", active, rowsOf(got))
		}
	}
}

// The hidden turn in which a bot keeps a promise reads like any turn it
// started: what set it off never shows.
func TestFollowupPromptNeverShows(t *testing.T) {
	start := &AgentRenderItem{ID: "t2-start", TurnID: "t2", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceBotFollowup, Text: "Follow up"}
	quiet := projectBotTurns([]*AgentRenderItem{start, botReport("t2", agentproto.BotReportQuiet, "")}, "")
	if len(quiet) != 0 {
		t.Fatalf("a quiet one shows %s", rowsOf(quiet))
	}
	for _, it := range projectBotTurns([]*AgentRenderItem{start, botReport("t2", agentproto.BotReportMessage, "found it")}, "") {
		if it.Text == "Follow up" {
			t.Fatal("the prompt shows in the chat")
		}
	}
}

// TestRoutineChangeCard shows a change to a routine the bot has: what it is
// about, what would be different, and the user's answer.
func TestRoutineChangeCard(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		tx := locales.In(lang)
		was := agentproto.BotRoutine{ID: "rt_1", BotID: "b1", Name: "Health check", Instruction: "Look at the servers. Without a change, bot_report quiet."}
		text := agentproto.BotOffer{
			ID: "o1", Kind: agentproto.BotOfferRoutine, State: agentproto.BotOfferOpen, Was: &was,
			Title: tx.BotsRewordOfferTitle(was.Name), Detail: tx.BotsRewordOfferDetail(),
			Routine: &agentproto.BotRoutine{ID: "rt_1", BotID: "b1", Instruction: "Look at the servers.\nWithout a change, say with decision nothing."},
		}
		pace := agentproto.BotOffer{
			ID: "o2", Kind: agentproto.BotOfferRoutine, State: agentproto.BotOfferOpen, Was: &was,
			Title: "Look only when something changed", Detail: "Most runs found nothing new. A small check can start it only when there is news.",
			Routine: &agentproto.BotRoutine{ID: "rt_1", BotID: "b1", Triggers: []agentproto.BotTrigger{
				{Type: agentproto.BotTriggerWatch, Command: "uptime", EveryMinutes: 10}, {Type: agentproto.BotTriggerSchedule, TimeOfDay: "09:00"},
			}},
		}
		server := &offerServer{list: agentproto.BotListResult{TimeZone: "Asia/Shanghai", Bots: []agentproto.BotView{{
			Bot: agentproto.Bot{ID: "b1", Name: "Assistant", Primary: true, ChatSessionID: "chat-b1"}, Offers: []agentproto.BotOffer{text, pace},
		}}}}
		host := &botChatHost{fakeChatHost: newFakeChatHost(), bots: agentchat.NewBotsController(server)}
		ctrl, _ := newTestChatController(host.fakeChatHost)
		ctrl.Host = host
		items := projectBotTurns([]*AgentRenderItem{botOfferEvent("t1", text), botOfferEvent("t1", pace), routineTurn("t2", "")[0]}, "t2")
		sv := &SessionView{}
		for _, size := range []struct {
			name string
			w, h float32
		}{{"wide", 600, 480}, {"phone", 393, 620}} {
			tt := ui.NewTester(func() { drawBotRows(ctrl, tx, sv, live.Just(items)) }, size.w, size.h)
			for _, dark := range []bool{false, true} {
				tt.SetDark(dark)
				tt.Frame()
				tt.Frame()
				if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
					tt.Advance(time.Second)
					if f, err := os.Create(filepath.Join(dir, fmt.Sprintf("bot-change-%s-%s-dark=%v.png", lang, size.name, dark))); err == nil {
						_ = png.Encode(f, tt.Image())
						_ = f.Close()
					}
				}
			}
			if !tt.HasText(tx.BotsOfferRoutineChange()) || !tt.HasText(was.Name) || !tt.HasText(pace.Detail) || tt.HasText(tx.BotsOfferRoutine()+" · ") {
				t.Fatalf("texts = %v", tt.Texts())
			}
			if size.name == "phone" {
				if err := tt.Click(tx.BotsOfferChange()); err != nil {
					t.Fatal(err)
				}
				tt.Frame()
				if !tt.HasText(tx.BotsOfferChanged()) || len(server.answers) != 1 || !server.answers[0].Accept {
					t.Fatalf("answers = %+v, texts = %v", server.answers, tt.Texts())
				}
			}
		}
	}
}
