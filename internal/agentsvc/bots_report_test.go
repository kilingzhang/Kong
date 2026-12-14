//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// botTurnStep scripts one provider turn: an optional bot_report call during
// the turn, tokens spent, the reply, and how the turn ends.
type botTurnStep struct {
	report   *agentproto.BotReport
	reply    string
	tokens   int64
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
	seq     int
}

func (d *botScriptDriver) Name() string { return agentproto.DriverCodex }
func (d *botScriptDriver) OpenSession(_ context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
	return &botScriptSession{driver: d, cfg: cfg}, nil
}
func (d *botScriptDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, nil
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

func (d *botScriptDriver) lastPrompt() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.prompts) == 0 {
		return ""
	}
	return d.prompts[len(d.prompts)-1]
}

type botScriptSession struct {
	driver *botScriptDriver
	cfg    ProviderSessionConfig
}

func (s *botScriptSession) Driver() string             { return agentproto.DriverCodex }
func (s *botScriptSession) ProviderInstanceID() string { return s.cfg.ProviderInstanceID }
func (s *botScriptSession) ServerID() string           { return s.cfg.ServerID }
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
func (s *botScriptSession) InterruptTurn(context.Context, string) error { return nil }
func (s *botScriptSession) ForkSession(context.Context, ProviderForkOptions) (string, error) {
	return "", ErrUnsupportedCapability
}
func (s *botScriptSession) Close() error { return nil }
func (s *botScriptSession) SteerTurn(_ context.Context, req ProviderTurnRequest) (string, bool, error) {
	return req.TurnIDHint, true, nil
}

func (s *botScriptSession) StartTurn(_ context.Context, req ProviderTurnRequest) (string, error) {
	d := s.driver
	d.mu.Lock()
	step := botTurnStep{reply: "Done."}
	if len(d.steps) > 0 {
		step, d.steps = d.steps[0], d.steps[1:]
	}
	d.seq++
	turnID := "bot-turn-" + string(rune('a'+d.seq-1))
	d.prompts = append(d.prompts, req.Prompt)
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
		if step.tokens > 0 {
			svc.ObserveStep(context.Background(), sid, StepEvent{TokensDelta: step.tokens})
		}
		if step.report != nil {
			raw, _ := json.Marshal(step.report)
			if err := svc.RecordBotReport(sid, raw); err != nil {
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

type botReportEnv struct {
	*botTestEnv
	driver *botScriptDriver
	clock  *botTestClock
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

func newBotReportEnv(t *testing.T) *botReportEnv {
	t.Helper()
	return newBotReportEnvWith(t, "")
}

// newBotReportEnvWith starts the service with System One at systemOneURL, or
// without System One when it is empty.
func newBotReportEnvWith(t *testing.T, systemOneURL string) *botReportEnv {
	t.Helper()
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR", "KONG_SYSTEMONE_URL"} {
		t.Setenv(k, "")
	}
	clock := &botTestClock{now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.Local)}
	env := &botTestEnv{stateDir: t.TempDir()}
	svc, err := New(Options{
		StateDir:          env.stateDir,
		Now:               clock.Now,
		SystemOneEndpoint: systemOneURL,
		OnBotsChanged: func(res agentproto.BotListResult) {
			env.mu.Lock()
			env.lists = append(env.lists, res)
			env.mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	driver := &botScriptDriver{svc: svc}
	svc.RegisterDriver(driver)
	env.svc = svc
	t.Cleanup(func() { _ = svc.Close() })
	return &botReportEnv{botTestEnv: env, driver: driver, clock: clock}
}

func (e *botReportEnv) createBot(t *testing.T, name string) agentproto.BotView {
	t.Helper()
	v, err := e.svc.UpsertBot(context.Background(), blankBotInput(name))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	return v
}

func (e *botReportEnv) addRoutine(t *testing.T, b agentproto.BotView, title string) agentproto.ScheduledTask {
	t.Helper()
	task, err := e.svc.UpsertScheduledTask(context.Background(), agentproto.ScheduledTaskUpsertInput{
		BotID:    b.ID,
		Title:    title,
		Prompt:   "Look at my sessions and tell me what changed.",
		Enabled:  true,
		Schedule: agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: 60 * 60 * 1000},
	})
	if err != nil {
		t.Fatalf("UpsertScheduledTask: %v", err)
	}
	return task
}

// runRoutine runs a routine now and waits until its report is recorded.
func (e *botReportEnv) runRoutine(t *testing.T, b agentproto.BotView, task agentproto.ScheduledTask) {
	t.Helper()
	before := len(e.reports(b.ID))
	if _, err := e.svc.RunScheduledTaskNow(context.Background(), task.ID); err != nil {
		t.Fatalf("RunScheduledTaskNow: %v", err)
	}
	e.waitReports(t, b.ID, before+1)
	waitForSessionIdle(t, e.svc, b.ChatSessionID)
}

func (e *botReportEnv) reports(botID string) []botReportRecord {
	e.svc.bots.mu.Lock()
	defer e.svc.bots.mu.Unlock()
	return append([]botReportRecord(nil), e.svc.bots.meta.Reports[botID]...)
}

func (e *botReportEnv) waitReports(t *testing.T, botID string, n int) []botReportRecord {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got := e.reports(botID); len(got) >= n {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d reports, have %d", n, len(e.reports(botID)))
	return nil
}

func (e *botReportEnv) view(t *testing.T, botID string) agentproto.BotView {
	t.Helper()
	v, err := e.svc.botView(botID)
	if err != nil {
		t.Fatalf("botView: %v", err)
	}
	return v
}

func (e *botReportEnv) chat(t *testing.T, b agentproto.BotView) agentproto.Session {
	t.Helper()
	sess, _, ok := e.svc.store.FindSession(b.ChatSessionID)
	if !ok {
		t.Fatal("bot chat missing")
	}
	return sess
}

// reportEvents returns the bot_report events stored for the bot chat timeline.
func (e *botReportEnv) reportEvents(t *testing.T, b agentproto.BotView) []agentproto.SchedulerEventMeta {
	t.Helper()
	var out []agentproto.SchedulerEventMeta
	for _, rec := range e.svc.loadPersistedSchedulerEvents(b.ChatSessionID) {
		if rec.Meta.EventKind == agentproto.BotEventReport {
			out = append(out, rec.Meta)
		}
	}
	return out
}

func TestBotRoutineUpsertTiesTheTaskToItsBot(t *testing.T) {
	env := newBotReportEnv(t)
	b := env.createBot(t, "Watcher")
	proj, _, err := env.svc.AddProject("Elsewhere", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	task, err := env.svc.UpsertScheduledTask(context.Background(), agentproto.ScheduledTaskUpsertInput{
		BotID:             b.ID,
		Title:             "Check releases",
		Prompt:            "Check the release.",
		Enabled:           true,
		ProjectID:         proj.ID,
		ThreadMode:        agentproto.ScheduledThreadModeFreshSession,
		RuntimeMode:       agentproto.RuntimeModeFullAccess,
		Schedule:          agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "09:30"},
		WorkspaceStrategy: agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceWorktree},
	})
	if err != nil {
		t.Fatalf("UpsertScheduledTask: %v", err)
	}
	if task.BotID != b.ID || task.ProjectID != b.ProjectID || task.SessionID != b.ChatSessionID ||
		task.ThreadMode != agentproto.ScheduledThreadModeContinue || task.RuntimeMode != agentproto.RuntimeModeWorkspaceWrite || task.DeviceRequirements != nil ||
		agentproto.NormalizeScheduledTaskWorkspaceStrategy(task.WorkspaceStrategy).Type != agentproto.ScheduledWorkspaceRoot {
		t.Fatalf("routine = %+v, want it in the bot chat and folder at the bot's runtime mode", task)
	}

	// An update cannot detach the routine or move it off the bot.
	updated, err := env.svc.UpsertScheduledTask(context.Background(), agentproto.ScheduledTaskUpsertInput{
		ID: task.ID, Title: "Check releases twice", Prompt: "Check.", Enabled: true, ProjectID: proj.ID,
		ThreadMode: agentproto.ScheduledThreadModeNewThread,
		Schedule:   agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "10:00"},
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.BotID != b.ID || updated.ProjectID != b.ProjectID || updated.ThreadMode != agentproto.ScheduledThreadModeNewThread || updated.SessionID != "" {
		t.Fatalf("updated routine = %+v, want the same bot as bot work", updated)
	}

	// An ordinary task cannot become a routine later.
	plain, err := env.svc.UpsertScheduledTask(context.Background(), agentproto.ScheduledTaskUpsertInput{
		Title: "Plain", Prompt: "x", Enabled: true, ProjectID: proj.ID,
		Schedule: agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "11:00"},
	})
	if err != nil {
		t.Fatalf("plain: %v", err)
	}
	again, err := env.svc.UpsertScheduledTask(context.Background(), agentproto.ScheduledTaskUpsertInput{
		ID: plain.ID, BotID: b.ID, Title: "Plain", Prompt: "x", Enabled: true, ProjectID: proj.ID,
		Schedule: agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "11:00"},
	})
	if err != nil || again.BotID != "" || again.ProjectID != proj.ID {
		t.Fatalf("plain task after update = %+v, %v; want it unchanged", again, err)
	}

	v := env.view(t, b.ID)
	if v.RoutineCount != 1 || v.NextRoutineAt == "" {
		t.Fatalf("view routines = %d next %q, want 1 with a next run", v.RoutineCount, v.NextRoutineAt)
	}
	if _, err := env.svc.UpsertScheduledTask(context.Background(), agentproto.ScheduledTaskUpsertInput{
		BotID: "bot_missing", Title: "x", Prompt: "x", Enabled: true,
		Schedule: agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "11:00"},
	}); !errors.Is(err, agentproto.ErrBotNotFound) {
		t.Fatalf("routine for a missing bot: %v, want ErrBotNotFound", err)
	}

	if err := env.svc.DeleteBot(context.Background(), b.ID); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	for _, task := range env.svc.ListScheduledTasks().Tasks {
		if task.BotID == b.ID {
			t.Fatalf("routine %s survived its bot", task.ID)
		}
	}
}

// TestBotChatListsItsRoutinesAndEveryProject covers schedule_list from a bot
// chat: no project_id lists the bot's own folder, "*" lists every project.
func TestBotChatListsItsRoutinesAndEveryProject(t *testing.T) {
	env := newBotReportEnv(t)
	a := env.createBot(t, "Watcher")
	b := env.createBot(t, "Reviewer")
	env.addRoutine(t, a, "Morning brief")
	env.addRoutine(t, b, "Review PRs")
	titles := func(args string) []string {
		t.Helper()
		var raw json.RawMessage
		if args != "" {
			raw = json.RawMessage(args)
		}
		out, err := env.svc.HandleListScheduledTasksMCP(context.Background(), a.ChatSessionID, raw)
		if err != nil {
			t.Fatalf("schedule_list %s: %v", args, err)
		}
		var res struct {
			Tasks []struct {
				Title string `json:"title"`
			} `json:"tasks"`
		}
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatalf("decode %s: %v", out, err)
		}
		var got []string
		for _, task := range res.Tasks {
			got = append(got, task.Title)
		}
		return got
	}
	if got := titles(""); len(got) != 1 || got[0] != "Morning brief" {
		t.Fatalf("schedule_list here = %v, want the bot's own routine", got)
	}
	if got := titles(`{"project_id":"*"}`); len(got) != 2 {
		t.Fatalf("schedule_list * = %v, want both bots' routines", got)
	}
}

// TestBotRoutineTurnTheUserSteersIsUserDirected covers a message the user
// sends while a routine runs: it steers the routine, and from then on the
// turn counts as directed by the user, so its schedule changes need no
// confirmation.
func TestBotRoutineTurnTheUserSteersIsUserDirected(t *testing.T) {
	env := newBotReportEnv(t)
	b := env.createBot(t, "Watcher")
	task := env.addRoutine(t, b, "Hourly look")
	hold := make(chan struct{})
	env.driver.push(botTurnStep{hold: hold, report: &agentproto.BotReport{Status: agentproto.BotReportNothing, Headline: "Nothing new"}, reply: "Checked."})
	if _, err := env.svc.RunScheduledTaskNow(context.Background(), task.ID); err != nil {
		t.Fatalf("RunScheduledTaskNow: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for env.svc.TurnOrigin(b.ChatSessionID) == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := env.svc.TurnOrigin(b.ChatSessionID); got != TurnOriginScheduled {
		t.Fatalf("routine turn origin = %q, want scheduled", got)
	}
	if env.svc.TurnUserDirected(b.ChatSessionID) {
		t.Fatal("a routine turn counted as directed by the user before the user wrote")
	}
	_, _, steered, err := env.svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{SessionID: b.ChatSessionID, Prompt: "Move the brief to 9"})
	if err != nil || !steered {
		t.Fatalf("SteerTurnDetailed = steered %v, err %v; want the message steered into the routine", steered, err)
	}
	if !env.svc.TurnUserDirected(b.ChatSessionID) {
		t.Fatal("a routine turn the user steered should count as directed by the user")
	}
	close(hold)
	env.waitReports(t, b.ID, 1)
	waitForSessionIdle(t, env.svc, b.ChatSessionID)
	if env.svc.TurnUserDirected(b.ChatSessionID) {
		t.Fatal("no turn is running, so nothing is directed by the user")
	}
}

func TestBotRoutineReportsSetUnreadAndAttention(t *testing.T) {
	env := newBotReportEnv(t)
	b := env.createBot(t, "Watcher")
	task := env.addRoutine(t, b, "Morning brief")

	// nothing: recorded as read, the chat stays read.
	env.driver.push(botTurnStep{report: &agentproto.BotReport{Status: agentproto.BotReportNothing, Headline: "Nothing new since 8:00"}, reply: "Checked.", tokens: 1200})
	env.runRoutine(t, b, task)
	if !strings.Contains(env.driver.lastPrompt(), "kind: bot_routine") || !strings.Contains(env.driver.lastPrompt(), "title: Morning brief") {
		t.Fatalf("routine prompt = %q, want a bot_routine envelope", env.driver.lastPrompt())
	}
	if env.chat(t, b).HasUnread {
		t.Fatal("a nothing report raised unread on the bot chat")
	}
	if v := env.view(t, b.ID); v.UnreadCount != 0 || v.AttentionCount != 0 || v.State != agentproto.BotStateQuiet || v.UsageTokens7d != 1200 {
		t.Fatalf("after nothing: %+v", v)
	}

	// update: unread, latest headline.
	env.driver.push(botTurnStep{report: &agentproto.BotReport{Status: agentproto.BotReportUpdate, Headline: "Two PRs merged", Details: "- #12\n- #13"}, reply: "Two PRs merged."})
	env.runRoutine(t, b, task)
	if v := env.view(t, b.ID); v.UnreadCount != 1 || v.AttentionCount != 0 || v.LatestHeadline != "Two PRs merged" {
		t.Fatalf("after update: %+v", v)
	}

	// needs_you: attention, state.
	env.driver.push(botTurnStep{report: &agentproto.BotReport{Status: agentproto.BotReportNeedsYou, Headline: "Release is blocked on your review"}, reply: "Blocked."})
	env.runRoutine(t, b, task)
	v := env.view(t, b.ID)
	if v.UnreadCount != 2 || v.AttentionCount != 1 || v.State != agentproto.BotStateNeedsYou || v.LatestHeadline != "Release is blocked on your review" {
		t.Fatalf("after needs_you: %+v", v)
	}

	events := env.reportEvents(t, b)
	if len(events) != 3 {
		t.Fatalf("timeline has %d report events, want 3", len(events))
	}
	for i, want := range []string{agentproto.BotReportNothing, agentproto.BotReportUpdate, agentproto.BotReportNeedsYou} {
		ev := events[i]
		if ev.Bot == nil || ev.Bot.Status != want || ev.Bot.RoutineID != task.ID || ev.Bot.RoutineTitle != "Morning brief" || ev.TargetTurnID == "" {
			t.Fatalf("event %d = %+v, want status %s for the routine", i, ev, want)
		}
	}

	// Reading the chat reads every report.
	if _, _, err := env.svc.MarkSessionRead(b.ChatSessionID); err != nil {
		t.Fatalf("MarkSessionRead: %v", err)
	}
	if v := env.view(t, b.ID); v.UnreadCount != 0 || v.AttentionCount != 0 || v.State != agentproto.BotStateQuiet {
		t.Fatalf("after reading the chat: %+v", v)
	}
	// Routines keep firing while reports go unread.
	if got := env.svc.ListScheduledTasks().Tasks[0]; !got.Enabled || got.NextRunAt == "" {
		t.Fatalf("routine paused after unread reports: %+v", got)
	}
}

func TestBotRoutineFallbackReports(t *testing.T) {
	env := newBotReportEnv(t)
	b := env.createBot(t, "Watcher")
	task := env.addRoutine(t, b, "Check CI")

	env.driver.push(botTurnStep{reply: "## CI is green again\n\nThe flaky test passed three times."})
	env.runRoutine(t, b, task)
	env.driver.push(botTurnStep{status: "failed", errText: "provider exploded\nstack", reply: ""})
	env.runRoutine(t, b, task)
	env.driver.push(botTurnStep{startErr: errors.New("engine unavailable")})
	if _, err := env.svc.RunScheduledTaskNow(context.Background(), task.ID); err != nil {
		t.Fatalf("RunScheduledTaskNow: %v", err)
	}
	got := env.waitReports(t, b.ID, 3)
	want := []string{"CI is green again", "Routine failed: provider exploded", "Routine failed: engine unavailable"}
	for i, w := range want {
		if got[i].Status != agentproto.BotReportUpdate || got[i].Headline != w {
			t.Fatalf("report %d = %+v, want update %q", i, got[i], w)
		}
	}
}

func TestBotUserTurnsProduceNoReport(t *testing.T) {
	env := newBotReportEnv(t)
	b := env.createBot(t, "Watcher")
	env.driver.push(botTurnStep{reply: "Sure, noted.", tokens: 300})
	if _, _, err := env.svc.StartTurnWithOptions(context.Background(), b.ChatSessionID, "What needs me today?", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	waitForSessionIdle(t, env.svc, b.ChatSessionID)
	deadline := time.Now().Add(2 * time.Second)
	for env.view(t, b.ID).UsageTokens7d == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := len(env.reports(b.ID)); n != 0 {
		t.Fatalf("user turn produced %d reports", n)
	}
	if v := env.view(t, b.ID); v.UsageTokens7d != 300 || v.UnreadCount != 1 {
		t.Fatalf("after a user turn: %+v, want usage counted and the reply unread", v)
	}
	if err := env.svc.RecordBotReport(b.ChatSessionID, json.RawMessage(`{"status":"maybe","headline":"x"}`)); err == nil {
		t.Fatal("an invalid report status was accepted")
	}
}

func TestBotDisabledSkipsRoutinesAndResumesOnSchedule(t *testing.T) {
	env := newBotReportEnv(t)
	b := env.createBot(t, "Watcher")
	task := env.addRoutine(t, b, "Hourly check")
	in := blankBotInput("Watcher")
	in.ID, in.Enabled = b.ID, false
	if _, err := env.svc.UpsertBot(context.Background(), in); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if v := env.view(t, b.ID); v.NextRoutineAt != "" {
		t.Fatalf("disabled bot shows next routine %q", v.NextRoutineAt)
	}
	firstDue := task.NextRunAt
	env.clock.Advance(61 * time.Minute)
	env.svc.RunDueScheduledWork(context.Background())
	got := env.svc.ListScheduledTasks().Tasks[0]
	if got.RunCount != 0 || got.NextRunAt == firstDue || got.NextRunAt == "" || got.LastRunError != "" {
		t.Fatalf("disabled bot routine = %+v, want skipped with the next run kept", got)
	}

	in.Enabled = true
	if _, err := env.svc.UpsertBot(context.Background(), in); err != nil {
		t.Fatalf("enable: %v", err)
	}
	env.driver.push(botTurnStep{report: &agentproto.BotReport{Status: agentproto.BotReportNothing, Headline: "Quiet hour"}})
	env.clock.Advance(61 * time.Minute)
	env.svc.RunDueScheduledWork(context.Background())
	env.waitReports(t, b.ID, 1)
	if got := env.svc.ListScheduledTasks().Tasks[0]; got.RunCount != 1 {
		t.Fatalf("re-enabled routine ran %d times, want 1", got.RunCount)
	}
}

func TestBotNewThreadRoutineStartsBotWork(t *testing.T) {
	env := newBotReportEnv(t)
	b := env.createBot(t, "Watcher")
	task, err := env.svc.UpsertScheduledTask(context.Background(), agentproto.ScheduledTaskUpsertInput{
		BotID: b.ID, Title: "Triage issues", Prompt: "Triage new issues.", Enabled: true,
		ThreadMode: agentproto.ScheduledThreadModeNewThread,
		Schedule:   agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: 60 * 60 * 1000},
	})
	if err != nil {
		t.Fatalf("UpsertScheduledTask: %v", err)
	}
	res, err := env.svc.RunScheduledTaskNow(context.Background(), task.ID)
	if err != nil || res.SessionID == "" {
		t.Fatalf("RunScheduledTaskNow: %+v %v", res, err)
	}
	work, _, ok := env.svc.store.FindSession(res.SessionID)
	if !ok || work.BotID != b.ID || work.Lineage.SpawnedBySessionID != b.ChatSessionID || work.IsBotChat() ||
		agentproto.EngineForProfile(work.EffectiveUserSelection()) != agentproto.EngineCodex {
		t.Fatalf("bot work = %+v, want it tied to the bot and its chat on the bot's engine", work)
	}
	waitForSessionIdle(t, env.svc, work.ID)
	if n := len(env.reports(b.ID)); n != 0 {
		t.Fatalf("bot work wrote %d reports to the chat; only the chat and decision chats report", n)
	}
}

// TestBotScheduleSaveFromChatMakesARoutine checks that schedule_save in a bot
// chat saves a routine of that bot on the bot's model, while the same call
// from bot work saves an ordinary task.
func TestBotScheduleSaveFromChatMakesARoutine(t *testing.T) {
	env := newBotReportEnv(t)
	b := env.createBot(t, "Helper")
	args := json.RawMessage(`{"title":"Hourly check","prompt":"Check the release.","schedule":{"type":"interval","every_ms":3600000}}`)
	raw, err := env.svc.HandleScheduleTaskMCP(context.Background(), b.ChatSessionID, args)
	if err != nil {
		t.Fatalf("schedule_save from the bot chat: %v", err)
	}
	var saved agentproto.ScheduledTask
	for _, task := range env.svc.ListScheduledTasks().Tasks {
		if task.Title == "Hourly check" {
			saved = task
		}
	}
	if saved.ID == "" {
		t.Fatalf("no task saved; result %s", raw)
	}
	if saved.BotID != b.ID || saved.ProjectID != b.ProjectID || saved.Engine != "" || saved.Model != "" ||
		saved.SessionID != b.ChatSessionID {
		t.Fatalf("saved = %+v, want a routine of %s in its chat on the bot's model", saved, b.ID)
	}
	if v := env.view(t, b.ID); v.RoutineCount != 1 {
		t.Fatalf("routine count = %d, want 1", v.RoutineCount)
	}
}

func TestAssistantStartsWithBriefHeartbeatAndAHello(t *testing.T) {
	for _, tc := range []struct {
		lang, name, brief, heartbeat string
	}{
		{"en", "Assistant", "Morning brief", "Heartbeat"},
		{"zh-Hans", "助理", "早报", "心跳"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			env := newBotReportEnv(t)
			// The hello is a chat message: even a bot_report call makes no report.
			env.driver.push(botTurnStep{reply: "Hi, I'm your assistant.", report: &agentproto.BotReport{Status: agentproto.BotReportUpdate, Headline: "Hello"}})
			in := blankBotInput(tc.name)
			in.Main, in.Language, in.DecidesFor = true, tc.lang, agentproto.BotDecidesAll
			b, err := env.svc.UpsertBot(context.Background(), in)
			if err != nil {
				t.Fatalf("UpsertBot: %v", err)
			}
			if !b.Main || b.Language != tc.lang || b.DecidesFor != agentproto.BotDecidesAll {
				t.Fatalf("bot = %+v, want the assistant in %s deciding for everything", b.Bot, tc.lang)
			}
			got, err := env.svc.BotInstructions(b.ID)
			if err != nil || got.Text != assistantInstructions(tc.name) || !strings.HasPrefix(got.Text, "# "+tc.name+"\n") {
				t.Fatalf("instructions = %q, %v; want the assistant BOT.md", got.Text, err)
			}
			// The hello runs at once, as a hidden prompt with the real schedule.
			deadline := time.Now().Add(3 * time.Second)
			for env.driver.lastPrompt() == "" && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			waitForSessionIdle(t, env.svc, b.ChatSessionID)
			hello, ok := agentproto.ParseSystemEventPrompt(env.driver.lastPrompt())
			if !ok || hello.Kind != agentproto.TurnItemSourceBotHello ||
				!strings.Contains(hello.Body, "check in every 15 minutes and send a morning brief at 08:30") {
				t.Fatalf("first turn prompt = %q, want the hello with the schedule", env.driver.lastPrompt())
			}
			if got := turnOriginForPrompt(env.chat(t, b), env.driver.lastPrompt(), false); got != TurnOriginHello {
				t.Fatalf("hello origin = %q, want %q", got, TurnOriginHello)
			}
			time.Sleep(50 * time.Millisecond)
			if got := env.reports(b.ID); len(got) != 0 {
				t.Fatalf("reports = %+v, want none from the hello", got)
			}
			if got := env.reportEvents(t, b); len(got) != 0 {
				t.Fatalf("report events = %+v, want none from the hello", got)
			}
			var brief, heartbeat *agentproto.ScheduledTask
			for _, task := range env.svc.ListScheduledTasks().Tasks {
				if task.BotID != b.ID {
					continue
				}
				task := task
				switch task.Schedule.Type {
				case agentproto.ScheduleTypeFixedTime:
					brief = &task
				case agentproto.ScheduleTypeInterval:
					heartbeat = &task
				default:
					t.Fatalf("unexpected routine %+v", task)
				}
			}
			if brief == nil || brief.Title != tc.brief || !brief.Enabled || brief.Schedule.TimeOfDay != assistantBriefTime ||
				brief.ThreadMode != agentproto.ScheduledThreadModeContinue || brief.SessionID != b.ChatSessionID || brief.RunCount != 0 {
				t.Fatalf("brief = %+v, want an enabled %q at 08:30 in the chat that has not run", brief, tc.brief)
			}
			if heartbeat == nil || heartbeat.Title != tc.heartbeat || !heartbeat.Enabled || heartbeat.Schedule.EveryMs != agentproto.DefaultBotHeartbeatEveryMs ||
				heartbeat.SessionID != b.ChatSessionID || heartbeat.RunCount != 0 || heartbeat.Prompt != assistantHeartbeatPrompt {
				t.Fatalf("heartbeat = %+v, want an enabled %q every 15 minutes in the chat", heartbeat, tc.heartbeat)
			}
			if v := env.view(t, b.ID); v.HeartbeatTaskID != heartbeat.ID || v.RoutineCount != 1 {
				t.Fatalf("view = heartbeat %q, %d routines; want the heartbeat %q and only the brief counted", v.HeartbeatTaskID, v.RoutineCount, heartbeat.ID)
			}

			// One assistant per computer.
			second := blankBotInput("Second")
			second.Main = true
			if _, err := env.svc.UpsertBot(context.Background(), second); !errors.Is(err, agentproto.ErrBotMainExists) {
				t.Fatalf("second assistant err = %v, want ErrBotMainExists", err)
			}
			// An extra bot keeps the short placeholder and gets no routine.
			extra := env.createBot(t, "Plain")
			if extra.Main {
				t.Fatal("extra bot marked main")
			}
			if got, _ := env.svc.BotInstructions(extra.ID); got.Text != botBlankInstructions("Plain") {
				t.Fatalf("extra instructions = %q", got.Text)
			}
			for _, task := range env.svc.ListScheduledTasks().Tasks {
				if task.BotID == extra.ID {
					t.Fatalf("extra bot got routine %+v", task)
				}
			}
		})
	}
}

func TestBotIntervalRoutinesSkipQuietHours(t *testing.T) {
	env := newBotReportEnv(t)
	b := env.createBot(t, "Watcher") // quiet 22:00 to 08:00; the clock starts at 09:00
	task := env.addRoutine(t, b, "Hourly look")
	env.clock.Advance(13*time.Hour + 30*time.Minute) // 22:30
	env.svc.RunDueScheduledWork(context.Background())
	got := env.svc.ListScheduledTasks().Tasks[0]
	if got.RunCount != 0 || got.NextRunAt == task.NextRunAt || got.NextRunAt == "" || got.LastRunError != "" {
		t.Fatalf("interval routine during quiet hours = %+v, want skipped with the next run kept", got)
	}
	env.driver.push(botTurnStep{report: &agentproto.BotReport{Status: agentproto.BotReportNothing, Headline: "Quiet"}})
	env.clock.Advance(10 * time.Hour) // 08:30 the next day
	env.svc.RunDueScheduledWork(context.Background())
	env.waitReports(t, b.ID, 1)
	if got := env.svc.ListScheduledTasks().Tasks[0]; got.RunCount != 1 {
		t.Fatalf("interval routine after quiet hours ran %d times, want 1", got.RunCount)
	}
}

func TestBotViewListsRecentReportsNewestFirst(t *testing.T) {
	env := newBotReportEnv(t)
	b := env.createBot(t, "Watcher")
	task := env.addRoutine(t, b, "Hourly check")
	env.driver.push(botTurnStep{report: &agentproto.BotReport{Status: agentproto.BotReportNeedsYou, Headline: "Release waits on you"}})
	env.runRoutine(t, b, task)
	env.clock.Advance(time.Minute)
	env.driver.push(botTurnStep{report: &agentproto.BotReport{Status: agentproto.BotReportNothing, Headline: "Nothing changed"}})
	env.runRoutine(t, b, task)
	v := env.view(t, b.ID)
	// The unread needs-you report stays the latest line over the later quiet check.
	if v.LatestReportStatus != agentproto.BotReportNeedsYou || v.LatestHeadline != "Release waits on you" {
		t.Fatalf("latest = %q %q, want the unread needs-you report", v.LatestReportStatus, v.LatestHeadline)
	}
	if len(v.RecentReports) != 2 || v.RecentReports[0].Status != agentproto.BotReportNothing ||
		v.RecentReports[1].Status != agentproto.BotReportNeedsYou || v.RecentReports[1].RoutineTitle != "Hourly check" ||
		v.RecentReports[0].ID == "" || v.RecentReports[0].ID == v.RecentReports[1].ID {
		t.Fatalf("recent = %+v, want both reports newest first with their routine", v.RecentReports)
	}
	if !v.RecentReports[1].Unread || v.RecentReports[0].Unread || v.AttentionCount != 1 {
		t.Fatalf("recent = %+v attention %d, want the needs-you report unread", v.RecentReports, v.AttentionCount)
	}
}

func TestHeartbeatCadence(t *testing.T) {
	for everyMs, want := range map[int64]string{
		15 * 60_000:  "every 15 minutes",
		30 * 60_000:  "every 30 minutes",
		60 * 60_000:  "every hour",
		120 * 60_000: "every 2 hours",
		90 * 60_000:  "every 90 minutes",
	} {
		if got := heartbeatCadence(everyMs); got != want {
			t.Errorf("heartbeatCadence(%d) = %q, want %q", everyMs, got, want)
		}
	}
}
