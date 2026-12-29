//go:build !ios && !android

package claude

import (
	"encoding/json"
	"testing"

	"kong/internal/agentproto"
)

// CLAUDE_CODE_EFFORT_LEVEL in the user's settings wins over --effort, so a
// single question carries its own effort in the settings of its call. Without
// one the user's stays.
func TestTextGenEffortWinsOverTheUsersSettings(t *testing.T) {
	envOf := func(cfg agentproto.ClaudeConfig, effort string) map[string]string {
		t.Helper()
		var got struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal(buildClaudeTextGenSettingsJSON(cfg, "", agentproto.ProviderTextGenRequest{}, effort), &got); err != nil {
			t.Fatal(err)
		}
		return got.Env
	}
	cfg := agentproto.ClaudeConfig{LaunchArgs: `--settings '{"env":{"CLAUDE_CODE_EFFORT_LEVEL":"max","KEEP":"1"}}'`}
	if env := envOf(cfg, "low"); env["CLAUDE_CODE_EFFORT_LEVEL"] != "low" || env["KEEP"] != "1" {
		t.Fatalf("env = %v", env)
	}
	if env := envOf(agentproto.ClaudeConfig{}, ""); len(env) != 0 {
		t.Fatalf("a question without an effort sets %v", env)
	}
}
