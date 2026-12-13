package chat

import (
	"math"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/genui"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestAgentVisualToolRefReadsSavedFragment(t *testing.T) {
	cases := []struct {
		name      string
		item      *agentchat.RenderItem
		wantOK    bool
		wantPath  string
		wantTitle string
		wantMode  string
	}{
		{
			name: "codex result text",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "mcp__kong-ctrlmcp__render_html",
				Completed: true, Status: "completed",
				Text: `{"path":"/tmp/cards/q4.html","title":"Q4 Revenue","mode":"wide"}`,
			},
			wantOK: true, wantPath: "/tmp/cards/q4.html", wantTitle: "Q4 Revenue", wantMode: "wide",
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
			if ref.Path != tc.wantPath || ref.Title != tc.wantTitle || ref.Mode != tc.wantMode {
				t.Fatalf("ref = %+v, want path %q title %q mode %q", ref, tc.wantPath, tc.wantTitle, tc.wantMode)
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
		var wvBounds ui.Rect
		tt := ui.NewTester(func(c *ui.Context) {
			c.SetZoom(zoom)
			frame := ui.Box(c.Key("card-frame")).FillWidth().
				Height(agentVisualCardFrameHeight(c, pageHeight)).
				Border(agentVisualCardBorder, ui.RGB(200, 200, 200)).Clip()
			frame.Children(func() {
				wvEl := ui.WebView(c.Key("card-wv"), wv).Fill()
				wvBounds = wvEl.Bounds()
			})
		}, 1200, 2400)
		tt.Frame()
		// mygo's windowWebViews multiplies the element's content DIPs by zoom
		// to get the window DIPs the page lays out at.
		windowH := float64(wvBounds.H) * float64(zoom)
		if math.Abs(windowH-float64(pageHeight)) > 1.0 {
			t.Errorf("zoom %.2f: webview window height = %.2f (content %.2f), want %d",
				zoom, windowH, wvBounds.H, pageHeight)
		}
	}
}

func TestMergeVisualSegmentsPreservesCardsWhenTranslationStripsMarkers(t *testing.T) {
	orig := "Before card.\n\n\ue200visualize\ue202{\"path\":\"/tmp/cards/q4.html\",\"title\":\"Q4\"}\ue201\n\nAfter card."
	translatedDropped := "卡片前说明。\n\n卡片后说明。"
	segs, ok := mergeVisualSegments(translatedDropped, orig)
	if !ok {
		t.Fatal("expected mergeVisualSegments to restore stripped card reference")
	}
	if !genui.HasReferences(segs) {
		t.Fatalf("expected restored reference, got %+v", segs)
	}
	foundCard := false
	for _, seg := range segs {
		if seg.Ref != nil && seg.Ref.Path == "/tmp/cards/q4.html" && seg.Ref.Title == "Q4" {
			foundCard = true
		}
	}
	if !foundCard {
		t.Fatalf("restored card missing from segments: %+v", segs)
	}

	// Already preserved marker is not duplicated.
	translatedKept := "卡片前说明。\n\n\ue200visualize\ue202{\"path\":\"/tmp/cards/q4.html\",\"title\":\"Q4\"}\ue201\n\n卡片后说明。"
	segsKept, ok := mergeVisualSegments(translatedKept, orig)
	if !ok {
		t.Fatal("expected segments with preserved marker")
	}
	refCount := 0
	for _, seg := range segsKept {
		if seg.Ref != nil {
			refCount++
		}
	}
	if refCount != 1 {
		t.Fatalf("refCount = %d, want 1", refCount)
	}
}

type visualCardTransHost struct {
	translationui.Host
	tp prefs.TranslationPluginPreferences
}

func (h visualCardTransHost) TranslationPrefs(string) prefs.TranslationPluginPreferences {
	return h.tp
}

type visualCardChatHost struct {
	*fakeChatHost
	trans *translationui.Controller
}

func (h *visualCardChatHost) Translation() *translationui.Controller     { return h.trans }
func (h *visualCardChatHost) BlockWorkspaceServerIDByID(string) string     { return gateway.LocalServerID }
func (h *visualCardChatHost) AgentRunOnMain(fn func()) {
	if fn != nil {
		fn()
	}
}

func TestRenderAgentAssistantBodyPreservesCardUnderChineseTranslation(t *testing.T) {
	fake := newFakeChatHost()
	host := &visualCardChatHost{
		fakeChatHost: fake,
		trans: translationui.NewController(visualCardTransHost{
			tp: prefs.TranslationPluginPreferences{
				Enabled:     true,
				ReadingMode: prefs.TranslationModeChinese,
			},
		}),
	}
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
	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		tones := kit.AgentChatTones(1, tTheme, p)
		ctrl.renderAgentAssistantBody(c, agentCitationCardArgs{
			T: tTheme, P: p, Tones: tones, Tx: locales.In("en"),
			BlockID: "blk-1", Item: item,
		})
	}, 720, 480)
	tt.Frame()
	if !tt.HasText("这是图表。") {
		t.Fatalf("expected translated prose, got texts=%v", tt.Texts())
	}
	if !tt.HasText("Budget") {
		t.Fatalf("expected preserved Budget card title, got texts=%v", tt.Texts())
	}
}

func TestAgentVisualCardStateRejectsStaleGeneration(t *testing.T) {
	st := &agentVisualCardState{dark: false}
	gen1, ok := st.begin()
	if !ok {
		t.Fatal("first begin should succeed")
	}
	if !st.noteTheme(true) {
		t.Fatal("theme change should report changed")
	}
	st.reloadForTheme()
	gen2, ok := st.begin()
	if !ok || gen2 == gen1 {
		t.Fatalf("second begin = (%d, %v), want new generation", gen2, ok)
	}
	if st.isCurrent(gen1) {
		t.Fatal("stale generation should not be current")
	}
	if st.fail(gen1) {
		t.Fatal("stale failure must be ignored")
	}
	if st.noteHeight(gen1, 900) {
		t.Fatal("stale height must be ignored")
	}
	if !st.noteHeight(gen2, 420) {
		t.Fatal("current generation height should be recorded")
	}
	_, height, failed := st.snapshot()
	if height != 420 || failed {
		t.Fatalf("snapshot = (height=%d, failed=%v), want (420, false)", height, failed)
	}
}
