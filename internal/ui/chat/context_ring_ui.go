package chat

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/chat/wireinspector"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strconv"
	"time"
)

type agentContextRingArgs struct {
	T             *ui.Theme
	P             kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	Blk           *kit.UIBlock
	Pv            *PaneView
	Sv            *SessionView
	DisableMotion bool
}

func computeAgentContextRingMetrics(tx locales.Messages, p kit.Palette, used, limit int64) (float32, int, ui.Color, string) {
	frac := float32(0)
	if used > 0 {
		frac = 0.35
	}
	pct := 0
	ringCol := p.Accent
	tooltip := tx.AgentContextTokensOnly(formatAgentTokenCount(used))
	if limit > 0 {
		rawFrac := float64(used) / float64(limit)
		if rawFrac < 0 {
			rawFrac = 0
		} else if rawFrac > 1 {
			rawFrac = 1
		}
		frac = float32(rawFrac)
		pct = min(max(int(math.Round(rawFrac*100)), 0), 100)
		switch {
		case pct >= 90:
			ringCol = p.Danger
		case pct >= 75:
			ringCol = p.Warning
		default:
			ringCol = p.Accent
		}
		tooltip = tx.AgentContextUsedPct(pct)
	}
	return frac, pct, ringCol, tooltip
}

func agentContextPopoverSurfaceColors(t *ui.Theme, p kit.Palette, surf kit.AgentSurfaceSpec) (ui.Color, ui.Color) {
	cardBg := surf.PopoverBg
	cardBorder := surf.PopoverBorder
	if t.Dark {
		if p.Canvas == ui.Hex("#191919") {
			cardBg = ui.Hex("#1c1d22")
		} else {
			cardBg = ui.Hex("#171a24")
		}
		cardBorder = ui.RGBA(255, 255, 255, 0.13)
	} else {
		cardBg = p.Canvas.Mix(ui.Hex("#ffffff"), 0.92)
		cardBorder = p.Text.Alpha(0.11)
	}
	cardBg.A = 255
	return cardBg, cardBorder
}

func styleAgentContextPopoverPanel(t *ui.Theme, panel, ctxBtn ui.Element, cardBg, cardBorder ui.Color, title string) {
	shadowCol := ui.RGBA(0, 0, 0, 0.16)
	if t.Dark {
		shadowCol = ui.RGBA(0, 0, 0, 0.34)
	}
	panel.Column().
		Width(404).MaxWidthPercent(94).
		Margin(0, 0, 6, 0).Radius(16).Clip().
		Background(cardBg).Border(1, cardBorder).
		Shadow(0, 12, 34, 0, shadowCol).AttachEdgeMargin(10).
		AttachTo(ctxBtn, ui.AnchorTopEnd, ui.AnchorBottomEnd).
		Label(title)
	// Subtle instrument surface depth gradient and 1px top specular bevel rim.
	panel.Draw(func(pt *ui.Painter, r ui.Rect) {
		if t.Dark {
			pt.FillGradient(r, ui.LinearGradient{
				Angle: 180,
				Stops: []ui.GradientStop{
					{Color: ui.RGBA(255, 255, 255, 0.04), At: 0},
					{Color: ui.RGBA(0, 0, 0, 0.05), At: 1},
				},
			}, 16)
			pt.Fill(ui.Rect{X: r.X + 12, Y: r.Y + 0.5, W: max(r.W-24, 0), H: 0.9}, ui.RGBA(255, 255, 255, 0.16), 0.45)
		} else {
			pt.FillGradient(r, ui.LinearGradient{
				Angle: 180,
				Stops: []ui.GradientStop{
					{Color: ui.RGBA(255, 255, 255, 0.42), At: 0},
					{Color: ui.RGBA(0, 0, 0, 0.02), At: 1},
				},
			}, 16)
			pt.Fill(ui.Rect{X: r.X + 12, Y: r.Y + 0.5, W: max(r.W-24, 0), H: 0.9}, ui.RGBA(255, 255, 255, 0.90), 0.45)
		}
	})
}

func (a *Controller) renderAgentContextRingControl(c *ui.Context, args agentContextRingArgs) {
	t, p, tones, tx := args.T, args.P, args.Tones, args.Tx
	blk, pv, sv, disableMotion := args.Blk, args.Pv, args.Sv, args.DisableMotion
	if sv == nil || sv.TokenUsage == nil || (sv.TokenUsage.TotalTokens <= 0 && agentContextUsedTokens(sv.TokenUsage) <= 0) {
		if pv != nil && pv.ReqDeck.ContextPopoverOpen {
			pv.ReqDeck.ContextPopoverOpen = false
		}
		return
	}

	tu := sv.TokenUsage
	used := agentContextUsedTokens(tu)
	var limit int64
	if tu.ModelContextWindow != nil && *tu.ModelContextWindow > 0 {
		limit = *tu.ModelContextWindow
	}
	frac, pct, ringCol, tooltip := computeAgentContextRingMetrics(tx, p, used, limit)
	surf := a.Host.AgentSurfaces(t, p)
	cardBg, cardBorder := agentContextPopoverSurfaceColors(t, p, surf)

	ctxBtn := ui.ButtonBase(c.Key("composer-context-"+blk.ID)).
		Height(a.composerMetaControlHeight(c)).MinWidth(kit.WorkspaceControlSize(c, 0)).Padding(0, 7).Radius(6).Gap(5).AlignItems(ui.Center).Shrink(0).
		Label(tx.AgentContextTitle() + " " + tooltip).Tooltip(tooltip).
		AccessSelected(pv.ReqDeck.ContextPopoverOpen)

	loc := ui.Local(ctxBtn, "ctx-popover-anim", func() agentContextPopoverLocal {
		return agentContextPopoverLocal{hoveredIdx: -1, weights: [4]float32{1, 1, 1, 1}}
	})
	if loc.LastSessionID != blk.SessionID {
		loc.LastSessionID = blk.SessionID
		loc.selectedModel = ""
	}
	if !pv.ReqDeck.ContextPopoverOpen {
		loc.OpenedAt = time.Time{}
		loc.initialized = false
		loc.hoveredIdx = -1
		loc.weights = [4]float32{1, 1, 1, 1}
		loc.lifts = [4]float32{}
		loc.pillAlpha = 0
		loc.sweepStartedAt = time.Time{}
		loc.lastTick = time.Time{}
	}

	effEngine := a.effectivePaneEngine(blk, pv)
	if ctxBtn.Pressed() {
		ctxBtn.Background(p.Pressed)
		if !disableMotion && !kit.UsesTouchControls(c) {
			ctxBtn.Scale(0.96, 0.96)
		}
	} else if pv.ReqDeck.ContextPopoverOpen {
		ctxBtn.Background(surf.RowSelected)
	} else if ctxBtn.Hovered() {
		ctxBtn.Background(surf.RowHover)
	}

	ctxBtn.Children(func() {
		ringBox := ui.Box(c).Size(14, 14).Center().Shrink(0)
		if pct >= 75 {
			ringBox.Draw(func(pt *ui.Painter, r ui.Rect) {
				kit.DrawHD2DGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.68, ringCol, kit.MapBoolFloat(t.Dark, 0.32, 0.22))
			})
		}
		ringBox.Children(func() {
			kit.RenderPixelProgressRing(c, "composer-ctx-ring-"+blk.ID, 14, frac*100, ringCol, disableMotion)
		})
		if limit > 0 {
			pctCol := tones.Secondary
			if pct >= 75 {
				pctCol = ringCol
			}
			ui.Text(c, strconv.Itoa(pct)+"%").FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(pctCol).SingleLine()
		}
	})
	ctxBtn.OnClick(func() {
		a.Host.TouchHapticSelection(c)
		pv.ReqDeck.ContextPopoverOpen = !pv.ReqDeck.ContextPopoverOpen
		if pv.ReqDeck.ContextPopoverOpen && !disableMotion && !c.Instant() {
			loc.OpenedAt = c.Now()
		} else {
			loc.OpenedAt = time.Time{}
		}
		if pv.ReqDeck.ContextPopoverOpen && wireinspector.SupportsEngine(effEngine) && blk.SessionID != "" {
			a.Host.WireInspector().FetchTrace(blk.SessionID, false)
		}
	})

	kit.PhonePopoverOrSheet(c, ctxBtn, kit.PhonePopoverSheetOpts{Key: "context-ring-sheet-" + blk.ID, Open: &pv.ReqDeck.ContextPopoverOpen, Title: tx.AgentContextTitle(),
		SheetBg: cardBg, BorderCol: cardBorder, OnOpenSheet: func() { pv.CompFocus.ComposerFocused = false }}, func(panel ui.Element, sheet bool) {
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			pv.ReqDeck.ContextPopoverOpen = false
		})
		now := c.Now()
		snapNow := disableMotion || c.Instant()
		if !sheet {
			styleAgentContextPopoverPanel(t, panel, ctxBtn, cardBg, cardBorder, tx.AgentContextTitle())
		}

		hasBreakdown := kit.AgentContextHasBreakdown(tu)
		cats := kit.AgentContextCategories(t.Dark, p, tx, tu, used)
		targetSegs := kit.ComputeAgentContextSegments(cats, used, frac)

		animSt := advanceAgentContextSweep(loc, targetSegs, used, frac, now, snapNow)
		detectedHover, needHoverFrame := resolveAndSmoothContextHover(c, panel, loc, ctxHoverInput{
			cats: cats, used: used, now: now, hasBreakdown: hasBreakdown, snapNow: snapNow,
		})
		if animSt.needFrame || needHoverFrame {
			c.AnimationFrame()
		}
		a.renderAgentContextPopoverMainBody(c, args, loc, &ctxPopoverBodyState{
			cats:          cats,
			used:          used,
			limit:         limit,
			ringCol:       ringCol,
			detectedHover: detectedHover,
			sweepProgress: animSt.sweepProgress,
			hasBreakdown:  hasBreakdown,
			snapNow:       snapNow,
			sheet:         sheet,
		})
		renderAgentContextTelemetryStrip(c, args, tu, sheet)
		ui.Box(c).FillWidth().Height(1).Background(tones.CardBorder)
		if wireinspector.SupportsEngine(effEngine) && blk.SessionID != "" {
			if st := a.Host.WireInspector().State(blk.SessionID); st == nil || (!st.LoadedOnce && !st.Loading) {
				a.Host.WireInspector().FetchTrace(blk.SessionID, false)
			}
		}
		a.renderAgentContextFooter(c, agentContextFooterArgs{T: t, P: p, Tones: tones, Surf: surf, Tx: tx, Blk: blk, Pv: pv, Sv: sv, loc: loc, tu: tu, used: used, cardBg: cardBg, effEngine: effEngine, sheet: sheet, DisableMotion: disableMotion})
	})
}

func formatAgentContextCachePct(rate float64) string {
	pct := rate * 100.0
	if pct >= 99.95 {
		return "100%"
	}
	if pct > 0 && pct < 0.1 {
		return "<0.1%"
	}
	return fmt.Sprintf("%.1f%%", pct)
}

type ctxSweepResult struct {
	sweepProgress float32
	needFrame     bool
}

type ctxPopoverBodyState struct {
	cats          [4]agentContextCategory
	used          int64
	limit         int64
	ringCol       ui.Color
	detectedHover int
	sweepProgress float32
	hasBreakdown  bool
	snapNow       bool
	sheet         bool
}

func advanceAgentContextSweep(
	loc *agentContextPopoverLocal,
	targetSegs [4]kit.AgentContextArcSeg,
	used int64,
	frac float32,
	now time.Time,
	snapNow bool,
) ctxSweepResult {
	if !loc.initialized {
		loc.initialized = true
		loc.hoveredIdx = -1
		loc.weights = [4]float32{1, 1, 1, 1}
		loc.lifts = [4]float32{}
		loc.pillY = 0
		loc.pillAlpha = 0
		loc.lastTargetUsed = used
		loc.lastTargetFrac = frac
		loc.lastTick = now
		if snapNow {
			loc.animFrac = frac
			loc.animUsed = float64(used)
			for i := range targetSegs {
				loc.animSegs[i] = [2]float32{targetSegs[i].Start, targetSegs[i].End}
			}
			loc.sweepStartedAt = time.Time{}
		} else {
			loc.sweepFromFrac = 0
			loc.sweepFromUsed = 0
			loc.sweepFromSegs = [4][2]float32{}
			loc.animFrac = 0
			loc.animUsed = 0
			loc.animSegs = [4][2]float32{}
			loc.sweepStartedAt = now
			loc.sweepDur = 0.26
		}
	} else if used != loc.lastTargetUsed || math.Abs(float64(frac-loc.lastTargetFrac)) > 0.002 {
		loc.lastTargetUsed = used
		loc.lastTargetFrac = frac
		if snapNow {
			loc.animFrac = frac
			loc.animUsed = float64(used)
			for i := range targetSegs {
				loc.animSegs[i] = [2]float32{targetSegs[i].Start, targetSegs[i].End}
			}
			loc.sweepStartedAt = time.Time{}
		} else {
			loc.sweepFromFrac = loc.animFrac
			loc.sweepFromUsed = loc.animUsed
			loc.sweepFromSegs = loc.animSegs
			loc.sweepStartedAt = now
			loc.sweepDur = 0.24
		}
	}

	needAnimFrame := false
	sweepProgress := float32(1)
	if snapNow || loc.sweepStartedAt.IsZero() {
		loc.animFrac = frac
		loc.animUsed = float64(used)
		for i := range targetSegs {
			loc.animSegs[i] = [2]float32{targetSegs[i].Start, targetSegs[i].End}
		}
		loc.sweepStartedAt = time.Time{}
	} else {
		dur := loc.sweepDur
		if dur <= 0 {
			dur = 0.26
		}
		raw := now.Sub(loc.sweepStartedAt).Seconds() / dur
		if raw < 0 {
			raw = 0
		}
		if raw >= 0.9999 {
			loc.animFrac = frac
			loc.animUsed = float64(used)
			for i := range targetSegs {
				loc.animSegs[i] = [2]float32{targetSegs[i].Start, targetSegs[i].End}
			}
			loc.sweepStartedAt = time.Time{}
		} else {
			inv := 1.0 - raw
			u := float32(1.0 - inv*inv*inv*inv)
			sweepProgress = u
			loc.animFrac = loc.sweepFromFrac + (frac-loc.sweepFromFrac)*u
			loc.animUsed = loc.sweepFromUsed + (float64(used)-loc.sweepFromUsed)*float64(u)
			for i := range targetSegs {
				loc.animSegs[i][0] = loc.sweepFromSegs[i][0] + (targetSegs[i].Start-loc.sweepFromSegs[i][0])*u
				loc.animSegs[i][1] = loc.sweepFromSegs[i][1] + (targetSegs[i].End-loc.sweepFromSegs[i][1])*u
			}
			needAnimFrame = true
		}
	}

	return ctxSweepResult{sweepProgress: sweepProgress, needFrame: needAnimFrame}
}

type ctxHoverInput struct {
	cats         [4]agentContextCategory
	used         int64
	now          time.Time
	hasBreakdown bool
	snapNow      bool
}

func resolveAndSmoothContextHover(
	c *ui.Context,
	panel ui.Element,
	loc *agentContextPopoverLocal,
	in ctxHoverInput,
) (int, bool) {
	cats, used, now, hasBreakdown, snapNow := in.cats, in.used, in.now, in.hasBreakdown, in.snapNow
	needAnimFrame := false
	// Resolve hover from committed bounds BEFORE building right-column inspector so text & donut spotlight update together on frame 1.
	px, py, pOver := panel.PointerPosition()
	_ = panel.Hovered()
	panelRect := panel.LayoutBounds()
	detectedHover := -1
	if (hasBreakdown || used == 0) && pOver && panelRect.W > 0 {
		wx := panelRect.X + px
		wy := panelRect.Y + py
		for i := range cats {
			if rr := loc.rowHandles[i].Bounds(c); rr.W > 0 && wx >= rr.X && wx < rr.X+rr.W && wy >= rr.Y && wy < rr.Y+rr.H {
				detectedHover = i
				break
			}
		}
		if detectedHover < 0 {
			if dr := loc.donutHandle.Bounds(c); dr.W > 0 && wx >= dr.X && wx < dr.X+dr.W && wy >= dr.Y && wy < dr.Y+dr.H {
				detectedHover = kit.AgentHitTestDonutSegment(wx-dr.X, wy-dr.Y, dr.W, 37.0, 58.5, kit.AgentSegsFromAnim(loc.animSegs))
			}
		}
	}

	dt := float64(0)
	if !loc.lastTick.IsZero() {
		dt = now.Sub(loc.lastTick).Seconds()
		if dt < 0 {
			dt = 0
		}
	}
	loc.lastTick = now
	prevHover := loc.hoveredIdx
	loc.hoveredIdx = detectedHover

	hoverAlpha := float32(1)
	liftAlpha := float32(1)
	pillGlideAlpha := float32(1)
	if !snapNow && dt < 0.35 {
		if dt == 0 {
			hoverAlpha = 0
			liftAlpha = 0
			pillGlideAlpha = 0
		} else {
			hoverAlpha = float32(1 - math.Exp(-dt/0.036))
			liftAlpha = float32(1 - math.Exp(-dt/0.034))
			pillGlideAlpha = float32(1 - math.Exp(-dt/0.030))
		}
	}
	for i := range cats {
		targetW := float32(1.0)
		targetLift := float32(0.0)
		if detectedHover >= 0 {
			if detectedHover == i {
				targetW = 1.35
				targetLift = 1.0
			} else {
				targetW = 0.28
			}
		}
		if snapNow || dt >= 0.35 {
			loc.weights[i] = targetW
			loc.lifts[i] = targetLift
		} else {
			if hoverAlpha > 0 {
				loc.weights[i] += (targetW - loc.weights[i]) * hoverAlpha
			}
			if math.Abs(float64(targetW-loc.weights[i])) < 0.008 {
				loc.weights[i] = targetW
			} else {
				needAnimFrame = true
			}
			if liftAlpha > 0 {
				loc.lifts[i] += (targetLift - loc.lifts[i]) * liftAlpha
			}
			if math.Abs(float64(targetLift-loc.lifts[i])) < 0.008 {
				loc.lifts[i] = targetLift
			} else {
				needAnimFrame = true
			}
		}
	}

	// Update shared gliding legend row pill position, color, and opacity.
	targetPillAlpha := float32(0)
	if detectedHover >= 0 {
		targetPillAlpha = 1
		targetCol := cats[detectedHover].Color
		targetPillY := float32(detectedHover) * 29
		rowsBounds := loc.rowsColHandle.Bounds(c)
		rowBounds := loc.rowHandles[detectedHover].Bounds(c)
		if rowsBounds.W > 0 && rowBounds.W > 0 {
			targetPillY = rowBounds.Y - rowsBounds.Y
		}
		if loc.pillAlpha < 0.02 || snapNow || dt >= 0.35 {
			loc.pillY = targetPillY
			loc.pillColor = targetCol
		} else if pillGlideAlpha > 0 {
			loc.pillY += (targetPillY - loc.pillY) * pillGlideAlpha
			loc.pillColor = loc.pillColor.Mix(targetCol, pillGlideAlpha)
		}
		if !snapNow && dt < 0.35 {
			if math.Abs(float64(targetPillY-loc.pillY)) < 0.25 {
				loc.pillY = targetPillY
				loc.pillColor = targetCol
			} else {
				needAnimFrame = true
			}
		}
	}
	if snapNow || dt >= 0.35 {
		loc.pillAlpha = targetPillAlpha
	} else {
		if pillGlideAlpha > 0 {
			loc.pillAlpha += (targetPillAlpha - loc.pillAlpha) * pillGlideAlpha
		}
		if math.Abs(float64(targetPillAlpha-loc.pillAlpha)) < 0.01 {
			loc.pillAlpha = targetPillAlpha
		} else {
			needAnimFrame = true
		}
	}

	if !snapNow && detectedHover != prevHover {
		for i := range cats {
			targetW := float32(1.0)
			targetLift := float32(0.0)
			if detectedHover >= 0 {
				if detectedHover == i {
					targetW = 1.35
					targetLift = 1.0
				} else {
					targetW = 0.28
				}
			}
			if math.Abs(float64(targetW-loc.weights[i])) >= 0.008 || math.Abs(float64(targetLift-loc.lifts[i])) >= 0.008 {
				needAnimFrame = true
				break
			}
		}
		if math.Abs(float64(targetPillAlpha-loc.pillAlpha)) >= 0.01 {
			needAnimFrame = true
		}
	}

	return detectedHover, needAnimFrame
}

func (a *Controller) renderAgentContextPopoverMainBody(
	c *ui.Context,
	args agentContextRingArgs,
	loc *agentContextPopoverLocal,
	bs *ctxPopoverBodyState,
) {
	t, p, tones, tx, blk := args.T, args.P, args.Tones, args.Tx, args.Blk
	cats, used, limit, ringCol := bs.cats, bs.used, bs.limit, bs.ringCol
	detectedHover, sweepProgress := bs.detectedHover, bs.sweepProgress
	hasBreakdown, snapNow, sheet := bs.hasBreakdown, bs.snapNow, bs.sheet
	// Two-column main body
	bodyPadTop, bodyPadX, bodyPadBot := float32(16), float32(16), float32(10)
	if sheet {
		bodyPadTop, bodyPadX, bodyPadBot = 4, 2, 6
	}
	ui.Row(c).FillWidth().Padding(bodyPadTop, bodyPadX, bodyPadBot, bodyPadX).Gap(14).AlignItems(ui.Center).Children(func() {
		// Left column: 132x132 stippled donut with synchronized tabular hero readout.
		donutBox := ui.Box(c.Key("composer-ctx-donut-"+blk.ID)).Bind(&loc.donutHandle).Size(132, 132).Shrink(0)
		_, _, _ = donutBox.PointerPosition()
		donutBox.Draw(func(pt *ui.Painter, r ui.Rect) {
			kit.DrawAgentStippledDonut(pt, kit.AgentStippledDonutOpts{
				R: r, Dark: t.Dark, P: p, Tones: tones, Cats: cats,
				AnimSegs: loc.animSegs, Weights: loc.weights, Lifts: loc.lifts,
				HoveredIdx: detectedHover, SweepProgress: sweepProgress, FallbackFrac: loc.animFrac, FallbackCol: ringCol,
			})
		})
		donutBox.Center().Children(func() {
			dispUsed := int64(math.Round(loc.animUsed))
			centerPct := min(max(int(math.Round(float64(loc.animFrac)*100)), 0), 100)
			heroCenter := formatAgentTokenCount(dispUsed)
			if limit > 0 {
				heroCenter = strconv.Itoa(centerPct) + "%"
			}
			ui.Column(c).AlignItems(ui.Center).Gap(1).Children(func() {
				ui.Text(c, heroCenter).FontSize(kit.FontDisplay).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(p.Text).SingleLine()
				ui.Text(c, tx.AgentContextUsedShort()).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine()
			})
		})

		// Right column: title, rolling hero usage, live inspector, and 4 interactive category rows.
		ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
			ui.Text(c, tx.AgentContextTitle()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).SingleLine()

			dispUsed := int64(math.Round(loc.animUsed))
			ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Baseline).Children(func() {
				ui.Text(c, formatAgentTokenCount(dispUsed)).FontSize(kit.FontDisplay).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(p.Text).SingleLine()
				limitText := tx.AgentContextTokensUnit()
				if limit > 0 {
					limitText = tx.AgentContextOfLimit(formatAgentTokenCount(limit))
				}
				ui.Text(c, limitText).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(tones.Secondary).MinWidth(0).SingleLine()
			})

			if limit > 0 {
				// loc.animFrac already sweeps smoothly on open; snap bar to track it 1:1 with zero trailing lag.
				kit.RenderHD2DDitherProgressBar(c, "ctx-popover-dither-"+blk.ID, p, pixelart.DitherProgressBarSpec{Height: 6, Frac: loc.animFrac, Dark: t.Dark, OverridePrimary: ringCol, DisableMotion: true})
			}

			// Fixed-height single-line inspector sub-header prevents hover layout jump.
			ui.Row(c).FillWidth().Height(16).AlignItems(ui.Center).Gap(6).Children(func() {
				if detectedHover >= 0 && detectedHover < len(cats) {
					hCat := cats[detectedHover]
					ui.Text(c, hCat.Label).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(hCat.Color).SingleLine()
					detail := formatAgentTokenCount(hCat.Val)
					if limit > 0 {
						detail = tx.AgentContextSliceShare(formatAgentTokenCount(hCat.Val), kit.AgentFormatWindowShare(hCat.Val, limit))
					}
					ui.Text(c, detail).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(tones.Secondary).MinWidth(0).SingleLine()
				} else if limit > 0 {
					free := max(limit-used, 0)
					ui.Text(c, tx.AgentContextFreeTokens(formatAgentTokenCount(free))).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(tones.Secondary).SingleLine()
				}
			})

			rowsCol := ui.Column(c.Key("composer-ctx-rows-" + blk.ID)).Bind(&loc.rowsColHandle).FillWidth().Gap(3)
			rowsCol.Draw(func(pt *ui.Painter, r ui.Rect) {
				if loc.pillAlpha <= 0.01 {
					return
				}
				pillRect := ui.Rect{X: r.X, Y: r.Y + loc.pillY, W: r.W, H: 26}
				pt.Fill(pillRect, loc.pillColor.Alpha(0.115*loc.pillAlpha), 7)
				pt.Stroke(pillRect, loc.pillColor.Alpha(0.34*loc.pillAlpha), 0.75, 7)
			})
			rowsCol.Children(func() {
				for i, cat := range cats {
					w := loc.weights[i]
					row := ui.Row(c.Key("composer-ctx-row-"+cat.ID+"-"+blk.ID)).
						Bind(&loc.rowHandles[i]).
						FillWidth().Height(26).Padding(0, 7).Radius(7).Gap(7).
						AlignItems(ui.Center)
					_, _, _ = row.PointerPosition()
					_ = row.Hovered()

					rowFocused := detectedHover == i || w > 1.03
					labelCol := tones.Secondary
					valCol := p.Text
					glyphCol := cat.Color
					badgeFillAlpha := float32(0.12)
					badgeBorderAlpha := float32(0.28)
					if rowFocused {
						tFocus := min(max((w-1.0)/0.35, 0), 1)
						if snapNow {
							tFocus = 1
						}
						labelCol = p.Text
						badgeFillAlpha += 0.10 * tFocus
						badgeBorderAlpha += 0.22 * tFocus
					} else if detectedHover >= 0 || w < 0.97 {
						tDim := min(max((1.0-w)/0.72, 0), 1)
						labelCol = tones.Secondary.Mix(tones.Tertiary, tDim*0.75)
						valCol = p.Text.Alpha(1.0 - 0.52*tDim)
						glyphCol = cat.Color.Alpha(1.0 - 0.58*tDim)
						badgeFillAlpha *= 1.0 - 0.45*tDim
						badgeBorderAlpha *= 1.0 - 0.45*tDim
					}

					row.Children(func() {
						ui.Box(c).Size(15, 15).Radius(4).
							Background(cat.Color.Alpha(badgeFillAlpha)).
							Border(0.5, cat.Color.Alpha(badgeBorderAlpha)).
							Center().Shrink(0).
							Children(func() {
								ui.Box(c).Size(9, 9).Draw(func(pt *ui.Painter, r ui.Rect) {
									kit.DrawAgentContextCategoryGlyph(pt, r, cat.Glyph, glyphCol)
								})
							})
						ui.Text(c, cat.Label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(labelCol).Grow(1).MinWidth(0).SingleLine()
						valText := formatAgentTokenCount(cat.Val)
						if used > 0 && !hasBreakdown {
							valText = "—"
							valCol = tones.Tertiary
						}
						ui.Text(c, valText).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(valCol).SingleLine()
					})
				}
			})
		})
	})

}

func renderAgentContextTelemetryStrip(c *ui.Context, args agentContextRingArgs, tu *agentproto.TokenUsageSnapshot, sheet bool) {
	t, p, tones, tx := args.T, args.P, args.Tones, args.Tx
	// Two-up recessed telemetry strip: Cache hit rate and tokens/s throughput.
	cacheText, cacheLive, hasCache := kit.AgentContextCacheHitDisplay(tu)
	tpsRate, hasTPS := kit.FormatAgentTokensPerSec(tu.TokensPerSecond)
	tpsText := "—"
	if hasTPS {
		tpsText = tx.AgentContextTokensPerSec(tpsRate)
	}
	pillBg := ui.RGBA(0, 0, 0, 0.22)
	pillBorder := ui.RGBA(255, 255, 255, 0.08)
	if !t.Dark {
		pillBg = tones.CardBg
		pillBorder = tones.CardBorder
	}
	stripPadX, stripPadBot := float32(16), float32(12)
	if sheet {
		stripPadX, stripPadBot = 2, 6
	}
	ui.Row(c).FillWidth().Padding(0, stripPadX, stripPadBot, stripPadX).Gap(8).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Height(28).Padding(0, 10).Radius(8).Gap(6).
			AlignItems(ui.Center).Background(pillBg).Border(0.5, pillBorder).
			Children(func() {
				dotCol := p.Info
				valCol := p.Text
				if !hasCache {
					dotCol = tones.Tertiary
					valCol = tones.Tertiary
				} else if !cacheLive {
					dotCol = p.Info.Alpha(0.55)
					valCol = tones.Secondary
				}
				ui.Box(c).Size(6, 6).Radius(2).Background(dotCol).Shrink(0)
				ui.Text(c, tx.AgentContextCacheHitRate()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).Grow(1).MinWidth(0).SingleLine()
				ui.Text(c, cacheText).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(valCol).Shrink(0).SingleLine()
			})

		ui.Row(c).Grow(1).MinWidth(0).Height(28).Padding(0, 10).Radius(8).Gap(6).
			AlignItems(ui.Center).Background(pillBg).Border(0.5, pillBorder).
			Children(func() {
				dotCol := p.Success
				valCol := p.Text
				if !hasTPS {
					dotCol = tones.Tertiary
					valCol = tones.Tertiary
				}
				ui.Box(c).Size(6, 6).Radius(2).Background(dotCol).Shrink(0)
				ui.Text(c, tx.AgentContextSpeedLabel()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).Grow(1).MinWidth(0).SingleLine()
				ui.Text(c, tpsText).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(valCol).Shrink(0).SingleLine()
			})
	})

}
