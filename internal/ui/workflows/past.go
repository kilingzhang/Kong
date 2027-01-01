package workflows

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// Versions of a Workflow (docs/specs/workflows.md 4.6): every change is a
// version, each can be looked at on the canvas as it was, and an earlier one
// is brought back as the next version.

// past is the list of the versions of the Workflow on the canvas, and the one
// that is looked at.
type past struct {
	// list is every version, the newest first.
	list []agentproto.FlowTemplate
	// at is the version the canvas shows, 0 while it shows the newest.
	at      int
	reading bool
	err     string
}

// What a version says it changed when it brought an earlier one back, and
// when it was kept from a run.
const (
	changedBack    = agentproto.FlowChangedBack
	changedFromRun = "Kept from a run."
)

// changedSay says what a version changed in the reader's language. What the
// app wrote itself it knows; what an agent wrote stands as it was written.
func changedSay(tx locales.Messages, words string) string {
	switch words {
	case changedWords:
		return tx.FlowChangedWords()
	case changedCode:
		return tx.FlowChangedCode()
	case changedGrants:
		return tx.FlowChangedGrants()
	case changedExits:
		return tx.FlowChangedExits()
	case changedMoved:
		return tx.FlowChangedMoved()
	case changedTidied:
		return tx.FlowChangedTidied()
	case changedOff:
		return tx.FlowChangedOff()
	case changedOn:
		return tx.FlowChangedOn()
	case changedRemoved:
		return tx.FlowChangedRemoved()
	case changedAdded:
		return tx.FlowChangedAdded()
	case changedWired:
		return tx.FlowChangedWired()
	case changedCut:
		return tx.FlowChangedCut()
	case changedName:
		return tx.FlowChangedName()
	case changedWork:
		return tx.FlowChangedWork()
	case changedHolds:
		return tx.FlowChangedHolds()
	case changedAsks:
		return tx.FlowChangedAsks()
	case changedWho:
		return tx.FlowChangedWho()
	case changedWay:
		return tx.FlowChangedWay()
	case changedMeta:
		return tx.FlowChangedMeta()
	case changedNew:
		return tx.FlowChangedNew()
	case changedCopied:
		return tx.FlowChangedCopied()
	case changedUndone:
		return tx.FlowChangedUndone()
	case changedRedone:
		return tx.FlowChangedRedone()
	case changedKept:
		return tx.FlowChangedKept()
	case changedField:
		return tx.FlowChangedField()
	case changedKind:
		return tx.FlowChangedKind()
	case changedFromRun:
		return tx.FlowChangedFromRun()
	case agentproto.FlowChangedForProject:
		return tx.FlowChangedForProject()
	case agentproto.FlowChangedForAll:
		return tx.FlowChangedForAll()
	}
	var n int
	if _, err := fmt.Sscanf(words, changedBack, &n); err == nil && fmt.Sprintf(changedBack, n) == words {
		return tx.FlowChangedBack(n)
	}
	if said, ok := changedFromFit(tx, words); ok {
		return said
	}
	return words
}

// looksBack reports whether the canvas shows an earlier version, which is
// looked at and not changed.
func (b *board) looksBack() bool { return b.past != nil && b.past.at != 0 }

// openPast opens the list of versions of the Workflow on the canvas.
func (ctl *Controller) openPast(b *board) {
	if b == nil {
		return
	}
	b.past, b.sel, b.menu = &past{}, "", nil
	ctl.readPast(b)
}

// readPast asks the Workflow's computer for its versions.
func (ctl *Controller) readPast(b *board) {
	p := b.past
	if p == nil || p.reading {
		return
	}
	p.reading, p.err = true, ""
	ctl.flows().ReadTemplate(b.key.server, b.key.template, 0, true, func(out agentproto.FlowTemplateOutput, err error) {
		p.reading = false // also when the list was shut meanwhile, which then shows nothing
		if err != nil {
			p.err = ctl.host.FormatError(err)
			return
		}
		p.list = out.Versions // the newest first
	})
}

// lookAt shows a version on the canvas as it was. The newest is the
// Workflow as it is, which can be changed.
func (ctl *Controller) lookAt(b *board, tx locales.Messages, version int) {
	p := b.past
	if p == nil || len(p.list) == 0 {
		return
	}
	i := slices.IndexFunc(p.list, func(t agentproto.FlowTemplate) bool { return t.Version == version })
	if i < 0 {
		return
	}
	if i == 0 {
		version = 0
	}
	if p.at == version {
		return
	}
	p.at, b.sel, b.menu = version, "", nil
	b.load(p.list[i].Drawing.Clone(), tx)
	b.fitted = false
}

// shutPast closes the list. The canvas shows the Workflow as it is again.
func (ctl *Controller) shutPast(b *board) {
	if b.past == nil {
		return
	}
	if b.past.at != 0 {
		b.version, b.fitted = -1, false // read anew from what its computer has
	}
	b.past = nil
}

// bringBack makes the version that is looked at the Workflow's next version.
// It is one change like any other, so it can be taken back.
func (ctl *Controller) bringBack(b *board, tx locales.Messages) {
	p := b.past
	t, ok := ctl.flows().Template(b.key.server, b.key.template)
	if p == nil || p.at == 0 || !ok {
		return
	}
	i := slices.IndexFunc(p.list, func(v agentproto.FlowTemplate) bool { return v.Version == p.at })
	if i < 0 {
		return
	}
	was, n := p.list[i].Drawing.Clone(), p.at
	// The canvas goes back to the Workflow as it is, and is changed from
	// there.
	b.past, b.sel = nil, ""
	b.load(t.Drawing.Clone(), tx)
	b.fitted = false
	ctl.change(b, tx, fmt.Sprintf(changedBack, n), func(d *agentproto.FlowDrawing) { *d = was })
}

// keepRun makes a Workflow of the user's own from a run as it stands: the
// nodes and wires it came to have. It is kept on the run's computer and
// shown. With a model it is one for all work like that: what belonged to this
// one piece of work is out of it, and it is called after what it is for.
func (ctl *Controller) keepRun(tx locales.Messages, e *agentchat.FlowEntry, f *agentproto.Flow, name string) {
	if e == nil || f == nil {
		return
	}
	tpl := agentproto.FlowTemplate{Name: tx.FlowCopyName(name), Drawing: f.Drawing.Clone()}
	keep := func() { ctl.flows().SaveTemplate(e.ServerID, tpl, changedFromRun, ctl.kept(tx, e.ServerID)) }
	b := ctl.board
	if b == nil || b.run == nil || b.run.ID != f.ID || !ctl.flows().CanChoose(ctl.models(b.home())) {
		keep()
		return
	}
	ctl.keepSaid(b, tx, func(out agentproto.FlowDrawn, ok bool) {
		if ok {
			tpl.Name, tpl.About, tpl.Drawing = out.Name, out.About, out.Drawing
		}
		keep()
	})
}

// pastShows reports whether the list of versions has the room of the panel:
// a picked node's panel stands before it, and so does the card that sends a
// run back.
func (b *board) pastShows() bool { return b.past != nil && b.node(b.sel) == nil && b.card == nil }

// pastAside is the list of versions beside the canvas.
func (d *pen) pastAside(b *board) aside {
	return aside{key: "flow-past", title: d.tx.FlowVersions(), shows: b.pastShows, shut: func() { d.ctl.shutPast(b) }, panel: 120, sheet: 130, body: func(room func() float32) {
		live.From(func() *past { return b.past }, func(p *past) {
			if p != nil {
				d.pastBody(b, p, room)
			}
		})
	}}
}

// pastBody is the list: every version with what it changed and when, the
// one that is looked at marked, and under them the button that brings it
// back.
func (d *pen) pastBody(b *board, p *past, room func() float32) {
	ctl := d.ctl
	live.Sync(func() {
		// The list follows the Workflow: a change made meanwhile is a version
		// too.
		t, known := ctl.flows().Template(b.key.server, b.key.template)
		if known && b.past == p && !p.reading && p.err == "" && len(p.list) > 0 && p.list[0].Version != t.Version && !b.ed.sending && !b.ed.stale {
			ctl.readPast(b)
		}
	})
	d.asideHead(d.tx.FlowVersions(), func() { ctl.shutPast(b) })
	d.text(live.Of(func() string {
		if p.at != 0 {
			return d.tx.FlowVersionLooking(p.at)
		}
		return d.tx.FlowVersionHint()
	}), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(s.Margin(0, 16, 8, 16), s.LineHeight(1.4), stays)
	type versions struct {
		list []agentproto.FlowTemplate
		err  string
	}
	live.From(func() versions { return versions{p.list, p.err} }, func(now versions) {
		switch {
		case now.err != "":
			d.text(now.err, kit.FontLabel, kit.WeightRegular, d.p.Danger).Style(s.Margin(0, 16, 14, 16), s.LineHeight(1.4))
		case len(now.list) == 0:
			ui.Box().Style(wide, s.Height(44), stays)
		default:
			d.asideList(room, 8, 1, func() {
				for i, v := range now.list {
					d.pastRow(b, p, v, i == 0)
				}
			})
		}
	})
	live.Show(func() bool { return p.at != 0 }, func() {
		d.rule()
		ui.Row().Style(wide, s.Padding(10, 12, 12, 12), s.Justify(s.End), stays).Children(func() {
			kit.PageSolidButton("bring-back", d.p, d.tx.FlowVersionBack(), 28, kit.FontLabel, false).
				Disabled(live.Of(func() bool { return !ctl.flows().Connected(b.key.server) })).OnClick(func() { ctl.bringBack(b, d.tx) })
		})
	})
}

// pastRow is one version: its number, when it was made, and what it
// changed.
func (d *pen) pastRow(b *board, p *past, v agentproto.FlowTemplate, newest bool) {
	name := d.tx.FlowVersionN(v.Version)
	picked := live.Of(func() bool { return p.at == v.Version || newest && p.at == 0 })
	ui.ButtonBase().Key(v.Version).Style(wide, s.Direction(s.Vertical), s.Padding(7, 9), s.Radius(8), s.Gap(2), s.Align(s.Stretch),
		s.When(func() bool { return !picked() }, kit.Hovered(s.Background(d.p.Hover))), s.When(picked, s.Background(d.p.Text.Alpha(.07)))).
		KeepFocus().FocusRing(false).Label(name).AccessSelected(picked).OnClick(func() { d.ctl.lookAt(b, d.tx, v.Version) }).Children(func() {
		ui.Row().Style(wide, s.Gap(7), middle).Children(func() {
			d.line(name, kit.FontLabel, kit.WeightMedium, d.p.Text).Style(stays)
			if newest {
				ui.Box().Style(s.Height(16), s.Padding(0, 6), s.Radius(8), centre, stays, s.Background(d.p.Text.Alpha(.08))).Children(func() {
					d.line(d.tx.FlowVersionNow(), kit.FontCaption, kit.WeightMedium, d.tones.Secondary)
				})
			}
			ui.Spacer()
			d.line(d.age(v.ChangedAtMs), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Style(digits, stays)
		})
		if words := changedSay(d.tx, v.Changed); words != "" {
			d.line(words, kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
		}
	})
}
