package claude

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/kilingzhang/claude-sdk-go/protocol"
)

// initField is one init-frame field with two distinct non-empty encodings.
// State 0 omits the field, states 1 and 2 pick one of the encodings.
type initField struct {
	key    string
	values [2]string
	get    func(f *protocol.SystemInitFrame) any
}

func initFrameFields() []initField {
	return []initField{
		{key: "session_id", values: [2]string{`"native-a"`, `"native-b"`},
			get: func(f *protocol.SystemInitFrame) any { return f.SessionID }},
		{key: "model", values: [2]string{`"opus"`, `"sonnet"`},
			get: func(f *protocol.SystemInitFrame) any { return f.Model }},
		{key: "models", values: [2]string{`[{"value":"m1"}]`, `[{"value":"m2"},{"value":"m3"}]`},
			get: func(f *protocol.SystemInitFrame) any { return f.Models }},
		{key: "mcp_servers", values: [2]string{`[{"name":"a","status":"ok"}]`, `[{"name":"b","status":"ok"}]`},
			get: func(f *protocol.SystemInitFrame) any { return f.MCPServers }},
	}
}

// Capabilities merge key by key; these two encodings overlap on "x".
var initCapabilityValues = [2]map[string]bool{{"x": true}, {"x": false, "y": true}}

func encodeInitFrame(fields []initField, states []int, capState int) json.RawMessage {
	parts := make([]string, 0, len(fields)+1)
	for i, f := range fields {
		if states[i] > 0 {
			parts = append(parts, fmt.Sprintf("%q:%s", f.key, f.values[states[i]-1]))
		}
	}
	if capState > 0 {
		raw, _ := json.Marshal(initCapabilityValues[capState-1])
		parts = append(parts, `"capabilities":`+string(raw))
	}
	return json.RawMessage("{" + strings.Join(parts, ",") + "}")
}

// TestProof_InitFramesMergeFieldByField proves the rule behind 33a5a888 over
// a finite domain: every sequence of one or two init frames in which each of
// session_id, model, models, mcp_servers and capabilities is either omitted or
// takes one of two values (3^5 = 243 frames, 243 + 243^2 = 59,292 sequences).
// After the sequence:
//   - each field equals its value in the LAST frame that carried it, so a
//     sparse frame can never erase what an earlier, richer frame reported;
//   - capabilities are the key-wise union, later frames overriding;
//   - InitInfo is nil exactly when no frame carried any field.
func TestProof_InitFramesMergeFieldByField(t *testing.T) {
	fields := initFrameFields()
	const perFrame = 243 // 3^(len(fields)+1)
	decode := func(code int) ([]int, int) {
		states := make([]int, len(fields))
		for i := range states {
			states[i] = code % 3
			code /= 3
		}
		return states, code % 3
	}
	check := func(frames []int) {
		s := &Session{}
		lastStates := make([]int, len(fields))
		wantCaps := map[string]bool{}
		anyField := false
		for _, code := range frames {
			states, capState := decode(code)
			s.applyInitPayload(encodeInitFrame(fields, states, capState))
			for i := range fields {
				if states[i] > 0 {
					lastStates[i] = states[i]
					anyField = true
				}
			}
			if capState > 0 {
				maps.Copy(wantCaps, initCapabilityValues[capState-1])
				anyField = true
			}
		}
		got := s.InitInfo()
		if (got != nil) != anyField {
			t.Fatalf("frames %v: InitInfo present = %v, want %v", frames, got != nil, anyField)
		}
		if !anyField {
			return
		}
		var want protocol.SystemInitFrame
		if err := json.Unmarshal(encodeInitFrame(fields, lastStates, 0), &want); err != nil {
			t.Fatal(err)
		}
		for _, f := range fields {
			if g, w := mustJSON(f.get(got)), mustJSON(f.get(&want)); g != w {
				t.Fatalf("frames %v: %s = %s, want %s", frames, f.key, g, w)
			}
		}
		if !maps.Equal(got.Capabilities, wantCaps) {
			t.Fatalf("frames %v: capabilities = %v, want %v", frames, got.Capabilities, wantCaps)
		}
	}
	for a := range perFrame {
		check([]int{a})
		for b := range perFrame {
			check([]int{a, b})
		}
	}
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
