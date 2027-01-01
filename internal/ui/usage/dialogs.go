package usage

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (u *Controller) openUsageModelDialog(provider kongproto.ProviderKind, model string) {
	u.Dialogs.ActiveModelProvider = provider
	u.Dialogs.ActiveModelID = model
	u.Dialogs.ModelDialogOpen = true
	u.host.InvalidateAllWindows()
}

func (u *Controller) openUsagePriceOverridesDialog(initialModel string) {
	u.Dialogs.PriceDialogOpen = true
	u.Dialogs.PriceDialogInitialModel = strings.TrimSpace(initialModel)
	u.Dialogs.PriceDialogErr = ""
	u.Dialogs.PriceDialogSaving = false

	// Default target: this device only. Prices and aliases are per-device
	// settings; viewing several devices must not imply writing to all of them.
	// Extra targets require an explicit user selection in the dialog.
	targets := make(map[string]bool)
	if conn, _, _ := u.host.HostReady(kit.LocalServerID); conn && !u.HostData.HostIncompatible[kit.LocalServerID] {
		targets[kit.LocalServerID] = true
	} else {
		for _, sid := range u.host.AllHostIDs() {
			if sid == kit.LocalServerID {
				continue
			}
			conn, _, _ := u.host.HostReady(sid)
			if conn && !u.HostData.HostIncompatible[sid] {
				targets[sid] = true
				break
			}
		}
	}
	if len(targets) == 0 {
		targets[kit.LocalServerID] = true
	}
	u.Dialogs.PriceDialogTargets = targets
	u.rebuildPriceOverrideDraftRows()
	u.host.InvalidateAllWindows()
}

func (u *Controller) rebuildPriceOverrideDraftRows() {
	var targetIDs []string
	for sid, on := range u.Dialogs.PriceDialogTargets {
		if on {
			targetIDs = append(targetIDs, sid)
		}
	}
	sort.Strings(targetIDs)

	modelSet := make(map[string]bool)
	for _, sid := range targetIDs {
		st := u.HostData.SettingsByHost[sid]
		for m := range st.PriceOverrides {
			modelSet[m] = true
		}
		for m := range st.ModelAliases {
			modelSet[m] = true
		}
	}
	if u.Dialogs.PriceDialogInitialModel != "" {
		modelSet[u.Dialogs.PriceDialogInitialModel] = true
	}

	models := make([]string, 0, len(modelSet))
	for m := range modelSet {
		models = append(models, m)
	}
	sort.Strings(models)

	formatRate := func(v float64) string {
		return strconv.FormatFloat(v, 'f', -1, 64)
	}

	rows := make([]PriceDraftRow, 0, len(models)+1)
	for _, m := range models {
		u.Dialogs.PriceDialogRowSeq++
		row := PriceDraftRow{
			Key:      fmt.Sprintf("pr-%d", u.Dialogs.PriceDialogRowSeq),
			Model:    m,
			Mixed:    make(map[string]bool),
			FromDisk: true,
		}
		if len(targetIDs) > 0 {
			first := u.HostData.SettingsByHost[targetIDs[0]]
			firstAlias := first.ModelAliases[m]
			firstOv, firstHasOv := first.PriceOverrides[m]

			aliasMixed := false
			ovMixed := false
			for _, sid := range targetIDs[1:] {
				st := u.HostData.SettingsByHost[sid]
				if st.ModelAliases[m] != firstAlias {
					aliasMixed = true
				}
				ov, hasOv := st.PriceOverrides[m]
				if hasOv != firstHasOv || ov != firstOv {
					ovMixed = true
				}
			}
			if aliasMixed {
				row.Mixed["alias"] = true
			} else {
				row.Alias = firstAlias
			}
			if ovMixed {
				row.Mixed["input"] = true
				row.Mixed["output"] = true
				row.Mixed["cacheRead"] = true
				row.Mixed["cacheWrite"] = true
			} else if firstHasOv {
				row.Input = formatRate(firstOv.InputCostPerMillionTokens)
				row.Output = formatRate(firstOv.OutputCostPerMillionTokens)
				if firstOv.CacheReadCostPerMillionTokens != nil {
					row.CacheRead = formatRate(*firstOv.CacheReadCostPerMillionTokens)
				}
				if firstOv.CacheWriteCostPerMillionTokens != nil {
					row.CacheWrite = formatRate(*firstOv.CacheWriteCostPerMillionTokens)
				}
			}
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		u.Dialogs.PriceDialogRowSeq++
		rows = append(rows, PriceDraftRow{
			Key:   fmt.Sprintf("pr-%d", u.Dialogs.PriceDialogRowSeq),
			Mixed: make(map[string]bool),
		})
	}
	u.Dialogs.PriceDialogRows = rows
}

func (u *Controller) renderUsageModelDialog(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	win kongproto.Window,
	mergedAll kongproto.MergedUsage,
) {
	if !u.Dialogs.ModelDialogOpen {
		return
	}
	var envs []kongproto.EnvSummaryInput
	for _, sid := range u.usageSelectedHostIDs() {
		if sum, ok := u.HostData.Summaries[sid]; ok {
			envs = append(envs, kongproto.EnvSummaryInput{
				ServerID:    sid,
				ServerLabel: u.host.ServerLabel(sid),
				Summary:     sum,
			})
		}
	}
	modelMerged := kongproto.MergeModelSummary(envs, u.Dialogs.ActiveModelProvider, u.Dialogs.ActiveModelID)
	if len(modelMerged.Models) == 0 {
		u.Dialogs.ModelDialogOpen = false
		return
	}
	model := modelMerged.Models[0]
	isCost := u.host.UsagePrefs().Metric != "tokens"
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

	popBg, popBorder := u.host.PopoverSurface(t, p)

	kit.DialogBase(c.Key("usage-model-dialog"), &u.Dialogs.ModelDialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.45))
		sheet, bodyMaxH := u.host.ConfigureAdaptiveDialog(c, backdrop, panel, 720)
		panel.Clip().
			Background(popBg).
			Shadow(0, 20, 56, 0, ui.RGBA(0, 0, 0, 0.35))
		u.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: popBorder, DesktopRadius: 13})
		if u.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "usage-model-dialog", Sheet: sheet, Open: &u.Dialogs.ModelDialogOpen, BaseAlpha: 0.45, BorderColor: popBorder}) {
			return
		}
		closeSize := u.host.TouchControlSize(c, 28)
		btnH := u.host.TouchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() { u.Dialogs.ModelDialogOpen = false })
			ui.Column(c).FillWidth().Padding(18, 20).Gap(14).Children(func() {
				// Header
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
					usageProviderIcon(model.Provider).StandardView(c, usageProviderSeriesColor(t, p, model.Provider))
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, model.Model).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…")
						sub := kit.ProviderDisplayName(model.Provider)
						if shareText != "" {
							sub += " · " + shareText
						}
						ui.Text(c, sub).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
					})
					closeBtn := ui.ButtonBase(c.Key("usage-model-close")).Size(closeSize, closeSize).Radius(7).Center().
						Label(tx.UsageClose()).Tooltip(tx.UsageClose())
					if kit.TouchHover(c, closeBtn) {
						closeBtn.Background(p.Hover)
					}
					closeBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
					closeBtn.OnClick(func() { u.Dialogs.ModelDialogOpen = false })
				})

				ui.Scroll(c.Key("usage-model-body-scroll")).FillWidth().MaxHeight(bodyMaxH).Shrink(1).Children(func() {
					ui.Column(c).FillWidth().Gap(14).Children(func() {
						// 4-stat grid
						ui.Row(c).FillWidth().Wrap().Gap(10).Children(func() {
							costVal := tx.UsageUnpriced()
							if !model.IsCostUnknown() {
								costVal = kongproto.FormatUSD(model.CostUSD)
							}
							renderUsageStatCard(c, t, p, sheet, tx.UsageColCost(), costVal)
							renderUsageStatCard(c, t, p, sheet, tx.UsageColTokens(), kongproto.FormatTokens(model.Totals.Total()))
							if per1M, ok := model.Per1MTokensUSD(); ok {
								renderUsageStatCard(c, t, p, sheet, tx.UsageModelPer1M(), kongproto.FormatUSD(per1M))
							}
							if hit, ok := model.CacheHitShare(); ok {
								renderUsageStatCard(c, t, p, sheet, tx.UsageModelCacheHit(), kongproto.FormatPercent(hit))
							}
						})

						// Single-model spline chart
						u.renderUsageProviderChart(c, usageViewCtx{t: t, p: p, tx: tx, win: win, merged: modelMerged}, usageChartSpec{
							key: "usage-model-chart", metric: chartMetric, singleSeriesOnly: true,
						})

						// Share bars
						if !model.IsCostUnknown() && model.CostUSD > 0 {
							renderUsageCategoryCostBar(c, t, p, tx, sheet, "model-cost-cat", model.CategoryCost)
						}
						if model.Totals.Total() > 0 {
							renderUsageTokenTypeBar(c, t, p, tx, sheet, "model-tok-cat", model.Totals)
						}
						if model.SpeedCost.Fast+model.SpeedCost.Ultrafast > 0 {
							renderUsageSpeedCostBar(c, t, p, tx, sheet, "model-speed-cat", model.SpeedCost)
						}
					})
				})

				// Footer action when any tokens lack pricing
				if model.UnpricedTokens > 0 {
					ui.Row(c).FillWidth().Padding(10, 0, 0, 0).BorderWidth(0.5, 0, 0, 0).BorderColor(p.Border).
						AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(12).Shrink(0).Children(func() {
						ui.Text(c, tx.UsageModelUnpricedNote(kongproto.FormatTokens(model.UnpricedTokens))).
							FontSize(kit.FontLabel).TextColor(p.Muted).Grow(1).MinWidth(0)
						kit.SettingsPrimaryButton(c, "usage-model-set-price", p, tx.UsageSetPrice()).MinHeight(btnH).OnClick(func() {
							mID := model.Model
							u.Dialogs.ModelDialogOpen = false
							u.openUsagePriceOverridesDialog(mID)
						})
					})
				}
			})
		})
	})
}

func (u *Controller) renderUsagePriceOverridesDialog(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
) {
	if !u.Dialogs.PriceDialogOpen {
		return
	}
	popBg, popBorder := u.host.PopoverSurface(t, p)
	compact := u.host.Viewport().UsableW < 640

	kit.DialogBase(c.Key("usage-price-dialog"), &u.Dialogs.PriceDialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.45))
		sheet, bodyMaxH := u.host.ConfigureAdaptiveDialog(c, backdrop, panel, 860)
		panel.Clip().
			Background(popBg).
			Shadow(0, 20, 56, 0, ui.RGBA(0, 0, 0, 0.35))
		u.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: popBorder, DesktopRadius: 13})
		if u.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "usage-price-dialog", Sheet: sheet && !u.Dialogs.PriceDialogSaving, Open: &u.Dialogs.PriceDialogOpen, OnDismiss: func() {
			if !u.Dialogs.PriceDialogSaving {
				u.Dialogs.PriceDialogOpen = false
			}
		}, BaseAlpha: 0.45, BorderColor: popBorder}) {
			return
		}
		closeSize := u.host.TouchControlSize(c, 28)
		btnH := u.host.TouchControlSize(c, 30)
		rowsMaxH := min(float32(260), max(float32(120), bodyMaxH-84))
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() {
				if !u.Dialogs.PriceDialogSaving {
					u.Dialogs.PriceDialogOpen = false
				}
			})
			ui.Column(c).FillWidth().Padding(18, 20).Gap(14).Children(func() {
				// Header
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, tx.UsagePriceTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
						ui.Text(c, tx.UsagePriceSubtitle()).FontSize(kit.FontLabel).TextColor(p.Muted)
					})
					closeBtn := ui.ButtonBase(c.Key("usage-price-close")).Size(closeSize, closeSize).Radius(7).Center().
						Label(tx.UsageClose()).Disabled(u.Dialogs.PriceDialogSaving)
					if kit.TouchHover(c, closeBtn) {
						closeBtn.Background(p.Hover)
					}
					closeBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
					closeBtn.OnClick(func() { u.Dialogs.PriceDialogOpen = false })
				})

				// Apply-to host chips
				allHosts := u.host.AllHostIDs()
				if len(allHosts) > 1 {
					ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, tx.UsagePriceApplyTo()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Muted)
						for _, sid := range allHosts {
							conn, _, _ := u.host.HostReady(sid)
							selected := u.Dialogs.PriceDialogTargets[sid]
							chip := ui.ButtonBase(c.Key("price-target-"+sid)).MinHeight(u.host.TouchControlSize(c, 24)).Padding(0, 10).Radius(6).
								Disabled(u.Dialogs.PriceDialogSaving || !conn).Label(u.host.ServerLabel(sid))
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
								ui.Text(c, u.host.ServerLabel(sid)).FontSize(kit.FontLabel).TextColor(fg).SingleLine()
							})
							sidCopy := sid
							chip.OnClick(func() {
								u.Dialogs.PriceDialogTargets[sidCopy] = !u.Dialogs.PriceDialogTargets[sidCopy]
								u.rebuildPriceOverrideDraftRows()
							})
						}
					})
				}

				if u.Dialogs.PriceDialogErr != "" {
					ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Shrink(0).
						Background(p.DangerContainer).Border(1, p.Danger.Alpha(0.35)).Children(func() {
						ui.Text(c, u.Dialogs.PriceDialogErr).FontSize(kit.FontLabel).TextColor(p.DangerOnContainer).Selectable()
					})
				}

				// Column headers (desktop)
				if !compact {
					ui.Row(c).FillWidth().Padding(0, 4).Gap(6).Shrink(0).Children(func() {
						ui.Text(c, tx.UsagePriceColModel()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).Grow(2).MinWidth(0)
						ui.Text(c, tx.UsagePriceColAlias()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).Grow(2).MinWidth(0)
						ui.Text(c, tx.UsagePriceColInput()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).Width(74)
						ui.Text(c, tx.UsagePriceColOutput()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).Width(74)
						ui.Text(c, tx.UsagePriceColCacheRead()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).Width(74)
						ui.Text(c, tx.UsagePriceColCacheWrite()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).Width(74)
						ui.Box(c).Width(28)
					})
				}

				// Editable rows
				ui.Scroll(c.Key("usage-price-rows-scroll")).FillWidth().MaxHeight(rowsMaxH).Shrink(1).Children(func() {
					ui.Column(c).FillWidth().Gap(8).Children(func() {
						for i := range u.Dialogs.PriceDialogRows {
							row := &u.Dialogs.PriceDialogRows[i]
							u.renderPriceOverrideRow(c, p, tx, i, row, compact)
						}
					})
				})

				// Footer buttons
				ui.Row(c).FillWidth().Padding(8, 0, 0, 0).BorderWidth(0.5, 0, 0, 0).BorderColor(p.Border).
					AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Wrap().Shrink(0).Children(func() {
					kit.SettingsButton(c, "usage-price-add", p, "+ "+tx.UsagePriceAddRow()).MinHeight(btnH).
						Disabled(u.Dialogs.PriceDialogSaving).OnClick(func() {
						u.Dialogs.PriceDialogRowSeq++
						u.Dialogs.PriceDialogRows = append(u.Dialogs.PriceDialogRows, PriceDraftRow{
							Key:   fmt.Sprintf("pr-%d", u.Dialogs.PriceDialogRowSeq),
							Mixed: make(map[string]bool),
						})
					})
					ui.Row(c).Gap(8).Children(func() {
						kit.SettingsButton(c, "usage-price-cancel", p, tx.UsagePriceCancel()).MinHeight(btnH).
							Disabled(u.Dialogs.PriceDialogSaving).OnClick(func() {
							u.Dialogs.PriceDialogOpen = false
						})
						kit.SettingsPrimaryButton(c, "usage-price-save", p, tx.UsagePriceSave()).MinHeight(btnH).
							Disabled(u.Dialogs.PriceDialogSaving).OnClick(func() {
							u.savePriceOverrideDialog(tx)
						})
					})
				})
			})
		})
	})
}

func (u *Controller) renderPriceOverrideRow(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	idx int,
	row *PriceDraftRow,
	compact bool,
) {
	hasAlias := strings.TrimSpace(row.Alias) != ""
	aliasPlaceholder := "gpt-5.4"
	if row.Mixed["alias"] {
		aliasPlaceholder = tx.UsagePriceMixedHint()
	}
	ratePlaceholder := func(field, base string) string {
		if row.Mixed[field] {
			return tx.UsagePriceMixedHint()
		}
		return base
	}

	renderDelBtn := func() {
		delBtn := ui.ButtonBase(c.Key("price-del-"+row.Key)).Size(28, 28).Radius(7).Center().
			Label(tx.UsagePriceReset()).Tooltip(tx.UsagePriceReset()).Disabled(u.Dialogs.PriceDialogSaving)
		if kit.TouchHover(c, delBtn) {
			delBtn.Background(p.Hover)
		}
		delBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
		delBtn.OnClick(func() {
			u.Dialogs.PriceDialogRows = append(u.Dialogs.PriceDialogRows[:idx], u.Dialogs.PriceDialogRows[idx+1:]...)
		})
	}

	if compact {
		ui.Column(c.Key("row-" + row.Key)).FillWidth().Padding(8).Radius(8).Background(p.SurfaceSubtle).Gap(6).Children(func() {
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				kit.SettingsTextField(c, "pm-model-"+row.Key, &row.Model, tx.UsagePriceColModel(), "model-id", 0).Grow(1).MinWidth(0)
				kit.SettingsTextField(c, "pm-alias-"+row.Key, &row.Alias, tx.UsagePriceColAlias(), aliasPlaceholder, 0).Grow(1).MinWidth(0).OnChange(func() {
					delete(row.Mixed, "alias")
				})
				renderDelBtn()
			})
			if hasAlias {
				ui.Text(c, tx.UsagePriceCountedAs(strings.TrimSpace(row.Alias))).FontSize(kit.FontLabel).TextColor(p.Muted)
			} else {
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					kit.SettingsTextField(c, "pm-in-"+row.Key, &row.Input, tx.UsagePriceColInput(), ratePlaceholder("input", "0"), 0).Grow(1).MinWidth(0).OnChange(func() { delete(row.Mixed, "input") })
					kit.SettingsTextField(c, "pm-out-"+row.Key, &row.Output, tx.UsagePriceColOutput(), ratePlaceholder("output", "0"), 0).Grow(1).MinWidth(0).OnChange(func() { delete(row.Mixed, "output") })
				})
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					kit.SettingsTextField(c, "pm-cr-"+row.Key, &row.CacheRead, tx.UsagePriceColCacheRead(), ratePlaceholder("cacheRead", tx.UsagePriceInputRateHint()), 0).Grow(1).MinWidth(0).OnChange(func() { delete(row.Mixed, "cacheRead") })
					kit.SettingsTextField(c, "pm-cw-"+row.Key, &row.CacheWrite, tx.UsagePriceColCacheWrite(), ratePlaceholder("cacheWrite", tx.UsagePriceInputRateHint()), 0).Grow(1).MinWidth(0).OnChange(func() { delete(row.Mixed, "cacheWrite") })
				})
			}
		})
		return
	}

	ui.Row(c.Key("row-" + row.Key)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		kit.SettingsTextField(c, "pm-model-"+row.Key, &row.Model, tx.UsagePriceColModel(), "model-id", 0).Grow(2).MinWidth(0)
		kit.SettingsTextField(c, "pm-alias-"+row.Key, &row.Alias, tx.UsagePriceColAlias(), aliasPlaceholder, 0).Grow(2).MinWidth(0).OnChange(func() {
			delete(row.Mixed, "alias")
		})
		if hasAlias {
			ui.Box(c).Width(74*4+18).Height(28).Padding(0, 10).Radius(7).
				Background(p.SurfaceSubtle).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.UsagePriceCountedAs(strings.TrimSpace(row.Alias))).
					FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
			})
		} else {
			kit.SettingsTextField(c, "pm-in-"+row.Key, &row.Input, tx.UsagePriceColInput(), ratePlaceholder("input", "0"), 74).
				OnChange(func() { delete(row.Mixed, "input") })
			kit.SettingsTextField(c, "pm-out-"+row.Key, &row.Output, tx.UsagePriceColOutput(), ratePlaceholder("output", "0"), 74).
				OnChange(func() { delete(row.Mixed, "output") })
			kit.SettingsTextField(c, "pm-cr-"+row.Key, &row.CacheRead, tx.UsagePriceColCacheRead(), ratePlaceholder("cacheRead", tx.UsagePriceInputRateHint()), 74).
				OnChange(func() { delete(row.Mixed, "cacheRead") })
			kit.SettingsTextField(c, "pm-cw-"+row.Key, &row.CacheWrite, tx.UsagePriceColCacheWrite(), ratePlaceholder("cacheWrite", tx.UsagePriceInputRateHint()), 74).
				OnChange(func() { delete(row.Mixed, "cacheWrite") })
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

func (u *Controller) savePriceOverrideDialog(tx locales.Messages) {
	u.Dialogs.PriceDialogErr = ""

	var targetIDs []string
	for sid, on := range u.Dialogs.PriceDialogTargets {
		if on {
			targetIDs = append(targetIDs, sid)
		}
	}
	if len(targetIDs) == 0 {
		u.Dialogs.PriceDialogErr = tx.UsageEmptyHosts()
		return
	}

	aliasesOut := make(map[string]string)
	overridesOut := make(map[string]kongproto.ModelPriceOverride)
	mixedKept := make(map[string]bool)

	for _, row := range u.Dialogs.PriceDialogRows {
		m := strings.TrimSpace(row.Model)
		al := strings.TrimSpace(row.Alias)
		inStr := strings.TrimSpace(row.Input)
		outStr := strings.TrimSpace(row.Output)
		crStr := strings.TrimSpace(row.CacheRead)
		cwStr := strings.TrimSpace(row.CacheWrite)

		if m == "" && al == "" && inStr == "" && outStr == "" && crStr == "" && cwStr == "" {
			continue
		}
		if m == "" {
			u.Dialogs.PriceDialogErr = tx.UsagePriceErrModelMissing()
			return
		}
		if row.Mixed["alias"] && al == "" {
			mixedKept[m] = true
			continue
		}
		if al != "" {
			if al == m {
				u.Dialogs.PriceDialogErr = tx.UsagePriceErrSelfAlias()
				return
			}
			aliasesOut[m] = al
			continue
		}
		if row.Mixed["input"] && inStr == "" && outStr == "" && crStr == "" && cwStr == "" {
			mixedKept[m] = true
			continue
		}
		inVal, okIn := parseNonNegRate(inStr)
		outVal, okOut := parseNonNegRate(outStr)
		if !okIn || !okOut {
			u.Dialogs.PriceDialogErr = tx.UsagePriceErrNumber()
			return
		}
		ov := kongproto.ModelPriceOverride{
			InputCostPerMillionTokens:  inVal,
			OutputCostPerMillionTokens: outVal,
		}
		if crStr != "" {
			crVal, okCR := parseNonNegRate(crStr)
			if !okCR {
				u.Dialogs.PriceDialogErr = tx.UsagePriceErrNumber()
				return
			}
			ov.CacheReadCostPerMillionTokens = &crVal
		}
		if cwStr != "" {
			cwVal, okCW := parseNonNegRate(cwStr)
			if !okCW {
				u.Dialogs.PriceDialogErr = tx.UsagePriceErrNumber()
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
				u.Dialogs.PriceDialogErr = tx.UsagePriceErrAliasCycle()
				return
			}
			seen[cur] = true
			cur = aliasesOut[cur]
		}
	}

	u.Dialogs.PriceDialogSaving = true
	u.host.InvalidateAllWindows()

	remaining := len(targetIDs)
	var firstErr string
	for _, sid := range targetIDs {
		hostID := sid
		prev := u.HostData.SettingsByHost[hostID]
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
			ctx := context.Background()
			err := u.host.CallUsageRPC(ctx, hostID, "usage.settings.update", patch, &updated)
			u.host.PublishUI(func() {
				if err != nil {
					if kongproto.IsUnsupportedByPeer(err) {
						u.HostData.HostIncompatible[hostID] = true
						if firstErr == "" {
							firstErr = u.host.ServerLabel(hostID) + ": " + tx.UsageHostNeedsUpdate()
						}
					} else if firstErr == "" {
						firstErr = u.host.FormatAppError(tx, err)
					}
				} else {
					delete(u.HostData.HostIncompatible, hostID)
					u.HostData.SettingsByHost[hostID] = updated.Clone()
				}
				remaining--
				if remaining <= 0 {
					u.Dialogs.PriceDialogSaving = false
					if firstErr != "" {
						u.Dialogs.PriceDialogErr = firstErr
					} else {
						u.Dialogs.PriceDialogOpen = false
						u.HostData.LoadedWinID = ""
						u.fetchUsageSummaries(false)
					}
					u.host.InvalidateAllWindows()
				}
			})
		}
		u.host.RunRPC(run)
	}
}
