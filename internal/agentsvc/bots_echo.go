//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// Echo: how the user took what the bots said of their own accord becomes
// guidance for all of them. A bot writes down at once what the user says
// they want to hear of. Once a night Kong's clerk reads how the messages of
// the last days were taken and rewrites a few lines of its own. Both are
// advice the user can read and change, never a rule Kong enforces
// (docs/specs/bot-runtime.md, section 8).

const (
	// botEchoHour is the hour of the night from which the clerk looks.
	botEchoHour = 4
	// botEchoLearnsFrom is how far back it looks.
	botEchoLearnsFrom = 7 * 24 * time.Hour
	// minEchoSayings is how many taken messages it needs: fewer show nothing.
	minEchoSayings = 6
	maxEchoSayings = 60
	maxEchoLearned = 4
	botEchoLimit   = 2 * time.Minute
	// botEchoLearned starts the part of the guidance that Kong rewrites.
	botEchoLearned = "Learned from how they took earlier messages. Kong rewrites the lines below each night:"
)

// learnFromEchoIfDue has the clerk look once a night at how the user took the
// bots' messages.
func (s *Service) learnFromEchoIfDue() {
	local := s.botNow()
	day := local.Format("2006-01-02")
	if local.Hour() < botEchoHour {
		return
	}
	m := s.bots
	m.mu.Lock()
	done := m.meta.EchoDay == day
	if !done {
		m.meta.EchoDay = day
		s.saveBotsNoteLocked("echo")
	}
	m.mu.Unlock()
	if done {
		return
	}
	// Any bot's engine can be the clerk: the main one, or the first there is.
	clerk, ok := s.primaryBot()
	if all := s.Bots(); !ok && len(all) > 0 {
		clerk, ok = all[0], true
	}
	if !ok {
		return
	}
	chat, _, found := s.store.FindSession(clerk.ChatSessionID)
	lines := s.echoOfLastDays()
	if !found || len(lines) < minEchoSayings || !s.startBotTalk() {
		return
	}
	go func() {
		defer m.wg.Done()
		answer, err := s.askBot(chat, botEchoPrompt(lines), botSmallTalkEffort, botEchoLimit)
		if err != nil {
			s.diagEvent("agent", "bots.echo_failed", map[string]any{"error": err.Error()})
			return
		}
		if err := s.setLearnedGuidance(echoAdvice(answer)); err != nil {
			s.diagEvent("agent", "bots.echo_failed", map[string]any{"error": err.Error()})
		}
	}()
}

// echoOfLastDays lists how the user took what all bots said unasked lately,
// newest first.
func (s *Service) echoOfLastDays() []string {
	if s.db == nil {
		return nil
	}
	since := s.currentTime().Add(-botEchoLearnsFrom).UnixMilli()
	var out []string
	for _, b := range s.Bots() {
		rows, _ := s.db.ListBotSayings(b.ID, agentproto.BotSayingSaid, since, 200)
		for _, row := range rows {
			data := readBotSaying(row)
			taken := takenOrLeft(data, s.currentTime())
			if taken == "" || len(out) >= maxEchoSayings {
				continue
			}
			about := ""
			if kind, _ := agentproto.SplitSubject(row.Subject); kind != "" {
				about = " (about a " + kind + ")"
			}
			out = append(out, fmt.Sprintf("- %s%s: %s", botTakenWords(taken), about, agentproto.TruncateRunes(strings.Join(strings.Fields(data.Text), " "), 160)))
		}
	}
	return out
}

func botEchoPrompt(lines []string) string {
	return fmt.Sprintf(`Below is how one person took the messages that their assistants sent them without being asked, over the last days. Write advice for the assistants from it: what this person wants to hear of unasked, and what not.
At most %d lines, each starting with "- ", each one plain sentence, in English. Write only what the list shows clearly and more than once. If it shows nothing clear, answer with the single word NONE.

The messages, newest first:
%s`, maxEchoLearned, strings.Join(lines, "\n"))
}

// echoAdvice takes the lines of advice out of the clerk's answer.
func echoAdvice(answer string) []string {
	var out []string
	for _, line := range strings.Split(answer, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "- ") || len(out) == maxEchoLearned {
			continue
		}
		out = append(out, agentproto.TruncateRunes(line, 240))
	}
	return out
}

// setLearnedGuidance replaces the part of the guidance that Kong writes, and
// leaves the rest, which is the user's, as it is. No lines take the part away.
func (s *Service) setLearnedGuidance(lines []string) error {
	text := s.BotGuidance().Text
	own, _, had := strings.Cut(text, botEchoLearned)
	if len(lines) == 0 && !had {
		return nil
	}
	own = strings.TrimSpace(own)
	if len(lines) > 0 {
		own += "\n\n" + botEchoLearned + "\n" + strings.Join(lines, "\n")
	}
	_, err := s.SetBotGuidance(own)
	return err
}
