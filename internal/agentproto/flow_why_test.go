package agentproto

import (
	"reflect"
	"strings"
	"testing"
)

// Every sentence Kong writes into a run is found again with its arguments,
// and no two are taken for each other.
func TestTheSentencesOfARunAreReadBack(t *testing.T) {
	for w := FlowWhyOther + 1; int(w) < len(flowWhys); w++ {
		if len(flowWhys[w]) == 0 {
			t.Fatalf("sentence %d has no words", w)
		}
		args := make([]string, len(flowWhys[w])-1)
		for i := range args {
			args[i] = "#12 Sign in: keep the token"
		}
		text := w.Text(args...)
		got, back := ParseFlowWhy(text)
		if got != w || len(back) != len(args) || len(args) > 0 && !reflect.DeepEqual(back, args) {
			t.Errorf("%q is read as sentence %d with %q, not as %d", text, got, back, w)
		}
	}
	for _, other := range []string{"", "Which of the two do you want?", " is merged.", "Kong could not go on: "} {
		if got, args := ParseFlowWhy(other); got != FlowWhyOther {
			t.Errorf("%q is read as sentence %d with %q", other, got, args)
		}
	}
}

// What a script may use is read back from the sentence whole, or not at all.
func TestTheGrantsOfAScriptAreReadBack(t *testing.T) {
	all := FlowGrants{Commands: []string{"go test ./...", "git push"}, Files: true, Addresses: []string{"api.example.com"}, Task: true, Sessions: []string{"dev-remote"}, Tell: true}
	for _, g := range []FlowGrants{{}, {Files: true}, {Tell: true, Task: true}, all} {
		if got, ok := ParseFlowGrants(g.Words()); !ok || !reflect.DeepEqual(got, g) {
			t.Errorf("%q is read as %+v, %v", g.Words(), got, ok)
		}
	}
	odd := FlowGrants{Commands: []string{"make a; make b"}, Task: true}
	if got, ok := ParseFlowGrants(odd.Words()); ok {
		t.Errorf("%q is read as %+v", odd.Words(), got)
	}
	if _, ok := ParseFlowGrants(strings.TrimSuffix(all.Words(), ".")); ok {
		t.Error("a sentence without its end was read")
	}
}
