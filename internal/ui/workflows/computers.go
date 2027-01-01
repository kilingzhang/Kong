package workflows

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// The computers of a run (docs/specs/workflows.md 3.3 and 8): a node can be
// done by an agent on another computer than the one that keeps the run, a run
// can begin as a Workflow that another one keeps, and a node whose computer is
// out of reach can be given to another one.

// worksOn is the computer that the agent of a node works on, by its ID or its
// name: "" for the one that keeps the run.
func (b *board) worksOn(n *node) string {
	if got := b.whose(n, func(n *node) string {
		if n.Who != nil {
			return n.Who.Computer
		}
		return ""
	}); got != "" {
		return got
	}
	if b.run != nil {
		return b.run.Who.Computer
	}
	return ""
}

// placeWord names the computer an agent works on, "" where that goes without
// saying: on the one that keeps the run.
func (b *board) placeWord(d *pen, ref string) string {
	if ref == "" {
		return ""
	}
	dev, known := d.ctl.host.Computer(ref)
	if b.run != nil && known && dev.ServerID == b.home() {
		return ""
	}
	return dev.Label
}

// serverOf is what the app calls the computer an agent works on, home for the
// one of the run.
func (ctl *Controller) serverOf(ref, home string) string {
	if ref != "" {
		if dev, known := ctl.host.Computer(ref); known {
			return dev.ServerID
		}
	}
	return home
}

// deviceID is the ID of a computer in reach.
func (ctl *Controller) deviceID(serverID string) string {
	devices := ctl.host.Devices()
	if i := slices.IndexFunc(devices, func(d Device) bool { return d.ServerID == serverID }); i >= 0 {
		return devices[i].ID
	}
	return ""
}

// agentOn is an agent as another computer can be given it: the same one, or
// the first of that computer when it is known to lack it.
func (ctl *Controller) agentOn(a agentproto.FlowAgent, serverID string) agentproto.FlowAgent {
	has := ctl.host.Agents(serverID)
	if !realAgent(a) || len(has) == 0 || slices.Contains(has, a.Agent) {
		return a
	}
	return agentproto.FlowAgent{Agent: has[0], Computer: a.Computer}
}

// askAgents asks a computer which agents it has, once for every node whose
// fields are drawn.
func (d *pen) askAgents(b *board, node, server string) {
	if b.agentsFor != node {
		b.agentsFor, b.agentsAt = node, map[string]bool{}
	}
	if !b.agentsAt[server] {
		b.agentsAt[server] = true
		d.ctl.host.LoadAgents(server)
	}
}

// onItems are the computers an agent can work on: that of the run first.
func (d *pen) onItems(on string, set func(id string)) []menuItem {
	now, known := d.ctl.host.Computer(on)
	items := []menuItem{{label: d.tx.FlowOnRuns(), on: on == "", run: func() { set("") }}}
	for _, dev := range d.ctl.host.Devices() {
		if dev.ID == "" {
			continue
		}
		items = append(items, menuItem{label: dev.Label, on: on != "" && known && now.ServerID == dev.ServerID, run: func() {
			d.ctl.host.LoadAgents(dev.ServerID)
			set(dev.ID)
		}})
	}
	if on != "" && now.Away {
		items = append(items, menuItem{label: now.Label, end: d.tx.FlowOnAway(), on: true})
	}
	return items
}

// onWord names the computer an agent works on in the fields that pick it.
func (d *pen) onWord(on string) (word string, away bool) {
	if on == "" {
		return d.tx.FlowOnRuns(), false
	}
	dev, _ := d.ctl.host.Computer(on)
	return dev.Label, dev.Away
}

// onField has in the card of an agent on which computer it works. There is
// nothing to pick while the user has one.
func (d *pen) onField(on string, set func(id string)) {
	if on == "" && len(d.ctl.host.Devices()) < 2 {
		return
	}
	kit.RenderWhoPicks(d.p, d.tx.RoomStartComputer(), whoPicks(d.onItems(on, set)))
	if word, away := d.onWord(on); away {
		kit.RenderWhoHint(d.p, kit.JoinWords(word, d.tx.FlowOnAway()))
	}
}

// awayAt is the computer a node waits for because it is out of reach.
func (b *board) awayAt(n *node) (ref string, waits bool) {
	v := n.visit
	if b.run == nil || v == nil || v.LeftMs != 0 || v.Wait == nil || v.Wait.For != agentproto.FlowWaitAway {
		return "", false
	}
	if v.Session != nil && v.Session.Device != "" {
		return v.Session.Device, true
	}
	return b.worksOn(n), true
}

// givesTo are the computers a node that waits for one out of reach can be
// given to: that of the run first.
func (d *pen) givesTo(b *board, n *node) []Device {
	ref, waits := b.awayAt(n)
	if !waits || !d.ctl.flows().Reachable(b.entry) {
		return nil
	}
	gone, _ := d.ctl.host.Computer(ref)
	var out []Device
	for _, dev := range d.ctl.host.Devices() {
		switch {
		case dev.ID == "" || ref != "" && dev.ServerID == gone.ServerID:
		case dev.ServerID == b.home():
			out = append([]Device{dev}, out...)
		default:
			out = append(out, dev)
		}
	}
	return out
}

// giveButton offers a node that waits for a computer to the others.
func (d *pen) giveButton(b *board, n *node) {
	live.Sync(func() {
		for _, dev := range d.givesTo(b, n) {
			d.askAgents(b, n.ID, dev.ServerID)
		}
	})
	if !live.Read(func() bool { return len(d.givesTo(b, n)) > 0 }) {
		return
	}
	btn := d.ghost("give", kit.WSDeviceIcon, d.tx.FlowDoGive(), d.p.Text).Style(s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.16)), s.AlignSelf(s.Start))
	d.menu(btn, "flow-give-"+n.ID, d.tx.FlowDoGive(), func() []menuItem {
		var items []menuItem
		for _, dev := range d.givesTo(b, n) {
			hint := ""
			if dev.ServerID == b.home() {
				hint = d.tx.FlowOnRuns()
			}
			items = append(items, menuItem{label: dev.Label, end: hint, run: func() {
				who := agentproto.FlowAgent{Computer: dev.ID}
				if was := b.engineOf(n); was != "" {
					if a := d.ctl.agentOn(agentproto.FlowAgent{Agent: was}, dev.ServerID); a.Agent != was {
						who.Agent = a.Agent // that computer lacks the one it had
					}
				}
				d.act(b, agentproto.FlowAct{Do: agentproto.FlowDoGive, Node: n.ID, Who: &who})
			}})
		}
		return items
	})
}

// carried is a Workflow on its way from the computer that keeps it into a run
// on another one.
type carried struct {
	from    shown
	version int
	tpl     *agentproto.FlowTemplate
	reading bool
	err     string
}

// carry is a Workflow whole, read when a run of it goes to another computer
// than the one that keeps it, and nil when it does not.
func (ctl *Controller) carry(t agentchat.FlowTemplateEntry, to string) *carried {
	if t.ID == "" || t.BuiltIn || t.ServerID == to {
		return nil
	}
	from := shown{server: t.ServerID, template: t.ID}
	if k := ctl.carries[from]; k != nil && k.version == t.Version {
		return k
	}
	k := &carried{from: from, version: t.Version, reading: true}
	ctl.carries[from] = k
	ctl.flows().WholeTemplate(from.server, from.template, func(tpl agentproto.FlowTemplate, err error) {
		k.reading = false
		if err != nil {
			k.err = ctl.host.FormatError(err)
			return
		}
		k.tpl = &tpl
	})
	return k
}

// coming is a carried Workflow as the message box shows it, and the computer it
// goes to. It is the zero value where nothing comes along.
type coming struct {
	from    shown
	to      string
	reading bool
	err     string
	tpl     *agentproto.FlowTemplate
}

func (ctl *Controller) coming(t agentchat.FlowTemplateEntry, to string) coming {
	k := ctl.carries[shown{server: t.ServerID, template: t.ID}]
	if k == nil || t.BuiltIn || t.ServerID == to {
		return coming{}
	}
	return coming{from: k.from, to: to, reading: k.reading, err: k.err, tpl: k.tpl}
}

// into puts the Workflow into the start of a run on another computer.
func (k *carried) into(in *agentproto.FlowBegin, home string) {
	in.Template, in.Drawing, in.Version, in.TemplateHome = k.from.template, &k.tpl.Drawing, k.tpl.Version, home
	if in.Name == "" {
		in.Name = k.tpl.Name // the other computer does not know what it is called
	}
}

// carryField says that the Workflow comes along from another computer, and
// what its scripts may use on the one it goes to: the user sees that before
// the first run there (docs/specs/workflows.md 10).
func (d *pen) carryField(k coming) {
	if k == (coming{}) {
		return
	}
	host := d.ctl.host
	from := host.ServerLabel(k.from.server)
	ui.Column().Style(wide, s.Padding(9, 11), s.Radius(10), s.Gap(6), s.Background(d.p.Text.Alpha(.042))).Children(func() {
		switch {
		case k.reading:
			d.text(d.tx.FlowCarryReading(from), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(s.LineHeight(1.4))
			return
		case k.err != "":
			d.text(k.err, kit.FontLabel, kit.WeightRegular, d.p.Danger).Style(s.LineHeight(1.4))
			d.ghost("again", againIcon, d.tx.AgentCardTryAgain(), d.p.Text).Style(s.AlignSelf(s.Start)).OnClick(func() { delete(d.ctl.carries, k.from) })
			return
		}
		d.text(d.tx.FlowCarryFrom(from), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(s.LineHeight(1.4))
		granted := k.tpl.Drawing.Granted()
		if len(granted) == 0 {
			return
		}
		d.text(d.tx.FlowCarryGrants(host.ServerLabel(k.to)), kit.FontLabel, kit.WeightMedium, d.p.Text).Style(s.LineHeight(1.4))
		for i, g := range granted {
			ui.Row().Key(i).Style(wide, s.Gap(8), s.Align(s.Start)).Children(func() {
				kit.RenderStatusDot(6, d.st.Pending).Key("dot").Style(s.Margin(6, 0, 0, 2))
				d.text(d.tx.FlowCarryGrant(say(d.tx, g.Name), kit.FlowGrantList(d.tx, g.Grants)), kit.FontLabel, kit.WeightRegular, d.p.Text).Style(s.LineHeight(1.45), takesRest)
			})
		}
	})
}

// keptBy names the computer that keeps the Workflow a run began as, where
// that is another one than the run's.
func (d *pen) keptBy(e *agentchat.FlowEntry) string {
	if e.TemplateHome == "" {
		return ""
	}
	dev, _ := d.ctl.host.Computer(e.TemplateHome)
	return dev.Label
}
