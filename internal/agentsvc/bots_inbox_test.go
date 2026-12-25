//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botmemory"
	"kong/internal/macnotices"
	"kong/internal/mailbox"
)

// inboxDriver answers the questions about messages from outside.
type inboxDriver struct {
	*botScriptDriver
	mu     sync.Mutex
	answer string
	asked  []string
}

func (d *inboxDriver) GenerateText(_ context.Context, req agentproto.ProviderTextGenRequest) (agentproto.ProviderTextGenResult, error) {
	if !strings.Contains(req.Prompt, "An external message just arrived") {
		return agentproto.ProviderTextGenResult{Text: "NO"}, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked = append(d.asked, req.Prompt)
	if d.answer == "" {
		return agentproto.ProviderTextGenResult{}, errors.New("offline")
	}
	return agentproto.ProviderTextGenResult{Text: d.answer}, nil
}

func (d *inboxDriver) says(answer string) {
	d.mu.Lock()
	d.answer = answer
	d.mu.Unlock()
}

func (d *inboxDriver) last() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.asked[len(d.asked)-1]
}

func newInboxEnv(t *testing.T) (*cardEnv, *inboxDriver) {
	t.Helper()
	env := &cardEnv{botEnv: newPrimaryEnv(t, nil, "en")}
	d := &inboxDriver{botScriptDriver: env.driver}
	env.svc.RegisterDriver(d)
	env.noCheckIns(t)
	env.setMode(t, agentproto.RuntimeModeWorkspaceWrite)
	return env, d
}

func (e *botEnv) jobsOf(t *testing.T) []agentproto.Session {
	t.Helper()
	var out []agentproto.Session
	for _, s := range e.svc.store.Snapshot().Sessions {
		if s.BotID == e.bot.ID && !s.IsBotChat() {
			out = append(out, s)
		}
	}
	return out
}

// given waits until an engine got a prompt with these words.
func (e *botEnv) given(t *testing.T, words string) {
	t.Helper()
	botWait(t, "a prompt with "+words, func() bool {
		return slices.ContainsFunc(e.driver.allPrompts(), func(p string) bool { return strings.Contains(p, words) })
	})
}

// A message is dropped, told, or worked on, and a sender stays in one job.
func TestInboundIsSorted(t *testing.T) {
	e, d := newInboxEnv(t)
	if err := e.svc.changeMemories(e.bot.ID, []botmemory.Memory{{ID: "m1", Content: "Amy is their sister"}}, "chat", time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	mail := agentproto.Inbound{Source: agentproto.InboundMail, From: "Amy <amy@x.com>", Subject: "Dinner?", Text: "Free tonight? Card 4111 1111 1111 1111", Self: "me@x.com"}

	d.says(`{"action":"ignore","reason":"ad"}`)
	e.svc.takeInbound(mail)
	if e.posts() != 0 || len(e.jobsOf(t)) != 0 {
		t.Fatal("a dropped message shows")
	}
	if q := d.last(); !strings.Contains(q, "Amy is their sister") || strings.Contains(q, "4111 1111") {
		t.Fatalf("what triage reads:\n%s", q)
	}

	d.says(`{"action":"notify","interrupt":false,"summary":"She asks about dinner."}`)
	e.svc.takeInbound(mail)
	e.posted(t, "**Mail from Amy <amy@x.com>:** She asks about dinner.")
	hold := make(chan struct{})
	e.driver.push(botTurnStep{hold: hold, reply: "I drafted a yes."})
	d.says(`{"action":"new_thread","interrupt":true,"title":"Answer Amy","summary":"She waits for an answer."}`)
	e.svc.takeInbound(mail)
	e.posted(t, "**Mail from Amy <amy@x.com>:** She waits for an answer.\n\nI'm on it and will tell you how it goes.")
	jobs := e.jobsOf(t)
	if len(jobs) != 1 || jobs[0].Title != "Answer Amy" {
		t.Fatalf("jobs %+v", jobs)
	}
	e.given(t, "[Incoming email from Amy <amy@x.com> to the user (me@x.com): Dinner?]")
	close(hold)
	if got := e.posted(t, "I drafted a yes."); got.Quote != "" {
		t.Fatalf("its report quotes %q", got.Quote)
	}

	e.driver.push(botTurnStep{reply: "(no output)"})
	mail.Subject, mail.Text = "Re: Dinner?", "Make it 8"
	d.says(`{"action":"new_thread","title":"Another one"}`)
	e.svc.takeInbound(mail)
	e.given(t, "Make it 8")
	if jobs = e.jobsOf(t); len(jobs) != 1 {
		t.Fatalf("the answer opened a job of its own: %d", len(jobs))
	}
	waitForSessionIdle(t, e.svc, jobs[0].ID)
}

// Without an answer of the model, and past the hourly limit, rules decide.
func TestInboundWithoutTriage(t *testing.T) {
	e, d := newInboxEnv(t)
	e.svc.takeInbound(agentproto.Inbound{Source: agentproto.InboundMail, From: "bank@x.com", Subject: "Statement"})
	e.posted(t, "**Mail from bank@x.com:** Statement")
	e.svc.takeInbound(agentproto.Inbound{Source: agentproto.InboundNotice, From: "Slack", Subject: "#design", Text: "hi"})
	d.says(`{"action":"notify","summary":"asked"}`)
	for range maxInboundPerHour {
		e.svc.takeInbound(agentproto.Inbound{Source: agentproto.InboundNotice, From: "Slack", Text: "ping"})
	}
	if n := e.posts(); n > maxInboundPerHour {
		t.Fatalf("%d messages about %d", n, maxInboundPerHour)
	}
	d.mu.Lock()
	asked := len(d.asked)
	d.mu.Unlock()
	if asked != maxInboundPerHour {
		t.Fatalf("asked %d times", asked)
	}
}

// The settings decide which notifications go to the bot.
func TestNoticeSettings(t *testing.T) {
	e, d := newInboxEnv(t)
	d.says(`{"action":"notify","summary":"seen"}`)
	on, muted := true, []string{"com.x.chat:mum", "com.x.chat:Mum", " "}
	box, err := e.svc.SetBotInbox(agentproto.InboxSetInput{JustTell: &on, MutedChats: &muted})
	if err != nil || len(box.MutedChats) != 1 || !box.JustTell || box.Notices {
		t.Fatalf("settings %+v, %v", box, err)
	}
	show := func(title string) {
		e.svc.takeNotices(macnotices.Batch{BundleID: "com.x.chat", App: "Chat", Items: []macnotices.Notice{{BundleID: "com.x.chat", Title: title, Body: "hi"}}})
	}
	show("Mum")
	show("Dad")
	e.posted(t, "**Chat:** seen")
	if q := d.last(); !strings.Contains(q, "Starting work is switched off") || !strings.Contains(q, "Subject: Dad") {
		t.Fatalf("asked:\n%s", q)
	}
	time.Sleep(30 * time.Millisecond)
	if n := e.posts(); n != 1 {
		t.Fatalf("%d messages", n)
	}
}

// A mailbox is checked, kept sealed, followed from where it was, and shows to
// bots as an app whose mail goes out as drafts.
func TestMailboxes(t *testing.T) {
	e, d := newInboxEnv(t)
	d.says(`{"action":"notify","summary":"New rent."}`)
	box := &e.svc.bots.inbox.mail
	follows := make(chan mailbox.Following, 4)
	box.mu.Lock()
	box.check = func(_ context.Context, a mailbox.Account) error {
		if a.Password != "right" {
			return mailbox.ErrSignIn
		}
		return nil
	}
	box.follow = func(ctx context.Context, _ mailbox.Account, f mailbox.Following) {
		follows <- f
		f.OnState(agentproto.MailConnected, nil)
		<-ctx.Done()
	}
	box.mu.Unlock()
	in := agentproto.MailAccountInput{MailAccount: agentproto.MailAccount{Address: "me@gmail.com"}, Password: "wrong"}
	if _, err := e.svc.SaveMailbox(context.Background(), in); err == nil || !strings.Contains(err.Error(), "app password") {
		t.Fatalf("a wrong password: %v", err)
	}
	in.Password = "right"
	got, err := e.svc.SaveMailbox(context.Background(), in)
	if err != nil || len(got.Mail) != 1 || got.Mail[0].IMAPHost != "imap.gmail.com" {
		t.Fatalf("saved %+v, %v", got, err)
	}
	if raw, err := os.ReadFile(filepath.Join(e.svc.bots.files.root, mailFile)); err != nil || strings.Contains(string(raw), "right") {
		t.Fatalf("the password can be read in the file, %v", err)
	}
	f := <-follows
	f.OnCursor(mailbox.Cursor{UID: 7, Validity: 1})
	f.OnMail(mailbox.Mail{From: "Home <home@x.com>", Subject: "Rent", Text: "It goes up."})
	e.posted(t, "**Mail from Home <home@x.com>:** New rent.")

	ctx := context.Background()
	tools, err := e.svc.HandleBotApps(ctx, e.bot.ChatSessionID, json.RawMessage(`{"action":"tools","app":"mailbox"}`))
	if err != nil || !strings.Contains(string(tools), "reply_to_uid") {
		t.Fatalf("tools %s, %v", tools, err)
	}
	out, err := e.svc.HandleBotAppCall(ctx, e.bot.ChatSessionID, json.RawMessage(`{"app":"Mailbox","tool":"send_message","arguments":{"to":["home@x.com"],"subject":"Rent","body":"No"}}`))
	if err != nil || !strings.Contains(string(out), `"draft"`) {
		t.Fatalf("a mail went out without the user: %s, %v", out, err)
	}

	off, yes := false, true
	if _, err := e.svc.SetBotInbox(agentproto.InboxSetInput{MailOff: &yes}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetBotInbox(agentproto.InboxSetInput{MailOff: &off}); err != nil {
		t.Fatal(err)
	}
	if f = <-follows; f.Cursor.UID != 7 {
		t.Fatalf("it starts over at %+v", f.Cursor)
	}
	if got, err = e.svc.RemoveMailbox(got.Mail[0].ID); err != nil || len(got.Mail) != 0 {
		t.Fatalf("removed: %+v, %v", got, err)
	}
}
