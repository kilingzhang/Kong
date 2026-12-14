//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// fakeSystemOne answers heartbeat questions with fixed scores and records
// what each heartbeat asked.
type fakeSystemOne struct {
	mu     sync.Mutex
	scores map[string]float64
	fail   bool
	states []botHeartbeatSystemOneState
}

func (f *fakeSystemOne) serve(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			State     botHeartbeatSystemOneState `json:"state"`
			Questions map[string]json.RawMessage `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.states = append(f.states, body.State)
		if f.fail {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		answers := map[string]map[string]float64{}
		for key := range body.Questions {
			answers[key] = map[string]float64{"noul": f.scores[key]}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": answers})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (f *fakeSystemOne) calls() []botHeartbeatSystemOneState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]botHeartbeatSystemOneState(nil), f.states...)
}

// heartbeatEnv is a bot with a heartbeat and one ordinary session of the user's.
type heartbeatEnv struct {
	*botReportEnv
	bot       agentproto.BotView
	heartbeat agentproto.ScheduledTask
	work      agentproto.Session
}

func newHeartbeatEnv(t *testing.T, sys *fakeSystemOne) *heartbeatEnv {
	t.Helper()
	url := ""
	if sys != nil {
		url = sys.serve(t)
	}
	env := &heartbeatEnv{botReportEnv: newBotReportEnvWith(t, url)}
	proj, _, err := env.svc.AddProject("Kong", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env.work, _, err = env.svc.CreateSession(proj.ID, "Fix release script", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	b := env.createBot(t, "Watcher") // quiet 22:00 to 08:00; the clock starts at 09:00
	if _, err := env.svc.ensureBotHeartbeat(b.ID); err != nil {
		t.Fatalf("ensureBotHeartbeat: %v", err)
	}
	env.bot = env.view(t, b.ID)
	env.heartbeat = env.task(t, env.bot.HeartbeatTaskID)
	return env
}

func (e *heartbeatEnv) task(t *testing.T, id string) agentproto.ScheduledTask {
	t.Helper()
	for _, task := range e.svc.ListScheduledTasks().Tasks {
		if task.ID == id {
			return task
		}
	}
	t.Fatalf("no task %q", id)
	return agentproto.ScheduledTask{}
}

func (e *heartbeatEnv) prompts() []string {
	e.driver.mu.Lock()
	defer e.driver.mu.Unlock()
	return append([]string(nil), e.driver.prompts...)
}

// defaultHeartbeatEvery is how often a new heartbeat runs.
const defaultHeartbeatEvery = time.Duration(agentproto.DefaultBotHeartbeatEveryMs) * time.Millisecond

// beat moves the clock to the next heartbeat and runs due work.
func (e *heartbeatEnv) beat(t *testing.T) {
	t.Helper()
	next, ok := agentproto.ParseScheduledISO(e.task(t, e.heartbeat.ID).NextRunAt)
	if !ok {
		t.Fatal("heartbeat has no next run")
	}
	if d := next.Sub(e.clock.Now()); d > 0 {
		e.clock.Advance(d)
	}
	e.svc.RunDueScheduledWork(context.Background())
}

// beatAndWake runs the next heartbeat and waits for the bot's report.
func (e *heartbeatEnv) beatAndWake(t *testing.T) string {
	t.Helper()
	before := len(e.reports(e.bot.ID))
	e.driver.push(botTurnStep{report: &agentproto.BotReport{Status: agentproto.BotReportNeedsYou, Headline: "Release waits on you"}})
	e.beat(t)
	e.waitReports(t, e.bot.ID, before+1)
	waitForSessionIdle(t, e.svc, e.bot.ChatSessionID)
	return e.driver.lastPrompt()
}

func (e *heartbeatEnv) setWork(t *testing.T, mutate func(*agentproto.Session)) {
	t.Helper()
	if _, _, err := e.svc.store.UpdateSession(e.work.ID, mutate); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
}

func finishedTurn(turnID, summary string) func(*agentproto.Session) {
	return func(st *agentproto.Session) {
		st.Triage = &agentproto.SessionTriageState{TurnID: turnID, Summary: summary, TestStatus: "passed"}
	}
}

func failedTurn(turnID, errText string) func(*agentproto.Session) {
	return func(st *agentproto.Session) {
		st.Status = "error"
		st.LastError = errText
		st.Triage = &agentproto.SessionTriageState{TurnID: turnID}
	}
}

// openRequest opens a real approval request in the user's session and waits
// until the index shows it. It stays open until the test ends.
func (e *heartbeatEnv) openRequest(t *testing.T, requestID, command string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req := agentproto.PendingRequest{ID: requestID, Kind: agentproto.PendingRequestCommandExecution, SessionID: e.work.ID, ItemID: requestID + "-item", Command: command}
	go func() {
		_, _ = e.svc.WaitPendingRequest(ctx, req, nil, func(dec agentproto.RequestDecision) (any, string, error) { return dec, dec.Action, nil })
	}()
	waitForSessionIndex(t, e.svc, e.work.ID, 2*time.Second, func(s agentproto.Session) bool {
		return s.TopPending != nil && s.TopPending.ID == requestID
	})
}

// TestHeartbeatWithNothingNewUsesNoModel checks that a heartbeat with no
// session changes and no due watch item ends without System One or the
// bot's model, records the check, and keeps its schedule.
func TestHeartbeatWithNothingNewUsesNoModel(t *testing.T) {
	sys := &fakeSystemOne{}
	env := newHeartbeatEnv(t, sys)
	env.beat(t)
	if got := env.prompts(); len(got) != 0 {
		t.Fatalf("model ran: %q", got)
	}
	if got := sys.calls(); len(got) != 0 {
		t.Fatalf("System One asked %d times, want none", len(got))
	}
	task := env.task(t, env.heartbeat.ID)
	next, _ := agentproto.ParseScheduledISO(task.NextRunAt)
	if task.RunCount != 0 || task.LastRunError != "" || !next.Equal(env.clock.Now().Add(defaultHeartbeatEvery)) {
		t.Fatalf("heartbeat task = %+v, want no run and the next one a heartbeat later", task)
	}
	hb := env.view(t, env.bot.ID).Heartbeat
	if hb.LastAtMs != env.clock.Now().UnixMilli() || hb.LastWoke || hb.ChecksToday != 1 || hb.WakesToday != 0 {
		t.Fatalf("heartbeat status = %+v, want one quiet check now", hb)
	}
}

// TestHeartbeatAsksSystemOneBeforeWaking checks that a change goes to System
// One first: finished work it calls unimportant keeps the bot asleep and is
// not news again, and a request waiting on the user wakes the bot with the
// change in its prompt.
func TestHeartbeatAsksSystemOneBeforeWaking(t *testing.T) {
	sys := &fakeSystemOne{scores: map[string]float64{"needs_user": 0.02}}
	env := newHeartbeatEnv(t, sys)

	env.setWork(t, finishedTurn("t1", "Updated the README."))
	env.beat(t)
	calls := sys.calls()
	if len(calls) != 1 || len(env.prompts()) != 0 {
		t.Fatalf("System One calls = %d, prompts = %d; want one call and the bot asleep", len(calls), len(env.prompts()))
	}
	got := calls[0]
	if len(got.WatchList) != 0 || len(got.Changes) != 1 || got.Changes[0].Event != botHeartbeatFinished ||
		got.Changes[0].Session != "Fix release script" || !strings.Contains(got.Changes[0].Detail, "Updated the README. Tests passed.") {
		t.Fatalf("System One state = %+v, want the finished turn", got)
	}
	env.beat(t)
	if n := len(sys.calls()); n != 1 {
		t.Fatalf("System One asked %d times, want the seen change not asked again", n)
	}

	sys.mu.Lock()
	sys.scores["needs_user"] = 0.98
	sys.mu.Unlock()
	env.openRequest(t, "req-1", "git push")
	prompt := env.beatAndWake(t)
	for _, want := range []string{
		"Heartbeat. Go over what changed",
		`- "Fix release script" (session ` + env.work.ID + `): waiting for me. approve a command: git push`,
		"Your watch list is empty.",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt = %q, want %q", prompt, want)
		}
	}
	evs, ok := agentproto.ParseSystemEventPrompts(prompt)
	if !ok || len(evs) != 1 || evs[0].Kind != agentproto.TurnItemSourceBotRoutine || evs[0].Title != env.heartbeat.Title {
		t.Fatalf("prompt envelope = %+v, want the heartbeat routine", evs)
	}
	hb := env.view(t, env.bot.ID).Heartbeat
	if !hb.LastWoke || hb.ChecksToday != 3 || hb.WakesToday != 1 {
		t.Fatalf("heartbeat status = %+v, want three checks and one wake", hb)
	}
}

// TestHeartbeatWithoutSystemOneWakesOnlyForTrouble checks the fallback when
// System One is missing or failing: finished work stays quiet, while a
// failure wakes the bot.
func TestHeartbeatWithoutSystemOneWakesOnlyForTrouble(t *testing.T) {
	for _, tc := range []struct {
		name string
		sys  *fakeSystemOne
	}{
		{"missing", nil},
		{"failing", &fakeSystemOne{fail: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newHeartbeatEnv(t, tc.sys)
			env.setWork(t, finishedTurn("t1", "Updated the README."))
			env.beat(t)
			if got := env.prompts(); len(got) != 0 {
				t.Fatalf("finished work woke the bot: %q", got)
			}
			env.setWork(t, failedTurn("t2", "go test ./... exit 1"))
			prompt := env.beatAndWake(t)
			if !strings.Contains(prompt, `(session `+env.work.ID+`): failed. go test ./... exit 1`) {
				t.Fatalf("prompt = %q, want the failure", prompt)
			}
		})
	}
}

// TestHeartbeatFirstLookTakesStock checks that work from before the
// heartbeat existed is not news.
func TestHeartbeatFirstLookTakesStock(t *testing.T) {
	sys := &fakeSystemOne{scores: map[string]float64{"needs_user": 0.99}}
	env := newHeartbeatEnv(t, sys)
	env.svc.bots.mu.Lock()
	env.svc.bots.meta.Heartbeats[env.bot.ID].Seen = nil
	env.svc.bots.mu.Unlock()
	env.setWork(t, failedTurn("t-old", "go test ./... exit 1"))
	env.beat(t)
	if len(sys.calls()) != 0 || len(env.prompts()) != 0 {
		t.Fatal("the first heartbeat reported old work")
	}
	env.beat(t)
	if len(sys.calls()) != 0 || len(env.prompts()) != 0 {
		t.Fatal("old work became news on the second heartbeat")
	}
}

// TestHeartbeatLooksAtDueWatchItems checks that bot_watch adds an item with
// its own pace, that the heartbeat wakes the bot without System One when the
// item is due, and that the look is stamped.
func TestHeartbeatLooksAtDueWatchItems(t *testing.T) {
	sys := &fakeSystemOne{}
	env := newHeartbeatEnv(t, sys)
	raw, err := env.svc.HandleBotWatch(env.bot.ChatSessionID, json.RawMessage(`{"action":"add","text":"  Check whether   PR 12 merged ","every_minutes":30}`))
	if err != nil {
		t.Fatalf("bot_watch add: %v", err)
	}
	var out struct {
		Watch []agentproto.BotWatchItem `json:"watch"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Watch) != 1 || out.Watch[0].Text != "Check whether PR 12 merged" || out.Watch[0].EveryMinutes != 30 {
		t.Fatalf("bot_watch add = %s, %v", raw, err)
	}
	item := out.Watch[0]
	if v := env.view(t, env.bot.ID); len(v.Watch) != 1 || v.Watch[0].ID != item.ID {
		t.Fatalf("view watch = %+v", v.Watch)
	}

	env.beat(t) // 15 minutes in: not due
	if len(env.prompts()) != 0 {
		t.Fatal("an item that is not due woke the bot")
	}
	prompt := env.beatAndWake(t) // 30 minutes in
	for _, want := range []string{
		"- Nothing.",
		"Watch items due for a look now:\n- [" + item.ID + "] Check whether PR 12 merged",
		"Your watch list:\n- [" + item.ID + "] Check whether PR 12 merged (every 30 minutes)",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt = %q, want %q", prompt, want)
		}
	}
	if len(sys.calls()) != 0 {
		t.Fatal("a due item asked System One")
	}
	if w := env.view(t, env.bot.ID).Watch[0]; w.LastCheckedMs == 0 {
		t.Fatalf("watch item = %+v, want the look stamped", w)
	}
	before := len(env.prompts())
	env.beat(t) // 15 minutes after the look
	if len(env.prompts()) != before {
		t.Fatal("the item was looked at again before its pace")
	}
}

// TestHeartbeatAsksWhetherAChangeMatchesTheWatchList checks that a watch item
// about sessions reaches System One with the change.
func TestHeartbeatAsksWhetherAChangeMatchesTheWatchList(t *testing.T) {
	sys := &fakeSystemOne{scores: map[string]float64{"needs_user": 0.01, "matches_watch": 0.93}}
	env := newHeartbeatEnv(t, sys)
	if _, err := env.svc.HandleBotWatch(env.bot.ChatSessionID, json.RawMessage(`{"action":"add","text":"Tell me when the release script is fixed"}`)); err != nil {
		t.Fatalf("bot_watch add: %v", err)
	}
	env.setWork(t, finishedTurn("t1", "Fixed the release script."))
	prompt := env.beatAndWake(t)
	calls := sys.calls()
	if len(calls) != 1 || len(calls[0].WatchList) != 1 || calls[0].WatchList[0] != "Tell me when the release script is fixed" {
		t.Fatalf("System One state = %+v, want the watch list", calls)
	}
	if !strings.Contains(prompt, "): finished. Fixed the release script. Tests passed.") || !strings.Contains(prompt, "(when my sessions change)") {
		t.Fatalf("prompt = %q", prompt)
	}
}

// TestBotWatchRules checks the watch list limits, removal, who may call
// bot_watch, that a bot without a heartbeat gets one, and that deleting the
// bot drops its list.
func TestBotWatchRules(t *testing.T) {
	env := newBotReportEnv(t)
	b := env.createBot(t, "Scout")
	if b.HeartbeatTaskID != "" {
		t.Fatalf("an extra bot starts with heartbeat %q", b.HeartbeatTaskID)
	}
	call := func(args string) (json.RawMessage, error) {
		return env.svc.HandleBotWatch(b.ChatSessionID, json.RawMessage(args))
	}
	for _, args := range []string{
		`{"action":"add","text":"   "}`,
		`{"action":"add","text":"PR","every_minutes":5}`,
		`{"action":"add","text":"` + strings.Repeat("x", agentproto.MaxBotWatchTextRunes+1) + `"}`,
		`{"action":"remove","id":"w_missing"}`,
		`{"action":"forget"}`,
	} {
		var invalid *agentproto.BotInvalidError
		if _, err := call(args); !errors.As(err, &invalid) {
			t.Fatalf("bot_watch %s err = %v, want invalid", args, err)
		}
	}
	if _, err := call(`{"action":"add","text":"Release session finishes"}`); err != nil {
		t.Fatalf("add: %v", err)
	}
	v := env.view(t, b.ID)
	if v.HeartbeatTaskID == "" || len(v.Watch) != 1 {
		t.Fatalf("view = heartbeat %q, watch %+v; want a heartbeat and the item", v.HeartbeatTaskID, v.Watch)
	}
	var heartbeat agentproto.ScheduledTask
	for _, task := range env.svc.ListScheduledTasks().Tasks {
		if task.ID == v.HeartbeatTaskID {
			heartbeat = task
		}
	}
	if heartbeat.Title != "Heartbeat" || heartbeat.Schedule.EveryMs != agentproto.DefaultBotHeartbeatEveryMs || heartbeat.SessionID != b.ChatSessionID {
		t.Fatalf("heartbeat = %+v", heartbeat)
	}
	for i := 1; i < agentproto.MaxBotWatchItems; i++ {
		if _, err := call(`{"action":"add","text":"Item"}`); err != nil {
			t.Fatalf("add %d: %v", i, err)
		}
	}
	if _, err := call(`{"action":"add","text":"One too many"}`); err == nil {
		t.Fatal("a watch list over the limit was accepted")
	}
	if err := env.svc.RemoveBotWatchItem(b.ID, v.Watch[0].ID); err != nil {
		t.Fatalf("RemoveBotWatchItem: %v", err)
	}
	raw, err := call(`{"action":"list"}`)
	if err != nil || strings.Contains(string(raw), v.Watch[0].ID) || strings.Count(string(raw), `"id"`) != agentproto.MaxBotWatchItems-1 {
		t.Fatalf("list after remove = %s, %v", raw, err)
	}
	// Only the bot chat keeps the list.
	proj, _, _ := env.svc.AddProject("Kong", t.TempDir())
	plain, _, _ := env.svc.CreateSession(proj.ID, "Plain", "", "")
	if _, err := env.svc.HandleBotWatch(plain.ID, json.RawMessage(`{"action":"list"}`)); err == nil {
		t.Fatal("an ordinary session used bot_watch")
	}
	if err := env.svc.DeleteBot(context.Background(), b.ID); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	env.svc.bots.mu.Lock()
	_, kept := env.svc.bots.meta.Heartbeats[b.ID]
	env.svc.bots.mu.Unlock()
	if kept {
		t.Fatal("the deleted bot's watch list stayed")
	}
}

// TestHeartbeatRunsEarlyAfterSessionEvents checks that a new request in a
// watched session brings the heartbeat forward once, that a settled turn
// asks for it too, and that neither runs within the minimum gap.
func TestHeartbeatRunsEarlyAfterSessionEvents(t *testing.T) {
	prev := botHeartbeatNudgeDelay
	botHeartbeatNudgeDelay = 20 * time.Millisecond
	t.Cleanup(func() { botHeartbeatNudgeDelay = prev })
	env := newHeartbeatEnv(t, nil)
	env.clock.Advance(10 * time.Minute)
	env.driver.push(botTurnStep{report: &agentproto.BotReport{Status: agentproto.BotReportNeedsYou, Headline: "Release waits on you"}})
	env.openRequest(t, "req-1", "git push")
	env.waitReports(t, env.bot.ID, 1)
	waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
	if !strings.Contains(env.driver.lastPrompt(), "waiting for me. approve a command: git push") {
		t.Fatalf("prompt = %q", env.driver.lastPrompt())
	}
	task := env.task(t, env.heartbeat.ID)
	next, _ := agentproto.ParseScheduledISO(task.NextRunAt)
	if task.RunCount != 1 || !next.Equal(env.clock.Now().Add(defaultHeartbeatEvery)) {
		t.Fatalf("heartbeat task = %+v, want one run and the next heartbeat an interval later", task)
	}

	// A settled turn right after is held to the minimum gap.
	env.setWork(t, failedTurn("t2", "go test ./... exit 1"))
	env.svc.handleBotTurnSettled(env.work.ID, TurnOutcome{TurnID: "t2"})
	time.Sleep(100 * time.Millisecond)
	if n := len(env.prompts()); n != 1 {
		t.Fatalf("model ran %d times, want the early heartbeat held to the gap", n)
	}
	// A bot chat's own turns never nudge.
	env.svc.nudgeBotHeartbeats(env.bot.ChatSessionID)
	env.svc.bots.mu.Lock()
	pending := env.svc.bots.nudgeTimer != nil
	env.svc.bots.mu.Unlock()
	if pending {
		t.Fatal("the bot chat nudged its own heartbeat")
	}
}

// TestHeartbeatRunNowAlwaysWakes checks that Run now wakes the bot even with
// nothing new, so the user can see what it does.
func TestHeartbeatRunNowAlwaysWakes(t *testing.T) {
	env := newHeartbeatEnv(t, nil)
	env.driver.push(botTurnStep{report: &agentproto.BotReport{Status: agentproto.BotReportNothing, Headline: "Quiet"}})
	env.runRoutine(t, env.bot, env.heartbeat)
	if p := env.driver.lastPrompt(); !strings.Contains(p, "- Nothing.") || !strings.Contains(p, "Your watch list is empty.") {
		t.Fatalf("prompt = %q", p)
	}
	if hb := env.view(t, env.bot.ID).Heartbeat; !hb.LastWoke || hb.WakesToday != 1 {
		t.Fatalf("heartbeat status = %+v", hb)
	}
}
