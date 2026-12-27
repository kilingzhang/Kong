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

// Claude Code reads token-count env values such as "400k" or "1M" (T3 Code #51299). The
// suffix applies to CLAUDE_CODE_AUTO_COMPACT_WINDOW only, not to the autoCompactWindow key.
func TestResolveSettingsAutoCompactWindowReadsKMEnvSuffix(t *testing.T) {
	type testCase struct {
		name         string
		userSettings string
		env          []string
		launch       map[string]any
		want         int64
	}
	plainWindow := `{"autoCompactWindow":300000}`
	for _, tc := range []testCase{
		{name: "process env k suffix", env: []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW=400k"}, want: 400_000},
		{name: "process env upper-case m suffix with padding", env: []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW= 1M "}, want: 1_000_000},
		{
			name:         "settings-file env k suffix",
			userSettings: `{"env":{"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"400k"}}`,
			want:         400_000,
		},
		{
			name:   "launch settings env k suffix",
			launch: map[string]any{"env": map[string]any{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "400k"}},
			want:   400_000,
		},
		{name: "plain integer", env: []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW=300000"}, want: 300_000},
		{name: "invalid env value keeps the settings-file window", userSettings: plainWindow, env: []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW=abc"}, want: 300_000},
		{name: "autoCompactWindow key takes no suffix", userSettings: `{"autoCompactWindow":"400k"}`, want: 0},
		{name: "zero is ignored", env: []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW=0k"}, want: 0},
		{name: "overflow is ignored", env: []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW=9223372036854775807k"}, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configDir := t.TempDir()
			cwd := t.TempDir()
			if tc.userSettings != "" {
				if err := os.WriteFile(filepath.Join(configDir, "settings.json"), []byte(tc.userSettings), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			var launch []map[string]any
			if tc.launch != nil {
				launch = append(launch, tc.launch)
			}
			if got := ResolveSettingsAutoCompactWindow(configDir, cwd, "", tc.env, launch...); got != tc.want {
				t.Fatalf("window = %d, want %d", got, tc.want)
			}
		})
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

// A system prompt takes the place of the CLI's own. Without one the CLI keeps
// it, and what is added comes on top either way.
func TestBuildLaunchSpecSystemPrompt(t *testing.T) {
	args := BuildLaunchSpec(LaunchParams{ExecutablePath: "claude", SystemPrompt: "You are Rex.", LaunchArgs: `--append-system-prompt "Be brief."`}).Args
	for flag, want := range map[string]string{"--system-prompt": "You are Rex.", "--append-system-prompt": "Be brief."} {
		if i := slices.Index(args, flag); i < 0 || i+1 >= len(args) || args[i+1] != want {
			t.Fatalf("%s is not %q in %v", flag, want, args)
		}
	}
	if args := BuildLaunchSpec(LaunchParams{ExecutablePath: "claude"}).Args; slices.Contains(args, "--system-prompt") {
		t.Fatalf("a system prompt nobody gave in %v", args)
	}
}

// A session that only talks starts the CLI without its own tools.
func TestBuildLaunchSpecNoBuiltinTools(t *testing.T) {
	args := BuildLaunchSpec(LaunchParams{ExecutablePath: "claude", NoBuiltinTools: true, AllowedTools: []string{"mcp__kong__say"}}).Args
	i := slices.Index(args, "--tools")
	if i < 0 || i+1 >= len(args) || args[i+1] != "" {
		t.Fatalf("args = %q, want --tools with an empty list", args)
	}
	if !slices.Contains(args, "--allowedTools") {
		t.Fatalf("args = %q, want Kong's tools still allowed", args)
	}
	if args := BuildLaunchSpec(LaunchParams{ExecutablePath: "claude"}).Args; slices.Contains(args, "--tools") {
		t.Fatalf("args = %q, want the CLI's own tools by default", args)
	}
}
