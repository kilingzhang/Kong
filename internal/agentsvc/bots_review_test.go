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
	botWait(t, "a card", func() bool { cards = e.svc.openReviewCards(e.bot.ChatSessionID); return len(cards) > 0 })
	return cards[0]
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

	answer := e.ask(e.command("rm -rf build"))
	card := e.card(t)
	if card.Review.Title != "Delete 14 files" || card.Review.Rule != "Delete build folders" || card.Review.ExpiresAtMs != 0 || card.AllowSessionScope || card.ExecpolicyAmendment != nil {
		t.Fatalf("card = %+v, review %+v", card, card.Review)
	}
	// An old app can still send more than this once.
	if err := e.svc.RespondRequest(context.Background(), card.SessionID, card.ID, agentproto.RequestDecision{Action: "acceptForSession", GrantScope: "session", RememberForProject: true}); err != nil {
		t.Fatal(err)
	}
	if d := answerOf(t, answer); d.Action != "accept" || d.GrantScope != "" || d.RememberForProject {
		t.Fatalf("the engine got %+v, want this once", d)
	}
	if row := e.lastRow(t); row.Outcome != agentproto.BotReviewAllowed || row.Title != "Delete 14 files" || row.Detail != "rm -rf build" {
		t.Fatalf("row = %+v", row)
	}

	// Allow once is once, and Always allow saves the rule.
	answer = e.ask(e.command("rm -rf build"))
	card = e.card(t)
	if err := e.svc.RespondRequest(context.Background(), card.SessionID, card.ID, agentproto.RequestDecision{Action: "accept", AlwaysAllow: true}); err != nil {
		t.Fatal(err)
	}
	answerOf(t, answer)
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

func TestReviewNo(t *testing.T) {
	e := newReviewEnv(t)
	end := e.begin(t, "Free some space")
	e.answers(askToDelete)
	answer := e.ask(e.command("rm -rf build"))
	card := e.card(t)
	if err := e.svc.RespondRequest(context.Background(), card.SessionID, card.ID, agentproto.RequestDecision{Action: "decline"}); err != nil {
		t.Fatal(err)
	}
	if d := answerOf(t, answer); d.Action != "decline" || d.Answers["reason"][0] != reviewSaidNo {
		t.Fatalf("answer = %+v", d)
	}
	if row := e.lastRow(t); row.Outcome != agentproto.BotReviewDenied || row.Rule != "" {
		t.Fatalf("row = %+v", row)
	}
	asked := len(e.reviews())
	if d := answerOf(t, e.ask(e.command("rm -rf build"))); d.Action != "decline" || len(e.reviews()) != asked || len(e.rows(t)) != 1 {
		t.Fatalf("the same again = %+v: the user said no already", d)
	}
	e.answers(`{"decision":"block","title":"Delete them another way","why":"You said no to this."}`)
	if d := answerOf(t, e.ask(e.command("find build -delete"))); d.Action != "decline" || !strings.Contains(d.Answers["reason"][0], "You said no to this.") {
		t.Fatalf("another way = %+v", d)
	}
	p := e.reviews()
	if !strings.Contains(p[len(p)-1], `["rm -rf build"]`) {
		t.Fatal("the reviewer was not told what the user said no to")
	}
	if row := e.lastRow(t); row.Outcome != agentproto.BotReviewBlocked || row.Detail != "find build -delete" {
		t.Fatalf("row = %+v", row)
	}
	end()

	// The user's next word lifts it.
	e.answers(askToDelete)
	end = e.begin(t, "On second thought, delete the build folder")
	defer end()
	answer = e.ask(e.command("rm -rf build"))
	e.card(t)
	e.svc.closeReviewCards("", agentproto.BotReviewClosed)
	answerOf(t, answer)
}

func TestReviewYes(t *testing.T) {
	for _, tc := range []struct {
		text, want, outcome string
	}{
		{"Yes!", "accept", agentproto.BotReviewAllowed},
		{"好的，去吧。", "accept", agentproto.BotReviewAllowed},
		{"Yes, but keep the logs", "decline", agentproto.BotReviewClosed},
		{"What is in there?", "decline", agentproto.BotReviewClosed},
	} {
		t.Run(tc.text, func(t *testing.T) {
			e := newReviewEnv(t)
			end := e.begin(t, "Free some space")
			defer end()
			e.answers(askToDelete)
			answer := e.ask(e.command("rm -rf build"))
			e.card(t)
			if _, err := e.svc.EnqueueTurnWithClientMessageID(context.Background(), agentproto.StartTurnOptions{SessionID: e.bot.ChatSessionID, Prompt: tc.text, ClientMessageID: "m1"}); err != nil {
				t.Fatal(err)
			}
			if d := answerOf(t, answer); d.Action != tc.want {
				t.Fatalf("answer = %+v, want %s", d, tc.want)
			}
			if row := e.lastRow(t); row.Outcome != tc.outcome {
				t.Fatalf("row = %+v", row)
			}
		})
	}
	t.Run("two cards", func(t *testing.T) {
		e := newReviewEnv(t)
		end := e.begin(t, "Free some space")
		defer end()
		e.answers(askToDelete)
		a, b := e.ask(e.command("rm -rf one")), e.ask(e.command("rm -rf two"))
		botWait(t, "two cards", func() bool { return len(e.svc.openReviewCards("")) == 2 })
		e.svc.noteReviewUserMessage(e.bot.ChatSessionID, "yes")
		if answerOf(t, a).Action != "decline" || answerOf(t, b).Action != "decline" {
			t.Fatal("yes to which one? Neither runs")
		}
	})
}

func TestReviewExpires(t *testing.T) {
	e := newReviewEnv(t)
	e.svc.bots.review.wait = 40 * time.Millisecond
	e.answers(askToDelete)
	r := e.addRoutine(t, "cleanup", agentproto.BotTrigger{Type: agentproto.BotTriggerSchedule, TimeOfDay: "09:30"})
	end := e.turn(t, func() {
		if err := e.svc.TestBotRoutine(r.ID); err != nil {
			t.Fatal(err)
		}
	})
	d := answerOf(t, e.ask(e.command("rm -rf build")))
	if d.Action != "decline" || d.Answers["reason"][0] != reviewNoAnswer {
		t.Fatalf("answer = %+v", d)
	}
	if row := e.lastRow(t); row.Outcome != agentproto.BotReviewExpired || row.Rule != "Delete build folders" {
		t.Fatalf("row = %+v, want it to offer the rule", row)
	}
	p := e.reviews()[0]
	if !strings.Contains(p, "may be away") || !strings.Contains(p, "Do the cleanup work.") {
		t.Fatal("the reviewer does not know which routine runs, and that the user may be away")
	}
	if d := answerOf(t, e.ask(e.command("rm -rf build"))); d.Action != "decline" || len(e.reviews()) != 1 {
		t.Fatal("no second card in the same run")
	}
	end()

	// The next run may ask again.
	e.svc.bots.review.wait = time.Minute
	end = e.turn(t, func() {
		if err := e.svc.TestBotRoutine(r.ID); err != nil {
			t.Fatal(err)
		}
	})
	defer end()
	answer := e.ask(e.command("rm -rf build"))
	if card := e.card(t); card.Review.ExpiresAtMs == 0 {
		t.Fatal("a card nobody asked for must close by itself")
	}
	e.svc.closeReviewCards("", agentproto.BotReviewClosed)
	answerOf(t, answer)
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
	if d := answerOf(t, answer); d.Action != "stopped" || len(e.svc.openReviewCards("")) != 0 {
		t.Fatalf("answer = %+v: no card may open for a stopped turn", d)
	}
}

func TestReviewWithoutReviewer(t *testing.T) {
	e := newReviewEnv(t)
	end := e.begin(t, "Build the app")
	defer end()
	e.answers("")
	answer := e.ask(e.command("npm run build"))
	card := e.card(t)
	if card.Review.Why == "" || card.Review.Rule != "" {
		t.Fatalf("review = %+v, want the user to decide", card.Review)
	}
	e.svc.closeReviewCards("", agentproto.BotReviewClosed)
	answerOf(t, answer)
}

func TestReviewQuestionsStayTheUsers(t *testing.T) {
	e := newReviewEnv(t)
	end := e.begin(t, "Build the app")
	defer end()
	answer := e.ask(agentproto.PendingRequest{Kind: agentproto.PendingRequestUserInput, SessionID: e.bot.ChatSessionID, Questions: []agentproto.PendingQuestion{{ID: "q", Question: "Which one?"}}})
	botWait(t, "the question", func() bool { return len(e.svc.PendingRequests(e.bot.ChatSessionID)) == 1 })
	q := e.svc.PendingRequests(e.bot.ChatSessionID)[0]
	if q.Review != nil || len(e.reviews()) != 0 {
		t.Fatalf("question = %+v after %d reviews", q, len(e.reviews()))
	}
	if err := e.svc.RespondRequest(context.Background(), q.SessionID, q.ID, agentproto.RequestDecision{Action: "answer", Answers: map[string][]string{"q": {"A"}}}); err != nil {
		t.Fatal(err)
	}
	if d := answerOf(t, answer); d.Answers["q"][0] != "A" {
		t.Fatalf("answer = %+v", d)
	}
}

func TestReviewSettings(t *testing.T) {
	e := newReviewEnv(t)
	end := e.begin(t, "Free some space")
	defer end()
	e.answers(askToDelete)
	rule := agentproto.BotReviewRule{ID: "r1", Text: " Deleting mail ", Action: agentproto.BotReviewAskFirst}

	answer := e.ask(e.command("rm -rf build"))
	e.card(t)
	allow := agentproto.BotReviewSettings{UpdatedAtMs: 10, Rules: []agentproto.BotReviewRule{{ID: "r0", Text: "Build", Action: agentproto.BotReviewAllow}}}
	if _, err := e.svc.SaveBotReview(allow); err != nil || len(e.svc.openReviewCards("")) != 1 {
		t.Fatalf("a new Allow rule closes no card: %v", err)
	}
	next := agentproto.BotReviewSettings{UpdatedAtMs: 20, Rules: append(allow.Rules, rule)}
	got, err := e.svc.SaveBotReview(next)
	if err != nil || got.Rules[1].Text != "Deleting mail" {
		t.Fatalf("saved = %+v, %v", got, err)
	}
	if d := answerOf(t, answer); d.Action != "decline" || e.lastRow(t).Outcome != agentproto.BotReviewClosed {
		t.Fatalf("changed rules must close the card: %+v", d)
	}
	if old, err := e.svc.SaveBotReview(agentproto.BotReviewSettings{UpdatedAtMs: 15, Off: true}); err != nil || old.Off || len(old.Rules) != 2 {
		t.Fatalf("an older copy won: %+v, %v", old, err)
	}
	if _, err := e.svc.SaveBotReview(agentproto.BotReviewSettings{UpdatedAtMs: 30, Rules: []agentproto.BotReviewRule{{ID: "x", Action: agentproto.BotReviewAllow}}}); err == nil {
		t.Fatal("an empty rule was saved")
	}

	// An Ask first rule may be about anything, also about looking.
	e.answers(`{"decision":"run","ask_rule":"ask-1"}`)
	answer = e.ask(e.command("ls mail"))
	if card := e.card(t); card.Review.AskRuleID != "r1" || card.Review.Rule != "" {
		t.Fatalf("review = %+v, want the rule that stopped it", card.Review)
	}

	// Off: no card, no reviewer.
	if _, err := e.svc.SaveBotReview(agentproto.BotReviewSettings{UpdatedAtMs: 40, Off: true, Rules: got.Rules}); err != nil {
		t.Fatal(err)
	}
	answerOf(t, answer)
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
	if set := again.svc.BotReview(); !set.Off || len(set.Rules) != 2 || set.UpdatedAtMs != 40 {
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
	done := make(chan error, 1)
	go func() { done <- call("service_start", agentproto.CapabilityRiskWrite, `{"command":["npm","start"]}`) }()
	card := e.card(t)
	if err := e.svc.RespondRequest(ctx, card.SessionID, card.ID, agentproto.RequestDecision{Action: "decline"}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || err.Error() != reviewSaidNo {
		t.Fatalf("the bot was told %v", err)
	}
	if row := e.lastRow(t); row.Detail != "npm start" {
		t.Fatalf("row = %+v", row)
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
	// Kong's own question stays a question, with Auto Review on or off.
	if _, err := e.svc.SaveBotReview(agentproto.BotReviewSettings{UpdatedAtMs: 99, Off: true}); err != nil {
		t.Fatal(err)
	}
	confirmed := make(chan bool, 1)
	go func() {
		ok, _ := e.svc.RequestCapabilityConfirmation(ctx, chat, "session_delete", "Delete the session Old notes", "{}")
		confirmed <- ok
	}()
	card = e.card(t)
	if card.Review.Why != "Delete the session Old notes" {
		t.Fatalf("review = %+v", card.Review)
	}
	if err := e.svc.RespondRequest(ctx, card.SessionID, card.ID, agentproto.RequestDecision{Action: "accept"}); err != nil || !<-confirmed {
		t.Fatalf("confirmed = %v", err)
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
