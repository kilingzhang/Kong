package kit

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
	"kong/locales"
)

// WeekdayPicker switches days of the week on and off, Monday first. days maps
// 0, Sunday, to 6, and the last day that is on stays on.
func WeekdayPicker(key string, p Palette, tx locales.Messages, days func() map[int]bool, disabled func() bool) {
	w, h, radius, rim := float32(30), float32(26), float32(6), float32(1)
	if UsesTouchControls() || IsPhoneWorkspace() {
		w, h, radius, rim = 34, 32, 8, 0
	}
	gap := float32(4)
	if ScaledUpPhone() {
		w, gap = 27, 3 // all seven on one line
	}
	ui.Row().Key(key).Style(s.Gap(gap), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		for _, day := range []int{1, 2, 3, 4, 5, 6, 0} {
			on := live.Of(func() bool { return days()[day] })
			label := ScheduledTaskWeekdayLabel(tx, day)
			btn := ui.ButtonBase().Key(key+"-"+strconv.Itoa(day)).Label(label).Checked(on).Disabled(live.Of(disabled)).
				Style(s.Width(w), s.Height(h), s.Radius(radius), s.Align(s.Center), s.Justify(s.Center), s.Background(p.Text.Alpha(.06)), s.BorderWidth(rim), s.BorderColor(p.Text.Alpha(.12)), s.TextColor(p.Text),
					Hovered(s.Background(p.Hover)), s.Checked(s.Background(p.Accent), s.BorderColor(p.Accent), s.TextColor(p.AccentOnSolid)))
			ApplyTouchPressScale(btn, .93, false)
			btn.Children(func() {
				ui.Text(label).Style(s.FontSize(FontLabel), s.FontWeight(s.Weight(WeightMedium)))
			})
			btn.OnClick(func() {
				switch days := days(); {
				case !on():
					days[day] = true
				case len(days) > 1:
					delete(days, day)
				}
			})
		}
	})
}
