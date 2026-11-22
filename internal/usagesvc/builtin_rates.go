package usagesvc

// builtinRates returns embedded fallback per-token rates (derived from LiteLLM pricing)
// so cost calculation works accurately offline and in isolated tests.
func builtinRates() RateTable {
	perM := func(in, out, cacheRead, cacheWrite, cacheWrite1h float64) TokenRates {
		const m = 1_000_000.0
		if cacheRead < 0 {
			cacheRead = in
		}
		if cacheWrite < 0 {
			cacheWrite = in
		}
		if cacheWrite1h < 0 {
			cacheWrite1h = cacheWrite
		}
		return TokenRates{
			InputCostPerToken:           in / m,
			OutputCostPerToken:          out / m,
			CacheReadCostPerToken:       cacheRead / m,
			CacheCreationCostPerToken:   cacheWrite / m,
			CacheCreation1hCostPerToken: cacheWrite1h / m,
		}
	}
	scale := func(r TokenRates, mul float64) *TokenRates {
		return &TokenRates{
			InputCostPerToken:           r.InputCostPerToken * mul,
			OutputCostPerToken:          r.OutputCostPerToken * mul,
			CacheReadCostPerToken:       r.CacheReadCostPerToken * mul,
			CacheCreationCostPerToken:   r.CacheCreationCostPerToken * mul,
			CacheCreation1hCostPerToken: r.CacheCreation1hCostPerToken * mul,
		}
	}
	std := func(r TokenRates, fastMul float64, tiers ...ContextTier) ModelRate {
		var fast *TokenRates
		if fastMul > 0 {
			fast = scale(r, fastMul)
		}
		return ModelRate{
			SpeedRates: SpeedRates{
				TokenRates: r,
				Fast:       fast,
			},
			ContextTiers: tiers,
		}
	}

	tbl := make(RateTable, 48)
	addAliases := func(rate ModelRate, names ...string) {
		for _, name := range names {
			tbl[normalizeRateKey(name)] = rate
		}
	}

	// OpenAI / Codex models
	gpt54 := perM(2.50, 15.00, 0.25, -1, -1)
	gpt54Tier272 := ContextTier{
		ThresholdTokens: 272_000,
		Rate: SpeedRates{
			TokenRates: perM(5.00, 22.50, 0.50, -1, -1),
			Fast:       scale(perM(5.00, 22.50, 0.50, -1, -1), 2.0),
		},
	}
	addAliases(std(gpt54, 2.0, gpt54Tier272), "gpt-5.4", "openai/gpt-5.4", "gpt-5.4-codex", "openai/gpt-5.4-codex")
	addAliases(std(perM(0.75, 4.50, 0.075, -1, -1), 2.0), "gpt-5.4-mini", "openai/gpt-5.4-mini")
	addAliases(std(perM(0.20, 1.25, 0.02, -1, -1), 2.0), "gpt-5.4-nano", "openai/gpt-5.4-nano")

	gpt53 := perM(1.75, 14.00, 0.175, -1, -1)
	addAliases(std(gpt53, 2.0), "gpt-5.3-codex", "openai/gpt-5.3-codex", "gpt-5.3", "openai/gpt-5.3")

	gpt52 := perM(1.75, 14.00, 0.175, -1, -1)
	addAliases(std(gpt52, 2.0), "gpt-5.2", "openai/gpt-5.2", "gpt-5.2-codex", "openai/gpt-5.2-codex")

	gpt51 := perM(1.25, 10.00, 0.125, -1, -1)
	addAliases(std(gpt51, 2.0), "gpt-5.1", "openai/gpt-5.1", "gpt-5.1-codex", "openai/gpt-5.1-codex", "gpt-5.1-codex-max", "openai/gpt-5.1-codex-max")
	addAliases(std(perM(0.25, 2.00, 0.025, -1, -1), 2.0), "gpt-5.1-codex-mini", "openai/gpt-5.1-codex-mini", "gpt-5-mini", "openai/gpt-5-mini")

	gpt5 := perM(1.25, 10.00, 0.125, -1, -1)
	addAliases(std(gpt5, 2.0), "gpt-5", "openai/gpt-5", "gpt-5-codex", "openai/gpt-5-codex")
	addAliases(std(perM(0.05, 0.40, 0.005, -1, -1), 2.0), "gpt-5-nano", "openai/gpt-5-nano")

	addAliases(std(perM(2.00, 8.00, 0.50, -1, -1), 0), "gpt-4.1", "openai/gpt-4.1")
	addAliases(std(perM(0.40, 1.60, 0.10, -1, -1), 0), "gpt-4.1-mini", "openai/gpt-4.1-mini")
	addAliases(std(perM(0.10, 0.40, 0.025, -1, -1), 0), "gpt-4.1-nano", "openai/gpt-4.1-nano")
	addAliases(std(perM(2.50, 10.00, 1.25, -1, -1), 0), "gpt-4o", "openai/gpt-4o")
	addAliases(std(perM(0.15, 0.60, 0.075, -1, -1), 0), "gpt-4o-mini", "openai/gpt-4o-mini")
	addAliases(std(perM(15.00, 60.00, 7.50, -1, -1), 0), "o1", "openai/o1")
	addAliases(std(perM(2.00, 8.00, 0.50, -1, -1), 0), "o3", "openai/o3")
	addAliases(std(perM(1.10, 4.40, 0.275, -1, -1), 0), "o3-mini", "openai/o3-mini", "o4-mini", "openai/o4-mini")
	addAliases(std(perM(1.50, 6.00, 0.375, -1, -1), 0), "codex-mini-latest", "openai/codex-mini-latest")

	// Anthropic Claude models
	claudeOpus46 := perM(5.00, 25.00, 0.50, 6.25, 10.00)
	addAliases(std(claudeOpus46, 6.0), "claude-opus-4-6", "anthropic/claude-opus-4-6", "claude-opus-4-5", "claude-opus-4-5-20251101", "anthropic/claude-opus-4-5")

	claudeOpus4 := perM(15.00, 75.00, 1.50, 18.75, 30.00)
	addAliases(std(claudeOpus4, 0), "claude-opus-4-1", "claude-opus-4-1-20250805", "claude-opus-4-0", "claude-opus-4-20250514", "anthropic/claude-opus-4-1")

	claudeSonnet4 := perM(3.00, 15.00, 0.30, 3.75, 6.00)
	claudeSonnetTier200 := ContextTier{
		ThresholdTokens: 200_000,
		Rate: SpeedRates{
			TokenRates: perM(6.00, 22.50, 0.60, 7.50, 12.00),
		},
	}
	addAliases(std(claudeSonnet4, 0, claudeSonnetTier200),
		"claude-sonnet-4-6", "anthropic/claude-sonnet-4-6",
		"claude-sonnet-4-5", "claude-sonnet-4-5-20250929", "anthropic/claude-sonnet-4-5",
		"claude-sonnet-4-0", "claude-sonnet-4-20250514", "anthropic/claude-sonnet-4-0",
		"claude-3-7-sonnet-latest", "claude-3-7-sonnet-20250219",
		"claude-3-5-sonnet-latest", "claude-3-5-sonnet-20241022",
	)

	claudeHaiku45 := perM(1.00, 5.00, 0.10, 1.25, 2.00)
	addAliases(std(claudeHaiku45, 0), "claude-haiku-4-5", "claude-haiku-4-5-20251001", "anthropic/claude-haiku-4-5")
	addAliases(std(perM(0.80, 4.00, 0.08, 1.00, 1.60), 0), "claude-3-5-haiku-latest", "claude-3-5-haiku-20241022")

	// Google Gemini models
	gemini4Argon := perM(2.00, 10.00, 0.10, -1, -1)
	addAliases(std(gemini4Argon, 0), "gemini-4-argon", "gemini/gemini-4-argon", "gemini-4-carbon", "gemini/gemini-4-carbon")
	addAliases(std(perM(1.50, 7.50, 0.075, -1, -1), 0), "gemini-4-hydrogen", "gemini/gemini-4-hydrogen")
	addAliases(std(perM(0.75, 3.75, 0.075, -1, -1), 0),
		"gemini-3.8-flash", "gemini/gemini-3.8-flash",
		"gemini-3.7-flash", "gemini/gemini-3.7-flash",
		"gemini-3.6-flash", "gemini/gemini-3.6-flash",
	)
	addAliases(std(perM(1.50, 9.00, 0.15, -1, -1), 0), "gemini-3.5-flash", "gemini/gemini-3.5-flash")
	addAliases(std(perM(0.30, 2.50, 0.03, -1, -1), 0), "gemini-3.5-flash-lite", "gemini/gemini-3.5-flash-lite")

	gemini31Pro := perM(2.00, 12.00, 0.20, -1, -1)
	addAliases(std(gemini31Pro, 0, ContextTier{
		ThresholdTokens: 200_000,
		Rate:            SpeedRates{TokenRates: perM(4.00, 18.00, 0.40, -1, -1)},
	}), "gemini-3.1-pro", "gemini/gemini-3.1-pro", "gemini-3.1-pro-preview", "gemini/gemini-3.1-pro-preview")
	addAliases(std(perM(0.25, 1.50, 0.025, -1, -1), 0), "gemini-3.1-flash-lite", "gemini/gemini-3.1-flash-lite", "gemini-3.1-flash-lite-preview", "gemini/gemini-3.1-flash-lite-preview")
	addAliases(std(perM(0.50, 3.00, 0.05, -1, -1), 0), "gemini-3.1-flash-image", "gemini/gemini-3.1-flash-image", "gemini-3.1-flash-image-preview", "gemini/gemini-3.1-flash-image-preview")

	gemini25Pro := perM(1.25, 10.00, 0.125, -1, -1)
	addAliases(std(gemini25Pro, 0, ContextTier{
		ThresholdTokens: 200_000,
		Rate:            SpeedRates{TokenRates: perM(2.50, 15.00, 0.25, -1, -1)},
	}), "gemini-2.5-pro", "gemini/gemini-2.5-pro", "gemini-3-pro-preview", "gemini/gemini-3-pro-preview")
	addAliases(std(perM(0.30, 2.50, 0.03, -1, -1), 0), "gemini-2.5-flash", "gemini/gemini-2.5-flash", "gemini-3-flash-preview", "gemini/gemini-3-flash-preview")
	addAliases(std(perM(0.10, 0.40, 0.01, -1, -1), 0), "gemini-2.5-flash-lite", "gemini/gemini-2.5-flash-lite")

	// Claude 5 & OpenAI 5.5/5.6/6 models
	addAliases(std(perM(4.00, 20.00, 0.20, 5.00, 8.00), 2.0), "claude-opus-5-5", "anthropic/claude-opus-5-5")
	addAliases(std(perM(5.00, 25.00, 0.50, 6.25, 10.00), 2.0), "claude-opus-5", "anthropic/claude-opus-5")
	addAliases(std(perM(2.00, 10.00, 0.10, 2.50, 4.00), 0), "claude-sonnet-5-5", "anthropic/claude-sonnet-5-5")
	addAliases(std(perM(2.00, 10.00, 0.20, 2.50, 4.00), 0), "claude-sonnet-5", "anthropic/claude-sonnet-5")

	addAliases(std(perM(5.00, 30.00, 0.50, -1, -1), 0), "gpt-5.5", "openai/gpt-5.5")
	addAliases(std(perM(4.00, 20.00, 0.40, -1, -1), 0), "gpt-5.6", "openai/gpt-5.6", "gpt-5.6-sol", "openai/gpt-5.6-sol")
	addAliases(std(perM(2.00, 10.00, 0.20, -1, -1), 0), "gpt-5.6-terra", "openai/gpt-5.6-terra", "gpt-6-sol", "openai/gpt-6-sol")
	addAliases(std(perM(2.00, 10.00, 0.10, -1, -1), 0), "gpt-6.1-sol", "openai/gpt-6.1-sol", "gpt-6.2-sol", "openai/gpt-6.2-sol")
	addAliases(std(perM(1.00, 5.00, 0.05, -1, -1), 0), "gpt-6.1-terra", "openai/gpt-6.1-terra")
	addAliases(std(perM(0.20, 1.20, 0.02, -1, -1), 0), "gpt-5.6-luna", "openai/gpt-5.6-luna")
	addAliases(std(perM(0.10, 0.50, 0.01, -1, -1), 0), "gpt-6-luna", "openai/gpt-6-luna")
	addAliases(std(perM(10.00, 50.00, 1.00, -1, -1), 0), "gpt-6-astra", "openai/gpt-6-astra")

	// xAI Grok models
	addAliases(std(perM(3.00, 15.00, 0.75, -1, -1), 0), "grok-4", "xai/grok-4", "grok-3", "xai/grok-3")
	addAliases(std(perM(0.30, 0.50, 0.075, -1, -1), 0), "grok-3-mini", "xai/grok-3-mini")
	addAliases(std(perM(0.20, 1.50, 0.02, -1, -1), 0), "grok-code-fast-1", "xai/grok-code-fast-1")

	// DeepSeek models
	addAliases(std(perM(0.28, 0.42, 0.028, -1, -1), 0), "deepseek-chat", "deepseek/deepseek-chat", "deepseek-reasoner", "deepseek/deepseek-reasoner")
	addAliases(std(perM(0.30, 1.20, 0.006, -1, -1), 0),
		"deepseek-flash", "deepseek/deepseek-flash",
		"deepseek-v4-flash", "deepseek/deepseek-v4-flash",
		"deepseek-v4.1-flash", "deepseek/deepseek-v4.1-flash",
		"deepseek-v4.1-flash-1017", "deepseek/deepseek-v4.1-flash-1017",
	)
	addAliases(std(perM(1.32, 3.96, 0.044, -1, -1), 0), "deepseek-v4-pro", "deepseek/deepseek-v4-pro")

	return tbl
}
