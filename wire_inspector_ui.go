package main

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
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
	loadedTurns     map[int][]agentsvc.CodexWireTraceEntry
	loadingTurns    map[int]bool
	newestFirst     bool
	loading         bool
	loadedOnce      bool
	loadErr         string
	lastOffset      int64
	lastRPCSeq      uint64
	snapshot        agentsvc.CodexWireTraceSnapshot
	refreshTimer    *time.Timer
	refreshPending  bool
	copiedKey       string
	copiedAt        time.Time
}

func (a *app) ensureWireInspectorUIState(sessionID string) *wireInspectorUIState {
	sv := a.agent.ensureSessionView(sessionID)
	if sv.wireInspectorUI == nil {
		sv.wireInspectorUI = &wireInspectorUIState{
			expandedTurns:   make(map[string]bool),
			expandedGroups:  make(map[string]bool),
			expandedEntries: make(map[string]bool),
			loadedTurns:     make(map[int][]agentsvc.CodexWireTraceEntry),
			loadingTurns:    make(map[int]bool),
			newestFirst:     true,
		}
	}
	if sv.wireInspectorUI.expandedTurns == nil {
		sv.wireInspectorUI.expandedTurns = make(map[string]bool)
	}
	if sv.wireInspectorUI.expandedGroups == nil {
		sv.wireInspectorUI.expandedGroups = make(map[string]bool)
	}
	if sv.wireInspectorUI.expandedEntries == nil {
		sv.wireInspectorUI.expandedEntries = make(map[string]bool)
	}
	if sv.wireInspectorUI.loadedTurns == nil {
		sv.wireInspectorUI.loadedTurns = make(map[int][]agentsvc.CodexWireTraceEntry)
	}
	if sv.wireInspectorUI.loadingTurns == nil {
		sv.wireInspectorUI.loadingTurns = make(map[int]bool)
	}
	return sv.wireInspectorUI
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
	if win == nil || sessionID == "" || a.layout == nil || a.rightPanels == nil {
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
			rp := a.rightPanels[blk.ID]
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

// toggleWireInspectorSplit opens or closes the Codex Wire Inspector companion split pane beside chatBlockID.
func (a *app) toggleWireInspectorSplit(chatBlockID, sessionID string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if chatBlockID != "" {
		for _, w := range wl.Windows {
			var wIDs []string
			for _, l := range w.Layers {
				collectLeafBlockIDs(l.Layout, &wIDs)
			}
			for _, id := range wIDs {
				if id == chatBlockID {
					win = w
					break
				}
			}
		}
	}
	if win != nil {
		if existing := a.findWireInspectorBlockInWindow(win, sessionID); existing != nil {
			a.closeWireInspectorBlock(existing)
			wl.closeBlock(existing.ID)
			a.syncAgentAttachments()
			a.recordWorkspaceNav()
			a.invalidateAllWindows()
			return
		}
	}
	a.ensureWireInspectorSplitOpen(chatBlockID, sessionID)
}

// ensureWireInspectorSplitOpen opens a blockKindWireInspector beside chatBlockID and triggers an immediate load.
func (a *app) ensureWireInspectorSplitOpen(chatBlockID, sessionID string) string {
	if strings.TrimSpace(sessionID) == "" {
		return ""
	}
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if chatBlockID != "" {
		for _, w := range wl.Windows {
			var wIDs []string
			for _, l := range w.Layers {
				collectLeafBlockIDs(l.Layout, &wIDs)
			}
			for _, id := range wIDs {
				if id == chatBlockID {
					win = w
					break
				}
			}
		}
	}
	if win == nil {
		return ""
	}
	if existing := a.findWireInspectorBlockInWindow(win, sessionID); existing != nil {
		win.FocusedBlockID = existing.ID
		a.fetchCodexWireTrace(sessionID, false)
		a.invalidateAllWindows()
		return existing.ID
	}
	targetChatID := chatBlockID
	if targetChatID == "" {
		var ids []string
		for _, layer := range win.Layers {
			collectLeafBlockIDs(layer.Layout, &ids)
		}
		for _, id := range ids {
			if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindAgentChat && blk.SessionID == sessionID {
				targetChatID = blk.ID
				break
			}
		}
	}
	if targetChatID == "" {
		return ""
	}
	newID := wl.splitBlockSideWithPercent(targetChatID, "right", blockKindWireInspector, wireInspectorSplitPct)
	if newID == "" {
		return ""
	}
	if newBlk := wl.Blocks[newID]; newBlk != nil {
		newBlk.Companion = true
		newBlk.SessionID = sessionID
		newBlk.OwnerSessionID = sessionID
		newBlk.OwnerChatBlockID = targetChatID
		if chatBlk := wl.Blocks[targetChatID]; chatBlk != nil {
			newBlk.ServerID = chatBlk.ServerID
			newBlk.ProjectID = chatBlk.ProjectID
		}
	}
	a.fetchCodexWireTrace(sessionID, true)
	a.invalidateAllWindows()
	return newID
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
	if sv := a.agent.sessions[sessID]; sv != nil && sv.wireInspectorUI != nil {
		if sv.wireInspectorUI.refreshTimer != nil {
			sv.wireInspectorUI.refreshTimer.Stop()
			sv.wireInspectorUI.refreshTimer = nil
		}
		sv.wireInspectorUI.refreshPending = false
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
			if pv := a.agent.panes[blk.ID]; pv != nil && pv.contextPopoverOpen {
				return true
			}
		}
	}
	return false
}

func supportsWireInspector(engine string) bool {
	return engine == agentsvc.EngineCodex || engine == agentsvc.EngineAntigravity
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
	if !a.runtimeReady {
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
			if sv == nil || sv.wireInspectorUI == nil {
				return
			}
			sv.wireInspectorUI.refreshPending = false
			sv.wireInspectorUI.refreshTimer = nil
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
	localSvc := a.agent.localSvc
	useLocal := a.serverClientFor(ownerSID) == nil
	if useLocal && !(ownerSID == localServerID && localSvc != nil) {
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
		var res agentsvc.CodexWireTraceSnapshot
		var err error
		if useLocal {
			res, err = localSvc.LoadCodexWireTrace(ctx, sessionID, afterOffset, 250)
		} else {
			_, err = a.callAgentRPC(ctx, ownerSID, "agent.session.wire_trace", map[string]any{
				"session_id":   sessionID,
				"after_offset": afterOffset,
				"limit":        250,
			}, &res)
		}
		finish := func() {
			cur := a.ensureWireInspectorUIState(sessionID)
			cur.loading = false
			if !useLocal && a.serverGenFor(ownerSID) != gen {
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
		if a.runtimeReady {
			mygo.RunOnMain(finish)
		} else {
			finish()
		}
	}
	if a.runtimeReady {
		go run()
	} else {
		run()
	}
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
	localSvc := a.agent.localSvc
	useLocal := a.serverClientFor(ownerSID) == nil
	if useLocal && !(ownerSID == localServerID && localSvc != nil) {
		return
	}
	st.loadingTurns[turnIndex] = true
	gen := a.serverGenFor(ownerSID)
	a.invalidateAllWindows()

	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var res agentsvc.CodexWireTurnDetailResult
		var err error
		if useLocal {
			res, err = localSvc.LoadCodexWireTraceTurn(ctx, sessionID, turnIndex)
		} else {
			_, err = a.callAgentRPC(ctx, ownerSID, "agent.session.wire_trace_turn", map[string]any{
				"session_id": sessionID,
				"turn_index": turnIndex,
			}, &res)
		}
		finish := func() {
			cur := a.ensureWireInspectorUIState(sessionID)
			delete(cur.loadingTurns, turnIndex)
			if !useLocal && a.serverGenFor(ownerSID) != gen {
				return
			}
			if err == nil {
				cur.loadedTurns[turnIndex] = res.Entries
			}
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
			mygo.RunOnMain(finish)
		} else {
			finish()
		}
	}
	if a.runtimeReady {
		go run()
	} else {
		run()
	}
}

// --- Turn & Chronological Execution-Group Folding Helpers ---

type wirePairedStep struct {
	id         string
	isThinking bool
	thinking   agentsvc.CodexWireTraceEntry
	call       *agentsvc.CodexWireTraceEntry
	output     *agentsvc.CodexWireTraceEntry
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
	single     *agentsvc.CodexWireTraceEntry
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

func buildWireTurnSegments(turnKey string, entries []agentsvc.CodexWireTraceEntry) []wireTurnSegment {
	var segs []wireTurnSegment
	var runBuf []agentsvc.CodexWireTraceEntry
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

func buildEffectiveWireTurns(snap agentsvc.CodexWireTraceSnapshot) []agentsvc.CodexWireTurnSummary {
	if len(snap.Turns) > 0 {
		return snap.Turns
	}
	if len(snap.Entries) == 0 {
		return nil
	}
	t := agentsvc.CodexWireTurnSummary{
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
	return []agentsvc.CodexWireTurnSummary{t}
}

func wireTurnKey(t agentsvc.CodexWireTurnSummary) string {
	if t.TurnID != "" {
		return fmt.Sprintf("t-%d-%s", t.Index, t.TurnID)
	}
	return fmt.Sprintf("t-%d", t.Index)
}

func wireTurnMatchesFilter(t agentsvc.CodexWireTurnSummary, mode string) bool {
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

func wireTurnMatchesModel(t agentsvc.CodexWireTurnSummary, modelFilter string) bool {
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

func wireInspectorKindStyle(kind string, p uiPalette) (label string, tone ui.Color) {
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

func wireInspectorCacheColor(rate float64, p uiPalette) ui.Color {
	switch {
	case rate >= 0.80:
		return p.Success
	case rate >= 0.40:
		return p.Warning
	default:
		return p.Danger
	}
}

func wireInspectorDeltaColor(delta int64, p uiPalette) ui.Color {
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

func formatWireInspectorSummaryReport(snap agentsvc.CodexWireTraceSnapshot) string {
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
		ranked := append([]agentsvc.CodexWireTurnSummary(nil), snap.Turns...)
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

// renderWireInspectorBlock renders the restrained, high-craft macOS Codex Wire Inspector split pane.
func (a *app) renderWireInspectorBlock(
	c *ui.Context, t *ui.Theme, p uiPalette, _ UIMetrics, blk *UIBlock, fadeContent bool, paneW float32,
) {
	tx := a.tx(c)
	sessID := blk.OwnerSessionID
	if sessID == "" {
		sessID = blk.SessionID
	}
	sess, hasSess := a.agentFindSession(sessID)
	if !hasSess || !supportsWireInspector(sess.EffectiveEngine()) {
		ui.Column(c.Key("wire-empty-noncodex-"+blk.ID)).Fill().Center().Padding(24).Children(func() {
			ui.Text(c, tx.WireInspectorEmptyCodexOnly()).FontSize(12.5).TextColor(p.Muted)
		})
		return
	}

	st := a.ensureWireInspectorUIState(sessID)
	if !st.loadedOnce && !st.loading {
		a.fetchCodexWireTrace(sessID, true)
	}
	snap := st.snapshot
	turns := buildEffectiveWireTurns(snap)
	mono := a.monoFontFamily()
	dark := t != nil && t.Dark
	hairline := p.Border.Alpha(0.75)
	if !dark {
		hairline = p.Text.Alpha(0.085)
	}

	root := ui.Column(c.Key("wire-root-" + blk.ID)).Fill().MinHeight(0).MinWidth(0)
	if fadeContent {
		root.Opacity(0.75)
	}
	root.Children(func() {
		// 1. Unified Telemetry Surface (KPI strip + Context progress bar + Per-Model Breakdown)
		ui.Column(c.Key("wire-hdr-"+blk.ID)).FillWidth().Padding(10, 14, 0, 14).Gap(10).Shrink(0).Children(func() {
			a.renderWireInspectorTelemetryCard(c, dark, p, hairline, tx, blk, st, snap, sessID, mono, paneW)

			// 2. Clean macOS Underline Filter Tabs + Collapse All
			a.renderWireInspectorFilterTabs(c, p, tx, blk, st, turns)
		})

		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(hairline)

		// 3. Flat Hairline-Divided Turn Stream (with elevated expanded Turn cards & vertical timeline)
		a.renderWireInspectorTurnStream(c, dark, p, hairline, tx, blk, st, turns, mono, paneW)
	})
}

func (a *app) renderWireInspectorTelemetryCard(
	c *ui.Context, dark bool, p uiPalette, hairline ui.Color, tx locales.Messages,
	blk *UIBlock, st *wireInspectorUIState, snap agentsvc.CodexWireTraceSnapshot,
	sessID, mono string, paneW float32,
) {
	compact := paneW > 0 && paneW < 470
	cardBg := p.SurfaceRaised
	cardBorder := hairline
	if dark {
		cardBorder = p.Border
	}

	var totCalls int
	var totIn, totUncached, totCached, totOut int64
	for _, ms := range snap.ModelStats {
		totCalls += ms.Calls
		totIn += ms.InputTokens
		totUncached += ms.UncachedInputTokens
		totCached += ms.CachedInputTokens
		totOut += ms.OutputTokens
	}
	totCacheRate := 0.0
	hasTotCache := totIn > 0
	if hasTotCache {
		totCacheRate = float64(totCached) / float64(totIn)
	}

	diag := snap.Diagnostics
	// Fallback derivation for test snapshots that seed ModelStats without Diagnostics.
	if len(snap.ModelStats) > 0 && diag.PricedTokenShare == 0 && !diag.AllUnpriced && !diag.HasUnpricedModels {
		var pTok, aTok int64
		for _, ms := range snap.ModelStats {
			tok := ms.InputTokens + ms.OutputTokens
			aTok += tok
			if ms.CostUSD > 0 || (ms.CostSource != "" && ms.CostSource != "unpriced") {
				pTok += tok
			} else {
				diag.HasUnpricedModels = true
			}
		}
		if aTok > 0 {
			diag.PricedTokenShare = float64(pTok) / float64(aTok)
			if pTok == 0 {
				diag.AllUnpriced = true
			}
		}
	}

	ui.Column(c.Key("wire-telemetry-card-"+blk.ID)).FillWidth().Radius(10).
		Background(cardBg).Border(0.5, cardBorder).Children(func() {
		// A. Utility Top Strip (Thread ID + Diagnostic Signals on left; sort + copy + refresh on right)
		ui.Row(c.Key("wire-util-row-"+blk.ID)).FillWidth().Padding(6, 12, 5, 12).Gap(6).AlignItems(ui.Center).Children(func() {
			threadLabel := snap.ThreadID
			if len(threadLabel) > 8 {
				threadLabel = threadLabel[:8]
			}
			if threadLabel == "" {
				threadLabel = "codex"
			}
			tidBtn := ui.ButtonBase(c.Key("wire-tid-"+blk.ID)).Height(20).Padding(0, 5).Radius(4).Center().Shrink(0).
				Label(threadLabel)
			if snap.RolloutPath != "" {
				tidBtn.Tooltip(snap.RolloutPath)
			}
			if tidBtn.Pressed() {
				tidBtn.Background(p.Pressed)
			} else if tidBtn.Hovered() {
				tidBtn.Background(p.Hover)
			}
			tidBtn.Children(func() {
				ui.Text(c, threadLabel).Font(mono).FontSize(10.5).TextColor(p.Text.Alpha(0.50)).SingleLine()
			})
			tidBtn.OnClick(func() {
				copyVal := snap.RolloutPath
				if copyVal == "" {
					copyVal = snap.ThreadID
				}
				if copyVal != "" {
					c.Services().WriteClipboard(copyVal)
					a.queueToast("info", tx.WireInspectorCopied(), filepath.Base(copyVal))
				}
			})

			if snap.CompactionCount > 0 {
				cmpBtn := ui.ButtonBase(c.Key("wire-badge-cmp-"+blk.ID)).Padding(1, 6).Radius(4).Background(p.Danger.Alpha(0.10)).Shrink(0).
					Label(tx.WireInspectorCompactionsFmt(fmt.Sprintf("%d", snap.CompactionCount)))
				cmpBtn.Children(func() {
					ui.Text(c, tx.WireInspectorCompactionsFmt(fmt.Sprintf("%d", snap.CompactionCount))).
						FontSize(10).FontWeight(600).TextColor(p.Danger).SingleLine()
				})
				cmpBtn.OnClick(func() {
					if st.filterMode == "compaction" {
						st.filterMode = ""
					} else {
						st.filterMode = "compaction"
					}
					c.Services().Invalidate()
				})
			}

			if !compact && diag.ModelSwitchCount > 0 {
				swTone := p.Info
				if diag.SwitchCacheDrops > 0 {
					swTone = p.Warning
				}
				swLbl := tx.WireInspectorSwitchesFmt(fmt.Sprintf("%d", diag.ModelSwitchCount))
				swBtn := ui.ButtonBase(c.Key("wire-badge-sw-"+blk.ID)).Padding(1, 6).Radius(4).Background(swTone.Alpha(0.10)).Shrink(0).
					Label(swLbl)
				if diag.SwitchCacheDrops > 0 {
					swBtn.Tooltip(fmt.Sprintf("%s (%d <50%% cache)", swLbl, diag.SwitchCacheDrops))
				}
				swBtn.Children(func() {
					ui.Text(c, swLbl).FontSize(10).FontWeight(600).TextColor(swTone).SingleLine()
				})
				swBtn.OnClick(func() {
					if st.filterMode == "switched" {
						st.filterMode = ""
					} else {
						st.filterMode = "switched"
					}
					c.Services().Invalidate()
				})
			}

			if !compact && diag.LowCacheTurnCount > 0 {
				lcLbl := tx.WireInspectorLowCacheFmt(fmt.Sprintf("%d", diag.LowCacheTurnCount))
				lcBtn := ui.ButtonBase(c.Key("wire-badge-lc-"+blk.ID)).Padding(1, 6).Radius(4).Background(p.Warning.Alpha(0.12)).Shrink(0).
					Label(lcLbl)
				lcBtn.Children(func() {
					ui.Text(c, lcLbl).FontSize(10).FontWeight(600).TextColor(p.Warning).SingleLine()
				})
				lcBtn.OnClick(func() {
					if st.filterMode == "low_cache" {
						st.filterMode = ""
					} else {
						st.filterMode = "low_cache"
					}
					c.Services().Invalidate()
				})
			}

			ui.Box(c).Grow(1).MinWidth(0)

			// Quiet borderless ghost toolbar actions
			ui.Row(c.Key("wire-hdr-actions-"+blk.ID)).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
				sortMode := st.sortMode
				if sortMode == "" && !st.newestFirst {
					sortMode = "oldest"
				}
				var sortGlyph, sortLbl string
				switch sortMode {
				case "cost":
					sortGlyph, sortLbl = "$", tx.WireInspectorSortCost()
				case "low_cache":
					sortGlyph, sortLbl = "%", tx.WireInspectorSortLowCache()
				case "oldest":
					sortGlyph, sortLbl = "↑", tx.WireInspectorSortOldest()
				default:
					sortGlyph, sortLbl = "↓", tx.WireInspectorSortNewest()
				}
				sortBtn := ui.ButtonBase(c.Key("wire-order-"+blk.ID)).Height(22).Padding(0, 6).Radius(5).Center().Shrink(0).
					Label(sortLbl).Tooltip(sortLbl)
				sortTone := p.Text.Alpha(0.50)
				if sortMode == "cost" || sortMode == "low_cache" {
					sortTone = p.Accent
				}
				if sortBtn.Pressed() {
					sortBtn.Background(p.Pressed)
					sortTone = p.Text
				} else if sortBtn.Hovered() {
					sortBtn.Background(p.Hover)
					sortTone = p.Text
				}
				sortBtn.Children(func() {
					ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
						ui.Text(c, sortGlyph).Font(mono).FontSize(10.5).FontWeight(600).TextColor(sortTone).SingleLine()
						ui.Text(c, sortLbl).FontSize(10.5).FontWeight(500).TextColor(sortTone).SingleLine()
					})
				})
				sortBtn.OnClick(func() {
					switch sortMode {
					case "", "newest":
						st.sortMode = "cost"
						st.newestFirst = true
					case "cost":
						st.sortMode = "low_cache"
						st.newestFirst = true
					case "low_cache":
						st.sortMode = "oldest"
						st.newestFirst = false
					default:
						st.sortMode = ""
						st.newestFirst = true
					}
					c.Services().Invalidate()
				})

				copySumBtn := ui.ButtonBase(c.Key("wire-copy-summary-"+blk.ID)).Size(22, 22).Radius(5).Center().Shrink(0).
					Label(tx.WireInspectorCopySummary()).Tooltip(tx.WireInspectorCopySummary())
				copyTone := p.Text.Alpha(0.46)
				if copySumBtn.Pressed() {
					copySumBtn.Background(p.Pressed)
					copyTone = p.Text
				} else if copySumBtn.Hovered() {
					copySumBtn.Background(p.Hover)
					copyTone = p.Text
				}
				copySumBtn.Children(func() {
					copyIcon.standardView(c, copyTone)
				})
				copySumBtn.OnClick(func() {
					c.Services().WriteClipboard(formatWireInspectorSummaryReport(snap))
					a.queueToast("info", tx.WireInspectorSummaryCopied(), "")
				})

				refBtn := ui.ButtonBase(c.Key("wire-refresh-"+blk.ID)).Size(22, 22).Radius(5).Center().Shrink(0).
					Label(tx.WireInspectorRefresh()).Tooltip(tx.WireInspectorRefresh())
				refTone := p.Text.Alpha(0.46)
				if refBtn.Pressed() {
					refBtn.Background(p.Pressed)
					refTone = p.Text
				} else if refBtn.Hovered() {
					refBtn.Background(p.Hover)
					refTone = p.Text
				}
				refBtn.Children(func() {
					refreshIcon.standardView(c, refTone)
				})
				refBtn.OnClick(func() {
					a.fetchCodexWireTrace(sessID, true)
				})
			})
		})

		ui.Box(c).FillWidth().Height(0.5).Background(hairline)

		// B. Balanced 3-Column Hero KPI Strip (Zero truncation at any split width!)
		ui.Column(c.Key("wire-kpi-sec-"+blk.ID)).FillWidth().Padding(9, 13, 9, 13).Gap(8).Children(func() {
			ui.Row(c.Key("wire-kpi-row-"+blk.ID)).FillWidth().AlignItems(ui.Start).Gap(12).Children(func() {
				// KPI 1: Cost + Saved / Pricing Coverage
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					if diag.HasUnpricedModels && !diag.AllUnpriced {
						covPct := int(math.Round(diag.PricedTokenShare * 100.0))
						ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx.WireInspectorColCost()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.48)).SingleLine()
							ui.Text(c, "· "+tx.WireInspectorUnpricedCoverageFmt(fmt.Sprintf("%d", covPct))).
								FontSize(9.5).FontWeight(500).TextColor(p.Warning).SingleLine().Ellipsis("…")
						})
					} else {
						ui.Text(c, tx.WireInspectorColCost()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.48)).SingleLine()
					}
					if len(snap.ModelStats) == 0 || diag.AllUnpriced {
						ui.Text(c, "—").Font(mono).FontSize(15).FontFeatures("tnum").FontWeight(600).TextColor(p.Text.Alpha(0.35)).SingleLine()
						if diag.AllUnpriced {
							ui.Text(c, tx.WireInspectorUnpricedAll()).FontSize(10).TextColor(p.Text.Alpha(0.46)).SingleLine()
						}
					} else {
						ui.Text(c, formatWireUSD(snap.TotalCostUSD)).Font(mono).FontSize(15).FontFeatures("tnum").FontWeight(600).TextColor(p.Text).SingleLine()
						if diag.AvgCostPerTurnUSD > 0 {
							ui.Text(c, formatWireUSD(diag.AvgCostPerTurnUSD)+"/Turn").
								Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.46)).SingleLine()
						}
					}
				})

				// KPI 2: Cache Hit Rate + Call count & calls/turn density
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.WireInspectorColCache()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.48)).SingleLine()
					cacheTxt := "—"
					cacheTone := p.Muted
					if hasTotCache {
						cacheTxt = fmt.Sprintf("%.1f%%", totCacheRate*100.0)
						cacheTone = wireInspectorCacheColor(totCacheRate, p)
					}
					ui.Text(c, cacheTxt).Font(mono).FontSize(15).FontFeatures("tnum").FontWeight(600).TextColor(cacheTone).SingleLine()
					if totCalls > 0 {
						sub := fmt.Sprintf("%d %s", totCalls, tx.WireInspectorColCalls())
						if diag.AvgCallsPerTurn > 0 {
							sub = tx.WireInspectorCallsPerTurnFmt(fmt.Sprintf("%d", totCalls), fmt.Sprintf("%.1f", diag.AvgCallsPerTurn))
						}
						ui.Text(c, sub).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.46)).SingleLine().Ellipsis("…")
					}
				})

				// KPI 3: Context Window + Fill %
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.WireInspectorContextLabel()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.48)).SingleLine()
					if snap.ContextWindow > 0 {
						pct := float64(snap.CurrentTokens) / float64(snap.ContextWindow)
						if pct > 1.0 {
							pct = 1.0
						}
						ctxTone := p.Text
						if pct >= 0.85 {
							ctxTone = p.Danger
						} else if pct >= 0.70 {
							ctxTone = p.Warning
						}
						ui.Text(c, fmt.Sprintf("%.0f%%", pct*100.0)).Font(mono).FontSize(15).FontFeatures("tnum").FontWeight(600).TextColor(ctxTone).SingleLine()
						ui.Text(c, fmt.Sprintf("%s / %s", formatWireTokensCompact(snap.CurrentTokens), formatWireTokensCompact(snap.ContextWindow))).
							Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.48)).SingleLine()
					} else {
						ui.Text(c, "—").Font(mono).FontSize(15).TextColor(p.Text.Alpha(0.35)).SingleLine()
					}
				})
			})

			// Sleek 3px full-width context usage bar
			if snap.ContextWindow > 0 {
				pct := float64(snap.CurrentTokens) / float64(snap.ContextWindow)
				if pct > 1.0 {
					pct = 1.0
				}
				barTone := p.Accent
				if pct >= 0.85 {
					barTone = p.Danger
				} else if pct >= 0.65 {
					barTone = p.Warning
				}
				barW := max(float32(180), paneW-54)
				if paneW <= 0 {
					barW = 420
				}
				ui.Box(c.Key("wire-ctx-bar-"+blk.ID)).FillWidth().Height(3).Radius(1.5).Background(p.Text.Alpha(0.07)).Children(func() {
					fillW := barW * float32(pct)
					if fillW < 3 && snap.CurrentTokens > 0 {
						fillW = 3
					}
					ui.Box(c).Size(fillW, 3).Radius(1.5).Background(barTone)
				})
			}
		})

		// C. Per-Model Breakdown Table (clickable rows filter Turn list by model!)
		if len(snap.ModelStats) > 0 {
			ui.Box(c).FillWidth().Height(0.5).Background(hairline)
			ui.Column(c.Key("wire-models-sec-"+blk.ID)).FillWidth().Padding(7, 9, 9, 9).Gap(2).Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Padding(0, 4, 3, 4).Children(func() {
					ui.Text(c, tx.WireInspectorColModel()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.45)).SingleLine().Grow(1).MinWidth(100)
					if !compact {
						ui.Text(c, tx.WireInspectorColCalls()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.45)).SingleLine().Width(38).TextAlign(ui.End)
						ui.Text(c, tx.WireInspectorColTokens()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.45)).SingleLine().Width(116).TextAlign(ui.End)
					}
					ui.Text(c, tx.WireInspectorColCache()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.45)).SingleLine().Width(44).TextAlign(ui.End)
					ui.Text(c, tx.WireInspectorColCost()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.45)).SingleLine().Width(60).TextAlign(ui.End)
				})

				for i, ms := range snap.ModelStats {
					rowMS := ms
					cacheTone := wireInspectorCacheColor(rowMS.CacheHitRate, p)
					tokSummary := fmt.Sprintf("%s/%s/%s",
						formatWireTokensCompact(rowMS.UncachedInputTokens),
						formatWireTokensCompact(rowMS.CachedInputTokens),
						formatWireTokensCompact(rowMS.OutputTokens),
					)
					costStr, isPriced := formatWireOptionalUSD(rowMS.CostUSD, rowMS.CostSource)
					costTone := p.Text
					if !isPriced {
						costTone = p.Text.Alpha(0.32)
					}
					displayModel := formatWireModelShort(rowMS.Model)
					selected := st.modelFilter == rowMS.Model
					rowBtn := ui.ButtonBase(c.Key(fmt.Sprintf("wire-model-row-%s-%d", blk.ID, i))).
						FillWidth().Radius(5).Padding(2.5, 4).
						Label(displayModel).Tooltip(rowMS.Model + " · " + tx.WireInspectorModelFilterTooltip()).
						AccessSelected(selected)
					if selected {
						rowBtn.Background(p.Accent.Alpha(0.10))
					} else if rowBtn.Pressed() {
						rowBtn.Background(p.Pressed)
					} else if rowBtn.Hovered() {
						rowBtn.Background(p.Hover)
					}
					rowBtn.Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Row(c).Grow(1).MinWidth(100).Gap(5).AlignItems(ui.Center).Children(func() {
								if selected {
									ui.Box(c).Size(2, 11).Radius(1).Background(p.Accent).Shrink(0)
								}
								ui.Text(c, displayModel).Font(mono).FontSize(10.5).FontWeight(500).TextColor(p.Text).
									SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							})
							if !compact {
								ui.Text(c, fmt.Sprintf("%d", rowMS.Calls)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.54)).
									SingleLine().Width(38).TextAlign(ui.End)
								ui.Text(c, tokSummary).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.54)).
									SingleLine().Width(116).TextAlign(ui.End)
							}
							ui.Text(c, fmt.Sprintf("%.1f%%", rowMS.CacheHitRate*100.0)).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(600).TextColor(cacheTone).
								SingleLine().Width(44).TextAlign(ui.End)
							ui.Text(c, costStr).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(500).TextColor(costTone).
								SingleLine().Width(60).TextAlign(ui.End)
						})
					})
					rowBtn.OnClick(func() {
						if st.modelFilter == rowMS.Model {
							st.modelFilter = ""
						} else {
							st.modelFilter = rowMS.Model
						}
						c.Services().Invalidate()
					})
				}

				if len(snap.ModelStats) > 1 {
					ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(hairline)
					totCacheTone := wireInspectorCacheColor(totCacheRate, p)
					totTokSummary := fmt.Sprintf("%s/%s/%s",
						formatWireTokensCompact(totUncached),
						formatWireTokensCompact(totCached),
						formatWireTokensCompact(totOut),
					)
					totCostStr := formatWireUSD(snap.TotalCostUSD)
					totCostTone := p.Text
					if diag.AllUnpriced {
						totCostStr = "—"
						totCostTone = p.Text.Alpha(0.32)
					}
					ui.Row(c.Key("wire-model-total-"+blk.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Padding(2, 4, 0, 4).Children(func() {
						ui.Text(c, tx.WireInspectorTotalRow()).FontSize(10.5).FontWeight(600).TextColor(p.Text).
							SingleLine().Grow(1).MinWidth(100)
						if !compact {
							ui.Text(c, fmt.Sprintf("%d", totCalls)).Font(mono).FontSize(10).FontFeatures("tnum").FontWeight(600).TextColor(p.Text).
								SingleLine().Width(38).TextAlign(ui.End)
							ui.Text(c, totTokSummary).Font(mono).FontSize(10).FontFeatures("tnum").FontWeight(500).TextColor(p.Text.Alpha(0.75)).
								SingleLine().Width(116).TextAlign(ui.End)
						}
						ui.Text(c, fmt.Sprintf("%.1f%%", totCacheRate*100.0)).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(600).TextColor(totCacheTone).
							SingleLine().Width(44).TextAlign(ui.End)
						ui.Text(c, totCostStr).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(600).TextColor(totCostTone).
							SingleLine().Width(60).TextAlign(ui.End)
					})
				}
			})
		} else {
			ui.Box(c).FillWidth().Height(0.5).Background(hairline)
			ui.Box(c).FillWidth().Padding(7, 13).Children(func() {
				ui.Text(c, tx.WireInspectorNoModelUsage()).FontSize(11).TextColor(p.Text.Alpha(0.50)).SingleLine()
			})
		}

		// D. All-in Single-Model Cost Comparison (Mixed vs Solo Strategy Economics)
		if len(snap.SingleModelEstimates) > 0 {
			ui.Box(c).FillWidth().Height(0.5).Background(hairline)
			ui.Column(c.Key("wire-whatif-sec-"+blk.ID)).FillWidth().Padding(6, 9, 8, 9).Gap(2).Children(func() {
				// Find lowest-cost model for collapsed summary preview.
				lowest := snap.SingleModelEstimates[0]
				for _, est := range snap.SingleModelEstimates[1:] {
					if est.EstCostUSD < lowest.EstCostUSD {
						lowest = est
					}
				}
				chevron := "▾"
				if st.whatIfCollapsed {
					chevron = "▸"
				}
				hdrBtn := ui.ButtonBase(c.Key("wire-whatif-toggle-"+blk.ID)).FillWidth().Radius(5).Padding(2, 4).
					Label(tx.WireInspectorWhatIfTitle())
				if hdrBtn.Hovered() {
					hdrBtn.Background(p.Hover)
				}
				hdrBtn.Children(func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, chevron).FontSize(10).TextColor(p.Text.Alpha(0.45)).SingleLine().Shrink(0)
						ui.Text(c, tx.WireInspectorWhatIfTitle()).FontSize(10.5).FontWeight(600).TextColor(p.Text.Alpha(0.76)).SingleLine().Shrink(0)
						ui.Box(c).Grow(1).MinWidth(0)
						if st.whatIfCollapsed {
							ui.Text(c, tx.WireInspectorWhatIfLowestFmt(formatWireUSD(lowest.EstCostUSD), formatWireModelShort(lowest.Model))).
								Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.50)).SingleLine().Ellipsis("…")
						} else if diag.HasUnpricedModels || diag.AllUnpriced {
							ui.Text(c, tx.WireInspectorWhatIfHintPartial()).FontSize(10).TextColor(p.Warning.Alpha(0.85)).SingleLine().Ellipsis("…")
						} else {
							ui.Text(c, tx.WireInspectorWhatIfHintAll()).FontSize(10).TextColor(p.Text.Alpha(0.42)).SingleLine().Ellipsis("…")
						}
					})
				})
				hdrBtn.OnClick(func() {
					st.whatIfCollapsed = !st.whatIfCollapsed
					c.Services().Invalidate()
				})

				if !st.whatIfCollapsed {
					showDelta := !diag.HasUnpricedModels && !diag.AllUnpriced
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Padding(2, 4, 2, 4).Children(func() {
						ui.Text(c, tx.WireInspectorColModel()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.42)).SingleLine().Grow(1).MinWidth(100)
						ui.Text(c, tx.WireInspectorWhatIfColEst()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.42)).SingleLine().Width(64).TextAlign(ui.End)
						if !compact {
							ui.Text(c, tx.WireInspectorWhatIfColUnit()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.42)).SingleLine().Width(52).TextAlign(ui.End)
						}
						if showDelta {
							ui.Text(c, tx.WireInspectorWhatIfColCompare()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.42)).SingleLine().Width(78).TextAlign(ui.End)
						}
					})

					for i, est := range snap.SingleModelEstimates {
						mName := formatWireModelShort(est.Model)
						ui.Row(c.Key(fmt.Sprintf("wire-whatif-row-%s-%d", blk.ID, i))).FillWidth().Gap(6).AlignItems(ui.Center).Padding(2, 4).Children(func() {
							ui.Text(c, mName).Font(mono).FontSize(10.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(100)
							ui.Text(c, formatWireUSD(est.EstCostUSD)).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(600).TextColor(p.Text).
								SingleLine().Width(64).TextAlign(ui.End)
							if !compact {
								ui.Text(c, formatWireUnitUSD(est.CostPer1MTokens)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.50)).
									SingleLine().Width(52).TextAlign(ui.End)
							}
							if showDelta && est.HasDelta {
								var cmpTxt string
								cmpTone := p.Text.Alpha(0.42)
								switch {
								case est.DeltaUSD > 0.005:
									cmpTxt = tx.WireInspectorWhatIfMixSavedFmt(fmt.Sprintf("%.0f", math.Abs(est.DeltaPct)))
									cmpTone = p.Success
								case est.DeltaUSD < -0.005:
									cmpTxt = tx.WireInspectorWhatIfSoloCheaperFmt(fmt.Sprintf("%.0f", math.Abs(est.DeltaPct)))
									cmpTone = p.Warning
								default:
									cmpTxt = tx.WireInspectorWhatIfSame()
								}
								ui.Text(c, cmpTxt).Font(mono).FontSize(10).FontFeatures("tnum").FontWeight(600).TextColor(cmpTone).
									SingleLine().Width(78).TextAlign(ui.End)
							}
						})
					}
				}
			})
		}
	})
}

func (a *app) renderWireInspectorFilterTabs(
	c *ui.Context, p uiPalette, tx locales.Messages, blk *UIBlock,
	st *wireInspectorUIState, turns []agentsvc.CodexWireTurnSummary,
) {
	var allN, lowCacheN, switchedN, devN, cmpN, spikeN int
	for _, t := range turns {
		if !wireTurnMatchesModel(t, st.modelFilter) {
			continue
		}
		allN++
		if wireTurnMatchesFilter(t, "low_cache") {
			lowCacheN++
		}
		if wireTurnMatchesFilter(t, "switched") {
			switchedN++
		}
		if wireTurnMatchesFilter(t, "dev") {
			devN++
		}
		if wireTurnMatchesFilter(t, "compaction") {
			cmpN++
		}
		if wireTurnMatchesFilter(t, "spike") {
			spikeN++
		}
	}
	filters := []struct {
		id    string
		label string
		count int
	}{
		{"", tx.WireInspectorFilterAllTurns(), allN},
		{"low_cache", tx.WireInspectorFilterLowCache(), lowCacheN},
		{"switched", tx.WireInspectorFilterSwitched(), switchedN},
		{"compaction", tx.WireInspectorFilterHasCompaction(), cmpN},
		{"dev", tx.WireInspectorFilterHasDev(), devN},
		{"spike", tx.WireInspectorFilterHighDelta(), spikeN},
	}
	hasExpanded := len(st.expandedTurns) > 0 || len(st.expandedGroups) > 0 || len(st.expandedEntries) > 0

	ui.Row(c.Key("wire-filter-row-"+blk.ID)).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
		ui.ScrollHorizontal(c.Key("wire-filter-scroll-"+blk.ID)).Grow(1).MinWidth(0).TrackScroll(&st.filterScroll).ScrollbarAxes(false, false).Children(func() {
			ui.Row(c).Gap(13).AlignItems(ui.Center).Children(func() {
				for _, f := range filters {
					flt := f
					active := st.filterMode == flt.id
					tabBtn := ui.ButtonBase(c.Key("wire-flt-"+blk.ID+"-"+flt.id)).
						Shrink(0).Padding(2, 1, 0, 1).
						Label(fmt.Sprintf("%s %d", flt.label, flt.count)).AccessSelected(active)
					lblFg := p.Text.Alpha(0.54)
					cntFg := p.Text.Alpha(0.36)
					weight := 500
					if active {
						lblFg = p.Text
						cntFg = p.Accent
						weight = 600
					} else if tabBtn.Hovered() {
						lblFg = p.Text.Alpha(0.85)
						cntFg = p.Text.Alpha(0.55)
					}
					tabBtn.Children(func() {
						ui.Column(c).Gap(5).AlignItems(ui.Stretch).Children(func() {
							ui.Row(c).Gap(4).AlignItems(ui.Baseline).Children(func() {
								ui.Text(c, flt.label).FontSize(11.5).FontWeight(weight).TextColor(lblFg).SingleLine()
								ui.Text(c, fmt.Sprintf("%d", flt.count)).Font(a.monoFontFamily()).FontSize(10).FontFeatures("tnum").FontWeight(weight).TextColor(cntFg).SingleLine()
							})
							barColor := ui.Color{}
							if active {
								barColor = p.Accent
							}
							ui.Box(c).FillWidth().Height(2).Radius(1).Background(barColor)
						})
					})
					tabBtn.OnClick(func() {
						st.filterMode = flt.id
						c.Services().Invalidate()
					})
				}
			})
		})

		if st.modelFilter != "" {
			chipLbl := formatWireModelShort(st.modelFilter) + " ×"
			clrBtn := ui.ButtonBase(c.Key("wire-clear-model-"+blk.ID)).Height(20).Padding(0, 7).Radius(5).Center().Shrink(0).
				Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28)).
				Label(chipLbl).Tooltip(tx.WireInspectorClearModelFilter())
			clrBtn.Children(func() {
				ui.Text(c, chipLbl).Font(a.monoFontFamily()).FontSize(10).FontWeight(600).TextColor(p.Accent).SingleLine()
			})
			clrBtn.OnClick(func() {
				st.modelFilter = ""
				c.Services().Invalidate()
			})
		}

		if hasExpanded {
			colBtn := ui.ButtonBase(c.Key("wire-collapse-all-"+blk.ID)).Height(22).Padding(0, 6).Radius(5).Center().Shrink(0).
				Label(tx.WireInspectorCollapseAll())
			colFg := p.Text.Alpha(0.52)
			if colBtn.Pressed() {
				colBtn.Background(p.Pressed)
				colFg = p.Text
			} else if colBtn.Hovered() {
				colBtn.Background(p.Hover)
				colFg = p.Text
			}
			colBtn.Children(func() {
				ui.Text(c, tx.WireInspectorCollapseAll()).FontSize(10.5).FontWeight(500).TextColor(colFg).SingleLine()
			})
			colBtn.OnClick(func() {
				clear(st.expandedTurns)
				clear(st.expandedGroups)
				clear(st.expandedEntries)
				c.Services().Invalidate()
			})
		}
	})
}

func (a *app) renderWireInspectorTurnStream(
	c *ui.Context, dark bool, p uiPalette, hairline ui.Color, tx locales.Messages,
	blk *UIBlock, st *wireInspectorUIState, turns []agentsvc.CodexWireTurnSummary,
	mono string, paneW float32,
) {
	if st.loading && !st.loadedOnce {
		ui.Column(c.Key("wire-loading-"+blk.ID)).Grow(1).FillWidth().Center().Padding(24).Children(func() {
			ui.Text(c, tx.WireInspectorLoading()).FontSize(12).TextColor(p.Muted)
		})
		return
	}
	if st.loadErr != "" && len(turns) == 0 {
		ui.Column(c.Key("wire-err-"+blk.ID)).Grow(1).FillWidth().Center().Padding(24).Children(func() {
			ui.Text(c, st.loadErr).FontSize(12).TextColor(p.Danger).Selectable()
		})
		return
	}
	if len(turns) == 0 {
		ui.Column(c.Key("wire-empty-"+blk.ID)).Grow(1).FillWidth().Center().Padding(24).Children(func() {
			ui.Text(c, tx.WireInspectorEmptyNoThread()).FontSize(12).TextColor(p.Muted)
		})
		return
	}

	filtered := make([]agentsvc.CodexWireTurnSummary, 0, len(turns))
	for _, t := range turns {
		if wireTurnMatchesModel(t, st.modelFilter) && wireTurnMatchesFilter(t, st.filterMode) {
			filtered = append(filtered, t)
		}
	}
	if len(filtered) == 0 {
		ui.Column(c.Key("wire-empty-flt-"+blk.ID)).Grow(1).FillWidth().Center().Padding(24).Children(func() {
			ui.Text(c, tx.WireInspectorEmptyFiltered()).FontSize(12).TextColor(p.Muted)
		})
		return
	}

	sortMode := st.sortMode
	if sortMode == "" && !st.newestFirst {
		sortMode = "oldest"
	}
	switch sortMode {
	case "cost":
		sort.SliceStable(filtered, func(i, j int) bool {
			if filtered[i].CostUSD != filtered[j].CostUSD {
				return filtered[i].CostUSD > filtered[j].CostUSD
			}
			return filtered[i].InputTokens > filtered[j].InputTokens
		})
	case "low_cache":
		sort.SliceStable(filtered, func(i, j int) bool {
			hi, hj := filtered[i].HasCacheRate, filtered[j].HasCacheRate
			if hi != hj {
				return hi
			}
			if hi && filtered[i].CacheHitRate != filtered[j].CacheHitRate {
				return filtered[i].CacheHitRate < filtered[j].CacheHitRate
			}
			return filtered[i].InputTokens > filtered[j].InputTokens
		})
	case "oldest":
		// Already in chronological oldest-first order.
	default:
		// Newest first.
		for l, r := 0, len(filtered)-1; l < r; l, r = l+1, r-1 {
			filtered[l], filtered[r] = filtered[r], filtered[l]
		}
	}

	ui.Scroll(c.Key("wire-stream-scroll-"+blk.ID)).Grow(1).FillWidth().MinHeight(0).
		TrackScroll(&st.scroll).Children(func() {
		ui.Column(c.Key("wire-stream-list-"+blk.ID)).FillWidth().Padding(4, 0, 20, 0).Gap(0).Children(func() {
			n := len(filtered)
			for i := 0; i < n; i++ {
				a.renderWireInspectorTurnRow(c, dark, p, hairline, tx, blk, st, filtered[i], mono, paneW, i < n-1)
			}
		})
	})
}

func (a *app) renderWireInspectorTurnRow(
	c *ui.Context, dark bool, p uiPalette, hairline ui.Color, tx locales.Messages,
	blk *UIBlock, st *wireInspectorUIState, turn agentsvc.CodexWireTurnSummary,
	mono string, paneW float32, showDivider bool,
) {
	tKey := wireTurnKey(turn)
	expanded := st.expandedTurns[tKey]
	compact := paneW > 0 && paneW < 460
	showTime := paneW <= 0 || paneW >= 490

	turnIdxLbl := fmt.Sprintf("#%d", turn.Index)
	if turn.Index == 0 {
		turnIdxLbl = "INIT"
	}

	modelText := formatWireModelTransition(turn.Models, turn.Model)

	promptLine := strings.TrimSpace(turn.PromptPreview)
	if promptLine == "" {
		if turn.Index == 0 {
			promptLine = tx.WireInspectorTurnInit()
		} else if turn.CompactionCount > 0 && turn.CompactionPostTok > 0 {
			promptLine = fmt.Sprintf("Compacted %s → %s", formatWireTokensCompact(turn.CompactionPreTok), formatWireTokensCompact(turn.CompactionPostTok))
		} else {
			promptLine = modelText
		}
	}

	// Use outer Padding wrapper (never FillWidth + horizontal Margin) so expanded cards stay strictly inside pane bounds!
	outer := ui.Box(c.Key("wire-turn-slot-" + blk.ID + "-" + tKey)).FillWidth()
	if expanded {
		outer.Padding(6, 12, 8, 12)
	}
	outer.Children(func() {
		wrap := ui.Column(c.Key("wire-turn-" + blk.ID + "-" + tKey)).FillWidth()
		if expanded {
			cardBorder := hairline
			if dark {
				cardBorder = p.Border
			}
			wrap.Radius(10).Background(p.SurfaceRaised).Border(0.5, cardBorder)
		}
		wrap.Children(func() {
			// Level 1: Swiss-watch Flat Turn Row (lifts into card header when expanded)
			padH := float32(14)
			padV := float32(9)
			rad := float32(0)
			if expanded {
				padH = 11
				padV = 10
				rad = 10
			}
			hdr := ui.ButtonBase(c.Key("wire-turn-hdr-"+blk.ID+"-"+tKey)).
				FillWidth().Padding(padV, padH).Radius(rad).Label(turnIdxLbl + " " + promptLine)
			if hdr.Pressed() {
				hdr.Background(p.Pressed)
			} else if hdr.Hovered() {
				hdr.Background(p.Hover)
			}
			hdr.Children(func() {
				ui.Column(c).FillWidth().Gap(3.5).Children(func() {
					// Line 1: Chevron + quiet #index + primary Prompt title + aligned right numeric columns
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						chev := "▸"
						chevTone := p.Text.Alpha(0.36)
						if expanded {
							chev = "▾"
							chevTone = p.Accent
						}
						ui.Text(c, chev).FontSize(9.5).TextColor(chevTone).Width(10).Shrink(0)

						ui.Text(c, turnIdxLbl).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(500).
							TextColor(p.Text.Alpha(0.42)).Width(34).Shrink(0).SingleLine()

						ui.Text(c, promptLine).FontSize(12).FontWeight(500).TextColor(p.Text).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

						// Strictly aligned fixed-width numeric columns (no pill soup!)
						ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							deltaStr := ""
							deltaTone := p.Text.Alpha(0.32)
							if turn.NetDeltaTokens != 0 {
								deltaStr = formatWireDeltaSigned(turn.NetDeltaTokens)
								deltaTone = wireInspectorDeltaColor(turn.NetDeltaTokens, p)
							}
							if deltaStr != "" {
								w := 500
								if turn.NetDeltaTokens >= 30_000 || turn.NetDeltaTokens < 0 {
									w = 600
								}
								ui.Text(c, deltaStr).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(w).
									TextColor(deltaTone).Width(48).TextAlign(ui.End).SingleLine()
							} else {
								ui.Box(c).Width(48)
							}

							if turn.HasCacheRate {
								cTone := wireInspectorCacheColor(turn.CacheHitRate, p)
								ui.Text(c, fmt.Sprintf("%.0f%%", turn.CacheHitRate*100.0)).
									Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(600).
									TextColor(cTone).Width(32).TextAlign(ui.End).SingleLine()
							} else {
								ui.Text(c, "—").Font(mono).FontSize(10.5).TextColor(p.Text.Alpha(0.28)).Width(32).TextAlign(ui.End).SingleLine()
							}

							costStr, isPriced := formatWireOptionalUSD(turn.CostUSD, turn.CostSource)
							costTone := p.Text.Alpha(0.88)
							if !isPriced {
								costTone = p.Text.Alpha(0.30)
							}
							ui.Text(c, costStr).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(500).
								TextColor(costTone).Width(44).TextAlign(ui.End).SingleLine()

							if showTime {
								ts := formatWireShortTime(firstNonEmptyString(turn.EndedAt, turn.StartedAt), false)
								ui.Text(c, ts).Font(mono).FontSize(10).FontFeatures("tnum").
									TextColor(p.Text.Alpha(0.40)).Width(34).TextAlign(ui.End).SingleLine()
							}
						})
					})

					// Line 2: Indented quiet metadata rail (aligned directly beneath prompt title!)
					ui.Row(c).FillWidth().Padding(0, 0, 0, 50).Gap(8).AlignItems(ui.Center).Children(func() {
						// Quiet model + signal metadata
						ui.Row(c).Gap(6).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
							if modelText != "" {
								ui.Text(c, modelText).Font(mono).FontSize(10.5).TextColor(p.Text.Alpha(0.54)).
									SingleLine().Ellipsis("…").Shrink(1)
							}
							if turn.DeveloperCount > 0 {
								ui.Text(c, fmt.Sprintf("· DEV %d", turn.DeveloperCount)).Font(mono).FontSize(10).
									TextColor(p.Accent.Alpha(0.80)).SingleLine().Shrink(0)
							}
							if turn.RPCCount > 0 {
								ui.Text(c, fmt.Sprintf("· RPC %d", turn.RPCCount)).Font(mono).FontSize(10).
									TextColor(p.Accent.Alpha(0.80)).SingleLine().Shrink(0)
							}
							// Compaction is the ONE high-signal anomaly that merits a restrained soft capsule
							if turn.CompactionCount > 0 {
								cmpTxt := tx.WireInspectorCompactionsFmt(fmt.Sprintf("%d", turn.CompactionCount))
								if !compact && turn.CompactionPreTok > 0 && turn.CompactionPostTok > 0 {
									cmpTxt = fmt.Sprintf("%s → %s", formatWireTokensCompact(turn.CompactionPreTok), formatWireTokensCompact(turn.CompactionPostTok))
								}
								ui.Box(c).Padding(0.5, 5).Radius(4).Background(p.Danger.Alpha(0.11)).Shrink(0).Children(func() {
									ui.Text(c, cmpTxt).Font(mono).FontSize(9.5).FontWeight(600).TextColor(p.Danger).SingleLine()
								})
							}
						})

						// Quiet right-aligned request/tool summary
						if turn.Calls > 0 || turn.ToolCalls > 0 {
							meta := tx.WireInspectorTurnMetaFmt(fmt.Sprintf("%d", turn.Calls), fmt.Sprintf("%d", turn.ToolCalls))
							ui.Text(c, meta).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.42)).SingleLine().Shrink(0)
						}
					})
				})
			})
			hdr.OnClick(func() {
				if st.expandedTurns[tKey] {
					delete(st.expandedTurns, tKey)
				} else {
					st.expandedTurns[tKey] = true
					if _, hasFull := st.loadedTurns[turn.Index]; !hasFull && (turn.EntriesTrimmed || len(turn.Entries) == 0) {
						sessID := blk.OwnerSessionID
						if sessID == "" {
							sessID = blk.SessionID
						}
						a.fetchCodexWireTraceTurn(sessID, turn.Index)
					}
				}
				c.Services().Invalidate()
			})

			// Level 2: Expanded Turn Chronological Timeline (clean hairline-separated sub-rows, no nested card soup!)
			if expanded {
				ui.Box(c).FillWidth().Height(0.5).Background(hairline)
				ui.Column(c.Key("wire-turn-body-"+blk.ID+"-"+tKey)).FillWidth().Padding(4, 11, 8, 11).Gap(0).Children(func() {
					entries := turn.Entries
					if loaded, ok := st.loadedTurns[turn.Index]; ok {
						entries = loaded
					}
					if len(entries) == 0 {
						if st.loadingTurns[turn.Index] {
							ui.Box(c).FillWidth().Padding(10, 4).Children(func() {
								ui.Text(c, tx.WireInspectorLoading()).FontSize(11).TextColor(p.Text.Alpha(0.50))
							})
							return
						}
						if turn.EntriesTrimmed {
							ui.Box(c).FillWidth().Padding(10, 4).Children(func() {
								ui.Text(c, tx.WireInspectorTurnTrimmedNotice()).FontSize(11).TextColor(p.Text.Alpha(0.50))
							})
							return
						}
					}
					segs := buildWireTurnSegments(tKey, entries)
					if len(segs) == 0 {
						ui.Box(c).FillWidth().Padding(10, 4).Children(func() {
							ui.Text(c, tx.WireInspectorEmptyFiltered()).FontSize(11).TextColor(p.Text.Alpha(0.50))
						})
						return
					}
					subHairline := hairline.Alpha(0.65)
					for idx, seg := range segs {
						if idx > 0 {
							ui.Box(c).FillWidth().Padding(0, 0, 0, 22).Children(func() {
								ui.Box(c).FillWidth().Height(0.5).Background(subHairline)
							})
						}
						if seg.isExecRun {
							if len(seg.steps) == 1 && !seg.steps[0].isThinking {
								a.renderWirePairedToolRow(c, dark, p, hairline, tx, blk, st, turn.Index, seg.steps[0], mono)
							} else {
								a.renderWireExecGroupRow(c, dark, p, hairline, tx, blk, st, turn.Index, seg, mono, paneW)
							}
						} else if seg.single != nil {
							a.renderWireSingleEntryRow(c, dark, p, hairline, tx, blk, st, turn.Index, *seg.single, mono, paneW)
						}
					}
				})
			}
		})
	})

	if !expanded && showDivider {
		ui.Box(c).FillWidth().Padding(0, 14).Children(func() {
			ui.Box(c).FillWidth().Height(0.5).Background(hairline)
		})
	}
}

// Level 2 -> Level 3: Borderless Collapsible Tool & Thinking Execution Row (collapsed by default).
func (a *app) renderWireExecGroupRow(
	c *ui.Context, dark bool, p uiPalette, hairline ui.Color, tx locales.Messages, blk *UIBlock,
	st *wireInspectorUIState, turnIndex int, seg wireTurnSegment, mono string, paneW float32,
) {
	expanded := st.expandedGroups[seg.id]
	var label string
	switch {
	case seg.toolCount > 0 && seg.thinkCount > 0:
		label = tx.WireInspectorToolGroupFmt(fmt.Sprintf("%d", seg.toolCount), fmt.Sprintf("%d", seg.thinkCount))
	case seg.toolCount > 0:
		label = tx.WireInspectorToolGroupToolsOnlyFmt(fmt.Sprintf("%d", seg.toolCount))
	default:
		label = tx.WireInspectorToolGroupThinkOnlyFmt(fmt.Sprintf("%d", seg.thinkCount))
	}

	ui.Column(c.Key("wire-grp-"+blk.ID+"-"+seg.id)).FillWidth().Children(func() {
		hdr := ui.ButtonBase(c.Key("wire-grp-hdr-"+blk.ID+"-"+seg.id)).
			FillWidth().Padding(6, 4).Radius(6).Label(label)
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
		} else if hdr.Hovered() {
			hdr.Background(p.Hover)
		}
		hdr.Children(func() {
			ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
				chev := "▸"
				if expanded {
					chev = "▾"
				}
				ui.Text(c, chev).FontSize(9).TextColor(p.Text.Alpha(0.38)).Width(10).Shrink(0)
				ui.Box(c).Size(6, 6).Radius(3).Background(p.Warning).Shrink(0)
				ui.Text(c, "EXEC").Font(mono).FontSize(9.5).FontWeight(700).TextColor(p.Warning).Width(36).Shrink(0).SingleLine()
				ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					if seg.deltaSum != 0 {
						ui.Text(c, formatWireDeltaSigned(seg.deltaSum)).Font(mono).FontSize(10).FontFeatures("tnum").
							FontWeight(500).TextColor(wireInspectorDeltaColor(seg.deltaSum, p)).SingleLine()
					}
					if seg.cacheN > 0 {
						avgCache := seg.cacheSum / float64(seg.cacheN)
						ui.Text(c, fmt.Sprintf("%.0f%%", avgCache*100.0)).Font(mono).FontSize(10).FontFeatures("tnum").
							FontWeight(600).TextColor(wireInspectorCacheColor(avgCache, p)).SingleLine()
					}
					if seg.costSum >= 0.0001 {
						ui.Text(c, formatWireUSD(seg.costSum)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.60)).SingleLine()
					}
					if seg.bytesSum > 0 {
						ui.Text(c, formatWireBytesCompact(seg.bytesSum)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.42)).SingleLine()
					}
				})
			})
		})
		hdr.OnClick(func() {
			if st.expandedGroups[seg.id] {
				delete(st.expandedGroups, seg.id)
			} else {
				st.expandedGroups[seg.id] = true
			}
			c.Services().Invalidate()
		})

		// Level 3: Indented vertical guide rail listing chronological THINK and paired TOOL steps
		if expanded {
			ui.Row(c.Key("wire-grp-body-"+blk.ID+"-"+seg.id)).FillWidth().Padding(2, 0, 6, 12).Gap(10).AlignItems(ui.Stretch).Children(func() {
				ui.Box(c).Width(1.5).Radius(1).Background(hairline).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					for _, step := range seg.steps {
						if step.isThinking {
							a.renderWireSingleEntryRow(c, dark, p, hairline, tx, blk, st, turnIndex, step.thinking, mono, paneW)
						} else {
							a.renderWirePairedToolRow(c, dark, p, hairline, tx, blk, st, turnIndex, step, mono)
						}
					}
				})
			})
		}
	})
}

// Level 3 -> Level 4: Paired Tool Call + Tool Output row (matched by CallID).
func (a *app) renderWirePairedToolRow(
	c *ui.Context, dark bool, p uiPalette, hairline ui.Color, tx locales.Messages, blk *UIBlock,
	st *wireInspectorUIState, turnIndex int, step wirePairedStep, mono string,
) {
	expanded := st.expandedEntries[step.id]
	title := "tool"
	preview := ""
	if step.call != nil {
		title = firstNonEmptyString(step.call.ToolName, step.call.Title, "tool")
		preview = step.call.Preview
	} else if step.output != nil {
		title = firstNonEmptyString(step.output.Title, "tool_output")
		preview = step.output.Preview
	}
	sizeStr := ""
	switch {
	case step.call != nil && step.output != nil:
		sizeStr = formatWireBytesCompact(step.call.RawBytes) + " → " + formatWireBytesCompact(step.output.RawBytes)
	case step.call != nil:
		sizeStr = formatWireBytesCompact(step.call.RawBytes)
	case step.output != nil:
		sizeStr = formatWireBytesCompact(step.output.RawBytes)
	}

	ui.Column(c.Key("wire-tool-"+blk.ID+"-"+step.id)).FillWidth().Children(func() {
		hdr := ui.ButtonBase(c.Key("wire-tool-hdr-"+blk.ID+"-"+step.id)).
			FillWidth().Padding(5, 4).Radius(6).Label(title)
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
		} else if hdr.Hovered() {
			hdr.Background(p.Hover)
		}
		hdr.Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
					chev := "▸"
					if expanded {
						chev = "▾"
					}
					ui.Text(c, chev).FontSize(9).TextColor(p.Text.Alpha(0.38)).Width(10).Shrink(0)
					ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Warning.Alpha(0.85)).Shrink(0)
					ui.Text(c, "TOOL").Font(mono).FontSize(9.5).FontWeight(700).TextColor(p.Warning).Width(36).Shrink(0).SingleLine()
					ui.Text(c, title).Font(mono).FontSize(11).FontWeight(500).TextColor(p.Text).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

					ui.Row(c).Gap(7).AlignItems(ui.Center).Shrink(0).Children(func() {
						if d := step.deltaTokens(); d != 0 {
							ui.Text(c, formatWireDeltaSigned(d)).Font(mono).FontSize(10).FontFeatures("tnum").
								TextColor(wireInspectorDeltaColor(d, p)).SingleLine()
						}
						if cr, ok := step.cacheRate(); ok {
							ui.Text(c, fmt.Sprintf("%.0f%%", cr*100.0)).Font(mono).FontSize(10).FontFeatures("tnum").
								FontWeight(600).TextColor(wireInspectorCacheColor(cr, p)).SingleLine()
						}
						if cost := step.costUSD(); cost >= 0.0001 {
							ui.Text(c, formatWireUSD(cost)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.60)).SingleLine()
						}
						if sizeStr != "" {
							ui.Text(c, sizeStr).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.42)).SingleLine()
						}
					})
				})
				if !expanded && preview != "" {
					ui.Text(c, preview).Font(mono).FontSize(10).TextColor(p.Text.Alpha(0.48)).
						Padding(0, 0, 0, 65).SingleLine().Ellipsis("…").FillWidth()
				}
			})
		})
		hdr.OnClick(func() {
			if st.expandedEntries[step.id] {
				delete(st.expandedEntries, step.id)
			} else {
				st.expandedEntries[step.id] = true
				needUpgrade := (step.call != nil && step.call.Truncated) || (step.output != nil && step.output.Truncated)
				if needUpgrade {
					if _, hasFull := st.loadedTurns[turnIndex]; !hasFull {
						sessID := blk.OwnerSessionID
						if sessID == "" {
							sessID = blk.SessionID
						}
						a.fetchCodexWireTraceTurn(sessID, turnIndex)
					}
				}
			}
			c.Services().Invalidate()
		})

		// Level 4: Clean inset code panels for Tool Input + Tool Output
		if expanded {
			ui.Column(c.Key("wire-tool-body-"+blk.ID+"-"+step.id)).FillWidth().Padding(4, 2, 8, 22).Gap(8).Children(func() {
				if step.call != nil {
					a.renderWireRawSection(c, dark, p, hairline, tx, blk, st, step.id+"-in", tx.WireInspectorToolInputLabel(), *step.call, mono)
				}
				if step.output != nil {
					a.renderWireRawSection(c, dark, p, hairline, tx, blk, st, step.id+"-out", tx.WireInspectorToolOutputLabel(), *step.output, mono)
				}
			})
		}
	})
}

// Level 2 -> Level 4: Clean Timeline Signal Row (RPC, Developer, User, Compaction, Assistant, Reasoning).
func (a *app) renderWireSingleEntryRow(
	c *ui.Context, dark bool, p uiPalette, hairline ui.Color, tx locales.Messages, blk *UIBlock,
	st *wireInspectorUIState, turnIndex int, entry agentsvc.CodexWireTraceEntry, mono string, paneW float32,
) {
	expanded := st.expandedEntries[entry.ID]
	kindLbl, kindTone := wireInspectorKindStyle(entry.Kind, p)

	ui.Column(c.Key("wire-card-"+blk.ID+"-"+entry.ID)).FillWidth().Children(func() {
		hdr := ui.ButtonBase(c.Key("wire-card-hdr-"+blk.ID+"-"+entry.ID)).
			FillWidth().Padding(6, 4).Radius(6).Label(firstNonEmptyString(entry.Title, entry.Kind))
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
		} else if hdr.Hovered() {
			hdr.Background(p.Hover)
		}
		hdr.Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
					chev := "▸"
					if expanded {
						chev = "▾"
					}
					ui.Text(c, chev).FontSize(9).TextColor(p.Text.Alpha(0.38)).Width(10).Shrink(0)
					ui.Box(c).Size(6, 6).Radius(3).Background(kindTone).Shrink(0)
					ui.Text(c, kindLbl).Font(mono).FontSize(9.5).FontWeight(700).TextColor(kindTone).Width(36).Shrink(0).SingleLine()

					title := firstNonEmptyString(entry.Title, entry.Kind)
					if entry.Kind == "user" || entry.Kind == "assistant" || entry.Kind == "reasoning" {
						if entry.Preview != "" {
							title = entry.Preview
						}
					}
					ui.Text(c, title).FontSize(11.5).FontWeight(500).TextColor(p.Text).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

					ui.Row(c).Gap(7).AlignItems(ui.Center).Shrink(0).Children(func() {
						if entry.DeltaInputTokens != 0 {
							ui.Text(c, formatWireDeltaSigned(entry.DeltaInputTokens)).Font(mono).FontSize(10).FontFeatures("tnum").
								TextColor(wireInspectorDeltaColor(entry.DeltaInputTokens, p)).SingleLine()
						}
						if entry.HasCacheRate {
							ui.Text(c, fmt.Sprintf("%.0f%%", entry.CacheHitRate*100.0)).Font(mono).FontSize(10).FontFeatures("tnum").
								FontWeight(600).TextColor(wireInspectorCacheColor(entry.CacheHitRate, p)).SingleLine()
						}
						if entry.CostUSD >= 0.0001 {
							ui.Text(c, formatWireUSD(entry.CostUSD)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.60)).SingleLine()
						}
						if entry.RawBytes > 0 {
							ui.Text(c, formatWireBytesCompact(entry.RawBytes)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.42)).SingleLine()
						}
						if ts := formatWireShortTime(entry.Timestamp, true); ts != "" {
							ui.Text(c, ts).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.38)).SingleLine()
						}
					})
				})

				// Show preview second line for structured types whose title is a category label (RPC / DEV / COMPACT)
				if !expanded && entry.Preview != "" && (entry.Kind == "developer" || entry.Kind == "rpc" || entry.Kind == "compaction") {
					ui.Text(c, entry.Preview).Font(mono).FontSize(10).TextColor(p.Text.Alpha(0.48)).
						Padding(0, 0, 0, 66).SingleLine().Ellipsis("…").FillWidth()
				}
			})
		})
		hdr.OnClick(func() {
			if st.expandedEntries[entry.ID] {
				delete(st.expandedEntries, entry.ID)
			} else {
				st.expandedEntries[entry.ID] = true
				if entry.Truncated {
					if _, hasFull := st.loadedTurns[turnIndex]; !hasFull {
						sessID := blk.OwnerSessionID
						if sessID == "" {
							sessID = blk.SessionID
						}
						a.fetchCodexWireTraceTurn(sessID, turnIndex)
					}
				}
			}
			c.Services().Invalidate()
		})

		if expanded {
			ui.Column(c.Key("wire-card-body-"+blk.ID+"-"+entry.ID)).FillWidth().Padding(4, 2, 8, 22).Gap(8).Children(func() {
				if entry.Kind == "compaction" && len(entry.CompactionSummary) > 0 {
					codeBg := p.Canvas
					if dark {
						codeBg = p.Pane
					}
					trackW := max(float32(180), paneW-94)
					if paneW <= 0 {
						trackW = 360
					}
					ui.Column(c.Key("wire-cmp-breakdown-"+blk.ID+"-"+entry.ID)).FillWidth().
						Padding(9, 11).Radius(8).Gap(6).Background(codeBg).Border(0.5, hairline).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, tx.WireInspectorCompactionBreakdownTitle()).FontSize(10.5).FontWeight(600).TextColor(p.Text).
								SingleLine().Grow(1).MinWidth(0)
							recentlyCopied := st.copiedKey == entry.ID && time.Since(st.copiedAt) < 1500*time.Millisecond
							cpLabel := tx.WireInspectorCopyRaw()
							cpTone := p.Text.Alpha(0.55)
							if recentlyCopied {
								cpLabel = tx.WireInspectorCopied()
								cpTone = p.Success
							}
							cpBtn := ui.ButtonBase(c.Key("wire-copy-cmp-"+blk.ID+"-"+entry.ID)).
								Height(20).Padding(0, 6).Radius(4).Center().Shrink(0).Label(cpLabel)
							if cpBtn.Pressed() {
								cpBtn.Background(p.Pressed)
								cpTone = p.Text
							} else if cpBtn.Hovered() {
								cpBtn.Background(p.Hover)
								cpTone = p.Text
							}
							cpBtn.Children(func() {
								ui.Text(c, cpLabel).FontSize(10).FontWeight(500).TextColor(cpTone).SingleLine()
							})
							rawText := entry.Content
							eid := entry.ID
							cpBtn.OnClick(func() {
								c.Services().WriteClipboard(rawText)
								st.copiedKey = eid
								st.copiedAt = time.Now()
								c.Services().Invalidate()
							})
						})
						for bi, bk := range entry.CompactionSummary {
							barTone := p.Accent
							if bk.SharePct >= 60 {
								barTone = p.Danger
							} else if bk.SharePct >= 20 {
								barTone = p.Warning
							}
							ui.Column(c.Key(fmt.Sprintf("wire-cmp-bk-%s-%s-%d", blk.ID, entry.ID, bi))).FillWidth().Gap(3).Children(func() {
								ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
									ui.Text(c, bk.Label).Font(mono).FontSize(10.5).TextColor(p.Text).
										SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
									ui.Text(c, fmt.Sprintf("%dx", bk.Count)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.48)).
										SingleLine().Width(24).TextAlign(ui.End)
									ui.Text(c, formatWireBytesCompact(bk.Bytes)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.55)).
										SingleLine().Width(46).TextAlign(ui.End)
									if bk.EstTokens > 0 {
										ui.Text(c, "~"+formatWireTokensCompact(bk.EstTokens)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Warning).
											SingleLine().Width(44).TextAlign(ui.End)
									}
									ui.Text(c, fmt.Sprintf("%.1f%%", bk.SharePct)).Font(mono).FontSize(10).FontFeatures("tnum").FontWeight(600).TextColor(p.Text).
										SingleLine().Width(38).TextAlign(ui.End)
								})
								ui.Box(c).FillWidth().Height(2.5).Radius(1.25).Background(p.Text.Alpha(0.06)).Children(func() {
									fillPct := bk.SharePct / 100.0
									if fillPct < 0.02 {
										fillPct = 0.02
									}
									if fillPct > 1.0 {
										fillPct = 1.0
									}
									ui.Box(c).Size(trackW*float32(fillPct), 2.5).Radius(1.25).Background(barTone.Alpha(0.75))
								})
							})
						}
					})
					return
				}
				a.renderWireRawSection(c, dark, p, hairline, tx, blk, st, entry.ID, "", entry, mono)
			})
		}
	})
}

func (a *app) renderWireRawSection(
	c *ui.Context, dark bool, p uiPalette, hairline ui.Color, tx locales.Messages, blk *UIBlock,
	st *wireInspectorUIState, sectionKey, heading string, entry agentsvc.CodexWireTraceEntry, mono string,
) {
	codeBg := p.Canvas
	if dark {
		codeBg = p.Pane
	}
	ui.Column(c.Key("wire-sec-"+blk.ID+"-"+sectionKey)).FillWidth().Radius(8).
		Background(codeBg).Border(0.5, hairline).Children(func() {
		// Code container header
		ui.Row(c).FillWidth().Padding(6, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			if heading != "" {
				ui.Text(c, heading).FontSize(10.5).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
			}
			var metaParts []string
			if entry.Model != "" {
				metaParts = append(metaParts, formatWireModelShort(entry.Model))
			}
			if entry.Effort != "" {
				metaParts = append(metaParts, entry.Effort)
			}
			if entry.Line > 0 {
				metaParts = append(metaParts, fmt.Sprintf("L%d", entry.Line))
			}
			if entry.RawBytes > 0 {
				metaParts = append(metaParts, formatWireBytesCompact(entry.RawBytes))
			}
			if entry.InputTokens > 0 || entry.OutputTokens > 0 {
				metaParts = append(metaParts, fmt.Sprintf("in %s · cached %s · out %s",
					formatWireTokensCompact(entry.InputTokens),
					formatWireTokensCompact(entry.CachedInputTokens),
					formatWireTokensCompact(entry.OutputTokens)))
			}
			ui.Text(c, strings.Join(metaParts, " · ")).Font(mono).FontSize(10).TextColor(p.Text.Alpha(0.45)).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

			recentlyCopied := st.copiedKey == sectionKey && time.Since(st.copiedAt) < 1500*time.Millisecond
			cpLabel := tx.WireInspectorCopyRaw()
			cpTone := p.Text.Alpha(0.55)
			if recentlyCopied {
				cpLabel = tx.WireInspectorCopied()
				cpTone = p.Success
			}
			cpBtn := ui.ButtonBase(c.Key("wire-copy-"+blk.ID+"-"+sectionKey)).
				Height(20).Padding(0, 6).Radius(4).Center().Shrink(0).Label(cpLabel)
			if cpBtn.Pressed() {
				cpBtn.Background(p.Pressed)
				cpTone = p.Text
			} else if cpBtn.Hovered() {
				cpBtn.Background(p.Hover)
				cpTone = p.Text
			}
			cpBtn.Children(func() {
				ui.Text(c, cpLabel).FontSize(10).FontWeight(500).TextColor(cpTone).SingleLine()
			})
			rawText := entry.Content
			sKey := sectionKey
			cpBtn.OnClick(func() {
				c.Services().WriteClipboard(rawText)
				st.copiedKey = sKey
				st.copiedAt = time.Now()
				c.Services().Invalidate()
			})
		})

		if entry.Truncated {
			ui.Box(c).FillWidth().Height(0.5).Background(hairline)
			ui.Box(c).FillWidth().Padding(4, 10).Children(func() {
				ui.Text(c, tx.WireInspectorTruncatedFmt(fmt.Sprintf("%d", len(entry.Content)), fmt.Sprintf("%d", entry.RawBytes))).
					FontSize(10).TextColor(p.Warning).SingleLine()
			})
		}

		if entry.Content != "" {
			ui.Box(c).FillWidth().Height(0.5).Background(hairline)
			ui.Box(c.Key("wire-raw-box-"+blk.ID+"-"+sectionKey)).FillWidth().Padding(8, 10).Children(func() {
				ui.Text(c, entry.Content).Font(mono).FontSize(10.5).TextColor(p.Text.Alpha(0.92)).FillWidth()
			})
		}
	})
}
