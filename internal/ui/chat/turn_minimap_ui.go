package chat

import (
	"math"
	"strconv"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

const (
	// turnMinimapContentGutter reserves space for chat column indicators that
	// protrude left of colLeft (AgentTraceStatusGutter at -9pt, expanded step
	// status dots at -14pt).
	turnMinimapContentGutter = float32(14)

	// turnMinimapMinColLeft hides the left rail when an auxiliary narrow pane
	// (such as a slim SideChat drawer) leaves less than 20pt left of the column.
	turnMinimapMinColLeft = float32(20)

	// turnMinimapOuterCenter mirrors the right-side translation orb (Right(18))
	// so the left rail sits cleanly at the outer edge on regular desktop windows
	// instead of visually grouping with Markdown list bullets.
	turnMinimapOuterCenter = float32(20)

	// turnMinimapMaxContentDist caps how far the rail can drift from the
	// reading column on ultrawide displays while staying well clear of prose.
	turnMinimapMaxContentDist = float32(148)

	// turnMinimapCompactThreshold switches to the quieter compact resting style
	// in tight left margins (small windows, split panes, and full-width mode).
	turnMinimapCompactThreshold = float32(48)

	turnMinimapRailPadX    = float32(2)
	turnMinimapRailPadY    = float32(4)
	turnMinimapStandardW   = float32(16)
	turnMinimapCompactW    = float32(12)
	turnMinimapSlotH       = float32(11)
	turnMinimapMinViewH    = float32(140)
	turnMinimapMinMaxDots  = 5
	turnMinimapCapMaxDots  = 20
	turnMinimapMinScrollMY = float32(40)
)

type turnMinimapLayout struct {
	railLeft   float32
	railW      float32
	slotW      float32
	dotCenterX float32
	maxDots    int
	compact    bool
}

// resolveTurnMinimapLayout computes horizontal placement, rail width, resting
// density, and vertical dot cap across desktop, split-pane, and ultrawide
// viewports using the free margin outside the column's 14pt left-gutter zone.
func resolveTurnMinimapLayout(viewW, viewH, colMaxW float32, lane kit.ChatCanvasLane) (turnMinimapLayout, bool) {
	if viewW <= 0 || (viewH > 0 && viewH < turnMinimapMinViewH) {
		return turnMinimapLayout{}, false
	}
	colLeft := (viewW - colMaxW) / 2
	if lane.OffCenter() {
		colLeft = lane.Left
	} else if lane.Left > 0 {
		colLeft = max(lane.Left, colLeft)
	}
	if colLeft < turnMinimapMinColLeft {
		return turnMinimapLayout{}, false
	}

	freeW := colLeft - turnMinimapContentGutter
	dotCenterX := max(float32(10), min(turnMinimapOuterCenter, freeW*0.6))
	if capCenter := colLeft - turnMinimapMaxContentDist; capCenter > dotCenterX {
		dotCenterX = capCenter
	}

	compact := colLeft < turnMinimapCompactThreshold
	slotW := turnMinimapStandardW
	if compact {
		slotW = turnMinimapCompactW
	}
	railW := slotW + 2*turnMinimapRailPadX
	railLeft := max(float32(2), dotCenterX-railW/2)

	effH := viewH
	if effH <= 0 {
		effH = 720
	}
	maxDots := int((effH*0.48 - 2*turnMinimapRailPadY) / turnMinimapSlotH)
	maxDots = max(turnMinimapMinMaxDots, min(turnMinimapCapMaxDots, maxDots))

	return turnMinimapLayout{
		railLeft:   railLeft,
		railW:      railW,
		slotW:      slotW,
		dotCenterX: railLeft + railW/2,
		maxDots:    maxDots,
		compact:    compact,
	}, true
}

func sampleTurnMinimapIndices(n, maxDots int, dst []int) []int {
	indices := dst[:0]
	if n <= 0 || maxDots <= 0 {
		return indices
	}
	if n <= maxDots || maxDots == 1 {
		limit := min(n, maxDots)
		for i := 0; i < limit; i++ {
			indices = append(indices, i)
		}
		return indices
	}
	for k := 0; k < maxDots; k++ {
		idx := int(math.Round(float64(k) * float64(n-1) / float64(maxDots-1)))
		if len(indices) == 0 || indices[len(indices)-1] != idx {
			indices = append(indices, idx)
		}
	}
	return indices
}

func turnMinimapDotVisual(compact, railHovered, isActive, dotHovered bool, p kit.Palette) (float32, ui.Color) {
	switch {
	case isActive && dotHovered:
		return 5.0, p.Text.Alpha(0.95)
	case isActive && railHovered:
		return 4.8, p.Text.Alpha(0.90)
	case isActive && compact:
		return 3.6, p.Text.Alpha(0.56)
	case isActive:
		return 4.4, p.Text.Alpha(0.80)
	case dotHovered:
		return 5.0, p.Text.Alpha(0.72)
	case railHovered:
		return 3.8, p.Text.Alpha(0.32)
	case compact:
		return 2.8, p.Text.Alpha(0.18)
	default:
		return 3.6, p.Text.Alpha(0.24)
	}
}

func (a *Controller) renderAgentTurnMinimap(c *ui.Context, args agentTurnMinimapArgs) {
	p, tones, tx, blockID, pv, colMaxW, lane :=
		args.P, args.Tones, args.Tx, args.BlockID, args.Pv, args.ColMaxW, args.lane
	if pv == nil || a.Host.UseTouchUI(c) {
		return
	}
	n := len(pv.turnMinimapY)
	if n < 2 {
		return
	}
	if pv.Scroll.MaxY <= turnMinimapMinScrollMY && pv.Scroll.Y <= 2 {
		return
	}
	viewW := pv.MdLayout.ChatViewportBounds.W
	viewH := pv.MdLayout.ChatViewportBounds.H
	layout, ok := resolveTurnMinimapLayout(viewW, viewH, colMaxW, lane)
	if !ok {
		return
	}
	effH := viewH
	if effH <= 0 {
		effH = 720
	}

	probeY := pv.Scroll.Y + effH*0.26
	activeIdx := 0
	for i, ty := range pv.turnMinimapY {
		if ty <= probeY+8 {
			activeIdx = i
		} else {
			break
		}
	}
	if pv.Creating.PinnedBottom || (pv.Scroll.MaxY > 0 && pv.Scroll.Y >= pv.Scroll.MaxY-2) {
		activeIdx = n - 1
	}

	var idxBuf [turnMinimapCapMaxDots]int
	indices := sampleTurnMinimapIndices(n, layout.maxDots, idxBuf[:0])

	disableMotion := a.Host.AgentMotionDisabled(c)
	glideAnim := a.Host.AgentScrollGlideAnim()
	rail := ui.Column(c.Key("turn-minimap-"+blockID)).
		Absolute().Left(layout.railLeft).TopPercent(48).TranslatePercent(0, -50).ZIndex(6).
		Padding(turnMinimapRailPadY, turnMinimapRailPadX).
		Radius(layout.railW / 2).
		Gap(0).AlignItems(ui.Center)
	railHovered := rail.Hovered()
	if railHovered {
		if c.Theme().Dark {
			rail.Background(p.SurfaceRaised.Alpha(0.92)).
				Border(0.5, p.BorderStrong.Alpha(0.75)).
				Shadow(0, 3, 12, -2, ui.RGBA(0, 0, 0, 0.34))
		} else {
			rail.Background(ui.RGBA(255, 255, 255, 0.90)).
				Border(0.5, tones.CardBorder.Alpha(0.80)).
				Shadow(0, 2, 10, -2, ui.RGBA(15, 18, 30, 0.09))
		}
	}
	if !disableMotion {
		kit.ApplyHoverColorTransition(c, rail)
	}
	rail.Children(func() {
		for slot, idx := range indices {
			isActive := idx == activeIdx
			if n > layout.maxDots && !isActive && slot < len(indices)-1 {
				isActive = activeIdx >= idx && activeIdx < indices[slot+1]
			}
			tip := ""
			if idx < len(pv.turnMinimapLabels) {
				tip = pv.turnMinimapLabels[idx]
			}
			if tip == "" {
				tip = tx.AgentTurnJumpTooltip(idx + 1)
			}
			dotBtn := ui.ButtonBase(c.Key("turn-dot-"+blockID+"-"+strconv.Itoa(idx))).
				Size(layout.slotW, turnMinimapSlotH).Center().Radius(layout.slotW / 2).
				Label(tip).Tooltip(tip)
			dotHovered := dotBtn.Hovered() || dotBtn.Pressed()
			dotSize, dotCol := turnMinimapDotVisual(layout.compact, railHovered, isActive, dotHovered, p)
			dotBtn.Children(func() {
				dot := ui.Box(c).Size(dotSize, dotSize).Radius(dotSize / 2).Background(dotCol)
				if !disableMotion {
					kit.ApplyHoverColorTransition(c, dot)
				}
			})
			targetY := max(float32(0), pv.turnMinimapY[idx]-18)
			dotBtn.OnClick(func() {
				pv.ScrollAnchor.PinnedTopFollow = false
				pv.Creating.PinnedBottom = false
				pv.ScrollAnchor.HoldScrollFrames = 0
				if disableMotion {
					pv.Scroll.Y = targetY
				} else {
					pv.Scroll.ScrollTo(0, targetY, glideAnim)
				}
			})
		}
	})
}
