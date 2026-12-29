package agentchat

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// flowsTestHost keeps runs and Workflows on several computers and answers the
// calls of the app.
type flowsTestHost struct {
	hosts     map[string]bool // in reach or not
	runs      map[string]map[string]agentproto.Flow
	templates map[string][]agentproto.FlowTemplate
	calls     []string
	refuse    error
	// models are the computers with a model that reads words, by what it says;
	// "gone" is one that is not there any more, and "old" stands on a Kong that
	// changes no drawing.
	models map[string]string
}

func newFlowsTestHost(sids ...string) *flowsTestHost {
	h := &flowsTestHost{hosts: map[string]bool{}, runs: map[string]map[string]agentproto.Flow{}, templates: map[string][]agentproto.FlowTemplate{}}
	for _, sid := range sids {
		h.hosts[sid], h.runs[sid] = true, map[string]agentproto.Flow{}
		h.templates[sid] = []agentproto.FlowTemplate{{ID: "builtin:development", Name: "Development", BuiltIn: true, Version: 1}, {ID: "builtin:small-fix", Name: "Small fix", BuiltIn: true, Version: 1}}
	}
	return h
}

func (h *flowsTestHost) NormalizeServerID(id string) string   { return cmp.Or(id, localServerID) }
func (h *flowsTestHost) HasControlBackendFor(sid string) bool { return h.hosts[sid] }
func (h *flowsTestHost) HasServer(sid string) bool            { _, ok := h.hosts[sid]; return ok }
func (h *flowsTestHost) ServerIDForDevice(id string) string   { return strings.TrimPrefix(id, "id-") }
func (h *flowsTestHost) RunAgentRPC(fn func())                { fn() }
func (h *flowsTestHost) PostUIUpdate(fn func())               { fn() }
func (h *flowsTestHost) InvalidateAllWindows()                {}
func (h *flowsTestHost) ServerIDs() (out []string) {
	for _, sid := range slices.Sorted(maps.Keys(h.hosts)) {
		if h.hosts[sid] {
			out = append(out, sid)
		}
	}
	return out
}

func (h *flowsTestHost) put(sid string, f agentproto.Flow) agentproto.Flow {
	f.Home, f.State = "id-"+sid, cmp.Or(f.State, agentproto.FlowRunning)
	f.LastSeq = max(f.LastSeq, 1)
	h.runs[sid][f.ID] = f
	return f
}

// changed is the event a computer sends when a run changes.
func (h *flowsTestHost) changed(c *FlowsController, sid, id string) {
	raw, _ := json.Marshal(h.runs[sid][id].FlowSummary)
	c.HandleServerEvent(sid, "agent_flow_changed", raw)
}

func (h *flowsTestHost) CallServerNode(_ context.Context, sid, method string, params, out any) error {
	h.calls = append(h.calls, sid+" "+method)
	if h.refuse != nil {
		return h.refuse
	}
	mine := h.runs[sid]
	switch method {
	case "agent.flow.list":
		o := out.(*agentproto.FlowListOutput)
		for _, id := range slices.Sorted(maps.Keys(mine)) {
			o.Flows = append(o.Flows, mine[id].FlowSummary)
		}
	case "agent.flow.shelf":
		out.(*agentproto.FlowShelfOutput).Templates, out.(*agentproto.FlowShelfOutput).Chooses = slices.Clone(h.templates[sid]), h.models[sid] != ""
	case "agent.flow.choose":
		if h.models[sid] == "gone" {
			return &kongproto.APIError{Code: kongproto.ErrCodeNotSupported}
		}
		out.(*agentproto.FlowChosen).Key = h.models[sid]
	case "agent.flow.draw":
		if h.models[sid] == "old" {
			return &kongproto.APIError{Code: kongproto.ErrCodeMethodNotFound}
		}
		in := params.(agentproto.FlowDraw)
		out.(*agentproto.FlowDrawn).Say = fmt.Sprintf("%s keeps %v project %q", sid, in.Keeps, in.ProjectID)
	case "agent.flow.get":
		f, ok := mine[params.(agentproto.FlowGetInput).ID]
		if !ok {
			return errors.New("no such run")
		}
		out.(*agentproto.FlowOutput).Flow = f
	case "agent.flow.begin":
		in := params.(agentproto.FlowBegin)
		out.(*agentproto.FlowOutput).Flow = h.put(sid, agentproto.Flow{FlowSummary: agentproto.FlowSummary{ID: "run-" + in.Change, Name: in.Name, Owner: in.Owner, UpdatedAtMs: 50}, Wanted: in.Wanted})
	case "agent.flow.act":
		in := params.(agentproto.FlowAct)
		f := mine[in.Flow]
		switch in.Do {
		case agentproto.FlowDoPause:
			f.State, f.Why = agentproto.FlowPaused, in.Text
		case agentproto.FlowDoEnd:
			f.State, f.EndedHow = agentproto.FlowOver, agentproto.FlowStopped
		}
		f.LastSeq++
		mine[in.Flow] = f
		out.(*agentproto.FlowOutput).Flow = f
	case "agent.flow.remove":
		delete(mine, params.(agentproto.FlowGetInput).ID)
	case "agent.flow.template.save":
		in := params.(agentproto.FlowTemplateSaveInput)
		in.Template.ID, in.Template.Version = cmp.Or(in.Template.ID, "tpl-1"), in.Template.Version+1
		h.templates[sid] = append(h.templates[sid], in.Template)
		out.(*agentproto.FlowTemplateOutput).Template = in.Template
	case "agent.flow.template.get":
		in := params.(agentproto.FlowTemplateGetInput)
		for _, t := range h.templates[sid] {
			if t.ID == in.ID && in.Whole {
				out.(*agentproto.FlowTemplateOutput).Template = t
				return nil
			}
		}
		return errors.New("no such Workflow")
	case "agent.flow.template.delete":
		id := params.(agentproto.FlowGetInput).ID
		h.templates[sid] = slices.DeleteFunc(h.templates[sid], func(t agentproto.FlowTemplate) bool { return t.ID == id })
	}
	return nil
}

func (h *flowsTestHost) count(call string) (n int) {
	for _, c := range h.calls {
		if c == call {
			n++
		}
	}
	return n
}

func run(id string, changedAt int64) agentproto.Flow {
	return agentproto.Flow{FlowSummary: agentproto.FlowSummary{ID: id, Name: id, UpdatedAtMs: changedAt}}
}

// The runs and Workflows of every computer in reach show together: runs the
// last changed first, the user's own Workflows before those of Kong.
func TestFlowsOfEveryComputerShowTogether(t *testing.T) {
	h := newFlowsTestHost("a", "b")
	h.put("a", run("old", 10))
	h.put("b", run("new", 20))
	h.templates["b"] = append(h.templates["b"], agentproto.FlowTemplate{ID: "tpl-9", Name: "Mine", Version: 3})
	c := NewFlowsController(h)

	var got []string
	for _, e := range c.Runs() {
		got = append(got, e.ServerID+"/"+e.ID)
	}
	if !slices.Equal(got, []string{"b/new", "a/old"}) {
		t.Fatalf("runs: %v", got)
	}
	var names []string
	for _, tpl := range c.Templates() {
		names = append(names, tpl.ServerID+"/"+tpl.Name)
	}
	if !slices.Equal(names, []string{"b/Mine", "a/Development", "a/Small fix", "b/Development", "b/Small fix"}) {
		t.Fatalf("Workflows: %v", names)
	}
	if c.Loading() {
		t.Fatal("still loading")
	}
	// Looking again asks nobody again.
	c.Runs()
	c.Templates()
	if h.count("a agent.flow.list") != 1 || h.count("a agent.flow.shelf") != 1 {
		t.Fatalf("asked again: %v", h.calls)
	}

	// A computer that goes out of reach keeps showing what it had.
	h.hosts["b"] = false
	if len(c.Runs()) != 2 {
		t.Fatalf("runs of a computer out of reach are gone: %d", len(c.Runs()))
	}
	if e, _ := c.Get("new"); c.Reachable(e) {
		t.Fatal("a computer out of reach can be asked")
	}
	// One that no longer belongs to the user shows nothing.
	delete(h.hosts, "b")
	if len(c.Runs()) != 1 {
		t.Fatalf("runs of a removed computer still show: %d", len(c.Runs()))
	}
}

// A computer tells of every change: a run that changed, one that was removed,
// and Workflows that changed.
func TestFlowEventsKeepTheStoreCurrent(t *testing.T) {
	h := newFlowsTestHost("a")
	h.put("a", run("r1", 10))
	c := NewFlowsController(h)
	rev := c.Rev()

	f := h.runs["a"]["r1"]
	f.State, f.Asks, f.LastSeq = agentproto.FlowWaiting, "Is the plan right?", 5
	h.runs["a"]["r1"] = f
	h.changed(c, "a", "r1")
	if e, _ := c.Get("r1"); e.Asks != "Is the plan right?" || c.Rev() == rev {
		t.Fatalf("the change did not arrive: %+v", e.FlowSummary)
	}
	// An older word that arrives late changes nothing.
	old, _ := json.Marshal(agentproto.FlowSummary{ID: "r1", State: agentproto.FlowRunning, LastSeq: 2})
	c.HandleServerEvent("a", "agent_flow_changed", old)
	if e, _ := c.Get("r1"); e.State != agentproto.FlowWaiting {
		t.Fatal("an older word replaced a newer one")
	}

	gone, _ := json.Marshal(agentproto.FlowSummary{ID: "r1", State: agentproto.FlowOver, EndedAtMs: -1})
	c.HandleServerEvent("a", "agent_flow_changed", gone)
	if _, ok := c.Get("r1"); ok {
		t.Fatal("a removed run still shows")
	}

	h.templates["a"] = append(h.templates["a"], agentproto.FlowTemplate{ID: "tpl-1", Name: "Mine", Version: 1})
	c.HandleServerEvent("a", "agent_flow_shelf_changed", nil)
	if _, ok := c.Template("a", "tpl-1"); !ok {
		t.Fatal("the new Workflow does not show")
	}
}

// Whatever shows a run watches it: it is read whole once, and again only when
// it changed.
func TestAWatchedRunIsReadOnceAndAgainWhenItChanged(t *testing.T) {
	h := newFlowsTestHost("a")
	whole := run("r1", 10)
	whole.Wanted = "Fix the door."
	h.put("a", whole)
	c := NewFlowsController(h)

	for range 3 {
		c.Watch("r1")
	}
	e, _ := c.Get("r1")
	if f, err := e.Whole(); err != nil || f == nil || f.Wanted != "Fix the door." || h.count("a agent.flow.get") != 1 {
		t.Fatalf("read %v, %v, %d times", f, err, h.count("a agent.flow.get"))
	}
	whole.LastSeq, whole.Wanted = 4, "Fix the door and the lock."
	h.runs["a"]["r1"] = whole
	h.changed(c, "a", "r1")
	c.Watch("r1")
	c.Watch("r1")
	if f, _ := e.Whole(); f.Wanted != "Fix the door and the lock." || h.count("a agent.flow.get") != 2 {
		t.Fatalf("after a change: %q, read %d times", f.Wanted, h.count("a agent.flow.get"))
	}

	// A read that failed is not tried in every frame: once the run changed,
	// or when the user asks.
	whole.LastSeq = 6
	h.runs["a"]["r1"] = whole
	h.changed(c, "a", "r1")
	h.refuse = errors.New("the line broke")
	for range 3 {
		c.Watch("r1")
	}
	if _, err := e.Whole(); err == nil || h.count("a agent.flow.get") != 3 {
		t.Fatalf("a failed read: %v, tried %d times", err, h.count("a agent.flow.get"))
	}
	h.refuse = nil
	c.Reread("r1")
	if f, err := e.Whole(); err != nil || f.LastSeq != 6 {
		t.Fatalf("read again: %v", err)
	}
}

// What the user does to a run comes back as the run it left; starting adds a
// run, removing takes it away.
func TestActingOnARun(t *testing.T) {
	h := newFlowsTestHost("a", "b")
	h.put("b", run("r1", 10))
	c := NewFlowsController(h)

	var began *FlowEntry
	c.Begin("b", agentproto.FlowBegin{Change: "c1", Name: "Fix it", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, ID: "issue_1"}}, func(e *FlowEntry, err error) {
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		began = e
	})
	if began == nil || began.ServerID != "b" || len(c.Of(agentproto.FlowOwnerTask, "issue_1")) != 1 {
		t.Fatalf("the started run: %+v", began)
	}
	if f, _ := began.Whole(); f == nil {
		t.Fatal("a started run comes whole")
	}
	// One that a chat of the task started is the task's and the chat's.
	c.Begin("b", agentproto.FlowBegin{Change: "c2", Name: "Again", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: "s1", Task: agentproto.IssueRef{ID: "issue_1"}}}, nil)
	if task, chat := c.Of(agentproto.FlowOwnerTask, "issue_1"), c.Of(agentproto.FlowOwnerChat, "s1"); len(task) != 2 || len(chat) != 1 {
		t.Fatalf("the task has %d runs, its chat %d", len(task), len(chat))
	}

	var after *FlowEntry
	c.Act(agentproto.FlowAct{Flow: "r1", Do: agentproto.FlowDoPause, Text: "Lunch."}, func(e *FlowEntry, err error) { after = e })
	if after == nil || after.State != agentproto.FlowPaused || after.Why != "Lunch." || after.Acting() {
		t.Fatalf("paused: %+v", after)
	}
	if h.count("b agent.flow.act") != 1 || h.count("a agent.flow.act") != 0 {
		t.Fatalf("the call went to the wrong computer: %v", h.calls)
	}

	c.Act(agentproto.FlowAct{Flow: "r1", Do: agentproto.FlowDoEnd}, nil)
	var removed error = errors.New("not called")
	c.Remove("r1", func(err error) { removed = err })
	if _, ok := c.Get("r1"); removed != nil || ok {
		t.Fatalf("removed: %v, still there %v", removed, ok)
	}

	// The home of a run that is out of reach is not asked.
	h.hosts["b"] = false
	var away error
	c.Act(agentproto.FlowAct{Flow: began.ID, Do: agentproto.FlowDoPause}, func(_ *FlowEntry, err error) { away = err })
	if !errors.Is(away, ErrFlowHomeAway) {
		t.Fatalf("a computer out of reach: %v", away)
	}
}

// A saved Workflow shows at once, and a deleted one is gone at once.
func TestSavingAndDeletingAWorkflow(t *testing.T) {
	h := newFlowsTestHost("a")
	c := NewFlowsController(h)
	c.Templates()

	var saved agentproto.FlowTemplate
	c.SaveTemplate("a", agentproto.FlowTemplate{Name: "Mine"}, "First version.", func(out agentproto.FlowTemplateOutput, err error) {
		if err != nil {
			t.Fatalf("save: %v", err)
		}
		saved = out.Template
	})
	if got := c.Templates(); saved.ID == "" || got[0].Name != "Mine" || got[0].Version != 1 {
		t.Fatalf("after saving: %+v", got)
	}
	c.DeleteTemplate("a", saved.ID, func(err error) {
		if err != nil {
			t.Fatalf("delete: %v", err)
		}
	})
	if _, ok := c.Template("a", saved.ID); ok {
		t.Fatal("the deleted Workflow still shows")
	}
}

// A run can have begun as a Workflow that another computer keeps. It is found
// there, and what the run changes goes into none.
func TestTheWorkflowOfAnotherComputer(t *testing.T) {
	h := newFlowsTestHost("a", "b")
	h.templates["b"] = append(h.templates["b"], agentproto.FlowTemplate{ID: "wf-release", Name: "Release", Version: 3})
	project := &agentproto.IssueProject{ID: "p1"}
	from := func(id, home, tpl string) agentproto.Flow {
		return agentproto.Flow{FlowSummary: agentproto.FlowSummary{ID: id, Name: id, Template: tpl, TemplateHome: home, Project: project, UpdatedAtMs: 1}}
	}
	h.put("a", from("carried", "id-b", "wf-release"))
	h.put("a", from("lost", "", "wf-release"))
	h.put("b", from("own", "", "wf-release"))
	c := NewFlowsController(h)
	c.Templates()
	for id, want := range map[string]string{"carried": "Release b false", "lost": " a false", "own": "Release b true"} {
		e, ok := c.Get(id)
		if !ok {
			t.Fatalf("no run %s", id)
		}
		tpl, server, found := c.TemplateOf(e)
		_, there, goal := c.Goal(e)
		if got := strings.Join([]string{tpl.Name, server, map[bool]string{true: "true", false: "false"}[there && goal]}, " "); got != want || found != (tpl.Name != "") {
			t.Errorf("%s began as %q, not %q", id, got, want)
		}
	}
	if tpl, server, ok := c.TemplateOf(nil); ok || server != "" || tpl.ID != "" {
		t.Errorf("no run began as %+v of %q", tpl, server)
	}

	// Taking it along reads it whole, where it is kept.
	h.calls = nil
	c.WholeTemplate("b", "wf-release", func(tpl agentproto.FlowTemplate, err error) {
		if err != nil || tpl.Version != 3 {
			t.Errorf("read %+v, %v", tpl, err)
		}
	})
	if len(h.calls) != 1 || h.calls[0] != "b agent.flow.template.get" {
		t.Fatalf("it asked %v", h.calls)
	}
	h.hosts["b"] = false
	failed := false
	c.WholeTemplate("b", "wf-release", func(_ agentproto.FlowTemplate, err error) { failed = err != nil })
	if !failed {
		t.Error("a computer out of reach gave its Workflow")
	}
}
