//go:build !ios && !android

package claude

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildEnvOmitsDefaultClaudeConfigDirForMacOSKeychainParity(t *testing.T) {
	home := "/Users/dev"
	base := []string{"HOME=" + home, "PATH=/usr/bin"}

	envDefault := BuildCleanEnvironment(EnvOptions{
		BaseEnv:   base,
		ConfigDir: filepath.Join(home, ".claude"),
	})
	for _, kv := range envDefault {
		if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			t.Fatalf("expected default ~/.claude not to export CLAUDE_CONFIG_DIR, got %q", kv)
		}
	}

	customDir := "/Users/dev/.claude-work"
	envCustom := BuildCleanEnvironment(EnvOptions{
		BaseEnv:   base,
		ConfigDir: customDir,
	})
	found := ""
	for _, kv := range envCustom {
		if v, ok := strings.CutPrefix(kv, "CLAUDE_CONFIG_DIR="); ok {
			found = v
		}
	}
	if found != customDir {
		t.Fatalf("expected custom CLAUDE_CONFIG_DIR=%q, got %q", customDir, found)
	}
}
