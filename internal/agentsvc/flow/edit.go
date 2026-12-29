//go:build !ios && !android

package flow

import (
	"slices"
	"strconv"
	"strings"

	"kong/internal/agentproto"
)

// Edit applies changes to a drawing and returns the new one. The drawing may
// not add up afterwards: Marks says so, and such a Workflow cannot be
// started, but it can be drawn on.
func Edit(d agentproto.FlowDrawing, ops []agentproto.FlowOp) (agentproto.FlowDrawing, error) {
	out, placed := d.Clone(), d.HasPlaces()
	var fresh []string
	node := func(id string) int {
		return slices.IndexFunc(out.Nodes, func(n agentproto.FlowNode) bool { return n.ID == id })
	}
	for _, op := range ops {
		switch op.Op {
		case agentproto.FlowOpAdd:
			if op.Node == nil || op.Node.ID == "" {
				return d, refuse("a new node has an ID")
			}
			if node(op.Node.ID) >= 0 {
				return d, refuse("there is a node %q already", op.Node.ID)
			}
			out.Nodes = append(out.Nodes, op.Node.Clone())
			if op.Node.X == 0 && op.Node.Y == 0 {
				fresh = append(fresh, op.Node.ID)
			}
		case agentproto.FlowOpSet:
			if op.Node == nil {
				return d, refuse("a changed node comes whole")
			}
			i := node(op.Node.ID)
			if i < 0 {
				return d, refuse("there is no node %q", op.Node.ID)
			}
			if out.Nodes[i].Kind != op.Node.Kind {
				return d, refuse("a node keeps its kind; take it out and add another")
			}
			x, y := out.Nodes[i].X, out.Nodes[i].Y
			if out.Nodes[i] = op.Node.Clone(); op.Node.X == 0 && op.Node.Y == 0 {
				out.Nodes[i].X, out.Nodes[i].Y = x, y // not said, so it stays
			}
		case agentproto.FlowOpRemove:
			i := node(op.ID)
			if i < 0 {
				return d, refuse("there is no node %q", op.ID)
			}
			out.Nodes = slices.Delete(out.Nodes, i, i+1)
			out.Wires = slices.DeleteFunc(out.Wires, func(w agentproto.FlowWire) bool { return w.From == op.ID || w.To == op.ID })
			for j := range out.Nodes {
				if who := out.Nodes[j].Who; who != nil && who.Same == op.ID {
					who.Same = ""
				}
			}
		case agentproto.FlowOpOff, agentproto.FlowOpOn:
			i := node(op.ID)
			if i < 0 {
				return d, refuse("there is no node %q", op.ID)
			}
			if k := out.Nodes[i].Kind; k == agentproto.FlowNodeStart || k == agentproto.FlowNodeEnd || k == agentproto.FlowNodeJoin {
				return d, refuse("a %s node cannot be left out; take it out of the drawing instead", k)
			}
			out.Nodes[i].Off = op.Op == agentproto.FlowOpOff
		case agentproto.FlowOpWire:
			if op.Wire == nil || op.Wire.ID == "" {
				return d, refuse("a wire has an ID")
			}
			w := *op.Wire
			if node(w.From) < 0 || node(w.To) < 0 {
				return d, refuse("a wire leads from a node to a node")
			}
			if strings.TrimSpace(w.Exit) == "" {
				return d, refuse("a wire leaves by an exit")
			}
			if i := slices.IndexFunc(out.Wires, func(o agentproto.FlowWire) bool { return o.ID == w.ID }); i >= 0 {
				out.Wires[i] = w
			} else {
				out.Wires = append(out.Wires, w)
			}
			if w.Default {
				for i, o := range out.Wires {
					if o.ID != w.ID && o.From == w.From && o.Exit == w.Exit {
						out.Wires[i].Default = false
					}
				}
			}
		case agentproto.FlowOpUnwire:
			i := slices.IndexFunc(out.Wires, func(w agentproto.FlowWire) bool { return w.ID == op.ID })
			if i < 0 {
				return d, refuse("there is no wire %q", op.ID)
			}
			out.Wires = slices.Delete(out.Wires, i, i+1)
		case agentproto.FlowOpNote:
			if op.Note == nil || op.Note.ID == "" {
				return d, refuse("a note has an ID")
			}
			i := slices.IndexFunc(out.Notes, func(n agentproto.FlowNote) bool { return n.ID == op.Note.ID })
			switch {
			case strings.TrimSpace(op.Note.Text) == "" && i >= 0:
				out.Notes = slices.Delete(out.Notes, i, i+1)
			case strings.TrimSpace(op.Note.Text) == "":
			case i >= 0:
				out.Notes[i] = *op.Note
			default:
				out.Notes = append(out.Notes, *op.Note)
			}
		default:
			return d, refuse("there is no change %q. It is one of add, set, remove, off, on, wire, unwire", op.Op)
		}
	}
	if placed {
		place(&out, append(fresh, astray(d, out)...))
	}
	return out, nil
}

// NameOps gives the new nodes, wires, and notes of a change the IDs they
// came without, and puts those IDs where later changes of the same batch
// name them by their place: "#1" is the first node added without an ID.
func NameOps(d agentproto.FlowDrawing, ops []agentproto.FlowOp) []agentproto.FlowOp {
	used := map[string]bool{}
	for _, n := range d.Nodes {
		used[n.ID] = true
	}
	for _, w := range d.Wires {
		used[w.ID] = true
	}
	for _, n := range d.Notes {
		used[n.ID] = true
	}
	fresh := func(prefix string) string {
		for i := 1; ; i++ {
			if id := prefix + strconv.Itoa(i); !used[id] {
				used[id] = true
				return id
			}
		}
	}
	placed := map[string]string{}
	name := func(id string) string {
		if to, ok := placed[id]; ok {
			return to
		}
		return id
	}
	out := slices.Clone(ops)
	added := 0
	for i, op := range out {
		switch {
		case op.Node != nil:
			n := op.Node.Clone()
			if op.Op == agentproto.FlowOpAdd {
				added++
				if n.ID == "" {
					n.ID = fresh("n")
				}
				used[n.ID] = true
				placed["#"+strconv.Itoa(added)] = n.ID
			}
			if n.Who != nil {
				n.Who.Same = name(n.Who.Same)
			}
			if n.Body != nil {
				body := NameWires(*n.Body)
				n.Body = &body
			}
			out[i].Node = &n
		case op.Wire != nil:
			w := *op.Wire
			w.From, w.To = name(w.From), name(w.To)
			if w.ID == "" {
				w.ID = fresh("w")
			}
			out[i].Wire = &w
		case op.Note != nil:
			n := *op.Note
			if n.ID == "" {
				n.ID = fresh("t")
			}
			out[i].Note = &n
		default:
			out[i].ID = name(op.ID)
		}
	}
	return out
}

// NameWires gives the wires of a whole drawing the IDs they came without, those
// inside an Each too.
func NameWires(d agentproto.FlowDrawing) agentproto.FlowDrawing {
	used := map[string]bool{}
	for _, w := range d.Wires {
		used[w.ID] = true
	}
	d = d.Clone()
	next := 1
	for i := range d.Wires {
		for ; d.Wires[i].ID == ""; next++ {
			if id := "w" + strconv.Itoa(next); !used[id] {
				d.Wires[i].ID = id
			}
		}
	}
	for i := range d.Nodes {
		if body := d.Nodes[i].Body; body != nil {
			*body = NameWires(*body)
		}
	}
	return d
}
