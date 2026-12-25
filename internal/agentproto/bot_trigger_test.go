package agentproto

import "testing"

func TestBotTriggerDates(t *testing.T) {
	for _, tc := range []struct {
		trigger BotTrigger
		want    string // the type of schedule, "" for one that is refused
	}{
		{BotTrigger{TimeOfDay: "9:00", Weekdays: []int{1}}, ScheduleTypeFixedTime},
		{BotTrigger{TimeOfDay: "9:00", Day: 31}, ScheduleTypeMonthly},
		{BotTrigger{TimeOfDay: "9:00", Day: 29, Month: 2}, ScheduleTypeYearly},
		{BotTrigger{TimeOfDay: "9:00", Day: 30, Month: 2}, ""},
		{BotTrigger{TimeOfDay: "9:00", Month: 2}, ""},
		{BotTrigger{TimeOfDay: "9:00", Day: 1, Weekdays: []int{1}}, ""},
		{BotTrigger{EveryMinutes: 60, Day: 1}, ""},
	} {
		tc.trigger.Type = BotTriggerSchedule
		got, err := validateBotTrigger(tc.trigger)
		if (err == nil) != (tc.want != "") || err == nil && got.Schedule().Type != tc.want {
			t.Errorf("%+v = %+v, %v, want %q", tc.trigger, got.Schedule(), err, tc.want)
		}
	}
}
