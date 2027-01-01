package approvals

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// testHost is a pane with one session, and keeps what the cards ask of it.
type testHost struct {
	Host
	deck     DeckState
	viewport kit.ViewportProfile
	// writing is that the message box holds text, typing that it has the
	// keyboard, and flying the request whose answer is on its way.
	writing    bool
	typing     bool
	flying     string
	translates bool
	mode       string

	sources   []string // of Markdown
	responded []agentproto.RequestDecision
	answered  []string // the requests
	recorded  []map[string][]string
	opened    []string
	blocked   []string
	focused   int
	again     int
}

func (h *testHost) Viewport() kit.ViewportProfile { return h.viewport }
func (*testHost) Surfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(0, t, p)
}
func (*testHost) MonoFontFamily() string                  { return kit.SystemCodeFont }
func (*testHost) ScaledDocFont(base float32) float32      { return base }
func (*testHost) ScaledCardMonoFont(base float32) float32 { return base }
func (h *testHost) DeckState(string) *DeckState           { return &h.deck }
func (*testHost) IsBlockFocused(string) bool              { return true }
func (h *testHost) RequestInFlight(id string) bool        { return id != "" && id == h.flying }
func (*testHost) HasBlockingPopover(string) bool          { return false }
func (h *testHost) HasComposerDraftOrTrigger(string) bool { return h.writing }
func (h *testHost) ComposerFocused(string) bool           { return h.typing }
func (*testHost) PaneProjectRoot(string) string           { return "/work/shop" }
func (*testHost) ResolvePendingRequestFallback(_ string, r agentproto.PendingRequest) agentproto.PendingRequest {
	return r
}
func (h *testHost) RespondRequest(_, id string, d agentproto.RequestDecision) {
	h.answered = append(h.answered, id)
	h.responded = append(h.responded, d)
}
func (h *testHost) RecordAnsweredUserInput(_ string, _ agentproto.PendingRequest, answers map[string][]string, _ time.Time) {
	h.recorded = append(h.recorded, answers)
}
func (h *testHost) OpenSubagentPane(id, _ string) { h.opened = append(h.opened, id) }
func (h *testHost) OpenFilePreviewFromBlock(_, root string, target kit.FilePreviewTarget) {
	h.opened = append(h.opened, root+" "+target.Path)
}
func (h *testHost) ActionBlockedToast(action, _ string)                              { h.blocked = append(h.blocked, action) }
func (h *testHost) OpenInternalBrowserURL(_, _, address string)                      { h.opened = append(h.opened, address) }
func (h *testHost) FocusComposer(string)                                             { h.focused++ }
func (*testHost) TrySideChatFromOther(locales.Messages, string, string, func()) bool { return false }

func (h *testHost) RenderAgentMarkdown(o AgentMarkdownOpts) ui.Element {
	h.sources = append(h.sources, o.Source)
	size := float32(kit.FontReading)
	if o.Style == AgentMarkdownPreviewStyle {
		size = kit.FontCaption
	}
	el := ui.Text(o.Source).Style(s.FontSize(size))
	if o.Tone.A > 0 {
		el.Style(s.TextColor(o.Tone))
	}
	return el
}

func (h *testHost) TranslationPrefsForSession(string) (bool, string) { return h.translates, h.mode }
func (h *testHost) RequestPendingRequestTranslation(_ string, _ agentproto.PendingRequest, force bool) {
	if force {
		h.again++
	}
}
func (*testHost) RequestAnsweredInputTranslation(string, string, AnsweredUserInput, bool) {}
func (*testHost) RenderBilingualRailBlock(o BilingualRailBlockOpts) {
	ui.Row().Key(o.Key).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8), s.Align(s.Stretch)).Children(func() {
		ui.Box().Style(s.Width(1.5), s.Radius(1), s.Background(o.Palette.Accent.Alpha(0.24)), s.NoShrink(true))
		ui.Text(o.ZhMarkdown).Style(s.FontSize(kit.FontLabel), s.TextColor(o.Secondary), s.Width(s.Fill), s.MinWidth(0))
	})
}

// draftFields are what a pane keeps of what the user fills in.
type draftFields struct {
	at                int
	active            string
	scope, submitting bool
	answers           map[string][]string
	other, multi      map[string]bool
	text, errors      map[string]string
	failed            map[string]agentproto.RequestDecision
}

func (d *draftFields) state() DraftState {
	return DraftState{
		QuestionIdx: &d.at, ActiveID: &d.active, ScopeSession: &d.scope, DraftAnswers: &d.answers, OtherSelected: &d.other,
		OtherText: &d.text, MultiSelect: &d.multi, Submitting: &d.submitting, TranslationErrors: &d.errors, FailedDecisions: &d.failed,
	}
}

// pane is a pane whose session waits for reqs.
type pane struct {
	*ui.Tester
	*testHost
	t     *testing.T
	tx    locales.Messages
	reqs  []agentproto.PendingRequest
	draft draftFields
}

// options are how a test's window looks.
type options struct {
	locale string
	dark   bool
	moves  bool // Kong's own motion goes on
	phone  bool // a finger on a narrow window
	w, h   float32
}

func newPane(t *testing.T, o options, reqs ...agentproto.PendingRequest) *pane {
	t.Helper()
	if o.locale == "" {
		o.locale = "en"
	}
	if o.w == 0 {
		o.w, o.h = 720, 620
		if o.phone {
			o.w = 390
		}
	}
	system := ui.Preferences{ReduceMotion: !o.moves, NoHover: o.phone}
	if o.phone {
		system.Pointer = ui.PointerCoarse
	}
	pn := &pane{testHost: &testHost{}, t: t, tx: locales.In(o.locale), reqs: reqs}
	ctrl := New(pn.testHost)
	pn.Tester = ui.NewTesterWith(func() {
		kit.InLook(func() { kit.SetWorkspacePresentation(o.phone, !o.phone, false) }, func() {
			p := kit.Colors(kit.IsDark())
			args := DeckRenderArgs{
				Palette: p, Tones: kit.AgentChatTones(0, kit.Theme(), p), Tx: pn.tx, BlockID: "blk", SessionID: live.Just("sess"),
				PendingRequests: func() []agentproto.PendingRequest { return pn.reqs }, Draft: pn.draft.state,
			}
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(12), s.Background(p.Canvas)).Children(func() {
				group := ui.Column().Style(s.Width(s.Fill), s.Gap(10))
				ctrl.DrawSparkBurst(p, "blk", group)
				group.Children(func() {
					ctrl.RenderDockedUserInput(args)
					ui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Radius(18), s.Background(p.SurfaceRaised)).Children(func() {
						ctrl.RenderPendingRequestDeck(args)
						ui.Text("Message box").Style(s.FontSize(kit.FontReading))
					})
				})
			})
		})
	}, o.w, o.h, ui.TesterOptions{Dark: o.dark, Preferences: system})
	pn.Settle()
	return pn
}

// Settle draws until what opens or closes is done.
func (pn *pane) Settle() {
	pn.Frame()
	pn.Advance(2 * time.Second)
}

func (pn *pane) click(name string) {
	pn.t.Helper()
	if err := pn.Click(name); err != nil {
		pn.t.Fatalf("%v, in %v", err, pn.Texts())
	}
	pn.Frame()
}

func (pn *pane) shows(texts ...string) {
	pn.t.Helper()
	for _, text := range texts {
		if !pn.HasText(text) {
			pn.t.Fatalf("%q is missing in %v", text, pn.Texts())
		}
	}
}

func (pn *pane) hides(texts ...string) {
	pn.t.Helper()
	for _, text := range texts {
		if pn.HasText(text) {
			pn.t.Fatalf("%q shows in %v", text, pn.Texts())
		}
	}
}

// last is the only answer since the last call.
func (pn *pane) last() agentproto.RequestDecision {
	pn.t.Helper()
	if len(pn.responded) != 1 {
		pn.t.Fatalf("answers = %+v, want one", pn.responded)
	}
	d := pn.responded[0]
	pn.responded = nil
	return d
}

// picture keeps what tt shows where KONG_RENDER_DIR names a folder.
func picture(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}
