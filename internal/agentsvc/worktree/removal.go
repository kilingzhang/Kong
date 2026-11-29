//go:build !ios && !android

package worktree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// annexedAdminDir detects git-annex worktrees where `.git` was replaced with a symlink
// to the linked worktree admin directory so relative `.git/annex` symlinks resolve.
func annexedAdminDir(worktreePath string) (string, bool) {
	gitPath := filepath.Join(worktreePath, ".git")
	fi, err := os.Lstat(gitPath)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return "", false
	}
	target, err := os.Readlink(gitPath)
	if err != nil {
		return "", false
	}
	adminDir := target
	if !filepath.IsAbs(adminDir) {
		adminDir = filepath.Join(worktreePath, adminDir)
	}
	adminDir = filepath.Clean(adminDir)
	gitdirRaw, err := os.ReadFile(filepath.Join(adminDir, "gitdir"))
	if err != nil {
		return "", false
	}
	backTarget := strings.TrimSpace(string(gitdirRaw))
	if backTarget == "" {
		return "", false
	}
	if !filepath.IsAbs(backTarget) {
		backTarget = filepath.Join(adminDir, backTarget)
	}
	pointsBack := filepath.Dir(filepath.Clean(backTarget))
	if canonicalPath(pointsBack) == canonicalPath(worktreePath) {
		return adminDir, true
	}
	return "", false
}

// IsLinkedWorktree reports whether worktreePath has a linked worktree `.git` file
// (or a git-annex symlink to its worktree admin directory).
func IsLinkedWorktree(worktreePath string) bool {
	gitPath := filepath.Join(worktreePath, ".git")
	if fi, err := os.Lstat(gitPath); err == nil && fi.Mode().IsRegular() {
		return true
	}
	_, ok := annexedAdminDir(worktreePath)
	return ok
}

// RemoveLinkedWorktree safely removes a linked Git worktree.
//   - Always forces `-c status.showUntrackedFiles=normal` so untracked files are never silently dropped when force=false.
//   - Handles git-annex symlink `.git` files and restores the symlink if removal is refused.
//   - On Windows, mirrors Git's lock/submodule/cleanliness checks and deletes via os.RemoveAll
//     to unlink NTFS junctions safely before dropping Git worktree metadata.
func RemoveLinkedWorktree(ctx context.Context, repoDir, worktreePath string, force bool, runCmd CommandRunner) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if runCmd == nil {
		runCmd = defaultRunCommand
	}
	gitFile := filepath.Join(worktreePath, ".git")

	if adminDir, ok := annexedAdminDir(worktreePath); ok {
		origLinkTarget, linkErr := os.Readlink(gitFile)
		if linkErr != nil || strings.TrimSpace(origLinkTarget) == "" {
			origLinkTarget = adminDir
		}
		gitFileContent := fmt.Sprintf("gitdir: %s\n", adminDir)
		defer func() {
			if _, statErr := os.Stat(worktreePath); statErr == nil {
				_ = os.Remove(gitFile)
				if symErr := os.Symlink(origLinkTarget, gitFile); symErr != nil {
					_ = os.WriteFile(gitFile, []byte(gitFileContent), 0o644)
				}
			}
		}()
		if err := os.Remove(gitFile); err != nil {
			return fmt.Errorf("failed to replace annexed %q: %w", gitFile, err)
		}
		if err := os.WriteFile(gitFile, []byte(gitFileContent), 0o644); err != nil {
			return fmt.Errorf("failed to write temporary gitfile %q: %w", gitFile, err)
		}
	}

	fi, statErr := os.Lstat(gitFile)
	isRegularGitFile := statErr == nil && fi.Mode().IsRegular()
	if runtime.GOOS != "windows" || !isRegularGitFile {
		args := []string{"-c", "status.showUntrackedFiles=normal", "worktree", "remove"}
		if force {
			args = append(args, "--force")
		}
		args = append(args, "--", worktreePath)
		_, err := runCmd(ctx, repoDir, "git", args...)
		return err
	}

	// Windows-safe linked worktree removal (avoids Git following NTFS junctions like pnpm node_modules).
	adminOut, err := runCmd(ctx, worktreePath, "git", "rev-parse", "--absolute-git-dir")
	if err != nil {
		return fmt.Errorf("fatal: %q is not a working tree", worktreePath)
	}
	adminDir := strings.TrimSpace(string(adminOut))
	if !filepath.IsAbs(adminDir) {
		adminDir = filepath.Join(worktreePath, adminDir)
	}
	adminDir = filepath.Clean(adminDir)

	commonOut, err := runCmd(ctx, repoDir, "git", "rev-parse", "--git-common-dir")
	if err != nil {
		return err
	}
	commonDir := strings.TrimSpace(string(commonOut))
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(repoDir, commonDir)
	}
	commonDir = filepath.Clean(commonDir)

	gitdirRaw, err := os.ReadFile(filepath.Join(adminDir, "gitdir"))
	if err != nil {
		return fmt.Errorf("fatal: %q is not a working tree", worktreePath)
	}
	backPath := strings.TrimSpace(string(gitdirRaw))
	if !filepath.IsAbs(backPath) {
		backPath = filepath.Join(adminDir, backPath)
	}
	if !strings.EqualFold(canonicalPath(backPath), canonicalPath(gitFile)) ||
		!strings.EqualFold(canonicalPath(filepath.Dir(adminDir)), canonicalPath(filepath.Join(commonDir, "worktrees"))) {
		return fmt.Errorf("fatal: %q is not a working tree", worktreePath)
	}

	lockFile := filepath.Join(adminDir, "locked")
	if _, lErr := os.Stat(lockFile); lErr == nil {
		reasonBytes, _ := os.ReadFile(lockFile)
		reason := strings.TrimSpace(string(reasonBytes))
		if reason == "" {
			return fmt.Errorf("fatal: cannot remove a locked working tree")
		}
		return fmt.Errorf("fatal: cannot remove a locked working tree, lock reason: %s", reason)
	}

	if !force {
		if _, mErr := os.Stat(filepath.Join(adminDir, "modules")); mErr == nil {
			return fmt.Errorf("fatal: working trees containing submodules cannot be removed without --force")
		}
		boundEnv := map[string]string{
			"GIT_DIR":       gitFile,
			"GIT_WORK_TREE": worktreePath,
		}
		stOut, stErr := runGitWithEnv(ctx, worktreePath, boundEnv, nil,
			"-c", "status.showUntrackedFiles=normal",
			"status", "--porcelain", "--ignore-submodules=none",
		)
		if stErr != nil {
			return stErr
		}
		if len(stOut) > 0 {
			return fmt.Errorf("fatal: %q contains modified or untracked files, use --force to delete it", worktreePath)
		}
	}

	gitFileContents, err := os.ReadFile(gitFile)
	if err != nil {
		return fmt.Errorf("fatal: %q is not a working tree", worktreePath)
	}
	if err := os.RemoveAll(worktreePath); err != nil {
		_ = os.WriteFile(gitFile, gitFileContents, 0o644)
		return fmt.Errorf("fatal: failed to delete %q: %w", worktreePath, err)
	}
	_, err = runCmd(ctx, repoDir, "git", "worktree", "remove", "--force", "--force", "--", worktreePath)
	return err
}
