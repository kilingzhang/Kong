//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/aiprovider"
	"kong/locales"
	"math/rand/v2"
	"slices"
	"strings"
	"time"
)

// The heartbeat is a bot's interval routine that wakes it to go over what
// changed in the user's sessions and its watch list. Kong does the cheap part
// first: it compares every session with what the bot saw at its last
// heartbeat and works out which watch items are due. When nothing changed and
// nothing is due, the heartbeat ends without any model. When something
// changed, System One (Jev) judges whether it matters. Only then does the
// bot's own model run, with the changes in its prompt.

const (
	// botHeartbeatWakeScore is the System One score at or above which a change wakes the bot.
	botHeartbeatWakeScore = 0.5
	// botHeartbeatMaxChanges caps the changes one heartbeat carries.
	botHeartbeatMaxChanges = 20
	// botHeartbeatDetailRunes caps each change's detail.
	botHeartbeatDetailRunes = 300
	// botHeartbeatNudgeGap is the least time between an event heartbeat and the previous heartbeat.
	botHeartbeatNudgeGap = 5 * time.Minute
)

// scheduledTriggerEvent runs a heartbeat early because something happened in a session.
const scheduledTriggerEvent = "event"

// botHeartbeatNudgeDelay gathers a burst of session events into one early heartbeat. Tests shorten it.
var botHeartbeatNudgeDelay = 90 * time.Second

// Heartbeat change events, as System One and the bot read them.
const (
	botHeartbeatWaiting  = "waiting_on_user"
	botHeartbeatFailed   = "failed"
	botHeartbeatFinished = "finished"
)

// assistantHeartbeatPrompt heads every heartbeat prompt; Kong appends what changed and the watch list.
const assistantHeartbeatPrompt = `Heartbeat. Go over what changed in my sessions and your watch list below.
Tell me only about work that is stuck, failing, or waiting on me, and anything a watch item asks about.
Look at a due watch item now. Remove a watch item with bot_watch once it is done.
If nothing needs me, report "nothing".`

// botHeartbeatState is one bot's heartbeat memory, kept in bots_meta.
type botHeartbeatState struct {
	Watch []agentproto.BotWatchItem `json:"watch,omitempty"`
	// Seen holds what each session looked like at the last heartbeat. Nil
	// means no heartbeat has looked yet, so the next one only takes stock.
	Seen        map[string]botSessionMark `json:"seen"`
	LastAtMs    int64                     `json:"last_at_ms,omitempty"`
	LastWoke    bool                      `json:"last_woke,omitempty"`
	Day         string                    `json:"day,omitempty"` // local "YYYY-MM-DD" the counts belong to
	ChecksToday int                       `json:"checks_today,omitempty"`
	WakesToday  int                       `json:"wakes_today,omitempty"`
}

// botSessionMark is what a heartbeat remembers of a session: the request it
// waits on, its latest settled turn, and its failure. A session merely
// starting or running is not a change.
type botSessionMark struct {
	Pending string `json:"p,omitempty"`
	Turn    string `json:"t,omitempty"`
	Failure string `json:"f,omitempty"`
}

// botHeartbeatChange is one session change since the last heartbeat.
type botHeartbeatChange struct {
	SessionID string `json:"-"`
	Session   string `json:"session"`
	Computer  string `json:"computer,omitempty"` // another of the user's computers; empty for this one
	Event     string `json:"event"`
	Detail    string `json:"detail,omitempty"`
}

// botHeartbeatPlan is what one heartbeat decided before any model ran.
type botHeartbeatPlan struct {
	botID   string
	wake    bool
	why     string // quiet | first | due | systemone | systemone_no | fallback | fallback_no | manual
	changes []botHeartbeatChange
	due     []string // IDs of watch items due for an outside look
	seen    map[string]botSessionMark
	prompt  string
}

// heartbeatWatchesSession reports whether heartbeats look at a session: every
// live session the user sees, but not bot chats or hidden children.
func heartbeatWatchesSession(sess agentproto.Session) bool {
	return sess.ArchivedAt == nil && !sess.IsBotChat() && !sess.IsHiddenChild() && !sess.IsCreation()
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

// diffBotSessions compares sessions with what the last heartbeat saw. It
// returns the changes, most urgent first, and the marks to remember.
func diffBotSessions(seen map[string]botSessionMark, sessions []computerSession) ([]botHeartbeatChange, map[string]botSessionMark) {
	next := make(map[string]botSessionMark, len(sessions))
	var changes []botHeartbeatChange
	for _, sess := range sessions {
		k := markBotSession(sess.Session)
		next[sess.ID] = k
		prev := seen[sess.ID]
		c := botHeartbeatChange{SessionID: sess.ID, Session: firstNonEmptyString(strings.TrimSpace(sess.Title), sess.ID), Computer: sess.computer}
		switch {
		case k.Pending != "" && k.Pending != prev.Pending:
			c.Event, c.Detail = botHeartbeatWaiting, describeBotPending(sess.TopPending)
		case k.Failure != "" && (k.Failure != prev.Failure || k.Turn != prev.Turn):
			c.Event, c.Detail = botHeartbeatFailed, k.Failure
		case k.Turn != "" && k.Turn != prev.Turn:
			c.Event, c.Detail = botHeartbeatFinished, describeBotTurn(sess.Triage)
			if sess.Triage.TestStatus == "failed" {
				c.Event = botHeartbeatFailed
			}
		default:
			continue
		}
		c.Detail = agentproto.TruncateRunes(c.Detail, botHeartbeatDetailRunes)
		changes = append(changes, c)
	}
	rank := map[string]int{botHeartbeatWaiting: 0, botHeartbeatFailed: 1, botHeartbeatFinished: 2}
	slices.SortStableFunc(changes, func(a, b botHeartbeatChange) int { return rank[a.Event] - rank[b.Event] })
	if len(changes) > botHeartbeatMaxChanges {
		changes = changes[:botHeartbeatMaxChanges]
	}
	return changes, next
}

func describeBotPending(p *agentproto.PendingRequestSummary) string {
	if p == nil {
		return "a request"
	}
	what := firstNonEmptyString(strings.TrimSpace(p.Command), strings.TrimSpace(p.ToolName), strings.TrimSpace(p.TargetPath), strings.TrimSpace(p.Reason))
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

// botWatchDue lists the watch items due for an outside look at now.
func botWatchDue(watch []agentproto.BotWatchItem, now time.Time) []string {
	var due []string
	for _, w := range watch {
		if w.EveryMinutes <= 0 {
			continue
		}
		last := max(w.LastCheckedMs, w.AddedAtMs)
		if now.UnixMilli()-last >= int64(w.EveryMinutes)*int64(time.Minute/time.Millisecond) {
			due = append(due, w.ID)
		}
	}
	return due
}

// isBotHeartbeat reports whether task is its bot's heartbeat.
func (s *Service) isBotHeartbeat(task agentproto.ScheduledTask) bool {
	if task.BotID == "" {
		return false
	}
	b, ok := s.Bot(task.BotID)
	return ok && b.HeartbeatTaskID == task.ID
}

// planBotHeartbeat decides whether this heartbeat wakes the bot. A manual run
// always wakes it.
func (s *Service) planBotHeartbeat(ctx context.Context, task agentproto.ScheduledTask, manual bool) botHeartbeatPlan {
	now := s.currentTime()
	plan := botHeartbeatPlan{botID: task.BotID}
	m := s.bots
	m.mu.Lock()
	var watch []agentproto.BotWatchItem
	var seen map[string]botSessionMark
	if st := m.meta.Heartbeats[task.BotID]; st != nil {
		watch = slices.Clone(st.Watch)
		seen = st.Seen
	}
	m.mu.Unlock()

	plan.changes, plan.seen = diffBotSessions(seen, s.heartbeatSessions())
	plan.due = botWatchDue(watch, now)
	first := seen == nil
	if first {
		// The first heartbeat only takes stock, so work from before it is not news.
		plan.changes = nil
	}
	switch {
	case manual:
		plan.wake, plan.why = true, "manual"
	case len(plan.due) > 0:
		plan.wake, plan.why = true, "due"
	case first:
		plan.why = "first"
	case len(plan.changes) == 0:
		plan.why = "quiet"
	default:
		if wake, ok := s.askSystemOneAboutHeartbeat(ctx, watch, plan.changes); ok {
			plan.wake, plan.why = wake, "systemone"
			if !wake {
				plan.why = "systemone_no"
			}
		} else {
			plan.wake, plan.why = botHeartbeatFallbackWake(watch, plan.changes), "fallback"
			if !plan.wake {
				plan.why = "fallback_no"
			}
		}
	}
	if plan.wake {
		plan.prompt = composeBotHeartbeatPrompt(task.Prompt, plan.changes, plan.due, watch)
	}
	return plan
}

// botHeartbeatFallbackWake decides without System One: a session waiting on
// the user or failing wakes the bot, and so does any change while the watch
// list may be asking about it.
func botHeartbeatFallbackWake(watch []agentproto.BotWatchItem, changes []botHeartbeatChange) bool {
	for _, c := range changes {
		if c.Event != botHeartbeatFinished {
			return true
		}
	}
	return len(changes) > 0 && len(watch) > 0
}

type botHeartbeatSystemOneState struct {
	WatchList []string             `json:"watch_list,omitempty"`
	Changes   []botHeartbeatChange `json:"changes"`
}

// askSystemOneAboutHeartbeat asks System One whether the changes need the
// user or match the watch list. ok is false when System One cannot answer.
func (s *Service) askSystemOneAboutHeartbeat(ctx context.Context, watch []agentproto.BotWatchItem, changes []botHeartbeatChange) (wake, ok bool) {
	t := s.sched.triage
	now := s.currentTime()
	if t == nil || !t.canQuerySystemOne(now) {
		return false, false
	}
	eval, found := t.resolveSystemOneEvaluator()
	if !found {
		return false, false
	}
	state := botHeartbeatSystemOneState{Changes: changes}
	questions := map[string]aiprovider.NoulQuestion{
		"needs_user": {
			Type:         "noul",
			Instructions: "Does any entry in `changes` need the user now: a session failed, is stuck on an error, or stopped to wait for the user's answer or approval?",
			Criteria: map[string]string{
				"true":  "At least one change is a failure, an unresolved error, or a stop that waits on the user's answer or approval.",
				"false": "There are no such changes. Finished work, progress, and passing checks do not need the user now.",
			},
		},
	}
	for _, w := range watch {
		state.WatchList = append(state.WatchList, w.Text)
	}
	if len(state.WatchList) > 0 {
		questions["matches_watch"] = aiprovider.NoulQuestion{
			Type:         "noul",
			Instructions: "Is any entry in `changes` something an item in `watch_list` asks to hear about?",
			Criteria: map[string]string{
				"true":  "A change is exactly what a watch item is waiting for, such as the session or event that item names.",
				"false": "No change is what any watch item asks about.",
			},
		}
	}
	reqCtx, cancel := context.WithTimeout(ctx, systemOneTimeout)
	defer cancel()
	resp, err := eval.EvaluateNoul(reqCtx, aiprovider.NoulRequest{Model: systemOneModel, State: state, Questions: questions})
	if err != nil {
		t.noteSystemOneFailure(s.currentTime())
		s.diagEvent("agent", "bots.heartbeat_systemone_failed", map[string]any{"error": err.Error()})
		return false, false
	}
	for key := range questions {
		if resp.Answers[key].Noul >= botHeartbeatWakeScore {
			return true, true
		}
	}
	return false, true
}

// composeBotHeartbeatPrompt appends what changed and the watch list to the heartbeat's own prompt.
func composeBotHeartbeatPrompt(head string, changes []botHeartbeatChange, due []string, watch []agentproto.BotWatchItem) string {
	var sb strings.Builder
	sb.WriteString(strings.TrimSpace(firstNonEmptyString(head, assistantHeartbeatPrompt)))
	sb.WriteString("\n\nWhat changed in my sessions on all my computers since your last heartbeat:\n")
	if len(changes) == 0 {
		sb.WriteString("- Nothing.\n")
	}
	for _, c := range changes {
		where := "session " + c.SessionID
		if c.Computer != "" {
			where += fmt.Sprintf(" on %q", c.Computer)
		}
		fmt.Fprintf(&sb, "- %q (%s): %s", c.Session, where, botHeartbeatEventText(c.Event))
		if c.Detail != "" {
			sb.WriteString(". ")
			sb.WriteString(c.Detail)
		}
		sb.WriteString("\n")
	}
	if len(due) > 0 {
		sb.WriteString("\nWatch items due for a look now:\n")
		for _, w := range watch {
			if slices.Contains(due, w.ID) {
				fmt.Fprintf(&sb, "- [%s] %s\n", w.ID, w.Text)
			}
		}
	}
	if len(watch) == 0 {
		sb.WriteString("\nYour watch list is empty.\n")
		return sb.String()
	}
	sb.WriteString("\nYour watch list:\n")
	for _, w := range watch {
		pace := "when my sessions change"
		if w.EveryMinutes > 0 {
			pace = fmt.Sprintf("every %d minutes", w.EveryMinutes)
		}
		fmt.Fprintf(&sb, "- [%s] %s (%s)\n", w.ID, w.Text, pace)
	}
	return sb.String()
}

func botHeartbeatEventText(event string) string {
	switch event {
	case botHeartbeatWaiting:
		return "waiting for me"
	case botHeartbeatFailed:
		return "failed"
	default:
		return "finished"
	}
}

// finishBotHeartbeat records what a heartbeat did. dispatched is false when
// the bot should have woken but its turn could not start, so the changes stay
// news for the next heartbeat.
func (s *Service) finishBotHeartbeat(plan botHeartbeatPlan, dispatched bool) {
	now := s.currentTime()
	woke := plan.wake && dispatched
	m := s.bots
	m.mu.Lock()
	if m.bots[plan.botID] == nil {
		// Deleted while the heartbeat ran.
		m.mu.Unlock()
		return
	}
	st := m.heartbeatLocked(plan.botID)
	if !plan.wake || dispatched {
		st.Seen = plan.seen
	}
	if woke {
		for i := range st.Watch {
			if slices.Contains(plan.due, st.Watch[i].ID) {
				st.Watch[i].LastCheckedMs = now.UnixMilli()
			}
		}
	}
	if day := now.Local().Format(time.DateOnly); st.Day != day {
		st.Day, st.ChecksToday, st.WakesToday = day, 0, 0
	}
	st.ChecksToday++
	if woke {
		st.WakesToday++
	}
	st.LastAtMs, st.LastWoke = now.UnixMilli(), woke
	if err := s.saveBotsLocked(); err != nil {
		s.diagEvent("agent", "bots.heartbeat_save_failed", map[string]any{"bot_id": plan.botID, "error": err.Error()})
	}
	m.mu.Unlock()
	s.diagEvent("agent", "bots.heartbeat", map[string]any{"bot_id": plan.botID, "why": plan.why, "woke": woke, "changes": len(plan.changes), "due": len(plan.due)})
	s.notifyBotsChanged()
}

// heartbeatLocked returns the bot's heartbeat state, creating it. Callers hold m.mu.
func (m *botManager) heartbeatLocked(botID string) *botHeartbeatState {
	if m.meta.Heartbeats == nil {
		m.meta.Heartbeats = make(map[string]*botHeartbeatState)
	}
	st := m.meta.Heartbeats[botID]
	if st == nil {
		st = &botHeartbeatState{}
		m.meta.Heartbeats[botID] = st
	}
	return st
}

// ensureBotHeartbeat gives a bot its heartbeat routine when it has none, and
// takes stock of the sessions so the first heartbeat reports only what
// happens from now on.
func (s *Service) ensureBotHeartbeat(botID string) (agentproto.Bot, error) {
	s.bots.lifeMu.Lock()
	defer s.bots.lifeMu.Unlock()
	return s.ensureBotHeartbeatLocked(botID)
}

// ensureBotHeartbeatLocked is ensureBotHeartbeat for a caller holding lifeMu.
// It reads the bot again under the lock, so a routine another call just made
// is seen and none is made for a deleted bot.
func (s *Service) ensureBotHeartbeatLocked(botID string) (agentproto.Bot, error) {
	b, ok := s.Bot(botID)
	if !ok {
		return b, agentproto.ErrBotNotFound
	}
	if s.schedTasks != nil && b.HeartbeatTaskID != "" {
		s.schedTasks.mu.Lock()
		_, ok := s.schedTasks.tasks[b.HeartbeatTaskID]
		s.schedTasks.mu.Unlock()
		if ok {
			return b, nil
		}
	}
	task, err := s.UpsertScheduledTask(context.Background(), agentproto.ScheduledTaskUpsertInput{
		BotID:      b.ID,
		Title:      locales.In(b.Language).BotsRoutineHeartbeatTitle(),
		Prompt:     assistantHeartbeatPrompt,
		Enabled:    true,
		ThreadMode: agentproto.ScheduledThreadModeContinue,
		Schedule:   agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: agentproto.DefaultBotHeartbeatEveryMs},
	})
	if err != nil {
		return b, err
	}
	_, seen := diffBotSessions(nil, s.heartbeatSessions())
	m := s.bots
	m.mu.Lock()
	if cur := m.bots[b.ID]; cur != nil {
		cur.HeartbeatTaskID = task.ID
		b = cur.Clone()
	}
	m.heartbeatLocked(b.ID).Seen = seen
	err = s.saveBotsLocked()
	m.mu.Unlock()
	s.notifyBotsChanged()
	return b, err
}

// fillBotHeartbeatState copies the watch list and the latest heartbeat into the view.
func (s *Service) fillBotHeartbeatState(v *agentproto.BotView) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.meta.Heartbeats[v.ID]
	if st == nil {
		return
	}
	v.Watch = slices.Clone(st.Watch)
	v.Heartbeat = agentproto.BotHeartbeatStatus{LastAtMs: st.LastAtMs, LastWoke: st.LastWoke}
	if st.Day == s.currentTime().Local().Format(time.DateOnly) {
		v.Heartbeat.ChecksToday, v.Heartbeat.WakesToday = st.ChecksToday, st.WakesToday
	}
}

// botWatchArgs is a bot_watch call.
type botWatchArgs struct {
	Action       string `json:"action"`
	Text         string `json:"text,omitempty"`
	EveryMinutes int    `json:"every_minutes,omitempty"`
	ID           string `json:"id,omitempty"`
}

// HandleBotWatch runs a bot_watch call from a bot's chat: list, add, or
// remove a watch item. Adding the first item gives the bot a heartbeat when
// it has none, so the item is actually looked at.
func (s *Service) HandleBotWatch(sessionID string, raw json.RawMessage) (json.RawMessage, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	if !sess.IsBotChat() {
		return nil, &agentproto.BotInvalidError{Field: "session", Reason: "bot_watch is only for a bot's chat"}
	}
	b, ok := s.Bot(sess.BotID)
	if !ok {
		return nil, agentproto.ErrBotNotFound
	}
	var args botWatchArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "args", Reason: err.Error()}
	}
	switch strings.TrimSpace(args.Action) {
	case "list", "":
	case "add":
		if err := s.AddBotWatchItem(b.ID, args.Text, args.EveryMinutes); err != nil {
			return nil, err
		}
	case "remove":
		if err := s.RemoveBotWatchItem(b.ID, args.ID); err != nil {
			return nil, err
		}
	default:
		return nil, &agentproto.BotInvalidError{Field: "action", Reason: "use list, add, or remove"}
	}
	m := s.bots
	m.mu.Lock()
	var watch []agentproto.BotWatchItem
	if st := m.meta.Heartbeats[b.ID]; st != nil {
		watch = slices.Clone(st.Watch)
	}
	m.mu.Unlock()
	if watch == nil {
		watch = []agentproto.BotWatchItem{}
	}
	return json.Marshal(map[string]any{"watch": watch})
}

// AddBotWatchItem adds one watch item and gives the bot its heartbeat when it
// has none. The bot calls it through bot_watch, and the user, or the
// assistant for them, through agent.bots.watch.add.
func (s *Service) AddBotWatchItem(botID, text string, everyMinutes int) error {
	s.bots.lifeMu.Lock()
	defer s.bots.lifeMu.Unlock()
	if err := s.addBotWatchItem(botID, text, everyMinutes); err != nil {
		return err
	}
	if _, err := s.ensureBotHeartbeatLocked(botID); err != nil {
		return err
	}
	s.notifyBotsChanged()
	return nil
}

func (s *Service) addBotWatchItem(botID, text string, everyMinutes int) error {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return &agentproto.BotInvalidError{Field: "text", Reason: "say what to watch"}
	}
	if len([]rune(text)) > agentproto.MaxBotWatchTextRunes {
		return &agentproto.BotInvalidError{Field: "text", Reason: fmt.Sprintf("at most %d characters", agentproto.MaxBotWatchTextRunes)}
	}
	if everyMinutes < 0 || (everyMinutes > 0 && everyMinutes < agentproto.MinBotWatchEveryMinutes) {
		return &agentproto.BotInvalidError{Field: "every_minutes", Reason: fmt.Sprintf("use 0 to look when sessions change, or at least %d", agentproto.MinBotWatchEveryMinutes)}
	}
	nowMs := s.currentTime().UnixMilli()
	item := agentproto.BotWatchItem{ID: newBotWatchID(), Text: text, EveryMinutes: everyMinutes, AddedAtMs: nowMs}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.bots[botID] == nil {
		return agentproto.ErrBotNotFound
	}
	st := m.heartbeatLocked(botID)
	if len(st.Watch) >= agentproto.MaxBotWatchItems {
		return &agentproto.BotInvalidError{Field: "watch", Reason: fmt.Sprintf("at most %d items; remove one first", agentproto.MaxBotWatchItems)}
	}
	st.Watch = append(st.Watch, item)
	if err := s.saveBotsLocked(); err != nil {
		st.Watch = st.Watch[:len(st.Watch)-1]
		return err
	}
	return nil
}

// RemoveBotWatchItem drops one watch item. The bot calls it through
// bot_watch, and the user from Activity or through the assistant.
func (s *Service) RemoveBotWatchItem(botID, itemID string) error {
	if _, ok := s.Bot(botID); !ok {
		return agentproto.ErrBotNotFound
	}
	itemID = strings.TrimSpace(itemID)
	m := s.bots
	m.mu.Lock()
	st := m.meta.Heartbeats[botID]
	i := -1
	if st != nil {
		i = slices.IndexFunc(st.Watch, func(w agentproto.BotWatchItem) bool { return w.ID == itemID })
	}
	if i < 0 {
		m.mu.Unlock()
		return &agentproto.BotInvalidError{Field: "id", Reason: "no watch item with this ID"}
	}
	st.Watch = slices.Delete(st.Watch, i, i+1)
	err := s.saveBotsLocked()
	m.mu.Unlock()
	s.notifyBotsChanged()
	return err
}

func newBotWatchID() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	buf := make([]byte, 8)
	for i := range buf {
		buf[i] = alphabet[rand.IntN(len(alphabet))]
	}
	return "w_" + string(buf)
}

// nudgeBotHeartbeats asks for an early heartbeat after something happened in
// a session the heartbeat watches. Bursts within botHeartbeatNudgeDelay become one.
func (s *Service) nudgeBotHeartbeats(sessionID string) {
	if s == nil || s.bots == nil || s.schedTasks == nil {
		return
	}
	if sess, _, ok := s.store.FindSession(sessionID); ok && heartbeatWatchesSession(sess) {
		s.requestBotHeartbeatNudge()
	}
}

// requestBotHeartbeatNudge starts the wait for an early heartbeat, unless one is already waiting.
func (s *Service) requestBotHeartbeatNudge() {
	if s == nil || s.bots == nil || s.schedTasks == nil {
		return
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.nudgeTimer != nil {
		return
	}
	has := false
	for _, b := range m.bots {
		if b.HeartbeatTaskID != "" && b.Enabled {
			has = true
			break
		}
	}
	if !has {
		return
	}
	m.nudgeTimer = time.AfterFunc(botHeartbeatNudgeDelay, func() {
		m.mu.Lock()
		m.nudgeTimer = nil
		closed := m.closed
		m.mu.Unlock()
		if !closed && !s.isClosed() {
			s.runNudgedBotHeartbeats()
		}
	})
}

// runNudgedBotHeartbeats runs every heartbeat that may beat early now: its
// bot is on and outside quiet hours, the routine is on, the bot chat is idle,
// and the last heartbeat was at least botHeartbeatNudgeGap ago.
func (s *Service) runNudgedBotHeartbeats() {
	now := s.currentTime()
	type candidate struct{ taskID, chatID string }
	m := s.bots
	m.mu.Lock()
	var due []candidate
	for _, b := range m.bots {
		if b.HeartbeatTaskID == "" || !b.Enabled {
			continue
		}
		if st := m.meta.Heartbeats[b.ID]; st != nil && now.UnixMilli()-st.LastAtMs < botHeartbeatNudgeGap.Milliseconds() {
			continue
		}
		due = append(due, candidate{b.HeartbeatTaskID, b.ChatSessionID})
	}
	m.mu.Unlock()
	sm := s.schedTasks
	for _, c := range due {
		if s.SessionHasActiveWork(c.chatID) {
			continue
		}
		sm.mu.Lock()
		rec, ok := sm.tasks[c.taskID]
		var task agentproto.ScheduledTask
		if ok {
			task = s.decorateTaskLocked(rec)
		}
		sm.mu.Unlock()
		if !ok || !task.Enabled || s.botRoutineQuiet(task, now) {
			continue
		}
		sm.wg.Add(1)
		go func() {
			defer sm.wg.Done()
			ctx, cancel := context.WithTimeout(s.serviceRunCtx(), scheduledTaskDispatchTimeout)
			defer cancel()
			_, _, _ = s.executeScheduledTask(ctx, task, scheduledTriggerEvent, "")
		}()
	}
}
