package prefs

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRemoteDesktopPreferencesToolbarAndQuickInputs(t *testing.T) {
	var rd RemoteDesktopPreferences
	if rd.IsToolbarItemHidden("keys") {
		t.Fatal("toolbar item should not start hidden")
	}
	if !rd.ToggleToolbarItemHidden(" keys ") || !rd.IsToolbarItemHidden("keys") {
		t.Fatal("expected keys toolbar item toggled hidden")
	}
	if rd.ToggleToolbarItemHidden("   ") {
		t.Fatal("blank toolbar item should be ignored")
	}
	if !rd.ToggleToolbarItemHidden("keys") || rd.IsToolbarItemHidden("keys") {
		t.Fatal("expected second toggle to restore toolbar item")
	}

	if rd.AddQuickInput("Empty", "") {
		t.Fatal("quick input with empty text should be rejected")
	}
	if !rd.AddQuickInput(" Status ", "git status\n") || !rd.AddQuickInput("Diff", "git diff\n") {
		t.Fatal("expected valid quick inputs to be added")
	}
	if len(rd.QuickInputs) != 2 || rd.QuickInputs[0].ID != "qi-1" || rd.QuickInputs[0].Label != "Status" {
		t.Fatalf("unexpected QuickInputs: %+v", rd.QuickInputs)
	}
	if !rd.RemoveQuickInput("qi-1") || len(rd.QuickInputs) != 1 || rd.QuickInputs[0].ID != "qi-2" {
		t.Fatalf("expected qi-1 removed, got %+v", rd.QuickInputs)
	}
	// Adding after removal avoids colliding with surviving IDs (qi-2).
	if !rd.AddQuickInput("Test", "go test ./...") {
		t.Fatal("expected quick input addition after removal to succeed")
	}
	if rd.QuickInputs[1].ID != "qi-2x" {
		t.Fatalf("expected collision-free ID qi-2x, got %q", rd.QuickInputs[1].ID)
	}

	rd.MaxFPS = 75
	rd.CloseWindowAction = " PIP "
	rd.Normalize()
	if rd.MaxFPS != 0 || rd.CloseWindowAction != "pip" {
		t.Fatalf("unexpected Normalize output: %+v", rd)
	}
	rd.CloseWindowAction = "background"
	rd.Normalize()
	if rd.CloseWindowAction != "" {
		t.Fatalf("background action should normalize to empty default, got %q", rd.CloseWindowAction)
	}
}

func TestComposerPreferencesProjectSelectionAndMeshFallback(t *testing.T) {
	split := func(q string) (string, string) {
		if after, ok := strings.CutPrefix(q, "@"); ok {
			if sid, raw, has := strings.Cut(after, "/"); has {
				return sid, raw
			}
		}
		return "local", q
	}

	var comp ComposerPreferences
	if !comp.SetProjectSelection("proj-raw", ComposerProjectSelection{Model: "gpt-5.4", Effort: "high"}) {
		t.Fatal("expected initial selection write to report change")
	}
	if comp.SetProjectSelection("proj-raw", ComposerProjectSelection{Model: "gpt-5.4", Effort: "high"}) {
		t.Fatal("duplicate selection write should not report change")
	}

	sel, ok := comp.LookupProjectSelection("@peer-a/proj-raw", "local", "hostid:abc", split, func(string) bool { return false })
	if !ok || sel.Model != "gpt-5.4" {
		t.Fatalf("expected peer fallback to raw selection, got (%+v, %v)", sel, ok)
	}
	if _, ok := comp.LookupProjectSelection("@peer-a/proj-raw", "local", "hostid:abc", split, func(string) bool { return true }); ok {
		t.Fatal("expected local conflict to block raw fallback")
	}

	if !comp.SetProjectSelection("hostid:abc123/proj-local", ComposerProjectSelection{Engine: "claude", Model: "sonnet"}) {
		t.Fatal("expected qualified local-host selection write")
	}
	if !comp.SetLastProjectID("proj-local", func(id string) bool { return id == "creation" }) {
		t.Fatal("expected LastProjectID update")
	}
	if comp.SetLastProjectID("creation", func(id string) bool { return id == "creation" }) {
		t.Fatal("creation project must be skipped")
	}
	if !comp.SetProjectSelection("proj-raw", ComposerProjectSelection{}) {
		t.Fatal("zeroing existing selection should delete it and report change")
	}
	if _, ok := comp.Projects["proj-raw"]; ok {
		t.Fatal("zeroed project selection should be deleted from map")
	}
}

func TestNoteProjectUsed(t *testing.T) {
	var p ComposerPreferences
	t0 := time.UnixMilli(1_797_000_000_000)
	if p.NoteProjectUsed(" ", t0) || !p.NoteProjectUsed("a", t0) || !p.NoteProjectUsed("b", t0) {
		t.Fatalf("unexpected changes: %v", p.ProjectUsedAt)
	}
	if p.ProjectUsedAt["b"] <= p.ProjectUsedAt["a"] {
		t.Fatalf("the later use must sort first: %v", p.ProjectUsedAt)
	}
	if p.NoteProjectUsed("b", t0.Add(time.Minute)) {
		t.Fatal("another message in the most recent project should not be saved again so soon")
	}
	if !p.NoteProjectUsed("b", t0.Add(time.Hour)) || !p.NoteProjectUsed("a", t0.Add(time.Hour)) {
		t.Fatal("a later use, or a change of order, should be saved")
	}
	for i := range maxUsedProjects + 5 {
		p.NoteProjectUsed(fmt.Sprintf("p%d", i), t0.Add(2*time.Hour+time.Duration(i)*time.Second))
	}
	if len(p.ProjectUsedAt) != maxUsedProjects || p.ProjectUsedAt["a"] != 0 {
		t.Fatalf("kept %d projects, oldest %d", len(p.ProjectUsedAt), p.ProjectUsedAt["a"])
	}

	// It stays on this device and survives a restart.
	src := Default()
	src.Composer = p
	dst := Default()
	ApplyDevicePreferences(&dst, DevicePreferencesFrom(src))
	if len(dst.Composer.ProjectUsedAt) != maxUsedProjects || DifferFromDefaults(dst) {
		t.Fatal("last use lost in the device document, or taken for a setting")
	}
	src.Composer.NoteProjectUsed("later", t0.Add(9*time.Hour))
	if dst.Composer.ProjectUsedAt["later"] != 0 {
		t.Fatal("the device document shares its map with the live preferences")
	}
}
