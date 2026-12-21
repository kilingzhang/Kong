package genui

import (
	"errors"
	"testing"
)

func TestValidateUISpecAcceptsAllBlockTypes(t *testing.T) {
	raw := `{
		"title": "Q4 Summary",
		"subtitle": "All channels",
		"blocks": [
			{"type": "metrics", "items": [{"label": "Revenue", "value": "$1.2M", "delta": "+14%", "tone": "positive"}]},
			{"type": "chart", "kind": "bar", "labels": ["Oct", "Nov", "Dec"], "unit": "$k", "series": [{"name": "Sales", "tone": "accent", "values": [120, 140, 180]}]},
			{"type": "table", "sortable": true, "columns": [{"label": "Channel"}, {"label": "Amount", "align": "end"}], "rows": [["Direct", "$600k"], ["Partner", "$600k"]]},
			{"type": "list", "variant": "checklist", "items": [{"title": "Ship release", "subtitle": "Signed", "checked": true}]},
			{"type": "comparison", "compare": [{"title": "Plan A", "recommended": true, "rows": [{"label": "Latency", "value": "12ms"}]}, {"title": "Plan B", "rows": [{"label": "Latency", "value": "45ms"}]}]},
			{"type": "tabs", "tabs": [{"label": "Notes", "blocks": [{"type": "callout", "tone": "info", "title": "Heads up", "body": "Stable"}]}, {"label": "Summary", "blocks": [{"type": "text", "text": "Done"}]}]},
			{"type": "divider"},
			{"type": "actions", "items": [{"label": "Dig deeper", "style": "primary", "prompt": "Break down December"}, {"label": "Copy", "copy_text": "$1.2M"}]}
		]
	}`
	spec, err := ValidateUISpec(raw)
	if err != nil {
		t.Fatalf("ValidateUISpec: %v", err)
	}
	if spec.Title != "Q4 Summary" || len(spec.Blocks) != 8 {
		t.Fatalf("unexpected spec: title=%q blocks=%d", spec.Title, len(spec.Blocks))
	}
}

func TestValidateUISpecRejectsInvalidInputs(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want error
	}{
		{"empty", "   ", ErrFragmentUndefined},
		{"bad json", "{", ErrInvalidUISpec},
		{"no blocks", `{"title":"x","blocks":[]}`, ErrInvalidUISpec},
		{"unknown type", `{"blocks":[{"type":"script"}]}`, ErrInvalidUISpec},
		{"action without effect", `{"blocks":[{"type":"actions","items":[{"label":"Click"}]}]}`, ErrInvalidUISpec},
		{"deep nesting", `{"blocks":[{"type":"tabs","tabs":[{"label":"1","blocks":[{"type":"tabs","tabs":[{"label":"2","blocks":[{"type":"tabs","tabs":[{"label":"3","blocks":[{"type":"text","text":"deep"}]}]}]}]}]}]}]}`, ErrInvalidUISpec},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ValidateUISpec(tc.raw); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
