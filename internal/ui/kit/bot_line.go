package kit

import (
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/locales"
)

// BotRoutineWhen says in words what starts a routine, as its row shows it.
func BotRoutineWhen(tx locales.Messages, r agentproto.BotRoutine, timeZone string) string {
	if len(r.Triggers) == 0 {
		return ""
	}
	when := BotTriggerWhen(tx, r.Triggers[0], timeZone)
	if n := len(r.Triggers) - 1; n > 0 {
		return tx.BotsRoutineMoreTriggers(when, n)
	}
	return when
}

// BotTriggerWhen says one trigger in words.
func BotTriggerWhen(tx locales.Messages, t agentproto.BotTrigger, timeZone string) string {
	var parts []string
	add := func(value string, say func(string) string) {
		if value != "" {
			parts = append(parts, say(value))
		}
	}
	switch t.Type {
	case agentproto.BotTriggerSchedule:
		if t.EveryMinutes > 0 {
			return botEvery(tx, t.EveryMinutes)
		}
		return FormatScheduledTaskScheduleLabel(tx, t.Schedule(), timeZone)
	case agentproto.BotTriggerKongEvent:
		for _, e := range t.Events {
			parts = append(parts, tx.BotsWhenEvent(e))
		}
		add(t.Session, tx.BotsWhenSession)
		add(t.Project, tx.BotsWhenProject)
		add(t.Device, tx.BotsWhenDevice)
	case agentproto.BotTriggerWebhook:
		parts = append(parts, tx.BotsWhenWebhook())
	case agentproto.BotTriggerWatch:
		add(strings.TrimPrefix(strings.TrimPrefix(t.URL, "https://"), "http://"), tx.BotsWhenPage)
		add(t.Command, tx.BotsWhenCommand)
		add(t.App, tx.BotsWhenApp)
		parts = append(parts, botEvery(tx, t.EveryMinutes))
	}
	add(t.Filter, tx.BotsWhenFilter)
	return strings.Join(parts, " · ")
}

// botEvery says a pace in whole hours when it is one.
func botEvery(tx locales.Messages, minutes int) string {
	if minutes >= 60 && minutes%60 == 0 {
		return tx.BotsEveryHours(minutes / 60)
	}
	return tx.BotsEveryMinutes(max(minutes, 1))
}

// FormatShortTimestamp shows a time as "15:04" today, "01-02 15:04" this
// year, and with the year before that.
func FormatShortTimestamp(ms int64, now time.Time) string {
	if ms <= 0 {
		return ""
	}
	ts := time.UnixMilli(ms).Local()
	now = now.Local()
	switch {
	case ts.Year() == now.Year() && ts.YearDay() == now.YearDay():
		return ts.Format("15:04")
	case ts.Year() == now.Year():
		return ts.Format("01-02 15:04")
	default:
		return ts.Format("2006-01-02 15:04")
	}
}
