package limits

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

// The agent keeps the reading it made when it started. The account it is signed
// in to is listed once, with the numbers read now.
func TestLimitsListsAnAccountOnce(t *testing.T) {
	now := time.Date(2026, 12, 30, 16, 0, 0, 0, time.UTC)
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"oauthAccount":{"emailAddress":"a@example.com","organizationUuid":"org"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"seven_day":{"utilization":16,"resets_at":"2027-01-04T07:00:00Z"}}`))
	}))
	defer srv.Close()
	m := New(Options{
		HomeDir: home, HTTPClient: srv.Client(), AllowNetworkFetch: true, Now: func() time.Time { return now },
		Env: map[string]string{
			"CLAUDE_CONFIG_DIR": home, "CLAUDE_CODE_OAUTH_TOKEN": "token", "CLAUDE_OAUTH_USAGE_BASE_URL": srv.URL,
			"GROK_HOME": filepath.Join(home, "none"), "GROK_LIMITS_DISABLE": "1", "OPENCODE_DATA_DIR": "off", "MAGPIE_USAGE_DISABLE": "1",
		},
		CodexLimitsProvider: func(context.Context, bool) []kongproto.ProviderAccountLimits {
			return []kongproto.ProviderAccountLimits{{
				Driver: kongproto.ProviderClaude, AccountKey: "claude:a@example.com", Email: "a@example.com", WorkspaceID: "org", InstanceIDs: []string{"default"},
				CheckedAt: now.Add(-24 * time.Hour).Format(time.RFC3339), Windows: []kongproto.LimitWindow{{ID: "seven_day", UsedPercent: 15}},
			}}
		},
	})
	got := m.Limits(context.Background(), true).Accounts
	if len(got) != 1 || len(got[0].Windows) != 1 || got[0].Windows[0].UsedPercent != 16 || len(got[0].InstanceIDs) != 1 {
		t.Fatalf("accounts = %+v, want one, read now, with its login", got)
	}
}
