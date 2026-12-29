package workflows

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// A node of the user's own is said, not filled in: a model writes its name, its
// fields, its script, and its exits from a sentence, and changes them at
// another (docs/specs/workflows.md 3.6). All of it stands folded under the
// sentence, to be read and changed by hand. Without a model the sheet is what
// is folded there.

// ownSaid is what the user says of the kind in the sheet.
type ownSaid struct {
	draft
	// now is the sentence a model works on, and why says why nothing came of
	// the last one.
	now, why string
}

// written reports whether the sheet has a node to read by now.
func (st *ownState) written() bool {
	n := st.b.node(draftNode)
	return n != nil && n.Script != nil && strings.TrimSpace(n.Script.Code) != ""
}

// locked reports whether what the sheet has is being kept or written.
func (st *ownState) locked() bool {
	return st.busy || st.said.now != "" || st.b != nil && st.b.code.writing[placeKey(draftNode, placeScript)]
}

// sayOwn has a model write the kind of the sheet as the user says it, or change
// what the sheet has.
func (ctl *Controller) sayOwn(tx locales.Messages, words string) {
	st := &ctl.own
	words = strings.TrimSpace(words)
	if st.b == nil || st.locked() || words == "" || !ctl.writes(st.b) {
		return
	}
	n := st.b.node(draftNode)
	if n == nil {
		return
	}
	in := agentproto.FlowWrite{Template: st.b.key.template, Words: words, Language: tx.DateLanguage()}
	told := words
	if st.written() {
		in.Own = &agentproto.FlowKind{Name: st.name, About: st.about, Mark: st.mark, Script: *n.Script, Exits: slices.Clone(n.Exits), Fields: st.defs()}
		if was := strings.TrimSpace(n.Script.Words); was != "" {
			told = was + "\n" + words
		}
	}
	sheet := st.b
	st.said.now, st.said.why, st.said.text = words, "", ""
	ctl.flows().Write(st.server, in, func(out agentproto.FlowWritten, err error) {
		st := &ctl.own
		if st.b != sheet || st.said.now == "" {
			return // the sheet was shut, or this was called off
		}
		st.said.now = ""
		if err != nil || out.Kind == nil {
			// The words come back into the field: nobody writes them twice.
			st.said.text, st.said.why = words, tx.FlowWriteNone()
			if err != nil {
				st.said.why = ctl.host.FormatError(err)
			}
			return
		}
		st.fill(ctl, *out.Kind, told, tx)
	})
}

// fill puts a kind that was written into the sheet.
func (st *ownState) fill(ctl *Controller, k agentproto.FlowKind, words string, tx locales.Messages) {
	st.name, st.about, st.mark = k.Name, k.About, k.Mark
	st.fields = nil
	for _, f := range k.Fields {
		st.seq++
		st.fields = append(st.fields, fieldDraft{FlowField: f, key: st.seq, options: strings.Join(f.Options, ", ")})
	}
	ctl.stopTrial(st.b, placeKey(draftNode, placeScript))
	script := k.Script
	script.Words = words
	st.b.load(agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{{ID: draftNode, Kind: agentproto.FlowNodeScript, Script: &script, Exits: k.Exits}}}, tx)
	st.tried, st.err = false, ""
}

// ownSay is the field over the sheet: what the node is to do, or what is to be
// otherwise about it.
func (d *pen) ownSay(c *ui.Context) {
	ctl, st := d.ctl, &d.ctl.own
	if st.said.now != "" {
		doing := d.tx.FlowOwnWriting()
		if st.written() {
			doing = d.tx.FlowSaying(plainLine(st.said.now))
		}
		ui.Row(c.Key("busy")).FillWidth().MinHeight(34).Padding(3, 4, 3, 11).Radius(9).Gap(8).AlignItems(ui.Center).Shrink(0).Background(d.p.Text.Alpha(.05)).Children(func() {
			kit.RenderPixelStateDot(c, 7, d.st.Running, d.st.Running.Mix(white, .3), true, d.still)
			d.line(c, doing, kit.FontBody, kit.WeightRegular, d.p.Text).Grow(1).Basis(0).MinWidth(0)
			d.iconButton(c, "off", crossIcon, 26, 9, d.tx.FlowSayStop(), d.tones.Secondary).OnClick(func() { st.said.now, st.said.text = "", st.said.now })
		})
		return
	}
	hint := d.tx.FlowOwnSay()
	if st.written() {
		hint = d.tx.FlowOwnSayMore()
	}
	ui.Column(c.Key("own-say")).FillWidth().Gap(7).Shrink(0).Children(func() {
		if st.said.why != "" {
			d.text(c, st.said.why, kit.FontLabel, kit.WeightRegular, d.p.Danger.Mix(d.p.Text, .35)).LineHeight(1.45).MaxLines(6).Selectable()
		}
		d.wordsField(c, wordsField{
			draft: &st.said.draft, hint: hint, off: st.locked(), auto: !d.touch && !st.written(),
			send: func() { ctl.sayOwn(d.tx, st.said.text) },
		})
	})
}

// ownBody is what the sheet holds under its title.
func (d *pen) ownBody(c *ui.Context, n *node) {
	st := &d.ctl.own
	parts := func() {
		d.formCode(c, st.b, n)
		d.ownFields(c)
		d.formExits(c, st.b, n)
	}
	if !d.ctl.writes(st.b) {
		d.ownNames(c)
		parts()
		return
	}
	d.ownSay(c)
	if st.said.now != "" && !st.written() {
		return
	}
	if st.written() {
		d.ownNames(c)
	}
	key := placeKey(draftNode, "details")
	open := d.fold(c, st.b, key, d.tx.FlowOwnDetails(), "", false)
	d.under(c, key, open && st.said.now == "", func() {
		ui.Column(c.Key("details")).FillWidth().Gap(14).Children(func() {
			if !st.written() {
				d.ownNames(c)
			}
			parts()
		})
	})
}
