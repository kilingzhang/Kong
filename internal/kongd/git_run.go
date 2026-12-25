//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// gitReadTimeout ends a Git command that only reads when nobody else does.
	// A request brings its own budget: a busy computer needs seconds for what
	// an idle one does at once, and an answer cut short shows a project without
	// its changes.
	gitReadTimeout    = 30 * time.Second
	maxGitOutputBytes = 384 << 10 // 384 KiB
)

// gitTurns lets everybody who changes a repository do it one after another:
// Git refuses a commit or a checkout while another one runs.
var gitTurns kongproto.Turns

// takeGitTurn waits for the turn to change the work tree that dir is in.
func takeGitTurn(ctx context.Context, dir string) (pass func(), apiErr *kongproto.APIError) {
	if root, _, ok := resolveGitBranchFast(dir); ok {
		dir = root
	}
	pass, err := gitTurns.Take(ctx, dir)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "Another Git command is still running in this repository.")
	}
	return pass, nil
}

func runGitWithTimeout(ctx context.Context, timeout time.Duration, dir, stdinText string, args ...string) (string, string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd, err := gitCommand(runCtx, dir, args...)
	if err != nil {
		return "", "", err
	}
	if stdinText != "" {
		cmd.Stdin = strings.NewReader(stdinText)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	return stdout.String(), strings.TrimSpace(stderr.String()), err
}

func gitCommand(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return nil, err
	}
	fullArgs := make([]string, 0, len(args)+3)
	fullArgs = append(fullArgs, "--no-optional-locks", "-C", dir)
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(ctx, gitBin, fullArgs...)
	daemonctl.HideCmdWindow(cmd)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	return cmd, nil
}

// readGit returns what a Git command that only reads says, without the line
// break at its end.
func readGit(ctx context.Context, dir string, args ...string) (string, error) {
	out, _, err := runGitWithTimeout(ctx, gitReadTimeout, dir, "", args...)
	return strings.TrimSpace(out), err
}

// runBoundedGit returns the first maxGitOutputBytes a Git command that only
// reads prints, and whether there was more.
func runBoundedGit(ctx context.Context, dir string, args ...string) ([]byte, bool, error) {
	runCtx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	cmd, err := gitCommand(runCtx, dir, args...)
	if err != nil {
		return nil, false, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, maxGitOutputBytes+1))
	truncated := len(data) > maxGitOutputBytes
	if truncated {
		data = data[:maxGitOutputBytes]
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, false, readErr
	}
	if waitErr != nil && !truncated {
		return nil, false, fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), waitErr, strings.TrimSpace(stderr.String()))
	}
	return data, truncated, nil
}

// readGitRecords returns the records a Git command prints with -z. Of an
// output that is too long it leaves out the record that was cut.
func readGitRecords(ctx context.Context, dir string, args ...string) ([]byte, error) {
	data, truncated, err := runBoundedGit(ctx, dir, args...)
	if truncated {
		data = data[:bytes.LastIndexByte(data, 0)+1]
	}
	return data, err
}

// gitRoots remembers what Git calls the top folder of a repository. Asking for
// it costs a process, which on a busy Windows computer takes longer than many
// a question that needs it.
var gitRoots gitRootMemo

const gitRootsKept = 512

type gitRootMemo struct {
	mu    sync.Mutex
	roots map[gitRootKey]string
}

// gitRootKey is the folder that was asked about and the one at or above it
// that holds .git: when that one changes, so may the answer.
type gitRootKey struct{ dir, holder string }

func (m *gitRootMemo) get(key gitRootKey) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	root, ok := m.roots[key]
	return root, ok
}

func (m *gitRootMemo) put(key gitRootKey, root string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.roots == nil || len(m.roots) >= gitRootsKept {
		m.roots = make(map[gitRootKey]string)
	}
	m.roots[key] = root
}

func findGitRepoRoot(ctx context.Context, workspacePath string) (root string, targetPath string, ok bool) {
	clean, err := resolveGitWorkspaceDir(workspacePath)
	if err != nil {
		return "", "", false
	}
	holder, _, held := resolveGitBranchFast(clean)
	key := gitRootKey{clean, holder}
	if held {
		if root, known := gitRoots.get(key); known {
			return root, clean, true
		}
	}
	top, err := readGit(ctx, clean, "rev-parse", "--show-toplevel")
	if err != nil || top == "" {
		return "", "", false
	}
	root = filepath.Clean(top)
	if held {
		gitRoots.put(key, root)
	}
	return root, clean, true
}

// inParallel calls do for every number below count, at most width at a time.
func inParallel(count, width int, do func(i int)) {
	var next atomic.Int64
	var workers sync.WaitGroup
	for range min(width, count) {
		workers.Go(func() {
			for i := int(next.Add(1)) - 1; i < count; i = int(next.Add(1)) - 1 {
				do(i)
			}
		})
	}
	workers.Wait()
}
