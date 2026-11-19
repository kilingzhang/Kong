package main

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/locales"
)

func TestJSONLClaudeTranscript(t *testing.T) {
	data := parseJSONLPreview(`{"type":"user","timestamp":"2026-11-16T12:34:56Z","message":{"role":"user","content":"Read the file"}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Opening it"},{"type":"tool_use","name":"Read","input":{"path":"main.go"}}],"usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":3}}}
{"type":"system","message":{"content":"Ready"}}`)
	if len(data.Events) != 3 {
		t.Fatalf("events: %+v", data)
	}
	if ev := data.Events[0]; ev.Kind != "user" || ev.Text != "Read the file" || ev.Time != "12:34:56" || ev.Index != 1 {
		t.Fatalf("user: %+v", ev)
	}
	if ev := data.Events[1]; ev.Kind != "tool" || ev.Title != "Read" || !strings.Contains(ev.Text, "Opening it") || !strings.Contains(ev.Text, "main.go") || ev.Tokens != 18 {
		t.Fatalf("tool: %+v", ev)
	}
	if data.Events[2].Kind != "system" {
		t.Fatalf("system: %+v", data.Events[2])
	}
}

func TestJSONLCodexTranscript(t *testing.T) {
	data := parseJSONLPreview(`{"type":"response_item","timestamp":1700000000000,"payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Done"}]}}
{"type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"pwd\"}"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":20,"output_tokens":8,"cached_input_tokens":4}}}}
{"type":"event_msg","payload":{"type":"user_message","message":"Continue"}}`)
	if len(data.Events) != 4 {
		t.Fatalf("events: %+v", data)
	}
	if ev := data.Events[0]; ev.Kind != "assistant" || ev.Text != "Done" || ev.Time != "22:13:20" {
		t.Fatalf("assistant: %+v", ev)
	}
	if ev := data.Events[1]; ev.Kind != "tool" || ev.Title != "exec_command" || !strings.Contains(ev.Text, "pwd") {
		t.Fatalf("tool: %+v", ev)
	}
	if data.Events[2].Tokens != 32 || data.Events[3].Kind != "user" || data.Events[3].Text != "Continue" {
		t.Fatalf("payloads: %+v", data.Events)
	}
}

func TestJSONLGenericRecordsAndLimits(t *testing.T) {
	data := parseJSONLPreview("\ninvalid\nnull\n" + `{"role":"assistant","time":"1700000000","content":"Hello","usage":{"prompt_tokens":7,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":1}}}` + "\n" + `{"type":"error","error":{"message":"Failed"}}`)
	if len(data.Events) != 2 || data.Events[0].Tokens != 10 || data.Events[0].Time != "22:13:20" || data.Events[1].Kind != "error" {
		t.Fatalf("records: %+v", data)
	}
	if !strings.Contains(data.Events[1].Text, "Failed") || !strings.Contains(data.Events[0].Detail, "\n  ") {
		t.Fatalf("content: %+v", data.Events)
	}
	if got := parseJSONLPreview(strings.Repeat("{}\n", 2000)); got.Truncated || len(got.Events) != 2000 {
		t.Fatalf("exact limit: %+v", got)
	}
	if got := parseJSONLPreview(strings.Repeat("invalid\n", 2000) + "{}\n"); !got.Truncated || len(got.Events) != 0 {
		t.Fatalf("non-empty limit: %+v", got)
	}
	if got := parseJSONLPreview(`{"content":"` + strings.Repeat("x", 70*1024) + `"}`); len(got.Events) != 1 {
		t.Fatal("large valid record skipped")
	}
}

func TestJSONLHeadlessRender(t *testing.T) {
	t.Setenv("CI", "true")
	a := &app{}
	tx := locales.In("en")
	state := &jsonlUIState{}
	data := parseJSONLPreview(`{"role":"assistant","title":"Response","content":"Hello preview","timestamp":"2026-11-16T12:34:56Z"}
{"type":"function_call","name":"Read","arguments":"main.go"}
{"type":"error","error":"Failure"}`)
	tt := testpreview.NewTester(t, func(c *ui.Context) { a.renderJSONLPreviewView(c, uiColors(c.Theme().Dark), tx, "test", data, state) }, 800, 600)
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
