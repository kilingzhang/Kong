package explorer

import (
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
)

const (
	// Keep small and medium Markdown documents (< 48 KB and <= 64 chunks) in a
	// single retained markdown.View so MyGo keeps its CoreText text.Layout and
	// layout caches hot during scrolling without re-shaping chunks at overscan
	// boundaries; virtualize truly large documents above these thresholds so
	// huge specs/logs never stall initial open, build, layout, or AX sync.
	mdVirtualMinBytes          = 48 * 1024
	mdVirtualMinTopBlocks      = 64
	mdVirtualMaxListChunkItems = 4
	mdVirtualMergeMaxBytes     = 320
	mdVirtualMergeMaxLines     = 6
	mdVirtualMinOverscanDIP    = 520
	mdCodeLinkCacheMaxEntries  = 4096
)

type filePreviewCodeLinkEntry struct {
	url string
	ok  bool
}

type mdVirtualLayoutKey struct {
	widthBucket int
	fontSize    float32
	lineHeight  float32
	compact     bool
}

type mdVirtualChunk struct {
	text         string
	hasMedia     bool
	isCode       bool
	isMermaid    bool
	isTable      bool
	headingLevel int
	headingSlugs []string
	topGapEm     float32
	estLines     int
	estChars     int
}

type mdVirtualDoc struct {
	source     string
	normalized string
	hasMedia   bool
	virtualize bool
	chunks     []mdVirtualChunk

	layoutKey        mdVirtualLayoutKey
	heights          []float32
	measured         []bool
	handles          []ui.Handle
	mountedFirst     int
	mountedLast      int
	viewportHandle   ui.Handle
	lastViewportH    float32
	appliedAnchor    string
	appliedAnchorVer uint64
}

func (v *mdVirtualDoc) reset() {
	if v == nil {
		return
	}
	v.source = ""
	v.normalized = ""
	v.hasMedia = false
	v.virtualize = false
	v.chunks = nil
	v.layoutKey = mdVirtualLayoutKey{}
	v.heights = nil
	v.measured = nil
	v.handles = nil
	v.mountedFirst = 0
	v.mountedLast = 0
	v.appliedAnchor = ""
	v.appliedAnchorVer = 0
}

func (v *mdVirtualDoc) ensure(rawBody string) {
	if v.source == rawBody && v.normalized != "" {
		return
	}
	v.source = rawBody
	v.normalized = workbench.NormalizeMarkdownText(rawBody)
	v.hasMedia = chunkNeedsMediaBlock(v.normalized)
	v.chunks = nil
	v.heights = nil
	v.measured = nil
	v.handles = nil
	v.layoutKey = mdVirtualLayoutKey{}
	v.appliedAnchor = ""
	v.appliedAnchorVer = 0
	v.virtualize = false

	src := v.normalized
	if strings.TrimSpace(src) == "" {
		return
	}
	doc := parser.New(parser.Default)
	doc.Set(src)

	topBlocks := make([]int, 0, 32)
	hasFootnotes := false
	for i := 1; i < doc.Len(); i = doc.Block(i).Next {
		b := doc.Block(i)
		if b.Kind == parser.FootnoteDefinition {
			hasFootnotes = true
			break
		}
		if b.Kind == parser.Paragraph && doc.LineCount(i) == 0 {
			continue
		}
		topBlocks = append(topBlocks, i)
	}
	if hasFootnotes {
		return
	}

	// Count effective split units (accounting for large lists) before deciding
	// whether virtualization is worthwhile.
	refDefs := extractMarkdownLinkRefDefs(src, doc, topBlocks)
	chunks := buildMarkdownVirtualChunks(src, doc, topBlocks, refDefs)
	if len(chunks) <= mdVirtualMinTopBlocks && len(src) < mdVirtualMinBytes {
		return
	}
	v.chunks = chunks
	v.virtualize = true
	v.heights = make([]float32, len(chunks))
	v.measured = make([]bool, len(chunks))
	v.handles = make([]ui.Handle, len(chunks))
}

func extractMarkdownLinkRefDefs(src string, doc *parser.Document, topBlocks []int) string {
	if !strings.Contains(src, "]:") {
		return ""
	}
	var defs []string
	collectGap := func(start, end int) {
		if start >= end || start < 0 || end > len(src) {
			return
		}
		seg := src[start:end]
		if !strings.Contains(seg, "]:") {
			return
		}
		for _, line := range strings.Split(seg, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "[") && strings.Contains(trimmed, "]:") {
				defs = append(defs, trimmed)
			}
		}
	}
	prevEnd := 0
	for _, idx := range topBlocks {
		b := doc.Block(idx)
		if b.Start > prevEnd {
			collectGap(prevEnd, b.Start)
		}
		if b.End > prevEnd {
			prevEnd = b.End
		}
	}
	if prevEnd < len(src) {
		collectGap(prevEnd, len(src))
	}
	return strings.Join(defs, "\n")
}

func chunkNeedsMediaBlock(text string) bool {
	if strings.Contains(text, "](") {
		return true
	}
	if strings.IndexByte(text, '<') >= 0 {
		lower := strings.ToLower(text)
		if strings.Contains(lower, "<video") || strings.Contains(lower, "<audio") || strings.Contains(lower, "<img") || strings.Contains(lower, "<source") {
			return true
		}
	}
	return false
}

func headingTopGapEm(level int) float32 {
	switch level {
	case 1:
		return 1.35
	case 2:
		return 1.20
	case 3:
		return 1.05
	default:
		return 0.90
	}
}

type mdVirtualChunkOpts struct {
	text         string
	refDefs      string
	topGapEm     float32
	isCode       bool
	isMermaid    bool
	isTable      bool
	headingLevel int
	slugs        []string
}

func makeVirtualChunk(o mdVirtualChunkOpts) mdVirtualChunk {
	trimmed := strings.TrimRight(o.text, "\r\n")
	full := trimmed
	if o.refDefs != "" && strings.Contains(trimmed, "[") {
		full = trimmed + "\n\n" + o.refDefs
	}
	lines := strings.Count(trimmed, "\n") + 1
	return mdVirtualChunk{
		text:         full,
		hasMedia:     chunkNeedsMediaBlock(trimmed),
		isCode:       o.isCode,
		isMermaid:    o.isMermaid,
		isTable:      o.isTable,
		headingLevel: o.headingLevel,
		headingSlugs: o.slugs,
		topGapEm:     o.topGapEm,
		estLines:     lines,
		estChars:     len(trimmed),
	}
}

func rewriteOrderedListChunkStart(slice string, startNum int) string {
	// Skip up to 3 leading spaces.
	i := 0
	for i < len(slice) && i < 3 && slice[i] == ' ' {
		i++
	}
	numStart := i
	for i < len(slice) && slice[i] >= '0' && slice[i] <= '9' {
		i++
	}
	if i == numStart || i >= len(slice) || (slice[i] != '.' && slice[i] != ')') {
		return slice
	}
	want := strconv.Itoa(startNum)
	if slice[numStart:i] == want {
		return slice
	}
	return slice[:numStart] + want + slice[i:]
}

func buildMarkdownVirtualChunks(src string, doc *parser.Document, topBlocks []int, refDefs string) []mdVirtualChunk {
	chunks := make([]mdVirtualChunk, 0, len(topBlocks))

	var pendingStart, pendingEnd int
	var pendingOpen bool
	var pendingGap float32
	var pendingHeading int
	var pendingSlugs []string

	flushPending := func() {
		if !pendingOpen {
			return
		}
		if pendingStart >= 0 && pendingEnd > pendingStart && pendingEnd <= len(src) {
			chunks = append(chunks, makeVirtualChunk(mdVirtualChunkOpts{
				text:         src[pendingStart:pendingEnd],
				refDefs:      refDefs,
				topGapEm:     pendingGap,
				headingLevel: pendingHeading,
				slugs:        pendingSlugs,
			}))
		}
		pendingOpen = false
		pendingStart, pendingEnd = 0, 0
		pendingGap = 0
		pendingHeading = 0
		pendingSlugs = nil
	}

	prevHeading := 0
	firstBlock := true
	blockTopGap := func(b *parser.Block) float32 {
		if firstBlock {
			return 0
		}
		gap := float32(0.75)
		if prevHeading > 0 {
			gap = 0.45
		}
		if b.Kind == parser.Heading {
			gap = max(gap, headingTopGapEm(b.Level))
		}
		return gap
	}

	for _, idx := range topBlocks {
		b := doc.Block(idx)
		if b.Start < 0 || b.End <= b.Start || b.End > len(src) {
			continue
		}
		gap := blockTopGap(b)

		// Split large top-level lists into bounded sub-chunks so even a 500-item
		// list virtualizes smoothly.
		if b.Kind == parser.List {
			var items []int
			for itemIdx := idx + 1; itemIdx < b.Next; itemIdx = doc.Block(itemIdx).Next {
				if doc.Block(itemIdx).Kind == parser.Item {
					items = append(items, itemIdx)
				}
			}
			if len(items) > mdVirtualMaxListChunkItems {
				flushPending()
				subGap := float32(0.30)
				if !b.Tight {
					subGap = 0.70
				}
				for k := 0; k < len(items); k += mdVirtualMaxListChunkItems {
					endK := min(k+mdVirtualMaxListChunkItems, len(items))
					s0 := doc.Block(items[k]).Start
					s1 := doc.Block(items[endK-1]).End
					if s0 < 0 || s1 <= s0 || s1 > len(src) {
						continue
					}
					part := src[s0:s1]
					if b.Ordered && k > 0 {
						part = rewriteOrderedListChunkStart(part, b.Number+k)
					}
					g := gap
					if k > 0 {
						g = subGap
					}
					chunks = append(chunks, makeVirtualChunk(mdVirtualChunkOpts{text: part, refDefs: refDefs, topGapEm: g}))
				}
				firstBlock = false
				prevHeading = 0
				continue
			}
		}

		// Heavy/isolated block types always get their own chunk.
		if b.Kind == parser.CodeBlock || b.Kind == parser.Table || b.Kind == parser.List || b.Kind == parser.MathBlock {
			flushPending()
			isCode := b.Kind == parser.CodeBlock
			isMermaid := isCode && strings.EqualFold(strings.TrimSpace(b.Language()), "mermaid")
			isTable := b.Kind == parser.Table
			chunks = append(chunks, makeVirtualChunk(mdVirtualChunkOpts{
				text: src[b.Start:b.End], refDefs: refDefs, topGapEm: gap,
				isCode: isCode, isMermaid: isMermaid, isTable: isTable,
			}))
			firstBlock = false
			prevHeading = 0
			continue
		}

		// Headings start a new chunk so anchor scrolling lands cleanly on the
		// heading's top edge.
		if b.Kind == parser.Heading {
			flushPending()
			slug := markdown.Slug(parser.PlainText(doc.Inlines(idx)))
			var slugs []string
			if slug != "" {
				slugs = []string{slug}
			}
			pendingOpen = true
			pendingStart, pendingEnd = b.Start, b.End
			pendingGap = gap
			pendingHeading = b.Level
			pendingSlugs = slugs
			firstBlock = false
			prevHeading = b.Level
			continue
		}

		// Merge small consecutive prose blocks (paragraphs, quotes, rules) into
		// balanced chunks up to ~520 bytes / ~10 lines.
		if pendingOpen {
			mergedLen := b.End - pendingStart
			mergedLines := strings.Count(src[pendingStart:b.End], "\n") + 1
			if mergedLen <= mdVirtualMergeMaxBytes && mergedLines <= mdVirtualMergeMaxLines {
				pendingEnd = b.End
				firstBlock = false
				prevHeading = 0
				continue
			}
			flushPending()
		}

		pendingOpen = true
		pendingStart, pendingEnd = b.Start, b.End
		pendingGap = gap
		pendingHeading = 0
		pendingSlugs = nil
		firstBlock = false
		prevHeading = 0
	}
	flushPending()
	return chunks
}

func (ch *mdVirtualChunk) estimateHeight(contentW, fontSize, lineHeight float32) float32 {
	if contentW < 160 {
		contentW = 480
	}
	if fontSize <= 0 {
		fontSize = 14
	}
	if lineHeight <= 0 {
		lineHeight = 1.6
	}
	lineH := fontSize * lineHeight
	if ch.isMermaid {
		return 320
	}
	if ch.isCode {
		return max(56, float32(ch.estLines)*fontSize*1.45+38)
	}
	if ch.isTable {
		return max(72, float32(ch.estLines)*lineH*1.2+28)
	}
	// Estimate wrapped lines conservatively for mixed CJK/ASCII prose.
	charsPerLine := max(float32(18), contentW/(fontSize*0.72))
	wrappedLines := float32(ch.estChars) / charsPerLine
	lines := max(float32(ch.estLines), wrappedLines)
	h := lines * lineH
	if ch.headingLevel > 0 {
		h += fontSize * 0.55
	}
	return max(lineH, float32(math.Round(float64(h))))
}

func (v *mdVirtualDoc) syncLayoutKey(contentW, fontSize, lineHeight float32, compact bool) {
	bucket := int(math.Round(float64(contentW)/8.0)) * 8
	if bucket < 120 {
		bucket = 120
	}
	key := mdVirtualLayoutKey{
		widthBucket: bucket,
		fontSize:    fontSize,
		lineHeight:  lineHeight,
		compact:     compact,
	}
	if v.layoutKey == key && len(v.heights) == len(v.chunks) {
		return
	}
	v.layoutKey = key
	if len(v.heights) != len(v.chunks) {
		v.heights = make([]float32, len(v.chunks))
		v.measured = make([]bool, len(v.chunks))
		v.handles = make([]ui.Handle, len(v.chunks))
	} else {
		clear(v.measured)
	}
	for i := range v.chunks {
		v.heights[i] = v.chunks[i].estimateHeight(float32(bucket), fontSize, lineHeight)
	}
}

func (v *mdVirtualDoc) chunkGapPx(i int, fontSize float32) float32 {
	if i <= 0 || i >= len(v.chunks) {
		return 0
	}
	return v.chunks[i].topGapEm * fontSize
}

func (v *mdVirtualDoc) findAnchorChunk(anchor string) int {
	slug := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(anchor), "#"))
	if slug == "" {
		return -1
	}
	for i := range v.chunks {
		for _, s := range v.chunks[i].headingSlugs {
			if s == slug {
				return i
			}
		}
	}
	return -1
}

type filePreviewViewArgs struct {
	t       *ui.Theme
	p       kit.Palette
	tx      locales.Messages
	blockID string
	fp      *filePreviewPane
	paneW   float32
}

func (v *mdVirtualDoc) applyAnchorScroll(c *ui.Context, fp *filePreviewPane, fontSize float32, instant bool) {
	if fp.mdView.mdAnchor == "" || (fp.mdView.mdAnchor == v.appliedAnchor && fp.mdView.mdAnchorVer == v.appliedAnchorVer) {
		return
	}
	v.appliedAnchor = fp.mdView.mdAnchor
	v.appliedAnchorVer = fp.mdView.mdAnchorVer
	targetIdx := v.findAnchorChunk(fp.mdView.mdAnchor)
	if targetIdx < 0 {
		return
	}
	y := float32(18)
	for i := 0; i < targetIdx; i++ {
		y += v.chunkGapPx(i, fontSize) + v.heights[i]
	}
	y += v.chunkGapPx(targetIdx, fontSize)
	if instant {
		fp.mdView.mdScroll.Y = max(0, y-12)
		return
	}
	fp.mdView.mdScroll.ScrollTo(0, max(0, y-12), ui.Smooth)
}

func (v *mdVirtualDoc) measureMountedAnchorDelta(c *ui.Context, scrollY, fontSize float32) float32 {
	if v.mountedLast <= v.mountedFirst || v.mountedFirst < 0 || v.mountedLast > len(v.chunks) {
		return 0
	}
	cursorY := float32(18)
	for i := 0; i < v.mountedFirst; i++ {
		cursorY += v.chunkGapPx(i, fontSize) + v.heights[i]
	}
	var anchorDelta float32
	for i := v.mountedFirst; i < v.mountedLast; i++ {
		cursorY += v.chunkGapPx(i, fontSize)
		if b := v.handles[i].Bounds(c); b.H > 0 {
			oldH := v.heights[i]
			if math.Abs(float64(b.H-oldH)) > 0.5 {
				if cursorY+oldH <= scrollY {
					anchorDelta += b.H - oldH
				}
				v.heights[i] = float32(math.Round(float64(b.H)))
			}
			v.measured[i] = true
		}
		cursorY += v.heights[i]
	}
	return anchorDelta
}

func (v *mdVirtualDoc) computeVisibleRange(scrollY, viewH, fontSize float32) (first, last int, topPad, botPad float32) {
	overscan := max(float32(mdVirtualMinOverscanDIP), viewH*0.75)
	bandTop := scrollY - overscan
	bandBot := scrollY + viewH + overscan

	first, last = len(v.chunks), len(v.chunks)
	y := float32(18)
	for i := range v.chunks {
		gap := v.chunkGapPx(i, fontSize)
		h := v.heights[i]
		chunkTop := y + gap
		chunkBot := chunkTop + h
		if first == len(v.chunks) && chunkBot >= bandTop {
			first = i
			if i > 0 {
				topPad = y - 18
			}
		}
		if first < len(v.chunks) && chunkTop <= bandBot {
			last = i + 1
		}
		y = chunkBot
	}
	if first >= len(v.chunks) {
		first = max(0, len(v.chunks)-1)
		last = len(v.chunks)
		topPad = 0
		for i := 0; i < first; i++ {
			topPad += v.chunkGapPx(i, fontSize) + v.heights[i]
		}
	}
	if last < first {
		last = first
	}
	for i := last; i < len(v.chunks); i++ {
		botPad += v.chunkGapPx(i, fontSize) + v.heights[i]
	}
	return first, last, topPad, botPad
}

func (ex *Controller) renderFilePreviewMarkdownBody(c *ui.Context, args filePreviewViewArgs) {
	t, p, tx, blockID, fp, paneW := args.t, args.p, args.tx, args.blockID, args.fp, args.paneW
	mdPadX := float32(22)
	if ex.host.IsCompactViewport() {
		mdPadX = 14
	}
	maxColW := ex.host.FilePreviewMarkdownMaxWidth(paneW)
	rawBody := fp.markdownPreviewText()
	fp.mdView.mdVirtual.ensure(rawBody)

	scrollWrap := ui.Box(c.Key("fp-md-wrap-" + blockID)).Grow(1).MinHeight(0).MinWidth(0).Bind(&fp.mdView.mdVirtual.viewportHandle)
	if b := fp.mdView.mdVirtual.viewportHandle.Bounds(c); b.H > 0 {
		fp.mdView.mdVirtual.lastViewportH = b.H
	}
	viewH := fp.mdView.mdVirtual.lastViewportH
	if viewH <= 0 {
		viewH = 840
	}
	contentW := maxColW
	if vpW := fp.mdView.mdVirtual.viewportHandle.Bounds(c).W; vpW > 0 {
		contentW = min(maxColW, max(float32(160), vpW-2*mdPadX))
	} else if paneW > 0 {
		contentW = min(maxColW, max(float32(160), paneW-2*mdPadX))
	}

	type mdPreviewResizeFreeze struct {
		colHandle      ui.Handle
		frozen         bool
		frozenColW     float32
		frozenMaxColW  float32
		frozenContentW float32
	}
	rf := ui.Local(scrollWrap, "fp-md-resize-freeze", func() mdPreviewResizeFreeze {
		return mdPreviewResizeFreeze{}
	})
	if kit.WorkspaceResizeMoving(c) {
		if !rf.frozen {
			if curColW := rf.colHandle.Bounds(c).W; curColW > 1 {
				rf.frozen = true
				rf.frozenColW = curColW
				rf.frozenMaxColW = maxColW
				rf.frozenContentW = contentW
			}
		}
	} else {
		rf.frozen = false
	}

	effContentW := contentW
	rowJustify := ui.Center
	effMaxColW := maxColW
	if rf.frozen && rf.frozenColW > 1 {
		effContentW = rf.frozenContentW
		effMaxColW = rf.frozenMaxColW
		vpW := fp.mdView.mdVirtual.viewportHandle.Bounds(c).W
		if vpW <= 0 {
			vpW = paneW
		}
		availColW := max(float32(0), vpW-2*mdPadX)
		if rf.frozenColW < effMaxColW-0.5 || availColW < rf.frozenColW-0.5 {
			rowJustify = ui.Start
		}
	}
	buildMdCol := func() ui.Element {
		if rf.frozen && rf.frozenColW > 1 {
			return ui.Column(c.Key("fp-md-col-" + blockID)).Bind(&rf.colHandle).Width(rf.frozenColW).Shrink(0).Gap(18)
		}
		return ui.Column(c.Key("fp-md-col-" + blockID)).Bind(&rf.colHandle).Grow(1).MaxWidth(effMaxColW).MinWidth(0).Gap(18)
	}

	if !fp.mdView.mdVirtual.virtualize {
		mdOpts := fp.markdownViewOptionsFor(c, t, ex, blockID, fp.mdView.mdVirtual.hasMedia, false)
		scrollWrap.Children(func() {
			ui.Scroll(c.Key("fp-md-scroll-" + blockID)).Fill().TrackScroll(&fp.mdView.mdScroll).Children(func() {
				ui.Row(c).FillWidth().Justify(rowJustify).Padding(18, mdPadX, 24, mdPadX).Children(func() {
					buildMdCol().Children(func() {
						if fp.frontMatter != nil {
							ex.renderMarkdownFrontMatterCard(c, p, tx, blockID, fp, fp.frontMatter)
						}
						if fp.agentContext != nil {
							ex.renderAgentContextCard(c, p, tx, blockID, fp, fp.agentContext)
						}
						if fp.mdView.mdVirtual.normalized != "" {
							doc := workbench.RenderNormalizedMarkdown(c, fp.mdView.mdVirtual.normalized, mdOpts, false)
							ex.host.AttachPanelSelectable(c, previewHostBlockID(blockID), ex.selectionSource(blockID, "file"), doc)
						}
					})
				})
			})
		})
		return
	}

	fontSize := ex.host.ContentFontSize()
	lineHeight := ex.host.ProseLineHeight()
	v := &fp.mdView.mdVirtual
	v.syncLayoutKey(effContentW, fontSize, lineHeight, ex.host.IsCompactViewport())
	v.applyAnchorScroll(c, fp, fontSize, ex.host.MotionDisabled(c) || c.Preferences().ReduceMotion)

	// Measure only chunks mounted on the previous frame and apply gentle scroll
	// anchoring only when not actively scrolling so TrackScroll momentum is
	// never disturbed.
	scrollY := max(float32(0), fp.mdView.mdScroll.Y)
	if anchorDelta := v.measureMountedAnchorDelta(c, scrollY, fontSize); anchorDelta != 0 && !fp.mdView.mdScroll.Active() && !fp.mdView.mdScroll.Scrolling() {
		fp.mdView.mdScroll.Y = max(0, fp.mdView.mdScroll.Y+anchorDelta)
		scrollY = fp.mdView.mdScroll.Y
	}

	first, last, topPad, botPad := v.computeVisibleRange(scrollY, viewH, fontSize)
	v.mountedFirst, v.mountedLast = first, last

	optsPlain := fp.markdownViewOptionsFor(c, t, ex, blockID, false, true)
	var optsMedia *markdown.Options
	for i := first; i < last; i++ {
		if v.chunks[i].hasMedia {
			optsMedia = fp.markdownViewOptionsFor(c, t, ex, blockID, true, true)
			break
		}
	}

	scrollWrap.Children(func() {
		ui.Scroll(c.Key("fp-md-scroll-" + blockID)).Fill().TrackScroll(&fp.mdView.mdScroll).Children(func() {
			ui.Row(c).FillWidth().Justify(rowJustify).Padding(18, mdPadX, 24, mdPadX).Children(func() {
				buildMdCol().Children(func() {
					if fp.frontMatter != nil {
						ex.renderMarkdownFrontMatterCard(c, p, tx, blockID, fp, fp.frontMatter)
					}
					if fp.agentContext != nil {
						ex.renderAgentContextCard(c, p, tx, blockID, fp, fp.agentContext)
					}
					selCol := ui.Column(c.Key("fp-md-vcol-" + blockID)).FillWidth().MinWidth(0).Selectable()
					ex.host.AttachPanelSelectable(c, previewHostBlockID(blockID), ex.selectionSource(blockID, "file"), selCol)
					if c.Preferences().Pointer != ui.PointerCoarse {
						selCol.ContextMenu(func(m *ui.Menu) {
							m.EditItems()
						})
					}
					selCol.Children(func() {
						if topPad > 0 {
							ui.Box(c.Key("fp-md-top-pad-" + blockID)).FillWidth().Height(topPad).Shrink(0).AccessHidden(true)
						}
						for i := first; i < last; i++ {
							ch := &v.chunks[i]
							chunkOpts := optsPlain
							if ch.hasMedia && optsMedia != nil {
								chunkOpts = optsMedia
							}
							chunkWrap := ui.Column(c.Key("fp-md-chunk-" + blockID + "-" + strconv.Itoa(i))).
								FillWidth().MinWidth(0).Bind(&v.handles[i])
							if gap := v.chunkGapPx(i, fontSize); gap > 0 {
								chunkWrap.Margin(gap, 0, 0, 0)
							}
							chunkWrap.Children(func() {
								workbench.RenderNormalizedMarkdown(c, ch.text, chunkOpts, false)
							})
						}
						if botPad > 0 {
							ui.Box(c.Key("fp-md-bot-pad-" + blockID)).FillWidth().Height(botPad).Shrink(0).AccessHidden(true)
						}
					})
				})
			})
		})
	})
}
