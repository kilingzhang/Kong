//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// began has the Bot start a Workflow by itself, as its computer does.
func (h *flowHome) began(t *testing.T, id, name string) {
	t.Helper()
	report := flow.BuiltIn()[slices.IndexFunc(flow.BuiltIn(), func(t agentproto.FlowTemplate) bool { return t.ID == flow.BuiltInReport })]
	start := agentproto.FlowStart{
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerBot, ID: "b1", Title: "Assistant", Own: true}, Name: name, Wanted: name,
		Template: report.ID, Version: report.Version, Drawing: report.Drawing.Clone(), Project: &agentproto.IssueProject{ID: "proj-1"}, Folder: "/work/proj-1", Worktree: true,
	}
	enter := agentproto.FlowEnter{Visit: "v1", Node: start.Drawing.Graph().Start(), Round: 1}
	h.mu.Lock()
	err := h.write(id, agentproto.IssueAuthor{Kind: agentproto.IssueByKong}, agentproto.FlowRecord{Kind: agentproto.FlowRecordStart, Start: &start}, agentproto.FlowRecord{Kind: agentproto.FlowRecordEnter, Enter: &enter})
	if err == nil {
		err = h.settle(id)
	}
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	h.tell(h.state(id).FlowSummary)
}

// TestABotHandsWorkToAWorkflow starts a Workflow from the message box of a
// Bot's chat, sees it beside one the Bot began by itself, answers it there,
// and goes to its canvas and back (docs/specs/workflows.md 7).
func TestABotHandsWorkToAWorkflow(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	flows := serveFlows(gw)
	seedPhoneBots(a, gw, testAssistant())
	flows.tell = func(s agentproto.FlowSummary) {
		raw, _ := json.Marshal(s)
		if !a.chatCtrl().HandleAgentServerEvent("agent_flow_changed", raw) {
			t.Error("the app did not take the change of the run")
		}
	}
	openDesktopBotChat(a, gw, tt, "")
	settleTasks(tt)
	layout := a.wsCtrl().EnsureLayout
	line := tx.FlowTitle() + " Sort the invoices"

	pane := a.chatCtrl().State.Panes[layout().ActiveWindow().FocusedBlockID]
	box := pane.ComposerCardBounds
	tt.ClickAt(box.X+box.W/2, box.Y+box.H/3)
	settleTasks(tt)
	tt.Type("/workflow")
	settleTasks(tt)
	if !tt.HasText(tx.AgentSlashWorkflowDesc()) {
		t.Fatalf("the commands of a Bot's chat lack /workflow: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	waitTasks(t, tt, "the sheet", func() bool { return flowButtonShows(tt, tx.FlowStart()) && tt.HasText(tx.FlowHandOver()) })
	if texts := tt.Texts(); !slices.Contains(texts, tx.FlowBeginBotFolder()) || slices.Contains(texts, tx.FlowBeginComputer()) || slices.Contains(texts, tx.FlowBeginFolder()) {
		t.Fatalf("the sheet of a Bot shows %v", texts)
	}
	tt.Type("Sort the invoices")
	settleTasks(tt)
	shotTasks(tt, "root-bot-hand-over")
	clickNamed(t, tt, ui.RoleButton, tx.FlowStart())
	call := flows.wait(t, "flow.begin")
	for _, want := range []string{
		`"owner":{"kind":"bot","id":"b1","title":"Assistant"}`, `"from":"chat-b1"`, `"name":"Sort the invoices"`,
		`"wanted":"Sort the invoices"`, `"folder":"project"`, `"who":{"agent":"codex"`,
	} {
		if !strings.Contains(call, want) {
			t.Fatalf("the start lacks %s: %s", want, call)
		}
	}
	waitTasks(t, tt, "the line of the run", func() bool { return flowButtonShows(tt, line) })
	id := ""
	for run := range flows.runs {
		id = run
	}

	// The Bot begins one by itself: it has a line of its own. The one that
	// asks comes first and has its answers in sight.
	flows.began(t, "run-own", "Weekly report")
	waitTasks(t, tt, "the line of the Bot's own run", func() bool { return flowButtonShows(tt, tx.FlowTitle()+" Weekly report") })
	flows.finish(t, id, "Two items.")
	waitTasks(t, tt, "the question", func() bool { return flowButtonShows(tt, tx.FlowExitAgree()) })
	shotTasks(tt, "root-bot-lines")
	first, _ := tt.AccessByRole(ui.RoleButton, line)
	second, _ := tt.AccessByRole(ui.RoleButton, tx.FlowTitle()+" Weekly report")
	if first.Bounds.Y >= second.Bounds.Y {
		t.Fatalf("the run that asks is under the other: %v, %v", first.Bounds, second.Bounds)
	}
	clickNamed(t, tt, ui.RoleButton, tx.FlowExitAgree())
	if act := flows.wait(t, "flow.act"); !strings.Contains(act, `"do":"answer"`) || !strings.Contains(act, `"flow":"`+id+`"`) {
		t.Fatalf("the answer sent %s", act)
	}

	// On its canvas the run names the Bot, which leads back to the chat.
	clickNamed(t, tt, ui.RoleButton, line)
	waitTasks(t, tt, "the opened line", func() bool { return flowButtonShows(tt, tx.FlowPhoneCanvas()) })
	clickNamed(t, tt, ui.RoleButton, tx.FlowPhoneCanvas())
	waitTasks(t, tt, "the canvas", func() bool { return layout().InWorkflows() && tt.HasText(tx.FlowCanvas()) })
	shotTasks(tt, "root-bot-run")
	if n := rightmostAccess(tt, "Assistant"); n.Role != ui.RoleButton || n.Disabled {
		t.Fatalf("the run does not lead to its Bot: %+v", n)
	} else {
		tt.ClickAt(n.Bounds.X+n.Bounds.W/2, n.Bounds.Y+n.Bounds.H/2)
	}
	waitTasks(t, tt, "the Bot's chat", func() bool { return !layout().InWorkflows() && flowButtonShows(tt, line) })
	settleTasks(tt)
	if blk, ok := a.shownBotBlock(); !ok || !strings.HasSuffix(blk.SessionID, "chat-b1") {
		t.Fatalf("the way back leads to %+v", blk)
	}
}

// TestARoutineOfABotStartsAWorkflow gives a routine to a Workflow on its page,
// and goes from its run history to the run.
func TestARoutineOfABotStartsAWorkflow(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	flows := serveFlows(gw)
	bot := testAssistant()
	bot.Routines = testRoutines()
	seedPhoneBots(a, gw, bot)
	flows.tell = func(s agentproto.FlowSummary) {
		raw, _ := json.Marshal(s)
		a.chatCtrl().HandleAgentServerEvent("agent_flow_changed", raw)
	}
	var mu sync.Mutex
	r, saved := bot.Routines[0], ""
	var runs []agentproto.BotRoutineRun
	gw.Handle("agent.bots.routines.get", func(context.Context, string, json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return agentproto.BotRoutineDetail{BotRoutineView: r, Runs: slices.Clone(runs)}, nil
	})
	gw.Handle("agent.bots.routines.save", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		var in agentproto.BotRoutineSaveInput
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		r.Flow, saved = in.Flow, string(raw)
		return r, nil
	})
	openDesktopBotChat(a, gw, tt, "")
	a.botsUI().SetProfileOpen(true)
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, r.Name)
	waitTasks(t, tt, "the page of the routine", func() bool { return flowButtonShows(tt, tx.BotsRoutineEdit()) })
	clickNamed(t, tt, ui.RoleButton, tx.BotsRoutineEdit())
	waitTasks(t, tt, "the field", func() bool { return tt.HasText(tx.BotsRoutineFlowNone()) })
	clickNamed(t, tt, ui.RolePopUpButton, tx.FlowTitle()+": "+tx.BotsRoutineFlowNone())
	if err := tt.ChooseMenuItem(tx.FlowWordReport()); err != nil {
		t.Fatalf("%v; the menu has %q", err, tt.Menu())
	}
	settleTasks(tt)
	shotTasks(tt, "root-routine-edit")
	clickNamed(t, tt, ui.RoleButton, tx.BotsSave())
	waitTasks(t, tt, "the page with its Workflow", func() bool { return flowButtonShows(tt, tx.FlowWordReport()) })
	mu.Lock()
	if want := `"flow":{"template":"` + flow.BuiltInReport + `"`; !strings.Contains(saved, want) {
		t.Errorf("the save lacks %s: %s", want, saved)
	}
	runs = []agentproto.BotRoutineRun{{ID: "run_1", Cause: agentproto.BotTriggerSchedule, Status: agentproto.BotRunRunning, StartedAtMs: time.Now().Add(-2 * time.Minute).UnixMilli(), FlowID: "run-own"}}
	mu.Unlock()
	flows.began(t, "run-own", "Morning brief")
	bot.Routines[0] = r
	a.bots().ApplyList(localServerID, agentproto.BotListResult{Bots: []agentproto.BotView{bot}})
	a.botsUI().SetProfileOpen(false)
	settleTasks(tt)
	a.botsUI().SetProfileOpen(true)
	settleTasks(tt)
	if !flowButtonShows(tt, tx.BotsRoutineEdit()) {
		clickNamed(t, tt, ui.RoleButton, r.Name)
	}
	at := ""
	waitTasks(t, tt, "the run in the history", func() bool {
		for _, n := range tt.AccessAll() {
			if n.Role == ui.RoleButton && strings.HasPrefix(n.Name, tx.FlowRunRunning()+" · ") {
				at = n.Name
			}
		}
		return at != ""
	})
	shotTasks(tt, "root-routine-page")
	clickNamed(t, tt, ui.RoleButton, at)
	waitTasks(t, tt, "the canvas", func() bool {
		return a.wsCtrl().EnsureLayout().InWorkflows() && a.workflowsUI().Place() == "run\nrun-own"
	})
}
