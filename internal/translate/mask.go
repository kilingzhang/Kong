package translate

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxTextChars caps single translation payloads to match Phrase's safety bound.
	MaxTextChars = 100_000
)

// MaskedSpan records one opaque placeholder and its original literal text.
type MaskedSpan struct {
	Marker string
	Value  string
}

// MaskedText holds text with protected fragments replaced by unique opaque markers.
type MaskedText struct {
	Prefix string
	Text   string
	Values []MaskedSpan
}

type byteSpan struct {
	start int
	end   int
}

var (
	reURL          = regexp.MustCompile(`https?://[^\s<>"'\)\]]+`)
	reAtMention    = regexp.MustCompile(`(?:^|[\s(\[（【])(@[A-Za-z0-9._/~:-]+(?:/[A-Za-z0-9._:~-]+)*)`)
	reDollarRef    = regexp.MustCompile(`(?:^|[\s(\[（【])(\$[A-Za-z_][A-Za-z0-9_.-]*)`)
	reAbsRelPath   = regexp.MustCompile(`(?:^|[\s(\[（【])((?:~/|\./|\.\./|/)[A-Za-z0-9._@%+-]+(?:/[A-Za-z0-9._@%+-]+)*(?::\d+(?:-\d+)?)?)`)
	reRepoFilePath = regexp.MustCompile(`(?:^|[\s(\[（【])([A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+\.[A-Za-z0-9]{1,10}(?::\d+(?:-\d+)?)?)`)
	reQuotedLit    = regexp.MustCompile(`"[^"\n]{1,200}"|「[^」\n]{1,200}」|『[^』\n]{1,200}』|“[^”\n]{1,200}”`)
	// Citation links can carry a readable label (the quoted text, comment or
	// file name) after display rendering, so accept any escaped Markdown label.
	reAssistantQuoteLink = regexp.MustCompile(`\[(?:\\.|[^\[\]\\])*\]\(kong-citation://[^\s)]+\)`)
	reAssistantQuoteRef  = regexp.MustCompile(`\[(?:assistant-quote|attached-file)-\d+\]`)
	reCitationsBlock     = regexp.MustCompile(`(?s)<assistant_citations>.*?</assistant_citations>`)
	reSessionRefBlock    = regexp.MustCompile(`(?s)<session_reference>.*?</session_reference>`)
)

type maskOptions struct {
	ProtectPathsAndMentions bool
	ProtectQuotedLiterals   bool
}

var (
	promptMaskOptions = maskOptions{ProtectPathsAndMentions: true, ProtectQuotedLiterals: true}
	quoteMaskOptions  = maskOptions{ProtectPathsAndMentions: true, ProtectQuotedLiterals: false}
)

func maskOptionsForSegment(isQuote bool) maskOptions {
	if isQuote {
		return quoteMaskOptions
	}
	return promptMaskOptions
}

// BatchSegment describes one text unit in a packed multi-segment translation call.
type BatchSegment struct {
	Text    string `json:"text"`
	IsQuote bool   `json:"is_quote,omitempty"`
}

// PackedBatch holds a single MaskedText combining multiple segments separated by
// indexed protected markers so a single LLM call translates all segments in context.
type PackedBatch struct {
	Masked     MaskedText
	Separators []string
	Count      int
}

// MaskProtected replaces fenced/indented code, inline code, URLs, Markdown link
// destinations, file paths, @mentions, $skills/$ENV, and explicitly quoted Chinese
// literals with unique opaque KONG_TR_<nonce>_<index>_END markers.
func MaskProtected(text string) MaskedText {
	return maskProtectedWithOptions(text, promptMaskOptions)
}

func maskProtectedWithOptions(text string, opts maskOptions) MaskedText {
	prefix := newMarkerPrefix()
	return maskIntoPrefix(prefix, 0, text, opts)
}

func maskIntoPrefix(prefix string, startIdx int, text string, opts maskOptions) MaskedText {
	spans := collectProtectedSpans(text, opts)
	if len(spans) == 0 {
		return MaskedText{Prefix: prefix, Text: text}
	}
	merged := mergeSpans(spans)
	var b strings.Builder
	b.Grow(len(text))
	values := make([]MaskedSpan, 0, len(merged))
	cursor := 0
	for _, sp := range merged {
		b.WriteString(text[cursor:sp.start])
		marker := fmt.Sprintf("%s%d_END", prefix, startIdx+len(values))
		values = append(values, MaskedSpan{
			Marker: marker,
			Value:  text[sp.start:sp.end],
		})
		b.WriteString(marker)
		cursor = sp.end
	}
	b.WriteString(text[cursor:])
	return MaskedText{
		Prefix: prefix,
		Text:   b.String(),
		Values: values,
	}
}

// PackBatchForEnglish combines multiple segments into one MaskedText separated by
// distinct protected markers so the translator sees all segments together in one request.
func PackBatchForEnglish(segs []BatchSegment) PackedBatch {
	prefix := newMarkerPrefix()
	if len(segs) == 0 {
		return PackedBatch{Masked: MaskedText{Prefix: prefix}}
	}
	var b strings.Builder
	var allValues []MaskedSpan
	seps := make([]string, 0, max(0, len(segs)-1))
	nonce := strings.TrimPrefix(prefix, "KONG_TR_")
	for i, seg := range segs {
		if i > 0 {
			sepVal := fmt.Sprintf("\x00KONG_BATCH_SEP_%s%d\x00", nonce, i-1)
			sepMarker := fmt.Sprintf("%s%d_END", prefix, len(allValues))
			allValues = append(allValues, MaskedSpan{
				Marker: sepMarker,
				Value:  sepVal,
			})
			seps = append(seps, sepVal)
			b.WriteString("\n\n")
			b.WriteString(sepMarker)
			b.WriteString("\n\n")
		}
		sub := maskIntoPrefix(prefix, len(allValues), seg.Text, maskOptionsForSegment(seg.IsQuote))
		allValues = append(allValues, sub.Values...)
		b.WriteString(sub.Text)
	}
	return PackedBatch{
		Masked: MaskedText{
			Prefix: prefix,
			Text:   b.String(),
			Values: allValues,
		},
		Separators: seps,
		Count:      len(segs),
	}
}

// Unpack restores all protected markers and splits the translated output back into
// its original segment order, failing closed if any marker or separator was altered.
func (p PackedBatch) Unpack(output string) ([]string, error) {
	if p.Count == 0 {
		return nil, nil
	}
	restored, err := p.Masked.Restore(output)
	if err != nil {
		return nil, err
	}
	if p.Count == 1 {
		return []string{restored}, nil
	}
	out := make([]string, 0, p.Count)
	rem := restored
	for _, sep := range p.Separators {
		idx := strings.Index(rem, sep)
		if idx < 0 {
			return nil, errors.New("batch translation reordered or dropped section separator")
		}
		out = append(out, strings.TrimSpace(rem[:idx]))
		rem = rem[idx+len(sep):]
	}
	out = append(out, strings.TrimSpace(rem))
	if len(out) != p.Count {
		return nil, errors.New("batch translation segment count mismatch")
	}
	return out, nil
}

// Restore replaces every marker with its exact original value, failing closed if
// any marker was removed, duplicated, or forged.
func (m MaskedText) Restore(output string) (string, error) {
	restored := output
	for _, item := range m.Values {
		parts := strings.Split(restored, item.Marker)
		if len(parts) != 2 {
			return "", errors.New("translation altered protected content markers")
		}
		restored = parts[0] + item.Value + parts[1]
	}
	if m.Prefix != "" && strings.Contains(restored, m.Prefix) {
		return "", errors.New("translation contains invalid protected content marker")
	}
	return restored, nil
}

// RestorePartial replaces every completed protected marker already present in a
// streaming prefix and trims any trailing incomplete marker prefix so raw
// KONG_TR_* tokens never flash in the UI while tokens are arriving.
func (m MaskedText) RestorePartial(partial string) string {
	out := partial
	for _, item := range m.Values {
		if strings.Contains(out, item.Marker) {
			out = strings.ReplaceAll(out, item.Marker, item.Value)
		}
	}
	if m.Prefix != "" {
		if idx := strings.LastIndex(out, m.Prefix); idx >= 0 {
			out = out[:idx]
		}
	}
	target := m.Prefix
	if target == "" {
		target = "KONG_TR_"
	}
	maxCheck := min(len(out), len(target))
	for n := maxCheck; n > 0; n-- {
		if strings.HasPrefix(target, out[len(out)-n:]) {
			out = out[:len(out)-n]
			break
		}
	}
	return out
}

func newMarkerPrefix() string {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "KONG_TR_00000000_"
	}
	return "KONG_TR_" + strings.ToUpper(hex.EncodeToString(buf[:])) + "_"
}

func hasProseOutsideSpans(text string, merged []byteSpan) bool {
	hasLetterOrHan := func(s string) bool {
		for _, r := range s {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || unicode.Is(unicode.Han, r) {
				return true
			}
		}
		return false
	}
	cursor := 0
	for _, sp := range merged {
		if hasLetterOrHan(text[cursor:sp.start]) {
			return true
		}
		cursor = sp.end
	}
	return hasLetterOrHan(text[cursor:])
}

func collectProtectedSpans(text string, opts maskOptions) []byteSpan {
	var codeSpans []byteSpan
	fenced := findFencedCodeBlocks(text)
	codeSpans = append(codeSpans, fenced...)
	codeSpans = append(codeSpans, findIndentedCodeBlocks(text, fenced)...)
	codeSpans = append(codeSpans, findInlineCodeSpans(text, fenced)...)
	mergedCode := mergeSpans(codeSpans)

	spans := append([]byteSpan(nil), mergedCode...)
	spans = append(spans, findMarkdownLinkURLSpans(text)...)
	for _, loc := range reURL.FindAllStringIndex(text, -1) {
		spans = append(spans, byteSpan{start: loc[0], end: loc[1]})
	}
	for _, loc := range reAssistantQuoteLink.FindAllStringIndex(text, -1) {
		spans = append(spans, byteSpan{start: loc[0], end: loc[1]})
	}
	for _, loc := range reAssistantQuoteRef.FindAllStringIndex(text, -1) {
		spans = append(spans, byteSpan{start: loc[0], end: loc[1]})
	}
	for _, loc := range reCitationsBlock.FindAllStringIndex(text, -1) {
		spans = append(spans, byteSpan{start: loc[0], end: loc[1]})
	}
	for _, loc := range reSessionRefBlock.FindAllStringIndex(text, -1) {
		spans = append(spans, byteSpan{start: loc[0], end: loc[1]})
	}
	if opts.ProtectPathsAndMentions {
		for _, re := range []*regexp.Regexp{reAtMention, reDollarRef, reAbsRelPath, reRepoFilePath} {
			for _, sub := range re.FindAllStringSubmatchIndex(text, -1) {
				if len(sub) >= 4 && sub[2] >= 0 && sub[3] > sub[2] {
					spans = append(spans, byteSpan{start: sub[2], end: sub[3]})
				}
			}
		}
	}
	if opts.ProtectQuotedLiterals {
		// Match quoted Chinese literals strictly within prose gaps outside fenced/indented/inline code spans,
		// so an unmatched quote inside a code span can never absorb prose across code boundaries.
		// Only protect quoted Chinese literals when there is surrounding prose outside the quote; if the
		// entire message is wrapped in quotes (e.g. “好”), translate it rather than masking 100% of the input.
		var quoteSpans []byteSpan
		cursor := 0
		scanQuotes := func(segStart, segEnd int) {
			if segEnd <= segStart {
				return
			}
			seg := text[segStart:segEnd]
			for _, loc := range reQuotedLit.FindAllStringIndex(seg, -1) {
				if HasHan(seg[loc[0]:loc[1]]) {
					quoteSpans = append(quoteSpans, byteSpan{start: segStart + loc[0], end: segStart + loc[1]})
				}
			}
		}
		for _, cs := range mergedCode {
			scanQuotes(cursor, cs.start)
			cursor = cs.end
		}
		scanQuotes(cursor, len(text))
		if len(quoteSpans) > 0 {
			combined := mergeSpans(append(append([]byteSpan(nil), spans...), quoteSpans...))
			if hasProseOutsideSpans(text, combined) {
				spans = append(spans, quoteSpans...)
			}
		}
	}
	return spans
}

func findFencedCodeBlocks(text string) []byteSpan {
	var spans []byteSpan
	i := 0
	n := len(text)
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0
	fenceStart := 0

	for i < n {
		lineStart := i
		nl := strings.IndexByte(text[i:], '\n')
		var lineEnd, nextStart int
		if nl < 0 {
			lineEnd = n
			nextStart = n
		} else {
			lineEnd = i + nl
			nextStart = lineEnd + 1
		}
		line := strings.TrimRight(text[lineStart:lineEnd], "\r")
		trimmed := strings.TrimLeft(line, " \t")

		if !inFence {
			if len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
				ch := trimmed[0]
				count := 0
				for count < len(trimmed) && trimmed[count] == ch {
					count++
				}
				if count >= 3 {
					rest := trimmed[count:]
					// Backtick info strings cannot contain backticks.
					if ch != '`' || !strings.ContainsRune(rest, '`') {
						inFence = true
						fenceChar = ch
						fenceLen = count
						fenceStart = lineStart
					}
				}
			}
		} else {
			if len(trimmed) >= fenceLen && trimmed[0] == fenceChar {
				count := 0
				for count < len(trimmed) && trimmed[count] == fenceChar {
					count++
				}
				if count >= fenceLen && strings.TrimSpace(trimmed[count:]) == "" {
					spans = append(spans, byteSpan{start: fenceStart, end: lineEnd})
					inFence = false
				}
			}
		}
		i = nextStart
	}
	if inFence {
		spans = append(spans, byteSpan{start: fenceStart, end: n})
	}
	return spans
}

func findIndentedCodeBlocks(text string, fenced []byteSpan) []byteSpan {
	var spans []byteSpan
	i := 0
	n := len(text)
	blockStart := -1
	blockEnd := -1

	for i < n {
		lineStart := i
		nl := strings.IndexByte(text[i:], '\n')
		var lineEnd, nextStart int
		if nl < 0 {
			lineEnd = n
			nextStart = n
		} else {
			lineEnd = i + nl
			nextStart = lineEnd + 1
		}
		line := text[lineStart:lineEnd]
		isIndented := (strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t")) &&
			strings.TrimSpace(line) != "" && !offsetInsideSpans(lineStart, fenced)
		if isIndented {
			if blockStart < 0 {
				blockStart = lineStart
			}
			blockEnd = lineEnd
		} else if blockStart >= 0 {
			spans = append(spans, byteSpan{start: blockStart, end: blockEnd})
			blockStart = -1
			blockEnd = -1
		}
		i = nextStart
	}
	if blockStart >= 0 {
		spans = append(spans, byteSpan{start: blockStart, end: blockEnd})
	}
	return spans
}

func findInlineCodeSpans(text string, fenced []byteSpan) []byteSpan {
	var spans []byteSpan
	n := len(text)
	for i := 0; i < n; {
		if text[i] != '`' || offsetInsideSpans(i, fenced) {
			i++
			continue
		}
		run := 0
		for i+run < n && text[i+run] == '`' {
			run++
		}
		closeIdx := findClosingBackticks(text, i+run, run)
		if closeIdx >= 0 {
			spans = append(spans, byteSpan{start: i, end: closeIdx + run})
			i = closeIdx + run
		} else {
			i += run
		}
	}
	return spans
}

func findClosingBackticks(text string, from, run int) int {
	n := len(text)
	for i := from; i < n; {
		if text[i] != '`' {
			i++
			continue
		}
		c := 0
		for i+c < n && text[i+c] == '`' {
			c++
		}
		if c == run {
			return i
		}
		i += c
	}
	return -1
}

// findMarkdownLinkURLSpans finds destination ranges `(url)` in `[label](url)` and `![alt](url)`.
func findMarkdownLinkURLSpans(text string) []byteSpan {
	var spans []byteSpan
	n := len(text)
	for i := 0; i < n; i++ {
		if text[i] != '[' {
			continue
		}
		closeBracket := strings.IndexByte(text[i+1:], ']')
		if closeBracket < 0 {
			continue
		}
		cb := i + 1 + closeBracket
		if strings.ContainsRune(text[i+1:cb], '\n') {
			continue
		}
		if cb+1 >= n || text[cb+1] != '(' {
			continue
		}
		closeParen := strings.IndexByte(text[cb+2:], ')')
		if closeParen < 0 {
			continue
		}
		cp := cb + 2 + closeParen
		if strings.ContainsRune(text[cb+2:cp], '\n') {
			continue
		}
		spans = append(spans, byteSpan{start: cb + 1, end: cp + 1})
		i = cp
	}
	return spans
}

func offsetInsideSpans(pos int, spans []byteSpan) bool {
	for _, sp := range spans {
		if pos >= sp.start && pos < sp.end {
			return true
		}
	}
	return false
}

func mergeSpans(spans []byteSpan) []byteSpan {
	if len(spans) <= 1 {
		return spans
	}
	sorted := make([]byteSpan, len(spans))
	copy(sorted, spans)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].start != sorted[j].start {
			return sorted[i].start < sorted[j].start
		}
		return sorted[i].end > sorted[j].end
	})
	merged := make([]byteSpan, 0, len(sorted))
	for _, sp := range sorted {
		if sp.end <= sp.start {
			continue
		}
		if len(merged) > 0 && sp.start <= merged[len(merged)-1].end {
			if sp.end > merged[len(merged)-1].end {
				merged[len(merged)-1].end = sp.end
			}
		} else {
			merged = append(merged, sp)
		}
	}
	return merged
}

// HasHan reports whether s contains at least one CJK Han ideograph.
func HasHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// HasLatinLetter reports whether s contains at least one ASCII Latin letter.
func HasLatinLetter(s string) bool {
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

// HasLatinWord reports whether s contains at least 2 consecutive ASCII letters.
func HasLatinWord(s string) bool {
	run := 0
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			run++
			if run >= 2 {
				return true
			}
		} else {
			run = 0
		}
	}
	return false
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func lastRuneBefore(s string, idx int) (rune, bool) {
	if idx <= 0 {
		return 0, false
	}
	r, size := utf8.DecodeLastRuneInString(s[:idx])
	if size == 0 {
		return 0, false
	}
	return r, true
}

func firstRuneAt(s string, idx int) (rune, bool) {
	if idx >= len(s) {
		return 0, false
	}
	r, size := utf8.DecodeRuneInString(s[idx:])
	if size == 0 {
		return 0, false
	}
	return r, true
}
