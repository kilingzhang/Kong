package prefs

import (
	"encoding/json"
	"maps"
	"testing"

	"kong/internal/kongproto"
)

func TestPreferencesDefaultAndNormalize(t *testing.T) {
	t.Parallel()
	p := Default()
	if p.Version != 1 {
		t.Fatalf("Version = %d, want 1", p.Version)
	}
	p.Usage.MagpieHosts = []string{"studio"} // found, not set
	if DifferFromDefaults(p) {
		t.Fatal("default preferences reported DifferFromDefaults = true")
	}

	p.Interface.FontSize = 99
	p.Interface.FollowUpBehavior = "STEER"
	p.Interface.Language = "zh-cn"
	p.Interface.ScreensaverIdle = "bogus"
	p.Developer.MetalHUDLayout = "FPS"
	p.Updates.IntervalHours = 0
	p.RemoteDesktop.MaxFPS = 75
	NormalizeAll(&p)

	if p.Interface.FontSize != 20 {
		t.Fatalf("FontSize = %v, want 20", p.Interface.FontSize)
	}
	if p.Interface.FollowUpBehavior != FollowUpBehaviorSteer {
		t.Fatalf("FollowUpBehavior = %q, want %q", p.Interface.FollowUpBehavior, FollowUpBehaviorSteer)
	}
	if p.Interface.Language != "zh-Hans" {
		t.Fatalf("Language = %q, want zh-Hans", p.Interface.Language)
	}
	if p.Interface.ScreensaverIdle != "Off" {
		t.Fatalf("ScreensaverIdle = %q, want Off", p.Interface.ScreensaverIdle)
	}
	if p.Developer.MetalHUDLayout != MetalHUDLayoutFPS {
		t.Fatalf("Developer = %+v", p.Developer)
	}
	if p.Updates.IntervalHours != DefaultUpdateIntervalHours {
		t.Fatalf("Updates.IntervalHours = %v", p.Updates.IntervalHours)
	}
	if p.RemoteDesktop.MaxFPS != 0 {
		t.Fatalf("RemoteDesktop.MaxFPS = %d, want 0", p.RemoteDesktop.MaxFPS)
	}
	if !DifferFromDefaults(p) {
		t.Fatal("modified preferences should differ from defaults")
	}
}

// The page of the Usage window that was open is there again the next time.
func TestUsagePageIsRemembered(t *testing.T) {
	t.Parallel()
	for saved, want := range map[string]string{"cost": "cost", " Tokens": "tokens", "limits": "limits", "Magpie": "magpie", "": "limits", "gone": "limits"} {
		p := Default()
		p.Usage.Metric = saved
		NormalizeAll(&p)
		if p.Usage.Metric != want {
			t.Errorf("saved %q opens %q, want %q", saved, p.Usage.Metric, want)
		}
	}
}

func TestDifferFromDefaultsIgnoresNonSettingsState(t *testing.T) {
	t.Parallel()
	p := Default()
	p.Themes.Custom = []AppTheme{{ID: "custom-1", Name: "Custom"}}
	p.Interface.OnboardingCompleted = true
	p.Updates.SkippedVersion = "1.2.3"
	p.Updates.LastCheckedAt = "2026-01-01T00:00:00Z"
	p.Composer.LastProjectID = "proj-1"
	p.Composer.Projects = map[string]ComposerProjectSelection{
		"proj-1": {Engine: "claude", Model: "sonnet"},
	}
	p.Interface.SidebarSessionGroups = map[string]string{
		"s1": "p1",
	}
	p.Interface.StartSide = "bots"
	p.Interface.SideColumnHidden = true
	p.Developer.LastReportedCrashKey = "crash-1"
	if DifferFromDefaults(p) {
		t.Fatal("non-settings metadata should be ignored by DifferFromDefaults")
	}
}

func TestTerminalPreferencesPreserveWindowsShellModes(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"system", "zsh", "bash", "powershell", "cmd", "custom"} {
		tp := DefaultTerminalPreferences()
		tp.ShellMode = mode
		tp.Normalize()
		if tp.ShellMode != mode {
			t.Fatalf("ShellMode %q reset to %q", mode, tp.ShellMode)
		}
	}
}

func TestShortcutNormalizationAndJSON(t *testing.T) {
	t.Parallel()
	if got := NormalizeShortcut("Command+Shift+K"); got != "cmd+shift+k" {
		t.Fatalf("NormalizeShortcut = %q, want cmd+shift+k", got)
	}
	if got := NormalizeShortcut("opt+meta+k"); got != "alt+cmd+k" {
		t.Fatalf("NormalizeShortcut = %q, want alt+cmd+k", got)
	}
	p := DefaultShortcutPreferences()
	p.Set("client.settings", "cmd+k")
	p.Set("client.screensaver", "")
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var restored ShortcutPreferences
	if err := json.Unmarshal(b, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Recorded["client.settings"] != "cmd+k" || restored.Recorded["client.screensaver"] != "" {
		t.Fatalf("roundtrip mismatch: %+v", restored)
	}
}

func TestNotificationActivityPolicy(t *testing.T) {
	t.Parallel()
	p := DefaultNotificationPreferences()
	if got, inApp := p.ActivityPolicy("warning", false); inApp || got != &p.Blocked {
		t.Fatalf("warning policy mismatch: got=%+v inApp=%v", got, inApp)
	}
	if got, inApp := p.ActivityPolicy("loading", false); !inApp || got != &p.Working {
		t.Fatalf("loading policy mismatch: got=%+v inApp=%v", got, inApp)
	}
	if got, inApp := p.ActivityPolicy("working", true); !inApp || got != &p.Working {
		t.Fatalf("working progress policy mismatch: got=%+v inApp=%v", got, inApp)
	}
	if got := p.Status("unknown"); got != nil {
		t.Fatalf("expected nil for unknown status, got %+v", got)
	}
}

func TestThemePreferencesNormalization(t *testing.T) {
	t.Parallel()
	if NormalizeThemeID("galactic-pixel-light") != "starlight-mist" {
		t.Fatal("unexpected light alias")
	}
	if NormalizeThemeID("galactic-pixel-dark") != "obsidian-dusk" {
		t.Fatal("unexpected dark alias")
	}
}

func TestMeshProfileSidebarSessionGroupsRoundTrip(t *testing.T) {
	t.Parallel()
	p := Default()
	p.Interface.SidebarSessionGroups = map[string]string{
		"@host:game/s1": "@host:local/p1",
		"s2":            kongproto.SidebarSessionGroupDetached,
		"self":          "self",
	}
	NormalizeAll(&p)
	want := map[string]string{
		"s1": "p1",
		"s2": kongproto.SidebarSessionGroupDetached,
	}
	if !maps.Equal(p.Interface.SidebarSessionGroups, want) {
		t.Fatalf("normalized prefs groups = %+v, want %+v", p.Interface.SidebarSessionGroups, want)
	}
	mp := PrefsToMeshProfile(p, kongproto.DefaultMeshProfile())
	if !maps.Equal(mp.Interface.SidebarSessionGroups, want) {
		t.Fatalf("PrefsToMeshProfile groups = %+v, want %+v", mp.Interface.SidebarSessionGroups, want)
	}
	restored := Default()
	ApplyMeshProfileToPrefs(&restored, mp)
	if !maps.Equal(restored.Interface.SidebarSessionGroups, want) {
		t.Fatalf("ApplyMeshProfileToPrefs groups = %+v, want %+v", restored.Interface.SidebarSessionGroups, want)
	}
}
