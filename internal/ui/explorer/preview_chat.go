package explorer

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// reads lets the text of el be selected, and taken over into the chat.
func (d *preview) reads(el ui.Element, kind string) {
	d.ex.host.AttachPanelSelectable(d.host, d.source(kind), el.Selectable())
}

// source describes a selection made in the preview.
func (d *preview) source(kind string) kit.TextSelectionSource {
	return kit.TextSelectionSource{Kind: kind, FilePath: d.fp.path, ServerID: d.fp.serverID}
}

func (d *preview) addFileToChat() {
	src := d.source("file")
	src.IsDir = d.fp.kind == fileKindDirectory
	d.ex.host.AddToChat(d.host, src, "")
}

// addToChatItems offers the selection, when there is one, and the file.
func (d *preview) addToChatItems(menu *ui.Menu) {
	if !d.ex.host.CanAddToChat(d.host) {
		return
	}
	if src, text, ok := d.ex.host.PanelSelection(d.host); ok {
		menu.Item(d.tx.FilePreviewAddSelectionToChat()).OnClick(func() { d.ex.host.AddToChat(d.host, src, text) })
	}
	menu.Item(d.tx.FilePreviewAddFileToChat()).OnClick(d.addFileToChat)
}
