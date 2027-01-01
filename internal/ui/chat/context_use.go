package chat

import (
	"fmt"
	"math"
	"strconv"

	s "github.com/egoist/mygo/style"

	"kong/internal/agentproto"
	"kong/internal/ui/chat/wireinspector"
	"kong/internal/ui/kit"
	"kong/locales"
)

// contextUse is how much of what an agent can keep in mind is taken.
type contextUse struct {
	Used, Limit int64
	// Share is Used of Limit, from 0 to 1, and Pct the same in percent. Without
	// a limit Share is only for the look.
	Share float32
	Pct   int
	Usage agentproto.TokenUsageSnapshot
}

// contextUseOf is that of a session, and none before its agent has told.
func contextUseOf(sv *SessionView) (u contextUse, ok bool) {
	if sv == nil || sv.TokenUsage == nil {
		return u, false
	}
	u.Usage, u.Used = *sv.TokenUsage, agentContextUsedTokens(sv.TokenUsage)
	if u.Used <= 0 && u.Usage.TotalTokens <= 0 {
		return u, false
	}
	if u.Used > 0 {
		u.Share = .35
	}
	if window := u.Usage.ModelContextWindow; window != nil && *window > 0 {
		u.Limit = *window
		share := min(max(float64(u.Used)/float64(u.Limit), 0), 1)
		u.Share, u.Pct = float32(share), int(math.Round(share*100))
	}
	return u, true
}

// color warns as there is little room left.
func (u contextUse) color(p kit.Palette) s.Color {
	switch {
	case u.Pct >= 90:
		return p.Danger
	case u.Pct >= 75:
		return p.Warning
	}
	return p.Accent
}

func (u contextUse) words(tx locales.Messages) string {
	if u.Limit > 0 {
		return tx.AgentContextUsedPct(u.Pct)
	}
	return tx.AgentContextTokensOnly(formatAgentTokenCount(u.Used))
}

func formatAgentContextCachePct(rate float64) string {
	pct := rate * 100.0
	if pct >= 99.95 {
		return "100%"
	}
	if pct > 0 && pct < 0.1 {
		return "<0.1%"
	}
	return fmt.Sprintf("%.1f%%", pct)
}

// contextCosts are what a chat used in all, with all models or one of them.
type contextCosts struct {
	Calls                        int
	Input, Cached, Output, Total int64
	// CacheRate is how much of what was read came from the cache.
	CacheRate float64
	Cost      float64
	// Priced is where the cost comes from.
	Priced string
}

// contextCostsOf adds up what the models used. Without them it is what the
// agent told.
func contextCostsOf(usage agentproto.TokenUsageSnapshot, models []agentproto.CodexWireModelStats, cost float64) contextCosts {
	out := contextCosts{Cost: cost, Priced: "unpriced"}
	for _, m := range models {
		out.Calls += m.Calls
		out.Input += m.InputTokens
		out.Cached += m.CachedInputTokens
		out.Output += m.OutputTokens
		if m.CostUSD > 0 || m.CostSource != "" && m.CostSource != "unpriced" {
			out.Priced = "priced"
		}
	}
	out.Total = out.Input + out.Output
	if out.Total <= 0 && usage.TotalTokens > 0 {
		out.Total, out.Input, out.Cached, out.Output = usage.TotalTokens, usage.InputTokens, usage.CachedInputTokens, usage.OutputTokens
	}
	if out.Input > 0 {
		out.CacheRate = float64(out.Cached) / float64(out.Input)
	}
	return out
}

func contextCostsOfModel(m agentproto.CodexWireModelStats) contextCosts {
	return contextCosts{
		Calls: m.Calls, Input: m.InputTokens, Cached: m.CachedInputTokens, Output: m.OutputTokens, Total: m.InputTokens + m.OutputTokens,
		CacheRate: m.CacheHitRate, Cost: m.CostUSD, Priced: m.CostSource,
	}
}

// contextBill is what a chat used so far, as the card under the ring has it.
type contextBill struct {
	// Models are those it ran with, where the agent's requests are known, and
	// Model the one that is looked at, empty for all.
	Models []agentproto.CodexWireModelStats
	Model  string
	Sum    contextCosts
}

func (cp chatPane) contextBill(use contextUse, model string) (bill contextBill) {
	cost := 0.0
	if wireinspector.SupportsEngine(cp.engine()) {
		if st := cp.Host.WireInspector().State(cp.sid()); st != nil {
			bill.Models, cost = st.Snapshot.ModelStats, st.Snapshot.TotalCostUSD
		}
	}
	for _, m := range bill.Models {
		if model != "" && m.Model == model {
			bill.Model, bill.Sum = model, contextCostsOfModel(m)
			return bill
		}
	}
	bill.Sum = contextCostsOf(use.Usage, bill.Models, cost)
	return bill
}

// contextModelName is the short name of a model in the card.
func contextModelName(model string) string {
	return kit.FirstNonEmptyString(wireinspector.FormatModelShort(model), model)
}

func percent(share float32) string {
	return strconv.Itoa(min(max(int(math.Round(float64(share)*100)), 0), 100)) + "%"
}
