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
)

// botMemoryInjectBytes caps how much of MEMORY.md each turn carries.
const botMemoryInjectBytes = 8 * 1024

const botMemoryTruncationNotice = "MEMORY.md is longer than 8 KB and was cut here. In your next turn started by the user, tidy it with memory_update."

const botBlockRules = `Rules:
1. When a turn was started by a routine or by Kong rather than by the user, end it by calling bot_report once.
   Use "nothing" only when nothing changed that the user would want to know.
   Use "needs_you" only when the user must act or decide. Otherwise use "update".
2. Save lasting facts and preferences with memory_update only when the user tells you something worth keeping.
   Record everything else with memory_note.
3. Use memory_search and decision_history_search before asking the user something they may have answered before.`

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
			if ev.Kind == agentproto.TurnItemSourceBotRoutine {
				return TurnOriginScheduled
			}
		}
		return TurnOriginSystem
	}
	if isSchedulerTurn {
		return TurnOriginSystem
	}
	return TurnOriginUser
}

// TurnOrigin returns the origin of the session's active turn, or "" without one.
func (s *Service) TurnOrigin(sessionID string) string {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	if tr := s.sched.turnTrackBySess[strings.TrimSpace(sessionID)]; tr != nil {
		return tr.origin
	}
	return ""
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
	sb.WriteString("\nYou work on the user's own computers through Kong. Sessions you start keep working when the user is away.\n\n")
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
