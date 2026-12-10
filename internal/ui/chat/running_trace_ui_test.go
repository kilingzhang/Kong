package chat

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	markdownui "kong/internal/ui/chat/markdown"
	"kong/internal/ui/kit"
	"kong/locales"
)

type runningTraceTestHost struct {
	*backgroundRunningTestHost
	markdown *markdownui.Controller
}

func newRunningTraceTestHost(fake *fakeChatHost) *runningTraceTestHost {
	return &runningTraceTestHost{
		backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake},
		markdown:                  markdownui.New(nil),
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

func (h *runningTraceTestHost) ProseLineHeight() float32 {
	return 1.62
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
	groups := BuildAgentTimelineGroups(items)
	live := latestLiveThoughtSpan(items)
	if live.key == "" {
		t.Fatal("expected a live thought span")
	}

	sv.TimelineGroupState("turn-live-thought:ephemeral").Override = 1
	sv.TimelineGroupState("turn-live-thought:think:" + live.key).Override = 1

	tx := locales.In("en")
	tt := ui.NewTesterWith(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Column(c).Padding(16).Children(func() {
			ctrl.renderAgentFocusedRunningTrace(c, agentMinimalTraceArgs{
				T: c.Theme(), P: p, Tones: kit.AgentChatTones(0, c.Theme(), p), Tx: tx,
				BlockID: "block-live-thought", Sv: sv, ProjectRoot: "/tmp",
				TraceKey: "turn-live-thought",
				Seg:      AgentTurnSegment{TurnID: "turn-live-thought", TraceItems: items},
				Sum:      AgentTurnTraceSummary{AnyTraceRunning: true},
				Groups:   groups, liveThought: live,
			})
		})
	}, 520, 420, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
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
	groups := BuildAgentTimelineGroups(items)
	live := latestLiveThoughtSpan(items)
	if live.key == "" || live.running {
		t.Fatalf("expected settled non-running liveThought span, got %+v", live)
	}

	tx := locales.In("en")
	tt := ui.NewTesterWith(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Column(c).Padding(16).Children(func() {
			ctrl.renderAgentFocusedRunningTrace(c, agentMinimalTraceArgs{
				T: c.Theme(), P: p, Tones: kit.AgentChatTones(0, c.Theme(), p), Tx: tx,
				BlockID: "block-post-tool-thought", Sv: sv, ProjectRoot: "/tmp",
				TraceKey: "turn-post-tool",
				Seg:      AgentTurnSegment{TurnID: "turn-post-tool", TraceItems: items},
				Sum:      AgentTurnTraceSummary{AnyTraceRunning: true},
				Groups:   groups, liveThought: live,
			})
		})
	}, 520, 420, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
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
	gs := sv.TimelineGroupState("turn-post-tool:think:" + live.key)
	if gs.Scroll == nil || gs.Scroll.MaxY <= 0 || gs.Scroll.Y < gs.Scroll.MaxY-1 {
		t.Fatalf("expected completed long live thought opened mid-turn to start scrolled to bottom, scroll=%+v", gs.Scroll)
	}
}
