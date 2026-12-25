package explorer

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// renderStructuredPreviewFooter draws the metadata footer of the agent
// oriented previews, which counts their events, cells, files, keys or
// tables instead of lines.
func (ex *Controller) renderStructuredPreviewFooter(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) bool {
	label := ""
	count := ""
	extra := func() {}
	switch fp.kind {
	case fileKindJSONL:
		label = "JSONL"
		if fp.richView.jsonlData != nil && !fp.partly() {
			count = tx.FilePreviewJSONLEvents(len(fp.richView.jsonlData.Events))
		}
	case fileKindNotebook:
		label = "IPYNB"
		if fp.richView.notebookData != nil {
			count = tx.FilePreviewStatusCells(len(fp.richView.notebookData.Cells))
		}
	case fileKindPatch:
		label = tx.FilePreviewPatchLabel()
		if fp.richView.patchData != nil {
			count = tx.FilePreviewPatchFiles(len(fp.richView.patchData.Files))
			adds, dels := fp.richView.patchData.Additions, fp.richView.patchData.Deletions
			extra = func() {
				if adds > 0 {
					ui.Text(c, "+"+strconv.Itoa(adds)).FontSize(kit.FontCaption).TextColor(p.Success).FontFeatures("tnum").SingleLine()
				}
				if dels > 0 {
					ui.Text(c, "-"+strconv.Itoa(dels)).FontSize(kit.FontCaption).TextColor(p.Danger).FontFeatures("tnum").SingleLine()
				}
			}
		}
	case fileKindSQLite:
		label = "SQLITE"
		if fp.richView.sqliteData != nil {
			count = tx.FilePreviewStatusTables(len(fp.richView.sqliteData.Tables))
		}
	case fileKindConfig:
		if fp.richView.configData != nil {
			label = strings.ToUpper(fp.richView.configData.Format)
			if label == "" {
				label = "CONFIG"
			}
			count = tx.FilePreviewStatusKeys(fp.richView.configData.KeyCount)
		} else {
			label = "CONFIG"
		}
	case fileKindEnv:
		label = "ENV"
		if fp.richView.envData != nil {
			count = tx.FilePreviewStatusKeys(fp.richView.envData.KeyCount)
		}
	default:
		return false
	}

	row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Muted).SingleLine()
		if count != "" {
			ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, count).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}
		extra()
		if fp.fileSize > 0 || (fp.tokenEstimate > 0 && fp.kind != fileKindSQLite) {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if fp.fileSize > 0 {
					ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
					ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
				}
				if fp.tokenEstimate > 0 && fp.kind != fileKindSQLite {
					ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
					ui.Text(c, filePreviewTokenLabel(tx, fp.tokenEstimate)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
				}
			})
		}
	})
	return true
}
