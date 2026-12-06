package prefs

import (
	"bytes"
	"encoding/json"
	"testing"

	"kong/internal/kongproto"
)

func TestMeshProfileCarriesOnlyAccountWideSettings(t *testing.T) {
	p := Default()
	p.Developer.FakeAgentSandbox = true
	p.Interface.ShowOnLaunch = false
	p.Notifications.Position = 0
	p.Composer.LastProjectID = "proj-1"
	p.Composer.Projects = map[string]ComposerProjectSelection{
		"proj-1": {Engine: "claude", Model: "claude-sonnet", Effort: "high"},
	}

	base := kongproto.DefaultMeshProfile()
	base.Interface.SidebarSessionGroupsUpdatedAtMs = 1796260000123
	mp := PrefsToMeshProfile(p, base)
	raw, err := json.Marshal(mp)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"show_on_launch", "sidebar_width", "notifications", "shortcuts", "remote_desktop", "last_project_id", "fake_agent_sandbox"} {
		if bytes.Contains(raw, []byte(`"`+key+`"`)) {
			t.Fatalf("device-local %q leaked into MeshProfile: %s", key, raw)
		}
	}
	if mp.Interface.SidebarSessionGroupsUpdatedAtMs != base.Interface.SidebarSessionGroupsUpdatedAtMs {
		t.Fatalf("expected PrefsToMeshProfile to preserve SidebarSessionGroupsUpdatedAtMs=%d, got %d",
			base.Interface.SidebarSessionGroupsUpdatedAtMs, mp.Interface.SidebarSessionGroupsUpdatedAtMs)
	}
	if got := mp.Composer.Projects["proj-1"]; got.Engine != "claude" || got.Model != "claude-sonnet" || got.Effort != "high" {
		t.Fatalf("expected Composer project selection carried, got %+v", got)
	}

	roundTrip := p
	roundTrip.Developer.FakeAgentSandbox = false
	roundTrip.Interface.ShowOnLaunch = true
	roundTrip.Notifications.Position = 5
	ApplyMeshProfileToPrefs(&roundTrip, mp)
	if roundTrip.Developer.FakeAgentSandbox || !roundTrip.Interface.ShowOnLaunch || roundTrip.Notifications.Position != 5 {
		t.Fatalf("mesh projection overwrote device-local settings: dev=%+v iface.show=%v notifications=%+v",
			roundTrip.Developer, roundTrip.Interface.ShowOnLaunch, roundTrip.Notifications)
	}
	if got := roundTrip.Composer.Projects["proj-1"]; got.Engine != "claude" {
		t.Fatalf("expected Composer project selection preserved, got %+v", got)
	}
	if roundTrip.Composer.LastProjectID != "proj-1" {
		t.Fatalf("mesh projection overwrote the device-local last project: %q", roundTrip.Composer.LastProjectID)
	}

	mpMetaDiff := mp
	mpMetaDiff.Revision = 42
	mpMetaDiff.UpdatedAtUnixMs = 999999
	mpMetaDiff.OriginHostID = "host:other"
	mpMetaDiff.Interface.SidebarSessionGroupsUpdatedAtMs = 1796269999999
	if !MeshProfilesVisuallyEqual(mp, mpMetaDiff) {
		t.Fatal("expected MeshProfilesVisuallyEqual to ignore revision/timestamp/origin and section timestamp metadata")
	}
}

func TestLoopGuardSettingsRoundTripMeshProfile(t *testing.T) {
	p := Default()
	p.Agent.LoopGuardMode = kongproto.LoopGuardModeObserve
	p.Agent.LoopGuardRepeatCount = 7

	mp := PrefsToMeshProfile(p, kongproto.DefaultMeshProfile())
	if mp.Agent.Mode != kongproto.LoopGuardModeObserve || mp.Agent.RepeatCount != 7 {
		t.Fatalf("mesh profile loop guard = %+v, want observe with 7 repeats", mp.Agent)
	}

	back := Default()
	ApplyMeshProfileToPrefs(&back, mp)
	if back.Agent.LoopGuardMode != kongproto.LoopGuardModeObserve || back.Agent.LoopGuardRepeatCount != 7 {
		t.Fatalf("round-tripped loop guard = %+v", back.Agent)
	}
}

func TestDevicePreferencesStayOutOfMeshProfileAndSurviveProjection(t *testing.T) {
	p := Default()
	p.Interface.MobileMaterial = nil
	p.Interface.SetEffectiveMaterial(false, 1)
	p.Interface.SetEffectiveMaterial(true, 0)
	if p.Interface.Material != 0 || p.Interface.MobileMaterial == nil || *p.Interface.MobileMaterial != 1 {
		t.Fatalf("unexpected material split: mat=%d mobile=%v", p.Interface.Material, p.Interface.MobileMaterial)
	}
	p.Interface.SidebarWidth = 333
	p.Interface.Density = 1
	p.Terminal.ScrollbackMB = 64
	p.Updates.Channel = "beta"

	p.Themes.DeletedIDs = map[string]int64{
		"custom-deleted": 1700,
		"custom-revived": 1500,
	}
	p.Themes.Custom = []AppTheme{{ID: "custom-revived", Name: "Revived"}}
	base := kongproto.DefaultMeshProfile()
	base.Themes.DeletedIDs = map[string]int64{"custom-base-del": 1600}

	mp := PrefsToMeshProfile(p, base)
	if mp.Themes.DeletedIDs["custom-deleted"] != 1700 || mp.Themes.DeletedIDs["custom-base-del"] != 1600 {
		t.Fatalf("expected merged DeletedIDs preserved, got %+v", mp.Themes.DeletedIDs)
	}
	if _, exists := mp.Themes.DeletedIDs["custom-revived"]; exists {
		t.Fatalf("expected active custom-revived theme to clear its tombstone, got %+v", mp.Themes.DeletedIDs)
	}

	back := p
	back.Interface.SidebarWidth = 288
	back.Interface.Density = 0
	back.Terminal.ScrollbackMB = 10
	back.Updates.Channel = "stable"
	ApplyMeshProfileToPrefs(&back, mp)
	if back.Interface.SidebarWidth != 288 || back.Interface.Density != 0 ||
		back.Terminal.ScrollbackMB != 10 || back.Updates.Channel != "stable" {
		t.Fatalf("mesh projection overwrote device-local values: iface=%+v terminal=%+v updates=%+v",
			back.Interface, back.Terminal, back.Updates)
	}
	if back.Themes.DeletedIDs["custom-deleted"] != 1700 {
		t.Fatalf("expected round-tripped DeletedIDs preserved, got %+v", back.Themes.DeletedIDs)
	}
}

func TestLegacyDevicePreferencesAdoptOnce(t *testing.T) {
	raw := []byte(`{
		"interface": {"density": 1, "sidebar_width": 321, "layout": 2, "show_on_launch": false},
		"notifications": {"position": 2, "volume": 0.4, "done": {"enabled": true, "sound_name": "Success"}},
		"shortcuts": {"recorded": {"open-settings": "cmd+,"}},
		"updates": {"automation": "manual", "channel": "beta", "interval_hours": 8},
		"terminal": {"exit_behavior": "close-clean", "scrollback_mb": 64},
		"developer": {"minimal_stream": true, "metal_hud": true},
		"remote_desktop": {"max_fps": 120, "quick_inputs": [{"id": "qi-1", "text": "hi"}]},
		"composer": {"last_project_id": "proj-legacy"}
	}`)
	p := Default()
	if !ApplyLegacyDeviceMeshProfile(&p, raw) {
		t.Fatal("expected legacy device settings to be adopted")
	}
	if p.Interface.Density != 1 || p.Interface.SidebarWidth != 321 || p.Interface.ShowOnLaunch {
		t.Fatalf("legacy interface not adopted: %+v", p.Interface)
	}
	if p.Notifications.Position != 2 || p.Notifications.Volume != 0.4 || p.Notifications.Done.SoundName != "Success" {
		t.Fatalf("legacy notifications not adopted: %+v", p.Notifications)
	}
	if p.Shortcuts.Recorded["open-settings"] != "cmd+," {
		t.Fatalf("legacy shortcuts not adopted: %+v", p.Shortcuts)
	}
	if p.Updates.Automation != "manual" || p.Updates.Channel != "beta" || p.Updates.IntervalHours != 8 {
		t.Fatalf("legacy updates not adopted: %+v", p.Updates)
	}
	if p.Terminal.ExitBehavior != "close-clean" || p.Terminal.ScrollbackMB != 64 {
		t.Fatalf("legacy terminal not adopted: %+v", p.Terminal)
	}
	if !p.Developer.MinimalStream || !p.Developer.MetalHUD {
		t.Fatalf("legacy developer options not adopted: %+v", p.Developer)
	}
	if p.RemoteDesktop.MaxFPS != 120 || len(p.RemoteDesktop.QuickInputs) != 1 {
		t.Fatalf("legacy remote desktop options not adopted: %+v", p.RemoteDesktop)
	}
	if p.Composer.LastProjectID != "proj-legacy" {
		t.Fatalf("legacy last project not adopted: %q", p.Composer.LastProjectID)
	}

	empty := Default()
	if ApplyLegacyDeviceMeshProfile(&empty, []byte(`{}`)) {
		t.Fatal("empty snapshot must not count as an adoption")
	}
}
