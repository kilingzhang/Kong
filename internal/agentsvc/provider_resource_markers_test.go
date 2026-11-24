//go:build darwin && !ios

package agentsvc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/resourcediag"
)

func TestCodexResourceMarkerPreservesZshStartup(t *testing.T) {
	root := t.TempDir()
	userZdotDir := filepath.Join(root, "user's zsh settings")
	if err := os.Mkdir(userZdotDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ZDOTDIR", userZdotDir)
	t.Setenv("SHELL", "/bin/zsh")
	if err := os.WriteFile(filepath.Join(userZdotDir, ".zshenv"), []byte("export ZSH_ENV_READ=once${ZSH_ENV_READ-}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userZdotDir, ".zprofile"), []byte("export ZSH_PROFILE_READ=yes\n"), 0600); err != nil {
		t.Fatal(err)
	}
	markers := resourcediag.NewSessionMarkers(root)
	t.Cleanup(markers.Close)
	s := &Service{resourceMarkers: markers}
	envA, envB := make(map[string]string), make(map[string]string)
	s.addCodexResourceMarker(envA, "A")
	s.addCodexResourceMarker(envB, "B")
	if envA["KONG_ZSH_RESOURCE_MARKER"] == "" || envA["KONG_ZSH_RESOURCE_MARKER"] == envB["KONG_ZSH_RESOURCE_MARKER"] {
		t.Fatal("Codex sessions do not have distinct markers")
	}
	untracked := &Service{}
	if !untracked.toolConfigCurrent("A", "thread", "", nil) || s.toolConfigCurrent("A", "thread", "", envA) {
		t.Fatal("a loaded conversation without recorded marker config can skip reconfiguration")
	}
	cmd := exec.Command("/bin/zsh", "-lc", `printf '%s/%s/%s' "$ZSH_ENV_READ" "$ZSH_PROFILE_READ" "$ZDOTDIR"
[[ -z ${KONG_ZSH_RESOURCE_MARKER+x} ]] || exit 40
/bin/zsh -c '[[ "$ZSH_ENV_READ" == onceonce ]]'`)
	cmd.Env = os.Environ()
	for key, value := range envA {
		cmd.Env = replaceOrSetEnv(cmd.Env, key, value)
	}
	out, err := cmd.CombinedOutput()
	if err != nil || string(out) != "once/yes/"+userZdotDir {
		t.Fatalf("zsh startup = %q, %v", out, err)
	}
}

func TestAntigravityResourceHookPreservesExistingHooks(t *testing.T) {
	raw := []byte(`{"z-first":{"enabled":false},"a-second":{"PostToolUse":[]}}`)
	enabled, changed, err := mergeAntigravityResourceHook(raw, true)
	if err != nil || !changed {
		t.Fatalf("enable resource hook: %v, %v", changed, err)
	}
	text := string(enabled)
	if strings.Index(text, "z-first") >= strings.Index(text, "a-second") || strings.Index(text, "a-second") >= strings.Index(text, antigravityResourceHookKey) {
		t.Fatalf("hook order changed: %s", text)
	}
	if _, changed, err := mergeAntigravityResourceHook(enabled, true); err != nil || changed {
		t.Fatalf("repeated enable: %v, %v", changed, err)
	}
	disabled, changed, err := mergeAntigravityResourceHook(enabled, false)
	if err != nil || !changed || strings.Contains(string(disabled), antigravityResourceHookKey) ||
		!strings.Contains(string(disabled), `"z-first": {"enabled":false}`) {
		t.Fatalf("remove resource hook: %s, %v, %v", disabled, changed, err)
	}
	collision := []byte("{\"" + antigravityResourceHookKey + "\":{\"enabled\":false}}")
	if _, changed, err := mergeAntigravityResourceHook(collision, true); err == nil || changed {
		t.Fatalf("replaced user-owned hook: %v, %v", changed, err)
	}
}
