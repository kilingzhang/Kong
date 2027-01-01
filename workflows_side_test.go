//go:build !ios && !android

package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/ui/kit"
)

// flowHome is the computer that keeps the Workflows and their runs in the
// tests of the Workflow side: the real rules, and nobody who does the work,
// so a run rests where a session would work or the user is asked.
type flowHome struct {
	// tell hands the app what this computer announces when a run changed.
	tell func(agentproto.FlowSummary)
	mu   sync.Mutex
	runs map[string]*flow.State
	// own are the Workflows of the user's own, as the rules keep them, and
	// kinds their own kinds of node.
	own   []agentproto.FlowTemplate
	kinds []agentproto.FlowKind
	// past are the versions of the user's own Workflows, by their ID, in the
	// order they were kept.
	past  map[string][]agentproto.FlowTemplate
	calls []string
	clock int64
	// chats counts the chats that were made for a run, and refuse is why none
	// is made.
	chats  int
	refuse error
	// means says what the words of the user stand for, as a model would. A
	// computer without one has none.
	means func(agentproto.FlowChoose) agentproto.FlowChosen
}

func (h *flowHome) templates() []agentproto.FlowTemplate {
	return append(slices.Clone(h.own), flow.BuiltIn()...)
}

// keep keeps a Workflow of the user's own as its next version.
func (h *flowHome) keep(t agentproto.FlowTemplate) agentproto.FlowTemplate {
	t.BuiltIn = false
	if i := slices.IndexFunc(h.own, func(o agentproto.FlowTemplate) bool { return o.ID == t.ID }); i >= 0 {
		t.Version = h.own[i].Version + 1
		h.own[i] = t
	} else {
		t.ID, t.Version = fmt.Sprintf("wf_%d", len(h.own)+1), 1
		h.own = append(h.own, t)
	}
	h.clock += 1_000
	t.ChangedAtMs = h.clock
	h.past[t.ID] = append(h.past[t.ID], t)
	return t
}

// view is a run as its computer shows it (flow.Module): a difference that
// its Workflow has too by now says so.
func (h *flowHome) view(id string) agentproto.Flow {
	st := h.runs[id]
	f := st.View()
	if i := slices.IndexFunc(h.own, func(t agentproto.FlowTemplate) bool { return t.ID == st.Start().Template }); i >= 0 {
		for j, fit := range f.Fits {
			ops, err := flow.Carry(st.Began(), st.Drawing(), h.own[i].Drawing, fit.Node)
			f.Fits[j].Kept = err == nil && len(ops) == 0
		}
	}
	return f
}

// begin starts a run once for each change. A Workflow that is asked for by its
// name is the project's version of it where there is one, and then the one for
// every project.
func (h *flowHome) begin(in agentproto.FlowBegin) (agentproto.Flow, error) {
	id := "run-" + in.Change
	if h.runs[id] != nil {
		return h.view(id), nil
	}
	all, at := h.templates(), -1
	for _, is := range []func(t agentproto.FlowTemplate) bool{
		func(t agentproto.FlowTemplate) bool {
			return in.Version == 0 && t.Base == in.Template && t.Project != nil && t.Project.ID == in.ProjectID
		},
		func(t agentproto.FlowTemplate) bool {
			return in.Version == 0 && t.Base == in.Template && t.Project == nil
		},
		func(t agentproto.FlowTemplate) bool { return t.ID == in.Template },
	} {
		if at = slices.IndexFunc(all, is); at >= 0 {
			break
		}
	}
	var t agentproto.FlowTemplate
	switch {
	case in.Drawing != nil && in.TemplateHome != "":
		t = agentproto.FlowTemplate{ID: in.Template, Version: in.Version, Name: in.Name} // it came with the start
	case at < 0 || in.Template == "":
		return agentproto.Flow{}, errors.New("no such Workflow")
	default:
		t = all[at]
	}
	if in.Drawing != nil {
		t.Drawing = *in.Drawing
	}
	start := agentproto.FlowStart{
		Owner: in.Owner, Name: cmp.Or(in.Name, t.Name), Wanted: in.Wanted, Template: t.ID, TemplateHome: in.TemplateHome, Version: t.Version, Drawing: t.Drawing.Clone(), Who: in.Who, Mode: in.Mode,
		Project: &agentproto.IssueProject{ID: in.ProjectID}, Folder: "/work/" + in.ProjectID, Worktree: in.Folder != agentproto.FlowFolderProject,
	}
	enter := agentproto.FlowEnter{Visit: "v1", Node: start.Drawing.Graph().Start(), Round: 1}
	if err := h.write(id, agentproto.IssueAuthor{Kind: agentproto.IssueByPerson},
		agentproto.FlowRecord{Kind: agentproto.FlowRecordStart, Start: &start}, agentproto.FlowRecord{Kind: agentproto.FlowRecordEnter, Enter: &enter}); err != nil {
		return agentproto.Flow{}, err
	}
	if err := h.settle(id); err != nil {
		return agentproto.Flow{}, err
	}
	return h.view(id), nil
}

func (h *flowHome) write(id string, by agentproto.IssueAuthor, recs ...agentproto.FlowRecord) error {
	st := h.runs[id]
	if st == nil {
		st = flow.NewState(id)
	}
	next := st.Clone()
	for _, rec := range recs {
		h.clock += 1_000
		rec.Seq, rec.AtMs, rec.By = next.LastSeq()+1, h.clock, by
		if err := next.Apply(rec); err != nil {
			return err
		}
	}
	h.runs[id] = next
	return nil
}

// settle does what Kong does by itself until the run waits for a session or
// for the user.
func (h *flowHome) settle(id string) error {
	kong := agentproto.IssueAuthor{Kind: agentproto.IssueByKong}
	for range 200 {
		var recs []agentproto.FlowRecord
		for _, t := range h.runs[id].Next() {
			var err error
			switch t.Kind {
			case flow.TodoNeeded, flow.TodoRule, flow.TodoFact:
				recs = []agentproto.FlowRecord{{Kind: agentproto.FlowRecordFact, Fact: &agentproto.FlowFact{Visit: t.Visit, Cond: t.Cond, OK: true}}}
			case flow.TodoFirst, flow.TodoAsk:
				wait := agentproto.FlowWaitUser
				if t.Kind == flow.TodoFirst {
					wait = agentproto.FlowWaitFirst
				}
				recs = []agentproto.FlowRecord{{Kind: agentproto.FlowRecordWait, Wait: &agentproto.FlowWait{Visit: t.Visit, For: wait, Text: t.Node.Work}}}
			case flow.TodoWork:
				recs = []agentproto.FlowRecord{{Kind: agentproto.FlowRecordWork, Work: &agentproto.FlowWork{
					Visit: t.Visit, State: agentproto.FlowWorkStarted, Session: &agentproto.SessionRef{SessionID: "sess-1"}, Agent: agentproto.EngineCodex,
				}}}
			case flow.TodoLeave:
				recs, err = h.runs[id].Leave(t)
			}
			if err != nil {
				return err
			}
			if len(recs) > 0 {
				break
			}
		}
		if len(recs) == 0 {
			return nil
		}
		if err := h.write(id, kong, recs...); err != nil {
			return err
		}
	}
	return fmt.Errorf("%s does not come to rest", id)
}

// act does what the user asks of a run.
func (h *flowHome) act(in agentproto.FlowAct) error {
	st := h.runs[in.Flow]
	if st == nil {
		return errors.New("no such run")
	}
	recs, err := flow.Act(st, in, in.Text)
	if err != nil {
		return err
	}
	if err := h.write(in.Flow, agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, recs...); err != nil {
		return err
	}
	return h.settle(in.Flow)
}

// finish ends the work of the node the run is at, as its session would, and
// tells the app.
func (h *flowHome) finish(t *testing.T, id, text string) {
	t.Helper()
	h.mu.Lock()
	for _, v := range h.runs[id].Active() {
		if v.Work != agentproto.FlowWorkStarted {
			continue
		}
		done := agentproto.FlowRecord{Kind: agentproto.FlowRecordWork, Work: &agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkDone, Text: text}}
		if err := h.write(id, agentproto.IssueAuthor{Kind: agentproto.IssueByKong}, done); err != nil {
			h.mu.Unlock()
			t.Fatal(err)
		}
	}
	err := h.settle(id)
	now := h.view(id).FlowSummary
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	h.tell(now)
}

func (h *flowHome) wait(t *testing.T, call string) string {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		h.mu.Lock()
		i := slices.IndexFunc(h.calls, func(s string) bool { return strings.HasPrefix(s, call) })
		got := ""
		if i >= 0 {
			got = h.calls[i]
			h.calls = slices.Delete(h.calls, i, i+1)
		}
		h.mu.Unlock()
		if i >= 0 {
			return got
		}
	}
	t.Fatalf("no call %q, calls: %q", call, h.calls)
	return ""
}

func (h *flowHome) state(id string) agentproto.Flow {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.view(id)
}

// flowButtonShows reports whether a button with a name can be pressed.
func flowButtonShows(tt *ui.Tester, name string) bool {
	n, ok := tt.AccessByRole(ui.RoleButton, name)
	return ok && !n.Disabled && n.Bounds.W > 0
}

// flowFieldHolds reports whether a field of the window holds a text: the name
// of a Workflow and the words about it are fields.
func flowFieldHolds(tt *ui.Tester, text string) bool {
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleTextField && n.Value == text && n.Bounds.W > 0 {
			return true
		}
	}
	return false
}

// serveFlows has the test gateway answer for the Workflows of this computer.
func serveFlows(gw *FakeGateway) *flowHome {
	h := &flowHome{runs: map[string]*flow.State{}, past: map[string][]agentproto.FlowTemplate{}, clock: time.Now().Add(-time.Minute).UnixMilli()}
	handle := func(method string, fn func(raw json.RawMessage) (any, error)) {
		gw.Handle(method, func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			if !strings.HasSuffix(method, ".list") && !strings.HasSuffix(method, ".get") && !strings.HasSuffix(method, ".shelf") {
				h.calls = append(h.calls, strings.TrimPrefix(method, "agent.")+" "+string(raw))
			}
			return fn(raw)
		})
	}
	view := func(id string) (agentproto.FlowOutput, error) {
		if h.runs[id] == nil {
			return agentproto.FlowOutput{}, errors.New("no such run")
		}
		return agentproto.FlowOutput{Flow: h.view(id)}, nil
	}
	handle("agent.flow.shelf", func(json.RawMessage) (any, error) {
		return agentproto.FlowShelfOutput{Templates: h.templates(), Kinds: slices.Clone(h.kinds), Chooses: h.means != nil}, nil
	})
	// The computer's model writes one line of code from whatever words.
	handle("agent.flow.write", func(raw json.RawMessage) (any, error) {
		var in agentproto.FlowWrite
		_ = json.Unmarshal(raw, &in)
		sc := agentproto.FlowScript{Code: `return { text: "tagged" };`}
		if in.Node.Script != nil {
			sc.Words = in.Node.Script.Words
		}
		return agentproto.FlowWriteOutput{Written: agentproto.FlowWritten{Script: &sc}}, nil
	})
	handle("agent.flow.kind.save", func(raw json.RawMessage) (any, error) {
		var in agentproto.FlowKindInput
		_ = json.Unmarshal(raw, &in)
		k := in.Kind
		if i := slices.IndexFunc(h.kinds, func(o agentproto.FlowKind) bool { return o.ID == k.ID }); i >= 0 {
			k.Version = h.kinds[i].Version + 1
			h.kinds[i] = k
		} else {
			k.ID, k.Version = fmt.Sprintf("kind_%d", len(h.kinds)+1), 1
			h.kinds = append(h.kinds, k)
		}
		return agentproto.FlowKindOutput{Kind: k}, nil
	})
	handle("agent.flow.template.save", func(raw json.RawMessage) (any, error) {
		var in agentproto.FlowTemplateSaveInput
		_ = json.Unmarshal(raw, &in)
		t := in.Template
		t.Changed, t.By, t.News = in.Changed, nil, nil
		if i := slices.IndexFunc(h.own, func(o agentproto.FlowTemplate) bool { return o.ID == t.ID }); i < 0 {
			t.ID = ""
		} else if t.Base = h.own[i].Base; !in.Place {
			t.Project = h.own[i].Project
		}
		t = h.keep(t)
		return agentproto.FlowTemplateOutput{Template: t, Marks: t.Drawing.Marks()}, nil
	})
	// As the rules take what a run did to a node into its Workflow
	// (flow.Module.Take).
	handle("agent.flow.template.take", func(raw json.RawMessage) (any, error) {
		var in agentproto.FlowTakeInput
		_ = json.Unmarshal(raw, &in)
		st := h.runs[in.Flow]
		if st == nil {
			return nil, errors.New("no such run")
		}
		i := slices.IndexFunc(h.own, func(o agentproto.FlowTemplate) bool { return o.ID == st.Start().Template })
		fits := st.Fits()
		j := slices.IndexFunc(fits, func(f agentproto.FlowFit) bool { return f.Node == in.Node })
		if i < 0 || j < 0 {
			return nil, errors.New("nothing to take")
		}
		t := h.own[i]
		ops, err := flow.Carry(st.Began(), st.Drawing(), t.Drawing, in.Node)
		if err == nil && len(ops) == 0 {
			err = errors.New("the Workflow has that already")
		}
		if err == nil {
			t.Drawing, err = flow.Edit(t.Drawing, ops)
		}
		if err != nil {
			return nil, err
		}
		t.Changed = flow.FitChanged(fits[j])
		t = h.keep(t)
		return agentproto.FlowTemplateOutput{Template: t, Marks: t.Drawing.Marks()}, nil
	})
	handle("agent.flow.template.delete", func(raw json.RawMessage) (any, error) {
		var in agentproto.FlowGetInput
		_ = json.Unmarshal(raw, &in)
		h.own = slices.DeleteFunc(h.own, func(o agentproto.FlowTemplate) bool { return o.ID == in.ID })
		return struct{}{}, nil
	})
	handle("agent.flow.list", func(json.RawMessage) (any, error) {
		var out agentproto.FlowListOutput
		for _, st := range h.runs {
			out.Flows = append(out.Flows, h.view(st.ID()).FlowSummary)
		}
		return out, nil
	})
	handle("agent.flow.get", func(raw json.RawMessage) (any, error) {
		var in agentproto.FlowGetInput
		_ = json.Unmarshal(raw, &in)
		return view(in.ID)
	})
	handle("agent.flow.template.get", func(raw json.RawMessage) (any, error) {
		var in agentproto.FlowTemplateGetInput
		_ = json.Unmarshal(raw, &in)
		for _, t := range h.templates() {
			if t.ID != in.ID {
				continue
			}
			out := agentproto.FlowTemplateOutput{Template: t}
			if in.Versions {
				out.Versions = slices.Clone(h.past[t.ID])
			}
			if i := slices.IndexFunc(h.past[t.ID], func(o agentproto.FlowTemplate) bool { return o.Version == in.Version }); in.Version > 0 && i >= 0 {
				out.Template = h.past[t.ID][i]
			}
			return out, nil
		}
		return nil, errors.New("no such Workflow")
	})
	handle("agent.flow.begin", func(raw json.RawMessage) (any, error) {
		var in agentproto.FlowBegin
		_ = json.Unmarshal(raw, &in)
		f, err := h.begin(in)
		return agentproto.FlowOutput{Flow: f}, err
	})
	handle("agent.flow.choose", func(raw json.RawMessage) (any, error) {
		var in agentproto.FlowChoose
		_ = json.Unmarshal(raw, &in)
		return h.means(in), nil
	})
	handle("agent.flow.act", func(raw json.RawMessage) (any, error) {
		var in agentproto.FlowAct
		_ = json.Unmarshal(raw, &in)
		if err := h.act(in); err != nil {
			return nil, err
		}
		return view(in.Flow)
	})
	return h
}

// TestWorkflowIsASideOfTheApp turns to Workflow from the column, starts a run
// with a message under the canvas, follows it as its computer reports, pauses
// it, opens a node's chat beside the canvas, and goes back and forward.
func TestWorkflowIsASideOfTheApp(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedPhoneBots(a, gw, testAssistant())
	h := serveFlows(gw)
	serveFlowChats(a, gw, h)
	// What this computer announces comes in as every other event of a server.
	h.tell = func(s agentproto.FlowSummary) {
		raw, _ := json.Marshal(s)
		if !a.chatCtrl().HandleAgentServerEvent("agent_flow_changed", raw) {
			t.Error("the app did not take the change of the run")
		}
	}
	settleTasks(tt)
	layout := a.wsCtrl().EnsureLayout

	clickNamed(t, tt, ui.RoleTab, tx.FlowTitle())
	waitTasks(t, tt, "the Workflows of Kong", func() bool { return tt.HasText(tx.FlowWordDevelopment()) && tt.HasText(tx.FlowWordSmallFix()) })
	if !layout().InWorkflows() || a.settings.Window.InWindowOpen {
		t.Fatalf("on the side %q", layout().Side())
	}
	if got := a.prefs.Interface.StartSide; got != kit.WindowKindWorkflows {
		t.Errorf("the next start opens on %q", got)
	}
	// The first Workflow shows on the canvas, with what it is for.
	if !flowFieldHolds(tt, tx.FlowAboutDevelopment()) || !tt.HasText(tx.FlowCanvas()) {
		t.Fatalf("no Workflow shows: %v", tt.Texts())
	}
	shotTasks(tt, "side-workflow")

	// Start opens a new chat of a project with the Workflow on: one sentence
	// starts it there, and the run is a line of its chat, which leads back to
	// the page.
	clickNamed(t, tt, ui.RoleButton, tx.FlowStart())
	waitTasks(t, tt, "the message box of a new chat", func() bool {
		return layout().Side() == "" && tt.HasText(tx.FlowBoxPlaceholder(tx.FlowWordDevelopment())) && tt.HasText("Kong")
	})
	tt.Type("Sign in with a passkey")
	settleTasks(tt)
	shotTasks(tt, "side-start")
	tt.Key(0, ui.KeyEnter)
	began := h.wait(t, "session.create")
	for _, want := range []string{`"template":"` + flow.BuiltInDevelopment + `"`, `"prompt":"Sign in with a passkey"`, `"project_id":"proj-1"`} {
		if !strings.Contains(began, want) {
			t.Fatalf("the start lacks %s: %s", want, began)
		}
	}
	line := tx.FlowTitle() + " " + tx.FlowWordDevelopment()
	waitTasks(t, tt, "the chat with its run", func() bool { return tt.HasText("Sign in with a passkey") && flowButtonShows(tt, line) })
	id := h.onlyRun(t)
	if o := h.state(id).Owner; o.Kind != agentproto.FlowOwnerChat || o.ID != "sess-new-1" {
		t.Fatalf("the run belongs to %+v", o)
	}
	if got := layout().Blocks[layout().ActiveWindow().FocusedBlockID].SessionID; got != "sess-new-1" {
		t.Fatalf("after the start the app shows the chat %q", got)
	}
	clickNamed(t, tt, ui.RoleButton, line)
	waitTasks(t, tt, "the opened line", func() bool { return flowButtonShows(tt, tx.FlowPhoneCanvas()) })
	clickNamed(t, tt, ui.RoleButton, tx.FlowPhoneCanvas())
	waitTasks(t, tt, "the run on the canvas", func() bool { return layout().InWorkflows() && tt.HasText(tx.FlowPause()) })
	if got := a.workflowsUI().Place(); got != "run\n"+id {
		t.Fatalf("the page shows %q", got)
	}
	shotTasks(tt, "side-run")

	// Its computer reports that the plan is written: the run asks the user.
	h.finish(t, id, "Two items.")
	asks := tx.FlowRunAsksAt(tx.FlowWordYouAgree())
	waitTasks(t, tt, "the question", func() bool { return tt.HasText(asks) })
	shotTasks(tt, "side-run-asks")

	// Pause and resume go to its computer.
	clickNamed(t, tt, ui.RoleButton, tx.FlowPause())
	if got := h.wait(t, "flow.act"); !strings.Contains(got, `"do":"pause"`) {
		t.Fatalf("pause was sent as %s", got)
	}
	waitTasks(t, tt, "the pause", func() bool { return tt.HasText(tx.FlowResume()) })
	if f := h.state(id); f.State != agentproto.FlowPaused {
		t.Fatalf("the run is %s", f.State)
	}
	clickNamed(t, tt, ui.RoleButton, tx.FlowResume())
	h.wait(t, "flow.act")
	waitTasks(t, tt, "the run going on", func() bool { return tt.HasText(tx.FlowPause()) })

	// The chat of a node opens beside the canvas, and the page stays.
	(&workflowsUIHost{a: a}).OpenChat(localServerID, agentproto.SessionRef{SessionID: "sess-1"})
	settleTasks(tt)
	if !layout().InWorkflows() || !tt.HasText("Fix the release script") || !tt.HasText(tx.FlowCanvas()) {
		t.Fatalf("the chat is not beside the canvas: %v", tt.Texts())
	}
	shotTasks(tt, "side-run-chat")
	(&workflowsUIHost{a: a}).OpenChat(localServerID, agentproto.SessionRef{SessionID: "gone"})
	waitTasks(t, tt, "word that the chat is gone", func() bool { return tt.HasText(tx.FlowSessionGone()) })

	// Back and forward walk what the app showed: the run, the chat it was
	// started in, and the Workflow before that.
	where := func() string {
		if settleTasks(tt); !layout().InWorkflows() {
			return "chats"
		}
		return strings.ReplaceAll(a.workflowsUI().Place(), "\n", " ")
	}
	shelf := "workflow " + localServerID + " " + flow.BuiltInDevelopment
	for _, want := range []string{"chats", shelf} {
		if !a.chatCtrl().NavigateHistory(-1) {
			t.Fatal("there is no way back")
		}
		if got := where(); got != want {
			t.Fatalf("back at %q, want %q", got, want)
		}
	}
	for _, want := range []string{"chats", "run " + id} {
		if !a.chatCtrl().NavigateHistory(1) {
			t.Fatal("there is no way forward")
		}
		if got := where(); got != want {
			t.Fatalf("forward at %q, want %q", got, want)
		}
	}
	if !tt.HasText("Sign in with a passkey") || !tt.HasText(tx.FlowPause()) {
		t.Fatalf("forward shows %v", tt.Texts())
	}

	// In a window as narrow as a phone the chat of the node is a page of its
	// own, and going back from it shows the run as a phone does: its small
	// map and its nodes as a list, with the canvas a press on the map away.
	tt.Resize(420, 800)
	settleTasks(tt)
	if !layout().InWorkflows() || !tt.HasText("Two PRs are ready for review. Nothing else needs you.") {
		t.Fatalf("the narrow window shows %v", tt.Texts())
	}
	shotTasks(tt, "side-narrow-chat")
	back := tx.WorkspaceToggleChangesTooltip()
	if a.wsCtrl().UsesPhoneSessionRoot() {
		back = tx.NavBack()
	}
	clickNamed(t, tt, ui.RoleButton, back)
	settleTasks(tt)
	if !layout().InWorkflows() || !tt.HasText("Sign in with a passkey") || !tt.HasText(tx.FlowPhoneCanvas()) || tt.HasText(tx.FlowCanvas()) {
		t.Fatalf("back from the chat the narrow window shows %v", tt.Texts())
	}
	if !tt.HasText(tx.FlowWordPlan()) || !tt.HasText(tx.FlowWordYouAgree()) || !tt.HasText("Two items.") {
		t.Fatalf("the nodes of the run do not show as a list: %v", tt.Texts())
	}
	shotTasks(tt, "side-narrow")
	clickNamed(t, tt, ui.RoleButton, tx.FlowPhoneCanvas())
	waitTasks(t, tt, "the canvas of the narrow window", func() bool { return tt.HasText(tx.FlowCanvas()) && tt.HasText(tx.FlowPhoneNodes()) })
	shotTasks(tt, "side-narrow-canvas")
	clickNamed(t, tt, ui.RoleButton, tx.FlowPhoneNodes())
	waitTasks(t, tt, "the nodes as a list again", func() bool { return tt.HasText(tx.FlowPhoneCanvas()) && !tt.HasText(tx.FlowCanvas()) })
	// Under the bar of the narrow window the page keeps its own buttons.
	clickNamed(t, tt, ui.RoleButton, tx.FlowPause())
	if got := h.wait(t, "flow.act"); !strings.Contains(got, `"do":"pause"`) {
		t.Fatalf("in the narrow window pause was sent as %s", got)
	}
	waitTasks(t, tt, "the pause in the narrow window", func() bool { return tt.HasText(tx.FlowResume()) })
	clickNamed(t, tt, ui.RoleButton, tx.FlowResume())
	h.wait(t, "flow.act")
	waitTasks(t, tt, "the narrow run going on", func() bool { return tt.HasText(tx.FlowPause()) })
	if a.wsCtrl().UsesPhoneSessionRoot() {
		// The way back leads to the phone's home. The list is the second
		// page of its Tasks tab: the top bar names both pages, and the orb of
		// the dock starts a run there. It has the runs, and the Workflows
		// beside them.
		ws := a.wsCtrl()
		clickNamed(t, tt, ui.RoleButton, tx.NavBack())
		settleTasks(tt)
		if !ws.NavA.PhoneOnSessionList || tt.HasText(tx.FlowPhoneCanvas()) {
			t.Fatalf("back from the run the phone shows %v", tt.Texts())
		}
		clickNamed(t, tt, ui.RoleTab, tx.IssuesTitle())
		settleTasks(tt)
		clickNamed(t, tt, ui.RoleButton, tx.FlowTitle())
		waitTasks(t, tt, "the list of the phone", func() bool { return tt.HasText(tx.FlowListWaiting()) && tt.HasText("Sign in with a passkey") })
		if ws.PhoneShell.Tab != kit.PhoneTabTasks || !ws.PhoneShell.WorkflowsPage {
			t.Fatalf("the phone is on tab %v, Workflow page %v: %v", ws.PhoneShell.Tab, ws.PhoneShell.WorkflowsPage, tt.Texts())
		}
		if !flowButtonShows(tt, tx.FlowListStart()) {
			t.Fatalf("the orb does not start a Workflow: %v", tt.Texts())
		}
		shotTasks(tt, "side-phone-runs")
		clickNamed(t, tt, ui.RoleButton, tx.FlowListFlows())
		waitTasks(t, tt, "the Workflows of the phone", func() bool { return tt.HasText(tx.FlowListBuiltIn()) && !tt.HasText(tx.FlowListWaiting()) })
		shotTasks(tt, "side-phone-list")
		clickNamed(t, tt, ui.RoleButton, tx.IssuesTitle())
		settleTasks(tt)
		if ws.PhoneShell.WorkflowsPage || tt.HasText(tx.FlowListBuiltIn()) {
			t.Fatalf("a press on Tasks keeps the Workflow page: %v", tt.Texts())
		}
		if !flowButtonShows(tt, tx.IssuesNew()) {
			t.Fatalf("the orb does not make a task: %v", tt.Texts())
		}
		shotTasks(tt, "side-phone-tasks")
		clickNamed(t, tt, ui.RoleButton, tx.FlowTitle())
		waitTasks(t, tt, "the Workflow page again", func() bool { return tt.HasText(tx.FlowListBuiltIn()) })
		// A run opens as a screen again, and a Workflow does too.
		clickNamed(t, tt, ui.RoleButton, tx.FlowWordResearch())
		waitTasks(t, tt, "a Workflow as a screen", func() bool {
			return tt.HasText(tx.FlowPhoneCanvas()) && flowButtonShows(tt, tx.FlowStart())
		})
		if ws.NavA.PhoneOnSessionList || !layout().InWorkflows() {
			t.Fatalf("the Workflow did not open as a screen: %v", tt.Texts())
		}
		shotTasks(tt, "side-phone-workflow")
		clickNamed(t, tt, ui.RoleButton, tx.NavBack())
		waitTasks(t, tt, "the list after the Workflow", func() bool { return tt.HasText(tx.FlowListBuiltIn()) })
		if ws.PhoneShell.Tab != kit.PhoneTabTasks || !ws.PhoneShell.WorkflowsPage {
			t.Fatalf("back from the Workflow the phone is on tab %v, Workflow page %v", ws.PhoneShell.Tab, ws.PhoneShell.WorkflowsPage)
		}
		clickNamed(t, tt, ui.RoleButton, tx.FlowListRuns())
		settleTasks(tt)
		clickNamed(t, tt, ui.RoleButton, "Sign in with a passkey")
		waitTasks(t, tt, "the run as a screen", func() bool { return tt.HasText(tx.FlowPhoneCanvas()) && tt.HasText(tx.FlowPause()) })
	}
	tt.Resize(1280, 820)
	settleTasks(tt)

	// A Workflow of Kong is changed on its canvas: a Check from the corner
	// stands alone and has nothing to judge by, so the strip says what is to be
	// put right, and no message starts it. The page asks where the change
	// counts, and for this project it is the project's own version from then on.
	pressNamed := func(name string) {
		t.Helper()
		for _, n := range tt.AccessAll() {
			if n.Name == name && (n.Role == ui.RoleButton || n.Role == ui.RoleMenuItem || n.Role == ui.RoleMenuButton) && !n.Disabled && n.Bounds.W > 0 {
				tt.ClickAt(ui.Point{X: n.Bounds.X + n.Bounds.W/2, Y: n.Bounds.Y + n.Bounds.H/2})
				settleTasks(tt)
				return
			}
		}
		t.Fatalf("nothing to press named %q; texts=%v", name, tt.Texts())
	}
	place := func() string { return a.workflowsUI().Place() }
	clickNamed(t, tt, ui.RoleButton, tx.FlowListFlows())
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.FlowWordSmallFix())
	waitTasks(t, tt, "the small fix", func() bool { return flowFieldHolds(tt, tx.FlowAboutSmallFix()) })
	clickNamed(t, tt, ui.RoleButton, tx.FlowAddNode())
	waitTasks(t, tt, "the kinds of node", func() bool { return tt.HasText(tx.FlowMenuSay()) || tt.HasText(tx.FlowKindCheck()) })
	pressNamed(tx.FlowKindCheck())
	waitTasks(t, tt, "the question where the change counts", func() bool {
		return flowButtonShows(tt, tx.FlowPlaceOnly("Kong")) && tt.HasText(tx.FlowMarksCount(2))
	})
	for _, n := range tt.AccessAll() {
		if n.Name == tx.FlowStart() && n.Role == ui.RoleButton && n.Bounds.W > 0 && !n.Disabled {
			t.Error("a Workflow that does not add up can be started")
		}
	}
	h.mu.Lock()
	if len(h.own) != 0 || len(h.calls) != 0 {
		t.Errorf("a change nobody placed was sent as %v", h.calls)
	}
	h.mu.Unlock()
	shotTasks(tt, "side-edit-added")
	clickNamed(t, tt, ui.RoleButton, tx.FlowPlaceOnly("Kong"))
	got := h.wait(t, "flow.template.save")
	for _, want := range []string{`"base":"` + flow.BuiltInSmallFix + `"`, `"project":{"id":"proj-1"`, `"kind":"check"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("the project's version was kept without %s: %s", want, got)
		}
	}
	waitTasks(t, tt, "the version of the project", func() bool {
		return place() == "workflow\n"+localServerID+"\nwf_1" && !flowButtonShows(tt, tx.FlowPlaceOnly("Kong"))
	})
	clickNamed(t, tt, ui.RoleTextField, tx.FlowFieldCommand())
	tt.Type("go test ./...")
	tt.Key(0, ui.KeyEnter)
	settleTasks(tt)
	if got := h.wait(t, "flow.template.save"); !strings.HasSuffix(got, `"changed":"Changed what a node is judged by."}`) || !strings.Contains(got, `"command":"go test ./..."`) || !strings.Contains(got, `"id":"wf_1"`) {
		t.Fatalf("the command was kept as %s", got)
	}
	// One mark is left, and the strip says it in words.
	waitTasks(t, tt, "the mark that is left", func() bool { return !tt.HasText(tx.FlowMarksCount(2)) && tt.HasText(tx.FlowMarkUnreached()) })
	shotTasks(tt, "side-edit-written")

	// A dragged node stays where it is let go, its computer keeps that, and it
	// can be taken back.
	var canvas ui.Rect
	for _, n := range tt.AccessAll() {
		if n.Name == tx.FlowCanvas() && n.Bounds.W > 0 {
			canvas = n.Bounds
		}
	}
	// The nodes are painted, so the test does not know where one stands: it
	// drags from points along the row where the flow begins until one moved.
	moved := ""
drag:
	for _, dy := range []float32{0, -24, 24, -48, 48} {
		for x := canvas.X + 150; x < canvas.X+canvas.W-200; x += 60 {
			y := canvas.Y + canvas.H/2 + dy
			tt.Press(ui.Point{X: x, Y: y}, 0)
			tt.MoveTo(ui.Point{X: x + 10, Y: y + 40})
			tt.MoveTo(ui.Point{X: x + 20, Y: y + 110})
			tt.Release(ui.Point{X: x + 20, Y: y + 110})
			settleTasks(tt)
			h.mu.Lock()
			i := slices.IndexFunc(h.calls, func(s string) bool { return strings.HasPrefix(s, "flow.template.save") })
			if i >= 0 {
				moved = h.calls[i]
				h.calls = slices.Delete(h.calls, i, i+1)
			}
			h.mu.Unlock()
			if moved != "" {
				break drag
			}
		}
	}
	if !strings.HasSuffix(moved, `"changed":"Moved a node."}`) {
		t.Fatalf("no node was moved on the canvas: %q", moved)
	}
	shotTasks(tt, "side-edit-moved")
	clickNamed(t, tt, ui.RoleButton, tx.FlowUndo())
	if got := h.wait(t, "flow.template.save"); !strings.Contains(got, `"id":"wf_1"`) || !strings.HasSuffix(got, `"changed":"Took the last change back."}`) {
		t.Fatalf("undo was kept as %s", got)
	}
	// Going back leads to the run, not to Kong's own: the page is at the same
	// place, with the version of the project.
	if !a.chatCtrl().NavigateHistory(-1) {
		t.Fatal("there is no way back from the changed Workflow")
	}
	if settleTasks(tt); a.workflowsUI().Place() != "run\n"+id {
		t.Fatalf("back from the changed Workflow the page shows %q", a.workflowsUI().Place())
	}

	// The Workflow is named where its name stands.
	if !a.chatCtrl().NavigateHistory(1) {
		t.Fatal("there is no way forward to the changed Workflow")
	}
	waitTasks(t, tt, "the changed Workflow again", func() bool { return place() == "workflow\n"+localServerID+"\nwf_1" })
	clickNamed(t, tt, ui.RoleTextField, tx.FlowNameField())
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("Quick fix")
	tt.Key(0, ui.KeyEnter)
	settleTasks(tt)
	if got := h.wait(t, "flow.template.save"); !strings.HasSuffix(got, `"changed":"Renamed the Workflow."}`) || !strings.Contains(got, `"name":"Quick fix"`) || !strings.Contains(got, `"id":"wf_1"`) {
		t.Fatalf("the name was kept as %s", got)
	}
	waitTasks(t, tt, "the new name in the list", func() bool { return tt.HasText("Quick fix") })

	// A node of the user's own is made from the menu of kinds: its sheet lies
	// over the app, the computer writes the code from the sentence, and the
	// kind that is kept puts a node of it on the canvas.
	clickNamed(t, tt, ui.RoleButton, tx.FlowAddNode())
	waitTasks(t, tt, "the menu of kinds", func() bool { return flowButtonShows(tt, tx.FlowOwnMake()) })
	tt.Type("Tag the build")
	pressNamed(tx.FlowOwnMake())
	waitTasks(t, tt, "the sheet of a node of the user's own", func() bool { return tt.HasText(tx.FlowOwnTitle()) && flowFieldHolds(tt, "Tag the build") })
	// The sheet's name is the last field with that name: the panel of the
	// picked node under it has one too.
	var name *ui.AccessInfo
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleTextField && n.Name == tx.FlowFieldName() && n.Bounds.W > 0 {
			name = &n
		}
	}
	if name == nil {
		t.Fatalf("the sheet has no field for the name; texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: name.Bounds.X + name.Bounds.W/2, Y: name.Bounds.Y + name.Bounds.H/2})
	tt.Type("Tag build")
	settleTasks(tt)
	pressNamed(tx.FlowWriteCode())
	if got := h.wait(t, "flow.write"); !strings.Contains(got, `"id":"~kind"`) || !strings.Contains(got, `"words":"Tag the build"`) || !strings.Contains(got, `"template":"wf_1"`) {
		t.Fatalf("writing the code was asked as %s", got)
	}
	waitTasks(t, tt, "the code in the sheet", func() bool { return flowFieldHolds(tt, `return { text: "tagged" };`) })
	shotTasks(tt, "side-own-sheet")
	pressNamed(tx.FlowOwnKeep())
	if got := h.wait(t, "flow.kind.save"); !strings.Contains(got, `"name":"Tag build"`) || !strings.Contains(got, `"code":"return { text: \"tagged\" };"`) {
		t.Fatalf("the kind was kept as %s", got)
	}
	if got := h.wait(t, "flow.template.save"); !strings.HasSuffix(got, `"changed":"Added a node."}`) || !strings.Contains(got, `"own":"kind_1"`) || !strings.Contains(got, `"id":"wf_1"`) {
		t.Fatalf("the node of the kind was kept as %s", got)
	}
	waitTasks(t, tt, "the sheet gone and the node picked", func() bool { return !tt.HasText(tx.FlowOwnTitle()) && flowButtonShows(tt, tx.FlowOwnChange()) })
	shotTasks(tt, "side-own-node")

	// A new Workflow is asked for over the list and shows once it is drawn, here
	// by hand; it is taken away from its menu, after a yes.
	clickNamed(t, tt, ui.RoleButton, tx.FlowNew())
	settleTasks(tt)
	pressNamed(tx.FlowMakeByHand())
	if got := h.wait(t, "flow.template.save"); !strings.HasSuffix(got, `"changed":"Made the Workflow."}`) {
		t.Fatalf("the new Workflow was kept as %s", got)
	}
	waitTasks(t, tt, "the new Workflow", func() bool {
		return place() == "workflow\n"+localServerID+"\nwf_2" && flowFieldHolds(tt, tx.FlowWordNewWorkflow())
	})
	shotTasks(tt, "side-new")
	pressNamed(tx.FlowMore())
	for _, name := range []string{tx.FlowMenuRename(), tx.FlowCopy(), tx.FlowMenuRuns(), tx.FlowEditDelete()} {
		if _, ok := tt.AccessByRole(ui.RoleMenuItem, name); !ok {
			t.Fatalf("the menu of the Workflow lacks %q: %v", name, tt.Texts())
		}
	}
	shotTasks(tt, "side-menu")
	clickNamed(t, tt, ui.RoleMenuItem, tx.FlowEditDelete())
	settleTasks(tt)
	waitTasks(t, tt, "the question before a Workflow is taken away", func() bool { return tt.HasText(tx.FlowDeleteText()) })
	shotTasks(tt, "side-delete")
	pressNamed(tx.FlowEditDelete())
	if got := h.wait(t, "flow.template.delete"); !strings.Contains(got, `"id":"wf_2"`) {
		t.Fatalf("taking the Workflow away was sent as %s", got)
	}
	waitTasks(t, tt, "the Workflow gone", func() bool {
		return !strings.HasSuffix(place(), "wf_2") && !flowFieldHolds(tt, tx.FlowWordNewWorkflow()) && !tt.HasText(tx.FlowDeleteText())
	})
	if got := place(); !strings.HasPrefix(got, "workflow\n") && !strings.HasPrefix(got, "run\n") {
		t.Fatalf("after a Workflow was taken away the page shows %q", got)
	}

	// The next start opens on the side, with the run still there.
	a.layout = nil
	a.openLastSide()
	if settleTasks(tt); !layout().InWorkflows() || !tt.HasText("Sign in with a passkey") {
		t.Errorf("after a restart the app shows %v", tt.Texts())
	}
}

// TestWorkflowListsWhatARunChanged follows a run that the session of its plan
// fitted to the work, in the window of the app: the strip counts what the run
// changed, the list says who did it and why, "From now on" writes the change
// into the Workflow as its next version, a press puts the node back, and the
// versions of the Workflow say where the change came from.
func TestWorkflowListsWhatARunChanged(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedPhoneBots(a, gw, testAssistant())
	h := serveFlows(gw)
	h.tell = func(s agentproto.FlowSummary) {
		raw, _ := json.Marshal(s)
		if !a.chatCtrl().HandleAgentServerEvent("agent_flow_changed", raw) {
			t.Error("the app did not take the change of the run")
		}
	}

	// A Workflow of the user's own, and a run of it whose plan is under way.
	const id, why = "run-1", "Only settings change: nothing to review."
	h.mu.Lock()
	own := h.keep(agentproto.FlowTemplate{Name: "Release", About: "Plan, build, check, and ship.", Drawing: flow.BuiltIn()[0].Drawing.Clone(), Changed: "Made the Workflow."})
	start := agentproto.FlowStart{
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Name: "Ship 2.1", Wanted: "Ship version 2.1.", Template: own.ID, Version: own.Version, Drawing: own.Drawing.Clone(),
		Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex}, Project: &agentproto.IssueProject{ID: "proj-1"}, Folder: "/work/proj-1", Worktree: true,
	}
	enter := agentproto.FlowEnter{Visit: "v1", Node: start.Drawing.Graph().Start(), Round: 1}
	err := h.write(id, agentproto.IssueAuthor{Kind: agentproto.IssueByPerson},
		agentproto.FlowRecord{Kind: agentproto.FlowRecordStart, Start: &start}, agentproto.FlowRecord{Kind: agentproto.FlowRecordEnter, Enter: &enter})
	if err == nil {
		err = h.settle(id)
	}
	// The session of the plan leaves the review out, and says why.
	if err == nil {
		err = h.write(id, agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: "sess-1", Name: "Release · Plan"}, agentproto.FlowRecord{
			Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{Ops: []agentproto.FlowOp{{Op: agentproto.FlowOpOff, ID: "review"}}, Why: why},
		})
	}
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	settleTasks(tt)

	clickNamed(t, tt, ui.RoleTab, tx.FlowTitle())
	waitTasks(t, tt, "the run in the list", func() bool { return flowButtonShows(tt, "Ship 2.1") })
	clickNamed(t, tt, ui.RoleButton, "Ship 2.1")
	count := tx.FlowFitsCount(1)
	waitTasks(t, tt, "the count of what the run changed", func() bool { return flowButtonShows(tt, count) })
	if got := a.workflowsUI().Place(); got != "run\n"+id {
		t.Fatalf("the page shows %q", got)
	}
	if tt.HasText(tx.FlowFitsHint()) {
		t.Fatal("the list is open before it was asked for")
	}

	// The list names the node whose session did it, with its words. Escape
	// shuts it wherever the focus is.
	said := tx.FlowFitSaid(tx.FlowWordPlan(), why)
	clickNamed(t, tt, ui.RoleButton, count)
	waitTasks(t, tt, "the list", func() bool { return tt.HasText(tx.FlowFitsHint()) && tt.HasText(said) })
	if !flowButtonShows(tt, tx.FlowFitBringBack()) || !flowButtonShows(tt, tx.FlowFitAlways()) || !flowButtonShows(tt, tx.FlowFitsOpen()) || tt.HasText(tx.FlowFitKept()) {
		t.Fatalf("the list shows %v", tt.Texts())
	}
	shotTasks(tt, "side-fits")
	tt.Key(0, ui.KeyEscape)
	waitTasks(t, tt, "the list shut", func() bool { return !tt.HasText(tx.FlowFitsHint()) })
	clickNamed(t, tt, ui.RoleButton, count)
	waitTasks(t, tt, "the list again", func() bool { return tt.HasText(said) })

	// From now on: the Workflow's computer keeps its next version, and the
	// line says the Workflow has it.
	clickNamed(t, tt, ui.RoleButton, tx.FlowFitAlways())
	if got := h.wait(t, "flow.template.take"); !strings.Contains(got, `"flow":"`+id+`"`) || !strings.Contains(got, `"node":"review"`) {
		t.Fatalf("from now on was sent as %s", got)
	}
	waitTasks(t, tt, "the change in the Workflow", func() bool { return tt.HasText(tx.FlowFitKept()) && !flowButtonShows(tt, tx.FlowFitAlways()) })
	h.mu.Lock()
	kept := h.own[0]
	h.mu.Unlock()
	if review, _ := kept.Drawing.Node("review"); kept.Version != 2 || !review.Off || kept.Changed != "From a run: left out Review." {
		t.Fatalf("the Workflow is version %d, review off=%v, changed %q", kept.Version, review.Off, kept.Changed)
	}
	shotTasks(tt, "side-fits-kept")

	// A press puts the node back into this run: nothing is left to list.
	clickNamed(t, tt, ui.RoleButton, tx.FlowFitBringBack())
	if got := h.wait(t, "flow.act"); !strings.Contains(got, `"do":"restore"`) || !strings.Contains(got, `"node":"review"`) {
		t.Fatalf("bringing the node back was sent as %s", got)
	}
	waitTasks(t, tt, "the run as it began", func() bool { return !flowButtonShows(tt, count) && !tt.HasText(said) })
	if f := h.state(id); len(f.Fits) != 0 {
		t.Fatalf("the run still differs in %v", f.Fits)
	}

	// The versions of the Workflow say that one came from a run, in the
	// reader's language.
	clickNamed(t, tt, ui.RoleButton, tx.FlowListFlows())
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, "Release")
	waitTasks(t, tt, "the Workflow", func() bool { return a.workflowsUI().Place() == "workflow\n"+localServerID+"\n"+own.ID })
	more := slices.IndexFunc(tt.AccessAll(), func(n ui.AccessInfo) bool { return n.Name == tx.FlowMore() && !n.Disabled && n.Bounds.W > 0 })
	if more < 0 {
		t.Fatalf("the Workflow has no menu: %v", tt.Texts())
	}
	at := tt.AccessAll()[more].Bounds
	tt.ClickAt(ui.Point{X: at.X + at.W/2, Y: at.Y + at.H/2})
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleMenuItem, tx.FlowVersions())
	settleTasks(tt)
	from := tx.FlowChangedRunOut(tx.FlowWordReview())
	waitTasks(t, tt, "the versions", func() bool {
		return tt.HasText(tx.FlowVersionHint()) && tt.HasText(from) && tt.HasText(tx.FlowVersionN(1))
	})
	shotTasks(tt, "side-versions")
}
