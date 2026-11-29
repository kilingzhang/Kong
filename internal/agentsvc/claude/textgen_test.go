//go:build !ios && !android

package claude

import (
	"context"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"kong/internal/agentsvc"
)

func TestGenerateTextBranchCommitPRAndRetry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a fake POSIX Claude executable")
	}
	for _, key := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(key, "")
	}

	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	svc.RegisterDriver(NewDriver(Options{Service: svc}))

	cwd := t.TempDir()
	fakeBin := filepath.Join(t.TempDir(), "claude")
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then echo '2.0.60 (Claude Code)'; exit 0; fi
has_nsp=0
schema=""
prev=""
for arg in "$@"; do
  if [ "$arg" = "--no-session-persistence" ]; then has_nsp=1; fi
  if [ "$prev" = "--json-schema" ]; then schema="$arg"; fi
  prev="$arg"
done
if [ "$has_nsp" = "1" ]; then
  echo "error: unknown option '--no-session-persistence'" >&2
  exit 1
fi
case "$schema" in
  *branch_name*)
    echo '{"structured_output":{"branch_name":"feat/claude-textgen"},"is_error":false}'
    ;;
  *subject*)
    echo '{"structured_output":{"subject":"feat(claude): add reusable text generator","body":"Adds branch, commit, and PR generation."},"is_error":false}'
    ;;
  *description*)
    printf '%s\n' '{"structured_output":{"title":"Add reusable Claude text generator","description":"## Summary\n- Supports branch, commit, and PR generation."},"is_error":false}'
    ;;
  *)
    echo '{"result":"Fallback Title","is_error":false}'
    ;;
esac
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConfigureExternalCLIBinary(context.Background(), agentproto.EngineClaude, agentproto.ProviderBinaryConfig{
		Mode:             agentproto.BinaryModeCustom,
		CustomBinaryPath: fakeBin,
	}); err != nil {
		t.Fatal(err)
	}

	branchRes, err := svc.GenerateClaudeText(context.Background(), agentproto.ClaudeTextGenRequest{
		Kind:              agentproto.ClaudeTextGenKindBranch,
		Cwd:               cwd,
		Prompt:            "Add reusable Claude text generator",
		IncludeJSONSchema: true,
	})
	if err != nil || branchRes.BranchName != "feat/claude-textgen" {
		t.Fatalf("GenerateClaudeText(branch): res=%+v err=%v", branchRes, err)
	}

	commitRes, err := svc.GenerateClaudeText(context.Background(), agentproto.ClaudeTextGenRequest{
		Kind:              agentproto.ClaudeTextGenKindCommit,
		Cwd:               cwd,
		Prompt:            "Summarize staged changes",
		AllowGitInspect:   true,
		IncludeJSONSchema: true,
	})
	if err != nil || commitRes.Subject != "feat(claude): add reusable text generator" || !strings.Contains(commitRes.Body, "PR generation") {
		t.Fatalf("GenerateClaudeText(commit): res=%+v err=%v", commitRes, err)
	}

	prRes, err := svc.GenerateClaudeText(context.Background(), agentproto.ClaudeTextGenRequest{
		Kind:              agentproto.ClaudeTextGenKindPR,
		Cwd:               cwd,
		Prompt:            "Draft pull request",
		IncludeJSONSchema: true,
	})
	if err != nil || prRes.Title != "Add reusable Claude text generator" || !strings.Contains(prRes.Description, "## Summary") {
		t.Fatalf("GenerateClaudeText(pr): res=%+v err=%v", prRes, err)
	}
}
