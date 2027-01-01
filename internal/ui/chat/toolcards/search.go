package toolcards

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func splitShellCommandStages(cmd string) []string {
	var stages []string
	var cur strings.Builder
	var inSingle, inDouble, escaped bool
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			stages = append(stages, s)
		}
		cur.Reset()
	}
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if !inSingle && ch == '\\' {
			cur.WriteByte(ch)
			escaped = true
			continue
		}
		if !inDouble && ch == '\'' {
			inSingle = !inSingle
			cur.WriteByte(ch)
			continue
		}
		if !inSingle && ch == '"' {
			inDouble = !inDouble
			cur.WriteByte(ch)
			continue
		}
		if !inSingle && !inDouble {
			if ch == ';' || ch == '\n' {
				flush()
				continue
			}
			if (ch == '&' || ch == '|') && i+1 < len(cmd) && cmd[i+1] == ch {
				flush()
				i++
				continue
			}
		}
		cur.WriteByte(ch)
	}
	flush()
	return stages
}

func splitShellWordsFirstPipe(stage string) []string {
	var words []string
	var cur strings.Builder
	hasWord := false
	var inSingle, inDouble, escaped bool
	flushWord := func() {
		if hasWord || cur.Len() > 0 {
			words = append(words, cur.String())
		}
		cur.Reset()
		hasWord = false
	}
	for i := 0; i < len(stage); i++ {
		ch := stage[i]
		if escaped {
			cur.WriteByte(ch)
			hasWord = true
			escaped = false
			continue
		}
		if !inSingle && ch == '\\' {
			escaped = true
			continue
		}
		if !inDouble && ch == '\'' {
			inSingle = !inSingle
			hasWord = true
			continue
		}
		if !inSingle && ch == '"' {
			inDouble = !inDouble
			hasWord = true
			continue
		}
		if !inSingle && !inDouble {
			if ch == '|' {
				flushWord()
				return words
			}
			if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
				flushWord()
				continue
			}
		}
		cur.WriteByte(ch)
		hasWord = true
	}
	flushWord()
	return words
}

func extractSearchFileFromStage(stage string) string {
	words := splitShellWordsFirstPipe(stage)
	i := 0
	for i < len(words) {
		w := strings.TrimLeft(words[i], "(")
		if w == "" || w == "env" || w == "command" || (strings.Contains(w, "=") && !strings.HasPrefix(w, "-")) {
			i++
			continue
		}
		words[i] = w
		break
	}
	if i >= len(words) {
		return ""
	}
	bin := strings.TrimSuffix(strings.ToLower(kit.RemotePathBase(words[i])), ".exe")
	if bin == "git" && i+1 < len(words) && words[i+1] == "grep" {
		bin = "grep"
		i += 2
	} else if bin == "rg" || bin == "grep" || bin == "egrep" || bin == "fgrep" || bin == "ag" {
		i++
	} else {
		return ""
	}

	sawExplicitPattern := false
	endOfFlags := false
	var pos []string
	for ; i < len(words); i++ {
		w := strings.TrimRight(words[i], ")")
		if !endOfFlags && w == "--" {
			endOfFlags = true
			continue
		}
		if !endOfFlags && strings.HasPrefix(w, "--") {
			if strings.HasPrefix(w, "--regexp=") || strings.HasPrefix(w, "--file=") {
				sawExplicitPattern = true
				continue
			}
			if w == "--regexp" || w == "--file" {
				sawExplicitPattern = true
				i++
				continue
			}
			switch w {
			case "--glob", "--iglob", "--type", "--type-not", "--max-count", "--after-context",
				"--before-context", "--context", "--color", "--encoding", "--threads",
				"--replace", "--sort", "--sortr", "--max-depth", "--path-separator":
				i++
			}
			continue
		}
		if !endOfFlags && strings.HasPrefix(w, "-") && len(w) > 1 {
			last := w[len(w)-1]
			if strings.ContainsAny(w[1:], "ef") {
				sawExplicitPattern = true
			}
			switch last {
			case 'e', 'f', 'g', 't', 'T', 'm', 'A', 'B', 'C', 'j', 'M':
				i++
			case 'E':
				if bin == "rg" {
					i++
				}
			}
			continue
		}
		if w != "" {
			pos = append(pos, w)
		}
	}

	paths := pos
	if !sawExplicitPattern {
		if len(pos) < 2 {
			return ""
		}
		paths = pos[1:]
	}
	if len(paths) != 1 {
		return ""
	}
	cand := paths[0]
	if kit.RemotePathExt(cand) == "" || strings.ContainsAny(cand, "*?[]") {
		return ""
	}
	return cand
}

func extractSearchDefaultFiles(cmd string, actions []agentproto.CommandActionMeta) []string {
	var cmdFiles []string
	for _, st := range splitShellCommandStages(cmd) {
		if f := extractSearchFileFromStage(st); f != "" {
			cmdFiles = append(cmdFiles, f)
		}
	}
	if len(cmdFiles) > 0 {
		return cmdFiles
	}
	var actFiles []string
	for _, act := range actions {
		if act.Kind == "search" {
			if p := strings.TrimSpace(act.Path); p != "" && kit.RemotePathExt(p) != "" {
				actFiles = append(actFiles, p)
			}
		}
	}
	return actFiles
}

type searchLine struct {
	file            string
	line            int
	code            string
	raw             string
	isMatch         bool
	isSeparator     bool
	hasExplicitFile bool
}

func parseSearchOutputLine(raw, defaultFile string) searchLine {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "..." || trimmed == "--" {
		return searchLine{raw: raw, isSeparator: true}
	}
	if trimmed == "" {
		return searchLine{raw: raw}
	}
	file, number, code, ok := agentproto.SearchHit(raw)
	if !ok {
		return searchLine{raw: raw}
	}
	return searchLine{
		file:            kit.FirstNonEmptyString(file, defaultFile),
		line:            number,
		code:            code,
		raw:             raw,
		isMatch:         true,
		hasExplicitFile: file != "",
	}
}

func parseSearchOutputLines(rawLines, defaultFiles []string) []searchLine {
	parsed := make([]searchLine, len(rawLines))
	fileIdx := 0
	inUnprefixedRun := false
	sawAnyUnprefixed := false
	prevUnprefixedLine := 0
	for i, l := range rawLines {
		pl := parseSearchOutputLine(l, "")
		if pl.isMatch {
			if pl.hasExplicitFile {
				inUnprefixedRun = false
			} else {
				if sawAnyUnprefixed && (!inUnprefixedRun || pl.line <= prevUnprefixedLine) {
					if fileIdx+1 < len(defaultFiles) {
						fileIdx++
					}
				}
				if len(defaultFiles) > 0 {
					pl.file = defaultFiles[fileIdx]
				}
				inUnprefixedRun = true
				sawAnyUnprefixed = true
				prevUnprefixedLine = pl.line
			}
		} else if !pl.isSeparator {
			inUnprefixedRun = false
		}
		parsed[i] = pl
	}
	return parsed
}

type indexedSearchRow struct {
	idx int
	row searchLine
}

type searchSection struct {
	file      string
	navIdx    int
	matches   int
	firstLine int
	rows      []indexedSearchRow
}

func buildSearchRenderSections(parsed []searchLine, w LineWindow) ([]searchSection, int) {
	items := make([]indexedSearchRow, 0, w.HeadEnd+max(0, len(parsed)-w.TailStart)+1)
	for i := 0; i < w.HeadEnd && i < len(parsed); i++ {
		items = append(items, indexedSearchRow{idx: i, row: parsed[i]})
	}
	if w.TailStart > w.HeadEnd || w.HiddenCount > 0 {
		items = append(items, indexedSearchRow{idx: -1, row: searchLine{isSeparator: true}})
	}
	if w.TailStart > w.HeadEnd {
		for i := w.TailStart; i < len(parsed); i++ {
			items = append(items, indexedSearchRow{idx: i, row: parsed[i]})
		}
	}

	var sections []searchSection
	curNamed := -1
	namedCount := 0

	appendPlain := func(it indexedSearchRow) {
		curNamed = -1
		if len(sections) > 0 && sections[len(sections)-1].file == "" {
			sections[len(sections)-1].rows = append(sections[len(sections)-1].rows, it)
			return
		}
		sections = append(sections, searchSection{
			navIdx: -1,
			rows:   []indexedSearchRow{it},
		})
	}

	for _, it := range items {
		r := it.row
		if it.idx < 0 {
			appendPlain(it)
			continue
		}
		if r.isSeparator {
			if curNamed >= 0 {
				sections[curNamed].rows = append(sections[curNamed].rows, it)
			} else {
				appendPlain(it)
			}
			continue
		}
		if r.isMatch && r.file != "" {
			if curNamed >= 0 && sections[curNamed].file == r.file {
				s := &sections[curNamed]
				s.rows = append(s.rows, it)
				s.matches++
				if s.firstLine == 0 && r.line > 0 {
					s.firstLine = r.line
				}
			} else {
				sections = append(sections, searchSection{
					file:      r.file,
					navIdx:    namedCount,
					matches:   1,
					firstLine: r.line,
					rows:      []indexedSearchRow{it},
				})
				curNamed = len(sections) - 1
				namedCount++
			}
			continue
		}
		appendPlain(it)
	}
	return sections, namedCount
}
