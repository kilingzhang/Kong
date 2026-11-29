package usagesvc

import (
	"context"
	"kong/internal/kongproto"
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

func TestProbeClaudeLimitsSkipsNonOfficialChannelsAndUnsupportedCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires unix")
	}

	t.Run("settings.json custom base URL and auth token skips CLI and HTTP completely", func(t *testing.T) {
		tmp := t.TempDir()
		homeDir := filepath.Join(tmp, "home")
		cfgDir := filepath.Join(homeDir, ".claude")
		if err := os.MkdirAll(cfgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(homeDir, ".claude.json"), []byte(`{"oauthAccount":{"emailAddress":"stale@example.com","organizationUuid":"org-1"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte(`{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:3425","ANTHROPIC_AUTH_TOKEN":"magpie"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cliMarker := filepath.Join(tmp, "cli_invoked.txt")
		fakeClaude := filepath.Join(tmp, "claude")
		if err := os.WriteFile(fakeClaude, []byte("#!/bin/sh\ntouch \""+cliMarker+"\"\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		svc, err := New(Options{
			StateDir:          filepath.Join(tmp, "state"),
			HostID:            "hostid:claude-proxy",
			HomeDir:           homeDir,
			ClaudeBinaryPath:  fakeClaude,
			AllowNetworkFetch: true,
			Env: map[string]string{
				"CLAUDE_CONFIG_DIR": cfgDir,
			},
		})
		if err != nil {
			t.Fatal(err)
		}

		// Seed stale cached limits to verify switching to a non-official channel clears them too.
		svc.mu.Lock()
		svc.quotas.claudeLimitsAt = time.Now()
		svc.quotas.claudeLastLimits = []kongproto.ProviderAccountLimits{{
			Driver:            kongproto.ProviderClaude,
			AccountKey:        "stale@example.com",
			UnavailableReason: "probeFailed",
			Message:           "Claude CLI usage probe failed",
		}}
		svc.mu.Unlock()

		if got := svc.probeClaudeLimits(context.Background(), false); len(got) != 0 {
			t.Fatalf("expected non-official proxy channel to return nil and clear cache, got %+v", got)
		}
		if _, err := os.Stat(cliMarker); !os.IsNotExist(err) {
			t.Fatalf("expected non-official channel not to invoke claude CLI")
		}
	})

	t.Run("bedrock env skips probing", func(t *testing.T) {
		tmp := t.TempDir()
		homeDir := filepath.Join(tmp, "home")
		_ = os.MkdirAll(filepath.Join(homeDir, ".claude"), 0o700)
		_ = os.WriteFile(filepath.Join(homeDir, ".claude.json"), []byte(`{"oauthAccount":{"emailAddress":"stale@example.com"}}`), 0o600)
		cliMarker := filepath.Join(tmp, "cli_invoked.txt")
		fakeClaude := filepath.Join(tmp, "claude")
		_ = os.WriteFile(fakeClaude, []byte("#!/bin/sh\ntouch \""+cliMarker+"\"\nexit 1\n"), 0o755)

		svc, err := New(Options{
			StateDir:          filepath.Join(tmp, "state"),
			HostID:            "hostid:claude-bedrock",
			HomeDir:           homeDir,
			ClaudeBinaryPath:  fakeClaude,
			AllowNetworkFetch: true,
			Env: map[string]string{
				"CLAUDE_CODE_USE_BEDROCK": "1",
				"CLAUDE_CODE_OAUTH_TOKEN": "tok-should-not-use",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := svc.probeClaudeLimits(context.Background(), true); len(got) != 0 {
			t.Fatalf("expected bedrock channel to skip probing, got %+v", got)
		}
		if _, err := os.Stat(cliMarker); !os.IsNotExist(err) {
			t.Fatalf("expected bedrock channel not to invoke claude CLI")
		}
	})

	t.Run("CLI reporting rate_limits_available=false or ANTHROPIC_AUTH_TOKEN is unsupported, not probeFailed", func(t *testing.T) {
		tmp := t.TempDir()
		homeDir := filepath.Join(tmp, "home")
		_ = os.MkdirAll(filepath.Join(homeDir, ".claude"), 0o700)
		_ = os.WriteFile(filepath.Join(homeDir, ".claude.json"), []byte(`{"oauthAccount":{"emailAddress":"stale@example.com"}}`), 0o600)
		fakeClaude := filepath.Join(tmp, "claude")
		script := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *"kong-init-1"*)
      printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"kong-init-1","response":{"account":{"tokenSource":"ANTHROPIC_AUTH_TOKEN","apiProvider":"firstParty"}}}}'
      ;;
    *"kong-usage-1"*)
      printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"kong-usage-1","response":{"rate_limits_available":false,"rate_limits":null}}}'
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
			HostID:            "hostid:claude-unsupported",
			HomeDir:           homeDir,
			ClaudeBinaryPath:  fakeClaude,
			AllowNetworkFetch: true,
			Env:               map[string]string{},
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := svc.probeClaudeLimits(context.Background(), true); len(got) != 0 {
			t.Fatalf("expected unsupported CLI probe to return nil (not probeFailed), got %+v", got)
		}
	})
}
