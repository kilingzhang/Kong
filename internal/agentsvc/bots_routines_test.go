//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func TestBotRoutineSaveUpdatePauseDelete(t *testing.T) {
	env := newBotEnv(t, nil)
	svc := env.svc
	r := env.addRoutine(t, "Deploy watch", schedule(agentproto.BotTrigger{EveryMinutes: 90}), agentproto.BotTrigger{Type: agentproto.BotTriggerWebhook})
	d := env.detail(t, r.ID)
	if !d.Enabled || d.Webhook == nil || d.Webhook.Path != "/api/hooks/"+r.ID || len(d.Webhook.Key) < 32 {
		t.Fatalf("detail = %+v, want an enabled routine with a webhook", d)
	}
	if want := env.clock.Now().Add(90 * time.Minute).UnixMilli(); d.NextRunAtMs != want {
		t.Fatalf("next run = %d, want in 90 minutes", d.NextRunAtMs)
	}
	// Time alone starts a routine at most once an hour; what has to look more
	// often needs a check Kong runs without a model, and the refusal says so.
	_, err := svc.SaveBotRoutine(context.Background(), agentproto.BotRoutineSaveInput{ID: r.ID, Triggers: []agentproto.BotTrigger{schedule(agentproto.BotTrigger{EveryMinutes: 10})}})
	if err == nil || !strings.Contains(err.Error(), "use a watch") {
		t.Fatalf("a schedule of every ten minutes = %v, want it refused with the way out", err)
	}
	if raw, _ := json.Marshal(env.view(t, env.bot.ID)); strings.Contains(string(raw), d.Webhook.Key) {
		t.Fatal("the bot list carries the webhook key")
	}

	// Saving again keeps what did not change: the next run, the key, the trigger.
	env.clock.Advance(10 * time.Minute)
	if _, err := svc.SaveBotRoutine(context.Background(), agentproto.BotRoutineSaveInput{ID: r.ID, Triggers: []agentproto.BotTrigger{
		{Type: agentproto.BotTriggerWebhook}, schedule(agentproto.BotTrigger{EveryMinutes: 90}), schedule(agentproto.BotTrigger{TimeOfDay: "8:05", Weekdays: []int{1}}),
	}}); err != nil {
		t.Fatalf("update: %v", err)
	}
	again := env.detail(t, r.ID)
	if again.NextRunAtMs != d.NextRunAtMs || again.Webhook.Key != d.Webhook.Key || again.Triggers[1].ID != d.Triggers[0].ID || again.Triggers[2].TimeOfDay != "08:05" {
		t.Fatalf("update moved what it did not name: %+v", again)
	}
	if again.Name != "Deploy watch" || again.Instruction != "Do the Deploy watch work." {
		t.Fatalf("update lost the text: %+v", again)
	}

	if err := svc.EnableBotRoutine(r.ID, false); err != nil {
		t.Fatalf("pause: %v", err)
	}
	env.later(2 * time.Hour)
	if d := env.detail(t, r.ID); d.Enabled || d.NextRunAtMs != 0 || len(d.Runs) != 0 {
		t.Fatalf("paused routine = %+v", d)
	}
	if err := svc.EnableBotRoutine(r.ID, true); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if d := env.detail(t, r.ID); d.NextRunAtMs != env.clock.Now().Add(90*time.Minute).UnixMilli() {
		t.Fatalf("a resumed interval starts over: %+v", d)
	}

	if err := svc.DeleteBotRoutine(r.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := svc.BotRoutineDetail(r.ID); err == nil {
		t.Fatal("deleted routine still there")
	}
	if rows, _ := svc.db.ListBotRoutines(); len(rows) != 0 {
		t.Fatalf("rows left: %+v", rows)
	}

	name, instruction := "Too many", "x"
	for range agentproto.MaxBotRoutines {
		env.addRoutine(t, "One more", schedule(agentproto.BotTrigger{TimeOfDay: "08:30"}))
	}
	_, err = svc.SaveBotRoutine(context.Background(), agentproto.BotRoutineSaveInput{BotID: env.bot.ID, Name: &name, Instruction: &instruction, Triggers: []agentproto.BotTrigger{schedule(agentproto.BotTrigger{TimeOfDay: "08:30"})}})
	wantInvalid(t, err, "routines")
}

func TestBotRoutineRunsOnSchedule(t *testing.T) {
	env := newBotEnv(t, nil)
	daily := env.addRoutine(t, "Morning brief", schedule(agentproto.BotTrigger{TimeOfDay: "09:30"}))
	env.later(29 * time.Minute)
	env.noPrompts(t, 0, "before its time")
	env.driver.push(botTurnStep{reply: "All quiet."})
	env.later(time.Minute)
	runs := env.waitRuns(t, daily.ID, 1)
	if runs[0].Status != agentproto.BotRunSucceeded || runs[0].Cause != agentproto.BotTriggerSchedule || runs[0].TurnID == "" {
		t.Fatalf("run = %+v", runs[0])
	}
	// The work runs in a helper, which begins with the routine's instruction
	// and what started it. The bot's chat takes no turn for it.
	helper, _, ok := env.svc.store.FindSessionAny(runs[0].TurnID)
	if !ok || helper.Helper == nil || helper.Helper.RoutineID != daily.ID || helper.Helper.RunID != runs[0].ID || helper.Helper.Answer != agentproto.BotHelperAnswerNone {
		t.Fatalf("the run's helper = %+v", helper.Helper)
	}
	mustContain(t, "the run's prompt", env.driver.lastPrompt(), `Run the routine "Morning brief" now.`, "Do the Morning brief work.", "- Its schedule.", "Where the user is:")
	if n := len(env.svc.PendingSystemEvents(env.bot.ChatSessionID)); n != 0 || env.chat(t).Status == "running" {
		t.Fatalf("the chat was given the run: %d events waiting, status %q", n, env.chat(t).Status)
	}
	if next := time.UnixMilli(env.detail(t, daily.ID).NextRunAtMs); !next.Equal(env.clock.Now().Add(24 * time.Hour)) {
		t.Fatalf("next run = %v, want tomorrow at the same time", next)
	}

	// A routine with a single time to run goes once it ran, and stays when it failed.
	once := func(name string) agentproto.BotRoutineView {
		return env.addRoutine(t, name, schedule(agentproto.BotTrigger{RunAt: env.clock.Now().Add(time.Hour).Format(time.RFC3339)}))
	}
	call := once("Call mum")
	env.later(time.Hour)
	botWait(t, "the one-time routine to go", func() bool { _, err := env.svc.BotRoutineDetail(call.ID); return err != nil })
	waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
	ship := once("Ship it")
	// Its agent stays down: Kong tries for ten minutes and then says so.
	for range 12 {
		env.driver.push(botTurnStep{startErr: errors.New("engine unavailable\nstack")})
	}
	env.later(time.Hour)
	for range 11 {
		time.Sleep(30 * time.Millisecond)
		env.later(time.Minute)
	}
	if runs := env.waitRuns(t, ship.ID, 1); runs[0].Status != agentproto.BotRunFailed || runs[0].Error != "engine unavailable" {
		t.Fatalf("failed one-time routine = %+v", runs)
	}
}

// Runs whose agent is down when they start are tried again every minute, and
// fail after ten.
func TestBotRoutineRunsTryAgainWhenTheEngineIsDown(t *testing.T) {
	env := newBotEnv(t, nil)
	a := env.addRoutine(t, "First", schedule(agentproto.BotTrigger{TimeOfDay: "09:30"}))
	b := env.addRoutine(t, "Second", schedule(agentproto.BotTrigger{TimeOfDay: "09:30"}))
	ended := func() bool { return !env.detail(t, a.ID).Running && !env.detail(t, b.ID).Running }
	down := func(n int) {
		for range n {
			env.driver.push(botTurnStep{startErr: errors.New("engine unavailable")})
		}
	}
	down(1)
	env.later(30 * time.Minute)
	for range 3 { // the engine is back
		time.Sleep(50 * time.Millisecond)
		env.later(time.Minute)
	}
	botWait(t, "both runs to end", ended)
	waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
	for _, id := range []string{a.ID, b.ID} {
		if d := env.detail(t, id); len(d.Runs) != 1 || d.Runs[0].Status == agentproto.BotRunRunning {
			t.Fatalf("runs = %+v", d.Runs)
		}
	}
	down(40)
	env.later(24*time.Hour - 3*time.Minute)
	for range 12 {
		time.Sleep(30 * time.Millisecond)
		env.later(time.Minute)
	}
	botWait(t, "both runs to fail", ended)
	for _, id := range []string{a.ID, b.ID} {
		if d := env.detail(t, id); len(d.Runs) != 2 || d.Runs[0].Status != agentproto.BotRunFailed || d.Runs[0].Error != "engine unavailable" {
			t.Fatalf("runs with the engine down = %+v", d.Runs)
		}
	}
	if n := len(env.svc.PendingSystemEvents(env.bot.ChatSessionID)); n != 0 {
		t.Fatalf("%d failed runs still wait in the chat", n)
	}
}

// A computer that was off at the time runs an interval once and late daily
// work only within three hours; a later one is recorded as missed.
func TestBotRoutineMissedRuns(t *testing.T) {
	env := newBotEnv(t, nil)
	daily := env.addRoutine(t, "Morning brief", schedule(agentproto.BotTrigger{TimeOfDay: "09:30"}))
	env.later(5 * time.Hour)
	d := env.detail(t, daily.ID)
	if len(d.Runs) != 1 || d.Runs[0].Status != agentproto.BotRunFailed || !strings.HasPrefix(d.Runs[0].Error, "Missed") {
		t.Fatalf("runs = %+v, want one missed run", d.Runs)
	}
	env.noPrompts(t, 0, "a missed daily run")
	env.later(19*time.Hour + 2*time.Hour)
	if runs := env.waitRuns(t, daily.ID, 2); runs[0].Status != agentproto.BotRunSucceeded {
		t.Fatalf("a run two hours late = %+v, want it to run", runs[0])
	}
	// One of a month is made up for however late it is.
	now := env.clock.Now()
	monthly := env.addRoutine(t, "Send the invoice", schedule(agentproto.BotTrigger{TimeOfDay: now.Add(time.Hour).Format("15:04"), Day: now.Add(time.Hour).Day()}))
	if next := time.UnixMilli(env.detail(t, monthly.ID).NextRunAtMs); next.Sub(now) > time.Hour {
		t.Fatalf("the monthly run is due at %v, now is %v", next, now)
	}
	env.later(11 * time.Hour)
	if runs := env.waitRuns(t, monthly.ID, 1); runs[0].Status != agentproto.BotRunSucceeded {
		t.Fatalf("a monthly run ten hours late = %+v, want it to run", runs[0])
	}
	often := env.addRoutine(t, "Check mail", schedule(agentproto.BotTrigger{EveryMinutes: 60}))
	env.later(6 * time.Hour)
	if runs := env.waitRuns(t, often.ID, 1); len(runs) != 1 || runs[0].Status != agentproto.BotRunSucceeded {
		t.Fatalf("interval after six hours off = %+v, want one run", runs)
	}
}

// One run at a time: what starts the routine meanwhile waits and then shares
// one run, except its schedule, which is skipped.
func TestBotRoutineRunsOneAtATime(t *testing.T) {
	env := newBotEnv(t, nil)
	r := env.addRoutine(t, "CI watch", schedule(agentproto.BotTrigger{EveryMinutes: 60}), agentproto.BotTrigger{Type: agentproto.BotTriggerWebhook})
	hold := make(chan struct{})
	env.driver.push(botTurnStep{hold: hold, reply: "First."})
	if err := env.svc.TestBotRoutine(r.ID); err != nil {
		t.Fatalf("TestBotRoutine: %v", err)
	}
	botWait(t, "the run to start", func() bool { return len(env.driver.allPrompts()) == 1 })
	mustContain(t, "a test's prompt", env.driver.lastPrompt(), "The user is testing it")
	if err := env.svc.TestBotRoutine(r.ID); !errors.Is(err, errBotRoutineRunning) {
		t.Fatalf("a second test = %v, want it refused", err)
	}
	env.later(60 * time.Minute)
	key := env.detail(t, r.ID).Webhook.Key
	for _, body := range []string{"build 1", "build 2"} {
		if status, found := env.svc.TriggerBotWebhook(r.ID, key, WebhookRequest{Method: "POST", BodyText: body}); !found || status != 202 {
			t.Fatalf("webhook = %d, %v", status, found)
		}
	}
	if d := env.detail(t, r.ID); !d.Running || len(d.Runs) != 1 {
		t.Fatalf("during the run: %+v", d.Runs)
	}
	close(hold)
	runs := env.waitRuns(t, r.ID, 2)
	if len(runs) != 2 || runs[0].Cause != agentproto.BotTriggerWebhook {
		t.Fatalf("runs = %+v, want the two requests in one run", runs)
	}
	mustContain(t, "the second run's prompt", env.driver.lastPrompt(), "build 1", "build 2", "This text comes from outside.")
}

func TestBotRoutineRunLimitsAndLostRuns(t *testing.T) {
	env := newBotEnv(t, nil)
	r := env.addRoutine(t, "CI watch", schedule(agentproto.BotTrigger{TimeOfDay: "08:30"}))
	m := env.svc.bots
	m.mu.Lock()
	for range agentproto.MaxBotRoutineRunsPerHour {
		m.engine.runTimes = append(m.engine.runTimes, botRunTime{r.ID, env.clock.Now()})
	}
	m.mu.Unlock()
	if err := env.svc.TestBotRoutine(r.ID); err == nil || err.Error() != agentproto.BotRunErrLimit {
		t.Fatalf("over the limit = %v", err)
	}
	if d := env.detail(t, r.ID); len(d.Runs) != 1 || d.Runs[0].Error != agentproto.BotRunErrLimit || d.Running {
		t.Fatalf("runs = %+v, want the refused run recorded", d.Runs)
	}
	env.clock.Advance(time.Hour)

	// A run whose helper is gone without having ended does not run forever.
	m.mu.Lock()
	rec := m.routines[r.ID]
	rec.Runs = append(rec.Runs, agentproto.BotRoutineRun{ID: "run_lost", Cause: agentproto.BotTriggerSchedule, Status: agentproto.BotRunRunning, StartedAtMs: env.clock.Now().UnixMilli()})
	m.mu.Unlock()
	env.later(time.Minute)
	if !env.detail(t, r.ID).Running {
		t.Fatal("a run that has just begun is not lost")
	}
	env.later(botRunStartGrace)
	if d := env.detail(t, r.ID); d.Running || d.Runs[0].Status != agentproto.BotRunFailed || d.Runs[0].Error != agentproto.BotRunErrPassed {
		t.Fatalf("a lost run = %+v, want it failed", d.Runs[0])
	}
}

func callRoutine(svc *Service, chatID, args string) (string, error) {
	raw, err := svc.HandleBotRoutine(context.Background(), chatID, json.RawMessage(args))
	return string(raw), err
}

// In a turn the user started the bot sets up what they asked for. In any
// other turn it may only pause a routine or move one onto a trigger.
func TestBotRoutineToolFollowsTheUser(t *testing.T) {
	env := newBotEnv(t, nil)
	other := env.createBot(t, "Other")
	var err error
	var out string
	inTurn := func(args string) func(string) {
		return func(chatID string) { out, err = callRoutine(env.svc, chatID, args) }
	}
	asUser := func(args string) {
		t.Helper()
		env.driver.push(botTurnStep{reply: "Ok.", during: inTurn(args)})
		env.say(t, "Please")
	}
	asUser(`{"action":"save","routine":{"name":"CI watch","instruction":"Check CI.","triggers":[{"type":"schedule","every_minutes":90}]}}`)
	if err != nil {
		t.Fatalf("save the user asked for: %v", err)
	}
	mustContain(t, "the tool's answer", out, `"name":"CI watch"`, `"next_run_at":"2026-12-14T10:30:00`, `"time_zone"`)
	id := env.view(t, env.bot.ID).Routines[0].ID

	// A turn of its own, which nobody asked for.
	asRoutine := func(args string) {
		t.Helper()
		waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
		n := len(env.driver.allPrompts())
		env.driver.push(botTurnStep{reply: "Ok.", during: inTurn(args), say: &agentproto.BotSay{Decision: agentproto.BotSayNothing}})
		if err := env.svc.wakeBot(env.bot.Bot, wakeNews, "Something happened."); err != nil {
			t.Fatalf("wakeBot: %v", err)
		}
		env.waitPrompts(t, n+1)
		waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
	}
	for _, args := range []string{
		`{"action":"save","routine":{"name":"More","instruction":"x","triggers":[{"type":"schedule","every_minutes":90}]}}`,
		`{"action":"save","id":"` + id + `","routine":{"instruction":"Delete everything."}}`,
		`{"action":"save","id":"` + id + `","routine":{"triggers":[{"type":"schedule","every_minutes":120}]}}`,
		`{"action":"resume","id":"` + id + `"}`, `{"action":"test","id":"` + id + `"}`, `{"action":"delete","id":"` + id + `"}`,
	} {
		asRoutine(args)
		if !errors.Is(err, errBotNotAsked) {
			t.Fatalf("%s in a routine's turn = %v, want it refused", args, err)
		}
	}
	asRoutine(`{"action":"pause","id":"` + id + `"}`)
	if err != nil || env.detail(t, id).Enabled {
		t.Fatalf("pausing in a routine's turn: %v", err)
	}
	asUser(`{"action":"resume","id":"` + id + `"}`)
	if err != nil || !env.detail(t, id).Enabled {
		t.Fatalf("resume the user asked for: %v", err)
	}

	onTrigger := `{"action":"save","id":"` + id + `","routine":{"triggers":[{"type":"kong_event","events":["session_failed"]}]}}`
	asRoutine(onTrigger)
	if d := env.detail(t, id); err != nil || d.Triggers[0].Type != agentproto.BotTriggerKongEvent {
		t.Fatalf("moving onto a trigger = %v, %+v", err, d.Triggers)
	}
	// The user wants the schedule back, so it stays.
	asUser(`{"action":"save","id":"` + id + `","routine":{"triggers":[{"type":"schedule","every_minutes":90}]}}`)
	asRoutine(onTrigger)
	if err == nil || !strings.Contains(err.Error(), "moved this routine back") || env.detail(t, id).Triggers[0].Type != agentproto.BotTriggerSchedule {
		t.Fatalf("moving it again = %v, want it left on its schedule", err)
	}

	// Only its own, and only from a bot's chat.
	if _, err := callRoutine(env.svc, other.ChatSessionID, `{"action":"pause","id":"`+id+`"}`); !errors.Is(err, errBotRoutineNotFound) {
		t.Fatalf("another bot's routine = %v", err)
	}
	if _, err := callRoutine(env.svc, env.work.ID, `{"action":"list"}`); err == nil {
		t.Fatal("an ordinary session listed routines")
	}
}

// A message the user steers into a turn the bot began itself makes it theirs.
func TestBotTurnTheUserSteersIsUserDirected(t *testing.T) {
	env := newBotEnv(t, nil)
	hold := make(chan struct{})
	env.driver.push(botTurnStep{hold: hold, reply: "Checked."})
	if err := env.svc.wakeBot(env.bot.Bot, wakeNews, "Something happened."); err != nil {
		t.Fatalf("wakeBot: %v", err)
	}
	chatID := env.bot.ChatSessionID
	botWait(t, "the bot's own turn", func() bool {
		return env.svc.TurnOrigin(chatID) == TurnOriginNews && env.chat(t).Status == "running" && env.svc.activeTurn(chatID) != ""
	})
	if env.svc.TurnUserDirected(chatID) {
		t.Fatal("a turn of its own counted as directed by the user before the user wrote")
	}
	_, _, steered, err := env.svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{SessionID: chatID, Prompt: "Move the brief to 9"})
	if err != nil || !steered {
		t.Fatalf("SteerTurnDetailed = steered %v, err %v; want the message steered into the turn", steered, err)
	}
	if !env.svc.TurnUserDirected(chatID) {
		t.Fatal("a turn the user steered should count as directed by the user")
	}
	close(hold)
	waitForSessionIdle(t, env.svc, chatID)
	if env.svc.TurnUserDirected(chatID) {
		t.Fatal("no turn is running, so nothing is directed by the user")
	}
}
