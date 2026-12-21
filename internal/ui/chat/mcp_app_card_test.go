package chat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	mcpappui "kong/internal/ui/chat/mcpapp"
	"kong/internal/ui/kit"
	"kong/locales"
)

func mcpAppItem(meta *agentproto.McpAppMeta) *agentchat.RenderItem {
	return &agentchat.RenderItem{
		ID: "call-1", Kind: "mcp_tool", ToolServer: "weather", ToolName: "forecast",
		Completed: true, Status: "completed", McpApp: meta,
	}
}

func TestAgentMcpAppRefRequiresCompletedApp(t *testing.T) {
	full := &agentproto.McpAppMeta{Server: "weather", Tool: "forecast", ResourceURI: "ui://weather/card.html"}
	cases := []struct {
		name string
		item *agentchat.RenderItem
		ok   bool
	}{
		{"completed app", mcpAppItem(full), true},
		{"plain tool", mcpAppItem(nil), false},
		{"running", func() *agentchat.RenderItem {
			it := mcpAppItem(full)
			it.Completed, it.Status = false, "running"
			return it
		}(), false},
		{"failed", func() *agentchat.RenderItem {
			it := mcpAppItem(full)
			it.Status = "failed"
			return it
		}(), false},
		{"no server", mcpAppItem(&agentproto.McpAppMeta{ResourceURI: "ui://weather/card.html"}), false},
		{"not a ui resource", mcpAppItem(&agentproto.McpAppMeta{Server: "weather", ResourceURI: "https://example.com/card.html"}), false},
		{"another kind", func() *agentchat.RenderItem {
			it := mcpAppItem(full)
			it.Kind = "command"
			return it
		}(), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			meta, ok := agentMcpAppRef(tc.item)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v (meta %+v)", ok, tc.ok, meta)
			}
		})
	}
}

func TestAgentMcpAppCardStaysVisibleWhenTraceCollapses(t *testing.T) {
	item := mcpAppItem(&agentproto.McpAppMeta{Server: "weather", Tool: "forecast", ResourceURI: "ui://weather/card.html"})
	if got := agentGroupCollapsedDeliverableItems([]*AgentRenderItem{item}); len(got) != 1 || got[0] != item {
		t.Fatalf("running trace deliverables = %v", got)
	}
	sv := &SessionView{}
	seg := AgentTurnSegment{TraceItems: []*AgentRenderItem{item}}
	if got := agentCollapsedDeliverableItems(sv, seg); len(got) != 1 || got[0] != item {
		t.Fatalf("settled trace deliverables = %v", got)
	}
	failed := mcpAppItem(&agentproto.McpAppMeta{Server: "weather", Tool: "forecast", ResourceURI: "ui://weather/card.html"})
	failed.Status = "failed"
	if got := agentGroupCollapsedDeliverableItems([]*AgentRenderItem{failed}); len(got) != 0 {
		t.Fatalf("failed call stayed a deliverable: %v", got)
	}
}

func TestWriteMcpAppDownloadKeepsExistingFiles(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "report.txt")
	if err := os.WriteFile(existing, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	file := mcpappui.Download{Name: "report.txt", Bytes: []byte("new")}
	if err := writeMcpAppDownload(dir, file); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(existing); err != nil || string(raw) != "old" {
		t.Fatalf("existing file = %q, %v", raw, err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "report 2.txt")); err != nil || string(raw) != "new" {
		t.Fatalf("saved file = %q, %v", raw, err)
	}
	if err := writeMcpAppDownload(dir, file); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "report 3.txt")); err != nil {
		t.Fatalf("third save = %v", err)
	}
}

func TestMcpAppDetailCompactsAndTruncates(t *testing.T) {
	if got := mcpAppDetail(nil); got != "" {
		t.Errorf("empty arguments = %q", got)
	}
	if got := mcpAppDetail(json.RawMessage(`{ "city": "Oslo" }`)); got != `{"city":"Oslo"}` {
		t.Errorf("compacted = %q", got)
	}
	big := json.RawMessage(`{"text":"` + strings.Repeat("x", agentMcpAppConfirmDetailBytes*2) + `"}`)
	got := mcpAppDetail(big)
	if !strings.HasSuffix(got, "…") || len([]rune(got)) != agentMcpAppConfirmDetailBytes+1 {
		t.Errorf("truncated detail has %d runes", len([]rune(got)))
	}
}

// TestAgentMcpAppThemeReload covers the appearance handoff: a theme change
// reloads a running app under the new color scheme, keeps a torn-down app
// closed, and lets "Show app" load it again.
func TestAgentMcpAppThemeReload(t *testing.T) {
	st := &agentMcpAppCardState{started: true, height: 320}
	if st.noteTheme(false) {
		t.Fatal("unchanged theme must not reload")
	}
	if !st.noteTheme(true) || !st.isDark() {
		t.Fatal("theme change was not recorded")
	}
	st.reloadForTheme()
	st.mu.Lock()
	started, height := st.started, st.height
	st.mu.Unlock()
	if started || height != 0 {
		t.Fatalf("expected a fresh load, got started=%v height=%d", started, height)
	}
	st.closeByApp()
	st.reloadForTheme()
	if _, _, _, appClosed, _ := st.snapshot(); !appClosed {
		t.Fatal("a closed app must stay closed across theme changes")
	}
	st.reopen()
	gen, ok := st.begin()
	if !ok {
		t.Fatal("Show app must load the reopened app")
	}
	if !st.isDark() {
		t.Fatal("the reopened app must keep the current appearance")
	}
	if st.noteHeight(gen-1, 500) {
		t.Fatal("stale generation height must be ignored")
	}
	if !st.noteHeight(gen, 480) {
		t.Fatal("current generation height must be recorded")
	}
}

func TestAgentMcpAppSessionApprovalAndPlatform(t *testing.T) {
	fake := newFakeChatHost()
	host := newNativeCardTestHost(fake, false, 390, 844)
	ctrl, _ := newTestChatController(fake)
	ctrl.Host = host
	if got := ctrl.mcpAppPlatform(); got != "mobile" {
		t.Fatalf("mcpAppPlatform() = %q, want mobile", got)
	}
	host.desktop = true
	if got := ctrl.mcpAppPlatform(); got != "desktop" {
		t.Fatalf("mcpAppPlatform() = %q, want desktop", got)
	}

	if ctrl.isMcpAppToolApproved("sess-1", "weather", "set_alert") {
		t.Fatal("expected unapproved tool initially")
	}
	ctrl.approveMcpAppToolForSession("sess-1", "weather", "set_alert")
	if !ctrl.isMcpAppToolApproved("sess-1", "weather", "set_alert") {
		t.Fatal("expected tool approved for sess-1")
	}
	if ctrl.isMcpAppToolApproved("sess-2", "weather", "set_alert") {
		t.Fatal("approval must not leak across sessions")
	}
	if ctrl.isMcpAppToolApproved("sess-1", "weather", "delete_all") {
		t.Fatal("approval must not leak across tool names")
	}
}

func TestAgentMcpAppFullscreenOpensViewerAndCloses(t *testing.T) {
	fake := newFakeChatHost()
	host := newNativeCardTestHost(fake, true, 800, 600)
	ctrl, _ := newTestChatController(fake)
	ctrl.Host = host
	st := &agentMcpAppCardState{
		server: "weather", title: "Forecast App", blockID: "blk-app",
		host: &mcpappui.Host{App: mcpappui.App{Server: "weather", Tool: "forecast"}},
	}
	surface := &agentMcpAppSurface{a: ctrl, st: st}
	blk := &kit.UIBlock{ID: "blk-app", SessionID: "sess-app"}
	tx := locales.In("en")
	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		tones := kit.AgentChatTones(1, tTheme, p)
		ctrl.renderAgentCardFullscreenOverlay(c, &chatPaneRenderCtx{T: tTheme, P: p, Tones: tones, Tx: tx, Blk: blk})
	}, 800, 600)
	showing := func() bool { return ctrl.cardFullscreenForBlock("blk-app") != nil }

	// The app asking for full screen opens the viewer over the window.
	if got := surface.RequestDisplayMode(t.Context(), "fullscreen"); got != "fullscreen" {
		t.Fatalf("RequestDisplayMode = %q", got)
	}
	tt.Frame()
	if !showing() || !st.isFullscreen() {
		t.Fatal("the viewer should show the app")
	}
	if !tt.HasText("Forecast App") || !tt.HasText("Close") {
		t.Fatalf("the viewer should show the app's title and Close; texts=%v", tt.Texts())
	}
	if err := tt.Click("Close"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if st.isFullscreen() || showing() {
		t.Fatal("Close should return the app inline")
	}

	// Escape closes it too.
	surface.RequestDisplayMode(t.Context(), "fullscreen")
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if st.isFullscreen() || showing() {
		t.Fatal("Escape should return the app inline")
	}

	// The app going back inline, or tearing down, closes the viewer.
	surface.RequestDisplayMode(t.Context(), "fullscreen")
	tt.Frame()
	surface.RequestDisplayMode(t.Context(), "inline")
	tt.Frame()
	if showing() {
		t.Fatal("the app going inline should close the viewer")
	}
	surface.RequestDisplayMode(t.Context(), "fullscreen")
	tt.Frame()
	surface.RequestTeardown()
	tt.Frame()
	if showing() || st.isFullscreen() {
		t.Fatal("a teardown in full screen should return the app inline")
	}
}
