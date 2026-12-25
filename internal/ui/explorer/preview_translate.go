package explorer

import (
	"cmp"
	"context"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/translate"
	"kong/internal/ui/kit"
)

const (
	// One request carries neighbouring pieces up to these sizes: small enough
	// that a screen fills in within moments, large enough to read as a text.
	docRequestPieces = 24
	docRequestRunes  = 1200
	// What the reader sees may take this many requests at a time. The text
	// they come to next takes one, and only while nothing else is asked for.
	docRequestsAtOnce = 2
	// Text ahead is asked for once the reader is this many screens from it,
	// and then as far as docScreensAhead, so that a request carries a good part
	// of a screen rather than each line as it comes near.
	docScreensNear  = 0.5
	docScreensAhead = 1.25
	// docRowSlack is how many screens early a row of a long table counts as in
	// view, as its place is only about right.
	docRowSlack = 0.25
	// A reader who passes docPassScreens within docPassTime is on the way
	// elsewhere, and what they pass is not asked for.
	docPassScreens  = 0.25
	docPassTime     = 200 * time.Millisecond
	docOutlineRunes = 800
	// mdColumnTop is the room above the document in its scroll view.
	mdColumnTop = 18
)

// docPhase is what a document shows on the way between its original and its
// translation. Entering and leaving show the original for one frame, laid out
// as the translation is, so that the reader's place can be found in both.
type docPhase uint8

const (
	docOriginal docPhase = iota
	docEntering
	docTranslated
	docLeaving
)

type docPieceState uint8

const (
	docPieceAsked docPieceState = iota + 1
	docPieceReady
	docPieceFailed
)

type docPiece struct {
	state docPieceState
	text  string
	// shownAt is when the translation first showed, for fading it in.
	shownAt time.Time
}

// docLeafID is a block of a chunk of the document; the only chunk is 0 where
// the document is not virtualized.
type docLeafID struct{ chunk, block int }

// docLeaf is a paragraph, heading or table of the document, which a
// translation is shown for as a whole.
type docLeaf struct {
	handle ui.Handle
	// text is what to translate of it, unless it is a table.
	text   string
	table  *docTable
	level  int
	inList bool
	tone   docTone
	source string
	// shown is source with its translations, made from version of the pieces.
	shown        string
	shownVersion int
	shownOnly    bool
	rows         docTableRows
}

// docTranslation is the translation of the Markdown file a pane shows. Pieces
// are kept by their text, so an edited file asks only for what changed.
type docTranslation struct {
	// on is the reader's choice, made for documents that translate to onto.
	on    bool
	onto  translate.DocumentTarget
	phase docPhase

	serverID, path string
	source         string
	target         translate.DocumentTarget
	outline        string
	refDefs        string
	notes          map[string]int

	pieces  map[string]*docPiece
	version int
	asking  int
	failed  int
	errText string
	force   bool
	ctx     context.Context
	cancel  context.CancelFunc

	leaves map[docLeafID]*docLeaf
	// drawn are the leaves of the last frame, top to bottom.
	drawn []*docLeaf
	chunk int
	// place is the leaf the reader is at and its top in the document.
	place    *docLeaf
	placeTop float32
	// restY is where the reader was at restAt, and up whether they came there
	// from below.
	restY  float32
	restAt time.Time
	up     bool

	look docLook
}

// active reports whether the document reads in translation. The choice stays
// for the next file in the same language, not for one the reader has no need
// to have translated.
func (tr *docTranslation) active() bool { return tr.on && tr.onto == tr.target }

func (tr *docTranslation) toggle() {
	tr.on, tr.onto = !tr.active(), tr.target
	if tr.on && tr.errText != "" {
		tr.retry()
	}
}

// follow makes tr the translation of the file fp shows.
func (tr *docTranslation) follow(fp *filePreviewPane, normalized string) {
	if tr.serverID != fp.serverID || tr.path != fp.path {
		tr.forget()
		tr.serverID, tr.path = fp.serverID, fp.path
	}
	if tr.source == normalized && tr.leaves != nil {
		return
	}
	tr.source = normalized
	tr.leaves = map[docLeafID]*docLeaf{}
	tr.drawn, tr.place = nil, nil
	tr.target = translate.DocumentTargetOf(normalized)
	if tr.target == translate.DocumentAsIs {
		return
	}
	doc := parser.New(parser.Default)
	doc.Set(normalized)
	tr.outline = docOutline(doc)
	tr.refDefs, tr.notes = "", nil
	var top []int
	for i := range doc.Children(0) {
		top = append(top, i)
		if b := doc.Block(i); b.Kind == parser.FootnoteDefinition {
			key := parser.NormalizeLabel(b.Label())
			if tr.notes == nil {
				tr.notes = map[string]int{}
			}
			if _, ok := tr.notes[key]; !ok {
				tr.notes[key] = len(tr.notes) + 1
			}
		}
	}
	tr.refDefs = extractMarkdownLinkRefDefs(normalized, doc, top)
}

// forget drops the translations and what is still being asked for.
func (tr *docTranslation) forget() {
	if tr.cancel != nil {
		tr.cancel()
	}
	tr.ctx, tr.cancel = nil, nil
	tr.pieces = nil
	tr.asking, tr.failed, tr.errText, tr.force = 0, 0, "", false
	tr.version++
}

func docOutline(doc *parser.Document) string {
	var b strings.Builder
	for i := 1; i < doc.Len(); i++ {
		blk := doc.Block(i)
		if blk.Kind != parser.Heading {
			continue
		}
		line := strings.Repeat("#", blk.Level) + " " + strings.TrimSpace(parser.PlainText(doc.Inlines(i)))
		if len([]rune(b.String()))+len([]rune(line)) > docOutlineRunes {
			break
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// docPieceText is the inline Markdown of leaf i on one line.
func docPieceText(d *parser.Document, i int) string {
	lines := strings.Split(strings.TrimRight(d.Lines(i), "\n"), "\n")
	var b strings.Builder
	for k, line := range lines {
		text := strings.TrimSpace(line)
		if k == len(lines)-1 {
			b.WriteString(text)
			break
		}
		if slashes := len(text) - len(strings.TrimRight(text, `\`)); slashes%2 == 1 {
			b.WriteString(text[:len(text)-1] + "<br>")
		} else if strings.HasSuffix(line, "  ") {
			b.WriteString(text + "<br>")
		} else {
			b.WriteString(text + " ")
		}
	}
	return b.String()
}

// docHasProse reports whether in holds text beside its images and code.
func docHasProse(in []parser.Inline) bool {
	for k := 0; k < len(in); {
		switch in[k].Kind {
		case parser.Image:
			k = in[k].Next
			continue
		case parser.Text:
			if strings.TrimSpace(in[k].Text) != "" {
				return true
			}
		}
		k++
	}
	return false
}

// leaf returns block i of the chunk being drawn, or nil when it has nothing
// to translate.
func (tr *docTranslation) leaf(d *parser.Document, i int) *docLeaf {
	id := docLeafID{tr.chunk, i}
	if l, ok := tr.leaves[id]; ok {
		return l
	}
	b := d.Block(i)
	var l *docLeaf
	if b.Kind == parser.Table {
		if t := newDocTable(d, i, tr.target); t.wants() {
			l = &docLeaf{table: t}
			l.source = tr.finish(t.markdown(nil))
		}
	} else if text := docPieceText(d, i); docHasProse(d.Inlines(i)) && tr.target.Wants(text) {
		l = &docLeaf{text: text, level: b.Level}
		l.source = tr.compose(l, text)
	}
	if l != nil {
		l.shownVersion = -1
		for p := b.Parent; p > 0; p = d.Block(p).Parent {
			switch blk := d.Block(p); {
			case blk.Kind == parser.List:
				l.inList = true
			case blk.Kind == parser.FootnoteDefinition:
				l.tone = docToneNote
			case blk.Kind == parser.Quote && blk.Alert == parser.NoAlert && l.tone != docToneNote:
				l.tone = docToneQuote
			}
			if l.tone == docTonePlain {
				l.tone = docToneNested
			}
		}
	}
	tr.leaves[id] = l
	return l
}

// compose is text as the source of a view of l alone.
func (tr *docTranslation) compose(l *docLeaf, text string) string {
	if l.level > 0 {
		return tr.finish(strings.Repeat("#", l.level) + " " + text)
	}
	return tr.finish(docParagraph(text))
}

var docNoteRef = regexp.MustCompile(`\[\^([^\]\s]+)\]`)

// finish gives a piece of the document what it refers to elsewhere in it.
func (tr *docTranslation) finish(text string) string {
	if len(tr.notes) > 0 {
		text = docNoteRef.ReplaceAllStringFunc(text, func(ref string) string {
			if n := tr.notes[parser.NormalizeLabel(ref[2:len(ref)-1])]; n > 0 {
				return "<sup>" + strconv.Itoa(n) + "</sup>"
			}
			return ref
		})
	}
	if tr.refDefs != "" && strings.Contains(text, "[") {
		text += "\n\n" + tr.refDefs
	}
	return text
}

// docParagraph escapes text that would start another kind of block, such as a
// translation that begins with "1." or "-".
func docParagraph(text string) string {
	d := parser.New(parser.Default)
	d.Set(text)
	if d.Len() == 2 && d.Block(1).Kind == parser.Paragraph {
		return text
	}
	digits := len(text) - len(strings.TrimLeft(text, "0123456789"))
	return text[:digits] + `\` + text[digits:]
}

// translated returns the translation of piece, "" while there is none or when
// it says the same.
func (tr *docTranslation) translated(piece string) string {
	if p := tr.pieces[piece]; p != nil && p.state == docPieceReady && tr.target.Shows(piece, p.text) {
		return p.text
	}
	return ""
}

// waiting reports whether the translation of l's text is still to come.
func (tr *docTranslation) waiting(l *docLeaf) bool {
	p := tr.pieces[l.text]
	return tr.errText == "" && (p == nil || p.state == docPieceAsked)
}

// step moves on to what this frame shows and reports whether the document is
// drawn in leaves, once keepPlace took the reader's place from the last one.
func (tr *docTranslation) step(c *ui.Context, on bool) bool {
	was := tr.phase
	switch {
	case on && (was == docOriginal):
		tr.phase = docEntering
	case on:
		tr.phase = docTranslated
	case was == docTranslated:
		tr.phase = docLeaving
	default:
		tr.phase = docOriginal
	}
	if tr.phase != was {
		c.AnimationFrame()
	}
	if tr.phase == docOriginal {
		tr.drawn, tr.place = nil, nil
	}
	return tr.phase != docOriginal
}

// keepPlace scrolls by as much as the text the reader is at moved since the
// last frame, as translations above it came in or went.
func (tr *docTranslation) keepPlace(c *ui.Context, scroll *ui.ScrollState, column *ui.Handle) {
	top := column.Bounds(c).Y
	if tr.place != nil && !scroll.Active() && !scroll.Scrolling() {
		if b := tr.place.handle.Bounds(c); b.H > 0 {
			if moved := b.Y - top - tr.placeTop; math.Abs(float64(moved)) > 0.5 {
				scroll.Y = max(0, scroll.Y+moved)
				tr.restY += moved
			}
		}
	}
	tr.place = nil
	if scroll.Y < 1 {
		return
	}
	for _, l := range tr.drawn {
		if b := l.handle.Bounds(c); b.H > 0 && b.Y-top+b.H+mdColumnTop > scroll.Y {
			tr.place, tr.placeTop = l, b.Y-top
			return
		}
	}
}

// docWant is a piece to ask for and how far it is from the reader, 0 when they
// see it.
type docWant struct {
	text     string
	order    int
	distance float32
}

// reading reports whether the reader stays about where they are, or moves
// slowly enough to read, rather than passes by.
func (tr *docTranslation) reading(c *ui.Context, scrollY, viewH float32) bool {
	if moved := scrollY - tr.restY; moved > viewH*docPassScreens || moved < -viewH*docPassScreens {
		tr.up, tr.restY, tr.restAt = moved < 0, scrollY, c.Now()
	}
	left := docPassTime - c.Now().Sub(tr.restAt)
	if left > 0 {
		c.After(left)
	}
	return left <= 0
}

// wanted returns the pieces without a translation that the reader sees or
// comes to next, nearest first.
func (tr *docTranslation) wanted(c *ui.Context, scrollY float32, column *ui.Handle, viewH float32) []docWant {
	var wants []docWant
	top := column.Bounds(c).Y
	up := tr.up && scrollY > 0
	seen := map[string]bool{}
	want := func(piece string, y, h float32) {
		var distance float32
		switch {
		case y > viewH && !up:
			distance = y - viewH
		case y+h < 0 && up:
			distance = -(y + h)
		case y > viewH || y+h < 0:
			return
		}
		if distance <= viewH*docScreensAhead && tr.pieces[piece] == nil && !seen[piece] {
			seen[piece] = true
			wants = append(wants, docWant{text: piece, order: len(wants), distance: distance})
		}
	}
	for _, l := range tr.drawn {
		b := l.handle.Bounds(c)
		if b.H <= 0 {
			// Its place is known once it was drawn.
			c.AnimationFrame()
			continue
		}
		y := b.Y - top + mdColumnTop - scrollY
		if l.table == nil {
			want(l.text, y, b.H)
			continue
		}
		// The rows of a table longer than the screen are where they are only
		// about, so those near it count as in view.
		early := float32(0)
		if b.H > viewH {
			early = viewH * docRowSlack
		}
		for r, place := range tr.tableRows(l, b.H) {
			for _, cell := range l.table.rows[r] {
				if cell.wants {
					want(cell.text, y+place.y-early, place.h+2*early)
				}
			}
		}
	}
	slices.SortStableFunc(wants, func(a, b docWant) int { return cmp.Compare(a.distance, b.distance) })
	return wants
}

// requestDocTranslation asks for wants: what the reader sees before anything
// else, and what comes next one request at a time.
func (ex *Controller) requestDocTranslation(tr *docTranslation, wants []docWant, viewH float32) {
	for len(wants) > 0 && tr.asking < docRequestsAtOnce && tr.errText == "" {
		if ahead := wants[0].distance; ahead > 0 && (tr.asking > 0 || ahead > viewH*docScreensNear) {
			return
		}
		n, runes := 0, 0
		for n < len(wants) && n < docRequestPieces {
			size := len([]rune(wants[n].text))
			if n > 0 && runes+size > docRequestRunes {
				break
			}
			runes += size
			n++
		}
		batch := slices.Clone(wants[:n])
		wants = wants[n:]
		slices.SortFunc(batch, func(a, b docWant) int { return cmp.Compare(a.order, b.order) })
		ex.askDocTranslation(tr, batch)
	}
}

func (ex *Controller) askDocTranslation(tr *docTranslation, batch []docWant) {
	if tr.ctx == nil {
		tr.ctx, tr.cancel = context.WithCancel(context.Background())
	}
	if tr.pieces == nil {
		tr.pieces = map[string]*docPiece{}
	}
	texts := make([]string, len(batch))
	for i, want := range batch {
		texts[i] = want.text
		tr.pieces[want.text] = &docPiece{state: docPieceAsked}
	}
	tr.asking++
	ctx, pieces := tr.ctx, tr.pieces
	ex.host.TranslateDocument(ctx, DocumentTranslation{
		ServerID: tr.serverID, Pieces: texts, ToEnglish: tr.target == translate.DocumentToEnglish,
		Outline: tr.outline, Force: tr.force,
	}, func(translated []string, errText string) {
		if ctx.Err() != nil {
			return
		}
		tr.asking--
		tr.version++
		for i, text := range texts {
			switch {
			case i >= len(translated):
				// Asked again once the reader retries.
				delete(pieces, text)
			case translated[i] == "":
				pieces[text].state = docPieceFailed
				tr.failed++
			default:
				*pieces[text] = docPiece{state: docPieceReady, text: translated[i]}
			}
		}
		if errText != "" {
			tr.errText = errText
		}
		ex.host.InvalidateAllWindows()
	})
}

// retry asks again for what failed.
func (tr *docTranslation) retry() {
	tr.errText, tr.failed = "", 0
	for text, p := range tr.pieces {
		if p.state == docPieceFailed {
			delete(tr.pieces, text)
		}
	}
	tr.version++
}

// again translates the whole document anew.
func (tr *docTranslation) again() {
	tr.forget()
	tr.force = true
}

// beginDocTranslation keeps the reader's place among the leaves of the last
// frame and reports whether this one draws the document in leaves.
func (ex *Controller) beginDocTranslation(c *ui.Context, fp *filePreviewPane, column *ui.Handle) bool {
	tr := &fp.translation
	if tr.phase != docOriginal {
		tr.keepPlace(c, &fp.mdView.mdScroll, column)
	}
	tr.drawn, tr.chunk = tr.drawn[:0], 0
	tr.look.only, tr.look.still = ex.translationOnly(fp.serverID), ex.host.MotionDisabled(c)
	return tr.step(c, ex.docTranslationOffered(fp) && tr.active())
}

// continueDocTranslation asks for what the frame showed without a
// translation, and for the headings in view of the outline while it is open.
func (ex *Controller) continueDocTranslation(c *ui.Context, fp *filePreviewPane, fr mdBodyFrame) {
	tr := &fp.translation
	if tr.phase != docTranslated || tr.errText != "" || tr.asking >= docRequestsAtOnce {
		return
	}
	var wants []docWant
	if tr.reading(c, fp.mdView.mdScroll.Y, fr.viewH) {
		wants = tr.wanted(c, fp.mdView.mdScroll.Y, fr.columnHandle, fr.viewH)
	}
	if fp.outline.open && tr.look.only {
		for _, item := range fp.outline.onScreen() {
			known := tr.pieces[item.piece] != nil || slices.ContainsFunc(wants, func(w docWant) bool { return w.text == item.piece })
			if !known && tr.target.Wants(item.piece) {
				wants = append(wants, docWant{text: item.piece, order: len(wants)})
			}
		}
		slices.SortStableFunc(wants, func(a, b docWant) int { return cmp.Compare(a.distance, b.distance) })
	}
	ex.requestDocTranslation(tr, wants, fr.viewH)
}

// docTranslationOffered reports whether the file fp shows can be read in
// translation here.
func (ex *Controller) docTranslationOffered(fp *filePreviewPane) bool {
	if fp.kind != fileKindMarkdown || !fp.mdView.mdPreviewMode || fp.load.waiting || fp.edit.editing || fp.isShowingDiff() {
		return false
	}
	if on, _ := ex.host.DocumentTranslationMode(kit.NormalizeServerID(fp.serverID)); !on {
		return false
	}
	fp.mdView.mdVirtual.ensure(fp.markdownPreviewText())
	fp.translation.follow(fp, fp.mdView.mdVirtual.normalized)
	return fp.translation.target != translate.DocumentAsIs
}

// translationOnly reports whether documents read in the translation alone: as
// last chosen for one, else as the plugin shows replies.
func (ex *Controller) translationOnly(serverID string) bool {
	if ex.docTranslationOnly != nil {
		return *ex.docTranslationOnly
	}
	_, only := ex.host.DocumentTranslationMode(kit.NormalizeServerID(serverID))
	return only
}
