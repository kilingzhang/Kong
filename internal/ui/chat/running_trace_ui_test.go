package chat

import (
	"context"
	"fmt"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	markdownui "kong/internal/ui/chat/markdown"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type runningTraceTestHost struct {
	*backgroundRunningTestHost
	markdown *markdownui.Controller
}

func newRunningTraceTestHost(fake *fakeChatHost) *runningTraceTestHost {
	return &runningTraceTestHost{
		backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake},
		markdown:                  markdownui.New(&userBubbleMDHost{}),
	}
}

type runningTraceTestGatewayHost struct {
	fakeGatewayHost
}

func (runningTraceTestGatewayHost) IsDesktopPlatform() bool { return true }

func newRunningTraceTestController(host *runningTraceTestHost) *Controller {
	p := prefs.Default()
	rt := gateway.NewRuntime()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Prefs: &p,
		Host:  runningTraceTestGatewayHost{},
	})
	return New(host, mgr, &rt, &p)
}

func (h *runningTraceTestHost) BlockWorkspaceServerIDByID(string) string {
	return gateway.LocalServerID
}

func (h *runningTraceTestHost) ThemePalette(_ bool, p kit.Palette) kit.Palette {
	return p
}

func (h *runningTraceTestHost) Markdown() *markdownui.Controller {
	return h.markdown
}

func (h *runningTraceTestHost) UIFontFamily() string {
	return ""
}

func (h *runningTraceTestHost) MonoFontFamily() string {
	return ""
}

func (h *runningTraceTestHost) ContentFontSize() float32 {
	return 14
}

func (h *runningTraceTestHost) ServerConnected() bool { return false }

func (h *runningTraceTestHost) NewMarkdownImageLoader([]string, string, bool, bool) func(context.Context, string) (ui.ImageSource, error) {
	return nil
}

func (h *runningTraceTestHost) ProseLineHeight() float32 {
	return 1.62
}

// drawRunning draws the trace of a turn that the agent is at.
func drawRunning(ctrl *Controller, blk *kit.UIBlock, width float32, turn string, items []*AgentRenderItem) {
	ui.Column().Style(s.Padding(16)).Children(func() {
		trace{
			chatPane: testPane(ctrl, blk, width), Key: turn,
			Seg:     live.Just(AgentTurnSegment{TurnID: turn, TraceItems: items}),
			Sum:     live.Just(AgentTurnTraceSummary{AnyTraceRunning: true}),
			NoReply: live.Just(false),
		}.render()
	})
}

func TestFocusedLiveThoughtUsesSingleExpandedScrollBody(t *testing.T) {
	const thoughtText = "Checking the shared timeline scroll state"

	fake := newFakeChatHost()
	host := newRunningTraceTestHost(fake)
	ctrl := newRunningTraceTestController(host)
	fake.layout.Blocks["block-live-thought"] = &kit.UIBlock{ID: "block-live-thought", SessionID: "sess-live-thought"}

	sv := ctrl.State.EnsureSessionView("sess-live-thought")
	thought := &AgentRenderItem{
		ID: "thought-1", TurnID: "turn-live-thought", Kind: "thought",
		Status: "running", ThoughtText: thoughtText,
	}
	command := &AgentRenderItem{
		ID: "command-1", TurnID: "turn-live-thought", Kind: "command",
		Status: "running", Command: "go vet .",
	}
	items := []*AgentRenderItem{thought, command}
	span := latestLiveThoughtSpan(items)
	if span.key == "" {
		t.Fatal("expected a live thought span")
	}

	sv.TimelineGroupState("turn-live-thought:ephemeral").Override = 1
	sv.TimelineGroupState("turn-live-thought:think:" + span.key).Override = 1

	tt := ui.NewTesterWith(func() { drawRunning(ctrl, fake.layout.Blocks["block-live-thought"], 520, "turn-live-thought", items) }, 520, 420, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	t.Cleanup(tt.Close)
	tt.Frame()

	count := 0
	for _, text := range tt.Texts() {
		if text == thoughtText {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected the thought body once inside expanded history, got %d; texts=%v", count, tt.Texts())
	}
	commandRendered := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.Contains(info.Name, "go vet .") {
			commandRendered = true
			break
		}
	}
	if !commandRendered {
		t.Fatalf("expected expanded history to keep rendering other work, access=%+v", tt.AccessAll())
	}
}

func TestCollapsedThoughtPendingCitationExpandsGroup(t *testing.T) {
	a := newChatWindow(t, 520, 320, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}},
		askedIn("turn-1", "Think about it"),
		&AgentRenderItem{ID: "th1", TurnID: "turn-1", Kind: "thought", Completed: true, Status: "completed", ThoughtText: "Alpha beta gamma."},
		&AgentRenderItem{ID: "th2", TurnID: "turn-1", Kind: "thought", Completed: true, Status: "completed", ThoughtText: "Second thought."},
	)
	a.leadsTo("th1", "Alpha beta gamma.")
	for _, id := range []string{"th1", "th2"} {
		if _, ok := a.pv.place(id); !ok {
			t.Fatalf("the quote did not open its thought: %q does not stand in the chat; texts=%v", id, a.Texts())
		}
	}
}

func TestPendingCitationOpensFocusedTraceHistory(t *testing.T) {
	a := newChatWindow(t, 520, 420, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	a.works("turn-history")
	a.says(askedIn("turn-history", "Go on"),
		&AgentRenderItem{ID: "th-old", TurnID: "turn-history", Kind: "thought", Completed: true, Status: "completed", ThoughtText: "Earlier thought."},
		&AgentRenderItem{ID: "cmd-old", TurnID: "turn-history", Kind: "command", Completed: true, Status: "completed", Command: "go vet ."},
		&AgentRenderItem{ID: "th-new", TurnID: "turn-history", Kind: "thought", Completed: true, Status: "completed", ThoughtText: "Newest thought."},
		&AgentRenderItem{ID: "cmd-now", TurnID: "turn-history", Kind: "command", Status: "running", Command: "go test ."})
	a.frames(3)
	if _, ok := a.pv.place("th-old"); ok {
		t.Fatal("what the agent did before shows while it works on something else")
	}
	a.leadsTo("th-old", "Earlier thought.")
	if _, ok := a.pv.place("th-old"); !ok {
		t.Fatalf("the quote did not open what the agent did before; texts=%v", a.Texts())
	}
}

func TestFocusedLiveThoughtStaysVisibleAfterToolsFinish(t *testing.T) {
	fake := newFakeChatHost()
	host := newRunningTraceTestHost(fake)
	ctrl := newRunningTraceTestController(host)
	fake.layout.Blocks["block-post-tool-thought"] = &kit.UIBlock{ID: "block-post-tool-thought", SessionID: "sess-post-tool-thought"}

	sv := ctrl.State.EnsureSessionView("sess-post-tool-thought")
	var lines []string
	for i := 1; i <= 18; i++ {
		lines = append(lines, fmt.Sprintf("- Step %02d reasoning check across timeline items.", i))
	}
	thought := &AgentRenderItem{
		ID: "thought-done", TurnID: "turn-post-tool", Kind: "thought",
		Completed: true, Status: "completed", DurationMs: 1_500,
		ThoughtText: strings.Join(lines, "\n"),
	}
	command := &AgentRenderItem{
		ID: "cmd-done", TurnID: "turn-post-tool", Kind: "command",
		Completed: true, Status: "completed", DurationMs: 40, Command: "rg -n liveThought .",
	}
	items := []*AgentRenderItem{thought, command}
	span := latestLiveThoughtSpan(items)
	if span.key == "" || span.running {
		t.Fatalf("expected settled non-running liveThought span, got %+v", span)
	}

	tx := locales.In("en")
	tt := ui.NewTesterWith(func() { drawRunning(ctrl, fake.layout.Blocks["block-post-tool-thought"], 520, "turn-post-tool", items) }, 520, 420, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.Frame()

	workRect, okWork := tt.Find(tx.AgentWorkingLive())
	lastLineRect, okLast := tt.Find("Step 18 reasoning check across timeline items.")
	if !okWork || !okLast {
		t.Fatalf("expected %q and trailing thought line after tools finished; okWork=%v okLast=%v texts=%v",
			tx.AgentWorkingLive(), okWork, okLast, tt.Texts())
	}
	if lastLineRect.Y <= workRect.Y {
		t.Fatalf("expected thought preview below main focus row: workY=%.1f lineY=%.1f", workRect.Y, lastLineRect.Y)
	}
	occurrences := 0
	for _, txt := range tt.Texts() {
		if txt == "Step 18 reasoning check across timeline items." {
			occurrences++
		}
	}
	if occurrences != 1 {
		t.Fatalf("expected thought line rendered once, got %d; texts=%v", occurrences, tt.Texts())
	}
	gs := sv.TimelineGroupState("turn-post-tool:think:" + span.key)
	if gs.Scroll == nil || ui.Untrack(gs.Scroll.MaxY) <= 0 || ui.Untrack(gs.Scroll.Y) < ui.Untrack(gs.Scroll.MaxY)-1 {
		t.Fatalf("expected completed long live thought opened mid-turn to start scrolled to bottom, scroll=%+v", gs.Scroll)
	}
}

// longThought is a thought the agent is at, with more lines than its box shows.
func longThought(turn string) (thought *AgentRenderItem, lines []string) {
	for i := 1; i <= 70; i++ {
		lines = append(lines, fmt.Sprintf("Live reasoning line %02d stays below the compact viewport.", i))
	}
	return &AgentRenderItem{ID: "th1", TurnID: turn, Kind: "thought", Status: "running", ThoughtText: strings.Join(lines, "\n\n")}, lines
}

// showsIn checks that a line can be read in the box that holds a thought.
func (a *chatWindow) showsIn(box string, line string) {
	a.t.Helper()
	scroll := a.sv.TimelineGroupState(box).Scroll
	if scroll == nil || ui.Untrack(scroll.MaxY) <= 0 || ui.Untrack(scroll.Y) >= ui.Untrack(scroll.MaxY)-1 {
		a.t.Fatalf("the quote did not scroll inside the thought: %+v", scroll)
	}
	for _, info := range a.AccessAll() {
		if strings.Contains(info.Name, line) && info.Bounds.H > 0 {
			return
		}
	}
	a.t.Fatalf("%q can't be read; texts=%v", line, a.Texts())
}

func TestCitationScrollsInsideRunningLiveThought(t *testing.T) {
	a := newChatWindow(t, 640, 520, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	a.works("turn-live")
	thought, lines := longThought("turn-live")
	a.says(askedIn("turn-live", "Go on"), thought)
	a.frames(4)
	a.leadsTo("th1", lines[4])
	a.showsIn("turn-live:think:"+latestLiveThoughtSpan(a.sv.Items[1:]).key, lines[4])
}

func TestManuallyCollapsedRunningLiveThoughtExpandsForCitation(t *testing.T) {
	a := newChatWindow(t, 640, 520, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	a.works("turn-collapsed")
	thought, lines := longThought("turn-collapsed")
	command := &AgentRenderItem{ID: "cmd1", TurnID: "turn-collapsed", Kind: "command", Completed: true, Status: "completed", Command: "go test ."}
	box := "turn-collapsed:think:" + latestLiveThoughtSpan([]*AgentRenderItem{command, thought}).key
	a.sv.TimelineGroupState(box).Override = -1
	a.says(askedIn("turn-collapsed", "Go on"), command, thought)
	a.frames(4)
	if a.HasText(lines[0]) {
		t.Fatal("a thought that was folded shows before the jump")
	}
	a.leadsTo("th1", lines[4])
	if a.sv.TimelineGroupState(box).Override <= 0 {
		t.Fatal("the jump did not open the thought that was folded")
	}
	if a.sv.TimelineGroupState("turn-collapsed:ephemeral").Override > 0 {
		t.Fatal("the jump opened everything the agent did instead of its thought")
	}
	a.showsIn(box, lines[4])
	saveBackgroundRunningSnapshot(t, a.Tester, "citation-manually-collapsed-live-thought.png")
}
