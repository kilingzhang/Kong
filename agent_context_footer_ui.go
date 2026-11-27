package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
	"strconv"
)

type agentContextFooterArgs struct {
	t             *ui.Theme
	p             uiPalette
	tones         agentTones
	surf          agentSurfaceSpec
	tx            locales.Messages
	blk           *UIBlock
	pv            *agentPaneView
	sv            *agentSessionView
	loc           *agentContextPopoverLocal
	tu            *agentsvc.TokenUsageSnapshot
	used          int64
	cardBg        ui.Color
	effEngine     string
	sheet         bool
	disableMotion bool
}

func (a *app) renderAgentContextFooter(c *ui.Context, args agentContextFooterArgs) {
	t, p, tones, surf, tx := args.t, args.p, args.tones, args.surf, args.tx
	blk, pv, sv, loc := args.blk, args.pv, args.sv, args.loc
	tu, used, cardBg := args.tu, args.used, args.cardBg
	effEngine, sheet, disableMotion := args.effEngine, args.sheet, args.disableMotion
	footerBg := ui.RGBA(0, 0, 0, 0.16)
	if !t.Dark {
		footerBg = tones.CardBg
	}
	compacting := sv.isCompacting()
	footerSID := a.blockWorkspaceServerID(blk)

	var snap agentsvc.CodexWireTraceSnapshot
	var modelStats []agentsvc.CodexWireModelStats
	if supportsWireInspector(effEngine) && sv != nil && sv.schedUI.wireInspectorUI != nil {
		snap = sv.schedUI.wireInspectorUI.snapshot
		modelStats = snap.ModelStats
	}

	renderCompactAction := func(fullWidth bool) {
		if !a.agentSupportsManualCompactionForServer(footerSID, effEngine) {
			return
		}
		compactLabel := tx.AgentCompactAction()
		if compacting {
			compactLabel = tx.AgentCompactingAction()
		}
		compactBtnH := float32(28)
		compactBtnR := float32(8)
		if sheet || usesTouchControls(c) {
			compactBtnH = 38
			compactBtnR = 10
		}
		compactBtn := ui.ButtonBase(c.Key("composer-compact-btn-"+blk.ID)).
			Height(compactBtnH).Padding(0, 12).Radius(compactBtnR).Center().
			Label(compactLabel).Disabled(compacting)
		if fullWidth {
			compactBtn.FillWidth()
		} else {
			compactBtn.Shrink(0)
		}
		if compacting {
			compactBtn.Background(tones.CardBg).Border(0.5, tones.CardBorder)
		} else if compactBtn.Pressed() {
			compactBtn.Background(p.Accent.Alpha(0.22)).Border(0.5, p.Accent.Alpha(0.45))
			if !disableMotion {
				compactBtn.Scale(0.96, 0.96)
			}
		} else if compactBtn.Hovered() {
			compactBtn.Background(p.Accent.Alpha(0.16)).Border(0.5, p.Accent.Alpha(0.38))
		} else {
			compactBtn.Background(p.Accent.Alpha(0.11)).Border(0.5, p.Accent.Alpha(0.28))
		}
		compactBtn.Children(func() {
			fg := p.Accent
			if compacting {
				fg = tones.Tertiary
			}
			ui.Text(c, compactLabel).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
		})
		compactBtn.OnClick(func() {
			pv.reqDeck.contextPopoverOpen = false
			a.agentCompactSession(blk.SessionID)
		})
	}

	// Preserve exact compact footer when no per-model usage/cost rollup is available.
	if len(modelStats) == 0 {
		footerRow := ui.Row(c).FillWidth().Background(footerBg).Padding(10, 16).Gap(10).AlignItems(ui.Center).Justify(ui.SpaceBetween)
		if sheet {
			footerRow.Radius(10).Padding(10, 12)
		}
		footerRow.Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				if compacting {
					ui.Text(c, tx.AgentCompactingAction()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
				} else if tu.TotalTokens > 0 {
					ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.AgentContextSessionTotal()).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine()
						ui.Text(c, tx.AgentContextTokensOnly(formatAgentTokenCount(tu.TotalTokens))).FontSize(11).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine()
					})
					if tu.InputTokens > 0 || tu.CachedInputTokens > 0 || tu.OutputTokens > 0 {
						ui.Text(c, tx.AgentContextSessionBreakdown(
							formatAgentTokenCount(tu.InputTokens),
							formatAgentTokenCount(tu.CachedInputTokens),
							formatAgentTokenCount(tu.OutputTokens),
						)).FontSize(10.5).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine()
					}
				} else {
					ui.Text(c, tx.AgentContextTokensOnly(formatAgentTokenCount(used))).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine()
				}
			})
			renderCompactAction(false)
		})
		return
	}

	var activeModel *agentsvc.CodexWireModelStats
	if loc.selectedModel != "" {
		for i := range modelStats {
			if modelStats[i].Model == loc.selectedModel {
				activeModel = &modelStats[i]
				break
			}
		}
		if activeModel == nil {
			loc.selectedModel = ""
		}
	}

	var (
		scopeCalls      int
		scopeInput      int64
		scopeCached     int64
		scopeOutput     int64
		scopeTotal      int64
		scopeCacheRate  float64
		scopeHasCache   bool
		scopeCostUSD    float64
		scopeCostSource string
	)
	if activeModel != nil {
		scopeCalls = activeModel.Calls
		scopeInput = activeModel.InputTokens
		scopeCached = activeModel.CachedInputTokens
		scopeOutput = activeModel.OutputTokens
		scopeTotal = scopeInput + scopeOutput
		scopeCacheRate = activeModel.CacheHitRate
		scopeHasCache = scopeInput > 0
		scopeCostUSD = activeModel.CostUSD
		scopeCostSource = activeModel.CostSource
	} else {
		scopeCostSource = "unpriced"
		for _, ms := range modelStats {
			scopeCalls += ms.Calls
			scopeInput += ms.InputTokens
			scopeCached += ms.CachedInputTokens
			scopeOutput += ms.OutputTokens
			if ms.CostUSD > 0 || (ms.CostSource != "" && ms.CostSource != "unpriced") {
				scopeCostSource = "priced"
			}
		}
		scopeTotal = scopeInput + scopeOutput
		if scopeTotal <= 0 && tu.TotalTokens > 0 {
			scopeTotal = tu.TotalTokens
			scopeInput = tu.InputTokens
			scopeCached = tu.CachedInputTokens
			scopeOutput = tu.OutputTokens
		}
		if scopeInput > 0 {
			scopeCacheRate = float64(scopeCached) / float64(scopeInput)
			scopeHasCache = true
		}
		scopeCostUSD = snap.TotalCostUSD
	}

	footerCol := ui.Column(c.Key("composer-ctx-footer-"+blk.ID)).FillWidth().Background(footerBg).Padding(10, 16, 12, 16).Gap(9)
	if sheet {
		footerCol.Radius(10).Padding(10, 12)
	}
	footerCol.Children(func() {
		// 1. Model filter pills (only when multiple models ran in this session).
		if len(modelStats) > 1 {
			ui.ScrollHorizontal(c.Key("composer-ctx-model-scroll-"+blk.ID)).FillWidth().
				TrackScroll(&loc.modelFilterScroll).ScrollbarAxes(false, false).
				Children(func() {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						type modelChip struct {
							id      string
							label   string
							tooltip string
						}
						chips := make([]modelChip, 0, len(modelStats)+1)
						chips = append(chips, modelChip{
							id:      "",
							label:   tx.AgentContextFilterAll(),
							tooltip: tx.AgentContextFilterAll(),
						})
						for _, ms := range modelStats {
							short := formatWireModelShort(ms.Model)
							if short == "" {
								short = ms.Model
							}
							chips = append(chips, modelChip{
								id:      ms.Model,
								label:   short,
								tooltip: ms.Model,
							})
						}
						for _, ch := range chips {
							chip := ch
							active := loc.selectedModel == chip.id
							btn := ui.ButtonBase(c.Key("composer-ctx-model-"+blk.ID+"-"+chip.id)).
								Height(22).Padding(0, 8).Radius(6).Center().Shrink(0).
								Label(chip.label).Tooltip(chip.tooltip).AccessSelected(active)
							fg := tones.Secondary
							weight := 500
							if active {
								fg = p.Text
								weight = 600
								if t.Dark {
									btn.Background(ui.RGBA(255, 255, 255, 0.13)).Border(0.5, ui.RGBA(255, 255, 255, 0.22))
								} else {
									btn.Background(cardBg).Border(0.5, p.Text.Alpha(0.14)).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.05))
								}
							} else if btn.Pressed() {
								btn.Background(p.Pressed)
								fg = p.Text
							} else if btn.Hovered() {
								if t.Dark {
									btn.Background(ui.RGBA(255, 255, 255, 0.055))
								} else {
									btn.Background(surf.RowHover)
								}
								fg = p.Text
							}
							btn.Children(func() {
								ui.Text(c, chip.label).FontSize(10.5).FontWeight(weight).TextColor(fg).SingleLine()
							})
							btn.OnClick(func() {
								if chip.id != "" && loc.selectedModel == chip.id {
									loc.selectedModel = ""
								} else {
									loc.selectedModel = chip.id
								}
								c.Services().Invalidate()
							})
						}
					})
				})
		}

		// 2. Full-width structured cumulative summary: headline (scope + calls | total + cost) and 3-column breakdown strip.
		if compacting {
			ui.Text(c, tx.AgentCompactingAction()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		} else if scopeTotal > 0 {
			scopeTitle := tx.AgentContextSessionTotal()
			if activeModel != nil {
				scopeTitle = tx.AgentContextModelTotal()
			}
			costStr, priced := formatWireOptionalUSD(scopeCostUSD, scopeCostSource)

			ui.Column(c).FillWidth().Gap(6).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Row(c).Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
						ui.Text(c, scopeTitle).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine().Shrink(0)
						if scopeCalls > 0 {
							ui.Text(c, "·").FontSize(10.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
							ui.Text(c, tx.AgentContextCallsFmt(strconv.Itoa(scopeCalls))).FontSize(11).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
						}
					})
					ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, formatAgentTokenCount(scopeTotal)).FontSize(11.5).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine().Shrink(0)
						ui.Text(c, "·").FontSize(11).TextColor(tones.Tertiary).SingleLine().Shrink(0)
						if priced {
							ui.Text(c, costStr).FontSize(12).FontWeight(700).FontFeatures("tnum").TextColor(p.Text).SingleLine().Shrink(0)
						} else {
							ui.Text(c, tx.AgentContextCostUnpriced()).FontSize(11).TextColor(tones.Tertiary).SingleLine().Shrink(0)
						}
					})
				})

				statCardBg := ui.RGBA(0, 0, 0, 0.18)
				statCardBorder := ui.RGBA(255, 255, 255, 0.075)
				statDivider := ui.RGBA(255, 255, 255, 0.08)
				if !t.Dark {
					statCardBg = cardBg
					statCardBorder = tones.CardBorder
					statDivider = tones.CardBorder
				}
				ui.Row(c).FillWidth().Radius(8).Background(statCardBg).Border(0.5, statCardBorder).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Padding(7, 10).Gap(2).Children(func() {
						ui.Text(c, tx.AgentContextInput()).FontSize(10.5).FontWeight(500).TextColor(tones.Tertiary).SingleLine()
						ui.Text(c, formatAgentTokenCount(scopeInput)).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine()
					})
					ui.Box(c).Width(0.5).Height(26).Background(statDivider).Shrink(0)
					ui.Column(c).Grow(1.35).MinWidth(0).Padding(7, 10).Gap(2).Children(func() {
						ui.Text(c, tx.AgentContextCached()).FontSize(10.5).FontWeight(500).TextColor(tones.Tertiary).SingleLine()
						ui.Row(c).Gap(5).AlignItems(ui.Baseline).Children(func() {
							ui.Text(c, formatAgentTokenCount(scopeCached)).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine().Shrink(0)
							if scopeHasCache {
								cacheCol := wireInspectorCacheColor(scopeCacheRate, p)
								ui.Text(c, formatAgentContextCachePct(scopeCacheRate)).FontSize(10.5).FontWeight(600).FontFeatures("tnum").TextColor(cacheCol).SingleLine().Shrink(0)
							}
						})
					})
					ui.Box(c).Width(0.5).Height(26).Background(statDivider).Shrink(0)
					ui.Column(c).Grow(1).MinWidth(0).Padding(7, 10).Gap(2).Children(func() {
						ui.Text(c, tx.AgentContextOutput()).FontSize(10.5).FontWeight(500).TextColor(tones.Tertiary).SingleLine()
						ui.Text(c, formatAgentTokenCount(scopeOutput)).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine()
					})
				})
			})
		} else {
			ui.Text(c, tx.AgentContextTokensOnly(formatAgentTokenCount(used))).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		}

		// 3. Manual compaction action (only rendered for engines that support it).
		renderCompactAction(true)
	})
}

func (a *app) renderAgentDaemonErrBanner(c *ui.Context, p uiPalette, tx locales.Messages) {
	tone := resolvePillTone("error", p)
	banner := ui.Row(c.Key("daemon-err-banner")).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(10).AlignItems(ui.Center).MinWidth(0)
	a.applyPillSurface(banner, c, p, 18, false)
	banner.Children(func() {
		renderPillStatusGlyph(c, "daemon-err-glyph", tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
		ui.Text(c, displayHomeText(a.agent.providerStat.daemonErr)).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0).Selectable()

		retryBtn := ui.ButtonBase(c.Key("daemon-err-retry")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Danger.Alpha(0.14)).Border(0.5, p.Danger.Alpha(0.35)).
			Label(tx.AgentDaemonErrorRetry())
		if retryBtn.Pressed() {
			retryBtn.Background(p.Danger.Alpha(0.24))
			if !a.agentMotionDisabled(c) {
				retryBtn.Scale(0.96, 0.96)
			}
		} else if retryBtn.Hovered() {
			retryBtn.Background(p.Danger.Alpha(0.20))
		}
		retryBtn.Children(func() {
			ui.Text(c, tx.AgentDaemonErrorRetry()).FontSize(11.5).FontWeight(500).TextColor(p.Danger).SingleLine()
		})
		retryBtn.OnClick(func() {
			a.agentReconnectDaemon()
		})
	})
}
