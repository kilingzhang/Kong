//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"kong/internal/agentproto"
	"slices"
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
	TurnID    string `json:"turn_id,omitempty"`
	Status    string `json:"status"`
	Headline  string `json:"headline"`
	AtMs      int64  `json:"at_ms"`
	RoutineID string `json:"routine_id,omitempty"`
	Read      bool   `json:"read,omitempty"`
}

type botReportInput struct {
	report       agentproto.BotReport
	turnID       string
	routineID    string
	routineTitle string
}

// RecordBotReport validates a bot_report call and records it on the caller's
// active turn; the report is written when the turn settles. A "nothing"
// report on an automated turn also keeps that turn from raising unread.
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
	if r.Status == agentproto.BotReportNothing && s.bots != nil {
		if origin := s.TurnOrigin(sessionID); origin != "" && origin != TurnOriginUser {
			if turnID := s.activeTurn(sessionID); turnID != "" {
				s.bots.mu.Lock()
				s.bots.quietTurns[sessionID] = turnID
				s.bots.mu.Unlock()
			}
		}
	}
	return nil
}

// takeBotQuietTurn reports whether turnID ended with a "nothing" report, so
// its completion leaves the chat's unread state untouched.
func (s *Service) takeBotQuietTurn(sessionID, turnID string) bool {
	if s == nil || s.bots == nil || sessionID == "" || turnID == "" {
		return false
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.quietTurns[sessionID] != turnID {
		return false
	}
	delete(m.quietTurns, sessionID)
	return true
}

// handleBotTurnSettled runs once for every settled turn of a session that
// belongs to a bot: it counts usage, and for an automated turn of the bot
// chat or a decision side chat it writes the report.
func (s *Service) handleBotTurnSettled(sessionID string, outcome TurnOutcome) {
	if s == nil || s.bots == nil {
		return
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || sess.BotID == "" {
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
	if outcome.Origin == "" || outcome.Origin == TurnOriginUser {
		s.notifyBotsChangedSoon()
		return
	}
	in := botReportInput{report: botReportFromOutcome(outcome), turnID: outcome.TurnID}
	in.routineID, in.routineTitle = s.scheduledTurnRoutine(sessionID, outcome.TurnID)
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
// report list, then broadcasts the new counts.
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
		TurnID:    in.turnID,
		Status:    r.Status,
		Headline:  r.Headline,
		AtMs:      nowMs,
		RoutineID: in.routineID,
		Read:      r.Status == agentproto.BotReportNothing,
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
	s.notifyBotsChanged()
}

// fillBotReportState computes unread, attention, and the latest headline.
// Reports count as read once the user has read the bot chat.
func (s *Service) fillBotReportState(v *agentproto.BotView, chat *agentproto.Session) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.meta.Reports[v.ID]
	chatRead := chat == nil || !chat.HasUnread
	marked := false
	for i := range list {
		r := &list[i]
		if chatRead && !r.Read {
			r.Read = true
			marked = true
		}
		if r.Status != agentproto.BotReportNothing && r.AtMs >= v.LatestReportAt {
			v.LatestHeadline, v.LatestReportAt = r.Headline, r.AtMs
		}
		if r.Read || r.Status == agentproto.BotReportNothing {
			continue
		}
		v.UnreadCount++
		if r.Status == agentproto.BotReportNeedsYou {
			v.AttentionCount++
		}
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
