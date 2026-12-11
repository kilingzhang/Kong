//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/usagesvc"
	"sort"
	"strings"
)

func parseCodexRolloutLineLocked(state *codexWireRolloutState, raw []byte, rateTable usagesvc.RateTable) {
	var env struct {
		Timestamp string          `json:"timestamp"`
		Type      string          `json:"type"`
		Payload   json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return
	}

	switch env.Type {
	case "turn_context":
		handleRolloutTurnContextLocked(state, env.Timestamp, env.Payload)
	case "compacted":
		handleRolloutCompactedLocked(state, env.Timestamp, env.Payload)
	case "event_msg":
		handleRolloutEventMsgLocked(state, env.Timestamp, env.Payload, rateTable)
	case "response_item":
		handleRolloutResponseItemLocked(state, env.Timestamp, env.Payload)
	}
}

func appendRolloutTraceEntryLocked(state *codexWireRolloutState, ts string, e agentproto.CodexWireTraceEntry) (int, *codexWireTurnState, int) {
	turn := ensureActiveTurnLocked(state, ts)
	state.nextSeq++
	e.Seq = state.nextSeq
	e.Line = state.lineNo
	e.Timestamp = ts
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
	if ts != "" {
		if turn.summary.StartedAt == "" {
			turn.summary.StartedAt = ts
		}
		turn.summary.EndedAt = ts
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

func handleRolloutTurnContextLocked(state *codexWireRolloutState, ts string, payload json.RawMessage) {
	var tc struct {
		TurnID string `json:"turn_id"`
		Model  string `json:"model"`
		Effort string `json:"effort"`
	}
	if json.Unmarshal(payload, &tc) != nil {
		return
	}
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
	startNewTurnLocked(state, tc.TurnID, state.currentModel, state.currentEffort, ts)
	if changed || state.totalEntries == 0 {
		summary := fmt.Sprintf("model=%s effort=%s", state.currentModel, state.currentEffort)
		appendRolloutTraceEntryLocked(state, ts, agentproto.CodexWireTraceEntry{
			Kind:      "turn_context",
			Direction: "sys",
			Title:     "turn_context",
			Preview:   summary,
			Content:   summary,
			RawBytes:  len(payload),
		})
	}
}

func handleRolloutCompactedLocked(state *codexWireRolloutState, ts string, payload json.RawMessage) {
	var cmp struct {
		ReplacementHistory []json.RawMessage `json:"replacement_history"`
	}
	_ = json.Unmarshal(payload, &cmp)
	state.compactionCount++
	preTok := state.currentTokens
	buckets, fullSummary := summarizeCompactionReplacementHistory(cmp.ReplacementHistory)
	idx, turn, turnIdx := appendRolloutTraceEntryLocked(state, ts, agentproto.CodexWireTraceEntry{
		Kind:              "compaction",
		Direction:         "sys",
		Title:             fmt.Sprintf("Compaction #%d (%d retained items)", state.compactionCount, len(cmp.ReplacementHistory)),
		Preview:           fmt.Sprintf("pre=%d tokens · %d retained items", preTok, len(cmp.ReplacementHistory)),
		Content:           fullSummary,
		RawBytes:          len(payload),
		CompactionPreTok:  preTok,
		CompactionSummary: buckets,
	})
	state.pendingCompactIdx = idx
	if turn != nil {
		turn.summary.CompactionPreTok = preTok
		turn.pendingCompactIdx = turnIdx
	}
	state.hasPrevLastInput = false
}

type rolloutTokenSample struct {
	InputTokens           int64 `json:"input_tokens"`
	CachedInputTokens     int64 `json:"cached_input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
	ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
	TotalTokens           int64 `json:"total_tokens"`
}

func handleRolloutEventMsgLocked(state *codexWireRolloutState, ts string, payload json.RawMessage, rateTable usagesvc.RateTable) {
	var ev struct {
		Type   string `json:"type"`
		TurnID string `json:"turn_id"`
		Info   *struct {
			ModelContextWindow int64               `json:"model_context_window"`
			LastTokenUsage     *rolloutTokenSample `json:"last_token_usage"`
			TotalTokenUsage    *rolloutTokenSample `json:"total_token_usage"`
		} `json:"info"`
	}
	if json.Unmarshal(payload, &ev) != nil {
		return
	}
	if ev.Type == "task_started" {
		startNewTurnLocked(state, ev.TurnID, state.currentModel, state.currentEffort, ts)
		return
	}
	if ev.Type != "token_count" || ev.Info == nil {
		return
	}
	turn := ensureActiveTurnLocked(state, ts)
	if ts != "" {
		turn.summary.EndedAt = ts
	}
	if ev.Info.ModelContextWindow > 0 {
		state.contextWindow = ev.Info.ModelContextWindow
	}
	last := ev.Info.LastTokenUsage
	tot := ev.Info.TotalTokenUsage
	if last != nil {
		if last.TotalTokens > 0 {
			state.currentTokens = last.TotalTokens
		} else if last.InputTokens+last.OutputTokens > 0 {
			state.currentTokens = last.InputTokens + last.OutputTokens
		}
		if last.InputTokens == 0 && last.OutputTokens == 0 && last.TotalTokens > 0 {
			applyRolloutCompactionPostLocked(state, turn, last.TotalTokens)
			if turn.hasStartContext {
				turn.summary.NetDeltaTokens = last.TotalTokens - turn.startContextTok
			}
			state.prevLastInput = last.TotalTokens
			state.hasPrevLastInput = true
			return
		}
		if last.InputTokens > 0 {
			applyRolloutCompactionPostLocked(state, turn, last.InputTokens)
		}
	}

	dIn, dCached, dOut, dReason := computeRolloutBilledDeltaLocked(state, last, tot)
	promptSize := dIn
	if last != nil && last.InputTokens > 0 {
		promptSize = last.InputTokens
	}
	stepCost := recordRolloutBilledStepLocked(state, turn, rolloutBilledDelta{
		inTok:      dIn,
		cachedTok:  dCached,
		outTok:     dOut,
		reasonTok:  dReason,
		promptSize: promptSize,
	}, rateTable)
	annotateRolloutLastStepUsageLocked(state, turn, last, stepCost)
}

func applyRolloutCompactionPostLocked(state *codexWireRolloutState, turn *codexWireTurnState, postTok int64) {
	if state.pendingCompactIdx >= 0 && state.pendingCompactIdx < len(state.entries) {
		e := &state.entries[state.pendingCompactIdx]
		e.CompactionPostTok = postTok
		e.Preview = fmt.Sprintf("%s → %s tokens", formatWireTokensCompactShort(e.CompactionPreTok), formatWireTokensCompactShort(e.CompactionPostTok))
		recomputeCompactionBucketTokens(e.CompactionSummary, postTok)
		state.pendingCompactIdx = -1
	}
	if turn.pendingCompactIdx >= 0 && turn.pendingCompactIdx < len(turn.summary.Entries) {
		e := &turn.summary.Entries[turn.pendingCompactIdx]
		e.CompactionPostTok = postTok
		e.Preview = fmt.Sprintf("%s → %s tokens", formatWireTokensCompactShort(e.CompactionPreTok), formatWireTokensCompactShort(e.CompactionPostTok))
		recomputeCompactionBucketTokens(e.CompactionSummary, postTok)
		turn.summary.CompactionPostTok = postTok
		turn.pendingCompactIdx = -1
	}
}

func computeRolloutBilledDeltaLocked(state *codexWireRolloutState, last, tot *rolloutTokenSample) (dIn, dCached, dOut, dReason int64) {
	if tot == nil || (tot.TotalTokens <= 0 && tot.InputTokens <= 0 && tot.OutputTokens <= 0) {
		return 0, 0, 0, 0
	}
	if !state.hasPrevTotal {
		if last != nil && last.InputTokens > 0 && tot.InputTokens > last.InputTokens*2 {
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
	return dIn, dCached, dOut, dReason
}

type rolloutBilledDelta struct {
	inTok      int64
	cachedTok  int64
	outTok     int64
	reasonTok  int64
	promptSize int64
}

func recordRolloutBilledStepLocked(state *codexWireRolloutState, turn *codexWireTurnState, d rolloutBilledDelta, rateTable usagesvc.RateTable) float64 {
	if d.inTok <= 0 && d.outTok <= 0 {
		return 0
	}
	modelKey := firstNonEmptyString(state.currentModel, "unknown")
	dCached := min(d.cachedTok, d.inTok)
	uncached := max(0, d.inTok-dCached)
	rec := usagesvc.UsageRecord{
		Model: modelKey,
		Speed: kongproto.SpeedStandard,
		Totals: kongproto.TokenTotals{
			UncachedInputTokens: uncached,
			CachedInputTokens:   dCached,
			OutputTokens:        d.outTok,
			ReasoningTokens:     d.reasonTok,
		},
	}
	priced := usagesvc.PriceRecord(rateTable, rec, nil)
	saved := usagesvc.CacheSavingsUSD(rateTable, rec, nil)

	ms := state.modelStats[modelKey]
	if ms == nil {
		ms = &agentproto.CodexWireModelStats{Model: modelKey}
		state.modelStats[modelKey] = ms
		state.modelOrder = append(state.modelOrder, modelKey)
	}
	ms.Calls++
	ms.InputTokens += d.inTok
	ms.UncachedInputTokens += uncached
	ms.CachedInputTokens += dCached
	ms.OutputTokens += d.outTok
	ms.ReasoningTokens += d.reasonTok
	ms.CostUSD += priced.CostUSD
	ms.CacheSavingsUSD += saved
	if ms.CostSource == "" || ms.CostSource == string(kongproto.CostSourceUnpriced) {
		ms.CostSource = string(priced.CostSource)
	}

	turn.hasActivity = true
	turn.summary.Calls++
	turn.summary.InputTokens += d.inTok
	turn.summary.UncachedTokens += uncached
	turn.summary.CachedTokens += dCached
	turn.summary.OutputTokens += d.outTok
	turn.summary.CostUSD += priced.CostUSD
	turn.summary.CacheSavingsUSD += saved
	if turn.summary.CostSource == "" || turn.summary.CostSource == string(kongproto.CostSourceUnpriced) {
		turn.summary.CostSource = string(priced.CostSource)
	}
	recordTurnModelLocked(turn, modelKey, state.currentEffort)

	var bkt *codexWireTokenBucket
	switch {
	case d.promptSize > 272_000:
		bkt = &state.tierOver272
	case d.promptSize > 200_000:
		bkt = &state.tier200To272
	default:
		bkt = &state.tierUnder200
	}
	bkt.uncached += uncached
	bkt.cached += dCached
	bkt.output += d.outTok
	bkt.reasoning += d.reasonTok

	callCacheLow := d.inTok >= 10_000 && float64(dCached)/float64(d.inTok) < 0.50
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
	return priced.CostUSD
}

func annotateRolloutLastStepUsageLocked(state *codexWireRolloutState, turn *codexWireTurnState, last *rolloutTokenSample, stepCost float64) {
	if last == nil || (last.InputTokens <= 0 && last.OutputTokens <= 0) {
		return
	}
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

	annotateTail := func(slice []agentproto.CodexWireTraceEntry) {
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

func handleRolloutResponseItemLocked(state *codexWireRolloutState, ts string, payload json.RawMessage) {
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
	if json.Unmarshal(payload, &item) != nil {
		return
	}
	switch item.Type {
	case "message":
		txt := extractRolloutMessageText(item.Content)
		cleaned, rawLen, trunc := sanitizeWireContent(txt)
		role := strings.ToLower(strings.TrimSpace(item.Role))
		kind, dir, title := classifyRolloutMessageRole(role, cleaned)
		appendRolloutTraceEntryLocked(state, ts, agentproto.CodexWireTraceEntry{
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
		appendRolloutTraceEntryLocked(state, ts, agentproto.CodexWireTraceEntry{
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
		var unquoted string
		if json.Unmarshal([]byte(rawArgs), &unquoted) == nil && unquoted != "" {
			rawArgs = unquoted
		}
		cleaned, rawLen, trunc := sanitizeWireContent(rawArgs)
		appendRolloutTraceEntryLocked(state, ts, agentproto.CodexWireTraceEntry{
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
		appendRolloutTraceEntryLocked(state, ts, agentproto.CodexWireTraceEntry{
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

func classifyRolloutMessageRole(role, cleaned string) (kind, dir, title string) {
	switch role {
	case "developer":
		return "developer", "out", classifyDeveloperTitle(cleaned)
	case "user":
		return "user", "out", classifyUserTitle(cleaned)
	case "assistant":
		return "assistant", "in", "assistant"
	default:
		if role == "" {
			return "message", "out", ""
		}
		return role, "out", role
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

func summarizeCompactionReplacementHistory(items []json.RawMessage) ([]agentproto.CodexCompactionBucket, string) {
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

	buckets := make([]agentproto.CodexCompactionBucket, 0, len(m))
	for _, a := range m {
		share := 0.0
		if totalBytes > 0 {
			share = (float64(a.bytes) / float64(totalBytes)) * 100.0
		}
		buckets = append(buckets, agentproto.CodexCompactionBucket{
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

func recomputeCompactionBucketTokens(buckets []agentproto.CodexCompactionBucket, postTokens int64) {
	if postTokens <= 0 || len(buckets) == 0 {
		return
	}
	for i := range buckets {
		buckets[i].EstTokens = int64(float64(postTokens) * (buckets[i].SharePct / 100.0))
	}
}
