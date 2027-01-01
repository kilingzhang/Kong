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

// began has the Bot start a Workflow as its computer does: by itself with own,
// else as the user asked it to.
func (h *flowHome) began(t *testing.T, id, name, template string, own bool) {
	t.Helper()
	tpl := flow.BuiltIn()[slices.IndexFunc(flow.BuiltIn(), func(t agentproto.FlowTemplate) bool { return t.ID == template })]
	start := agentproto.FlowStart{
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerBot, ID: "b1", Title: "Assistant", Own: own}, Name: name, Wanted: name,
		Template: tpl.ID, Version: tpl.Version, Drawing: tpl.Drawing.Clone(), Project: &agentproto.IssueProject{ID: "proj-1"}, Folder: "/work/proj-1", Worktree: true,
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

// TestABotHandsWorkToAWorkflow: a Bot is told in words to start a Workflow, so
// its chat has no command for it. The runs it starts show over its message box,
// are answered there, and lead to the canvas and back (docs/specs/workflows.md
// 7).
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
	box := pane.ComposerPlace()
	tt.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/3})
	settleTasks(tt)
	tt.Type("/workflow")
	settleTasks(tt)
	if tt.HasText(tx.AgentSlashWorkflowDesc()) {
		t.Fatalf("a Bot's chat offers /workflow: %v", tt.Texts())
	}
	const id = "run-asked"
	flows.began(t, id, "Sort the invoices", flow.BuiltInDevelopment, false)
	waitTasks(t, tt, "the line of the run", func() bool { return flowButtonShows(tt, line) })

	// The Bot begins one by itself: it has a line of its own. The one that
	// asks comes first and has its answers in sight.
	flows.began(t, "run-own", "Weekly report", flow.BuiltInReport, true)
	waitTasks(t, tt, "the line of the Bot's own run", func() bool { return flowButtonShows(tt, tx.FlowTitle()+" Weekly report") })
	flows.finish(t, id, "Two items.")
	waitTasks(t, tt, "the question", func() bool { return flowButtonShows(tt, tx.FlowYesPlan()) })
	shotTasks(tt, "root-bot-lines")
	first, _ := tt.AccessByRole(ui.RoleButton, line)
	second, _ := tt.AccessByRole(ui.RoleButton, tx.FlowTitle()+" Weekly report")
	if first.Bounds.Y >= second.Bounds.Y {
		t.Fatalf("the run that asks is under the other: %v, %v", first.Bounds, second.Bounds)
	}
	clickNamed(t, tt, ui.RoleButton, tx.FlowYesPlan())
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
		tt.ClickAt(ui.Point{X: n.Bounds.X + n.Bounds.W/2, Y: n.Bounds.Y + n.Bounds.H/2})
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
	flows.began(t, "run-own", "Morning brief", flow.BuiltInReport, true)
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
