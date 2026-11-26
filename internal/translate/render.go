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

// EnglishReplyGuidance returns the concise Kong-layer session instruction requesting
// English replies while preserving explicitly requested deliverable languages.
func EnglishReplyGuidance() string {
	return "Use English for your reasoning, explanations, questions, plans, and conversation replies. Kong's translation layer supplies Chinese translations separately. Preserve the language explicitly requested for deliverables, quoted text, app copy, documents, or code content. A user request for Chinese content does not change the conversation language. Do not add translations or vocabulary lessons yourself."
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

// HighlightExpressions bolds literal whole-expression occurrences from phrases in prose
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
	if seg == "" {
		return seg
	}
	exprRunes := make([][]rune, len(exprs))
	for i, e := range exprs {
		exprRunes[i] = []rune(e)
	}

	var b strings.Builder
	b.Grow(len(seg))
	i := 0
	for i < len(seg) {
		matchedLen := 0
		if prev, ok := lastRuneBefore(seg, i); !ok || !isWordRune(prev) {
			for _, er := range exprRunes {
				if len(er) == 0 {
					continue
				}
				ml, ok := matchExprFoldAt(seg, i, er)
				if !ok {
					continue
				}
				if next, hasNext := firstRuneAt(seg, i+ml); hasNext && isWordRune(next) {
					continue
				}
				matchedLen = ml
				break
			}
		}
		if matchedLen > 0 {
			b.WriteString("**")
			b.WriteString(seg[i : i+matchedLen])
			b.WriteString("**")
			i += matchedLen
		} else {
			_, sz := utf8.DecodeRuneInString(seg[i:])
			if sz <= 0 {
				sz = 1
			}
			b.WriteString(seg[i : i+sz])
			i += sz
		}
	}
	return b.String()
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
