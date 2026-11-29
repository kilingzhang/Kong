// Active spec: docs/specs/extensions.md

package translate

import (
	"fmt"
	"strings"
	"unicode"
)

// MarkdownBlockKind classifies top-level structural Markdown blocks for bilingual alignment.
type MarkdownBlockKind uint8

const (
	BlockParagraph MarkdownBlockKind = iota
	BlockHeading
	BlockList
	BlockQuote
	BlockTable
	BlockCode
	BlockRule
	BlockGroup // Localized fallback grouping unequal adjacent prose spans.
)

// ListItem represents one top-level item inside a Markdown BlockList.
type ListItem struct {
	Marker  string // e.g., "•", "1.", "2)", "☐", "☑"
	Ordered bool
	Body    string
}

// MarkdownBlock represents one parsed top-level block in a Markdown document.
type MarkdownBlock struct {
	Kind         MarkdownBlockKind
	Raw          string
	HeadingLevel int
	Ordered      bool
	Items        []ListItem
}

// BilingualListItem pairs one English list item with its subordinate Chinese translation.
type BilingualListItem struct {
	Marker    string
	Ordered   bool
	English   string
	Chinese   string
	Streaming bool
}

// BilingualPair represents one aligned English/Chinese render unit (or a single
// deduplicated non-prose unit such as a code block or horizontal rule).
type BilingualPair struct {
	Kind         MarkdownBlockKind
	HeadingLevel int
	Ordered      bool
	English      string
	Chinese      string
	Items        []BilingualListItem
	Streaming    bool
}

// ParseMarkdownBlocks splits Markdown into ordered top-level structural blocks while
// keeping fenced/indented code, tables, blockquotes, headings, rules, and lists intact.
func ParseMarkdownBlocks(text string) []MarkdownBlock {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	if strings.TrimSpace(norm) == "" {
		return nil
	}
	lines := strings.Split(norm, "\n")
	var blocks []MarkdownBlock

	i := 0
	n := len(lines)
	for i < n {
		if strings.TrimSpace(lines[i]) == "" {
			i++
			continue
		}

		// 1. Fenced code block (``` or ~~~).
		if fenceChar, fenceLen, ok := parseFenceOpen(lines[i]); ok {
			start := i
			i++
			for i < n {
				if isFenceClose(lines[i], fenceChar, fenceLen) {
					i++
					break
				}
				i++
			}
			blocks = append(blocks, MarkdownBlock{
				Kind: BlockCode,
				Raw:  strings.Join(lines[start:i], "\n"),
			})
			continue
		}

		// 2. Indented code block (4 spaces or tab at top level).
		if isTopLevelIndentedCodeLine(lines[i]) {
			start := i
			lastCode := i
			i++
			for i < n {
				if strings.TrimSpace(lines[i]) == "" {
					j := i + 1
					for j < n && strings.TrimSpace(lines[j]) == "" {
						j++
					}
					if j < n && isTopLevelIndentedCodeLine(lines[j]) {
						i = j
						lastCode = i
						i++
						continue
					}
					break
				}
				if isTopLevelIndentedCodeLine(lines[i]) {
					lastCode = i
					i++
					continue
				}
				break
			}
			blocks = append(blocks, MarkdownBlock{
				Kind: BlockCode,
				Raw:  strings.Join(lines[start:lastCode+1], "\n"),
			})
			continue
		}

		// 3. ATX Heading (#..######).
		if lvl, ok := parseATXHeadingLevel(lines[i]); ok {
			blocks = append(blocks, MarkdownBlock{
				Kind:         BlockHeading,
				HeadingLevel: lvl,
				Raw:          strings.TrimSpace(lines[i]),
			})
			i++
			continue
		}

		// 4. Thematic break / horizontal rule (---, ***, ___).
		if isThematicBreak(lines[i]) {
			blocks = append(blocks, MarkdownBlock{
				Kind: BlockRule,
				Raw:  strings.TrimSpace(lines[i]),
			})
			i++
			continue
		}

		// 5. Blockquote (> ...).
		if isBlockquoteLine(lines[i]) {
			start := i
			i++
			for i < n {
				if strings.TrimSpace(lines[i]) == "" {
					break
				}
				if isBlockquoteLine(lines[i]) {
					i++
					continue
				}
				if isInterruptingBlockStart(lines, i) {
					break
				}
				i++
			}
			blocks = append(blocks, MarkdownBlock{
				Kind: BlockQuote,
				Raw:  strings.TrimSpace(strings.Join(lines[start:i], "\n")),
			})
			continue
		}

		// 6. GFM Pipe Table (header + delimiter line).
		if i+1 < n && isTableHeaderAndDelimiter(lines[i], lines[i+1]) {
			start := i
			i += 2
			for i < n {
				ln := lines[i]
				if strings.TrimSpace(ln) == "" || !strings.Contains(ln, "|") || isInterruptingBlockStart(lines, i) {
					break
				}
				i++
			}
			blocks = append(blocks, MarkdownBlock{
				Kind: BlockTable,
				Raw:  strings.TrimSpace(strings.Join(lines[start:i], "\n")),
			})
			continue
		}

		// 7. Ordered or unordered list.
		if _, ordered, _, _, ok := parseListMarker(lines[i]); ok {
			blk, nextIdx := parseListBlock(lines, i, ordered)
			blocks = append(blocks, blk)
			i = nextIdx
			continue
		}

		// 8. Paragraph (or Setext heading if immediately followed by === / ---).
		start := i
		i++
		for i < n {
			if strings.TrimSpace(lines[i]) == "" {
				break
			}
			if lvl, ok := parseSetextUnderline(lines[i]); ok {
				i++
				blocks = append(blocks, MarkdownBlock{
					Kind:         BlockHeading,
					HeadingLevel: lvl,
					Raw:          strings.TrimSpace(strings.Join(lines[start:i], "\n")),
				})
				goto nextBlock
			}
			if isInterruptingBlockStart(lines, i) {
				break
			}
			i++
		}
		blocks = append(blocks, MarkdownBlock{
			Kind: BlockParagraph,
			Raw:  strings.TrimSpace(strings.Join(lines[start:i], "\n")),
		})
	nextBlock:
	}
	return blocks
}

// AlignBilingualBlocks pairs English Markdown blocks with their Chinese translation
// blocks in interleaved chronological order, keeping non-prose blocks deduplicated
// and supporting incremental streaming prefixes.
func AlignBilingualBlocks(enText, zhText string, streaming bool) []BilingualPair {
	enBlocks := ParseMarkdownBlocks(enText)
	if len(enBlocks) == 0 {
		return nil
	}
	zhBlocks := ParseMarkdownBlocks(zhText)

	var enTransIdx []int
	var enTrans []MarkdownBlock
	for idx, b := range enBlocks {
		if isTranslatableBlock(b) {
			enTransIdx = append(enTransIdx, idx)
			enTrans = append(enTrans, b)
		}
	}

	var zhTrans []MarkdownBlock
	for _, b := range zhBlocks {
		if isTranslatableBlock(b) {
			zhTrans = append(zhTrans, b)
		}
	}

	pairedByEnIdx := make(map[int]BilingualPair, len(enTrans))
	var trailingExtraZh []MarkdownBlock

	switch {
	case len(zhTrans) == 0 || len(enTrans) == 0:
		// No Chinese prose blocks arrived yet: render English blocks cleanly.

	case streaming:
		limit := min(len(enTrans), len(zhTrans))
		for k := 0; k < limit; k++ {
			enBlk := enTrans[k]
			zhBlk := zhTrans[k]
			isLast := k == limit-1
			pairedByEnIdx[enTransIdx[k]] = makeAlignedPair(enBlk, zhBlk, isLast, true)
		}

	case len(enTrans) == len(zhTrans):
		for k := 0; k < len(enTrans); k++ {
			pairedByEnIdx[enTransIdx[k]] = makeAlignedPair(enTrans[k], zhTrans[k], false, false)
		}

	default:
		trailingExtraZh = alignUnequalBlocksByAnchors(enTrans, enTransIdx, zhTrans, pairedByEnIdx)
	}

	out := make([]BilingualPair, 0, len(enBlocks)+len(trailingExtraZh))
	for idx, b := range enBlocks {
		if p, ok := pairedByEnIdx[idx]; ok {
			out = append(out, p)
			continue
		}
		out = append(out, makeUnpairedEnglishPair(b))
	}
	for _, extra := range trailingExtraZh {
		if zh := cleanChineseBlockText(extra, ""); zh != "" {
			out = append(out, BilingualPair{
				Kind:    extra.Kind,
				Chinese: zh,
			})
		}
	}
	return out
}

// StripHeadingPrefix strips leading ATX `#` markers or Setext underlines so a
// translated Chinese heading renders as a calm subtitle beneath the English heading.
func StripHeadingPrefix(raw string) string {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) >= 2 {
		if _, ok := parseSetextUnderline(lines[len(lines)-1]); ok {
			return strings.TrimSpace(strings.Join(lines[:len(lines)-1], "\n"))
		}
	}
	line := lines[0]
	i := 0
	for i < len(line) && line[i] == '#' {
		i++
	}
	if i > 0 && (i == len(line) || line[i] == ' ' || line[i] == '\t') {
		rest := strings.TrimSpace(line[i:])
		// Trim optional closing ATX hashes preceded by whitespace.
		if idx := strings.LastIndexAny(rest, " \t"); idx >= 0 {
			tail := strings.TrimSpace(rest[idx+1:])
			if tail != "" && strings.Trim(tail, "#") == "" {
				rest = strings.TrimSpace(rest[:idx])
			}
		}
		if len(lines) > 1 {
			return strings.TrimSpace(rest + "\n" + strings.Join(lines[1:], "\n"))
		}
		return rest
	}
	return trimmed
}

func makeUnpairedEnglishPair(b MarkdownBlock) BilingualPair {
	p := BilingualPair{
		Kind:         b.Kind,
		HeadingLevel: b.HeadingLevel,
		Ordered:      b.Ordered,
		English:      b.Raw,
	}
	if b.Kind == BlockList && len(b.Items) > 0 {
		p.Items = make([]BilingualListItem, len(b.Items))
		for i, it := range b.Items {
			p.Items[i] = BilingualListItem{
				Marker:  it.Marker,
				Ordered: it.Ordered,
				English: it.Body,
			}
		}
	}
	return p
}

func makeAlignedPair(enBlk, zhBlk MarkdownBlock, isStreamingLast, allowPartialList bool) BilingualPair {
	if enBlk.Kind == BlockList && zhBlk.Kind == BlockList && len(enBlk.Items) > 0 {
		if len(enBlk.Items) == len(zhBlk.Items) || (allowPartialList && isStreamingLast && len(zhBlk.Items) <= len(enBlk.Items)) {
			items := make([]BilingualListItem, len(enBlk.Items))
			for i, enIt := range enBlk.Items {
				var zhBody string
				itemStreaming := false
				if i < len(zhBlk.Items) {
					zhBody = cleanChineseText(enIt.Body, zhBlk.Items[i].Body)
					itemStreaming = isStreamingLast && i == len(zhBlk.Items)-1
				}
				items[i] = BilingualListItem{
					Marker:    enIt.Marker,
					Ordered:   enIt.Ordered,
					English:   enIt.Body,
					Chinese:   zhBody,
					Streaming: itemStreaming,
				}
			}
			return BilingualPair{
				Kind:      BlockList,
				Ordered:   enBlk.Ordered,
				English:   enBlk.Raw,
				Items:     items,
				Streaming: isStreamingLast,
			}
		}
	}

	zh := cleanChineseBlockText(zhBlk, enBlk.Raw)
	if enBlk.Kind == BlockHeading && zhBlk.Kind == BlockHeading {
		zh = cleanChineseText(StripHeadingPrefix(enBlk.Raw), StripHeadingPrefix(zhBlk.Raw))
	} else if enBlk.Kind == BlockHeading {
		zh = cleanChineseText(StripHeadingPrefix(enBlk.Raw), StripHeadingPrefix(zhBlk.Raw))
	}
	return BilingualPair{
		Kind:         enBlk.Kind,
		HeadingLevel: enBlk.HeadingLevel,
		Ordered:      enBlk.Ordered,
		English:      enBlk.Raw,
		Chinese:      zh,
		Streaming:    isStreamingLast && zh != "",
	}
}

type anchorPair struct {
	enIdx int
	zhIdx int
}

func alignUnequalBlocksByAnchors(
	enTrans []MarkdownBlock,
	enTransIdx []int,
	zhTrans []MarkdownBlock,
	pairedByEnIdx map[int]BilingualPair,
) []MarkdownBlock {
	anchors := matchBlockAnchorsLCS(enTrans, zhTrans)

	// Append sentinel bounds so we process every gap uniformly.
	bounds := make([]anchorPair, 0, len(anchors)+2)
	bounds = append(bounds, anchorPair{enIdx: -1, zhIdx: -1})
	bounds = append(bounds, anchors...)
	bounds = append(bounds, anchorPair{enIdx: len(enTrans), zhIdx: len(zhTrans)})

	var trailing []MarkdownBlock
	for b := 0; b+1 < len(bounds); b++ {
		left := bounds[b]
		right := bounds[b+1]
		if right.enIdx < len(enTrans) && right.zhIdx < len(zhTrans) {
			pairedByEnIdx[enTransIdx[right.enIdx]] = makeAlignedPair(enTrans[right.enIdx], zhTrans[right.zhIdx], false, false)
		}

		enStart, enEnd := left.enIdx+1, right.enIdx
		zhStart, zhEnd := left.zhIdx+1, right.zhIdx
		enGap := enEnd - enStart
		zhGap := zhEnd - zhStart

		switch {
		case enGap == 0 && zhGap == 0:
			continue
		case enGap == zhGap:
			for off := 0; off < enGap; off++ {
				pairedByEnIdx[enTransIdx[enStart+off]] = makeAlignedPair(enTrans[enStart+off], zhTrans[zhStart+off], false, false)
			}
		case enGap > 0 && zhGap > 0:
			// Group this unequal local prose sub-span on the first English block and
			// suppress duplicate English rendering on the remaining blocks in this gap.
			var enRaw, zhRaw []string
			for k := enStart; k < enEnd; k++ {
				enRaw = append(enRaw, enTrans[k].Raw)
				if k > enStart {
					pairedByEnIdx[enTransIdx[k]] = BilingualPair{Kind: BlockGroup}
				}
			}
			for k := zhStart; k < zhEnd; k++ {
				zhRaw = append(zhRaw, zhTrans[k].Raw)
			}
			joinedEn := strings.Join(enRaw, "\n\n")
			joinedZh := cleanChineseText(joinedEn, strings.Join(zhRaw, "\n\n"))
			pairedByEnIdx[enTransIdx[enStart]] = BilingualPair{
				Kind:    BlockGroup,
				English: joinedEn,
				Chinese: joinedZh,
			}
		case enGap > 0 && zhGap == 0:
			for k := enStart; k < enEnd; k++ {
				pairedByEnIdx[enTransIdx[k]] = makeUnpairedEnglishPair(enTrans[k])
			}
		case enGap == 0 && zhGap > 0:
			if left.enIdx >= 0 {
				if p, ok := pairedByEnIdx[enTransIdx[left.enIdx]]; ok {
					var extra []string
					if p.Chinese != "" {
						extra = append(extra, p.Chinese)
					}
					for k := zhStart; k < zhEnd; k++ {
						if c := cleanChineseBlockText(zhTrans[k], ""); c != "" {
							extra = append(extra, c)
						}
					}
					if p.Kind == BlockHeading {
						p.Kind = BlockGroup
						p.Chinese = strings.Join(extra, "\n\n")
					} else if len(p.Items) == 0 {
						p.Chinese = strings.Join(extra, "\n\n")
					} else {
						trailing = append(trailing, zhTrans[zhStart:zhEnd]...)
					}
					pairedByEnIdx[enTransIdx[left.enIdx]] = p
					continue
				}
			}
			trailing = append(trailing, zhTrans[zhStart:zhEnd]...)
		}
	}
	return trailing
}

func blockAnchorTag(b MarkdownBlock) string {
	switch b.Kind {
	case BlockHeading:
		return fmt.Sprintf("H%d", b.HeadingLevel)
	case BlockList:
		if b.Ordered {
			return "OL"
		}
		return "UL"
	case BlockTable:
		return "TBL"
	case BlockQuote:
		return "BQ"
	default:
		return ""
	}
}

func matchBlockAnchorsLCS(enTrans, zhTrans []MarkdownBlock) []anchorPair {
	m := len(enTrans)
	n := len(zhTrans)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		enTag := blockAnchorTag(enTrans[i])
		for j := n - 1; j >= 0; j-- {
			best := max(dp[i+1][j], dp[i][j+1])
			if enTag != "" && enTag == blockAnchorTag(zhTrans[j]) {
				score := 1 + dp[i+1][j+1]
				if score > best {
					best = score
				}
			}
			dp[i][j] = best
		}
	}
	var pairs []anchorPair
	i, j := 0, 0
	for i < m && j < n {
		enTag := blockAnchorTag(enTrans[i])
		if enTag != "" && enTag == blockAnchorTag(zhTrans[j]) && dp[i][j] == 1+dp[i+1][j+1] {
			pairs = append(pairs, anchorPair{enIdx: i, zhIdx: j})
			i++
			j++
			continue
		}
		if dp[i+1][j] >= dp[i][j+1] {
			i++
		} else {
			j++
		}
	}
	return pairs
}

func isTranslatableBlock(b MarkdownBlock) bool {
	if b.Kind == BlockCode || b.Kind == BlockRule {
		return false
	}
	if b.Kind == BlockParagraph && isStandaloneImageMarkdown(b.Raw) {
		return false
	}
	return strings.TrimSpace(b.Raw) != ""
}

func isStandaloneImageMarkdown(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "![") || strings.ContainsRune(trimmed, '\n') {
		return false
	}
	closeBracket := strings.IndexByte(trimmed, ']')
	if closeBracket < 0 || closeBracket+1 >= len(trimmed) || trimmed[closeBracket+1] != '(' {
		return false
	}
	return strings.HasSuffix(trimmed, ")")
}

func cleanChineseBlockText(zhBlk MarkdownBlock, enRaw string) string {
	return cleanChineseText(enRaw, zhBlk.Raw)
}

func cleanChineseText(en, zh string) string {
	trimmedZh := strings.TrimSpace(zh)
	if trimmedZh == "" {
		return ""
	}
	if !HasHan(trimmedZh) {
		return ""
	}
	if normalizeComparisonText(en) == normalizeComparisonText(trimmedZh) {
		return ""
	}
	return trimmedZh
}

func normalizeComparisonText(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func parseFenceOpen(line string) (byte, int, bool) {
	trimmed := strings.TrimLeft(line, " ")
	leading := len(line) - len(trimmed)
	if leading > 3 || len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	count := 0
	for count < len(trimmed) && trimmed[count] == ch {
		count++
	}
	if count < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.ContainsRune(trimmed[count:], '`') {
		return 0, 0, false
	}
	return ch, count, true
}

func isFenceClose(line string, ch byte, minLen int) bool {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 || len(trimmed) < minLen || trimmed[0] != ch {
		return false
	}
	count := 0
	for count < len(trimmed) && trimmed[count] == ch {
		count++
	}
	return count >= minLen && strings.TrimSpace(trimmed[count:]) == ""
}

func isTopLevelIndentedCodeLine(line string) bool {
	if strings.TrimSpace(line) == "" {
		return false
	}
	return strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t")
}

func parseATXHeadingLevel(line string) (int, bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 || !strings.HasPrefix(trimmed, "#") {
		return 0, false
	}
	lvl := 0
	for lvl < len(trimmed) && trimmed[lvl] == '#' {
		lvl++
	}
	if lvl < 1 || lvl > 6 {
		return 0, false
	}
	if lvl < len(trimmed) && trimmed[lvl] != ' ' && trimmed[lvl] != '\t' {
		return 0, false
	}
	return lvl, true
}

func parseSetextUnderline(line string) (int, bool) {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) == 0 || len(line)-len(strings.TrimLeft(line, " ")) > 3 {
		return 0, false
	}
	ch := trimmed[0]
	if ch != '=' && ch != '-' {
		return 0, false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			return 0, false
		}
	}
	if ch == '=' {
		return 1, true
	}
	return 2, true
}

func isThematicBreak(line string) bool {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 {
		return false
	}
	trimmed = strings.TrimSpace(trimmed)
	if len(trimmed) < 3 {
		return false
	}
	ch := trimmed[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	count := 0
	for i := 0; i < len(trimmed); i++ {
		switch trimmed[i] {
		case ch:
			count++
		case ' ', '\t':
		default:
			return false
		}
	}
	return count >= 3
}

func isBlockquoteLine(line string) bool {
	trimmed := strings.TrimLeft(line, " ")
	return len(line)-len(trimmed) <= 3 && strings.HasPrefix(trimmed, ">")
}

func isTableHeaderAndDelimiter(header, delim string) bool {
	if !strings.Contains(header, "|") {
		return false
	}
	d := strings.TrimSpace(delim)
	if len(d) < 3 || !strings.Contains(d, "|") || !strings.Contains(d, "-") {
		return false
	}
	hasCell := false
	for _, seg := range strings.Split(strings.Trim(d, "|"), "|") {
		cell := strings.TrimSpace(seg)
		if cell == "" {
			return false
		}
		if strings.HasPrefix(cell, ":") {
			cell = cell[1:]
		}
		if strings.HasSuffix(cell, ":") {
			cell = cell[:len(cell)-1]
		}
		if len(cell) == 0 || strings.Trim(cell, "-") != "" {
			return false
		}
		hasCell = true
	}
	return hasCell
}

func parseListMarker(line string) (marker string, ordered bool, contentIndent int, bodyFirst string, ok bool) {
	trimmed := strings.TrimLeft(line, " ")
	leading := len(line) - len(trimmed)
	if leading > 3 || len(trimmed) == 0 {
		return "", false, 0, "", false
	}
	if (trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '+') &&
		(len(trimmed) == 1 || trimmed[1] == ' ' || trimmed[1] == '\t') {
		if isThematicBreak(line) {
			return "", false, 0, "", false
		}
		rest := strings.TrimLeft(trimmed[1:], " \t")
		indent := leading + 2
		m := "•"
		if strings.HasPrefix(rest, "[ ] ") || rest == "[ ]" {
			m = "☐"
			rest = strings.TrimSpace(strings.TrimPrefix(rest, "[ ]"))
		} else if strings.HasPrefix(rest, "[x] ") || strings.HasPrefix(rest, "[X] ") || rest == "[x]" || rest == "[X]" {
			m = "☑"
			rest = strings.TrimSpace(rest[3:])
		}
		return m, false, indent, rest, true
	}
	digits := 0
	for digits < len(trimmed) && digits < 9 && unicode.IsDigit(rune(trimmed[digits])) {
		digits++
	}
	if digits > 0 && digits < len(trimmed) && (trimmed[digits] == '.' || trimmed[digits] == ')') {
		if digits+1 == len(trimmed) || trimmed[digits+1] == ' ' || trimmed[digits+1] == '\t' {
			m := trimmed[:digits+1]
			rest := strings.TrimLeft(trimmed[digits+1:], " \t")
			indent := leading + digits + 2
			return m, true, indent, rest, true
		}
	}
	return "", false, 0, "", false
}

func isInterruptingBlockStart(lines []string, i int) bool {
	line := lines[i]
	if _, _, ok := parseFenceOpen(line); ok {
		return true
	}
	if _, ok := parseATXHeadingLevel(line); ok {
		return true
	}
	if isThematicBreak(line) {
		return true
	}
	if isBlockquoteLine(line) {
		return true
	}
	if _, _, _, _, ok := parseListMarker(line); ok {
		return true
	}
	if i+1 < len(lines) && isTableHeaderAndDelimiter(line, lines[i+1]) {
		return true
	}
	return false
}

func parseListBlock(lines []string, startIdx int, ordered bool) (MarkdownBlock, int) {
	n := len(lines)
	i := startIdx
	var items []ListItem
	rawStart := startIdx
	rawEnd := startIdx

	for i < n {
		marker, itemOrd, indent, bodyFirst, ok := parseListMarker(lines[i])
		if !ok || itemOrd != ordered {
			break
		}
		bodyLines := []string{bodyFirst}
		i++
		rawEnd = i

		inFence := false
		var fenceChar byte
		fenceLen := 0
		if ch, fl, fOk := parseFenceOpen(bodyFirst); fOk {
			inFence = true
			fenceChar = ch
			fenceLen = fl
		}

		for i < n {
			ln := lines[i]
			if inFence {
				stripped := stripListIndent(ln, indent)
				bodyLines = append(bodyLines, stripped)
				if isFenceClose(stripped, fenceChar, fenceLen) {
					inFence = false
				}
				i++
				rawEnd = i
				continue
			}
			if strings.TrimSpace(ln) == "" {
				j := i + 1
				for j < n && strings.TrimSpace(lines[j]) == "" {
					j++
				}
				if j >= n {
					break
				}
				// Next line is indented enough to belong to this list item's body.
				if countLeadingSpaces(lines[j]) >= min(indent, 2) {
					if _, nextOrd, _, _, nextOk := parseListMarker(lines[j]); !nextOk || countLeadingSpaces(lines[j]) >= 2 || nextOrd != ordered {
						bodyLines = append(bodyLines, "")
						i++
						continue
					}
				}
				// Next line is another sibling list item of the same kind after 1 blank line.
				if j == i+1 {
					if _, nextOrd, _, _, nextOk := parseListMarker(lines[j]); nextOk && nextOrd == ordered {
						i = j
						goto nextItem
					}
				}
				break
			}
			// Check for indented nested sub-list or sub-content inside this item.
			lead := countLeadingSpaces(ln)
			if lead >= 2 {
				stripped := stripListIndent(ln, indent)
				if ch, fl, fOk := parseFenceOpen(stripped); fOk {
					inFence = true
					fenceChar = ch
					fenceLen = fl
				}
				bodyLines = append(bodyLines, stripped)
				i++
				rawEnd = i
				continue
			}
			if isInterruptingBlockStart(lines, i) {
				break
			}
			// Lazy continuation line belonging to the current list item.
			bodyLines = append(bodyLines, strings.TrimLeft(ln, " \t"))
			i++
			rawEnd = i
		}
	nextItem:
		items = append(items, ListItem{
			Marker:  marker,
			Ordered: ordered,
			Body:    strings.TrimSpace(strings.Join(bodyLines, "\n")),
		})
		if i == rawEnd && i < n && strings.TrimSpace(lines[i]) == "" {
			break
		}
	}

	return MarkdownBlock{
		Kind:    BlockList,
		Ordered: ordered,
		Raw:     strings.TrimSpace(strings.Join(lines[rawStart:rawEnd], "\n")),
		Items:   items,
	}, rawEnd
}

func countLeadingSpaces(s string) int {
	n := 0
	for _, r := range s {
		switch r {
		case ' ':
			n++
		case '\t':
			n += 4
		default:
			return n
		}
	}
	return n
}

func stripListIndent(s string, indent int) string {
	cols := 0
	idx := 0
	for idx < len(s) && cols < indent {
		switch s[idx] {
		case ' ':
			cols++
			idx++
		case '\t':
			cols += 4
			idx++
		default:
			return s[idx:]
		}
	}
	return s[idx:]
}
