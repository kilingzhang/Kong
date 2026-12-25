package customizations

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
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
	SyncAntigravitySkillsJSON(profileDir, home, false, true)
	mf := BuildAntigravitySkillsManifest(home, false)
	if len(mf.Entries) != 1 || mf.Entries[0].Path != filepath.Join(home, ".agents", "skills") {
		t.Fatalf("unexpected manifest entries: %+v", mf.Entries)
	}
	SyncAntigravitySkillsJSON(profileDir, "", true, true)
	if _, err := os.Stat(filepath.Join(profileDir, "config", "skills.json")); !os.IsNotExist(err) {
		t.Fatalf("expected skills.json removed when empty, err=%v", err)
	}
}

func TestAntigravitySkillsSymlinkLoopProfileSkillsJSONAndPluginManifests(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	profile := t.TempDir()

	writeSkill := func(dir, name string) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: desc\n---\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. #46375: symlink loop beside valid skill inside .agents/skills must not break discovery.
	repoSkills := filepath.Join(repo, ".agents", "skills")
	writeSkill(filepath.Join(repoSkills, "review"), "review")
	if runtime.GOOS != "windows" {
		_ = os.Symlink(filepath.Join(repoSkills, "loop-b"), filepath.Join(repoSkills, "loop-a"))
		_ = os.Symlink(filepath.Join(repoSkills, "loop-a"), filepath.Join(repoSkills, "loop-b"))
	}

	// 2. #46439: instance profile $GEMINI_HOME/config/skills.json discovered before ~/.gemini/config/skills.json.
	profileSkillTarget := filepath.Join(t.TempDir(), "factory-review")
	writeSkill(profileSkillTarget, "factory-review-46432")
	cfgDir := filepath.Join(profile, "config")
	_ = os.MkdirAll(cfgDir, 0o755)
	skillsJSON, _ := json.Marshal(AntigravitySkillsManifest{
		Entries: []AntigravitySkillsRef{{Path: profileSkillTarget}},
	})
	if err := os.WriteFile(filepath.Join(cfgDir, "skills.json"), skillsJSON, 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. #43588: plugin.json manifest skill paths, strict manifest choice, and agent-plugins schema guard.
	pluginsDir := filepath.Join(cfgDir, "plugins")

	// Valid plugin with .antigravity-plugin/plugin.json listing extra paths (string array).
	pValid := filepath.Join(pluginsDir, "custom-plug")
	_ = os.MkdirAll(filepath.Join(pValid, ".antigravity-plugin"), 0o755)
	_ = os.WriteFile(filepath.Join(pValid, ".antigravity-plugin", "plugin.json"), []byte(`{"skills":["./engineering","./extra/strict"]}`), 0o644)
	writeSkill(filepath.Join(pValid, "skills", "default-skill"), "plug-default")
	writeSkill(filepath.Join(pValid, "engineering", "tdd"), "plug-tdd")
	writeSkill(filepath.Join(pValid, "extra", "strict"), "plug-strict")

	// Plugin with NO manifest must be skipped even if it has skills/.
	pNoManifest := filepath.Join(pluginsDir, "no-manifest")
	writeSkill(filepath.Join(pNoManifest, "skills", "ghost"), "plug-ghost")

	// Plugin whose first manifest (.antigravity-plugin/plugin.json) is invalid must be skipped
	// without falling back to plugin.json.
	pBrokenFirst := filepath.Join(pluginsDir, "broken-first")
	_ = os.MkdirAll(filepath.Join(pBrokenFirst, ".antigravity-plugin"), 0o755)
	_ = os.WriteFile(filepath.Join(pBrokenFirst, ".antigravity-plugin", "plugin.json"), []byte(`{bad json`), 0o644)
	_ = os.WriteFile(filepath.Join(pBrokenFirst, "plugin.json"), []byte(`{"skills":["./fallback"]}`), 0o644)
	writeSkill(filepath.Join(pBrokenFirst, "fallback", "nope"), "plug-broken-fallback")

	// Plugin with agent-plugins.org $schema ignores `skills` field but still loads skills/.
	pAgentSchema := filepath.Join(pluginsDir, "agent-schema")
	_ = os.MkdirAll(pAgentSchema, 0o755)
	_ = os.WriteFile(filepath.Join(pAgentSchema, "plugin.json"), []byte(`{"$schema":"https://agent-plugins.org/schemas/v1","skills":["./ignored"]}`), 0o644)
	writeSkill(filepath.Join(pAgentSchema, "skills", "allowed"), "plug-schema-default")
	writeSkill(filepath.Join(pAgentSchema, "ignored", "blocked"), "plug-schema-ignored")

	found := ScanAntigravitySkillsWithProfile(profile, repo, home, false)
	names := make([]string, 0, len(found))
	for _, sk := range found {
		names = append(names, sk.Name)
	}
	for _, want := range []string{"review", "factory-review-46432", "plug-default", "plug-tdd", "plug-strict", "plug-schema-default"} {
		if !slices.Contains(names, want) {
			t.Fatalf("expected skill %q in %v", want, names)
		}
	}
	for _, forbidden := range []string{"plug-ghost", "plug-broken-fallback", "plug-schema-ignored"} {
		if slices.Contains(names, forbidden) {
			t.Fatalf("did not expect skill %q in %v", forbidden, names)
		}
	}
}

func TestPluginViewTellsWhenTheProjectCannotBeRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder that cannot be read")
	}
	state, project := t.TempDir(), t.TempDir()
	skills := filepath.Join(project, ".agents", "skills")
	for _, name := range []string{"ship", "review"} {
		if err := os.MkdirAll(filepath.Join(skills, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(skills, name, "SKILL.md"), []byte("---\nname: "+name+"\n---\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Neither a stray file nor a folder without a skill is a failure.
	if err := os.WriteFile(filepath.Join(skills, "README.md"), []byte("Skills"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(skills, "drafts"), 0o755); err != nil {
		t.Fatal(err)
	}
	view, err := EnsureClaudeAgentsPluginView(state, project, "", "", false)
	if err != nil || view == "" {
		t.Fatalf("view = %q, %v", view, err)
	}

	// A skill that cannot be read now stays in the view.
	hidden := filepath.Join(skills, "ship")
	if err := os.Chmod(hidden, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(hidden, 0o755) })
	if again, err := EnsureClaudeAgentsPluginView(state, project, "", "", false); err == nil || again != view {
		t.Fatalf("view = %q, %v, want %q and an error", again, err, view)
	}
	if _, err := os.Readlink(filepath.Join(view, "skills", "ship")); err != nil {
		t.Fatalf("the skill that could not be read is gone: %v", err)
	}
}
