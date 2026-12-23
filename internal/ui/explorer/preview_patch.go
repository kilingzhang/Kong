package explorer

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"kong/locales"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

type patchUIState struct {
	Selected int
	Scroll   ui.ScrollState
	SoftWrap bool
	RowH     float32
}

func (ex *Controller) renderPatchPreviewView(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blockID string, data *kit.PatchPreviewData, state *patchUIState) {
	if data == nil || len(data.Files) == 0 {
		ex.renderEmptyCard(c, p, tx, kit.DiffIcon, tx.FilePreviewPatchEmpty(), "", nil)
		return
	}
	if state == nil {
		return
	}
	services := c.Services()
	ui.Column(c.Key("patch-view-" + blockID)).Fill().MinWidth(0).MinHeight(0).Children(func() {
		ui.Row(c).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.FilePreviewPatchLabel()).TextColor(p.Text).FontSize(kit.FontLabel)
			ui.Text(c, tx.FilePreviewPatchFiles(len(data.Files))).TextColor(p.Muted).FontSize(kit.FontCaption)
			ui.Text(c, "+"+strconv.Itoa(data.Additions)).TextColor(p.Success).FontSize(kit.FontCaption)
			ui.Text(c, "-"+strconv.Itoa(data.Deletions)).TextColor(p.Danger).FontSize(kit.FontCaption)
			ui.Box(c).Grow(1)
			b := ui.ButtonBase(c.Key("patch-wrap-"+blockID)).Size(24, 24).Radius(6).Center().Label(tx.FilePreviewToggleWrap())
			tone := p.Muted
			if state.SoftWrap {
				b.Background(p.AccentContainer)
				tone = p.AccentOnContainer
			}
			b.Children(func() { kit.WrapLinesIcon.ActionView(c, tone) })
			b.OnClick(func() { state.SoftWrap = !state.SoftWrap; services.Invalidate() })
		})
		ex.renderPatchFiles(c, t, p, tx, blockID, data, state)
	})
}

// renderPatchFiles shows a patch one file at a time: which files it touches,
// and the changes of the one picked.
func (ex *Controller) renderPatchFiles(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blockID string, data *kit.PatchPreviewData, state *patchUIState) {
	if state.Selected < 0 || state.Selected >= len(data.Files) {
		state.Selected = 0
	}
	services := c.Services()
	tones := ex.host.ChatTones(t, p)
	ct := ex.host.CardColors(t, p, tones)
	ui.Column(c.Key("patch-" + blockID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Children(func() {
		if len(data.Files) > 1 {
			ui.Row(c).FillWidth().Wrap().Gap(4).Padding(4, 12).Children(func() {
				for i, f := range data.Files {
					uiChip := ui.ButtonBase(c.Key("patch-file-"+blockID+"-"+strconv.Itoa(i))).Padding(4, 8).Radius(6).Gap(4).Label(pathfmt.ShortenHome(f.DisplayPath))
					if i == state.Selected {
						uiChip.Background(p.AccentContainer)
					} else {
						uiChip.Background(p.SurfaceSubtle)
					}
					uiChip.Children(func() {
						ui.Text(c, pathfmt.ShortenHome(f.DisplayPath)).FontSize(kit.FontCaption).TextColor(p.Text).SingleLine()
						ui.Row(c).Gap(2).Children(func() {
							if f.Additions > 0 {
								ui.Text(c, "+"+strconv.Itoa(f.Additions)).FontSize(kit.FontMicro).TextColor(p.Success).SingleLine()
							}
							if f.Deletions > 0 {
								ui.Text(c, "-"+strconv.Itoa(f.Deletions)).FontSize(kit.FontMicro).TextColor(p.Danger).SingleLine()
							}
						})
					})
					uiChip.OnClick(func() { state.Selected = i; state.Scroll = ui.ScrollState{}; services.Invalidate() })
				}
			})
		}
		f := data.Files[state.Selected]
		ui.Row(c).FillWidth().Padding(6, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, pathfmt.ShortenHome(f.DisplayPath)).Font(ex.host.MonoFontFamily()).FontSize(kit.FontLabel).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
			switch f.Status {
			case "add":
				kit.AgentReqPillBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
			case "delete":
				kit.AgentReqPillBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
			case "rename":
				kit.AgentReqPillBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
			}
		})
		var sc ui.Element
		if state.SoftWrap {
			sc = ui.Scroll(c.Key("patch-scroll-" + blockID + "-" + strconv.Itoa(state.Selected)))
		} else {
			sc = ui.ScrollBoth(c.Key("patch-scroll-" + blockID + "-" + strconv.Itoa(state.Selected)))
		}
		sc.Grow(1).MinHeight(0).MinWidth(0).FillWidth().TrackScroll(&state.Scroll).ScrollbarAxes(!state.SoftWrap, true).Children(func() {
			col := ui.Column(c.Key("patch-col-" + blockID + "-" + strconv.Itoa(state.Selected))).Selectable()
			ex.host.AttachPanelSelectable(c, previewHostBlockID(blockID), ex.selectionSource(blockID, "diff"), col)
			if state.SoftWrap {
				col.FillWidth().MinWidth(0)
			} else {
				kit.FillScrollViewWidth(col, sc)
			}
			scViewH := sc.LayoutBounds().H
			rowH := state.RowH
			if rowH < 16 {
				rowH = max(float32(20), ex.host.ScaledCardMonoFont(kit.FontLabel)*1.45+4)
			}
			colW := col.LayoutBounds().W
			col.Children(func() {
				monoFont := ex.host.MonoFontFamily()
				monoSz := ex.host.ScaledCardMonoFont(kit.FontLabel)
				numW := max(35, kit.DiffLineNumberWidth(c, monoFont, kit.PatchMaxLine(f)))
				measured := false
				renderPatchRow := func(idx int) {
					row := f.Rows[idx]
					bg, fg := ui.Color{}, tones.Secondary
					switch row.Kind {
					case "hunk":
						bg = ct.HunkBg
						fg = tones.Tertiary
					case "add":
						bg = ct.AddBg
						fg = p.Text
					case "del":
						bg = ct.DelBg
						fg = p.Text.Mix(p.Danger, 0.2)
					}
					if row.Kind == "hunk" {
						label := kit.PatchHunkLabel(row.Raw)
						ui.Row(c).FillWidth().Background(bg).Padding(2, 8).Children(func() {
							ui.Text(c, label).Font(monoFont).FontSize(monoSz).TextColor(fg).
								SingleLine().Ellipsis("…").Tooltip(row.Raw).MinWidth(0)
						})
						return
					}
					rowEl := ui.Row(c).FillWidth().Background(bg).Padding(2, 8).Gap(8)
					rowEl.Children(func() {
						if f.HasHunks {
							for _, n := range []int{row.OldLine, row.NewLine} {
								s := ""
								if n > 0 {
									s = strconv.Itoa(n)
								}
								ui.Text(c, s).Width(numW).Font(monoFont).FontSize(kit.FontCaption).TextColor(tones.Tertiary).TextAlign(ui.End).NoWrap()
							}
						}
						text := ui.Text(c, row.Raw).Font(monoFont).FontSize(monoSz).TextColor(fg)
						if state.SoftWrap {
							text.Grow(1).MinWidth(0)
						} else {
							text.SingleLine().Shrink(0)
						}
					})
					if !measured && !state.SoftWrap {
						if h := rowEl.LayoutBounds().H; h >= 16 && h <= 48 {
							state.RowH = h
							measured = true
						}
					}
				}
				if state.SoftWrap && len(f.Rows) > 60 && scViewH > 0 {
					kit.RenderVirtualChunks(c, kit.VirtualChunkOpts{
						CacheKey:  "patch-wrap-vchunk-" + blockID,
						KeySig:    f.DisplayPath + "-" + strconv.Itoa(len(f.Rows)) + "-" + strconv.Itoa(int(colW)),
						Total:     len(f.Rows),
						ChunkSize: 16,
						ScrollY:   state.Scroll.Y,
						ViewH:     scViewH,
						FillWidth: true,
						EstRowH:   func(int) float32 { return rowH },
						RenderRow: renderPatchRow,
					})
					return
				}
				firstRow, lastRow := 0, len(f.Rows)
				var topPadH, botPadH float32
				if !state.SoftWrap && len(f.Rows) > 60 && scViewH > 0 {
					var active bool
					firstRow, lastRow, topPadH, botPadH, active = kit.VirtualRowRange(state.Scroll.Y, scViewH, 0, rowH, 0, len(f.Rows), max(300, scViewH*0.6))
					if active && firstRow == lastRow {
						if topPadH > 0 {
							ui.Box(c.Key("patch-vpad-all-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
						}
						return
					}
				}
				if topPadH > 0 {
					ui.Box(c.Key("patch-vpad-top-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
				}
				for idx := firstRow; idx < lastRow; idx++ {
					renderPatchRow(idx)
				}
				if botPadH > 0 {
					ui.Box(c.Key("patch-vpad-bot-" + blockID)).FillWidth().Height(botPadH).Shrink(0)
				}
			})
		})
	})
}
