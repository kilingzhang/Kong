package wireinspector

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/style"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func formatUnitUSD(per1M float64) string {
	if per1M <= 0 {
		return "—"
	}
	if per1M < 0.01 {
		return fmt.Sprintf("$%.3f", per1M)
	}
	return fmt.Sprintf("$%.2f", per1M)
}

func kindStyle(kind string, p kit.Palette) (label string, tone style.Color) {
	switch kind {
	case "developer":
		return "DEV", p.Accent
	case "rpc":
		return "RPC", p.Accent
	case "turn_context":
		return "CTX", p.Accent
	case "user":
		return "USER", p.Text.Alpha(0.55)
	case "assistant":
		return "ASST", p.Success
	case "reasoning":
		return "THINK", p.Muted
	case "tool_call":
		return "TOOL", p.Warning
	case "tool_output":
		return "OUT", p.Accent
	case "compaction":
		return "CMP", p.Danger
	case "message":
		return "MSG", p.Muted
	default:
		label = strings.ToUpper(kind)
		if runes := []rune(label); len(runes) > 4 {
			label = string(runes[:4])
		}
		return label, p.Muted
	}
}

func deltaColor(delta int64, p kit.Palette) style.Color {
	switch {
	case delta < 0:
		return p.Success
	case delta >= 30_000:
		return p.Danger
	case delta >= spikeThreshold:
		return p.Warning
	default:
		return p.Muted
	}
}

func formatTokensCompact(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	var s string
	switch {
	case n >= 1_000_000_000:
		s = trimCompactNumber(fmt.Sprintf("%.1fB", float64(n)/1_000_000_000.0))
	case n >= 100_000_000:
		s = trimCompactNumber(fmt.Sprintf("%.0fM", float64(n)/1_000_000.0))
	case n >= 1_000_000:
		s = trimCompactNumber(fmt.Sprintf("%.1fM", float64(n)/1_000_000.0))
	case n >= 100_000:
		s = trimCompactNumber(fmt.Sprintf("%.0fK", float64(n)/1_000.0))
	case n >= 1_000:
		s = trimCompactNumber(fmt.Sprintf("%.1fK", float64(n)/1_000.0))
	default:
		s = fmt.Sprintf("%d", n)
	}
	if s == "1000K" {
		s = "1M"
	} else if s == "1000M" {
		s = "1B"
	}
	if neg {
		return "-" + s
	}
	return s
}

func trimCompactNumber(s string) string {
	if i := strings.LastIndexByte(s, '.'); i >= 0 {
		rest := s[i+1:]
		if rest == "0" || (len(rest) == 2 && rest[0] == '0' && (rest[1] == 'K' || rest[1] == 'M' || rest[1] == 'B')) {
			return s[:i] + s[i+2:]
		}
	}
	return s
}

func formatModelTransition(models []string, fallback string) string {
	if len(models) == 0 {
		return formatModelShort(fallback)
	}
	first := formatModelShort(models[0])
	if len(models) == 1 {
		return first
	}
	last := formatModelShort(models[len(models)-1])
	if first == last {
		return first
	}
	p1 := strings.Split(first, "-")
	p2 := strings.Split(last, "-")
	common := 0
	for common < len(p1)-1 && common < len(p2)-1 && p1[common] == p2[common] {
		common++
	}
	if common > 0 {
		last = strings.Join(p2[common:], "-")
	}
	return first + " → " + last
}

func formatDeltaSigned(n int64) string {
	if n > 0 {
		return "+" + formatTokensCompact(n)
	}
	return formatTokensCompact(n)
}

func formatBytesCompact(n int) string {
	formatUnit := func(divisor float64, unit string) string {
		return strings.Replace(fmt.Sprintf("%.1f %s", float64(n)/divisor, unit), ".0 ", " ", 1)
	}
	switch {
	case n >= 1024*1024*1024:
		return formatUnit(1024*1024*1024, "GB")
	case n >= 1024*1024:
		s := formatUnit(1024*1024, "MB")
		if s == "1024 MB" {
			return "1 GB"
		}
		return s
	case n >= 1024:
		s := formatUnit(1024, "KB")
		if s == "1024 KB" {
			return "1 MB"
		}
		return s
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatUSD(v float64) string {
	if v <= 0 {
		return "$0.00"
	}
	if v < 0.001 {
		return fmt.Sprintf("$%.4f", v)
	}
	if v < 0.01 {
		return fmt.Sprintf("$%.3f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

func turnDuration(start, end string) time.Duration {
	s, errStart := time.Parse(time.RFC3339Nano, start)
	e, errEnd := time.Parse(time.RFC3339Nano, end)
	if errStart != nil || errEnd != nil || e.Before(s) {
		return 0
	}
	return e.Sub(s)
}

func formatDurationShort(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	switch {
	case d < time.Second:
		return "<1s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

func turnTooltip(tx locales.Messages, turn agentproto.CodexWireTurnSummary) string {
	var parts []string
	start := formatShortTime(turn.StartedAt, true)
	end := formatShortTime(turn.EndedAt, true)
	switch {
	case start != "" && end != "" && start != end:
		parts = append(parts, start+" - "+end)
	case start != "":
		parts = append(parts, start)
	case end != "":
		parts = append(parts, end)
	}
	if d := formatDurationShort(turnDuration(turn.StartedAt, turn.EndedAt)); d != "" {
		parts = append(parts, tx.WireInspectorTurnDurationFmt(d))
	}
	if turn.Model != "" {
		model := turn.Model
		if turn.Effort != "" {
			model += " · " + turn.Effort
		}
		parts = append(parts, model)
	}
	if turn.Calls > 0 || turn.InputTokens > 0 {
		parts = append(parts, tx.WireInspectorTokenUsageFmt(
			formatTokensCompact(turn.InputTokens),
			formatTokensCompact(turn.CachedTokens),
			formatTokensCompact(turn.OutputTokens),
		))
	}
	if turn.TurnID != "" {
		parts = append(parts, tx.WireInspectorTurnIDFmt(turn.TurnID))
	}
	if prompt := strings.TrimSpace(turn.PromptPreview); prompt != "" {
		parts = append(parts, prompt)
	}
	return strings.Join(parts, " · ")
}

func formatOptionalUSD(v float64, costSource string) (string, bool) {
	return FormatOptionalUSD(v, costSource)
}

// FormatOptionalUSD formats priced USD values and marks unpriced usage with a placeholder dash.
func FormatOptionalUSD(v float64, costSource string) (string, bool) {
	if v <= 0 && (costSource == "" || costSource == "unpriced") {
		return "—", false
	}
	return formatUSD(v), true
}

func formatShortTime(ts string, withSeconds bool) string {
	if ts == "" {
		return ""
	}
	layout := "15:04"
	if withSeconds {
		layout = "15:04:05"
	}
	if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
		return t.Local().Format(layout)
	}
	if t, err := time.Parse(time.RFC3339, ts); err == nil {
		return t.Local().Format(layout)
	}
	return ""
}

func formatModelShort(model string) string {
	return FormatModelShort(model)
}

// FormatModelShort strips any provider prefix (e.g. "auto/") from a model identifier.
func FormatModelShort(model string) string {
	m := strings.TrimSpace(model)
	if idx := strings.LastIndex(m, "/"); idx >= 0 && idx+1 < len(m) {
		return m[idx+1:]
	}
	return m
}

func formatSummaryReport(snap agentproto.CodexWireTraceSnapshot, engine string) string {
	var b strings.Builder
	diag := resolveTelemetryDiagnostics(snap)
	title := "Agent Orchestration & Cost Report"
	switch engine {
	case agentproto.EngineCodex:
		title = "Codex Orchestration & Cost Report"
	case agentproto.EngineAntigravity:
		title = "Antigravity Orchestration & Cost Report"
	}
	fmt.Fprintf(&b, "# %s\n", title)
	if snap.ThreadID != "" {
		fmt.Fprintf(&b, "- Thread: `%s`\n", snap.ThreadID)
	}
	if snap.RolloutPath != "" {
		fmt.Fprintf(&b, "- Rollout: `%s`", snap.RolloutPath)
		if snap.FileSize > 0 {
			fmt.Fprintf(&b, " (%s)", formatBytesCompact(int(snap.FileSize)))
		}
		b.WriteString("\n")
	}
	if snap.ContextWindow > 0 {
		pct := float64(snap.CurrentTokens) / float64(snap.ContextWindow) * 100.0
		fmt.Fprintf(&b, "- Context: %s / %s (%.1f%%), Compactions: %d, Turns: %d",
			formatTokensCompact(snap.CurrentTokens), formatTokensCompact(snap.ContextWindow), pct, snap.CompactionCount, snap.TotalTurns)
		if snap.TotalEntries > 0 {
			fmt.Fprintf(&b, ", Entries: %d", snap.TotalEntries)
		}
		b.WriteString("\n")
	} else if snap.TotalTurns > 0 || snap.TotalEntries > 0 {
		fmt.Fprintf(&b, "- Turns: %d", snap.TotalTurns)
		if snap.TotalEntries > 0 {
			fmt.Fprintf(&b, ", Entries: %d", snap.TotalEntries)
		}
		b.WriteString("\n")
	}
	if diag.AllUnpriced {
		fmt.Fprintf(&b, "- Actual Cost: Unpriced\n")
	} else if diag.HasUnpricedModels {
		fmt.Fprintf(&b, "- Actual Cost (priced portion, %.0f%% of tokens): %s (Cache Saved: %s)\n",
			diag.PricedTokenShare*100.0, formatUSD(snap.TotalCostUSD), formatUSD(snap.TotalCacheSaved))
	} else {
		fmt.Fprintf(&b, "- Actual Cost: %s (Cache Saved: %s)\n", formatUSD(snap.TotalCostUSD), formatUSD(snap.TotalCacheSaved))
	}
	if diag.AvgCallsPerTurn > 0 || diag.ModelSwitchCount > 0 || diag.LowCacheTurnCount > 0 {
		fmt.Fprintf(&b, "- Efficiency: %.1f calls/turn, Switches: %d (cache drops: %d), Low-cache turns (<70%%): %d\n",
			diag.AvgCallsPerTurn, diag.ModelSwitchCount, diag.SwitchCacheDrops, diag.LowCacheTurnCount)
	}
	if diag.EffectiveCostPer1M > 0 {
		fmt.Fprintf(&b, "- Effective mixed-routing cost: %s / 1M tokens\n", formatUnitUSD(diag.EffectiveCostPer1M))
	}
	b.WriteString("\n")
	if len(snap.ModelStats) > 0 {
		b.WriteString("## Actual Usage by Model\n")
		b.WriteString("| Model | Calls | Uncached | Cached | Output | Cache Hit % | Cost | Saved |\n")
		b.WriteString("|---|---:|---:|---:|---:|---:|---:|---:|\n")
		for _, ms := range snap.ModelStats {
			costStr, _ := formatOptionalUSD(ms.CostUSD, ms.CostSource)
			savedStr := "—"
			if ms.CacheSavingsUSD > 0 {
				savedStr = formatUSD(ms.CacheSavingsUSD)
			}
			fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | %.1f%% | %s | %s |\n",
				ms.Model, ms.Calls,
				formatTokensCompact(ms.UncachedInputTokens),
				formatTokensCompact(ms.CachedInputTokens),
				formatTokensCompact(ms.OutputTokens),
				ms.CacheHitRate*100.0,
				costStr,
				savedStr,
			)
		}
		b.WriteString("\n")
	}
	if len(snap.SingleModelEstimates) > 0 {
		b.WriteString("## Single-Model Estimates (Session Models Only)\n")
		b.WriteString("| Model | All-in Cost | $/1M | Cache Saved | vs Actual |\n")
		b.WriteString("|---|---:|---:|---:|---:|\n")
		for _, est := range snap.SingleModelEstimates {
			vs := "—"
			if est.HasDelta {
				if est.DeltaUSD > 0.005 {
					vs = fmt.Sprintf("Mix saves %s (%.1f%%)", formatUSD(est.DeltaUSD), est.DeltaPct)
				} else if est.DeltaUSD < -0.005 {
					vs = fmt.Sprintf("Single cheaper by %s (%.1f%%)", formatUSD(-est.DeltaUSD), -est.DeltaPct)
				} else {
					vs = "Same"
				}
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n",
				est.Model, formatUSD(est.EstCostUSD), formatUnitUSD(est.CostPer1MTokens), formatUSD(est.EstCacheSavedUSD), vs)
		}
		b.WriteString("\n")
	}
	if len(snap.Turns) > 0 {
		ranked := append([]agentproto.CodexWireTurnSummary(nil), snap.Turns...)
		sort.SliceStable(ranked, func(i, j int) bool {
			if ranked[i].CostUSD != ranked[j].CostUSD {
				return ranked[i].CostUSD > ranked[j].CostUSD
			}
			return ranked[i].InputTokens > ranked[j].InputTokens
		})
		topN := min(5, len(ranked))
		b.WriteString("## Top Turns by Cost / Volume\n")
		b.WriteString("| Turn | Model | Calls | Cache % | Cost | Prompt |\n")
		b.WriteString("|---|---|---:|---:|---:|---|\n")
		for i := 0; i < topN; i++ {
			t := ranked[i]
			cStr, _ := formatOptionalUSD(t.CostUSD, t.CostSource)
			cacheStr := "—"
			if t.HasCacheRate {
				cacheStr = fmt.Sprintf("%.0f%%", t.CacheHitRate*100.0)
			}
			pText := strings.ReplaceAll(strings.TrimSpace(t.PromptPreview), "|", "\\|")
			pText = strings.ReplaceAll(pText, "\r", " ")
			pText = strings.ReplaceAll(pText, "\n", " ")
			if runes := []rune(pText); len(runes) > 72 {
				pText = string(runes[:72]) + "…"
			}
			fmt.Fprintf(&b, "| #%d | %s | %d | %s | %s | %s |\n",
				t.Index, formatModelTransition(t.Models, t.Model), t.Calls, cacheStr, cStr, pText)
		}
	}
	return b.String()
}
