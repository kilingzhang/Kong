//go:build !ios && !android

package worktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

func initTempGitRepo(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=Kong Test",
			"GIT_AUTHOR_EMAIL=test@kong.local",
			"GIT_COMMITTER_NAME=Kong Test",
			"GIT_COMMITTER_EMAIL=test@kong.local",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	runGit("init", "-b", "main")
	for rel, body := range files {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", ".")
	runGit("commit", "-m", "initial commit")
	return runGit("rev-parse", "HEAD")
}

func TestParseGoModRelativeReplaces(t *testing.T) {
	goMod := `module kong

go 1.27.3

replace github.com/egoist/mygo => ../mygo // sibling fork

replace (
	example.com/foo v1.0.0 => ../foo-lib
	example.com/nested => "../nested-pkg/submod"
	example.com/local => ./third_party/local
	example.com/remote => github.com/other/remote v1.2.3
	example.com/too-high => ../../outside
	example.com/dup => ../mygo/extra
)
`
	got := ParseGoModRelativeReplaces([]byte(goMod))
	want := []string{"foo-lib", "mygo", "nested-pkg"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseGoModRelativeReplaces = %v, want %v", got, want)
	}
}

func TestAcquireMaintainsGoModRelativeSymlinksAndPersists(t *testing.T) {
	parentDir := t.TempDir()
	siblingMyGo := filepath.Join(parentDir, "mygo")
	if err := os.MkdirAll(siblingMyGo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(siblingMyGo, "marker.txt"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	repoDir := filepath.Join(parentDir, "Kong")
	headSHA := initTempGitRepo(t, repoDir, map[string]string{
		"go.mod":  "module kong\n\ngo 1.27.3\n\nreplace github.com/egoist/mygo => ../mygo\nreplace example.com/missing => ../does-not-exist\n",
		"main.go": "package main\nfunc main() {}\n",
	})

	stateDir := t.TempDir()
	mgr, err := NewManager(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	ctx := context.Background()
	lease, err := mgr.Acquire(ctx, agentsvc.WorktreeAcquireOptions{
		ProjectID:   "proj-kong",
		ProjectRoot: repoDir,
		SessionID:   "sess-1",
		MemberName:  "worker-a",
	})
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if lease.BaseSHA != headSHA {
		t.Fatalf("lease.BaseSHA = %q, want %q", lease.BaseSHA, headSHA)
	}
	wantPrefix := filepath.Join(stateDir, "worktrees", "proj-kong") + string(filepath.Separator)
	if !strings.HasPrefix(lease.Path, wantPrefix) {
		t.Fatalf("lease.Path = %q, want under %q", lease.Path, wantPrefix)
	}

	// Verify ../mygo resolves cleanly from inside the leased worktree without editing go.mod!
	resolvedMarker := filepath.Join(lease.Path, "..", "mygo", "marker.txt")
	data, err := os.ReadFile(resolvedMarker)
	if err != nil {
		t.Fatalf("read ../mygo/marker.txt from leased worktree: %v", err)
	}
	if string(data) != "ok\n" {
		t.Fatalf("marker content = %q, want ok\\n", string(data))
	}

	// Missing sibling should not create a dangling symlink.
	if _, err := os.Lstat(filepath.Join(stateDir, "worktrees", "proj-kong", "does-not-exist")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected dangling symlink for missing sibling: err=%v", err)
	}

	// Reload manager from disk and confirm lease persists.
	reloaded, err := NewManager(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("reload NewManager: %v", err)
	}
	gotLease, ok := reloaded.Get(lease.ID)
	if !ok || gotLease.Path != lease.Path {
		t.Fatalf("reloaded Get(%q) = (%+v, %v)", lease.ID, gotLease, ok)
	}
	if list := reloaded.ListByProject("proj-kong"); len(list) != 1 || list[0].ID != lease.ID {
		t.Fatalf("reloaded ListByProject = %+v", list)
	}
}

func TestSampleStatusesSingleBatchAndCacheCoalescing(t *testing.T) {
	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "repo")
	headSHA := initTempGitRepo(t, repoDir, map[string]string{
		"README.md": "hello\n",
	})

	var worktreeListCalls atomic.Int32
	var totalGitCalls atomic.Int32
	countingRunner := func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		if name == "git" {
			totalGitCalls.Add(1)
			if slices.Contains(args, "worktree") && slices.Contains(args, "list") {
				worktreeListCalls.Add(1)
			}
		}
		return defaultRunCommand(ctx, dir, name, args...)
	}

	stateDir := t.TempDir()
	mgr, err := NewManager(Options{
		StateDir:   stateDir,
		CacheTTL:   5 * time.Second,
		RunCommand: countingRunner,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	ctx := context.Background()
	l1, err := mgr.Acquire(ctx, agentsvc.WorktreeAcquireOptions{ProjectID: "p1", ProjectRoot: repoDir, MemberName: "w1"})
	if err != nil {
		t.Fatalf("Acquire 1: %v", err)
	}
	l2, err := mgr.Acquire(ctx, agentsvc.WorktreeAcquireOptions{ProjectID: "p1", ProjectRoot: repoDir, MemberName: "w2"})
	if err != nil {
		t.Fatalf("Acquire 2: %v", err)
	}
	l3, err := mgr.Acquire(ctx, agentsvc.WorktreeAcquireOptions{ProjectID: "p1", ProjectRoot: repoDir, MemberName: "w3"})
	if err != nil {
		t.Fatalf("Acquire 3: %v", err)
	}

	// Dirty l2 (modified tracked file) and l3 (new untracked file); leave l1 clean.
	if err := os.WriteFile(filepath.Join(l2.Path, "README.md"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l3.Path, "new_file.txt"), []byte("untracked\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	worktreeListCalls.Store(0)
	totalGitCalls.Store(0)

	// Fire 4 concurrent SampleStatuses calls — single-flight must coalesce into ONE batch!
	var wg sync.WaitGroup
	results := make([]map[string]agentsvc.WorktreeStatus, 4)
	errs := make([]error, 4)
	for i := 0; i < 4; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = mgr.SampleStatuses(ctx, "p1")
		}()
	}
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			t.Fatalf("concurrent SampleStatuses[%d]: %v", i, e)
		}
	}

	if got := worktreeListCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 batched `git worktree list` across 3 leases & 4 concurrent callers, got %d", got)
	}

	st := results[0]
	if len(st) != 3 {
		t.Fatalf("expected 3 worktree statuses, got %d", len(st))
	}
	if st[l1.ID].Dirty || st[l1.ID].HeadSHA != headSHA || st[l1.ID].Branch != l1.Branch {
		t.Fatalf("unexpected clean status l1: %+v", st[l1.ID])
	}
	if !st[l2.ID].Dirty || !slices.Equal(st[l2.ID].TouchedFiles, []string{"README.md"}) {
		t.Fatalf("unexpected dirty status l2: %+v", st[l2.ID])
	}
	if !st[l3.ID].Dirty || !slices.Equal(st[l3.ID].TouchedFiles, []string{"new_file.txt"}) {
		t.Fatalf("unexpected dirty status l3: %+v", st[l3.ID])
	}

	// Second call within CacheTTL must execute ZERO git commands.
	callsBefore := totalGitCalls.Load()
	cached, err := mgr.SampleStatuses(ctx, "p1")
	if err != nil {
		t.Fatalf("cached SampleStatuses: %v", err)
	}
	if totalGitCalls.Load() != callsBefore {
		t.Fatalf("expected 0 git calls on cached hit, got %d", totalGitCalls.Load()-callsBefore)
	}
	if len(cached) != 3 {
		t.Fatalf("cached count = %d, want 3", len(cached))
	}
}

func TestReleaseSafetyAndReclaimOrphans(t *testing.T) {
	parentDir := t.TempDir()
	siblingMyGo := filepath.Join(parentDir, "mygo")
	if err := os.MkdirAll(siblingMyGo, 0o755); err != nil {
		t.Fatal(err)
	}
	repoDir := filepath.Join(parentDir, "Kong")
	initTempGitRepo(t, repoDir, map[string]string{
		"go.mod":  "module kong\n\ngo 1.27.3\n\nreplace github.com/egoist/mygo => ../mygo\n",
		"file.go": "package main\n",
	})

	stateDir := t.TempDir()
	mgr, err := NewManager(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	ctx := context.Background()

	activeLease, err := mgr.Acquire(ctx, agentsvc.WorktreeAcquireOptions{ProjectID: "kong", ProjectRoot: repoDir, MemberName: "active"})
	if err != nil {
		t.Fatalf("Acquire active: %v", err)
	}
	cleanOrphan, err := mgr.Acquire(ctx, agentsvc.WorktreeAcquireOptions{ProjectID: "kong", ProjectRoot: repoDir, MemberName: "clean-orphan"})
	if err != nil {
		t.Fatalf("Acquire clean orphan: %v", err)
	}
	dirtyOrphan, err := mgr.Acquire(ctx, agentsvc.WorktreeAcquireOptions{ProjectID: "kong", ProjectRoot: repoDir, MemberName: "dirty-orphan"})
	if err != nil {
		t.Fatalf("Acquire dirty orphan: %v", err)
	}

	// Dirty the dirtyOrphan worktree.
	if err := os.WriteFile(filepath.Join(dirtyOrphan.Path, "wip.txt"), []byte("do not lose\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Safe Release without force refuses dirty worktree.
	if err := mgr.Release(ctx, dirtyOrphan.ID, false); !errors.Is(err, ErrWorktreeDirty) {
		t.Fatalf("Release(dirty, force=false) = %v, want ErrWorktreeDirty", err)
	}
	if _, err := os.Stat(filepath.Join(dirtyOrphan.Path, "wip.txt")); err != nil {
		t.Fatalf("dirty file must remain intact after refused Release: %v", err)
	}

	// ReclaimOrphans with only activeLease active:
	// - cleanOrphan MUST be reclaimed
	// - activeLease MUST stay
	// - dirtyOrphan MUST be preserved safely
	// - parent symlink ../mygo MUST stay intact
	reclaimed, err := mgr.ReclaimOrphans(ctx, map[string]bool{activeLease.ID: true})
	if err != nil {
		t.Fatalf("ReclaimOrphans: %v", err)
	}
	if !slices.Equal(reclaimed, []string{cleanOrphan.ID}) {
		t.Fatalf("ReclaimOrphans = %v, want [%s]", reclaimed, cleanOrphan.ID)
	}
	if _, err := os.Stat(cleanOrphan.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("clean orphan directory still exists: err=%v", err)
	}
	if _, err := os.Stat(activeLease.Path); err != nil {
		t.Fatalf("active lease should remain: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirtyOrphan.Path, "wip.txt")); err != nil {
		t.Fatalf("dirty orphan should be preserved: %v", err)
	}
	symlinkPath := filepath.Join(stateDir, "worktrees", "kong", "mygo")
	fi, err := os.Lstat(symlinkPath)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("relative go.mod replace symlink must survive ReclaimOrphans: fi=%v err=%v", fi, err)
	}

	// Force release removes dirty worktree; non-force release removes clean active worktree.
	if err := mgr.Release(ctx, dirtyOrphan.ID, true); err != nil {
		t.Fatalf("Release(dirty, force=true): %v", err)
	}
	if err := mgr.Release(ctx, activeLease.ID, false); err != nil {
		t.Fatalf("Release(active, force=false): %v", err)
	}
	if list := mgr.ListByProject("kong"); len(list) != 0 {
		t.Fatalf("expected 0 remaining leases, got %+v", list)
	}
}

func TestWorktreeAcquireStartFromOriginAndDefaultBranch(t *testing.T) {
	ctx := context.Background()
	originBare := t.TempDir()
	workClone := t.TempDir()
	pusherClone := t.TempDir()
	stateDir := t.TempDir()

	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=Kong Test",
			"GIT_AUTHOR_EMAIL=test@kong.local",
			"GIT_COMMITTER_NAME=Kong Test",
			"GIT_COMMITTER_EMAIL=test@kong.local",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	runGit(originBare, "init", "--bare", "--initial-branch=main")
	runGit(workClone, "clone", originBare, ".")
	runGit(workClone, "checkout", "-b", "main")
	if err := os.WriteFile(filepath.Join(workClone, "README.md"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(workClone, "add", "README.md")
	runGit(workClone, "commit", "-m", "v1")
	runGit(workClone, "push", "-u", "origin", "main")

	// Push a newer commit to origin/main from a separate clone so workClone's local main lags behind origin/main.
	runGit(pusherClone, "clone", originBare, ".")
	if err := os.WriteFile(filepath.Join(pusherClone, "README.md"), []byte("v2-from-origin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(pusherClone, "add", "README.md")
	runGit(pusherClone, "commit", "-m", "v2")
	runGit(pusherClone, "push", "origin", "main")
	originHead := runGit(pusherClone, "rev-parse", "HEAD")

	mgr, err := NewManager(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	lease, err := mgr.Acquire(ctx, agentsvc.WorktreeAcquireOptions{
		ProjectID:       "proj-origin",
		ProjectRoot:     workClone,
		MemberName:      "sched",
		StartFromOrigin: true,
	})
	if err != nil {
		t.Fatalf("Acquire(StartFromOrigin=true): %v", err)
	}
	defer func() { _ = mgr.Release(ctx, lease.ID, true) }()

	if lease.BaseSHA != originHead {
		t.Fatalf("expected worktree BaseSHA=%s (origin/main), got %s (BaseRef=%q)", originHead, lease.BaseSHA, lease.BaseRef)
	}
	gotContent, err := os.ReadFile(filepath.Join(lease.Path, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(gotContent)) != "v2-from-origin" {
		t.Fatalf("expected worktree file from origin/main, got %q", string(gotContent))
	}
}
