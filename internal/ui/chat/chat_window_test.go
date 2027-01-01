package chat

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/citation"
	approvalsui "kong/internal/ui/chat/approvals"
	outboxui "kong/internal/ui/chat/outbox"
	"kong/internal/ui/chat/toolcards"
	translationui "kong/internal/ui/chat/translation"
	worktreeui "kong/internal/ui/chat/worktree"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// chatWindowHost has what the messages of a chat need of the app.
type chatWindowHost struct {
	*proposalHost
	toolCards *toolcards.Controller
	approvals *approvalsui.Controller
	outbox    *outboxui.Controller
}

func (h *chatWindowHost) ToolCards() *toolcards.Controller            { return h.toolCards }
func (h *chatWindowHost) Approvals() *approvalsui.Controller          { return h.approvals }
func (h *chatWindowHost) Outbox() *outboxui.Controller                { return h.outbox }
func (*chatWindowHost) WorktreeUI() *worktreeui.Controller            { return nil }
func (*chatWindowHost) AgentChatColumnMaxWidth(float32) float32       { return 760 }
func (*chatWindowHost) RenderTDResidentOverlay(TDResidentOverlayOpts) {}
func (*chatWindowHost) ClaudeStatusForServer(string) (agentproto.ClaudeStatus, bool) {
	return agentproto.ClaudeStatus{}, false
}
func (*chatWindowHost) EngineDisplayLabel(_ locales.Messages, engine string) string { return engine }
func (*chatWindowHost) AttachAdaptiveMenuButtonLazy(kit.Palette, ui.Element, string, string, func() []kit.ActionSheetItem) {
}
func (*chatWindowHost) MainSurfaces(_ *ui.Theme, p kit.Palette) (sidebar, active, inactive, selected s.Color) {
	return p.SurfaceSubtle, p.Canvas, p.Canvas, p.Selection
}
func (*chatWindowHost) ResolveTDChatLane(_ *kit.UIBlock, paneW, sidePad, most float32) kit.ChatCanvasLane {
	width := min(most, paneW-2*sidePad)
	return kit.ChatCanvasLane{Left: (paneW - width) / 2, Width: width}
}

// chatWindow shows the messages of a chat as they scroll, without the message
// box.
type chatWindow struct {
	*ui.Tester
	t    *testing.T
	ctrl *Controller
	host *chatWindowHost
	blk  *kit.UIBlock
	pv   *PaneView
	sv   *SessionView
	list *messageList
	// calls answers what the chat asks its computer.
	calls *historyTestGateway
}

const chatWindowSession = "sess-window"

func newChatWindow(t *testing.T, w, h float32, opts ui.TesterOptions, items ...*AgentRenderItem) *chatWindow {
	t.Helper()
	ctrl, inner, backend := newHistoryTestController(t)
	backend.call = func(string, any, any) error { return nil }
	native := newNativeCardTestHost(inner.fakeChatHost, true, w, h)
	native.layout, native.trans = inner.layout, translationui.NewController(visualCardTransHost{})
	host := &chatWindowHost{proposalHost: &proposalHost{nativeCardTestHost: native, updates: make(chan func(), 64)}}
	ctrl.Host = host
	a := &chatWindow{t: t, ctrl: ctrl, host: host, calls: backend, blk: &kit.UIBlock{ID: "blk-window", Kind: kit.BlockKindAgentChat, SessionID: chatWindowSession}}
	inner.layout.Blocks[a.blk.ID] = a.blk
	ctrl.State.Index.Sessions = []agentproto.Session{{ID: chatWindowSession, Status: "idle"}}
	a.pv, a.sv = ctrl.State.EnsurePaneView(a.blk.ID), ctrl.State.EnsureSessionView(chatWindowSession)
	a.sv.Hydration.Hydrated = true
	a.says(items...)
	a.Tester = ui.NewTesterWith(func() {
		cp := testPane(ctrl, a.blk, w)
		box := ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip), s.Background(cp.P.Canvas))
		box.Children(func() {
			a.list = cp.messages(false)
			cp.view(a.list, box)
		})
	}, w, h, opts)
	t.Cleanup(a.Close)
	a.frames(3)
	return a
}

// says adds to the chat.
func (a *chatWindow) says(items ...*AgentRenderItem) {
	for _, it := range items {
		a.sv.Items = append(a.sv.Items, it)
		a.sv.IndexRenderItem(it)
	}
	a.sv.ContentSeq++
}

// works has the agent work on a turn, or none for "".
func (a *chatWindow) works(turn string) {
	a.sv.ActiveTurnID, a.sv.Status = turn, "idle"
	if turn != "" {
		a.sv.Status = "running"
	}
	a.ctrl.State.Index.Sessions[0].Status = a.sv.Status
}

// frames has the window look at the state and draw n times.
func (a *chatWindow) frames(n int) {
	tells()
	for range n {
		for len(a.host.updates) > 0 {
			(<-a.host.updates)()
			tells()
		}
		a.Frame()
	}
}

// settles draws until nothing moves.
func (a *chatWindow) settles() {
	a.t.Helper()
	a.frames(2)
	for range 400 {
		if !a.FrameRequested() && !a.Animating() {
			return
		}
		a.Frame()
	}
	a.t.Fatal("the chat never came to rest")
}

// leadsTo presses a quote of item.
func (a *chatWindow) leadsTo(item, text string) {
	a.t.Helper()
	var whole string
	for _, it := range a.sv.Items {
		if it.ID == item {
			whole = it.ThoughtText + it.Text
		}
	}
	start := utf8.RuneCountInString(whole[:strings.Index(whole, text)])
	a.ctrl.agentRevealCitation(a.blk, a.pv, citation.Citation{
		Version: citation.Version, EnvironmentID: "local", ThreadID: chatWindowSession, MessageID: item,
		Text: text, Start: start, End: start + citation.RuneLen(text),
	}, nil)
	a.frames(1)
	a.settles()
	if a.pv.Reveal.Pending {
		a.t.Fatalf("the pane never came to %q; texts=%v", text, a.Texts())
	}
}

// top is where text stands below the top of the window.
func (a *chatWindow) top(text string) float32 {
	a.t.Helper()
	at, ok := a.Find(text)
	if !ok {
		a.t.Fatalf("%q does not show; texts=%v", text, a.Texts())
	}
	return at.Y
}

func (a *chatWindow) y() float32    { return ui.Untrack(a.pv.Scroll.Y) }
func (a *chatWindow) maxY() float32 { return ui.Untrack(a.pv.Scroll.MaxY) }
func (a *chatWindow) atEnd() bool   { return a.y() >= a.maxY()-1 }

func askedIn(turn, text string) *AgentRenderItem {
	return &AgentRenderItem{ID: "u-" + turn, TurnID: turn, Kind: "user", Status: "completed", Completed: true, Text: text}
}

func answeredIn(turn, text string) *AgentRenderItem {
	return &AgentRenderItem{ID: "a-" + turn, TurnID: turn, Kind: "assistant", Phase: "final_answer", Status: "completed", Completed: true, Text: text}
}

// longChat has n turns, each about half a window high.
func longChat(n int) (items []*AgentRenderItem) {
	for i := 1; i <= n; i++ {
		turn := fmt.Sprintf("t%02d", i)
		text := ""
		for line := 1; line <= 8; line++ {
			text += fmt.Sprintf("Answer %d, paragraph %d.\n\n", i, line)
		}
		items = append(items, askedIn(turn, fmt.Sprintf("Question %d", i)), answeredIn(turn, text))
	}
	return items
}

func TestChatOpensAtItsEnd(t *testing.T) {
	a := newChatWindow(t, 900, 700, ui.TesterOptions{}, longChat(12)...)
	if a.maxY() <= 0 || !a.atEnd() {
		t.Fatalf("it opened at %v of %v", a.y(), a.maxY())
	}
	if !a.HasText("Answer 12, paragraph 8.") || a.HasText("Answer 1, paragraph 1.") {
		t.Fatalf("it does not show its end: %v", a.Texts())
	}
}

// A small picture of a chat shows its newest and can be scrolled, but nothing in
// it can be pressed.
func TestPreviewOfAChat(t *testing.T) {
	a := newChatWindow(t, 900, 700, ui.TesterOptions{}, longChat(12)...)
	sess := a.ctrl.State.Index.Sessions[0]
	tt := ui.NewTester(func() {
		c := ui.Current()
		ui.Box().Style(s.Width(420), s.Height(500)).Children(func() {
			a.ctrl.RenderSessionTranscriptPreview(SessionTranscriptPreviewArgs{
				Theme: c.Theme(), Palette: kit.Colors(false), Messages: a.host.Tx(), Session: sess, Width: live.Just(float32(420)), Height: live.Just(float32(500)),
			})
		})
	}, 420, 500)
	t.Cleanup(tt.Close)
	for range 4 {
		tt.Frame()
	}
	if !tt.HasText("Answer 12, paragraph 8.") || tt.HasText("Answer 9, paragraph 1.") {
		t.Fatalf("it does not show the newest: %v", tt.Texts())
	}
	if tt.Click("Copy") == nil {
		t.Error("an answer can be copied in it")
	}
	tt.Scroll(ui.Point{X: 200, Y: 200}, 0, -900)
	tt.Frame()
	if tt.HasText("Answer 12, paragraph 8.") {
		t.Errorf("it does not scroll: %v", tt.Texts())
	}
}

// Who is far from the newest gets a button that leads there.
func TestButtonToTheNewest(t *testing.T) {
	a := newChatWindow(t, 900, 700, ui.TesterOptions{}, longChat(12)...)
	label := a.host.Tx().AgentJumpToLatest()
	if a.Click(label) == nil {
		t.Fatal("the button shows at the newest")
	}
	a.Scroll(ui.Point{X: 450, Y: 300}, 0, -1500)
	a.Advance(time.Second)
	a.settles()
	if a.atEnd() {
		t.Fatal("it did not scroll")
	}
	if err := a.Click(label); err != nil {
		t.Fatal(err)
	}
	a.settles()
	if !a.atEnd() {
		t.Fatalf("the button led to %v of %v", a.y(), a.maxY())
	}
}

// The chat goes on with an answer while its end shows, and stays where the reader
// scrolled to.
func TestChatFollowsItsEnd(t *testing.T) {
	a := newChatWindow(t, 900, 700, ui.TesterOptions{}, longChat(6)...)
	answer := a.sv.Items[len(a.sv.Items)-1]
	grow := func() {
		answer.Text += "\n\nOne more paragraph."
		a.sv.ContentSeq++
		a.settles()
	}
	grow()
	if !a.atEnd() {
		t.Fatalf("at %v of %v after the answer grew", a.y(), a.maxY())
	}
	a.Scroll(ui.Point{X: 450, Y: 300}, 0, -600)
	a.settles()
	was := a.top("Answer 6, paragraph 2.")
	grow()
	if now := a.top("Answer 6, paragraph 2."); now < was-1 || now > was+1 {
		t.Fatalf("what is read went from %v to %v", was, now)
	}
}
