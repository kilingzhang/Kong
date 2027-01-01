//go:build !ios && !android

package workflows

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// botOwner is a Bot of the sample computer as what a run belongs to.
var botOwner = agentproto.FlowOwner{Kind: agentproto.FlowOwnerBot, ID: "bot-1", Title: "小助手"}

// botLine is what the chat of the Bot shows of its runs, over its message box.
func botLine(a Args) OwnerArgs {
	return OwnerArgs{
		Args: a, Place: "chat:b1", Owner: botOwner, Fixed: live.Just(true), Compact: live.Just(true), Fold: true,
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
	s.has(tx.FlowYesAnd(tx.FlowWordMerge()), tx.FlowOwnerMore(2))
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
		if isButton(node) && node.Bounds.W > 0 && node.Bounds.X+node.Bounds.W > phoneW {
			t.Errorf("%q reaches to %v, the screen is %v wide", node.Name, node.Bounds.X+node.Bounds.W, phoneW)
		}
	}
	s.shot("phone-bot-lines")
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
func showRoutine(t *testing.T, a *fakeApp, server string, f *Routine) *screen {
	t.Helper()
	ctl := newPage(a)
	s := &screen{t: t, app: a, ctl: ctl, w: 340, h: 420}
	s.draw(ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true}, func(th *ui.Theme, p kit.Palette) {
		ui.Column().Key("root").Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(16), style.Gap(4), style.Background(p.Canvas)).Children(func() {
			ctl.RenderRoutineField(RoutineArgs{Args: s.args(th, p), ServerID: server, Now: func() Routine { return *f }, Set: func(next *agentproto.BotRoutineFlow) { f.Flow = next }})
		})
	})
	return s
}

func TestARoutineIsSetToAWorkflow(t *testing.T) {
	a := newFakeApp()
	f := &Routine{}
	s := showRoutine(t, a, devRemote, f)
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
	s = showRoutine(t, a, devRemote, &Routine{})
	s.has(tx.SchedTaskFlowNoneThere(devRemote))
}

func TestARoutineOfABusyBotCannotBeSet(t *testing.T) {
	a := newFakeApp()
	f := &Routine{Disabled: true, Flow: &agentproto.BotRoutineFlow{Template: flow.BuiltInSmallFix, Name: "Small fix"}}
	s := showRoutine(t, a, devRemote, f)
	for _, n := range s.AccessAll() {
		if (isButton(n) || n.Role == ui.RoleSwitch) && !n.Disabled {
			t.Errorf("%q can be changed while the routine is being saved", n.Name)
		}
	}
}
