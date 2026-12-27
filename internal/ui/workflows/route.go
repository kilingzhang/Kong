package workflows

import (
	"slices"

	"kong/internal/ui/kit"
)

// bundle is the ways back that lead to the same node: they share a lane.
type bundle struct {
	to         *node
	wires      []*wire
	up         bool
	x0, x1, at float32
	// level is the lower edge of the lowest node it joins, or the upper edge
	// of the highest for ways that give up.
	level float32
}

// edge is the edge of a node a way back leaves or comes in by: the lower
// one, or the upper one for a way that gives up.
func (n *node) edge(up bool) float32 {
	if up {
		return n.y
	}
	return n.y + n.h
}

// farther is the one of two levels that lies farther from the row.
func farther(a, b float32, up bool) float32 {
	if up {
		return min(a, b)
	}
	return max(a, b)
}

// The lanes of ways back: how far under or over the nodes the first one runs,
// and how far the next one keeps from it.
const (
	laneUnder = float32(26)
	laneOver  = float32(58)
	laneStep  = float32(15)
	// tagGap is the room between the tags of a node with several ways back.
	tagGap = float32(6)
)

// route gives every wire its line. The way forward curves from side to side.
// Ways back to the same node share a lane under the row, those that give up
// one over it.
func (b *board) route() {
	var bundles []*bundle
	for _, w := range b.wires {
		from, to := b.node(w.From), b.node(w.To)
		w.pts, w.stub = nil, 0
		if from == nil || to == nil {
			continue
		}
		if !w.back {
			w.pts = kit.CanvasCurve(from.out(), to.in())
			continue
		}
		i := slices.IndexFunc(bundles, func(x *bundle) bool { return x.to == to && x.up == w.up })
		if i < 0 {
			bundles, i = append(bundles, &bundle{to: to, up: w.up, x0: 1e9, x1: -1e9, level: to.edge(w.up)}), len(bundles)
		}
		x := bundles[i]
		x.wires = append(x.wires, w)
		x.x0, x.x1 = min(x.x0, from.x, to.x), max(x.x1, from.x+from.w, to.x+to.w)
		x.level = farther(x.level, from.edge(w.up), w.up)
	}
	// The shortest lies nearest the row, so that longer ones go around it.
	slices.SortStableFunc(bundles, func(x, y *bundle) int { return int((x.x1 - x.x0) - (y.x1 - y.x0)) })
	for i, x := range bundles {
		x.at = b.lane(x.x0, x.x1, x.level, x.up)
		for _, o := range bundles[:i] {
			if o.up != x.up || o.x1 < x.x0 || o.x0 > x.x1 {
				continue
			}
			if x.up {
				x.at = min(x.at, o.at-laneStep)
			} else {
				x.at = max(x.at, o.at+laneStep)
			}
		}
		for _, w := range x.wires {
			w.lane, w.dx = x.at, 0
		}
	}
	b.spread()
	for _, x := range bundles {
		// The one from farthest away draws the lane; the others only come to it.
		far, reach := (*wire)(nil), float32(-1)
		for _, w := range x.wires {
			from, to := b.exitAt(w), x.to.down(false)
			if x.up {
				to = x.to.up(false)
			}
			w.pts, w.stub = kit.CanvasLane(from, to, x.at)
			if d := from.X - to.X; max(d, -d) > reach {
				far, reach = w, max(d, -d)
			}
		}
		if far != nil {
			far.stub = len(far.pts) - 1
		}
	}
}

// spread gives each way back of a node with several its own place on the
// node's lower edge. The one whose lane lies deepest leaves at the right, so
// that they do not cross.
func (b *board) spread() {
	for _, n := range b.nodes {
		var out []*wire
		for _, w := range b.wires {
			if w.From == n.ID && w.back && !w.up && w.label != "" && b.node(w.To) != nil {
				out = append(out, w)
			}
		}
		if len(out) < 2 {
			continue
		}
		slices.SortStableFunc(out, func(x, y *wire) int { return int(x.lane - y.lane) })
		total := tagGap * float32(len(out)-1)
		for _, w := range out {
			total += tagWidth(w.label)
		}
		x := -total / 2
		for _, w := range out {
			tw := tagWidth(w.label)
			w.dx = x + tw/2 - 18 // counted from the usual place, 18 right of the middle
			x += tw + tagGap
		}
	}
}

// lane is where a way back runs: under the lowest node it joins, whose lower
// edge is level, and past every node between its ends that it would else run
// through. A node that stands well clear of it, as one the user put far below
// the row, does not push it away.
func (b *board) lane(x0, x1, level float32, up bool) float32 {
	const clear = 12
	at := level + laneUnder
	if up {
		at = level - laneOver
	}
	// Every pass gets past one node at least.
	for range len(b.nodes) + 1 {
		moved := false
		for _, n := range b.nodes {
			switch {
			case n.x > x1+8 || n.x+n.w < x0-8:
			case up && at > n.y-laneOver && at < n.y+n.h+clear:
				at, moved = n.y-laneOver, true
			case !up && at < n.y+n.h+laneUnder && at > n.y-clear:
				at, moved = n.y+n.h+laneUnder, true
			}
		}
		if !moved {
			break
		}
	}
	return at
}

// exitAt is where a way out of a node other than straight on leaves it.
func (b *board) exitAt(w *wire) kit.CanvasPoint {
	from := b.node(w.From)
	if from == nil {
		return kit.CanvasPoint{}
	}
	if w.up {
		return from.up(true)
	}
	at := from.down(true)
	at.X += w.dx
	return at
}

// tagsDown counts the ways back that hang on a node's lower edge.
func (b *board) tagsDown(n *node) int {
	count := 0
	for _, w := range b.wires {
		if w.From == n.ID && w.back && !w.up && w.label != "" {
			count++
		}
	}
	return count
}

// leavesUp reports whether a node has an exit at its top.
func (b *board) leavesUp(n *node) bool {
	return slices.ContainsFunc(b.wires, func(w *wire) bool { return w.From == n.ID && w.up && w.label != "" })
}

// tagWidth is about how wide the tag of a way back is, before it is drawn:
// wide letters count for more than narrow ones.
func tagWidth(label string) float32 {
	w := float32(27)
	for _, r := range label {
		if r < 0x2e80 {
			w += 6
		} else {
			w += 10.5
		}
	}
	return w
}
