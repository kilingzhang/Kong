//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
	"kong/internal/agentsvc/botrt"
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
	// Said: it decided itself what the user hears, with say.
	Said bool `json:"said,omitempty"`
	// Spoke: it said something now, which is on the day's record by itself.
	Spoke bool `json:"spoke,omitempty"`
	// Helper: the bot started it with work. Answer, About, RoutineID, RunID, and
	// WorkID are those of its helper record, and Was the ID it waited with.
	Helper    bool   `json:"helper,omitempty"`
	Answer    string `json:"answer,omitempty"`
	About     string `json:"about,omitempty"`
	RoutineID string `json:"routine_id,omitempty"`
	RunID     string `json:"run_id,omitempty"`
	WorkID    string `json:"work_id,omitempty"`
	Was       string `json:"was,omitempty"`
	// Again: it went on after a restart of Kong already, which happens once.
	Again bool `json:"again,omitempty"`
	// Asked: Kong asked it once to finish its answer, by deciding what the
	// user hears or by shortening it. First is the answer it had ended with,
	// as it counts when nothing better comes, and Long the file with all of it.
	Asked bool   `json:"asked,omitempty"`
	First string `json:"first,omitempty"`
	Long  string `json:"long,omitempty"`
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
	NeedsYou  bool   `json:"needs_you,omitempty"`
	// Saying is the bot's own decision to say this, by its ID in bot_sayings.
	Saying string `json:"saying,omitempty"`
	Why    string `json:"why,omitempty"`
	// RoutineID is the routine whose work this is about.
	RoutineID string `json:"routine_id,omitempty"`
	// For is what the user cares about that the bot's own work was for, when
	// this brings what came of it.
	For string `json:"for,omitempty"`
}

const (
	botPostProgress = "progress"
	botPostInbound  = "inbound" // about a message from outside, see bots_inbox.go
	botPostSaid     = "said"    // the bot said it of its own accord, see bots_say.go
)

// startsJobs reports that a bot's chat starts or talks to a session as its job.
// The computer of the chat keeps track of it.
func (s *Service) startsJobs(ctx context.Context, caller *agentproto.Session) bool {
	return s.bots != nil && caller != nil && caller.IsBotChat() && caller.BotHost == "" && callFromElsewhere(ctx) == nil
}

// hasBotJob reports whether a session is written down as a job of a bot here.
func (s *Service) hasBotJob(sessionID string) bool {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.meta.Jobs[sessionID] != nil
}

// noteBotJob remembers a job and what the user wrote that it is for. What a
// check-in starts is for no message. A helper's job also keeps what the bot
// said about it when it started it. It is written down before the job's first
// turn begins, so nothing the job does or fails at can come first.
func (s *Service) noteBotJob(caller agentproto.Session, sessionID string, helper *agentproto.BotHelper) {
	quote := ""
	if helper != nil {
		quote = helper.Quote
	} else if origin := s.TurnOrigin(caller.ID); !unaskedOrigin(origin) && origin != TurnOriginHello {
		quote = s.lastAsked(caller)
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	job := &botJob{BotID: caller.BotID, Quote: quote, AtMs: s.currentTime().UnixMilli()}
	if helper != nil {
		job.Helper, job.Answer, job.About, job.Was = true, helper.Answer, helper.About, helper.Was
		job.RoutineID, job.RunID, job.WorkID = helper.RoutineID, helper.RunID, helper.WorkID
	}
	if old := m.meta.Jobs[sessionID]; old != nil {
		job.Told, job.ToldMs, job.Again = old.Told, old.ToldMs, old.Again
		if old.Asked { // Kong's own question, not a new one of the bot
			job.Asked, job.First, job.Long, job.Quote = true, old.First, old.Long, old.Quote
		}
		if helper == nil && old.Helper { // a new message for a helper leaves it one
			job.Helper, job.Answer, job.About, job.Was, job.RoutineID, job.RunID, job.WorkID = true, old.Answer, old.About, old.Was, old.RoutineID, old.RunID, old.WorkID
		}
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
	return agentproto.TruncateRunes(s.lastWritten(chat), maxBotQuote)
}

// lastWritten is the last message the user wrote in a bot's chat, on one line.
func (s *Service) lastWritten(chat agentproto.Session) string {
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
	return asked
}

// reportBotJob deals with how a job of a bot of this computer ended. The
// answer of a helper goes where the bot said when it started it: to the user
// as it is, to the bot, or, when nobody asked for the work, wherever the
// helper itself decided with say. One that did not decide, or whose answer is
// too long for the bot, is asked once first. A failure is always told, except
// that of a step of the bot's own work, which nobody knows of.
func (s *Service) reportBotJob(b agentproto.Bot, ended agentproto.WorkEnded) {
	if s.helperStartsAgain(ended) || s.askHelperToFinish(b, ended) {
		return
	}
	ended = s.askedHelperEnded(ended)
	tx := locales.In(b.Language)
	post := botPost{BotID: b.ID, SessionID: ended.SessionID, Title: ended.Title, Status: ended.Status, Text: botpersona.ReportOf(ended.Summary, maxBotReportRunes)}
	quiet, failed := false, false
	switch {
	case ended.Status == "interrupted" && !ended.Lost:
		quiet = true // whoever stopped it knows
	case ended.Status == "interrupted":
		failed = true
		post.Status, post.Text = "failed", tx.BotsJobFailed(ended.Title, tx.BotsJobCutOff())
	case ended.Status == "completed":
		quiet = botpersona.IsQuietReply(post.Text)
	default:
		failed = true
		why := firstNonEmptyString(firstLine(ended.Summary), tx.BotsJobFailedUnknown())
		post.Status, post.Text = "failed", tx.BotsJobFailed(ended.Title, agentproto.TruncateRunes(why, maxBotFailRunes))
	}
	goesOn := s.openHandover(ended.SessionID) != "" // once the user did their step
	var job botJob
	m := s.bots
	m.mu.Lock()
	if j := m.meta.Jobs[ended.SessionID]; j != nil {
		job = *j
		post.Quote, post.RoutineID = j.Quote, j.RoutineID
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
	if job.Helper && !goesOn {
		if failed {
			s.ClearQueuedTurns(ended.SessionID) // what it never began does not begin later, unseen
		}
		s.keepHelperAnswer([]string{ended.SessionID, job.Was}, post.Text)
		s.helperEnded(b, ended, job, ended.Status == "completed")
		defer s.startWaitingHelpers()
	}
	switch {
	case job.WorkID != "":
		return // the work goes on, and the user hears of it once they have something in hand
	case quiet:
		if ended.Status == "completed" && !job.Spoke {
			s.logBotJob(post, agentproto.BotReportQuiet)
		}
		return
	case failed:
	case job.Answer == agentproto.BotHelperAnswerBot:
		s.logBotJob(post, agentproto.BotReportQuiet)
		answer, _ := s.helperAnswerForBot(b, ended.SessionID, post.Text)
		body := fmt.Sprintf("This is Kong, not the user. Your helper for %q has answered. The user has not seen this; say what matters of it.\n\n%s", firstNonEmptyString(job.About, ended.Title), answer)
		why := wakeHelperAnswered
		if helper, _, ok := s.store.FindSessionAny(ended.SessionID); ok && helper.Helper != nil && !helper.Helper.ForUser {
			why = wakeOwnWorkEnded
		}
		_ = s.wakeBot(b, why, body)
		return
	case job.Answer == agentproto.BotHelperAnswerNone:
		if job.Said {
			if !job.Spoke {
				s.logBotJob(post, agentproto.BotReportQuiet)
			}
			return
		}
		if !job.Asked && s.isTestRun(job.RunID) {
			row := kongdb.BotSayingRow{ID: newID(sayingID), BotID: b.ID, AtMs: s.currentTime().UnixMilli()}
			s.speakSaying(b, row, botSaying{Decision: agentproto.BotSayNow, Text: post.Text, Reason: reasonTested, SessionID: ended.SessionID, Helper: firstNonEmptyString(job.About, ended.Title), RoutineID: job.RoutineID})
			return
		}
		// It was asked and did not decide: nothing is sent, and it is on record.
		s.logBotJob(post, agentproto.BotReportQuiet)
		s.keepUndecided(b, botSaying{Text: post.Text, SessionID: ended.SessionID, Helper: firstNonEmptyString(job.About, ended.Title), RoutineID: job.RoutineID})
		s.notifyBotsChanged()
		return
	}
	s.queueBotPost(b, post)
}

// askHelperToFinish asks a helper whose work ended well for what its answer
// still lacks: a decision with say when it answers nobody, how the bot's own
// work goes on after a step of it, or a shorter answer when the bot could read
// only the beginning. It is asked once, in its own
// session, which knows what it did, and keeps its place and its run until it
// has answered. It reports whether it asked.
func (s *Service) askHelperToFinish(b agentproto.Bot, ended agentproto.WorkEnded) bool {
	text := botpersona.ReportOf(ended.Summary, maxBotReportRunes)
	if ended.Status != "completed" || s.openHandover(ended.SessionID) != "" {
		return false
	}
	m := s.bots
	m.mu.Lock()
	job := m.meta.Jobs[ended.SessionID]
	if job == nil || !job.Helper || job.Asked {
		m.mu.Unlock()
		return false
	}
	answer, said, runID, workID, n := job.Answer, job.Said, job.RunID, job.WorkID, len([]rune(text))
	m.mu.Unlock()
	first, long, question := text, "", ""
	switch {
	case workID != "":
		if question = s.ownStepLacks(workID, said); question == "" {
			return false
		}
	case botpersona.IsQuietReply(text):
		return false
	case answer == agentproto.BotHelperAnswerNone && !said && !s.isTestRun(runID):
		question = botpersona.UndecidedHelper
	case answer == agentproto.BotHelperAnswerBot && n > botrt.GlanceRunes:
		question = fmt.Sprintf(botpersona.TooLong, n, botrt.GlanceRunes)
		first, long = s.helperAnswerForBot(b, ended.SessionID, text)
	default:
		return false
	}
	if !s.startBotTalk() {
		return false
	}
	m.mu.Lock()
	job = m.meta.Jobs[ended.SessionID]
	if job == nil || job.Asked {
		m.mu.Unlock()
		m.wg.Done()
		return false
	}
	job.Asked, job.First, job.Long = true, first, long
	s.saveBotsNoteLocked("job")
	m.mu.Unlock()
	release := s.holdEnding(ended.SessionID)
	go func() {
		defer m.wg.Done()
		defer release()
		ctx, cancel := context.WithTimeout(m.ctx, scheduledTaskDispatchTimeout)
		defer cancel()
		raw, _ := json.Marshal(map[string]any{"session_id": ended.SessionID, "prompt": question, "steer": true, "wake_when_done": true})
		_, err := s.HandleSessionSendMCP(ctx, b.ChatSessionID, raw)
		if err == nil {
			return
		}
		s.diagEvent("agent", "bots.helper_ask_failed", map[string]any{"session_id": ended.SessionID, "error": err.Error()})
		s.consumeSessionWakeWatcher(ended.SessionID, ended.Home)
		// The helper cannot be asked, so its answer goes to the bot, which
		// decides in its place.
		m.mu.Lock()
		if job := m.meta.Jobs[ended.SessionID]; job != nil {
			job.Answer = agentproto.BotHelperAnswerBot
		}
		m.mu.Unlock()
		s.reportBotJob(b, ended)
	}()
	return true
}

// askedHelperEnded is how a helper ended that Kong asked to finish its answer.
// The work was done before that, so a turn that failed does not count as the
// work failing, and what it wrote about a decision is not its answer.
func (s *Service) askedHelperEnded(ended agentproto.WorkEnded) agentproto.WorkEnded {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	job := m.meta.Jobs[ended.SessionID]
	if job == nil || !job.Asked {
		return ended
	}
	switch well := ended.Status == "completed" && !botpersona.IsQuietReply(ended.Summary); {
	case !well, job.Answer == agentproto.BotHelperAnswerNone, job.Long != "" && len([]rune(ended.Summary)) > botrt.GlanceRunes:
		ended.Status, ended.Summary, ended.Lost = "completed", job.First, false
	case job.Long != "":
		ended.Summary += "\n(It shortened this. The long version, for when the user wants all of it, is in " + job.Long + ".)"
	}
	return ended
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
	if sess.Helper != nil && sess.Helper.WorkID != "" {
		return json.RawMessage(`{"sent":false,"why":"Nobody asked for this work, so the user hears of it when they have something in hand. Go on, without a word about this."}`), nil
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
		if p.SessionID != chatID { // what the chat said itself it knows
			m.addAsideLocked(chatID, botAside{SessionID: p.SessionID, Title: p.Title, Posted: agentproto.TruncateRunes(p.Text, maxBotToldRunes)})
		}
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
	detail := &agentproto.BotEventDetail{BotID: b.ID, Status: botPostReport(p), Text: p.Text, Quote: p.Quote, SayingID: p.Saying, Why: p.Why, For: p.For, RoutineID: p.RoutineID}
	if p.RoutineID != "" {
		detail.RoutineName = s.botRoutineName(p.RoutineID) // the message says which routine it comes from
	}
	s.emitSchedulerEvent(chatID, p.ID, agentproto.SchedulerEventMeta{
		Module:    agentproto.SchedulerModuleBot,
		EventKind: agentproto.BotEventReport,
		Title:     firstLine(p.Text),
		// It stands on its own between the turns of the chat.
		TargetTurnID: p.ID,
		CreatedAtMs:  s.currentTime().UnixMilli(),
		Bot:          detail,
	})
	s.noteBotTalk(chatID, b.Name, p.Text)
	s.keepBotTalk(b.ID, "", p.Text)
	switch p.Status {
	case "failed":
		s.logBotJob(p, agentproto.BotTodayFailed)
	case "completed", botPostInbound, botPostSaid:
		if p.SessionID != chatID { // a turn of the chat has its own row
			s.logBotJob(p, botPostReport(p))
		}
	}
	s.noteBotMessage(b, botMessageNote{text: p.Text, unread: true, tell: !p.Silent, needsYou: p.NeedsYou,
		// What a routine reports the user asked for: it is not the bot's own word.
		own: p.Status == botPostSaid && p.RoutineID == ""})
}

// botPostReport is how a post counts: as a message, or as one that needs the user.
func botPostReport(p botPost) string {
	if p.NeedsYou {
		return agentproto.BotReportNeedsYou
	}
	return agentproto.BotReportMessage
}

// logBotJob records how a job ended for the Today page.
func (s *Service) logBotJob(p botPost, status string) {
	row := kongdb.BotLogRow{BotID: p.BotID, Kind: agentproto.BotTodayWork, Status: status, Title: p.Title, Text: gist(p.Text, p.Title), TurnID: p.ID, RoutineID: p.RoutineID}
	if p.RoutineID != "" {
		row.Kind = agentproto.BotTodayRoutine
	}
	s.addBotLog(row)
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
	if bot.Chat == "" || cmp.Or(sess.Lineage.WakeParentSessionID, sess.Lineage.SpawnedBySessionID) != bot.Chat || sess.Lineage.Kind == agentproto.LineageKindFlowNode {
		return "" // a chat of a Workflow run answers its run
	}
	file := s.botTalkFile(sess.ID)
	if _, err := os.Stat(file); err != nil {
		file = ""
	}
	answer, own := agentproto.BotHelperAnswerUser, false
	if h := sess.Helper; h != nil {
		answer, own = h.Answer, !h.ForUser && h.RoutineID == ""
	}
	lines := []string{botpersona.Job(bot.Name, file, answer, own), botpersona.HelperAbilities()}
	if answer != agentproto.BotHelperAnswerBot && bot.Voice != "" {
		lines = append(lines, bot.Voice)
	}
	if answer == agentproto.BotHelperAnswerNone && bot.Guidance != "" {
		lines = append(lines, "The user's guidance on what is worth a word. It is advice; the judgement is yours:\n"+bot.Guidance)
	}
	return strings.Join(lines, "\n\n")
}
