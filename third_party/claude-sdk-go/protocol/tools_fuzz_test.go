package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

// FuzzExtractToolContentTextKeepsEveryTextBlock: a tool_result whose content
// is a list of blocks shows every non-empty text block, in order, whatever
// non-text blocks sit between them. Rule behind 1c113237, where multi-block
// Claude tool results lost all but one block.
func FuzzExtractToolContentTextKeepsEveryTextBlock(f *testing.F) {
	f.Add("first", "second", "", true)
	f.Add("", "only", "third", false)
	f.Add("a\nb", "", "c", true)
	f.Fuzz(func(t *testing.T, a, b, c string, withImage bool) {
		var blocks []map[string]any
		var want []string
		for i, text := range []string{a, b, c} {
			if withImage && i == 1 {
				blocks = append(blocks, map[string]any{"type": "image", "source": map[string]string{"type": "base64", "data": "AA=="}})
			}
			blocks = append(blocks, map[string]any{"type": "text", "text": text})
			if text != "" {
				want = append(want, onTheWire(text))
			}
		}
		raw, err := json.Marshal(blocks)
		if err != nil {
			t.Skip()
		}
		if got := ExtractToolContentText(raw); got != strings.Join(want, "\n") {
			t.Fatalf("ExtractToolContentText(%s) = %q, want %q", raw, got, strings.Join(want, "\n"))
		}
	})
}

// FuzzParseToolUseResultIOKeepsFields: stdout, stderr and the exit code of a
// Bash tool_use_result come back exactly, the exit code under either spelling
// (camelCase winning when both are present).
func FuzzParseToolUseResultIOKeepsFields(f *testing.F) {
	f.Add("out", "err", int32(1), true, false)
	f.Add("", "", int32(0), false, false)
	f.Add("x", "", int32(-9), true, true)
	f.Fuzz(func(t *testing.T, stdout, stderr string, code int32, camel, both bool) {
		obj := map[string]any{"stdout": stdout, "stderr": stderr, "interrupted": false}
		if camel || both {
			obj["exitCode"] = code
		}
		if !camel || both {
			if both {
				obj["exit_code"] = code + 1
			} else {
				obj["exit_code"] = code
			}
		}
		raw, err := json.Marshal(obj)
		if err != nil {
			t.Skip()
		}
		gotOut, gotErr, exit := ParseToolUseResultIO(raw)
		if gotOut != onTheWire(stdout) || gotErr != onTheWire(stderr) {
			t.Fatalf("ParseToolUseResultIO(%s) = (%q, %q), want (%q, %q)", raw, gotOut, gotErr, stdout, stderr)
		}
		if exit == nil || *exit != code {
			t.Fatalf("exit code from %s = %v, want %d", raw, exit, code)
		}
	})
}

// onTheWire is s as it arrives after JSON encoding, which replaces each
// invalid UTF-8 byte with U+FFFD.
func onTheWire(s string) string {
	raw, _ := json.Marshal(s)
	var out string
	_ = json.Unmarshal(raw, &out)
	return out
}
