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
