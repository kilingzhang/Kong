package kit

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/i18n"
	"kong/internal/agentproto"
	"kong/locales"
)

// ExecutionProfileSlotTitle returns the localized display title for an execution profile slot ID.
func ExecutionProfileSlotTitle(tx locales.Messages, id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case agentproto.ProfileSlotInherit:
		return tx.SchedProfilesSlotInherit()
	case agentproto.ProfileSlotPlanner:
		return tx.SchedProfilesSlotPlanner()
	case agentproto.ProfileSlotExecutor:
		return tx.SchedProfilesSlotExecutor()
	default:
		return id
	}
}

// ScheduledTaskWeekdayLabel is the shortest name of a day of the week, 0 for
// Sunday.
func ScheduledTaskWeekdayLabel(tx locales.Messages, day int) string {
	switch day {
	case 0:
		return tx.SchedTaskWeekdaySu()
	case 1:
		return tx.SchedTaskWeekdayMo()
	case 2:
		return tx.SchedTaskWeekdayTu()
	case 3:
		return tx.SchedTaskWeekdayWe()
	case 4:
		return tx.SchedTaskWeekdayTh()
	case 5:
		return tx.SchedTaskWeekdayFr()
	case 6:
		return tx.SchedTaskWeekdaySa()
	default:
		return ""
	}
}

// ScheduledTaskShortZone returns a short readable timezone label for UI hints.
func ScheduledTaskShortZone(tz string) string {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return ""
	}
	if tz == "Etc/UTC" || tz == "UTC" || tz == "GMT" {
		return "UTC"
	}
	if loc, err := time.LoadLocation(tz); err == nil {
		name, _ := time.Now().In(loc).Zone()
		if name != "" {
			return name
		}
	}
	if slash := strings.LastIndex(tz, "/"); slash >= 0 && slash+1 < len(tz) {
		return tz[slash+1:]
	}
	return tz
}

// FormatScheduledTaskScheduleLabel formats a scheduled task cadence summary for UI labels.
func FormatScheduledTaskScheduleLabel(tx locales.Messages, sched agentproto.ScheduledTaskSchedule, tz string) string {
	switch sched.Type {
	case agentproto.ScheduleTypeWebhook:
		return tx.SchedTaskLabelOnWebhook()
	case agentproto.ScheduleTypeOnce:
		if parsed, ok := agentproto.ParseScheduledISO(sched.RunAt); ok {
			// A moment, so the clock of this device tells it.
			return tx.SchedTaskLabelOnceFmt(parsed.Local().Format("2006-01-02 15:04 MST"))
		}
		return tx.SchedTaskLabelOnceFmt(sched.RunAt)
	case agentproto.ScheduleTypeInterval:
		mins := float64(sched.EveryMs) / 60_000.0
		if mins < 1 {
			mins = 1
		}
		var minStr string
		if math.Abs(mins-math.Round(mins)) < 1e-6 {
			minStr = strconv.Itoa(int(math.Round(mins)))
		} else {
			minStr = strconv.FormatFloat(mins, 'f', 1, 64)
		}
		return tx.SchedTaskLabelEveryMinFmt(minStr)
	default:
		timeStr := sched.TimeOfDay
		if shortZ := ScheduledTaskShortZone(tz); shortZ != "" {
			timeStr = timeStr + " " + shortZ
		}
		switch sched.Type {
		case agentproto.ScheduleTypeMonthly:
			return tx.SchedTaskLabelMonthlyAtFmt(MonthDayName(tx, sched.Day), timeStr)
		case agentproto.ScheduleTypeYearly:
			date := time.Date(2024, time.Month(sched.Month), sched.Day, 0, 0, 0, 0, time.UTC)
			return tx.SchedTaskLabelYearlyAtFmt(i18n.FormatDate(dateLanguage(tx), date, i18n.DateOptions{Skeleton: "MMMd"}), timeStr)
		}
		days := agentproto.NormalizeWeekdays(sched.Weekdays)
		if len(days) == 0 {
			return tx.SchedTaskLabelDailyAtFmt(timeStr)
		}
		if len(days) == 5 && slices.Equal(days, []int{1, 2, 3, 4, 5}) {
			return tx.SchedTaskLabelWeekdaysAtFmt(timeStr)
		}
		// Monday first, as the picker has them.
		names, parts := i18n.Weekdays(dateLanguage(tx), i18n.Abbreviated, true), make([]string, 0, len(days))
		for i := range 7 {
			if d := (i + 1) % 7; slices.Contains(days, d) {
				parts = append(parts, names[d])
			}
		}
		return tx.SchedTaskLabelDaysAtFmt(strings.Join(parts, tx.ListSeparator()), timeStr)
	}
}

// YearName, MonthName, and MonthDayName are the parts of a date as the language
// writes each on its own, such as 24日.
func YearName(tx locales.Messages, year int) string {
	return i18n.FormatDate(dateLanguage(tx), time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC), i18n.DateOptions{Skeleton: "y"})
}

func MonthName(tx locales.Messages, month int) string {
	return i18n.Months(dateLanguage(tx), i18n.Abbreviated, true)[month-1]
}

func MonthDayName(tx locales.Messages, day int) string {
	return i18n.FormatDate(dateLanguage(tx), time.Date(2024, 1, day, 0, 0, 0, 0, time.UTC), i18n.DateOptions{Skeleton: "d"})
}

// ScheduledTaskOver reports whether the time of a task that runs once has
// passed, so nothing runs it any more.
func ScheduledTaskOver(task agentproto.ScheduledTask, now time.Time) bool {
	if task.Schedule.Type != agentproto.ScheduleTypeOnce || task.NextRunAt != "" || task.LastRunStatus == agentproto.ScheduledRunStatusRunning {
		return false
	}
	at, ok := agentproto.ParseScheduledISO(task.Schedule.RunAt)
	return ok && !at.After(now)
}

// ScheduledTaskState says what a task waits for. A run more than a day away
// has its date too, in the time zone tz of the task's computer.
func ScheduledTaskState(tx locales.Messages, task agentproto.ScheduledTask, tz string, now time.Time) string {
	switch {
	case ScheduledTaskOver(task, now):
		return tx.SchedTaskStatusFinished()
	case !task.Enabled:
		return tx.SchedTaskStatusPaused()
	case task.Schedule.Type == agentproto.ScheduleTypeWebhook:
		return tx.SchedTaskStatusListening()
	}
	next, ok := agentproto.ParseScheduledISO(task.NextRunAt)
	if !ok {
		return tx.SchedTaskStatusNotScheduled()
	}
	when := relativeTime(tx, max(0, next.Sub(now)))
	if next.Sub(now) < 24*time.Hour || task.Schedule.Type == agentproto.ScheduleTypeOnce {
		return tx.SchedTaskNextRunFmt(when)
	}
	if loc, err := time.LoadLocation(tz); err == nil && tz != "" {
		next, now = next.In(loc), now.In(loc)
	}
	skeleton := "MMMd"
	if next.Year() != now.Year() {
		skeleton = "yMMMd"
	}
	return tx.SchedTaskNextRunOnFmt(i18n.FormatDate(dateLanguage(tx), next, i18n.DateOptions{Skeleton: skeleton}), when)
}

// ScheduledTaskNextRun says when a task runs next: how long that is from now, and
// the moment on this device's clock. It reports false for a task without a time.
func ScheduledTaskNextRun(tx locales.Messages, task agentproto.ScheduledTask, now time.Time) (in, at string, ok bool) {
	next, ok := agentproto.ParseScheduledISO(task.NextRunAt)
	if !ok {
		return "", "", false
	}
	return relativeTime(tx, max(0, next.Sub(now))), ChatTime(tx, next, now), true
}

// ScheduledTaskZone is the time zone to name beside the times of a task: tz, or
// none where the clocks there and here show the same.
func ScheduledTaskZone(tz string, now time.Time) string {
	loc, err := time.LoadLocation(tz)
	if err != nil || tz == "" {
		return tz
	}
	_, there := now.In(loc).Zone()
	if _, here := now.Local().Zone(); there == here {
		return ""
	}
	return tz
}

// FormatScheduledRelativeTime formats an ISO-8601 timestamp relative to now.
func FormatScheduledRelativeTime(tx locales.Messages, isoStr string, now time.Time) string {
	t, ok := agentproto.ParseScheduledISO(isoStr)
	if !ok {
		return isoStr
	}
	return relativeTime(tx, t.Sub(now))
}

func relativeTime(tx locales.Messages, diff time.Duration) string {
	value, unit, o := 0.0, i18n.RelativeSecond, i18n.RelativeTimeOptions{Style: i18n.RelativeNarrow}
	switch abs := diff.Abs(); {
	case abs < time.Minute:
		o.Auto = true // "now"
	case abs < time.Hour:
		value, unit = math.Round(diff.Minutes()), i18n.RelativeMinute
	case abs < 24*time.Hour:
		value, unit = math.Round(diff.Hours()), i18n.RelativeHour
	default:
		value, unit = math.Round(diff.Hours()/24), i18n.RelativeDay
	}
	return i18n.FormatRelativeTime(dateLanguage(tx), value, unit, o)
}
