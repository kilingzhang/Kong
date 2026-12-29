package workflows

import (
	"encoding/json"
	"strings"

	"kong/internal/agentproto"
)

// What a script did, in words. Its calls are kept as they were made, with what
// they were given as JSON; a call that has no words here shows as it is.

// stepWords says a call of a script in a line.
func (d *pen) stepWords(s agentproto.FlowStep) string {
	tx := d.tx
	var args []json.RawMessage
	_ = json.Unmarshal([]byte(s.Args), &args)
	// given is what a call was given at a place: the text itself, or that of a
	// field where it was given several.
	given := func(i int, field string) string {
		if i >= len(args) {
			return ""
		}
		var text string
		if json.Unmarshal(args[i], &text) == nil {
			return firstLine(text)
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(args[i], &fields) == nil {
			_ = json.Unmarshal(fields[field], &text)
		}
		return firstLine(text)
	}
	var what string
	var say func(string) string
	switch s.Call {
	case "run":
		what, say = given(0, ""), tx.FlowStepRun
	case "files.read":
		what, say = given(0, ""), tx.FlowStepRead
	case "files.write":
		what, say = given(0, ""), tx.FlowStepWrite
	case "files.list":
		what, say = given(0, ""), tx.FlowStepList
	case "files.exists":
		what, say = given(0, ""), tx.FlowStepExists
	case "fetch":
		what, say = given(0, ""), tx.FlowStepFetch
	case "task":
		if what, say = given(0, "comment"), tx.FlowStepComment; what == "" {
			return tx.FlowStepTask()
		}
	case "agent":
		what, say = given(0, "work"), tx.FlowStepAgent
	case "ask":
		what, say = given(0, ""), tx.FlowStepAsk
	case "tell":
		what, say = given(0, ""), tx.FlowStepTell
	case "devices":
		return tx.FlowStepDevices()
	case "wait":
		var ms float64
		if len(args) > 0 && json.Unmarshal(args[0], &ms) == nil && ms > 0 {
			what, say = d.took(int64(max(ms, 1000))), tx.FlowStepWait
		}
	}
	if what == "" {
		return s.Call + "(" + strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(s.Args), "["), "]") + ")"
	}
	return say(what)
}
