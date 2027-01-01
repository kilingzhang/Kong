package bots

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

var tx = locales.In("en")

// fakeApp is the app around the bots UI and the computer the bots live on.
type fakeApp struct {
	Host
	list   agentproto.BotListResult
	detail agentproto.BotRoutineDetail
	today  agentproto.BotTodayResult
	memory agentproto.BotMemoriesResult
	life   agentproto.BotLife
	care   agentproto.BotInterestsView
	gone   map[string]bool // chats that are on no computer any more
	fail   map[string]error
	calls  []string // method and parameters, without the lists and details it loads
	// slow keeps calls in waiting until the test runs them.
	slow    bool
	waiting []func()
	bots    *agentchat.BotsController
	// signing is the app sign-in under way, and redirect where it comes back to.
	signing  agentproto.BotAppSignInInput
	redirect string

	shown          string // the chat next to the list
	offline        bool   // the Bot's computer is disconnected
	meeting        bool   // the chat without a Bot shows
	opened         []string
	work           []WorkSession
	archivedWork   []WorkSession
	workOpens      []string
	workStops      []string
	workMoves      []string
	workPreview    string
	workPreviews   []string
	workSent       []string
	workTranscript func(id string, w, h func() float32)
	marked         []string
	toasts         []string
	asked          int
	refused        bool
	step           string // what a working Bot does
	now            kit.BotNow
	picture        []byte   // what the user picks
	files          []string // the Bot files opened, as "folder name"
	photos         []string // the photos opened, beginning with the clicked one
	menus          map[string]func() []kit.ActionSheetItem
	agent          kit.ModelRuntimeFieldsOpts // the field in the Agent and model dialog
	flow           FlowField                  // the Workflow field of the routine editor
	flows          map[string]string          // where the Workflow runs stand, by ID
	flowOpens      []string
}

func newFakeApp(bots ...agentproto.BotView) *fakeApp {
	a := &fakeApp{list: agentproto.BotListResult{Bots: bots, TimeZone: "UTC"}, fail: map[string]error{}, menus: map[string]func() []kit.ActionSheetItem{}}
	a.bots = agentchat.NewBotsController(a)
	a.bots.All()
	return a
}

func (a *fakeApp) NormalizeServerID(string) string            { return kit.LocalServerID }
func (a *fakeApp) QualifyServerEntityID(_, raw string) string { return raw }
func (a *fakeApp) HasControlBackendFor(string) bool           { return true }
func (a *fakeApp) ServerIDs() []string {
	if a.offline {
		return nil
	}
	return []string{kit.LocalServerID}
}
func (a *fakeApp) Photo(string, string) ui.ImageSource { return nil }
func (a *fakeApp) OpenPhotos(_ string, paths []string, index int) {
	a.photos = append([]string{paths[index]}, paths...)
}
func (a *fakeApp) ConnectedServerIDs() []string { return a.ServerIDs() }
func (a *fakeApp) ServerLabel(string) string    { return "Studio" }
func (a *fakeApp) RunAgentRPC(fn func()) {
	if a.slow {
		a.waiting = append(a.waiting, fn)
		return
	}
	fn()
}
func (a *fakeApp) PostUIUpdate(fn func()) { fn() }
func (a *fakeApp) InvalidateAllWindows()  {}
func (a *fakeApp) CallServerNode(_ context.Context, _, method string, params, out any) error {
	method = strings.TrimPrefix(method, "agent.bots.")
	if strings.HasPrefix(method, "agent.apps.") {
		return a.callApps(strings.TrimPrefix(method, "agent."), params, out)
	}
	if err := a.fail[method]; err != nil {
		return err
	}
	switch out := out.(type) {
	case *agentproto.BotListResult:
		*out = a.list
		return nil
	case *agentproto.BotTodayResult:
		*out = a.today
		return nil
	case *agentproto.BotMemoriesResult:
		*out = a.memory
		return nil
	case *agentproto.BotInterestsView:
		*out = a.care
		return nil
	case *agentproto.Interest:
		*out = a.savedInterest(params.(agentproto.BotInterestSaveInput))
	case *agentproto.BotLife:
		*out = a.life
		return nil
	case *agentproto.BotRoutineDetail:
		*out = a.detail
		return nil
	case *agentproto.BotView:
		out.ID, out.ChatSessionID = "new", "chat-new"
		if in, ok := params.(agentproto.BotUpsertInput); ok && in.ID == "" {
			out.Name, out.Primary = *in.Name, in.Primary
			a.list.Bots = append(slices.Clone(a.list.Bots), *out)
		}
	case *agentproto.BotRoutineView:
		*out = a.savedRoutine(params.(agentproto.BotRoutineSaveInput))
	}
	if method == "screens.list" {
		return nil
	}
	raw, _ := json.Marshal(params)
	a.calls = append(a.calls, method+" "+string(raw))
	return nil
}

// savedInterest is what in makes of the list, as its computer does it.
func (a *fakeApp) savedInterest(in agentproto.BotInterestSaveInput) agentproto.Interest {
	list := slices.Clone(a.care.Interests)
	i := slices.IndexFunc(list, func(it agentproto.Interest) bool { return it.ID == in.ID })
	if i < 0 {
		i, list = len(list), append(list, agentproto.Interest{ID: "new", State: agentproto.InterestActive, BotID: in.BotID, ByUser: true})
	}
	for _, f := range []struct{ in, is *string }{{in.Subject, &list[i].Subject}, {in.About, &list[i].About}, {in.Kind, &list[i].Kind}, {in.State, &list[i].State}} {
		if f.in != nil {
			*f.is = *f.in
		}
	}
	a.care.Interests = list
	return list[i]
}

// savedRoutine is the routine in names, with what in changes.
func (a *fakeApp) savedRoutine(in agentproto.BotRoutineSaveInput) (r agentproto.BotRoutineView) {
	for _, e := range a.bots.All() {
		for _, have := range e.Routines {
			if have.ID == in.ID {
				r = have
			}
		}
	}
	if in.Name != nil {
		r.Name = *in.Name
	}
	if in.Instruction != nil {
		r.Instruction = *in.Instruction
	}
	if in.Triggers != nil {
		r.Triggers = in.Triggers
	}
	if in.Flow != nil {
		if r.Flow = in.Flow; in.Flow.Template == "" {
			r.Flow = nil
		}
	}
	return r
}

func (a *fakeApp) Tx() locales.Messages             { return tx }
func (a *fakeApp) Bots() *agentchat.BotsController  { return a.bots }
func (a *fakeApp) Material() int                    { return 1 }
func (a *fakeApp) Viewport() kit.ViewportProfile    { return kit.ViewportProfile{} }
func (a *fakeApp) ShortcutDisplayFor(string) string { return "" }
func (a *fakeApp) AttachAdaptiveMenuButtonLazy(_ kit.Palette, _ ui.Element, key, _ string, build func() []kit.ActionSheetItem) {
	a.menus[key] = build
}
func (a *fakeApp) AttachAdaptiveContextMenuLazy(_ kit.Palette, _ ui.Element, key, _ string, build func() []kit.ActionSheetItem) {
	a.menus[key] = build
}
func (a *fakeApp) DefaultEngine(string) string { return agentproto.EngineCodex }
func (a *fakeApp) LoadAgents(string)           {}
func (a *fakeApp) RenderAgentFields(_ kit.Palette, o kit.ModelRuntimeFieldsOpts) {
	a.agent = o
}
func (a *fakeApp) RenderFlowField(p kit.Palette, f FlowField) {
	a.flow = f
	name := func() string {
		if flow := f.Flow(); flow != nil {
			return "field: " + flow.Name
		}
		return "field: no Workflow"
	}
	ui.Text(live.Of(name)).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Text))
}
func (a *fakeApp) RenderFlowTag(p kit.Palette, _ string, f agentproto.BotRoutineFlow) {
	kit.LinkTag("flow-tag", p, kit.WorkflowIcon, f.Name, f.Name)
}
func (a *fakeApp) FlowRunAt(_ kit.Palette, id string) string { return a.flows[id] }
func (a *fakeApp) OpenFlowRun(id string)                     { a.flowOpens = append(a.flowOpens, id) }
func (a *fakeApp) MonoFontFamily() string                    { return "Menlo" }
func (a *fakeApp) UILanguage() string                        { return "en" }
func (a *fakeApp) OpenSession(id string) {
	a.shown, a.meeting, a.opened = id, false, append(a.opened, id)
}
func (a *fakeApp) BotWorkSessions(_, _ string) []WorkSession { return slices.Clone(a.work) }
func (a *fakeApp) ArchivedBotWork(_, _ string, limit int) ([]WorkSession, int) {
	return slices.Clone(a.archivedWork[:min(limit, len(a.archivedWork))]), len(a.archivedWork)
}
func (a *fakeApp) OpenWorkSession(id string) { a.workOpens = append(a.workOpens, id) }
func (a *fakeApp) OpenSessionAnywhere(id string) bool {
	if a.gone[id] {
		return false
	}
	a.workOpens = append(a.workOpens, id)
	return true
}
func (a *fakeApp) StopWorkSession(id string) { a.workStops = append(a.workStops, id) }
func (a *fakeApp) SetWorkSessionShowInSessions(id string, show bool) {
	a.workMoves = append(a.workMoves, fmt.Sprint(id, " ", show))
	for i := range a.work {
		if a.work[i].ID == id {
			a.work[i].ShowInSessions = show
		}
	}
}
func (a *fakeApp) HasWorkSession(string) bool { return a.workTranscript != nil }
func (a *fakeApp) RenderWorkSessionTranscript(_ kit.Palette, id string, w, h func() float32) {
	a.workTranscript(id, w, h)
}
func (a *fakeApp) SetWorkSessionPreview(id string) {
	a.workPreview = id
	a.workPreviews = append(a.workPreviews, id)
}
func (a *fakeApp) SendWorkSessionMessage(id, text string) {
	a.workSent = append(a.workSent, id+": "+text)
}
func (a *fakeApp) OpenMeeting() { a.shown, a.meeting, a.opened = "", true, append(a.opened, "meeting") }
func (a *fakeApp) OpenFile(_, folder, name string) {
	a.files = append(a.files, folder+" "+name)
}
func (a *fakeApp) InMeeting() bool          { return a.meeting }
func (a *fakeApp) ShownChat() string        { return a.shown }
func (a *fakeApp) BotNow(string) kit.BotNow { return a.now }
func (a *fakeApp) RenderMarkdown(text func() string) {
	ui.Text(live.Of(text)).Style(s.FontSize(13), s.LineHeight(1.5))
}
func (a *fakeApp) PickPicture(onPick func([]byte))    { onPick(a.picture) }
func (a *fakeApp) QueueToast(_, title, detail string) { a.toasts = append(a.toasts, title+": "+detail) }
func (a *fakeApp) SetSessionUnread(id string, on bool) {
	a.marked = append(a.marked, fmt.Sprint(id, " ", on))
}
func (a *fakeApp) AskForAlerts()                { a.asked++ }
func (a *fakeApp) AlertsRefused() bool          { return a.refused }
func (a *fakeApp) OpenAlertSettings()           { a.opened = append(a.opened, "alert settings") }
func (a *fakeApp) FormatError(err error) string { return err.Error() }
func (a *fakeApp) renderChat()                  { ui.Text(live.Of(func() string { return "chat " + a.shown })) }
func (a *fakeApp) change(change func([]agentproto.BotView)) {
	a.list.Bots = slices.Clone(a.list.Bots)
	change(a.list.Bots)
	a.bots.ApplyList(kit.LocalServerID, a.list)
}

func (a *fakeApp) takeCalls() []string {
	calls := a.calls
	a.calls = nil
	return calls
}

func bot(id, name string, change func(*agentproto.BotView)) agentproto.BotView {
	v := agentproto.BotView{Bot: agentproto.Bot{
		ID: id, Name: name, ChatSessionID: "chat-" + id, Avatar: agentproto.BotAvatarFor(uint64(len(name)) * 13), CreatedAt: int64(id[len(id)-1]),
	}, State: agentproto.BotStateQuiet}
	if change != nil {
		change(&v)
	}
	return v
}

func primary(v *agentproto.BotView) { v.Primary = true }

// window makes one in which nothing takes time to move.
func window(w, h float32, view func(p kit.Palette)) *ui.Tester {
	return ui.NewTesterWith(func() {
		kit.InLook(func() { kit.SetMotionContext(kit.MotionOff) }, func() { view(kit.Colors(kit.IsDark())) })
	}, w, h, ui.TesterOptions{Now: time.Now()})
}

// chat is the Bot's chat that shows.
func (a *fakeApp) chat() string { return a.shown }

// show draws the Bots side as the Mac has it: the list, the chat or the
// meeting, the profile, and what lies over them.
func show(t *testing.T, app *fakeApp, ctl *Controller, chatID string) *ui.Tester {
	t.Helper()
	app.shown, app.meeting = chatID, chatID == ""
	tt := window(1080, 960, func(p kit.Palette) {
		c := ui.Current()
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
			ui.Column().Style(s.Width(270), s.Height(s.Fill), s.Padding(12, 8), s.Background(p.Pane)).Children(func() { ctl.RenderSidebar(p) })
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
				ctl.RenderPane(p, PaneArgs{Chat: app.chat, Width: func() float32 { return c.Size().Get().Width - 270 }, Body: func(func() float32) {
					live.Show(func() bool { return app.shown == "" }, func() { ctl.RenderMeeting(p) }, app.renderChat)
				}})
			})
		})
		ctl.RenderOverlays(p)
	})
	frames(tt)
	return tt
}

// showPhone draws the phone's Bots tab, or the Bot's chat once one is open.
func showPhone(app *fakeApp, ctl *Controller) *ui.Tester {
	type place struct{ meeting, chat bool }
	tt := window(375, 900, func(p kit.Palette) {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
			ui.DynamicOn(live.Of(func() place { return place{app.meeting, app.shown != ""} }), func(at place) {
				switch {
				case at.meeting:
					ctl.RenderMeeting(p)
				case at.chat:
					ui.Row().Style(s.Width(s.Fill), s.Height(52)).Children(func() { ctl.RenderPhoneHeader(p, app.chat) })
					app.renderChat()
				default:
					ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { ctl.RenderPhoneHome(p) })
				}
			})
		})
		ctl.RenderOverlays(p)
	})
	frames(tt)
	return tt
}

func frames(tt *ui.Tester) {
	tt.Frame()
	tt.Frame()
}

func click(t *testing.T, tt *ui.Tester, role ui.AccessRole, name string) {
	t.Helper()
	node, ok := tt.AccessByRole(role, name)
	if !ok {
		t.Fatalf("%q is missing, texts=%v", name, tt.Texts())
	}
	tt.ClickAt(ui.Point{X: node.Bounds.X + node.Bounds.W/2, Y: node.Bounds.Y + node.Bounds.H/2})
	frames(tt)
}

// retype puts text in place of what a field holds.
func retype(t *testing.T, tt *ui.Tester, field, text string) {
	t.Helper()
	click(t, tt, ui.RoleTextField, field)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(text)
	frames(tt)
}

func shot(tt *ui.Tester, name string) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	tt.Advance(time.Second)
	if f, err := os.Create(filepath.Join(dir, name)); err == nil {
		_ = png.Encode(f, tt.Image())
		_ = f.Close()
	}
}

func labels(items []kit.ActionSheetItem) string {
	var out []string
	for _, it := range items {
		if it.Separator {
			out = append(out, "-")
		} else {
			out = append(out, it.Label)
		}
	}
	return strings.Join(out, " | ")
}

func run(t *testing.T, items []kit.ActionSheetItem, label string) {
	t.Helper()
	i := slices.IndexFunc(items, func(it kit.ActionSheetItem) bool { return it.Label == label })
	if i < 0 {
		t.Fatalf("no %q in %s", label, labels(items))
	}
	items[i].Run()
}

func testPNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := range w {
		for y := range h {
			if x < w/4 || x >= w*3/4 {
				img.Set(x, y, color.RGBA{R: 255, A: 255})
			} else {
				img.Set(x, y, color.RGBA{B: 255, A: 255})
			}
		}
	}
	var out bytes.Buffer
	_ = png.Encode(&out, img)
	return out.Bytes()
}
