package main

import (
	"kong/internal/client/prefs"
	"testing"
	"time"

	"kong/internal/testpreview"
)

func TestUpdateIntervalPreferenceNormalization(t *testing.T) {
	p := prefs.DefaultUpdatePreferences()
	if p.IntervalHours != prefs.DefaultUpdateIntervalHours {
		t.Fatalf("default interval = %v, want %d", p.IntervalHours, prefs.DefaultUpdateIntervalHours)
	}

	cases := []struct {
		in   float64
		want float64
	}{
		{in: 0, want: prefs.DefaultUpdateIntervalHours},
		{in: -3, want: prefs.DefaultUpdateIntervalHours},
		{in: 0.4, want: 1},
		{in: 1, want: 1},
		{in: 7.6, want: 8},
		{in: 24, want: 24},
		{in: 30, want: 24},
	}
	for _, tc := range cases {
		p := prefs.DefaultUpdatePreferences()
		p.IntervalHours = tc.in
		p.Normalize()
		if p.IntervalHours != tc.want {
			t.Fatalf("normalize(%v) = %v, want %v", tc.in, p.IntervalHours, tc.want)
		}
	}
}

func TestAutoUpdateDelayHonorsStartupAndInterval(t *testing.T) {
	a := newApp()
	a.subsystems.updater.startupCheck = false
	a.prefs.Updates.IntervalHours = 4
	a.subsystems.updater.lastCheck = time.Now().Add(-time.Hour)
	if d := a.autoUpdateDelay(); d < 2*time.Hour+55*time.Minute || d > 3*time.Hour+2*time.Minute {
		t.Fatalf("4h interval after 1h = %v, want about 3h", d)
	}

	// A launch checks promptly even when the previous check was a minute ago.
	a.subsystems.updater.startupCheck = true
	if d := a.autoUpdateDelay(); d != updateInitialCheckDelay {
		t.Fatalf("startup delay = %v, want %v", d, updateInitialCheckDelay)
	}

	// A configured 1h interval waits about 30 minutes after a check 30m ago.
	a.subsystems.updater.startupCheck = false
	a.prefs.Updates.IntervalHours = 1
	a.subsystems.updater.lastCheck = time.Now().Add(-30 * time.Minute)
	if d := a.autoUpdateDelay(); d < 28*time.Minute || d > 31*time.Minute {
		t.Fatalf("1h interval after 30m = %v, want about 30m", d)
	}

	// An overdue check runs on the next short timer tick.
	a.subsystems.updater.lastCheck = time.Now().Add(-2 * time.Hour)
	if d := a.autoUpdateDelay(); d != updateInitialCheckDelay {
		t.Fatalf("overdue delay = %v, want %v", d, updateInitialCheckDelay)
	}
}

func TestUpdatesSettingsShowsCheckInterval(t *testing.T) {
	a, _ := setupIsolatedUpdaterApp(t)
	a.openUpdateSettings()
	tt := testpreview.NewTester(t, a.settingsView, 900, 620)
	tt.Frame()
	if tt.HasText("Check interval") {
		t.Fatalf("updates settings should use default interval without exposing check interval knob: %v", tt.Texts())
	}
	if !tt.HasText("Automatic updates") {
		t.Fatalf("updates settings missing automatic updates row: %v", tt.Texts())
	}

	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if tt.HasText("自动检查间隔（小时）") {
		t.Fatalf("updates settings should not show localized interval knob: %v", tt.Texts())
	}
	if !tt.HasText("自动更新") {
		t.Fatalf("updates settings automatic updates row did not localize: %v", tt.Texts())
	}
}
