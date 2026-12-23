package explorer

import (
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

func (ex *Controller) renderNotebookPreviewView(c *ui.Context, args notebookPreviewViewArgs) {
	t, p, tx, blockID, serverID, path, data, state :=
		args.t, args.p, args.tx, args.blockID, args.serverID, args.path, args.data, args.state
	if data == nil || len(data.Cells) == 0 {
		ex.renderEmptyCard(c, p, tx, kit.FileDocIcon, tx.FilePreviewNotebookEmpty(), "", nil)
		return
	}
	if state == nil {
		return
	}
	// Keep notebook options independent of the pane's standalone Markdown state.
	remoteFS := ex.host.UsesGatewayFS(serverID)
	nbDir := kit.RemotePathDir(path)
	options := markdown.Options{ShareSelection: false, Theme: &markdown.Theme{
		Font: ex.host.UIFontFamily(), CodeFont: ex.host.MonoFontFamily(), FontSize: ex.host.ContentFontSize(), LineHeight: ex.host.ProseLineHeight(),
	}, LoadImage: ex.host.NewMarkdownImageLoader(serverID, nbDir, remoteFS)}
	ex.host.ConfigureMarkdownMediaBlock(&options, serverID, blockID, nbDir, remoteFS, nil)
	nbServices := c.Services()
	ex.host.ConfigureMarkdownRichTokens(&options, func() ui.Services { return nbServices }, func() locales.Messages { return tx }, t.Dark, p)
	ui.Column(c.Key("fp-notebook-" + blockID)).Fill().MinHeight(0).MinWidth(0).Children(func() {
		sc := ui.Scroll(c.Key("fp-notebook-scroll-" + blockID)).Grow(1).MinHeight(0).MinWidth(0).TrackScroll(&state.Scroll)
		scViewH := sc.LayoutBounds().H
		sc.Children(func() {
			nbCol := ui.Column(c.Key("fp-notebook-col-" + blockID)).FillWidth().MinWidth(0).Padding(13).Gap(13).Selectable()
			ex.host.AttachPanelSelectable(c, previewHostBlockID(blockID), ex.selectionSource(blockID, "file"), nbCol)
			colW := nbCol.LayoutBounds().W
			nbCol.Children(func() {
				sectionY := float32(13)
				if data.Title != "" {
					ui.Text(c, data.Title).Font(ex.host.UIFontFamily()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Muted)
					sectionY += 32
				}
				renderCell := func(cellIdx int) {
					cell := data.Cells[cellIdx]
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
							ui.Text(c, strconv.Itoa(cell.Index)).Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).TextColor(p.Tertiary)
							kit.RenderToolCardBadge(c, p.SurfaceSubtle, p.Border, p.Muted, kind, false)
						})
						ui.Box(c.Key(key+"-source")).FillWidth().MinWidth(0).Padding(13).Radius(8).Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
							if cell.Kind == "markdown" {
								workbench.RenderMarkdown(c, cell.Source, &options, false)
							} else {
								ex.renderNotebookCode(c, t, p, cell.Source, data.Language)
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
								ui.Text(c, tx.FilePreviewNotebookOutput()).Font(ex.host.UIFontFamily()).FontSize(kit.FontCaption).TextColor(tone)
								if output.Text != "" {
									ui.Text(c, output.Text).Font(ex.host.MonoFontFamily()).FontSize(kit.FontLabel).LineHeight(1.5).TextColor(tone)
								}
								if output.Image != nil {
									w, h := ui.ImageSize(output.Image)
									dispW, dispH := kit.FitMediaBoxSize(w, h, 640, 460)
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
				if len(data.Cells) > 16 && scViewH > 0 {
					kit.RenderVirtualChunks(c, kit.VirtualChunkOpts{
						CacheKey:  "nb-vchunk-" + blockID,
						KeySig:    path + "-" + strconv.Itoa(len(data.Cells)) + "-" + strconv.Itoa(int(colW)),
						Total:     len(data.Cells),
						ChunkSize: 4,
						ScrollY:   state.Scroll.Y,
						SectionY:  sectionY,
						ViewH:     scViewH,
						Gap:       13,
						FillWidth: true,
						EstRowH: func(cellIdx int) float32 {
							cell := data.Cells[cellIdx]
							lines := max(1, strings.Count(cell.Source, "\n")+1)
							h := float32(60) + float32(min(lines, 40))*18
							for _, o := range cell.Outputs {
								if o.Text != "" {
									h += float32(36) + float32(min(strings.Count(o.Text, "\n")+1, 20))*17
								}
								if o.Image != nil {
									h += 220
								}
							}
							return min(h, 1200)
						},
						RenderRow: renderCell,
					})
				} else {
					for idx := range data.Cells {
						renderCell(idx)
					}
				}
			})
		})
		ui.Text(c, tx.FilePreviewStatusCells(len(data.Cells))).Font(ex.host.UIFontFamily()).FontSize(kit.FontCaption).TextColor(p.Tertiary).Padding(5, 13)
	})
}

func (ex *Controller) renderNotebookCode(c *ui.Context, t *ui.Theme, p kit.Palette, source, language string) {
	extension := map[string]string{"python": "py", "javascript": "js", "typescript": "ts", "julia": "jl", "ruby": "rb", "rust": "rs", "bash": "sh", "shell": "sh"}[strings.ToLower(language)]
	if extension == "" {
		extension = strings.ToLower(language)
	}
	lang := editor.LanguageFor("cell." + extension)
	theme := kit.AppEditorTheme(t, p)
	var lexState uint64
	ui.Column(c).FillWidth().MinWidth(0).Children(func() {
		for _, line := range strings.Split(source, "\n") {
			spans, next := kit.TokenizeLine(lang, theme, lexState, line, p.Text)
			lexState = next
			ui.RichText(c, spans...).Font(ex.host.MonoFontFamily()).FontSize(kit.FontLabel).LineHeight(1.5).MinWidth(0)
		}
	})
}
