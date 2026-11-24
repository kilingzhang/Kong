//go:build !ios && !android

package main

import (
	"context"
	"os"
	"os/exec"
	"time"
)

const filePreviewGitCommandTime = 3 * time.Second

func runGit(ctx context.Context, root string, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, filePreviewGitCommandTime)
	defer cancel()
	full := append([]string{"-C", root, "--no-pager"}, args...)
	cmd := exec.CommandContext(cctx, "git", full...)
	hideCmdWindow(cmd)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.Output()
	return string(out), err
}
