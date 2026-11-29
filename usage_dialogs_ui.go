package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (a *app) openUsageModelDialog(provider kongproto.ProviderKind, model string) {
	a.usage.dialogs.activeModelProvider = provider
	a.usage.dialogs.activeModelID = model
	a.usage.dialogs.modelDialogOpen = true
	a.invalidateAllWindows()
}

func (a *app) openUsagePriceOverridesDialog(initialModel string) {
	a.usage.dialogs.priceDialogOpen = true
	a.usage.dialogs.priceDialogInitialModel = strings.TrimSpace(initialModel)
	a.usage.dialogs.priceDialogErr = ""
	a.usage.dialogs.priceDialogSaving = false

	// Default target: this device only. Prices and aliases are per-device
	// settings; viewing several devices must not imply writing to all of them.
	// Extra targets require an explicit user selection in the dialog.
	targets := make(map[string]bool)
	if conn, _, _ := a.usageHostReady(localServerID); conn && !a.usage.hostData.hostIncompatible[localServerID] {
		targets[localServerID] = true
	} else {
		for _, sid := range a.usageAllHostIDs() {
			if sid == localServerID {
				continue
			}
			conn, _, _ := a.usageHostReady(sid)
			if conn && !a.usage.hostData.hostIncompatible[sid] {
				targets[sid] = true
				break
			}
		}
	}
	if len(targets) == 0 {
		targets[localServerID] = true
	}
	a.usage.dialogs.priceDialogTargets = targets
	a.rebuildPriceOverrideDraftRows()
	a.invalidateAllWindows()
}

func (a *app) rebuildPriceOverrideDraftRows() {
	var targetIDs []string
	for sid, on := range a.usage.dialogs.priceDialogTargets {
		if on {
			targetIDs = append(targetIDs, sid)
		}
	}
	sort.Strings(targetIDs)

	modelSet := make(map[string]bool)
	for _, sid := range targetIDs {
		st := a.usage.hostData.settingsByHost[sid]
		for m := range st.PriceOverrides {
			modelSet[m] = true
		}
		for m := range st.ModelAliases {
			modelSet[m] = true
		}
	}
	if a.usage.dialogs.priceDialogInitialModel != "" {
		modelSet[a.usage.dialogs.priceDialogInitialModel] = true
	}

	models := make([]string, 0, len(modelSet))
	for m := range modelSet {
		models = append(models, m)
	}
	sort.Strings(models)

	formatRate := func(v float64) string {
		return strconv.FormatFloat(v, 'f', -1, 64)
	}

	rows := make([]usagePriceDraftRow, 0, len(models)+1)
	for _, m := range models {
		a.usage.dialogs.priceDialogRowSeq++
		row := usagePriceDraftRow{
			key:      fmt.Sprintf("pr-%d", a.usage.dialogs.priceDialogRowSeq),
			model:    m,
			mixed:    make(map[string]bool),
			fromDisk: true,
		}
		if len(targetIDs) > 0 {
			first := a.usage.hostData.settingsByHost[targetIDs[0]]
			firstAlias := first.ModelAliases[m]
			firstOv, firstHasOv := first.PriceOverrides[m]

			aliasMixed := false
			ovMixed := false
			for _, sid := range targetIDs[1:] {
				st := a.usage.hostData.settingsByHost[sid]
				if st.ModelAliases[m] != firstAlias {
					aliasMixed = true
				}
				ov, hasOv := st.PriceOverrides[m]
				if hasOv != firstHasOv || ov != firstOv {
					ovMixed = true
				}
			}
			if aliasMixed {
				row.mixed["alias"] = true
			} else {
				row.alias = firstAlias
			}
			if ovMixed {
				row.mixed["input"] = true
				row.mixed["output"] = true
				row.mixed["cacheRead"] = true
				row.mixed["cacheWrite"] = true
			} else if firstHasOv {
				row.input = formatRate(firstOv.InputCostPerMillionTokens)
				row.output = formatRate(firstOv.OutputCostPerMillionTokens)
				if firstOv.CacheReadCostPerMillionTokens != nil {
					row.cacheRead = formatRate(*firstOv.CacheReadCostPerMillionTokens)
				}
				if firstOv.CacheWriteCostPerMillionTokens != nil {
					row.cacheWrite = formatRate(*firstOv.CacheWriteCostPerMillionTokens)
				}
			}
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		a.usage.dialogs.priceDialogRowSeq++
		rows = append(rows, usagePriceDraftRow{
			key:   fmt.Sprintf("pr-%d", a.usage.dialogs.priceDialogRowSeq),
			mixed: make(map[string]bool),
		})
	}
	a.usage.dialogs.priceDialogRows = rows
}

func (a *app) renderUsageModelDialog(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	win kongproto.Window,
	mergedAll kongproto.MergedUsage,
) {
	if !a.usage.dialogs.modelDialogOpen {
		return
	}
	var envs []kongproto.EnvSummaryInput
	for _, sid := range a.usageSelectedHostIDs() {
		if sum, ok := a.usage.hostData.summaries[sid]; ok {
			envs = append(envs, kongproto.EnvSummaryInput{
				ServerID:    sid,
				ServerLabel: a.serverLabel(sid),
				Summary:     sum,
			})
		}
	}
	modelMerged := kongproto.MergeModelSummary(envs, a.usage.dialogs.activeModelProvider, a.usage.dialogs.activeModelID)
	if len(modelMerged.Models) == 0 {
		a.usage.dialogs.modelDialogOpen = false
		return
	}
	model := modelMerged.Models[0]
	isCost := a.prefs.Usage.Metric != "tokens"
	chartMetric := "cost"
	if !isCost || model.IsCostUnknown() {
		chartMetric = "tokens"
	}

	var shareText string
	if isCost && !model.IsCostUnknown() && mergedAll.CostUSD > 0 {
		shareText = tx.UsageShareOfCost(kongproto.FormatPercent(model.CostUSD / mergedAll.CostUSD))
	} else if tot := mergedAll.Totals.Total(); tot > 0 {
		shareText = tx.UsageShareOfTokens(kongproto.FormatPercent(float64(model.Totals.Total()) / float64(tot)))
	}

	specs := a.agentSurfaces(t, p)

	ui.DialogBase(c.Key("usage-model-dialog"), &a.usage.dialogs.modelDialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.45))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 720)
		panel.Clip().
			Background(specs.PopoverBg).
			Shadow(0, 20, 56, 0, ui.RGBA(0, 0, 0, 0.35))
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: specs.PopoverBorder, desktopRadius: 13})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "usage-model-dialog", sheet: sheet, open: &a.usage.dialogs.modelDialogOpen, baseAlpha: 0.45, borderColor: specs.PopoverBorder}) {
			return
		}
		closeSize := a.touchControlSize(c, 28)
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() { a.usage.dialogs.modelDialogOpen = false })
			ui.Column(c).FillWidth().Padding(18, 20).Gap(14).Children(func() {
				// Header
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
					usageProviderIcon(model.Provider).StandardView(c, usageProviderSeriesColor(t, p, model.Provider))
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, model.Model).FontSize(14.5).FontWeight(600).TextColor(p.Text).SingleLine()
						sub := usageProviderDisplayName(model.Provider)
						if shareText != "" {
							sub += " · " + shareText
						}
						ui.Text(c, sub).FontSize(11.5).TextColor(p.Muted).SingleLine()
					})
					closeBtn := ui.ButtonBase(c.Key("usage-model-close")).Size(closeSize, closeSize).Radius(7).Center().
						Label(tx.UsageClose()).Tooltip(tx.UsageClose())
					if closeBtn.Hovered() {
						closeBtn.Background(p.Hover)
					}
					closeBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
					closeBtn.OnClick(func() { a.usage.dialogs.modelDialogOpen = false })
				})

				ui.Scroll(c.Key("usage-model-body-scroll")).FillWidth().MaxHeight(bodyMaxH).Shrink(1).Children(func() {
					ui.Column(c).FillWidth().Gap(14).Children(func() {
						// 4-stat grid
						ui.Row(c).FillWidth().Wrap().Gap(10).Children(func() {
							costVal := tx.UsageUnpriced()
							if !model.IsCostUnknown() {
								costVal = kongproto.FormatUSD(model.CostUSD)
							}
							renderUsageStatCard(c, p, tx.UsageColCost(), costVal)
							renderUsageStatCard(c, p, tx.UsageColTokens(), kongproto.FormatTokens(model.Totals.Total()))
							if per1M, ok := model.Per1MTokensUSD(); ok {
								renderUsageStatCard(c, p, tx.UsageModelPer1M(), kongproto.FormatUSD(per1M))
							}
							if hit, ok := model.CacheHitShare(); ok {
								renderUsageStatCard(c, p, tx.UsageModelCacheHit(), kongproto.FormatPercent(hit))
							}
						})

						// Single-model spline chart
						a.renderUsageProviderChart(c, usageViewCtx{t: t, p: p, tx: tx, win: win, merged: modelMerged}, usageChartSpec{
							key: "usage-model-chart", metric: chartMetric, singleSeriesOnly: true,
						})

						// Share bars
						if !model.IsCostUnknown() && model.CostUSD > 0 {
							renderUsageCategoryCostBar(c, t, p, tx, "model-cost-cat", model.CategoryCost)
						}
						if model.Totals.Total() > 0 {
							renderUsageTokenTypeBar(c, t, p, tx, "model-tok-cat", model.Totals)
						}
						if model.SpeedCost.Fast+model.SpeedCost.Ultrafast > 0 {
							renderUsageSpeedCostBar(c, t, p, tx, "model-speed-cat", model.SpeedCost)
						}
					})
				})

				// Footer action when any tokens lack pricing
				if model.UnpricedTokens > 0 {
					ui.Row(c).FillWidth().Padding(10, 0, 0, 0).BorderWidth(0.5, 0, 0, 0).BorderColor(p.Border).
						AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(12).Shrink(0).Children(func() {
						ui.Text(c, tx.UsageModelUnpricedNote(kongproto.FormatTokens(model.UnpricedTokens))).
							FontSize(12).TextColor(p.Muted).Grow(1).MinWidth(0)
						kit.SettingsPrimaryButton(c, "usage-model-set-price", p, tx.UsageSetPrice()).MinHeight(btnH).OnClick(func() {
							mID := model.Model
							a.usage.dialogs.modelDialogOpen = false
							a.openUsagePriceOverridesDialog(mID)
						})
					})
				}
			})
		})
	})
}

func (a *app) renderUsagePriceOverridesDialog(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
) {
	if !a.usage.dialogs.priceDialogOpen {
		return
	}
	specs := a.agentSurfaces(t, p)
	compact := a.viewport.UsableW < 640

	ui.DialogBase(c.Key("usage-price-dialog"), &a.usage.dialogs.priceDialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.45))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 860)
		panel.Clip().
			Background(specs.PopoverBg).
			Shadow(0, 20, 56, 0, ui.RGBA(0, 0, 0, 0.35))
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: specs.PopoverBorder, desktopRadius: 13})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "usage-price-dialog", sheet: sheet && !a.usage.dialogs.priceDialogSaving, open: &a.usage.dialogs.priceDialogOpen, onDismiss: func() {
			if !a.usage.dialogs.priceDialogSaving {
				a.usage.dialogs.priceDialogOpen = false
			}
		}, baseAlpha: 0.45, borderColor: specs.PopoverBorder}) {
			return
		}
		closeSize := a.touchControlSize(c, 28)
		btnH := a.touchControlSize(c, 30)
		rowsMaxH := min(float32(260), max(float32(120), bodyMaxH-84))
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() {
				if !a.usage.dialogs.priceDialogSaving {
					a.usage.dialogs.priceDialogOpen = false
				}
			})
			ui.Column(c).FillWidth().Padding(18, 20).Gap(14).Children(func() {
				// Header
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, tx.UsagePriceTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
						ui.Text(c, tx.UsagePriceSubtitle()).FontSize(12).TextColor(p.Muted)
					})
					closeBtn := ui.ButtonBase(c.Key("usage-price-close")).Size(closeSize, closeSize).Radius(7).Center().
						Label(tx.UsageClose()).Disabled(a.usage.dialogs.priceDialogSaving)
					if closeBtn.Hovered() {
						closeBtn.Background(p.Hover)
					}
					closeBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
					closeBtn.OnClick(func() { a.usage.dialogs.priceDialogOpen = false })
				})

				// Apply-to host chips
				allHosts := a.usageAllHostIDs()
				if len(allHosts) > 1 {
					ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, tx.UsagePriceApplyTo()).FontSize(12).FontWeight(500).TextColor(p.Muted)
						for _, sid := range allHosts {
							conn, _, _ := a.usageHostReady(sid)
							selected := a.usage.dialogs.priceDialogTargets[sid]
							chip := ui.ButtonBase(c.Key("price-target-"+sid)).MinHeight(a.touchControlSize(c, 24)).Padding(0, 10).Radius(6).
								Disabled(a.usage.dialogs.priceDialogSaving || !conn).Label(a.serverLabel(sid))
							if selected {
								chip.Background(p.AccentContainer).Border(1, p.Accent.Alpha(0.45))
							} else {
								chip.Background(p.SurfaceSubtle).Border(1, p.Border)
							}
							fg := p.Text
							if selected {
								fg = p.AccentOnContainer
							} else if !conn {
								fg = p.Muted
							}
							chip.Children(func() {
								ui.Text(c, a.serverLabel(sid)).FontSize(11.5).TextColor(fg).SingleLine()
							})
							chip.OnClick(func() {
								a.usage.dialogs.priceDialogTargets[sid] = !a.usage.dialogs.priceDialogTargets[sid]
								a.rebuildPriceOverrideDraftRows()
							})
						}
					})
				}

				if a.usage.dialogs.priceDialogErr != "" {
					ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Shrink(0).
						Background(p.DangerContainer).Border(1, p.Danger.Alpha(0.35)).Children(func() {
						ui.Text(c, a.usage.dialogs.priceDialogErr).FontSize(12).TextColor(p.DangerOnContainer).Selectable()
					})
				}

				// Column headers (desktop)
				if !compact {
					ui.Row(c).FillWidth().Padding(0, 4).Gap(6).Shrink(0).Children(func() {
						ui.Text(c, tx.UsagePriceColModel()).FontSize(11).FontWeight(600).TextColor(p.Muted).Grow(2).MinWidth(0)
						ui.Text(c, tx.UsagePriceColAlias()).FontSize(11).FontWeight(600).TextColor(p.Muted).Grow(2).MinWidth(0)
						ui.Text(c, tx.UsagePriceColInput()).FontSize(11).FontWeight(600).TextColor(p.Muted).Width(74)
						ui.Text(c, tx.UsagePriceColOutput()).FontSize(11).FontWeight(600).TextColor(p.Muted).Width(74)
						ui.Text(c, tx.UsagePriceColCacheRead()).FontSize(11).FontWeight(600).TextColor(p.Muted).Width(74)
						ui.Text(c, tx.UsagePriceColCacheWrite()).FontSize(11).FontWeight(600).TextColor(p.Muted).Width(74)
						ui.Box(c).Width(28)
					})
				}

				// Editable rows
				ui.Scroll(c.Key("usage-price-rows-scroll")).FillWidth().MaxHeight(rowsMaxH).Shrink(1).Children(func() {
					ui.Column(c).FillWidth().Gap(8).Children(func() {
						for i := range a.usage.dialogs.priceDialogRows {
							row := &a.usage.dialogs.priceDialogRows[i]
							a.renderPriceOverrideRow(c, p, tx, i, row, compact)
						}
					})
				})

				// Footer buttons
				ui.Row(c).FillWidth().Padding(8, 0, 0, 0).BorderWidth(0.5, 0, 0, 0).BorderColor(p.Border).
					AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Wrap().Shrink(0).Children(func() {
					kit.SettingsButton(c, "usage-price-add", p, "+ "+tx.UsagePriceAddRow()).MinHeight(btnH).
						Disabled(a.usage.dialogs.priceDialogSaving).OnClick(func() {
						a.usage.dialogs.priceDialogRowSeq++
						a.usage.dialogs.priceDialogRows = append(a.usage.dialogs.priceDialogRows, usagePriceDraftRow{
							key:   fmt.Sprintf("pr-%d", a.usage.dialogs.priceDialogRowSeq),
							mixed: make(map[string]bool),
						})
					})
					ui.Row(c).Gap(8).Children(func() {
						kit.SettingsButton(c, "usage-price-cancel", p, tx.UsagePriceCancel()).MinHeight(btnH).
							Disabled(a.usage.dialogs.priceDialogSaving).OnClick(func() {
							a.usage.dialogs.priceDialogOpen = false
						})
						kit.SettingsPrimaryButton(c, "usage-price-save", p, tx.UsagePriceSave()).MinHeight(btnH).
							Disabled(a.usage.dialogs.priceDialogSaving).OnClick(func() {
							a.savePriceOverrideDialog(tx)
						})
					})
				})
			})
		})
	})
}

func (a *app) renderPriceOverrideRow(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	idx int,
	row *usagePriceDraftRow,
	compact bool,
) {
	hasAlias := strings.TrimSpace(row.alias) != ""
	aliasPlaceholder := "gpt-5.4"
	if row.mixed["alias"] {
		aliasPlaceholder = tx.UsagePriceMixedHint()
	}
	ratePlaceholder := func(field, base string) string {
		if row.mixed[field] {
			return tx.UsagePriceMixedHint()
		}
		return base
	}

	renderDelBtn := func() {
		delBtn := ui.ButtonBase(c.Key("price-del-"+row.key)).Size(28, 28).Radius(7).Center().
			Label(tx.UsagePriceReset()).Tooltip(tx.UsagePriceReset()).Disabled(a.usage.dialogs.priceDialogSaving)
		if delBtn.Hovered() {
			delBtn.Background(p.Hover)
		}
		delBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
		delBtn.OnClick(func() {
			a.usage.dialogs.priceDialogRows = append(a.usage.dialogs.priceDialogRows[:idx], a.usage.dialogs.priceDialogRows[idx+1:]...)
		})
	}

	if compact {
		ui.Column(c.Key("row-" + row.key)).FillWidth().Padding(8).Radius(8).Background(p.SurfaceSubtle).Gap(6).Children(func() {
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				kit.SettingsTextField(c, "pm-model-"+row.key, &row.model, tx.UsagePriceColModel(), "model-id", 0).Grow(1).MinWidth(0)
				kit.SettingsTextField(c, "pm-alias-"+row.key, &row.alias, tx.UsagePriceColAlias(), aliasPlaceholder, 0).Grow(1).MinWidth(0).OnChange(func() {
					delete(row.mixed, "alias")
				})
				renderDelBtn()
			})
			if hasAlias {
				ui.Text(c, tx.UsagePriceCountedAs(strings.TrimSpace(row.alias))).FontSize(11.5).TextColor(p.Muted)
			} else {
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					kit.SettingsTextField(c, "pm-in-"+row.key, &row.input, tx.UsagePriceColInput(), ratePlaceholder("input", "0"), 0).Grow(1).MinWidth(0).OnChange(func() { delete(row.mixed, "input") })
					kit.SettingsTextField(c, "pm-out-"+row.key, &row.output, tx.UsagePriceColOutput(), ratePlaceholder("output", "0"), 0).Grow(1).MinWidth(0).OnChange(func() { delete(row.mixed, "output") })
				})
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					kit.SettingsTextField(c, "pm-cr-"+row.key, &row.cacheRead, tx.UsagePriceColCacheRead(), ratePlaceholder("cacheRead", tx.UsagePriceInputRateHint()), 0).Grow(1).MinWidth(0).OnChange(func() { delete(row.mixed, "cacheRead") })
					kit.SettingsTextField(c, "pm-cw-"+row.key, &row.cacheWrite, tx.UsagePriceColCacheWrite(), ratePlaceholder("cacheWrite", tx.UsagePriceInputRateHint()), 0).Grow(1).MinWidth(0).OnChange(func() { delete(row.mixed, "cacheWrite") })
				})
			}
		})
		return
	}

	ui.Row(c.Key("row-" + row.key)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		kit.SettingsTextField(c, "pm-model-"+row.key, &row.model, tx.UsagePriceColModel(), "model-id", 0).Grow(2).MinWidth(0)
		kit.SettingsTextField(c, "pm-alias-"+row.key, &row.alias, tx.UsagePriceColAlias(), aliasPlaceholder, 0).Grow(2).MinWidth(0).OnChange(func() {
			delete(row.mixed, "alias")
		})
		if hasAlias {
			ui.Box(c).Width(74*4+18).Height(28).Padding(0, 10).Radius(7).
				Background(p.SurfaceSubtle).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.UsagePriceCountedAs(strings.TrimSpace(row.alias))).
					FontSize(11.5).TextColor(p.Muted).SingleLine()
			})
		} else {
			kit.SettingsTextField(c, "pm-in-"+row.key, &row.input, tx.UsagePriceColInput(), ratePlaceholder("input", "0"), 74).
				OnChange(func() { delete(row.mixed, "input") })
			kit.SettingsTextField(c, "pm-out-"+row.key, &row.output, tx.UsagePriceColOutput(), ratePlaceholder("output", "0"), 74).
				OnChange(func() { delete(row.mixed, "output") })
			kit.SettingsTextField(c, "pm-cr-"+row.key, &row.cacheRead, tx.UsagePriceColCacheRead(), ratePlaceholder("cacheRead", tx.UsagePriceInputRateHint()), 74).
				OnChange(func() { delete(row.mixed, "cacheRead") })
			kit.SettingsTextField(c, "pm-cw-"+row.key, &row.cacheWrite, tx.UsagePriceColCacheWrite(), ratePlaceholder("cacheWrite", tx.UsagePriceInputRateHint()), 74).
				OnChange(func() { delete(row.mixed, "cacheWrite") })
		}
		renderDelBtn()
	})
}

func parseNonNegRate(raw string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false
	}
	return v, true
}

func (a *app) savePriceOverrideDialog(tx locales.Messages) {
	a.usage.dialogs.priceDialogErr = ""

	var targetIDs []string
	for sid, on := range a.usage.dialogs.priceDialogTargets {
		if on {
			targetIDs = append(targetIDs, sid)
		}
	}
	if len(targetIDs) == 0 {
		a.usage.dialogs.priceDialogErr = tx.UsageEmptyHosts()
		return
	}

	aliasesOut := make(map[string]string)
	overridesOut := make(map[string]kongproto.ModelPriceOverride)
	mixedKept := make(map[string]bool)

	for _, row := range a.usage.dialogs.priceDialogRows {
		m := strings.TrimSpace(row.model)
		al := strings.TrimSpace(row.alias)
		inStr := strings.TrimSpace(row.input)
		outStr := strings.TrimSpace(row.output)
		crStr := strings.TrimSpace(row.cacheRead)
		cwStr := strings.TrimSpace(row.cacheWrite)

		if m == "" && al == "" && inStr == "" && outStr == "" && crStr == "" && cwStr == "" {
			continue
		}
		if m == "" {
			a.usage.dialogs.priceDialogErr = tx.UsagePriceErrModelMissing()
			return
		}
		if row.mixed["alias"] && al == "" {
			mixedKept[m] = true
			continue
		}
		if al != "" {
			if al == m {
				a.usage.dialogs.priceDialogErr = tx.UsagePriceErrSelfAlias()
				return
			}
			aliasesOut[m] = al
			continue
		}
		if row.mixed["input"] && inStr == "" && outStr == "" && crStr == "" && cwStr == "" {
			mixedKept[m] = true
			continue
		}
		inVal, okIn := parseNonNegRate(inStr)
		outVal, okOut := parseNonNegRate(outStr)
		if !okIn || !okOut {
			a.usage.dialogs.priceDialogErr = tx.UsagePriceErrNumber()
			return
		}
		ov := kongproto.ModelPriceOverride{
			InputCostPerMillionTokens:  inVal,
			OutputCostPerMillionTokens: outVal,
		}
		if crStr != "" {
			crVal, okCR := parseNonNegRate(crStr)
			if !okCR {
				a.usage.dialogs.priceDialogErr = tx.UsagePriceErrNumber()
				return
			}
			ov.CacheReadCostPerMillionTokens = &crVal
		}
		if cwStr != "" {
			cwVal, okCW := parseNonNegRate(cwStr)
			if !okCW {
				a.usage.dialogs.priceDialogErr = tx.UsagePriceErrNumber()
				return
			}
			ov.CacheWriteCostPerMillionTokens = &cwVal
		}
		overridesOut[m] = ov
	}

	// Cycle detection across staged aliases
	for start := range aliasesOut {
		seen := map[string]bool{start: true}
		cur := aliasesOut[start]
		for cur != "" {
			if seen[cur] {
				a.usage.dialogs.priceDialogErr = tx.UsagePriceErrAliasCycle()
				return
			}
			seen[cur] = true
			cur = aliasesOut[cur]
		}
	}

	a.usage.dialogs.priceDialogSaving = true
	a.invalidateAllWindows()

	remaining := len(targetIDs)
	var firstErr string
	for _, sid := range targetIDs {
		hostID := sid
		prev := a.usage.hostData.settingsByHost[hostID]
		patch := kongproto.UsageSettingsPatch{
			PriceOverrides: make(map[string]*kongproto.ModelPriceOverride),
			ModelAliases:   make(map[string]*string),
		}
		for oldM := range prev.PriceOverrides {
			if mixedKept[oldM] {
				continue
			}
			if _, still := overridesOut[oldM]; !still {
				patch.PriceOverrides[oldM] = nil
			}
		}
		for oldM := range prev.ModelAliases {
			if mixedKept[oldM] {
				continue
			}
			if _, still := aliasesOut[oldM]; !still {
				patch.ModelAliases[oldM] = nil
			}
		}
		for m, ov := range overridesOut {
			cp := ov.Clone()
			patch.PriceOverrides[m] = &cp
			patch.ModelAliases[m] = nil
		}
		for m, al := range aliasesOut {
			v := al
			patch.ModelAliases[m] = &v
			patch.PriceOverrides[m] = nil
		}

		run := func() {
			var updated kongproto.UsageSettings
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := a.callUsageRPC(ctx, hostID, "usage.settings.update", patch, &updated)
			cancel()
			a.publishUsage(func() {
				if err != nil {
					if isUsageMethodNotFound(err) {
						a.usage.hostData.hostIncompatible[hostID] = true
						if firstErr == "" {
							firstErr = a.serverLabel(hostID) + ": " + tx.UsageHostNeedsUpdate()
						}
					} else if firstErr == "" {
						firstErr = a.formatAppError(err)
					}
				} else {
					delete(a.usage.hostData.hostIncompatible, hostID)
					a.usage.hostData.settingsByHost[hostID] = updated.Clone()
				}
				remaining--
				if remaining <= 0 {
					a.usage.dialogs.priceDialogSaving = false
					if firstErr != "" {
						a.usage.dialogs.priceDialogErr = firstErr
					} else {
						a.usage.dialogs.priceDialogOpen = false
						a.usage.hostData.loadedWinID = ""
						a.fetchUsageSummaries(false)
					}
					a.invalidateAllWindows()
				}
			})
		}
		a.runAgentRPC(run)
	}
}
