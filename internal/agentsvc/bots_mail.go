//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/apphub"
	"kong/internal/mailbox"
	"kong/internal/sealedfile"
)

// The user's mailboxes. Kong follows each one's inbox and hands new mail to
// the primary bot (bots_inbox.go). Bots read and answer mail with app_call, as
// they do with a connected app: the mailboxes are the accounts of one app of
// Kong's own. A mail a bot writes waits for the user as a draft.

const (
	mailFile    = "mail.sealed"
	mailAppID   = "kong-mailbox"
	mailAppName = "Mailbox"
	mailTimeout = 50 * time.Second
	maxMailbox  = 10
)

var (
	errBotsClosing   = errors.New("Kong is closing")
	errMailboxGone   = &agentproto.BotInvalidError{Field: "id", Reason: "there is no such mailbox"}
	errMailboxesFull = &agentproto.BotInvalidError{Field: "address", Reason: "there is no room for another mailbox"}
)

// botMail is the mailboxes of this computer.
type botMail struct {
	mu       sync.Mutex
	file     *sealedfile.File
	accounts []mailbox.Account
	states   map[string]mailState // by account
	stop     context.CancelFunc   // ends the following
	// check and follow are replaced in tests.
	check  func(context.Context, mailbox.Account) error
	follow func(context.Context, mailbox.Account, mailbox.Following)
}

type mailState struct{ state, problem string }

type mailDoc struct {
	Accounts []mailbox.Account `json:"accounts"`
}

// openBotMail reads the mailboxes in the background, because the system's key
// store may have to ask the user first.
func (s *Service) openBotMail() {
	m := s.bots
	box := &m.inbox.mail
	path := filepath.Join(m.files.root, mailFile)
	box.mu.Lock()
	box.file, box.states = sealedfile.Open(path, sealedfile.NewKeys(s.stateDir)), map[string]mailState{}
	box.check, box.follow = mailbox.Check, mailbox.Follow
	box.mu.Unlock()
	if _, err := os.Stat(path); err != nil {
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		var doc mailDoc
		if err := box.file.Load(&doc); err != nil {
			s.diagEvent("agent", "bots.mail_load_failed", map[string]any{"error": err.Error()})
			if !errors.Is(err, sealedfile.ErrUnreadable) || box.file.SetAside() != nil {
				return
			}
		}
		box.mu.Lock()
		box.accounts = append(doc.Accounts, box.accounts...)
		box.mu.Unlock()
		s.followMail()
	}()
}

// list is the mailboxes without their passwords.
func (b *botMail) list() []agentproto.MailAccount {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []agentproto.MailAccount
	for _, a := range b.accounts {
		st := b.states[a.ID]
		a.State, a.Problem = st.state, st.problem
		out = append(out, a.MailAccount)
	}
	return out
}

func (b *botMail) find(id string) (mailbox.Account, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := slices.IndexFunc(b.accounts, func(a mailbox.Account) bool { return a.ID == id || strings.EqualFold(a.Address, id) })
	if i < 0 {
		return mailbox.Account{}, false
	}
	return b.accounts[i], true
}

// followMail starts following every mailbox anew.
func (s *Service) followMail() {
	m := s.bots
	box := &m.inbox.mail
	m.mu.Lock()
	off, closed := m.meta.Inbox.MailOff, m.closed
	m.mu.Unlock()
	box.mu.Lock()
	defer box.mu.Unlock()
	if box.stop != nil {
		box.stop()
		box.stop = nil
	}
	box.states = map[string]mailState{}
	if off || closed {
		return
	}
	ctx, stop := context.WithCancel(m.ctx)
	box.stop = stop
	for _, a := range box.accounts {
		m.mu.Lock()
		cursor := m.meta.MailCursors[a.ID]
		m.mu.Unlock()
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			box.follow(ctx, a, mailbox.Following{
				Cursor: cursor,
				OnMail: func(mail mailbox.Mail) { s.receiveMail(a, mail) },
				OnCursor: func(c mailbox.Cursor) {
					m.mu.Lock()
					defer m.mu.Unlock()
					if m.meta.MailCursors == nil {
						m.meta.MailCursors = map[string]mailbox.Cursor{}
					}
					m.meta.MailCursors[a.ID] = c
					s.saveBotsNoteLocked("mail")
				},
				OnState: func(state string, err error) {
					box.mu.Lock()
					changed := ctx.Err() == nil && box.states[a.ID] != mailState{state, errorText(err)}
					if changed {
						box.states[a.ID] = mailState{state, errorText(err)}
					}
					box.mu.Unlock()
					if changed && state != agentproto.MailConnecting {
						s.notifyBotScreen(agentproto.BotScreen{})
					}
				},
			})
		}()
	}
}

// receiveMail hands a new mail to the bot.
func (s *Service) receiveMail(a mailbox.Account, mail mailbox.Mail) {
	from := mail.From
	if mailbox.Bare(from) == strings.ToLower(a.Address) {
		from = "the user themselves (" + from + ")"
	}
	s.receive(agentproto.Inbound{Source: agentproto.InboundMail, From: from, Subject: mail.Subject, Text: mail.Words(a.Address), Self: a.Address})
}

// SaveMailbox adds a mailbox, or changes one, once its server lets Kong in.
func (s *Service) SaveMailbox(ctx context.Context, in agentproto.MailAccountInput) (agentproto.BotInbox, error) {
	box := &s.bots.inbox.mail
	acct, err := mailbox.WithServers(in.MailAccount)
	if err != nil {
		return agentproto.BotInbox{}, &agentproto.BotInvalidError{Field: "address", Reason: err.Error()}
	}
	acct.State, acct.Problem = "", ""
	next := mailbox.Account{MailAccount: acct, Password: strings.TrimSpace(in.Password)}
	if next.ID != "" {
		old, ok := box.find(next.ID)
		if !ok {
			return agentproto.BotInbox{}, errMailboxGone
		}
		next.Password = cmp.Or(next.Password, old.Password)
	} else if old, ok := box.find(next.Address); ok {
		next.ID = old.ID
	} else {
		next.ID = newBotRandomID("mail_", 10)
	}
	ctx, cancel := context.WithTimeout(ctx, mailTimeout)
	defer cancel()
	if err := box.check(ctx, next); err != nil {
		return agentproto.BotInbox{}, &agentproto.BotInvalidError{Field: "password", Reason: err.Error()}
	}
	box.mu.Lock()
	list := slices.Clone(box.accounts)
	if i := slices.IndexFunc(list, func(a mailbox.Account) bool { return a.ID == next.ID }); i >= 0 {
		list[i] = next
	} else if list = append(list, next); len(list) > maxMailbox {
		box.mu.Unlock()
		return agentproto.BotInbox{}, errMailboxesFull
	}
	if err = box.file.Save(mailDoc{Accounts: list}); err == nil {
		box.accounts = list
	}
	box.mu.Unlock()
	if err != nil {
		return agentproto.BotInbox{}, err
	}
	s.mailChanged()
	return s.BotInbox(), nil
}

// RemoveMailbox forgets a mailbox and its password.
func (s *Service) RemoveMailbox(id string) (agentproto.BotInbox, error) {
	box := &s.bots.inbox.mail
	box.mu.Lock()
	list := slices.DeleteFunc(slices.Clone(box.accounts), func(a mailbox.Account) bool { return a.ID == id })
	if len(list) == len(box.accounts) {
		box.mu.Unlock()
		return agentproto.BotInbox{}, errMailboxGone
	}
	err := box.file.Save(mailDoc{Accounts: list})
	if err == nil {
		box.accounts = list
	}
	box.mu.Unlock()
	if err != nil {
		return agentproto.BotInbox{}, err
	}
	s.bots.mu.Lock()
	delete(s.bots.meta.MailCursors, id)
	s.saveBotsNoteLocked("mail")
	s.bots.mu.Unlock()
	s.mailChanged()
	return s.BotInbox(), nil
}

func (s *Service) mailChanged() {
	s.followMail()
	s.notifyBotScreen(agentproto.BotScreen{})
	s.notifyBotsChanged()
}

// knownApps are the connected apps and Kong's own: those that work in the
// browser and, when there is one, the mailbox.
func (s *Service) knownApps(apps []agentproto.BotApp) []agentproto.BotApp {
	apps = withWebApps(apps)
	list := s.bots.inbox.mail.list()
	if len(list) == 0 {
		return apps
	}
	app := agentproto.BotApp{ID: mailAppID, Name: mailAppName, Description: "The user's e-mail: find, read, and answer it, and write new mail.", Type: agentproto.BotAppCommand}
	for _, a := range list {
		acc := agentproto.BotAppAccount{ID: a.ID, Label: a.Address, State: agentproto.BotAppReady}
		if a.State == agentproto.MailFailed {
			acc.State, acc.Error = agentproto.BotAppFailed, a.Problem
		}
		app.Accounts = append(app.Accounts, acc)
	}
	return append(apps, app)
}

const mailSendTool = "send_message"

// mailTools are the tools of the mailbox.
var mailTools = []agentproto.BotAppTool{
	{Name: "list_messages", Title: "Find mail", ReadOnly: true, Description: "List mail in the inbox, the newest first, with the first words of each.", InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Words to look for in the sender, the subject, or the text."},"unread":{"type":"boolean"},"limit":{"type":"integer","description":"20 unless given, 100 at most."}}}`)},
	{Name: "read_message", Title: "Read a mail", ReadOnly: true, Description: "Read one mail in full. It stays unread for the user.", InputSchema: json.RawMessage(`{"type":"object","properties":{"uid":{"type":"integer"}},"required":["uid"]}`)},
	{Name: mailSendTool, Title: "Send a mail", Description: "Write a new mail, or answer one with reply_to_uid, which needs no recipients or subject.", InputSchema: json.RawMessage(`{"type":"object","properties":{"to":{"type":"array","items":{"type":"string"}},"cc":{"type":"array","items":{"type":"string"}},"bcc":{"type":"array","items":{"type":"string"}},"subject":{"type":"string"},"body":{"type":"string","description":"Plain text."},"reply_to_uid":{"type":"integer"},"attachments":{"type":"array","items":{"type":"object","properties":{"filename":{"type":"string"},"content":{"description":"The file in base64, or {\"$file\":\"/path\"}."}},"required":["filename","content"]}}},"required":["body"]}`)},
}

// appTools lists the tools of an app.
func (s *Service) appTools(ctx context.Context, appID, accountID string) ([]agentproto.BotAppTool, error) {
	if appID == mailAppID {
		return mailTools, nil
	}
	if web, ok := findWebApp(appID); ok {
		return web.tools, nil
	}
	return s.bots.apps.Tools(ctx, appID, accountID)
}

// appTool looks a tool of an app up.
func (s *Service) appTool(ctx context.Context, app agentproto.BotApp, accountID, name string) (apphub.ToolInfo, error) {
	tools := mailTools
	if web, ok := findWebApp(app.ID); ok {
		tools = web.tools
	} else if app.ID != mailAppID {
		return s.bots.apps.Tool(ctx, app.ID, accountID, name)
	}
	i := slices.IndexFunc(tools, func(t agentproto.BotAppTool) bool { return t.Name == name })
	if i < 0 {
		var names []string
		for _, t := range tools {
			names = append(names, t.Name)
		}
		return apphub.ToolInfo{}, &agentproto.BotInvalidError{Field: "tool", Reason: app.Name + " has " + strings.Join(names, ", ")}
	}
	t := tools[i]
	info := apphub.ToolInfo{App: app, Title: t.Title, Reads: t.ReadOnly, SaysReads: t.ReadOnly}
	if t.Name == mailSendTool {
		info.Draft = &apphub.Draft{Kind: apphub.DraftEmail, To: "to", Cc: "cc", Bcc: "bcc", Subject: "subject", Body: "body", Files: "attachments"}
	}
	return info, nil
}

// callApp runs a tool of an app.
func (s *Service) callApp(ctx context.Context, sessionID, appID, accountID, tool string, args map[string]any) (apphub.Result, error) {
	if web, ok := findWebApp(appID); ok {
		return s.callWebApp(ctx, sessionID, web, tool, args)
	}
	if appID != mailAppID {
		return s.bots.apps.Call(ctx, sessionID, appID, accountID, tool, args)
	}
	list := s.bots.inbox.mail.list()
	if accountID == "" && len(list) > 0 {
		accountID = list[0].ID
	}
	acct, ok := s.bots.inbox.mail.find(accountID)
	if !ok {
		return apphub.Result{}, errMailboxGone
	}
	ctx, cancel := context.WithTimeout(ctx, mailTimeout)
	defer cancel()
	out, err := callMail(ctx, acct, tool, args)
	if err != nil {
		return apphub.Result{Text: err.Error(), Error: true}, nil
	}
	raw, err := json.Marshal(out)
	return apphub.Result{Text: string(raw)}, err
}

type mailArgs struct {
	Query       string   `json:"query"`
	Unread      bool     `json:"unread"`
	Limit       int      `json:"limit"`
	UID         uint32   `json:"uid"`
	To          []string `json:"to"`
	Cc          []string `json:"cc"`
	Bcc         []string `json:"bcc"`
	Subject     string   `json:"subject"`
	Body        string   `json:"body"`
	ReplyTo     uint32   `json:"reply_to_uid"`
	Attachments []struct {
		Filename string `json:"filename"`
		Content  string `json:"content"`
	} `json:"attachments"`
}

func callMail(ctx context.Context, acct mailbox.Account, tool string, args map[string]any) (any, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	var in mailArgs
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	switch tool {
	case "list_messages":
		return mailbox.List(ctx, acct, mailbox.Search{Words: in.Query, Unread: in.Unread, Limit: cmp.Or(in.Limit, 20)})
	case "read_message":
		return mailbox.Read(ctx, acct, in.UID)
	case mailSendTool:
		d := mailbox.Draft{To: in.To, Cc: in.Cc, Bcc: in.Bcc, Subject: in.Subject, Text: in.Body}
		for _, f := range in.Attachments {
			data, err := base64.StdEncoding.DecodeString(f.Content)
			if err != nil {
				return nil, errors.New(f.Filename + " is not in base64")
			}
			d.Files = append(d.Files, mailbox.File{Name: f.Filename, Data: data})
		}
		if in.ReplyTo != 0 {
			answered, err := mailbox.Read(ctx, acct, in.ReplyTo)
			if err != nil {
				return nil, err
			}
			d.Answers = &answered
		}
		return map[string]bool{"sent": true}, mailbox.Send(ctx, acct, d)
	}
	return nil, errors.New("the mailbox has no tool " + tool)
}
