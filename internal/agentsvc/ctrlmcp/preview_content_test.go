package ctrlmcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPreviewResultsGiveTheScreenshotAndEveryOtherField(t *testing.T) {
	for _, tool := range []string{ToolPreviewHTML, ToolPreviewUI} {
		res := json.RawMessage(`{"available":true,"width":393,"warnings":["The Metric value \"x\" is cut off"],"layoutWarnings":["text under 11px"],"screenshotBase64":"iVBORw0KGgo="}`)
		blocks := buildMCPCallContent(tool, res)
		if len(blocks) != 2 || blocks[0].Type != "image" || blocks[0].Data != "iVBORw0KGgo=" {
			t.Fatalf("%s: blocks %+v, want the screenshot first", tool, blocks)
		}
		text := blocks[1].Text
		for _, want := range []string{"cut off", "text under 11px", `"width":393`} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: text %s lacks %q", tool, text, want)
			}
		}
		if strings.Contains(text, "iVBOR") {
			t.Errorf("%s: the screenshot is repeated as text", tool)
		}
	}
	blocks := buildMCPCallContent(ToolPreviewUI, json.RawMessage(`{"available":false,"warnings":[]}`))
	if len(blocks) != 1 || blocks[0].Type != "text" {
		t.Fatalf("without a screenshot: %+v", blocks)
	}
}
