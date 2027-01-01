//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botrt"
	"kong/internal/kongdb"
)

// Seeing the user: where they are, what they are on, and what they have seen
// and dealt with. Apps report what is in front and single acts, the server
// adds what it knows itself, and whoever of a bot is thinking gets it: as it
// begins, inside what it reads, and while it works. A bot perceives and then
// judges; Kong filters nothing away afterwards
// (docs/specs/bot-runtime.md, section 7).

const (
	userTracesKept = 14 * 24 * time.Hour
	// situationTraceFor and situationTraces are how far back and how many acts
	// a situation lists.
	situationTraceFor = 45 * time.Minute
	situationTraces   = 6
	// answerTraces is how many acts about its subjects a tool answer carries.
	answerTraces = 8
	// answerTraceFor is how far back they go.
	answerTraceFor = 3 * 24 * time.Hour
	// sameTraceWithin keeps one act from being recorded over and over.
	sameTraceWithin = 2 * time.Minute
	// openedLongEnough is how long something must stay in front to count as
	// looked at.
	openedLongEnough = 4 * time.Second
)

// noteFrontLocked takes what an app reports about its device into the
// tracker, and returns the act it shows, if any: the user looked at
// something long enough. Callers hold m.mu.
func (s *Service) noteFrontLocked(in agentproto.BotPresenceInput, before botPresence, now time.Time) (trace agentproto.UserTrace, ok bool) {
	m := s.bots
	senses := m.meta.Senses
	r := botrt.Report{
		ClientID: in.ClientID, Device: in.Device, Phone: in.IsPhone(), Focused: in.Focused,
		Here:      in.Here || in.InUse,
		LastInput: now.Add(-time.Duration(max(in.IdleSeconds, 0)) * time.Second),
		Seen:      now,
	}
	if !senses.FrontOff {
		r.Front = in.Front
	}
	if !senses.PaceOff {
		r.Pace = in.Pace
	}
	if !senses.OutsideOff {
		r.Outside = in.Outside
		if in.SameComputer && !in.Focused && r.Outside.App == "" {
			r.Outside = s.outsideHere(now)
		}
	}
	m.tracker.Note(r)
	// What was in front until now, and long enough, was looked at. Being in
	// a bot's chat is talk with the bot and no act about anything.
	was := before.Front
	if kind, _ := agentproto.SplitSubject(was.Subject); kind == agentproto.SubjectBot {
		return trace, false
	}
	if senses.FrontOff || senses.ActsOff || !before.Focused || was.Subject == "" || was.Subject == in.Front.Subject && in.Focused {
		return trace, false
	}
	since := before.seen
	if was.SinceMs > 0 {
		since = time.UnixMilli(was.SinceMs)
	}
	if now.Sub(since) < openedLongEnough {
		return trace, false
	}
	return agentproto.UserTrace{AtMs: now.UnixMilli(), Device: before.Device, Kind: agentproto.UserTraceOpened, Subject: was.Subject, Detail: was.Title}, true
}

// outsideFresh is how old the last word of the screen memory may be for it
// to count as what is in front now.
const outsideFresh = 3 * time.Minute

// outsideHere is the app in front outside Kong on this computer, from the
// screen memory span under way. It is empty where screen memory is off.
func (s *Service) outsideHere(now time.Time) agentproto.UserOutside {
	span, ok := s.bots.screen.watch.Now()
	if !ok || now.Sub(time.UnixMilli(span.EndMs)) > outsideFresh {
		return agentproto.UserOutside{}
	}
	// The newest event names the app in front; an app the user hid from
	// screen memory stays hidden here too.
	n := len(span.Events)
	if n == 0 || span.Events[n-1].Text == "hidden" || span.Events[n-1].App == "" {
		return agentproto.UserOutside{}
	}
	out := agentproto.UserOutside{App: span.Events[n-1].App, SinceMs: span.Events[n-1].AtMs}
	for i := n - 2; i >= 0 && span.Events[i].App == out.App; i-- {
		out.SinceMs = span.Events[i].AtMs
	}
	if t := len(span.Titles); t > 0 && span.Titles[t-1].App == out.App {
		out.Title = agentproto.TruncateRunes(span.Titles[t-1].Text, 80)
	}
	return out
}

// userSituation says where the user is now.
func (s *Service) userSituation(now time.Time) botrt.Situation {
	if s == nil || s.bots == nil {
		return botrt.Situation{}
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tracker.Situation(now)
}

// userSituationText is the situation as a bot reads it, with what the user
// did lately.
func (s *Service) userSituationText(now time.Time) string {
	sit := s.userSituation(s.currentTime())
	var recent []agentproto.UserTrace
	if s.db != nil {
		rows, _ := s.db.ListUserTraces(nil, s.currentTime().Add(-situationTraceFor).UnixMilli(), situationTraces)
		recent = tracesOf(rows)
	}
	return sit.Text(s.currentTime(), recent)
}

func tracesOf(rows []kongdb.UserTraceRow) []agentproto.UserTrace {
	out := make([]agentproto.UserTrace, len(rows))
	for i, r := range rows {
		out[i] = agentproto.UserTrace{AtMs: r.AtMs, Device: r.Device, Kind: r.Kind, Subject: r.Subject, Detail: r.Detail}
	}
	return out
}

// traceLines writes acts of the user one a line.
func (s *Service) traceLines(rows []kongdb.UserTraceRow) []string {
	return botrt.TraceLines(s.currentTime(), tracesOf(rows))
}

// NoteUserTraces is the agent.user.trace call: an app reports single acts of
// the user.
func (s *Service) NoteUserTraces(in agentproto.UserTraceInput) error {
	if s == nil || s.bots == nil {
		return nil
	}
	for _, tr := range in.Traces {
		if !slices.Contains(agentproto.UserTraceKinds, tr.Kind) {
			return &agentproto.BotInvalidError{Field: "kind", Reason: "it is one of " + strings.Join(agentproto.UserTraceKinds, ", ")}
		}
		if k, _ := agentproto.SplitSubject(tr.Subject); k == "" {
			return &agentproto.BotInvalidError{Field: "subject", Reason: "write it as kind:id, such as session:ID"}
		}
	}
	for _, tr := range in.Traces {
		s.noteUserTrace(tr)
	}
	return nil
}

// noteUserTrace records one act of the user on this computer, and has
// everything that depends on it react: a bot at work on that subject hears of
// it, and a message about it counts as taken.
func (s *Service) noteUserTrace(tr agentproto.UserTrace) {
	if s == nil || s.bots == nil || s.db == nil || tr.Subject == "" || tr.Kind == "" {
		return
	}
	m := s.bots
	m.mu.Lock()
	off := m.meta.Senses.ActsOff || len(m.bots) == 0
	m.mu.Unlock()
	if off {
		return
	}
	now := s.currentTime()
	if tr.AtMs <= 0 || tr.AtMs > now.UnixMilli() {
		tr.AtMs = now.UnixMilli()
	}
	tr.Detail = agentproto.TruncateRunes(strings.Join(strings.Fields(tr.Detail), " "), 120)
	// The same act about the same thing within moments is one act.
	if last, _ := s.db.ListUserTraces([]string{tr.Subject}, tr.AtMs-sameTraceWithin.Milliseconds(), 4); slices.ContainsFunc(last, func(r kongdb.UserTraceRow) bool { return r.Kind == tr.Kind }) {
		return
	}
	row := kongdb.UserTraceRow{AtMs: tr.AtMs, Device: tr.Device, Kind: tr.Kind, Subject: tr.Subject, Detail: tr.Detail}
	if err := s.db.AddUserTraces([]kongdb.UserTraceRow{row}, now.Add(-userTracesKept).UnixMilli()); err != nil {
		s.diagEvent("agent", "bots.trace_save_failed", map[string]any{"error": err.Error()})
		return
	}
	s.tellWorkAboutTrace(tr)
	s.echoTrace(tr)
	s.wakeBotEngine()
}

type agentCallKey struct{}

// AsAgentCall marks a call that an agent made with its tools. What such a
// call does is not something the user did.
func AsAgentCall(ctx context.Context) context.Context {
	return context.WithValue(ctx, agentCallKey{}, true)
}

func isAgentCall(ctx context.Context) bool {
	return ctx != nil && ctx.Value(agentCallKey{}) != nil
}

// NoteUserActed records what the server sees the user do in a session through
// an app: writing in it, answering what it asked, stopping its turn, marking
// it read. A bot's own chat is talk with the bot and no act about anything.
func (s *Service) NoteUserActed(ctx context.Context, kind, sessionID string) {
	if s == nil || s.bots == nil || isAgentCall(ctx) {
		return
	}
	sess, _, ok := s.store.FindSessionAny(strings.TrimSpace(sessionID))
	if !ok {
		return
	}
	if sess.BotID != "" && sess.IsBotChat() {
		if kind == agentproto.UserTraceMarked && sess.BotHost == "" {
			s.sayingsSeenInChat(sess.BotID, false)
		}
		return
	}
	tr := agentproto.UserTrace{AtMs: s.currentTime().UnixMilli(), Kind: kind, Subject: agentproto.Subject(agentproto.SubjectSession, sess.ID), Detail: sess.Title, Device: s.thisDeviceName()}
	s.noteUserTrace(tr)
	s.passTraceOn(tr)
}

// passTraceOn sends an act this computer saw to the computer of the primary
// bot, when that is another one. The same act about the same thing goes once
// in a while, not with every message the user writes.
func (s *Service) passTraceOn(tr agentproto.UserTrace) {
	m := s.bots
	now := s.currentTime()
	key := tr.Kind + " " + tr.Subject
	m.mu.Lock()
	last, sent := m.tracesSent[key]
	skip := m.closed || m.meta.Senses.ActsOff || sent && now.Sub(last) < sameTraceWithin
	if !skip {
		if m.tracesSent == nil {
			m.tracesSent = map[string]time.Time{}
		}
		for k, at := range m.tracesSent {
			if now.Sub(at) >= sameTraceWithin {
				delete(m.tracesSent, k)
			}
		}
		m.tracesSent[key] = now
		m.wg.Add(1)
	}
	m.mu.Unlock()
	if skip {
		return
	}
	go func() {
		defer m.wg.Done()
		home, ok := s.primaryHome()
		if !ok || home == "" {
			return // it lives here, or nowhere
		}
		if err := s.sendPeerNote(home, agentproto.PeerNoteUserTrace, tr); err != nil {
			s.diagEvent("agent", "bots.trace_send_failed", map[string]any{"error": err.Error()})
		}
	}()
}

// applyUserTrace takes an act of the user that another computer saw.
func (s *Service) applyUserTrace(_ context.Context, _ string, tr agentproto.UserTrace) error {
	if !slices.Contains(agentproto.UserTraceKinds, tr.Kind) {
		return nil
	}
	if kind, _ := agentproto.SplitSubject(tr.Subject); kind == "" {
		return nil
	}
	s.noteUserTrace(tr)
	return nil
}

// thisDeviceName is how this computer is called in what a bot reads.
func (s *Service) thisDeviceName() string {
	return s.selfDevice().Name
}

// tellWorkAboutTrace tells every bot session at work on a subject that the
// user has just done something about it. It goes into the running turn, so
// the bot can drop what the user settled; Kong decides nothing for it.
func (s *Service) tellWorkAboutTrace(tr agentproto.UserTrace) {
	line := "The user has just done something about what you are working on: " + strings.TrimPrefix(botrt.TraceLines(s.currentTime(), []agentproto.UserTrace{tr})[0], "- ")
	for _, sess := range s.store.Snapshot().Sessions {
		if sess.BotID == "" || sess.BotHost != "" || sess.Status != "running" {
			continue
		}
		touched := sess.Helper != nil && slices.Contains(sess.Helper.Subjects, tr.Subject)
		if sess.IsBotChat() {
			touched = s.talkerTouched(sess.ID, tr.Subject)
		}
		if !touched {
			continue
		}
		if sent, err := s.sendInternalSteer(sess.ID, line); err != nil || sent == nil {
			// An engine that takes nothing into a running turn gets it with its
			// next tool answer.
			s.keepTraceForAnswer(sess.ID, line)
		}
	}
}

// keepTraceForAnswer holds a line for the next tool answer of a session.
func (s *Service) keepTraceForAnswer(sessionID, line string) {
	m := s.bots
	m.mu.Lock()
	if m.lateTraces == nil {
		m.lateTraces = map[string][]string{}
	}
	if list := m.lateTraces[sessionID]; len(list) < 20 {
		m.lateTraces[sessionID] = append(list, line)
	}
	m.mu.Unlock()
}

// takeLateTraces returns the lines that wait for a session's next tool answer.
func (s *Service) takeLateTraces(sessionID string) []string {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	lines := m.lateTraces[sessionID]
	delete(m.lateTraces, sessionID)
	return lines
}

// talkerTouched reports whether a bot's chat read about a subject in its
// running turn.
func (s *Service) talkerTouched(chatID, subject string) bool {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Contains(m.turnSubjects[chatID], subject)
}

// touchSubjects records the subjects a bot session has read about: with a
// helper for as long as it lives, with a bot's chat for its running turn.
func (s *Service) touchSubjects(sess agentproto.Session, subjects []string) {
	if len(subjects) == 0 || s.bots == nil {
		return
	}
	if sess.IsBotChat() {
		m := s.bots
		m.mu.Lock()
		if m.turnSubjects == nil {
			m.turnSubjects = map[string][]string{}
		}
		for _, sub := range subjects {
			if !slices.Contains(m.turnSubjects[sess.ID], sub) {
				m.turnSubjects[sess.ID] = append(m.turnSubjects[sess.ID], sub)
			}
		}
		m.mu.Unlock()
		return
	}
	if sess.Helper == nil || sess.BotHost != "" {
		return
	}
	fresh := slices.ContainsFunc(subjects, func(sub string) bool { return !slices.Contains(sess.Helper.Subjects, sub) })
	if !fresh {
		return
	}
	_, _, _ = s.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		if st.Helper == nil {
			return
		}
		for _, sub := range subjects {
			if !slices.Contains(st.Helper.Subjects, sub) {
				st.Helper.Subjects = append(st.Helper.Subjects, sub)
			}
		}
		if n := len(st.Helper.Subjects); n > agentproto.MaxBotHelperSubjects {
			st.Helper.Subjects = slices.Clone(st.Helper.Subjects[n-agentproto.MaxBotHelperSubjects:])
		}
	})
}

// echoTrace records how the user took a bot's message when they act on what
// it was about.
func (s *Service) echoTrace(tr agentproto.UserTrace) {
	taken := ""
	switch tr.Kind {
	case agentproto.UserTraceOpened, agentproto.UserTraceRead, agentproto.UserTraceMarked:
		taken = agentproto.BotTakenOpened
	case agentproto.UserTraceWrote, agentproto.UserTraceAnswered, agentproto.UserTraceStopped:
		taken = agentproto.BotTakenActed
	case agentproto.UserTracePutAway:
		taken = agentproto.BotTakenPutAway
	case agentproto.UserTraceUseful:
		taken = agentproto.BotTakenUseful
	case agentproto.UserTraceUnneeded:
		taken = agentproto.BotTakenUnneeded
	default:
		return
	}
	said := tr.Kind == agentproto.UserTraceUseful || tr.Kind == agentproto.UserTraceUnneeded
	kind, id := agentproto.SplitSubject(tr.Subject)
	for _, b := range s.Bots() {
		rows, _ := s.db.ListBotSayings(b.ID, agentproto.BotSayingSaid, tr.AtMs-botEchoFor.Milliseconds(), 100)
		for _, row := range rows {
			data := readBotSaying(row)
			about := row.Subject != "" && row.Subject == tr.Subject || kind == agentproto.SubjectSaying && id == row.ID
			if !about || data.SaidMs > tr.AtMs {
				continue
			}
			s.markSayingTaken(b.ID, row.ID, taken, said)
			s.clearNoticeOfSaying(b.ID, data)
		}
	}
}

// answersWithin is how soon after a bot's message a word of the user in its
// chat counts as an answer to it. Later it only shows that they saw it.
const answersWithin = 30 * time.Minute

// leftAfter is how long a message can go unread before it counts as left.
const leftAfter = 24 * time.Hour

// sayingsSeenInChat records that the user read a bot's chat, or wrote in it:
// what the bot said there of its own accord, and nobody had taken yet, was
// opened, or answered when their word came soon after.
func (s *Service) sayingsSeenInChat(botID string, wrote bool) {
	if s.db == nil {
		return
	}
	now := s.currentTime().UnixMilli()
	rows, _ := s.db.ListBotSayings(botID, agentproto.BotSayingSaid, now-botEchoLearnsFrom.Milliseconds(), 100)
	for _, row := range rows {
		data := readBotSaying(row)
		if data.Taken != "" || data.SaidMs == 0 || data.SaidMs > now {
			continue
		}
		taken := agentproto.BotTakenOpened
		if wrote && now-data.SaidMs <= answersWithin.Milliseconds() {
			taken = agentproto.BotTakenAnswered
		}
		s.markSayingTaken(botID, row.ID, taken, false)
	}
}

// takenOrLeft is how the user took a message: what was recorded, or left
// when a day has gone by and they never read it.
func takenOrLeft(data botSaying, now time.Time) string {
	if data.Taken == "" && data.SaidMs > 0 && now.UnixMilli()-data.SaidMs > leftAfter.Milliseconds() {
		return agentproto.BotTakenLeft
	}
	return data.Taken
}

// BotAttention is the agent.bots.attention.get answer: what the bots know of
// the user right now, and which senses are on.
func (s *Service) BotAttention() agentproto.BotAttentionView {
	if s == nil || s.bots == nil {
		return agentproto.BotAttentionView{}
	}
	now := s.currentTime()
	sit := s.userSituation(now)
	s.bots.mu.Lock()
	senses := s.bots.meta.Senses
	s.bots.mu.Unlock()
	view := agentproto.BotAttentionView{Senses: senses, Situation: s.userSituationText(now), Away: sit.Away, Break: sit.Break}
	if s.db != nil {
		rows, _ := s.db.ListUserTraces(nil, now.Add(-userTracesKept).UnixMilli(), 200)
		view.Traces = tracesOf(rows)
		slices.Reverse(view.Traces)
	}
	return view
}

// SetBotSenses is the agent.bots.attention.set call: each sense on or off.
func (s *Service) SetBotSenses(in agentproto.BotAttentionSetInput) agentproto.BotAttentionView {
	if s == nil || s.bots == nil {
		return agentproto.BotAttentionView{}
	}
	m := s.bots
	m.mu.Lock()
	m.meta.Senses = in.Senses
	s.saveBotsNoteLocked("senses")
	m.mu.Unlock()
	if in.Senses.WordsOff && s.db != nil {
		if err := s.db.ClearUserWords(""); err != nil {
			s.diagEvent("agent", "bots.words_save_failed", map[string]any{"error": err.Error()})
		}
	}
	s.notifyBotsChanged()
	return s.BotAttention()
}

// ClearBotAttention is the agent.bots.attention.clear call: Kong forgets what
// the user did and wrote. What it learned from that stays on the list of what
// they care about, where they can remove it.
func (s *Service) ClearBotAttention() error {
	if s == nil || s.bots == nil || s.db == nil {
		return nil
	}
	if err := errors.Join(s.db.ClearUserTraces(), s.db.ClearUserWords("")); err != nil {
		return err
	}
	s.notifyBotsChanged()
	return nil
}

// Subjects in free text: what a tool answer is about when its handler names
// nothing.
var (
	subjectSessionID = regexp.MustCompile(`\bsess[-_][A-Za-z0-9]{6,}\b`)
	subjectTaskLink  = regexp.MustCompile(`kong://task/[^\s"')\]]+`)
	subjectURL       = regexp.MustCompile(`https?://[^\s"'<>)\]]+`)
)

// subjectsIn finds session IDs, task links, and web addresses in a text, at
// most max of them. It finds less than there is; it never invents one.
func (s *Service) subjectsIn(text string, limit int) []string {
	var out []string
	add := func(sub string) {
		if sub != "" && len(out) < limit && !slices.Contains(out, sub) {
			out = append(out, sub)
		}
	}
	for _, id := range subjectSessionID.FindAllString(text, 40) {
		if s.knowsSession(id) {
			add(agentproto.Subject(agentproto.SubjectSession, id))
		}
	}
	for _, link := range subjectTaskLink.FindAllString(text, 20) {
		add(agentproto.Subject(agentproto.SubjectTask, strings.TrimRight(link, ".,;")))
	}
	for _, u := range subjectURL.FindAllString(text, 20) {
		add(agentproto.Subject(agentproto.SubjectURL, strings.TrimRight(u, ".,;")))
	}
	return out
}

// knowsSession reports whether an ID names a session of this computer or of
// another of the user's.
func (s *Service) knowsSession(id string) bool {
	if _, _, here := s.store.FindSessionAny(id); here {
		return true
	}
	_, ok := s.sessionElsewhere(id)
	return ok
}

// sessionElsewhere finds a session on the user's other computers, as far as
// this one knows their lists.
func (s *Service) sessionElsewhere(id string) (agentproto.Session, bool) {
	for _, c := range s.otherComputers() {
		for _, sess := range c.Sessions {
			if sess.ID == id {
				return sess, true
			}
		}
	}
	return agentproto.Session{}, false
}

// tracesAbout returns what the user did about subjects lately, oldest first.
func (s *Service) tracesAbout(_ context.Context, subjects []string) []kongdb.UserTraceRow {
	if s.db == nil || len(subjects) == 0 {
		return nil
	}
	rows, _ := s.db.ListUserTraces(subjects, s.currentTime().Add(-answerTraceFor).UnixMilli(), answerTraces)
	return rows
}
