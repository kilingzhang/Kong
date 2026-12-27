package workflows

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The panel of a node shows its rule or its script under the words it was
// written from (docs/specs/workflows.md 3.6): the words first, the code
// folded under them, what a script may use as a short list, and what a trial
// came to. In a Workflow that can be changed the words are a field, a press
// has the code written from them, and another tries it.

// codeUI is what a canvas keeps of the rules and scripts in its panels, each
// by its place: the folded parts the user turned, what was tried, and the
// places whose code is being written.
type codeUI struct {
	turned  map[string]bool
	trials  map[string]*trial
	writing map[string]bool
}

// trial is a rule or a script being tried, and what it came to.
type trial struct {
	busy bool
	out  agentproto.FlowTried
	err  string
	stop func()
}

// The places of a node that carry code, or fold.
const (
	placeRule   = "rule"
	placeScript = "script"
	placeNeeded = "needed"
)

// placeKey names a place of a node.
func placeKey(node, place string) string { return node + "\n" + place }

// turn opens a folded part, or folds it again.
func (u *codeUI) turn(key string) {
	if u.turned == nil {
		u.turned = map[string]bool{}
	}
	if u.turned[key] = !u.turned[key]; !u.turned[key] {
		delete(u.turned, key)
	}
}

// fold is a quiet line that opens what stands under it, and reports whether
// that is open. def says it is open until the user folds it.
func (d *pen) fold(c *ui.Context, b *board, key, label, note string, def bool) bool {
	open := b.code.turned[key] != def
	row := ui.ButtonBase(c.Key("fold:"+key)).Height(kit.TouchReach(c, 24)).Padding(0, 6).Margin(0, 0, 0, -6).Radius(7).Gap(6).
		AlignItems(ui.Center).AlignSelf(ui.Start).MaxWidth(panelW - 26).KeepFocus().FocusRing(false).Label(label).AccessSelected(open)
	if kit.TouchHover(c, row) {
		row.Background(d.p.Hover)
	}
	row.OnClick(func() { b.code.turn(key) })
	row.Children(func() {
		mark := goIcon
		if open {
			mark = downIcon
		}
		mark.DrawView(c, 9, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
		d.line(c, label, kit.FontLabel, kit.WeightMedium, d.tones.Secondary).Shrink(0)
		if note != "" {
			d.line(c, note, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Shrink(1).MinWidth(0)
		}
	})
	return open
}

// under draws what a fold opens, softly.
func (d *pen) under(c *ui.Context, key string, open bool, body func()) {
	if !open {
		body = nil
	}
	kit.Reveal(c, "under:"+key, d.still, body)
}

// codeShown is code as it stands, to be read.
func (d *pen) codeShown(c *ui.Context, key any, code string) {
	ui.Column(c.Key(key)).FillWidth().Padding(8, 10).Radius(9).Background(d.p.Text.Alpha(.045)).Children(func() {
		d.text(c, code, kit.FontCaption, kit.WeightRegular, d.p.Text).Font(d.ctl.host.MonoFontFamily()).LineHeight(1.5).Selectable()
	})
}

// codeUnder shows code folded under its words. Code without words stands
// open: there is nothing else to read.
func (d *pen) codeUnder(c *ui.Context, b *board, key, words, code string) {
	if code == "" {
		return
	}
	if words == "" {
		d.codeShown(c, "code", code)
		return
	}
	open := d.fold(c, b, key, d.tx.FlowPanelCode(), "", false)
	d.under(c, key, open, func() { d.codeShown(c, "code", code) })
}

// ruleTitle names the rule of a node by what it decides.
func (d *pen) ruleTitle(n *node) string {
	if n.Kind == agentproto.FlowNodeEach {
		return d.tx.FlowPanelEachRule()
	}
	return d.tx.FlowPanelRule()
}

// panelCode shows the rule of a Branch or an Each, or the script of a
// Script node with what it may use.
func (d *pen) panelCode(c *ui.Context, b *board, n *node) {
	switch {
	case (n.Kind == agentproto.FlowNodeBranch || n.Kind == agentproto.FlowNodeEach) && n.Rule != nil:
		words := say(d.tx, n.Rule.Words)
		if words == "" && n.Rule.Rule == "" {
			return
		}
		d.part(c, "rule", d.ruleTitle(n), func() {
			if words != "" {
				d.text(c, words, kit.FontBody, kit.WeightRegular, d.p.Text).LineHeight(1.5).Selectable()
			}
			d.codeUnder(c, b, placeKey(n.ID, placeRule), words, n.Rule.Rule)
		})
	case n.Kind == agentproto.FlowNodeScript && n.Script != nil:
		s := n.Script
		if words := say(d.tx, s.Words); words != "" || s.Code != "" {
			d.part(c, "script", d.tx.FlowPanelScript(), func() {
				if words != "" {
					d.text(c, words, kit.FontBody, kit.WeightRegular, d.p.Text).LineHeight(1.5).Selectable()
				}
				d.codeUnder(c, b, placeKey(n.ID, placeScript), words, s.Code)
			})
		}
		d.part(c, "grants", d.tx.FlowPanelGrants(), func() { d.grantRows(c, b, n, false) })
	}
}

// grant is one thing a script may use.
type grant struct {
	// list is the list it stands in, with value its entry; a grant without a
	// list is one that is given or not.
	list, value string
	label       string
}

// The lists and the switches of what a script may use.
const (
	grantCommands  = "commands"
	grantAddresses = "addresses"
	grantSessions  = "sessions"
	grantFiles     = "files"
	grantTask      = "task"
	grantTell      = "tell"
)

// grants lists what a script may use, in the order the panel shows it.
func (d *pen) grants(g agentproto.FlowGrants) []grant {
	tx := d.tx
	var out []grant
	for _, v := range g.Commands {
		out = append(out, grant{grantCommands, v, tx.FlowGrantCommand()})
	}
	if g.Files {
		out = append(out, grant{grantFiles, "", tx.FlowGrantFiles()})
	}
	for _, v := range g.Addresses {
		out = append(out, grant{grantAddresses, v, tx.FlowGrantAddress()})
	}
	if g.Task {
		out = append(out, grant{grantTask, "", tx.FlowGrantTask()})
	}
	for _, v := range g.Sessions {
		out = append(out, grant{grantSessions, v, tx.FlowGrantSession()})
	}
	if g.Tell {
		out = append(out, grant{grantTell, "", tx.FlowGrantTell()})
	}
	return out
}

// dropGrant takes one thing away from what a script may use.
func dropGrant(g *agentproto.FlowGrants, it grant) {
	without := func(list []string) []string {
		return slices.DeleteFunc(slices.Clone(list), func(v string) bool { return v == it.value })
	}
	switch it.list {
	case grantCommands:
		g.Commands = without(g.Commands)
	case grantAddresses:
		g.Addresses = without(g.Addresses)
	case grantSessions:
		g.Sessions = without(g.Sessions)
	case grantFiles:
		g.Files = false
	case grantTask:
		g.Task = false
	case grantTell:
		g.Tell = false
	}
}

// granted reports whether a script may use a command, an address, or a
// session already.
func granted(g agentproto.FlowGrants, list, value string) bool {
	switch list {
	case grantCommands:
		return slices.Contains(g.Commands, value)
	case grantAddresses:
		return slices.Contains(g.Addresses, value)
	case grantSessions:
		return slices.Contains(g.Sessions, value)
	}
	return false
}

// addGrant gives a script one thing more to use.
func addGrant(g *agentproto.FlowGrants, list, value string) {
	with := func(all []string) []string { return append(slices.Clone(all), value) }
	switch list {
	case grantCommands:
		g.Commands = with(g.Commands)
	case grantAddresses:
		g.Addresses = with(g.Addresses)
	case grantSessions:
		g.Sessions = with(g.Sessions)
	case grantFiles:
		g.Files = true
	case grantTask:
		g.Task = true
	case grantTell:
		g.Tell = true
	}
}

// grantRows lists what the script of a node may use: nothing, unless it is
// granted. Where the Workflow can be changed, each can be taken away, and a
// press grants one more.
func (d *pen) grantRows(c *ui.Context, b *board, n *node, edit bool) {
	id := n.ID
	var have []grant
	if n.Script != nil {
		have = d.grants(n.Script.Grants)
	}
	set := func(fn func(g *agentproto.FlowGrants)) {
		d.ctl.setNode(b, d.tx, id, changedGrants, func(n *agentproto.FlowNode) {
			if n.Script == nil {
				n.Script = &agentproto.FlowScript{}
			}
			fn(&n.Script.Grants)
		})
	}
	if len(have) == 0 {
		d.text(c, d.tx.FlowGrantNothing(), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).LineHeight(1.45)
	}
	for i, it := range have {
		ui.Row(c.Key(i)).FillWidth().MinHeight(28).Padding(3, 4, 3, 10).Radius(9).Gap(8).AlignItems(ui.Center).Background(d.p.Text.Alpha(.042)).Children(func() {
			d.line(c, it.label, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Shrink(0)
			value := ui.Box(c.Key("value")).Grow(1).Basis(0).MinWidth(0)
			value.Children(func() {
				if it.value != "" {
					d.line(c, it.value, kit.FontLabel, kit.WeightRegular, d.p.Text).Font(d.ctl.host.MonoFontFamily())
				}
			})
			if edit {
				d.iconButton(c, "drop", crossIcon, 22, 9, d.tx.FlowFieldRemove(), d.tones.Tertiary).OnClick(func() { set(func(g *agentproto.FlowGrants) { dropGrant(g, it) }) })
			}
		})
	}
	if !edit {
		return
	}
	// What is granted by a word is written into a field that shows once its
	// kind was picked.
	adding := placeKey(id, "grant")
	lists := []struct{ list, hint string }{
		{grantCommands, d.tx.FlowFieldGrantCommand()}, {grantAddresses, d.tx.FlowFieldGrantAddress()}, {grantSessions, d.tx.FlowFieldGrantSession()},
	}
	for _, l := range lists {
		key := adding + ":" + l.list
		if !b.code.turned[key] {
			continue
		}
		ui.Row(c.Key("add:"+l.list)).FillWidth().Height(32).Padding(0, 10).Radius(9).Gap(8).AlignItems(ui.Center).Border(.5, d.p.Text.Alpha(.16)).Children(func() {
			kit.NewTabIcon.DrawView(c, 11, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
			d.adder("grant:"+l.list+":"+id, func(text string) {
				if cur := b.node(id); cur != nil && cur.Script != nil && granted(cur.Script.Grants, l.list, text) {
					return // it may use that already: no version for nothing
				}
				set(func(g *agentproto.FlowGrants) { addGrant(g, l.list, text) })
			}, func(text *string) ui.Element {
				return d.oneLine(c, "in", text, l.hint, l.hint, true).AutoFocus()
			})
		})
	}
	label := d.tx.FlowGrantAdd()
	add := ui.ButtonBase(c.Key("add-grant")).Height(26).Padding(0, 6).Margin(0, 0, 0, -6).Radius(7).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Start).KeepFocus().FocusRing(false).Label(label)
	if kit.TouchHover(c, add) {
		add.Background(d.p.Hover)
	}
	add.Children(func() {
		kit.NewTabIcon.DrawView(c, 10, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
		d.line(c, label, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Shrink(0)
	})
	d.ctl.host.AttachMenu(c, d.p, add, "flow-grant-add-"+id, label, func() []kit.ActionSheetItem {
		cur := b.node(id)
		var g agentproto.FlowGrants
		if cur != nil && cur.Script != nil {
			g = cur.Script.Grants
		}
		items := []kit.ActionSheetItem{}
		for _, l := range lists {
			key := adding + ":" + l.list
			items = append(items, kit.ActionSheetItem{Label: l.hint, Run: func() {
				if !b.code.turned[key] {
					b.code.turn(key)
				}
			}})
		}
		for _, sw := range []struct {
			list, label string
			on          bool
		}{{grantFiles, d.tx.FlowGrantFiles(), g.Files}, {grantTask, d.tx.FlowGrantTask(), g.Task}, {grantTell, d.tx.FlowGrantTell(), g.Tell}} {
			if !sw.on {
				items = append(items, kit.ActionSheetItem{Label: sw.label, Run: func() { set(func(g *agentproto.FlowGrants) { addGrant(g, sw.list, "") }) }})
			}
		}
		return items
	})
}

// area is a field of several lines over a text of the Workflow.
func (d *pen) area(c *ui.Context, key, shown, label, hint string, mono bool, keep func(string)) ui.Element {
	return d.entry(key, shown, keep, func(text *string) ui.Element {
		in := ui.TextAreaBase(c.Key(key), text).FillWidth().Lines(2, 14).Padding(8, 10).Radius(9).LineHeight(1.5).
			TextColor(d.p.Text).Background(d.p.Text.Alpha(.045)).Placeholder(hint).PlaceholderColor(d.tones.Tertiary).Label(label)
		if mono {
			return in.FontSize(kit.FontCaption).Font(d.ctl.host.MonoFontFamily())
		}
		return in.FontSize(kit.FontBody)
	})
}

// formCode is the rule of a Branch or an Each, or the script of a Script
// node, as fields: the words, the code folded under them, a press that has
// the code written from the words, and one that tries it.
func (d *pen) formCode(c *ui.Context, b *board, n *node) {
	id := n.ID
	script := n.Kind == agentproto.FlowNodeScript
	place, title, hint, words, code := placeRule, d.ruleTitle(n), d.tx.FlowFieldRule(), "", ""
	switch {
	case script:
		place, title, hint = placeScript, d.tx.FlowPanelScript(), d.tx.FlowFieldScript()
		if n.Script != nil {
			words, code = n.Script.Words, n.Script.Code
		}
	case n.Rule != nil:
		words, code = n.Rule.Words, n.Rule.Rule
	}
	if n.Kind == agentproto.FlowNodeEach {
		hint = d.tx.FlowFieldEachRule()
	}
	key := placeKey(id, place)
	set := func(what string, fn func(words, code *string)) {
		d.ctl.setNode(b, d.tx, id, what, func(n *agentproto.FlowNode) {
			if script {
				if n.Script == nil {
					n.Script = &agentproto.FlowScript{}
				}
				fn(&n.Script.Words, &n.Script.Code)
				return
			}
			if n.Rule == nil {
				n.Rule = &agentproto.FlowCondition{Kind: agentproto.FlowFactRule}
			}
			fn(&n.Rule.Words, &n.Rule.Rule)
		})
	}
	d.part(c, place, title, func() {
		d.area(c, "words:"+key, say(d.tx, words), title, hint, false, func(text string) {
			set(changedWords, func(words, _ *string) { *words = text })
		})
		d.codeActions(c, b, n, place, strings.TrimSpace(words) != "", strings.TrimSpace(code) != "")
		// Code that is not there yet has nothing to fold.
		open := d.fold(c, b, key, d.tx.FlowPanelCode(), "", false)
		d.under(c, key, open, func() {
			d.area(c, "code:"+key, code, d.tx.FlowPanelCode(), d.tx.FlowFieldCode(), true, func(text string) {
				set(changedCode, func(_, code *string) { *code = text })
			})
		})
		d.tried(c, b, n, place)
	})
	if script {
		d.part(c, "grants", d.tx.FlowPanelGrants(), func() { d.grantRows(c, b, n, true) })
	}
}

// codeActions are the presses under the words of a rule or a script: have
// the code written from them, and try what stands there.
func (d *pen) codeActions(c *ui.Context, b *board, n *node, place string, worded, coded bool) {
	id, key := n.ID, placeKey(n.ID, place)
	writing := b.code.writing[key]
	t := b.code.trials[key]
	ui.Row(c.Key("acts")).FillWidth().Gap(4).AlignItems(ui.Center).Margin(0, 0, 0, -6).Children(func() {
		word := d.tx.FlowWriteCode()
		if writing {
			word = d.tx.FlowWriting()
		}
		d.ghost(c, "write", codeIcon, word, d.tones.Secondary).Disabled(writing).OnClick(func() { d.ctl.writeCode(b, d.tx, id, place) })
		if t != nil && t.busy {
			d.ghost(c, "stop", stopIcon, d.tx.FlowTrying(), d.tones.Secondary).OnClick(func() { d.ctl.stopTrial(b, key) })
			return
		}
		if worded || coded {
			d.ghost(c, "try", playIcon, d.tx.FlowTry(), d.tones.Secondary).OnClick(func() { d.ctl.try(b, id, place) })
		}
	})
}

// flush keeps what stands in the fields of a place before something is done
// with it: a press on a button does not leave the field.
func (ctl *Controller) flush(key string) {
	for _, name := range []string{"words:" + key, "code:" + key} {
		if f := ctl.fields[name]; f != nil && f.keep != nil {
			f.leave()
		}
	}
}

// What a version says it changed, beside those of edit.go.
const (
	changedWords  = "Changed what a rule or a script is to do."
	changedCode   = "Changed the code of a rule or a script."
	changedGrants = "Changed what a script may use."
	changedExits  = "Changed the exits of a node."
)

// writeCode has the AI provider of the Workflow's computer write the code of
// a place from its words, and puts it under them. A script comes with what
// it has to be granted, which the panel lists.
func (ctl *Controller) writeCode(b *board, tx locales.Messages, id, place string) {
	key := placeKey(id, place)
	ctl.flush(key)
	n := b.node(id)
	if n == nil || !ctl.canEdit(b) || b.code.writing[key] {
		return
	}
	in := agentproto.FlowWrite{Template: b.key.template, Node: n.FlowNode, Script: place == placeScript, Cond: agentproto.FlowCondRule}
	if b.ed.draft {
		// The fields of the kind that is being written, as it names them.
		in.Fields = ctl.own.defs()
	}
	if b.code.writing == nil {
		b.code.writing = map[string]bool{}
	}
	b.code.writing[key] = true
	ctl.flows().Write(b.key.server, in, func(out agentproto.FlowWritten, err error) {
		delete(b.code.writing, key)
		if err != nil {
			ctl.host.QueueToast("error", tx.FlowWriteFailed(), ctl.host.FormatError(err))
			return
		}
		// What was written shows: nobody has to read it, and anybody can.
		if !b.code.turned[key] {
			b.code.turn(key)
		}
		if cur := b.node(id); cur == nil || sameCode(cur.FlowNode, out) {
			return // the words came to the code that stands there
		}
		ctl.setNode(b, tx, id, changedCode, func(n *agentproto.FlowNode) {
			switch {
			case out.Script != nil:
				// The words stay as the user has them now.
				if n.Script == nil {
					n.Script = &agentproto.FlowScript{Words: out.Script.Words}
				}
				n.Script.Code, n.Script.Grants = out.Script.Code, out.Script.Grants
			case out.Rule != "":
				if n.Rule == nil {
					n.Rule = &agentproto.FlowCondition{Kind: agentproto.FlowFactRule}
				}
				n.Rule.Rule = out.Rule
			}
		})
	})
}

// sameCode reports whether a node has the code that was written for it, with
// what it has to be granted.
func sameCode(n agentproto.FlowNode, out agentproto.FlowWritten) bool {
	if s := out.Script; s != nil {
		return n.Script != nil && n.Script.Code == s.Code && sameGrants(n.Script.Grants, s.Grants)
	}
	return n.Rule != nil && n.Rule.Rule == out.Rule
}

// sameGrants reports whether two scripts may use the same.
func sameGrants(g, w agentproto.FlowGrants) bool {
	return g.Files == w.Files && g.Task == w.Task && g.Tell == w.Tell &&
		slices.Equal(g.Commands, w.Commands) && slices.Equal(g.Addresses, w.Addresses) && slices.Equal(g.Sessions, w.Sessions)
}

// try has the Workflow's computer say what the rule or the script of a place
// would do: a rule over what its runs decided, a script once in the folder
// of the run that began last. Nothing of a run changes.
func (ctl *Controller) try(b *board, id, place string) {
	key := placeKey(id, place)
	ctl.flush(key)
	n := b.node(id)
	if t := b.code.trials[key]; n == nil || t != nil && t.busy {
		return
	}
	in := agentproto.FlowTry{Node: id, Template: b.key.template}
	switch {
	case place == placeScript:
		in.Script, in.Fields, in.Exits = n.Script, n.Fields, n.Exits
		if in.Script == nil {
			in.Script = &agentproto.FlowScript{}
		}
	case n.Rule != nil:
		in.Rule, in.Cond = n.Rule.Rule, agentproto.FlowCondRule
	}
	t := &trial{busy: true}
	if b.code.trials == nil {
		b.code.trials = map[string]*trial{}
	}
	b.code.trials[key] = t
	stop := ctl.flows().Try(b.key.server, in, func(out agentproto.FlowTried, err error) {
		t.busy, t.out = false, out
		if err != nil {
			t.err = ctl.host.FormatError(err)
		}
	})
	t.stop = stop
}

// stopTrial calls a trial off, and forgets what one came to.
func (ctl *Controller) stopTrial(b *board, key string) {
	if t := b.code.trials[key]; t != nil {
		if t.busy && t.stop != nil {
			t.stop()
		}
		delete(b.code.trials, key)
	}
}

// ruleWord says what a rule gave in the reader's words: the exit of a
// Branch by its name, yes or no, or the value as it is.
func (d *pen) ruleWord(n *node, raw string) string {
	text := raw
	var s string
	if json.Unmarshal([]byte(raw), &s) == nil {
		text = s
	}
	if n.Kind == agentproto.FlowNodeBranch {
		exits := agentproto.FlowExitsOf(n.FlowNode)
		switch {
		case slices.Contains(exits, text):
			return exitName(d.tx, n.FlowNode, text)
		case len(exits) > 0 && text == "true":
			return exitName(d.tx, n.FlowNode, exits[0])
		case len(exits) > 0 && text == "false":
			return exitName(d.tx, n.FlowNode, exits[len(exits)-1])
		}
	}
	switch text {
	case "true":
		return d.tx.FlowAnswerYes()
	case "false":
		return d.tx.FlowAnswerNo()
	}
	return text
}

// tried shows what the trial of a place came to: for a rule each time it
// would have decided, beside what was decided then; for a script what it
// left, and the calls it made.
func (d *pen) tried(c *ui.Context, b *board, n *node, place string) {
	key := placeKey(n.ID, place)
	t := b.code.trials[key]
	if t == nil || t.busy {
		return
	}
	tx := d.tx
	ui.Column(c.Key("tried")).FillWidth().Padding(8, 6, 8, 10).Radius(9).Gap(6).Background(d.p.Text.Alpha(.042)).Children(func() {
		ui.Row(c.Key("head")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			d.line(c, tx.FlowTried(), kit.FontCaption, kit.WeightMedium, d.tones.Tertiary).Grow(1).Basis(0).MinWidth(0)
			d.iconButton(c, "shut", crossIcon, 20, 8, tx.FlowTriedShut(), d.tones.Tertiary).OnClick(func() { d.ctl.stopTrial(b, key) })
		})
		ui.Column(c.Key("body")).FillWidth().Padding(0, 4, 0, 0).Gap(6).Children(func() {
			switch out := t.out; {
			case t.err != "":
				d.text(c, t.err, kit.FontLabel, kit.WeightRegular, d.p.Danger.Mix(d.p.Text, .35)).LineHeight(1.45).Selectable()
			case out.Failed != "":
				d.text(c, out.Failed, kit.FontLabel, kit.WeightRegular, d.p.Danger.Mix(d.p.Text, .35)).LineHeight(1.45).Selectable()
				d.stepRows(c, b, out.Steps)
			case place != placeScript:
				d.triedCases(c, n, out.Cases)
			default:
				exit := out.Exit
				if exit == "" {
					exit = agentproto.FlowExitOK
				}
				d.line(c, tx.FlowTriedExit(exitName(tx, n.FlowNode, exit)), kit.FontLabel, kit.WeightMedium, d.p.Text)
				if out.Text != "" {
					d.text(c, out.Text, kit.FontLabel, kit.WeightRegular, d.p.Text).LineHeight(1.45).MaxLines(12).Selectable()
				}
				d.results(c, out.Results)
				d.stepRows(c, b, out.Steps)
				if out.Log != "" {
					d.codeShown(c, "log", out.Log)
				}
			}
		})
	})
}

// triedCases lists what a rule gives each time it was tried on.
func (d *pen) triedCases(c *ui.Context, n *node, cases []agentproto.FlowTriedCase) {
	tx := d.tx
	if len(cases) == 0 {
		d.text(c, tx.FlowTriedNone(), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).LineHeight(1.45)
		return
	}
	for i, k := range cases {
		ui.Column(c.Key(i)).FillWidth().Gap(2).Children(func() {
			ui.Row(c.Key("row")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				when := tx.FlowTriedNow()
				if !k.Now {
					when = say(tx, k.Name)
					if k.Round > 1 {
						when += " · " + tx.FlowChipRound(k.Round)
					}
				}
				d.line(c, when, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Grow(1).Basis(0).MinWidth(0)
				if k.Err == "" {
					d.line(c, d.ruleWord(n, k.Gives), kit.FontLabel, kit.WeightMedium, d.p.Text).Shrink(1).MaxWidth(150)
				}
			})
			switch gives, was := d.ruleWord(n, k.Gives), d.ruleWord(n, k.Was); {
			case k.Err != "":
				d.text(c, k.Err, kit.FontCaption, kit.WeightRegular, d.p.Danger.Mix(d.p.Text, .35)).LineHeight(1.4).MaxLines(4)
			case k.Was != "" && was != gives:
				// It would have gone another way than it went.
				d.line(c, tx.FlowTriedWas(was), kit.FontCaption, kit.WeightRegular, d.st.Pending.Mix(d.p.Text, .4))
			}
		})
	}
}

// results lists the named results a script left.
func (d *pen) results(c *ui.Context, results map[string]string) {
	names := make([]string, 0, len(results))
	for name := range results {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		ui.Row(c.Key("result:" + name)).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
			d.line(c, name, kit.FontCaption, kit.WeightMedium, d.tones.Secondary).Font(d.ctl.host.MonoFontFamily()).Shrink(0).MaxWidth(110)
			d.text(c, results[name], kit.FontCaption, kit.WeightRegular, d.p.Text).Font(d.ctl.host.MonoFontFamily()).LineHeight(1.45).MaxLines(4).Grow(1).Basis(0).MinWidth(0).Selectable()
		})
	}
}

// stepWords writes a call of a script in a line: its name and what it was
// given.
func stepWords(s agentproto.FlowStep) string {
	args := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(s.Args), "["), "]")
	return s.Call + "(" + args + ")"
}

// stepRows lists the calls a script made: each with how it ended, the
// session it started, and what went wrong with it.
func (d *pen) stepRows(c *ui.Context, b *board, steps []agentproto.FlowStep) {
	for _, s := range steps {
		ui.Column(c.Key("step:" + strconv.Itoa(s.N))).FillWidth().Gap(2).Children(func() {
			ui.Row(c.Key("row")).FillWidth().MinHeight(20).Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Box(c.Key("mark")).Size(12, 14).Center().Shrink(0).Children(func() {
					switch {
					case s.Left:
						minusIcon.DrawView(c, 10, d.tones.Tertiary, sfsymbols.Medium, true)
					case s.Err != "":
						crossIcon.DrawView(c, 10, d.p.Danger, sfsymbols.Bold, true)
					case s.Ended:
						doneIcon.DrawView(c, 10, d.p.Success, sfsymbols.Bold, true)
					default:
						ui.Box(c.Key("dot")).Size(6, 6).Radius(3).Background(d.st.Running)
					}
				})
				tone := d.p.Text
				if s.Left {
					tone = d.tones.Secondary
				}
				d.line(c, stepWords(s), kit.FontCaption, kit.WeightRegular, tone).Font(d.ctl.host.MonoFontFamily()).Grow(1).Basis(0).MinWidth(0)
				switch {
				case s.Left:
					d.line(c, d.tx.FlowTriedLeft(), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Shrink(0)
				case s.Session != nil:
					ref := *s.Session
					d.iconButton(c, "open", chatIcon, 20, 11, d.tx.FlowOpenSession(), d.tones.Secondary).OnClick(func() {
						if !d.ctl.host.OpenChat(b.entry.ServerID, ref) {
							d.ctl.host.QueueToast("info", d.tx.FlowSessionGone(), "")
						}
					})
				}
			})
			if s.Err != "" {
				ui.Row(c.Key("err")).FillWidth().Padding(0, 0, 0, 19).Children(func() {
					d.text(c, s.Err, kit.FontCaption, kit.WeightRegular, d.p.Danger.Mix(d.p.Text, .35)).LineHeight(1.4).MaxLines(4).Selectable()
				})
			}
		})
	}
}

// visitSteps shows what the script of a node did in one of its passes: its
// calls, open while it runs, and the end of its log.
func (d *pen) visitSteps(c *ui.Context, b *board, v agentproto.FlowVisit) {
	if len(v.Steps) > 0 {
		key := placeKey(v.ID, "steps")
		open := d.fold(c, b, key, d.tx.FlowPanelSteps(), strconv.Itoa(len(v.Steps)), v.LeftMs == 0)
		d.under(c, key, open, func() {
			ui.Column(c.Key("steps")).FillWidth().Gap(3).Children(func() { d.stepRows(c, b, v.Steps) })
		})
	}
	if v.Log != "" {
		key := placeKey(v.ID, "log")
		open := d.fold(c, b, key, d.tx.FlowPanelLog(), "", false)
		d.under(c, key, open, func() { d.codeShown(c, "log", v.Log) })
	}
}

// exitID makes the ID of a new exit from its name: its letters and digits,
// or a number where it has none, and one no other exit of the node has.
func exitID(n agentproto.FlowNode, name string) string {
	base := slug(name, '-')
	taken := func(id string) bool {
		return id == "" || id == agentproto.FlowExitOK || id == agentproto.FlowExitNo || id == agentproto.FlowExitStuck ||
			slices.ContainsFunc(n.Exits, func(e agentproto.FlowExit) bool { return e.ID == id })
	}
	if !taken(base) {
		return base
	}
	if base == "" {
		base = "exit"
	}
	for i := 2; ; i++ {
		if id := fmt.Sprintf("%s-%d", base, i); !taken(id) {
			return id
		}
	}
}

// formExits are the exits a Branch parts into, and those a script names
// beside the two every script has: each can be renamed and taken away, with
// the wires that leave by it, and one more added.
func (d *pen) formExits(c *ui.Context, b *board, n *node) {
	id := n.ID
	d.part(c, "exits", d.tx.FlowPanelExits(), func() {
		for i, e := range n.Exits {
			exit := e.ID
			ui.Row(c.Key(exit)).FillWidth().Height(32).Padding(0, 4, 0, 10).Radius(9).Gap(8).AlignItems(ui.Center).Background(d.p.Text.Alpha(.042)).Children(func() {
				d.entry("exit:"+id+":"+exit, say(d.tx, e.Name), func(text string) {
					if text == "" {
						return
					}
					d.ctl.setNode(b, d.tx, id, changedExits, func(n *agentproto.FlowNode) {
						if i < len(n.Exits) && n.Exits[i].ID == exit {
							n.Exits = slices.Clone(n.Exits)
							n.Exits[i].Name = text
						}
					})
				}, func(text *string) ui.Element {
					return d.oneLine(c, "in", text, d.tx.FlowFieldExitName(), "", false)
				})
				d.iconButton(c, "drop", crossIcon, 22, 9, d.tx.FlowFieldRemove(), d.tones.Tertiary).OnClick(func() { d.ctl.dropExit(b, d.tx, id, exit) })
			})
		}
		ui.Row(c.Key("add")).FillWidth().Height(32).Padding(0, 10).Radius(9).Gap(8).AlignItems(ui.Center).Border(.5, d.p.Text.Alpha(.16)).Children(func() {
			kit.NewTabIcon.DrawView(c, 11, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
			d.adder("exit-add:"+id, func(text string) {
				d.ctl.setNode(b, d.tx, id, changedExits, func(n *agentproto.FlowNode) {
					n.Exits = append(slices.Clone(n.Exits), agentproto.FlowExit{ID: exitID(*n, text), Name: text})
				})
			}, func(text *string) ui.Element {
				return d.oneLine(c, "in", text, d.tx.FlowFieldExit(), d.tx.FlowFieldExit(), false)
			})
		})
	})
}

// dropExit takes an exit of a node away, with the wires that leave by it.
func (ctl *Controller) dropExit(b *board, tx locales.Messages, id, exit string) {
	ctl.change(b, tx, changedExits, func(d *agentproto.FlowDrawing) {
		for i := range d.Nodes {
			if n := &d.Nodes[i]; n.ID == id {
				n.Exits = slices.DeleteFunc(slices.Clone(n.Exits), func(e agentproto.FlowExit) bool { return e.ID == exit })
			}
		}
		d.Wires = slices.DeleteFunc(d.Wires, func(w agentproto.FlowWire) bool { return w.From == id && w.Exit == exit })
	})
}
