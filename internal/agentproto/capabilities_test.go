package agentproto

import "testing"

func TestParseAndNormalizeEngine(t *testing.T) {
	valid := []struct {
		raw  string
		want string
	}{
		{"codex", EngineCodex},
		{" CODEX:DEFAULT ", EngineCodex},
		{"antigravity", EngineAntigravity},
		{"AGY", EngineAntigravity},
		{"acp:antigravity", EngineAntigravity},
		{"acp:agy", EngineAntigravity},
		{"claude", EngineClaude},
		{"claude:default", EngineClaude},
		{"opencode", EngineOpenCode},
		{"acp:opencode", EngineOpenCode},
		{"grok", EngineGrok},
		{"acp:grok", EngineGrok},
		{"pi", EnginePi},
		{"acp:pi", EnginePi},
		{"pi:default", EnginePi},
		{"kimi", EngineKimi},
		{"acp:kimi", EngineKimi},
		{"cursor", EngineCursor},
		{"cursor-agent", EngineCursor},
		{"acp:cursor", EngineCursor},
		{"fake", EngineFake},
		{"fake:default", EngineFake},
	}
	for _, tc := range valid {
		got, ok := ParseEngine(tc.raw)
		if !ok || got != tc.want {
			t.Errorf("ParseEngine(%q) = (%q, %v), want (%q, true)", tc.raw, got, ok, tc.want)
		}
		if norm := NormalizeEngine(tc.raw); norm != tc.want {
			t.Errorf("NormalizeEngine(%q) = %q, want %q", tc.raw, norm, tc.want)
		}
	}

	for _, invalid := range []string{"", "   ", "unknown-driver", "claude-invalid", "codex-v2"} {
		if got, ok := ParseEngine(invalid); ok || got != "" {
			t.Errorf("ParseEngine(%q) = (%q, %v), want (\"\", false)", invalid, got, ok)
		}
		if norm := NormalizeEngine(invalid); norm != EngineCodex {
			t.Errorf("NormalizeEngine(%q) = %q, want %q", invalid, norm, EngineCodex)
		}
	}
}
