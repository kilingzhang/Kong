package chat

import (
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// agentItemRevealPendingTimeout bounds how long a reveal waits for a
// virtualized or still-animating timeline to lay out the target step.
const agentItemRevealPendingTimeout = 3 * time.Second

// paneItemRevealState tracks a jump from a composer banner to one timeline
// step. It stays pending until the step has laid out and its disclosures
// stopped animating, then the step stays highlighted until until.
type paneItemRevealState struct {
	ItemID  string
	Pending bool
	armedAt time.Time
	until   time.Time
	bounds  ui.Rect
	scrollY float32
	laid    bool
}

func (r paneItemRevealState) active() bool { return r.ItemID != "" }

// agentCitationPendingTarget is the message a citation jump is waiting to lay
// out. Highlight state alone must not reopen disclosures: the highlight
// outlives its pending jump and the user may intentionally collapse the source
// while it is still visible.
func agentCitationPendingTarget(pv *PaneView) string {
	if pv == nil || pv.Citations.citationPendingReveal == nil {
		return ""
	}
	return pv.Citations.citationPendingReveal.MessageID
}

// agentRevealPendingTargets reports whether a reveal is still waiting for one
// of items to be laid out. Callers open the disclosure that hides it. A
// citation jump counts because its target is otherwise not rendered and can
// never produce the bounds the jump needs.
func agentRevealPendingTargets(pv *PaneView, items []*AgentRenderItem) bool {
	if pv == nil {
		return false
	}
	itemTarget := ""
	if pv.ItemReveal.Pending {
		itemTarget = pv.ItemReveal.ItemID
	}
	citationTarget := agentCitationPendingTarget(pv)
	if itemTarget == "" && citationTarget == "" {
		return false
	}
	return slices.ContainsFunc(items, func(it *AgentRenderItem) bool {
		if it == nil {
			return false
		}
		key := agentchat.ItemKey(it)
		return (itemTarget != "" && (key == itemTarget || it.ID == itemTarget)) ||
			(citationTarget != "" && (key == citationTarget || it.ID == citationTarget))
	})
}

// agentRevealTimelineItem expands a timeline step and asks the pane to scroll
// to it. The scroll itself waits in reconcileAgentItemReveal until the step and
// the disclosures above it have finished opening. The pane keeps following the
// bottom until then, so disclosures opening above the viewport do not drag the
// conversation down while the user waits.
func (a *Controller) agentRevealTimelineItem(c *ui.Context, pv *PaneView, sv *SessionView, item *AgentRenderItem) {
	if pv == nil || sv == nil || item == nil {
		return
	}
	sv.setToolExpanded(item, true)
	pv.ItemReveal = paneItemRevealState{ItemID: agentchat.ItemKey(item), Pending: true, armedAt: c.Now()}
	kit.PlayTouchHapticLight(c)
	c.Invalidate()
}

// applyAgentItemReveal records the laid-out bounds of the revealed step and
// paints its highlight until the reveal ends.
func (a *Controller) applyAgentItemReveal(c *ui.Context, p kit.Palette, pv *PaneView, item *AgentRenderItem, stepCol ui.Element) {
	if pv == nil || item == nil || !pv.ItemReveal.active() || pv.ItemReveal.ItemID != agentchat.ItemKey(item) {
		return
	}
	rv := &pv.ItemReveal
	if rv.Pending {
		rv.bounds = stepCol.Bounds()
		c.Invalidate()
		return
	}
	if !c.Now().Before(rv.until) {
		return
	}
	disableMotion := a.Host.AgentMotionDisabled(c)
	armedAt := rv.armedAt
	stepCol.Draw(func(pt *ui.Painter, r ui.Rect) {
		alpha, done := agentHighlightFrame(pt, pt.Now().Sub(armedAt), disableMotion)
		if done || r.H <= 0 {
			return
		}
		pt.Fill(ui.Rect{X: r.X - 6, Y: r.Y - 2, W: r.W + 12, H: r.H + 4}, p.Accent.Alpha(alpha), 8)
	})
}

// reconcileAgentItemReveal scrolls the timeline to a revealed step once it has
// laid out, then drops the state when the highlight ends.
func (a *Controller) reconcileAgentItemReveal(c *ui.Context, pv *PaneView) {
	rv := &pv.ItemReveal
	if !rv.active() {
		return
	}
	now := c.Now()
	if rv.Pending {
		if now.Sub(rv.armedAt) >= agentItemRevealPendingTimeout {
			*rv = paneItemRevealState{}
			return
		}
		// Bounds come from the previous frame's layout. A pinned pane may have
		// moved since (it follows a bottom that grows as disclosures open), so
		// the recorded bounds do not share an origin with the current offset
		// until one frame lays out at the offset the pane now shows.
		settled := rv.laid && math.Abs(float64(pv.Scroll.Y-rv.scrollY)) <= 0.5
		rv.scrollY, rv.laid = pv.Scroll.Y, true
		if rv.bounds.H <= 0 || pv.ScrollAnchor.DisclosureAnimating || !settled {
			c.Invalidate()
			return
		}
		viewport := pv.MdLayout.ChatViewportBounds
		inset := max(float32(24), min(float32(120), viewport.H*0.3))
		target := pv.Scroll.Y + rv.bounds.Y - viewport.Y - inset
		target = max(float32(0), min(target, pv.Scroll.MaxY))
		pv.Scroll.ScrollTo(0, target, a.agentItemRevealGlide(c))
		rv.Pending = false
		rv.armedAt = now
		rv.until = now.Add(citationHighlightTime)
		pv.Creating.PinnedBottom = false
	}
	if !now.Before(rv.until) {
		*rv = paneItemRevealState{}
		return
	}
	if !c.WindowHidden() {
		c.After(rv.until.Sub(now) + time.Millisecond)
	}
}

func (a *Controller) agentItemRevealGlide(c *ui.Context) ui.Animation {
	if a.Host.AgentMotionDisabled(c) {
		return ui.Animation{}
	}
	return a.Host.AgentScrollGlideAnim()
}
