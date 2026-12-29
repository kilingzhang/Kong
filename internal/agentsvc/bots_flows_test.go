//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// botFlowEnv is a bot on a computer whose engine only writes runs down; the
// test moves them.
type botFlowEnv struct {
	*botEnv
	engine *beginner
}

func newBotFlowEnv(t *testing.T) *botFlowEnv {
	t.Helper()
	env := &botFlowEnv{botEnv: newBotEnv(t, nil)}
	env.noCheckIns(t)
	env.engine = &beginner{mod: env.svc.Flows()}
	env.svc.SetFlowEngine(env.engine)
	return env
}

// kong writes records of a run as the engine does.
func (e *botFlowEnv) kong(t *testing.T, id string, records ...agentproto.FlowRecord) {
	t.Helper()
	if _, _, err := e.engine.mod.Do(id, newID("test"), agentproto.IssueAuthor{Kind: agentproto.IssueByKong}, func(*flow.State) ([]agentproto.FlowRecord, error) {
		return records, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func enterRecord(node string, round int) agentproto.FlowRecord {
	return agentproto.FlowRecord{Kind: agentproto.FlowRecordEnter, Enter: &agentproto.FlowEnter{Visit: "v-" + node, Node: node, Round: round}}
}

// begunRecord leaves the Start node a run begins at.
func begunRecord() agentproto.FlowRecord {
	return agentproto.FlowRecord{Kind: agentproto.FlowRecordMove, Move: &agentproto.FlowMove{Visit: "v1", Exit: agentproto.FlowExitOK}}
}

func leaveRecord(node, exit string) agentproto.FlowRecord {
	return agentproto.FlowRecord{Kind: agentproto.FlowRecordMove, Move: &agentproto.FlowMove{Visit: "v-" + node, Exit: exit}}
}

func workRecord(node, text string, results map[string]string) agentproto.FlowRecord {
	return agentproto.FlowRecord{Kind: agentproto.FlowRecordWork, Work: &agentproto.FlowWork{Visit: "v-" + node, State: agentproto.FlowWorkDone, Text: text, Results: results}}
}

func waitRecord(node, text string) agentproto.FlowRecord {
	return agentproto.FlowRecord{Kind: agentproto.FlowRecordWait, Wait: &agentproto.FlowWait{Visit: "v-" + node, For: agentproto.FlowWaitUser, Text: text}}
}

func endRecord(name string) agentproto.FlowRecord {
	return agentproto.FlowRecord{Kind: agentproto.FlowRecordEnd, End: &agentproto.FlowEnd{How: agentproto.FlowEnded, Name: name}}
}

// inTurn has the bot do something in a turn the user starts with text, or, for
// "", in one it was woken to by itself.
func (e *botFlowEnv) inTurn(t *testing.T, text string, do func(chatID string)) {
	t.Helper()
	waitForSessionIdle(t, e.svc, e.bot.ChatSessionID)
	n := len(e.driver.allPrompts())
	step := botTurnStep{reply: "Ok.", during: do}
	if text != "" {
		e.driver.push(step)
		e.svc.noteBotUserMessage(context.Background(), e.bot.ChatSessionID, text, "", nil)
		e.say(t, text)
		return
	}
	step.say = &agentproto.BotSay{Decision: agentproto.BotSayNothing}
	e.driver.push(step)
	if err := e.svc.wakeBot(e.bot.Bot, wakeNews, "Something happened."); err != nil {
		t.Fatalf("wakeBot: %v", err)
	}
	e.waitPrompts(t, n+1)
}

// started has the bot start a Workflow in such a turn, and returns the run.
func (e *botFlowEnv) started(t *testing.T, text, args string) agentproto.Flow {
	t.Helper()
	var out map[string]any
	e.inTurn(t, text, func(chatID string) { out = e.giveWork(t, chatID, args) })
	id, _ := out["id"].(string)
	f, err := e.engine.mod.Flow(id)
	if err != nil {
		t.Fatalf("work answers %v: %v", out, err)
	}
	return f
}

func (e *botFlowEnv) work(chatID, args string) (string, error) {
	raw, err := e.svc.HandleBotWork(context.Background(), chatID, json.RawMessage(args))
	return string(raw), err
}

func (e *botFlowEnv) noStarts(t *testing.T, chatID, args, field, why string) {
	t.Helper()
	_, err := e.work(chatID, args)
	var invalid *agentproto.BotInvalidError
	if !errors.As(err, &invalid) || invalid.Field != field || !strings.Contains(invalid.Reason, why) {
		t.Fatalf("work %s = %v, want %s refused with %q", args, err, field, why)
	}
}

// TestABotHasAWorkflowRun: a run the user asks a bot for belongs to the bot,
// carries the user's words, and works with the agent and mode of its chat. One
// the bot begins by itself counts as its own.
func TestABotHasAWorkflowRun(t *testing.T) {
	env := newBotFlowEnv(t)
	chat := env.bot.ChatSessionID
	proj := env.svc.Index().Projects
	kong := proj[slices.IndexFunc(proj, func(p agentproto.Project) bool { return p.Name == "Kong" })]

	// A long message goes along whole.
	long := "Fix the login, please." + strings.Repeat(" It has to work on a slow line too.", 20)
	f := env.started(t, long, `{"action":"start","workflow":"small fix","about":"Login","task":"The login fails on a slow line.","project":"Kong"}`)
	in := env.engine.last(t, 1)
	if in.Template != flow.BuiltInSmallFix || in.Name != "Login" || in.ProjectID != kong.ID || in.From != chat || in.Mode != "" || len(in.Allowed) != 0 || in.Who != (agentproto.FlowAgent{}) {
		t.Errorf("begun with %+v", in)
	}
	mustContain(t, "what it is to reach", in.Wanted, "The login fails on a slow line.", "The user's message this is for:\n> "+long)
	if want := (agentproto.FlowOwner{Kind: agentproto.FlowOwnerBot, ID: env.bot.ID, Title: "Watcher"}); f.Owner != want {
		t.Errorf("it belongs to %+v", f.Owner)
	}
	if by := env.engine.by[0]; by.Kind != agentproto.IssueByBot && by.ID != chat {
		t.Errorf("started by %+v", by)
	}
	env.noHelpers(t)

	own := env.started(t, "", `{"action":"start","workflow":"`+flow.BuiltInResearch+`","task":"Read what changed\nin the feeds."}`)
	in = env.engine.last(t, 2)
	if !own.Owner.Own || own.Name != "Read what changed" || strings.Contains(in.Wanted, "message this is for") || in.ProjectID != "" {
		t.Errorf("one of its own: %+v with %+v", own.Owner, in)
	}

	env.inTurn(t, "And now", func(chatID string) {
		env.noStarts(t, chatID, `{"action":"start","workflow":"Sweep","task":"x"}`, "workflow", "none called Sweep")
		env.noStarts(t, chatID, `{"action":"start","workflow":"small fix"}`, "task", "complete on its own")
		env.noStarts(t, chatID, `{"action":"start","workflow":"small fix","task":"x","after":["sess-1"]}`, "after", "waits for no helper")
		env.noStarts(t, chatID, `{"action":"start","workflow":"small fix","task":"x","project":"Nowhere"}`, "project", "no project called Nowhere")
		env.noStarts(t, chatID, `{"action":"start","workflow":"small fix","task":"x","computer":"Nowhere"}`, "computer", "Nowhere")
	})
	env.engine.last(t, 2)

	// A computer without runs says so, and nothing else breaks.
	env.svc.SetFlowEngine(nil)
	env.inTurn(t, "Again", func(chatID string) {
		env.noStarts(t, chatID, `{"action":"start","workflow":"small fix","task":"x"}`, "workflow", errNoFlowsHere.Error())
	})
}

// TestWorkOfABotsOwnRunTakesItsEffort: nobody waits for it, so its nodes think
// as hard as the bot's other work of its own does.
func TestWorkOfABotsOwnRunTakesItsEffort(t *testing.T) {
	env := newBotFlowEnv(t)
	env.driver.mu.Lock()
	env.driver.models = []agentproto.ModelOption{{ID: "gpt-5.3-codex", Model: "gpt-5.3-codex", DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"}}}
	env.driver.mu.Unlock()
	low := "low"
	if _, err := env.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: env.bot.ID, OwnEffort: &low}); err != nil {
		t.Fatal(err)
	}
	env.started(t, "Do it", `{"action":"start","workflow":"small fix","task":"x"}`)
	if who := env.engine.last(t, 1).Who; who.Effort != "" {
		t.Errorf("a run the user asked for thinks with %q", who.Effort)
	}
	env.started(t, "", `{"action":"start","workflow":"small fix","task":"x"}`)
	if who := env.engine.last(t, 2).Who; who.Effort != "low" {
		t.Errorf("one of its own thinks with %q", who.Effort)
	}
}

// TestABotSeesAndAnswersItsRuns: its list and its desk show how a run stands
// and what can be answered. The answer is the user's own message, given in a
// turn they direct.
func TestABotSeesAndAnswersItsRuns(t *testing.T) {
	env := newBotFlowEnv(t)
	chat := env.bot.ChatSessionID
	f := env.started(t, "Build it", `{"action":"start","workflow":"development","about":"Export","task":"Add an export."}`)
	env.kong(t, f.ID, begunRecord(), enterRecord("plan", 1))
	list := func() (runs []botFlowShown, workflows []string) {
		t.Helper()
		out, err := env.work(chat, `{"action":"list"}`)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Runs      []botFlowShown `json:"runs"`
			Workflows []string       `json:"workflows"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}
		return got.Runs, got.Workflows
	}
	desk := func() string {
		t.Helper()
		return strings.Join(env.svc.botFlowLines(env.bot.ID), "\n")
	}
	runs, workflows := list()
	if len(runs) != 1 || runs[0].ID != f.ID || runs[0].About != "Export" || runs[0].Workflow != "Development" || runs[0].State != agentproto.FlowRunning || len(runs[0].Answers) != 0 {
		t.Fatalf("at work: %+v", runs)
	}
	if !slices.ContainsFunc(workflows, func(w string) bool { return strings.HasPrefix(w, "Small fix: ") }) {
		t.Errorf("it can start %q", workflows)
	}
	// A project's own version is no Workflow beside the one it is of.
	tpl, err := env.engine.mod.Template(flow.BuiltInSmallFix, 0)
	if err != nil {
		t.Fatal(err)
	}
	tpl.Base, tpl.Project = tpl.ID, &agentproto.IssueProject{ID: env.projectID(t), Name: "Kong"}
	if _, err := env.engine.mod.SaveTemplate(tpl, "for Kong"); err != nil {
		t.Fatal(err)
	}
	if _, now := list(); !slices.Equal(now, workflows) {
		t.Errorf("with a project's own version it can start %q", now)
	}
	mustContain(t, "the desk", desk(), `Workflow run "Export" (`+f.ID+`): at work at "Plan"`)

	// It asks, and only the user's word answers it.
	env.driver.push(botTurnStep{reply: "The plan is ready."})
	n := len(env.driver.allPrompts())
	env.kong(t, f.ID, leaveRecord("plan", agentproto.FlowExitOK), enterRecord("agree", 1), waitRecord("agree", "Is the plan good to build?"))
	env.waitPrompts(t, n+1)
	runs, _ = list()
	if runs[0].State != agentproto.FlowWaiting || runs[0].Asks != "Is the plan good to build?" || !slices.Contains(runs[0].Answers, agentproto.FlowExitOK) || !slices.Contains(runs[0].Answers, agentproto.FlowExitNo) || slices.Contains(runs[0].Answers, agentproto.FlowExitStuck) {
		t.Fatalf("while it asks: %+v", runs[0])
	}
	mustContain(t, "the desk", desk(), "waits for the user", "Is the plan good to build?")
	yes := `{"action":"answer","id":"` + f.ID + `","exit":"ok"}`
	env.inTurn(t, "", func(chatID string) {
		if _, err := env.work(chatID, yes); err == nil || !strings.Contains(err.Error(), "only the user answers a run") {
			t.Errorf("in a turn nobody directs it answers: %v", err)
		}
	})
	env.inTurn(t, "Yes, but keep the old format too", func(chatID string) {
		env.noStarts(t, chatID, `{"action":"answer","id":"`+f.ID+`","exit":"maybe"}`, "exit", "it takes ok")
		env.noStarts(t, chatID, `{"action":"answer","id":"flow-none","exit":"ok"}`, "id", "no run flow-none")
		env.noStarts(t, chatID, `{"action":"tell","id":"`+f.ID+`","text":"Hurry."}`, "id", "")
		if out, err := env.work(chatID, yes); err != nil || !strings.Contains(out, `"ok":true`) {
			t.Errorf("the answer: %s, %v", out, err)
		}
		env.noStarts(t, chatID, yes, "id", "asks nothing now")
	})
	if len(env.engine.acts) != 1 {
		t.Fatalf("the run was moved %d times: %+v", len(env.engine.acts), env.engine.acts)
	}
	act := env.engine.acts[0]
	if act.Do != agentproto.FlowDoAnswer || act.Node != "agree" || act.Exit != agentproto.FlowExitOK || act.Text != "Yes, but keep the old format too" {
		t.Errorf("answered with %+v", act)
	}
	records, err := env.engine.mod.Records(f.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if last := records[len(records)-1]; last.Kind != agentproto.FlowRecordAnswer || last.Said == nil || last.Said.Text != act.Text || last.Said.SessionID != chat {
		t.Errorf("kept as %+v with %+v", last, last.Said)
	}

	// Paused, it goes on by the same word.
	env.driver.push(botTurnStep{reply: "It stands still."})
	n = len(env.driver.allPrompts())
	env.kong(t, f.ID, agentproto.FlowRecord{Kind: agentproto.FlowRecordPause, Pause: &agentproto.FlowPause{Why: "The disk is full."}})
	env.waitPrompts(t, n+1)
	if runs, _ = list(); runs[0].State != agentproto.FlowPaused || runs[0].Why != "The disk is full." || !slices.Equal(runs[0].Answers, []string{flowResume}) {
		t.Fatalf("while it is paused: %+v", runs[0])
	}
	mustContain(t, "the desk", desk(), "paused: The disk is full.")
	env.inTurn(t, "Go on", func(chatID string) {
		if _, err := env.work(chatID, `{"action":"answer","id":"`+f.ID+`","exit":"resume"}`); err != nil {
			t.Error(err)
		}
	})
	if act := env.engine.acts[1]; act.Do != agentproto.FlowDoResume || act.Exit != "" || act.Node != "" {
		t.Errorf("resumed with %+v", act)
	}

	// Stopped it leaves the desk, stays in the list for a day, and nobody is
	// woken for what the bot did itself.
	other := env.createBot(t, "Other")
	stop := `{"action":"stop","id":"` + f.ID + `"}`
	env.inTurn(t, "", func(chatID string) { env.noStarts(t, chatID, stop, "action", "the user asked for that run") })
	if _, err := env.work(other.ChatSessionID, stop); err == nil || len(env.engine.acts) != 2 {
		t.Errorf("another bot ends it: %v", err)
	}
	env.inTurn(t, "Stop it", func(chatID string) {
		if out, err := env.work(chatID, stop); err != nil || !strings.Contains(out, `"ok":true`) {
			t.Errorf("stop: %s, %v", out, err)
		}
		if out, err := env.work(chatID, stop); err != nil || !strings.Contains(out, "over already") {
			t.Errorf("stop again: %s, %v", out, err)
		}
	})
	env.noPrompts(t, len(env.driver.allPrompts()), "after the bot ended it")
	if desk() != "" {
		t.Errorf("the desk still shows %s", desk())
	}
	if runs, _ = list(); len(runs) != 1 || runs[0].Ended != agentproto.FlowStopped {
		t.Errorf("ended: %+v", runs)
	}
	for i := range botFlowsOver + 1 {
		by := agentproto.IssueAuthor{Kind: agentproto.IssueByBot, ID: env.bot.ID}
		f, err := env.engine.Begin(context.Background(), by, nil, agentproto.FlowBegin{Change: newID("test"), Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerBot, ID: env.bot.ID, Own: true}, Template: flow.BuiltInSmallFix, Name: fmt.Sprintf("Run %d", i), Wanted: "x"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.engine.Act(context.Background(), by, nil, agentproto.FlowAct{Flow: f.ID, Change: newID("test"), Do: agentproto.FlowDoEnd}); err != nil {
			t.Fatal(err)
		}
	}
	if runs, _ = list(); len(runs) != botFlowsOver {
		t.Errorf("%d runs that are over are listed", len(runs))
	}
	env.clock.Advance(botFlowOverFor + time.Minute)
	if runs, _ = list(); len(runs) != 0 {
		t.Errorf("a day later: %+v", runs)
	}
}

// TestABotTellsWhatCameOfARun: what the user asked for is theirs to hear; what
// the bot began itself it tells as it sees fit. The nodes' words come along,
// the newest first to stay.
func TestABotTellsWhatCameOfARun(t *testing.T) {
	env := newBotFlowEnv(t)
	origin := ""
	news := func(records func(id string), f agentproto.Flow) string {
		t.Helper()
		waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
		n := len(env.driver.allPrompts())
		env.driver.push(botTurnStep{reply: "Told.", say: &agentproto.BotSay{Decision: agentproto.BotSayNothing}, during: func(chatID string) { origin = env.svc.TurnOrigin(chatID) }})
		records(f.ID)
		return env.waitPrompts(t, n+1)[n]
	}
	f := env.started(t, "Build it", `{"action":"start","workflow":"development","about":"Export","task":"Add an export."}`)
	told := news(func(id string) {
		env.kong(t, id, begunRecord(), enterRecord("plan", 1), workRecord("plan", "One file, one button.", map[string]string{"risk": "low"}), leaveRecord("plan", agentproto.FlowExitOK),
			enterRecord("agree", 1), waitRecord("agree", "Is the plan good to build?"))
	}, f)
	mustContain(t, "a question", told, "This is Kong, not the user.", `"Export"`, "which the user asked you for", `waits for the user at "You agree"`, "Is the plan good to build?",
		"exit is one of: ok", "Plan: One file, one button.\nrisk: low", "Never answer for them")
	if strings.Contains(told, "did not ask for this") {
		t.Errorf("it is told as something of its own:\n%s", told)
	}
	told = news(func(id string) { env.kong(t, id, leaveRecord("agree", agentproto.FlowExitOK), endRecord("Merged")) }, f)
	mustContain(t, "the end", told, `is over: it reached the end "Merged"`, "Tell the user what came of it", "One file, one button.")
	if origin != TurnOriginWorkDone {
		t.Errorf("news of what the user asked for starts a turn as %q", origin)
	}

	own := env.started(t, "", `{"action":"start","workflow":"small fix","task":"Tidy up."}`)
	told = news(func(id string) { env.kong(t, id, endRecord("Done")) }, own)
	mustContain(t, "of its own", told, "which you began yourself", "decide with say")
	if origin != TurnOriginNews {
		t.Errorf("news of its own work starts a turn as %q", origin)
	}

	// A script's message goes the same ways, once.
	for _, tc := range []struct {
		f    agentproto.Flow
		want string
	}{{f, "Pass it on to the user as it stands"}, {own, "Decide with say"}} {
		told = news(func(string) {
			for range 2 {
				if err := env.svc.FlowTell(context.Background(), tc.f, "Send", "42 files are done.", "tell-"+tc.f.ID); err != nil {
					t.Fatal(err)
				}
			}
		}, tc.f)
		mustContain(t, "a script's message", told, "42 files are done.", `its node "Send"`, tc.want)
	}
	n := len(env.driver.allPrompts())
	env.noPrompts(t, n, "after a message was passed on twice")

	// What nobody asked for the bot may end by itself.
	idle := env.started(t, "", `{"action":"start","workflow":"small fix","task":"Look around."}`)
	env.inTurn(t, "", func(chatID string) {
		if out, err := env.work(chatID, `{"action":"stop","id":"`+idle.ID+`"}`); err != nil || !strings.Contains(out, `"ok":true`) {
			t.Errorf("stopping its own: %s, %v", out, err)
		}
	})
	if f, err := env.engine.mod.Flow(idle.ID); err != nil || f.State != agentproto.FlowOver {
		t.Errorf("its own run is %s, %v", f.State, err)
	}

	// The bot is gone: its run goes on, and nobody is woken.
	last := env.started(t, "One more", `{"action":"start","workflow":"small fix","task":"x"}`)
	n = len(env.driver.allPrompts())
	if err := env.svc.DeleteBot(context.Background(), env.bot.ID); err != nil {
		t.Fatal(err)
	}
	env.kong(t, last.ID, endRecord("Done"))
	if err := env.svc.FlowTell(context.Background(), last, "Send", "x", "tell-last"); err != nil {
		t.Errorf("a message without a bot: %v", err)
	}
	env.noPrompts(t, n, "after the bot was deleted")
}

// TestTheChatsOfARunAreNoLooserThanTheirBot: a run keeps the mode it began
// with, and what the user takes from the bot counts for its chats at once.
func TestTheChatsOfARunAreNoLooserThanTheirBot(t *testing.T) {
	env := newBotFlowEnv(t)
	setMode := func(mode string) {
		t.Helper()
		if _, err := env.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: env.bot.ID, RuntimeMode: &mode}); err != nil {
			t.Fatal(err)
		}
	}
	setMode(agentproto.RuntimeModeWorkspaceWrite)
	start := func(mode string) agentproto.Session {
		t.Helper()
		sess, err := env.svc.StartFlowNode(context.Background(), FlowNodeStart{Run: "Export", Node: "Build", Title: "Build", ProjectID: env.projectID(t), Mode: mode, Bot: env.bot.ID})
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}
	builds, judges := start(agentproto.RuntimeModeFullAccess), start(agentproto.RuntimeModeReadOnly)
	modes := func(when, build, judge string) {
		t.Helper()
		for id, want := range map[string]string{builds.ID: build, judges.ID: judge} {
			if sess, _, ok := env.svc.store.FindSession(id); !ok || sess.RuntimeMode != want {
				t.Errorf("%s: a chat runs in %q, want %q", when, sess.RuntimeMode, want)
			}
		}
	}
	modes("begun", agentproto.RuntimeModeWorkspaceWrite, agentproto.RuntimeModeReadOnly)
	setMode(agentproto.RuntimeModeFullAccess)
	modes("the bot may do more", agentproto.RuntimeModeWorkspaceWrite, agentproto.RuntimeModeReadOnly)
	setMode(agentproto.RuntimeModeReadOnly)
	modes("the bot may do less", agentproto.RuntimeModeReadOnly, agentproto.RuntimeModeReadOnly)
}

// TestWhatARunSaysOfItself: where its work is, and that a node which asks is
// never answered with the exit that says it is stuck.
func TestWhatARunSaysOfItself(t *testing.T) {
	n := agentproto.FlowStands{Flow: agentproto.FlowSummary{ID: "flow-1", Name: "Export", State: agentproto.FlowOver, EndedHow: agentproto.FlowEnded}}
	if _, text := botFlowNews(n, "", ""); strings.Contains(text, "branch") {
		t.Errorf("without a branch:\n%s", text)
	}
	n.Branch = "kong/export"
	_, text := botFlowNews(n, " on work-mac", "")
	mustContain(t, "with one", text, "(flow-1) on work-mac, ", "on the branch kong/export.")

	var f agentproto.Flow
	f.Drawing.Nodes = []agentproto.FlowNode{{ID: "build", Kind: agentproto.FlowNodeAgent}}
	f.Visits = []agentproto.FlowVisit{{ID: "v1", Node: "build", Wait: &agentproto.FlowWait{Visit: "v1", For: agentproto.FlowWaitUser}}}
	node, answers := flowAsks(f)
	if words := flowAnswerWords(answers); node != "build" || !slices.Equal(words, []string{agentproto.FlowExitOK}) {
		t.Errorf("%q takes %q", node, words)
	}
}

// TestTheDigestOfARunStaysShort keeps the newest of a long run.
func TestTheDigestOfARunStaysShort(t *testing.T) {
	f := agentproto.Flow{}
	for _, node := range []string{"a", "b", "c", "d", "e"} {
		f.Drawing.Nodes = append(f.Drawing.Nodes, agentproto.FlowNode{ID: node, Name: "Node " + node})
		f.Visits = append(f.Visits, agentproto.FlowVisit{Node: node, Round: 1, Text: "old " + node}, agentproto.FlowVisit{Node: node, Round: 2, Text: node + strings.Repeat(" word", 400), Findings: []agentproto.FlowFinding{{Text: "cut off"}}})
	}
	f.Visits = append(f.Visits, agentproto.FlowVisit{Node: "a", Round: 3, Text: "The last word."}, agentproto.FlowVisit{Node: "b", Round: 3, Off: true, Text: "called off"})
	got := flowDigest(f)
	if n := len([]rune(got)); n > botFlowDigest+100 {
		t.Errorf("it is %d characters long", n)
	}
	if !strings.HasSuffix(got, "Node a: The last word.") || strings.Contains(got, "old") || strings.Contains(got, "Node b") || strings.Contains(got, "called off") || !strings.Contains(got, "Node e: e word") {
		t.Errorf("the digest is\n%s", got)
	}
	if flowDigest(agentproto.Flow{Visits: []agentproto.FlowVisit{{Node: "a"}}}) != "" {
		t.Error("a node that said nothing is in it")
	}
}

// TestABotHearsWhatTheUserAnswered: a run that the user's own answer ended is
// not told as one that ended without them, and what they left open is not
// called settled.
func TestABotHearsWhatTheUserAnswered(t *testing.T) {
	open := []agentproto.FlowFinding{{Key: "one", Text: "It hits the wrong item.", Where: "todo.py:61"}}
	f := agentproto.Flow{FlowSummary: agentproto.FlowSummary{ID: "flow-1", Name: "Review", State: agentproto.FlowOver, EndedHow: agentproto.FlowEnded}}
	f.Drawing.Nodes = []agentproto.FlowNode{
		{ID: "verify", Kind: agentproto.FlowNodeReview, Name: "Try to disprove"},
		{ID: "decide", Kind: agentproto.FlowNodeAsk, Name: "You decide", Exits: []agentproto.FlowExit{{ID: "enough", Name: "That is all"}}},
		{ID: "post", Kind: agentproto.FlowNodeAgent, Name: "Post comments", Reaches: true},
		{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Reviewed"},
	}
	f.Visits = []agentproto.FlowVisit{
		{ID: "v0", Node: "verify", Exit: agentproto.FlowExitNo, Text: "One holds.", Findings: open},
		{ID: "v1", Node: "decide", From: "v0", Exit: "enough", Given: open, Findings: open},
		{ID: "v2", Node: "end", From: "v1", Given: open},
	}
	_, text := botFlowNews(agentproto.FlowStands{Flow: f.FlowSummary, InWords: flowInWords(f), Digest: flowDigest(f)}, "", "")
	mustContain(t, "what the Bot reads", text, "left open by the user's own answer:\n- It hits the wrong item. todo.py:61",
		`The user's last answer, at "You decide": That is all`, `You decide: the user answered "That is all"`)
	if strings.Contains(text, "settled") || strings.Contains(text, "You decide: - ") {
		t.Errorf("it reads\n%s", text)
	}
}
