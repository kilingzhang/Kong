package workflows

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	// held says the field has the keyboard. adds says it adds something: it is
	// empty again once that is kept.
	held, adds bool
	// prose is the box of a longer text.
	prose kit.MarkdownField
	// gone forgets the field once nothing shows it.
	gone func()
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

// Close keeps what stands in a field that is no longer drawn: the user closed
// its panel, or went to another Workflow, with the text still in it.
func (f *field) Close() error {
	f.gone()
	f.hold(false)
	return nil
}

// hold keeps what the user wrote once the field lost the keyboard.
func (f *field) hold(focused bool) {
	was := f.held
	if f.held = focused; was && !focused {
		f.leave()
	}
}

// fieldFor is the field of a text of the Workflow. It shows what the Workflow
// has while the user does not write in it.
func (d *pen) fieldFor(key, shown string, keep func(string)) *field {
	ctl, f := d.ctl, live.Keep[field]("flow-field:"+key)
	if f.gone == nil {
		ctl.fields[key] = f
		f.gone = func() {
			if ctl.fields[key] == f {
				delete(ctl.fields, key)
			}
		}
	}
	f.keep = keep
	live.Sync(func() {
		if f.shown = shown; !f.held {
			f.text = shown
		}
	})
	return f
}

// entry draws a field over a text of the Workflow. build makes it around the
// text the user writes; keep takes that text when the user leaves the field, and
// when they press Return in it.
func (d *pen) entry(key, shown string, keep func(string), build func(text *ui.Signal[string]) *ui.TextInputElement) *ui.TextInputElement {
	f := d.fieldFor(key, shown, keep)
	el := build(live.Field(func() *string { return &f.text })).OnSubmit(f.leave)
	el.OnFocus(f.hold)
	ui.Watch(el.Focused, func(in, _ bool) { f.held = f.held || in }) // made with the keyboard in it
	return el
}

// adder is a field that adds what is written into it, and is empty again.
func (d *pen) adder(key string, keep func(string), build func(text *ui.Signal[string]) *ui.TextInputElement) {
	d.entry(key, "", keep, build)
	d.ctl.fields[key].adds = true
}

// prose is an entry for a text of more lines, formatted as it is written.
func (d *pen) prose(key, shown, label, hint string, keep func(string)) {
	f := d.fieldFor(key, shown, keep)
	box := ui.Column().Key(key).Style(wide, s.Padding(8, 10), s.Radius(9), s.Background(d.p.Text.Alpha(.045)))
	box.Children(func() {
		f.prose.Render(live.Field(func() *string { return &f.text }), kit.MarkdownFieldOpts{
			Theme: kit.MarkdownThemeOf(d.ctl.host, kit.MarkdownNotes, kit.FontBody), Label: label, Hint: hint, HintColor: d.tones.Tertiary,
			MinLines: 2, MaxLines: 14, Key: func(k editor.InputEvent) bool {
				if k.Key == ui.KeyEnter && k.Mods == ui.Cmd {
					f.leave()
					return true
				}
				return false
			},
		})
	})
	box.OnClick(f.prose.Focus).OnFocusLeave(func() { f.hold(false) })
	ui.Watch(f.prose.Focused, func(in, _ bool) { f.held = f.held || in })
}

// toggle is a switch that shows on, and hands over what the user turns it to.
func (d *pen) toggle(label string, on func() bool, set func(bool)) ui.Element {
	shown := live.Copy(on)
	return kit.SettingsSwitch(shown).Label(label).Style(stays).OnChange(func() { set(shown.Peek()) })
}

// oneLine is a field of one line as the panel draws it.
func (d *pen) oneLine(text *ui.Signal[string], label, hint string, mono bool) *ui.TextInputElement {
	in := ui.TextInputBase(text).Placeholder(hint)
	in.Style(takesRest, s.FontSize(kit.FontLabel), s.TextColor(d.p.Text), s.PlaceholderColor(d.tones.Tertiary)).Label(label)
	if mono {
		kit.AsTyped(in).Style(s.Font(d.ctl.host.MonoFontFamily()))
	}
	return in
}

// formName is the name of a node as a field in the head of its panel.
func (d *pen) formName(b *board, n *node) {
	id := n.ID
	d.entry("name:"+id, say(d.tx, n.Name), func(text string) {
		if text != "" {
			d.ctl.setNode(b, d.tx, id, changedName, func(n *agentproto.FlowNode) { n.Name = text })
		}
	}, func(text *ui.Signal[string]) *ui.TextInputElement {
		in := ui.TextInputBase(text)
		in.Label(d.tx.FlowFieldName()).Style(wide, s.Padding(2, 6), s.Margin(-2, -6), s.Radius(7), s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(d.p.Text), d.writes())
		return in
	})
}

// writes is the ground of a text that a press writes into where it stands.
func (d *pen) writes() s.Attr {
	return s.Of(kit.Hovered(s.Background(d.p.Text.Alpha(.04))), s.Focused(s.Background(d.p.Text.Alpha(.065))))
}

// formTold is what the node is told, and what has to hold, as fields.
func (d *pen) formTold(b *board, n *node) {
	id := n.ID
	if n.Kind == agentproto.FlowNodeAgent || n.Kind == agentproto.FlowNodeReview || n.Kind == agentproto.FlowNodeAsk {
		title, hint := d.tx.FlowPanelWork(), d.tx.FlowFieldWork()
		if n.Kind == agentproto.FlowNodeAsk {
			title, hint = d.tx.FlowPanelAsks(), d.tx.FlowFieldAsk()
		}
		d.part("work", title, func() {
			d.prose("work:"+id, say(d.tx, n.Work), title, hint, func(text string) {
				d.ctl.setNode(b, d.tx, id, changedWork, func(n *agentproto.FlowNode) { n.Work = text })
			})
		})
	}
	d.formWho(b, n)
	// A node of the user's own kind is filled in here and written in the
	// sheet of its kind. One whose kind this computer does not have is the
	// script it carries.
	kind, own := d.ctl.kindOf(b.kept(d), n.Own)
	switch {
	case own:
		d.formOwn(b, n, kind)
	case n.Kind == agentproto.FlowNodeBranch || n.Kind == agentproto.FlowNodeEach || n.Kind == agentproto.FlowNodeScript:
		d.formCode(b, n)
	}
	if !own && (n.Kind == agentproto.FlowNodeBranch || n.Kind == agentproto.FlowNodeScript) {
		d.formExits(b, n)
	}
	if !own && n.Kind == agentproto.FlowNodeScript {
		id := n.ID
		d.ghost("keep-own", kit.NewTabIcon, d.tx.FlowOwnKeepNode(), d.tones.Secondary).Style(s.AlignSelf(s.Start), s.Margin(-6, 0, 0, -6)).OnClick(func() { d.ctl.keepAsOwn(b, d.tx, id) })
	}
	if n.Kind == agentproto.FlowNodeCheck || n.Kind == agentproto.FlowNodeAgent || len(n.Holds) > 0 {
		d.formHolds(b, n)
	}
	d.formNeeded(b, n)
	if n.Kind == agentproto.FlowNodeAgent {
		d.formAsksFirst(b, n)
	}
}

// formNeeded says when the node is needed at all: the user says it, and a press
// takes it away again.
func (d *pen) formNeeded(b *board, n *node) {
	id, key, at := n.ID, placeKey(n.ID, "needed-add"), saidNeeded+n.ID
	if n.Needed != nil {
		delete(b.code.turned, key)
		d.part("needed", d.tx.FlowPanelNeeded(), func() {
			d.condRow(b, placeKey(id, placeNeeded), *n.Needed, condSeen{drop: func() {
				d.ctl.setNode(b, d.tx, id, changedHolds, func(n *agentproto.FlowNode) { n.Needed = nil })
			}})
		})
		return
	}
	if !d.ctl.canSay(b) || smallKind(n.Kind) {
		return
	}
	said := b.saidAt(at) != nil
	live.Show(func() bool { return said || b.code.turned[key] }, func() {
		d.part("needed", d.tx.FlowPanelNeeded(), func() {
			d.saysHere(b, at, d.tx.FlowSayNeeded(), agentproto.FlowDraw{For: agentproto.FlowDrawNeeded, Node: id})
		})
	}, func() {
		d.ghost("needed-add", kit.NewTabIcon, d.tx.FlowNeededAdd(), d.tones.Secondary).Style(s.AlignSelf(s.Start), s.Margin(-6, 0, 0, -6)).OnClick(func() { b.code.turn(key) })
	})
}

// formHolds lists what has to hold for the node. A command can be changed
// where it stands, under the words that say what it proves, and any condition
// can be taken away. One is added by saying it, or without a model by writing
// its command.
func (d *pen) formHolds(b *board, n *node) {
	id := n.ID
	set := func(fn func(holds []agentproto.FlowCondition) []agentproto.FlowCondition) {
		d.ctl.setNode(b, d.tx, id, changedHolds, func(n *agentproto.FlowNode) { n.Holds = fn(slices.Clone(n.Holds)) })
	}
	d.part("holds", d.tx.FlowPanelHolds(), func() {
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
			ui.Row().Key(i).Style(wide, s.MinHeight(32), s.Padding(3, 4, 3, 10), s.Radius(9), s.Gap(8), middle, s.Background(d.p.Text.Alpha(.042))).Children(func() {
				ui.Box().Style(square(14, 18)).Children(func() {
					if command {
						kit.TerminalIcon.DrawView(12, d.tones.Tertiary, sfsymbols.Medium, true)
						return
					}
					kit.RenderStatusDot(6, d.tones.Tertiary).Key("dot")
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
					}, func(text *ui.Signal[string]) *ui.TextInputElement {
						in := d.oneLine(text, d.tx.FlowFieldCommandLabel(), "", true)
						if means != "" {
							in.Style(s.FontSize(kit.FontCaption), s.TextColor(d.tones.Secondary))
						}
						return in
					})
				}
				switch {
				case means != "":
					ui.Column().Style(takesRest, s.Padding(3, 0), s.Gap(2)).Children(func() {
						d.text(means, kit.FontLabel, kit.WeightRegular, d.p.Text).Style(s.LineHeight(1.45))
						ui.Row().Style(wide).Children(proof)
					})
				case command:
					proof()
				default:
					d.text(condWords(d.tx, cond), kit.FontLabel, kit.WeightRegular, d.p.Text).Style(s.LineHeight(1.45), takesRest)
				}
				d.iconButton("drop", crossIcon, 22, 9, d.tx.FlowFieldRemove(), d.tones.Tertiary).OnClick(drop)
			})
		}
		if d.ctl.canSay(b) {
			d.saysHere(b, saidHolds+id, d.tx.FlowSayHolds(), agentproto.FlowDraw{For: agentproto.FlowDrawHolds, Node: id})
			return
		}
		// Named, for the keyboard to stay in it as a line comes in above.
		ui.Row().Key("add").Style(wide, s.Height(32), s.Padding(0, 10), s.Radius(9), s.Gap(8), middle, s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.16))).Children(func() {
			ui.Box().Style(square(14, 18)).Children(func() {
				kit.NewTabIcon.DrawView(11, d.tones.Tertiary, sfsymbols.Medium, true)
			})
			d.adder("add:"+id, func(text string) {
				set(func(holds []agentproto.FlowCondition) []agentproto.FlowCondition {
					return append(holds, agentproto.FlowCondition{Kind: agentproto.FlowFactCommand, Command: text})
				})
			}, func(text *ui.Signal[string]) *ui.TextInputElement {
				return d.oneLine(text, d.tx.FlowFieldCommand(), d.tx.FlowFieldCommand(), true)
			})
		})
		// The one fact a check of a plan most often wants, a press away.
		items := slices.ContainsFunc(n.Holds, func(c agentproto.FlowCondition) bool { return c.Kind == agentproto.FlowFactItems })
		if n.Kind == agentproto.FlowNodeCheck && !items {
			d.ghost("items", kit.NewTabIcon, d.tx.FlowFactItemsDone(), d.tones.Secondary).Style(s.AlignSelf(s.Start), s.Margin(0, 0, 0, -6)).OnClick(func() {
				set(func(holds []agentproto.FlowCondition) []agentproto.FlowCondition {
					return append(holds, agentproto.FlowCondition{Kind: agentproto.FlowFactItems, Words: "Every item of the plan is done"})
				})
			})
		}
	})
}

// formAsksFirst says whether the node does what cannot be undone, so that a
// run asks the user before it begins.
func (d *pen) formAsksFirst(b *board, n *node) {
	id, on := n.ID, n.Reaches
	value := live.Copy(func() bool {
		n := b.node(id)
		return n != nil && n.Reaches
	})
	tone := d.tones.Secondary
	if on {
		tone = d.st.Pending.Mix(d.p.Text, .4)
	}
	row := ui.Row().Style(wide, s.Padding(8, 10), s.Radius(9), s.Gap(10), middle, s.Background(d.p.Text.Alpha(.042)))
	if on {
		row.Style(s.Background(d.st.Pending.Alpha(.10)))
	}
	row.Children(func() {
		lockIcon.DrawView(13, tone, sfsymbols.Medium, true).Style(stays)
		ui.Column().Style(takesRest, s.Gap(2)).Children(func() {
			d.line(d.tx.FlowChipAsksFirst(), kit.FontLabel, kit.WeightMedium, d.p.Text)
			d.text(d.tx.FlowFieldAsksFirstHint(), kit.FontCaption, kit.WeightRegular, tone).Style(s.LineHeight(1.4))
		})
		kit.SettingsSwitch(value).Label(d.tx.FlowChipAsksFirst()).Style(stays).OnChange(func() {
			d.ctl.setNode(b, d.tx, id, changedAsks, func(n *agentproto.FlowNode) { n.Reaches = value.Peek() })
		})
	})
}

// formWays lists every exit of the node: the nodes it leads to, each with
// the exit it leaves by and, for a way back, the reason it is taken; and for
// an exit no wire leaves, what a run does by itself.
func (d *pen) formWays(b *board, n *node) {
	exits := agentproto.FlowExitsOf(n.FlowNode)
	if len(exits) == 0 {
		return
	}
	d.part("ways", d.tx.FlowPanelWays(), func() {
		for _, exit := range exits {
			ways := b.graph.Out(n.ID, exit)
			if len(ways) == 0 {
				d.wayAlone(b, n, exit)
			}
			for _, w := range ways {
				if b.node(w.To) != nil {
					d.wayRow(b, n, w, exits, len(ways) > 1)
				}
			}
		}
		d.wayAdd(b, n)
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
func (d *pen) wayAdd(b *board, n *node) {
	if len(b.reach(n)) == 0 {
		return
	}
	label, from := d.tx.FlowWayAdd(), n.ID
	add := ui.ButtonBase().Key("add-way").Style(s.Height(26), s.Padding(0, 6), s.Margin(0, 0, 0, -6), s.Radius(7), s.Gap(6), middle, s.AlignSelf(s.Start)).KeepFocus().FocusRing(false).Label(label)
	add.Style(kit.Hovered(s.Background(d.p.Hover)))
	add.Children(func() {
		kit.NewTabIcon.DrawView(10, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
		d.line(label, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(stays)
	})
	d.menu(add, "flow-way-add-"+from, label, func() []menuItem {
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
func (d *pen) wayMark(n *node, exit string, tone s.Color) {
	ic := doneIcon
	if agentproto.FlowExitFails(exit) {
		ic = backIcon
	}
	ic.DrawView(11, tone, sfsymbols.Medium, true).Style(stays)
	d.line(exitName(d.tx, n.FlowNode, exit), kit.FontLabel, kit.WeightMedium, tone).Style(stays)
}

// wayAlone says what a run does at an exit no wire leaves: where the node
// held, the Workflow ends there; where it did not, the work goes back to the
// node that plans or the nearest one that works, and without one the run
// asks the user.
func (d *pen) wayAlone(b *board, n *node, exit string) {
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
	ui.Row().Key("alone-"+exit).Style(wide, s.Height(24), s.Gap(7), middle).Children(func() {
		d.wayMark(n, exit, d.tones.Tertiary)
		d.line("→", kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(stays)
		d.line(words, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(takesRest)
	})
}

// wayRow is one wire out of the node. A press on its exit picks another, the
// cross cuts it, and a way back that is one of several says under it when it
// is taken.
func (d *pen) wayRow(b *board, n *node, w agentproto.FlowWire, exits []string, several bool) {
	to := b.node(w.To)
	back := agentproto.FlowExitFails(w.Exit)
	tone := d.tones.Secondary
	if back {
		tone = d.st.Pending.Mix(d.p.Text, .3)
	}
	id := w.ID
	ui.Column().Key(id).Style(wide, s.Gap(3)).Children(func() {
		ui.Row().Style(wide, s.Height(26), s.Gap(7), middle).Children(func() {
			if len(exits) > 1 {
				name := exitName(d.tx, n.FlowNode, w.Exit)
				pick := ui.ButtonBase().Key("exit").Style(s.Height(22), s.Padding(0, 6), s.Margin(0, 0, 0, -6), s.Radius(7), s.Gap(6), middle, stays).KeepFocus().FocusRing(false).
					Label(d.tx.FlowWayExit() + ": " + name)
				pick.Style(kit.Hovered(s.Background(d.p.Hover)))
				pick.Children(func() {
					d.wayMark(n, w.Exit, tone)
					pickIcon.DrawView(9, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
				})
				d.menu(pick, "flow-way-"+id, d.tx.FlowWayExit(), func() []menuItem {
					var items []menuItem
					for _, exit := range exits {
						items = append(items, menuItem{label: exitName(d.tx, n.FlowNode, exit), on: exit == w.Exit, run: func() { d.ctl.setExit(b, d.tx, id, exit) }})
					}
					return items
				})
			} else {
				d.wayMark(n, w.Exit, tone)
			}
			d.line("→", kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(stays)
			d.line(say(d.tx, to.Name), kit.FontLabel, kit.WeightRegular, d.p.Text).Style(takesRest)
			d.iconButton("cut", crossIcon, 22, 9, d.tx.FlowWayCut(), d.tones.Tertiary).OnClick(func() { d.ctl.cutWire(b, d.tx, id) })
		})
		if back && (several || strings.TrimSpace(w.Why) != "") {
			ui.Row().Style(wide, s.Padding(0, 0, 2, 18)).Children(func() {
				ui.Row().Style(takesRest, s.Height(28), s.Padding(0, 9), s.Radius(8), middle, s.Background(d.p.Text.Alpha(.042))).Children(func() {
					d.entry("why:"+id, say(d.tx, w.Why), func(text string) {
						d.ctl.setWire(b, d.tx, id, func(w *agentproto.FlowWire) { w.Why = text })
					}, func(text *ui.Signal[string]) *ui.TextInputElement {
						return d.oneLine(text, d.tx.FlowFieldReason(), d.tx.FlowFieldReason(), false)
					})
				})
			})
		}
	})
}
