package agentsvc

// BuiltInClaudeModels returns Kong's bundled Claude model catalog used as fallback or
// merged with live models reported by Claude Code's `initialize` probe.
func BuiltInClaudeModels() []ModelOption {
	return []ModelOption{
		{
			ID:                     "claude-opus-4-6",
			Model:                  "claude-opus-4-6",
			DisplayName:            "Claude Opus 4.6",
			IsDefault:              true,
			DefaultReasoningEffort: "high",
			SupportedEfforts:       []string{"low", "medium", "high", "xhigh", "max"},
			InputModalities:        []string{"text", "image"},
			ServiceTiers:           []string{"standard", "fast"},
		},
		{
			ID:                     "claude-sonnet-4-6",
			Model:                  "claude-sonnet-4-6",
			DisplayName:            "Claude Sonnet 4.6",
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       []string{"low", "medium", "high", "max"},
			InputModalities:        []string{"text", "image"},
			ServiceTiers:           []string{"standard", "fast"},
		},
		{
			ID:                     "claude-haiku-4-5",
			Model:                  "claude-haiku-4-5",
			DisplayName:            "Claude Haiku 4.5",
			DefaultReasoningEffort: "low",
			SupportedEfforts:       []string{"low", "medium", "high"},
			InputModalities:        []string{"text", "image"},
			ServiceTiers:           []string{"standard"},
		},
	}
}
