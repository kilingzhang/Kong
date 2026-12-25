//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type stubClaudeConfigDirDriver struct {
	cfgDir string
}

func (d stubClaudeConfigDirDriver) Name() string { return agentproto.DriverClaude }
func (d stubClaudeConfigDirDriver) OpenSession(context.Context, ProviderSessionConfig) (ProviderSession, error) {
	return nil, ErrUnsupportedCapability
}
func (d stubClaudeConfigDirDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, ErrUnsupportedCapability
}
func (d stubClaudeConfigDirDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, ErrUnsupportedCapability
}
func (d stubClaudeConfigDirDriver) Close() error                              { return nil }
func (d stubClaudeConfigDirDriver) ResolveConfigDirForInstance(string) string { return d.cfgDir }
func (d stubClaudeConfigDirDriver) AllConfigDirs() []string                   { return []string{d.cfgDir} }

func writeSkillMD(t *testing.T, root, folder, name, desc string) string {
	t.Helper()
	dir := filepath.Join(root, folder)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: " + name + "\ndescription: " + desc + "\n---\n# " + name + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAntigravitySkillConfigProjectionAndDirtyCheck(t *testing.T) {
	stateDir := t.TempDir()
	homeDir := t.TempDir()
	writeSkillMD(t, filepath.Join(homeDir, ".agents", "skills"), "global-agents", "global-agents", "Universal skill")

	userSkillsJSON := filepath.Join(homeDir, ".gemini", "config", "skills.json")
	if err := os.MkdirAll(filepath.Dir(userSkillsJSON), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userSkillsJSON, []byte(`{"entries":[]}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{
		StateDir:       stateDir,
		KongCLIHomeDir: homeDir,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// Materialize Antigravity profile config/skills.json.
	svc.syncAntigravitySkillConfig(true)
	skillsJSONPath := filepath.Join(svc.AntigravityProfileRootDir(), "config", "skills.json")
	raw, err := os.ReadFile(skillsJSONPath)
	if err != nil {
		t.Fatalf("read skills.json: %v", err)
	}
	var doc antigravitySkillsJSONDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal skills.json: %v\n%s", err, raw)
	}
	if len(doc.Inherits) != 1 || doc.Inherits[0].Path != userSkillsJSON {
		t.Fatalf("expected user skills.json in inherits, got %+v", doc.Inherits)
	}
	if len(doc.Entries) != 1 || doc.Entries[0].Path != filepath.Join(homeDir, ".agents", "skills") || len(doc.Entries[0].IncludeOnly) != 0 {
		t.Fatalf("expected only ~/.agents/skills, got %+v", doc.Entries)
	}

	// An unchanged projection leaves the file alone.
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(skillsJSONPath, past, past); err != nil {
		t.Fatal(err)
	}
	svc.syncAntigravitySkillConfig(true)
	if info, err := os.Stat(skillsJSONPath); err != nil || info.ModTime().After(past.Add(time.Minute)) {
		t.Fatalf("unchanged skills.json was rewritten: %v, %v", info, err)
	}
}

func TestUniversalAgentsSkillsDiscoveryAndClaudePluginView(t *testing.T) {
	stateDir := t.TempDir()
	homeDir := t.TempDir()
	repoDir := t.TempDir()
	claudeCfgDir := filepath.Join(homeDir, ".claude")

	// Native Claude skill shadows same-name skill from ~/.agents/skills.
	writeSkillMD(t, filepath.Join(claudeCfgDir, "skills"), "shared-skill", "shared-skill", "Claude native version")
	writeSkillMD(t, filepath.Join(homeDir, ".agents", "skills"), "shared-skill", "shared-skill", "Global .agents version")
	writeSkillMD(t, filepath.Join(homeDir, ".agents", "skills"), "user-universal", "user-universal", "User .agents skill")
	writeSkillMD(t, filepath.Join(repoDir, ".agents", "skills"), "repo-universal", "repo-universal", "Repo .agents skill")

	svc, err := New(Options{
		StateDir:       stateDir,
		KongCLIHomeDir: homeDir,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	svc.RegisterDriver(stubClaudeConfigDirDriver{cfgDir: claudeCfgDir})

	// 1. Universal discovery (Pi/ACP SkillCatalogProvider) includes repo + user .agents.
	univ, err := svc.ListUniversalSkills(context.Background(), repoDir)
	if err != nil {
		t.Fatalf("ListUniversalSkills: %v", err)
	}
	univNames := make(map[string]bool)
	for _, sk := range univ {
		univNames[sk.Name] = true
	}
	if !univNames["repo-universal"] || !univNames["user-universal"] {
		t.Fatalf("expected repo + user .agents skills, got %+v", univ)
	}

	// 2. Antigravity local listing includes ~/.agents/skills + repo .agents/skills.
	agySkills := svc.listLocalAndAntigravitySkills(repoDir)
	agyNames := make(map[string]bool)
	for _, sk := range agySkills {
		agyNames[sk.Name] = true
	}
	if !agyNames["repo-universal"] || !agyNames["user-universal"] {
		t.Fatalf("expected Antigravity listing to include universal .agents skills, got %+v", agySkills)
	}

	// 3. ClaudeRuntimePluginDirs exposes the synthesized .agents view without shadowed skills.
	pluginDirs, err := svc.ClaudeRuntimePluginDirs(repoDir)
	if err != nil || len(pluginDirs) != 1 {
		t.Fatalf("expected [agentsView], got %v, %v", pluginDirs, err)
	}
	agentsView := pluginDirs[0]
	if _, err := os.Stat(filepath.Join(agentsView, ".claude-plugin", "plugin.json")); err != nil {
		t.Fatalf("missing .claude-plugin/plugin.json in agents view: %v", err)
	}
	if _, err := os.Stat(filepath.Join(agentsView, "skills", "repo-universal", "SKILL.md")); err != nil {
		t.Fatalf("missing repo-universal in agents view: %v", err)
	}
	if _, err := os.Stat(filepath.Join(agentsView, "skills", "user-universal", "SKILL.md")); err != nil {
		t.Fatalf("missing user-universal in agents view: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(agentsView, "skills", "shared-skill")); !os.IsNotExist(err) {
		t.Fatalf("shadowed native Claude skill must not be duplicated into agents view, err=%v", err)
	}

}

func TestListSkillsForEngineWithoutAProjectListsPersonalSkills(t *testing.T) {
	homeDir, repoDir := t.TempDir(), t.TempDir()
	writeSkillMD(t, filepath.Join(homeDir, ".agents", "skills"), "mine", "mine", "Personal skill")
	writeSkillMD(t, filepath.Join(repoDir, ".agents", "skills"), "theirs", "theirs", "Project skill")
	svc, err := New(Options{StateDir: t.TempDir(), KongCLIHomeDir: homeDir})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if _, _, err := svc.AddProject("Repo", repoDir); err != nil {
		t.Fatal(err)
	}
	skills, err := svc.ListSkillsForEngine(context.Background(), "", agentproto.EngineFake, false)
	if err != nil || len(skills) != 1 || skills[0].Name != "mine" {
		t.Fatalf("got %+v, %v", skills, err)
	}
	if _, err := svc.ListSkillsForEngine(context.Background(), "", "", false); !errors.Is(err, ErrProjectNotFound) {
		t.Fatalf("a list for no agent and no project gave %v", err)
	}
}
