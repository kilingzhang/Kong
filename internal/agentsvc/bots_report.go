//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// botUsageKeepDays is how long usage is kept.
const botUsageKeepDays = 31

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

// RecordBotReport validates a bot_report call and records it on the caller's
// active turn; it takes effect when the turn settles.
func (s *Service) RecordBotReport(sessionID string, args json.RawMessage) error {
	if _, err := s.botOfChat(sessionID, "bot_report"); err != nil {
		return err
	}
	var r agentproto.BotReport
	if err := json.Unmarshal(args, &r); err != nil {
		return &agentproto.BotInvalidError{Field: "report", Reason: err.Error()}
	}
	r, err := agentproto.NormalizeBotReport(r)
	if err != nil {
		return &agentproto.BotInvalidError{Field: "report", Reason: err.Error()}
	}
	raw, _ := json.Marshal(r)
	s.RecordControlSignal(sessionID, agentproto.CtrlMCPToolBotReport, raw)
	return nil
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
		s.noteOwner(sess.BotHost, agentproto.PeerNoteTurnEnded, agentproto.TurnEnded{SessionID: sess.ID, BotID: sess.BotID, TurnID: outcome.TurnID, Status: outcome.Status, Tokens: outcome.TokensUsed})
		return
	}
	b, ok := s.Bot(sess.BotID)
	if !ok {
		return
	}
	s.addBotUsage(b.ID, botUsageSource(sess, outcome.Origin), outcome.TokensUsed)
	if !sess.IsBotChat() {
		return
	}
	s.noteBotTurnEnded(sess.ID, outcome.TurnID)
	routineID, routineName := "", ""
	if len(outcome.Refs) > 0 {
		routineID, routineName = s.botRoutineOfRun(outcome.Refs[0])
		status, errText := agentproto.BotRunSucceeded, ""
		if outcome.Status != "completed" {
			status = agentproto.BotRunFailed
			errText = firstNonEmptyString(firstLine(outcome.ErrorText), agentproto.BotRunErrStopped)
		}
		s.finishBotRuns(outcome.Refs, status, errText, outcome.TurnID)
	}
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
	r := botReportFromOutcome(outcome, said)
	if again && r.Status == agentproto.BotReportMessage && r.Text == "" {
		r.Status = agentproto.BotReportQuiet
	}
	s.logBotTurn(b.ID, outcome, r, routineID, routineName, said)
	s.EmitSchedulerEvent(b.ChatSessionID, agentproto.SchedulerEventMeta{
		Module:       agentproto.SchedulerModuleBot,
		EventKind:    agentproto.BotEventReport,
		Title:        firstLine(firstNonEmptyString(r.Text, said)),
		TargetTurnID: outcome.TurnID,
		CreatedAtMs:  s.currentTime().UnixMilli(),
		Bot:          &agentproto.BotEventDetail{BotID: b.ID, Status: r.Status, Text: r.Text, RoutineID: routineID, RoutineName: routineName},
	})
	if r.Status == agentproto.BotReportQuiet {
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
		own:      outcome.Origin == TurnOriginCheckIn || outcome.Origin == TurnOriginFollowUp,
	})
}

// botReportFromOutcome reads the turn's bot_report call. A turn that ended
// without one shows its last message, said. One that only says that there is
// nothing to say is quiet, and so is a check-in that failed, which the user
// never asked for.
func botReportFromOutcome(outcome TurnOutcome, said string) agentproto.BotReport {
	if strings.TrimSpace(outcome.ControlSignal) == agentproto.CtrlMCPToolBotReport {
		var r agentproto.BotReport
		if json.Unmarshal(outcome.ControlPayload, &r) == nil {
			if norm, err := agentproto.NormalizeBotReport(r); err == nil {
				if norm.Text == "" && norm.Status == agentproto.BotReportMessage && botpersona.IsQuietReply(said) {
					norm.Status = agentproto.BotReportQuiet
				}
				return norm
			}
		}
	}
	completed := outcome.Status == "completed"
	if completed && botpersona.IsQuietReply(said) || !completed && outcome.Origin == TurnOriginCheckIn {
		return agentproto.BotReport{Status: agentproto.BotReportQuiet}
	}
	return agentproto.BotReport{Status: agentproto.BotReportMessage}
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

// botUsageSource says what a bot's turn counts under.
func botUsageSource(sess agentproto.Session, origin string) string {
	switch {
	case !sess.IsBotChat():
		return agentproto.BotUsageWork
	case origin == TurnOriginCheckIn:
		return agentproto.BotUsageCheckIn
	case origin == TurnOriginRoutine:
		return agentproto.BotUsageRoutine
	}
	return agentproto.BotUsageChat
}

// addBotUsage adds a settled turn's tokens to today's count and drops old days.
func (s *Service) addBotUsage(botID, source string, tokens int64) {
	if tokens <= 0 {
		return
	}
	now := s.botNow()
	day := now.Format(time.DateOnly)
	cutoff := now.AddDate(0, 0, -botUsageKeepDays).Format(time.DateOnly)
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.bots[botID] == nil {
		return
	}
	if m.meta.Usage == nil {
		m.meta.Usage = map[string]map[string]map[string]int64{}
	}
	days := m.meta.Usage[botID]
	if days == nil {
		days = map[string]map[string]int64{}
		m.meta.Usage[botID] = days
	}
	if days[day] == nil {
		days[day] = map[string]int64{}
	}
	days[day][source] += tokens
	for d := range days {
		if d < cutoff {
			delete(days, d)
		}
	}
	s.saveBotsNoteLocked("usage")
}

// BotUsage returns the tokens each bot used from each source, day by day.
func (s *Service) BotUsage(in agentproto.BotUsageInput) agentproto.BotUsageResult {
	days := in.Days
	if days <= 0 {
		days = 7
	}
	days = min(days, botUsageKeepDays-1)
	now := s.botNow()
	out := agentproto.BotUsageResult{Rows: []agentproto.BotUsageRow{}}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := days - 1; i >= 0; i-- {
		day := now.AddDate(0, 0, -i).Format(time.DateOnly)
		out.Days = append(out.Days, day)
		for botID, byDay := range m.meta.Usage {
			for source, tokens := range byDay[day] {
				out.Rows = append(out.Rows, agentproto.BotUsageRow{Day: day, BotID: botID, Source: source, Tokens: tokens})
			}
		}
	}
	sortBotUsage(out.Rows)
	return out
}

func sortBotUsage(rows []agentproto.BotUsageRow) {
	slices.SortFunc(rows, func(a, b agentproto.BotUsageRow) int {
		return cmp.Or(cmp.Compare(a.Day, b.Day), cmp.Compare(a.BotID, b.BotID), cmp.Compare(a.Source, b.Source))
	})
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
