package workflows

import (
	"slices"
	"strconv"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// Who does a node (docs/specs/workflows.md 3.3): the agent of the run, an
// agent of its own, or the chat of a node before it, and with more agents
// beside that one a hive that it leads.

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
	ui.Box(c.Key("model")).FillWidth().Padding(0, 6, 6, 6).Children(func() {
		ctl.host.RenderAgentFields(c, d.p, kit.ModelRuntimeFieldsOpts{
			Key: "flow-" + key, ServerID: server, Engine: &a.now.Agent, Model: &a.now.Model, Effort: &a.now.Effort, ServiceTier: &a.now.ServiceTier, Picker: &a.picker, Bare: true,
		})
	})
}

// hive are the agents that do the node with the one that leads.
func (n *node) hive() []agentproto.FlowAgent {
	if n.Who == nil || n.Kind != agentproto.FlowNodeAgent {
		return nil
	}
	return n.Who.Hive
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

// formWho is who does the node, as fields.
func (d *pen) formWho(c *ui.Context, b *board, n *node) {
	if n.Kind != agentproto.FlowNodeAgent && n.Kind != agentproto.FlowNodeReview {
		return
	}
	id := n.ID
	who := agentproto.FlowWorker{}
	if n.Who != nil {
		who = *n.Who
	}
	server := d.ctl.serverOf(who.Computer, b.home())
	d.askAgents(b, id, server)
	word := d.tx.FlowWhoRunAgent()
	same := b.node(who.Same)
	switch {
	case same != nil:
		word = d.tx.FlowWhoSame(say(d.tx, same.Name))
	case who.Agent != "":
		word = kit.EngineName(who.Agent)
	}
	d.part(c, "who", d.tx.FlowPanelWho(), func() {
		d.whoCard(c, "lead").Children(func() {
			pick := ui.ButtonBase(c.Key("pick")).FillWidth().Height(kit.TouchReach(c, 32)).Padding(0, 10).Radius(9).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
				KeepFocus().FocusRing(false).Label(d.tx.FlowPanelWho() + ": " + word)
			if kit.TouchHover(c, pick) {
				pick.Background(d.p.Text.Alpha(.035))
			}
			pick.Children(func() {
				d.whoMark(c, b.engineOf(n))
				d.line(c, word, kit.FontLabel, kit.WeightMedium, d.p.Text).Grow(1).Basis(0).MinWidth(0)
				pickIcon.DrawView(c, 9, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
			})
			d.ctl.host.AttachMenu(c, d.p, pick, "flow-who-"+id, d.tx.FlowPanelWho(), func() []kit.ActionSheetItem { return d.whoItems(b, id) })
			if same == nil && who.Agent != "" {
				d.agentField(c, "who:"+id, server, who.FlowAgent, func(a agentproto.FlowAgent) {
					d.setWho(b, id, func(w *agentproto.FlowWorker) { w.FlowAgent = a })
				})
			}
			if same == nil {
				d.onRow(c, "who:"+id, who.Computer, func(on string) {
					d.setWho(b, id, func(w *agentproto.FlowWorker) {
						w.Computer = on
						w.FlowAgent = d.ctl.agentOn(w.FlowAgent, d.ctl.serverOf(on, b.home()))
					})
				})
			}
		})
		if n.Kind == agentproto.FlowNodeAgent {
			d.formHive(c, b, n)
		}
	})
}

// whoCard is the card of one agent: who it is, and its model under that.
func (d *pen) whoCard(c *ui.Context, key string) ui.Element {
	return ui.Column(c.Key(key)).FillWidth().Radius(9).Background(d.p.Text.Alpha(.042))
}

// whoItems are the agents a node can be done by: the one of the run, those
// the computer it works on has, and the chat of an Agent node before it.
func (d *pen) whoItems(b *board, id string) []kit.ActionSheetItem {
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
	items := []kit.ActionSheetItem{{Label: d.tx.FlowWhoRunAgent(), Checked: who.Agent == "" && who.Same == "", Run: set(agentproto.FlowAgent{}, "")}}
	for _, engine := range d.ctl.host.Agents(d.ctl.serverOf(who.Computer, b.home())) {
		items = append(items, kit.ActionSheetItem{Label: kit.EngineName(engine), Checked: who.Agent == engine && who.Same == "", Run: set(agentproto.FlowAgent{Agent: engine}, "")})
	}
	if n.Kind != agentproto.FlowNodeAgent {
		return items // a judge is another session than the one it judges
	}
	behind := b.graph.Behind(id)
	for _, o := range b.inOrder() {
		if o.Kind == agentproto.FlowNodeAgent && behind[o.ID] {
			items = append(items, kit.ActionSheetItem{Label: d.tx.FlowWhoSame(say(d.tx, o.Name)), Checked: who.Same == o.ID, Run: set(agentproto.FlowAgent{}, o.ID)})
		}
	}
	return items
}

// whoMark is the mark of an agent in the panel; the agent of a run that has
// not begun is not known.
func (d *pen) whoMark(c *ui.Context, engine string) {
	ui.Box(c.Key("mark")).Size(16, 18).Center().Shrink(0).Children(func() {
		if engine == "" {
			kit.MobileBotsIcon.DrawView(c, 13, d.tones.Secondary, sfsymbols.Medium, true)
			return
		}
		kit.EngineBrandIcon(engine).DrawView(c, 14, kit.EngineBrandColor(engine, d.th.Dark, d.side.Meta, true, false), sfsymbols.Medium, true)
	})
}

// formHive lists the agents that do the node with the one that leads, and
// adds one more.
func (d *pen) formHive(c *ui.Context, b *board, n *node) {
	id, server := n.ID, b.home()
	hive := n.hive()
	for i, m := range hive {
		key := "hive-" + strconv.Itoa(i)
		drop := func() {
			d.setWho(b, id, func(w *agentproto.FlowWorker) {
				if i < len(w.Hive) {
					w.Hive = slices.Delete(slices.Clone(w.Hive), i, i+1)
				}
			})
		}
		set := func(a agentproto.FlowAgent) {
			d.setWho(b, id, func(w *agentproto.FlowWorker) {
				if i < len(w.Hive) {
					w.Hive = slices.Clone(w.Hive)
					w.Hive[i] = a
				}
			})
		}
		engine, name := m.Agent, kit.EngineName(m.Agent)
		if m.Agent == "" {
			engine, name = b.engineOf(n), d.tx.FlowWhoHiveAlso()
		}
		d.whoCard(c, key).Children(func() {
			ui.Row(c.Key("name")).FillWidth().Height(kit.TouchReach(c, 32)).Padding(0, 4, 0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
				d.whoMark(c, engine)
				d.line(c, name, kit.FontLabel, kit.WeightMedium, d.p.Text).Grow(1).Basis(0).MinWidth(0)
				d.iconButton(c, "drop", crossIcon, 24, 9, d.tx.FlowFieldRemove()+": "+name, d.tones.Tertiary).Shrink(0).OnClick(drop)
			})
			if m.Agent != "" {
				at := d.ctl.serverOf(m.Computer, server)
				d.askAgents(b, id, at)
				d.agentField(c, key+":"+id, at, m, set)
			}
			d.onRow(c, key+":"+id, m.Computer, func(on string) {
				m.Computer = on
				set(d.ctl.agentOn(m, d.ctl.serverOf(on, server)))
			})
		})
	}
	label := d.tx.FlowWhoHiveAdd()
	if len(hive) > 0 {
		d.text(c, d.tx.FlowWhoHiveHint(), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).LineHeight(1.4)
		label = d.tx.FlowWhoHiveMore()
	}
	add := d.ghost(c, "hive-add", kit.NewTabIcon, label, d.tones.Secondary).AlignSelf(ui.Start).Margin(0, 0, 0, -6)
	d.ctl.host.AttachMenu(c, d.p, add, "flow-hive-"+id, label, func() []kit.ActionSheetItem {
		with := func(a agentproto.FlowAgent) func() {
			return func() {
				d.setWho(b, id, func(w *agentproto.FlowWorker) { w.Hive = append(slices.Clone(w.Hive), a) })
			}
		}
		items := []kit.ActionSheetItem{{Label: d.tx.FlowWhoHiveSame(), Run: with(agentproto.FlowAgent{})}}
		for _, engine := range d.ctl.host.Agents(server) {
			items = append(items, kit.ActionSheetItem{Label: kit.EngineName(engine), Run: with(agentproto.FlowAgent{Agent: engine})})
		}
		return items
	})
}

// agentWords are an agent with its model and effort, where they are named.
func agentWords(a agentproto.FlowAgent) string {
	words := kit.EngineName(a.Agent)
	for _, more := range []string{a.Model, a.Effort} {
		if more != "" {
			words += " · " + more
		}
	}
	return words
}

// panelHive lists the agents of a node that a hive does, where the panel
// only shows the node: the one that leads stands in its head.
func (d *pen) panelHive(c *ui.Context, b *board, n *node) {
	hive := n.hive()
	if len(hive) == 0 {
		return
	}
	d.part(c, "who", d.tx.FlowPanelWho(), func() {
		row := func(key, engine, words string) {
			ui.Row(c.Key(key)).FillWidth().Height(24).Gap(8).AlignItems(ui.Center).Children(func() {
				d.whoMark(c, engine)
				d.line(c, words, kit.FontLabel, kit.WeightRegular, d.p.Text).Grow(1).Basis(0).MinWidth(0)
			})
		}
		lead := b.engineOf(n)
		name := d.tx.FlowWhoRunAgent()
		if lead != "" {
			name = kit.EngineName(lead)
		}
		row("lead", lead, withPlace(name, b.placeWord(d, b.worksOn(n))))
		for i, m := range hive {
			at := b.placeWord(d, m.Computer)
			if m.Agent == "" {
				row(strconv.Itoa(i), lead, withPlace(name, at))
				continue
			}
			row(strconv.Itoa(i), m.Agent, withPlace(agentWords(m), at))
		}
	})
}

// faceLine is a line of words on the face of a node: where it begins, how wide
// it may get, and how it is written.
type faceLine struct {
	x, y, room, size float32
	color            ui.Color
}

// hiveLine writes who does a node that a hive does, on its face: the agent
// that leads, and the marks of the others beside it.
func (k *ink) hiveLine(n *node, l faceLine, z, a float32) {
	d, b := k.d, k.b
	size, col := l.size, l.color
	lead, hive := b.engineOf(n), n.hive()
	name := d.tx.FlowWhoRunAgent()
	if lead != "" {
		name = kit.EngineName(lead)
	}
	const shown = 3
	r, step := 7.5*z, 12*z
	marks := min(len(hive), shown)
	wide := 16*z + float32(marks-1)*step + 2*r
	more := ""
	if len(hive) > shown {
		more = "+" + strconv.Itoa(len(hive)-shown)
		wide += k.width(more, size, kit.WeightRegular) + 4*z
	}
	left := l.x + k.text(l.x, l.y, k.fit(name, size, kit.WeightRegular, "", l.room-wide), size, kit.WeightRegular, col)
	k.text(left+5*z, l.y, "+", size, kit.WeightRegular, col)
	cy := l.y + size*.66
	at := left + 16*z + r
	for _, m := range hive[:marks] {
		engine := m.Agent
		if engine == "" {
			engine = lead
		}
		k.disc(at, cy, r+1.4*z, d.p.SurfaceRaised)
		if engine == "" {
			k.disc(at, cy, r, d.p.Text.Alpha(.08*a))
			k.icon(kit.MobileBotsIcon, at, cy, r*1.15, d.tones.Secondary.Alpha(a))
		} else {
			tone := kit.EngineBrandColor(engine, d.th.Dark, d.side.Meta, true, false)
			k.disc(at, cy, r, tone.Alpha(.16*a))
			k.icon(kit.EngineBrandIcon(engine), at, cy, r*1.2, tone.Alpha(a))
		}
		at += step
	}
	if more != "" {
		k.text(at-step+r+4*z, l.y, more, size, kit.WeightRegular, col)
	}
}
