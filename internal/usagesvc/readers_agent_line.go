package usagesvc

import (
	"bytes"
	"encoding/json"
	"fmt"
)

func parseAgentLine(line []byte, state *AgentScanState) []UsageRecord {
	var root agentRawLine
	if err := json.Unmarshal(line, &root); err != nil || root.Payload == nil {
		return nil
	}
	payload := root.Payload

	switch root.Type {
	case "session_meta":
		if state.SawSessionMeta {
			return nil
		}
		state.SawSessionMeta = true
		if payload.ID != "" {
			state.SessionID = payload.ID
		} else if payload.SessionID != "" {
			state.SessionID = payload.SessionID
		}
		if payload.ModelProvider != nil {
			state.ModelProvider = *payload.ModelProvider
		}
		if tsMs, ok := parseRawTimestampMs(root.Timestamp); ok && isForkedSessionMetaRaw(payload.ForkedFromID, payload.Source) {
			state.SuppressingForkCopies = true
			state.ForkCopyAnchorMs = tsMs
		}
		return nil

	case "turn_context":
		state.RequestLedgerActive = false
		if payload.Model != nil {
			state.Model = *payload.Model
		}
		if payload.TurnID != "" && payload.Model != nil && *payload.Model != "" {
			state.TurnID = payload.TurnID
		} else {
			state.TurnID = ""
		}
		return nil

	case "token_usage_record":
		return parseAgentTokenUsageRecordLine(root.Timestamp, payload, state)
	}

	if payload.Type == "thread_settings_applied" {
		state.SawThreadSettings = true
		if payload.ThreadSettings != nil {
			state.Speed = agentSpeedFromTier(payload.ThreadSettings.ServiceTier)
		}
		return nil
	}

	if payload.Type != "token_count" || payload.Info == nil {
		return nil
	}
	tsMs, okTS := parseRawTimestampMs(root.Timestamp)
	if !okTS || state.Model == "" {
		return nil
	}
	return parseAgentTokenCountPayload(tsMs, payload.Info, state)
}

func parseAgentTokenUsageRecordLine(rawTS json.RawMessage, payload *agentRawPayload, state *AgentScanState) []UsageRecord {
	tsMs, okTS := parseRawTimestampMs(rawTS)
	u, okU := readAgentRawUsageObj(payload.Usage)
	if !okTS || !okU || state.Model == "" {
		return nil
	}
	if isAgentForkCopy(state, tsMs) {
		return nil
	}
	if payload.ResponseID != "" {
		pending := state.UnreportedRequests
		state.RequestLedgerActive = true
		for _, req := range pending {
			if adv, ok := advanceCodexUsage(state.LastCumulativeUsage, req.Usage); ok {
				state.LastCumulativeUsage = &adv
			}
		}
		if adv, ok := advanceCodexUsage(state.LastCumulativeUsage, u); ok {
			state.LastCumulativeUsage = &adv
		}
		dateAgentBaseline(state, tsMs)
		state.UnreportedRequests = nil
		out := make([]UsageRecord, 0, len(pending)+1)
		for _, req := range pending {
			out = append(out, agentBuildRecord(state, agentUsageRecordInput{
				Usage: req.Usage, TimestampMs: req.TimestampMs, Model: req.Model, TurnID: req.TurnID, Speed: req.Speed, SawThreadSettings: req.SawThreadSettings,
			}))
		}
		dkBytes, _ := json.Marshal([]string{"codex", state.SessionID, payload.ResponseID})
		out = append(out, agentBuildRecord(state, agentUsageRecordInput{
			Usage: u, TimestampMs: tsMs, Model: state.Model, TurnID: state.TurnID, Speed: state.Speed, SawThreadSettings: state.SawThreadSettings, DedupeKey: string(dkBytes),
		}))
		return out
	}
	state.RequestLedgerActive = false
	state.UnreportedRequests = append(state.UnreportedRequests, agentUnreportedRequest{
		TimestampMs:       tsMs,
		Model:             state.Model,
		TurnID:            state.TurnID,
		Speed:             state.Speed,
		SawThreadSettings: state.SawThreadSettings,
		Usage:             u,
	})
	return nil
}

func parseAgentTokenCountPayload(tsMs int64, info *agentTokenInfo, state *AgentScanState) []UsageRecord {
	last, okLast := readAgentRawUsageObj(info.LastTokenUsage)
	rawCum := bytes.TrimSpace(info.TotalTokenUsage)
	hasCum := len(rawCum) > 0 && !bytes.Equal(rawCum, []byte("null"))
	var cum agentTokenUsage
	var okCum bool
	if hasCum {
		var rawCumObj agentRawUsage
		if len(rawCum) > 0 && rawCum[0] == '{' && json.Unmarshal(rawCum, &rawCumObj) == nil {
			cum, okCum = readAgentRawUsageObj(&rawCumObj)
		}
	}

	if isAgentForkCopy(state, tsMs) {
		sig := ""
		if okLast {
			sig = last.signature()
		}
		if okCum {
			rebaseCodexUsage(state, cum, tsMs)
		} else if !hasCum && okLast && sig != state.LastUsageSignature {
			if adv, ok := advanceCodexUsage(state.LastCumulativeUsage, last); ok {
				state.LastCumulativeUsage = &adv
			}
			dateAgentBaseline(state, tsMs)
		}
		state.LastUsageSignature = sig
		return nil
	}

	if state.RequestLedgerActive {
		if okCum {
			rebaseCodexUsage(state, cum, tsMs)
		}
		return nil
	}

	prev := state.LastCumulativeUsage
	var prevCumCopy *agentTokenUsage
	if prev != nil {
		cp := *prev
		prevCumCopy = &cp
	}
	latestCumAt := state.LatestCumulativeAtMs
	pending := state.UnreportedRequests
	if okCum {
		rebaseCodexUsage(state, cum, tsMs)
	}
	if !okLast || (hasCum && !okCum) {
		state.MalformedRecords++
		return nil
	}
	if last.InputTokens+last.OutputTokens == 0 {
		state.LastUsageSignature = ""
		return nil
	}
	if okCum && prevCumCopy != nil && cum.equal(*prevCumCopy) {
		return nil
	}
	if last.TotalTokens != last.InputTokens+last.OutputTokens {
		state.MalformedRecords++
		return nil
	}

	sig := last.signature()
	var unreported []agentUnreportedRequest
	if okCum {
		var ok bool
		unreported, ok = reconcileAgentCumulativeCount(state, agentCumulativeReconcileInput{
			tsMs:        tsMs,
			sig:         sig,
			prevCumCopy: prevCumCopy,
			latestCumAt: latestCumAt,
			cum:         cum,
			last:        last,
			pending:     pending,
		})
		if !ok {
			return nil
		}
	} else {
		if sig == state.LastUsageSignature {
			return nil
		}
		adv, ok := advanceCodexUsage(prevCumCopy, last)
		if !ok {
			state.MalformedRecords++
			return nil
		}
		state.LastCumulativeUsage = &adv
		dateAgentBaseline(state, tsMs)
	}
	state.LastUsageSignature = sig

	out := make([]UsageRecord, 0, len(unreported)+1)
	for _, req := range unreported {
		out = append(out, agentBuildRecord(state, agentUsageRecordInput{
			Usage: req.Usage, TimestampMs: req.TimestampMs, Model: req.Model, TurnID: req.TurnID, Speed: req.Speed, SawThreadSettings: req.SawThreadSettings,
		}))
	}
	out = append(out, agentBuildRecord(state, agentUsageRecordInput{
		Usage: last, TimestampMs: tsMs, Model: state.Model, TurnID: state.TurnID, Speed: state.Speed, SawThreadSettings: state.SawThreadSettings,
	}))
	return out
}

type agentCumulativeReconcileInput struct {
	tsMs        int64
	sig         string
	prevCumCopy *agentTokenUsage
	latestCumAt *int64
	cum         agentTokenUsage
	last        agentTokenUsage
	pending     []agentUnreportedRequest
}

func reconcileAgentCumulativeCount(state *AgentScanState, in agentCumulativeReconcileInput) ([]agentUnreportedRequest, bool) {
	tsMs, sig, prevCumCopy, latestCumAt := in.tsMs, in.sig, in.prevCumCopy, in.latestCumAt
	cum, last, pending := in.cum, in.last, in.pending
	restarted := cum.equal(last)
	seqStart := fmt.Sprintf("%d:%s", tsMs, sig)
	if restarted && seqStart == state.SequenceStartSignature {
		state.LastCumulativeUsage = prevCumCopy
		if latestCumAt == nil {
			state.LatestCumulativeAtMs = nil
		}
		return nil, false
	}
	lowered := prevCumCopy != nil && (cum.InputTokens < prevCumCopy.InputTokens ||
		cum.CachedInputTokens < prevCumCopy.CachedInputTokens ||
		cum.CacheWriteInputTokens < prevCumCopy.CacheWriteInputTokens ||
		cum.OutputTokens < prevCumCopy.OutputTokens ||
		cum.ReasoningOutputTokens < prevCumCopy.ReasoningOutputTokens ||
		cum.TotalTokens < prevCumCopy.TotalTokens)
	rewound := lowered && latestCumAt != nil && tsMs > *latestCumAt
	reconciled := false
	if prevCumCopy == nil || rewound {
		diff := agentTokenUsage{
			InputTokens:           cum.InputTokens - last.InputTokens,
			CachedInputTokens:     cum.CachedInputTokens - last.CachedInputTokens,
			CacheWriteInputTokens: cum.CacheWriteInputTokens - last.CacheWriteInputTokens,
			OutputTokens:          cum.OutputTokens - last.OutputTokens,
			ReasoningOutputTokens: cum.ReasoningOutputTokens - last.ReasoningOutputTokens,
			TotalTokens:           cum.TotalTokens - last.TotalTokens,
		}
		reconciled = diff.valid()
	} else {
		reconciled = cum.InputTokens-prevCumCopy.InputTokens == last.InputTokens &&
			cum.CachedInputTokens-prevCumCopy.CachedInputTokens == last.CachedInputTokens &&
			cum.CacheWriteInputTokens-prevCumCopy.CacheWriteInputTokens == last.CacheWriteInputTokens &&
			cum.OutputTokens-prevCumCopy.OutputTokens == last.OutputTokens &&
			cum.ReasoningOutputTokens-prevCumCopy.ReasoningOutputTokens == last.ReasoningOutputTokens &&
			cum.TotalTokens-prevCumCopy.TotalTokens == last.TotalTokens
	}
	var unreported []agentUnreportedRequest
	if !restarted && !reconciled {
		bridged, okBridge := bridgeUnreportedAgentRequests(prevCumCopy, cum, last, pending)
		if !okBridge {
			replayed := latestCumAt != nil &&
				(tsMs < *latestCumAt || (tsMs == *latestCumAt && lowered && cum.InputTokens+cum.OutputTokens > 0))
			if replayed {
				state.LastCumulativeUsage = prevCumCopy
				if len(pending) > 0 {
					state.UnreportedRequests = pending
				}
			}
			state.MalformedRecords++
			return nil, false
		}
		unreported = bridged
	} else if !restarted && rewound && len(pending) > 0 {
		final := pending[len(pending)-1]
		if final.Usage.equal(last) {
			state.MalformedRecords += max(0, len(pending)-1)
		} else {
			state.MalformedRecords += len(pending)
		}
	}
	if restarted {
		state.SequenceStartSignature = seqStart
	}
	return unreported, true
}
