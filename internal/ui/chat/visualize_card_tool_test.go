package chat

import (
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func TestAgentVisualToolRefReadsSavedFragment(t *testing.T) {
	cases := []struct {
		name      string
		item      *agentchat.RenderItem
		wantOK    bool
		wantPath  string
		wantTitle string
	}{
		{
			name: "codex result text",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "mcp__kong-ctrlmcp__render_html",
				Completed: true, Status: "completed",
				Text: `{"path":"/tmp/cards/q4.html","title":"Q4 Revenue","mode":"wide"}`,
			},
			wantOK: true, wantPath: "/tmp/cards/q4.html", wantTitle: "Q4 Revenue",
		},
		{
			name: "claude result output with envelope",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "mcp__kong-ctrlmcp__render_html",
				Completed: true, Status: "completed",
				Output: `{"content":[{"type":"text","text":"{\"path\":\"/tmp/cards/a.html\",\"mode\":\"inline\"}"}]}`,
			},
			wantOK: true, wantPath: "/tmp/cards/a.html",
		},
		{
			name: "antigravity namespaced tool",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "mcp", ToolName: "mcp_kong-ctrlmcp_a1b2c3d4_render_html",
				Completed: true, Status: "completed",
				Output: `{"path":"/tmp/cards/b.html","title":"B"}`,
			},
			wantOK: true, wantPath: "/tmp/cards/b.html", wantTitle: "B",
		},
		{
			name: "still running",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "render_html",
				Completed: false, Status: "running",
				Text: `{"path":"/tmp/cards/q4.html"}`,
			},
		},
		{
			name: "failed",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "render_html",
				Completed: true, Status: "failed",
				Text: `{"path":"/tmp/cards/q4.html"}`,
			},
		},
		{
			name: "another control tool",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "session_read",
				Completed: true, Status: "completed",
				Text: `{"path":"/tmp/cards/q4.html"}`,
			},
		},
		{
			name: "external MCP server",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "other-mcp", ToolName: "render_html",
				Completed: true, Status: "completed",
				Text: `{"path":"/tmp/cards/q4.html"}`,
			},
		},
		{
			name: "no result yet",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "render_html",
				Completed: true, Status: "completed",
			},
		},
		{
			name: "malformed result",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "render_html",
				Completed: true, Status: "completed", Text: "saved",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref, ok := agentVisualToolRef(tc.item)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (ref %+v)", ok, tc.wantOK, ref)
			}
			if !ok {
				return
			}
			if ref.Path != tc.wantPath || ref.Title != tc.wantTitle {
				t.Fatalf("ref = %+v, want path %q title %q", ref, tc.wantPath, tc.wantTitle)
			}
		})
	}
}

func TestAgentVisualToolCardStaysVisibleWhenTraceCollapses(t *testing.T) {
	item := &agentchat.RenderItem{
		ID: "tool-1", Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "render_html",
		Completed: true, Status: "completed",
		Text: `{"path":"/tmp/cards/q4.html","title":"Q4"}`,
	}
	if got := agentGroupCollapsedDeliverableItems([]*AgentRenderItem{item}); len(got) != 1 || got[0] != item {
		t.Fatalf("running trace deliverables = %v", got)
	}
	sv := &SessionView{}
	seg := AgentTurnSegment{TraceItems: []*AgentRenderItem{item}}
	if got := agentCollapsedDeliverableItems(sv, seg); len(got) != 1 || got[0] != item {
		t.Fatalf("settled trace deliverables = %v", got)
	}
}

func TestAgentVisualCardFrameHeightMatchesPageUnderUIZoom(t *testing.T) {
	const pageHeight = 1782
	wv := &mygo.WebView{}
	for _, zoom := range []float32{0.8, 1.0, 1.05, 1.25, 1.5} {
		var page ui.Element
		tt := ui.NewTester(func() {
			ui.Current().SetZoom(zoom)
			ui.Box().Style(s.Width(s.Fill), s.BorderWidth(agentVisualCardBorder), s.BorderColor(s.RGB(200, 200, 200)), s.Overflow(s.Clip)).Children(func() {
				page = ui.WebView(wv).Style(s.Width(s.Fill), s.Height(cardPageHeight(pageHeight)))
			})
		}, 1200, 2400)
		t.Cleanup(tt.Close)
		tt.Frame()
		// mygo's windowWebViews multiplies the element's content DIPs by zoom
		// to get the window DIPs the page lays out at.
		high := page.LayoutBounds().H
		windowH := float64(high) * float64(zoom)
		if math.Abs(windowH-float64(pageHeight)) > 1.0 {
			t.Errorf("zoom %.2f: webview window height = %.2f (content %.2f), want %d",
				zoom, windowH, high, pageHeight)
		}
	}
}

func TestAnswerReadingsKeepCardsWhenTranslationStripsMarkers(t *testing.T) {
	const card = "\ue200visualize\ue202{\"path\":\"/tmp/cards/q4.html\",\"title\":\"Q4\"}\ue201"
	parts := answerParts("Before card.\n\n" + card + "\n\nAfter card.")
	if len(parts) != 3 || parts[1].Card == nil || parts[1].Card.Path != "/tmp/cards/q4.html" || parts[1].Card.Title != "Q4" {
		t.Fatalf("answer parts = %+v", parts)
	}
	kept := translationui.Reading{On: true, Done: true, Text: "卡片前说明。\n\n" + card + "\n\n卡片后说明。"}
	got := answerReadings(parts, kept)
	if len(got) != 2 || strings.TrimSpace(got[0].Text) != "卡片前说明。" || strings.TrimSpace(got[1].Text) != "卡片后说明。" {
		t.Fatalf("a translation with the card in it reads %+v", got)
	}
	// Without the card nothing tells the runs apart: all of it follows the last.
	dropped := translationui.Reading{On: true, Done: true, Text: "卡片前说明。\n\n卡片后说明。"}
	got = answerReadings(parts, dropped)
	if len(got) != 2 || got[0].Text != "" || !strings.Contains(got[1].Text, "卡片前说明。") || !strings.Contains(got[1].Text, "卡片后说明。") {
		t.Fatalf("a translation without the card reads %+v", got)
	}
}

type visualCardTransHost struct {
	translationui.Host
	tp prefs.TranslationPluginPreferences
}

func (visualCardTransHost) UseAdaptiveSheetViewport() bool { return false }

func (h visualCardTransHost) TranslationPrefs(string) prefs.TranslationPluginPreferences {
	return h.tp
}

func TestRenderAgentAssistantBodyPreservesCardUnderChineseTranslation(t *testing.T) {
	fake := newFakeChatHost()
	host := newNativeCardTestHost(fake, true, 720, 480)
	host.trans = translationui.NewController(visualCardTransHost{
		tp: prefs.TranslationPluginPreferences{Enabled: true, ReadingMode: prefs.TranslationModeChinese},
	})
	ctrl, _ := newTestChatController(fake)
	ctrl.Host = host
	item := &agentchat.RenderItem{
		ID: "msg-1", Kind: "assistant", Completed: true, Status: "completed",
		Text: "Here is the chart.\n\n\ue200visualize\ue202{\"path\":\"/tmp/cards/missing-card.json\",\"title\":\"Budget\",\"kind\":\"ui\"}\ue201",
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			"translation": {
				Status:     "ready",
				Translated: "这是图表。",
			},
		},
	}
	tt := ui.NewTester(func() {
		cp := testPane(ctrl, &kit.UIBlock{ID: "blk-1", SessionID: "sess-1"}, 720)
		answerItem{chatPane: cp, Item: item, Hovered: live.Just(false), Latest: live.Just(true), Footer: live.Just(false), Ended: live.Just(true)}.render()
	}, 720, 480)
	t.Cleanup(tt.Close)
	tt.Frame()
	if !tt.HasText("这是图表。") {
		t.Fatalf("expected translated prose, got texts=%v", tt.Texts())
	}
	if !tt.HasText("Budget") {
		t.Fatalf("expected preserved Budget card title, got texts=%v", tt.Texts())
	}
}

func TestAgentHTMLCardStateRejectsStaleGeneration(t *testing.T) {
	st := &agentHTMLCardState{}
	st.restyle(agentHTMLCardStyle{fontSize: 15})
	gen1, _, ok := st.begin()
	if !ok {
		t.Fatal("first begin should succeed")
	}
	if !st.noteHeight(gen1, 300) {
		t.Fatal("first height should be recorded")
	}
	if !st.restyle(agentHTMLCardStyle{dark: true, fontSize: 15}) {
		t.Fatal("a theme change should restyle the page")
	}
	if st.restyle(agentHTMLCardStyle{dark: true, fontSize: 15}) {
		t.Fatal("the same style must not reload the page")
	}
	gen2, style, ok := st.begin()
	if !ok || gen2 == gen1 || !style.dark {
		t.Fatalf("second begin = (%d, %+v, %v), want a new dark generation", gen2, style, ok)
	}
	if st.isCurrent(gen1) || st.fail(gen1) || st.noteHeight(gen1, 900) {
		t.Fatal("a stale generation must be ignored")
	}
	// The reloading page keeps the last height so the conversation does
	// not jump.
	if snap := st.snapshot(); snap.height != 300 {
		t.Fatalf("height while reloading = %d, want 300", snap.height)
	}
	if !st.noteHeight(gen2, 420) {
		t.Fatal("current generation height should be recorded")
	}
	if snap := st.snapshot(); snap.height != 420 || snap.failed {
		t.Fatalf("snapshot = %+v, want height 420", snap)
	}
}

func TestAgentHTMLCardStateFullscreenKeepsPageAndHeights(t *testing.T) {
	st := &agentHTMLCardState{}
	gen, _, _ := st.begin()
	st.noteHeight(gen, 300)
	if !st.enterFullscreen() {
		t.Fatal("enterFullscreen should succeed")
	}
	// The page measured at the viewer's width does not change the height
	// the conversation keeps for the card.
	st.noteHeight(gen, 1200)
	snap := st.snapshot()
	if !snap.fullscreen || snap.height != 300 || snap.fullHeight != 1200 {
		t.Fatalf("snapshot = %+v, want fullscreen with heights 300 and 1200", snap)
	}
	// The card's element going while it shows full screen keeps the page
	// until the viewer closes.
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if !st.isCurrent(gen) {
		t.Fatal("the page must stay while the viewer shows it")
	}
	st.exitFullscreen()
	if st.isCurrent(gen) {
		t.Fatal("closing the viewer must close the page of a card that went")
	}
	if st.enterFullscreen() {
		t.Fatal("a closed card cannot show full screen")
	}

	st2 := &agentHTMLCardState{}
	gen2, _, _ := st2.begin()
	st2.enterFullscreen()
	st2.exitFullscreen()
	if !st2.isCurrent(gen2) || st2.snapshot().fullscreen {
		t.Fatal("closing the viewer gives a live card its page back")
	}
}
