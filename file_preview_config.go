package main

import (
	"path/filepath"
	"strconv"

	"github.com/egoist/mygo/ui"
	"kong/internal/previewfmt"
	"kong/locales"
)

type (
	configPreviewData = previewfmt.ConfigData
	configNode        = previewfmt.ConfigNode
	configUIState     = previewfmt.ConfigUIState
	envPreviewData    = previewfmt.EnvData
	envEntry          = previewfmt.EnvEntry
	envUIState        = previewfmt.EnvUIState
)

func parseConfigPreview(text, path string) *configPreviewData { return previewfmt.ParseConfig(text, path) }
func loadPlistPreview(path string) *configPreviewData         { return previewfmt.LoadPlist(path) }
func configDisplayValue(s string) string { return previewfmt.ConfigDisplayValue(s) }
func parseEnvPreview(text string) *envPreviewData             { return previewfmt.ParseEnv(text) }

func (a *app) renderConfigPreviewView(c *ui.Context, p uiPalette, tx locales.Messages, blockID, path string, data *configPreviewData, state *configUIState) {
	if data == nil || data.Err != "" || len(data.Root) == 0 {
		body := tx.FilePreviewConfigEmpty()
		if data != nil && data.Err != "" {
			body = data.Err
		}
		a.renderFilePreviewEmptyCard(c, p, tx, configIcon, filepath.Base(path), body, nil)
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
	rows := previewfmt.ConfigVisibleNodes(data.Root, state.Expanded)
	state.List.Label = func(i int) string { return rows[i].Node.Key }
	ui.Column(c.Key("fp-config-" + blockID)).Fill().MinHeight(0).MinWidth(0).Padding(12).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			configPreviewBadge(c, p, data.Format)
			ui.Text(c, tx.FilePreviewStatusKeys(data.KeyCount)).Font(a.monoFontFamily()).FontFeatures("tnum").FontSize(11).TextColor(p.Muted)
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
		a.attachPanelSelectable(c, blockID, textSelectionSource{Kind: "file", FilePath: path}, cfgList)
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
				ui.Text(c, chev).Width(12).TextColor(p.Muted).FontSize(12)
				ui.Text(c, n.Key).Font(a.monoFontFamily()).FontSize(12).TextColor(p.Accent).SingleLine().Ellipsis("…").MinWidth(0)
				ui.Text(c, ":").FontSize(12).TextColor(p.Tertiary)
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
				ui.Text(c, value).Font(a.monoFontFamily()).FontFeatures("tnum").FontSize(12).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
			})
			if n.Kind == "object" || n.Kind == "array" {
				if b.RowClicked() || b.RowDoubleClicked() {
					state.Expanded[r.Path] = !state.Expanded[r.Path]
				}
			}
		})
	})
}

func (a *app) renderEnvPreviewView(c *ui.Context, p uiPalette, tx locales.Messages, blockID string, data *envPreviewData, state *envUIState, gitTracked bool) {
	if data == nil || len(data.Entries) == 0 {
		a.renderFilePreviewEmptyCard(c, p, tx, envIcon, "ENV", tx.FilePreviewEnvEmpty(), nil)
		return
	}
	if state.Reveal == nil {
		state.Reveal = map[int]bool{}
	}
	keyWidth := float32(0)
	for _, e := range data.Entries {
		if !e.IsComment {
			keyWidth = max(keyWidth, float32(len([]rune(e.Key)))*8.6+4)
		}
	}
	keyWidth = min(keyWidth, 150)
	ui.Column(c.Key("fp-env-"+blockID)).Fill().MinHeight(0).Padding(12).Gap(8).Radius(13).Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			configPreviewBadge(c, p, "ENV")
			ui.Text(c, tx.FilePreviewStatusKeys(data.KeyCount)).Font(a.monoFontFamily()).FontFeatures("tnum").FontSize(11).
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
			icon := gitIcon
			if gitTracked {
				label = tx.FilePreviewEnvTracked()
				tone = p.Danger
				icon = statusErrorIcon
			}
			icon.standardView(c, tone)
			ui.Text(c, label).FontSize(10.5).TextColor(tone).SingleLine()
		})
		ui.Scroll(c.Key("fp-env-scroll-" + blockID)).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				for i, e := range data.Entries {
					ui.Row(c.Key("fp-env-row-" + blockID + "-" + strconv.Itoa(i))).FillWidth().MinHeight(25).Gap(8).AlignItems(ui.Center).Children(func() {
						if e.IsComment {
							ui.Text(c, e.Comment).Font(a.monoFontFamily()).FontSize(11).Italic().TextColor(p.Muted).SingleLine().Ellipsis("…")
							return
						}
						ui.Text(c, e.Key).Width(keyWidth).Font(a.monoFontFamily()).FontSize(12).TextColor(p.Accent).SingleLine().Ellipsis("…")
						ui.Text(c, "=").TextColor(p.Tertiary)
						revealed := state.RevealAll || state.Reveal[i]
						value := previewfmt.ConfigDisplayValue(e.Value)
						if e.Sensitive && !revealed {
							value = "••••••"
						}
						ui.Text(c, value).Font(a.monoFontFamily()).FontFeatures("tnum").FontSize(12).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
						if e.Comment != "" {
							comment := e.Comment
							if e.Sensitive && !revealed {
								comment = "••••••"
							}
							ui.Text(c, comment).FontSize(11).Italic().TextColor(p.Muted).SingleLine().Ellipsis("…")
						}

					})
				}
			})
		})
	})
}


func configPreviewToggle(c *ui.Context, p uiPalette, key, label string, fn func()) {
	b := ui.ButtonBase(c.Key(key)).Height(22).Padding(0, 8).Radius(5).Center().Label(label)
	if b.Hovered() {
		b.Background(p.Hover)
	}
	b.Children(func() { ui.Text(c, label).FontSize(11).TextColor(p.Muted).SingleLine() })
	b.OnClick(fn)
}
func configPreviewBadge(c *ui.Context, p uiPalette, label string) {
	ui.Box(c).Padding(2, 7).Radius(5).Background(p.AccentContainer).Children(func() { ui.Text(c, label).FontSize(10).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine() })
}

