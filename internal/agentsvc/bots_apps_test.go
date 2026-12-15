package agentsvc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/apphub"
	"kong/internal/sealedfile"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// appEnv is a bot with a mail app that stands in for Gmail, and the calls it got.
type appEnv struct {
	*reviewEnv
	mu    sync.Mutex
	calls []string
	fail  bool
	found string // what search_threads answers
}

// toServer sends every request to one test server, whatever its address says.
type toServer struct{ base *url.URL }

func (t toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host, r.Host = t.base.Scheme, t.base.Host, t.base.Host
	return http.DefaultTransport.RoundTrip(r)
}

func newAppEnv(t *testing.T) *appEnv {
	t.Helper()
	e := &appEnv{reviewEnv: newReviewEnv(t)}
	srv := mcp.NewServer(&mcp.Implementation{Name: "mail", Version: "1"}, nil)
	for name, reads := range map[string]bool{"search_threads": true, "label_thread": false, "send_message": false} {
		srv.AddTool(&mcp.Tool{Name: name, InputSchema: map[string]any{"type": "object"}, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: reads}},
			func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				e.mu.Lock()
				defer e.mu.Unlock()
				if e.fail {
					return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "Mailbox is full"}}}, nil
				}
				e.calls = append(e.calls, req.Params.Name+" "+string(req.Params.Arguments))
				text := "ok"
				if name == "search_threads" && e.found != "" {
					text = e.found
				}
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
			})
	}
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mcpHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		e.svc.bots.apps.Close() // its open stream would hold up the server
		web.Close()
	})
	base, _ := url.Parse(web.URL)
	e.svc.bots.apps.Close()
	e.svc.bots.apps = apphub.New(apphub.Options{
		File:     sealedfile.Open(filepath.Join(t.TempDir(), "apps.sealed"), sealedfile.NewKeys(t.TempDir())),
		FilesDir: func() (string, error) { return t.TempDir(), nil },
		Client:   &http.Client{Transport: toServer{base}}, Now: e.svc.currentTime, Changed: e.svc.notifyBotsChanged, Version: "1",
	})
	return e
}

func (e *appEnv) sent() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.calls...)
}

// call runs a tool the way the gateway does: the review first, then the tool.
func (e *appEnv) call(tool, args string) (string, error) {
	risk := agentproto.CapabilityRiskWrite
	if err := e.svc.ReviewBotTool(context.Background(), e.bot.ChatSessionID, tool, risk, json.RawMessage(args)); err != nil {
		return "", err
	}
	handle := e.svc.HandleBotApps
	if tool == agentproto.CtrlMCPToolBotAppCall {
		handle = e.svc.HandleBotAppCall
	}
	out, err := handle(context.Background(), e.bot.ChatSessionID, json.RawMessage(args))
	return string(out), err
}

func (e *appEnv) addMail(t *testing.T) agentproto.BotApp {
	t.Helper()
	if _, err := e.call("apps", `{"action":"add","app":"gmail"}`); err != nil {
		t.Fatal(err)
	}
	apps, _ := e.svc.BotApps().List()
	if _, err := e.svc.BotApps().StartSignIn(t.Context(), agentproto.BotAppSignInInput{AppID: apps[0].ID, Token: "good"}); err != nil {
		t.Fatal(err)
	}
	return apps[0]
}

func (e *appEnv) drafts() []agentproto.BotDraft {
	var out []agentproto.BotDraft
	for _, ev := range e.events(agentproto.BotEventDraft) {
		out = append(out, *ev.Bot.Draft)
	}
	return out
}

func TestBotUsesApps(t *testing.T) {
	e := newAppEnv(t)
	end := e.begin(t, "Look at my mail")
	out, err := e.call("apps", `{"action":"search","query":"mail"}`)
	if err != nil || !strings.Contains(out, `"catalog_id":"gmail"`) {
		t.Fatalf("search = %s %v", out, err)
	}
	if out, err = e.call("apps", `{"action":"add","app":"gmail"}`); err != nil || !strings.Contains(out, `"needs_auth"`) {
		t.Fatalf("add = %s %v", out, err)
	}
	if n := len(e.reviews()); n != 1 || !strings.Contains(e.reviews()[0], "gmail") {
		t.Fatalf("adding an app had %d reviews", n)
	}
	cards := e.events(agentproto.BotEventConnect)
	if len(cards) != 1 || cards[0].Bot.Connect.Name != "Gmail" {
		t.Fatalf("connect cards = %+v", cards)
	}
	if _, err = e.call("app_call", `{"app":"Gmail","tool":"search_threads"}`); err == nil || !strings.Contains(err.Error(), "action connect") {
		t.Fatalf("a call before the sign-in: %v", err)
	}
	for _, secret := range []string{`{"action":"add","custom":{"name":"X","type":"remote","url":"https://x.example/mcp","token":"abc"}}`} {
		if _, err := e.call("apps", secret); err == nil || !strings.Contains(err.Error(), "never go through the chat") {
			t.Fatalf("a key in the chat: %v", err)
		}
	}
	app := e.svc.ListBots().Apps
	if len(app) != 1 || app[0].State() != agentproto.BotAppNeedsAuth {
		t.Fatalf("what the apps see = %+v", app)
	}
	if _, err := e.svc.BotApps().StartSignIn(t.Context(), agentproto.BotAppSignInInput{AppID: app[0].ID, Token: "good"}); err != nil {
		t.Fatal(err)
	}

	// Looking runs at once in an app of Kong's own list. A change is reviewed as the app's own tool.
	before := len(e.reviews())
	if out, err = e.call("app_call", `{"app":"gmail","tool":"search_threads","arguments":{"query":"invoice"}}`); err != nil || !strings.Contains(out, `"text":"ok"`) {
		t.Fatalf("looking = %s %v", out, err)
	}
	if len(e.reviews()) != before {
		t.Fatal("looking was reviewed")
	}
	e.answers(`{"decision":"block","why":"Not yours"}`)
	if _, err = e.call("app_call", `{"app":"Gmail","tool":"label_thread","arguments":{"threadId":"1"}}`); err == nil || !strings.Contains(err.Error(), "Not yours") {
		t.Fatalf("a blocked change: %v", err)
	}
	if r := e.reviews(); len(r) != before+1 || !strings.Contains(r[before], "Gmail: label_thread") || !strings.Contains(r[before], "threadId") {
		t.Fatalf("the reviewer read %q", r[len(r)-1])
	}
	if _, err = e.call("app_call", `{"app":"Gmail","tool":"nope"}`); err == nil {
		t.Fatal("a tool it does not have")
	}
	if got := e.sent(); len(got) != 1 || got[0] != `search_threads {"query":"invoice"}` {
		t.Fatalf("calls = %q", got)
	}
	blk, _ := e.svc.botTurnBlock(e.chat(t))
	mustContain(t, "the bot block", blk, "The user's apps", "- Gmail\n")
	end()
}

func TestBotAddsProgramsOnlyWithTheUser(t *testing.T) {
	e := newAppEnv(t)
	defer e.begin(t, "Add my notes server")()
	if err := e.svc.storeBotReview(func(s agentproto.BotReviewSettings) (agentproto.BotReviewSettings, error) {
		s.Off = true
		return s, nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ args, title string }{
		{`{"action":"add","custom":{"name":"Notes","type":"command","command":"/bin/sh"}}`, "runs a program"},
		{`{"action":"add","custom":{"name":"Home","type":"remote","url":"http://192.168.1.4/mcp"}}`, "your own network"},
	} {
		done := make(chan error, 1)
		go func() { _, err := e.call("apps", c.args); done <- err }()
		card := e.card(t)
		if !strings.Contains(card.Review.Title, c.title) || card.Review.Rule != "" {
			t.Fatalf("card = %+v", card.Review)
		}
		if err := e.svc.RespondRequest(t.Context(), e.bot.ChatSessionID, card.ID, agentproto.RequestDecision{Action: "decline"}); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err == nil || !strings.Contains(err.Error(), "said no") {
			t.Fatalf("after a no: %v", err)
		}
	}
	if apps, _ := e.svc.BotApps().List(); len(apps) != 0 {
		t.Fatalf("apps = %+v", apps)
	}
}

func TestBotDrafts(t *testing.T) {
	e := newAppEnv(t)
	end := e.begin(t, "Write to Sam")
	e.addMail(t)
	file := filepath.Join(t.TempDir(), "plan.txt")
	if err := os.WriteFile(file, []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	mail := func(subject string) string {
		raw, _ := json.Marshal(map[string]any{"app": "Gmail", "tool": "send_message", "arguments": map[string]any{
			"to": []string{"sam@example.com"}, "subject": subject, "body": "Hi Sam", "htmlBody": "<p>Hi Sam</p>",
			"attachments": []any{map[string]any{"content": map[string]any{"$file": file}}},
		}})
		return string(raw)
	}
	before := len(e.reviews())
	out, err := e.call("app_call", mail("Plan"))
	if err != nil || !strings.Contains(out, "Not sent") || len(e.sent()) != 0 || len(e.reviews()) != before {
		t.Fatalf("a draft = %s %v, calls %q", out, err, e.sent())
	}
	d := e.drafts()[0]
	if d.State != agentproto.BotDraftOpen || d.Kind != agentproto.BotDraftEmail || d.To[0] != "sam@example.com" || d.Subject != "Plan" || d.Body != "Hi Sam" || len(d.Files) != 1 || d.Files[0] != "plan.txt" {
		t.Fatalf("draft = %+v", d)
	}

	// A file that changed is not sent before the user looks again.
	if err := os.WriteFile(file, []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	body, to := "Hello Sam", []string{"sam@example.com", "kim@example.com"}
	answer := agentproto.BotDraftAnswerInput{BotID: e.bot.ID, DraftID: d.ID, Send: true, Body: &body, To: &to}
	if err := e.svc.AnswerBotDraft(t.Context(), answer); err == nil || !strings.Contains(err.Error(), "plan.txt changed") || len(e.sent()) != 0 {
		t.Fatalf("a changed file: %v", err)
	}
	e.fail = true
	if err := e.svc.AnswerBotDraft(t.Context(), answer); err == nil || err.Error() != "Mailbox is full" {
		t.Fatalf("the app did not take it: %v", err)
	}
	e.fail = false
	if err := e.svc.AnswerBotDraft(t.Context(), answer); err != nil {
		t.Fatal(err)
	}
	if got := e.sent(); len(got) != 1 || !strings.Contains(got[0], `"body":"Hello Sam"`) || !strings.Contains(got[0], "kim@example.com") || strings.Contains(got[0], "htmlBody") || !strings.Contains(got[0], `"content":"djI="`) {
		t.Fatalf("sent = %q", got)
	}
	if err := e.svc.AnswerBotDraft(t.Context(), answer); err == nil || len(e.sent()) != 1 {
		t.Fatalf("sent twice: %v", err)
	}
	if ds := e.drafts(); len(ds) != 2 || ds[1].ID != d.ID || ds[1].State != agentproto.BotDraftSent || !ds[1].Edited || ds[1].Body != "Hello Sam" {
		t.Fatalf("drafts = %+v", ds)
	}
	if _, err = e.call("app_call", mail("Second")); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AnswerBotDraft(t.Context(), agentproto.BotDraftAnswerInput{BotID: e.bot.ID, DraftID: e.drafts()[2].ID}); err != nil {
		t.Fatal(err)
	}
	blk, _ := e.svc.botTurnBlock(e.chat(t))
	mustContain(t, "the bot block", blk, `"Plan" to sam@example.com, kim@example.com: the user changed it and sent it`, `"Second" to sam@example.com: discarded, not sent`)

	// With drafts off, mail the user asked for is reviewed like any other change. On its own the bot still drafts.
	off := true
	if _, err := e.svc.UpsertBot(t.Context(), agentproto.BotUpsertInput{ID: e.bot.ID, DraftsOff: &off}); err != nil {
		t.Fatal(err)
	}
	if out, err = e.call("app_call", mail("Third")); err != nil || !strings.Contains(out, `"ok"`) || len(e.sent()) != 2 {
		t.Fatalf("without drafts = %s %v", out, err)
	}
	if r := e.reviews(); !strings.Contains(r[len(r)-1], "Gmail: send_message") {
		t.Fatal("mail without a draft was not reviewed")
	}
	end()
	if out, err = e.call("app_call", mail("Fourth")); err != nil || !strings.Contains(out, "Not sent") || len(e.sent()) != 2 {
		t.Fatalf("on its own = %s %v", out, err)
	}
}

// A routine can wait for news in an app. Each check is one call of a tool that only reads.
func TestAppWatchStartsOnChange(t *testing.T) {
	e := newAppEnv(t)
	end := e.begin(t, "Tell me about new invoices")
	e.addMail(t)
	end()
	e.found = `{"threads":[{"id":"1","subject":"Hello"}]}`
	name, instruction := "Invoices", "Tell me what came in"
	save := func(tr agentproto.BotTrigger) (agentproto.BotRoutineView, error) {
		tr.Type = agentproto.BotTriggerWatch
		return e.svc.SaveBotRoutine(t.Context(), agentproto.BotRoutineSaveInput{BotID: e.bot.ID, Name: &name, Instruction: &instruction, Triggers: []agentproto.BotTrigger{tr}})
	}
	for _, tr := range []agentproto.BotTrigger{
		{App: "Gmail"}, // no tool
		{App: "Slack", AppTool: "search"},
		{App: "Gmail", AppTool: "label_thread"}, // it changes things
		{App: "Gmail", AppTool: "search_threads", Command: "date"},
		{App: "Gmail", AppTool: "search_threads", AppAccount: "Work"},
	} {
		if _, err := save(tr); err == nil {
			t.Fatalf("%+v was saved", tr)
		}
	}
	r, err := save(agentproto.BotTrigger{App: "Gmail", AppTool: "search_threads", AppInput: map[string]any{"query": "invoice"}, EveryMinutes: 5})
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.found = `{"threads":[{"id":"2","subject":"Invoice 7"},{"id":"1","subject":"Hello"}]}`
	e.mu.Unlock()
	e.later(5 * time.Minute)
	e.waitRuns(t, r.ID, 1)
	mustContain(t, "the prompt", e.driver.lastPrompt(), "What Gmail answers to search_threads changed.", "Invoice 7")
	for _, c := range e.sent() {
		if c != `search_threads {"query":"invoice"}` {
			t.Fatalf("a check called %s", c)
		}
	}
}
