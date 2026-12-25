//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	gitActionTimeout         = 45 * time.Second
	gitMsgDiffSampleMaxBytes = 6144
)

// GitCommitMessageGenerator optionally produces a commit message using an available runtime.
type GitCommitMessageGenerator func(ctx context.Context, root, stat, diffSample string) string

func resolveGitWorkspaceDir(raw string) (string, error) {
	home, _ := os.UserHomeDir()
	p := strings.TrimSpace(raw)
	if p == "" || p == "~" {
		if home == "" {
			return "", errors.New("cannot resolve user home directory")
		}
		p = filepath.Clean(home)
	} else if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home == "" {
			return "", errors.New("cannot resolve user home directory")
		}
		p = filepath.Join(home, p[2:])
	}
	if !filepath.IsAbs(p) {
		return "", errors.New("path must be absolute or start with ~")
	}
	if strings.ContainsRune(p, '\x00') {
		return "", errors.New("invalid NUL byte in path")
	}
	p = filepath.Clean(p)
	st, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return filepath.Dir(p), nil
	}
	return p, nil
}

// detectGitDefaultBranch names the branch the remote calls its main one, or
// else main or master, whichever exists.
func detectGitDefaultBranch(ctx context.Context, top string) string {
	out, err := readGit(ctx, top, "for-each-ref", "--format=%(refname) %(symref)",
		"refs/remotes/origin/HEAD", "refs/heads/main", "refs/heads/master", "refs/remotes/origin/main", "refs/remotes/origin/master")
	if err != nil {
		return ""
	}
	found := ""
	for line := range strings.Lines(out) {
		ref, target, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch ref {
		case "refs/remotes/origin/HEAD":
			if name := strings.TrimPrefix(target, "refs/remotes/origin/"); name != "" {
				return name
			}
		case "refs/heads/main", "refs/remotes/origin/main":
			found = "main"
		case "refs/heads/master", "refs/remotes/origin/master":
			if found == "" {
				found = "master"
			}
		}
	}
	return found
}

func detectGitRemote(ctx context.Context, root string) (hasRemote bool, preferredRemote string) {
	out, err := readGit(ctx, root, "remote")
	if err != nil {
		return false, ""
	}
	var remotes []string
	for _, line := range strings.Split(out, "\n") {
		if r := strings.TrimSpace(line); r != "" {
			remotes = append(remotes, r)
		}
	}
	if len(remotes) == 0 {
		return false, ""
	}
	for _, r := range remotes {
		if r == "origin" {
			return true, "origin"
		}
	}
	return true, remotes[0]
}

// GitBranches lists local and remote branches sorted by most recent commit.
func GitBranches(ctx context.Context, workspacePath string) (kongrpc.FSGitBranchesOutput, error) {
	root, _, ok := findGitRepoRoot(ctx, workspacePath)
	if !ok {
		return kongrpc.FSGitBranchesOutput{}, ctx.Err()
	}
	var (
		looks         sync.WaitGroup
		current       string
		defaultBranch string
		wtByBranch    map[string]string
		raw           []byte
		listErr       error
	)
	looks.Go(func() { current, _ = readGit(ctx, root, "branch", "--show-current") })
	looks.Go(func() { defaultBranch = detectGitDefaultBranch(ctx, root) })
	looks.Go(func() { wtByBranch = mapWorktreesByBranch(ctx, root) })
	looks.Go(func() {
		raw, _, listErr = runBoundedGit(ctx, root, "for-each-ref", "--sort=-committerdate",
			"--format=%(refname:short)%09%(HEAD)%09%(upstream:short)%09%(committerdate:unix)%09%(refname)%09%(contents:subject)",
			"refs/heads", "refs/remotes")
	})
	looks.Wait()
	if listErr != nil {
		return kongrpc.FSGitBranchesOutput{IsRepo: true, Root: root, Current: current}, ctx.Err()
	}
	if defaultBranch == "" {
		defaultBranch = current
	}

	var branches []kongrpc.FSGitBranchItem
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 6)
		if len(parts) < 5 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		fullRef := strings.TrimSpace(parts[4])
		if name == "" || strings.HasSuffix(fullRef, "/HEAD") || name == "origin/HEAD" {
			continue
		}
		isRemote := strings.HasPrefix(fullRef, "refs/remotes/")
		isCurr := strings.TrimSpace(parts[1]) == "*" || (!isRemote && name == current)
		ts, _ := strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 64)
		subj := ""
		if len(parts) >= 6 {
			subj = strings.TrimSpace(parts[5])
		}
		wtPath := ""
		isDef := false
		if !isRemote {
			wtPath = wtByBranch[name]
			isDef = defaultBranch != "" && name == defaultBranch
		}
		branches = append(branches, kongrpc.FSGitBranchItem{
			Name:         name,
			Current:      isCurr,
			Remote:       isRemote,
			IsDefault:    isDef,
			WorktreePath: wtPath,
			Upstream:     strings.TrimSpace(parts[2]),
			Subject:      subj,
			UpdatedAt:    ts,
		})
	}
	return kongrpc.FSGitBranchesOutput{
		IsRepo:   true,
		Root:     root,
		Current:  current,
		Branches: branches,
	}, nil
}

func mapWorktreesByBranch(ctx context.Context, root string) map[string]string {
	out := make(map[string]string)
	raw, err := readGit(ctx, root, "worktree", "list", "--porcelain")
	if err != nil {
		return out
	}
	var curPath string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			curPath = ""
			continue
		}
		if strings.HasPrefix(line, "worktree ") {
			curPath = filepath.Clean(strings.TrimSpace(strings.TrimPrefix(line, "worktree ")))
			continue
		}
		if strings.HasPrefix(line, "branch ") && curPath != "" {
			ref := strings.TrimSpace(strings.TrimPrefix(line, "branch "))
			br := strings.TrimPrefix(ref, "refs/heads/")
			if br != "" {
				out[br] = curPath
			}
		}
	}
	return out
}

// checkoutPR checks the checkout it will actually refresh or switch, not the caller's starting directory.
func (s *Server) checkoutPR(ctx context.Context, in kongrpc.FSGitCheckoutPRInput) (kongrpc.FSGitCheckoutPROutput, error) {
	root, _, ok := findGitRepoRoot(ctx, in.Path)
	if !ok {
		return kongrpc.FSGitCheckoutPROutput{}, errors.New("not a git repository")
	}
	prNum, ok := pathfmt.ParsePRReference(in.PRRef)
	if !ok {
		return kongrpc.FSGitCheckoutPROutput{}, fmt.Errorf("invalid pull request reference %q", in.PRRef)
	}
	branch := fmt.Sprintf("pr/%d", prNum)
	remoteRef := fmt.Sprintf("refs/remotes/origin/pr/%d", prNum)
	fetchSpec := fmt.Sprintf("refs/pull/%d/head:%s", prNum, remoteRef)

	// Fetch PR head from origin (works with local bare remotes too).
	if _, stderr, err := runGitWithTimeout(ctx, 25*time.Second, root, "", "fetch", "--force", "origin", fetchSpec); err != nil {
		if _, verifyErr := readGit(ctx, root, "show-ref", "--verify", "--quiet", remoteRef); verifyErr != nil {
			msg := strings.TrimSpace(stderr)
			if msg == "" {
				msg = err.Error()
			}
			return kongrpc.FSGitCheckoutPROutput{}, fmt.Errorf("fetch PR #%d: %s", prNum, msg)
		}
	}

	// Reuse existing worktree if branch is already checked out in one.
	wtByBranch := mapWorktreesByBranch(ctx, root)
	if existingWT := wtByBranch[branch]; existingWT != "" {
		if err := s.assertCheckoutIdle(ctx, existingWT); err != nil {
			return kongrpc.FSGitCheckoutPROutput{}, err
		}
		refreshed, err := safeRefreshWorktreeToRef(ctx, existingWT, branch, remoteRef)
		if err != nil {
			return kongrpc.FSGitCheckoutPROutput{}, err
		}
		return kongrpc.FSGitCheckoutPROutput{
			PRNumber:     prNum,
			Branch:       branch,
			WorktreePath: existingWT,
			Reused:       true,
			Refreshed:    refreshed,
		}, nil
	}

	if !in.CreateWorktree {
		if err := s.assertCheckoutIdle(ctx, root); err != nil {
			return kongrpc.FSGitCheckoutPROutput{}, err
		}
		if _, stderr, err := runGitWithTimeout(ctx, 20*time.Second, root, "", "checkout", "-B", branch, remoteRef); err != nil {
			return kongrpc.FSGitCheckoutPROutput{}, fmt.Errorf("checkout PR #%d: %s", prNum, strings.TrimSpace(stderr))
		}
		return kongrpc.FSGitCheckoutPROutput{
			PRNumber:     prNum,
			Branch:       branch,
			WorktreePath: root,
		}, nil
	}

	if s.agent != nil && s.agent.Worktrees() != nil {
		lease, err := s.agent.Worktrees().Acquire(ctx, agentsvc.WorktreeAcquireOptions{
			ProjectID:         strings.TrimSpace(in.ProjectID),
			ProjectRoot:       root,
			SessionID:         strings.TrimSpace(in.SessionID),
			Origin:            agentproto.WorktreeOriginSession,
			Branch:            branch,
			BaseRef:           remoteRef,
			UseBranchHashPath: true,
		})
		if err != nil {
			return kongrpc.FSGitCheckoutPROutput{}, err
		}
		return kongrpc.FSGitCheckoutPROutput{
			PRNumber:     prNum,
			Branch:       lease.Branch,
			WorktreePath: lease.Path,
		}, nil
	}

	return kongrpc.FSGitCheckoutPROutput{}, errors.New("worktree manager is unavailable")
}

// safeRefreshWorktreeToRef tries fast-forward merge first; if diverged, verifies the worktree
// has no staged/dirty changes, saves a backup ref refs/kong/pre-refresh/<branch>-<ts>, and applies git reset --merge.
func safeRefreshWorktreeToRef(ctx context.Context, wtPath, branch, targetRef string) (bool, error) {
	headBefore, _ := readGit(ctx, wtPath, "rev-parse", "HEAD")
	targetSHA, err := readGit(ctx, wtPath, "rev-parse", targetRef)
	if err != nil {
		return false, err
	}
	if headBefore == targetSHA {
		return false, nil
	}
	if _, _, err := runGitWithTimeout(ctx, 10*time.Second, wtPath, "", "merge", "--ff-only", targetRef); err == nil {
		return true, nil
	}
	// Refuse non-FF reset --merge if the worktree has uncommitted or staged edits so work is never discarded.
	dirty, err := readGit(ctx, wtPath, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return false, fmt.Errorf("cannot tell whether worktree %s has uncommitted changes: %w", wtPath, err)
	}
	if dirty != "" {
		return false, fmt.Errorf("cannot refresh diverged PR worktree %s with uncommitted tracked/staged changes", wtPath)
	}
	backupRef := fmt.Sprintf("refs/kong/pre-refresh/%s-%d", strings.ReplaceAll(branch, "/", "-"), time.Now().Unix())
	_, _, _ = runGitWithTimeout(ctx, 2*time.Second, wtPath, "", "update-ref", backupRef, "HEAD")
	if _, stderr, err := runGitWithTimeout(ctx, 10*time.Second, wtPath, "", "reset", "--merge", targetRef); err != nil {
		return false, fmt.Errorf("cannot safely refresh worktree %s (backup saved at %s): %s", wtPath, backupRef, strings.TrimSpace(stderr))
	}
	return true, nil
}

// GitCheckout switches to an existing branch or creates a new branch in the repository.
func GitCheckout(ctx context.Context, in kongrpc.FSGitCheckoutInput) (kongrpc.FSGitCheckoutOutput, error) {
	root, _, ok := findGitRepoRoot(ctx, in.Path)
	if !ok {
		return kongrpc.FSGitCheckoutOutput{}, errors.New("not a git repository")
	}
	branch := strings.TrimSpace(in.Branch)
	if branch == "" {
		return kongrpc.FSGitCheckoutOutput{}, errors.New("branch name is required")
	}
	targetCheck := branch
	if !in.Create && strings.Contains(branch, "/") {
		// Remote tracking branch checkout maps origin/foo -> foo if checking out local branch.
		if _, err := readGit(ctx, root, "show-ref", "--verify", "--quiet", "refs/remotes/"+branch); err == nil {
			if _, short, ok := strings.Cut(branch, "/"); ok && short != "" {
				targetCheck = short
			}
		}
	}
	if _, stderr, err := runGitWithTimeout(ctx, gitReadTimeout, root, "", "check-ref-format", "--branch", targetCheck); err != nil {
		if stderr != "" {
			return kongrpc.FSGitCheckoutOutput{}, errors.New(stderr)
		}
		return kongrpc.FSGitCheckoutOutput{}, fmt.Errorf("invalid branch name: %s", branch)
	}

	var args []string
	if in.Create {
		args = []string{"checkout", "-b", branch}
		if sp := strings.TrimSpace(in.StartPoint); sp != "" {
			args = append(args, sp)
		}
	} else if targetCheck != branch {
		// Check if local branch already exists; if so, check it out directly.
		if _, err := readGit(ctx, root, "show-ref", "--verify", "--quiet", "refs/heads/"+targetCheck); err == nil {
			args = []string{"checkout", targetCheck}
		} else {
			args = []string{"checkout", "--track", branch}
		}
	} else {
		args = []string{"checkout", branch}
	}

	stdout, stderr, err := runGitWithTimeout(ctx, 20*time.Second, root, "", args...)
	if err != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = strings.TrimSpace(stdout)
		}
		if msg == "" {
			msg = err.Error()
		}
		return kongrpc.FSGitCheckoutOutput{}, errors.New(msg)
	}
	finalBranch, _ := readGit(ctx, root, "branch", "--show-current")
	if finalBranch == "" {
		finalBranch = targetCheck
	}
	outMsg := strings.TrimSpace(stdout)
	if outMsg == "" {
		outMsg = strings.TrimSpace(stderr)
	}
	return kongrpc.FSGitCheckoutOutput{Branch: finalBranch, Output: outMsg}, nil
}

// GitDiff returns unified diff for a workspace or file, optionally against a BaseRef or synthesizing untracked files.
func GitDiff(ctx context.Context, in kongrpc.FSGitDiffInput) (kongrpc.FSGitDiffOutput, error) {
	root, targetPath, ok := findGitRepoRoot(ctx, in.Path)
	if !ok {
		return kongrpc.FSGitDiffOutput{}, ctx.Err()
	}

	relFile := strings.TrimSpace(in.File)
	if relFile == "" && targetPath != root {
		if st, err := os.Stat(in.Path); err == nil && !st.IsDir() {
			relFile = in.Path
		}
	}
	if relFile != "" {
		if filepath.IsAbs(relFile) {
			canonRoot := root
			if r, e := filepath.EvalSymlinks(root); e == nil {
				canonRoot = r
			}
			canonFile := relFile
			if r, e := filepath.EvalSymlinks(relFile); e == nil {
				canonFile = r
			} else if rDir, eDir := filepath.EvalSymlinks(filepath.Dir(relFile)); eDir == nil {
				canonFile = filepath.Join(rDir, filepath.Base(relFile))
			}
			if r, rErr := filepath.Rel(canonRoot, canonFile); rErr == nil && !strings.HasPrefix(r, "..") {
				relFile = r
			}
		}
		relFile = filepath.ToSlash(relFile)
	}

	var (
		looks     sync.WaitGroup
		untracked bool
		diff      []byte
		truncated bool
		err       error
	)
	if relFile != "" && in.IncludeUntracked && !in.Staged {
		looks.Go(func() {
			_, notListed := readGit(ctx, root, "ls-files", "--error-unmatch", "--", relFile)
			untracked = notListed != nil
		})
	}
	looks.Go(func() {
		diff, truncated, err = readGitDiff(ctx, root, in.Staged, strings.TrimSpace(in.BaseRef), relFile)
	})
	looks.Wait()

	out := kongrpc.FSGitDiffOutput{IsRepo: true, Root: root}
	if untracked && ctx.Err() == nil {
		if synth, ok := synthesizeUntrackedUnifiedDiff(root, relFile); ok {
			out.Diff = synth
			return out, nil
		}
	}
	if err != nil {
		return kongrpc.FSGitDiffOutput{}, err
	}
	out.Diff, out.Truncated = string(diff), truncated
	return out, nil
}

// readGitDiff returns the changes of a file, or of all files, since a base.
func readGitDiff(ctx context.Context, root string, staged bool, baseRef, file string) ([]byte, bool, error) {
	diff := func(what ...string) ([]byte, bool, error) {
		args := append([]string{"diff", "--no-color", "--no-ext-diff"}, what...)
		if file != "" {
			args = append(args, "--", file)
		}
		return runBoundedGit(ctx, root, args...)
	}
	switch {
	case staged:
		return diff("--cached")
	case baseRef == "":
		return diff()
	}
	commit := resolveGitBase(ctx, root, baseRef).commit
	if commit == "" {
		commit = "HEAD"
	}
	out, truncated, err := diff(commit)
	if err != nil {
		if _, noCommit := readGit(ctx, root, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); noCommit != nil {
			return diff("--cached")
		}
	}
	return out, truncated, err
}
