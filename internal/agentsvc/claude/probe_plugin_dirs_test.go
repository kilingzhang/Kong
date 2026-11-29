//go:build !ios && !android

package claude

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestProbeClaudeCapabilitiesForwardsPluginDirs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake claude script test")
	}
	tmp := t.TempDir()
	argsLog := filepath.Join(tmp, "argv.txt")
	fakeClaude := filepath.Join(tmp, "fake-claude")
	script := `#!/bin/sh
printf '%s\n' "$@" > "` + argsLog + `"
while IFS= read -r line; do
  case "$line" in
    *'"subtype":"initialize"'*)
      req_id=$(printf '%s' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"commands":[{"name":"artideck:artifacts","description":"Create interactive artifacts"}],"models":[{"value":"claude-sonnet-4-6","displayName":"Claude Sonnet 4.6"}]}}}\n' "$req_id"
      exit 0
      ;;
  esac
done
`
	if err := os.WriteFile(fakeClaude, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	pluginView := filepath.Join(tmp, "artideck-artifacts_only")
	if err := os.MkdirAll(pluginView, 0o755); err != nil {
		t.Fatal(err)
	}

	probe, err := probeClaudeCapabilitiesWithOptions(
		context.Background(),
		fakeClaude,
		filepath.Join(tmp, "cfg"),
		tmp,
		[]string{"PATH=" + os.Getenv("PATH")},
		nil,
		[]string{pluginView},
	)
	if err != nil {
		t.Fatalf("probeClaudeCapabilitiesWithOptions: %v", err)
	}
	rawArgs, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read argv log: %v", err)
	}
	if !strings.Contains(string(rawArgs), "--plugin-dir\n"+pluginView) {
		t.Fatalf("expected --plugin-dir %s in claude probe argv, got:\n%s", pluginView, rawArgs)
	}
	if !slices.Contains(probe.SlashCommands, "artideck:artifacts") {
		t.Fatalf("expected artideck:artifacts in probed SlashCommands, got %v", probe.SlashCommands)
	}
}
