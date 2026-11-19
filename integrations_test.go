package main

import (
	"encoding/json"
	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationHooksPreserveUserEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hooks.json")
	original := `{"custom":true,"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"user-command"}]}],"Stop":[{"hooks":[]}]}}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := updateIntegrationHooks(path, true); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(path)
	if strings.Count(string(data), kongIntegrationMarker) != 1 || !strings.Contains(string(data), "user-command") {
		t.Fatal(string(data))
	}
	if err := updateIntegrationHooks(path, false); err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	data, _ = os.ReadFile(path)
	if err := json.Unmarshal(data, &d); err != nil {
		t.Fatal(err)
	}
	if d["custom"] != true || strings.Contains(string(data), kongIntegrationMarker) || !strings.Contains(string(data), "user-command") {
		t.Fatal(string(data))
	}
}
func TestIntegrationRefusesForeignSkill(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "SKILL.md")
	os.WriteFile(path, []byte("user-owned"), 0600)
	target := integrationTarget{SkillDir: dir}
	for _, enable := range []bool{true, false} {
		if err := configureAgentIntegration(target, enable); err == nil {
			t.Fatal("foreign skill overwritten")
		}
	}
	data, _ := os.ReadFile(path)
	if string(data) != "user-owned" {
		t.Fatal("foreign content changed")
	}
}
func TestIntegrationInstallRemove(t *testing.T) {
	root := t.TempDir()
	target := integrationTarget{SkillDir: filepath.Join(root, "skills", "kong"), HookFile: filepath.Join(root, "hooks.json")}
	for range 2 {
		if err := configureAgentIntegration(target, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := configureAgentIntegration(target, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(target.SkillDir, "SKILL.md")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
func TestInvalidHookFileIsNotReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte("invalid"), 0600)
	if err := updateIntegrationHooks(path, true); err == nil {
		t.Fatal("invalid document replaced")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "invalid" {
		t.Fatal("invalid document changed")
	}
}

func TestIntegrationHookPrintsInheritedContext(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", integrationHookCommand())
	cmd.Env = append(os.Environ(), "KONG_SESSION=session-42", "KONG_BLOCK=pane-3", "KONG_ALLOW_SESSION_NAMING=0")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "KONG_SESSION=session-42\nKONG_BLOCK=pane-3\nKONG_ALLOW_SESSION_NAMING=0") {
		t.Fatalf("invalid context: %s", out)
	}
}

func TestIntegrationFailureRestoresEarlierAgentFiles(t *testing.T) {
	home := t.TempDir()
	codex := filepath.Join(home, ".codex")
	t.Setenv("CODEX_HOME", codex)
	if err := os.MkdirAll(codex, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codex, "hooks.json"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	err := syncAgentIntegrations(home, true, func(name string) bool { return name == "claude" || name == "codex" })
	if err == nil {
		t.Fatal("invalid Codex hook file accepted")
	}
	for _, path := range []string{filepath.Join(home, ".claude", "skills", "kong", "SKILL.md"), filepath.Join(home, ".claude", "settings.json"), filepath.Join(home, ".agents", "skills", "kong", "SKILL.md")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("partial installation left at %s", path)
		}
	}
	data, _ := os.ReadFile(filepath.Join(codex, "hooks.json"))
	if string(data) != "invalid" {
		t.Fatal("existing invalid settings changed")
	}
}

func TestUnavailableIntegrationControlsRemainDisabled(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { a.integrationSettings(c, uiColors(false), ui.Hex("#eae6ef")) })
	}, 680, 620)
	tt.Frame()
	for _, label := range []string{"Integrate with available agents", "Let agents name sessions"} {
		info, ok := tt.AccessByRole(ui.RoleSwitch, label)
		if !ok || !info.Disabled || info.Checked {
			t.Fatalf("unavailable control not disabled and off: %s %+v", label, info)
		}
		_ = tt.Click(label)
	}
	if a.prefs.Integrations.Enabled || a.prefs.Integrations.LetAgentsNameSessions {
		t.Fatal("unavailable integration was enabled")
	}
}
