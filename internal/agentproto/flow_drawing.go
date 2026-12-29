package agentproto

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// FlowExitsOf lists the exits of a node, in the order they are drawn.
func FlowExitsOf(n FlowNode) []string {
	named := func() []string {
		out := make([]string, 0, len(n.Exits))
		for _, e := range n.Exits {
			if e.ID != "" && !slices.Contains(out, e.ID) {
				out = append(out, e.ID)
			}
		}
		return out
	}
	switch n.Kind {
	case FlowNodeStart, FlowNodeWait:
		return []string{FlowExitOK}
	case FlowNodeAgent:
		if len(n.Holds) > 0 {
			return []string{FlowExitOK, FlowExitNo, FlowExitStuck}
		}
		return []string{FlowExitOK, FlowExitStuck}
	case FlowNodeAsk:
		if own := named(); len(own) > 0 {
			return own
		}
		return []string{FlowExitOK, FlowExitNo}
	case FlowNodeBranch:
		return named()
	case FlowNodeScript:
		out := []string{FlowExitOK, FlowExitNo}
		for _, id := range named() {
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
		return out
	case FlowNodeEnd:
		return nil
	}
	return []string{FlowExitOK, FlowExitNo}
}

// unwritten reports whether the rule of a node is missing: there is none, or
// it has its words and no code yet.
func unwritten(rule *FlowCondition) bool {
	return rule == nil || rule.Kind == FlowFactRule && strings.TrimSpace(rule.Rule) == ""
}

// FlowExitFails reports whether an exit says the node did not hold. Wires
// from such an exit are ways to choose from, one for each reason; wires from
// any other exit are all taken, side by side.
func FlowExitFails(exit string) bool { return exit == FlowExitNo || exit == FlowExitStuck }

// FlowJudges reports whether a node can end a loop: it judges, asks, or parts
// the ways.
func FlowJudges(n FlowNode) bool {
	switch n.Kind {
	case FlowNodeCheck, FlowNodeReview, FlowNodeAsk, FlowNodeBranch, FlowNodeWait, FlowNodeScript, FlowNodeJoin, FlowNodeEach, FlowNodeFlow:
		return true
	}
	return len(n.Holds) > 0
}

// FlowWorks reports whether a session does the node.
func FlowWorks(n FlowNode) bool { return n.Kind == FlowNodeAgent || n.Kind == FlowNodeReview }

// FlowGraph is a drawing with its wires sorted out: which lead where, and
// which are ways back.
type FlowGraph struct {
	Drawing FlowDrawing
	nodes   map[string]int
	out, in map[string][]FlowWire
	back    map[string]bool
	reached map[string]bool
	start   string
}

// Graph sorts the wires of a drawing out.
func (d FlowDrawing) Graph() *FlowGraph {
	g := &FlowGraph{Drawing: d, nodes: map[string]int{}, out: map[string][]FlowWire{}, in: map[string][]FlowWire{}, back: map[string]bool{}, reached: map[string]bool{}}
	for i, n := range d.Nodes {
		if _, twice := g.nodes[n.ID]; !twice {
			g.nodes[n.ID] = i
		}
		if n.Kind == FlowNodeStart && g.start == "" {
			g.start = n.ID
		}
	}
	for _, w := range d.Wires {
		if _, ok := g.nodes[w.From]; !ok {
			continue
		}
		if _, ok := g.nodes[w.To]; !ok {
			continue
		}
		g.out[w.From] = append(g.out[w.From], w)
		g.in[w.To] = append(g.in[w.To], w)
	}
	// A wire is a way back when it leads to a node the way already passed.
	// The way forward is followed first, so a judge's "no" to an earlier
	// node is the way back and not the way that made the node earlier.
	for id := range g.out {
		slices.SortStableFunc(g.out[id], func(a, b FlowWire) int {
			return boolRank(FlowExitFails(a.Exit)) - boolRank(FlowExitFails(b.Exit))
		})
	}
	const (
		onWay = 1
		done  = 2
	)
	seen := map[string]int{}
	var walk func(id string)
	walk = func(id string) {
		seen[id] = onWay
		g.reached[id] = true
		for _, w := range g.out[id] {
			switch seen[w.To] {
			case onWay:
				g.back[w.ID] = true
			case 0:
				walk(w.To)
			}
		}
		seen[id] = done
	}
	if g.start != "" {
		walk(g.start)
	}
	// What Start does not reach is walked too, so its loops are known.
	for _, n := range d.Nodes {
		if seen[n.ID] == 0 {
			reached := g.reached
			g.reached = map[string]bool{}
			walk(n.ID)
			g.reached = reached
		}
	}
	return g
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Start is the ID of the Start node, or "".
func (g *FlowGraph) Start() string { return g.start }

// Node returns a node by its ID.
func (g *FlowGraph) Node(id string) (FlowNode, bool) {
	i, ok := g.nodes[id]
	if !ok {
		return FlowNode{}, false
	}
	return g.Drawing.Nodes[i], true
}

// Out are the wires that leave a node, by an exit when one is named.
func (g *FlowGraph) Out(node, exit string) []FlowWire {
	if exit == "" {
		return g.out[node]
	}
	var out []FlowWire
	for _, w := range g.out[node] {
		if w.Exit == exit {
			out = append(out, w)
		}
	}
	return out
}

// In are the wires that lead into a node.
func (g *FlowGraph) In(node string) []FlowWire { return g.in[node] }

// Back reports whether a wire is a way back.
func (g *FlowGraph) Back(wire string) bool { return g.back[wire] }

// Reached reports whether Start leads to a node.
func (g *FlowGraph) Reached(node string) bool { return g.reached[node] }

// Order lists the nodes the way forward passes, each behind all that lead to
// it. Where several can come next, the one that was drawn first does.
func (g *FlowGraph) Order() []string {
	left := map[string]int{}
	for id := range g.reached {
		for _, w := range g.out[id] {
			if !g.back[w.ID] {
				left[w.To]++
			}
		}
	}
	var out []string
	passed := map[string]bool{}
	for {
		next := ""
		for _, n := range g.Drawing.Nodes {
			if g.reached[n.ID] && !passed[n.ID] && left[n.ID] == 0 {
				next = n.ID
				break
			}
		}
		if next == "" {
			return out
		}
		passed[next], out = true, append(out, next)
		for _, w := range g.out[next] {
			if !g.back[w.ID] {
				left[w.To]--
			}
		}
	}
}

// Steps are the nodes in which something is done, in the order of the work:
// without the Start, the Ends, what only leads on, and what is switched off.
func (g *FlowGraph) Steps() []FlowNode {
	var out []FlowNode
	for _, id := range g.Order() {
		n, _ := g.Node(id)
		switch n.Kind {
		case FlowNodeStart, FlowNodeEnd, FlowNodeJoin, FlowNodeBranch:
			continue
		}
		if !n.Off {
			out = append(out, n)
		}
	}
	return out
}

// Ahead are the nodes the way forward leads to from a node, itself left out.
func (g *FlowGraph) Ahead(node string) map[string]bool {
	out := map[string]bool{}
	var walk func(id string)
	walk = func(id string) {
		for _, w := range g.out[id] {
			if g.back[w.ID] || out[w.To] || w.To == node {
				continue
			}
			out[w.To] = true
			walk(w.To)
		}
	}
	walk(node)
	return out
}

// Behind are the nodes the way forward leads through to a node, itself left
// out.
func (g *FlowGraph) Behind(node string) map[string]bool {
	out := map[string]bool{}
	var walk func(id string)
	walk = func(id string) {
		for _, w := range g.in[id] {
			if g.back[w.ID] || out[w.From] || w.From == node {
				continue
			}
			out[w.From] = true
			walk(w.From)
		}
	}
	walk(node)
	return out
}

// NearestWorker is the Agent node nearest before a node on the way forward:
// where "does not hold" leads when no way back is drawn.
func (g *FlowGraph) NearestWorker(node string) string {
	seen := map[string]bool{node: true}
	queue := []string{node}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, w := range g.in[id] {
			if g.back[w.ID] || seen[w.From] {
				continue
			}
			seen[w.From] = true
			if n, _ := g.Node(w.From); n.Kind == FlowNodeAgent && !n.Off {
				return w.From
			}
			queue = append(queue, w.From)
		}
	}
	return ""
}

// JoinAhead is the Join the ways forward from a node lead straight into, or
// "": a judge that stands beside others sends its findings on to it.
func (g *FlowGraph) JoinAhead(node string) string {
	for _, w := range g.out[node] {
		if FlowExitFails(w.Exit) || g.back[w.ID] {
			continue
		}
		if n, _ := g.Node(w.To); n.Kind == FlowNodeJoin {
			return w.To
		}
	}
	return ""
}

// Plan is the node whose session plans, or "".
func (g *FlowGraph) Plan() string {
	for _, n := range g.Drawing.Nodes {
		if n.Plans && !n.Off {
			return n.ID
		}
	}
	return ""
}

// Faults of a drawing (FlowMark.Code).
const (
	FlowMarkNoStart     = "no_start"
	FlowMarkTwoStarts   = "two_starts"
	FlowMarkSameID      = "same_id"
	FlowMarkNoName      = "no_name"
	FlowMarkKind        = "kind"
	FlowMarkUnreached   = "unreached"
	FlowMarkLoop        = "loop_no_judge"
	FlowMarkJoin        = "join_one_way"
	FlowMarkWire        = "wire"
	FlowMarkNoCondition = "no_condition"
	FlowMarkNoWork      = "no_work"
	FlowMarkNoRule      = "no_rule"
	FlowMarkNoScript    = "no_script"
	FlowMarkNoTemplate  = "no_template"
	FlowMarkNoBody      = "no_body"
	FlowMarkNoExits     = "no_exits"
	FlowMarkWays        = "ways"
	FlowMarkSame        = "same"
	FlowMarkInside      = "inside"
	FlowMarkMeet        = "meet"
	FlowMarkHive        = "hive"
	FlowMarkSense       = "sense"
)

// Marks says what does not add up in a drawing (docs/specs/workflows.md
// 3.5). A Workflow with marks cannot be started.
func (d FlowDrawing) Marks() []FlowMark {
	g := d.Graph()
	var marks []FlowMark
	mark := func(node, code, text string) {
		marks = append(marks, FlowMark{Node: node, Code: code, Text: text})
	}
	starts, ids := 0, map[string]bool{}
	for _, n := range d.Nodes {
		if ids[n.ID] || n.ID == "" {
			mark(n.ID, FlowMarkSameID, "Two nodes have the same ID.")
		}
		ids[n.ID] = true
		if n.Kind == FlowNodeStart {
			if starts++; starts == 2 {
				mark(n.ID, FlowMarkTwoStarts, "A Workflow has one Start.")
			}
		}
	}
	if starts == 0 {
		mark("", FlowMarkNoStart, "A Workflow needs a Start.")
	}
	ways := map[[3]string]bool{}
	for _, w := range d.Wires {
		from, okFrom := g.Node(w.From)
		to, okTo := g.Node(w.To)
		bad := func(text string) {
			marks = append(marks, FlowMark{Node: w.From, Wire: w.ID, Code: FlowMarkWire, Text: text})
		}
		way := [3]string{w.From, w.Exit, w.To}
		twice := ways[way]
		ways[way] = true
		switch {
		case twice:
			bad("Two wires lead the same way.")
		case !okFrom || !okTo:
			bad("A wire leads to a node that is gone.")
		case to.Kind == FlowNodeStart:
			bad("No wire leads into Start.")
		case !slices.Contains(FlowExitsOf(from), w.Exit):
			bad("This node has no such exit.")
		case w.From == w.To && !FlowJudges(from):
			bad("A wire leads back into its own node.")
		}
	}
	for _, n := range d.Nodes {
		if !slices.Contains(FlowNodeKinds, n.Kind) {
			mark(n.ID, FlowMarkKind, "This kind of node is not known.")
			continue
		}
		if strings.TrimSpace(n.Name) == "" && n.Kind != FlowNodeStart && n.Kind != FlowNodeEnd && n.Kind != FlowNodeJoin {
			mark(n.ID, FlowMarkNoName, "The node needs a name.")
		}
		if starts > 0 && !g.Reached(n.ID) {
			mark(n.ID, FlowMarkUnreached, "No way leads here from Start.")
		}
		for _, c := range n.Conditions() {
			if c.Kind != FlowFactEvent {
				continue
			}
			if _, err := c.Listens(); err != nil {
				mark(n.ID, FlowMarkSense, "What the node waits for cannot be listened for: "+err.Error()+".")
			}
		}
		switch n.Kind {
		case FlowNodeAgent, FlowNodeReview, FlowNodeAsk:
			if strings.TrimSpace(n.Work) == "" {
				mark(n.ID, FlowMarkNoWork, "The node does not say what to do.")
			}
		case FlowNodeCheck, FlowNodeWait:
			if len(n.Holds) == 0 {
				mark(n.ID, FlowMarkNoCondition, "The node has nothing to judge by.")
			}
		case FlowNodeBranch:
			if unwritten(n.Rule) {
				mark(n.ID, FlowMarkNoRule, "A Branch needs a rule that picks the way.")
			}
			if len(FlowExitsOf(n)) < 2 {
				mark(n.ID, FlowMarkNoExits, "A Branch needs two ways or more.")
			}
		case FlowNodeScript:
			if n.Own == "" && (n.Script == nil || strings.TrimSpace(n.Script.Code) == "") {
				mark(n.ID, FlowMarkNoScript, "The node has no script yet.")
			}
		case FlowNodeFlow:
			if n.Template == "" {
				mark(n.ID, FlowMarkNoTemplate, "The node does not say which Workflow it runs.")
			}
		case FlowNodeEach:
			if unwritten(n.Rule) {
				mark(n.ID, FlowMarkNoRule, "An Each needs a rule that gives its list.")
			}
			if n.Body == nil || len(n.Body.Nodes) == 0 {
				mark(n.ID, FlowMarkNoBody, "An Each needs nodes inside it.")
			} else if inner := n.Body.Marks(); len(inner) > 0 {
				mark(n.ID, FlowMarkInside, "Inside: "+inner[0].Text)
			}
		case FlowNodeJoin:
			ways := 0
			for _, w := range g.In(n.ID) {
				if !g.Back(w.ID) {
					ways++
				}
			}
			if ways < 2 {
				mark(n.ID, FlowMarkJoin, "A Join needs more than one way in.")
			}
		}
		if n.Who != nil && n.Who.Same != "" {
			if same, ok := g.Node(n.Who.Same); !ok || !FlowWorks(same) || same.ID == n.ID {
				mark(n.ID, FlowMarkSame, "The node whose session goes on here is gone.")
			}
		}
		if n.Who != nil && len(n.Who.Hive) > 0 && n.Kind != FlowNodeAgent {
			mark(n.ID, FlowMarkHive, "Only a node that an agent does can have a hive.")
		}
		// Ways to choose from: every way but one names its reason.
		for _, exit := range FlowExitsOf(n) {
			ways := g.Out(n.ID, exit)
			if !FlowExitFails(exit) || len(ways) < 2 {
				continue
			}
			plain := 0
			for _, w := range ways {
				if strings.TrimSpace(w.Why) == "" || w.Default {
					plain++
				}
			}
			if plain > 1 {
				mark(n.ID, FlowMarkWays, "Of several ways back, all but one need a reason.")
			}
		}
	}
	marks = append(marks, d.meetMarks(g)...)
	// A loop has a judge in it.
	for _, w := range d.Wires {
		if !g.Back(w.ID) {
			continue
		}
		from, _ := g.Node(w.From)
		judged := FlowExitFails(w.Exit) || FlowJudges(from)
		if !judged {
			ahead := g.Ahead(w.To)
			behind := g.Behind(w.From)
			for _, n := range d.Nodes {
				if (n.ID == w.To || ahead[n.ID] && behind[n.ID]) && FlowJudges(n) {
					judged = true
					break
				}
			}
		}
		if !judged {
			marks = append(marks, FlowMark{Node: w.From, Wire: w.ID, Code: FlowMarkLoop, Text: "This loop has nothing in it that judges, so it would never end."})
		}
	}
	return marks
}

// MarkWords says what does not add up, and at which node: by its name, or by
// its ID when it has none of its own.
func (d FlowDrawing) MarkWords(m FlowMark) string {
	n, ok := d.Node(m.Node)
	if !ok {
		return m.Text
	}
	text := m.Text
	for _, w := range d.Wires {
		if m.Code == FlowMarkWire && w.ID == m.Wire {
			text = fmt.Sprintf("%s The wire is from %q, exit %q, to %q, and the exits of this node are %s.", text, w.From, w.Exit, w.To, cmp.Or(strings.Join(FlowExitsOf(n), ", "), "none"))
		}
	}
	name := n.Name
	for _, o := range d.Nodes {
		if o.ID != n.ID && o.Name == n.Name {
			name = n.ID
		}
	}
	return fmt.Sprintf("%q: %s", cmp.Or(name, n.ID), text)
}

// meetMarks marks where ways that run side by side meet outside a Join. A
// Join waits for all of them; meeting anywhere else, each would do that node
// for itself.
func (d FlowDrawing) meetMarks(g *FlowGraph) []FlowMark {
	var marks []FlowMark
	met := map[string]bool{}
	for _, n := range d.Nodes {
		for _, exit := range FlowExitsOf(n) {
			if FlowExitFails(exit) {
				continue
			}
			way := map[string]int{}
			var walk func(id string, i int)
			walk = func(id string, i int) {
				at, _ := g.Node(id)
				if at.Kind == FlowNodeJoin || at.Kind == FlowNodeEnd {
					return
				}
				if first, seen := way[id]; seen {
					if first != i && !met[id] {
						met[id] = true
						marks = append(marks, FlowMark{Node: id, Code: FlowMarkMeet, Text: "Ways that run side by side meet here. Put a Join where they meet."})
					}
					return
				}
				way[id] = i
				for _, w := range g.Out(id, "") {
					if !g.Back(w.ID) && !FlowExitFails(w.Exit) {
						walk(w.To, i)
					}
				}
			}
			i := 0
			for _, w := range g.Out(n.ID, exit) {
				if !g.Back(w.ID) {
					i++
					walk(w.To, i)
				}
			}
		}
	}
	return marks
}
