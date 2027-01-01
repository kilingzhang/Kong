package workflows

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// RenderDialogs draws the dialogs of Workflows over the app.
func (ctl *Controller) RenderDialogs(a Args) {
	d := ctl.pen(a.Theme, a.Palette, a.Tx)
	live.Sync(func() {
		// Nothing is asked of what went meanwhile.
		if _, ok := ctl.flows().Get(ctl.asked); !ok {
			ctl.asked = ""
		}
		if _, ok := ctl.flows().Template(ctl.dropping.server, ctl.dropping.template); !ok {
			ctl.dropping = shown{}
		}
	})
	d.confirmDialog()
	d.dropDialog()
	d.ownDialog()
}

// dialog is a window over the page: a panel in the middle on a computer, a
// sheet from the bottom on a phone. room is the most height of what it shows.
func (d *pen) dialog(key, title string, width float32, open func() bool, shut func(), body func(room func() float32)) {
	c := ui.Current()
	kit.Dialog(live.Via(open, func(on bool) {
		if !on {
			shut()
		}
	}), kit.DialogOpts{
		Key: key, Title: title, Width: width, Radius: 14, Ground: d.surf.PopoverBg, Edge: d.surf.PopoverBorder, Shadow: kit.DialogShadow(.30),
	}, func(_ ui.Element, at kit.DialogRoom) {
		if at.Sheet {
			body(at.Height)
			return
		}
		body(func() float32 { return max(220, c.Size().Get().Height-160) })
	})
}

// field is a line of a form: its name at the left, what it is at the right.
func (d *pen) field(key, label string, body func()) {
	ui.Row().Key(key).Style(wide, s.MinHeight(30), s.Gap(12), middle).Children(func() {
		d.line(label, kit.FontLabel, kit.WeightMedium, d.tones.Secondary).Style(s.Width(92), stays)
		ui.Row().Style(takesRest, s.Gap(6), middle).Children(body)
	})
}

// choice is a button that shows what is picked, for a menu of what it can be.
func (d *pen) choice(key, title, word string) ui.Element {
	b := ui.ButtonBase().Key(key).Style(s.Height(kit.TouchReach(28)), s.MaxWidth(320), s.Padding(0, 7, 0, 10), s.Radius(8), s.Gap(6), middle, gives, s.Background(d.p.Text.Alpha(.06))).KeepFocus().Label(title)
	b.Style(kit.Hovered(s.Background(d.p.Text.Alpha(.09))))
	return b.Children(func() {
		d.line(word, kit.FontLabel, kit.WeightMedium, d.p.Text).Style(gives)
		pickIcon.DrawView(9, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
	})
}

// sure asks for a yes before something that is not taken back.
func (d *pen) sure(title, text, do string, shut, yes func()) {
	ui.Column().Style(wide, s.Padding(18, 18, 14, 18), s.Gap(8)).Children(func() {
		d.text(title, kit.FontHeading, kit.WeightStrong, d.p.Text).Style(s.LineHeight(1.35))
		d.text(text, kit.FontBody, kit.WeightRegular, d.tones.Secondary).Style(s.LineHeight(1.5))
		ui.Row().Style(wide, s.Margin(8, 0, 0, 0), s.Gap(8), s.Justify(s.End), middle).Children(func() {
			kit.PageGhostButton("cancel", d.p, d.tx.FlowCancel(), func() {
				d.line(d.tx.FlowCancel(), kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
			}).OnClick(shut)
			kit.PageSolidButton("yes", d.p, do, 28, kit.FontLabel, false).OnClick(func() {
				shut()
				yes()
			})
		})
	})
}

// confirmDialog asks before a run that is over is removed.
func (d *pen) confirmDialog() {
	ctl, tx := d.ctl, d.tx
	shut := func() { ctl.asked = "" }
	d.dialog("flows-remove", tx.FlowRemove(), 400, func() bool { return ctl.asked != "" }, shut, func(func() float32) {
		e, ok := ctl.flows().Get(ctl.asked)
		if !ok {
			return
		}
		id := e.ID
		d.sure(tx.FlowRemoveTitle(d.runName(e)), tx.FlowRemoveText(), tx.FlowRemove(), shut, func() {
			ctl.flows().Remove(id, func(err error) {
				if err != nil {
					ctl.host.QueueToast("error", tx.FlowActFailed(), ctl.host.FormatError(err))
				}
			})
		})
	})
}

// dropDialog asks before a Workflow of the user's own is taken away.
func (d *pen) dropDialog() {
	ctl, tx := d.ctl, d.tx
	shut := func() { ctl.dropping = shown{} }
	d.dialog("flows-drop", tx.FlowEditDelete(), 400, func() bool { return ctl.dropping != (shown{}) }, shut, func(func() float32) {
		at := ctl.dropping
		t, ok := ctl.flows().Template(at.server, at.template)
		if !ok {
			return
		}
		title, text, do := tx.FlowDeleteTitle(say(tx, t.Name)), tx.FlowDeleteText(), tx.FlowEditDelete()
		if ctl.ofKongs(t) { // taking away what the user made of one of Kong's brings Kong's back
			title, text, do = tx.FlowRestoreTitle(say(tx, t.Name)), tx.FlowRestoreText(), tx.FlowRestoreDo()
		}
		d.sure(title, text, do, shut, func() { ctl.dropWorkflow(tx, at) })
	})
}
