package workflows

import (
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
)

// Who does a node (docs/specs/workflows.md 3.3): the agent of the run, an
// agent of its own, or the chat of a node before it, and with more agents
// beside that one a hive that it leads. The panel has a line for each of them,
// and the card of a line has what can be changed about it.

// agentDraft is an agent of a node while the user picks it: the picker
// writes into now, and what is there once the picker is closed counts.
type agentDraft struct {
	shown, now agentproto.FlowAgent
	picker     kit.ModelPickerUI
	keep       func(agentproto.FlowAgent)
	seen       uint64
}

// leave keeps what the user picked, where that is another agent.
func (a *agentDraft) leave() {
	if a.now != a.shown {
		a.shown = a.now
		a.keep(a.now)
	}
}

// leaveAgents keeps what was picked for agents that are no longer drawn.
func (ctl *Controller) leaveAgents() {
	for key, a := range ctl.agents {
		if a.seen+1 < ctl.frame {
			delete(ctl.agents, key)
			a.leave()
		}
	}
}

// agentField draws the field that picks the model of an agent and its
// effort.
func (d *pen) agentField(c *ui.Context, key, server string, shown agentproto.FlowAgent, keep func(agentproto.FlowAgent)) {
	ctl := d.ctl
	a := ctl.agents[key]
	if a == nil {
		a = &agentDraft{shown: shown, now: shown}
		ctl.agents[key] = a
	}
	a.seen, a.keep = ctl.frame, keep
	if !a.picker.Open {
		a.leave()
		a.shown, a.now = shown, shown
	}
	kit.RenderWhoPart(c, "model", func() {
		ctl.host.RenderAgentFields(c, d.p, kit.ModelRuntimeFieldsOpts{
			Key: "flow-" + key, ServerID: server, Engine: &a.now.Agent, Model: &a.now.Model, Effort: &a.now.Effort, ServiceTier: &a.now.ServiceTier, Picker: &a.picker,
		})
	})
}

// mate is one of the agents that do a node together: they have names and
// characters of their own, the same ones in the drawing, in every run of it,
// and in the hive that does the node.
type mate struct {
	name  string
	look  agentproto.BotAvatar
	agent agentproto.FlowAgent
}

// teamOf are the agents that do a node together, the one that leads first. It
// is empty where one agent does it alone.
func teamOf(n agentproto.FlowNode) []mate {
	if n.Kind != agentproto.FlowNodeAgent {
		return nil
	}
	names := n.Who.Team(n.ID)
	out := make([]mate, len(names))
	for i, look := range kit.HiveLooks(n.ID, names) {
		out[i] = mate{name: names[i], look: look, agent: n.Who.FlowAgent}
		if i > 0 {
			out[i].agent = n.Who.Hive[i-1]
		}
	}
	return out
}

// face is the picture of a mate where it stands in a list.
func (m mate) face(node string) kit.WhoLook {
	return kit.WhoLook{Face: &kit.BotFace{BotAvatar: m.look, ID: node + m.name, Still: true}}
}

// setWho changes who does a node. One that names nobody is done by the agent
// of the run.
func (d *pen) setWho(b *board, id string, fn func(w *agentproto.FlowWorker)) {
	d.ctl.setNode(b, d.tx, id, changedWho, func(n *agentproto.FlowNode) {
		var w agentproto.FlowWorker
		if n.Who != nil {
			w = *n.Who
		}
		fn(&w)
		n.Who = &w
		if w.FlowAgent == (agentproto.FlowAgent{}) && w.Same == "" && len(w.Others) == 0 && len(w.Hive) == 0 {
			n.Who = nil
		}
	})
}

// formWho is who does the node: a line for each agent, and a way to have one
// more.
func (d *pen) formWho(c *ui.Context, b *board, n *node) {
	if n.Kind != agentproto.FlowNodeAgent && n.Kind != agentproto.FlowNodeReview {
		return
	}
	d.part(c, "who", d.tx.FlowPanelWho(), func() {
		ui.Column(c.Key("team")).FillWidth().Gap(2).Margin(-2, 0, 0, 0).Children(func() {
			d.leadLine(c, b, n)
			for i := 1; i < len(n.team); i++ {
				d.mateLine(c, b, n, i)
			}
			if n.Kind == agentproto.FlowNodeAgent {
				d.moreLine(c, b, n)
			}
		})
	})
}

// whoBleed is how far the line of an agent reaches out beside the words around
// it, so that its picture stands under them.
const whoBleed = float32(8)

// leadLine is the agent that does the node, or that leads those that do.
func (d *pen) leadLine(c *ui.Context, b *board, n *node) {
	id, tx := n.ID, d.tx
	who := agentproto.FlowWorker{}
	if n.Who != nil {
		who = *n.Who
	}
	server := d.ctl.serverOf(who.Computer, b.home())
	d.askAgents(b, id, server)
	line := kit.WhoLine{
		Key: "lead", Palette: d.p, Bleed: whoBleed,
		Look: kit.WhoLook{Agent: b.engineOf(n)}, Name: b.agentName(d, n), Runs: kit.JoinWords(b.placeWord(d, who.Computer), d.modelWords(b, who.FlowAgent)),
	}
	about := tx.FlowWhoAboutAlone()
	if len(n.team) > 0 {
		lead := n.team[0]
		line.Key, line.Look, line.Name, line.Tag, line.Runs = "mate-"+lead.name, lead.face(id), lead.name, tx.RoomLeadTag(), b.leadRuns(d, n)
		about = tx.FlowWhoAboutLead()
	}
	_, away := d.onWord(who.Computer)
	line.Troubled = away
	line.Card = &kit.WhoCard{Key: "flow-" + id, Surface: d.surf, Build: func(func()) {
		kit.RenderWhoHead(c, d.p, line.Look, line.Name, about)
		kit.RenderWhoPicks(c, d.p, tx.RoomStartAgent(), whoPicks(d.whoItems(b, id)))
		if b.node(who.Same) != nil {
			return // that chat has its agent, and its computer
		}
		if who.Agent != "" {
			d.agentField(c, "who:"+id, server, who.FlowAgent, func(a agentproto.FlowAgent) {
				d.setWho(b, id, func(w *agentproto.FlowWorker) { w.FlowAgent = a })
			})
		}
		d.onField(c, who.Computer, func(on string) {
			d.setWho(b, id, func(w *agentproto.FlowWorker) {
				w.Computer = on
				w.FlowAgent = d.ctl.agentOn(w.FlowAgent, d.ctl.serverOf(on, b.home()))
			})
		})
	}}
	line.Render(c)
}

// mateLine is the i'th of the team, that works with the one that leads.
func (d *pen) mateLine(c *ui.Context, b *board, n *node, i int) {
	id, m, tx := n.ID, n.team[i], d.tx
	at := d.ctl.serverOf(m.agent.Computer, b.home())
	d.askAgents(b, id, at)
	// change finds the mate by its name: others may have come and gone since
	// the line was drawn.
	change := func(fn func(w *agentproto.FlowWorker, i int)) {
		d.setWho(b, id, func(w *agentproto.FlowWorker) {
			if i := slices.Index(w.Team(id), m.name); i > 0 {
				fn(w, i-1)
			}
		})
	}
	set := func(a agentproto.FlowAgent) {
		change(func(w *agentproto.FlowWorker, i int) {
			w.Hive = slices.Clone(w.Hive)
			w.Hive[i] = a
		})
	}
	drop := func() { change(func(w *agentproto.FlowWorker, i int) { w.Leave(id, i) }) }
	_, away := d.onWord(m.agent.Computer)
	kit.WhoLine{
		Key: "mate-" + m.name, Palette: d.p, Bleed: whoBleed, Look: m.face(id), Name: m.name, Runs: b.mateRuns(d, n, m), Troubled: away,
		Out: &kit.WhoOut{Label: tx.RoomStartLeaveFmt(m.name), Run: drop},
		Card: &kit.WhoCard{Key: "flow-" + id + "-" + m.name, Surface: d.surf, Build: func(shut func()) {
			kit.RenderWhoHead(c, d.p, m.face(id), m.name, tx.FlowWhoAboutMate())
			kit.RenderWhoPicks(c, d.p, tx.RoomStartAgent(), whoPicks(d.mateItems(b, n, m.agent, set)))
			if realAgent(m.agent) {
				d.agentField(c, "mate:"+id+":"+m.name, at, m.agent, set)
			}
			d.onField(c, m.agent.Computer, func(on string) {
				a := m.agent
				a.Computer = on
				set(d.ctl.agentOn(a, d.ctl.serverOf(on, b.home())))
			})
			if n.Who.Same == "" {
				kit.WhoAct{Key: "leads", Label: tx.RoomStartLeadsFmt(m.name), Run: func() {
					shut()
					change(func(w *agentproto.FlowWorker, i int) { w.Lead(id, i) })
				}}.Render(c, d.p)
			}
			kit.WhoAct{Key: "leave", Label: tx.RoomStartLeaveFmt(m.name), Danger: true, Run: func() {
				shut()
				drop()
			}}.Render(c, d.p)
		}},
	}.Render(c)
}

// realAgent reports whether an agent is named itself, and not as the one of
// the run or as another of the one that leads.
func realAgent(a agentproto.FlowAgent) bool {
	return a.Agent != "" && a.Agent != agentproto.FlowRunAgent
}

// moreLine brings one more agent in.
func (d *pen) moreLine(c *ui.Context, b *board, n *node) {
	id, tx := n.ID, d.tx
	more := kit.WhoAdd{Key: "more", Label: tx.FlowWhoHiveAdd(), Palette: d.p, Bleed: whoBleed}
	if len(n.team) > 0 {
		more.Label = tx.FlowWhoHiveMore()
	}
	more.Card = &kit.WhoCard{Key: "flow-more-" + id, Surface: d.surf, Build: func(shut func()) {
		kit.RenderWhoHint(c, d.p, tx.RoomStartAddHint())
		add := func(key string, icon kit.IconRef, label string, a agentproto.FlowAgent) {
			kit.WhoAct{Key: key, Icon: icon, Label: label, Run: func() {
				shut()
				d.setWho(b, id, func(w *agentproto.FlowWorker) { w.Join(id, a) })
			}}.Render(c, d.p)
		}
		add("add-same", kit.MobileBotsIcon, tx.FlowWhoHiveSame(), agentproto.FlowAgent{})
		for _, engine := range d.ctl.host.Agents(b.home()) {
			add("add-"+engine, kit.EngineBrandIcon(engine), kit.EngineName(engine), agentproto.FlowAgent{Agent: engine})
		}
		for _, dev := range d.ctl.host.Devices() {
			if dev.ID != "" && dev.ServerID != b.home() {
				d.askAgents(b, id, dev.ServerID)
				add("add-on-"+dev.ServerID, kit.WSDeviceIcon, tx.RoomOnComputerFmt(dev.Label), d.ctl.agentOn(agentproto.FlowAgent{Agent: b.engineOf(n), Computer: dev.ID}, dev.ServerID))
			}
		}
	}}
	more.Render(c)
}

// whoItems are the agents a node can be done by: the one of the run, those
// the computer it works on has, and the chat of an Agent node before it.
func (d *pen) whoItems(b *board, id string) []menuItem {
	n := b.node(id)
	if n == nil {
		return nil
	}
	who := agentproto.FlowWorker{}
	if n.Who != nil {
		who = *n.Who
	}
	set := func(agent agentproto.FlowAgent, same string) func() {
		if same == "" {
			agent.Computer = who.Computer // where it works is picked by itself
		}
		return func() {
			if who.Same != same || who.Agent != agent.Agent {
				d.setWho(b, id, func(w *agentproto.FlowWorker) { w.FlowAgent, w.Same, w.Others = agent, same, nil })
			}
		}
	}
	items := []menuItem{{label: d.tx.FlowWhoRunAgent(), on: who.Agent == "" && who.Same == "", run: set(agentproto.FlowAgent{}, "")}}
	for _, engine := range d.ctl.host.Agents(d.ctl.serverOf(who.Computer, b.home())) {
		items = append(items, menuItem{label: kit.EngineName(engine), on: who.Agent == engine && who.Same == "", run: set(agentproto.FlowAgent{Agent: engine}, "")})
	}
	if n.Kind != agentproto.FlowNodeAgent {
		return items // a judge is another session than the one it judges
	}
	behind := b.graph.Behind(id)
	for _, o := range b.inOrder() {
		if o.Kind == agentproto.FlowNodeAgent && behind[o.ID] {
			items = append(items, menuItem{label: d.tx.FlowWhoSame(say(d.tx, o.Name)), on: who.Same == o.ID, run: set(agentproto.FlowAgent{}, o.ID)})
		}
	}
	return items
}

// mateItems are the agents one of the team can be: another of the one that
// leads, the one of the run where that does not lead, and those its computer
// has.
func (d *pen) mateItems(b *board, n *node, now agentproto.FlowAgent, set func(agentproto.FlowAgent)) []menuItem {
	item := func(label, agent string) menuItem {
		return menuItem{label: label, on: now.Agent == agent, run: func() { set(agentproto.FlowAgent{Agent: agent, Computer: now.Computer}) }}
	}
	items := []menuItem{item(d.tx.FlowWhoHiveAlso(), "")}
	if n.Who.Agent != "" || n.Who.Same != "" {
		items = append(items, item(d.tx.FlowWhoRunAgent(), agentproto.FlowRunAgent))
	}
	for _, engine := range d.ctl.host.Agents(d.ctl.serverOf(now.Computer, b.home())) {
		items = append(items, item(kit.EngineName(engine), engine))
	}
	return items
}

// whoPicks are the lines of a menu as short choices in a card.
func whoPicks(items []menuItem) []kit.WhoPick {
	out := make([]kit.WhoPick, len(items))
	for i, it := range items {
		out[i] = kit.WhoPick{Key: strconv.Itoa(i) + it.label, Label: it.label, On: it.on, Off: it.off, Run: it.run}
	}
	return out
}

// agentName names the agent that does a node, or that leads it.
func (b *board) agentName(d *pen, n *node) string {
	if n.Who != nil {
		if same := b.node(n.Who.Same); same != nil {
			return d.tx.FlowWhoSame(say(d.tx, same.Name))
		}
	}
	if engine := b.engineOf(n); engine != "" {
		return kit.EngineName(engine)
	}
	return d.tx.FlowWhoRunAgent()
}

// modelWords are the model and the effort of an agent that is named itself,
// and in a run those of the run's.
func (d *pen) modelWords(b *board, a agentproto.FlowAgent) string {
	if !realAgent(a) {
		if b.run == nil {
			return ""
		}
		at := a.Computer
		if a = b.run.Who; at != "" {
			a.Computer = at
		}
	}
	return d.ctl.host.ModelWords(d.ctl.serverOf(a.Computer, b.home()), a)
}

// leadRuns says what the one that leads a node runs on: the computer first,
// where that is another one.
func (b *board) leadRuns(d *pen, n *node) string {
	words := b.agentName(d, n)
	if n.Who.Same == "" {
		words = kit.JoinWords(words, d.modelWords(b, n.Who.FlowAgent))
	}
	return kit.JoinWords(b.placeWord(d, b.worksOn(n)), words)
}

// mateRuns says that of another one of the team.
func (b *board) mateRuns(d *pen, n *node, m mate) string {
	a := m.agent
	place := b.placeWord(d, a.Computer)
	var words string
	switch {
	case realAgent(a):
		words = kit.EngineName(a.Agent)
	case a.Agent == "" && b.engineOf(n) == "":
		return kit.JoinWords(place, d.tx.FlowWhoHiveAlso())
	case a.Agent == "":
		// Another of the one that leads, model and all.
		return kit.JoinWords(place, b.agentName(d, n), d.modelWords(b, n.Who.FlowAgent))
	case b.run == nil:
		return kit.JoinWords(place, d.tx.FlowWhoRunAgent())
	default:
		words = kit.EngineName(b.run.Who.Agent)
	}
	return kit.JoinWords(place, words, d.modelWords(b, a))
}

// panelHive lists the agents of a node that a hive does, where the panel
// only shows the node.
func (d *pen) panelHive(c *ui.Context, b *board, n *node) {
	if len(n.team) == 0 {
		return
	}
	d.part(c, "who", d.tx.FlowPanelWho(), func() {
		ui.Column(c.Key("team")).FillWidth().Gap(2).Margin(-2, 0, 0, 0).Children(func() {
			for i, m := range n.team {
				line := kit.WhoLine{Key: "mate-" + m.name, Palette: d.p, Bleed: whoBleed, Look: m.face(n.ID), Name: m.name}
				if i == 0 {
					line.Tag, line.Runs = d.tx.RoomLeadTag(), b.leadRuns(d, n)
				} else {
					line.Runs = b.mateRuns(d, n, m)
				}
				line.Render(c)
			}
		})
	})
}

// faceLine is a line of words on the face of a node: where it begins, how wide
// it may get, and how it is written.
type faceLine struct {
	x, y, room, size float32
	color            ui.Color
}

// character draws one of a team on the canvas: on a disc of its color, r wide
// around a point.
func (k *ink) character(look agentproto.BotAvatar, cx, cy, r, a float32) {
	dark := k.d.th.Dark
	tint := float32(.12)
	if dark {
		tint = .18
	}
	k.disc(cx, cy, r, pixelart.BotInk(look.Color, dark).Alpha(tint))
	pixelart.PaintBotCharacter(k.p, pixelart.BotCharacter{Shape: look.Shape, Color: look.Color, Dark: dark, Still: true}, cx, cy, r*1.3)
	if a < 1 {
		k.disc(cx, cy, r, k.d.p.SurfaceRaised.Alpha((1-a)*.7))
	}
}

// hiveLine writes who does a node that a hive does, on its face: the one that
// leads, and the characters of the others beside its name.
func (k *ink) hiveLine(n *node, l faceLine, z, a float32) {
	d, others := k.d, n.team[1:]
	size, col := l.size, l.color
	const shown = 3
	r, step := 7.5*z, 13*z
	marks := min(len(others), shown)
	wide := 16*z + float32(marks-1)*step + 2*r
	more := ""
	if len(others) > shown {
		more = "+" + strconv.Itoa(len(others)-shown)
		wide += k.width(more, size, kit.WeightRegular) + 4*z
	}
	left := l.x + k.text(l.x, l.y, k.fit(n.team[0].name, size, kit.WeightRegular, "", l.room-wide), size, kit.WeightRegular, col)
	k.text(left+5*z, l.y, "+", size, kit.WeightRegular, col)
	cy := l.y + size*.66
	at := left + 16*z + r
	for _, m := range others[:marks] {
		k.disc(at, cy, r+1.4*z, d.p.SurfaceRaised)
		k.character(m.look, at, cy, r, a)
		at += step
	}
	if more != "" {
		k.text(at-step+r+4*z, l.y, more, size, kit.WeightRegular, col)
	}
}
