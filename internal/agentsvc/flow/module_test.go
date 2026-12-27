//go:build !ios && !android

package flow

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

type bench struct {
	t       *testing.T
	db      *kongdb.DB
	m       *Module
	now     time.Time
	changed []agentproto.FlowSummary
	// projects are what the projects of this device are called.
	projects map[string]string
	// shelf counts how often the Workflows kept here were said to change.
	shelf int
}

func newBench(t *testing.T) *bench {
	t.Helper()
	db, err := kongdb.OpenStateDir(t.TempDir())
	if err != nil {
		t.Fatalf("open the database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	b := &bench{t: t, db: db, now: time.UnixMilli(1_800_000_000_000)}
	b.open()
	return b
}

// open starts the module again on what is stored, as a restart does.
func (b *bench) open() {
	b.t.Helper()
	m, err := New(Options{
		DB: b.db, Device: func() string { return "mac-1" }, Now: func() time.Time { b.now = b.now.Add(time.Second); return b.now },
		OnChanged:   func(sum agentproto.FlowSummary, _ []agentproto.FlowRecord) { b.changed = append(b.changed, sum) },
		ProjectName: func(id string) string { return b.projects[id] },
		OnTemplates: func() { b.shelf++ },
	})
	if err != nil {
		b.t.Fatalf("new module: %v", err)
	}
	b.m = m
}

func (b *bench) start(change string) agentproto.Flow {
	b.t.Helper()
	tpl, err := b.m.Template(BuiltInSmallFix, 0)
	if err != nil {
		b.t.Fatalf("template: %v", err)
	}
	f, err := b.m.Start(change, you, nil, agentproto.FlowStart{
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, ID: "issue_1", Title: "Fix the crash"},
		Name:  tpl.Name, Template: tpl.ID, Version: tpl.Version, Drawing: tpl.Drawing, Wanted: "The app closes after signing in.",
	})
	if err != nil {
		b.t.Fatalf("start: %v", err)
	}
	return f
}

// step does the run's next leave, as the engine would.
func (b *bench) step(id string) {
	b.t.Helper()
	_, _, err := b.m.Do(id, "", kong, func(s *State) ([]agentproto.FlowRecord, error) {
		for _, todo := range s.Next() {
			if todo.Kind == TodoLeave {
				return s.Leave(todo)
			}
		}
		return nil, nil
	})
	if err != nil {
		b.t.Fatalf("step: %v", err)
	}
}

func TestModuleKeepsARunAcrossARestart(t *testing.T) {
	b := newBench(t)
	f := b.start("c1")
	if f.Home != "mac-1" || f.State != agentproto.FlowRunning || len(f.Visits) != 1 || f.Owner.Title != "Fix the crash" {
		t.Fatalf("started: %+v", f.FlowSummary)
	}
	// The same change arriving twice makes one run.
	if again := b.start("c1"); again.ID != f.ID || len(b.m.Flows()) != 1 {
		t.Fatalf("a second run for the same change: %s and %s", f.ID, again.ID)
	}
	b.step(f.ID) // leaves Start, enters Build
	before, _ := b.m.Flow(f.ID)
	if len(before.Visits) != 2 || before.At[0] != "Build" || before.Stage != agentproto.IssueStageBuild {
		t.Fatalf("after one step: %+v", before.FlowSummary)
	}
	if n := len(b.changed); n != 2 {
		t.Fatalf("%d changes heard, want 2", n)
	}

	b.open()
	after, err := b.m.Flow(f.ID)
	if err != nil || after.LastSeq != before.LastSeq || len(after.Visits) != 2 || after.Home != "mac-1" {
		t.Fatalf("after a restart: %+v, %v", after.FlowSummary, err)
	}
	if got := b.m.OfOwner(agentproto.FlowOwnerTask, "", "issue_1"); len(got) != 1 || got[0].ID != f.ID {
		t.Fatalf("the task's runs: %+v", got)
	}
	if len(b.m.Unfinished()) != 1 {
		t.Fatal("the run is not over")
	}
	recs, err := b.m.Records(f.ID, 2)
	if err != nil || len(recs) != 2 || recs[0].Kind != agentproto.FlowRecordMove || recs[1].Enter.Node != "build" {
		t.Fatalf("records after 2: %+v, %v", recs, err)
	}
	if err := b.m.Remove(f.ID); !errors.Is(err, ErrRefused) {
		t.Fatalf("removing a run that is not over: %v", err)
	}
}

func TestOnlyTheUserDoesWhatIsTheUsers(t *testing.T) {
	b := newBench(t)
	f := b.start("")
	session := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: "s1", Name: "Codex"}
	end := func(s *State) ([]agentproto.FlowRecord, error) {
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordEnd, End: &agentproto.FlowEnd{How: agentproto.FlowStopped}}}, nil
	}
	if _, _, err := b.m.Do(f.ID, "", session, end); !errors.Is(err, ErrRefused) {
		t.Fatalf("an agent ended a run without the user's words: %v", err)
	}
	quoted := func(s *State) ([]agentproto.FlowRecord, error) {
		recs, _ := end(s)
		recs[0].Said = &agentproto.IssueQuote{SessionID: "s1", Text: "stop that run"}
		return recs, nil
	}
	// What a bot began itself it may end by itself, and nothing more of it.
	bot := func(id string) agentproto.IssueAuthor {
		return agentproto.IssueAuthor{Kind: agentproto.IssueByBot, ID: id, Name: "Watcher"}
	}
	for own, refused := range map[bool]bool{true: false, false: true} {
		start := agentproto.FlowStart{Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerBot, ID: "bot-1", Own: own}, Name: "Look", Drawing: f.Drawing}
		run, err := b.m.Start("", bot("bot-1"), nil, start)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := b.m.Do(run.ID, "", bot("bot-2"), end); !errors.Is(err, ErrRefused) {
			t.Fatalf("another bot ended it: %v", err)
		}
		if _, _, err := b.m.Do(run.ID, "", bot("bot-1"), func(*State) ([]agentproto.FlowRecord, error) {
			return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordPause, Pause: &agentproto.FlowPause{}}}, nil
		}); !errors.Is(err, ErrRefused) {
			t.Fatalf("a bot paused a run without the user's words: %v", err)
		}
		if _, _, err := b.m.Do(run.ID, "", bot("bot-1"), end); errors.Is(err, ErrRefused) != refused {
			t.Fatalf("a bot ends a run (its own: %v): %v", own, err)
		}
	}
	got, recs, err := b.m.Do(f.ID, "", session, quoted)
	if err != nil || got.State != agentproto.FlowOver || recs[0].By.Device != "mac-1" {
		t.Fatalf("with the user's words: %+v, %v", got.FlowSummary, err)
	}
	// The words survive being stored.
	b.open()
	stored, _ := b.m.Records(f.ID, 0)
	last := stored[len(stored)-1]
	if last.Said == nil || last.Said.Text != "stop that run" || last.End == nil {
		t.Fatalf("stored: %+v", last)
	}
	if err := b.m.Remove(f.ID); err != nil || slices.ContainsFunc(b.m.Flows(), func(sum agentproto.FlowSummary) bool { return sum.ID == f.ID }) {
		t.Fatalf("remove: %v", err)
	}
}

func TestWorkflowsKeepEveryVersion(t *testing.T) {
	b := newBench(t)
	builtIn := len(BuiltIn())
	if got := b.m.Templates(); len(got) != builtIn || !got[0].BuiltIn {
		t.Fatalf("at first only those that come with Kong: %d", len(got))
	}
	// Changing one that comes with Kong makes an own copy.
	dev, _ := b.m.Template(BuiltInDevelopment, 0)
	dev.Name = "  Development   for Kong "
	own, err := b.m.SaveTemplate(dev, "Made my own.")
	if err != nil || own.ID == BuiltInDevelopment || own.Version != 1 || own.BuiltIn || own.Name != "Development for Kong" {
		t.Fatalf("own copy: %+v, %v", own, err)
	}
	drawing, err := Edit(own.Drawing, []agentproto.FlowOp{{Op: agentproto.FlowOpOff, ID: "look"}})
	if err != nil {
		t.Fatal(err)
	}
	own.Drawing = drawing
	second, err := b.m.SaveTemplate(own, "Left the look out.")
	if err != nil || second.ID != own.ID || second.Version != 2 {
		t.Fatalf("second version: %+v, %v", second, err)
	}

	b.open()
	list := b.m.Templates()
	if len(list) != builtIn+1 || list[0].ID != own.ID || list[0].Version != 2 || list[0].Home != "mac-1" {
		t.Fatalf("list after a restart: %d, first %+v", len(list), list[0])
	}
	first, err := b.m.Template(own.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := first.Drawing.Node("look"); n.Off {
		t.Fatal("version 1 changed with version 2")
	}
	versions, _ := b.m.TemplateVersions(own.ID)
	if len(versions) != 2 || versions[0].Changed != "Left the look out." {
		t.Fatalf("versions: %+v", versions)
	}
	if err := b.m.DeleteTemplate(own.ID); err != nil || len(b.m.Templates()) != builtIn {
		t.Fatalf("delete: %v", err)
	}
	if err := b.m.DeleteTemplate(BuiltInDevelopment); !errors.Is(err, ErrNoFlow) {
		t.Fatalf("deleting one that comes with Kong: %v", err)
	}

	kind, err := b.m.SaveKind(agentproto.FlowKind{Name: "Bump version", Script: agentproto.FlowScript{Code: "return 1"}})
	if err != nil || kind.Version != 1 {
		t.Fatalf("kind: %+v, %v", kind, err)
	}
	b.open()
	if kinds := b.m.Kinds(); len(kinds) != 1 || kinds[0].Name != "Bump version" {
		t.Fatalf("kinds after a restart: %+v", kinds)
	}
	if _, err := b.m.SaveKind(agentproto.FlowKind{Name: "Empty"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("a kind without a script: %v", err)
	}

	// The app draws the mark of a kind and a form from its fields, so a kind
	// has only what the app can draw. A field without a name goes by its ID.
	fields := []agentproto.FlowField{
		{ID: "channel", Label: " Release   channel ", Kind: agentproto.FlowFieldChoice, Options: []string{"beta", "stable"}, Default: "stable"},
		{ID: "dry", Kind: agentproto.FlowFieldSwitch, Default: agentproto.FlowFieldOn},
		{ID: "notes", Kind: agentproto.FlowFieldLines},
		{ID: "tag", Kind: agentproto.FlowFieldText},
		{ID: "plain"},
	}
	full := agentproto.FlowKind{Name: "Tag build", Mark: "tag", Script: agentproto.FlowScript{Code: "return 1"}, Fields: fields}
	kept, err := b.m.SaveKind(full)
	if err != nil || kept.Mark != "tag" || len(kept.Fields) != 5 || kept.Fields[0].Label != "Release channel" || kept.Fields[1].Label != "dry" || fields[1].Label != "" {
		t.Fatalf("a kind with a mark and fields: %+v, %v", kept, err)
	}
	for why, change := range map[string]func(k *agentproto.FlowKind){
		"is one of code, bolt, tag":      func(k *agentproto.FlowKind) { k.Mark = "rocket" },
		"text, lines, choice, or switch": func(k *agentproto.FlowKind) { k.Fields[4].Kind = "date" },
		"options says what can be":       func(k *agentproto.FlowKind) { k.Fields[0].Options = nil },
		"is one of its options":          func(k *agentproto.FlowKind) { k.Fields[0].Default = "nightly" },
		`holds "true" at first`:          func(k *agentproto.FlowKind) { k.Fields[1].Default = "yes" },
		"an id of its own":               func(k *agentproto.FlowKind) { k.Fields[4].ID = "tag" },
	} {
		bad := full
		bad.Fields = slices.Clone(fields)
		change(&bad)
		if _, err := b.m.SaveKind(bad); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), why) {
			t.Errorf("a kind the app cannot draw: %v, want %q", err, why)
		}
	}
	// A choice may hold nothing at first, and a switch may be off.
	open := full
	open.Fields = slices.Clone(fields)
	open.Fields[0].Default, open.Fields[1].Default = "", ""
	if _, err := b.m.SaveKind(open); err != nil {
		t.Fatalf("a choice that holds nothing at first: %v", err)
	}
}

// A node of a kind of the user's own gets what the kind has when it comes
// into a run or a Workflow, and keeps that copy: its script with what it may
// use, its exits, and its fields (docs/specs/workflows.md 3.6).
func TestANodeKeepsItsOwnCopyOfItsKind(t *testing.T) {
	b := newBench(t)
	kind, err := b.m.SaveKind(agentproto.FlowKind{
		Name:   "Bump version",
		Script: agentproto.FlowScript{Code: "return 1", Grants: agentproto.FlowGrants{Commands: []string{"git tag *"}}},
		Fields: []agentproto.FlowField{{ID: "channel", Label: "Channel", Default: "beta"}, {ID: "notes", Label: "Notes"}},
		Exits:  []agentproto.FlowExit{{ID: "same", Name: "Nothing new"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	d := agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{
		// What the node says about its script does not count: the kind does.
		{ID: "bump", Kind: agentproto.FlowNodeAgent, Name: "Bump", Own: kind.ID, Fields: map[string]string{"notes": "Short."},
			Script: &agentproto.FlowScript{Code: "return 2", Grants: agentproto.FlowGrants{Files: true}}},
		{ID: "each", Kind: agentproto.FlowNodeEach, Name: "Each", Body: &agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{{ID: "in", Name: "In", Own: kind.ID}}}},
		{ID: "gone", Kind: agentproto.FlowNodeScript, Name: "Gone", Own: "kind_none", Script: &agentproto.FlowScript{Code: "return 3"}},
	}}
	if err := b.m.Own(&d); err != nil {
		t.Fatal(err)
	}
	bump := d.Nodes[0]
	if bump.Kind != agentproto.FlowNodeScript || bump.Script.Code != "return 1" || bump.Script.Grants.Files || len(bump.Script.Grants.Commands) != 1 ||
		len(bump.Exits) != 1 || bump.Exits[0].ID != "same" || len(bump.Fields) != 2 || bump.Fields["channel"] != "beta" || bump.Fields["notes"] != "Short." {
		t.Fatalf("the node got %+v with %+v", bump, bump.Script)
	}
	if in := d.Nodes[1].Body.Nodes[0]; in.Script == nil || in.Script.Code != "return 1" {
		t.Fatalf("the node inside the Each got %+v", in)
	}
	// A kind that is not here: the script the node carries is what it runs,
	// and it is of no kind from then on.
	if gone := d.Nodes[2]; gone.Own != "" || gone.Script.Code != "return 3" {
		t.Fatalf("the node of a kind that is not here: %+v", gone)
	}
	// Having it twice changes nothing.
	if err := b.m.Own(&d); err != nil || len(d.Nodes[0].Exits) != 1 {
		t.Fatalf("a second time: %v, exits %v", err, d.Nodes[0].Exits)
	}
	// The copy is the node's own.
	bump.Script.Grants.Commands[0] = "rm -rf *"
	if kinds := b.m.Kinds(); kinds[0].Script.Grants.Commands[0] != "git tag *" {
		t.Fatalf("changing a node changed its kind: %v", kinds[0].Script.Grants)
	}
	bad := agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{{ID: "x", Name: "X", Own: "kind_none"}}}
	if err := b.m.Own(&bad); !errors.Is(err, ErrRefused) {
		t.Fatalf("a kind that is not here, and no script: %v", err)
	}

	// The nodes a change puts in get the same, and the change as it was
	// handed in stays as it was.
	added := agentproto.FlowNode{ID: "n", Name: "N", Own: kind.ID, Fields: map[string]string{"notes": "Short."}}
	ops, err := b.m.OwnOps([]agentproto.FlowOp{{Op: agentproto.FlowOpAdd, Node: &added}, {Op: agentproto.FlowOpRemove, ID: "x"}})
	if err != nil || len(ops) != 2 || ops[0].Node.Script == nil || ops[0].Node.Fields["channel"] != "beta" || added.Script != nil || len(added.Fields) != 1 {
		t.Fatalf("ops: %v, %+v; handed in: %+v", err, ops, added)
	}
	if _, err := b.m.OwnOps([]agentproto.FlowOp{{Op: agentproto.FlowOpAdd, Node: &bad.Nodes[0]}}); !errors.Is(err, ErrRefused) {
		t.Fatalf("a change with a kind that is not here: %v", err)
	}

	// A Workflow keeps the copy too, and a deleted kind leaves it working.
	tpl, err := b.m.SaveTemplate(agentproto.FlowTemplate{Name: "Release", Drawing: agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{
		{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"}, {ID: "bump", Name: "Bump", Own: kind.ID}, bad.Nodes[0],
	}}}, "")
	if err != nil || tpl.Drawing.Nodes[1].Script == nil || tpl.Drawing.Nodes[2].Own != "kind_none" {
		t.Fatalf("the Workflow: %v, %+v", err, tpl.Drawing.Nodes)
	}
	if err := b.m.DeleteKind(kind.ID); err != nil {
		t.Fatal(err)
	}
	kept := agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{tpl.Drawing.Nodes[1]}}
	if err := b.m.Own(&kept); err != nil || kept.Nodes[0].Own != "" || kept.Nodes[0].Script.Code != "return 1" {
		t.Fatalf("after its kind was deleted: %v, %+v", err, kept.Nodes[0])
	}
}

// A Workflow that goes to another computer needs nothing of this one: the
// scripts of the user's own nodes and the user's Workflows inside come along.
func TestAWorkflowIsTakenAlongWhole(t *testing.T) {
	b := newBench(t)
	kind, err := b.m.SaveKind(agentproto.FlowKind{Name: "Count", Script: agentproto.FlowScript{Code: "return 1", Grants: agentproto.FlowGrants{Files: true}}})
	if err != nil {
		t.Fatal(err)
	}
	save := func(name string, nodes ...agentproto.FlowNode) agentproto.FlowTemplate {
		t.Helper()
		tpl, err := b.m.SaveTemplate(agentproto.FlowTemplate{Name: name, Drawing: agentproto.FlowDrawing{Nodes: nodes}}, "")
		if err != nil {
			t.Fatal(err)
		}
		return tpl
	}
	runs := func(id, template string) agentproto.FlowNode {
		return agentproto.FlowNode{ID: id, Kind: agentproto.FlowNodeFlow, Name: strings.ToUpper(id), Template: template}
	}
	innermost := save("Innermost", agentproto.FlowNode{ID: "count", Kind: agentproto.FlowNodeScript, Name: "Count", Own: kind.ID})
	inner := save("Inner", runs("deep", innermost.ID))
	off := runs("off", inner.ID)
	off.Off = true
	outer := save("Outer", runs("sub", inner.ID), runs("dev", BuiltInDevelopment), off,
		agentproto.FlowNode{ID: "each", Kind: agentproto.FlowNodeEach, Name: "Each", Body: &agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{runs("sub2", innermost.ID)}}})
	// The user's own nodes go along as they are now.
	kind.Script.Code = "return 2"
	if kind, err = b.m.SaveKind(kind); err != nil {
		t.Fatal(err)
	}

	whole, err := b.m.Whole(outer.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	nodes := whole.Drawing.Nodes
	deep := nodes[0].Body
	if deep == nil || deep.Nodes[0].Body == nil || deep.Nodes[0].Body.Nodes[0].Script == nil || deep.Nodes[0].Body.Nodes[0].Script.Code != "return 2" {
		t.Fatalf("the Workflows inside: %+v", nodes[0])
	}
	if nodes[1].Body != nil || nodes[2].Body != nil {
		t.Errorf("one that is on every computer, or is off, came along: %+v, %+v", nodes[1].Body, nodes[2].Body)
	}
	if in := nodes[3].Body.Nodes[0].Body; in == nil || in.Nodes[0].Script == nil {
		t.Errorf("the Workflow inside an Each: %+v", nodes[3].Body.Nodes[0])
	}
	var names []string
	for _, g := range whole.Drawing.Granted() {
		names = append(names, g.Name)
	}
	if got := strings.Join(names, ", "); got != "Count, Count" {
		t.Errorf("what may use something: %s", got)
	}
	// Here all are as they were.
	if kept, _ := b.m.Template(inner.ID, 0); kept.Drawing.Nodes[0].Body != nil {
		t.Errorf("taking it along changed the one inside: %+v", kept.Drawing.Nodes[0])
	}
	if kept, _ := b.m.Template(outer.ID, 0); kept.Drawing.Nodes[0].Body != nil || len(kept.Drawing.Granted()) != 0 {
		t.Errorf("taking it along changed it: %+v", kept.Drawing.Nodes[0])
	}

	// One that runs itself inside has no end.
	changed := innermost
	changed.Drawing.Nodes = append(slices.Clone(changed.Drawing.Nodes), runs("again", outer.ID))
	if _, err := b.m.SaveTemplate(changed, "Goes round."); err != nil {
		t.Fatal(err)
	}
	if _, err := b.m.Whole(outer.ID, 0); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "runs itself") {
		t.Errorf("one that runs itself: %v", err)
	}
	changed.Drawing.Nodes[1] = runs("again", inner.ID)
	if _, err := b.m.SaveTemplate(changed, "Goes round further in."); err != nil {
		t.Fatal(err)
	}
	if _, err := b.m.Whole(outer.ID, 0); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "runs itself") {
		t.Errorf("one with two inside that run each other: %v", err)
	}
	if _, err := b.m.Whole("wf_none", 0); err == nil {
		t.Error("a Workflow that is not here was taken along")
	}
}

// One of Kong's Workflows has a version for every project, which runs in its
// place where the project has none of its own. One of the user's own is given
// to a project and to all of them again.
func TestAWorkflowIsPlaced(t *testing.T) {
	b := newBench(t)
	kong, site := &agentproto.IssueProject{ID: "p-kong"}, &agentproto.IssueProject{ID: "p-site"}
	picked := func(id string, p *agentproto.IssueProject) string {
		t.Helper()
		tpl, err := b.m.ForProject(id, p)
		if err != nil {
			t.Fatalf("pick %s: %v", id, err)
		}
		return tpl.ID
	}
	version := func(base string, p *agentproto.IssueProject) agentproto.FlowTemplate {
		tpl, _ := b.m.Template(BuiltInDevelopment, 0)
		tpl.ID, tpl.Base, tpl.Project = "", base, p
		return tpl
	}
	all, err := b.m.SaveTemplate(version(BuiltInDevelopment, nil), agentproto.FlowChangedForAll)
	if err != nil || all.Base != BuiltInDevelopment || all.Project != nil {
		t.Fatalf("the version for every project: %+v, %v", all, err)
	}
	if _, err := b.m.SaveTemplate(version(BuiltInDevelopment, nil), "Once more."); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "already") {
		t.Fatalf("a second version for every project: %v", err)
	}
	own, err := b.m.SaveTemplate(version(BuiltInDevelopment, kong), agentproto.FlowChangedForProject)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		asked string
		in    *agentproto.IssueProject
		want  string
	}{
		{BuiltInDevelopment, kong, own.ID}, {BuiltInDevelopment, site, all.ID}, {BuiltInDevelopment, nil, all.ID},
		{all.ID, kong, own.ID}, {all.ID, site, all.ID}, {own.ID, site, own.ID}, {BuiltInSmallFix, kong, BuiltInSmallFix},
	} {
		if got := picked(c.asked, c.in); got != c.want {
			t.Errorf("%s in %+v is %s, want %s", c.asked, c.in, got, c.want)
		}
	}

	// A project's version is given to another project, and not to one, or to
	// all, that has a version already.
	own.Project = nil
	if _, err := b.m.PlaceTemplate(own, agentproto.FlowChangedForAll); !errors.Is(err, ErrRefused) {
		t.Fatalf("two versions for every project: %v", err)
	}
	own.Project = site
	if own, err = b.m.PlaceTemplate(own, agentproto.FlowChangedForProject); err != nil || own.Version != 2 || picked(BuiltInDevelopment, site) != own.ID || picked(BuiltInDevelopment, kong) != all.ID {
		t.Fatalf("moved to another project: %+v, %v", own, err)
	}
	if err := b.m.DeleteTemplate(all.ID); err != nil {
		t.Fatal(err)
	}
	own.Project = nil
	if own, err = b.m.PlaceTemplate(own, agentproto.FlowChangedForAll); err != nil || picked(BuiltInDevelopment, kong) != own.ID {
		t.Fatalf("for every project once there is no other: %+v, %v", own, err)
	}

	// One of the user's own goes to a project and back. It has no version for
	// all: it is that itself.
	mine, err := b.m.SaveTemplate(version("", nil), "Made.")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.m.SaveTemplate(version(mine.ID, nil), "x"); !errors.Is(err, ErrRefused) {
		t.Fatalf("a version of an own one for every project: %v", err)
	}
	mine.Project = kong
	if mine, err = b.m.PlaceTemplate(mine, agentproto.FlowChangedForProject); err != nil || mine.Project == nil || mine.Project.ID != "p-kong" {
		t.Fatalf("given to a project: %+v, %v", mine, err)
	}
	mine.Project = nil
	if mine, err = b.m.PlaceTemplate(mine, agentproto.FlowChangedForAll); err != nil || mine.Project != nil || mine.Version != 3 {
		t.Fatalf("given to every project: %+v, %v", mine, err)
	}
}

// A project has its own version of a Workflow: it runs where the Workflow is
// asked for in that project, the project has one of it at most, and it stays
// with its project whatever is saved to it later.
func TestAProjectHasItsOwnVersionOfAWorkflow(t *testing.T) {
	b := newBench(t)
	picked := func(id string, p *agentproto.IssueProject) string {
		t.Helper()
		tpl, err := b.m.ForProject(id, p)
		if err != nil {
			t.Fatalf("pick %s: %v", id, err)
		}
		return tpl.ID
	}
	dev, _ := b.m.Template(BuiltInDevelopment, 0)
	mine := dev
	mine.Project, mine.Base = &agentproto.IssueProject{Device: "mac-1", ID: "p-kong", Name: "Kong"}, BuiltInDevelopment
	own, err := b.m.SaveTemplate(mine, "Made the project's own version.")
	if err != nil {
		t.Fatal(err)
	}
	if own.ID == BuiltInDevelopment || own.BuiltIn || own.Base != BuiltInDevelopment || own.Project == nil || own.Project.ID != "p-kong" || own.Project.Device != "" || own.Project.Name != "Kong" {
		t.Fatalf("kept as %+v for %+v", own, own.Project)
	}

	// It runs in its project, however the project is named, and nowhere else.
	for _, p := range []*agentproto.IssueProject{{ID: "p-kong"}, {Device: "mac-1", ID: "p-kong"}} {
		if got := picked(BuiltInDevelopment, p); got != own.ID {
			t.Errorf("in %+v Development is %s", p, got)
		}
	}
	for _, p := range []*agentproto.IssueProject{nil, {}, {ID: "p-site"}, {Device: "mac-2", ID: "p-kong"}} {
		if got := picked(BuiltInDevelopment, p); got != BuiltInDevelopment {
			t.Errorf("in %+v Development is %s", p, got)
		}
	}
	if got := picked(BuiltInSmallFix, &agentproto.IssueProject{ID: "p-kong"}); got != BuiltInSmallFix {
		t.Errorf("another Workflow in the project is %s", got)
	}
	// Asked for itself, it is what runs, in any project.
	if got := picked(own.ID, &agentproto.IssueProject{ID: "p-site"}); got != own.ID {
		t.Errorf("asked for itself it is %s", got)
	}

	// The project has one version of a Workflow; another project its own.
	if _, err := b.m.SaveTemplate(mine, "Once more."); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "already") {
		t.Fatalf("a second version for the project: %v", err)
	}
	site := dev
	site.Project, site.Base = &agentproto.IssueProject{ID: "p-site"}, BuiltInDevelopment
	if kept, err := b.m.SaveTemplate(site, "Made the project's own version."); err != nil || picked(BuiltInDevelopment, site.Project) != kept.ID {
		t.Fatalf("the version of another project: %v", err)
	}
	// A version is made of a Workflow that counts everywhere and is here.
	for want, base := range map[string]string{"a project's own already": own.ID, "is not": "wf_gone"} {
		v := dev
		v.Project, v.Base = &agentproto.IssueProject{ID: "p-app"}, base
		if _, err := b.m.SaveTemplate(v, "x"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), want) {
			t.Errorf("a version of %s: %v", base, err)
		}
	}
	// What is saved to it later leaves it where it is.
	next := own
	next.Name, next.Project, next.Base = "Kong development", nil, ""
	saved, err := b.m.SaveTemplate(next, "Renamed the Workflow.")
	if err != nil || saved.Version != 2 || saved.Base != BuiltInDevelopment || saved.Project == nil || saved.Project.ID != "p-kong" {
		t.Fatalf("the next version: %+v, %v", saved, err)
	}
	moved := saved
	moved.Project = &agentproto.IssueProject{ID: "p-site"}
	if saved, err = b.m.SaveTemplate(moved, "Moved."); err != nil || saved.Project.ID != "p-kong" {
		t.Fatalf("a version sent with another project: %+v, %v", saved.Project, err)
	}
	b.open()
	if got := picked(BuiltInDevelopment, &agentproto.IssueProject{ID: "p-kong"}); got != own.ID {
		t.Errorf("after a restart Development in the project is %s", got)
	}

	// Taken away, the Workflow itself runs again, and a new version can be made.
	if err := b.m.DeleteTemplate(own.ID); err != nil {
		t.Fatal(err)
	}
	if got := picked(BuiltInDevelopment, &agentproto.IssueProject{ID: "p-kong"}); got != BuiltInDevelopment {
		t.Errorf("after its version was taken away Development in the project is %s", got)
	}
	if again, err := b.m.SaveTemplate(mine, "Made the project's own version."); err != nil || again.ID == own.ID || picked(BuiltInDevelopment, mine.Project) != again.ID {
		t.Fatalf("a new version after the first was taken away: %v", err)
	}
}
