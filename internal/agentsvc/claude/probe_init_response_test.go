//go:build !ios && !android

package claude

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// Older CLIs such as Claude Code 2.1.80 send a plugin's unquoted YAML
// `argument-hint: [a|b]` as an array. The command must survive without its hint, and the rest
// of the initialize response must be kept (T3 Code #50299).
func TestParseClaudeInitProbeResponseKeepsArrayArgumentHint(t *testing.T) {
	raw := `{"claude_code_version":"2.1.80","account":{"email":"dev@example.com"},` +
		`"commands":[{"name":"review","description":"Review code","argumentHint":"[file]"},` +
		`{"name":"mem:backup-setup","description":"Backup","argumentHint":["setup|restore|status"]},` +
		`{"name":["not","a","name"],"description":"dropped"}],` +
		`"models":[{"value":"claude-sonnet-4-6","displayName":"Claude Sonnet 4.6"}]}`

	var out agentproto.ClaudeCapabilitiesProbe
	parseClaudeInitProbeResponse(json.RawMessage(raw), &out)
	if out.Version != "2.1.80" || out.Email != "dev@example.com" || len(out.Models) == 0 {
		t.Fatalf("one non-string field must not drop the initialize response, got %+v", out)
	}
	if want := []string{"compact", "mem:backup-setup", "review", "usage-limits"}; !slices.Equal(out.SlashCommands, want) {
		t.Fatalf("slash commands = %v, want %v", out.SlashCommands, want)
	}
	idx := slices.Index(out.SlashCommands, "mem:backup-setup")
	if detail := out.SlashCommandDetails[idx]; detail.Description != "Backup" || detail.ArgumentHint != "" {
		t.Fatalf("expected the command kept without its array hint, got %+v", detail)
	}
	if idx := slices.Index(out.SlashCommands, "review"); out.SlashCommandDetails[idx].ArgumentHint != "[file]" {
		t.Fatalf("expected a string hint to survive, got %+v", out.SlashCommandDetails[idx])
	}
}

func reportedModelIDs(out agentproto.ClaudeCapabilitiesProbe) []string {
	ids := make([]string, 0, len(out.Models))
	for _, m := range out.Models {
		ids = append(ids, m.ID)
	}
	return ids
}

type claudeInitModelRow struct {
	value    string
	resolved string
}

func claudeInitModelsJSON(rows ...claudeInitModelRow) json.RawMessage {
	var b strings.Builder
	b.WriteString(`{"claude_code_version":"2.1.340","models":[`)
	for i, row := range rows {
		if i > 0 {
			b.WriteString(",")
		}
		display := row.resolved
		if row.value == "default" {
			display = "Default"
		}
		fmt.Fprintf(&b, `{"value":%q,"resolvedModel":%q,"displayName":%q}`, row.value, row.resolved, display)
	}
	b.WriteString(`]}`)
	return json.RawMessage(b.String())
}

// Claude Code 2.1.337+ folds a gateway model's picker row into opus/sonnet/haiku when
// ANTHROPIC_DEFAULT_*_MODEL names it. The picker must keep that one model, listed once and
// without the family's built-in capabilities (T3 Code #51120).
func TestParseClaudeInitModelsKeepsRoutedFamilyModel(t *testing.T) {
	tests := []struct {
		name       string
		rows       []claudeInitModelRow
		wantIDs    []string
		wantRouted []bool
	}{
		{
			name: "gateway model behind opus, sonnet and haiku",
			rows: []claudeInitModelRow{
				{"default", "codex-2/gpt-6.1-sol[1m]"},
				{"opus", "codex-2/gpt-6.1-sol"},
				{"sonnet", "codex-2/gpt-6.1-sol"},
				{"haiku", "codex-2/gpt-6.1-sol"},
				{"codex-2/gpt-6-astra", "codex-2/gpt-6-astra"},
			},
			wantIDs:    []string{"codex-2/gpt-6.1-sol", "codex-2/gpt-6-astra"},
			wantRouted: []bool{true, false},
		},
		{
			name:       "gateway model behind fable",
			rows:       []claudeInitModelRow{{"default", "gw-x[1m]"}, {"fable", "gw-x"}},
			wantIDs:    []string{"gw-x"},
			wantRouted: []bool{true},
		},
		{
			name: "gateway model behind one alias only",
			rows: []claudeInitModelRow{
				{"default", "claude-opus-5-5"},
				{"opus", "claude-opus-5-5"},
				{"sonnet", "claude-sonnet-5-5"},
				{"haiku", "gw-haiku"},
			},
			wantIDs:    []string{"opus", "sonnet", "gw-haiku"},
			wantRouted: []bool{false, false, true},
		},
		{
			name: "catalog models keep their family rows",
			rows: []claudeInitModelRow{
				{"opus", "claude-opus-5-5"},
				{"sonnet", "claude-sonnet-5-5-20260101"},
				{"haiku", "US.Anthropic.CLAUDE-HAIKU-5-5-V1:0"},
				{"fable", "claude-fable-5-2"},
			},
			wantIDs:    []string{"opus", "sonnet", "haiku", "fable"},
			wantRouted: []bool{false, false, false, false},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out agentproto.ClaudeCapabilitiesProbe
			parseClaudeInitProbeResponse(claudeInitModelsJSON(tt.rows...), &out)
			if got := reportedModelIDs(out); !slices.Equal(got, tt.wantIDs) {
				t.Fatalf("models = %v, want %v", got, tt.wantIDs)
			}
			for i, routed := range tt.wantRouted {
				if !routed {
					continue
				}
				if m := out.Models[i]; m.DisplayName != tt.wantIDs[i] || len(m.Aliases) != 0 {
					t.Fatalf("routed row must be the gateway model without family aliases, got %+v", m)
				}
			}
			if slices.Contains(tt.wantRouted, true) && !out.Models[0].IsDefault {
				t.Fatalf("expected the CLI's default model to stay the default row, got %+v", out.Models)
			}
		})
	}
}
