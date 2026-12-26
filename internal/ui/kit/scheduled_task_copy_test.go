package kit

import (
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/locales"
)

func TestScheduledTaskState(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	once := func(runAt string) agentproto.ScheduledTaskSchedule {
		return agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeOnce, RunAt: runAt}
	}
	monthly := agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeMonthly, Day: 31, TimeOfDay: "10:00"}
	for name, tc := range map[string]struct {
		task   agentproto.ScheduledTask
		en, zh string
	}{
		"soon":       {agentproto.ScheduledTask{Enabled: true, Schedule: monthly, NextRunAt: "2026-12-25T14:00:00Z"}, "Next run in 2h", "下次运行：2小时后"},
		"days away":  {agentproto.ScheduledTask{Enabled: true, Schedule: monthly, NextRunAt: "2026-12-31T10:00:00Z"}, "Next run Dec 31 (in 6d)", "下次运行：12月31日（6天后）"},
		"their date": {agentproto.ScheduledTask{Enabled: true, Schedule: monthly, NextRunAt: "2026-12-30T20:00:00Z"}, "Next run Dec 31 (in 5d)", "下次运行：12月31日（5天后）"},
		"next year":  {agentproto.ScheduledTask{Enabled: true, Schedule: monthly, NextRunAt: "2027-01-31T02:00:00Z"}, "Next run Jan 31, 2027 (in 37d)", "下次运行：2027年1月31日（37天后）"},
		"due":        {agentproto.ScheduledTask{Enabled: true, Schedule: monthly, NextRunAt: "2026-12-25T11:50:00Z"}, "Next run now", "下次运行：现在"},
		"paused":     {agentproto.ScheduledTask{Schedule: monthly}, "Paused", "已暂停"},
		"over":       {agentproto.ScheduledTask{Enabled: true, Schedule: once("2026-12-25T10:00:00Z")}, "Finished", "已结束"},
		"once ahead": {agentproto.ScheduledTask{Enabled: true, Schedule: once("2027-01-24T10:00:00Z"), NextRunAt: "2027-01-24T10:00:00Z"}, "Next run in 30d", "下次运行：30天后"},
	} {
		for lang, want := range map[string]string{"en": tc.en, "zh-Hans": tc.zh} {
			if got := ScheduledTaskState(locales.In(lang), tc.task, "Asia/Shanghai", now); got != want {
				t.Errorf("%s: %q, want %q", name, got, want)
			}
		}
	}
}

func TestScheduledTaskNextRun(t *testing.T) {
	was := time.Local
	time.Local = time.FixedZone("CST", 8*60*60)
	t.Cleanup(func() { time.Local = was })
	now := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	for next, want := range map[string][2]string{
		"2026-12-26T01:30:00Z": {"30分钟后", "今天 09:30"},
		"2026-12-26T00:59:00Z": {"现在", "今天 08:59"},
		"2027-01-24T02:00:00Z": {"29天后", "2027年1月24日 10:00"},
	} {
		in, at, ok := ScheduledTaskNextRun(locales.In("zh-Hans"), agentproto.ScheduledTask{NextRunAt: next}, now)
		if !ok || in != want[0] || at != want[1] {
			t.Errorf("%s: %q, %q, %v, want %q", next, in, at, ok, want)
		}
	}
	if _, _, ok := ScheduledTaskNextRun(locales.In("en"), agentproto.ScheduledTask{}, now); ok {
		t.Error("a task without a time has a next run")
	}
	for tz, want := range map[string]string{"": "", "Asia/Shanghai": "", "Asia/Tokyo": "Asia/Tokyo"} {
		if got := ScheduledTaskZone(tz, now); got != want {
			t.Errorf("the zone to name for %q is %q, want %q", tz, got, want)
		}
	}
}
