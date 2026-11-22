package workbench

import "strings"

// NormalizeMarkdownFileDestinations normalizes Markdown image and link syntax
// for local/file paths so CommonMark parsers (such as mygo/ui/markdown) render
// them reliably even when paths contain spaces or standalone images immediately
// follow text lines without a blank separator line.
func NormalizeMarkdownFileDestinations(src string) string {
	if !strings.Contains(src, "](") {
		return src
	}

	var b strings.Builder
	b.Grow(len(src) + 32)
	changed := false

	var fenceChar byte
	fenceLen := 0
	inCodeTicks := 0
	openBrackets := 0
	prevQuotePrefix := ""
	prevBlank := true
	prevStandaloneImage := false

	i := 0
	for i < len(src) {
		lineStart := i
		nlIdx := strings.IndexByte(src[i:], '\n')
		var lineEnd int
		nl := ""
		if nlIdx >= 0 {
			lineEnd = i + nlIdx
			nl = "\n"
			if lineEnd > lineStart && src[lineEnd-1] == '\r' {
				lineEnd--
				nl = "\r\n"
			}
			i = i + nlIdx + 1
		} else {
			lineEnd = len(src)
			i = len(src)
		}

		line := src[lineStart:lineEnd]

		if fenceLen > 0 {
			b.WriteString(line)
			b.WriteString(nl)
			if isClosingMarkdownFence(line, fenceChar, fenceLen) {
				fenceLen = 0
				fenceChar = 0
			}
			prevQuotePrefix = ""
			prevBlank = false
			prevStandaloneImage = false
			continue
		}

		if fc, fl := parseOpeningMarkdownFence(line); fl > 0 {
			if prevStandaloneImage && prevQuotePrefix == "" {
				b.WriteString("\n")
				changed = true
			}
			fenceChar, fenceLen = fc, fl
			inCodeTicks = 0
			openBrackets = 0
			b.WriteString(line)
			b.WriteString(nl)
			prevQuotePrefix = ""
			prevBlank = false
			prevStandaloneImage = false
			continue
		}

		if strings.TrimSpace(line) == "" {
			inCodeTicks = 0
			openBrackets = 0
			b.WriteString(line)
			b.WriteString(nl)
			prevQuotePrefix = ""
			prevBlank = true
			prevStandaloneImage = false
			continue
		}

		rewritten, lineChanged := rewriteMarkdownFileLinksInLine(line, &inCodeTicks, &openBrackets)
		if lineChanged {
			changed = true
		}

		quotePrefix, body := splitMarkdownQuotePrefix(rewritten)
		standaloneImage := inCodeTicks == 0 && isStandaloneMarkdownImageBody(body)

		if standaloneImage {
			if !prevBlank && !prevStandaloneImage && prevQuotePrefix == quotePrefix {
				b.WriteString(strings.TrimRight(quotePrefix, " "))
				b.WriteString("\n")
				changed = true
			}
		} else if prevStandaloneImage && prevQuotePrefix == quotePrefix && strings.TrimSpace(body) != "" {
			b.WriteString(strings.TrimRight(quotePrefix, " "))
			b.WriteString("\n")
			changed = true
		}

		b.WriteString(rewritten)
		b.WriteString(nl)

		prevQuotePrefix = quotePrefix
		prevBlank = strings.TrimSpace(body) == ""
		prevStandaloneImage = standaloneImage
	}

	if !changed {
		return src
	}
	return b.String()
}

func parseOpeningMarkdownFence(line string) (byte, int) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return 0, 0
	}
	ch := line[i]
	count := 0
	for i < len(line) && line[i] == ch {
		count++
		i++
	}
	if count < 3 {
		return 0, 0
	}
	if ch == '`' && strings.IndexByte(line[i:], '`') >= 0 {
		return 0, 0
	}
	return ch, count
}

func isClosingMarkdownFence(line string, fenceChar byte, fenceLen int) bool {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	count := 0
	for i < len(line) && line[i] == fenceChar {
		count++
		i++
	}
	if count < fenceLen {
		return false
	}
	return strings.Trim(line[i:], " \t") == ""
}

func splitMarkdownQuotePrefix(line string) (prefix, body string) {
	pos := 0
	for {
		j := pos
		for j < len(line) && j-pos < 3 && line[j] == ' ' {
			j++
		}
		if j < len(line) && line[j] == '>' {
			j++
			if j < len(line) && line[j] == ' ' {
				j++
			}
			pos = j
			continue
		}
		break
	}
	return line[:pos], line[pos:]
}

func rewriteMarkdownFileLinksInLine(line string, inCodeTicks, openBrackets *int) (string, bool) {
	var b strings.Builder
	lastCopied := 0
	changed := false

	for i := 0; i < len(line); {
		ch := line[i]
		if *inCodeTicks > 0 {
			if ch == '`' {
				run := countRun(line, i, '`')
				if run == *inCodeTicks {
					*inCodeTicks = 0
				}
				i += run
				continue
			}
			i++
			continue
		}

		if ch == '\\' && i+1 < len(line) {
			i += 2
			continue
		}
		if ch == '`' {
			run := countRun(line, i, '`')
			*inCodeTicks = run
			i += run
			continue
		}
		if ch == '[' {
			*openBrackets++
			i++
			continue
		}
		if ch == ']' {
			hasOpen := *openBrackets > 0
			if hasOpen {
				*openBrackets--
			}
			if hasOpen && i+1 < len(line) && line[i+1] == '(' {
				open := i + 2
				closeIdx := findMatchingParen(line, open)
				if closeIdx >= 0 {
					destPart, titlePart, ok := splitUnbracketedMarkdownFileDest(line[open:closeIdx])
					if ok {
						if !changed {
							b.Grow(len(line) + 8)
							changed = true
						}
						b.WriteString(line[lastCopied:open])
						b.WriteByte('<')
						b.WriteString(destPart)
						b.WriteByte('>')
						b.WriteString(titlePart)
						lastCopied = closeIdx
						i = closeIdx + 1
						continue
					}
				}
			}
			i++
			continue
		}
		i++
	}

	if !changed {
		return line, false
	}
	b.WriteString(line[lastCopied:])
	return b.String(), true
}

func countRun(s string, start int, ch byte) int {
	n := 0
	for start+n < len(s) && s[start+n] == ch {
		n++
	}
	return n
}

func findMatchingParen(s string, start int) int {
	parens := 0
	for j := start; j < len(s); {
		switch s[j] {
		case '\\':
			if j+1 < len(s) {
				j += 2
				continue
			}
		case '(':
			parens++
		case ')':
			if parens == 0 {
				return j
			}
			parens--
		}
		j++
	}
	return -1
}

func splitUnbracketedMarkdownFileDest(inner string) (destPart, titlePart string, ok bool) {
	rest := strings.TrimLeft(inner, " \t")
	if rest == "" || strings.HasPrefix(rest, "<") {
		return "", "", false
	}
	trimmed := strings.TrimRight(rest, " \t")
	if trimmed == "" {
		return "", "", false
	}

	dest := trimmed
	title := ""
	if last := trimmed[len(trimmed)-1]; last == '"' || last == '\'' {
		if qStart := findTrailingLinkTitleStart(trimmed, last); qStart > 0 {
			dest = strings.TrimRight(trimmed[:qStart], " \t")
			title = " " + trimmed[qStart:]
		}
	}

	if dest == "" || !strings.ContainsAny(dest, " \t") || strings.ContainsAny(dest, "<>\r\n") {
		return "", "", false
	}
	if !isMarkdownFilePathDestination(dest) {
		return "", "", false
	}
	return dest, title, true
}

func findTrailingLinkTitleStart(s string, quote byte) int {
	if len(s) < 3 || s[len(s)-1] != quote {
		return -1
	}
	// Find the matching opening quote preceded by whitespace.
	for i := len(s) - 2; i >= 1; i-- {
		if s[i] == quote && (s[i-1] == ' ' || s[i-1] == '\t') {
			// Verify no unescaped matching quote inside s[i+1:len(s)-1].
			valid := true
			for k := i + 1; k < len(s)-1; k++ {
				if s[k] == '\\' {
					k++
					continue
				}
				if s[k] == quote {
					valid = false
					break
				}
			}
			if valid {
				return i
			}
		}
	}
	return -1
}

func isMarkdownFilePathDestination(dest string) bool {
	if strings.HasPrefix(dest, "/") ||
		strings.HasPrefix(dest, "~/") ||
		strings.HasPrefix(dest, "./") ||
		strings.HasPrefix(dest, "../") {
		return true
	}
	if len(dest) >= 5 && strings.EqualFold(dest[:5], "file:") {
		return true
	}
	return false
}

// isStandaloneMarkdownImageBody reports whether body (after stripping blockquote
// prefixes) has <4 leading spaces and consists solely of one or more Markdown
// image tags `![alt](dest)` separated by horizontal whitespace.
func isStandaloneMarkdownImageBody(body string) bool {
	spaces := 0
	for spaces < len(body) && body[spaces] == ' ' {
		spaces++
	}
	if spaces >= 4 || (spaces < len(body) && body[spaces] == '\t') {
		return false
	}
	s := strings.TrimSpace(body)
	if !strings.HasPrefix(s, "![") {
		return false
	}
	count := 0
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		if i+1 >= len(s) || s[i] != '!' || s[i+1] != '[' {
			return false
		}
		// Scan alt text `[...]`.
		j := i + 2
		altDepth := 1
		for j < len(s) && altDepth > 0 {
			switch s[j] {
			case '\\':
				if j+1 < len(s) {
					j += 2
					continue
				}
			case '`':
				run := countRun(s, j, '`')
				endTick := findClosingBacktickRun(s, j+run, run)
				if endTick >= 0 {
					j = endTick + run
					continue
				}
			case '[':
				altDepth++
			case ']':
				altDepth--
			}
			j++
		}
		if altDepth != 0 || j >= len(s) || s[j] != '(' {
			return false
		}
		// Scan destination `(...)`.
		j++
		if j < len(s) && s[j] == '<' {
			// `<...>` destination may contain unbalanced parentheses.
			k := j + 1
			for k < len(s) && s[k] != '>' {
				if s[k] == '\\' && k+1 < len(s) {
					k += 2
					continue
				}
				k++
			}
			if k >= len(s) {
				return false
			}
			j = k + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
				j++
			}
			if j < len(s) && (s[j] == '"' || s[j] == '\'') {
				q := s[j]
				j++
				for j < len(s) && s[j] != q {
					if s[j] == '\\' && j+1 < len(s) {
						j += 2
						continue
					}
					j++
				}
				if j >= len(s) {
					return false
				}
				j++
				for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
					j++
				}
			}
			if j >= len(s) || s[j] != ')' {
				return false
			}
			j++
		} else {
			closeIdx := findMatchingParen(s, j)
			if closeIdx < 0 {
				return false
			}
			destPart := strings.TrimSpace(s[j:closeIdx])
			if destPart == "" {
				return false
			}
			j = closeIdx + 1
		}
		count++
		i = j
	}
	return count > 0
}

func findClosingBacktickRun(s string, start, run int) int {
	for i := start; i < len(s); {
		if s[i] == '`' {
			r := countRun(s, i, '`')
			if r == run {
				return i
			}
			i += r
			continue
		}
		i++
	}
	return -1
}
