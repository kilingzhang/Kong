package explorer

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// saveItems are the ways to save the file on screen to the device in hand, also
// one that the view cannot show.
func (ex *Controller) saveItems(fp *filePreviewPane) []kit.ActionSheetItem {
	if fp.path == "" || fp.turnDiffSessionID != "" {
		return nil
	}
	switch fp.kind {
	case fileKindEmpty, fileKindNotFound, fileKindDirectory:
		return nil
	}
	return ex.host.FileSaveItems(kit.NormalizeServerID(fp.serverID), fp.path)
}

func addSaveItems(menu *ui.Menu, items []kit.ActionSheetItem) {
	for _, item := range items {
		if menu.Item(item.Label).Chosen() {
			item.Run()
		}
	}
}

// saveMenuItems are saveItems for the menu of the bar.
func (ex *Controller) saveMenuItems(fp *filePreviewPane) []filePreviewOverflowItem {
	var items []filePreviewOverflowItem
	for _, item := range ex.saveItems(fp) {
		items = append(items, filePreviewOverflowItem{label: item.Label, run: item.Run})
	}
	return items
}

// renderSaveAction is the bar's button that saves the file: at once where there
// is one way to, and else from a menu.
func (ex *Controller) renderSaveAction(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	key, items := "fp-save-copy-"+blockID, ex.saveMenuItems(fp)
	switch len(items) {
	case 0:
	case 1:
		kit.LeafAction(c, p, p.Muted, key, kit.SaveIcon, items[0].label, items[0].run)
	default:
		btn := ex.previewMenuButton(c, p, key, kit.SaveIcon, tx.SaveFileDownload())
		ex.attachPreviewMenu(c, p, btn, key, tx.SaveFileDownload(), items)
	}
}

// renderSaveButton offers to save the file where the view shows nothing of it.
func (ex *Controller) renderSaveButton(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	key, items := "fp-save-shown-"+blockID, ex.saveMenuItems(fp)
	if len(items) == 0 {
		return
	}
	btn := kit.PreviewShellButton(c, p, key, kit.SaveIcon, tx.SaveFileDownload())
	if len(items) == 1 {
		btn.OnClick(items[0].run)
		return
	}
	ex.attachPreviewMenu(c, p, btn, key, tx.SaveFileDownload(), items)
}
