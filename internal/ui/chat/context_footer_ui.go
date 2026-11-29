package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/locales"
	"strconv"

	"kong/internal/pathfmt"
	"kong/internal/ui/chat/wireinspector"
	"kong/internal/ui/kit"
)

type agentContextFooterArgs struct {
	T             *ui.Theme
	P             kit.Palette
	Tones         kit.AgentTones
	Surf          kit.AgentSurfaceSpec
	Tx            locales.Messages
	Blk           *kit.UIBlock
	Pv            *PaneView
	Sv            *SessionView
	loc           *agentContextPopoverLocal
	tu            *agentproto.TokenUsageSnapshot
	used          int64
	cardBg        ui.Color
	effEngine     string
	sheet         bool
	DisableMotion bool
}

type agentContextFooterScope struct {
	calls      int
	input      int64
	cached     int64
	output     int64
	total      int64
	cacheRate  float64
	hasCache   bool
	costUSD    float64
	costSource string
}

func computeAgentContextFooterScope(loc *agentContextPopoverLocal, tu *agentproto.TokenUsageSnapshot, modelStats []agentproto.CodexWireModelStats, snap agentproto.CodexWireTraceSnapshot) (agentContextFooterScope, *agentproto.CodexWireModelStats) {
	var activeModel *agentproto.CodexWireModelStats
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

	var out agentContextFooterScope
	if activeModel != nil {
		out.calls = activeModel.Calls
		out.input = activeModel.InputTokens
		out.cached = activeModel.CachedInputTokens
		out.output = activeModel.OutputTokens
		out.total = out.input + out.output
		out.cacheRate = activeModel.CacheHitRate
		out.hasCache = out.input > 0
		out.costUSD = activeModel.CostUSD
		out.costSource = activeModel.CostSource
		return out, activeModel
	}

	out.costSource = "unpriced"
	for _, ms := range modelStats {
		out.calls += ms.Calls
		out.input += ms.InputTokens
		out.cached += ms.CachedInputTokens
		out.output += ms.OutputTokens
		if ms.CostUSD > 0 || (ms.CostSource != "" && ms.CostSource != "unpriced") {
			out.costSource = "priced"
		}
	}
	out.total = out.input + out.output
	if out.total <= 0 && tu.TotalTokens > 0 {
		out.total = tu.TotalTokens
		out.input = tu.InputTokens
		out.cached = tu.CachedInputTokens
		out.output = tu.OutputTokens
	}
	if out.input > 0 {
		out.cacheRate = float64(out.cached) / float64(out.input)
		out.hasCache = true
	}
	out.costUSD = snap.TotalCostUSD
	return out, nil
}

func (a *Controller) renderAgentContextCompactAction(c *ui.Context, args agentContextFooterArgs, fullWidth bool) {
	p, tones, tx, blk, pv, sv := args.P, args.Tones, args.Tx, args.Blk, args.Pv, args.Sv
	effEngine, sheet, disableMotion := args.effEngine, args.sheet, args.DisableMotion
	footerSID := a.Host.BlockWorkspaceServerID(blk)
	if !a.Host.SupportsManualCompactionForServer(footerSID, effEngine) {
		return
	}
	compacting := sv.IsCompacting()
	compactLabel := tx.AgentCompactAction()
	if compacting {
		compactLabel = tx.AgentCompactingAction()
	}
	compactBtnH := float32(28)
	compactBtnR := float32(8)
	if sheet || kit.UsesTouchControls(c) {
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
		pv.ReqDeck.ContextPopoverOpen = false
		a.agentCompactSession(blk.SessionID)
	})
}

func (a *Controller) renderAgentContextModelFilterRow(c *ui.Context, args agentContextFooterArgs, modelStats []agentproto.CodexWireModelStats) {
	t, p, tones, surf, tx, blk, loc, cardBg :=
		args.T, args.P, args.Tones, args.Surf, args.Tx, args.Blk, args.loc, args.cardBg
	ui.ScrollHorizontal(c.Key("composer-ctx-model-scroll-"+blk.ID)).FillWidth().
		TrackScroll(&loc.modelFilterScroll).ScrollbarAxes(false, false).
		Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				type modelChip struct {
					Id      string
					Label   string
					Tooltip string
				}
				chips := make([]modelChip, 0, len(modelStats)+1)
				chips = append(chips, modelChip{
					Id:      "",
					Label:   tx.AgentContextFilterAll(),
					Tooltip: tx.AgentContextFilterAll(),
				})
				for _, ms := range modelStats {
					short := wireinspector.FormatModelShort(ms.Model)
					if short == "" {
						short = ms.Model
					}
					chips = append(chips, modelChip{
						Id:      ms.Model,
						Label:   short,
						Tooltip: ms.Model,
					})
				}
				for _, ch := range chips {
					chip := ch
					active := loc.selectedModel == chip.Id
					btn := ui.ButtonBase(c.Key("composer-ctx-model-"+blk.ID+"-"+chip.Id)).
						Height(22).Padding(0, 8).Radius(6).Center().Shrink(0).
						Label(chip.Label).Tooltip(chip.Tooltip).AccessSelected(active)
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
						ui.Text(c, chip.Label).FontSize(10.5).FontWeight(weight).TextColor(fg).SingleLine()
					})
					btn.OnClick(func() {
						if chip.Id != "" && loc.selectedModel == chip.Id {
							loc.selectedModel = ""
						} else {
							loc.selectedModel = chip.Id
						}
						c.Services().Invalidate()
					})
				}
			})
		})
}

func (a *Controller) renderAgentContextBreakdownSummary(c *ui.Context, args agentContextFooterArgs, scope agentContextFooterScope, activeModel *agentproto.CodexWireModelStats) {
	t, p, tones, tx, cardBg := args.T, args.P, args.Tones, args.Tx, args.cardBg
	scopeTitle := tx.AgentContextSessionTotal()
	if activeModel != nil {
		scopeTitle = tx.AgentContextModelTotal()
	}
	costStr, priced := wireinspector.FormatOptionalUSD(scope.costUSD, scope.costSource)

	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
				ui.Text(c, scopeTitle).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine().Shrink(0)
				if scope.calls > 0 {
					ui.Text(c, "·").FontSize(10.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
					ui.Text(c, tx.AgentContextCallsFmt(strconv.Itoa(scope.calls))).FontSize(11).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
				}
			})
			ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, formatAgentTokenCount(scope.total)).FontSize(11.5).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine().Shrink(0)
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
				ui.Text(c, formatAgentTokenCount(scope.input)).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine()
			})
			ui.Box(c).Width(0.5).Height(26).Background(statDivider).Shrink(0)
			ui.Column(c).Grow(1.35).MinWidth(0).Padding(7, 10).Gap(2).Children(func() {
				ui.Text(c, tx.AgentContextCached()).FontSize(10.5).FontWeight(500).TextColor(tones.Tertiary).SingleLine()
				ui.Row(c).Gap(5).AlignItems(ui.Baseline).Children(func() {
					ui.Text(c, formatAgentTokenCount(scope.cached)).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine().Shrink(0)
					if scope.hasCache {
						cacheCol := wireinspector.CacheColor(scope.cacheRate, p)
						ui.Text(c, formatAgentContextCachePct(scope.cacheRate)).FontSize(10.5).FontWeight(600).FontFeatures("tnum").TextColor(cacheCol).SingleLine().Shrink(0)
					}
				})
			})
			ui.Box(c).Width(0.5).Height(26).Background(statDivider).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Padding(7, 10).Gap(2).Children(func() {
				ui.Text(c, tx.AgentContextOutput()).FontSize(10.5).FontWeight(500).TextColor(tones.Tertiary).SingleLine()
				ui.Text(c, formatAgentTokenCount(scope.output)).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine()
			})
		})
	})
}

func (a *Controller) renderAgentContextFooter(c *ui.Context, args agentContextFooterArgs) {
	t, p, tones, tx := args.T, args.P, args.Tones, args.Tx
	blk, sv, loc := args.Blk, args.Sv, args.loc
	tu, used, effEngine, sheet := args.tu, args.used, args.effEngine, args.sheet
	footerBg := ui.RGBA(0, 0, 0, 0.16)
	if !t.Dark {
		footerBg = tones.CardBg
	}
	compacting := sv.IsCompacting()

	var snap agentproto.CodexWireTraceSnapshot
	var modelStats []agentproto.CodexWireModelStats
	if wireinspector.SupportsEngine(effEngine) && blk != nil {
		if st := a.Host.WireInspector().State(blk.SessionID); st != nil {
			snap = st.Snapshot
			modelStats = snap.ModelStats
		}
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
			a.renderAgentContextCompactAction(c, args, false)
		})
		return
	}

	scope, activeModel := computeAgentContextFooterScope(loc, tu, modelStats, snap)
	footerCol := ui.Column(c.Key("composer-ctx-footer-"+blk.ID)).FillWidth().Background(footerBg).Padding(10, 16, 12, 16).Gap(9)
	if sheet {
		footerCol.Radius(10).Padding(10, 12)
	}
	footerCol.Children(func() {
		if len(modelStats) > 1 {
			a.renderAgentContextModelFilterRow(c, args, modelStats)
		}
		if compacting {
			ui.Text(c, tx.AgentCompactingAction()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		} else if scope.total > 0 {
			a.renderAgentContextBreakdownSummary(c, args, scope, activeModel)
		} else {
			ui.Text(c, tx.AgentContextTokensOnly(formatAgentTokenCount(used))).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		}
		a.renderAgentContextCompactAction(c, args, true)
	})
}

func (a *Controller) renderAgentDaemonErrBanner(c *ui.Context, p kit.Palette, tx locales.Messages) {
	tone := kit.ResolvePillTone("error", p)
	banner := ui.Row(c.Key("daemon-err-banner")).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(10).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.Host.Material() == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "daemon-err-glyph", tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.Host.AgentMotionDisabled(c))
		ui.Text(c, pathfmt.ShortenHomeInText(a.State.ProviderStat.DaemonErr)).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0).Selectable()

		retryBtn := ui.ButtonBase(c.Key("daemon-err-retry")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Danger.Alpha(0.14)).Border(0.5, p.Danger.Alpha(0.35)).
			Label(tx.AgentDaemonErrorRetry())
		if retryBtn.Pressed() {
			retryBtn.Background(p.Danger.Alpha(0.24))
			if !a.Host.AgentMotionDisabled(c) {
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
