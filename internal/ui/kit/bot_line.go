package kit

import (
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/locales"
)

// BotLineInput is what a bot's one-line status is built from.
type BotLineInput struct {
	Offline        bool
	Enabled        bool
	State          string
	LatestStatus   string
	LatestHeadline string
	LatestAtMs     int64
	Role           string
}

// BotLineFromView fills a BotLineInput from a bot view.
func BotLineFromView(v agentproto.BotView, offline bool) BotLineInput {
	return BotLineInput{
		Offline:        offline,
		Enabled:        v.Enabled,
		State:          v.State,
		LatestStatus:   v.LatestReportStatus,
		LatestHeadline: v.LatestHeadline,
		LatestAtMs:     v.LatestReportAt,
		Role:           v.Role,
	}
}

// BotSubtitle is the second line under a bot's name: offline or paused, then
// working, then the newest report ("Checked 14:00, nothing new" after a
// quiet check), then the role.
func BotSubtitle(tx locales.Messages, in BotLineInput, now time.Time) string {
	switch {
	case in.Offline:
		return tx.BotsOffline()
	case !in.Enabled:
		return tx.BotsStatePaused()
	case in.State == agentproto.BotStateWorking:
		return tx.BotsStateWorking()
	case in.LatestStatus == agentproto.BotReportNothing && in.LatestAtMs > 0:
		return tx.BotsCheckedNothing(FormatShortTimestamp(in.LatestAtMs, now))
	case strings.TrimSpace(in.LatestHeadline) != "":
		return strings.TrimSpace(in.LatestHeadline)
	case strings.TrimSpace(in.Role) != "":
		return strings.TrimSpace(in.Role)
	}
	return BotStateLabel(tx, in)
}

// BotStateLabel names a bot's state in one or two words.
func BotStateLabel(tx locales.Messages, in BotLineInput) string {
	switch {
	case in.Offline:
		return tx.BotsOffline()
	case !in.Enabled:
		return tx.BotsStatePaused()
	case in.State == agentproto.BotStateNeedsYou:
		return tx.BotsStateNeedsYou()
	case in.State == agentproto.BotStateWorking:
		return tx.BotsStateWorking()
	}
	return tx.BotsStateQuiet()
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
