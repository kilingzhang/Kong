package genui

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateUISpecAcceptsAllBlockTypes(t *testing.T) {
	raw := `{
		"title": "Q4 Summary",
		"subtitle": "All channels",
		"mode": "wide",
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
	if spec.Mode != FragmentModeWide || len(spec.Blocks) != 8 {
		t.Fatalf("unexpected spec: mode=%q blocks=%d", spec.Mode, len(spec.Blocks))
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

func TestSaveUISpecPersistsAndDeduplicates(t *testing.T) {
	dir := t.TempDir()
	raw := `{"title":"Metrics","blocks":[{"type":"metrics","items":[{"label":"Users","value":"42"}]}]}`
	first, err := SaveUISpec(dir, "sess-1", raw, "", "wide")
	if err != nil {
		t.Fatalf("SaveUISpec: %v", err)
	}
	if first.Kind != FragmentKindUI || first.Mode != FragmentModeWide || !strings.HasSuffix(first.Path, ".json") {
		t.Fatalf("unexpected saved descriptor: %+v", first)
	}
	second, err := SaveUISpec(dir, "sess-1", raw, "", "wide")
	if err != nil {
		t.Fatalf("SaveUISpec 2: %v", err)
	}
	if first.Path != second.Path {
		t.Fatalf("expected deduplicated path %q, got %q", first.Path, second.Path)
	}
}
