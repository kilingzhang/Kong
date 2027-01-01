//go:build !ios && !android

package workflows

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

var tx = locales.In("zh-Hans")

var testNow = time.Date(2026, 12, 27, 15, 30, 0, 0, time.Local)

const (
	devRemote = "dev-remote"
	devMac    = "dev"
)

// script says how what a run waits for turns out. Left empty, the run goes
// straight through: the work gets done, the facts hold, the user agrees.
type script struct {
	// busy are the nodes whose work goes on, and asks those whose question
	// waits for the user.
	busy, asks map[string]bool
	// fails is what a command printed when a condition does not hold, ""
	// when it holds.
	fails func(node string, cond, round int) string
	// finds is what a reviewer found, nil for nothing.
	finds func(node string, round int) *agentproto.FlowVerdict
	// unneeded are the nodes that are only needed at times, and are not now.
	unneeded map[string]bool
	// hold has the work of a node go on in a round, as busy does in all.
	hold func(node string, round int) bool
	// comes is what became of what a node waits for: nothing yet while it is
	// Pending, which every such wait is that has no entry.
	comes map[string]agentproto.FlowFact
}

// play is a script in which the work of some nodes goes on.
func play(busy ...string) *script {
	sc := &script{busy: map[string]bool{}, asks: map[string]bool{}, unneeded: map[string]bool{}}
	for _, node := range busy {
		sc.busy[node] = true
	}
	return sc
}

// asking has nodes wait for the user's answer.
func (sc *script) asking(nodes ...string) *script {
	for _, node := range nodes {
		sc.asks[node] = true
	}
	return sc
}

// fakeHome is a computer that keeps runs. The runs follow the same rules as
// at their real home; a script stands in for the agents and the user.
type fakeHome struct {
	id      string
	runs    map[string]*flow.State
	scripts map[string]*script
	own     []agentproto.FlowTemplate
	// past are the versions of the user's own Workflows, by their ID, in the
	// order they were kept.
	past map[string][]agentproto.FlowTemplate
	// kinds are the user's own kinds of node, with those taken out of the
	// menu, which keep their IDs.
	kinds []agentproto.FlowKind
	// clock is the time of the last record, and pace how far apart records
	// are.
	clock, pace int64
	// often says how many runs made a change in the same way, by habit, and
	// declined the changes the user did not want in a Workflow.
	often    map[string]int
	declined map[string]bool
	// bare is a Kong that knows no Workflows yet.
	bare bool
	// reach is where services outside reach this computer, if they do.
	reach string
}

// testKey is the key in the addresses of the sample runs.
const testKey = "q7Yw2mXc0aVfR9sLk3Tz"

// habit names what a run did to a node, as the rules tell the same change
// in another run by (flow.Module): here by the node and what became of it.
func habit(f agentproto.FlowFit) string { return f.How + ":" + f.Node }

// goal is the Workflow of the user's own that takes what a run changed, as
// the rules find it (flow.Module.Take): the one it began as, or the version
// its project has of one that comes with Kong. at is -1 while the project
// has none; ok is false where nothing takes a change.
func (h *fakeHome) goal(st *flow.State) (at int, ok bool) {
	start := st.Start()
	if i := slices.IndexFunc(h.own, func(t agentproto.FlowTemplate) bool { return t.ID == start.Template }); i >= 0 {
		return i, true
	}
	if t, known := h.template(start.Template); !known || !t.BuiltIn || start.Project == nil || start.Project.ID == "" {
		return -1, false
	}
	return h.versionFor(start.Template, start.Project.ID), true
}

// versionFor is the own version a project has of a Workflow, or -1.
func (h *fakeHome) versionFor(base, project string) int {
	if i := slices.IndexFunc(h.own, func(t agentproto.FlowTemplate) bool {
		return t.Base == base && t.Project != nil && t.Project.ID == project
	}); i >= 0 {
		return i
	}
	return slices.IndexFunc(h.own, func(t agentproto.FlowTemplate) bool { return t.Base == base && t.Project == nil })
}

// fakeApp is the app around the Workflow side, and the computers of the user.
type fakeApp struct {
	store   *agentchat.FlowsController
	homes   map[string]*fakeHome
	devices []Device
	away    map[string]bool
	calls   []string
	refuse  error
	unread  error // reading a Workflow fails so
	opened  []string
	doing   map[string]string // what the agents of nodes say they do, by their sessions
	toasts  []string
	loaded  []string            // the computers whose agents were asked for
	reads   int                 // how often a Workflow was read whole
	agents  map[string][]string // the agents of a computer, where they are not the usual ones
	picking bool                // a press in the picker of an agent leaves it open
	menus   map[string]func() []kit.ActionSheetItem
	screen  *screen
	me      kit.UserPicture
	// moves draws with motion, which most tests do without, and sides counts
	// how often the app was turned to the Workflow side.
	moves bool
	sides int
	// written is the code the computer's model writes from words, and tried
	// what a trial comes to.
	written agentproto.FlowWritten
	tried   agentproto.FlowTried
	// ctl is the page, and at the project new chats go to. box and picked are
	// the project and the Workflow of the new chat that was opened last, boxes
	// counts them, and tasks are the tasks one was opened for.
	ctl    *Controller
	at     place
	box    place
	picked agentchat.FlowPick
	boxes  int
	tasks  []string
	asks   int
	// means says what words under a question or in a message box stand for, as
	// the computer's model does. Without it the computer has none.
	// chose are the choices it was asked to make.
	means func(in agentproto.FlowChoose) agentproto.FlowChosen
	chose []agentproto.FlowChoose
	// draws is what that model makes of a sentence about a drawing, and drew
	// what it was asked. holds keeps answers back until letGo.
	draws func(in agentproto.FlowDraw) (agentproto.FlowDrawn, error)
	drew  []agentproto.FlowDraw
	holds bool
	held  []func()
	// beside is the chat beside the canvas.
	beside fakeTalk
	// later is how far the app's clock went on.
	later time.Duration
	// shows are the pictures that were opened, and hidden those that are not
	// there any more.
	shows   []string
	hidden  map[string]bool
	samples map[[2]int]ui.ImageSource
}

func newFakeApp() *fakeApp {
	a := &fakeApp{homes: map[string]*fakeHome{}, away: map[string]bool{}, menus: map[string]func() []kit.ActionSheetItem{}}
	for _, id := range []string{devRemote, devMac} {
		a.homes[id] = &fakeHome{id: id, runs: map[string]*flow.State{}, scripts: map[string]*script{}, clock: testNow.Add(-40 * time.Minute).UnixMilli(), pace: 47_000}
		a.devices = append(a.devices, Device{ServerID: id, ID: "hostid:" + id, Label: id, Here: id == devRemote})
	}
	a.at = place{server: devRemote, project: "p-kong"}
	a.store = agentchat.NewFlowsController(&fakeStoreHost{a})
	return a
}

var (
	byYou  = agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	byKong = agentproto.IssueAuthor{Kind: agentproto.IssueByKong}
)

// write applies records to a run, all or none.
func (h *fakeHome) write(id string, by agentproto.IssueAuthor, recs ...agentproto.FlowRecord) error {
	st := h.runs[id]
	if st == nil {
		st = flow.NewState(id)
	}
	next := st.Clone()
	for _, rec := range recs {
		h.clock += h.pace
		rec.Seq, rec.AtMs, rec.By = next.LastSeq()+1, h.clock, by
		if err := next.Apply(rec); err != nil {
			return err
		}
	}
	h.runs[id] = next
	return nil
}

func (h *fakeHome) must(id string, by agentproto.IssueAuthor, recs []agentproto.FlowRecord, err error) {
	if err == nil {
		err = h.write(id, by, recs...)
	}
	if err != nil {
		panic(fmt.Sprintf("%s: %v", id, err))
	}
}

// start begins a run of a drawing and lets it go as far as its script does.
func (h *fakeHome) start(id string, start agentproto.FlowStart, sc *script) {
	if start.Owner.Kind == "" {
		start.Owner.Kind = agentproto.FlowOwnerTrial
	}
	h.must(id, byYou, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordStart, Start: &start}}, nil)
	enter := agentproto.FlowEnter{Visit: "v1", Node: start.Drawing.Graph().Start(), Round: 1}
	h.must(id, byKong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordEnter, Enter: &enter}}, nil)
	if sc == nil {
		sc = play()
	}
	h.scripts[id] = sc
	h.go_(id)
}

// finish ends the work that is under way and that the script does not hold.
func (h *fakeHome) finish(id string) {
	sc := h.scripts[id]
	for _, v := range h.runs[id].Active() {
		if v.Work != agentproto.FlowWorkStarted || sc.busy[v.Node] || sc.hold != nil && sc.hold(v.Node, v.Round) {
			continue
		}
		if sc.finds != nil {
			if verdict := sc.finds(v.Node, v.Round); verdict != nil {
				verdict.Visit = v.ID
				h.must(id, byKong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordVerdict, Verdict: verdict}}, nil)
			}
		}
		h.must(id, byKong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordWork, Work: &agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkDone, Text: left[v.Node], Shown: h.leaves(v.Node)}}}, nil)
	}
}

// go_ does what the run asks for until it asks for nothing more.
func (h *fakeHome) go_(id string) {
	h.finish(id)
	for range 400 {
		acted := false
		for _, t := range h.runs[id].Next() {
			if h.act(id, t) {
				acted = true
				break
			}
		}
		if !acted {
			return
		}
	}
	panic(id + " does not come to rest")
}

// act does one thing the run asks for, as the engine does with real agents.
func (h *fakeHome) act(id string, t flow.Todo) bool {
	sc := h.scripts[id]
	v, _ := h.runs[id].Visit(t.Visit)
	rec := func(r agentproto.FlowRecord) { h.must(id, byKong, []agentproto.FlowRecord{r}, nil) }
	switch t.Kind {
	case flow.TodoNeeded:
		rec(agentproto.FlowRecord{Kind: agentproto.FlowRecordFact, Fact: &agentproto.FlowFact{Visit: t.Visit, Cond: agentproto.FlowCondNeeded, OK: !sc.unneeded[t.Node.ID]}})
	case flow.TodoRule:
		rec(agentproto.FlowRecord{Kind: agentproto.FlowRecordFact, Fact: &agentproto.FlowFact{Visit: t.Visit, Cond: agentproto.FlowCondRule, OK: true}})
	case flow.TodoFact:
		if t.Condition.Kind == agentproto.FlowFactEvent {
			f, known := sc.comes[t.Node.ID]
			if !known {
				f = agentproto.FlowFact{Pending: true}
			}
			if f.Pending && t.Pending {
				return false // it is still waited for
			}
			f.Visit, f.Cond = t.Visit, t.Cond
			rec(agentproto.FlowRecord{Kind: agentproto.FlowRecordFact, Fact: &f})
			if f.Pending {
				rec(agentproto.FlowRecord{Kind: agentproto.FlowRecordWait, Wait: &agentproto.FlowWait{Visit: t.Visit, For: agentproto.FlowWaitFact, Text: cmp.Or(f.Output, t.Condition.Words)}})
			}
			return true
		}
		out := ""
		if sc.fails != nil {
			out = sc.fails(t.Node.ID, t.Cond, v.Round)
		}
		ok := out == ""
		if ok && t.Condition.Kind == agentproto.FlowFactItems {
			out = agentproto.FlowWhyItemsDone.Text("3")
		}
		rec(agentproto.FlowRecord{Kind: agentproto.FlowRecordFact, Fact: &agentproto.FlowFact{Visit: t.Visit, Cond: t.Cond, OK: ok, Output: out, DurationMs: 8_000 + int64(t.Cond)*23_000}})
	case flow.TodoFirst, flow.TodoAsk:
		wait := agentproto.FlowWaitUser
		if t.Kind == flow.TodoFirst {
			wait = agentproto.FlowWaitFirst
		}
		text := t.Node.Work
		if t.Kind == flow.TodoFirst && t.Node.Reaches {
			text = agentproto.FlowWhyReaches.Text(t.Node.Name)
		}
		if t.Condition.UsesUser() {
			text = agentproto.FlowWhyLookAs.Text(t.Condition.Sense.WatchedName())
		}
		rec(agentproto.FlowRecord{Kind: agentproto.FlowRecordWait, Wait: &agentproto.FlowWait{Visit: t.Visit, For: wait, Text: text}})
		if !sc.asks[t.Node.ID] {
			recs, err := h.runs[id].Answer(t.Visit, agentproto.FlowExitOK, "", nil, nil)
			h.must(id, byYou, recs, err)
		}
	case flow.TodoWork:
		work := agentproto.FlowWork{Visit: t.Visit, State: agentproto.FlowWorkStarted, Session: &agentproto.SessionRef{SessionID: "s-" + t.Node.ID}, Agent: agentproto.EngineCodex}
		if t.Node.Who != nil && len(t.Node.Who.Hive) > 0 {
			work.Hive = "hive-" + t.Node.ID
		}
		rec(agentproto.FlowRecord{Kind: agentproto.FlowRecordWork, Work: &work})
		h.finish(id)
	case flow.TodoLeave:
		recs, err := h.runs[id].Leave(t)
		h.must(id, byKong, recs, err)
	default:
		return false
	}
	return true
}

// leaveShown is what the sessions of the sample runs leave for the user to read.
var leaveShown = map[string]agentproto.FlowShown{
	"plan": {
		Short: "登录之后先重新取一次令牌，页面等它取到再往下走，这样就不会闪退了。",
		Items: []agentproto.FlowItem{
			{Text: "登录成功后重新读取令牌", Proof: "单元测试覆盖过期和缺失两种情况"},
			{Text: "首页等令牌取到再显示", Proof: "在模拟器里登录 20 次都不闪退"},
			{Text: "取不到时说明原因并让人重试", Proof: "断网时能看到提示和「重试」"},
		},
		Leaves: "不动注册和找回密码。预计改 4 个文件。",
	},
	"build": {
		Short: "登录后不再闪退：页面会等令牌取到，取不到时会说明原因并给出「重试」。",
		Pictures: []agentproto.FlowPicture{
			{Path: "/work/kong-wf/shots/sign-in.png"}, {Path: "/work/kong-wf/shots/home.png"}, {Path: "/work/kong-wf/shots/retry.png"}, {Path: "/work/kong-wf/shots/desktop.png"},
		},
	},
	"merge": {Short: "已合并进 main。"},
}

func (h *fakeHome) leaves(node string) *agentproto.FlowShown {
	if s, ok := leaveShown[node]; ok {
		return s.Clone()
	}
	return nil
}

// left is what the sessions of the sample runs say when they are through.
var left = map[string]string{
	"plan":   "Three items: read the token again after signing in, keep the screen open while it loads, and a test on the simulator.",
	"build":  "All three items are done. The token is read again in session.go, and the screen waits for it.",
	"review": "The change does what was agreed.",
	"merge":  "Merged into main.",
}

func (h *fakeHome) view(id string) agentproto.Flow {
	st := h.runs[id]
	f := st.View()
	f.Home = "hostid:" + h.id
	if f.State != agentproto.FlowOver && f.Drawing.Calls() {
		f.Hook = &agentproto.BotWebhook{Path: flow.HookPath + id, Key: testKey, URL: h.reach}
		if h.reach != "" {
			f.Hook.URL += f.Hook.Path
		}
	}
	// As the rules show a run (flow.Module): a difference that its Workflow
	// has too by now says so, and one that enough runs made, which the user
	// did not say no to, says how many did. The rules say that only where
	// something takes the change; this computer says it of every run, so
	// that the app is seen to offer nothing where nothing takes it.
	i, _ := h.goal(st)
	for j, fit := range f.Fits {
		if i >= 0 {
			ops, err := flow.Carry(st.Began(), st.Drawing(), h.own[i].Drawing, fit.Node)
			f.Fits[j].Kept = err == nil && len(ops) == 0
		}
		if !f.Fits[j].Kept && !h.declined[habit(fit)] {
			f.Fits[j].Runs = h.often[habit(fit)]
		}
	}
	return f
}

// keep keeps a Workflow of the user's own as its next version, a minute
// after the one before.
func (h *fakeHome) keep(t agentproto.FlowTemplate) agentproto.FlowTemplate {
	if i := slices.IndexFunc(h.own, func(o agentproto.FlowTemplate) bool { return o.ID == t.ID }); i >= 0 {
		t.Version = h.own[i].Version + 1
		h.own[i] = t
	} else {
		t.ID, t.Version = fmt.Sprintf("wf_%d", len(h.own)+1), 1
		h.own = append(h.own, t)
	}
	if h.past == nil {
		h.past = map[string][]agentproto.FlowTemplate{}
	}
	t.ChangedAtMs = testNow.Add(time.Duration(len(h.past[t.ID])-30) * time.Minute).UnixMilli()
	kept := t
	kept.Drawing = t.Drawing.Clone()
	h.past[t.ID] = append(h.past[t.ID], kept)
	return t
}

func (h *fakeHome) templates() []agentproto.FlowTemplate {
	return append(slices.Clone(h.own), flow.BuiltIn()...)
}

// menu are the kinds of node the user keeps here, by name.
func (h *fakeHome) menu() []agentproto.FlowKind {
	out := slices.DeleteFunc(slices.Clone(h.kinds), func(k agentproto.FlowKind) bool { return k.DeletedAtMs != 0 })
	slices.SortFunc(out, func(a, b agentproto.FlowKind) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// ownNode gives a node of a kind of the user's own what the kind has now, as
// the rules do when a Workflow is kept (flow.Module.SaveTemplate): the
// script, the exits it lacks, and what the fields it was not given hold at
// first. A node whose kind is not here is of no kind from then on.
func (h *fakeHome) ownNode(n *agentproto.FlowNode) {
	if n.Own == "" {
		return
	}
	i := slices.IndexFunc(h.kinds, func(k agentproto.FlowKind) bool { return k.ID == n.Own && k.DeletedAtMs == 0 })
	if i < 0 {
		if n.Script != nil && strings.TrimSpace(n.Script.Code) != "" {
			n.Own = ""
		}
		return
	}
	k := h.kinds[i]
	sc := k.Script
	n.Kind, n.Script = agentproto.FlowNodeScript, &sc
	for _, e := range k.Exits {
		if !slices.ContainsFunc(n.Exits, func(o agentproto.FlowExit) bool { return o.ID == e.ID }) {
			n.Exits = append(n.Exits, e)
		}
	}
	for _, f := range k.Fields {
		if _, set := n.Fields[f.ID]; !set {
			if n.Fields == nil {
				n.Fields = map[string]string{}
			}
			n.Fields[f.ID] = f.Default
		}
	}
}

func (h *fakeHome) template(id string) (agentproto.FlowTemplate, bool) {
	all := h.templates()
	i := slices.IndexFunc(all, func(t agentproto.FlowTemplate) bool { return t.ID == id })
	if i < 0 {
		return agentproto.FlowTemplate{}, false
	}
	return all[i], true
}

type fakeStoreHost struct{ a *fakeApp }

func (h *fakeStoreHost) NormalizeServerID(id string) string   { return id }
func (h *fakeStoreHost) HasControlBackendFor(sid string) bool { return !h.a.away[sid] }
func (h *fakeStoreHost) HasServer(sid string) bool            { return h.a.homes[sid] != nil }
func (h *fakeStoreHost) ServerIDForDevice(id string) string   { return strings.TrimPrefix(id, "hostid:") }
func (h *fakeStoreHost) RunAgentRPC(fn func()) {
	if h.a.holds {
		h.a.held = append(h.a.held, fn)
		return
	}
	fn()
}
func (h *fakeStoreHost) PostUIUpdate(fn func()) { fn() }
func (h *fakeStoreHost) InvalidateAllWindows()  {}
func (h *fakeStoreHost) ServerIDs() (out []string) {
	for _, d := range h.a.devices {
		if !h.a.away[d.ServerID] {
			out = append(out, d.ServerID)
		}
	}
	return out
}

// begin starts a run as the rules do: the project's own version runs in place
// of the Workflow asked for, unless that very version is.
func (h *fakeHome) begin(in agentproto.FlowBegin) (string, error) {
	t, ok := h.template(in.Template)
	if in.Drawing != nil {
		// It was changed on the canvas, or comes from another computer.
		t, ok = agentproto.FlowTemplate{ID: in.Template, Version: in.Version, Drawing: *in.Drawing}, ok || in.TemplateHome != ""
	}
	if !ok {
		return "", errors.New("no such Workflow")
	}
	if i := h.versionFor(t.ID, in.ProjectID); i >= 0 && in.Version == 0 {
		t = h.own[i]
	}
	id := "run-" + in.Change
	start := agentproto.FlowStart{
		Owner: in.Owner, Name: in.Name, Wanted: in.Wanted, Template: t.ID, TemplateHome: in.TemplateHome, Version: t.Version, Drawing: t.Drawing.Clone(), Who: in.Who, Mode: in.Mode, Chosen: in.Chosen,
		Project: &agentproto.IssueProject{ID: in.ProjectID}, Folder: "/work/" + in.ProjectID, Worktree: in.Folder != agentproto.FlowFolderProject,
	}
	// It begins now, and the plan is the first thing that takes time.
	h.clock, h.pace = testNow.Add(-30*time.Second).UnixMilli(), 2_000
	h.start(id, start, play("plan"))
	return id, nil
}

func (h *fakeStoreHost) CallServerNode(_ context.Context, sid, method string, params, out any) error {
	a, home := h.a, h.a.homes[sid]
	if !strings.HasSuffix(method, ".list") && !strings.HasSuffix(method, ".get") && !strings.HasSuffix(method, ".shelf") && !strings.HasSuffix(method, ".choose") && !strings.HasSuffix(method, ".draw") {
		raw, _ := json.Marshal(params)
		a.calls = append(a.calls, strings.TrimPrefix(method, "agent.flow.")+" "+string(raw))
		if a.refuse != nil {
			return a.refuse
		}
	}
	if home.bare {
		return errors.New("unknown method " + method)
	}
	switch method {
	case "agent.flow.list":
		o := out.(*agentproto.FlowListOutput)
		for id := range home.runs {
			o.Flows = append(o.Flows, home.view(id).FlowSummary)
		}
	case "agent.flow.shelf":
		o := out.(*agentproto.FlowShelfOutput)
		o.Templates, o.Kinds, o.Chooses = home.templates(), home.menu(), a.means != nil
	case "agent.flow.get":
		id := params.(agentproto.FlowGetInput).ID
		if home.runs[id] == nil {
			return errors.New("no such run")
		}
		out.(*agentproto.FlowOutput).Flow = home.view(id)
	case "agent.flow.template.get":
		in := params.(agentproto.FlowTemplateGetInput)
		a.reads++
		if a.unread != nil {
			return a.unread
		}
		t, ok := home.template(in.ID)
		if !ok {
			return errors.New("no such Workflow")
		}
		o := out.(*agentproto.FlowTemplateOutput)
		if o.Template = t; in.Versions {
			// Every version, the newest first, as the rules list them.
			o.Versions = slices.Clone(home.past[t.ID])
			slices.Reverse(o.Versions)
			if len(o.Versions) == 0 {
				o.Versions = []agentproto.FlowTemplate{t}
			}
		}
	case "agent.flow.begin":
		id, err := home.begin(params.(agentproto.FlowBegin))
		if err != nil {
			return err
		}
		out.(*agentproto.FlowOutput).Flow = home.view(id)
	case "agent.flow.act":
		in := params.(agentproto.FlowAct)
		st := home.runs[in.Flow]
		if st == nil {
			return errors.New("no such run")
		}
		recs, err := flow.Act(st, in, strings.TrimSpace(in.Text))
		if err == nil {
			err = home.write(in.Flow, byYou, recs...)
		}
		if err != nil {
			return err
		}
		home.go_(in.Flow)
		out.(*agentproto.FlowOutput).Flow = home.view(in.Flow)
	case "agent.flow.make_tasks":
		in := params.(agentproto.FlowFileInput)
		for _, ref := range in.Findings {
			n := int64(13 + len(home.runs[in.Flow].Filed()))
			filed := agentproto.FlowFiled{FlowFindingRef: ref, Issue: agentproto.IssueRef{Device: devRemote, ID: fmt.Sprint("task-", n), Number: n}}
			if err := home.write(in.Flow, byYou, agentproto.FlowRecord{Kind: agentproto.FlowRecordFiled, Filed: &filed}); err != nil {
				return err
			}
		}
		out.(*agentproto.FlowFileOutput).Flow = home.view(in.Flow)
	case "agent.flow.choose":
		if a.means == nil {
			return &kongproto.APIError{Code: kongproto.ErrCodeNotSupported, Message: "no AI provider"}
		}
		a.chose = append(a.chose, params.(agentproto.FlowChoose))
		*out.(*agentproto.FlowChosen) = a.means(params.(agentproto.FlowChoose))
	case "agent.flow.draw":
		in := params.(agentproto.FlowDraw)
		a.drew = append(a.drew, in)
		if a.draws == nil {
			return errors.New("the model has no answer")
		}
		drawn, err := a.draws(in)
		if err != nil {
			return err
		}
		*out.(*agentproto.FlowDrawn) = drawn
	case "agent.flow.remove":
		delete(home.runs, params.(agentproto.FlowGetInput).ID)
	case "agent.flow.template.save":
		// As the rules keep one: a Workflow that is not the user's own becomes
		// a new one of theirs, an own one gets its next version.
		in := params.(agentproto.FlowTemplateSaveInput)
		t := in.Template
		t.BuiltIn, t.Changed, t.Drawing = false, in.Changed, t.Drawing.Clone()
		for i := range t.Drawing.Nodes {
			home.ownNode(&t.Drawing.Nodes[i])
		}
		t = home.keep(t)
		o := out.(*agentproto.FlowTemplateOutput)
		o.Template, o.Marks = t, t.Drawing.Marks()
	case "agent.flow.template.take":
		// As the rules take a run's change into its Workflow
		// (flow.Module.Take).
		in := params.(agentproto.FlowTakeInput)
		st := home.runs[in.Flow]
		if st == nil {
			return errors.New("no such run")
		}
		i, takes := home.goal(st)
		fits := st.Fits()
		j := slices.IndexFunc(fits, func(f agentproto.FlowFit) bool { return f.Node == in.Node })
		if !takes || j < 0 {
			return errors.New("nothing to take")
		}
		var t agentproto.FlowTemplate
		if i >= 0 {
			t = home.own[i]
		} else {
			// One of Kong's is not changed: the run's project gets its own
			// version of it first, as Kong has it.
			t, _ = home.template(st.Start().Template)
			t.Base, t.ID, t.BuiltIn, t.Project, t.Changed = t.ID, "", false, &agentproto.IssueProject{ID: st.Start().Project.ID}, agentproto.FlowChangedForProject
			t = home.keep(t)
		}
		ops, err := flow.Carry(st.Began(), st.Drawing(), t.Drawing, in.Node)
		if err == nil && len(ops) == 0 {
			err = errors.New("the Workflow has that already")
		}
		if err == nil {
			t.Drawing, err = flow.Edit(t.Drawing, ops)
		}
		if err != nil {
			return err
		}
		t.Changed = flow.FitChanged(fits[j])
		t = home.keep(t)
		o := out.(*agentproto.FlowTemplateOutput)
		o.Template, o.Marks = t, t.Drawing.Marks()
	case "agent.flow.template.decline":
		// As the rules remember a no (flow.Module.Decline): the change is
		// offered no more, to this run and to the others.
		in := params.(agentproto.FlowTakeInput)
		st := home.runs[in.Flow]
		if st == nil {
			return errors.New("no such run")
		}
		fits := st.Fits()
		j := slices.IndexFunc(fits, func(f agentproto.FlowFit) bool { return f.Node == in.Node })
		if _, takes := home.goal(st); !takes || j < 0 {
			return errors.New("nothing to say no to")
		}
		if home.declined == nil {
			home.declined = map[string]bool{}
		}
		home.declined[habit(fits[j])] = true
		out.(*agentproto.FlowOutput).Flow = home.view(in.Flow)
	case "agent.flow.kind.save":
		// As the rules keep one: with a name and a script, a new one under
		// an ID of its own, else its next version.
		k := params.(agentproto.FlowKindInput).Kind
		if k.Name == "" || strings.TrimSpace(k.Script.Code) == "" {
			return errors.New("a kind of node has a name and a script")
		}
		if i := slices.IndexFunc(home.kinds, func(o agentproto.FlowKind) bool { return o.ID == k.ID }); i >= 0 {
			k.Version, k.DeletedAtMs = home.kinds[i].Version+1, 0
			home.kinds[i] = k
		} else {
			k.ID, k.Version = fmt.Sprintf("kind_%d", len(home.kinds)+1), 1
			home.kinds = append(home.kinds, k)
		}
		out.(*agentproto.FlowKindOutput).Kind = k
	case "agent.flow.kind.delete":
		id := params.(agentproto.FlowGetInput).ID
		i := slices.IndexFunc(home.kinds, func(o agentproto.FlowKind) bool { return o.ID == id && o.DeletedAtMs == 0 })
		if i < 0 {
			return errors.New("no such kind of node")
		}
		home.kinds[i].DeletedAtMs = 1
	case "agent.flow.write":
		out.(*agentproto.FlowWriteOutput).Written = a.written
	case "agent.flow.try":
		out.(*agentproto.FlowTryOutput).Tried = a.tried
	case "agent.flow.template.delete":
		id := params.(agentproto.FlowGetInput).ID
		home.own = slices.DeleteFunc(home.own, func(o agentproto.FlowTemplate) bool { return o.ID == id })
	}
	return nil
}

func (a *fakeApp) Flows() *agentchat.FlowsController { return a.store }
func (a *fakeApp) Rev() uint64                       { return 0 }
func (a *fakeApp) Devices() []Device {
	return slices.DeleteFunc(slices.Clone(a.devices), func(d Device) bool { return a.away[d.ServerID] })
}
func (a *fakeApp) Computer(ref string) (Device, bool) {
	for _, d := range a.devices {
		if ref == d.ID || ref == d.Label {
			d.Away = a.away[d.ServerID]
			return d, true
		}
	}
	return Device{ID: ref, Label: "Unnamed", Away: true}, false
}
func (a *fakeApp) ServerLabel(sid string) string { return sid }
func (a *fakeApp) Projects(sid string) []Project {
	if sid == devMac {
		return []Project{{ID: "p-site", Name: "website"}}
	}
	return []Project{{ID: "p-kong", Name: "Kong"}, {ID: "p-site", Name: "website"}}
}

func (a *fakeApp) UserPicture() kit.UserPicture { return a.me }
func (a *fakeApp) Moved()                       {}
func (a *fakeApp) Settled()                     {}
func (a *fakeApp) ShowSide()                    { a.sides++ }
func (a *fakeApp) OpenOwner(sid string, o agentproto.FlowOwner) {
	a.opened = append(a.opened, sid+":"+o.Kind+":"+o.ID)
}
func (a *fakeApp) TaskNamed(ref agentproto.IssueRef) (name, title string) {
	return agentproto.TaskName(cmp.Or(ref.Number, 12), cmp.Or(ref.Device, "dev-remote")), "Export as a table"
}
func (a *fakeApp) TaskHome() string                                 { return devMac }
func (a *fakeApp) HasOwner(_ string, o agentproto.FlowOwner) bool   { return o.ID != "gone" }
func (a *fakeApp) Doing(_ string, ref agentproto.SessionRef) string { return a.doing[ref.SessionID] }
func (a *fakeApp) OpenChat(sid string, ref agentproto.SessionRef) {
	a.opened = append(a.opened, sid+" "+ref.SessionID)
}
func (a *fakeApp) QueueToast(kind, title, detail string) {
	a.toasts = append(a.toasts, strings.TrimSuffix(kind+" "+title+": "+detail, ": "))
}
func (a *fakeApp) FormatError(err error) string { return err.Error() }
func (a *fakeApp) LoadAgents(sid string)        { a.loaded = append(a.loaded, sid) }
func (a *fakeApp) Agents(sid string) []string {
	if has := a.agents[sid]; has != nil {
		return has
	}
	return []string{agentproto.EngineCodex, agentproto.EngineClaude, agentproto.EngineGrok}
}

func (a *fakeApp) ModelWords(_ string, who agentproto.FlowAgent) string {
	return strings.Trim(who.Model+" · "+who.Effort, " ·")
}

// RenderAgentFields reads every field the app's picker reads, and a press on
// it picks Codex with nothing else, as the user would in the picker.
func (a *fakeApp) RenderAgentFields(_ kit.Palette, o kit.ModelRuntimeFieldsOpts) {
	words, name := strings.TrimSpace(kit.EngineName(*o.Engine)+" "+*o.Model+" "+*o.Effort+" "+*o.ServiceTier), "agent-fields"
	if o.RuntimeMode != nil {
		words = strings.TrimSpace(words + " " + *o.RuntimeMode)
	} else {
		name = o.Key
	}
	ui.ButtonBase().Key(name).Label(name).OnClick(func() {
		*o.Engine, *o.Model, *o.Effort, *o.ServiceTier = agentproto.EngineCodex, "", "", ""
		if o.Picker != nil {
			o.Picker.Open = a.picking
		}
	}).Children(func() { ui.Text(words).Style(style.FontSize(kit.FontBody)) })
}
func (a *fakeApp) AttachMenu(_ kit.Palette, btn ui.Element, key, _ string, build func() []kit.ActionSheetItem) {
	a.menus[key] = build
}
func (a *fakeApp) AttachContextMenu(_ kit.Palette, _ ui.Element, key, _ string, build func() []kit.ActionSheetItem) {
	a.menus["press:"+key] = build
}

// StartRun stands in for opening a new chat: its message box is where send
// writes.
func (a *fakeApp) StartRun(serverID, projectID string, pick agentchat.FlowPick) {
	a.box, a.picked = place{server: serverID, project: projectID}, pick
	a.boxes++
}
func (a *fakeApp) StartTask(issueID string) { a.tasks = append(a.tasks, issueID) }

// send writes what is wanted into the message box that was opened last. A chat
// opens with a run in it.
func (a *fakeApp) send(wanted string) (run string) {
	at := agentchat.FlowPlace{ServerID: a.box.server, ProjectID: a.box.project}
	if a.box == (place{}) {
		at = agentchat.FlowPlace{ServerID: a.at.server, ProjectID: a.at.project}
	}
	in, ready := a.ctl.FlowBegin(tx, at, a.picked)
	if offer, ok := a.ctl.FlowOffer(tx, at, a.picked); !ready || !ok || offer.Broken != "" {
		return ""
	}
	a.asks++
	in.Change, in.Name, in.Wanted, in.ProjectID = fmt.Sprintf("chat%d", a.asks), wanted, wanted, at.ProjectID
	in.Owner = agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: "s-" + in.Change, Title: wanted}
	raw, _ := json.Marshal(in)
	a.calls = append(a.calls, "chat "+string(raw))
	home := a.homes[at.ServerID]
	id, err := home.begin(in)
	if err != nil {
		a.QueueToast("error", "chat", err.Error())
		return ""
	}
	a.ctl.FlowBegan(at, a.picked, home.view(id))
	return id
}
func (a *fakeApp) StartsIn() (string, Project) {
	for _, p := range a.Projects(a.at.server) {
		if p.ID == a.at.project {
			return a.at.server, p
		}
	}
	return a.at.server, Project{}
}

func (a *fakeApp) AgentTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return kit.AgentChatTones(0, t, p)
}
func (a *fakeApp) Material() int { return 0 }
func (a *fakeApp) Motion() int {
	if a.moves {
		return int(kit.MotionNatural)
	}
	return int(kit.MotionOff)
}
func (a *fakeApp) MonoFontFamily() string { return "" }
func (a *fakeApp) RenderText(source string, tone style.Color) {
	ui.Text(source).Style(style.FontSize(kit.FontBody), style.LineHeight(1.5), style.TextColor(tone))
}
func (a *fakeApp) Picture(ref PictureRef) kit.Picture {
	if a.hidden[ref.Path] {
		return kit.Picture{Gone: true}
	}
	w, h := 170, 340
	if strings.Contains(ref.Path, "desktop") {
		w, h = 520, 330
	}
	size := [2]int{w, h}
	if a.samples[size] == nil {
		if a.samples == nil {
			a.samples = map[[2]int]ui.ImageSource{}
		}
		a.samples[size] = samplePicture(w, h)
	}
	return kit.Picture{Src: a.samples[size], W: float32(w), H: float32(h)}
}
func (a *fakeApp) OpenPictures(refs []PictureRef, index int) {
	a.shows = append(a.shows, fmt.Sprintf("%d of %d: %s", index, len(refs), refs[index].Path))
}

// samplePicture is a screen of an app, more or less.
func samplePicture(w, h int) ui.ImageSource {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fill := func(x0, y0, x1, y1 int, c color.RGBA) {
		draw.Draw(img, image.Rect(x0, y0, x1, y1), image.NewUniform(c), image.Point{}, draw.Src)
	}
	fill(0, 0, w, h, color.RGBA{250, 249, 246, 255})
	fill(0, 0, w, 34, color.RGBA{233, 231, 225, 255})
	fill(14, 12, 70, 22, color.RGBA{120, 118, 112, 255})
	for i, y := 0, 52; y < h-20; i, y = i+1, y+44 {
		fill(14, y, w-14, y+34, color.RGBA{255, 255, 255, 255})
		fill(24, y+10, 24+(w-60)/(1+i%3), y+15, color.RGBA{90, 88, 84, 255})
		fill(24, y+21, 24+(w-60)/2, y+25, color.RGBA{190, 188, 182, 255})
	}
	var out bytes.Buffer
	_ = png.Encode(&out, img)
	src, _ := ui.DecodeImage(out.Bytes())
	return src
}

// moved has a run go on at its home after its script changed, and tells the
// app as the computer does.
func (a *fakeApp) moved(id string) {
	home := a.homes[devRemote]
	home.go_(id)
	raw, _ := json.Marshal(home.view(id).FlowSummary)
	a.store.HandleServerEvent(devRemote, "agent_flow_changed", raw)
}

func (a *fakeApp) takeCalls() []string {
	calls := a.calls
	a.calls = nil
	return calls
}

// pick runs the item of a menu that a button opens.
func (a *fakeApp) pick(t *testing.T, key, label string) {
	t.Helper()
	if build := a.menus[key]; build != nil {
		for _, it := range build() {
			if it.Label == label && it.Run != nil {
				it.Run()
				return
			}
		}
		t.Fatalf("menu %q has no %q", key, label)
	}
	s := a.screen
	if s == nil || !s.opens(key) {
		t.Fatalf("no menu %q, have %v", key, a.menus)
	}
	s.line(label)
}

// opens has a menu of the page open, and reports whether there is one.
func (s *screen) opens(key string) bool {
	slot := &s.ctl.openMenu
	if s.ctl.openMenu == switchMenu {
		slot = &s.ctl.innerMenu
	}
	*slot = key
	s.settle()
	if len(s.menuItems()) > 0 {
		return true
	}
	*slot = ""
	s.settle()
	return false
}

// menuItems are the lines of the menu that is open, from the top.
func (s *screen) menuItems() []ui.AccessInfo {
	var out []ui.AccessInfo
	for _, n := range s.AccessAll() {
		if n.Role == ui.RoleMenuItem && n.Bounds.W > 0 {
			out = append(out, n)
		}
	}
	return out
}

// line presses a line of the menu that is open.
func (s *screen) line(label string) {
	s.t.Helper()
	for _, n := range s.menuItems() {
		if n.Name == label && !n.Disabled {
			s.ClickAt(ui.Point{X: n.Bounds.X + n.Bounds.W/2, Y: n.Bounds.Y + n.Bounds.H/2})
			s.settle()
			return
		}
	}
	s.t.Fatalf("the menu has no %q, it has %q", label, s.menuNames())
}

// says are those lines with what stands at their end, and a star at what is
// picked.
func (s *screen) says() string {
	var out []string
	for _, n := range s.menuItems() {
		word := n.Name
		if n.Description != "" {
			word += " (" + n.Description + ")"
		}
		if n.Checked {
			word += "*"
		}
		out = append(out, word)
	}
	return strings.Join(out, " | ")
}

func (s *screen) menuNames() []string {
	var out []string
	for _, n := range s.menuItems() {
		out = append(out, n.Name)
	}
	return out
}

// inRow is where a row of the list stands.
func (s *screen) inRow(name string) ui.Rect {
	s.t.Helper()
	for _, n := range s.AccessAll() {
		if n.Role == ui.RoleButton && n.Name == name && n.Bounds.W > listW-30 {
			return n.Bounds
		}
	}
	s.t.Fatalf("the list has no row %q", name)
	return ui.Rect{}
}

// rightPress presses a row of the list with the other button of the mouse, near
// its left end, and returns where.
func (s *screen) rightPress(name string) (x, y float32) {
	s.t.Helper()
	b := s.inRow(name)
	x, y = b.X+40, b.Y+b.H/2
	s.RightClickAt(ui.Point{X: x, Y: y})
	s.settle()
	return x, y
}

// pressMore presses the button that a row of the list has at its end while the
// pointer is over it.
func (s *screen) pressMore(name string) {
	s.t.Helper()
	b := s.inRow(name)
	s.MoveTo(ui.Point{X: b.X + 30, Y: b.Y + b.H/2})
	s.settle()
	s.ClickAt(ui.Point{X: b.X + b.W - 16, Y: b.Y + 13})
	s.settle()
}

// screen is the Workflow side in a window.
type screen struct {
	*ui.Tester
	t    *testing.T
	app  *fakeApp
	ctl  *Controller
	w, h int
}

// Texts is every text the window shows, with what stands in its fields.
func (s *screen) Texts() []string {
	out := s.Tester.Texts()
	for _, n := range s.AccessAll() {
		if n.Role == ui.RoleTextField && n.Value != "" && n.Bounds.W > 0 {
			out = append(out, n.Value)
		}
	}
	return out
}

// field is what stands in the field with a name.
func (s *screen) field(name string) string {
	s.t.Helper()
	for _, n := range s.AccessAll() {
		if n.Role == ui.RoleTextField && n.Name == name && n.Bounds.W > 0 {
			return n.Value
		}
	}
	s.t.Fatalf("no field named %q, texts=%q", name, s.Texts())
	return ""
}

// write puts a text into the field with a name, in place of what stood in
// it. The text counts once the field is left.
func (s *screen) write(name, text string) {
	s.t.Helper()
	s.writeAt(name, 0, text)
}

// writeAt writes into one of several fields with the same name, counted
// from the top.
func (s *screen) writeAt(name string, i int, text string) {
	s.t.Helper()
	var at []ui.Rect
	for _, n := range s.AccessAll() {
		if n.Role == ui.RoleTextField && n.Name == name && n.Bounds.W > 0 {
			at = append(at, n.Bounds)
		}
	}
	if i >= len(at) {
		s.t.Fatalf("%d fields named %q, texts=%q", len(at), name, s.Texts())
	}
	s.ClickAt(ui.Point{X: at[i].X + at[i].W/2, Y: at[i].Y + at[i].H/2})
	s.settle()
	s.Key(ui.Cmd, ui.KeyA)
	if text == "" {
		s.Key(0, ui.KeyBackspace)
	} else {
		s.Type(text)
	}
	s.settle()
}

// resize gives the window another size.
func (s *screen) resize(w, h int) {
	s.w, s.h = w, h
	s.Resize(float32(w), float32(h))
}

// draw draws a view in the window, made anew as the app's is once its look is
// another.
func (s *screen) draw(p ui.Preferences, view func(th *ui.Theme, p kit.Palette)) {
	s.Tester = ui.NewTesterWith(func() {
		kit.InLook(nil, func() {
			th := kit.Theme()
			view(th, kit.Colors(th.Dark))
		})
	}, float32(s.w), float32(s.h), ui.TesterOptions{Preferences: p})
	s.t.Cleanup(s.Tester.Close)
	s.app.screen = s
	s.settle()
}

// mouse are the preferences of a user with a mouse.
func (a *fakeApp) mouse() ui.Preferences {
	return ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: !a.moves}
}

// args are what the views of the window are drawn with.
func (s *screen) args(th *ui.Theme, p kit.Palette) Args {
	return Args{Theme: th, Palette: p, Tx: tx, W: func() float32 { return float32(s.w) }, H: func() float32 { return float32(s.h) }}
}

// newPage is the Workflow side of the app.
func newPage(a *fakeApp) *Controller {
	a.ctl = New(a)
	a.ctl.now = func() time.Time { return testNow.Add(a.later) }
	return a.ctl
}

// ofYours keeps a Workflow of the user's own that is as one of Kong's, for
// every project.
func (a *fakeApp) ofYours(id string) agentproto.FlowTemplate {
	home := a.homes[devRemote]
	t, _ := home.template(id)
	t.ID, t.BuiltIn, t.Drawing = "", false, t.Drawing.Clone()
	return home.keep(t)
}

// showOwn draws the Workflow side with a Workflow of the user's own on the
// canvas that is as one of Kong's. Changing it is its second version.
func showOwn(t *testing.T, a *fakeApp, id string, w, h int) *screen {
	t.Helper()
	own := a.ofYours(id)
	s := showPage(t, a, w, h)
	s.ctl.ShowWorkflow(devRemote, own.ID)
	a.screen = s
	s.settle()
	return s
}

// showPage draws the Workflow side at a size.
func showPage(t *testing.T, a *fakeApp, w, h int) *screen {
	t.Helper()
	ctl := newPage(a)
	s := &screen{t: t, app: a, ctl: ctl, w: w, h: h}
	s.draw(a.mouse(), func(th *ui.Theme, p kit.Palette) {
		list, _, _, _ := kit.MainSurfaces(0, true, th, p)
		ui.Box().Key("root").Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.Canvas)).Children(func() {
			ctl.RenderPage(PageArgs{Args: s.args(th, p), HeaderH: live.Just[float32](44), Left: live.Just[float32](0), Right: live.Just[float32](0), Surface: list, Back: live.Just(p.Canvas)})
			ctl.RenderDialogs(s.args(th, p))
		})
	})
	return s
}

func (s *screen) settle() {
	for range 4 {
		s.Frame()
	}
}

// say writes into the field that has the caret and stops writing.
func (s *screen) say(words string) {
	s.Type(words)
	s.settle()
	s.app.later += readAfter
	s.settle()
}

func (s *screen) press(name string) {
	s.t.Helper()
	for _, n := range s.AccessAll() {
		if n.Name == name && (isButton(n) || n.Role == ui.RoleMenuItem || n.Role == ui.RoleTextField) && !n.Disabled && n.Bounds.W > 0 {
			s.ClickAt(ui.Point{X: n.Bounds.X + n.Bounds.W/2, Y: n.Bounds.Y + n.Bounds.H/2})
			s.settle()
			return
		}
	}
	s.t.Fatalf("nothing to press named %q, texts=%q", name, s.Texts())
}

// menuLines are the lines of the menu that a button opens, from the top. It stays
// open.
func (s *screen) menuLines(button string) []string {
	s.t.Helper()
	if s.ctl.openMenu == "" {
		s.press(button)
	}
	return s.menuNames()
}

// choose picks a line of the menu that a button opens.
func (s *screen) choose(button, line string) {
	s.t.Helper()
	if s.ctl.openMenu == "" {
		s.press(button)
	}
	s.line(line)
}

// begin opens a chat for the Workflow that shows, writes what is wanted there,
// and has the page show the run.
func (s *screen) begin(wanted string) {
	s.t.Helper()
	s.ctl.Compose(tx)
	id := s.app.send(wanted)
	if id == "" {
		s.t.Fatalf("no run began: %q", s.app.toasts)
	}
	s.ctl.ShowRun(id)
	s.settle()
}

func (s *screen) has(texts ...string) {
	s.t.Helper()
	all := strings.Join(s.Texts(), "\n")
	for _, want := range texts {
		if !strings.Contains(all, want) {
			s.t.Errorf("%q does not show, texts=%q", want, s.Texts())
		}
	}
}

func (s *screen) hasNot(texts ...string) {
	s.t.Helper()
	all := strings.Join(s.Texts(), "\n")
	for _, not := range texts {
		if strings.Contains(all, not) {
			s.t.Errorf("%q still shows", not)
		}
	}
}

// isButton is whether something is pressed like a button, one that opens a menu
// too.
func isButton(n ui.AccessInfo) bool {
	return n.Role == ui.RoleButton || n.Role == ui.RolePopUpButton || n.Role == ui.RoleMenuButton
}

// offered reports whether a button with a name can be pressed.
func (s *screen) offered(name string) bool {
	for _, n := range s.AccessAll() {
		if n.Name == name && isButton(n) && !n.Disabled && n.Bounds.W > 0 {
			return true
		}
	}
	return false
}

// canvas is where the canvas lies in the window.
func (s *screen) canvas() ui.Rect {
	s.t.Helper()
	for _, n := range s.AccessAll() {
		if n.Name == tx.FlowCanvas() && n.Bounds.W > 0 {
			return n.Bounds
		}
	}
	s.t.Fatalf("no canvas, texts=%q", s.Texts())
	return ui.Rect{}
}

// at is the point in the window where a point of a node lies: fx and fy are
// shares of its width and height.
func (s *screen) at(id string, fx, fy float32) (x, y float32) {
	s.t.Helper()
	b := s.ctl.board
	n := b.node(id)
	if n == nil {
		s.t.Fatalf("the canvas has no node %q", id)
	}
	r := s.canvas()
	sx, sy := b.view.Screen(n.x+n.w*fx, n.y+b.height(n)*fy)
	return r.X + sx, r.Y + sy
}

// pressNode presses the head of a node on the canvas.
func (s *screen) pressNode(id string) {
	s.t.Helper()
	n := s.ctl.board.node(id)
	if n == nil {
		s.t.Fatalf("the canvas has no node %q", id)
	}
	r := s.canvas()
	x, y := s.ctl.board.view.Screen(n.x+n.w/2, n.y+min(20, n.h/2))
	s.ClickAt(ui.Point{X: r.X + x, Y: r.Y + y})
	s.settle()
}

// pressSpot presses something the canvas drew under a name: an answer of a
// node, or a button of the bar over it.
func (s *screen) pressSpot(name string) {
	s.t.Helper()
	spot, ok := s.ctl.board.spots[name]
	if !ok {
		s.t.Fatalf("the canvas drew no %q, has %v", name, s.spots())
	}
	r := s.canvas()
	s.ClickAt(ui.Point{X: r.X + spot.X + spot.W/2, Y: r.Y + spot.Y + spot.H/2})
	s.settle()
}

func (s *screen) spots() []string {
	var out []string
	for name := range s.ctl.board.spots {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// state is how a node stands on the canvas.
func (s *screen) state(id string) string {
	s.t.Helper()
	n := s.ctl.board.node(id)
	if n == nil {
		s.t.Fatalf("the canvas has no node %q", id)
	}
	return n.state
}

// shot keeps a picture of the screen where KONG_RENDER_DIR names a folder.
func (s *screen) shot(name string) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	for _, mode := range []string{"", "-dark"} {
		s.SetDark(mode != "")
		s.SetScale(2)
		s.settle()
		if f, err := os.Create(filepath.Join(dir, name+mode+".png")); err == nil {
			_ = png.Encode(f, s.Image())
			_ = f.Close()
		}
	}
	s.SetDark(false)
	s.SetScale(1)
	s.settle()
}

// sample is a project the sample runs work in.
var kongProject = &agentproto.IssueProject{Device: "hostid:" + devRemote, ID: "p-kong", Name: "Kong"}

// development starts a run of the Workflow for development work, with the
// commands its plan would put into Check.
func (a *fakeApp) development(id, wanted string, sc *script) {
	t, _ := a.homes[devRemote].template(flow.BuiltInDevelopment)
	t.Drawing = t.Drawing.Clone()
	for i, n := range t.Drawing.Nodes {
		if n.ID == "check" {
			t.Drawing.Nodes[i].Holds = append([]agentproto.FlowCondition{
				{Kind: agentproto.FlowFactCommand, Command: "go vet ./..."},
				{Kind: agentproto.FlowFactCommand, Command: "go test ./internal/session/..."},
			}, n.Holds...)
		}
	}
	a.homes[devRemote].start(id, agentproto.FlowStart{
		Name: wanted, Wanted: wanted, Template: t.ID, Version: t.Version, Drawing: t.Drawing.Clone(),
		Project: kongProject, Folder: "/work/kong-wf", Worktree: true, Branch: "kong/wf-1", Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex},
	}, sc)
}
