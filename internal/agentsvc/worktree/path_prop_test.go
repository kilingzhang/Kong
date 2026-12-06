//go:build !ios && !android

package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"kong/internal/agentproto"

	"pgregory.net/rapid"
)

// propFataler is the failure surface shared by *testing.T and *rapid.T.
type propFataler interface {
	Fatalf(format string, args ...any)
}

// propRealTempDir returns t.TempDir() with symlinks resolved, so path comparisons are not
// confused by platform temp directories that live behind a symlink.
func propRealTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// propIterDir creates a fresh directory for one property iteration under base.
func propIterDir(t propFataler, base string) string {
	dir, err := os.MkdirTemp(base, "it-")
	if err != nil {
		t.Fatalf("mkdir temp: %v", err)
	}
	return dir
}

type allocateOutcome struct {
	path string
	err  error
}

// allocateWithWatchdog runs AllocateWorktreePath under a liveness bound. The bound is a watchdog,
// not a synchronisation point: a correct implementation answers in microseconds.
func allocateWithWatchdog(t propFataler, parentDir, repoRoot, gitCommonDir, branch string) (string, error) {
	done := make(chan allocateOutcome, 1)
	go func() {
		p, err := AllocateWorktreePath(parentDir, repoRoot, gitCommonDir, branch)
		done <- allocateOutcome{path: p, err: err}
	}()
	select {
	case out := <-done:
		return out.path, out.err
	case <-time.After(10 * time.Second):
		t.Fatalf("AllocateWorktreePath did not terminate for parent=%q repo=%q branch=%q", parentDir, repoRoot, branch)
		return "", nil
	}
}

// assertTwoLevelChild fails unless candidate is an absolute, clean path exactly two normal
// segments below root. This is the independent oracle for "inside the managed root".
func assertTwoLevelChild(t propFataler, root, candidate string) []string {
	if !filepath.IsAbs(candidate) {
		t.Fatalf("path %q is not absolute", candidate)
	}
	if filepath.Clean(candidate) != candidate {
		t.Fatalf("path %q is not clean", candidate)
	}
	prefix := root + string(filepath.Separator)
	if !strings.HasPrefix(candidate, prefix) {
		t.Fatalf("path %q escapes root %q", candidate, root)
	}
	segments := strings.Split(strings.TrimPrefix(candidate, prefix), string(filepath.Separator))
	if len(segments) != 2 {
		t.Fatalf("path %q is %d levels below root %q, want 2", candidate, len(segments), root)
	}
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			t.Fatalf("path %q has unsafe segment %q", candidate, seg)
		}
	}
	return segments
}

func propBranchGen() *rapid.Generator[string] {
	return rapid.OneOf(
		rapid.String(),
		rapid.StringMatching(`[a-zA-Z0-9._/\\ -]{0,40}`),
		rapid.SampledFrom([]string{
			"", " ", ".", "..", "../..", "../../etc/passwd", "/", "//", `\`, `..\..\x`,
			"feature/login", "feature-login", `feature\login`, "a/../../b", "-", "--force",
			"日本語のブランチ名がとても長い場合のテスト", "émoji-🚀-branch-with-long-tail-0123456789",
			strings.Repeat("x", 300), strings.Repeat("é", 200), "\t\n", "a\nb", "~", "~/x", "$HOME",
		}),
		rapid.Map(rapid.SliceOfN(rapid.Byte(), 0, 40), func(b []byte) string { return string(b) }),
	)
}

func propRepoNameGen() *rapid.Generator[string] {
	return rapid.OneOf(
		rapid.StringMatching(`[a-zA-Z0-9._ -]{1,20}`),
		rapid.SampledFrom([]string{"repo", "my repo", "プロジェクト", "a.b", "..hidden", "-dash", "~", "é"}),
	).Filter(func(s string) bool {
		trimmed := strings.TrimSpace(s)
		return trimmed != "" && trimmed != "." && trimmed != ".." && trimmed == s
	})
}

// TestProp_AllocateWorktreePathStaysInsideManagedRoot: for any branch name, repository name and
// git common dir, AllocateWorktreePath terminates and either refuses or returns a fresh path that
// is exactly <parent>/<repo>/<dir>, is recognised as managed, and never collides with an
// existing entry.
func TestProp_AllocateWorktreePathStaysInsideManagedRoot(t *testing.T) {
	base := propRealTempDir(t)
	rapid.Check(t, func(rt *rapid.T) {
		iter := propIterDir(rt, base)
		defer os.RemoveAll(iter)
		parent := filepath.Join(iter, "worktrees")
		repoName := propRepoNameGen().Draw(rt, "repoName")
		repoRoot := filepath.Join(iter, "src", repoName)
		commonDir := filepath.Join(repoRoot, ".git")
		branch := propBranchGen().Draw(rt, "branch")
		settings := agentproto.WorktreeSettings{WorktreesDirectory: parent}
		defaultDir := filepath.Join(iter, "state", "worktrees")

		seen := make(map[string]bool)
		occupied := rapid.IntRange(0, 3).Draw(rt, "occupied")
		for round := 0; round <= occupied; round++ {
			got, err := allocateWithWatchdog(rt, parent, repoRoot, commonDir, branch)
			if err != nil {
				// Refusal is always safe; it must not have created anything.
				if _, statErr := os.Lstat(parent); round == 0 && !os.IsNotExist(statErr) {
					rt.Fatalf("refused allocation still created %q", parent)
				}
				return
			}
			segments := assertTwoLevelChild(rt, parent, got)
			if segments[0] != repoName {
				rt.Fatalf("repo segment %q, want %q", segments[0], repoName)
			}
			if len(segments[1]) > 23+1+16+1+10 {
				rt.Fatalf("leaf segment %q is not length bounded", segments[1])
			}
			if _, statErr := os.Lstat(got); !os.IsNotExist(statErr) {
				rt.Fatalf("allocated path %q already exists (lstat err=%v)", got, statErr)
			}
			if seen[got] {
				rt.Fatalf("allocated path %q twice while it was occupied", got)
			}
			again, err := allocateWithWatchdog(rt, parent, repoRoot, commonDir, branch)
			if err != nil || again != got {
				rt.Fatalf("allocation is not deterministic: %q then %q (err=%v)", got, again, err)
			}
			if !IsManagedWorktreePath(got, settings, defaultDir, iter) {
				rt.Fatalf("allocated path %q is not recognised as managed under %q", got, parent)
			}
			seen[got] = true
			if err := os.MkdirAll(got, 0o755); err != nil {
				// The platform refuses this name; nothing more to occupy.
				return
			}
		}
	})
}

// TestProp_AllocateWorktreePathIsInjective: two different (git common dir, branch) pairs never
// share a worktree path, even when their sanitised branch prefixes are identical.
func TestProp_AllocateWorktreePathIsInjective(t *testing.T) {
	base := propRealTempDir(t)
	parent := filepath.Join(base, "worktrees")
	repoRoot := filepath.Join(base, "src", "repo")
	rapid.Check(t, func(rt *rapid.T) {
		stem := rapid.StringMatching(`[a-z]{1,30}`).Draw(rt, "stem")
		sep := rapid.SampledFrom([]string{"/", "-", `\`})
		commons := rapid.SampledFrom([]string{
			filepath.Join(base, "src", "repo", ".git"),
			filepath.Join(base, "other", "repo", ".git"),
		})
		type key struct{ common, branch string }
		build := func(label string) key {
			tail := rapid.StringMatching(`[a-z]{0,6}`).Draw(rt, label+"-tail")
			return key{
				common: commons.Draw(rt, label+"-common"),
				branch: stem + sep.Draw(rt, label+"-sep") + tail,
			}
		}
		a, b := build("a"), build("b")
		pa, errA := allocateWithWatchdog(rt, parent, repoRoot, a.common, a.branch)
		pb, errB := allocateWithWatchdog(rt, parent, repoRoot, b.common, b.branch)
		if errA != nil || errB != nil {
			rt.Fatalf("unexpected refusal: %v / %v", errA, errB)
		}
		if (a == b) != (pa == pb) {
			rt.Fatalf("keys %+v and %+v map to %q and %q", a, b, pa, pb)
		}
	})
}

// TestAllocateWorktreePathTerminatesWhenProbeFails is the shrunk regression for a counterexample
// found by the property above: any lstat failure other than "does not exist" used to be treated
// as "occupied", so the suffix loop never ended.
func TestAllocateWorktreePathTerminatesWhenProbeFails(t *testing.T) {
	base := propRealTempDir(t)
	parent := filepath.Join(base, "worktrees")
	repoRoot := filepath.Join(base, "src", "repo")

	t.Run("nul byte in branch", func(t *testing.T) {
		got, err := allocateWithWatchdog(t, parent, repoRoot, filepath.Join(repoRoot, ".git"), "a\x00b")
		if err == nil {
			t.Fatalf("expected refusal, got %q", got)
		}
	})

	t.Run("regular file where the repository directory belongs", func(t *testing.T) {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(parent, "repo"), []byte("not a directory"), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := allocateWithWatchdog(t, parent, repoRoot, filepath.Join(repoRoot, ".git"), "main")
		if err == nil {
			t.Fatalf("expected refusal, got %q", got)
		}
		raw, readErr := os.ReadFile(filepath.Join(parent, "repo"))
		if readErr != nil || string(raw) != "not a directory" {
			t.Fatalf("blocking file was modified: %q err=%v", raw, readErr)
		}
	})
}

// TestProp_AllocateWorktreePathRejectsUnsafeParents: a relative, blank or filesystem-root
// worktrees directory is always refused with ErrInvalidOption.
func TestProp_AllocateWorktreePathRejectsUnsafeParents(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		parent := rapid.OneOf(
			rapid.SampledFrom([]string{"", " ", "/", "//", "/.", "/..", "/a/..", ".", "..", "rel", "rel/x", "~", "~/wt"}),
			rapid.StringMatching(`[a-z.]{1,8}(/[a-z.]{1,8}){0,2}`),
		).Draw(rt, "parent")
		got, err := allocateWithWatchdog(rt, parent, "/src/repo", "/src/repo/.git", propBranchGen().Draw(rt, "branch"))
		if err == nil {
			rt.Fatalf("unsafe parent %q produced %q", parent, got)
		}
		if !errors.Is(err, ErrInvalidOption) {
			rt.Fatalf("unsafe parent %q failed with %v, want ErrInvalidOption", parent, err)
		}
	})
}

// TestProp_ResolveWorktreesDirectoryNeverYieldsRootOrRelative: whatever the setting, default and
// home strings are, an accepted worktrees directory is absolute, clean and not a filesystem root,
// and the same holds for every managed directory derived from settings.
func TestProp_ResolveWorktreesDirectoryNeverYieldsRootOrRelative(t *testing.T) {
	pathish := rapid.OneOf(
		rapid.SampledFrom([]string{"", " ", "/", "//", "~", "~/", "~/..", "~/../..", "~/wt", `~\wt`, ".", "..", "/a", "/a/..", "/a/../..", "/a/b/", "rel/x", "/a/./b"}),
		rapid.StringMatching(`(~|/)?([a-z.~]{0,4}/){0,3}[a-z.]{0,4}`),
		rapid.String(),
	)
	check := func(rt *rapid.T, dir string) {
		if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || IsFilesystemRoot(dir) {
			rt.Fatalf("accepted unsafe worktrees directory %q", dir)
		}
	}
	rapid.Check(t, func(rt *rapid.T) {
		setting := pathish.Draw(rt, "setting")
		defaultDir := pathish.Draw(rt, "default")
		home := pathish.Draw(rt, "home")
		if dir, ok := ResolveWorktreesDirectory(setting, defaultDir, home); ok {
			check(rt, dir)
		} else if dir != "" {
			rt.Fatalf("rejected setting still returned %q", dir)
		}
		settings := agentproto.WorktreeSettings{
			WorktreesDirectory:           setting,
			PreviousWorktreesDirectories: rapid.SliceOfN(pathish, 0, 3).Draw(rt, "previous"),
		}
		seen := make(map[string]bool)
		for _, dir := range ManagedWorktreesDirectories(settings, defaultDir, home) {
			check(rt, dir)
			if seen[dir] {
				rt.Fatalf("managed directory %q listed twice", dir)
			}
			seen[dir] = true
		}
	})
}

// TestProp_IsManagedWorktreePathRequiresExactDepth: a path is managed only when its real location
// is exactly two normal segments below a managed root. Paths built from arbitrary segment
// sequences (including "..", ".", empty segments, sibling-prefix directories and symlinks that
// leave the root) are compared against a model that resolves the location by hand.
func TestProp_IsManagedWorktreePathRequiresExactDepth(t *testing.T) {
	base := propRealTempDir(t)
	root := filepath.Join(base, "wt")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{filepath.Join(root, "repo", "real"), filepath.Join(outside, "deep")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// <root>/repo/esc -> outside, <root>/esc -> outside, <outside>/back -> <root>/repo
	for link, target := range map[string]string{
		filepath.Join(root, "repo", "esc"): outside,
		filepath.Join(root, "esc"):         outside,
		filepath.Join(outside, "back"):     filepath.Join(root, "repo"),
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	settings := agentproto.WorktreeSettings{WorktreesDirectory: root}
	defaultDir := filepath.Join(base, "state", "worktrees")
	segment := rapid.SampledFrom([]string{"repo", "real", "esc", "deep", "back", "new", "..", ".", "", "wt-evil"})
	start := rapid.SampledFrom([]string{root, outside, root + "-evil", base})

	rapid.Check(t, func(rt *rapid.T) {
		raw := start.Draw(rt, "start")
		for _, seg := range rapid.SliceOfN(segment, 0, 4).Draw(rt, "segments") {
			raw += "/" + seg
		}
		got := IsManagedWorktreePath(raw, settings, defaultDir, base)

		want := false
		if filepath.Clean(raw) == raw {
			resolved := modelResolve(raw)
			rel := strings.TrimPrefix(resolved, root+"/")
			want = strings.HasPrefix(resolved, root+"/") && strings.Count(rel, "/") == 1
		}
		if got != want {
			rt.Fatalf("IsManagedWorktreePath(%q) = %v, model says %v", raw, got, want)
		}
	})
}

// modelResolve resolves symlinks one component at a time with os.Readlink, keeping missing
// components verbatim. It deliberately avoids filepath.EvalSymlinks so it stays independent of
// the implementation under test.
func modelResolve(clean string) string {
	resolved := string(filepath.Separator)
	for _, seg := range strings.Split(strings.TrimPrefix(clean, string(filepath.Separator)), string(filepath.Separator)) {
		if seg == "" {
			continue
		}
		next := filepath.Join(resolved, seg)
		for hops := 0; hops < 8; hops++ {
			target, err := os.Readlink(next)
			if err != nil {
				break
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(next), target)
			}
			next = modelResolve(filepath.Clean(target))
		}
		resolved = next
	}
	return resolved
}

var propLeaseIDPattern = regexp.MustCompile(`^wt-[a-z0-9._-]{1,24}-[0-9a-f]{8}$`)

// TestProp_GenerateLeaseIDIsSafeSingleSegment: for any member name (unicode, separators, dots,
// control bytes) the lease ID is a short ASCII single path segment that validatePathSegment
// accepts unchanged and that lands exactly two levels below the manager root.
func TestProp_GenerateLeaseIDIsSafeSingleSegment(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "state", "worktrees")
	rapid.Check(t, func(rt *rapid.T) {
		name := propBranchGen().Draw(rt, "memberName")
		id := generateLeaseID(name)
		if !propLeaseIDPattern.MatchString(id) {
			rt.Fatalf("lease id %q for member %q is not a safe segment", id, name)
		}
		seg, err := validatePathSegment(id, "lease_id")
		if err != nil || seg != id {
			rt.Fatalf("lease id %q rejected by validatePathSegment: %q %v", id, seg, err)
		}
		assertTwoLevelChild(rt, root, filepath.Join(root, "project", id))
	})
}

// TestProp_ValidatePathSegmentRejectsTraversal: any accepted segment names a direct child of the
// directory it is joined to.
func TestProp_ValidatePathSegmentRejectsTraversal(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "state", "worktrees")
	rapid.Check(t, func(rt *rapid.T) {
		raw := propBranchGen().Draw(rt, "raw")
		seg, err := validatePathSegment(raw, "project_id")
		if err != nil {
			if !errors.Is(err, ErrInvalidOption) || seg != "" {
				rt.Fatalf("rejection for %q returned %q / %v", raw, seg, err)
			}
			return
		}
		joined := filepath.Join(root, seg)
		if filepath.Dir(joined) != root || filepath.Base(joined) != seg {
			rt.Fatalf("accepted segment %q (from %q) resolves to %q", seg, raw, joined)
		}
	})
}

// TestProp_TruncateUTF8BytesIsBoundedPrefix: the result is a prefix of the input no longer than
// the limit; for valid UTF-8 input it is valid UTF-8 and maximal.
func TestProp_TruncateUTF8BytesIsBoundedPrefix(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		s := propBranchGen().Draw(rt, "s")
		limit := rapid.IntRange(0, 64).Draw(rt, "limit")
		got := truncateUTF8Bytes(s, limit)
		if len(got) > limit || !strings.HasPrefix(s, got) {
			rt.Fatalf("truncate(%q, %d) = %q", s, limit, got)
		}
		if !utf8.ValidString(s) {
			return
		}
		if !utf8.ValidString(got) {
			rt.Fatalf("truncate(%q, %d) split a rune: %q", s, limit, got)
		}
		if rest := s[len(got):]; rest != "" {
			_, size := utf8.DecodeRuneInString(rest)
			if len(got)+size <= limit {
				rt.Fatalf("truncate(%q, %d) = %q dropped a rune that still fits", s, limit, got)
			}
		}
	})
}

// TestProp_TaskFolderPlanTargetsStayInsideTaskRoot: for any set of repositories, every planned
// worktree and the project path live inside the allocated task folder, the task folder is a
// managed two-level path, and distinct source repositories never share a target.
func TestProp_TaskFolderPlanTargetsStayInsideTaskRoot(t *testing.T) {
	base := propRealTempDir(t)
	worktreesDir := filepath.Join(base, "worktrees")
	seg := rapid.SampledFrom([]string{"a", "b", "c", "x y", "日本", "..", ".", "-", "a.b"})
	absPath := rapid.Map(rapid.SliceOfN(seg, 0, 4), func(segs []string) string {
		return filepath.Join(append([]string{base, "ws"}, segs...)...)
	})
	inside := func(rt *rapid.T, root, p string) {
		if p != root && !strings.HasPrefix(p, root+string(filepath.Separator)) {
			rt.Fatalf("planned path %q escapes task folder %q", p, root)
		}
		if filepath.Clean(p) != p {
			rt.Fatalf("planned path %q is not clean", p)
		}
	}
	rapid.Check(t, func(rt *rapid.T) {
		opts := TaskFolderPlanOptions{
			ProjectRoot:  absPath.Draw(rt, "projectRoot"),
			Repositories: rapid.SliceOfN(absPath, 1, 5).Draw(rt, "repositories"),
			Branch:       propBranchGen().Draw(rt, "branch"),
			WorktreesDir: worktreesDir,
		}
		plan, err := NewTaskFolderManager().Plan(opts)
		if err != nil {
			return
		}
		assertTwoLevelChild(rt, worktreesDir, plan.TaskFolderRoot)
		inside(rt, plan.TaskFolderRoot, plan.ProjectPath)
		targets := make(map[string]string)
		for _, repo := range plan.Repositories {
			inside(rt, plan.TaskFolderRoot, repo.TargetWorktree)
			if filepath.IsAbs(repo.RelativePath) || repo.RelativePath == ".." || strings.HasPrefix(repo.RelativePath, ".."+string(filepath.Separator)) {
				rt.Fatalf("relative path %q for %q leaves the anchor", repo.RelativePath, repo.SourceRepo)
			}
			if prev, dup := targets[repo.TargetWorktree]; dup && prev != repo.SourceRepo {
				rt.Fatalf("repositories %q and %q share target %q", prev, repo.SourceRepo, repo.TargetWorktree)
			}
			targets[repo.TargetWorktree] = repo.SourceRepo
		}
	})
}

// TestProp_TaskFolderAddRepositoryRefusesOutsideAnchor: a repository outside the anchor root is
// refused before anything is created.
func TestProp_TaskFolderAddRepositoryRefusesOutsideAnchor(t *testing.T) {
	base := propRealTempDir(t)
	seg := rapid.SampledFrom([]string{"a", "b", "..", "c"})
	rapid.Check(t, func(rt *rapid.T) {
		iter := propIterDir(rt, base)
		defer os.RemoveAll(iter)
		anchor := filepath.Join(iter, "ws", "anchor")
		taskRoot := filepath.Join(iter, "wt", "repo", "task")
		source := filepath.Join(append([]string{iter, "ws", "anchor"}, rapid.SliceOfN(seg, 1, 4).Draw(rt, "segs")...)...)
		if source == anchor || strings.HasPrefix(source, anchor+string(filepath.Separator)) {
			return
		}
		_, err := NewTaskFolderManager().AddRepository(context.Background(), taskRoot, anchor, source, "branch", "")
		if err == nil {
			rt.Fatalf("repository %q outside anchor %q was accepted", source, anchor)
		}
		if _, statErr := os.Lstat(filepath.Join(iter, "wt")); !os.IsNotExist(statErr) {
			rt.Fatalf("refused repository still created files under %q", filepath.Join(iter, "wt"))
		}
	})
}
