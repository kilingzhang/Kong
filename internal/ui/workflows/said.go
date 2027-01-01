package workflows

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// A sentence changes the drawing (docs/specs/workflows.md 4.5). The user says
// at a node, between two, or of a condition what is to be otherwise, a model
// answers with the change, and the canvas shows it as it shows what the agent
// of the chat changed: the nodes marked, a line on what happens now, and the
// way back. Where no computer has a model, the page is as it was without.

// The places a sentence about a drawing is written in. Those of a node have its
// ID behind them.
const (
	saidNode   = "node:"
	saidHolds  = "holds:"
	saidNeeded = "needed:"
	saidStep   = "step"
	saidMend   = "mend"
	saidAll    = "all"
	saidKeep   = "keep"
)

// saying is the sentence that a model works on, or could not do anything with.
type saying struct {
	// at is the place it was written in, and in what the model was asked.
	at   string
	in   agentproto.FlowDraw
	busy bool
	// wrote is what the user wrote last, and before what was said and asked
	// until then: an answer goes with its question.
	wrote, before string
	// was is the drawing when it was asked, and kept how its texts are kept.
	was  agentproto.FlowDrawing
	kept wording
	// back is what the model asks before it can do it, or with failed why
	// nothing came of it.
	back   string
	failed bool
	// spot is the menu of kinds that the sentence was written in.
	spot *kindMenu
}

// draft is what is being written in one place.
type draft struct {
	text   string
	field  ui.Handle
	ink    kit.MarkdownInk
	typing kit.MarkdownTyping
}

// sayings are what the user says of the drawing on a canvas: the sentence that
// is worked on, one at a time, and what is written and not sent.
type sayings struct {
	said   *saying
	drafts map[string]*draft
}

func (s *sayings) draft(at string) *draft {
	if s.drafts == nil {
		s.drafts = map[string]*draft{}
	}
	if s.drafts[at] == nil {
		s.drafts[at] = &draft{}
	}
	return s.drafts[at]
}

// saidAt is the sentence that was written in a place, nil for none.
func (s *sayings) saidAt(at string) *saying {
	if s.said != nil && s.said.at == at {
		return s.said
	}
	return nil
}

// canSay reports whether a sentence can change what the canvas shows.
func (ctl *Controller) canSay(b *board) bool {
	if b == nil || !ctl.flows().CanChoose(ctl.models(b.home())) {
		return false
	}
	if b.run != nil {
		return b.run.State != agentproto.FlowOver && ctl.flows().Reachable(b.entry)
	}
	return ctl.canEdit(b) && !b.ed.draft
}

// say has a model change the drawing as the user says it. What answers a
// question of the model goes with what the question was about.
func (ctl *Controller) say(b *board, tx locales.Messages, it saying) {
	if b.said != nil && b.said.busy || !ctl.canSay(b) {
		return
	}
	it.wrote = it.in.Words
	if was := b.saidAt(it.at); was != nil && it.wrote != "" {
		if it.before = was.before; !was.failed {
			it.before = was.in.Words + "\n(" + was.back + ")\n"
		}
		if it.spot == nil {
			it.spot = was.spot
		}
		it.in.Node, it.in.Wire = was.in.Node, was.in.Wire
	}
	it.in.Words = it.before + it.wrote
	b.draft(it.at).text = ""
	ctl.about(b, tx, &it)
	it.busy = true
	now := &it
	b.said = now
	ctl.flows().Draw(ctl.models(b.home()), b.home(), it.in, func(out agentproto.FlowDrawn, err error) {
		if b.said != now {
			return // called off
		}
		now.busy = false
		switch {
		case err != nil:
			now.back, now.failed = ctl.host.FormatError(err), true
			if d := b.draft(now.at); d.text == "" {
				d.text = now.wrote // nobody writes it twice
			}
			return
		case len(out.Ops) == 0:
			now.back = out.Say
			return
		}
		now.kept.back(&out)
		b.said = nil
		ctl.drawSaid(b, tx, now, out)
	})
}

// about fills in what the model has to know of what the canvas shows.
func (ctl *Controller) about(b *board, tx locales.Messages, it *saying) {
	in := &it.in
	in.Language, it.was = tx.DateLanguage(), b.drawing.Clone()
	in.Drawing, it.kept = asRead(tx, b.drawing)
	in.ProjectID, in.Everywhere = ctl.worksIn(b)
	if b.run != nil {
		in.Name = b.run.Name
		in.Passed = nil
		for _, n := range b.nodes {
			if n.visit != nil {
				in.Passed = append(in.Passed, n.ID)
			}
		}
		return
	}
	t, ok := ctl.flows().Template(b.key.server, b.key.template)
	if !ok {
		return
	}
	t = b.changed(t)
	in.Name, in.About = say(tx, t.Name), say(tx, t.About)
}

// worksIn is the project that what is on the canvas works in next, as its
// computer knows it, and whether it goes with others too.
func (ctl *Controller) worksIn(b *board) (project string, everywhere bool) {
	if b.run != nil {
		if p := b.run.Project; p != nil && p.Device == "" {
			project = p.ID
		}
		return project, false
	}
	if t, ok := ctl.flows().Template(b.key.server, b.key.template); ok && t.Project != nil {
		return t.Project.ID, false
	}
	if server, p := ctl.goesTo(); server == b.key.server {
		project = p.ID
	}
	return project, true
}

// drawSaid puts what a model made of a sentence where it belongs: on the
// canvas of a Workflow, or into the run.
func (ctl *Controller) drawSaid(b *board, tx locales.Messages, it *saying, out agentproto.FlowDrawn) {
	if b.run != nil {
		ctl.act(b, tx, agentproto.FlowAct{Do: agentproto.FlowDoChange, Ops: out.Ops, Text: out.Say}, nil)
		return
	}
	if cur := ctl.board; cur != nil && cur != b && cur.key == b.key {
		b = cur // the user went elsewhere meanwhile, and came back
	}
	if !ctl.canEdit(b) {
		return
	}
	next := laidOver(it.was, out.Drawing, b.drawing)
	nodes := newsBetween(b.drawing, next)
	if m := it.spot; m != nil && m.at && !m.low {
		b.standAt(&next, nodes, m)
	}
	b.ed.remember(b.drawing)
	now := ctl.now()
	b.ed.told = &news{key: "said@" + strconv.FormatInt(now.UnixNano(), 10), words: out.Say, nodes: nodes, at: now.UnixMilli()}
	stood := b.sel == it.in.Node
	ctl.put(b, tx, next, out.Say)
	if it.in.For == agentproto.FlowDrawJudge && stood {
		// The panel goes on with the node that came in the place of its own.
		for id, how := range nodes {
			if how == agentproto.FlowFitAdded && b.node(id) != nil {
				b.sel = id
			}
		}
	}
}

// standAt puts the one node that a sentence brought where the user let go of the
// wire.
func (b *board) standAt(d *agentproto.FlowDrawing, nodes map[string]string, m *kindMenu) {
	at := -1
	for i, n := range d.Nodes {
		if nodes[n.ID] != agentproto.FlowFitAdded {
			continue
		}
		if at >= 0 {
			return // several stand as they follow one another
		}
		at = i
	}
	if at < 0 {
		return
	}
	if !b.drawing.HasPlaces() {
		b.places(d)
	}
	half := float64(cardH) / 2
	if smallKind(d.Nodes[at].Kind) {
		half = float64(pillH) / 2
	}
	d.Nodes[at].X, d.Nodes[at].Y = float64(m.wx), float64(m.wy)-half
}

// newsBetween are the nodes that one drawing has and another had not, or not
// like that, each with how as in agentproto.FlowFit. Where a node stands is no
// difference.
func newsBetween(was, is agentproto.FlowDrawing) map[string]string {
	out := map[string]string{}
	for _, n := range is.Nodes {
		if before, there := was.Node(n.ID); !there {
			out[n.ID] = agentproto.FlowFitAdded
		} else if !sameNode(before, n) {
			out[n.ID] = agentproto.FlowFitChanged
		}
	}
	return out
}

// laidOver lays the change from was to got over what the canvas has by now: the
// user may have gone on while the model wrote. What both changed is as the
// sentence has it.
func laidOver(was, got, now agentproto.FlowDrawing) agentproto.FlowDrawing {
	if same(was, now) {
		return got.Clone()
	}
	out := now.Clone()
	for _, n := range got.Nodes {
		before, there := was.Node(n.ID)
		i := slices.IndexFunc(out.Nodes, func(o agentproto.FlowNode) bool { return o.ID == n.ID })
		switch {
		case !there && i < 0:
			out.Nodes = append(out.Nodes, n.Clone())
		case i >= 0 && (!there || !same(before, n)):
			x, y := out.Nodes[i].X, out.Nodes[i].Y
			if out.Nodes[i] = n.Clone(); before.X == n.X && before.Y == n.Y {
				out.Nodes[i].X, out.Nodes[i].Y = x, y
			}
		}
	}
	gone := func(id string) bool {
		_, had := was.Node(id)
		_, has := got.Node(id)
		return had && !has
	}
	out.Nodes = slices.DeleteFunc(out.Nodes, func(n agentproto.FlowNode) bool { return gone(n.ID) })
	wire := func(d agentproto.FlowDrawing, id string) (agentproto.FlowWire, bool) {
		i := slices.IndexFunc(d.Wires, func(w agentproto.FlowWire) bool { return w.ID == id })
		if i < 0 {
			return agentproto.FlowWire{}, false
		}
		return d.Wires[i], true
	}
	out.Wires = slices.DeleteFunc(out.Wires, func(w agentproto.FlowWire) bool {
		before, had := wire(was, w.ID)
		after, has := wire(got, w.ID)
		return had && (!has || before != after)
	})
	for _, w := range got.Wires {
		if before, had := wire(was, w.ID); had && before == w {
			continue
		}
		if _, taken := wire(out, w.ID); !taken {
			out.Wires = append(out.Wires, w)
		}
	}
	out.Wires = slices.DeleteFunc(out.Wires, func(w agentproto.FlowWire) bool {
		_, from := out.Node(w.From)
		_, to := out.Node(w.To)
		return !from || !to
	})
	return out
}

// keepSaid has a model make a Workflow for all work like that of a run out of
// how the run went, and gives it to then. ok is false when nothing came of it. A
// run that is over takes it too: nothing in the run changes.
func (ctl *Controller) keepSaid(b *board, tx locales.Messages, then func(out agentproto.FlowDrawn, ok bool)) {
	if b.said != nil && b.said.busy {
		return
	}
	now := &saying{at: saidKeep, in: agentproto.FlowDraw{For: agentproto.FlowDrawKeep}, busy: true}
	ctl.about(b, tx, now)
	now.in.Passed = nil
	b.said = now
	ctl.flows().Draw(ctl.models(b.home()), b.home(), now.in, func(out agentproto.FlowDrawn, err error) {
		if b.said != now {
			return // called off: nothing is kept
		}
		b.said = nil
		now.kept.back(&out)
		then(out, err == nil && out.Name != "" && len(out.Drawing.Nodes) > 0)
	})
}

// callOff has what a model still works on, or what it asked, forgotten. What the
// user wrote is theirs to change and send again.
func (b *board) callOff() {
	if it := b.said; it != nil && it.busy {
		if d := b.draft(it.at); d.text == "" {
			d.text = it.wrote
		}
	}
	b.said = nil
}

// sayAgain sends a sentence that nothing came of once more.
func (ctl *Controller) sayAgain(b *board, tx locales.Messages) {
	if was := b.said; was != nil && was.failed {
		again := saying{at: was.at, in: was.in, spot: was.spot}
		again.in.Words = was.wrote
		ctl.say(b, tx, again)
	}
}

// mend has what does not add up put right.
func (ctl *Controller) mend(b *board, tx locales.Messages) {
	ctl.say(b, tx, saying{at: saidMend, in: agentproto.FlowDraw{For: agentproto.FlowDrawMend}})
}

// mendButton has Kong put right what does not add up.
func (d *pen) mendButton(c *ui.Context, b *board, tone ui.Color) {
	if !d.ctl.canSay(b) {
		return
	}
	d.ghostWord(c, "mend", d.tx.FlowMend(), tone).Shrink(0).Disabled(b.said != nil && b.said.busy).OnClick(func() { d.ctl.mend(b, d.tx) })
}

// wordsField is a field like that of a message, formatted while it is written,
// with the button that sends it.
type wordsField struct {
	draft *draft
	hint  string
	off   bool
	// focus gives it the caret now, and auto when it is first drawn.
	focus, auto bool
	// wrote hears the words as they are written.
	wrote func(text string)
	send  func()
}

func (d *pen) wordsField(c *ui.Context, o wordsField) {
	row := ui.Row(c.Key("say")).FillWidth().MinHeight(34).Padding(3, 4, 3, 11).Radius(9).Gap(6).AlignItems(ui.End).Shrink(0).Background(d.p.Text.Alpha(.05))
	row.Children(func() {
		in := ui.TextAreaBase(c.Key("words"), &o.draft.text).Bind(&o.draft.field).Grow(1).Basis(0).MinWidth(0).Lines(1, 7).Margin(5, 0).FontSize(kit.FontBody).LineHeight(1.4).
			TextColor(d.p.Text).Placeholder(o.hint).PlaceholderColor(d.tones.Tertiary).Label(o.hint).Disabled(o.off)
		if o.auto {
			in.AutoFocus()
		}
		if !o.off {
			o.draft.typing.Space(in, &o.draft.text)
		}
		o.draft.ink.Apply(c, row, in, &o.draft.text, kit.MarkdownInkOpts{
			Theme: kit.MarkdownThemeOf(d.ctl.host, c, kit.MarkdownNotes, kit.FontBody), LineHeight: 1.4, Bleed: 5, Lines: [2]int{1, 7}, Off: o.off,
		})
		o.draft.ink.Layer(c, in)
		in.OnTextKey(func(k ui.TextKey) bool {
			switch {
			case k.Key != ui.KeyEnter:
				return o.draft.ink.Key(k)
			case k.Mods == ui.Shift || k.Mods == 0 && d.touch:
				return kit.ContinueList(k) // a finger's keyboard starts a new line
			case k.Mods != 0:
				return false
			}
			o.draft.text = k.Text()
			if o.wrote != nil {
				o.wrote(o.draft.text)
			}
			o.send()
			return true
		})
		d.sendButton(c, o.off || strings.TrimSpace(o.draft.text) == "", o.send)
		if o.focus {
			o.draft.field.Focus(c)
		}
	})
}

// sendButton sends what stands in the field before it.
func (d *pen) sendButton(c *ui.Context, off bool, send func()) {
	ink, fill := d.p.AccentOnSolid, d.p.Accent
	if off {
		ink, fill = d.tones.Tertiary, d.p.Text.Alpha(.06)
	}
	btn := ui.ButtonBase(c.Key("send")).Size(26, 26).Margin(1).Radius(13).Center().Shrink(0).KeepFocus().Label(d.tx.AgentSend()).Tooltip(d.tx.AgentSend()).Background(fill).Disabled(off)
	if btn.Pressed() || kit.TouchHover(c, btn) {
		btn.Opacity(.88)
	}
	btn.OnClick(send).Children(func() { kit.AgentSendIcon.DrawView(c, 12, ink, sfsymbols.Bold, true) })
}

// saysHere is the field in which the user says how something is to be, with what
// a model makes of it: it works, it asks, or nothing came of it.
func (d *pen) saysHere(c *ui.Context, b *board, at, hint string, in agentproto.FlowDraw) {
	it := b.saidAt(at)
	if it != nil && it.busy {
		d.saidBusy(c, b, it)
		return
	}
	dr := b.draft(at)
	if it != nil {
		d.saidBack(c, b, it, false)
		if !it.failed {
			hint = d.tx.FlowSayAnswer()
		}
	}
	d.wordsField(c, wordsField{draft: dr, hint: hint, off: b.said != nil && b.said.busy, send: func() {
		if words := strings.TrimSpace(dr.text); words != "" {
			in.Words = words
			d.ctl.say(b, d.tx, saying{at: at, in: in})
		}
	}})
}

// saidBusy stands in place of the field while a model works on what was said.
func (d *pen) saidBusy(c *ui.Context, b *board, it *saying) {
	ui.Row(c.Key("busy")).FillWidth().MinHeight(34).Padding(3, 4, 3, 11).Radius(9).Gap(8).AlignItems(ui.Center).Shrink(0).Background(d.p.Text.Alpha(.05)).Children(func() { d.saidLine(c, b, it) })
}

// saidLine says what a model works on, with the way to call it off.
func (d *pen) saidLine(c *ui.Context, b *board, it *saying) {
	kit.RenderPixelStateDot(c, 7, d.st.Running, d.st.Running.Mix(white, .3), true, d.still)
	d.line(c, d.saidWords(it), kit.FontBody, kit.WeightRegular, d.p.Text).Grow(1).Basis(0).MinWidth(0)
	d.iconButton(c, "off", crossIcon, 26, 9, d.tx.FlowSayStop(), d.tones.Secondary).OnClick(b.callOff)
}

// saidWords say what a model does now.
func (d *pen) saidWords(it *saying) string {
	switch it.in.For {
	case agentproto.FlowDrawMend:
		return d.tx.FlowMending()
	case agentproto.FlowDrawKeep:
		return d.tx.FlowKeeping()
	}
	return d.tx.FlowSaying(plainLine(it.wrote))
}

// saidBack is what the model asks before it can do it, or why nothing came of
// it. again offers to try once more, where no field has the words again.
func (d *pen) saidBack(c *ui.Context, b *board, it *saying, again bool) {
	tone := d.p.Text
	if it.failed {
		tone = d.p.Danger.Mix(d.p.Text, .35)
	}
	ui.Row(c.Key("back")).FillWidth().Gap(6).AlignItems(ui.Start).Padding(0, 0, 0, 3).Children(func() {
		d.text(c, it.back, kit.FontLabel, kit.WeightRegular, tone).LineHeight(1.45).MaxLines(6).Grow(1).Basis(0).MinWidth(0).Selectable()
		if it.failed && again {
			d.ghostWord(c, "again", d.tx.FlowSayAgain(), d.p.Text).OnClick(func() { d.ctl.sayAgain(b, d.tx) })
		}
		d.iconButton(c, "seen", crossIcon, 22, 9, d.tx.FlowNewsSeen(), d.tones.Tertiary).OnClick(b.callOff)
	})
}

// takesSaying reports whether a node of what the canvas shows takes a sentence:
// any of a Workflow, and of a run one that lies ahead of it.
func (d *pen) takesSaying(b *board, n *node) bool {
	return d.ctl.canSay(b) && (b.run == nil || n.visit == nil && n.Kind != agentproto.FlowNodeStart)
}

// panelSays is the foot of a node's panel: the answers where the run asks here,
// else the field in which the user says what is to be otherwise at the node.
func (d *pen) panelSays(c *ui.Context, b *board, n *node, side float32) {
	if d.asksHere(b, n) {
		d.panelAnswers(c, b, side)
		return
	}
	if !d.takesSaying(b, n) {
		return
	}
	d.rule(c, "says-line")
	ui.Column(c.Key("says")).FillWidth().Padding(10, side, side, side).Gap(7).Shrink(0).Children(func() {
		d.saysHere(c, b, saidNode+n.ID, d.tx.FlowSayNode(), agentproto.FlowDraw{For: agentproto.FlowDrawChange, Node: n.ID})
	})
}

// saidOver is the sentence that has no field of its own in sight: the bar over
// the canvas shows how far it is.
func (d *pen) saidOver(b *board) *saying {
	it := b.said
	if it == nil {
		return nil
	}
	kind, id, _ := strings.Cut(it.at, ":")
	switch kind + ":" {
	case saidNode, saidHolds, saidNeeded:
		if b.sel == id && (d.phone || b.rect.W >= panelW+120) {
			return nil // its panel is open and shows it
		}
	}
	if it.at == saidAll && d.phone && !b.full {
		return nil
	}
	return it
}

// saidBar is that bar: what a model works on, or what it asks, with a field for
// the answer.
func (d *pen) saidBar(c *ui.Context, b *board, it *saying, w float32) {
	if it.busy {
		d.saidLine(c, b, it)
		return
	}
	ui.Column(c.Key("said")).Width(w).Gap(8).Children(func() {
		d.saidBack(c, b, it, true)
		if it.failed {
			return
		}
		dr := b.draft(it.at)
		d.wordsField(c, wordsField{draft: dr, hint: d.tx.FlowSayAnswer(), send: func() {
			if words := strings.TrimSpace(dr.text); words != "" {
				in := it.in
				in.Words = words
				d.ctl.say(b, d.tx, saying{at: it.at, in: in, spot: it.spot})
			}
		}})
	})
}

// sayStep has a model put in what the user says is to happen where the menu of
// kinds was opened.
func (ctl *Controller) sayStep(b *board, tx locales.Messages, m *kindMenu) {
	words := strings.TrimSpace(m.text)
	if words == "" {
		return
	}
	b.menu, b.said = nil, nil
	ctl.say(b, tx, saying{at: saidStep, spot: m, in: agentproto.FlowDraw{For: agentproto.FlowDrawStep, Words: words, Node: m.from, Wire: m.wire}})
}

// placeWords are what the question where a change counts says it is: what the
// model said of it, or how the drawing differs.
func (b *board) placeWords(differs string) string {
	if b.ed.told == nil || differs == "" {
		return differs
	}
	return cmp.Or(strings.TrimRight(b.ed.told.words, ".。!！"), differs)
}
