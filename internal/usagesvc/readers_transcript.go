package usagesvc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/klauspost/compress/zstd"
	"hash/fnv"
	"io"
	"kong/internal/kongproto"
	"os"
	"strings"
)

type piRawUsage struct {
	Input      json.RawMessage `json:"input"`
	CacheRead  json.RawMessage `json:"cacheRead"`
	CacheWrite json.RawMessage `json:"cacheWrite"`
	Output     json.RawMessage `json:"output"`
	Reasoning  json.RawMessage `json:"reasoning"`
	Cost       *struct {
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
	totals := kongproto.TokenTotals{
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
		Provider:        kongproto.ProviderPi,
		TimestampMs:     tsMs,
		Model:           model,
		RateModel:       rateModel,
		SessionID:       state.SessionID,
		Totals:          totals,
		ReportedCostUSD: reportedCost,
		Speed:           kongproto.SpeedStandard,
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

func (g grokTotalsRaw) toTotals() kongproto.TokenTotals {
	return kongproto.TokenTotals{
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
			Provider:        kongproto.ProviderGrok,
			TimestampMs:     tsMs,
			Model:           "grok",
			SessionID:       sid,
			Totals:          tot,
			ReportedCostUSD: grokTicksToUSD(topLevel.costUsdTicks),
			Speed:           kongproto.SpeedStandard,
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
			Provider:        kongproto.ProviderGrok,
			TimestampMs:     tsMs,
			Model:           e.model,
			SessionID:       sid,
			Totals:          tot,
			ReportedCostUSD: rep,
			Speed:           kongproto.SpeedStandard,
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
	totals := kongproto.TokenTotals{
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
		Provider:        kongproto.ProviderOpenCode,
		TimestampMs:     tsMs,
		Model:           model,
		RateModel:       rateModel,
		SessionID:       sid,
		Totals:          totals,
		ReportedCostUSD: repCost,
		Speed:           kongproto.SpeedStandard,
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

	totals := kongproto.TokenTotals{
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
		Provider:    kongproto.ProviderMuse,
		TimestampMs: recordedAt / 1000,
		Model:       model,
		SessionID:   root.Stream.ID,
		Totals:      totals,
		Speed:       kongproto.SpeedStandard,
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

func lineMatchesProvider(trimmed []byte, provider kongproto.ProviderKind) bool {
	if provider == kongproto.ProviderClaude {
		return bytes.Contains(trimmed, claudeAssistantMarker) && bytes.Contains(trimmed, claudeUsageMarker)
	}
	var markers [][]byte
	switch provider {
	case kongproto.ProviderCodex:
		markers = agentMarkers
	case kongproto.ProviderPi:
		markers = piMarkers
	case kongproto.ProviderGrok:
		markers = grokMarkers
	case kongproto.ProviderMuse:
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
			if rec.Provider == kongproto.ProviderGrok {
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

func readTranscriptFile(path string, provider kongproto.ProviderKind, size int64, prev *cachedTranscriptFile) (transcriptReadOutput, error) {
	if provider == kongproto.ProviderOpenCode {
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

	startOffset, resumed, agentSt, piSt := tryResumeTranscriptState(f, provider, size, isZst, prev)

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
	records, tailRecords, lastNewlineOffset, scanErr := scanTranscriptReaderLines(br, provider, startOffset, &agentSt, &piSt)
	if scanErr != nil {
		return transcriptReadOutput{}, scanErr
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
		case kongproto.ProviderCodex:
			cp := agentSt
			out.agentState = &cp
		case kongproto.ProviderPi:
			cp := piSt
			out.piState = &cp
		}
	}
	return out, nil
}

func tryResumeTranscriptState(
	f *os.File,
	provider kongproto.ProviderKind,
	size int64,
	isZst bool,
	prev *cachedTranscriptFile,
) (startOffset int64, resumed bool, agentSt AgentScanState, piSt PiScanState) {
	if provider == kongproto.ProviderCodex {
		agentSt = initialAgentScanState()
	}
	if isZst || prev == nil || prev.ResumeOffset <= 0 || size < prev.ResumeOffset {
		return 0, false, agentSt, piSt
	}
	canResume := false
	switch provider {
	case kongproto.ProviderCodex:
		canResume = prev.AgentState != nil
	case kongproto.ProviderPi:
		canResume = prev.PiState != nil
	default:
		canResume = true
	}
	if !canResume || prev.GuardLen <= 0 {
		return 0, false, agentSt, piSt
	}
	glen, ghash, gErr := readGuardWindow(f, prev.ResumeOffset)
	if gErr != nil || glen != prev.GuardLen || ghash != prev.GuardHash {
		return 0, false, agentSt, piSt
	}
	if provider == kongproto.ProviderCodex && prev.AgentState != nil {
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
	} else if provider == kongproto.ProviderPi && prev.PiState != nil {
		piSt = *prev.PiState
	}
	return prev.ResumeOffset, true, agentSt, piSt
}

func scanTranscriptReaderLines(
	br *bufio.Reader,
	provider kongproto.ProviderKind,
	startOffset int64,
	agentSt *AgentScanState,
	piSt *PiScanState,
) (records, tailRecords []UsageRecord, lastNewlineOffset int64, err error) {
	var bytesRead int64
	lastNewlineOffset = startOffset
	var scratch []byte

	parseAndAppend := func(line []byte, terminated bool) {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 || !lineMatchesProvider(trimmed, provider) {
			return
		}
		var recs []UsageRecord
		switch provider {
		case kongproto.ProviderClaude:
			recs = parseClaudeLine(trimmed)
		case kongproto.ProviderCodex:
			recs = parseAgentLine(trimmed, agentSt)
		case kongproto.ProviderPi:
			recs = parsePiLine(trimmed, piSt)
		case kongproto.ProviderGrok:
			recs = parseGrokLine(trimmed)
		case kongproto.ProviderMuse:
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
				return nil, nil, 0, rErr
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
			return nil, nil, 0, rErr
		}
	}
	return records, tailRecords, lastNewlineOffset, nil
}
