package settings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestJSONCStripAndLenientUnmarshal(t *testing.T) {
	raw := []byte("\xef\xbb\xbf{\n// comment\n\"url\": \"https://example.com//x\",\n/* block */\n\"arr\": [1, 2,],\n}\n")
	var out struct {
		URL string `json:"url"`
		Arr []int  `json:"arr"`
	}
	if err := UnmarshalLenientJSON(raw, &out); err != nil {
		t.Fatalf("UnmarshalLenientJSON: %v", err)
	}
	if out.URL != "https://example.com//x" || !slices.Equal(out.Arr, []int{1, 2}) {
		t.Fatalf("unexpected decoded value: %+v", out)
	}
}

func TestBuildCleanEnvironmentEntrypointAndStripping(t *testing.T) {
	home := t.TempDir()
	base := []string{
		"HOME=" + home,
		"PATH=/usr/bin",
		"CLAUDECODE=1",
		"CLAUDE_CODE_MODEL_CATALOG=secret",
		"ELECTRON_RUN_AS_NODE=1",
		"ANTHROPIC_API_KEY=leaked",
		"CLAUDE_CONFIG_DIR=" + filepath.Join(home, ".claude"),
	}
	env := BuildCleanEnvironment(EnvOptions{
		BaseEnv: base,
		ConfiguredEnv: map[string]string{
			"ANTHROPIC_BASE_URL": "https://proxy.example.com",
		},
	})
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "CLAUDE_CODE_ENTRYPOINT="+DefaultEntrypoint) {
		t.Fatalf("expected default entrypoint %q, got:\n%s", DefaultEntrypoint, joined)
	}
	if strings.Contains(joined, "CLAUDE_CONFIG_DIR=") {
		t.Fatalf("expected default ~/.claude CLAUDE_CONFIG_DIR omitted, got:\n%s", joined)
	}
	for _, banned := range []string{"CLAUDECODE=", "CLAUDE_CODE_MODEL_CATALOG=", "ELECTRON_RUN_AS_NODE=", "ANTHROPIC_API_KEY="} {
		if strings.Contains(joined, banned) {
			t.Fatalf("expected %s stripped, got:\n%s", banned, joined)
		}
	}
	if !strings.Contains(joined, "ANTHROPIC_BASE_URL=https://proxy.example.com") {
		t.Fatalf("expected configured ANTHROPIC_BASE_URL preserved")
	}

	custom := BuildCleanEnvironment(EnvOptions{
		Entrypoint: "custom-app",
		BaseEnv:    []string{"HOME=" + home},
	})
	if !slices.Contains(custom, "CLAUDE_CODE_ENTRYPOINT=custom-app") {
		t.Fatalf("expected custom entrypoint preserved, got %v", custom)
	}
}

func TestBuildLaunchSpecSettingsAndModelRouting(t *testing.T) {
	proj := t.TempDir()
	spec := BuildLaunchSpec(LaunchParams{
		ExecutablePath: "/usr/local/bin/claude",
		Cwd:            proj,
		Model:          "sonnet",
		CustomModels:   []string{"sonnet"},
		Effort:         "ultracode",
		Ultracode:      true,
		ContextWindow:  "1m",
		RuntimeMode:    RuntimeModeFullAccess,
		Env:            []string{"ENABLE_TOOL_SEARCH=auto:10"},
		LaunchArgs:     `--settings '{"disableAutoMode":false,"env":{"ENABLE_TOOL_SEARCH":"auto:50"}}' --plugin-dir ~/plugins`,
	})
	if spec.RequestedPermissionMode != "bypassPermissions" {
		t.Fatalf("permission mode = %q, want bypassPermissions", spec.RequestedPermissionMode)
	}
	if !slices.Contains(spec.Args, "sonnet[1m]") {
		t.Fatalf("expected --model sonnet[1m] in args: %v", spec.Args)
	}
	idx := slices.Index(spec.Args, "--settings")
	if idx < 0 || idx+1 >= len(spec.Args) {
		t.Fatalf("missing --settings flag: %v", spec.Args)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(spec.Args[idx+1]), &cfg); err != nil {
		t.Fatalf("unmarshal --settings: %v", err)
	}
	if _, exists := cfg["disableAutoMode"]; exists {
		t.Fatalf("expected disableAutoMode:false sanitized away")
	}
	if cfg["effortLevel"] != "xhigh" {
		t.Fatalf("expected effortLevel xhigh, got %v", cfg["effortLevel"])
	}
	envMap, _ := cfg["env"].(map[string]any)
	if envMap["ANTHROPIC_DEFAULT_SONNET_MODEL"] != "sonnet" || envMap["ENABLE_TOOL_SEARCH"] != "true" {
		t.Fatalf("unexpected settings env: %#v", envMap)
	}
	// Verify ~ is NOT expanded for --plugin-dir.
	pIdx := slices.Index(spec.Args, "--plugin-dir")
	if pIdx < 0 || pIdx+1 >= len(spec.Args) || !strings.HasSuffix(spec.Args[pIdx+1], filepath.Join("~", "plugins")) {
		t.Fatalf("expected literal ~ preserved in --plugin-dir, args=%v", spec.Args)
	}
}

func TestResolveBypassAvailabilityAndWorktreeSettings(t *testing.T) {
	tmp := t.TempDir()
	mainRepo := filepath.Join(tmp, "main")
	wtRepo := filepath.Join(tmp, "wt")
	if err := os.MkdirAll(filepath.Join(mainRepo, ".git", "worktrees", "wt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(mainRepo, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wtRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wtRepo, ".git"), []byte("gitdir: "+filepath.Join(mainRepo, ".git", "worktrees", "wt")+"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(mainRepo, ".git", "worktrees", "wt", "commondir"), []byte("../..\n"), 0o644)
	_ = os.WriteFile(filepath.Join(mainRepo, ".claude", "settings.local.json"), []byte(`{"disableAutoMode":"disable"}`), 0o644)

	avail := ResolveBypassAvailability("", wtRepo)
	if !avail.AutoDisabled || avail.AutoSource != LimitSourceProjectSettings {
		t.Fatalf("unexpected worktree bypass availability: %+v", avail)
	}
}
