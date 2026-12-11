package chat

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/citation"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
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

func (h *runningTraceTestHost) NewMarkdownImageLoader(string, *kongrpc.Client, string, bool) func(string) (ui.ImageSource, error) {
	return nil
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

func TestCollapsedThoughtPendingCitationExpandsGroup(t *testing.T) {
	fake := newFakeChatHost()
	host := newRunningTraceTestHost(fake)
	ctrl := newRunningTraceTestController(host)
	fake.layout.Blocks["block-thought-citation"] = &kit.UIBlock{
		ID: "block-thought-citation", SessionID: "sess-thought-citation",
	}

	sv := ctrl.State.EnsureSessionView("sess-thought-citation")
	items := []*AgentRenderItem{
		{ID: "th1", TurnID: "turn-1", Kind: "thought", Completed: true, Status: "completed", ThoughtText: "Alpha beta gamma."},
		{ID: "th2", TurnID: "turn-1", Kind: "thought", Completed: true, Status: "completed", ThoughtText: "Second thought."},
	}
	const stateKey = "turn-1:think:th1"
	text := items[0].ThoughtText
	cit := citation.Citation{
		Version:       citation.Version,
		EnvironmentID: "local",
		ThreadID:      "sess-thought-citation",
		MessageID:     "th1",
		Text:          text,
		Start:         0,
		End:           citation.RuneLen(text),
	}
	pv := ctrl.State.EnsurePaneView("block-thought-citation")
	pv.Citations.citationPendingReveal = &cit

	tx := locales.In("en")
	tt := ui.NewTesterWith(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tc := AgentTimelineTraceCtx{
			T: c.Theme(), P: p, Tones: kit.AgentChatTones(0, c.Theme(), p), Tx: tx,
			Pv: pv, BlockID: "block-thought-citation", Sv: sv, ProjectRoot: "/tmp",
			TraceKey: "turn-1",
		}
		mdOpts := &markdown.Options{Theme: markdown.DefaultTheme(c.Theme())}
		ui.Column(c).Padding(16).Children(func() {
			ctrl.renderAgentThoughtDisclosure(c, tc, mdOpts, agentThoughtDisclosureSpec{
				stateKey: stateKey,
				items:    items,
				openMode: agentThoughtOpenDefault,
			})
		})
	}, 520, 320, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	tt.Frame()

	if gs := sv.TimelineGroupState(stateKey); gs.Override <= 0 {
		t.Fatalf("pending citation did not expand its thought group: %+v", gs)
	}
	for _, id := range []string{"th1", "th2"} {
		if bounds, ok := pv.MdLayout.itemBounds[id]; !ok || bounds.H <= 0 {
			t.Fatalf("thought item %q did not register its citation bounds: %+v", id, pv.MdLayout.itemBounds)
		}
	}
}

func TestPendingCitationOpensFocusedTraceHistory(t *testing.T) {
	fake := newFakeChatHost()
	host := newRunningTraceTestHost(fake)
	ctrl := newRunningTraceTestController(host)
	fake.layout.Blocks["block-history-citation"] = &kit.UIBlock{
		ID: "block-history-citation", SessionID: "sess-history-citation",
	}

	sv := ctrl.State.EnsureSessionView("sess-history-citation")
	thought := &AgentRenderItem{
		ID: "th-old", TurnID: "turn-history", Kind: "thought",
		Completed: true, Status: "completed", ThoughtText: "Earlier thought.",
	}
	command := &AgentRenderItem{
		ID: "cmd-now", TurnID: "turn-history", Kind: "command",
		Status: "running", Command: "go test .",
	}
	items := []*AgentRenderItem{thought, command}
	const traceKey = "turn-history"
	cit := citation.Citation{
		Version:       citation.Version,
		EnvironmentID: "local",
		ThreadID:      "sess-history-citation",
		MessageID:     thought.ID,
		Text:          thought.ThoughtText,
		Start:         0,
		End:           citation.RuneLen(thought.ThoughtText),
	}
	pv := ctrl.State.EnsurePaneView("block-history-citation")
	pv.Citations.citationPendingReveal = &cit

	tx := locales.In("en")
	tt := ui.NewTesterWith(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Column(c).Padding(16).Children(func() {
			ctrl.renderAgentFocusedRunningTrace(c, agentMinimalTraceArgs{
				T: c.Theme(), P: p, Tones: kit.AgentChatTones(0, c.Theme(), p), Tx: tx,
				Pv: pv, BlockID: "block-history-citation", Sv: sv, ProjectRoot: "/tmp",
				TraceKey: traceKey,
				Seg:      AgentTurnSegment{TurnID: traceKey, TraceItems: items},
				Sum:      AgentTurnTraceSummary{AnyTraceRunning: true},
				Groups:   BuildAgentTimelineGroups(items),
			})
		})
	}, 520, 420, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()

	if gs := sv.TimelineGroupState(traceKey + ":ephemeral"); gs.Override <= 0 {
		t.Fatalf("pending citation did not open the focused history drawer: %+v", gs)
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

func TestCitationScrollsInsideRunningLiveThought(t *testing.T) {
	fake := newFakeChatHost()
	host := newRunningTraceTestHost(fake)
	ctrl := newRunningTraceTestController(host)
	const sessionID = "sess-live-citation"
	fake.layout.Blocks["block-live-citation"] = &kit.UIBlock{ID: "block-live-citation", SessionID: sessionID}

	sv := ctrl.State.EnsureSessionView(sessionID)
	sv.Status, sv.ActiveTurnID = "running", "turn-live"
	lines := make([]string, 0, 70)
	for i := 1; i <= 70; i++ {
		lines = append(lines, fmt.Sprintf("Live reasoning line %02d stays below the compact viewport.", i))
	}
	targetLine := lines[4]
	thought := &AgentRenderItem{
		ID: "th1", TurnID: "turn-live", Kind: "thought", Status: "running",
		ThoughtText: strings.Join(lines, "\n\n"),
	}
	items := []*AgentRenderItem{thought}
	live := latestLiveThoughtSpan(items)
	if !live.running {
		t.Fatalf("expected running live thought, got %+v", live)
	}
	start := len([]rune(thought.ThoughtText[:strings.Index(thought.ThoughtText, targetLine)]))
	cit := citation.Citation{
		Version:       citation.Version,
		EnvironmentID: "local",
		ThreadID:      sessionID,
		MessageID:     thought.ID,
		Text:          targetLine,
		Start:         start,
		End:           start + citation.RuneLen(targetLine),
	}
	pv := ctrl.State.EnsurePaneView("block-live-citation")
	pv.ScrollAnchor.LastSessionID = sessionID
	phase := 0
	tx := locales.In("en")
	tt := ui.NewTesterWith(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Column(c).Padding(16).Children(func() {
			ctrl.renderAgentFocusedRunningTrace(c, agentMinimalTraceArgs{
				T: c.Theme(), P: p, Tones: kit.AgentChatTones(0, c.Theme(), p), Tx: tx,
				Pv: pv, BlockID: "block-live-citation", Sv: sv, ProjectRoot: "/tmp",
				TraceKey: "turn-live",
				Seg:      AgentTurnSegment{TurnID: "turn-live", TraceItems: items},
				Sum:      AgentTurnTraceSummary{AnyTraceRunning: true},
				Groups:   BuildAgentTimelineGroups(items), liveThought: live,
			})
		})
		if phase == 1 {
			rect, ok := pv.MdLayout.itemBounds[thought.ID]
			if !ok || rect.H <= 0 {
				t.Errorf("running thought did not register citation bounds: %+v", pv.MdLayout.itemBounds)
				return
			}
			ctrl.agentScrollToCitation(c, pv, rect, cit, nil)
			phase = 2
		}
	}, 640, 520, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	for range 3 {
		tt.Frame()
	}
	phase = 1
	for range 3 {
		tt.Frame()
	}
	gs := sv.TimelineGroupState("turn-live:think:" + live.key)
	if gs.Scroll == nil || gs.Scroll.MaxY <= 0 || gs.Scroll.Y >= gs.Scroll.MaxY-1 {
		t.Fatalf("citation did not scroll inside the running live thought: %+v", gs.Scroll)
	}
	found := false
	for _, info := range tt.AccessAll() {
		if strings.Contains(info.Name, targetLine) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("quoted live reasoning line is not exposed after reveal: %v", tt.Texts())
	}
}

func TestManuallyCollapsedRunningLiveThoughtExpandsForCitation(t *testing.T) {
	fake := newFakeChatHost()
	host := newRunningTraceTestHost(fake)
	ctrl := newRunningTraceTestController(host)
	const sessionID = "sess-live-collapsed-citation"
	fake.layout.Blocks["block-live-collapsed"] = &kit.UIBlock{ID: "block-live-collapsed", SessionID: sessionID}

	sv := ctrl.State.EnsureSessionView(sessionID)
	sv.Status, sv.ActiveTurnID = "running", "turn-collapsed"
	lines := make([]string, 0, 70)
	for i := 1; i <= 70; i++ {
		lines = append(lines, fmt.Sprintf("Collapsed reasoning line %02d stays below the expanded viewport.", i))
	}
	targetLine := lines[4]
	thought := &AgentRenderItem{
		ID: "th1", TurnID: "turn-collapsed", Kind: "thought", Status: "running",
		ThoughtText: strings.Join(lines, "\n\n"),
	}
	command := &AgentRenderItem{
		ID: "cmd1", TurnID: "turn-collapsed", Kind: "command", Completed: true,
		Status: "completed", Command: "go test .",
	}
	items := []*AgentRenderItem{command, thought}
	live := latestLiveThoughtSpan(items)
	if !live.running {
		t.Fatalf("expected running live thought, got %+v", live)
	}
	stateKey := "turn-collapsed:think:" + live.key
	sv.TimelineGroupState(stateKey).Override = -1
	start := len([]rune(thought.ThoughtText[:strings.Index(thought.ThoughtText, targetLine)]))
	cit := citation.Citation{
		Version:       citation.Version,
		EnvironmentID: "local",
		ThreadID:      sessionID,
		MessageID:     thought.ID,
		Text:          targetLine,
		Start:         start,
		End:           start + citation.RuneLen(targetLine),
	}
	pv := ctrl.State.EnsurePaneView("block-live-collapsed")
	pv.ScrollAnchor.LastSessionID = sessionID
	phase := 0
	tx := locales.In("en")
	tt := ui.NewTesterWith(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Column(c).Padding(16).Children(func() {
			ctrl.renderAgentFocusedRunningTrace(c, agentMinimalTraceArgs{
				T: c.Theme(), P: p, Tones: kit.AgentChatTones(0, c.Theme(), p), Tx: tx,
				Pv: pv, BlockID: "block-live-collapsed", Sv: sv, ProjectRoot: "/tmp",
				TraceKey: "turn-collapsed",
				Seg:      AgentTurnSegment{TurnID: "turn-collapsed", TraceItems: items},
				Sum:      AgentTurnTraceSummary{AnyTraceRunning: true},
				Groups:   BuildAgentTimelineGroups(items), liveThought: live,
			})
		})
		if phase == 1 {
			rect, ok := pv.MdLayout.itemBounds[thought.ID]
			if !ok || rect.H <= 0 {
				t.Errorf("expanded thought did not register citation bounds: %+v", pv.MdLayout.itemBounds)
				return
			}
			ctrl.agentScrollToCitation(c, pv, rect, cit, nil)
			phase = 2
		}
	}, 640, 520, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	for _, text := range tt.Texts() {
		if text == lines[0] {
			t.Fatalf("manually collapsed live thought rendered its body before the citation jump")
		}
	}

	pv.Citations.citationPendingReveal = &cit
	for range 3 {
		tt.Frame()
	}

	gs := sv.TimelineGroupState(stateKey)
	if gs.Override <= 0 {
		t.Fatalf("citation jump did not reopen the manually collapsed live thought: %+v", gs)
	}
	if eph := sv.TimelineGroupState("turn-collapsed:ephemeral"); eph.Override > 0 {
		t.Fatalf("citation fell back to expanding the history drawer instead of the live thought: %+v", eph)
	}
	phase = 1
	for range 3 {
		tt.Frame()
	}
	if gs.Scroll == nil || gs.Scroll.MaxY <= 0 || gs.Scroll.Y >= gs.Scroll.MaxY-1 {
		t.Fatalf("citation did not scroll inside the reopened live thought: %+v", gs.Scroll)
	}
	found := false
	for _, info := range tt.AccessAll() {
		if strings.Contains(info.Name, targetLine) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("quoted live reasoning line is not exposed after reopening: %v", tt.Texts())
	}
	saveBackgroundRunningSnapshot(t, tt, "citation-manually-collapsed-live-thought.png")
}
