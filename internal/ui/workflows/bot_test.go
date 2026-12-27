//go:build !ios && !android

package workflows

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/ui/kit"
)

// botOwner is a Bot of the sample computer as what a run belongs to.
var botOwner = agentproto.FlowOwner{Kind: agentproto.FlowOwnerBot, ID: "bot-1", Title: "小助手"}

// botLine is what the chat of the Bot shows of its runs, over its message box.
func botLine(a Args) OwnerArgs {
	return OwnerArgs{
		Args: a, Place: "chat:b1", Owner: botOwner, ServerID: devRemote, From: "s-bot", Fixed: true, Compact: true, Fold: true,
		Who: agentproto.FlowAgent{Agent: agentproto.EngineGrok, Model: "grok-test"}, Mode: agentproto.RuntimeModeReadOnly,
	}
}

// botRun starts a run of the Bot that is called name.
func (a *fakeApp) botRun(id, name string, sc *script) {
	small, _ := a.homes[devRemote].template(flow.BuiltInSmallFix)
	a.homes[devRemote].start(id, agentproto.FlowStart{
		Owner: botOwner, Name: name, Wanted: name, Template: small.ID, Version: 1, Drawing: small.Drawing.Clone(),
		Project: kongProject, Folder: "/work/kong-wf", Worktree: true, Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex},
	}, sc)
	a.moved(id)
}

// lines are the names of the runs on the lines over the message box, from the
// top.
func (s *screen) lines(names ...string) string {
	type line struct {
		name string
		y    float32
	}
	var out []line
	for _, n := range s.AccessAll() {
		for _, name := range names {
			if n.Role == ui.RoleButton && n.Name == tx.FlowTitle()+" "+name {
				out = append(out, line{name, n.Bounds.Y})
			}
		}
	}
	slices.SortFunc(out, func(x, y line) int { return int(x.y - y.y) })
	var words []string
	for _, l := range out {
		words = append(words, l.name)
	}
	return strings.Join(words, ", ")
}

// A Bot can have many runs at a time, each called after what it is for. The
// ones that ask the user come first, and what finds no room leads on.
func TestTheRunsOfABotAreLinesOverItsChat(t *testing.T) {
	a := newFakeApp()
	names := []string{"整理发票", "修好登录页", "升级依赖", "写周报", "查日志"}
	a.botRun("r1", names[0], play("build"))
	a.botRun("r2", names[1], play("build"))
	s := showOwner(t, a, 760, 700, func(o *OwnerArgs) { *o = botLine(o.Args) })
	if got := s.lines(names...); got != "整理发票, 修好登录页" {
		t.Fatalf("the lines are %q", got)
	}
	s.shot("bot-two-lines")

	// One line opens and the others stay shut.
	s.press(tx.FlowTitle() + " " + names[1])
	s.settle()
	open := 0
	for _, node := range s.AccessAll() {
		if node.Role == ui.RoleButton && node.Name == tx.FlowPhoneCanvas() {
			open++
		}
	}
	if len(s.ctl.unfolded) != 1 || open != 1 {
		t.Fatalf("a press opened %v, %d of them show", s.ctl.unfolded, open)
	}
	s.shot("bot-line-open")
	s.press(tx.FlowTitle() + " " + names[1])
	s.settle()

	a.botRun("r3", names[2], play("build"))
	a.botRun("r4", names[3], play().asking("accept"))
	a.botRun("r5", names[4], play("build"))
	s.settle()
	if got := s.lines(names...); got != "写周报, 整理发票, 修好登录页" {
		t.Fatalf("with five runs the lines are %q", got)
	}
	// The one that asks shows its answers though its line is shut.
	s.has(tx.FlowExitChange(), tx.FlowOwnerMore(2))
	s.shot("bot-five-lines")
	s.press(tx.FlowOwnerMore(2))
	if a.sides != 1 {
		t.Fatalf("the rest turned the app %d times", a.sides)
	}

	// Two that end leave room for the rest.
	for _, id := range []string{"r1", "r4"} {
		if err := a.homes[devRemote].write(id, byYou, agentproto.FlowRecord{Kind: agentproto.FlowRecordEnd, End: &agentproto.FlowEnd{How: agentproto.FlowStopped}}); err != nil {
			t.Fatal(err)
		}
		a.moved(id)
	}
	s.settle()
	if got := s.lines(names...); got != "修好登录页, 升级依赖, 查日志" || s.offered(tx.FlowOwnerMore(1)) {
		t.Fatalf("with three runs left the lines are %q", got)
	}

	// On a phone they keep to the screen.
	s = showOwner(t, a, phoneW, phoneH, func(o *OwnerArgs) { *o = botLine(o.Args) })
	for _, node := range s.AccessAll() {
		if node.Role == ui.RoleButton && node.Bounds.W > 0 && node.Bounds.X+node.Bounds.W > phoneW {
			t.Errorf("%q reaches to %v, the screen is %v wide", node.Name, node.Bounds.X+node.Bounds.W, phoneW)
		}
	}
	s.shot("phone-bot-lines")
}

// A Bot's chat hands work over in the sheet of any other owner. The computer
// is the chat's at first and the agent is too; the project is the user's to
// say, or none: then the work goes on in the Bot's own folder, which only the
// Bot's computer has.
func TestABotIsHandedWorkFromItsChat(t *testing.T) {
	a := newFakeApp()
	s := showOwner(t, a, 760, 700, func(o *OwnerArgs) { *o = botLine(o.Args) })
	s.ctl.HandOver(botLine(Args{}))
	s.settle()
	st := &s.ctl.begin
	if !st.open || st.server != devRemote || st.project != "" || st.who.Agent != agentproto.EngineGrok {
		t.Fatalf("the sheet has %q on %s with %+v, open=%v", st.project, st.server, st.who, st.open)
	}
	// The Bots' folder is one place: a worktree is a matter of a project.
	s.has(tx.FlowBeginProject(), tx.FlowBeginBotFolder())
	s.hasNot(tx.FlowBeginFolder())
	s.write(tx.FlowBeginWanted(), "整理这个月的发票\n每张一行")
	s.shot("bot-hand-over")

	// Shut and opened again it is as it was, with the agent the chat has now.
	st.open = false
	now := botLine(Args{})
	now.Who, now.Mode = agentproto.FlowAgent{Agent: agentproto.EngineCodex, Model: "gpt-test"}, agentproto.RuntimeModeWorkspaceWrite
	if st.mode != agentproto.RuntimeModeReadOnly {
		t.Fatalf("the sheet began with the permissions %q", st.mode)
	}
	s.ctl.HandOver(now)
	s.settle()
	if st.who != now.Who || st.mode != now.Mode || !strings.HasPrefix(st.wanted, "整理") {
		t.Fatalf("opened again the sheet has %+v and %q", st.who, st.wanted)
	}
	// Picking a project keeps the agent of the chat.
	a.pick(t, "flows-project", "website")
	s.settle()
	s.has(tx.FlowBeginFolder(), tx.FlowBeginFolderOwn())
	if st.project != "p-site" || st.who != now.Who {
		t.Fatalf("the project %q changed the agent to %+v", st.project, st.who)
	}
	a.pick(t, "flows-project", tx.FlowBeginBotFolder())
	s.settle()
	// On another computer it works in a project, and the Bot is told there.
	a.pick(t, "flows-computer", devMac)
	s.settle()
	if st.server != devMac || st.project != "p-site" {
		t.Fatalf("there the project is %q on %s", st.project, st.server)
	}
	s.hasNot(tx.FlowBeginBotFolder())
	s.press(tx.FlowStart())
	if call := s.sent(); !strings.Contains(call, `"owner":{"kind":"bot","device":"hostid:dev-remote","id":"bot-1","title":"小助手"}`) || strings.Contains(call, `"from"`) || !strings.Contains(call, `"project_id":"p-site"`) {
		t.Errorf("the start there: %s", call)
	}
	s.ctl.HandOver(now)
	s.settle()
	s.write(tx.FlowBeginWanted(), "整理这个月的发票\n每张一行")
	a.takeCalls()
	s.press(tx.FlowStart())
	call := s.sent()
	for _, want := range []string{`"owner":{"kind":"bot","id":"bot-1","title":"小助手"}`, `"from":"s-bot"`, `"name":"整理这个月的发票"`, `"folder":"project"`, `"who":{"agent":"codex","model":"gpt-test"}`, `"mode":"` + now.Mode + `"`} {
		if !strings.Contains(call, want) {
			t.Errorf("the start lacks %s: %s", want, call)
		}
	}
	if strings.Contains(call, `"project_id":"p`) {
		t.Errorf("the Bot's own folder sent a project: %s", call)
	}
	s.settle()
	if got := s.lines("整理这个月的发票"); got == "" || a.sides != 0 {
		t.Fatalf("after the start the app turned %d times and shows %q", a.sides, s.Texts())
	}
}

// On its canvas a run of a Bot is called by its own name, and says whose it is.
func TestARunSaysWhichBotItBelongsTo(t *testing.T) {
	a := newFakeApp()
	a.botRun("r1", "整理发票", play("build"))
	s := showPage(t, a, 1280, 800)
	s.press("整理发票")
	s.has("小助手")
	s.shot("bot-run")
	a.opened = nil
	s.press("小助手")
	if !slices.Equal(a.opened, []string{devRemote + ":bot:bot-1"}) {
		t.Fatalf("its Bot opened %v", a.opened)
	}
	s.resize(480, 700)
	s.settle()
	a.pick(t, "flow-run-more", tx.FlowOwnerOpenBot())
	if len(a.opened) != 2 {
		t.Errorf("the menu opened %v", a.opened)
	}
}

// showRoutine draws the field of a routine's editor.
func showRoutine(t *testing.T, a *fakeApp, f *RoutineArgs) *screen {
	t.Helper()
	ctl := newPage(a)
	s := &screen{t: t, app: a, ctl: ctl, w: 340, h: 420}
	s.Tester = ui.NewTesterWith(func(c *ui.Context) {
		th := c.Theme()
		p := kit.Colors(th.Dark)
		f.Args = Args{Theme: th, Palette: p, Tx: tx, W: 300}
		f.Set = func(next *agentproto.BotRoutineFlow) { f.Flow = next }
		ui.Column(c.Key("root")).Fill().Padding(16).Gap(4).Background(p.Canvas).Children(func() { ctl.RenderRoutineField(c, *f) })
	}, s.w, s.h, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true}})
	s.settle()
	return s
}

func TestARoutineIsSetToAWorkflow(t *testing.T) {
	a := newFakeApp()
	f := &RoutineArgs{ServerID: devRemote}
	s := showRoutine(t, a, f)
	// Without one the Bot does its runs, and there is nothing more to set.
	s.has(tx.BotsRoutineFlowNone())
	s.hasNot(tx.FlowBeginProject())
	a.pick(t, "routine-workflow", tx.FlowWordSmallFix())
	s.settle()
	if f.Flow == nil || f.Flow.Template != flow.BuiltInSmallFix || f.Flow.Name != "Small fix" || f.Flow.ProjectID != "" {
		t.Fatalf("picking one set %+v", f.Flow)
	}
	// Its runs work in the Bot's own folder until the user picks a project.
	s.has(tx.BotsRoutineFlowHint(), tx.FlowBeginBotFolder())
	a.pick(t, "flows-project", "Kong")
	s.settle()
	s.flip(tx.FlowWordMerge())
	if f.Flow.ProjectID != "p-kong" || f.Flow.Project != "Kong" || !slices.Equal(f.Flow.Allowed, []string{"merge"}) {
		t.Fatalf("the fields set %+v", f.Flow)
	}
	s.shot("routine-field")

	// Another Workflow keeps the project and drops the yes: its nodes differ.
	a.pick(t, "routine-workflow", tx.FlowWordReport())
	s.settle()
	if f.Flow.Template != flow.BuiltInReport || f.Flow.ProjectID != "p-kong" || len(f.Flow.Allowed) != 0 {
		t.Fatalf("picking another set %+v", f.Flow)
	}
	a.pick(t, "flows-project", tx.FlowBeginBotFolder())
	s.settle()
	if f.Flow.ProjectID != "" || f.Flow.Project != "" {
		t.Fatalf("the Bot's own folder set %+v", f.Flow)
	}
	a.pick(t, "routine-workflow", tx.BotsRoutineFlowNone())
	s.settle()
	if f.Flow != nil {
		t.Fatalf("none is %+v", f.Flow)
	}

	// The project and the Workflow it was set to are gone.
	f.Flow = &agentproto.BotRoutineFlow{Template: "own-9", Name: "Weekly look", ProjectID: "p-old", Project: "Old site"}
	s.settle()
	s.has("Old site", tx.SchedTaskFlowGone("Weekly look", devRemote))

	// A computer whose Kong knows no Workflows offers none.
	a = newFakeApp()
	a.homes[devRemote].bare = true
	s = showRoutine(t, a, &RoutineArgs{ServerID: devRemote})
	s.has(tx.SchedTaskFlowNoneThere(devRemote))
}

func TestARoutineOfABusyBotCannotBeSet(t *testing.T) {
	a := newFakeApp()
	f := &RoutineArgs{ServerID: devRemote, Disabled: true, Flow: &agentproto.BotRoutineFlow{Template: flow.BuiltInSmallFix, Name: "Small fix"}}
	s := showRoutine(t, a, f)
	for _, n := range s.AccessAll() {
		if (n.Role == ui.RoleButton || n.Role == ui.RoleSwitch) && !n.Disabled {
			t.Errorf("%q can be changed while the routine is being saved", n.Name)
		}
	}
}
