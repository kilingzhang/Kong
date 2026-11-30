package kit

import "github.com/egoist/mygo/ui"

type noticeDismissal[T comparable] struct {
	occurrence T
	dismissed  bool
}

// NoticeDismissAction hides a keyed notice for the rest of its current occurrence.
// Call it before building children or starting any notice-specific timers.
func NoticeDismissAction[T comparable](notice ui.Element, occurrence T) func() {
	state := ui.Local(notice, "notice-dismissal", func() noticeDismissal[T] {
		return noticeDismissal[T]{occurrence: occurrence}
	})
	if state.occurrence != occurrence {
		*state = noticeDismissal[T]{occurrence: occurrence}
	}
	if state.dismissed {
		notice.Hidden(true)
		return nil
	}
	return func() { state.dismissed = true }
}

// NoticeCloseButton renders the trailing dismiss control inside a notice.
func NoticeCloseButton(c *ui.Context, p Palette, label string, color ui.Color, dismiss func()) {
	size := WorkspaceControlSize(c, 22)
	btn := ui.ButtonBase(c.Key("notice-close")).Size(size, size).Radius(6).Center().Shrink(0).
		KeepFocus().Label(label).Tooltip(label)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if TouchHover(c, btn) {
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		CloseIcon.StandardView(c, color)
	})
	btn.OnClick(func() {
		PlayTouchHapticLight(c)
		dismiss()
	})
}
