package settings

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// numberFieldWidth holds a number with two decimals beside its two buttons.
const numberFieldWidth = 112

// toggleRow is a setting that is on or off: on tells which, and set changes it.
func toggleRow[D ui.StringValue](p kit.Palette, key, title string, detail D, on func() bool, set func(on bool)) {
	kit.SettingsRow(p, title, detail, func() { toggle(key, title, on, set) })
}

func toggle(key, label string, on func() bool, set func(on bool)) ui.Element {
	return kit.SettingsSwitch(live.Via(on, set)).Key(key).Label(label)
}

// pick is a choice from a list: at tells the value that holds, and set takes
// another.
func pick(key, label string, at func() string, options func() []kit.SelectOption, set func(value string)) ui.Element {
	return kit.SettingsSelect(live.Via(at, set), options).Key(key).Label(label)
}

// SwitchSetting is a setting that is on or off, kept in the preferences.
func (s *Controller) SwitchSetting(p kit.Palette, key, title, detail string, value *bool) {
	toggleRow(p, key, title, detail, func() bool { return *value }, func(on bool) {
		*value = on
		s.host.PreferencesChanged()
	})
}

// SelectSetting is a setting chosen from options, kept in the preferences.
func (s *Controller) SelectSetting(p kit.Palette, key, title string, value *string, options []kit.SelectOption) {
	kit.SettingsRow(p, title, "", func() {
		pick(key, title, func() string { return *value }, func() []kit.SelectOption { return options }, func(to string) {
			*value = to
			s.host.PreferencesChanged()
		}).Style(style.Width(180), style.MinHeight(kit.WorkspaceControlSize(28)))
	})
}

// segments are a few choices side by side: at is the place of the one that
// holds, and choose takes another.
func segments(key, label string, at func() int, choose func(i int), labels ...string) ui.Element {
	return kit.SettingsSegmented(key, live.Via(at, choose), labels...).Label(label)
}

// ruled are the lines of a card made from a list, with a rule between them.
func ruled[T any, K comparable](p kit.Palette, items func() []T, key func(T) K, line func(key K, item func() T)) {
	ruledBy(func() { kit.SettingsRule(p) }, items, key, line)
}

// ruledBy is ruled with a rule of its own.
func ruledBy[T any, K comparable](rule func(), items func() []T, key func(T) K, line func(key K, item func() T)) {
	items = live.Memo(items)
	live.Each(items, key, func(k K, item func() T) {
		ui.Show(live.Of(func() bool { all := items(); return len(all) > 0 && key(all[0]) != k }), rule)
		line(k, item)
	})
}

// emptyNote stands in a card that has nothing to show, and says why.
func emptyNote[V ui.StringValue](p kit.Palette, text V) {
	ui.Text(text).Style(style.FontSize(kit.FontBody), style.LineHeight(1.45), style.TextColor(p.Muted), style.Padding(12, 0))
}

// labeled is a field of a form below its label.
func labeled(p kit.Palette, label string, field func()) { labeledBy(6, p, label, field) }

// labeledBy is labeled with gap between the two.
func labeledBy(gap float32, p kit.Palette, label string, field func()) {
	ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(gap)).Children(func() {
		ui.Text(label).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text))
		field()
	})
}

// formProblem says below a form what is wrong with it, while something is.
func formProblem(p kit.Palette, problem func() string) {
	kit.SomeText(problem, style.FontSize(kit.FontLabel), style.LineHeight(1.4), style.TextColor(p.Danger))
}

// noted is a remark below a line across a card, while there is one.
func noted[V style.ColorValue](p kit.Palette, color V, text func() string) {
	live.Show(func() bool { return text() != "" }, func() {
		kit.SettingsRule(p)
		ui.Text(live.Of(text)).Style(style.FontSize(kit.FontLabel), style.TextColor(color), style.Width(style.Fill)).Selectable()
	})
}

// saveRow holds the button that saves a part of a page, at the end of the line,
// with what came of it before.
func saveRow(p kit.Palette, said func() (string, style.Color), button func()) {
	text, color := live.Two(said)
	ui.Row().Style(style.Width(style.Fill), style.Padding(9, 0), style.Gap(8), style.Justify(style.End)).Children(func() {
		ui.Show(func() bool { return text() != "" }, func() {
			ui.Text(text).Style(style.FontSize(kit.FontLabel), style.TextColor(color), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
		})
		button()
	})
}
