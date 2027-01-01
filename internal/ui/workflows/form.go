package workflows

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// The panel of a node of a Workflow that can be changed is where the node is
// written: its name, what it is to do, what has to hold, and where its exits
// lead. There is no button to save: what was written counts when the user
// leaves the field.

// field is a text of a Workflow under a field of the page.
type field struct {
	text string
	// shown is the text the Workflow has, and keep takes what the user wrote
	// in its place.
	shown string
	keep  func(string)
	// held says the field had the focus when it was last drawn, in the frame
	// seen. adds says it adds something: it is empty again once that is kept.
	held, adds bool
	seen       uint64
	// prose is the box of a longer text.
	prose kit.MarkdownField
}

// wrote reports whether the user wrote something that is not kept yet.
func (f *field) wrote() bool { return strings.TrimSpace(f.text) != strings.TrimSpace(f.shown) }

// leave keeps what the user wrote, where that is not what the field showed.
func (f *field) leave() {
	text := strings.TrimSpace(f.text)
	if !f.wrote() {
		f.text = f.shown
		return
	}
	// Kept once: leaving the field again with the same text keeps nothing, also
	// from within what keeps it.
	if f.shown = text; f.adds {
		f.text, f.shown = "", ""
	}
	f.keep(text)
}

// entry draws a field over a text of the Workflow. build makes it around
// the text the user writes; keep takes that text when the user leaves the
// field, and when they press Return in a field of one line.
func (d *pen) entry(key, shown string, keep func(string), build func(text *string) ui.Element) ui.Element {
	f := d.fieldFor(key, shown, keep)
	el := build(&f.text)
	f.hold(el.Focused())
	return el.OnSubmit(f.leave)
}

// prose is an entry for a text of more lines, formatted as it is written.
func (d *pen) prose(c *ui.Context, key, shown, label, hint string, keep func(string)) {
	f := d.fieldFor(key, shown, keep)
	box := ui.Column(c.Key(key)).FillWidth().Padding(8, 10).Radius(9).Background(d.p.Text.Alpha(.045))
	box.Children(func() {
		f.prose.Render(c, &f.text, kit.MarkdownFieldOpts{
			Theme: kit.MarkdownThemeOf(d.ctl.host, c, kit.MarkdownNotes, kit.FontBody), Label: label, Hint: hint, HintColor: d.tones.Tertiary,
			MinLines: 2, MaxLines: 14, Key: func(k ui.InputEvent) bool {
				if k.Key == ui.KeyEnter && k.Mods == ui.Cmd {
					f.leave()
					return true
				}
				return false
			},
		})
	})
	box.OnClick(f.prose.Focus)
	f.hold(f.prose.Focused())
}

func (d *pen) fieldFor(key, shown string, keep func(string)) *field {
	ctl := d.ctl
	f := ctl.fields[key]
	if f == nil {
		f = &field{text: shown}
		ctl.fields[key] = f
	}
	f.seen, f.shown, f.keep = ctl.frame, shown, keep
	return f
}

// hold keeps what the user wrote once the field lost the keyboard, and follows
// the Workflow while it does not have it.
func (f *field) hold(focused bool) {
	switch {
	case focused:
		f.held = true
	case f.held:
		f.held = false
		f.leave()
	default:
		f.text = f.shown
	}
}

// adder is a field that adds what is written into it, and is empty again.
func (d *pen) adder(key string, keep func(string), build func(text *string) ui.Element) ui.Element {
	el := d.entry(key, "", keep, build)
	d.ctl.fields[key].adds = true
	return el
}

// leaveFields keeps what stands in fields that are no longer drawn: the user
// closed their panel, or went to another Workflow, with the text still in
// them. A field that was drawn in the frame before is still there: the
// sheets over the page are drawn after it.
func (ctl *Controller) leaveFields() {
	ctl.leaveAgents()
	for key, f := range ctl.fields {
		if f.seen+1 >= ctl.frame {
			continue
		}
		delete(ctl.fields, key)
		if f.held {
			f.leave()
		}
	}
}

// oneLine is a field of one line as the panel draws it.
func (d *pen) oneLine(c *ui.Context, key any, text *string, label, hint string, mono bool) ui.Element {
	in := ui.TextInputBase(c.Key(key), text).Grow(1).Basis(0).MinWidth(0).FontSize(kit.FontLabel).TextColor(d.p.Text).
		Placeholder(hint).PlaceholderColor(d.tones.Tertiary).Label(label)
	if mono {
		in.Font(d.ctl.host.MonoFontFamily())
	}
	return in
}

// formName is the name of a node as a field in the head of its panel.
func (d *pen) formName(c *ui.Context, b *board, n *node) {
	id := n.ID
	in := d.entry("name:"+id, say(d.tx, n.Name), func(text string) {
		if text != "" {
			d.ctl.setNode(b, d.tx, id, changedName, func(n *agentproto.FlowNode) { n.Name = text })
		}
	}, func(text *string) ui.Element {
		return ui.TextInputBase(c.Key("name:"+id), text).FillWidth().Padding(2, 6).Margin(-2, -6).Radius(7).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).
			TextColor(d.p.Text).Label(d.tx.FlowFieldName())
	})
	switch {
	case in.Focused():
		in.Background(d.p.Text.Alpha(.065))
	case in.Hovered():
		in.Background(d.p.Text.Alpha(.04))
	}
}

// formTold is what the node is told, and what has to hold, as fields.
func (d *pen) formTold(c *ui.Context, b *board, n *node) {
	id := n.ID
	if n.Kind == agentproto.FlowNodeAgent || n.Kind == agentproto.FlowNodeReview || n.Kind == agentproto.FlowNodeAsk {
		title, hint := d.tx.FlowPanelWork(), d.tx.FlowFieldWork()
		if n.Kind == agentproto.FlowNodeAsk {
			title, hint = d.tx.FlowPanelAsks(), d.tx.FlowFieldAsk()
		}
		d.part(c, "work", title, func() {
			d.prose(c, "work:"+id, say(d.tx, n.Work), title, hint, func(text string) {
				d.ctl.setNode(b, d.tx, id, changedWork, func(n *agentproto.FlowNode) { n.Work = text })
			})
		})
	}
	d.formWho(c, b, n)
	// A node of the user's own kind is filled in here and written in the
	// sheet of its kind. One whose kind this computer does not have is the
	// script it carries.
	kind, own := d.ctl.kindOf(b.kept(d), n.Own)
	switch {
	case own:
		d.formOwn(c, b, n, kind)
	case n.Kind == agentproto.FlowNodeBranch || n.Kind == agentproto.FlowNodeEach || n.Kind == agentproto.FlowNodeScript:
		d.formCode(c, b, n)
	}
	if !own && (n.Kind == agentproto.FlowNodeBranch || n.Kind == agentproto.FlowNodeScript) {
		d.formExits(c, b, n)
	}
	if !own && n.Kind == agentproto.FlowNodeScript {
		id := n.ID
		d.ghost(c, "keep-own", kit.NewTabIcon, d.tx.FlowOwnKeepNode(), d.tones.Secondary).AlignSelf(ui.Start).Margin(-6, 0, 0, -6).OnClick(func() { d.ctl.keepAsOwn(b, d.tx, id) })
	}
	if n.Kind == agentproto.FlowNodeCheck || n.Kind == agentproto.FlowNodeAgent || len(n.Holds) > 0 {
		d.formHolds(c, b, n)
	}
	d.formNeeded(c, b, n)
	if n.Kind == agentproto.FlowNodeAgent {
		d.formAsksFirst(c, b, n)
	}
}

// formNeeded says when the node is needed at all: the user says it, and a press
// takes it away again.
func (d *pen) formNeeded(c *ui.Context, b *board, n *node) {
	id, key, at := n.ID, placeKey(n.ID, "needed-add"), saidNeeded+n.ID
	if n.Needed != nil {
		delete(b.code.turned, key)
		d.part(c, "needed", d.tx.FlowPanelNeeded(), func() {
			d.condRow(c, b, placeKey(id, placeNeeded), *n.Needed, condSeen{drop: func() {
				d.ctl.setNode(b, d.tx, id, changedHolds, func(n *agentproto.FlowNode) { n.Needed = nil })
			}})
		})
		return
	}
	if !d.ctl.canSay(b) || smallKind(n.Kind) {
		return
	}
	if !b.code.turned[key] && b.saidAt(at) == nil {
		d.ghost(c, "needed-add", kit.NewTabIcon, d.tx.FlowNeededAdd(), d.tones.Secondary).AlignSelf(ui.Start).Margin(-6, 0, 0, -6).OnClick(func() { b.code.turn(key) })
		return
	}
	d.part(c, "needed", d.tx.FlowPanelNeeded(), func() {
		d.saysHere(c, b, at, d.tx.FlowSayNeeded(), agentproto.FlowDraw{For: agentproto.FlowDrawNeeded, Node: id})
	})
}

// formHolds lists what has to hold for the node. A command can be changed
// where it stands, under the words that say what it proves, and any condition
// can be taken away. One is added by saying it, or without a model by writing
// its command.
func (d *pen) formHolds(c *ui.Context, b *board, n *node) {
	id := n.ID
	set := func(fn func(holds []agentproto.FlowCondition) []agentproto.FlowCondition) {
		d.ctl.setNode(b, d.tx, id, changedHolds, func(n *agentproto.FlowNode) { n.Holds = fn(slices.Clone(n.Holds)) })
	}
	d.part(c, "holds", d.tx.FlowPanelHolds(), func() {
		for i, cond := range n.Holds {
			drop := func() {
				set(func(holds []agentproto.FlowCondition) []agentproto.FlowCondition {
					if i < len(holds) {
						holds = slices.Delete(holds, i, i+1)
					}
					return holds
				})
			}
			command, means := cond.Kind == agentproto.FlowFactCommand, commandMeans(d.tx, cond)
			ui.Row(c.Key(i)).FillWidth().MinHeight(32).Padding(3, 4, 3, 10).Radius(9).Gap(8).AlignItems(ui.Center).Background(d.p.Text.Alpha(.042)).Children(func() {
				ui.Box(c.Key("mark")).Size(14, 18).Center().Shrink(0).Children(func() {
					if command {
						kit.TerminalIcon.DrawView(c, 12, d.tones.Tertiary, sfsymbols.Medium, true)
						return
					}
					kit.RenderStatusDot(c.Key("dot"), 6, d.tones.Tertiary)
				})
				proof := func() {
					d.entry(fmt.Sprintf("hold:%s:%d", id, i), cond.Command, func(text string) {
						if text == "" {
							drop()
							return
						}
						set(func(holds []agentproto.FlowCondition) []agentproto.FlowCondition {
							if i < len(holds) {
								holds[i].Command = text
							}
							return holds
						})
					}, func(text *string) ui.Element {
						in := d.oneLine(c, "in", text, d.tx.FlowFieldCommandLabel(), "", true)
						if means != "" {
							in.FontSize(kit.FontCaption).TextColor(d.tones.Secondary)
						}
						return in
					})
				}
				switch {
				case means != "":
					ui.Column(c.Key("said")).Grow(1).Basis(0).MinWidth(0).Padding(3, 0).Gap(2).Children(func() {
						d.text(c, means, kit.FontLabel, kit.WeightRegular, d.p.Text).LineHeight(1.45)
						ui.Row(c.Key("proof")).FillWidth().Children(proof)
					})
				case command:
					proof()
				default:
					d.text(c, condWords(d.tx, cond), kit.FontLabel, kit.WeightRegular, d.p.Text).LineHeight(1.45).Grow(1).Basis(0).MinWidth(0)
				}
				d.iconButton(c, "drop", crossIcon, 22, 9, d.tx.FlowFieldRemove(), d.tones.Tertiary).OnClick(drop)
			})
		}
		if d.ctl.canSay(b) {
			d.saysHere(c, b, saidHolds+id, d.tx.FlowSayHolds(), agentproto.FlowDraw{For: agentproto.FlowDrawHolds, Node: id})
			return
		}
		ui.Row(c.Key("add")).FillWidth().Height(32).Padding(0, 10).Radius(9).Gap(8).AlignItems(ui.Center).Border(.5, d.p.Text.Alpha(.16)).Children(func() {
			ui.Box(c.Key("mark")).Size(14, 18).Center().Shrink(0).Children(func() {
				kit.NewTabIcon.DrawView(c, 11, d.tones.Tertiary, sfsymbols.Medium, true)
			})
			d.adder("add:"+id, func(text string) {
				set(func(holds []agentproto.FlowCondition) []agentproto.FlowCondition {
					return append(holds, agentproto.FlowCondition{Kind: agentproto.FlowFactCommand, Command: text})
				})
			}, func(text *string) ui.Element {
				return d.oneLine(c, "in", text, d.tx.FlowFieldCommand(), d.tx.FlowFieldCommand(), true)
			})
		})
		// The one fact a check of a plan most often wants, a press away.
		items := slices.ContainsFunc(n.Holds, func(c agentproto.FlowCondition) bool { return c.Kind == agentproto.FlowFactItems })
		if n.Kind == agentproto.FlowNodeCheck && !items {
			d.ghost(c, "items", kit.NewTabIcon, d.tx.FlowFactItemsDone(), d.tones.Secondary).AlignSelf(ui.Start).Margin(0, 0, 0, -6).OnClick(func() {
				set(func(holds []agentproto.FlowCondition) []agentproto.FlowCondition {
					return append(holds, agentproto.FlowCondition{Kind: agentproto.FlowFactItems, Words: "Every item of the plan is done"})
				})
			})
		}
	})
}

// formAsksFirst says whether the node does what cannot be undone, so that a
// run asks the user before it begins.
func (d *pen) formAsksFirst(c *ui.Context, b *board, n *node) {
	id, on := n.ID, n.Reaches
	tone := d.tones.Secondary
	if on {
		tone = d.st.Pending.Mix(d.p.Text, .4)
	}
	row := ui.Row(c.Key("reaches")).FillWidth().Padding(8, 10).Radius(9).Gap(10).AlignItems(ui.Center).Background(d.p.Text.Alpha(.042))
	if on {
		row.Background(d.st.Pending.Alpha(.10))
	}
	row.Children(func() {
		lockIcon.DrawView(c, 13, tone, sfsymbols.Medium, true).Shrink(0)
		ui.Column(c.Key("words")).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			d.line(c, d.tx.FlowChipAsksFirst(), kit.FontLabel, kit.WeightMedium, d.p.Text)
			d.text(c, d.tx.FlowFieldAsksFirstHint(), kit.FontCaption, kit.WeightRegular, tone).LineHeight(1.4)
		})
		value := on
		kit.SettingsSwitchKeyed(c.Key("switch:"+id), &value).Label(d.tx.FlowChipAsksFirst()).Shrink(0).OnChange(func() {
			d.ctl.setNode(b, d.tx, id, changedAsks, func(n *agentproto.FlowNode) { n.Reaches = !on })
		})
	})
}

// formWays lists every exit of the node: the nodes it leads to, each with
// the exit it leaves by and, for a way back, the reason it is taken; and for
// an exit no wire leaves, what a run does by itself.
func (d *pen) formWays(c *ui.Context, b *board, n *node) {
	exits := agentproto.FlowExitsOf(n.FlowNode)
	if len(exits) == 0 {
		return
	}
	d.part(c, "ways", d.tx.FlowPanelWays(), func() {
		for _, exit := range exits {
			ways := b.graph.Out(n.ID, exit)
			if len(ways) == 0 {
				d.wayAlone(c, b, n, exit)
			}
			for _, w := range ways {
				if b.node(w.To) != nil {
					d.wayRow(c, b, n, w, exits, len(ways) > 1)
				}
			}
		}
		d.wayAdd(c, b, n)
	})
}

// reach are the nodes a new wire out of a node can lead to, in the order of
// the drawing: every node but itself and Start, where that way is not drawn.
func (b *board) reach(from *node) []*node {
	var out []*node
	for _, n := range b.inOrder() {
		if n == from || n.Kind == agentproto.FlowNodeStart {
			continue
		}
		if _, ok := b.wayOut(from, n.ID, b.leadsBack(from.ID, n.ID)); ok {
			out = append(out, n)
		}
	}
	return out
}

// wayAdd draws one more way out of the node without pulling a wire: a press
// names the nodes it can lead to, each with the exit that way leaves by. A
// node that stands before this one is a way back.
func (d *pen) wayAdd(c *ui.Context, b *board, n *node) {
	if len(b.reach(n)) == 0 {
		return
	}
	label, from := d.tx.FlowWayAdd(), n.ID
	add := ui.ButtonBase(c.Key("add-way")).Height(26).Padding(0, 6).Margin(0, 0, 0, -6).Radius(7).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Start).KeepFocus().FocusRing(false).Label(label)
	if kit.TouchHover(c, add) {
		add.Background(d.p.Hover)
	}
	add.Children(func() {
		kit.NewTabIcon.DrawView(c, 10, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
		d.line(c, label, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Shrink(0)
	})
	d.menu(c, add, "flow-way-add-"+from, label, func() []menuItem {
		a := b.node(from)
		if a == nil {
			return nil
		}
		var items []menuItem
		for _, to := range b.reach(a) {
			exit, _ := b.wayOut(a, to.ID, b.leadsBack(from, to.ID))
			items = append(items, menuItem{label: say(d.tx, to.Name), end: exitName(d.tx, a.FlowNode, exit), run: func() { d.ctl.connect(b, d.tx, from, to.ID) }})
		}
		return items
	})
}

// wayMark draws the mark and the name of an exit.
func (d *pen) wayMark(c *ui.Context, n *node, exit string, tone ui.Color) {
	ic := doneIcon
	if agentproto.FlowExitFails(exit) {
		ic = backIcon
	}
	ic.DrawView(c, 11, tone, sfsymbols.Medium, true).Shrink(0)
	d.line(c, exitName(d.tx, n.FlowNode, exit), kit.FontLabel, kit.WeightMedium, tone).Shrink(0)
}

// wayAlone says what a run does at an exit no wire leaves: where the node
// held, the Workflow ends there; where it did not, the work goes back to the
// node that plans or the nearest one that works, and without one the run
// asks the user.
func (d *pen) wayAlone(c *ui.Context, b *board, n *node, exit string) {
	words := d.tx.FlowWayEnds()
	if agentproto.FlowExitFails(exit) {
		to := ""
		if plan := b.graph.Plan(); exit == agentproto.FlowExitStuck && plan != n.ID {
			to = plan
		}
		if to == "" {
			to = b.graph.NearestWorker(n.ID)
		}
		words = d.tx.FlowWayAsks()
		if target := b.node(to); target != nil {
			words = d.tx.FlowWayAuto(say(d.tx, target.Name))
		}
	}
	ui.Row(c.Key("alone-" + exit)).FillWidth().Height(24).Gap(7).AlignItems(ui.Center).Children(func() {
		d.wayMark(c, n, exit, d.tones.Tertiary)
		d.line(c, "→", kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Shrink(0)
		d.line(c, words, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Grow(1).Basis(0).MinWidth(0)
	})
}

// wayRow is one wire out of the node. A press on its exit picks another, the
// cross cuts it, and a way back that is one of several says under it when it
// is taken.
func (d *pen) wayRow(c *ui.Context, b *board, n *node, w agentproto.FlowWire, exits []string, several bool) {
	to := b.node(w.To)
	back := agentproto.FlowExitFails(w.Exit)
	tone := d.tones.Secondary
	if back {
		tone = d.st.Pending.Mix(d.p.Text, .3)
	}
	id := w.ID
	ui.Column(c.Key(id)).FillWidth().Gap(3).Children(func() {
		ui.Row(c.Key("row")).FillWidth().Height(26).Gap(7).AlignItems(ui.Center).Children(func() {
			if len(exits) > 1 {
				name := exitName(d.tx, n.FlowNode, w.Exit)
				pick := ui.ButtonBase(c.Key("exit")).Height(22).Padding(0, 6).Margin(0, 0, 0, -6).Radius(7).Gap(6).AlignItems(ui.Center).Shrink(0).KeepFocus().FocusRing(false).
					Label(d.tx.FlowWayExit() + ": " + name)
				if kit.TouchHover(c, pick) {
					pick.Background(d.p.Hover)
				}
				pick.Children(func() {
					d.wayMark(c, n, w.Exit, tone)
					pickIcon.DrawView(c, 9, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
				})
				d.menu(c, pick, "flow-way-"+id, d.tx.FlowWayExit(), func() []menuItem {
					var items []menuItem
					for _, exit := range exits {
						items = append(items, menuItem{label: exitName(d.tx, n.FlowNode, exit), on: exit == w.Exit, run: func() { d.ctl.setExit(b, d.tx, id, exit) }})
					}
					return items
				})
			} else {
				d.wayMark(c, n, w.Exit, tone)
			}
			d.line(c, "→", kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Shrink(0)
			d.line(c, say(d.tx, to.Name), kit.FontLabel, kit.WeightRegular, d.p.Text).Grow(1).Basis(0).MinWidth(0)
			d.iconButton(c, "cut", crossIcon, 22, 9, d.tx.FlowWayCut(), d.tones.Tertiary).OnClick(func() { d.ctl.cutWire(b, d.tx, id) })
		})
		if back && (several || strings.TrimSpace(w.Why) != "") {
			ui.Row(c.Key("why")).FillWidth().Padding(0, 0, 2, 18).Children(func() {
				ui.Row(c.Key("box")).Grow(1).Basis(0).MinWidth(0).Height(28).Padding(0, 9).Radius(8).AlignItems(ui.Center).Background(d.p.Text.Alpha(.042)).Children(func() {
					d.entry("why:"+id, say(d.tx, w.Why), func(text string) {
						d.ctl.setWire(b, d.tx, id, func(w *agentproto.FlowWire) { w.Why = text })
					}, func(text *string) ui.Element {
						return d.oneLine(c, "in", text, d.tx.FlowFieldReason(), d.tx.FlowFieldReason(), false)
					})
				})
			})
		}
	})
}
