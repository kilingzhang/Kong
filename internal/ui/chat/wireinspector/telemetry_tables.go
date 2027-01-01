package wireinspector

import (
	"fmt"
	"math"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func (c *Controller) renderTelemetryModelTable(args telemetryCardArgs, diag agentproto.CodexWireDiagnostics, tot telemetryTotals) {
	p := args.p
	hairline := args.hairline
	tx := args.tx
	blk := args.blk
	st := live.Of(args.st)
	snap := live.Of(args.snap)
	mono := live.Of(args.mono)
	totCalls, totUncached, totCached, totOut, totCacheRate := tot.calls, tot.uncachedTok, tot.cachedTok, tot.outTok, tot.cacheRate
	showCalls := args.paneW <= 0 || args.paneW >= 460
	showTokens := args.paneW <= 0 || args.paneW >= 420
	live.Show(func() bool { return len(snap().ModelStats) > 0 }, func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(hairline))
		ui.Column().Key("wire-models-sec-"+blk.ID).Style(s.Width(s.Fill), s.Padding(7, 9, 9, 9), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Padding(0, 4, 3, 4)).Children(func() {
				ui.Text(tx.WireInspectorColModel()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.45)), s.SingleLine(true), s.Grow(1), s.MinWidth(100))
				if showCalls {
					ui.Text(tx.WireInspectorColCalls()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.45)), s.SingleLine(true), s.Width(38), s.TextAlign(s.End))
				}
				if showTokens {
					ui.Text(tx.WireInspectorColTokens()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.45)), s.SingleLine(true), s.Width(132), s.TextAlign(s.End))
				}
				ui.Text(tx.WireInspectorColCache()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.45)), s.SingleLine(true), s.Width(44), s.TextAlign(s.End))
				ui.Text(tx.WireInspectorColCost()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.45)), s.SingleLine(true), s.Width(60), s.TextAlign(s.End))
			})

			live.View(func() {
				for i, ms := range live.Read(func() []agentproto.CodexWireModelStats { return snap().ModelStats }) {
					rowMS := ms
					hasCache := rowMS.InputTokens > 0
					cacheTone := p.Muted
					if hasCache {
						cacheTone = CacheColor(rowMS.CacheHitRate, p)
					}
					cacheTxt := "—"
					if hasCache {
						cacheTxt = fmt.Sprintf("%.1f%%", rowMS.CacheHitRate*100.0)
					}
					tokSummary := fmt.Sprintf("%s / %s / %s",
						formatTokensCompact(rowMS.UncachedInputTokens),
						formatTokensCompact(rowMS.CachedInputTokens),
						formatTokensCompact(rowMS.OutputTokens),
					)
					costStr, isPriced := formatOptionalUSD(rowMS.CostUSD, rowMS.CostSource)
					costTone := p.Text
					if !isPriced {
						costTone = p.Text.Alpha(0.32)
					}
					displayModel := formatModelShort(rowMS.Model)
					selected := live.Of(func() bool { return st().ModelFilter == rowMS.Model })
					rowTip := live.Of(func() string {
						if selected() {
							return tx.WireInspectorClearModelFilter()
						}
						return rowMS.Model + " · " + tx.WireInspectorModelFilterTooltip()
					})
					rowBtn := ui.ButtonBase().Key(fmt.Sprintf("wire-model-row-%s-%d", blk.ID, i)).
						Style(s.Width(s.Fill), s.Radius(5), s.Padding(2.5, 4)).
						Label(displayModel).Tooltip(rowTip).
						AccessSelected(selected)
					rowBtn.Style(s.When(selected, s.Background(p.Accent.Alpha(0.10))))
					rowBtn.Style(s.When(live.Of(func() bool { return !selected() }), s.Hover(s.Background(p.Hover))))
					rowBtn.Style(s.When(live.Of(func() bool { return !selected() }), s.Pressed(s.Background(p.Pressed))))
					rowBtn.Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Row().Style(s.Grow(1), s.MinWidth(100), s.Gap(5), s.Align(s.Center)).Children(func() {
								barTone := live.Of(func() s.Color {
									if selected() {
										return p.Accent
									}
									return s.Color{}
								})
								ui.Box().Style(s.Width(2), s.Height(11), s.Radius(1), s.Background(barTone), s.NoShrink(true))
								ui.Text(displayModel).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
							})
							if showCalls {
								ui.Textf("%d", rowMS.Calls).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.54)), s.SingleLine(true), s.Width(38), s.TextAlign(s.End))
							}
							if showTokens {
								ui.Text(tokSummary).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.54)), s.SingleLine(true), s.Width(132), s.TextAlign(s.End))
							}
							ui.Text(cacheTxt).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(cacheTone), s.SingleLine(true), s.Width(44), s.TextAlign(s.End))
							ui.Text(costStr).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.FontWeight(kit.WeightMedium), s.TextColor(costTone), s.SingleLine(true), s.Width(60), s.TextAlign(s.End))
						})
					})
					rowBtn.OnClick(func() {
						if st().ModelFilter == rowMS.Model {
							st().ModelFilter = ""
						} else {
							st().ModelFilter = rowMS.Model
						}
					})
				}
			})

			live.Show(func() bool { return len(snap().ModelStats) > 1 }, func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Margin(2, 0), s.Background(hairline))
				totCacheTone := p.Muted
				if tot.hasCache {
					totCacheTone = CacheColor(totCacheRate, p)
				}
				totCacheTxt := "—"
				if tot.hasCache {
					totCacheTxt = fmt.Sprintf("%.1f%%", totCacheRate*100.0)
				}
				totTokSummary := fmt.Sprintf("%s / %s / %s",
					formatTokensCompact(totUncached),
					formatTokensCompact(totCached),
					formatTokensCompact(totOut),
				)
				totCostStr := live.Of(func() string {
					if diag.AllUnpriced {
						return "—"
					}
					return formatUSD(snap().TotalCostUSD)
				})
				totCostTone := live.Of(func() s.Color {
					if diag.AllUnpriced {
						return p.Text.Alpha(0.32)
					}
					return p.Text
				})
				ui.Row().Key("wire-model-total-"+blk.ID).Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Padding(2, 4, 0, 4)).Children(func() {
					ui.Text(tx.WireInspectorTotalRow()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(100))
					if showCalls {
						ui.Textf("%d", totCalls).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Width(38), s.TextAlign(s.End))
					}
					if showTokens {
						ui.Text(totTokSummary).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.75)), s.SingleLine(true), s.Width(132), s.TextAlign(s.End))
					}
					ui.Text(totCacheTxt).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(totCacheTone), s.SingleLine(true), s.Width(44), s.TextAlign(s.End))
					totCostEl := ui.Text(totCostStr).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(totCostTone), s.SingleLine(true), s.Width(60), s.TextAlign(s.End))
					if diag.HasUnpricedModels && !diag.AllUnpriced {
						totCostEl.Tooltip(tx.WireInspectorWhatIfHintPartial())
					}
				})
			})
		})
	}, func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(hairline))
		ui.Box().Style(s.Width(s.Fill), s.Padding(7, 13)).Children(func() {
			ui.Text(tx.WireInspectorNoModelUsage()).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Text.Alpha(0.50)), s.SingleLine(true))
		})
	})
}

func (c *Controller) renderTelemetryWhatIfSection(args telemetryCardArgs, diag agentproto.CodexWireDiagnostics) {
	p := args.p
	hairline := args.hairline
	tx := args.tx
	blk := args.blk
	st := live.Of(args.st)
	snap := live.Of(args.snap)
	mono := live.Of(args.mono)
	tight := args.paneW > 0 && args.paneW < 470
	live.Show(func() bool { return len(snap().SingleModelEstimates) > 0 }, func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(hairline))
		ui.Column().Key("wire-whatif-sec-"+blk.ID).Style(s.Width(s.Fill), s.Padding(6, 9, 8, 9), s.Gap(2)).Children(func() {
			lowest := live.Of(func() agentproto.CodexWireSingleModelEstimate {
				lowest := snap().SingleModelEstimates[0]
				for _, est := range snap().SingleModelEstimates[1:] {
					if est.EstCostUSD < lowest.EstCostUSD {
						lowest = est
					}
				}
				return lowest
			})
			hdrBtn := ui.ButtonBase().Key("wire-whatif-toggle-"+blk.ID).Style(s.Width(s.Fill), s.Radius(5), s.Padding(2, 4)).
				Label(tx.WireInspectorWhatIfTitle())
			hdrBtn.Style(s.Hover(s.Background(p.Hover)))
			hdrBtn.Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
					chevTone := live.Of(func() s.Color {
						if !st().whatIfCollapsed {
							return p.Accent
						}
						return p.Text.Alpha(0.45)
					})
					ui.Box().Style(s.Width(10), s.Height(12), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						live.Show(func() bool { return st().whatIfCollapsed }, func() {
							kit.WSChevronRightIcon.View(10, chevTone)
						}, func() {
							kit.WSChevronDownIcon.View(10, chevTone)
						})
					})
					ui.Text(tx.WireInspectorWhatIfTitle()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text.Alpha(0.76)), s.SingleLine(true), s.Shrink(1), s.MinWidth(0), s.Ellipsis("…"))
					ui.Box().Style(s.Grow(1), s.MinWidth(0))
					live.Show(func() bool { return st().whatIfCollapsed }, func() {
						ui.Text(live.Of(func() string {
							return tx.WireInspectorWhatIfLowestFmt(formatUSD(lowest().EstCostUSD), formatModelShort(lowest().Model))
						})).
							Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.50)), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
					}, func() {
						if diag.HasUnpricedModels || diag.AllUnpriced {
							ui.Text(tx.WireInspectorWhatIfHintPartial()).Style(s.FontSize(kit.FontMicro), s.TextColor(p.Warning.Alpha(0.85)), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
						} else {
							ui.Text(tx.WireInspectorWhatIfHintAll()).Style(s.FontSize(kit.FontMicro), s.TextColor(p.Text.Alpha(0.42)), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
						}
					})
				})
			})
			hdrBtn.OnClick(func() {
				st().whatIfCollapsed = !st().whatIfCollapsed
			})

			live.Show(func() bool { return !st().whatIfCollapsed }, func() {
				showDelta := !diag.HasUnpricedModels && !diag.AllUnpriced
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Padding(2, 4, 2, 4)).Children(func() {
					ui.Text(tx.WireInspectorColModel()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.42)), s.SingleLine(true), s.Grow(1), s.MinWidth(80))
					ui.Text(tx.WireInspectorWhatIfColEst()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.42)), s.SingleLine(true), s.Width(64), s.TextAlign(s.End))
					if !tight {
						ui.Text(tx.WireInspectorWhatIfColUnit()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.42)), s.SingleLine(true), s.Width(52), s.TextAlign(s.End))
					}
					if showDelta {
						ui.Text(tx.WireInspectorWhatIfColCompare()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.42)), s.SingleLine(true), s.Width(104), s.TextAlign(s.End)).Tooltip(tx.WireInspectorWhatIfCompareTooltip())
					}
				})

				live.View(func() {
					for i, est := range live.Read(func() []agentproto.CodexWireSingleModelEstimate { return snap().SingleModelEstimates }) {
						mName := formatModelShort(est.Model)
						ui.Row().Key(fmt.Sprintf("wire-whatif-row-%s-%d", blk.ID, i)).Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Padding(2, 4)).Children(func() {
							ui.Text(mName).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(80))
							ui.Text(formatUSD(est.EstCostUSD)).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Width(64), s.TextAlign(s.End))
							if !tight {
								ui.Text(formatUnitUSD(est.CostPer1MTokens)).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.50)), s.SingleLine(true), s.Width(52), s.TextAlign(s.End))
							}
							if showDelta && est.HasDelta {
								var cmpTxt string
								cmpTone := p.Text.Alpha(0.42)
								switch {
								case est.DeltaUSD > 0.005:
									cmpTxt = tx.WireInspectorWhatIfMixSavedFmt(fmt.Sprintf("%.0f", math.Abs(est.DeltaPct)))
									cmpTone = p.Success
								case est.DeltaUSD < -0.005:
									cmpTxt = tx.WireInspectorWhatIfSoloCheaperFmt(fmt.Sprintf("%.0f", math.Abs(est.DeltaPct)))
									cmpTone = p.Warning
								default:
									cmpTxt = tx.WireInspectorWhatIfSame()
								}
								ui.Text(cmpTxt).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(cmpTone), s.SingleLine(true), s.Width(104), s.TextAlign(s.End))
							}
						})
					}
				})
			})
		})
	})
}

// filterTab is one of the filters over the list of turns.
type filterTab struct {
	id, label, tip string
	count          int
}

func (st *SessionState) filterTabs(tx locales.Messages, turns []agentproto.CodexWireTurnSummary) []filterTab {
	tabs := []filterTab{
		{id: "", label: tx.WireInspectorFilterAllTurns(), tip: tx.WireInspectorFilterAllTooltip()},
		{id: "low_cache", label: tx.WireInspectorFilterLowCache(), tip: tx.WireInspectorFilterLowCacheTooltip()},
		{id: "switched", label: tx.WireInspectorFilterSwitched(), tip: tx.WireInspectorFilterSwitchedTooltip()},
		{id: "compaction", label: tx.WireInspectorFilterHasCompaction(), tip: tx.WireInspectorFilterCompactionTooltip()},
		{id: "dev", label: tx.WireInspectorFilterHasDev(), tip: tx.WireInspectorFilterDevTooltip()},
		{id: "spike", label: tx.WireInspectorFilterHighDelta(), tip: tx.WireInspectorFilterSpikeTooltip()},
	}
	for _, t := range turns {
		if !turnMatchesModel(t, st.ModelFilter) {
			continue
		}
		for i := range tabs {
			if tabs[i].id == "" || turnMatchesFilter(t, tabs[i].id) {
				tabs[i].count++
			}
		}
	}
	return tabs
}

func (st *SessionState) foldAll() {
	clear(st.ExpandedTurns)
	clear(st.ExpandedGroups)
	clear(st.ExpandedEntries)
}

// renderFilterTabs is the line over the list of turns: its filters, the model it
// is narrowed to, and what folds all that is open.
func (c *Controller) renderFilterTabs(
	p kit.Palette, tx locales.Messages, blk func() BlockRef,
	st *SessionState, turns func() []agentproto.CodexWireTurnSummary, paneW float32,
) {
	id, mono := ui.Untrack(blk).ID, live.Of(c.host.MonoFontFamily)
	tight := paneW > 0 && paneW < 420
	ui.Row().Key("wire-filter-row-"+id).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Box().Key("wire-filter-scroll-wrap-"+id).Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Width(s.Fill)).Key("wire-filter-scroll-"+id).TrackScroll(&st.filterScroll).ScrollbarAxes(false, false).Children(func() {
				ui.Row().Style(s.Gap(kit.MapBoolFloat(tight, 10, 13)), s.Align(s.Center)).Children(func() {
					live.Each(func() []filterTab { return st.filterTabs(tx, turns()) }, func(f filterTab) string { return f.id }, func(_ string, f func() filterTab) {
						st.filterTab(p, id, mono, f)
					})
				})
			})
			edge := func(name string, width float32, side s.Attr, from, to s.Color, more func() float32) {
				live.Show(func() bool { return more() > 2 }, func() {
					ui.Box().Key("wire-filter-fade-"+name+"-"+id).Style(s.Position(s.Absolute), side, s.Top(0), s.Bottom(0), s.Width(width),
						ui.GradientFill(ui.LinearGradient{Angle: 90, From: from, To: to})).IgnoreInput(true)
				})
			}
			edge("l", 14, s.Left(0), p.Canvas, p.Canvas.Alpha(0), func() float32 { return st.filterScroll.X() })
			edge("r", 20, s.Right(0), p.Canvas.Alpha(0), p.Canvas, func() float32 { return st.filterScroll.MaxX() - st.filterScroll.X() })
		})
		live.Show(func() bool { return st.ModelFilter != "" }, func() {
			label := live.Of(func() string { return formatModelShort(st.ModelFilter) + " ×" })
			ui.ButtonBase().Key("wire-clear-model-"+id).Style(s.Height(20), s.Padding(0, 7), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.Accent.Alpha(0.12)), s.BorderWidth(0.5), s.BorderColor(p.Accent.Alpha(0.28))).
				Label(label).Tooltip(tx.WireInspectorClearModelFilter()).OnClick(func() { st.ModelFilter = "" }).Children(func() {
				ui.Text(label).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent), s.SingleLine(true), s.MaxWidth(140), s.Ellipsis("…"))
			})
		})
		live.Show(func() bool {
			return len(st.ExpandedTurns) > 0 || len(st.ExpandedGroups) > 0 || len(st.ExpandedEntries) > 0
		}, func() {
			st.foldAllButton(p, tx, id, tight)
		})
	})
}

func (st *SessionState) filterTab(p kit.Palette, block string, mono func() string, f func() filterTab) {
	now := ui.Untrack(f)
	active := live.Of(func() bool { return st.FilterMode == now.id })
	btn := ui.ButtonBase().Key("wire-flt-"+block+"-"+now.id).Style(s.NoShrink(true), s.Padding(2, 1, 0, 1)).
		Label(live.Of(func() string { return fmt.Sprintf("%s %d", now.label, f().count) })).Tooltip(now.tip).AccessSelected(active).
		OnClick(func() { st.FilterMode = now.id })
	over := kit.Over(btn)
	tone := func(on, hovered, off s.Color) func() s.Color {
		return live.Of(func() s.Color {
			switch {
			case active():
				return on
			case over():
				return hovered
			}
			return off
		})
	}
	weight := live.Style(func() s.Attr {
		if active() {
			return s.FontWeight(kit.WeightStrong)
		}
		return s.FontWeight(kit.WeightMedium)
	})
	btn.Children(func() {
		ui.Column().Style(s.Gap(5), s.Align(s.Stretch)).Children(func() {
			ui.Row().Style(s.Gap(4), s.Align(s.Baseline)).Children(func() {
				ui.Text(now.label).Style(s.FontSize(kit.FontLabel), weight, s.TextColor(tone(p.Text, p.Text.Alpha(0.85), p.Text.Alpha(0.54))), s.SingleLine(true))
				ui.Text(live.Of(func() string { return strconv.Itoa(f().count) })).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), weight,
					s.TextColor(tone(p.Accent, p.Text.Alpha(0.55), p.Text.Alpha(0.36))), s.SingleLine(true))
			})
			ui.Box().Style(s.Width(s.Fill), s.Height(2), s.Radius(1), s.Background(tone(p.Accent, s.Color{}, s.Color{})))
		})
	})
}

func (st *SessionState) foldAllButton(p kit.Palette, tx locales.Messages, block string, tight bool) {
	btn := ui.ButtonBase().Key("wire-collapse-all-"+block).Style(s.Height(22), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
		Label(tx.WireInspectorCollapseAll()).Tooltip(tx.WireInspectorCollapseAll()).OnClick(st.foldAll)
	over, down := kit.Over(btn), kit.Down(btn)
	ink := live.Of(func() s.Color {
		if over() || down() {
			return p.Text
		}
		return p.Text.Alpha(0.52)
	})
	if tight {
		btn.Style(s.Width(22)).Children(func() { kit.CollapseAllIcon.StandardView(ink) })
		return
	}
	btn.Style(s.Padding(0, 6)).Children(func() {
		ui.Text(tx.WireInspectorCollapseAll()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(ink), s.SingleLine(true))
	})
}
