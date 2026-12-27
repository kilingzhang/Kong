//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botrt"
	"kong/internal/kongdb"
)

// A bot's chat has no tool that reads at length. What it needs to answer at
// once it gets with three small ones: glance looks at one thing through the
// code of the helpers' tools and answers in at most a page, recall searches
// what the two said before, and bot_memory keeps a line. Anything bigger is
// a helper's (docs/specs/bot-runtime.md, section 4).

// BotInnerTool runs the handler of another Kong tool on Kong's own behalf.
type BotInnerTool func(ctx context.Context, sessionID, tool string, args json.RawMessage) (json.RawMessage, error)

// SetBotInnerTool installs how glance reaches the handlers of other tools.
func (s *Service) SetBotInnerTool(fn BotInnerTool) {
	if s == nil || s.bots == nil {
		return
	}
	s.bots.mu.Lock()
	s.bots.innerTool = fn
	s.bots.mu.Unlock()
}

func (s *Service) botInnerTool(ctx context.Context, sessionID, tool string, args any) (json.RawMessage, error) {
	s.bots.mu.Lock()
	fn := s.bots.innerTool
	s.bots.mu.Unlock()
	if fn == nil {
		return nil, &agentproto.BotInvalidError{Field: "at", Reason: "this cannot be looked at here"}
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	return fn(ctx, sessionID, tool, raw)
}

const (
	glanceSessions     = 40
	glanceLastMessage  = 1500
	recallDefault      = 12
	recallMax          = 40
	recallMessageRunes = 500
	recallWindow       = 4000
	botNoteRunes       = 600
)

type botGlanceArgs struct {
	At    string `json:"at"`
	ID    string `json:"id"`
	What  string `json:"what"`
	Query string `json:"query"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// HandleBotGlance runs a glance tool call of a bot's chat.
func (s *Service) HandleBotGlance(ctx context.Context, sessionID string, raw json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfChat(sessionID, agentproto.CtrlMCPToolBotGlance)
	if err != nil {
		return nil, err
	}
	sess, _, _ := s.store.FindSession(sessionID)
	var in botGlanceArgs
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "at", Reason: err.Error()}
	}
	in.ID, in.Query = strings.TrimSpace(in.ID), strings.TrimSpace(in.Query)
	personal := func(app, action string, args map[string]any) (json.RawMessage, error) {
		for key, v := range args {
			if v == "" {
				delete(args, key)
			}
		}
		return s.botInnerTool(ctx, sessionID, agentproto.CtrlMCPToolPersonalApps, map[string]any{"app": app, "action": action, "args": args})
	}
	switch strings.TrimSpace(in.At) {
	case "calendar":
		return personal(agentproto.DeviceCalendar, "list", map[string]any{"from": in.From, "to": in.To, "query": in.Query})
	case "reminders":
		return personal(agentproto.DeviceReminders, "list", map[string]any{"query": in.Query})
	case "phone":
		switch what := strings.TrimSpace(in.What); what {
		case agentproto.DeviceHealth:
			return personal(what, "numbers", map[string]any{"what": "steps,active_kcal,exercise_minutes,resting_heart_rate_bpm", "from": in.From, "to": in.To})
		case agentproto.DeviceLocation:
			return personal(what, "where", map[string]any{})
		case agentproto.DeviceAlarms, agentproto.DeviceHome:
			return personal(what, "list", map[string]any{"query": in.Query})
		}
		return nil, &agentproto.BotInvalidError{Field: "what", Reason: "it is health, location, alarms, or home"}
	case "tasks":
		return s.botInnerTool(ctx, sessionID, agentproto.CtrlMCPToolTask, map[string]any{"action": "find", "query": in.Query})
	case "sessions":
		return s.glanceSessions(ctx, sess, in)
	case "session":
		return s.glanceSession(ctx, sess, in)
	case "devices":
		return json.Marshal(map[string]any{"devices": s.glanceDevices()})
	case "file":
		return s.glanceFile(b, in.ID)
	}
	return nil, &agentproto.BotInvalidError{Field: "at", Reason: "it is calendar, reminders, sessions, session, tasks, devices, phone, or file"}
}

type glancedSession struct {
	ID       string `json:"session_id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Updated  int64  `json:"updated_at_ms"`
	Computer string `json:"computer"`
}

// glanceSessions lists the user's sessions, a line each, newest first.
func (s *Service) glanceSessions(ctx context.Context, sess agentproto.Session, in botGlanceArgs) (json.RawMessage, error) {
	args, _ := json.Marshal(map[string]any{"limit": 100})
	raw, err := s.botInnerTool(ctx, sess.ID, botToolSessionList, json.RawMessage(args))
	if err != nil {
		return nil, err
	}
	var res struct {
		Sessions []glancedSession `json:"sessions"`
		Total    int              `json:"total"`
		Offline  []string         `json:"offline_computers"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	// Which of them changed since the last look is said of the whole list,
	// before words narrow it.
	notes := s.noteSessionsLook(sess, args, raw)
	now := s.botNow()
	query := strings.ToLower(in.Query)
	var lines []string
	for _, e := range res.Sessions {
		own, _, here := s.store.FindSession(e.ID)
		if here && own.BotID != "" || query != "" && !strings.Contains(strings.ToLower(e.Title), query) {
			continue
		}
		if len(lines) == glanceSessions {
			break
		}
		line := fmt.Sprintf("%s | %s | %s | %s", e.ID, agentproto.TruncateRunes(firstNonEmptyString(e.Title, "(no title)"), 70), e.Status, botrt.When(time.UnixMilli(e.Updated), now))
		if e.Computer != "" {
			line += " | " + e.Computer
		}
		lines = append(lines, line)
	}
	out := map[string]any{"sessions": lines, "columns": "id | title | status | last change | computer"}
	if len(res.Offline) > 0 {
		out["offline_computers"] = res.Offline
	}
	return withBotNote(mustJSON(out), notes), nil
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

// sessionNamed finds a session of the user by its ID or exact title, here
// or on another computer. A bot's own sessions are not the user's.
func (s *Service) sessionNamed(ref string) (agentproto.Session, bool, error) {
	if ref == "" {
		return agentproto.Session{}, false, &agentproto.BotInvalidError{Field: "id", Reason: "say which session, by its ID or exact title"}
	}
	var found []agentproto.Session
	var local []bool
	look := func(list []agentproto.Session, here bool) {
		for _, sess := range list {
			if sess.ID == ref || strings.EqualFold(strings.TrimSpace(sess.Title), ref) {
				found, local = append(found, sess), append(local, here)
			}
		}
	}
	look(s.store.Snapshot().Sessions, true)
	for _, c := range s.otherComputers() {
		look(c.Sessions, false)
	}
	switch len(found) {
	case 0:
		return agentproto.Session{}, false, &agentproto.BotInvalidError{Field: "id", Reason: "no session with this ID or title. glance at sessions lists them"}
	case 1:
		return found[0], local[0], nil
	}
	return agentproto.Session{}, false, &agentproto.BotInvalidError{Field: "id", Reason: fmt.Sprintf("%d sessions have this title. Use the ID", len(found))}
}

// glanceSession says how one session stands: its digest, its last message,
// and how much of it the bot has not read.
func (s *Service) glanceSession(ctx context.Context, sess agentproto.Session, in botGlanceArgs) (json.RawMessage, error) {
	target, here, err := s.sessionNamed(in.ID)
	if err != nil {
		return nil, err
	}
	raw, err := s.botInnerTool(ctx, sess.ID, agentproto.CtrlMCPToolSessionRead, map[string]any{"session_id": target.ID, "limit": 1, "max_chars_per_item": glanceLastMessage})
	if err != nil {
		return nil, err
	}
	var res struct {
		Thread struct {
			ItemCount int `json:"itemCount"`
		} `json:"thread"`
		Items []struct {
			Position int    `json:"position"`
			Role     string `json:"role"`
			Text     string `json:"text"`
		} `json:"items"`
	}
	_ = json.Unmarshal(raw, &res)
	out := map[string]any{
		"session_id": target.ID, "title": target.Title, "status": target.Status,
		"last_change": botrt.When(time.UnixMilli(target.UpdatedAt), s.botNow()), "messages": res.Thread.ItemCount,
	}
	if len(res.Items) > 0 {
		last := res.Items[len(res.Items)-1]
		out["last_message"] = firstNonEmptyString(last.Role, "agent") + ": " + last.Text
		if p, ok := s.botPlace(sess, placeSessionPrefix+target.ID); ok {
			if mark, err := strconv.Atoi(p.Mark); err == nil && last.Position > mark {
				out["unread"] = fmt.Sprintf("It has moved since a helper of yours last read it, %s.", botrt.When(time.UnixMilli(p.AtMs), s.botNow()))
			}
		}
	}
	if here {
		if text, _, ok := s.sessionDigest(ctx, sess, target.ID, -1); ok {
			out["digest"] = text
		}
	}
	return json.Marshal(out)
}

// glanceDevices says which of the user's devices are there now.
func (s *Service) glanceDevices() []string {
	lines := []string{"- " + s.thisDeviceName() + ": this computer, where you live"}
	for _, c := range s.otherComputers() {
		state := "not reachable now"
		if c.Online {
			state = "there"
		}
		lines = append(lines, "- "+c.name()+": "+state)
	}
	m := s.bots
	m.mu.Lock()
	open := m.presentLocked(s.currentTime())
	m.mu.Unlock()
	if apps := botDevicesNote(open); len(apps) > 0 {
		lines = append(lines, "Kong is open on these, with their own apps:")
		lines = append(lines, apps...)
	}
	return lines
}

// glanceFile reads one file of the bot's own folder.
func (s *Service) glanceFile(b agentproto.Bot, name string) (json.RawMessage, error) {
	name = filepath.ToSlash(strings.TrimSpace(name))
	if root, err := s.bots.files.dir(b.ID); err == nil {
		// A path a helper's answer named comes whole; the folder is its own.
		name = strings.TrimPrefix(strings.TrimPrefix(name, filepath.ToSlash(root)), "/")
	}
	if name == "" || !filepath.IsLocal(filepath.FromSlash(name)) {
		return nil, &agentproto.BotInvalidError{Field: "id", Reason: "give the file's path inside your folder, such as USER.md"}
	}
	text, ok := s.bots.files.read(b.ID, name)
	if !ok {
		_, names := s.bots.files.list(b.ID)
		return nil, &agentproto.BotInvalidError{Field: "id", Reason: "no such file. You have: " + strings.Join(names, ", ")}
	}
	return json.Marshal(map[string]any{"file": name, "text": text})
}

// HandleBotRecall searches what a bot and its user said earlier. A helper
// can ask too, since what the user said last week may be what its task
// turns on.
func (s *Service) HandleBotRecall(ctx context.Context, sessionID string, raw json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfSession(ctx, sessionID, agentproto.CtrlMCPToolBotRecall)
	if err != nil {
		return nil, err
	}
	var in struct {
		Query  string `json:"query"`
		Before string `json:"before"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "query", Reason: err.Error()}
	}
	if s.db == nil {
		return json.RawMessage(`{"messages":[]}`), nil
	}
	limit := min(max(in.Limit, 0), recallMax)
	if limit == 0 {
		limit = recallDefault
	}
	loc := s.botNow().Location()
	toMs := s.currentTime().UnixMilli() + 1
	if day := strings.TrimSpace(in.Before); day != "" {
		at, err := time.ParseInLocation("2006-01-02", day, loc)
		if err != nil {
			return nil, &agentproto.BotInvalidError{Field: "before", Reason: "a day such as 2027-01-31"}
		}
		toMs = at.UnixMilli()
	}
	words := strings.Fields(strings.ToLower(in.Query))
	rows, err := s.db.ListBotTalk(b.ID, 0, toMs, recallWindow)
	if err != nil {
		return nil, err
	}
	matches := func(text string, all bool) bool {
		text = strings.ToLower(text)
		hit := func(w string) bool { return strings.Contains(text, w) }
		if all {
			return !slices.ContainsFunc(words, func(w string) bool { return !hit(w) })
		}
		return slices.ContainsFunc(words, hit)
	}
	pick := func(all bool) []kongdb.BotTalkRow {
		var out []kongdb.BotTalkRow
		for _, r := range rows {
			if len(words) == 0 || matches(r.Text, all) {
				out = append(out, r)
			}
		}
		return out
	}
	found := pick(true)
	if len(found) == 0 && len(words) > 1 {
		found = pick(false)
	}
	if n := len(found) - limit; n > 0 {
		found = found[n:]
	}
	lines := make([]string, 0, len(found))
	for _, r := range found {
		who := b.Name
		if r.Who == kongdb.BotTalkUser {
			who = botTalkUser
		}
		lines = append(lines, fmt.Sprintf("%s %s: %s", time.UnixMilli(r.AtMs).In(loc).Format("2006-01-02 15:04"), who, agentproto.TruncateRunes(r.Text, recallMessageRunes)))
	}
	out := map[string]any{"messages": lines}
	// Earlier conversations are kept as what they came to.
	var earlier []string
	convs, _ := s.db.ListBotConvs(b.ID, 60)
	for _, c := range convs {
		if c.Summary == "" || c.EndMs == 0 || c.EndMs >= toMs || len(words) > 0 && !matches(c.Summary, false) {
			continue
		}
		earlier = append(earlier, fmt.Sprintf("%s: %s", time.UnixMilli(c.EndMs).In(loc).Format("2006-01-02"), c.Summary))
		if len(earlier) == 4 {
			break
		}
	}
	if len(earlier) > 0 {
		out["earlier_conversations"] = earlier
	}
	if len(lines) == 0 && len(earlier) == 0 {
		out["note"] = fmt.Sprintf("Nothing found in the last %d days. Try other words.", int(botTalkKept.Hours()/24))
	}
	return json.Marshal(out)
}

// noteInBotFile adds a line to one of a bot's own files: what it has learned
// about the user, a rule it was given, or something for today's notes. Its
// chat has no other way to write.
func (s *Service) noteInBotFile(b agentproto.Bot, file, line string) (json.RawMessage, error) {
	line = strings.Join(strings.Fields(line), " ")
	switch {
	case line == "":
		return nil, &agentproto.BotInvalidError{Field: "content", Reason: "say what to write down"}
	case len([]rune(line)) > botNoteRunes:
		return nil, &agentproto.BotInvalidError{Field: "content", Reason: fmt.Sprintf("at most %d characters. A helper writes longer things", botNoteRunes)}
	}
	name := ""
	switch strings.ToLower(strings.TrimSuffix(strings.TrimSpace(file), ".md")) {
	case "user":
		name = agentproto.BotFileUser
	case "agents", "rules":
		name = agentproto.BotFileAgents
	case "heartbeat":
		name = agentproto.BotFileHeartbeat
	case "guidance":
		// What the user says they want to hear of, or not, holds for every bot.
		if err := s.addBotGuidance(line); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"ok": true, "file": "guidance", "note": "Every bot of theirs begins with it from now on."})
	case "", "notes", "today":
		name = agentproto.BotNotesDir + "/" + s.botNow().Format("2006-01-02") + ".md"
		line = s.botNow().Format("15:04") + " " + line
	default:
		return nil, &agentproto.BotInvalidError{Field: "file", Reason: "it is user, rules, heartbeat, guidance, or notes. A lasting fact goes with add"}
	}
	if redactCardDetails(line) != line {
		return nil, &agentproto.BotInvalidError{Field: "content", Reason: "card details are never written down"}
	}
	text, _ := s.bots.files.read(b.ID, name)
	if strings.Contains(text, line) {
		return json.Marshal(map[string]any{"ok": true, "file": name, "note": "It says so already."})
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if err := s.bots.files.write(b.ID, name, text+"- "+line+"\n"); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"ok": true, "file": name})
}
