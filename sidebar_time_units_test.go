package main

import (
	"kong/internal/ui/kit"
	"testing"
	"time"

	"kong/locales"
)

func TestSidebarTimeUnitsStayLatinInChinese(t *testing.T) {
	tx := locales.In("zh-Hans")
	now := time.Now()

	cases := []struct {
		name string
		got  string
		want string
	}{
		{"minutes", kit.FormatRelativeAge(tx, now, now.Add(-5*time.Minute).UnixMilli()), "5m"},
		{"hours", kit.FormatRelativeAge(tx, now, now.Add(-7*time.Hour).UnixMilli()), "7h"},
		{"days", kit.FormatRelativeAge(tx, now, now.Add(-3*24*time.Hour).UnixMilli()), "3d"},
		{"duration minutes", kit.FormatSidebarDuration(tx, 5*time.Minute), "5m"},
		{"duration hours", kit.FormatSidebarDuration(tx, 2*time.Hour+9*time.Minute), "2h 9m"},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

func TestSidebarTimeUnitsRenderLatinInChinese(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "zh-Hans")
	// Anchor to the headless tester clock so the rows compute exact ages.
	now := env.tt.Now().UnixMilli()
	snap := env.svc.Index()
	ages := map[string]time.Duration{
		env.s1.ID: 5 * time.Minute,
		env.s2.ID: 7 * time.Hour,
		env.s3.ID: 3 * 24 * time.Hour,
	}
	for i := range snap.Sessions {
		if age, ok := ages[snap.Sessions[i].ID]; ok {
			// The row shows the newest of created/updated, so age both.
			snap.Sessions[i].CreatedAt = now - age.Milliseconds()
			snap.Sessions[i].UpdatedAt = now - age.Milliseconds()
		}
	}
	env.a.chatCtrl().ApplyAgentIndex(snap)
	env.a.chatCtrl().State.SidebarShelves.OlderExpanded = true
	env.tt.Frame()
	for _, want := range []string{"5m", "7h", "3d"} {
		if !env.tt.HasText(want) {
			t.Fatalf("expected sidebar to render %q", want)
		}
	}
	for _, unwanted := range []string{"5分钟", "7小时", "3天"} {
		if env.tt.HasText(unwanted) {
			t.Fatalf("sidebar should not translate time unit %q", unwanted)
		}
	}
}
