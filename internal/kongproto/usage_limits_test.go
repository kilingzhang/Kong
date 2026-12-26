package kongproto

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMakeWindowAndFormatters(t *testing.T) {
	loc, _ := ResolveLocation("America/New_York")
	now := time.Date(2026, 11, 18, 18, 34, 45, 0, loc)

	w24 := MakeWindow(1, now, loc)
	if w24.Resolution != ResolutionHour {
		t.Fatalf("24h resolution = %q, want hour", w24.Resolution)
	}
	if !w24.UntilTime.Equal(now.Truncate(time.Minute).UTC()) {
		t.Fatalf("24h until = %v, want minute-floored %v", w24.UntilTime, now.Truncate(time.Minute).UTC())
	}
	hours := EnumerateHourStarts(w24.SinceTime, w24.UntilTime)
	if len(hours) != 24 {
		t.Fatalf("EnumerateHourStarts count = %d, want 24", len(hours))
	}

	w30 := MakeWindow(30, now, loc)
	if w30.Resolution != ResolutionDay {
		t.Fatalf("30d resolution = %q, want day", w30.Resolution)
	}
	days := EnumerateDays(w30.SinceDay, w30.UntilDay)
	if len(days) != 30 {
		t.Fatalf("EnumerateDays(30) count = %d, want 30 (%s..%s)", len(days), w30.SinceDay, w30.UntilDay)
	}

	// Verify DST fall-back calendar arithmetic still returns exactly 7 days.
	dstLoc, _ := ResolveLocation("America/New_York")
	afterDST := time.Date(2026, 11, 4, 12, 0, 0, 0, dstLoc)
	w7 := MakeWindow(7, afterDST, dstLoc)
	if got := len(EnumerateDays(w7.SinceDay, w7.UntilDay)); got != 7 {
		t.Fatalf("7d across DST count = %d, want 7", got)
	}

	// Verify unit selection happens after rounding (999,999 -> "1M", never "1000K").
	cases := []struct {
		in   int64
		want string
	}{
		{0, "0"},
		{999, "999"},
		{1000, "1K"},
		{1540, "1.54K"},
		{12500, "12.5K"},
		{999999, "1M"},
		{1500000, "1.5M"},
		{1200000000, "1.2B"},
	}
	for _, tc := range cases {
		if got := FormatTokens(tc.in); got != tc.want {
			t.Fatalf("FormatTokens(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := FormatUSD(1234.564); got != "$1,234.56" {
		t.Fatalf("FormatUSD = %q, want $1,234.56", got)
	}
	if got := FormatPercent(0.0004); got != "<0.1%" {
		t.Fatalf("FormatPercent(0.0004) = %q, want <0.1%%", got)
	}
	if got := FormatPercent(0.25); got != "25%" {
		t.Fatalf("FormatPercent(0.25) = %q, want 25%%", got)
	}
}

func TestCollectLimitPoolsT3CodeDedupParity(t *testing.T) {
	now := time.Date(2026, 11, 23, 2, 0, 0, 0, time.UTC)
	weeklyReset := now.Add(4*24*time.Hour + 23*time.Hour).Format(time.RFC3339)
	win := func(used float64) []LimitWindow {
		return []LimitWindow{{
			ID:                 "secondary",
			Kind:               LimitWindowWeekly,
			Label:              "Weekly",
			UsedPercent:        used,
			WindowDurationMins: 7 * 24 * 60,
			ResetsAt:           weeklyReset,
		}}
	}

	t.Run("merges single-workspace account across hosts and preserves resetCredits/plan without doubling credits", func(t *testing.T) {
		raw := []HostLimitAccount{
			{
				ServerID:    "local",
				ServerLabel: "MacBook",
				Account: ProviderAccountLimits{
					Driver:       ProviderCodex,
					AccountKey:   "or@icloud.com",
					Email:        "or@icloud.com",
					WorkspaceID:  "acct-ws-1",
					PlanType:     "pro",
					CheckedAt:    now.Add(-2 * time.Minute).Format(time.RFC3339),
					Windows:      win(21),
					Credits:      &AccountCredits{HasCredits: true, Balance: "9442.79"},
					ResetCredits: &ResetCredits{AvailableCount: 2},
					Redeemable:   true,
				},
			},
			// Second host reports fresher windows without WorkspaceID, PlanType, or ResetCredits
			{
				ServerID:    "remote-lab",
				ServerLabel: "lab-pc-01",
				Account: ProviderAccountLimits{
					Driver:     ProviderCodex,
					AccountKey: "OR@ICLOUD.COM",
					Email:      "OR@ICLOUD.COM",
					CheckedAt:  now.Add(-30 * time.Second).Format(time.RFC3339),
					Windows:    win(22),
					Credits:    &AccountCredits{HasCredits: true, Balance: "9440.50"},
				},
			},
		}
		pools := CollectLimitPools(raw, now)
		if len(pools) != 1 || len(pools[0].Accounts) != 1 {
			t.Fatalf("expected 1 deduplicated Codex account, got %+v", pools)
		}
		pool := pools[0]
		if pool.TotalCreditsBalance != "9,440.50" {
			t.Fatalf("TotalCreditsBalance = %q, want 9,440.50 (must not double-count)", pool.TotalCreditsBalance)
		}
		seg := pool.Windows[0].Segments[0]
		if seg.RemainingPercent != 78 {
			t.Fatalf("expected fresher windows (78%% left), got %d%%", seg.RemainingPercent)
		}
		if seg.PlanType != "pro" {
			t.Fatalf("expected preserved PlanType=pro, got %q", seg.PlanType)
		}
		if seg.ResetCredits == nil || seg.ResetCredits.AvailableCount != 2 {
			t.Fatalf("expected preserved ResetCredits=2, got %+v", seg.ResetCredits)
		}
		if seg.RedeemServerID != "local" {
			t.Fatalf("RedeemServerID = %q, want local", seg.RedeemServerID)
		}
		if got := strings.Join(seg.ServerLabels, ", "); got != "MacBook, lab-pc-01" {
			t.Fatalf("ServerLabels = %q, want %q", got, "MacBook, lab-pc-01")
		}
	})

	t.Run("keeps distinct workspaces under same email apart and refuses guessing when multiple exist", func(t *testing.T) {
		raw := []HostLimitAccount{
			{
				ServerID:    "host-a",
				ServerLabel: "Laptop",
				Account: ProviderAccountLimits{
					Driver:      ProviderCodex,
					AccountKey:  "same@example.com",
					Email:       "same@example.com",
					WorkspaceID: "ws-business",
					CheckedAt:   now.Format(time.RFC3339),
					Windows:     win(8),
				},
			},
			{
				ServerID:    "host-a",
				ServerLabel: "Laptop",
				Account: ProviderAccountLimits{
					Driver:      ProviderCodex,
					AccountKey:  "same@example.com",
					Email:       "same@example.com",
					WorkspaceID: "ws-plus",
					CheckedAt:   now.Format(time.RFC3339),
					Windows:     win(26),
				},
			},
			// Duplicate of ws-plus on another host -> should merge with ws-plus
			{
				ServerID:    "host-b",
				ServerLabel: "Desktop",
				Account: ProviderAccountLimits{
					Driver:      ProviderCodex,
					AccountKey:  "same@example.com",
					Email:       "same@example.com",
					WorkspaceID: "ws-plus",
					CheckedAt:   now.Add(time.Minute).Format(time.RFC3339),
					Windows:     win(27),
				},
			},
			// Magpie report with same email but NO workspaceId -> must stay separate because 2 workspaces are known
			{
				ServerID:    "host-a",
				ServerLabel: "Laptop",
				Account: ProviderAccountLimits{
					Driver:      ProviderCodex,
					AccountKey:  "same@example.com",
					Email:       "same@example.com",
					CheckedAt:   now.Format(time.RFC3339),
					SourceID:    SourceMagpie,
					SourceLabel: "Magpie",
					Windows:     win(50),
				},
			},
		}
		pools := CollectLimitPools(raw, now)
		if len(pools) != 1 || len(pools[0].Accounts) != 3 {
			t.Fatalf("expected 3 accounts (ws-business, merged ws-plus, ambiguous Magpie one), got %d: %+v", len(pools[0].Accounts), pools[0].Accounts)
		}
	})

	t.Run("includes unreadable workspace in workspace count so no-workspace report is not guessed into wrong workspace", func(t *testing.T) {
		raw := []HostLimitAccount{
			{
				ServerID:    "host-a",
				ServerLabel: "Laptop",
				Account: ProviderAccountLimits{
					Driver:      ProviderClaude,
					AccountKey:  "same@example.com",
					Email:       "same@example.com",
					WorkspaceID: "org-a",
					CheckedAt:   now.Format(time.RFC3339),
					Windows:     win(10),
				},
			},
			{
				ServerID:    "host-a",
				ServerLabel: "Laptop",
				Account: ProviderAccountLimits{
					Driver:            ProviderClaude,
					AccountKey:        "same@example.com",
					Email:             "same@example.com",
					WorkspaceID:       "org-b",
					CheckedAt:         now.Format(time.RFC3339),
					UnavailableReason: "probeFailed",
				},
			},
			{
				ServerID:    "host-a",
				ServerLabel: "Laptop",
				Account: ProviderAccountLimits{
					Driver:      ProviderClaude,
					AccountKey:  "same@example.com",
					Email:       "same@example.com",
					CheckedAt:   now.Format(time.RFC3339),
					SourceID:    SourceMagpie,
					SourceLabel: "Magpie",
					Windows:     win(30),
				},
			},
		}
		pools := CollectLimitPools(raw, now)
		if len(pools) != 1 || len(pools[0].Accounts) != 2 {
			t.Fatalf("expected 2 accounts (org-a + unmerged Magpie one), got %+v", pools)
		}
	})

	t.Run("keeps anonymous fallback accounts separate by host and merges one that several Magpies hold", func(t *testing.T) {
		raw := []HostLimitAccount{
			{
				ServerID:    "host-a",
				ServerLabel: "Host A",
				Account: ProviderAccountLimits{
					Driver:     ProviderCodex,
					AccountKey: "codex-default",
					CheckedAt:  now.Format(time.RFC3339),
					Windows:    win(10),
				},
			},
			{
				ServerID:    "host-b",
				ServerLabel: "Host B",
				Account: ProviderAccountLimits{
					Driver:     ProviderCodex,
					AccountKey: "codex-default",
					CheckedAt:  now.Format(time.RFC3339),
					Windows:    win(20),
				},
			},
			// The same plan in the Magpies of two computers -> merges
			{
				ServerID:    "host-a",
				ServerLabel: "Host A",
				Account: ProviderAccountLimits{
					Driver:      "mistral",
					DriverName:  "Mistral",
					AccountKey:  "mistral/07f9a96f9dc7ac06",
					SourceID:    SourceMagpie,
					SourceLabel: "Magpie",
					CheckedAt:   now.Format(time.RFC3339),
					Windows:     win(15),
				},
			},
			{
				ServerID:    "host-b",
				ServerLabel: "Host B",
				Account: ProviderAccountLimits{
					Driver:      "mistral",
					DriverName:  "Mistral",
					AccountKey:  "mistral/07f9a96f9dc7ac06",
					SourceID:    SourceMagpie,
					SourceLabel: "Magpie",
					CheckedAt:   now.Add(time.Minute).Format(time.RFC3339),
					Windows:     win(18),
				},
			},
		}
		pools := CollectLimitPools(raw, now)
		gotCounts := make(map[ProviderKind]int)
		for _, p := range pools {
			gotCounts[p.Driver] = len(p.Accounts)
		}
		if gotCounts[ProviderCodex] != 2 {
			t.Fatalf("anonymous codex-default across 2 hosts should stay 2, got %d", gotCounts[ProviderCodex])
		}
		if gotCounts["mistral"] != 1 {
			t.Fatalf("one plan in two Magpies should merge to 1, got %d", gotCounts["mistral"])
		}
		last := pools[len(pools)-1]
		seg := last.Windows[0].Segments[0]
		if last.Name != "Mistral" || seg.UsedPercent != 18 || seg.SourceLabel != "Magpie" ||
			!slices.Equal(seg.ServerLabels, []string{"Host A", "Host B"}) {
			t.Fatalf("Magpie pool = %q %+v", last.Name, seg)
		}
	})

	t.Run("shows an account once that both an agent and a Magpie hold", func(t *testing.T) {
		own := HostLimitAccount{ServerID: "host-a", ServerLabel: "Host A", Account: ProviderAccountLimits{
			Driver: ProviderCodex, AccountKey: "me@example.com", Email: "me@example.com",
			CheckedAt: now.Format(time.RFC3339), Windows: win(40),
		}}
		magpie := HostLimitAccount{ServerID: "host-b", ServerLabel: "Host B", Account: ProviderAccountLimits{
			Driver: ProviderCodex, AccountKey: "codex/6e83aebddace9493", Email: "me@example.com",
			SourceID: SourceMagpie, SourceLabel: "Magpie",
			CheckedAt: now.Add(2 * time.Minute).Format(time.RFC3339), Windows: win(41),
		}}
		for _, raw := range [][]HostLimitAccount{{own, magpie}, {magpie, own}} {
			pools := CollectLimitPools(raw, now)
			if len(pools) != 1 || len(pools[0].Windows) != 1 || len(pools[0].Windows[0].Segments) != 1 {
				t.Fatalf("expected one account, got %+v", pools)
			}
			seg := pools[0].Windows[0].Segments[0]
			if seg.UsedPercent != 40 || seg.SourceLabel != "" || !slices.Equal(seg.ServerLabels, []string{"Host A"}) {
				t.Fatalf("Kong's own reading should be shown, got %+v", seg)
			}
		}
		// A reading Kong could not renew gives way to a much newer one.
		magpie.Account.CheckedAt = now.Add(time.Hour).Format(time.RFC3339)
		if seg := CollectLimitPools([]HostLimitAccount{own, magpie}, now)[0].Windows[0].Segments[0]; seg.UsedPercent != 41 {
			t.Fatalf("the newer reading should be shown, got %+v", seg)
		}
	})

	t.Run("suppresses probeFailed error when another host already provided limits for the same account", func(t *testing.T) {
		raw := []HostLimitAccount{
			{
				ServerID:    "local",
				ServerLabel: "Local",
				Account: ProviderAccountLimits{
					Driver:            ProviderCodex,
					AccountKey:        "or@icloud.com",
					Email:             "or@icloud.com",
					WorkspaceID:       "ws-shared-1",
					CheckedAt:         now.Format(time.RFC3339),
					UnavailableReason: "probeFailed",
					Message:           `account/rateLimits/read: rpc error: code=-32603 message="failed to fetch codex rate limits: error sending request for url (https://chatgpt.com/backend-api/wham/usage)"`,
				},
			},
			{
				ServerID:    "lab-host",
				ServerLabel: "kong-lab-pc-01",
				Account: ProviderAccountLimits{
					Driver:      ProviderCodex,
					AccountKey:  "or@icloud.com",
					Email:       "or@icloud.com",
					WorkspaceID: "ws-shared-1",
					CheckedAt:   now.Format(time.RFC3339),
					Credits:     &AccountCredits{HasCredits: true, Balance: "9442.79"},
					Windows:     win(79),
				},
			},
			{
				ServerID:    "other-host",
				ServerLabel: "Other Host",
				Account: ProviderAccountLimits{
					Driver:            ProviderCodex,
					AccountKey:        "other@icloud.com",
					Email:             "other@icloud.com",
					WorkspaceID:       "ws-other-2",
					CheckedAt:         now.Format(time.RFC3339),
					UnavailableReason: "probeFailed",
					Message:           "account/rateLimits/read: upstream failed",
				},
			},
		}
		pools := CollectLimitPools(raw, now)
		if len(pools) != 1 || pools[0].Driver != ProviderCodex {
			t.Fatalf("expected 1 Codex pool, got %+v", pools)
		}
		if len(pools[0].Accounts) != 1 {
			t.Fatalf("expected 1 live Codex account, got %+v", pools[0].Accounts)
		}
		if len(pools[0].Errors) != 1 || !strings.Contains(pools[0].Errors[0], "Other Host:") {
			t.Fatalf("expected only unsatisfied account error (Other Host), got %v", pools[0].Errors)
		}
	})
}

func TestCollectLimitPoolsReportsAuthRequiredWithoutRawProbeError(t *testing.T) {
	now := time.Now().UTC()
	rawMessage := `account/rateLimits/read: rpc error: code=-32603 message="failed to fetch codex rate limits: GET https://chatgpt.com/backend-api/wham/usage failed: 401 Unauthorized; body={... token_revoked ...}"`
	raw := []HostLimitAccount{
		{
			ServerID:    "dev",
			ServerLabel: "dev",
			Account: ProviderAccountLimits{
				Driver:            ProviderCodex,
				AccountKey:        "or@icloud.com",
				Email:             "or@icloud.com",
				CheckedAt:         now.Format(time.RFC3339),
				UnavailableReason: UnavailableReasonAuthRequired,
				Message:           rawMessage,
			},
		},
		{
			ServerID:    "game",
			ServerLabel: "game",
			Account: ProviderAccountLimits{
				Driver:            ProviderCodex,
				AccountKey:        "or@icloud.com",
				Email:             "or@icloud.com",
				CheckedAt:         now.Format(time.RFC3339),
				UnavailableReason: UnavailableReasonAuthRequired,
				Message:           rawMessage,
			},
		},
	}
	pools := CollectLimitPools(raw, now)
	if len(pools) != 1 || pools[0].Driver != ProviderCodex {
		t.Fatalf("expected 1 Codex pool, got %+v", pools)
	}
	if len(pools[0].AuthRequired) != 2 || pools[0].AuthRequired[0] != "dev" || pools[0].AuthRequired[1] != "game" {
		t.Fatalf("expected auth-required hosts [dev game], got %v", pools[0].AuthRequired)
	}
	if len(pools[0].Errors) != 0 {
		t.Fatalf("expected no raw probe errors for auth failures, got %v", pools[0].Errors)
	}
}

func TestIsProviderAuthError(t *testing.T) {
	for _, tc := range []struct {
		msg  string
		want bool
	}{
		{`401 Unauthorized; "code":"token_revoked"`, true},
		{"chatgpt authentication required to read rate limits", true},
		{"invalid_token", true},
		{"error sending request for url (https://chatgpt.com/backend-api/wham/usage)", false},
		{"", false},
	} {
		if got := IsProviderAuthError(tc.msg); got != tc.want {
			t.Fatalf("IsProviderAuthError(%q) = %v, want %v", tc.msg, got, tc.want)
		}
	}
}

func TestUpsertAndCloneProviderAccountLimits(t *testing.T) {
	baseTS := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	orig := []ProviderAccountLimits{{
		Driver:              ProviderCodex,
		AccountKey:          "user@example.com",
		Email:               "user@example.com",
		WorkspaceID:         "ws-1",
		WorkspaceName:       "Team One",
		PlanType:            "pro",
		CheckedAt:           baseTS.Format(time.RFC3339),
		Windows:             []LimitWindow{{ID: "five_hour", UsedPercent: 80}},
		Credits:             &AccountCredits{HasCredits: true, Balance: "50.00"},
		ResetCredits:        &ResetCredits{AvailableCount: 2, Options: []ResetCreditOption{{CreditID: "session", Label: "5h"}}},
		Redeemable:          true,
		SubscriptionSharing: true,
	}}

	// Deep-copy isolation.
	cloned := CloneProviderAccountLimits(orig)
	cloned[0].Windows[0].UsedPercent = 10
	cloned[0].Credits.Balance = "0"
	cloned[0].ResetCredits.Options[0].CreditID = "full"
	if orig[0].Windows[0].UsedPercent != 80 || orig[0].Credits.Balance != "50.00" || orig[0].ResetCredits.Options[0].CreditID != "session" {
		t.Fatalf("CloneProviderAccountLimits aliased nested fields: %+v", orig[0])
	}

	// Freshness guard blocks older CheckedAt when existing entry already has windows/credits.
	stale := ProviderAccountLimits{
		Driver:     ProviderCodex,
		AccountKey: "user@example.com",
		CheckedAt:  baseTS.Add(-1 * time.Minute).Format(time.RFC3339),
		Windows:    []LimitWindow{{ID: "five_hour", UsedPercent: 12}},
	}
	if next, updated := UpsertProviderAccountLimit(orig, stale); updated || next[0].Windows[0].UsedPercent != 80 {
		t.Fatalf("expected stale snapshot to be ignored, updated=%v next=%+v", updated, next)
	}

	// Codex single-account fallback merges codex-default and preserves metadata.
	codexUpdate := ProviderAccountLimits{
		Driver:     ProviderCodex,
		AccountKey: "codex-default",
		CheckedAt:  baseTS.Add(1 * time.Minute).Format(time.RFC3339),
		Windows:    []LimitWindow{{ID: "five_hour", UsedPercent: 95}},
	}
	next, updated := UpsertProviderAccountLimit(orig, codexUpdate)
	if !updated || len(next) != 1 {
		t.Fatalf("expected codex-default merge, updated=%v len=%d", updated, len(next))
	}
	if next[0].AccountKey != "user@example.com" || next[0].Email != "user@example.com" ||
		next[0].WorkspaceName != "Team One" || next[0].PlanType != "pro" ||
		next[0].Credits == nil || next[0].Credits.Balance != "50.00" ||
		next[0].ResetCredits == nil || next[0].ResetCredits.AvailableCount != 2 ||
		!next[0].Redeemable || !next[0].SubscriptionSharing || next[0].Windows[0].UsedPercent != 95 {
		t.Fatalf("merged codex entry lost metadata or failed to update window: %+v", next[0])
	}

	// An account in a Magpie stays apart from the one an agent is signed in to.
	claudeNative := ProviderAccountLimits{
		Driver:     ProviderClaude,
		AccountKey: "claude:me@example.com",
		Email:      "me@example.com",
		CheckedAt:  baseTS.Format(time.RFC3339),
		Windows:    []LimitWindow{{ID: "five_hour", UsedPercent: 100}},
	}
	claudeMagpie := ProviderAccountLimits{
		Driver:     ProviderClaude,
		AccountKey: "claude/6e83aebddace9493",
		Email:      "me@example.com",
		SourceID:   SourceMagpie,
		CheckedAt:  baseTS.Format(time.RFC3339),
		Windows:    []LimitWindow{{ID: "five_hour", UsedPercent: 25}},
	}
	pool, _ := UpsertProviderAccountLimit(nil, claudeNative)
	pool, _ = UpsertProviderAccountLimit(pool, claudeMagpie)
	if len(pool) != 2 {
		t.Fatalf("expected native and Magpie entries to remain separate, got %+v", pool)
	}

	// A live update that names no account belongs to the signed-in one, also
	// when a Magpie holds another.
	codexMagpie := ProviderAccountLimits{
		Driver: ProviderCodex, AccountKey: "codex/6e83aebddace9493", Email: "other@example.com", SourceID: SourceMagpie,
		CheckedAt: baseTS.Format(time.RFC3339), Windows: []LimitWindow{{ID: "7_days", UsedPercent: 7}},
	}
	both, _ := UpsertProviderAccountLimit(orig, codexMagpie)
	both, updated = UpsertProviderAccountLimit(both, codexUpdate)
	if !updated || len(both) != 2 || both[0].Windows[0].UsedPercent != 95 || both[1].Windows[0].UsedPercent != 7 {
		t.Fatalf("live update next to a Magpie account: updated=%v %+v", updated, both)
	}
	if only, ok := UpsertProviderAccountLimit([]ProviderAccountLimits{codexMagpie}, codexUpdate); ok || only[0].Windows[0].UsedPercent != 7 {
		t.Fatalf("live update went to the Magpie account: %+v", only)
	}

	// Unmatched codex-default with empty workspace and 0 existing Codex accounts is skipped.
	if res, ok := UpsertProviderAccountLimit(nil, ProviderAccountLimits{Driver: ProviderCodex, AccountKey: "codex-default"}); ok || len(res) != 0 {
		t.Fatalf("expected bare codex-default without existing account to be skipped, ok=%v res=%+v", ok, res)
	}

	// Antigravity legacy non-email label ("Google AI Ultra") is promoted to PlanType without clobbering real email.
	agyEmail := ProviderAccountLimits{
		Driver:     ProviderAntigravity,
		AccountKey: "antigravity-oauth-personal",
		Email:      "hedev@gmail.com",
		AuthMode:   "oauth-personal",
		CheckedAt:  baseTS.Format(time.RFC3339),
		Windows:    []LimitWindow{{ID: "gemini-5h", UsedPercent: 10}},
	}
	agyTierOnly := ProviderAccountLimits{
		Driver:     ProviderAntigravity,
		AccountKey: "antigravity-oauth-personal",
		Email:      "Google AI Ultra",
		AuthMode:   "oauth-personal",
		CheckedAt:  baseTS.Add(time.Minute).Format(time.RFC3339),
		Windows:    []LimitWindow{{ID: "gemini-5h", UsedPercent: 15}},
	}
	agyList, _ := UpsertProviderAccountLimit(nil, agyEmail)
	agyList, updated = UpsertProviderAccountLimit(agyList, agyTierOnly)
	if !updated || len(agyList) != 1 {
		t.Fatalf("expected Antigravity upsert merge, updated=%v len=%d", updated, len(agyList))
	}
	if agyList[0].Email != "hedev@gmail.com" || agyList[0].PlanType != "Google AI Ultra" || agyList[0].Windows[0].UsedPercent != 15 {
		t.Fatalf("expected email preserved and tier moved to PlanType, got %+v", agyList[0])
	}
}

func TestCollectLimitPoolsAntigravityDedup(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 22, 0, 0, time.UTC)
	r5h := now.Add(35 * time.Minute).Format(time.RFC3339)
	rWeek := now.Add(3*24*time.Hour + 9*time.Hour).Format(time.RFC3339)
	r3pWeek := now.Add(24 * time.Hour).Format(time.RFC3339)

	makeWindows := func(g5hUsed float64, g5hReset string) []LimitWindow {
		return []LimitWindow{
			{ID: "gemini-5h", Kind: LimitWindowSession, Label: "Gemini · 5-hour", UsedPercent: g5hUsed, WindowDurationMins: 300, ResetsAt: g5hReset},
			{ID: "gemini-weekly", Kind: LimitWindowWeekly, Label: "Gemini · Weekly", UsedPercent: 54, WindowDurationMins: 10080, ResetsAt: rWeek},
			{ID: "3p-5h", Kind: LimitWindowSession, Label: "Claude & GPT (shared) · 5-hour", UsedPercent: 0, WindowDurationMins: 300},
			{ID: "3p-weekly", Kind: LimitWindowWeekly, Label: "Claude & GPT (shared) · Weekly", UsedPercent: 68, WindowDurationMins: 10080, ResetsAt: r3pWeek},
		}
	}

	t.Run("merges email account with legacy Google AI Ultra or email-less keychain host sharing active resets", func(t *testing.T) {
		raw := []HostLimitAccount{
			{
				ServerID:    "mac",
				ServerLabel: "MacBook",
				Account: ProviderAccountLimits{
					Driver:     ProviderAntigravity,
					AccountKey: "antigravity-oauth-personal",
					Email:      "Google AI Ultra",
					AuthMode:   "oauth-personal",
					CheckedAt:  now.Format(time.RFC3339),
					Windows:    makeWindows(10, r5h),
				},
			},
			{
				ServerID:    "linux",
				ServerLabel: "Linux",
				Account: ProviderAccountLimits{
					Driver:     ProviderAntigravity,
					AccountKey: "antigravity-oauth-personal",
					Email:      "hedev@gmail.com",
					AuthMode:   "oauth-personal",
					CheckedAt:  now.Add(-30 * time.Second).Format(time.RFC3339),
					Windows:    makeWindows(10, r5h),
				},
			},
		}
		pools := CollectLimitPools(raw, now)
		if len(pools) != 1 || len(pools[0].Accounts) != 1 {
			t.Fatalf("expected 1 merged Antigravity account, got %+v", pools)
		}
		seg := pools[0].Windows[0].Segments[0]
		if seg.Email != "hedev@gmail.com" || seg.PlanType != "Google AI Ultra" {
			t.Fatalf("expected Email=hedev@gmail.com and PlanType='Google AI Ultra', got %+v", seg)
		}
		if got := strings.Join(seg.ServerLabels, ", "); got != "MacBook, Linux" {
			t.Fatalf("ServerLabels = %q, want %q", got, "MacBook, Linux")
		}
	})

	t.Run("merges two email-less keychain hosts with matching active windows and keeps distinct accounts separate", func(t *testing.T) {
		rOther5h := now.Add(2 * time.Hour).Format(time.RFC3339)
		rOtherWeek := now.Add(5 * 24 * time.Hour).Format(time.RFC3339)
		raw := []HostLimitAccount{
			{
				ServerID:    "mac-1",
				ServerLabel: "Mac 1",
				Account: ProviderAccountLimits{
					Driver:     ProviderAntigravity,
					AccountKey: "antigravity-oauth-personal",
					PlanType:   "Google AI Ultra",
					AuthMode:   "oauth-personal",
					CheckedAt:  now.Format(time.RFC3339),
					Windows:    makeWindows(10, r5h),
				},
			},
			{
				ServerID:    "mac-2",
				ServerLabel: "Mac 2",
				Account: ProviderAccountLimits{
					Driver:     ProviderAntigravity,
					AccountKey: "antigravity-oauth-personal",
					PlanType:   "Google AI Ultra",
					AuthMode:   "oauth-personal",
					CheckedAt:  now.Add(2 * time.Second).Format(time.RFC3339),
					Windows:    makeWindows(10, r5h),
				},
			},
			{
				ServerID:    "mac-3",
				ServerLabel: "Mac 3",
				Account: ProviderAccountLimits{
					Driver:     ProviderAntigravity,
					AccountKey: "antigravity-oauth-personal",
					PlanType:   "Google AI Ultra",
					AuthMode:   "oauth-personal",
					CheckedAt:  now.Format(time.RFC3339),
					Windows: []LimitWindow{
						{ID: "gemini-5h", Kind: LimitWindowSession, Label: "Gemini · 5-hour", UsedPercent: 40, WindowDurationMins: 300, ResetsAt: rOther5h},
						{ID: "gemini-weekly", Kind: LimitWindowWeekly, Label: "Gemini · Weekly", UsedPercent: 20, WindowDurationMins: 10080, ResetsAt: rOtherWeek},
					},
				},
			},
		}
		pools := CollectLimitPools(raw, now)
		if len(pools) != 1 || len(pools[0].Accounts) != 2 {
			t.Fatalf("expected 2 Antigravity accounts (mac-1+mac-2 merged, mac-3 distinct), got %+v", pools)
		}
	})

	t.Run("does not blindly merge untouched 100%% anonymous Antigravity accounts or distinct emails", func(t *testing.T) {
		idleWin := []LimitWindow{
			{ID: "gemini-5h", Kind: LimitWindowSession, Label: "Gemini · 5-hour", UsedPercent: 0, WindowDurationMins: 300},
		}
		raw := []HostLimitAccount{
			{
				ServerID:    "host-a",
				ServerLabel: "Host A",
				Account: ProviderAccountLimits{
					Driver:     ProviderAntigravity,
					AccountKey: "antigravity-oauth-personal",
					AuthMode:   "oauth-personal",
					CheckedAt:  now.Format(time.RFC3339),
					Windows:    idleWin,
				},
			},
			{
				ServerID:    "host-b",
				ServerLabel: "Host B",
				Account: ProviderAccountLimits{
					Driver:     ProviderAntigravity,
					AccountKey: "antigravity-oauth-personal",
					AuthMode:   "oauth-personal",
					CheckedAt:  now.Format(time.RFC3339),
					Windows:    idleWin,
				},
			},
			{
				ServerID:    "host-c",
				ServerLabel: "Host C",
				Account: ProviderAccountLimits{
					Driver:     ProviderAntigravity,
					AccountKey: "antigravity-oauth-personal",
					Email:      "alice@gmail.com",
					AuthMode:   "oauth-personal",
					CheckedAt:  now.Format(time.RFC3339),
					Windows:    makeWindows(10, r5h),
				},
			},
			{
				ServerID:    "host-d",
				ServerLabel: "Host D",
				Account: ProviderAccountLimits{
					Driver:     ProviderAntigravity,
					AccountKey: "antigravity-oauth-personal",
					Email:      "bob@gmail.com",
					AuthMode:   "oauth-personal",
					CheckedAt:  now.Format(time.RFC3339),
					Windows:    makeWindows(10, r5h),
				},
			},
		}
		pools := CollectLimitPools(raw, now)
		if len(pools) != 1 || len(pools[0].Accounts) != 4 {
			t.Fatalf("expected 4 distinct accounts (2 untouched anonymous + 2 distinct emails), got %d: %+v", len(pools[0].Accounts), pools[0].Accounts)
		}
	})
}
