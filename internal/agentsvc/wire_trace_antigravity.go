//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"hash/fnv"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"kong/internal/usagesvc"
)

type agyWireCachedState struct {
	fingerprint    int64
	dbPath         string
	transcriptPath string
	rolloutState   *codexWireRolloutState
	turns          []agentproto.CodexWireTurnSummary
	modelStats     []agentproto.CodexWireModelStats
	totalCostUSD   float64
	totalSavedUSD  float64
	diagnostics    agentproto.CodexWireDiagnostics
	estimates      []agentproto.CodexWireSingleModelEstimate
	currentTokens  int64
	contextWindow  int64
	compactions    int
	totalEntries   int
	nextSeq        int
}

var (
	agyWireCacheMu sync.Mutex
	//archlint:allow ARCH-GLOBAL-MAP bounded <=128 Antigravity wire inspector parse cache
	agyWireCache = make(map[string]*agyWireCachedState)
)

func (s *Service) antigravityWireCandidateDirs(sess agentproto.Session) []string {
	var dirs []string
	seen := make(map[string]bool)
	addDir := func(d string) {
		clean := strings.TrimSpace(d)
		if clean == "" {
			return
		}
		clean = filepath.Clean(clean)
		if seen[clean] {
			return
		}
		seen[clean] = true
		dirs = append(dirs, clean)
	}

	hist := s.loadLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID)
	addDir(hist.ExternalAppDataDir)
	if profileRoot := s.AntigravityProfileRootDir(); profileRoot != "" {
		addDir(filepath.Join(profileRoot, "antigravity-acp"))
	}

	if s.stateDir != "" {
		if matches, err := filepath.Glob(filepath.Join(s.stateDir, "providers", "antigravity", "*", "antigravity-acp")); err == nil {
			sort.Strings(matches)
			for _, m := range matches {
				addDir(m)
			}
		}
	}

	if configured := strings.TrimSpace(os.Getenv("ANTIGRAVITY_DATA_DIR")); configured != "" &&
		!strings.EqualFold(configured, "none") && !strings.EqualFold(configured, "off") {
		for _, part := range strings.Split(configured, ",") {
			addDir(part)
		}
	}

	homeDir := s.kongCLI.homeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir != "" && !s.envProbes.purePATHOnly {
		for _, name := range []string{"antigravity", "antigravity-cli", "antigravity-ide", "antigravity-backup"} {
			addDir(filepath.Join(homeDir, ".gemini", name))
		}
		addDir(filepath.Join(homeDir, ".config", "antigravity"))
	}
	return dirs
}

func (s *Service) resolveAntigravityWireFiles(sess agentproto.Session, threadID string) (dbPath, transcriptPath string) {
	tid := strings.TrimSpace(threadID)
	if tid == "" || strings.ContainsAny(tid, `/\..`) {
		return "", ""
	}
	dirs := s.antigravityWireCandidateDirs(sess)
	for _, dir := range dirs {
		if dbPath == "" {
			cand := filepath.Join(dir, "conversations", tid+".db")
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				dbPath = cand
			}
		}
		if transcriptPath == "" {
			for _, fileName := range []string{"transcript_full.jsonl", "transcript.jsonl"} {
				cand := filepath.Join(dir, "brain", tid, ".system_generated", "logs", fileName)
				if st, err := os.Stat(cand); err == nil && !st.IsDir() {
					transcriptPath = cand
					break
				}
			}
		}
		if dbPath != "" && transcriptPath != "" {
			break
		}
	}
	return dbPath, transcriptPath
}

// ResolveAntigravityWireFiles resolves conversation DB and transcript paths for a session thread.
func (s *Service) ResolveAntigravityWireFiles(sess agentproto.Session, threadID string) (dbPath, transcriptPath string) {
	return s.resolveAntigravityWireFiles(sess, threadID)
}

func computeAntigravityWireFingerprint(dbPath, transcriptPath string) int64 {
	h := fnv.New64a()
	addStat := func(p string) {
		if p == "" {
			return
		}
		st, err := os.Stat(p)
		if err != nil {
			return
		}
		fmt.Fprintf(h, "%s:%d:%d|", p, st.Size(), st.ModTime().UnixNano())
	}
	addStat(dbPath)
	if dbPath != "" {
		addStat(dbPath + "-wal")
	}
	addStat(transcriptPath)
	v := int64(h.Sum64() & 0x7fffffffffffffff)
	if v == 0 {
		return 1
	}
	return v
}

func cleanAntigravityUserPreview(raw string) string {
	return makeWirePreview(agentproto.UnwrapAntigravityTranscriptUserText(raw))
}

// DefaultAntigravityContextWindow returns the fallback context window in tokens for model.
func DefaultAntigravityContextWindow(model string) int64 {
	return defaultAntigravityContextWindow(model)
}

func defaultAntigravityContextWindow(model string) int64 {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(m, "gemini"):
		return 1_000_000
	case strings.Contains(m, "claude"):
		return 200_000
	case strings.Contains(m, "gpt"):
		return 258_400
	default:
		return 0
	}
}

func (s *Service) buildAntigravityWireCachedState(
	sess agentproto.Session,
	threadID string,
	dbPath string,
	transcriptPath string,
	fp int64,
	rateTable usagesvc.RateTable,
) *agyWireCachedState {
	b := newAgyWireStateBuilder(sess, threadID, dbPath, transcriptPath, rateTable)
	b.parseTranscriptFile(transcriptPath)
	b.foldUnmatchedDBUsages(sess.Title, transcriptPath)

	state := b.state
	state.contextWindow = s.resolveAntigravityContextWindow(sess.ID, state)

	models := make([]agentproto.CodexWireModelStats, 0, len(state.modelOrder))
	var totalCost, totalSaved float64
	for _, m := range state.modelOrder {
		if ms := state.modelStats[m]; ms != nil {
			cp := *ms
			if cp.InputTokens > 0 {
				cp.CacheHitRate = float64(cp.CachedInputTokens) / float64(cp.InputTokens)
			}
			totalCost += cp.CostUSD
			totalSaved += cp.CacheSavingsUSD
			models = append(models, cp)
		}
	}
	diag, estimates := buildCodexWireDiagnosticsAndEstimatesLocked(rateTable, state, models, totalCost)
	turnsCopy := snapshotTurnSummariesLocked(state)

	return &agyWireCachedState{
		fingerprint:    fp,
		dbPath:         dbPath,
		transcriptPath: transcriptPath,
		rolloutState:   state,
		turns:          turnsCopy,
		modelStats:     models,
		totalCostUSD:   totalCost,
		totalSavedUSD:  totalSaved,
		diagnostics:    diag,
		estimates:      estimates,
		currentTokens:  state.currentTokens,
		contextWindow:  state.contextWindow,
		compactions:    state.compactionCount,
		totalEntries:   state.totalEntries,
		nextSeq:        state.nextSeq,
	}
}

func (s *Service) resolveAntigravityContextWindow(sessionID string, state *codexWireRolloutState) int64 {
	var ctxWindow int64
	if live := s.tokenUsageForSession(sessionID); live != nil {
		if live.ModelContextWindow != nil && *live.ModelContextWindow > 0 {
			ctxWindow = *live.ModelContextWindow
		}
		if state.currentTokens == 0 && live.LastTurnTotalTokens > 0 {
			state.currentTokens = live.LastTurnTotalTokens
		}
	}
	if ctxWindow == 0 {
		hist := s.loadLocalHistory(LocalHistoryNamespaceAntigravity, sessionID)
		if hist.TokenUsage != nil && hist.TokenUsage.ModelContextWindow != nil && *hist.TokenUsage.ModelContextWindow > 0 {
			ctxWindow = *hist.TokenUsage.ModelContextWindow
		}
	}
	if ctxWindow == 0 {
		ctxWindow = defaultAntigravityContextWindow(state.currentModel)
	}
	return ctxWindow
}

func formatWireTokensCompactShort(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	format := func(pattern string, divisor float64, unit string) string {
		s := fmt.Sprintf(pattern, float64(n)/divisor) + unit
		if i := strings.LastIndexByte(s, '.'); i >= 0 && s[i+1] == '0' && len(s) == i+3 {
			return s[:i] + s[i+2:]
		}
		return s
	}
	var s string
	switch {
	case n >= 1_000_000_000:
		s = format("%.1f", 1_000_000_000.0, "B")
	case n >= 100_000_000:
		s = format("%.0f", 1_000_000.0, "M")
	case n >= 1_000_000:
		s = format("%.1f", 1_000_000.0, "M")
	case n >= 100_000:
		s = format("%.0f", 1_000.0, "K")
	case n >= 1_000:
		s = format("%.1f", 1_000.0, "K")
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

func (s *Service) loadAntigravityWireTrace(ctx context.Context, sess agentproto.Session, afterOffset int64, limit int) (agentproto.CodexWireTraceSnapshot, error) {
	_ = ctx
	_ = limit
	sid := sess.ID
	threadID := strings.TrimSpace(sess.ActiveNativeThreadID())
	dbPath, transcriptPath := s.resolveAntigravityWireFiles(sess, threadID)
	rpcEvents, rpcSeq := snapshotCodexWireRPCs(sid)
	rateTable := usagesvc.LoadEffectiveRateTable(s.stateDir)

	primaryPath := firstNonEmptyString(transcriptPath, dbPath)
	out := agentproto.CodexWireTraceSnapshot{
		SessionID:   sid,
		ThreadID:    threadID,
		RolloutPath: primaryPath,
		RPCSeq:      rpcSeq,
	}
	if dbPath == "" && transcriptPath == "" {
		if len(rpcEvents) > 0 {
			rpcEntries := buildRPCTailEntries(rpcEvents, 0)
			out.Turns = attachRPCToTurnSummaries(nil, rpcEntries)
			out.TotalTurns = len(out.Turns)
			out.TotalEntries = len(rpcEntries)
			out.Reset = true
			fitCodexWireTraceSnapshotToBudget(&out, wireTraceMaxResponseBytes)
		}
		return out, nil
	}

	fp := computeAntigravityWireFingerprint(dbPath, transcriptPath)
	cacheKey := firstNonEmptyString(threadID, primaryPath)

	agyWireCacheMu.Lock()
	cached := agyWireCache[cacheKey]
	if cached != nil && cached.fingerprint == fp {
		if afterOffset > 0 && afterOffset == fp {
			out.FileOffset = fp
			out.ContextWindow = cached.contextWindow
			out.CurrentTokens = cached.currentTokens
			out.CompactionCount = cached.compactions
			out.TotalCostUSD = cached.totalCostUSD
			out.TotalCacheSaved = cached.totalSavedUSD
			out.ModelStats = append([]agentproto.CodexWireModelStats(nil), cached.modelStats...)
			out.SingleModelEstimates = append([]agentproto.CodexWireSingleModelEstimate(nil), cached.estimates...)
			out.Diagnostics = cached.diagnostics
			out.Unchanged = true
			agyWireCacheMu.Unlock()
			return out, nil
		}
		agyWireCacheMu.Unlock()
	} else {
		agyWireCacheMu.Unlock()
		built := s.buildAntigravityWireCachedState(sess, threadID, dbPath, transcriptPath, fp, rateTable)
		agyWireCacheMu.Lock()
		if len(agyWireCache) >= 128 {
			clear(agyWireCache)
		}
		agyWireCache[cacheKey] = built
		agyWireCacheMu.Unlock()
		cached = built
	}

	turnsCopy := make([]agentproto.CodexWireTurnSummary, len(cached.turns))
	for i := range cached.turns {
		cp := cached.turns[i]
		if len(cp.Models) > 0 {
			cp.Models = append([]string(nil), cp.Models...)
		}
		if len(cp.Entries) > 0 {
			cp.Entries = append([]agentproto.CodexWireTraceEntry(nil), cp.Entries...)
		}
		turnsCopy[i] = cp
	}

	rpcEntries := buildRPCTailEntries(rpcEvents, cached.nextSeq)
	turnsWithRPC := attachRPCToTurnSummaries(turnsCopy, rpcEntries)

	out.FileOffset = fp
	out.ContextWindow = cached.contextWindow
	out.CurrentTokens = cached.currentTokens
	out.CompactionCount = cached.compactions
	out.TotalCostUSD = cached.totalCostUSD
	out.TotalCacheSaved = cached.totalSavedUSD
	out.ModelStats = append([]agentproto.CodexWireModelStats(nil), cached.modelStats...)
	out.SingleModelEstimates = append([]agentproto.CodexWireSingleModelEstimate(nil), cached.estimates...)
	out.Diagnostics = cached.diagnostics
	out.Reset = true
	out.TotalEntries = cached.totalEntries + len(rpcEntries)
	out.TotalTurns = len(turnsWithRPC)
	if len(turnsWithRPC) > wireTraceMaxOverviewTurns {
		turnsWithRPC = turnsWithRPC[len(turnsWithRPC)-wireTraceMaxOverviewTurns:]
	}
	out.Turns = turnsWithRPC
	fitCodexWireTraceSnapshotToBudget(&out, wireTraceMaxResponseBytes)
	return out, nil
}

func (s *Service) loadAntigravityWireTraceTurn(ctx context.Context, sess agentproto.Session, turnIndex int) (agentproto.CodexWireTurnDetailResult, error) {
	_ = ctx
	sid := sess.ID
	threadID := strings.TrimSpace(sess.ActiveNativeThreadID())
	dbPath, transcriptPath := s.resolveAntigravityWireFiles(sess, threadID)
	primaryPath := firstNonEmptyString(transcriptPath, dbPath)
	if dbPath == "" && transcriptPath == "" {
		return agentproto.CodexWireTurnDetailResult{SessionID: sid, TurnIndex: turnIndex}, nil
	}
	fp := computeAntigravityWireFingerprint(dbPath, transcriptPath)
	cacheKey := firstNonEmptyString(threadID, primaryPath)

	agyWireCacheMu.Lock()
	cached := agyWireCache[cacheKey]
	agyWireCacheMu.Unlock()
	if cached == nil || cached.fingerprint != fp {
		rateTable := usagesvc.LoadEffectiveRateTable(s.stateDir)
		cached = s.buildAntigravityWireCachedState(sess, threadID, dbPath, transcriptPath, fp, rateTable)
		agyWireCacheMu.Lock()
		agyWireCache[cacheKey] = cached
		agyWireCacheMu.Unlock()
	}

	for _, tr := range cached.turns {
		if tr.Index == turnIndex {
			return agentproto.CodexWireTurnDetailResult{
				SessionID: sid,
				TurnIndex: turnIndex,
				TurnID:    tr.TurnID,
				Entries:   fitWireEntriesToBudget(tr.Entries, wireTraceMaxResponseBytes),
			}, nil
		}
	}
	return agentproto.CodexWireTurnDetailResult{SessionID: sid, TurnIndex: turnIndex}, nil
}
