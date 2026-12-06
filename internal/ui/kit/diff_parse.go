package kit

import (
	"fmt"
	"strconv"
	"strings"

	"kong/internal/agentproto"
)

type DiffRow struct {
	Kind    string // "hunk", "add", "del", "ctx"
	Raw     string
	OldLine int
	NewLine int
}

type PatchPreviewData struct {
	Files                []PatchFilePreview
	Additions, Deletions int
	Raw                  string
}

type PatchFilePreview struct {
	OldPath, NewPath, DisplayPath, Status string
	Additions, Deletions                  int
	Rows                                  []DiffRow
	HasHunks                              bool
}

func SplitLines(raw string) []string {
	trimmed := strings.TrimRight(raw, "\r\n")
	if trimmed == "" {
		return nil
	}
	lines := strings.Split(trimmed, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], "\r")
	}
	return lines
}

func CleanUnifiedDiff(diff string) string {
	lines := strings.Split(strings.TrimRight(diff, "\r\n"), "\n")
	filtered := make([]string, 0, len(lines))
	for _, line := range lines {
		clean := strings.TrimRight(line, "\r")
		if strings.HasPrefix(clean, "diff --git ") ||
			strings.HasPrefix(clean, "index ") ||
			strings.HasPrefix(clean, "--- ") ||
			strings.HasPrefix(clean, "+++ ") {
			continue
		}
		filtered = append(filtered, clean)
	}
	if n := len(filtered); n > 0 && strings.HasPrefix(filtered[n-1], "Moved to: ") {
		if n == 1 {
			filtered = filtered[:0]
		} else if filtered[n-2] == "" {
			filtered = filtered[:n-2]
		}
	}
	return strings.Join(filtered, "\n")
}

func FirstDiffNewLine(diff string) int {
	for _, line := range strings.Split(diff, "\n") {
		if !strings.HasPrefix(line, "@@ ") {
			continue
		}
		plus := strings.Index(line, " +")
		if plus < 0 {
			continue
		}
		rest := line[plus+2:]
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end > 0 {
			if n, err := strconv.Atoi(rest[:end]); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

func parseHunkHeader(line string) (oldStart, newStart int, ok bool) {
	if !strings.HasPrefix(line, "@@ ") {
		return 0, 0, false
	}
	parseStart := func(prefix string) int {
		idx := strings.Index(line, prefix)
		if idx < 0 {
			return 0
		}
		rest := line[idx+len(prefix):]
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end == 0 {
			return 0
		}
		n, _ := ParsePositiveInt(rest[:end])
		return n
	}
	return parseStart("-"), parseStart("+"), true
}

func ParseUnifiedDiffRows(cleanedDiff string) ([]DiffRow, bool) {
	rawLines := SplitLines(cleanedDiff)
	if len(rawLines) == 0 {
		return nil, false
	}
	rows := make([]DiffRow, 0, len(rawLines))
	hasHunk := false
	oldLn, newLn := 0, 0
	for _, raw := range rawLines {
		if oStart, nStart, ok := parseHunkHeader(raw); ok {
			hasHunk = true
			if oStart > 0 {
				oldLn = oStart
			}
			if nStart > 0 {
				newLn = nStart
			}
			rows = append(rows, DiffRow{Kind: "hunk", Raw: raw})
			continue
		}
		switch {
		case strings.HasPrefix(raw, "+"):
			rows = append(rows, DiffRow{Kind: "add", Raw: raw, NewLine: newLn})
			if newLn > 0 {
				newLn++
			}
		case strings.HasPrefix(raw, "-"):
			rows = append(rows, DiffRow{Kind: "del", Raw: raw, OldLine: oldLn})
			if oldLn > 0 {
				oldLn++
			}
		default:
			rows = append(rows, DiffRow{Kind: "ctx", Raw: raw, OldLine: oldLn, NewLine: newLn})
			if oldLn > 0 {
				oldLn++
			}
			if newLn > 0 {
				newLn++
			}
		}
	}
	return rows, hasHunk
}

func isUIPatchDocPath(path string) bool {
	low := strings.ToLower(strings.TrimSpace(path))
	return strings.HasSuffix(low, ".patch") || strings.HasSuffix(low, ".diff")
}

func isUIUnifiedDiffTextForPath(path, raw, kind string) bool {
	if (kind == "add" || kind == "delete") && isUIPatchDocPath(path) {
		return false
	}
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	if norm == "" {
		return false
	}
	lines := strings.Split(norm, "\n")
	hasHunkHeader := strings.HasPrefix(lines[0], "@@ ")
	if hasHunkHeader || strings.HasPrefix(lines[0], "diff --git ") ||
		(len(lines) >= 2 && strings.HasPrefix(lines[0], "--- ") && strings.HasPrefix(lines[1], "+++ ")) {
		if kind != "add" && kind != "delete" {
			return true
		}
		if hasHunkHeader || strings.Contains(norm, "\n@@ ") {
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
		for _, line := range lines {
			if line == "" ||
				strings.HasPrefix(line, "--- ") ||
				strings.HasPrefix(line, "+++ ") ||
				strings.HasPrefix(line, "diff --git ") ||
				strings.HasPrefix(line, "new file mode ") ||
				strings.HasPrefix(line, "deleted file mode ") ||
				strings.HasPrefix(line, "old mode ") ||
				strings.HasPrefix(line, "new mode ") ||
				strings.HasPrefix(line, "index ") {
				continue
			}
			return false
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

func ParseFileChangeDiffRows(ch agentproto.FileChangeMeta) (rows []DiffRow, hasHunks bool, adds, dels int) {
	kind := strings.TrimSpace(ch.Kind)
	if (kind == "add" || kind == "delete") && ch.Diff != "" && !isUIUnifiedDiffTextForPath(ch.Path, ch.Diff, kind) {
		norm := strings.ReplaceAll(ch.Diff, "\r\n", "\n")
		norm = strings.ReplaceAll(norm, "\r", "\n")
		norm = strings.TrimSuffix(norm, "\n")
		lines := strings.Split(norm, "\n")
		rows = make([]DiffRow, 0, len(lines)+1)
		if kind == "add" {
			rows = append(rows, DiffRow{
				Kind: "hunk",
				Raw:  fmt.Sprintf("@@ -0,0 +1,%d @@", len(lines)),
			})
			for idx, line := range lines {
				rows = append(rows, DiffRow{
					Kind:    "add",
					Raw:     "+" + line,
					NewLine: idx + 1,
				})
			}
			return rows, true, len(lines), 0
		}
		rows = append(rows, DiffRow{
			Kind: "hunk",
			Raw:  fmt.Sprintf("@@ -1,%d +0,0 @@", len(lines)),
		})
		for idx, line := range lines {
			rows = append(rows, DiffRow{
				Kind:    "del",
				Raw:     "-" + line,
				OldLine: idx + 1,
			})
		}
		return rows, true, 0, len(lines)
	}

	cleaned := CleanUnifiedDiff(ch.Diff)
	rows, hasHunks = ParseUnifiedDiffRows(cleaned)
	for _, r := range rows {
		switch r.Kind {
		case "add":
			adds++
		case "del":
			dels++
		}
	}
	if !hasHunks && len(rows) > 0 {
		if kind == "add" && adds == len(rows) {
			withHunk := make([]DiffRow, 0, len(rows)+1)
			withHunk = append(withHunk, DiffRow{
				Kind: "hunk",
				Raw:  fmt.Sprintf("@@ -0,0 +1,%d @@", len(rows)),
			})
			for idx, r := range rows {
				r.NewLine = idx + 1
				withHunk = append(withHunk, r)
			}
			return withHunk, true, adds, dels
		}
		if kind == "delete" && dels == len(rows) {
			withHunk := make([]DiffRow, 0, len(rows)+1)
			withHunk = append(withHunk, DiffRow{
				Kind: "hunk",
				Raw:  fmt.Sprintf("@@ -1,%d +0,0 @@", len(rows)),
			})
			for idx, r := range rows {
				r.OldLine = idx + 1
				withHunk = append(withHunk, r)
			}
			return withHunk, true, adds, dels
		}
	}
	return rows, hasHunks, adds, dels
}

func EffectiveFileChangeCounts(ch agentproto.FileChangeMeta) (adds, dels int) {
	if ch.Additions > 0 || ch.Deletions > 0 {
		return ch.Additions, ch.Deletions
	}
	if ch.Diff == "" {
		return 0, 0
	}
	_, _, adds, dels = ParseFileChangeDiffRows(ch)
	return adds, dels
}

func patchPreviewUnquotePath(s string) string {
	if decoded, err := strconv.Unquote(s); err == nil {
		return decoded
	}
	return s
}

func patchPreviewPath(s string) string {
	s = patchPreviewUnquotePath(strings.SplitN(s, "\t", 2)[0])
	if s == "/dev/null" {
		return ""
	}
	if strings.HasPrefix(s, "a/") || strings.HasPrefix(s, "b/") {
		s = s[2:]
	}
	return s
}

func splitPatchDiffGitPair(pair string) (oldPath, newPath string, ok bool) {
	if strings.HasPrefix(pair, `"`) {
		endOld := -1
		escaped := false
		for i := 1; i < len(pair); i++ {
			if escaped {
				escaped = false
				continue
			}
			if pair[i] == '\\' {
				escaped = true
				continue
			}
			if pair[i] == '"' {
				endOld = i + 1
				break
			}
		}
		if endOld > 0 && endOld < len(pair) && pair[endOld] == ' ' {
			return patchPreviewPath(pair[:endOld]), patchPreviewPath(pair[endOld+1:]), true
		}
	}
	sep := strings.LastIndex(pair, ` "b/`)
	if sep < 0 {
		sep = strings.LastIndex(pair, " b/")
	}
	if sep < 0 {
		return "", "", false
	}
	return patchPreviewPath(pair[:sep]), patchPreviewPath(pair[sep+1:]), true
}

func ParsePatchPreview(text string) *PatchPreviewData {
	data := &PatchPreviewData{Raw: text}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var file *PatchFilePreview
	var body []string
	inHunk, sawOld := false, false
	flush := func() {
		if file == nil {
			return
		}
		file.Rows, file.HasHunks = ParseUnifiedDiffRows(strings.Join(body, "\n"))
		for _, row := range file.Rows {
			if row.Kind == "add" {
				file.Additions++
			}
			if row.Kind == "del" {
				file.Deletions++
			}
		}
		file.DisplayPath = file.NewPath
		if file.DisplayPath == "" {
			file.DisplayPath = file.OldPath
		}
		data.Additions += file.Additions
		data.Deletions += file.Deletions
		data.Files = append(data.Files, *file)
	}
	start := func() {
		flush()
		file = &PatchFilePreview{Status: "modify"}
		body = nil
		inHunk = false
		sawOld = false
	}
	for i, line := range lines {
	if strings.HasPrefix(line, "diff --git ") {
			start()
			pair := strings.TrimPrefix(line, "diff --git ")
			if left, right, ok := splitPatchDiffGitPair(pair); ok {
				file.OldPath = left
				file.NewPath = right
			}
			continue
		}
		if strings.HasPrefix(line, "--- ") && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "+++ ") && (!inHunk || patchPreviewHunkComplete(body)) {
			if file == nil || sawOld {
				start()
			}
			file.OldPath = patchPreviewPath(line[4:])
			sawOld = true
			inHunk = false
			continue
		}
		if file == nil {
			continue
		}
		if !inHunk {
			switch {
			case strings.HasPrefix(line, "+++ "):
				file.NewPath = patchPreviewPath(line[4:])
				if file.OldPath == "" {
					file.Status = "add"
				} else if file.NewPath == "" {
					file.Status = "delete"
				}
			case strings.HasPrefix(line, "new file mode "):
				file.Status = "add"
				file.OldPath = ""
			case strings.HasPrefix(line, "deleted file mode "):
				file.Status = "delete"
				file.NewPath = ""
			case strings.HasPrefix(line, "rename from "):
				file.OldPath = patchPreviewUnquotePath(line[12:])
				file.Status = "rename"
			case strings.HasPrefix(line, "rename to "):
				file.NewPath = patchPreviewUnquotePath(line[10:])
				file.Status = "rename"
			case strings.HasPrefix(line, "Binary files ") || line == "GIT binary patch":
				file.Status = "binary"
				body = append(body, line)
			}
		}
		if strings.HasPrefix(line, "@@ ") {
			inHunk = true
		}
		if inHunk && (strings.HasPrefix(line, "@@ ") || strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-") || strings.HasPrefix(line, " ")) {
			body = append(body, line)
		}
	}
	flush()
	return data
}

func patchPreviewHunkComplete(lines []string) bool {
	old, next := 0, 0
	for _, line := range lines {
		if strings.HasPrefix(line, "@@ ") {
			fields := strings.Fields(line)
			if len(fields) < 3 {
				return false
			}
			count := func(s string) int {
				parts := strings.Split(s[1:], ",")
				if len(parts) == 1 {
					return 1
				}
				n, _ := strconv.Atoi(parts[1])
				return n
			}
			old, next = count(fields[1]), count(fields[2])
		} else if strings.HasPrefix(line, "-") {
			old--
		} else if strings.HasPrefix(line, "+") {
			next--
		} else if strings.HasPrefix(line, " ") {
			old--
			next--
		}
	}
	return old <= 0 && next <= 0
}

func PatchHunkLabel(raw string) string {
	if strings.HasPrefix(raw, "@@") {
		rest := raw[2:]
		if idx := strings.Index(rest, "@@"); idx >= 0 {
			return "@@" + rest[:idx+2]
		}
	}
	return raw
}

// FormatGitStatCount formats non-negative line counts with thousands separators.
func FormatGitStatCount(n int) string {
	if n < 0 {
		n = -n
	}
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		if len(s) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// DiffRowLineAndSide resolves the primary line number and diff side ("old", "new", "context") for a DiffRow.
func DiffRowLineAndSide(row DiffRow) (line int, side string) {
	switch row.Kind {
	case "del":
		if row.OldLine > 0 {
			return row.OldLine, "old"
		}
	case "add":
		if row.NewLine > 0 {
			return row.NewLine, "new"
		}
	default:
		if row.NewLine > 0 {
			return row.NewLine, "context"
		}
		if row.OldLine > 0 {
			return row.OldLine, "old"
		}
	}
	if row.NewLine > 0 {
		return row.NewLine, "new"
	}
	return row.OldLine, "old"
}
