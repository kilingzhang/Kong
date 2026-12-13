package chat

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/genui"
	"kong/internal/ui/kit"
	"kong/locales"
)

type nativeCardTestHost struct {
	*fakeChatHost
	desktop bool
	winW    float32
	winH    float32
}

func (h *nativeCardTestHost) IsDesktopPlatform() bool                 { return h.desktop }
func (h *nativeCardTestHost) BlockWorkspaceServerIDByID(string) string { return gateway.LocalServerID }
func (h *nativeCardTestHost) AgentScrollGlideAnim() ui.Animation       { return ui.Animation{} }
func (h *nativeCardTestHost) Viewport() kit.ViewportProfile {
	return kit.ViewportProfile{
		WindowW: h.winW, WindowH: h.winH,
		UsableW: h.winW, UsableH: h.winH,
	}
}
func (h *nativeCardTestHost) AgentRunOnMain(fn func()) {
	if fn != nil {
		fn()
	}
}

func sampleNativeUISpec() string {
	return `{
		"title": "Latency Report",
		"subtitle": "Last 24h",
		"mode": "wide",
		"blocks": [
			{"type": "metrics", "items": [
				{"label": "P95", "value": "142ms", "delta": "-12%", "tone": "positive"},
				{"label": "Errors", "value": "0.4%", "delta": "+0.1%", "tone": "warn"},
				{"label": "RPS", "value": "4,210", "delta": "+9%", "tone": "accent"}
			]},
			{"type": "chart", "kind": "bar", "title": "Throughput", "unit": "rps",
			 "labels": ["Mon", "Tue", "Wed"],
			 "series": [
				{"name": "API", "values": [1200, 1450, 1600]},
				{"name": "Web", "values": [800, 900, 950]}
			 ]},
			{"type": "chart", "kind": "line", "title": "Trend",
			 "labels": ["T1", "T2", "T3"],
			 "series": [{"name": "Latency", "tone": "negative", "values": [180, 150, 142]}]},
			{"type": "chart", "kind": "progress", "title": "Quota", "unit": "%",
			 "labels": ["CPU", "RAM"],
			 "series": [{"name": "Usage", "values": [64, 78]}]},
			{"type": "table", "sortable": true,
			 "columns": [{"label": "Service"}, {"label": "Latency", "align": "end"}],
			 "rows": [["gateway", "18ms"], ["worker", "142ms"], ["auth", "9ms"]]},
			{"type": "list", "variant": "kv", "items": [
				{"label": "Region", "value": "ap-east-1", "tone": "accent"}
			]},
			{"type": "list", "variant": "timeline", "items": [
				{"title": "Deploy", "subtitle": "Rollout complete", "status": "done", "tone": "positive"},
				{"title": "Verify", "subtitle": "Canary healthy", "status": "active", "tone": "accent"}
			]},
			{"type": "list", "variant": "checklist", "items": [
				{"title": "Update alerts", "checked": false},
				{"title": "Archive trace", "checked": true}
			]},
			{"type": "comparison", "compare": [
				{"title": "Current", "rows": [{"label": "Cost", "value": "$120"}]},
				{"title": "Optimized", "badge": "Best", "recommended": true, "rows": [{"label": "Cost", "value": "$75"}]}
			]},
			{"type": "tabs", "tabs": [
				{"label": "Overview", "blocks": [{"type": "text", "text": "Summary overview text"}]},
				{"label": "Details", "blocks": [{"type": "callout", "tone": "warn", "title": "Watch", "body": "Tail spike detected"}]}
			]},
			{"type": "divider"},
			{"type": "actions", "items": [
				{"label": "Investigate Spike", "style": "primary", "prompt": "Check worker P95 latency"},
				{"label": "Copy Query", "copy_text": "SELECT * FROM traces"}
			]}
		]
	}`
}

func TestAgentVisualToolRefSupportsRenderUIAndHTMLRender(t *testing.T) {
	cases := []struct {
		name     string
		item     *agentchat.RenderItem
		wantOK   bool
		wantPath string
		wantKind string
		wantMode string
	}{
		{
			name: "render_ui tool",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "mcp__kong-ctrlmcp__render_ui",
				Completed: true, Status: "completed",
				Text: `{"path":"/tmp/cards/metrics.json","title":"Metrics","mode":"wide"}`,
			},
			wantOK: true, wantPath: "/tmp/cards/metrics.json", wantKind: genui.FragmentKindUI, wantMode: "wide",
		},
		{
			name: "t3 html_render flat output",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "t3code", ToolName: "html_render",
				Completed: true, Status: "completed",
				Output: `{"path":"/tmp/cards/t3.html","title":"T3 Card","mode":"wide"}`,
			},
			wantOK: true, wantPath: "/tmp/cards/t3.html", wantKind: genui.FragmentKindHTML, wantMode: "wide",
		},
		{
			name: "t3 html_render nested payload",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "", ToolName: "mcp__t3__html_render",
				Completed: true, Status: "completed",
				Output: `{"htmlRender":{"path":"/tmp/cards/nested.html","title":"Nested"}}`,
			},
			wantOK: true, wantPath: "/tmp/cards/nested.html", wantKind: genui.FragmentKindHTML,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref, ok := agentVisualToolRef(tc.item)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if ref.Path != tc.wantPath || ref.Kind != tc.wantKind || ref.Mode != tc.wantMode {
				t.Fatalf("ref = %+v, want path=%q kind=%q mode=%q", ref, tc.wantPath, tc.wantKind, tc.wantMode)
			}
		})
	}
}

func TestNativeCardRendersAllBlocksAndInteractionsDesktopAndMobile(t *testing.T) {
	specPath := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(specPath, []byte(sampleNativeUISpec()), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, layout := range []struct {
		name    string
		desktop bool
		w, h    float32
	}{
		{"desktop", true, 1000, 1800},
		{"mobile", false, 390, 1800},
	} {
		t.Run(layout.name, func(t *testing.T) {
			fake := newFakeChatHost()
			host := &nativeCardTestHost{fakeChatHost: fake, desktop: layout.desktop, winW: layout.w, winH: layout.h}
			ctrl, _ := newTestChatController(fake)
			ctrl.Host = host
			blk := &kit.UIBlock{ID: "blk-native-" + layout.name, SessionID: "sess-native"}
			pv := ctrl.State.EnsurePaneView(blk.ID)
			tx := locales.In("en")

			render := func(c *ui.Context) {
				tTheme := c.Theme()
				p := kit.Colors(tTheme.Dark)
				tones := kit.AgentChatTones(1, tTheme, p)
				ui.Column(c.Key("root")).FillWidth().Padding(8).Children(func() {
					ctrl.renderAgentVisualCard(c, agentVisualCardArgs{
						T: tTheme, P: p, Tones: tones, Tx: tx,
						BlockID: blk.ID, Key: "card-test",
						Path: specPath, Title: "Latency Report",
						Mode: genui.FragmentModeWide, Kind: genui.FragmentKindUI,
					})
				})
				ctrl.renderAgentExpandedCardOverlay(c, &chatPaneRenderCtx{
					T: tTheme, P: p, Tones: tones, Tx: tx, Blk: blk,
				})
			}

			tt := ui.NewTester(render, int(layout.w), int(layout.h))
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				tt.Frame()
				if tt.HasText("142ms") {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			// Settled native card must not leave frames pending in an infinite loop.
			tt.Frame()
			if tt.FramePending() {
				t.Fatalf("%s: settled native card kept FramePending=true", layout.name)
			}

			for _, want := range []string{
				"Latency Report", "Last 24h", "Wide", "Expand",
				"142ms", "Throughput", "Service", "gateway",
				"Deploy", "Update alerts", "Optimized", "Overview", "Summary overview text",
				"Investigate Spike", "Copy Query",
			} {
				if !tt.HasText(want) {
					t.Fatalf("%s: missing rendered text %q; texts=%v", layout.name, want, tt.Texts())
				}
			}

			// Switch tab from Overview -> Details.
			if err := tt.Click("Details"); err != nil {
				t.Fatalf("%s: failed clicking Details tab: %v", layout.name, err)
			}
			tt.Frame()
			if !tt.HasText("Tail spike detected") {
				t.Fatalf("%s: expected Details tab callout after click; texts=%v", layout.name, tt.Texts())
			}

			// Toggle checklist item & sort table column.
			if err := tt.Click("Update alerts"); err != nil {
				t.Fatalf("%s: failed clicking checklist item: %v", layout.name, err)
			}
			if err := tt.Click("Latency"); err != nil {
				t.Fatalf("%s: failed clicking sortable table column header: %v", layout.name, err)
			}
			tt.Frame()
			if !tt.HasText("Latency ↑") {
				t.Fatalf("%s: expected ascending sort indicator on Latency header; texts=%v", layout.name, tt.Texts())
			}

			// Copy action populates clipboard and switches button label to Copied.
			if err := tt.Click("Copy Query"); err != nil {
				t.Fatalf("%s: failed clicking Copy Query: %v", layout.name, err)
			}
			tt.Frame()
			if got := tt.Clipboard(); got != "SELECT * FROM traces" {
				t.Fatalf("%s: clipboard = %q, want SQL", layout.name, got)
			}
			if !tt.HasText("Copied") {
				t.Fatalf("%s: expected Copied feedback label; texts=%v", layout.name, tt.Texts())
			}

			// Expand wide modal, verify close button works and modal surface is opaque.
			if err := tt.Click("Expand"); err != nil {
				t.Fatalf("%s: failed clicking Expand button: %v", layout.name, err)
			}
			tt.Frame()
			if !tt.HasText("Close") {
				t.Fatalf("%s: expected expanded modal Close button; texts=%v", layout.name, tt.Texts())
			}
			// Verify backdrop corner is dimmed while modal panel interior stays bright/opaque in light theme.
			if img := tt.Image(); img != nil {
				corner := img.RGBAAt(2, 2)
				if corner.R > 200 {
					t.Fatalf("%s: expected dimmed backdrop at (2,2), got %+v", layout.name, corner)
				}
			}
			if err := tt.Click("Close"); err != nil {
				t.Fatalf("%s: failed clicking Close on expanded modal: %v", layout.name, err)
			}
			tt.Frame()
			if tt.HasText("Close") {
				t.Fatalf("%s: expanded modal did not close", layout.name)
			}

			// Re-open expanded modal and dismiss with Escape.
			if err := tt.Click("Expand"); err != nil {
				t.Fatalf("%s: failed re-opening expanded modal for Esc: %v", layout.name, err)
			}
			tt.Frame()
			if !tt.HasText("Close") {
				t.Fatalf("%s: expected modal before Esc", layout.name)
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if tt.HasText("Close") {
				t.Fatalf("%s: expanded modal did not close on Escape", layout.name)
			}

			// Re-open expanded modal and trigger follow-up prompt from inside it.
			if err := tt.Click("Expand"); err != nil {
				t.Fatalf("%s: failed re-opening expanded modal: %v", layout.name, err)
			}
			tt.Frame()
			if err := tt.Click("Investigate Spike"); err != nil {
				t.Fatalf("%s: failed clicking prompt action: %v", layout.name, err)
			}
			tt.Frame()
			if pv.Draft != "Check worker P95 latency" {
				t.Fatalf("%s: pv.Draft = %q, want prompt", layout.name, pv.Draft)
			}
		})
	}
}
