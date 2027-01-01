package wireinspector

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// RenderBlock renders the restrained, high-craft macOS Codex Wire Inspector split pane.
func (c *Controller) RenderBlock(
	ctx *ui.Context, t *ui.Theme, p kit.Palette, _ kit.UIMetrics, blk BlockRef, fadeContent bool, paneW float32,
) {
	tx := c.host.Tx(ctx)
	sessID := blk.OwnerSessionID
	if sessID == "" {
		sessID = blk.SessionID
	}
	eng, hasSess := c.host.SessionEngine(sessID)
	if !hasSess || !SupportsEngine(eng) {
		ui.Column(ctx.Key("wire-empty-noncodex-" + blk.ID)).Fill().Center().Padding(24).Children(func() {
			ui.Text(ctx, tx.WireInspectorEmptyCodexOnly()).FontSize(kit.FontBody).TextColor(p.Muted)
		})
		return
	}

	st := c.EnsureState(sessID)
	if !st.LoadedOnce && !st.Loading {
		c.FetchTrace(sessID, true)
	}
	snap := st.Snapshot
	turns := buildEffectiveTurns(snap)
	mono := c.host.MonoFontFamily()
	dark := t != nil && t.Dark
	hairline := p.Border.Alpha(0.75)
	if !dark {
		hairline = p.Text.Alpha(0.085)
	}

	root := ui.Column(ctx.Key("wire-root-" + blk.ID)).Fill().MinHeight(0).MinWidth(0)
	if fadeContent {
		kit.DimPane(ctx, root, 0.75)
	}
	root.Children(func() {
		ui.Column(ctx.Key("wire-hdr-"+blk.ID)).FillWidth().Padding(10, 14, 0, 14).Gap(10).Shrink(0).Children(func() {
			c.renderTelemetryCard(ctx, telemetryCardArgs{dark: dark, p: p, hairline: hairline, tx: tx, blk: blk, st: st, snap: snap, sessID: sessID, mono: mono, paneW: paneW, engine: eng})
			c.renderFilterTabs(ctx, p, tx, blk, st, turns, paneW)
		})

		ui.Box(ctx).FillWidth().Height(0.5).Shrink(0).Background(hairline)

		c.renderTurnStream(ctx, rowDrawCtx{
			dark: dark, p: p, hairline: hairline, tx: tx, blk: blk, st: st, mono: mono, paneW: paneW,
		}, turns)
		if !c.host.IsRightPanelSubBlock(blk.ID) {
			c.host.RenderSelectionOverlay(ctx, root, t, p, tx, blk.ID, "wire-"+blk.ID)
		}
	})
}

type telemetryCardArgs struct {
	dark     bool
	p        kit.Palette
	hairline ui.Color
	tx       locales.Messages
	blk      BlockRef
	st       *SessionState
	snap     agentproto.CodexWireTraceSnapshot
	sessID   string
	mono     string
	paneW    float32
	engine   string
}

type telemetryTotals struct {
	calls       int
	inTok       int64
	uncachedTok int64
	cachedTok   int64
	outTok      int64
	cacheRate   float64
	hasCache    bool
}

func (c *Controller) renderTelemetryCard(ctx *ui.Context, args telemetryCardArgs) {
	p, hairline, blk, snap := args.p, args.hairline, args.blk, args.snap
	cardBorder := p.Border

	var tot telemetryTotals
	for _, ms := range snap.ModelStats {
		tot.calls += ms.Calls
		tot.inTok += ms.InputTokens
		tot.uncachedTok += ms.UncachedInputTokens
		tot.cachedTok += ms.CachedInputTokens
		tot.outTok += ms.OutputTokens
	}
	tot.hasCache = tot.inTok > 0
	if tot.hasCache {
		tot.cacheRate = float64(tot.cachedTok) / float64(tot.inTok)
	}
	diag := resolveTelemetryDiagnostics(snap)

	ui.Column(ctx.Key("wire-telemetry-card-"+blk.ID)).FillWidth().Radius(10).
		Background(p.SurfaceRaised).Border(0.5, cardBorder).Children(func() {
		c.renderTelemetryUtilityRow(ctx, args, diag)
		ui.Box(ctx).FillWidth().Height(0.5).Background(hairline)
		c.renderTelemetryKPIStrip(ctx, args, diag, tot)
		c.renderTelemetryModelTable(ctx, args, diag, tot)
		c.renderTelemetryWhatIfSection(ctx, args, diag)
	})
}

func resolveTelemetryDiagnostics(snap agentproto.CodexWireTraceSnapshot) agentproto.CodexWireDiagnostics {
	diag := snap.Diagnostics
	if len(snap.ModelStats) == 0 {
		return diag
	}
	var pTok, aTok int64
	hasUnpriced := false
	for _, ms := range snap.ModelStats {
		tok := ms.InputTokens + ms.OutputTokens
		if tok <= 0 {
			continue
		}
		aTok += tok
		if ms.CostUSD > 0 || (ms.CostSource != "" && ms.CostSource != "unpriced") {
			pTok += tok
		} else {
			hasUnpriced = true
		}
	}
	if aTok == 0 {
		return diag
	}
	diag.PricedTokenShare = float64(pTok) / float64(aTok)
	diag.AllUnpriced = pTok == 0
	diag.HasUnpricedModels = hasUnpriced && pTok > 0
	return diag
}

func (c *Controller) renderTelemetryUtilityRow(ctx *ui.Context, args telemetryCardArgs, diag agentproto.CodexWireDiagnostics) {
	p, tx, blk, st, snap, mono := args.p, args.tx, args.blk, args.st, args.snap, args.mono
	tight := args.paneW > 0 && args.paneW < 500
	ui.Row(ctx.Key("wire-util-row-"+blk.ID)).FillWidth().Padding(6, 12, 5, 12).Gap(6).AlignItems(ui.Center).Children(func() {
		threadLabel := snap.ThreadID
		if runes := []rune(threadLabel); len(runes) > 8 {
			threadLabel = string(runes[:8])
		}
		if threadLabel == "" {
			threadLabel = "codex"
		}
		tidBtn := ui.ButtonBase(ctx.Key("wire-tid-"+blk.ID)).Height(20).Padding(0, 5).Radius(4).Center().Shrink(0).
			Label(threadLabel)
		if snap.RolloutPath != "" {
			tidBtn.Tooltip(snap.RolloutPath)
		}
		if tidBtn.Pressed() {
			tidBtn.Background(p.Pressed)
		} else if tidBtn.Hovered() {
			tidBtn.Background(p.Hover)
		}
		tidBtn.Children(func() {
			ui.Text(ctx, threadLabel).Font(mono).FontSize(kit.FontCaption).TextColor(p.Text.Alpha(0.50)).SingleLine()
		})
		tidBtn.OnClick(func() {
			copyVal := snap.RolloutPath
			if copyVal == "" {
				copyVal = snap.ThreadID
			}
			if copyVal != "" {
				ctx.Services().WriteClipboard(copyVal)
				c.host.QueueToast("info", tx.WireInspectorCopied(), kit.RemotePathBase(copyVal))
			}
		})

		if snap.CompactionCount > 0 {
			cmpActive := st.FilterMode == "compaction"
			cmpBg := p.Danger.Alpha(0.10)
			if cmpActive {
				cmpBg = p.Danger.Alpha(0.18)
			}
			cmpBtn := ui.ButtonBase(ctx.Key("wire-compaction-chip-"+blk.ID)).Padding(1, 6).Radius(4).Shrink(0).
				Label(tx.WireInspectorCompactionsFmt(snap.CompactionCount)).
				Tooltip(tx.WireInspectorCompactionsTooltip()).AccessSelected(cmpActive)
			cmpBtn.Background(cmpBg)
			if cmpActive {
				cmpBtn.Border(0.5, p.Danger.Alpha(0.45))
			}
			cmpBtn.Children(func() {
				ui.Text(ctx, tx.WireInspectorCompactionsFmt(snap.CompactionCount)).
					FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(p.Danger).SingleLine()
			})
			cmpBtn.OnClick(func() {
				if st.FilterMode == "compaction" {
					st.FilterMode = ""
				} else {
					st.FilterMode = "compaction"
				}
				ctx.Services().Invalidate()
			})
		}

		if !tight && diag.ModelSwitchCount > 0 {
			swActive := st.FilterMode == "switched"
			swTone := p.Info
			if diag.SwitchCacheDrops > 0 {
				swTone = p.Warning
			}
			swLbl := tx.WireInspectorSwitchesFmt(diag.ModelSwitchCount)
			swBg := swTone.Alpha(0.10)
			if swActive {
				swBg = swTone.Alpha(0.18)
			}
			swBtn := ui.ButtonBase(ctx.Key("wire-switches-chip-"+blk.ID)).Padding(1, 6).Radius(4).Background(swBg).Shrink(0).
				Label(swLbl).AccessSelected(swActive)
			if diag.SwitchCacheDrops > 0 {
				swBtn.Tooltip(tx.WireInspectorSwitchCacheDropTooltipFmt(diag.SwitchCacheDrops))
			} else {
				swBtn.Tooltip(tx.WireInspectorSwitchesTooltip())
			}
			if swActive {
				swBtn.Border(0.5, swTone.Alpha(0.45))
			}
			swBtn.Children(func() {
				ui.Text(ctx, swLbl).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(swTone).SingleLine()
			})
			swBtn.OnClick(func() {
				if st.FilterMode == "switched" {
					st.FilterMode = ""
				} else {
					st.FilterMode = "switched"
				}
				ctx.Services().Invalidate()
			})
		}

		if !tight && diag.LowCacheTurnCount > 0 {
			lcActive := st.FilterMode == "low_cache"
			lcLbl := tx.WireInspectorLowCacheFmt(fmt.Sprintf("%d", diag.LowCacheTurnCount))
			lcBg := p.Warning.Alpha(0.12)
			if lcActive {
				lcBg = p.Warning.Alpha(0.20)
			}
			lcBtn := ui.ButtonBase(ctx.Key("wire-lowcache-chip-"+blk.ID)).Padding(1, 6).Radius(4).Background(lcBg).Shrink(0).
				Label(lcLbl).Tooltip(tx.WireInspectorLowCacheTooltip()).AccessSelected(lcActive)
			if lcActive {
				lcBtn.Border(0.5, p.Warning.Alpha(0.45))
			}
			lcBtn.Children(func() {
				ui.Text(ctx, lcLbl).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(p.Warning).SingleLine()
			})
			lcBtn.OnClick(func() {
				if st.FilterMode == "low_cache" {
					st.FilterMode = ""
				} else {
					st.FilterMode = "low_cache"
				}
				ctx.Services().Invalidate()
			})
		}

		ui.Box(ctx).Grow(1).MinWidth(0)

		c.renderTelemetryToolbarActions(ctx, args)
	})
}

func (c *Controller) renderTelemetryToolbarActions(ctx *ui.Context, args telemetryCardArgs) {
	p, tx, blk, st, snap, sessID, mono := args.p, args.tx, args.blk, args.st, args.snap, args.sessID, args.mono
	compactSort := args.paneW > 0 && args.paneW < 340
	ui.Row(ctx.Key("wire-hdr-actions-" + blk.ID)).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
		sortMode := st.SortMode
		if sortMode == "" && !st.newestFirst {
			sortMode = "oldest"
		}
		var sortGlyph, sortLbl string
		switch sortMode {
		case "cost":
			sortGlyph, sortLbl = "$", tx.WireInspectorSortCost()
		case "low_cache":
			sortGlyph, sortLbl = "%", tx.WireInspectorSortLowCache()
		case "oldest":
			sortGlyph, sortLbl = "↑", tx.WireInspectorSortOldest()
		default:
			sortGlyph, sortLbl = "↓", tx.WireInspectorSortNewest()
		}
		sortBtn := ui.ButtonBase(ctx.Key("wire-order-"+blk.ID)).Height(22).Padding(0, 6).Radius(5).Center().Shrink(0).
			Label(sortLbl).Tooltip(sortLbl)
		sortTone := p.Text.Alpha(0.50)
		if sortMode == "cost" || sortMode == "low_cache" {
			sortTone = p.Accent
		}
		if sortBtn.Pressed() {
			sortBtn.Background(p.Pressed)
			sortTone = p.Text
		} else if sortBtn.Hovered() {
			sortBtn.Background(p.Hover)
			sortTone = p.Text
		}
		sortBtn.Children(func() {
			ui.Row(ctx).Gap(3).AlignItems(ui.Center).Children(func() {
				ui.Text(ctx, sortGlyph).Font(mono).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(sortTone).SingleLine()
				if !compactSort {
					ui.Text(ctx, sortLbl).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(sortTone).SingleLine()
				}
			})
		})
		currentSort := sortMode
		if currentSort == "" {
			currentSort = "newest"
		}
		sortBtn.Menu(func(m *ui.Menu) {
			for _, item := range []struct {
				mode  string
				label string
			}{
				{"newest", tx.WireInspectorSortNewest()},
				{"oldest", tx.WireInspectorSortOldest()},
				{"cost", tx.WireInspectorSortCost()},
				{"low_cache", tx.WireInspectorSortLowCache()},
			} {
				mode := item.mode
				if m.Item(item.label).Checked(currentSort == mode).Chosen() {
					st.SortMode = mode
					st.newestFirst = mode != "oldest"
					ctx.Services().Invalidate()
				}
			}
		})

		copySumBtn := ui.ButtonBase(ctx.Key("wire-copy-summary-"+blk.ID)).Size(22, 22).Radius(5).Center().Shrink(0).
			Label(tx.WireInspectorCopySummary()).Tooltip(tx.WireInspectorCopySummary())
		copyTone := p.Text.Alpha(0.46)
		if copySumBtn.Pressed() {
			copySumBtn.Background(p.Pressed)
			copyTone = p.Text
		} else if copySumBtn.Hovered() {
			copySumBtn.Background(p.Hover)
			copyTone = p.Text
		}
		copySumBtn.Children(func() {
			kit.CopyIcon.StandardView(ctx, copyTone)
		})
		copySumBtn.OnClick(func() {
			ctx.Services().WriteClipboard(formatSummaryReport(snap, args.engine))
			c.host.QueueToast("info", tx.WireInspectorSummaryCopied(), "")
		})

		refTip := tx.WireInspectorRefresh()
		refTone := p.Text.Alpha(0.46)
		if st.Loading {
			refTone = p.Accent
			refTip = tx.WireInspectorLoading()
		}
		refBtn := ui.ButtonBase(ctx.Key("wire-refresh-"+blk.ID)).Size(22, 22).Radius(5).Center().Shrink(0).
			Label(refTip).Tooltip(refTip)
		if refBtn.Pressed() {
			refBtn.Background(p.Pressed)
			refTone = p.Text
		} else if refBtn.Hovered() {
			refBtn.Background(p.Hover)
			refTone = p.Text
		}
		refBtn.Children(func() {
			if st.Loading {
				kit.RenderPixelOrbitSpinner(ctx, 12, args.dark, p, c.host.MotionDisabled(ctx))
				return
			}
			kit.RefreshIcon.StandardView(ctx, refTone)
		})
		refBtn.OnClick(func() {
			c.FetchTrace(sessID, true)
		})
	})
}

func (c *Controller) renderTelemetryKPIStrip(ctx *ui.Context, args telemetryCardArgs, diag agentproto.CodexWireDiagnostics, tot telemetryTotals) {
	p, tx, blk, snap, mono, paneW := args.p, args.tx, args.blk, args.snap, args.mono, args.paneW
	totCalls, totCacheRate, hasTotCache := tot.calls, tot.cacheRate, tot.hasCache
	tight := paneW > 0 && paneW < 420
	ui.Column(ctx.Key("wire-kpi-sec-"+blk.ID)).FillWidth().Padding(9, 13, 9, 13).Gap(8).Children(func() {
		ui.Row(ctx.Key("wire-kpi-row-" + blk.ID)).FillWidth().AlignItems(ui.Start).Gap(12).Children(func() {
			ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
				if diag.HasUnpricedModels && !diag.AllUnpriced {
					covPct := int(math.Round(diag.PricedTokenShare * 100.0))
					ui.Row(ctx).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Text(ctx, tx.WireInspectorColCost()).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Text.Alpha(0.48)).SingleLine().Shrink(0)
						ui.Text(ctx, "· "+tx.WireInspectorUnpricedCoverageFmt(fmt.Sprintf("%d", covPct))).
							FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Warning).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					})
				} else {
					ui.Text(ctx, tx.WireInspectorColCost()).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Text.Alpha(0.48)).SingleLine()
				}
				if len(snap.ModelStats) == 0 || diag.AllUnpriced {
					ui.Text(ctx, "—").Font(mono).FontSize(kit.FontHeading).FontFeatures("tnum").FontWeight(kit.WeightStrong).TextColor(p.Text.Alpha(0.35)).SingleLine()
					if diag.AllUnpriced {
						ui.Text(ctx, tx.WireInspectorUnpricedAll()).FontSize(kit.FontMicro).TextColor(p.Text.Alpha(0.46)).SingleLine()
					}
				} else {
					costEl := ui.Text(ctx, formatUSD(snap.TotalCostUSD)).Font(mono).FontSize(kit.FontHeading).FontFeatures("tnum").FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
					if diag.EffectiveCostPer1M > 0 {
						costEl.Tooltip(fmt.Sprintf("%s %s / 1M tokens", tx.WireInspectorColCost(), formatUnitUSD(diag.EffectiveCostPer1M)))
					}
					if diag.AvgCostPerTurnUSD > 0 {
						ui.Text(ctx, tx.WireInspectorCostPerTurnFmt(formatUSD(diag.AvgCostPerTurnUSD))).
							Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.46)).SingleLine().Shrink(1).MinWidth(0)
					}
				}
			})

			ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(ctx, tx.WireInspectorColCache()).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Text.Alpha(0.48)).SingleLine()
				cacheTxt := "—"
				cacheTone := p.Muted
				if hasTotCache {
					cacheTxt = fmt.Sprintf("%.1f%%", totCacheRate*100.0)
					cacheTone = CacheColor(totCacheRate, p)
				}
				cacheEl := ui.Text(ctx, cacheTxt).Font(mono).FontSize(kit.FontHeading).FontFeatures("tnum").FontWeight(kit.WeightStrong).TextColor(cacheTone).SingleLine()
				if totCalls > 0 && diag.AvgCallsPerTurn > 0 {
					cacheEl.Tooltip(tx.WireInspectorCallsPerTurnFmt(totCalls, fmt.Sprintf("%.1f", diag.AvgCallsPerTurn)))
				}
				if totCalls > 0 {
					sub := fmt.Sprintf("%d %s", totCalls, tx.WireInspectorColCalls())
					if diag.AvgCallsPerTurn > 0 && !tight {
						sub = tx.WireInspectorCallsPerTurnFmt(totCalls, fmt.Sprintf("%.1f", diag.AvgCallsPerTurn))
					}
					ui.Text(ctx, sub).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.46)).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
			})

			ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(ctx, tx.WireInspectorContextLabel()).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Text.Alpha(0.48)).SingleLine()
				if snap.ContextWindow > 0 {
					pct := float64(snap.CurrentTokens) / float64(snap.ContextWindow)
					ctxTone := p.Text
					if pct >= 0.85 {
						ctxTone = p.Danger
					} else if pct >= 0.70 {
						ctxTone = p.Warning
					}
					ui.Text(ctx, fmt.Sprintf("%.0f%%", pct*100.0)).Font(mono).FontSize(kit.FontHeading).FontFeatures("tnum").FontWeight(kit.WeightStrong).TextColor(ctxTone).SingleLine()
					ui.Text(ctx, fmt.Sprintf("%s / %s", formatTokensCompact(snap.CurrentTokens), formatTokensCompact(snap.ContextWindow))).
						Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.48)).SingleLine().Shrink(1).MinWidth(0)
				} else {
					ui.Text(ctx, "—").Font(mono).FontSize(kit.FontHeading).TextColor(p.Text.Alpha(0.35)).SingleLine()
				}
			})
		})

		if snap.ContextWindow > 0 {
			pct := float64(snap.CurrentTokens) / float64(snap.ContextWindow)
			fillPct := pct
			if fillPct > 1.0 {
				fillPct = 1.0
			}
			barTone := p.Accent
			if pct >= 0.85 {
				barTone = p.Danger
			} else if pct >= 0.70 {
				barTone = p.Warning
			}
			ui.Box(ctx.Key("wire-ctx-bar-" + blk.ID)).FillWidth().Height(3).Radius(1.5).Background(p.Text.Alpha(0.07)).Children(func() {
				fill := float32(fillPct)
				if snap.CurrentTokens > 0 && fill < 0.01 {
					fill = 0.01
				}
				ui.Row(ctx).FillWidth().Height(3).Children(func() {
					ui.Box(ctx).Basis(0).Grow(fill).Shrink(1).Height(3).Radius(1.5).Background(barTone)
					ui.Box(ctx).Basis(0).Grow(1 - fill).Shrink(1).Height(3)
				})
			})
		}
	})
}

func (c *Controller) renderTelemetryModelTable(ctx *ui.Context, args telemetryCardArgs, diag agentproto.CodexWireDiagnostics, tot telemetryTotals) {
	p, hairline, tx, blk, st, snap, mono := args.p, args.hairline, args.tx, args.blk, args.st, args.snap, args.mono
	totCalls, totUncached, totCached, totOut, totCacheRate := tot.calls, tot.uncachedTok, tot.cachedTok, tot.outTok, tot.cacheRate
	showCalls := args.paneW <= 0 || args.paneW >= 460
	showTokens := args.paneW <= 0 || args.paneW >= 420
	if len(snap.ModelStats) > 0 {
		ui.Box(ctx).FillWidth().Height(0.5).Background(hairline)
		ui.Column(ctx.Key("wire-models-sec-"+blk.ID)).FillWidth().Padding(7, 9, 9, 9).Gap(2).Children(func() {
			ui.Row(ctx).FillWidth().Gap(6).AlignItems(ui.Center).Padding(0, 4, 3, 4).Children(func() {
				ui.Text(ctx, tx.WireInspectorColModel()).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Text.Alpha(0.45)).SingleLine().Grow(1).MinWidth(100)
				if showCalls {
					ui.Text(ctx, tx.WireInspectorColCalls()).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Text.Alpha(0.45)).SingleLine().Width(38).TextAlign(ui.End)
				}
				if showTokens {
					ui.Text(ctx, tx.WireInspectorColTokens()).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Text.Alpha(0.45)).SingleLine().Width(132).TextAlign(ui.End)
				}
				ui.Text(ctx, tx.WireInspectorColCache()).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Text.Alpha(0.45)).SingleLine().Width(44).TextAlign(ui.End)
				ui.Text(ctx, tx.WireInspectorColCost()).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Text.Alpha(0.45)).SingleLine().Width(60).TextAlign(ui.End)
			})

			for i, ms := range snap.ModelStats {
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
				selected := st.ModelFilter == rowMS.Model
				rowTip := rowMS.Model + " · " + tx.WireInspectorModelFilterTooltip()
				if selected {
					rowTip = tx.WireInspectorClearModelFilter()
				}
				rowBtn := ui.ButtonBase(ctx.Key(fmt.Sprintf("wire-model-row-%s-%d", blk.ID, i))).
					FillWidth().Radius(5).Padding(2.5, 4).
					Label(displayModel).Tooltip(rowTip).
					AccessSelected(selected)
				if selected {
					rowBtn.Background(p.Accent.Alpha(0.10))
				} else if rowBtn.Pressed() {
					rowBtn.Background(p.Pressed)
				} else if rowBtn.Hovered() {
					rowBtn.Background(p.Hover)
				}
				rowBtn.Children(func() {
					ui.Row(ctx).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Row(ctx).Grow(1).MinWidth(100).Gap(5).AlignItems(ui.Center).Children(func() {
							barTone := ui.Color{}
							if selected {
								barTone = p.Accent
							}
							ui.Box(ctx).Size(2, 11).Radius(1).Background(barTone).Shrink(0)
							ui.Text(ctx, displayModel).Font(mono).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Text).
								SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						})
						if showCalls {
							ui.Text(ctx, fmt.Sprintf("%d", rowMS.Calls)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.54)).
								SingleLine().Width(38).TextAlign(ui.End)
						}
						if showTokens {
							ui.Text(ctx, tokSummary).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.54)).
								SingleLine().Width(132).TextAlign(ui.End)
						}
						ui.Text(ctx, cacheTxt).Font(mono).FontSize(kit.FontCaption).FontFeatures("tnum").FontWeight(kit.WeightStrong).TextColor(cacheTone).
							SingleLine().Width(44).TextAlign(ui.End)
						ui.Text(ctx, costStr).Font(mono).FontSize(kit.FontCaption).FontFeatures("tnum").FontWeight(kit.WeightMedium).TextColor(costTone).
							SingleLine().Width(60).TextAlign(ui.End)
					})
				})
				rowBtn.OnClick(func() {
					if st.ModelFilter == rowMS.Model {
						st.ModelFilter = ""
					} else {
						st.ModelFilter = rowMS.Model
					}
					ctx.Services().Invalidate()
				})
			}

			if len(snap.ModelStats) > 1 {
				ui.Box(ctx).FillWidth().Height(0.5).Margin(2, 0).Background(hairline)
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
				totCostStr := formatUSD(snap.TotalCostUSD)
				totCostTone := p.Text
				if diag.AllUnpriced {
					totCostStr = "—"
					totCostTone = p.Text.Alpha(0.32)
				}
				ui.Row(ctx.Key("wire-model-total-"+blk.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Padding(2, 4, 0, 4).Children(func() {
					ui.Text(ctx, tx.WireInspectorTotalRow()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Text).
						SingleLine().Grow(1).MinWidth(100)
					if showCalls {
						ui.Text(ctx, fmt.Sprintf("%d", totCalls)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").FontWeight(kit.WeightStrong).TextColor(p.Text).
							SingleLine().Width(38).TextAlign(ui.End)
					}
					if showTokens {
						ui.Text(ctx, totTokSummary).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").FontWeight(kit.WeightMedium).TextColor(p.Text.Alpha(0.75)).
							SingleLine().Width(132).TextAlign(ui.End)
					}
					ui.Text(ctx, totCacheTxt).Font(mono).FontSize(kit.FontCaption).FontFeatures("tnum").FontWeight(kit.WeightStrong).TextColor(totCacheTone).
						SingleLine().Width(44).TextAlign(ui.End)
					totCostEl := ui.Text(ctx, totCostStr).Font(mono).FontSize(kit.FontCaption).FontFeatures("tnum").FontWeight(kit.WeightStrong).TextColor(totCostTone).
						SingleLine().Width(60).TextAlign(ui.End)
					if diag.HasUnpricedModels && !diag.AllUnpriced {
						totCostEl.Tooltip(tx.WireInspectorWhatIfHintPartial())
					}
				})
			}
		})
	} else {
		ui.Box(ctx).FillWidth().Height(0.5).Background(hairline)
		ui.Box(ctx).FillWidth().Padding(7, 13).Children(func() {
			ui.Text(ctx, tx.WireInspectorNoModelUsage()).FontSize(kit.FontCaption).TextColor(p.Text.Alpha(0.50)).SingleLine()
		})
	}
}

func (c *Controller) renderTelemetryWhatIfSection(ctx *ui.Context, args telemetryCardArgs, diag agentproto.CodexWireDiagnostics) {
	p, hairline, tx, blk, st, snap, mono := args.p, args.hairline, args.tx, args.blk, args.st, args.snap, args.mono
	tight := args.paneW > 0 && args.paneW < 470
	if len(snap.SingleModelEstimates) > 0 {
		ui.Box(ctx).FillWidth().Height(0.5).Background(hairline)
		ui.Column(ctx.Key("wire-whatif-sec-"+blk.ID)).FillWidth().Padding(6, 9, 8, 9).Gap(2).Children(func() {
			lowest := snap.SingleModelEstimates[0]
			for _, est := range snap.SingleModelEstimates[1:] {
				if est.EstCostUSD < lowest.EstCostUSD {
					lowest = est
				}
			}
			hdrBtn := ui.ButtonBase(ctx.Key("wire-whatif-toggle-"+blk.ID)).FillWidth().Radius(5).Padding(2, 4).
				Label(tx.WireInspectorWhatIfTitle())
			if hdrBtn.Hovered() {
				hdrBtn.Background(p.Hover)
			}
			hdrBtn.Children(func() {
				ui.Row(ctx).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					chevTone := p.Text.Alpha(0.45)
					if !st.whatIfCollapsed {
						chevTone = p.Accent
					}
					ui.Box(ctx).Width(10).Height(12).Center().Shrink(0).Children(func() {
						if st.whatIfCollapsed {
							kit.WSChevronRightIcon.View(ctx, 10, chevTone)
						} else {
							kit.WSChevronDownIcon.View(ctx, 10, chevTone)
						}
					})
					ui.Text(ctx, tx.WireInspectorWhatIfTitle()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Text.Alpha(0.76)).
						SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
					ui.Box(ctx).Grow(1).MinWidth(0)
					if st.whatIfCollapsed {
						ui.Text(ctx, tx.WireInspectorWhatIfLowestFmt(formatUSD(lowest.EstCostUSD), formatModelShort(lowest.Model))).
							Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.50)).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					} else if diag.HasUnpricedModels || diag.AllUnpriced {
						ui.Text(ctx, tx.WireInspectorWhatIfHintPartial()).FontSize(kit.FontMicro).TextColor(p.Warning.Alpha(0.85)).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					} else {
						ui.Text(ctx, tx.WireInspectorWhatIfHintAll()).FontSize(kit.FontMicro).TextColor(p.Text.Alpha(0.42)).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					}
				})
			})
			hdrBtn.OnClick(func() {
				st.whatIfCollapsed = !st.whatIfCollapsed
				ctx.Services().Invalidate()
			})

			if !st.whatIfCollapsed {
				showDelta := !diag.HasUnpricedModels && !diag.AllUnpriced
				ui.Row(ctx).FillWidth().Gap(6).AlignItems(ui.Center).Padding(2, 4, 2, 4).Children(func() {
					ui.Text(ctx, tx.WireInspectorColModel()).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Text.Alpha(0.42)).SingleLine().Grow(1).MinWidth(80)
					ui.Text(ctx, tx.WireInspectorWhatIfColEst()).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Text.Alpha(0.42)).SingleLine().Width(64).TextAlign(ui.End)
					if !tight {
						ui.Text(ctx, tx.WireInspectorWhatIfColUnit()).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Text.Alpha(0.42)).SingleLine().Width(52).TextAlign(ui.End)
					}
					if showDelta {
						ui.Text(ctx, tx.WireInspectorWhatIfColCompare()).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Text.Alpha(0.42)).
							SingleLine().Width(104).TextAlign(ui.End).Tooltip(tx.WireInspectorWhatIfCompareTooltip())
					}
				})

				for i, est := range snap.SingleModelEstimates {
					mName := formatModelShort(est.Model)
					ui.Row(ctx.Key(fmt.Sprintf("wire-whatif-row-%s-%d", blk.ID, i))).FillWidth().Gap(6).AlignItems(ui.Center).Padding(2, 4).Children(func() {
						ui.Text(ctx, mName).Font(mono).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(80)
						ui.Text(ctx, formatUSD(est.EstCostUSD)).Font(mono).FontSize(kit.FontCaption).FontFeatures("tnum").FontWeight(kit.WeightStrong).TextColor(p.Text).
							SingleLine().Width(64).TextAlign(ui.End)
						if !tight {
							ui.Text(ctx, formatUnitUSD(est.CostPer1MTokens)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.50)).
								SingleLine().Width(52).TextAlign(ui.End)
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
							ui.Text(ctx, cmpTxt).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").FontWeight(kit.WeightStrong).TextColor(cmpTone).
								SingleLine().Width(104).TextAlign(ui.End)
						}
					})
				}
			}
		})
	}
}

func (c *Controller) renderFilterTabs(
	ctx *ui.Context, p kit.Palette, tx locales.Messages, blk BlockRef,
	st *SessionState, turns []agentproto.CodexWireTurnSummary, paneW float32,
) {
	var allN, lowCacheN, switchedN, devN, cmpN, spikeN int
	for _, t := range turns {
		if !turnMatchesModel(t, st.ModelFilter) {
			continue
		}
		allN++
		if turnMatchesFilter(t, "low_cache") {
			lowCacheN++
		}
		if turnMatchesFilter(t, "switched") {
			switchedN++
		}
		if turnMatchesFilter(t, "dev") {
			devN++
		}
		if turnMatchesFilter(t, "compaction") {
			cmpN++
		}
		if turnMatchesFilter(t, "spike") {
			spikeN++
		}
	}
	filters := []struct {
		id    string
		label string
		count int
		tip   string
	}{
		{"", tx.WireInspectorFilterAllTurns(), allN, tx.WireInspectorFilterAllTooltip()},
		{"low_cache", tx.WireInspectorFilterLowCache(), lowCacheN, tx.WireInspectorFilterLowCacheTooltip()},
		{"switched", tx.WireInspectorFilterSwitched(), switchedN, tx.WireInspectorFilterSwitchedTooltip()},
		{"compaction", tx.WireInspectorFilterHasCompaction(), cmpN, tx.WireInspectorFilterCompactionTooltip()},
		{"dev", tx.WireInspectorFilterHasDev(), devN, tx.WireInspectorFilterDevTooltip()},
		{"spike", tx.WireInspectorFilterHighDelta(), spikeN, tx.WireInspectorFilterSpikeTooltip()},
	}
	hasExpanded := len(st.ExpandedTurns) > 0 || len(st.ExpandedGroups) > 0 || len(st.ExpandedEntries) > 0
	tight := paneW > 0 && paneW < 420
	tabGap := float32(13)
	if tight {
		tabGap = 10
	}

	mono := c.host.MonoFontFamily()
	ui.Row(ctx.Key("wire-filter-row-" + blk.ID)).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Box(ctx.Key("wire-filter-scroll-wrap-" + blk.ID)).Grow(1).MinWidth(0).Children(func() {
			ui.ScrollHorizontal(ctx.Key("wire-filter-scroll-"+blk.ID)).FillWidth().TrackScroll(&st.filterScroll).ScrollbarAxes(false, false).Children(func() {
				ui.Row(ctx).Gap(tabGap).AlignItems(ui.Center).Children(func() {
					for _, f := range filters {
						flt := f
						active := st.FilterMode == flt.id
						tabBtn := ui.ButtonBase(ctx.Key("wire-flt-"+blk.ID+"-"+flt.id)).
							Shrink(0).Padding(2, 1, 0, 1).
							Label(fmt.Sprintf("%s %d", flt.label, flt.count)).Tooltip(flt.tip).AccessSelected(active)
						lblFg := p.Text.Alpha(0.54)
						cntFg := p.Text.Alpha(0.36)
						weight := kit.WeightMedium
						if active {
							lblFg = p.Text
							cntFg = p.Accent
							weight = kit.WeightStrong
						} else if tabBtn.Hovered() {
							lblFg = p.Text.Alpha(0.85)
							cntFg = p.Text.Alpha(0.55)
						}
						tabBtn.Children(func() {
							ui.Column(ctx).Gap(5).AlignItems(ui.Stretch).Children(func() {
								ui.Row(ctx).Gap(4).AlignItems(ui.Baseline).Children(func() {
									ui.Text(ctx, flt.label).FontSize(kit.FontLabel).FontWeight(weight).TextColor(lblFg).SingleLine()
									ui.Text(ctx, fmt.Sprintf("%d", flt.count)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").FontWeight(weight).TextColor(cntFg).SingleLine()
								})
								barColor := ui.Color{}
								if active {
									barColor = p.Accent
								}
								ui.Box(ctx).FillWidth().Height(2).Radius(1).Background(barColor)
							})
						})
						tabBtn.OnClick(func() {
							st.FilterMode = flt.id
							ctx.Services().Invalidate()
						})
					}
				})
			})
			fadeCol := p.Canvas
			if st.filterScroll.X > 2 {
				ui.Box(ctx.Key("wire-filter-fade-l-" + blk.ID)).Absolute().Left(0).Top(0).Bottom(0).Width(14).
					LinearGradient(ui.LinearGradient{Angle: 90, From: fadeCol, To: fadeCol.Alpha(0)}).IgnoreInput(true)
			}
			if st.filterScroll.MaxX-st.filterScroll.X > 2 {
				ui.Box(ctx.Key("wire-filter-fade-r-" + blk.ID)).Absolute().Right(0).Top(0).Bottom(0).Width(20).
					LinearGradient(ui.LinearGradient{Angle: 90, From: fadeCol.Alpha(0), To: fadeCol}).IgnoreInput(true)
			}
		})

		if st.ModelFilter != "" {
			chipLbl := formatModelShort(st.ModelFilter) + " ×"
			clrBtn := ui.ButtonBase(ctx.Key("wire-clear-model-"+blk.ID)).Height(20).Padding(0, 7).Radius(5).Center().Shrink(0).
				Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28)).
				Label(chipLbl).Tooltip(tx.WireInspectorClearModelFilter())
			clrBtn.Children(func() {
				ui.Text(ctx, chipLbl).Font(mono).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(p.Accent).SingleLine().
					MaxWidth(140).Ellipsis("…")
			})
			clrBtn.OnClick(func() {
				st.ModelFilter = ""
				ctx.Services().Invalidate()
			})
		}

		if hasExpanded {
			colBtn := ui.ButtonBase(ctx.Key("wire-collapse-all-" + blk.ID)).Height(22).Radius(5).Center().Shrink(0).
				Label(tx.WireInspectorCollapseAll()).Tooltip(tx.WireInspectorCollapseAll())
			if tight {
				colBtn.Size(22, 22)
			} else {
				colBtn.Padding(0, 6)
			}
			colFg := p.Text.Alpha(0.52)
			if colBtn.Pressed() {
				colBtn.Background(p.Pressed)
				colFg = p.Text
			} else if colBtn.Hovered() {
				colBtn.Background(p.Hover)
				colFg = p.Text
			}
			colBtn.Children(func() {
				if tight {
					kit.CollapseAllIcon.StandardView(ctx, colFg)
				} else {
					ui.Text(ctx, tx.WireInspectorCollapseAll()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(colFg).SingleLine()
				}
			})
			colBtn.OnClick(func() {
				clear(st.ExpandedTurns)
				clear(st.ExpandedGroups)
				clear(st.ExpandedEntries)
				ctx.Services().Invalidate()
			})
		}
	})
}
