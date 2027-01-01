//go:build !ios && !android

package agentsvc

import (
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
	"kong/internal/kongdb"
)

// A message that finds a bot free has a quick answer as well, before any turn
// starts. The small model answers it: light talk ends there, and everything
// else starts a turn that knows what they were told. A turn of its own took
// minutes for "are you there?", since a bot looks around before it speaks.

// maxBotAbout is how much of USER.md a quick answer reads.
const maxBotAbout = 2_000

// botAnsweredFirst goes to the bot with a message that had a quick answer.
const botAnsweredFirst = "The moment they wrote this, they had a first word from you. It only says that you heard them. Do not say it again: do what they ask, or answer them properly. They were told: "

// answersFirst reports whether a message to a bot that is free has a quick
// answer. The first message of a conversation has none, and neither has one
// after so much talk that the bot has to hear of it.
func (s *Service) answersFirst(sess agentproto.Session, prompt string, opts agentproto.TurnOptions) (lastTurn string, ok bool) {
	if opts.IsSchedulerTurn || opts.FreshContext || opts.ScheduledTaskID != "" || sess.ResourcePaused() || s.isRollingBack(sess.ID) ||
		strings.HasPrefix(strings.TrimSpace(prompt), "/") || !s.answersOnTheSide(sess, opts.ToStartTurnOptions(sess.ID, prompt)) {
		return "", false
	}
	s.bots.mu.Lock()
	defer s.bots.mu.Unlock()
	lastTurn = s.bots.meta.LastTurns[sess.ID]
	return lastTurn, lastTurn != "" && len(s.bots.meta.Asides[sess.ID]) < maxBotAsides
}

// firstAnswer is the quick answer to a message, not shown yet.
type firstAnswer struct {
	bot     agentproto.Bot
	held    *botHeld
	reply   botpersona.SideReply
	settled bool // nothing is left for a turn
}

// answerFirst asks for the quick answer to a message that finds a bot free,
// and settles light talk with it. It returns nil when there is none, and the
// turn answers alone.
func (s *Service) answerFirst(sess agentproto.Session, prompt string, opts agentproto.TurnOptions) *firstAnswer {
	lastTurn, ok := s.answersFirst(sess, prompt, opts)
	if !ok || !s.startBotTalk() {
		return nil
	}
	defer s.bots.wg.Done()
	b, _ := s.Bot(sess.BotID)
	h := &botHeld{
		BotID: b.ID, ChatID: sess.ID, TurnID: lastTurn, Message: wordsWithQuotes(sess, prompt),
		opts: opts.ToStartTurnOptions(sess.ID, prompt), atMs: s.currentTime().UnixMilli(),
	}
	out, err := s.askBotFor(sess, agentproto.ProviderTextGenRequest{Prompt: s.firstReplyPrompt(b, sess, h), Effort: botSmallTalkEffort}, botHeldLimit)
	reply, ok := botpersona.ParseSideReply(out)
	if err != nil || !ok {
		s.diagEvent("agent", "bots.first_reply_failed", map[string]any{"bot_id": b.ID, "error": errorText(err)})
		return nil
	}
	s.diagEvent("agent", "bots.first_reply", map[string]any{"bot_id": b.ID, "work": reply.Work, "elapsed_ms": s.currentTime().UnixMilli() - h.atMs})
	a := &firstAnswer{bot: b, held: h, reply: reply}
	if reply.Work {
		return a
	}
	// Something the bot began itself may have started meanwhile.
	if running := s.activeTurn(sess.ID); running != "" {
		h.TurnID = running
	}
	item, ok := buildTrackedProviderUserItem(providerUserItemInput{
		turnID: h.TurnID, itemID: newID("steer"), sess: sess, prompt: prompt,
		mentions: normalizeMentionInputs(opts.Mentions), startedAtMs: h.atMs, phase: "steer",
	})
	if !ok {
		return nil
	}
	item.Source, item.ClientMessageID = agentproto.TurnItemSourceBotAside, opts.ClientMessageID
	h.ItemID = item.ID
	s.showBesideTurn(sess, "", h.TurnID, item)
	s.sayOnTheSide(b, sess, h, reply.Text)
	s.bots.mu.Lock()
	s.bots.addAsideLocked(sess.ID, botAside{Wrote: agentproto.TruncateRunes(h.Message, maxBotTalkRunes), Answered: reply.Text})
	s.saveBotsNoteLocked("aside")
	s.bots.mu.Unlock()
	s.keepBotPromise(b, sess, TurnOutcome{Status: "completed"}, reply.Text)
	s.sayAfterAnswer(b)
	a.settled = true
	return a
}

// sayFirst shows the quick answer under the message, in the turn that deals
// with it. A message that has to wait has it under the last turn.
func (s *Service) sayFirst(sess agentproto.Session, a *firstAnswer, turnID string) {
	if turnID != "" {
		a.held.TurnID = turnID
	}
	s.sayOnTheSide(a.bot, sess, a.held, a.reply.Text)
}

// firstReplyPrompt asks for the quick answer to a message that finds a bot free.
func (s *Service) firstReplyPrompt(b agentproto.Bot, sess agentproto.Session, h *botHeld) string {
	lines, _ := s.botTalkOf(sess.ID)
	about, _ := s.botFileText(b.ID, agentproto.BotFileUser)
	about = strings.Join(append([]string{agentproto.TruncateRunes(about, maxBotAbout)}, s.memoriesAbout(b.ID, h.Message)...), "\n")
	return botpersona.FirstReplyPrompt(botpersona.SideAsk{
		Name: b.Name, Soul: s.sideReplySoul(b), About: about, Talk: strings.Join(talkBefore(lines, botTalkLine(botTalkUser, h.opts.Prompt)), "\n"),
		Doing: strings.Join(s.botWorkLines(b), "\n"), Next: strings.Join(s.heldSayingLines(b, true), "\n"), Message: h.Message,
	})
}

// talkBefore is the conversation without a message of the user, and without
// what they wrote right after it.
func talkBefore(lines []string, message string) []string {
	at := slices.Index(lines, message)
	for i := at + 1; at >= 0 && i < len(lines); i++ {
		if lines[i] == message {
			at = i
		}
	}
	if at < 0 {
		return lines
	}
	end := at + 1
	for end < len(lines) && strings.HasPrefix(lines[end], botTalkUser+": ") {
		end++
	}
	return slices.Delete(slices.Clone(lines), at, end)
}

// talkKept is the end of a bot's conversation as it was kept, for the first
// message after a start.
func (s *Service) talkKept(chatID string) []string {
	sess, _, ok := s.store.FindSession(chatID)
	if !ok || s.db == nil || !sess.IsBotChat() {
		return nil
	}
	b, ok := s.Bot(sess.BotID)
	if !ok {
		return nil
	}
	now := s.currentTime()
	rows, _ := s.db.ListBotTalk(b.ID, now.Add(-botTalkKept).UnixMilli(), now.Add(time.Millisecond).UnixMilli(), maxBotTalkLines)
	var out []string
	for _, r := range rows {
		who := b.Name
		if r.Who == kongdb.BotTalkUser {
			who = botTalkUser
		}
		out = append(out, botTalkLine(who, r.Text))
	}
	return out
}
