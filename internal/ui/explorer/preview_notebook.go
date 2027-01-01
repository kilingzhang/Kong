package explorer

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/previewfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/workbench"
)

type (
	notebookPreviewData = previewfmt.NotebookData
	notebookUIState     = previewfmt.NotebookUIState
)

func parseNotebookPreview(text string) *notebookPreviewData { return previewfmt.ParseNotebook(text) }

// notebook shows the cells of a notebook with what they put out.
func (d *preview) notebook() {
	p, tx, fp := d.p, d.tx, d.fp
	live.View(func() {
		data := live.Which(func() *notebookPreviewData { return fp.richView.notebookData })
		if data == nil || len(data.Cells) == 0 {
			kit.RenderFilePreviewEmptyCard(p, kit.FileDocIcon, tx.FilePreviewNotebookEmpty(), "", nil)
			return
		}
		opts := d.notebookMarkdown()
		// The title, when there is one, is a row above the first cell.
		const title = -1
		var rows []int
		if data.Title != "" {
			rows = append(rows, title)
		}
		for i := range data.Cells {
			rows = append(rows, i)
		}
		ui.Column().Key("fp-notebook-"+d.id).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0)).Children(func() {
			list := ui.List(rows, func(i int) int { return i }, func(i int, _ ui.ListRow) {
				if i == title {
					ui.Text(data.Title).Style(d.uiFont(), s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Muted))
					return
				}
				d.notebookCell(data, i, opts)
			}).EstimatedRowHeight(180).RowStyle(s.PaddingBottom(13)).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Padding(13, 13, 0, 13))
			d.reads(list.Key("fp-notebook-scroll-"+d.id).TrackScroll(fp.richView.notebookUI.Scroll), "file")
			ui.Text(tx.FilePreviewStatusCells(len(data.Cells))).Style(d.uiFont(), s.FontSize(kit.FontCaption), s.TextColor(p.Tertiary), s.Padding(5, 13), s.NoShrink(true))
		})
	})
}

// notebookMarkdown is how the written cells look.
func (d *preview) notebookMarkdown() *markdown.Options {
	host, server, dir := d.ex.host, d.fp.serverID, kit.RemotePathDir(d.fp.path)
	remote := host.UsesGatewayFS(server)
	theme := &markdown.Theme{
		Font: host.UIFontFamily(), CodeFont: host.MonoFontFamily(), FontSize: host.ContentFontSize(), LineHeight: host.ProseLineHeight(),
		Headings: markdown.DefaultTheme(d.t).Headings,
	}
	kit.HeadingLines(theme)
	opts := &markdown.Options{Theme: theme, LoadImage: host.NewMarkdownImageLoader(server, dir, remote)}
	host.ConfigureMarkdownMediaBlock(opts, server, d.id, dir, remote, nil)
	host.ConfigureMarkdownRichTokens(opts)
	return opts
}

func (d *preview) notebookCell(data *notebookPreviewData, i int, opts *markdown.Options) {
	p, tx, cell := d.p, d.tx, data.Cells[i]
	box := func(bg s.Color) ui.Element {
		return ui.Column().Style(s.MinWidth(0), s.Padding(13), s.Gap(8), s.Radius(8), s.Background(bg), s.BorderWidth(0.5), s.BorderColor(p.Border))
	}
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8)).Children(func() {
		kind := tx.FilePreviewNotebookRaw()
		switch cell.Kind {
		case "code":
			kind = tx.FilePreviewNotebookCode()
		case "markdown":
			kind = tx.FilePreviewNotebookMarkdown()
		}
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.Text(strconv.Itoa(cell.Index)).Style(d.monoFont(), s.FontSize(kit.FontCaption), s.TextColor(p.Tertiary))
			kit.RenderToolCardBadge(p.SurfaceSubtle, p.Border, p.Muted, kind, false)
		})
		box(p.SurfaceSubtle).Children(func() {
			if cell.Kind == "markdown" {
				workbench.ShowMarkdown(func() string { return cell.Source }, opts)
			} else {
				d.notebookCode(cell.Source, data.Language)
			}
		})
		for _, out := range cell.Outputs {
			tone, bg := p.Muted, p.SurfaceSubtle
			if out.Error {
				tone, bg = p.Danger, p.Danger.Alpha(0.06)
			}
			box(bg).Children(func() {
				ui.Text(tx.FilePreviewNotebookOutput()).Style(d.uiFont(), s.FontSize(kit.FontCaption), s.TextColor(tone))
				if out.Text != "" {
					ui.Text(out.Text).Style(d.monoFont(), s.FontSize(kit.FontLabel), s.LineHeight(1.5), s.TextColor(tone))
				}
				if out.Image == nil {
					return
				}
				w, h := ui.ImageSize(out.Image)
				img := ui.Image(func() ui.ImageSource { return out.Image }).Fit(ui.Contain).Style(s.Radius(8), s.MaxWidth(s.Percent(100)), s.MaxHeight(460), s.AlignSelf(s.Start))
				if showW, showH := kit.FitMediaBoxSize(w, h, 640, 460); showW > 0 && showH > 0 {
					img.Style(s.Width(showW), s.Height(s.Auto), s.MaxHeight(showH), s.AspectRatio(w/h))
				}
			})
		}
	})
}

// notebookLanguages are the endings of files in the languages that notebooks
// name.
var notebookLanguages = map[string]string{
	"python": "py", "javascript": "js", "typescript": "ts", "julia": "jl", "ruby": "rb", "rust": "rs", "bash": "sh", "shell": "sh",
}

func (d *preview) notebookCode(source, language string) {
	language = strings.ToLower(language)
	lang := editor.LanguageFor("cell." + kit.FirstNonEmptyString(notebookLanguages[language], language))
	theme, state := kit.AppEditorTheme(d.t, d.p), uint64(0)
	ui.Column().Style(s.MinWidth(0)).Children(func() {
		for text := range strings.SplitSeq(source, "\n") {
			var spans []ui.Span
			spans, state = kit.TokenizeLine(lang, theme, state, text, d.p.Text)
			ui.Spans(spans).Style(d.monoFont(), s.FontSize(kit.FontLabel), s.LineHeight(1.5), s.MinWidth(0))
		}
	})
}
