//go:build !ios && !android

package agentsvc

import (
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// Codex reads the bot block as instructions of the conversation, once, when
// it begins. What changes later, such as the desk, the time, or where the
// user is, goes to the bot in front of the next message. What a conversation
// was told is kept with it in kong.db, so a restart of Kong tells nothing
// twice (docs/specs/bot-runtime.md, section 4.2).

const (
	botBlockOpen  = "<kong_bot>\n"
	botBlockClose = "\n</kong_bot>"
)

// botBlockNews returns what a conversation has yet to hear of a bot block:
// nothing when it begins, the parts that changed later, and the whole block
// when Kong does not know what it has.
func (s *Service) botBlockNews(chatID, thread, block string) string {
	if s.bots == nil || !strings.HasPrefix(block, botBlockOpen) {
		return ""
	}
	parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(block, botBlockOpen), botBlockClose), "\n\n")
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	conv := s.botConvLocked(chatID)
	if conv == nil {
		return ""
	}
	old, oldThread := conv.state.Told, conv.row.Thread
	conv.state.Told = parts
	if thread != "" {
		conv.row.Thread = thread
	}
	s.saveBotConvLocked(conv)
	switch {
	case thread == "":
		return ""
	case old == nil || oldThread != "" && oldThread != thread:
		return "Your block as it is now. It replaces every earlier one.\n" + block
	}
	return botBlockChanges(old, parts)
}

func botBlockChanges(old, now []string) string {
	var changed, gone []string
	titles := map[string]bool{}
	for i, part := range now {
		title := botBlockPartTitle(i, part)
		titles[title] = true
		if !slices.Contains(old, part) && !isBotOncePart(title) {
			changed = append(changed, strings.TrimSpace(part))
		}
	}
	for i, part := range old {
		if title := botBlockPartTitle(i, part); !titles[title] && !isBotOncePart(title) && !isBotRecallPart(title) {
			gone = append(gone, "- "+title)
		}
	}
	if len(gone) > 0 {
		changed = append(changed, "No longer there:\n"+strings.Join(gone, "\n"))
	}
	if len(changed) == 0 {
		return ""
	}
	return "<kong_bot_update>\nWhat changed in your <kong_bot> block. Each part replaces the one that starts the same way.\n\n" +
		strings.Join(changed, "\n\n") + "\n</kong_bot_update>"
}

// isBotOncePart reports a part a conversation is given only when it begins:
// what was said before it, and the notes of the day, which the bot wrote
// itself or finds when it needs them.
func isBotOncePart(title string) bool {
	return title == botTalkBefore || title == botSummaryBefore || strings.HasPrefix(title, "## ") && botNotesPath.MatchString(title)
}

// isBotRecallPart reports a part that only goes with the message it was given
// with: that the next message has none is no news.
func isBotRecallPart(title string) bool {
	return title == botMemoryPart || title == botPersonPart || title == botBesidePart || title == botEchoPart
}

// botBlockPartTitle is what a part of the block goes by: its first line, but
// who the bot is, the time, and where the user is change in that line.
func botBlockPartTitle(i int, part string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(part), "\n")
	for _, start := range []string{"Now: ", "Where the user is: "} {
		if strings.HasPrefix(line, start) {
			return "#" + start
		}
	}
	if i == 0 {
		return "#You"
	}
	return line
}

// forgetBotTold has the next turn give the whole block again, after the
// engine shortened the conversation or did not take a turn.
func (s *Service) forgetBotTold(chatID string) {
	if s.bots == nil {
		return
	}
	s.bots.mu.Lock()
	if conv := s.botConvLocked(chatID); conv != nil && conv.state.Told != nil {
		conv.state.Told = nil
		s.saveBotConvLocked(conv)
	}
	s.bots.mu.Unlock()
}

// botNewsForTurn is what the turn about to start tells the bot, on an engine
// that reads the block only when a conversation begins.
func (s *Service) botNewsForTurn(sess agentproto.Session, appendContext []string) string {
	i := slices.IndexFunc(appendContext, func(text string) bool { return strings.HasPrefix(text, botBlockOpen) })
	if i < 0 {
		return ""
	}
	return s.botBlockNews(sess.ID, sess.ActiveNativeThreadID(), appendContext[i])
}
