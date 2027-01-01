package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// asked is a dialog that has the user confirm something.
type asked struct {
	Key   string
	Width float32
	// Open is where it says that it shows, and Shut puts it away unanswered.
	Open        func() *bool
	Shut        func()
	Title, Body string
	// Answers are its buttons, from left to right.
	Answers []answerButton
}

// answerButton is a button of a dialog. Danger is for what loses something, and
// Main for the usual answer.
type answerButton struct {
	Key, Label   string
	Main, Danger bool
	Run          func()
}

func (l look) dialog(key string, width float32, open func() *bool, shut func(), fill func(room kit.DialogRoom)) {
	surf := l.surf()
	kit.Dialog(live.Field(open), kit.DialogOpts{
		Key: key, Width: width, Radius: 14, Top: 18, Side: 18, Bottom: 18, Gap: 12, Ground: surf.PopoverBg, Edge: surf.PopoverBorder,
		Shade: .36, Shadow: s.BoxShadow{Y: 18, Blur: 48, Color: s.RGBA(0, 0, 0, .30)}, Shut: shut,
	}, func(_ ui.Element, room kit.DialogRoom) { fill(room) })
}

func (l look) asks(q asked) {
	l.dialog(q.Key, q.Width, q.Open, q.Shut, func(kit.DialogRoom) {
		ui.Column().Style(s.Gap(5), s.NoShrink(true)).Children(func() {
			ui.Text(q.Title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(l.P.Text))
			ui.Text(q.Body).Style(s.FontSize(kit.FontBody), s.TextColor(l.Tones.Secondary))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Justify(s.End)).Children(func() {
			for _, one := range q.Answers {
				l.answer(one)
			}
		})
	})
}

func (l look) answer(one answerButton) ui.Element {
	button := kit.SettingsButton[string]
	switch {
	case one.Danger:
		button = kit.SettingsDangerButton[string]
	case one.Main:
		button = kit.SettingsPrimaryButton[string]
	}
	return button(one.Key, l.P, one.Label).Style(s.MinHeight(kit.WorkspaceControlSize(28))).OnClick(one.Run)
}
