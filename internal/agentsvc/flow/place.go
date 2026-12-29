//go:build !ios && !android

package flow

import (
	"math"
	"slices"

	"kong/internal/agentproto"
)

// Where nodes lie that a change puts into a drawing whose nodes have places.
// Whoever writes a change does not say where a node goes, and Kong finds it room
// (docs/specs/workflows.md 4.6).

// The room a node takes on the canvas, and how far the next one stands from it.
const (
	placeStep = 276
	placeW    = 212
	placeH    = 84
	placeDot  = 36
	placeGap  = 28
)

// tall is the height of a node on the canvas.
func tall(n agentproto.FlowNode) float64 {
	switch n.Kind {
	case agentproto.FlowNodeStart, agentproto.FlowNodeEnd, agentproto.FlowNodeJoin:
		return placeDot
	}
	return placeH
}

// astray are the nodes nothing led to before a change that now have a way in,
// and that stand where a way to or from them would run back: they stood
// wherever there was room, and get the place of a new node.
func astray(was, is agentproto.FlowDrawing) (out []string) {
	leads := func(d agentproto.FlowDrawing, id string) bool {
		return slices.ContainsFunc(d.Wires, func(w agentproto.FlowWire) bool { return w.To == id })
	}
	for _, n := range is.Nodes {
		before, had := was.Node(n.ID)
		if !had || n.Kind == agentproto.FlowNodeStart || n.X != before.X || n.Y != before.Y || leads(was, n.ID) || !leads(is, n.ID) {
			continue
		}
		if slices.ContainsFunc(is.Wires, func(w agentproto.FlowWire) bool {
			from, _ := is.Node(w.From)
			to, _ := is.Node(w.To)
			return (w.From == n.ID || w.To == n.ID) && !agentproto.FlowExitFails(w.Exit) && to.X <= from.X
		}) {
			out = append(out, n.ID)
		}
	}
	return out
}

// place gives the nodes fresh names a place in a drawing: behind the node that
// leads to it, under what stands there. Where it goes between two that stand
// next to each other, what is behind makes room.
func place(d *agentproto.FlowDrawing, fresh []string) {
	for _, id := range fresh {
		i := slices.IndexFunc(d.Nodes, func(n agentproto.FlowNode) bool { return n.ID == id })
		if i < 0 {
			continue
		}
		waiting := func(id string) bool { return slices.Contains(fresh[slices.Index(fresh, d.Nodes[i].ID):], id) }
		var before, behind *agentproto.FlowNode
		for _, w := range d.Wires {
			for j := range d.Nodes {
				n := &d.Nodes[j]
				switch {
				case waiting(n.ID):
				case w.To == id && w.From == n.ID && (before == nil || n.X > before.X):
					before = n
				case w.From == id && w.To == n.ID && !agentproto.FlowExitFails(w.Exit) && (behind == nil || n.X < behind.X):
					behind = n
				}
			}
		}
		n := &d.Nodes[i]
		switch {
		case before != nil:
			n.X, n.Y = before.X+placeStep, before.Y+(tall(*before)-tall(*n))/2
			if behind != nil && behind.X >= before.X && behind.X < n.X+placeStep {
				from, by := behind.X, n.X+placeStep-behind.X
				for j := range d.Nodes {
					if o := &d.Nodes[j]; !waiting(o.ID) && o.X >= from {
						o.X += by
					}
				}
			}
		case behind != nil:
			n.X, n.Y = behind.X-placeStep, behind.Y+(tall(*behind)-tall(*n))/2
		default:
			n.X, n.Y = d.Nodes[0].X, d.Nodes[0].Y
		}
		n.X, n.Y = math.Round(n.X), math.Round(n.Y)
		for range d.Nodes {
			for _, o := range d.Nodes {
				if !waiting(o.ID) && n.X < o.X+placeW+placeGap && o.X < n.X+placeW+placeGap && n.Y < o.Y+tall(o)+placeGap && o.Y < n.Y+tall(*n)+placeGap {
					n.Y = o.Y + tall(o) + placeGap
				}
			}
		}
	}
}
