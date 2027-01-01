package workflows

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The chat beside the canvas (docs/specs/workflows.md 4.8): the user says there
// how a Workflow or a run is to be, and its agent changes it. A new Workflow
// begins in it too.

// Talker is the app's side of that chat.
type Talker interface {
	// Talk shows the chat about something: beside the canvas, where front brings
	// it before other tabs, or as a screen of a phone.
	Talk(t Talk, front bool)
	// TalkGoes reports whether a chat goes along with what the page shows: one
	// stands beside the canvas, or may be put there now.
	TalkGoes() bool
	// TalkBeside reports whether that chat is in sight.
	TalkBeside() bool
	// Talked is what the chat beside the canvas is about by now, which computer
	// keeps that, and whether the chat's agent works.
	Talked() (about agentproto.FlowTalk, serverID string, busy bool)
	// TalkWrite puts words into the message box of that chat.
	TalkWrite(words string)
}

// Talk is what a chat is opened about.
type Talk struct {
	// ServerID is the computer that keeps it.
	ServerID string
	About    agentproto.FlowTalk
	// Base is the Workflow that this one is a version of: a chat about that one
	// goes on about this one.
	Base string
	// Owner is the chat that started the run, which is the one to say it in.
	Owner agentproto.SessionRef
	// Project is where a new chat goes.
	Project string
}

// talkOf is the chat about what the page shows.
func (ctl *Controller) talkOf(at shown) (Talk, bool) {
	flows := ctl.flows()
	switch {
	case at.fresh:
		t := Talk{ServerID: at.server, About: agentproto.FlowTalk{About: agentproto.FlowTalkNew}}
		if in := ctl.list.in; in.server == at.server {
			t.Project, t.About.Project = in.project, in.project
		}
		return t, true
	case at.run != "":
		e, ok := flows.Get(at.run)
		if !ok {
			return Talk{}, false
		}
		t := Talk{ServerID: e.ServerID, About: agentproto.FlowTalk{About: agentproto.FlowTalkRun, ID: e.ID}}
		if e.Owner.Kind == agentproto.FlowOwnerChat && ctl.host.HasOwner(e.ServerID, e.Owner) {
			t.Owner = agentproto.SessionRef{Device: e.Owner.Device, SessionID: e.Owner.ID}
		}
		if e.Project != nil && e.Project.Device == "" {
			t.Project = e.Project.ID
		}
		return t, true
	}
	tpl, ok := flows.Template(at.server, at.template)
	if !ok {
		return Talk{}, false
	}
	t := Talk{ServerID: tpl.ServerID, About: agentproto.FlowTalk{About: agentproto.FlowTalkWorkflow, ID: tpl.ID}, Base: tpl.Base}
	if tpl.Project != nil {
		t.Project = tpl.Project.ID
	}
	return t, true
}

// talkAbout brings the chat about what the page shows into sight.
func (ctl *Controller) talkAbout() {
	if t, ok := ctl.talkOf(ctl.at); ok {
		ctl.along = ctl.at
		ctl.host.Talk(t, true)
	}
}

// takeTalkAlong turns the chat beside the canvas to what the page shows now.
func (ctl *Controller) takeTalkAlong() {
	if ctl.phone || ctl.along == ctl.at || !ctl.host.TalkGoes() {
		return
	}
	if t, ok := ctl.talkOf(ctl.at); ok {
		ctl.along = ctl.at
		ctl.host.Talk(t, false)
	}
}

// talkButton opens the chat, while it is not in sight.
func (d *pen) talkButton(tight bool) {
	ctl := d.ctl
	live.Show(func() bool { return d.phone || !ctl.host.TalkBeside() }, func() {
		word := d.tx.FlowTalk()
		if tight || d.phone {
			d.iconButton("talk", kit.MessageIcon, 28, 14, word, d.tones.Secondary).OnClick(ctl.talkAbout)
			return
		}
		d.ghost("talk", kit.MessageIcon, word, d.tones.Secondary).OnClick(ctl.talkAbout)
	})
}

// NewWorkflow begins a Workflow of the user's own with what they say: the page
// waits with an empty canvas for what the chat beside it draws. A phone shows
// the chat alone. It is for the project that the list shows alone, or else for
// every project, on the first computer in reach.
func (ctl *Controller) NewWorkflow(tx locales.Messages) {
	at := shown{server: ctl.list.in.server, fresh: true}
	if devices := ctl.host.Devices(); at.server == "" && len(devices) > 0 {
		at.server = devices[0].ServerID
	}
	if at.server == "" || !ctl.flows().Connected(at.server) {
		ctl.host.QueueToast("info", tx.FlowNewNoComputer(), "")
		return
	}
	if !ctl.phone {
		ctl.open(at)
	}
	if t, ok := ctl.talkOf(at); ok {
		ctl.along = at
		ctl.host.Talk(t, true)
	}
}

// drawn is the Workflow that the chat of an empty canvas has drawn by now.
func (ctl *Controller) drawn() (at shown, ok bool) {
	about, serverID, _ := ctl.host.Talked()
	if about.About != agentproto.FlowTalkWorkflow {
		return at, false
	}
	_, ok = ctl.flows().Template(serverID, about.ID)
	return shown{server: serverID, template: about.ID}, ok
}

// makeSketch is the empty canvas of a Workflow that is about to be said: what to
// do, a few sentences to begin with, and the way to draw it by hand.
func (d *pen) makeSketch() {
	ctl, tx := d.ctl, d.tx
	busy := live.Of(func() bool {
		_, _, busy := ctl.host.Talked()
		return busy
	})
	ui.Column().Style(wide, s.Height(s.Fill), centre, s.Gap(6), s.Padding(0, 24)).Children(func() {
		kit.RenderEmptyMark(d.p)
		ui.Show(busy, func() {
			ui.Row().Style(s.Gap(8), middle, s.Margin(4, 0, 0, 0)).Children(func() {
				kit.RenderPixelStateDot(7, d.st.Running, d.st.Running.Mix(white, .3), true, d.still)
				d.line(tx.FlowMakeBusy(), kit.FontHeading, kit.WeightMedium, d.p.Text)
			})
		}, func() {
			d.text(tx.FlowMakeTitle(), kit.FontHeading, kit.WeightStrong, d.p.Text).Style(s.TextAlign(s.Center), s.Margin(4, 0, 0, 0))
			d.text(tx.FlowMakeText(), kit.FontBody, kit.WeightRegular, d.tones.Secondary).Style(s.MaxWidth(400), s.TextAlign(s.Center), s.LineHeight(1.5))
			d.tries(func(words string) {
				ctl.talkAbout()
				ctl.host.TalkWrite(words)
			}, func() {
				at := place{server: ctl.at.server}
				if in := ctl.list.in; in.server == at.server {
					at.project = in.project
				}
				ctl.drawByHand(tx, at)
			})
		})
	})
}

// tries are a few sentences to begin a Workflow with, and the way to draw it by
// hand.
func (d *pen) tries(write func(words string), byHand func()) {
	tx := d.tx
	ui.Column().Style(wide, s.MaxWidth(440), s.Gap(6), s.Margin(10, 0, 0, 0), s.Align(s.Stretch)).Children(func() {
		for i, words := range []string{tx.FlowMakeMail(), tx.FlowMakeNotes(), tx.FlowMakeTests()} {
			row := ui.ButtonBase().Key(i).Style(wide, s.MinHeight(kit.TouchReach(36)), s.Padding(8, 12), s.Radius(9), s.Justify(s.Start), middle, s.Background(d.p.SurfaceRaised), s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.10))).KeepFocus().Label(words)
			row.Style(lit(s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.22))))
			row.OnClick(func() { write(words) }).Children(func() {
				d.text(words, kit.FontBody, kit.WeightRegular, d.p.Text).Style(s.LineHeight(1.4), takesRest)
			})
		}
	})
	ui.Box().Style(s.Margin(8, 0, 0, 0)).Children(func() {
		kit.PageGhostButton("by-hand", d.p, tx.FlowMakeByHand(), func() {
			d.line(tx.FlowMakeByHand(), kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
		}).OnClick(byHand)
	})
}

// TriesArgs describe what stands under the message box of a chat that makes a
// Workflow, where no empty canvas stands beside it.
type TriesArgs struct {
	Args
	ServerID, Project string
	Write             func(words string)
}

// RenderTries draws the sentences and the way to draw by hand there.
func (ctl *Controller) RenderTries(a TriesArgs) {
	d := ctl.pen(a.Theme, a.Palette, a.Tx)
	d.tries(a.Write, func() { ctl.drawByHand(a.Tx, place{server: a.ServerID, project: a.Project}) })
}

// TalkArgs describe the line over the message box of a chat about a Workflow or
// a run, where no canvas stands beside it.
type TalkArgs struct {
	Args
	ServerID string
	About    agentproto.FlowTalk
}

// TalkName is what the user calls what a chat is about.
func (ctl *Controller) TalkName(tx locales.Messages, serverID string, about agentproto.FlowTalk) string {
	switch about.About {
	case agentproto.FlowTalkWorkflow:
		if t, ok := ctl.flows().Template(serverID, about.ID); ok {
			return say(tx, t.Name)
		}
	case agentproto.FlowTalkRun:
		if e, ok := ctl.flows().Get(about.ID); ok {
			return runName(tx, e)
		}
	case agentproto.FlowTalkNew:
		return tx.FlowNew()
	}
	return tx.FlowTitle()
}

// RenderTalk draws that line: what the chat is about, what changed in it last,
// and the way to it.
func (ctl *Controller) RenderTalk(a TalkArgs) {
	d := ctl.pen(a.Theme, a.Palette, a.Tx)
	live.From(func() talkLine { return d.talkLine(a.ServerID, a.About) }, func(now talkLine) {
		if now.at == (shown{}) {
			return
		}
		ui.ButtonBase().Key("flow-talk").Style(wide, s.Height(kit.TouchReach(36)), s.Padding(0, 10, 0, 12), s.Radius(12), s.Gap(8), middle, s.Justify(s.Start), stays, s.Background(d.p.Text.Alpha(.04)), s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.08)), lit(s.Background(d.p.Text.Alpha(.07)))).KeepFocus().FocusRing(false).
			Label(d.tx.FlowTitle() + " " + now.name + " " + d.tx.FlowTalkOpen()).OnClick(func() { ctl.lead(now.at, "") }).Children(func() {
			kit.WorkflowIcon.DrawView(14, d.tones.Secondary, sfsymbols.Medium, true).Style(stays)
			d.line(now.name, kit.FontLabel, kit.WeightStrong, d.p.Text).Style(s.Shrink(1), s.MinWidth(40))
			d.line(now.words, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(takesRest)
			d.line(d.tx.FlowTalkOpen(), kit.FontLabel, kit.WeightMedium, d.tones.Secondary).Style(stays)
			goIcon.DrawView(9, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
		})
	})
}

// talkLine is what the line over the message box of a chat says, and where a
// press on it leads.
type talkLine struct {
	at          shown
	name, words string
}

func (d *pen) talkLine(serverID string, about agentproto.FlowTalk) talkLine {
	out, flows := talkLine{name: d.ctl.TalkName(d.tx, serverID, about)}, d.ctl.flows()
	switch about.About {
	case agentproto.FlowTalkWorkflow:
		if t, ok := flows.Template(serverID, about.ID); ok {
			out.at = shown{server: t.ServerID, template: t.ID}
			if out.words = say(d.tx, t.About); t.By != nil && t.Version > 1 {
				out.words = changedSay(d.tx, t.Changed)
			}
		}
	case agentproto.FlowTalkRun:
		if e, ok := flows.Get(about.ID); ok {
			out.at = shown{run: e.ID}
			out.words, _ = d.runWords(e)
		}
	}
	return out
}
