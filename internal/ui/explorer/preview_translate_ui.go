package explorer

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/streamreveal"
	"kong/internal/translate"
	"kong/internal/ui/kit"
	"kong/locales"
)

// docTone is where in the document a leaf stands, which colors its text.
type docTone uint8

const (
	docTonePlain docTone = iota
	// docToneNested is plain text in a list or an alert, whose tables have no
	// margin to spread into.
	docToneNested
	docToneQuote
	docToneNote
	docTones
)

// docRole is what a view of a leaf is beside the other one.
type docRole uint8

const (
	// docAlone reads as the document does without a translation.
	docAlone docRole = iota
	// docLeads is an original with its translation under it, whose heading
	// rule goes below both.
	docLeads
	// docUnder is that translation.
	docUnder
	docRoles
)

const (
	docRailWidth = 1.5
	docRailGap   = 8
	docFadeFor   = 400 * time.Millisecond
)

// docLook is how the views of a document's leaves are drawn, made anew when
// the document's own options change.
type docLook struct {
	base  *markdown.Options
	theme *markdown.Theme
	bleed float32
	views [docRoles][docTones]*markdown.Options
	outer markdown.Options
	media func(*ui.Context, *parser.Document, int) bool
	block func(*ui.Context, *parser.Document, int) bool

	p         kit.Palette
	dark      bool
	only      bool
	still     bool
	rule      ui.Color
	headRules [6]bool
}

// prepare sets the look for this frame from the document's options.
func (tr *docTranslation) prepare(t *ui.Theme, p kit.Palette, tones kit.PreviewTones, base *markdown.Options) {
	lk := &tr.look
	secondary, tertiary := tones.Secondary, tones.Tertiary
	lk.p = p
	if lk.base == base && lk.theme == base.Theme && lk.bleed == base.Theme.TableBleed && lk.dark == t.Dark {
		return
	}
	lk.base, lk.theme, lk.bleed, lk.dark = base, base.Theme, base.Theme.TableBleed, t.Dark
	def := markdown.DefaultTheme(t)
	or := func(c, fallback ui.Color) ui.Color {
		if c == (ui.Color{}) {
			return fallback
		}
		return c
	}
	if secondary == (ui.Color{}) {
		secondary, tertiary = p.Muted, p.Tertiary
	}
	lk.rule = or(base.Theme.Rule, def.Rule)
	for tone := range docTones {
		alone := *base.Theme
		under := kit.TranslatedMarkdownLook{
			Palette: p, Dark: t.Dark, Text: secondary, Muted: tertiary,
			FontSize:   kit.Smaller(alone.FontSize),
			LineHeight: max(1.45, alone.LineHeight-0.06),
		}
		if tone != docTonePlain {
			alone.TableBleed = 0
		}
		switch tone {
		case docToneQuote:
			alone.Text = or(alone.QuoteText, def.QuoteText)
			under.Text = alone.Text
		case docToneNote:
			alone.Text = or(alone.Muted, def.Muted)
			alone.FontSize *= 0.875
			under.Text, under.FontSize = alone.Text, alone.FontSize
		}
		leads := alone
		for i := range leads.Headings {
			lk.headRules[i] = leads.Headings[i].Rule
			leads.Headings[i].Rule = false
		}
		sub := kit.TranslatedMarkdownTheme(&leads, under)
		sub.Link = or(alone.Link, def.Link).Mix(under.Text, 0.28)
		if tone == docToneQuote || tone == docToneNote {
			sub.Strong = under.Text
		}
		for i := range sub.Headings {
			h := &sub.Headings[i]
			h.Size, h.Weight, h.Color = max(1, h.Size*0.78), 500, under.Text
		}
		for role, theme := range [docRoles]*markdown.Theme{docAlone: &alone, docLeads: &leads, docUnder: sub} {
			view := &markdown.Options{}
			streamreveal.CopyMarkdownOptions(view, base)
			view.Theme = theme
			view.Block = nil
			view.ShareSelection = true
			view.Anchor, view.AnchorVersion = "", 0
			view.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}
			lk.views[role][tone] = view
		}
	}
}

// wrap is base for a view of the document drawn in leaves.
func (tr *docTranslation) wrap(base *markdown.Options) *markdown.Options {
	lk := &tr.look
	if lk.block == nil {
		lk.block = tr.drawBlock
	}
	streamreveal.CopyMarkdownOptions(&lk.outer, base)
	lk.media, lk.outer.Block = base.Block, lk.block
	return &lk.outer
}

func (tr *docTranslation) drawBlock(c *ui.Context, d *parser.Document, i int) bool {
	if tr.look.media != nil && tr.look.media(c, d, i) {
		return true
	}
	switch d.Block(i).Kind {
	case parser.Paragraph, parser.Heading, parser.Table:
	default:
		return false
	}
	l := tr.leaf(d, i)
	if l == nil {
		return false
	}
	tr.drawn = append(tr.drawn, l)
	col := ui.Column(c).AlignSelf(ui.Stretch).MinWidth(0).Bind(&l.handle)
	col.Children(func() {
		switch {
		case tr.phase != docTranslated:
			tr.view(c, l, docAlone, l.source)
		case l.table != nil:
			tr.view(c, l, docAlone, tr.shownSource(l))
		case tr.look.only:
			tr.drawInstead(c, l)
		default:
			tr.drawBoth(c, l)
		}
	})
	if tr.phase == docTranslated && !tr.look.only && l.level > 0 && tr.look.headRules[l.level-1] {
		col.BorderWidth(0, 0, 1, 0).BorderColor(tr.look.rule).Padding(0, 0, tr.look.theme.FontSize*0.3, 0)
	}
	return true
}

func (tr *docTranslation) view(c *ui.Context, l *docLeaf, role docRole, source string) ui.Element {
	return markdown.View(c, source, tr.look.views[role][l.tone])
}

// shownSource is l's source with the translations it has: "" for text without
// one, and for a table its cells, translated in place.
func (tr *docTranslation) shownSource(l *docLeaf) string {
	if l.shownVersion == tr.version && l.shownOnly == tr.look.only {
		return l.shown
	}
	l.shownVersion, l.shownOnly = tr.version, tr.look.only
	if l.table == nil {
		if l.shown = tr.translated(l.text); l.shown != "" {
			l.shown = tr.compose(l, l.shown)
		}
		return l.shown
	}
	l.shown = tr.finish(l.table.markdown(func(text string) string {
		switch translated := docCellText(tr.translated(text)); {
		case translated == "":
			return text
		case tr.look.only:
			return translated
		default:
			return text + "<br><small>" + translated + "</small>"
		}
	}))
	return l.shown
}

// drawInstead shows l's translation in its place, and until it comes the
// original, faint.
func (tr *docTranslation) drawInstead(c *ui.Context, l *docLeaf) {
	if shown := tr.shownSource(l); shown != "" {
		tr.fadeIn(c, l, ui.Column(c.Key("translation")).MinWidth(0).Children(func() { tr.view(c, l, docAlone, shown) }))
		return
	}
	original := ui.Column(c.Key("original")).MinWidth(0).Children(func() { tr.view(c, l, docAlone, l.source) })
	if tr.waiting(l) {
		original.Opacity(0.5)
	}
}

// drawBoth shows l with its translation under it.
func (tr *docTranslation) drawBoth(c *ui.Context, l *docLeaf) {
	tr.view(c, l, docLeads, l.source)
	shown := tr.shownSource(l)
	if shown == "" && !tr.waiting(l) {
		return
	}
	key, gap := "translation", float32(4)
	if shown == "" {
		key = "waiting"
	}
	if l.level > 0 || l.inList {
		gap = 2
	}
	row := ui.Row(c.Key(key)).FillWidth().MinWidth(0).Gap(docRailGap).AlignItems(ui.Stretch).Margin(gap, 0, 0, 0)
	row.Children(func() {
		if l.level == 0 && !l.inList {
			ui.Box(c).Width(docRailWidth).Radius(1).Shrink(0).
				Background(tr.look.p.Accent.Alpha(kit.MapBoolFloat(tr.look.dark, 0.28, 0.24)))
		}
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			if shown != "" {
				tr.view(c, l, docUnder, shown)
				return
			}
			tr.drawWaiting(c, l)
		})
	})
	if shown != "" {
		tr.fadeIn(c, l, row)
	}
}

func (tr *docTranslation) fadeIn(c *ui.Context, l *docLeaf, el ui.Element) {
	piece := tr.pieces[l.text]
	if piece == nil {
		return
	}
	if piece.shownAt.IsZero() {
		piece.shownAt = c.Now()
	}
	if c.Now().Sub(piece.shownAt) < docFadeFor {
		kit.FadeIn(c, el, tr.look.still)
	}
}

// drawWaiting holds about the room l's translation will take.
func (tr *docTranslation) drawWaiting(c *ui.Context, l *docLeaf) {
	th := tr.look.views[docUnder][l.tone].Theme
	size := th.FontSize
	if l.level > 0 {
		size *= th.Headings[l.level-1].Size
	}
	// Chinese says in one character what English does in about three letters.
	perRune := size * 0.33
	if tr.target == translate.DocumentToEnglish {
		perRune = size * 1.6
	}
	width := max(160, l.handle.Bounds(c).W-docRailGap)
	lines := float32(len([]rune(l.text))) * perRune / width
	count := min(8, max(1, int(math.Ceil(float64(lines)))))
	last := min(1, max(0.2, lines-float32(count-1)))
	bar := size * 0.62
	room := size*th.LineHeight - bar
	col := ui.Column(c).FillWidth().MinWidth(0).Gap(room).Padding(room/2, 0).AccessHidden(true)
	col.Children(func() {
		for i := range count {
			line := ui.Box(c).Height(bar).Radius(3).Background(tr.look.p.Text.Alpha(kit.MapBoolFloat(tr.look.dark, 0.075, 0.055)))
			if i == count-1 {
				line.WidthPercent(100 * last)
			} else {
				line.FillWidth()
			}
		}
	})
}

// headingTitle is title as the document shows it while it reads in the
// translation alone.
func (tr *docTranslation) headingTitle(item mdOutlineItem) string {
	if tr.phase == docTranslated && tr.look.only {
		if text := tr.translated(item.piece); text != "" {
			doc := parser.New(parser.Default)
			doc.Set(docParagraph(text))
			if doc.Len() > 1 {
				return strings.TrimSpace(parser.PlainText(doc.Inlines(1)))
			}
		}
	}
	return item.title
}

// renderDocTranslationButton turns the translation of the document on or off.
func (ex *Controller) renderDocTranslationButton(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	if !ex.docTranslationOffered(fp) {
		return
	}
	tr := &fp.translation
	label := tx.ChatTransActionTranslate()
	if tr.active() {
		label = tx.FilePreviewShowOriginal()
	}
	explorerToolIconBtn(c, explorerToolBtnOpts{
		p: p, key: "fp-translate-" + blockID, icon: kit.GlobeIcon, label: label,
		active: tr.active(), disableMotion: ex.host.MotionDisabled(c),
		onClick: func() {
			ex.host.TouchHapticSelection(c)
			tr.toggle()
		},
	}).Tooltip(label)
}

// renderDocTranslationBar holds how the translation reads and how far it is.
func (ex *Controller) renderDocTranslationBar(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	tr := &fp.translation
	if !ex.docTranslationOffered(fp) || !tr.active() {
		return
	}
	only := ex.translationOnly(fp.serverID)
	choose := func(only bool) func() {
		return func() { ex.docTranslationOnly = &only }
	}
	bar := ui.Row(c.Key("fp-translate-bar-"+blockID)).MinHeight(ex.host.TouchControlSize(c, 32)).Shrink(0).
		Padding(4, 10, 4, 14).Gap(8).AlignItems(ui.Center)
	bar.Children(func() {
		renderFilePreviewModeSeg(c, p, "fp-translate-seg-"+blockID, []filePreviewSegItem{
			{key: "fp-translate-both-" + blockID, label: tx.ExtTransModeBilingual(), active: !only, onClick: choose(false)},
			{key: "fp-translate-only-" + blockID, label: tx.FilePreviewTranslationOnly(), active: only, onClick: choose(true)},
		})
		status := ui.Row(c).Grow(1).MinWidth(0).Gap(6).Justify(ui.End).AlignItems(ui.Center)
		status.Children(func() { ex.renderDocTranslationStatus(c, t, p, tx, blockID, tr) })
		if len(tr.pieces) > 0 && tr.asking == 0 && tr.failed == 0 && tr.errText == "" {
			kit.LeafAction(c, p, p.Muted, "fp-translate-again-"+blockID, kit.RefreshIcon, tx.FilePreviewTranslateAgain(), tr.again)
		}
	})
	ui.Box(c).Height(0.5).Shrink(0).Background(p.Border.Alpha(0.85))
	ex.renderDocTranslationError(c, p, tx, blockID, tr)
}

func (ex *Controller) renderDocTranslationStatus(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blockID string, tr *docTranslation) {
	say := func(text string) {
		ui.Text(c, text).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).
			Role(ui.RoleStatus).Tooltip(text)
	}
	switch {
	case tr.errText != "":
	case tr.asking > 0:
		kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, ex.host.MotionDisabled(c))
		say(tx.ChatTransTranslating())
	case tr.failed > 0:
		say(tx.FilePreviewTranslationMissed(tr.failed))
		ex.renderDocTranslationAction(c, p, "fp-translate-retry-"+blockID, tx.AgentRetryAction(), tr.retry)
	}
}

// renderDocTranslationError says why nothing more is being translated, on a
// line of its own so that a narrow panel shows it too.
func (ex *Controller) renderDocTranslationError(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, tr *docTranslation) {
	if tr.errText == "" {
		return
	}
	text := tx.ChatTransInputFailedFmt(tr.errText)
	ui.Row(c.Key("fp-translate-error-"+blockID)).Shrink(0).MinHeight(32).Padding(5, 10, 5, 14).Gap(6).AlignItems(ui.Center).
		Background(p.DangerContainer).Children(func() {
		ui.Text(c, text).FontSize(kit.FontCaption).TextColor(p.DangerOnContainer).MaxLines(2).Ellipsis("…").Grow(1).MinWidth(0).
			Role(ui.RoleAlert).Tooltip(text)
		ex.renderDocTranslationAction(c, p, "fp-translate-retry-"+blockID, tx.AgentRetryAction(), tr.retry)
		ex.renderDocTranslationAction(c, p, "fp-translate-settings-"+blockID, tx.ChatTransSettings(), func() {
			ex.host.OpenTranslationSettings(kit.NormalizeServerID(tr.serverID))
		})
	})
}

func (ex *Controller) renderDocTranslationAction(c *ui.Context, p kit.Palette, key, label string, onClick func()) {
	b := ui.ButtonBase(c.Key(key)).Height(ex.host.TouchControlSize(c, 22)).Padding(0, 8).Radius(6).Center().Shrink(0).
		Background(p.SurfaceRaised).Border(0.5, p.Border).Label(label)
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if kit.TouchHover(c, b) {
		b.Background(p.Hover)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
	})
	b.OnClick(onClick)
}
