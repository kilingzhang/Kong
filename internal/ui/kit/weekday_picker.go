package kit

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"kong/locales"
)

// WeekdayPicker switches days of the week on and off, Monday first. days maps
// 0, Sunday, to 6, and the last day that is on stays on.
func WeekdayPicker(c *ui.Context, key string, p Palette, tx locales.Messages, days map[int]bool, disabled bool) {
	w, h, radius := float32(30), float32(26), float32(6)
	touch := UsesTouchControls(c) || IsPhoneWorkspace(c)
	if touch {
		w, h, radius = 34, 32, 8
	}
	gap := float32(4)
	if ScaledUpPhone(c) {
		w, gap = 27, 3 // all seven on one line
	}
	ui.Row(c.Key(key)).Gap(gap).AlignItems(ui.Center).Shrink(0).Children(func() {
		for _, day := range []int{1, 2, 3, 4, 5, 6, 0} {
			on := days[day]
			label := ScheduledTaskWeekdayLabel(tx, day)
			btn := ui.ButtonBase(c.Key(key+"-"+strconv.Itoa(day))).Label(label).Checked(on).Size(w, h).Radius(radius).Center().Disabled(disabled)
			fill, rim, tone := p.Text.Alpha(.06), p.Text.Alpha(.12), p.Text
			switch {
			case on:
				fill, rim, tone = p.Accent, p.Accent, p.AccentOnSolid
			case TouchHover(c, btn):
				fill = p.Hover
			}
			btn.Background(fill)
			if !touch {
				btn.Border(1, rim)
			}
			ApplyTouchPressScale(c, btn, .93, MotionContextDisabled(c))
			btn.Children(func() { ui.Text(c, label).FontSize(FontLabel).FontWeight(WeightMedium).TextColor(tone) })
			btn.OnClick(func() {
				switch {
				case !on:
					days[day] = true
				case len(days) > 1:
					delete(days, day)
				}
			})
		}
	})
}
