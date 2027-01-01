package kit

import (
	"time"

	"kong/locales"
)

// LastSeenStamp is a moment in the past in a few characters: how long ago it
// was, then the time of day, then the day.
func LastSeenStamp(tx locales.Messages, now time.Time, lastSeenMs int64) string {
	seenAt := time.UnixMilli(lastSeenMs)
	elapsed := max(now.Sub(seenAt), 0)
	switch {
	case elapsed < time.Minute:
		return tx.RemoteLastSeenMinsFmt(1)
	case elapsed < time.Hour:
		return tx.RemoteLastSeenMinsFmt(int(elapsed.Minutes()))
	case elapsed < 6*time.Hour:
		return tx.RemoteLastSeenHoursFmt(int(elapsed.Hours()))
	case seenAt.Year() == now.Year() && seenAt.YearDay() == now.YearDay():
		return seenAt.Local().Format("15:04")
	}
	return seenAt.Local().Format("01/02 15:04")
}
