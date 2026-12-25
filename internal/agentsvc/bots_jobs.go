//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
	"kong/internal/kongdb"
	"kong/locales"
)

// A job is work a bot gave to a session of its own from its chat. As in Alma
// (personal/turns.go), it is told where the conversation it came from can be
// read, it can text the user a milestone or two, and its last message goes to
// the user as it is, without a turn of the bot. What it has to say waits while
// the bot is in a turn, and the bot reads about it in its next one.

const (
	maxBotReportRunes = 200_000 // the whole message, short of a runaway one
	maxBotFailRunes   = 300
	maxBotToldRunes   = 1500 // what the bot itself reads of a report

	// maxBotMilestones is how often one job may text, botMilestoneGap apart.
	maxBotMilestones     = 3
	botMilestoneGap      = 3 * time.Minute
	maxBotMilestoneRunes = 200

	// The conversation a job can read, in messages and in bytes.
	maxBotTalkFileRows  = 400
	maxBotTalkFileBytes = 1 << 20
	botTalkFilesDir     = "bot-talks"

	// maxBotJobs is how many jobs keep what they were asked for.
	maxBotJobs = 200
)

// workLost is how work ends that a restart of Kong cut off for good.
const workLost = "lost"

// botJob is what a bot's chat knows of a job until it reports.
type botJob struct {
	BotID  string `json:"bot_id"`
	Quote  string `json:"quote,omitempty"` // what the user wrote that it is for
	AtMs   int64  `json:"at_ms"`
	Told   int    `json:"told,omitempty"` // milestones so far
	ToldMs int64  `json:"told_ms,omitempty"`
}

// botPost is a message for the chat that no turn of the bot wrote.
type botPost struct {
	ID        string `json:"id"`
	BotID     string `json:"bot_id"`
	SessionID string `json:"session_id"`
	Title     string `json:"title,omitempty"`
	Status    string `json:"status"` // botPostProgress | botPostInbound | completed | failed
	Text      string `json:"text"`
	Quote     string `json:"quote,omitempty"`
	Silent    bool   `json:"silent,omitempty"` // it waits in the chat without a notice
}

const (
	botPostProgress = "progress"
	botPostInbound  = "inbound" // about a message from outside, see bots_inbox.go
)

// startsJobs reports that a bot's chat starts or talks to a session as its job.
// The computer of the chat keeps track of it.
func (s *Service) startsJobs(ctx context.Context, caller *agentproto.Session) bool {
	return s.bots != nil && caller != nil && caller.IsBotChat() && caller.BotHost == "" && callFromElsewhere(ctx) == nil
}

// noteBotJob remembers what the user wrote that a job is for. What a routine
// or a check-in starts is for no message.
func (s *Service) noteBotJob(caller agentproto.Session, sessionID string) {
	quote := ""
	if origin := s.TurnOrigin(caller.ID); origin != TurnOriginRoutine && origin != TurnOriginCheckIn && origin != TurnOriginHello {
		quote = s.lastAsked(caller)
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	job := &botJob{BotID: caller.BotID, Quote: quote, AtMs: s.currentTime().UnixMilli()}
	if old := m.meta.Jobs[sessionID]; old != nil {
		job.Told, job.ToldMs = old.Told, old.ToldMs
	}
	if m.meta.Jobs == nil {
		m.meta.Jobs = map[string]*botJob{}
	}
	m.meta.Jobs[sessionID] = job
	for len(m.meta.Jobs) > maxBotJobs {
		oldest := ""
		for id, j := range m.meta.Jobs {
			if oldest == "" || j.AtMs < m.meta.Jobs[oldest].AtMs {
				oldest = id
			}
		}
		delete(m.meta.Jobs, oldest)
	}
	s.saveBotsNoteLocked("job")
}

// lastAsked is what the user wrote last that the bot itself deals with, cut
// for a quote.
func (s *Service) lastAsked(chat agentproto.Session) string {
	s.bots.mu.Lock()
	asked := ""
	if t := s.bots.talks[chat.ID]; t != nil {
		asked = t.asked
	}
	s.bots.mu.Unlock()
	if asked == "" && s.db != nil { // from before a restart
		now := s.currentTime().UnixMilli()
		rows, _ := s.db.ListBotTalk(chat.BotID, now-botTalkKept.Milliseconds(), now+1, maxBotTalkLines)
		for _, r := range rows {
			if r.Who == kongdb.BotTalkUser {
				asked = r.Text
			}
		}
	}
	return agentproto.TruncateRunes(asked, maxBotQuote)
}

// reportBotJob posts how a job of a bot of this computer ended.
func (s *Service) reportBotJob(b agentproto.Bot, ended agentproto.WorkEnded) {
	tx := locales.In(b.Language)
	post := botPost{BotID: b.ID, SessionID: ended.SessionID, Title: ended.Title, Status: ended.Status, Text: botpersona.ReportOf(ended.Summary, maxBotReportRunes)}
	quiet := false
	switch {
	case ended.Status == "interrupted" && !ended.Lost:
		quiet = true // whoever stopped it knows
	case ended.Status == "interrupted":
		post.Status, post.Text = "failed", tx.BotsJobFailed(ended.Title, tx.BotsJobCutOff())
	case ended.Status == "completed":
		quiet = botpersona.IsQuietReply(post.Text)
	default:
		why := firstNonEmptyString(firstLine(ended.Summary), tx.BotsJobFailedUnknown())
		post.Status, post.Text = "failed", tx.BotsJobFailed(ended.Title, agentproto.TruncateRunes(why, maxBotFailRunes))
	}
	goesOn := s.openHandover(ended.SessionID) != "" // once the user did their step
	m := s.bots
	m.mu.Lock()
	if job := m.meta.Jobs[ended.SessionID]; job != nil {
		post.Quote = job.Quote
		if !goesOn {
			delete(m.meta.Jobs, ended.SessionID)
		}
	}
	// What it said on the way is old news now.
	if waiting := m.meta.Posts[b.ChatSessionID]; len(waiting) > 0 {
		m.meta.Posts[b.ChatSessionID] = slices.DeleteFunc(waiting, func(p botPost) bool {
			return p.SessionID == ended.SessionID && p.Status == botPostProgress
		})
	}
	s.saveBotsNoteLocked("job")
	m.mu.Unlock()
	if quiet {
		if ended.Status == "completed" {
			s.logBotJob(post, agentproto.BotReportQuiet)
		}
		return
	}
	s.queueBotPost(b, post)
}

// HandleBotProgress runs a bot_progress tool call: a job texts the user.
func (s *Service) HandleBotProgress(sessionID string, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "text", Reason: err.Error()}
	}
	line := agentproto.TruncateRunes(strings.Join(strings.Fields(in.Text), " "), maxBotMilestoneRunes)
	if line == "" {
		return nil, &agentproto.BotInvalidError{Field: "text", Reason: "write one short line"}
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	home := sess.Lineage.WakeParentSessionID
	if !sess.IsBotWork() || home == "" {
		return nil, errors.New("only a session that a bot's chat waits for can text the user")
	}
	note := agentproto.WorkProgress{Home: home, SessionID: sess.ID, Title: sess.Title, Text: line}
	if device := sess.Lineage.SpawnedByDevice; device != "" {
		if err := s.sendPeerNote(device, agentproto.PeerNoteWorkProgress, note); err != nil {
			return nil, err
		}
	} else if !s.tellMilestone(note) {
		return json.RawMessage(`{"sent":false,"why":"They heard from this job often enough for now. Go on, and put it in your last message, without a word about this."}`), nil
	}
	return json.RawMessage(`{"sent":true}`), nil
}

func (s *Service) applyWorkProgress(_ context.Context, _ string, note agentproto.WorkProgress) error {
	s.tellMilestone(note)
	return nil
}

// tellMilestone texts the user what a job has reached, unless it texted often
// enough. It reports whether it did.
func (s *Service) tellMilestone(note agentproto.WorkProgress) bool {
	b, ok := s.botWithChat(note.Home)
	if !ok {
		return false
	}
	now := s.currentTime().UnixMilli()
	m := s.bots
	m.mu.Lock()
	job := m.meta.Jobs[note.SessionID]
	if job == nil || job.Told >= maxBotMilestones || job.ToldMs != 0 && now-job.ToldMs < botMilestoneGap.Milliseconds() {
		m.mu.Unlock()
		return false
	}
	job.Told, job.ToldMs = job.Told+1, now
	quote := job.Quote
	m.mu.Unlock()
	text := agentproto.TruncateRunes(note.Text, maxBotMilestoneRunes)
	s.queueBotPost(b, botPost{BotID: b.ID, SessionID: note.SessionID, Title: note.Title, Status: botPostProgress, Text: text, Quote: quote, Silent: true})
	return true
}

// botWithChat is the bot of this computer whose chat a session is.
func (s *Service) botWithChat(sessionID string) (agentproto.Bot, bool) {
	if s.bots == nil {
		return agentproto.Bot{}, false
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || !sess.IsBotChat() {
		return agentproto.Bot{}, false
	}
	return s.Bot(sess.BotID)
}

func (s *Service) queueBotPost(b agentproto.Bot, p botPost) {
	p.ID = newID("job")
	m := s.bots
	m.mu.Lock()
	if m.meta.Posts == nil {
		m.meta.Posts = map[string][]botPost{}
	}
	m.meta.Posts[b.ChatSessionID] = append(m.meta.Posts[b.ChatSessionID], p)
	s.saveBotsNoteLocked("post")
	m.mu.Unlock()
	s.sendBotPosts(b.ChatSessionID)
}

// sendBotPosts puts what jobs have to say in the chat, once the bot is in no
// turn there.
func (s *Service) sendBotPosts(chatID string) {
	if s.bots == nil {
		return
	}
	for !s.hasActiveOrStartingTurn(chatID) {
		m := s.bots
		m.mu.Lock()
		list := m.meta.Posts[chatID]
		if len(list) == 0 || m.closed {
			m.mu.Unlock()
			return
		}
		p := list[0]
		if m.meta.Posts[chatID] = slices.Clone(list[1:]); len(list) == 1 {
			delete(m.meta.Posts, chatID)
		}
		m.addAsideLocked(chatID, botAside{SessionID: p.SessionID, Title: p.Title, Posted: agentproto.TruncateRunes(p.Text, maxBotToldRunes)})
		s.saveBotsNoteLocked("post")
		m.mu.Unlock()
		s.showBotPost(chatID, p)
	}
}

func (s *Service) showBotPost(chatID string, p botPost) {
	b, ok := s.Bot(p.BotID)
	if !ok {
		return
	}
	s.emitSchedulerEvent(chatID, p.ID, agentproto.SchedulerEventMeta{
		Module:    agentproto.SchedulerModuleBot,
		EventKind: agentproto.BotEventReport,
		Title:     firstLine(p.Text),
		// It stands on its own between the turns of the chat.
		TargetTurnID: p.ID,
		CreatedAtMs:  s.currentTime().UnixMilli(),
		Bot:          &agentproto.BotEventDetail{BotID: b.ID, Status: agentproto.BotReportMessage, Text: p.Text, Quote: p.Quote},
	})
	s.noteBotTalk(chatID, b.Name, p.Text)
	s.keepBotTalk(b.ID, "", p.Text)
	switch p.Status {
	case "failed":
		s.logBotJob(p, agentproto.BotTodayFailed)
	case "completed", botPostInbound:
		s.logBotJob(p, agentproto.BotReportMessage)
	}
	s.noteBotMessage(b, botMessageNote{text: p.Text, unread: true, tell: !p.Silent})
}

// logBotJob records how a job ended for the Today page.
func (s *Service) logBotJob(p botPost, status string) {
	s.addBotLog(kongdb.BotLogRow{BotID: p.BotID, Kind: agentproto.BotTodayWork, Status: status, Title: p.Title, Text: gist(p.Text, p.Title), TurnID: p.ID})
}

// sendAllBotPosts sends what a restart left waiting.
func (s *Service) sendAllBotPosts() {
	s.bots.mu.Lock()
	chats := make([]string, 0, len(s.bots.meta.Posts))
	for id := range s.bots.meta.Posts {
		chats = append(chats, id)
	}
	s.bots.mu.Unlock()
	for _, id := range chats {
		s.sendBotPosts(id)
	}
}

// botTalkText is the conversation in a bot's chat as Markdown, oldest first.
func (s *Service) botTalkText(b agentproto.Bot) string {
	if s.db == nil {
		return ""
	}
	now := s.botNow()
	rows, err := s.db.ListBotTalk(b.ID, now.Add(-botTalkKept).UnixMilli(), now.UnixMilli()+1, maxBotTalkFileRows)
	if err != nil {
		s.lifeFailed(b.ID, "talk", err)
		return ""
	}
	var parts []string
	size := 0
	for _, r := range slices.Backward(rows) {
		who := b.Name
		if r.Who == kongdb.BotTalkUser {
			who = "The user"
		}
		part := "## " + who + ", " + time.UnixMilli(r.AtMs).In(now.Location()).Format("2006-01-02 15:04") + "\n\n" + r.Text
		if size += len(part) + 2; size > maxBotTalkFileBytes {
			break
		}
		parts = append(parts, part)
	}
	slices.Reverse(parts)
	return strings.Join(parts, "\n\n")
}

// talkForJob is the conversation a job that caller starts can read: this
// computer's own, or the one that came with a call from another.
func (s *Service) talkForJob(ctx context.Context, caller *agentproto.Session) string {
	if from := callFromElsewhere(ctx); from != nil {
		return from.Talk
	}
	if !s.startsJobs(ctx, caller) {
		return ""
	}
	b, ok := s.Bot(caller.BotID)
	if !ok {
		return ""
	}
	return s.botTalkText(b)
}

func (s *Service) botTalkFile(sessionID string) string {
	return filepath.Join(s.stateDir, botTalkFilesDir, schedulerEventsSessionKey(sessionID)+".md")
}

// saveTalkForJob writes the conversation down where the job runs, and removes
// what jobs of long ago had. A job without it still works.
func (s *Service) saveTalkForJob(sessionID, talk string) {
	if s.stateDir == "" || talk == "" {
		return
	}
	file := s.botTalkFile(sessionID)
	dir := filepath.Dir(file)
	err := os.MkdirAll(dir, 0o700)
	if err == nil {
		err = os.WriteFile(file, []byte(talk), 0o600)
	}
	if err != nil {
		s.diagEvent("agent", "bots.talk_file_failed", map[string]any{"session_id": sessionID, "error": err.Error()})
		return
	}
	old, _ := os.ReadDir(dir)
	for _, e := range old {
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > botTalkKept {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// botJobNote is what a session is told that a bot's chat waits for, "" for any
// other.
func (s *Service) botJobNote(sess agentproto.Session, bot agentproto.GuestBot) string {
	if bot.Chat == "" || cmp.Or(sess.Lineage.WakeParentSessionID, sess.Lineage.SpawnedBySessionID) != bot.Chat {
		return ""
	}
	file := s.botTalkFile(sess.ID)
	if _, err := os.Stat(file); err != nil {
		file = ""
	}
	return botpersona.Job(bot.Name, file)
}
