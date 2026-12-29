//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botrt"
	"kong/internal/kongdb"
)

// A bot talks in its chat and does nothing else there: the talker. Its
// conversation stays short. Kong ends it after 30 quiet minutes, or at 40,000
// tokens once a turn is over, and the next message begins a new one with a
// summary and the last messages. The user sees one unbroken chat
// (docs/specs/bot-runtime.md, section 4).

const (
	botSummaryLimit = 2 * time.Minute
	// maxSummaryTalkRows is how many messages of a conversation its summary is
	// written from, the newest.
	maxSummaryTalkRows = 240
	// botSummaryTokens is how much of them the clerk reads.
	botSummaryTokens = 6000
)

// botConv is the conversation a bot's chat is in, as Kong follows it.
type botConv struct {
	row   kongdb.BotConvRow
	state botConvState
	// lastMs is when its last turn began or ended.
	lastMs int64
}

// botConvState is what Kong keeps of a conversation besides its columns.
type botConvState struct {
	// Told is the parts of the bot block the conversation has.
	Told []string `json:"told,omitempty"`
	// Before is what was said before it began, as it was told at its start.
	// It never changes while the conversation goes on.
	Before []string `json:"before,omitempty"`
	// Started says a turn has begun in it, which is when it began.
	Started bool `json:"started,omitempty"`
	// Began says Before was worked out.
	Began bool `json:"began,omitempty"`
	// LastMs is when its last turn began or ended.
	LastMs int64 `json:"last_ms,omitempty"`
	// Why says what ended it: quiet, size, or start_over.
	Why string `json:"why,omitempty"`
}

// talkingSelection is the selection a turn of a bot's chat runs with: the
// chat's own, at the effort the bot talks with.
func (s *Service) talkingSelection(sess agentproto.Session, profile agentproto.ExecutionProfile) agentproto.ExecutionProfile {
	if !sess.IsBotChat() || sess.BotHost != "" {
		return profile
	}
	if b, ok := s.Bot(sess.BotID); ok {
		profile.Effort = b.TalkingEffort()
	}
	return profile
}

// workingSelection is the selection a turn leaves with its session. A bot's
// chat ran the turn with the effort for talking; what the chat remembers, and
// what its helpers start with, stays the effort for working.
func workingSelection(sess agentproto.Session, opts agentproto.TurnOptions, applied agentproto.ExecutionProfile) agentproto.ExecutionProfile {
	if !sess.IsBotChat() || sess.BotHost != "" {
		return applied
	}
	out := applied.Clone()
	out.Effort = sess.EffectiveUserSelection().Effort
	if effort := strings.TrimSpace(opts.ReasoningEffort); effort != "" {
		out.Effort = effort
	}
	return out
}

// TalkerSetup reports whether a session is a bot's chat, where the bot only
// talks, and the effort it talks with. Drivers start such a session without
// the agent's own tools.
func (s *Service) TalkerSetup(sessionID string) (effort string, ok bool) {
	if s == nil || s.bots == nil {
		return "", false
	}
	sess, _, found := s.store.FindSession(strings.TrimSpace(sessionID))
	if !found || !sess.IsBotChat() || sess.BotHost != "" {
		return "", false
	}
	b, found := s.Bot(sess.BotID)
	if !found {
		return "", false
	}
	return b.TalkingEffort(), true
}

// begun reports whether a turn has begun in the conversation.
func (c *botConv) begun() bool {
	return c.state.Started || c.row.Thread != "" || c.state.Told != nil
}

// botConvLocked is the open conversation of a chat, read from the database
// the first time and begun when there is none. Callers hold m.mu.
func (s *Service) botConvLocked(chatID string) *botConv {
	m := s.bots
	if conv := m.convs[chatID]; conv != nil {
		return conv
	}
	botID := ""
	for _, b := range m.bots {
		if b.ChatSessionID == chatID {
			botID = b.ID
		}
	}
	if botID == "" {
		return nil
	}
	conv := &botConv{row: kongdb.BotConvRow{BotID: botID, StartMs: s.currentTime().UnixMilli()}}
	if s.db != nil {
		if rows, err := s.db.ListBotConvs(botID, 1); err == nil && len(rows) > 0 && rows[0].EndMs == 0 {
			conv.row = rows[0]
			_ = json.Unmarshal([]byte(rows[0].ToldJSON), &conv.state)
			conv.lastMs = conv.state.LastMs
		}
	}
	if m.convs == nil {
		m.convs = map[string]*botConv{}
	}
	m.convs[chatID] = conv
	return conv
}

// saveBotConvLocked writes a conversation to the database. Callers hold m.mu.
func (s *Service) saveBotConvLocked(conv *botConv) {
	if s.db == nil || conv == nil {
		return
	}
	conv.state.LastMs = conv.lastMs
	raw, _ := json.Marshal(conv.state)
	conv.row.ToldJSON = string(raw)
	id, err := s.db.PutBotConv(conv.row)
	if err != nil {
		s.diagEvent("agent", "bots.conv_save_failed", map[string]any{"bot_id": conv.row.BotID, "error": err.Error()})
		return
	}
	conv.row.ID = id
}

// noteTalkerTurn records how large a bot's conversation is after a turn, and
// reports whether it is large enough to end.
func (s *Service) noteTalkerTurn(sess agentproto.Session, outcome TurnOutcome) (large bool) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	conv := s.botConvLocked(sess.ID)
	if conv == nil {
		return false
	}
	if outcome.ContextTokens > 0 {
		conv.row.Tokens = outcome.ContextTokens
	}
	if thread := sess.ActiveNativeThreadID(); thread != "" {
		conv.row.Thread = thread
	}
	conv.lastMs = s.currentTime().UnixMilli()
	s.saveBotConvLocked(conv)
	return conv.row.Tokens >= botrt.RenewAtTokens
}

// noteTalkerTurnBegan begins the conversation with its first turn, and keeps
// it from counting as quiet while a turn runs in it.
func (s *Service) noteTalkerTurnBegan(sess agentproto.Session) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	conv := s.botConvLocked(sess.ID)
	if conv == nil {
		return
	}
	now := s.currentTime().UnixMilli()
	conv.lastMs = now
	s.ownOlderThreadLocked(conv, sess)
	if conv.begun() {
		return
	}
	conv.state.Started, conv.row.StartMs = true, now
	if s.db != nil {
		// The message that begins it is part of it, and was kept just before.
		if rows, _ := s.db.ListBotTalk(conv.row.BotID, 0, now+1, 1); len(rows) == 1 && rows[0].Who == kongdb.BotTalkUser && now-rows[0].AtMs < botConvFirstMessage.Milliseconds() {
			conv.row.StartMs = rows[0].AtMs
		}
	}
	s.saveBotConvLocked(conv)
}

// botConvFirstMessage is how long before its first turn the message that
// begins a conversation may have been written.
const botConvFirstMessage = 5 * time.Second

// tendBotConvs ends every conversation that has rested long enough, or that
// is large and could not be ended when its turn settled. It returns how long
// until the next one is due.
func (s *Service) tendBotConvs() time.Duration {
	now := s.currentTime().UnixMilli()
	next := botEngineMaxSleep
	for _, b := range s.Bots() {
		s.ownOlderThread(b)
		m := s.bots
		m.mu.Lock()
		conv := s.botConvLocked(b.ChatSessionID)
		var begun, large bool
		var last int64
		if conv != nil {
			begun, large, last = conv.begun(), conv.row.Tokens >= botrt.RenewAtTokens, conv.lastMs
		}
		m.mu.Unlock()
		if !begun {
			continue
		}
		rest := time.Duration(now-last) * time.Millisecond
		switch {
		case large:
			s.renewBotConv(b, "size")
		case rest >= botrt.QuietFor:
			s.renewBotConv(b, "quiet")
		default:
			next = min(next, botrt.QuietFor-rest)
		}
	}
	return max(next, time.Second)
}

// ownOlderThread makes a conversation of the thread a bot's chat already ran
// in when Kong began to follow conversations: weeks of talk that no
// conversation of Kong's began. It has rested ever since Kong knows, so it
// ends as a quiet one does, and the next message begins a short one with what
// it came to. A chat with a conversation on record is past that.
func (s *Service) ownOlderThread(b agentproto.Bot) {
	sess, _, ok := s.store.FindSession(b.ChatSessionID)
	if !ok || sess.BotHost != "" {
		return
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if conv := s.botConvLocked(b.ChatSessionID); conv != nil {
		s.ownOlderThreadLocked(conv, sess)
	}
}

// ownOlderThreadLocked is ownOlderThread for callers that hold m.mu.
func (s *Service) ownOlderThreadLocked(conv *botConv, sess agentproto.Session) {
	thread := sess.ActiveNativeThreadID()
	if thread == "" || conv.begun() || s.db == nil {
		return
	}
	if rows, err := s.db.ListBotConvs(conv.row.BotID, 1); err != nil || len(rows) > 0 {
		return
	}
	conv.row.Thread, conv.row.StartMs = thread, sess.CreatedAt
	s.saveBotConvLocked(conv)
}

// renewBotConv ends the conversation of a bot's chat: its thread is set
// aside, so its turns stay in the chat and no model reads them again, and the
// clerk writes its summary in the background. A turn that runs is never cut
// off: it is tried again later.
func (s *Service) renewBotConv(b agentproto.Bot, why string) bool {
	chat := b.ChatSessionID
	if s.hasActiveOrStartingTurn(chat) {
		return false
	}
	if _, err := s.dropProviderThreads(chat, true); err != nil {
		s.diagEvent("agent", "bots.conv_renew_waits", map[string]any{"bot_id": b.ID, "why": why, "error": err.Error()})
		return false
	}
	closed, ok := s.closeBotConv(chat, why)
	if !ok {
		return false
	}
	s.diagEvent("agent", "bots.conv_renewed", map[string]any{"bot_id": b.ID, "why": why, "tokens": closed.Tokens, "conv": closed.ID})
	if sess, _, found := s.store.FindSession(chat); found && s.startBotTalk() {
		go func() {
			defer s.bots.wg.Done()
			s.summarizeBotConv(b, sess, closed)
		}()
	}
	return true
}

// closeBotConv closes the open conversation of a chat and forgets what it was
// told. It reports the closed row, or false when there was nothing to close.
func (s *Service) closeBotConv(chatID, why string) (kongdb.BotConvRow, bool) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	conv := s.botConvLocked(chatID)
	if conv == nil || !conv.begun() {
		return kongdb.BotConvRow{}, false
	}
	conv.row.EndMs = s.currentTime().UnixMilli()
	conv.state.Told, conv.state.Before, conv.state.Why = nil, nil, why
	s.saveBotConvLocked(conv)
	delete(m.convs, chatID)
	return conv.row, true
}

// botConvStartOver ends a conversation because the user started over. The
// next one begins like any other: with what the last came to and its last
// messages.
const botConvStartOver = "start_over"

// summarizeBotConv has the clerk write what a closed conversation was about,
// for the next one to begin with.
func (s *Service) summarizeBotConv(b agentproto.Bot, sess agentproto.Session, row kongdb.BotConvRow) {
	if s.db == nil || row.ID == 0 {
		return
	}
	lines := s.botTalkRows(b, row.StartMs, row.EndMs+1, maxSummaryTalkRows)
	if len(lines) < 2 {
		return
	}
	talk, _ := botrt.Cut(strings.Join(lines, "\n"), botSummaryTokens, true)
	answer, err := s.askBot(sess, botSummaryPrompt(b.Name, talk), botSmallTalkEffort, botSummaryLimit)
	answer = agentproto.TruncateRunes(strings.TrimSpace(answer), botrt.SummaryRunes)
	if err != nil || answer == "" {
		s.diagEvent("agent", "bots.conv_summary_failed", map[string]any{"bot_id": b.ID, "conv": row.ID, "error": fmt.Sprint(err)})
		return
	}
	row.Summary = answer
	if _, err := s.db.PutBotConv(row); err != nil {
		s.diagEvent("agent", "bots.conv_save_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
	}
}

// botSummaryPrompt asks for the summary of a conversation.
func botSummaryPrompt(name, talk string) string {
	return fmt.Sprintf(`Below is a conversation between %s and the person %s talks with. %s will go on talking with them later and will not have it any more. Write what %s must still know then, in at most %d characters, as plain text without headings, in the language they spoke:
- what they talked about, with the names, numbers, and decisions that matter;
- what is still open: what the person waits for, what %s promised or started, what was asked and not answered;
- the tone between them at the end.
Leave out greetings and anything that is settled and will not come up again. Write only the summary.

The conversation:
"""
%s
"""`, name, name, name, name, botrt.SummaryRunes, name, talk)
}

// botTalkRows is what was said in a bot's chat between two times, a line
// each with who said it, oldest first, at most limit of the newest.
func (s *Service) botTalkRows(b agentproto.Bot, fromMs, toMs int64, limit int) []string {
	if s.db == nil {
		return nil
	}
	rows, _ := s.db.ListBotTalk(b.ID, fromMs, toMs, limit)
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		who := b.Name
		if r.Who == kongdb.BotTalkUser {
			who = botTalkUser
		}
		out = append(out, who+": "+strings.Join(strings.Fields(r.Text), " "))
	}
	return out
}

const (
	botSummaryBefore = "What you two talked about before this conversation, in short:"
	botTalkBefore    = "The last messages before this conversation, word for word:"
)

// botConvBefore is what a conversation begins with of what was said before
// it: the summary of the one before, and its last messages word for word. It
// is worked out once, when the conversation begins, and stays as it is.
func (s *Service) botConvBefore(b agentproto.Bot, chatID string) []botrt.Part {
	m := s.bots
	m.mu.Lock()
	conv := s.botConvLocked(chatID)
	if conv == nil {
		m.mu.Unlock()
		return nil
	}
	if conv.state.Began {
		before := conv.state.Before
		m.mu.Unlock()
		return botBeforeParts(before)
	}
	start := conv.row.StartMs
	m.mu.Unlock()

	var before []string
	fromMs := int64(0)
	summary := ""
	if s.db != nil {
		if rows, err := s.db.ListBotConvs(b.ID, 3); err == nil {
			for _, r := range rows {
				if r.EndMs != 0 {
					summary = r.Summary
					break
				}
			}
		}
	}
	// Up to and with the moment it began: the last reply of the conversation
	// before may have been kept in that very moment.
	lines := s.botTalkRows(b, fromMs, start+1, botrt.LastMessages+1)
	// The message that begins this conversation is not from before it.
	if n := len(lines); n > 0 && s.db != nil {
		if rows, _ := s.db.ListBotTalk(b.ID, fromMs, start+1, 1); len(rows) == 1 && rows[0].Who == kongdb.BotTalkUser && start-rows[0].AtMs < botConvFirstMessage.Milliseconds() {
			lines = lines[:n-1]
		}
	}
	lines = lines[max(0, len(lines)-botrt.LastMessages):]
	for i, line := range lines {
		lines[i] = "- " + agentproto.TruncateRunes(line, 600)
	}
	before = []string{summary, strings.Join(lines, "\n")}

	m.mu.Lock()
	if conv := s.botConvLocked(chatID); conv != nil && !conv.state.Began {
		conv.state.Began, conv.state.Before = true, before
		s.saveBotConvLocked(conv)
	}
	m.mu.Unlock()
	return botBeforeParts(before)
}

func botBeforeParts(before []string) []botrt.Part {
	if len(before) != 2 {
		return nil
	}
	var parts []botrt.Part
	if before[0] != "" {
		parts = append(parts, botrt.Part{Title: botSummaryBefore, Body: before[0]})
	}
	if before[1] != "" {
		parts = append(parts, botrt.Part{Title: botTalkBefore, Body: before[1], KeepEnd: true})
	}
	return parts
}

// BotConversations lists the conversations of a bot's chat, newest first, for
// the app and for tests: when each began and ended, how large it was, and its
// summary.
func (s *Service) BotConversations(botID string, limit int) []kongdb.BotConvRow {
	if s == nil || s.db == nil {
		return nil
	}
	if limit <= 0 {
		limit = 20
	}
	rows, _ := s.db.ListBotConvs(botID, limit)
	return rows
}

// NewBotChat clears the bot chat's working context. The timeline stays.
func (s *Service) NewBotChat(ctx context.Context, botID string) error {
	b, ok := s.Bot(botID)
	if !ok {
		return agentproto.ErrBotNotFound
	}
	if _, err := s.ClearSessionContext(ctx, b.ChatSessionID); err != nil {
		return err
	}
	// The conversation ends here by the user's hand. The clerk says what it
	// came to, as for one that ended by itself.
	if closed, ok := s.closeBotConv(b.ChatSessionID, botConvStartOver); ok {
		if sess, _, found := s.store.FindSession(b.ChatSessionID); found && s.startBotTalk() {
			go func() {
				defer s.bots.wg.Done()
				s.summarizeBotConv(b, sess, closed)
			}()
		}
	}
	s.closeBotAsks(agentproto.BotCardClosed, func(a botAsk) bool { return a.WorkID == b.ChatSessionID })
	s.bots.mu.Lock()
	delete(s.bots.meta.LastTurns, b.ChatSessionID)
	s.saveBotsNoteLocked("last_turn")
	s.bots.mu.Unlock()
	s.EmitSchedulerEvent(b.ChatSessionID, agentproto.SchedulerEventMeta{
		Module:    agentproto.SchedulerModuleBot,
		EventKind: agentproto.BotEventNewChat,
		Title:     "New chat",
	})
	return nil
}
