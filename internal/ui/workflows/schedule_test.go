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

// showSchedule draws what a schedule shows of its Workflow: the field of its
// editor, and beside that the tag and the run of its line in a list.
func showSchedule(t *testing.T, a *fakeApp, f *ScheduleArgs, run string) *screen {
	t.Helper()
	ctl := newPage(a)
	s := &screen{t: t, app: a, ctl: ctl, w: 292, h: 460}
	s.Tester = ui.NewTesterWith(func(c *ui.Context) {
		th := c.Theme()
		p := kit.Colors(th.Dark)
		f.Args = Args{Theme: th, Palette: p, Tx: tx, W: 260}
		f.Set = func(next *agentproto.ScheduledFlow) { f.Flow = next }
		ui.Column(c.Key("root")).Fill().Padding(16).Gap(4).Background(p.Canvas).Children(func() {
			ctl.RenderScheduleField(c, *f)
			if f.Flow != nil {
				ctl.RenderScheduleTag(c, f.Args, f.ServerID, f.Flow.Template, f.Flow.Name, func() { a.opened = append(a.opened, "left") })
			}
			if r, ok := ctl.ScheduleRun(c, f.Args, run); ok {
				ui.Row(c.Key("run")).Gap(6).AlignItems(ui.Center).Children(func() {
					r.Mark()
					ui.Text(c, r.State+" / "+r.At).TextColor(r.Tone)
				})
			}
		})
	}, s.w, s.h, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true}})
	a.screen = s
	s.settle()
	return s
}

// switched reports whether the switch with a name is on, and false for ok
// where there is none.
func (s *screen) switched(name string) (on, ok bool) {
	for _, n := range s.AccessAll() {
		if n.Name == name && n.Role == ui.RoleSwitch {
			return n.Checked, true
		}
	}
	return false, false
}

func TestAScheduleIsSetToAWorkflow(t *testing.T) {
	a := newFakeApp()
	f := &ScheduleArgs{KeptOn: devMac, ServerID: devRemote, ProjectID: "p-kong"}
	s := showSchedule(t, a, f, "")
	// Without one its runs are chats, and there is nothing more to set.
	s.has(tx.SchedTaskFlowNone())
	if _, ok := s.switched(tx.SchedTaskFlowOneAtATime()); ok {
		t.Fatal("a schedule without a Workflow asks how its runs go")
	}
	if menu := a.menu(t, "schedule-workflow"); !slices.Contains(menu, tx.FlowWordSmallFix()) || !slices.Contains(menu, tx.FlowWordDevelopment()) {
		t.Fatalf("the menu offers %q", menu)
	}

	a.pick(t, "schedule-workflow", tx.FlowWordSmallFix())
	s.settle()
	if f.Flow == nil || f.Flow.Template != flow.BuiltInSmallFix || f.Flow.Name != "Small fix" || f.Flow.OneAtATime || len(f.Flow.Allowed) != 0 {
		t.Fatalf("picking one set %+v", f.Flow)
	}
	s.has(tx.FlowWordSmallFix(), tx.SchedTaskFlowHint(), tx.SchedTaskFlowOneAtATimeHint(), tx.SchedTaskFlowYes(), tx.SchedTaskFlowYesHint())
	// Of its nodes only those that reach others can be said yes to.
	if _, ok := s.switched(tx.FlowWordBuild()); ok {
		t.Error("a node that reaches nobody asks for a yes")
	}
	s.flip(tx.SchedTaskFlowOneAtATime())
	s.flip(tx.FlowWordMerge())
	if !f.Flow.OneAtATime || !slices.Equal(f.Flow.Allowed, []string{"merge"}) {
		t.Fatalf("the switches set %+v", f.Flow)
	}
	if on, _ := s.switched(tx.FlowWordMerge()); !on {
		t.Error("the yes does not show")
	}
	s.shot("schedule-field")
	s.flip(tx.FlowWordMerge())
	if len(f.Flow.Allowed) != 0 || !f.Flow.OneAtATime {
		t.Fatalf("taking the yes back left %+v", f.Flow)
	}

	// Another Workflow has other nodes: the yes was not for them.
	s.flip(tx.FlowWordMerge())
	a.pick(t, "schedule-workflow", tx.FlowWordReport())
	s.settle()
	if f.Flow.Template != flow.BuiltInReport || !f.Flow.OneAtATime || len(f.Flow.Allowed) != 0 {
		t.Fatalf("picking another set %+v", f.Flow)
	}
	// Picking the same one again changes nothing.
	f.Flow.Allowed = []string{"send"}
	s.settle()
	a.pick(t, "schedule-workflow", tx.FlowWordReport())
	if !slices.Equal(f.Flow.Allowed, []string{"send"}) {
		t.Fatalf("picking the same one again left %+v", f.Flow)
	}

	a.pick(t, "schedule-workflow", tx.SchedTaskFlowNone())
	s.settle()
	if f.Flow != nil {
		t.Fatalf("none is %+v", f.Flow)
	}
}

func TestTheWorkflowOfAScheduleIsTheProjectsOwn(t *testing.T) {
	a := newFakeApp()
	built, _ := a.homes[devRemote].template(flow.BuiltInSmallFix)
	own := built
	own.ID, own.Base, own.BuiltIn, own.Version, own.Project = "own-1", built.ID, false, 2, &agentproto.IssueProject{ID: "p-kong", Name: "Kong"}
	own.Drawing = built.Drawing.Clone()
	for i, n := range own.Drawing.Nodes {
		if n.ID == "merge" {
			own.Drawing.Nodes[i].Name = "Put it on main"
		}
	}
	a.homes[devRemote].own = []agentproto.FlowTemplate{own}
	f := &ScheduleArgs{KeptOn: devRemote, ServerID: devRemote, ProjectID: "p-kong", Flow: &agentproto.ScheduledFlow{Template: flow.BuiltInSmallFix, Name: "Small fix"}}
	s := showSchedule(t, a, f, "")
	s.has(tx.FlowBeginProjectVersion("Kong"))
	if _, ok := s.switched("Put it on main"); !ok {
		t.Errorf("the nodes are not those of the project's own version: %q", s.Texts())
	}
	// The version itself is not one to pick: it stands in for its Workflow.
	if menu := a.menu(t, "schedule-workflow"); len(menu) != len(slices.Compact(slices.Clone(menu))) {
		t.Errorf("the menu offers one twice: %q", menu)
	}
	f.ProjectID = "p-site"
	s.settle()
	s.hasNot(tx.FlowBeginProjectVersion("Kong"))
	if _, ok := s.switched(tx.FlowWordMerge()); !ok {
		t.Error("another project runs the version of the first")
	}
}

func TestAScheduleSaysWhyItHasNoWorkflow(t *testing.T) {
	// The one it was set to is gone.
	a := newFakeApp()
	f := &ScheduleArgs{KeptOn: devRemote, ServerID: devRemote, ProjectID: "p-kong", Flow: &agentproto.ScheduledFlow{Template: "own-9", Name: "Weekly look"}}
	s := showSchedule(t, a, f, "")
	s.has("Weekly look", tx.SchedTaskFlowGone("Weekly look", devRemote))
	if menu := a.menu(t, "schedule-workflow"); !slices.Contains(menu, "Weekly look") {
		t.Errorf("the menu hides what is set: %q", menu)
	}
	if s.offered("Weekly look") {
		t.Error("the tag leads to a Workflow that is gone")
	}

	// A computer that keeps the schedule with a Kong that knows no Workflows
	// would run it as a chat, so none is offered.
	for _, at := range []string{devMac, devRemote} {
		a = newFakeApp()
		a.homes[at].bare = true
		f = &ScheduleArgs{KeptOn: devMac, ServerID: devRemote, ProjectID: "p-kong"}
		s = showSchedule(t, a, f, "")
		s.has(tx.SchedTaskFlowNoneThere(at))
		if menu := a.menu(t, "schedule-workflow"); slices.Contains(menu, tx.FlowWordSmallFix()) {
			t.Errorf("without Workflows on %s the menu offers %q", at, menu)
		}
	}
}

func TestAScheduleShowsWhereItsRunStands(t *testing.T) {
	a := newFakeApp()
	owner := agentproto.FlowOwner{Kind: agentproto.FlowOwnerSchedule, Device: "hostid:" + devRemote, ID: "stask-1", Title: "Dependencies"}
	begin := func(id string, sc *script) {
		small, _ := a.homes[devRemote].template(flow.BuiltInSmallFix)
		a.homes[devRemote].start(id, agentproto.FlowStart{
			Owner: owner, Name: small.Name, Wanted: "Bring the libraries up to date", Template: small.ID,
			Drawing: small.Drawing.Clone(), Project: kongProject,
		}, sc)
		a.moved(id)
	}
	begin("r1", play("build"))
	f := &ScheduleArgs{KeptOn: devRemote, ServerID: devRemote, ProjectID: "p-kong", Flow: &agentproto.ScheduledFlow{Template: flow.BuiltInSmallFix, Name: "Small fix"}}
	showSchedule(t, a, f, "r1").has(tx.FlowRunRunning() + " / " + tx.FlowWordBuild())
	// The check sent it back once.
	again := play()
	again.fails = func(node string, _, round int) string {
		if node == "check" && round == 1 {
			return "it does not build"
		}
		return ""
	}
	again.hold = func(node string, round int) bool { return node == "build" && round == 2 }
	begin("r3", again)
	showSchedule(t, a, f, "r3").has(tx.FlowRunRunning() + " / " + tx.FlowRunAtRound(tx.FlowWordBuild(), 2))
	begin("r2", play().asking("accept"))
	s := showSchedule(t, a, f, "r2")
	s.has(tx.FlowRunAsks() + " / " + tx.FlowWordYouAccept())
	if err := a.homes[devRemote].write("r2", byYou, agentproto.FlowRecord{Kind: agentproto.FlowRecordEnd, End: &agentproto.FlowEnd{How: agentproto.FlowStopped}}); err != nil {
		t.Fatal(err)
	}
	a.moved("r2")
	showSchedule(t, a, f, "r2").has(tx.FlowRunStopped() + " / " + tx.FlowWordSmallFix())
	// One the app does not know says nothing.
	s = showSchedule(t, a, f, "r9")
	if _, ok := s.ctl.flows().Get("r9"); ok || strings.Contains(strings.Join(s.Texts(), "|"), " / ") {
		t.Errorf("a run nobody knows shows: %q", s.Texts())
	}

	// Its tag leads to the Workflow, once what is over that is put away.
	a.opened, a.sides = nil, 0
	s.pressLast(tx.FlowWordSmallFix())
	if !slices.Equal(a.opened, []string{"left"}) || a.sides != 1 || s.ctl.at != (shown{server: devRemote, template: flow.BuiltInSmallFix}) {
		t.Errorf("the tag left %v, turned %d times, to %+v", a.opened, a.sides, s.ctl.at)
	}
	s.ctl.LeadToRun("r1")
	if a.sides != 2 || s.ctl.at.run != "r1" {
		t.Errorf("a run turned %d times, to %+v", a.sides, s.ctl.at)
	}

	// On its canvas the run says that it is a schedule's, and leads back to it.
	s = showPage(t, a, 1280, 800)
	s.press("Dependencies")
	s.has(tx.FlowOwnerSchedule())
	a.opened = nil
	s.press(tx.FlowOwnerSchedule())
	if !slices.Equal(a.opened, []string{devRemote + ":schedule:stask-1"}) {
		t.Errorf("its schedule opened %v", a.opened)
	}
	s.shot("schedule-run")
	// A strip without the room has that in its menu.
	s.resize(480, 700)
	s.settle()
	s.hasNot(tx.FlowOwnerSchedule())
	a.pick(t, "flow-run-more", tx.FlowOwnerOpenSchedule())
	if len(a.opened) != 2 {
		t.Errorf("the menu opened %v", a.opened)
	}
}

func TestARunWhoseOwnerIsGoneDoesNotLeadThere(t *testing.T) {
	a := newFakeApp()
	small, _ := a.homes[devRemote].template(flow.BuiltInSmallFix)
	start := agentproto.FlowStart{Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, ID: "gone", Title: "An old task"}, Name: small.Name, Wanted: "x", Template: small.ID, Drawing: small.Drawing.Clone(), Project: kongProject}
	a.homes[devRemote].start("r1", start, play("build"))
	start.Owner = agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}
	start.Name = "A try"
	a.homes[devRemote].start("r2", start, play("build"))
	s := showPage(t, a, 1280, 800)
	s.press("An old task")
	if s.has(tx.FlowOwnerTask()); s.offered(tx.FlowOwnerTask()) {
		t.Error("a task that is gone can be opened")
	}
	s.press("A try")
	s.hasNot(tx.FlowOwnerTask(), tx.FlowOwnerChat(), tx.FlowOwnerSchedule())
}
