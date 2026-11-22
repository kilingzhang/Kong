//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/usagesvc"
)

const (
	wireTraceDefaultLimit           = 250
	wireTraceMaxRetained            = 400
	wireTraceMaxRetainedTurnsRaw    = 16
	wireTraceMaxEntriesPerTurn      = 180
	wireTraceMaxOverviewTurns       = 500
	wireTraceMaxContentBytes        = 48 * 1024
	wireTraceOverviewContentCap     = 4 * 1024
	wireTraceOverviewInlineBudget   = 320 * 1024
	wireTraceMaxResponseBytes       = 700 * 1024 // comfortably below kongd.MaxMessageBytes (1 MiB)
	wireTraceMaxPreviewRunes        = 160
	wireTraceMaxRPCRing             = 64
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
	summary           CodexWireTurnSummary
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
	modelStats         map[string]*CodexWireModelStats
	entries            []CodexWireTraceEntry
	turns              []*codexWireTurnState
	totalEntries       int
}

var (
	wireTraceCacheMu          sync.Mutex
	wireTraceRolloutCache     = make(map[string]*codexWireRolloutState)
	wireTracePathByThread     = make(map[string]string)
	wireTraceSegmentsByThread = make(map[string][]string)
	wireTraceFullScanDone     = make(map[string]bool)
	wireTraceRPCMu            sync.Mutex
	wireTraceRPCBySession     = make(map[string][]codexWireRPCEvent)
	wireTraceRPCSeq           uint64
)

func recordCodexRolloutPath(threadID, rolloutPath string) {
	tid := strings.TrimSpace(threadID)
	rp := filepath.Clean(strings.TrimSpace(rolloutPath))
	if tid == "" || rp == "" || rp == "." {
		return
	}
	wireTraceCacheMu.Lock()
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
		cleaned = cleaned[:wireTraceMaxContentBytes] + fmt.Sprintf("\n\n... [truncated for inspector display; full size %d bytes]", rawBytes)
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
func (s *Service) LoadCodexWireTrace(ctx context.Context, sessionID string, afterOffset int64, limit int) (CodexWireTraceSnapshot, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return CodexWireTraceSnapshot{}, ErrSessionNotFound
	}
	sess, _, ok := s.store.FindSessionAny(sid)
	if !ok {
		return CodexWireTraceSnapshot{}, ErrSessionNotFound
	}
	if sess.EffectiveEngine() == EngineAntigravity {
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
	if len(segments) == 0 && threadID != "" && sess.EffectiveEngine() == EngineCodex {
		if proc, _, alive := s.currentProc(); alive && proc != nil && proc.Client != nil {
			rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if resp, err := proc.Client.Thread.Read(rpcCtx, protocol.ThreadReadParams{
				ThreadID:     threadID,
				IncludeTurns: protocol.Ptr(false),
			}); err == nil && resp.Thread.Path != nil && strings.TrimSpace(*resp.Thread.Path) != "" {
				recordCodexRolloutPath(threadID, *resp.Thread.Path)
				segments = resolveCodexRolloutSegmentsFromDisk(threadID, sess.CreatedAt)
			}
			cancel()
		}
	}

	rpcEvents, rpcSeq := snapshotCodexWireRPCs(sid)
	rateTable := usagesvc.LoadEffectiveRateTable(s.stateDir)

	latestPath := ""
	if len(segments) > 0 {
		latestPath = segments[len(segments)-1]
	}
	out := CodexWireTraceSnapshot{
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
			modelStats:        make(map[string]*CodexWireModelStats),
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

	models := make([]CodexWireModelStats, 0, len(state.modelOrder))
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
		c, s, priced := usagesvc.EstimateTokensCost(rateTable, rateKey, usagesvc.TokenTotals{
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
	models []CodexWireModelStats,
	actualTotalCost float64,
) (CodexWireDiagnostics, []CodexWireSingleModelEstimate) {
	var diag CodexWireDiagnostics
	diag.ModelSwitchCount = state.modelSwitchCount
	diag.SwitchCacheDrops = state.switchCacheDrops
	diag.LowCacheCallCount = state.lowCacheCalls

	var totalTok, pricedTok int64
	var totalCalls int
	for _, ms := range models {
		tok := ms.InputTokens + ms.OutputTokens
		totalTok += tok
		totalCalls += ms.Calls
		isPriced := ms.CostUSD > 0 || (ms.CostSource != "" && ms.CostSource != string(usagesvc.CostSourceUnpriced))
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
	estimates := make([]CodexWireSingleModelEstimate, 0, len(models))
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
		item := CodexWireSingleModelEstimate{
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

// LoadCodexWireTraceTurn loads the full chronological wire entries for one specific turn on demand,
// seeking directly to that turn's byte range in its exact rollout segment file if its entries were trimmed.
func (s *Service) LoadCodexWireTraceTurn(ctx context.Context, sessionID string, turnIndex int) (CodexWireTurnDetailResult, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return CodexWireTurnDetailResult{}, ErrSessionNotFound
	}
	sess, _, ok := s.store.FindSessionAny(sid)
	if !ok {
		return CodexWireTurnDetailResult{}, ErrSessionNotFound
	}
	if sess.EffectiveEngine() == EngineAntigravity {
		return s.loadAntigravityWireTraceTurn(ctx, sess, turnIndex)
	}
	threadID := strings.TrimSpace(sess.ActiveNativeThreadID())
	segments := resolveCodexRolloutSegmentsFromDisk(threadID, sess.CreatedAt)
	rpcEvents, _ := snapshotCodexWireRPCs(sid)
	rateTable := usagesvc.LoadEffectiveRateTable(s.stateDir)

	if len(segments) == 0 {
		rpcEntries := buildRPCTailEntries(rpcEvents, 0)
		return CodexWireTurnDetailResult{
			SessionID: sid,
			TurnIndex: turnIndex,
			Entries:   fitWireEntriesToBudget(rpcEntries, wireTraceMaxResponseBytes),
		}, nil
	}

	// Ensure multi-segment rollout cache is up to date.
	cacheKey := wireTraceCacheKey(threadID, segments)
	wireTraceCacheMu.Lock()
	state := wireTraceRolloutCache[cacheKey]
	if state == nil {
		state = &codexWireRolloutState{
			threadID:          threadID,
			path:              segments[len(segments)-1],
			segmentPaths:      append([]string(nil), segments...),
			segmentOffsets:    make(map[string]int64, len(segments)),
			currentModel:      strings.TrimSpace(sess.UserSelection.Model),
			currentEffort:     strings.TrimSpace(sess.UserSelection.Effort),
			pendingCompactIdx: -1,
			modelStats:        make(map[string]*CodexWireModelStats),
		}
		wireTraceRolloutCache[cacheKey] = state
	}
	for _, seg := range segments {
		if st, err := os.Stat(seg); err == nil {
			off := state.segmentOffsets[seg]
			if off < st.Size() || (off == 0 && st.Size() > 0) {
				_ = advanceCodexRolloutSegmentLocked(state, seg, rateTable)
			}
		}
	}

	var found *codexWireTurnState
	for _, ts := range state.turns {
		if ts.summary.Index == turnIndex {
			found = ts
			break
		}
	}
	if found == nil {
		wireTraceCacheMu.Unlock()
		return CodexWireTurnDetailResult{SessionID: sid, TurnIndex: turnIndex}, nil
	}

	turnID := found.summary.TurnID
	startedAt := found.summary.StartedAt
	endedAt := found.summary.EndedAt
	segPath := firstNonEmptyString(found.filePath, segments[len(segments)-1])
	startOff := found.startFileOffset
	endOff := found.endFileOffset
	startLine := found.startLineNo
	startModel := found.startModel
	startEffort := found.startEffort
	startCtx := found.startContextTok
	hasSpan := found.hasFileSpan
	cachedTrimmed := found.summary.EntriesTrimmed
	var entries []CodexWireTraceEntry
	if !cachedTrimmed && len(found.summary.Entries) > 0 {
		entries = append([]CodexWireTraceEntry(nil), found.summary.Entries...)
	}
	nextSeq := state.nextSeq
	wireTraceCacheMu.Unlock()

	if len(entries) == 0 && hasSpan && endOff > startOff {
		entries = readCodexTurnEntriesFromDiskRange(segPath, startOff, endOff, startLine, startModel, startEffort, startCtx, turnIndex, turnID, rateTable)
	}

	// Attach matching RPC events whose timestamps fall in this turn's window.
	rpcEntries := buildRPCTailEntries(rpcEvents, nextSeq)
	for _, rpc := range rpcEntries {
		if startedAt != "" && endedAt != "" && rpc.Timestamp != "" {
			if rpc.Timestamp < startedAt || rpc.Timestamp > endedAt {
				continue
			}
		}
		rc := rpc
		rc.TurnIndex = turnIndex
		rc.TurnID = turnID
		entries = append(entries, rc)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		ti, tj := entries[i].Timestamp, entries[j].Timestamp
		if ti != "" && tj != "" && ti != tj {
			return ti < tj
		}
		return entries[i].Seq < entries[j].Seq
	})
	return CodexWireTurnDetailResult{
		SessionID: sid,
		TurnIndex: turnIndex,
		TurnID:    turnID,
		Entries:   fitWireEntriesToBudget(entries, wireTraceMaxResponseBytes),
	}, nil
}

func readCodexTurnEntriesFromDiskRange(
	rolloutPath string, startOff, endOff int64, startLine int,
	startModel, startEffort string, startCtx int64, turnIndex int, turnID string, rateTable usagesvc.RateTable,
) []CodexWireTraceEntry {
	f, err := os.Open(rolloutPath)
	if err != nil {
		return nil
	}
	defer f.Close()
	if startOff > 0 {
		if _, err := f.Seek(startOff, io.SeekStart); err != nil {
			return nil
		}
	}
	tmp := &codexWireRolloutState{
		path:              rolloutPath,
		lineNo:            max(0, startLine-1),
		currentModel:      startModel,
		currentEffort:     startEffort,
		currentTokens:     startCtx,
		prevLastInput:     startCtx,
		hasPrevLastInput:  startCtx > 0,
		pendingCompactIdx: -1,
		modelStats:        make(map[string]*CodexWireModelStats),
	}
	reader := bufio.NewReaderSize(f, 128*1024)
	pos := startOff
	for pos < endOff {
		line, readErr := reader.ReadBytes('\n')
		if len(line) == 0 {
			break
		}
		tmp.curLineStart = pos
		pos += int64(len(line))
		tmp.curLineEnd = pos
		tmp.lineNo++
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			parseCodexRolloutLineLocked(tmp, trimmed, rateTable)
		}
		if readErr != nil {
			break
		}
	}
	var out []CodexWireTraceEntry
	for _, ts := range tmp.turns {
		for _, e := range ts.summary.Entries {
			e.TurnIndex = turnIndex
			if turnID != "" {
				e.TurnID = turnID
			}
			out = append(out, e)
		}
	}
	return out
}

func truncateWireEntryContent(e *CodexWireTraceEntry, maxBytes int) {
	if maxBytes <= 0 || len(e.Content) <= maxBytes {
		return
	}
	// Preserve UTF-8 boundary cleanly.
	cut := maxBytes
	for cut > 0 && (e.Content[cut]&0xc0) == 0x80 {
		cut--
	}
	e.Content = e.Content[:cut] + fmt.Sprintf("\n\n... [preview capped at %d B; click to load full %d B]", cut, e.RawBytes)
	e.Truncated = true
}

func fitWireEntriesToBudget(entries []CodexWireTraceEntry, maxJSONBytes int) []CodexWireTraceEntry {
	if len(entries) == 0 {
		return nil
	}
	out := append([]CodexWireTraceEntry(nil), entries...)
	// Fast path: check if already under budget.
	if raw, err := json.Marshal(out); err == nil && len(raw) <= maxJSONBytes {
		return out
	}
	// Step 1: progressively cap per-entry Content (16 KiB -> 4 KiB -> 1 KiB -> 512 B).
	for _, capBytes := range []int{16 * 1024, 4 * 1024, 1024, 512} {
		for i := range out {
			truncateWireEntryContent(&out[i], capBytes)
		}
		if raw, err := json.Marshal(out); err == nil && len(raw) <= maxJSONBytes {
			return out
		}
	}
	// Step 2: if still over budget (hundreds of entries in one turn), keep tail entries.
	for len(out) > 10 {
		out = out[len(out)/4:]
		if raw, err := json.Marshal(out); err == nil && len(raw) <= maxJSONBytes {
			return out
		}
	}
	return out
}

func fitCodexWireTraceSnapshotToBudget(snap *CodexWireTraceSnapshot, maxJSONBytes int) {
	if snap == nil || len(snap.Turns) == 0 {
		return
	}
	// 1. Walk turns newest -> oldest, capping overview inline content to 4 KiB and keeping inline entries
	// only while cumulative inline content stays within wireTraceOverviewInlineBudget.
	budget := wireTraceOverviewInlineBudget
	for i := len(snap.Turns) - 1; i >= 0; i-- {
		t := &snap.Turns[i]
		if len(t.Entries) == 0 {
			continue
		}
		var turnBytes int
		for j := range t.Entries {
			truncateWireEntryContent(&t.Entries[j], wireTraceOverviewContentCap)
			turnBytes += len(t.Entries[j].Content) + len(t.Entries[j].Preview) + 280
		}
		if budget >= turnBytes {
			budget -= turnBytes
		} else {
			t.Entries = nil
			t.EntriesTrimmed = true
		}
	}
	// 2. Hard guarantee against kongd.MaxMessageBytes (1 MiB): verify actual encoded JSON length.
	for {
		raw, err := json.Marshal(snap)
		if err != nil || len(raw) <= maxJSONBytes {
			return
		}
		// Trim the oldest turn that still carries inline entries.
		trimmedAny := false
		for i := 0; i < len(snap.Turns); i++ {
			if len(snap.Turns[i].Entries) > 0 {
				snap.Turns[i].Entries = nil
				snap.Turns[i].EntriesTrimmed = true
				trimmedAny = true
				break
			}
		}
		if !trimmedAny {
			// Even metadata alone exceeded cap (extreme turn count): drop oldest turn summaries.
			if len(snap.Turns) <= 20 {
				return
			}
			snap.Turns = snap.Turns[len(snap.Turns)/4:]
		}
	}
}

func snapshotTurnSummariesLocked(state *codexWireRolloutState) []CodexWireTurnSummary {
	if len(state.turns) == 0 {
		return nil
	}
	out := make([]CodexWireTurnSummary, 0, len(state.turns))
	for _, ts := range state.turns {
		cp := ts.summary
		if cp.InputTokens > 0 {
			cp.CacheHitRate = float64(cp.CachedTokens) / float64(cp.InputTokens)
			cp.HasCacheRate = true
		}
		if len(ts.summary.Models) > 0 {
			cp.Models = append([]string(nil), ts.summary.Models...)
		}
		if len(ts.summary.Entries) > 0 {
			cp.Entries = append([]CodexWireTraceEntry(nil), ts.summary.Entries...)
		}
		out = append(out, cp)
	}
	return out
}

func attachRPCToTurnSummaries(turns []CodexWireTurnSummary, rpcEntries []CodexWireTraceEntry) []CodexWireTurnSummary {
	if len(rpcEntries) == 0 {
		return turns
	}
	out := make([]CodexWireTurnSummary, len(turns))
	copy(out, turns)
	if len(out) == 0 {
		out = append(out, CodexWireTurnSummary{
			Index:     0,
			StartedAt: rpcEntries[0].Timestamp,
			Model:     rpcEntries[0].Model,
			Effort:    rpcEntries[0].Effort,
		})
	}
	for _, rpc := range rpcEntries {
		target := len(out) - 1
		if rpc.Timestamp != "" {
			// Prefer the first turn starting at or shortly after the RPC (e.g. thread/resume or turn/start),
			// otherwise attach to the turn whose time span contains rpc.Timestamp.
			for i := range out {
				tStart := out[i].StartedAt
				tEnd := out[i].EndedAt
				if tEnd == "" {
					tEnd = tStart
				}
				if tStart != "" && rpc.Timestamp <= tEnd {
					target = i
					break
				}
			}
		}
		tr := &out[target]
		rpcCopy := rpc
		rpcCopy.TurnIndex = tr.Index
		rpcCopy.TurnID = tr.TurnID
		tr.RPCCount++
		if !tr.EntriesTrimmed {
			tr.Entries = append(tr.Entries, rpcCopy)
			sort.SliceStable(tr.Entries, func(i, j int) bool {
				ti, tj := tr.Entries[i].Timestamp, tr.Entries[j].Timestamp
				if ti != "" && tj != "" && ti != tj {
					return ti < tj
				}
				return tr.Entries[i].Seq < tr.Entries[j].Seq
			})
		}
		if tr.EndedAt == "" || (rpc.Timestamp != "" && rpc.Timestamp > tr.EndedAt) {
			tr.EndedAt = rpc.Timestamp
		}
	}
	return out
}

func buildRPCTailEntries(events []codexWireRPCEvent, baseSeq int) []CodexWireTraceEntry {
	if len(events) == 0 {
		return nil
	}
	out := make([]CodexWireTraceEntry, 0, len(events))
	for i, ev := range events {
		out = append(out, CodexWireTraceEntry{
			ID:        fmt.Sprintf("rpc-%d", ev.seq),
			Seq:       baseSeq + i + 1,
			Timestamp: ev.timestamp,
			Kind:      "rpc",
			Direction: "out",
			Role:      "kong",
			Model:     ev.model,
			Effort:    ev.effort,
			Title:     firstNonEmptyString(ev.title, ev.method),
			Preview:   makeWirePreview(ev.content),
			Content:   ev.content,
			RawBytes:  ev.rawBytes,
		})
	}
	return out
}

func mergeRolloutAndRPCEntries(rolloutEntries, rpcEntries []CodexWireTraceEntry, limit int) []CodexWireTraceEntry {
	if len(rpcEntries) == 0 {
		if len(rolloutEntries) > limit {
			return rolloutEntries[len(rolloutEntries)-limit:]
		}
		return rolloutEntries
	}
	merged := make([]CodexWireTraceEntry, 0, len(rolloutEntries)+len(rpcEntries))
	merged = append(merged, rolloutEntries...)
	merged = append(merged, rpcEntries...)
	sort.SliceStable(merged, func(i, j int) bool {
		ti, tj := merged[i].Timestamp, merged[j].Timestamp
		if ti != "" && tj != "" && ti != tj {
			return ti < tj
		}
		return merged[i].Seq < merged[j].Seq
	})
	if len(merged) > limit {
		merged = merged[len(merged)-limit:]
	}
	return merged
}

func advanceCodexRolloutSegmentLocked(state *codexWireRolloutState, segPath string, rateTable usagesvc.RateTable) error {
	f, err := os.Open(segPath)
	if err != nil {
		return err
	}
	defer f.Close()

	offset := state.segmentOffsets[segPath]
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return err
		}
	}

	state.curFilePath = segPath
	reader := bufio.NewReaderSize(f, 256*1024)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) == 0 {
			if readErr == io.EOF {
				break
			}
			return readErr
		}
		// Only advance past complete newline-terminated JSON lines so partial mid-write lines wait for next tick.
		if line[len(line)-1] != '\n' {
			break
		}
		state.curLineStart = offset
		offset += int64(len(line))
		state.curLineEnd = offset
		state.lineNo++
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			parseCodexRolloutLineLocked(state, trimmed, rateTable)
			if len(state.turns) > 0 {
				lastTurn := state.turns[len(state.turns)-1]
				if !lastTurn.hasFileSpan {
					lastTurn.filePath = segPath
					lastTurn.startFileOffset = state.curLineStart
					lastTurn.startLineNo = state.lineNo
					lastTurn.startModel = state.currentModel
					lastTurn.startEffort = state.currentEffort
					lastTurn.hasFileSpan = true
				}
				if lastTurn.filePath == segPath && state.curLineEnd > lastTurn.endFileOffset {
					lastTurn.endFileOffset = state.curLineEnd
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			state.segmentOffsets[segPath] = offset
			return readErr
		}
	}
	state.segmentOffsets[segPath] = offset
	return nil
}

func ensureActiveTurnLocked(state *codexWireRolloutState, ts string) *codexWireTurnState {
	if len(state.turns) > 0 {
		return state.turns[len(state.turns)-1]
	}
	t := &codexWireTurnState{
		summary: CodexWireTurnSummary{
			Index:     0,
			StartedAt: ts,
			EndedAt:   ts,
			Model:     state.currentModel,
			Effort:    state.currentEffort,
		},
		pendingCompactIdx: -1,
	}
	if state.currentModel != "" {
		t.summary.Models = []string{state.currentModel}
	}
	state.turns = append(state.turns, t)
	return t
}

func startNewTurnLocked(state *codexWireRolloutState, turnID, model, effort, ts string) *codexWireTurnState {
	tid := strings.TrimSpace(turnID)
	if len(state.turns) > 0 {
		cur := state.turns[len(state.turns)-1]
		// If the current turn already matches this turnID, stay in the same turn (e.g. task_started followed by turn_context, or mid-turn model switch).
		if tid != "" && cur.summary.TurnID == tid {
			recordTurnModelLocked(cur, model, effort)
			if ts != "" {
				if cur.summary.StartedAt == "" {
					cur.summary.StartedAt = ts
				}
				cur.summary.EndedAt = ts
			}
			return cur
		}
		// If the current turn has no turnID yet and hasn't had activity yet (e.g. bootstrap turn 0 with 0 items), adopt it as Turn #1.
		if cur.summary.Index == 0 && !cur.hasActivity && len(cur.summary.Entries) == 0 {
			state.nextTurnIndex++
			cur.summary.Index = state.nextTurnIndex
			cur.summary.TurnID = tid
			if ts != "" {
				cur.summary.StartedAt = ts
				cur.summary.EndedAt = ts
			}
			recordTurnModelLocked(cur, model, effort)
			return cur
		}
		// If turn_context arrived without a turn_id right after a turn that hasn't had activity yet (just started), stay in it.
		if tid == "" && cur.summary.Index > 0 && !cur.hasActivity {
			recordTurnModelLocked(cur, model, effort)
			if ts != "" {
				cur.summary.EndedAt = ts
			}
			return cur
		}
	}

	state.nextTurnIndex++
	t := &codexWireTurnState{
		summary: CodexWireTurnSummary{
			Index:     state.nextTurnIndex,
			TurnID:    tid,
			StartedAt: ts,
			EndedAt:   ts,
			Model:     firstNonEmptyString(model, state.currentModel),
			Effort:    firstNonEmptyString(effort, state.currentEffort),
		},
		pendingCompactIdx: -1,
		filePath:          state.curFilePath,
		startFileOffset:   state.curLineStart,
		endFileOffset:     state.curLineEnd,
		startLineNo:       state.lineNo,
		startModel:        firstNonEmptyString(model, state.currentModel),
		startEffort:       firstNonEmptyString(effort, state.currentEffort),
		hasFileSpan:       state.curLineEnd > state.curLineStart,
	}
	if t.summary.Model != "" {
		t.summary.Models = []string{t.summary.Model}
	}
	if state.hasPrevLastInput {
		t.startContextTok = state.prevLastInput
		t.hasStartContext = true
	} else if state.currentTokens > 0 {
		t.startContextTok = state.currentTokens
		t.hasStartContext = true
	}
	state.turns = append(state.turns, t)

	// Retain full raw entries on the most recent wireTraceMaxRetainedTurnsRaw turns; older turns keep summary metrics only.
	if len(state.turns) > wireTraceMaxRetainedTurnsRaw {
		cutoff := len(state.turns) - wireTraceMaxRetainedTurnsRaw
		for i := 0; i < cutoff; i++ {
			if len(state.turns[i].summary.Entries) > 0 {
				state.turns[i].summary.Entries = nil
				state.turns[i].summary.EntriesTrimmed = true
				state.turns[i].pendingCompactIdx = -1
			}
		}
	}
	return t
}

func recordTurnModelLocked(t *codexWireTurnState, model, effort string) {
	if t == nil {
		return
	}
	if m := strings.TrimSpace(model); m != "" {
		t.summary.Model = m
		found := false
		for _, existing := range t.summary.Models {
			if existing == m {
				found = true
				break
			}
		}
		if !found {
			t.summary.Models = append(t.summary.Models, m)
		}
	}
	if ef := strings.TrimSpace(effort); ef != "" {
		t.summary.Effort = ef
	}
}

func isBoilerplateUserPrompt(cleaned string) bool {
	return strings.Contains(cleaned, "# AGENTS.md instructions") ||
		strings.Contains(cleaned, "<environment_context>") ||
		strings.Contains(cleaned, "<kong_scheduler_context>")
}

func parseCodexRolloutLineLocked(state *codexWireRolloutState, raw []byte, rateTable usagesvc.RateTable) {
	var env struct {
		Timestamp string          `json:"timestamp"`
		Type      string          `json:"type"`
		Payload   json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return
	}

	appendEntry := func(e CodexWireTraceEntry) (int, *codexWireTurnState, int) {
		turn := ensureActiveTurnLocked(state, env.Timestamp)
		state.nextSeq++
		e.Seq = state.nextSeq
		e.Line = state.lineNo
		e.Timestamp = env.Timestamp
		e.TurnIndex = turn.summary.Index
		e.TurnID = turn.summary.TurnID
		if e.ID == "" {
			e.ID = fmt.Sprintf("r-%d", e.Seq)
		}
		if e.Model == "" {
			e.Model = state.currentModel
		}
		if e.Effort == "" {
			e.Effort = state.currentEffort
		}
		if env.Timestamp != "" {
			if turn.summary.StartedAt == "" {
				turn.summary.StartedAt = env.Timestamp
			}
			turn.summary.EndedAt = env.Timestamp
		}
		recordTurnModelLocked(turn, e.Model, e.Effort)
		switch e.Kind {
		case "developer":
			turn.summary.DeveloperCount++
			turn.hasActivity = true
		case "user":
			turn.hasActivity = true
			if turn.summary.PromptPreview == "" || (isBoilerplateUserPrompt(turn.summary.PromptPreview) && !isBoilerplateUserPrompt(e.Content)) {
				if !isBoilerplateUserPrompt(e.Content) {
					turn.summary.PromptPreview = makeWirePreview(e.Content)
				} else if turn.summary.PromptPreview == "" {
					turn.summary.PromptPreview = e.Title
				}
			}
		case "tool_call":
			turn.summary.ToolCalls++
			turn.hasActivity = true
		case "tool_output", "assistant":
			turn.hasActivity = true
		case "reasoning":
			turn.summary.ReasoningCount++
			turn.hasActivity = true
		case "compaction":
			turn.summary.CompactionCount++
			turn.hasActivity = true
		}

		state.totalEntries++
		state.entries = append(state.entries, e)
		if len(state.entries) > wireTraceMaxRetained {
			drop := len(state.entries) - wireTraceMaxRetained
			state.entries = state.entries[drop:]
			if state.pendingCompactIdx >= 0 {
				state.pendingCompactIdx -= drop
				if state.pendingCompactIdx < 0 {
					state.pendingCompactIdx = -1
				}
			}
		}

		turnEntryIdx := -1
		if !turn.summary.EntriesTrimmed {
			turn.summary.Entries = append(turn.summary.Entries, e)
			if len(turn.summary.Entries) > wireTraceMaxEntriesPerTurn {
				drop := len(turn.summary.Entries) - wireTraceMaxEntriesPerTurn
				turn.summary.Entries = turn.summary.Entries[drop:]
				if turn.pendingCompactIdx >= 0 {
					turn.pendingCompactIdx -= drop
					if turn.pendingCompactIdx < 0 {
						turn.pendingCompactIdx = -1
					}
				}
			}
			turnEntryIdx = len(turn.summary.Entries) - 1
		}
		return len(state.entries) - 1, turn, turnEntryIdx
	}

	switch env.Type {
	case "turn_context":
		var tc struct {
			TurnID string `json:"turn_id"`
			Model  string `json:"model"`
			Effort string `json:"effort"`
		}
		if json.Unmarshal(env.Payload, &tc) == nil {
			changed := false
			if m := strings.TrimSpace(tc.Model); m != "" {
				if m != state.currentModel {
					changed = true
				}
				state.currentModel = m
			}
			if ef := strings.TrimSpace(tc.Effort); ef != "" {
				if ef != state.currentEffort {
					changed = true
				}
				state.currentEffort = ef
			}
			startNewTurnLocked(state, tc.TurnID, state.currentModel, state.currentEffort, env.Timestamp)
			if changed || state.totalEntries == 0 {
				summary := fmt.Sprintf("model=%s effort=%s", state.currentModel, state.currentEffort)
				appendEntry(CodexWireTraceEntry{
					Kind:      "turn_context",
					Direction: "sys",
					Title:     "turn_context",
					Preview:   summary,
					Content:   summary,
					RawBytes:  len(env.Payload),
				})
			}
		}

	case "compacted":
		var cmp struct {
			ReplacementHistory []json.RawMessage `json:"replacement_history"`
		}
		_ = json.Unmarshal(env.Payload, &cmp)
		state.compactionCount++
		preTok := state.currentTokens
		buckets, fullSummary := summarizeCompactionReplacementHistory(cmp.ReplacementHistory)
		idx, turn, turnIdx := appendEntry(CodexWireTraceEntry{
			Kind:              "compaction",
			Direction:         "sys",
			Title:             fmt.Sprintf("Compaction #%d (%d retained items)", state.compactionCount, len(cmp.ReplacementHistory)),
			Preview:           fmt.Sprintf("pre=%d tokens · %d retained items", preTok, len(cmp.ReplacementHistory)),
			Content:           fullSummary,
			RawBytes:          len(env.Payload),
			CompactionPreTok:  preTok,
			CompactionSummary: buckets,
		})
		state.pendingCompactIdx = idx
		if turn != nil {
			turn.summary.CompactionPreTok = preTok
			turn.pendingCompactIdx = turnIdx
		}
		state.hasPrevLastInput = false

	case "event_msg":
		var ev struct {
			Type   string `json:"type"`
			TurnID string `json:"turn_id"`
			Info   *struct {
				ModelContextWindow int64 `json:"model_context_window"`
				LastTokenUsage     *struct {
					InputTokens           int64 `json:"input_tokens"`
					CachedInputTokens     int64 `json:"cached_input_tokens"`
					OutputTokens          int64 `json:"output_tokens"`
					ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
					TotalTokens           int64 `json:"total_tokens"`
				} `json:"last_token_usage"`
				TotalTokenUsage *struct {
					InputTokens           int64 `json:"input_tokens"`
					CachedInputTokens     int64 `json:"cached_input_tokens"`
					OutputTokens          int64 `json:"output_tokens"`
					ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
					TotalTokens           int64 `json:"total_tokens"`
				} `json:"total_token_usage"`
			} `json:"info"`
		}
		if json.Unmarshal(env.Payload, &ev) != nil {
			return
		}
		if ev.Type == "task_started" {
			startNewTurnLocked(state, ev.TurnID, state.currentModel, state.currentEffort, env.Timestamp)
			return
		}
		if ev.Type != "token_count" || ev.Info == nil {
			return
		}
		turn := ensureActiveTurnLocked(state, env.Timestamp)
		if env.Timestamp != "" {
			turn.summary.EndedAt = env.Timestamp
		}
		if ev.Info.ModelContextWindow > 0 {
			state.contextWindow = ev.Info.ModelContextWindow
		}
		last := ev.Info.LastTokenUsage
		tot := ev.Info.TotalTokenUsage
		applyCompactionPost := func(postTok int64) {
			if state.pendingCompactIdx >= 0 && state.pendingCompactIdx < len(state.entries) {
				e := &state.entries[state.pendingCompactIdx]
				e.CompactionPostTok = postTok
				e.Preview = fmt.Sprintf("%d → %d tokens", e.CompactionPreTok, e.CompactionPostTok)
				recomputeCompactionBucketTokens(e.CompactionSummary, postTok)
				state.pendingCompactIdx = -1
			}
			if turn.pendingCompactIdx >= 0 && turn.pendingCompactIdx < len(turn.summary.Entries) {
				e := &turn.summary.Entries[turn.pendingCompactIdx]
				e.CompactionPostTok = postTok
				e.Preview = fmt.Sprintf("%d → %d tokens", e.CompactionPreTok, e.CompactionPostTok)
				recomputeCompactionBucketTokens(e.CompactionSummary, postTok)
				turn.summary.CompactionPostTok = postTok
				turn.pendingCompactIdx = -1
			}
		}
		if last != nil {
			if last.TotalTokens > 0 {
				state.currentTokens = last.TotalTokens
			} else if last.InputTokens+last.OutputTokens > 0 {
				state.currentTokens = last.InputTokens + last.OutputTokens
			}
			// Synthetic post-compaction token snapshot (last_in=0, last_out=0, total>0).
			if last.InputTokens == 0 && last.OutputTokens == 0 && last.TotalTokens > 0 {
				applyCompactionPost(last.TotalTokens)
				if turn.hasStartContext {
					turn.summary.NetDeltaTokens = last.TotalTokens - turn.startContextTok
				}
				state.prevLastInput = last.TotalTokens
				state.hasPrevLastInput = true
				return
			}
			// If a normal turn token_count arrives after compaction without a synthetic snapshot,
			// record the post-compaction input token count on the compaction entry.
			if last.InputTokens > 0 {
				applyCompactionPost(last.InputTokens)
			}
		}

		// Compute billed delta from cumulative total_token_usage to prevent duplicate token_count double-counting.
		var dIn, dCached, dOut, dReason int64
		if tot != nil && (tot.TotalTokens > 0 || tot.InputTokens > 0 || tot.OutputTokens > 0) {
			if !state.hasPrevTotal {
				if last != nil && last.InputTokens > 0 && tot.InputTokens > last.InputTokens*2 {
					// Defensive guard: if an earlier rollout segment is missing on disk and total_token_usage
					// carries over cumulative history from prior segments, bill only this call's last_token_usage.
					dIn = last.InputTokens
					dCached = last.CachedInputTokens
					dOut = last.OutputTokens
					dReason = last.ReasoningOutputTokens
				} else {
					dIn = tot.InputTokens
					dCached = tot.CachedInputTokens
					dOut = tot.OutputTokens
					dReason = tot.ReasoningOutputTokens
				}
				state.hasPrevTotal = true
			} else if tot.InputTokens > state.prevTotalIn || tot.OutputTokens > state.prevTotalOut {
				dIn = max(0, tot.InputTokens-state.prevTotalIn)
				dCached = max(0, tot.CachedInputTokens-state.prevTotalCached)
				dOut = max(0, tot.OutputTokens-state.prevTotalOut)
				dReason = max(0, tot.ReasoningOutputTokens-state.prevTotalReasoning)
			}
			state.prevTotalIn = max(state.prevTotalIn, tot.InputTokens)
			state.prevTotalCached = max(state.prevTotalCached, tot.CachedInputTokens)
			state.prevTotalOut = max(state.prevTotalOut, tot.OutputTokens)
			state.prevTotalReasoning = max(state.prevTotalReasoning, tot.ReasoningOutputTokens)
		}

		modelKey := firstNonEmptyString(state.currentModel, "unknown")
		var stepCost float64
		if dIn > 0 || dOut > 0 {
			if dCached > dIn {
				dCached = dIn
			}
			uncached := max(0, dIn-dCached)
			rec := usagesvc.UsageRecord{
				Model: modelKey,
				Speed: usagesvc.SpeedStandard,
				Totals: usagesvc.TokenTotals{
					UncachedInputTokens: uncached,
					CachedInputTokens:   dCached,
					OutputTokens:        dOut,
					ReasoningTokens:     dReason,
				},
			}
			priced := usagesvc.PriceRecord(rateTable, rec, nil)
			saved := usagesvc.CacheSavingsUSD(rateTable, rec, nil)
			stepCost = priced.CostUSD

			ms := state.modelStats[modelKey]
			if ms == nil {
				ms = &CodexWireModelStats{Model: modelKey}
				state.modelStats[modelKey] = ms
				state.modelOrder = append(state.modelOrder, modelKey)
			}
			ms.Calls++
			ms.InputTokens += dIn
			ms.UncachedInputTokens += uncached
			ms.CachedInputTokens += dCached
			ms.OutputTokens += dOut
			ms.ReasoningTokens += dReason
			ms.CostUSD += priced.CostUSD
			ms.CacheSavingsUSD += saved
			if ms.CostSource == "" || ms.CostSource == string(usagesvc.CostSourceUnpriced) {
				ms.CostSource = string(priced.CostSource)
			}

			turn.hasActivity = true
			turn.summary.Calls++
			turn.summary.InputTokens += dIn
			turn.summary.UncachedTokens += uncached
			turn.summary.CachedTokens += dCached
			turn.summary.OutputTokens += dOut
			turn.summary.CostUSD += priced.CostUSD
			turn.summary.CacheSavingsUSD += saved
			if turn.summary.CostSource == "" || turn.summary.CostSource == string(usagesvc.CostSourceUnpriced) {
				turn.summary.CostSource = string(priced.CostSource)
			}
			recordTurnModelLocked(turn, modelKey, state.currentEffort)

			// Bucket per-call tokens by prompt size so single-model what-if estimates respect long-context tiers accurately.
			promptSize := dIn
			if last != nil && last.InputTokens > 0 {
				promptSize = last.InputTokens
			}
			var bkt *codexWireTokenBucket
			switch {
			case promptSize > 272_000:
				bkt = &state.tierOver272
			case promptSize > 200_000:
				bkt = &state.tier200To272
			default:
				bkt = &state.tierUnder200
			}
			bkt.uncached += uncached
			bkt.cached += dCached
			bkt.output += dOut
			bkt.reasoning += dReason

			// Track model switches and cache-break diagnostics across consecutive LLM calls.
			callCacheLow := dIn >= 10_000 && float64(dCached)/float64(dIn) < 0.50
			if state.prevCallModel != "" && modelKey != state.prevCallModel {
				state.modelSwitchCount++
				turn.summary.ModelSwitched = true
				if callCacheLow {
					state.switchCacheDrops++
				}
			}
			if state.totalCalls > 0 && callCacheLow {
				state.lowCacheCalls++
			}
			state.prevCallModel = modelKey
			state.totalCalls++
		}

		// Annotate the most recent non-compaction entry with this step's input/cached/delta/cost.
		if last != nil && (last.InputTokens > 0 || last.OutputTokens > 0) {
			var deltaIn int64
			if state.hasPrevLastInput {
				deltaIn = last.InputTokens - state.prevLastInput
			}
			state.prevLastInput = last.InputTokens
			state.hasPrevLastInput = true
			if !turn.hasStartContext {
				turn.startContextTok = last.InputTokens
				turn.hasStartContext = true
			} else {
				turn.summary.NetDeltaTokens = last.InputTokens - turn.startContextTok
			}
			if deltaIn > turn.summary.PeakDeltaTokens {
				turn.summary.PeakDeltaTokens = deltaIn
			}

			annotateTail := func(slice []CodexWireTraceEntry) {
				for i := len(slice) - 1; i >= 0 && i >= len(slice)-4; i-- {
					if slice[i].Kind == "compaction" || slice[i].Kind == "turn_context" {
						continue
					}
					if slice[i].InputTokens == 0 {
						slice[i].InputTokens = last.InputTokens
						slice[i].CachedInputTokens = last.CachedInputTokens
						slice[i].OutputTokens = last.OutputTokens
						slice[i].DeltaInputTokens = deltaIn
						if last.InputTokens > 0 {
							slice[i].CacheHitRate = float64(last.CachedInputTokens) / float64(last.InputTokens)
							slice[i].HasCacheRate = true
						}
						slice[i].CostUSD = stepCost
					}
					break
				}
			}
			annotateTail(state.entries)
			annotateTail(turn.summary.Entries)
		}

	case "response_item":
		var item struct {
			Type      string          `json:"type"`
			Role      string          `json:"role"`
			Name      string          `json:"name"`
			CallID    string          `json:"call_id"`
			Arguments json.RawMessage `json:"arguments"`
			Input     json.RawMessage `json:"input"`
			Output    json.RawMessage `json:"output"`
			Content   json.RawMessage `json:"content"`
			Summary   json.RawMessage `json:"summary"`
		}
		if json.Unmarshal(env.Payload, &item) != nil {
			return
		}
		switch item.Type {
		case "message":
			txt := extractRolloutMessageText(item.Content)
			cleaned, rawLen, trunc := sanitizeWireContent(txt)
			role := strings.ToLower(strings.TrimSpace(item.Role))
			kind := role
			dir := "out"
			title := role
			switch role {
			case "developer":
				kind = "developer"
				dir = "out"
				title = classifyDeveloperTitle(cleaned)
			case "user":
				kind = "user"
				dir = "out"
				title = classifyUserTitle(cleaned)
			case "assistant":
				kind = "assistant"
				dir = "in"
				title = "assistant"
			default:
				if kind == "" {
					kind = "message"
				}
			}
			appendEntry(CodexWireTraceEntry{
				Kind:      kind,
				Direction: dir,
				Role:      role,
				Title:     title,
				Preview:   makeWirePreview(cleaned),
				Content:   cleaned,
				RawBytes:  rawLen,
				Truncated: trunc,
			})

		case "reasoning":
			txt := extractRolloutMessageText(item.Summary)
			if strings.TrimSpace(txt) == "" {
				txt = extractRolloutMessageText(item.Content)
			}
			if strings.TrimSpace(txt) == "" {
				return
			}
			cleaned, rawLen, trunc := sanitizeWireContent(txt)
			appendEntry(CodexWireTraceEntry{
				Kind:      "reasoning",
				Direction: "in",
				Role:      "assistant",
				Title:     "reasoning",
				Preview:   makeWirePreview(cleaned),
				Content:   cleaned,
				RawBytes:  rawLen,
				Truncated: trunc,
			})

		case "function_call", "custom_tool_call":
			rawArgs := string(item.Arguments)
			if strings.TrimSpace(rawArgs) == "" {
				rawArgs = string(item.Input)
			}
			// Unquote JSON-encoded argument string if needed.
			var unquoted string
			if json.Unmarshal([]byte(rawArgs), &unquoted) == nil && unquoted != "" {
				rawArgs = unquoted
			}
			cleaned, rawLen, trunc := sanitizeWireContent(rawArgs)
			appendEntry(CodexWireTraceEntry{
				Kind:      "tool_call",
				Direction: "in",
				Role:      "assistant",
				CallID:    item.CallID,
				ToolName:  item.Name,
				Title:     item.Name,
				Preview:   makeWirePreview(cleaned),
				Content:   cleaned,
				RawBytes:  rawLen,
				Truncated: trunc,
			})

		case "function_call_output", "custom_tool_call_output":
			txt := extractRolloutOutputText(item.Output)
			cleaned, rawLen, trunc := sanitizeWireContent(txt)
			appendEntry(CodexWireTraceEntry{
				Kind:      "tool_output",
				Direction: "out",
				Role:      "tool",
				CallID:    item.CallID,
				ToolName:  item.CallID,
				Title:     "tool_output",
				Preview:   makeWirePreview(cleaned),
				Content:   cleaned,
				RawBytes:  rawLen,
				Truncated: trunc,
			})
		}
	}
}

func extractRolloutMessageText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("[]")) {
		return ""
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return s
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL string `json:"image_url"`
	}
	if json.Unmarshal(trimmed, &parts) == nil {
		if len(parts) == 0 {
			return ""
		}
		var out []string
		for _, p := range parts {
			if p.Text != "" {
				out = append(out, p.Text)
			} else if strings.Contains(p.Type, "image") {
				out = append(out, fmt.Sprintf("[%s: %d chars]", p.Type, len(p.ImageURL)))
			}
		}
		return strings.Join(out, "\n\n")
	}
	return string(trimmed)
}

func extractRolloutOutputText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return extractRolloutMessageText(raw)
}

func classifyDeveloperTitle(txt string) string {
	switch {
	case strings.Contains(txt, "<kong_scheduler_context>"):
		return "developer · kong_scheduler_context"
	case strings.Contains(txt, "## Memory"):
		return "developer · Memory"
	case strings.Contains(txt, "<model_switch>"):
		return "developer · model_switch"
	case strings.Contains(txt, "<skills_instructions>"):
		return "developer · skills_instructions"
	case strings.Contains(txt, "<permissions instructions>"):
		return "developer · permissions"
	default:
		return "developer"
	}
}

func classifyUserTitle(txt string) string {
	switch {
	case strings.Contains(txt, "<kong_scheduler_context>"):
		return "user · kong_scheduler_context"
	case strings.Contains(txt, "# AGENTS.md instructions"):
		return "user · AGENTS.md"
	case strings.Contains(txt, "<environment_context>"):
		return "user · environment_context"
	default:
		return "user"
	}
}

func summarizeCompactionReplacementHistory(items []json.RawMessage) ([]CodexCompactionBucket, string) {
	if len(items) == 0 {
		return nil, "Empty replacement_history"
	}
	type agg struct {
		label string
		count int
		bytes int
	}
	m := make(map[string]*agg)
	totalBytes := 0
	for _, raw := range items {
		var it struct {
			Type             string          `json:"type"`
			Role             string          `json:"role"`
			Content          json.RawMessage `json:"content"`
			EncryptedContent string          `json:"encrypted_content"`
		}
		if json.Unmarshal(raw, &it) != nil {
			continue
		}
		var label string
		var sz int
		if it.Type == "compaction" {
			label = "compaction_encrypted"
			sz = len(it.EncryptedContent)
		} else {
			txt := extractRolloutMessageText(it.Content)
			sz = len(txt)
			switch {
			case strings.Contains(txt, "<kong_scheduler_context>"):
				label = fmt.Sprintf("kong_scheduler_context (%s)", it.Role)
			case strings.Contains(txt, "## Memory") && it.Role == "developer":
				label = "Memory (developer)"
			case strings.Contains(txt, "# AGENTS.md instructions"):
				label = "AGENTS.md (user)"
			case it.Role == "developer":
				label = "other developer"
			case it.Role == "user":
				label = "other user"
			default:
				label = firstNonEmptyString(it.Type, it.Role, "other")
			}
		}
		if sz <= 0 {
			sz = len(raw)
		}
		totalBytes += sz
		a := m[label]
		if a == nil {
			a = &agg{label: label}
			m[label] = a
		}
		a.count++
		a.bytes += sz
	}

	buckets := make([]CodexCompactionBucket, 0, len(m))
	for _, a := range m {
		share := 0.0
		if totalBytes > 0 {
			share = (float64(a.bytes) / float64(totalBytes)) * 100.0
		}
		buckets = append(buckets, CodexCompactionBucket{
			Label:    a.label,
			Count:    a.count,
			Bytes:    a.bytes,
			SharePct: share,
		})
	}
	sort.Slice(buckets, func(i, j int) bool {
		if buckets[i].Bytes != buckets[j].Bytes {
			return buckets[i].Bytes > buckets[j].Bytes
		}
		return buckets[i].Label < buckets[j].Label
	})

	var b strings.Builder
	fmt.Fprintf(&b, "replacement_history breakdown (%d items, %d bytes):\n", len(items), totalBytes)
	for _, bk := range buckets {
		fmt.Fprintf(&b, "- %-34s %3dx  %8d B  (%4.1f%%)\n", bk.Label, bk.Count, bk.Bytes, bk.SharePct)
	}
	return buckets, b.String()
}

func recomputeCompactionBucketTokens(buckets []CodexCompactionBucket, postTokens int64) {
	if postTokens <= 0 || len(buckets) == 0 {
		return
	}
	for i := range buckets {
		buckets[i].EstTokens = int64(float64(postTokens) * (buckets[i].SharePct / 100.0))
	}
}
