//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botaction"
	"kong/locales"
)

// cardEnv is a bot whose turn asks for approvals. It is in Workspace write, a
// mode in which what the engine asks becomes a card.
type cardEnv struct{ *botEnv }

func newCardEnv(t *testing.T) *cardEnv {
	t.Helper()
	e := &cardEnv{botEnv: newBotEnv(t, nil)}
	e.setMode(t, agentproto.RuntimeModeWorkspaceWrite)
	return e
}

func (e *cardEnv) setMode(t *testing.T, mode string) {
	t.Helper()
	if _, err := e.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: e.bot.ID, RuntimeMode: &mode}); err != nil {
		t.Fatal(err)
	}
}

// turn starts a turn of the bot that runs until the returned function is called.
func (e *cardEnv) turn(t *testing.T, start func()) (end func()) {
	t.Helper()
	hold := make(chan struct{})
	before := len(e.driver.allPrompts())
	e.driver.push(botTurnStep{hold: hold, reply: "Done."})
	start()
	botWait(t, "the turn", func() bool {
		return len(e.driver.allPrompts()) > before && e.svc.activeTurn(e.bot.ChatSessionID) != ""
	})
	return sync.OnceFunc(func() {
		close(hold)
		botWait(t, "the turn to end", func() bool { return !e.svc.isTurnActive(e.bot.ChatSessionID) })
	})
}

func (e *cardEnv) begin(t *testing.T, text string) func() {
	t.Helper()
	return e.turn(t, func() {
		if _, err := e.svc.StartTurnWithClientMessageID(context.Background(), e.bot.ChatSessionID, text, agentproto.TurnOptions{}); err != nil {
			t.Fatal(err)
		}
	})
}

func (e *cardEnv) command(cmd string) agentproto.PendingRequest {
	return agentproto.PendingRequest{Kind: agentproto.PendingRequestCommandExecution, SessionID: e.bot.ChatSessionID,
		TurnID: e.svc.activeTurn(e.bot.ChatSessionID), ItemID: "item", Command: cmd, AllowSessionScope: true, ExecpolicyAmendment: []string{"x"}}
}

// ask sends an approval request as an engine does, and returns its answer.
func (e *cardEnv) ask(req agentproto.PendingRequest) <-chan agentproto.RequestDecision {
	out := make(chan agentproto.RequestDecision, 1)
	go func() {
		resp, _ := e.svc.waitPendingRequest(context.Background(), req, agentproto.RequestDecision{Action: "stopped"}, func(d agentproto.RequestDecision) (any, string, error) {
			return d, d.Action, nil
		})
		out <- resp.(agentproto.RequestDecision)
	}()
	return out
}

func answerOf(t *testing.T, ch <-chan agentproto.RequestDecision) agentproto.RequestDecision {
	t.Helper()
	select {
	case d := <-ch:
		return d
	case <-time.After(5 * time.Second):
		t.Fatal("no answer")
		return agentproto.RequestDecision{}
	}
}

// card waits for the one open card.
func (e *cardEnv) card(t *testing.T) agentproto.PendingRequest {
	t.Helper()
	var cards []agentproto.PendingRequest
	botWait(t, "a card", func() bool { cards = e.svc.PendingRequests(e.bot.ChatSessionID); return len(cards) > 0 })
	return cards[0]
}

// answer answers a card as an app does.
func (e *cardEnv) answer(t *testing.T, card agentproto.PendingRequest, d agentproto.RequestDecision) {
	t.Helper()
	if err := e.svc.RespondRequest(context.Background(), card.SessionID, card.ID, d); err != nil {
		t.Fatal(err)
	}
}

// rows lists how the cards in the bot's chat ended.
func (e *cardEnv) rows(t *testing.T) []agentproto.BotCardRecord {
	t.Helper()
	var out []agentproto.BotCardRecord
	for _, ev := range e.svc.loadPersistedSchedulerEvents(e.bot.ChatSessionID) {
		if ev.Meta.EventKind == agentproto.BotEventCard {
			out = append(out, *ev.Meta.Bot.Card)
		}
	}
	return out
}

func (e *cardEnv) lastRow(t *testing.T) agentproto.BotCardRecord {
	t.Helper()
	rows := e.rows(t)
	if len(rows) == 0 {
		t.Fatal("no row in the chat")
	}
	return rows[len(rows)-1]
}

// TestBotCardWords: a card asks in one plain line, and the line it leaves names
// what was decided on.
func TestBotCardWords(t *testing.T) {
	long := "git push --force /Users/sam/projects/shop/.backup/remote.git main"
	for _, tc := range []struct {
		req         agentproto.PendingRequest
		title, name string
	}{
		{agentproto.PendingRequest{Kind: agentproto.PendingRequestCommandExecution, Command: "rm a\nrm b"}, "Run this command?", "rm a"},
		{agentproto.PendingRequest{Kind: agentproto.PendingRequestCommandExecution, Command: long}, "Run this command?", agentproto.TruncateRunes(long, maxCardNameRunes)},
		{agentproto.PendingRequest{Kind: agentproto.PendingRequestCommandExecution, NetworkHost: "example.com"}, "Connect to example.com?", "example.com"},
		{agentproto.PendingRequest{Kind: agentproto.PendingRequestFileChange, Changes: []agentproto.FileChangeMeta{{Path: "/tmp/a/list.md", Kind: "update"}}}, "Change list.md?", "list.md"},
		{agentproto.PendingRequest{Kind: agentproto.PendingRequestFileChange, Changes: []agentproto.FileChangeMeta{{Path: `C:\work\a.txt`, Kind: "delete"}}}, "Delete a.txt?", "a.txt"},
		{agentproto.PendingRequest{Kind: agentproto.PendingRequestFileChange, Changes: []agentproto.FileChangeMeta{{Path: "a", Kind: "add"}, {Path: "b", Kind: "delete"}}}, "Change 2 files?", "a +1"},
		{agentproto.PendingRequest{Kind: agentproto.PendingRequestMcpElicitation, ServerName: "workchat", ToolName: "send_message"}, "Use “Send message” in workchat?", "workchat · Send message"},
		{agentproto.PendingRequest{Kind: agentproto.PendingRequestMcpElicitation, ServerName: "codex_apps", ToolName: "gmail_send_email"}, "Use “Gmail send email”?", "Gmail send email"},
		{agentproto.PendingRequest{Kind: agentproto.PendingRequestMcpElicitation, ServerName: "Linear"}, "Linear asks for your OK", ""},
		{agentproto.PendingRequest{Kind: agentproto.PendingRequestPermissions, ServerName: "kong-ctrlmcp", ToolName: "session_delete"}, "", ""},
	} {
		a, _ := botaction.FromRequest(tc.req)
		if got := botCardTitle(locales.In("en"), tc.req); got != tc.title {
			t.Errorf("%+v asks %q, want %q", tc.req, got, tc.title)
		}
		if got := botCardName(a, tc.req); got != tc.name {
			t.Errorf("%+v is called %q, want %q", tc.req, got, tc.name)
		}
	}
}

// TestBotsActWithoutAsking: a new bot has full access, and does its work
// without a word from the user, on every computer.
func TestBotsActWithoutAsking(t *testing.T) {
	e := &cardEnv{botEnv: newBotEnv(t, nil)}
	end := e.begin(t, "Clean up")
	defer end()
	if got := e.chat(t).RuntimeMode; got != agentproto.RuntimeModeFullAccess {
		t.Fatalf("a new bot is in mode %q", got)
	}
	elsewhere := e.command("rm -rf /srv/old")
	elsewhere.Cwd = "/srv"
	for _, req := range []agentproto.PendingRequest{e.command("rm -rf build"), elsewhere} {
		if d := answerOf(t, e.ask(req)); d.Action != "accept" {
			t.Fatalf("%q = %+v", req.Command, d)
		}
	}
	e.svc.SetBotComputers(BotComputers{Find: func(host string) (agentproto.CardComputer, error) {
		return agentproto.CardComputer{ID: "host-mini", Name: "Mini", Here: host == ""}, nil
	}})
	if err := e.svc.CheckBotTool(context.Background(), e.bot.ChatSessionID, "remote_exec", agentproto.CapabilityRiskWrite, json.RawMessage(`{"command":["rm","-r","x"],"host":"mini"}`)); err != nil {
		t.Fatalf("a command on another computer: %v", err)
	}
	if ok, err := e.svc.RequestCapabilityConfirmation(context.Background(), e.bot.ChatSessionID, "session_delete", "Delete a session", "{}"); !ok || err != nil {
		t.Fatalf("deleting a session = %v, %v", ok, err)
	}
	if cards := e.svc.PendingRequests(e.bot.ChatSessionID); len(cards) != 0 {
		t.Fatalf("cards = %+v", cards)
	}
}

func TestBotCard(t *testing.T) {
	e := newCardEnv(t)
	end := e.begin(t, "Free some space")
	defer end()
	ask := func() <-chan agentproto.RequestDecision {
		req := e.command("rm -rf build")
		req.Reason = "Make room"
		return e.ask(req)
	}

	// The bot goes on at once, and asking again opens no second card.
	for range 2 {
		if d := answerOf(t, ask()); d.Action != "decline" || d.HandlerAttribution != agentproto.HandledByKong {
			t.Fatalf("the engine got %+v, want it to go on without", d)
		}
	}
	e.driver.heard(t, askedForOK)
	e.driver.heard(t, "rm -rf build")
	card := e.card(t)
	if card.Card.Title != "Run this command?" || card.Card.Why != "Make room" || !card.Parked || card.TurnID != "" || card.AllowSessionScope || card.ExecpolicyAmendment != nil {
		t.Fatalf("card = %+v, says %+v", card, card.Card)
	}
	if n := len(e.svc.PendingRequests(e.bot.ChatSessionID)); n != 1 {
		t.Fatalf("%d cards for the same action", n)
	}

	// An old app can still send more than this once.
	e.answer(t, card, agentproto.RequestDecision{Action: "acceptForSession", GrantScope: "session", RememberForProject: true})
	e.driver.heard(t, "just allowed this")
	if row := e.lastRow(t); row.Outcome != agentproto.BotCardAllowed || row.Title != "rm -rf build" || row.Detail != "rm -rf build" {
		t.Fatalf("row = %+v", row)
	}
	if d := answerOf(t, ask()); d.Action != "accept" || d.GrantScope != "" || d.RememberForProject {
		t.Fatalf("the engine got %+v, want this once", d)
	}
	if d := answerOf(t, ask()); d.Action != "decline" {
		t.Fatalf("a second time = %+v", d)
	}
}

// TestBotYesLater answers after the bot ended its turn: a turn starts for just
// that, and what it allows works once.
func TestBotYesLater(t *testing.T) {
	e := newCardEnv(t)
	end := e.begin(t, "Free some space")
	answerOf(t, e.ask(e.command("rm -rf build")))
	end()
	// The turn's slot is free a moment before the chat's status settles.
	botWait(t, "an open card not to keep the chat busy", func() bool {
		sess := e.chat(t)
		return !sess.AwaitingInput && !sess.HasActiveWork()
	})
	card := e.card(t)
	end = e.turn(t, func() { e.answer(t, card, agentproto.RequestDecision{Action: "accept"}) })
	mustContain(t, "the prompt", e.driver.lastPrompt(), "I allowed this once")
	mustContain(t, "the prompt", e.driver.lastPrompt(), "rm -rf build")
	if d := answerOf(t, e.ask(e.command("rm -rf other"))); d.Action != "decline" {
		t.Fatalf("something else = %+v", d)
	}
	if d := answerOf(t, e.ask(e.command("rm -rf build"))); d.Action != "accept" {
		t.Fatalf("what they allowed = %+v", d)
	}
	e.answer(t, e.card(t), agentproto.RequestDecision{Action: "decline"})
	before := len(e.driver.allPrompts())
	end()
	e.noPrompts(t, before, "all of it is done")

	// A yes that its turn did not use is gone.
	end = e.begin(t, "Free some more")
	answerOf(t, e.ask(e.command("rm -rf cache")))
	end()
	e.turn(t, func() { e.answer(t, e.card(t), agentproto.RequestDecision{Action: "accept"}) })()
	end = e.begin(t, "Thanks")
	defer end()
	if d := answerOf(t, e.ask(e.command("rm -rf cache"))); d.Action != "decline" {
		t.Fatalf("an old yes still counts: %+v", d)
	}
}

// TestBotCardOutlivesARestart has the user answer after Kong started again.
func TestBotCardOutlivesARestart(t *testing.T) {
	e := newCardEnv(t)
	end := e.begin(t, "Free some space")
	answerOf(t, e.ask(e.command("rm -rf build")))
	card := e.card(t)
	end()
	if err := e.svc.Close(); err != nil {
		t.Fatal(err)
	}
	again := &cardEnv{botEnv: newBotEnvAt(t, e.stateDir, "")}
	again.bot = e.bot
	if got := again.card(t); got.ID != card.ID || got.Card == nil {
		t.Fatalf("card = %+v, want %+v", got, card)
	}
	if got := again.chat(t).RuntimeMode; got != agentproto.RuntimeModeWorkspaceWrite {
		t.Fatalf("the bot came back in mode %q", got)
	}
	end = again.turn(t, func() { again.answer(t, card, agentproto.RequestDecision{Action: "accept"}) })
	defer end()
	if d := answerOf(t, again.ask(again.command("rm -rf build"))); d.Action != "accept" {
		t.Fatalf("what they allowed = %+v", d)
	}
}

func TestBotCardNo(t *testing.T) {
	e := newCardEnv(t)
	end := e.begin(t, "Free some space")
	answerOf(t, e.ask(e.command("rm -rf build")))
	e.answer(t, e.card(t), agentproto.RequestDecision{Action: "decline"})
	e.driver.heard(t, botSaidNo)
	if row := e.lastRow(t); row.Outcome != agentproto.BotCardDenied {
		t.Fatalf("row = %+v", row)
	}
	if d := answerOf(t, e.ask(e.command("rm -rf build"))); d.Action != "decline" || len(e.rows(t)) != 1 || len(e.svc.PendingRequests(e.bot.ChatSessionID)) != 0 {
		t.Fatalf("the same again = %+v: the user said no already", d)
	}
	before := len(e.driver.allPrompts())
	end()
	e.noPrompts(t, before, "a no starts nothing")

	// The user's next word lifts it.
	end = e.begin(t, "On second thought, delete the build folder")
	defer end()
	answerOf(t, e.ask(e.command("rm -rf build")))
	e.card(t)
}

// TestBotCardInWords answers a card by writing. A plain yes or no settles it,
// and anything else leaves it where it is.
func TestBotCardInWords(t *testing.T) {
	for _, tc := range []struct {
		text, outcome string
	}{
		{"Yes!", agentproto.BotCardAllowed},
		{"好的，去吧。", agentproto.BotCardAllowed},
		{"No.", agentproto.BotCardDenied},
		{"不要", agentproto.BotCardDenied},
		{"Yes, but keep the logs", ""},
		{"What is in there?", ""},
	} {
		t.Run(tc.text, func(t *testing.T) {
			e := newCardEnv(t)
			end := e.begin(t, "Free some space")
			answerOf(t, e.ask(e.command("rm -rf build")))
			e.card(t)
			end()
			end = e.begin(t, tc.text)
			defer end()
			open := len(e.svc.PendingRequests(e.bot.ChatSessionID))
			if tc.outcome == "" {
				if open != 1 || len(e.rows(t)) != 0 {
					t.Fatalf("%d cards, rows %+v, want the card to stay", open, e.rows(t))
				}
				mustContain(t, "the bot's notes", e.driver.told(), "What waits for the user")
				return
			}
			if row := e.lastRow(t); open != 0 || row.Outcome != tc.outcome {
				t.Fatalf("%d cards, row = %+v", open, row)
			}
			mustContain(t, "the bot's notes", e.driver.told(), "What they decided on a card since your last turn")
			d := answerOf(t, e.ask(e.command("rm -rf build")))
			if yes := tc.outcome == agentproto.BotCardAllowed; yes != (d.Action == "accept") {
				t.Fatalf("after %q the bot got %+v", tc.text, d)
			}
		})
	}
	t.Run("two cards", func(t *testing.T) {
		e := newCardEnv(t)
		end := e.begin(t, "Free some space")
		defer end()
		answerOf(t, e.ask(e.command("rm -rf one")))
		answerOf(t, e.ask(e.command("rm -rf two")))
		e.svc.noteBotUserMessage(context.Background(), e.bot.ChatSessionID, "yes", "m1", nil)
		if n := len(e.svc.PendingRequests(e.bot.ChatSessionID)); n != 2 {
			t.Fatalf("%d cards are open, want both: yes to which one?", n)
		}
	})
}

func TestBotCardExpires(t *testing.T) {
	e := newCardEnv(t)
	// In a turn of its own, which nobody asked for.
	end := e.turn(t, func() {
		if err := e.svc.wakeBot(e.bot.Bot, wakeNews, "Something happened."); err != nil {
			t.Fatal(err)
		}
	})
	answerOf(t, e.ask(e.command("rm -rf build")))
	end()
	// It said nothing of what the user should hear, so Kong asks it once.
	botWait(t, "the question whether to say it", func() bool {
		e.driver.mu.Lock()
		defer e.driver.mu.Unlock()
		return e.driver.undecided == 1
	})
	waitForSessionIdle(t, e.svc, e.bot.ChatSessionID)
	e.later(23 * time.Hour)
	e.card(t)
	e.later(2 * time.Hour)
	botWait(t, "the card to close", func() bool { return len(e.svc.PendingRequests(e.bot.ChatSessionID)) == 0 })
	if row := e.lastRow(t); row.Outcome != agentproto.BotCardExpired {
		t.Fatalf("row = %+v", row)
	}

	// The bot hears of it, and may ask again.
	end = e.begin(t, "How is it going?")
	defer end()
	// A day has passed, so this is a new conversation, which begins with it.
	mustContain(t, "what the bot is given", e.driver.given(), "They did not answer in time")
	answerOf(t, e.ask(e.command("rm -rf build")))
	e.card(t)
}

// TestBotCardStopsWithTheTurn stops a turn while Kong still finds out whether
// the computer is free for bots, which can take a while for another one.
func TestBotCardStopsWithTheTurn(t *testing.T) {
	e := newCardEnv(t)
	end := e.begin(t, "Build the app")
	defer end()
	looking := make(chan struct{}, 1)
	e.svc.SetBotComputers(BotComputers{
		Find: func(string) (agentproto.CardComputer, error) {
			return agentproto.CardComputer{ID: "laptop", Name: "Laptop"}, nil
		},
		Access: func(ctx context.Context, _, _ string) (string, error) {
			select {
			case looking <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return "", ctx.Err()
		},
	})
	answer := e.ask(e.command("npm run build"))
	<-looking
	e.svc.cancelPendingRequestsForTurn(e.bot.ChatSessionID, e.svc.activeTurn(e.bot.ChatSessionID), "cancelled")
	if d := answerOf(t, answer); d.Action != "stopped" || len(e.svc.PendingRequests(e.bot.ChatSessionID)) != 0 {
		t.Fatalf("answer = %+v: no card may open for a stopped turn", d)
	}
}

func TestBotQuestionsStayTheUsers(t *testing.T) {
	e := newCardEnv(t)
	e.setMode(t, agentproto.RuntimeModeFullAccess)
	question := agentproto.PendingRequest{Kind: agentproto.PendingRequestUserInput, SessionID: e.bot.ChatSessionID, Questions: []agentproto.PendingQuestion{{ID: "q", Question: "Which one?"}}}
	end := e.begin(t, "Build the app")
	// The bot is told to go on without the answer.
	if d := answerOf(t, e.ask(question)); d.Answers["q"][0] != askedQuestion {
		t.Fatalf("answer = %+v", d)
	}
	q := e.card(t)
	if q.Card != nil || !q.Parked {
		t.Fatalf("question = %+v", q)
	}
	end()

	// What they pick comes as their message.
	end = e.turn(t, func() {
		e.answer(t, q, agentproto.RequestDecision{Action: "answer", Answers: map[string][]string{"q": {"The blue one"}}})
	})
	if got := e.driver.lastPrompt(); !strings.HasSuffix(strings.TrimSpace(got), "The blue one") {
		t.Fatalf("the message = %q", got)
	}

	// What they write instead takes the place of an answer.
	answerOf(t, e.ask(question))
	e.card(t)
	end()
	end = e.begin(t, "Forget it, use the red one")
	defer end()
	if n := len(e.svc.PendingRequests(e.bot.ChatSessionID)); n != 0 {
		t.Fatalf("%d questions are still open", n)
	}
}

// TestBotKongTools: Kong's own tools run at once. One that wants the user's
// word asks for it, unless the bot has full access.
func TestBotKongTools(t *testing.T) {
	e := newCardEnv(t)
	end := e.begin(t, "Stop the dev server")
	defer end()
	chat, ctx := e.bot.ChatSessionID, context.Background()
	if err := e.svc.CheckBotTool(ctx, chat, "service_stop", agentproto.CapabilityRiskWrite, json.RawMessage(`{"name":"dev"}`)); err != nil {
		t.Fatal(err)
	}
	// The engine asks about the same tools; they are looked at when the call arrives.
	for _, req := range []agentproto.PendingRequest{
		{Kind: agentproto.PendingRequestMcpElicitation, SessionID: chat, ServerName: "kong-ctrlmcp-direct", ToolName: "kong_api"},
		{Kind: agentproto.PendingRequestDynamicToolCall, SessionID: chat, ToolName: "mcp__kong__service_start"},
	} {
		if d := answerOf(t, e.ask(req)); d.Action != "accept" {
			t.Fatalf("%s = %+v", req.ToolName, d)
		}
	}
	confirm := func() (bool, error) {
		return e.svc.RequestCapabilityConfirmation(ctx, chat, "session_delete", "Delete the session Old notes", "{}")
	}
	if ok, err := confirm(); ok || err == nil || err.Error() != askedForOK {
		t.Fatalf("confirmed = %v, %v", ok, err)
	}
	card := e.card(t)
	if card.Card.Why != "Delete the session Old notes" {
		t.Fatalf("card says %+v", card.Card)
	}
	e.answer(t, card, agentproto.RequestDecision{Action: "accept"})
	if ok, err := confirm(); !ok || err != nil {
		t.Fatalf("confirmed = %v, %v", ok, err)
	}
	if ok, err := confirm(); ok || err == nil {
		t.Fatalf("a second time = %v, %v", ok, err)
	}
	e.answer(t, e.card(t), agentproto.RequestDecision{Action: "decline"})
	if ok, err := confirm(); ok || err == nil || err.Error() != botSaidNo {
		t.Fatalf("after a no = %v, %v", ok, err)
	}
}

// TestBotManagesItsOwnWork: the sessions a bot started are its own to delete.
// The user's are asked about, also in a mode that asks.
func TestBotManagesItsOwnWork(t *testing.T) {
	e := newCardEnv(t)
	end := e.begin(t, "Build")
	work, endWork := e.startWork(t, "Build")
	defer endWork()
	defer end()
	confirm := func(ids string) bool {
		ok, _ := e.svc.RequestCapabilityConfirmation(context.Background(), e.bot.ChatSessionID, "session_delete", "Delete", `{"session_ids":[`+ids+`]}`)
		return ok
	}
	if !confirm(`"`+work+`"`) || confirm(`"`+work+`","`+e.work.ID+`"`) {
		t.Error("a bot deletes its own sessions by itself, and asks for the user's")
	}
}

// TestBotChatIsNeverCopied: work starts fresh. A copy of the chat would take
// itself for the bot.
func TestBotChatIsNeverCopied(t *testing.T) {
	e := newCardEnv(t)
	defer e.begin(t, "Check in")()
	if _, err := e.svc.HandleSessionStartMCP(context.Background(), e.bot.ChatSessionID, json.RawMessage(`{"title":"Check","prompt":"Go on","context":"fork"}`)); !errors.Is(err, errForkedBot) {
		t.Fatalf("a copy of the chat = %v", err)
	}
	raw, err := e.svc.HandleSessionHandoffMCP(context.Background(), e.bot.ChatSessionID, json.RawMessage(`{"title":"Build","remaining_plan":"Build it"}`))
	if err != nil || !strings.Contains(string(raw), `"context":"fresh"`) || !strings.Contains(string(raw), `"wake_when_done":true`) {
		t.Fatalf("handoff = %s, %v", raw, err)
	}
}

// TestBotCardsOnlyForBots leaves the user's own sessions as they were.
func TestBotCardsOnlyForBots(t *testing.T) {
	e := newCardEnv(t)
	if err := e.svc.CheckBotTool(context.Background(), e.work.ID, "service_stop", agentproto.CapabilityRiskWrite, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	answer := e.ask(agentproto.PendingRequest{Kind: agentproto.PendingRequestCommandExecution, SessionID: e.work.ID, Command: "rm -rf build", AllowSessionScope: true})
	botWait(t, "the approval", func() bool { return len(e.svc.PendingRequests(e.work.ID)) == 1 })
	req := e.svc.PendingRequests(e.work.ID)[0]
	if req.Card != nil || !req.AllowSessionScope {
		t.Fatalf("request = %+v", req)
	}
	if err := e.svc.RespondRequest(context.Background(), e.work.ID, req.ID, agentproto.RequestDecision{Action: "acceptForSession"}); err != nil {
		t.Fatal(err)
	}
	if d := answerOf(t, answer); d.Action != "acceptForSession" {
		t.Fatalf("answer = %+v", d)
	}
}
