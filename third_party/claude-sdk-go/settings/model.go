package settings

import (
	"os"
	"strings"
)

// ConfiguredModel is the model Claude Code picks by itself when it starts in cwd without one: that
// of the launch args, then ANTHROPIC_MODEL, then the `model` setting. It is empty when nothing names
// a model, which leaves the choice to Claude Code. env is the environment Claude Code starts with.
func ConfiguredModel(configDir, cwd string, env []string, launch ParsedLaunchArgs) string {
	if launch.Model != "" {
		return namedModel(launch.Model)
	}
	fromEnv, fromSettings := "", ""
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok && strings.EqualFold(k, "ANTHROPIC_MODEL") {
			fromEnv = strings.TrimSpace(v)
		}
	}
	read := func(doc map[string]any) {
		if v, ok := doc["model"].(string); ok && strings.TrimSpace(v) != "" {
			fromSettings = strings.TrimSpace(v)
		}
		vars, _ := doc["env"].(map[string]any)
		if v, ok := StringifySettingsScalar(vars["ANTHROPIC_MODEL"]); ok && strings.TrimSpace(v) != "" {
			fromEnv = strings.TrimSpace(v)
		}
	}
	for _, path := range SettingsFiles(configDir, cwd) {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var doc map[string]any
		if UnmarshalLenientJSON(raw, &doc) == nil {
			read(doc)
		}
	}
	read(launch.SettingsMap)
	if fromEnv != "" {
		return namedModel(fromEnv)
	}
	return namedModel(fromSettings)
}

// namedModel drops "default", which names no model.
func namedModel(model string) string {
	if strings.EqualFold(model, "default") {
		return ""
	}
	return model
}
