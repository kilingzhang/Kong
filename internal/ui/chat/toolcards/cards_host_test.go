package toolcards

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// cardHost stands in for the app around the cards of one chat.
type cardHost struct {
	Host
	// there are the files that are known to be on their computer.
	there map[string]bool
	// ready has the app run, so that pictures load beside it.
	ready    bool
	prep     func(TraceStepCardArgs) (CardPrep, bool)
	opened   []kit.FilePreviewTarget
	previews []int
	videos   []string
	held     int
	blocked  []string
	images   []PreviewImage
}

func (*cardHost) BlockSessionID(string) string        { return "chat" }
func (*cardHost) FilesServerID(string) string         { return kit.LocalServerID }
func (*cardHost) FileServerID(string, string) string  { return kit.LocalServerID }
func (*cardHost) UsesGatewayFS(string) bool           { return false }
func (*cardHost) CanOpenInLocalHostShell(string) bool { return true }
func (*cardHost) HasControlBackendFor(string) bool    { return true }
func (h *cardHost) RuntimeReady() bool                { return h.ready }
func (*cardHost) InvalidateAllWindows()               {}
func (*cardHost) MonoFontFamily() string              { return "Menlo" }
func (*cardHost) ScaledCardMonoFont(size float32) float32 {
	return size
}
func (h *cardHost) CachedFileExistsForServer(_, path string) (exists, pending bool) {
	return h.there[path], false
}
func (*cardHost) CardColors(p kit.Palette, tones kit.AgentTones) kit.CardPalette {
	return kit.AgentCardColors(0, kit.Theme(), p, tones, p.Accent)
}
func (*cardHost) CardMarkdownOptions(MarkdownOptsArgs) *markdown.Options {
	return &markdown.Options{Theme: markdown.DefaultTheme(kit.Theme())}
}
func (h *cardHost) PrepareTraceStepCard(args TraceStepCardArgs) (CardPrep, bool) {
	if h.prep == nil {
		return CardPrep{}, false
	}
	return h.prep(args)
}
func (*cardHost) ResolveMediaCandidates(raw, _ string, _ bool, extOK func(string) bool) []string {
	if raw == "" || !extOK(raw) {
		return nil
	}
	return []string{raw}
}
func (h *cardHost) HoldCard(string) { h.held++ }
func (h *cardHost) OpenFilePreviewFromBlock(_, _ string, target kit.FilePreviewTarget) {
	h.opened = append(h.opened, target)
}
func (h *cardHost) OpenImagePreviewSet(images []PreviewImage, index int) {
	h.images, h.previews = images, append(h.previews, index)
}
func (h *cardHost) OpenVideoPreview(_, path, _, _ string) { h.videos = append(h.videos, path) }
func (*cardHost) MediaDisplayName(_ locales.Messages, m agentproto.MediaInput) string {
	return m.Name
}
func (h *cardHost) ActionBlockedToast(title, _ string) { h.blocked = append(h.blocked, title) }

// cardSession keeps which cards of a chat are open.
type cardSession struct {
	full, open map[string]bool
	cards      map[string]*CardState
	pulled     []string
	merged     bool
}

func newCardSession() *cardSession {
	return &cardSession{full: map[string]bool{}, open: map[string]bool{}, cards: map[string]*CardState{}}
}

func (v *cardSession) IsToolFullExpanded(key, _ string) bool          { return v.full[key] }
func (v *cardSession) SetToolFullExpanded(key, _ string, opened bool) { v.full[key] = opened }
func (v *cardSession) IsToolExpanded(key, _ string) bool              { return v.open[key] }
func (v *cardSession) SetToolExpanded(key, _ string, opened bool)     { v.open[key] = opened }
func (v *cardSession) IsMergedGoalCompleted(_, _ string) bool         { return v.merged }
func (v *cardSession) PullItemDetail(_, _, item string)               { v.pulled = append(v.pulled, item) }
func (v *cardSession) RenderItemPullStatus(args PullStatusArgs) {
	ui.Text("fetching " + args.Key).Style(s.FontSize(kit.FontCaption))
}
func (v *cardSession) ToolCard(key string) *CardState {
	st := v.cards[key]
	if st == nil {
		st = &CardState{}
		v.cards[key] = st
	}
	return st
}

// cardWindow is a window with the card of a step, which act changes.
type cardWindow struct {
	*ui.Tester
	t       *testing.T
	ctx     *ui.Context
	host    *cardHost
	session *cardSession
	item    Item
	image   func(ctrl *Controller) *ImageView
}

const cardProject = "/Users/me/kong"

func showCard(t *testing.T, item Item, prepare ...func(*cardWindow)) *cardWindow {
	t.Helper()
	w := &cardWindow{t: t, host: &cardHost{there: map[string]bool{}}, session: newCardSession(), item: item}
	for _, set := range prepare {
		set(w)
	}
	ctrl := NewController(w.host)
	w.Tester = ui.NewTesterWith(func() {
		w.ctx = ui.Current()
		p := kit.Colors(false)
		args := CardArgs{P: p, Tones: kit.AgentChatTones(0, kit.Theme(), p), Tx: locales.In("en"), BlockID: "pane", ProjectRoot: cardProject,
			Session: w.session, Item: func() Item { return w.item }}
		if w.image != nil {
			args.Image = w.image(ctrl)
		}
		ui.Column().Style(s.Width(480)).Children(func() {
			if item.Kind == "scheduler_event" {
				ctrl.RenderSchedulerEventCard(SchedulerEventCardArgs{P: args.P, Tones: args.Tones, Tx: args.Tx, Session: args.Session, BlockID: args.BlockID,
					ProjectRoot: args.ProjectRoot, Item: args.Item})
			} else {
				ctrl.RenderToolCard(args)
			}
		})
	}, 900, 700, ui.TesterOptions{Now: time.Now()})
	t.Cleanup(w.Close)
	w.settle()
	return w
}

// settle lets everything that moves come to rest.
func (w *cardWindow) settle() { w.Advance(3 * time.Second) }

// change changes what the card shows, as an event from its chat does.
func (w *cardWindow) change(act func()) {
	w.ctx.Do(func() {
		act()
		live.Changed()
	})
	w.Frame()
}

func (w *cardWindow) click(label string) {
	w.t.Helper()
	if err := w.Click(label); err != nil {
		w.t.Fatal(err)
	}
}

func (w *cardWindow) shows(texts ...string) {
	w.t.Helper()
	for _, text := range texts {
		if !w.HasText(text) {
			w.t.Fatalf("%q does not show: %q", text, w.Texts())
		}
	}
}

func (w *cardWindow) hides(texts ...string) {
	w.t.Helper()
	for _, text := range texts {
		if w.HasText(text) {
			w.t.Fatalf("%q shows: %q", text, w.Texts())
		}
	}
}

func (w *cardWindow) place(text string) ui.Rect {
	w.t.Helper()
	r, ok := w.Find(text)
	if !ok {
		w.t.Fatalf("%q is not there: %q", text, w.Texts())
	}
	return r
}

func (w *cardWindow) button(name string) (ui.AccessInfo, bool) {
	return w.AccessByRole(ui.RoleButton, name)
}

func (*cardWindow) tx() locales.Messages { return locales.In("en") }

// options are the places of the choices called name in a menu that is open.
func (w *cardWindow) options(name string) (at []ui.Point) {
	for _, info := range w.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == name {
			at = append(at, ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
		}
	}
	return at
}
