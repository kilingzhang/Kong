//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/aiprovider"
	"kong/internal/kongdb"
	"slices"
	"strings"
	"time"
)

// Kong events are what happens in the user's sessions and to their
// computers. Kong finds them by comparing what each session looks like now
// with what it looked like last time, at no cost to any model: every Kong
// server already holds the session lists of the computers it links to.

const (
	// botChangeDetailRunes caps what an event says about its session.
	botChangeDetailRunes = 300
	// botDeviceHold is how long a computer must stay online or offline before it counts.
	botDeviceHold = 2 * time.Minute
	// botMarkKeep is how long a session that is not listed keeps its mark: it
	// may be on a computer that is not connected yet, or be archived for a while.
	botMarkKeep = 30 * 24 * time.Hour
	// botFilterScore is the System One score at or above which a question is a yes.
	botFilterScore = 0.5
)

// botSessionMark is what Kong remembers of a session: the request it waits
// on, its latest settled turn, and its failure. A session merely starting or
// running is not an event.
type botSessionMark struct {
	Pending string `json:"p,omitempty"`
	Turn    string `json:"t,omitempty"`
	Failure string `json:"f,omitempty"`
	// GoneMs is when the session was first not listed, 0 while it is.
	GoneMs int64 `json:"g,omitempty"`
}

// botSessionWatch is what the last look at the sessions saw.
type botSessionWatch struct {
	marks map[string]botSessionMark
	// known is false until a first look has taken stock, so work from before it is not news.
	known bool
	// lastMs is when the marks last changed. A session without a mark that
	// has been quiet since is only new to this server, not news.
	lastMs int64
}

// botEvent is one Kong event.
type botEvent struct {
	Kind      string `json:"event"`
	Session   string `json:"session,omitempty"` // title
	Project   string `json:"project,omitempty"` // name
	Computer  string `json:"computer,omitempty"`
	Detail    string `json:"detail,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	// BotWork says the session belongs to a bot, whose own work never starts a routine.
	BotWork bool `json:"bot_work,omitempty"`
	// AtMs is when Kong saw it, for news: what the user did about the session
	// after that, they did knowing of it.
	AtMs int64 `json:"at_ms,omitempty"`
}

// BotDevice is one of the user's computers, for events about it coming and going.
type BotDevice struct {
	HostID string
	Name   string
	Online bool
	Self   bool // the computer this Kong server runs on
}

type botDeviceState struct {
	online  bool
	pending bool // the other state was seen, and waits out botDeviceHold
	since   time.Time
}

// SetBotDevices gives bots the list of the user's computers.
func (s *Service) SetBotDevices(fn func() []BotDevice) {
	s.bots.mu.Lock()
	s.bots.devices = fn
	s.bots.mu.Unlock()
}

// botWatchesSession reports whether a session's changes are events: every
// live session the user sees, but not bot chats or hidden children.
func botWatchesSession(sess agentproto.Session) bool {
	return sess.ArchivedAt == nil && !sess.IsBotChat() && !sess.IsHiddenChild() && !sess.IsCreation()
}

func (s *Service) loadBotSessionMarks() {
	rows, err := s.db.ListBotSessionMarks()
	if err != nil {
		s.diagEvent("agent", "bots.marks_load_failed", map[string]any{"error": err.Error()})
		return
	}
	w := botSessionWatch{marks: make(map[string]botSessionMark, len(rows)), known: len(rows) > 0}
	for _, r := range rows {
		var k botSessionMark
		_ = json.Unmarshal([]byte(r.DataJSON), &k)
		w.marks[r.SessionID] = k
		w.lastMs = max(w.lastMs, r.UpdatedMs)
	}
	s.bots.mu.Lock()
	s.bots.engine.sessions = w
	s.bots.mu.Unlock()
}

// observeBotSessions compares the sessions on all computers with the last
// look and returns what happened since, most urgent first.
func (s *Service) observeBotSessions(now time.Time) []botEvent {
	sessions := s.watchedSessions()
	m := s.bots
	m.mu.Lock()
	prev := m.engine.sessions
	m.mu.Unlock()
	events, next := diffBotSessions(prev, sessions, now.UnixMilli())
	var put []kongdb.BotSessionMarkRow
	for id, k := range next {
		if old, ok := prev.marks[id]; ok && old == k {
			continue
		}
		raw, _ := json.Marshal(k)
		put = append(put, kongdb.BotSessionMarkRow{SessionID: id, DataJSON: string(raw), UpdatedMs: now.UnixMilli()})
	}
	var gone []string
	for id := range prev.marks {
		if _, ok := next[id]; !ok {
			gone = append(gone, id)
		}
	}
	last := prev.lastMs
	if len(put) > 0 || len(gone) > 0 {
		if err := s.db.SaveBotSessionMarks(put, gone); err != nil {
			s.diagEvent("agent", "bots.marks_save_failed", map[string]any{"error": err.Error()})
			return nil // nothing is lost: the next look finds the same changes
		}
		last = now.UnixMilli()
	}
	m.mu.Lock()
	m.engine.sessions = botSessionWatch{marks: next, known: true, lastMs: last}
	m.mu.Unlock()
	return events
}

func markBotSession(sess agentproto.Session) botSessionMark {
	var k botSessionMark
	if sess.PendingCount > 0 {
		k.Pending = "pending"
		if sess.TopPending != nil && sess.TopPending.ID != "" {
			k.Pending = sess.TopPending.ID
		}
	}
	if sess.Triage != nil {
		k.Turn = sess.Triage.TurnID
	}
	if sess.Status == "error" || strings.TrimSpace(sess.LastError) != "" {
		k.Failure = firstNonEmptyString(firstLine(sess.LastError), "error")
	}
	return k
}

// diffBotSessions compares sessions with what the last look saw. It returns
// the events, most urgent first, and the marks to remember.
func diffBotSessions(prev botSessionWatch, sessions []computerSession, nowMs int64) ([]botEvent, map[string]botSessionMark) {
	next := make(map[string]botSessionMark, len(sessions))
	var events []botEvent
	for _, sess := range sessions {
		k := markBotSession(sess.Session)
		next[sess.ID] = k
		was, had := prev.marks[sess.ID]
		if !prev.known || (!had && sess.UpdatedAt < prev.lastMs) {
			continue
		}
		if k.Pending == "" && sess.Helper != nil && sess.Helper.WorkID != "" {
			continue // how a step of a bot's own work ended is no news: Kong goes on with it
		}
		e := botEvent{
			SessionID: sess.ID, Session: firstNonEmptyString(strings.TrimSpace(sess.Title), "Untitled session"),
			ProjectID: sess.ProjectID, Project: sess.project, Computer: sess.computer, BotWork: sess.BotID != "",
		}
		switch {
		case k.Pending != "" && k.Pending != was.Pending:
			e.Kind, e.Detail = agentproto.BotEventSessionWaiting, describeBotPending(sess.TopPending)
		case k.Failure != "" && (k.Failure != was.Failure || k.Turn != was.Turn):
			e.Kind, e.Detail = agentproto.BotEventSessionFailed, k.Failure
		case k.Turn != "" && k.Turn != was.Turn:
			e.Kind, e.Detail = agentproto.BotEventSessionFinished, describeBotTurn(sess.Triage)
			if sess.Triage.TestStatus == "failed" {
				e.Kind = agentproto.BotEventSessionFailed
			}
		default:
			continue
		}
		e.Detail = agentproto.TruncateRunes(e.Detail, botChangeDetailRunes)
		events = append(events, e)
	}
	for id, k := range prev.marks {
		if _, listed := next[id]; listed {
			continue
		}
		if k.GoneMs == 0 {
			k.GoneMs = nowMs
		}
		if nowMs-k.GoneMs < botMarkKeep.Milliseconds() {
			next[id] = k
		}
	}
	sortBotEvents(events)
	return events, next
}

// sortBotEvents puts what needs the user first.
func sortBotEvents(events []botEvent) {
	rank := map[string]int{agentproto.BotEventSessionWaiting: 0, agentproto.BotEventSessionFailed: 1, agentproto.BotEventSessionFinished: 2}
	slices.SortStableFunc(events, func(a, b botEvent) int { return rank[a.Kind] - rank[b.Kind] })
}

func describeBotPending(p *agentproto.PendingRequestSummary) string {
	if p == nil {
		return "a request"
	}
	what := pendingSubject(p)
	kind := strings.TrimSpace(string(p.Kind))
	switch p.Kind {
	case agentproto.PendingRequestCommandExecution:
		kind = "approve a command"
	case agentproto.PendingRequestFileChange:
		kind = "approve a file change"
	case agentproto.PendingRequestPermissions:
		kind = "grant permissions"
	case agentproto.PendingRequestUserInput:
		kind = "answer a question"
	}
	switch {
	case kind == "":
		return what
	case what == "":
		return kind
	}
	return kind + ": " + what
}

// pendingSubject is what a request is about.
func pendingSubject(p *agentproto.PendingRequestSummary) string {
	if p == nil {
		return ""
	}
	return firstNonEmptyString(strings.TrimSpace(p.Command), strings.TrimSpace(p.ToolName), strings.TrimSpace(p.TargetPath), strings.TrimSpace(p.Reason))
}

func describeBotTurn(t *agentproto.SessionTriageState) string {
	if t == nil {
		return ""
	}
	parts := []string{strings.TrimSpace(t.Summary)}
	switch t.TestStatus {
	case "passed":
		parts = append(parts, "Tests passed.")
	case "failed":
		parts = append(parts, "Tests failed.")
	}
	if t.PlanReady {
		parts = append(parts, "A plan is ready for review.")
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

// observeBotDevices returns the computers that came online or went offline
// and stayed that way for botDeviceHold.
func (s *Service) observeBotDevices(now time.Time) []botEvent {
	m := s.bots
	m.mu.Lock()
	list := m.devices
	m.mu.Unlock()
	if list == nil {
		return nil
	}
	devices := list()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.engine.devices == nil {
		m.engine.devices = map[string]*botDeviceState{}
	}
	var events []botEvent
	for _, d := range devices {
		if d.Self {
			continue
		}
		st := m.engine.devices[d.HostID]
		switch {
		case st == nil:
			m.engine.devices[d.HostID] = &botDeviceState{online: d.Online}
		case d.Online == st.online:
			st.pending = false
		case !st.pending:
			st.pending, st.since = true, now
		case now.Sub(st.since) >= botDeviceHold:
			st.online, st.pending = d.Online, false
			kind := agentproto.BotEventDeviceOffline
			if d.Online {
				kind = agentproto.BotEventDeviceOnline
			}
			events = append(events, botEvent{Kind: kind, Computer: d.Name})
		}
	}
	return events
}

// dispatchBotEvents starts the routines that wait for these events and keeps
// the events for the primary bot.
func (s *Service) dispatchBotEvents(events []botEvent) {
	if len(events) == 0 {
		return
	}
	self := s.thisComputerName()
	type match struct {
		routineID string
		filter    string
		events    []botEvent
	}
	var matches []match
	m := s.bots
	m.mu.Lock()
	for id, r := range m.routines {
		if !r.Routine.Enabled {
			continue
		}
		for _, t := range r.Routine.Triggers {
			if t.Type != agentproto.BotTriggerKongEvent {
				continue
			}
			var hit []botEvent
			for _, e := range events {
				if botTriggerMatches(t, e, self) {
					hit = append(hit, e)
				}
			}
			if len(hit) > 0 {
				matches = append(matches, match{id, t.Filter, hit})
			}
		}
	}
	s.keepNewsLocked(events)
	m.mu.Unlock()
	for _, hit := range matches {
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			if !s.passesBotFilter(hit.filter, hit.events) {
				return
			}
			_ = s.startBotRun(hit.routineID, botRunCause{kind: agentproto.BotTriggerKongEvent, text: describeBotEvents(hit.events, hit.filter)})
		}()
	}
}

// botTriggerMatches reports whether a Kong event trigger waits for e.
func botTriggerMatches(t agentproto.BotTrigger, e botEvent, self string) bool {
	if e.BotWork || !slices.Contains(t.Events, e.Kind) {
		return false
	}
	is := func(want string, have ...string) bool {
		return want == "" || slices.ContainsFunc(have, func(h string) bool { return h != "" && strings.EqualFold(want, h) })
	}
	return is(t.Session, e.SessionID, e.Session) && is(t.Project, e.ProjectID, e.Project) && is(t.Device, firstNonEmptyString(e.Computer, self))
}

// describeBotEvents says what happened, for the bot.
func describeBotEvents(events []botEvent, filter string) string {
	lines := make([]string, 0, len(events)+1)
	for _, e := range events {
		lines = append(lines, e.String())
	}
	out := strings.Join(lines, "\n- ")
	if filter != "" {
		out += fmt.Sprintf("\n- The trigger only wants: %s. If this is not that, end quietly.", filter)
	}
	return out
}

func (e botEvent) String() string {
	var sb strings.Builder
	switch e.Kind {
	case agentproto.BotEventDeviceOnline:
		return fmt.Sprintf("The computer %q came online.", e.Computer)
	case agentproto.BotEventDeviceOffline:
		return fmt.Sprintf("The computer %q went offline.", e.Computer)
	}
	fmt.Fprintf(&sb, "Session %q (%s", e.Session, e.SessionID)
	if e.Project != "" {
		fmt.Fprintf(&sb, ", project %q", e.Project)
	}
	if e.Computer != "" {
		fmt.Fprintf(&sb, ", on %q", e.Computer)
	}
	sb.WriteString(") ")
	switch e.Kind {
	case agentproto.BotEventSessionWaiting:
		sb.WriteString("is waiting for the user")
	case agentproto.BotEventSessionFailed:
		sb.WriteString("failed")
	default:
		sb.WriteString("finished")
	}
	if e.Detail != "" {
		sb.WriteString(": ")
		sb.WriteString(e.Detail)
	}
	return sb.String()
}

// passesBotFilter judges a plain-word filter with System One. Without System
// One the run starts, and the bot judges for itself.
func (s *Service) passesBotFilter(filter string, what any) bool {
	if filter == "" {
		return true
	}
	answers, ok := s.askBotJudge(map[string]any{"wanted": filter, "happened": what}, map[string]aiprovider.NoulQuestion{
		"matches": {
			Type:         "noul",
			Instructions: "Is anything in `happened` what `wanted` describes?",
			Criteria: map[string]string{
				"true":  "At least one entry is the kind of thing `wanted` describes.",
				"false": "Nothing in `happened` is what `wanted` describes.",
			},
		},
	})
	return !ok || answers["matches"]
}

// askBotJudge asks System One yes or no questions about state. ok is false
// when System One cannot answer.
func (s *Service) askBotJudge(state any, questions map[string]aiprovider.NoulQuestion) (answers map[string]bool, ok bool) {
	t := s.sched.triage
	if t == nil || !t.canQuerySystemOne(s.currentTime()) {
		return nil, false
	}
	eval, found := t.resolveSystemOneEvaluator()
	if !found {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(s.bots.ctx, systemOneTimeout)
	defer cancel()
	resp, err := eval.EvaluateNoul(ctx, aiprovider.NoulRequest{Model: systemOneModel, State: state, Questions: questions})
	if err != nil {
		t.noteSystemOneFailure(s.currentTime())
		s.diagEvent("agent", "bots.systemone_failed", map[string]any{"error": err.Error()})
		return nil, false
	}
	answers = make(map[string]bool, len(questions))
	for key := range questions {
		answers[key] = resp.Answers[key].Noul >= botFilterScore
	}
	return answers, true
}
