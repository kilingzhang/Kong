package issues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	home "kong/internal/agentsvc/issues"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

var tx = locales.In("zh-Hans")

var testNow = time.Date(2026, 12, 24, 15, 30, 0, 0, time.Local)

func ago(d time.Duration) int64 { return testNow.Add(-d).UnixMilli() }

// fakeApp is the app around the tasks, and the computers that keep them. The
// tasks follow the same rules as at their real home.
type fakeApp struct {
	drawn    map[string]ui.ImageSource // the pictures of comments, by name
	store    *agentchat.IssuesController
	choices  prefs.TaskPreferences
	states   map[string]*home.State
	at       map[string]string // the device of each task
	away     map[string]bool   // devices out of reach
	sessions []agentproto.Session
	devices  []Device
	offers   []agentproto.ResourceLink
	found    map[string]agentproto.ResourceLink
	calls    []string
	refuse   error
	analysis agentproto.IssueAnalysis
	draft    *agentproto.IssueRef
	newIn    *agentproto.IssueProject // where new chats go
	first    string                   // the first message of the last new chat
	stages   map[string][]string      // of the projects that have their own

	beside string
	opened []string
	copied string
	toasts []string
	me     kit.UserPicture
	// moves draws with motion, which most tests do without.
	moves bool
	// flows are the runs of Workflows on dev-remote, and runs those the app
	// knows of.
	flows *agentchat.FlowsController
	runs  []agentproto.FlowSummary
}

const (
	devRemote = "hostid:remote"
	devMac    = "hostid:dev"
	magic     = "hostid:magic"
)

var kongProject = &agentproto.IssueProject{Device: devRemote, ID: "p-kong", Name: "Kong", Repo: "https://github.com/acme/kong"}
var siteProject = &agentproto.IssueProject{Device: devRemote, ID: "p-site", Name: "website", Repo: "https://github.com/acme/website"}

func newFakeApp() *fakeApp {
	a := &fakeApp{
		states: map[string]*home.State{}, at: map[string]string{}, away: map[string]bool{}, found: map[string]agentproto.ResourceLink{},
		devices: []Device{{Host: devRemote, Label: "dev-remote", Online: true, Here: true}, {Host: devMac, Label: "dev", Online: true}, {Host: magic, Label: "win-pc", Online: true}},
	}
	for i := range a.devices {
		a.devices[i].ServerID = a.devices[i].Host
	}
	a.store = agentchat.NewIssuesController(&fakeStoreHost{a})
	a.flows = agentchat.NewFlowsController(&fakeStoreHost{a})
	return a
}

var you = agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
var kong = agentproto.IssueAuthor{Kind: agentproto.IssueByKong}

func bySession(id, device, name, agent string) agentproto.IssueAuthor {
	return agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: id, Device: device, Name: name, Agent: agent}
}

// rec adds a record to a task at a time before now.
func (a *fakeApp) rec(id string, before time.Duration, by agentproto.IssueAuthor, r agentproto.IssueRecord) {
	st := a.states[id]
	if st == nil {
		st = home.NewState(id)
		a.states[id] = st
	}
	next := st.Clone()
	r.Seq, r.AtMs, r.By = st.LastSeq()+1, ago(before), by
	if err := next.Apply(r); err != nil {
		panic(fmt.Sprintf("%s: %v", id, err))
	}
	a.states[id] = next
}

// make starts a task.
func (a *fakeApp) make(device string, number int64, before time.Duration, open agentproto.IssueOpen) string {
	id := fmt.Sprintf("%s-%d", strings.TrimPrefix(device, "hostid:"), number)
	open.Number = number
	a.at[id] = device
	a.rec(id, before, you, agentproto.IssueRecord{Kind: agentproto.IssueRecordOpen, Open: &open})
	return id
}

func (a *fakeApp) link(id string, before time.Duration, by agentproto.IssueAuthor, l agentproto.ResourceLink) {
	if l.From == "" {
		l.From = agentproto.LinkFromRequest
		if by.Kind == agentproto.IssueByKong {
			l.From = agentproto.LinkFromFact
		}
	}
	a.rec(id, before, by, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &l})
}

// chat adds a chat of the app and returns the link to it.
func (a *fakeApp) chat(device, id, title, branch, engine, project string, before time.Duration, change func(*agentproto.Session)) agentproto.ResourceLink {
	sess := agentproto.Session{
		ID: id, ProjectID: project, Title: title, Branch: branch, Status: "idle", MessageCount: 4,
		CreatedAt: ago(before + time.Hour), UpdatedAt: ago(before), UserSelection: agentproto.NewUserSelectionProfile(engine, "", "", ""),
	}
	if change != nil {
		change(&sess)
	}
	a.sessions = append(a.sessions, sess)
	a.at[id] = device
	return a.ChatLink(sess)
}

func (a *fakeApp) load() {
	a.store.Rev()
}

func (a *fakeApp) view(id string) agentproto.Issue {
	is := a.states[id].View()
	is.Home = a.at[id]
	return is
}

type fakeStoreHost struct{ a *fakeApp }

func (h *fakeStoreHost) NormalizeServerID(id string) string { return id }
func (h *fakeStoreHost) SplitServerEntityID(id string) (string, string) {
	return h.a.at[id], id
}
func (h *fakeStoreHost) ServerIDForDevice(id string) string   { return id }
func (h *fakeStoreHost) HasControlBackendFor(sid string) bool { return !h.a.away[sid] }
func (h *fakeStoreHost) HasServer(string) bool                { return true }
func (h *fakeStoreHost) RunAgentRPC(fn func())                { fn() }
func (h *fakeStoreHost) PostUIUpdate(fn func())               { fn() }
func (h *fakeStoreHost) InvalidateAllWindows()                {}
func (h *fakeStoreHost) ServerIDs() (out []string) {
	for _, d := range h.a.devices {
		if !h.a.away[d.Host] {
			out = append(out, d.Host)
		}
	}
	return out
}
func (h *fakeStoreHost) SaveIssues(string, []agentproto.IssueSummary) {}
func (h *fakeStoreHost) IssueResource(r agentproto.Resource) (agentproto.ResourceSeen, bool) {
	if sess, ok := h.a.Chat(r.Device, r.ID); ok && r.Kind == agentproto.ResourceSession {
		return agentproto.SessionSeen(sess, testNow.UnixMilli()), true
	}
	return agentproto.ResourceSeen{}, false
}

func (h *fakeStoreHost) CallServerNode(_ context.Context, sid, method string, params, out any) error {
	a := h.a
	if list, ok := out.(*agentproto.FlowListOutput); ok && sid == devRemote {
		list.Flows = a.runs
	}
	if !strings.HasSuffix(method, ".list") && !strings.HasSuffix(method, ".get") && !strings.HasSuffix(method, ".requests") && !strings.HasSuffix(method, ".shelf") {
		raw, _ := json.Marshal(params)
		a.calls = append(a.calls, strings.TrimPrefix(method, "agent.issue.")+" "+string(raw))
	}
	switch in := params.(type) {
	case agentproto.FlowAct:
		if a.refuse != nil {
			return a.refuse
		}
	case agentproto.IssueListInput:
		for _, id := range slices.Sorted(maps.Keys(a.states)) {
			if a.at[id] == sid {
				is := a.view(id).IssueSummary
				out.(*agentproto.IssueListOutput).Issues = append(out.(*agentproto.IssueListOutput).Issues, is)
			}
		}
	case agentproto.IssueGetInput:
		if a.states[in.ID] == nil {
			return errors.New("not found")
		}
		out.(*agentproto.IssueOutput).Issue = a.view(in.ID)
	case agentproto.IssueCreateInput:
		n := int64(100)
		for id, st := range a.states {
			if a.at[id] == sid {
				n = max(n, st.Number()+1)
			}
		}
		id := a.make(sid, n, 0, in.Open)
		for _, r := range in.Records {
			a.rec(id, 0, you, r)
		}
		out.(*agentproto.IssueOutput).Issue = a.view(id)
	case agentproto.IssueChangeInput:
		if a.refuse != nil {
			return a.refuse
		}
		next := a.states[in.ID].Clone()
		for _, r := range in.Records {
			r.Seq, r.AtMs, r.By = next.LastSeq()+1, testNow.UnixMilli(), you
			if err := next.Apply(r); err != nil {
				return err
			}
		}
		a.states[in.ID] = next
		out.(*agentproto.IssueOutput).Issue = a.view(in.ID)
	case agentproto.IssueMoveInput:
		a.at[in.ID] = in.To
		out.(*agentproto.IssueOutput).Issue = a.view(in.ID)
	case agentproto.IssueSearchInput:
		for id := range a.states {
			if is := a.view(id); strings.Contains(is.Description, in.Text) {
				o := out.(*agentproto.IssueSearchOutput)
				o.Found = append(o.Found, agentproto.IssueFound{IssueSummary: is.IssueSummary, Text: is.Description})
			}
		}
	case agentproto.IssueResolveInput:
		l, ok := a.found[in.Text]
		if !ok {
			return errors.New("nothing found for " + in.Text)
		}
		out.(*agentproto.IssueResolveOutput).Link = l
	case agentproto.IssueOffersInput:
		for _, l := range a.offers {
			if l.Kind == in.Kind && strings.Contains(l.Title, in.Text) {
				o := out.(*agentproto.IssueOffersOutput)
				o.Links = append(o.Links, l)
			}
		}
	case agentproto.IssueBindInput:
		if a.refuse != nil {
			return a.refuse
		}
		a.bind(in.SessionID, &in.Issue)
	case agentproto.IssueUnbindInput:
		a.bind(in.SessionID, nil)
	case agentproto.IssueAnalyzeInput:
		if a.refuse != nil {
			return a.refuse
		}
		*out.(*agentproto.IssueAnalysis) = a.analysis
	case agentproto.IssueAcceptInput:
		if a.refuse != nil {
			return a.refuse
		}
		undo := &out.(*agentproto.IssueAcceptOutput).Undo
		undo.SessionID = in.SessionID
		for _, st := range in.Stretches {
			if st.Issue.ID == "" {
				id := a.make(in.Home, 140, 0, agentproto.IssueOpen{Title: st.Issue.Title})
				undo.Made = append(undo.Made, a.view(id).Ref())
			}
		}
	case agentproto.IssueUndo:
		if a.refuse != nil {
			return a.refuse
		}
	}
	return nil
}

// bind has a chat work on a task, or on none.
func (a *fakeApp) bind(sess string, ref *agentproto.IssueRef) {
	i := slices.IndexFunc(a.sessions, func(s agentproto.Session) bool { return s.ID == sess })
	if a.sessions[i].Issue = nil; ref != nil {
		a.sessions[i].Issue = &agentproto.IssueBinding{IssueRef: *ref, SinceMs: ago(time.Hour)}
	}
}

func (a *fakeApp) ref(id string) agentproto.IssueRef { return a.view(id).Ref() }

func (a *fakeApp) Issues() *agentchat.IssuesController { return a.store }
func (a *fakeApp) Rev() uint64                         { return 0 }
func (a *fakeApp) Prefs() *prefs.TaskPreferences       { return &a.choices }
func (a *fakeApp) PrefsChanged()                       {}
func (a *fakeApp) Devices() []Device {
	out := slices.Clone(a.devices)
	for i := range out {
		if a.away[out[i].Host] {
			out[i].Online, out[i].SeenMs = false, ago(2*time.Hour)
		}
	}
	return out
}
func (a *fakeApp) DeviceLabel(host string) string {
	for _, d := range a.devices {
		if d.Host == host {
			return d.Label
		}
	}
	return "?"
}
func (a *fakeApp) Projects() []Project {
	return []Project{{IssueProject: *kongProject, Stages: a.stages[kongProject.ID]}, {IssueProject: *siteProject, Stages: a.stages[siteProject.ID]}}
}
func (a *fakeApp) NewProject() *agentproto.IssueProject { return a.newIn }
func (a *fakeApp) Chat(_, id string) (agentproto.Session, bool) {
	i := slices.IndexFunc(a.sessions, func(s agentproto.Session) bool { return s.ID == id })
	if i < 0 {
		return agentproto.Session{}, false
	}
	return a.sessions[i], true
}
func (a *fakeApp) ChatLink(sess agentproto.Session) agentproto.ResourceLink {
	return agentproto.ResourceLink{
		Resource: agentproto.Resource{Kind: agentproto.ResourceSession, Device: a.at[sess.ID], ID: sess.ID}, Relation: agentproto.RelationWorksOn,
		ResourceSeen: agentproto.SessionSeen(sess, testNow.UnixMilli()),
	}
}
func (a *fakeApp) Chats() []agentproto.Session { return a.sessions }
func (a *fakeApp) ChatPlace(sess agentproto.Session) (string, string) {
	project := map[string]string{"p-kong": "Kong", "p-site": "website"}[sess.ProjectID]
	if a.at[sess.ID] == devRemote {
		return project, ""
	}
	return project, a.DeviceLabel(a.at[sess.ID])
}
func (a *fakeApp) UserPicture() kit.UserPicture      { return a.me }
func (a *fakeApp) ChatBeside() string                { return a.beside }
func (a *fakeApp) Flows() *agentchat.FlowsController { return a.flows }

// goes has a run of a Workflow work on a task.
func (a *fakeApp) goes(issueID string, run agentproto.FlowSummary) {
	run.Owner = agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: a.at[issueID], ID: issueID}
	a.runs = append(a.runs, run)
}

// FlowWord shows the names that come with Kong in the language of the tests.
func (a *fakeApp) FlowWord(_ locales.Messages, text string) string {
	if word, ok := map[string]string{"Development": "开发", "Small fix": "小修复", "Done": "完成", "Is the plan good to build?": "方案可以开始做了吗？"}[text]; ok {
		return word
	}
	return text
}

// RenderWorkflow stands in for the part that the Workflow side draws.
func (a *fakeApp) RenderWorkflow(c *ui.Context, o WorkflowOpts) {
	ui.Row(c.Key("flow-part")).FillWidth().Height(40).Shrink(0).Label("workflow part").Children(func() {
		ui.Text(c, fmt.Sprintf("workflow part of %s fixed=%v", o.Task.ID, o.Fixed)).FontSize(kit.FontLabel)
	})
}
func (a *fakeApp) ShowTasks() { a.opened = append(a.opened, "tasks") }
func (a *fakeApp) Moved()     {}
func (a *fakeApp) OpenAddress(at string) bool {
	a.opened = append(a.opened, at)
	return true
}
func (a *fakeApp) OpenChat(id string) { a.opened = append(a.opened, "chat "+id) }
func (a *fakeApp) OpenLink(l agentproto.ResourceLink) bool {
	a.opened = append(a.opened, l.Kind+" "+l.ID)
	return true
}
func (a *fakeApp) StartChat(e *agentchat.IssueEntry, first string) {
	a.opened, a.first = append(a.opened, "new chat for "+e.ID), first
}
func (a *fakeApp) OpenBeside(sess, id string) { a.opened = append(a.opened, id+" beside "+sess) }
func (a *fakeApp) CopyText(s string)          { a.copied = s }
func (a *fakeApp) SetStages(p agentproto.IssueProject, stages []string, done func(error)) {
	if a.refuse != nil {
		done(a.refuse)
		return
	}
	if a.stages == nil {
		a.stages = map[string][]string{}
	}
	a.stages[p.ID] = stages
	done(nil)
}
func (a *fakeApp) OpenPalette() { a.opened = append(a.opened, "palette") }
func (a *fakeApp) QueueToast(kind, title, detail string) {
	if kind == "error" {
		a.toasts = append(a.toasts, title+": "+detail)
	}
}
func (a *fakeApp) FormatError(err error) string { return err.Error() }
func (a *fakeApp) StartWorkflow(e *agentchat.IssueEntry) {
	a.opened = append(a.opened, "workflow for "+e.ID)
}

// IssuePicture has a picture of its own for every name.
func (a *fakeApp) IssuePicture(_ *agentchat.IssueEntry, f agentproto.IssueFile) kit.Picture {
	if strings.HasPrefix(f.Name, "gone") {
		return kit.Picture{Gone: true}
	}
	return kit.Picture{Src: a.pictureNamed(f.Name), W: 900, H: 600}
}
func (a *fakeApp) OpenIssuePictures(_ *agentchat.IssueEntry, files []agentproto.IssueFile, i int) {
	a.opened = append(a.opened, fmt.Sprintf("picture %s of %d", files[i].Name, len(files)))
}
func (a *fakeApp) OpenIssueFile(_ *agentchat.IssueEntry, f agentproto.IssueFile) {
	a.opened = append(a.opened, "file "+f.Path)
}
func (a *fakeApp) OpenProviders(host string) {
	a.opened = append(a.opened, "providers of "+a.DeviceLabel(host))
}
func (a *fakeApp) OpenAutomatic(sess string)                       { a.opened = append(a.opened, "automatic for "+sess) }
func (a *fakeApp) CloseAutomatic(sess string)                      { a.opened = append(a.opened, "no automatic for "+sess) }
func (a *fakeApp) SetDraftTask(_ string, ref *agentproto.IssueRef) { a.draft = ref }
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
func (a *fakeApp) ShortcutDisplayFor(string) string { return "" }
func (a *fakeApp) RenderMarkdown(c *ui.Context, o MarkdownOpts) ui.Element {
	return ui.Text(c, o.Source).FontSize(o.FontSize).LineHeight(1.6).TextColor(o.Tone)
}
func (a *fakeApp) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, w float32) (bool, float32) {
	if winW, winH := c.Size(); winW < 600 {
		backdrop.AlignItems(ui.Center).Justify(ui.End)
		panel.Width(winW)
		return true, winH - 60
	}
	backdrop.Center()
	panel.Width(w)
	return false, 640
}
func (a *fakeApp) StyleAdaptiveDialogPanel(_ *ui.Context, panel ui.Element, o kit.AdaptiveDialogPanelOpts) {
	panel.Radius(o.DesktopRadius).Border(1, o.BorderColor).Padding(o.TopPad, o.HorizPad, o.BottomPad, o.HorizPad)
}
func (a *fakeApp) BindAdaptiveSheetGesture(*ui.Context, ui.Element, ui.Element, kit.AdaptiveSheetGestureOpts) bool {
	return false
}

func (a *fakeApp) takeCalls() []string {
	calls := a.calls
	a.calls = nil
	return calls
}

// screen is the Tasks page in a window.
type screen struct {
	*ui.Tester
	t   *testing.T
	app *fakeApp
	ctl *Controller
}

func newController(a *fakeApp) *Controller {
	ctl := New(a)
	ctl.now = func() time.Time { return testNow }
	return ctl
}

// showPage draws the Tasks page at a size.
func showPage(t *testing.T, a *fakeApp, w, h int) *screen {
	t.Helper()
	ctl := newController(a)
	return drawn(t, a, ctl, w, h, func(c *ui.Context) {
		th := c.Theme()
		p := kit.Colors(th.Dark)
		ui.Box(c.Key("root")).Fill().Background(p.Canvas).Children(func() {
			args := Args{Theme: th, Palette: p, Tx: tx, W: float32(w), H: float32(h)}
			ctl.RenderPage(c, PageArgs{Args: args, HeaderH: 44, Back: p.Canvas})
			ctl.RenderDialogs(c, args)
		})
	})
}

// showTask draws one task as a tab beside a chat.
func showTask(t *testing.T, a *fakeApp, id, here string, w, h int) *screen {
	t.Helper()
	ctl := newController(a)
	return drawn(t, a, ctl, w, h, func(c *ui.Context) {
		th := c.Theme()
		p := kit.Colors(th.Dark)
		ui.Box(c.Key("root")).Fill().Background(p.Canvas).Children(func() {
			ctl.RenderTask(c, TaskArgs{Args: Args{Theme: th, Palette: p, Tx: tx, W: float32(w), H: float32(h)}, IssueID: id, Place: "tab", Here: here, Back: p.Canvas})
		})
	})
}

func drawn(t *testing.T, a *fakeApp, ctl *Controller, w, h int, fn func(*ui.Context)) *screen {
	tt := ui.NewTesterWith(fn, w, h, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: !a.moves}})
	s := &screen{Tester: tt, t: t, app: a, ctl: ctl}
	s.settle()
	return s
}

func (s *screen) settle() {
	for range 3 {
		s.Frame()
	}
}

func (s *screen) press(name string) {
	s.t.Helper()
	for _, n := range s.AccessAll() {
		if n.Name == name && (n.Role == ui.RoleButton || n.Role == ui.RolePopUpButton || n.Role == ui.RoleMenuItem || n.Role == ui.RoleTextField) && !n.Disabled && n.Bounds.W > 0 {
			s.ClickAt(n.Bounds.X+n.Bounds.W/2, n.Bounds.Y+n.Bounds.H/2)
			s.settle()
			return
		}
	}
	s.t.Fatalf("nothing to press named %q, texts=%q", name, s.Texts())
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

// sampleTasks are the tasks of the approved drawings.
func sampleTasks() *fakeApp {
	a := newFakeApp()
	day := 24 * time.Hour
	const (
		plan, build, test = agentproto.IssueStagePlan, agentproto.IssueStageBuild, agentproto.IssueStageTest
		codex, claude     = agentproto.EngineCodex, agentproto.EngineClaude
	)
	waits := func(q string) func(*agentproto.Session) {
		return func(s *agentproto.Session) {
			s.AwaitingInput, s.PendingCount, s.TopPending = true, 1, &agentproto.PendingRequestSummary{Reason: q}
		}
	}
	runs := func(s *agentproto.Session) {
		at := s.UpdatedAt
		s.Status, s.TurnStartedAt = "running", &at
	}
	login := a.make(devRemote, 128, 17*time.Hour, agentproto.IssueOpen{
		Title: "手机端登录后闪退", Project: kongProject, Labels: []string{"bug", "登录"}, Priority: agentproto.IssuePriorityHigh, Stage: plan,
		Description: "手机上登录后偶尔会闪退，日志指向刷新登录凭证的那一步。修好后要在真机上回归，再跟下一个 beta 一起发。\n\n- [x] 找出闪退的原因\n- [x] 改成同一时间只刷新一次\n- [ ] 在 iPhone 真机上回归\n- [ ] 跟下一个 beta 一起发布",
	})
	why := a.chat(devRemote, "s-why", "排查手机端登录后闪退的原因", "main", codex, "p-kong", 95*time.Minute, nil)
	a.link(login, 17*time.Hour, you, why)
	text := "结论：两个请求同时发现凭证过期，各自去刷新，后一个把前一个刚拿到的新凭证作废了。改成同一时间只允许一个刷新。"
	a.rec(login, 16*time.Hour, bySession("s-why", devRemote, "排查手机端登录后闪退的原因", codex), agentproto.IssueRecord{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: &text}})
	stage := build
	a.rec(login, 2*time.Hour, you, agentproto.IssueRecord{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Stage: &stage}})
	fix := a.chat(devRemote, "s-fix", "修复刷新登录凭证时的竞态", "fix/token-refresh", codex, "p-kong", 3*time.Minute, waits("检查已通过，要现在合并吗？"))
	a.link(login, 2*time.Hour, you, fix)
	say, yes := "合并前先在 iPhone 上跑一遍回归。", true
	a.rec(login, 12*time.Minute, you, agentproto.IssueRecord{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: &say, Decision: &yes}})
	a.link(login, 12*time.Minute, you, a.chat(devMac, "s-phone", "iPhone 上回归测试登录流程", "fix/token-refresh", claude, "p-kong", 12*time.Minute, runs))
	a.link(login, 3*time.Minute, kong, agentproto.ResourceLink{
		Resource: agentproto.Resource{Kind: agentproto.ResourceCommit, ID: "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678", Repo: kongProject.Repo}, Relation: agentproto.RelationProduced,
		Files: []string{"auth/refresh.go", "auth/store.go"}, Via: []string{devRemote + "/s-fix"},
		ResourceSeen: agentproto.ResourceSeen{Title: "fix(auth): one refresh at a time", Branch: "fix/token-refresh", SeenAtMs: ago(3 * time.Minute)},
	})
	a.link(login, 3*time.Minute, kong, request(412, "fix(auth): one refresh at a time", agentproto.SeenOpen, agentproto.SeenPassed))
	a.link(login, 2*time.Minute, you, agentproto.ResourceLink{
		Resource: agentproto.Resource{Kind: agentproto.ResourceHostIssue, ID: "https://github.com/acme/kong/issues/398"}, Relation: agentproto.RelationRelated,
		ResourceSeen: agentproto.ResourceSeen{Title: "Crash after login on iOS", Number: 398, State: agentproto.SeenOpen},
	})
	a.link(login, 2*time.Minute, you, agentproto.ResourceLink{
		Resource: agentproto.Resource{Kind: agentproto.ResourceFile, Device: magic, ID: "C:/logs/crash-1222.log"}, Relation: agentproto.RelationRelated, ResourceSeen: agentproto.ResourceSeen{Title: "crash-1222.log"},
	})

	site := a.make(devRemote, 126, 3*day, agentproto.IssueOpen{Title: "官网下载页改版", Project: siteProject, Stage: plan})
	a.link(site, 2*day, you, a.chat(devRemote, "s-site", "官网下载页改版", "main", claude, "p-site", time.Hour, waits("两个版式用哪个？")))
	fast := a.make(devRemote, 131, 5*time.Hour, agentproto.IssueOpen{Title: "发布脚本提速", Project: kongProject, Stage: build})
	a.link(fast, 4*time.Hour, you, a.chat(devRemote, "s-fast", "发布脚本提速", "main", claude, "p-kong", 40*time.Minute, runs))
	win := a.make(magic, 12, 6*time.Hour, agentproto.IssueOpen{Title: "Windows 安装包体积检查", Project: kongProject, Stage: test})
	a.link(win, 5*time.Hour, you, a.chat(magic, "s-win", "Windows 安装包体积检查", "main", codex, "p-kong", 8*time.Minute, runs))
	shots := a.make(devRemote, 127, 3*time.Hour, agentproto.IssueOpen{Title: "官网放上新版截图", Project: siteProject, Stage: plan})
	a.link(shots, 3*time.Hour, you, agentproto.ResourceLink{Resource: agentproto.Resource{Kind: agentproto.ResourceIssue, Device: devRemote, ID: site}, Relation: agentproto.RelationBlockedBy, ResourceSeen: agentproto.ResourceSeen{Title: "官网下载页改版", Number: 126, State: agentproto.SeenOpen}})
	find := a.make(devRemote, 130, 9*time.Hour, agentproto.IssueOpen{Title: "聊天搜索可以按项目筛选", Project: kongProject, Stage: test})
	a.link(find, 3*time.Hour, you, a.chat(devRemote, "s-find", "聊天搜索加项目筛选", "feat/search", codex, "p-kong", 2*time.Hour, nil))
	a.link(find, 2*time.Hour, kong, request(415, "feat(search): filter by project", agentproto.SeenOpen, agentproto.SeenPending))
	font := a.make(devRemote, 129, 3*day, agentproto.IssueOpen{Title: "设置页字体选择器错位", Project: kongProject, Stage: build})
	a.link(font, 50*time.Hour, you, a.chat(devRemote, "s-font", "设置页字体选择器错位", "main", codex, "p-kong", 50*time.Hour, nil))
	a.make(devRemote, 132, 5*time.Hour, agentproto.IssueOpen{Title: "支持把会话导出为 Markdown", Project: kongProject})
	a.make(devMac, 9, 26*time.Hour, agentproto.IssueOpen{Title: "更新后第一次启动变慢", Project: kongProject})

	over := func(device string, n int64, title string, pr *agentproto.IssueProject, days int, as string) string {
		id := a.make(device, n, time.Duration(days+3)*day, agentproto.IssueOpen{Title: title, Project: pr})
		if as != agentproto.IssueDuplicate {
			a.rec(id, time.Duration(days)*day, you, agentproto.IssueRecord{Kind: agentproto.IssueRecordClose, Close: &agentproto.IssueClose{As: as}})
		}
		return id
	}
	over(devRemote, 125, "会话列表滚动时闪烁", kongProject, 1, agentproto.IssueCompleted)
	over(devRemote, 124, "打开很长的会话太慢", kongProject, 2, agentproto.IssueCompleted)
	over(magic, 11, "Windows 上读大文件很慢", kongProject, 2, agentproto.IssueCompleted)
	over(devRemote, 119, "给侧边栏加颜色标签", kongProject, 6, agentproto.IssueNotPlanned)
	white := over(devRemote, 122, "登录后白屏", kongProject, 3, agentproto.IssueDuplicate)
	a.link(white, 3*day, you, agentproto.ResourceLink{Resource: agentproto.Resource{Kind: agentproto.ResourceIssue, Device: devRemote, ID: login}, Relation: agentproto.RelationDuplicateOf, ResourceSeen: agentproto.ResourceSeen{Title: "手机端登录后闪退", Number: 128, State: agentproto.SeenOpen}})
	a.rec(white, 3*day, you, agentproto.IssueRecord{Kind: agentproto.IssueRecordClose, Close: &agentproto.IssueClose{As: agentproto.IssueDuplicate}})
	gone := a.make(devRemote, 120, 4*day, agentproto.IssueOpen{Title: "试一下别的图标", Project: kongProject})
	a.rec(gone, 2*time.Hour, you, agentproto.IssueRecord{Kind: agentproto.IssueRecordDelete, Delete: &agentproto.IssueDelete{}})
	a.load()
	return a
}

func request(n int64, title, state, checks string) agentproto.ResourceLink {
	return agentproto.ResourceLink{
		Resource: agentproto.Resource{Kind: agentproto.ResourceRequest, ID: fmt.Sprintf("https://github.com/acme/kong/pull/%d", n)}, Relation: agentproto.RelationProduced,
		ResourceSeen: agentproto.ResourceSeen{Title: title, Number: n, State: state, Checks: checks},
	}
}

// pictureNamed is a window of an app, more or less, in a colour of its own for
// every name.
func (a *fakeApp) pictureNamed(name string) ui.ImageSource {
	if a.drawn[name] == nil {
		img := image.NewRGBA(image.Rect(0, 0, 900, 600))
		fill := func(x0, y0, x1, y1 int, c color.RGBA) {
			draw.Draw(img, image.Rect(x0, y0, x1, y1), image.NewUniform(c), image.Point{}, draw.Src)
		}
		fill(0, 0, 900, 600, color.RGBA{250, 249, 246, 255})
		fill(0, 0, 900, 60, color.RGBA{uint8(90 + 40*len(name)%120), 150, 140, 255})
		for y := 90; y < 580; y += 46 {
			fill(40, y, 300, y+18, color.RGBA{190, 188, 182, 255})
			fill(420, y, 860, y+18, color.RGBA{222, 220, 214, 255})
		}
		if a.drawn == nil {
			a.drawn = map[string]ui.ImageSource{}
		}
		a.drawn[name] = ui.NewBitmap(img)
	}
	return a.drawn[name]
}
