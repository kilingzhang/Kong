//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"testing"
)

// The brackets that a model forgot are closed where the next one closes over
// them, and those inside a text are left alone.
func TestForgottenBracketsAreClosed(t *testing.T) {
	for in, want := range map[string]string{
		`{"ops": [], "say": "x"}`:                                     `{"ops": [], "say": "x"}`,
		`{"ops": [{"op": "set", "node": {"id": "a"}], "say": "x"}`:    `{"ops": [{"op": "set", "node": {"id": "a"}}], "say": "x"}`,
		`{"ops": [{"op": "set", "node": {"id": "a"}}}], "say": "x"}`:  `{"ops": [{"op": "set", "node": {"id": "a"}}], "say": "x"}`,
		`{"ops": [{"work": "say \"}]\" twice"], "say": "x"}`:          `{"ops": [{"work": "say \"}]\" twice"}], "say": "x"}`,
		`{"ops": [{"op": "off", "id": "a"}], "say": "x", "name": "y"`: `{"ops": [{"op": "off", "id": "a"}], "say": "x", "name": "y"}`,
	} {
		got := string(closed(in))
		if !json.Valid([]byte(got)) || got != want {
			t.Errorf("%s\n became %s\n     not %s", in, got, want)
		}
	}
}
