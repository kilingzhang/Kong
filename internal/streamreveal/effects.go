package streamreveal

import (
	"math"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

const (
	decodeLatinRunes = "acenorsuvxz0235689=+*"
	decodeThinRunes  = "il1!:;|."
	decodeCJKRunes   = "光海夜灯塔船远风雨石门星月山水云火木金土声色影时空心手言行万千百"
)

var (
	decodeLatinSlice = []rune(decodeLatinRunes)
	decodeThinSlice  = []rune(decodeThinRunes)
	decodeCJKSlice   = []rune(decodeCJKRunes)
)

func (r styledInlineRun) toSpan(col, bg ui.Color, shadow ui.TextShadow) ui.Span {
	sp := ui.Span{
		Text:          r.Text,
		Font:          r.Font,
		Size:          r.Size,
		Weight:        r.Weight,
		Italic:        r.Italic,
		Color:         col,
		Background:    bg,
		Radius:        r.Radius,
		Strikethrough: r.Strikethrough,
		Shadow:        shadow,
	}
	if o := r.Object; o != nil {
		sp.ObjectWidth, sp.ObjectHeight, sp.ObjectDescent = o.Width, max(o.Height, 0), max(o.Depth, 0)
	}
	return sp
}

// settledLook is the key of glyphs that show as they stay, and unseenLook that
// of those the front has not come to.
const (
	settledLook = -1
	unseenLook  = -2
)

// spanBuilder joins glyphs that look alike, those of the same key, into spans.
type spanBuilder struct {
	spans []ui.Span
	text  []byte // of the last span, until done
	last  int
}

func (sb *spanBuilder) push(r styledInlineRun, text string, col, bg ui.Color, sh ui.TextShadow, key int) {
	if text == "" {
		return
	}
	if r.Object == nil && sb.last == key && len(sb.spans) > 0 {
		last := &sb.spans[len(sb.spans)-1]
		if last.Font == r.Font && last.Size == r.Size && last.Weight == r.Weight &&
			last.Italic == r.Italic && last.Color == col && last.Background == bg &&
			last.Radius == r.Radius && last.Strikethrough == r.Strikethrough &&
			last.ObjectWidth == 0 {
			sb.text = append(sb.text, text...)
			return
		}
	}
	sb.end()
	sb.spans = append(sb.spans, r.toSpan(col, bg, sh))
	sb.text, sb.last = append(sb.text, text...), key
}

// pushWhole adds text no letter of which moves: as it stays, or unseen.
func (sb *spanBuilder) pushWhole(r styledInlineRun, text string, unseen bool) {
	if unseen {
		sb.push(r, text, ui.Color{}, ui.Color{}, ui.TextShadow{}, unseenLook)
		return
	}
	sb.push(r, text, r.Color, r.Background, ui.TextShadow{}, settledLook)
}

func (sb *spanBuilder) end() {
	if n := len(sb.spans); n > 0 {
		sb.spans[n-1].Text = string(sb.text)
	}
	sb.text = sb.text[:0]
}

func (sb *spanBuilder) done() []ui.Span {
	sb.end()
	return sb.spans
}

// glyphFunc is called with a letter, the rune it is of all, and how far the
// front reached for it.
type glyphFunc func(run styledInlineRun, letter string, r rune, runeIdx int, grp revealGroup, revealAt time.Time, glyphStart, reached float64)

// forEachRunGlyph calls fn with each letter of runs.
func forEachRunGlyph(runs []styledInlineRun, tr *Tracker, fn glyphFunc) {
	runeIdx := 0
	for _, r := range runs {
		runeIdx = r.eachGlyph(tr, runeIdx, fn)
	}
}

// forEachMovingGlyph calls fn with the letters of runs that still change, and
// whole with the text before them, which stays as it is, and after them, which
// the front has not come to. A reply is long, and few of its letters move.
func forEachMovingGlyph(runs []styledInlineRun, tr *Tracker, cfg Config, now time.Time, whole func(run styledInlineRun, text string, unseen bool), fn glyphFunc) {
	settled, unseen := tr.activeByteStart(now, cfg), math.MaxInt
	if tr.laid > tr.visibleGroups {
		unseen = tr.shownByteEnd()
	}
	runeIdx := 0
	for _, r := range runs {
		if r.Whole || r.Object != nil || r.EndByte-r.StartByte != len(r.Text) {
			runeIdx = r.eachGlyph(tr, runeIdx, fn)
			continue
		}
		from := min(max(settled-r.StartByte, 0), len(r.Text))
		to := min(max(unseen-r.StartByte, from), len(r.Text))
		if from > 0 {
			whole(r, r.Text[:from], false)
			runeIdx += utf8.RuneCountInString(r.Text[:from])
		}
		if from < to {
			moving := r
			moving.Text, moving.StartByte, moving.EndByte = r.Text[from:to], r.StartByte+from, r.StartByte+to
			runeIdx = moving.eachGlyph(tr, runeIdx, fn)
		}
		if to < len(r.Text) {
			whole(r, r.Text[to:], true)
			runeIdx += utf8.RuneCountInString(r.Text[to:])
		}
	}
}

// eachGlyph calls fn with each letter of the run, the first of which is rune
// runeIdx of all, and returns the one after the last.
func (r styledInlineRun) eachGlyph(tr *Tracker, runeIdx int, fn glyphFunc) int {
	rc := utf8.RuneCountInString(r.Text)
	if rc == 0 {
		return runeIdx
	}
	byteSpan := max(1, r.EndByte-r.StartByte)
	exact := byteSpan == len(r.Text)
	var grp revealGroup
	var revealAt time.Time
	var glyphStart, reached float64
	if r.Whole {
		grp, revealAt, reached = tr.groupForByte(r.StartByte + byteSpan/2)
		glyphStart = grp.RuneStart
	}
	for at, n := 0, 0; at < len(r.Text); n++ {
		ch, size := utf8.DecodeRuneInString(r.Text[at:])
		if !r.Whole {
			byteOff := r.StartByte + at
			if !exact {
				byteOff = r.StartByte + (n*byteSpan)/rc
			}
			grp, revealAt, reached = tr.groupForByte(byteOff)
			glyphStart = grp.RuneStart
			if tr.unit == UnitLetter {
				glyphStart = grp.glyphStart(byteOff)
			}
		}
		fn(r, r.Text[at:at+size], ch, runeIdx+n, grp, revealAt, glyphStart, reached)
		at += size
	}
	return runeIdx + rc
}

func accentAt(cfg Config, t float64) ui.Color {
	t = clamp01(t)
	if t < 0.45 {
		return cfg.AccentTertiary.Mix(cfg.AccentSecondary, float32(t/0.45))
	}
	return cfg.AccentSecondary.Mix(cfg.AccentPrimary, float32((t-0.45)/0.55))
}

func safeSpanColor(c ui.Color, alpha float32) ui.Color {
	out := c.Alpha(alpha)
	if out.A == 0 {
		// ui.Span treats Color.A==0 as unset (inherit TextColor); keep A>=1 so
		// zero-opacity reveal frames don't flash opaque text.
		out.A = 1
	}
	return out
}

// tailColor is the color of a letter painted over its place (renderTailBlock),
// where none is what is not there yet.
func tailColor(c ui.Color, alpha float32) ui.Color {
	if c = c.Alpha(alpha); c.A == 0 {
		return ui.Color{}
	}
	return c
}

func softEdgeSpans(runs []styledInlineRun, tr *Tracker, cfg Config, now time.Time) []ui.Span {
	var sb spanBuilder
	forEachMovingGlyph(runs, tr, cfg, now, sb.pushWhole, func(r styledInlineRun, chStr string, ch rune, _ int, _ revealGroup, _ time.Time, glyphStart, reached float64) {
		if unicode.IsSpace(ch) {
			sb.push(r, chStr, r.Color, r.Background, ui.TextShadow{}, settledLook)
			return
		}
		d := reached - glyphStart
		if d >= softEdgeRunes*softEdgeColorSpan {
			sb.push(r, chStr, r.Color, r.Background, ui.TextShadow{}, settledLook)
			return
		}
		o := clamp01(d / softEdgeRunes)
		t := clamp01(d / (softEdgeRunes * softEdgeColorSpan))
		tintMix := softEdgeTintMix * (1 - t*t)
		oQ := int(math.Round(o * 24))
		tQ := int(math.Round(t * 28))
		oStep := float32(oQ) / 24.0
		tStep := float64(tQ) / 28.0
		accent := accentAt(cfg, tStep)
		col := tailColor(r.Color.Mix(accent, float32(tintMix)), oStep)
		bg := r.Background
		if bg.A > 0 {
			bg = bg.Alpha(oStep)
		}
		sb.push(r, chStr, col, bg, ui.TextShadow{}, oQ<<8|tQ)
	})
	return sb.done()
}

func blurInSpans(runs []styledInlineRun, tr *Tracker, cfg Config, now time.Time) []ui.Span {
	bDur, _, _ := tr.effectDurations(cfg)
	var sb spanBuilder
	forEachMovingGlyph(runs, tr, cfg, now, sb.pushWhole, func(r styledInlineRun, chStr string, ch rune, _ int, _ revealGroup, revealAt time.Time, _, reached float64) {
		if math.IsInf(reached, -1) && !unicode.IsSpace(ch) {
			sb.push(r, chStr, ui.Color{}, ui.Color{}, ui.TextShadow{}, 0)
			return
		}
		if unicode.IsSpace(ch) || revealAt.IsZero() {
			sb.push(r, chStr, r.Color, r.Background, ui.TextShadow{}, settledLook)
			return
		}
		age := now.Sub(revealAt)
		if age >= bDur {
			sb.push(r, chStr, r.Color, r.Background, ui.TextShadow{}, settledLook)
			return
		}
		if age < 0 {
			age = 0
		}
		u := clamp01(age.Seconds() / bDur.Seconds())
		p := easeOut(u)
		bu := clamp01(age.Seconds() / (bDur.Seconds() * 0.60))
		blur := float32(1-easeOut(bu)) * blurInMaxRadius
		pQ := int(math.Round(p * 18))
		bQ := int(math.Round(float64(blur) * 10))
		oStep := float32(pQ) / 18.0
		blurStep := float32(bQ) / 10.0

		var col ui.Color
		var sh ui.TextShadow
		if blurStep > 0.08 {
			crispFrac := float32(clamp01((u - 0.22) / 0.55))
			col = tailColor(r.Color, oStep*crispFrac)
			sh = ui.NewTextShadow(0, 0, blurStep*2.0, tailColor(r.Color, oStep*(0.95-0.28*crispFrac)))
		} else {
			col = tailColor(r.Color, oStep)
		}
		bg := r.Background
		if bg.A > 0 {
			bg = bg.Alpha(oStep)
		}
		sb.push(r, chStr, col, bg, sh, pQ<<8|bQ)
	})
	return sb.done()
}

type decodeSlot struct {
	RuneIdx    int
	Font       ui.Font
	OrigRune   rune
	GroupStart int
	T          float64
	Color      ui.Color
	RevealAt   time.Time
}

func decodeSpans(runs []styledInlineRun, tr *Tracker, cfg Config, now time.Time) ([]ui.Span, []decodeSlot) {
	var sb spanBuilder
	var slots []decodeSlot
	forEachMovingGlyph(runs, tr, cfg, now, sb.pushWhole, func(r styledInlineRun, chStr string, ch rune, runeIdx int, _ revealGroup, revealAt time.Time, glyphStart, reached float64) {
		if unicode.IsSpace(ch) {
			sb.push(r, chStr, r.Color, r.Background, ui.TextShadow{}, settledLook)
			return
		}
		d := reached - glyphStart
		if d >= decodeTailRunes {
			sb.push(r, chStr, r.Color, r.Background, ui.TextShadow{}, settledLook)
			return
		}
		t := clamp01(d / decodeTailRunes)
		// Keep real glyph invisible in layout so character widths never jump.
		sb.push(r, chStr, ui.Color{}, ui.Color{}, ui.TextShadow{}, runeIdx)
		if !revealAt.IsZero() {
			slots = append(slots, decodeSlot{
				RuneIdx: runeIdx,
				Font: ui.Font{
					Family: r.Font,
					Size:   r.Size,
					Weight: r.Weight,
					Italic: r.Italic,
				},
				OrigRune:   ch,
				GroupStart: int(math.Round(glyphStart)),
				T:          t,
				Color:      r.Color,
				RevealAt:   revealAt,
			})
		}
	})
	return sb.done(), slots
}

// paintDecodeSlots draws what stands for the letters not decoded yet.
func paintDecodeSlots(pt *ui.Painter, box ui.Rect, layout *ui.TextLayout, slots []decodeSlot, cfg Config, now time.Time) {
	if len(slots) == 0 {
		return
	}
	lines := layout.Lines()
	for _, sl := range slots {
		rects := layout.SelectionRects(ui.TextInputRange{Start: sl.RuneIdx, End: sl.RuneIdx + 1})
		if len(rects) == 0 {
			continue
		}
		sr := rects[0]
		baseline := lineBaselineForRune(lines, sl.RuneIdx, sr.Y+sr.H*0.78)
		step := int(max(now.Sub(sl.RevealAt), 0) / decodeTickDur)
		sub := string(decodeSubstitute(sl.OrigRune, sl.GroupStart, step))
		subW, _ := pt.MeasureText(0, ui.Span{Text: sub, Font: sl.Font.Family, Size: sl.Font.Size, Weight: sl.Font.Weight, Italic: sl.Font.Italic})
		col := sl.Color.Mix(accentAt(cfg, sl.T), float32(0.75*(1.0-0.4*sl.T))).Alpha(float32(decodeStrength * (0.55 + 0.45*sl.T)))
		pt.Glyphs(ui.Shape(sub, sl.Font), box.X+sr.X+(sr.W-subW)*0.5, box.Y+baseline, col)
	}
}

func renderPixelTrailBlock(c *ui.Context, bs resolvedBlockStyle, runs []styledInlineRun, tr *Tracker, cfg Config, now time.Time) ui.Element {
	_, _, pDur := tr.effectDurations(cfg)
	var sb spanBuilder
	var slots []pixelTrailSlot
	var particles []pixelParticleSlot
	forEachRunGlyph(runs, tr, func(r styledInlineRun, chStr string, ch rune, runeIdx int, _ revealGroup, revealAt time.Time, glyphStart, reached float64) {
		sb.push(r, chStr, r.Color, r.Background, ui.TextShadow{}, settledLook)
		if unicode.IsSpace(ch) {
			return
		}
		d := reached - glyphStart
		if d < 1.0+pixelTailWidth {
			slots = append(slots, pixelTrailSlot{RuneIdx: runeIdx, Tier: 2})
		} else if d < pixelTailSpan {
			slots = append(slots, pixelTrailSlot{RuneIdx: runeIdx, Tier: 1})
		}
		if !revealAt.IsZero() {
			age := now.Sub(revealAt)
			if age >= 0 && age < pDur {
				particles = append(particles, pixelParticleSlot{
					RuneStart: int(math.Round(glyphStart)),
					RuneIdx:   runeIdx,
					Color:     r.Color.Mix(accentAt(cfg, 0.35), 0.25),
					Progress:  age.Seconds() / pDur.Seconds(),
				})
			}
		}
	})
	spans := sb.done()
	el := ui.RichText(c, spans...)
	if len(slots) > 0 || len(particles) > 0 {
		baseFont := ui.Font{Family: bs.Font, Size: bs.BodySize}
		el.Effect(&pixelTrailEffect{
			spans:     spans,
			baseFont:  baseFont,
			lineH:     bs.LineHeight,
			slots:     slots,
			particles: particles,
		})
	}
	return el
}

type riseChunk struct {
	spans []ui.Span
	dy    float32
}

func renderRiseBlock(c *ui.Context, _ resolvedBlockStyle, runs []styledInlineRun, tr *Tracker, cfg Config, now time.Time) ui.Element {
	_, rDur, _ := tr.effectDurations(cfg)
	type piece struct {
		run     styledInlineRun
		text    string
		bucket  int
		dy      float32
		col, bg ui.Color
		shadow  ui.TextShadow
	}
	var pieces []piece
	forEachRunGlyph(runs, tr, func(r styledInlineRun, chStr string, ch rune, _ int, grp revealGroup, revealAt time.Time, _, _ float64) {
		if unicode.IsSpace(ch) || revealAt.IsZero() {
			pieces = append(pieces, piece{run: r, text: chStr, bucket: settledLook, col: r.Color, bg: r.Background})
			return
		}
		age := now.Sub(revealAt)
		if age >= rDur {
			pieces = append(pieces, piece{run: r, text: chStr, bucket: settledLook, col: r.Color, bg: r.Background})
			return
		}
		if age < 0 {
			age = 0
		}
		u := clamp01(age.Seconds() / rDur.Seconds())
		p := easeOut(u)
		pQ := int(math.Round(p * 18))
		oStep := float32(pQ) / 18.0
		dy := float32(1-oStep) * riseDist
		blur := float32(1-oStep) * riseBlurRadius
		var sh ui.TextShadow
		if blur > 0.08 {
			sh = ui.NewTextShadow(0, 0, blur*2.0, safeSpanColor(r.Color, oStep*0.72))
		}
		bg := r.Background
		if bg.A > 0 {
			bg = bg.Alpha(oStep)
		}
		pieces = append(pieces, piece{
			run:    r,
			text:   chStr,
			bucket: int(math.Round(grp.RuneStart))<<8 | pQ,
			dy:     dy,
			col:    safeSpanColor(r.Color, oStep),
			bg:     bg,
			shadow: sh,
		})
	})

	var chunks []riseChunk
	curBucket := settledLook
	var curSpans spanBuilder
	var curDy float32
	flush := func() {
		if spans := curSpans.done(); len(spans) > 0 {
			chunks = append(chunks, riseChunk{spans: spans, dy: curDy})
			curSpans = spanBuilder{}
		}
	}
	for _, pc := range pieces {
		if pc.bucket != curBucket {
			flush()
		}
		curBucket = pc.bucket
		curDy = pc.dy
		curSpans.push(pc.run, pc.text, pc.col, pc.bg, pc.shadow, pc.bucket)
	}
	flush()

	if len(chunks) == 1 && chunks[0].dy == 0 {
		return ui.RichText(c, chunks[0].spans...)
	}
	outer := ui.RichText(c)
	outer.Children(func() {
		for _, ch := range chunks {
			child := ui.RichText(c, ch.spans...)
			if ch.dy != 0 {
				child.Translate(0, ch.dy)
			}
		}
	})
	return outer
}

func shapeBlockLayout(spans []ui.Span, baseFont ui.Font, lh, width float32) *ui.TextLayout {
	if len(spans) == 0 || width <= 0 {
		return nil
	}
	f := baseFont
	f.LineHeight = lh
	return ui.ShapeRichTextWith(spans, f, ui.TextShape{Width: width})
}

func lineBaselineForRune(lines []ui.TextLine, runeIdx int, fallback float32) float32 {
	for _, ln := range lines {
		if runeIdx >= ln.Start && runeIdx < ln.End {
			return ln.Baseline
		}
	}
	if len(lines) > 0 {
		return lines[len(lines)-1].Baseline
	}
	return fallback
}

func isThinRune(r rune) bool {
	switch r {
	case 'i', 'j', 'l', 'f', 't', 'r', 'I', '1', '!', '.', ',', ';', ':', '\'', '’', '"', '|', '(', ')', '[', ']', '-':
		return true
	}
	return false
}

func decodeSubstitute(orig rune, start, step int) rune {
	h := hash2(start, step)
	if isCJK(orig) {
		return decodeCJKSlice[h%len(decodeCJKSlice)]
	}
	if isThinRune(orig) {
		return decodeThinSlice[h%len(decodeThinSlice)]
	}
	return decodeLatinSlice[h%len(decodeLatinSlice)]
}

func hash2(a, b int) int {
	h := uint32(a*374761393 + b*668265263)
	h = (h ^ (h >> 13)) * 1274126177
	h = h ^ (h >> 16)
	return int(h & 0x7fffffff)
}
