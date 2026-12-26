package kit

import (
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/locales"
)

// ScheduleDate is a day as an editor picks it. A yearly schedule has no year,
// and a monthly one only the day.
type ScheduleDate struct{ Year, Month, Day string }

// ScheduleDateOf is the day of t.
func ScheduleDateOf(t time.Time) ScheduleDate {
	return ScheduleDate{strconv.Itoa(t.Year()), strconv.Itoa(int(t.Month())), strconv.Itoa(t.Day())}
}

// Numbers reads the parts, 0 for one that is missing.
func (d ScheduleDate) Numbers() (year int, month time.Month, day int) {
	year, _ = strconv.Atoi(d.Year)
	m, _ := strconv.Atoi(d.Month)
	day, _ = strconv.Atoi(d.Day)
	return year, time.Month(m), day
}

// scheduleYears is how many years ahead a task that runs once can be.
const scheduleYears = 10

// ScheduleDatePicker picks the day of a schedule of the type.
func ScheduleDatePicker(c *ui.Context, key string, tx locales.Messages, d *ScheduleDate, scheduleType string, disabled bool) {
	year, month, day := d.Numbers()
	pick := func(part, label string, value *string, from, to int, name func(int) string) {
		options := make([]SelectOption, 0, to-from+1)
		for n := from; n <= to; n++ {
			options = append(options, SelectOption{Value: strconv.Itoa(n), Label: name(n)})
		}
		SettingsSelect(c.Key(key+"-"+part), value, options).Label(label).MinWidth(84).Disabled(disabled)
	}
	longest, dayName := 31, func(n int) string { return MonthDayName(tx, n) }
	switch scheduleType {
	case agentproto.ScheduleTypeOnce:
		first := time.Now().Year()
		if year > 0 {
			first = min(first, year)
		}
		pick("year", tx.SchedTaskFieldYear(), &d.Year, first, max(time.Now().Year()+scheduleYears, year), func(n int) string { return YearName(tx, n) })
		longest = agentproto.DaysInMonth(year, month)
	case agentproto.ScheduleTypeYearly:
		longest = agentproto.DaysInMonth(2024, month) // a leap year has every date
	default:
		// A number alone, with no month before it, does not say that it is a day.
		dayName = func(n int) string { return tx.SchedTaskMonthDayFmt(MonthDayName(tx, n)) }
	}
	if scheduleType != agentproto.ScheduleTypeMonthly {
		pick("month", tx.SchedTaskFieldMonth(), &d.Month, 1, 12, func(n int) string { return MonthName(tx, n) })
	}
	if day > longest {
		d.Day = strconv.Itoa(longest) // the month picked is shorter
	}
	pick("day", tx.SchedTaskFieldDay(), &d.Day, 1, longest, dayName)
}

// ScheduleRepeatPicker picks whether a schedule repeats by the week, the month,
// or the year.
func ScheduleRepeatPicker(c *ui.Context, key string, tx locales.Messages, repeat *string, disabled bool) ui.Element {
	return SettingsSelect(c.Key(key), repeat, []SelectOption{
		{Value: agentproto.ScheduleTypeFixedTime, Label: tx.SchedTaskRepeatWeekly()},
		{Value: agentproto.ScheduleTypeMonthly, Label: tx.SchedTaskRepeatMonthly()},
		{Value: agentproto.ScheduleTypeYearly, Label: tx.SchedTaskRepeatYearly()},
	}).Label(tx.SchedTaskFieldRepeat()).MinWidth(100).Disabled(disabled)
}

// ScheduleDateHint says what happens in a month or a year without the day, ""
// while every one has it.
func ScheduleDateHint(tx locales.Messages, scheduleType string, d ScheduleDate) string {
	_, month, day := d.Numbers()
	switch {
	case scheduleType == agentproto.ScheduleTypeMonthly && day > 28:
		return tx.SchedTaskShortMonthHint()
	case scheduleType == agentproto.ScheduleTypeYearly && month == time.February && day == 29:
		return tx.SchedTaskLeapDayHint()
	}
	return ""
}
