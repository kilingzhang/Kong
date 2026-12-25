//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// The Today page: what waits for the user, and what came of everything a bot
// did on its own, one row for each run. Alma's personal/today.go, read from a
// log of the bot's own turns instead of its runs.

// maxBotTodayText caps the line of a row.
const maxBotTodayText = 200

// logBotTurn records a turn nobody asked for.
func (s *Service) logBotTurn(botID string, outcome TurnOutcome, r agentproto.BotReport, routineID, routineName, said string) {
	row := kongdb.BotLogRow{
		BotID: botID, Kind: agentproto.BotTodayWork, Status: r.Status, Title: routineName,
		Text: gist(firstNonEmptyString(r.Text, said), routineName), TurnID: outcome.TurnID, RoutineID: routineID,
	}
	switch outcome.Origin {
	case TurnOriginRoutine:
		row.Kind = agentproto.BotTodayRoutine
	case TurnOriginCheckIn:
		row.Kind = agentproto.BotTodayCheckIn
	}
	if outcome.Status == "failed" {
		row.Status, row.Text = agentproto.BotTodayFailed, gist(outcome.ErrorText, "")
	}
	s.addBotLog(row)
}

func (s *Service) addBotLog(row kongdb.BotLogRow) {
	if s.db == nil {
		return
	}
	now := s.currentTime()
	row.AtMs = now.UnixMilli()
	if err := s.db.AddBotLog(row, now.AddDate(0, 0, -agentproto.MaxBotTodayDays).UnixMilli()); err != nil {
		s.diagEvent("agent", "bots.log_failed", map[string]any{"bot_id": row.BotID, "error": err.Error()})
	}
}

// gist is the first line of a text that says something: past a heading that
// only repeats skip, and past a lead-in that ends in a colon.
func gist(text, skip string) string {
	first := ""
	for line := range strings.Lines(plainWords(text)) {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#*-> "))
		if line == "" || skip != "" && strings.EqualFold(line, skip) || strings.Trim(line, "-|: `") == "" {
			continue
		}
		if !strings.HasSuffix(line, ":") && !strings.HasSuffix(line, "：") {
			return agentproto.TruncateRunes(line, maxBotTodayText)
		}
		first = cmp.Or(first, strings.TrimRight(line, ":："))
	}
	return agentproto.TruncateRunes(first, maxBotTodayText)
}

// BotToday puts together a bot's Today page.
func (s *Service) BotToday(in agentproto.BotTodayInput) (agentproto.BotTodayResult, error) {
	var out agentproto.BotTodayResult
	b, ok := s.Bot(strings.TrimSpace(in.ID))
	if !ok {
		return out, agentproto.ErrBotNotFound
	}
	now := s.botNow()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	from := day.AddDate(0, 0, 1-min(max(in.Days, 1), agentproto.MaxBotTodayDays))
	rows, err := s.db.ListBotLog(b.ID, from.UnixMilli(), day.AddDate(0, 0, 1).UnixMilli())
	if err != nil {
		return out, err
	}
	out.Waiting = s.botCardsWaiting(b, now)
	s.bots.mu.Lock()
	var wrote int64
	if a := s.bots.meta.Activity[b.ID]; a != nil {
		wrote = a.WroteAtMs
	}
	s.bots.mu.Unlock()
	for _, r := range rows {
		row := agentproto.BotTodayRow{Kind: r.Kind, Status: r.Status, Title: r.Title, Text: r.Text, AtMs: r.AtMs, TurnID: r.TurnID, RoutineID: r.RoutineID}
		switch {
		case r.Status == agentproto.BotReportQuiet:
			out.Quiet = append(out.Quiet, row)
		case r.AtMs > wrote && (r.Status == agentproto.BotReportNeedsYou || r.Status == agentproto.BotTodayFailed):
			out.Waiting = append(out.Waiting, row)
		default:
			out.Done = append(out.Done, row)
		}
	}
	if b.Primary {
		for _, sess := range s.watchedSessions() {
			if sess.PendingCount > 0 {
				out.Waiting = append(out.Waiting, agentproto.BotTodayRow{
					Kind: agentproto.BotTodaySession, Status: agentproto.BotReportNeedsYou, Title: strings.TrimSpace(sess.Title),
					Text: gist(pendingSubject(sess.TopPending), ""), AtMs: sess.UpdatedAt, SessionID: sess.ID,
				})
			}
		}
	}
	slices.SortStableFunc(out.Waiting, func(a, b agentproto.BotTodayRow) int { return cmp.Compare(b.AtMs, a.AtMs) })
	for _, sess := range s.store.Snapshot().Sessions {
		if sess.BotID == b.ID && sess.IsBotWork() && sess.ArchivedAt == nil && sess.HasActiveWork() {
			out.Running++
		}
	}
	for _, sess := range s.workElsewhere(b.ID) {
		if sess.ArchivedAt == nil && sess.HasActiveWork() {
			out.Running++
		}
	}
	return out, nil
}

// botCardsWaiting lists the cards in a bot's chat that wait for the user.
func (s *Service) botCardsWaiting(b agentproto.Bot, now time.Time) []agentproto.BotTodayRow {
	since := now.Add(-botWaitKeep).UnixMilli()
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []agentproto.BotTodayRow
	card := func(title, text string, atMs int64) {
		out = append(out, agentproto.BotTodayRow{Kind: agentproto.BotTodayCard, Status: agentproto.BotReportNeedsYou, Title: title, Text: gist(text, title), AtMs: atMs})
	}
	for _, a := range m.meta.Asks {
		if a.BotID == b.ID && a.open() {
			card("", a.text(), a.Req.CreatedAt)
		}
	}
	for _, d := range m.meta.Drafts[b.ID] {
		if d.Draft.State == agentproto.BotDraftOpen {
			card(d.Draft.Subject, d.Draft.Body, d.CreatedAtMs)
		}
	}
	for _, h := range m.meta.Handovers {
		if h.BotID == b.ID && h.State == agentproto.BotAskOpen && h.CreatedAtMs >= since {
			card(h.Site, h.Reason, h.CreatedAtMs)
		}
	}
	for _, w := range m.meta.AppWaits {
		if w.BotID == b.ID && w.AtMs >= since {
			card(w.Name, "", w.AtMs)
		}
	}
	for _, a := range m.meta.SecretAsks[b.ID] {
		if !a.Saved && a.CreatedAtMs >= since {
			card(a.Name, a.Description, a.CreatedAtMs)
		}
	}
	for _, a := range m.meta.DeviceAsks {
		if a.BotID == b.ID && a.CreatedAtMs >= since {
			card(a.App, a.Device, a.CreatedAtMs)
		}
	}
	return out
}
