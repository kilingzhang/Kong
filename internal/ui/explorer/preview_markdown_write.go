package explorer

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// maxFormattedEdit is how long a Markdown file can be to be changed in the
// rendered view. A longer one is changed as source, which stays quick.
const maxFormattedEdit = 128 << 10

func (fp *filePreviewPane) canWriteFormatted() bool {
	return fp.kind == fileKindMarkdown && fp.edState.Buffer != nil && fp.edState.Buffer.Len() <= maxFormattedEdit
}

// writesFormatted reports whether the file is being changed in the rendered view.
func (fp *filePreviewPane) writesFormatted() bool {
	return fp.kind == fileKindMarkdown && fp.edit.editing && fp.mdView.mdPreviewMode && fp.mdView.formatted
}

// carryMarkdownScroll has the view that shows next, for reading or for writing,
// go on about where this one is.
func (fp *filePreviewPane) carryMarkdownScroll() {
	at := &fp.mdView.mdScroll
	if fp.mdView.carry = (fpMarkdownCarry{}); at.MaxY > 0 {
		fp.mdView.carry = fpMarkdownCarry{part: at.Y / at.MaxY, frames: 4}
	}
}

func (fp *filePreviewPane) settleMarkdownScroll(c *ui.Context) {
	carry := &fp.mdView.carry
	if carry.frames == 0 {
		return
	}
	if carry.frames--; carry.frames < 3 { // the first frame lays it out
		fp.mdView.mdScroll.Y = carry.part * fp.mdView.mdScroll.MaxY
	}
	c.Invalidate()
}

// renderFilePreviewMarkdownWriting is a Markdown file while it is changed,
// formatted as it is written, in the column it is read in.
func (ex *Controller) renderFilePreviewMarkdownWriting(c *ui.Context, args filePreviewViewArgs) {
	fp, blockID := args.fp, args.blockID
	padX := float32(22)
	if ex.host.IsCompactViewport() {
		padX = 14
	}
	theme := fp.markdownViewOptionsFor(c, args.t, ex, blockID, false, false).Theme
	fp.settleMarkdownScroll(c)
	wrap := ui.Box(c.Key("fp-md-wrap-" + blockID)).Grow(1).MinHeight(0).MinWidth(0).Bind(&fp.mdView.mdVirtual.viewportHandle)
	room := fp.mdView.mdVirtual.viewportHandle.Bounds(c).H
	wrap.Children(func() {
		ui.Scroll(c.Key("fp-md-write-" + blockID)).Fill().TrackScroll(&fp.mdView.mdScroll).Children(func() {
			ui.Row(c).FillWidth().Justify(ui.Center).Padding(18, padX, 24, padX).Children(func() {
				ui.Column(c).Grow(1).MaxWidth(ex.host.FilePreviewMarkdownMaxWidth(args.paneW)).MinWidth(0).Children(func() {
					fp.mdView.writing.RenderBuffer(c, fp.edState.Buffer, kit.MarkdownFieldOpts{
						Theme: theme, Label: kit.RemotePathBase(fp.path), MinHeight: room - 42, // the whole page takes a press
						Key: func(k ui.InputEvent) bool {
							if k.Key != ui.KeyS || k.Mods != ui.Cmd {
								return false
							}
							fp.saveEdit(ex)
							return true
						},
					})
				})
			})
		})
	})
}
