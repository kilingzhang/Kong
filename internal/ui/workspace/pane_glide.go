package workspace

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// paneGlide has a pane that opens beside the others come in from the edge it
// stands at, and one that closes go back there, while the pane next to it makes
// room or takes it, as the session list does. A pane made as large as the window
// sends the others to their edges, and small again lets them back in. The layout
// itself changes at once. Another chat's panes are just there: going somewhere
// else moves nothing.
type paneGlide struct {
	shown *kit.SplitNode    // the layout of the last frame, a copy
	looks map[string]string // what its panes showed

	on      bool
	leaving bool
	splits  []glidingSplit // from the window inwards, each with a pane that moves
	stays   string         // the node in the place of the splits once their panes have left
	out     float32        // how much of the panes is in sight, from 0 to 1

	// The layout gives the panes around the one that moves new sizes. Their
	// splits go there with it.
	percents map[string]float32 // of the splits as the last frame drew them
	from     map[string]float32 // as they were when the pane began to move
}

// glidingSplit is a split of which one side moves: its second, or its first.
type glidingSplit struct {
	kit.SplitNode
	second bool
}

type paneGlideKey struct{}

// paneLeaves outlasts the way out: what is left of a pane's picture then is of
// no width.
const paneLeaves = 500 * time.Millisecond

func (w *Controller) paneGlide(c *ui.Context, canvas ui.Element, layout *kit.SplitNode, blocks map[string]*kit.UIBlock) *paneGlide {
	g := ui.Local(canvas, paneGlideKey{}, func() paneGlide { return paneGlide{} })
	looks := map[string]string{}
	var ids []string
	kit.CollectLeafBlockIDs(layout, &ids)
	for _, id := range ids {
		if blk := blocks[id]; blk != nil {
			looks[id] = blk.Kind + "/" + blk.SessionID + "/" + blk.RoomID
		}
	}
	still := kit.MotionDisabled(w.host.Motion(), c) || c.Instant() || kit.WorkspaceResizeMoving(c)
	if wasOn, wasLeaving := g.on, g.leaving; !still && g.change(g.shown, layout, looks) {
		if !wasOn || wasLeaving == g.leaving {
			canvas.Jump("pane-glide", kit.BoolToFloat(g.leaving))
		}
		g.from = g.percents
	} else if still || g.on && !g.same(g.shown, layout, looks) {
		g.on = false
	} else if !g.on && !w.SplitResize.Active && g.resized(layout) {
		// Shared out anew: the dividers alone go to their new places.
		g.on, g.leaving, g.splits, g.stays, g.from = true, false, nil, "", g.percents
		canvas.Jump("pane-glide", 0)
	}
	if g.on {
		g.out = max(0, min(1, canvas.AnimateTo("pane-glide", kit.BoolToFloat(!g.leaving), kit.SidebarAnimation(kit.MotionMode(w.host.Motion())))))
		if canvas.Settled("pane-glide") {
			g.on = false
		}
	}
	g.shown, g.looks, g.percents = copySplit(layout), looks, map[string]float32{}
	return g
}

// resized reports whether a divider is to go farther than a key moves it.
func (g *paneGlide) resized(n *kit.SplitNode) bool {
	if n == nil || !isSplit(n) {
		return false
	}
	was, ok := g.percents[n.ID]
	return ok && kit.AbsF(was-n.Percent) > 6 || g.resized(n.First) || g.resized(n.Second)
}

// percent returns how much of a split its first pane has in this frame.
func (g *paneGlide) percent(split *kit.SplitNode) float32 {
	if g == nil {
		return split.Percent
	}
	shown := split.Percent
	if from, ok := g.from[split.ID]; ok && g.on && g.at(split) == nil {
		there := g.out
		if g.leaving {
			there = 1 - g.out
		}
		shown = from + (split.Percent-from)*there
	}
	g.percents[split.ID] = shown
	return shown
}

func copySplit(n *kit.SplitNode) *kit.SplitNode {
	if n == nil {
		return nil
	}
	out := *n
	out.First, out.Second = copySplit(n.First), copySplit(n.Second)
	return &out
}

// same reports whether now is the part of the layout that was is, with the same
// in its panes.
func (g *paneGlide) same(was, now *kit.SplitNode, looks map[string]string) bool {
	if was == nil || now == nil {
		return was == now
	}
	if was.BlockID != "" || now.BlockID != "" {
		return was.BlockID == now.BlockID && g.looks[was.BlockID] == looks[now.BlockID]
	}
	return was.ID == now.ID && g.same(was.First, now.First, looks) && g.same(was.Second, now.Second, looks)
}

// change finds the panes that have come or gone around the ones that stay.
func (g *paneGlide) change(was, now *kit.SplitNode, looks map[string]string) bool {
	if was == nil || now == nil || g.same(was, now, looks) {
		return false
	}
	if isSplit(was) && isSplit(now) && was.ID == now.ID {
		if g.same(was.First, now.First, looks) {
			return g.change(was.Second, now.Second, looks)
		}
		return g.same(was.Second, now.Second, looks) && g.change(was.First, now.First, looks)
	}
	if around := splitsAround(now, func(n *kit.SplitNode) bool { return g.same(was, n, looks) }); around != nil {
		g.on, g.leaving, g.splits, g.stays = true, false, around, ""
		return true
	}
	if around := splitsAround(was, func(n *kit.SplitNode) bool { return g.same(n, now, looks) }); around != nil {
		g.on, g.leaving, g.splits, g.stays = true, true, around, now.ID
		return true
	}
	return false
}

func isSplit(n *kit.SplitNode) bool { return n.BlockID == "" && n.First != nil && n.Second != nil }

// splitsAround returns the splits between n and the part of it that stays, each
// with the side that part is not on.
func splitsAround(n *kit.SplitNode, stays func(*kit.SplitNode) bool) []glidingSplit {
	if !isSplit(n) {
		return nil
	}
	for _, second := range []bool{true, false} {
		side := n.Second
		if second {
			side = n.First
		}
		if stays(side) {
			return []glidingSplit{{*n, second}}
		}
		if inner := splitsAround(side, stays); inner != nil {
			return append([]glidingSplit{{*n, second}}, inner...)
		}
	}
	return nil
}

// beside is the glide for what stays next to a pane that leaves.
func (g *paneGlide) beside() *paneGlide {
	out := *g
	out.stays = ""
	return &out
}

// leavesAt reports whether a pane goes from beside node.
func (g *paneGlide) leavesAt(node *kit.SplitNode) bool {
	return g != nil && g.on && g.leaving && node.ID == g.stays
}

// at returns what moves in a split, nil if nothing does.
func (g *paneGlide) at(split *kit.SplitNode) *glidingSplit {
	if g == nil || !g.on {
		return nil
	}
	for i := range g.splits {
		if g.splits[i].ID == split.ID {
			return &g.splits[i]
		}
	}
	return nil
}

// slot draws the pane that moves, or what its place shows of the one that has
// closed, at its whole size full, of which the box shows as much as is out.
func (g *paneGlide) slot(c *ui.Context, box ui.Element, vertical, second bool, full float32, draw func()) {
	out := full * g.out
	if vertical {
		box.Height(out).Shrink(0).MinHeight(0).MinWidth(0)
	} else {
		box.Width(out).Shrink(0).MinHeight(0).MinWidth(0)
	}
	before := float32(0) // the part of a first pane that is past the window's edge
	if !second {
		before = out - full
	}
	box.Children(func() {
		if g.leaving {
			return // its picture (paneSlot)
		}
		pane := paneSlot(c)
		if vertical {
			pane.FillWidth().Height(full).Margin(before, 0, 0, 0)
		} else {
			pane.FillHeight().Width(full).Margin(0, 0, 0, before)
		}
		pane.Children(draw)
	})
}

// paneSlot holds a pane in its half of a split. One that closes leaves its
// picture there, for the half to take along.
func paneSlot(c *ui.Context) ui.Element {
	return ui.Box(c.Key("pane")).Shrink(0).Transition(ui.ElementTransition{
		// The engine keeps no picture that changes nothing.
		Duration: -1, ExitDuration: paneLeaves, Exit: &ui.Motion{Opacity: 0.98},
	})
}

// leafOf finds the pane of a block in a layout.
func leafOf(n *kit.SplitNode, blockID string) *kit.SplitNode {
	if n == nil || n.BlockID == blockID {
		return n
	}
	if leaf := leafOf(n.First, blockID); leaf != nil {
		return leaf
	}
	return leafOf(n.Second, blockID)
}
