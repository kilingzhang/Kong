package wireinspector

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
)

const (
	refreshDebounceDuration       = 300 * time.Millisecond
	spikeThreshold          int64 = 10_000
	maxTrackedSessions            = 24
	copyFeedbackTTL               = 1500 * time.Millisecond
)

type refreshFlags struct {
	pending bool
	queued  bool
	force   bool
}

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
	turnErrs        map[int]string
	newestFirst     bool
	Loading         bool
	LoadedOnce      bool
	LoadErr         string
	lastOffset      int64
	lastRPCSeq      uint64
	Snapshot        agentproto.CodexWireTraceSnapshot
	refreshTimer    *time.Timer
	refresh         refreshFlags
	lastUsed        time.Time
	copiedKey       string
	copiedAt        time.Time
}

// sort is the order the turns show in.
func (st *SessionState) sort() string {
	switch {
	case st.SortMode != "":
		return st.SortMode
	case st.newestFirst:
		return "newest"
	}
	return "oldest"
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
	st := c.states[sessionID]
	if st != nil {
		st.lastUsed = time.Now()
	}
	return st
}

// EnsureState returns the SessionState for sessionID, initializing maps on first access.
func (c *Controller) EnsureState(sessionID string) *SessionState {
	if c.states == nil {
		c.states = make(map[string]*SessionState)
	}
	st := c.states[sessionID]
	if st == nil {
		c.evictIdleState()
		st = &SessionState{
			ExpandedTurns:   make(map[string]bool),
			ExpandedGroups:  make(map[string]bool),
			ExpandedEntries: make(map[string]bool),
			loadedTurns:     make(map[int][]agentproto.CodexWireTraceEntry),
			loadingTurns:    make(map[int]bool),
			turnErrs:        make(map[int]string),
			newestFirst:     true,
		}
		c.states[sessionID] = st
	}
	st.lastUsed = time.Now()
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
	if st.turnErrs == nil {
		st.turnErrs = make(map[int]string)
	}
	return st
}

// evictIdleState drops the least recently used state that no open inspector or
// context popover references, keeping the per-session snapshot cache bounded.
func (c *Controller) evictIdleState() {
	if len(c.states) < maxTrackedSessions {
		return
	}
	var oldestID string
	var oldest time.Time
	for sid, st := range c.states {
		if c.host != nil && (c.host.IsWireInspectorOpenForSession(sid) || c.host.IsContextPopoverOpenForSession(sid)) {
			continue
		}
		if oldestID == "" || st.lastUsed.Before(oldest) {
			oldestID, oldest = sid, st.lastUsed
		}
	}
	if oldestID == "" {
		return
	}
	if st := c.states[oldestID]; st != nil && st.refreshTimer != nil {
		st.refreshTimer.Stop()
	}
	delete(c.states, oldestID)
}

// CloseSession cancels pending refreshes and marks the cached snapshot stale so
// reopening the inspector fetches current protocol data.
func (c *Controller) CloseSession(sessionID string) {
	if c == nil || sessionID == "" {
		return
	}
	if st := c.states[sessionID]; st != nil {
		if st.refreshTimer != nil {
			st.refreshTimer.Stop()
			st.refreshTimer = nil
		}
		st.refresh = refreshFlags{}
		st.LoadedOnce = false
		st.lastUsed = time.Time{}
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
	if st.refresh.pending {
		return
	}
	st.refresh.pending = true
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
			cur.refresh.pending = false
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
		st.refresh.queued = true
		st.refresh.force = st.refresh.force || forceFull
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
		ctx := context.Background()
		res, err := c.host.CallWireTrace(ctx, sessionID, afterOffset, 250)
		finish := func() {
			cur := c.EnsureState(sessionID)
			cur.Loading = false
			if c.host.ServerGenForSession(sessionID) != gen {
				return
			}
			queued, queuedForce := cur.refresh.queued, cur.refresh.force
			cur.refresh.queued, cur.refresh.force = false, false
			if err != nil {
				cur.LoadErr = err.Error()
				cur.LoadedOnce = true
				c.host.InvalidateAllWindows()
				if queued {
					c.FetchTrace(sessionID, queuedForce)
				}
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
			pruneTurnDetailCache(cur, res.Turns)
			if queued {
				c.FetchTrace(sessionID, queuedForce)
				return
			}
			c.refreshLiveTurnDetail(sessionID, cur, res.Turns)
			c.refetchExpandedTurnDetails(sessionID, cur, res.Turns)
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

func turnNeedsDetail(turn agentproto.CodexWireTurnSummary) bool {
	if turn.EntriesTrimmed || len(turn.Entries) == 0 {
		return true
	}
	for _, entry := range turn.Entries {
		if entry.Truncated {
			return true
		}
	}
	return false
}

// pruneTurnDetailCache drops cached full entries for turns that are no longer
// present or no longer expanded. Expanded turns keep their detail visible while
// the next update is fetched.
func pruneTurnDetailCache(st *SessionState, turns []agentproto.CodexWireTurnSummary) {
	keep := make(map[int]bool, len(turns))
	for _, turn := range turns {
		if st.ExpandedTurns[wireTurnKey(turn)] {
			keep[turn.Index] = true
		}
	}
	for index := range st.loadedTurns {
		if !keep[index] {
			delete(st.loadedTurns, index)
		}
	}
	for index := range st.turnErrs {
		if !keep[index] {
			delete(st.turnErrs, index)
		}
	}
}

// refetchExpandedTurnDetails restores per-turn detail for expanded turns whose
// snapshot entries were dropped, trimmed, or capped by the latest trace update.
func (c *Controller) refetchExpandedTurnDetails(
	sessionID string, st *SessionState, turns []agentproto.CodexWireTurnSummary,
) {
	for _, turn := range turns {
		if !st.ExpandedTurns[wireTurnKey(turn)] {
			continue
		}
		if _, loaded := st.loadedTurns[turn.Index]; loaded {
			continue
		}
		if st.loadingTurns[turn.Index] || st.turnErrs[turn.Index] != "" {
			continue
		}
		if !turnNeedsDetail(turn) {
			continue
		}
		c.fetchTraceTurn(sessionID, turn.Index)
	}
}

// refreshLiveTurnDetail keeps an expanded latest turn current without clearing
// its previously loaded detail, so the raw view never flashes capped content.
func (c *Controller) refreshLiveTurnDetail(
	sessionID string, st *SessionState, turns []agentproto.CodexWireTurnSummary,
) {
	if len(turns) == 0 {
		return
	}
	turn := turns[len(turns)-1]
	if !st.ExpandedTurns[wireTurnKey(turn)] {
		return
	}
	if _, loaded := st.loadedTurns[turn.Index]; !loaded {
		return
	}
	if st.loadingTurns[turn.Index] || st.turnErrs[turn.Index] != "" {
		return
	}
	c.fetchTraceTurn(sessionID, turn.Index)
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
		ctx := context.Background()
		res, err := c.host.CallWireTraceTurn(ctx, sessionID, turnIndex)
		finish := func() {
			cur := c.EnsureState(sessionID)
			delete(cur.loadingTurns, turnIndex)
			if c.host.ServerGenForSession(sessionID) != gen {
				return
			}
			if err != nil {
				cur.turnErrs[turnIndex] = err.Error()
			} else {
				delete(cur.turnErrs, turnIndex)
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
	if s.call != nil && s.output != nil {
		if s.call.DeltaInputTokens == s.output.DeltaInputTokens {
			return s.output.DeltaInputTokens
		}
		return s.call.DeltaInputTokens + s.output.DeltaInputTokens
	}
	if s.call != nil && s.call.DeltaInputTokens != 0 {
		return s.call.DeltaInputTokens
	}
	if s.output != nil {
		return s.output.DeltaInputTokens
	}
	return s.thinking.DeltaInputTokens
}

func (s pairedStep) cacheRate() (float64, bool) {
	rate, _, ok := s.cacheSample()
	return rate, ok
}

func (s pairedStep) cacheSample() (float64, int64, bool) {
	var rate float64
	var weight int64
	switch {
	case s.output != nil && s.output.HasCacheRate:
		rate, weight = s.output.CacheHitRate, s.output.InputTokens
	case s.call != nil && s.call.HasCacheRate:
		rate, weight = s.call.CacheHitRate, s.call.InputTokens
	case s.isThinking && s.thinking.HasCacheRate:
		rate, weight = s.thinking.CacheHitRate, s.thinking.InputTokens
	default:
		return 0, 0, false
	}
	if weight <= 0 {
		switch {
		case s.call != nil && s.call.InputTokens > 0:
			weight = s.call.InputTokens
		case s.output != nil && s.output.InputTokens > 0:
			weight = s.output.InputTokens
		case s.thinking.InputTokens > 0:
			weight = s.thinking.InputTokens
		}
	}
	if weight <= 0 {
		weight = 1
	}
	return rate, weight, true
}

func (s pairedStep) costUSD() float64 {
	if s.call != nil && s.output != nil {
		if s.call.CostUSD == s.output.CostUSD {
			return s.output.CostUSD
		}
		return s.call.CostUSD + s.output.CostUSD
	}
	if s.call != nil {
		return s.call.CostUSD
	}
	if s.output != nil {
		return s.output.CostUSD
	}
	if s.isThinking {
		return s.thinking.CostUSD
	}
	return 0
}

type turnSegment struct {
	id          string
	isExecRun   bool
	single      *agentproto.CodexWireTraceEntry
	steps       []pairedStep
	toolCount   int
	thinkCount  int
	deltaSum    int64
	costSum     float64
	bytesSum    int
	cacheSum    float64
	cacheWeight int64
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
		var bytesSum int

		for _, e := range runBuf {
			ev := e
			bytesSum += ev.RawBytes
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
				toolCount++
				steps = append(steps, pairedStep{
					id:     ev.ID,
					output: &ev,
				})
			}
		}
		// Summarize per paired step, not per raw entry: a tool call and its
		// output can carry the same usage annotation, and counting both would
		// double-report the group total.
		var deltaSum int64
		var costSum float64
		var cacheSum float64
		var cacheWeight int64
		for _, step := range steps {
			deltaSum += step.deltaTokens()
			costSum += step.costUSD()
			if rate, weight, ok := step.cacheSample(); ok {
				cacheSum += rate * float64(weight)
				cacheWeight += weight
			}
		}
		segs = append(segs, turnSegment{
			id:          fmt.Sprintf("%s-grp-%d", turnKey, runIdx),
			isExecRun:   true,
			steps:       steps,
			toolCount:   toolCount,
			thinkCount:  thinkCount,
			deltaSum:    deltaSum,
			costSum:     costSum,
			bytesSum:    bytesSum,
			cacheSum:    cacheSum,
			cacheWeight: cacheWeight,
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
