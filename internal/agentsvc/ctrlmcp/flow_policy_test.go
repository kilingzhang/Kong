//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// `kong flow <action>` lists the actions from the lines "action: what it
// does" of the tool's description, so each action has a line of its own.
func TestEveryFlowActionHasItsOwnLine(t *testing.T) {
	var schema struct {
		Properties struct {
			Action struct {
				Enum        []string `json:"enum"`
				Description string   `json:"description"`
			} `json:"action"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(schemaFlow, &schema); err != nil {
		t.Fatal(err)
	}
	says := map[string]string{}
	for line := range strings.Lines(schema.Properties.Action.Description) {
		if action, text, ok := strings.Cut(line, ": "); ok {
			says[action] = strings.TrimSpace(text)
		}
	}
	if len(schema.Properties.Action.Enum) == 0 || len(says) != len(schema.Properties.Action.Enum) {
		t.Fatalf("%d actions, %d lines", len(schema.Properties.Action.Enum), len(says))
	}
	for _, action := range schema.Properties.Action.Enum {
		if says[action] == "" {
			t.Errorf("%s has no line of its own", action)
		}
	}
}

// Reading asks nobody; everything else is a change.
func TestOnlyReadingAFlowIsARead(t *testing.T) {
	for action, want := range map[string]agentproto.CapabilityRisk{
		"find": agentproto.CapabilityRiskRead, "read": agentproto.CapabilityRiskRead,
		"start": agentproto.CapabilityRiskWrite, "end": agentproto.CapabilityRiskWrite, "": agentproto.CapabilityRiskWrite,
	} {
		raw, _ := json.Marshal(map[string]string{"action": action})
		if got := flowRisk(nil, raw); got != want {
			t.Errorf("%q is %s", action, got)
		}
	}
}
