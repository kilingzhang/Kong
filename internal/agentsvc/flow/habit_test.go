//go:build !ios && !android

package flow

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// habits is a bench with what the tests of learning do over and over.
type habits struct {
	*bench
	n int
}

// begin starts a run of a Workflow, in a project or in none.
func (h *habits) begin(tpl agentproto.FlowTemplate, project string) string {
	h.t.Helper()
	h.n++
	start := agentproto.FlowStart{Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Name: tpl.Name, Template: tpl.ID, Version: tpl.Version, Drawing: tpl.Drawing}
	if project != "" {
		start.Project = &agentproto.IssueProject{ID: project}
	}
	f, err := h.m.Start(fmt.Sprintf("start-%d", h.n), you, nil, start)
	if err != nil {
		h.t.Fatalf("start: %v", err)
	}
	return f.ID
}

func (h *habits) change(id string, ops ...agentproto.FlowOp) agentproto.Flow {
	h.t.Helper()
	f, _, err := h.m.Do(id, "", planner, func(s *State) ([]agentproto.FlowRecord, error) {
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{Ops: NameOps(s.Drawing(), ops), Why: "This work needs it."}}}, nil
	})
	if err != nil {
		h.t.Fatalf("change %s: %v", id, err)
	}
	return f
}

// lint puts a node between Build and Check, under a name.
func (h *habits) lint(id, name string) agentproto.Flow {
	h.t.Helper()
	return h.lintAfter(id, name, "build")
}

// lintAfter puts the node between another one and Check.
func (h *habits) lintAfter(id, name, after string) agentproto.Flow {
	h.t.Helper()
	f, err := h.m.Flow(id)
	if err != nil {
		h.t.Fatalf("read %s: %v", id, err)
	}
	i := slices.IndexFunc(f.Drawing.Wires, func(w agentproto.FlowWire) bool {
		return w.From == after && w.Exit == agentproto.FlowExitOK && w.To == "check"
	})
	if i < 0 {
		h.t.Fatalf("%s does not lead to Check", after)
	}
	node := agentproto.FlowNode{Kind: agentproto.FlowNodeAgent, Name: name, Work: "Run the linter and fix what it finds."}
	return h.change(id, agentproto.FlowOp{Op: agentproto.FlowOpAdd, Node: &node},
		agentproto.FlowOp{Op: agentproto.FlowOpUnwire, ID: f.Drawing.Wires[i].ID}, wire(after, agentproto.FlowExitOK, "#1"), wire("#1", agentproto.FlowExitOK, "check"))
}

// said is what a run shows of its differences: node:how, "+" where the
// Workflow has it, and how many runs did the same where that is offered.
func (h *habits) said(id string) string {
	h.t.Helper()
	f, err := h.m.Flow(id)
	if err != nil {
		h.t.Fatalf("read %s: %v", id, err)
	}
	var out []string
	for _, fit := range f.Fits {
		text := fit.Node + ":" + fit.How
		if fit.Kept {
			text += "+"
		}
		if fit.Runs != 0 {
			text += fmt.Sprintf(" x%d", fit.Runs)
		}
		out = append(out, text)
	}
	return strings.Join(out, ", ")
}

func (h *habits) want(id, want, when string) {
	h.t.Helper()
	if got := h.said(id); got != want {
		h.t.Fatalf("%s the run shows %q, want %q", when, got, want)
	}
}

func ownSmallFix(t *testing.T, b *bench) agentproto.FlowTemplate {
	t.Helper()
	small, _ := b.m.Template(BuiltInSmallFix, 0)
	small.Name = "Hotfix"
	own, err := b.m.SaveTemplate(small, "Made my own.")
	if err != nil {
		t.Fatal(err)
	}
	return own
}

// A change that three runs of a Workflow made in the same way is offered to
// the Workflow: every run that made it says how many did. A no is
// remembered, also over a restart, and the change can still be taken.
func TestAChangeThreeRunsMadeIsOfferedOnce(t *testing.T) {
	h := &habits{bench: newBench(t)}
	own := ownSmallFix(t, h.bench)
	off := agentproto.FlowOp{Op: agentproto.FlowOpOff, ID: "accept"}

	one, two := h.begin(own, ""), h.begin(own, "p1")
	h.lint(one, "Lint")
	h.lint(two, "  lint ")
	h.want(two, "n1:added", "With two runs that did it")
	// A run that did something else, and one that put in a node under
	// another name, do not count.
	h.change(h.begin(own, ""), off)
	other := h.begin(own, "")
	h.lint(other, "Format")
	h.want(two, "n1:added", "With a run that did something else")
	// Neither do the runs of another Workflow that did the same.
	small, _ := h.m.Template(BuiltInSmallFix, 0)
	small.Name = "Patch"
	patch, err := h.m.SaveTemplate(small, "Made another.")
	if err != nil {
		t.Fatal(err)
	}
	h.lint(h.begin(patch, ""), "Lint")
	h.lint(h.begin(patch, ""), "Lint")
	h.want(two, "n1:added", "With runs of another Workflow that did it")

	// The third says so, and so do the first two when they are read again:
	// the runs of a Workflow of the user's own count in whichever project.
	three := h.begin(own, "p2")
	h.change(three, off)
	h.want(three, "accept:out", "Before the third did it")
	h.lint(three, "Lint")
	h.want(three, "accept:out, n1:added x3", "After the third did it")
	h.want(one, "n1:added x3", "After the third did it, the first")
	h.want(other, "n1:added", "The run with another node")
	// A run counts once, however often it did it.
	four := h.begin(own, "")
	h.lint(four, "Lint")
	h.lintAfter(four, "Lint", "n1")
	h.want(four, "n1:added x4, n2:added x4", "With the node twice in one run")
	h.want(three, "accept:out, n1:added x4", "With a fourth run")

	// No: nobody is asked again, now or after a restart, nor by the next run
	// that does it. The other change is not touched by that.
	told := h.shelf
	if f, err := h.m.Decline(three, "n1"); err != nil || len(f.Fits) != 2 || f.Fits[1].Runs != 0 {
		t.Fatalf("the no: %+v, %v", f.Fits, err)
	}
	// The other runs that showed the offer are read again for it.
	if h.shelf != told+1 {
		t.Fatalf("the no was told %d times", h.shelf-told)
	}
	if _, err := h.m.Decline(three, "build"); !errors.Is(err, ErrRefused) {
		t.Fatalf("a no to a node the run did not change: %v", err)
	}
	h.open()
	for _, id := range []string{one, two, three} {
		if got := h.said(id); strings.Contains(got, "x") {
			t.Fatalf("after the no %s still says %q", id, got)
		}
	}
	five := h.begin(own, "")
	h.lint(five, "Lint")
	h.want(five, "n1:added", "The next run after the no")
	h.change(five, off)
	h.change(one, off)
	h.want(five, "accept:out x4, n1:added", "The other change, which four runs made by now")

	// The change that was declined is still taken by hand, and what the
	// Workflow has is offered no longer.
	if _, err := h.m.Take(five, "accept"); err != nil {
		t.Fatal(err)
	}
	h.want(five, "accept:out+, n1:added", "After the change was taken")
	h.want(three, "accept:out+, n1:added", "After the change was taken, another run that made it")
	if _, err := h.m.Take(five, "n1"); err != nil {
		t.Fatalf("taking what was declined: %v", err)
	}
	h.want(five, "accept:out+, n1:added+", "After the declined change was taken by hand")
}

// Only the newest runs of a Workflow are looked at: what was done long ago
// and not since is no habit.
func TestOldRunsDoNotMakeAHabit(t *testing.T) {
	h := &habits{bench: newBench(t)}
	own := ownSmallFix(t, h.bench)
	h.lint(h.begin(own, ""), "Lint")
	h.lint(h.begin(own, ""), "Lint")
	// Ten runs are looked at: this one and the nine before it. Eight that
	// did nothing leave room for one of the two.
	var plain []string
	for range 8 {
		plain = append(plain, h.begin(own, ""))
	}
	last := h.begin(own, "")
	h.lint(last, "Lint")
	h.want(last, "n1:added", "With one of the two out of sight")
	// One of the eight does it too: that is three among the ten.
	h.lint(plain[0], "Lint")
	h.want(last, "n1:added x3", "With three among the newest")
	// One run more, and the older one is out of sight for it as well.
	next := h.begin(own, "")
	h.lint(next, "Lint")
	h.want(next, "n1:added x3", "The next run, with the last and one of the eight")
	for range 8 {
		h.begin(own, "")
	}
	far := h.begin(own, "")
	h.lint(far, "Lint")
	h.want(far, "n1:added", "A run long after")
}

// A Workflow that comes with Kong is not changed. What its runs in one
// project did goes to that project's own version, which is made when it
// first takes a change; other projects count for themselves, and a run
// without a project has nowhere to put it.
func TestWhatKongsWorkflowLearnsGoesToTheProject(t *testing.T) {
	h := &habits{bench: newBench(t)}
	h.projects = map[string]string{"p-kong": "Kong"}
	small, _ := h.m.Template(BuiltInSmallFix, 0)
	off := agentproto.FlowOp{Op: agentproto.FlowOpOff, ID: "accept"}
	var kong, site []string
	for range 3 {
		kong = append(kong, h.begin(small, "p-kong"))
		h.change(kong[len(kong)-1], off)
	}
	for range 2 {
		site = append(site, h.begin(small, "p-site"))
		h.change(site[len(site)-1], off)
	}
	loose := h.begin(small, "")
	h.change(loose, off)
	h.want(kong[2], "accept:out x3", "The third run in the project")
	h.want(kong[0], "accept:out x3", "The first run in the project")
	h.want(site[1], "accept:out", "The second run in another project")
	h.want(loose, "accept:out", "A run without a project")
	if _, err := h.m.Take(loose, "accept"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "keep the run as a Workflow") {
		t.Fatalf("taking from a run without a project: %v", err)
	}
	if _, err := h.m.Decline(loose, "accept"); !errors.Is(err, ErrRefused) {
		t.Fatalf("a no from a run without a project: %v", err)
	}

	// Yes: the project gets its own version, first as Kong has the
	// Workflow, then with the change.
	taken, err := h.m.Take(kong[2], "accept")
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := taken.Drawing.Node("accept"); !n.Off || taken.Base != BuiltInSmallFix || taken.Project == nil || taken.Project.ID != "p-kong" || taken.Project.Name != "Kong" || taken.Version != 2 ||
		taken.Changed != "From a run: left out You accept." || taken.Name != small.Name || taken.BuiltIn {
		t.Fatalf("the project's version: %+v", taken)
	}
	versions, _ := h.m.TemplateVersions(taken.ID)
	if len(versions) != 2 || versions[1].Changed != agentproto.FlowChangedForProject || len(Fit(small.Drawing, versions[1].Drawing)) != 0 {
		t.Fatalf("its versions: %d, first %q", len(versions), versions[1].Changed)
	}
	if kept, _ := h.m.Template(BuiltInSmallFix, 0); len(Fit(small.Drawing, kept.Drawing)) != 0 {
		t.Fatal("Kong's own Workflow changed")
	}
	if got, _ := h.m.ForProject(BuiltInSmallFix, &agentproto.IssueProject{ID: "p-kong"}); got.ID != taken.ID {
		t.Fatalf("the project runs %s", got.ID)
	}
	// The project is called what it is called now, wherever the Workflow
	// is handed out.
	h.projects["p-kong"] = "Kong 2"
	listed := h.m.Templates()
	if i := slices.IndexFunc(listed, func(t agentproto.FlowTemplate) bool { return t.ID == taken.ID }); i < 0 || listed[i].Project.Name != "Kong 2" {
		t.Fatalf("the list names the project wrongly: %d", i)
	}
	if got, _ := h.m.Template(taken.ID, 1); got.Project == nil || got.Project.Name != "Kong 2" {
		t.Fatalf("an earlier version names the project %+v", got.Project)
	}
	for _, id := range kong {
		h.want(id, "accept:out+", "After the yes, a run of the project")
	}
	h.want(site[1], "accept:out", "After the yes, a run of another project")
	// The next change of a run that began as Kong's goes to the same version.
	h.lint(kong[0], "Lint")
	if again, err := h.m.Take(kong[0], "n1"); err != nil || again.ID != taken.ID || again.Version != 3 {
		t.Fatalf("the next change: %s v%d, %v", again.ID, again.Version, err)
	}

	// The other project gets to three and says no: only for itself.
	site = append(site, h.begin(small, "p-site"))
	h.change(site[2], off)
	h.want(site[2], "accept:out x3", "The third run in the other project")
	if _, err := h.m.Decline(site[2], "accept"); err != nil {
		t.Fatal(err)
	}
	h.open()
	h.want(site[0], "accept:out", "After the no")
	app := []string{h.begin(small, "p-app"), h.begin(small, "p-app"), h.begin(small, "p-app")}
	for _, id := range app {
		h.change(id, off)
	}
	h.want(app[2], "accept:out x3", "A third project")
}
