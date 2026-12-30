//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
	"kong/internal/citation"
)

// A message that finds a bot at work is held back from the running turn, as in
// Alma (g249_personalbusy.go). It shows in the chat at once, and a quick question
// to the bot's model answers it and says what it is: talk ends there and the turn never sees it,
// anything for the work goes into the turn together with that answer. The next
// turn reads about the talk.

const (
	// How much of the work under way a quick answer reads.
	maxBotSteps     = 12
	maxBotStepRunes = 200
	// botHeldLimit is how long the bot's model has to answer a message that
	// begins a turn. One that waits beside a turn has twice that.
	botHeldLimit = 10 * time.Second
	// maxBotAsides is how much talk beside the work waits for the next turn.
	maxBotAsides = 20
	// maxBotQuote is how much of a message its answer quotes.
	maxBotQuote = 80
)

// botHeldGoOn goes to the bot with a message for its work.
const botHeldGoOn = "The user wrote this while you were at work, and it belongs to the work: do it as well, change course, or stop, whatever it asks. If you were in the middle of writing to them, what you had written has reached them: go on right where it broke off, and do not start over or write any of it again."

// botHeld is a message that is being sorted. It is kept, so that a restart
// does not lose it.
type botHeld struct {
	ItemID  string `json:"item_id"`
	BotID   string `json:"bot_id"`
	ChatID  string `json:"chat_id"`
	TurnID  string `json:"turn_id"`
	Message string `json:"message"`
	Said    string `json:"said,omitempty"` // the quick answer, once it went out

	talk    []string // the chat before it
	rows    int      // how many messages there were with it
	texts   int      // how many the turn had written by then
	opts    agentproto.StartTurnOptions
	atMs    int64
	stopped bool            // the user stopped the turn meanwhile
	before  <-chan struct{} // closed once the message before it is dealt with
	done    chan struct{}
}

// botAside is what went on in the chat beside the bot's turns, and it has not
// heard of: talk, or what one of its jobs texted the user.
type botAside struct {
	Read     bool   `json:"read,omitempty"` // the turn under way was told
	Wrote    string `json:"wrote,omitempty"`
	Answered string `json:"answered,omitempty"`
	// A job.
	SessionID string `json:"session_id,omitempty"`
	Title     string `json:"title,omitempty"`
	Posted    string `json:"posted,omitempty"`
}

// addAsideLocked keeps what the next turn reads about. Callers hold m.mu.
func (m *botManager) addAsideLocked(chatID string, x botAside) {
	if m.meta.Asides == nil {
		m.meta.Asides = make(map[string][]botAside)
	}
	list := append(m.meta.Asides[chatID], x)
	m.meta.Asides[chatID] = list[max(0, len(list)-maxBotAsides):]
}

// botAsideNote lists the talk the bot has yet to hear of.
func (s *Service) botAsideNote(chatID string) []string {
	s.bots.mu.Lock()
	defer s.bots.mu.Unlock()
	var out []string
	for _, x := range s.bots.meta.Asides[chatID] {
		if x.Posted != "" && x.SessionID == "" {
			out = append(out, "- They were told what came in for them from outside:\n  "+strings.ReplaceAll(x.Posted, "\n", "\n  "))
			continue
		}
		if x.Posted != "" {
			out = append(out, fmt.Sprintf("- Your session %q (%s) texted them:\n  %s", x.Title, x.SessionID, strings.ReplaceAll(x.Posted, "\n", "\n  ")))
			continue
		}
		out = append(out, "- They wrote: "+x.Wrote+"\n  You answered: "+x.Answered)
	}
	return out
}

// readBotAsides is that list for a turn that starts now.
func (s *Service) readBotAsides(chatID string) []string {
	s.bots.mu.Lock()
	list := s.bots.meta.Asides[chatID]
	for i := range list {
		list[i].Read = true
	}
	s.bots.mu.Unlock()
	return s.botAsideNote(chatID)
}

// dropBotAsides forgets the talk that the turn that ended has read about. What
// was said beside it, or came right after it, is for the next one.
func (s *Service) dropBotAsides(chatID string) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.meta.Asides[chatID]
	left := slices.DeleteFunc(slices.Clone(old), func(x botAside) bool { return x.Read })
	if len(left) == len(old) {
		return
	}
	if m.meta.Asides[chatID] = left; len(left) == 0 {
		delete(m.meta.Asides, chatID)
	}
	s.saveBotsNoteLocked("aside")
}

// answersOnTheSide reports whether a message that finds the bot at work is
// held back and answered beside the turn: one of words alone, on an engine
// that can.
func (s *Service) answersOnTheSide(sess agentproto.Session, opts agentproto.StartTurnOptions) bool {
	if s.bots == nil || !sess.IsBotChat() || strings.TrimSpace(opts.Prompt) == "" || len(opts.Attachments)+len(opts.Media)+len(opts.Skills) > 0 {
		return false
	}
	if evs, isEvent := agentproto.ParseSystemEventPrompts(opts.Prompt); isEvent && len(evs) > 0 {
		return false
	}
	if agentproto.IsBotAskID(opts.ClientMessageID) || strings.HasPrefix(opts.ClientMessageID, agentproto.BotAnswerIDPrefix) {
		return false
	}
	if _, here := s.Bot(sess.BotID); !here {
		return false
	}
	_, ok := s.botTextGenerator(sess)
	return ok
}

// holdBotMessage shows a message in the chat, holds it back from the running
// turn, and has it sorted. It reports false when the turn has to take it now.
func (s *Service) holdBotMessage(sess agentproto.Session, turnID string, opts agentproto.StartTurnOptions) bool {
	ps := s.activeProviderSession(sess.ID)
	if turnID == "" || ps == nil || !ps.Alive() || !s.answersOnTheSide(sess, opts) {
		return false
	}
	now := s.currentTime().UnixMilli()
	item, ok := buildTrackedProviderUserItem(providerUserItemInput{
		turnID: turnID, itemID: newID("steer"), sess: sess, prompt: opts.Prompt,
		mentions: normalizeMentionInputs(opts.Mentions), startedAtMs: now, phase: "steer",
	})
	if !ok || !s.startBotTalk() {
		return false
	}
	item.Source, item.ClientMessageID = agentproto.TurnItemSourceBotAside, opts.ClientMessageID
	h := &botHeld{
		ItemID: item.ID, BotID: sess.BotID, ChatID: sess.ID, TurnID: turnID, opts: opts, atMs: now, done: make(chan struct{}),
		Message: wordsWithQuotes(sess, opts.Prompt),
	}
	h.talk, _ = s.botTalkOf(sess.ID)
	h.talk = h.talk[:max(0, len(h.talk)-1)] // the message itself is the last
	_, texts := s.botTurnSoFar(sess.ID, turnID)
	h.texts = len(texts)
	m := s.bots
	m.mu.Lock()
	if t := m.talks[sess.ID]; t != nil {
		h.rows = t.rows
		t.asked = t.askedBefore // until it turns out to be for the work
	}
	for _, x := range m.meta.Held {
		if x.ChatID == sess.ID && x.done != nil {
			h.before = x.done
		}
	}
	m.meta.Held = append(m.meta.Held, h)
	s.saveBotsNoteLocked("held")
	m.mu.Unlock()
	s.showBesideTurn(sess, strings.TrimSpace(ps.NativeThreadID()), turnID, item)
	go func() {
		defer m.wg.Done()
		s.sortHeldMessage(sess, h)
	}()
	return true
}

// wordsWithQuotes is a message with what it quotes: "this" in the text would be
// a guess without it.
func wordsWithQuotes(sess agentproto.Session, prompt string) string {
	return citation.PromptDisplayText(citation.RenderAsText(citation.RestoreInPrompt(agentproto.StripConversationContext(prompt, sess))))
}

// showBesideTurn keeps a message of the user's that a turn has not seen, and
// shows it in the chat.
func (s *Service) showBesideTurn(sess agentproto.Session, threadID, turnID string, item agentproto.TurnItem) {
	s.recordPersistedSchedulerEvent(sess.ID, persistedSchedulerEvent{
		ID: item.ID, TurnID: turnID, Item: &item,
		Meta: agentproto.SchedulerEventMeta{Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventHeld, TargetTurnID: turnID, CreatedAtMs: item.StartedAtMs},
	})
	shown := cloneTurnItem(item)
	s.emitEvent(agentproto.SessionEvent{
		Type: "item_completed", SessionID: sess.ID, ThreadID: threadID, TurnID: turnID,
		ItemID: item.ID, Phase: "steer", Text: item.Text, Status: "user", Item: &shown,
	})
}

// sortHeldMessage answers a held message and passes on what is for the work.
// Messages are answered at the same time and dealt with in the order they came.
func (s *Service) sortHeldMessage(sess agentproto.Session, h *botHeld) {
	defer close(h.done)
	b, ok := s.Bot(h.BotID)
	if !ok {
		s.letGoOfHeld(h)
		return
	}
	reply, ok, err := s.quickReply(b, sess, h)
	if h.before != nil {
		<-h.before
	}
	m := s.bots
	if s.closed.Load() {
		return // the engine went first; it goes on after the restart
	}
	if err != nil || !ok {
		s.diagEvent("agent", "bots.side_reply_failed", map[string]any{"bot_id": b.ID, "error": errorText(err)})
	} else {
		s.sayOnTheSide(b, sess, h, reply.Text)
		if !reply.Work {
			m.mu.Lock()
			m.addAsideLocked(h.ChatID, botAside{Wrote: agentproto.TruncateRunes(h.Message, maxBotTalkRunes), Answered: reply.Text})
			m.mu.Unlock()
			s.letGoOfHeld(h)
			return
		}
	}
	s.passHeldOn(b, sess, h)
}

// quickReply asks the bot's model, and once more when it answered something
// that cannot be used. One that gives nothing in time is not asked again: the
// message has waited long enough, and the turn answers.
func (s *Service) quickReply(b agentproto.Bot, sess agentproto.Session, h *botHeld) (reply botpersona.SideReply, ok bool, err error) {
	req := agentproto.ProviderTextGenRequest{Prompt: s.sideReplyPrompt(b, sess, h), Effort: botSmallTalkEffort}
	out, err := s.askBotFor(sess, req, 2*botHeldLimit)
	if reply, ok = botpersona.ParseSideReply(out); ok || err != nil {
		return reply, ok, err
	}
	s.diagEvent("agent", "bots.side_reply_again", map[string]any{"bot_id": b.ID, "error": errorText(err)})
	out, err = s.askBotFor(sess, req, botHeldLimit)
	reply, ok = botpersona.ParseSideReply(out)
	return reply, ok, err
}

// sideReplyPrompt asks for the quick answer to a held message.
func (s *Service) sideReplyPrompt(b agentproto.Bot, sess agentproto.Session, h *botHeld) string {
	talk := slices.Clone(h.talk)
	steps, texts := s.botTurnSoFar(sess.ID, h.TurnID)
	for _, text := range texts {
		talk = append(talk, b.Name+": "+text)
	}
	doing := slices.Concat([]string{"- What they asked for before this message, in this chat"}, steps, s.botWorkLines(b))
	return botpersona.SideReplyPrompt(botpersona.SideAsk{
		Name: b.Name, Soul: s.sideReplySoul(b), Talk: strings.Join(talk, "\n"), Doing: strings.Join(doing, "\n"), Message: h.Message,
	})
}

// sideReplySoul is who a bot is, and how it feels, for a quick answer.
func (s *Service) sideReplySoul(b agentproto.Bot) string {
	soul, _ := s.botFileText(b.ID, agentproto.BotFileSoul)
	soul = agentproto.TruncateRunes(soul, maxBotTalkSoul)
	if life := s.botLifeParts(b, s.botNow()); len(life) > 1 {
		soul += "\n\n" + strings.Join(life[1:], "\n")
	}
	return soul
}

// botTurnSoFar is the last steps of the running turn and what the bot has
// written in it, which nothing else has before the turn ends.
func (s *Service) botTurnSoFar(chatID, turnID string) (steps, texts []string) {
	for _, it := range s.liveTurnItems(chatID, turnID) {
		if it.Kind == "assistant" && it.Phase != "commentary" && strings.TrimSpace(it.Text) != "" {
			texts = append(texts, agentproto.TruncateRunes(strings.Join(strings.Fields(it.Text), " "), maxBotTalkRunes))
		}
		if it.Kind != "command" && it.Kind != "mcp_tool" {
			continue
		}
		state := "Step done"
		switch it.Status {
		case "running":
			state = "Step under way"
		case "failed":
			state = "Step that failed"
		}
		what := strings.Join(strings.Fields(firstNonEmptyString(it.Command, it.ToolName)), " ")
		steps = append(steps, "- "+state+": "+agentproto.TruncateRunes(what, maxBotStepRunes))
	}
	return steps[max(0, len(steps)-maxBotSteps):], texts
}

// quoteOfHeld is what the answer quotes of the message, "" while it is still
// the last one in the chat.
func (s *Service) quoteOfHeld(sess agentproto.Session, h *botHeld) string {
	_, texts := s.botTurnSoFar(sess.ID, h.TurnID)
	s.bots.mu.Lock()
	t := s.bots.talks[sess.ID]
	below := len(texts) > h.texts || t != nil && t.rows > h.rows
	s.bots.mu.Unlock()
	if !below {
		return ""
	}
	wrote := citation.PromptDisplayText(agentproto.StripConversationContext(h.opts.Prompt, sess))
	return agentproto.TruncateRunes(strings.Join(strings.Fields(wrote), " "), maxBotQuote)
}

// sayOnTheSide sends the quick answer.
func (s *Service) sayOnTheSide(b agentproto.Bot, sess agentproto.Session, h *botHeld, text string) {
	s.EmitSchedulerEvent(sess.ID, agentproto.SchedulerEventMeta{
		Module:       agentproto.SchedulerModuleBot,
		EventKind:    agentproto.BotEventSideReply,
		Title:        firstLine(text),
		TargetTurnID: h.TurnID,
		CreatedAtMs:  s.currentTime().UnixMilli(),
		Bot:          &agentproto.BotEventDetail{BotID: b.ID, Status: agentproto.BotReportMessage, Text: text, Quote: s.quoteOfHeld(sess, h)},
	})
	m := s.bots
	m.mu.Lock()
	h.Said = text
	s.saveBotsNoteLocked("held")
	m.mu.Unlock()
	s.speakBotMessage(b, sess, h.TurnID, text)
	s.noteBotTalk(sess.ID, b.Name, text)
	s.keepBotTalk(b.ID, "", text)
	s.noteBotMessage(b, botMessageNote{text: text, tell: true})
}

// passHeldOn gives a held message to the turn it came beside, or to a hidden
// one when that has ended. A turn the user stopped takes the message with it.
func (s *Service) passHeldOn(b agentproto.Bot, sess agentproto.Session, h *botHeld) {
	s.joinHeldToTurn(h)
	m := s.bots
	m.mu.Lock()
	if t := m.talks[h.ChatID]; t != nil {
		t.askedBefore, t.asked = t.asked, strings.Join(strings.Fields(citation.PromptDisplayText(agentproto.StripConversationContext(h.opts.Prompt, sess))), " ")
	}
	m.mu.Unlock()
	if s.activeTurn(h.ChatID) == h.TurnID {
		ctx, cancel := context.WithTimeout(m.ctx, turnRPCWaitTimeout)
		_, _, steered, handled, err := s.steerLiveProviderSession(ctx, sess, h.opts, &steeredAs{id: h.ItemID, atMs: h.atMs, note: heldNote(h)})
		cancel()
		if err == nil && handled && steered {
			s.markTurnUserSteered(h.ChatID)
			s.letGoOfHeld(h)
			return
		}
	}
	if s.closed.Load() {
		return
	}
	m.mu.Lock()
	stopped := h.stopped
	m.mu.Unlock()
	if !stopped && s.dealWithLateMessage(b, h, "The user wrote this just as your last turn ended:") != nil {
		return // kept for the next start
	}
	s.letGoOfHeld(h)
}

// steeredAs is what Kong has on record of a message that goes into a running
// turn: how the chat knows it, since when, and what the bot is told about it.
type steeredAs struct {
	id     string
	atMs   int64
	note   string
	notice bool // Kong's own, not the user's: it says nothing about the model they want
}

// heldNote tells the bot what a held message is, and what it was told already.
func heldNote(h *botHeld) string {
	if h.Said == "" {
		return botSteerNote
	}
	return botHeldGoOn + "\nThey have an answer from you already, so do not say it again: " + h.Said
}

// joinHeldToTurn makes the message in the chat one of the turn's own.
func (s *Service) joinHeldToTurn(h *botHeld) {
	s.sched.schedEventsMu.Lock()
	defer s.sched.schedEventsMu.Unlock()
	list := slices.Clone(s.loadPersistedSchedulerEventsLocked(h.ChatID))
	i := slices.IndexFunc(list, func(rec persistedSchedulerEvent) bool { return rec.ID == h.ItemID })
	if i < 0 || list[i].Item == nil {
		return
	}
	item := cloneTurnItem(*list[i].Item)
	item.Source = ""
	list[i].Item = &item
	_ = s.savePersistedSchedulerEventsLocked(h.ChatID, list)
}

func (s *Service) letGoOfHeld(h *botHeld) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	m.meta.Held = slices.DeleteFunc(m.meta.Held, func(x *botHeld) bool { return x == h })
	s.saveBotsNoteLocked("held")
}

// noteHeldTurnStopped remembers that the user stopped a turn that messages
// were still to go into.
func (s *Service) noteHeldTurnStopped(chatID, turnID string) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, h := range m.meta.Held {
		if h.ChatID == chatID && h.TurnID == turnID {
			h.stopped = true
		}
	}
}

// dealWithLateMessage has a hidden turn see to a message that no turn took.
// why says how that came.
func (s *Service) dealWithLateMessage(b agentproto.Bot, h *botHeld, why string) error {
	body := why + "\n" + h.Message
	if h.Said != "" {
		body += "\n\nYou told them on the side:\n" + h.Said
	}
	body += "\n\nIf you have dealt with it already, call say with \"nothing\". Otherwise deal with it now and answer them."
	return s.wakeBot(b, wakeFollowUp, body)
}

// goOnWithHeldMessages has the bots deal with the messages that were being
// sorted when Kong stopped.
func (s *Service) goOnWithHeldMessages() {
	m := s.bots
	m.mu.Lock()
	var left []*botHeld
	for _, h := range m.meta.Held {
		if h.done == nil { // from before the restart
			h.done = make(chan struct{})
			left = append(left, h)
		}
	}
	m.wg.Add(len(left))
	m.mu.Unlock()
	if len(left) == 0 {
		return
	}
	go func() {
		for _, h := range left { // in the order they came
			b, ok := s.Bot(h.BotID)
			if !ok || s.dealWithLateMessage(b, h, "Kong restarted while you were at work in this chat. What was cut off, finish first, unless the message below changes it. The user had written this, and nobody has taken it up:") == nil {
				s.letGoOfHeld(h)
			}
			close(h.done)
			m.wg.Done()
		}
	}()
}
