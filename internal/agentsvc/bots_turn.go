//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"strings"
)

// Turn origins. Memory may change only in turns the user started.
const (
	TurnOriginUser      = "user"
	TurnOriginScheduled = "scheduled"
	TurnOriginSystem    = "system"
	TurnOriginDecision  = "decision"
	// TurnOriginHello is a new assistant's first turn: Kong starts it, but it
	// is a chat message, not a report.
	TurnOriginHello = "hello"
)

// botMemoryInjectBytes caps how much of MEMORY.md each turn carries.
const botMemoryInjectBytes = 8 * 1024

const botMemoryTruncationNotice = "MEMORY.md is longer than 8 KB and was cut here. In your next turn started by the user, tidy it with memory_update."

const botBlockRules = `Rules:
1. When a turn was started by a routine or by Kong rather than by the user, finish your work first, then call bot_report once as the very last step, unless the turn says otherwise. Its headline and details must say the same as your final message.
   Use "needs_you" when anything in the report needs the user to act or decide.
   Use "nothing" only when nothing changed that the user would want to know. Otherwise use "update".
2. Save lasting facts and preferences with memory_update only when the user tells you something worth keeping.
   Record everything else with memory_note.
3. Use memory_search and decision_history_search before asking the user something they may have answered before.
4. Name sessions, bots, projects, and anything else in Kong by their names, never by ID. In bot_report, put session IDs in session_ids so they show as links.`

// botAssistantPower tells the assistant, and only the assistant, that it can
// do everything the user can do in Kong.
const botAssistantPower = "You are the user's assistant: you can do anything they can do in Kong with kong_api, such as making a new bot, adding a project, or changing a setting, on any of their computers. When they ask for something, do it rather than telling them where to click. A bot checks on things through its watch list, which gives it a heartbeat: to have a bot keep an eye on something, add it there with agent.bots.watch.add rather than making a routine for it.\n"

const botDecisionRules = `You are deciding one pending request for the user.
Decide only when the user's memory or past answers clearly settle it.
Call request_respond with your answer and a reason that cites that evidence.
If they do not clearly settle it, call bot_report with status "needs_you" and say what the user needs to decide.
A correction ("should have asked") outweighs any number of past approvals.`

// turnOriginForPrompt classifies who started a turn from its first prompt.
func turnOriginForPrompt(sess agentproto.Session, prompt string, isSchedulerTurn bool) string {
	if sess.IsBotDecisionChat() {
		return TurnOriginDecision
	}
	if evs, ok := agentproto.ParseSystemEventPrompts(prompt); ok && len(evs) > 0 {
		for _, ev := range evs {
			switch ev.Kind {
			case agentproto.TurnItemSourceBotRoutine:
				return TurnOriginScheduled
			case agentproto.TurnItemSourceBotHello:
				return TurnOriginHello
			}
		}
		return TurnOriginSystem
	}
	if isSchedulerTurn {
		return TurnOriginSystem
	}
	return TurnOriginUser
}

// botTurnKeepsUnread reports whether a turn starting in sess leaves its
// unread state alone. Starting a turn normally reads a session, but an
// automated turn of a bot chat must not read the reports still waiting for
// the user.
func botTurnKeepsUnread(sess agentproto.Session, origin string) bool {
	return (sess.IsBotChat() || sess.IsBotDecisionChat()) && origin != "" && origin != TurnOriginUser
}

// BotTurnKeepsUnread reports whether the turn starting in sess leaves its
// unread state alone, for drivers that start turns outside this package.
func (s *Service) BotTurnKeepsUnread(sess agentproto.Session) bool {
	return botTurnKeepsUnread(sess, s.TurnOrigin(sess.ID))
}

// TurnOrigin returns the origin of the session's active turn, or "" without one.
func (s *Service) TurnOrigin(sessionID string) string {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	if tr := s.sched.turnTrackBySess[strings.TrimSpace(sessionID)]; tr != nil {
		return tr.direction.origin
	}
	return ""
}

// TurnUserDirected reports whether the user is directing the session's active
// turn: the user started it, or steered a message into it.
func (s *Service) TurnUserDirected(sessionID string) bool {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	tr := s.sched.turnTrackBySess[strings.TrimSpace(sessionID)]
	return tr != nil && (tr.direction.origin == TurnOriginUser || tr.direction.userSteered)
}

func (s *Service) markTurnUserSteered(sessionID string) {
	s.sched.schedMu.Lock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil {
		tr.direction.userSteered = true
	}
	s.sched.schedMu.Unlock()
}

// botTurnBlock builds the <kong_bot> block for a bot chat or decision side chat turn.
// It is rebuilt every turn, so edits to BOT.md and MEMORY.md apply on the next turn.
func (s *Service) botTurnBlock(sess agentproto.Session) (string, bool) {
	if sess.BotID == "" || !(sess.IsBotChat() || sess.IsBotDecisionChat()) {
		return "", false
	}
	b, ok := s.Bot(sess.BotID)
	if !ok {
		return "", false
	}
	instructions := ""
	if path, err := s.bots.files.instructionsPath(b.ID); err == nil {
		instructions, _, _ = s.bots.files.read(b.ID, path)
	}
	memory := ""
	if path, err := s.bots.files.memoryPath(b.ID); err == nil {
		memory, _, _ = s.bots.files.read(b.ID, path)
	}
	return composeBotBlock(b, instructions, memory, sess.IsBotDecisionChat()), true
}

func composeBotBlock(b agentproto.Bot, instructions, memory string, decision bool) string {
	var sb strings.Builder
	sb.WriteString("<kong_bot>\n")
	sb.WriteString("You are ")
	sb.WriteString(b.Name)
	sb.WriteString(", a Kong bot.")
	if role := strings.TrimSpace(b.Role); role != "" {
		sb.WriteString(" Your role: ")
		sb.WriteString(role)
		if !strings.HasSuffix(role, ".") {
			sb.WriteString(".")
		}
	}
	sb.WriteString("\nYou work on the user's own computers through Kong. Sessions you start keep working when the user is away.\n")
	if b.Main && !decision {
		sb.WriteString(botAssistantPower)
	}
	if lang := botLanguageName(b.Language); lang != "" {
		sb.WriteString("Write to the user in ")
		sb.WriteString(lang)
		sb.WriteString(", unless they write to you in another language.\n")
	}
	sb.WriteString("\n")
	sb.WriteString("Instructions from the user (BOT.md):\n")
	if t := strings.TrimSpace(instructions); t != "" {
		sb.WriteString(t)
	} else {
		sb.WriteString("(none yet)")
	}
	sb.WriteString("\n\nWhat you remember (MEMORY.md):\n")
	mem := strings.TrimSpace(memory)
	switch {
	case mem == "":
		sb.WriteString("(nothing yet)")
	case len(mem) > botMemoryInjectBytes:
		sb.WriteString(truncateUTF8(mem, botMemoryInjectBytes))
		sb.WriteString("\n")
		sb.WriteString(botMemoryTruncationNotice)
	default:
		sb.WriteString(mem)
	}
	sb.WriteString("\n\n")
	sb.WriteString(botBlockRules)
	if decision {
		sb.WriteString("\n\n")
		sb.WriteString(botDecisionRules)
	}
	sb.WriteString("\n</kong_bot>")
	return sb.String()
}

// truncateUTF8 cuts s to at most n bytes on a rune boundary, preferring the last line break.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	out := s[:cut]
	if i := strings.LastIndexByte(out, '\n'); i > n/2 {
		out = out[:i]
	}
	return out
}

// botLanguageName names a UI language tag in English for the bot block, or
// returns "" for a tag Kong has no strings for.
func botLanguageName(tag string) string {
	switch strings.ToLower(strings.ReplaceAll(strings.TrimSpace(tag), "_", "-")) {
	case "en", "en-us", "en-gb":
		return "English"
	case "zh-hans", "zh-cn", "zh":
		return "Simplified Chinese"
	default:
		return ""
	}
}
