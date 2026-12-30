//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// A title is a few words, so the request carries no thinking and nothing the
// user set up for their work. Other questions keep both.
func TestTitleRequestIsPlain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a fake POSIX Claude executable")
	}
	for _, key := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR", "CLAUDE_CODE_SAFE_MODE", "MAX_THINKING_TOKENS"} {
		t.Setenv(key, "")
	}
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	drv := NewDriver(Options{Service: svc})
	svc.RegisterDriver(drv)

	seen := t.TempDir()
	fakeBin := filepath.Join(t.TempDir(), "claude")
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then echo '2.1.358 (Claude Code)'; exit 0; fi
printf '%s' "$CLAUDE_CODE_SAFE_MODE" > '` + seen + `/safe'
prev=""
for arg in "$@"; do
  if [ "$prev" = "--settings" ]; then printf '%s' "$arg" > '` + seen + `/settings'; fi
  prev="$arg"
done
echo '{"structured_output":{"title":"Login redirect loop"},"is_error":false}'
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConfigureExternalCLIBinary(context.Background(), agentproto.EngineClaude, agentproto.ProviderBinaryConfig{
		Mode: agentproto.BinaryModeCustom, CustomBinaryPath: fakeBin,
	}); err != nil {
		t.Fatal(err)
	}
	type launched struct {
		safe     string
		Thinking *bool             `json:"alwaysThinkingEnabled"`
		Env      map[string]string `json:"env"`
	}
	read := func() launched {
		t.Helper()
		var got launched
		safe, err := os.ReadFile(filepath.Join(seen, "safe"))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(seen, "settings"))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		got.safe = strings.TrimSpace(string(safe))
		return got
	}

	title, err := drv.GenerateSessionTitle(context.Background(), agentproto.Session{}, "Name this chat")
	if err != nil || title != "Login redirect loop" {
		t.Fatalf("title %q, %v", title, err)
	}
	if got := read(); got.safe != "1" || got.Thinking == nil || *got.Thinking || got.Env["MAX_THINKING_TOKENS"] != "0" {
		t.Fatalf("the title request ran with %+v", got)
	}

	if _, err := drv.GenerateText(context.Background(), agentproto.ProviderTextGenRequest{Prompt: "How is the build?"}); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.safe != "" || got.Thinking != nil || len(got.Env) != 0 {
		t.Fatalf("another question ran with %+v", got)
	}
}
