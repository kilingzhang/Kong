package explorer

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"kong/internal/previewfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

type (
	configPreviewData = previewfmt.ConfigData
	configNode        = previewfmt.ConfigNode
	configUIState     = previewfmt.ConfigUIState
	envPreviewData    = previewfmt.EnvData
	envUIState        = previewfmt.EnvUIState
)

func parseConfigPreview(text, path string) *configPreviewData {
	return previewfmt.ParseConfig(text, path)
}
func loadPlistPreview(path string) *configPreviewData { return previewfmt.LoadPlist(path) }
func parseEnvPreview(text string) *envPreviewData     { return previewfmt.ParseEnv(text) }

func (ex *Controller) renderConfigPreviewView(c *ui.Context, p kit.Palette, tx locales.Messages, blockID, path string, data *configPreviewData, state *configUIState) {
	if data == nil || data.Err != "" || len(data.Root) == 0 {
		body := tx.FilePreviewConfigEmpty()
		if data != nil && data.Err != "" {
			body = data.Err
		}
		ex.renderEmptyCard(c, p, tx, kit.ConfigIcon, kit.RemotePathBase(path), body, nil)
		return
	}
	if state.Expanded == nil {
		state.Expanded = map[string]bool{}
		if data.KeyCount <= 100 {
			var expand func([]configNode, string, int)
			expand = func(ns []configNode, parent string, depth int) {
				for i, n := range ns {
					k := parent + "/" + strconv.Itoa(i) + ":" + n.Key
					if depth <= 1 {
						state.Expanded[k] = true
						expand(n.Children, k, depth+1)
					}
				}
			}
			expand(data.Root, "", 0)
		}
	}
	type configVisKey struct{ blockID string }
	type configVisCache struct {
		data          *configPreviewData
		expandSeq     uint64
		appliedSeq    uint64
		expandedCount int
		rows          []previewfmt.ConfigVisibleRow
	}
	vc := ui.Local(c.Root(), configVisKey{blockID: blockID}, func() configVisCache {
		return configVisCache{}
	})
	if vc.data != data || vc.appliedSeq != vc.expandSeq || vc.expandedCount != len(state.Expanded) || vc.rows == nil {
		vc.data = data
		vc.appliedSeq = vc.expandSeq
		vc.expandedCount = len(state.Expanded)
		vc.rows = previewfmt.ConfigVisibleNodes(data.Root, state.Expanded)
	}
	rows := vc.rows
	state.List.Label = func(i int) string { return rows[i].Node.Key }
	ui.Column(c.Key("fp-config-" + blockID)).Fill().MinHeight(0).MinWidth(0).Padding(12).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			configPreviewBadge(c, p, data.Format)
			ui.Text(c, tx.FilePreviewStatusKeys(data.KeyCount)).Font(ex.host.MonoFontFamily()).FontFeatures("tnum").FontSize(kit.FontCaption).TextColor(p.Muted)
			ui.Box(c).Grow(1)
			if data.HasSensitive {
				label := tx.FilePreviewConfigReveal()
				if state.Reveal {
					label = tx.FilePreviewConfigHide()
				}
				configPreviewToggle(c, p, "fp-config-reveal-"+blockID, label, func() { state.Reveal = !state.Reveal })
			}
		})
		cfgList := ui.List(c.Key("fp-config-list-"+blockID), &state.List, len(rows)).Grow(1).MinHeight(0).Selectable()
		ex.host.AttachPanelSelectable(c, previewHostBlockID(blockID), ex.selectionSource(blockID, "file"), cfgList)
		cfgList.ItemKey(func(i int) any { return rows[i].Path }).Rows(func(row ui.ListRow) {
			r := rows[row.Index]
			n := r.Node
			b := ui.Row(row.Context.Key("config-node-"+r.Path)).FillWidth().Height(28).Padding(0, 8+float32(r.Depth)*16).Gap(6).AlignItems(ui.Center)
			b.Children(func() {
				chev := " "
				if n.Kind == "object" || n.Kind == "array" {
					chev = "›"
					if state.Expanded[r.Path] {
						chev = "⌄"
					}
				}
				ui.Text(c, chev).Width(12).TextColor(p.Muted).FontSize(kit.FontLabel)
				ui.Text(c, n.Key).Font(ex.host.MonoFontFamily()).FontSize(kit.FontLabel).TextColor(p.Accent).SingleLine().Ellipsis("…").MinWidth(0)
				ui.Text(c, ":").FontSize(kit.FontLabel).TextColor(p.Tertiary)
				value := previewfmt.ConfigDisplayValue(n.Value)
				if n.Kind == "object" {
					value = "{…}"
				}
				if n.Kind == "array" {
					value = "[" + strconv.Itoa(len(n.Children)) + "]"
				}
				if n.Sensitive && !state.Reveal {
					value = "••••••"
				}
				ui.Text(c, value).Font(ex.host.MonoFontFamily()).FontFeatures("tnum").FontSize(kit.FontLabel).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
			})
			if n.Kind == "object" || n.Kind == "array" {
				if b.RowClicked() || b.RowDoubleClicked() {
					state.Expanded[r.Path] = !state.Expanded[r.Path]
					vc.expandSeq++
				}
			}
		})
	})
}

func (ex *Controller) renderEnvPreviewView(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, data *envPreviewData, state *envUIState, gitTracked bool) {
	if data == nil || len(data.Entries) == 0 {
		ex.renderEmptyCard(c, p, tx, kit.EnvIcon, "ENV", tx.FilePreviewEnvEmpty(), nil)
		return
	}
	if state.Reveal == nil {
		state.Reveal = map[int]bool{}
	}
	type envCacheKey struct{ blockID string }
	type envCacheState struct {
		data       *envPreviewData
		entryCount int
		keyWidth   float32
		rowH       float32
		scroll     ui.ScrollState
	}
	ec := ui.Local(c.Root(), envCacheKey{blockID: blockID}, func() envCacheState { return envCacheState{} })
	if ec.data != data || ec.entryCount != len(data.Entries) {
		kw := float32(0)
		for _, e := range data.Entries {
			if !e.IsComment {
				kw = max(kw, float32(len([]rune(e.Key)))*8.6+4)
			}
		}
		ec.data = data
		ec.entryCount = len(data.Entries)
		ec.keyWidth = min(kw, 150)
	}
	keyWidth := ec.keyWidth
	ui.Column(c.Key("fp-env-"+blockID)).Fill().MinHeight(0).Padding(12).Gap(8).Radius(13).Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			configPreviewBadge(c, p, "ENV")
			ui.Text(c, tx.FilePreviewStatusKeys(data.KeyCount)).Font(ex.host.MonoFontFamily()).FontFeatures("tnum").FontSize(kit.FontCaption).
				TextColor(p.Muted).SingleLine().Shrink(0)
			ui.Box(c).Grow(1)
			label := tx.FilePreviewConfigReveal()
			if state.RevealAll {
				label = tx.FilePreviewConfigHide()
			}
			configPreviewToggle(c, p, "fp-env-reveal-"+blockID, label, func() { state.RevealAll = !state.RevealAll; clear(state.Reveal) })
		})
		ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
			label := tx.FilePreviewEnvUntracked()
			tone := p.Muted
			icon := kit.GitIcon
			if gitTracked {
				label = tx.FilePreviewEnvTracked()
				tone = p.Danger
				icon = kit.StatusErrorIcon
			}
			icon.StandardView(c, tone)
			ui.Text(c, label).FontSize(kit.FontCaption).TextColor(tone).SingleLine()
		})
		sc := ui.Scroll(c.Key("fp-env-scroll-" + blockID)).TrackScroll(&ec.scroll).Grow(1).MinHeight(0)
		scViewH := sc.LayoutBounds().H
		rowH := ec.rowH
		if rowH < 20 {
			rowH = 25
		}
		sc.Children(func() {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				firstRow, lastRow := 0, len(data.Entries)
				var topPadH, botPadH float32
				if len(data.Entries) > 40 && scViewH > 0 {
					var active bool
					firstRow, lastRow, topPadH, botPadH, active = kit.VirtualRowRange(ec.scroll.Y, scViewH, 0, rowH, 4, len(data.Entries), max(float32(220), scViewH*0.5))
					if active && firstRow == lastRow && topPadH > 0 {
						ui.Box(c.Key("fp-env-vpad-all-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
						return
					}
				}
				if topPadH > 0 {
					ui.Box(c.Key("fp-env-vpad-top-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
				}
				measured := false
				for i := firstRow; i < lastRow; i++ {
					e := data.Entries[i]
					rowEl := ui.Row(c.Key("fp-env-row-" + blockID + "-" + strconv.Itoa(i))).FillWidth().MinHeight(25).Gap(8).AlignItems(ui.Center)
					rowEl.Children(func() {
						if e.IsComment {
							ui.Text(c, e.Comment).Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).Italic().TextColor(p.Muted).SingleLine().Ellipsis("…")
							return
						}
						ui.Text(c, e.Key).Width(keyWidth).Font(ex.host.MonoFontFamily()).FontSize(kit.FontLabel).TextColor(p.Accent).SingleLine().Ellipsis("…")
						ui.Text(c, "=").TextColor(p.Tertiary)
						revealed := state.RevealAll || state.Reveal[i]
						value := previewfmt.ConfigDisplayValue(e.Value)
						if e.Sensitive && !revealed {
							value = "••••••"
						}
						ui.Text(c, value).Font(ex.host.MonoFontFamily()).FontFeatures("tnum").FontSize(kit.FontLabel).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
						if e.Comment != "" {
							comment := e.Comment
							if e.Sensitive && !revealed {
								comment = "••••••"
							}
							ui.Text(c, comment).FontSize(kit.FontCaption).Italic().TextColor(p.Muted).SingleLine().Ellipsis("…")
						}

					})
					if !measured {
						if h := rowEl.LayoutBounds().H; h >= 20 && h <= 64 {
							ec.rowH = h
							measured = true
						}
					}
				}
				if botPadH > 0 {
					ui.Box(c.Key("fp-env-vpad-bot-" + blockID)).FillWidth().Height(botPadH).Shrink(0)
				}
			})
		})
	})
}

func configPreviewToggle(c *ui.Context, p kit.Palette, key, label string, fn func()) {
	b := ui.ButtonBase(c.Key(key)).Height(22).Padding(0, 8).Radius(5).Center().Label(label)
	if b.Hovered() {
		b.Background(p.Hover)
	}
	b.Children(func() { ui.Text(c, label).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine() })
	b.OnClick(fn)
}
func configPreviewBadge(c *ui.Context, p kit.Palette, label string) {
	ui.Box(c).Padding(2, 7).Radius(5).Background(p.AccentContainer).Children(func() {
		ui.Text(c, label).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(p.AccentOnContainer).SingleLine()
	})
}
