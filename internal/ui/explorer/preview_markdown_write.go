package explorer

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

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
	md := &fp.mdView
	md.carry = -1
	if most := md.mdScroll.MaxY(); most > 0 {
		md.carry = md.mdScroll.Y() / most
	}
	md.mdScroll = new(ui.ScrollState)
}

// writing is a Markdown file while it is changed, formatted as it is written, in
// the column that it is read in.
func (d *preview) writing() {
	fp, scroll, padX := d.fp, d.fp.mdView.mdScroll, mdPadX()
	theme := d.markdownOptions(mdSetting{root: fp.projectRoot}).Theme
	ui.Box().Key("fp-md-wrap-"+d.id).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0)).Children(func() {
		space := kit.Space()
		ui.ScrollView().TrackScroll(scroll).Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Align(s.Stretch), s.Padding(mdTop, padX, mdFoot, padX),
				s.MinHeight(func() float32 { return space().Height })). // the whole page takes a press
				Children(func() {
					ui.Column().Style(s.Grow(1), s.MaxWidth(d.columnW), s.MinWidth(0)).Children(func() {
						fp.mdView.writing.RenderBuffer(fp.edState.Buffer, kit.MarkdownFieldOpts{
							Theme: theme, Label: kit.RemotePathBase(fp.path),
							Key: func(ev editor.InputEvent) bool { return fp.saves(d.ex, ev) },
						}).Style(s.Grow(1))
					})
				})
		})
	})
	d.goesOn(scroll)
}
