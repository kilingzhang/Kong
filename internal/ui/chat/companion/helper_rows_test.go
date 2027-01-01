package companion

import (
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// helperHost holds one pane, whose chat has helpers without chats of their own.
type helperHost struct {
	notesHost
	open    map[string]bool
	stopped string
}

func (h *helperHost) BlockByID(id string) (BlockRef, bool) {
	return BlockRef{ID: id, SessionID: "chat"}, true
}
func (h *helperHost) FindSession(string) (agentproto.Session, bool) {
	return agentproto.Session{}, false
}
func (h *helperHost) AllSessions() []agentproto.Session              { return nil }
func (h *helperHost) BlockWorkspaceServerID(string) string           { return "local" }
func (h *helperHost) LocalServerID() string                          { return "local" }
func (h *helperHost) SupportsStopTask(string, string) bool           { return true }
func (h *helperHost) IsStopTaskConfirming(string) bool               { return false }
func (h *helperHost) StopClaudeTaskForSession(_, task string)        { h.stopped = task }
func (h *helperHost) TraceStatusGutter() ui.Element                  { return ui.Box() }
func (h *helperHost) RenderTraceChevron(func() bool, func() s.Color) {}
func (h *helperHost) RenderTraceExternalArrow(func() s.Color)        {}
func (h *helperHost) RenderTimelineLoader(string, float32, bool, kit.Palette, bool) {
	ui.Box().Style(s.Width(10), s.Height(10))
}
func (h *helperHost) TraceLabelColor(_ bool, p kit.Palette, _ bool) s.Color { return p.Text }
func (h *helperHost) TraceMetaColor(_ bool, p kit.Palette, _ bool) s.Color  { return p.Muted }
func (h *helperHost) FormatWorkDuration(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.Duration(ms * int64(time.Millisecond)).Round(time.Second).String()
}
func (h *helperHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaceSpec{PopoverBg: p.Canvas, PopoverBorder: p.Border}
}
func (h *helperHost) RenderStopTaskButton(o StopTaskButtonOpts) {
	ui.ButtonBase().Label("Stop").OnClick(o.OnConfirm).Children(func() { ui.Text("Stop") })
}
func (h *helperHost) ToggleSubagentGroupExpanded(_ string, _ any, key string, _ bool) (bool, func()) {
	return h.open[key], func() { h.open[key] = !h.open[key] }
}

func helper(id, title, status, result string, started time.Time) *RenderItem {
	it := &RenderItem{ID: id, ItemKey: id, Status: status, StartedAtMs: started.UnixMilli(), Subagents: []agentproto.SubagentStateMeta{{
		SubagentID: "claude:" + id, Title: title, Status: status, Result: result, Model: "gpt-5.4", ReasoningEffort: "high", Message: "Look at the parser.",
	}}}
	return it
}

func helperView(ctrl *Controller, tx locales.Messages, items *[]*RenderItem) func() {
	return func() {
		t := kit.Theme()
		p := kit.Colors(t.Dark)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20)).Children(func() {
			ctrl.RenderSubagentGroup(SubagentGroupArgs{
				Theme: t, Palette: p, Tones: kit.AgentChatTones(0, t, p), Tx: tx, BlockID: "pane", SessionID: "chat",
				SessionView: func() any { return nil }, TraceKey: "turn", GroupKey: "g", Items: func() []*RenderItem { return *items },
			})
		})
	}
}

// A helper's row counts up while it works, shows a card once the pointer rests on
// it, and the card stays while its whole text is read.
func TestHelperRowCard(t *testing.T) {
	tx := locales.In("en")
	start := time.Unix(1_000_000, 0)
	long := strings.Repeat("The parser reads every token twice, which is where the time goes. ", 30)
	items := []*RenderItem{helper("a", "Parser review", agentproto.SubagentStatusRunning, long, start)}
	host := &helperHost{open: map[string]bool{}}
	ctrl := NewController(host)
	tt := ui.NewTester(helperView(ctrl, tx, &items), 900, 700)
	tt.Advance(3 * time.Second)
	if !tt.HasText("3s") {
		t.Fatalf("the row does not count: %v", tt.Texts())
	}
	row, ok := tt.Find("Parser review")
	if !ok {
		t.Fatalf("no row: %v", tt.Texts())
	}
	on := ui.Point{X: row.X + 10, Y: row.Y + row.H/2}
	card := func() (ui.Rect, bool) {
		n, ok := tt.AccessByRole(ui.RolePopup, "Parser review")
		return n.Bounds, ok
	}
	tt.MoveTo(on)
	tt.Advance(500 * time.Millisecond)
	if _, ok := card(); ok {
		t.Fatal("the card comes before the pointer rested")
	}
	tt.Advance(200 * time.Millisecond)
	small, ok := card()
	if !ok || small.H > subagentCardCompactH || small.W > subagentCardCompactW+.5 {
		t.Fatalf("the small card is %v (%v)", small, ok)
	}
	if !tt.HasText("Look at the parser.") || !tt.HasText("gpt-5.4 · high") {
		t.Fatalf("the card says %v", tt.Texts())
	}
	// The pointer can cross over to it, and its button has it grow.
	if err := tt.Click(tx.AgentSubagentCardExpand()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	whole, ok := card()
	if !ok || whole.H < small.H+40 {
		t.Fatalf("the card went from %v to %v (%v)", small, whole, ok)
	}
	tt.MoveTo(ui.Point{X: 5, Y: 690})
	tt.Advance(2 * time.Second)
	if _, ok := card(); !ok {
		t.Fatal("the card goes while its text is read")
	}
	if err := tt.Click(tx.AgentSubagentCardCollapse()); err != nil {
		t.Fatal(err)
	}
	tt.MoveTo(ui.Point{X: 5, Y: 690})
	tt.Advance(time.Second)
	if _, ok := card(); ok {
		t.Fatal("the small card stays though the pointer left")
	}
	// Next time it starts small again.
	tt.MoveTo(on)
	tt.Advance(time.Second)
	if again, ok := card(); !ok || again.H > subagentCardCompactH {
		t.Fatalf("the card starts as %v (%v)", again, ok)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if _, ok := card(); ok {
		t.Fatal("Escape leaves the card")
	}
	if err := tt.Click("Stop"); err != nil || host.stopped != "a" {
		t.Fatalf("stopping stops %q (%v)", host.stopped, err)
	}
}

// A group says how its helpers go, and opens to their rows, which come and go
// with them.
func TestHelperGroup(t *testing.T) {
	tx := locales.In("en")
	start := time.Unix(1_000_000, 0)
	items := []*RenderItem{
		helper("a", "Parser review", agentproto.SubagentStatusRunning, "", start),
		helper("b", "Docs review", agentproto.SubagentStatusFailed, "It broke.", start),
	}
	ctrl := NewController(&helperHost{open: map[string]bool{}})
	tt := ui.NewTester(helperView(ctrl, tx, &items), 900, 700)
	if tt.HasText("Docs review") {
		t.Fatal("a closed group shows its rows")
	}
	head := tx.AgentSubagentsCount("2") + " · " + tx.AgentSubagentMixWorking("1") + " · " + tx.AgentSubagentMixFailed("1")
	if err := tt.Click(head); err != nil {
		t.Fatalf("%v: %v", err, tt.Texts())
	}
	tt.Advance(time.Second)
	if !tt.HasText("Parser review") || !tt.HasText("Docs review") {
		t.Fatalf("an open group shows %v", tt.Texts())
	}
	items[0] = helper("a", "Parser review", agentproto.SubagentStatusCompleted, "Fine.", start)
	items = append(items, helper("c", "Test review", agentproto.SubagentStatusRunning, "", start))
	live.Changed()
	tt.Advance(time.Second)
	if !tt.HasText("Test review") || !tt.HasText(tx.AgentSubagentsCount("3")) || !tt.HasText(tx.AgentSubagentMixDone("1")) {
		t.Fatalf("the group did not follow: %v", tt.Texts())
	}
	items = items[:1]
	live.Changed()
	tt.Frame()
	if tt.HasText("Docs review") || !tt.HasText("Parser review") {
		t.Fatalf("one helper alone shows %v", tt.Texts())
	}
}
