//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
	"kong/internal/kongdb"
	"kong/locales"
)

// A bot speaks of its own accord through one tool, say: not at all, now, or
// at a better moment. Kong keeps every such decision, holds what is for
// later, and gives a message back to its author when the user got to its
// subject first. Kong never drops one itself (docs/specs/bot-runtime.md,
// section 9).

const (
	botSayingsKept = 90 * 24 * time.Hour
	// botSayingHeldFor is how long a message waits for its moment before it
	// goes back to the bot, which then decides anew.
	botSayingHeldFor = 24 * time.Hour
	// botHelperHearsFor is how long a helper can still be told something.
	botHelperHearsFor = 24 * time.Hour
	maxHeldSayings    = 200
	// sayingID is what the ID of a saying begins with.
	sayingID = "say"
)

// botSaying is what a row of bot_sayings holds besides its columns.
type botSaying struct {
	Decision string `json:"decision"`
	Text     string `json:"text,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Moment   string `json:"moment,omitempty"`
	DueMs    int64  `json:"due_ms,omitempty"`
	NeedsYou bool   `json:"needs_you,omitempty"`
	// SessionID is the session that decided: the bot's chat, or a helper.
	SessionID string `json:"session_id,omitempty"`
	// Helper names the helper's work, for the user.
	Helper    string `json:"helper,omitempty"`
	RoutineID string `json:"routine_id,omitempty"`
	// For is what the user cares about that the bot's own work was for.
	For    string `json:"for,omitempty"`
	SaidMs int64  `json:"said_ms,omitempty"`
	// Taken is how the user took it, one of the BotTaken values.
	Taken   string `json:"taken,omitempty"`
	TakenMs int64  `json:"taken_ms,omitempty"`
	// Back says why it went back to its author instead of to the user.
	Back string `json:"back,omitempty"`
}

func (s *Service) putBotSaying(row kongdb.BotSayingRow, data botSaying) {
	if s.db == nil {
		return
	}
	raw, _ := json.Marshal(data)
	row.DataJSON = string(raw)
	if err := s.db.PutBotSaying(row, s.currentTime().Add(-botSayingsKept).UnixMilli()); err != nil {
		s.diagEvent("agent", "bots.saying_save_failed", map[string]any{"bot_id": row.BotID, "error": err.Error()})
	}
}

func readBotSaying(row kongdb.BotSayingRow) botSaying {
	var data botSaying
	_ = json.Unmarshal([]byte(row.DataJSON), &data)
	return data
}

// HandleBotSay runs a say tool call of a bot's chat or of one of its helpers.
func (s *Service) HandleBotSay(ctx context.Context, sessionID string, args json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfSession(ctx, sessionID, agentproto.CtrlMCPToolBotSay)
	if err != nil {
		return nil, err
	}
	sess, _ := s.botSession(ctx, sessionID)
	var in agentproto.BotSay
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "say", Reason: err.Error()}
	}
	say, dueMs, err := agentproto.NormalizeBotSay(in, s.botNow())
	if err != nil {
		return nil, &agentproto.BotInvalidError{Field: "say", Reason: err.Error()}
	}
	var own agentproto.OwnWork
	if sess.Helper != nil && sess.Helper.WorkID != "" {
		if own, err = s.mayTellOwnWork(sess.Helper.WorkID, say.Decision); err != nil {
			return nil, err
		}
	}
	now := s.currentTime().UnixMilli()
	row := kongdb.BotSayingRow{ID: newID(sayingID), BotID: b.ID, AtMs: now, Subject: say.Subject}
	data := botSaying{Decision: say.Decision, Text: say.Text, Reason: say.Reason, Moment: say.Moment, DueMs: dueMs, NeedsYou: say.NeedsYou, SessionID: sess.ID, For: own.For}
	if sess.Helper != nil {
		data.Helper, data.RoutineID = firstNonEmptyString(sess.Helper.About, sess.Title), sess.Helper.RoutineID
	}
	s.noteSaid(sess, args, say.Decision)
	if own.ID != "" && say.Decision != agentproto.BotSayNothing {
		defer s.changeOwnWork(own.ID, func(w *agentproto.OwnWork) bool { w.Saying, w.How = row.ID, ""; return true })
	}
	out := map[string]any{"ok": true, "id": row.ID}
	switch say.Decision {
	case agentproto.BotSayNothing:
		row.State = agentproto.BotSayingUnsaid
		s.putBotSaying(row, data)
	case agentproto.BotSayLater:
		if s.countHeldSayings(b.ID) >= maxHeldSayings {
			return nil, &agentproto.BotInvalidError{Field: "say", Reason: "too much is waiting for a later moment already. Say it now, or nothing"}
		}
		row.State = agentproto.BotSayingHeld
		s.putBotSaying(row, data)
		out["held"] = true
		s.wakeBotEngine()
	default:
		s.speakSaying(b, row, data)
		out["said"] = true
	}
	s.notifyBotsChanged()
	return json.Marshal(out)
}

// noteSaid records that a session decided itself what the user hears: an
// automated turn of the chat then shows nothing else, and neither does a
// helper nobody waits for.
func (s *Service) noteSaid(sess agentproto.Session, args json.RawMessage, decision string) {
	if sess.IsBotChat() {
		s.RecordControlSignal(sess.ID, agentproto.CtrlMCPToolBotSay, args)
		return
	}
	m := s.bots
	m.mu.Lock()
	if job := m.meta.Jobs[sess.ID]; job != nil {
		job.Said = true
		job.Spoke = job.Spoke || decision == agentproto.BotSayNow
		s.saveBotsNoteLocked("job")
	}
	m.mu.Unlock()
}

func (s *Service) countHeldSayings(botID string) int {
	if s.db == nil {
		return 0
	}
	rows, _ := s.db.ListBotSayings(botID, agentproto.BotSayingHeld, 0, maxHeldSayings+1)
	return len(rows)
}

// speakSaying posts what a bot has to say in its chat, as its own message.
func (s *Service) speakSaying(b agentproto.Bot, row kongdb.BotSayingRow, data botSaying) {
	row.State, data.SaidMs = agentproto.BotSayingSaid, s.currentTime().UnixMilli()
	s.putBotSaying(row, data)
	s.queueBotPost(b, botPost{BotID: b.ID, SessionID: data.SessionID, Title: data.Helper, Status: botPostSaid, Text: data.Text, NeedsYou: data.NeedsYou, Saying: row.ID, Why: shownReason(b, data.Reason), For: data.For, RoutineID: data.RoutineID})
}

// reasonEndedWith is the reason Kong records when work a bot began itself
// ended with a text and no decision: a helper that answers nobody, or a turn
// of the chat nobody asked for. Whoever wrote it is asked once to decide.
// Without a decision nothing is sent, since such a text is as often a thought,
// a half page, or "nothing to say" as it is a message; it stays on record.
const reasonEndedWith = "Its own work ended with this, and it decided nothing."

// reasonTested is the reason for what a run says that the user started to try
// a routine.
const reasonTested = "The user tested the routine."

// shownReason is a reason as the user reads it: Kong's own in their language,
// the bot's as it wrote it.
func shownReason(b agentproto.Bot, reason string) string {
	switch reason {
	case reasonEndedWith:
		return locales.In(b.Language).BotsWhyEndedWith()
	case reasonTested:
		return locales.In(b.Language).BotsWhyTested()
	}
	return reason
}

// keepUndecided records a text that work nobody asked for ended with, and that
// was not sent. It returns the record's ID.
func (s *Service) keepUndecided(b agentproto.Bot, data botSaying) string {
	row := kongdb.BotSayingRow{ID: newID(sayingID), BotID: b.ID, AtMs: s.currentTime().UnixMilli(), State: agentproto.BotSayingUnsaid}
	data.Decision, data.Reason = agentproto.BotSayNothing, reasonEndedWith
	s.putBotSaying(row, data)
	return row.ID
}

// askToDecide has the bot's chat decide once what the user hears of the text a
// turn nobody asked for ended with. The turn that asks carries the record's
// ID, which is how its end is known for the last word (askedToDecide).
func (s *Service) askToDecide(b agentproto.Bot, sess agentproto.Session, text string) {
	id := s.keepUndecided(b, botSaying{Text: text, SessionID: sess.ID})
	if !s.startBotTalk() {
		return
	}
	go func() {
		defer s.bots.wg.Done()
		_ = s.wakeBotAbout(b, wakeUndecided, id, fmt.Sprintf(botpersona.Undecided, text))
	}()
}

// undecidedNoMore marks the texts a bot has now decided about: what it decided
// is on record itself.
func (s *Service) undecidedNoMore(botID string, ids []string) {
	if s.db == nil {
		return
	}
	rows, _ := s.db.ListBotSayings(botID, agentproto.BotSayingUnsaid, 0, 100)
	for _, row := range rows {
		if slices.Contains(ids, row.ID) {
			data := readBotSaying(row)
			row.State, data.Back = agentproto.BotSayingBack, "Kong asked it to decide, and it did."
			s.putBotSaying(row, data)
		}
	}
}

// askedToDecide reports a turn in which the bot was asked to decide about a
// text it had ended an earlier turn with. It is not asked a second time.
func askedToDecide(outcome TurnOutcome) bool {
	return slices.ContainsFunc(outcome.Refs, func(ref string) bool { return strings.HasPrefix(ref, sayingID+"-") })
}

// sendDueSayings looks whether the moment of anything held has come, and
// returns how long until it is worth looking again.
func (s *Service) sendDueSayings() time.Duration {
	if s.db == nil {
		return botEngineMaxSleep
	}
	now := s.currentTime()
	next := botEngineMaxSleep
	for _, b := range s.Bots() {
		rows, err := s.db.ListBotSayings(b.ID, agentproto.BotSayingHeld, 0, maxHeldSayings)
		if err != nil || len(rows) == 0 {
			continue
		}
		for _, row := range rows {
			data := readBotSaying(row)
			// The moment comes first and what the user did after it: somebody
			// who deals with the subject and then leaves is not told of it.
			due := data.DueMs > 0 && now.UnixMilli() >= data.DueMs ||
				data.DueMs == 0 && data.Moment != agentproto.BotMomentCheckIn && s.momentIsNow(data.Moment, now)
			switch {
			case s.returnIfSeen(b, row, data):
			case due:
				s.speakSaying(b, row, data)
			case now.UnixMilli()-row.AtMs > botSayingHeldFor.Milliseconds() && data.DueMs == 0:
				s.returnSaying(b, row, data, "Its moment did not come within a day.")
			case data.DueMs > 0:
				next = min(next, time.Duration(data.DueMs-now.UnixMilli())*time.Millisecond)
			default:
				next = min(next, botMomentLook)
			}
		}
	}
	return max(next, time.Second)
}

// botMomentLook is how often Kong looks whether a moment has come.
const botMomentLook = 20 * time.Second

// returnIfSeen gives a held message back to its author when the user got to
// its subject after the bot decided. It reports whether it did.
func (s *Service) returnIfSeen(b agentproto.Bot, row kongdb.BotSayingRow, data botSaying) bool {
	if row.Subject == "" || s.db == nil {
		return false
	}
	traces, _ := s.db.ListUserTraces([]string{row.Subject}, row.AtMs+1, 5)
	if len(traces) == 0 {
		return false
	}
	s.returnSaying(b, row, data, "Since you decided, the user got there themselves:\n"+strings.Join(s.traceLines(traces), "\n"))
	return true
}

// returnSaying hands a message back to the session that wanted to say it: a
// helper while it is fresh, the bot's chat otherwise. They decide anew.
func (s *Service) returnSaying(b agentproto.Bot, row kongdb.BotSayingRow, data botSaying, why string) {
	row.State, data.Back = agentproto.BotSayingBack, why
	s.putBotSaying(row, data)
	body := fmt.Sprintf("This is Kong, not the user. You wanted to tell them this later, and it was not sent:\n\n%s\n\n%s\n\nDecide anew with say: nothing, now, or later, with what you know now.", data.Text, why)
	fresh := s.currentTime().UnixMilli()-row.AtMs <= botHelperHearsFor.Milliseconds()
	if data.SessionID != "" && data.SessionID != b.ChatSessionID && fresh && s.tellBotHelper(data.SessionID, body) == nil {
		return
	}
	_ = s.wakeBot(b, wakeCameBack, body)
}

// heldForCheckIn lists what a bot kept for its next check-in, and marks it as
// handed back: the check-in decides what to say.
func (s *Service) heldForCheckIn(b agentproto.Bot) []string {
	if s.db == nil {
		return nil
	}
	rows, _ := s.db.ListBotSayings(b.ID, agentproto.BotSayingHeld, 0, maxHeldSayings)
	var lines []string
	for _, row := range rows {
		data := readBotSaying(row)
		if data.Moment != agentproto.BotMomentCheckIn || data.DueMs != 0 {
			continue
		}
		if s.returnIfSeen(b, row, data) {
			continue
		}
		row.State, data.Back = agentproto.BotSayingBack, "Given to the check-in."
		s.putBotSaying(row, data)
		lines = append(lines, "- "+strings.ReplaceAll(data.Text, "\n", " "))
	}
	return lines
}

// goesAfterAnswer reports whether a held message goes out right after the
// bot's next answer to the user. Whoever writes to a bot has the break it waits
// for. What the bot put off since they wrote waits for the next one: it had
// the choice to say it in that answer.
func (s *Service) goesAfterAnswer(b agentproto.Bot, row kongdb.BotSayingRow, data botSaying) bool {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.meta.Activity[b.ID]
	return data.DueMs == 0 && data.Moment == agentproto.BotMomentBreak && a != nil && row.AtMs < a.WroteAtMs
}

// sayAfterAnswer sends what a bot held until a break, once it answered the
// user.
func (s *Service) sayAfterAnswer(b agentproto.Bot) {
	if s.db == nil {
		return
	}
	rows, _ := s.db.ListBotSayings(b.ID, agentproto.BotSayingHeld, 0, maxHeldSayings)
	for _, row := range rows {
		if data := readBotSaying(row); s.goesAfterAnswer(b, row, data) && !s.returnIfSeen(b, row, data) {
			s.speakSaying(b, row, data)
		}
	}
}

// momentIsNow reports whether a moment a message waits for has come. No model
// is asked: it follows from what the apps report about the user.
func (s *Service) momentIsNow(moment string, now time.Time) bool {
	sit := s.userSituation(now)
	switch moment {
	case agentproto.BotMomentAway:
		return sit.Away
	case agentproto.BotMomentBreak:
		// Somebody has to be there to take the break. On the phone, Kong in
		// front is one: they are not in the middle of work.
		return sit.Break || sit.Phone
	}
	return false
}

// BotSayings lists what a bot said, held, or left unsaid of its own accord,
// newest first, with the reason for each.
func (s *Service) BotSayings(in agentproto.BotSayingsInput) ([]agentproto.BotSayingView, error) {
	if s == nil || s.bots == nil || s.db == nil {
		return nil, nil
	}
	limit := in.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var out []agentproto.BotSayingView
	for _, b := range s.Bots() {
		if in.BotID != "" && b.ID != in.BotID {
			continue
		}
		rows, err := s.db.ListBotSayings(b.ID, in.State, in.SinceMs, limit)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			data := readBotSaying(row)
			out = append(out, agentproto.BotSayingView{
				ID: row.ID, BotID: row.BotID, AtMs: row.AtMs, State: row.State, Subject: row.Subject,
				Decision: data.Decision, Text: data.Text, Reason: shownReason(b, data.Reason), Moment: data.Moment, DueMs: data.DueMs,
				NeedsYou: data.NeedsYou, Helper: data.Helper, RoutineID: data.RoutineID, SaidMs: data.SaidMs,
				Taken: takenOrLeft(data, s.currentTime()), TakenMs: data.TakenMs, Back: data.Back,
			})
		}
	}
	slices.SortStableFunc(out, func(a, b agentproto.BotSayingView) int { return int(b.AtMs - a.AtMs) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ReactToBotSaying records what the user thought of a message a bot sent
// unasked: useful, or not needed. It becomes guidance for every bot.
func (s *Service) ReactToBotSaying(in agentproto.BotSayingReactInput) error {
	if s == nil || s.bots == nil || s.db == nil {
		return agentproto.ErrBotNotFound
	}
	if in.Taken != agentproto.BotTakenUseful && in.Taken != agentproto.BotTakenUnneeded {
		return &agentproto.BotInvalidError{Field: "taken", Reason: "useful or not_needed"}
	}
	if !s.markSayingTaken(in.BotID, in.ID, in.Taken, true) {
		return &agentproto.BotInvalidError{Field: "id", Reason: "no such message"}
	}
	s.notifyBotsChanged()
	return nil
}

// markSayingTaken records how the user took a message. What they said about
// it themselves wins over what Kong saw them do.
func (s *Service) markSayingTaken(botID, id, taken string, said bool) bool {
	rows, _ := s.db.ListBotSayings(botID, "", 0, 500)
	for _, row := range rows {
		if row.ID != id {
			continue
		}
		data := readBotSaying(row)
		explicit := data.Taken == agentproto.BotTakenUseful || data.Taken == agentproto.BotTakenUnneeded
		if explicit && !said {
			return true
		}
		data.Taken, data.TakenMs = taken, s.currentTime().UnixMilli()
		s.putBotSaying(row, data)
		return true
	}
	return false
}
