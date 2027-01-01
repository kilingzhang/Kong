package translate

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Phrase is one reusable English expression extracted from an assistant reply.
type Phrase struct {
	Expression string `json:"expression"`
	Meaning    string `json:"meaning"`
	Example    string `json:"example"`
}

// AnalyzeResult is the parsed output of translating an English reply to Simplified Chinese
// with optional extracted learning expressions.
type AnalyzeResult struct {
	Translation string   `json:"translation"`
	ReadingText string   `json:"reading_text"`
	Phrases     []Phrase `json:"phrases,omitempty"`
}

var (
	reBoldSpan     = regexp.MustCompile(`\*\*[^\n*]+\*\*|__[^\n_]+__`)
	reItalicSpan   = regexp.MustCompile(`\*[^\n*]+\*|_[^\n_]+_`)
	reHeadingLine  = regexp.MustCompile(`(?m)^#{1,6}[ \t]+[^\n]*$`)
	reMarkdownLink = regexp.MustCompile(`!?\[[^\]\n]*\]\([^\n)]*\)`)
)

// ShouldTranslateInput reports whether a user composer draft should be translated
// before sending (zh->en). Commands and text without Han characters in the
// unprotected prose pass through unchanged; even a single unprotected Han character translates.
func ShouldTranslateInput(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "!") {
		return false
	}
	return hasUnmaskedHan(trimmed, promptMaskOptions)
}

// ShouldTranslateComment reports whether a citation comment should be translated (zh->en).
// Unlike top-level composer input, a comment on a quote is never a slash/shell command.
func ShouldTranslateComment(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	return hasUnmaskedHan(trimmed, promptMaskOptions)
}

// ShouldTranslateQuote reports whether a quoted assistant excerpt contains Chinese
// prose (including inside quotation marks) that should be translated to English for the model.
func ShouldTranslateQuote(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	return hasUnmaskedHan(trimmed, quoteMaskOptions)
}

func hasUnmaskedHan(trimmed string, opts maskOptions) bool {
	if !HasHan(trimmed) {
		return false
	}
	cursor := 0
	for _, span := range mergeSpans(collectProtectedSpans(trimmed, opts)) {
		if HasHan(trimmed[cursor:span.start]) {
			return true
		}
		cursor = span.end
	}
	return HasHan(trimmed[cursor:])
}

// ShouldTranslateReply reports whether a completed assistant/commentary reply
// contains non-code English text to warrant an en->zh translation (including short 1-word replies).
func ShouldTranslateReply(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	stripped := stripFencedAndInlineCode(trimmed)
	if strings.TrimSpace(stripped) == "" {
		return false
	}
	var latin, han int
	for _, r := range stripped {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			latin++
		case unicode.Is(unicode.Han, r):
			han++
		}
	}
	if latin == 0 {
		return false
	}
	// If the prose is already predominantly Chinese, skip redundant en->zh translation.
	if han > 0 && han*2 >= latin {
		return false
	}
	return true
}

func stripFencedAndInlineCode(text string) string {
	fenced := findFencedCodeBlocks(text)
	spans := append([]byteSpan{}, fenced...)
	spans = append(spans, findInlineCodeSpans(text, fenced)...)
	spans = append(spans, findIndentedCodeBlocks(text, fenced)...)
	if len(spans) == 0 {
		return text
	}
	merged := mergeSpans(spans)
	var b strings.Builder
	cursor := 0
	for _, sp := range merged {
		b.WriteString(text[cursor:sp.start])
		b.WriteByte(' ')
		cursor = sp.end
	}
	b.WriteString(text[cursor:])
	return b.String()
}

// ReadingTranslation removes fenced code blocks from translation that are verbatim
// duplicates of fenced code blocks already shown in original, so bilingual mode
// renders code only once.
func ReadingTranslation(original, translation string) string {
	origSpans := findFencedCodeBlocks(original)
	if len(origSpans) == 0 {
		return strings.TrimSpace(translation)
	}
	origSet := make(map[string]bool, len(origSpans))
	for _, sp := range origSpans {
		origSet[strings.TrimSpace(original[sp.start:sp.end])] = true
	}
	trSpans := findFencedCodeBlocks(translation)
	if len(trSpans) == 0 {
		return strings.TrimSpace(translation)
	}
	var b strings.Builder
	cursor := 0
	for _, sp := range trSpans {
		b.WriteString(translation[cursor:sp.start])
		block := translation[sp.start:sp.end]
		if !origSet[strings.TrimSpace(block)] {
			b.WriteString(block)
		}
		cursor = sp.end
	}
	b.WriteString(translation[cursor:])
	return collapseBlankLines(strings.TrimSpace(b.String()))
}

func collapseBlankLines(s string) string {
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return s
}

// HighlightExpressions marks literal whole-expression occurrences from phrases in prose,
// which colors them and leaves every word in its place,
// while protecting fenced/indented/inline code, links, URLs, and existing emphasis.
func HighlightExpressions(text string, phrases []Phrase) string {
	exprs := make([]string, 0, len(phrases))
	for _, p := range phrases {
		e := strings.TrimSpace(p.Expression)
		if e != "" {
			exprs = append(exprs, e)
		}
	}
	if len(exprs) == 0 {
		return text
	}
	sort.Slice(exprs, func(i, j int) bool {
		return len(exprs[i]) > len(exprs[j])
	})

	fenced := findFencedCodeBlocks(text)
	var protected []byteSpan
	protected = append(protected, fenced...)
	protected = append(protected, findIndentedCodeBlocks(text, fenced)...)
	protected = append(protected, findInlineCodeSpans(text, fenced)...)
	for _, loc := range reMarkdownLink.FindAllStringIndex(text, -1) {
		protected = append(protected, byteSpan{start: loc[0], end: loc[1]})
	}
	for _, loc := range reURL.FindAllStringIndex(text, -1) {
		protected = append(protected, byteSpan{start: loc[0], end: loc[1]})
	}
	for _, loc := range reBoldSpan.FindAllStringIndex(text, -1) {
		protected = append(protected, byteSpan{start: loc[0], end: loc[1]})
	}
	for _, loc := range reItalicSpan.FindAllStringIndex(text, -1) {
		protected = append(protected, byteSpan{start: loc[0], end: loc[1]})
	}
	for _, loc := range reHeadingLine.FindAllStringIndex(text, -1) {
		protected = append(protected, byteSpan{start: loc[0], end: loc[1]})
	}
	merged := mergeSpans(protected)

	var b strings.Builder
	b.Grow(len(text) + 32)
	cursor := 0
	for _, sp := range merged {
		b.WriteString(highlightProseSegment(text[cursor:sp.start], exprs))
		b.WriteString(text[sp.start:sp.end])
		cursor = sp.end
	}
	b.WriteString(highlightProseSegment(text[cursor:], exprs))
	return b.String()
}

func matchExprFoldAt(seg string, start int, exprRunes []rune) (int, bool) {
	pos := start
	for _, er := range exprRunes {
		if pos >= len(seg) {
			return 0, false
		}
		sr, sz := utf8.DecodeRuneInString(seg[pos:])
		if sz == 0 {
			return 0, false
		}
		if sr != er && unicode.ToLower(sr) != unicode.ToLower(er) {
			return 0, false
		}
		pos += sz
	}
	return pos - start, true
}

func highlightProseSegment(seg string, exprs []string) string {
	var b strings.Builder
	at := 0
	for _, m := range FindExpressions(seg, exprs) {
		b.WriteString(seg[at:m[0]])
		b.WriteString("<mark>")
		b.WriteString(seg[m[0]:m[1]])
		b.WriteString("</mark>")
		at = m[1]
	}
	b.WriteString(seg[at:])
	return b.String()
}

// FindExpressions returns where text says one of exprs as whole words, in
// whatever case: the bytes from and to. Of two that start at the same place the
// one named first counts.
func FindExpressions(text string, exprs []string) [][2]int {
	runes := make([][]rune, 0, len(exprs))
	for _, e := range exprs {
		if e != "" {
			runes = append(runes, []rune(e))
		}
	}
	var out [][2]int
next:
	for i := 0; i < len(text) && len(runes) > 0; {
		if prev, ok := lastRuneBefore(text, i); !ok || !isWordRune(prev) {
			for _, expr := range runes {
				n, ok := matchExprFoldAt(text, i, expr)
				if !ok {
					continue
				}
				if after, more := firstRuneAt(text, i+n); more && isWordRune(after) {
					continue
				}
				out = append(out, [2]int{i, i + n})
				i += n
				continue next
			}
		}
		_, size := utf8.DecodeRuneInString(text[i:])
		i += size
	}
	return out
}

// ProviderKey returns a short stable digest identifying the active translation provider
// configuration (base URL, model, learning flag) for overlay cache keying.
func ProviderKey(baseURL, model string, learning bool) string {
	flag := "0"
	if learning {
		flag = "1"
	}
	sum := sha256.Sum256([]byte(strings.TrimRight(strings.TrimSpace(baseURL), "/") + "\x00" + strings.TrimSpace(model) + "\x00" + flag))
	return hex.EncodeToString(sum[:8])
}

// ContentHash returns a stable SHA-256 hex digest for cache lookup.
func ContentHash(providerKey, direction, text string) string {
	sum := sha256.Sum256([]byte(providerKey + "\x00" + direction + "\x00" + text))
	return hex.EncodeToString(sum[:])
}
