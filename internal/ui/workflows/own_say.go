package workflows

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	if st.b == nil {
		return false
	}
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
func (d *pen) ownSay() {
	ctl, st := d.ctl, &d.ctl.own
	type say struct {
		now, why string
		written  bool
	}
	live.From(func() say { return say{st.said.now, st.said.why, st.written()} }, func(at say) {
		if at.now != "" {
			doing := d.tx.FlowOwnWriting()
			if at.written {
				doing = d.tx.FlowSaying(plainLine(at.now))
			}
			ui.Row().Style(wide, s.MinHeight(34), s.Padding(3, 4, 3, 11), s.Radius(9), s.Gap(8), middle, stays, s.Background(d.p.Text.Alpha(.05))).Children(func() {
				kit.RenderPixelStateDot(7, d.st.Running, d.st.Running.Mix(white, .3), true, d.still)
				d.line(doing, kit.FontBody, kit.WeightRegular, d.p.Text).Style(takesRest)
				d.iconButton("off", crossIcon, 26, 9, d.tx.FlowSayStop(), d.tones.Secondary).OnClick(func() { st.said.now, st.said.text = "", st.said.now })
			})
			return
		}
		hint := d.tx.FlowOwnSay()
		if at.written {
			hint = d.tx.FlowOwnSayMore()
		}
		ui.Column().Style(wide, s.Gap(7), stays).Children(func() {
			if at.why != "" {
				d.text(at.why, kit.FontLabel, kit.WeightRegular, d.p.Danger.Mix(d.p.Text, .35)).Style(s.LineHeight(1.45), s.MaxLines(6)).Selectable()
			}
			d.wordsField(wordsField{
				draft: &st.said.draft, hint: hint, off: live.Of(st.locked), auto: !kit.UsesTouchControls() && !at.written,
				send: func() { ctl.sayOwn(d.tx, st.said.text) },
			})
		})
	})
}

// ownBody is what the sheet holds under its title.
func (d *pen) ownBody(b *board) {
	st := &d.ctl.own
	parts := func() {
		script := func(form func(b *board, n *node)) {
			d.board(b, func() {
				if n := b.node(draftNode); n != nil {
					form(b, n)
				}
			})
		}
		script(d.formCode)
		d.ownFields()
		script(d.formExits)
	}
	// said tells of a sentence, which writes all of it where there is a model.
	type body struct{ said, written, writing bool }
	live.From(func() body { return body{d.ctl.writes(b), st.written(), st.said.now != ""} }, func(now body) {
		if !now.said {
			// A new one is named first. A sheet of a phone raises no keyboard as
			// it opens.
			d.ownNames(!kit.UsesTouchControls() && st.name == "" && st.kind.ID == "")
			parts()
			return
		}
		d.ownSay()
		if now.writing && !now.written {
			return
		}
		if now.written {
			d.ownNames(false)
		}
		d.fold(b, folding{key: placeKey(draftNode, "details"), label: d.tx.FlowOwnDetails(), gap: 14, hides: live.Just(now.writing)}, func() {
			ui.Column().Style(wide, s.Gap(14)).Children(func() {
				if !now.written {
					d.ownNames(false)
				}
				parts()
			})
		})
	})
}
