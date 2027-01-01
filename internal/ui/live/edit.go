package live

import "github.com/egoist/mygo/ui"

// A widget that edits a value takes a signal: the text of a field, whether a
// switch is on, whether a menu is open. Field and Copy make one of Kong's
// state.

// Field is the state at tells, for a widget to edit: what the user changes is
// in it before the widget's OnChange runs, and the widget shows what anything
// else writes to it.
//
//	ui.TextInputBase(live.Field(func() *string { return &st.query }))
//
// at is asked again as state changes, so it may tell another place then, as the
// draft of another chat.
func Field[T comparable](at func() *T) *ui.Signal[T] {
	sig := ui.NewSignalFunc(*at(), func(was, now T) bool {
		if was == now {
			return true
		}
		// The write reaches the state here, not once the handler is over.
		*at() = now
		return false
	})
	follow(sig, func() T { return *at() })
	return sig
}

// Copy is a value of the state for a widget to ask for a change of, which the
// widget's OnChange does: read what the user chose with Peek there. The widget
// goes on showing the state, so it goes back if the change is refused.
//
//	on := live.Copy(func() bool { return bot.Enabled })
//	kit.SettingsSwitch(on).OnChange(func() { host.EnableBot(bot, on.Peek()) })
func Copy[T comparable](of func() T) *ui.Signal[T] {
	sig := ui.NewSignal(of())
	follow(sig, of)
	return sig
}

// follow sets sig to the state at every announcement, also to what it was when
// sig alone changed.
func follow[T comparable](sig *ui.Signal[T], of func() T) {
	ui.WatchFunc(Of(of), func(v, _ T) { sig.Set(v) }, func(T, T) bool { return false })
}

// Via is the state of tells, for a widget to edit through set: a tab, or a menu
// that only one of several may be, that has no place of its own that says so. set
// runs as the widget changes it, before the widget's OnChange, and the widget goes
// on showing the state, so it goes back if set refuses.
//
//	kit.PhonePopoverOrSheet(btn, kit.PhonePopoverSheetOpts{Open: live.Via(
//		func() bool { return st.menu == id },
//		func(on bool) { st.show(id, on) },
//	)}, …)
func Via[T comparable](of func() T, set func(T)) *ui.Signal[T] {
	wrote := false
	sig := ui.NewSignalFunc(outside(of), func(was, now T) bool {
		// As with Field, the state has it at once: the handler that goes on may
		// take the view away.
		if now != of() {
			wrote = true
			set(now)
		}
		return was == now
	})
	ui.Watch(sig.Get, func(_, _ T) {
		if wrote {
			wrote = false
			Changed()
		}
	})
	follow(sig, of)
	return sig
}
