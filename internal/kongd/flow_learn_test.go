//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// TestAWorkflowLearnsFromItsRuns runs one of Kong's Workflows three times in
// a project on a whole server, each time without the acceptance and with a
// node more. From the third run on the app and agents are told how many runs
// did the same. A no is remembered, from the app and from a chat in the
// person's words; a yes gives the project its own version of the Workflow,
// which the next run there begins as (docs/specs/workflows.md 4.2, 4.4).
func TestAWorkflowLearnsFromItsRuns(t *testing.T) {
	b := newFlowBench(t)
	var created struct {
		Session agentproto.Session `json:"session"`
	}
	callInto(t, b.ctx, b.hs.rpc, "agent.session.create", map[string]any{"project_id": b.projectID, "engine": agentproto.EngineFake, "title": "Chat"}, &created)
	chat := created.Session
	callInto(t, b.ctx, b.hs.rpc, "agent.turn.start", map[string]any{
		"session_id": chat.ID, "skip_translation": true,
		"prompt": "Do not ask me about the acceptance again. Give this project its own Development. Run a small fix on the typo.",
	}, nil)
	eventually(t, "the chat's turn to settle", func() bool { return !b.hs.agent.HasActiveTurn(chat.ID) })
	b.hs.engine.setHold(true)
	b.seen = b.turns()

	var got agentproto.FlowOutput
	begin := func(n int) agentproto.Flow {
		t.Helper()
		got = agentproto.FlowOutput{}
		callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin", agentproto.FlowBegin{
			Change: fmt.Sprintf("begin-%d", n), Template: flow.BuiltInSmallFix, Name: fmt.Sprintf("Fix %d", n), Wanted: "Fix the typo.",
			ProjectID: b.projectID, Folder: agentproto.FlowFolderProject,
		}, &got)
		return got.Flow
	}
	fit := func(id string) agentproto.Flow {
		t.Helper()
		tidy := agentproto.FlowNode{Kind: agentproto.FlowNodeAgent, Name: "Tidy", Work: "Tidy the file up."}
		got = agentproto.FlowOutput{}
		callInto(t, b.ctx, b.hs.rpc, "agent.flow.act", agentproto.FlowAct{Flow: id, Change: "fit-" + id, Do: agentproto.FlowDoChange, Text: "A one-word fix.", Ops: []agentproto.FlowOp{
			{Op: agentproto.FlowOpOff, ID: "accept"},
			{Op: agentproto.FlowOpAdd, Node: &tidy},
			{Op: agentproto.FlowOpUnwire, ID: "build-ok-check"},
			{Op: agentproto.FlowOpWire, Wire: &agentproto.FlowWire{From: "build", Exit: agentproto.FlowExitOK, To: "#1"}},
			{Op: agentproto.FlowOpWire, Wire: &agentproto.FlowWire{From: "#1", Exit: agentproto.FlowExitOK, To: "check"}},
		}}, &got)
		return got.Flow
	}
	get := func(id string) agentproto.Flow {
		t.Helper()
		got = agentproto.FlowOutput{}
		callInto(t, b.ctx, b.hs.rpc, "agent.flow.get", agentproto.FlowGetInput{ID: id}, &got)
		return got.Flow
	}
	// offered is what a run shows of its differences, with how many runs
	// did the same where that is offered.
	offered := func(f agentproto.Flow) string {
		out := fitsOf(f)
		for _, fit := range f.Fits {
			out += fmt.Sprintf(" %d", fit.Runs)
		}
		return out
	}

	one, two := begin(1).ID, begin(2).ID
	fit(one)
	if f := fit(two); offered(f) != "accept:out n1:added 0 0" {
		t.Fatalf("with two runs: %s", offered(f))
	}
	three := begin(3).ID
	if f := fit(three); offered(f) != "accept:out n1:added 3 3" {
		t.Fatalf("with three runs: %s", offered(f))
	}
	if f := get(one); offered(f) != "accept:out n1:added 3 3" {
		t.Fatalf("the first run, read again: %s", offered(f))
	}
	// A chat that reads the run is told, to tell the person.
	var read struct {
		Differs []struct {
			Node string
			Runs int
		} `json:"differs_from_workflow"`
	}
	seen := b.must(chat.ID, map[string]any{"action": "read", "run": three})
	if err := json.Unmarshal([]byte(seen.raw), &read); err != nil || len(read.Differs) != 2 || read.Differs[0].Runs != 3 || read.Differs[1].Runs != 3 {
		t.Fatalf("the tool says how many runs did it: %v\n%s", err, seen.raw)
	}

	// No, from the app: nobody is asked about the node again.
	got = agentproto.FlowOutput{}
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.template.decline", agentproto.FlowTakeInput{Flow: three, Node: "n1"}, &got)
	if offered(got.Flow) != "accept:out n1:added 3 0" {
		t.Fatalf("after the no: %s", offered(got.Flow))
	}
	if f := get(one); offered(f) != "accept:out n1:added 3 0" {
		t.Fatalf("after the no, the first run: %s", offered(f))
	}
	// No, from a chat: in the person's words only, and not by a node.
	no := map[string]any{"action": "decline", "run": two, "node": "you accept"}
	b.refused(chat.ID, "only the person can", no)
	no["said"] = "Do not ask me about the acceptance again"
	b.refused(b.working(one, "build", 1), "does a node of a run", no)
	if out := b.must(chat.ID, no); strings.Contains(out.raw, `"runs"`) {
		t.Fatalf("after the chat's no: %s", out.raw)
	}
	if f := get(three); offered(f) != "accept:out n1:added 0 0" {
		t.Fatalf("after both were declined: %s", offered(f))
	}
	no["node"] = "Build"
	b.refused(chat.ID, "differs_from_workflow", no)

	// What was declined is still taken by hand. Kong's Workflow stays as it
	// is: the project gets its own version, first as Kong has it.
	var taken agentproto.FlowTemplateOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.template.take", agentproto.FlowTakeInput{Flow: three, Node: "accept"}, &taken)
	own := taken.Template
	if n, _ := own.Drawing.Node("accept"); !n.Off || own.BuiltIn || own.Base != flow.BuiltInSmallFix || own.Project == nil || own.Project.ID != b.projectID || own.Project.Name != "Game" ||
		own.Version != 2 || own.Changed != "From a run: left out You accept." {
		t.Fatalf("the project's version: %+v", own)
	}
	if kongs, _ := b.hs.agent.Flows().Template(flow.BuiltInSmallFix, 0); !kongs.BuiltIn || slices.ContainsFunc(kongs.Drawing.Nodes, func(n agentproto.FlowNode) bool { return n.Off }) {
		t.Fatal("Kong's Workflow changed")
	}
	for _, id := range []string{one, two, three} {
		if f := get(id); offered(f) != "accept:out+ n1:added 0 0" {
			t.Fatalf("after the yes, %s: %s", id, offered(f))
		}
	}
	var shelf agentproto.FlowShelfOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.shelf", struct{}{}, &shelf)
	if i := slices.IndexFunc(shelf.Templates, func(t agentproto.FlowTemplate) bool { return t.ID == own.ID }); i < 0 || shelf.Templates[i].Project.Name != "Game" || shelf.Templates[i].Base != flow.BuiltInSmallFix {
		t.Fatalf("the list has the project's version: %d", i)
	}
	found := b.must(chat.ID, map[string]any{"action": "find", "query": "small fix"})
	if !strings.Contains(found.raw, `"project":"Game","version_of":"`+flow.BuiltInSmallFix+`"`) {
		t.Fatalf("the tool lists the project's version: %s", found.raw)
	}

	// The next run in the project begins as its own version, from the app
	// and from a chat that names the Workflow as the person does.
	if f := begin(4); f.Template != own.ID || f.Version != 2 || len(f.Fits) != 0 {
		t.Fatalf("the next run began as %s v%d, %s", f.Template, f.Version, fitsOf(f))
	} else if n, _ := f.Drawing.Node("accept"); !n.Off {
		t.Fatal("the next run asks for the acceptance")
	}
	started := b.must(chat.ID, map[string]any{"action": "start", "workflow": "Small fix", "wanted": "Fix the typo.", "said": "Run a small fix on the typo"})
	if f := get(started.Run); f.Template != own.ID {
		t.Fatalf("the chat's run began as %s", f.Template)
	}
	// By its name the Workflow is still Kong's.
	if out := b.must(chat.ID, map[string]any{"action": "read", "workflow": "small fix"}); !strings.Contains(out.raw, `"workflow":"`+flow.BuiltInSmallFix+`"`) {
		t.Fatalf("read by name: %s", out.raw)
	}

	// A chat gives the project its own version of another Workflow, in the
	// person's words; asked again, it is that version's next.
	give := map[string]any{"action": "save_template", "workflow": "Development", "project_id": b.projectID}
	b.refused(chat.ID, "only the person can", give)
	give["said"] = "Give this project its own Development"
	first := b.must(chat.ID, give)
	var saved struct {
		Workflow, Project, Changed string
		VersionOf                  string `json:"version_of"`
		Version                    int
	}
	if err := json.Unmarshal([]byte(first.raw), &saved); err != nil || saved.Project != "Game" || saved.VersionOf != flow.BuiltInDevelopment || saved.Version != 1 || saved.Changed != agentproto.FlowChangedForProject {
		t.Fatalf("the project's Development: %v\n%s", err, first.raw)
	}
	dev := saved.Workflow
	give["about"] = "For Game."
	second := b.must(chat.ID, give)
	if err := json.Unmarshal([]byte(second.raw), &saved); err != nil || saved.Workflow != dev || saved.Version != 2 {
		t.Fatalf("asked again: %v\n%s", err, second.raw)
	}
	give["project_id"] = "nowhere"
	b.refused(chat.ID, "no project", give)
	// One project's version is not made another's.
	var added struct {
		Project agentproto.Project `json:"project"`
	}
	callInto(t, b.ctx, b.hs.rpc, "agent.project.add", map[string]any{"name": "Site", "root_path": t.TempDir()}, &added)
	give["workflow"], give["project_id"] = dev, added.Project.ID
	b.refused(chat.ID, "belongs to another project", give)

	// One of Kong's gets a version for every project, and by its name the
	// Workflow is still Kong's. The version of a project counts everywhere once
	// the person says so.
	all := map[string]any{"action": "save_template", "workflow": "Research", "about": "Mine.", "everywhere": true, "said": "Give this project its own Development"}
	if err := json.Unmarshal([]byte(b.must(chat.ID, all).raw), &saved); err != nil || saved.VersionOf != flow.BuiltInResearch || saved.Project != "" && saved.Project != "Game" || saved.Version != 1 {
		t.Fatalf("Research for every project: %v, %+v", err, saved)
	}
	research := saved.Workflow
	if err := json.Unmarshal([]byte(b.must(chat.ID, all).raw), &saved); err != nil || saved.Workflow != research || saved.Version != 2 {
		t.Fatalf("Research once more: %v, %+v", err, saved)
	}
	started = b.must(chat.ID, map[string]any{"action": "start", "workflow": "Research", "wanted": "Look into it.", "said": "Run a small fix on the typo"})
	if f := get(started.Run); f.Template != research {
		t.Fatalf("Research began as %s", f.Template)
	}
	all["workflow"] = dev
	if err := json.Unmarshal([]byte(b.must(chat.ID, all).raw), &saved); err != nil || saved.Workflow != dev || saved.Changed != agentproto.FlowChangedForAll {
		t.Fatalf("the project's Development for every project: %v, %+v", err, saved)
	}
	all["project_id"] = b.projectID
	b.refused(chat.ID, "without project_id", all)
}
