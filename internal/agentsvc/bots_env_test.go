//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// botTurnStep scripts one provider turn: tool calls during the turn, tokens
// spent, the reply, and how the turn ends.
type botTurnStep struct {
	say      *agentproto.BotSay  // the bot decides itself what the user hears
	during   func(chatID string) // runs inside the turn, as the bot's tool calls would
	reply    string
	tokens   int64
	last     int64  // the size of its last model call, for a turn that reports it
	status   string // "" means completed
	errText  string
	startErr error
	hold     chan struct{} // when set, the turn runs until it is closed
}

// botScriptDriver runs scripted turns for bot sessions.
type botScriptDriver struct {
	mu      sync.Mutex
	svc     *Service
	steps   []botTurnStep
	prompts []string
	notes   string // what came to the bot alone with the last message
	// began is what the last turn was given as the start of a conversation.
	began string
	// gave is what each session was given with its last message.
	gave   map[string]string
	steers []string
	seq    int
	stops  int // how often a turn was told to stop
	opened []ProviderSessionConfig
	// undecided is how often a bot or helper was asked to decide about a text it
	// ended with. Such a turn takes no step and is no prompt: it ends without a
	// word, unless decides is set, which has it run like any other.
	undecided int
	decides   bool
	// route gives a turn its step by what it was told, before the scripted ones.
	route func(sessionID, prompt string) (step botTurnStep, ok bool)
	// models is what the agent lists, for the tests that need a list.
	models []agentproto.ModelOption
}

func (d *botScriptDriver) Name() string { return agentproto.DriverCodex }
func (d *botScriptDriver) OpenSession(_ context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
	d.mu.Lock()
	d.opened = append(d.opened, cfg)
	d.mu.Unlock()
	return &botScriptSession{driver: d, cfg: cfg}, nil
}
func (d *botScriptDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return agentproto.CloneModelOptions(d.models), nil
}
func (d *botScriptDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, nil
}
func (d *botScriptDriver) Close() error { return nil }

func (d *botScriptDriver) push(step botTurnStep) {
	d.mu.Lock()
	d.steps = append(d.steps, step)
	d.mu.Unlock()
}

func (d *botScriptDriver) allPrompts() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.prompts...)
}

func (d *botScriptDriver) lastPrompt() string {
	if p := d.allPrompts(); len(p) > 0 {
		return p[len(p)-1]
	}
	return ""
}

type botScriptSession struct {
	driver *botScriptDriver
	cfg    ProviderSessionConfig
}

func (s *botScriptSession) Driver() string             { return agentproto.DriverCodex }
func (s *botScriptSession) ProviderInstanceID() string { return s.cfg.ProviderInstanceID }
func (s *botScriptSession) NativeThreadID() string     { return "bot-thread-" + s.cfg.SessionID }
func (s *botScriptSession) Cwd() string                { return s.cfg.Cwd }
func (s *botScriptSession) CurrentModel() string       { return s.cfg.Profile.Model }
func (s *botScriptSession) CurrentEffort() string      { return s.cfg.Profile.Effort }
func (s *botScriptSession) RuntimeMode() string        { return s.cfg.RuntimeMode }
func (s *botScriptSession) Alive() bool                { return true }
func (s *botScriptSession) AttachMCP(context.Context, string, string) error {
	return nil
}
func (s *botScriptSession) SwitchModelInSession(context.Context, string, string, string) error {
	return nil
}
func (s *botScriptSession) InterruptTurn(context.Context, string) error {
	s.driver.mu.Lock()
	s.driver.stops++
	s.driver.mu.Unlock()
	return nil
}
func (s *botScriptSession) ForkSession(context.Context, ProviderForkOptions) (string, error) {
	return "", ErrUnsupportedCapability
}
func (s *botScriptSession) Close() error { return nil }
func (s *botScriptSession) SteerTurn(_ context.Context, req ProviderTurnRequest) (string, bool, error) {
	s.driver.mu.Lock()
	s.driver.steers = append(s.driver.steers, strings.Join(slices.Concat(req.AppendContext, req.UserTurnContext, []string{req.Prompt}), "\n"))
	s.driver.mu.Unlock()
	return req.TurnIDHint, true, nil
}

// heard waits until the running turn was told something.
func (d *botScriptDriver) heard(t *testing.T, want string) {
	t.Helper()
	botWait(t, "the bot to hear "+want, func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return strings.Contains(strings.Join(d.steers, "\n"), want)
	})
}

// given is all that came to the bot alone with the last message: what a
// conversation begins with, and what changed since.
func (d *botScriptDriver) given() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.began + "\n" + d.notes
}

// givenTo is given for one session, when another may begin a turn meanwhile.
func (d *botScriptDriver) givenTo(sessionID string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.gave[sessionID]
}

// told is what came to the bot alone with the last message.
func (d *botScriptDriver) told() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.notes
}

func (s *botScriptSession) StartTurn(_ context.Context, req ProviderTurnRequest) (string, error) {
	d := s.driver
	d.mu.Lock()
	step := botTurnStep{reply: "Done."}
	asked := strings.Contains(req.Prompt, "Decide now with say")
	if asked {
		d.undecided++
	}
	routed, ok := botTurnStep{}, false
	if d.route != nil {
		routed, ok = d.route(s.cfg.SessionID, req.Prompt)
	}
	if ok {
		step = routed
	} else if asked && !d.decides {
		step.reply = ""
	} else if len(d.steps) > 0 {
		step, d.steps = d.steps[0], d.steps[1:]
	}
	d.seq++
	turnID := fmt.Sprintf("bot-turn-%d", d.seq)
	if !asked || d.decides {
		d.prompts = append(d.prompts, req.Prompt)
	}
	d.notes = strings.Join(req.UserTurnContext, "\n")
	d.began = strings.Join(req.AppendContext, "\n")
	if d.gave == nil {
		d.gave = map[string]string{}
	}
	d.gave[s.cfg.SessionID] = d.began + "\n" + d.notes
	svc := d.svc
	d.mu.Unlock()
	if step.startErr != nil {
		return "", step.startErr
	}
	sid, thread, emit := s.cfg.SessionID, s.NativeThreadID(), s.cfg.OnEvent
	emit(agentproto.SessionEvent{Type: "turn_started", SessionID: sid, ThreadID: thread, TurnID: turnID, Status: "running"})
	go func() {
		time.Sleep(10 * time.Millisecond)
		if step.hold != nil {
			<-step.hold
		}
		if step.last > 0 {
			emit(agentproto.SessionEvent{Type: "token_usage_updated", SessionID: sid, ThreadID: thread, TurnID: turnID, TokenUsage: &agentproto.TokenUsageSnapshot{
				TotalTokens: step.tokens, LastTurnTotalTokens: step.last,
			}})
		}
		if step.tokens > 0 {
			svc.ObserveStep(context.Background(), sid, StepEvent{TokensDelta: step.tokens})
		}
		if step.during != nil {
			step.during(sid)
		}
		if step.say != nil {
			raw, _ := json.Marshal(step.say)
			if _, err := svc.HandleBotSay(context.Background(), sid, raw); err != nil {
				panic(err)
			}
		}
		if step.reply != "" {
			item := agentproto.TurnItem{ID: turnID + "-reply", Kind: "assistant", Text: step.reply, Status: "completed"}
			emit(agentproto.SessionEvent{Type: "item_completed", SessionID: sid, ThreadID: thread, TurnID: turnID, ItemID: item.ID, Text: item.Text, Item: &item})
		}
		status := firstNonEmptyString(step.status, "completed")
		emit(agentproto.SessionEvent{Type: "turn_completed", SessionID: sid, ThreadID: thread, TurnID: turnID, Status: status, Error: step.errText})
	}()
	return turnID, nil
}

type botTestClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *botTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *botTestClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// fakeSystemOne answers every question with a fixed score by its key, and
// keeps the states it was asked about.
type fakeSystemOne struct {
	mu     sync.Mutex
	scores map[string]float64
	fail   bool
	states []string
}

func (f *fakeSystemOne) serve(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			State     json.RawMessage            `json:"state"`
			Questions map[string]json.RawMessage `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.states = append(f.states, string(body.State))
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

func (f *fakeSystemOne) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.states...)
}

// botEnv is a service with scripted Codex turns, a clock the test moves, one
// bot, and one session of the user's in the project Kong.
type botEnv struct {
	*botTestEnv
	driver *botScriptDriver
	clock  *botTestClock
	bot    agentproto.BotView
	work   agentproto.Session
}

func newBotEnv(t *testing.T, sys *fakeSystemOne) *botEnv {
	t.Helper()
	url := ""
	if sys != nil {
		url = sys.serve(t)
	}
	env := newBotEnvAt(t, t.TempDir(), url)
	proj, _, err := env.svc.AddProject("Kong", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env.work, _, err = env.svc.CreateSession(proj.ID, "Fix release script", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	env.bot = env.createBot(t, "Watcher")
	env.tick() // take stock of the sessions
	return env
}

// newBotEnvAt starts the service on a state folder, with no bot yet. The
// clock starts at 09:00 on a Monday.
func newBotEnvAt(t *testing.T, stateDir, systemOneURL string) *botEnv {
	t.Helper()
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR", "KONG_SYSTEMONE_URL"} {
		t.Setenv(k, "")
	}
	clock := &botTestClock{now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.Local)}
	env := &botTestEnv{stateDir: stateDir}
	driver := &botScriptDriver{}
	svc, err := New(Options{
		StateDir:          stateDir,
		Now:               clock.Now,
		SystemOneEndpoint: systemOneURL,
		OnBotsChanged: func(res agentproto.BotListResult) {
			env.mu.Lock()
			env.lists = append(env.lists, res)
			env.mu.Unlock()
		},
		OnBotNotice: func(n agentproto.BotNotice) {
			env.mu.Lock()
			env.notices = append(env.notices, n)
			env.mu.Unlock()
		},
		SendBotAlert: func(_ context.Context, n agentproto.BotNotice) (bool, error) {
			env.mu.Lock()
			defer env.mu.Unlock()
			env.alerts = append(env.alerts, n)
			return env.alertRetry, env.alertErr
		},
		OnFlowNotice: func(n agentproto.FlowNotice) {
			env.mu.Lock()
			defer env.mu.Unlock()
			env.flowNotices = append(env.flowNotices, n)
		},
		SendFlowAlert: func(_ context.Context, n agentproto.FlowNotice) (bool, error) {
			env.mu.Lock()
			defer env.mu.Unlock()
			env.flowAlerts = append(env.flowAlerts, n)
			return true, env.flowAlertErr
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	driver.svc = svc
	svc.RegisterDriver(driver)
	env.svc = svc
	t.Cleanup(func() { _ = svc.Close() })
	return &botEnv{botTestEnv: env, driver: driver, clock: clock}
}

func (e *botEnv) createBot(t *testing.T, name string) agentproto.BotView {
	t.Helper()
	v, err := e.svc.UpsertBot(context.Background(), botInput(name))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	return v
}

// tick looks at everything now, as the engine's loop does once a burst of changes is over.
func (e *botEnv) tick() {
	m := e.svc.bots
	m.mu.Lock()
	m.engine.observeAt = time.Time{}
	m.mu.Unlock()
	e.svc.tickBots(e.clock.Now())
}

// later moves the clock and looks again.
func (e *botEnv) later(d time.Duration) {
	e.clock.Advance(d)
	e.tick()
}

func (e *botEnv) view(t *testing.T, botID string) agentproto.BotView {
	t.Helper()
	v, err := e.svc.botView(botID)
	if err != nil {
		t.Fatalf("botView: %v", err)
	}
	return v
}

// noCheckIns keeps the bot from checking in when a test moves the clock.
func (e *botEnv) noCheckIns(t *testing.T) {
	t.Helper()
	if _, err := e.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: e.bot.ID, CheckIn: &agentproto.BotCheckIn{Off: true}}); err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
}

func (e *botEnv) chat(t *testing.T) agentproto.Session {
	t.Helper()
	sess, _, ok := e.svc.store.FindSession(e.bot.ChatSessionID)
	if !ok {
		t.Fatal("bot chat missing")
	}
	return sess
}

// addRoutine gives the bot a routine with these triggers.
func (e *botEnv) addRoutine(t *testing.T, name string, triggers ...agentproto.BotTrigger) agentproto.BotRoutineView {
	t.Helper()
	instruction := "Do the " + name + " work."
	v, err := e.svc.SaveBotRoutine(context.Background(), agentproto.BotRoutineSaveInput{BotID: e.bot.ID, Name: &name, Instruction: &instruction, Triggers: triggers})
	if err != nil {
		t.Fatalf("SaveBotRoutine(%s): %v", name, err)
	}
	return v
}

func (e *botEnv) detail(t *testing.T, id string) agentproto.BotRoutineDetail {
	t.Helper()
	d, err := e.svc.BotRoutineDetail(id)
	if err != nil {
		t.Fatalf("BotRoutineDetail: %v", err)
	}
	return d
}

// waitRuns waits until a routine has n finished runs and its bot is idle.
func (e *botEnv) waitRuns(t *testing.T, id string, n int) []agentproto.BotRoutineRun {
	t.Helper()
	var d agentproto.BotRoutineDetail
	botWait(t, fmt.Sprintf("%d finished runs", n), func() bool {
		d = e.detail(t, id)
		return len(d.Runs) >= n && !d.Running
	})
	waitForSessionIdle(t, e.svc, e.bot.ChatSessionID)
	return d.Runs
}

// runHelper waits for the helper that does a routine's run, in its turn, and
// returns its session.
func (e *botEnv) runHelper(t *testing.T, routineID string) string {
	t.Helper()
	found := ""
	botWait(t, "the routine's helper at work", func() bool {
		m := e.svc.bots
		m.mu.Lock()
		var ids []string
		for id, job := range m.meta.Jobs {
			if job.Helper && job.RoutineID == routineID {
				ids = append(ids, id)
			}
		}
		m.mu.Unlock()
		for _, id := range ids {
			if e.svc.activeTurn(id) != "" {
				found = id
				return true
			}
		}
		return false
	})
	return found
}

// waitPrompts waits until the engine was given n prompts and the bot is idle.
func (e *botEnv) waitPrompts(t *testing.T, n int) []string {
	t.Helper()
	botWait(t, fmt.Sprintf("%d prompts", n), func() bool { return len(e.driver.allPrompts()) >= n })
	waitForSessionIdle(t, e.svc, e.bot.ChatSessionID)
	return e.driver.allPrompts()
}

// say sends the bot a message from the user and waits for the answer.
func (e *botEnv) say(t *testing.T, text string) {
	t.Helper()
	n := len(e.driver.allPrompts())
	if _, _, err := e.svc.StartTurnWithOptions(context.Background(), e.bot.ChatSessionID, text, agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	e.waitPrompts(t, n+1)
}

// noPrompts checks that nothing woke a model for a moment.
func (e *botEnv) noPrompts(t *testing.T, want int, why string) {
	t.Helper()
	time.Sleep(60 * time.Millisecond)
	if got := e.driver.allPrompts(); len(got) != want {
		t.Fatalf("%s: the engine has %d prompts, want %d: %q", why, len(got), want, got)
	}
}

func (e *botEnv) setWork(t *testing.T, mutate func(*agentproto.Session)) {
	t.Helper()
	if _, _, err := e.svc.store.UpdateSession(e.work.ID, mutate); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
}

// events returns the bot's timeline events of one kind.
func (e *botEnv) events(kind string) []agentproto.SchedulerEventMeta {
	var out []agentproto.SchedulerEventMeta
	for _, rec := range e.svc.loadPersistedSchedulerEvents(e.bot.ChatSessionID) {
		if rec.Meta.EventKind == kind {
			out = append(out, rec.Meta)
		}
	}
	return out
}

func botWait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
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

func schedule(t agentproto.BotTrigger) agentproto.BotTrigger {
	t.Type = agentproto.BotTriggerSchedule
	return t
}

func onEvents(filter string, events ...string) agentproto.BotTrigger {
	return agentproto.BotTrigger{Type: agentproto.BotTriggerKongEvent, Events: events, Filter: filter}
}

func mustContain(t *testing.T, what, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Fatalf("%s misses %q:\n%s", what, want, got)
		}
	}
}
