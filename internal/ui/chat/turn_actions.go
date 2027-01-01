package chat

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	// turnCopyShown is how long the copy button under a message says that it
	// did its work.
	turnCopyShown = 1260 * time.Millisecond
	turnIconRoom  = float32(22)
)

var turnActionFade = ui.Animation{Duration: 120 * time.Millisecond, Ease: kit.PixelEaseOut}

// turnActionInset is the room at each side of an action's icon that the wider
// action on touch screens adds. A row of actions takes it back at its outer
// edge, so the icon stays in line with the text.
func turnActionInset() float32 {
	w, _ := kit.TurnActionSize()
	return (w - turnIconRoom) / 2
}

// fadesTo has the actions under a message come and go.
func fadesTo(row ui.Element, alpha func() float32) {
	row.Style(s.Opacity(live.Of(alpha)))
	if !kit.MotionContextDisabled() {
		row.Style(ui.Animate(&ui.Transition{Animation: turnActionFade, Opacity: true}))
	}
}

// turnAction is a button under a message. It turns while busy, if given, and
// is tinted while active, if given.
func (l look) turnAction(label func() string, busy, active func() bool, icon func(tone func() s.Color)) ui.Element {
	w, h := kit.TurnActionSize()
	live.Else(&busy, false)
	btn := ui.ButtonBase().Style(s.Width(w), s.Height(h), s.Radius(min(w, h)/2)).Disabled(live.Of(busy))
	words := live.Of(label)
	btn.Label(words).Tooltip(words)
	kit.StyleTurnAction(btn, l.P, active)
	over, down := kit.Over(btn), kit.Down(btn)
	tone := func() s.Color {
		switch {
		case active != nil && active():
			return l.P.Accent
		case over() || down():
			return l.P.Text
		}
		return l.Tones.Secondary
	}
	return btn.Children(func() {
		live.Show(busy, func() {
			kit.RenderPixelOrbitSpinner(12.5, l.T.Dark, l.P, kit.MotionContextDisabled())
		}, func() { icon(live.Of(tone)) })
	})
}

// copyAction is a button under a message that copies it. copied holds for a
// moment after say.
func (l look) copyAction(label, done string, text func() string, copied func() bool, say func()) {
	l.turnAction(func() string {
		if copied() {
			return done
		}
		return label
	}, nil, copied, func(tone func() s.Color) {
		kit.SwappingIcon(copied, func() { kit.CopyIcon.StandardView(tone) }, func() { kit.CopiedIcon.StandardView(tone) })
	}).OnClick(func() {
		kit.PlayTouchHapticSuccess()
		ui.Current().WriteClipboard(text())
		say()
	})
}
