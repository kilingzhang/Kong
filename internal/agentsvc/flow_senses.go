//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/kongdb"
)

// Runs of Workflows wait for what Bots wait for (docs/specs/workflows.md 3.4),
// and the loop of the Bots looks for both: at the sessions and computers when
// something of theirs changed, and at a page or an app at its own pace. A run
// listens only while a node of it waits.

// flowWatch is what a run last saw of a page or an app it waits for.
type flowWatch struct {
	Text string `json:"text,omitempty"`
	// Seen says it was read once, so that a change can be told.
	Seen   bool   `json:"seen,omitempty"`
	NextMs int64  `json:"next_ms,omitempty"`
	Fails  int    `json:"fails,omitempty"`
	Error  string `json:"error,omitempty"`
	busy   bool
}

// trouble says why the watch sees nothing, once that is worth saying: when it
// never could, or did not several times in a row.
func (w flowWatch) trouble() string {
	if w.Fails > 0 && !w.Seen || w.Fails >= botWatchFailsShown {
		return w.Error
	}
	return ""
}

// A run is one of the readers whose places Kong keeps (bots_places.go).
func flowReader(l flow.Listen) string { return "flow:" + l.Flow }
func flowSource(l flow.Listen) string { return l.Visit + "/" + strconv.Itoa(l.Cond) }
func flowWatchKey(l flow.Listen) string {
	return flowReader(l) + "/" + flowSource(l)
}

// flowListens is what the runs here wait for to happen.
func (s *Service) flowListens() []flow.Listen {
	if mod := s.Flows(); mod != nil {
		return mod.Listens()
	}
	return nil
}

func listensForEvents(listens []flow.Listen) bool {
	return slices.ContainsFunc(listens, func(l flow.Listen) bool { return l.Sense.Type == agentproto.BotTriggerKongEvent })
}

// flowStartsListening has the loop look at once after a node began to wait.
func (s *Service) flowStartsListening(records []agentproto.FlowRecord) {
	if slices.ContainsFunc(records, func(r agentproto.FlowRecord) bool {
		return r.Kind == agentproto.FlowRecordFact && r.Fact.Pending
	}) {
		go s.wakeBotEngine() // the caller holds the lock of the runs
	}
}

// tickForFlows does the part of the loop runs need on a computer without
// bots, and returns when to look again.
func (s *Service) tickForFlows(now time.Time) time.Time {
	listens := s.flowListens()
	events := listensForEvents(listens)
	next := now.Add(botEngineMaxSleep)
	if events && s.FlowEngine() == nil {
		return next // it wakes the loop when it is there
	}
	m := s.bots
	m.mu.Lock()
	m.engine.forFlows = events
	if !events {
		// Nobody is looking, so whoever is first starts by taking stock.
		m.engine.sessions.known = false
	}
	observe := events && !now.Before(m.engine.observeAt)
	if observe {
		m.engine.observeAt = time.Time{}
	}
	observeAt := m.engine.observeAt
	m.mu.Unlock()
	var happened []botEvent
	if observe {
		happened = append(s.observeBotSessions(now), s.observeBotDevices(now)...)
	}
	if at := s.tendFlowSenses(now, happened); at.Before(next) {
		next = at
	}
	if events && !observeAt.IsZero() && observeAt.Before(next) {
		next = observeAt
	}
	return next
}

// tendFlowSenses tells the runs that wait what happened, and looks at the
// pages and apps they wait for. It returns when the next of those is due.
func (s *Service) tendFlowSenses(now time.Time, events []botEvent) time.Time {
	next := now.Add(botEngineMaxSleep)
	engine := s.FlowEngine()
	if engine == nil {
		return next
	}
	listens := s.flowListens()
	self := ""
	if len(events) > 0 {
		self = s.thisComputerName()
	}
	watched := map[string]bool{}
	for _, l := range listens {
		switch l.Sense.Type {
		case agentproto.BotTriggerKongEvent:
			for _, e := range events {
				if s.flowHears(l, e, self) {
					engine.Sensed(s.bots.ctx, l, sensedEvent(e))
					break
				}
			}
		case agentproto.BotTriggerWatch:
			watched[flowWatchKey(l)] = true
			if at := s.tendFlowWatch(now, l); !at.IsZero() && at.Before(next) {
				next = at
			}
		}
	}
	s.dropFlowWatches(watched)
	return next
}

// flowHears reports whether an event is what a run waits for. The run's own
// sessions and the work of bots are not, unless they are named.
func (s *Service) flowHears(l flow.Listen, e botEvent, self string) bool {
	if l.Sense.Session == "" {
		if e.BotWork {
			return false
		}
		if sess, _, ok := s.store.FindSession(e.SessionID); ok && sess.Schedulers.Flow != nil && sess.Schedulers.Flow.Flow == l.Flow {
			return false
		}
	}
	e.BotWork = false
	return botTriggerMatches(l.Sense.BotTrigger, e, self) && l.Sense.Holds(e.String())
}

// sensedEvent says an event as a run keeps it.
func sensedEvent(e botEvent) agentproto.FlowSensed {
	out := agentproto.FlowSensed{OK: true, Heard: e.Detail}
	switch e.Kind {
	case agentproto.BotEventDeviceOnline:
		out.Text = agentproto.FlowWhyOnline.Text(e.Computer)
	case agentproto.BotEventDeviceOffline:
		out.Text = agentproto.FlowWhyOffline.Text(e.Computer)
	case agentproto.BotEventSessionWaiting:
		out.Text = agentproto.FlowWhyIsWaiting.Text(e.Session)
	case agentproto.BotEventSessionFailed:
		out.Text = agentproto.FlowWhyDidFail.Text(e.Session)
	default:
		out.Text = agentproto.FlowWhyDone.Text(e.Session)
	}
	return out
}

// FlowSensed says how something a run waits for stands now. A session or a
// computer that is named holds as it is: who waits for a session that is
// finished has nothing to wait for. All else has to happen first.
func (s *Service) FlowSensed(l flow.Listen) agentproto.FlowSensed {
	switch l.Sense.Type {
	case agentproto.BotTriggerWatch:
		s.bots.mu.Lock()
		defer s.bots.mu.Unlock()
		if w := s.bots.engine.flowWatches[flowWatchKey(l)]; w != nil {
			return unreadWatch(l, w.trouble())
		}
	case agentproto.BotTriggerKongEvent:
		if l.Sense.Device != "" && l.Sense.Session == "" {
			if got, ok := s.computerStands(l); ok {
				return got
			}
		}
		if l.Sense.Session != "" {
			return s.sessionStands(l)
		}
	}
	return agentproto.FlowSensed{}
}

// computerStands judges a wait for a named computer to come or go.
func (s *Service) computerStands(l flow.Listen) (agentproto.FlowSensed, bool) {
	online, offline := slices.Contains(l.Sense.Events, agentproto.BotEventDeviceOnline), slices.Contains(l.Sense.Events, agentproto.BotEventDeviceOffline)
	if !online && !offline {
		return agentproto.FlowSensed{}, false
	}
	s.bots.mu.Lock()
	list := s.bots.devices
	s.bots.mu.Unlock()
	if list == nil {
		return agentproto.FlowSensed{}, false
	}
	for _, d := range list() {
		if !strings.EqualFold(d.Name, l.Sense.Device) {
			continue
		}
		if up := d.Online || d.Self; up && online {
			return sensedEvent(botEvent{Kind: agentproto.BotEventDeviceOnline, Computer: d.Name}), true
		} else if !up && offline {
			return sensedEvent(botEvent{Kind: agentproto.BotEventDeviceOffline, Computer: d.Name}), true
		}
		return agentproto.FlowSensed{}, true
	}
	return agentproto.FlowSensed{Text: agentproto.FlowWhyNoSuchHost.Text(l.Sense.Device)}, true
}

// sessionStands judges a wait for a named session.
func (s *Service) sessionStands(l flow.Listen) agentproto.FlowSensed {
	self, found := s.thisComputerName(), false
	for _, sess := range s.watchedSessions() {
		e := botEvent{SessionID: sess.ID, Session: firstNonEmptyString(strings.TrimSpace(sess.Title), "Untitled session"), ProjectID: sess.ProjectID, Project: sess.project, Computer: sess.computer}
		t := l.Sense.BotTrigger
		for _, e.Kind = range t.Events {
			if botTriggerMatches(t, e, self) {
				found = true
			}
		}
		if e.Kind, e.Detail = standingOf(sess.Session); e.Kind != "" && botTriggerMatches(t, e, self) && l.Sense.Holds(e.String()) {
			return sensedEvent(e)
		}
	}
	if !found {
		return agentproto.FlowSensed{Text: agentproto.FlowWhyNoSuchChat.Text(l.Sense.Session)}
	}
	return agentproto.FlowSensed{}
}

// standingOf is the event a session stands at: it waits, it failed, or it
// has finished and does nothing now. It is "" while the session works, or
// has not worked yet.
func standingOf(sess agentproto.Session) (kind, detail string) {
	k := markBotSession(sess)
	switch {
	case k.Pending != "":
		return agentproto.BotEventSessionWaiting, describeBotPending(sess.TopPending)
	case k.Failure != "":
		return agentproto.BotEventSessionFailed, k.Failure
	case k.Turn == "" || sess.Status != "idle":
		return "", ""
	case sess.Triage.TestStatus == "failed":
		return agentproto.BotEventSessionFailed, describeBotTurn(sess.Triage)
	}
	return agentproto.BotEventSessionFinished, describeBotTurn(sess.Triage)
}

func unreadWatch(l flow.Listen, why string) agentproto.FlowSensed {
	if why == "" {
		return agentproto.FlowSensed{}
	}
	return agentproto.FlowSensed{Text: agentproto.FlowWhyUnread.Text(l.Sense.WatchedName(), why)}
}

// tendFlowWatch looks at a page or an app a run waits for when that is due,
// and returns when it is next. Each look runs on its own.
func (s *Service) tendFlowWatch(now time.Time, l flow.Listen) time.Time {
	m, key := s.bots, flowWatchKey(l)
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.engine.flowWatches[key]
	if w == nil {
		w = s.keptFlowWatch(l)
		if m.engine.flowWatches == nil {
			m.engine.flowWatches = map[string]*flowWatch{}
		}
		m.engine.flowWatches[key] = w
	}
	switch {
	case w.busy || l.Paused || m.closed:
		return time.Time{}
	case w.NextMs > now.UnixMilli():
		return time.UnixMilli(w.NextMs)
	}
	w.busy = true
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		s.lookForFlow(l)
	}()
	return time.Time{}
}

// keptFlowWatch is what was seen before Kong restarted.
func (s *Service) keptFlowWatch(l flow.Listen) *flowWatch {
	w := &flowWatch{}
	rows, _ := s.db.ListBotPlaces(flowReader(l))
	for _, r := range rows {
		if r.Source == flowSource(l) {
			_ = json.Unmarshal([]byte(r.Mark), w)
		}
	}
	return w
}

// lookForFlow reads a page or an app once and tells the run when that is what
// it waits for.
func (s *Service) lookForFlow(l flow.Listen) {
	m, t := s.bots, l.Sense.BotTrigger
	text, err := s.readBotWatch(m.ctx, t)
	now := s.currentTime()
	m.mu.Lock()
	w := m.engine.flowWatches[flowWatchKey(l)]
	if w == nil || m.closed {
		m.mu.Unlock()
		return
	}
	before, was := *w, w.trouble()
	w.busy, w.NextMs = false, now.Add(time.Duration(t.EveryMinutes)*time.Minute).UnixMilli()
	if err != nil {
		w.Fails, w.Error = w.Fails+1, agentproto.TruncateRunes(firstLine(err.Error()), botChangeDetailRunes)
	} else {
		w.Text, w.Seen, w.Fails, w.Error = text, true, 0, ""
	}
	after := *w
	m.mu.Unlock()

	if got, ok := sensedPage(l, before, after, err == nil); ok {
		if engine := s.FlowEngine(); engine != nil {
			engine.Sensed(m.ctx, l, got)
			return // what was seen is told, and nothing waits for more
		}
	} else if after.trouble() != was {
		if engine := s.FlowEngine(); engine != nil {
			engine.Sensed(m.ctx, l, unreadWatch(l, after.trouble()))
		}
	}
	if raw, jsonErr := json.Marshal(after); jsonErr == nil {
		if err := s.db.PutBotPlaces([]kongdb.BotPlaceRow{{Reader: flowReader(l), Source: flowSource(l), Mark: string(raw), AtMs: now.UnixMilli()}}); err != nil {
			s.diagEvent("agent", "flow.watch_save_failed", map[string]any{"flow_id": l.Flow, "error": err.Error()})
		}
	}
}

// sensedPage says whether what was read is what the run waits for: with shows
// a page that shows it, else one that shows something else than before.
func sensedPage(l flow.Listen, before, after flowWatch, read bool) (agentproto.FlowSensed, bool) {
	name := l.Sense.WatchedName()
	switch {
	case !read:
		return agentproto.FlowSensed{}, false
	case l.Sense.Shows != nil:
		if !l.Sense.Holds(after.Text) {
			return agentproto.FlowSensed{}, false
		}
		return agentproto.FlowSensed{OK: true, Text: agentproto.FlowWhyPageShows.Text(name), Heard: matchedLines(l.Sense.Shows, after.Text)}, true
	case !before.Seen || before.Text == after.Text:
		return agentproto.FlowSensed{}, false
	}
	added, removed := diffBotWatchLines(before.Text, after.Text)
	if len(added) == 0 {
		return agentproto.FlowSensed{OK: true, Text: agentproto.FlowWhyPageGone.Text(name), Heard: strings.Join(removed, "\n")}, true
	}
	return agentproto.FlowSensed{OK: true, Text: agentproto.FlowWhyPageNew.Text(name), Heard: strings.Join(added, "\n")}, true
}

// matchedLines are the lines that show what was looked for, or what matched
// over several of them.
func matchedLines(re *regexp.Regexp, text string) string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if re.MatchString(line) && len(out) < maxBotWatchLines {
			out = append(out, agentproto.TruncateRunes(line, botChangeDetailRunes))
		}
	}
	if len(out) == 0 {
		return agentproto.TruncateRunes(re.FindString(text), botChangeDetailRunes)
	}
	return strings.Join(out, "\n")
}

// dropFlowWatches forgets what nobody waits for any more.
func (s *Service) dropFlowWatches(watched map[string]bool) {
	m := s.bots
	var gone []string
	m.mu.Lock()
	for key := range m.engine.flowWatches {
		if !watched[key] {
			delete(m.engine.flowWatches, key)
			gone = append(gone, key)
		}
	}
	m.mu.Unlock()
	for _, key := range gone {
		reader, source, _ := strings.Cut(key, "/")
		if err := s.db.DeleteBotPlaces(reader, source); err != nil {
			s.diagEvent("agent", "flow.watch_drop_failed", map[string]any{"error": err.Error()})
		}
	}
}

// TriggerFlowWebhook hands a request to the run whose address it names. found
// is false when there is none, so the request may be for something else.
func (s *Service) TriggerFlowWebhook(ctx context.Context, id, key string, req WebhookRequest) (status int, found bool) {
	if s == nil {
		return 0, false
	}
	engine := s.FlowEngine()
	if engine == nil {
		return 0, false
	}
	return engine.Call(ctx, strings.TrimSpace(id), key, firstNonEmptyString(strings.TrimSpace(req.BodyText), RedactWebhookQuery(req.Query)))
}

// FlowAddress is the address of a path on this computer's Kong server.
func (s *Service) FlowAddress(path string) string {
	if base := s.webhookBaseURL(); base != "" {
		return base + path
	}
	return ""
}
