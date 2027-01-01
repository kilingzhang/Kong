package explorer

import (
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/streamreveal"
	"kong/internal/translate"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

// docLook is how the views of a document's leaves are drawn: as the document
// itself is with base, in each role and tone.
type docLook struct {
	pen
	tones kit.PreviewTones
	base  *markdown.Options
	views [docRoles][docTones]*markdown.Options
}

func (lk *docLook) options(role docRole, tone docTone) *markdown.Options {
	at := &lk.views[role][tone]
	if *at == nil {
		*at = &markdown.Options{}
		streamreveal.CopyMarkdownOptions(*at, lk.base)
		(*at).Theme = lk.theme(role, tone)
		(*at).Block, (*at).Around, (*at).ShareSelection = nil, nil, true
		(*at).Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}
	}
	return *at
}

func (lk *docLook) theme(role docRole, tone docTone) *markdown.Theme {
	def, alone := markdown.DefaultTheme(lk.t), *lk.base.Theme
	or := func(c, fallback s.Color) s.Color { return pick(c.IsSet(), c, fallback) }
	text, muted := lk.tones.Secondary, lk.tones.Tertiary
	if !text.IsSet() {
		text, muted = lk.p.Muted, lk.p.Tertiary
	}
	if tone != docTonePlain {
		alone.TableBleed = nil
	}
	size := kit.Smaller(alone.FontSize)
	switch tone {
	case docToneQuote:
		alone.Text = or(alone.QuoteText, def.QuoteText)
		text = alone.Text
	case docToneNote:
		alone.Text = or(alone.Muted, def.Muted)
		alone.FontSize *= 0.875
		text, size = alone.Text, alone.FontSize
	}
	if role == docAlone {
		return &alone
	}
	for i := range alone.Headings {
		alone.Headings[i].Rule = false
	}
	if role == docLeads {
		return &alone
	}
	under := kit.TranslatedMarkdownTheme(&alone, kit.TranslatedMarkdownLook{
		Palette: lk.p, Dark: lk.t.Dark, Text: text, Muted: muted, FontSize: size, LineHeight: max(1.45, alone.LineHeight-0.06),
	})
	under.Link = or(alone.Link, def.Link).Mix(text, 0.28)
	if tone == docToneQuote || tone == docToneNote {
		under.Strong = text
	}
	for i := range under.Headings {
		h := &under.Headings[i]
		h.Size, h.Weight, h.Color = max(1, h.Size*0.78), kit.WeightMedium, text
	}
	kit.HeadingLines(under)
	return under
}

// leaf draws a block of a document, which own draws as it is: in the language
// it is written in, the other one, or both.
func (rd *reading) leaf(d *parser.Document, at func() int, own func()) {
	ui.DynamicOn(func() string {
		b := d.Block(at())
		return d.Source()[b.Start:b.End]
	}, func(string) {
		l := rd.tr.leaf(d, at())
		if l == nil {
			own()
			return
		}
		l.row = rd.row
		l.el = ui.Column().Style(s.AlignSelf(s.Stretch), s.MinWidth(0))
		rd.keep(l)
		l.el.Children(func() { rd.draws(l, own) })
	})
}

// draws shows l as the reader wants to read it.
func (rd *reading) draws(l *docLeaf, own func()) {
	type shown struct {
		on, only, waits bool
		text            string
	}
	tr := rd.tr
	live.From(func() shown {
		switch now := (shown{on: tr.active(), only: rd.ex.translationOnly(rd.fp.serverID)}); {
		case !now.on:
			return shown{}
		case l.table != nil:
			return shown{on: true}
		default:
			now.text = tr.translated(l.text)
			now.waits = now.text == "" && tr.waiting(l)
			return now
		}
	}, func(now shown) {
		switch {
		case !now.on:
			own()
		case l.table != nil:
			l.view = markdown.View(live.Of(func() string { return rd.tableText(l) }), rd.look.options(docAlone, l.tone))
		case !now.only:
			rd.both(l, now.text, now.waits, own)
		case now.text != "":
			rd.comes(l, ui.Column().Style(s.MinWidth(0))).Children(func() { rd.view(docAlone, l, now.text) })
		default:
			ui.Column().Style(s.MinWidth(0), s.Opacity(pick[float32](now.waits, 0.5, 1))).Children(own)
		}
	})
}

func (rd *reading) view(role docRole, l *docLeaf, text string) {
	markdown.View(rd.tr.compose(l, text), rd.look.options(role, l.tone))
}

// tableText is the table l, its cells translated in place.
func (rd *reading) tableText(l *docLeaf) string {
	only := rd.ex.translationOnly(rd.fp.serverID)
	return rd.tr.finish(l.table.markdown(func(text string) string {
		switch translated := docCellText(rd.tr.translated(text)); {
		case translated == "":
			return text
		case only:
			return translated
		default:
			return text + "<br><small>" + translated + "</small>"
		}
	}))
}

// both shows l with its translation, or room for it, under it.
func (rd *reading) both(l *docLeaf, text string, waits bool, own func()) {
	th := rd.opts.Theme
	pair := ui.Column().Style(s.MinWidth(0))
	if l.level > 0 && th.Headings[l.level-1].Rule {
		rule := th.Rule
		if !rule.IsSet() {
			rule = markdown.DefaultTheme(rd.t).Rule
		}
		pair.Style(s.BorderWidth(0, 0, 1, 0), s.BorderColor(rule), s.PaddingBottom(th.FontSize*0.3))
		own = func() { rd.view(docLeads, l, l.text) }
	}
	pair.Children(func() {
		own()
		if text == "" && !waits {
			return
		}
		plain := l.level == 0 && !l.inList
		row := ui.Row().Style(s.MinWidth(0), s.Gap(docRailGap), s.Align(s.Stretch), s.MarginTop(pick[float32](plain, 4, 2)))
		if text != "" {
			rd.comes(l, row)
		}
		row.Children(func() {
			if plain {
				ui.Box().Style(s.Width(docRailWidth), s.Radius(1), s.NoShrink(true), s.Background(rd.p.Accent.Alpha(pick[float32](rd.t.Dark, 0.28, 0.24))))
			}
			ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				if text != "" {
					rd.view(docUnder, l, text)
				} else {
					rd.waits(l)
				}
			})
		})
	})
}

// comes has a translation that just came fade in.
func (rd *reading) comes(l *docLeaf, el ui.Element) ui.Element {
	if piece := rd.tr.pieces[l.text]; piece != nil && time.Since(piece.came) < docFadeFor {
		kit.FadeIn(el, rd.still)
	}
	return el
}

// waits holds about the room that l's translation will take.
func (rd *reading) waits(l *docLeaf) {
	th := rd.look.options(docUnder, l.tone).Theme
	size := th.FontSize
	if l.level > 0 {
		size *= th.Headings[l.level-1].Size
	}
	// Chinese says in one character what English does in about three letters.
	perRune := size * 0.33
	if rd.tr.target == translate.DocumentToEnglish {
		perRune = size * 1.6
	}
	letters := float32(len([]rune(l.text))) * perRune
	bar := size * 0.62
	between := size*th.LineHeight - bar
	color := rd.p.Text.Alpha(pick[float32](rd.t.Dark, 0.075, 0.055))
	ui.Column().Style(s.MinWidth(0), s.Gap(between), s.Padding(between/2, 0)).AccessHidden(true).Children(func() {
		space := kit.Space()
		ui.DynamicOn(func() float32 { return letters / max(160, space().Width) }, func(lines float32) {
			count := min(8, max(1, int(math.Ceil(float64(lines)))))
			for i := range count {
				width := float32(100)
				if i == count-1 {
					width *= min(1, max(0.2, lines-float32(count-1)))
				}
				ui.Box().Style(s.Width(s.Percent(width)), s.Height(bar), s.Radius(3), s.Background(color))
			}
		})
	})
}

// headingTitle is the title of item as the document shows it while it reads in
// the translation alone.
func (d *preview) headingTitle(item mdOutlineItem) string {
	tr := &d.fp.translation
	if !d.ex.translationOffered(d.fp) || !tr.active() || !d.ex.translationOnly(d.fp.serverID) {
		return item.title
	}
	if text := tr.translated(item.piece); text != "" {
		doc := parser.New(parser.Default)
		doc.Set(docParagraph(text))
		if doc.Len() > 1 {
			return strings.TrimSpace(parser.PlainText(doc.Inlines(1)))
		}
	}
	return item.title
}

// translateHeadings has the headings in view of the outline translated with the
// document.
func (d *preview) translateHeadings(items func() []mdOutlineItem, list *ui.ListElement[string, string]) {
	tr := &d.fp.translation
	tr.headings = func() []mdOutlineItem {
		all := items()
		first, last := list.Visible()
		return all[min(first, len(all)):min(last, len(all))]
	}
	ui.OnCleanup(func() { tr.headings = nil })
}

// translationButton turns the translation of the document on or off.
func (d *preview) translationButton() {
	live.Show(func() bool { return d.ex.translationOffered(d.fp) }, func() {
		tr := &d.fp.translation
		label := live.Of(func() string {
			return pick(tr.active(), d.tx.FilePreviewShowOriginal(), d.tx.ChatTransActionTranslate())
		})
		d.tool(tool{key: "fp-translate-" + d.id, icon: kit.GlobeIcon, label: label, on: tr.active, click: func() {
			kit.PlayTouchHapticSelection()
			tr.toggle()
		}}).Tooltip(label)
	})
}

// translationBar holds how the translation reads and how far it is.
func (d *preview) translationBar() {
	tr, tx := &d.fp.translation, d.tx
	live.Show(func() bool { return d.ex.translationOffered(d.fp) && tr.active() }, func() {
		only := func() bool { return d.ex.translationOnly(d.fp.serverID) }
		choose := func(only bool) func() { return func() { d.ex.docTranslationOnly = &only } }
		ui.Row().Key("fp-translate-bar-"+d.id).Style(s.MinHeight(kit.WorkspaceControlSize(32)), s.NoShrink(true), s.Padding(4, 10, 4, 14), s.Gap(8)).Children(func() {
			d.modeSwitch("fp-translate-seg-", func() {
				d.mode("fp-translate-both-", tx.ExtTransModeBilingual(), func() bool { return !only() }, choose(false))
				d.mode("fp-translate-only-", tx.FilePreviewTranslationOnly(), only, choose(true))
			})
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(6), s.Justify(s.End)).Children(d.translationStatus)
			live.Show(func() bool { return len(tr.pieces) > 0 && tr.asking == 0 && tr.failed == 0 && tr.errText == "" }, func() {
				kit.LeafAction(d.p, d.p.Muted, "fp-translate-again-"+d.id, kit.RefreshIcon, tx.FilePreviewTranslateAgain(), tr.again)
			})
		})
		d.hairline(0.85)
		d.translationError()
	})
}

func (d *preview) translationStatus() {
	type status struct {
		asks   bool
		failed int
	}
	tr := &d.fp.translation
	live.From(func() status {
		if tr.errText != "" {
			return status{}
		}
		return status{tr.asking > 0, tr.failed}
	}, func(now status) {
		say := func(text string) {
			line(text, kit.FontCaption, s.TextColor(d.p.Muted), s.MinWidth(0), s.Shrink(1)).Role(ui.RoleStatus).Tooltip(text)
		}
		switch {
		case now.asks:
			kit.RenderPixelOrbitSpinner(12, d.t.Dark, d.p, d.still)
			say(d.tx.ChatTransTranslating())
		case now.failed > 0:
			say(d.tx.FilePreviewTranslationMissed(now.failed))
			d.translationAction("fp-translate-retry-", d.tx.AgentRetryAction(), tr.retry)
		}
	})
}

// translationError says why nothing more is being translated, on a line of its
// own so that a narrow panel shows it too.
func (d *preview) translationError() {
	tr, p := &d.fp.translation, d.p
	live.From(func() string { return tr.errText }, func(why string) {
		if why == "" {
			return
		}
		text := d.tx.ChatTransInputFailedFmt(why)
		ui.Row().Key("fp-translate-error-"+d.id).Style(s.NoShrink(true), s.MinHeight(32), s.Padding(5, 10, 5, 14), s.Gap(6), s.Background(p.DangerContainer)).Children(func() {
			ui.Text(text).Style(s.FontSize(kit.FontCaption), s.TextColor(p.DangerOnContainer), s.MaxLines(2), s.Grow(1), s.MinWidth(0)).Role(ui.RoleAlert).Tooltip(text)
			d.translationAction("fp-translate-retry-", d.tx.AgentRetryAction(), tr.retry)
			d.translationAction("fp-translate-settings-", d.tx.ChatTransSettings(), func() {
				d.ex.host.OpenTranslationSettings(kit.NormalizeServerID(tr.serverID))
			})
		})
	})
}

func (d *preview) translationAction(key, label string, do func()) {
	ui.ButtonBase().Key(key+d.id).Label(label).Style(s.Height(kit.WorkspaceControlSize(22)), s.Padding(0, 8), s.Radius(6), s.NoShrink(true),
		s.Background(d.p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(d.p.Border), kit.Hovered(s.Background(d.p.Hover)), s.Pressed(s.Background(d.p.Pressed)),
	).OnClick(do).Children(func() { line(label, kit.FontCaption, s.FontWeight(kit.WeightMedium), s.TextColor(d.p.Text)) })
}
