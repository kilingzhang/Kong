package customizations

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCompilerPrecedenceManifestAndRuleDiscovery(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	state := t.TempDir()

	writeSkill := func(base, folder, name, desc string) {
		dir := filepath.Join(base, folder)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: " + name + "\ndescription: " + desc + "\n---\n"
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeSkill(filepath.Join(home, ".agents", "skills"), "shared", "shared", "user-version")
	writeSkill(filepath.Join(repo, ".agents", "skills"), "shared", "shared", "repo-version")
	writeSkill(filepath.Join(home, ".agents", "skills"), "only-user", "only-user", "user-only")

	got := ScanUniversalAgentsSkills(repo, home, false)
	if len(got) != 2 {
		t.Fatalf("expected 2 universal skills, got %+v", got)
	}
	if got[0].Name != "shared" || got[0].Description != "repo-version" {
		t.Fatalf("expected repo .agents/skills to override user, got %+v", got[0])
	}

	// Verify DiscoverUniversalRules finds global + repo AGENTS.md and .agents/rules/*.md.
	if err := os.MkdirAll(filepath.Join(repo, ".agents", "rules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("# Repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".agents", "rules", "style.md"), []byte("# Style\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rules := DiscoverUniversalRules(repo, home, false)
	if len(rules) != 2 {
		t.Fatalf("expected 2 discovered rule files, got %v", rules)
	}

	// Verify SyncAntigravitySkillsJSON dirty check & removal when empty.
	profileDir := filepath.Join(state, "agy")
	extDir := filepath.Join(t.TempDir(), "ryugi-skills")
	writeSkill(extDir, "artifacts", "artifacts", "Artifacts")
	SyncAntigravitySkillsJSON(profileDir, home, false, []ExtensionSkillSource{{
		PluginID:     "ryugi",
		Dir:          extDir,
		IncludeNames: []string{"interface-craft", "artifacts"},
	}}, true)
	mf := BuildAntigravitySkillsManifest(home, false, []ExtensionSkillSource{{
		PluginID:     "ryugi",
		Dir:          extDir,
		IncludeNames: []string{"interface-craft", "artifacts"},
	}})
	if len(mf.Entries) != 2 || !slices.Equal(mf.Entries[1].IncludeOnly, []string{"artifacts", "interface-craft"}) {
		t.Fatalf("unexpected manifest entries: %+v", mf.Entries)
	}
	SyncAntigravitySkillsJSON(profileDir, "", true, nil, true)
	if _, err := os.Stat(filepath.Join(profileDir, "config", "skills.json")); !os.IsNotExist(err) {
		t.Fatalf("expected skills.json removed when empty, err=%v", err)
	}
}
