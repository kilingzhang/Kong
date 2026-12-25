//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botinbox"
	"kong/internal/agentsvc/botmemory"
	"kong/internal/kongdb"
	"kong/internal/macnotices"
	"kong/locales"
)

// New mail and the notifications other apps show on a Mac go to the user's
// primary bot. A small model sorts each one: most are dropped, some the bot
// tells the user about, and what is work becomes a job of the bot, whose last
// message is texted to the user like that of any job. A sender's messages stay
// in one job. After Alma's Inbound (server-go/internal/personal/turns.go).

const (
	// maxInboundPerHour caps the questions to the small model. Past it a
	// message is passed on by rule.
	maxInboundPerHour = 30
	maxBotRoutes      = 200
	// maxAppJobs is how many earlier jobs triage chooses from.
	maxAppJobs = 12
	// primaryHomeFor is how long the computer of the primary bot is not looked
	// for again.
	primaryHomeFor     = 10 * time.Minute
	primaryHomeTimeout = 20 * time.Second
	noticesCopyDir     = "notices"
)

// botRoute is the job that messages of one conversation go to.
type botRoute struct {
	Key       string `json:"key"`
	SessionID string `json:"session_id"`
	Title     string `json:"title,omitempty"`
}

// botInbox is what brings messages in on this computer.
type botInbox struct {
	notices macnotices.Watcher
	mail    botMail

	sortMu sync.Mutex  // one message at a time
	times  []time.Time // the last hour's messages; belongs to sortMu
	homeAt time.Time   // when primaryHome last looked; belongs to botManager.mu
}

// openBotInbox starts what brings messages in, as far as it is turned on.
func (s *Service) openBotInbox() {
	m := s.bots
	in := &m.inbox
	in.notices.Dir = filepath.Join(m.files.root, noticesCopyDir)
	in.notices.OnBatch = s.takeNotices
	in.notices.OnChange = s.keepNoticeApps
	m.mu.Lock()
	in.notices.SetApps(m.meta.NoticeApps)
	in.notices.Set(m.meta.Inbox.Notices)
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		in.notices.Run(m.ctx)
	}()
	s.openBotMail()
}

// keepNoticeApps saves which apps showed notifications, for the list in
// Settings.
func (s *Service) keepNoticeApps() {
	_, apps := s.bots.inbox.notices.State()
	m := s.bots
	m.mu.Lock()
	m.meta.NoticeApps = apps
	s.saveBotsNoteLocked("notice_apps")
	m.mu.Unlock()
	s.notifyBotScreen(agentproto.BotScreen{}) // the page shows with the bots' computer
}

// BotInbox says what of this computer goes to the bot.
func (s *Service) BotInbox() agentproto.BotInbox {
	status, apps := s.bots.inbox.notices.State()
	mail := s.bots.inbox.mail.list() // first: followMail holds its lock while it takes the bots'
	s.bots.mu.Lock()
	defer s.bots.mu.Unlock()
	return agentproto.BotInbox{InboxSettings: s.bots.meta.Inbox, Status: status, Apps: apps, Mail: mail}
}

// SetBotInbox changes the settings it names.
func (s *Service) SetBotInbox(in agentproto.InboxSetInput) (agentproto.BotInbox, error) {
	m := s.bots
	m.mu.Lock()
	before := m.meta.Inbox
	now := before
	set := func(to *bool, from *bool) {
		if from != nil {
			*to = *from
		}
	}
	names := func(to *[]string, from *[]string) {
		if from != nil {
			*to = inboxNames(*from)
		}
	}
	set(&now.Notices, in.Notices)
	set(&now.MailOff, in.MailOff)
	set(&now.JustTell, in.JustTell)
	names(&now.MutedApps, in.MutedApps)
	names(&now.MutedChats, in.MutedChats)
	names(&now.IgnoreFrom, in.IgnoreFrom)
	names(&now.OnlyFrom, in.OnlyFrom)
	m.meta.Inbox = now
	err := s.saveBotsLocked()
	if err != nil {
		m.meta.Inbox = before
	}
	m.mu.Unlock()
	if err != nil {
		return agentproto.BotInbox{}, err
	}
	if before.Notices != now.Notices {
		m.inbox.notices.Set(now.Notices)
	}
	if before.MailOff != now.MailOff {
		s.followMail()
	}
	s.notifyBotScreen(agentproto.BotScreen{})
	return s.BotInbox(), nil
}

// CheckBotNotices looks for notifications now, so that a page that waits for
// the permission sees it at once.
func (s *Service) CheckBotNotices() agentproto.BotInbox {
	s.bots.inbox.notices.Poll()
	return s.BotInbox()
}

// inboxNames is a list of names without blanks and repeats.
func inboxNames(list []string) []string {
	var out []string
	for _, name := range list {
		name = agentproto.TruncateRunes(strings.TrimSpace(name), 120)
		if name != "" && len(out) < 200 && !slices.ContainsFunc(out, func(have string) bool { return strings.EqualFold(have, name) }) {
			out = append(out, name)
		}
	}
	return out
}

// takeNotices passes on what an app of this Mac just showed.
func (s *Service) takeNotices(b macnotices.Batch) {
	s.bots.mu.Lock()
	set := s.bots.meta.Inbox
	s.bots.mu.Unlock()
	b = macnotices.Filter{MutedApps: set.MutedApps, MutedChats: set.MutedChats, IgnoreFrom: set.IgnoreFrom, OnlyFrom: set.OnlyFrom}.Keep(b)
	if len(b.Items) == 0 {
		return
	}
	subject, text, thread := b.Words()
	s.receive(agentproto.Inbound{Source: agentproto.InboundNotice, From: b.App, Subject: subject, Text: text, Thread: thread})
}

// receive hands a message to the primary bot, on whichever computer it lives.
func (s *Service) receive(in agentproto.Inbound) {
	m := s.bots
	m.mu.Lock()
	in.JustTell = m.meta.Inbox.JustTell
	closed := m.closed
	if !closed {
		m.wg.Add(1)
	}
	m.mu.Unlock()
	if closed {
		return
	}
	go func() {
		defer m.wg.Done()
		home, ok := s.primaryHome()
		if !ok {
			return // no bot looks after them
		}
		if home == "" {
			s.takeInbound(in)
		} else if err := s.sendPeerNote(home, agentproto.PeerNoteInbound, in); err != nil {
			s.diagEvent("agent", "bots.inbound_failed", map[string]any{"error": err.Error()})
		}
	}()
}

// primaryHome is the computer of the user's primary bot, "" for this one. It
// remembers another one it found for a while, and past that when it is off.
func (s *Service) primaryHome() (device string, ok bool) {
	if _, here := s.primaryBot(); here {
		return "", true
	}
	m := s.bots
	m.mu.Lock()
	home, fresh := m.meta.PrimaryHome, s.currentTime().Sub(m.inbox.homeAt) < primaryHomeFor
	devices, has := m.devices, m.computers.HasPrimary
	m.mu.Unlock()
	if fresh || devices == nil || has == nil {
		return home, home != ""
	}
	ctx, cancel := context.WithTimeout(m.ctx, primaryHomeTimeout)
	defer cancel()
	for _, d := range devices() {
		if d.Self || !d.Online {
			continue
		}
		if yes, err := has(ctx, d.HostID); err == nil && yes {
			home = d.HostID
			break
		} else if err == nil && home == d.HostID {
			home = "" // it was there
		}
	}
	m.mu.Lock()
	m.inbox.homeAt = s.currentTime()
	if m.meta.PrimaryHome != home {
		m.meta.PrimaryHome = home
		s.saveBotsNoteLocked("primary_home")
	}
	m.mu.Unlock()
	return home, home != ""
}

// applyInbound takes a message from another computer of the user.
func (s *Service) applyInbound(_ context.Context, _ string, in agentproto.Inbound) error {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errBotsClosing
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		s.takeInbound(in)
	}()
	return nil
}

// takeInbound decides what becomes of a message, and does it.
func (s *Service) takeInbound(in agentproto.Inbound) {
	b, ok := s.primaryBot()
	if !ok || strings.TrimSpace(in.Text+in.Subject) == "" {
		return
	}
	in.Text = redactCardDetails(in.Text)
	box := &s.bots.inbox
	box.sortMu.Lock()
	defer box.sortMu.Unlock()
	if s.bots.ctx.Err() != nil {
		return
	}
	now := s.currentTime()
	box.times = append(slices.DeleteFunc(box.times, func(at time.Time) bool { return now.Sub(at) >= time.Hour }), now)
	key := botinbox.Key(in)
	jobs := s.inboundJobs(b, in)
	known := s.routeOf(b, key)
	if known.SessionID != "" && !slices.ContainsFunc(jobs, func(j botinbox.Job) bool { return j.ID == known.SessionID }) {
		jobs = append([]botinbox.Job{{ID: known.SessionID, Title: known.Title}}, jobs...)
	}
	var d botinbox.Decision
	if len(box.times) > maxInboundPerHour {
		d = botinbox.Fallback(in)
		d.Reason = "too many messages this hour"
	} else {
		d = s.sortInbound(b, in, jobs)
	}
	// A sender stays in its job: triage picks one only for a sender that has
	// none yet.
	if known.SessionID != "" && (d.Action == botinbox.Work || d.Action == botinbox.Continue) {
		d.Action, d.JobID = botinbox.Continue, known.SessionID
	}
	if d.Summary == "" {
		d.Summary = botinbox.Gist(in)
	}
	working := false
	if d.Action == botinbox.Work || d.Action == botinbox.Continue {
		if working = s.workOnInbound(b, in, key, d); !working {
			d.Action = botinbox.Tell
		}
	}
	if d.Action == botinbox.Tell || working && d.Interrupt {
		s.tellInbound(b, in, d, working)
	} else if d.Action == botinbox.Ignore && in.Source == agentproto.InboundMail {
		s.addBotLog(kongdb.BotLogRow{BotID: b.ID, Kind: agentproto.BotTodayWork, Status: agentproto.BotReportQuiet, Title: s.inboundSender(b, in), Text: gist(d.Summary, d.Reason)})
	}
	s.diagEvent("agent", "bots.inbound", map[string]any{"bot_id": b.ID, "source": in.Source, "action": d.Action, "interrupt": d.Interrupt})
}

// sortInbound asks the bot's engine what to do with a message.
func (s *Service) sortInbound(b agentproto.Bot, in agentproto.Inbound, jobs []botinbox.Job) botinbox.Decision {
	chat, _, ok := s.store.FindSession(b.ChatSessionID)
	if !ok {
		return botinbox.Fallback(in)
	}
	about, _ := s.botFileText(b.ID, agentproto.BotFileUser)
	out, err := s.askSmall(chat, botinbox.Prompt(in, jobs, about, s.memoriesAbout(b.ID, botinbox.Query(in))))
	d, ok := botinbox.Parse(out, in, jobs)
	if err != nil || !ok {
		s.diagEvent("agent", "bots.inbound_sort_failed", map[string]any{"bot_id": b.ID, "error": errorText(err)})
		return botinbox.Fallback(in)
	}
	return d
}

// memoriesAbout is what a bot remembers that goes with a text.
func (s *Service) memoriesAbout(botID, text string) []string {
	ms, err := s.botMemories(botID)
	if err != nil {
		return nil
	}
	var out []string
	for _, m := range botmemory.Recall(text, ms) {
		out = append(out, m.Content)
	}
	return out
}

// routeOf is the job of a conversation that is still there.
func (s *Service) routeOf(b agentproto.Bot, key string) botRoute {
	s.bots.mu.Lock()
	i := slices.IndexFunc(s.bots.meta.Routes, func(r botRoute) bool { return r.Key == key })
	var r botRoute
	if i >= 0 {
		r = s.bots.meta.Routes[i]
	}
	s.bots.mu.Unlock()
	if !s.isWorkOf(b.ID, r.SessionID) {
		return botRoute{}
	}
	return r
}

// inboundJobs are the earlier jobs a message may go on in, the newest first:
// for a notification those of the same app, else all that messages opened.
func (s *Service) inboundJobs(b agentproto.Bot, in agentproto.Inbound) []botinbox.Job {
	s.bots.mu.Lock()
	routes := slices.Clone(s.bots.meta.Routes)
	s.bots.mu.Unlock()
	app := botinbox.AppOf(in)
	var out []botinbox.Job
	for i := len(routes) - 1; i >= 0 && len(out) < maxAppJobs; i-- {
		r := routes[i]
		sameApp := r.Key == app || strings.HasPrefix(r.Key, app+":")
		if in.Source == agentproto.InboundNotice && !sameApp || slices.ContainsFunc(out, func(j botinbox.Job) bool { return j.ID == r.SessionID }) {
			continue
		}
		if s.isWorkOf(b.ID, r.SessionID) {
			out = append(out, botinbox.Job{ID: r.SessionID, Title: r.Title})
		}
	}
	return out
}

// workOnInbound has a job of the bot take up a message.
func (s *Service) workOnInbound(b agentproto.Bot, in agentproto.Inbound, key string, d botinbox.Decision) bool {
	task, title := botinbox.Task(in, b.Name), firstNonEmptyString(d.Title, botinbox.Gist(in))
	id := d.JobID
	var err error
	if d.Action == botinbox.Continue {
		var args json.RawMessage
		if args, err = json.Marshal(map[string]any{"session_id": id, "action": "message", "prompt": task}); err == nil {
			_, err = s.HandleSessionSendMCP(s.bots.ctx, b.ChatSessionID, args)
		}
	} else {
		var started startedSession
		started, err = s.executeSessionStart(s.bots.ctx, b.ChatSessionID, sessionStartMCPInput{Title: title, Prompt: task, WakeWhenDone: true})
		id = started.ID
	}
	if err != nil {
		s.diagEvent("agent", "bots.inbound_work_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
		return false
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if job := m.meta.Jobs[id]; job != nil {
		job.Quote = "" // it is for no message of the user
	}
	routes := slices.DeleteFunc(m.meta.Routes, func(r botRoute) bool { return r.Key == key })
	routes = append(routes, botRoute{Key: key, SessionID: id, Title: title})
	m.meta.Routes = routes[max(0, len(routes)-maxBotRoutes):]
	s.saveBotsNoteLocked("inbound")
	return true
}

// tellInbound texts the user about a message. Only one they would want to know
// about right now also shows a notice.
func (s *Service) tellInbound(b agentproto.Bot, in agentproto.Inbound, d botinbox.Decision, working bool) {
	text := "**" + s.inboundSender(b, in) + ":** " + d.Summary
	if working {
		text += "\n\n" + locales.In(b.Language).BotsInboundOnIt()
	}
	s.queueBotPost(b, botPost{BotID: b.ID, Title: s.inboundSender(b, in), Status: botPostInbound, Text: text, Silent: !d.Interrupt})
}

// inboundSender names who a message is from.
func (s *Service) inboundSender(b agentproto.Bot, in agentproto.Inbound) string {
	if in.Source != agentproto.InboundMail {
		return in.From
	}
	return locales.In(b.Language).BotsInboundMail(in.From)
}
