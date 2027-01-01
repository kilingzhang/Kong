package explorer

import (
	"testing"
	"time"

	"kong/locales"
)

func TestJSONLHeadlessRender(t *testing.T) {
	_, h := newTestController()
	tx := locales.In("en")
	fp := h.reads("/p/log.jsonl", `{"role":"assistant","title":"Response","content":"Hello preview","timestamp":"2026-11-16T12:34:56Z"}
{"type":"function_call","name":"Read","arguments":"main.go"}
{"type":"error","error":"Failure"}`)
	data, state := fp.richView.jsonlData, &fp.richView.jsonlUI
	tt := h.tab(t, "fp-1", 800, 600)
	tt.wants("Hello preview", "12:34:56", tx.FilePreviewJSONLRoleAssistant(), tx.FilePreviewJSONLEvents(3))
	tt.click("Response")
	if !state.Expanded[1] || !tt.HasText(data.Events[0].Detail) {
		t.Fatalf("detail did not expand: %v", tt.Texts())
	}
	tt.Advance(600 * time.Millisecond)
	tt.Advance(600 * time.Millisecond)
	tt.click("Response")
	if state.Expanded[1] {
		t.Fatal("detail did not collapse")
	}
	tt.click(tx.FilePreviewJSONLFilterTools())
	if state.Filter != 2 || tt.HasText("Hello preview") || !tt.HasText("main.go") {
		t.Fatalf("tools filter: %v", tt.Texts())
	}
	tt.click(tx.FilePreviewJSONLFilterErrors())
	if state.Filter != 3 || !tt.HasText("Failure") {
		t.Fatalf("errors filter: %v", tt.Texts())
	}
	tt.set(func() { fp.richView.jsonlData = &jsonlPreviewData{} })
	tt.wants(tx.FilePreviewJSONLEmpty())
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
