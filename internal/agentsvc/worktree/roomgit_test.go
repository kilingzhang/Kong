//go:build !ios && !android

package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// roomRepo is a repository with one commit on main, as the person has it.
func roomRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "--quiet", "--initial-branch=main"},
		{"config", "user.name", "Person"},
		{"config", "user.email", "person@example.com"},
		{"config", "commit.gpgsign", "false"},
	} {
		gitT(t, dir, args...)
	}
	writeT(t, dir, "app.txt", "one\ntwo\nthree\n")
	gitT(t, dir, "add", ".")
	gitT(t, dir, "commit", "--quiet", "-m", "start")
	return dir
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeT(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// memberCopy checks out a member's own copy of the room branch.
func memberCopy(t *testing.T, repo, branch, from string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "copy")
	gitT(t, repo, "worktree", "add", "--quiet", "-b", branch, dir, from)
	return dir
}

// TestRoomWorkComesTogetherOnTheRoomBranch is Group 5's Git side
// (docs/specs/hive.md 4.5): each member's finished work lands on the room
// branch as one commit, a conflict changes nothing, and the person's branch
// moves only when they bring the room's work in.
func TestRoomWorkComesTogetherOnTheRoomBranch(t *testing.T) {
	ctx := context.Background()
	repo := roomRepo(t)
	if err := RoomGitReady(ctx, repo); err != nil {
		t.Skipf("git cannot merge without a checkout here: %v", err)
	}
	base, err := CurrentBase(ctx, repo)
	if err != nil || base != "main" {
		t.Fatalf("base = %q, %v", base, err)
	}
	mainTip := gitT(t, repo, "rev-parse", "main")
	if err := CreateRoomBranch(ctx, repo, "kong/room-1", base); err != nil {
		t.Fatal(err)
	}
	if err := CreateRoomBranch(ctx, repo, "kong/room-1", base); err == nil {
		t.Fatal("a room branch that exists was made again")
	}
	jade := memberCopy(t, repo, "kong/room-1-m1", "kong/room-1")
	opal := memberCopy(t, repo, "kong/room-1-m2", "kong/room-1")

	// Jade changes the first line and leaves it uncommitted; Kong commits it.
	writeT(t, jade, "app.txt", "ONE\ntwo\nthree\n")
	writeT(t, jade, "new.txt", "jade\n")
	if ok, err := CommitAll(ctx, jade, "t1: First line"); err != nil || !ok {
		t.Fatalf("commit = %v, %v", ok, err)
	}
	if ok, err := CommitAll(ctx, jade, "t1: again"); err != nil || ok {
		t.Fatalf("a clean copy committed something: %v, %v", ok, err)
	}
	m, err := MergeBranch(ctx, repo, "kong/room-1", "kong/room-1-m1", "First line (t1, Jade)")
	if err != nil || m.Commit == "" || len(m.Conflicts) > 0 {
		t.Fatalf("merge = %+v, %v", m, err)
	}
	if !slices.Equal(m.Files, []string{"app.txt", "new.txt"}) {
		t.Fatalf("files = %v", m.Files)
	}
	if got := gitT(t, repo, "log", "-1", "--format=%s", "kong/room-1"); got != "First line (t1, Jade)" {
		t.Fatalf("room branch head = %q", got)
	}
	if again, err := MergeBranch(ctx, repo, "kong/room-1", "kong/room-1-m1", "again"); err != nil || again.Commit != "" {
		t.Fatalf("merging nothing new = %+v, %v", again, err)
	}
	if err := FastForward(ctx, jade, "kong/room-1"); err != nil {
		t.Fatal(err)
	}
	if gitT(t, jade, "rev-parse", "HEAD") != gitT(t, repo, "rev-parse", "kong/room-1") {
		t.Fatal("Jade's copy did not move to the room branch")
	}

	// Opal changed the same line from the old base: a conflict, and nothing moves.
	writeT(t, opal, "app.txt", "uno\ntwo\nthree\n")
	if _, err := CommitAll(ctx, opal, "t2: Translate"); err != nil {
		t.Fatal(err)
	}
	roomTip := gitT(t, repo, "rev-parse", "kong/room-1")
	c, err := MergeBranch(ctx, repo, "kong/room-1", "kong/room-1-m2", "Translate (t2, Opal)")
	if err != nil || c.Commit != "" || !slices.Equal(c.Conflicts, []string{"app.txt"}) {
		t.Fatalf("conflict = %+v, %v", c, err)
	}
	if gitT(t, repo, "rev-parse", "kong/room-1") != roomTip {
		t.Fatal("a conflict moved the room branch")
	}
	// Opal brings the room's work in and resolves; then it merges.
	cmd := exec.Command("git", "merge", "--quiet", "kong/room-1")
	cmd.Dir = opal
	_ = cmd.Run()
	writeT(t, opal, "app.txt", "UNO\ntwo\nthree\n")
	if _, err := CommitAll(ctx, opal, "t2: resolve"); err != nil {
		t.Fatal(err)
	}
	if m, err := MergeBranch(ctx, repo, "kong/room-1", "kong/room-1-m2", "Translate (t2, Opal)"); err != nil || m.Commit == "" {
		t.Fatalf("resolved merge = %+v, %v", m, err)
	}
	if gitT(t, repo, "rev-parse", "main") != mainTip {
		t.Fatal("the person's branch moved on its own")
	}

	files, patch, cut, err := BranchDiff(ctx, repo, "main", "kong/room-1", 0)
	if err != nil || cut || !slices.Equal(files, []string{"app.txt", "new.txt"}) || !strings.Contains(patch, "+UNO") {
		t.Fatalf("diff = %v %v %v\n%s", files, cut, err, patch)
	}

	// The person brings it in.
	in, err := MergeIntoCheckout(ctx, repo, "kong/room-1", "Bring in room 1")
	if err != nil || in.Commit == "" || len(in.Conflicts) > 0 {
		t.Fatalf("bring in = %+v, %v", in, err)
	}
	if body, _ := os.ReadFile(filepath.Join(repo, "app.txt")); string(body) != "UNO\ntwo\nthree\n" {
		t.Fatalf("app.txt = %q", body)
	}
}

// TestBringingInAConflictLeavesThePersonsBranchAsItWas: a merge into the
// person's checkout that does not go through is undone.
func TestBringingInAConflictLeavesThePersonsBranchAsItWas(t *testing.T) {
	ctx := context.Background()
	repo := roomRepo(t)
	if err := RoomGitReady(ctx, repo); err != nil {
		t.Skipf("git cannot merge without a checkout here: %v", err)
	}
	if err := CreateRoomBranch(ctx, repo, "kong/room-2", "main"); err != nil {
		t.Fatal(err)
	}
	cp := memberCopy(t, repo, "kong/room-2-m1", "kong/room-2")
	writeT(t, cp, "app.txt", "room\n")
	if _, err := CommitAll(ctx, cp, "t1"); err != nil {
		t.Fatal(err)
	}
	on := func(want bool, when string) {
		t.Helper()
		if all, err := AllOn(ctx, cp, "kong/room-2"); err != nil || all != want {
			t.Fatalf("%s: everything is on the room branch = %v, %v", when, all, err)
		}
	}
	on(false, "a commit that is not merged")
	if _, err := MergeBranch(ctx, repo, "kong/room-2", "kong/room-2-m1", "t1"); err != nil {
		t.Fatal(err)
	}
	on(true, "merged")
	writeT(t, cp, "new.txt", "later\n")
	on(false, "a file that is not committed")
	writeT(t, repo, "app.txt", "person\n")
	gitT(t, repo, "commit", "--quiet", "-am", "person's own change")
	before := gitT(t, repo, "rev-parse", "HEAD")
	in, err := MergeIntoCheckout(ctx, repo, "kong/room-2", "Bring in")
	if err != nil || in.Commit != "" || !slices.Equal(in.Conflicts, []string{"app.txt"}) {
		t.Fatalf("bring in = %+v, %v", in, err)
	}
	if gitT(t, repo, "rev-parse", "HEAD") != before || gitT(t, repo, "status", "--porcelain") != "" {
		t.Fatal("a conflict left the person's checkout changed")
	}
}

// TestKongCommitsWhenTheRepositoryNamesNobody: a repository without an
// author still gets Kong's commits.
func TestKongCommitsWhenTheRepositoryNamesNobody(t *testing.T) {
	ctx := context.Background()
	repo := roomRepo(t)
	gitT(t, repo, "config", "--unset", "user.name")
	gitT(t, repo, "config", "--unset", "user.email")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "none"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("EMAIL", "")
	writeT(t, repo, "x.txt", "x\n")
	if ok, err := CommitAll(ctx, repo, "Kong's commit"); err != nil || !ok {
		t.Fatalf("commit = %v, %v", ok, err)
	}
}
