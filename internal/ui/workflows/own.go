package workflows

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// A node of the user's own is a Script node kept under a name, with a mark
// and a few fields, for every Workflow of its computer
// (docs/specs/workflows.md 3.6). It stands first in the menu of kinds, is
// filled in in its node's panel, and is written in a sheet of its own: what
// it is to do in words, the code under them, a trial, what it may use, its
// fields, and its exits.

var (
	boltIcon  = icon("bolt", `<path d="M8.8 1.8L3.4 9.2h4l-.8 5 5.8-7.6h-4z"/>`)
	tagIcon   = icon("tag", `<path d="M2.4 2.4h5.2l6 6-5.2 5.2-6-6z"/><path d="M5.3 5.3h.1" stroke-width="1.9"/>`)
	boxIcon   = icon("shippingbox", `<path d="M8 1.8l5.4 3.1v6.2L8 14.2l-5.4-3.1V4.9z"/><path d="M2.8 5L8 8l5.2-3M8 8v6"/>`)
	docIcon   = icon("doc.text", `<path d="M4 1.9h5l3 3v9.2H4z"/><path d="M9 1.9v3h3M6.2 8.4h3.6M6.2 10.9h3.6"/>`)
	globeIcon = icon("globe", `<circle cx="8" cy="8" r="5.9"/><path d="M2.1 8h11.8M8 2.1c-2.2 1.8-2.2 10 0 11.8M8 2.1c2.2 1.8 2.2 10 0 11.8"/>`)
	linkIcon  = icon("link", `<path d="M6.9 9.1a2.9 2.9 0 0 0 4.1 0l1.9-1.9a2.9 2.9 0 0 0-4.1-4.1l-.8.8"/><path d="M9.1 6.9a2.9 2.9 0 0 0-4.1 0L3.1 8.8a2.9 2.9 0 0 0 4.1 4.1l.8-.8"/>`)
	keyIcon   = icon("key", `<circle cx="5.3" cy="10.7" r="2.9"/><path d="M7.4 8.6l5.8-5.8M10.8 5.2l1.8 1.8"/>`)
	bellIcon  = icon("bell", `<path d="M4.2 11V7.2a3.8 3.8 0 0 1 7.6 0V11l1.2 1.5H3z"/><path d="M6.7 14a1.4 1.4 0 0 0 2.6 0"/>`)
	flaskIcon = icon("flask", `<path d="M6.2 2h3.6M6.8 2v4.2l-3.5 6.1a1.1 1.1 0 0 0 1 1.7h7.4a1.1 1.1 0 0 0 1-1.7L9.2 6.2V2"/><path d="M5.2 10h5.6"/>`)
	sendIcon  = icon("paperplane", `<path d="M13.9 2.1L2.1 6.9l4.7 2 2 4.7z"/><path d="M6.8 8.9l3.3-3.3"/>`)
)

// markIcons are the marks of agentproto.FlowKindMarks as they are drawn.
var markIcons = map[string]kit.IconRef{
	"code": codeIcon, "bolt": boltIcon, "tag": tagIcon, "box": boxIcon, "doc": docIcon, "globe": globeIcon,
	"link": linkIcon, "key": keyIcon, "bell": bellIcon, "clock": clockIcon, "flask": flaskIcon, "send": sendIcon,
}

// markIcon is the mark a kind of node shows: its own, else that of a script.
func markIcon(mark string) kit.IconRef {
	if ic, ok := markIcons[mark]; ok {
		return ic
	}
	return codeIcon
}

// kindOf finds a kind of node of the user's own on a computer.
func (ctl *Controller) kindOf(server, id string) (agentproto.FlowKind, bool) {
	if id != "" {
		for _, k := range ctl.flows().Kinds(server) {
			if k.ID == id {
				return k, true
			}
		}
	}
	return agentproto.FlowKind{}, false
}

// takeKind gives a node what its kind has now: the script with what it may
// use, the exits it lacks, and what the fields it was not given hold at
// first. Its computer does the same when it keeps the Workflow. It reports
// whether that changed the node.
func takeKind(n *agentproto.FlowNode, k agentproto.FlowKind) bool {
	changed := n.Own != k.ID || n.Kind != agentproto.FlowNodeScript || n.Script == nil ||
		n.Script.Words != k.Script.Words || n.Script.Code != k.Script.Code || !sameGrants(n.Script.Grants, k.Script.Grants)
	sc := k.Script
	sc.Grants.Commands, sc.Grants.Addresses, sc.Grants.Sessions = slices.Clone(sc.Grants.Commands), slices.Clone(sc.Grants.Addresses), slices.Clone(sc.Grants.Sessions)
	n.Kind, n.Own, n.Script = agentproto.FlowNodeScript, k.ID, &sc
	exits := slices.Clone(n.Exits)
	for _, e := range k.Exits {
		if !slices.ContainsFunc(exits, func(o agentproto.FlowExit) bool { return o.ID == e.ID }) {
			exits, changed = append(exits, e), true
		}
	}
	n.Exits = exits
	fields := maps.Clone(n.Fields)
	for _, f := range k.Fields {
		if _, set := fields[f.ID]; !set {
			if fields == nil {
				fields = map[string]string{}
			}
			fields[f.ID], changed = f.Default, true
		}
	}
	n.Fields = fields
	return changed
}

// newOwnNode is a node of a kind of the user's own as it comes onto the
// canvas: called after its kind, with its fields as they are at first.
func newOwnNode(k agentproto.FlowKind) agentproto.FlowNode {
	n := agentproto.FlowNode{Kind: agentproto.FlowNodeScript, Name: k.Name}
	takeKind(&n, k)
	return n
}

// fieldName is what a field is called: its label, else its ID.
func fieldName(f agentproto.FlowField) string {
	if label := strings.TrimSpace(f.Label); label != "" {
		return label
	}
	return f.ID
}

// fieldKindName names what a field takes.
func fieldKindName(tx locales.Messages, kind string) string {
	switch kind {
	case agentproto.FlowFieldLines:
		return tx.FlowOwnFieldLines()
	case agentproto.FlowFieldChoice:
		return tx.FlowOwnFieldChoice()
	case agentproto.FlowFieldSwitch:
		return tx.FlowOwnFieldSwitch()
	}
	return tx.FlowOwnFieldText()
}

// formOwn is the panel of a node of the user's own kind in a Workflow that
// can be changed: its fields to fill in, then what its kind does and may
// use, which is changed for every node of the kind in the kind's sheet.
func (d *pen) formOwn(c *ui.Context, b *board, n *node, k agentproto.FlowKind) {
	id := n.ID
	set := func(field, value string) {
		d.ctl.setNode(b, d.tx, id, changedField, func(n *agentproto.FlowNode) {
			fields := maps.Clone(n.Fields)
			if fields == nil {
				fields = map[string]string{}
			}
			fields[field] = value
			n.Fields = fields
		})
	}
	if len(k.Fields) > 0 {
		d.part(c, "fields", d.tx.FlowOwnFields(), func() {
			for _, f := range k.Fields {
				d.formField(c, id, f, n.Fields, set)
			}
		})
	}
	// What the kind does now: a run takes it as it is when it starts.
	now := *n
	now.Script = &k.Script
	d.panelCode(c, b, &now)
	kind := k.ID
	d.ghost(c, "change-own", codeIcon, d.tx.FlowOwnChange(), d.tones.Secondary).AlignSelf(ui.Start).Margin(-6, 0, 0, -6).OnClick(func() { d.ctl.changeOwn(b, d.tx, kind) })
}

// formField is one field of a node of the user's own kind: a line, several
// lines, one of a few choices, or a switch.
func (d *pen) formField(c *ui.Context, id string, f agentproto.FlowField, values map[string]string, set func(field, value string)) {
	name, field := fieldName(f), f.ID
	value, given := values[field]
	if !given {
		value = f.Default
	}
	key := "ownf:" + id + ":" + field
	label := func() {
		d.line(c, name, kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
	}
	switch f.Kind {
	case agentproto.FlowFieldSwitch:
		ui.Row(c.Key(key)).FillWidth().MinHeight(32).Padding(4, 10).Radius(9).Gap(10).AlignItems(ui.Center).Background(d.p.Text.Alpha(.042)).Children(func() {
			d.line(c, name, kit.FontLabel, kit.WeightMedium, d.p.Text).Grow(1).Basis(0).MinWidth(0)
			on := value == agentproto.FlowFieldOn
			shown := on
			kit.SettingsSwitchKeyed(c.Key("switch"), &shown).Label(name).Shrink(0).OnChange(func() {
				if on {
					set(field, "")
				} else {
					set(field, agentproto.FlowFieldOn)
				}
			})
		})
	case agentproto.FlowFieldChoice:
		ui.Row(c.Key(key)).FillWidth().MinHeight(32).Gap(10).AlignItems(ui.Center).Children(func() {
			d.line(c, name, kit.FontLabel, kit.WeightMedium, d.tones.Secondary).Grow(1).Basis(0).MinWidth(0)
			word := value
			if word == "" {
				word = d.tx.FlowOwnChoose()
			}
			d.menu(c, d.choice(c, key, name, word), "flows-"+key, name, func() []menuItem {
				var items []menuItem
				for _, o := range f.Options {
					items = append(items, menuItem{label: o, on: o == value, run: func() { set(field, o) }})
				}
				return items
			})
		})
	case agentproto.FlowFieldLines:
		ui.Column(c.Key(key)).FillWidth().Gap(4).Children(func() {
			label()
			d.area(c, key, value, name, "", false, func(text string) { set(field, text) })
		})
	default:
		ui.Column(c.Key(key)).FillWidth().Gap(4).Children(func() {
			label()
			ui.Row(c.Key("box")).FillWidth().Height(32).Padding(0, 10).Radius(9).AlignItems(ui.Center).Background(d.p.Text.Alpha(.042)).Children(func() {
				d.entry(key, value, func(text string) { set(field, text) }, func(text *string) ui.Element {
					return d.oneLine(c, "in", text, name, "", false)
				})
			})
		})
	}
}

// panelFields shows what the fields of a node of the user's own kind hold,
// where nothing can be changed: under the names its kind gives them when
// this computer has the kind, else under their IDs.
func (d *pen) panelFields(c *ui.Context, b *board, n *node) {
	if len(n.Fields) == 0 {
		return
	}
	k, _ := d.ctl.kindOf(b.home(), n.Own)
	fields := slices.Clone(k.Fields)
	for _, id := range slices.Sorted(maps.Keys(n.Fields)) {
		if !slices.ContainsFunc(fields, func(f agentproto.FlowField) bool { return f.ID == id }) {
			fields = append(fields, agentproto.FlowField{ID: id})
		}
	}
	d.part(c, "fields", d.tx.FlowOwnFields(), func() {
		for _, f := range fields {
			value := n.Fields[f.ID]
			switch {
			case f.Kind == agentproto.FlowFieldSwitch && value == agentproto.FlowFieldOn:
				value = d.tx.FlowAnswerYes()
			case f.Kind == agentproto.FlowFieldSwitch:
				value = d.tx.FlowAnswerNo()
			case value == "":
				value = "–"
			}
			ui.Row(c.Key(f.ID)).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
				d.line(c, fieldName(f), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Width(96).Shrink(0)
				d.text(c, value, kit.FontLabel, kit.WeightRegular, d.p.Text).LineHeight(1.45).Grow(1).Basis(0).MinWidth(0).Selectable()
			})
		}
	})
}

// draftNode is the ID of the node a kind is written as in its sheet.
const draftNode = "~kind"

// fieldDraft is a field of a kind while it is written.
type fieldDraft struct {
	agentproto.FlowField
	// key tells the lines of the sheet apart, and options is the text the
	// choices are written as.
	key     int
	options string
}

// ownState is the sheet in which a node of the user's own is written.
type ownState struct {
	open bool
	// server keeps the kind, and kind is the kind as that computer has it; a
	// new one has no ID.
	server string
	kind   agentproto.FlowKind
	// into is the node of the canvas that becomes one of this kind once it is
	// kept, and menu where a new node goes when the sheet was opened from the
	// menu of kinds. over is the canvas the sheet was opened over.
	into string
	menu *kindMenu
	over *board
	// b holds the script as a node of its own, so that it is written, tried,
	// and granted like the script of any node.
	b                 *board
	name, about, mark string
	fields            []fieldDraft
	seq               int
	// asked says the user pressed "take out" and is asked whether they mean
	// it. tried says they pressed Keep: from then on the sheet says what the
	// kind still lacks, until it lacks nothing.
	busy, asked, tried bool
	err                string
	// said is what the user says it is to do, or to do otherwise.
	said ownSaid
}

// openOwn opens the sheet over a canvas with a script to start from.
func (ctl *Controller) openOwn(b *board, tx locales.Messages, st ownState, n agentproto.FlowNode) {
	if ctl.own.busy || !ctl.canEdit(b) {
		return
	}
	n = n.Clone()
	n.ID, n.Kind, n.Own, n.Off, n.Stage, n.X, n.Y = draftNode, agentproto.FlowNodeScript, "", false, "", 0, 0
	if n.Script == nil {
		n.Script = &agentproto.FlowScript{}
	}
	// A trial borrows the folder of the last run of the Workflow under the
	// sheet.
	st.b = newBoard(shown{server: b.key.server, template: b.key.template})
	st.b.ed.draft = true
	st.b.load(agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{n}}, tx)
	st.open, st.server, st.over = true, b.key.server, b
	for i := range st.fields {
		st.seq++
		st.fields[i].key = st.seq
	}
	ctl.own = st
}

// makeOwn opens the sheet for a new kind from the menu of kinds. text is
// what the user said it is to do.
func (ctl *Controller) makeOwn(b *board, tx locales.Messages, text string) {
	m := b.menu
	if m == nil {
		return
	}
	b.menu = nil
	text = strings.TrimSpace(text)
	n := agentproto.FlowNode{Script: &agentproto.FlowScript{}}
	if !ctl.writes(b) {
		n.Script.Words = text
	}
	ctl.openOwn(b, tx, ownState{menu: m, mark: agentproto.FlowKindMarks[0]}, n)
	ctl.sayOwn(tx, text)
}

// keepAsOwn opens the sheet for a Script node of the canvas, which becomes a
// node of the new kind once that is kept.
func (ctl *Controller) keepAsOwn(b *board, tx locales.Messages, id string) {
	ctl.flush(placeKey(id, placeScript))
	n := b.node(id)
	if n == nil {
		return
	}
	ctl.openOwn(b, tx, ownState{into: id, name: say(tx, n.Name), mark: agentproto.FlowKindMarks[0]}, n.FlowNode)
}

// changeOwn opens the sheet for a kind the computer has: its next version
// counts for every node of the kind.
func (ctl *Controller) changeOwn(b *board, tx locales.Messages, id string) {
	k, ok := ctl.kindOf(b.key.server, id)
	if !ok {
		return
	}
	st := ownState{kind: k, name: k.Name, about: k.About, mark: k.Mark}
	for _, f := range k.Fields {
		st.fields = append(st.fields, fieldDraft{FlowField: f, options: strings.Join(f.Options, ", ")})
	}
	ctl.openOwn(b, tx, st, agentproto.FlowNode{Script: &k.Script, Exits: k.Exits})
}

// shutOwn closes the sheet and calls off what it was trying.
func (ctl *Controller) shutOwn() {
	if st := &ctl.own; st.b != nil {
		ctl.stopTrial(st.b, placeKey(draftNode, placeScript))
	}
	ctl.own = ownState{}
}

// slug makes an ID from a name: its letters and digits, joined by sep where
// something else stood between them.
func slug(name string, sep byte) string {
	var sb strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			sb.WriteRune(r)
		case sb.Len() > 0 && sb.String()[sb.Len()-1] != sep:
			sb.WriteByte(sep)
		}
	}
	return strings.Trim(sb.String(), string(sep))
}

// defs are the fields of the kind as the sheet has them: those that were
// named, each with an ID of its own that a script can read it by. A field
// keeps the ID it had; a new one gets it from its name.
func (st *ownState) defs() []agentproto.FlowField {
	var out []agentproto.FlowField
	taken := func(id string) bool {
		return id == "" || slices.ContainsFunc(out, func(f agentproto.FlowField) bool { return f.ID == id }) ||
			slices.ContainsFunc(st.fields, func(f fieldDraft) bool { return f.ID == id })
	}
	for _, d := range st.fields {
		f := d.FlowField
		if f.Label = strings.Join(strings.Fields(f.Label), " "); f.Label == "" {
			continue
		}
		if f.ID == "" {
			base := slug(f.Label, '_')
			if base == "" || base[0] >= '0' && base[0] <= '9' {
				base = strings.TrimRight("field_"+base, "_")
			}
			f.ID = base
			for i := 2; taken(f.ID); i++ {
				f.ID = fmt.Sprintf("%s_%d", base, i)
			}
		}
		f.Options, f.Default = nil, strings.TrimSpace(f.Default)
		switch f.Kind {
		case agentproto.FlowFieldChoice:
			for _, o := range strings.FieldsFunc(d.options, func(r rune) bool { return r == ',' || r == '，' || r == '、' || r == '\n' }) {
				if o = strings.TrimSpace(o); o != "" && !slices.Contains(f.Options, o) {
					f.Options = append(f.Options, o)
				}
			}
			// One of the choices is picked at first: the first, unless the
			// field had another.
			if !slices.Contains(f.Options, f.Default) {
				f.Default = ""
				if len(f.Options) > 0 {
					f.Default = f.Options[0]
				}
			}
		case agentproto.FlowFieldSwitch:
			if f.Default != agentproto.FlowFieldOn {
				f.Default = ""
			}
		}
		out = append(out, f)
	}
	return out
}

// handed gives the script that is being written the fields the sheet has, as
// a node of the kind would hand them to it at first.
func (st *ownState) handed() {
	n := st.b.node(draftNode)
	if n == nil {
		return
	}
	var fields map[string]string
	for _, f := range st.defs() {
		if fields == nil {
			fields = map[string]string{}
		}
		fields[f.ID] = f.Default
	}
	n.Fields = fields
	for i := range st.b.drawing.Nodes {
		st.b.drawing.Nodes[i].Fields = fields
	}
}

// keepOwn keeps the kind the sheet has on its computer. The node of the
// canvas it was made from becomes one of it; one made from the menu of kinds
// comes onto the canvas; and the nodes of a kind that was changed take its
// new version.
func (ctl *Controller) keepOwn(tx locales.Messages) {
	st := &ctl.own
	if st.busy || st.b == nil {
		return
	}
	// What stands in a field counts, though a press on the button did not
	// leave it.
	for key, f := range ctl.fields {
		if strings.Contains(key, draftNode) && f.keep != nil {
			f.leave()
		}
	}
	n := st.b.node(draftNode)
	if n == nil || st.locked() {
		return // its script is only now written from the words that were left
	}
	if text := st.said.text; !st.written() && ctl.writes(st.b) && strings.TrimSpace(text) != "" {
		ctl.sayOwn(tx, text) // the sentence was not sent yet
		return
	}
	if st.tried, st.err = true, ""; st.lacks(tx) != "" {
		return
	}
	k := st.kind
	k.Name, k.About, k.Mark = strings.Join(strings.Fields(st.name), " "), strings.Join(strings.Fields(st.about), " "), st.mark
	k.Script, k.Exits, k.Fields = *n.Script, slices.Clone(n.Exits), st.defs()
	st.busy = true
	into, menu, over := st.into, st.menu, st.over
	ctl.flows().SaveKind(st.server, k, func(kept agentproto.FlowKind, err error) {
		st.busy = false
		if err != nil {
			st.err = ctl.host.FormatError(err)
			return
		}
		ctl.shutOwn()
		b := ctl.board
		if b == nil || b != over || !ctl.canEdit(b) {
			return // the page shows something else by now
		}
		switch {
		case into != "":
			ctl.setNode(b, tx, into, changedKept, func(n *agentproto.FlowNode) { takeKind(n, kept) })
		case menu != nil:
			b.menu = menu
			ctl.putNode(b, tx, newOwnNode(kept))
		default:
			stale := false
			for _, n := range b.drawing.Nodes {
				if n.Own == kept.ID {
					probe := n.Clone()
					stale = stale || takeKind(&probe, kept)
				}
			}
			if stale {
				ctl.change(b, tx, changedKind, func(d *agentproto.FlowDrawing) {
					for i := range d.Nodes {
						if d.Nodes[i].Own == kept.ID {
							takeKind(&d.Nodes[i], kept)
						}
					}
				})
			}
		}
	})
}

// lacks says what the kind still needs before it can be kept: a name, code,
// and something to choose from in every field that is a choice.
func (st *ownState) lacks(tx locales.Messages) string {
	n := st.b.node(draftNode)
	switch {
	case strings.TrimSpace(st.name) == "":
		return tx.FlowOwnNoName()
	case n == nil || n.Script == nil || strings.TrimSpace(n.Script.Code) == "":
		return tx.FlowOwnNoCode()
	}
	for _, f := range st.defs() {
		if f.Kind == agentproto.FlowFieldChoice && len(f.Options) == 0 {
			return tx.FlowOwnNoOptions(f.Label)
		}
	}
	return ""
}

// dropOwn takes the kind of the sheet out of the menu of kinds. Nodes made
// from it keep the script they carry.
func (ctl *Controller) dropOwn() {
	st := &ctl.own
	if st.busy || st.kind.ID == "" {
		return
	}
	st.busy, st.err = true, ""
	ctl.flows().DeleteKind(st.server, st.kind.ID, func(err error) {
		st.busy = false
		if err != nil {
			st.err, st.asked = ctl.host.FormatError(err), false
			return
		}
		ctl.shutOwn()
	})
}

// ownDialog is the sheet of a node of the user's own: its name, the words
// about it, and its mark; what it is to do, written, tried, and granted as
// the script of any node; its fields; and its exits.
func (d *pen) ownDialog(c *ui.Context) {
	ctl, st := d.ctl, &d.ctl.own
	shut := func() {
		if !st.busy {
			ctl.shutOwn()
		}
	}
	d.dialog(c, "flows-own", &st.open, 560, shut, func(maxH float32) {
		if st.b == nil {
			return
		}
		n := st.b.node(draftNode)
		if n == nil || !ctl.canEdit(st.b) {
			shut() // its computer went out of reach
			return
		}
		st.handed()
		keep := func() { ctl.keepOwn(d.tx) }
		c.OnShortcut(ui.Cmd, ui.KeyEnter, keep)
		ui.Row(c.Key("head")).FillWidth().Padding(14, 12, 4, 18).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			markIcon(st.mark).DrawView(c, 15, d.tones.Secondary, markIcon(st.mark).Weight, true).Shrink(0)
			d.line(c, d.tx.FlowOwnTitle(), kit.FontHeading, kit.WeightStrong, d.p.Text).Grow(1).Basis(0).MinWidth(0)
			d.iconButton(c, "close", crossIcon, 24, 10, d.tx.FlowCancel(), d.tones.Secondary).OnClick(shut)
		})
		ui.Scroll(c.Key("body")).FillWidth().MaxHeight(max(200, maxH-110)).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c.Key("col")).FillWidth().Padding(8, 18, 16, 18).Gap(14).Children(func() {
				d.ownBody(c, n)
			})
		})
		// What Keep found missing stands only while it is missing; what the
		// computer said stands until Keep is pressed again.
		said := st.err
		if st.tried && said == "" {
			said = st.lacks(d.tx)
		}
		if said != "" {
			d.text(c, said, kit.FontLabel, kit.WeightRegular, d.p.Danger).Margin(0, 18, 10, 18).LineHeight(1.4)
		}
		ui.Box(c.Key("line")).FillWidth().Height(0.5).Background(d.p.Text.Alpha(.10)).Shrink(0)
		ui.Row(c.Key("foot")).FillWidth().Padding(10, 12, 10, 12).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			cancel := func(run func()) {
				kit.PageGhostButton(c, "cancel", d.p, d.tx.FlowCancel(), func() {
					d.line(c, d.tx.FlowCancel(), kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
				}).Disabled(st.busy).OnClick(run)
			}
			if st.asked {
				// Taking it out is asked once more, where the button stood.
				d.text(c, d.tx.FlowOwnDropAsk(st.kind.Name), kit.FontLabel, kit.WeightRegular, d.p.Text).LineHeight(1.4).Margin(0, 0, 0, 6).Grow(1).Basis(0).MinWidth(0)
				cancel(func() { st.asked = false })
				kit.PageSolidButton(c, "drop", d.p, d.tx.FlowOwnDropYes(), 28, kit.FontLabel, false).Disabled(st.busy).OnClick(ctl.dropOwn)
				return
			}
			if st.kind.ID != "" {
				d.ghost(c, "drop-ask", trashIcon, d.tx.FlowOwnDrop(), d.tones.Secondary).Disabled(st.busy).OnClick(func() { st.asked = true })
			}
			ui.Box(c.Key("room")).Grow(1).Basis(0).MinWidth(0)
			cancel(shut)
			kit.PageSolidButton(c, "keep", d.p, d.tx.FlowOwnKeep(), 28, kit.FontLabel, false).Disabled(st.locked()).OnClick(keep)
		})
	})
	if !st.open && st.b != nil && !st.busy {
		ctl.shutOwn() // closed by a press beside it, or pulled down
	}
}

// ownNames are the name of the kind, the words about it that the menu of
// kinds shows, and its mark.
func (d *pen) ownNames(c *ui.Context) {
	st := &d.ctl.own
	box := func(key string, text *string, label string, size float32) ui.Element {
		return ui.TextInputBase(c.Key(key), text).FillWidth().Height(kit.TouchReach(c, 32)).Padding(0, 10).Radius(9).FontSize(size).TextColor(d.p.Text).
			Background(d.p.Text.Alpha(.045)).Placeholder(label).PlaceholderColor(d.tones.Tertiary).Label(label).Disabled(st.locked())
	}
	ui.Column(c.Key("names")).FillWidth().Gap(6).Children(func() {
		name := box("name", &st.name, d.tx.FlowFieldName(), kit.FontBody)
		if !d.touch && st.name == "" && st.kind.ID == "" && !d.ctl.writes(st.b) {
			// A new one is named first. A sheet of a phone raises no keyboard
			// as it opens.
			name.AutoFocus()
		}
		box("about", &st.about, d.tx.FlowOwnAbout(), kit.FontLabel)
		ui.Row(c.Key("marks")).FillWidth().Gap(2).Wrap().AlignItems(ui.Center).Margin(2, 0, 0, -4).Children(func() {
			for i, m := range agentproto.FlowKindMarks {
				on := markIcon(st.mark) == markIcon(m)
				tone := d.tones.Tertiary
				b := ui.ButtonBase(c.Key(m)).Size(kit.TouchReach(c, 30), kit.TouchReach(c, 30)).Radius(8).Center().KeepFocus().FocusRing(false).Label(d.tx.FlowOwnMark(i + 1))
				switch {
				case on:
					tone = d.p.Text
					b.Background(d.p.Text.Alpha(.09))
				case kit.TouchHover(c, b):
					b.Background(d.p.Hover)
				}
				b.OnClick(func() { st.mark = m })
				b.Children(func() { markIcon(m).DrawView(c, 15, tone, markIcon(m).Weight, true) })
			}
		})
	})
}

// ownFields are the fields of the kind: what whoever uses a node of it fills
// in, and its script reads.
func (d *pen) ownFields(c *ui.Context) {
	st := &d.ctl.own
	line := func(key string, text *string, hint string) ui.Element {
		return ui.TextInputBase(c.Key(key), text).Grow(1).Basis(0).MinWidth(0).Height(kit.TouchReach(c, 30)).Padding(0, 9).Radius(8).FontSize(kit.FontLabel).TextColor(d.p.Text).
			Background(d.p.Text.Alpha(.05)).Placeholder(hint).PlaceholderColor(d.tones.Tertiary).Label(hint).Disabled(st.locked())
	}
	d.part(c, "fields", d.tx.FlowOwnFields(), func() {
		d.text(c, d.tx.FlowOwnFieldsNote(), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).LineHeight(1.45)
		for i := range st.fields {
			f := &st.fields[i]
			key := f.key
			ui.Column(c.Key(key)).FillWidth().Padding(6).Radius(10).Gap(6).Background(d.p.Text.Alpha(.035)).Children(func() {
				ui.Row(c.Key("top")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					line("label", &f.Label, d.tx.FlowOwnFieldLabel())
					pick := fmt.Sprintf("own-field-%d", key)
					d.menu(c, d.choice(c, pick, d.tx.FlowOwnFieldKind(), fieldKindName(d.tx, f.Kind)), "flows-"+pick, d.tx.FlowOwnFieldKind(), func() []menuItem {
						var items []menuItem
						for _, kind := range []string{agentproto.FlowFieldText, agentproto.FlowFieldLines, agentproto.FlowFieldChoice, agentproto.FlowFieldSwitch} {
							was := f.Kind == kind || f.Kind == "" && kind == agentproto.FlowFieldText
							items = append(items, menuItem{label: fieldKindName(d.tx, kind), on: was, run: func() {
								if !was {
									f.Kind, f.Default = kind, ""
								}
							}})
						}
						return items
					})
					d.iconButton(c, "drop", crossIcon, 22, 9, d.tx.FlowFieldRemove(), d.tones.Tertiary).OnClick(func() {
						st.fields = slices.DeleteFunc(st.fields, func(o fieldDraft) bool { return o.key == key })
					})
				})
				switch f.Kind {
				case agentproto.FlowFieldSwitch:
					ui.Row(c.Key("first")).FillWidth().MinHeight(30).Padding(0, 4, 0, 9).Gap(10).AlignItems(ui.Center).Children(func() {
						d.line(c, d.tx.FlowOwnFieldOn(), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Grow(1).Basis(0).MinWidth(0)
						on := f.Default == agentproto.FlowFieldOn
						shown := on
						kit.SettingsSwitchKeyed(c.Key("on"), &shown).Label(d.tx.FlowOwnFieldOn()).Shrink(0).OnChange(func() {
							f.Default = ""
							if !on {
								f.Default = agentproto.FlowFieldOn
							}
						})
					})
				case agentproto.FlowFieldChoice:
					ui.Row(c.Key("first")).FillWidth().Children(func() { line("options", &f.options, d.tx.FlowOwnFieldOptions()) })
				default:
					ui.Row(c.Key("first")).FillWidth().Children(func() { line("default", &f.Default, d.tx.FlowOwnFieldFirst()) })
				}
			})
		}
		d.ghost(c, "add-field", kit.NewTabIcon, d.tx.FlowOwnFieldAdd(), d.tones.Secondary).AlignSelf(ui.Start).Margin(0, 0, 0, -6).Disabled(st.locked()).OnClick(func() {
			st.seq++
			st.fields = append(st.fields, fieldDraft{key: st.seq})
		})
	})
}
