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

// A branch can only start from a commit: a folder without Git and a
// repository that was just made have none.
func TestAFolderHasACommitToStartFrom(t *testing.T) {
	ctx, bare := context.Background(), t.TempDir()
	plain := t.TempDir()
	gitT(t, bare, "init", "--quiet", "--initial-branch=main")
	for dir, want := range map[string]bool{roomRepo(t): true, bare: false, plain: false} {
		if has, err := HasCommit(ctx, dir); err != nil || has != want {
			t.Errorf("%s: %v, %v, want %v", dir, has, err, want)
		}
	}
	// Not being able to look is no answer.
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := HasCommit(stopped, plain); err == nil {
		t.Error("a look that was stopped answers")
	}
}

// Work that a merge brought in is taken back out of a new copy, whatever was
// merged beside it stays, and what stands on it is named instead of broken.
func TestTakingBackWhatWasMerged(t *testing.T) {
	ctx := context.Background()
	repo := roomRepo(t)
	const run = "kong/run-1"
	folder := memberCopy(t, repo, run, "main")
	merge := func(name, file, body string) string {
		t.Helper()
		cp := memberCopy(t, repo, name, run)
		writeT(t, cp, file, body)
		if _, err := CommitAll(ctx, cp, name); err != nil {
			t.Fatal(err)
		}
		in, err := MergeIntoCheckout(ctx, folder, name, "Bring in "+name)
		if err != nil || in.Commit == "" {
			t.Fatalf("bring in %s = %+v, %v", name, in, err)
		}
		return in.Commit
	}
	first := merge("kong/run-1-app", "app.txt", "ONE\ntwo\nthree\n")
	merge("kong/run-1-server", "server.txt", "server\n")
	second := merge("kong/run-1-app-2", "app.txt", "ONE\ntwo\nTHREE\n")
	tip := gitT(t, repo, "rev-parse", run)

	cp := memberCopy(t, repo, "kong/run-1-app-over1", run)
	if conflicts, err := TakeBack(ctx, cp, []string{second, first}, "Start over"); err != nil || len(conflicts) > 0 {
		t.Fatalf("take back = %v, %v", conflicts, err)
	}
	read := func(name string) string { body, _ := os.ReadFile(filepath.Join(cp, name)); return string(body) }
	if read("app.txt") != "one\ntwo\nthree\n" || read("server.txt") != "server\n" {
		t.Fatalf("app.txt = %q, server.txt = %q", read("app.txt"), read("server.txt"))
	}
	if gitT(t, cp, "log", "-1", "--format=%s") != "Start over" || gitT(t, cp, "rev-parse", "HEAD~1") != tip || gitT(t, cp, "status", "--porcelain") != "" {
		t.Fatalf("it is not one commit on the run's branch:\n%s\n%s", gitT(t, cp, "log", "--oneline"), gitT(t, cp, "status", "--porcelain"))
	}
	// The new copy goes into the run's folder and takes the old work out there
	// too, though its own merge is older than that branch.
	if in, err := MergeIntoCheckout(ctx, folder, "kong/run-1-app-over1", "Bring in the new work"); err != nil || in.Commit == "" {
		t.Fatalf("bring in = %+v, %v", in, err)
	}
	if body, _ := os.ReadFile(filepath.Join(folder, "app.txt")); string(body) != "one\ntwo\nthree\n" {
		t.Fatalf("the run's folder has %q", body)
	}

	// A merge that the branch never had is nothing to take back.
	other := memberCopy(t, repo, "kong/other", "main")
	before := gitT(t, other, "rev-parse", "HEAD")
	if conflicts, err := TakeBack(ctx, other, []string{second, first}, "Start over"); err != nil || len(conflicts) > 0 || gitT(t, other, "rev-parse", "HEAD") != before {
		t.Fatalf("nothing to take back = %v, %v", conflicts, err)
	}

	// Somebody built on the work: the files are named, and nothing changes.
	gitT(t, folder, "reset", "--quiet", "--hard", tip)
	merge("kong/run-1-notes", "app.txt", "ONE and a half\ntwo\nTHREE\n")
	late := memberCopy(t, repo, "kong/run-1-app-over2", run)
	before = gitT(t, late, "rev-parse", "HEAD")
	conflicts, err := TakeBack(ctx, late, []string{second, first}, "Start over")
	if err != nil || !slices.Equal(conflicts, []string{"app.txt"}) {
		t.Fatalf("take back under later work = %v, %v", conflicts, err)
	}
	if gitT(t, late, "rev-parse", "HEAD") != before || gitT(t, late, "status", "--porcelain") != "" {
		t.Fatalf("it left the copy changed:\n%s", gitT(t, late, "status", "--porcelain"))
	}
	if _, err := TakeBack(ctx, late, []string{"0000000000000000000000000000000000000000"}, "Start over"); err == nil {
		t.Fatal("a merge that is not there was taken back")
	}
}

func TestABranchIsFoundAndDropped(t *testing.T) {
	ctx := context.Background()
	repo := roomRepo(t)
	has := func(want bool) {
		t.Helper()
		if got, err := HasBranch(ctx, repo, "kong/run-1-app"); err != nil || got != want {
			t.Fatalf("has the branch = %v, %v", got, err)
		}
	}
	has(false)
	cp := memberCopy(t, repo, "kong/run-1-app", "main")
	has(true)
	if err := DropBranch(ctx, repo, "kong/run-1-app"); err == nil {
		t.Fatal("a branch that a folder has checked out was dropped")
	}
	gitT(t, repo, "worktree", "remove", cp)
	if err := DropBranch(ctx, repo, "kong/run-1-app"); err != nil {
		t.Fatal(err)
	}
	has(false)
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := HasBranch(stopped, repo, "main"); err == nil {
		t.Error("a look that was stopped answers")
	}
}
