//go:build !ios && !android

package workflow

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// cases writes the cases of a trial as "run round: gives (was)", "now" for
// what the run knows now.
func cases(tried agentproto.FlowTried, names map[string]string) []string {
	var out []string
	for _, c := range tried.Cases {
		line := fmt.Sprintf("%s round %d: %s", names[c.Flow], c.Round, c.Gives)
		if c.Now {
			line = fmt.Sprintf("%s now: %s", names[c.Flow], c.Gives)
		}
		if c.Err != "" {
			line += "!! " + c.Err
		}
		if c.Was != "" {
			line += " (was " + c.Was + ")"
		}
		out = append(out, line)
	}
	return out
}

// A rule is tried on what earlier decisions at its node were handed: the
// records keep that, so the trial needs no folder and shows beside each what
// was decided then (docs/specs/workflows.md 3.6).
func TestARuleIsTriedOnWhatWasDecidedBefore(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	rule := &agentproto.FlowCondition{Kind: agentproto.FlowFactRule, Words: "As the files say.", Rule: `files.some((f) => f.endsWith(".swift")) ? "ui" : "plain"`}
	tpl, err := b.fl.SaveTemplate(agentproto.FlowTemplate{Name: "Sorted", Drawing: agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "build", Kind: agentproto.FlowNodeAgent, Name: "Build", Work: "Build it."},
			{ID: "kind", Kind: agentproto.FlowNodeBranch, Name: "What changed", Rule: rule, Exits: []agentproto.FlowExit{{ID: "ui", Name: "Interface"}, {ID: "plain", Name: "The rest"}}},
			{ID: "ui", Kind: agentproto.FlowNodeEnd, Name: "Interface"},
			{ID: "plain", Kind: agentproto.FlowNodeEnd, Name: "The rest"},
		},
		Wires: []agentproto.FlowWire{
			{ID: "a", From: "start", Exit: yes, To: "build"},
			{ID: "b", From: "build", Exit: yes, To: "kind"},
			{ID: "c", From: "kind", Exit: "ui", To: "ui"},
			{ID: "d", From: "kind", Exit: "plain", To: "plain"},
		},
	}}, "")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	run := func(name string, changed ...string) agentproto.Flow {
		t.Helper()
		b.changed = changed
		f, err := b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{
			Change: "begin-" + name, Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Template: tpl.ID, Name: name, Wanted: "Something.", ProjectID: "p1",
		})
		if err != nil {
			t.Fatal(err)
		}
		names[f.ID] = name
		return b.waitOn(f.ID, over)
	}
	first := run("first", "ui/Screen.swift", "README.md")
	second := run("second", "README.md")
	if first.EndName != "Interface" || second.EndName != "The rest" {
		t.Fatalf("the runs ended at %q and %q", first.EndName, second.EndName)
	}
	// What a rule was handed stays in the records and is not sent along with
	// the run.
	for _, v := range second.Visits {
		for _, f := range v.Facts {
			if f.Input != "" {
				t.Fatalf("the run carries what a rule was handed: %s", f.Input)
			}
		}
	}

	try := func(in agentproto.FlowTry) []string {
		t.Helper()
		tried, err := b.m.Try(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		return cases(tried, names)
	}
	// Another rule, at the same place: over what the second run knows now,
	// and over what each run decided on, newest first.
	got := try(agentproto.FlowTry{Flow: second.ID, Node: "kind", Cond: agentproto.FlowCondRule, Rule: `files.length > 1 ? "ui" : "plain"`})
	want := []string{`second now: "plain"`, `second round 1: "plain" (was plain)`, `first round 1: "ui" (was ui)`}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("the trial shows\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// One that would have decided otherwise shows it.
	got = try(agentproto.FlowTry{Template: tpl.ID, Node: "kind", Cond: agentproto.FlowCondRule, Rule: `files.includes("README.md") ? "plain" : "ui"`})
	want = []string{`second round 1: "plain" (was plain)`, `first round 1: "plain" (was ui)`}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("on the runs of the Workflow the trial shows\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// A rule that cannot be worked out says why, case by case.
	got = try(agentproto.FlowTry{Template: tpl.ID, Node: "kind", Cond: agentproto.FlowCondRule, Rule: `nothing.here`})
	if len(got) != 2 || !strings.Contains(got[0], "!! ") || !strings.Contains(got[0], "nothing") {
		t.Fatalf("a rule that cannot be worked out: %v", got)
	}
	// At another place of the node nothing was decided: the rule is tried on
	// what the node's rule was handed, and no earlier decision is beside it.
	got = try(agentproto.FlowTry{Template: tpl.ID, Node: "kind", Cond: agentproto.FlowCondNeeded, Rule: `round === 1`})
	want = []string{`second round 1: true`, `first round 1: true`}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("at another place the trial shows %v", got)
	}
	// A node no rule was decided at has only what the run knows now.
	got = try(agentproto.FlowTry{Flow: first.ID, Node: "build", Rule: `nodes.build.text`})
	if len(got) != 1 || got[0] != `first now: "Did build."` {
		t.Fatalf("at a node without decisions: %v", got)
	}
	for _, in := range []agentproto.FlowTry{{Node: "kind", Rule: "1"}, {Flow: second.ID, Rule: "1"}, {Flow: "flow_none", Node: "kind", Rule: "1"}} {
		if _, err := b.m.Try(context.Background(), in); err == nil {
			t.Errorf("the trial %+v was taken", in)
		}
	}
}

// A script is tried once in the folder of a run. What stays in the folder is
// done; what reaches further or waits is left out and marked; and the run
// keeps nothing of it (docs/specs/workflows.md 3.6).
func TestAScriptIsTriedInTheFolderOfARun(t *testing.T) {
	b := newBench(t)
	b.folder = t.TempDir()
	b.commands = func(command string) ShellResult {
		return ShellResult{OK: true, Output: "v1.4.2\n", DurationMs: 3}
	}
	d := glued(code(`await kong.ask("Go on?"); return 1;`, agentproto.FlowGrants{}))
	f, err := b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{
		Change: "trial-run", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, ID: "issue_7", Title: "Release 1.4.2"},
		Drawing: &d, Name: "Release", Wanted: "Release it.", ProjectID: "p1",
	})
	if err != nil {
		t.Fatal(err)
	}
	f = b.waitOn(f.ID, func(f agentproto.Flow) bool { return f.State == agentproto.FlowWaiting })
	before, err := b.fl.Records(f.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.ran = nil
	b.mu.Unlock()

	grants := agentproto.FlowGrants{Commands: []string{"git describe *", "deploy"}, Files: true, Tell: true, Task: true, Sessions: []string{"this"}, Addresses: []string{"api.example.com"}}
	tried, err := b.m.Try(context.Background(), agentproto.FlowTry{Flow: f.ID, Node: "glue", Script: &agentproto.FlowScript{Grants: grants, Code: `
		const tag = await kong.run("git describe --tags");
		await kong.files.write("out/tag.txt", tag.output);
		const when = await kong.ask("Ship " + flow.wanted, ["now", "later"]);
		await kong.tell("Shipping " + when.answer + ".");
		await kong.wait(3600000);
		const notes = await kong.agent("Write the notes.");
		const out = await kong.run("deploy", { once: true });
		const sent = await kong.fetch("https://api.example.com/hook", { method: "POST", body: "x" });
		const task = await kong.task({ comment: "Shipped." });
		console.log("left", notes.done, out.ok, sent.ok);
		return { exit: when.answer === "now" ? "" : "no", text: tag.output.trim(), results: { title: task.title } };
	`}})
	if err != nil {
		t.Fatal(err)
	}
	if tried.Failed != "" || tried.Exit != "" || tried.Text != "v1.4.2" || tried.Results["title"] != "Release 1.4.2" || tried.Log != "left true true true\n" {
		t.Fatalf("the trial left %+v", tried)
	}
	var calls []string
	for _, s := range tried.Steps {
		word := s.Call
		if s.Left {
			word += "(left out)"
		}
		if !s.Ended || s.Done == 0 {
			word += "(open)"
		}
		calls = append(calls, word)
	}
	want := "run files.write ask(left out) tell(left out) wait(left out) agent(left out) run(left out) fetch(left out) task(left out)"
	if strings.Join(calls, " ") != want {
		t.Fatalf("the calls of the trial:\n%s\nwant\n%s", strings.Join(calls, " "), want)
	}
	// What stays in the folder was done.
	if got, _ := os.ReadFile(filepath.Join(b.folder, "out", "tag.txt")); string(got) != "v1.4.2\n" {
		t.Fatalf("the file the trial wrote holds %q", got)
	}
	// Nothing reached further, and the run keeps nothing of the trial.
	b.mu.Lock()
	ran, made, told, comments, fetched := fmt.Sprint(b.ran), len(b.made), len(b.told), len(b.comments), len(b.fetched)
	b.mu.Unlock()
	if ran != "[git describe --tags]" || made != 0 || told != 0 || comments != 0 || fetched != 0 {
		t.Fatalf("the trial ran %s, started %d sessions, told %d, wrote %d comments, sent %d requests", ran, made, told, comments, fetched)
	}
	after, err := b.fl.Records(f.ID, 0)
	if err != nil || len(after) != len(before) {
		t.Fatalf("the run has %d records after the trial, %d before: %v", len(after), len(before), err)
	}

	script := func(code string, grants agentproto.FlowGrants) agentproto.FlowTried {
		t.Helper()
		tried, err := b.m.Try(context.Background(), agentproto.FlowTry{Flow: f.ID, Node: "glue", Script: &agentproto.FlowScript{Code: code, Grants: grants}})
		if err != nil {
			t.Fatal(err)
		}
		return tried
	}
	// A trial may use no more than the script was granted.
	for code, why := range map[string]string{
		`await kong.run("rm -rf /");`:                                           "may not run",
		`await kong.files.write("a.txt", "x");`:                                 "grant",
		`await kong.tell("Hello.");`:                                            "may not write to you",
		`await kong.agent("Do it.");`:                                           "may not start sessions",
		`await kong.task({ comment: "x" });`:                                    "may not use the task",
		`await kong.fetch("https://api.example.com/hook", { method: "POST" });`: "may not reach",
		`await kong.run("deploy", { once: true });`:                             "may not run",
		`while (true) { await kong.wait(1000); }`:                               "ended after 500 calls",
		`return { exit: "sideways" };`:                                          "which the node does not have",
		`return (`:                                                              "",
	} {
		tried := script(code, agentproto.FlowGrants{})
		if tried.Failed == "" || !strings.Contains(tried.Failed, why) {
			t.Errorf("%s: the trial says %q, want %q", code, tried.Failed, why)
		}
	}
	// Without a script given, the node's own is tried.
	tried, err = b.m.Try(context.Background(), agentproto.FlowTry{Flow: f.ID, Node: "glue"})
	if err != nil || tried.Failed != "" || len(tried.Steps) != 1 || !tried.Steps[0].Left {
		t.Fatalf("the node's own script: %+v, %v", tried, err)
	}
	// A node that has none, and a trial without a run, say so.
	if _, err := b.m.Try(context.Background(), agentproto.FlowTry{Flow: f.ID, Node: "start"}); err == nil || !strings.Contains(err.Error(), "no script") {
		t.Fatalf("a node without a script: %v", err)
	}
	if _, err := b.m.Try(context.Background(), agentproto.FlowTry{Node: "glue", Script: &agentproto.FlowScript{Code: "return 1"}}); err == nil {
		t.Fatal("a script was tried without a run")
	}

	// A script of a Workflow is tried where the Workflow ran last, as the
	// Workflow has it now.
	tpl, err := b.fl.SaveTemplate(agentproto.FlowTemplate{Name: "Release", Drawing: glued(agentproto.FlowNode{
		Exits:  []agentproto.FlowExit{{ID: "same", Name: "Nothing new"}},
		Script: &agentproto.FlowScript{Code: `await kong.files.write("where.txt", flow.wanted); return { exit: "same", text: "first" };`, Grants: agentproto.FlowGrants{Files: true}},
	})}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.m.Try(context.Background(), agentproto.FlowTry{Template: tpl.ID, Node: "glue"}); err == nil || !strings.Contains(err.Error(), "has not run yet") {
		t.Fatalf("a script of a Workflow that never ran: %v", err)
	}
	for _, wanted := range []string{"The first run.", "The second run."} {
		ran, err := b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{
			Change: "of-" + wanted, Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Template: tpl.ID, Wanted: wanted, ProjectID: "p1",
		})
		if err != nil {
			t.Fatal(err)
		}
		b.waitOn(ran.ID, over)
	}
	tpl.Drawing.Nodes[1].Script.Code = `await kong.files.write("where.txt", "tried for " + flow.wanted); return { exit: "same", text: "second" };`
	if tpl, err = b.fl.SaveTemplate(tpl, "Another script."); err != nil {
		t.Fatal(err)
	}
	tried, err = b.m.Try(context.Background(), agentproto.FlowTry{Template: tpl.ID, Node: "glue"})
	if err != nil || tried.Failed != "" || tried.Exit != "same" || tried.Text != "second" {
		t.Fatalf("the script of the Workflow: %+v, %v", tried, err)
	}
	if got, _ := os.ReadFile(filepath.Join(b.folder, "where.txt")); string(got) != "tried for The second run." {
		t.Fatalf("it was tried on %q", got)
	}

	// A script that stands at no node of the Workflow, as that of a kind of
	// the user's own while it is written, is tried where the Workflow ran
	// last, with the fields and the exits the trial names.
	kind := agentproto.FlowTry{Template: tpl.ID, Node: "~kind",
		Script: &agentproto.FlowScript{Code: `return { exit: flow.fields.channel === "beta" ? "skipped" : "", text: flow.fields.note + " for " + flow.wanted };`},
		Fields: map[string]string{"channel": "beta", "note": "none"}, Exits: []agentproto.FlowExit{{ID: "skipped", Name: "Skipped"}}}
	tried, err = b.m.Try(context.Background(), kind)
	if err != nil || tried.Failed != "" || tried.Exit != "skipped" || tried.Text != "none for The second run." {
		t.Fatalf("the script of a kind: %+v, %v", tried, err)
	}
	// Without the exit named, the node does not have it; without the fields,
	// the script reads none.
	kind.Exits = nil
	if tried, err = b.m.Try(context.Background(), kind); err != nil || !strings.Contains(tried.Failed, "which the node does not have") {
		t.Fatalf("an exit the trial did not name: %+v, %v", tried, err)
	}
	kind.Fields = nil
	if tried, err = b.m.Try(context.Background(), kind); err != nil || tried.Failed != "" || tried.Exit != "" || !strings.HasPrefix(tried.Text, "undefined for ") {
		t.Fatalf("a trial without fields: %+v, %v", tried, err)
	}
}
