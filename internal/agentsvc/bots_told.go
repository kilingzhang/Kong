//go:build !ios && !android

package agentsvc

import (
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// Codex reads the bot block as instructions of the conversation, once, when
// it begins. What changes later, such as a file, an app, or the time, goes
// to the bot in front of the next message. A day's notes are not sent again:
// the bot writes them.

const (
	botBlockOpen  = "<kong_bot>\n"
	botBlockClose = "\n</kong_bot>"
)

// botTold is the bot block a bot's conversation has last been given.
type botTold struct {
	thread string // the engine's conversation, "" while it begins
	parts  []string
}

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
	old, known := m.told[chatID]
	m.told[chatID] = botTold{thread: thread, parts: parts}
	switch {
	case thread == "":
		return ""
	case !known || old.thread != "" && old.thread != thread:
		return "Your block as it is now. It replaces every earlier one.\n" + block
	}
	return botBlockChanges(old.parts, parts)
}

func botBlockChanges(old, now []string) string {
	var changed, gone []string
	titles := map[string]bool{}
	for i, part := range now {
		title := botBlockPartTitle(i, part)
		titles[title] = true
		if !slices.Contains(old, part) && !isBotNotesPart(title) {
			changed = append(changed, strings.TrimSpace(part))
		}
	}
	for i, part := range old {
		if title := botBlockPartTitle(i, part); !titles[title] && !isBotNotesPart(title) && !isBotRecallPart(title) {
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

// isBotRecallPart reports a part that only goes with the message it was given
// with: that the next message has none is no news.
func isBotRecallPart(title string) bool {
	return title == botMemoryPart || title == botPersonPart || title == botJustSaid || title == botBesidePart
}

// botBlockPartTitle is what a part of the block goes by: its first line, but
// who the bot is and the time change in that line.
func botBlockPartTitle(i int, part string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(part), "\n")
	if i == 0 || strings.HasPrefix(line, "Now: ") {
		return "#" + line[:min(len(line), 3)]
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
	delete(s.bots.told, chatID)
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
