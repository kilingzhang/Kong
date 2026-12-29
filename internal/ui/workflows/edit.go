package workflows

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The canvas of a Workflow can be changed. A change counts at once: the
// canvas shows it, and the computer that keeps the Workflow gets it as the
// next version. A change to a Workflow that comes with Kong stays on the canvas
// until the user says where it counts (place.go).

// edits is what was changed on a canvas: the way back and forward, and what
// its computer does not have yet.
type edits struct {
	// can says that the Workflow on the canvas can be changed now, and had
	// that its drawing had places of its own when it was last loaded.
	can, had   bool
	undo, redo []agentproto.FlowDrawing
	// sending says that a version is on its way to the computer, and stale
	// that the canvas changed after it left. words say what the next one
	// changed.
	sending, stale bool
	words          string
	// fresh is a node that was just added: it is brought into sight once it
	// has its size and its place.
	fresh string
	// named are the name and the words about it the Workflow was given and its
	// computer does not have yet.
	named *naming
	// open says the change to one of Kong's Workflows waits for the user to say
	// where it counts, and what says in a few words what it is.
	open bool
	what string
	// placeH is the height of that question while it goes over an open panel, 0
	// where it stands beside one.
	placeH float32
	// askH is its height wherever it stands, 0 while nothing is asked.
	askH float32
	// told is what a sentence of the user changed last, until the next change.
	told *news
	// draft says the canvas holds the script of a kind of the user's own
	// while it is written in its sheet: nothing of it is kept as a Workflow.
	draft bool
}

// naming is what a Workflow is called and what is said about it.
type naming struct{ name, about string }

// undoKept is how many steps back a canvas keeps.
const undoKept = 80

// What a version says it changed. Its computer keeps the sentence with the
// version, so it is in English like every text that is kept.
const (
	changedMoved   = "Moved a node."
	changedTidied  = "Tidied the canvas."
	changedOff     = "Switched a node off."
	changedOn      = "Switched a node on."
	changedRemoved = "Took a node out."
	changedAdded   = "Added a node."
	changedWired   = "Drew a wire."
	changedCut     = "Cut a wire."
	changedName    = "Renamed a node."
	changedWork    = "Changed what a node does."
	changedHolds   = "Changed what a node is judged by."
	changedAsks    = "Changed whether a node asks first."
	changedWho     = "Changed who does a node."
	changedWay     = "Changed a way out of a node."
	changedMeta    = "Renamed the Workflow."
	changedNew     = "Made the Workflow."
	changedCopied  = "Copied from another Workflow."
	changedUndone  = "Took the last change back."
	changedRedone  = "Made the change again."
	changedKept    = "Kept a node as one of the user's own."
	changedField   = "Filled in a field of a node."
	changedKind    = "Took the newest version of a node of the user's own."
)

// canEdit reports whether the canvas shows a Workflow whose computer can be
// told of a change.
func (ctl *Controller) canEdit(b *board) bool {
	return b != nil && b.run == nil && !b.looksBack() && ctl.flows().Connected(b.key.server)
}

// change changes the drawing of the Workflow on the canvas. words say what
// was changed.
func (ctl *Controller) change(b *board, tx locales.Messages, words string, fn func(d *agentproto.FlowDrawing)) {
	if !ctl.canEdit(b) {
		return
	}
	next := b.drawing.Clone()
	fn(&next)
	b.ed.remember(b.drawing)
	b.ed.told = nil
	ctl.put(b, tx, next, words)
}

// remember keeps a drawing as the last one that undo leads back to.
func (ed *edits) remember(was agentproto.FlowDrawing) {
	ed.undo = append(ed.undo, was)
	if over := len(ed.undo) - undoKept; over > 0 {
		ed.undo = slices.Delete(ed.undo, 0, over)
	}
	ed.redo = nil
}

// put shows a drawing on the canvas and has its computer keep it.
func (ctl *Controller) put(b *board, tx locales.Messages, next agentproto.FlowDrawing, words string) {
	b.load(next, tx)
	b.ed.stale, b.ed.words = true, words
	ctl.send(b, tx)
}

// send has the computer keep what the canvas shows, one version at a time:
// what changes meanwhile goes with the next.
func (ctl *Controller) send(b *board, tx locales.Messages) {
	t, ok := ctl.flows().Template(b.key.server, b.key.template)
	if b.ed.sending || !ok || b.ed.draft {
		return
	}
	if t.BuiltIn {
		ctl.ask(b, tx, t)
		return
	}
	tpl := b.changed(t).FlowTemplate
	b.ed.sending, b.ed.stale = true, false
	ctl.flows().SaveTemplate(t.ServerID, tpl, b.ed.words, func(out agentproto.FlowTemplateOutput, err error) {
		b.ed.sending = false
		if err != nil {
			// The canvas goes back to what the computer has.
			b.ed, b.version = edits{had: b.ed.had}, -1
			ctl.host.QueueToast("error", tx.FlowChangeFailed(), ctl.host.FormatError(err))
			return
		}
		b.version = out.Template.Version
		if b.ed.stale {
			ctl.send(b, tx)
			return
		}
		b.ed.named = nil // its computer has the name now
	})
}

// rename gives the Workflow on the canvas another name, and other words
// about what it is for.
func (ctl *Controller) rename(b *board, tx locales.Messages, name, about string) {
	if name = strings.Join(strings.Fields(name), " "); name == "" || !ctl.canEdit(b) {
		return
	}
	b.ed.named = &naming{name: name, about: strings.TrimSpace(about)}
	b.ed.stale, b.ed.words = true, changedMeta
	ctl.send(b, tx)
}

// The words a new Workflow starts with.
const newFlowName = kit.FlowNewName

// kept shows a Workflow its computer just kept, or says why it did not.
func (ctl *Controller) kept(tx locales.Messages, serverID string) func(agentproto.FlowTemplateOutput, error) {
	return func(out agentproto.FlowTemplateOutput, err error) {
		if err != nil {
			ctl.host.QueueToast("error", tx.FlowChangeFailed(), ctl.host.FormatError(err))
			return
		}
		ctl.ShowWorkflow(serverID, out.Template.ID)
	}
}

// drawByHand makes the Workflow of an empty canvas with a beginning and an end,
// for the user to draw what lies between, and shows it with its name to be
// written. It is for the project of at, or else for every project.
func (ctl *Controller) drawByHand(tx locales.Messages, at place) {
	tpl := agentproto.FlowTemplate{Name: newFlowName}
	if at.project != "" {
		tpl.Project = &agentproto.IssueProject{ID: at.project}
		for _, p := range ctl.host.Projects(at.server) {
			if p.ID == at.project {
				tpl.Project.Name = p.Name
			}
		}
	}
	tpl.Drawing = agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: newEndName},
		},
		Wires: []agentproto.FlowWire{{ID: "start-" + agentproto.FlowExitOK + "-end", From: "start", Exit: agentproto.FlowExitOK, To: "end"}},
	}
	show := ctl.kept(tx, at.server)
	ctl.flows().SaveTemplate(at.server, tpl, changedNew, func(out agentproto.FlowTemplateOutput, err error) {
		if show(out, err); err != nil {
			return
		}
		if ctl.naming = !ctl.phone; ctl.phone {
			ctl.host.ShowSide() // from the chat that would have drawn it
		}
	})
}

// copyWorkflow makes a Workflow of the user's own from another, and shows
// it.
func (ctl *Controller) copyWorkflow(tx locales.Messages, t agentchat.FlowTemplateEntry) {
	tpl := t.FlowTemplate
	tpl.ID, tpl.Name, tpl.Drawing = "", tx.FlowCopyName(say(tx, t.Name)), t.Drawing.Clone()
	// A copy is a Workflow of its own: it stands in for no other one.
	tpl.Base = ""
	ctl.flows().SaveTemplate(t.ServerID, tpl, changedCopied, ctl.kept(tx, t.ServerID))
}

// dropWorkflow takes a Workflow of the user's own out of the list. After a
// version of another one, the page shows what it was made from.
func (ctl *Controller) dropWorkflow(tx locales.Messages, at shown) {
	if t, ok := ctl.flows().Template(at.server, at.template); ok && t.Base != "" && ctl.at == at {
		ctl.next = shown{server: at.server, template: t.Base}
	}
	ctl.flows().DeleteTemplate(at.server, at.template, func(err error) {
		if err != nil {
			ctl.host.QueueToast("error", tx.FlowChangeFailed(), ctl.host.FormatError(err))
		}
	})
}

// undo takes the last change back, and redo makes it again.
func (ctl *Controller) undo(b *board, tx locales.Messages) {
	if n := len(b.ed.undo); n > 0 && ctl.canEdit(b) {
		prev := b.ed.undo[n-1]
		b.ed.undo, b.ed.redo, b.ed.told = b.ed.undo[:n-1], append(b.ed.redo, b.drawing), nil
		ctl.put(b, tx, prev, changedUndone)
	}
}

func (ctl *Controller) redo(b *board, tx locales.Messages) {
	if n := len(b.ed.redo); n > 0 && ctl.canEdit(b) {
		next := b.ed.redo[n-1]
		b.ed.redo, b.ed.undo, b.ed.told = b.ed.redo[:n-1], append(b.ed.undo, b.drawing), nil
		ctl.put(b, tx, next, changedRedone)
	}
}

// places writes where the nodes stand on the canvas into a drawing.
func (b *board) places(d *agentproto.FlowDrawing) {
	for i := range d.Nodes {
		if n := b.node(d.Nodes[i].ID); n != nil {
			x, y := n.place()
			d.Nodes[i].X, d.Nodes[i].Y = math.Round(float64(x)), math.Round(float64(y))
		}
	}
}

// moved keeps the places of the nodes after one was dragged.
func (ctl *Controller) moved(b *board, tx locales.Messages) {
	ctl.change(b, tx, changedMoved, b.places)
}

// tidyUp gives the places back to the layout.
func (ctl *Controller) tidyUp(b *board, tx locales.Messages) {
	ctl.change(b, tx, changedTidied, func(d *agentproto.FlowDrawing) {
		for i := range d.Nodes {
			d.Nodes[i].X, d.Nodes[i].Y = 0, 0
		}
	})
}

// switchNode switches a node off, so that a run passes it over, or on again.
func (ctl *Controller) switchNode(b *board, tx locales.Messages, id string) {
	n := b.node(id)
	if n == nil {
		return
	}
	words := changedOff
	if n.Off {
		words = changedOn
	}
	ctl.change(b, tx, words, func(d *agentproto.FlowDrawing) {
		for i := range d.Nodes {
			if d.Nodes[i].ID == id {
				d.Nodes[i].Off = !d.Nodes[i].Off
			}
		}
	})
}

// removeNode takes a node out. Where one way led through it, the nodes
// before it lead on to the one behind it, as if the node had been passed
// over; its other wires go with it.
func (ctl *Controller) removeNode(b *board, tx locales.Messages, id string) {
	n := b.node(id)
	if n == nil || n.Kind == agentproto.FlowNodeStart {
		return
	}
	on := ""
	if exits := agentproto.FlowExitsOf(n.FlowNode); len(exits) > 0 {
		if out := b.graph.Out(id, exits[0]); len(out) == 1 && !b.graph.Back(out[0].ID) && out[0].To != id {
			on = out[0].To
		}
	}
	ctl.change(b, tx, changedRemoved, func(d *agentproto.FlowDrawing) {
		all := d.Wires
		d.Wires = make([]agentproto.FlowWire, 0, len(all))
		for _, w := range all {
			switch {
			case w.From == id:
				continue
			case w.To != id:
			case on == "" || b.graph.Back(w.ID):
				continue
			case slices.ContainsFunc(all, func(o agentproto.FlowWire) bool { return o.From == w.From && o.Exit == w.Exit && o.To == on }):
				continue // that way is drawn already
			default:
				w.To = on
			}
			d.Wires = append(d.Wires, w)
		}
		d.Nodes = slices.DeleteFunc(d.Nodes, func(n agentproto.FlowNode) bool { return n.ID == id })
	})
	if b.sel == id {
		b.sel = ""
	}
}

// kindMenu asks what a new node is: behind a node, in the middle of a wire,
// where a pulled wire was let go, or on its own.
type kindMenu struct {
	// from is the node whose exit leads to the new one, and wire the wire the
	// new one goes into; without either it stands alone.
	from, wire string
	// x and y are where the menu stands on the canvas as it shows, and wx and
	// wy where the node goes when at says that the user chose the place.
	x, y, wx, wy float32
	at           bool
	// low says that y is the menu's lower edge: it stands over a button.
	low bool
	// text is what the user says the node is to do.
	text string
	born float32
}

// kinds are the kinds of node the menu offers. The others need more than the
// canvas can ask yet.
var kinds = []string{
	agentproto.FlowNodeAgent, agentproto.FlowNodeCheck, agentproto.FlowNodeReview,
	agentproto.FlowNodeAsk, agentproto.FlowNodeBranch, agentproto.FlowNodeScript,
	agentproto.FlowNodeJoin, agentproto.FlowNodeEnd,
}

// The words a new node starts with. They are kept in English and shown in the
// app's language until the user writes their own.
const (
	newNodeName  = kit.FlowNewNodeName
	newJoinName  = kit.FlowNewJoinName
	newEndName   = "Done"
	newAskName   = "You agree"
	newAskWork   = "Is this what you wanted?"
	newCheckName = "Check"
	newLookName  = "Review"
	newLookWork  = "Judge the change against what was agreed: does it do what was wanted, is something broken, was each item proven? Change nothing."
	// A Branch parts into two ways until the user names others: a rule that
	// gives true takes the first, and one that gives false the last.
	newBranchName = kit.FlowNewBranchName
	newBranchYes  = kit.FlowNewBranchYes
	newBranchElse = kit.FlowNewBranchElse
	newScriptName = kit.FlowNewScriptName
	// nameMost is how long a name made from a sentence may be.
	nameMost = 28
)

// newNode is a node of a kind as it comes onto the canvas. text is what the
// user said it is to do: what a session is told, and the words the rule of a
// Branch or a script is written from.
func newNode(kind, text string) agentproto.FlowNode {
	n := agentproto.FlowNode{Kind: kind}
	text = strings.TrimSpace(text)
	switch kind {
	case agentproto.FlowNodeBranch:
		n.Name, n.Rule = newBranchName, &agentproto.FlowCondition{Kind: agentproto.FlowFactRule, Words: text}
		n.Exits = []agentproto.FlowExit{{ID: "yes", Name: newBranchYes}, {ID: "otherwise", Name: newBranchElse}}
		if text != "" {
			n.Name = shortName(text)
		}
	case agentproto.FlowNodeScript:
		n.Name, n.Script = newScriptName, &agentproto.FlowScript{Words: text}
		if text != "" {
			n.Name = shortName(text)
		}
	case agentproto.FlowNodeCheck:
		n.Name = newCheckName
	case agentproto.FlowNodeReview:
		n.Name, n.Work = newLookName, newLookWork
	case agentproto.FlowNodeAsk:
		n.Name, n.Work = newAskName, newAskWork
	case agentproto.FlowNodeJoin:
		n.Name = newJoinName
	case agentproto.FlowNodeEnd:
		n.Name = newEndName
	default:
		n.Name = newNodeName
		if text != "" {
			n.Name, n.Work = shortName(text), text
		}
	}
	return n
}

// shortName makes a name from a sentence: its beginning, cut between words
// where it has any.
func shortName(text string) string {
	line := []rune(firstLine(text))
	if len(line) <= nameMost {
		return strings.TrimRight(string(line), ".。")
	}
	cut := nameMost
	for i := nameMost; i > nameMost/2; i-- {
		if line[i] == ' ' {
			cut = i
			break
		}
	}
	return strings.TrimSpace(string(line[:cut])) + "…"
}

// freeID is an ID for a new node of a kind that no node has.
func (b *board) freeID(kind string) string {
	for i := 1; ; i++ {
		if id := fmt.Sprintf("%s-%d", kind, i); b.node(id) == nil {
			return id
		}
	}
}

// wireID names a wire by the way it leads, as the Workflows that come with
// Kong do.
func wireID(d *agentproto.FlowDrawing, from, exit, to string) string {
	id := from + "-" + exit + "-" + to
	for i := 2; slices.ContainsFunc(d.Wires, func(w agentproto.FlowWire) bool { return w.ID == id }); i++ {
		id = fmt.Sprintf("%s-%s-%s-%d", from, exit, to, i)
	}
	return id
}

// wayOut is the exit a new wire from a node to another leaves by. A way on
// takes the first exit that says the node held, a way back the first that
// says it did not, and of several the first that leads nowhere yet. ok is
// false when that way is drawn already, or the node has no exit.
func (b *board) wayOut(from *node, to string, back bool) (exit string, ok bool) {
	all := agentproto.FlowExitsOf(from.FlowNode)
	var fit []string
	for _, e := range all {
		if agentproto.FlowExitFails(e) == back {
			fit = append(fit, e)
		}
	}
	if len(fit) == 0 {
		fit = all // a node that cannot say no goes back by the exit it has
	}
	if len(fit) == 0 {
		return "", false
	}
	exit = fit[0]
	for _, e := range fit {
		if len(b.graph.Out(from.ID, e)) == 0 {
			exit = e
			break
		}
	}
	for _, w := range b.graph.Out(from.ID, exit) {
		if w.To == to {
			return "", false
		}
	}
	return exit, true
}

// leadsBack reports whether a wire from a node to another would be a way
// back: the other one stands before it on the way forward.
func (b *board) leadsBack(from, to string) bool { return b.graph.Behind(from)[to] }

// connect draws a wire from a node to another.
func (ctl *Controller) connect(b *board, tx locales.Messages, from, to string) {
	a := b.node(from)
	if a == nil || b.node(to) == nil {
		return
	}
	exit, ok := b.wayOut(a, to, b.leadsBack(from, to))
	if !ok {
		return
	}
	ctl.change(b, tx, changedWired, func(d *agentproto.FlowDrawing) {
		d.Wires = append(d.Wires, agentproto.FlowWire{ID: wireID(d, from, exit, to), From: from, Exit: exit, To: to})
	})
}

// cutWire takes a wire away.
func (ctl *Controller) cutWire(b *board, tx locales.Messages, id string) {
	ctl.change(b, tx, changedCut, func(d *agentproto.FlowDrawing) {
		d.Wires = slices.DeleteFunc(d.Wires, func(w agentproto.FlowWire) bool { return w.ID == id })
	})
}

// setNode changes one node of the Workflow on the canvas.
func (ctl *Controller) setNode(b *board, tx locales.Messages, id, words string, fn func(n *agentproto.FlowNode)) {
	ctl.change(b, tx, words, func(d *agentproto.FlowDrawing) {
		for i := range d.Nodes {
			if d.Nodes[i].ID == id {
				fn(&d.Nodes[i])
			}
		}
	})
}

// setWire changes one wire of the Workflow on the canvas.
func (ctl *Controller) setWire(b *board, tx locales.Messages, id string, fn func(w *agentproto.FlowWire)) {
	ctl.change(b, tx, changedWay, func(d *agentproto.FlowDrawing) {
		for i := range d.Wires {
			if d.Wires[i].ID == id {
				fn(&d.Wires[i])
			}
		}
	})
}

// setExit has a wire leave its node by another exit, unless a wire leads
// that way already.
func (ctl *Controller) setExit(b *board, tx locales.Messages, id, exit string) {
	for _, w := range b.drawing.Wires {
		if w.ID != id || w.Exit == exit {
			continue
		}
		for _, o := range b.graph.Out(w.From, exit) {
			if o.To == w.To {
				return
			}
		}
		ctl.change(b, tx, changedWay, func(d *agentproto.FlowDrawing) {
			for i := range d.Wires {
				if w := &d.Wires[i]; w.ID == id {
					w.Exit, w.ID = exit, ""
					w.ID = wireID(d, w.From, exit, w.To)
				}
			}
		})
		return
	}
}

// freeUnder is the place at a point, or the nearest under it, where a node of
// a size covers no other.
func (b *board) freeUnder(x, y, w, h float32) (float32, float32) {
	const gap = 28
	for range len(b.nodes) + 1 {
		moved := false
		for _, n := range b.nodes {
			nx, ny := n.place()
			if x < nx+n.w+gap && nx < x+w+gap && y < ny+n.h+gap && ny < y+h+gap {
				y, moved = ny+n.h+gap, true
			}
		}
		if !moved {
			break
		}
	}
	return x, y
}

// roomBetween is the room a node put into a wire needs on a canvas whose
// nodes have places of their own: about its width, and the gap to the next.
func roomBetween(n agentproto.FlowNode) float64 {
	if smallKind(n.Kind) {
		return 150
	}
	w := float64(78)
	for _, r := range n.Name {
		if r < 0x2e80 {
			w += 8.5
		} else {
			w += 15
		}
	}
	return max(w, float64(cardW)) + 56
}

// addNode puts the node the menu asked for onto the canvas: into its wire,
// where the nodes behind it make room; behind its node; or where the user let
// the wire go. The new node is picked, so that its panel says what it needs.
func (ctl *Controller) addNode(b *board, tx locales.Messages, kind, text string) {
	ctl.putNode(b, tx, newNode(kind, text))
}

// putNode puts a node where the menu of kinds was asked for one.
func (ctl *Controller) putNode(b *board, tx locales.Messages, n agentproto.FlowNode) {
	m := b.menu
	if m == nil || !ctl.canEdit(b) {
		return
	}
	b.menu = nil
	kind := n.Kind
	n.ID = b.freeID(kind)
	half := float64(pillH) / 2
	if !smallKind(kind) {
		half = float64(cardH) / 2
	}
	from, placed := b.node(m.from), b.drawing.HasPlaces()
	var into *wire
	for _, w := range b.wires {
		if w.ID == m.wire && m.wire != "" {
			into = w
		}
	}
	ctl.change(b, tx, changedAdded, func(d *agentproto.FlowDrawing) {
		if m.at && !placed {
			b.places(d) // the user chose a place: now every node has one
		}
		switch {
		case into != nil:
			a, z := b.node(into.From), b.node(into.To)
			if a == nil || z == nil {
				return
			}
			if a.Stage == z.Stage {
				n.Stage = a.Stage
			}
			if placed {
				// It takes the place of the node behind it, which moves on
				// with all that follows.
				zx, _ := z.place()
				n.X, n.Y = float64(zx), float64(a.portY())-half
				ahead, by := b.graph.Ahead(z.ID), roomBetween(n)
				for i := range d.Nodes {
					if id := d.Nodes[i].ID; id == z.ID || ahead[id] {
						d.Nodes[i].X += by
					}
				}
			}
			for i := range d.Wires {
				if w := &d.Wires[i]; w.ID == into.ID {
					w.To, w.ID = n.ID, ""
					w.ID = wireID(d, w.From, w.Exit, n.ID)
				}
			}
			if exits := agentproto.FlowExitsOf(n); len(exits) > 0 {
				d.Wires = append(d.Wires, agentproto.FlowWire{ID: wireID(d, n.ID, exits[0], z.ID), From: n.ID, Exit: exits[0], To: z.ID})
			}
		case from != nil:
			n.Stage = from.Stage
			switch {
			case m.at:
				n.X, n.Y = float64(m.wx), float64(m.wy)-half
			case placed:
				fx, _ := from.place()
				n.X, n.Y = float64(fx+from.w)+64, float64(from.portY())-half
			}
			if exit, ok := b.wayOut(from, n.ID, false); ok {
				d.Wires = append(d.Wires, agentproto.FlowWire{ID: wireID(d, from.ID, exit, n.ID), From: from.ID, Exit: exit, To: n.ID})
			}
		case m.low:
			// From the corner: in the middle of the view, or under what
			// stands there.
			w := float32(roomBetween(n) - 56)
			x, y := b.freeUnder(m.wx-w/2, m.wy-float32(half), w, float32(2*half))
			n.X, n.Y = float64(x), float64(y)
		case m.at:
			n.X, n.Y = float64(m.wx), float64(m.wy)-half
		}
		d.Nodes = append(d.Nodes, n)
	})
	if b.node(n.ID) != nil {
		b.sel, b.ed.fresh = n.ID, n.ID
	}
}
