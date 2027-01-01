package chat

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"kong/internal/agentproto"
)

func formatAgentTokenCount(n int64) string {
	if n >= 1_000_000 {
		v := float64(n) / 1_000_000
		if v >= 100 || math.Abs(v-math.Round(v)) < 0.05 {
			return fmt.Sprintf("%.0fM", math.Round(v))
		}
		return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + "M"
	}
	if n >= 1_000 {
		v := float64(n) / 1_000
		if v >= 100 || math.Abs(v-math.Round(v)) < 0.05 {
			return fmt.Sprintf("%.0fK", math.Round(v))
		}
		return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + "K"
	}
	return strconv.FormatInt(n, 10)
}

func agentContextUsedTokens(tu *agentproto.TokenUsageSnapshot) int64 {
	if tu == nil {
		return 0
	}
	if tu.LastTurnTotalTokens > 0 {
		return tu.LastTurnTotalTokens
	}
	return max(tu.LastInputTokens+tu.LastOutputTokens, 0)
}
