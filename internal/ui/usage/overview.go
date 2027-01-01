package usage

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// overview shows what was spent, or how many tokens, added up over the devices.
// With other numbers the whole of it is made anew.
func (pg page) overview(metric string) {
	u, p, tx := pg.Controller, pg.p, pg.tx
	type answers struct {
		window  kongproto.Window
		parts   []kongproto.EnvSummaryInput
		hidden  []string
		errors  []string
		none    bool
		loading bool
	}
	live.From(func() answers {
		now := answers{window: u.shownWindow(), parts: u.shownSummaries(), hidden: u.host.UsagePrefs().HiddenProviders}
		ids := u.usageSelectedHostIDs()
		now.none = len(ids) == 0
		for _, sid := range ids {
			now.loading = now.loading || u.HostData.SummaryLoading[sid]
			if e := u.HostData.SummaryErr[sid]; e != "" {
				now.errors = append(now.errors, u.host.ServerLabel(sid)+": "+e)
			}
		}
		return now
	}, func(now answers) {
		if now.none {
			pg.noDevices()
			return
		}
		sum := kongproto.MergeSummaries(now.parts, u.usageHiddenProvidersSet())
		if now.loading && len(sum.Buckets) == 0 && len(now.errors) == 0 {
			ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
				ui.Box().Style(pg.card(kit.PhoneCardRadius), s.Width(s.Fill), s.Height(220), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					kit.RenderPixelOrbitSpinner(18, pg.t.Dark, p, kit.MotionContextDisabled())
				})
				ui.Box().Style(pg.card(kit.PhoneCardRadius), s.Width(s.Fill), s.Height(76))
			})
			return
		}
		nb := numbers{page: pg, window: now.window, sum: sum, cost: metric != "tokens", metric: metric}
		nb.notices(now.errors)
		nb.hero()
		totals := sum.Totals
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(10)).Children(func() {
			pg.stat(tx.UsageStatProcessed(), kongproto.FormatTokens(totals.Total()))
			pg.stat(tx.UsageStatCachedInput(), kongproto.FormatTokens(totals.CachedInputTokens))
			pg.stat(tx.UsageStatUncachedInput(), kongproto.FormatTokens(totals.UncachedInputTokens))
			pg.stat(tx.UsageStatOutput(), kongproto.FormatTokens(totals.OutputTokens))
			pg.stat(tx.UsageStatCacheSavings(), kongproto.FormatUSD(sum.CacheSavingsUSD))
		})
		if totals.Total() > 0 {
			ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
				if !nb.cost {
					pg.tokenTypes("overview-tok-cat", totals)
					return
				}
				pg.costTypes("overview-cost-cat", sum.CategoryCost)
				if sum.SpeedCost.Fast+sum.SpeedCost.Ultrafast > 0 {
					pg.costSpeeds("overview-speed-cat", sum.SpeedCost)
				}
			})
		}
		nb.breakdown()
	})
}

// noDevices stands where the numbers go while no device is chosen.
func (pg page) noDevices() {
	ui.Column().Style(s.Width(s.Fill), s.Padding(48, 24), s.Align(s.Center), s.Justify(s.Center), s.Gap(12)).Children(func() {
		kit.RenderEmptyMark(pg.p)
		ui.Text(pg.tx.UsageEmptyHosts()).Style(s.FontSize(kit.FontBody), s.TextColor(pg.p.Muted))
	})
}

// numbers are what the overview is made of.
type numbers struct {
	page
	window kongproto.Window
	sum    kongproto.MergedUsage
	metric string
	cost   bool // counts money, not tokens
}

func (nb numbers) notices(errors []string) {
	p, tx, sum := nb.p, nb.tx, nb.sum
	if len(errors) == 0 && len(sum.Warnings) == 0 && len(sum.DuplicateSources) == 0 && len(sum.ContractMismatches) == 0 {
		return
	}
	ui.Column().Key("usage-notices").Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(10), s.Background(p.SurfaceSubtle), s.BorderWidth(1), s.BorderColor(p.Border), s.Gap(4), s.FontSize(kit.FontLabel), s.TextColor(p.Muted)).Selectable().Children(func() {
		for _, e := range errors {
			ui.Text(e).Style(s.TextColor(p.Warning))
		}
		if len(sum.DuplicateSources) > 0 {
			ui.Text(tx.UsageDuplicateNotice(strings.Join(sum.DuplicateSources, ", ")))
		}
		if len(sum.ContractMismatches) > 0 {
			var names []string
			for _, mm := range sum.ContractMismatches {
				names = append(names, mm.ServerLabel)
			}
			ui.Text(tx.UsageMismatchNotice(strings.Join(names, ", "))).Style(s.TextColor(p.Warning))
		}
		for _, w := range sum.Warnings {
			ui.Text(w)
		}
	})
}

// hero is the sum with the providers it is made of, and how it went over time.
func (nb numbers) hero() {
	stand, first := s.Of(s.Direction(s.Horizontal), s.Gap(18), s.Align(s.Start)), s.Of(s.Width(312), s.NoShrink(true))
	if nb.compact {
		stand, first = s.Of(s.Gap(14)), s.Width(s.Fill)
	}
	ui.Box().Style(s.Width(s.Fill), stand).Children(func() {
		ui.Column().Style(s.Gap(12), first).Children(func() {
			nb.headline()
			nb.providers()
		})
		title := nb.tx.UsageDailyCostTitle()
		switch hourly := nb.window.Resolution == kongproto.ResolutionHour; {
		case hourly && nb.cost:
			title = nb.tx.UsageHourlyCostTitle()
		case hourly:
			title = nb.tx.UsageHourlyTokensTitle()
		case !nb.cost:
			title = nb.tx.UsageDailyTokensTitle()
		}
		ui.Column().Style(nb.card(kit.PhoneCardRadius), s.Grow(1), s.MinWidth(0), s.Padding(14, 16), s.Gap(10)).Children(func() {
			ui.Text(title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(nb.p.Text))
			nb.chart("usage-main-chart", nb.window, nb.sum, nb.metric, false)
		})
	})
}

func (nb numbers) headline() {
	u, p, tx, sum := nb.Controller, nb.p, nb.tx, nb.sum
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		headline := kongproto.FormatTokens(sum.Totals.Total())
		if nb.cost {
			headline = kongproto.FormatUSD(sum.CostUSD)
		}
		kit.ApplyNumericRollTransition(ui.Text(headline).Key("usage-headline").Style(s.FontSize(kit.FontFigure), s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.TextColor(p.Text), s.SingleLine(true)))
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(tx.UsageSessionsEstimate(sum.Sessions)).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true))
			if !nb.cost || sum.UnpricedShare <= 0 {
				return
			}
			about := tx.UsageUnpricedInfo(kongproto.FormatPercent(sum.UnpricedShare))
			btn := ui.ButtonBase().Key("usage-unpriced-info").Style(s.Width(18), s.Height(18), s.Radius(9), s.Align(s.Center), s.Justify(s.Center), kit.Hovered(s.Background(p.Hover))).
				Label(tx.UsageUnpriced()).Tooltip(about).Children(func() { kit.InfoIcon.StandardView(p.Muted) })
			btn.OnClick(func() { u.HostData.UnpricedInfoOpen = !u.HostData.UnpricedInfoOpen })
			bg, border := u.host.PopoverSurface(nb.t, p)
			kit.PhonePopoverOrSheet(btn, kit.PhonePopoverSheetOpts{
				Key: "usage-unpriced-info-sheet", Open: live.Field(func() *bool { return &u.HostData.UnpricedInfoOpen }), Title: tx.UsageUnpriced(), SheetBg: bg, BorderCol: border,
			}, func(panel ui.Element, sheet bool) {
				if !sheet {
					panel.Style(s.Width(240), s.Padding(10, 12), s.Radius(8), s.Background(bg), s.BorderWidth(1), s.BorderColor(border), s.Shadow(s.BoxShadow{Y: 8, Blur: 22, Color: s.RGBA(0, 0, 0, 0.22)}))
					ui.Text(about).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Text))
					return
				}
				ui.Column().Style(s.Width(s.Fill), s.Padding(4, 4, 10, 4), s.Gap(6)).Children(func() {
					ui.Text(tx.UsageUnpriced()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
					ui.Text(about).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted), s.LineHeight(1.45))
				})
			})
		})
	})
}

// providers are what each of them has in the sum, the most first.
func (nb numbers) providers() {
	p, tx, sum := nb.p, nb.tx, nb.sum
	ranked := kongproto.RankProvidersByMetric(sum, nb.metric)
	if len(ranked) == 0 {
		return
	}
	share := func(part, whole float64) string {
		if whole <= 0 {
			return kongproto.FormatPercent(0)
		}
		return kongproto.FormatPercent(part / whole)
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		for _, pt := range ranked {
			col, tokens := usageProviderSeriesColor(nb.t, p, pt.Provider), pt.Totals.Total()
			value := kongproto.FormatTokens(tokens)
			note := tx.UsageProviderSecondaryTokens(share(float64(tokens), float64(sum.Totals.Total())), kongproto.FormatUSD(pt.CostUSD))
			if nb.cost {
				value, note = kongproto.FormatUSD(pt.CostUSD), tx.UsageProviderSecondaryCost(share(pt.CostUSD, sum.CostUSD), value)
			}
			line := s.Of(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Justify(s.SpaceBetween))
			ui.Row().Key("prov-rank-"+string(pt.Provider)).Style(nb.card(kit.PhoneCardRadius), s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Width(7), s.Height(7), s.Radius(2), s.NoShrink(true), s.Background(col))
				usageProviderIcon(pt.Provider).StandardView(col)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Row().Style(line, s.FontSize(kit.FontBody), s.TextColor(p.Text)).Children(func() {
						ui.Text(kit.ProviderDisplayName(pt.Provider)).Style(s.FontWeight(kit.WeightMedium), s.SingleLine(true))
						ui.Text(value).Style(s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.SingleLine(true))
					})
					ui.Row().Style(line, s.FontSize(kit.FontCaption)).Children(func() {
						ui.Text(note).Style(s.TextColor(p.Muted), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
						ui.Text(tx.UsageSessionsCount(pt.Sessions)).Style(s.TextColor(p.Tertiary), s.SingleLine(true), s.NoShrink(true))
					})
				})
			})
		}
	})
}

// stat is a card with one number.
func (pg page) stat(label, value string) {
	ui.Column().Key("stat-"+label).Style(pg.card(11), s.Grow(1), s.MinWidth(130), s.Padding(10, 12), s.Gap(3)).Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontCaption), s.TextColor(pg.p.Muted), s.SingleLine(true))
		kit.ApplyNumericRollTransition(ui.Text(value).Key("value").Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.TextColor(pg.p.Text), s.SingleLine(true)))
	})
}

type usageShareSegment struct {
	key, label string
	value      float64
	text       string
	color      s.Color
}

func (pg page) tokenTypes(key string, tot kongproto.TokenTotals) {
	seg := func(key, label string, n int64, faint float32) usageShareSegment {
		return usageShareSegment{key, label, float64(n), kongproto.FormatTokens(n), pg.p.Text.Mix(pg.p.Canvas, faint)}
	}
	pg.shares(key, pg.tx.UsageTokensByType(), "", []usageShareSegment{
		seg("in", pg.tx.UsageSegInput(), tot.UncachedInputTokens, 0.40),
		seg("cr", pg.tx.UsageSegCacheRead(), tot.CachedInputTokens, 0.70),
		seg("cw", pg.tx.UsageSegCacheWrite(), tot.CacheCreationTokens, 0.28),
		seg("out", pg.tx.UsageSegOutput(), tot.OutputTokens, 0),
	})
}

func (pg page) costPart(key, label string, usd float64, faint float32) usageShareSegment {
	return usageShareSegment{key, label, usd, kongproto.FormatUSD(usd), pg.p.Text.Mix(pg.p.Canvas, faint)}
}

func (pg page) costTypes(key string, cat kongproto.MergedCategoryCost) {
	parts := []usageShareSegment{
		pg.costPart("in", pg.tx.UsageSegInput(), cat.Input, 0.40),
		pg.costPart("cr", pg.tx.UsageSegCacheRead(), cat.CacheRead, 0.70),
		pg.costPart("cw", pg.tx.UsageSegCacheWrite(), cat.CacheWrite, 0.28),
		pg.costPart("out", pg.tx.UsageSegOutput(), cat.Output, 0),
	}
	if cat.Unsplit >= 0.005 {
		parts = append(parts, pg.costPart("other", pg.tx.UsageSegOther(), cat.Unsplit, 0.56))
	}
	pg.shares(key, pg.tx.UsageCostByType(), "", parts)
}

func (pg page) costSpeeds(key string, sp kongproto.MergedSpeedCost) {
	aside := ""
	if sp.Premium > 0.005 {
		aside = pg.tx.UsageSpeedPremium(kongproto.FormatUSD(sp.Premium))
	}
	pg.shares(key, pg.tx.UsageCostBySpeed(), aside, []usageShareSegment{
		pg.costPart("std", pg.tx.UsageSegStandard(), sp.Standard, 0.66),
		pg.costPart("fast", pg.tx.UsageSegFast(), sp.Fast, 0.34),
		pg.costPart("ultra", pg.tx.UsageSegUltrafast(), sp.Ultrafast, 0),
	})
}

// shares is a card with one bar of all parts of a whole.
func (pg page) shares(key, title, aside string, segments []usageShareSegment) {
	p := pg.p
	var parts []usageShareSegment
	total := 0.0
	for _, seg := range segments {
		if seg.value > 0 {
			parts = append(parts, seg)
			total += seg.value
		}
	}
	if total <= 0 {
		return
	}
	ui.Column().Key("share-"+key).Style(pg.card(12), s.Width(s.Fill), s.Padding(12, 14), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.FontSize(kit.FontLabel)).Children(func() {
			ui.Text(title).Style(s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
			if aside != "" {
				ui.Text(aside).Style(s.FontFeatures("tnum"), s.TextColor(p.Muted))
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Height(8), s.Gap(2), s.Radius(4), s.Overflow(s.Clip)).Children(func() {
			for _, seg := range parts {
				ui.Box().Key(key+"-bar-"+seg.key).Style(s.Grow(max(float32(0.01), float32(seg.value/total))), s.Height(s.Fill), s.Background(seg.color)).
					Tooltip(fmt.Sprintf("%s · %s · %s", seg.label, seg.text, kongproto.FormatPercent(seg.value/total)))
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(12), s.FontSize(kit.FontCaption)).Children(func() {
			for _, seg := range parts {
				ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
					ui.Box().Style(s.Width(7), s.Height(7), s.Radius(2), s.Background(seg.color))
					ui.Text(seg.label).Style(s.TextColor(p.Muted))
					ui.Text(seg.text).Style(s.FontWeight(kit.WeightMedium), s.FontFeatures("tnum"), s.TextColor(p.Text))
				})
			}
		})
	})
}

// breakdown lists the numbers by model, or by day.
func (nb numbers) breakdown() {
	u, tx := nb.Controller, nb.tx
	byTime := tx.UsageBreakdownTabDay()
	if nb.window.Resolution == kongproto.ResolutionHour {
		byTime = tx.UsageBreakdownTabHour()
	}
	tabs := []string{"model", "time"}
	time := func() bool { return u.host.UsagePrefs().BreakdownTab == "time" }
	ui.Column().Key("usage-breakdown").Style(nb.card(kit.PhoneCardRadius), s.Width(s.Fill), s.Padding(14, 16), s.Gap(12)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			usageSegmented("usage-breakdown-seg", live.Via(func() int { return max(0, slices.Index(tabs, u.host.UsagePrefs().BreakdownTab)) }, func(i int) { u.selectUsageBreakdownTab(tabs[i]) }), tx.UsageBreakdownTabModel(), byTime)
		})
		live.Show(time, func() { nb.times(byTime) }, nb.models)
	})
}

// column is one of a table: a number stands at its end.
type column struct {
	text  string
	width float32 // 0 takes the room that is left
	look  s.Attr
}

func (cl column) show(more ...s.Attr) {
	place := s.Of(s.Width(cl.width), s.TextAlign(s.End), s.SingleLine(true), s.FontFeatures("tnum"))
	if cl.width == 0 {
		place = s.Of(s.Grow(1), s.MinWidth(0))
	}
	ui.Text(cl.text).Style(place).Style(more...).Style(cl.look)
}

func (nb numbers) tableHead(columns ...column) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(0, 8, 4, 8), s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(nb.p.Border), s.Gap(8), s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(nb.p.Muted)).Children(func() {
		for _, cl := range columns {
			cl.show(s.FontFeatures(""))
		}
	})
}

func (nb numbers) emptyTable() {
	ui.Box().Style(s.Width(s.Fill), s.Padding(20, 0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Text(nb.tx.UsageEmptyActivity()).Style(s.FontSize(kit.FontBody), s.TextColor(nb.p.Muted))
	})
}

func (nb numbers) models() {
	u, p, tx, sum := nb.Controller, nb.p, nb.tx, nb.sum
	models := kongproto.SortModelsByMetric(sum.Models, nb.metric)
	if len(models) == 0 {
		nb.emptyTable()
		return
	}
	value := func(m kongproto.MergedModelTotal) float64 {
		switch {
		case !nb.cost:
			return float64(m.Totals.Total())
		case m.IsCostUnknown():
			return 0
		}
		return m.CostUSD
	}
	costText := func(m kongproto.MergedModelTotal) string {
		if m.IsCostUnknown() {
			return tx.UsageUnpriced()
		}
		return kongproto.FormatUSD(m.CostUSD)
	}
	share := func(m kongproto.MergedModelTotal) string {
		switch total := float64(sum.Totals.Total()); {
		case nb.cost && !m.IsCostUnknown() && sum.CostUSD > 0:
			return kongproto.FormatPercent(m.CostUSD / sum.CostUSD)
		case !nb.cost && total > 0:
			return kongproto.FormatPercent(float64(m.Totals.Total()) / total)
		}
		return "—"
	}
	// Size the number columns to their widest value so a narrow phone leaves
	// the model name readable room instead of fixed desktop widths.
	most, costW, tokW := 0.0, usageTextW(tx.UsageColCost(), kit.FontCaption, kit.WeightStrong), usageTextW(tx.UsageColTokens(), kit.FontCaption, kit.WeightStrong)
	for _, m := range models {
		most = max(most, value(m))
		costW = max(costW, usageNumW(costText(m), kit.FontLabel))
		tokW = max(tokW, usageNumW(kongproto.FormatTokens(m.Totals.Total()), kit.FontLabel))
	}
	costW, tokW = max(costW+4, 48), max(tokW+4, 44)
	rankW := float32(24)
	if nb.compact {
		rankW = 16
	}
	rankW = max(rankW, usageNumW(strconv.Itoa(len(models)), kit.FontLabel)+1)
	row := func(rank, name, cost, share, tokens column) []column {
		rank.width, rank.look = rankW, s.Of(s.TextAlign(s.Start), rank.look)
		cost.width, share.width, tokens.width = costW, 64, tokW
		if nb.compact {
			return []column{rank, name, cost, tokens}
		}
		return []column{rank, name, cost, share, tokens}
	}
	nb.tableHead(row(column{text: tx.UsageColRank()}, column{text: tx.UsageColModel()}, column{text: tx.UsageColCost()}, column{text: tx.UsageColShare()}, column{text: tx.UsageColTokens()})...)
	quiet := s.TextColor(p.Muted)
	ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		for i, m := range models {
			col, bar := usageProviderSeriesColor(nb.t, p, m.Provider), float32(0)
			if v := value(m); v > 0 {
				bar = max(0.02, float32(v/most))
			}
			btn := ui.ButtonBase().Key(fmt.Sprintf("usage-model-row-%s-%s-%d", m.Provider, m.Model, i)).Style(s.Width(s.Fill), s.Padding(8, 8), s.Radius(8), kit.Hovered(s.Background(p.Hover))).Label(m.Model)
			btn.OnClick(func() { u.openUsageModelDialog(m.Provider, m.Model) })
			btn.Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.FontSize(kit.FontLabel), s.TextColor(p.Text)).Children(func() {
					for _, cl := range row(column{text: strconv.Itoa(i + 1), look: quiet}, column{}, column{text: costText(m)}, column{text: share(m), look: quiet}, column{text: kongproto.FormatTokens(m.Totals.Total())}) {
						if cl.width > 0 {
							cl.show()
							continue
						}
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
								usageProviderIcon(m.Provider).StandardView(col).Style(s.NoShrink(true))
								name := ui.Text(m.Model).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.Shrink(1), s.MinWidth(0), s.Ellipsis("…"))
								if nb.compact {
									name.Style(s.MaxLines(2))
								} else {
									name.Style(s.SingleLine(true))
								}
							})
							if bar > 0 {
								ui.Box().Style(s.Width(s.Fill), s.Height(2), s.Radius(1), s.Background(p.SurfaceSubtle)).Children(func() {
									ui.Box().Style(s.Width(s.Percent(bar*100)), s.Height(s.Fill), s.Radius(1), s.Background(col))
								})
							}
						})
					}
				})
			})
		}
	})
}

// usageTextW measures one line of table text.
func usageTextW(text string, size float32, weight int) float32 {
	return ui.ShapeText(text, s.Of(s.FontSize(size), s.FontWeight(s.Weight(weight))), 0).Width
}

// usageNumW measures a table number with the tabular figures it shows
// with, which run wider than plain digits: "$111.11" by about a fifth.
func usageNumW(text string, size float32) float32 {
	return ui.ShapeText(text, s.Of(s.FontSize(size), s.FontFeatures("tnum")), 0).Width
}

// times lists the numbers by day or by hour, the newest first.
func (nb numbers) times(title string) {
	p, tx, sum := nb.p, nb.tx, nb.sum
	hourly := nb.window.Resolution == kongproto.ResolutionHour
	keys := kongproto.EnumerateDays(nb.window.SinceDay, nb.window.UntilDay)
	if hourly {
		keys = kongproto.EnumerateHourStarts(nb.window.SinceTime, nb.window.UntilTime)
	}
	if len(keys) == 0 {
		nb.emptyTable()
		return
	}
	first := s.MinWidth(80)
	quiet := s.TextColor(p.Muted)
	columns := []column{{text: title, look: first}}
	if !nb.compact {
		for _, prov := range sum.ActiveProviders {
			columns = append(columns, column{text: kit.ProviderDisplayName(prov), width: 76})
		}
	}
	nb.tableHead(append(columns, column{text: tx.UsageColTotal(), width: 80}, column{text: tx.UsageColTokens(), width: 76})...)
	money := func(t kongproto.TokenTotals, usd float64) string {
		if t.Total() > 0 || math.Abs(usd) > 0 {
			return kongproto.FormatUSD(usd)
		}
		return "—"
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		for i := len(keys) - 1; i >= 0; i-- {
			key := keys[i]
			name := usageFormatDayLabel(key, tx)
			if hourly {
				name = usageFormatHourLabel(key, tx)
			}
			per := sum.Periods[key]
			row := []column{{text: name, look: s.Of(first, s.SingleLine(true))}}
			if !nb.compact {
				for _, prov := range sum.ActiveProviders {
					row = append(row, column{text: money(per.ByProvider[prov].Totals, per.ByProvider[prov].CostUSD), width: 76, look: quiet})
				}
			}
			tokens := "—"
			if per.Totals.Total() > 0 || math.Abs(per.CostUSD) > 0 {
				tokens = kongproto.FormatTokens(per.Totals.Total())
			}
			row = append(row, column{text: money(per.Totals, per.CostUSD), width: 80, look: s.FontWeight(kit.WeightMedium)}, column{text: tokens, width: 76, look: quiet})
			ui.Row().Key("time-row-"+key).Style(s.Width(s.Fill), s.Padding(6, 8), s.Radius(6), s.Gap(8), s.Align(s.Center), s.FontSize(kit.FontLabel), s.TextColor(p.Text)).Children(func() {
				for _, cl := range row {
					cl.show()
				}
			})
		}
	})
}
