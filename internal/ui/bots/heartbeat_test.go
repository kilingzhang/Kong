package bots

import (
	"testing"
	"time"

	"kong/internal/agentproto"
)

func TestRoutineNextRunSkipsQuietHours(t *testing.T) {
	zone := "America/Los_Angeles"
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Skip("time zone data missing")
	}
	at := func(h, m int) string {
		return agentproto.FormatScheduledISO(time.Date(2026, 12, 14, h, m, 0, 0, loc))
	}
	quiet := agentproto.BotQuietHours{Enabled: true, Start: "22:00", End: "08:00"}
	every := agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: 15 * 60 * 1000}
	daily := agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "08:30"}
	for _, c := range []struct {
		name  string
		sched agentproto.ScheduledTaskSchedule
		quiet agentproto.BotQuietHours
		next  string
		want  string
	}{
		{"a tick in quiet hours waits for the window to end", every, quiet, at(3, 4), at(8, 4)},
		{"a tick outside quiet hours stays", every, quiet, at(9, 4), at(9, 4)},
		{"quiet hours off", every, agentproto.BotQuietHours{Start: "22:00", End: "08:00"}, at(3, 4), at(3, 4)},
		{"other routines run on time", daily, quiet, at(3, 4), at(3, 4)},
	} {
		task := agentproto.ScheduledTask{Schedule: c.sched, NextRunAt: c.next}
		if got := routineNextRunAt(task, c.quiet, zone); got != c.want {
			t.Errorf("%s: next = %s, want %s", c.name, got, c.want)
		}
	}
}
