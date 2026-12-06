package kongproto

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Window describes a resolved daily or hourly reporting window.
type Window struct {
	Days       int
	SinceDay   string
	UntilDay   string
	TimeZone   string
	Resolution Resolution
	SinceTime  time.Time
	UntilTime  time.Time
}

// ResolveLocation resolves an IANA timezone name, defaulting to time.Local or UTC.
func ResolveLocation(name string) (*time.Location, string) {
	clean := strings.TrimSpace(name)
	if clean != "" {
		if loc, err := time.LoadLocation(clean); err == nil {
			return loc, loc.String()
		}
	}
	loc := time.Local
	if loc == nil {
		loc = time.UTC
	}
	resolved := loc.String()
	if resolved == "" || resolved == "Local" {
		if tz := time.Now().Location().String(); tz != "" && tz != "Local" {
			resolved = tz
		} else {
			resolved = "UTC"
		}
	}
	return loc, resolved
}

// MakeWindow builds a Window aligned with T3 Code's makeWindow rules:
// - days <= 1 -> hourly resolution over the last 24 hours floored to the minute
// - days > 1 -> daily resolution using calendar-date arithmetic in loc
func MakeWindow(days int, now time.Time, loc *time.Location) Window {
	if days <= 0 {
		days = 30
	}
	if now.IsZero() {
		now = time.Now()
	}
	if loc == nil {
		loc, _ = ResolveLocation("")
	}
	tzName := loc.String()
	if tzName == "" {
		tzName = "UTC"
	}

	if days == 1 {
		floored := now.Truncate(time.Minute)
		since := floored.Add(-24 * time.Hour)
		return Window{
			Days:       1,
			SinceDay:   since.In(loc).Format("2006-01-02"),
			UntilDay:   floored.In(loc).Format("2006-01-02"),
			TimeZone:   tzName,
			Resolution: ResolutionHour,
			SinceTime:  since.UTC(),
			UntilTime:  floored.UTC(),
		}
	}

	localNow := now.In(loc)
	y, m, d := localNow.Date()
	untilUTC := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	sinceUTC := untilUTC.AddDate(0, 0, -(days - 1))
	return Window{
		Days:       days,
		SinceDay:   sinceUTC.Format("2006-01-02"),
		UntilDay:   untilUTC.Format("2006-01-02"),
		TimeZone:   tzName,
		Resolution: ResolutionDay,
	}
}

// ToInput converts a Window to an RPC SummaryInput.
func (w Window) ToInput(forceRefresh bool) SummaryInput {
	in := SummaryInput{
		SinceDay:     w.SinceDay,
		UntilDay:     w.UntilDay,
		TimeZone:     w.TimeZone,
		Resolution:   w.Resolution,
		ForceRefresh: forceRefresh,
	}
	if w.Resolution == ResolutionHour && !w.SinceTime.IsZero() && !w.UntilTime.IsZero() {
		in.SinceTime = w.SinceTime.UTC().Format(time.RFC3339)
		in.UntilTime = w.UntilTime.UTC().Format(time.RFC3339)
	}
	return in
}

// EnumerateDays generates inclusive YYYY-MM-DD days from sinceDay to untilDay using UTC calendar dates.
func EnumerateDays(sinceDay, untilDay string) []string {
	start, err := time.Parse("2006-01-02", strings.TrimSpace(sinceDay))
	if err != nil {
		return nil
	}
	end, err := time.Parse("2006-01-02", strings.TrimSpace(untilDay))
	if err != nil || end.Before(start) {
		return nil
	}
	var out []string
	for cur := start; !cur.After(end) && len(out) < 730; cur = cur.AddDate(0, 0, 1) {
		out = append(out, cur.Format("2006-01-02"))
	}
	return out
}

// EnumerateHourStarts generates hourly RFC3339 timestamps inside [sinceTime, untilTime).
func EnumerateHourStarts(sinceTime, untilTime time.Time) []string {
	if sinceTime.IsZero() || untilTime.IsZero() || !untilTime.After(sinceTime) {
		return nil
	}
	start := sinceTime.UTC().Truncate(time.Hour)
	if start.Before(sinceTime.UTC()) {
		start = start.Add(time.Hour)
	}
	// If sinceTime was already aligned to an hour or offset by minutes matching T3's 24 slots,
	// step from sinceTime in 1h increments up to 48 slots so 24 points always enumerate cleanly.
	_ = start
	var out []string
	cur := sinceTime.UTC()
	for len(out) < 48 && cur.Before(untilTime.UTC()) {
		out = append(out, cur.Format(time.RFC3339))
		cur = cur.Add(time.Hour)
	}
	return out
}

// FormatCount formats an integer with comma thousands separators.
func FormatCount(v int64) string {
	if v < 0 {
		if v == math.MinInt64 {
			// -v overflows back to itself; group the digits of the magnitude instead.
			return "-" + FormatCount(math.MaxInt64/1000) + "," + strconv.FormatInt(math.MaxInt64%1000+1, 10)
		}
		return "-" + FormatCount(-v)
	}
	s := strconv.FormatInt(v, 10)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		b.WriteByte(',')
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// FormatTokens formats token quantities identically to T3 Code's formatTokens:
// values < 1000 render as integers; >= 1000 pick suffix after rounding so 999,999 -> "1M".
func FormatTokens(value int64) string {
	if value < 0 {
		if value == math.MinInt64 {
			// -value overflows back to itself; the rounded display is the same one unit up.
			value++
		}
		return "-" + FormatTokens(-value)
	}
	if value < 1000 {
		return strconv.FormatInt(value, 10)
	}
	units := []string{"", "K", "M", "B", "T"}
	f := float64(value)
	tier := 0
	for tier < len(units)-1 && f >= 1000 {
		f /= 1000
		tier++
	}
	decimals := 2
	if f >= 100 {
		decimals = 0
	} else if f >= 10 {
		decimals = 1
	}
	pow := math.Pow(10, float64(decimals))
	rounded := math.Round(f*pow) / pow
	if rounded >= 1000 && tier < len(units)-1 {
		rounded /= 1000
		tier++
		if rounded >= 100 {
			decimals = 0
		} else if rounded >= 10 {
			decimals = 1
		} else {
			decimals = 2
		}
		pow = math.Pow(10, float64(decimals))
		rounded = math.Round(rounded*pow) / pow
	}
	num := strconv.FormatFloat(rounded, 'f', decimals, 64)
	if decimals > 0 {
		num = strings.TrimRight(num, "0")
		num = strings.TrimRight(num, ".")
	}
	return num + units[tier]
}

// FormatUSD formats a non-negative or signed USD figure with two decimals and thousands separators.
func FormatUSD(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "$0.00"
	}
	neg := value < 0
	if neg {
		value = -value
	}
	cents := int64(math.Round(value * 100))
	dollars := cents / 100
	rem := cents % 100
	out := fmt.Sprintf("$%s.%02d", FormatCount(dollars), rem)
	if neg && cents > 0 {
		return "-" + out
	}
	return out
}

// FormatPercent formats a share [0..1] identically to T3 Code's formatPercent.
func FormatPercent(share float64) string {
	if math.IsNaN(share) || math.IsInf(share, 0) || share <= 0 {
		return "0%"
	}
	pct := share * 100
	if pct < 0.1 {
		return "<0.1%"
	}
	s := strconv.FormatFloat(pct, 'f', 1, 64)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	return s + "%"
}

// FormatCompactDuration formats a duration in short English/numeric units like "2h 5m" or "3d 4h".
func FormatCompactDuration(d time.Duration) string {
	if d <= 0 {
		return "0m"
	}
	mins := int64(math.Floor(d.Minutes()))
	if mins < 60 {
		return fmt.Sprintf("%dm", max(1, mins))
	}
	hours := mins / 60
	remMins := mins % 60
	if hours < 24 {
		if remMins == 0 {
			return fmt.Sprintf("%dh", hours)
		}
		return fmt.Sprintf("%dh %dm", hours, remMins)
	}
	days := hours / 24
	remHours := hours % 24
	if remHours == 0 {
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%dd %dh", days, remHours)
}
