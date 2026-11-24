package main

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/usagesvc"
	"kong/locales"
)

func (a *app) openUsageModelDialog(provider usagesvc.ProviderKind, model string) {
	a.usage.activeModelProvider = provider
	a.usage.activeModelID = model
	a.usage.modelDialogOpen = true
	a.invalidateAllWindows()
}

func (a *app) openUsagePriceOverridesDialog(initialModel string) {
	a.usage.priceDialogOpen = true
	a.usage.priceDialogInitialModel = strings.TrimSpace(initialModel)
	a.usage.priceDialogErr = ""
	a.usage.priceDialogSaving = false

	// Default target: this device only. Prices and aliases are per-device
	// settings; viewing several devices must not imply writing to all of them.
	// Extra targets require an explicit user selection in the dialog.
	targets := make(map[string]bool)
	if conn, _, _ := a.usageHostReady(localServerID); conn && !a.usage.hostIncompatible[localServerID] {
		targets[localServerID] = true
	} else {
		for _, sid := range a.usageAllHostIDs() {
			if sid == localServerID {
				continue
			}
			conn, _, _ := a.usageHostReady(sid)
			if conn && !a.usage.hostIncompatible[sid] {
				targets[sid] = true
				break
			}
		}
	}
	if len(targets) == 0 {
		targets[localServerID] = true
	}
	a.usage.priceDialogTargets = targets
	a.rebuildPriceOverrideDraftRows()
	a.invalidateAllWindows()
}

func (a *app) rebuildPriceOverrideDraftRows() {
	var targetIDs []string
	for sid, on := range a.usage.priceDialogTargets {
		if on {
			targetIDs = append(targetIDs, sid)
		}
	}
	sort.Strings(targetIDs)

	// Refresh local settings snapshot if needed.
	for _, sid := range targetIDs {
		if _, ok := a.usage.settingsByHost[sid]; !ok && sid == localServerID && a.agentUseLocalFallback(localServerID) {
			if svc := a.ensureLocalUsageSvc(); svc != nil {
				a.usage.settingsByHost[sid] = svc.Settings()
			}
		}
	}

	modelSet := make(map[string]bool)
	for _, sid := range targetIDs {
		st := a.usage.settingsByHost[sid]
		for m := range st.PriceOverrides {
			modelSet[m] = true
		}
		for m := range st.ModelAliases {
			modelSet[m] = true
		}
	}
	if a.usage.priceDialogInitialModel != "" {
		modelSet[a.usage.priceDialogInitialModel] = true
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
		a.usage.priceDialogRowSeq++
		row := usagePriceDraftRow{
			key:      fmt.Sprintf("pr-%d", a.usage.priceDialogRowSeq),
			model:    m,
			mixed:    make(map[string]bool),
			fromDisk: true,
		}
		if len(targetIDs) > 0 {
			first := a.usage.settingsByHost[targetIDs[0]]
			firstAlias := first.ModelAliases[m]
			firstOv, firstHasOv := first.PriceOverrides[m]

			aliasMixed := false
			ovMixed := false
			for _, sid := range targetIDs[1:] {
				st := a.usage.settingsByHost[sid]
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
		a.usage.priceDialogRowSeq++
		rows = append(rows, usagePriceDraftRow{
			key:   fmt.Sprintf("pr-%d", a.usage.priceDialogRowSeq),
			mixed: make(map[string]bool),
		})
	}
	a.usage.priceDialogRows = rows
}

func (a *app) renderUsageModelDialog(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tx locales.Messages,
	win usagesvc.Window,
	mergedAll usagesvc.MergedUsage,
) {
	if !a.usage.modelDialogOpen {
		return
	}
	var envs []usagesvc.EnvSummaryInput
	for _, sid := range a.usageSelectedHostIDs() {
		if sum, ok := a.usage.summaries[sid]; ok {
			envs = append(envs, usagesvc.EnvSummaryInput{
				ServerID:    sid,
				ServerLabel: a.serverLabel(sid),
				Summary:     sum,
			})
		}
	}
	modelMerged := usagesvc.MergeModelSummary(envs, a.usage.activeModelProvider, a.usage.activeModelID)
	if len(modelMerged.Models) == 0 {
		a.usage.modelDialogOpen = false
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
		shareText = tx.UsageShareOfCost(usagesvc.FormatPercent(model.CostUSD / mergedAll.CostUSD))
	} else if tot := mergedAll.Totals.Total(); tot > 0 {
		shareText = tx.UsageShareOfTokens(usagesvc.FormatPercent(float64(model.Totals.Total()) / float64(tot)))
	}

	specs := a.agentSurfaces(t, p)

	ui.DialogBase(c.Key("usage-model-dialog"), &a.usage.modelDialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.45))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 720)
		panel.Clip().
			Background(specs.PopoverBg).
			Shadow(0, 20, 56, 0, ui.RGBA(0, 0, 0, 0.35))
		a.styleAdaptiveDialogPanel(c, panel, sheet, specs.PopoverBorder, 13, 0, 0, 0)
		if a.bindAdaptiveSheetGesture(c, "usage-model-dialog", sheet, &a.usage.modelDialogOpen, nil, backdrop, panel, 0.45, specs.PopoverBorder) {
			return
		}
		closeSize := a.touchControlSize(c, 28)
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() { a.usage.modelDialogOpen = false })
			ui.Column(c).FillWidth().Padding(18, 20).Gap(14).Children(func() {
				// Header
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
					usageProviderIcon(model.Provider).standardView(c, usageProviderSeriesColor(t, p, model.Provider))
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
					closeBtn.Children(func() { closeIcon.standardView(c, p.Muted) })
					closeBtn.OnClick(func() { a.usage.modelDialogOpen = false })
				})

				ui.Scroll(c.Key("usage-model-body-scroll")).FillWidth().MaxHeight(bodyMaxH).Shrink(1).Children(func() {
					ui.Column(c).FillWidth().Gap(14).Children(func() {
						// 4-stat grid
						ui.Row(c).FillWidth().Wrap().Gap(10).Children(func() {
							costVal := tx.UsageUnpriced()
							if !model.IsCostUnknown() {
								costVal = usagesvc.FormatUSD(model.CostUSD)
							}
							renderUsageStatCard(c, p, tx.UsageColCost(), costVal)
							renderUsageStatCard(c, p, tx.UsageColTokens(), usagesvc.FormatTokens(model.Totals.Total()))
							if per1M, ok := model.Per1MTokensUSD(); ok {
								renderUsageStatCard(c, p, tx.UsageModelPer1M(), usagesvc.FormatUSD(per1M))
							}
							if hit, ok := model.CacheHitShare(); ok {
								renderUsageStatCard(c, p, tx.UsageModelCacheHit(), usagesvc.FormatPercent(hit))
							}
						})

						// Single-model spline chart
						a.renderUsageProviderChart(c, t, p, tx, "usage-model-chart", win, modelMerged, chartMetric, true)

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
						ui.Text(c, tx.UsageModelUnpricedNote(usagesvc.FormatTokens(model.UnpricedTokens))).
							FontSize(12).TextColor(p.Muted).Grow(1).MinWidth(0)
						settingsPrimaryButton(c, "usage-model-set-price", p, tx.UsageSetPrice()).MinHeight(btnH).OnClick(func() {
							mID := model.Model
							a.usage.modelDialogOpen = false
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
	p uiPalette,
	tx locales.Messages,
) {
	if !a.usage.priceDialogOpen {
		return
	}
	specs := a.agentSurfaces(t, p)
	compact := a.viewport.UsableW < 640

	ui.DialogBase(c.Key("usage-price-dialog"), &a.usage.priceDialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.45))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 860)
		panel.Clip().
			Background(specs.PopoverBg).
			Shadow(0, 20, 56, 0, ui.RGBA(0, 0, 0, 0.35))
		a.styleAdaptiveDialogPanel(c, panel, sheet, specs.PopoverBorder, 13, 0, 0, 0)
		if a.bindAdaptiveSheetGesture(c, "usage-price-dialog", sheet && !a.usage.priceDialogSaving, &a.usage.priceDialogOpen, func() {
			if !a.usage.priceDialogSaving {
				a.usage.priceDialogOpen = false
			}
		}, backdrop, panel, 0.45, specs.PopoverBorder) {
			return
		}
		closeSize := a.touchControlSize(c, 28)
		btnH := a.touchControlSize(c, 30)
		rowsMaxH := min(float32(260), max(float32(120), bodyMaxH-84))
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() {
				if !a.usage.priceDialogSaving {
					a.usage.priceDialogOpen = false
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
						Label(tx.UsageClose()).Disabled(a.usage.priceDialogSaving)
					if closeBtn.Hovered() {
						closeBtn.Background(p.Hover)
					}
					closeBtn.Children(func() { closeIcon.standardView(c, p.Muted) })
					closeBtn.OnClick(func() { a.usage.priceDialogOpen = false })
				})

				// Apply-to host chips
				allHosts := a.usageAllHostIDs()
				if len(allHosts) > 1 {
					ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, tx.UsagePriceApplyTo()).FontSize(12).FontWeight(500).TextColor(p.Muted)
						for _, sid := range allHosts {
							conn, _, _ := a.usageHostReady(sid)
							selected := a.usage.priceDialogTargets[sid]
							chip := ui.ButtonBase(c.Key("price-target-"+sid)).MinHeight(a.touchControlSize(c, 24)).Padding(0, 10).Radius(6).
								Disabled(a.usage.priceDialogSaving || !conn).Label(a.serverLabel(sid))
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
								a.usage.priceDialogTargets[sid] = !a.usage.priceDialogTargets[sid]
								a.rebuildPriceOverrideDraftRows()
							})
						}
					})
				}

				if a.usage.priceDialogErr != "" {
					ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Shrink(0).
						Background(p.DangerContainer).Border(1, p.Danger.Alpha(0.35)).Children(func() {
						ui.Text(c, a.usage.priceDialogErr).FontSize(12).TextColor(p.DangerOnContainer).Selectable()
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
						for i := range a.usage.priceDialogRows {
							row := &a.usage.priceDialogRows[i]
							a.renderPriceOverrideRow(c, p, tx, i, row, compact)
						}
					})
				})

				// Footer buttons
				ui.Row(c).FillWidth().Padding(8, 0, 0, 0).BorderWidth(0.5, 0, 0, 0).BorderColor(p.Border).
					AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Wrap().Shrink(0).Children(func() {
					settingsButton(c, "usage-price-add", p, "+ "+tx.UsagePriceAddRow()).MinHeight(btnH).
						Disabled(a.usage.priceDialogSaving).OnClick(func() {
						a.usage.priceDialogRowSeq++
						a.usage.priceDialogRows = append(a.usage.priceDialogRows, usagePriceDraftRow{
							key:   fmt.Sprintf("pr-%d", a.usage.priceDialogRowSeq),
							mixed: make(map[string]bool),
						})
					})
					ui.Row(c).Gap(8).Children(func() {
						settingsButton(c, "usage-price-cancel", p, tx.UsagePriceCancel()).MinHeight(btnH).
							Disabled(a.usage.priceDialogSaving).OnClick(func() {
							a.usage.priceDialogOpen = false
						})
						settingsPrimaryButton(c, "usage-price-save", p, tx.UsagePriceSave()).MinHeight(btnH).
							Disabled(a.usage.priceDialogSaving).OnClick(func() {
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
	p uiPalette,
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
			Label(tx.UsagePriceReset()).Tooltip(tx.UsagePriceReset()).Disabled(a.usage.priceDialogSaving)
		if delBtn.Hovered() {
			delBtn.Background(p.Hover)
		}
		delBtn.Children(func() { closeIcon.standardView(c, p.Muted) })
		delBtn.OnClick(func() {
			a.usage.priceDialogRows = append(a.usage.priceDialogRows[:idx], a.usage.priceDialogRows[idx+1:]...)
		})
	}

	if compact {
		ui.Column(c.Key("row-" + row.key)).FillWidth().Padding(8).Radius(8).Background(p.SurfaceSubtle).Gap(6).Children(func() {
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				settingsTextField(c, "pm-model-"+row.key, &row.model, tx.UsagePriceColModel(), "model-id", 0).Grow(1).MinWidth(0)
				settingsTextField(c, "pm-alias-"+row.key, &row.alias, tx.UsagePriceColAlias(), aliasPlaceholder, 0).Grow(1).MinWidth(0).OnChange(func() {
					delete(row.mixed, "alias")
				})
				renderDelBtn()
			})
			if hasAlias {
				ui.Text(c, tx.UsagePriceCountedAs(strings.TrimSpace(row.alias))).FontSize(11.5).TextColor(p.Muted)
			} else {
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					settingsTextField(c, "pm-in-"+row.key, &row.input, tx.UsagePriceColInput(), ratePlaceholder("input", "0"), 0).Grow(1).MinWidth(0).OnChange(func() { delete(row.mixed, "input") })
					settingsTextField(c, "pm-out-"+row.key, &row.output, tx.UsagePriceColOutput(), ratePlaceholder("output", "0"), 0).Grow(1).MinWidth(0).OnChange(func() { delete(row.mixed, "output") })
				})
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					settingsTextField(c, "pm-cr-"+row.key, &row.cacheRead, tx.UsagePriceColCacheRead(), ratePlaceholder("cacheRead", tx.UsagePriceInputRateHint()), 0).Grow(1).MinWidth(0).OnChange(func() { delete(row.mixed, "cacheRead") })
					settingsTextField(c, "pm-cw-"+row.key, &row.cacheWrite, tx.UsagePriceColCacheWrite(), ratePlaceholder("cacheWrite", tx.UsagePriceInputRateHint()), 0).Grow(1).MinWidth(0).OnChange(func() { delete(row.mixed, "cacheWrite") })
				})
			}
		})
		return
	}

	ui.Row(c.Key("row-" + row.key)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		settingsTextField(c, "pm-model-"+row.key, &row.model, tx.UsagePriceColModel(), "model-id", 0).Grow(2).MinWidth(0)
		settingsTextField(c, "pm-alias-"+row.key, &row.alias, tx.UsagePriceColAlias(), aliasPlaceholder, 0).Grow(2).MinWidth(0).OnChange(func() {
			delete(row.mixed, "alias")
		})
		if hasAlias {
			ui.Box(c).Width(74*4+18).Height(28).Padding(0, 10).Radius(7).
				Background(p.SurfaceSubtle).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.UsagePriceCountedAs(strings.TrimSpace(row.alias))).
					FontSize(11.5).TextColor(p.Muted).SingleLine()
			})
		} else {
			settingsTextField(c, "pm-in-"+row.key, &row.input, tx.UsagePriceColInput(), ratePlaceholder("input", "0"), 74).
				OnChange(func() { delete(row.mixed, "input") })
			settingsTextField(c, "pm-out-"+row.key, &row.output, tx.UsagePriceColOutput(), ratePlaceholder("output", "0"), 74).
				OnChange(func() { delete(row.mixed, "output") })
			settingsTextField(c, "pm-cr-"+row.key, &row.cacheRead, tx.UsagePriceColCacheRead(), ratePlaceholder("cacheRead", tx.UsagePriceInputRateHint()), 74).
				OnChange(func() { delete(row.mixed, "cacheRead") })
			settingsTextField(c, "pm-cw-"+row.key, &row.cacheWrite, tx.UsagePriceColCacheWrite(), ratePlaceholder("cacheWrite", tx.UsagePriceInputRateHint()), 74).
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
	a.usage.priceDialogErr = ""

	var targetIDs []string
	for sid, on := range a.usage.priceDialogTargets {
		if on {
			targetIDs = append(targetIDs, sid)
		}
	}
	if len(targetIDs) == 0 {
		a.usage.priceDialogErr = tx.UsageEmptyHosts()
		return
	}

	aliasesOut := make(map[string]string)
	overridesOut := make(map[string]usagesvc.ModelPriceOverride)
	mixedKept := make(map[string]bool)

	for _, row := range a.usage.priceDialogRows {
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
			a.usage.priceDialogErr = tx.UsagePriceErrModelMissing()
			return
		}
		if row.mixed["alias"] && al == "" {
			mixedKept[m] = true
			continue
		}
		if al != "" {
			if al == m {
				a.usage.priceDialogErr = tx.UsagePriceErrSelfAlias()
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
			a.usage.priceDialogErr = tx.UsagePriceErrNumber()
			return
		}
		ov := usagesvc.ModelPriceOverride{
			InputCostPerMillionTokens:  inVal,
			OutputCostPerMillionTokens: outVal,
		}
		if crStr != "" {
			crVal, okCR := parseNonNegRate(crStr)
			if !okCR {
				a.usage.priceDialogErr = tx.UsagePriceErrNumber()
				return
			}
			ov.CacheReadCostPerMillionTokens = &crVal
		}
		if cwStr != "" {
			cwVal, okCW := parseNonNegRate(cwStr)
			if !okCW {
				a.usage.priceDialogErr = tx.UsagePriceErrNumber()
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
				a.usage.priceDialogErr = tx.UsagePriceErrAliasCycle()
				return
			}
			seen[cur] = true
			cur = aliasesOut[cur]
		}
	}

	a.usage.priceDialogSaving = true
	a.invalidateAllWindows()

	remaining := len(targetIDs)
	var firstErr string
	for _, sid := range targetIDs {
		hostID := sid
		prev := a.usage.settingsByHost[hostID]
		patch := usagesvc.UsageSettingsPatch{
			PriceOverrides: make(map[string]*usagesvc.ModelPriceOverride),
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
			var updated usagesvc.UsageSettings
			var err error
			runLocalUpdate := func() (usagesvc.UsageSettings, error) {
				svc := a.ensureLocalUsageSvc()
				if svc == nil {
					return usagesvc.UsageSettings{}, context.Canceled
				}
				u, _, uErr := svc.UpdateSettings(patch)
				return u, uErr
			}
			if hostID == localServerID && a.agentUseLocalFallback(localServerID) {
				updated, err = runLocalUpdate()
			} else {
				cli := a.serverClientFor(hostID)
				if cli == nil {
					err = hostNotConnectedError{serverID: hostID}
				} else {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					_, err = cli.Call(ctx, "usage.settings.update", patch, &updated)
					cancel()
					if err != nil && hostID == localServerID && isUsageMethodNotFound(err) {
						updated, err = runLocalUpdate()
					}
				}
			}
			a.publishUsage(func() {
				if err != nil {
					if isUsageMethodNotFound(err) {
						a.usage.hostIncompatible[hostID] = true
						if firstErr == "" {
							firstErr = a.serverLabel(hostID) + ": " + tx.UsageHostNeedsUpdate()
						}
					} else if firstErr == "" {
						firstErr = a.formatAppError(err)
					}
				} else {
					delete(a.usage.hostIncompatible, hostID)
					a.usage.settingsByHost[hostID] = updated.Clone()
				}
				remaining--
				if remaining <= 0 {
					a.usage.priceDialogSaving = false
					if firstErr != "" {
						a.usage.priceDialogErr = firstErr
					} else {
						a.usage.priceDialogOpen = false
						a.usage.loadedWinID = ""
						a.fetchUsageSummaries(false)
					}
					a.invalidateAllWindows()
				}
			})
		}
		if !a.runtimeReady && hostID == localServerID && a.agentUseLocalFallback(localServerID) {
			run()
		} else {
			go run()
		}
	}
}

func usageSourceIDFromURL(rawURL string, existing map[string]usagesvc.LimitSourceConfig) string {
	base := "cliproxy"
	if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
		host := strings.ToLower(strings.TrimSpace(u.Hostname()))
		var b strings.Builder
		lastDash := false
		for _, r := range host {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				b.WriteRune(r)
				lastDash = false
			} else if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
		if p := strings.TrimSpace(u.Port()); p != "" {
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
			}
			b.WriteString(p)
		}
		if slug := strings.Trim(b.String(), "-"); slug != "" {
			base = "cliproxy-" + slug
		}
	}
	if _, ok := existing[base]; !ok {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if _, ok := existing[cand]; !ok {
			return cand
		}
	}
}

func (a *app) openUsageLimitSourcesDialog(hostID string) {
	target := strings.TrimSpace(hostID)
	if target == "" {
		candidates := a.usageSelectedHostIDs()
		if len(candidates) == 0 {
			candidates = a.usageAllHostIDs()
		}
		for _, sid := range candidates {
			if sid == localServerID {
				target = sid
				break
			}
		}
		if target == "" && len(candidates) > 0 {
			target = candidates[0]
		}
		if target == "" {
			target = localServerID
		}
	}
	a.usage.hubsTargetHost = target
	a.usage.hubsAddURL = ""
	a.usage.hubsAddKey = ""
	a.usage.hubsAddLabel = ""
	a.usage.hubsErr = ""
	a.usage.hubsConfirmRemoveID = ""
	a.usage.hubsSaving = false
	a.usage.hubsDialogOpen = true
	a.invalidateAllWindows()
}

func (a *app) renderUsageLimitSourcesDialog(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tx locales.Messages,
) {
	if !a.usage.hubsDialogOpen {
		return
	}
	specs := a.agentSurfaces(t, p)

	ui.DialogBase(c.Key("usage-hubs-dialog"), &a.usage.hubsDialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.45))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 640)
		panel.Clip().
			Background(specs.PopoverBg).
			Shadow(0, 20, 56, 0, ui.RGBA(0, 0, 0, 0.35))
		a.styleAdaptiveDialogPanel(c, panel, sheet, specs.PopoverBorder, 13, 0, 0, 0)
		if a.bindAdaptiveSheetGesture(c, "usage-hubs-dialog", sheet && !a.usage.hubsSaving, &a.usage.hubsDialogOpen, func() {
			if !a.usage.hubsSaving {
				a.usage.hubsDialogOpen = false
			}
		}, backdrop, panel, 0.45, specs.PopoverBorder) {
			return
		}
		closeSize := a.touchControlSize(c, 28)
		btnH := a.touchControlSize(c, 30)

		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() {
				if !a.usage.hubsSaving {
					a.usage.hubsDialogOpen = false
				}
			})
			ui.Column(c).FillWidth().Padding(18, 20).Gap(14).Children(func() {
				// Header
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, tx.UsageHubsTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
						ui.Text(c, tx.UsageHubsSubtitle()).FontSize(12).TextColor(p.Muted)
					})
					closeBtn := ui.ButtonBase(c.Key("usage-hubs-close")).Size(closeSize, closeSize).Radius(7).Center().
						Label(tx.UsageClose()).Disabled(a.usage.hubsSaving)
					if closeBtn.Hovered() {
						closeBtn.Background(p.Hover)
					}
					closeBtn.Children(func() { closeIcon.standardView(c, p.Muted) })
					closeBtn.OnClick(func() { a.usage.hubsDialogOpen = false })
				})

				allHosts := a.usageAllHostIDs()
				if a.usage.hubsTargetHost == "" && len(allHosts) > 0 {
					a.usage.hubsTargetHost = allHosts[0]
				}
				hostID := a.usage.hubsTargetHost
				if len(allHosts) > 1 {
					ui.Row(c).FillWidth().Gap(6).Wrap().Shrink(0).Children(func() {
						for _, sid := range allHosts {
							selected := sid == hostID
							pill := ui.ButtonBase(c.Key("usage-hub-host-"+sid)).Padding(5, 11).Radius(999).
								Label(a.serverLabel(sid))
							if selected {
								pill.Background(p.Accent).Border(1, p.Accent)
							} else {
								pill.Background(p.SurfaceRaised).Border(1, p.Border)
							}
							if !selected && pill.Hovered() {
								pill.Background(p.Hover)
							}
							fg := p.Text
							if selected {
								fg = p.AccentOnSolid
							}
							pill.Children(func() {
								ui.Text(c, a.serverLabel(sid)).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
							})
							sidCopy := sid
							pill.OnClick(func() {
								a.usage.hubsTargetHost = sidCopy
								a.usage.hubsConfirmRemoveID = ""
								a.usage.hubsErr = ""
							})
						}
					})
				}

				settings := a.usage.settingsByHost[hostID]
				sourceIDs := make([]string, 0, len(settings.LimitSources))
				for id := range settings.LimitSources {
					sourceIDs = append(sourceIDs, id)
				}
				sort.Slice(sourceIDs, func(i, j int) bool {
					li := strings.ToLower(settings.LimitSources[sourceIDs[i]].Label + "|" + settings.LimitSources[sourceIDs[i]].URL + "|" + sourceIDs[i])
					rj := strings.ToLower(settings.LimitSources[sourceIDs[j]].Label + "|" + settings.LimitSources[sourceIDs[j]].URL + "|" + sourceIDs[j])
					return li < rj
				})

				ui.Scroll(c.Key("usage-hubs-body-scroll")).FillWidth().MaxHeight(bodyMaxH).Shrink(1).Children(func() {
					ui.Column(c).FillWidth().Gap(12).Children(func() {
						if len(sourceIDs) == 0 {
							ui.Box(c).FillWidth().Padding(14, 16).Radius(10).
								Background(p.SurfaceRaised).Border(1, p.Border).Children(func() {
								ui.Text(c, tx.UsageHubsEmpty()).FontSize(12.5).TextColor(p.Muted)
							})
						} else {
							for _, id := range sourceIDs {
								src := settings.LimitSources[id]
								dispLabel := strings.TrimSpace(src.Label)
								if dispLabel == "" {
									if u, err := url.Parse(src.URL); err == nil && u.Host != "" {
										dispLabel = u.Host
									} else {
										dispLabel = src.URL
									}
								}
								idCopy := id
								srcCopy := src
								dispCopy := dispLabel

								ui.Column(c.Key("usage-hub-item-"+id)).FillWidth().Padding(11, 13).Radius(10).
									Background(p.SurfaceRaised).Border(1, p.Border).Gap(8).Children(func() {
									ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
										ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
											ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
												ui.Text(c, dispCopy).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine()
												if srcCopy.HasKey || srcCopy.ManagementKey != "" {
													ui.Box(c).Padding(2, 7).Radius(999).
														Background(p.AccentContainer).Children(func() {
														ui.Text(c, tx.UsageHubsSavedKey()).FontSize(10.5).FontWeight(500).
															TextColor(p.AccentOnContainer).SingleLine()
													})
												}
												if !srcCopy.Enabled {
													ui.Box(c).Padding(2, 7).Radius(999).
														Background(specs.PopoverBg).Border(1, p.Border).Children(func() {
														ui.Text(c, tx.UsageHubsDisabledTag()).FontSize(10.5).FontWeight(500).
															TextColor(p.Muted).SingleLine()
													})
												}
											})
											ui.Text(c, srcCopy.URL).FontSize(11.5).TextColor(p.Muted).SingleLine()
										})

										ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
											toggleLabel := tx.UsageHubsDisable()
											if !srcCopy.Enabled {
												toggleLabel = tx.UsageHubsEnable()
											}
											settingsButton(c, "usage-hub-toggle-"+idCopy, p, toggleLabel).
												MinHeight(btnH).Disabled(a.usage.hubsSaving).OnClick(func() {
												updated := srcCopy
												updated.Enabled = !updated.Enabled
												updated.ManagementKey = ""
												a.saveLimitSourcesPatch(hostID, map[string]*usagesvc.LimitSourceConfig{
													idCopy: &updated,
												}, false)
											})
											settingsButton(c, "usage-hub-rm-"+idCopy, p, tx.UsageHubsRemoveBtn()).
												MinHeight(btnH).Disabled(a.usage.hubsSaving).OnClick(func() {
												a.usage.hubsErr = ""
												if a.usage.hubsConfirmRemoveID == idCopy {
													a.usage.hubsConfirmRemoveID = ""
												} else {
													a.usage.hubsConfirmRemoveID = idCopy
												}
											})
										})
									})

									if a.usage.hubsConfirmRemoveID == idCopy {
										ui.Column(c).FillWidth().Padding(10, 12).Radius(8).
											Background(p.DangerContainer).Border(1, p.Danger.Alpha(0.35)).Gap(8).Children(func() {
											ui.Text(c, tx.UsageHubsRemoveConfirm(dispCopy)).
												FontSize(12.5).FontWeight(600).TextColor(p.DangerOnContainer)
											ui.Text(c, tx.UsageHubsRemoveDesc()).
												FontSize(11.5).TextColor(p.DangerOnContainer)
											ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
												settingsButton(c, "usage-hub-rm-cancel-"+idCopy, p, tx.UsagePriceCancel()).
													MinHeight(btnH).Disabled(a.usage.hubsSaving).OnClick(func() {
													a.usage.hubsConfirmRemoveID = ""
												})
												settingsDangerButton(c, "usage-hub-rm-confirm-"+idCopy, p, tx.UsageHubsRemoveConfirmBtn()).
													MinHeight(btnH).Disabled(a.usage.hubsSaving).OnClick(func() {
													a.saveLimitSourcesPatch(hostID, map[string]*usagesvc.LimitSourceConfig{
														idCopy: nil,
													}, false)
												})
											})
										})
									}
								})
							}
						}

						if a.usage.hubsErr != "" {
							ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
								Background(p.DangerContainer).Border(1, p.Danger.Alpha(0.35)).Children(func() {
								ui.Text(c, a.usage.hubsErr).FontSize(12).TextColor(p.DangerOnContainer).Selectable()
							})
						}

						// Add hub form
						ui.Column(c).FillWidth().Padding(13, 14).Radius(10).
							Background(p.SurfaceRaised).Border(1, p.Border).Gap(10).Children(func() {
							ui.Text(c, tx.UsageHubsAddTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
							ui.Column(c).FillWidth().Gap(4).Children(func() {
								ui.Text(c, tx.UsageHubsAddURL()).FontSize(11.5).FontWeight(500).TextColor(p.Muted)
								settingsTextField(c, "usage-hub-url", &a.usage.hubsAddURL, tx.UsageHubsAddURL(), "https://hub.example.com", 0).FillWidth()
							})
							ui.Column(c).FillWidth().Gap(4).Children(func() {
								ui.Text(c, tx.UsageHubsAddKey()).FontSize(11.5).FontWeight(500).TextColor(p.Muted)
								settingsTextField(c, "usage-hub-key", &a.usage.hubsAddKey, tx.UsageHubsAddKey(), "••••••••", 0).FillWidth().Password()
							})
							ui.Column(c).FillWidth().Gap(4).Children(func() {
								ui.Text(c, tx.UsageHubsAddLabel()).FontSize(11.5).FontWeight(500).TextColor(p.Muted)
								settingsTextField(c, "usage-hub-label", &a.usage.hubsAddLabel, tx.UsageHubsAddLabel(), tx.UsageHubsAddLabelHint(), 0).FillWidth()
							})
							ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
								settingsPrimaryButton(c, "usage-hub-add-btn", p, tx.UsageHubsAddBtn()).
									MinHeight(btnH).Disabled(a.usage.hubsSaving).OnClick(func() {
									rawURL := strings.TrimSpace(a.usage.hubsAddURL)
									rawKey := strings.TrimSpace(a.usage.hubsAddKey)
									u, err := url.Parse(rawURL)
									if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || rawKey == "" {
										a.usage.hubsErr = tx.UsageHubsErrInvalid()
										return
									}
									normURL := strings.TrimRight(rawURL, "/")
									lbl := strings.TrimSpace(a.usage.hubsAddLabel)
									if lbl == "" {
										lbl = u.Host
									}
									newID := usageSourceIDFromURL(normURL, settings.LimitSources)
									cfg := usagesvc.LimitSourceConfig{
										Kind:          "cliproxy",
										Label:         lbl,
										URL:           normURL,
										ManagementKey: rawKey,
										Enabled:       true,
									}
									a.saveLimitSourcesPatch(hostID, map[string]*usagesvc.LimitSourceConfig{
										newID: &cfg,
									}, true)
								})
							})
						})
					})
				})

				// Footer
				ui.Row(c).FillWidth().Padding(8, 0, 0, 0).BorderWidth(0.5, 0, 0, 0).BorderColor(p.Border).
					AlignItems(ui.Center).Justify(ui.End).Shrink(0).Children(func() {
					settingsButton(c, "usage-hubs-done", p, tx.UsageClose()).
						MinHeight(btnH).Disabled(a.usage.hubsSaving).OnClick(func() {
						a.usage.hubsDialogOpen = false
					})
				})
			})
		})
	})
}

func (a *app) saveLimitSourcesPatch(
	hostID string,
	sources map[string]*usagesvc.LimitSourceConfig,
	clearAddForm bool,
) {
	if hostID == "" {
		a.usage.hubsErr = a.msg().UsageEmptyHosts()
		return
	}
	a.usage.hubsSaving = true
	a.usage.hubsErr = ""
	patch := usagesvc.UsageSettingsPatch{LimitSources: sources}

	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		var updated usagesvc.UsageSettings
		var err error
		if hostID == localServerID && a.agentUseLocalFallback(localServerID) {
			updated, _, err = a.ensureLocalUsageSvc().UpdateSettings(patch)
		} else {
			cli := a.serverClientFor(hostID)
			if cli == nil {
				err = hostNotConnectedError{serverID: hostID}
			} else {
				_, err = cli.Call(ctx, "usage.settings.update", patch, &updated)
				if err != nil && hostID == localServerID && isUsageMethodNotFound(err) {
					updated, _, err = a.ensureLocalUsageSvc().UpdateSettings(patch)
				}
			}
		}

		a.publishUsage(func() {
			a.usage.hubsSaving = false
			if err != nil {
				a.usage.hubsErr = a.formatAppError(err)
			} else {
				delete(a.usage.hostIncompatible, hostID)
				a.usage.settingsByHost[hostID] = updated.Clone()
				a.usage.hubsConfirmRemoveID = ""
				if clearAddForm {
					a.usage.hubsAddURL = ""
					a.usage.hubsAddKey = ""
					a.usage.hubsAddLabel = ""
				}
				a.fetchUsageLimits(true)
			}
			a.invalidateAllWindows()
		})
	}
	if !a.runtimeReady && hostID == localServerID && a.agentUseLocalFallback(localServerID) {
		run()
	} else {
		go run()
	}
}

func (a *app) openUsageRedeemDialog(
	hostID string,
	prov usagesvc.ProviderKind,
	seg usagesvc.PoolSegment,
	opt *usagesvc.ResetCreditOption,
) {
	if hostID == "" {
		hostID = localServerID
	}
	in := usagesvc.ConsumeResetCreditInput{
		Driver:     prov,
		AccountKey: seg.AccountKey,
		SourceID:   seg.SourceID,
		AccountID:  seg.HubAccountID,
	}
	tx := a.msg()
	desc := tx.UsageLimitsRedeemGenericDesc()
	if opt != nil {
		in.CreditID = opt.CreditID
		if opt.Description != "" {
			lbl := opt.Label
			if lbl == "" {
				lbl = opt.CreditID
			}
			desc = tx.UsageLimitsRedeemOptionDesc(lbl, opt.Description)
		}
	} else if seg.ResetCredits != nil && seg.ResetCredits.NextCreditID != "" {
		in.CreditID = seg.ResetCredits.NextCreditID
	}

	a.usage.redeemHostID = hostID
	a.usage.redeemInput = in
	a.usage.redeemConfirmDesc = desc
	a.usage.redeemErr = ""
	a.usage.redeemStatus = ""
	a.usage.redeemBusy = false
	a.usage.redeemDialogOpen = true
	a.invalidateAllWindows()
}

func (a *app) renderUsageRedeemDialog(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tx locales.Messages,
) {
	if !a.usage.redeemDialogOpen {
		return
	}
	specs := a.agentSurfaces(t, p)

	ui.DialogBase(c.Key("usage-redeem-dialog"), &a.usage.redeemDialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.45))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 460)
		panel.Clip().
			Background(specs.PopoverBg).
			Shadow(0, 20, 56, 0, ui.RGBA(0, 0, 0, 0.35))
		a.styleAdaptiveDialogPanel(c, panel, sheet, specs.PopoverBorder, 13, 0, 0, 0)
		if a.bindAdaptiveSheetGesture(c, "usage-redeem-dialog", sheet && !a.usage.redeemBusy, &a.usage.redeemDialogOpen, func() {
			if !a.usage.redeemBusy {
				a.usage.redeemDialogOpen = false
			}
		}, backdrop, panel, 0.45, specs.PopoverBorder) {
			return
		}
		closeSize := a.touchControlSize(c, 28)
		btnH := a.touchControlSize(c, 30)

		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() {
				if !a.usage.redeemBusy {
					a.usage.redeemDialogOpen = false
				}
			})
			ui.Column(c).FillWidth().Padding(18, 20).Gap(14).Children(func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.UsageLimitsRedeemTitle()).FontSize(15).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0)
					closeBtn := ui.ButtonBase(c.Key("usage-redeem-close")).Size(closeSize, closeSize).Radius(7).Center().
						Label(tx.UsageClose()).Disabled(a.usage.redeemBusy)
					if closeBtn.Hovered() {
						closeBtn.Background(p.Hover)
					}
					closeBtn.Children(func() { closeIcon.standardView(c, p.Muted) })
					closeBtn.OnClick(func() { a.usage.redeemDialogOpen = false })
				})

				desc := a.usage.redeemConfirmDesc
				if desc == "" {
					desc = tx.UsageLimitsRedeemGenericDesc()
				}
				ui.Text(c, desc).FontSize(12.5).TextColor(p.Muted)

				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
					settingsButton(c, "usage-redeem-cancel", p, tx.UsagePriceCancel()).
						MinHeight(btnH).Disabled(a.usage.redeemBusy).OnClick(func() {
						a.usage.redeemDialogOpen = false
					})
					settingsPrimaryButton(c, "usage-redeem-confirm", p, tx.UsageLimitsRedeemConfirmBtn()).
						MinHeight(btnH).Disabled(a.usage.redeemBusy).OnClick(func() {
						a.confirmUsageRedeem()
					})
				})
			})
		})
	})
}

func (a *app) confirmUsageRedeem() {
	if a.usage.redeemBusy {
		return
	}
	hostID := a.usage.redeemHostID
	in := a.usage.redeemInput
	a.usage.redeemBusy = true
	a.usage.redeemErr = ""
	a.usage.redeemStatus = ""

	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		var res usagesvc.ConsumeResetCreditResult
		var err error
		if hostID == localServerID && a.agentUseLocalFallback(localServerID) {
			res, err = a.ensureLocalUsageSvc().ConsumeResetCredit(ctx, in)
		} else {
			cli := a.serverClientFor(hostID)
			if cli == nil {
				err = hostNotConnectedError{serverID: hostID}
			} else {
				_, err = cli.Call(ctx, "usage.limits.consumeResetCredit", in, &res)
				if err != nil && hostID == localServerID && isUsageMethodNotFound(err) {
					res, err = a.ensureLocalUsageSvc().ConsumeResetCredit(ctx, in)
				}
			}
		}

		a.publishUsage(func() {
			a.usage.redeemBusy = false
			a.usage.redeemDialogOpen = false
			tx := a.msg()
			if err != nil {
				a.usage.redeemErr = a.formatAppError(err)
			} else {
				switch res.Outcome {
				case "reset":
					a.usage.redeemStatus = tx.UsageLimitsOutcomeReset()
					a.fetchUsageLimits(true)
				case "nothingToReset":
					a.usage.redeemStatus = tx.UsageLimitsOutcomeNothing()
				case "noCredit":
					a.usage.redeemStatus = tx.UsageLimitsOutcomeNoCredit()
				case "alreadyRedeemed":
					a.usage.redeemStatus = tx.UsageLimitsOutcomeRedeemed()
				default:
					a.usage.redeemStatus = res.Outcome
				}
				if res.Warning != "" && a.usage.redeemStatus != "" {
					a.usage.redeemStatus += " · " + res.Warning
				}
			}
			a.invalidateAllWindows()
		})
	}
	if !a.runtimeReady && hostID == localServerID && a.agentUseLocalFallback(localServerID) {
		run()
	} else {
		go run()
	}
}
