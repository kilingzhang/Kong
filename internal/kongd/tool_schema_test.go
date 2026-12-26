//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"fmt"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
)

// Gemini refuses a whole turn when one tool offers an empty choice or one that
// is not a text. This looks at the tools of a running server, wherever they are
// declared: the ones registered here are not among ctrlmcp's own.
func TestRegisteredToolsOfferNoEmptyChoice(t *testing.T) {
	var walk func(at string, v any)
	walk = func(at string, v any) {
		switch v := v.(type) {
		case map[string]any:
			if choices, ok := v["enum"].([]any); ok {
				for _, choice := range choices {
					if s, ok := choice.(string); !ok || s == "" {
						t.Errorf("%s offers %#v", at, choice)
					}
				}
			}
			for k, sub := range v {
				walk(at+"."+k, sub)
			}
		case []any:
			for i, sub := range v {
				walk(fmt.Sprintf("%s[%d]", at, i), sub)
			}
		}
	}
	srv, _, _ := newTestSchedulingServer(t, newScriptedMockDriver(agentproto.DriverCodex, nil), nil, nil)
	seen := map[string]bool{}
	for _, tool := range srv.sched.Gateway.ListCapabilities(agentproto.CapabilityListRequest{}).Capabilities {
		seen[tool.Name] = true
		var schema any
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Errorf("%s: %v", tool.Name, err)
		}
		walk(tool.Name, schema)
	}
	// One of each place that declares tools.
	for _, name := range []string{ctrlmcp.ToolSessionUpdate, ctrlmcp.ToolScheduleSave, ctrlmcp.ToolBotLife, ctrlmcp.ToolKongAPI} {
		if !seen[name] {
			t.Errorf("%s was not looked at", name)
		}
	}
}
