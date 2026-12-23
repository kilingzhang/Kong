package answerview

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"strings"
	"testing"

	"kong/internal/genui/answerui"
)

func TestPreviewIsQuietOnTheGallery(t *testing.T) {
	for _, width := range []int{393, 760} {
		for _, dark := range []bool{false, true} {
			res, err := Preview(answerui.PreviewRequest{Source: galleryBlock, Width: width, Dark: dark})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Warnings) > 0 {
				t.Errorf("width %d dark %v: warnings %q", width, dark, res.Warnings)
			}
			if !res.Available || res.ContentHeight < 400 || res.Width != width {
				t.Errorf("width %d: result %+v", width, res)
			}
			raw, err := base64.StdEncoding.DecodeString(res.ScreenshotB64)
			if err != nil {
				t.Fatal(err)
			}
			img, err := png.Decode(bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			if got := img.Bounds().Dx(); got != width+2*previewPad {
				t.Errorf("screenshot is %d wide, want %d", got, width+2*previewPad)
			}
		}
	}
}

func TestPreviewWarnsOnABrokenBlock(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"syntax", "<Card title=\"x\"><Text>hi</Text>\n<script>const = 3</script>", "does not compile"},
		{"script", "<script>\nconst rows = data.map(r => r)\n</script>\n<Text>{rows.length}</Text>", "script failed"},
		{"loop", "<script>\nwhile (true) {}\n</script>\n<Text>x</Text>", "took too long"},
		{"component", "<Card><Carousel /></Card>", "<Carousel> is not a Kong component"},
		{"attribute", "<Text color=\"red\">x</Text>", "no attribute \"color\""},
		{"empty data", "<Chart kind=\"bar\" />", "<Chart> has nothing to draw"},
		{"image", "<Image src=\"file:///etc/hosts\" />", "needs an https src"},
		{"cut value", "<Row><Metric label=\"Top match\" value=\"ThinkPad X1 Carbon Gen 13 Aura Edition, 32GB, 1TB\" /><Metric label=\"Price\" value=\"$1,449\" /><Metric label=\"Score\" value=\"9.0\" /></Row>", "is cut off at this width"},
	}
	for _, tc := range cases {
		res, err := Preview(answerui.PreviewRequest{Source: tc.src, Width: 393})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !strings.Contains(strings.Join(res.Warnings, "\n"), tc.want) {
			t.Errorf("%s: warnings %q, want one with %q", tc.name, res.Warnings, tc.want)
		}
	}
}

func TestPreviewCommandSpeaksJSON(t *testing.T) {
	in, _ := json.Marshal(answerui.PreviewRequest{Source: "```kong-ui\n<Card title=\"Hi\"><Text>Hello</Text></Card>\n```", Width: 393})
	var out bytes.Buffer
	if code := RunPreviewCommand(bytes.NewReader(in), &out); code != 0 {
		t.Fatalf("exit %d", code)
	}
	var res answerui.PreviewResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.Available || res.ScreenshotB64 == "" || len(res.Warnings) != 0 {
		t.Fatalf("result %+v", res)
	}
}
