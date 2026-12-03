//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"os"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/usagesvc"
)

type agyWireStateBuilder struct {
	state         *codexWireRolloutState
	rateTable     usagesvc.RateTable
	dbUsages      []usagesvc.AntigravityStepUsage
	usagesByStep  map[int][]int
	consumedUsage []bool
	curTurn       *codexWireTurnState
}

type agyWirePendingCall struct {
	id   string
	name string
}

type agyTranscriptToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Args      json.RawMessage `json:"args"`
	Arguments json.RawMessage `json:"arguments"`
}

type agyTranscriptRow struct {
	StepIndex int                     `json:"step_index"`
	Source    string                  `json:"source"`
	Type      string                  `json:"type"`
	Status    string                  `json:"status"`
	CreatedAt string                  `json:"created_at"`
	Content   string                  `json:"content"`
	Thinking  string                  `json:"thinking"`
	Error     string                  `json:"error"`
	ToolCalls []agyTranscriptToolCall `json:"tool_calls"`
}

func newAgyWireStateBuilder(
	sess agentproto.Session,
	threadID, dbPath, transcriptPath string,
	rateTable usagesvc.RateTable,
) *agyWireStateBuilder {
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
		modelStats:        make(map[string]*agentproto.CodexWireModelStats),
	}
	usagesByStep := make(map[int][]int, len(dbUsages))
	for i, u := range dbUsages {
		if u.HasStepIdx {
			idx := int(u.StepIdx)
			usagesByStep[idx] = append(usagesByStep[idx], i)
		}
	}
	return &agyWireStateBuilder{
		state:         state,
		rateTable:     rateTable,
		dbUsages:      dbUsages,
		usagesByStep:  usagesByStep,
		consumedUsage: make([]bool, len(dbUsages)),
	}
}

func (b *agyWireStateBuilder) ensureTurn(ts string) *codexWireTurnState {
	if b.curTurn == nil {
		tsState := &codexWireTurnState{
			summary: agentproto.CodexWireTurnSummary{
				Index:     b.state.nextTurnIndex,
				StartedAt: ts,
				EndedAt:   ts,
				Model:     b.state.currentModel,
				Effort:    b.state.currentEffort,
			},
			pendingCompactIdx: -1,
		}
		b.state.nextTurnIndex++
		b.state.turns = append(b.state.turns, tsState)
		b.curTurn = tsState
	}
	if ts != "" {
		if b.curTurn.summary.StartedAt == "" {
			b.curTurn.summary.StartedAt = ts
		}
		b.curTurn.summary.EndedAt = ts
	}
	return b.curTurn
}

func (b *agyWireStateBuilder) startTurn(ts, promptPreview string) *codexWireTurnState {
	idx := b.state.nextTurnIndex
	if idx == 0 {
		idx = 1
		b.state.nextTurnIndex = 2
	} else {
		b.state.nextTurnIndex++
	}
	tsState := &codexWireTurnState{
		summary: agentproto.CodexWireTurnSummary{
			Index:         idx,
			TurnID:        fmt.Sprintf("agy-turn-%d", idx),
			StartedAt:     ts,
			EndedAt:       ts,
			Model:         b.state.currentModel,
			Effort:        b.state.currentEffort,
			PromptPreview: promptPreview,
		},
		pendingCompactIdx: -1,
	}
	b.state.turns = append(b.state.turns, tsState)
	b.curTurn = tsState
	return tsState
}

func (b *agyWireStateBuilder) applyUsage(turn *codexWireTurnState, u usagesvc.AntigravityStepUsage) (stepIn, stepCached, stepOut, deltaIn int64, stepCost float64, modelKey string) {
	modelKey = firstNonEmptyString(strings.TrimSpace(u.Model), b.state.currentModel, "unknown")
	b.state.currentModel = modelKey
	uncached := max(0, u.Totals.UncachedInputTokens+u.Totals.CacheCreationTokens)
	cached := max(0, u.Totals.CachedInputTokens)
	dIn := uncached + cached
	dOut := max(0, u.Totals.OutputTokens)
	dReason := max(0, u.Totals.ReasoningTokens)
	if dIn == 0 && dOut == 0 {
		return 0, 0, 0, 0, 0, modelKey
	}

	rec := usagesvc.UsageRecord{
		Provider:  kongproto.ProviderAntigravity,
		Model:     modelKey,
		RateModel: u.RateModel,
		Speed:     kongproto.SpeedStandard,
		Totals:    u.Totals,
	}
	priced := usagesvc.PriceRecord(b.rateTable, rec, nil)
	saved := usagesvc.CacheSavingsUSD(b.rateTable, rec, nil)
	stepCost = priced.CostUSD

	ms := b.state.modelStats[modelKey]
	if ms == nil {
		ms = &agentproto.CodexWireModelStats{Model: modelKey}
		b.state.modelStats[modelKey] = ms
		b.state.modelOrder = append(b.state.modelOrder, modelKey)
	}
	ms.Calls++
	ms.InputTokens += dIn
	ms.UncachedInputTokens += uncached
	ms.CachedInputTokens += cached
	ms.OutputTokens += dOut
	ms.ReasoningTokens += dReason
	ms.CostUSD += priced.CostUSD
	ms.CacheSavingsUSD += saved
	if ms.CostSource == "" || ms.CostSource == string(kongproto.CostSourceUnpriced) {
		ms.CostSource = string(priced.CostSource)
	}

	// Context-tier bucketing for accurate single-model all-in projection.
	var bkt *codexWireTokenBucket
	switch {
	case dIn > 272_000:
		bkt = &b.state.tierOver272
	case dIn > 200_000:
		bkt = &b.state.tier200To272
	default:
		bkt = &b.state.tierUnder200
	}
	bkt.uncached += uncached
	bkt.cached += cached
	bkt.output += dOut
	bkt.reasoning += dReason

	callCacheLow := dIn >= 10_000 && float64(cached)/float64(dIn) < 0.50
	if b.state.prevCallModel != "" && modelKey != b.state.prevCallModel {
		b.state.modelSwitchCount++
		if turn != nil {
			turn.summary.ModelSwitched = true
		}
		if callCacheLow {
			b.state.switchCacheDrops++
		}
	}
	if b.state.totalCalls > 0 && callCacheLow {
		b.state.lowCacheCalls++
	}
	b.state.prevCallModel = modelKey
	b.state.totalCalls++

	if b.state.hasPrevLastInput {
		deltaIn = dIn - b.state.prevLastInput
	}
	b.state.prevLastInput = dIn
	b.state.hasPrevLastInput = true
	b.state.currentTokens = dIn + dOut

	if turn != nil {
		turn.hasActivity = true
		turn.summary.Calls++
		turn.summary.InputTokens += dIn
		turn.summary.UncachedTokens += uncached
		turn.summary.CachedTokens += cached
		turn.summary.OutputTokens += dOut
		turn.summary.CostUSD += priced.CostUSD
		turn.summary.CacheSavingsUSD += saved
		if turn.summary.CostSource == "" || turn.summary.CostSource == string(kongproto.CostSourceUnpriced) {
			turn.summary.CostSource = string(priced.CostSource)
		}
		recordTurnModelLocked(turn, modelKey, b.state.currentEffort)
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

func (b *agyWireStateBuilder) appendEntry(turn *codexWireTurnState, e agentproto.CodexWireTraceEntry) {
	b.state.nextSeq++
	e.Seq = b.state.nextSeq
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
	b.state.totalEntries++
}

func (b *agyWireStateBuilder) parseTranscriptFile(transcriptPath string) {
	if transcriptPath == "" {
		return
	}
	f, err := os.Open(transcriptPath)
	if err != nil {
		return
	}
	defer f.Close()
	reader := bufio.NewReaderSize(f, 64*1024)
	var pendingCalls []agyWirePendingCall
	lineNo := 0
	for {
		line, readErr := reader.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			lineNo++
			var row agyTranscriptRow
			if json.Unmarshal(line, &row) == nil {
				b.handleTranscriptRow(lineNo, &row, &pendingCalls)
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			break
		}
	}
}

func (b *agyWireStateBuilder) handleTranscriptRow(lineNo int, row *agyTranscriptRow, pendingCalls *[]agyWirePendingCall) {
	ts := strings.TrimSpace(row.CreatedAt)
	typ := strings.ToUpper(strings.TrimSpace(row.Type))
	switch typ {
	case "USER_INPUT":
		raw := strings.TrimSpace(row.Content)
		if raw == "" {
			return
		}
		*pendingCalls = nil
		if strings.Contains(raw, "<CONTEXT_SUMMARY>") {
			turn := b.ensureTurn(ts)
			b.state.compactionCount++
			cleaned, rawLen, trunc := sanitizeWireContent(raw)
			b.appendEntry(turn, agentproto.CodexWireTraceEntry{
				Line: lineNo, Timestamp: ts, Kind: "compaction", Direction: "in", Role: "system",
				Model: b.state.currentModel, Title: "context_summary",
				Preview: makeWirePreview(cleaned), Content: cleaned, RawBytes: rawLen, Truncated: trunc,
			})
			return
		}
		preview := cleanAntigravityUserPreview(raw)
		turn := b.startTurn(ts, preview)
		cleaned, rawLen, trunc := sanitizeWireContent(raw)
		b.appendEntry(turn, agentproto.CodexWireTraceEntry{
			Line: lineNo, Timestamp: ts, Kind: "user", Direction: "out", Role: "user",
			Model: b.state.currentModel, Title: "user",
			Preview: preview, Content: cleaned, RawBytes: rawLen, Truncated: trunc,
		})
	case "SYSTEM_MESSAGE":
		raw := strings.TrimSpace(row.Content)
		if raw == "" {
			return
		}
		turn := b.ensureTurn(ts)
		cleaned, rawLen, trunc := sanitizeWireContent(raw)
		b.appendEntry(turn, agentproto.CodexWireTraceEntry{
			Line: lineNo, Timestamp: ts, Kind: "developer", Direction: "out", Role: "system",
			Model: b.state.currentModel, Title: classifyDeveloperTitle(cleaned),
			Preview: makeWirePreview(cleaned), Content: cleaned, RawBytes: rawLen, Truncated: trunc,
		})
	case "CHECKPOINT":
		turn := b.ensureTurn(ts)
		b.state.compactionCount++
		cleaned, rawLen, trunc := sanitizeWireContent(row.Content)
		b.appendEntry(turn, agentproto.CodexWireTraceEntry{
			Line: lineNo, Timestamp: ts, Kind: "compaction", Direction: "in", Role: "system",
			Model: b.state.currentModel, Title: "checkpoint",
			Preview: makeWirePreview(cleaned), Content: cleaned, RawBytes: rawLen, Truncated: trunc,
		})
	case "PLANNER_RESPONSE":
		b.handlePlannerResponseRow(lineNo, ts, row, pendingCalls)
	default:
		raw := firstNonEmptyString(strings.TrimSpace(row.Content), strings.TrimSpace(row.Error))
		if raw == "" {
			return
		}
		turn := b.ensureTurn(ts)
		cleaned, rawLen, trunc := sanitizeWireContent(raw)
		callID, toolName := "", ""
		if len(*pendingCalls) > 0 {
			callID = (*pendingCalls)[0].id
			toolName = (*pendingCalls)[0].name
			*pendingCalls = (*pendingCalls)[1:]
		}
		b.appendEntry(turn, agentproto.CodexWireTraceEntry{
			Line: lineNo, Timestamp: ts, Kind: "tool_output", Direction: "out", Role: "tool",
			CallID: callID, ToolName: toolName, Model: b.state.currentModel,
			Title:   firstNonEmptyString(toolName, strings.ToLower(typ), "tool_output"),
			Preview: makeWirePreview(cleaned), Content: cleaned, RawBytes: rawLen, Truncated: trunc,
		})
	}
}

func (b *agyWireStateBuilder) handlePlannerResponseRow(lineNo int, ts string, row *agyTranscriptRow, pendingCalls *[]agyWirePendingCall) {
	turn := b.ensureTurn(ts)
	*pendingCalls = nil

	var stepIn, stepCached, stepOut, deltaIn int64
	var stepCost float64
	stepModel := b.state.currentModel
	for _, uIdx := range b.usagesByStep[row.StepIndex] {
		if b.consumedUsage[uIdx] {
			continue
		}
		b.consumedUsage[uIdx] = true
		sIn, sCached, sOut, dIn, sCost, mKey := b.applyUsage(turn, b.dbUsages[uIdx])
		stepIn += sIn
		stepCached += sCached
		stepOut += sOut
		deltaIn = dIn
		stepCost += sCost
		if mKey != "" {
			stepModel = mKey
		}
	}

	emittedStart := len(turn.summary.Entries)
	if think := strings.TrimSpace(row.Thinking); think != "" {
		cleaned, rawLen, trunc := sanitizeWireContent(think)
		b.appendEntry(turn, agentproto.CodexWireTraceEntry{
			Line: lineNo, Timestamp: ts, Kind: "reasoning", Direction: "in", Role: "assistant",
			Model: stepModel, Title: "reasoning",
			Preview: makeWirePreview(cleaned), Content: cleaned, RawBytes: rawLen, Truncated: trunc,
		})
	}
	for tcIdx, tc := range row.ToolCalls {
		tcID := firstNonEmptyString(strings.TrimSpace(tc.ID), fmt.Sprintf("agy-call-%d-%d", row.StepIndex, tcIdx))
		rawArgs := tc.Args
		if len(rawArgs) == 0 {
			rawArgs = tc.Arguments
		}
		cleaned, rawLen, trunc := sanitizeWireContent(strings.TrimSpace(string(rawArgs)))
		toolName := firstNonEmptyString(strings.TrimSpace(tc.Name), "tool")
		b.appendEntry(turn, agentproto.CodexWireTraceEntry{
			Line: lineNo, Timestamp: ts, Kind: "tool_call", Direction: "in", Role: "assistant",
			CallID: tcID, ToolName: toolName, Model: stepModel, Title: toolName,
			Preview: makeWirePreview(cleaned), Content: cleaned, RawBytes: rawLen, Truncated: trunc,
		})
		*pendingCalls = append(*pendingCalls, agyWirePendingCall{id: tcID, name: toolName})
	}
	if text := strings.TrimSpace(row.Content); text != "" {
		cleaned, rawLen, trunc := sanitizeWireContent(text)
		b.appendEntry(turn, agentproto.CodexWireTraceEntry{
			Line: lineNo, Timestamp: ts, Kind: "assistant", Direction: "in", Role: "assistant",
			Model: stepModel, Title: "assistant",
			Preview: makeWirePreview(cleaned), Content: cleaned, RawBytes: rawLen, Truncated: trunc,
		})
	}
	if len(turn.summary.Entries) > emittedStart && (stepIn > 0 || stepOut > 0) {
		e := &turn.summary.Entries[len(turn.summary.Entries)-1]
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
}

func (b *agyWireStateBuilder) foldUnmatchedDBUsages(sessTitle, transcriptPath string) {
	for i, u := range b.dbUsages {
		if b.consumedUsage[i] {
			continue
		}
		var ts string
		if u.TimestampMs > 0 {
			ts = time.UnixMilli(u.TimestampMs).UTC().Format(time.RFC3339Nano)
		}
		var targetTurn *codexWireTurnState
		if len(b.state.turns) > 0 {
			targetTurn = b.state.turns[len(b.state.turns)-1]
			if ts != "" {
				for _, tr := range b.state.turns {
					if tr.summary.StartedAt != "" && ts >= tr.summary.StartedAt {
						targetTurn = tr
					}
				}
			}
		} else {
			targetTurn = b.startTurn(ts, firstNonEmptyString(sessTitle, u.Model))
		}
		sIn, sCached, sOut, dIn, sCost, mKey := b.applyUsage(targetTurn, u)
		if transcriptPath == "" && (sIn > 0 || sOut > 0) {
			cacheRate := 0.0
			if sIn > 0 {
				cacheRate = float64(sCached) / float64(sIn)
			}
			b.appendEntry(targetTurn, agentproto.CodexWireTraceEntry{
				Timestamp: ts, Kind: "assistant", Direction: "in", Role: "assistant",
				Model: mKey, Title: mKey,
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
}
