//go:build !ios && !android

package agentsvc

import (
	"reflect"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func spendPtr(value bool) *bool { return &value }

func monthlySpendWindow(t *testing.T, windows []kongproto.LimitWindow) kongproto.LimitWindow {
	t.Helper()
	for _, window := range windows {
		if window.ID == "individual" {
			return window
		}
	}
	t.Fatalf("windows = %+v, want a monthly spend window", windows)
	return kongproto.LimitWindow{}
}

func TestLimitsDataToWindowsCarriesMonthlySpend(t *testing.T) {
	cases := []struct {
		name        string
		limit       *CodexRateLimitSpendData
		reached     *bool
		wantLabel   string
		wantPercent float64
		wantSpend   kongproto.SpendCap
	}{
		{
			name:        "usd cap",
			limit:       &CodexRateLimitSpendData{Unit: kongproto.SpendUnitUsd, Limit: "20.00", Used: "12.00", RemainingPercent: 40, ResetsAt: 1796083200},
			reached:     spendPtr(false),
			wantLabel:   "Monthly spend limit",
			wantPercent: 60,
			wantSpend:   kongproto.SpendCap{Unit: kongproto.SpendUnitUsd, Used: "12.00", Limit: "20.00", Reached: spendPtr(false)},
		},
		{
			name:        "uncapped account keeps the compatibility percentage out of the way",
			limit:       &CodexRateLimitSpendData{Unit: kongproto.SpendUnitUsd, Limit: "unlimited", Used: "12.3456789", RemainingPercent: 100, ResetsAt: 1796083200, Unlimited: true},
			reached:     spendPtr(false),
			wantLabel:   "Monthly spend limit",
			wantPercent: 0,
			wantSpend:   kongproto.SpendCap{Unit: kongproto.SpendUnitUsd, Used: "12.3456789", Limit: "unlimited", Unlimited: true, Reached: spendPtr(false)},
		},
		{
			name:        "rounded to zero percent but not reached",
			limit:       &CodexRateLimitSpendData{Unit: kongproto.SpendUnitUsd, Limit: "12.35", Used: "12.3456789", RemainingPercent: 0, ResetsAt: 1796083200},
			reached:     spendPtr(false),
			wantLabel:   "Monthly spend limit",
			wantPercent: 100,
			wantSpend:   kongproto.SpendCap{Unit: kongproto.SpendUnitUsd, Used: "12.3456789", Limit: "12.35", Reached: spendPtr(false)},
		},
		{
			name:        "reached cap",
			limit:       &CodexRateLimitSpendData{Unit: kongproto.SpendUnitUsd, Limit: "0.00", Used: "12.3456789", RemainingPercent: 0, ResetsAt: 1796083200},
			reached:     spendPtr(true),
			wantLabel:   "Monthly spend limit",
			wantPercent: 100,
			wantSpend:   kongproto.SpendCap{Unit: kongproto.SpendUnitUsd, Used: "12.3456789", Limit: "0.00", Reached: spendPtr(true)},
		},
		{
			name:        "credit cap",
			limit:       &CodexRateLimitSpendData{Unit: kongproto.SpendUnitCredit, Limit: "25000", Used: "8000", RemainingPercent: 68, ResetsAt: 1800000000},
			wantLabel:   "Monthly credit limit",
			wantPercent: 32,
			wantSpend:   kongproto.SpendCap{Unit: kongproto.SpendUnitCredit, Used: "8000", Limit: "25000"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			window := monthlySpendWindow(t, limitsDataToWindows(CodexRateLimitsData{
				HasSnapshot:         true,
				IndividualLimit:     tc.limit,
				SpendControlReached: tc.reached,
			}))
			if window.Kind != kongproto.LimitWindowMonthly || window.Label != tc.wantLabel {
				t.Fatalf("window = %+v, want a monthly window labelled %q", window, tc.wantLabel)
			}
			if window.UsedPercent != tc.wantPercent {
				t.Fatalf("UsedPercent = %v, want %v", window.UsedPercent, tc.wantPercent)
			}
			if window.ResetsAt == "" {
				t.Fatalf("window = %+v, want the reset time from the server", window)
			}
			if window.Spend == nil || !reflect.DeepEqual(*window.Spend, tc.wantSpend) {
				t.Fatalf("Spend = %+v, want %+v", window.Spend, &tc.wantSpend)
			}
		})
	}
}

// Rolling notifications carry the plan windows and omit the monthly limit.
// The limit learned from the full read must survive them, and a reported cap
// verdict must still update it.
func TestReportCodexRateLimitsKeepsMonthlySpendAcrossRollingNotifications(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	read := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	svc.reportCodexRateLimits(CodexRateLimitsData{
		Probed:      true,
		HasSnapshot: true,
		CheckedAt:   read,
		IndividualLimit: &CodexRateLimitSpendData{
			Unit: kongproto.SpendUnitUsd, Limit: "20.00", Used: "12.00", RemainingPercent: 40, ResetsAt: 1796083200,
		},
		SpendControlReached: spendPtr(false),
		Primary:             &CodexRateLimitWindowData{UsedPercent: 10, WindowDurationMins: 300},
	})
	if window := monthlySpendWindow(t, limitsDataToWindows(svc.codex.limits.data)); window.CheckedAt != "" {
		t.Fatalf("a full read has one time, got %+v", window)
	}

	svc.reportCodexRateLimits(CodexRateLimitsData{
		Probed:      true,
		HasSnapshot: true,
		CheckedAt:   read.Add(30 * time.Minute),
		Primary:     &CodexRateLimitWindowData{UsedPercent: 55, WindowDurationMins: 300},
	})
	data := svc.codex.limits.data
	if data.Primary == nil || data.Primary.UsedPercent != 55 {
		t.Fatalf("Primary = %+v, want the rolling update", data.Primary)
	}
	window := monthlySpendWindow(t, limitsDataToWindows(data))
	want := kongproto.SpendCap{Unit: kongproto.SpendUnitUsd, Used: "12.00", Limit: "20.00", Reached: spendPtr(false)}
	if window.Spend == nil || !reflect.DeepEqual(*window.Spend, want) {
		t.Fatalf("after a rolling notification Spend = %+v, want %+v", window.Spend, &want)
	}
	if window.CheckedAt != read.Format(time.RFC3339) {
		t.Fatalf("the monthly limit was read at %v, got %+v", read, window)
	}

	svc.reportCodexRateLimits(CodexRateLimitsData{
		Probed:              true,
		HasSnapshot:         true,
		CheckedAt:           read.Add(time.Hour),
		Primary:             &CodexRateLimitWindowData{UsedPercent: 90, WindowDurationMins: 300},
		SpendControlReached: spendPtr(true),
	})
	window = monthlySpendWindow(t, limitsDataToWindows(svc.codex.limits.data))
	if reached, known := window.Spend.SpendCapReached(); !known || !reached {
		t.Fatalf("Spend = %+v, want a reported reached cap", window.Spend)
	}
	if window.CheckedAt != "" {
		t.Fatalf("a new verdict is news about the monthly limit, got %+v", window)
	}
}

func TestUsageWindowExhausted(t *testing.T) {
	cases := []struct {
		name        string
		unavailable string
		window      kongproto.LimitWindow
		want        bool
	}{
		{name: "plan window below the threshold", window: kongproto.LimitWindow{UsedPercent: 98}, want: false},
		{name: "plan window at the threshold", window: kongproto.LimitWindow{UsedPercent: 99}, want: true},
		{name: "unavailable account", unavailable: "probeFailed", window: kongproto.LimitWindow{UsedPercent: 0}, want: true},
		{name: "rounded to zero percent but the cap is not reached", window: kongproto.LimitWindow{UsedPercent: 100, Spend: &kongproto.SpendCap{Reached: spendPtr(false)}}, want: false},
		{name: "cap reached", window: kongproto.LimitWindow{UsedPercent: 60, Spend: &kongproto.SpendCap{Reached: spendPtr(true)}}, want: true},
		{name: "server without a verdict falls back to the percentage", window: kongproto.LimitWindow{UsedPercent: 100, Spend: &kongproto.SpendCap{}}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := usageWindowExhausted(kongproto.ProviderAccountLimits{UnavailableReason: tc.unavailable}, tc.window)
			if got != tc.want {
				t.Fatalf("usageWindowExhausted = %v, want %v", got, tc.want)
			}
		})
	}
}
