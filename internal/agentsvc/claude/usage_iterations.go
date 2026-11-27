//go:build !ios && !android

package claude

type claudeUsageIteration struct {
	Type                     string `json:"type"`
	InputTokens              int64  `json:"input_tokens"`
	CacheCreationInputTokens int64  `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64  `json:"cache_read_input_tokens"`
	OutputTokens             int64  `json:"output_tokens"`
}

func hasClaudeMessageIteration(iterations []claudeUsageIteration) bool {
	for _, it := range iterations {
		if it.Type == "message" {
			return true
		}
	}
	return false
}

// extractClaudeContextTokens computes single-step context occupancy from the last
// `"message"` entry in usage.iterations (#41816), falling back to top-level usage
// when iterations has no `"message"` entry so advisor passes do not double-count.
func extractClaudeContextTokens(
	iterations []claudeUsageIteration,
	fallbackIn, fallbackCacheCreate, fallbackCacheRead, fallbackOut int64,
) (contextTokens, cachedTokens, outputTokens int64) {
	for i := len(iterations) - 1; i >= 0; i-- {
		it := iterations[i]
		if it.Type != "message" {
			continue
		}
		cached := max(it.CacheReadInputTokens, 0)
		total := max(it.InputTokens, 0) + max(it.CacheCreationInputTokens, 0) + cached
		return total, min(cached, total), max(it.OutputTokens, 0)
	}
	cached := max(fallbackCacheRead, 0)
	total := max(fallbackIn, 0) + max(fallbackCacheCreate, 0) + cached
	return total, min(cached, total), max(fallbackOut, 0)
}
