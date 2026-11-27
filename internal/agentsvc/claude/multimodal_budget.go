//go:build !ios && !android

package claude

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/agentsvc"
	"math"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file exceeded %d byte limit", maxBytes)
	}
	return data, nil
}

// buildClaudeUserContentWithBudget constructs the `message.content` value for Claude stream-json
// user frames: reserves text + images BEFORE PDFs against the session-wide 28 MiB / 100-page budget,
// extracts Office/Notebook .txt sidecars, always includes saved path references, appends file refs
// before skill dispatch, and places media blocks before text (matching T3 Code ClaudeAdapterV2).
func buildClaudeUserContentWithBudget(req agentsvc.ProviderTurnRequest, skillTargets map[string]SkillTarget, budget *AttachmentBudget, reservationKey string) any {
	baseText, mentionsFrom := buildClaudePromptTextWithOffset(req)

	var (
		mediaBlocks      []map[string]any
		fileRefs         []string
		totalBase64Bytes int64
	)

	// Reserve prompt text bytes in session budget first.
	textBytes := int64(len(baseText))
	if textBytes > 0 {
		totalBase64Bytes += textBytes
		if budget != nil {
			_ = budget.ReserveBytes(reservationKey, textBytes)
		}
	}

	type imageCandidate struct {
		path string
		mime string
	}
	var imageCandidates []imageCandidate
	var pdfCandidates []string
	var otherFileCandidates []string
	seenPaths := make(map[string]bool)

	for _, m := range req.Media {
		p := strings.TrimSpace(m.Path)
		if p != "" {
			seenPaths[p] = true
		}
		switch m.Kind {
		case agentsvc.MediaKindLocalImage:
			if p != "" {
				imageCandidates = append(imageCandidates, imageCandidate{path: p, mime: m.MimeType})
			}
		case agentsvc.MediaKindFile:
			if strings.EqualFold(filepath.Ext(p), ".pdf") || strings.EqualFold(m.MimeType, "application/pdf") {
				if p != "" {
					pdfCandidates = append(pdfCandidates, p)
				}
			} else if p != "" {
				otherFileCandidates = append(otherFileCandidates, p)
			}
		default:
			if p != "" {
				otherFileCandidates = append(otherFileCandidates, p)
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
			imageCandidates = append(imageCandidates, imageCandidate{path: p})
		} else if strings.EqualFold(filepath.Ext(p), ".pdf") {
			pdfCandidates = append(pdfCandidates, p)
		} else {
			otherFileCandidates = append(otherFileCandidates, p)
		}
	}

	appendImage := func(path, explicitMime string) bool {
		clean := strings.TrimSpace(path)
		if clean == "" {
			return false
		}
		info, err := os.Stat(clean)
		if err != nil || info.IsDir() || info.Size() <= 0 {
			return false
		}
		estB64 := base64EncodedBlockBytes(info.Size())
		if totalBase64Bytes+estB64 > claudeMaxAttachmentBase64Bytes {
			return false
		}
		mt := normalizeClaudeImageMime(explicitMime, clean)
		if mt == "" {
			return false
		}
		data, err := readBoundedFile(clean, claudeMaxAttachmentBase64Bytes)
		if err != nil || len(data) == 0 {
			return false
		}
		actualB64 := base64EncodedBlockBytes(int64(len(data)))
		if totalBase64Bytes+actualB64 > claudeMaxAttachmentBase64Bytes {
			return false
		}
		if budget != nil && !budget.ReserveBytes(reservationKey, actualB64) {
			return false
		}
		totalBase64Bytes += actualB64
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
		estB64 := base64EncodedBlockBytes(info.Size())
		if totalBase64Bytes+estB64 > claudeMaxAttachmentBase64Bytes {
			return false
		}
		data, err := readBoundedFile(clean, claudeMaxPDFBytes)
		if err != nil || len(data) == 0 {
			return false
		}
		pages, okPages := EstimateClaudePDFPages(data)
		if !okPages || pages <= 0 {
			return false
		}
		actualB64 := base64EncodedBlockBytes(int64(len(data)))
		if totalBase64Bytes+actualB64 > claudeMaxAttachmentBase64Bytes {
			return false
		}
		if budget != nil && !budget.ReservePDF(reservationKey, pages, actualB64) {
			return false
		}
		if budget == nil && pages > claudeMaxSessionPDFPages {
			return false
		}
		totalBase64Bytes += actualB64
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

	// Pass 1: Process all images before PDFs so PDFs never crowd out images.
	for _, img := range imageCandidates {
		if appendImage(img.path, img.mime) {
			fileRefs = append(fileRefs, fmt.Sprintf("[Attached image is saved at: %s]", img.path))
		} else {
			fileRefs = append(fileRefs, img.path)
		}
	}
	// Pass 2: Process PDFs with remaining budget.
	for _, pdfPath := range pdfCandidates {
		if appendPDF(pdfPath) {
			fileRefs = append(fileRefs, fmt.Sprintf("[Attached PDF is saved at: %s]", pdfPath))
		} else {
			fileRefs = append(fileRefs, pdfPath)
		}
	}
	// Pass 3: Process other files + extract Office/Notebook .txt sidecars when supported.
	for _, fp := range otherFileCandidates {
		if sidecar := ExtractDocumentTextSidecar(fp); sidecar != "" {
			fileRefs = append(fileRefs, fmt.Sprintf("%s (extracted text saved at: %s)", fp, sidecar))
		} else {
			fileRefs = append(fileRefs, fp)
		}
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

	if len(req.Skills) > 0 {
		merged := make(map[string]SkillTarget, len(skillTargets)+len(req.Skills))
		for k, v := range skillTargets {
			merged[k] = v
		}
		var chipNames []string
		for _, sk := range req.Skills {
			name := strings.TrimSpace(sk.Name)
			if name == "" {
				continue
			}
			pth := strings.TrimSpace(sk.Path)
			if existing, exists := merged[name]; !exists {
				merged[name] = SkillTarget{
					Path:               pth,
					UserInvocationOnly: sk.UserInvocationOnly,
					CommandName:        inferClaudePluginCommandName(name, pth),
				}
			} else {
				if sk.UserInvocationOnly && !existing.UserInvocationOnly {
					existing.UserInvocationOnly = true
				}
				if existing.Path == "" && pth != "" {
					existing.Path = pth
				}
				if existing.CommandName == "" {
					existing.CommandName = inferClaudePluginCommandName(name, existing.Path)
				}
				merged[name] = existing
			}
			chipNames = append(chipNames, name)
		}
		skillTargets = merged
		baseText = injectUnmentionedClaudeChipSkills(baseText, mentionsFrom, chipNames, skillTargets)
	}

	dispatch := PlanSkillDispatchFrom(baseText, mentionsFrom, skillTargets)
	if fileRefBlock != "" {
		if dispatch != nil {
			if dispatch.LeadingText != "" {
				dispatch.LeadingText = dispatch.LeadingText + "\n\n" + fileRefBlock
			} else if dispatch.CommandText != "" {
				dispatch.CommandText = dispatch.CommandText + "\n\n" + fileRefBlock
			} else {
				dispatch.LeadingText = fileRefBlock
			}
		} else if strings.TrimSpace(baseText) == "" {
			baseText = fileRefBlock
		} else {
			baseText = baseText + "\n\n" + fileRefBlock
		}
	}

	if len(mediaBlocks) == 0 && (dispatch == nil || dispatch.LeadingText == "") {
		if dispatch != nil && dispatch.CommandText != "" {
			return dispatch.CommandText
		}
		return baseText
	}

	// Place media blocks BEFORE text blocks (matching T3 Code ClaudeAdapterV2:3445-3473).
	blocks := make([]map[string]any, 0, len(mediaBlocks)+2)
	blocks = append(blocks, mediaBlocks...)
	if dispatch != nil {
		if dispatch.LeadingText != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": dispatch.LeadingText})
		}
		if dispatch.CommandText != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": dispatch.CommandText})
		}
	} else if baseText != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": baseText})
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
// Matches T3 Code's claudeLedgerDelta: requires explicit non-nil prev baseline (initialized to
// an empty map at process start) and returns nil if any counter decreased or inputs are nil.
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
	claudeContextFullText     = "Claude stopped: the prompt exceeds the model's context window. Run /compact or start a new thread."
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

// truncateUTF8Runes trims s to at most maxRunes Unicode code points without splitting multi-byte UTF-8 (#40075).
func truncateUTF8Runes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

// DetectClaudeRootRefusal checks stderr for Claude CLI's root/sudo `--dangerously-skip-permissions` refusal.
func DetectClaudeRootRefusal(stderr string) bool {
	return strings.Contains(stderr, ClaudeRootRefusalMarker)
}

// DetectClaudeConversationMissing checks stderr/result for missing resume conversation ID errors.
func DetectClaudeConversationMissing(msg string) bool {
	return strings.Contains(msg, ClaudeConversationMissingError)
}

// FormatTurnError formats a clear user-facing error for Claude result errors and startup exits.
func FormatTurnError(subtype, resultText string, errList []string, terminalReason string) (status string, msg string) {
	status, msg, _ = FormatTurnErrorDetailed(subtype, resultText, errList, terminalReason, 0, time.Now())
	return status, msg
}

func formatClaudeErrorTerminalReason(tr, trimmedResult string) (string, bool) {
	switch tr {
	case "api_error":
		if strings.HasPrefix(trimmedResult, "API Error:") {
			return truncateUTF8Runes(trimmedResult, 500), true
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
		return claudeContextFullText, true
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

// FormatTurnErrorDetailed mirrors T3 Code ClaudeAdapterV2's full terminal_reason, 429/529/403,
// CLIProxyAPI outer gateway cooldown parsing (#37692, #39695), UTF-8-safe truncation (#40075),
// and [ede_diagnostic] filtering.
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

	// Match T3 Code ClaudeAdapterV2:12445-12447: on 403 permission denial, preserve Claude's actual
	// API error text rather than mislabeling it as an authentication failure (re-signing in cannot fix 403).
	if apiErrorStatus == 403 && trimmedResult != "" {
		return "failed", truncateUTF8Runes(trimmedResult, 500), ""
	}
	// Detect API proxy rewriting Claude Code version on 400 error (matching T3 Code claudeRewrittenVersion).
	if apiErrorStatus == 400 && strings.Contains(strings.ToLower(trimmedResult), "claude-code") && strings.Contains(strings.ToLower(trimmedResult), "version") {
		return "failed", truncateUTF8Runes(trimmedResult, 500), ""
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
		if strings.HasPrefix(trimmedResult, "API Error: Request rejected (429) · All credentials for model ") {
			// Match T3 Code #37692: for CLIProxyAPI outer 429, ONLY parse the trailing outer cooldown;
			// never fall back to a nested upstream `(reset after ...)` inside the body.
			ra = parseGatewayCooldownResetAt(gatewayCLIProxyOuter429RE, trimmedResult, receivedAt)
		} else if strings.HasPrefix(trimmedResult, "API Error:") {
			ra = parseGatewayCooldownResetAt(gateway429CooldownRE, trimmedResult, receivedAt)
		}
		return "failed", "Claude API rate limit reached. Try again later.", ra
	}

	if msg, ok := formatClaudeErrorTerminalReason(tr, trimmedResult); ok {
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
		return "failed", truncateUTF8Runes(joined, 500), ""
	}
	if trimmedResult != "" {
		if strings.Contains(strings.ToLower(trimmedResult), "interrupt") {
			return "interrupted", "", ""
		}
		return "failed", truncateUTF8Runes(trimmedResult, 500), ""
	}
	if sub != "" && sub != "success" {
		return "failed", fmt.Sprintf("claude turn failed: %s", subtype), ""
	}
	return "failed", "claude turn failed", ""
}

// --- Structured Workflow Progress State Machine (Matching T3 Code claudeWorkflowProgress.ts) ---

type WorkflowProgressEntry struct {
	Type           string `json:"type"`
	ID             string `json:"id,omitempty"`
	AgentID        string `json:"agentId,omitempty"`
	Index          *int   `json:"index,omitempty"`
	Title          string `json:"title,omitempty"`
	Label          string `json:"label,omitempty"`
	State          string `json:"state,omitempty"`
	PhaseTitle     string `json:"phaseTitle,omitempty"`
	Model          string `json:"model,omitempty"`
	Attempt        int    `json:"attempt,omitempty"`
	ToolCalls      int    `json:"toolCalls,omitempty"`
	Tokens         int64  `json:"tokens,omitempty"`
	TotalTokens    int64  `json:"totalTokens,omitempty"`
	DurationMs     int64  `json:"durationMs,omitempty"`
	StartedAt      *int64 `json:"startedAt,omitempty"`
	LastProgressAt *int64 `json:"lastProgressAt,omitempty"`
	CompletedAt    *int64 `json:"completedAt,omitempty"`
	PromptPreview  string `json:"promptPreview,omitempty"`
	ResultPreview  string `json:"resultPreview,omitempty"`
}

func (e WorkflowProgressEntry) effectiveKey() string {
	if k := strings.TrimSpace(e.AgentID); k != "" {
		return k
	}
	if k := strings.TrimSpace(e.ID); k != "" {
		return k
	}
	if e.Index != nil {
		return fmt.Sprintf("agent-%d", *e.Index)
	}
	return strings.TrimSpace(e.Label)
}

func (e WorkflowProgressEntry) effectiveTokens() int64 {
	if e.Tokens > 0 {
		return e.Tokens
	}
	return e.TotalTokens
}

type WorkflowProgressState struct {
	Phases []string
	Agents map[string]WorkflowProgressEntry
	Order  []string
}

func normalizeWorkflowState(st string, startedAt *int64) string {
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "queued":
		return "queued"
	case "start":
		if startedAt == nil {
			return "queued"
		}
		return "running"
	case "", "running":
		return "running"
	case "done", "completed":
		return "completed"
	case "error", "failed":
		return "failed"
	case "cancelled", "canceled":
		return "cancelled"
	default:
		return strings.ToLower(strings.TrimSpace(st))
	}
}

func workflowStateRank(st string) int {
	switch st {
	case "queued":
		return 1
	case "running":
		return 2
	case "completed", "failed", "cancelled":
		return 3
	default:
		return 0
	}
}

// MergeWorkflowProgress merges incoming workflow_progress frames with regression guards
// (preventing out-of-order attempt/state rollbacks) and returns formatted delta lines.
func MergeWorkflowProgress(state *WorkflowProgressState, entries []WorkflowProgressEntry) string {
	if state == nil || len(entries) == 0 {
		return ""
	}
	if state.Agents == nil {
		state.Agents = make(map[string]WorkflowProgressEntry)
	}
	var lines []string
	for _, e := range entries {
		switch e.Type {
		case "workflow_phase":
			title := strings.TrimSpace(e.Title)
			if title == "" {
				continue
			}
			dup := false
			for _, p := range state.Phases {
				if p == title {
					dup = true
					break
				}
			}
			if !dup {
				state.Phases = append(state.Phases, title)
				lines = append(lines, "Phase: "+title)
			}
		case "workflow_agent":
			key := e.effectiveKey()
			if key == "" {
				continue
			}
			e.State = normalizeWorkflowState(e.State, e.StartedAt)
			e.TotalTokens = e.effectiveTokens()
			if prev, exists := state.Agents[key]; exists {
				// Guard against attempt or state regression (including attempt=0 against prev.Attempt>0 and terminal flip).
				if prev.Attempt > 0 && e.Attempt < prev.Attempt {
					continue
				}
				if e.Attempt == prev.Attempt {
					curRank := workflowStateRank(e.State)
					prevRank := workflowStateRank(prev.State)
					if curRank < prevRank {
						continue
					}
					if curRank == 3 && prevRank == 3 && e.State != prev.State {
						continue
					}
				}
				if prev.State == e.State &&
					prev.ToolCalls == e.ToolCalls &&
					prev.TotalTokens == e.TotalTokens &&
					prev.DurationMs == e.DurationMs &&
					prev.ResultPreview == e.ResultPreview &&
					prev.Model == e.Model &&
					prev.PhaseTitle == e.PhaseTitle {
					continue
				}
			} else {
				state.Order = append(state.Order, key)
			}
			state.Agents[key] = e
			lbl := strings.TrimSpace(e.Label)
			if lbl == "" {
				lbl = key
			}
			var meta []string
			if e.ToolCalls > 0 {
				meta = append(meta, fmt.Sprintf("%d tools", e.ToolCalls))
			}
			if e.TotalTokens > 0 {
				meta = append(meta, fmt.Sprintf("%d tok", e.TotalTokens))
			}
			if e.DurationMs > 0 {
				meta = append(meta, fmt.Sprintf("%.1fs", float64(e.DurationMs)/1000.0))
			}
			if len(meta) > 0 {
				lines = append(lines, fmt.Sprintf("- %s [%s] (%s)", lbl, e.State, strings.Join(meta, ", ")))
			} else {
				lines = append(lines, fmt.Sprintf("- %s [%s]", lbl, e.State))
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}
