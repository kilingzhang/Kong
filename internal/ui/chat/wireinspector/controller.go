package wireinspector

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

const (
	refreshDebounceDuration       = 300 * time.Millisecond
	spikeThreshold          int64 = 10_000
)

// SessionState holds per-session wire trace snapshots and disclosure state.
type SessionState struct {
	Scroll          ui.ScrollState
	filterScroll    ui.ScrollState
	FilterMode      string // "" = all turns, "low_cache", "switched", "compaction", "dev", "spike"
	ModelFilter     string // "" = all models, otherwise matches turn.Model or turn.Models
	SortMode        string // "" = newest, "cost" = highest cost, "low_cache" = lowest cache, "oldest" = oldest
	whatIfCollapsed bool
	ExpandedTurns   map[string]bool
	ExpandedGroups  map[string]bool
	ExpandedEntries map[string]bool
	loadedTurns     map[int][]agentproto.CodexWireTraceEntry
	loadingTurns    map[int]bool
	newestFirst     bool
	Loading         bool
	LoadedOnce      bool
	LoadErr         string
	lastOffset      int64
	lastRPCSeq      uint64
	Snapshot        agentproto.CodexWireTraceSnapshot
	refreshTimer    *time.Timer
	refreshPending  bool
	copiedKey       string
	copiedAt        time.Time
}

// Controller owns wire trace state, debounced trace polling, and inspector UI rendering.
type Controller struct {
	host   Host
	states map[string]*SessionState
}

// New constructs a Wire Inspector controller bound to host.
func New(host Host) *Controller {
	return &Controller{
		host:   host,
		states: make(map[string]*SessionState),
	}
}

// State returns the existing SessionState for sessionID, or nil if never initialized.
func (c *Controller) State(sessionID string) *SessionState {
	if c == nil || sessionID == "" {
		return nil
	}
	return c.states[sessionID]
}

// EnsureState returns the SessionState for sessionID, initializing maps on first access.
func (c *Controller) EnsureState(sessionID string) *SessionState {
	if c.states == nil {
		c.states = make(map[string]*SessionState)
	}
	st := c.states[sessionID]
	if st == nil {
		st = &SessionState{
			ExpandedTurns:   make(map[string]bool),
			ExpandedGroups:  make(map[string]bool),
			ExpandedEntries: make(map[string]bool),
			loadedTurns:     make(map[int][]agentproto.CodexWireTraceEntry),
			loadingTurns:    make(map[int]bool),
			newestFirst:     true,
		}
		c.states[sessionID] = st
	}
	if st.ExpandedTurns == nil {
		st.ExpandedTurns = make(map[string]bool)
	}
	if st.ExpandedGroups == nil {
		st.ExpandedGroups = make(map[string]bool)
	}
	if st.ExpandedEntries == nil {
		st.ExpandedEntries = make(map[string]bool)
	}
	if st.loadedTurns == nil {
		st.loadedTurns = make(map[int][]agentproto.CodexWireTraceEntry)
	}
	if st.loadingTurns == nil {
		st.loadingTurns = make(map[int]bool)
	}
	return st
}

// CloseSession cancels any pending debounced refresh timer for sessionID.
func (c *Controller) CloseSession(sessionID string) {
	if c == nil || sessionID == "" {
		return
	}
	if st := c.states[sessionID]; st != nil {
		if st.refreshTimer != nil {
			st.refreshTimer.Stop()
			st.refreshTimer = nil
		}
		st.refreshPending = false
	}
}

func isRefreshEvent(evType string) bool {
	switch evType {
	case "turn_started", "turn_completed", "item_started", "item_completed",
		"token_usage", "thread_compacted", "thread_compacting", "status", "error":
		return true
	default:
		return false
	}
}

// MaybeScheduleRefresh triggers a debounced incremental trace pull ONLY when
// a Wire Inspector split pane or Context Window popover is actively open for sessionID.
func (c *Controller) MaybeScheduleRefresh(sessionID, eventType string) {
	if c == nil || c.host == nil || sessionID == "" || !isRefreshEvent(eventType) {
		return
	}
	if !c.host.IsWireInspectorOpenForSession(sessionID) && !c.host.IsContextPopoverOpenForSession(sessionID) {
		return
	}
	eng, ok := c.host.SessionEngine(sessionID)
	if !ok || !SupportsEngine(eng) {
		return
	}
	st := c.EnsureState(sessionID)
	if !c.host.IsRuntimeReady() {
		c.FetchTrace(sessionID, false)
		return
	}
	if st.refreshPending {
		return
	}
	st.refreshPending = true
	if st.refreshTimer != nil {
		st.refreshTimer.Stop()
	}
	sid := sessionID
	st.refreshTimer = time.AfterFunc(refreshDebounceDuration, func() {
		mygo.RunOnMain(func() {
			cur := c.states[sid]
			if cur == nil {
				return
			}
			cur.refreshPending = false
			cur.refreshTimer = nil
			if !c.host.IsWireInspectorOpenForSession(sid) && !c.host.IsContextPopoverOpenForSession(sid) {
				return
			}
			c.FetchTrace(sid, false)
		})
	})
}

// FetchTrace fetches wire trace summary data (incremental unless forceFull is true).
func (c *Controller) FetchTrace(sessionID string, forceFull bool) {
	if c == nil || c.host == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	st := c.EnsureState(sessionID)
	if st.Loading {
		return
	}
	if !c.host.HasControlBackendForSession(sessionID) {
		return
	}

	afterOffset := st.lastOffset
	if forceFull || !st.LoadedOnce {
		afterOffset = 0
	}
	st.Loading = true
	st.LoadErr = ""
	gen := c.host.ServerGenForSession(sessionID)

	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		res, err := c.host.CallWireTrace(ctx, sessionID, afterOffset, 250)
		finish := func() {
			cur := c.EnsureState(sessionID)
			cur.Loading = false
			if c.host.ServerGenForSession(sessionID) != gen {
				return
			}
			if err != nil {
				cur.LoadErr = err.Error()
				cur.LoadedOnce = true
				c.host.InvalidateAllWindows()
				return
			}
			if res.Unchanged && res.RPCSeq != cur.lastRPCSeq && afterOffset > 0 {
				cur.lastRPCSeq = res.RPCSeq
				c.FetchTrace(sessionID, true)
				return
			}
			if res.Unchanged && res.RPCSeq == cur.lastRPCSeq && cur.LoadedOnce && !forceFull {
				return
			}
			cur.LoadedOnce = true
			cur.LoadErr = ""
			cur.lastOffset = res.FileOffset
			cur.lastRPCSeq = res.RPCSeq
			cur.Snapshot = res
			if forceFull {
				clear(cur.loadedTurns)
			} else if len(res.Turns) > 0 {
				delete(cur.loadedTurns, res.Turns[len(res.Turns)-1].Index)
			}
			c.host.InvalidateAllWindows()
		}
		if c.host.IsRuntimeReady() {
			mygo.RunOnMain(finish)
		} else {
			finish()
		}
	}
	c.host.RunAsyncRPC(run)
}

func (c *Controller) fetchTraceTurn(sessionID string, turnIndex int) {
	if c == nil || c.host == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	st := c.EnsureState(sessionID)
	if st.loadingTurns[turnIndex] {
		return
	}
	if !c.host.HasControlBackendForSession(sessionID) {
		return
	}
	st.loadingTurns[turnIndex] = true
	gen := c.host.ServerGenForSession(sessionID)
	c.host.InvalidateAllWindows()

	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		res, err := c.host.CallWireTraceTurn(ctx, sessionID, turnIndex)
		finish := func() {
			cur := c.EnsureState(sessionID)
			delete(cur.loadingTurns, turnIndex)
			if c.host.ServerGenForSession(sessionID) != gen {
				return
			}
			if err == nil {
				cur.loadedTurns[turnIndex] = res.Entries
			}
			c.host.InvalidateAllWindows()
		}
		if c.host.IsRuntimeReady() {
			mygo.RunOnMain(finish)
		} else {
			finish()
		}
	}
	c.host.RunAsyncRPC(run)
}

// --- Turn & Chronological Execution-Group Folding Helpers ---

type pairedStep struct {
	id         string
	isThinking bool
	thinking   agentproto.CodexWireTraceEntry
	call       *agentproto.CodexWireTraceEntry
	output     *agentproto.CodexWireTraceEntry
}

func (s pairedStep) deltaTokens() int64 {
	if s.output != nil && s.output.DeltaInputTokens != 0 {
		return s.output.DeltaInputTokens
	}
	if s.call != nil && s.call.DeltaInputTokens != 0 {
		return s.call.DeltaInputTokens
	}
	return s.thinking.DeltaInputTokens
}

func (s pairedStep) cacheRate() (float64, bool) {
	if s.output != nil && s.output.HasCacheRate {
		return s.output.CacheHitRate, true
	}
	if s.call != nil && s.call.HasCacheRate {
		return s.call.CacheHitRate, true
	}
	return s.thinking.CacheHitRate, s.thinking.HasCacheRate
}

func (s pairedStep) costUSD() float64 {
	var c float64
	if s.call != nil {
		c += s.call.CostUSD
	}
	if s.output != nil {
		c += s.output.CostUSD
	}
	if s.isThinking {
		c += s.thinking.CostUSD
	}
	return c
}

type turnSegment struct {
	id         string
	isExecRun  bool
	single     *agentproto.CodexWireTraceEntry
	steps      []pairedStep
	toolCount  int
	thinkCount int
	deltaSum   int64
	costSum    float64
	bytesSum   int
	cacheSum   float64
	cacheN     int
}

func isExecStepKind(kind string) bool {
	return kind == "reasoning" || kind == "tool_call" || kind == "tool_output"
}

func buildTurnSegments(turnKey string, entries []agentproto.CodexWireTraceEntry) []turnSegment {
	var segs []turnSegment
	var runBuf []agentproto.CodexWireTraceEntry
	runIdx := 0

	flushRun := func() {
		if len(runBuf) == 0 {
			return
		}
		runIdx++
		steps := make([]pairedStep, 0, len(runBuf))
		callIndexByID := make(map[string]int)
		var toolCount, thinkCount int
		var deltaSum int64
		var costSum float64
		var bytesSum int
		var cacheSum float64
		var cacheN int

		for _, e := range runBuf {
			ev := e
			bytesSum += ev.RawBytes
			deltaSum += ev.DeltaInputTokens
			costSum += ev.CostUSD
			if ev.HasCacheRate {
				cacheSum += ev.CacheHitRate
				cacheN++
			}
			switch ev.Kind {
			case "reasoning":
				thinkCount++
				steps = append(steps, pairedStep{
					id:         ev.ID,
					isThinking: true,
					thinking:   ev,
				})
			case "tool_call":
				toolCount++
				idx := len(steps)
				steps = append(steps, pairedStep{
					id:   ev.ID,
					call: &ev,
				})
				if ev.CallID != "" {
					callIndexByID[ev.CallID] = idx
				}
			case "tool_output":
				if ev.CallID != "" {
					if idx, ok := callIndexByID[ev.CallID]; ok && steps[idx].output == nil {
						steps[idx].output = &ev
						continue
					}
				}
				steps = append(steps, pairedStep{
					id:     ev.ID,
					output: &ev,
				})
			}
		}
		segs = append(segs, turnSegment{
			id:         fmt.Sprintf("%s-grp-%d", turnKey, runIdx),
			isExecRun:  true,
			steps:      steps,
			toolCount:  toolCount,
			thinkCount: thinkCount,
			deltaSum:   deltaSum,
			costSum:    costSum,
			bytesSum:   bytesSum,
			cacheSum:   cacheSum,
			cacheN:     cacheN,
		})
		runBuf = runBuf[:0]
	}

	for _, e := range entries {
		if e.Kind == "turn_context" {
			continue
		}
		if isExecStepKind(e.Kind) {
			runBuf = append(runBuf, e)
			continue
		}
		flushRun()
		ev := e
		segs = append(segs, turnSegment{
			id:     ev.ID,
			single: &ev,
		})
	}
	flushRun()
	return segs
}

func buildEffectiveTurns(snap agentproto.CodexWireTraceSnapshot) []agentproto.CodexWireTurnSummary {
	if len(snap.Turns) > 0 {
		return snap.Turns
	}
	if len(snap.Entries) == 0 {
		return nil
	}
	t := agentproto.CodexWireTurnSummary{
		Index:     1,
		StartedAt: snap.Entries[0].Timestamp,
		EndedAt:   snap.Entries[len(snap.Entries)-1].Timestamp,
		Entries:   snap.Entries,
	}
	for _, e := range snap.Entries {
		if t.Model == "" && e.Model != "" {
			t.Model = e.Model
		}
		switch e.Kind {
		case "developer":
			t.DeveloperCount++
		case "rpc":
			t.RPCCount++
		case "tool_call":
			t.ToolCalls++
		case "reasoning":
			t.ReasoningCount++
		case "compaction":
			t.CompactionCount++
			t.CompactionPreTok = e.CompactionPreTok
			t.CompactionPostTok = e.CompactionPostTok
		case "user":
			if t.PromptPreview == "" {
				t.PromptPreview = e.Preview
			}
		}
		if e.InputTokens > 0 {
			t.Calls++
			t.InputTokens += e.InputTokens
			t.CachedTokens += e.CachedInputTokens
			t.OutputTokens += e.OutputTokens
		}
		t.NetDeltaTokens += e.DeltaInputTokens
		if e.DeltaInputTokens > t.PeakDeltaTokens {
			t.PeakDeltaTokens = e.DeltaInputTokens
		}
		t.CostUSD += e.CostUSD
	}
	if t.InputTokens > 0 {
		t.CacheHitRate = float64(t.CachedTokens) / float64(t.InputTokens)
		t.HasCacheRate = true
	}
	return []agentproto.CodexWireTurnSummary{t}
}

func wireTurnKey(t agentproto.CodexWireTurnSummary) string {
	if t.TurnID != "" {
		return fmt.Sprintf("t-%d-%s", t.Index, t.TurnID)
	}
	return fmt.Sprintf("t-%d", t.Index)
}

func turnMatchesFilter(t agentproto.CodexWireTurnSummary, mode string) bool {
	switch mode {
	case "low_cache":
		return t.InputTokens >= 10_000 && t.HasCacheRate && t.CacheHitRate < 0.70
	case "switched":
		return t.ModelSwitched || len(t.Models) > 1
	case "dev":
		return t.DeveloperCount > 0 || t.RPCCount > 0
	case "compaction":
		return t.CompactionCount > 0
	case "spike":
		return t.PeakDeltaTokens >= spikeThreshold || t.NetDeltaTokens >= spikeThreshold
	default:
		return true
	}
}

func turnMatchesModel(t agentproto.CodexWireTurnSummary, modelFilter string) bool {
	if modelFilter == "" {
		return true
	}
	if t.Model == modelFilter {
		return true
	}
	for _, m := range t.Models {
		if m == modelFilter {
			return true
		}
	}
	return false
}

func formatUnitUSD(per1M float64) string {
	if per1M <= 0 {
		return "—"
	}
	if per1M < 0.01 {
		return fmt.Sprintf("$%.3f", per1M)
	}
	return fmt.Sprintf("$%.2f", per1M)
}

func kindStyle(kind string, p kit.Palette) (label string, tone ui.Color) {
	switch kind {
	case "developer":
		return "DEV", p.Accent
	case "rpc":
		return "RPC", p.Accent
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
	default:
		return strings.ToUpper(kind), p.Muted
	}
}

func deltaColor(delta int64, p kit.Palette) ui.Color {
	switch {
	case delta < 0:
		return p.Success
	case delta >= 30_000:
		return p.Danger
	case delta >= 12_000:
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
	case n >= 100_000_000:
		s = fmt.Sprintf("%.0fM", float64(n)/1_000_000.0)
	case n >= 1_000_000:
		s = fmt.Sprintf("%.1fM", float64(n)/1_000_000.0)
	case n >= 100_000:
		s = fmt.Sprintf("%.0fK", float64(n)/1_000.0)
	case n >= 1_000:
		s = fmt.Sprintf("%.1fK", float64(n)/1_000.0)
	default:
		s = fmt.Sprintf("%d", n)
	}
	if neg {
		return "-" + s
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
	switch {
	case n >= 1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024.0)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatUSD(v float64) string {
	if v <= 0 {
		return "$0.00"
	}
	if v < 0.01 {
		return fmt.Sprintf("$%.3f", v)
	}
	return fmt.Sprintf("$%.2f", v)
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

func formatSummaryReport(snap agentproto.CodexWireTraceSnapshot) string {
	var b strings.Builder
	diag := snap.Diagnostics
	fmt.Fprintf(&b, "# Codex Orchestration & Cost Report\n")
	if snap.ThreadID != "" {
		fmt.Fprintf(&b, "- Thread: `%s`\n", snap.ThreadID)
	}
	if snap.RolloutPath != "" {
		fmt.Fprintf(&b, "- Rollout: `%s`\n", snap.RolloutPath)
	}
	if snap.ContextWindow > 0 {
		pct := float64(snap.CurrentTokens) / float64(snap.ContextWindow) * 100.0
		fmt.Fprintf(&b, "- Context: %s / %s (%.1f%%), Compactions: %d, Turns: %d\n",
			formatTokensCompact(snap.CurrentTokens), formatTokensCompact(snap.ContextWindow), pct, snap.CompactionCount, snap.TotalTurns)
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
		b.WriteString("## All-in Single-Model Estimates (Session Models Only)\n")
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
			if len(pText) > 72 {
				pText = pText[:72] + "…"
			}
			fmt.Fprintf(&b, "| #%d | %s | %d | %s | %s | %s |\n",
				t.Index, formatModelTransition(t.Models, t.Model), t.Calls, cacheStr, cStr, pText)
		}
	}
	return b.String()
}
