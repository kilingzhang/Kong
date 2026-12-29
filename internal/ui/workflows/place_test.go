//go:build !ios && !android

package workflows

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/client/agentchat"
)

// A change to one of Kong's Workflows makes no copy: it asks where it counts.
// Until the user says so it is on the canvas alone, a run takes it along, and
// going to look at something else keeps it.
func TestAChangeToOneOfKongsAsksWhereItCounts(t *testing.T) {
	a := newFakeApp()
	s := showPage(t, a, 1280, 800)
	b := func() *board { return s.ctl.board }
	h := a.homes[devRemote]
	ask := tx.FlowPlaceAsk(tx.FlowDiffOff(tx.FlowWordReview()))

	// Moving a node asks for nothing.
	was := b().node("build").x
	s.drag("build", 48, 60)
	if calls := a.takeCalls(); len(calls) != 0 || b().asksPlace() || b().node("build").x == was {
		t.Fatalf("moving a node called %v, asks %v", calls, b().asksPlace())
	}
	s.edit("review", toolSwitch)
	if calls := a.takeCalls(); len(calls) != 0 || len(h.own) != 0 || !b().node("review").Off {
		t.Fatalf("the change was sent as %v", calls)
	}
	s.has(ask, tx.FlowPlaceOnly("Kong"), tx.FlowListAll())
	s.shot("place-ask")

	// Taking it back brings Kong's again. So does undoing it by hand.
	s.edit("review", toolSwitch)
	s.hasNot(ask)
	s.edit("review", toolSwitch)
	s.has(ask)
	s.pressIn(ask, tx.FlowUndo())
	if a.takeCalls(); b().node("review").Off || b().asksPlace() {
		t.Fatal("undo did not bring Kong's back")
	}

	// The canvas waits with its change while the page shows something else, and
	// the list says so.
	s.drag("build", 48, 60)
	s.edit("review", toolSwitch)
	s.press(tx.FlowWordResearch())
	s.has(tx.FlowPlaceLater(tx.FlowDiffOff(tx.FlowWordReview())))
	s.hasNot(ask)
	s.press(tx.FlowWordDevelopment())
	if s.has(ask); !b().node("review").Off {
		t.Fatal("the change is gone after looking at another Workflow")
	}
	// A run that is started now has it, and keeps the Workflow's name.
	s.begin("Try it")
	call := s.sent()
	if !strings.Contains(call, `"template":"`+flow.BuiltInDevelopment+`"`) || !strings.Contains(call, `"off":true`) {
		t.Fatalf("the start lacks the change: %s", call)
	}
	if n := b().node("review"); b().run == nil || !n.Off {
		t.Fatalf("the run has not left the review out")
	}

	// For one project it becomes that project's version, which the list shows
	// under the project, and which runs there from then on.
	s.press(tx.FlowListFlows())
	s.press(tx.FlowWordDevelopment())
	s.pressIn(ask, tx.FlowPlaceOnly("Kong"))
	call = s.sent()
	for _, want := range []string{`template.save {`, `"base":"` + flow.BuiltInDevelopment + `"`, `"project":{"id":"p-kong","name":"Kong"}`, `"changed":"` + agentproto.FlowChangedForProject + `"`} {
		if !strings.Contains(call, want) {
			t.Errorf("keeping it lacks %s: %s", want, call)
		}
	}
	own := s.own()
	if s.ctl.at.template != own.ID || !own.Drawing.HasPlaces() || b().asksPlace() {
		t.Fatalf("the page shows %+v, with the moved node %v", s.ctl.at, own.Drawing.HasPlaces())
	}
	s.hasNot(ask)
	s.has("Kong", tx.FlowDiffOff(tx.FlowWordReview()), tx.FlowListAll(), tx.FlowListBuiltIn())
	s.shot("place-kept")
	kong, site := agentchat.FlowPlace{ServerID: devRemote, ProjectID: "p-kong"}, agentchat.FlowPlace{ServerID: devRemote, ProjectID: "p-site"}
	pick := agentchat.FlowPick{ServerID: devRemote, ID: flow.BuiltInDevelopment}
	in, _ := s.ctl.pickOffer(tx, kong, pick)
	out, _ := s.ctl.pickOffer(tx, site, pick)
	if in.runs.ID != own.ID || out.runs.ID != flow.BuiltInDevelopment {
		t.Fatalf("in Kong it runs as %s, in the website as %s", in.runs.ID, out.runs.ID)
	}

	// From here on it is the user's: the next change is its next version, and
	// it can be undone as far as Kong's was.
	s.edit("agree", toolSwitch)
	if got := s.kept(); got != changedOff || s.own().Version != 2 {
		t.Fatalf("the next change was kept as %q, version %d", got, s.own().Version)
	}
	s.has(tx.FlowDiffMany(2))
}

// For every project it stands in for Kong's in the list.
func TestAChangeForEveryProjectStandsInForKongs(t *testing.T) {
	a := newFakeApp()
	s := showPage(t, a, 1280, 800)
	s.edit("review", toolSwitch)
	s.pressIn(tx.FlowPlaceAsk(tx.FlowDiffOff(tx.FlowWordReview())), tx.FlowListAll())
	if call := s.sent(); strings.Contains(call, `"project"`) || !strings.Contains(call, `"changed":"`+agentproto.FlowChangedForAll+`"`) {
		t.Fatalf("keeping it sent %s", call)
	}
	own := s.own()
	if s.ctl.at.template != own.ID || own.Project != nil || own.Base != flow.BuiltInDevelopment {
		t.Fatalf("the page shows %+v, the Workflow is %+v", s.ctl.at, own.Base)
	}
	all := s.ctl.everywhere()
	if i := slices.IndexFunc(all, func(t agentchat.FlowTemplateEntry) bool { return t.ID == flow.BuiltInDevelopment }); i >= 0 || all[0].ID != own.ID {
		t.Fatalf("the list still has Kong's at %d", i)
	}
	// What leads to Kong's leads to it.
	s.ctl.ShowWorkflow(devRemote, flow.BuiltInDevelopment)
	s.settle()
	if s.ctl.at.template != own.ID {
		t.Fatalf("the page shows %+v", s.ctl.at)
	}

	// The chip beside its name moves it to one project, and then Kong's is
	// there for the others again.
	chip := tx.FlowScopeTitle() + ": " + tx.FlowListAll()
	if got := s.menuLines(chip); !slices.Equal(got, []string{tx.FlowListAll(), "Kong", "website"}) {
		t.Fatalf("it can count in %v", got)
	}
	s.shot("scope-menu")
	s.choose(chip, "website")
	if call := s.sent(); !strings.Contains(call, `"place":true`) || !strings.Contains(call, `"project":{"id":"p-site","name":"website"}`) {
		t.Fatalf("moving it sent %s", call)
	}
	s.has(tx.FlowPlaceOnly("website"))
	if all := s.ctl.everywhere(); !slices.ContainsFunc(all, func(t agentchat.FlowTemplateEntry) bool { return t.ID == flow.BuiltInDevelopment }) {
		t.Fatal("Kong's is not back for the other projects")
	}
}

// The chip gives a project its own version of one of Kong's before anything is
// changed in it, and leads to the one that is there.
func TestAProjectIsGivenItsOwnVersion(t *testing.T) {
	a := newFakeApp()
	s := showPage(t, a, 1280, 800)
	h := a.homes[devRemote]
	kongs := tx.FlowScopeTitle() + ": " + tx.FlowListAll()
	s.choose(kongs, "website")
	call := s.sent()
	if !strings.Contains(call, `"base":"`+flow.BuiltInDevelopment+`"`) || !strings.Contains(call, `"project":{"id":"p-site","name":"website"}`) {
		t.Fatalf("making the version sent %s", call)
	}
	own := s.own()
	if s.ctl.at.template != own.ID {
		t.Fatalf("the page shows %+v", s.ctl.at)
	}
	s.has(tx.FlowDiffSame(), tx.FlowPlaceOnly("website"))
	s.shot("project-version-new")
	// It starts in that project.
	if s.press(tx.FlowStart()); a.box.project != "p-site" || a.picked.ID != flow.BuiltInDevelopment {
		t.Errorf("Start opened %+v in %+v", a.picked, a.box)
	}
	s.ctl.ShowWorkflow(devRemote, flow.BuiltInDevelopment)
	s.settle()
	s.has(tx.FlowListAll())
	s.menuLines(kongs)
	s.has(tx.FlowScopeHas())
	s.choose(kongs, "website")
	if len(a.takeCalls()) != 0 || s.ctl.at.template != own.ID {
		t.Fatalf("the project has a version, and the page shows %+v", s.ctl.at)
	}

	// Its page starts Kong's in its project, whose computer runs the version there.
	s.begin("Ship the new page")
	if call := s.sent(); !strings.Contains(call, `"template":"`+flow.BuiltInDevelopment+`"`) || !strings.Contains(call, `"project_id":"p-site"`) {
		t.Fatalf("the start sent %s", call)
	}
	// What a message can start is not listed twice.
	for _, offered := range s.ctl.offered(devRemote, false) {
		if offered.Base != "" {
			t.Fatalf("a project's version is offered to start from: %s", offered.ID)
		}
	}

	// A copy of it is a Workflow of the project's that stands in for none.
	s.ctl.ShowWorkflow(devRemote, own.ID)
	s.settle()
	s.choose(tx.FlowMore(), tx.FlowCopy())
	a.takeCalls()
	if len(h.own) != 2 || h.own[1].Base != "" || h.own[1].Project == nil || h.own[1].Project.ID != "p-site" {
		t.Fatalf("the copy: %+v", h.own)
	}
}

// Beside an open panel a canvas can be too small for the question: it goes over
// the panel then, whole, and the panel begins under it.
func TestTheQuestionWhereAChangeCountsHasRoomBesideAPanel(t *testing.T) {
	for _, w := range []int{800, 900, 1280} {
		s := showPage(t, newFakeApp(), w, 800)
		s.edit("review", toolSwitch)
		if s.ctl.board.sel == "" {
			s.pressNode("review")
		}
		s.settle()
		bar, panel := s.box(tx.FlowPlaceAsk(tx.FlowDiffOff(tx.FlowWordReview()))), s.box(tx.FlowWordReview())
		canvas := s.canvas()
		for _, name := range []string{tx.FlowPlaceOnly("Kong"), tx.FlowListAll(), tx.FlowUndo()} {
			inside := false
			for _, n := range s.AccessAll() {
				if r := n.Bounds; n.Name == name && n.Role == ui.RoleButton && r.X >= bar.X && r.X+r.W <= bar.X+bar.W && r.Y >= bar.Y && r.Y+r.H <= bar.Y+bar.H {
					inside = true
				}
			}
			if !inside {
				t.Errorf("%v wide, %q is not inside the question at %v", w, name, bar)
			}
		}
		if bar.X < canvas.X || bar.X+bar.W > canvas.X+canvas.W || bar.X+bar.W > panel.X && bar.Y+bar.H > panel.Y {
			t.Errorf("%v wide, the question at %v meets the panel at %v on the canvas at %v", w, bar, panel, canvas)
		}
		s.shot(fmt.Sprintf("place-panel-%v", w))
	}
}

// What a model says of its change stands in the question. When that takes more
// than two lines beside the answers, they go under it, and the question is read
// to its end.
func TestALongQuestionHasItsAnswersUnderIt(t *testing.T) {
	a := newModelApp()
	s := showPage(t, a, 1190, 820)
	s.ctl.ShowWorkflow(devRemote, flow.BuiltInDevelopment)
	s.settle()
	s.pressNode("build")
	n := s.ctl.board.node("build").FlowNode.Clone()
	n.Work = "Write the tests, then the code."
	said := "Which way now comes right after Check: when more than three files changed, Review and Look run side by side, and otherwise the run goes straight to You accept."
	a.answers(t, said, changed(n))
	s.tell(tx.FlowSayNode(), "tests first")
	s.ctl.board.sel = ""
	s.settle()
	ask := s.box(tx.FlowPlaceAsk(s.ctl.board.ed.what))
	for _, name := range []string{tx.FlowPlaceOnly("Kong"), tx.FlowListAll(), tx.FlowUndo()} {
		if at := s.box(name); at.Y < ask.Y+40 || at.Y+at.H > ask.Y+ask.H {
			t.Errorf("%q lies at %v, beside the words of %v", name, at, ask)
		}
	}
	s.shot("place-long")
}

// box is where what goes by a name lies: the largest one with it.
func (s *screen) box(name string) (at ui.Rect) {
	s.t.Helper()
	for _, n := range s.AccessAll() {
		if n.Name == name && n.Bounds.W*n.Bounds.H > at.W*at.H {
			at = n.Bounds
		}
	}
	if at.W == 0 {
		s.t.Fatalf("nothing is named %q: %q", name, s.Texts())
	}
	return at
}
