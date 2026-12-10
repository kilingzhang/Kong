package explorer

import (
	"github.com/egoist/mygo/ui"

	"kong/locales"

	"kong/internal/ui/kit"
)

// selectionSource describes a selection made in blockID's preview.
func (ex *Controller) selectionSource(blockID, kind string) kit.TextSelectionSource {
	fp := ex.ensureFilePreviewPane(blockID)
	return kit.TextSelectionSource{Kind: kind, FilePath: fp.path, ServerID: fp.serverID}
}

func (ex *Controller) addPreviewFileToChat(c *ui.Context, blockID string, fp *filePreviewPane) {
	hostID := previewHostBlockID(blockID)
	src := ex.selectionSource(blockID, "file")
	src.IsDir = fp.kind == fileKindDirectory
	ex.host.AddToChat(c, hostID, src, "")
}

// appendAddToChatMenu offers the selection, when there is one, and the file.
func (ex *Controller) appendAddToChatMenu(c *ui.Context, menu *ui.Menu, tx locales.Messages, blockID string, fp *filePreviewPane) {
	hostID := previewHostBlockID(blockID)
	if !ex.host.CanAddToChat(hostID) {
		return
	}
	if src, text, ok := ex.host.PanelSelection(hostID); ok && menu.Item(tx.FilePreviewAddSelectionToChat()).Chosen() {
		ex.host.AddToChat(c, hostID, src, text)
	}
	if menu.Item(tx.FilePreviewAddFileToChat()).Chosen() {
		ex.addPreviewFileToChat(c, hostID, fp)
	}
}
