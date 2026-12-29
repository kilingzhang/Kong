//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongdb"
	"slices"
	"sort"
	"strings"
	"time"
)

// A routine is an instruction a bot runs on its own, started by a schedule,
// a Kong event, a webhook, or a change in something it watches. Routines have
// their own records and engine, apart from the user's scheduled tasks: a
// scheduled task starts a session of the user's, a routine wakes a bot.

// errBotRoutineNotFound reports a routine that does not exist.
var errBotRoutineNotFound = &agentproto.BotInvalidError{Field: "id", Reason: "no routine with this ID"}

// botRoutineRecord is a routine as bot_routines stores it.
type botRoutineRecord struct {
	Routine    agentproto.BotRoutine      `json:"routine"`
	Runs       []agentproto.BotRoutineRun `json:"runs,omitempty"` // oldest first
	WebhookKey string                     `json:"webhook_key,omitempty"`
	// NextMs is when each schedule trigger starts the routine next, by trigger ID.
	NextMs map[string]int64 `json:"next_ms,omitempty"`
	// Watches is what each watch trigger last saw, by trigger ID.
	Watches map[string]*botWatchState `json:"watches,omitempty"`
	// Moved says the bot moved the routine from a schedule onto another
	// trigger; KeepSchedule that the user moved it back, so it stays there.
	Moved        bool `json:"moved,omitempty"`
	KeepSchedule bool `json:"keep_schedule,omitempty"`
	// Notes is what the last run kept for the next one, and HoldUntilMs the
	// time before which no schedule or watch starts the routine, as that run
	// asked. Both are set with keep.
	Notes       string `json:"notes,omitempty"`
	HoldUntilMs int64  `json:"hold_until_ms,omitempty"`
	// Reworded says Kong offered this routine's text in today's words.
	Reworded bool `json:"reworded,omitempty"`

	rewordTries int
	rewordAt    time.Time // when the next try may begin

	waiting []botRunCause // what else started the routine while a run was on
}

// running returns the run under way, if any.
func (r *botRoutineRecord) running() *agentproto.BotRoutineRun {
	for i := len(r.Runs) - 1; i >= 0; i-- {
		if r.Runs[i].Status == agentproto.BotRunRunning {
			return &r.Runs[i]
		}
	}
	return nil
}

// loadBotRoutines reads the routines. A run left running when Kong stopped
// goes on with its helper, which waits or works on; tendBotRuns ends one
// whose helper is gone.
func (s *Service) loadBotRoutines() {
	rows, err := s.db.ListBotRoutines()
	if err != nil {
		s.diagEvent("agent", "bots.routines_load_failed", map[string]any{"error": err.Error()})
		return
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	nowMs := s.currentTime().UnixMilli()
	for _, row := range rows {
		var r botRoutineRecord
		if json.Unmarshal([]byte(row.DataJSON), &r) != nil || r.Routine.ID == "" {
			continue
		}
		if m.bots[r.Routine.BotID] == nil {
			_ = s.db.DeleteBotRoutine(row.ID)
			continue
		}
		m.routines[r.Routine.ID] = &r
		changed := false
		for i := range r.Routine.Triggers {
			// A schedule saved when time alone could start a routine more often.
			if t := &r.Routine.Triggers[i]; t.Type == agentproto.BotTriggerSchedule && t.EveryMinutes > 0 && t.EveryMinutes < agentproto.MinBotScheduleEveryMinutes {
				t.EveryMinutes, changed = agentproto.MinBotScheduleEveryMinutes, true
			}
		}
		if run := r.running(); run != nil {
			run.StartedAtMs, changed = nowMs, true
		}
		if changed {
			s.saveBotRoutineLocked(&r)
		}
	}
}

// saveBotRoutineLocked writes one routine. Callers hold m.mu.
func (s *Service) saveBotRoutineLocked(r *botRoutineRecord) {
	if s.db == nil {
		return
	}
	raw, err := json.Marshal(r)
	if err == nil {
		err = s.db.PutBotRoutine(kongdb.BotRoutineRow{ID: r.Routine.ID, BotID: r.Routine.BotID, DataJSON: string(raw), UpdatedMs: s.currentTime().UnixMilli()})
	}
	if err != nil {
		s.diagEvent("agent", "bots.routine_save_failed", map[string]any{"routine_id": r.Routine.ID, "error": err.Error()})
	}
}

func (s *Service) dropBotRoutineLocked(id string) {
	delete(s.bots.routines, id)
	if s.db != nil {
		if err := s.db.DeleteBotRoutine(id); err != nil {
			s.diagEvent("agent", "bots.routine_delete_failed", map[string]any{"routine_id": id, "error": err.Error()})
		}
	}
}

// botRoutines lists a bot's routines, oldest first.
func (s *Service) botRoutines(botID string) []agentproto.BotRoutine {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []agentproto.BotRoutine
	for _, v := range s.botRoutineViewsLocked(botID) {
		out = append(out, v.BotRoutine)
	}
	return out
}

func (s *Service) botRoutineViewsLocked(botID string) []agentproto.BotRoutineView {
	var out []agentproto.BotRoutineView
	for _, r := range s.bots.routines {
		if r.Routine.BotID == botID {
			out = append(out, botRoutineView(r))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAtMs != out[j].CreatedAtMs {
			return out[i].CreatedAtMs < out[j].CreatedAtMs
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func botRoutineView(r *botRoutineRecord) agentproto.BotRoutineView {
	v := agentproto.BotRoutineView{BotRoutine: r.Routine.Clone(), Running: r.running() != nil}
	if len(r.Runs) > 0 {
		last := r.Runs[len(r.Runs)-1]
		v.LastRun = &last
	}
	if r.Routine.Enabled {
		for _, at := range r.NextMs {
			if v.NextRunAtMs == 0 || at < v.NextRunAtMs {
				v.NextRunAtMs = at
			}
		}
	}
	for _, t := range r.Routine.Triggers {
		if st := r.Watches[t.ID]; st != nil && st.Fails >= botWatchFailsShown {
			v.WatchError = st.Error
		}
	}
	return v
}

// BotRoutineDetail returns one routine with its run history and webhook.
func (s *Service) BotRoutineDetail(id string) (agentproto.BotRoutineDetail, error) {
	base := s.webhookBaseURL()
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.routines[strings.TrimSpace(id)]
	if r == nil {
		return agentproto.BotRoutineDetail{}, errBotRoutineNotFound
	}
	out := agentproto.BotRoutineDetail{BotRoutineView: botRoutineView(r), Runs: []agentproto.BotRoutineRun{}}
	for i := len(r.Runs) - 1; i >= 0; i-- {
		out.Runs = append(out.Runs, r.Runs[i])
	}
	if r.hasWebhook() {
		out.Webhook = &agentproto.BotWebhook{Path: scheduledTaskWebhookRoutePrefix + "/" + r.Routine.ID, Key: r.WebhookKey}
		if base != "" {
			out.Webhook.URL = base + out.Webhook.Path
		}
	}
	return out, nil
}

func (r *botRoutineRecord) hasWebhook() bool {
	return slices.ContainsFunc(r.Routine.Triggers, func(t agentproto.BotTrigger) bool { return t.Type == agentproto.BotTriggerWebhook })
}

// SaveBotRoutine creates a routine when in.ID is empty and updates it
// otherwise. Each new or changed watch runs once first: what it sees counts as
// already seen, and a watch that cannot be checked is refused.
func (s *Service) SaveBotRoutine(ctx context.Context, in agentproto.BotRoutineSaveInput) (agentproto.BotRoutineView, error) {
	m := s.bots
	nowMs := s.currentTime().UnixMilli()
	in.ID = strings.TrimSpace(in.ID)
	next := agentproto.BotRoutine{ID: in.ID, BotID: strings.TrimSpace(in.BotID), Enabled: true, CreatedAtMs: nowMs}
	var prev agentproto.BotRoutine
	watches := map[string]*botWatchState{}
	m.mu.Lock()
	if in.ID != "" {
		r := m.routines[in.ID]
		if r == nil {
			m.mu.Unlock()
			return agentproto.BotRoutineView{}, errBotRoutineNotFound
		}
		prev = r.Routine.Clone()
		next = r.Routine.Clone()
		for id, st := range r.Watches {
			cp := *st
			watches[id] = &cp
		}
	} else {
		if m.bots[next.BotID] == nil {
			m.mu.Unlock()
			return agentproto.BotRoutineView{}, agentproto.ErrBotNotFound
		}
		count := 0
		for _, r := range m.routines {
			if r.Routine.BotID == next.BotID {
				count++
			}
		}
		if count >= agentproto.MaxBotRoutines {
			m.mu.Unlock()
			return agentproto.BotRoutineView{}, &agentproto.BotInvalidError{Field: "routines", Reason: fmt.Sprintf("a bot has at most %d; delete one first", agentproto.MaxBotRoutines)}
		}
		next.ID = newBotRandomID(agentproto.BotRoutineIDPrefix, 12)
	}
	pages := 0
	for id, r := range m.routines {
		if id != next.ID {
			pages += countBotWatchedPages(r.Routine.Triggers)
		}
	}
	m.mu.Unlock()

	if in.Name != nil {
		next.Name = *in.Name
	}
	if in.Instruction != nil {
		next.Instruction = *in.Instruction
	}
	if in.Triggers != nil {
		next.Triggers = in.Triggers
	}
	if in.Flow != nil {
		flow, err := s.pickedRoutineFlow(in.Flow, prev.Flow)
		if err != nil {
			return agentproto.BotRoutineView{}, err
		}
		next.Flow = flow
	}
	if in.Enabled != nil {
		next.Enabled = *in.Enabled
	}
	next, err := agentproto.ValidateBotRoutine(next)
	if err != nil {
		return agentproto.BotRoutineView{}, err
	}
	if pages += countBotWatchedPages(next.Triggers); pages > agentproto.MaxBotWatchedPages {
		return agentproto.BotRoutineView{}, &agentproto.BotInvalidError{Field: "triggers", Reason: fmt.Sprintf("bots watch at most %d web pages in all", agentproto.MaxBotWatchedPages)}
	}
	assignBotTriggerIDs(next.Triggers, prev.Triggers)
	for id := range watches {
		if !slices.ContainsFunc(next.Triggers, func(t agentproto.BotTrigger) bool { return t.ID == id }) {
			delete(watches, id)
		}
	}
	for _, t := range next.Triggers {
		if t.Type != agentproto.BotTriggerWatch || watches[t.ID] != nil {
			continue
		}
		text, err := s.readBotWatch(ctx, t)
		if err != nil {
			return agentproto.BotRoutineView{}, &agentproto.BotInvalidError{Field: "watch", Reason: "the first check failed: " + err.Error()}
		}
		watches[t.ID] = newBotWatchState(text, s.currentTime(), t)
	}
	key := ""
	if key, err = generateSecureToken(32); err != nil {
		return agentproto.BotRoutineView{}, err
	}
	next.UpdatedAtMs = nowMs

	m.mu.Lock()
	r := m.routines[next.ID]
	switch {
	case r == nil && in.ID != "", m.bots[next.BotID] == nil:
		m.mu.Unlock()
		return agentproto.BotRoutineView{}, errBotRoutineNotFound // deleted meanwhile
	case r == nil:
		r = &botRoutineRecord{}
		m.routines[next.ID] = r
	}
	r.Routine, r.Watches = next, watches
	if r.hasWebhook() && r.WebhookKey == "" {
		r.WebhookKey = key
	} else if !r.hasWebhook() {
		r.WebhookKey = ""
	}
	s.scheduleBotRoutineLocked(r, prev.Enabled != next.Enabled)
	s.saveBotRoutineLocked(r)
	view := botRoutineView(r)
	m.mu.Unlock()
	s.wakeBotEngine()
	s.notifyBotsChanged()
	return view, nil
}

func countBotWatchedPages(triggers []agentproto.BotTrigger) int {
	n := 0
	for _, t := range triggers {
		if t.Type == agentproto.BotTriggerWatch && t.URL != "" {
			n++
		}
	}
	return n
}

// assignBotTriggerIDs gives every trigger an ID. A trigger that did not change
// keeps the one it had, with its next run and what it last saw.
func assignBotTriggerIDs(next, prev []agentproto.BotTrigger) {
	same := func(a, b agentproto.BotTrigger) bool {
		a.ID, b.ID = "", ""
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		return string(x) == string(y)
	}
	used := map[string]bool{}
	for i := range next {
		next[i].ID = ""
		for _, p := range prev {
			if p.ID != "" && !used[p.ID] && same(next[i], p) {
				next[i].ID = p.ID
				used[p.ID] = true
				break
			}
		}
	}
	for i := range next {
		if next[i].ID == "" {
			next[i].ID = newBotRandomID("t_", 8)
		}
	}
}

// scheduleBotRoutineLocked works out when each schedule trigger is next due.
// Known times stay unless restart is true, so saving a routine or restarting
// Kong never moves them. Callers hold m.mu.
func (s *Service) scheduleBotRoutineLocked(r *botRoutineRecord, restart bool) {
	if !r.Routine.Enabled {
		r.NextMs = nil
		return
	}
	now := s.currentTime().In(s.botLocationLocked())
	next := map[string]int64{}
	for _, t := range r.Routine.Triggers {
		if t.Type != agentproto.BotTriggerSchedule {
			continue
		}
		if at, ok := r.NextMs[t.ID]; ok && !restart {
			next[t.ID] = at
			continue
		}
		if at := agentproto.NextScheduledRunAt(t.Schedule(), now); at != nil {
			next[t.ID] = at.UnixMilli()
		}
	}
	r.NextMs = next
}

// rescheduleBotRoutinesLocked works every schedule out again after a time zone change.
func (s *Service) rescheduleBotRoutinesLocked() {
	for _, r := range s.bots.routines {
		s.scheduleBotRoutineLocked(r, true)
		s.saveBotRoutineLocked(r)
	}
}

// EnableBotRoutine pauses or resumes a routine.
func (s *Service) EnableBotRoutine(id string, enabled bool) error {
	if id = strings.TrimSpace(id); id == "" {
		return errBotRoutineNotFound
	}
	_, err := s.SaveBotRoutine(s.bots.ctx, agentproto.BotRoutineSaveInput{ID: id, Enabled: &enabled})
	return err
}

// DeleteBotRoutine removes a routine.
func (s *Service) DeleteBotRoutine(id string) error {
	m := s.bots
	m.mu.Lock()
	if m.routines[strings.TrimSpace(id)] == nil {
		m.mu.Unlock()
		return errBotRoutineNotFound
	}
	s.dropBotRoutineLocked(strings.TrimSpace(id))
	m.mu.Unlock()
	s.notifyBotsChanged()
	return nil
}

// botRoutineToolArgs is a routine tool call.
type botRoutineToolArgs struct {
	Action  string `json:"action"`
	ID      string `json:"id,omitempty"`
	Routine *struct {
		Name        *string                 `json:"name"`
		Instruction *string                 `json:"instruction"`
		Triggers    []agentproto.BotTrigger `json:"triggers"`
		botRoutineFlowArg
	} `json:"routine,omitempty"`
}

// HandleBotRoutine runs a routine tool call from a bot's chat. In a turn the
// user did not start, the bot may only pause a routine or move one from its
// schedule onto a trigger; anything else it offers with bot_offer.
func (s *Service) HandleBotRoutine(ctx context.Context, sessionID string, raw json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfChat(sessionID, "routine")
	if err != nil {
		return nil, err
	}
	var args botRoutineToolArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "args", Reason: err.Error()}
	}
	args.Action, args.ID = strings.TrimSpace(args.Action), strings.TrimSpace(args.ID)
	directed := s.TurnUserDirected(sessionID)
	var has *agentproto.BotRoutineFlow
	if args.ID != "" {
		m := s.bots
		m.mu.Lock()
		r := m.routines[args.ID]
		mine := r != nil && r.Routine.BotID == b.ID
		if mine {
			has = r.Routine.Flow.Clone()
		}
		m.mu.Unlock()
		if !mine {
			return nil, errBotRoutineNotFound
		}
	} else if args.Action != "list" && args.Action != "save" {
		return nil, &agentproto.BotInvalidError{Field: "id", Reason: "say which routine"}
	}
	switch args.Action {
	case "list":
	case "save":
		in := agentproto.BotRoutineSaveInput{ID: args.ID, BotID: b.ID}
		if args.Routine == nil {
			return nil, &agentproto.BotInvalidError{Field: "routine", Reason: "required"}
		}
		in.Name, in.Instruction, in.Triggers = args.Routine.Name, args.Routine.Instruction, args.Routine.Triggers
		if in.Flow, err = s.routineFlowSet(ctx, args.Routine.botRoutineFlowArg, has); err != nil {
			return nil, err
		}
		if err := s.saveBotRoutineFromChat(ctx, in, directed); err != nil {
			return nil, err
		}
	case "pause", "resume", "test", "delete":
		if !directed && args.Action != "pause" {
			return nil, errBotNotAsked
		}
		switch args.Action {
		case "pause", "resume":
			err = s.EnableBotRoutine(args.ID, args.Action == "resume")
		case "test":
			err = s.TestBotRoutine(args.ID)
		case "delete":
			err = s.DeleteBotRoutine(args.ID)
		}
		if err != nil {
			return nil, err
		}
	default:
		return nil, &agentproto.BotInvalidError{Field: "action", Reason: "use list, save, pause, resume, test, or delete"}
	}
	return s.botRoutineToolResult(b.ID)
}

// errBotNotAsked is the refusal for what only the user may start.
var errBotNotAsked = errors.New("the user did not ask for this in this turn. Suggest it with bot_offer instead, so they can say yes")

// saveBotRoutineFromChat saves what the bot asked for, and keeps track of
// routines it moved off their schedule so one the user moved back stays.
func (s *Service) saveBotRoutineFromChat(ctx context.Context, in agentproto.BotRoutineSaveInput, directed bool) error {
	onSchedule := func(ts []agentproto.BotTrigger) bool {
		return slices.ContainsFunc(ts, func(t agentproto.BotTrigger) bool { return t.Type == agentproto.BotTriggerSchedule })
	}
	m := s.bots
	var was, moved, keep bool
	if in.ID != "" {
		m.mu.Lock()
		if r := m.routines[in.ID]; r != nil {
			was, moved, keep = onSchedule(r.Routine.Triggers), r.Moved, r.KeepSchedule
		}
		m.mu.Unlock()
	}
	moving := in.ID != "" && in.Triggers != nil && was && !onSchedule(in.Triggers)
	if !directed {
		switch {
		case !moving || in.Name != nil || in.Instruction != nil || in.Flow != nil:
			return errBotNotAsked
		case keep:
			return errors.New("the user moved this routine back to its schedule. Leave it there")
		}
	}
	view, err := s.SaveBotRoutine(ctx, in)
	if err != nil || in.ID == "" || in.Triggers == nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.routines[view.ID]; r != nil {
		switch {
		case moving && !directed:
			r.Moved = true
		case directed && moved && onSchedule(in.Triggers):
			r.Moved, r.KeepSchedule = false, true
		case directed && moving:
			r.KeepSchedule = false
		}
		s.saveBotRoutineLocked(r)
	}
	return nil
}

func (s *Service) botRoutineToolResult(botID string) (json.RawMessage, error) {
	type row struct {
		agentproto.BotRoutineView
		NextRunAt string `json:"next_run_at,omitempty"`
	}
	m := s.bots
	m.mu.Lock()
	views := s.botRoutineViewsLocked(botID)
	loc := s.botLocationLocked()
	m.mu.Unlock()
	rows := make([]row, 0, len(views))
	for _, v := range views {
		r := row{BotRoutineView: v}
		if v.NextRunAtMs > 0 {
			r.NextRunAt = time.UnixMilli(v.NextRunAtMs).In(loc).Format(time.RFC3339)
		}
		rows = append(rows, r)
	}
	return json.Marshal(map[string]any{"routines": rows, "now": s.currentTime().In(loc).Format(time.RFC3339), "time_zone": loc.String()})
}

// botOfChat returns the bot whose chat sessionID is.
func (s *Service) botOfChat(sessionID, tool string) (agentproto.Bot, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.Bot{}, ErrSessionNotFound
	}
	if !sess.IsBotChat() {
		return agentproto.Bot{}, &agentproto.BotInvalidError{Field: "session", Reason: tool + " is only for a bot's chat"}
	}
	b, ok := s.Bot(sess.BotID)
	if !ok {
		return agentproto.Bot{}, agentproto.ErrBotNotFound
	}
	return b, nil
}
