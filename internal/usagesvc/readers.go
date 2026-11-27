package usagesvc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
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

type agentUsageRecordInput struct {
	Usage             agentTokenUsage
	TimestampMs       int64
	Model             string
	TurnID            string
	Speed             Speed
	SawThreadSettings bool
	DedupeKey         string
}

func agentBuildRecord(state *AgentScanState, in agentUsageRecordInput) UsageRecord {
	u, tsMs, model, turnID := in.Usage, in.TimestampMs, in.Model, in.TurnID
	speed, sawThreadSettings, dedupeKey := in.Speed, in.SawThreadSettings, in.DedupeKey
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
		out = append(out, agentBuildRecord(state, agentUsageRecordInput{
			Usage: req.Usage, TimestampMs: req.TimestampMs, Model: req.Model, TurnID: req.TurnID, Speed: req.Speed, SawThreadSettings: req.SawThreadSettings,
		}))
	}
	out = append(out, agentBuildRecord(state, agentUsageRecordInput{
		Usage: last, TimestampMs: tsMs, Model: state.Model, TurnID: state.TurnID, Speed: state.Speed, SawThreadSettings: state.SawThreadSettings,
	}))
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
