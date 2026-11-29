//go:build !ios && !android

package claude

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kilingzhang/claude-sdk-go/settings"
)

func TestBuildEnvOmitsDefaultClaudeConfigDirForMacOSKeychainParity(t *testing.T) {
	home := "/Users/dev"
	base := []string{"HOME=" + home, "PATH=/usr/bin"}

	envDefault := settings.BuildCleanEnvironment(settings.EnvOptions{
		Entrypoint: ClaudeEntrypointValue,
		BaseEnv:    base,
		ConfigDir:  filepath.Join(home, ".claude"),
	})
	for _, kv := range envDefault {
		if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			t.Fatalf("expected default ~/.claude not to export CLAUDE_CONFIG_DIR, got %q", kv)
		}
	}
	if !slices.Contains(envDefault, "CLAUDE_CODE_ENTRYPOINT=kong") {
		t.Fatalf("expected CLAUDE_CODE_ENTRYPOINT=kong, got %v", envDefault)
	}

	customDir := "/Users/dev/.claude-work"
	envCustom := settings.BuildCleanEnvironment(settings.EnvOptions{
		Entrypoint: ClaudeEntrypointValue,
		BaseEnv:    base,
		ConfigDir:  customDir,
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
