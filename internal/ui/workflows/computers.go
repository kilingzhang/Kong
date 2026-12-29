package workflows

import (
	"slices"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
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

// withPlace puts the computer an agent works on behind its words.
func withPlace(words, place string) string {
	if words == "" || place == "" {
		return words + place
	}
	return words + " · " + place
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
	if a.Agent == "" || len(has) == 0 || slices.Contains(has, a.Agent) {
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
func (d *pen) onItems(on string, set func(id string)) []kit.ActionSheetItem {
	now, known := d.ctl.host.Computer(on)
	items := []kit.ActionSheetItem{{Label: d.tx.FlowOnRuns(), Checked: on == "", Run: func() { set("") }}}
	for _, dev := range d.ctl.host.Devices() {
		if dev.ID == "" {
			continue
		}
		items = append(items, kit.ActionSheetItem{Label: dev.Label, Checked: on != "" && known && now.ServerID == dev.ServerID, Run: func() {
			d.ctl.host.LoadAgents(dev.ServerID)
			set(dev.ID)
		}})
	}
	if on != "" && now.Away {
		items = append(items, kit.ActionSheetItem{Label: now.Label, Subtitle: d.tx.FlowOnAway(), Checked: true})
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

// onRow is the line of an agent's card that says on which computer it works
// and picks another. There is none while the user has one computer.
func (d *pen) onRow(c *ui.Context, key, on string, set func(id string)) {
	if on == "" && len(d.ctl.host.Devices()) < 2 {
		return
	}
	word, away := d.onWord(on)
	row := ui.ButtonBase(c.Key("on")).FillWidth().Height(kit.TouchReach(c, 30)).Padding(0, 10).Radius(9).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
		KeepFocus().FocusRing(false).Label(d.tx.FlowOnTitle() + ": " + word)
	if kit.TouchHover(c, row) {
		row.Background(d.p.Text.Alpha(.035))
	}
	row.Children(func() {
		tone := d.tones.Secondary
		if away {
			tone = d.st.Pending.Mix(d.p.Text, .3)
		}
		ui.Box(c.Key("mark")).Size(16, 18).Center().Shrink(0).Children(func() {
			kit.WSDeviceIcon.DrawView(c, 13, tone, sfsymbols.Medium, true)
		})
		d.line(c, word, kit.FontLabel, kit.WeightRegular, tone).Grow(1).Basis(0).MinWidth(0)
		if away {
			d.line(c, d.tx.FlowOnAway(), kit.FontCaption, kit.WeightRegular, tone).Shrink(0)
		}
		pickIcon.DrawView(c, 9, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
	})
	d.ctl.host.AttachMenu(c, d.p, row, "flow-on-"+key, d.tx.FlowOnTitle(), func() []kit.ActionSheetItem { return d.onItems(on, set) })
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
func (d *pen) giveButton(c *ui.Context, b *board, n *node) {
	to := d.givesTo(b, n)
	if len(to) == 0 {
		return
	}
	btn := d.ghost(c, "give", kit.WSDeviceIcon, d.tx.FlowDoGive(), d.p.Text).Border(.5, d.p.Text.Alpha(.16)).AlignSelf(ui.Start)
	for _, dev := range to {
		d.askAgents(b, n.ID, dev.ServerID)
	}
	d.ctl.host.AttachMenu(c, d.p, btn, "flow-give-"+n.ID, d.tx.FlowDoGive(), func() []kit.ActionSheetItem {
		var items []kit.ActionSheetItem
		for _, dev := range to {
			hint := ""
			if dev.ServerID == b.home() {
				hint = d.tx.FlowOnRuns()
			}
			items = append(items, kit.ActionSheetItem{Label: dev.Label, Subtitle: hint, Run: func() {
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
func (d *pen) carryField(c *ui.Context, k *carried, to string) {
	if k == nil {
		return
	}
	host := d.ctl.host
	from := host.ServerLabel(k.from.server)
	ui.Column(c.Key("carry")).FillWidth().Padding(9, 11).Radius(10).Gap(6).Background(d.p.Text.Alpha(.042)).Children(func() {
		switch {
		case k.reading:
			d.text(c, d.tx.FlowCarryReading(from), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).LineHeight(1.4)
			return
		case k.err != "":
			d.text(c, k.err, kit.FontLabel, kit.WeightRegular, d.p.Danger).LineHeight(1.4)
			d.ghost(c, "again", againIcon, d.tx.AgentCardTryAgain(), d.p.Text).AlignSelf(ui.Start).OnClick(func() { delete(d.ctl.carries, k.from) })
			return
		}
		d.text(c, d.tx.FlowCarryFrom(from), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).LineHeight(1.4)
		granted := k.tpl.Drawing.Granted()
		if len(granted) == 0 {
			return
		}
		d.text(c, d.tx.FlowCarryGrants(host.ServerLabel(to)), kit.FontLabel, kit.WeightMedium, d.p.Text).LineHeight(1.4)
		for i, g := range granted {
			ui.Row(c.Key(i)).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Box(c.Key("dot")).Size(5, 5).Radius(2.5).Margin(6, 0, 0, 2).Background(d.st.Pending).Shrink(0)
				d.text(c, d.tx.FlowCarryGrant(say(d.tx, g.Name), kit.FlowGrantList(d.tx, g.Grants)), kit.FontLabel, kit.WeightRegular, d.p.Text).LineHeight(1.45).Grow(1).Basis(0).MinWidth(0)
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
