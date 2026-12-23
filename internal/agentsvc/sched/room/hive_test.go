//go:build !ios && !android

package room

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
)

// Tests for own copies and merging, checks and the final review, Each on
// their own, and members on other computers (docs/specs/hive.md 4.5 to 4.9).

// gitCopies is Copies over a real Git repository: real branches, real
// copies, real conflicts.
type gitCopies struct {
	h      *fakeHost
	repo   string
	root   string
	mu     sync.Mutex
	dirs   map[string]string // each session's copy
	noGive map[string]bool   // sessions whose copy cannot be made
	backs  atomic.Int32      // how many chats were looked at to leave theirs
}

func newGitCopies(t *testing.T, h *fakeHost) *gitCopies {
	t.Helper()
	repo := t.TempDir()
	gitT(t, repo, "init", "-q", "-b", "main")
	gitT(t, repo, "config", "user.name", "Tester")
	gitT(t, repo, "config", "user.email", "tester@example.com")
	gitT(t, repo, "config", "commit.gpgsign", "false")
	writeT(t, repo, "app.txt", "one\ntwo\nthree\n")
	gitT(t, repo, "add", "--all")
	gitT(t, repo, "commit", "-q", "--no-verify", "-m", "start")
	return &gitCopies{h: h, repo: repo, root: t.TempDir(), dirs: map[string]string{}, noGive: map[string]bool{}}
}

func gitOut(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return string(out), nil
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitOut(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func writeT(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (c *gitCopies) Ready(context.Context, string, string) (string, error) {
	_, err := gitOut(c.repo, "rev-parse", "--verify", "HEAD")
	return c.repo, err
}

func (c *gitCopies) Branch(_ context.Context, dir, branch string) (string, error) {
	base, err := gitOut(dir, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	_, err = gitOut(dir, "branch", "--no-track", branch, "HEAD")
	return strings.TrimSpace(base), err
}

func (c *gitCopies) Give(_ context.Context, _ string, mem agentproto.RoomMember, branch, roomBranch string) error {
	sessionID := mem.SessionID
	if c.noGive[sessionID] {
		return errors.New("the disk is full")
	}
	dir := filepath.Join(c.root, sessionID)
	if _, err := gitOut(c.repo, "worktree", "add", "-q", "-b", branch, dir, roomBranch); err != nil {
		return err
	}
	c.mu.Lock()
	c.dirs[sessionID] = dir
	c.mu.Unlock()
	_, err := c.h.UpdateSession(sessionID, func(s *agentproto.Session) { s.WorktreePath = dir })
	return err
}

func (c *gitCopies) dir(sessionID string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d, ok := c.dirs[sessionID]; ok {
		return d, nil
	}
	return "", fmt.Errorf("%s has no copy", sessionID)
}

func (c *gitCopies) Refresh(_ context.Context, sessionID, roomBranch string) error {
	dir, err := c.dir(sessionID)
	if err != nil {
		return err
	}
	_, err = gitOut(dir, "merge", "--ff-only", "-q", roomBranch)
	return err
}

func (c *gitCopies) Finish(_ context.Context, sessionID, roomBranch, message string) (Merge, error) {
	dir, err := c.dir(sessionID)
	if err != nil {
		return Merge{}, err
	}
	if _, err := gitOut(dir, "add", "--all"); err != nil {
		return Merge{}, err
	}
	if _, staged := gitOut(dir, "diff", "--cached", "--quiet"); staged != nil {
		if _, err := gitOut(dir, "commit", "-q", "--no-verify", "-m", "Work left uncommitted: "+message); err != nil {
			return Merge{}, err
		}
	}
	branch, err := gitOut(dir, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return Merge{}, err
	}
	res, err := mergeWithoutCheckout(c.repo, roomBranch, strings.TrimSpace(branch), message)
	if err == nil && res.Commit != "" {
		_, err = gitOut(dir, "merge", "--ff-only", "-q", roomBranch)
	}
	return res, err
}

// mergeWithoutCheckout merges source into target as Kong does: one merge
// commit, no checkout, and target moves only on a clean merge.
func mergeWithoutCheckout(repo, target, source, message string) (Merge, error) {
	tip := func(ref string) (string, error) {
		out, err := gitOut(repo, "rev-parse", "--verify", ref)
		return strings.TrimSpace(out), err
	}
	tTip, err := tip(target)
	if err != nil {
		return Merge{}, err
	}
	sTip, err := tip(source)
	if err != nil {
		return Merge{}, err
	}
	if _, err := gitOut(repo, "merge-base", "--is-ancestor", sTip, tTip); err == nil {
		return Merge{}, nil
	}
	cmd := exec.Command("git", "-C", repo, "merge-tree", "--write-tree", "--name-only", "--no-messages", tTip, sTip)
	out, err := cmd.Output()
	lines := strings.Fields(string(out))
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == 1 && len(lines) > 1:
		return Merge{Conflicts: lines[1:]}, nil
	case err != nil || len(lines) == 0:
		return Merge{}, fmt.Errorf("git merge-tree: %v", err)
	}
	commit, err := gitOut(repo, "commit-tree", lines[0], "-p", tTip, "-p", sTip, "-m", message)
	if err != nil {
		return Merge{}, err
	}
	commit = strings.TrimSpace(commit)
	if _, err := gitOut(repo, "update-ref", "refs/heads/"+target, commit, tTip); err != nil {
		return Merge{}, err
	}
	files, err := gitOut(repo, "diff", "--name-only", tTip, commit)
	return Merge{Commit: commit, Files: strings.Fields(files)}, err
}

func (c *gitCopies) Back(_ context.Context, sessionID, from, _, roomBranch string) error {
	defer c.backs.Add(1)
	dir, err := c.dir(sessionID)
	if err != nil {
		return err
	}
	if left, err := gitOut(dir, "status", "--porcelain"); err != nil || strings.TrimSpace(left) != "" {
		return err
	}
	if _, err := gitOut(dir, "merge-base", "--is-ancestor", "HEAD", roomBranch); err != nil {
		return nil
	}
	if from == c.repo {
		from = ""
	}
	_, err = c.h.UpdateSession(sessionID, func(s *agentproto.Session) { s.WorktreePath = from })
	return err
}

func (c *gitCopies) Diff(_ context.Context, _, base, branch string) (agentproto.RoomDiff, error) {
	files, err := gitOut(c.repo, "diff", "--name-only", base+"..."+branch)
	if err != nil {
		return agentproto.RoomDiff{}, err
	}
	patch, err := gitOut(c.repo, "diff", base+"..."+branch)
	return agentproto.RoomDiff{Files: strings.Fields(files), Patch: patch}, err
}

func (c *gitCopies) BringIn(_ context.Context, _, _, branch, message string) (Merge, error) {
	if _, err := gitOut(c.repo, "merge", "--no-ff", "-q", "-m", message, branch); err != nil {
		return Merge{}, err
	}
	commit, err := gitOut(c.repo, "rev-parse", "HEAD")
	return Merge{Commit: strings.TrimSpace(commit)}, err
}

// moduleWith is newModule with options; its background work stops with the test.
func moduleWith(t *testing.T, h *fakeHost, opts Options) *Module {
	t.Helper()
	db, err := kongdb.OpenStateDir(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	opts.DB = db
	m := New(h, opts)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		_ = db.Close()
	})
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	return m
}

func roomNow(t *testing.T, m *Module, id string) agentproto.Room {
	t.Helper()
	r, ok := m.Room(id)
	if !ok {
		t.Fatalf("room %s is gone", id)
	}
	return r
}

func taskNow(t *testing.T, m *Module, roomID, taskID string) agentproto.RoomTask {
	t.Helper()
	for _, task := range roomNow(t, m, roomID).Tasks {
		if task.ID == taskID {
			return task
		}
	}
	t.Fatalf("no task %s", taskID)
	return agentproto.RoomTask{}
}

func mustChange(t *testing.T, m *Module, roomID, author string, c agentproto.RoomTaskChange) string {
	t.Helper()
	note, _, err := m.changeTask(context.Background(), roomID, author, c)
	if err != nil {
		t.Fatalf("%s %s %s: %v", author, c.Action, c.Task, err)
	}
	return note
}

func mustNext(t *testing.T, h *fakeHost, sessionID string) fakeWake {
	t.Helper()
	w, ok := h.next()
	if !ok || w.sessionID != sessionID {
		t.Fatalf("%s should be woken next, got %+v (ok %v)", sessionID, w, ok)
	}
	return w
}

func drain(h *fakeHost) []string {
	var out []string
	for {
		w, ok := h.next()
		if !ok {
			return out
		}
		out = append(out, w.sessionID)
	}
}

func TestOwnCopiesComeTogetherOnTheRoomBranch(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "s1", "s2")
	c := newGitCopies(t, h)
	m := moduleWith(t, h, Options{Copies: c})
	room := openTestRoom(t, h, m, "s1", "s2")
	if room.Files != agentproto.RoomFilesOwn || room.Branch != "kong/"+room.ID || room.BaseBranch != "main" {
		t.Fatalf("a Git project gets own copies on a room branch from main: files %q branch %q base %q", room.Files, room.Branch, room.BaseBranch)
	}
	d1, d2 := h.session("s1").WorktreePath, h.session("s2").WorktreePath
	if d1 == "" || d2 == "" || d1 == d2 {
		t.Fatalf("every member works in its own copy before it is woken: %q %q", d1, d2)
	}
	if got := strings.TrimSpace(gitT(t, d2, "branch", "--show-current")); got != "kong/"+room.ID+"-m2" {
		t.Fatalf("m2's copy is on %q", got)
	}

	mustNext(t, h, "s1")
	turn(t, h, m, "s1", func(brief string) {
		if !strings.Contains(brief, "your own copy") {
			t.Fatalf("the brief does not say where the member works:\n%s", brief)
		}
		if _, err := m.AddTasks(ctx, room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Top", Changes: []string{"a.txt"}}, {Title: "Bottom", Changes: []string{"b.txt"}}}); err != nil {
			t.Fatal(err)
		}
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
		writeT(t, d1, "a.txt", "from Jade\n")
		note := mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskFinish, Result: "Top is in"})
		if !strings.Contains(note, "merged it into the room branch") {
			t.Fatalf("the member is told how its merge went: %q", note)
		}
	}, "completed", "")
	if t1 := taskNow(t, m, room.ID, "t1"); !t1.Merged || t1.Commit == "" || !slices.Equal(t1.Changed, []string{"a.txt"}) {
		t.Fatalf("t1 is merged with what it changed: %+v", t1)
	}

	mustNext(t, h, "s2")
	turn(t, h, m, "s2", func(string) {
		mustChange(t, m, room.ID, "m2", agentproto.RoomTaskChange{Task: "t2", Action: agentproto.RoomTaskTake})
		writeT(t, d2, "b.txt", "from m2\n")
		mustChange(t, m, room.ID, "m2", agentproto.RoomTaskChange{Task: "t2", Action: agentproto.RoomTaskFinish, Result: "Bottom is in"})
	}, "completed", "")
	for _, f := range []string{"a.txt", "b.txt"} {
		gitT(t, c.repo, "cat-file", "-e", room.Branch+":"+f)
	}
	if _, err := os.Stat(filepath.Join(c.repo, "a.txt")); err == nil {
		t.Fatalf("the person's checkout is untouched until they bring the work in")
	}

	r := roomNow(t, m, room.ID)
	if r.State != agentproto.RoomStateReviewing || r.Reviewer == "" {
		t.Fatalf("with every task done and merged, somebody reviews the whole: %s %q", r.State, r.Reviewer)
	}
	reviewer := r.Members[slices.IndexFunc(r.Members, func(mem agentproto.RoomMember) bool { return mem.ID == r.Reviewer })]
	mustNext(t, h, reviewer.SessionID)
	rdir := h.session(reviewer.SessionID).WorktreePath
	turn(t, h, m, reviewer.SessionID, func(brief string) {
		if !strings.Contains(brief, "you review the whole in your own copy") || !strings.Contains(brief, `t2 "Bottom"`) {
			t.Fatalf("the reviewer's brief has what was done:\n%s", brief)
		}
		for _, f := range []string{"a.txt", "b.txt"} {
			if _, err := os.Stat(filepath.Join(rdir, f)); err != nil {
				t.Fatalf("the reviewer's copy has the room's newest work: %v", err)
			}
		}
		writeT(t, rdir, "c.txt", "put right\n")
		// Naming a task it reviewed, as models do now and then, still concludes.
		out := call(t, m, reviewer.SessionID, ToolTask, `{"action":"done","task":"t2","result":"Both halves work together.\nThe reviewer added c.txt."}`)
		if res := fmt.Sprint(out["result"]); !strings.Contains(res, "finished with your conclusion") || !strings.Contains(res, "merged what you put right") {
			t.Fatalf("finishing the review: %v", out)
		}
	}, "completed", "")
	r = roomNow(t, m, room.ID)
	if r.State != agentproto.RoomStateFinished || !strings.HasPrefix(r.Conclusion, "Both halves") {
		t.Fatalf("the room finishes with the conclusion: %s %q", r.State, r.Conclusion)
	}
	for _, task := range r.Tasks {
		if len(task.Notes) != 0 {
			t.Fatalf("the conclusion is no late result on a task: %+v", task)
		}
	}
	gitT(t, c.repo, "cat-file", "-e", room.Branch+":c.txt")

	diff, err := m.Diff(ctx, room.ID)
	if err != nil || !slices.Equal(diff.Files, []string{"a.txt", "b.txt", "c.txt"}) || !strings.Contains(diff.Patch, "from Jade") {
		t.Fatalf("the room's diff from main: %+v %v", diff, err)
	}
	if _, err := m.BringIn(ctx, room.ID); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(c.repo, "b.txt")); err != nil || string(b) != "from m2\n" {
		t.Fatalf("bringing the work in puts it on main: %q %v", b, err)
	}
	r = roomNow(t, m, room.ID)
	if r.Brought == nil || r.Brought.Commit == "" || r.BroughtSeq != r.LastSeq {
		t.Fatalf("the room keeps what came in: %+v at %d of %d", r.Brought, r.BroughtSeq, r.LastSeq)
	}
	// Ended, it still takes its work being brought in, and keeps it over a restart.
	if err := m.End(ctx, room.ID); err != nil {
		t.Fatal(err)
	}
	// What it changed can still be read, though main has all of it now.
	if after, err := m.Diff(ctx, room.ID); err != nil || !slices.Equal(after.Files, diff.Files) || after.Patch != diff.Patch {
		t.Fatalf("the room's diff once its work is on main: %+v %v", after, err)
	}
	if _, err := m.BringIn(ctx, room.ID); err != nil {
		t.Fatal(err)
	}
	m2 := New(h, Options{DB: m.db, Copies: c})
	if err := m2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := m2.roomAnyState(room.ID); err != nil || got.State != agentproto.RoomStateEnded || got.Brought == nil || got.BroughtSeq != got.LastSeq || got.LastSeq != r.LastSeq+2 {
		t.Fatalf("an ended room brought in again, after a restart: %+v %v", got, err)
	}
}

func TestWorkThatDoesNotMergeGoesBackToItsMember(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	c := newGitCopies(t, h)
	m := moduleWith(t, h, Options{Copies: c})
	room := openTestRoom(t, h, m, "s1", "s2")
	d1, d2 := h.session("s1").WorktreePath, h.session("s2").WorktreePath
	mustNext(t, h, "s1")
	turn(t, h, m, "s1", func(string) {
		_, _ = m.AddTasks(context.Background(), room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Words", Changes: []string{"words"}}, {Title: "Numbers", Changes: []string{"numbers"}}})
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
		writeT(t, d1, "app.txt", "one\nTWO from m1\nthree\n")
	}, "completed", "")
	// Both work at once, each in its own copy of the same start.
	mustNext(t, h, "s2")
	turn(t, h, m, "s2", func(string) {
		mustChange(t, m, room.ID, "m2", agentproto.RoomTaskChange{Task: "t2", Action: agentproto.RoomTaskTake})
		// It changes the same line, though its task named other files.
		writeT(t, d2, "app.txt", "one\nTWO from m2\nthree\n")
	}, "completed", "")
	mustNext(t, h, "s1")
	turn(t, h, m, "s1", func(string) {
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskFinish, Result: "done"})
	}, "completed", "")
	mustNext(t, h, "s2")
	// A check run while settling the conflict counts for the task again.
	items := []agentproto.TurnItem{command("go test ./...", 0, "")}
	turnOutcome(t, h, m, "s2", func(string) {
		note := mustChange(t, m, room.ID, "m2", agentproto.RoomTaskChange{Task: "t2", Action: agentproto.RoomTaskFinish, Result: "done"})
		if !strings.Contains(note, "did not merge") || !strings.Contains(note, "app.txt") || !strings.Contains(note, "git merge "+room.Branch) {
			t.Fatalf("the member hears what conflicts and how to bring the room's work in: %q", note)
		}
		t2 := taskNow(t, m, room.ID, "t2")
		if t2.State != agentproto.RoomTaskDoing || t2.Holder != "m2" || !slices.Equal(t2.Conflicts, []string{"app.txt"}) {
			t.Fatalf("the task goes back to its member with the files: %+v", t2)
		}
		if r := roomNow(t, m, room.ID); r.State != agentproto.RoomStateWorking {
			t.Fatalf("nobody reviews while work does not merge: %s", r.State)
		}
		// It brings the room's work in, settles the line, and finishes again.
		if _, err := gitOut(d2, "merge", "-q", room.Branch); err == nil {
			t.Fatalf("the merge should conflict")
		}
		writeT(t, d2, "app.txt", "one\nTWO from both\nthree\n")
		items[0].CompletedAtMs = time.Now().UnixMilli()
		time.Sleep(5 * time.Millisecond)
		gitT(t, d2, "add", "--all")
		gitT(t, d2, "commit", "-q", "--no-verify", "-m", "settle the line")
		note = mustChange(t, m, room.ID, "m2", agentproto.RoomTaskChange{Task: "t2", Action: agentproto.RoomTaskFinish, Result: "done, both kept"})
		if !strings.Contains(note, "merged it into the room branch") {
			t.Fatalf("the second try merges: %q", note)
		}
	}, agentsvc.TurnOutcome{Status: "completed", TurnItems: items})
	if checks := taskNow(t, m, room.ID, "t2").Checks; len(checks) != 1 {
		t.Fatalf("the check between the conflict and the second finish is the task's: %+v", checks)
	}
	if got := gitT(t, c.repo, "show", room.Branch+":app.txt"); got != "one\nTWO from both\nthree\n" {
		t.Fatalf("the room branch has the settled line: %q", got)
	}
	if r := roomNow(t, m, room.ID); r.State != agentproto.RoomStateReviewing {
		t.Fatalf("now the review starts: %s", r.State)
	}
}

func TestATaskThatNeedsAnotherStartsFromItsMergedWork(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	c := newGitCopies(t, h)
	m := moduleWith(t, h, Options{Copies: c})
	room := openTestRoom(t, h, m, "s1", "s2")
	d1, d2 := h.session("s1").WorktreePath, h.session("s2").WorktreePath
	mustNext(t, h, "s1")
	turn(t, h, m, "s1", func(string) {
		_, _ = m.AddTasks(context.Background(), room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Schema", Changes: []string{"schema.sql"}}, {Title: "Queries", Needs: []string{"t1"}}})
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
		writeT(t, d1, "schema.sql", "create table uploads;\n")
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskFinish, Result: "done"})
	}, "completed", "")
	mustNext(t, h, "s2")
	turn(t, h, m, "s2", func(string) {
		mustChange(t, m, room.ID, "m2", agentproto.RoomTaskChange{Task: "t2", Action: agentproto.RoomTaskTake})
		if _, err := os.Stat(filepath.Join(d2, "schema.sql")); err != nil {
			t.Fatalf("t2 starts from t1's merged work: %v", err)
		}
	}, "completed", "")
}

func TestAMemberWithoutACopyCannotGoOn(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	c := newGitCopies(t, h)
	c.noGive["s2"] = true
	m := moduleWith(t, h, Options{Copies: c})
	room := openTestRoom(t, h, m, "s1", "s2")
	r := roomNow(t, m, room.ID)
	if !strings.Contains(r.Members[1].Trouble, "its own copy could not be made") || r.Members[0].Trouble != "" {
		t.Fatalf("the member whose copy failed says why: %+v", r.Members)
	}
}

func TestEachOnTheirOwnAndSharedFoldersHaveNoCopies(t *testing.T) {
	h := newFakeHost(t, "s1")
	c := newGitCopies(t, h)
	m := moduleWith(t, h, Options{Copies: c})
	if _, err := m.Open(context.Background(), OpenOptions{ProjectID: "p", Title: "Q", Goal: "Q", Mode: agentproto.RoomModeEach, Files: agentproto.RoomFilesOwn, Members: []MemberSpec{{SessionID: "s1", Agent: "codex"}}}); err == nil {
		t.Fatalf("Each on their own changes no files, so it has no copies")
	}
	room, err := m.Open(context.Background(), OpenOptions{ProjectID: "p", Title: "Q", Goal: "Q", Files: agentproto.RoomFilesShared, Members: []MemberSpec{{SessionID: "s1", Agent: "codex"}}})
	if err != nil || room.Files != agentproto.RoomFilesShared || room.Branch != "" || h.session("s1").WorktreePath != "" {
		t.Fatalf("a shared folder makes no branch and no copy: %+v %v", room, err)
	}
	if _, err := m.Diff(context.Background(), room.ID); err == nil {
		t.Fatalf("a shared folder has no branch to compare")
	}
}

func TestASharedFolderRecordsWhatATaskChanged(t *testing.T) {
	h := newFakeHost(t, "s1")
	h.root = t.TempDir()
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1")
	mustNext(t, h, "s1")
	turnOutcome(t, h, m, "s1", func(string) {
		_, _ = m.AddTasks(context.Background(), room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Fix", Changes: []string{"x", "web", "old.go"}}})
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
	}, agentsvc.TurnOutcome{
		Status: "completed",
		// The session's touched files include earlier turns': not this task's.
		TouchedFiles: []string{"earlier.go"},
		TurnItems: []agentproto.TurnItem{
			{Kind: "file_change", Changes: []agentproto.FileChangeMeta{
				{Path: filepath.Join(h.root, "x", "y.go")},
				{Path: "old.go", MovePath: filepath.Join(h.root, "web", "app.ts")},
				{Path: "/elsewhere/outside.go"},
			}},
			{Kind: "command", Command: "rm z.go"},
		},
	})
	if got := taskNow(t, m, room.ID, "t1").Changed; !slices.Equal(got, []string{"old.go", "web/app.ts", "x/y.go"}) {
		t.Fatalf("the files the turn's edits changed, inside the project: %v", got)
	}
	// One turn finishes two tasks one after the other: each edit goes to the
	// task held when it was made, finished in the same turn or not.
	edit := func(name string) agentproto.TurnItem {
		return agentproto.TurnItem{Kind: "file_change", Changes: []agentproto.FileChangeMeta{{Path: name}}}
	}
	items := []agentproto.TurnItem{edit("min.go"), edit("clamp.go")}
	stamp := func(i int) {
		time.Sleep(5 * time.Millisecond)
		items[i].CompletedAtMs = time.Now().UnixMilli()
		time.Sleep(5 * time.Millisecond)
	}
	drain(h)
	turnOutcome(t, h, m, "s1", func(string) {
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskFinish, Result: "fixed"})
		_, _ = m.AddTasks(context.Background(), room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Min", Changes: []string{"min.go"}}, {Title: "Clamp", Changes: []string{"clamp.go"}}})
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t2", Action: agentproto.RoomTaskTake})
		stamp(0)
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t2", Action: agentproto.RoomTaskFinish, Result: "Min"})
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t3", Action: agentproto.RoomTaskTake})
		stamp(1)
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t3", Action: agentproto.RoomTaskFinish, Result: "Clamp"})
	}, agentsvc.TurnOutcome{Status: "completed", TurnItems: items})
	if t2, t3 := taskNow(t, m, room.ID, "t2").Changed, taskNow(t, m, room.ID, "t3").Changed; !slices.Equal(t2, []string{"min.go"}) || !slices.Equal(t3, []string{"clamp.go"}) {
		t.Fatalf("each task has its own edits: %v %v", t2, t3)
	}
}

func TestAMemberNamesWhatATaskChangesInASharedFolder(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "s1")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1")
	if _, err := m.AddTasks(ctx, room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Min", Changes: []string{"min.go"}}, {Title: "Max"}}); err == nil || !strings.Contains(err.Error(), `"Max" names neither`) {
		t.Fatalf("a task that names no files is refused: %v", err)
	}
	if r := roomNow(t, m, room.ID); len(r.Tasks) != 0 {
		t.Fatalf("nothing of a refused add is kept: %+v", r.Tasks)
	}
	if _, err := m.AddTasks(ctx, room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Min", Changes: []string{"min.go"}}, {Title: "Read", ChangesNothing: true}}); err != nil {
		t.Fatal(err)
	}
	// The person may leave them out: such a task waits for the others.
	if _, err := m.AddTasks(ctx, room.ID, agentproto.RoomAuthorPerson, []agentproto.RoomTaskAdd{{Title: "Tidy"}}); err != nil {
		t.Fatal(err)
	}
}

func TestARemovedMemberStopsWorking(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "s1", "s2", "s3")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1", "s2", "s3")
	drain(h)
	// The person removes m2 while its turn runs: the turn is stopped, and
	// its end does not pause the room as a stop by the person.
	turn(t, h, m, "s2", func(string) {
		if err := m.PersonRemove(ctx, room.ID, "m2", ""); err != nil {
			t.Fatal(err)
		}
	}, "interrupted", "")
	// m3 rests: removing it stops nothing.
	if err := m.PersonRemove(ctx, room.ID, "m3", ""); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.stopped, []string{"s2"}) {
		t.Fatalf("only the working member's turn is stopped: %v", h.stopped)
	}
	if r := roomNow(t, m, room.ID); r.State == agentproto.RoomStatePaused {
		t.Fatalf("a removed member's stopped turn does not pause the room: %q", r.PausedWhy)
	}
}

func TestCheckCommandFindsChecks(t *testing.T) {
	for cmd, want := range map[string]string{
		"go test ./...":                          "go test ./...",
		`/bin/zsh -lc 'go test ./internal/...'`:  "go test ./internal/...",
		`bash -c "cd web && pnpm run test:unit"`: "cd web && pnpm run test:unit",
		"CI=1 go vet ./...":                      "go vet ./...",
		"./script/test.sh ./internal/room":       "./script/test.sh ./internal/room",
		"cargo clippy --all-targets":             "cargo clippy --all-targets",
		"python -m pytest -q":                    "python -m pytest -q",
		"rtk go test ./text":                     "go test ./text",
		"gofmt -w a.go && rtk go vet ./text":     "go vet ./text",
		"timeout 120 go test ./...":              "go test ./...",
		"env -i CI=1 time go test ./...":         "go test ./...",
		"go test ./a && go vet ./a":              "go test ./a && go vet ./a",
		"go test -run 'A|B' ./x":                 "go test -run 'A|B' ./x",
		"go test ./... 2>&1":                     "go test ./... 2>&1",
		"go test ./...;":                         "go test ./...",
		"go test ./... && echo ok":               "go test ./...",
		"set -o pipefail; go test ./... | tail":  "go test ./...",
		"rtk read go.mod":                        "",
		"pwd && rtk rg --files -g '*.go'":        "",
		"ls -la":                                 "",
		"git status":                             "",
		"cat go.mod | grep test":                 "",
		`/bin/zsh -lc "rg -n 'go test' docs"`:    "",
		"npx eslint src":                         "npx eslint src",
		"swift build -c release":                 "swift build -c release",
	} {
		if got, clear := checkCommand(cmd); got != want || !clear {
			t.Errorf("checkCommand(%q) = %q, %v; want %q", cmd, got, clear, want)
		}
	}
	// These may hide a failing check.
	for cmd, want := range map[string]string{
		"go test ./... | tail -20":      "go test ./...",
		"go test ./... 2>&1 | tail -20": "go test ./... 2>&1",
		"go test ./... || true":         "go test ./...",
		"go test ./...; echo done":      "go test ./...",
		"go test ./a\ngo test ./b":      "go test ./a && go test ./b",
	} {
		if got, clear := checkCommand(cmd); got != want || clear {
			t.Errorf("checkCommand(%q) = %q, %v; want %q, unclear", cmd, got, clear, want)
		}
	}
}

func command(cmd string, exit int32, output string) agentproto.TurnItem {
	return agentproto.TurnItem{Kind: "command", Command: cmd, ExitCode: &exit, Output: output}
}

func TestChecksAreRecordedAndTwoFailuresBringAFreshLook(t *testing.T) {
	h := newFakeHost(t, "s1", "s2", "s3")
	m := newModule(t, h)
	room, err := m.Open(context.Background(), OpenOptions{ProjectID: "p", Title: "Fix uploads", Goal: "Stop timeouts", Members: []MemberSpec{
		{SessionID: "s1", Agent: "codex"}, {SessionID: "s2", Agent: "codex"}, {SessionID: "s3", Agent: "kimi"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	mustNext(t, h, "s1")
	turnOutcome(t, h, m, "s1", func(string) {
		_, _ = m.AddTasks(context.Background(), room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Timeout", Changes: []string{"upload"}}})
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
	}, agentsvc.TurnOutcome{Status: "completed", TurnItems: []agentproto.TurnItem{
		command("ls", 0, ""),
		command(`/bin/zsh -lc 'go test ./...'`, 1, "--- FAIL: TestUpload (30.00s)\n    timeout"),
		command("go vet ./...", 0, ""),
		command(`/bin/zsh -lc 'go test ./...'`, 1, "--- FAIL: TestUpload (30.00s)\n    still a timeout"),
	}})
	t1 := taskNow(t, m, room.ID, "t1")
	if len(t1.Checks) != 3 || t1.Checks[0].Passed || !t1.Checks[1].Passed || t1.Checks[0].Command != "go test ./..." || !strings.Contains(t1.Checks[2].Output, "still a timeout") {
		t.Fatalf("what the turn ran is on the task, the shell and ls left out: %+v", t1.Checks)
	}
	if len(t1.Notes) != 1 || !strings.Contains(t1.Notes[0], "Kong asked") {
		t.Fatalf("the fresh look is noted on the task: %v", t1.Notes)
	}
	var helper fakeWake
	for _, w := range drainWakes(h) {
		if strings.Contains(w.prompt, "twice in a row") {
			helper = w
		}
	}
	if helper.sessionID != "s3" || !strings.Contains(helper.prompt, "still a timeout") {
		t.Fatalf("a member on another engine takes a fresh look, with the failing output: %+v", helper)
	}
	// It keeps failing: nobody else is brought in for the same task.
	turnOutcome(t, h, m, "s1", nil, agentsvc.TurnOutcome{Status: "completed", TurnItems: []agentproto.TurnItem{
		command("go test ./...", 1, "FAIL"),
		command("go test ./...", 1, "FAIL"),
	}})
	if notes := taskNow(t, m, room.ID, "t1").Notes; len(notes) != 1 {
		t.Fatalf("one fresh look per task: %v", notes)
	}
	for _, w := range drainWakes(h) {
		if strings.Contains(w.prompt, "twice in a row") {
			t.Fatalf("a second fresh look: %+v", w)
		}
	}
}

func drainWakes(h *fakeHost) []fakeWake {
	var out []fakeWake
	for {
		w, ok := h.next()
		if !ok {
			return out
		}
		out = append(out, w)
	}
}

func TestChecksFollowTheTaskAMemberIsOn(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "s1", "s2")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1", "s2")
	mustNext(t, h, "s1")
	turnOutcome(t, h, m, "s1", func(string) {
		_, _ = m.AddTasks(ctx, room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Slug", Changes: []string{"slug"}}, {Title: "Words", Changes: []string{"words"}}})
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t2", Action: agentproto.RoomTaskTake})
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t2", Action: agentproto.RoomTaskFinish, Result: "Words done"})
	}, agentsvc.TurnOutcome{Status: "completed", TurnItems: []agentproto.TurnItem{command("go test ./slug", 0, "")}})
	if t1, t2 := taskNow(t, m, room.ID, "t1"), taskNow(t, m, room.ID, "t2"); len(t1.Checks) != 1 || len(t2.Checks) != 0 {
		t.Fatalf("after finishing one task, what it runs is for the task it still holds: %+v %+v", t1.Checks, t2.Checks)
	}
	// It gives that one back too: what it runs then is for no task.
	turnOutcome(t, h, m, "s1", func(string) {
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskDrop, Reason: "stuck"})
	}, agentsvc.TurnOutcome{Status: "completed", TurnItems: []agentproto.TurnItem{command("go test ./slug", 1, "FAIL")}})
	if t1 := taskNow(t, m, room.ID, "t1"); len(t1.Checks) != 1 {
		t.Fatalf("a task given back gets no checks: %+v", t1.Checks)
	}
	// The person gives Slug to m2: m1's history no longer points at it.
	if err := m.PersonAssign(ctx, room.ID, "t1", "m2"); err != nil {
		t.Fatal(err)
	}
	drain(h)
	turnOutcome(t, h, m, "s2", nil, agentsvc.TurnOutcome{Status: "completed", TurnItems: []agentproto.TurnItem{command("go test ./slug", 0, "")}})
	if t1 := taskNow(t, m, room.ID, "t1"); len(t1.Checks) != 2 || t1.Checks[1].Member != "m2" {
		t.Fatalf("the member a task was given to runs its checks: %+v", t1.Checks)
	}
}

func TestAMembersOwnPlanBecomesItsTaskSteps(t *testing.T) {
	h := newFakeHost(t, "s1")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1")
	ctx := context.Background()
	_, _ = m.AddTasks(ctx, room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Fix", Changes: []string{"fix"}}})
	mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
	plan := "Plan:\n- [x] Read the upload code\n- [-] Fix the timeout\n- [ ] Run the tests"
	if err := m.OnStepObserved(ctx, h.session("s1"), agentsvc.StepEvent{Kind: agentsvc.StepKindCommand, Output: plan}); err != nil {
		t.Fatal(err)
	}
	if got := taskNow(t, m, room.ID, "t1").Steps; len(got) != 0 {
		t.Fatalf("only a plan makes steps: %v", got)
	}
	if err := m.OnStepObserved(ctx, h.session("s1"), agentsvc.StepEvent{Kind: agentsvc.StepKindPlan, Output: plan}); err != nil {
		t.Fatal(err)
	}
	t1 := taskNow(t, m, room.ID, "t1")
	want := []agentproto.RoomStep{
		{Text: "Read the upload code", State: agentproto.RoomStepDone},
		{Text: "Fix the timeout", State: agentproto.RoomStepDoing},
		{Text: "Run the tests", State: agentproto.RoomStepPending},
	}
	if !slices.Equal(t1.Steps, want) || t1.Step != "Fix the timeout" {
		t.Fatalf("the plan is the task's steps: %+v %q", t1.Steps, t1.Step)
	}
}

func TestTheReviewGoesToWhoDidLeastOnAnotherEngineAndIsHandedOn(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "s1", "s2", "s3")
	m := newModule(t, h)
	room, err := m.Open(ctx, OpenOptions{ProjectID: "p", Title: "Fix uploads", Goal: "Stop timeouts", Members: []MemberSpec{
		{SessionID: "s1", Agent: "codex"}, {SessionID: "s2", Agent: "codex"}, {SessionID: "s3", Agent: "kimi"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	mustNext(t, h, "s1")
	turn(t, h, m, "s1", func(string) {
		_, _ = m.AddTasks(ctx, room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "One", Changes: []string{"one"}}, {Title: "Two", Changes: []string{"two"}}})
		for _, id := range []string{"t1", "t2"} {
			mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: id, Action: agentproto.RoomTaskTake})
			mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: id, Action: agentproto.RoomTaskFinish, Result: "Done " + id})
		}
	}, "completed", "")
	if r := roomNow(t, m, room.ID); r.State != agentproto.RoomStateReviewing || r.Reviewer != "m3" {
		t.Fatalf("m1 did both on codex: m3 on kimi reviews, got %s %q", r.State, r.Reviewer)
	}
	// m2 had an offer on its way; m3 is woken for the review.
	for _, sid := range drain(h) {
		turn(t, h, m, sid, func(brief string) {
			if sid == "s3" && !strings.Contains(brief, "you review the whole") {
				t.Fatalf("the reviewer is told:\n%s", brief)
			}
		}, "completed", "")
	}
	// m3 stopped once and was reminded; it stops again and the review goes on to m2.
	mustNext(t, h, "s3")
	turn(t, h, m, "s3", nil, "completed", "")
	if r := roomNow(t, m, room.ID); r.Reviewer != "m2" {
		t.Fatalf("after stopping twice the review is handed on to m2, got %q", r.Reviewer)
	}
	mustNext(t, h, "s2")
	turn(t, h, m, "s2", func(string) {
		// A follow-up takes the room out of its review.
		if _, err := m.AddTasks(ctx, room.ID, "m2", []agentproto.RoomTaskAdd{{Title: "Follow up", Changes: []string{"follow"}}}); err != nil {
			t.Fatal(err)
		}
		if r := roomNow(t, m, room.ID); r.State != agentproto.RoomStateWorking || r.Reviewer != "" {
			t.Fatalf("new work starts the review over: %s %q", r.State, r.Reviewer)
		}
		mustChange(t, m, room.ID, "m2", agentproto.RoomTaskChange{Task: "t3", Action: agentproto.RoomTaskTake})
		mustChange(t, m, room.ID, "m2", agentproto.RoomTaskChange{Task: "t3", Action: agentproto.RoomTaskFinish, Result: "Followed up"})
	}, "completed", "")
	r := roomNow(t, m, room.ID)
	if r.State != agentproto.RoomStateReviewing || r.Reviewer != "m3" {
		t.Fatalf("the new review starts afresh with the best reviewer: %s %q", r.State, r.Reviewer)
	}
	if _, err := m.FinishReview(ctx, room.ID, "m1", "Not mine"); !errors.Is(err, ErrDenied) {
		t.Fatalf("only the reviewer finishes: %v", err)
	}
}

func TestALoneReviewerGetsATurnForItsReview(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "s1")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1")
	mustNext(t, h, "s1")
	turn(t, h, m, "s1", func(string) {
		_, _ = m.AddTasks(ctx, room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "All of it", Changes: []string{"."}}})
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskFinish, Result: "Done"})
	}, "completed", "")
	// The turn that finished the last task is not a stop on the review.
	mustNext(t, h, "s1")
	turnOutcome(t, h, m, "s1", nil, agentsvc.TurnOutcome{Status: "completed", TurnItems: []agentproto.TurnItem{
		command("rtk go test ./...", 0, ""),
	}})
	if r := roomNow(t, m, room.ID); r.State != agentproto.RoomStateReviewing {
		t.Fatalf("one stop is reminded, not handed on: %s", r.State)
	} else if len(r.Checks) != 1 || r.Checks[0].Task != "" || r.Checks[0].Member != "m1" || len(r.Tasks[0].Checks) != 0 {
		t.Fatalf("what the reviewer runs is a check on the whole, not on its last task: %+v %+v", r.Checks, r.Tasks[0].Checks)
	}
	mustNext(t, h, "s1")
	turn(t, h, m, "s1", nil, "completed", "")
	r := roomNow(t, m, room.ID)
	if r.State != agentproto.RoomStatePaused || !strings.Contains(r.PausedWhy, "review") {
		t.Fatalf("with nobody left to review, the room waits for the person: %s %q", r.State, r.PausedWhy)
	}
	if _, ok := h.next(); ok {
		t.Fatalf("nobody is woken in a paused room")
	}
	// The person lets it go on: the review starts over.
	if err := m.Resume(ctx, room.ID); err != nil {
		t.Fatal(err)
	}
	if r := roomNow(t, m, room.ID); r.State != agentproto.RoomStateReviewing || r.Reviewer != "m1" {
		t.Fatalf("resuming hands the review out again: %s %q", r.State, r.Reviewer)
	}
	mustNext(t, h, "s1")
}

func TestEachOnTheirOwnKeepsAnswersApartUntilAllAreIn(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "s1", "s2")
	m := newModule(t, h)
	room, err := m.Open(ctx, OpenOptions{ProjectID: "p", Title: "Which database", Goal: "Pick the database for uploads", Mode: agentproto.RoomModeEach, Members: []MemberSpec{
		{SessionID: "s1", Agent: "codex"}, {SessionID: "s2", Agent: "kimi"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range room.Tasks {
		if task.State != agentproto.RoomTaskDoing || task.Holder != task.For || !task.ChangesNothing {
			t.Fatalf("every member holds its own answer from the start: %+v", task)
		}
	}
	h.mu.Lock()
	woken := len(h.pending)
	h.mu.Unlock()
	if woken != 2 {
		t.Fatalf("everybody starts at once: %d woken", woken)
	}
	mustNext(t, h, "s1")
	turn(t, h, m, "s1", func(string) {
		if err := m.Say(ctx, room.ID, "m1", agentproto.RoomSay{Text: "I think Postgres"}); !errors.Is(err, ErrDenied) {
			t.Fatalf("members do not talk before every answer is in: %v", err)
		}
		if err := m.Say(ctx, room.ID, "m1", agentproto.RoomSay{Text: "Do uploads need to survive a restart?", To: agentproto.RoomAuthorPerson}); err != nil {
			t.Fatalf("a member may still say things to the person: %v", err)
		}
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskFinish, Result: "Use Postgres.\nIt is already running."})
	}, "completed", "")
	mustNext(t, h, "s2")
	turn(t, h, m, "s2", func(brief string) {
		if strings.Contains(brief, "Postgres") {
			t.Fatalf("an answer is hidden from the others until all are in:\n%s", brief)
		}
		for _, args := range []string{`{"task":"t1"}`, `{}`} {
			if out := call(t, m, "s2", ToolRead, args); strings.Contains(fmt.Sprint(out), "Postgres") {
				t.Fatalf("room_read %s hides it too: %v", args, out)
			}
		}
		mustChange(t, m, room.ID, "m2", agentproto.RoomTaskChange{Task: "t2", Action: agentproto.RoomTaskFinish, Result: "Use SQLite.\nOne file, no server."})
	}, "completed", "")
	if r := roomNow(t, m, room.ID); r.State != agentproto.RoomStateReviewing || r.Reviewer != "m1" {
		t.Fatalf("the opener writes the one conclusion: %s %q", r.State, r.Reviewer)
	}
	mustNext(t, h, "s1")
	turnOutcome(t, h, m, "s1", func(brief string) {
		if !strings.Contains(brief, "write the one conclusion") || !strings.Contains(brief, "Use SQLite") || !strings.Contains(brief, "Use Postgres") {
			t.Fatalf("the opener sees every answer:\n%s", brief)
		}
		call(t, m, "s1", ToolTask, `{"action":"done","result":"Use Postgres.\nBoth work; Postgres is already running."}`)
	}, agentsvc.TurnOutcome{Status: "completed", TurnItems: []agentproto.TurnItem{command("go test ./db", 0, "")}})
	if r := roomNow(t, m, room.ID); r.State != agentproto.RoomStateFinished || !strings.HasPrefix(r.Conclusion, "Use Postgres") {
		t.Fatalf("the room finishes with the conclusion: %s %q", r.State, r.Conclusion)
	} else if len(r.Checks) != 1 || r.Checks[0].Command != "go test ./db" {
		t.Fatalf("a review turn that settles after the room finished still leaves its checks: %+v", r.Checks)
	}

	// The person asks everybody again: the conclusion waits for every answer.
	if err := m.Say(ctx, room.ID, agentproto.RoomAuthorPerson, agentproto.RoomSay{Text: "And for logs?", All: true}); err != nil {
		t.Fatal(err)
	}
	for _, sid := range []string{"s1", "s2"} {
		if r := roomNow(t, m, room.ID); r.State == agentproto.RoomStateReviewing {
			t.Fatalf("the review started before %s answered", sid)
		}
		mustNext(t, h, sid)
		turn(t, h, m, sid, nil, "completed", "Logs go to "+sid)
	}
	if r := roomNow(t, m, room.ID); r.State != agentproto.RoomStateReviewing {
		t.Fatalf("once everybody answered, the room is reviewed: %s", r.State)
	}
}

// fakeComputers says which computers are in reach.
type fakeComputers struct {
	mu    sync.Mutex
	reach map[string]bool
	// blocked says why a computer cannot hold a member, agents what each
	// has, "" for this one, and models what an agent offers there, by
	// "computer/agent".
	blocked map[string]string
	agents  map[string][]string
	models  map[string][]agentproto.ModelOption
}

func (c *fakeComputers) CannotHold(id string) string { return c.blocked[id] }

func (c *fakeComputers) Agents(_ context.Context, id string) ([]string, error) {
	return c.agents[id], nil
}

func (c *fakeComputers) Models(_ context.Context, id, agent string) ([]agentproto.ModelOption, error) {
	return c.models[id+"/"+agent], nil
}

func (c *fakeComputers) Resolve(ref string) (string, string, bool, error) {
	return ref, ref, ref == "", nil
}

func (c *fakeComputers) Reachable(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reach[id]
}

func (c *fakeComputers) set(id string, on bool) {
	c.mu.Lock()
	c.reach[id] = on
	c.mu.Unlock()
}

func TestAMemberWhoseComputerStaysAwayGivesItsWorkBack(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "s1", "s2")
	pcs := &fakeComputers{reach: map[string]bool{"win": true}}
	now := time.Unix(1_800_000_000, 0)
	var clock sync.Mutex
	m := moduleWith(t, h, Options{Computers: pcs, Now: func() time.Time { clock.Lock(); defer clock.Unlock(); return now }})
	advance := func(d time.Duration) { clock.Lock(); now = now.Add(d); clock.Unlock() }
	room, err := m.Open(ctx, OpenOptions{ProjectID: "p", Title: "Fix uploads", Goal: "Stop timeouts", Members: []MemberSpec{
		{SessionID: "s1", Agent: "codex"}, {SessionID: "s2", Agent: "codex", Computer: "win", ComputerName: "Magic"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	mustNext(t, h, "s1")
	turn(t, h, m, "s1", func(string) {
		_, _ = m.AddTasks(ctx, room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Windows side", Changes: []string{"win"}}})
	}, "completed", "")
	mustNext(t, h, "s2")
	turn(t, h, m, "s2", func(string) {
		mustChange(t, m, room.ID, "m2", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
	}, "completed", "")
	mustNext(t, h, "s2") // reminded of the task it holds

	// Its computer goes out of reach.
	pcs.set("win", false)
	_, _ = m.AddTasks(ctx, room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Mac side", Changes: []string{"mac"}}})
	if got := m.offerFor(room.ID, "m2"); got != "" {
		t.Fatalf("a member out of reach is offered nothing, got %s", got)
	}
	if got := m.offerFor(room.ID, "m1"); got != "t2" {
		t.Fatalf("the member in reach is, got %q", got)
	}
	mustNext(t, h, "s1")
	advance(29 * time.Minute)
	m.organize(ctx, room.ID, "")
	if t1 := taskNow(t, m, room.ID, "t1"); t1.Holder != "m2" {
		t.Fatalf("a short time away keeps the task: %+v", t1)
	}
	advance(2 * time.Minute)
	m.organize(ctx, room.ID, "")
	t1 := taskNow(t, m, room.ID, "t1")
	if t1.State != agentproto.RoomTaskOpen || !strings.Contains(t1.Reason, "out of reach") {
		t.Fatalf("after 30 minutes away the task goes back: %+v", t1)
	}
	if !slices.Contains(h.failed, "s2") {
		t.Fatalf("the asks waiting on the member fail")
	}

	// It comes back with a result for the task it no longer holds.
	pcs.set("win", true)
	note, late, err := m.changeTask(ctx, room.ID, "m2", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskFinish, Result: "Fixed the Windows path"})
	if err != nil || !late || !strings.Contains(note, "kept your result as a note") {
		t.Fatalf("a late result is kept, not lost: %q %v %v", note, late, err)
	}
	t1 = taskNow(t, m, room.ID, "t1")
	if t1.State == agentproto.RoomTaskDone || t1.Result != "" || !strings.Contains(strings.Join(t1.Notes, "\n"), "Fixed the Windows path") {
		t.Fatalf("the late result is a note, not the task's result: %+v", t1)
	}
}

func TestTheOpenerWorksInItsCopyFromItsNextTurn(t *testing.T) {
	h := newFakeHost(t, "lead")
	h.sessions["lead"].ProjectID = "p1"
	c := newGitCopies(t, h)
	m := moduleWith(t, h, Options{Copies: c})
	st := &starts{h: h}
	m.startMember = st.start
	turn(t, h, m, "lead", func(string) {
		out := call(t, m, "lead", ToolOpen, `{"title":"Fix login","goal":"Stop the login timeout","with":[{"agent":"claude"}]}`)
		res := fmt.Sprint(out["result"])
		if !strings.Contains(res, "kong/room-") || !strings.Contains(res, "not in your own copy") || !strings.Contains(res, "End your turn now") {
			t.Fatalf("the opener is told the room's branch and to end this turn: %v", out)
		}
	}, "completed", "")
	if h.session("lead").WorktreePath == "" || h.session("started-1").WorktreePath == "" {
		t.Fatalf("the opener and the member Kong started both have copies")
	}
	w := mustNext(t, h, "lead")
	if !strings.Contains(w.prompt, "its tools are yours now, and you work in your own copy") {
		t.Fatalf("the opener's next turn goes on with the tools, in its copy: %q", w.prompt)
	}
	turn(t, h, m, "lead", func(brief string) {
		if !strings.Contains(brief, h.session("lead").WorktreePath) || !strings.Contains(brief, "You are the opener") {
			t.Fatalf("the brief names the copy and the opener's part:\n%s", brief)
		}
		if _, err := m.AddTasks(context.Background(), roomOfT(t, m, "lead"), "m1", []agentproto.RoomTaskAdd{{Title: "Part"}}); err != nil {
			t.Fatal(err)
		}
	}, "completed", "")
}

func TestAnOpenerInASharedFolderIsWokenWithTheRoomsTools(t *testing.T) {
	h := newFakeHost(t, "lead")
	h.sessions["lead"].ProjectID = "p1"
	m, _ := withStarter(t, h)
	turn(t, h, m, "lead", func(string) {
		out := call(t, m, "lead", ToolOpen, `{"title":"Fix login","goal":"Stop the login timeout","files":"shared","with":[{"agent":"claude"}]}`)
		if res := fmt.Sprint(out["result"]); !strings.Contains(res, "End your turn now") || strings.Contains(res, "own copy") {
			t.Fatalf("the opener is told to end this turn: %v", out)
		}
	}, "completed", "")
	if w := mustNext(t, h, "lead"); !strings.Contains(w.prompt, "its tools are yours now") || strings.Contains(w.prompt, "own copy") {
		t.Fatalf("the opener is woken with the tools: %q", w.prompt)
	}
	if _, more := h.next(); more {
		t.Fatalf("only the opener starts")
	}
}

func roomOfT(t *testing.T, m *Module, sessionID string) string {
	t.Helper()
	id, _, ok := m.RoomOf(sessionID)
	if !ok {
		t.Fatalf("%s is in no room", sessionID)
	}
	return id
}

// A member on another computer works in its copy through the folder it is
// in, so its brief names no path of the project's computer; and a reviewer
// whose copy could not move up to the room's work is told so instead of
// being told it did (docs/specs/hive.md 4.5, 4.9).
func TestAMemberElsewhereIsToldWhereItWorksAndWhenItsCopyIsBehind(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "s1", "s2")
	c := newGitCopies(t, h)
	pcs := &fakeComputers{reach: map[string]bool{"win": true}}
	m := moduleWith(t, h, Options{Copies: c, Computers: pcs})
	room, err := m.Open(ctx, OpenOptions{ProjectID: "p", Title: "Fix uploads", Goal: "Stop timeouts", Members: []MemberSpec{
		{SessionID: "s1", Agent: "codex"}, {SessionID: "s2", Agent: "kimi", Computer: "win", ComputerName: "Magic"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	d1, d2 := h.session("s1").WorktreePath, h.session("s2").WorktreePath
	// m2 left an edit of the same file in its copy, so it cannot move up.
	writeT(t, d2, "app.txt", "m2's stray edit\n")

	mustNext(t, h, "s1")
	turn(t, h, m, "s1", func(brief string) {
		if !strings.Contains(brief, "at "+d1) {
			t.Fatalf("a member on the project's computer is told where its copy is:\n%s", brief)
		}
		if _, err := m.AddTasks(ctx, room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Top", For: "m1", Changes: []string{"app.txt"}}}); err != nil {
			t.Fatal(err)
		}
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
		writeT(t, d1, "app.txt", "from m1\n")
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskFinish, Result: "Top is in"})
	}, "completed", "")
	if r := roomNow(t, m, room.ID); r.State != agentproto.RoomStateReviewing || r.Reviewer != "m2" {
		t.Fatalf("m2 on another engine reviews: %s %q", r.State, r.Reviewer)
	}
	seen := false
	for _, sid := range drain(h) {
		turn(t, h, m, sid, func(brief string) {
			if sid != "s2" {
				return
			}
			seen = true
			if strings.Contains(brief, d2) || !strings.Contains(brief, "the folder you work in, which is on the project's computer") {
				t.Fatalf("a member elsewhere is told it works in its folder, not a path of this computer:\n%s", brief)
			}
			if !strings.Contains(brief, "Kong could not move your copy up") || !strings.Contains(brief, "once you have brought the room's newest work into it") || strings.Contains(brief, "which Kong moved up") {
				t.Fatalf("the reviewer is told its copy is behind:\n%s", brief)
			}
		}, "completed", "")
	}
	if !seen {
		t.Fatal("the reviewer was not woken")
	}
	// Once its copy has moved up, the note is gone.
	gitT(t, d2, "checkout", "--", "app.txt")
	mustNext(t, h, "s2")
	turn(t, h, m, "s2", func(brief string) {
		if strings.Contains(brief, "Kong could not move your copy up") || !strings.Contains(brief, "which Kong moved up") {
			t.Fatalf("a copy that moved up is not reported behind:\n%s", brief)
		}
	}, "completed", "")
}

// workspaceExec is a workspace_exec call as an engine reports it: a member on
// another computer runs its commands on the project's computer with it.
func workspaceExec(tool, cmd string, exit int, output string) agentproto.TurnItem {
	args, _ := json.Marshal(map[string]any{"command": cmd})
	res, _ := json.Marshal(kongproto.WorkspaceExecOutput{ExitCode: exit, Output: output, DurationMs: 40})
	return agentproto.TurnItem{Kind: "mcp_tool", ToolName: tool, Status: "completed", Query: string(args), Text: string(res)}
}

func TestAMemberElsewhereChecksThroughWorkspaceExec(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "s1", "s2")
	m := newModule(t, h)
	room := openTestRoom(t, h, m, "s1", "s2")
	mustNext(t, h, "s1")
	cut := workspaceExec("workspace_exec", "go test ./slug", 1, "")
	cut.Text = `{"exit_code":1,"output":"--- FAIL: TestSlug` // cut in the middle by the item's size limit
	turnOutcome(t, h, m, "s1", func(string) {
		_, _ = m.AddTasks(ctx, room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Slug", Changes: []string{"slug"}}})
		mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
	}, agentsvc.TurnOutcome{Status: "completed", TurnItems: []agentproto.TurnItem{
		workspaceExec("workspace_exec", "go test ./slug", 0, "ok"),
		workspaceExec("mcp__kong__workspace_exec", "go vet ./slug", 1, "slug.go:3: unreachable code"),
		cut,
		{Kind: "mcp_tool", ToolName: "workspace_exec", Status: "failed", Query: `{"command":"go test ./x"}`, Text: "workspace host is offline"},
		{Kind: "mcp_tool", ToolName: "workspace_search", Status: "completed", Query: `{"query":"go test"}`, Text: `{"exit_code":0}`},
	}})
	checks := taskNow(t, m, room.ID, "t1").Checks
	if len(checks) != 3 {
		t.Fatalf("each finished workspace_exec of a check is one, and nothing else is: %+v", checks)
	}
	if !checks[0].Passed || checks[0].Command != "go test ./slug" {
		t.Fatalf("a passing check: %+v", checks[0])
	}
	if checks[1].Passed || checks[1].Command != "go vet ./slug" || !strings.Contains(checks[1].Output, "unreachable code") {
		t.Fatalf("another engine's name for the tool, failing, with its output: %+v", checks[1])
	}
	if checks[2].Passed {
		t.Fatalf("a result cut short still tells its exit code: %+v", checks[2])
	}
}

// TestEveryChangeToARoomIsHeard checks that the app is told about each room
// whose records grew (docs/specs/hive.md 7), so it never polls.
func TestEveryChangeToARoomIsHeard(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	var heard []string
	m := moduleWith(t, h, Options{OnChanged: func(id string) { heard = append(heard, id) }})
	ctx := context.Background()
	room, err := m.Open(ctx, OpenOptions{ProjectID: "p", Title: "Q", Goal: "Q", Files: agentproto.RoomFilesShared, Members: []MemberSpec{{SessionID: "s1", Agent: "codex"}, {SessionID: "s2", Agent: "codex"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(heard) == 0 || heard[len(heard)-1] != room.ID {
		t.Fatalf("opening the room was heard as %v", heard)
	}
	n := len(heard)
	if err := m.PersonSay(ctx, room.ID, "", agentproto.RoomSay{Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if len(heard) != n+1 || heard[n] != room.ID {
		t.Fatalf("the person's message was heard as %v", heard[n:])
	}
	if err := m.PersonSay(ctx, room.ID, "", agentproto.RoomSay{}); err == nil || len(heard) != n+1 {
		t.Fatalf("a refused message was heard: %v %v", err, heard[n:])
	}
}
