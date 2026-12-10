package chat

import (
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
