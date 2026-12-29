//go:build !ios && !android

package agentsvc

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// What a model may do to a drawing that does not add up
// (docs/specs/workflows.md 4.5). What is loose in it is nearly always what the
// user made last: it stays, and where only they know how it goes on, they are
// asked.

// flowLoose reports whether a node stands by itself: no wire leads to it or on
// from it.
func flowLoose(d agentproto.FlowDrawing, n agentproto.FlowNode) bool {
	return n.Kind != agentproto.FlowNodeStart && n.Kind != agentproto.FlowNodeEnd && n.Kind != agentproto.FlowNodeJoin &&
		!slices.ContainsFunc(d.Wires, func(w agentproto.FlowWire) bool { return w.From == n.ID || w.To == n.ID })
}

// flowCut finds a way that was cut in two: the exit of the one node behind
// which nothing comes any more, and the one node that nothing leads to. Where
// it could be more than one there is no telling, and from is empty.
func flowCut(d agentproto.FlowDrawing) (from, exit, to string) {
	g := d.Graph()
	ends, heads := 0, 0
	for _, n := range d.Nodes {
		if flowLoose(d, n) {
			return "", "", ""
		}
		if !g.Reached(n.ID) {
			if !slices.ContainsFunc(g.In(n.ID), func(w agentproto.FlowWire) bool { return !g.Back(w.ID) }) {
				heads, to = heads+1, n.ID
			}
			continue
		}
		exits := agentproto.FlowExitsOf(n)
		if n.Kind == agentproto.FlowNodeScript && len(n.Exits) > 0 { // it leaves by what it names
			exits = exits[2:]
		}
		for _, e := range exits {
			if !agentproto.FlowExitFails(e) && len(g.Out(n.ID, e)) == 0 {
				ends, from, exit = ends+1, n.ID, e
			}
		}
	}
	if ends != 1 || heads != 1 {
		return "", "", ""
	}
	return from, exit, to
}

const flowMendAsk = `leave ops empty, and in say ask them with one short question that proposes a way, so that a yes is enough, such as "Should X come after Y, and go on to Z when ... and to W otherwise?" The proposal follows from the name and the rule of the node, where it has one, and from what the other nodes do`

// flowMendHow says what putting a drawing right is.
func flowMendHow(in agentproto.FlowDraw, called func(string) string) string {
	how := "The drawing does not add up, and a run cannot start. Put that right with as little as possible, and say in say what you did about it. "
	if in.Words != "" {
		return how + "You asked them about it before, which stands in brackets, and they answered: do it as they say."
	}
	how += "Every node that does something stays, also one that nothing leads to: they made it a moment ago. Put it into the way where its name and its work belong in the order of the work: take out the wire that goes there now, lead that one to the node, and lead the node on to what came next."
	if from, exit, to := flowCut(in.Drawing); from != "" {
		return how + fmt.Sprintf(" Here a way was cut in two: behind the exit %s of the node %s nothing comes, and nothing leads to the node %s. Join them there with one wire, and leave everything else as it is.", exit, from, to)
	}
	var loose []string
	for _, n := range in.Drawing.Nodes {
		if n.Kind == agentproto.FlowNodeBranch && flowLoose(in.Drawing, n) {
			loose = append(loose, fmt.Sprintf("%q", called(n.ID)))
		}
	}
	if len(loose) > 0 {
		how += " Of " + strings.Join(loose, " and ") + " only they know where each way leads. Do not guess it: " + flowMendAsk + "."
	}
	return how
}

// flowMendFits refuses a repair that takes a node out, or that guesses. It is
// for one without a word of the user: what they answer is done.
func flowMendFits(was, is agentproto.FlowDrawing) error {
	ways := func(d agentproto.FlowDrawing, from, exit string) (n int) {
		for _, w := range d.Wires {
			if w.From == from && w.Exit == exit {
				n++
			}
		}
		return n
	}
	if from, exit, to := flowCut(was); from != "" {
		if ways(is, from, exit) == 0 {
			return fmt.Errorf("still nothing comes behind the exit %s of %s, so a run ends there. Lead it to %s", exit, from, to)
		}
		for _, w := range is.Wires {
			if had := ways(was, w.From, w.Exit); had > 0 && ways(is, w.From, w.Exit) > had {
				return fmt.Errorf("two ways leave %s by %s now, side by side. Leave that one as it was, and lead %s on to %s", w.From, w.Exit, from, to)
			}
		}
	}
	for _, n := range was.Nodes {
		if n.Kind == agentproto.FlowNodeEnd || n.Kind == agentproto.FlowNodeJoin {
			continue
		}
		after, there := is.Node(n.ID)
		switch {
		case !there || after.Off && !n.Off:
			return fmt.Errorf("it takes the node %s out, which they made. Every node stays", n.ID)
		case !flowLoose(was, n):
			continue
		case n.Kind == agentproto.FlowNodeBranch:
			return fmt.Errorf("where the ways of %s lead is a guess. Change nothing: %s", n.ID, flowMendAsk)
		}
		on := false
		for _, w := range is.Wires {
			on = on || w.From == n.ID
			if had := ways(was, w.From, w.Exit); w.To == n.ID && had > 0 && ways(is, w.From, w.Exit) > had {
				return fmt.Errorf("it puts %s beside the way that was there. Put it into the way: take out the wire that leaves %s by %s, and lead %s on to where that one went", n.ID, w.From, w.Exit, n.ID)
			}
		}
		if !on {
			return errors.New("nothing leads on from " + n.ID + ", so a run ends there. Lead it on to what came next")
		}
	}
	return nil
}
