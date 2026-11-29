package kit

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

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
	case agentproto.ProfileSlotVerifier:
		return tx.SchedProfilesSlotVerifier()
	case agentproto.ProfileSlotResearcher:
		return tx.SchedProfilesSlotResearcher()
	default:
		return id
	}
}

func scheduledTaskWeekdayLabel(tx locales.Messages, day int) string {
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
			return tx.SchedTaskLabelOnceFmt(parsed.Local().Format("2006-01-02 15:04"))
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
		days := agentproto.NormalizeWeekdays(sched.Weekdays)
		if len(days) == 0 {
			return tx.SchedTaskLabelDailyAtFmt(timeStr)
		}
		if len(days) == 5 && slices.Equal(days, []int{1, 2, 3, 4, 5}) {
			return tx.SchedTaskLabelWeekdaysAtFmt(timeStr)
		}
		parts := make([]string, 0, len(days))
		for _, d := range days {
			parts = append(parts, scheduledTaskWeekdayLabel(tx, d))
		}
		return tx.SchedTaskLabelDaysAtFmt(strings.Join(parts, ", "), timeStr)
	}
}

// FormatScheduledRelativeTime formats an ISO-8601 timestamp relative to now.
func FormatScheduledRelativeTime(tx locales.Messages, isoStr string, now time.Time) string {
	t, ok := agentproto.ParseScheduledISO(isoStr)
	if !ok {
		return isoStr
	}
	diff := t.Sub(now)
	abs := diff
	if abs < 0 {
		abs = -abs
	}
	var unit string
	switch {
	case abs < time.Minute:
		unit = "<1m"
	case abs < time.Hour:
		unit = fmt.Sprintf("%dm", int(math.Round(abs.Minutes())))
	case abs < 24*time.Hour:
		unit = fmt.Sprintf("%dh", int(math.Round(abs.Hours())))
	default:
		unit = fmt.Sprintf("%dd", int(math.Round(abs.Hours()/24)))
	}
	if diff >= 0 {
		return tx.SchedTaskRelativeIn(unit)
	}
	return tx.SchedTaskRelativeAgo(unit)
}
