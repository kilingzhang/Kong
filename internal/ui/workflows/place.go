package workflows

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// A change to a Workflow that comes with Kong asks where it is to count
// (docs/specs/workflows.md 4.2): in the project that a new chat goes to, or in
// every one. Until the user says so the change is on the canvas alone: a
// run started there takes it along, and going to look at something else keeps it.

// ask notes what the canvas of one of Kong's Workflows has that Kong's own does
// not. Nodes that were only moved ask for nothing.
func (ctl *Controller) ask(b *board, tx locales.Messages, t agentchat.FlowTemplateEntry) {
	b.ed.what = b.placeWords(diffWords(tx, t.FlowTemplate, b.changed(t).FlowTemplate))
	b.ed.open = b.ed.what != ""
	b.ed.stale = b.ed.open || !same(t.Drawing, b.drawing)
}

// changed is the Workflow of a canvas as the user has it there.
func (b *board) changed(t agentchat.FlowTemplateEntry) agentchat.FlowTemplateEntry {
	t.Drawing = b.drawing.Clone()
	if n := b.ed.named; n != nil {
		t.Name, t.About = n.name, n.about
	}
	return t
}

// changedBoard is the canvas of a Workflow with a change that waits for the
// user to say where it counts, nil without one.
func (ctl *Controller) changedBoard(at shown) *board {
	b := ctl.asides[at]
	if ctl.board != nil && ctl.board.key == at {
		b = ctl.board
	}
	if b == nil || !b.ed.open {
		return nil
	}
	return b
}

// keepIn keeps what the user changed in one of Kong's Workflows as its version
// for a project, or for every project without one, and goes on with that. A
// version that is there already gets the change as its next.
func (ctl *Controller) keepIn(b *board, tx locales.Messages, serverID string, p *agentproto.IssueProject) {
	t, ok := ctl.flows().Template(b.key.server, b.key.template)
	if !ok || b.ed.sending {
		return
	}
	next := b.changed(t).FlowTemplate
	next.ID, next.Base, next.Project = "", t.ID, p
	words := agentproto.FlowChangedForAll
	own, has := ctl.forAll(t.ID)
	if p != nil {
		words = agentproto.FlowChangedForProject
		own, has = ctl.flows().ForProject(serverID, t.ID, p)
	}
	if has {
		next.ID, serverID, words = own.ID, own.ServerID, b.ed.words
	}
	b.ed.sending, b.ed.stale = true, false
	ctl.flows().SaveTemplate(serverID, next, words, func(out agentproto.FlowTemplateOutput, err error) {
		b.ed.sending = false
		if err != nil {
			b.ed.stale = true
			ctl.host.QueueToast("error", tx.FlowChangeFailed(), ctl.host.FormatError(err))
			return
		}
		delete(ctl.asides, b.key)
		b.key, b.version = shown{server: serverID, template: out.Template.ID}, out.Template.Version
		b.ed.open, b.ed.named, b.ed.told = false, nil, nil
		if ctl.board == b {
			ctl.at = b.key
			ctl.host.Settled()
		}
		if b.ed.stale {
			ctl.send(b, tx)
		}
	})
}

// takeBack puts Kong's own Workflow on the canvas again.
func (ctl *Controller) takeBack(b *board) {
	b.ed, b.version, b.sel, b.menu = edits{had: b.ed.had}, -1, "", nil
	delete(ctl.asides, b.key)
}

// goesTo is the project that a run started here goes to: the one the list is
// narrowed to, or the one of a new chat.
func (ctl *Controller) goesTo() (serverID string, p Project) {
	if in := ctl.list.in; in != (place{}) {
		for _, p := range ctl.host.Projects(in.server) {
			if p.ID == in.project {
				return in.server, p
			}
		}
	}
	return ctl.host.StartsIn()
}

// startsIn is that project on a computer that has one of Kong's Workflows.
func (ctl *Controller) startsIn(t agentchat.FlowTemplateEntry) (serverID string, p *agentproto.IssueProject) {
	serverID, at := ctl.goesTo()
	if at.ID == "" {
		return "", nil
	}
	if _, has := ctl.flows().Template(serverID, t.ID); !has || !ctl.flows().Connected(serverID) {
		return "", nil
	}
	return serverID, &agentproto.IssueProject{ID: at.ID, Name: at.Name}
}

// placeBarW is the width under which the question stands over its answers, and
// placeAnswersW about what they take beside it.
const (
	placeBarW     = float32(500)
	placeAnswersW = float32(390)
)

// placeBar asks where the change on the canvas counts. Where an open panel
// leaves it too little room it goes over the panel.
func (d *pen) placeBar(b *board) {
	live.From(func() string {
		if !b.asksPlace() || b.rect.W <= 0 {
			return ""
		}
		return b.ed.what
	}, func(what string) {
		if what == "" {
			return
		}
		room := live.Of(func() float32 {
			w, _ := b.placeRoom()
			return w
		})
		ask := d.tx.FlowPlaceAsk(what)
		// The answers go under it too when it would take more than two lines
		// beside them: what a model says of its change stands in it.
		long := ui.ShapeText(ask, s.Of(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium)), 0).Width
		narrow := func() bool { return room() < placeBarW || long > 2*(room()-28-placeAnswersW) }
		ui.Row().Style(s.Position(s.Absolute), s.Left(0), s.Width(room), s.Top(14), s.Justify(s.Center)).PassThrough(true).Children(func() {
			bar := ui.Row().Style(s.MinHeight(38), s.MaxWidth(func() float32 { return room() - 28 }), s.Radius(12), s.Gap(8), middle, s.Padding(5, 6, 5, 14),
				s.When(narrow, s.Direction(s.Vertical), s.Align(s.Start), s.Padding(9, 12, 9, 14)))
			d.float(bar).Label(ask).Children(func() {
				d.text(ask, kit.FontBody, kit.WeightMedium, d.p.Text).Style(s.LineHeight(1.4), s.MaxLines(6), gives)
				ui.Row().Style(s.Gap(8), middle, stays, s.When(narrow, s.Wrap(true), s.NoShrink(false))).Children(func() { d.placeButtons(b, 26) })
			})
			ui.Watch(bar.Size().Get, func(now, _ ui.Size) {
				if h := max(38, now.Height); h != b.askH {
					b.askH = h
					live.Changed() // what stands under it moves along
				}
			})
		})
	})
}

// placeRoom is how wide the question may be, and whether it goes over the open
// panel.
func (b *board) placeRoom() (room float32, over bool) {
	panel, room := b.clear()
	if panel && room < placeBarW {
		return b.rect.W, true
	}
	return room, false
}

// panelTop is where a panel over the canvas begins: under the question where a
// change counts, when that goes over it.
func (b *board) panelTop() float32 {
	if _, over := b.placeRoom(); over && b.asksPlace() {
		return 14 + b.askH + 8
	}
	return 14
}

// asksPlace reports whether the canvas waits for the user to say where a
// change counts.
func (b *board) asksPlace() bool { return b.run == nil && b.ed.open && !b.looksBack() }

// placeButtons are the answers: the project of a new chat, every project,
// and taking the change back.
func (d *pen) placeButtons(b *board, h float32) {
	ctl, tx := d.ctl, d.tx
	type answers struct {
		workflow agentchat.FlowTemplateEntry
		known    bool
		server   string
		project  *agentproto.IssueProject
	}
	live.From(func() (now answers) {
		if now.workflow, now.known = ctl.flows().Template(b.key.server, b.key.template); now.known {
			now.server, now.project = ctl.startsIn(now.workflow)
		}
		return now
	}, func(now answers) {
		if !now.known {
			return
		}
		sending, p := live.Of(func() bool { return b.ed.sending }), now.project
		button := func(key, word, mono string, solid bool, run func()) {
			el := ui.ButtonBase().Key(key).Style(s.Height(kit.TouchReach(h)), s.Padding(0, 10), s.Radius(7), s.Gap(6), centre, stays).KeepFocus().Label(word).Disabled(sending)
			tone := d.p.Text
			if solid {
				tone = d.p.Canvas
				el.Style(s.Background(d.p.Text), lit(s.Opacity(.88)))
			} else {
				el.Style(s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.18)), lit(s.Background(d.p.Hover)))
			}
			el.OnClick(run).Children(func() {
				if mono != "" {
					d.monogram(mono, 13)
				}
				d.line(word, kit.FontLabel, kit.WeightMedium, tone).Style(gives)
			})
		}
		if p != nil {
			button("one", tx.FlowPlaceOnly(p.Name), p.Name, true, func() { ctl.keepIn(b, tx, now.server, p) })
		}
		button("all", tx.FlowListAll(), "", p == nil, func() { ctl.keepIn(b, tx, now.workflow.ServerID, nil) })
		kit.PageGhostButton("undo", d.p, tx.FlowUndo(), func() {
			d.line(tx.FlowUndo(), kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
		}).Disabled(sending).OnClick(func() { ctl.takeBack(b) })
	})
}

// turn has the page show something, with its canvas: the one that was left with
// a change that is not kept, or a new one.
func (ctl *Controller) turn(at shown) *board {
	was := ctl.board
	if was != nil && was.key == at {
		ctl.at = at
		return was
	}
	if was != nil && was.ed.open {
		if ctl.asides == nil {
			ctl.asides = map[shown]*board{}
		}
		ctl.asides[was.key] = was
	}
	ctl.at, ctl.board = at, ctl.asides[at]
	if ctl.board == nil {
		ctl.board = newBoard(at)
	}
	delete(ctl.asides, at)
	return ctl.board
}

// last is the Workflow to start next: the one of the run that shows, or the one
// a new chat would start.
func (ctl *Controller) last(tx locales.Messages) shown {
	if e, ok := ctl.flows().Get(ctl.at.run); ok {
		if t, server, has := ctl.flows().TemplateOf(e); has {
			return shown{server: server, template: t.ID}
		}
	}
	server, p := ctl.goesTo()
	if o, ok := ctl.pickOffer(tx, agentchat.FlowPlace{ServerID: server, ProjectID: p.ID}, agentchat.FlowPick{}); ok {
		return shown{server: o.runs.ServerID, template: o.runs.ID}
	}
	if all := ctl.everywhere(); len(all) > 0 {
		at := slices.IndexFunc(all, func(t agentchat.FlowTemplateEntry) bool { return t.BuiltIn })
		return shown{server: all[max(at, 0)].ServerID, template: all[max(at, 0)].ID}
	}
	return shown{}
}
