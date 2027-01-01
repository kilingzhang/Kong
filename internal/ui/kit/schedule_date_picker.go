package kit

import (
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/live"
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
func ScheduleDatePicker(key string, tx locales.Messages, d func() *ScheduleDate, scheduleType string, disabled func() bool) {
	pick := func(part, label string, value func(*ScheduleDate) *string, days func() (from, to int), name func(int) string) {
		SettingsSelect(live.Field(func() *string { return value(d()) }), func() []SelectOption {
			from, to := days()
			options := make([]SelectOption, 0, to-from+1)
			for n := from; n <= to; n++ {
				options = append(options, SelectOption{Value: strconv.Itoa(n), Label: name(n)})
			}
			return options
		}).Key(key + "-" + part).Label(label).Style(s.MinWidth(84)).Disabled(live.Of(disabled))
	}
	dayName := func(n int) string { return MonthDayName(tx, n) }
	longest := live.Of(func() int {
		year, month, _ := d().Numbers()
		switch scheduleType {
		case agentproto.ScheduleTypeOnce:
			return agentproto.DaysInMonth(year, month)
		case agentproto.ScheduleTypeYearly:
			return agentproto.DaysInMonth(2024, month) // a leap year has every date
		}
		return 31
	})
	if scheduleType == agentproto.ScheduleTypeOnce {
		pick("year", tx.SchedTaskFieldYear(), func(d *ScheduleDate) *string { return &d.Year }, func() (int, int) {
			now := time.Now().Year()
			year, _, _ := d().Numbers()
			if year <= 0 {
				return now, now + scheduleYears
			}
			return min(now, year), max(now+scheduleYears, year)
		}, func(n int) string { return YearName(tx, n) })
	}
	if scheduleType != agentproto.ScheduleTypeMonthly {
		pick("month", tx.SchedTaskFieldMonth(), func(d *ScheduleDate) *string { return &d.Month }, func() (int, int) { return 1, 12 }, func(n int) string { return MonthName(tx, n) })
	} else {
		// A number alone, with no month before it, does not say that it is a day.
		dayName = func(n int) string { return tx.SchedTaskMonthDayFmt(MonthDayName(tx, n)) }
	}
	ui.Watch(longest, func(longest, _ int) {
		if _, _, day := d().Numbers(); day > longest {
			d().Day = strconv.Itoa(longest) // the month picked is shorter
			live.Changed()
		}
	})
	pick("day", tx.SchedTaskFieldDay(), func(d *ScheduleDate) *string { return &d.Day }, func() (int, int) { return 1, longest() }, dayName)
}

// ScheduleRepeatPicker picks whether a schedule repeats by the week, the month,
// or the year.
func ScheduleRepeatPicker(key string, tx locales.Messages, repeat *ui.Signal[string], disabled func() bool) ui.Element {
	options := []SelectOption{
		{Value: agentproto.ScheduleTypeFixedTime, Label: tx.SchedTaskRepeatWeekly()},
		{Value: agentproto.ScheduleTypeMonthly, Label: tx.SchedTaskRepeatMonthly()},
		{Value: agentproto.ScheduleTypeYearly, Label: tx.SchedTaskRepeatYearly()},
	}
	return SettingsSelect(repeat, func() []SelectOption { return options }).Key(key).Label(tx.SchedTaskFieldRepeat()).Style(s.MinWidth(100)).Disabled(live.Of(disabled))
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
