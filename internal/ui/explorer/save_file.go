package explorer

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

func listItems(menu *ui.Menu, items []kit.ActionSheetItem) {
	for _, item := range items {
		menu.Item(item.Label).OnClick(item.Run)
	}
}

// saveButton is a button that saves the file: at once where there is one way
// to, and else from a menu. It shows only for a file that can be saved. button
// makes it with the name of that way, or a name for all of them.
func (d *preview) saveButton(key string, button func(name string) ui.Element) {
	live.From(func() int { return len(d.ex.saveItems(d.fp)) }, func(ways int) {
		switch ways {
		case 0:
		case 1:
			button(d.ex.saveItems(d.fp)[0].Label).OnClick(func() {
				if items := d.ex.saveItems(d.fp); len(items) > 0 {
					items[0].Run()
				}
			})
		default:
			d.menu(button(d.tx.SaveFileDownload()), key, d.tx.SaveFileDownload(), func() []kit.ActionSheetItem { return d.ex.saveItems(d.fp) })
		}
	})
}
