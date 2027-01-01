package workflows

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The panel of a node shows its rule or its script under the words it was
// written from (docs/specs/workflows.md 3.6): the words first, the code
// folded under them, what a script may use as a short list, and what a trial
// came to. In a Workflow that can be changed the words are a field, a press
// has the code written from them, and another tries it.

// codeUI is what a canvas keeps of the rules and scripts in its panels, each
// by its place: the folded parts the user turned, what was tried, the places
// whose code is being written, and those no code can do.
type codeUI struct {
	turned  map[string]bool
	trials  map[string]*trial
	writing map[string]bool
	cannot  map[string]cannot
}

// cannot is why no code can do what the words of a place ask for: it goes with
// those words, and is gone with them.
type cannot struct{ words, why string }

// cannotAt is why no code can do what a place asks for now, "" else.
func (u *codeUI) cannotAt(key, words string) string {
	if at := u.cannot[key]; at.words == strings.TrimSpace(words) {
		return at.why
	}
	return ""
}

// trial is a rule or a script being tried, and what it came to.
type trial struct {
	busy bool
	// quiet says that nobody asked for it: it shows only what it came to.
	quiet bool
	out   agentproto.FlowTried
	err   string
	stop  func()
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

// folding is a quiet line that opens what stands under it. open says that it is
// open until the user folds it, and gap is the room between the two.
type folding struct {
	key, label, note string
	open             bool
	gap              float32
	// hides has it show nothing for now, unfolded or not.
	hides func() bool
}

func (d *pen) fold(b *board, f folding, body func()) {
	open := live.Of(func() bool { return b.code.turned[f.key] != f.open })
	ui.Column().Style(wide, s.Gap(f.gap)).Children(func() {
		ui.ButtonBase().Key("fold:"+f.key).Style(s.Height(kit.TouchReach(24)), s.Padding(0, 6), s.Margin(0, 0, 0, -6), s.Radius(7), s.Gap(6), middle, s.AlignSelf(s.Start), s.MaxWidth(panelW-26), kit.Hovered(s.Background(d.p.Hover))).
			KeepFocus().FocusRing(false).Label(f.label).AccessSelected(open).OnClick(func() { b.code.turn(f.key) }).
			Children(func() {
				ui.Show(open, func() {
					downIcon.DrawView(9, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
				}, func() {
					goIcon.DrawView(9, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
				})
				d.line(f.label, kit.FontLabel, kit.WeightMedium, d.tones.Secondary).Style(stays)
				if f.note != "" {
					d.line(f.note, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(gives)
				}
			})
		live.Else(&f.hides, false)
		kit.Reveal("under:"+f.key, d.still, func() bool { return open() && !f.hides() }, body)
	})
}

// codeShown is code as it stands, to be read.
func (d *pen) codeShown(code string) {
	ui.Column().Style(wide, s.Padding(8, 10), s.Radius(9), s.Background(d.p.Text.Alpha(.045))).Children(func() {
		d.text(code, kit.FontCaption, kit.WeightRegular, d.p.Text).Style(s.Font(d.ctl.host.MonoFontFamily()), s.LineHeight(1.5)).Selectable()
	})
}

// codeUnder shows code folded under its words, gap below them. Code without
// words stands open: there is nothing else to read.
func (d *pen) codeUnder(b *board, key, words, code string, gap float32) {
	switch {
	case code == "":
	case words == "":
		d.codeShown(code)
	default:
		d.fold(b, folding{key: key, label: d.tx.FlowPanelCode(), gap: gap}, func() { d.codeShown(code) })
	}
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
func (d *pen) panelCode(b *board, n *node) {
	show := func(place, words, code string) {
		if words != "" {
			d.text(words, kit.FontBody, kit.WeightRegular, d.p.Text).Style(s.LineHeight(1.5)).Selectable()
		}
		d.codeUnder(b, placeKey(n.ID, place), words, code, partGap)
	}
	switch {
	case (n.Kind == agentproto.FlowNodeBranch || n.Kind == agentproto.FlowNodeEach) && n.Rule != nil:
		if words := say(d.tx, n.Rule.Words); words != "" || n.Rule.Rule != "" {
			d.part("rule", d.ruleTitle(n), func() { show(placeRule, words, n.Rule.Rule) })
		}
	case n.Kind == agentproto.FlowNodeScript && n.Script != nil:
		if words := say(d.tx, n.Script.Words); words != "" || n.Script.Code != "" {
			d.part("script", d.tx.FlowPanelScript(), func() { show(placeScript, words, n.Script.Code) })
		}
		d.part("grants", d.tx.FlowPanelGrants(), func() { d.grantRows(b, n, false) })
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
func (d *pen) grantRows(b *board, n *node, edit bool) {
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
		d.text(d.tx.FlowGrantNothing(), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(s.LineHeight(1.45))
	}
	for i, it := range have {
		ui.Row().Key(i).Style(wide, s.MinHeight(28), s.Padding(3, 4, 3, 10), s.Radius(9), s.Gap(8), middle, s.Background(d.p.Text.Alpha(.042))).Children(func() {
			d.line(it.label, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(stays)
			ui.Box().Style(takesRest).Children(func() {
				if it.value != "" {
					d.line(it.value, kit.FontLabel, kit.WeightRegular, d.p.Text).Style(s.Font(d.ctl.host.MonoFontFamily()))
				}
			})
			if edit {
				d.iconButton("drop", crossIcon, 22, 9, d.tx.FlowFieldRemove(), d.tones.Tertiary).OnClick(func() { set(func(g *agentproto.FlowGrants) { dropGrant(g, it) }) })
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
		live.Show(func() bool { return b.code.turned[adding+":"+l.list] }, func() {
			ui.Row().Key("add:"+l.list).Style(wide, s.Height(32), s.Padding(0, 10), s.Radius(9), s.Gap(8), middle, s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.16))).Children(func() {
				kit.NewTabIcon.DrawView(11, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
				d.adder("grant:"+l.list+":"+id, func(text string) {
					if cur := b.node(id); cur != nil && cur.Script != nil && granted(cur.Script.Grants, l.list, text) {
						return // it may use that already: no version for nothing
					}
					set(func(g *agentproto.FlowGrants) { addGrant(g, l.list, text) })
				}, func(text *ui.Signal[string]) *ui.TextInputElement {
					in := d.oneLine(text, l.hint, l.hint, true)
					in.AutoFocus()
					return in
				})
			})
		})
	}
	label := d.tx.FlowGrantAdd()
	add := ui.ButtonBase().Key("add-grant").Style(s.Height(26), s.Padding(0, 6), s.Margin(0, 0, 0, -6), s.Radius(7), s.Gap(6), middle, s.AlignSelf(s.Start), kit.Hovered(s.Background(d.p.Hover))).KeepFocus().FocusRing(false).Label(label)
	add.Children(func() {
		kit.NewTabIcon.DrawView(10, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
		d.line(label, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(stays)
	})
	d.menu(add, "flow-grant-add-"+id, label, func() []menuItem {
		cur := b.node(id)
		var g agentproto.FlowGrants
		if cur != nil && cur.Script != nil {
			g = cur.Script.Grants
		}
		items := []menuItem{}
		for _, l := range lists {
			key := adding + ":" + l.list
			items = append(items, menuItem{label: l.hint, run: func() {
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
				items = append(items, menuItem{label: sw.label, run: func() { set(func(g *agentproto.FlowGrants) { addGrant(g, sw.list, "") }) }})
			}
		}
		return items
	})
}

// area is a field of several lines over a text of the Workflow.
func (d *pen) area(key, shown, label, hint string, mono bool, keep func(string)) *ui.TextAreaElement {
	f := d.fieldFor(key, shown, keep)
	in := ui.TextAreaBase(live.Field(func() *string { return &f.text })).Lines(2, 14).Placeholder(hint)
	written := s.Of(s.FontSize(kit.FontBody))
	if mono {
		kit.AsTyped(in)
		written = s.Of(s.FontSize(kit.FontCaption), s.Font(d.ctl.host.MonoFontFamily()))
	}
	in.Key(key).Style(wide, s.Padding(8, 10), s.Radius(9), s.LineHeight(1.5), s.TextColor(d.p.Text), s.Background(d.p.Text.Alpha(.045)), s.PlaceholderColor(d.tones.Tertiary), written).Label(label).OnFocus(f.hold)
	return in
}

// formCode is the rule of a Branch or an Each, or the script of a Script
// node, as fields: the words, the code folded under them, a press that has
// the code written from the words, and one that tries it.
func (d *pen) formCode(b *board, n *node) {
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
	d.part(place, title, func() {
		d.area("words:"+key, say(d.tx, words), title, hint, false, func(text string) {
			set(changedWords, func(words, _ *string) { *words = text })
			if text != "" && d.ctl.writes(b) {
				d.ctl.writeCode(b, d.tx, id, place)
			}
		}).OnTextKey(func(k ui.TextKey) bool {
			// Return sends the words as in every field that takes a sentence.
			if k.Key != ui.KeyEnter || k.Mods != 0 || kit.UsesTouchControls() || !d.ctl.writes(b) {
				return false
			}
			if f := d.ctl.fields["words:"+key]; f.wrote() || strings.TrimSpace(f.text) != "" && strings.TrimSpace(code) == "" {
				d.ctl.sendWords(b, d.tx, id, place)
			}
			return true
		})
		d.codeActions(b, n, place, strings.TrimSpace(words) != "", strings.TrimSpace(code) != "")
		// Code that is not there yet has nothing to fold.
		d.fold(b, folding{key: key, label: d.tx.FlowPanelCode(), gap: partGap}, func() {
			d.area("code:"+key, code, d.tx.FlowPanelCode(), d.tx.FlowFieldCode(), true, func(text string) {
				set(changedCode, func(_, code *string) { *code = text })
			})
		})
		d.tried(b, n, place)
	})
	if script {
		d.part("grants", d.tx.FlowPanelGrants(), func() { d.grantRows(b, n, true) })
	}
}

// writes reports whether the code of a rule or a script is written by itself
// once its words are: its computer has a model for that.
func (ctl *Controller) writes(b *board) bool {
	return ctl.canEdit(b) && ctl.flows().CanChoose([]string{b.key.server})
}

// codeWork is what stands under the words of a rule or a script.
type codeWork struct {
	// writes says that a model writes the code by itself, and writing that it
	// does now. trying says that the code is being tried.
	writes, writing, trying bool
	// wrote says that there are words nobody sent yet, with the caret still
	// behind them, and cannot why no code can do what the words ask for.
	wrote  bool
	cannot string
}

func (d *pen) codeWork(b *board, n *node, key string) codeWork {
	t, f := b.code.trials[key], d.ctl.fields["words:"+key]
	now := codeWork{writes: d.ctl.writes(b), writing: b.code.writing[key], trying: t != nil && t.busy, cannot: b.code.cannotAt(key, codeWords(n.FlowNode))}
	now.wrote = now.writes && f != nil && f.held && f.wrote() && strings.TrimSpace(f.text) != ""
	return now
}

// codeActions are the presses under the words of a rule or a script: have the
// code written, or once more where that happens by itself, and try what stands
// there.
func (d *pen) codeActions(b *board, n *node, place string, worded, coded bool) {
	id, key := n.ID, placeKey(n.ID, place)
	live.From(func() codeWork { return d.codeWork(b, n, key) }, func(now codeWork) {
		switch {
		case now.writing:
			ui.Row().Style(wide, s.MinHeight(26), s.Gap(8), middle).Children(func() {
				kit.RenderPixelStateDot(7, d.st.Running, d.st.Running.Mix(white, .3), true, d.still)
				d.line(d.tx.FlowWriting(), kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
			})
			return
		case now.writes && !worded && !coded && !now.wrote:
			return // the words are all it takes
		case now.cannot != "" && !coded && !now.wrote:
			d.codeCannot(b, n, now.cannot)
			return
		}
		ui.Row().Style(wide, s.Gap(4), middle, s.Margin(0, 0, 0, -6)).Children(func() {
			word := d.tx.FlowWriteCode()
			if now.writes && coded {
				word = d.tx.FlowWriteAgain()
			}
			// The caret stays in the words: leaving them would send them already.
			d.ghost("write", codeIcon, word, d.tones.Secondary).KeepFocus().OnClick(func() { d.ctl.sendWords(b, d.tx, id, place) })
			switch {
			case now.trying:
				d.ghost("stop", stopIcon, d.tx.FlowTrying(), d.tones.Secondary).OnClick(func() { d.ctl.stopTrial(b, key) })
			case worded || coded:
				d.ghost("try", playIcon, d.tx.FlowTry(), d.tones.Secondary).OnClick(func() { d.ctl.try(b, id, place, false) })
			}
		})
	})
}

// codeCannot says why no code can do what the words ask for, with the press that
// makes the node one that can.
func (d *pen) codeCannot(b *board, n *node, why string) {
	d.text(why, kit.FontLabel, kit.WeightRegular, d.st.Pending.Mix(d.p.Text, .4)).Style(s.LineHeight(1.45)).Selectable()
	if n.Kind == agentproto.FlowNodeEach || !d.takesSaying(b, n) {
		return // nothing takes the place of a list
	}
	at := saying{at: saidNode + n.ID, in: agentproto.FlowDraw{For: agentproto.FlowDrawJudge, Node: n.ID, Words: say(d.tx, codeWords(n.FlowNode))}}
	d.ghostWord("change", d.tx.FlowCannotChange(), d.p.Text).Style(s.AlignSelf(s.Start), s.Margin(0, 0, 0, -6)).
		Disabled(live.Of(b.saysBusy)).OnClick(func() { d.ctl.say(b, d.tx, at) })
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

// sendWords has the code written from the words as they stand in their field.
// Keeping them does that by itself where a model is in reach.
func (ctl *Controller) sendWords(b *board, tx locales.Messages, id, place string) {
	if f := ctl.fields["words:"+placeKey(id, place)]; f != nil && f.wrote() && ctl.writes(b) {
		f.leave()
		return
	}
	ctl.writeCode(b, tx, id, place)
}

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
		in.Fields, in.Everywhere = ctl.own.defs(), true
	} else {
		in.ProjectID, in.Everywhere = ctl.worksIn(b)
	}
	in.Language = tx.DateLanguage()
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
		if !ctl.writes(b) && !b.code.turned[key] {
			b.code.turn(key) // the user asked for it: it shows
		}
		if now := ctl.board; now != nil && now.key == b.key && !b.ed.draft {
			b = now // the user went elsewhere meanwhile, and came back
		}
		cur := b.node(id)
		if cur == nil {
			return
		}
		if ctl.writes(b) && codeWords(cur.FlowNode) != codeWords(in.Node) {
			ctl.writeCode(b, tx, id, place) // the words went on meanwhile
			return
		}
		if out.Cannot != "" {
			// Code that does something else must not stand under these words:
			// it would decide, and nobody would know by what.
			if b.code.cannot == nil {
				b.code.cannot = map[string]cannot{}
			}
			b.code.cannot[key] = cannot{words: codeWords(in.Node), why: out.Cannot}
			if out.Script = nil; in.Script {
				out.Script = &agentproto.FlowScript{}
			}
		}
		if sameCode(cur.FlowNode, out) {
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
			case out.Rule != "" || out.Cannot != "":
				if n.Rule == nil {
					n.Rule = &agentproto.FlowCondition{Kind: agentproto.FlowFactRule}
				}
				n.Rule.Rule = out.Rule
			}
		})
		// A rule only reads: what it would have decided says more than its code.
		if out.Rule != "" && ctl.writes(b) {
			ctl.try(b, id, place, true)
		}
	})
}

// codeWords are the words the rule or the script of a node is written from.
func codeWords(n agentproto.FlowNode) string {
	switch {
	case n.Kind == agentproto.FlowNodeScript && n.Script != nil:
		return strings.TrimSpace(n.Script.Words)
	case n.Kind != agentproto.FlowNodeScript && n.Rule != nil:
		return strings.TrimSpace(n.Rule.Words)
	}
	return ""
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
// of the run that began last. Nothing of a run changes. quiet says that nobody
// asked for it.
func (ctl *Controller) try(b *board, id, place string, quiet bool) {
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
		in.ProjectID, _ = ctl.worksIn(b)
	}
	t := &trial{busy: true, quiet: quiet}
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
	if said := ""; json.Unmarshal([]byte(raw), &said) == nil {
		text = said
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
func (d *pen) tried(b *board, n *node, place string) {
	key := placeKey(n.ID, place)
	live.From(func() *trial {
		if t := b.code.trials[key]; t != nil && !t.busy {
			return t
		}
		return nil
	}, func(t *trial) {
		if t != nil {
			d.triedOf(b, n, place, t)
		}
	})
}

// triedOf shows one that is over.
func (d *pen) triedOf(b *board, n *node, place string, t *trial) {
	d.picks(t.out.Picks)
	if t.quiet && t.err == "" && t.out.Failed == "" && len(t.out.Cases) == 0 {
		return
	}
	tx := d.tx
	ui.Column().Style(wide, s.Padding(8, 6, 8, 10), s.Radius(9), s.Gap(6), s.Background(d.p.Text.Alpha(.042))).Children(func() {
		ui.Row().Style(wide, s.Gap(6), middle).Children(func() {
			d.line(tx.FlowTried(), kit.FontCaption, kit.WeightMedium, d.tones.Tertiary).Style(takesRest)
			d.iconButton("shut", crossIcon, 20, 8, tx.FlowTriedShut(), d.tones.Tertiary).OnClick(func() { d.ctl.stopTrial(b, placeKey(n.ID, place)) })
		})
		ui.Column().Style(wide, s.Padding(0, 4, 0, 0), s.Gap(6)).Children(func() {
			wrong := func(words string) {
				d.text(words, kit.FontLabel, kit.WeightRegular, d.p.Danger.Mix(d.p.Text, .35)).Style(s.LineHeight(1.45)).Selectable()
			}
			switch out := t.out; {
			case t.err != "":
				wrong(t.err)
			case out.Failed != "":
				wrong(out.Failed)
				d.stepRows(b, out.Steps)
			case place != placeScript:
				d.triedCases(b, n, out.Cases)
			default:
				d.line(tx.FlowTriedExit(exitName(tx, n.FlowNode, cmp.Or(out.Exit, agentproto.FlowExitOK))), kit.FontLabel, kit.WeightMedium, d.p.Text)
				if out.Text != "" {
					d.text(out.Text, kit.FontLabel, kit.WeightRegular, d.p.Text).Style(s.LineHeight(1.45), s.MaxLines(12)).Selectable()
				}
				d.results(out.Results)
				d.stepRows(b, out.Steps)
				if out.Log != "" {
					d.codeShown(out.Log)
				}
			}
		})
	})
}

// picks says which files of the project a rule looks at: what it took the words
// for, before a run goes by it.
func (d *pen) picks(at *agentproto.FlowPicks) {
	switch {
	case at == nil:
	case at.Files == 0:
		d.text(d.tx.FlowPicksNone(at.Project), kit.FontLabel, kit.WeightRegular, d.st.Pending.Mix(d.p.Text, .4)).Style(s.LineHeight(1.45)).Selectable()
	default:
		var places []string
		for _, p := range at.Places {
			places = append(places, strings.TrimSuffix(p, "/"))
		}
		said := strings.Join(places, d.tx.FlowPicksBetween())
		if at.More {
			said += " …"
		}
		d.text(d.tx.FlowPicks(at.Files, at.Project, said), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).
			Style(s.LineHeight(1.45)).Selectable()
	}
}

// casesShown is how many times a rule was tried on show before the user asks
// for the others.
const casesShown = 4

// triedCases lists what a rule gives each time it was tried on.
func (d *pen) triedCases(b *board, n *node, cases []agentproto.FlowTriedCase) {
	tx := d.tx
	if len(cases) == 0 {
		d.text(tx.FlowTriedNone(), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(s.LineHeight(1.45))
		return
	}
	more, key := len(cases)-casesShown, placeKey(n.ID, "cases")
	if more > 0 && !live.Read(func() bool { return b.code.turned[key] }) {
		cases = cases[:casesShown]
	} else {
		more = 0
	}
	for i, k := range cases {
		ui.Column().Key(i).Style(wide, s.Gap(2)).Children(func() {
			ui.Row().Style(wide, s.Gap(8), middle).Children(func() {
				when := tx.FlowTriedNow()
				if !k.Now {
					when = say(tx, k.Name)
					if k.Round > 1 {
						when += " · " + tx.FlowChipRound(k.Round)
					}
				}
				d.line(when, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(takesRest)
				if k.Err == "" {
					d.line(d.ruleWord(n, k.Gives), kit.FontLabel, kit.WeightMedium, d.p.Text).Style(s.Shrink(1), s.MaxWidth(150))
				}
			})
			switch gives, was := d.ruleWord(n, k.Gives), d.ruleWord(n, k.Was); {
			case k.Err != "":
				d.text(k.Err, kit.FontCaption, kit.WeightRegular, d.p.Danger.Mix(d.p.Text, .35)).Style(s.LineHeight(1.4), s.MaxLines(4))
			case k.Was != "" && was != gives:
				// It would have gone another way than it went.
				d.line(tx.FlowTriedWas(was), kit.FontCaption, kit.WeightRegular, d.st.Pending.Mix(d.p.Text, .4))
			}
		})
	}
	if more > 0 {
		d.ghost("more", downIcon, tx.FlowTriedMore(more), d.tones.Secondary).Style(s.AlignSelf(s.Start), s.Margin(0, 0, 0, -6)).OnClick(func() { b.code.turn(key) })
	}
}

// results lists the named results a script left.
func (d *pen) results(results map[string]string) {
	names := make([]string, 0, len(results))
	for name := range results {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		ui.Row().Key("result:"+name).Style(wide, s.Gap(8), s.Align(s.Start)).Children(func() {
			d.line(name, kit.FontCaption, kit.WeightMedium, d.tones.Secondary).Style(s.Font(d.ctl.host.MonoFontFamily()), stays, s.MaxWidth(110))
			d.text(results[name], kit.FontCaption, kit.WeightRegular, d.p.Text).Style(s.Font(d.ctl.host.MonoFontFamily()), s.LineHeight(1.45), s.MaxLines(4), takesRest).Selectable()
		})
	}
}

// stepRows lists the calls a script made: each with how it ended, the
// session it started, and what went wrong with it.
func (d *pen) stepRows(b *board, steps []agentproto.FlowStep) {
	for _, it := range steps {
		ui.Column().Key("step:"+strconv.Itoa(it.N)).Style(wide, s.Gap(2)).Children(func() {
			ui.Row().Style(wide, s.MinHeight(20), s.Gap(7), middle).Children(func() {
				ui.Box().Style(square(12, 14)).Children(func() {
					switch {
					case it.Left:
						minusIcon.DrawView(10, d.tones.Tertiary, sfsymbols.Medium, true)
					case it.Err != "":
						crossIcon.DrawView(10, d.p.Danger, sfsymbols.Bold, true)
					case it.Ended:
						doneIcon.DrawView(10, d.p.Success, sfsymbols.Bold, true)
					default:
						kit.RenderStatusDot(6, d.st.Running).Key("dot")
					}
				})
				tone := d.p.Text
				if it.Left {
					tone = d.tones.Secondary
				}
				d.line(d.stepWords(it), kit.FontLabel, kit.WeightRegular, tone).Style(takesRest)
				switch {
				case it.Left:
					d.line(d.tx.FlowTriedLeft(), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Style(stays)
				case it.Session != nil:
					ref := *it.Session
					d.iconButton("open", chatIcon, 20, 11, d.tx.FlowOpenSession(), d.tones.Secondary).OnClick(func() {
						d.ctl.host.OpenChat(b.entry.ServerID, ref)
					})
				}
			})
			if it.Err != "" {
				ui.Row().Style(wide, s.Padding(0, 0, 0, 19)).Children(func() {
					d.text(it.Err, kit.FontCaption, kit.WeightRegular, d.p.Danger.Mix(d.p.Text, .35)).Style(s.LineHeight(1.4), s.MaxLines(4)).Selectable()
				})
			}
		})
	}
}

// visitSteps shows what the script of a node did in one of its passes: its
// calls, open while it runs, and the end of its log.
func (d *pen) visitSteps(b *board, v agentproto.FlowVisit) {
	if len(v.Steps) > 0 {
		d.fold(b, folding{key: placeKey(v.ID, "steps"), label: d.tx.FlowPanelSteps(), note: strconv.Itoa(len(v.Steps)), open: v.LeftMs == 0, gap: partGap}, func() {
			ui.Column().Style(wide, s.Gap(3)).Children(func() { d.stepRows(b, v.Steps) })
		})
	}
	if v.Log != "" {
		d.fold(b, folding{key: placeKey(v.ID, "log"), label: d.tx.FlowPanelLog(), gap: partGap}, func() { d.codeShown(v.Log) })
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
func (d *pen) formExits(b *board, n *node) {
	id := n.ID
	d.part("exits", d.tx.FlowPanelExits(), func() {
		for i, e := range n.Exits {
			exit := e.ID
			ui.Row().Key(exit).Style(wide, s.Height(32), s.Padding(0, 4, 0, 10), s.Radius(9), s.Gap(8), middle, s.Background(d.p.Text.Alpha(.042))).Children(func() {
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
				}, func(text *ui.Signal[string]) *ui.TextInputElement {
					return d.oneLine(text, d.tx.FlowFieldExitName(), "", false)
				})
				d.iconButton("drop", crossIcon, 22, 9, d.tx.FlowFieldRemove(), d.tones.Tertiary).OnClick(func() { d.ctl.dropExit(b, d.tx, id, exit) })
			})
		}
		ui.Row().Style(wide, s.Height(32), s.Padding(0, 10), s.Radius(9), s.Gap(8), middle, s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.16))).Children(func() {
			kit.NewTabIcon.DrawView(11, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
			d.adder("exit-add:"+id, func(text string) {
				d.ctl.setNode(b, d.tx, id, changedExits, func(n *agentproto.FlowNode) {
					n.Exits = append(slices.Clone(n.Exits), agentproto.FlowExit{ID: exitID(*n, text), Name: text})
				})
			}, func(text *ui.Signal[string]) *ui.TextInputElement {
				return d.oneLine(text, d.tx.FlowFieldExit(), d.tx.FlowFieldExit(), false)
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
