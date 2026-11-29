package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"sort"
	"strings"
	"time"
)

const wireInspectorSplitPct float32 = 55.0

const wireInspectorRefreshDebounce = 300 * time.Millisecond

const wireInspectorSpikeThreshold int64 = 10_000

type wireInspectorUIState struct {
	scroll          ui.ScrollState
	filterScroll    ui.ScrollState
	filterMode      string // "" = all turns, "low_cache", "switched", "compaction", "dev", "spike"
	modelFilter     string // "" = all models, otherwise matches turn.Model or turn.Models
	sortMode        string // "" = newest, "cost" = highest cost, "low_cache" = lowest cache, "oldest" = oldest
	whatIfCollapsed bool
	expandedTurns   map[string]bool
	expandedGroups  map[string]bool
	expandedEntries map[string]bool
	loadedTurns     map[int][]agentproto.CodexWireTraceEntry
	loadingTurns    map[int]bool
	newestFirst     bool
	loading         bool
	loadedOnce      bool
	loadErr         string
	lastOffset      int64
	lastRPCSeq      uint64
	snapshot        agentproto.CodexWireTraceSnapshot
	refreshTimer    *time.Timer
	refreshPending  bool
	copiedKey       string
	copiedAt        time.Time
}

func (a *app) ensureWireInspectorUIState(sessionID string) *wireInspectorUIState {
	sv := a.agent.ensureSessionView(sessionID)
	if sv.schedUI.wireInspectorUI == nil {
		sv.schedUI.wireInspectorUI = &wireInspectorUIState{
			expandedTurns:   make(map[string]bool),
			expandedGroups:  make(map[string]bool),
			expandedEntries: make(map[string]bool),
			loadedTurns:     make(map[int][]agentproto.CodexWireTraceEntry),
			loadingTurns:    make(map[int]bool),
			newestFirst:     true,
		}
	}
	if sv.schedUI.wireInspectorUI.expandedTurns == nil {
		sv.schedUI.wireInspectorUI.expandedTurns = make(map[string]bool)
	}
	if sv.schedUI.wireInspectorUI.expandedGroups == nil {
		sv.schedUI.wireInspectorUI.expandedGroups = make(map[string]bool)
	}
	if sv.schedUI.wireInspectorUI.expandedEntries == nil {
		sv.schedUI.wireInspectorUI.expandedEntries = make(map[string]bool)
	}
	if sv.schedUI.wireInspectorUI.loadedTurns == nil {
		sv.schedUI.wireInspectorUI.loadedTurns = make(map[int][]agentproto.CodexWireTraceEntry)
	}
	if sv.schedUI.wireInspectorUI.loadingTurns == nil {
		sv.schedUI.wireInspectorUI.loadingTurns = make(map[int]bool)
	}
	return sv.schedUI.wireInspectorUI
}

// findWireInspectorBlockInWindow returns an existing blockKindWireInspector owned by sessionID in win.
func (a *app) findWireInspectorBlockInWindow(win *WorkspaceWindow, sessionID string) *UIBlock {
	if win == nil || sessionID == "" {
		return nil
	}
	wl := a.ensureLayout()
	var ids []string
	for _, layer := range win.Layers {
		collectLeafBlockIDs(layer.Layout, &ids)
	}
	for _, id := range ids {
		if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindWireInspector &&
			(blk.OwnerSessionID == sessionID || blk.SessionID == sessionID) {
			return blk
		}
	}
	return nil
}

// hasWireInspectorSurfaceInWindow reports whether win has a visible Right Panel
// whose active tab is a Wire Inspector surface for sessionID.
func (a *app) hasWireInspectorSurfaceInWindow(win *WorkspaceWindow, sessionID string) bool {
	if win == nil || sessionID == "" || a.layout == nil || a.paneMaps.rightPanels == nil {
		return false
	}
	wl := a.layout
	for _, layer := range win.Layers {
		if layer == nil || layer.Minimized {
			continue
		}
		var ids []string
		collectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			blk := wl.Blocks[id]
			if blk == nil || blk.Kind != blockKindRightPanel {
				continue
			}
			rp := a.paneMaps.rightPanels[blk.ID]
			if rp == nil || rp.activeSurfaceID == "" {
				continue
			}
			for _, s := range rp.surfaces {
				if s.ID != rp.activeSurfaceID || s.Kind != rpKindWire || s.SubBlockID == "" {
					continue
				}
				if subBlk := wl.Blocks[s.SubBlockID]; subBlk != nil &&
					(subBlk.OwnerSessionID == sessionID || subBlk.SessionID == sessionID) {
					return true
				}
			}
		}
	}
	return false
}

// isWireInspectorOpenForSession reports whether any open window currently hosts a wire inspector pane for sessionID.
func (a *app) isWireInspectorOpenForSession(sessionID string) bool {
	if strings.TrimSpace(sessionID) == "" || a.layout == nil {
		return false
	}
	for _, win := range a.layout.Windows {
		if a.findWireInspectorBlockInWindow(win, sessionID) != nil || a.hasWireInspectorSurfaceInWindow(win, sessionID) {
			return true
		}
	}
	return false
}

func (a *app) closeWireInspectorBlock(blk *UIBlock) {
	if blk == nil || blk.Kind != blockKindWireInspector {
		return
	}
	sessID := blk.OwnerSessionID
	if sessID == "" {
		sessID = blk.SessionID
	}
	if sessID == "" {
		return
	}
	if sv := a.agent.sessions[sessID]; sv != nil && sv.schedUI.wireInspectorUI != nil {
		if sv.schedUI.wireInspectorUI.refreshTimer != nil {
			sv.schedUI.wireInspectorUI.refreshTimer.Stop()
			sv.schedUI.wireInspectorUI.refreshTimer = nil
		}
		sv.schedUI.wireInspectorUI.refreshPending = false
	}
}

func isWireInspectorRefreshEvent(evType string) bool {
	switch evType {
	case "turn_started", "turn_completed", "item_started", "item_completed",
		"token_usage", "thread_compacted", "thread_compacting", "status", "error":
		return true
	default:
		return false
	}
}

// isContextPopoverOpenForSession reports whether any chat pane hosting sessionID currently has the context popover open.
func (a *app) isContextPopoverOpenForSession(sessionID string) bool {
	if strings.TrimSpace(sessionID) == "" || a.layout == nil || a.agent.panes == nil {
		return false
	}
	for _, blk := range a.layout.Blocks {
		if blk != nil && blk.Kind == blockKindAgentChat && blk.SessionID == sessionID {
			if pv := a.agent.panes[blk.ID]; pv != nil && pv.reqDeck.contextPopoverOpen {
				return true
			}
		}
	}
	return false
}

func supportsWireInspector(engine string) bool {
	return engine == agentproto.EngineCodex || engine == agentproto.EngineAntigravity
}

// maybeScheduleWireInspectorRefresh triggers a debounced incremental trace pull ONLY when
// a Wire Inspector split pane or Context Window popover is actively open for sessionID (strict zero-cost when closed).
func (a *app) maybeScheduleWireInspectorRefresh(sessionID, eventType string) {
	if sessionID == "" || !isWireInspectorRefreshEvent(eventType) {
		return
	}
	if !a.isWireInspectorOpenForSession(sessionID) && !a.isContextPopoverOpenForSession(sessionID) {
		return
	}
	sess, ok := a.agentFindSession(sessionID)
	if !ok || !supportsWireInspector(sess.EffectiveEngine()) {
		return
	}
	st := a.ensureWireInspectorUIState(sessionID)
	if !a.winLifecycle.runtimeReady {
		a.fetchCodexWireTrace(sessionID, false)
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
	st.refreshTimer = time.AfterFunc(wireInspectorRefreshDebounce, func() {
		mygo.RunOnMain(func() {
			sv := a.agent.sessions[sid]
			if sv == nil || sv.schedUI.wireInspectorUI == nil {
				return
			}
			sv.schedUI.wireInspectorUI.refreshPending = false
			sv.schedUI.wireInspectorUI.refreshTimer = nil
			if !a.isWireInspectorOpenForSession(sid) && !a.isContextPopoverOpenForSession(sid) {
				return
			}
			a.fetchCodexWireTrace(sid, false)
		})
	})
}

func (a *app) fetchCodexWireTrace(sessionID string, forceFull bool) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	st := a.ensureWireInspectorUIState(sessionID)
	if st.loading {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if !a.hasControlBackendFor(ownerSID) {
		return
	}

	afterOffset := st.lastOffset
	if forceFull || !st.loadedOnce {
		afterOffset = 0
	}
	st.loading = true
	st.loadErr = ""
	gen := a.serverGenFor(ownerSID)

	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var res agentproto.CodexWireTraceSnapshot
		_, err := a.callAgentRPC(ctx, ownerSID, "agent.session.wire_trace", map[string]any{
			"session_id":   sessionID,
			"after_offset": afterOffset,
			"limit":        250,
		}, &res)
		finish := func() {
			cur := a.ensureWireInspectorUIState(sessionID)
			cur.loading = false
			if a.serverGenFor(ownerSID) != gen {
				return
			}
			if err != nil {
				cur.loadErr = err.Error()
				cur.loadedOnce = true
				a.invalidateAllWindows()
				return
			}
			if res.Unchanged && res.RPCSeq != cur.lastRPCSeq && afterOffset > 0 {
				cur.lastRPCSeq = res.RPCSeq
				a.fetchCodexWireTrace(sessionID, true)
				return
			}
			if res.Unchanged && res.RPCSeq == cur.lastRPCSeq && cur.loadedOnce && !forceFull {
				return
			}
			cur.loadedOnce = true
			cur.loadErr = ""
			cur.lastOffset = res.FileOffset
			cur.lastRPCSeq = res.RPCSeq
			cur.snapshot = res
			if forceFull {
				clear(cur.loadedTurns)
			} else if len(res.Turns) > 0 {
				delete(cur.loadedTurns, res.Turns[len(res.Turns)-1].Index)
			}
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(finish)
		} else {
			finish()
		}
	}
	a.runAgentRPC(run)
}

func (a *app) fetchCodexWireTraceTurn(sessionID string, turnIndex int) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	st := a.ensureWireInspectorUIState(sessionID)
	if st.loadingTurns[turnIndex] {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if !a.hasControlBackendFor(ownerSID) {
		return
	}
	st.loadingTurns[turnIndex] = true
	gen := a.serverGenFor(ownerSID)
	a.invalidateAllWindows()

	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var res agentproto.CodexWireTurnDetailResult
		_, err := a.callAgentRPC(ctx, ownerSID, "agent.session.wire_trace_turn", map[string]any{
			"session_id": sessionID,
			"turn_index": turnIndex,
		}, &res)
		finish := func() {
			cur := a.ensureWireInspectorUIState(sessionID)
			delete(cur.loadingTurns, turnIndex)
			if a.serverGenFor(ownerSID) != gen {
				return
			}
			if err == nil {
				cur.loadedTurns[turnIndex] = res.Entries
			}
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(finish)
		} else {
			finish()
		}
	}
	a.runAgentRPC(run)
}

// --- Turn & Chronological Execution-Group Folding Helpers ---

type wirePairedStep struct {
	id         string
	isThinking bool
	thinking   agentproto.CodexWireTraceEntry
	call       *agentproto.CodexWireTraceEntry
	output     *agentproto.CodexWireTraceEntry
}

func (s wirePairedStep) deltaTokens() int64 {
	if s.output != nil && s.output.DeltaInputTokens != 0 {
		return s.output.DeltaInputTokens
	}
	if s.call != nil && s.call.DeltaInputTokens != 0 {
		return s.call.DeltaInputTokens
	}
	return s.thinking.DeltaInputTokens
}

func (s wirePairedStep) cacheRate() (float64, bool) {
	if s.output != nil && s.output.HasCacheRate {
		return s.output.CacheHitRate, true
	}
	if s.call != nil && s.call.HasCacheRate {
		return s.call.CacheHitRate, true
	}
	return s.thinking.CacheHitRate, s.thinking.HasCacheRate
}

func (s wirePairedStep) costUSD() float64 {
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

type wireTurnSegment struct {
	id         string
	isExecRun  bool
	single     *agentproto.CodexWireTraceEntry
	steps      []wirePairedStep
	toolCount  int
	thinkCount int
	deltaSum   int64
	costSum    float64
	bytesSum   int
	cacheSum   float64
	cacheN     int
}

func isWireExecStepKind(kind string) bool {
	return kind == "reasoning" || kind == "tool_call" || kind == "tool_output"
}

func buildWireTurnSegments(turnKey string, entries []agentproto.CodexWireTraceEntry) []wireTurnSegment {
	var segs []wireTurnSegment
	var runBuf []agentproto.CodexWireTraceEntry
	runIdx := 0

	flushRun := func() {
		if len(runBuf) == 0 {
			return
		}
		runIdx++
		steps := make([]wirePairedStep, 0, len(runBuf))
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
				steps = append(steps, wirePairedStep{
					id:         ev.ID,
					isThinking: true,
					thinking:   ev,
				})
			case "tool_call":
				toolCount++
				idx := len(steps)
				steps = append(steps, wirePairedStep{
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
				steps = append(steps, wirePairedStep{
					id:     ev.ID,
					output: &ev,
				})
			}
		}
		segs = append(segs, wireTurnSegment{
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
		if isWireExecStepKind(e.Kind) {
			runBuf = append(runBuf, e)
			continue
		}
		flushRun()
		ev := e
		segs = append(segs, wireTurnSegment{
			id:     ev.ID,
			single: &ev,
		})
	}
	flushRun()
	return segs
}

func buildEffectiveWireTurns(snap agentproto.CodexWireTraceSnapshot) []agentproto.CodexWireTurnSummary {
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

func wireTurnMatchesFilter(t agentproto.CodexWireTurnSummary, mode string) bool {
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
		return t.PeakDeltaTokens >= wireInspectorSpikeThreshold || t.NetDeltaTokens >= wireInspectorSpikeThreshold
	default:
		return true
	}
}

func wireTurnMatchesModel(t agentproto.CodexWireTurnSummary, modelFilter string) bool {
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

func formatWireUnitUSD(per1M float64) string {
	if per1M <= 0 {
		return "—"
	}
	if per1M < 0.01 {
		return fmt.Sprintf("$%.3f", per1M)
	}
	return fmt.Sprintf("$%.2f", per1M)
}

func wireInspectorKindStyle(kind string, p kit.Palette) (label string, tone ui.Color) {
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

func wireInspectorCacheColor(rate float64, p kit.Palette) ui.Color {
	switch {
	case rate >= 0.80:
		return p.Success
	case rate >= 0.40:
		return p.Warning
	default:
		return p.Danger
	}
}

func wireInspectorDeltaColor(delta int64, p kit.Palette) ui.Color {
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

func formatWireTokensCompact(n int64) string {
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

func formatWireModelTransition(models []string, fallback string) string {
	if len(models) == 0 {
		return formatWireModelShort(fallback)
	}
	first := formatWireModelShort(models[0])
	if len(models) == 1 {
		return first
	}
	last := formatWireModelShort(models[len(models)-1])
	if first == last {
		return first
	}
	// Strip shared dash-delimited prefix (e.g. "gpt-6.2-astra" + "gpt-6.2-sol" -> "gpt-6.2-astra → sol")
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

func formatWireDeltaSigned(n int64) string {
	if n > 0 {
		return "+" + formatWireTokensCompact(n)
	}
	return formatWireTokensCompact(n)
}

func formatWireBytesCompact(n int) string {
	switch {
	case n >= 1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024.0)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// formatWireUSD formats USD values with uniform 2-decimal alignment for >= $0.01
// so numeric columns line up cleanly vertically without $1.000 vs $1.70 jitter.
func formatWireUSD(v float64) string {
	if v <= 0 {
		return "$0.00"
	}
	if v < 0.01 {
		return fmt.Sprintf("$%.3f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

func formatWireOptionalUSD(v float64, costSource string) (string, bool) {
	if v <= 0 && (costSource == "" || costSource == "unpriced") {
		return "—", false
	}
	return formatWireUSD(v), true
}

func formatWireShortTime(ts string, withSeconds bool) string {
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

func formatWireModelShort(model string) string {
	m := strings.TrimSpace(model)
	if idx := strings.LastIndex(m, "/"); idx >= 0 && idx+1 < len(m) {
		return m[idx+1:]
	}
	return m
}

func formatWireInspectorSummaryReport(snap agentproto.CodexWireTraceSnapshot) string {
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
			formatWireTokensCompact(snap.CurrentTokens), formatWireTokensCompact(snap.ContextWindow), pct, snap.CompactionCount, snap.TotalTurns)
	}
	if diag.AllUnpriced {
		fmt.Fprintf(&b, "- Actual Cost: Unpriced\n")
	} else if diag.HasUnpricedModels {
		fmt.Fprintf(&b, "- Actual Cost (priced portion, %.0f%% of tokens): %s (Cache Saved: %s)\n",
			diag.PricedTokenShare*100.0, formatWireUSD(snap.TotalCostUSD), formatWireUSD(snap.TotalCacheSaved))
	} else {
		fmt.Fprintf(&b, "- Actual Cost: %s (Cache Saved: %s)\n", formatWireUSD(snap.TotalCostUSD), formatWireUSD(snap.TotalCacheSaved))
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
			costStr, _ := formatWireOptionalUSD(ms.CostUSD, ms.CostSource)
			savedStr := "—"
			if ms.CacheSavingsUSD > 0 {
				savedStr = formatWireUSD(ms.CacheSavingsUSD)
			}
			fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | %.1f%% | %s | %s |\n",
				ms.Model, ms.Calls,
				formatWireTokensCompact(ms.UncachedInputTokens),
				formatWireTokensCompact(ms.CachedInputTokens),
				formatWireTokensCompact(ms.OutputTokens),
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
					vs = fmt.Sprintf("Mix saves %s (%.1f%%)", formatWireUSD(est.DeltaUSD), est.DeltaPct)
				} else if est.DeltaUSD < -0.005 {
					vs = fmt.Sprintf("Single cheaper by %s (%.1f%%)", formatWireUSD(-est.DeltaUSD), -est.DeltaPct)
				} else {
					vs = "Same"
				}
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n",
				est.Model, formatWireUSD(est.EstCostUSD), formatWireUnitUSD(est.CostPer1MTokens), formatWireUSD(est.EstCacheSavedUSD), vs)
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
			cStr, _ := formatWireOptionalUSD(t.CostUSD, t.CostSource)
			cacheStr := "—"
			if t.HasCacheRate {
				cacheStr = fmt.Sprintf("%.0f%%", t.CacheHitRate*100.0)
			}
			pText := strings.ReplaceAll(strings.TrimSpace(t.PromptPreview), "|", "\\|")
			if len(pText) > 72 {
				pText = pText[:72] + "…"
			}
			fmt.Fprintf(&b, "| #%d | %s | %d | %s | %s | %s |\n",
				t.Index, formatWireModelTransition(t.Models, t.Model), t.Calls, cacheStr, cStr, pText)
		}
	}
	return b.String()
}
