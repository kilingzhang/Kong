//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"kong/internal/agentproto"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Report and usage retention.
const (
	maxBotReportRecords = 50
	botUsageKeepDays    = 14
)

// botReportRecord is what the bot list needs from one report. The report
// itself lives in the bot chat timeline as a scheduler event.
type botReportRecord struct {
	TurnID       string `json:"turn_id,omitempty"`
	Status       string `json:"status"`
	Headline     string `json:"headline"`
	AtMs         int64  `json:"at_ms"`
	RoutineID    string `json:"routine_id,omitempty"`
	RoutineTitle string `json:"routine_title,omitempty"`
	Read         bool   `json:"read,omitempty"`
}

type botReportInput struct {
	report       agentproto.BotReport
	turnID       string
	routineID    string
	routineTitle string
	raiseUnread  bool // mark the bot chat unread for the user
}

// RecordBotReport validates a bot_report call and records it on the caller's
// active turn; the report is written when the turn settles.
func (s *Service) RecordBotReport(sessionID string, args json.RawMessage) error {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	if !sess.IsBotChat() && !sess.IsBotDecisionChat() {
		return &agentproto.BotInvalidError{Field: "session", Reason: "bot_report is only for a bot's chat"}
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
// state to its report. An automated turn of a bot chat or decision side chat
// does: its settlement never touches unread, and recordBotReport raises it
// for a report that is not "nothing". Unread then follows the reports alone,
// whatever turns are queued or running behind this one. The hello is a plain
// message and raises unread like a reply.
func BotReportOwnsUnread(sess agentproto.Session, origin string) bool {
	return botTurnKeepsUnread(sess, origin) && origin != TurnOriginHello
}

// handleBotTurnSettled runs once for every settled turn. A turn in a session
// heartbeats watch asks for an early heartbeat. For a session that belongs to
// a bot it counts usage, and for an automated turn of the bot chat or a
// decision side chat it writes the report.
func (s *Service) handleBotTurnSettled(sessionID string, outcome TurnOutcome) {
	if s == nil || s.bots == nil {
		return
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return
	}
	if heartbeatWatchesSession(sess) {
		s.nudgeBotHeartbeats(sessionID)
	}
	if sess.BotID == "" {
		return
	}
	b, ok := s.Bot(sess.BotID)
	if !ok {
		return
	}
	s.addBotUsage(b.ID, outcome.TokensUsed)
	if !sess.IsBotChat() && !sess.IsBotDecisionChat() {
		return
	}
	if outcome.Origin == "" || outcome.Origin == TurnOriginUser || outcome.Origin == TurnOriginHello {
		s.notifyBotsChangedSoon()
		return
	}
	in := botReportInput{report: botReportFromOutcome(outcome), turnID: outcome.TurnID}
	in.routineID, in.routineTitle = s.scheduledTurnRoutine(sessionID, outcome.TurnID)
	// A run the user stopped needs no unread mark to tell them.
	in.raiseUnread = in.report.Status != agentproto.BotReportNothing && outcome.Status != "interrupted"
	s.recordBotReport(b, in)
}

// botReportFromOutcome reads the turn's bot_report call, or builds the
// fallback for an automated turn that ended without one.
func botReportFromOutcome(outcome TurnOutcome) agentproto.BotReport {
	if strings.TrimSpace(outcome.ControlSignal) == agentproto.CtrlMCPToolBotReport {
		var r agentproto.BotReport
		if json.Unmarshal(outcome.ControlPayload, &r) == nil {
			if norm, err := agentproto.NormalizeBotReport(r); err == nil {
				return norm
			}
		}
	}
	reason := firstLine(outcome.ErrorText)
	switch strings.TrimSpace(outcome.Status) {
	case "failed":
		if reason == "" {
			reason = "unknown error"
		}
		return agentproto.BotReport{Status: agentproto.BotReportUpdate, Headline: agentproto.TruncateRunes("Routine failed: "+reason, agentproto.MaxBotReportHeadlineRunes)}
	case "interrupted":
		if reason == "" {
			reason = "interrupted"
		}
		return agentproto.BotReport{Status: agentproto.BotReportUpdate, Headline: agentproto.TruncateRunes("Stopped: "+reason, agentproto.MaxBotReportHeadlineRunes)}
	}
	headline := firstLine(outcome.AssistantItemText)
	if headline == "" {
		headline = firstLine(outcome.AssistantText)
	}
	if headline == "" {
		headline = "Finished without a summary"
	}
	return agentproto.BotReport{Status: agentproto.BotReportUpdate, Headline: agentproto.TruncateRunes(headline, agentproto.MaxBotReportHeadlineRunes)}
}

// recordBotReport adds the report to the bot chat timeline and the bot's
// report list, marks the chat unread when asked, then broadcasts the new
// counts.
func (s *Service) recordBotReport(b agentproto.Bot, in botReportInput) {
	r := in.report
	nowMs := s.currentTime().UnixMilli()
	s.EmitSchedulerEvent(b.ChatSessionID, agentproto.SchedulerEventMeta{
		Module:       agentproto.SchedulerModuleBot,
		EventKind:    agentproto.BotEventReport,
		Title:        r.Headline,
		Detail:       r.Details,
		TargetTurnID: in.turnID,
		CreatedAtMs:  nowMs,
		Bot: &agentproto.BotEventDetail{
			BotID:        b.ID,
			Status:       r.Status,
			Headline:     r.Headline,
			Details:      r.Details,
			SessionIDs:   slices.Clone(r.SessionIDs),
			RoutineID:    in.routineID,
			RoutineTitle: in.routineTitle,
		},
	})
	rec := botReportRecord{
		TurnID:       in.turnID,
		Status:       r.Status,
		Headline:     r.Headline,
		AtMs:         nowMs,
		RoutineID:    in.routineID,
		RoutineTitle: in.routineTitle,
		Read:         r.Status == agentproto.BotReportNothing,
	}
	m := s.bots
	m.mu.Lock()
	if m.meta.Reports == nil {
		m.meta.Reports = make(map[string][]botReportRecord)
	}
	list := append(m.meta.Reports[b.ID], rec)
	if len(list) > maxBotReportRecords {
		list = slices.Clone(list[len(list)-maxBotReportRecords:])
	}
	m.meta.Reports[b.ID] = list
	if err := s.saveBotsLocked(); err != nil {
		s.diagEvent("agent", "bots.report_save_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
	}
	m.mu.Unlock()
	if in.raiseUnread {
		s.markBotChatUnread(b.ChatSessionID, "report:"+strconv.FormatInt(nowMs, 10))
	}
	s.notifyBotsChanged()
}

// markBotChatUnread marks the bot chat unread for a new report, as a settled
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

// fillBotReportState computes unread, attention, the latest report, and the
// recent reports. Reports count as read once the user has read the bot chat.
// The latest report is the newest one, except that an unread needs-you report
// stays the latest until the user reads it, so a later quiet check cannot
// hide what is waiting for them.
func (s *Service) fillBotReportState(v *agentproto.BotView, chat *agentproto.Session) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.meta.Reports[v.ID]
	chatRead := chat == nil || !chat.HasUnread
	marked := false
	var latest, waiting *botReportRecord
	for i := range list {
		r := &list[i]
		if chatRead && !r.Read {
			r.Read = true
			marked = true
		}
		if latest == nil || r.AtMs >= latest.AtMs {
			latest = r
		}
		if r.Read || r.Status == agentproto.BotReportNothing {
			continue
		}
		v.UnreadCount++
		if r.Status == agentproto.BotReportNeedsYou {
			v.AttentionCount++
			if waiting == nil || r.AtMs >= waiting.AtMs {
				waiting = r
			}
		}
	}
	if waiting != nil {
		latest = waiting
	}
	if latest != nil {
		v.LatestHeadline, v.LatestReportAt, v.LatestReportStatus = latest.Headline, latest.AtMs, latest.Status
	}
	for i := len(list) - 1; i >= 0 && len(v.RecentReports) < agentproto.MaxBotRecentReports; i-- {
		r := list[i]
		id := r.TurnID
		if id == "" {
			id = "report-" + strconv.FormatInt(r.AtMs, 10)
		}
		v.RecentReports = append(v.RecentReports, agentproto.BotReportSummary{
			ID:           id,
			Status:       r.Status,
			Headline:     r.Headline,
			RoutineTitle: r.RoutineTitle,
			TurnID:       r.TurnID,
			AtMs:         r.AtMs,
			Unread:       !r.Read && r.Status != agentproto.BotReportNothing,
		})
	}
	if chat != nil && chat.HasUnread && v.UnreadCount == 0 {
		v.UnreadCount = 1
	}
	if marked {
		if err := s.saveBotsLocked(); err != nil {
			s.diagEvent("agent", "bots.report_read_save_failed", map[string]any{"bot_id": v.ID, "error": err.Error()})
		}
	}
}

// addBotUsage adds a settled turn's tokens to today's bucket on the home
// host's calendar and drops buckets older than two weeks.
func (s *Service) addBotUsage(botID string, tokens int64) {
	if tokens <= 0 {
		return
	}
	now := s.currentTime()
	day := now.Format(time.DateOnly)
	cutoff := now.AddDate(0, 0, -botUsageKeepDays).Format(time.DateOnly)
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.bots[botID]; !ok {
		return
	}
	if m.meta.Usage == nil {
		m.meta.Usage = make(map[string]map[string]int64)
	}
	days := m.meta.Usage[botID]
	if days == nil {
		days = make(map[string]int64)
		m.meta.Usage[botID] = days
	}
	days[day] += tokens
	for d := range days {
		if d < cutoff {
			delete(days, d)
		}
	}
	if err := s.saveBotsLocked(); err != nil {
		s.diagEvent("agent", "bots.usage_save_failed", map[string]any{"bot_id": botID, "error": err.Error()})
	}
}

// botUsage7d sums the last seven daily buckets, today included.
func (s *Service) botUsage7d(botID string) int64 {
	now := s.currentTime()
	cutoff := now.AddDate(0, 0, -6).Format(time.DateOnly)
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	var total int64
	for d, n := range m.meta.Usage[botID] {
		if d >= cutoff {
			total += n
		}
	}
	return total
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
