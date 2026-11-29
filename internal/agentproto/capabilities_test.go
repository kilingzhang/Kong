package agentproto

import "testing"

func TestNormalizeEngine(t *testing.T) {
	cases := map[string]string{
		"":                EngineCodex,
		"codex":           EngineCodex,
		"agy":             EngineAntigravity,
		"acp:antigravity": EngineAntigravity,
		"claude:default":  EngineClaude,
		"acp:pi":          EnginePi,
		"cursor-agent":    EngineCursor,
		"fake":            EngineFake,
		"fake:default":    EngineFake,
	}
	for raw, want := range cases {
		if got := NormalizeEngine(raw); got != want {
			t.Errorf("NormalizeEngine(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestDefaultCapabilitiesForEngine(t *testing.T) {
	codex := DefaultCapabilitiesForEngine(EngineCodex)
	if !codex.SupportsNativeReview || !codex.SupportsFastMode || !codex.PreserveBackgroundOnIdle {
		t.Fatalf("unexpected codex capabilities: %+v", codex)
	}
	claude := DefaultCapabilitiesForEngine(EngineClaude)
	if !claude.SupportsPromptUltrathink || !claude.SupportsStopTask || claude.PreserveBackgroundOnIdle || claude.SupportsNativeReview {
		t.Fatalf("unexpected claude capabilities: %+v", claude)
	}
	agy := DefaultCapabilitiesForEngine(EngineAntigravity)
	if agy.SupportsFastMode || agy.SupportsManualCompact {
		t.Fatalf("unexpected antigravity capabilities: %+v", agy)
	}
	fake := DefaultCapabilitiesForEngine(EngineFake)
	if !fake.SupportsManualCompact || !fake.SupportsNativeReview || !fake.SupportsPromptUltrathink || fake.PreserveBackgroundOnIdle {
		t.Fatalf("unexpected fake capabilities: %+v", fake)
	}
}
