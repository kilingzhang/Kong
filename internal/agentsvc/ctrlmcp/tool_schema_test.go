//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"
	"fmt"
	"testing"
)

// Gemini refuses a whole turn when one tool offers an empty choice or one that
// is not a text.
func TestToolsOfferNoEmptyChoice(t *testing.T) {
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
	for _, decl := range BuiltInToolDecls() {
		if len(decl.InputSchema) == 0 {
			continue
		}
		var schema any
		if err := json.Unmarshal(decl.InputSchema, &schema); err != nil {
			t.Errorf("%s: %v", decl.Name, err)
		}
		walk(decl.Name, schema)
	}
}
