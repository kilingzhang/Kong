//go:build !ios && !android

package antigravity

import (
	"encoding/json"
	"fmt"
	"kong/internal/agentsvc"
	"net/url"
	"os"
	"sort"
	"strings"
)

const (
	agyToolTextLimit      = 8_000
	agyToolTextTruncated  = "[Earlier output truncated]\n\n"
	agyWarningTextLimit   = 512
	agyPreEditFileLimit   = 1024 * 1024
	agyEditTextBudget     = 256 * 1024
	agyPayloadNodeBudget  = 512
	agyPayloadTextBudget  = 64_000
	agyPayloadMaxDepth    = 12
	agySecurityWarningKey = "agy.security.warning"
)

type agyPayloadBudget struct {
	nodes int
	text  int
}

func firstNonZeroInt64(vals ...int64) int64 {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

func boundAntigravityToolText(text string, limit int) string {
	if limit <= 0 {
		limit = agyToolTextLimit
	}
	if len(text) <= limit {
		return text
	}
	start := len(text) - limit
	// Advance to a valid UTF-8 rune boundary.
	for start < len(text) && (text[start]&0xc0) == 0x80 {
		start++
	}
	return agyToolTextTruncated + text[start:]
}

func isCutAntigravityToolText(text string) bool {
	return strings.Contains(text, agyToolTextTruncated)
}

func sanitizeAntigravityValue(v any, budget *agyPayloadBudget, depth int) (any, bool) {
	if depth > agyPayloadMaxDepth || budget.nodes <= 0 {
		return nil, false
	}
	budget.nodes--

	switch val := v.(type) {
	case string:
		lower := strings.ToLower(strings.TrimSpace(val))
		if strings.HasPrefix(lower, "data:image/") || budget.text <= 0 {
			return nil, false
		}
		limit := min(agyToolTextLimit, budget.text)
		clean := boundAntigravityToolText(val, limit)
		budget.text -= len(clean)
		return clean, true
	case []any:
		out := make([]any, 0, len(val))
		for _, entry := range val {
			if budget.nodes <= 0 {
				break
			}
			if s, ok := sanitizeAntigravityValue(entry, budget, depth+1); ok {
				out = append(out, s)
			}
		}
		return out, true
	case map[string]any:
		out := make(map[string]any, len(val))
		typeStr, _ := val["type"].(string)
		mimeStr, _ := val["mimeType"].(string)
		combA, _ := val["combinedOutput"].(string)
		combB, _ := val["combined_output"].(string)
		for k, entry := range val {
			if budget.nodes <= 0 {
				break
			}
			if typeStr == "image" && (k == "data" || k == "blob") {
				continue
			}
			if k == "blob" && strings.HasPrefix(strings.ToLower(mimeStr), "image/") {
				continue
			}
			if k == "formatted_output" || k == "formattedOutput" {
				if es, ok := entry.(string); ok && (es == combA || es == combB) {
					continue
				}
			}
			if s, ok := sanitizeAntigravityValue(entry, budget, depth+1); ok {
				out[k] = s
			}
		}
		return out, true
	default:
		return val, true
	}
}

func sanitizeAntigravityJSONPayload(raw json.RawMessage, textBudget int) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return raw
	}
	if textBudget <= 0 {
		textBudget = agyPayloadTextBudget
	}
	sanitized, ok := sanitizeAntigravityValue(decoded, &agyPayloadBudget{
		nodes: agyPayloadNodeBudget,
		text:  textBudget,
	}, 0)
	if !ok {
		return nil
	}
	encoded, err := json.Marshal(sanitized)
	if err != nil {
		return raw
	}
	return encoded
}

func sanitizeAntigravityMetaMap(meta map[string]any) map[string]any {
	if len(meta) == 0 {
		return meta
	}
	sanitized, ok := sanitizeAntigravityValue(meta, &agyPayloadBudget{
		nodes: agyPayloadNodeBudget,
		text:  agyPayloadTextBudget,
	}, 0)
	if !ok {
		return nil
	}
	if m, ok := sanitized.(map[string]any); ok {
		return m
	}
	return nil
}

// extractAntigravitySecurityWarning reads _meta["agy.security.warning"] from an
// ACP permission option (typically allow_always), matching T3 Code AntigravityProtocol.ts.
func extractAntigravitySecurityWarning(opt agyPermissionOption) string {
	if len(opt.Meta) == 0 {
		return ""
	}
	raw, ok := opt.Meta[agySecurityWarningKey]
	if !ok || raw == nil {
		return ""
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return ""
	}
	msg, _ := obj["message"].(string)
	title, _ := obj["title"].(string)
	text := strings.TrimSpace(agentsvc.FirstNonEmptyString(msg, title))
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) > agyWarningTextLimit {
		return string(runes[:agyWarningTextLimit-3]) + "..."
	}
	return text
}

type agyReplacementChunk struct {
	TargetContent      string
	ReplacementContent string
	StartLine          int
	EndLine            int
}

func parseAntigravityReplacementChunks(rawInput json.RawMessage) ([]agyReplacementChunk, bool) {
	if len(rawInput) == 0 {
		return nil, false
	}
	var root map[string]any
	if err := json.Unmarshal(rawInput, &root); err != nil || len(root) == 0 {
		return nil, false
	}
	parseOne := func(m map[string]any) (agyReplacementChunk, bool) {
		target, hasTarget := readPascalOrSnakeString(m, "TargetContent", "target_content")
		repl, hasRepl := readPascalOrSnakeString(m, "ReplacementContent", "replacement_content")
		if !hasTarget || !hasRepl {
			return agyReplacementChunk{}, false
		}
		startLine := readPascalOrSnakePositiveInt(m, "StartLine", "start_line")
		endLine := readPascalOrSnakePositiveInt(m, "EndLine", "end_line")
		return agyReplacementChunk{
			TargetContent:      target,
			ReplacementContent: repl,
			StartLine:          startLine,
			EndLine:            endLine,
		}, true
	}

	rawChunks, hasChunks := root["ReplacementChunks"]
	if !hasChunks || rawChunks == nil {
		rawChunks = root["replacement_chunks"]
	}
	if list, ok := rawChunks.([]any); ok && len(list) > 0 {
		out := make([]agyReplacementChunk, 0, len(list))
		for _, item := range list {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, false
			}
			ch, ok := parseOne(m)
			if !ok {
				return nil, false
			}
			out = append(out, ch)
		}
		return out, len(out) > 0
	}

	if ch, ok := parseOne(root); ok {
		return []agyReplacementChunk{ch}, true
	}
	return nil, false
}

func readPascalOrSnakeString(m map[string]any, pascal, snake string) (string, bool) {
	if v, ok := m[pascal]; ok && v != nil {
		if s, ok := v.(string); ok {
			return s, true
		}
	}
	if v, ok := m[snake]; ok && v != nil {
		if s, ok := v.(string); ok {
			return s, true
		}
	}
	return "", false
}

func readPascalOrSnakePositiveInt(m map[string]any, pascal, snake string) int {
	for _, key := range []string{pascal, snake} {
		if v, ok := m[key]; ok && v != nil {
			switch n := v.(type) {
			case float64:
				if n >= 1 && n == float64(int(n)) {
					return int(n)
				}
			case int:
				if n >= 1 {
					return n
				}
			}
		}
	}
	return 0
}

func readAntigravityPreEditFile(path string) (string, bool) {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return "", false
	}
	st, err := os.Stat(clean)
	if err != nil || st.IsDir() || st.Size() > agyPreEditFileLimit {
		return "", false
	}
	data, err := os.ReadFile(clean)
	if err != nil {
		return "", false
	}
	return string(data), true
}

// uniqueAntigravityStartLine finds the 1-based line number of the unique whole-line
// occurrence of snippet within [fromLine, toLine] in text, matching T3 Code AntigravityEditLocation.ts.
func uniqueAntigravityStartLine(text, snippet string, fromLine, toLine int) (int, bool) {
	if text == "" || snippet == "" {
		return 0, false
	}
	if fromLine < 1 {
		fromLine = 1
	}
	foundLine := 0
	foundWhole := false
	line := 1
	lineStart := 0
	nextBreak := strings.IndexByte(text, '\n')

	searchFrom := 0
	for {
		rel := strings.Index(text[searchFrom:], snippet)
		if rel < 0 {
			break
		}
		idx := searchFrom + rel
		searchFrom = idx + 1

		for nextBreak >= 0 && nextBreak < idx {
			line++
			lineStart = nextBreak + 1
			if nl := strings.IndexByte(text[lineStart:], '\n'); nl >= 0 {
				nextBreak = lineStart + nl
			} else {
				nextBreak = -1
			}
		}
		if toLine > 0 && line > toLine {
			break
		}
		if line < fromLine {
			continue
		}
		if foundLine != 0 {
			// Ambiguous multiple matches in range.
			return 0, false
		}
		end := idx + len(snippet)
		whole := idx == lineStart && (end == len(text) || strings.HasSuffix(snippet, "\n") || text[end] == '\n')
		foundLine = line
		foundWhole = whole
	}
	if foundLine != 0 && foundWhole {
		return foundLine, true
	}
	return 0, false
}

// buildAntigravityLocatedPatch computes a unified diff patch with real pre-edit line numbers
// from Antigravity's replace_file_content / multi_replace_file_content rawInput.
// Returns (patch, omitted, ok).
func buildAntigravityLocatedPatch(
	filePath string,
	rawInput json.RawMessage,
	locLine *int,
	preEditText string,
	hasPreEdit bool,
) (string, bool, bool) {
	chunks, ok := parseAntigravityReplacementChunks(rawInput)
	if !ok || len(chunks) == 0 {
		return "", false, false
	}

	totalBytes := 0
	for _, ch := range chunks {
		if isCutAntigravityToolText(ch.TargetContent) || isCutAntigravityToolText(ch.ReplacementContent) {
			return "", true, true
		}
		totalBytes += len(ch.TargetContent) + len(ch.ReplacementContent)
		if totalBytes > agyEditTextBudget {
			return "", true, true
		}
	}

	normFile := strings.ReplaceAll(preEditText, "\r\n", "\n")
	var fileLines []string
	if hasPreEdit && normFile != "" {
		fileLines = strings.Split(strings.TrimSuffix(normFile, "\n"), "\n")
	}

	type placedChunk struct {
		chunk     agyReplacementChunk
		startLine int // 1-based, 0 if unlocated
		order     int
	}
	placed := make([]placedChunk, 0, len(chunks))
	allLocated := true
	anyLocated := false
	for i, ch := range chunks {
		targetNorm := strings.ReplaceAll(ch.TargetContent, "\r\n", "\n")
		start := 0
		if hasPreEdit {
			if ch.StartLine > 0 || ch.EndLine > 0 {
				if line, ok := uniqueAntigravityStartLine(normFile, targetNorm, ch.StartLine, ch.EndLine); ok {
					start = line
				}
			}
			if start == 0 {
				if line, ok := uniqueAntigravityStartLine(normFile, targetNorm, 1, 0); ok {
					start = line
				}
			}
		}
		if start == 0 && len(chunks) == 1 && locLine != nil && *locLine > 0 {
			start = *locLine
		}
		if start > 0 {
			anyLocated = true
		} else {
			allLocated = false
		}
		placed = append(placed, placedChunk{chunk: ch, startLine: start, order: i})
	}

	if anyLocated && !allLocated {
		// Never mix placed and unplaced chunks in a single patch.
		for i := range placed {
			placed[i].startLine = 0
		}
		allLocated = false
	}

	if allLocated {
		sort.SliceStable(placed, func(i, j int) bool {
			if placed[i].startLine != placed[j].startLine {
				return placed[i].startLine < placed[j].startLine
			}
			return placed[i].order < placed[j].order
		})
	}

	var hunks []string
	lineDelta := 0
	for _, pc := range placed {
		hunk, delta := buildUnifiedHunkAtLine(pc.chunk.TargetContent, pc.chunk.ReplacementContent, pc.startLine, lineDelta, fileLines)
		if hunk == "" {
			continue
		}
		hunks = append(hunks, hunk)
		if allLocated {
			lineDelta += delta
		}
	}
	if len(hunks) == 0 {
		return "", false, false
	}
	patch := strings.Join(hunks, "\n")
	if len(patch) > agyToolTextLimit {
		return "", true, true
	}
	return patch, false, true
}

func buildUnifiedHunkAtLine(oldText, newText string, baseOldLine, lineDelta int, fileLines []string) (string, int) {
	oldClean := strings.ReplaceAll(oldText, "\r\n", "\n")
	newClean := strings.ReplaceAll(newText, "\r\n", "\n")
	if oldClean == newClean {
		return "", 0
	}
	oldLines := strings.Split(strings.TrimSuffix(oldClean, "\n"), "\n")
	newLines := strings.Split(strings.TrimSuffix(newClean, "\n"), "\n")
	if oldClean == "" {
		oldLines = nil
	}
	if newClean == "" {
		newLines = nil
	}

	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < (len(oldLines)-prefix) && suffix < (len(newLines)-prefix) &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}

	oldEnd := len(oldLines) - suffix
	newEnd := len(newLines) - suffix

	// Pull up to 3 lines of surrounding context from the chunk itself (or from fileLines when located).
	ctxBefore := make([]string, 0, 3)
	ctxAfter := make([]string, 0, 3)
	inChunkBeforeStart := max(0, prefix-3)
	ctxBefore = append(ctxBefore, oldLines[inChunkBeforeStart:prefix]...)
	inChunkAfterEnd := min(len(oldLines), oldEnd+3)
	ctxAfter = append(ctxAfter, oldLines[oldEnd:inChunkAfterEnd]...)

	hunkOldStart := inChunkBeforeStart + 1
	hunkNewStart := hunkOldStart
	suffixLabel := ""
	if baseOldLine > 0 {
		// 1-based line of oldLines[inChunkBeforeStart] in original file.
		hunkOldStart = baseOldLine + inChunkBeforeStart
		if len(ctxBefore) < 3 && len(fileLines) > 0 {
			need := 3 - len(ctxBefore)
			availStart := max(1, hunkOldStart-need)
			if availStart < hunkOldStart && availStart-1 < len(fileLines) {
				endIdx := min(hunkOldStart-1, len(fileLines))
				extra := fileLines[availStart-1 : endIdx]
				ctxBefore = append(append([]string(nil), extra...), ctxBefore...)
				hunkOldStart = availStart
			}
		}
		if len(ctxAfter) < 3 && len(fileLines) > 0 {
			need := 3 - len(ctxAfter)
			nextFileLine := baseOldLine + inChunkAfterEnd // 1-based line immediately after oldLines[inChunkAfterEnd-1]
			if nextFileLine >= 1 && nextFileLine-1 < len(fileLines) {
				endIdx := min(len(fileLines), nextFileLine-1+need)
				ctxAfter = append(ctxAfter, fileLines[nextFileLine-1:endIdx]...)
			}
		}
		hunkNewStart = max(1, hunkOldStart+lineDelta)
	} else {
		suffixLabel = " snippet, line unknown"
	}

	oldCount := len(ctxBefore) + (oldEnd - prefix) + len(ctxAfter)
	newCount := len(ctxBefore) + (newEnd - prefix) + len(ctxAfter)

	var b strings.Builder
	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@%s", hunkOldStart, oldCount, hunkNewStart, newCount, suffixLabel)
	for _, line := range ctxBefore {
		b.WriteString("\n ")
		b.WriteString(line)
	}
	for i := prefix; i < oldEnd; i++ {
		b.WriteString("\n-")
		b.WriteString(oldLines[i])
	}
	for i := prefix; i < newEnd; i++ {
		b.WriteString("\n+")
		b.WriteString(newLines[i])
	}
	for _, line := range ctxAfter {
		b.WriteString("\n ")
		b.WriteString(line)
	}
	return b.String(), len(newLines) - len(oldLines)
}

// normalizeAntigravityLocalImagePath decodes file:// URLs and rejects remote schemes
// or oversized paths, matching T3 Code AntigravityProtocol.localImagePath.
func normalizeAntigravityLocalImagePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > agyToolTextLimit {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "file://") {
		parsed, err := url.Parse(trimmed)
		if err != nil {
			return ""
		}
		host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
		if host != "" && host != "localhost" {
			return ""
		}
		p := parsed.Path
		if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		return strings.TrimSpace(p)
	}
	// Reject non-file URI schemes (http:, https:, data:, etc.) while allowing Windows drive letters.
	if idx := strings.IndexByte(trimmed, ':'); idx > 1 {
		scheme := trimmed[:idx]
		validScheme := true
		for i := 0; i < len(scheme); i++ {
			ch := scheme[i]
			if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (i > 0 && ((ch >= '0' && ch <= '9') || ch == '+' || ch == '-' || ch == '.'))) {
				validScheme = false
				break
			}
		}
		if validScheme {
			return ""
		}
	}
	return trimmed
}

// buildAntigravityNewFileDiff extracts CodeContent/Content from write_to_file / write_file
// rawInput so newly created files display an "add" diff preview in full-access mode.
func buildAntigravityNewFileDiff(rawInput json.RawMessage) (string, int, bool, bool) {
	if len(rawInput) == 0 {
		return "", 0, false, false
	}
	var root map[string]any
	if err := json.Unmarshal(rawInput, &root); err != nil || len(root) == 0 {
		return "", 0, false, false
	}
	content, ok := readPascalOrSnakeString(root, "CodeContent", "code_content")
	if !ok {
		content, ok = readPascalOrSnakeString(root, "Content", "content")
	}
	if !ok {
		return "", 0, false, false
	}
	if isCutAntigravityToolText(content) || len(content) > agyEditTextBudget {
		return "", 0, true, true
	}
	diffBody, add, _ := agentsvc.NormalizeFileChangeDiff("add", content, true)
	if len(diffBody) > agyToolTextLimit {
		return "", 0, true, true
	}
	return diffBody, add, false, true
}

// decodeAntigravityTranscriptArgs unwraps tool_calls[].args where Antigravity's
// transcript JSONL stores individual parameter values as JSON-encoded strings
// (for example `"AbsolutePath": "\"/repo/main.go\""`), matching T3 Code AntigravityChildWork.ts.
func decodeAntigravityTranscriptArgs(raw json.RawMessage) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || len(obj) == 0 {
		return nil
	}
	out := make(map[string]string, len(obj))
	for k, v := range obj {
		switch tv := v.(type) {
		case string:
			trimmed := strings.TrimSpace(tv)
			var unwrapped string
			if strings.HasPrefix(trimmed, "\"") && strings.HasSuffix(trimmed, "\"") && json.Unmarshal([]byte(trimmed), &unwrapped) == nil {
				out[k] = unwrapped
			} else {
				out[k] = tv
			}
		case float64:
			out[k] = fmt.Sprintf("%v", tv)
		case bool:
			if tv {
				out[k] = "true"
			} else {
				out[k] = "false"
			}
		}
	}
	return out
}
