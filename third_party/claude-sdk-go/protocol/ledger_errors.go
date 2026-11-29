package protocol

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ModelLedgerEntry captures cumulative usage for one model in a result frame's `modelUsage`.
type ModelLedgerEntry struct {
	Input         int64
	Output        int64
	ContextWindow int64
}

// ModelLedger maps model ID -> cumulative process-wide token usage from `result.modelUsage`.
type ModelLedger map[string]ModelLedgerEntry

// LedgerDeltaUsage holds incremental token growth between two result frames.
type LedgerDeltaUsage struct {
	InputTokens  int64
	OutputTokens int64
}

// ParseModelLedger decodes `result.modelUsage` from a Claude stream-json result frame.
func ParseModelLedger(raw json.RawMessage) (ModelLedger, map[string]int64) {
	if len(raw) == 0 {
		return nil, nil
	}
	var decoded map[string]struct {
		InputTokens              *float64 `json:"inputTokens"`
		OutputTokens             *float64 `json:"outputTokens"`
		CacheReadInputTokens     *float64 `json:"cacheReadInputTokens"`
		CacheCreationInputTokens *float64 `json:"cacheCreationInputTokens"`
		ContextWindow            *float64 `json:"contextWindow"`
	}
	if json.Unmarshal(raw, &decoded) != nil || len(decoded) == 0 {
		return nil, nil
	}
	ledger := make(ModelLedger, len(decoded))
	windows := make(map[string]int64, len(decoded))
	validLedger := true
	for model, entry := range decoded {
		if cw, ok := finiteNonNegativeInt64(entry.ContextWindow); ok && cw > 0 {
			windows[model] = cw
		}
		inTok, okIn := finiteNonNegativeInt64(entry.InputTokens)
		outTok, okOut := finiteNonNegativeInt64(entry.OutputTokens)
		if !okIn || !okOut {
			validLedger = false
			continue
		}
		cacheRead, _ := finiteNonNegativeInt64(entry.CacheReadInputTokens)
		cacheWrite, _ := finiteNonNegativeInt64(entry.CacheCreationInputTokens)
		cw, _ := finiteNonNegativeInt64(entry.ContextWindow)
		ledger[model] = ModelLedgerEntry{
			Input:         inTok + cacheRead + cacheWrite,
			Output:        outTok,
			ContextWindow: cw,
		}
	}
	if !validLedger || len(ledger) == 0 {
		return nil, windows
	}
	return ledger, windows
}

// ComputeLedgerDelta returns the positive token growth between previous and current ledgers.
// Returns nil if either input is nil or any model's cumulative counter decreased.
func ComputeLedgerDelta(prev, cur ModelLedger) *LedgerDeltaUsage {
	if prev == nil || cur == nil {
		return nil
	}
	var inDelta, outDelta int64
	for model, before := range prev {
		after, ok := cur[model]
		if !ok || after.Input < before.Input || after.Output < before.Output {
			return nil
		}
	}
	for model, after := range cur {
		before := prev[model]
		inDelta += after.Input - before.Input
		outDelta += after.Output - before.Output
	}
	return &LedgerDeltaUsage{
		InputTokens:  inDelta,
		OutputTokens: outDelta,
	}
}

func finiteNonNegativeInt64(v *float64) (int64, bool) {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) || *v < 0 {
		return 0, false
	}
	return int64(math.Round(*v)), true
}

var (
	gateway503CooldownRE      = regexp.MustCompile(`^API Error: 503 \[[^\]\r\n]+\] \[429\]: \{"type":"error","error":\{"type":"rate_limit_error",[^\r\n]*\} \(reset after (?:(\d+)h ?)?(?:(\d+)m ?)?(?:(\d+)s)?\)`)
	gatewayCLIProxyOuter429RE = regexp.MustCompile(`\(reset after (?:(\d+)h ?)?(?:(\d+)m ?)?(?:(\d+)s)?\)\s*$`)
	gateway429CooldownRE      = regexp.MustCompile(`\(reset after (?:(\d+)h ?)?(?:(\d+)m ?)?(?:(\d+)s)?\)`)
	contextFullText           = "Claude stopped: the prompt exceeds the model's context window. Run /compact or start a new thread."
)

func parseGatewayCooldownResetAt(re *regexp.Regexp, resultText string, now time.Time) string {
	m := re.FindStringSubmatch(strings.TrimSpace(resultText))
	if len(m) < 4 {
		return ""
	}
	var secs int64
	if m[1] != "" {
		if h, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			secs += h * 3600
		}
	}
	if m[2] != "" {
		if mn, err := strconv.ParseInt(m[2], 10, 64); err == nil {
			secs += mn * 60
		}
	}
	if m[3] != "" {
		if s, err := strconv.ParseInt(m[3], 10, 64); err == nil {
			secs += s
		}
	}
	if secs <= 0 {
		return ""
	}
	return now.UTC().Add(time.Duration(secs) * time.Second).Format(time.RFC3339)
}

// TruncateUTF8Runes trims s to at most maxRunes Unicode code points without splitting multi-byte UTF-8.
func TruncateUTF8Runes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

// DetectRootRefusal reports whether stderr contains Claude CLI's root/sudo bypass refusal message.
func DetectRootRefusal(stderr string) bool {
	return strings.Contains(stderr, RootRefusalMarker)
}

// DetectConversationMissing reports whether stderr/result indicates a missing `--resume` conversation ID.
func DetectConversationMissing(msg string) bool {
	return strings.Contains(msg, ConversationMissingError)
}

// FormatTurnError formats a user-facing turn status and error message from a Claude result frame.
func FormatTurnError(subtype, resultText string, errList []string, terminalReason string) (status string, msg string) {
	status, msg, _ = FormatTurnErrorDetailed(subtype, resultText, errList, terminalReason, 0, time.Now())
	return status, msg
}

// FormatErrorTerminalReason maps a known Claude Code terminal_reason value to a user-facing error message.
func FormatErrorTerminalReason(tr, trimmedResult string) (string, bool) {
	switch tr {
	case "api_error":
		if strings.HasPrefix(trimmedResult, "API Error:") {
			return TruncateUTF8Runes(trimmedResult, 500), true
		}
		return "Claude gave up after repeated API errors.", true
	case "malformed_tool_use_exhausted":
		return "Claude gave up after repeated malformed tool calls.", true
	case "budget_exhausted":
		return "Claude stopped: the turn's token budget was exhausted.", true
	case "structured_output_retry_exhausted":
		return "Claude could not produce the requested structured output.", true
	case "tool_deferred_unavailable":
		return "Claude could not resume a deferred tool call: the tool is no longer available.", true
	case "turn_setup_failed":
		return "Claude could not start the turn.", true
	case "blocking_limit", "prompt_too_long":
		return contextFullText, true
	case "rapid_refill_breaker", "compaction_refill_too_fast":
		return "Claude stopped: the context refilled too quickly after compaction.", true
	case "image_error":
		return "Claude stopped: an image in the conversation could not be processed.", true
	case "model_error":
		return "Claude stopped: the model returned an error.", true
	default:
		return "", false
	}
}

// FormatTurnErrorDetailed formats turn failure status, message, and RFC3339 rate-limit resetAt
// from result metadata, handling HTTP 403/400/503/529/429 and stripping `[ede_diagnostic]` errors.
func FormatTurnErrorDetailed(
	subtype, resultText string,
	errList []string,
	terminalReason string,
	apiErrorStatus int,
	receivedAt time.Time,
) (status string, msg string, resetAt string) {
	tr := strings.ToLower(strings.TrimSpace(terminalReason))
	if tr == "aborted_tools" || tr == "aborted_streaming" {
		return "interrupted", "", ""
	}
	trimmedResult := strings.TrimSpace(resultText)
	if receivedAt.IsZero() {
		receivedAt = time.Now()
	}

	if apiErrorStatus == 403 && trimmedResult != "" {
		return "failed", TruncateUTF8Runes(trimmedResult, 500), ""
	}
	if apiErrorStatus == 400 && strings.Contains(strings.ToLower(trimmedResult), "claude-code") && strings.Contains(strings.ToLower(trimmedResult), "version") {
		return "failed", TruncateUTF8Runes(trimmedResult, 500), ""
	}
	if apiErrorStatus == 503 && tr == "api_error" {
		if ra := parseGatewayCooldownResetAt(gateway503CooldownRE, trimmedResult, receivedAt); ra != "" {
			return "failed", "Claude API rate limit reached. Try again later.", ra
		}
	}
	if apiErrorStatus == 529 {
		return "failed", "Claude API is overloaded (529). Try again shortly.", ""
	}
	if apiErrorStatus == 429 {
		ra := ""
		if strings.HasPrefix(trimmedResult, "API Error: Request rejected (429) · All credentials for model ") {
			ra = parseGatewayCooldownResetAt(gatewayCLIProxyOuter429RE, trimmedResult, receivedAt)
		} else if strings.HasPrefix(trimmedResult, "API Error:") {
			ra = parseGatewayCooldownResetAt(gateway429CooldownRE, trimmedResult, receivedAt)
		}
		return "failed", "Claude API rate limit reached. Try again later.", ra
	}

	if msg, ok := FormatErrorTerminalReason(tr, trimmedResult); ok {
		return "failed", msg, ""
	}

	sub := strings.ToLower(strings.TrimSpace(subtype))
	if strings.Contains(sub, "interrupt") {
		return "interrupted", "", ""
	}
	var parts []string
	for _, e := range errList {
		t := strings.TrimSpace(e)
		if t == "" || strings.HasPrefix(t, "[ede_diagnostic]") {
			continue
		}
		parts = append(parts, t)
	}
	if len(parts) > 0 {
		joined := strings.Join(parts, "; ")
		if strings.Contains(strings.ToLower(joined), "interrupt") {
			return "interrupted", "", ""
		}
		if strings.Contains(strings.ToLower(joined), "cancel") {
			return "cancelled", "", ""
		}
		return "failed", TruncateUTF8Runes(joined, 500), ""
	}
	if trimmedResult != "" {
		if strings.Contains(strings.ToLower(trimmedResult), "interrupt") {
			return "interrupted", "", ""
		}
		return "failed", TruncateUTF8Runes(trimmedResult, 500), ""
	}
	if sub != "" && sub != "success" {
		return "failed", fmt.Sprintf("claude turn failed: %s", subtype), ""
	}
	return "failed", "claude turn failed", ""
}
