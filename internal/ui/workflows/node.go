package workflows

import (
	"math"
	"slices"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// node draws a node where it stands, a little larger while it comes in.
func (k *ink) node(n *node) {
	sc := float32(1)
	if n.born < 1.2 && !k.d.still {
		if sc = kit.EaseSpring(n.born); sc < .03 {
			return
		}
	}
	z := k.z * sc
	cx, cy := k.x(n.x+n.w/2), k.y(n.y+n.h/2)-1.2*n.hot*k.kz
	w, h := n.w*z, n.h*z
	k.card(n, ui.Rect{X: cx - w/2, Y: cy - h/2, W: w, H: h}, z)
}

// state is what a node does in the run, or that it is at rest on the canvas
// of a Workflow.
func (b *board) state(n *node) string {
	if b.run == nil {
		if n.Off {
			return agentproto.FlowNodeOff
		}
		return stateRest
	}
	if n.state == agentproto.FlowNodeRunning && b.run.State == agentproto.FlowPaused {
		return stateHeld
	}
	return n.state
}

// card draws a node into a box.
func (k *ink) card(n *node, rect ui.Rect, z float32) {
	b, d, p := k.b, k.d, k.p
	x, y, w, h := rect.X, rect.Y, rect.W, rect.H
	state := b.state(n)
	small := n.small()
	rad := 16 * z
	if small {
		rad = h / 2
	}
	off := state == agentproto.FlowNodeOff || state == agentproto.FlowNodePassed
	dim := state == agentproto.FlowNodeTodo
	bg := d.p.SurfaceRaised
	switch {
	case dim:
		bg = bg.Mix(k.ground, .62)
	case state == agentproto.FlowNodeStale:
		bg = bg.Mix(k.ground, .42) // its result is old
	case off:
		bg = bg.Mix(k.ground, .72)
	}
	if !dim && !off {
		p.Shadow(rect, rad, 0, (1+1.5*n.hot)*z, (3+4*n.hot)*z, 0, ui.RGBA(15, 18, 30, .05+.02*n.hot))
		p.Shadow(rect, rad, 0, (5+3*n.hot)*z, (16+8*n.hot)*z, 0, ui.RGBA(15, 18, 30, .045+.025*n.hot))
	}
	glow := ui.Color{}
	switch {
	case state == agentproto.FlowNodeRunning:
		glow = d.st.Running
	case state == agentproto.FlowNodeAsking:
		glow = k.amber
	case state == agentproto.FlowNodeFailed && n.flash > .05:
		glow = d.p.Danger.Alpha(n.flash)
	}
	if glow.A > 0 {
		beat := k.beat()
		p.Stroke(ui.Rect{X: x - 3, Y: y - 3, W: w + 6, H: h + 6}, glow.Alpha(.10+.10*beat), rad+3, 3+1.5*beat)
	}
	fresh := b.news.how(n.ID) != "" && (dim || state == stateRest)
	if fresh {
		bg = d.p.SurfaceRaised
	}
	p.Fill(rect, bg, rad)
	switch {
	case n.picked > .01 || (b.drag.mode == "wire" && b.drag.snap == n.ID):
		// The ink of the text: every colour says something of the run. A node
		// a pulled wire would go into is ringed the same way, in the colour
		// of a way back where the wire would be one.
		ring, on := d.p.Text, n.picked
		if b.drag.mode == "wire" && b.drag.snap == n.ID {
			if on = 1; b.drag.back {
				ring = k.amber
			}
		}
		p.Stroke(ui.Rect{X: x - 3.5, Y: y - 3.5, W: w + 7, H: h + 7}, ring.Alpha(.10*on), rad+3.5, 3)
		p.Stroke(rect, ring.Alpha(.82*on), rad, 1.5)
	case state == agentproto.FlowNodeRunning && !d.still:
		// A light goes round the edge of what works.
		edge := roundRect(x+.6, y+.6, w-1.2, h-1.2, rad)
		p.StrokePath(edge, 1.2, glow.Alpha(.30))
		clear := glow.Alpha(0)
		p.StrokePathConicGradient(edge, 2, ui.ConicGradient{Angle: float32(math.Mod(float64(b.clock*170), 360)),
			Stops: []ui.GradientStop{{Color: clear, At: 0}, {Color: clear, At: .5}, {Color: glow, At: .97}, {Color: glow.Mix(white, .5), At: 1}}})
	case glow.A > 0:
		p.Stroke(rect, glow.Alpha(.9), rad, 1.5)
	case state == stateHeld:
		p.Stroke(rect, d.p.Text.Alpha(.34), rad, 1.5)
	case off:
		p.StrokeDashed(rect, d.p.Text.Alpha(.24), rad, 1)
	case fresh:
		// What an agent changed last, until the user has seen it.
		p.Stroke(ui.Rect{X: x - 3.5, Y: y - 3.5, W: w + 7, H: h + 7}, d.p.Accent.Alpha(.14), rad+3.5, 3)
		p.Stroke(rect, d.p.Accent.Alpha(.85), rad, 1.5)
	default:
		p.Stroke(rect, d.p.Text.Alpha(.09).Mix(d.p.Text.Alpha(.26), n.hot), rad, .75)
	}
	if small {
		k.smallFace(n, rect, z, state)
	} else {
		k.face(n, rect, z, state)
	}
	k.exits(n, rect, z)
	if len(b.marksOf(n.ID)) > 0 {
		k.flag(rect, z)
	}
}

// smallFace is the face of a beginning, an end, or a place where ways meet.
func (k *ink) smallFace(n *node, rect ui.Rect, z float32, state string) {
	b, d := k.b, k.d
	x, y, w, h := rect.X, rect.Y, rect.W, rect.H
	cy := y + h/2
	tone := d.p.Text
	if state == agentproto.FlowNodeTodo || state == agentproto.FlowNodeStale {
		tone = d.tones.Tertiary
	}
	size := kit.FontLabel * z
	named := size >= 8.5
	name := say(d.tx, n.Name)
	if state == agentproto.FlowNodeDone {
		k.p.Stroke(rect, d.p.Success.Alpha(.75), h/2, 1.5)
	}
	if n.Kind == agentproto.FlowNodeJoin {
		// A dot for every way that comes in: it fills as that way arrives.
		ways := b.graph.In(n.ID)
		dx := x + 15*z
		if !named {
			dx = x + w/2 - float32(len(ways)-1)*11*z/2
		}
		for _, in := range ways {
			if b.graph.Back(in.ID) {
				continue
			}
			if b.cameIn(n, in) {
				k.disc(dx, cy, 3.6*z, d.p.Success)
			} else {
				k.ring(dx, cy, 3.1*z, 1.3*z, tone.Alpha(.42))
			}
			dx += 11 * z
		}
		if named {
			k.text(dx+1*z, cy-size*.66, name, size, kit.WeightMedium, tone)
		}
		return
	}
	ic := playIcon
	if n.Kind == agentproto.FlowNodeEnd {
		ic = doneIcon
	}
	if !named {
		k.icon(ic, x+w/2, cy, 15*z, tone)
		return
	}
	k.icon(ic, x+20*z, cy, 13*z, tone)
	k.text(x+33*z, cy-size*.66, name, size, kit.WeightMedium, tone)
}

// whose follows a node to the one whose session does it, and from there on,
// until found is content with one. Two nodes can name each other.
func (b *board) whose(n *node, found func(*node) string) string {
	for range b.nodes {
		if got := found(n); got != "" || n.Who == nil {
			return got
		}
		if n = b.node(n.Who.Same); n == nil {
			break
		}
	}
	return ""
}

// engineOf is the agent that does a node: the one its session runs on, the one
// it names, or the run's.
func (b *board) engineOf(n *node) string {
	if got := b.whose(n, func(n *node) string {
		if n.visit != nil && n.visit.Agent != "" {
			return n.visit.Agent
		}
		if n.Who != nil {
			return n.Who.Agent
		}
		return ""
	}); got != "" {
		return got
	}
	if b.run != nil {
		return b.run.Who.Agent
	}
	return ""
}

// avatar draws who does a node: the agent's own mark, the user's picture,
// Kong's terminal, or the mark of what Kong does there itself.
func (k *ink) avatar(n *node, cx, cy, r, a float32) {
	d := k.d
	plain := func(ic kit.IconRef) {
		k.disc(cx, cy, r, d.p.Text.Alpha(.07*a))
		k.icon(ic, cx, cy, r*1.06, d.tones.Secondary.Alpha(a))
	}
	switch n.Kind {
	case agentproto.FlowNodeAsk:
		k.user(cx, cy, r, a)
	case agentproto.FlowNodeCheck:
		k.disc(cx, cy, r, d.p.Text.Alpha(.86*a))
		k.icon(kit.TerminalIcon, cx, cy, r*1.06, d.p.SurfaceRaised.Alpha(a))
	case agentproto.FlowNodeWait:
		plain(clockIcon)
	case agentproto.FlowNodeBranch:
		plain(branchIcon)
	case agentproto.FlowNodeEach:
		plain(eachIcon)
	case agentproto.FlowNodeFlow:
		plain(kit.WorkflowIcon)
	case agentproto.FlowNodeScript:
		// A node of the user's own kind shows the mark of its kind.
		kind, _ := d.ctl.kindOf(k.b.kept(d), n.Own)
		plain(markIcon(kind.Mark))
	default:
		engine := k.b.engineOf(n)
		if engine == "" {
			plain(kit.MobileBotsIcon)
			return
		}
		col := kit.EngineBrandColor(engine, d.th.Dark, d.side.Meta, true, false)
		k.disc(cx, cy, r, col.Alpha(.14*a))
		k.icon(kit.EngineBrandIcon(engine), cx, cy, r*1.18, col.Alpha(a))
	}
}

// user draws the user: their picture, or the mark of a person.
func (k *ink) user(cx, cy, r, a float32) {
	d, p := k.d, k.p
	if k.b.picture != nil {
		box := ui.Rect{X: cx - r, Y: cy - r, W: 2 * r, H: 2 * r}
		p.Clip(box, r, func() { p.Image(k.b.picture, box, ui.Cover) })
		if a < 1 {
			k.disc(cx, cy, r, d.p.SurfaceRaised.Alpha((1-a)*.7))
		}
		k.ring(cx, cy, r, .75, d.p.Text.Alpha(.12))
		return
	}
	k.disc(cx, cy, r, d.p.Text.Alpha(.08*a))
	k.icon(kit.PersonIcon, cx, cy, r*1.1, d.tones.Secondary.Alpha(a))
}

// chips are the small words at the right of a node's top. Each moves the edge
// the next one starts from.
type chips struct {
	k           *ink
	right, y, z float32
	a           float32
}

// wide is the room a word without an icon takes, with the gap beside it.
func (c *chips) wide(word string) float32 {
	return c.k.width(word, kit.FontMicro*c.z, kit.WeightMedium) + 20*c.z
}

// chip draws a word with its icon before it, or the icon alone without one.
func (c *chips) chip(ic kit.IconRef, word string, col ui.Color) {
	k, z := c.k, c.z
	size := kit.FontMicro * z
	cw := k.width(word, size, kit.WeightMedium) + 14*z
	switch {
	case word == "":
		cw = 22 * z
	case ic.SVG != nil:
		cw += 13 * z
	}
	box := ui.Rect{X: c.right - cw, Y: c.y, W: cw, H: 19 * z}
	k.p.Fill(box, col.Alpha(.13*c.a), 9.5*z)
	if word == "" {
		k.icon(ic, box.X+cw/2, box.Y+9.5*z, 10.5*z, col.Mix(k.d.p.Text, .25).Alpha(c.a))
		c.right = box.X - 6*z
		return
	}
	tx := box.X + 7*z
	if ic.SVG != nil {
		k.icon(ic, tx+5*z, box.Y+9.5*z, 10.5*z, col.Mix(k.d.p.Text, .25).Alpha(c.a))
		tx += 13 * z
	}
	k.text(tx, box.Y+9.5*z-size*.66, word, size, kit.WeightMedium, col.Mix(k.d.p.Text, .3).Alpha(c.a))
	c.right = box.X - 6*z
}

// face is the face of a node that does something: who at the top, and under
// it a strip with what it does, what it is doing, or what came of it.
func (k *ink) face(n *node, rect ui.Rect, z float32, state string) {
	b, d := k.b, k.d
	x, y, w, h := rect.X, rect.Y, rect.W, rect.H
	dim := float32(1)
	switch state {
	case agentproto.FlowNodeTodo:
		dim = .48
	case agentproto.FlowNodeStale:
		dim = .66
	case agentproto.FlowNodeOff, agentproto.FlowNodePassed:
		dim = .5
	}
	near, far := 1-b.far, b.far
	title, sub := d.p.Text.Alpha(dim), d.tones.Tertiary.Alpha(dim)

	// Who.
	ar := 17 * z * (1 + .12*b.far + .10*n.flash)
	ax, ay := x+29*z, mix(y+29*z, y+h/2, b.far)
	k.avatar(n, ax, ay, ar, dim)
	k.badge(n, state, ax, ay, ar, z, near)
	name := say(d.tx, n.Name)
	if far > .02 {
		size := max(kit.FontMicro, min(kit.FontLabel, kit.FontLabel*z*2.2))
		k.text(ax+ar+8*z, y+h/2-size*.66, k.fit(name, size, kit.WeightMedium, "", w-(ax-x)-ar-14*z), size, kit.WeightMedium, title.Alpha(far))
	}
	if near < .02 {
		return
	}

	// What stands at the right of the top: how long it has worked, or a word
	// about it.
	c := &chips{k: k, right: x + w - 13*z, y: y + 11*z, z: z, a: near}
	visit := n.visit
	nameSize, whoSize := kit.FontReading*z, kit.FontCaption*z
	// fits says whether the name still reads with this much taken from its room.
	fits := func(taken float32) bool {
		return c.right-taken-(x+56*z) >= min(k.width(name, nameSize, kit.WeightStrong), 84*z)
	}
	// Two words would leave no room for the name of the node: beside what is
	// new about it, that it asks is said by the lock alone.
	news, asks := b.news.word(d.tx, n.ID), d.tx.FlowChipAsksFirst()
	if news != "" {
		asks = ""
	}
	switch {
	case state == agentproto.FlowNodeOff:
		c.chip(kit.IconRef{}, d.tx.FlowChipOff(), d.tones.Secondary)
	case state == agentproto.FlowNodePassed:
		c.chip(kit.IconRef{}, d.tx.FlowChipSkipped(), d.tones.Secondary)
	case state == agentproto.FlowNodeRunning && visit != nil:
		word := d.took(d.now.UnixMilli() - visit.EnteredMs)
		size := kit.FontCaption * z
		tw := k.width(word, size, kit.WeightMedium)
		if news != "" && !fits(tw+8*z+c.wide(news)) {
			break // what is new about it goes before how long it has worked
		}
		k.text(c.right-tw, y+20.5*z-size*.66, word, size, kit.WeightMedium, d.st.Running.Mix(d.p.Text, .2).Alpha(near))
		c.right -= tw + 8*z
	case state == agentproto.FlowNodeStale:
		c.chip(kit.IconRef{}, d.tx.FlowChipStale(), d.tones.Secondary)
	case state == agentproto.FlowNodeKept:
		c.chip(lockIcon, d.tx.FlowChipKept(), k.amber)
	case n.Reaches && (state == stateRest || state == agentproto.FlowNodeTodo || state == agentproto.FlowNodeAsking):
		c.chip(lockIcon, asks, k.amber)
	}
	active := state == agentproto.FlowNodeRunning || state == agentproto.FlowNodeAsking || state == agentproto.FlowNodeIdle
	switch {
	case visit != nil && visit.Fresh && active:
		c.chip(kit.IconRef{}, d.tx.FlowChipFresh(), d.st.Running)
	case n.round > 1 && b.run != nil && !slices.Contains([]string{agentproto.FlowNodeTodo, agentproto.FlowNodeStale, agentproto.FlowNodeKept, agentproto.FlowNodePassed, agentproto.FlowNodeOff}, state):
		// Of a node that did no work this time the round says nothing, and its
		// word would leave no room for the name.
		if word := d.tx.FlowChipRound(n.round); news == "" && fits(c.wide(word)) {
			c.chip(kit.IconRef{}, word, k.amber)
		}
	}
	if news != "" {
		c.chip(kit.IconRef{}, news, d.p.Accent)
	}
	k.text(x+56*z, y+10*z, k.fit(name, nameSize, kit.WeightStrong, "", c.right-(x+56*z)), nameSize, kit.WeightStrong, title.Alpha(near))
	if len(n.hive()) > 0 {
		k.hiveLine(n, faceLine{x: x + 56*z, y: y + 31*z, room: w - 68*z, size: whoSize, color: sub.Alpha(near)}, z, near*dim)
	} else {
		k.text(x+56*z, y+31*z, k.fit(b.who(n, d), whoSize, kit.WeightRegular, "", w-68*z), whoSize, kit.WeightRegular, sub.Alpha(near))
	}

	strip := ui.Rect{X: x + 6*z, Y: y + headH*z, W: w - 12*z, H: h - (headH+6)*z}
	if strip.H >= 4 {
		k.strip(n, rect, strip, z, state, near, dim)
	}
}

// badge is the small mark on the corner of who does a node: what came of it.
func (k *ink) badge(n *node, state string, ax, ay, ar, z, near float32) {
	d := k.d
	bx, by := ax+ar*.74, ay+ar*.74
	solid := func(col ui.Color) {
		k.disc(bx, by, 9.2*z, d.p.SurfaceRaised)
		k.disc(bx, by, 7.2*z, col)
	}
	switch state {
	case agentproto.FlowNodeRunning:
		k.spinner(ax, ay, ar+3.4*z, 2*z, d.st.Running)
	case agentproto.FlowNodeAsking:
		beat := k.beat()
		k.ring(ax, ay, ar+(4.5+2.5*beat)*z, 3*z, k.amber.Alpha(.20*(1-beat*.6)))
		k.ring(ax, ay, ar+3.4*z, 2*z, k.amber)
	case agentproto.FlowNodeIdle:
		k.disc(bx, by, 9.2*z, d.p.SurfaceRaised)
		k.icon(clockIcon, bx, by, 13*z, d.tones.Secondary)
	case stateHeld:
		k.disc(bx, by, 9.2*z, d.p.SurfaceRaised)
		k.icon(pauseIcon, bx, by, 11.5*z, d.tones.Secondary)
	case agentproto.FlowNodeDone, agentproto.FlowNodeKept:
		solid(d.p.Success)
		k.tick(bx, by, 3.5*z, 1.6*z, white)
	case agentproto.FlowNodeStale:
		// Through once, and to be looked at again.
		k.disc(bx, by, 9.2*z, d.p.SurfaceRaised)
		k.ring(bx, by, 6.8*z, 1.3*z, d.tones.Tertiary)
		k.icon(againIcon, bx, by, 8.6*z, d.tones.Tertiary)
	case agentproto.FlowNodeFailed:
		solid(k.amber)
		k.icon(backIcon, bx, by, 9.5*z, white)
	default:
		if n.Kind == agentproto.FlowNodeReview && near > .5 {
			k.disc(bx, by, 8.6*z, d.p.SurfaceRaised)
			k.ring(bx, by, 8.2*z, .75, d.p.Text.Alpha(.14))
			k.icon(eyeIcon, bx, by, 10.5*z, d.tones.Secondary)
		}
	}
}

// who is the line under a node's name: who does it, and how.
func (b *board) who(n *node, d *pen) string {
	tx := d.tx
	switch n.Kind {
	case agentproto.FlowNodeAgent, agentproto.FlowNodeReview:
		hive := len(n.hive())
		if n.Who != nil && n.Who.Same != "" && hive == 0 {
			if same := b.node(n.Who.Same); same != nil {
				return tx.FlowWhoSame(say(tx, same.Name))
			}
		}
		agent := kit.EngineName(b.engineOf(n))
		if b.engineOf(n) == "" {
			agent = tx.FlowWhoRunAgent()
		}
		at := b.placeWord(d, b.worksOn(n))
		switch {
		case n.Kind == agentproto.FlowNodeReview && at != "":
			return withPlace(agent, at) // another computer is another chat too
		case n.Kind == agentproto.FlowNodeReview:
			return tx.FlowWhoReview(agent)
		case hive > 0:
			return tx.FlowWhoLeads(agent, hive+1)
		}
		return withPlace(agent, at)
	case agentproto.FlowNodeCheck:
		return tx.FlowWhoKong()
	case agentproto.FlowNodeAsk:
		return tx.FlowWhoYou()
	case agentproto.FlowNodeWait:
		return tx.FlowWhoWait()
	case agentproto.FlowNodeBranch:
		return tx.FlowWhoBranch()
	case agentproto.FlowNodeEach:
		return tx.FlowWhoEach()
	case agentproto.FlowNodeFlow:
		return tx.FlowWhoFlow()
	case agentproto.FlowNodeScript:
		// A node of the user's own kind says which, unless its name does.
		if kind, ok := d.ctl.kindOf(b.kept(d), n.Own); ok && kind.Name != n.Name {
			return kind.Name
		}
		return tx.FlowWhoScript()
	}
	return ""
}

// does says in a line what a node does, and whether that line is a command.
func (b *board) does(n *node, d *pen) (line string, mono bool) {
	switch n.Kind {
	case agentproto.FlowNodeCheck, agentproto.FlowNodeWait:
		if len(n.Holds) > 0 {
			c := n.Holds[0]
			return condWords(d.tx, c), bareCommand(d.tx, c)
		}
	case agentproto.FlowNodeBranch, agentproto.FlowNodeEach:
		if n.Rule != nil && (n.Rule.Words != "" || n.Rule.Rule != "") {
			return condWords(d.tx, *n.Rule), false
		}
	case agentproto.FlowNodeFlow:
		if e, ok := d.ctl.flows().Template(b.kept(d), n.Template); ok {
			return say(d.tx, e.Name), false
		}
		return "", false
	case agentproto.FlowNodeScript:
		if kind, ok := d.ctl.kindOf(b.kept(d), n.Own); ok && kind.About != "" {
			return firstLine(kind.About), false
		}
		if n.Script != nil && n.Script.Words != "" {
			return firstLine(n.Script.Words), false
		}
	}
	return firstLine(say(d.tx, n.Work)), false
}

// exits are the ways out of a node other than straight on: each hangs on the
// node's edge as a small tag that says why the work goes that way.
func (k *ink) exits(n *node, rect ui.Rect, z float32) {
	b, d, p := k.b, k.d, k.p
	if b.far > .6 || n.born < 1 {
		return
	}
	a := 1 - b.far/.6
	asked := b.answers(n)
	for _, w := range b.wires {
		if w.From != n.ID || !w.back || w.label == "" {
			continue
		}
		if slices.ContainsFunc(asked, func(a answer) bool { return a.exit == w.Exit }) {
			continue // the button above it says the same now
		}
		at := b.exitAt(w)
		py := rect.Y + rect.H
		if w.up {
			py = rect.Y
		}
		px := rect.X + (at.X-n.x)*z
		label := w.label
		// Several tags side by side keep their width: which reason was taken
		// shows in how they are drawn.
		many := !w.up && b.tagsDown(n) > 1
		if b.run != nil && w.times > 0 && !many {
			label = d.tx.FlowTagTimes(label, w.times)
		}
		size := kit.FontMicro * z
		tw := k.width(label, size, kit.WeightMedium)
		pw, ph := tw+27*z, 19*z
		pill := ui.Rect{X: px - pw/2, Y: py - ph/2, W: pw, H: ph}
		fill, edge, word := d.p.SurfaceRaised, k.amber.Alpha(.6), k.amber.Mix(d.p.Text, .38)
		switch {
		case w.trip >= 0 || b.aims(w):
			fill, edge, word = k.amber, k.amber, white
		case b.run != nil && w.times == 0:
			edge, word = k.amber.Alpha(.3), word.Alpha(.55)
		case b.run != nil && many:
			fill, edge = k.amber.Mix(d.p.SurfaceRaised, .80), k.amber
		}
		p.Fill(pill, fill.Alpha(a), ph/2)
		p.Stroke(pill, edge.Alpha(a), ph/2, 1)
		k.icon(backIcon, pill.X+11.5*z, py, 10*z, word.Alpha(a))
		k.text(pill.X+19*z, py-size*.66, label, size, kit.WeightMedium, word.Alpha(a))
	}
}
