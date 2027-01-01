package wireinspector

import (
	"fmt"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// RenderBlock renders the restrained, high-craft macOS Codex Wire Inspector split pane.
func (c *Controller) RenderBlock(
	t *ui.Theme, p kit.Palette, blk func() BlockRef, paneW func() float32,
) {
	tx := c.host.Tx()
	sessID := live.Of(func() string {
		sessID := blk().OwnerSessionID
		if sessID == "" {
			sessID = blk().SessionID
		}
		return sessID
	})
	eng, hasSess := live.Two(func() (string, bool) { return c.host.SessionEngine(sessID()) })
	live.Show(func() bool { return !hasSess() || !SupportsEngine(eng()) }, func() {
		ui.Column().Key("wire-empty-noncodex-"+blk().ID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24)).Children(func() {
			ui.Text(tx.WireInspectorEmptyCodexOnly()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
		})
	}, func() {

		st := live.Of(func() *SessionState { return c.EnsureState(sessID()) })
		live.Sync(func() {
			if !st().LoadedOnce && !st().Loading {
				c.FetchTrace(sessID(), true)
			}
		})
		snap := live.Of(func() agentproto.CodexWireTraceSnapshot { return st().Snapshot })
		turns := live.Of(func() []agentproto.CodexWireTurnSummary { return buildEffectiveTurns(snap()) })
		mono := live.Of(func() string { return c.host.MonoFontFamily() })
		dark := t != nil && t.Dark
		hairline := p.Border.Alpha(0.75)
		if !dark {
			hairline = p.Text.Alpha(0.085)
		}

		root := ui.Column().Key("wire-root-"+blk().ID).Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.MinWidth(0))
		root.Children(func() {
			live.From(func() float32 { return roomFor(paneW()) }, func(paneW float32) {
				ui.Column().Key("wire-hdr-"+blk().ID).Style(s.Width(s.Fill), s.Padding(10, 14, 0, 14), s.Gap(10), s.NoShrink(true)).Children(func() {
					live.View(func() {
						c.renderTelemetryCard(live.Read(func() telemetryCardArgs {
							return telemetryCardArgs{dark: dark, p: p, hairline: hairline, tx: tx, blk: blk(), st: st, snap: snap, sessID: sessID(), mono: mono, paneW: paneW, engine: eng}
						}))
					})
					c.renderFilterTabs(p, tx, blk, live.Read(st), turns, paneW)
				})

				ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.NoShrink(true), s.Background(hairline))

				c.renderTurnStream(live.Read(func() rowDrawCtx {
					return rowDrawCtx{
						dark: dark, p: p, hairline: hairline, tx: tx, blk: blk(), st: st, mono: mono, paneW: paneW,
					}
				}), turns)
			})
			live.Show(func() bool { return !c.host.IsRightPanelSubBlock(blk().ID) }, func() {
				c.host.RenderSelectionOverlay(root, t, p, tx, live.Read(func() string { return blk().ID }), live.Read(func() string { return "wire-" + blk().ID }))
			})
		})
	})
}

// roomFor is the widest width up to width from which on another part fits, so
// that a pane that is resized is made anew only where that changes what it
// shows. Zero is a width not known yet.
func roomFor(width float32) float32 {
	if width <= 0 {
		return 0
	}
	from := float32(1)
	for _, at := range [...]float32{340, 400, 420, 430, 460, 470, 500} {
		if width >= at {
			from = at
		}
	}
	return from
}

type telemetryCardArgs struct {
	dark     bool
	p        kit.Palette
	hairline s.Color
	tx       locales.Messages
	blk      BlockRef
	st       func() *SessionState
	snap     func() agentproto.CodexWireTraceSnapshot
	sessID   string
	mono     func() string
	paneW    float32
	engine   func() string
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

func (c *Controller) renderTelemetryCard(args telemetryCardArgs) {
	p := args.p
	hairline := args.hairline
	blk := args.blk
	snap := live.Of(args.snap)
	cardBorder := p.Border

	tot := live.Of(func() telemetryTotals {
		var tot telemetryTotals
		for _, ms := range snap().ModelStats {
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
		return tot
	})
	diag := live.Of(func() agentproto.CodexWireDiagnostics { return resolveTelemetryDiagnostics(snap()) })

	ui.Column().Key("wire-telemetry-card-"+blk.ID).Style(s.Width(s.Fill), s.Radius(10), s.Background(p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(cardBorder)).Children(func() {
		live.View(func() {
			c.renderTelemetryUtilityRow(args, live.Read(diag))
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(hairline))
		live.View(func() {
			c.renderTelemetryKPIStrip(args, live.Read(diag), live.Read(tot))
			c.renderTelemetryModelTable(args, live.Read(diag), live.Read(tot))
			c.renderTelemetryWhatIfSection(args, live.Read(diag))
		})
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

func (c *Controller) renderTelemetryUtilityRow(args telemetryCardArgs, diag agentproto.CodexWireDiagnostics) {
	live.View(func() {
		ctx := ui.Current()
		p := args.p
		tx := args.tx
		blk := args.blk
		st := live.Of(args.st)
		snap := live.Of(args.snap)
		mono := live.Of(args.mono)
		tight := args.paneW > 0 && args.paneW < 500
		ui.Row().Key("wire-util-row-"+blk.ID).Style(s.Width(s.Fill), s.Padding(6, 12, 5, 12), s.Gap(6), s.Align(s.Center)).Children(func() {
			threadLabel := live.Of(func() string {
				threadLabel := snap().ThreadID
				if runes := []rune(threadLabel); len(runes) > 8 {
					threadLabel = string(runes[:8])
				}
				if threadLabel == "" {
					threadLabel = "codex"
				}
				return threadLabel
			})
			tidBtn := ui.ButtonBase().Key("wire-tid-"+blk.ID).Style(s.Height(20), s.Padding(0, 5), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
				Label(threadLabel)
			if live.Read(func() bool { return snap().RolloutPath != "" }) {
				tidBtn.Tooltip(live.Of(func() string { return snap().RolloutPath }))
			}
			tidBtn.Style(s.Hover(s.Background(p.Hover)))
			tidBtn.Style(s.Pressed(s.Background(p.Pressed)))
			tidBtn.Children(func() {
				ui.Text(threadLabel).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.TextColor(p.Text.Alpha(0.50)), s.SingleLine(true))
			})
			tidBtn.OnClick(func() {
				copyVal := snap().RolloutPath
				if copyVal == "" {
					copyVal = snap().ThreadID
				}
				if copyVal != "" {
					ctx.WriteClipboard(copyVal)
					c.host.QueueToast("info", tx.WireInspectorCopied(), kit.RemotePathBase(copyVal))
				}
			})

			live.Show(func() bool { return snap().CompactionCount > 0 }, func() {
				cmpActive := live.Of(func() bool { return st().FilterMode == "compaction" })
				cmpBg := live.Of(func() s.Color {
					if cmpActive() {
						return p.Danger.Alpha(0.18)
					}
					return p.Danger.Alpha(0.10)
				})
				cmpBtn := ui.ButtonBase().Key("wire-compaction-chip-"+blk.ID).Style(s.Padding(1, 6), s.Radius(4), s.NoShrink(true)).
					Label(live.Of(func() string { return tx.WireInspectorCompactionsFmt(snap().CompactionCount) })).
					Tooltip(tx.WireInspectorCompactionsTooltip()).AccessSelected(cmpActive)
				cmpBtn.Style(s.Background(cmpBg))
				cmpBtn.Style(live.Style(func() s.Attr {
					if cmpActive() {
						return s.Of(s.BorderWidth(0.5), s.BorderColor(p.Danger.Alpha(0.45)))
					}
					return s.Of()
				}))
				cmpBtn.Children(func() {
					ui.Text(live.Of(func() string { return tx.WireInspectorCompactionsFmt(snap().CompactionCount) })).
						Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(p.Danger), s.SingleLine(true))
				})
				cmpBtn.OnClick(func() {
					if st().FilterMode == "compaction" {
						st().FilterMode = ""
					} else {
						st().FilterMode = "compaction"
					}
				})
			})

			if !tight && diag.ModelSwitchCount > 0 {
				swActive := live.Of(func() bool { return st().FilterMode == "switched" })
				swTone := p.Info
				if diag.SwitchCacheDrops > 0 {
					swTone = p.Warning
				}
				swLbl := tx.WireInspectorSwitchesFmt(diag.ModelSwitchCount)
				swBg := live.Of(func() s.Color {
					if swActive() {
						return swTone.Alpha(0.18)
					}
					return swTone.Alpha(0.10)
				})
				swBtn := ui.ButtonBase().Key("wire-switches-chip-"+blk.ID).Style(s.Padding(1, 6), s.Radius(4), s.Background(swBg), s.NoShrink(true)).
					Label(swLbl).AccessSelected(swActive)
				if diag.SwitchCacheDrops > 0 {
					swBtn.Tooltip(tx.WireInspectorSwitchCacheDropTooltipFmt(diag.SwitchCacheDrops))
				} else {
					swBtn.Tooltip(tx.WireInspectorSwitchesTooltip())
				}
				swBtn.Style(live.Style(func() s.Attr {
					if swActive() {
						return s.Of(s.BorderWidth(0.5), s.BorderColor(swTone.Alpha(0.45)))
					}
					return s.Of()
				}))
				swBtn.Children(func() {
					ui.Text(swLbl).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(swTone), s.SingleLine(true))
				})
				swBtn.OnClick(func() {
					if st().FilterMode == "switched" {
						st().FilterMode = ""
					} else {
						st().FilterMode = "switched"
					}
				})
			}

			if !tight && diag.LowCacheTurnCount > 0 {
				lcActive := live.Of(func() bool { return st().FilterMode == "low_cache" })
				lcLbl := tx.WireInspectorLowCacheFmt(fmt.Sprintf("%d", diag.LowCacheTurnCount))
				lcBg := live.Of(func() s.Color {
					if lcActive() {
						return p.Warning.Alpha(0.20)
					}
					return p.Warning.Alpha(0.12)
				})
				lcBtn := ui.ButtonBase().Key("wire-lowcache-chip-"+blk.ID).Style(s.Padding(1, 6), s.Radius(4), s.Background(lcBg), s.NoShrink(true)).
					Label(lcLbl).Tooltip(tx.WireInspectorLowCacheTooltip()).AccessSelected(lcActive)
				lcBtn.Style(live.Style(func() s.Attr {
					if lcActive() {
						return s.Of(s.BorderWidth(0.5), s.BorderColor(p.Warning.Alpha(0.45)))
					}
					return s.Of()
				}))
				lcBtn.Children(func() {
					ui.Text(lcLbl).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(p.Warning), s.SingleLine(true))
				})
				lcBtn.OnClick(func() {
					if st().FilterMode == "low_cache" {
						st().FilterMode = ""
					} else {
						st().FilterMode = "low_cache"
					}
				})
			}

			ui.Box().Style(s.Grow(1), s.MinWidth(0))

			c.renderTelemetryToolbarActions(args)
		})
	})
}

func (c *Controller) renderTelemetryToolbarActions(args telemetryCardArgs) {
	ctx := ui.Current()
	p := args.p
	tx := args.tx
	blk := args.blk
	st := live.Of(args.st)
	snap := live.Of(args.snap)
	sessID := args.sessID
	mono := live.Of(args.mono)
	compactSort := args.paneW > 0 && args.paneW < 340
	ui.Row().Key("wire-hdr-actions-"+blk.ID).Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		sortMode := live.Of(func() string { return st().sort() })
		sortGlyph, sortLbl := live.Two(func() (string, string) {
			switch sortMode() {
			case "cost":
				return "$", tx.WireInspectorSortCost()
			case "low_cache":
				return "%", tx.WireInspectorSortLowCache()
			case "oldest":
				return "↑", tx.WireInspectorSortOldest()
			}
			return "↓", tx.WireInspectorSortNewest()
		})
		sortBtn := ui.ButtonBase().Key("wire-order-"+blk.ID).Style(s.Height(22), s.Padding(0, 6), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
			Label(sortLbl).Tooltip(sortLbl)
		sortBtnDown := kit.Down(sortBtn)
		sortBtnOver := kit.Over(sortBtn)
		sortTone := live.Of(func() s.Color {
			sortTone := p.Text.Alpha(0.50)
			if sortMode() == "cost" || sortMode() == "low_cache" {
				sortTone = p.Accent
			}
			if sortBtnDown() {
				sortTone = p.Text
			} else if sortBtnOver() {
				sortTone = p.Text
			}
			return sortTone
		})
		sortBtn.Style(live.Style(func() s.Attr {
			switch {
			case sortBtnDown():
				return s.Background(p.Pressed)
			case sortBtnOver():
				return s.Background(p.Hover)
			}
			return s.Of()
		}))
		sortBtn.Children(func() {
			ui.Row().Style(s.Gap(3), s.Align(s.Center)).Children(func() {
				ui.Text(sortGlyph).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(sortTone), s.SingleLine(true))
				if !compactSort {
					ui.Text(sortLbl).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(sortTone), s.SingleLine(true))
				}
			})
		})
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
				m.Item(item.label).Checked(sortMode() == mode).OnClick(func() {
					st().SortMode = mode
					st().newestFirst = mode != "oldest"
				})
			}
		})

		copySumBtn := ui.ButtonBase().Key("wire-copy-summary-"+blk.ID).Style(s.Width(22), s.Height(22), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
			Label(tx.WireInspectorCopySummary()).Tooltip(tx.WireInspectorCopySummary())
		copySumBtnDown := kit.Down(copySumBtn)
		copySumBtnOver := kit.Over(copySumBtn)
		copyTone := live.Of(func() s.Color {
			switch {
			case copySumBtnDown():
				return p.Text
			case copySumBtnOver():
				return p.Text
			}
			return p.Text.Alpha(0.46)
		})
		copySumBtn.Style(live.Style(func() s.Attr {
			switch {
			case copySumBtnDown():
				return s.Background(p.Pressed)
			case copySumBtnOver():
				return s.Background(p.Hover)
			}
			return s.Of()
		}))
		copySumBtn.Children(func() {
			kit.CopyIcon.StandardView(copyTone)
		})
		copySumBtn.OnClick(func() {
			ctx.WriteClipboard(formatSummaryReport(snap(), args.engine()))
			c.host.QueueToast("info", tx.WireInspectorSummaryCopied(), "")
		})

		refTip := live.Of(func() string {
			if st().Loading {
				return tx.WireInspectorLoading()
			}
			return tx.WireInspectorRefresh()
		})
		refBtn := ui.ButtonBase().Key("wire-refresh-"+blk.ID).Style(s.Width(22), s.Height(22), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
			Label(refTip).Tooltip(refTip)
		refBtnDown := kit.Down(refBtn)
		refBtnOver := kit.Over(refBtn)
		refTone := live.Of(func() s.Color {
			refTone := p.Text.Alpha(0.46)
			if st().Loading {
				refTone = p.Accent
			}
			if refBtnDown() {
				refTone = p.Text
			} else if refBtnOver() {
				refTone = p.Text
			}
			return refTone
		})
		refBtn.Style(live.Style(func() s.Attr {
			switch {
			case refBtnDown():
				return s.Background(p.Pressed)
			case refBtnOver():
				return s.Background(p.Hover)
			}
			return s.Of()
		}))
		refBtn.Children(func() {
			live.Show(func() bool { return st().Loading }, func() {
				kit.RenderPixelOrbitSpinner(12, args.dark, p, kit.MotionContextDisabled())
			}, func() {
				kit.RefreshIcon.StandardView(refTone)
			})
		})
		refBtn.OnClick(func() {
			c.FetchTrace(sessID, true)
		})
	})
}

func (c *Controller) renderTelemetryKPIStrip(args telemetryCardArgs, diag agentproto.CodexWireDiagnostics, tot telemetryTotals) {
	p := args.p
	tx := args.tx
	blk := args.blk
	snap := live.Of(args.snap)
	mono := live.Of(args.mono)
	paneW := args.paneW
	totCalls, totCacheRate, hasTotCache := tot.calls, tot.cacheRate, tot.hasCache
	tight := paneW > 0 && paneW < 420
	ui.Column().Key("wire-kpi-sec-"+blk.ID).Style(s.Width(s.Fill), s.Padding(9, 13, 9, 13), s.Gap(8)).Children(func() {
		ui.Row().Key("wire-kpi-row-"+blk.ID).Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(12)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				if diag.HasUnpricedModels && !diag.AllUnpriced {
					covPct := int(math.Round(diag.PricedTokenShare * 100.0))
					ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
						ui.Text(tx.WireInspectorColCost()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.48)), s.SingleLine(true), s.NoShrink(true))
						ui.Text("· "+tx.WireInspectorUnpricedCoverageFmt(fmt.Sprintf("%d", covPct))).
							Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Warning), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
					})
				} else {
					ui.Text(tx.WireInspectorColCost()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.48)), s.SingleLine(true))
				}
				live.Show(func() bool { return len(snap().ModelStats) == 0 || diag.AllUnpriced }, func() {
					ui.Text("—").Style(s.Font(mono), s.FontSize(kit.FontHeading), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text.Alpha(0.35)), s.SingleLine(true))
					if diag.AllUnpriced {
						ui.Text(tx.WireInspectorUnpricedAll()).Style(s.FontSize(kit.FontMicro), s.TextColor(p.Text.Alpha(0.46)), s.SingleLine(true))
					}
				}, func() {
					costEl := ui.Text(live.Of(func() string { return formatUSD(snap().TotalCostUSD) })).Style(s.Font(mono), s.FontSize(kit.FontHeading), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true))
					if diag.EffectiveCostPer1M > 0 {
						costEl.Tooltip(fmt.Sprintf("%s %s / 1M tokens", tx.WireInspectorColCost(), formatUnitUSD(diag.EffectiveCostPer1M)))
					}
					if diag.AvgCostPerTurnUSD > 0 {
						ui.Text(tx.WireInspectorCostPerTurnFmt(formatUSD(diag.AvgCostPerTurnUSD))).
							Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.46)), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
					}
				})
			})

			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(tx.WireInspectorColCache()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.48)), s.SingleLine(true))
				cacheTxt := "—"
				cacheTone := p.Muted
				if hasTotCache {
					cacheTxt = fmt.Sprintf("%.1f%%", totCacheRate*100.0)
					cacheTone = CacheColor(totCacheRate, p)
				}
				cacheEl := ui.Text(cacheTxt).Style(s.Font(mono), s.FontSize(kit.FontHeading), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(cacheTone), s.SingleLine(true))
				if totCalls > 0 && diag.AvgCallsPerTurn > 0 {
					cacheEl.Tooltip(tx.WireInspectorCallsPerTurnFmt(totCalls, fmt.Sprintf("%.1f", diag.AvgCallsPerTurn)))
				}
				if totCalls > 0 {
					sub := fmt.Sprintf("%d %s", totCalls, tx.WireInspectorColCalls())
					if diag.AvgCallsPerTurn > 0 && !tight {
						sub = tx.WireInspectorCallsPerTurnFmt(totCalls, fmt.Sprintf("%.1f", diag.AvgCallsPerTurn))
					}
					ui.Text(sub).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.46)), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
				}
			})

			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(tx.WireInspectorContextLabel()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.48)), s.SingleLine(true))
				live.Show(func() bool { return snap().ContextWindow > 0 }, func() {
					pct := live.Of(func() float64 { return float64(snap().CurrentTokens) / float64(snap().ContextWindow) })
					ctxTone := live.Of(func() s.Color {
						switch {
						case pct() >= 0.85:
							return p.Danger
						case pct() >= 0.70:
							return p.Warning
						}
						return p.Text
					})
					live.View(func() {
						ui.Textf("%.0f%%", live.Read(func() float64 { return pct() * 100.0 })).Style(s.Font(mono), s.FontSize(kit.FontHeading), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(ctxTone), s.SingleLine(true))
						ui.Textf("%s / %s", live.Read(func() string { return formatTokensCompact(snap().CurrentTokens) }), live.Read(func() string { return formatTokensCompact(snap().ContextWindow) })).
							Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.48)), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
					})
				}, func() {
					ui.Text("—").Style(s.Font(mono), s.FontSize(kit.FontHeading), s.TextColor(p.Text.Alpha(0.35)), s.SingleLine(true))
				})
			})
		})

		live.Show(func() bool { return snap().ContextWindow > 0 }, func() {
			pct := live.Of(func() float64 { return float64(snap().CurrentTokens) / float64(snap().ContextWindow) })
			fillPct := live.Of(func() float64 {
				fillPct := pct()
				if fillPct > 1.0 {
					fillPct = 1.0
				}
				return fillPct
			})
			barTone := live.Of(func() s.Color {
				switch {
				case pct() >= 0.85:
					return p.Danger
				case pct() >= 0.70:
					return p.Warning
				}
				return p.Accent
			})
			ui.Box().Key("wire-ctx-bar-"+blk.ID).Style(s.Width(s.Fill), s.Height(3), s.Radius(1.5), s.Background(p.Text.Alpha(0.07))).Children(func() {
				fill := live.Of(func() float32 {
					fill := float32(fillPct())
					if snap().CurrentTokens > 0 && fill < 0.01 {
						fill = 0.01
					}
					return fill
				})
				ui.Row().Style(s.Width(s.Fill), s.Height(3)).Children(func() {
					ui.Box().Style(s.Basis(0), s.Grow(fill), s.Shrink(1), s.Height(3), s.Radius(1.5), s.Background(barTone))
					ui.Box().Style(s.Basis(0), live.Style(func() s.Attr { return s.Grow(1 - fill()) }), s.Shrink(1), s.Height(3))
				})
			})
		})
	})
}
