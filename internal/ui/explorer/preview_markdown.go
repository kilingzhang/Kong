package explorer

import (
	"net/url"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	// mdTop and mdFoot are the room above and below a document, and mdAbove
	// what stays above a heading that a link leads to.
	mdTop, mdFoot, mdAbove = 18, 24, 12
	// mdCardGap is below the cards that stand over a document.
	mdCardGap = 18
	// mdTableEdge stays free beside a table that spreads into the margins.
	mdTableEdge = 12
	// mdRowHeight is about how high a part is before it is laid out.
	mdRowHeight = 90
	// mdLinksKept is how many names in code the pane remembers the files of.
	mdLinksKept = 4096
)

// mdCard is something about a document that stands above it.
type mdCard uint8

const (
	mdNoCard mdCard = iota
	mdHeaderCard
	mdContextCard
)

// mdRow is a card or a part of the document.
type mdRow struct {
	card mdCard
	part *mdPart
	nth  int // of the parts that say the same
	// top and foot are the room above and below.
	top, foot float32
}

// mdRowKey tells one row from another. A part keeps its row where the text
// around it changes, and a document of one part where its own does.
type mdRowKey struct {
	card mdCard
	text string
	nth  int
}

func (r mdRow) key() mdRowKey {
	if r.part == nil || r.part.whole {
		return mdRowKey{card: r.card}
	}
	return mdRowKey{text: r.part.text, nth: r.nth}
}

// texts is what the row of a part says, for a selection of the whole document.
func (k mdRowKey) texts() []string {
	if k.text == "" {
		return nil
	}
	return []string{plainMarkdown(k.text)}
}

// mdSetting is what a document is made anew for: its links and pictures are
// found in another way.
type mdSetting struct {
	looks             int
	root              string
	remote, connected bool
	translate         bool
	// parts says that it is more than one text.
	parts bool
}

// followMarkdown reads the text again as it changes. It runs before what draws
// it, and before what offers its translation.
func (d *preview) followMarkdown() {
	live.Sync(func() {
		fp := d.fp
		if fp.kind != fileKindMarkdown || !fp.mdView.mdPreviewMode {
			return
		}
		if text := fp.markdownPreviewText(); fp.mdView.doc == nil || fp.mdView.doc.source != text {
			fp.mdView.doc = newMarkdownDoc(text)
		}
		if d.ex.translates(fp) {
			fp.translation.follow(fp, fp.mdView.doc.text)
		}
	})
}

// mdPage is a Markdown document on screen.
type mdPage struct {
	*preview
	list *ui.ListElement[mdRowKey, mdRowKey]
	opts *markdown.Options
	padX float32
	// whole is the view of a document that is one part.
	whole *markdown.ViewElement
	// translated is set where the document can be translated.
	translated *reading
}

func (d *preview) markdown() {
	host, fp := d.ex.host, d.fp
	live.From(func() mdSetting {
		return mdSetting{
			looks: fp.mdView.looks, root: fp.projectRoot, remote: host.UsesGatewayFS(fp.serverID),
			connected: host.HasControlBackendFor(fp.serverID), translate: d.ex.translationOffered(fp),
			parts: len(fp.mdView.doc.parts) > 1,
		}
	}, func(at mdSetting) {
		pg := &mdPage{preview: d, opts: d.markdownOptions(at), padX: mdPadX()}
		pg.opts.Theme.TableBleed = pg.besideColumn
		if at.translate {
			pg.translated = &reading{}
			pg.translated.starts(d, pg.opts)
		}
		pg.show()
	})
}

// mdPadX is the room beside a document.
func mdPadX() float32 { return pick[float32](kit.IsPhoneWorkspace(), 14, 22) }

// columnW is how wide a column of text may be.
func (d *preview) columnW() float32 { return d.ex.host.FilePreviewMarkdownMaxWidth(d.paneW()) }

func (pg *mdPage) show() {
	md, rows := &pg.fp.mdView, live.Memo(pg.rows)
	scroll := md.mdScroll
	kit.RenderResizeSmoothSurface("fp-md-wrap-"+pg.id, func() bool { return true }, kit.ResizeSmoothWebViewOpts{}, func() ui.Element {
		pg.list = live.Rows(rows, mdRow.key, pg.row).EstimatedRowHeight(mdRowHeight).RowText(mdRowKey.texts).Style(s.Padding(0))
		if rd := pg.translated; rd != nil {
			rd.list = pg.list
			pg.list.HoldRow(rd.holds)
		}
		el := pg.list.TrackScroll(scroll)
		if pg.opts.ShareSelection {
			// A selection goes on from part to part.
			pg.reads(el.CopyData(func(parts []ui.SelectedText) transfer.Data {
				if slices.ContainsFunc(parts, func(t ui.SelectedText) bool { return !t.Element.Valid() }) {
					return md.doc.copied() // all of it, with what is not on screen
				}
				return markdown.CopyData(parts)
			}), "file")
		}
		return el
	})
	pg.goesOn(scroll)
	live.Sync(func() {
		if md.jump != "" {
			pg.jump(md.jump)
			md.jump = ""
		}
	})
}

// goesOn has a view start where the one before it was (carryMarkdownScroll).
func (d *preview) goesOn(scroll *ui.ScrollState) {
	md := &d.fp.mdView
	ui.Watch(scroll.MaxY, func(most, _ float32) {
		if md.carry >= 0 && most > 0 {
			scroll.ScrollTo(0, md.carry*most)
			md.carry = -1
		}
	})
}

// besideColumn is the room beside the text that a wide table may take.
func (pg *mdPage) besideColumn() float32 {
	view := pg.list.Size().Get().Width
	return max(0, (view-min(pg.columnW(), max(160, view-2*pg.padX)))/2-mdTableEdge)
}

func (pg *mdPage) rows() []mdRow {
	fp, doc := pg.fp, pg.fp.mdView.doc
	var rows []mdRow
	card := func(shown bool, card mdCard) {
		if shown {
			rows = append(rows, mdRow{card: card, foot: mdCardGap})
		}
	}
	card(fp.frontMatter != nil, mdHeaderCard)
	card(fp.agentContext != nil, mdContextCard)
	seen := map[string]int{}
	for i, part := range doc.parts {
		row := mdRow{part: part, nth: seen[part.text]}
		seen[part.text]++
		if gap := doc.gap(i, pg.opts.Theme); i > 0 {
			// A link to a heading leads to the top of its row.
			row.top = min(gap, mdAbove)
			rows[len(rows)-1].foot = gap - row.top
		}
		rows = append(rows, row)
	}
	if len(rows) > 0 {
		rows[0].top, rows[len(rows)-1].foot = mdTop, mdFoot
	}
	return rows
}

func (pg *mdPage) row(key mdRowKey, row func() mdRow, r ui.ListRow) {
	ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.PaddingX(pg.padX),
		s.PaddingTop(live.Of(func() float32 { return row().top })), s.PaddingBottom(live.Of(func() float32 { return row().foot })),
	).Children(func() {
		ui.Column().Style(s.Grow(1), s.MaxWidth(pg.columnW), s.MinWidth(0)).Children(func() {
			if pg.translated != nil {
				pg.translated.row = r
			}
			switch {
			case key.card == mdHeaderCard:
				pg.headerCard()
			case key.card == mdContextCard:
				pg.contextCard()
			case key.text != "":
				markdown.View(key.text, pg.opts)
			default:
				pg.whole = markdown.View(live.Of(func() string { return row().part.text }), pg.opts)
				pg.reads(pg.whole.Element, "file")
			}
		})
	})
}

// jump goes to a heading.
func (pg *mdPage) jump(slug string) {
	doc := pg.fp.mdView.doc
	i := doc.part(slug)
	switch {
	case i < 0:
	case doc.parts[i].whole:
		if pg.whole != nil {
			pg.whole.ScrollToAnchor(slug)
		}
	default:
		cards := len(pg.rows()) - len(doc.parts)
		pg.list.ScrollTo(cards+i, s.Start, ui.Smooth)
	}
}

func (m *fpMarkdownViewState) jumpTo(slug string) { m.jump = slug }

// markdownOptions are how the document shows, and what its links do.
func (d *preview) markdownOptions(at mdSetting) *markdown.Options {
	host, fp, compact := d.ex.host, d.fp, kit.IsPhoneWorkspace()
	th := &markdown.Theme{
		Font: host.UIFontFamily(), CodeFont: host.MonoFontFamily(), FontSize: host.ContentFontSize(), LineHeight: host.ProseLineHeight(),
	}
	kit.ApplyMarkdownReadingTheme(th, kit.MarkdownDocument, d.t.Dark, compact, d.p.Text, d.tones.CardBorder)
	if compact {
		th.CodeSize = 0.86
	}
	opts := &markdown.Options{
		Theme: th, WrapCode: compact, ShareSelection: at.parts,
		Code: map[string]func(*markdown.CodeBlockView){"mermaid": func(b *markdown.CodeBlockView) { d.ex.renderMermaidBlock(d.p, b) }},
	}
	folder := kit.RemotePathDir(fp.path)
	d.markdownLinks(opts, at, kit.FirstNonEmptyString(folder, at.root))
	host.ConfigureMarkdownRichTokens(opts)
	host.ConfigureMarkdownCodeBlock(opts, d.id)
	opts.LoadImage = host.NewMarkdownImageLoader(fp.serverID, folder, at.remote)
	host.ConfigureMarkdownMediaBlock(opts, fp.serverID, d.id, kit.FirstNonEmptyString(folder, at.root), at.remote, func() string {
		// A picture opens with the others of the whole document beside it.
		if at.parts {
			return fp.mdView.doc.text
		}
		return ""
	})
	return opts
}

// codeLink is what a name in code stands for.
type codeLink struct {
	url string
	ok  bool
}

// markdownLinks has names of files in a document, and its links, lead to files
// in folder or else in the project.
func (d *preview) markdownLinks(opts *markdown.Options, at mdSetting, folder string) {
	ex, fp := d.ex, d.fp
	probe := func(path string) (pathfmt.PathStat, bool) {
		return ex.host.CachedPathForServer(pick(at.remote, fp.serverID, kit.LocalServerID), path)
	}
	resolver := kit.TextLinkResolver{Roots: []string{folder, at.root}, Remote: at.remote, Probe: probe}
	opts.CodeLink = func(code string) (string, bool) {
		if known, ok := fp.mdView.codeLinks[code]; ok {
			return known.url, known.ok
		}
		found, ok, pending := resolver.Resolve(code)
		if !pending && len(fp.mdView.codeLinks) < mdLinksKept {
			if fp.mdView.codeLinks == nil {
				fp.mdView.codeLinks = map[string]codeLink{}
			}
			fp.mdView.codeLinks[code] = codeLink{found, ok}
		}
		return found, ok
	}
	resolve := func(dest string) (kit.FilePreviewTarget, bool) {
		target, ok := kit.ParseHostFilePreviewTarget(dest, folder, at.remote)
		if !ok || at.root == "" || at.root == folder {
			return target, ok
		}
		if stat, pending := probe(target.Path); pending || stat.Kind != pathfmt.PathMissing {
			return target, true
		}
		if other, ok := kit.ParseHostFilePreviewTarget(dest, at.root, at.remote); ok {
			if stat, pending := probe(other.Path); stat.Kind != pathfmt.PathMissing || at.remote && pending {
				return other, true
			}
		}
		return target, true
	}
	// outside opens a link in this computer's own browser or app, and reports
	// false for what only Kong can show.
	outside := func(dest string) bool {
		if target, ok := resolve(dest); ok {
			if !ex.host.CanOpenInLocalHostShell(fp.serverID) || !ex.host.RuntimeReady() {
				return false
			}
			go func() { _ = mygo.Shell.OpenPath(target.Path) }()
			return true
		}
		if !ex.host.WebLinkWorksOutside(fp.serverID, dest) {
			return false
		}
		ui.Current().OpenURL(strings.TrimSpace(dest))
		return true
	}
	opts.LinkMenu = func(menu *ui.Menu, dest string) {
		if kit.ControlClick(ui.Current().Modifiers()) && outside(dest) {
			menu.Nothing()
			return
		}
		menu.EditItems()
	}
	opts.OnLink = func(dest string) bool {
		if slug, ok := strings.CutPrefix(dest, "#"); ok {
			fp.mdView.jumpTo(slug)
			return true
		}
		if dest == "" || kit.OpensOutside(ui.Current().Modifiers()) && outside(dest) {
			return true
		}
		if target, ok := resolve(dest); ok {
			ex.followPreviewLink(d.id, fp, target)
			return true
		}
		if ex.host.OpenInternalBrowserURL(d.host, fp.serverID, dest) {
			return true
		}
		if u, err := url.Parse(strings.TrimSpace(dest)); err == nil && strings.EqualFold(u.Scheme, "mailto") && ex.host.RuntimeReady() {
			go func() { _ = mygo.Shell.OpenExternal(u.String()) }()
		}
		return true
	}
}
