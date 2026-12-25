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
	_, line = splitMarkdownQuotePrefix(line)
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
	_, line = splitMarkdownQuotePrefix(line)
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
					destPart, titlePart, angleBracket, ok := rewriteUnbracketedMarkdownFileDest(line[open:closeIdx])
					if ok {
						if !changed {
							b.Grow(len(line) + 8)
							changed = true
						}
						b.WriteString(line[lastCopied:open])
						if angleBracket {
							b.WriteByte('<')
						}
						b.WriteString(destPart)
						if angleBracket {
							b.WriteByte('>')
						}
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

func rewriteUnbracketedMarkdownFileDest(inner string) (destPart, titlePart string, angleBracket, ok bool) {
	rest := strings.TrimLeft(inner, " \t")
	if rest == "" || strings.HasPrefix(rest, "<") {
		return "", "", false, false
	}
	trimmed := strings.TrimRight(rest, " \t")
	if trimmed == "" {
		return "", "", false, false
	}

	dest := trimmed
	title := ""
	if last := trimmed[len(trimmed)-1]; last == '"' || last == '\'' {
		if qStart := findTrailingLinkTitleStart(trimmed, last); qStart > 0 {
			dest = strings.TrimRight(trimmed[:qStart], " \t")
			title = " " + trimmed[qStart:]
		}
	}

	// Codex at times writes a file as sandbox:/path, which no app opens.
	const sandbox = "sandbox:"
	bare := len(dest) > len(sandbox) && strings.EqualFold(dest[:len(sandbox)], sandbox)
	if bare {
		dest = dest[len(sandbox):]
	}
	if dest == "" || strings.ContainsAny(dest, "<>\r\n") || !isMarkdownFilePathDestination(dest) {
		return "", "", false, false
	}
	hasSpace := strings.ContainsAny(dest, " \t")
	slashableWin := isWindowsSlashablePath(dest)
	needsPunctProtect := strings.ContainsRune(dest, '\\') && (slashableWin || strings.HasPrefix(dest, `\\`)) && hasEscapedMarkdownPunct(dest)
	if !hasSpace && !needsPunctProtect && !bare {
		return "", "", false, false
	}
	out := dest
	if slashableWin {
		out = strings.ReplaceAll(out, `\`, "/")
	} else if strings.HasPrefix(out, `\\`) {
		out = escapeMarkdownBackslashes(out)
	}
	return out, title, hasSpace, true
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

func isWindowsDriveDest(dest string) bool {
	if len(dest) < 3 {
		return false
	}
	c := dest[0]
	return ((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) && dest[1] == ':' && (dest[2] == '\\' || dest[2] == '/')
}

func isWindowsSlashablePath(dest string) bool {
	return isWindowsDriveDest(dest) ||
		strings.HasPrefix(dest, `~\`) ||
		strings.HasPrefix(dest, `.\`) ||
		strings.HasPrefix(dest, `..\`)
}

func isCommonMarkEscapable(b byte) bool {
	return (b >= '!' && b <= '/') || (b >= ':' && b <= '@') || (b >= '[' && b <= '`') || (b >= '{' && b <= '~')
}

func hasEscapedMarkdownPunct(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '\\' && isCommonMarkEscapable(s[i+1]) {
			return true
		}
	}
	return false
}

func escapeMarkdownBackslashes(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && isCommonMarkEscapable(s[i+1]) {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isMarkdownFilePathDestination(dest string) bool {
	if strings.HasPrefix(dest, "/") ||
		strings.HasPrefix(dest, "~/") ||
		strings.HasPrefix(dest, "./") ||
		strings.HasPrefix(dest, "../") ||
		isWindowsSlashablePath(dest) ||
		strings.HasPrefix(dest, `\\`) {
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

// NormalizeMarkdownEscapedCodeSpans upgrades malformed single-backtick inline
// code spans containing backslash-escaped backticks (such as `... \`cmd\` ...`)
// into valid multi-backtick CommonMark code spans when doing so repairs an
// unclosed or parity-inverted paragraph. Valid CommonMark code spans ending in
// backslashes (such as `\` or `C:\`) are left untouched.
func NormalizeMarkdownEscapedCodeSpans(src string) string {
	if !strings.Contains(src, "\\`") {
		return src
	}

	var b strings.Builder
	changed := false

	var fenceChar byte
	fenceLen := 0
	paraStart := -1
	paraEnd := 0
	paraQuotePrefix := ""

	flushPara := func() {
		if paraStart < 0 {
			return
		}
		para := src[paraStart:paraEnd]
		rewritten := normalizeParagraphEscapedCodeSpans(para)
		if rewritten != para {
			if !changed {
				b.Grow(len(src) + 16)
				b.WriteString(src[:paraStart])
				changed = true
			}
			b.WriteString(rewritten)
		} else if changed {
			b.WriteString(para)
		}
		paraStart = -1
		paraEnd = 0
		paraQuotePrefix = ""
	}

	i := 0
	for i < len(src) {
		lineStart := i
		nlIdx := strings.IndexByte(src[i:], '\n')
		var lineEnd, nextStart int
		if nlIdx >= 0 {
			lineEnd = i + nlIdx
			if lineEnd > lineStart && src[lineEnd-1] == '\r' {
				lineEnd--
			}
			nextStart = i + nlIdx + 1
		} else {
			lineEnd = len(src)
			nextStart = len(src)
		}
		line := src[lineStart:lineEnd]

		if fenceLen > 0 {
			if changed {
				b.WriteString(src[lineStart:nextStart])
			}
			if isClosingMarkdownFence(line, fenceChar, fenceLen) {
				fenceLen = 0
				fenceChar = 0
			}
			i = nextStart
			continue
		}

		if fc, fl := parseOpeningMarkdownFence(line); fl > 0 {
			flushPara()
			fenceChar, fenceLen = fc, fl
			if changed {
				b.WriteString(src[lineStart:nextStart])
			}
			i = nextStart
			continue
		}

		if strings.TrimSpace(line) == "" {
			flushPara()
			if changed {
				b.WriteString(src[lineStart:nextStart])
			}
			i = nextStart
			continue
		}

		quotePrefix, body := splitMarkdownQuotePrefix(line)
		if paraStart >= 0 && (quotePrefix != paraQuotePrefix || startsMarkdownBlockBody(body)) {
			flushPara()
		}
		if paraStart < 0 {
			paraStart = lineStart
			paraQuotePrefix = quotePrefix
		}
		paraEnd = nextStart
		i = nextStart
	}
	flushPara()

	if !changed {
		return src
	}
	return b.String()
}

func startsMarkdownBlockBody(body string) bool {
	i := 0
	for i < len(body) && i < 3 && body[i] == ' ' {
		i++
	}
	if i >= len(body) {
		return false
	}
	rest := body[i:]
	// ATX heading: 1..6 '#' followed by space/tab/end.
	if rest[0] == '#' {
		h := 0
		for h < len(rest) && h < 7 && rest[h] == '#' {
			h++
		}
		if h >= 1 && h <= 6 && (h == len(rest) || rest[h] == ' ' || rest[h] == '\t') {
			return true
		}
	}
	// Bullet list item: '-', '*', '+' followed by space/tab/end.
	if (rest[0] == '-' || rest[0] == '*' || rest[0] == '+') && (len(rest) == 1 || rest[1] == ' ' || rest[1] == '\t') {
		return true
	}
	// Ordered list item: 1..9 digits followed by '.' or ')' and space/tab/end.
	d := 0
	for d < len(rest) && d < 9 && rest[d] >= '0' && rest[d] <= '9' {
		d++
	}
	if d > 0 && d < len(rest) && (rest[d] == '.' || rest[d] == ')') && (d+1 == len(rest) || rest[d+1] == ' ' || rest[d+1] == '\t') {
		return true
	}
	return false
}

type escapedSpanRewrite struct {
	start, end         int
	escapedBackslashAt []int
}

func normalizeParagraphEscapedCodeSpans(para string) string {
	if !strings.Contains(para, "\\`") {
		return para
	}
	stdUnclosedSingle, stdEscapedTicks, stdSwallowedMarkup := scanStandardSingleCodeTicks(para)
	if !stdUnclosedSingle && !(stdEscapedTicks > 0 && stdSwallowedMarkup) {
		return para
	}

	var rewrites []escapedSpanRewrite
	for i := 0; i < len(para); {
		if para[i] == '\\' && i+1 < len(para) && isCommonMarkEscapable(para[i+1]) {
			i += 2
			continue
		}
		if para[i] != '`' {
			i++
			continue
		}
		run := countRun(para, i, '`')
		if run > 1 {
			if closeIdx := findClosingBacktickRun(para, i+run, run); closeIdx >= 0 {
				i = closeIdx + run
			} else {
				i += run
			}
			continue
		}

		closePos := -1
		var escapedAt []int
		for j := i + 1; j < len(para); {
			if para[j] == '\\' {
				bs := countRun(para, j, '\\')
				if j+bs < len(para) && para[j+bs] == '`' {
					ticks := countRun(para, j+bs, '`')
					if bs%2 == 0 {
						if ticks == 1 {
							closePos = j + bs
							break
						}
						j += bs + ticks
						continue
					}
					escapedAt = append(escapedAt, j+bs-1)
					if ticks == 2 {
						closePos = j + bs + 1
						break
					}
					j += bs + ticks
					continue
				}
				j += bs
				continue
			}
			if para[j] == '`' {
				ticks := countRun(para, j, '`')
				if ticks == 1 {
					closePos = j
					break
				}
				j += ticks
				continue
			}
			j++
		}
		if closePos < 0 {
			return para
		}
		if len(escapedAt) > 0 {
			if !hasNonSpaceAfterEscapedTick(para, closePos, escapedAt) {
				return para
			}
			rewrites = append(rewrites, escapedSpanRewrite{
				start:              i,
				end:                closePos + 1,
				escapedBackslashAt: escapedAt,
			})
		}
		i = closePos + 1
	}

	if len(rewrites) == 0 {
		return para
	}

	var b strings.Builder
	b.Grow(len(para) + len(rewrites)*4)
	last := 0
	for _, rw := range rewrites {
		b.WriteString(para[last:rw.start])
		inner := stripOffsets(para[rw.start+1:rw.end-1], rw.start+1, rw.escapedBackslashAt)
		fence := strings.Repeat("`", maxBacktickRun(inner)+1)
		pad := strings.HasPrefix(inner, "`") || strings.HasSuffix(inner, "`")
		b.WriteString(fence)
		if pad {
			b.WriteByte(' ')
		}
		b.WriteString(inner)
		if pad {
			b.WriteByte(' ')
		}
		b.WriteString(fence)
		last = rw.end
	}
	b.WriteString(para[last:])
	return b.String()
}

func scanStandardSingleCodeTicks(para string) (unclosedSingle bool, escapedTicks int, swallowedMarkup bool) {
	for i := 0; i < len(para); {
		if para[i] == '\\' && i+1 < len(para) && isCommonMarkEscapable(para[i+1]) {
			if para[i+1] == '`' {
				escapedTicks++
			}
			i += 2
			continue
		}
		if para[i] != '`' {
			i++
			continue
		}
		run := countRun(para, i, '`')
		closeIdx := findClosingBacktickRun(para, i+run, run)
		if closeIdx < 0 {
			if run == 1 {
				unclosedSingle = true
			}
			i += run
			continue
		}
		if run == 1 {
			inner := para[i+1 : closeIdx]
			if strings.Contains(inner, "**") || strings.Contains(inner, "](") {
				swallowedMarkup = true
			}
		}
		i = closeIdx + run
	}
	return unclosedSingle, escapedTicks, swallowedMarkup
}

func hasNonSpaceAfterEscapedTick(para string, closePos int, escapedBackslashAt []int) bool {
	for _, bsPos := range escapedBackslashAt {
		after := bsPos + 2
		if after < closePos {
			ch := para[after]
			if ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r' {
				return true
			}
		}
	}
	return false
}

func stripOffsets(s string, base int, absOffsets []int) string {
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, abs := range absOffsets {
		rel := abs - base
		b.WriteString(s[last:rel])
		last = rel + 1
	}
	b.WriteString(s[last:])
	return b.String()
}

func maxBacktickRun(s string) int {
	best := 0
	for i := 0; i < len(s); {
		if s[i] == '`' {
			r := countRun(s, i, '`')
			if r > best {
				best = r
			}
			i += r
			continue
		}
		i++
	}
	return best
}
