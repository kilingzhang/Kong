package workspace

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

const (
	splitMinPct  = float32(15)
	splitMaxPct  = float32(85)
	splitMinPane = float32(40)
)

func clampSplitPct(v float32) float32 {
	return min(splitMaxPct, max(splitMinPct, v))
}

// pane is where a block stands in its layer. The panes of a layer lie side by
// side in one box, so that one keeps what it shows while the splits around it
// come and go.
type pane struct {
	id string
	// at is its place, in its whole size, and seen the part of the layer it may
	// show in while it moves.
	at, seen ui.Rect
	// left, right and top tell that it has these edges of the window's title bar.
	left, right, top bool
	// gone is one that has closed, on its way out.
	gone bool
	role paneRole
}

// paneRole is how a pane stands to the others.
type paneRole uint8

const (
	paneTiled paneRole = iota // beside them
	paneUnder                 // the page of a phone that another comes over
	paneOver                  // that other
	paneAside                 // over the first one, at the right
)

func (r paneRole) z() int { return [...]int{paneTiled: 0, paneUnder: 0, paneOver: 2, paneAside: 19}[r] }

// shown is the part of its place that is in sight.
func (p pane) shown() ui.Rect {
	x, y := max(p.at.X, p.seen.X), max(p.at.Y, p.seen.Y)
	return ui.Rect{X: x, Y: y, W: max(0, min(p.at.X+p.at.W, p.seen.X+p.seen.W)-x), H: max(0, min(p.at.Y+p.at.H, p.seen.Y+p.seen.H)-y)}
}

// divider is the line between the two sides of a split.
type divider struct {
	split    *kit.SplitNode
	vertical bool    // one side stands over the other
	at       ui.Rect // of the line
	from     float32 // where the split begins, along the way the line moves
	total    float32 // the room both sides share
	still    bool    // a pane beside it is on its way
}

// frame is how a layer is laid out.
type frame struct {
	panes    []pane
	dividers []divider
}

// paneGlide has a pane that opens beside the others come in from the edge it
// stands at, and one that closes go back there, while the pane next to it makes
// room or takes it, as the session list does. A pane made as large as the window
// sends the others to their edges, and small again lets them back in. The layout
// itself changes at once. Another chat's panes are just there: going somewhere
// else moves nothing.
type paneGlide struct {
	anim ui.Animation
	// out is how much of the panes that move is in sight, from 0 to 1.
	out *ui.Animated

	layout *kit.SplitNode
	shown  *kit.SplitNode    // the layout as it was looked at last, a copy
	looks  map[string]string // what its panes showed

	on, leaving bool
	splits      []glidingSplit // from the window inwards, each with a pane that moves
	stays       string         // the node in the place of the splits once their panes have left

	// The layout gives the panes around the one that moves new sizes. Their
	// splits go there with it, from what they were as it began to move.
	from map[string]float32
}

// glidingSplit is a split of which one side moves: its second, or its first.
type glidingSplit struct {
	kit.SplitNode
	second bool
}

func newPaneGlide(mode kit.MotionMode) *paneGlide {
	anim := kit.SidebarAnimation(mode)
	return &paneGlide{anim: anim, out: ui.NewAnimated(1, anim)}
}

// follow looks at the layout as state has changed. blocks are what its panes
// show, and still has nothing move.
func (g *paneGlide) follow(layout *kit.SplitNode, blocks map[string]*kit.UIBlock, still, dragged bool) {
	looks := map[string]string{}
	var ids []string
	kit.CollectLeafBlockIDs(layout, &ids)
	for _, id := range ids {
		if blk := blocks[id]; blk != nil {
			looks[id] = blk.Kind + "/" + blk.SessionID + "/" + blk.RoomID
		}
	}
	if g.on && g.out.Peek() == kit.BoolToFloat(!g.leaving) {
		g.on = false // it is there
	}
	percents := map[string]float32{}
	g.note(g.shown, percents)
	wasOn, wasLeaving := g.on, g.leaving
	switch {
	case still:
		g.on = false
	case g.change(g.shown, layout, looks):
		if !wasOn || wasLeaving == g.leaving {
			g.out.Jump(kit.BoolToFloat(g.leaving))
		}
		g.from = percents
		g.out.Animate(kit.BoolToFloat(!g.leaving), g.anim)
	case g.on && !g.same(g.shown, layout, looks):
		g.on = false
	case !g.on && !dragged && resized(percents, layout):
		// Shared out anew: the dividers alone go to their new places.
		g.on, g.leaving, g.splits, g.stays, g.from = true, false, nil, "", percents
		g.out.Jump(0)
		g.out.Animate(1, g.anim)
	}
	if g.out.Settled() {
		g.on = false // nothing moves at the moment
	}
	g.layout, g.shown, g.looks = layout, copySplit(layout), looks
}

// note writes down how much of each split in n its first pane has now.
func (g *paneGlide) note(n *kit.SplitNode, percents map[string]float32) {
	if n != nil && isSplit(n) {
		percents[n.ID] = g.percent(n)
		g.note(n.First, percents)
		g.note(n.Second, percents)
	}
}

// resized reports whether a divider is to go farther than a key moves it.
func resized(was map[string]float32, n *kit.SplitNode) bool {
	if n == nil || !isSplit(n) {
		return false
	}
	before, ok := was[n.ID]
	return ok && kit.AbsF(before-n.Percent) > 6 || resized(was, n.First) || resized(was, n.Second)
}

// percent is how much of a split its first pane has now.
func (g *paneGlide) percent(split *kit.SplitNode) float32 {
	from, ok := g.from[split.ID]
	if !ok || !g.on || g.moving(split) != nil {
		return split.Percent
	}
	there := g.sight()
	if g.leaving {
		there = 1 - there
	}
	return from + (split.Percent-from)*there
}

func (g *paneGlide) sight() float32 { return max(0, min(1, g.out.Get())) }

// frame lays the panes out in room, which has the window's title bar at its top
// if bar is set.
func (g *paneGlide) frame(room ui.Size, bar bool) frame {
	var f frame
	all := ui.Rect{W: room.Width, H: room.Height}
	g.put(&f, g.layout, pane{at: all, seen: all, left: bar, right: bar, top: bar}, false)
	return f
}

// put lays n out in the place of p. moves has everything there on its way.
func (g *paneGlide) put(f *frame, n *kit.SplitNode, p pane, moves bool) {
	if n == nil {
		return
	}
	if g.on && g.leaving && n.ID == g.stays && !p.gone {
		// The panes around it have closed, and are on their way out.
		g.around(f, n, g.splits, p)
		return
	}
	g.lay(f, n, p, moves)
}

func (g *paneGlide) lay(f *frame, n *kit.SplitNode, p pane, moves bool) {
	if n.BlockID != "" {
		p.id = n.BlockID
		f.panes = append(f.panes, p)
		return
	}
	if !isSplit(n) {
		return
	}
	m := g.moving(n)
	if p.gone {
		m = nil
	}
	g.split(f, n, m, p, moves, func(p pane, moves bool) { g.put(f, n.First, p, moves) }, func(p pane, moves bool) { g.put(f, n.Second, p, moves) })
}

// around lays out the splits that n was in, with their other sides leaving.
func (g *paneGlide) around(f *frame, n *kit.SplitNode, splits []glidingSplit, p pane) {
	if len(splits) == 0 {
		g.lay(f, n, p, true)
		return
	}
	m := &splits[0]
	inner := func(p pane, _ bool) { g.around(f, n, splits[1:], p) }
	outer := func(side *kit.SplitNode) func(pane, bool) {
		return func(p pane, _ bool) {
			p.gone = true
			g.lay(f, side, p, true)
		}
	}
	if m.second {
		g.split(f, &m.SplitNode, m, p, true, inner, outer(m.Second))
	} else {
		g.split(f, &m.SplitNode, m, p, true, outer(m.First), inner)
	}
}

// split shares the place of p between the two sides of n. The one that m says
// moves has its whole size all the way, of which the edge between them shows as
// much as is out.
func (g *paneGlide) split(f *frame, n *kit.SplitNode, m *glidingSplit, p pane, moves bool, first, second func(p pane, moves bool)) {
	vertical := n.Direction == "vertical"
	from, total := p.at.X, p.at.W
	if vertical {
		from, total = p.at.Y, p.at.H
	}
	span := max(0, total-1)
	percent := n.Percent
	if !p.gone {
		percent = g.percent(n)
	}
	one := span * clampSplitPct(percent) / 100
	if span > 2*splitMinPane {
		one = min(span-splitMinPane, max(splitMinPane, one))
	}
	two := span - one
	line, a, b := one, one, two // where the edge is, and how large the sides are
	if m != nil {
		if m.second {
			line = span - two*g.sight()
			a = line
		} else {
			line = one * g.sight()
			b = span - line
		}
	}
	side := func(at, size, start, end float32) pane {
		q := p
		cut := ui.Rect{X: p.at.X, Y: p.at.Y, W: p.at.W, H: p.at.H}
		if vertical {
			q.at.Y, q.at.H, cut.Y, cut.H = at, size, start, end-start
		} else {
			q.at.X, q.at.W, cut.X, cut.W = at, size, start, end-start
		}
		q.seen = pane{at: cut, seen: p.seen}.shown()
		return q
	}
	edge := from + line
	p1, p2 := side(edge-a, a, from, edge), side(edge+1, b, edge+1, from+total)
	p1.right = p.right && vertical
	p2.left = false
	p2.right = p.right && !vertical
	p2.top = p.top && !vertical
	first(p1, moves || m != nil && !m.second)
	at := ui.Rect{X: edge, Y: p.at.Y, W: 1, H: p.at.H}
	if vertical {
		at = ui.Rect{X: p.at.X, Y: edge, W: p.at.W, H: 1}
	}
	f.dividers = append(f.dividers, divider{split: n, vertical: vertical, at: at, from: from, total: total, still: moves || m != nil})
	second(p2, moves || m != nil && m.second)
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

// moving returns what moves in a split, nil if nothing does.
func (g *paneGlide) moving(split *kit.SplitNode) *glidingSplit {
	if !g.on {
		return nil
	}
	for i := range g.splits {
		if g.splits[i].ID == split.ID {
			return &g.splits[i]
		}
	}
	return nil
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
