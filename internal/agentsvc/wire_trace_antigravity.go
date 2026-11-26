//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/usagesvc"
)

type agyWireCachedState struct {
	fingerprint    int64
	dbPath         string
	transcriptPath string
	rolloutState   *codexWireRolloutState
	turns          []CodexWireTurnSummary
	modelStats     []CodexWireModelStats
	totalCostUSD   float64
	totalSavedUSD  float64
	diagnostics    CodexWireDiagnostics
	estimates      []CodexWireSingleModelEstimate
	currentTokens  int64
	contextWindow  int64
	compactions    int
	totalEntries   int
	nextSeq        int
}

var (
	agyWireCacheMu sync.Mutex
	agyWireCache   = make(map[string]*agyWireCachedState)
)

func (s *Service) antigravityWireCandidateDirs(sess Session) []string {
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

	hist := s.loadLocalHistory(localHistoryNamespaceAntigravity, sess.ID)
	addDir(hist.ExternalAppDataDir)
	addDir(s.antigravityACPDataDir())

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

	homeDir := s.kongCLIHomeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir != "" && !s.purePATHOnly {
		for _, name := range []string{"antigravity", "antigravity-cli", "antigravity-ide", "antigravity-backup"} {
			addDir(filepath.Join(homeDir, ".gemini", name))
		}
		addDir(filepath.Join(homeDir, ".config", "antigravity"))
	}
	return dirs
}

func (s *Service) resolveAntigravityWireFiles(sess Session, threadID string) (dbPath, transcriptPath string) {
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
	return makeWirePreview(unwrapAntigravityTranscriptUserText(raw))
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
	sess Session,
	threadID string,
	dbPath string,
	transcriptPath string,
	fp int64,
	rateTable usagesvc.RateTable,
) *agyWireCachedState {
	var dbUsages []usagesvc.AntigravityStepUsage
	if dbPath != "" {
		if loaded, err := usagesvc.LoadAntigravityConversationUsage(dbPath); err == nil {
			dbUsages = loaded
		}
	}

	state := &codexWireRolloutState{
		threadID:          threadID,
		path:              firstNonEmptyString(transcriptPath, dbPath),
		currentModel:      strings.TrimSpace(sess.UserSelection.Model),
		currentEffort:     strings.TrimSpace(sess.UserSelection.Effort),
		pendingCompactIdx: -1,
		modelStats:        make(map[string]*CodexWireModelStats),
	}

	// Group DB step usages by step_index so PLANNER_RESPONSE steps pair 1:1 with exact token/cache/cost telemetry.
	usagesByStep := make(map[int][]int, len(dbUsages))
	consumedUsage := make([]bool, len(dbUsages))
	for i, u := range dbUsages {
		if u.HasStepIdx {
			idx := int(u.StepIdx)
			usagesByStep[idx] = append(usagesByStep[idx], i)
		}
	}

	var curTurn *codexWireTurnState
	ensureTurn := func(ts string) *codexWireTurnState {
		if curTurn == nil {
			tsState := &codexWireTurnState{
				summary: CodexWireTurnSummary{
					Index:     state.nextTurnIndex,
					StartedAt: ts,
					EndedAt:   ts,
					Model:     state.currentModel,
					Effort:    state.currentEffort,
				},
				pendingCompactIdx: -1,
			}
			state.nextTurnIndex++
			state.turns = append(state.turns, tsState)
			curTurn = tsState
		}
		if ts != "" {
			if curTurn.summary.StartedAt == "" {
				curTurn.summary.StartedAt = ts
			}
			curTurn.summary.EndedAt = ts
		}
		return curTurn
	}

	startTurn := func(ts, promptPreview string) *codexWireTurnState {
		idx := state.nextTurnIndex
		if idx == 0 {
			idx = 1
			state.nextTurnIndex = 2
		} else {
			state.nextTurnIndex++
		}
		tsState := &codexWireTurnState{
			summary: CodexWireTurnSummary{
				Index:         idx,
				TurnID:        fmt.Sprintf("agy-turn-%d", idx),
				StartedAt:     ts,
				EndedAt:       ts,
				Model:         state.currentModel,
				Effort:        state.currentEffort,
				PromptPreview: promptPreview,
			},
			pendingCompactIdx: -1,
		}
		state.turns = append(state.turns, tsState)
		curTurn = tsState
		return tsState
	}

	applyUsage := func(turn *codexWireTurnState, u usagesvc.AntigravityStepUsage) (stepIn, stepCached, stepOut, deltaIn int64, stepCost float64, modelKey string) {
		modelKey = firstNonEmptyString(strings.TrimSpace(u.Model), state.currentModel, "unknown")
		state.currentModel = modelKey
		uncached := max(0, u.Totals.UncachedInputTokens+u.Totals.CacheCreationTokens)
		cached := max(0, u.Totals.CachedInputTokens)
		dIn := uncached + cached
		dOut := max(0, u.Totals.OutputTokens)
		dReason := max(0, u.Totals.ReasoningTokens)
		if dIn == 0 && dOut == 0 {
			return 0, 0, 0, 0, 0, modelKey
		}

		rec := usagesvc.UsageRecord{
			Provider:  usagesvc.ProviderAntigravity,
			Model:     modelKey,
			RateModel: u.RateModel,
			Speed:     usagesvc.SpeedStandard,
			Totals:    u.Totals,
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
		ms.CachedInputTokens += cached
		ms.OutputTokens += dOut
		ms.ReasoningTokens += dReason
		ms.CostUSD += priced.CostUSD
		ms.CacheSavingsUSD += saved
		if ms.CostSource == "" || ms.CostSource == string(usagesvc.CostSourceUnpriced) {
			ms.CostSource = string(priced.CostSource)
		}

		// Context-tier bucketing for accurate single-model all-in projection.
		var bkt *codexWireTokenBucket
		switch {
		case dIn > 272_000:
			bkt = &state.tierOver272
		case dIn > 200_000:
			bkt = &state.tier200To272
		default:
			bkt = &state.tierUnder200
		}
		bkt.uncached += uncached
		bkt.cached += cached
		bkt.output += dOut
		bkt.reasoning += dReason

		callCacheLow := dIn >= 10_000 && float64(cached)/float64(dIn) < 0.50
		if state.prevCallModel != "" && modelKey != state.prevCallModel {
			state.modelSwitchCount++
			if turn != nil {
				turn.summary.ModelSwitched = true
			}
			if callCacheLow {
				state.switchCacheDrops++
			}
		}
		if state.totalCalls > 0 && callCacheLow {
			state.lowCacheCalls++
		}
		state.prevCallModel = modelKey
		state.totalCalls++

		if state.hasPrevLastInput {
			deltaIn = dIn - state.prevLastInput
		}
		state.prevLastInput = dIn
		state.hasPrevLastInput = true
		state.currentTokens = dIn + dOut

		if turn != nil {
			turn.hasActivity = true
			turn.summary.Calls++
			turn.summary.InputTokens += dIn
			turn.summary.UncachedTokens += uncached
			turn.summary.CachedTokens += cached
			turn.summary.OutputTokens += dOut
			turn.summary.CostUSD += priced.CostUSD
			turn.summary.CacheSavingsUSD += saved
			if turn.summary.CostSource == "" || turn.summary.CostSource == string(usagesvc.CostSourceUnpriced) {
				turn.summary.CostSource = string(priced.CostSource)
			}
			recordTurnModelLocked(turn, modelKey, state.currentEffort)
			if !turn.hasStartContext {
				turn.startContextTok = dIn
				turn.hasStartContext = true
			} else {
				turn.summary.NetDeltaTokens = dIn - turn.startContextTok
			}
			if deltaIn > turn.summary.PeakDeltaTokens {
				turn.summary.PeakDeltaTokens = deltaIn
			}
		}

		return dIn, cached, dOut, deltaIn, stepCost, modelKey
	}

	appendEntry := func(turn *codexWireTurnState, e CodexWireTraceEntry) {
		state.nextSeq++
		e.Seq = state.nextSeq
		if e.ID == "" {
			e.ID = fmt.Sprintf("agy-%d", e.Seq)
		}
		if turn != nil {
			e.TurnIndex = turn.summary.Index
			e.TurnID = turn.summary.TurnID
			turn.summary.Entries = append(turn.summary.Entries, e)
			switch e.Kind {
			case "tool_call":
				turn.summary.ToolCalls++
			case "reasoning":
				turn.summary.ReasoningCount++
			case "developer":
				turn.summary.DeveloperCount++
			case "compaction":
				turn.summary.CompactionCount++
			}
		}
		state.totalEntries++
	}

	if transcriptPath != "" {
		if f, err := os.Open(transcriptPath); err == nil {
			scanner := bufio.NewScanner(f)
			scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
			var pendingCalls []struct {
				id   string
				name string
			}
			lineNo := 0
			for scanner.Scan() {
				lineNo++
				var row struct {
					StepIndex int    `json:"step_index"`
					Source    string `json:"source"`
					Type      string `json:"type"`
					Status    string `json:"status"`
					CreatedAt string `json:"created_at"`
					Content   string `json:"content"`
					Thinking  string `json:"thinking"`
					Error     string `json:"error"`
					ToolCalls []struct {
						ID        string          `json:"id"`
						Name      string          `json:"name"`
						Args      json.RawMessage `json:"args"`
						Arguments json.RawMessage `json:"arguments"`
					} `json:"tool_calls"`
				}
				if json.Unmarshal(scanner.Bytes(), &row) != nil {
					continue
				}
				ts := strings.TrimSpace(row.CreatedAt)
				typ := strings.ToUpper(strings.TrimSpace(row.Type))

				switch typ {
				case "USER_INPUT":
					raw := strings.TrimSpace(row.Content)
					if raw == "" {
						continue
					}
					pendingCalls = nil
					// Detect embedded context-summary compaction turn if present.
					if strings.Contains(raw, "<CONTEXT_SUMMARY>") {
						turn := ensureTurn(ts)
						state.compactionCount++
						cleaned, rawLen, trunc := sanitizeWireContent(raw)
						appendEntry(turn, CodexWireTraceEntry{
							Line:      lineNo,
							Timestamp: ts,
							Kind:      "compaction",
							Direction: "in",
							Role:      "system",
							Model:     state.currentModel,
							Title:     "context_summary",
							Preview:   makeWirePreview(cleaned),
							Content:   cleaned,
							RawBytes:  rawLen,
							Truncated: trunc,
						})
						continue
					}
					preview := cleanAntigravityUserPreview(raw)
					turn := startTurn(ts, preview)
					cleaned, rawLen, trunc := sanitizeWireContent(raw)
					appendEntry(turn, CodexWireTraceEntry{
						Line:      lineNo,
						Timestamp: ts,
						Kind:      "user",
						Direction: "out",
						Role:      "user",
						Model:     state.currentModel,
						Title:     "user",
						Preview:   preview,
						Content:   cleaned,
						RawBytes:  rawLen,
						Truncated: trunc,
					})

				case "SYSTEM_MESSAGE":
					raw := strings.TrimSpace(row.Content)
					if raw == "" {
						continue
					}
					turn := ensureTurn(ts)
					cleaned, rawLen, trunc := sanitizeWireContent(raw)
					appendEntry(turn, CodexWireTraceEntry{
						Line:      lineNo,
						Timestamp: ts,
						Kind:      "developer",
						Direction: "out",
						Role:      "system",
						Model:     state.currentModel,
						Title:     classifyDeveloperTitle(cleaned),
						Preview:   makeWirePreview(cleaned),
						Content:   cleaned,
						RawBytes:  rawLen,
						Truncated: trunc,
					})

				case "CHECKPOINT":
					turn := ensureTurn(ts)
					state.compactionCount++
					cleaned, rawLen, trunc := sanitizeWireContent(row.Content)
					appendEntry(turn, CodexWireTraceEntry{
						Line:      lineNo,
						Timestamp: ts,
						Kind:      "compaction",
						Direction: "in",
						Role:      "system",
						Model:     state.currentModel,
						Title:     "checkpoint",
						Preview:   makeWirePreview(cleaned),
						Content:   cleaned,
						RawBytes:  rawLen,
						Truncated: trunc,
					})

				case "PLANNER_RESPONSE":
					turn := ensureTurn(ts)
					pendingCalls = nil

					var stepIn, stepCached, stepOut, deltaIn int64
					var stepCost float64
					stepModel := state.currentModel
					if idxs := usagesByStep[row.StepIndex]; len(idxs) > 0 {
						for _, uIdx := range idxs {
							if consumedUsage[uIdx] {
								continue
							}
							consumedUsage[uIdx] = true
							sIn, sCached, sOut, dIn, sCost, mKey := applyUsage(turn, dbUsages[uIdx])
							stepIn += sIn
							stepCached += sCached
							stepOut += sOut
							deltaIn = dIn
							stepCost += sCost
							if mKey != "" {
								stepModel = mKey
							}
						}
					}

					emittedStart := len(turn.summary.Entries)
					if think := strings.TrimSpace(row.Thinking); think != "" {
						cleaned, rawLen, trunc := sanitizeWireContent(think)
						appendEntry(turn, CodexWireTraceEntry{
							Line:      lineNo,
							Timestamp: ts,
							Kind:      "reasoning",
							Direction: "in",
							Role:      "assistant",
							Model:     stepModel,
							Title:     "reasoning",
							Preview:   makeWirePreview(cleaned),
							Content:   cleaned,
							RawBytes:  rawLen,
							Truncated: trunc,
						})
					}
					for tcIdx, tc := range row.ToolCalls {
						tcID := firstNonEmptyString(strings.TrimSpace(tc.ID), fmt.Sprintf("agy-call-%d-%d", row.StepIndex, tcIdx))
						rawArgs := tc.Args
						if len(rawArgs) == 0 {
							rawArgs = tc.Arguments
						}
						argsStr := strings.TrimSpace(string(rawArgs))
						cleaned, rawLen, trunc := sanitizeWireContent(argsStr)
						toolName := firstNonEmptyString(strings.TrimSpace(tc.Name), "tool")
						appendEntry(turn, CodexWireTraceEntry{
							Line:      lineNo,
							Timestamp: ts,
							Kind:      "tool_call",
							Direction: "in",
							Role:      "assistant",
							CallID:    tcID,
							ToolName:  toolName,
							Model:     stepModel,
							Title:     toolName,
							Preview:   makeWirePreview(cleaned),
							Content:   cleaned,
							RawBytes:  rawLen,
							Truncated: trunc,
						})
						pendingCalls = append(pendingCalls, struct {
							id   string
							name string
						}{id: tcID, name: toolName})
					}
					if text := strings.TrimSpace(row.Content); text != "" {
						cleaned, rawLen, trunc := sanitizeWireContent(text)
						appendEntry(turn, CodexWireTraceEntry{
							Line:      lineNo,
							Timestamp: ts,
							Kind:      "assistant",
							Direction: "in",
							Role:      "assistant",
							Model:     stepModel,
							Title:     "assistant",
							Preview:   makeWirePreview(cleaned),
							Content:   cleaned,
							RawBytes:  rawLen,
							Truncated: trunc,
						})
					}

					// Annotate the tail entry emitted by this planner step with its exact token/cache/cost telemetry.
					if len(turn.summary.Entries) > emittedStart && (stepIn > 0 || stepOut > 0) {
						lastIdx := len(turn.summary.Entries) - 1
						e := &turn.summary.Entries[lastIdx]
						e.InputTokens = stepIn
						e.CachedInputTokens = stepCached
						e.OutputTokens = stepOut
						e.DeltaInputTokens = deltaIn
						if stepIn > 0 {
							e.CacheHitRate = float64(stepCached) / float64(stepIn)
							e.HasCacheRate = true
						}
						e.CostUSD = stepCost
					}

				default:
					raw := strings.TrimSpace(row.Content)
					if raw == "" && strings.TrimSpace(row.Error) != "" {
						raw = strings.TrimSpace(row.Error)
					}
					if raw == "" {
						continue
					}
					turn := ensureTurn(ts)
					cleaned, rawLen, trunc := sanitizeWireContent(raw)
					callID := ""
					toolName := ""
					if len(pendingCalls) > 0 {
						callID = pendingCalls[0].id
						toolName = pendingCalls[0].name
						pendingCalls = pendingCalls[1:]
					}
					appendEntry(turn, CodexWireTraceEntry{
						Line:      lineNo,
						Timestamp: ts,
						Kind:      "tool_output",
						Direction: "out",
						Role:      "tool",
						CallID:    callID,
						ToolName:  toolName,
						Model:     state.currentModel,
						Title:     firstNonEmptyString(toolName, strings.ToLower(typ), "tool_output"),
						Preview:   makeWirePreview(cleaned),
						Content:   cleaned,
						RawBytes:  rawLen,
						Truncated: trunc,
					})
				}
			}
			_ = f.Close()
		}
	}

	// Fold any DB usage steps that were not matched by a transcript PLANNER_RESPONSE
	// (e.g. when transcript_full.jsonl is absent or lags behind SQLite WAL).
	for i, u := range dbUsages {
		if consumedUsage[i] {
			continue
		}
		var ts string
		if u.TimestampMs > 0 {
			ts = time.UnixMilli(u.TimestampMs).UTC().Format(time.RFC3339Nano)
		}
		var targetTurn *codexWireTurnState
		if len(state.turns) > 0 {
			targetTurn = state.turns[len(state.turns)-1]
			if ts != "" {
				for _, tr := range state.turns {
					if tr.summary.StartedAt != "" && ts >= tr.summary.StartedAt {
						targetTurn = tr
					}
				}
			}
		} else {
			targetTurn = startTurn(ts, firstNonEmptyString(sess.Title, u.Model))
		}
		sIn, sCached, sOut, dIn, sCost, mKey := applyUsage(targetTurn, u)
		if transcriptPath == "" && (sIn > 0 || sOut > 0) {
			cacheRate := 0.0
			if sIn > 0 {
				cacheRate = float64(sCached) / float64(sIn)
			}
			appendEntry(targetTurn, CodexWireTraceEntry{
				Timestamp:         ts,
				Kind:              "assistant",
				Direction:         "in",
				Role:              "assistant",
				Model:             mKey,
				Title:             mKey,
				Preview:           fmt.Sprintf("in %s · cached %s · out %s", formatWireTokensCompactShort(sIn), formatWireTokensCompactShort(sCached), formatWireTokensCompactShort(sOut)),
				InputTokens:       sIn,
				CachedInputTokens: sCached,
				OutputTokens:      sOut,
				DeltaInputTokens:  dIn,
				CacheHitRate:      cacheRate,
				HasCacheRate:      sIn > 0,
				CostUSD:           sCost,
			})
		}
	}

	// Resolve context window from live token usage, persisted history, or model default.
	var ctxWindow int64
	if live := s.tokenUsageForSession(sess.ID); live != nil {
		if live.ModelContextWindow != nil && *live.ModelContextWindow > 0 {
			ctxWindow = *live.ModelContextWindow
		}
		if state.currentTokens == 0 && live.LastTurnTotalTokens > 0 {
			state.currentTokens = live.LastTurnTotalTokens
		}
	}
	if ctxWindow == 0 {
		hist := s.loadLocalHistory(localHistoryNamespaceAntigravity, sess.ID)
		if hist.TokenUsage != nil && hist.TokenUsage.ModelContextWindow != nil && *hist.TokenUsage.ModelContextWindow > 0 {
			ctxWindow = *hist.TokenUsage.ModelContextWindow
		}
	}
	if ctxWindow == 0 {
		ctxWindow = defaultAntigravityContextWindow(state.currentModel)
	}
	state.contextWindow = ctxWindow

	models := make([]CodexWireModelStats, 0, len(state.modelOrder))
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

func formatWireTokensCompactShort(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000.0)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000.0)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func (s *Service) loadAntigravityWireTrace(ctx context.Context, sess Session, afterOffset int64, limit int) (CodexWireTraceSnapshot, error) {
	_ = ctx
	_ = limit
	sid := sess.ID
	threadID := strings.TrimSpace(sess.ActiveNativeThreadID())
	dbPath, transcriptPath := s.resolveAntigravityWireFiles(sess, threadID)
	rpcEvents, rpcSeq := snapshotCodexWireRPCs(sid)
	rateTable := usagesvc.LoadEffectiveRateTable(s.stateDir)

	primaryPath := firstNonEmptyString(transcriptPath, dbPath)
	out := CodexWireTraceSnapshot{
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
			out.ModelStats = append([]CodexWireModelStats(nil), cached.modelStats...)
			out.SingleModelEstimates = append([]CodexWireSingleModelEstimate(nil), cached.estimates...)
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
		agyWireCache[cacheKey] = built
		agyWireCacheMu.Unlock()
		cached = built
	}

	turnsCopy := make([]CodexWireTurnSummary, len(cached.turns))
	for i := range cached.turns {
		cp := cached.turns[i]
		if len(cp.Models) > 0 {
			cp.Models = append([]string(nil), cp.Models...)
		}
		if len(cp.Entries) > 0 {
			cp.Entries = append([]CodexWireTraceEntry(nil), cp.Entries...)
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
	out.ModelStats = append([]CodexWireModelStats(nil), cached.modelStats...)
	out.SingleModelEstimates = append([]CodexWireSingleModelEstimate(nil), cached.estimates...)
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

func (s *Service) loadAntigravityWireTraceTurn(ctx context.Context, sess Session, turnIndex int) (CodexWireTurnDetailResult, error) {
	_ = ctx
	sid := sess.ID
	threadID := strings.TrimSpace(sess.ActiveNativeThreadID())
	dbPath, transcriptPath := s.resolveAntigravityWireFiles(sess, threadID)
	primaryPath := firstNonEmptyString(transcriptPath, dbPath)
	if dbPath == "" && transcriptPath == "" {
		return CodexWireTurnDetailResult{SessionID: sid, TurnIndex: turnIndex}, nil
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
			return CodexWireTurnDetailResult{
				SessionID: sid,
				TurnIndex: turnIndex,
				TurnID:    tr.TurnID,
				Entries:   fitWireEntriesToBudget(tr.Entries, wireTraceMaxResponseBytes),
			}, nil
		}
	}
	return CodexWireTurnDetailResult{SessionID: sid, TurnIndex: turnIndex}, nil
}
