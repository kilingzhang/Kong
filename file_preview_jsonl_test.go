package main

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
	a := &app{}
	tx := locales.In("en")
	state := &jsonlUIState{}
	data := parseJSONLPreview(`{"role":"assistant","title":"Response","content":"Hello preview","timestamp":"2026-11-16T12:34:56Z"}
{"type":"function_call","name":"Read","arguments":"main.go"}
{"type":"error","error":"Failure"}`)
	tt := testpreview.NewTester(t, func(c *ui.Context) { a.renderJSONLPreviewView(c, kit.Colors(c.Theme().Dark), tx, "test", data, state) }, 800, 600)
	tt.Frame()
	for _, s := range []string{"Hello preview", "12:34:56", tx.FilePreviewJSONLRoleAssistant(), tx.FilePreviewJSONLEvents(3)} {
		if !tt.HasText(s) {
			t.Fatalf("missing %q: %v", s, tt.Texts())
		}
	}
	if err := tt.Click("Response"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !state.Expanded[1] || !tt.HasText(data.Events[0].Detail) {
		t.Fatalf("detail did not expand: %v", tt.Texts())
	}
	tt.Advance(600 * time.Millisecond)
	tt.Advance(600 * time.Millisecond)
	if err := tt.Click("Response"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if state.Expanded[1] {
		t.Fatal("detail did not collapse")
	}
	if err := tt.Click(tx.FilePreviewJSONLFilterTools()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if state.Filter != 2 || tt.HasText("Hello preview") || !tt.HasText("main.go") {
		t.Fatalf("tools filter: %v", tt.Texts())
	}
	if err := tt.Click(tx.FilePreviewJSONLFilterErrors()); err != nil {
		t.Fatal(err)
	}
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
