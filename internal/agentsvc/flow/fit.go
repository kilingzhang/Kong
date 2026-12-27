//go:build !ios && !android

package flow

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"kong/internal/agentproto"
)

// Fitting (docs/specs/workflows.md 4.3): how the drawing of a run differs
// from the one it began as, a node at a time, and the changes that carry one
// such difference into another drawing. Carried into the Workflow it is
// "from now on"; carried backwards into the run itself it puts the node back.
//
// A wire belongs to the difference of one node only. A wire to a node that
// came, and the wire it took the place of, belong to that node. A wire that
// leads around a node that went, and the wires that went with it, belong to
// that node. What is left are the ways of the node the wire leaves.

type wireKey struct{ from, exit, to string }

func keyOf(w agentproto.FlowWire) wireKey { return wireKey{w.From, w.Exit, w.To} }

func sameWire(a, b agentproto.FlowWire) bool {
	return keyOf(a) == keyOf(b) && a.Why == b.Why && a.Default == b.Default
}

// sameNode reports whether two nodes do the same. Where they lie and
// whether they are left out do not count.
func sameNode(a, b agentproto.FlowNode) bool {
	return nodeText(a) == nodeText(b)
}

func nodeText(n agentproto.FlowNode) string {
	n = n.Clone()
	n.X, n.Y, n.Off = 0, 0, false
	raw, _ := json.Marshal(n)
	return string(raw)
}

// diff is two drawings, to say how the second differs from the first.
type diff struct {
	from, to   agentproto.FlowDrawing
	fromN, toN map[string]agentproto.FlowNode
	fromW, toW map[wireKey]agentproto.FlowWire
}

func newDiff(from, to agentproto.FlowDrawing) *diff {
	d := &diff{from: from, to: to, fromN: nodesOf(from), toN: nodesOf(to), fromW: wiresOf(from), toW: wiresOf(to)}
	return d
}

func nodesOf(d agentproto.FlowDrawing) map[string]agentproto.FlowNode {
	out := make(map[string]agentproto.FlowNode, len(d.Nodes))
	for _, n := range d.Nodes {
		out[n.ID] = n
	}
	return out
}

func wiresOf(d agentproto.FlowDrawing) map[wireKey]agentproto.FlowWire {
	out := make(map[wireKey]agentproto.FlowWire, len(d.Wires))
	for _, w := range d.Wires {
		out[keyOf(w)] = w
	}
	return out
}

// came reports a node the second drawing has and the first has not, went
// one the first has and the second has not.
func (d *diff) came(id string) bool {
	_, a := d.fromN[id]
	_, b := d.toN[id]
	return b && !a
}

func (d *diff) went(id string) bool {
	_, a := d.fromN[id]
	_, b := d.toN[id]
	return a && !b
}

// lost are the wires that left a node and do so no longer, and that no node
// that came or went accounts for.
func (d *diff) lost(node string) []agentproto.FlowWire {
	var out []agentproto.FlowWire
	for _, v := range d.from.Wires {
		if v.From != node {
			continue
		}
		if _, still := d.toW[keyOf(v)]; still || d.went(v.To) {
			continue
		}
		// A node that came stands where this wire led.
		if slices.ContainsFunc(d.to.Wires, func(w agentproto.FlowWire) bool {
			return w.From == v.From && w.Exit == v.Exit && d.came(w.To)
		}) {
			continue
		}
		out = append(out, v)
	}
	return out
}

// gained are the wires that leave a node now and did not before as they
// are, and that no node that came or went accounts for.
func (d *diff) gained(node string) []agentproto.FlowWire {
	var out []agentproto.FlowWire
	for _, w := range d.to.Wires {
		if w.From != node {
			continue
		}
		v, was := d.fromW[keyOf(w)]
		if was && sameWire(v, w) {
			continue
		}
		if !was {
			if d.came(w.To) {
				continue
			}
			// It leads around a node that went.
			if slices.ContainsFunc(d.from.Wires, func(v agentproto.FlowWire) bool {
				return v.From == w.From && v.Exit == w.Exit && d.went(v.To)
			}) {
				continue
			}
		}
		out = append(out, w)
	}
	return out
}

// how names the difference of a node, or "" where there is none.
func (d *diff) how(id string) string {
	a, inFrom := d.fromN[id]
	b, inTo := d.toN[id]
	switch {
	case !inFrom && !inTo:
		return ""
	case !inFrom:
		return agentproto.FlowFitAdded
	case !inTo, b.Off && !a.Off:
		return agentproto.FlowFitOut
	case a.Off && !b.Off:
		return agentproto.FlowFitOn
	case !sameNode(a, b):
		return agentproto.FlowFitChanged
	case len(d.lost(id)) > 0 || len(d.gained(id)) > 0:
		return agentproto.FlowFitWays
	}
	return ""
}

// Fit says in which nodes a drawing differs from the one it began as: the
// nodes it has in their order, then those that went.
func Fit(began, now agentproto.FlowDrawing) []agentproto.FlowFit {
	d := newDiff(began, now)
	var out []agentproto.FlowFit
	for _, n := range now.Nodes {
		if how := d.how(n.ID); how != "" {
			out = append(out, agentproto.FlowFit{Node: n.ID, Name: n.Name, Kind: n.Kind, How: how})
		}
	}
	for _, n := range began.Nodes {
		if d.went(n.ID) {
			out = append(out, agentproto.FlowFit{Node: n.ID, Name: n.Name, Kind: n.Kind, How: agentproto.FlowFitOut, Gone: true})
		}
	}
	return out
}

// fitSign is what a difference looks like, to tell when a later change
// made it another one.
func fitSign(now agentproto.FlowDrawing, f agentproto.FlowFit) string {
	n, ok := now.Node(f.Node)
	if !ok {
		return f.How
	}
	sign := f.How + "\n" + nodeText(n)
	for _, w := range now.Wires {
		if w.From == f.Node {
			sign += "\n" + w.Exit + ">" + w.To + ">" + w.Why + ">" + strconv.FormatBool(w.Default)
		}
	}
	return sign
}

// twin is the node of a drawing that stands for n: the one with its ID, if
// it is of the same kind and name, else the first of that kind and name.
func twin(d agentproto.FlowDrawing, n agentproto.FlowNode) (agentproto.FlowNode, bool) {
	same := func(o agentproto.FlowNode) bool {
		return o.Kind == n.Kind && strings.EqualFold(strings.TrimSpace(o.Name), strings.TrimSpace(n.Name))
	}
	if o, ok := d.Node(n.ID); ok && same(o) {
		return o, true
	}
	if i := slices.IndexFunc(d.Nodes, same); i >= 0 {
		return d.Nodes[i], true
	}
	return agentproto.FlowNode{}, false
}

// carrier writes the changes of one Carry.
type carrier struct {
	*diff
	into  agentproto.FlowDrawing
	intoW map[wireKey]agentproto.FlowWire
	used  map[string]bool
	ops   []agentproto.FlowOp
	// own says the drawing carried into is the one the difference starts
	// from: a node is put back. Then a row is joined over nodes that are
	// still missing, and a later Carry sees those wires and undoes them.
	own bool
}

func (c *carrier) free(id string) string {
	out := id
	for i := 2; c.used[out]; i++ {
		out = id + "-" + strconv.Itoa(i)
	}
	c.used[out] = true
	return out
}

// has reports whether the drawing carried into will have a node, by what
// was written so far.
func (c *carrier) has(id string) bool {
	_, ok := c.into.Node(id)
	for _, op := range c.ops {
		switch {
		case op.Op == agentproto.FlowOpAdd && op.Node.ID == id:
			ok = true
		case op.Op == agentproto.FlowOpRemove && op.ID == id:
			ok = false
		}
	}
	return ok
}

// leads reports whether a wire will leave a node by an exit.
func (c *carrier) leads(from, exit string) bool {
	for k := range c.intoW {
		if k.from == from && k.exit == exit {
			return true
		}
	}
	return false
}

// wire draws w where the drawing has no such wire, and changes the one it
// has where that says something else.
func (c *carrier) wire(w agentproto.FlowWire) {
	if !c.has(w.From) || !c.has(w.To) {
		return
	}
	if x, ok := c.intoW[keyOf(w)]; ok {
		if sameWire(x, w) {
			return
		}
		w.ID = x.ID
	} else {
		if w.ID == "" {
			w.ID = w.From + "-" + w.Exit + "-" + w.To
		}
		w.ID = c.free(w.ID)
	}
	c.intoW[keyOf(w)] = w
	c.ops = append(c.ops, agentproto.FlowOp{Op: agentproto.FlowOpWire, Wire: &w})
}

func (c *carrier) unwire(w agentproto.FlowWire) {
	if x, ok := c.intoW[keyOf(w)]; ok {
		delete(c.intoW, keyOf(w))
		c.ops = append(c.ops, agentproto.FlowOp{Op: agentproto.FlowOpUnwire, ID: x.ID})
	}
}

// Carry gives the changes that do to a drawing what happened to one node
// between two others: the node, the wires that leave it, and the wires that
// changed for it. It gives none where the drawing has all of it already,
// and refuses where the drawing has no such node to change.
func Carry(from, to, into agentproto.FlowDrawing, node string) ([]agentproto.FlowOp, error) {
	return carry(from, to, into, node, false)
}

// Restore gives the changes that put one node of a drawing back to what the
// drawing began as.
func Restore(now, began agentproto.FlowDrawing, node string) ([]agentproto.FlowOp, error) {
	return carry(now, began, now, node, true)
}

func carry(from, to, into agentproto.FlowDrawing, node string, own bool) ([]agentproto.FlowOp, error) {
	c := &carrier{diff: newDiff(from, to), into: into, intoW: wiresOf(into), used: map[string]bool{}, own: own}
	for _, n := range into.Nodes {
		c.used[n.ID] = true
	}
	for _, w := range into.Wires {
		c.used[w.ID] = true
	}
	for _, n := range into.Notes {
		c.used[n.ID] = true
	}
	switch {
	case c.came(node):
		c.bring(c.toN[node])
	case c.went(node):
		c.take(node)
	default:
		if _, ok := c.toN[node]; !ok {
			return nil, refuse("there is no node %q", node)
		}
		if err := c.change(node); err != nil {
			return nil, err
		}
	}
	return c.ops, nil
}

// stand is the node of the drawing carried into that a node of the other
// drawing is there: itself, or for one that came, the like of it.
func (c *carrier) stand(id string) (string, bool) {
	if !c.came(id) {
		if c.has(id) {
			return id, true
		}
		return "", false
	}
	if t, ok := twin(c.into, c.toN[id]); ok {
		return t.ID, true
	}
	for _, op := range c.ops {
		if op.Op == agentproto.FlowOpAdd && op.Node.ID == id {
			return id, true
		}
	}
	return "", false
}

// around follows the row of the other drawing from a node that is still
// missing, forwards or backwards along the wires that go on, to the nodes
// that are there. It gives the wires that led into the missing stretch, or
// the nodes the stretch leads to.
func (c *carrier) around(id string, forwards bool, seen map[string]bool) []agentproto.FlowWire {
	if seen[id] {
		return nil
	}
	seen[id] = true
	g := c.to.Graph()
	var out []agentproto.FlowWire
	for _, w := range c.to.Wires {
		if w.From == w.To || g.Back(w.ID) {
			continue
		}
		switch {
		case forwards && w.From == id && w.Exit == agentproto.FlowExitOK:
			if to, ok := c.stand(w.To); ok {
				out = append(out, agentproto.FlowWire{To: to})
			} else {
				out = append(out, c.around(w.To, true, seen)...)
			}
		case !forwards && w.To == id:
			if from, ok := c.stand(w.From); ok {
				w.From = from
				out = append(out, w)
			} else if w.Exit == agentproto.FlowExitOK {
				out = append(out, c.around(w.From, false, seen)...)
			}
		}
	}
	return out
}

// bring puts a node that came into the drawing, with its wires, and takes
// away the wires it took the place of.
func (c *carrier) bring(n agentproto.FlowNode) {
	id := ""
	if t, ok := twin(c.into, n); ok {
		id = t.ID
	} else {
		add := n.Clone()
		add.ID = c.free(n.ID)
		if add.Who != nil && add.Who.Same != "" {
			add.Who.Same, _ = c.stand(add.Who.Same)
		}
		id = add.ID
		c.ops = append(c.ops, agentproto.FlowOp{Op: agentproto.FlowOpAdd, Node: &add})
	}
	var draw []agentproto.FlowWire
	// A wire that leads here takes the place of what its exit led to before.
	here := func(w agentproto.FlowWire) {
		for _, v := range c.from.Wires {
			if _, still := c.toW[keyOf(v)]; v.From == w.From && v.Exit == w.Exit && !still && !c.went(v.To) {
				c.unwire(v)
			}
		}
		w.ID, w.To = "", id
		draw = append(draw, w)
	}
	for _, w := range c.to.Wires {
		switch {
		case w.From == n.ID && w.To == n.ID:
			w.From, w.To = id, id
			draw = append(draw, w)
		case w.To == n.ID:
			if from, ok := c.stand(w.From); ok {
				w.From = from
				here(w)
			} else if c.own && w.Exit == agentproto.FlowExitOK {
				for _, v := range c.around(w.From, false, map[string]bool{}) {
					here(v)
				}
			}
		case w.From == n.ID:
			if to, ok := c.stand(w.To); ok {
				w.From, w.To = id, to
				draw = append(draw, w)
			} else if c.own && w.Exit == agentproto.FlowExitOK {
				for _, v := range c.around(w.To, true, map[string]bool{}) {
					draw = append(draw, agentproto.FlowWire{From: id, Exit: w.Exit, To: v.To})
				}
			}
		}
	}
	for _, w := range draw {
		c.wire(w)
	}
}

// take removes a node that went and joins what led to it with what comes
// after it: by the wires the other drawing has for that, or, where nodes
// that went too stand before or behind it, along the row.
func (c *carrier) take(node string) {
	if !c.has(node) {
		return
	}
	var in, on []agentproto.FlowWire
	for _, w := range c.into.Wires {
		switch {
		case w.From == node && w.To == node:
		case w.To == node:
			in = append(in, w)
		case w.From == node && w.Exit == agentproto.FlowExitOK:
			on = append(on, w)
		}
		if w.From == node || w.To == node {
			delete(c.intoW, keyOf(w))
		}
	}
	c.ops = append(c.ops, agentproto.FlowOp{Op: agentproto.FlowOpRemove, ID: node})
	for _, v := range in {
		join := func(to string) agentproto.FlowWire {
			return agentproto.FlowWire{From: v.From, Exit: v.Exit, To: to, Why: v.Why, Default: v.Default}
		}
		var rest, bridges []agentproto.FlowWire
		for _, w := range on {
			if c.went(w.To) {
				rest = append(rest, join(w.To))
			}
		}
		for _, w := range c.to.Wires {
			if _, was := c.fromW[keyOf(w)]; w.From == v.From && w.Exit == v.Exit && !was && !c.came(w.To) {
				w.ID = ""
				bridges = append(bridges, w)
			}
		}
		switch {
		case len(rest) > 0:
			// Nodes behind it that went too stay in the row until they are
			// taken themselves.
		case len(bridges) > 0:
			rest = bridges
		case c.went(v.From) && !c.leads(v.From, v.Exit):
			// A node that went too would lead nowhere.
			for _, w := range on {
				rest = append(rest, join(w.To))
			}
		}
		for _, w := range rest {
			c.wire(w)
		}
	}
}

// change makes a node the drawing has what it became: left out or not,
// what it does, and where its exits lead.
func (c *carrier) change(node string) error {
	a, b := c.fromN[node], c.toN[node]
	cur, ok := c.into.Node(node)
	if !ok {
		return refuse("the Workflow has no node %q any more", b.Name)
	}
	off := cur.Off
	if a.Off != b.Off {
		off = b.Off
	}
	switch {
	case !sameNode(a, b) && !sameNode(cur, b):
		if cur.Kind != b.Kind {
			return refuse("%q is another kind of node in the Workflow now", cur.Name)
		}
		set := b.Clone()
		set.X, set.Y, set.Off = cur.X, cur.Y, off
		if set.Who != nil && set.Who.Same != "" && !c.has(set.Who.Same) {
			set.Who.Same = ""
		}
		c.ops = append(c.ops, agentproto.FlowOp{Op: agentproto.FlowOpSet, Node: &set})
	case off && !cur.Off:
		c.ops = append(c.ops, agentproto.FlowOp{Op: agentproto.FlowOpOff, ID: node})
	case !off && cur.Off:
		c.ops = append(c.ops, agentproto.FlowOp{Op: agentproto.FlowOpOn, ID: node})
	}
	for _, v := range c.lost(node) {
		c.unwire(v)
	}
	for _, w := range c.gained(node) {
		c.wire(w)
	}
	return nil
}

// FitChanged is what a version of a Workflow says it changed when it took a
// difference from a run.
func FitChanged(f agentproto.FlowFit) string {
	say := map[string]string{
		agentproto.FlowFitAdded: agentproto.FlowChangedRunAdded, agentproto.FlowFitOut: agentproto.FlowChangedRunOut,
		agentproto.FlowFitOn: agentproto.FlowChangedRunOn, agentproto.FlowFitChanged: agentproto.FlowChangedRunChanged,
		agentproto.FlowFitWays: agentproto.FlowChangedRunWays,
	}[f.How]
	if say == "" {
		say = agentproto.FlowChangedRunChanged
	}
	return fmt.Sprintf(say, f.Name)
}
