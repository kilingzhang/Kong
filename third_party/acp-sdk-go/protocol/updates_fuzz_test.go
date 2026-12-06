package protocol

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// FuzzParseToolRawOutputNeverDropsOutput: for any rawOutput an agent sends,
// parsing never panics and never loses the tool's output. The result is empty
// only when the input itself carries nothing (missing, null, or the empty JSON
// string). Rule behind 1c113237, where ACP tool results showed up blank.
func FuzzParseToolRawOutputNeverDropsOutput(f *testing.F) {
	for _, seed := range []string{
		``, `null`, `""`, `"ok"`, `[]`, `{}`, `[{"type":"text","text":"hi"}]`,
		`{"output":"done","exitCode":0}`, `{"stdout":"a","stderr":"b","exit_code":2}`,
		`{"content":[{"type":"content","content":{"type":"text","text":"x"}}]}`,
		`{"exitCode":"not a number"}`, `{"output":""}`, `[{"type":"image"}]`, `12`, `{`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		output, _, _ := ParseToolRawOutput(raw)
		trimmed := bytes.TrimSpace(raw)
		empty := len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
		if !empty {
			var s string
			empty = json.Unmarshal(trimmed, &s) == nil && s == ""
		}
		if output == "" && !empty {
			t.Fatalf("ParseToolRawOutput(%q) dropped the output", raw)
		}
	})
}

// FuzzParseToolRawOutputKeepsFields: a structured rawOutput round-trips. The
// exit code survives under either spelling (camelCase winning when both are
// present), stderr comes back as sent, and stdout is part of the shown output
// whenever no explicit output or text field replaces it.
func FuzzParseToolRawOutputKeepsFields(f *testing.F) {
	f.Add("hello", "", int32(0), true, false, false)
	f.Add("", "boom", int32(2), false, false, false)
	f.Add("a", "b", int32(-1), true, true, true)
	f.Add("x", "", int32(127), false, true, false)
	f.Fuzz(func(t *testing.T, stdout, stderr string, code int32, camel, both, withOutput bool) {
		obj := map[string]any{"stdout": stdout, "stderr": stderr}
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
		if withOutput {
			obj["output"] = "explicit"
		}
		raw, err := json.Marshal(obj)
		if err != nil {
			t.Skip()
		}
		output, gotStderr, exit := ParseToolRawOutput(raw)
		if exit == nil || *exit != code {
			t.Fatalf("exit code from %s = %v, want %d", raw, exit, code)
		}
		if gotStderr != stderr && strings.ToValidUTF8(stderr, "�") == stderr {
			t.Fatalf("stderr from %s = %q, want %q", raw, gotStderr, stderr)
		}
		if withOutput {
			if output != "explicit" {
				t.Fatalf("explicit output field lost: %q", output)
			}
		} else if stdout != "" && strings.ToValidUTF8(stdout, "�") == stdout && !strings.Contains(output, stdout) {
			t.Fatalf("stdout %q missing from shown output %q", stdout, output)
		}
	})
}
