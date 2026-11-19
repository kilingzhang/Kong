package usagesvc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

const (
	transcriptReadBufSize = 256 * 1024
	maxMarkerLineBytes    = 16 * 1024 * 1024
	guardHashWindowBytes  = 64
	forkCopyMaxGapMs      = 1000
	grokCostTicksPerUSD   = 10_000_000_000.0
)

// UsageRecord is one normalized token/cost usage event extracted from a transcript.
type UsageRecord struct {
	Provider                    ProviderKind `json:"p"`
	TimestampMs                 int64        `json:"ts"`
	Model                       string       `json:"m"`
	RateModel                   string       `json:"rm,omitempty"`
	SessionID                   string       `json:"sid,omitempty"`
	Totals                      TokenTotals  `json:"t"`
	CacheCreation1hTokens       int64        `json:"c1h,omitempty"`
	ReportedCostUSD             *float64     `json:"cost,omitempty"`
	Speed                       Speed        `json:"sp,omitempty"`
	DedupeKey                   string       `json:"dk,omitempty"`
	UnresolvedServiceTierTurnID string       `json:"utid,omitempty"`
}

// codexTokenUsage mirrors Codex rollout usage objects.
type agentTokenUsage struct {
	InputTokens           int64 `json:"input_tokens"`
	CachedInputTokens     int64 `json:"cached_input_tokens"`
	CacheWriteInputTokens int64 `json:"cache_write_input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
	ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
	TotalTokens           int64 `json:"total_tokens"`
}

func (u agentTokenUsage) valid() bool {
	return u.InputTokens >= 0 &&
		u.CachedInputTokens >= 0 &&
		u.CacheWriteInputTokens >= 0 &&
		u.OutputTokens >= 0 &&
		u.ReasoningOutputTokens >= 0 &&
		u.TotalTokens >= 0 &&
		u.CachedInputTokens+u.CacheWriteInputTokens <= u.InputTokens &&
		u.ReasoningOutputTokens <= u.OutputTokens &&
		u.TotalTokens >= u.InputTokens+u.OutputTokens
}

func (u agentTokenUsage) signature() string {
	return fmt.Sprintf("%d:%d:%d:%d:%d:%d",
		u.InputTokens, u.CachedInputTokens, u.CacheWriteInputTokens,
		u.OutputTokens, u.ReasoningOutputTokens, u.TotalTokens)
}

func (u agentTokenUsage) equal(o agentTokenUsage) bool {
	return u == o
}

type agentUnreportedRequest struct {
	TimestampMs       int64           `json:"ts"`
	Model             string          `json:"m"`
	TurnID            string          `json:"tid,omitempty"`
	Speed             Speed           `json:"sp"`
	SawThreadSettings bool            `json:"sts"`
	Usage             agentTokenUsage `json:"u"`
}

// CodexScanState persists carry-forward rollout attribution across incremental reads.
type AgentScanState struct {
	Model                  string                   `json:"model,omitempty"`
	Speed                  Speed                    `json:"speed,omitempty"`
	SessionID              string                   `json:"sessionId,omitempty"`
	LastUsageSignature     string                   `json:"lastUsageSig,omitempty"`
	LastCumulativeUsage    *agentTokenUsage         `json:"lastCumUsage,omitempty"`
	SequenceStartSignature string                   `json:"seqStartSig,omitempty"`
	LatestCumulativeAtMs   *int64                   `json:"latestCumAtMs,omitempty"`
	UnreportedRequests     []agentUnreportedRequest `json:"unreported,omitempty"`
	RequestLedgerActive    bool                     `json:"ledgerActive,omitempty"`
	MalformedRecords       int                      `json:"malformed,omitempty"`
	SawSessionMeta         bool                     `json:"sawMeta,omitempty"`
	ModelProvider          string                   `json:"modelProvider,omitempty"`
	TurnID                 string                   `json:"turnId,omitempty"`
	SawThreadSettings      bool                     `json:"sawThreadSettings,omitempty"`
	SuppressingForkCopies  bool                     `json:"suppressFork,omitempty"`
	ForkCopyAnchorMs       int64                    `json:"forkAnchorMs,omitempty"`
}

func initialAgentScanState() AgentScanState {
	return AgentScanState{Speed: SpeedStandard}
}

// PiScanState carries the active session ID across Pi JSONL lines.
type PiScanState struct {
	SessionID string `json:"sessionId,omitempty"`
}

func parseTimestampMs(raw any) (int64, bool) {
	switch v := raw.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return 0, false
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UnixMilli(), true
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UnixMilli(), true
		}
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return 0, false
		}
		if v > 1e12 {
			return int64(v), true
		}
		return int64(v * 1000), true
	case json.Number:
		if f, err := v.Float64(); err == nil && f > 0 {
			if f > 1e12 {
				return int64(f), true
			}
			return int64(f * 1000), true
		}
	}
	return 0, false
}

func parseRawTimestampMs(raw json.RawMessage) (int64, bool) {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return 0, false
	}
	if b[0] == '"' {
		var s string
		if json.Unmarshal(b, &s) != nil {
			return 0, false
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return 0, false
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UnixMilli(), true
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UnixMilli(), true
		}
		return 0, false
	}
	f, err := strconv.ParseFloat(string(b), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return 0, false
	}
	if f > 1e12 {
		return int64(f), true
	}
	return int64(f * 1000), true
}

func nonNegInt64(raw any) int64 {
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return 0
		}
		return int64(math.Floor(v))
	case int64:
		if v > 0 {
			return v
		}
	case int:
		if v > 0 {
			return int64(v)
		}
	case json.Number:
		if n, err := v.Int64(); err == nil && n > 0 {
			return n
		}
		if f, err := v.Float64(); err == nil && f > 0 && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return int64(math.Floor(f))
		}
	}
	return 0
}

func rawNonNegInt64(raw json.RawMessage) int64 {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || b[0] == '"' || b[0] == '{' || b[0] == '[' || bytes.Equal(b, []byte("null")) {
		return 0
	}
	if n, err := strconv.ParseInt(string(b), 10, 64); err == nil {
		if n > 0 {
			return n
		}
		return 0
	}
	if f, err := strconv.ParseFloat(string(b), 64); err == nil && f > 0 && !math.IsNaN(f) && !math.IsInf(f, 0) {
		return int64(math.Floor(f))
	}
	return 0
}

func strictInt64(raw any) (int64, bool) {
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, false
		}
		return int64(v), true
	case int64:
		if v < 0 {
			return 0, false
		}
		return v, true
	case json.Number:
		if n, err := v.Int64(); err == nil && n >= 0 {
			return n, true
		}
		if f, err := v.Float64(); err == nil && f >= 0 && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return int64(f), true
		}
	}
	return 0, false
}

func rawStrictInt64(raw json.RawMessage) (int64, bool) {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || b[0] == '"' || b[0] == '{' || b[0] == '[' || bytes.Equal(b, []byte("null")) {
		return 0, false
	}
	if n, err := strconv.ParseInt(string(b), 10, 64); err == nil {
		if n < 0 {
			return 0, false
		}
		return n, true
	}
	if f, err := strconv.ParseFloat(string(b), 64); err == nil && f >= 0 && !math.IsNaN(f) && !math.IsInf(f, 0) {
		return int64(f), true
	}
	return 0, false
}

func optFloat64(raw any) *float64 {
	switch v := raw.(type) {
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			cp := v
			return &cp
		}
	case json.Number:
		if f, err := v.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return &f
		}
	}
	return nil
}

func rawOptFloat64(raw json.RawMessage) *float64 {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || b[0] == '"' || b[0] == '{' || b[0] == '[' || bytes.Equal(b, []byte("null")) {
		return nil
	}
	f, err := strconv.ParseFloat(string(b), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return &f
}

type agentRawUsage struct {
	InputTokens           json.RawMessage `json:"input_tokens"`
	CachedInputTokens     json.RawMessage `json:"cached_input_tokens"`
	CacheWriteInputTokens json.RawMessage `json:"cache_write_input_tokens"`
	OutputTokens          json.RawMessage `json:"output_tokens"`
	ReasoningOutputTokens json.RawMessage `json:"reasoning_output_tokens"`
	TotalTokens           json.RawMessage `json:"total_tokens"`
}

func readAgentRawUsageObj(m *agentRawUsage) (agentTokenUsage, bool) {
	if m == nil {
		return agentTokenUsage{}, false
	}
	inVal, okIn := rawStrictInt64(m.InputTokens)
	outVal, okOut := rawStrictInt64(m.OutputTokens)
	if !okIn || !okOut {
		return agentTokenUsage{}, false
	}
	readOpt := func(raw json.RawMessage, def int64) (int64, bool) {
		b := bytes.TrimSpace(raw)
		if len(b) == 0 || bytes.Equal(b, []byte("null")) {
			return def, true
		}
		return rawStrictInt64(b)
	}
	cached, ok1 := readOpt(m.CachedInputTokens, 0)
	cacheWrite, ok2 := readOpt(m.CacheWriteInputTokens, 0)
	reasoning, ok3 := readOpt(m.ReasoningOutputTokens, 0)
	total, ok4 := readOpt(m.TotalTokens, inVal+outVal)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return agentTokenUsage{}, false
	}
	u := agentTokenUsage{
		InputTokens:           inVal,
		CachedInputTokens:     cached,
		CacheWriteInputTokens: cacheWrite,
		OutputTokens:          outVal,
		ReasoningOutputTokens: reasoning,
		TotalTokens:           total,
	}
	if !u.valid() {
		return agentTokenUsage{}, false
	}
	return u, true
}

func agentSpeedFromTier(raw any) Speed {
	s, _ := raw.(string)
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "priority", "fast":
		return SpeedFast
	case "ultrafast":
		return SpeedUltrafast
	default:
		return SpeedStandard
	}
}

func isForkedSessionMetaRaw(forkedFromID string, rawSource json.RawMessage) bool {
	if forkedFromID != "" {
		return true
	}
	b := bytes.TrimSpace(rawSource)
	if len(b) == 0 || b[0] != '{' {
		return false
	}
	var src struct {
		Subagent *struct {
			ThreadSpawn *struct {
				ParentThreadID string `json:"parent_thread_id"`
			} `json:"thread_spawn"`
		} `json:"subagent"`
	}
	if json.Unmarshal(b, &src) != nil || src.Subagent == nil || src.Subagent.ThreadSpawn == nil {
		return false
	}
	return src.Subagent.ThreadSpawn.ParentThreadID != ""
}

func isAgentForkCopy(state *AgentScanState, tsMs int64) bool {
	if !state.SuppressingForkCopies {
		return false
	}
	if tsMs-state.ForkCopyAnchorMs < forkCopyMaxGapMs {
		state.ForkCopyAnchorMs = tsMs
		return true
	}
	state.SuppressingForkCopies = false
	state.LastUsageSignature = ""
	return false
}

func dateAgentBaseline(state *AgentScanState, tsMs int64) {
	if state.LatestCumulativeAtMs == nil || tsMs > *state.LatestCumulativeAtMs {
		v := tsMs
		state.LatestCumulativeAtMs = &v
	}
}

func rebaseCodexUsage(state *AgentScanState, cum agentTokenUsage, tsMs int64) {
	cp := cum
	state.LastCumulativeUsage = &cp
	dateAgentBaseline(state, tsMs)
	state.UnreportedRequests = nil
	if cum.InputTokens+cum.OutputTokens == 0 {
		state.SequenceStartSignature = ""
	}
}

func advanceCodexUsage(prev *agentTokenUsage, last agentTokenUsage) (agentTokenUsage, bool) {
	var p agentTokenUsage
	if prev != nil {
		p = *prev
	}
	next := agentTokenUsage{
		InputTokens:           p.InputTokens + last.InputTokens,
		CachedInputTokens:     p.CachedInputTokens + last.CachedInputTokens,
		CacheWriteInputTokens: p.CacheWriteInputTokens + last.CacheWriteInputTokens,
		OutputTokens:          p.OutputTokens + last.OutputTokens,
		ReasoningOutputTokens: p.ReasoningOutputTokens + last.ReasoningOutputTokens,
		TotalTokens:           p.TotalTokens + last.TotalTokens,
	}
	return next, next.valid()
}

func bridgeUnreportedAgentRequests(prev *agentTokenUsage, cum, last agentTokenUsage, pending []agentUnreportedRequest) ([]agentUnreportedRequest, bool) {
	if prev == nil || len(pending) == 0 {
		return nil, false
	}
	var sum agentTokenUsage
	for _, req := range pending {
		sum.InputTokens += req.Usage.InputTokens
		sum.CachedInputTokens += req.Usage.CachedInputTokens
		sum.CacheWriteInputTokens += req.Usage.CacheWriteInputTokens
		sum.OutputTokens += req.Usage.OutputTokens
		sum.ReasoningOutputTokens += req.Usage.ReasoningOutputTokens
		sum.TotalTokens += req.Usage.TotalTokens
	}
	if cum.InputTokens-prev.InputTokens != sum.InputTokens ||
		cum.CachedInputTokens-prev.CachedInputTokens != sum.CachedInputTokens ||
		cum.CacheWriteInputTokens-prev.CacheWriteInputTokens != sum.CacheWriteInputTokens ||
		cum.OutputTokens-prev.OutputTokens != sum.OutputTokens ||
		cum.ReasoningOutputTokens-prev.ReasoningOutputTokens != sum.ReasoningOutputTokens ||
		cum.TotalTokens-prev.TotalTokens != sum.TotalTokens {
		return nil, false
	}
	final := pending[len(pending)-1]
	rem := agentTokenUsage{
		InputTokens:           final.Usage.InputTokens - last.InputTokens,
		CachedInputTokens:     final.Usage.CachedInputTokens - last.CachedInputTokens,
		CacheWriteInputTokens: final.Usage.CacheWriteInputTokens - last.CacheWriteInputTokens,
		OutputTokens:          final.Usage.OutputTokens - last.OutputTokens,
		ReasoningOutputTokens: final.Usage.ReasoningOutputTokens - last.ReasoningOutputTokens,
		TotalTokens:           final.Usage.TotalTokens - last.TotalTokens,
	}
	if !rem.valid() {
		return nil, false
	}
	out := make([]agentUnreportedRequest, 0, len(pending))
	out = append(out, pending[:len(pending)-1]...)
	final.Usage = rem
	out = append(out, final)
	filtered := out[:0]
	for _, r := range out {
		if r.Usage.InputTokens+r.Usage.OutputTokens > 0 {
			filtered = append(filtered, r)
		}
	}
	return filtered, true
}

func agentBuildRecord(state *AgentScanState, u agentTokenUsage, tsMs int64, model, turnID string, speed Speed, sawThreadSettings bool, dedupeKey string) UsageRecord {
	if speed == "" {
		speed = SpeedStandard
	}
	rec := UsageRecord{
		Provider:    ProviderCodex,
		TimestampMs: tsMs,
		Model:       model,
		SessionID:   state.SessionID,
		Totals: TokenTotals{
			// Codex reports input_tokens inclusive of cached and cache-write tokens.
			UncachedInputTokens: max(0, u.InputTokens-u.CachedInputTokens-u.CacheWriteInputTokens),
			CachedInputTokens:   u.CachedInputTokens,
			CacheCreationTokens: u.CacheWriteInputTokens,
			OutputTokens:        u.OutputTokens,
			ReasoningTokens:     u.ReasoningOutputTokens,
		},
		Speed:     speed,
		DedupeKey: dedupeKey,
	}
	if !sawThreadSettings && state.ModelProvider == "openai" && state.SessionID != "" && turnID != "" {
		rec.UnresolvedServiceTierTurnID = turnID
	}
	return rec
}

type agentRawLine struct {
	Type      string          `json:"type"`
	Timestamp json.RawMessage `json:"timestamp"`
	Payload   *struct {
		Type           string          `json:"type"`
		ID             string          `json:"id"`
		SessionID      string          `json:"session_id"`
		ModelProvider  *string         `json:"model_provider"`
		ForkedFromID   string          `json:"forked_from_id"`
		Source         json.RawMessage `json:"source"`
		Model          *string         `json:"model"`
		TurnID         string          `json:"turn_id"`
		ResponseID     string          `json:"response_id"`
		Usage          *agentRawUsage  `json:"usage"`
		ThreadSettings *struct {
			ServiceTier string `json:"service_tier"`
		} `json:"thread_settings"`
		Info *struct {
			LastTokenUsage  *agentRawUsage  `json:"last_token_usage"`
			TotalTokenUsage json.RawMessage `json:"total_token_usage"`
		} `json:"info"`
	} `json:"payload"`
}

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
		tsMs, okTS := parseRawTimestampMs(root.Timestamp)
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
				out = append(out, agentBuildRecord(state, req.Usage, req.TimestampMs, req.Model, req.TurnID, req.Speed, req.SawThreadSettings, ""))
			}
			dkBytes, _ := json.Marshal([]string{"codex", state.SessionID, payload.ResponseID})
			out = append(out, agentBuildRecord(state, u, tsMs, state.Model, state.TurnID, state.Speed, state.SawThreadSettings, string(dkBytes)))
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
	info := payload.Info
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
		restarted := cum.equal(last)
		seqStart := fmt.Sprintf("%d:%s", tsMs, sig)
		if restarted && seqStart == state.SequenceStartSignature {
			state.LastCumulativeUsage = prevCumCopy
			if latestCumAt == nil {
				state.LatestCumulativeAtMs = nil
			}
			return nil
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
				return nil
			}
			unreported = bridged
		} else if !restarted && rewound && len(pending) > 0 {
			final := pending[len(pending)-1]
			reportedFinal := final.Usage.equal(last)
			if reportedFinal {
				state.MalformedRecords += max(0, len(pending)-1)
			} else {
				state.MalformedRecords += len(pending)
			}
		}
		if restarted {
			state.SequenceStartSignature = seqStart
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
		out = append(out, agentBuildRecord(state, req.Usage, req.TimestampMs, req.Model, req.TurnID, req.Speed, req.SawThreadSettings, ""))
	}
	out = append(out, agentBuildRecord(state, last, tsMs, state.Model, state.TurnID, state.Speed, state.SawThreadSettings, ""))
	return out
}

type claudeRawCacheSplit struct {
	Ephemeral1h json.RawMessage `json:"ephemeral_1h_input_tokens"`
}

type claudeRawIter struct {
	Type          string               `json:"type"`
	Model         string               `json:"model"`
	InputTokens   json.RawMessage      `json:"input_tokens"`
	CacheRead     json.RawMessage      `json:"cache_read_input_tokens"`
	CacheCreation json.RawMessage      `json:"cache_creation_input_tokens"`
	OutputTokens  json.RawMessage      `json:"output_tokens"`
	Split         *claudeRawCacheSplit `json:"cache_creation"`
}

type claudeRawLine struct {
	Type      string          `json:"type"`
	Timestamp json.RawMessage `json:"timestamp"`
	CostUSD   json.RawMessage `json:"costUSD"`
	SessionID string          `json:"sessionId"`
	RequestID string          `json:"requestId"`
	Message   *struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *struct {
			InputTokens   json.RawMessage      `json:"input_tokens"`
			CacheRead     json.RawMessage      `json:"cache_read_input_tokens"`
			CacheCreation json.RawMessage      `json:"cache_creation_input_tokens"`
			OutputTokens  json.RawMessage      `json:"output_tokens"`
			Speed         string               `json:"speed"`
			Split         *claudeRawCacheSplit `json:"cache_creation"`
			Iterations    []claudeRawIter      `json:"iterations"`
		} `json:"usage"`
	} `json:"message"`
}

func parseClaudeLine(line []byte) []UsageRecord {
	var rec claudeRawLine
	if err := json.Unmarshal(line, &rec); err != nil {
		return nil
	}
	if rec.Type != "assistant" || rec.Message == nil || rec.Message.Usage == nil {
		return nil
	}
	tsMs, ok := parseRawTimestampMs(rec.Timestamp)
	if !ok {
		return nil
	}
	msg := rec.Message
	model := msg.Model
	if model == "" || model == "<synthetic>" {
		return nil
	}
	usage := msg.Usage
	dedupeKey := ""
	if msg.ID != "" || rec.RequestID != "" {
		dedupeKey = msg.ID + ":" + rec.RequestID
	}
	sp := SpeedStandard
	if usage.Speed == "fast" {
		sp = SpeedFast
	}
	var c1h int64
	if usage.Split != nil {
		c1h = rawNonNegInt64(usage.Split.Ephemeral1h)
	}
	execRec := UsageRecord{
		Provider:    ProviderClaude,
		TimestampMs: tsMs,
		Model:       model,
		SessionID:   rec.SessionID,
		Totals: TokenTotals{
			UncachedInputTokens: rawNonNegInt64(usage.InputTokens),
			CachedInputTokens:   rawNonNegInt64(usage.CacheRead),
			CacheCreationTokens: rawNonNegInt64(usage.CacheCreation),
			OutputTokens:        rawNonNegInt64(usage.OutputTokens),
		},
		CacheCreation1hTokens: c1h,
		ReportedCostUSD:       rawOptFloat64(rec.CostUSD),
		Speed:                 sp,
		DedupeKey:             dedupeKey,
	}
	if len(usage.Iterations) == 0 {
		return []UsageRecord{execRec}
	}
	out := make([]UsageRecord, 1, 1+len(usage.Iterations))
	out[0] = execRec
	for idx, iter := range usage.Iterations {
		if iter.Type != "advisor_message" || iter.Model == "" || iter.Model == "<synthetic>" {
			continue
		}
		advDK := ""
		if dedupeKey != "" {
			advDK = dedupeKey + ":advisor:" + strconv.Itoa(idx)
		}
		var advC1h int64
		if iter.Split != nil {
			advC1h = rawNonNegInt64(iter.Split.Ephemeral1h)
		}
		out = append(out, UsageRecord{
			Provider:    ProviderClaude,
			TimestampMs: tsMs,
			Model:       iter.Model,
			SessionID:   rec.SessionID,
			Totals: TokenTotals{
				UncachedInputTokens: rawNonNegInt64(iter.InputTokens),
				CachedInputTokens:   rawNonNegInt64(iter.CacheRead),
				CacheCreationTokens: rawNonNegInt64(iter.CacheCreation),
				OutputTokens:        rawNonNegInt64(iter.OutputTokens),
			},
			CacheCreation1hTokens: advC1h,
			Speed:                 sp,
			DedupeKey:             advDK,
		})
	}
	return out
}

type piRawUsage struct {
	Input     json.RawMessage `json:"input"`
	CacheRead json.RawMessage `json:"cacheRead"`
	CacheWrite json.RawMessage `json:"cacheWrite"`
	Output    json.RawMessage `json:"output"`
	Reasoning json.RawMessage `json:"reasoning"`
	Cost      *struct {
		Total json.RawMessage `json:"total"`
	} `json:"cost"`
}

type piRawLine struct {
	Type          string      `json:"type"`
	ID            string      `json:"id"`
	Timestamp     string      `json:"timestamp"`
	Provider      string      `json:"provider"`
	Model         string      `json:"model"`
	ResponseModel string      `json:"responseModel"`
	Usage         *piRawUsage `json:"usage"`
	Message       *struct {
		Role          string      `json:"role"`
		Provider      string      `json:"provider"`
		Model         string      `json:"model"`
		ResponseModel string      `json:"responseModel"`
		Usage         *piRawUsage `json:"usage"`
	} `json:"message"`
}

func parsePiLine(line []byte, state *PiScanState) []UsageRecord {
	var root piRawLine
	if err := json.Unmarshal(line, &root); err != nil {
		return nil
	}
	if root.Type == "session" {
		if root.ID != "" {
			state.SessionID = root.ID
		}
		return nil
	}
	tsMs, okTS := parseTimestampMs(root.Timestamp)
	if root.ID == "" || !okTS {
		return nil
	}

	var srcProv, srcModel, srcRespModel string
	var usage *piRawUsage
	switch root.Type {
	case "message":
		if root.Message == nil {
			return nil
		}
		if root.Message.Role != "assistant" && root.Message.Role != "toolResult" {
			return nil
		}
		srcProv = root.Message.Provider
		srcModel = root.Message.Model
		srcRespModel = root.Message.ResponseModel
		usage = root.Message.Usage
	case "usage", "compaction", "branch_summary":
		srcProv = root.Provider
		srcModel = root.Model
		srcRespModel = root.ResponseModel
		usage = root.Usage
	default:
		return nil
	}
	if usage == nil {
		return nil
	}

	outTok := rawNonNegInt64(usage.Output)
	totals := TokenTotals{
		UncachedInputTokens: rawNonNegInt64(usage.Input),
		CachedInputTokens:   rawNonNegInt64(usage.CacheRead),
		CacheCreationTokens: rawNonNegInt64(usage.CacheWrite),
		OutputTokens:        outTok,
		ReasoningTokens:     min(outTok, rawNonNegInt64(usage.Reasoning)),
	}
	var reportedCost *float64
	if usage.Cost != nil {
		if c := rawOptFloat64(usage.Cost.Total); c != nil && *c > 0 {
			reportedCost = c
		}
	}
	if totals.Total() == 0 && reportedCost == nil {
		return nil
	}

	model := "Tools/summaries"
	rateModel := ""
	if srcProv != "" && srcModel != "" {
		rm := srcModel
		if srcRespModel != "" {
			rm = srcRespModel
		}
		rateModel = rm
		model = srcProv + "/" + rm
	}
	dkBytes, _ := json.Marshal([]string{"pi", root.ID, root.Timestamp, model})
	return []UsageRecord{{
		Provider:        ProviderPi,
		TimestampMs:     tsMs,
		Model:           model,
		RateModel:       rateModel,
		SessionID:       state.SessionID,
		Totals:          totals,
		ReportedCostUSD: reportedCost,
		Speed:           SpeedStandard,
		DedupeKey:       string(dkBytes),
	}}
}

type grokRawUsage struct {
	InputTokens         json.RawMessage `json:"inputTokens"`
	OutputTokens        json.RawMessage `json:"outputTokens"`
	CachedReadTokens    json.RawMessage `json:"cachedReadTokens"`
	CacheCreationTokens json.RawMessage `json:"cacheCreationTokens"`
	ReasoningTokens     json.RawMessage `json:"reasoningTokens"`
	CostUsdTicks        json.RawMessage `json:"costUsdTicks"`
}

func (g grokRawUsage) toTotalsRaw() grokTotalsRaw {
	return grokTotalsRaw{
		inputTokens:         rawNonNegInt64(g.InputTokens),
		outputTokens:        rawNonNegInt64(g.OutputTokens),
		cachedReadTokens:    rawNonNegInt64(g.CachedReadTokens),
		cacheCreationTokens: rawNonNegInt64(g.CacheCreationTokens),
		reasoningTokens:     rawNonNegInt64(g.ReasoningTokens),
		costUsdTicks:        rawOptFloat64(g.CostUsdTicks),
	}
}

type grokTotalsRaw struct {
	inputTokens         int64
	outputTokens        int64
	cachedReadTokens    int64
	cacheCreationTokens int64
	reasoningTokens     int64
	costUsdTicks        *float64
}

func (g grokTotalsRaw) toTotals() TokenTotals {
	return TokenTotals{
		UncachedInputTokens: max(0, g.inputTokens-g.cachedReadTokens-g.cacheCreationTokens),
		CachedInputTokens:   g.cachedReadTokens,
		CacheCreationTokens: g.cacheCreationTokens,
		OutputTokens:        g.outputTokens,
		ReasoningTokens:     min(g.outputTokens, g.reasoningTokens),
	}
}

func grokTicksToUSD(ticks *float64) *float64 {
	if ticks == nil || *ticks < 0 {
		return nil
	}
	v := *ticks / grokCostTicksPerUSD
	return &v
}

type grokRawLine struct {
	Timestamp json.RawMessage `json:"timestamp"`
	Params    *struct {
		SessionID string `json:"sessionId"`
		Meta      *struct {
			AgentTimestampMs json.RawMessage `json:"agentTimestampMs"`
		} `json:"_meta"`
		Update *struct {
			SessionUpdate string  `json:"sessionUpdate"`
			PromptID      *string `json:"prompt_id"`
			Usage         *struct {
				grokRawUsage
				ModelUsage map[string]*grokRawUsage `json:"modelUsage"`
			} `json:"usage"`
		} `json:"update"`
	} `json:"params"`
}

func parseGrokLine(line []byte) []UsageRecord {
	var root grokRawLine
	if err := json.Unmarshal(line, &root); err != nil || root.Params == nil || root.Params.Update == nil {
		return nil
	}
	params := root.Params
	update := params.Update
	if update.SessionUpdate != "turn_completed" || update.Usage == nil {
		return nil
	}

	var tsMs int64
	hasTS := false
	if params.Meta != nil {
		if ts, okM := parseRawTimestampMs(params.Meta.AgentTimestampMs); okM {
			tsMs = ts
			hasTS = true
		}
	}
	if !hasTS {
		if ts, okR := parseRawTimestampMs(root.Timestamp); okR {
			tsMs = ts
			hasTS = true
		}
	}
	if !hasTS {
		return nil
	}

	sid := params.SessionID
	hasPromptID := update.PromptID != nil
	promptID := ""
	if update.PromptID != nil {
		promptID = *update.PromptID
	}
	topLevel := update.Usage.toTotalsRaw()

	type modelEntry struct {
		model  string
		totals grokTotalsRaw
	}
	var entries []modelEntry
	for mName, raw := range update.Usage.ModelUsage {
		if mName == "" || raw == nil {
			continue
		}
		entries = append(entries, modelEntry{model: mName, totals: raw.toTotalsRaw()})
	}

	makeDK := func(model string) string {
		if !hasPromptID || promptID == "" {
			return ""
		}
		return fmt.Sprintf("%s:%s:%d:%s", sid, promptID, tsMs, model)
	}

	if len(entries) == 0 {
		tot := topLevel.toTotals()
		if tot.Total() == 0 {
			return nil
		}
		return []UsageRecord{{
			Provider:        ProviderGrok,
			TimestampMs:     tsMs,
			Model:           "grok",
			SessionID:       sid,
			Totals:          tot,
			ReportedCostUSD: grokTicksToUSD(topLevel.costUsdTicks),
			Speed:           SpeedStandard,
			DedupeKey:       makeDK("grok"),
		}}
	}

	topCost := grokTicksToUSD(topLevel.costUsdTicks)
	usedCost := 0.0
	untickedDenom := int64(0)
	for _, e := range entries {
		tok := e.totals.toTotals().Total()
		if tok == 0 {
			continue
		}
		if c := grokTicksToUSD(e.totals.costUsdTicks); c != nil {
			usedCost += *c
		} else {
			untickedDenom += tok
		}
	}
	var remCost *float64
	if topCost != nil {
		v := max(0, *topCost-usedCost)
		remCost = &v
	}

	out := make([]UsageRecord, 0, len(entries))
	for _, e := range entries {
		tot := e.totals.toTotals()
		if tot.Total() == 0 {
			continue
		}
		rep := grokTicksToUSD(e.totals.costUsdTicks)
		if rep == nil && remCost != nil && untickedDenom > 0 {
			v := *remCost * (float64(tot.Total()) / float64(untickedDenom))
			rep = &v
		}
		out = append(out, UsageRecord{
			Provider:        ProviderGrok,
			TimestampMs:     tsMs,
			Model:           e.model,
			SessionID:       sid,
			Totals:          tot,
			ReportedCostUSD: rep,
			Speed:           SpeedStandard,
			DedupeKey:       makeDK(e.model),
		})
	}
	return out
}

func parseOpenCodeMessageJSON(raw []byte) []UsageRecord {
	rec := parseOpenCodeMessageWithFallback(raw, openCodeMessageFallback{})
	if rec == nil {
		return nil
	}
	return []UsageRecord{*rec}
}

type openCodeMessageFallback struct {
	ID               string
	SessionID        string
	TimestampMs      int64
	HasTimestamp     bool
	AllowMissingRole bool
}

func parseOpenCodeMessageWithFallback(raw []byte, fb openCodeMessageFallback) *UsageRecord {
	var msg map[string]any
	if err := json.Unmarshal(raw, &msg); err != nil {
		return nil
	}
	role, hasRole := msg["role"].(string)
	if hasRole {
		if role != "assistant" {
			return nil
		}
	} else if !fb.AllowMissingRole {
		return nil
	}

	var model, providerID string
	if m, ok := msg["model"].(map[string]any); ok {
		model, _ = m["id"].(string)
		if model == "" {
			model, _ = m["modelID"].(string)
		}
		providerID, _ = m["providerID"].(string)
	}
	if model == "" {
		model, _ = msg["modelID"].(string)
	}
	if providerID == "" {
		providerID, _ = msg["providerID"].(string)
	}
	if model == "" {
		return nil
	}

	var tsMs int64
	hasTS := false
	if tm, ok := msg["time"].(map[string]any); ok {
		if ts, okCr := parseTimestampMs(tm["created"]); okCr {
			tsMs = ts
			hasTS = true
		} else if ts, okC := parseTimestampMs(tm["completed"]); okC {
			tsMs = ts
			hasTS = true
		}
	}
	if !hasTS && fb.HasTimestamp && fb.TimestampMs > 0 {
		tsMs = fb.TimestampMs
		hasTS = true
	}
	if !hasTS {
		return nil
	}

	tokens, ok := msg["tokens"].(map[string]any)
	if !ok {
		return nil
	}
	outRaw := nonNegInt64(tokens["output"])
	reasoning := nonNegInt64(tokens["reasoning"])
	var cacheRead, cacheWrite int64
	if cacheMap, ok := tokens["cache"].(map[string]any); ok {
		cacheRead = nonNegInt64(cacheMap["read"])
		cacheWrite = nonNegInt64(cacheMap["write"])
	}
	// OpenCode output excludes reasoning; Kong/T3 normalize outputTokens inclusive of reasoning.
	totals := TokenTotals{
		UncachedInputTokens: nonNegInt64(tokens["input"]),
		CachedInputTokens:   cacheRead,
		CacheCreationTokens: cacheWrite,
		OutputTokens:        outRaw + reasoning,
		ReasoningTokens:     reasoning,
	}
	if totals.Total() == 0 {
		return nil
	}

	freeGateway := (providerID == "opencode" || providerID == "opencode-go") && strings.HasSuffix(model, "-free")
	var repCost *float64
	if c := optFloat64(msg["cost"]); c != nil && (*c > 0 || (freeGateway && *c == 0)) {
		repCost = c
	}

	rateModel := ""
	if providerID == "opencode-go" && !strings.Contains(model, "/") {
		rateModel = "opencode_go/" + model
	}

	sid := fb.SessionID
	if sid == "" {
		sid, _ = msg["sessionID"].(string)
	}
	id := fb.ID
	if id == "" {
		id, _ = msg["id"].(string)
	}
	dk := ""
	if id != "" {
		dk = "opencode:" + id
	}
	return &UsageRecord{
		Provider:        ProviderOpenCode,
		TimestampMs:     tsMs,
		Model:           model,
		RateModel:       rateModel,
		SessionID:       sid,
		Totals:          totals,
		ReportedCostUSD: repCost,
		Speed:           SpeedStandard,
		DedupeKey:       dk,
	}
}

type museRawLine struct {
	SchemaVersion        json.RawMessage `json:"schema_version"`
	RecordType           string          `json:"record_type"`
	PayloadType          string          `json:"payload_type"`
	PayloadSchemaVersion json.RawMessage `json:"payload_schema_version"`
	ID                   string          `json:"id"`
	RecordedAt           json.RawMessage `json:"recorded_at"`
	Stream               *struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	} `json:"stream"`
	Payload *struct {
		SourceRunRecordID string `json:"source_run_record_id"`
		Event             *struct {
			Kind  string          `json:"kind"`
			Model json.RawMessage `json:"model"`
			Usage *struct {
				InputTokens       json.RawMessage `json:"input_tokens"`
				CacheReadTokens   json.RawMessage `json:"cache_read_tokens"`
				CachedInputTokens json.RawMessage `json:"cached_input_tokens"`
				CachedTokens      json.RawMessage `json:"cached_tokens"`
				CacheWriteTokens  json.RawMessage `json:"cache_write_tokens"`
				OutputTokens      json.RawMessage `json:"output_tokens"`
				ReasoningTokens   json.RawMessage `json:"reasoning_tokens"`
			} `json:"usage"`
		} `json:"event"`
	} `json:"payload"`
}

func parseMuseLine(line []byte) []UsageRecord {
	var root museRawLine
	if err := json.Unmarshal(line, &root); err != nil {
		return nil
	}
	if sv, ok := rawStrictInt64(root.SchemaVersion); !ok || sv != 1 {
		return nil
	}
	if root.RecordType != "event" || root.PayloadType != "runtime.session" {
		return nil
	}
	psv, okPSV := rawStrictInt64(root.PayloadSchemaVersion)
	if !okPSV || (psv != 1 && psv != 3) {
		return nil
	}
	if root.ID == "" || root.Stream == nil || root.Stream.Kind != "session" || root.Stream.ID == "" {
		return nil
	}
	recordedAt, okRA := rawStrictInt64(root.RecordedAt)
	if !okRA || recordedAt < 0 {
		return nil
	}
	if root.Payload == nil || root.Payload.Event == nil {
		return nil
	}
	ev := root.Payload.Event
	if ev.Kind != "model_completed" && ev.Kind != "automated_review_completed" {
		return nil
	}
	model := ""
	mb := bytes.TrimSpace(ev.Model)
	if len(mb) > 0 {
		switch mb[0] {
		case '"':
			var s string
			if json.Unmarshal(mb, &s) == nil {
				model = strings.TrimSpace(s)
			}
		case '{':
			var mo struct {
				ModelID string `json:"model_id"`
			}
			if json.Unmarshal(mb, &mo) == nil {
				model = strings.TrimSpace(mo.ModelID)
			}
		}
	}
	if model == "" || ev.Usage == nil {
		return nil
	}

	input := rawNonNegInt64(ev.Usage.InputTokens)
	cachedRaw := rawNonNegInt64(ev.Usage.CacheReadTokens)
	if cachedRaw == 0 {
		cachedRaw = rawNonNegInt64(ev.Usage.CachedInputTokens)
	}
	if cachedRaw == 0 {
		cachedRaw = rawNonNegInt64(ev.Usage.CachedTokens)
	}
	cached := min(input, cachedRaw)
	cacheWrite := min(max(0, input-cached), rawNonNegInt64(ev.Usage.CacheWriteTokens))
	output := rawNonNegInt64(ev.Usage.OutputTokens)
	reasoning := min(output, rawNonNegInt64(ev.Usage.ReasoningTokens))

	totals := TokenTotals{
		UncachedInputTokens: max(0, input-cached-cacheWrite),
		CachedInputTokens:   cached,
		CacheCreationTokens: cacheWrite,
		OutputTokens:        output,
		ReasoningTokens:     reasoning,
	}
	if totals.Total() == 0 {
		return nil
	}

	srcID := root.Payload.SourceRunRecordID
	if srcID == "" {
		srcID = root.ID
	}
	dkBytes, _ := json.Marshal([]string{"muse", srcID})
	return []UsageRecord{{
		Provider:    ProviderMuse,
		TimestampMs: recordedAt / 1000,
		Model:       model,
		SessionID:   root.Stream.ID,
		Totals:      totals,
		Speed:       SpeedStandard,
		DedupeKey:   string(dkBytes),
	}}
}

func fnv64Bytes(data []byte) uint64 {
	h := fnv.New64a()
	_, _ = h.Write(data)
	return h.Sum64()
}

var (
	claudeAssistantMarker = []byte(`"assistant"`)
	claudeUsageMarker     = []byte(`"usage"`)
	agentMarkers          = [][]byte{
		[]byte(`"token_count"`),
		[]byte(`"token_usage_record"`),
		[]byte(`"turn_context"`),
		[]byte(`"thread_settings_applied"`),
		[]byte(`"session_meta"`),
	}
	piMarkers   = [][]byte{[]byte(`"usage"`), []byte(`"session"`)}
	grokMarkers = [][]byte{[]byte(`"turn_completed"`)}
	museMarkers = [][]byte{[]byte(`"model_completed"`), []byte(`"automated_review_completed"`)}
)

func lineMatchesProvider(trimmed []byte, provider ProviderKind) bool {
	if provider == ProviderClaude {
		return bytes.Contains(trimmed, claudeAssistantMarker) && bytes.Contains(trimmed, claudeUsageMarker)
	}
	var markers [][]byte
	switch provider {
	case ProviderCodex:
		markers = agentMarkers
	case ProviderPi:
		markers = piMarkers
	case ProviderGrok:
		markers = grokMarkers
	case ProviderMuse:
		markers = museMarkers
	default:
		return true
	}
	for _, m := range markers {
		if bytes.Contains(trimmed, m) {
			return true
		}
	}
	return false
}

// compactUsageRecords merges duplicate records sharing a non-empty DedupeKey inside one file
// while preserving original order and matching aggregator deduplication semantics 1:1.
func compactUsageRecords(records []UsageRecord) []UsageRecord {
	if len(records) <= 1 {
		return records
	}
	hasDup := false
	seenIdx := make(map[string]int, len(records))
	out := make([]UsageRecord, 0, len(records))
	for _, rec := range records {
		if rec.DedupeKey == "" {
			out = append(out, rec)
			continue
		}
		if idx, exists := seenIdx[rec.DedupeKey]; exists {
			hasDup = true
			if rec.Provider == ProviderGrok {
				out[idx] = smallestGrokCopy(out[idx], rec)
			} else {
				out[idx] = mergeUsageCopies(out[idx], rec)
			}
			continue
		}
		seenIdx[rec.DedupeKey] = len(out)
		out = append(out, rec)
	}
	if !hasDup {
		return records
	}
	return out
}

type transcriptReadOutput struct {
	records      []UsageRecord
	tailRecords  []UsageRecord
	resumeOffset int64
	guardLen     int
	guardHash    uint64
	agentState   *AgentScanState
	piState      *PiScanState
	resumed      bool
}

func readGuardWindow(f *os.File, offset int64) (int, uint64, error) {
	if offset <= 0 {
		return 0, 0, nil
	}
	glen := min(guardHashWindowBytes, int(offset))
	buf := make([]byte, glen)
	n, err := f.ReadAt(buf, offset-int64(glen))
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, 0, err
	}
	return n, fnv64Bytes(buf[:n]), nil
}

func readTranscriptFile(path string, provider ProviderKind, size int64, prev *cachedTranscriptFile) (transcriptReadOutput, error) {
	if provider == ProviderOpenCode {
		raw, err := os.ReadFile(path)
		if err != nil {
			return transcriptReadOutput{}, err
		}
		return transcriptReadOutput{
			records: parseOpenCodeMessageJSON(raw),
		}, nil
	}

	isZst := strings.HasSuffix(strings.ToLower(path), ".zst")
	f, err := os.Open(path)
	if err != nil {
		return transcriptReadOutput{}, err
	}
	defer f.Close()

	var agentSt AgentScanState
	var piSt PiScanState
	if provider == ProviderCodex {
		agentSt = initialAgentScanState()
	}

	var startOffset int64
	resumed := false
	if !isZst && prev != nil && prev.ResumeOffset > 0 && size >= prev.ResumeOffset {
		canResume := false
		switch provider {
		case ProviderCodex:
			canResume = prev.AgentState != nil
		case ProviderPi:
			canResume = prev.PiState != nil
		default:
			canResume = true
		}
		if canResume && prev.GuardLen > 0 {
			glen, ghash, gErr := readGuardWindow(f, prev.ResumeOffset)
			if gErr == nil && glen == prev.GuardLen && ghash == prev.GuardHash {
				startOffset = prev.ResumeOffset
				resumed = true
				if provider == ProviderCodex && prev.AgentState != nil {
					agentSt = *prev.AgentState
					if len(prev.AgentState.UnreportedRequests) > 0 {
						agentSt.UnreportedRequests = append([]agentUnreportedRequest(nil), prev.AgentState.UnreportedRequests...)
					}
					if prev.AgentState.LastCumulativeUsage != nil {
						cp := *prev.AgentState.LastCumulativeUsage
						agentSt.LastCumulativeUsage = &cp
					}
					if prev.AgentState.LatestCumulativeAtMs != nil {
						cp := *prev.AgentState.LatestCumulativeAtMs
						agentSt.LatestCumulativeAtMs = &cp
					}
				} else if provider == ProviderPi && prev.PiState != nil {
					piSt = *prev.PiState
				}
			}
		}
	}

	var r io.Reader = f
	var zr *zstd.Decoder
	if isZst {
		zr, err = zstd.NewReader(f)
		if err != nil {
			return transcriptReadOutput{}, err
		}
		defer zr.Close()
		r = zr
	} else if startOffset > 0 {
		if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
			startOffset = 0
			resumed = false
			if _, err2 := f.Seek(0, io.SeekStart); err2 != nil {
				return transcriptReadOutput{}, err2
			}
		}
	}

	br := bufio.NewReaderSize(r, transcriptReadBufSize)
	var records []UsageRecord
	var tailRecords []UsageRecord

	var bytesRead int64
	var lastNewlineOffset int64 = startOffset
	var scratch []byte

	parseAndAppend := func(line []byte, terminated bool) {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			return
		}
		if !lineMatchesProvider(trimmed, provider) {
			return
		}
		var recs []UsageRecord
		switch provider {
		case ProviderClaude:
			recs = parseClaudeLine(trimmed)
		case ProviderCodex:
			recs = parseAgentLine(trimmed, &agentSt)
		case ProviderPi:
			recs = parsePiLine(trimmed, &piSt)
		case ProviderGrok:
			recs = parseGrokLine(trimmed)
		case ProviderMuse:
			recs = parseMuseLine(trimmed)
		}
		if len(recs) == 0 {
			return
		}
		if terminated {
			records = append(records, recs...)
		} else {
			tailRecords = append(tailRecords, recs...)
		}
	}

	for {
		frag, rErr := br.ReadSlice('\n')
		if errors.Is(rErr, bufio.ErrBufferFull) {
			bytesRead += int64(len(frag))
			scratch = append(scratch[:0], frag...)
			tooBig := false
			for errors.Is(rErr, bufio.ErrBufferFull) {
				frag, rErr = br.ReadSlice('\n')
				bytesRead += int64(len(frag))
				if len(scratch)+len(frag) <= maxMarkerLineBytes {
					scratch = append(scratch, frag...)
				} else {
					tooBig = true
				}
			}
			if tooBig {
				if rErr == nil {
					lastNewlineOffset = startOffset + bytesRead
				}
				if errors.Is(rErr, io.EOF) {
					break
				}
				continue
			}
			terminated := rErr == nil
			if terminated {
				lastNewlineOffset = startOffset + bytesRead
			}
			parseAndAppend(scratch, terminated)
			if errors.Is(rErr, io.EOF) {
				break
			}
			if rErr != nil {
				return transcriptReadOutput{}, rErr
			}
			continue
		}

		if len(frag) > 0 {
			bytesRead += int64(len(frag))
			terminated := rErr == nil || frag[len(frag)-1] == '\n'
			if terminated {
				lastNewlineOffset = startOffset + bytesRead
			}
			parseAndAppend(frag, terminated)
		}
		if errors.Is(rErr, io.EOF) {
			break
		}
		if rErr != nil {
			return transcriptReadOutput{}, rErr
		}
	}

	out := transcriptReadOutput{
		records:     compactUsageRecords(records),
		tailRecords: compactUsageRecords(tailRecords),
		resumed:     resumed,
	}
	if !isZst {
		out.resumeOffset = lastNewlineOffset
		if lastNewlineOffset > 0 {
			glen, ghash, gErr := readGuardWindow(f, lastNewlineOffset)
			if gErr == nil {
				out.guardLen = glen
				out.guardHash = ghash
			}
		}
		switch provider {
		case ProviderCodex:
			cp := agentSt
			out.agentState = &cp
		case ProviderPi:
			cp := piSt
			out.piState = &cp
		}
	}
	return out, nil
}
