package main

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/locales"
)

// renderStructuredPreviewFooter draws the metadata footer of the agent
// oriented previews, which counts their events, cells, files, keys or
// tables instead of lines.
func (a *app) renderStructuredPreviewFooter(c *ui.Context, p uiPalette, tx locales.Messages, blockID string, fp *filePreviewPane) bool {
	label := ""
	count := ""
	extra := func() {}
	switch fp.kind {
	case fileKindJSONL:
		label = "JSONL"
		if fp.jsonlData != nil {
			count = tx.FilePreviewJSONLEvents(len(fp.jsonlData.Events))
		}
	case fileKindNotebook:
		label = "IPYNB"
		if fp.notebookData != nil {
			count = tx.FilePreviewStatusCells(len(fp.notebookData.Cells))
		}
	case fileKindPatch:
		label = tx.FilePreviewPatchLabel()
		if fp.patchData != nil {
			count = tx.FilePreviewPatchFiles(len(fp.patchData.Files))
			adds, dels := fp.patchData.Additions, fp.patchData.Deletions
			extra = func() {
				if adds > 0 {
					ui.Text(c, "+"+strconv.Itoa(adds)).FontSize(11).TextColor(p.Success).FontFeatures("tnum").SingleLine()
				}
				if dels > 0 {
					ui.Text(c, "-"+strconv.Itoa(dels)).FontSize(11).TextColor(p.Danger).FontFeatures("tnum").SingleLine()
				}
			}
		}
	case fileKindSQLite:
		label = "SQLITE"
		if fp.sqliteData != nil {
			count = tx.FilePreviewStatusTables(len(fp.sqliteData.Tables))
		}
	case fileKindConfig:
		if fp.configData != nil {
			label = strings.ToUpper(fp.configData.Format)
			if label == "" {
				label = "CONFIG"
			}
			count = tx.FilePreviewStatusKeys(fp.configData.KeyCount)
		} else {
			label = "CONFIG"
		}
	case fileKindEnv:
		label = "ENV"
		if fp.envData != nil {
			count = tx.FilePreviewStatusKeys(fp.envData.KeyCount)
		}
	default:
		return false
	}

	row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
		if count != "" {
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, count).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}
		extra()
		if fp.fileSize > 0 || (fp.tokenEstimate > 0 && fp.kind != fileKindSQLite) {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if fp.fileSize > 0 {
					ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
					ui.Text(c, formatByteSize(fp.fileSize)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
				}
				if fp.tokenEstimate > 0 && fp.kind != fileKindSQLite {
					ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
					ui.Text(c, filePreviewTokenLabel(tx, fp.tokenEstimate)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
				}
			})
		}
	})
	return true
}
