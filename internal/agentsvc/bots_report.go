//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// maxBotLatestTextRunes caps the latest message the roster shows.
const maxBotLatestTextRunes = 200

// botActivity is what the roster shows of a bot's chat: its latest message
// and what the user has not read.
type botActivity struct {
	Text     string `json:"text,omitempty"`
	AtMs     int64  `json:"at_ms,omitempty"`
	Unread   int    `json:"unread,omitempty"`
	NeedsYou bool   `json:"needs_you,omitempty"` // an unread message waits for the user
	// WroteAtMs is when the user last wrote to the bot. What it asked before
	// that keeps its card, but the bot no longer waits for it.
	WroteAtMs int64 `json:"wrote_at_ms,omitempty"`
	// SpokeAtMs is when it last wrote of its own accord.
	SpokeAtMs int64 `json:"spoke_at_ms,omitempty"`
}

// BotReportOwnsUnread reports whether a settling turn leaves the chat's unread
// state to its report. An automated turn of a bot chat does: its settlement
// never touches unread, and noteBotMessage raises it unless the turn ended
// quietly. The hello is a plain message and raises unread like a reply.
func BotReportOwnsUnread(sess agentproto.Session, origin string) bool {
	return botTurnKeepsUnread(sess, origin) && origin != TurnOriginHello
}

// handleBotTurnSettled runs once for every settled turn. A turn in a session
// bots watch has the engine look soon. For a session that belongs to a bot it
// counts usage, and for a turn of the bot's chat it ends the routine runs the
// turn carried and records what the turn said.
func (s *Service) handleBotTurnSettled(sessionID string, outcome TurnOutcome) {
	if s == nil || s.bots == nil {
		return
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return
	}
	if botWatchesSession(sess) {
		s.noteBotSessionChange()
	}
	if sess.BotID == "" {
		return
	}
	if outcome.Status != "interrupted" && !s.hasActiveOrStartingTurn(sess.ID) {
		s.startAllowed(sess.ID)
	}
	if sess.BotHost != "" {
		s.noteOwner(sess.BotHost, agentproto.PeerNoteTurnEnded, agentproto.TurnEnded{SessionID: sess.ID, BotID: sess.BotID, TurnID: outcome.TurnID, Status: outcome.Status, Tokens: outcome.TokensUsed, Use: outcome.Use})
		return
	}
	b, ok := s.Bot(sess.BotID)
	if !ok {
		return
	}
	s.countBotTurn(b, sess, outcome)
	if !sess.IsBotChat() {
		return
	}
	s.noteBotTurnEnded(sess.ID, outcome.TurnID)
	if s.noteTalkerTurn(sess, outcome) {
		// Once what the turn said is kept: a conversation that ends here for
		// its size is summed up with its last reply.
		defer s.renewBotConv(b, "size")
	}
	s.forgetTurnReads(sess.ID)
	aloud := s.takeBotAloud(sess.ID)
	said := firstNonEmptyString(outcome.AssistantItemText, outcome.AssistantText, aloud)
	speak := func(text string) {
		if aloud == "" && outcome.Status == "completed" {
			s.speakBotMessage(b, sess, outcome.TurnID, text)
		}
	}
	s.dropBotAsides(sess.ID)
	if outcome.Status == "interrupted" {
		s.noteHeldTurnStopped(sess.ID, outcome.TurnID)
	}
	again := s.repeatsItself(sess.ID, said)
	s.noteBotTalk(sess.ID, b.Name, said)
	switch outcome.Origin {
	case "", TurnOriginUser:
		if !again {
			speak(said)
		}
		s.keepBotTalk(b.ID, "", said)
		s.keepBotPromise(b, sess, outcome, said)
		s.noteBotMessage(b, botMessageNote{
			text: firstNonEmptyString(said, firstLine(outcome.ErrorText)),
			// The user stopped the turn, so they know.
			tell: outcome.Status != "interrupted",
		})
		if outcome.Status == "completed" {
			s.sayAfterAnswer(b)
		}
		return
	case TurnOriginHello:
		speak(said)
		s.keepBotTalk(b.ID, "", said)
		s.noteBotMessage(b, botMessageNote{text: said, tell: true})
		if outcome.Status == "completed" && s.countBotOffers(b.ID) == 0 && len(s.botRoutines(b.ID)) == 0 {
			s.suggestMorningBrief(b)
		}
		return
	}
	r, decided := botReportFromOutcome(outcome, said)
	if again && r.Status == agentproto.BotReportMessage && r.Text == "" {
		r.Status = agentproto.BotReportQuiet
	}
	if decided && askedToDecide(outcome) {
		s.undecidedNoMore(b.ID, outcome.Refs)
	}
	switch {
	case decided || r.Status == agentproto.BotReportQuiet || !unaskedOrigin(outcome.Origin),
		outcome.steeredBy == TurnOriginUser, slices.Contains(outcome.Refs, checkInAsked): // the user waits for what it says
	case askedToDecide(outcome):
		r.Status = agentproto.BotReportQuiet // asked once, and it stays unsaid
	case outcome.Status == "completed":
		// It wrote something and decided nothing: it is asked once, and the
		// user hears only what it then decides.
		r.Status = agentproto.BotReportQuiet
		s.askToDecide(b, sess, said)
	}
	s.logBotTurn(b.ID, outcome, r, said)
	detail := &agentproto.BotEventDetail{BotID: b.ID, Status: r.Status, Text: r.Text}
	s.EmitSchedulerEvent(b.ChatSessionID, agentproto.SchedulerEventMeta{
		Module:       agentproto.SchedulerModuleBot,
		EventKind:    agentproto.BotEventReport,
		Title:        firstLine(firstNonEmptyString(r.Text, said)),
		TargetTurnID: outcome.TurnID,
		CreatedAtMs:  s.currentTime().UnixMilli(),
		Bot:          detail,
	})
	if decided || r.Status == agentproto.BotReportQuiet {
		// What it decided to say went out with its say call already.
		s.notifyBotsChanged()
		return
	}
	speak(firstNonEmptyString(r.Text, said))
	s.keepBotTalk(b.ID, "", firstNonEmptyString(r.Text, said))
	s.noteBotMessage(b, botMessageNote{
		text: firstNonEmptyString(r.Text, said, firstLine(outcome.ErrorText)),
		// A run the user stopped needs no unread mark to tell them.
		unread:   outcome.Status != "interrupted",
		tell:     outcome.Status != "interrupted",
		needsYou: r.Status == agentproto.BotReportNeedsYou,
		own:      unaskedOrigin(outcome.Origin) || outcome.Origin == TurnOriginFollowUp || outcome.Origin == TurnOriginWorkDone,
	})
}

// botReportFromOutcome says what an automated turn of a bot's chat comes to.
// A turn in which the bot called say decided itself what the user hears, and
// nothing else of it is shown: decided reports that. A turn that ended
// without one has its last message, said, as what it comes to: the caller
// shows it when the user asked for the turn, and otherwise has the bot decide.
// One that only says there is nothing to say is quiet, and so is a check-in
// that failed, which the user never asked for.
func botReportFromOutcome(outcome TurnOutcome, said string) (r agentproto.BotReport, decided bool) {
	if strings.TrimSpace(outcome.ControlSignal) == agentproto.CtrlMCPToolBotSay {
		var say agentproto.BotSay
		_ = json.Unmarshal(outcome.ControlPayload, &say)
		r = agentproto.BotReport{Status: agentproto.BotReportQuiet}
		if say.Decision == agentproto.BotSayNow {
			r = agentproto.BotReport{Status: agentproto.BotReportMessage, Text: strings.TrimSpace(say.Text)}
			if say.NeedsYou {
				r.Status = agentproto.BotReportNeedsYou
			}
		}
		return r, true
	}
	completed := outcome.Status == "completed"
	if completed && botpersona.IsQuietReply(said) || !completed && outcome.Origin == TurnOriginCheckIn {
		return agentproto.BotReport{Status: agentproto.BotReportQuiet}, false
	}
	return agentproto.BotReport{Status: agentproto.BotReportMessage}, false
}

// botMessageNote is what noteBotMessage records of a message.
type botMessageNote struct {
	text     string
	unread   bool // mark the chat unread, when the turn's end does not
	tell     bool // notify the user
	needsYou bool
	own      bool // the bot thought of it, not the user
}

// noteBotMessage records the bot's latest message for the roster, marks the
// chat unread and notifies the user when asked, and broadcasts.
func (s *Service) noteBotMessage(b agentproto.Bot, n botMessageNote) {
	n.text = plainWords(n.text)
	nowMs := s.currentTime().UnixMilli()
	chat, _, _ := s.store.FindSession(b.ChatSessionID)
	m := s.bots
	m.mu.Lock()
	if m.bots[b.ID] == nil {
		m.mu.Unlock()
		return
	}
	if m.meta.Activity == nil {
		m.meta.Activity = map[string]*botActivity{}
	}
	a := m.meta.Activity[b.ID]
	if a == nil {
		a = &botActivity{}
		m.meta.Activity[b.ID] = a
	}
	if !chat.HasUnread {
		a.Unread, a.NeedsYou = 0, false
	}
	if line := firstLine(n.text); line != "" {
		a.Text, a.AtMs = agentproto.TruncateRunes(line, maxBotLatestTextRunes), nowMs
	}
	if n.own {
		a.SpokeAtMs = nowMs
	}
	if n.unread {
		a.Unread++
		a.NeedsYou = a.NeedsYou || n.needsYou
	}
	s.saveBotsNoteLocked("activity")
	m.mu.Unlock()
	if n.unread {
		s.markBotChatUnread(b.ChatSessionID, "bot:"+strconv.FormatInt(nowMs, 10))
	}
	if n.tell {
		s.noticeBot(b.ID, n.text, n.needsYou)
	}
	s.notifyBotsChanged()
}

// markBotChatUnread marks the bot chat unread for a new message, as a settled
// turn marks an ordinary session.
func (s *Service) markBotChatUnread(chatID, key string) {
	nowMs := s.currentTime().UnixMilli()
	_, snap, changed, err := s.store.UpdateSessionAny(chatID, false, func(st *agentproto.Session) bool {
		if st.ArchivedAt != nil {
			return false
		}
		st.HasUnread = true
		st.LastUnreadKey = key
		if st.AckedUnreadKey == key {
			st.AckedUnreadKey = ""
		}
		if nowMs > st.UpdatedAt {
			st.UpdatedAt = nowMs
		}
		return true
	})
	if err == nil && changed {
		s.notifyIndexChanged(snap)
	}
}

// fillBotActivityLocked copies the latest message and what is unread into the
// view. What the user has read once the chat is read stops counting, and a
// request the chat waits on always counts as needing them.
func (s *Service) fillBotActivityLocked(v *agentproto.BotView, chat *agentproto.Session) {
	if a := s.bots.meta.Activity[v.ID]; a != nil {
		v.LatestText, v.LatestAtMs = a.Text, a.AtMs
		if chat != nil && chat.HasUnread {
			v.UnreadCount = a.Unread
			if a.NeedsYou {
				v.AttentionCount = 1
			}
		}
	}
	if chat == nil {
		return
	}
	if chat.HasUnread {
		v.UnreadCount = max(v.UnreadCount, 1)
	}
	v.AttentionCount += chat.PendingCount
}

func (s *Service) countBotOffers(botID string) int {
	s.bots.mu.Lock()
	defer s.bots.mu.Unlock()
	return len(s.bots.meta.Offers[botID])
}

var (
	markdownLink = regexp.MustCompile(`!?\[([^\]\n]*)\]\([^)\s]*\)`)
	markdownMark = regexp.MustCompile("[*][*]([^*\n]+)[*][*]|`([^`\n]+)`")
)

// plainWords takes the Markdown out of a message for the places that show it
// as plain text: the list of bots, and notices here and on the phone.
func plainWords(s string) string {
	return markdownMark.ReplaceAllString(markdownLink.ReplaceAllString(s, "$1"), "$1$2")
}

// firstLine returns the first non-empty line of s, trimmed.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return strings.TrimSpace(strings.TrimLeft(t, "#*-> "))
		}
	}
	return ""
}
