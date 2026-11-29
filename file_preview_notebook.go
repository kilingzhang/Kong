package main

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/previewfmt"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
)

type (
	notebookPreviewData = previewfmt.NotebookData
	notebookUIState     = previewfmt.NotebookUIState
)

const (
	notebookPreviewMaxText  = previewfmt.NotebookMaxText
	notebookPreviewMaxImage = previewfmt.NotebookMaxImage
)

func parseNotebookPreview(text string) *notebookPreviewData { return previewfmt.ParseNotebook(text) }

type notebookPreviewViewArgs struct {
	t        *ui.Theme
	p        kit.Palette
	tx       locales.Messages
	blockID  string
	serverID string
	path     string
	data     *notebookPreviewData
	state    *notebookUIState
}

func (a *app) renderNotebookPreviewView(c *ui.Context, args notebookPreviewViewArgs) {
	t, p, tx, blockID, serverID, path, data, state :=
		args.t, args.p, args.tx, args.blockID, args.serverID, args.path, args.data, args.state
	if data == nil || len(data.Cells) == 0 {
		a.renderFilePreviewEmptyCard(c, p, tx, kit.FileDocIcon, tx.FilePreviewNotebookEmpty(), "", nil)
		return
	}
	if state == nil {
		return
	}
	// Keep notebook options independent of the pane's standalone Markdown state.
	remoteFS := a.usesGatewayFS(serverID)
	localClient := a.activeKongdClient()
	options := markdown.Options{ShareSelection: false, Theme: &markdown.Theme{
		Font: a.uiFontFamily(), CodeFont: a.monoFontFamily(), FontSize: a.contentFontSize(), LineHeight: a.proseLineHeight(),
	}, LoadImage: a.newMarkdownImageLoader(serverID, localClient, filepath.Dir(path), remoteFS)}
	a.configureMarkdownMediaBlock(&options, serverID, blockID, filepath.Dir(path), remoteFS)
	nbServices := c.Services()
	a.configureMarkdownRichTokens(&options, func() ui.Services { return nbServices }, func() locales.Messages { return tx }, t.Dark, p)
	ui.Column(c.Key("fp-notebook-" + blockID)).Fill().MinHeight(0).MinWidth(0).Children(func() {
		ui.Scroll(c.Key("fp-notebook-scroll-" + blockID)).Grow(1).MinHeight(0).MinWidth(0).TrackScroll(&state.Scroll).Children(func() {
			nbCol := ui.Column(c.Key("fp-notebook-col-" + blockID)).FillWidth().MinWidth(0).Padding(13).Gap(13).Selectable()
			a.attachPanelSelectable(c, blockID, textSelectionSource{Kind: "file", FilePath: path}, nbCol)
			nbCol.Children(func() {
				if data.Title != "" {
					ui.Text(c, data.Title).Font(a.uiFontFamily()).FontSize(12).FontWeight(500).TextColor(p.Muted)
				}
				for _, cell := range data.Cells {
					key := "fp-notebook-cell-" + blockID + strconv.Itoa(cell.Index)
					ui.Column(c.Key(key)).FillWidth().MinWidth(0).Gap(8).Children(func() {
						kind := tx.FilePreviewNotebookRaw()
						switch cell.Kind {
						case "code":
							kind = tx.FilePreviewNotebookCode()
						case "markdown":
							kind = tx.FilePreviewNotebookMarkdown()
						}
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, strconv.Itoa(cell.Index)).Font(a.monoFontFamily()).FontSize(10.5).TextColor(p.Tertiary)
							renderToolCardBadge(c, p.SurfaceSubtle, p.Border, p.Muted, kind, false)
						})
						ui.Box(c.Key(key+"-source")).FillWidth().MinWidth(0).Padding(13).Radius(8).Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
							if cell.Kind == "markdown" {
								workbench.RenderMarkdown(c, cell.Source, &options, false)
							} else {
								a.renderNotebookCode(c, t, p, cell.Source, data.Language)
							}
						})
						for i, output := range cell.Outputs {
							tone := p.Muted
							bg := p.SurfaceSubtle
							if output.Error {
								tone = p.Danger
								bg = p.Danger.Alpha(0.06)
							}
							ui.Column(c.Key(key+"-output-"+strconv.Itoa(i))).FillWidth().MinWidth(0).Padding(13).Gap(8).Radius(8).Background(bg).Border(0.5, p.Border).Children(func() {
								ui.Text(c, tx.FilePreviewNotebookOutput()).Font(a.uiFontFamily()).FontSize(10.5).TextColor(tone)
								if output.Text != "" {
									ui.Text(c, output.Text).Font(a.monoFontFamily()).FontSize(11.5).LineHeight(1.5).TextColor(tone)
								}
								if output.Image != nil {
									w, h := ui.ImageSize(output.Image)
									dispW, dispH := fitMediaBoxSize(w, h, 640, 460)
									img := ui.Image(c, output.Image).Radius(8).Fit(ui.Contain)
									if dispW > 0 && dispH > 0 {
										img.Width(dispW).MaxWidthPercent(100).MaxHeight(dispH).AspectRatio(w / h)
									} else {
										img.MaxWidthPercent(100).MaxHeight(460)
									}
								}
							})
						}
					})
				}
			})
		})
		ui.Text(c, tx.FilePreviewStatusCells(len(data.Cells))).Font(a.uiFontFamily()).FontSize(10.5).TextColor(p.Tertiary).Padding(5, 13)
	})
}

func (a *app) renderNotebookCode(c *ui.Context, t *ui.Theme, p kit.Palette, source, language string) {
	extension := map[string]string{"python": "py", "javascript": "js", "typescript": "ts", "julia": "jl", "ruby": "rb", "rust": "rs", "bash": "sh", "shell": "sh"}[strings.ToLower(language)]
	if extension == "" {
		extension = strings.ToLower(language)
	}
	lang := editor.LanguageFor("cell." + extension)
	theme := appEditorTheme(t, p)
	var lexState uint64
	ui.Column(c).FillWidth().MinWidth(0).Children(func() {
		for _, line := range strings.Split(source, "\n") {
			spans, next := agentTokenizeLine(lang, theme, lexState, line, p.Text)
			lexState = next
			ui.RichText(c, spans...).Font(a.monoFontFamily()).FontSize(11.5).LineHeight(1.5).MinWidth(0)
		}
	})
}
