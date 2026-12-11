//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"kong/internal/agentsvc"
)

func mustJSONStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestDiscoverSkills(t *testing.T) {
	cfgDir := t.TempDir()
	cwd := t.TempDir()

	// User skill under <configDir>/skills/release/SKILL.md.
	userSkillDir := filepath.Join(cfgDir, "skills", "release")
	if err := os.MkdirAll(userSkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userSkillDir, "SKILL.md"), []byte(`---
name: release
description: Cut a tagged release
user-invocable: true
disable-model-invocation: yes
argument-hint: "[--beta]"
---
Run release checks.
`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Project command under <cwd>/.claude/commands/audit.md.
	cmdDir := filepath.Join(cwd, ".claude", "commands")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmdDir, "audit.md"), []byte(`---
description: Audit dependencies
---
Check go.mod.
`), 0o644); err != nil {
		t.Fatal(err)
	}

	skills := DiscoverSkills(cfgDir, cwd)
	byName := make(map[string]agentproto.SkillMeta, len(skills))
	for _, sk := range skills {
		byName[sk.Name] = sk
	}
	rel, ok := byName["release"]
	if !ok {
		t.Fatalf("expected release skill in %+v", skills)
	}
	if rel.Description != "Cut a tagged release" || rel.Scope != "user" {
		t.Fatalf("unexpected release skill metadata: %+v", rel)
	}
	aud, ok := byName["audit"]
	if !ok || aud.Scope != "project" {
		t.Fatalf("expected project audit command in %+v", skills)
	}
}

func TestDiscoverSkillsFollowsSymlinkedSkillDirectory(t *testing.T) {
	cfgDir := t.TempDir()
	cwd := t.TempDir()
	sourceDir := t.TempDir()
	sourceSkill := filepath.Join(sourceDir, "lang-refactor")
	if err := os.MkdirAll(sourceSkill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceSkill, "SKILL.md"), []byte("---\nname: lang-refactor\ndescription: Refactor behavior\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	skillsDir := filepath.Join(cfgDir, "skills")
	if err := os.MkdirAll(skillsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sourceSkill, filepath.Join(skillsDir, "lang-refactor")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	skills := DiscoverSkills(cfgDir, cwd)
	byName := make(map[string]agentproto.SkillMeta, len(skills))
	for _, sk := range skills {
		byName[sk.Name] = sk
	}
	sk, ok := byName["lang-refactor"]
	if !ok {
		t.Fatalf("expected symlinked lang-refactor skill in %+v", skills)
	}
	if sk.Scope != "user" {
		t.Fatalf("expected user scope, got %+v", sk)
	}
	if !strings.HasPrefix(sk.Path, filepath.Join(cfgDir, "skills")+string(filepath.Separator)) {
		t.Fatalf("expected native config path, got %q", sk.Path)
	}
}

func TestDiscoverSkillsPluginsUserInvocationOnlyAndOverrides(t *testing.T) {
	cfgDir := t.TempDir()
	cwd := t.TempDir()
	pluginDir := t.TempDir()

	manualDir := filepath.Join(cfgDir, "skills", "deploy")
	if err := os.MkdirAll(manualDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manualDir, "SKILL.md"), []byte("---\nname: deploy\ndescription: |\n  Deploy service\n  to staging\ndisable-model-invocation: true\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(pluginDir, ".claude-plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, ".claude-plugin", "plugin.json"), []byte(`{"name":"acme","skills":"skills"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pluginDir, "skills", "audit"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "skills", "audit", "SKILL.md"), []byte("---\nname: audit\ndescription: Security audit\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	blockedDir := filepath.Join(cwd, ".claude", "skills", "blocked")
	if err := os.MkdirAll(blockedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blockedDir, "SKILL.md"), []byte("---\nname: blocked\ndescription: hidden\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte("// jsonc\n{\"skillOverrides\": {\"blocked\": \"off\"},}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	skills := DiscoverSkillsWithOptions(SkillDiscoveryOptions{
		ConfigDir:  cfgDir,
		Cwd:        cwd,
		LaunchArgs: `--plugin-dir "` + pluginDir + `"`,
	})
	byName := make(map[string]agentproto.SkillMeta, len(skills))
	for _, sk := range skills {
		byName[sk.Name] = sk
	}
	dep, ok := byName["deploy"]
	if !ok || !dep.UserInvocationOnly || !strings.Contains(dep.Description, "Deploy service") {
		t.Fatalf("expected deploy skill with UserInvocationOnly=true and multiline desc, got %+v", dep)
	}
	if _, ok := byName["acme:audit"]; !ok {
		t.Fatalf("expected --plugin-dir skill acme:audit, got %+v", skills)
	}
	if _, exists := byName["blocked"]; exists {
		t.Fatal("expected settings.json skillOverrides off to hide blocked skill")
	}
}

func TestDiscoverSkillsInstalledOptInAndShadowing(t *testing.T) {
	cfgDir := t.TempDir()
	cwd := t.TempDir()
	instDir := t.TempDir()

	if err := os.MkdirAll(filepath.Join(instDir, ".claude-plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(instDir, ".claude-plugin", "plugin.json"), []byte(`{"name":"optin"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(instDir, "skills", "secret"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(instDir, "skills", "secret", "SKILL.md"), []byte("---\ndescription: needs opt-in\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfgDir, "plugins"), 0o755); err != nil {
		t.Fatal(err)
	}
	ipJSON := `{"plugins":{"optin@market":[{"scope":"user","installPath":` + mustJSONStr(instDir) + `}]}}`
	if err := os.WriteFile(filepath.Join(cfgDir, "plugins", "installed_plugins.json"), []byte(ipJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte(`{"enabledPlugins":{"other":{"nested":true}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(cfgDir, "skills", "shadowed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "skills", "shadowed", "SKILL.md"), []byte("---\nuser-invocable: false\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cwd, ".claude", "skills", "shadowed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".claude", "skills", "shadowed", "SKILL.md"), []byte("---\ndescription: project fallback\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	skills := DiscoverSkillsWithOptions(SkillDiscoveryOptions{ConfigDir: cfgDir, Cwd: cwd})
	for _, sk := range skills {
		if sk.Name == "optin:secret" {
			t.Fatal("installed plugin loaded without explicit enabledPlugins opt-in")
		}
		if sk.Name == "shadowed" {
			t.Fatal("lower-precedence project skill was not shadowed by user-invocable: false user skill")
		}
	}
}

func TestDiscoverSkillsMarketplaceRootEntry(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "claude-home")
	marketplaceDir := filepath.Join(tmp, "marketplace")
	marketplaceJSON := `{
		"name": "shared-root",
		"plugins": [
			{"name": "collection-a", "source": "./", "skills": ["./skills/skill-one"]},
			{"name": "collection-b", "source": "./", "skills": ["./skills/skill-two"]}
		]
	}`
	instA := filepath.Join(cfgDir, "plugins", "cache", "shared-root", "collection-a", "abc123")
	instB := filepath.Join(cfgDir, "plugins", "cache", "shared-root", "collection-b", "abc123")
	for _, root := range []string{marketplaceDir, instA, instB} {
		for _, pair := range [][2]string{{"skill-one", "# One"}, {"skill-two", "# Two"}} {
			dir := filepath.Join(root, "skills", pair[0])
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\ndescription: "+pair[1]+"\n---\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Join(root, ".claude-plugin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ".claude-plugin", "marketplace.json"), []byte(marketplaceJSON), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "plugins", "known_marketplaces.json"), []byte(`{
		"shared-root": {"installLocation": `+mustJSONStr(marketplaceDir)+`}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "plugins", "installed_plugins.json"), []byte(`{
		"version": 2,
		"plugins": {
			"collection-a@shared-root": [{"scope": "user", "installPath": `+mustJSONStr(instA)+`}],
			"collection-b@shared-root": [{"scope": "user", "installPath": `+mustJSONStr(instB)+`}]
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte(`{
		"enabledPlugins": {"collection-a@shared-root": true, "collection-b@shared-root": true}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	skills := DiscoverSkillsWithOptions(SkillDiscoveryOptions{ConfigDir: cfgDir})
	var names []string
	for _, sk := range skills {
		names = append(names, sk.Name)
	}
	if len(names) != 2 || names[0] != "collection-a:skill-one" || names[1] != "collection-b:skill-two" {
		t.Fatalf("expected [collection-a:skill-one collection-b:skill-two], got %v", names)
	}
}

func TestDiscoverSkillsShadowsUniversalWhenMerged(t *testing.T) {
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")
	t.Setenv("KONG_STATE_DIR", "")

	stateDir := t.TempDir()
	homeDir := t.TempDir()
	repoDir := t.TempDir()
	claudeCfgDir := filepath.Join(homeDir, ".claude")

	writeSkill := func(root, name, desc string) {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		content := "---\nname: " + name + "\ndescription: " + desc + "\n---\nbody\n"
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeSkill(filepath.Join(claudeCfgDir, "skills"), "shared-skill", "Claude native version")
	writeSkill(filepath.Join(homeDir, ".agents", "skills"), "shared-skill", "Global .agents version")
	writeSkill(filepath.Join(homeDir, ".agents", "skills"), "user-universal", "User .agents skill")
	writeSkill(filepath.Join(repoDir, ".agents", "skills"), "repo-universal", "Repo .agents skill")
	writeSkill(filepath.Join(repoDir, ".gemini", "skills"), "gemini-only", "Gemini repo skill")

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:       stateDir,
		KongCLIHomeDir: homeDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	drv := NewDriver(Options{Service: svc})
	svc.RegisterDriver(drv)
	if _, err := drv.ConfigureClaude(context.Background(), agentproto.ClaudeConfig{ConfigDir: claudeCfgDir}); err != nil {
		t.Fatalf("ConfigureClaude: %v", err)
	}

	claudeSkills, err := svc.ProviderSkills(context.Background(), agentproto.EngineClaude, "", repoDir)
	if err != nil {
		t.Fatalf("ListClaudeSkills: %v", err)
	}
	byName := make(map[string]agentproto.SkillMeta, len(claudeSkills))
	for _, sk := range claudeSkills {
		byName[sk.Name] = sk
	}
	if byName["shared-skill"].Description != "Claude native version" {
		t.Fatalf("expected Claude native skill to win over .agents, got %+v", byName["shared-skill"])
	}
	if _, ok := byName["repo-universal"]; !ok {
		t.Fatalf("expected repo-universal in Claude skills, got %+v", claudeSkills)
	}
	if _, ok := byName["user-universal"]; !ok {
		t.Fatalf("expected user-universal in Claude skills, got %+v", claudeSkills)
	}

	proj, _, err := svc.AddProject("EngineScoped", repoDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	scopedSkills, err := svc.ListSkillsForEngine(context.Background(), proj.ID, agentproto.EngineClaude, true)
	if err != nil {
		t.Fatalf("ListSkillsForEngine(claude): %v", err)
	}
	scopedByName := make(map[string]agentproto.SkillMeta, len(scopedSkills))
	for _, sk := range scopedSkills {
		scopedByName[sk.Name] = sk
	}
	if _, ok := scopedByName["shared-skill"]; !ok {
		t.Fatalf("expected shared-skill in ListSkillsForEngine(claude), got %+v", scopedSkills)
	}
	if _, ok := scopedByName["repo-universal"]; !ok {
		t.Fatalf("expected repo-universal in ListSkillsForEngine(claude), got %+v", scopedSkills)
	}
	if _, ok := scopedByName["user-universal"]; !ok {
		t.Fatalf("expected user-universal in ListSkillsForEngine(claude), got %+v", scopedSkills)
	}
	if _, ok := scopedByName["gemini-only"]; ok {
		t.Fatalf("did not expect gemini-only in ListSkillsForEngine(claude), got %+v", scopedSkills)
	}

	// Verify Session.resolveSkillTargets resolves $skill targets when Driver is wired with
	// Service only (SkillCatalogProvider and SkillCatalogForInstance unset, matching kongd).
	svcDrv := NewDriver(Options{Service: svc})
	svcSess := &Session{driver: svcDrv, cwd: repoDir}
	targets := svcSess.resolveSkillTargets(context.Background())
	if _, ok := targets["shared-skill"]; !ok {
		t.Fatalf("expected resolveSkillTargets to include shared-skill via Service catalog, got %+v", targets)
	}
	if _, ok := targets["repo-universal"]; !ok {
		t.Fatalf("expected resolveSkillTargets to include repo-universal via Service catalog, got %+v", targets)
	}
	universal := targets["repo-universal"]
	if universal.CommandName != protocol.AgentsPluginCommandPrefix+"repo-universal" {
		t.Fatalf("expected repo-universal to dispatch through the agents plugin namespace, got %+v", universal)
	}
	if _, ok := targets[protocol.AgentsPluginCommandPrefix+"repo-universal"]; !ok {
		t.Fatalf("expected resolveSkillTargets to include the agents:repo-universal command, got %+v", targets)
	}
	legacy, ok := targets["agents-skills:shared-skill"]
	if !ok {
		t.Fatalf("expected resolveSkillTargets to include the legacy agents-skills alias, got %+v", targets)
	}
	if legacy.CommandName != "shared-skill" {
		t.Fatalf("expected legacy alias to resolve to the native bare command, got %+v", legacy)
	}
}
