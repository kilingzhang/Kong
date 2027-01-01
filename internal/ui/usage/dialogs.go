package usage

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// dialog is one of those over the page.
type dialog struct {
	key, title string
	width      float32
	open       *bool
	busy       func() bool // keeps it open
	look       s.Attr      // of its content, over what all have
	kit.DialogRoom
}

func (dl dialog) shut() {
	if !dl.busy() {
		*dl.open = false
	}
}

// dialog shows one of the dialogs, with fill's parts below each other.
func (pg page) dialog(dl dialog, fill func(dialog)) {
	ground, edge := pg.host.PopoverSurface(pg.t, pg.p)
	live.Else(&dl.busy, false)
	kit.Dialog(live.Field(func() *bool { return dl.open }), kit.DialogOpts{
		Key: dl.key + "-dialog", Title: dl.title, Width: dl.width, Radius: 13, Ground: ground, Edge: edge, Shade: 0.45,
		Shadow: s.BoxShadow{Y: 20, Blur: 56, Color: s.RGBA(0, 0, 0, 0.35)}, Shut: dl.shut,
	}, func(_ ui.Element, room kit.DialogRoom) {
		dl.DialogRoom = room
		ui.Column().Style(s.Width(s.Fill), s.MinHeight(0), s.Shrink(1), s.Padding(18, 20), s.Gap(14), dl.look).Children(func() { fill(dl) })
	})
}

// head is the first line of a dialog: what it is about, and the button that
// closes it.
func (dl dialog) head(pg page, about func(page)) {
	size := kit.WorkspaceControlSize(28)
	ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		about(pg)
		ui.ButtonBase().Key(dl.key+"-close").Style(s.Width(size), s.Height(size), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), kit.Hovered(s.Background(pg.p.Hover))).
			Label(pg.tx.UsageClose()).Tooltip(pg.tx.UsageClose()).Disabled(dl.busy).OnClick(dl.shut).
			Children(func() { kit.CloseIcon.StandardView(pg.p.Muted) })
	})
}

func (dl dialog) heading(pg page) {
	ui.Text(dl.title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(pg.p.Text), s.Grow(1), s.MinWidth(0))
}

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

// modelDialog tells about one model alone.
func (pg page) modelDialog() {
	u := pg.Controller
	type answers struct {
		window   kongproto.Window
		parts    []kongproto.EnvSummaryInput
		hidden   []string
		provider kongproto.ProviderKind
		model    string
		cost     bool
	}
	now := func() answers {
		return answers{
			window: u.shownWindow(), parts: u.shownSummaries(), hidden: u.host.UsagePrefs().HiddenProviders,
			provider: u.Dialogs.ActiveModelProvider, model: u.Dialogs.ActiveModelID, cost: u.host.UsagePrefs().Metric != "tokens",
		}
	}
	live.Sync(func() {
		if u.Dialogs.ModelDialogOpen && len(kongproto.MergeModelSummary(u.shownSummaries(), u.Dialogs.ActiveModelProvider, u.Dialogs.ActiveModelID).Models) == 0 {
			u.Dialogs.ModelDialogOpen = false
		}
	})
	live.From(func() string { return u.Dialogs.ActiveModelID }, func(name string) {
		pg.dialog(dialog{key: "usage-model", title: name, width: 720, open: &u.Dialogs.ModelDialogOpen}, func(dl dialog) {
			pg := pg
			pg.compact = dl.Sheet
			live.From(now, func(now answers) {
				sum := kongproto.MergeModelSummary(now.parts, now.provider, now.model)
				if len(sum.Models) > 0 {
					all := kongproto.MergeSummaries(now.parts, u.usageHiddenProvidersSet())
					pg.modelDialogBody(dl, now.window, sum, all, now.cost)
				}
			})
		})
	})
}

func (pg page) modelDialogBody(dl dialog, window kongproto.Window, sum, all kongproto.MergedUsage, cost bool) {
	u, p, tx, model := pg.Controller, pg.p, pg.tx, sum.Models[0]
	metric := "cost"
	if !cost || model.IsCostUnknown() {
		metric = "tokens"
	}
	about := kit.ProviderDisplayName(model.Provider)
	if total := all.Totals.Total(); cost && !model.IsCostUnknown() && all.CostUSD > 0 {
		about += " · " + tx.UsageShareOfCost(kongproto.FormatPercent(model.CostUSD/all.CostUSD))
	} else if total > 0 {
		about += " · " + tx.UsageShareOfTokens(kongproto.FormatPercent(float64(model.Totals.Total())/float64(total)))
	}
	dl.head(pg, func(page) {
		usageProviderIcon(model.Provider).StandardView(usageProviderSeriesColor(pg.t, p, model.Provider))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(model.Model).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
			ui.Text(about).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true))
		})
	})
	ui.ScrollView().Key("usage-model-body-scroll").Style(s.Width(s.Fill), s.MaxHeight(dl.Height), s.Shrink(1)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(10)).Children(func() {
				price := tx.UsageUnpriced()
				if !model.IsCostUnknown() {
					price = kongproto.FormatUSD(model.CostUSD)
				}
				pg.stat(tx.UsageColCost(), price)
				pg.stat(tx.UsageColTokens(), kongproto.FormatTokens(model.Totals.Total()))
				if rate, ok := model.Per1MTokensUSD(); ok {
					pg.stat(tx.UsageModelPer1M(), kongproto.FormatUSD(rate))
				}
				if hit, ok := model.CacheHitShare(); ok {
					pg.stat(tx.UsageModelCacheHit(), kongproto.FormatPercent(hit))
				}
			})
			pg.chart("usage-model-chart", window, sum, metric, true)
			if !model.IsCostUnknown() && model.CostUSD > 0 {
				pg.costTypes("model-cost-cat", model.CategoryCost)
			}
			if model.Totals.Total() > 0 {
				pg.tokenTypes("model-tok-cat", model.Totals)
			}
			if model.SpeedCost.Fast+model.SpeedCost.Ultrafast > 0 {
				pg.costSpeeds("model-speed-cat", model.SpeedCost)
			}
		})
	})
	if model.UnpricedTokens == 0 {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(10, 0, 0, 0), s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(p.Border), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12), s.NoShrink(true)).Children(func() {
		ui.Text(tx.UsageModelUnpricedNote(kongproto.FormatTokens(model.UnpricedTokens))).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0))
		kit.SettingsPrimaryButton("usage-model-set-price", p, tx.UsageSetPrice()).Style(s.MinHeight(kit.WorkspaceControlSize(30))).OnClick(func() {
			u.Dialogs.ModelDialogOpen = false
			u.openUsagePriceOverridesDialog(model.Model)
		})
	})
}

// priceDialog has the user say what models cost, or that they are the same as
// others.
func (pg page) priceDialog() {
	u, p, tx := pg.Controller, pg.p, pg.tx
	data := &u.Dialogs
	saving := live.Of(func() bool { return data.PriceDialogSaving })
	pg.dialog(dialog{key: "usage-price", title: tx.UsagePriceTitle(), width: 860, open: &data.PriceDialogOpen, busy: saving}, func(dl dialog) {
		narrow := func() bool { return u.host.Viewport().UsableW < 640 }
		dl.head(pg, func(page) {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(dl.title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
				ui.Text(tx.UsagePriceSubtitle()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
			})
		})
		live.From(u.host.AllHostIDs, func(ids []string) {
			if len(ids) > 1 {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Text(tx.UsagePriceApplyTo()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Muted))
					for _, sid := range ids {
						pg.priceTarget(sid)
					}
				})
			}
		})
		live.From(func() string { return data.PriceDialogErr }, func(wrong string) {
			if wrong != "" {
				ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.NoShrink(true), s.Background(p.DangerContainer), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.35))).Children(func() {
					ui.Text(wrong).Style(s.FontSize(kit.FontLabel), s.TextColor(p.DangerOnContainer)).Selectable()
				})
			}
		})
		live.From(narrow, func(narrow bool) {
			if !narrow {
				ui.Row().Style(s.Width(s.Fill), s.Padding(0, 4), s.Gap(6), s.NoShrink(true), s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Muted)).Children(func() {
					for _, name := range []string{tx.UsagePriceColModel(), tx.UsagePriceColAlias()} {
						ui.Text(name).Style(s.Grow(2), s.MinWidth(0))
					}
					for _, name := range []string{tx.UsagePriceColInput(), tx.UsagePriceColOutput(), tx.UsagePriceColCacheRead(), tx.UsagePriceColCacheWrite()} {
						ui.Text(name).Style(s.Width(priceFieldW))
					}
					ui.Box().Style(s.Width(28))
				})
			}
			ui.ScrollView().Key("usage-price-rows-scroll").Style(s.Width(s.Fill), s.MaxHeight(func() float32 { return min(260, max(120, dl.Height()-84)) }), s.Shrink(1)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					live.Each(func() []PriceDraftRow { return data.PriceDialogRows }, func(r PriceDraftRow) string { return r.Key }, func(key string, _ func() PriceDraftRow) {
						pg.priceRow(key, narrow)
					})
				})
			})
		})
		high := s.MinHeight(kit.WorkspaceControlSize(30))
		ui.Row().Style(s.Width(s.Fill), s.Padding(8, 0, 0, 0), s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(p.Border), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true), s.NoShrink(true)).Children(func() {
			kit.SettingsButton("usage-price-add", p, "+ "+tx.UsagePriceAddRow()).Style(high).Disabled(saving).OnClick(func() {
				data.PriceDialogRowSeq++
				data.PriceDialogRows = append(data.PriceDialogRows, PriceDraftRow{Key: fmt.Sprintf("pr-%d", data.PriceDialogRowSeq), Mixed: make(map[string]bool)})
			})
			ui.Row().Style(s.Gap(8)).Children(func() {
				kit.SettingsButton("usage-price-cancel", p, tx.UsagePriceCancel()).Style(high).Disabled(saving).OnClick(dl.shut)
				kit.SettingsPrimaryButton("usage-price-save", p, tx.UsagePriceSave()).Style(high).Disabled(saving).OnClick(func() { u.savePriceOverrideDialog(tx) })
			})
		})
	})
}

// priceTarget is a device the prices may go to.
func (pg page) priceTarget(sid string) {
	u, p, data := pg.Controller, pg.p, &pg.Dialogs
	type look struct{ on, there bool }
	live.From(func() look {
		conn, _, _ := u.host.HostReady(sid)
		return look{data.PriceDialogTargets[sid], conn}
	}, func(now look) {
		ground, border, ink := p.SurfaceSubtle, p.Border, p.Text
		if now.on {
			ground, border, ink = p.AccentContainer, p.Accent.Alpha(0.45), p.AccentOnContainer
		} else if !now.there {
			ink = p.Muted
		}
		name := u.host.ServerLabel(sid)
		ui.ButtonBase().Key("price-target-"+sid).Style(s.MinHeight(kit.WorkspaceControlSize(24)), s.Padding(0, 10), s.Radius(6), s.Direction(s.Horizontal), s.Align(s.Center), s.Background(ground), s.BorderWidth(1), s.BorderColor(border)).
			Label(name).Disabled(live.Of(func() bool { return data.PriceDialogSaving || !now.there })).OnClick(func() {
			data.PriceDialogTargets[sid] = !data.PriceDialogTargets[sid]
			u.rebuildPriceOverrideDraftRows()
		}).Children(func() { ui.Text(name).Style(s.FontSize(kit.FontLabel), s.TextColor(ink), s.SingleLine(true)) })
	})
}

// priceFieldW is how wide the field of a price is where all are in one line.
const priceFieldW = float32(74)

func (pg page) priceRow(key string, narrow bool) {
	p, tx, data := pg.p, pg.tx, &pg.Dialogs
	place := func() int {
		return slices.IndexFunc(data.PriceDialogRows, func(r PriceDraftRow) bool { return r.Key == key })
	}
	gone := &PriceDraftRow{} // for the fields while the row goes
	row := func() *PriceDraftRow {
		if i := place(); i >= 0 {
			return &data.PriceDialogRows[i]
		}
		return gone
	}
	// name is what row.Mixed calls the field.
	field := func(id, name string, value func(*PriceDraftRow) *string, label, hint string, width float32, look s.Attr) {
		kit.SettingsTextField("pm-"+id+"-"+key, live.Field(func() *string { return value(row()) }), label, "", width).
			Placeholder(live.Of(func() string {
				if row().Mixed[name] {
					return tx.UsagePriceMixedHint()
				}
				return hint
			})).
			OnChange(func() { delete(row().Mixed, name) }).Style(look)
	}
	wide := s.Of(s.Grow(1), s.MinWidth(0))
	if !narrow {
		wide = s.Of(s.Grow(2), s.MinWidth(0))
	}
	names := func() {
		field("model", "model", func(r *PriceDraftRow) *string { return &r.Model }, tx.UsagePriceColModel(), "model-id", 0, wide)
		field("alias", "alias", func(r *PriceDraftRow) *string { return &r.Alias }, tx.UsagePriceColAlias(), "gpt-5.4", 0, wide)
	}
	reset := func() {
		ui.ButtonBase().Key("price-del-"+key).Style(s.Width(28), s.Height(28), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), kit.Hovered(s.Background(p.Hover))).
			Label(tx.UsagePriceReset()).Tooltip(tx.UsagePriceReset()).Disabled(live.Of(func() bool { return data.PriceDialogSaving })).OnClick(func() {
			if i := place(); i >= 0 {
				data.PriceDialogRows = slices.Delete(data.PriceDialogRows, i, i+1)
			}
		}).Children(func() { kit.CloseIcon.StandardView(p.Muted) })
	}
	same := func() bool { return strings.TrimSpace(row().Alias) != "" }
	counted := live.Of(func() string { return tx.UsagePriceCountedAs(strings.TrimSpace(row().Alias)) })
	width, price := priceFieldW, s.Of()
	if narrow {
		width, price = 0, wide
	}
	perToken := func() {
		field("in", "input", func(r *PriceDraftRow) *string { return &r.Input }, tx.UsagePriceColInput(), "0", width, price)
		field("out", "output", func(r *PriceDraftRow) *string { return &r.Output }, tx.UsagePriceColOutput(), "0", width, price)
	}
	cached := func() {
		field("cr", "cacheRead", func(r *PriceDraftRow) *string { return &r.CacheRead }, tx.UsagePriceColCacheRead(), tx.UsagePriceInputRateHint(), width, price)
		field("cw", "cacheWrite", func(r *PriceDraftRow) *string { return &r.CacheWrite }, tx.UsagePriceColCacheWrite(), tx.UsagePriceInputRateHint(), width, price)
	}
	if !narrow {
		ui.Row().Key("row-"+key).Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			names()
			live.Show(same, func() {
				ui.Row().Style(s.Width(4*priceFieldW+3*6), s.Height(28), s.Padding(0, 10), s.Radius(7), s.Background(p.SurfaceSubtle), s.Align(s.Center)).Children(func() {
					ui.Text(counted).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true))
				})
			}, func() {
				perToken()
				cached()
			})
			reset()
		})
		return
	}
	line := s.Of(s.Width(s.Fill), s.Gap(6))
	ui.Column().Key("row-"+key).Style(line, s.Padding(8), s.Radius(8), s.Background(p.SurfaceSubtle)).Children(func() {
		ui.Row().Style(line).Children(func() {
			names()
			reset()
		})
		live.Show(same, func() {
			ui.Text(counted).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
		}, func() {
			ui.Row().Style(line).Children(perToken)
			ui.Row().Style(line).Children(cached)
		})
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
