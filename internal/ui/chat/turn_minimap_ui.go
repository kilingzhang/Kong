package chat

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

func turnMinimapDotVisual(compact, railHovered, isActive, dotHovered bool, p kit.Palette) (float32, s.Color) {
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

// turnRail is a dot for each turn of a long chat, beside the messages, which leads
// there. Dots stand for several turns where there are more than fit.
type turnRail struct {
	*messageList
	at   turnMinimapLayout
	rail ui.Element
	// now is the turn that is read.
	now func() int
}

// turnRailNow is what the dots are made from.
type turnRailNow struct {
	Shows bool
	At    turnMinimapLayout
	Turns int
}

func (m *messageList) turnRailNow() turnRailNow {
	now := turnRailNow{Turns: len(m.rows.Turns)}
	if now.Turns < 2 {
		return turnRailNow{}
	}
	now.At, now.Shows = resolveTurnMinimapLayout(m.PaneW(), m.list.Size().Get().Height, m.column().Most, m.column().Lane)
	if !now.Shows {
		return turnRailNow{}
	}
	return now
}

// turnsBeside draws the dots, for a mouse.
func (m *messageList) turnsBeside() {
	if m.Bot || kit.UsesTouchControls() {
		return // a chat with a Bot is a plain conversation
	}
	scrolls := ui.NewMemo(func() bool { return m.Pv.Scroll.MaxY() > turnMinimapMinScrollMY || m.Pv.Scroll.Y() > 2 }).Get
	live.Show(scrolls, func() {
		live.From(m.turnRailNow, func(now turnRailNow) {
			if now.Shows {
				turnRail{messageList: m, at: now.At, now: live.Of(m.turnRead)}.render(now.Turns)
			}
		})
	})
}

// turnRead is the turn a little below the top of the view, or the last one at the
// end of the chat.
func (m *messageList) turnRead() int {
	last := len(m.rows.Turns) - 1
	if m.Pv.Scroll.Y() >= m.Pv.Scroll.MaxY()-2 {
		return last
	}
	i := m.list.RowAt(m.list.Size().Get().Height*.26 + 8)
	if i < 0 || i >= len(m.rows.List) || m.rows.List[i].Kind == chatRowEnd {
		return last
	}
	return max(0, min(last, m.rows.List[i].Turn))
}

func (r turnRail) render(turns int) {
	p, width := r.P, r.at.railW
	r.rail = ui.Column().Key("turn-minimap-"+r.Blk.ID).Style(s.Position(s.Absolute), s.Left(r.at.railLeft), s.Top(s.Percent(48)), s.TranslatePercent(0, -50), s.ZIndex(6),
		s.Padding(turnMinimapRailPadY, turnMinimapRailPadX), s.Radius(width/2), s.Align(s.Center))
	look := s.Of(s.Background(s.RGBA(255, 255, 255, .90)), s.BorderColor(r.Tones.CardBorder.Alpha(.80)), s.Shadow(s.BoxShadow{Y: 2, Blur: 10, Spread: -2, Color: s.RGBA(15, 18, 30, .09)}))
	if r.T.Dark {
		look = s.Of(s.Background(p.SurfaceRaised.Alpha(.92)), s.BorderColor(p.BorderStrong.Alpha(.75)), s.Shadow(s.BoxShadow{Y: 3, Blur: 12, Spread: -2, Color: s.RGBA(0, 0, 0, .34)}))
	}
	r.rail.Style(s.Hover(s.BorderWidth(.5), look))
	kit.ApplyHoverColorTransition(r.rail)
	r.rail.Children(func() {
		dots := sampleTurnMinimapIndices(turns, r.at.maxDots, nil)
		for i, turn := range dots {
			next := turns
			if i+1 < len(dots) {
				next = dots[i+1]
			}
			r.dot(turn, next)
		}
	})
}

// dot leads to a turn, and stands for those up to next too.
func (r turnRail) dot(turn, next int) {
	label := live.Of(func() string {
		if turn < len(r.rows.Labels) && r.rows.Labels[turn] != "" {
			return r.rows.Labels[turn]
		}
		return r.Tx.AgentTurnJumpTooltip(turn + 1)
	})
	btn := ui.ButtonBase().Style(s.Width(r.at.slotW), s.Height(turnMinimapSlotH), s.Align(s.Center), s.Justify(s.Center), s.Radius(r.at.slotW/2)).Label(label).Tooltip(label)
	btn.Children(func() {
		dot := ui.Box().Style(live.Style(func() s.Attr {
			now := r.now()
			size, color := turnMinimapDotVisual(r.at.compact, kit.Over(r.rail)(), now >= turn && now < next, kit.Over(btn)() || kit.Down(btn)(), r.P)
			return s.Of(s.Width(size), s.Height(size), s.Radius(size/2), s.Background(color))
		}))
		kit.ApplyHoverColorTransition(dot)
	})
	btn.OnClick(func() { r.goTo(turn) })
}

// goTo shows a turn at the top.
func (m *messageList) goTo(turn int) {
	if turn >= len(m.rows.Turns) {
		return
	}
	i := m.rows.Turns[turn]
	if turn == 0 && m.beginsBare() {
		i = 0
	}
	if kit.MotionContextDisabled() {
		m.list.ScrollTo(i, s.Start)
	} else {
		m.list.ScrollTo(i, s.Start, kit.MotionScrollGlideAnimForMode(kit.MotionContextMode()))
	}
}
