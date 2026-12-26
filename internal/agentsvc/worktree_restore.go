//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/childproc"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var worktreeRestoreLocks sync.Map

func lockWorktreeRestorePath(p string) func() {
	key := normalizeWorktreePathKey(p)
	muIface, _ := worktreeRestoreLocks.LoadOrStore(key, &sync.Mutex{})
	mu := muIface.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func isDisposableBuildResidueDir(name string) bool {
	switch name {
	case "node_modules", ".next", ".turbo", ".cache", ".DS_Store":
		return true
	default:
		return false
	}
}

// WorktreeRestoreResult describes the outcome of RestoreMissingWorktree.
type WorktreeRestoreResult struct {
	Restored     bool   `json:"restored"`
	Path         string `json:"path,omitempty"`
	Branch       string `json:"branch,omitempty"`
	FallbackUsed string `json:"fallback_used,omitempty"` // "" | "local" | "origin" | "default"
}

// RestoreMissingWorktree checks whether sessionID's bound WorktreePath is missing on disk
// (or is an empty non-git leftover directory) and automatically recreates it at the exact
// same path using a 3-step branch fallback: local branch -> origin/<branch> -> default branch.
func (s *Service) RestoreMissingWorktree(ctx context.Context, sessionID string) (WorktreeRestoreResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sess, proj, ok := s.FindSession(sessionID)
	if !ok {
		sess, proj, ok = s.LentSession(sessionID)
	}
	if !ok {
		return WorktreeRestoreResult{}, ErrSessionNotFound
	}
	if sess.ProjectHost != "" {
		// The other computer does it when it lends the folder.
		return WorktreeRestoreResult{}, nil
	}
	res, err := s.restoreWorktree(ctx, sess, proj)
	if err == nil && res.Restored && res.Branch != "" && res.Branch != sess.Branch {
		_, _, _ = s.UpdateSessionWorkspace(sess.ID, agentproto.SessionWorkspacePatch{Branch: &res.Branch})
	}
	return res, err
}

// restoreWorktree is RestoreMissingWorktree for a chat that uses a checkout
// here, wherever it lives. It leaves the chat's record alone.
func (s *Service) restoreWorktree(ctx context.Context, sess agentproto.Session, proj agentproto.Project) (WorktreeRestoreResult, error) {
	wtPath := strings.TrimSpace(sess.WorktreePath)
	if wtPath == "" {
		return WorktreeRestoreResult{}, nil
	}

	unlock := lockWorktreeRestorePath(wtPath)
	defer unlock()

	// Fast path: worktree directory and its .git pointer both exist.
	if st, err := os.Stat(wtPath); err == nil && st.IsDir() {
		if _, gitErr := os.Stat(filepath.Join(wtPath, ".git")); gitErr == nil {
			return WorktreeRestoreResult{Restored: false, Path: wtPath, Branch: sess.Branch}, nil
		}
		// Directory exists without .git: allow clearing empty dirs or disposable build caches
		// (node_modules/.next/.turbo/.cache), while still refusing to wipe real user source files.
		entries, readErr := os.ReadDir(wtPath)
		if readErr != nil {
			return WorktreeRestoreResult{}, readErr
		}
		for _, e := range entries {
			if !isDisposableBuildResidueDir(e.Name()) {
				return WorktreeRestoreResult{}, fmt.Errorf("worktree path %q exists without .git and contains %q", wtPath, e.Name())
			}
		}
		if err := os.RemoveAll(wtPath); err != nil {
			return WorktreeRestoreResult{}, err
		}
	} else if err != nil && !os.IsNotExist(err) {
		return WorktreeRestoreResult{}, err
	}

	repoRoot := strings.TrimSpace(proj.RootPath)
	if repoRoot == "" {
		return WorktreeRestoreResult{}, errors.New("project root path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
		return WorktreeRestoreResult{}, err
	}

	// Prune stale git worktree administrative metadata before recreating at the same path.
	_ = runRestoreGit(ctx, repoRoot, "worktree", "prune")

	branch := strings.TrimSpace(sess.Branch)
	fallback := ""
	var args []string

	switch {
	case branch != "" && gitRefExistsRestore(ctx, repoRoot, "refs/heads/"+branch):
		fallback = "local"
		args = []string{"worktree", "add", wtPath, branch}
	case branch != "" && gitRefExistsRestore(ctx, repoRoot, "refs/remotes/origin/"+branch):
		fallback = "origin"
		args = []string{"worktree", "add", "-b", branch, wtPath, "refs/remotes/origin/" + branch}
	default:
		fallback = "default"
		baseRef := detectDefaultRefRestore(ctx, repoRoot)
		if branch != "" {
			args = []string{"worktree", "add", "-b", branch, wtPath, baseRef}
		} else {
			args = []string{"worktree", "add", "--detach", wtPath, baseRef}
		}
	}

	if err := runRestoreGit(ctx, repoRoot, args...); err != nil {
		return WorktreeRestoreResult{}, fmt.Errorf("restore missing worktree %s: %w", wtPath, err)
	}

	finalBranch := currentGitBranchQuick(ctx, wtPath)
	return WorktreeRestoreResult{
		Restored:     true,
		Path:         wtPath,
		Branch:       finalBranch,
		FallbackUsed: fallback,
	}, nil
}

func runRestoreGit(ctx context.Context, repoRoot string, args ...string) error {
	cmd := childproc.Command(ctx, "git", args...)
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
		}
		return err
	}
	return nil
}

func gitRefExistsRestore(ctx context.Context, repoRoot, fullRef string) bool {
	cmd := childproc.Command(ctx, "git", "show-ref", "--verify", "--quiet", fullRef)
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	return cmd.Run() == nil
}

func detectDefaultRefRestore(ctx context.Context, repoRoot string) string {
	cmd := childproc.Command(ctx, "git", "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD")
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	if out, err := cmd.Output(); err == nil {
		if ref := strings.TrimSpace(string(out)); ref != "" {
			return ref
		}
	}
	for _, cand := range []string{"refs/heads/main", "refs/heads/master", "refs/remotes/origin/main", "refs/remotes/origin/master"} {
		if gitRefExistsRestore(ctx, repoRoot, cand) {
			return cand
		}
	}
	return "HEAD"
}
