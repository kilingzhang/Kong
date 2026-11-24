package usagesvc

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestClaudeCLIUsageProbeOmitsDefaultClaudeConfigDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires unix")
	}
	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	if err := os.MkdirAll(filepath.Join(homeDir, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	envDump := filepath.Join(tmp, "seen_env.txt")
	fakeClaude := filepath.Join(tmp, "claude")
	script := `#!/bin/sh
env | grep '^CLAUDE_CONFIG_DIR=' > "` + envDump + `" || true
while IFS= read -r line; do
  case "$line" in
    *"kong-init-1"*)
      printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"kong-init-1","response":{"account":{"email":"pro@example.com","subscriptionType":"pro","tokenSource":"keychain","apiProvider":"firstParty"}}}}'
      ;;
    *"kong-usage-1"*)
      printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"kong-usage-1","response":{"rate_limits_available":true,"subscription_type":"pro","rate_limits":{"five_hour":{"utilization":18.5,"resets_at":"2026-11-23T06:00:00Z"}}}}}'
      exit 0
      ;;
  esac
done
`
	if err := os.WriteFile(fakeClaude, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{
		StateDir:          filepath.Join(tmp, "state"),
		HostID:            "hostid:claude-default-dir",
		HomeDir:           homeDir,
		ClaudeBinaryPath:  fakeClaude,
		AllowNetworkFetch: true,
		Env: map[string]string{
			"CLAUDE_CONFIG_DIR": "",
		},
		Now: func() time.Time { return time.Date(2026, 11, 23, 2, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}

	usage, sub, email, ok := svc.claudeCLIUsageProbe(context.Background())
	if !ok || usage == nil || sub != "pro" || email != "pro@example.com" {
		t.Fatalf("claudeCLIUsageProbe = (%v, %q, %q, %v), want ok", usage, sub, email, ok)
	}
	dumped, _ := os.ReadFile(envDump)
	if strings.TrimSpace(string(dumped)) != "" {
		t.Fatalf("expected default ~/.claude probe NOT to export CLAUDE_CONFIG_DIR, got %q", strings.TrimSpace(string(dumped)))
	}
}
