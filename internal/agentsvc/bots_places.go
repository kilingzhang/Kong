//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botrt"
	"kong/internal/kongdb"
)

// Every Kong tool call of a bot's session passes BotToolCall, on every
// engine. It is where Kong, not the bot, keeps how far the bot has read: a
// read begins after the reader's place, the answer says how much is new and
// how much older there is, and it carries what the user did about its
// subjects (docs/specs/bot-runtime.md, section 6). None of it depends on
// what the bot was told to do.

const (
	// botAnswerNote is the key under which Kong adds its own words to an
	// answer.
	botAnswerNote = "about_this_answer"
	// placeSessions is the source of the list of sessions.
	placeSessions = "sessions"
	// placeSessionPrefix starts the source of one session's messages.
	placeSessionPrefix = "session:"
	// botAnswerSubjects is how many subjects Kong looks for in an answer.
	botAnswerSubjects = 12
	// botToolSessionList is the tool that lists sessions.
	botToolSessionList = "session_list"
	// maxListedChanges is how many changed entries a header names.
	maxListedChanges = 40
)

// botPlaceRead is one read of a session's messages by a bot.
type botPlaceRead struct {
	source, target string
	had            bool // the reader has read this before
	mark           int  // the position it had read up to
	atMs           int64
	began          bool // Kong set where the read begins
	digest         bool // the bot asked what the session is about
}

// BotToolCall runs a Kong tool for a session of a bot.
func (s *Service) BotToolCall(ctx context.Context, sessionID, tool string, args json.RawMessage, run func(json.RawMessage) (json.RawMessage, error)) (json.RawMessage, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || s.bots == nil || sess.BotID == "" || sess.BotHost != "" {
		return run(args)
	}
	var read *botPlaceRead
	if tool == agentproto.CtrlMCPToolSessionRead {
		args, read = s.readFromPlace(sess, args)
	}
	result, err := run(args)
	if err != nil {
		return result, err
	}
	var notes []string
	subjects := s.subjectsIn(string(result), botAnswerSubjects)
	switch {
	case read != nil:
		notes = append(notes, s.notePlaceRead(ctx, sess, read, result)...)
		subjects = append([]string{agentproto.Subject(agentproto.SubjectSession, read.target)}, subjects...)
	case tool == botToolSessionList:
		notes = append(notes, s.noteSessionsLook(sess, args, result)...)
	}
	// What a bot does in its own sessions is no news about the user.
	subjects = slices.DeleteFunc(slices.Compact(subjects), func(sub string) bool {
		kind, id := agentproto.SplitSubject(sub)
		if kind != agentproto.SubjectSession {
			return false
		}
		return s.isBotsSession(id)
	})
	if rows := s.freshTraces(sess.ID, s.tracesAbout(ctx, subjects)); len(rows) > 0 {
		notes = append(notes, "What the user did about this lately:\n"+strings.Join(s.traceLines(rows), "\n"))
	}
	s.touchSubjects(sess, subjects)
	notes = append(notes, s.takeLateTraces(sess.ID)...)
	if sess.IsBotChat() && utf8.RuneCount(result) > botrt.GlanceRunes {
		result, notes = s.cutForTalker(sess, tool, result, notes)
	}
	return withBotNote(result, notes), nil
}

// isBotsSession reports whether a session belongs to a bot, here or on
// another computer where a helper works.
func (s *Service) isBotsSession(id string) bool {
	if own, _, here := s.store.FindSession(id); here {
		return own.BotID != ""
	}
	there, ok := s.sessionElsewhere(id)
	return ok && there.BotID != ""
}

// withBotNote adds Kong's own words to a tool answer: in front of the fields
// of an object, and beside anything else.
func withBotNote(result json.RawMessage, notes []string) json.RawMessage {
	if len(notes) == 0 {
		return result
	}
	note, _ := json.Marshal(strings.Join(notes, "\n"))
	body := strings.TrimSpace(string(result))
	if strings.HasPrefix(body, "{") && json.Valid([]byte(body)) {
		rest := strings.TrimSpace(body[1:])
		sep := ","
		if rest == "}" {
			sep = ""
		}
		return json.RawMessage(fmt.Sprintf("{%q:%s%s%s", botAnswerNote, note, sep, rest))
	}
	if body == "" || !json.Valid([]byte(body)) {
		raw, _ := json.Marshal(body)
		body = string(raw)
	}
	return json.RawMessage(fmt.Sprintf("{%q:%s,\"answer\":%s}", botAnswerNote, note, body))
}

// cutForTalker keeps a long answer as a file and gives a bot's chat its
// beginning: the chat stays small whatever a tool returns.
func (s *Service) cutForTalker(sess agentproto.Session, tool string, result json.RawMessage, notes []string) (json.RawMessage, []string) {
	text := string(result)
	path := s.keepBotText(sess.BotID, botAnswersDir, tool+"-"+strconv.FormatInt(s.currentTime().UnixMilli(), 36), text)
	note := fmt.Sprintf("This answer has %d characters, and you see its beginning.", utf8.RuneCountInString(text))
	if path != "" {
		note += " The whole of it is in " + path + ". A helper can read it."
	}
	raw, _ := json.Marshal(agentproto.TruncateRunes(text, botrt.GlanceRunes-400))
	return json.RawMessage(fmt.Sprintf("{\"beginning\":%s}", raw)), append(notes, note)
}

// freshTraces drops what a session was already told with an earlier answer.
func (s *Service) freshTraces(sessionID string, rows []kongdb.UserTraceRow) []kongdb.UserTraceRow {
	if len(rows) == 0 {
		return nil
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.toldTraces == nil {
		m.toldTraces = map[string]map[int64]bool{}
	}
	told := m.toldTraces[sessionID]
	if told == nil {
		told = map[int64]bool{}
		m.toldTraces[sessionID] = told
	}
	out := rows[:0:0]
	for _, row := range rows {
		if !told[row.ID] {
			told[row.ID] = true
			out = append(out, row)
		}
	}
	return out
}

// forgetTurnReads forgets what a session read about and was told, when a
// turn of a bot's chat ends or a helper is gone.
func (s *Service) forgetTurnReads(sessionID string) {
	m := s.bots
	m.mu.Lock()
	delete(m.turnSubjects, sessionID)
	delete(m.toldTraces, sessionID)
	delete(m.lateTraces, sessionID)
	m.mu.Unlock()
}

// placeReader names who reads in a session: the bot, or the routine a helper
// works for, which has its own place in everything.
func placeReader(sess agentproto.Session) string {
	if sess.Helper != nil {
		return botrt.Reader(sess.BotID, sess.Helper.RoutineID)
	}
	return botrt.Reader(sess.BotID, "")
}

// botPlace returns how far the reader of a session has read a source: what
// this helper read itself first, then what the reader had read before.
func (s *Service) botPlace(sess agentproto.Session, source string) (agentproto.BotReadMark, bool) {
	if sess.Helper != nil {
		if p, ok := sess.Helper.Places[source]; ok {
			return p, true
		}
	}
	if s.db == nil {
		return agentproto.BotReadMark{}, false
	}
	rows, _ := s.db.ListBotPlaces(placeReader(sess))
	for _, row := range rows {
		if row.Source == source {
			return agentproto.BotReadMark{Mark: row.Mark, AtMs: row.AtMs}, true
		}
	}
	return agentproto.BotReadMark{}, false
}

// moveBotPlace records how far a session has read a source. A helper keeps
// it with itself until it ends well; a bot's chat has nothing that can fail
// later, so its place moves at once.
func (s *Service) moveBotPlace(sess agentproto.Session, source, mark string) {
	place := agentproto.BotReadMark{Mark: mark, AtMs: s.currentTime().UnixMilli()}
	if sess.Helper == nil {
		s.putBotPlaces(placeReader(sess), map[string]agentproto.BotReadMark{source: place})
		return
	}
	_, _, _ = s.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		if st.Helper == nil {
			return
		}
		if st.Helper.Places == nil {
			st.Helper.Places = map[string]agentproto.BotReadMark{}
		}
		if _, has := st.Helper.Places[source]; !has && len(st.Helper.Places) >= agentproto.MaxBotHelperPlaces {
			return
		}
		st.Helper.Places[source] = place
	})
}

func (s *Service) putBotPlaces(reader string, places map[string]agentproto.BotReadMark) {
	if s.db == nil || len(places) == 0 {
		return
	}
	rows := make([]kongdb.BotPlaceRow, 0, len(places))
	for _, source := range slices.Sorted(maps.Keys(places)) {
		rows = append(rows, kongdb.BotPlaceRow{Reader: reader, Source: source, Mark: places[source].Mark, AtMs: places[source].AtMs})
	}
	if err := s.db.PutBotPlaces(rows); err != nil {
		s.diagEvent("agent", "bots.places_save_failed", map[string]any{"reader": reader, "error": err.Error()})
	}
}

// settleHelperPlaces makes what a helper read count as read when it ended
// well. One that failed leaves the reader's places alone, so the next helper
// reads the same again.
func (s *Service) settleHelperPlaces(b agentproto.Bot, sessionID string, job botJob, well bool) {
	defer s.forgetTurnReads(sessionID)
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok || sess.Helper == nil || len(sess.Helper.Places) == 0 {
		return
	}
	if well {
		s.putBotPlaces(botrt.Reader(b.ID, firstNonEmptyString(sess.Helper.RoutineID, job.RoutineID)), sess.Helper.Places)
	}
	_, _, _ = s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		if st.Helper != nil {
			st.Helper.Places = nil
		}
	})
}

// readFromPlace makes a read of another session's messages begin after the
// reader's place, unless the bot named a position itself.
func (s *Service) readFromPlace(sess agentproto.Session, args json.RawMessage) (json.RawMessage, *botPlaceRead) {
	var in map[string]json.RawMessage
	if json.Unmarshal(args, &in) != nil {
		return args, nil
	}
	str := func(key string) string {
		var v string
		_ = json.Unmarshal(in[key], &v)
		return strings.TrimSpace(v)
	}
	target, view := str("session_id"), strings.ToLower(str("view"))
	if target == "" || strings.EqualFold(target, "self") || target == sess.ID {
		return args, nil
	}
	read := &botPlaceRead{target: target, source: placeSessionPrefix + target, mark: -1}
	switch view {
	case "", "messages":
	case "activity":
		read.source += "/activity"
	case "summary":
		read.digest = true
		return args, read
	default:
		return args, nil
	}
	if _, has := in["item_id"]; has {
		return args, nil
	}
	if _, has := in["before_position"]; has {
		return args, nil
	}
	if p, ok := s.botPlace(sess, read.source); ok {
		if mark, err := strconv.Atoi(p.Mark); err == nil {
			read.had, read.mark, read.atMs = true, mark, p.AtMs
		}
	}
	if _, has := in["after_position"]; has || !read.had {
		// The bot reads on from where an answer ended, or it reads this for
		// the first time and gets the newest part.
		return args, read
	}
	in["after_position"] = json.RawMessage(strconv.Itoa(read.mark))
	moved, err := json.Marshal(in)
	if err != nil {
		return args, read
	}
	read.began = true
	return moved, read
}

// notePlaceRead moves the place past what an answer holds and says what the
// answer is compared with it.
func (s *Service) notePlaceRead(ctx context.Context, sess agentproto.Session, read *botPlaceRead, result json.RawMessage) []string {
	if read.digest {
		if text, _, ok := s.sessionDigest(ctx, sess, read.target, -1); ok {
			return []string{"What this session is about, written by Kong's clerk: " + text}
		}
		return nil
	}
	var res struct {
		Thread struct {
			ItemCount int `json:"itemCount"`
		} `json:"thread"`
		Items []struct {
			Position int `json:"position"`
		} `json:"items"`
		HasMore bool `json:"hasMore"`
	}
	if json.Unmarshal(result, &res) != nil {
		return nil
	}
	top, first := read.mark, -1
	for i, item := range res.Items {
		top = max(top, item.Position)
		if i == 0 || item.Position < first {
			first = item.Position
		}
	}
	if top > read.mark {
		s.moveBotPlace(sess, read.source, strconv.Itoa(top))
	}
	fresh, now := len(res.Items), s.botNow()
	older := max(res.Thread.ItemCount-fresh, 0)
	last := time.Time{}
	if read.had {
		last = time.UnixMilli(read.atMs)
	}
	var notes []string
	switch {
	case !read.began && read.had:
		// The bot named the position; the answer is what it asked for.
		return nil
	case read.began && res.HasMore:
		notes = append(notes, fmt.Sprintf("%d new messages below, and more new ones after them: read again to go on. You last read this %s.", fresh, botrt.When(last, now)))
	default:
		notes = append(notes, botrt.Header(fresh, older, last, now, "message"))
	}
	if !read.had && older > 0 && first > 0 {
		if text, _, ok := s.sessionDigest(ctx, sess, read.target, first-1); ok {
			notes = append(notes, "What came before, written by Kong's clerk: "+text)
		}
	}
	return notes
}

// noteSessionsLook compares a list of sessions with the reader's last look
// at it and says which entries changed, so a bot opens those and no others.
func (s *Service) noteSessionsLook(sess agentproto.Session, args, result json.RawMessage) []string {
	var res struct {
		Sessions []struct {
			ID      string `json:"session_id"`
			Title   string `json:"title"`
			Updated int64  `json:"updated_at_ms"`
		} `json:"sessions"`
	}
	if json.Unmarshal(result, &res) != nil || len(res.Sessions) == 0 {
		return nil
	}
	now, titles := map[string]string{}, map[string]string{}
	for _, e := range res.Sessions {
		// The bot's own sessions move with everything it does: no news.
		if s.isBotsSession(e.ID) {
			continue
		}
		now[e.ID], titles[e.ID] = strconv.FormatInt(e.Updated, 10), e.Title
	}
	if len(now) == 0 {
		return nil
	}
	mark, _ := json.Marshal(now)
	source := placeSessions + listFilter(args)
	place, had := s.botPlace(sess, source)
	s.moveBotPlace(sess, source, string(mark))
	if !had {
		return []string{"You have not looked at this list before. From your next look on, Kong says which of these changed."}
	}
	old := map[string]string{}
	_ = json.Unmarshal([]byte(place.Mark), &old)
	changed, _ := botrt.Changed(old, now)
	when := botrt.When(time.UnixMilli(place.AtMs), s.botNow())
	if len(changed) == 0 {
		return []string{fmt.Sprintf("Nothing in this list changed since you last looked, %s.", when)}
	}
	lines := []string{fmt.Sprintf("%d of %d changed since you last looked, %s. The others are as they were:", len(changed), len(now), when)}
	for i, id := range changed {
		if i == maxListedChanges {
			lines = append(lines, fmt.Sprintf("- and %d more", len(changed)-i))
			break
		}
		state := "moved"
		if _, was := old[id]; !was {
			state = "new in the list"
		}
		lines = append(lines, fmt.Sprintf("- %s %q, %s", id, agentproto.TruncateRunes(titles[id], 60), state))
	}
	return lines
}

// listFilter names which list a call asked for, so a look at one project's
// sessions is not compared with a look at all of them. How many it asked for
// makes no other list.
func listFilter(args json.RawMessage) string {
	var in map[string]json.RawMessage
	if json.Unmarshal(args, &in) != nil {
		return ""
	}
	var parts []string
	for _, key := range slices.Sorted(maps.Keys(in)) {
		if v := strings.Trim(string(in[key]), `" `); key != "limit" && v != "" && v != "null" && v != "false" {
			parts = append(parts, key+"="+v)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "?" + agentproto.TruncateRunes(strings.Join(parts, "&"), 200)
}
