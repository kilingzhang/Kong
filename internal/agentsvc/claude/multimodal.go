//go:build !ios && !android

package claude

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentsvc"
)

const (
	claudeMaxImageBytes    = 10 * 1024 * 1024
	claudeMaxPDFBytes      = 20 * 1024 * 1024
	claudeMaxTotalDocBytes = 32 * 1024 * 1024
)

// SkillTarget describes a Claude skill candidate used when rewriting inline $skill mentions.
type SkillTarget struct {
	Path               string
	UserInvocationOnly bool
}

// SkillDispatch holds the split text blocks for Claude's single-leading-skill expansion rule.
type SkillDispatch struct {
	LeadingText string
	CommandText string
}

var skillMentionRE = regexp.MustCompile(`(^|\s)\$([a-zA-Z0-9][a-zA-Z0-9:_-]*)(\s|$)`)

// PlanSkillDispatch aligns with T3 Code's planClaudeSkillDispatch:
// Claude Code expands only one `/skill` at the start of a text block, treating everything after
// it as ARGUMENTS. Move the last matched `$skill` into its own trailing `/name ...` block and
// annotate earlier user-invocation-only skills with their file path.
func PlanSkillDispatch(prompt string, skills map[string]SkillTarget) *SkillDispatch {
	if len(skills) == 0 || !strings.Contains(prompt, "$") {
		return nil
	}
	type matchHit struct {
		name  string
		skill SkillTarget
		start int
		end   int
	}
	var hits []matchHit
	all := skillMentionRE.FindAllStringSubmatchIndex(prompt, -1)
	for _, idx := range all {
		if len(idx) < 6 {
			continue
		}
		name := prompt[idx[4]:idx[5]]
		// Ignore numeric currency-like tokens such as $100, $10k.
		if isNumericToken(name) {
			continue
		}
		sk, ok := skills[name]
		if !ok {
			continue
		}
		// Start right at '$', which is end of group 1 (idx[3]).
		hits = append(hits, matchHit{
			name:  name,
			skill: sk,
			start: idx[3],
			end:   idx[5],
		})
	}
	if len(hits) == 0 {
		return nil
	}
	last := hits[len(hits)-1]
	annotated := map[string]bool{last.name: true}
	var leading strings.Builder
	cursor := 0
	for _, h := range hits {
		leading.WriteString(prompt[cursor:h.start])
		leading.WriteByte('/')
		leading.WriteString(h.name)
		if h.skill.UserInvocationOnly && !annotated[h.name] && strings.TrimSpace(h.skill.Path) != "" {
			leading.WriteString(" [The user invoked this skill. Follow the instructions at: ")
			leading.WriteString(h.skill.Path)
			leading.WriteByte(']')
			annotated[h.name] = true
		}
		cursor = h.end
	}
	leading.WriteString(prompt[cursor:])

	leadingStr := ""
	if strings.TrimSpace(prompt[:last.start]) != "" {
		leadingStr = strings.TrimRight(leading.String(), " \t\r\n")
	}
	commandStr := strings.TrimRight("/"+last.name+prompt[last.end:], " \t\r\n")
	return &SkillDispatch{
		LeadingText: leadingStr,
		CommandText: commandStr,
	}
}

func isNumericToken(s string) bool {
	if s == "" {
		return false
	}
	hasAlpha := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			hasAlpha = true
			break
		}
	}
	if !hasAlpha {
		return true
	}
	if len(s) >= 2 {
		last := s[len(s)-1]
		if last == 'k' || last == 'K' || last == 'm' || last == 'M' || last == 'b' || last == 'B' || last == 't' || last == 'T' {
			allDigits := true
			for _, r := range s[:len(s)-1] {
				if (r < '0' || r > '9') && r != '_' {
					allDigits = false
					break
				}
			}
			if allDigits {
				return true
			}
		}
	}
	return false
}

// buildClaudeUserContent constructs the `message.content` value for Claude stream-json user frames.
// When there are no multimodal blocks and no multi-block skill splits, it returns a plain string
// (preserving exact wire compatibility). When images, PDFs, or split skill blocks are present,
// it returns an Anthropic content block array.
func buildClaudeUserContent(req agentsvc.ProviderTurnRequest, skillTargets map[string]SkillTarget) any {
	baseText := buildClaudePromptText(req)

	var (
		mediaBlocks []map[string]any
		fileRefs    []string
		totalBytes  int64
	)

	appendImage := func(path, explicitMime string) bool {
		clean := strings.TrimSpace(path)
		if clean == "" {
			return false
		}
		info, err := os.Stat(clean)
		if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > claudeMaxImageBytes {
			return false
		}
		if totalBytes+info.Size() > claudeMaxTotalDocBytes {
			return false
		}
		mt := normalizeClaudeImageMime(explicitMime, clean)
		if mt == "" {
			return false
		}
		data, err := os.ReadFile(clean)
		if err != nil || len(data) == 0 {
			return false
		}
		totalBytes += int64(len(data))
		mediaBlocks = append(mediaBlocks, map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": mt,
				"data":       base64.StdEncoding.EncodeToString(data),
			},
		})
		return true
	}

	appendPDF := func(path string) bool {
		clean := strings.TrimSpace(path)
		if clean == "" {
			return false
		}
		info, err := os.Stat(clean)
		if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > claudeMaxPDFBytes {
			return false
		}
		if totalBytes+info.Size() > claudeMaxTotalDocBytes {
			return false
		}
		data, err := os.ReadFile(clean)
		if err != nil || len(data) == 0 {
			return false
		}
		totalBytes += int64(len(data))
		mediaBlocks = append(mediaBlocks, map[string]any{
			"type": "document",
			"source": map[string]any{
				"type":       "base64",
				"media_type": "application/pdf",
				"data":       base64.StdEncoding.EncodeToString(data),
			},
		})
		return true
	}

	seenPaths := make(map[string]bool)
	for _, m := range req.Media {
		p := strings.TrimSpace(m.Path)
		if p != "" {
			seenPaths[p] = true
		}
		switch m.Kind {
		case agentsvc.MediaKindLocalImage:
			if !appendImage(p, m.MimeType) && p != "" {
				fileRefs = append(fileRefs, p)
			}
		case agentsvc.MediaKindFile:
			if strings.EqualFold(filepath.Ext(p), ".pdf") || strings.EqualFold(m.MimeType, "application/pdf") {
				if !appendPDF(p) && p != "" {
					fileRefs = append(fileRefs, p)
				}
			} else if p != "" {
				fileRefs = append(fileRefs, p)
			}
		default:
			if p != "" {
				fileRefs = append(fileRefs, p)
			} else if u := strings.TrimSpace(m.URL); u != "" {
				fileRefs = append(fileRefs, u)
			}
		}
	}
	for _, att := range req.Attachments {
		p := strings.TrimSpace(att)
		if p == "" || seenPaths[p] {
			continue
		}
		seenPaths[p] = true
		if normalizeClaudeImageMime("", p) != "" {
			if appendImage(p, "") {
				continue
			}
		} else if strings.EqualFold(filepath.Ext(p), ".pdf") {
			if appendPDF(p) {
				continue
			}
		}
		fileRefs = append(fileRefs, p)
	}

	var fileRefBlock string
	if len(fileRefs) > 0 {
		var refBuf strings.Builder
		refBuf.WriteString("Attached files:\n")
		for _, p := range fileRefs {
			refBuf.WriteString("- ")
			refBuf.WriteString(p)
			refBuf.WriteByte('\n')
		}
		fileRefBlock = strings.TrimRight(refBuf.String(), "\n")
	}

	// Merge explicit req.Skills into skillTargets if provided.
	if len(req.Skills) > 0 {
		merged := make(map[string]SkillTarget, len(skillTargets)+len(req.Skills))
		for k, v := range skillTargets {
			merged[k] = v
		}
		for _, sk := range req.Skills {
			name := strings.TrimSpace(sk.Name)
			if name == "" {
				continue
			}
			if _, exists := merged[name]; !exists {
				merged[name] = SkillTarget{Path: strings.TrimSpace(sk.Path)}
			}
		}
		skillTargets = merged
	}

	dispatch := PlanSkillDispatch(baseText, skillTargets)
	appendRefs := func(text string) string {
		if fileRefBlock == "" {
			return text
		}
		if strings.TrimSpace(text) == "" {
			return fileRefBlock
		}
		return text + "\n\n" + fileRefBlock
	}

	if dispatch != nil {
		dispatch.LeadingText = appendRefs(dispatch.LeadingText)
	} else {
		baseText = appendRefs(baseText)
	}

	if len(mediaBlocks) == 0 && (dispatch == nil || dispatch.LeadingText == "") {
		if dispatch != nil && dispatch.CommandText != "" {
			return dispatch.CommandText
		}
		return baseText
	}

	blocks := make([]map[string]any, 0, len(mediaBlocks)+2)
	if dispatch != nil {
		if dispatch.LeadingText != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": dispatch.LeadingText})
		}
		blocks = append(blocks, mediaBlocks...)
		if dispatch.CommandText != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": dispatch.CommandText})
		}
	} else {
		if baseText != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": baseText})
		}
		blocks = append(blocks, mediaBlocks...)
	}
	return blocks
}

func normalizeClaudeImageMime(explicit, path string) string {
	mt := strings.ToLower(strings.TrimSpace(explicit))
	if mt == "" {
		mt = strings.ToLower(strings.TrimSpace(mime.TypeByExtension(filepath.Ext(path))))
	}
	if idx := strings.IndexByte(mt, ';'); idx >= 0 {
		mt = strings.TrimSpace(mt[:idx])
	}
	switch mt {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mt
	case "image/jpg":
		return "image/jpeg"
	default:
		return ""
	}
}

// ModelLedgerEntry captures cumulative token totals for one model inside one Claude CLI process.
type ModelLedgerEntry struct {
	Input         int64
	Output        int64
	ContextWindow int64
}

// ModelLedger maps model ID -> cumulative process-wide token usage from SDK result.modelUsage.
type ModelLedger map[string]ModelLedgerEntry

// LedgerDeltaUsage holds the process-wide incremental token growth between two result frames.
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
// Matches T3 Code's claudeLedgerDelta: returns nil if a counter decreased or inputs are nil.
func ComputeLedgerDelta(prev, cur ModelLedger) *LedgerDeltaUsage {
	if cur == nil {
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
	gateway503CooldownRE  = regexp.MustCompile(`^API Error: 503 \[[^\]\r\n]+\] \[429\]: \{"type":"error","error":\{"type":"rate_limit_error",[^\r\n]*\} \(reset after (?:(\d+)h ?)?(?:(\d+)m ?)?(?:(\d+)s)?\)`)
	gateway429CooldownRE  = regexp.MustCompile(`\(reset after (?:(\d+)h ?)?(?:(\d+)m ?)?(?:(\d+)s)?\)`)
	claudeContextFullText = "Claude stopped: the prompt exceeds the model's context window. Run /compact or start a new thread."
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

// FormatTurnError formats a clear user-facing error for Claude result errors and startup exits.
func FormatTurnError(subtype, resultText string, errList []string, terminalReason string) (status string, msg string) {
	status, msg, _ = FormatTurnErrorDetailed(subtype, resultText, errList, terminalReason, 0, time.Now())
	return status, msg
}

// FormatTurnErrorDetailed mirrors T3 Code ClaudeAdapterV2's full terminal_reason, 429/529,
// gateway cooldown reset parsing, and [ede_diagnostic] filtering.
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

	// Gateway 503 wrapping upstream 429 cooldown.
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
		if strings.HasPrefix(trimmedResult, "API Error:") {
			ra = parseGatewayCooldownResetAt(gateway429CooldownRE, trimmedResult, receivedAt)
		}
		return "failed", "Claude API rate limit reached. Try again later.", ra
	}

	switch tr {
	case "api_error":
		if strings.HasPrefix(trimmedResult, "API Error:") {
			if len(trimmedResult) > 500 {
				trimmedResult = trimmedResult[:500]
			}
			return "failed", trimmedResult, ""
		}
		return "failed", "Claude gave up after repeated API errors.", ""
	case "malformed_tool_use_exhausted":
		return "failed", "Claude gave up after repeated malformed tool calls.", ""
	case "budget_exhausted":
		return "failed", "Claude stopped: the turn's token budget was exhausted.", ""
	case "structured_output_retry_exhausted":
		return "failed", "Claude could not produce the requested structured output.", ""
	case "tool_deferred_unavailable":
		return "failed", "Claude could not resume a deferred tool call: the tool is no longer available.", ""
	case "turn_setup_failed":
		return "failed", "Claude could not start the turn.", ""
	case "blocking_limit", "prompt_too_long":
		return "failed", claudeContextFullText, ""
	case "rapid_refill_breaker", "compaction_refill_too_fast":
		return "failed", "Claude stopped: the context refilled too quickly after compaction.", ""
	case "image_error":
		return "failed", "Claude stopped: an image in the conversation could not be processed.", ""
	case "model_error":
		return "failed", "Claude stopped: the model returned an error.", ""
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
		return "failed", joined, ""
	}
	if trimmedResult != "" {
		if strings.Contains(strings.ToLower(trimmedResult), "interrupt") {
			return "interrupted", "", ""
		}
		return "failed", trimmedResult, ""
	}
	if sub != "" && sub != "success" {
		return "failed", fmt.Sprintf("claude turn failed: %s", subtype), ""
	}
	return "failed", "claude turn failed", ""
}
