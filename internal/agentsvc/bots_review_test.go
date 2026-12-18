//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// reviewEnv is a bot whose turn asks for approvals, with a scripted reviewer.
type reviewEnv struct {
	*botEnv
	mu      sync.Mutex
	prompts []string
	verdict string // what the reviewer answers next
	during  chan struct{}
}

func newReviewEnv(t *testing.T) *reviewEnv {
	t.Helper()
	e := &reviewEnv{botEnv: newBotEnv(t, nil), verdict: `{"decision":"run"}`}
	e.svc.bots.review.ask = func(ctx context.Context, prompt string) (string, error) {
		e.mu.Lock()
		e.prompts = append(e.prompts, prompt)
		verdict, during := e.verdict, e.during
		e.mu.Unlock()
		if during != nil {
			during <- struct{}{}
			<-ctx.Done()
			return "", ctx.Err()
		}
		if verdict == "" {
			return "", errors.New("no answer")
		}
		return verdict, nil
	}
	if _, err := e.svc.SaveBotReview(agentproto.BotReviewSettings{On: true, UpdatedAtMs: 1}); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *reviewEnv) answers(verdict string) {
	e.mu.Lock()
	e.verdict = verdict
	e.mu.Unlock()
}

func (e *reviewEnv) reviews() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.prompts...)
}

// turn starts a turn of the bot that runs until the returned function is called.
func (e *reviewEnv) turn(t *testing.T, start func()) (end func()) {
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

func (e *reviewEnv) begin(t *testing.T, text string) func() {
	t.Helper()
	return e.turn(t, func() {
		if _, err := e.svc.StartTurnWithClientMessageID(context.Background(), e.bot.ChatSessionID, text, agentproto.TurnOptions{}); err != nil {
			t.Fatal(err)
		}
	})
}

func (e *reviewEnv) command(cmd string) agentproto.PendingRequest {
	return agentproto.PendingRequest{Kind: agentproto.PendingRequestCommandExecution, SessionID: e.bot.ChatSessionID,
		TurnID: e.svc.activeTurn(e.bot.ChatSessionID), ItemID: "item", Command: cmd, AllowSessionScope: true, ExecpolicyAmendment: []string{"x"}}
}

// ask sends an approval request as an engine does, and returns its answer.
func (e *reviewEnv) ask(req agentproto.PendingRequest) <-chan agentproto.RequestDecision {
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
func (e *reviewEnv) card(t *testing.T) agentproto.PendingRequest {
	t.Helper()
	var cards []agentproto.PendingRequest
	botWait(t, "a card", func() bool { cards = e.svc.PendingRequests(e.bot.ChatSessionID); return len(cards) > 0 })
	return cards[0]
}

// answer answers a card as an app does.
func (e *reviewEnv) answer(t *testing.T, card agentproto.PendingRequest, d agentproto.RequestDecision) {
	t.Helper()
	if err := e.svc.RespondRequest(context.Background(), card.SessionID, card.ID, d); err != nil {
		t.Fatal(err)
	}
}

// rows lists how the reviews in the bot's chat ended.
func (e *reviewEnv) rows(t *testing.T) []agentproto.BotReviewRecord {
	t.Helper()
	var out []agentproto.BotReviewRecord
	for _, ev := range e.svc.loadPersistedSchedulerEvents(e.bot.ChatSessionID) {
		if ev.Meta.EventKind == agentproto.BotEventReview {
			out = append(out, *ev.Meta.Bot.Review)
		}
	}
	return out
}

func (e *reviewEnv) lastRow(t *testing.T) agentproto.BotReviewRecord {
	t.Helper()
	rows := e.rows(t)
	if len(rows) == 0 {
		t.Fatal("no row in the chat")
	}
	return rows[len(rows)-1]
}

const askToDelete = `{"decision":"ask","title":"Delete 14 files","why":"They are gone for good.","warnings":["cannot_undo"],"rule":"Delete build folders"}`

func TestReviewRunsWhatIsFine(t *testing.T) {
	e := newReviewEnv(t)
	end := e.begin(t, "Build the app")
	defer end()
	if got := e.chat(t).RuntimeMode; got != agentproto.RuntimeModeReviewed {
		t.Fatalf("a bot's chat runs in mode %q", got)
	}
	if d := answerOf(t, e.ask(e.command("git status"))); d.Action != "accept" || len(e.reviews()) != 0 {
		t.Fatalf("looking = %+v after %d reviews, want it to run at once", d, len(e.reviews()))
	}
	own := agentproto.PendingRequest{Kind: agentproto.PendingRequestFileChange, SessionID: e.bot.ChatSessionID, Changes: []agentproto.FileChangeMeta{{Path: "notes.md", Kind: "add"}}}
	if d := answerOf(t, e.ask(own)); d.Action != "accept" || len(e.reviews()) != 0 {
		t.Fatalf("the bot's own file = %+v after %d reviews", d, len(e.reviews()))
	}
	for range 2 {
		if d := answerOf(t, e.ask(e.command("npm run build"))); d.Action != "accept" {
			t.Fatalf("the build = %+v", d)
		}
	}
	prompts := e.reviews()
	if len(prompts) != 1 {
		t.Fatalf("%d reviews, want one for the same command", len(prompts))
	}
	for _, want := range []string{`"command":"npm run build"`, `{"from":"user","text":"Build the app"}`} {
		if !strings.Contains(prompts[0], want) {
			t.Errorf("the reviewer was not told %s", want)
		}
	}
	if len(e.rows(t)) != 0 {
		t.Fatal("what runs leaves no row")
	}
	outside := own
	outside.Changes = []agentproto.FileChangeMeta{{Path: filepath.Join(e.stateDir, "..", "..", "secret"), Kind: "update"}}
	if os.TempDir() != "" && !strings.HasPrefix(filepath.Clean(outside.Changes[0].Path), filepath.Clean(os.TempDir())) {
		answerOf(t, e.ask(outside))
		if len(e.reviews()) != 2 {
			t.Fatal("a file outside the bot's folders needs a review")
		}
	}
}

func TestReviewCard(t *testing.T) {
	e := newReviewEnv(t)
	end := e.begin(t, "Free some space")
	defer end()
	e.answers(askToDelete)

	// The bot goes on at once, and asking again opens no second card.
	for range 2 {
		if d := answerOf(t, e.ask(e.command("rm -rf build"))); d.Action != "decline" {
			t.Fatalf("the engine got %+v, want it to go on without", d)
		}
	}
	e.driver.heard(t, askedForOK)
	e.driver.heard(t, "rm -rf build")
	card := e.card(t)
	if card.Review.Title != "Delete 14 files" || card.Review.Rule != "Delete build folders" || !card.Parked || card.TurnID != "" || card.AllowSessionScope || card.ExecpolicyAmendment != nil {
		t.Fatalf("card = %+v, review %+v", card, card.Review)
	}
	if n := len(e.svc.PendingRequests(e.bot.ChatSessionID)); n != 1 {
		t.Fatalf("%d cards for the same action", n)
	}

	// An old app can still send more than this once.
	e.answer(t, card, agentproto.RequestDecision{Action: "acceptForSession", GrantScope: "session", RememberForProject: true})
	e.driver.heard(t, "just allowed this")
	if row := e.lastRow(t); row.Outcome != agentproto.BotReviewAllowed || row.Title != "Delete 14 files" || row.Detail != "rm -rf build" {
		t.Fatalf("row = %+v", row)
	}
	asked := len(e.reviews())
	if d := answerOf(t, e.ask(e.command("rm -rf build"))); d.Action != "accept" || d.GrantScope != "" || d.RememberForProject || len(e.reviews()) != asked {
		t.Fatalf("the engine got %+v, want this once", d)
	}

	// Allow once is once, and Always allow saves the rule.
	if d := answerOf(t, e.ask(e.command("rm -rf build"))); d.Action != "decline" {
		t.Fatalf("a second time = %+v", d)
	}
	e.answer(t, e.card(t), agentproto.RequestDecision{Action: "accept", AlwaysAllow: true})
	answerOf(t, e.ask(e.command("rm -rf build")))
	if row := e.lastRow(t); row.Outcome != agentproto.BotReviewSaved || row.Rule != "Delete build folders" {
		t.Fatalf("row = %+v", row)
	}
	set := e.svc.ListBots().Review
	if !set.Allows("Delete build folders") || set.UpdatedAtMs == 0 {
		t.Fatalf("settings = %+v", set)
	}
	e.answers(`{"decision":"run"}`)
	answerOf(t, e.ask(e.command("rm -rf build")))
	if p := e.reviews(); !strings.Contains(p[len(p)-1], `[{"id":"allow-1","text":"Delete build folders"}]`) {
		t.Fatal("the reviewer does not know the new rule")
	}
}

// TestReviewYesLater answers after the bot ended its turn: a turn starts for
// just that, and what it allows works once.
func TestReviewYesLater(t *testing.T) {
	e := newReviewEnv(t)
	e.answers(askToDelete)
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
	mustContain(t, "the prompt", e.driver.lastPrompt(), "I allowed this once: Delete 14 files")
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

// TestReviewCardOutlivesARestart has the user answer after Kong started again.
func TestReviewCardOutlivesARestart(t *testing.T) {
	e := newReviewEnv(t)
	e.answers(askToDelete)
	end := e.begin(t, "Free some space")
	answerOf(t, e.ask(e.command("rm -rf build")))
	card := e.card(t)
	end()
	if err := e.svc.Close(); err != nil {
		t.Fatal(err)
	}
	again := &reviewEnv{botEnv: newBotEnvAt(t, e.stateDir, "")}
	again.bot = e.bot
	if got := again.card(t); got.ID != card.ID || got.Review.Title != card.Review.Title {
		t.Fatalf("card = %+v, want %+v", got, card)
	}
	end = again.turn(t, func() { again.answer(t, card, agentproto.RequestDecision{Action: "accept"}) })
	defer end()
	if d := answerOf(t, again.ask(again.command("rm -rf build"))); d.Action != "accept" {
		t.Fatalf("what they allowed = %+v", d)
	}
}

func TestReviewNo(t *testing.T) {
	e := newReviewEnv(t)
	end := e.begin(t, "Free some space")
	e.answers(askToDelete)
	answerOf(t, e.ask(e.command("rm -rf build")))
	e.answer(t, e.card(t), agentproto.RequestDecision{Action: "decline"})
	e.driver.heard(t, reviewSaidNo)
	if row := e.lastRow(t); row.Outcome != agentproto.BotReviewDenied || row.Rule != "" {
		t.Fatalf("row = %+v", row)
	}
	asked := len(e.reviews())
	if d := answerOf(t, e.ask(e.command("rm -rf build"))); d.Action != "decline" || len(e.reviews()) != asked || len(e.rows(t)) != 1 || len(e.svc.PendingRequests(e.bot.ChatSessionID)) != 0 {
		t.Fatalf("the same again = %+v: the user said no already", d)
	}
	e.answers(`{"decision":"block","title":"Delete them another way","why":"You said no to this."}`)
	if d := answerOf(t, e.ask(e.command("find build -delete"))); d.Action != "decline" {
		t.Fatalf("another way = %+v", d)
	}
	e.driver.heard(t, "You said no to this.")
	p := e.reviews()
	if !strings.Contains(p[len(p)-1], `["rm -rf build"]`) {
		t.Fatal("the reviewer was not told what the user said no to")
	}
	if row := e.lastRow(t); row.Outcome != agentproto.BotReviewBlocked || row.Detail != "find build -delete" {
		t.Fatalf("row = %+v", row)
	}
	before := len(e.driver.allPrompts())
	end()
	e.noPrompts(t, before, "a no starts nothing")

	// The user's next word lifts it.
	e.answers(askToDelete)
	end = e.begin(t, "On second thought, delete the build folder")
	defer end()
	answerOf(t, e.ask(e.command("rm -rf build")))
	e.card(t)
}

// TestReviewInWords answers a card by writing. A plain yes or no settles it,
// and anything else leaves it where it is.
func TestReviewInWords(t *testing.T) {
	for _, tc := range []struct {
		text, outcome string
	}{
		{"Yes!", agentproto.BotReviewAllowed},
		{"好的，去吧。", agentproto.BotReviewAllowed},
		{"No.", agentproto.BotReviewDenied},
		{"不要", agentproto.BotReviewDenied},
		{"Yes, but keep the logs", ""},
		{"What is in there?", ""},
	} {
		t.Run(tc.text, func(t *testing.T) {
			e := newReviewEnv(t)
			e.answers(askToDelete)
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
			if yes := tc.outcome == agentproto.BotReviewAllowed; yes != (d.Action == "accept") {
				t.Fatalf("after %q the bot got %+v", tc.text, d)
			}
		})
	}
	t.Run("two cards", func(t *testing.T) {
		e := newReviewEnv(t)
		end := e.begin(t, "Free some space")
		defer end()
		e.answers(askToDelete)
		answerOf(t, e.ask(e.command("rm -rf one")))
		answerOf(t, e.ask(e.command("rm -rf two")))
		e.svc.noteReviewUserMessage(e.bot.ChatSessionID, "yes", "m1")
		if n := len(e.svc.PendingRequests(e.bot.ChatSessionID)); n != 2 {
			t.Fatalf("%d cards are open, want both: yes to which one?", n)
		}
	})
}

func TestReviewExpires(t *testing.T) {
	e := newReviewEnv(t)
	e.answers(askToDelete)
	r := e.addRoutine(t, "cleanup", agentproto.BotTrigger{Type: agentproto.BotTriggerSchedule, TimeOfDay: "09:30"})
	end := e.turn(t, func() {
		if err := e.svc.TestBotRoutine(r.ID); err != nil {
			t.Fatal(err)
		}
	})
	answerOf(t, e.ask(e.command("rm -rf build")))
	p := e.reviews()[0]
	if !strings.Contains(p, "may be away") || !strings.Contains(p, "Do the cleanup work.") {
		t.Fatal("the reviewer does not know which routine runs, and that the user may be away")
	}
	end()
	if err := e.svc.DeleteBotRoutine(r.ID); err != nil {
		t.Fatal(err)
	}
	e.later(23 * time.Hour)
	e.card(t)
	e.later(2 * time.Hour)
	botWait(t, "the card to close", func() bool { return len(e.svc.PendingRequests(e.bot.ChatSessionID)) == 0 })
	if row := e.lastRow(t); row.Outcome != agentproto.BotReviewExpired || row.Rule != "Delete build folders" {
		t.Fatalf("row = %+v, want it to offer the rule", row)
	}

	// The bot hears of it, and may ask again.
	end = e.begin(t, "How is it going?")
	defer end()
	mustContain(t, "the bot's notes", e.driver.told(), "They did not answer in time")
	answerOf(t, e.ask(e.command("rm -rf build")))
	e.card(t)
}

func TestReviewStopsWithTheTurn(t *testing.T) {
	e := newReviewEnv(t)
	end := e.begin(t, "Build the app")
	defer end()
	e.mu.Lock()
	e.during = make(chan struct{})
	e.mu.Unlock()
	answer := e.ask(e.command("npm run build"))
	<-e.during
	e.svc.cancelPendingRequestsForTurn(e.bot.ChatSessionID, e.svc.activeTurn(e.bot.ChatSessionID), "cancelled")
	if d := answerOf(t, answer); d.Action != "stopped" || len(e.svc.PendingRequests(e.bot.ChatSessionID)) != 0 {
		t.Fatalf("answer = %+v: no card may open for a stopped turn", d)
	}
}

func TestReviewWithoutReviewer(t *testing.T) {
	e := newReviewEnv(t)
	end := e.begin(t, "Build the app")
	defer end()
	e.answers("")
	answerOf(t, e.ask(e.command("npm run build")))
	if card := e.card(t); card.Review.Why == "" || card.Review.Rule != "" {
		t.Fatalf("review = %+v, want the user to decide", card.Review)
	}
}

func TestReviewQuestionsStayTheUsers(t *testing.T) {
	e := newReviewEnv(t)
	question := agentproto.PendingRequest{Kind: agentproto.PendingRequestUserInput, SessionID: e.bot.ChatSessionID, Questions: []agentproto.PendingQuestion{{ID: "q", Question: "Which one?"}}}
	end := e.begin(t, "Build the app")
	// The bot is told to go on without the answer.
	if d := answerOf(t, e.ask(question)); d.Answers["q"][0] != askedQuestion {
		t.Fatalf("answer = %+v", d)
	}
	q := e.card(t)
	if q.Review != nil || !q.Parked || len(e.reviews()) != 0 {
		t.Fatalf("question = %+v after %d reviews", q, len(e.reviews()))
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

func TestReviewSettings(t *testing.T) {
	e := newReviewEnv(t)
	end := e.begin(t, "Free some space")
	defer end()
	e.answers(askToDelete)
	rule := agentproto.BotReviewRule{ID: "r1", Text: " Deleting mail ", Action: agentproto.BotReviewAskFirst}

	allow := agentproto.BotReviewSettings{On: true, UpdatedAtMs: 10, Rules: []agentproto.BotReviewRule{{ID: "r0", Text: "Build", Action: agentproto.BotReviewAllow}}}
	if _, err := e.svc.SaveBotReview(allow); err != nil {
		t.Fatal(err)
	}
	next := agentproto.BotReviewSettings{On: true, UpdatedAtMs: 20, Rules: append(allow.Rules, rule)}
	got, err := e.svc.SaveBotReview(next)
	if err != nil || got.Rules[1].Text != "Deleting mail" {
		t.Fatalf("saved = %+v, %v", got, err)
	}
	if old, err := e.svc.SaveBotReview(agentproto.BotReviewSettings{UpdatedAtMs: 15}); err != nil || !old.On || len(old.Rules) != 2 {
		t.Fatalf("an older copy won: %+v, %v", old, err)
	}
	if _, err := e.svc.SaveBotReview(agentproto.BotReviewSettings{UpdatedAtMs: 30, Rules: []agentproto.BotReviewRule{{ID: "x", Action: agentproto.BotReviewAllow}}}); err == nil {
		t.Fatal("an empty rule was saved")
	}

	// An Ask first rule may be about anything, also about looking.
	e.answers(`{"decision":"run","ask_rule":"ask-1"}`)
	answerOf(t, e.ask(e.command("ls mail")))
	if card := e.card(t); card.Review.AskRuleID != "r1" || card.Review.Rule != "" {
		t.Fatalf("review = %+v, want the rule that stopped it", card.Review)
	}

	// Off: no card, no reviewer.
	if _, err := e.svc.SaveBotReview(agentproto.BotReviewSettings{UpdatedAtMs: 40, Rules: got.Rules}); err != nil {
		t.Fatal(err)
	}
	asked := len(e.reviews())
	if d := answerOf(t, e.ask(e.command("rm -rf build"))); d.Action != "accept" || len(e.reviews()) != asked {
		t.Fatalf("with Auto Review off = %+v", d)
	}

	// The settings outlive a restart.
	end()
	if err := e.svc.Close(); err != nil {
		t.Fatal(err)
	}
	again := newBotEnvAt(t, e.stateDir, "")
	if set := again.svc.BotReview(); set.On || len(set.Rules) != 2 || set.UpdatedAtMs != 40 {
		t.Fatalf("after a restart = %+v", set)
	}
}

func TestReviewKongTools(t *testing.T) {
	e := newReviewEnv(t)
	end := e.begin(t, "Stop the dev server")
	defer end()
	chat, ctx := e.bot.ChatSessionID, context.Background()
	call := func(tool string, risk agentproto.CapabilityRisk, args string) error {
		return e.svc.ReviewBotTool(ctx, chat, tool, risk, json.RawMessage(args))
	}
	for _, free := range []struct {
		tool string
		risk agentproto.CapabilityRisk
		args string
	}{
		{"session_list", agentproto.CapabilityRiskRead, `{}`},
		{"remote_exec", agentproto.CapabilityRiskWrite, `{"command":["git","status"],"host":"mini"}`},
		{"session_delete", agentproto.CapabilityRiskConfirm, `{}`}, // asks the user itself
	} {
		if err := call(free.tool, free.risk, free.args); err != nil || len(e.reviews()) != 0 {
			t.Fatalf("%s = %v after %d reviews", free.tool, err, len(e.reviews()))
		}
	}
	if err := call("remote_exec", agentproto.CapabilityRiskWrite, `{"command":["git","diff"],"env":{"GIT_EXTERNAL_DIFF":"./x"}}`); err != nil || len(e.reviews()) != 1 {
		t.Fatalf("a command with its own environment needs a review: %v", err)
	}
	if err := call("service_stop", agentproto.CapabilityRiskWrite, `{"name":"dev"}`); err != nil {
		t.Fatal(err)
	}
	if p := e.reviews(); !strings.Contains(p[len(p)-1], `"tool":"kong-ctrlmcp: service_stop"`) || !strings.Contains(p[len(p)-1], `{\"name\":\"dev\"}`) {
		t.Fatalf("the reviewer saw %s", p[len(p)-1][len(p[len(p)-1])-300:])
	}
	e.answers(askToDelete)
	start := func(reason string) error {
		return call("service_start", agentproto.CapabilityRiskWrite, `{"command":["npm","start"],"reason":"`+reason+`"}`)
	}
	if err := start("You need it"); err == nil || err.Error() != askedForOK {
		t.Fatalf("the bot was told %v", err)
	}
	e.answer(t, e.card(t), agentproto.RequestDecision{Action: "accept"})
	if row := e.lastRow(t); row.Detail != "npm start" {
		t.Fatalf("row = %+v", row)
	}
	// The bot gives its reasons in new words every time.
	if err := start("They allowed it"); err != nil {
		t.Fatalf("what the user allowed: %v", err)
	}
	if err := start("Once more"); err == nil || err.Error() != askedForOK {
		t.Fatalf("a second time: %v", err)
	}
	e.answer(t, e.card(t), agentproto.RequestDecision{Action: "decline"})
	if err := start("Please"); err == nil || err.Error() != reviewSaidNo {
		t.Fatalf("after a no: %v", err)
	}
	// The engine asks about the same tools; the gateway has them reviewed.
	asked := len(e.reviews())
	for _, req := range []agentproto.PendingRequest{
		{Kind: agentproto.PendingRequestMcpElicitation, SessionID: chat, ServerName: "kong-ctrlmcp-direct", ToolName: "kong_api"},
		{Kind: agentproto.PendingRequestDynamicToolCall, SessionID: chat, ToolName: "mcp__kong__service_start"},
	} {
		if d := answerOf(t, e.ask(req)); d.Action != "accept" || len(e.reviews()) != asked {
			t.Fatalf("%s = %+v after %d reviews", req.ToolName, d, len(e.reviews())-asked)
		}
	}
	// Kong's own question stays a question while Auto Review is on.
	confirm := func() (bool, error) {
		return e.svc.RequestCapabilityConfirmation(ctx, chat, "session_delete", "Delete the session Old notes", "{}")
	}
	if ok, err := confirm(); ok || err == nil || err.Error() != askedForOK {
		t.Fatalf("confirmed = %v, %v", ok, err)
	}
	card := e.card(t)
	if card.Review.Why != "Delete the session Old notes" {
		t.Fatalf("review = %+v", card.Review)
	}
	e.answer(t, card, agentproto.RequestDecision{Action: "accept"})
	if ok, err := confirm(); !ok || err != nil {
		t.Fatalf("confirmed = %v, %v", ok, err)
	}
}

// TestBotsActWithoutAsking: unless the user turns Auto Review on, a bot does
// its work without a word from the user, on every computer.
func TestBotsActWithoutAsking(t *testing.T) {
	e := &reviewEnv{botEnv: newBotEnv(t, nil)}
	e.svc.bots.review.ask = func(context.Context, string) (string, error) {
		t.Error("an action was reviewed")
		return "", errors.New("no")
	}
	end := e.begin(t, "Clean up")
	defer end()
	if e.svc.BotReview().On {
		t.Fatal("Auto Review is on before anyone turned it on")
	}
	elsewhere := e.command("rm -rf /srv/old")
	elsewhere.Cwd = "/srv"
	for _, req := range []agentproto.PendingRequest{e.command("rm -rf build"), elsewhere} {
		if d := answerOf(t, e.ask(req)); d.Action != "accept" {
			t.Fatalf("%q = %+v", req.Command, d)
		}
	}
	e.svc.SetBotComputers(BotComputers{Find: func(host string) (agentproto.ReviewComputer, error) {
		return agentproto.ReviewComputer{ID: "host-mini", Name: "Mini", Here: host == ""}, nil
	}})
	if err := e.svc.ReviewBotTool(context.Background(), e.bot.ChatSessionID, "remote_exec", agentproto.CapabilityRiskWrite, json.RawMessage(`{"command":["rm","-r","x"],"host":"mini"}`)); err != nil {
		t.Fatalf("a command on another computer: %v", err)
	}
	if ok, err := e.svc.RequestCapabilityConfirmation(context.Background(), e.bot.ChatSessionID, "session_delete", "Delete a session", "{}"); !ok || err != nil {
		t.Fatalf("deleting a session = %v, %v", ok, err)
	}
	if cards := e.svc.PendingRequests(e.bot.ChatSessionID); len(cards) != 0 {
		t.Fatalf("cards = %+v", cards)
	}
}

// TestBotManagesItsOwnWork: with Auto Review on, the sessions a bot started
// are still its own to message, stop, rename, and delete. The user's are not.
func TestBotManagesItsOwnWork(t *testing.T) {
	e := newReviewEnv(t)
	end := e.begin(t, "Build")
	work, endWork := e.startWork(t, "Build")
	defer endWork()
	defer end()
	e.answers(askToDelete)
	call := func(tool, args string) error {
		return e.svc.ReviewBotTool(context.Background(), e.bot.ChatSessionID, tool, agentproto.CapabilityRiskWrite, json.RawMessage(args))
	}
	for _, c := range []struct {
		tool, args string
		free       bool
	}{
		{"session_send", `{"session_id":"` + work + `","action":"stop"}`, true},
		{"session_update", `{"session_id":"` + work + `","title":"Build 2"}`, true},
		{"session_update", `{"session_id":"` + work + `","runtime_mode":"full-access"}`, false},
		{"session_send", `{"session_id":"` + e.work.ID + `","action":"stop"}`, false},
		{"kong_api", `{"action":"call","method":"agent.session.force_stop","params":{"session_id":"` + work + `"}}`, true},
		{"kong_api", `{"action":"call","method":"agent.session.force_stop","params":{"session_id":"` + e.work.ID + `"}}`, false},
		{"kong_api", `{"action":"call","method":"agent.session.delete","host":"studio","params":{"session_id":"` + work + `"}}`, false},
		{"kong_api", `{"action":"call","method":"agent.session.set_selection","params":{"session_id":"` + work + `"}}`, false},
	} {
		if err := call(c.tool, c.args); (err == nil) != c.free {
			t.Errorf("%s %s = %v, want free %v", c.tool, c.args, err, c.free)
		}
	}
	confirm := func(ids string) bool {
		ok, _ := e.svc.RequestCapabilityConfirmation(context.Background(), e.bot.ChatSessionID, "session_delete", "Delete", `{"session_ids":[`+ids+`]}`)
		return ok
	}
	if !confirm(`"`+work+`"`) || confirm(`"`+work+`","`+e.work.ID+`"`) {
		t.Error("a bot deletes its own sessions by itself, and asks for the user's")
	}
	_ = call("service_stop", `{"name":"dev"}`)
	if p := e.reviews(); !strings.Contains(p[len(p)-1], work+" Build") {
		t.Error("the reviewer does not know which sessions are the bot's own")
	}
}

// TestBotChatIsNeverCopied: work starts fresh. A copy of the chat would take
// itself for the bot.
func TestBotChatIsNeverCopied(t *testing.T) {
	e := newReviewEnv(t)
	defer e.begin(t, "Check in")()
	if _, err := e.svc.HandleSessionStartMCP(context.Background(), e.bot.ChatSessionID, json.RawMessage(`{"title":"Check","prompt":"Go on","context":"fork"}`)); !errors.Is(err, errForkedBot) {
		t.Fatalf("a copy of the chat = %v", err)
	}
	raw, err := e.svc.HandleSessionHandoffMCP(context.Background(), e.bot.ChatSessionID, json.RawMessage(`{"title":"Build","remaining_plan":"Build it"}`))
	if err != nil || !strings.Contains(string(raw), `"context":"fresh"`) || !strings.Contains(string(raw), `"wake_when_done":true`) {
		t.Fatalf("handoff = %s, %v", raw, err)
	}
}

// TestReviewOnlyForBots keeps the review out of the user's own sessions.
func TestReviewOnlyForBots(t *testing.T) {
	e := newReviewEnv(t)
	if err := e.svc.ReviewBotTool(context.Background(), e.work.ID, "service_stop", agentproto.CapabilityRiskWrite, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	answer := e.ask(agentproto.PendingRequest{Kind: agentproto.PendingRequestCommandExecution, SessionID: e.work.ID, Command: "rm -rf build", AllowSessionScope: true})
	botWait(t, "the approval", func() bool { return len(e.svc.PendingRequests(e.work.ID)) == 1 })
	req := e.svc.PendingRequests(e.work.ID)[0]
	if req.Review != nil || !req.AllowSessionScope || len(e.reviews()) != 0 {
		t.Fatalf("request = %+v after %d reviews", req, len(e.reviews()))
	}
	if err := e.svc.RespondRequest(context.Background(), e.work.ID, req.ID, agentproto.RequestDecision{Action: "acceptForSession"}); err != nil {
		t.Fatal(err)
	}
	if d := answerOf(t, answer); d.Action != "acceptForSession" {
		t.Fatalf("answer = %+v", d)
	}
}
