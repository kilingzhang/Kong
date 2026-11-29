package explorer

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestJSONLHeadlessRender(t *testing.T) {
	t.Setenv("CI", "true")
	ex, _ := newTestController()
	tx := locales.In("en")
	state := &jsonlUIState{}
	data := parseJSONLPreview(`{"role":"assistant","title":"Response","content":"Hello preview","timestamp":"2026-11-16T12:34:56Z"}
{"type":"function_call","name":"Read","arguments":"main.go"}
{"type":"error","error":"Failure"}`)
	tt := testpreview.NewTester(t, func(c *ui.Context) { ex.renderJSONLPreviewView(c, kit.Colors(c.Theme().Dark), tx, "test", data, state) }, 800, 600)
	tt.Frame()
	for _, s := range []string{"Hello preview", "12:34:56", tx.FilePreviewJSONLRoleAssistant(), tx.FilePreviewJSONLEvents(3)} {
		if !tt.HasText(s) {
			t.Fatalf("missing %q: %v", s, tt.Texts())
		}
	}
	testClick(t, tt, "Response")
	tt.Frame()
	if !state.Expanded[1] || !tt.HasText(data.Events[0].Detail) {
		t.Fatalf("detail did not expand: %v", tt.Texts())
	}
	tt.Advance(600 * time.Millisecond)
	tt.Advance(600 * time.Millisecond)
	testClick(t, tt, "Response")
	tt.Frame()
	if state.Expanded[1] {
		t.Fatal("detail did not collapse")
	}
	testClick(t, tt, tx.FilePreviewJSONLFilterTools())
	tt.Frame()
	if state.Filter != 2 || tt.HasText("Hello preview") || !tt.HasText("main.go") {
		t.Fatalf("tools filter: %v", tt.Texts())
	}
	testClick(t, tt, tx.FilePreviewJSONLFilterErrors())
	tt.Frame()
	if state.Filter != 3 || !tt.HasText("Failure") {
		t.Fatalf("errors filter: %v", tt.Texts())
	}
	data = &jsonlPreviewData{}
	tt.Frame()
	if !tt.HasText(tx.FilePreviewJSONLEmpty()) {
		t.Fatalf("empty: %v", tt.Texts())
	}
}

func TestJSONLParserToolResultError(t *testing.T) {
	line := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./internal/auth"}},{"type":"tool_result","content":"FAIL: TestRestore","is_error":true}]},"timestamp":"2026-01-01T10:00:04Z"}`
	d := parseJSONLPreview(line)
	if d == nil || len(d.Events) != 1 {
		t.Fatalf("events = %+v", d)
	}
	if d.Events[0].Kind != "error" {
		t.Fatalf("kind = %q event = %+v", d.Events[0].Kind, d.Events[0])
	}
}
