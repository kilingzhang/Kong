//go:build !ios && !android

package kongd

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
)

// releaseWorkflow is a Workflow of the user's own: a script with grants says
// which branch the run is on, an agent writes a file, and the user accepts it.
func releaseWorkflow() agentproto.FlowTemplate {
	return agentproto.FlowTemplate{Name: "My release", About: "For the small ones", Drawing: agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "branch", Kind: agentproto.FlowNodeScript, Name: "Branch", Script: &agentproto.FlowScript{
				Words: "Tell which branch it is on.",
				Code: `const out = await kong.run("git rev-parse --abbrev-ref HEAD");
					await kong.tell("It works on " + out.output.trim() + ".");
					return { text: out.output.trim() };`,
				Grants: agentproto.FlowGrants{Commands: []string{"git rev-parse *"}, Tell: true},
			}},
			{ID: "build", Kind: agentproto.FlowNodeAgent, Name: "Build", Work: "Write one.txt.", Who: &agentproto.FlowWorker{FlowAgent: agentproto.FlowAgent{Agent: agentproto.EngineCodex}}},
			{ID: "accept", Kind: agentproto.FlowNodeAsk, Name: "You accept", Work: "Is it right?"},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{
			{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: "branch"},
			{ID: "w2", From: "branch", Exit: agentproto.FlowExitOK, To: "build"},
			{ID: "w3", From: "build", Exit: agentproto.FlowExitOK, To: "accept"},
			{ID: "w4", From: "accept", Exit: agentproto.FlowExitOK, To: "end"},
			{ID: "w5", From: "accept", Exit: agentproto.FlowExitNo, To: "build"},
		},
	}}
}

// releasePair are two computers whose agents build as elsewhere, with the
// user's own Workflow on the one that has the chats.
func releasePair(t *testing.T, ctx context.Context) (*chatHomePair, *flowHands, string) {
	t.Helper()
	hands := newFlowHands(buildAndReview)
	p := newChatHomePair(t, ctx, hands.on)
	var saved agentproto.FlowTemplateOutput
	callInto(t, ctx, p.chat.rpc, "agent.flow.template.save", agentproto.FlowTemplateSaveInput{Template: releaseWorkflow()}, &saved)
	return p, hands, saved.Template.ID
}

// refusedCall is a call of a chat that has to be refused with why.
func (hs *homeServer) refusedCall(t *testing.T, ctx context.Context, sessionID, tool, why string, args map[string]any) {
	t.Helper()
	if out, err := hs.call(t, ctx, sessionID, tool, args); err == nil || !strings.Contains(err.Error(), why) {
		t.Fatalf("%s %v = %v, %v; want it refused with %q", tool, args, out, err, why)
	}
}

// TestAChatFollowsItsRunOnTheProjectsComputer: a chat whose project is on
// another computer starts a Workflow of its own computer. The run lives with
// the project and works for the chat: from its folder, with its agent, and it
// is told all that a run here would tell it (docs/specs/workflows.md 8.1).
func TestAChatFollowsItsRunOnTheProjectsComputer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 110*time.Second)
	defer cancel()
	p, hands, template := releasePair(t, ctx)
	chat := p.create(t, ctx, map[string]any{"runtime_mode": agentproto.RuntimeModeWorkspaceWrite})
	p.send(t, ctx, chat.ID, "Run my release for the export.")

	// Its scripts would do things on a computer that has not seen them: the
	// user hears of that before the first run there.
	start := map[string]any{"action": "start", "workflow": "My release", "wanted": "The export is there.", "said": "Run my release for the export."}
	p.chat.refusedCall(t, ctx, chat.ID, ctrlmcp.ToolFlow, "git rev-parse *", start)
	p.chat.refusedCall(t, ctx, chat.ID, ctrlmcp.ToolFlow, "grants_ok once they agree", start)
	if runs := p.project.agent.Flows().Flows(); len(runs) != 0 {
		t.Fatalf("it began all the same: %+v", runs)
	}
	start["grants_ok"] = true
	delete(start, "said")
	p.chat.refusedCall(t, ctx, chat.ID, ctrlmcp.ToolFlow, "said", start)
	start["said"] = "Run my release for the export."
	out, err := p.chat.call(t, ctx, chat.ID, ctrlmcp.ToolFlow, start)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := out["run"].(string)
	if here := p.chat.agent.Flows().Flows(); id == "" || len(here) != 0 || out["computer"] == "" {
		t.Fatalf("started %v, with %d runs beside the chat", out, len(here))
	}
	f := p.run(t, hands, id, "the run to ask", func(f agentproto.Flow) bool { return f.State == agentproto.FlowWaiting })
	if want := (agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, Device: p.chat.hostID, ID: chat.ID, Title: chat.Title}); f.Owner != want {
		t.Errorf("it belongs to %+v", f.Owner)
	}
	if f.Template != template || f.TemplateHome != p.chat.hostID || f.Version != 1 || f.Name != "My release" || f.Mode != agentproto.RuntimeModeWorkspaceWrite {
		t.Errorf("it began as %q version %d of %q, %q in mode %q", f.Template, f.Version, f.TemplateHome, f.Name, f.Mode)
	}
	if records, err := p.project.agent.Flows().Records(id, 0); err != nil || records[0].Said == nil || records[0].Said.Text != "Run my release for the export." || records[0].Said.SessionID != chat.ID {
		t.Errorf("the user's words with its start: %+v, %v", records, err)
	}
	// The node that names no computer is done where the chat's agent is.
	i := slices.IndexFunc(f.Visits, func(v agentproto.FlowVisit) bool { return v.Node == "build" })
	if built := f.Visits[i].Session; built == nil || built.Device != p.chat.hostID {
		t.Errorf("the node is done by %+v", built)
	}

	// The chat hears of it as of a run beside it, and knows where it is.
	at := " on " + p.chat.agent.FlowLink().Name(p.project.hostID)
	eventually(t, "the script's message", func() bool { return p.chat.wasTold("It works on " + f.Branch + ".") })
	eventually(t, "the question", func() bool {
		return p.chat.wasTold(`The Workflow run "My release" (run ` + id + `)` + at + `, started from this chat, waits for the user at "You accept"`)
	})
	eventually(t, "the chat to settle", func() bool { return p.chat.idle(chat.ID) })

	// Without a name it means its own run, wherever that is.
	read, err := p.chat.call(t, ctx, chat.ID, ctrlmcp.ToolFlow, map[string]any{"action": "read"})
	if err != nil || read["run"] != id || read["asks"] != "Is it right?" {
		t.Fatalf("it reads %v, %v", read, err)
	}
	p.chat.refusedCall(t, ctx, chat.ID, ctrlmcp.ToolFlow, "did not write that", map[string]any{"action": "answer", "node": "You accept", "exit": "ok", "said": "Fine."})

	// What was said last is kept while the run's computer is off.
	p.project.stop()
	eventually(t, "the project's computer to be off", func() bool { return !p.chat.sees(p.project) })
	p.chat.refusedCall(t, ctx, chat.ID, ctrlmcp.ToolFlow, "offline", map[string]any{"action": "read"})
	p.project = startHomeServer(t, ctx, p.project.dir, p.project.mounts, p.project.before...)
	p.linkUp(t, ctx)
	p.restart(t, ctx, &p.chat)

	p.send(t, ctx, chat.ID, "Yes, that is right.")
	if out, err = p.chat.call(t, ctx, chat.ID, ctrlmcp.ToolFlow, map[string]any{"action": "answer", "node": "You accept", "exit": "ok", "said": "Yes, that is right."}); err != nil || out["run"] != id {
		t.Fatalf("the answer: %v, %v", out, err)
	}
	f = p.run(t, hands, id, "the run to end", isOver)
	if f.EndName != "Done" {
		t.Fatalf("it ended %s at %q", f.EndedHow, f.EndName)
	}
	eventually(t, "the chat to hear that it is over", func() bool { return p.chat.wasTold(`is over: it reached the end "Done"`) })
	if p.chat.wasTold("waits for the user") {
		t.Error("the question was asked again after both computers restarted")
	}

	// find looks on every computer.
	found, err := p.chat.call(t, ctx, chat.ID, ctrlmcp.ToolFlow, map[string]any{"action": "find", "over": true})
	if err != nil {
		t.Fatal(err)
	}
	if runs, _ := found["runs"].([]any); len(runs) != 1 || runs[0].(map[string]any)["run"] != id || " on "+runs[0].(map[string]any)["computer"].(string) != at {
		t.Fatalf("found %v", found["runs"])
	}

	// A removed run is forgotten there too.
	eventually(t, "the chat to settle", func() bool { return p.chat.idle(chat.ID) })
	callInto(t, ctx, p.project.rpc, "agent.flow.remove", map[string]any{"id": id}, nil)
	eventually(t, "the chat to have no run", func() bool {
		_, err := p.chat.call(t, ctx, chat.ID, ctrlmcp.ToolFlow, map[string]any{"action": "read"})
		return err != nil && !strings.Contains(err.Error(), id)
	})
	hands.mu.Lock()
	defer hands.mu.Unlock()
	if len(hands.failed) > 0 {
		t.Fatalf("the agents ran into:\n%s", strings.Join(hands.failed, "\n"))
	}
}

// TestABotFollowsItsRunOnTheProjectsComputer: a bot has a Workflow run for a
// project on another computer. The run is the bot's, and the bot tells the
// user what it asks and passes the answer on (docs/specs/workflows.md 7).
func TestABotFollowsItsRunOnTheProjectsComputer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 110*time.Second)
	defer cancel()
	p, hands, _ := releasePair(t, ctx)
	name, engine, mode := "Scout", agentproto.NewUserSelectionProfile(agentproto.EngineFake, "", "", ""), agentproto.RuntimeModeWorkspaceWrite
	bot, err := p.chat.agent.UpsertBot(ctx, agentproto.BotUpsertInput{Name: &name, Profile: &engine, RuntimeMode: &mode, CheckIn: &agentproto.BotCheckIn{Off: true}})
	if err != nil {
		t.Fatal(err)
	}
	talk := bot.ChatSessionID
	eventually(t, "the bot to be ready", func() bool { return p.chat.idle(talk) })
	// In every turn the bot does one thing with its tools, and the test ends it.
	inTurn := func(text string, args map[string]any) (map[string]any, error) {
		t.Helper()
		eventually(t, "the bot to be free", func() bool { return p.chat.idle(talk) })
		p.chat.engine.setHold(true)
		callInto(t, ctx, p.chat.rpc, "agent.turn.start", map[string]any{"session_id": talk, "prompt": text, "skip_translation": true}, nil)
		eventually(t, "the bot's turn", func() bool { return p.chat.agent.HasActiveTurn(talk) && strings.Contains(p.chat.said(), text) })
		defer func() {
			p.chat.engine.setHold(false)
			p.chat.engine.endHeldTurn("completed")
			eventually(t, "the bot's turn to end", func() bool { return p.chat.idle(talk) })
		}()
		return p.chat.call(t, ctx, talk, ctrlmcp.ToolBotWork, args)
	}
	start := map[string]any{"action": "start", "workflow": "My release", "about": "Export", "task": "The export is there.", "project": p.projectID}
	if _, err := inTurn("Release the export, please.", start); err == nil || !strings.Contains(err.Error(), "git rev-parse *") {
		t.Fatalf("what its scripts may use was not told: %v", err)
	}
	start["grants_ok"] = true
	out, err := inTurn("Yes, it may do that.", start)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := out["id"].(string)
	f := p.run(t, hands, id, "the run to ask", func(f agentproto.Flow) bool { return f.State == agentproto.FlowWaiting })
	if want := (agentproto.FlowOwner{Kind: agentproto.FlowOwnerBot, Device: p.chat.hostID, ID: bot.ID, Title: "Scout"}); f.Owner != want {
		t.Errorf("it belongs to %+v", f.Owner)
	}
	// The bot's chat works on nothing there, so an agent of that computer does
	// the nodes, as the bot's work.
	i := slices.IndexFunc(f.Visits, func(v agentproto.FlowVisit) bool { return v.Node == "build" })
	built := f.Visits[i].Session
	if built == nil || built.Device != "" {
		t.Fatalf("the node is done by %+v", built)
	}
	if sess, _, ok := p.project.agent.FindSession(built.SessionID); !ok || sess.BotID != bot.ID || sess.BotHost != p.chat.hostID || sess.RuntimeMode != mode {
		t.Errorf("its chat: %+v", sess)
	}

	eventually(t, "the bot to hear the question", func() bool { return p.chat.wasTold("Is it right?") })
	list, err := inTurn("How does it stand?", map[string]any{"action": "list"})
	if err != nil {
		t.Fatal(err)
	}
	runs, _ := list["runs"].([]any)
	if len(runs) != 1 {
		t.Fatalf("the bot's list: %v", list)
	}
	if one := runs[0].(map[string]any); one["id"] != id || one["state"] != agentproto.FlowWaiting || one["computer"] != p.chat.agent.FlowLink().Name(p.project.hostID) {
		t.Errorf("the bot's list has %v", one)
	}
	if out, err = inTurn("It is not right yet", map[string]any{"action": "answer", "id": id, "exit": "no"}); err != nil || out["ok"] != true {
		t.Fatalf("the answer: %v, %v", out, err)
	}
	f = p.run(t, hands, id, "the second round to ask", func(f agentproto.Flow) bool { return f.Round == 2 && f.State == agentproto.FlowWaiting })
	if told := hands.turns(built.SessionID); len(told) != 2 || !strings.Contains(told[1], "It is not right yet") {
		t.Errorf("the second round is told %q", told)
	}
	// It is woken for that question too. A message that comes while it is being
	// woken goes into that turn, and the test waits for one of its own.
	eventually(t, "the bot to hear the second question", func() bool { return p.chat.timesTold("Is it right?") == 2 })
	if _, err = inTurn("Leave it, stop that", map[string]any{"action": "stop", "id": id}); err != nil {
		t.Fatal(err)
	}
	if f = p.run(t, hands, id, "the run to end", isOver); f.EndedHow != agentproto.FlowStopped {
		t.Fatalf("it ended %s", f.EndedHow)
	}
	eventually(t, "the bot's list to show its end", func() bool {
		list, err := p.chat.call(t, ctx, talk, ctrlmcp.ToolBotWork, map[string]any{"action": "list"})
		if err != nil {
			t.Fatal(err)
		}
		runs, _ := list["runs"].([]any)
		return len(runs) == 1 && runs[0].(map[string]any)["state"] == agentproto.FlowOver
	})
	if p.chat.wasTold(`(run ` + id + `) is over`) {
		t.Error("the bot was woken for the end that the user asked it for")
	}
}

// TestAWorkflowOfAnotherComputerComesAlongWhole: a chat beside its own project
// starts a Workflow that lies on another computer, with another one inside it
// (docs/specs/workflows.md 4.2).
func TestAWorkflowOfAnotherComputerComesAlongWhole(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	save := func(tpl agentproto.FlowTemplate) agentproto.FlowTemplate {
		t.Helper()
		var saved agentproto.FlowTemplateOutput
		callInto(t, ctx, p.chat.rpc, "agent.flow.template.save", agentproto.FlowTemplateSaveInput{Template: tpl}, &saved)
		return saved.Template
	}
	line := func(name string, middle agentproto.FlowNode) agentproto.FlowTemplate {
		return agentproto.FlowTemplate{Name: name, Drawing: agentproto.FlowDrawing{
			Nodes: []agentproto.FlowNode{{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"}, middle, {ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"}},
			Wires: []agentproto.FlowWire{{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: middle.ID}, {ID: "w2", From: middle.ID, Exit: agentproto.FlowExitOK, To: "end"}},
		}}
	}
	inner := save(line("Look at main", agentproto.FlowNode{ID: "look", Kind: agentproto.FlowNodeCheck, Name: "Look", Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactCommand, Command: "test -f main.txt"}}}))
	outer := save(line("The long way", agentproto.FlowNode{ID: "sub", Kind: agentproto.FlowNodeFlow, Name: "Inside", Template: inner.ID}))

	chat := p.local(t, "Beside the project", agentproto.RuntimeModeWorkspaceWrite)
	callInto(t, ctx, p.project.rpc, "agent.turn.start", map[string]any{"session_id": chat.ID, "prompt": "Go the long way.", "skip_translation": true}, nil)
	eventually(t, "the chat to settle", func() bool { return p.project.idle(chat.ID) })
	found, err := p.project.call(t, ctx, chat.ID, ctrlmcp.ToolFlow, map[string]any{"action": "find", "query": "long way"})
	if err != nil {
		t.Fatal(err)
	}
	if all, _ := found["workflows"].([]any); len(all) != 1 || all[0].(map[string]any)["workflow"] != outer.ID || all[0].(map[string]any)["computer"] != p.project.agent.FlowLink().Name(p.chat.hostID) {
		t.Fatalf("found %v", found["workflows"])
	}
	read, err := p.project.call(t, ctx, chat.ID, ctrlmcp.ToolFlow, map[string]any{"action": "read", "workflow": outer.ID, "computer": p.chat.hostID})
	if err != nil || read["workflow"] != outer.ID || read["name"] != "The long way" {
		t.Fatalf("read there: %v, %v", read, err)
	}
	p.project.refusedCall(t, ctx, chat.ID, ctrlmcp.ToolFlow, "there is no such Workflow", map[string]any{"action": "start", "workflow": "The short way", "said": "Go the long way."})

	// It asks for no grants, for its scripts may use nothing.
	out, err := p.project.call(t, ctx, chat.ID, ctrlmcp.ToolFlow, map[string]any{"action": "start", "workflow": "The long way", "said": "Go the long way."})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := out["run"].(string)
	f := p.run(t, newFlowHands(nil), id, "the run to end", isOver)
	if f.EndName != "Done" || f.TemplateHome != p.chat.hostID || f.Template != outer.ID || f.Owner.Device != "" || f.Owner.ID != chat.ID {
		t.Fatalf("it ended %s at %q as %q of %q for %+v", f.EndedHow, f.EndName, f.Template, f.TemplateHome, f.Owner)
	}
	i := slices.IndexFunc(f.Visits, func(v agentproto.FlowVisit) bool { return v.Node == "sub" })
	if len(f.Visits[i].Flows) != 1 {
		t.Fatalf("the Workflow inside: %+v", f.Visits[i])
	}
	in, err := p.project.agent.Flows().Flow(f.Visits[i].Flows[0])
	if err != nil || in.EndName != "Done" || in.Template != inner.ID || in.TemplateHome != p.chat.hostID {
		t.Fatalf("the run inside: %+v, %v", in.FlowSummary, err)
	}

	// Without that computer it is not found, and the answer says who was asked.
	p.chat.stop()
	eventually(t, "the other computer to be off", func() bool { return !p.project.sees(p.chat) })
	p.project.refusedCall(t, ctx, chat.ID, ctrlmcp.ToolFlow, "did not answer", map[string]any{"action": "start", "workflow": "The long way", "said": "Go the long way."})
}
