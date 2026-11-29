package main

import (
	"kong/internal/client/prefs"
	"kong/internal/testpreview"
	"testing"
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

func TestUpdatesSettingsShowsCheckInterval(t *testing.T) {
	a, _ := setupIsolatedUpdaterApp(t)
	a.shell().OpenUpdateSettings()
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
