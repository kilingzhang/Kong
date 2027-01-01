//go:build !ios && !android

package workflows

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// offers is what a menu offers, each with a star where it is picked.
func (a *fakeApp) offers(key string) string {
	s := a.screen
	if !s.opens(key) {
		return ""
	}
	defer func() {
		s.Key(0, ui.KeyEscape)
		s.settle()
	}()
	return s.says()
}

// releaseThere keeps a Workflow of the user's own on the other computer, with
// a script that may use something and another own Workflow inside it.
func (a *fakeApp) releaseThere() {
	home := a.homes[devMac]
	line := func(middle ...agentproto.FlowNode) agentproto.FlowDrawing {
		d := agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"}}}
		last := "start"
		for _, n := range middle {
			d.Nodes = append(d.Nodes, n)
			d.Wires = append(d.Wires, agentproto.FlowWire{ID: "w-" + n.ID, From: last, Exit: agentproto.FlowExitOK, To: n.ID})
			last = n.ID
		}
		d.Nodes = append(d.Nodes, agentproto.FlowNode{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"})
		d.Wires = append(d.Wires, agentproto.FlowWire{ID: "w-end", From: last, Exit: agentproto.FlowExitOK, To: "end"})
		return d
	}
	home.own = append(home.own,
		agentproto.FlowTemplate{ID: "wf_news", Name: "写更新说明", Version: 1, Drawing: line(agentproto.FlowNode{ID: "write", Kind: agentproto.FlowNodeAgent, Name: "Write", Work: "Write the notes."})},
		agentproto.FlowTemplate{ID: "wf_release", Name: "发版", About: "打包，再传到 TestFlight", Version: 4, Drawing: line(
			agentproto.FlowNode{ID: "pack", Kind: agentproto.FlowNodeScript, Name: "打包", Script: &agentproto.FlowScript{
				Words: "Pack the app.", Code: "return 1", Grants: agentproto.FlowGrants{Commands: []string{"./script/publish-release.sh *"}, Tell: true},
			}},
			agentproto.FlowNode{ID: "notes", Kind: agentproto.FlowNodeFlow, Name: "更新说明", Template: "wf_news"},
		)},
	)
}

// showCarry draws what the message box of a chat says of a Workflow that comes
// along from another computer.
func showCarry(t *testing.T, a *fakeApp, at agentchat.FlowPlace, pick agentchat.FlowPick) *screen {
	t.Helper()
	ctl := newPage(a)
	s := &screen{t: t, app: a, ctl: ctl, w: 520, h: 300}
	s.draw(ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true}, func(th *ui.Theme, p kit.Palette) {
		ui.Column().Key("root").Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(16), style.Background(p.Canvas)).Children(func() {
			ctl.RenderFlowCarry(th, p, tx, func() (agentchat.FlowPlace, agentchat.FlowPick) { return at, pick })
		})
	})
	return s
}

// A run can begin as a Workflow that another computer keeps. It goes along
// whole, and the message box says before the start what its scripts may use on
// the computer that has not seen them yet.
func TestARunTakesAWorkflowFromAnotherComputer(t *testing.T) {
	a := newFakeApp()
	a.releaseThere()
	at := agentchat.FlowPlace{ServerID: devRemote, ProjectID: "p-kong"}
	pick := agentchat.FlowPick{ServerID: devMac, ID: "wf_release"}
	s := showCarry(t, a, at, pick)
	var offered []string
	for _, o := range s.ctl.FlowOffers(tx, at, agentchat.FlowPick{})[:3] {
		offered = append(offered, o.Name+" ("+o.About+")")
	}
	if got := strings.Join(offered, " | "); !strings.HasPrefix(got, "写更新说明 (dev) | 发版 (打包，再传到 TestFlight · dev) | "+tx.FlowWordDevelopment()) {
		t.Fatalf("the message box offers %q", got)
	}
	s.has(tx.FlowCarryFrom(devMac), tx.FlowCarryGrants(devRemote), tx.FlowCarryGrant("打包", kit.FlowGrantList(tx, agentproto.FlowGrants{Commands: []string{"./script/publish-release.sh *"}, Tell: true})))
	s.shot("computers-carry")
	// It is read once, and once more when it changes meanwhile.
	if s.settle(); a.reads != 1 {
		t.Errorf("it was read %d times", a.reads)
	}
	kept := a.homes[devMac].own
	kept[len(kept)-1].Version++
	a.store.HandleServerEvent(devMac, "agent_flow_shelf_changed", nil)
	if s.settle(); a.reads != 2 {
		t.Errorf("after a change it was read %d times", a.reads)
	}
	a.takeCalls()
	a.StartRun(devRemote, "p-kong", pick)
	id := a.send("发 0.3.0")
	call := s.sent()
	for _, want := range []string{`"template":"wf_release"`, `"template_home":"hostid:dev"`, `"version":5`, `"code":"return 1"`, `"project_id":"p-kong"`} {
		if !strings.Contains(call, want) {
			t.Errorf("the start lacks %s: %s", want, call)
		}
	}
	run, ok := a.store.Get(id)
	if !ok || run.ServerID != devRemote || run.TemplateHome != "hostid:dev" {
		t.Fatalf("it began %+v", run)
	}

	// On its canvas the run is called as its Workflow is there, the Workflow
	// inside too, and what it changes goes into none.
	page := showPage(t, a, 1280, 800)
	page.ctl.ShowRun(id)
	page.settle()
	if got, _ := page.ctl.board.does(page.ctl.board.node("notes"), &pen{ctl: page.ctl, tx: tx}); got != "写更新说明" {
		t.Errorf("the Workflow inside is called %q", got)
	}
	if _, there, ok := a.store.Goal(run); there || ok {
		t.Error("the Workflow of the other computer takes what the run changes")
	}

	// Its page starts it in a project of any computer: it is read first where
	// another one keeps it, and one of Kong's is on every computer.
	a.takeCalls()
	for _, c := range []struct {
		id, server string
		carried    bool
	}{{"wf_release", devMac, false}, {"wf_release", devRemote, true}, {"wf_news", devRemote, true}, {flow.BuiltInDevelopment, devRemote, false}} {
		page.ctl.ShowWorkflow(devMac, c.id)
		a.at = place{server: c.server, project: "p-site"}
		page.settle()
		page.ctl.FlowBegin(tx, agentchat.FlowPlace{ServerID: c.server, ProjectID: "p-site"}, agentchat.FlowPick{ServerID: devMac, ID: c.id})
		page.begin("发 0.3.1")
		call := page.sent()
		if !strings.Contains(call, `"template":"`+c.id+`"`) || !strings.Contains(call, `"project_id":"p-site"`) || strings.Contains(call, `"template_home":"hostid:dev"`) != c.carried {
			t.Errorf("%s in a project of %s: %s", c.id, c.server, call)
		}
		if e, ok := a.store.Get(page.ctl.at.run); !ok || e.ServerID != c.server {
			t.Errorf("%s runs as %+v, not on %s", c.id, page.ctl.at, c.server)
		}
	}
}

// What the user made of one of Kong's Workflows for every project counts on
// all their computers, though one of them keeps it: a run elsewhere takes it
// along.
func TestAChangeForEveryProjectCountsOnEveryComputer(t *testing.T) {
	a := newFakeApp()
	home := a.homes[devMac]
	tpl, _ := home.template(flow.BuiltInDevelopment)
	tpl.ID, tpl.Base, tpl.BuiltIn, tpl.Drawing = "", tpl.ID, false, tpl.Drawing.Clone()
	i := slices.IndexFunc(tpl.Drawing.Nodes, func(n agentproto.FlowNode) bool { return n.ID == "review" })
	tpl.Drawing.Nodes[i].Off = true
	own := home.keep(tpl)
	s := showPage(t, a, 1280, 800)

	// The list has it once, in place of Kong's, with what was changed and the
	// computer that keeps it.
	s.has(tx.FlowDiffOff(tx.FlowWordReview()), devMac)
	n := 0
	for _, text := range s.Texts() {
		if text == tx.FlowWordDevelopment() {
			n++
		}
	}
	if s.ctl.at != (shown{server: devMac, template: own.ID}) {
		t.Fatalf("the page begins with %+v", s.ctl.at)
	}
	at := agentchat.FlowPlace{ServerID: devRemote, ProjectID: "p-kong"}
	offers := s.ctl.FlowOffers(tx, at, agentchat.FlowPick{})
	if offers[0].Name != tx.FlowWordDevelopment() || slices.ContainsFunc(offers[0].Steps, func(step agentchat.FlowStep) bool { return step.Name == tx.FlowWordReview() }) {
		t.Fatalf("a chat on %s is offered %+v", devRemote, offers[0])
	}
	s.ctl.FlowBegin(tx, at, offers[0].FlowPick) // it is read
	in, ready := s.ctl.FlowBegin(tx, at, offers[0].FlowPick)
	if !ready || in.Template != own.ID || in.TemplateHome != "hostid:"+devMac || in.Drawing == nil {
		t.Fatalf("the start takes along %+v, ready %v", in, ready)
	}
	// A project's own version on that computer still goes before it.
	tpl.Project = kongProject
	mine := a.homes[devRemote].keep(tpl)
	a.store.HandleServerEvent(devRemote, "agent_flow_shelf_changed", nil)
	s.settle()
	if o, _ := s.ctl.pickOffer(tx, at, agentchat.FlowPick{}); o.runs.ID != mine.ID || o.runs.ServerID != devRemote {
		t.Fatalf("in the project it runs as %s of %s", o.runs.ID, o.runs.ServerID)
	}
}

// What cannot be read is said where the message is written, and read again with
// a press. Until then nothing starts.
func TestAWorkflowThatCannotBeTakenAlong(t *testing.T) {
	a := newFakeApp()
	a.releaseThere()
	a.unread = errors.New("the line went dead")
	pick := agentchat.FlowPick{ServerID: devMac, ID: "wf_release"}
	s := showCarry(t, a, agentchat.FlowPlace{ServerID: devRemote, ProjectID: "p-kong"}, pick)
	s.has("the line went dead")
	a.StartRun(devRemote, "p-kong", pick)
	if id := a.send("发 0.3.0"); id != "" {
		t.Fatalf("it began without its Workflow: %q", a.takeCalls())
	}
	a.unread = nil
	s.press(tx.AgentCardTryAgain())
	s.has(tx.FlowCarryFrom(devMac))
	if id := a.send("发 0.3.0"); id == "" {
		t.Fatalf("then nothing began: %q", a.toasts)
	}
}

// A Workflow that was picked stays the one that starts, in a project it is not
// kept for and when its computer goes away. Nobody else is offered it there.
func TestThePickedWorkflowStays(t *testing.T) {
	a := newFakeApp()
	a.releaseThere()
	own := a.homes[devRemote].keep(agentproto.FlowTemplate{Name: "发测试版", Project: kongProject, Drawing: flow.BuiltIn()[0].Drawing.Clone()})
	s := showPage(t, a, 1280, 800)
	kong, site := agentchat.FlowPlace{ServerID: devRemote, ProjectID: "p-kong"}, agentchat.FlowPlace{ServerID: devRemote, ProjectID: "p-site"}
	stays := func(at agentchat.FlowPlace, pick agentchat.FlowPick, line string) {
		t.Helper()
		if o, ok := s.ctl.FlowOffer(tx, at, pick); !ok || o.FlowPick != pick {
			t.Errorf("%s gives way to %q", line, o.Name)
		}
		lines := func(pick agentchat.FlowPick) (out []string) {
			for _, o := range s.ctl.FlowOffers(tx, at, pick) {
				out = append(out, o.Name+" ("+o.About+")")
			}
			return out
		}
		if got := lines(pick); got[0] != line {
			t.Errorf("the picker begins with %q, not %q", got[0], line)
		}
		if got := lines(agentchat.FlowPick{}); at != kong && slices.Contains(got, line) {
			t.Errorf("a new chat is offered %q", got)
		}
	}
	stays(kong, agentchat.FlowPick{ServerID: devRemote, ID: own.ID}, "发测试版 ()")
	stays(site, agentchat.FlowPick{ServerID: devRemote, ID: own.ID}, "发测试版 (Kong)")
	a.away[devMac] = true
	s.settle()
	stays(site, agentchat.FlowPick{ServerID: devMac, ID: "wf_release"}, "发版 (打包，再传到 TestFlight · dev)")
}

// On which computer an agent of a node works is picked in the node's panel,
// for the one that leads and for every member of its hive.
func TestTheComputerOfANodeIsPickedInItsPanel(t *testing.T) {
	a := newFakeApp()
	a.agents = map[string][]string{devMac: {agentproto.EngineGrok, agentproto.EngineAntigravity}}
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 900)
	at := func() string {
		t.Helper()
		s.settle()
		w := s.ctl.board.node("build").Who
		if w == nil {
			return "run"
		}
		out := w.Agent + "@" + w.Computer
		for _, m := range w.Hive {
			out += " + " + m.Agent + "@" + m.Computer
		}
		return out
	}
	s.pressNode("build")
	run := tx.FlowWhoRunAgent()
	if got, want := s.card(run), " | "+tx.FlowOnRuns()+"* | dev-remote | dev"; !strings.HasSuffix(got, want) {
		t.Fatalf("the card offers %q, not %q", got, want)
	}
	a.loaded = nil
	s.choice(devMac)
	if got := at(); got != "@hostid:dev" {
		t.Fatalf("the node is done by %q", got)
	}
	if got := s.kept(); got != changedWho || len(a.loaded) == 0 || a.loaded[0] != devMac {
		t.Fatalf("it was kept as %q, and the agents of %v were read", got, a.loaded)
	}
	s.has(run+" · "+devMac, devMac)

	// Its agents are those of that computer, and one that computer lacks
	// gives way to one it has.
	if got := s.card(run); !strings.HasPrefix(got, run+"* | Grok | Antigravity") {
		t.Fatalf("the agents there are %q", got)
	}
	s.choice(tx.FlowOnRuns())
	at()
	s.card(run)
	s.choice("Codex")
	if got := at(); got != "codex@" {
		t.Fatalf("back on the run's computer it is done by %q", got)
	}
	s.card("Codex")
	s.choice(devMac)
	if got := at(); got != "grok@hostid:dev" {
		t.Fatalf("there it is done by %q", got)
	}
	s.card("Grok")
	s.choice("Antigravity")
	if got := at(); got != "antigravity@hostid:dev" {
		t.Fatalf("another agent there is %q", got)
	}

	// The members of a hive work beside the run unless they are sent off.
	names := agentproto.RoomMemberNames("build")
	s.press(tx.FlowWhoHiveAdd())
	s.press("Codex")
	s.card(names[1])
	s.choice(devMac)
	if got := at(); got != "antigravity@hostid:dev + grok@hostid:dev" {
		t.Fatalf("the hive is %q", got)
	}
	s.press(tx.FlowWhoHiveMore())
	s.press("Codex")
	at()
	s.has("dev · Antigravity", "dev · Grok")
	s.shot("computers-who")

	// Somebody can be brought in on another computer at once.
	s.press(tx.FlowWhoHiveMore())
	s.press(tx.RoomOnComputerFmt(devMac))
	if got := at(); got != "antigravity@hostid:dev + grok@hostid:dev + codex@ + antigravity@hostid:dev" {
		t.Fatalf("the hive is %q", got)
	}

	// Out of reach it still says which one it is.
	a.away[devMac] = true
	s.settle()
	if got := s.card(names[0]); !strings.HasSuffix(got, " | "+tx.FlowOnRuns()+" | dev-remote | dev*") {
		t.Fatalf("the card offers %q", got)
	}
	s.has("dev · " + tx.FlowOnAway())
	s.shot("computers-who-away")
	s.shut()
	delete(a.away, devMac)
	s.pressNode("review")
	s.card(run)
	s.choice(devRemote)
	s.settle()
	s.has(run + " · " + devRemote)
}

// A computer whose ID is not known cannot be named, one that did not say which
// agents it has gets the one that was picked, and with a single computer there
// is nothing to pick.
func TestWhichComputersAreOffered(t *testing.T) {
	a := newFakeApp()
	a.agents = map[string][]string{devMac: {}}
	a.devices = append(a.devices, Device{ServerID: "old", Label: "old"})
	a.homes["old"] = &fakeHome{id: "old", bare: true}
	s := showPage(t, a, 1280, 900)
	s.pressNode("build")
	if got, want := s.card(tx.FlowWhoRunAgent()), " | "+tx.FlowOnRuns()+"* | dev-remote | dev"; !strings.HasSuffix(got, want) {
		t.Fatalf("the card offers %q, not %q", got, want)
	}
	s.shut()
	if got := s.ctl.agentOn(agentproto.FlowAgent{Agent: agentproto.EngineCodex}, devMac); got.Agent != agentproto.EngineCodex {
		t.Errorf("a computer that did not say what it has gets %q", got.Agent)
	}
	// Its agents are asked for once for every node that is opened.
	a.loaded = nil
	s.settle()
	if len(a.loaded) != 0 {
		t.Errorf("the agents of %v were asked for again", a.loaded)
	}
	s.pressNode("review")
	if len(a.loaded) != 1 {
		t.Errorf("for another node the agents of %v were asked for", a.loaded)
	}

	a = newFakeApp()
	a.devices = a.devices[:1]
	s = showPage(t, a, 1280, 900)
	s.pressNode("build")
	if got := s.card(tx.FlowWhoRunAgent()); strings.Contains(got, tx.FlowOnRuns()) {
		t.Error("with one computer another one is offered")
	}
}

// A node that goes on in the session of another one is done by that one's
// agent, where that one works. Nodes that name each other are nobody's.
func TestWhoDoesANodeThatGoesOnForAnother(t *testing.T) {
	a := newFakeApp()
	s := showPage(t, a, 1280, 900)
	b, d := s.ctl.board, &pen{ctl: s.ctl, tx: tx}
	build, plan, review := b.node("build"), b.node("plan"), b.node("review")
	build.Who = &agentproto.FlowWorker{FlowAgent: agentproto.FlowAgent{Agent: agentproto.EngineGrok, Computer: devMac}}
	plan.Who = &agentproto.FlowWorker{Same: "build"}
	review.Who = &agentproto.FlowWorker{Same: "plan"}
	if engine, at := b.engineOf(review), b.placeWord(d, b.worksOn(review)); engine != agentproto.EngineGrok || at != devMac {
		t.Errorf("it is done by %q on %q", engine, at)
	}
	build.Who = &agentproto.FlowWorker{Same: "review"}
	if engine, at := b.engineOf(review), b.worksOn(review); engine != "" || at != "" {
		t.Errorf("in a circle it is done by %q on %q", engine, at)
	}
	s.settle()
	review.Who = &agentproto.FlowWorker{Same: "nobody"}
	if engine, at := b.engineOf(review), b.worksOn(review); engine != "" || at != "" {
		t.Errorf("after a node that is gone it is done by %q on %q", engine, at)
	}
}

// away starts a run whose Build is done on the other computer.
func (a *fakeApp) there(id string, sc *script) {
	home := a.homes[devRemote]
	t, _ := home.template(flow.BuiltInDevelopment)
	d := t.Drawing.Clone()
	for i := range d.Nodes {
		if d.Nodes[i].ID == "build" {
			d.Nodes[i].Who = &agentproto.FlowWorker{FlowAgent: agentproto.FlowAgent{Agent: agentproto.EngineCodex, Computer: devMac}}
		}
	}
	home.start(id, agentproto.FlowStart{
		Name: wanted, Wanted: wanted, Template: t.ID, Version: t.Version, Drawing: d, Project: kongProject, Folder: "/work/kong-wf", Worktree: true,
		Branch: "kong/wf-1", Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex},
	}, sc)
}

// A node of a run says on which computer it is done. While that one is out of
// reach the node says so, and the user gives it to another one.
func TestANodeWhoseComputerIsAwayIsGivenToAnother(t *testing.T) {
	a := newFakeApp()
	a.there("run-1", play("build"))
	s := showPage(t, a, 1280, 800)
	b := s.ctl.board
	d := &pen{ctl: s.ctl, tx: tx}
	if got := b.who(b.node("build"), d); got != "Codex · dev" {
		t.Fatalf("the node is done by %q", got)
	}
	if got := b.who(b.node("plan"), d); got != "Codex" {
		t.Fatalf("a node beside the run is done by %q", got)
	}
	s.shot("computers-run")
	s.pressNode("build")
	if a.offers("flow-give-build") != "" {
		t.Fatal("a node that works is offered to another computer")
	}
	// Waiting for the user is no reason to give it away either.
	wait := *b.node("build").visit
	wait.Wait = &agentproto.FlowWait{Visit: wait.ID, For: agentproto.FlowWaitStuck, Text: "stuck"}
	stuck := *b.node("build")
	stuck.visit = &wait
	if to := d.givesTo(b, &stuck); to != nil {
		t.Errorf("a node that waits for the user is offered to %v", to)
	}
	// Kong may have changed to another computer than the node names first.
	wait.Wait = &agentproto.FlowWait{Visit: wait.ID, For: agentproto.FlowWaitAway, Text: "off"}
	wait.Session = &agentproto.SessionRef{Device: "hostid:" + devRemote, SessionID: "s1"}
	if ref, waits := b.awayAt(&stuck); ref != "hostid:"+devRemote || !waits {
		t.Errorf("it waits for %q", ref)
	}
	if to := d.givesTo(b, &stuck); len(to) != 1 || to[0].ServerID != devMac {
		t.Errorf("then it is offered to %v", to)
	}
	// A run whose own computer is off can be told nothing.
	a.away[devRemote] = true
	a.moved("run-1")
	if to := d.givesTo(b, &stuck); to != nil {
		t.Errorf("a run out of reach offers its node to %v", to)
	}
	delete(a.away, devRemote)
	a.moved("run-1")
	s.settle()
	// Without a word of its own a node is where the run's agents work.
	b.run.Who.Computer = "hostid:" + devMac
	if got := b.who(b.node("plan"), d); got != "Codex · dev" {
		t.Errorf("a node of a run whose agents work elsewhere is done by %q", got)
	}
	b.run.Who.Computer = ""

	home := a.homes[devRemote]
	visit := ""
	for _, v := range home.view("run-1").Visits {
		if v.Node == "build" {
			visit = v.ID
		}
	}
	why := agentproto.FlowWhyComputer.Text(devMac)
	home.must("run-1", byKong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordWait, Wait: &agentproto.FlowWait{Visit: visit, For: agentproto.FlowWaitAway, Text: why}}}, nil)
	a.moved("run-1")
	a.away[devMac] = true
	s.settle()
	b = s.ctl.board
	if got := b.waitWords(b.node("build"), d); got != tx.FlowHomeAway(devMac) {
		t.Fatalf("the node waits for %q", got)
	}
	var offered []string
	for _, tl := range b.tools(b.node("build")) {
		offered = append(offered, tl.do)
	}
	if len(offered) < 1 || offered[0] != agentproto.FlowDoGive {
		t.Fatalf("the bar offers %v", offered)
	}
	s.has(kit.FlowWhy(tx, why), tx.FlowDoGive())
	if got := a.offers("flow-give-build"); got != "dev-remote ("+tx.FlowOnRuns()+")" {
		t.Fatalf("it is offered to %q", got)
	}
	s.shot("computers-away")
	// The run's own computer comes first.
	devices := a.devices
	a.homes["studio"] = &fakeHome{id: "studio", bare: true}
	a.devices = append([]Device{{ServerID: "studio", ID: "hostid:studio", Label: "studio"}}, devices...)
	s.settle()
	if got := a.offers("flow-give-build"); got != "dev-remote ("+tx.FlowOnRuns()+") | studio" {
		t.Errorf("it is offered to %q", got)
	}
	a.devices = devices
	s.settle()
	a.takeCalls()
	a.pick(t, "flow-give-build", devRemote)
	if call := s.sent(); !strings.Contains(call, `"do":"give"`) || !strings.Contains(call, `"node":"build"`) || !strings.Contains(call, `"who":{"computer":"hostid:dev-remote"}`) {
		t.Fatalf("it sent %s", call)
	}
	s.settle()
	b = s.ctl.board
	if got := b.who(b.node("build"), d); got != "Codex" || b.state(b.node("build")) != agentproto.FlowNodeRunning {
		t.Fatalf("then it is done by %q and stands at %q", got, b.state(b.node("build")))
	}

	// The phone has the same in the node's sheet, once.
	home.must("run-1", byKong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordWait, Wait: &agentproto.FlowWait{Visit: lastVisit(home.view("run-1"), "build"), For: agentproto.FlowWaitAway, Text: why}}}, nil)
	a.moved("run-1")
	a.away, a.devices = map[string]bool{}, append(a.devices, Device{ServerID: "studio", ID: "hostid:studio", Label: "studio"})
	a.agents = map[string][]string{"studio": {agentproto.EngineGrok}}
	p := showPhone(t, a)
	p.ctl.ShowRun("run-1")
	p.settle()
	p.ctl.parts, p.ctl.board.sel = nil, "build"
	p.settle()
	p.has(tx.FlowDoGive())
	p.shot("phone-computers-away")
	// One that lacks the agent the node had does it with its own.
	a.takeCalls()
	a.pick(t, "flow-give-build", "studio")
	if call := p.sent(); !strings.Contains(call, `"who":{"agent":"grok","computer":"hostid:studio"}`) {
		t.Errorf("it sent %s", call)
	}
}

func lastVisit(f agentproto.Flow, node string) (id string) {
	for _, v := range f.Visits {
		if v.Node == node {
			id = v.ID
		}
	}
	return id
}
