package chat

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/genui"
	markdownui "kong/internal/ui/chat/markdown"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/locales"
)

// nativeCardTestHost is a host whose cards render Markdown, as a phone or
// a desktop window.
type nativeCardTestHost struct {
	*userBubbleTestHost
	desktop bool
	winW    float32
	winH    float32
	mu      sync.Mutex
	main    []func()
}

func newNativeCardTestHost(fake *fakeChatHost, desktop bool, w, h float32) *nativeCardTestHost {
	return &nativeCardTestHost{
		userBubbleTestHost: &userBubbleTestHost{
			backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake},
			trans:                     &translationui.Controller{},
			md:                        markdownui.New(&userBubbleMDHost{}),
			layout:                    kit.NewWorkspaceLayout(),
		},
		desktop: desktop, winW: w, winH: h,
	}
}

func (h *nativeCardTestHost) IsDesktopPlatform() bool                  { return h.desktop }
func (h *nativeCardTestHost) BlockWorkspaceServerIDByID(string) string { return gateway.LocalServerID }
func (h *nativeCardTestHost) Viewport() kit.ViewportProfile {
	return kit.ViewportProfile{
		WindowW: h.winW, WindowH: h.winH,
		UsableW: h.winW, UsableH: h.winH,
	}
}
func (h *nativeCardTestHost) Tx() locales.Messages { return locales.In("en") }
func (h *nativeCardTestHost) PostHubUIUpdate(fn func()) {
	if fn != nil {
		fn()
	}
}

// AgentRunOnMain keeps fn until drain: the app runs it between two frames.
func (h *nativeCardTestHost) AgentRunOnMain(fn func()) {
	h.mu.Lock()
	h.main = append(h.main, fn)
	h.mu.Unlock()
}

func (h *nativeCardTestHost) drain() {
	h.mu.Lock()
	fns := h.main
	h.main = nil
	h.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
	tells()
}

func sampleNativeUISpec() string {
	return `{
		"title": "Latency Report",
		"subtitle": "Last 24h",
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
	}{
		{
			name: "render_ui tool",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "mcp__kong-ctrlmcp__render_ui",
				Completed: true, Status: "completed",
				Text: `{"path":"/tmp/cards/metrics.json","title":"Metrics"}`,
			},
			wantOK: true, wantPath: "/tmp/cards/metrics.json", wantKind: genui.FragmentKindUI,
		},
		{
			name: "t3 html_render flat output with a retired mode",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "t3code", ToolName: "html_render",
				Completed: true, Status: "completed",
				Output: `{"path":"/tmp/cards/t3.html","title":"T3 Card","mode":"wide"}`,
			},
			wantOK: true, wantPath: "/tmp/cards/t3.html", wantKind: genui.FragmentKindHTML,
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
			if ref.Path != tc.wantPath || ref.Kind != tc.wantKind {
				t.Fatalf("ref = %+v, want path=%q kind=%q", ref, tc.wantPath, tc.wantKind)
			}
		})
	}
}

// nativeCardHarness renders one native card and the full screen viewer,
// as a chat pane does.
type nativeCardHarness struct {
	ctrl *Controller
	blk  *kit.UIBlock
	pv   *PaneView
	tt   *ui.Tester
}

func newNativeCardHarness(t *testing.T, name, specPath string, desktop bool, w, h float32) *nativeCardHarness {
	t.Helper()
	fake := newFakeChatHost()
	host := newNativeCardTestHost(fake, desktop, w, h)
	ctrl, _ := newTestChatController(fake)
	ctrl.Host = host
	blk := &kit.UIBlock{ID: "blk-native-" + name, SessionID: "sess-native"}
	pv := ctrl.State.EnsurePaneView(blk.ID)
	card := &AgentRenderItem{
		ID: "card-test", Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "render_ui", Completed: true, Status: "completed",
		Text: fmt.Sprintf(`{"path":%q,"title":"Latency Report"}`, specPath),
	}
	tt := ui.NewTester(func() {
		kit.InLook(func() { kit.SetWorkspacePresentation(!desktop, false, false) }, func() {
			cp := testPane(ctrl, blk, w)
			ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(8)).Children(func() {
					if card, ok := cp.toolCard(card); ok {
						card.render()
					}
				})
			})
			cp.cardViewer()
		})
	}, w, h)
	t.Cleanup(tt.Close)
	return &nativeCardHarness{ctrl: ctrl, blk: blk, pv: pv, tt: tt}
}

// settle runs frames until the card shows want, or fails.
func (h *nativeCardHarness) settle(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.ctrl.Host.(*nativeCardTestHost).drain()
		h.tt.Frame()
		if h.tt.HasText(want) {
			h.tt.Frame()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("card never showed %q; texts=%v", want, h.tt.Texts())
}

// count is how many elements of the last frame show text.
func (h *nativeCardHarness) count(text string) int {
	n := 0
	for _, one := range h.tt.Texts() {
		if one == text {
			n++
		}
	}
	return n
}

func writeNativeSpec(t *testing.T, spec string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "card.json")
	if err := os.WriteFile(path, []byte(spec), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func TestNativeCardRendersAllBlocksAndInteractionsDesktopAndMobile(t *testing.T) {
	specPath := writeNativeSpec(t, sampleNativeUISpec())
	for _, layout := range []struct {
		name    string
		desktop bool
		w, h    float32
	}{
		{"desktop", true, 1000, 1800},
		{"mobile", false, 390, 1800},
	} {
		t.Run(layout.name, func(t *testing.T) {
			h := newNativeCardHarness(t, layout.name, specPath, layout.desktop, layout.w, layout.h)
			tt := h.tt
			h.settle(t, "142ms")
			if tt.FrameRequested() {
				t.Fatal("a settled native card kept asking for frames")
			}
			for _, want := range []string{
				"Latency Report", "Last 24h", "Full screen",
				"142ms", "Throughput", "Service", "gateway",
				"Deploy", "Update alerts", "Optimized", "Overview", "Summary overview text",
				"Investigate Spike", "Copy Query",
			} {
				if !tt.HasText(want) {
					t.Fatalf("missing rendered text %q; texts=%v", want, tt.Texts())
				}
			}
			if tt.HasText("Wide") || tt.HasText("Expand") {
				t.Fatalf("the retired Wide badge and Expand button must be gone; texts=%v", tt.Texts())
			}

			if err := tt.Click("Details"); err != nil {
				t.Fatalf("failed clicking Details tab: %v", err)
			}
			tt.Frame()
			if !tt.HasText("Tail spike detected") {
				t.Fatalf("expected Details tab callout after click; texts=%v", tt.Texts())
			}
			if err := tt.Click("Update alerts"); err != nil {
				t.Fatalf("failed clicking checklist item: %v", err)
			}
			if err := tt.Click("Latency"); err != nil {
				t.Fatalf("failed clicking sortable table column header: %v", err)
			}
			tt.Frame()
			if !tt.HasText("Latency ↑") {
				t.Fatalf("expected ascending sort indicator on Latency header; texts=%v", tt.Texts())
			}
			if err := tt.Click("Copy Query"); err != nil {
				t.Fatalf("failed clicking Copy Query: %v", err)
			}
			tt.Frame()
			if got := tt.Clipboard(); got != "SELECT * FROM traces" {
				t.Fatalf("clipboard = %q, want SQL", got)
			}
			if !tt.HasText("Copied") {
				t.Fatalf("expected Copied feedback label; texts=%v", tt.Texts())
			}

			// Full screen covers the whole window with an opaque page and
			// shows the card as the user left it: the Details tab and the
			// sorted column.
			if err := tt.Click("Full screen"); err != nil {
				t.Fatalf("failed clicking Full screen: %v", err)
			}
			tt.Frame()
			if h.ctrl.cardFullscreenForBlock(h.blk.ID) == nil {
				t.Fatal("the viewer did not open")
			}
			if n := h.count("Tail spike detected"); n < 2 {
				t.Fatalf("the viewer should show the tab chosen in the card; got %d copies", n)
			}
			if n := h.count("Latency ↑"); n < 2 {
				t.Fatalf("the viewer should keep the card's sort; got %d copies", n)
			}
			if img := tt.Image(); img != nil {
				want := kit.PhonePageCanvas(false, kit.Colors(false))
				for _, pt := range [][2]int{{2, int(layout.h) - 3}, {int(layout.w) - 3, int(layout.h) - 3}} {
					got := img.RGBAAt(pt[0], pt[1])
					if absDiff(got.R, want.R) > 3 || absDiff(got.G, want.G) > 3 || absDiff(got.B, want.B) > 3 {
						t.Fatalf("pixel %v = %+v, want the viewer's opaque page %+v", pt, got, want)
					}
				}
			}
			if err := tt.Click("Close"); err != nil {
				t.Fatalf("failed clicking Close: %v", err)
			}
			tt.Frame()
			if h.ctrl.cardFullscreenForBlock(h.blk.ID) != nil {
				t.Fatal("Close did not close the viewer")
			}

			if err := tt.Click("Full screen"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if h.ctrl.cardFullscreenForBlock(h.blk.ID) != nil {
				t.Fatal("Escape did not close the viewer")
			}

			// A follow-up from inside the viewer fills the composer and
			// returns to the conversation.
			if err := tt.Click("Full screen"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			// The actions end the card, below the fold of a phone.
			tt.Scroll(ui.Point{X: layout.w / 2, Y: layout.h / 2}, 0, 4000)
			tt.Frame()
			if err := tt.Click("Investigate Spike"); err != nil {
				t.Fatalf("failed clicking prompt action: %v", err)
			}
			tt.Frame()
			if h.pv.Draft != "Check worker P95 latency" {
				t.Fatalf("pv.Draft = %q, want prompt", h.pv.Draft)
			}
			if h.ctrl.cardFullscreenForBlock(h.blk.ID) != nil {
				t.Fatal("a follow-up should close the viewer")
			}
		})
	}
}

func TestNativeCardLongTableShowsAllInFullScreen(t *testing.T) {
	rows := make([]string, 0, 14)
	for i := 1; i <= 14; i++ {
		rows = append(rows, fmt.Sprintf(`["host-%02d", "%d ms"]`, i, i*7))
	}
	spec := `{"title": "Hosts", "blocks": [{"type": "table",
		"columns": [{"label": "Host"}, {"label": "Latency"}],
		"rows": [` + strings.Join(rows, ",") + `]}]}`
	h := newNativeCardHarness(t, "long", writeNativeSpec(t, spec), false, 390, 1400)
	h.settle(t, "host-01")
	if !h.tt.HasText("host-08") || h.tt.HasText("host-09") {
		t.Fatalf("the card should show the first 8 rows; texts=%v", h.tt.Texts())
	}
	inline := h.count("Show all 14 rows")
	if err := h.tt.Click("Show all 14 rows"); err != nil {
		t.Fatalf("missing Show all: %v; texts=%v", err, h.tt.Texts())
	}
	h.tt.Frame()
	if !h.tt.HasText("host-14") {
		t.Fatalf("full screen should show every row; texts=%v", h.tt.Texts())
	}
	if h.count("Show all 14 rows") != inline {
		t.Fatal("the viewer itself must not offer Show all")
	}
}
