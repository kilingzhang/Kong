//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/usagesvc"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	wireTraceDefaultLimit         = 250
	wireTraceMaxRetained          = 400
	wireTraceMaxRetainedTurnsRaw  = 16
	wireTraceMaxEntriesPerTurn    = 180
	wireTraceMaxOverviewTurns     = 500
	wireTraceMaxContentBytes      = 48 * 1024
	wireTraceOverviewContentCap   = 4 * 1024
	wireTraceOverviewInlineBudget = 320 * 1024
	wireTraceMaxResponseBytes     = 700 * 1024 // comfortably below kongd.MaxMessageBytes (1 MiB)
	wireTraceMaxPreviewRunes      = 160
	wireTraceMaxRPCRing           = 64
)

var (
	wireBase64JSONRe = regexp.MustCompile(`("data"\s*:\s*")([A-Za-z0-9+/=]{512,})(")`)
	wireBase64URLRe  = regexp.MustCompile(`(data:image/[^;]+;base64,)([A-Za-z0-9+/=]{512,})`)
)

type codexWireRPCEvent struct {
	seq       uint64
	timestamp string
	threadID  string
	method    string
	model     string
	effort    string
	title     string
	content   string
	rawBytes  int
}

type codexWireTurnState struct {
	summary           agentproto.CodexWireTurnSummary
	startContextTok   int64
	hasStartContext   bool
	hasActivity       bool
	pendingCompactIdx int // index into summary.Entries, -1 if none
	filePath          string
	startFileOffset   int64
	endFileOffset     int64
	startLineNo       int
	startModel        string
	startEffort       string
	hasFileSpan       bool
}

type codexWireTokenBucket struct {
	uncached  int64
	cached    int64
	output    int64
	reasoning int64
}

type codexWireRolloutState struct {
	threadID           string
	path               string // latest active segment path
	segmentPaths       []string
	segmentOffsets     map[string]int64
	fileOffset         int64 // cumulative bytes read across all segments
	modTimeUnixNano    int64
	lineNo             int
	curFilePath        string
	curLineStart       int64
	curLineEnd         int64
	nextSeq            int
	nextTurnIndex      int
	currentModel       string
	currentEffort      string
	contextWindow      int64
	currentTokens      int64
	prevLastInput      int64
	hasPrevLastInput   bool
	prevTotalIn        int64
	prevTotalCached    int64
	prevTotalOut       int64
	prevTotalReasoning int64
	hasPrevTotal       bool
	compactionCount    int
	pendingCompactIdx  int // index into entries, -1 if none
	prevCallModel      string
	totalCalls         int
	modelSwitchCount   int
	switchCacheDrops   int
	lowCacheCalls      int
	tierUnder200       codexWireTokenBucket
	tier200To272       codexWireTokenBucket
	tierOver272        codexWireTokenBucket
	modelOrder         []string
	modelStats         map[string]*agentproto.CodexWireModelStats
	entries            []agentproto.CodexWireTraceEntry
	turns              []*codexWireTurnState
	totalEntries       int
}

var (
	wireTraceCacheMu sync.Mutex
	//archlint:allow ARCH-GLOBAL-MAP bounded <=128 Codex rollout parse cache
	wireTraceRolloutCache = make(map[string]*codexWireRolloutState)
	//archlint:allow ARCH-GLOBAL-MAP bounded <=256 thread latest rollout path index
	wireTracePathByThread = make(map[string]string)
	//archlint:allow ARCH-GLOBAL-MAP bounded <=256 thread rollout segment list index
	wireTraceSegmentsByThread = make(map[string][]string)
	//archlint:allow ARCH-GLOBAL-MAP bounded <=256 thread initial scan marker
	wireTraceFullScanDone = make(map[string]bool)
	wireTraceRPCMu        sync.Mutex
	//archlint:allow ARCH-GLOBAL-MAP bounded <=128 session RPC ring-buffer trace cache
	wireTraceRPCBySession = make(map[string][]codexWireRPCEvent)
	wireTraceRPCSeq       uint64
)

func recordCodexRolloutPath(threadID, rolloutPath string) {
	tid := strings.TrimSpace(threadID)
	rp := filepath.Clean(strings.TrimSpace(rolloutPath))
	if tid == "" || rp == "" || rp == "." {
		return
	}
	wireTraceCacheMu.Lock()
	if len(wireTracePathByThread) >= 256 && wireTracePathByThread[tid] == "" {
		clear(wireTracePathByThread)
		clear(wireTraceSegmentsByThread)
		clear(wireTraceFullScanDone)
	}
	wireTracePathByThread[tid] = rp
	existing := wireTraceSegmentsByThread[tid]
	found := false
	for _, p := range existing {
		if p == rp {
			found = true
			break
		}
	}
	if !found {
		existing = append(existing, rp)
		sortCodexRolloutSegments(existing)
		wireTraceSegmentsByThread[tid] = existing
	}
	wireTraceCacheMu.Unlock()
}

// sortCodexRolloutSegments orders Codex rollout segments chronologically.
// Base segments are named rollout-YYYY-MM-DDTHH-MM-SS-<tid>.jsonl and continuation
// segments are named rollout-YYYY-MM-DDTHH-MM-SS-<tid>_<seg>.jsonl, so sorting by
// basename (with full path as tiebreaker) matches chronological creation order.
func sortCodexRolloutSegments(paths []string) {
	sort.Slice(paths, func(i, j int) bool {
		bi, bj := filepath.Base(paths[i]), filepath.Base(paths[j])
		if bi != bj {
			return bi < bj
		}
		return paths[i] < paths[j]
	})
}

func (s *Service) recordCodexWireRPC(sessionID, threadID, method, model, effort, title, content string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	cleaned, rawLen, _ := sanitizeWireContent(content)
	wireTraceRPCMu.Lock()
	wireTraceRPCSeq++
	ev := codexWireRPCEvent{
		seq:       wireTraceRPCSeq,
		timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		threadID:  strings.TrimSpace(threadID),
		method:    strings.TrimSpace(method),
		model:     strings.TrimSpace(model),
		effort:    strings.TrimSpace(effort),
		title:     strings.TrimSpace(title),
		content:   cleaned,
		rawBytes:  rawLen,
	}
	ring := append(wireTraceRPCBySession[sid], ev)
	if len(ring) > wireTraceMaxRPCRing {
		ring = ring[len(ring)-wireTraceMaxRPCRing:]
	}
	if len(wireTraceRPCBySession) >= 128 && len(wireTraceRPCBySession[sid]) == 0 {
		clear(wireTraceRPCBySession)
	}
	wireTraceRPCBySession[sid] = ring
	wireTraceRPCMu.Unlock()
}

func snapshotCodexWireRPCs(sessionID string) ([]codexWireRPCEvent, uint64) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, 0
	}
	wireTraceRPCMu.Lock()
	ring := wireTraceRPCBySession[sid]
	out := make([]codexWireRPCEvent, len(ring))
	copy(out, ring)
	wireTraceRPCMu.Unlock()
	var maxSeq uint64
	if len(out) > 0 {
		maxSeq = out[len(out)-1].seq
	}
	return out, maxSeq
}

func sanitizeWireContent(raw string) (string, int, bool) {
	rawBytes := len(raw)
	if rawBytes == 0 {
		return "", 0, false
	}
	cleaned := raw
	if strings.Contains(cleaned, `"data"`) {
		cleaned = wireBase64JSONRe.ReplaceAllStringFunc(cleaned, func(match string) string {
			sub := wireBase64JSONRe.FindStringSubmatch(match)
			if len(sub) != 4 {
				return match
			}
			return fmt.Sprintf(`%s[base64 omitted: %d chars]%s`, sub[1], len(sub[2]), sub[3])
		})
	}
	if strings.Contains(cleaned, ";base64,") {
		cleaned = wireBase64URLRe.ReplaceAllStringFunc(cleaned, func(match string) string {
			sub := wireBase64URLRe.FindStringSubmatch(match)
			if len(sub) != 3 {
				return match
			}
			return fmt.Sprintf(`%s[base64 omitted: %d chars]`, sub[1], len(sub[2]))
		})
	}
	truncated := false
	if len(cleaned) > wireTraceMaxContentBytes {
		cut := wireTraceMaxContentBytes
		for cut > 0 && !utf8.RuneStart(cleaned[cut]) {
			cut--
		}
		cleaned = cleaned[:cut] + fmt.Sprintf("\n\n... [truncated for inspector display; full size %d bytes]", rawBytes)
		truncated = true
	}
	return cleaned, rawBytes, truncated
}

var wireANSIEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

func makeWirePreview(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if strings.ContainsRune(s, '\x1b') {
		s = wireANSIEscapeRe.ReplaceAllString(s, "")
	}
	var b strings.Builder
	b.Grow(min(len(s), wireTraceMaxPreviewRunes*4))
	prevSpace := true
	runeCount := 0
	truncated := false
	for _, r := range s {
		// Drop Private Use Area glyphs (NerdFont powerline icons that render as [?] tofu) and non-printable control chars.
		if (r >= 0xE000 && r <= 0xF8FF) || (r >= 0xF0000 && r <= 0xFFFFD) || (r >= 0x100000 && r <= 0x10FFFD) {
			continue
		}
		if r == '\r' || r == '\n' || r == '\t' || r == ' ' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
				runeCount++
			}
			continue
		}
		if r < 0x20 || r == 0x7f || r == 0xFFFD {
			continue
		}
		if runeCount >= wireTraceMaxPreviewRunes {
			truncated = true
			break
		}
		b.WriteRune(r)
		prevSpace = false
		runeCount++
	}
	out := strings.TrimSpace(b.String())
	if truncated && out != "" {
		return out + "…"
	}
	return out
}

// resolveCodexRolloutSegmentsFromDisk discovers ALL chronological rollout segments for threadID:
// both the base rollout (`*<tid>.jsonl`) and any continuation segments (`*<tid>_*.jsonl`)
// that Codex writes across day boundaries, resumes, or size rollovers.
func resolveCodexRolloutSegmentsFromDisk(threadID string, createdAtMs int64) []string {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return nil
	}

	seenPaths := make(map[string]struct{}, 8)
	var out []string
	addPath := func(p string) {
		cp := filepath.Clean(strings.TrimSpace(p))
		if cp == "" || cp == "." {
			return
		}
		if _, dup := seenPaths[cp]; dup {
			return
		}
		if st, err := os.Stat(cp); err == nil && !st.IsDir() {
			seenPaths[cp] = struct{}{}
			out = append(out, cp)
		}
	}

	wireTraceCacheMu.Lock()
	cachedList := append([]string(nil), wireTraceSegmentsByThread[tid]...)
	cachedSingle := wireTracePathByThread[tid]
	didFullScan := wireTraceFullScanDone[tid]
	wireTraceCacheMu.Unlock()

	for _, p := range cachedList {
		addPath(p)
	}
	if cachedSingle != "" {
		addPath(cachedSingle)
	}

	codexHome := strings.TrimSpace(os.Getenv("CODEX_HOME"))
	if codexHome == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			codexHome = filepath.Join(home, ".codex")
		}
	}
	if codexHome != "" {
		sessionsRoot := filepath.Join(codexHome, "sessions")
		patterns := []string{"*" + tid + ".jsonl", "*" + tid + "_*.jsonl"}

		// Always check likely date buckets (createdAt + today/yesterday) in O(1) so newly rolled segments are caught immediately.
		seenDirs := make(map[string]struct{}, 8)
		var candidateTimes []time.Time
		if createdAtMs > 0 {
			t := time.UnixMilli(createdAtMs)
			candidateTimes = append(candidateTimes, t.UTC(), t.Local(), t.UTC().Add(-24*time.Hour), t.UTC().Add(24*time.Hour))
		}
		now := time.Now()
		candidateTimes = append(candidateTimes, now.UTC(), now.Local(), now.UTC().Add(-24*time.Hour))
		for _, ts := range candidateTimes {
			dir := filepath.Join(sessionsRoot, ts.Format("2006"), ts.Format("01"), ts.Format("02"))
			if _, ok := seenDirs[dir]; ok {
				continue
			}
			seenDirs[dir] = struct{}{}
			for _, pat := range patterns {
				if matches, err := filepath.Glob(filepath.Join(dir, pat)); err == nil {
					for _, m := range matches {
						addPath(m)
					}
				}
			}
		}

		// Perform a one-time full YYYY/MM/DD scan per thread if we haven't scanned yet (catches multi-day older base segments!).
		if !didFullScan {
			for _, pat := range patterns {
				if matches, err := filepath.Glob(filepath.Join(sessionsRoot, "*", "*", "*", pat)); err == nil {
					for _, m := range matches {
						addPath(m)
					}
				}
			}
		}
	}

	sortCodexRolloutSegments(out)
	if len(out) > 0 {
		wireTraceCacheMu.Lock()
		wireTraceSegmentsByThread[tid] = append([]string(nil), out...)
		wireTracePathByThread[tid] = out[len(out)-1]
		wireTraceFullScanDone[tid] = true
		wireTraceCacheMu.Unlock()
	}
	return out
}

func wireTraceCacheKey(threadID string, segments []string) string {
	if tid := strings.TrimSpace(threadID); tid != "" {
		return tid
	}
	if len(segments) > 0 {
		return segments[0]
	}
	return ""
}

// LoadCodexWireTrace returns an incremental or full low-level Codex wire & rollout inspection snapshot
// across all chronological rollout segments for the thread, with per-model token, cache, and USD metrics.
func (s *Service) LoadCodexWireTrace(ctx context.Context, sessionID string, afterOffset int64, limit int) (agentproto.CodexWireTraceSnapshot, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return agentproto.CodexWireTraceSnapshot{}, ErrSessionNotFound
	}
	sess, _, ok := s.store.FindSessionAny(sid)
	if !ok {
		return agentproto.CodexWireTraceSnapshot{}, ErrSessionNotFound
	}
	if sess.EffectiveEngine() == agentproto.EngineAntigravity {
		return s.loadAntigravityWireTrace(ctx, sess, afterOffset, limit)
	}
	if limit <= 0 {
		limit = wireTraceDefaultLimit
	}
	if limit > wireTraceMaxRetained {
		limit = wireTraceMaxRetained
	}

	threadID := strings.TrimSpace(sess.ActiveNativeThreadID())
	segments := resolveCodexRolloutSegmentsFromDisk(threadID, sess.CreatedAt)

	// If not found on disk yet, try thread/read on an already-running Codex process (never spawns a new one if idle).
	if len(segments) == 0 && threadID != "" && sess.EffectiveEngine() == agentproto.EngineCodex {
		if drv, ok := s.DriverForEngine(agentproto.EngineCodex); ok && drv != nil {
			if rr, ok := drv.(RolloutPathResolver); ok && rr != nil {
				rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				if rolloutPath, found := rr.ResolveThreadRolloutPath(rpcCtx, threadID); found && strings.TrimSpace(rolloutPath) != "" {
					recordCodexRolloutPath(threadID, rolloutPath)
					segments = resolveCodexRolloutSegmentsFromDisk(threadID, sess.CreatedAt)
				}
				cancel()
			}
		}
	}

	rpcEvents, rpcSeq := snapshotCodexWireRPCs(sid)
	rateTable := usagesvc.LoadEffectiveRateTable(s.stateDir)

	latestPath := ""
	if len(segments) > 0 {
		latestPath = segments[len(segments)-1]
	}
	out := agentproto.CodexWireTraceSnapshot{
		SessionID:   sid,
		ThreadID:    threadID,
		RolloutPath: latestPath,
		RPCSeq:      rpcSeq,
	}

	if len(segments) == 0 {
		out.Reset = true
		rpcEntries := buildRPCTailEntries(rpcEvents, 0)
		out.Entries = rpcEntries
		out.TotalEntries = len(rpcEntries)
		out.Turns = attachRPCToTurnSummaries(nil, rpcEntries)
		out.TotalTurns = len(out.Turns)
		return out, nil
	}

	var totalSize int64
	segSizes := make(map[string]int64, len(segments))
	var maxMtime int64
	for _, seg := range segments {
		st, err := os.Stat(seg)
		if err != nil {
			continue
		}
		segSizes[seg] = st.Size()
		totalSize += st.Size()
		if mt := st.ModTime().UnixNano(); mt > maxMtime {
			maxMtime = mt
		}
	}
	out.FileSize = totalSize

	cacheKey := wireTraceCacheKey(threadID, segments)
	wireTraceCacheMu.Lock()
	state := wireTraceRolloutCache[cacheKey]
	needReset := state == nil
	if !needReset {
		// Reset if an earlier segment appeared before already-parsed segments, or if any segment shrank/truncated.
		if len(state.segmentPaths) > 0 && len(segments) > 0 && segments[0] != state.segmentPaths[0] {
			needReset = true
		}
		for seg, prevOff := range state.segmentOffsets {
			curSz, exists := segSizes[seg]
			if !exists || curSz < prevOff {
				needReset = true
				break
			}
		}
	}
	if needReset {
		state = &codexWireRolloutState{
			threadID:          threadID,
			path:              latestPath,
			segmentOffsets:    make(map[string]int64, len(segments)),
			currentModel:      strings.TrimSpace(sess.UserSelection.Model),
			currentEffort:     strings.TrimSpace(sess.UserSelection.Effort),
			pendingCompactIdx: -1,
			modelStats:        make(map[string]*agentproto.CodexWireModelStats),
		}
		if len(wireTraceRolloutCache) >= 128 {
			clear(wireTraceRolloutCache)
		}
		wireTraceRolloutCache[cacheKey] = state
	}
	state.path = latestPath
	state.segmentPaths = append([]string(nil), segments...)

	needRead := false
	for _, seg := range segments {
		sz := segSizes[seg]
		off := state.segmentOffsets[seg]
		if off < sz || (off == 0 && sz > 0) {
			needRead = true
			_ = advanceCodexRolloutSegmentLocked(state, seg, rateTable)
		}
	}
	if needRead {
		state.modTimeUnixNano = maxMtime
	}
	var sumOffsets int64
	for _, seg := range segments {
		sumOffsets += state.segmentOffsets[seg]
	}
	state.fileOffset = sumOffsets

	// Copy immutable snapshot out under lock.
	out.FileOffset = state.fileOffset
	out.ContextWindow = state.contextWindow
	out.CurrentTokens = state.currentTokens
	out.CompactionCount = state.compactionCount
	out.TotalEntries = state.totalEntries

	models := make([]agentproto.CodexWireModelStats, 0, len(state.modelOrder))
	for _, m := range state.modelOrder {
		if ms := state.modelStats[m]; ms != nil {
			cp := *ms
			if cp.InputTokens > 0 {
				cp.CacheHitRate = float64(cp.CachedInputTokens) / float64(cp.InputTokens)
			}
			out.TotalCostUSD += cp.CostUSD
			out.TotalCacheSaved += cp.CacheSavingsUSD
			models = append(models, cp)
		}
	}
	out.ModelStats = models
	out.Diagnostics, out.SingleModelEstimates = buildCodexWireDiagnosticsAndEstimatesLocked(rateTable, state, models, out.TotalCostUSD)

	// Check if caller already has this exact offset and no reset occurred.
	if afterOffset > 0 && afterOffset == state.fileOffset && !needRead {
		out.Unchanged = true
		wireTraceCacheMu.Unlock()
		return out, nil
	}

	// Return turn-grouped snapshot merged with live Kong RPC events and strictly budgeted below kongd.MaxMessageBytes (1 MiB).
	turnsCopy := snapshotTurnSummariesLocked(state)
	nextSeq := state.nextSeq
	rolloutTotalEntries := state.totalEntries
	wireTraceCacheMu.Unlock()

	rpcEntries := buildRPCTailEntries(rpcEvents, nextSeq)
	turnsWithRPC := attachRPCToTurnSummaries(turnsCopy, rpcEntries)
	out.Reset = true
	out.TotalEntries = rolloutTotalEntries + len(rpcEntries)
	out.TotalTurns = len(turnsWithRPC)
	if len(turnsWithRPC) > wireTraceMaxOverviewTurns {
		turnsWithRPC = turnsWithRPC[len(turnsWithRPC)-wireTraceMaxOverviewTurns:]
	}
	out.Turns = turnsWithRPC
	// Never duplicate raw entries in out.Entries when out.Turns is populated; stay strictly within 700 KiB.
	fitCodexWireTraceSnapshotToBudget(&out, wireTraceMaxResponseBytes)
	return out, nil
}

func estimateSingleModelAcrossBuckets(rateTable usagesvc.RateTable, model string, state *codexWireRolloutState) (costUSD float64, savedUSD float64, ok bool) {
	buckets := []struct {
		b      codexWireTokenBucket
		sample int64
	}{
		{state.tierUnder200, 100_000},
		{state.tier200To272, 250_000},
		{state.tierOver272, 300_000},
	}
	rateKey := model
	if _, found := usagesvc.LookupRate(rateTable, rateKey); !found {
		if alt := usagesvc.AntigravityRateModel(model); alt != "" && alt != model {
			if _, foundAlt := usagesvc.LookupRate(rateTable, alt); foundAlt {
				rateKey = alt
			} else {
				return 0, 0, false
			}
		} else {
			return 0, 0, false
		}
	}
	for _, entry := range buckets {
		if entry.b.uncached == 0 && entry.b.cached == 0 && entry.b.output == 0 {
			continue
		}
		c, s, priced := usagesvc.EstimateTokensCost(rateTable, rateKey, kongproto.TokenTotals{
			UncachedInputTokens: entry.b.uncached,
			CachedInputTokens:   entry.b.cached,
			OutputTokens:        entry.b.output,
			ReasoningTokens:     entry.b.reasoning,
		}, entry.sample)
		if !priced {
			return 0, 0, false
		}
		costUSD += c
		savedUSD += s
	}
	return costUSD, savedUSD, true
}

func normalizeWireModelDedupKey(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndex(m, "/"); idx >= 0 && idx+1 < len(m) {
		m = m[idx+1:]
	}
	return m
}

func buildCodexWireDiagnosticsAndEstimatesLocked(
	rateTable usagesvc.RateTable,
	state *codexWireRolloutState,
	models []agentproto.CodexWireModelStats,
	actualTotalCost float64,
) (agentproto.CodexWireDiagnostics, []agentproto.CodexWireSingleModelEstimate) {
	var diag agentproto.CodexWireDiagnostics
	diag.ModelSwitchCount = state.modelSwitchCount
	diag.SwitchCacheDrops = state.switchCacheDrops
	diag.LowCacheCallCount = state.lowCacheCalls

	var totalTok, pricedTok int64
	var totalCalls int
	for _, ms := range models {
		tok := ms.InputTokens + ms.OutputTokens
		totalTok += tok
		totalCalls += ms.Calls
		isPriced := ms.CostUSD > 0 || (ms.CostSource != "" && ms.CostSource != string(kongproto.CostSourceUnpriced))
		if isPriced {
			pricedTok += tok
		} else {
			diag.HasUnpricedModels = true
		}
	}
	if totalTok > 0 {
		diag.PricedTokenShare = float64(pricedTok) / float64(totalTok)
		if pricedTok == 0 {
			diag.AllUnpriced = true
		}
		if !diag.AllUnpriced && actualTotalCost > 0 {
			denom := float64(pricedTok) / 1_000_000.0
			if denom > 0 {
				diag.EffectiveCostPer1M = actualTotalCost / denom
			}
		}
	} else if len(models) > 0 && diag.HasUnpricedModels {
		diag.AllUnpriced = true
	}

	var activeTurns int
	for _, ts := range state.turns {
		s := ts.summary
		if s.Calls > 0 {
			activeTurns++
		}
		if s.InputTokens >= 10_000 && float64(s.CachedTokens)/float64(s.InputTokens) < 0.70 {
			diag.LowCacheTurnCount++
		}
		if s.ModelSwitched || len(s.Models) > 1 {
			diag.SwitchedTurnCount++
		}
	}
	if activeTurns > 0 {
		diag.AvgCallsPerTurn = float64(totalCalls) / float64(activeTurns)
		if !diag.AllUnpriced {
			diag.AvgCostPerTurnUSD = actualTotalCost / float64(activeTurns)
		}
	}

	if totalTok <= 0 || len(rateTable) == 0 || len(models) < 2 {
		return diag, nil
	}

	seen := make(map[string]bool, len(models))
	estimates := make([]agentproto.CodexWireSingleModelEstimate, 0, len(models))
	totalM := float64(totalTok) / 1_000_000.0

	// Only project onto models that actually ran in this session (never unrelated benchmark models).
	for _, ms := range models {
		key := normalizeWireModelDedupKey(ms.Model)
		if key == "" || seen[key] {
			continue
		}
		estCost, estSaved, ok := estimateSingleModelAcrossBuckets(rateTable, ms.Model, state)
		if !ok {
			continue
		}
		seen[key] = true
		item := agentproto.CodexWireSingleModelEstimate{
			Model:            ms.Model,
			InSession:        true,
			EstCostUSD:       estCost,
			EstCacheSavedUSD: estSaved,
			CostPer1MTokens:  estCost / totalM,
		}
		if !diag.HasUnpricedModels && !diag.AllUnpriced {
			item.HasDelta = true
			item.DeltaUSD = estCost - actualTotalCost
			switch {
			case estCost > actualTotalCost && estCost > 0:
				// Mixed strategy is cheaper than running this model solo: % saved relative to solo baseline.
				item.DeltaPct = (estCost - actualTotalCost) / estCost * 100.0
			case actualTotalCost > estCost && actualTotalCost > 0:
				// Running this model solo is cheaper than mixed: negative % saved relative to actual mixed baseline.
				item.DeltaPct = -(actualTotalCost - estCost) / actualTotalCost * 100.0
			}
		}
		estimates = append(estimates, item)
	}

	return diag, estimates
}
