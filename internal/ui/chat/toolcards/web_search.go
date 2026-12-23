package toolcards

import (
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/ui/kit"
	"kong/locales"
)

const webSearchPreviewMaxUnits = 160

type byteSpan struct {
	start, end int
}

func escapeWebSearchTitleMarkdown(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 4)
	for _, r := range s {
		switch r {
		case '\\', '*', '_', '[', ']', '`', '<':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func splitWebSearchOrderedPrefix(s string) (prefix, rest string, ok bool) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 || i+1 >= len(s) {
		return "", "", false
	}
	if (s[i] == '.' || s[i] == ')') && s[i+1] == ' ' {
		return s[:i+2], s[i+2:], true
	}
	return "", "", false
}

func webSearchURLPrefixEnd(s string) (end int, ok bool) {
	if !strings.HasPrefix(s, "https://") && !strings.HasPrefix(s, "http://") {
		return 0, false
	}
	end = strings.IndexAny(s, " \t\r\n")
	if end < 0 {
		end = len(s)
	}
	return end, end > len("http://")
}

func formatWebSearchHeaderMarkdown(trimmedLine string) (md string, isHeader bool, isOrdered bool) {
	if ordPrefix, rest, ok := splitWebSearchOrderedPrefix(trimmedLine); ok {
		if urlEnd, okURL := webSearchURLPrefixEnd(rest); okURL {
			return ordPrefix + "<" + rest[:urlEnd] + ">" + rest[urlEnd:], true, true
		}
	}
	if urlEnd, okURL := webSearchURLPrefixEnd(trimmedLine); okURL {
		return "<" + trimmedLine[:urlEnd] + ">" + trimmedLine[urlEnd:], true, false
	}
	sepIdx := strings.LastIndex(trimmedLine, " — https://")
	if httpIdx := strings.LastIndex(trimmedLine, " — http://"); httpIdx > sepIdx {
		sepIdx = httpIdx
	}
	if sepIdx > 0 {
		rawTitle := strings.TrimSpace(trimmedLine[:sepIdx])
		rawURLRest := trimmedLine[sepIdx+len(" — "):]
		if urlEnd, okURL := webSearchURLPrefixEnd(rawURLRest); okURL && rawTitle != "" {
			return "**" + escapeWebSearchTitleMarkdown(rawTitle) + "** — <" + rawURLRest[:urlEnd] + ">" + rawURLRest[urlEnd:], true, false
		}
	}
	return "", false, false
}

func runeDisplayUnits(r rune) int {
	if r >= 0x1100 {
		return 2
	}
	return 1
}

func collectWebSearchProtectedSpans(s string) []byteSpan {
	var spans []byteSpan
	for i := 0; i < len(s); {
		switch {
		case s[i] == '`':
			closeIdx := strings.IndexByte(s[i+1:], '`')
			if closeIdx >= 0 {
				spans = append(spans, byteSpan{i, i + 1 + closeIdx + 1})
				i += 1 + closeIdx + 1
				continue
			}
		case s[i] == '[':
			mid := strings.Index(s[i:], "](")
			if mid > 0 {
				endRel := strings.IndexByte(s[i+mid+2:], ')')
				if endRel >= 0 {
					end := i + mid + 2 + endRel + 1
					spans = append(spans, byteSpan{i, end})
					i = end
					continue
				}
			}
		case strings.HasPrefix(s[i:], "https://") || strings.HasPrefix(s[i:], "http://"):
			end := i
			for end < len(s) && s[end] != ' ' && s[end] != '\t' && s[end] != ')' && s[end] != '>' {
				end++
			}
			spans = append(spans, byteSpan{i, end})
			i = end
			continue
		}
		_, sz := utf8.DecodeRuneInString(s[i:])
		if sz <= 0 {
			sz = 1
		}
		i += sz
	}
	return spans
}

func clampWebSearchPreviewLine(line string, maxUnits int) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return line, false
	}
	if _, ok, _ := formatWebSearchHeaderMarkdown(trimmed); ok {
		return line, false
	}
	totalUnits := 0
	cutByte := -1
	for idx, r := range line {
		totalUnits += runeDisplayUnits(r)
		if cutByte < 0 && totalUnits > maxUnits {
			cutByte = idx
		}
	}
	if totalUnits <= maxUnits || cutByte <= 0 {
		return line, false
	}
	for _, sp := range collectWebSearchProtectedSpans(line) {
		if sp.start < cutByte && sp.end > cutByte {
			if sp.start >= len(line)/3 && sp.start > 16 {
				cutByte = sp.start
			} else {
				cutByte = sp.end
			}
			break
		}
	}
	prefix := strings.TrimRight(line[:cutByte], " \t.,;:，。；：\\")
	if prefix == "" {
		return line, false
	}
	return prefix + "…", true
}

func atxHeadingMarkerLen(s string) int {
	n := 0
	for n < 6 && n < len(s) && s[n] == '#' {
		n++
	}
	if n > 0 && n < len(s) && s[n] == ' ' {
		return n + 1
	}
	return 0
}

func isMarkdownListStart(s string) bool {
	if strings.HasPrefix(s, "- ") || strings.HasPrefix(s, "* ") || strings.HasPrefix(s, "+ ") {
		return true
	}
	_, _, ok := splitWebSearchOrderedPrefix(s)
	return ok
}

func matchEllipsisSeparator(s string, pos int) (sepLen int, ok bool) {
	if pos > 0 && s[pos-1] != ' ' {
		return 0, false
	}
	switch {
	case strings.HasPrefix(s[pos:], "..."):
		sepLen = 3
	case strings.HasPrefix(s[pos:], "…"):
		sepLen = len("…")
	default:
		return 0, false
	}
	after := pos + sepLen
	if after >= len(s) || (s[after] != ' ' && !isSnippetBlockMarkerAt(s, after)) {
		return 0, false
	}
	for after < len(s) && s[after] == ' ' {
		after++
	}
	return after - pos, true
}

func isSnippetBlockMarkerAt(s string, pos int) bool {
	if pos >= len(s) {
		return false
	}
	sub := s[pos:]
	return atxHeadingMarkerLen(sub) > 0 ||
		strings.HasPrefix(sub, "> ") ||
		strings.HasPrefix(sub, "●") ||
		strings.HasPrefix(sub, "•")
}

func rewriteLeadingBulletRune(s string) string {
	for _, b := range []string{"●", "•"} {
		if strings.HasPrefix(s, b) {
			rest := strings.TrimLeft(s[len(b):], " \t")
			if rest != "" {
				return "- " + rest
			}
		}
	}
	return s
}

func expandWebSearchSnippetBlocks(raw string) []string {
	cur := rewriteLeadingBulletRune(strings.TrimSpace(raw))
	if cur == "" {
		return nil
	}
	var out []string
	for cur != "" {
		requireMarker := atxHeadingMarkerLen(cur) == 0
		splitAt, afterAt, inCode := -1, -1, false
		for i := 0; i < len(cur); {
			if cur[i] == '`' {
				inCode = !inCode
				i++
				continue
			}
			if !inCode && i > 0 && (cur[i] == '.' || strings.HasPrefix(cur[i:], "…")) {
				if sepLen, ok := matchEllipsisSeparator(cur, i); ok && (!requireMarker || isSnippetBlockMarkerAt(cur, i+sepLen)) {
					splitAt = i
					afterAt = i + sepLen
					break
				}
			}
			_, sz := utf8.DecodeRuneInString(cur[i:])
			if sz <= 0 {
				sz = 1
			}
			i += sz
		}
		if splitAt > 0 {
			head := strings.TrimRight(cur[:splitAt], " \t")
			rest := strings.TrimLeft(cur[afterAt:], " \t")
			if head != "" {
				out = append(out, head)
			}
			cur = rewriteLeadingBulletRune(rest)
			continue
		}
		out = append(out, cur)
		break
	}
	return out
}

// FormatWebSearchMarkdown formats raw web search lines into readable markdown.
func FormatWebSearchMarkdown(lines []string) string {
	type wsKind int
	const (
		wsKindNone wsKind = iota
		wsKindHeader
		wsKindOrderedHeader
		wsKindProse
		wsKindList
		wsKindBlock
		wsKindFence
	)
	type wsChunk struct {
		kind wsKind
		text string
	}

	var chunks []wsChunk
	inFence := false
	fenceTok := ""

	pushChunk := func(k wsKind, text string) {
		if text == "" {
			return
		}
		n := len(chunks)
		if n > 0 {
			last := &chunks[n-1]
			switch {
			case k == wsKindFence && last.kind == wsKindFence:
				last.text += "\n" + text
				return
			case k == wsKindProse && (last.kind == wsKindHeader || last.kind == wsKindProse):
				last.text += "  \n" + text
				last.kind = wsKindProse
				return
			case k == wsKindProse && last.kind == wsKindOrderedHeader:
				last.text += "  \n   " + text
				return
			case k == wsKindList && last.kind == wsKindList:
				last.text += "\n" + text
				return
			case k == wsKindOrderedHeader && last.kind == wsKindOrderedHeader:
				last.text += "\n" + text
				return
			}
		}
		chunks = append(chunks, wsChunk{kind: k, text: text})
	}

	for _, rawLine := range lines {
		indented := strings.HasPrefix(rawLine, "  ") || strings.HasPrefix(rawLine, "\t")
		if !indented {
			if inFence {
				inFence = false
				fenceTok = ""
			}
			trimmed := strings.TrimSpace(rawLine)
			if trimmed == "" {
				continue
			}
			if hdr, ok, ord := formatWebSearchHeaderMarkdown(trimmed); ok {
				if ord {
					pushChunk(wsKindOrderedHeader, hdr)
				} else {
					pushChunk(wsKindHeader, hdr)
				}
				continue
			}
		}

		content := rawLine
		if strings.HasPrefix(content, "  ") {
			content = content[2:]
		} else if strings.HasPrefix(content, "\t") {
			content = content[1:]
		}
		if strings.TrimSpace(content) == "" {
			continue
		}

		if inFence {
			trimmed := strings.TrimSpace(content)
			if strings.HasPrefix(trimmed, fenceTok) {
				pushChunk(wsKindFence, trimmed)
				inFence = false
				fenceTok = ""
			} else {
				pushChunk(wsKindFence, content)
			}
			continue
		}

		trimmedContent := strings.TrimSpace(content)
		if strings.HasPrefix(trimmedContent, "```") || strings.HasPrefix(trimmedContent, "~~~") {
			fenceTok = trimmedContent[:3]
			inFence = true
			pushChunk(wsKindFence, trimmedContent)
			continue
		}

		for _, sub := range expandWebSearchSnippetBlocks(content) {
			switch {
			case atxHeadingMarkerLen(sub) > 0 || strings.HasPrefix(sub, "> ") || sub == ">":
				pushChunk(wsKindBlock, sub)
			case isMarkdownListStart(sub):
				pushChunk(wsKindList, sub)
			default:
				pushChunk(wsKindProse, sub)
			}
		}
	}

	if inFence && len(chunks) > 0 && chunks[len(chunks)-1].kind == wsKindFence {
		chunks[len(chunks)-1].text += "\n" + fenceTok
	}

	parts := make([]string, len(chunks))
	for i := range chunks {
		parts[i] = chunks[i].text
	}
	return strings.Join(parts, "\n\n")
}

// MarkdownPreviewSlice joins the first headEnd lines and closes any unclosed code fence.
func MarkdownPreviewSlice(lines []string, headEnd int) string {
	if headEnd <= 0 || len(lines) == 0 {
		return ""
	}
	if headEnd > len(lines) {
		headEnd = len(lines)
	}
	inFence := false
	fenceTok := ""
	for i := 0; i < headEnd; i++ {
		tr := strings.TrimSpace(lines[i])
		if !inFence {
			if strings.HasPrefix(tr, "```") {
				inFence, fenceTok = true, "```"
			} else if strings.HasPrefix(tr, "~~~") {
				inFence, fenceTok = true, "~~~"
			}
		} else if strings.HasPrefix(tr, fenceTok) {
			inFence, fenceTok = false, ""
		}
	}
	src := strings.Join(lines[:headEnd], "\n")
	if inFence && fenceTok != "" {
		src += "\n" + fenceTok
	}
	return src
}

// LooksLikeMarkdown reports whether raw text contains Markdown structure markers.
func LooksLikeMarkdown(raw string) bool {
	trimmedAll := strings.TrimSpace(raw)
	if trimmedAll == "" {
		return false
	}
	norm := strings.ReplaceAll(strings.ReplaceAll(trimmedAll, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(norm, "\n")
	hasPipeHeader := false
	for _, rawLine := range lines {
		tr := strings.TrimSpace(rawLine)
		if tr == "" {
			continue
		}
		if atxHeadingMarkerLen(tr) > 0 ||
			strings.HasPrefix(tr, "```") ||
			strings.HasPrefix(tr, "~~~") ||
			strings.HasPrefix(tr, "> ") ||
			strings.HasPrefix(tr, "- ") ||
			strings.HasPrefix(tr, "* ") ||
			strings.HasPrefix(tr, "+ ") {
			return true
		}
		if _, _, ok := splitWebSearchOrderedPrefix(tr); ok {
			return true
		}
		if strings.HasPrefix(tr, "|") && strings.HasSuffix(tr, "|") {
			if hasPipeHeader && (strings.Contains(tr, "---") || strings.Contains(tr, ":--")) {
				return true
			}
			hasPipeHeader = true
		} else {
			hasPipeHeader = false
		}
		if strings.Contains(tr, "https://") || strings.Contains(tr, "http://") {
			return true
		}
		if mid := strings.Index(tr, "]("); mid > 0 && strings.LastIndexByte(tr[:mid], '[') >= 0 && strings.IndexByte(tr[mid+2:], ')') > 0 {
			return true
		}
		if idx := strings.Index(tr, "**"); idx >= 0 {
			if rest := tr[idx+2:]; strings.Contains(rest, "**") {
				innerEnd := strings.Index(rest, "**")
				if innerEnd > 0 && strings.TrimSpace(rest[:innerEnd]) != "" {
					return true
				}
			}
		}
		if idx := strings.IndexByte(tr, '`'); idx >= 0 {
			if closeIdx := strings.IndexByte(tr[idx+1:], '`'); closeIdx > 0 {
				return true
			}
		}
	}
	return false
}

func (ctrl *Controller) prepareWebSearchCard(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, ct kit.CardPalette, tx locales.Messages,
	cardMdOpts *markdown.Options, item *Item,
) CardPrep {
	query := kit.FirstNonEmptyString(item.Query, tx.AgentToolWebSearchDefault())
	outLines := kit.SplitLines(item.Output)
	win := ComputeLineWindow(len(outLines), 5, 0, 1)
	queryClamped := CommandClamped(query)

	previewClamped := false
	for i := 0; i < win.HeadEnd; i++ {
		if _, clamped := clampWebSearchPreviewLine(outLines[i], webSearchPreviewMaxUnits); clamped {
			previewClamped = true
			break
		}
	}
	hasMore := win.HiddenCount > 0 || queryClamped || previewClamped

	var actions []CardAction
	if copyAct, ok := ToolCopyAction("ws-"+item.ID, tx.AgentCopyOutput(), kit.FirstNonEmptyString(strings.TrimRight(item.Output, "\r\n"), query)); ok {
		actions = append(actions, copyAct)
	}

	if len(outLines) == 0 && !queryClamped {
		return CardPrep{Actions: actions}
	}

	renderBody := func(fullView bool) {
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		ui.Column(c).FillWidth().Gap(0).MinWidth(0).Children(func() {
			if queryClamped && (fullView || len(outLines) == 0) {
				qBox := ui.Box(c.Key("ws-query-"+item.ID)).Padding(7, rPad, 7, 9).FillWidth().MinWidth(0)
				if len(outLines) > 0 {
					qBox.Background(ct.SubHeaderBg)
				}
				qBox.Children(func() {
					ui.Text(c, query).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).FillWidth().MinWidth(0)
				})
				if len(outLines) > 0 {
					ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
				}
			}
			if len(outLines) == 0 {
				return
			}
			w := win
			if fullView {
				w = ComputeLineWindow(len(outLines), FullMaxHeadLines, FullMaxTailLines, 0)
			}
			shown := make([]string, w.HeadEnd)
			for i := 0; i < w.HeadEnd; i++ {
				line := outLines[i]
				if !fullView {
					line, _ = clampWebSearchPreviewLine(line, webSearchPreviewMaxUnits)
				}
				shown[i] = line
			}
			mdSrc := FormatWebSearchMarkdown(shown)
			ui.Column(c.Key("ws-md-"+item.ID)).Padding(7, rPad, 7, 9).Gap(2.5).FillWidth().MinWidth(0).Children(func() {
				if mdSrc != "" {
					RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
						Source: mdSrc,
						Opts:   cardMdOpts,
					})
				}
				if w.HiddenCount > 0 {
					ui.Text(c, "…").FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine()
				}
			})
		})
	}
	return CardPrep{
		HasMore:     hasMore,
		HiddenLines: win.HiddenCount,
		Actions:     actions,
		RenderBody:  renderBody,
	}
}
