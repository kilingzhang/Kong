package usage

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type usageViewCtx struct {
	t      *ui.Theme
	p      kit.Palette
	tx     locales.Messages
	win    kongproto.Window
	merged kongproto.MergedUsage
}

func renderUsageNoticesCard(c *ui.Context, p kit.Palette, tx locales.Messages, merged kongproto.MergedUsage, hostErrors []string) {
	if len(hostErrors) == 0 && len(merged.Warnings) == 0 && len(merged.DuplicateSources) == 0 && len(merged.ContractMismatches) == 0 {
		return
	}
	ui.Column(c.Key("usage-notices")).FillWidth().Padding(10, 12).Radius(10).
		Background(p.SurfaceSubtle).Border(1, p.Border).Gap(4).Selectable().Children(func() {
		for _, he := range hostErrors {
			ui.Text(c, he).FontSize(kit.FontLabel).TextColor(p.Warning)
		}
		if len(merged.DuplicateSources) > 0 {
			ui.Text(c, tx.UsageDuplicateNotice(strings.Join(merged.DuplicateSources, ", "))).FontSize(kit.FontLabel).TextColor(p.Muted)
		}
		if len(merged.ContractMismatches) > 0 {
			var names []string
			for _, mm := range merged.ContractMismatches {
				names = append(names, mm.ServerLabel)
			}
			ui.Text(c, tx.UsageMismatchNotice(strings.Join(names, ", "))).FontSize(kit.FontLabel).TextColor(p.Warning)
		}
		for _, w := range merged.Warnings {
			ui.Text(c, w).FontSize(kit.FontLabel).TextColor(p.Muted)
		}
	})
}

func (u *Controller) renderUsageOverviewHero(c *ui.Context, uv usageViewCtx, isCost, compact bool) {
	t, p, tx, win, merged := uv.t, uv.p, uv.tx, uv.win, uv.merged
	metric := u.host.UsagePrefs().Metric
	cardBg, cardBorder := usageCardSurface(t.Dark, p, compact)
	cardBorderW := usageCardBorderWidth(compact)
	heroLeft := func() {
		col := ui.Column(c).Gap(12)
		if compact {
			col.FillWidth()
		} else {
			col.Width(312).Shrink(0)
		}
		col.Children(func() {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				headline := kongproto.FormatTokens(merged.Totals.Total())
				if isCost {
					headline = kongproto.FormatUSD(merged.CostUSD)
				}
				kit.ApplyNumericRollTransition(c, ui.Text(c, headline).FontSize(kit.FontFigure).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(p.Text).SingleLine(), false)

				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.UsageSessionsEstimate(merged.Sessions)).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
					if isCost && merged.UnpricedShare > 0 {
						infoBtn := ui.ButtonBase(c.Key("usage-unpriced-info")).Size(18, 18).Radius(9).Center().
							Label(tx.UsageUnpriced()).Tooltip(tx.UsageUnpricedInfo(kongproto.FormatPercent(merged.UnpricedShare)))
						if kit.TouchHover(c, infoBtn) {
							infoBtn.Background(p.Hover)
						}
						infoBtn.Children(func() { kit.InfoIcon.StandardView(c, p.Muted) })
						infoBtn.OnClick(func() { u.HostData.UnpricedInfoOpen = !u.HostData.UnpricedInfoOpen })
						popBg, popBorder := u.host.PopoverSurface(t, p)
						kit.PhonePopoverOrSheet(c, infoBtn, kit.PhonePopoverSheetOpts{Key: "usage-unpriced-info-sheet", Open: &u.HostData.UnpricedInfoOpen, Title: tx.UsageUnpriced(), SheetBg: popBg, BorderCol: popBorder}, func(panel ui.Element, sheet bool) {
							if sheet {
								ui.Column(c).FillWidth().Padding(4, 4, 10, 4).Gap(6).Children(func() {
									ui.Text(c, tx.UsageUnpriced()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
									ui.Text(c, tx.UsageUnpricedInfo(kongproto.FormatPercent(merged.UnpricedShare))).
										FontSize(kit.FontBody).TextColor(p.Muted).LineHeight(1.45)
								})
								return
							}
							panel.Width(240).Padding(10, 12).Radius(8).
								Background(popBg).Border(1, popBorder).
								Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.22)).Children(func() {
								ui.Text(c, tx.UsageUnpricedInfo(kongproto.FormatPercent(merged.UnpricedShare))).
									FontSize(kit.FontLabel).TextColor(p.Text)
							})
						})
					}
				})
			})

			type usageRankCacheKey struct{}
			type usageRankCache struct {
				valid      bool
				summaryGen uint64
				metric     string
				provs      int
				sessions   int
				cost       float64
				tokens     int64
				ranked     []kongproto.MergedProviderTotal
			}
			rc := ui.Local(c.Root(), usageRankCacheKey{}, func() usageRankCache { return usageRankCache{} })
			totTok := merged.Totals.Total()
			if !rc.valid || rc.summaryGen != u.HostData.SummaryGen || rc.metric != metric ||
				rc.provs != len(merged.Providers) || rc.sessions != merged.Sessions ||
				rc.cost != merged.CostUSD || rc.tokens != totTok {
				rc.valid = true
				rc.summaryGen = u.HostData.SummaryGen
				rc.metric = metric
				rc.provs = len(merged.Providers)
				rc.sessions = merged.Sessions
				rc.cost = merged.CostUSD
				rc.tokens = totTok
				rc.ranked = kongproto.RankProvidersByMetric(merged, metric)
			}
			ranked := rc.ranked
			if len(ranked) > 0 {
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					for _, pt := range ranked {
						col := usageProviderSeriesColor(t, p, pt.Provider)
						primary := kongproto.FormatTokens(pt.Totals.Total())
						var secondary string
						if isCost {
							primary = kongproto.FormatUSD(pt.CostUSD)
							share := 0.0
							if merged.CostUSD > 0 {
								share = pt.CostUSD / merged.CostUSD
							}
							secondary = tx.UsageProviderSecondaryCost(kongproto.FormatPercent(share), kongproto.FormatTokens(pt.Totals.Total()))
						} else {
							share := 0.0
							if tot := merged.Totals.Total(); tot > 0 {
								share = float64(pt.Totals.Total()) / float64(tot)
							}
							secondary = tx.UsageProviderSecondaryTokens(kongproto.FormatPercent(share), kongproto.FormatUSD(pt.CostUSD))
						}
						ui.Row(c.Key("prov-rank-"+string(pt.Provider))).FillWidth().Padding(7, 10).Radius(kit.PhoneCardRadius).
							Background(cardBg).Border(cardBorderW, cardBorder).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Size(7, 7).Radius(2).Shrink(0).Background(col)
							usageProviderIcon(pt.Provider).StandardView(c, col)
							ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
								ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
									ui.Text(c, kit.ProviderDisplayName(pt.Provider)).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
									ui.Text(c, primary).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(p.Text).SingleLine()
								})
								ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
									ui.Text(c, secondary).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine().Shrink(1).MinWidth(0)
									ui.Text(c, tx.UsageSessionsCount(pt.Sessions)).FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine().Shrink(0)
								})
							})
						})
					}
				})
			}
		})
	}

	heroRight := func() {
		chartTitle := tx.UsageDailyCostTitle()
		if win.Resolution == kongproto.ResolutionHour {
			if isCost {
				chartTitle = tx.UsageHourlyCostTitle()
			} else {
				chartTitle = tx.UsageHourlyTokensTitle()
			}
		} else if !isCost {
			chartTitle = tx.UsageDailyTokensTitle()
		}
		ui.Column(c).Grow(1).MinWidth(0).Padding(14, 16).Gap(10).Radius(kit.PhoneCardRadius).
			Background(cardBg).Border(cardBorderW, cardBorder).Children(func() {
			ui.Text(c, chartTitle).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text)
			u.renderUsageProviderChart(c, uv, usageChartSpec{key: "usage-main-chart", metric: metric})
		})
	}

	if compact {
		ui.Column(c).FillWidth().Gap(14).Children(func() {
			heroLeft()
			heroRight()
		})
		return
	}
	ui.Row(c).FillWidth().Gap(18).AlignItems(ui.Start).Children(func() {
		heroLeft()
		heroRight()
	})
}

func (u *Controller) renderUsageOverview(c *ui.Context, uv usageViewCtx, loading, compact bool) {
	t, p, tx, merged := uv.t, uv.p, uv.tx, uv.merged
	isCost := u.host.UsagePrefs().Metric != "tokens"
	targetIDs := u.usageSelectedHostIDs()
	if len(targetIDs) == 0 {
		ui.Column(c).FillWidth().Padding(48, 24).Center().Gap(12).Children(func() {
			kit.RenderEmptyMark(c, p)
			ui.Text(c, tx.UsageEmptyHosts()).FontSize(kit.FontBody).TextColor(p.Muted)
		})
		return
	}

	var hostErrors []string
	for _, sid := range targetIDs {
		if e := u.HostData.SummaryErr[sid]; e != "" {
			hostErrors = append(hostErrors, u.host.ServerLabel(sid)+": "+e)
		}
	}
	cardBg, cardBorder := usageCardSurface(t.Dark, p, compact)
	cardBorderW := usageCardBorderWidth(compact)
	if loading && len(merged.Buckets) == 0 && len(hostErrors) == 0 {
		ui.Column(c).FillWidth().Gap(14).Children(func() {
			ui.Box(c).FillWidth().Height(220).Radius(kit.PhoneCardRadius).Background(cardBg).Border(cardBorderW, cardBorder).Center().Children(func() {
				kit.RenderPixelOrbitSpinner(c, 18, t.Dark, p, u.host.MotionDisabled(c))
			})
			ui.Box(c).FillWidth().Height(76).Radius(kit.PhoneCardRadius).Background(cardBg).Border(cardBorderW, cardBorder)
		})
		return
	}

	renderUsageNoticesCard(c, p, tx, merged, hostErrors)
	u.renderUsageOverviewHero(c, uv, isCost, compact)

	ui.Row(c).FillWidth().Wrap().Gap(10).Children(func() {
		renderUsageStatCard(c, t, p, compact, tx.UsageStatProcessed(), kongproto.FormatTokens(merged.Totals.Total()))
		renderUsageStatCard(c, t, p, compact, tx.UsageStatCachedInput(), kongproto.FormatTokens(merged.Totals.CachedInputTokens))
		renderUsageStatCard(c, t, p, compact, tx.UsageStatUncachedInput(), kongproto.FormatTokens(merged.Totals.UncachedInputTokens))
		renderUsageStatCard(c, t, p, compact, tx.UsageStatOutput(), kongproto.FormatTokens(merged.Totals.OutputTokens))
		renderUsageStatCard(c, t, p, compact, tx.UsageStatCacheSavings(), kongproto.FormatUSD(merged.CacheSavingsUSD))
	})

	if merged.Totals.Total() > 0 {
		ui.Column(c).FillWidth().Gap(14).Children(func() {
			if isCost {
				renderUsageCategoryCostBar(c, t, p, tx, compact, "overview-cost-cat", merged.CategoryCost)
				if merged.SpeedCost.Fast+merged.SpeedCost.Ultrafast > 0 {
					renderUsageSpeedCostBar(c, t, p, tx, compact, "overview-speed-cat", merged.SpeedCost)
				}
			} else {
				renderUsageTokenTypeBar(c, t, p, tx, compact, "overview-tok-cat", merged.Totals)
			}
		})
	}

	u.renderUsageBreakdownSection(c, uv, isCost, compact)
}

func renderUsageStatCard(c *ui.Context, t *ui.Theme, p kit.Palette, compact bool, label, value string) {
	cardBg, cardBorder := usageCardSurface(t.Dark, p, compact)
	radius := float32(11)
	if compact {
		radius = kit.PhoneCardRadius
	}
	ui.Column(c).Grow(1).MinWidth(130).Padding(10, 12).Gap(3).Radius(radius).
		Background(cardBg).Border(usageCardBorderWidth(compact), cardBorder).Children(func() {
		ui.Text(c, label).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
		kit.ApplyNumericRollTransition(c, ui.Text(c, value).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(p.Text).SingleLine(), false)
	})
}

func renderUsageTokenTypeBar(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, compact bool, key string, tot kongproto.TokenTotals) {
	segs := []usageShareSegment{
		{key: "in", label: tx.UsageSegInput(), value: float64(tot.UncachedInputTokens), valueLabel: kongproto.FormatTokens(tot.UncachedInputTokens), color: p.Text.Mix(p.Canvas, 0.40)},
		{key: "cr", label: tx.UsageSegCacheRead(), value: float64(tot.CachedInputTokens), valueLabel: kongproto.FormatTokens(tot.CachedInputTokens), color: p.Text.Mix(p.Canvas, 0.70)},
		{key: "cw", label: tx.UsageSegCacheWrite(), value: float64(tot.CacheCreationTokens), valueLabel: kongproto.FormatTokens(tot.CacheCreationTokens), color: p.Text.Mix(p.Canvas, 0.28)},
		{key: "out", label: tx.UsageSegOutput(), value: float64(tot.OutputTokens), valueLabel: kongproto.FormatTokens(tot.OutputTokens), color: p.Text},
	}
	renderUsageShareBar(c, usageShareBarArgs{t: t, p: p, compact: compact, key: key, title: tx.UsageTokensByType(), segments: segs})
}

func renderUsageCategoryCostBar(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, compact bool, key string, cat kongproto.MergedCategoryCost) {
	segs := []usageShareSegment{
		{key: "in", label: tx.UsageSegInput(), value: cat.Input, valueLabel: kongproto.FormatUSD(cat.Input), color: p.Text.Mix(p.Canvas, 0.40)},
		{key: "cr", label: tx.UsageSegCacheRead(), value: cat.CacheRead, valueLabel: kongproto.FormatUSD(cat.CacheRead), color: p.Text.Mix(p.Canvas, 0.70)},
		{key: "cw", label: tx.UsageSegCacheWrite(), value: cat.CacheWrite, valueLabel: kongproto.FormatUSD(cat.CacheWrite), color: p.Text.Mix(p.Canvas, 0.28)},
		{key: "out", label: tx.UsageSegOutput(), value: cat.Output, valueLabel: kongproto.FormatUSD(cat.Output), color: p.Text},
	}
	if cat.Unsplit >= 0.005 {
		segs = append(segs, usageShareSegment{key: "other", label: tx.UsageSegOther(), value: cat.Unsplit, valueLabel: kongproto.FormatUSD(cat.Unsplit), color: p.Text.Mix(p.Canvas, 0.56)})
	}
	renderUsageShareBar(c, usageShareBarArgs{t: t, p: p, compact: compact, key: key, title: tx.UsageCostByType(), segments: segs})
}

func renderUsageSpeedCostBar(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, compact bool, key string, sp kongproto.MergedSpeedCost) {
	aside := ""
	if sp.Premium > 0.005 {
		aside = tx.UsageSpeedPremium(kongproto.FormatUSD(sp.Premium))
	}
	segs := []usageShareSegment{
		{key: "std", label: tx.UsageSegStandard(), value: sp.Standard, valueLabel: kongproto.FormatUSD(sp.Standard), color: p.Text.Mix(p.Canvas, 0.66)},
		{key: "fast", label: tx.UsageSegFast(), value: sp.Fast, valueLabel: kongproto.FormatUSD(sp.Fast), color: p.Text.Mix(p.Canvas, 0.34)},
		{key: "ultra", label: tx.UsageSegUltrafast(), value: sp.Ultrafast, valueLabel: kongproto.FormatUSD(sp.Ultrafast), color: p.Text},
	}
	renderUsageShareBar(c, usageShareBarArgs{t: t, p: p, compact: compact, key: key, title: tx.UsageCostBySpeed(), aside: aside, segments: segs})
}

type usageShareBarArgs struct {
	t        *ui.Theme
	p        kit.Palette
	compact  bool
	key      string
	title    string
	aside    string
	segments []usageShareSegment
}

func renderUsageShareBar(c *ui.Context, args usageShareBarArgs) {
	t, p, compact, key, title, aside, segments := args.t, args.p, args.compact, args.key, args.title, args.aside, args.segments
	var nonZero []usageShareSegment
	total := 0.0
	for _, s := range segments {
		if s.value > 0 {
			nonZero = append(nonZero, s)
			total += s.value
		}
	}
	if total <= 0 || len(nonZero) == 0 {
		return
	}

	cardBg, cardBorder := usageCardSurface(t.Dark, p, compact)
	radius := float32(12)
	if compact {
		radius = kit.PhoneCardRadius
	}
	ui.Column(c.Key("share-"+key)).FillWidth().Padding(12, 14).Gap(8).Radius(radius).
		Background(cardBg).Border(usageCardBorderWidth(compact), cardBorder).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Text(c, title).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text)
			if aside != "" {
				ui.Text(c, aside).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted)
			}
		})

		ui.Row(c).FillWidth().Height(8).Gap(2).Radius(4).Clip().Children(func() {
			for _, s := range nonZero {
				w := max(float32(0.01), float32(s.value/total))
				tip := fmt.Sprintf("%s · %s · %s", s.label, s.valueLabel, kongproto.FormatPercent(s.value/total))
				ui.Box(c.Key(key + "-bar-" + s.key)).Grow(w).FillHeight().Background(s.color).Tooltip(tip)
			}
		})

		ui.Row(c).FillWidth().Wrap().Gap(12).Children(func() {
			for _, s := range nonZero {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(7, 7).Radius(2).Background(s.color)
					ui.Text(c, s.label).FontSize(kit.FontCaption).TextColor(p.Muted)
					ui.Text(c, s.valueLabel).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(p.Text)
				})
			}
		})
	})
}

func (u *Controller) renderUsageModelBreakdownTable(c *ui.Context, uv usageViewCtx, isCost, compact bool) {
	t, p, tx, merged := uv.t, uv.p, uv.tx, uv.merged
	models := kongproto.SortModelsByMetric(merged.Models, u.host.UsagePrefs().Metric)
	if len(models) == 0 {
		ui.Box(c).FillWidth().Padding(20, 0).Center().Children(func() {
			ui.Text(c, tx.UsageEmptyActivity()).FontSize(kit.FontBody).TextColor(p.Muted)
		})
		return
	}
	peak := 0.0
	for _, m := range models {
		v := float64(m.Totals.Total())
		if isCost {
			v = 0
			if !m.IsCostUnknown() {
				v = m.CostUSD
			}
		}
		if v > peak {
			peak = v
		}
	}
	// Size the number columns to their widest value so a narrow phone leaves
	// the model name readable room instead of fixed desktop widths.
	costW, tokW := usageTextW(c, tx.UsageColCost(), kit.FontCaption, kit.WeightStrong), usageTextW(c, tx.UsageColTokens(), kit.FontCaption, kit.WeightStrong)
	for _, m := range models {
		costTxt := kongproto.FormatUSD(m.CostUSD)
		if m.IsCostUnknown() {
			costTxt = tx.UsageUnpriced()
		}
		costW = max(costW, usageNumW(c, costTxt, kit.FontLabel))
		tokW = max(tokW, usageNumW(c, kongproto.FormatTokens(m.Totals.Total()), kit.FontLabel))
	}
	costW, tokW = max(costW+4, 48), max(tokW+4, 44)
	rankW := float32(24)
	if compact {
		rankW = 16
	}
	rankW = max(rankW, usageNumW(c, strconv.Itoa(len(models)), kit.FontLabel)+1)
	ui.Row(c).FillWidth().Padding(0, 8, 4, 8).BorderWidth(0, 0, 0.5, 0).BorderColor(p.Border).Gap(8).Children(func() {
		ui.Text(c, tx.UsageColRank()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).Width(rankW)
		ui.Text(c, tx.UsageColModel()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).Grow(1).MinWidth(0)
		ui.Text(c, tx.UsageColCost()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).Width(costW).TextAlign(ui.End)
		if !compact {
			ui.Text(c, tx.UsageColShare()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).Width(64).TextAlign(ui.End)
		}
		ui.Text(c, tx.UsageColTokens()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).Width(tokW).TextAlign(ui.End)
	})
	ui.Column(c).FillWidth().Gap(2).Children(func() {
		for idx, m := range models {
			col := usageProviderSeriesColor(t, p, m.Provider)
			val := float64(m.Totals.Total())
			if isCost {
				val = 0
				if !m.IsCostUnknown() {
					val = m.CostUSD
				}
			}
			barFrac := float32(0)
			if peak > 0 && val > 0 {
				barFrac = max(0.02, float32(val/peak))
			}
			costTxt := kongproto.FormatUSD(m.CostUSD)
			if m.IsCostUnknown() {
				costTxt = tx.UsageUnpriced()
			}
			shareTxt := "—"
			if isCost {
				if !m.IsCostUnknown() && merged.CostUSD > 0 {
					shareTxt = kongproto.FormatPercent(m.CostUSD / merged.CostUSD)
				}
			} else if merged.Totals.Total() > 0 {
				shareTxt = kongproto.FormatPercent(float64(m.Totals.Total()) / float64(merged.Totals.Total()))
			}
			rowKey := fmt.Sprintf("usage-model-row-%s-%s-%d", m.Provider, m.Model, idx)
			btn := ui.ButtonBase(c.Key(rowKey)).FillWidth().Padding(8, 8).Radius(8).Label(m.Model)
			if kit.TouchHover(c, btn) {
				btn.Background(p.Hover)
			}
			btn.Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, strconv.Itoa(idx+1)).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted).Width(rankW).NoWrap()
					ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
							usageProviderIcon(m.Provider).StandardView(c, col).Shrink(0)
							name := ui.Text(c, m.Model).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).Shrink(1).MinWidth(0)
							if compact {
								name.MaxLines(2).Ellipsis("…")
							} else {
								name.SingleLine().Ellipsis("…")
							}
						})
						if barFrac > 0 {
							ui.Box(c).FillWidth().Height(2).Radius(1).Background(p.SurfaceSubtle).Children(func() {
								ui.Box(c).WidthPercent(barFrac * 100).FillHeight().Radius(1).Background(col)
							})
						}
					})
					ui.Text(c, costTxt).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Text).Width(costW).TextAlign(ui.End).SingleLine()
					if !compact {
						ui.Text(c, shareTxt).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted).Width(64).TextAlign(ui.End).SingleLine()
					}
					ui.Text(c, kongproto.FormatTokens(m.Totals.Total())).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Text).Width(tokW).TextAlign(ui.End).SingleLine()
				})
			})
			provCopy, modelCopy := m.Provider, m.Model
			btn.OnClick(func() { u.openUsageModelDialog(provCopy, modelCopy) })
		}
	})
}

// usageTextW measures one line of table text.
func usageTextW(c *ui.Context, text string, size float32, weight int) float32 {
	w, _ := c.MeasureText(0, ui.Span{Text: text, Size: size, Weight: weight})
	return w
}

// usageNumW measures a table number with the tabular figures it shows
// with, which run wider than plain digits: "$111.11" by about a fifth.
func usageNumW(c *ui.Context, text string, size float32) float32 {
	w, _ := c.MeasureText(0, ui.Span{Text: text, Size: size, Features: "tnum"})
	return w
}

func renderUsageTimeBreakdownTable(c *ui.Context, uv usageViewCtx, timeLabel string, compact bool) {
	p, tx, win, merged := uv.p, uv.tx, uv.win, uv.merged
	var keys []string
	if win.Resolution == kongproto.ResolutionHour {
		keys = kongproto.EnumerateHourStarts(win.SinceTime, win.UntilTime)
	} else {
		keys = kongproto.EnumerateDays(win.SinceDay, win.UntilDay)
	}
	if len(keys) == 0 {
		ui.Box(c).FillWidth().Padding(20, 0).Center().Children(func() {
			ui.Text(c, tx.UsageEmptyActivity()).FontSize(kit.FontBody).TextColor(p.Muted)
		})
		return
	}
	ui.Row(c).FillWidth().Padding(0, 8, 4, 8).BorderWidth(0, 0, 0.5, 0).BorderColor(p.Border).Gap(8).Children(func() {
		ui.Text(c, timeLabel).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).Grow(1).MinWidth(80)
		if !compact {
			for _, prov := range merged.ActiveProviders {
				ui.Text(c, kit.ProviderDisplayName(prov)).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).Width(76).TextAlign(ui.End).SingleLine()
			}
		}
		ui.Text(c, tx.UsageColTotal()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).Width(80).TextAlign(ui.End)
		ui.Text(c, tx.UsageColTokens()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).Width(76).TextAlign(ui.End)
	})
	ui.Column(c).FillWidth().Gap(2).Children(func() {
		for i := len(keys) - 1; i >= 0; i-- {
			k := keys[i]
			lbl := usageFormatDayLabel(k, tx)
			if win.Resolution == kongproto.ResolutionHour {
				lbl = usageFormatHourLabel(k, tx)
			}
			per := merged.Periods[k]
			totalStr, tokStr := "—", "—"
			if per.Totals.Total() > 0 || math.Abs(per.CostUSD) > 0 {
				totalStr = kongproto.FormatUSD(per.CostUSD)
				tokStr = kongproto.FormatTokens(per.Totals.Total())
			}
			ui.Row(c.Key("time-row-"+k)).FillWidth().Padding(6, 8).Radius(6).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, lbl).FontSize(kit.FontLabel).TextColor(p.Text).Grow(1).MinWidth(80).SingleLine()
				if !compact {
					for _, prov := range merged.ActiveProviders {
						pp := per.ByProvider[prov]
						pStr := "—"
						if pp.Totals.Total() > 0 || math.Abs(pp.CostUSD) > 0 {
							pStr = kongproto.FormatUSD(pp.CostUSD)
						}
						ui.Text(c, pStr).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted).Width(76).TextAlign(ui.End).SingleLine()
					}
				}
				ui.Text(c, totalStr).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(p.Text).Width(80).TextAlign(ui.End).SingleLine()
				ui.Text(c, tokStr).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted).Width(76).TextAlign(ui.End).SingleLine()
			})
		}
	})
}

func (u *Controller) renderUsageBreakdownSection(c *ui.Context, uv usageViewCtx, isCost, compact bool) {
	t, p, tx, win := uv.t, uv.p, uv.tx, uv.win
	timeLabel := tx.UsageBreakdownTabDay()
	if win.Resolution == kongproto.ResolutionHour {
		timeLabel = tx.UsageBreakdownTabHour()
	}
	cardBg, cardBorder := usageCardSurface(t.Dark, p, compact)
	ui.Column(c.Key("usage-breakdown")).FillWidth().Padding(14, 16).Gap(12).Radius(kit.PhoneCardRadius).
		Background(cardBg).Border(usageCardBorderWidth(compact), cardBorder).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			usageSegmented(c, "usage-breakdown-seg", u.usageSegmentedAnim(), &u.BreakdownSeg, tx.UsageBreakdownTabModel(), timeLabel).OnChange(func() {
				if u.BreakdownSeg == 1 {
					u.selectUsageBreakdownTab("time")
				} else {
					u.selectUsageBreakdownTab("model")
				}
			})
		})
		if u.host.UsagePrefs().BreakdownTab != "time" {
			u.renderUsageModelBreakdownTable(c, uv, isCost, compact)
			return
		}
		renderUsageTimeBreakdownTable(c, uv, timeLabel, compact)
	})
}

func (u *Controller) usageSegmentedAnim() ui.Animation {
	return kit.MotionControlAnim(u.host.MotionMode())
}

func usageSegmented(c *ui.Context, key string, anim ui.Animation, value *int, labels ...string) ui.Element {
	return kit.SegmentedControlBase(c, key, anim, 10, false, value, labels...)
}
