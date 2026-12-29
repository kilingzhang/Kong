//go:build !ios && !android

package worktree

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func readT(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return ""
	}
	return string(b)
}

// TestASnapshotKeepsTheFolderAndChangesNothing is the folder side of going
// back (docs/specs/workflows.md 9): a snapshot holds committed, changed and
// new files, and taking it moves neither the branch nor what is staged.
func TestASnapshotKeepsTheFolderAndChangesNothing(t *testing.T) {
	ctx := context.Background()
	repo := roomRepo(t)
	writeT(t, repo, ".gitignore", "build/\n")
	gitT(t, repo, "add", ".gitignore")
	gitT(t, repo, "commit", "--quiet", "-m", "ignore")
	tip := gitT(t, repo, "rev-parse", "HEAD")

	writeT(t, repo, "app.txt", "one\ntwo\nthree\nfour\n")
	writeT(t, repo, "staged.txt", "staged\n")
	gitT(t, repo, "add", "staged.txt")
	writeT(t, repo, "new file.txt", "new\n")
	if err := os.MkdirAll(filepath.Join(repo, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeT(t, repo, "build/out.bin", "built\n")
	status := gitT(t, repo, "status", "--porcelain")

	snap, err := Snapshot(ctx, repo, "wf-1/start", "Kong snapshot")
	if err != nil {
		t.Fatal(err)
	}
	if got := gitT(t, repo, "rev-parse", "HEAD"); got != tip {
		t.Fatalf("the snapshot moved the branch to %s", got)
	}
	if got := gitT(t, repo, "status", "--porcelain"); got != status {
		t.Fatalf("the snapshot changed what is staged:\n%s\nwas\n%s", got, status)
	}
	if got := gitT(t, repo, "rev-parse", "refs/kong/flows/wf-1/start"); got != snap {
		t.Fatalf("the name points at %s, not %s", got, snap)
	}
	if got := gitT(t, repo, "rev-parse", snap+"^"); got != tip {
		t.Fatalf("the snapshot sits on %s, not on the checked out commit", got)
	}
	held := gitT(t, repo, "ls-tree", "-r", "--name-only", snap)
	for _, want := range []string{"app.txt", "staged.txt", "new file.txt"} {
		if !slices.Contains(nonEmptyLines(held), want) && !slices.Contains(nonEmptyLines(held), `"`+want+`"`) {
			t.Fatalf("the snapshot lacks %s:\n%s", want, held)
		}
	}
	if slices.Contains(nonEmptyLines(held), "build/out.bin") {
		t.Fatal("the snapshot holds an ignored file")
	}
	if got := gitT(t, repo, "show", snap+":app.txt"); got != "one\ntwo\nthree\nfour" {
		t.Fatalf("the snapshot holds app.txt as %q", got)
	}

	// Nothing differs from a snapshot just taken, new files included.
	changed, err := ChangedSince(ctx, repo, snap)
	if err != nil || len(changed) != 0 {
		t.Fatalf("changed since the snapshot = %v, %v", changed, err)
	}
	changed, err = ChangedSince(ctx, repo, tip)
	if err != nil || len(changed) != 3 || changed[0].Path != "app.txt" || changed[0].New || changed[0].Added == 0 ||
		changed[1] != (Change{Path: "new file.txt", Added: changed[1].Added, New: true}) || changed[1].Added == 0 || changed[2].Path != "staged.txt" {
		t.Fatalf("changed since the commit = %v, %v", changed, err)
	}
	if _, err := ChangedSince(ctx, repo, ""); err == nil {
		t.Fatal("comparing with nothing gave no error")
	}
}

// TestStartingOverPutsTheFolderBackAndLosesNothing covers a node that starts
// over: commits, edits and new files since the snapshot go, what was not
// committed then is not committed again, and all of it stays in the snapshot
// taken before.
func TestStartingOverPutsTheFolderBackAndLosesNothing(t *testing.T) {
	ctx := context.Background()
	repo := roomRepo(t)
	work := memberCopy(t, repo, "wf-2", "main")
	tip := gitT(t, work, "rev-parse", "HEAD")

	writeT(t, work, "app.txt", "one\ntwo\nthree\nplan\n")
	writeT(t, work, "notes.md", "a note\n")
	before, err := Snapshot(ctx, work, "wf-2/v1-before", "Kong snapshot")
	if err != nil {
		t.Fatal(err)
	}
	status := gitT(t, work, "status", "--porcelain")

	// The node works: it commits, edits on, adds a file and deletes one.
	writeT(t, work, "app.txt", "rewritten\n")
	writeT(t, work, "feature.go", "package feature\n")
	gitT(t, work, "add", ".")
	gitT(t, work, "-c", "user.name=Agent", "-c", "user.email=agent@example.com", "commit", "--quiet", "-m", "work")
	writeT(t, work, "scratch.txt", "left over\n")
	writeT(t, work, "feature.go", "package feature // more\n")
	if err := os.Remove(filepath.Join(work, "notes.md")); err != nil {
		t.Fatal(err)
	}
	worked := gitT(t, work, "rev-parse", "HEAD")

	kept, err := Snapshot(ctx, work, "wf-2/v1-kept", "Kong snapshot")
	if err != nil {
		t.Fatal(err)
	}
	if err := RestoreSnapshot(ctx, work, before); err != nil {
		t.Fatal(err)
	}

	if got := gitT(t, work, "rev-parse", "HEAD"); got != tip {
		t.Fatalf("the branch stands at %s, not where it stood then (%s)", got, tip)
	}
	if got := gitT(t, work, "symbolic-ref", "--short", "HEAD"); got != "wf-2" {
		t.Fatalf("the folder left its branch: %s", got)
	}
	if got := gitT(t, work, "status", "--porcelain"); got != status {
		t.Fatalf("what is not committed differs:\n%s\nwas\n%s", got, status)
	}
	if got := readT(t, work, "app.txt"); got != "one\ntwo\nthree\nplan\n" {
		t.Fatalf("app.txt = %q", got)
	}
	if got := readT(t, work, "notes.md"); got != "a note\n" {
		t.Fatalf("notes.md = %q", got)
	}
	for _, gone := range []string{"feature.go", "scratch.txt"} {
		if _, err := os.Stat(filepath.Join(work, gone)); err == nil {
			t.Fatalf("%s is still there", gone)
		}
	}

	// What was dropped is whole in the snapshot taken before.
	if got := gitT(t, work, "rev-parse", kept+"^"); got != worked {
		t.Fatalf("the kept snapshot sits on %s, not on the node's commit", got)
	}
	if got := gitT(t, work, "show", kept+":feature.go"); got != "package feature // more" {
		t.Fatalf("the kept snapshot holds feature.go as %q", got)
	}
	if got := gitT(t, work, "show", kept+":scratch.txt"); got != "left over" {
		t.Fatalf("the kept snapshot holds scratch.txt as %q", got)
	}
	// The person's own folder never moved.
	if got := readT(t, repo, "app.txt"); got != "one\ntwo\nthree\n" {
		t.Fatalf("the person's folder changed: %q", got)
	}

	// The names go on request; a snapshot that is gone says so.
	if err := DropSnapshots(ctx, work, "wf-2"); err != nil {
		t.Fatal(err)
	}
	if out := gitT(t, work, "for-each-ref", "refs/kong/flows/"); out != "" {
		t.Fatalf("snapshots are still named:\n%s", out)
	}
	if err := RestoreSnapshot(ctx, work, "refs/kong/flows/wf-2/v1-before"); err == nil {
		t.Fatal("a snapshot that is gone was restored")
	}
}

// TestASnapshotOutsideGitFails keeps a folder without Git an error, so the
// engine goes on without snapshots there.
func TestASnapshotOutsideGitFails(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	if _, err := Snapshot(ctx, dir, "", "Kong snapshot"); err == nil {
		t.Fatal("a folder without Git gave a snapshot")
	}
	if _, err := ChangedSince(ctx, dir, "HEAD"); err == nil {
		t.Fatal("a folder without Git told what changed")
	}
}
