package kit

import (
	"strings"
	"time"

	"github.com/egoist/mygo/i18n"
	"kong/locales"
)

// daysBefore counts the calendar days from ts to now.
func daysBefore(ts, now time.Time) int {
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }
	return int(day(now).Sub(day(ts)) / (24 * time.Hour))
}

// chatDay names a day the way people do: yesterday, today, tomorrow, the
// weekday within a week, and the date otherwise.
func chatDay(tx locales.Messages, ts, now time.Time, width i18n.Width) string {
	switch days := daysBefore(ts, now); {
	case days == 0:
		return tx.BotsToday()
	case days == 1:
		return tx.BotsYesterday()
	case days == -1:
		return tx.BotsTomorrow()
	case days > -7 && days < 7:
		return i18n.Weekdays(dateLanguage(tx), width, true)[ts.Weekday()]
	case ts.Year() == now.Year():
		return i18n.FormatDate(dateLanguage(tx), ts, i18n.DateOptions{Skeleton: "MMMd"})
	}
	return i18n.FormatDate(dateLanguage(tx), ts, i18n.DateOptions{Skeleton: "yMMMd"})
}

// dateLanguage is the language the app shows, with the user's region when the
// computer speaks the same one.
func dateLanguage(tx locales.Messages) string {
	tag, system := tx.DateLanguage(), i18n.Locale()
	if lang, _, _ := strings.Cut(tag, "-"); system == lang || strings.HasPrefix(system, lang+"-") {
		return system
	}
	return tag
}

// ChatListTime is the time beside a chat in a list: the hour today, and the
// day before that.
func ChatListTime(tx locales.Messages, ms int64, now time.Time) string {
	if ms <= 0 {
		return ""
	}
	ts := time.UnixMilli(ms).Local()
	if now = now.Local(); daysBefore(ts, now) <= 0 {
		return ts.Format("15:04")
	}
	return chatDay(tx, ts, now, i18n.Abbreviated)
}

// ChatTime is a moment in words: "Today 08:30", "Tomorrow 17:00".
func ChatTime(tx locales.Messages, at, now time.Time) string {
	at, now = at.Local(), now.Local()
	return chatDay(tx, at, now, i18n.Wide) + " " + at.Format("15:04")
}
