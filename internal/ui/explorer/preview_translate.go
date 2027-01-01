package explorer

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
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
	// A reader who passes docPassScreens within docPassTime is on the way
	// elsewhere, and what they pass is not asked for.
	docPassScreens  = 0.25
	docPassTime     = 200 * time.Millisecond
	docOutlineRunes = 800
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
	// came is when the translation did, which fades in then.
	came time.Time
}

// docLeaf is a paragraph, heading or table of the document, which a
// translation is shown for as a whole.
type docLeaf struct {
	// text is what to translate of it, unless it is a table.
	text   string
	table  *docTable
	level  int
	inList bool
	tone   docTone
	// view shows a table while it is translated.
	view *markdown.ViewElement
	// el is what shows it, in row of the list.
	el   ui.Element
	row  ui.ListRow
	gone bool
}

// docTranslation is the translation of the Markdown file a pane shows. Pieces
// are kept by their text, so an edited file asks only for what changed.
type docTranslation struct {
	// on is the reader's choice, made for documents that translate to onto.
	on   bool
	onto translate.DocumentTarget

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

	// headings are those in view of the outline while it is open.
	headings func() []mdOutlineItem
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
	if tr.source == normalized {
		return
	}
	tr.source, tr.target = normalized, translate.DocumentTargetOf(normalized)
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
	tr.refDefs = markdownLinkDefs(normalized, doc, top)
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

// leaf returns block i of d, or nil when it has nothing to translate.
func (tr *docTranslation) leaf(d *parser.Document, i int) *docLeaf {
	b := d.Block(i)
	var l *docLeaf
	if b.Kind == parser.Table {
		if t := newDocTable(d, i, tr.target); t.wants() {
			l = &docLeaf{table: t}
		}
	} else if text := docPieceText(d, i); docHasProse(d.Inlines(i)) && tr.target.Wants(text) {
		l = &docLeaf{text: text, level: b.Level}
	}
	if l == nil {
		return nil
	}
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

// docWant is a piece to ask for and how far it is from the reader, 0 when they
// see it.
type docWant struct {
	text     string
	order    int
	distance float32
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
				*pieces[text] = docPiece{state: docPieceReady, text: translated[i], came: time.Now()}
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

// translates reports whether fp shows a document here that a translation is
// offered for, if it is in another language.
func (ex *Controller) translates(fp *filePreviewPane) bool {
	if fp.kind != fileKindMarkdown || !fp.mdView.mdPreviewMode || fp.load.waiting || fp.edit.editing || fp.isShowingDiff() {
		return false
	}
	on, _ := ex.host.DocumentTranslationMode(kit.NormalizeServerID(fp.serverID))
	return on
}

func (ex *Controller) translationOffered(fp *filePreviewPane) bool {
	return ex.translates(fp) && fp.translation.target != translate.DocumentAsIs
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
