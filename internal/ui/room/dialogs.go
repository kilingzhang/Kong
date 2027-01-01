package room

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// confirmSpec is a question asked before something that is hard to undo.
type confirmSpec struct {
	title, desc string
	ok          string
	danger      bool
	run         func()
	// other is a second way to go on, beside ok.
	other    string
	runOther func()
	// busy says that the answer is on its way, and problem why the last one did
	// not work out.
	busy    bool
	problem string
}

// confirm asks what spec tells while open is set: in the middle on the desktop,
// from below on the phone. Escape, a click outside, and a swipe down close it.
func (ctrl *Controller) confirm(p kit.Palette, tx locales.Messages, key string, open *bool, spec func() confirmSpec) {
	cancel := func() {
		if !spec().busy {
			*open = false
		}
	}
	live.From(func() bool { return spec().other != "" }, func(more bool) {
		width := float32(380)
		if more {
			width = 440
		}
		kit.Dialog(live.Field(func() *bool { return open }), kit.DialogOpts{
			Key: key, Width: width, Top: 20, Side: 20, Bottom: 18, Gap: 16, Shut: cancel,
		}, func(ui.Element, kit.DialogRoom) {
			live.From(spec, func(q confirmSpec) { ctrl.question(p, tx, key, q, cancel) })
		})
	})
}

// question is what a confirmation says, with the ways to answer it.
func (ctrl *Controller) question(p kit.Palette, tx locales.Messages, key string, q confirmSpec, cancel func()) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		ui.Text(q.title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
		if q.desc != "" {
			ui.Text(q.desc).Style(s.FontSize(kit.FontBody), s.LineHeight(1.4), s.TextColor(p.Muted))
		}
	})
	if q.problem != "" {
		ui.Text(q.problem).Style(s.FontSize(kit.FontBody), s.LineHeight(1.4), s.TextColor(p.Warning), s.MinWidth(0))
	}
	button := func(kind func(string, kit.Palette, string) ui.Element, name, label string, run func()) ui.Element {
		return kind(key+"-"+name, p, label).Style(s.MinHeight(kit.WorkspaceControlSize(30))).Disabled(q.busy).OnClick(run)
	}
	no := func() ui.Element { return button(kit.SettingsButton, "cancel", tx.RoomCancel(), cancel) }
	other := func() ui.Element { return button(kit.SettingsButton, "other", q.other, q.runOther) }
	yes := func() ui.Element {
		if q.danger {
			return button(kit.SettingsDangerButton, "ok", q.ok, q.run)
		}
		return button(kit.SettingsPrimaryButton, "ok", q.ok, q.run)
	}
	switch {
	case q.other == "":
		ui.Row().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
			no().Style(s.Grow(1), s.Basis(0))
			yes().Style(s.Grow(1), s.Basis(0))
		})
	case kit.IsPhoneWorkspace():
		// Three words do not fit beside each other there.
		ui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
			yes().Style(s.AlignSelf(s.Stretch))
			other().Style(s.AlignSelf(s.Stretch))
			no().Style(s.AlignSelf(s.Stretch))
		})
	default:
		ui.Row().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
			no()
			ui.Box().Style(s.Grow(1))
			other()
			yes()
		})
	}
}
