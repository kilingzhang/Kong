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

	mp := PrefsToMeshProfile(p, kongproto.DefaultMeshProfile())
	if !mp.Developer.FakeAgentSandbox || !mp.Translation.Enabled {
		t.Fatalf("expected Developer/Translation carried in MeshProfile: %+v", mp)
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
	if !MeshProfilesVisuallyEqual(mp, mpMetaDiff) {
		t.Fatal("expected MeshProfilesVisuallyEqual to ignore revision/timestamp/origin metadata")
	}
}
