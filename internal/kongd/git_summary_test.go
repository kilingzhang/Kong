//go:build !ios && !android

package kongd

import (
	"context"
	"fmt"
	"kong/internal/kongrpc"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStateOfOneFile(t *testing.T) {
	repo, _ := setupTempGitRepoWithRemote(t)
	names := []string{"docs/übersicht 文件.md", "app/[id]/page.tsx", "app/i/page.tsx", "moved from.txt"}
	for _, name := range names {
		writeTestFile(t, filepath.Join(repo, name), "one\ntwo\nthree\nfour\n")
	}
	runTestGit(t, repo, "add", "-A")
	runTestGit(t, repo, "commit", "-qm", "files")
	runTestGit(t, repo, "mv", "moved from.txt", "moved to.txt")
	writeTestFile(t, filepath.Join(repo, names[0]), "changed\n")
	writeTestFile(t, filepath.Join(repo, names[2]), "changed\n")
	writeTestFile(t, filepath.Join(repo, "new.txt"), "new\n")

	for name, want := range map[string]string{
		names[0]:       "M",
		names[1]:       "", // not the changed one that its brackets match
		names[2]:       "M",
		"new.txt":      "?",
		"moved to.txt": "R",
		"README.md":    "",
	} {
		dir, file := filepath.Split(filepath.Join(repo, name))
		out, err := GitFileStates(context.Background(), dir, file)
		if err != nil || !out.IsRepo || out.Branch != "main" {
			t.Fatalf("%s: %+v, %v", name, out, err)
		}
		if out.Files[name] != want {
			t.Errorf("%s: state %q, want %q", name, out.Files[name], want)
		}
		if want != "R" && len(out.Files) > 1 {
			t.Errorf("%s: Git was asked about other files too: %v", name, out.Files)
		}
	}

	all, err := GitFileStates(context.Background(), repo, "")
	if err != nil || len(all.Files) != 4 {
		t.Fatalf("all changed files: %+v, %v", all, err)
	}
}

// A look at a project that ran out of time says so. An empty answer would show
// the project without its changes.
func TestGitLookOutOfTime(t *testing.T) {
	repo, _ := setupTempGitRepoWithRemote(t)
	writeTestFile(t, filepath.Join(repo, "new.txt"), "new\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if out, err := GitSummary(ctx, repo, "HEAD"); err == nil {
		t.Errorf("the overview came back without an error: %+v", out)
	}
	if out, err := GitFileStates(ctx, repo, ""); err == nil {
		t.Errorf("the file states came back without an error: %+v", out)
	}
	if out, err := GitBranches(ctx, repo); err == nil {
		t.Errorf("the branches came back without an error: %+v", out)
	}
}

func TestLinesOfNewFilesAreRemembered(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.txt")
	writeTestFile(t, path, "one\ntwo\n")
	changed := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, changed, changed); err != nil {
		t.Fatal(err)
	}
	var counts lineCounts
	count := func() int {
		files := []gitFileState{{FSGitFileChange: kongrpc.FSGitFileChange{Path: "new.txt", Status: "U"}, record: "?"}}
		counts.countNew(filepath.Dir(path), files)
		return files[0].Additions
	}
	if n := count(); n != 2 {
		t.Fatalf("%d lines, want 2", n)
	}
	// The same size and time: nothing says that the file changed.
	writeTestFile(t, path, "one two\n")
	if err := os.Chtimes(path, changed, changed); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 2 {
		t.Errorf("a file that did not change was read again (%d lines)", n)
	}
	writeTestFile(t, path, "one two\n")
	if n := count(); n != 1 {
		t.Errorf("%d lines after a change, want 1", n)
	}
}

func TestOverviewWithoutTheRecordThatWasCut(t *testing.T) {
	repo, _ := setupTempGitRepoWithRemote(t)
	deep := filepath.Join(strings.Repeat("d", 200), strings.Repeat("e", 200), strings.Repeat("f", 200))
	name := func(i int) string { return filepath.Join(deep, fmt.Sprintf("%s-%04d", strings.Repeat("g", 100), i)) }
	const count = maxGitOutputBytes/700 + 20
	for i := range count {
		writeTestFile(t, filepath.Join(repo, name(i)), "")
	}
	sum, err := GitSummary(context.Background(), repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.Files) < count/2 || len(sum.Files) >= count {
		t.Fatalf("%d of %d files listed, the output should have been cut", len(sum.Files), count)
	}
	for i, f := range sum.Files {
		if f.Path != filepath.ToSlash(name(i)) {
			t.Fatalf("file %d is %q", i, f.Path)
		}
	}
}

// A worktree whose state Git cannot tell is not reset to the pull request.
func TestWorktreeOfUnknownStateIsNotReset(t *testing.T) {
	repo, _ := setupTempGitRepoWithRemote(t)
	tree := filepath.Join(filepath.Dir(repo), "tree")
	runTestGit(t, repo, "worktree", "add", "-qb", "pr/1", tree)
	runTestGit(t, tree, "commit", "-qm", "here", "--allow-empty")
	runTestGit(t, repo, "commit", "-qm", "there", "--allow-empty")
	before := runTestGit(t, tree, "rev-parse", "HEAD")
	index := filepath.Join(repo, ".git", "worktrees", "tree", "index")
	writeTestFile(t, index, "not an index")
	if _, err := safeRefreshWorktreeToRef(context.Background(), tree, "pr/1", "main"); err == nil {
		t.Error("the worktree was refreshed")
	}
	if after := runTestGit(t, tree, "rev-parse", "HEAD"); after != before {
		t.Errorf("the worktree moved from %s to %s", before, after)
	}
}

// Whatever happens to a project, a look that counts only what changed since
// the last one says the same as a look that counts everything.
func TestRememberedLinesStayRight(t *testing.T) {
	repo, _ := setupTempGitRepoWithRemote(t)
	rnd := rand.New(rand.NewPCG(7, 11))
	names := []string{"a.txt", "b.txt", "dir/c.txt", "dir/d e.txt", "ü.txt"}
	text := func(step int) string {
		return strings.Repeat("same\n", 1+rnd.IntN(4)) + fmt.Sprintf("step %d\n", step) + strings.Repeat("more\n", rnd.IntN(3))
	}
	for i, name := range names {
		writeTestFile(t, filepath.Join(repo, name), text(-i))
	}
	runTestGit(t, repo, "add", "-A")
	runTestGit(t, repo, "commit", "-qm", "start")
	runTestGit(t, repo, "checkout", "-qb", "work")

	for step := range 40 {
		name := names[rnd.IntN(len(names))]
		did := name
		switch rnd.IntN(9) {
		case 0, 1, 2, 3:
			writeTestFile(t, filepath.Join(repo, name), text(step))
			did = "wrote " + did
		case 4:
			_ = os.Remove(filepath.Join(repo, name))
			did = "removed " + did
		case 5:
			runTestGit(t, repo, "add", "-A")
			did = "staged all"
		case 6:
			runTestGit(t, repo, "reset", "-q")
			did = "unstaged all"
		case 7:
			runTestGit(t, repo, "add", "-A")
			runTestGit(t, repo, "commit", "-qm", "step", "--allow-empty")
			did = "committed"
		case 8:
			to := fmt.Sprintf("moved-%d.txt", step)
			if err := os.Rename(filepath.Join(repo, name), filepath.Join(repo, to)); err == nil {
				runTestGit(t, repo, "add", "-A")
			}
			did = "moved " + did
		}
		base := []string{"HEAD", "main"}[step%2]
		quick, err := GitSummary(context.Background(), repo, base)
		if err != nil {
			t.Fatal(err)
		}
		remembered := gitLines.known
		gitLines.known = nil
		full, err := GitSummary(context.Background(), repo, base)
		if err != nil {
			t.Fatal(err)
		}
		gitLines.known = remembered
		if !reflect.DeepEqual(quick, full) {
			t.Fatalf("step %d (%s), since %s:\nremembered %+v\ncounted    %+v", step, did, base, quick.Files, full.Files)
		}
	}
}

// An asset that Git LFS keeps can be very large. A look at the project does
// not read it: here its filter fails when Git asks for it.
func TestOverviewDoesNotReadAssets(t *testing.T) {
	repo, _ := setupTempGitRepoWithRemote(t)
	writeTestFile(t, filepath.Join(repo, ".gitattributes"), "*.uasset filter=lfs diff=lfs merge=lfs -text\n")
	commitAsset := func(name string) {
		path := writeTestFile(t, filepath.Join(repo, name), "note\n")
		// Git reads a file again that is as new as its index.
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, repo, "add", "-A")
		runTestGit(t, repo, "commit", "-qm", name)
	}
	commitAsset("hero.uasset")
	runTestGit(t, repo, "checkout", "-qb", "work")
	commitAsset("second.uasset")
	runTestGit(t, repo, "config", "filter.lfs.clean", "false")
	runTestGit(t, repo, "config", "filter.lfs.required", "true")
	writeTestFile(t, filepath.Join(repo, "hero.uasset"), "a large asset\n")
	writeTestFile(t, filepath.Join(repo, "README.md"), "line 1\nline 2\nline 3\nline 4\n")

	sum, err := GitSummary(context.Background(), repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]kongrpc.FSGitFileChange{}
	for _, f := range sum.Files {
		got[f.Path] = f
	}
	for _, asset := range []string{"hero.uasset", "second.uasset"} {
		if f := got[asset]; !f.Binary || f.Additions != 0 || f.Deletions != 0 {
			t.Errorf("asset %s: %+v", asset, f)
		}
	}
	if f := got["README.md"]; f.Additions != 1 || f.Deletions != 0 {
		t.Errorf("the file beside the asset: %+v", f)
	}
}

// Many changed files are counted by several commands, and very many by one.
func TestLinesOfManyChangedFiles(t *testing.T) {
	repo, _ := setupTempGitRepoWithRemote(t)
	folder := strings.Repeat("d", 120)
	const count = 2*commandPathBytes/130 + 5
	for i := range count {
		writeTestFile(t, filepath.Join(repo, folder, fmt.Sprintf("%04d.txt", i)), "one\n")
	}
	runTestGit(t, repo, "add", "-A")
	runTestGit(t, repo, "commit", "-qm", "files")
	names := make([]string, count)
	for i := range names {
		names[i] = folder + fmt.Sprintf("/%04d.txt", i)
		writeTestFile(t, filepath.Join(repo, names[i]), strings.Repeat("two\n", i%7+1))
	}
	for _, files := range [][]string{names, slices.Repeat(names, namedPathBytes/commandPathBytes)} {
		lines, err := countGitLines(context.Background(), repo, "HEAD", files)
		if err != nil {
			t.Fatal(err)
		}
		for i, name := range names {
			if got := lines[name]; got.additions != i%7+1 || got.deletions != 1 {
				t.Fatalf("%s: %+v", name, got)
			}
		}
	}
}
