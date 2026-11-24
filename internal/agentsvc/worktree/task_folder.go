//go:build !ios && !android

package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	taskFolderMaxConcurrency = 4
	taskFolderLayoutTimeout  = 10 * time.Minute
)

// TaskFolderPlanOptions configures multi-repo task folder path planning.
type TaskFolderPlanOptions struct {
	WorktreesDir string
	ProjectName  string
	ProjectRoot  string
	Branch       string
	Repositories []string
}

// TaskFolderRepoPlan maps one source Git repository to its mirrored target worktree path.
type TaskFolderRepoPlan struct {
	SourceRepo     string `json:"source_repo"`
	RelativePath   string `json:"relative_path"`
	TargetWorktree string `json:"target_worktree"`
}

// TaskFolderPlan describes the mirrored layout for a multi-repo worktree task folder.
type TaskFolderPlan struct {
	AnchorRoot     string               `json:"anchor_root"`
	TaskFolderRoot string               `json:"task_folder_root"`
	ProjectPath    string               `json:"project_path"`
	Repositories   []TaskFolderRepoPlan `json:"repositories"`
}

// TaskFolderCreateOptions configures creating all worktrees inside a task folder.
type TaskFolderCreateOptions struct {
	Plan          TaskFolderPlan
	Branch        string
	BaseRef       string
	LayoutCommand string
}

// TaskFolderResult summarizes a created multi-repo task folder.
type TaskFolderResult struct {
	TaskFolderRoot string               `json:"task_folder_root"`
	ProjectPath    string               `json:"project_path"`
	Branch         string               `json:"branch"`
	Worktrees      []TaskFolderRepoPlan `json:"worktrees"`
}

// TaskFolderRepoStatus describes one discovered linked worktree inside a task folder.
type TaskFolderRepoStatus struct {
	Path   string `json:"path"`
	Branch string `json:"branch"`
}

// TaskFolderManager orchestrates multi-repository mirrored worktree task folders.
type TaskFolderManager struct{}

// NewTaskFolderManager constructs a TaskFolderManager.
func NewTaskFolderManager() *TaskFolderManager {
	return &TaskFolderManager{}
}

// DiscoverNonSubmoduleRepos walks projectRoot to find nested Git repositories while
// excluding Git submodules (whose .git file points inside .git/modules/).
func DiscoverNonSubmoduleRepos(projectRoot string) ([]string, error) {
	root := filepath.Clean(strings.TrimSpace(projectRoot))
	if root == "" {
		return nil, errors.New("project root is required")
	}
	var repos []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		base := d.Name()
		if p != root && (base == ".git" || base == "node_modules" || base == "vendor" || base == ".next" || base == "dist" || base == "build" || strings.HasPrefix(base, ".")) {
			return filepath.SkipDir
		}
		gitMarker := filepath.Join(p, ".git")
		info, stErr := os.Stat(gitMarker)
		if stErr == nil {
			if info.IsDir() {
				repos = append(repos, p)
				if p != root {
					return filepath.SkipDir
				}
				return nil
			}
			// .git is a file: exclude Git submodules (gitdir pointing inside .git/modules/).
			raw, rErr := os.ReadFile(gitMarker)
			if rErr == nil {
				line := strings.TrimSpace(string(raw))
				if strings.HasPrefix(line, "gitdir:") {
					target := filepath.ToSlash(strings.TrimSpace(strings.TrimPrefix(line, "gitdir:")))
					if strings.Contains(target, "/.git/modules/") || strings.HasPrefix(target, ".git/modules/") {
						return filepath.SkipDir
					}
					repos = append(repos, p)
					if p != root {
						return filepath.SkipDir
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(repos)
	return repos, nil
}

// Plan computes the common ancestor AnchorRoot across ProjectRoot + Repositories and
// allocates a deterministic TaskFolderRoot mirroring each repository's relative path.
func (m *TaskFolderManager) Plan(opts TaskFolderPlanOptions) (TaskFolderPlan, error) {
	if strings.TrimSpace(opts.ProjectRoot) == "" {
		return TaskFolderPlan{}, errors.New("project root is required")
	}
	if len(opts.Repositories) == 0 {
		return TaskFolderPlan{}, errors.New("at least one repository is required")
	}
	projectRoot := filepath.Clean(opts.ProjectRoot)
	cleanRepos := make([]string, 0, len(opts.Repositories))
	seen := make(map[string]bool, len(opts.Repositories))
	for _, r := range opts.Repositories {
		c := filepath.Clean(strings.TrimSpace(r))
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		cleanRepos = append(cleanRepos, c)
	}
	sort.Strings(cleanRepos)

	allPaths := append([]string{projectRoot}, cleanRepos...)
	anchor := commonAncestorDir(allPaths)
	if anchor == "" {
		return TaskFolderPlan{}, errors.New("cannot compute common ancestor across repositories")
	}

	branch := strings.TrimSpace(opts.Branch)
	if branch == "" {
		branch = "worktree"
	}
	taskFolderRoot, err := AllocateWorktreePath(opts.WorktreesDir, projectRoot, anchor, branch)
	if err != nil {
		return TaskFolderPlan{}, err
	}

	projRel, err := filepath.Rel(anchor, projectRoot)
	if err != nil {
		return TaskFolderPlan{}, err
	}
	projectPath := taskFolderRoot
	if projRel != "." && projRel != "" {
		projectPath = filepath.Join(taskFolderRoot, projRel)
	}

	repoPlans := make([]TaskFolderRepoPlan, 0, len(cleanRepos))
	for _, r := range cleanRepos {
		rel, err := filepath.Rel(anchor, r)
		if err != nil {
			return TaskFolderPlan{}, err
		}
		target := taskFolderRoot
		if rel != "." && rel != "" {
			target = filepath.Join(taskFolderRoot, rel)
		}
		repoPlans = append(repoPlans, TaskFolderRepoPlan{
			SourceRepo:     r,
			RelativePath:   rel,
			TargetWorktree: target,
		})
	}

	return TaskFolderPlan{
		AnchorRoot:     anchor,
		TaskFolderRoot: taskFolderRoot,
		ProjectPath:    projectPath,
		Repositories:   repoPlans,
	}, nil
}

// Create materializes all worktrees in opts.Plan, either via a custom LayoutCommand
// (with KONG_WORKTREE_* env vars, 10m timeout, and strict linked-worktree adoption validation)
// or via concurrent git worktree creation (max concurrency 4) with rollback on failure.
func (m *TaskFolderManager) Create(ctx context.Context, opts TaskFolderCreateOptions) (TaskFolderResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	plan := opts.Plan
	branch := strings.TrimSpace(opts.Branch)
	if branch == "" {
		return TaskFolderResult{}, errors.New("branch is required")
	}
	baseRef := strings.TrimSpace(opts.BaseRef)
	if baseRef == "" {
		baseRef = "HEAD"
	}

	if cmdText := strings.TrimSpace(opts.LayoutCommand); cmdText != "" {
		return m.createWithCustomLayout(ctx, plan, branch, baseRef, cmdText)
	}

	if err := os.MkdirAll(plan.ProjectPath, 0o755); err != nil {
		return TaskFolderResult{}, err
	}

	sem := make(chan struct{}, taskFolderMaxConcurrency)
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		created  []TaskFolderRepoPlan
		firstErr error
	)

	for _, rp := range plan.Repositories {
		repoPlan := rp
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			mu.Lock()
			failed := firstErr != nil
			mu.Unlock()
			if failed {
				return
			}
			if err := createSingleTaskWorktree(ctx, repoPlan.SourceRepo, repoPlan.TargetWorktree, branch, baseRef); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			mu.Lock()
			created = append(created, repoPlan)
			mu.Unlock()
		}()
	}
	wg.Wait()

	if firstErr != nil {
		for _, c := range created {
			_ = RemoveLinkedWorktree(context.Background(), c.SourceRepo, c.TargetWorktree, true, nil)
		}
		_ = os.RemoveAll(plan.TaskFolderRoot)
		return TaskFolderResult{}, firstErr
	}

	return TaskFolderResult{
		TaskFolderRoot: plan.TaskFolderRoot,
		ProjectPath:    plan.ProjectPath,
		Branch:         branch,
		Worktrees:      plan.Repositories,
	}, nil
}

func (m *TaskFolderManager) createWithCustomLayout(ctx context.Context, plan TaskFolderPlan, branch, baseRef, cmdText string) (TaskFolderResult, error) {
	runCtx, cancel := context.WithTimeout(ctx, taskFolderLayoutTimeout)
	defer cancel()

	repoList := make([]string, 0, len(plan.Repositories))
	for _, r := range plan.Repositories {
		repoList = append(repoList, r.SourceRepo)
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(runCtx, "cmd", "/C", cmdText)
	} else {
		cmd = exec.CommandContext(runCtx, "/bin/sh", "-c", cmdText)
	}
	cmd.Dir = plan.AnchorRoot
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"KONG_WORKTREE_ROOT="+plan.TaskFolderRoot,
		"KONG_WORKTREE_PROJECT_PATH="+plan.ProjectPath,
		"KONG_WORKTREE_BRANCH="+branch,
		"KONG_WORKTREE_BASE="+baseRef,
		"KONG_WORKTREE_REPOSITORIES="+strings.Join(repoList, "\n"),
	)
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf
	if err := cmd.Run(); err != nil {
		_ = m.Remove(context.Background(), plan.TaskFolderRoot, true)
		return TaskFolderResult{}, fmt.Errorf("custom worktree layout command failed: %w\n%s", err, strings.TrimSpace(outBuf.String()))
	}

	// Adoption validation: every planned repository target MUST be a real linked Git worktree
	// belonging to its corresponding SourceRepo and checked out on the requested branch.
	for _, rp := range plan.Repositories {
		if !IsLinkedWorktree(rp.TargetWorktree) {
			_ = m.Remove(context.Background(), plan.TaskFolderRoot, true)
			return TaskFolderResult{}, fmt.Errorf("custom layout adoption check failed: %s is not a linked git worktree", rp.TargetWorktree)
		}
		srcCommon := resolveGitCommonDir(ctx, rp.SourceRepo)
		wtCommon := resolveGitCommonDir(ctx, rp.TargetWorktree)
		if srcCommon == "" || wtCommon == "" || srcCommon != wtCommon {
			_ = m.Remove(context.Background(), plan.TaskFolderRoot, true)
			return TaskFolderResult{}, fmt.Errorf("custom layout adoption check failed: %s does not belong to %s", rp.TargetWorktree, rp.SourceRepo)
		}
		if wtBr := readWorktreeHeadBranch(rp.TargetWorktree); wtBr != branch {
			_ = m.Remove(context.Background(), plan.TaskFolderRoot, true)
			return TaskFolderResult{}, fmt.Errorf("custom layout adoption check failed: %s is on branch %q, want %q", rp.TargetWorktree, wtBr, branch)
		}
	}

	return TaskFolderResult{
		TaskFolderRoot: plan.TaskFolderRoot,
		ProjectPath:    plan.ProjectPath,
		Branch:         branch,
		Worktrees:      plan.Repositories,
	}, nil
}

// AddRepository mirrors an additional Git repository into an existing task folder.
func (m *TaskFolderManager) AddRepository(ctx context.Context, taskFolderRoot, anchorRoot, sourceRepo, branch, baseRef string) (TaskFolderRepoPlan, error) {
	rel, err := filepath.Rel(filepath.Clean(anchorRoot), filepath.Clean(sourceRepo))
	if err != nil {
		return TaskFolderRepoPlan{}, err
	}
	if strings.HasPrefix(rel, "..") {
		return TaskFolderRepoPlan{}, fmt.Errorf("repository %s is outside anchor root %s", sourceRepo, anchorRoot)
	}
	target := filepath.Join(filepath.Clean(taskFolderRoot), rel)
	if err := createSingleTaskWorktree(ctx, sourceRepo, target, branch, baseRef); err != nil {
		return TaskFolderRepoPlan{}, err
	}
	return TaskFolderRepoPlan{
		SourceRepo:     filepath.Clean(sourceRepo),
		RelativePath:   rel,
		TargetWorktree: target,
	}, nil
}

// Find discovers all linked Git worktrees inside taskFolderRoot along with their current branches.
func (m *TaskFolderManager) Find(taskFolderRoot string) ([]TaskFolderRepoStatus, error) {
	root := filepath.Clean(strings.TrimSpace(taskFolderRoot))
	if root == "" {
		return nil, nil
	}
	var out []TaskFolderRepoStatus
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if p != root && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if IsLinkedWorktree(p) {
			br := readWorktreeHeadBranch(p)
			out = append(out, TaskFolderRepoStatus{Path: p, Branch: br})
			if p != root {
				return filepath.SkipDir
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// RenameBranch atomically renames oldBranch -> newBranch across every linked worktree in taskFolderRoot,
// rolling back already-renamed repositories if any repository fails.
func (m *TaskFolderManager) RenameBranch(ctx context.Context, taskFolderRoot, oldBranch, newBranch string) error {
	repos, err := m.Find(taskFolderRoot)
	if err != nil {
		return err
	}
	var renamed []string
	for _, r := range repos {
		cmd := exec.CommandContext(ctx, "git", "branch", "-m", "--", oldBranch, newBranch)
		cmd.Dir = r.Path
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			// Roll back earlier renames.
			for _, donePath := range renamed {
				rb := exec.CommandContext(context.Background(), "git", "branch", "-m", "--", newBranch, oldBranch)
				rb.Dir = donePath
				_ = rb.Run()
			}
			return fmt.Errorf("rename branch in %s: %s", r.Path, strings.TrimSpace(stderr.String()))
		}
		renamed = append(renamed, r.Path)
	}
	return nil
}

// Restore recreates any missing repository worktrees in plan inside TaskFolderRoot.
func (m *TaskFolderManager) Restore(ctx context.Context, plan TaskFolderPlan, branch string) (int, error) {
	restored := 0
	for _, rp := range plan.Repositories {
		if IsLinkedWorktree(rp.TargetWorktree) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(rp.TargetWorktree), 0o755); err != nil {
			return restored, err
		}
		prune := exec.CommandContext(ctx, "git", "worktree", "prune")
		prune.Dir = rp.SourceRepo
		_ = prune.Run()

		// Attach existing branch if it exists, otherwise branch from HEAD.
		check := exec.CommandContext(ctx, "git", "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
		check.Dir = rp.SourceRepo
		var cmd *exec.Cmd
		if check.Run() == nil {
			cmd = exec.CommandContext(ctx, "git", "worktree", "add", rp.TargetWorktree, branch)
		} else {
			cmd = exec.CommandContext(ctx, "git", "worktree", "add", "-b", branch, rp.TargetWorktree, "HEAD")
		}
		cmd.Dir = rp.SourceRepo
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return restored, fmt.Errorf("restore %s: %s", rp.TargetWorktree, strings.TrimSpace(stderr.String()))
		}
		restored++
	}
	return restored, nil
}

// Remove safely removes all linked worktrees inside taskFolderRoot and then removes taskFolderRoot itself.
func (m *TaskFolderManager) Remove(ctx context.Context, taskFolderRoot string, force bool) error {
	repos, err := m.Find(taskFolderRoot)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, r := range repos {
		mainRoot := inferMainRepoRootFromWorktree(r.Path)
		if mainRoot == "" {
			mainRoot = r.Path
		}
		if err := RemoveLinkedWorktree(ctx, mainRoot, r.Path, force, nil); err != nil {
			return err
		}
	}
	return os.RemoveAll(taskFolderRoot)
}

func resolveGitCommonDir(ctx context.Context, dir string) string {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--git-common-dir")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	return canonicalPath(p)
}

func createSingleTaskWorktree(ctx context.Context, sourceRepo, targetPath, branch, baseRef string) error {
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return err
	}
	effectiveBase := strings.TrimSpace(baseRef)
	if effectiveBase == "" {
		effectiveBase = "HEAD"
	} else {
		verify := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "--quiet", effectiveBase+"^{commit}")
		verify.Dir = sourceRepo
		verify.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		if verify.Run() != nil {
			// Fallback to this repo's default branch / HEAD when baseRef doesn't exist in this sub-repo.
			effectiveBase = "HEAD"
		}
	}
	args := []string{"worktree", "add", "-b", branch, targetPath, effectiveBase}
	// If local branch already exists, check it out directly.
	check := exec.CommandContext(ctx, "git", "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	check.Dir = sourceRepo
	if check.Run() == nil {
		args = []string{"worktree", "add", targetPath, branch}
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = sourceRepo
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s in %s: %s", strings.Join(args, " "), sourceRepo, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func readWorktreeHeadBranch(wtPath string) string {
	raw, err := os.ReadFile(filepath.Join(wtPath, ".git"))
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(line, "gitdir:") {
		return ""
	}
	gitDir := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(wtPath, gitDir)
	}
	headRaw, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	head := strings.TrimSpace(string(headRaw))
	if strings.HasPrefix(head, "ref: refs/heads/") {
		return strings.TrimPrefix(head, "ref: refs/heads/")
	}
	return ""
}

func commonAncestorDir(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	cur := filepath.Clean(paths[0])
	for _, raw := range paths[1:] {
		target := filepath.Clean(raw)
		for cur != "" {
			rel, err := filepath.Rel(cur, target)
			if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				break
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				return ""
			}
			cur = parent
		}
	}
	return cur
}
