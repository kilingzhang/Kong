package settings

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestConfiguredModel(t *testing.T) {
	for _, tt := range []struct {
		name, user, project, launch string
		env                         []string
		want                        string
	}{
		{name: "nothing"},
		{name: "user settings", user: `{"model":"user"}`, want: "user"},
		{name: "project over user", user: `{"model":"user"}`, project: `{"model":"project"}`, want: "project"},
		{name: "no model by name", user: `{"model":"user"}`, project: `{"model":"default"}`},
		{name: "variable over settings", user: `{"model":"user"}`, env: []string{"ANTHROPIC_MODEL=env"}, want: "env"},
		{name: "variable in the settings", user: `{"model":"user","env":{"ANTHROPIC_MODEL":"set"}}`, env: []string{"ANTHROPIC_MODEL=env"}, want: "set"},
		{name: "launch settings", user: `{"model":"user"}`, launch: `--settings '{"model":"launch"}'`, want: "launch"},
		{name: "launch flag", user: `{"model":"user"}`, env: []string{"ANTHROPIC_MODEL=env"}, launch: "--model flag", want: "flag"},
		{name: "broken settings", user: `{"model":`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			configDir, cwd := t.TempDir(), t.TempDir()
			for path, content := range map[string]string{
				filepath.Join(configDir, "settings.json"):      tt.user,
				filepath.Join(cwd, ".claude", "settings.json"): tt.project,
			} {
				if content == "" {
					continue
				}
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := ConfiguredModel(configDir, cwd, tt.env, ParseLaunchArgs(tt.launch, cwd)); got != tt.want {
				t.Fatalf("ConfiguredModel = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseLaunchArgsPassesTheModelOn(t *testing.T) {
	for _, raw := range []string{"--verbose --model my-model --debug", "--verbose --model=my-model --debug"} {
		got := ParseLaunchArgs(raw, "")
		if got.Model != "my-model" || !slices.Equal(got.passthroughArgs, strings.Fields(raw)) {
			t.Fatalf("ParseLaunchArgs(%q) = model %q, passed on %q", raw, got.Model, got.passthroughArgs)
		}
	}
}
