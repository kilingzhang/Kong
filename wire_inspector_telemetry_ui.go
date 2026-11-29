package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"path/filepath"
)

// renderWireInspectorBlock renders the restrained, high-craft macOS Codex Wire Inspector split pane.
func (a *app) renderWireInspectorBlock(
	c *ui.Context, t *ui.Theme, p kit.Palette, _ kit.UIMetrics, blk *UIBlock, fadeContent bool, paneW float32,
) {
	tx := a.tx(c)
	sessID := blk.OwnerSessionID
	if sessID == "" {
		sessID = blk.SessionID
	}
	sess, hasSess := a.agentFindSession(sessID)
	if !hasSess || !supportsWireInspector(sess.EffectiveEngine()) {
		ui.Column(c.Key("wire-empty-noncodex-" + blk.ID)).Fill().Center().Padding(24).Children(func() {
			ui.Text(c, tx.WireInspectorEmptyCodexOnly()).FontSize(12.5).TextColor(p.Muted)
		})
		return
	}

	st := a.ensureWireInspectorUIState(sessID)
	if !st.loadedOnce && !st.loading {
		a.fetchCodexWireTrace(sessID, true)
	}
	snap := st.snapshot
	turns := buildEffectiveWireTurns(snap)
	mono := a.monoFontFamily()
	dark := t != nil && t.Dark
	hairline := p.Border.Alpha(0.75)
	if !dark {
		hairline = p.Text.Alpha(0.085)
	}

	root := ui.Column(c.Key("wire-root-" + blk.ID)).Fill().MinHeight(0).MinWidth(0)
	if fadeContent {
		root.Opacity(0.75)
	}
	root.Children(func() {
		// 1. Unified Telemetry Surface (KPI strip + Context progress bar + Per-Model Breakdown)
		ui.Column(c.Key("wire-hdr-"+blk.ID)).FillWidth().Padding(10, 14, 0, 14).Gap(10).Shrink(0).Children(func() {
			a.renderWireInspectorTelemetryCard(c, wireTelemetryCardArgs{dark: dark, p: p, hairline: hairline, tx: tx, blk: blk, st: st, snap: snap, sessID: sessID, mono: mono, paneW: paneW})

			// 2. Clean macOS Underline Filter Tabs + Collapse All
			a.renderWireInspectorFilterTabs(c, p, tx, blk, st, turns)
		})

		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(hairline)

		// 3. Flat Hairline-Divided Turn Stream (with elevated expanded Turn cards & vertical timeline)
		a.renderWireInspectorTurnStream(c, wireRowDrawCtx{
			dark: dark, p: p, hairline: hairline, tx: tx, blk: blk, st: st, mono: mono, paneW: paneW,
		}, turns)
		if a.rightPanelOwningSubBlock(blk.ID) == "" {
			a.renderPanelSelectionOverlay(c, root, panelSelectionOverlayArgs{t: t, p: p, tones: a.agentChatTones(t, p), tx: tx, blk: blk, surfaceKey: "wire-" + blk.ID})
		}
	})
}

type wireTelemetryCardArgs struct {
	dark     bool
	p        kit.Palette
	hairline ui.Color
	tx       locales.Messages
	blk      *UIBlock
	st       *wireInspectorUIState
	snap     agentproto.CodexWireTraceSnapshot
	sessID   string
	mono     string
	paneW    float32
}

type wireTelemetryTotals struct {
	calls       int
	inTok       int64
	uncachedTok int64
	cachedTok   int64
	outTok      int64
	cacheRate   float64
	hasCache    bool
}

func (a *app) renderWireInspectorTelemetryCard(c *ui.Context, args wireTelemetryCardArgs) {
	dark, p, hairline, blk, snap := args.dark, args.p, args.hairline, args.blk, args.snap
	compact := args.paneW > 0 && args.paneW < 470
	cardBorder := hairline
	if dark {
		cardBorder = p.Border
	}

	var tot wireTelemetryTotals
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
	diag := resolveWireTelemetryDiagnostics(snap)

	ui.Column(c.Key("wire-telemetry-card-"+blk.ID)).FillWidth().Radius(10).
		Background(p.SurfaceRaised).Border(0.5, cardBorder).Children(func() {
		a.renderWireTelemetryUtilityRow(c, args, diag, compact)
		ui.Box(c).FillWidth().Height(0.5).Background(hairline)
		a.renderWireTelemetryKPIStrip(c, args, diag, tot)
		a.renderWireTelemetryModelTable(c, args, diag, tot, compact)
		a.renderWireTelemetryWhatIfSection(c, args, diag, compact)
	})
}

func resolveWireTelemetryDiagnostics(snap agentproto.CodexWireTraceSnapshot) agentproto.CodexWireDiagnostics {
	diag := snap.Diagnostics
	if len(snap.ModelStats) > 0 && diag.PricedTokenShare == 0 && !diag.AllUnpriced && !diag.HasUnpricedModels {
		var pTok, aTok int64
		for _, ms := range snap.ModelStats {
			tok := ms.InputTokens + ms.OutputTokens
			aTok += tok
			if ms.CostUSD > 0 || (ms.CostSource != "" && ms.CostSource != "unpriced") {
				pTok += tok
			} else {
				diag.HasUnpricedModels = true
			}
		}
		if aTok > 0 {
			diag.PricedTokenShare = float64(pTok) / float64(aTok)
			if pTok == 0 {
				diag.AllUnpriced = true
			}
		}
	}
	return diag
}

func (a *app) renderWireTelemetryUtilityRow(c *ui.Context, args wireTelemetryCardArgs, diag agentproto.CodexWireDiagnostics, compact bool) {
	p, tx, blk, st, snap, mono := args.p, args.tx, args.blk, args.st, args.snap, args.mono
	// A. Utility Top Strip (Thread ID + Diagnostic Signals on left; sort + copy + refresh on right)
	ui.Row(c.Key("wire-util-row-"+blk.ID)).FillWidth().Padding(6, 12, 5, 12).Gap(6).AlignItems(ui.Center).Children(func() {
		threadLabel := snap.ThreadID
		if len(threadLabel) > 8 {
			threadLabel = threadLabel[:8]
		}
		if threadLabel == "" {
			threadLabel = "codex"
		}
		tidBtn := ui.ButtonBase(c.Key("wire-tid-"+blk.ID)).Height(20).Padding(0, 5).Radius(4).Center().Shrink(0).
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
			ui.Text(c, threadLabel).Font(mono).FontSize(10.5).TextColor(p.Text.Alpha(0.50)).SingleLine()
		})
		tidBtn.OnClick(func() {
			copyVal := snap.RolloutPath
			if copyVal == "" {
				copyVal = snap.ThreadID
			}
			if copyVal != "" {
				c.Services().WriteClipboard(copyVal)
				a.queueToast("info", tx.WireInspectorCopied(), filepath.Base(copyVal))
			}
		})

		if snap.CompactionCount > 0 {
			cmpBtn := ui.ButtonBase(c.Key("wire-badge-cmp-"+blk.ID)).Padding(1, 6).Radius(4).Background(p.Danger.Alpha(0.10)).Shrink(0).
				Label(tx.WireInspectorCompactionsFmt(fmt.Sprintf("%d", snap.CompactionCount)))
			cmpBtn.Children(func() {
				ui.Text(c, tx.WireInspectorCompactionsFmt(fmt.Sprintf("%d", snap.CompactionCount))).
					FontSize(10).FontWeight(600).TextColor(p.Danger).SingleLine()
			})
			cmpBtn.OnClick(func() {
				if st.filterMode == "compaction" {
					st.filterMode = ""
				} else {
					st.filterMode = "compaction"
				}
				c.Services().Invalidate()
			})
		}

		if !compact && diag.ModelSwitchCount > 0 {
			swTone := p.Info
			if diag.SwitchCacheDrops > 0 {
				swTone = p.Warning
			}
			swLbl := tx.WireInspectorSwitchesFmt(fmt.Sprintf("%d", diag.ModelSwitchCount))
			swBtn := ui.ButtonBase(c.Key("wire-badge-sw-"+blk.ID)).Padding(1, 6).Radius(4).Background(swTone.Alpha(0.10)).Shrink(0).
				Label(swLbl)
			if diag.SwitchCacheDrops > 0 {
				swBtn.Tooltip(fmt.Sprintf("%s (%d <50%% cache)", swLbl, diag.SwitchCacheDrops))
			}
			swBtn.Children(func() {
				ui.Text(c, swLbl).FontSize(10).FontWeight(600).TextColor(swTone).SingleLine()
			})
			swBtn.OnClick(func() {
				if st.filterMode == "switched" {
					st.filterMode = ""
				} else {
					st.filterMode = "switched"
				}
				c.Services().Invalidate()
			})
		}

		if !compact && diag.LowCacheTurnCount > 0 {
			lcLbl := tx.WireInspectorLowCacheFmt(fmt.Sprintf("%d", diag.LowCacheTurnCount))
			lcBtn := ui.ButtonBase(c.Key("wire-badge-lc-"+blk.ID)).Padding(1, 6).Radius(4).Background(p.Warning.Alpha(0.12)).Shrink(0).
				Label(lcLbl)
			lcBtn.Children(func() {
				ui.Text(c, lcLbl).FontSize(10).FontWeight(600).TextColor(p.Warning).SingleLine()
			})
			lcBtn.OnClick(func() {
				if st.filterMode == "low_cache" {
					st.filterMode = ""
				} else {
					st.filterMode = "low_cache"
				}
				c.Services().Invalidate()
			})
		}

		ui.Box(c).Grow(1).MinWidth(0)

		a.renderWireTelemetryToolbarActions(c, args)
	})
}

func (a *app) renderWireTelemetryToolbarActions(c *ui.Context, args wireTelemetryCardArgs) {
	p, tx, blk, st, snap, sessID, mono := args.p, args.tx, args.blk, args.st, args.snap, args.sessID, args.mono
	// Quiet borderless ghost toolbar actions
	ui.Row(c.Key("wire-hdr-actions-" + blk.ID)).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
		sortMode := st.sortMode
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
		sortBtn := ui.ButtonBase(c.Key("wire-order-"+blk.ID)).Height(22).Padding(0, 6).Radius(5).Center().Shrink(0).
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
			ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
				ui.Text(c, sortGlyph).Font(mono).FontSize(10.5).FontWeight(600).TextColor(sortTone).SingleLine()
				ui.Text(c, sortLbl).FontSize(10.5).FontWeight(500).TextColor(sortTone).SingleLine()
			})
		})
		sortBtn.OnClick(func() {
			switch sortMode {
			case "", "newest":
				st.sortMode = "cost"
				st.newestFirst = true
			case "cost":
				st.sortMode = "low_cache"
				st.newestFirst = true
			case "low_cache":
				st.sortMode = "oldest"
				st.newestFirst = false
			default:
				st.sortMode = ""
				st.newestFirst = true
			}
			c.Services().Invalidate()
		})

		copySumBtn := ui.ButtonBase(c.Key("wire-copy-summary-"+blk.ID)).Size(22, 22).Radius(5).Center().Shrink(0).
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
			kit.CopyIcon.StandardView(c, copyTone)
		})
		copySumBtn.OnClick(func() {
			c.Services().WriteClipboard(formatWireInspectorSummaryReport(snap))
			a.queueToast("info", tx.WireInspectorSummaryCopied(), "")
		})

		refBtn := ui.ButtonBase(c.Key("wire-refresh-"+blk.ID)).Size(22, 22).Radius(5).Center().Shrink(0).
			Label(tx.WireInspectorRefresh()).Tooltip(tx.WireInspectorRefresh())
		refTone := p.Text.Alpha(0.46)
		if refBtn.Pressed() {
			refBtn.Background(p.Pressed)
			refTone = p.Text
		} else if refBtn.Hovered() {
			refBtn.Background(p.Hover)
			refTone = p.Text
		}
		refBtn.Children(func() {
			kit.RefreshIcon.StandardView(c, refTone)
		})
		refBtn.OnClick(func() {
			a.fetchCodexWireTrace(sessID, true)
		})
	})
}

func (a *app) renderWireTelemetryKPIStrip(c *ui.Context, args wireTelemetryCardArgs, diag agentproto.CodexWireDiagnostics, tot wireTelemetryTotals) {
	p, tx, blk, snap, mono, paneW := args.p, args.tx, args.blk, args.snap, args.mono, args.paneW
	totCalls, totCacheRate, hasTotCache := tot.calls, tot.cacheRate, tot.hasCache
	// B. Balanced 3-Column Hero KPI Strip (Zero truncation at any split width!)
	ui.Column(c.Key("wire-kpi-sec-"+blk.ID)).FillWidth().Padding(9, 13, 9, 13).Gap(8).Children(func() {
		ui.Row(c.Key("wire-kpi-row-" + blk.ID)).FillWidth().AlignItems(ui.Start).Gap(12).Children(func() {
			// KPI 1: Cost + Saved / Pricing Coverage
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				if diag.HasUnpricedModels && !diag.AllUnpriced {
					covPct := int(math.Round(diag.PricedTokenShare * 100.0))
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.WireInspectorColCost()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.48)).SingleLine()
						ui.Text(c, "· "+tx.WireInspectorUnpricedCoverageFmt(fmt.Sprintf("%d", covPct))).
							FontSize(9.5).FontWeight(500).TextColor(p.Warning).SingleLine().Ellipsis("…")
					})
				} else {
					ui.Text(c, tx.WireInspectorColCost()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.48)).SingleLine()
				}
				if len(snap.ModelStats) == 0 || diag.AllUnpriced {
					ui.Text(c, "—").Font(mono).FontSize(15).FontFeatures("tnum").FontWeight(600).TextColor(p.Text.Alpha(0.35)).SingleLine()
					if diag.AllUnpriced {
						ui.Text(c, tx.WireInspectorUnpricedAll()).FontSize(10).TextColor(p.Text.Alpha(0.46)).SingleLine()
					}
				} else {
					ui.Text(c, formatWireUSD(snap.TotalCostUSD)).Font(mono).FontSize(15).FontFeatures("tnum").FontWeight(600).TextColor(p.Text).SingleLine()
					if diag.AvgCostPerTurnUSD > 0 {
						ui.Text(c, formatWireUSD(diag.AvgCostPerTurnUSD)+"/Turn").
							Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.46)).SingleLine()
					}
				}
			})

			// KPI 2: Cache Hit Rate + Call count & calls/turn density
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.WireInspectorColCache()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.48)).SingleLine()
				cacheTxt := "—"
				cacheTone := p.Muted
				if hasTotCache {
					cacheTxt = fmt.Sprintf("%.1f%%", totCacheRate*100.0)
					cacheTone = wireInspectorCacheColor(totCacheRate, p)
				}
				ui.Text(c, cacheTxt).Font(mono).FontSize(15).FontFeatures("tnum").FontWeight(600).TextColor(cacheTone).SingleLine()
				if totCalls > 0 {
					sub := fmt.Sprintf("%d %s", totCalls, tx.WireInspectorColCalls())
					if diag.AvgCallsPerTurn > 0 {
						sub = tx.WireInspectorCallsPerTurnFmt(fmt.Sprintf("%d", totCalls), fmt.Sprintf("%.1f", diag.AvgCallsPerTurn))
					}
					ui.Text(c, sub).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.46)).SingleLine().Ellipsis("…")
				}
			})

			// KPI 3: Context Window + Fill %
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.WireInspectorContextLabel()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.48)).SingleLine()
				if snap.ContextWindow > 0 {
					pct := float64(snap.CurrentTokens) / float64(snap.ContextWindow)
					if pct > 1.0 {
						pct = 1.0
					}
					ctxTone := p.Text
					if pct >= 0.85 {
						ctxTone = p.Danger
					} else if pct >= 0.70 {
						ctxTone = p.Warning
					}
					ui.Text(c, fmt.Sprintf("%.0f%%", pct*100.0)).Font(mono).FontSize(15).FontFeatures("tnum").FontWeight(600).TextColor(ctxTone).SingleLine()
					ui.Text(c, fmt.Sprintf("%s / %s", formatWireTokensCompact(snap.CurrentTokens), formatWireTokensCompact(snap.ContextWindow))).
						Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.48)).SingleLine()
				} else {
					ui.Text(c, "—").Font(mono).FontSize(15).TextColor(p.Text.Alpha(0.35)).SingleLine()
				}
			})
		})

		// Sleek 3px full-width context usage bar
		if snap.ContextWindow > 0 {
			pct := float64(snap.CurrentTokens) / float64(snap.ContextWindow)
			if pct > 1.0 {
				pct = 1.0
			}
			barTone := p.Accent
			if pct >= 0.85 {
				barTone = p.Danger
			} else if pct >= 0.65 {
				barTone = p.Warning
			}
			barW := max(float32(180), paneW-54)
			if paneW <= 0 {
				barW = 420
			}
			ui.Box(c.Key("wire-ctx-bar-" + blk.ID)).FillWidth().Height(3).Radius(1.5).Background(p.Text.Alpha(0.07)).Children(func() {
				fillW := barW * float32(pct)
				if fillW < 3 && snap.CurrentTokens > 0 {
					fillW = 3
				}
				ui.Box(c).Size(fillW, 3).Radius(1.5).Background(barTone)
			})
		}
	})

}

func (a *app) renderWireTelemetryModelTable(c *ui.Context, args wireTelemetryCardArgs, diag agentproto.CodexWireDiagnostics, tot wireTelemetryTotals, compact bool) {
	p, hairline, tx, blk, st, snap, mono := args.p, args.hairline, args.tx, args.blk, args.st, args.snap, args.mono
	totCalls, totUncached, totCached, totOut, totCacheRate := tot.calls, tot.uncachedTok, tot.cachedTok, tot.outTok, tot.cacheRate
	// C. Per-Model Breakdown Table (clickable rows filter Turn list by model!)
	if len(snap.ModelStats) > 0 {
		ui.Box(c).FillWidth().Height(0.5).Background(hairline)
		ui.Column(c.Key("wire-models-sec-"+blk.ID)).FillWidth().Padding(7, 9, 9, 9).Gap(2).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Padding(0, 4, 3, 4).Children(func() {
				ui.Text(c, tx.WireInspectorColModel()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.45)).SingleLine().Grow(1).MinWidth(100)
				if !compact {
					ui.Text(c, tx.WireInspectorColCalls()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.45)).SingleLine().Width(38).TextAlign(ui.End)
					ui.Text(c, tx.WireInspectorColTokens()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.45)).SingleLine().Width(116).TextAlign(ui.End)
				}
				ui.Text(c, tx.WireInspectorColCache()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.45)).SingleLine().Width(44).TextAlign(ui.End)
				ui.Text(c, tx.WireInspectorColCost()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.45)).SingleLine().Width(60).TextAlign(ui.End)
			})

			for i, ms := range snap.ModelStats {
				rowMS := ms
				cacheTone := wireInspectorCacheColor(rowMS.CacheHitRate, p)
				tokSummary := fmt.Sprintf("%s/%s/%s",
					formatWireTokensCompact(rowMS.UncachedInputTokens),
					formatWireTokensCompact(rowMS.CachedInputTokens),
					formatWireTokensCompact(rowMS.OutputTokens),
				)
				costStr, isPriced := formatWireOptionalUSD(rowMS.CostUSD, rowMS.CostSource)
				costTone := p.Text
				if !isPriced {
					costTone = p.Text.Alpha(0.32)
				}
				displayModel := formatWireModelShort(rowMS.Model)
				selected := st.modelFilter == rowMS.Model
				rowBtn := ui.ButtonBase(c.Key(fmt.Sprintf("wire-model-row-%s-%d", blk.ID, i))).
					FillWidth().Radius(5).Padding(2.5, 4).
					Label(displayModel).Tooltip(rowMS.Model + " · " + tx.WireInspectorModelFilterTooltip()).
					AccessSelected(selected)
				if selected {
					rowBtn.Background(p.Accent.Alpha(0.10))
				} else if rowBtn.Pressed() {
					rowBtn.Background(p.Pressed)
				} else if rowBtn.Hovered() {
					rowBtn.Background(p.Hover)
				}
				rowBtn.Children(func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Row(c).Grow(1).MinWidth(100).Gap(5).AlignItems(ui.Center).Children(func() {
							if selected {
								ui.Box(c).Size(2, 11).Radius(1).Background(p.Accent).Shrink(0)
							}
							ui.Text(c, displayModel).Font(mono).FontSize(10.5).FontWeight(500).TextColor(p.Text).
								SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						})
						if !compact {
							ui.Text(c, fmt.Sprintf("%d", rowMS.Calls)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.54)).
								SingleLine().Width(38).TextAlign(ui.End)
							ui.Text(c, tokSummary).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.54)).
								SingleLine().Width(116).TextAlign(ui.End)
						}
						ui.Text(c, fmt.Sprintf("%.1f%%", rowMS.CacheHitRate*100.0)).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(600).TextColor(cacheTone).
							SingleLine().Width(44).TextAlign(ui.End)
						ui.Text(c, costStr).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(500).TextColor(costTone).
							SingleLine().Width(60).TextAlign(ui.End)
					})
				})
				rowBtn.OnClick(func() {
					if st.modelFilter == rowMS.Model {
						st.modelFilter = ""
					} else {
						st.modelFilter = rowMS.Model
					}
					c.Services().Invalidate()
				})
			}

			if len(snap.ModelStats) > 1 {
				ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(hairline)
				totCacheTone := wireInspectorCacheColor(totCacheRate, p)
				totTokSummary := fmt.Sprintf("%s/%s/%s",
					formatWireTokensCompact(totUncached),
					formatWireTokensCompact(totCached),
					formatWireTokensCompact(totOut),
				)
				totCostStr := formatWireUSD(snap.TotalCostUSD)
				totCostTone := p.Text
				if diag.AllUnpriced {
					totCostStr = "—"
					totCostTone = p.Text.Alpha(0.32)
				}
				ui.Row(c.Key("wire-model-total-"+blk.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Padding(2, 4, 0, 4).Children(func() {
					ui.Text(c, tx.WireInspectorTotalRow()).FontSize(10.5).FontWeight(600).TextColor(p.Text).
						SingleLine().Grow(1).MinWidth(100)
					if !compact {
						ui.Text(c, fmt.Sprintf("%d", totCalls)).Font(mono).FontSize(10).FontFeatures("tnum").FontWeight(600).TextColor(p.Text).
							SingleLine().Width(38).TextAlign(ui.End)
						ui.Text(c, totTokSummary).Font(mono).FontSize(10).FontFeatures("tnum").FontWeight(500).TextColor(p.Text.Alpha(0.75)).
							SingleLine().Width(116).TextAlign(ui.End)
					}
					ui.Text(c, fmt.Sprintf("%.1f%%", totCacheRate*100.0)).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(600).TextColor(totCacheTone).
						SingleLine().Width(44).TextAlign(ui.End)
					ui.Text(c, totCostStr).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(600).TextColor(totCostTone).
						SingleLine().Width(60).TextAlign(ui.End)
				})
			}
		})
	} else {
		ui.Box(c).FillWidth().Height(0.5).Background(hairline)
		ui.Box(c).FillWidth().Padding(7, 13).Children(func() {
			ui.Text(c, tx.WireInspectorNoModelUsage()).FontSize(11).TextColor(p.Text.Alpha(0.50)).SingleLine()
		})
	}

}

func (a *app) renderWireTelemetryWhatIfSection(c *ui.Context, args wireTelemetryCardArgs, diag agentproto.CodexWireDiagnostics, compact bool) {
	p, hairline, tx, blk, st, snap, mono := args.p, args.hairline, args.tx, args.blk, args.st, args.snap, args.mono
	// D. All-in Single-Model Cost Comparison (Mixed vs Solo Strategy Economics)
	if len(snap.SingleModelEstimates) > 0 {
		ui.Box(c).FillWidth().Height(0.5).Background(hairline)
		ui.Column(c.Key("wire-whatif-sec-"+blk.ID)).FillWidth().Padding(6, 9, 8, 9).Gap(2).Children(func() {
			// Find lowest-cost model for collapsed summary preview.
			lowest := snap.SingleModelEstimates[0]
			for _, est := range snap.SingleModelEstimates[1:] {
				if est.EstCostUSD < lowest.EstCostUSD {
					lowest = est
				}
			}
			chevron := "▾"
			if st.whatIfCollapsed {
				chevron = "▸"
			}
			hdrBtn := ui.ButtonBase(c.Key("wire-whatif-toggle-"+blk.ID)).FillWidth().Radius(5).Padding(2, 4).
				Label(tx.WireInspectorWhatIfTitle())
			if hdrBtn.Hovered() {
				hdrBtn.Background(p.Hover)
			}
			hdrBtn.Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, chevron).FontSize(10).TextColor(p.Text.Alpha(0.45)).SingleLine().Shrink(0)
					ui.Text(c, tx.WireInspectorWhatIfTitle()).FontSize(10.5).FontWeight(600).TextColor(p.Text.Alpha(0.76)).SingleLine().Shrink(0)
					ui.Box(c).Grow(1).MinWidth(0)
					if st.whatIfCollapsed {
						ui.Text(c, tx.WireInspectorWhatIfLowestFmt(formatWireUSD(lowest.EstCostUSD), formatWireModelShort(lowest.Model))).
							Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.50)).SingleLine().Ellipsis("…")
					} else if diag.HasUnpricedModels || diag.AllUnpriced {
						ui.Text(c, tx.WireInspectorWhatIfHintPartial()).FontSize(10).TextColor(p.Warning.Alpha(0.85)).SingleLine().Ellipsis("…")
					} else {
						ui.Text(c, tx.WireInspectorWhatIfHintAll()).FontSize(10).TextColor(p.Text.Alpha(0.42)).SingleLine().Ellipsis("…")
					}
				})
			})
			hdrBtn.OnClick(func() {
				st.whatIfCollapsed = !st.whatIfCollapsed
				c.Services().Invalidate()
			})

			if !st.whatIfCollapsed {
				showDelta := !diag.HasUnpricedModels && !diag.AllUnpriced
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Padding(2, 4, 2, 4).Children(func() {
					ui.Text(c, tx.WireInspectorColModel()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.42)).SingleLine().Grow(1).MinWidth(100)
					ui.Text(c, tx.WireInspectorWhatIfColEst()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.42)).SingleLine().Width(64).TextAlign(ui.End)
					if !compact {
						ui.Text(c, tx.WireInspectorWhatIfColUnit()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.42)).SingleLine().Width(52).TextAlign(ui.End)
					}
					if showDelta {
						ui.Text(c, tx.WireInspectorWhatIfColCompare()).FontSize(10).FontWeight(500).TextColor(p.Text.Alpha(0.42)).SingleLine().Width(78).TextAlign(ui.End)
					}
				})

				for i, est := range snap.SingleModelEstimates {
					mName := formatWireModelShort(est.Model)
					ui.Row(c.Key(fmt.Sprintf("wire-whatif-row-%s-%d", blk.ID, i))).FillWidth().Gap(6).AlignItems(ui.Center).Padding(2, 4).Children(func() {
						ui.Text(c, mName).Font(mono).FontSize(10.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(100)
						ui.Text(c, formatWireUSD(est.EstCostUSD)).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(600).TextColor(p.Text).
							SingleLine().Width(64).TextAlign(ui.End)
						if !compact {
							ui.Text(c, formatWireUnitUSD(est.CostPer1MTokens)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.50)).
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
							ui.Text(c, cmpTxt).Font(mono).FontSize(10).FontFeatures("tnum").FontWeight(600).TextColor(cmpTone).
								SingleLine().Width(78).TextAlign(ui.End)
						}
					})
				}
			}
		})
	}
}

func (a *app) renderWireInspectorFilterTabs(
	c *ui.Context, p kit.Palette, tx locales.Messages, blk *UIBlock,
	st *wireInspectorUIState, turns []agentproto.CodexWireTurnSummary,
) {
	var allN, lowCacheN, switchedN, devN, cmpN, spikeN int
	for _, t := range turns {
		if !wireTurnMatchesModel(t, st.modelFilter) {
			continue
		}
		allN++
		if wireTurnMatchesFilter(t, "low_cache") {
			lowCacheN++
		}
		if wireTurnMatchesFilter(t, "switched") {
			switchedN++
		}
		if wireTurnMatchesFilter(t, "dev") {
			devN++
		}
		if wireTurnMatchesFilter(t, "compaction") {
			cmpN++
		}
		if wireTurnMatchesFilter(t, "spike") {
			spikeN++
		}
	}
	filters := []struct {
		id    string
		label string
		count int
	}{
		{"", tx.WireInspectorFilterAllTurns(), allN},
		{"low_cache", tx.WireInspectorFilterLowCache(), lowCacheN},
		{"switched", tx.WireInspectorFilterSwitched(), switchedN},
		{"compaction", tx.WireInspectorFilterHasCompaction(), cmpN},
		{"dev", tx.WireInspectorFilterHasDev(), devN},
		{"spike", tx.WireInspectorFilterHighDelta(), spikeN},
	}
	hasExpanded := len(st.expandedTurns) > 0 || len(st.expandedGroups) > 0 || len(st.expandedEntries) > 0

	ui.Row(c.Key("wire-filter-row-" + blk.ID)).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
		ui.ScrollHorizontal(c.Key("wire-filter-scroll-"+blk.ID)).Grow(1).MinWidth(0).TrackScroll(&st.filterScroll).ScrollbarAxes(false, false).Children(func() {
			ui.Row(c).Gap(13).AlignItems(ui.Center).Children(func() {
				for _, f := range filters {
					flt := f
					active := st.filterMode == flt.id
					tabBtn := ui.ButtonBase(c.Key("wire-flt-"+blk.ID+"-"+flt.id)).
						Shrink(0).Padding(2, 1, 0, 1).
						Label(fmt.Sprintf("%s %d", flt.label, flt.count)).AccessSelected(active)
					lblFg := p.Text.Alpha(0.54)
					cntFg := p.Text.Alpha(0.36)
					weight := 500
					if active {
						lblFg = p.Text
						cntFg = p.Accent
						weight = 600
					} else if tabBtn.Hovered() {
						lblFg = p.Text.Alpha(0.85)
						cntFg = p.Text.Alpha(0.55)
					}
					tabBtn.Children(func() {
						ui.Column(c).Gap(5).AlignItems(ui.Stretch).Children(func() {
							ui.Row(c).Gap(4).AlignItems(ui.Baseline).Children(func() {
								ui.Text(c, flt.label).FontSize(11.5).FontWeight(weight).TextColor(lblFg).SingleLine()
								ui.Text(c, fmt.Sprintf("%d", flt.count)).Font(a.monoFontFamily()).FontSize(10).FontFeatures("tnum").FontWeight(weight).TextColor(cntFg).SingleLine()
							})
							barColor := ui.Color{}
							if active {
								barColor = p.Accent
							}
							ui.Box(c).FillWidth().Height(2).Radius(1).Background(barColor)
						})
					})
					tabBtn.OnClick(func() {
						st.filterMode = flt.id
						c.Services().Invalidate()
					})
				}
			})
		})

		if st.modelFilter != "" {
			chipLbl := formatWireModelShort(st.modelFilter) + " ×"
			clrBtn := ui.ButtonBase(c.Key("wire-clear-model-"+blk.ID)).Height(20).Padding(0, 7).Radius(5).Center().Shrink(0).
				Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28)).
				Label(chipLbl).Tooltip(tx.WireInspectorClearModelFilter())
			clrBtn.Children(func() {
				ui.Text(c, chipLbl).Font(a.monoFontFamily()).FontSize(10).FontWeight(600).TextColor(p.Accent).SingleLine()
			})
			clrBtn.OnClick(func() {
				st.modelFilter = ""
				c.Services().Invalidate()
			})
		}

		if hasExpanded {
			colBtn := ui.ButtonBase(c.Key("wire-collapse-all-"+blk.ID)).Height(22).Padding(0, 6).Radius(5).Center().Shrink(0).
				Label(tx.WireInspectorCollapseAll())
			colFg := p.Text.Alpha(0.52)
			if colBtn.Pressed() {
				colBtn.Background(p.Pressed)
				colFg = p.Text
			} else if colBtn.Hovered() {
				colBtn.Background(p.Hover)
				colFg = p.Text
			}
			colBtn.Children(func() {
				ui.Text(c, tx.WireInspectorCollapseAll()).FontSize(10.5).FontWeight(500).TextColor(colFg).SingleLine()
			})
			colBtn.OnClick(func() {
				clear(st.expandedTurns)
				clear(st.expandedGroups)
				clear(st.expandedEntries)
				c.Services().Invalidate()
			})
		}
	})
}
