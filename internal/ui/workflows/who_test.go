package workflows

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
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

// card opens what the line of an agent opens, and returns the choices in it
// with a star at those that are picked.
func (s *screen) card(name string) string {
	s.t.Helper()
	s.press(name)
	var out []string
	for _, n := range s.AccessAll() {
		if n.Role == ui.RoleRadio && n.Bounds.W > 0 {
			word := n.Name
			if n.Checked {
				word += "*"
			}
			out = append(out, word)
		}
	}
	return strings.Join(out, " | ")
}

// choice takes one of the choices in the open card and shuts it.
func (s *screen) choice(label string) {
	s.t.Helper()
	for _, n := range s.AccessAll() {
		if n.Role == ui.RoleRadio && n.Name == label && !n.Disabled && n.Bounds.W > 0 {
			s.ClickAt(ui.Point{X: n.Bounds.X + n.Bounds.W/2, Y: n.Bounds.Y + n.Bounds.H/2})
			s.settle()
			s.shut()
			return
		}
	}
	s.t.Fatalf("the card has no choice %q, texts=%q", label, s.Texts())
}

func (s *screen) shut() {
	s.Key(0, ui.KeyEscape)
	s.settle()
}

// Who does a node is picked in its panel, in the card of the line that says
// it: the agent of the run, one of its own with its model, the chat of a node
// before it, and with more agents a hive.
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
	same := tx.FlowWhoSame(tx.FlowWordPlan())
	s.pressNode("build")
	s.has(tx.FlowPanelWho(), tx.FlowWhoRunAgent(), tx.FlowWhoHiveAdd())
	if got := strings.Join(a.loaded, " "); got != devRemote {
		t.Fatalf("the agents of %q were asked for", got)
	}

	// The card has the agent of the run, the agents of the computer, and the
	// chats of the nodes before this one: Merge comes after it.
	agents := strings.Join([]string{tx.FlowWhoRunAgent() + "*", "Codex", "Claude", "Grok", same}, " | ")
	if got := s.card(tx.FlowWhoRunAgent()); !strings.HasPrefix(got, agents+" | "+tx.FlowOnRuns()+"*") {
		t.Fatalf("the card offers %q, not %q", got, agents)
	}
	s.has(tx.FlowWhoAboutAlone())
	s.shot("card-who")
	s.choice(same)
	kept("=plan")
	if got := s.card(same); strings.Contains(got, tx.FlowOnRuns()) {
		t.Fatalf("that chat could work elsewhere: %q", got)
	}
	s.choice("Grok")
	kept("grok")

	// Its model is picked there too: the picker's agent counts once it is
	// closed.
	s.card("Grok")
	s.press("flow-who:build")
	kept("codex")
	s.shut()

	// More agents make it a hive. Everybody gets a name, and keeps it whoever
	// comes and goes.
	names := agentproto.RoomMemberNames("build")
	s.press(tx.FlowWhoHiveAdd())
	s.has(tx.RoomStartAddHint())
	s.shot("card-more")
	s.press(tx.FlowWhoHiveSame())
	kept("codex+")
	s.has(names[0], names[1], tx.RoomLeadTag(), tx.FlowWhoHiveMore())
	s.press(tx.FlowWhoHiveMore())
	s.press("Grok")
	kept("codex++grok")
	s.has(tx.FlowWhoLeads(names[0], 3))
	s.shot("who-hive")
	for range 2 {
		s.press(tx.FlowWhoHiveMore())
		s.press("Claude")
	}
	s.settle()
	a.takeCalls()
	s.shot("who-hive-of-five")
	s.card(names[2])
	s.has(tx.FlowWhoAboutMate(), tx.RoomStartLeadsFmt(names[2]))
	s.shot("card-mate")
	s.press("flow-mate:build:" + names[2])
	s.shut()
	kept("codex++codex+claude+claude")
	for _, name := range []string{names[4], names[3]} {
		s.press(tx.RoomStartLeaveFmt(name))
	}
	a.takeCalls()

	// One of them is another agent now, without leaving.
	if got, want := s.card(names[1]), tx.FlowWhoHiveAlso()+"* | "+tx.FlowWhoRunAgent()+" | Codex | Claude | Grok"; !strings.HasPrefix(got, want) {
		t.Fatalf("one of the team can be %q, not %q", got, want)
	}
	s.choice("Grok")
	kept("codex+grok+codex")

	// Or leads the others, with its own name.
	s.card(names[1])
	s.press(tx.RoomStartLeadsFmt(names[1]))
	kept("grok+codex+codex")
	s.has(tx.FlowWhoLeads(names[1], 3))
	s.hasNot(tx.RoomStartLeaveFmt(names[1]))
	s.press(tx.RoomStartLeaveFmt(names[0]))
	kept("grok+codex")
	s.has(names[1], names[2])
	s.hasNot(names[0])
	s.press(tx.RoomStartLeaveFmt(names[2]))
	kept("grok")
	s.hasNot(names[1])
	s.card("Grok")
	s.choice(tx.FlowWhoRunAgent())
	kept("run")

	// The agent of the run can lead one too, and step back.
	s.press(tx.FlowWhoHiveAdd())
	s.press("Grok")
	kept("+grok")
	s.card(names[1])
	s.press(tx.RoomStartLeadsFmt(names[1]))
	kept("grok+" + agentproto.FlowRunAgent)
	s.has(tx.FlowWhoRunAgent())
	s.press(tx.RoomStartLeaveFmt(names[0]))
	kept("grok")

	// While the picker is open nothing is kept; going to another node with it
	// open keeps what it held.
	a.picking = true
	s.card("Grok")
	s.press("flow-who:build")
	if got := build(); got != "grok" {
		t.Fatalf("with the picker open the node is done by %q", got)
	}
	s.shut()
	s.pressNode("review")
	kept("codex")
	a.picking = false

	// A judge is another chat than the one it judges, and no hive.
	if got := s.card(tx.FlowWhoRunAgent()); strings.Contains(got, tx.FlowWordBuild()) {
		t.Errorf("the judge can be %q", got)
	}
	s.shut()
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
	names := agentproto.RoomMemberNames("build")
	s.has(tx.FlowWhoLeads(names[0], 3), tx.FlowPanelWho(), names[0], names[1], names[2], tx.RoomLeadTag(), "Grok · grok-5", tx.FlowOpenHive())
	if s.offered(names[1]) || s.offered(tx.RoomStartLeaveFmt(names[1])) {
		t.Error("the team of a run that began can be changed")
	}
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
