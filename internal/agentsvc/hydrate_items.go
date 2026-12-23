//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func isPatchDocPath(path string) bool {
	low := strings.ToLower(strings.TrimSpace(path))
	return strings.HasSuffix(low, ".patch") || strings.HasSuffix(low, ".diff")
}

func isHeaderOnlyUnifiedDiff(lines []string) bool {
	hasPair := false
	for _, line := range lines {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "diff --git ") {
			hasPair = true
			continue
		}
		if strings.HasPrefix(line, "new file mode ") ||
			strings.HasPrefix(line, "deleted file mode ") ||
			strings.HasPrefix(line, "old mode ") ||
			strings.HasPrefix(line, "new mode ") ||
			strings.HasPrefix(line, "index ") {
			continue
		}
		return false
	}
	return hasPair
}

func isUnifiedDiffTextForPath(path, clean, kind string) bool {
	if (kind == "add" || kind == "delete") && isPatchDocPath(path) {
		return false
	}
	lines := strings.Split(clean, "\n")
	hasHunkHeader := false
	for _, line := range lines {
		if strings.HasPrefix(line, "@@ ") {
			hasHunkHeader = true
		}
		if strings.HasPrefix(line, "@@ ") ||
			strings.HasPrefix(line, "diff --git ") ||
			strings.HasPrefix(line, "--- ") ||
			strings.HasPrefix(line, "+++ ") {
			if kind != "add" && kind != "delete" {
				return true
			}
		}
	}
	if !hasHunkHeader && (kind == "add" || kind == "delete") && isHeaderOnlyUnifiedDiff(lines) {
		return true
	}
	if hasHunkHeader && (kind == "add" || kind == "delete") {
		inHunk := false
		for _, line := range lines {
			if strings.HasPrefix(line, "@@ ") {
				inHunk = true
				continue
			}
			if !inHunk || line == "" || line == `\ No newline at end of file` {
				continue
			}
			if kind == "add" && !strings.HasPrefix(line, "+") {
				return false
			}
			if kind == "delete" && !strings.HasPrefix(line, "-") {
				return false
			}
		}
		return true
	}
	if kind != "add" && kind != "delete" {
		return false
	}
	nonEmpty := 0
	for _, line := range lines {
		if line == "" {
			continue
		}
		nonEmpty++
		switch kind {
		case "add":
			if !strings.HasPrefix(line, "+") || strings.HasPrefix(line, "+ ") {
				return false
			}
		case "delete":
			if !strings.HasPrefix(line, "-") || strings.HasPrefix(line, "- ") {
				return false
			}
		}
	}
	return nonEmpty > 0
}

func countDiffLines(diff string) (add, del int) {
	if diff == "" {
		return 0, 0
	}
	for _, line := range strings.Split(diff, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			add++
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			del++
		}
	}
	return add, del
}

func NormalizeFileChangeDiffForPathWithLimit(path, kind, raw string, rawIsPlainContent bool, diffCap int) (normalized string, add, del int, truncated bool) {
	if raw == "" {
		return "", 0, 0, false
	}
	clean := strings.ReplaceAll(raw, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "\n")

	if kind != "add" && kind != "delete" {
		if idx := strings.LastIndex(clean, "\n\nMoved to: "); idx >= 0 && !strings.Contains(clean[idx+2:], "\n") {
			clean = strings.TrimRight(clean[:idx], "\n")
		} else if strings.HasPrefix(clean, "Moved to: ") && !strings.Contains(clean, "\n") {
			clean = ""
		}
		add, del = countDiffLines(clean)
		return truncateUTF8Bytes(clean, diffCap), add, del, diffCap > 0 && len(clean) > diffCap
	}

	if !rawIsPlainContent && isUnifiedDiffTextForPath(path, clean, kind) {
		add, del = countDiffLines(clean)
		hasHunk := strings.HasPrefix(clean, "@@ ") || strings.Contains(clean, "\n@@ ")
		if !hasHunk && (add > 0 || del > 0) {
			body := strings.TrimSuffix(clean, "\n")
			if kind == "add" {
				clean = fmt.Sprintf("@@ -0,0 +1,%d @@\n%s", add, body)
			} else {
				clean = fmt.Sprintf("@@ -1,%d +0,0 @@\n%s", del, body)
			}
		}
		return truncateUTF8Bytes(clean, diffCap), add, del, diffCap > 0 && len(clean) > diffCap
	}

	trimmed := strings.TrimSuffix(clean, "\n")
	lines := strings.Split(trimmed, "\n")
	var b strings.Builder
	if kind == "add" {
		add = len(lines)
		fmt.Fprintf(&b, "@@ -0,0 +1,%d @@", add)
		for _, ln := range lines {
			b.WriteByte('\n')
			b.WriteByte('+')
			b.WriteString(ln)
		}
	} else {
		del = len(lines)
		fmt.Fprintf(&b, "@@ -1,%d +0,0 @@", del)
		for _, ln := range lines {
			b.WriteByte('\n')
			b.WriteByte('-')
			b.WriteString(ln)
		}
	}
	full := b.String()
	return truncateUTF8Bytes(full, diffCap), add, del, diffCap > 0 && len(full) > diffCap
}

func normalizeFileChangeDiffWithLimit(kind, raw string, rawIsPlainContent bool, diffCap int) (normalized string, add, del int, truncated bool) {
	return NormalizeFileChangeDiffForPathWithLimit("", kind, raw, rawIsPlainContent, diffCap)
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimRight(s[:cut], " \t\r\n") + "\n…"
}

// UnwrapShellArgv unwraps a shell command slice (e.g. ["/bin/zsh", "-lc", "..."]).
func UnwrapShellArgv(argv []string) string {
	return unwrapShellArgv(argv)
}

func unwrapShellArgv(argv []string) string {
	args := argv
	if len(args) > 0 && filepath.Base(strings.TrimSpace(args[0])) == "env" {
		args = args[1:]
	}
	if len(args) >= 3 && agentproto.IsRecognizedShell(args[0]) {
		flag := strings.TrimSpace(args[1])
		switch {
		case (flag == "-lc" || flag == "-c" || flag == "-ilc" || flag == "-ic") && len(args) == 3:
			return strings.TrimSpace(args[2])
		case flag == "-l" && len(args) == 4 && strings.TrimSpace(args[2]) == "-c":
			return strings.TrimSpace(args[3])
		}
	}
	return agentproto.UnwrapShellCommand(strings.Join(argv, " "))
}

// IsNoRolloutError reports whether err indicates the Codex rollout file is not yet materialized.
func IsNoRolloutError(err error) bool {
	return isNoRolloutError(err)
}

func isNoRolloutError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no rollout") || strings.Contains(msg, "not materialized yet")
}

func cloneHydrateTurn(t agentproto.HydrateTurn) agentproto.HydrateTurn {
	cloned := t
	cloned.Items = make([]agentproto.TurnItem, len(t.Items))
	for i, it := range t.Items {
		cloned.Items[i] = cloneTurnItem(it)
	}
	return cloned
}

func isPrimaryTurnProseKind(kind string) bool {
	switch kind {
	case "user", "assistant", "commentary", "plan", "compaction", "scheduler_event":
		return true
	default:
		return false
	}
}

func markExpandableItemDetails(items []agentproto.TurnItem) {
	for i := range items {
		it := &items[i]
		if it.HasDetail {
			continue
		}
		switch it.Kind {
		case "thought":
			it.HasDetail = strings.TrimSpace(it.ThoughtSummary) != "" || strings.TrimSpace(it.ThoughtText) != ""
		case "command":
			it.HasDetail = strings.TrimSpace(it.Output) != ""
		case "file_change":
			if len(it.Changes) > 1 {
				it.HasDetail = true
				continue
			}
			for _, ch := range it.Changes {
				if strings.TrimSpace(ch.Diff) != "" {
					it.HasDetail = true
					break
				}
			}
		case "mcp_tool":
			it.HasDetail = strings.TrimSpace(it.Query) != "" || strings.TrimSpace(it.Output) != "" || strings.TrimSpace(it.Text) != "" || len(it.Media) > 0
		case "web_search":
			it.HasDetail = strings.TrimSpace(it.Output) != ""
		case "collab":
			it.HasDetail = strings.TrimSpace(it.Text) != "" || strings.TrimSpace(it.Output) != "" || len(it.Subagents) > 0
		case "hook_prompt", "hook":
			it.HasDetail = strings.TrimSpace(it.Text) != "" || strings.TrimSpace(it.Output) != "" || strings.TrimSpace(it.Query) != ""
		case "plan":
			it.HasDetail = strings.TrimSpace(it.Text) != ""
		}
	}
}

// CompactHistoricalTurnTraces strips heavy collapsed tool outputs, diffs, and
// full thought text from historical turns while marking HasDetail and
// DetailTruncated so expanding any step pulls its full payload on demand.
func CompactHistoricalTurnTraces(turns []agentproto.HydrateTurn) {
	for i := range turns {
		markExpandableItemDetails(turns[i].Items)
		shrinkTurnTraceFields(turns[i].Items, 256, 0, 0, 8)
	}
}

const maxNotificationBodyBytes = 4096

// shrinkTurnTraceFields tightens collapsed tool/thought detail payloads while
// leaving user prompts, assistant answers, commentary, plans, and compaction
// dividers untouched.
func shrinkTurnTraceFields(items []agentproto.TurnItem, traceLimit, outputLimit, diffLimit, maxChanges int) {
	for i := range items {
		it := &items[i]
		for j := range it.Media {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(it.Media[j].URL)), "data:") && len(it.Media[j].URL) > 1024 {
				it.Media[j].URL = ""
				it.DetailTruncated = true
			}
		}
		if isPrimaryTurnProseKind(it.Kind) || it.Status == "running" {
			continue
		}
		// Cards such as a rendered chart are drawn from the tool's short
		// result, so it stays whole.
		if it.Kind == "mcp_tool" && len(it.Text)+len(it.Output) <= inlineResultBytes {
			continue
		}
		if it.Kind == agentproto.TurnItemKindNotification {
			titleLimit := 512
			if traceLimit > 0 {
				titleLimit = max(256, traceLimit)
			}
			if len(it.Text) > titleLimit {
				it.Text = truncateUTF8Bytes(it.Text, titleLimit)
				it.DetailTruncated = true
			}
			if len(it.Output) > maxNotificationBodyBytes {
				it.Output = truncateUTF8Bytes(it.Output, maxNotificationBodyBytes)
				it.DetailTruncated = true
			}
			continue
		}
		if len(it.Text) > traceLimit {
			if traceLimit <= 0 {
				it.Text = ""
			} else {
				it.Text = truncateUTF8Bytes(it.Text, traceLimit)
			}
			it.DetailTruncated = true
		}
		if outputLimit <= 0 {
			if it.ThoughtText != "" {
				it.ThoughtText = ""
				it.DetailTruncated = true
			}
			if len(it.ThoughtSummary) > 160 {
				it.ThoughtSummary = truncateUTF8Bytes(it.ThoughtSummary, 160)
				it.DetailTruncated = true
			}
			if it.Output != "" {
				it.Output = ""
				it.DetailTruncated = true
			}
		} else {
			if len(it.ThoughtText) > traceLimit {
				it.ThoughtText = truncateUTF8Bytes(it.ThoughtText, traceLimit)
				it.DetailTruncated = true
			}
			if len(it.ThoughtSummary) > traceLimit {
				it.ThoughtSummary = truncateUTF8Bytes(it.ThoughtSummary, traceLimit)
				it.DetailTruncated = true
			}
			if len(it.Output) > outputLimit {
				it.Output = truncateHeadTailUTF8Bytes(it.Output, outputLimit)
				it.DetailTruncated = true
			}
		}
		if len(it.Command) > max(256, traceLimit) {
			it.Command = truncateUTF8Bytes(it.Command, max(256, traceLimit))
			it.DetailTruncated = true
		}
		if len(it.Query) > max(256, traceLimit) {
			it.Query = truncateUTF8Bytes(it.Query, max(256, traceLimit))
			it.DetailTruncated = true
		}
		if maxChanges > 0 && len(it.Changes) > maxChanges {
			var extraAdd, extraDel int
			for _, dropped := range it.Changes[maxChanges:] {
				extraAdd += dropped.Additions
				extraDel += dropped.Deletions
			}
			it.Changes = it.Changes[:maxChanges]
			if maxChanges > 0 && (extraAdd > 0 || extraDel > 0) {
				it.Changes[maxChanges-1].Additions += extraAdd
				it.Changes[maxChanges-1].Deletions += extraDel
			}
			it.DetailTruncated = true
		}
		for j := range it.Changes {
			if diffLimit <= 0 {
				if it.Changes[j].Diff != "" {
					it.Changes[j].Diff = ""
					it.DetailTruncated = true
				}
			} else if len(it.Changes[j].Diff) > diffLimit {
				it.Changes[j].Diff = truncateUTF8Bytes(it.Changes[j].Diff, diffLimit)
				it.DetailTruncated = true
			}
		}
	}
}

func joinNonEmpty(parts []string, sep string) string {
	filtered := parts[:0:0]
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			filtered = append(filtered, p)
		}
	}
	return strings.Join(filtered, sep)
}

func durationFromMsPtrs(startMs, endMs *int64) int64 {
	if startMs == nil || endMs == nil || *endMs <= *startMs {
		return 0
	}
	return *endMs - *startMs
}

// DeriveSessionTitle extracts a normalized placeholder title from a user prompt.
func DeriveSessionTitle(prompt string) string {
	return deriveSessionTitle(prompt)
}

// UpstreamSessionTitle converts a title produced outside Kong into
// display-safe text. Providers name threads from the first prompt and import
// foreign conversations by their stored name, and either can carry inline
// session references or citation links. A stored title must never hold wire
// payload, because plain-text surfaces render it without the composer.
func UpstreamSessionTitle(title string) string {
	return strings.TrimSpace(citation.PromptDisplayText(title))
}

func deriveSessionTitle(prompt string) string {
	if ev, ok := agentproto.ParseSystemEventPrompt(prompt); ok {
		return capSessionTitle(citation.PromptDisplayText(ev.Title))
	}
	// A prompt can open with a serialized session reference or citation link;
	// a title must name the referenced session, not show its wire payload.
	firstLine := citation.PromptDisplayText(prompt)
	if idx := strings.IndexAny(firstLine, "\r\n"); idx >= 0 {
		firstLine = firstLine[:idx]
	}
	return capSessionTitle(strings.TrimSpace(firstLine))
}

// capSessionTitle trims a title to the shared rune budget and marks the cut.
// Placeholder titles and generated titles use the same limit.
func capSessionTitle(title string) string {
	if utf8.RuneCountInString(title) <= autoTitleMaxRunes {
		return title
	}
	runes := []rune(title)
	return strings.TrimSpace(string(runes[:autoTitleMaxRunes-1])) + "…"
}
