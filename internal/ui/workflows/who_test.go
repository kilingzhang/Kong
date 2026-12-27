package workflows

import (
	"fmt"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// who writes who does a node, as the Workflow keeps it.
func who(n agentproto.FlowNode) string {
	if n.Who == nil {
		return "run"
	}
	agent := func(a agentproto.FlowAgent) string { return strings.Trim(a.Agent+"/"+a.Model+"/"+a.Effort, "/") }
	out := agent(n.Who.FlowAgent)
	if n.Who.Same != "" {
		out += "=" + n.Who.Same
	}
	for _, m := range n.Who.Hive {
		out += "+" + agent(m)
	}
	return out
}

// Who does a node is picked in its panel: the agent of the run, one of its
// own with its model, the chat of a node before it, and with more agents a
// hive.
func TestWhoDoesANodeIsPickedInItsPanel(t *testing.T) {
	a := newFakeApp()
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 900)
	build := func() string {
		t.Helper()
		s.settle()
		return who(s.ctl.board.node("build").FlowNode)
	}
	kept := func(want string) {
		t.Helper()
		if got := build(); got != want {
			t.Fatalf("the node is done by %q, not %q", got, want)
		}
		if got := s.kept(); got != changedWho {
			t.Fatalf("it was kept as %q", got)
		}
	}
	s.pressNode("build")
	s.has(tx.FlowPanelWho(), tx.FlowWhoRunAgent(), tx.FlowWhoHiveAdd())
	if got := strings.Join(a.loaded, " "); got != devRemote {
		t.Fatalf("the agents of %q were asked for", got)
	}

	// The menu has the agent of the run, the agents of the computer, and the
	// chats of the nodes before this one: Merge comes after it.
	var items []string
	for _, it := range a.menus["flow-who-build"]() {
		word := it.Label
		if it.Checked {
			word += "*"
		}
		items = append(items, word)
	}
	if got, want := strings.Join(items, " | "), strings.Join([]string{tx.FlowWhoRunAgent() + "*", "Codex", "Claude", "Grok", tx.FlowWhoSame(tx.FlowWordPlan())}, " | "); got != want {
		t.Fatalf("the menu offers %q, not %q", got, want)
	}
	a.pick(t, "flow-who-build", tx.FlowWhoSame(tx.FlowWordPlan()))
	kept("=plan")
	s.has(tx.FlowWhoSame(tx.FlowWordPlan()))
	a.pick(t, "flow-who-build", "Grok")
	kept("grok")

	// Its model is picked beside it: the picker's agent counts once it is
	// closed.
	s.press("flow-who:build")
	kept("codex")

	// More agents make it a hive, that the first one leads.
	a.pick(t, "flow-hive-build", tx.FlowWhoHiveSame())
	kept("codex+")
	s.has(tx.FlowWhoHiveAlso(), tx.FlowWhoHiveHint(), tx.FlowWhoHiveMore())
	a.pick(t, "flow-hive-build", "Grok")
	kept("codex++grok")
	s.has(tx.FlowWhoLeads("Codex", 3))
	s.shot("who-hive")
	a.pick(t, "flow-hive-build", "Claude")
	a.pick(t, "flow-hive-build", "Claude")
	s.settle()
	a.takeCalls()
	s.shot("who-hive-of-five")
	s.press("flow-hive-1:build")
	kept("codex++codex+claude+claude")
	for range 2 {
		s.pressLast(tx.FlowFieldRemove() + ": Claude")
		s.settle()
	}
	a.takeCalls()
	s.press(tx.FlowFieldRemove() + ": " + tx.FlowWhoHiveAlso())
	kept("codex+codex")
	s.press(tx.FlowFieldRemove() + ": Codex")
	kept("codex")
	a.pick(t, "flow-who-build", tx.FlowWhoRunAgent())
	kept("run")

	// The agent of the run can lead one too.
	a.pick(t, "flow-hive-build", "Grok")
	kept("+grok")
	s.press(tx.FlowFieldRemove() + ": Grok")
	kept("run")

	// While the picker is open nothing is kept; going to another node with it
	// open keeps what it held.
	a.pick(t, "flow-who-build", "Grok")
	kept("grok")
	a.picking = true
	s.press("flow-who:build")
	if got := build(); got != "grok" {
		t.Fatalf("with the picker open the node is done by %q", got)
	}
	s.pressNode("review")
	kept("codex")
	a.picking = false

	// A judge is another chat than the one it judges, and no hive.
	for _, it := range a.menus["flow-who-review"]() {
		if strings.Contains(it.Label, tx.FlowWordBuild()) {
			t.Errorf("the judge can be %q", it.Label)
		}
	}
	s.has(tx.FlowPanelWho())
	s.hasNot(tx.FlowWhoHiveAdd())
	s.pressNode("check")
	s.hasNot(tx.FlowPanelWho())
}

// hived starts a run whose Build is done by a hive.
func (a *fakeApp) hived(id string, sc *script) {
	home := a.homes[devRemote]
	t, _ := home.template(flow.BuiltInDevelopment)
	d := t.Drawing.Clone()
	for i := range d.Nodes {
		if d.Nodes[i].ID == "build" {
			d.Nodes[i].Who = &agentproto.FlowWorker{Hive: []agentproto.FlowAgent{{}, {Agent: agentproto.EngineGrok, Model: "grok-5"}}}
		}
	}
	home.start(id, agentproto.FlowStart{
		Name: wanted, Wanted: wanted, Template: t.ID, Version: t.Version, Drawing: d, Project: kongProject, Folder: "/work/kong-wf", Worktree: true,
		Branch: "kong/wf-1", Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex},
	}, sc)
}

// A node of a run that a hive does names the hive's agents, leads to the
// hive, and says when the hive waits for the user.
func TestANodeOfARunShowsItsHive(t *testing.T) {
	a := newFakeApp()
	a.hived("run-1", play("build"))
	s := showPage(t, a, 1280, 800)
	s.shot("run-hive")
	s.pressNode("build")
	s.has(tx.FlowWhoLeads("Codex", 3), tx.FlowPanelWho(), "Grok · grok-5", tx.FlowOpenHive())
	s.hasNot(tx.FlowOpenSession())
	s.shot("run-hive-panel")
	s.press(tx.FlowOpenHive())
	if got := fmt.Sprint(a.opened); got != "["+devRemote+" s-build]" {
		t.Fatalf("opened %s", got)
	}

	home := a.homes[devRemote]
	visit := func() string {
		for _, v := range home.view("run-1").Visits {
			if v.Node == "build" {
				return v.ID
			}
		}
		return ""
	}()
	wait := func(what, text string, untilMs int64) {
		home.must("run-1", byKong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordWait, Wait: &agentproto.FlowWait{Visit: visit, For: what, Text: text, UntilMs: untilMs}}}, nil)
		a.moved("run-1")
		s.settle()
	}
	b := s.ctl.board
	words := func() string {
		s.settle()
		return b.waitWords(b.node("build"), &pen{tx: tx})
	}
	wait(agentproto.FlowWaitHive, agentproto.RoomWhyAsks.Text("Oak", "Which of the two do you want?"), 0)
	if got := s.state("build"); got != agentproto.FlowNodeAsking || words() != tx.FlowWaitHive() {
		t.Fatalf("the node stands at %q and says %q", got, words())
	}
	s.has(tx.RoomWhyAsks("Oak", "Which of the two do you want?"), tx.FlowOpenHive())
	s.shot("run-hive-asks")
	wait(agentproto.FlowWaitFolder, agentproto.FlowWhyHiveBusy.Text(), testNow.UnixMilli()+60_000)
	if got := s.state("build"); got != agentproto.FlowNodeIdle || words() != tx.FlowWaitFolder() {
		t.Fatalf("the node stands at %q and says %q", got, words())
	}
	wait(agentproto.FlowWaitFolder, agentproto.FlowWhyCopyNotIn.Text("the disk is full"), 0)
	if got := s.state("build"); got != agentproto.FlowNodeAsking || words() != tx.FlowWaitStuck() {
		t.Fatalf("the node stands at %q and says %q", got, words())
	}
	s.has(tx.FlowWhyCopyNotIn("the disk is full"))
}

// A run that Kong paused by itself says why, in the app's language: over the
// canvas, on a phone over the nodes, and where its owner shows it. A pause
// of the user's own says nothing more.
func TestAPausedRunSaysWhy(t *testing.T) {
	why := agentproto.FlowWhyFolderGone.Text("the branch kong/wf-1 is gone")
	said := tx.FlowWhyFolderGone("the branch kong/wf-1 is gone")
	pause := func(a *fakeApp, text string) {
		a.homes[devRemote].must("run-1", byKong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordPause, Pause: &agentproto.FlowPause{Why: text}}}, nil)
		a.moved("run-1")
	}
	a := newFakeApp()
	a.development("run-1", wanted, play("build"))
	s := showPage(t, a, 1280, 800)
	pause(a, "")
	s.settle()
	s.has(tx.FlowRunPaused())
	if s.ctl.board.pausedWhy() {
		t.Error("a pause without words shows some")
	}

	a = newFakeApp()
	a.development("run-1", wanted, play("build"))
	s = showPage(t, a, 1280, 800)
	pause(a, why)
	s.settle()
	s.has(said)
	s.shot("run-paused-why")
	s.press(tx.FlowResume())
	s.hasNot(said)

	a = newFakeApp()
	a.development("run-1", wanted, play("build"))
	pause(a, why)
	p := showPhone(t, a)
	p.ctl.ShowRun("run-1")
	p.settle()
	p.has(said)
	p.shot("phone-run-paused-why")

	// The node that worked stands too, and says so there as well.
	p.hasNot(tx.FlowWorking(), tx.FlowStateRunning())

	a = newFakeApp()
	drawing := flow.BuiltIn()[0].Drawing
	a.homes[devRemote].start("run-1", agentproto.FlowStart{Owner: taskOwner, Name: "Development", Wanted: wanted, Drawing: drawing.Clone(), Folder: "/work/kong", Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex}}, play("build"))
	pause(a, why)
	o := showOwner(t, a, 760, 700, nil)
	o.has(said)
	if b := o.ctl.parts["run-1"]; b == nil || b.state(b.node("build")) != stateHeld {
		t.Error("the node of a paused run still works")
	}
	o.shot("owner-run-paused-why")
}
