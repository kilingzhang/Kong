package limits

import (
	"testing"
	"time"

	"kong/internal/kongproto"
)

func TestKeepRecentReadingsCoversPassingProbeFailures(t *testing.T) {
	start := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	now := start
	m := New(Options{HomeDir: t.TempDir(), Now: func() time.Time { return now }})

	reading := func(reason string, windows ...kongproto.LimitWindow) []kongproto.ProviderAccountLimits {
		return []kongproto.ProviderAccountLimits{{
			Driver:            kongproto.ProviderClaude,
			Email:             "a@example.com",
			CheckedAt:         now.Format(time.RFC3339),
			UnavailableReason: reason,
			Windows:           windows,
		}}
	}
	m.keepRecentReadings(reading("", kongproto.LimitWindow{ID: "five_hour", UsedPercent: 10}))

	// Repeated failures keep serving the reading under its original time.
	for _, age := range []time.Duration{5 * time.Minute, 20 * time.Minute} {
		now = start.Add(age)
		got := m.keepRecentReadings(reading("probeFailed"))
		if len(got[0].Windows) != 1 || got[0].CheckedAt != start.Format(time.RFC3339) {
			t.Fatalf("after %s got %+v, want the reading from %s", age, got[0], start)
		}
	}

	now = start.Add(lastGoodReadingTTL + time.Minute)
	if got := m.keepRecentReadings(reading("probeFailed")); got[0].UnavailableReason != "probeFailed" {
		t.Fatalf("expired reading still served: %+v", got[0])
	}
}
