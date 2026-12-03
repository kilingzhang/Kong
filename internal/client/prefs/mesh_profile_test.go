package prefs

import (
	"testing"

	"kong/internal/kongproto"
)

func TestMeshProfilePrefsRoundTripAndVisualEquality(t *testing.T) {
	p := Default()
	p.Developer.FakeAgentSandbox = true
	p.Translation.Enabled = true
	p.Composer.LastProjectID = "proj-1"
	p.Composer.Projects = map[string]ComposerProjectSelection{
		"proj-1": {Engine: "claude", Model: "claude-sonnet", Effort: "high"},
	}

	base := kongproto.DefaultMeshProfile()
	base.Interface.SidebarSessionGroupsUpdatedAtMs = 1796260000123
	mp := PrefsToMeshProfile(p, base)
	if !mp.Developer.FakeAgentSandbox || !mp.Translation.Enabled {
		t.Fatalf("expected Developer/Translation carried in MeshProfile: %+v", mp)
	}
	if mp.Interface.SidebarSessionGroupsUpdatedAtMs != base.Interface.SidebarSessionGroupsUpdatedAtMs {
		t.Fatalf("expected PrefsToMeshProfile to preserve SidebarSessionGroupsUpdatedAtMs=%d, got %d",
			base.Interface.SidebarSessionGroupsUpdatedAtMs, mp.Interface.SidebarSessionGroupsUpdatedAtMs)
	}

	var roundTrip Preferences
	ApplyMeshProfileToPrefs(&roundTrip, mp)
	if !roundTrip.Developer.FakeAgentSandbox || !roundTrip.Translation.Enabled {
		t.Fatalf("expected round-tripped Developer/Translation flags, got %+v", roundTrip)
	}
	if got := roundTrip.Composer.Projects["proj-1"]; got.Engine != "claude" || got.Model != "claude-sonnet" || got.Effort != "high" {
		t.Fatalf("expected Composer project selection preserved, got %+v", got)
	}

	mpMetaDiff := mp
	mpMetaDiff.Revision = 42
	mpMetaDiff.UpdatedAtUnixMs = 999999
	mpMetaDiff.OriginHostID = "host:other"
	mpMetaDiff.Interface.SidebarSessionGroupsUpdatedAtMs = 1796269999999
	mpMetaDiff.Translation.UpdatedAtMs = 1796269999111
	mpMetaDiff.RemoteDesktop.UpdatedAtMs = 1796269999222
	if !MeshProfilesVisuallyEqual(mp, mpMetaDiff) {
		t.Fatal("expected MeshProfilesVisuallyEqual to ignore revision/timestamp/origin and section timestamp metadata")
	}
}

func TestMeshProfileMobileMaterialAndThemeTombstones(t *testing.T) {
	p := Default()
	if got := p.Interface.EffectiveMaterial(true); got != 1 {
		t.Fatalf("desktop EffectiveMaterial = %d, want 1", got)
	}
	if got := p.Interface.EffectiveMaterial(false); got != 0 {
		t.Fatalf("mobile default EffectiveMaterial = %d, want 0", got)
	}
	p.Interface.SetEffectiveMaterial(false, 1)
	p.Interface.SetEffectiveMaterial(true, 0)
	if p.Interface.Material != 0 || p.Interface.MobileMaterial == nil || *p.Interface.MobileMaterial != 1 {
		t.Fatalf("unexpected material split: mat=%d mobile=%v", p.Interface.Material, p.Interface.MobileMaterial)
	}

	p.Themes.DeletedIDs = map[string]int64{
		"custom-deleted": 1700,
		"custom-revived": 1500,
	}
	p.Themes.Custom = []AppTheme{{ID: "custom-revived", Name: "Revived"}}
	base := kongproto.DefaultMeshProfile()
	base.Themes.DeletedIDs = map[string]int64{"custom-base-del": 1600}
	base.Translation.UpdatedAtMs = 1234
	base.RemoteDesktop.UpdatedAtMs = 5678

	mp := PrefsToMeshProfile(p, base)
	if mp.Translation.UpdatedAtMs != 1234 || mp.RemoteDesktop.UpdatedAtMs != 5678 {
		t.Fatalf("expected section timestamps preserved, got tr=%d rd=%d", mp.Translation.UpdatedAtMs, mp.RemoteDesktop.UpdatedAtMs)
	}
	if mp.Interface.MobileMaterial == nil || *mp.Interface.MobileMaterial != 1 {
		t.Fatalf("expected MobileMaterial=1 in MeshProfile, got %v", mp.Interface.MobileMaterial)
	}
	if mp.Themes.DeletedIDs["custom-deleted"] != 1700 || mp.Themes.DeletedIDs["custom-base-del"] != 1600 {
		t.Fatalf("expected merged DeletedIDs preserved, got %+v", mp.Themes.DeletedIDs)
	}
	if _, exists := mp.Themes.DeletedIDs["custom-revived"]; exists {
		t.Fatalf("expected active custom-revived theme to clear its tombstone, got %+v", mp.Themes.DeletedIDs)
	}

	var back Preferences
	ApplyMeshProfileToPrefs(&back, mp)
	if back.Interface.EffectiveMaterial(false) != 1 || back.Interface.EffectiveMaterial(true) != 0 {
		t.Fatalf("round-trip effective material mismatch: %+v", back.Interface)
	}
	if back.Themes.DeletedIDs["custom-deleted"] != 1700 {
		t.Fatalf("expected round-tripped DeletedIDs preserved, got %+v", back.Themes.DeletedIDs)
	}
}
