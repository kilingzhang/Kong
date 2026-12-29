//go:build !ios && !android

package ledger

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/gitfacts"
	"kong/internal/codehost"
	"kong/internal/kongdb"
)

// bench is a ledger with real repositories, and what the tasks were told.
type bench struct {
	*Ledger
	t   *testing.T
	db  *kongdb.DB
	dir string
	// links are what each task links now, by resource.
	links    map[string]map[string]agentproto.ResourceLink
	folders  []string
	requests func(repo codehost.Repo, branch string) []agentproto.ResourceLink
	asked    int
	ahead    time.Duration
}

func newBench(t *testing.T) *bench {
	t.Helper()
	db, err := kongdb.OpenStateDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	b := &bench{t: t, db: db, links: map[string]map[string]agentproto.ResourceLink{}}
	b.dir = b.folder("app")
	b.git(b.dir, "init", "--quiet", "--initial-branch=main")
	b.write(b.dir, "README", "start")
	b.commit(b.dir, "start")
	b.open()
	return b
}

func (b *bench) folder(name string) string {
	dir, err := filepath.EvalSymlinks(b.t.TempDir())
	if err != nil {
		b.t.Fatal(err)
	}
	return filepath.Join(dir, name)
}

// open starts the ledger, as Kong does.
func (b *bench) open() {
	b.Ledger = New(Options{
		DB: b.db, Device: func() string { return "mac" }, Now: func() time.Time { return time.Now().Add(b.ahead) },
		Top: func(dir string) string {
			for ; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
				if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
					return dir
				}
			}
			return ""
		},
		Folders: func() []string { return b.folders },
		Title:   func(c Chat) string { return "Chat " + c.ID },
		Named: func(_ context.Context, message string) (refs []agentproto.IssueRef, asked bool) {
			_, ids, ok := strings.Cut(message, "for task ")
			for id := range strings.FieldsSeq(ids) {
				refs = append(refs, agentproto.IssueRef{Device: "mac", ID: id})
			}
			return refs, ok
		},
		Requests: func(_ context.Context, repo codehost.Repo, branch string) ([]agentproto.ResourceLink, error) {
			b.asked++
			if b.requests == nil {
				return nil, nil
			}
			return b.requests(repo, branch), nil
		},
		Pushed: func(string) {},
		Tell: func(ref agentproto.IssueRef, records ...agentproto.IssueRecord) {
			if b.links[ref.ID] == nil {
				b.links[ref.ID] = map[string]agentproto.ResourceLink{}
			}
			for _, r := range records {
				if r.Link != nil {
					b.links[ref.ID][r.Link.ID] = *r.Link
				} else {
					delete(b.links[ref.ID], r.Unlink.Resource.ID)
				}
			}
		},
		Report: func(step string, err error) { b.t.Errorf("%s: %v", step, err) },
	})
}

func (b *bench) git(dir string, args ...string) string {
	b.t.Helper()
	if args[0] == "init" || args[0] == "clone" {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			b.t.Fatal(err)
		}
		args = append(args, dir)
		dir = filepath.Dir(dir)
	}
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=a", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...).CombinedOutput()
	if err != nil {
		b.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (b *bench) write(dir, path, text string) {
	b.t.Helper()
	full := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) commit(dir, message string) string {
	b.git(dir, "add", "-A")
	b.git(dir, "commit", "--quiet", "-m", message)
	return b.git(dir, "rev-parse", "HEAD")
}

// edited has a chat write files and end its turn.
func (b *bench) edited(chat, issue, dir string, files map[string]string) {
	b.t.Helper()
	w := Work{Chat: Chat{"mac", chat}, TurnID: fmt.Sprintf("turn-%d", time.Now().UnixNano())}
	if issue != "" {
		w.Issue = agentproto.IssueRef{Device: "mac", ID: issue}
	}
	for path, text := range files {
		b.write(dir, path, text)
		w.Edits = append(w.Edits, agentproto.FileEdit{Path: filepath.Join(dir, path), AtMs: time.Now().UnixMilli()})
	}
	if _, err := b.Record(b.t.Context(), w); err != nil {
		b.t.Fatal(err)
	}
}

// nextSecond waits until Git writes another time.
func nextSecond() {
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(1010 * time.Millisecond)))
}

// linked checks what a task links: each resource with its files.
func (b *bench) linked(when, issue string, want map[string][]string) {
	b.t.Helper()
	got := b.links[issue]
	for id, l := range got {
		if files, ok := want[id]; !ok {
			b.t.Errorf("%s, %s links %s %s (%v)", when, issue, l.Kind, id, l.Files)
		} else if !slices.Equal(files, l.Files) {
			b.t.Errorf("%s, %s links %s with %v, want %v", when, issue, l.Kind, l.Files, files)
		}
	}
	for id, files := range want {
		if _, ok := got[id]; !ok {
			b.t.Errorf("%s, %s does not link %s with %v", when, issue, id, files)
		}
	}
}

// TestATurnThatOnlyCommits: what a turn commits that changed no files itself is
// seen at its end, also from another working folder of the repository.
func TestATurnThatOnlyCommits(t *testing.T) {
	b := newBench(t)
	b.edited("a", "t1", b.dir, map[string]string{"login.go": "1"})
	b.linked("before the commit", "t1", map[string][]string{b.dir: {"login.go"}})
	nextSecond()
	first := b.commit(b.dir, "Sign in")
	if err := b.Committed(t.Context(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	b.linked("after a turn elsewhere", "t1", map[string][]string{b.dir: {"login.go"}})
	if err := b.Committed(t.Context(), b.dir); err != nil {
		t.Fatal(err)
	}
	b.linked("after the turn", "t1", map[string][]string{first: {"login.go"}})
}

// TestTwoChatsOneCommit: a commit with the work of two chats in one folder
// belongs to both of their tasks, and keeps to them when it is rewritten.
func TestTwoChatsOneCommit(t *testing.T) {
	b := newBench(t)
	b.edited("a", "t1", b.dir, map[string]string{"login.go": "1", "shared.go": "1"})
	b.edited("b", "t2", b.dir, map[string]string{"logout.go": "1", "shared.go": "12"})
	b.linked("before a commit", "t1", map[string][]string{b.dir: {"login.go", "shared.go"}})
	b.linked("before a commit", "t2", map[string][]string{b.dir: {"logout.go", "shared.go"}})
	if l := b.links["t1"][b.dir]; l.State != agentproto.SeenUncommitted || l.Kind != agentproto.ResourceWorktree || !slices.Equal(l.Via, []string{"mac/a"}) {
		t.Errorf("what is not committed is linked as %+v", l)
	}

	nextSecond()
	first := b.commit(b.dir, "Work of two")
	b.Look(t.Context())
	b.linked("after the commit", "t1", map[string][]string{first: {"login.go", "shared.go"}})
	b.linked("after the commit", "t2", map[string][]string{first: {"logout.go", "shared.go"}})
	l := b.links["t1"][first]
	if l.Relation != agentproto.RelationProduced || l.From != agentproto.LinkFromFact || l.Title != "Work of two" || l.Why != `the chat "Chat a" changed 2 of its files` {
		t.Errorf("the commit is linked as %+v", l)
	}
	// The second chat went over the shared file after the first.
	if !slices.Equal(l.ChangedSince, []string{"shared.go"}) || len(b.links["t2"][first].ChangedSince) != 0 {
		t.Errorf("changed since: %v and %v", l.ChangedSince, b.links["t2"][first].ChangedSince)
	}

	b.git(b.dir, "commit", "--quiet", "--amend", "-m", "Reworded")
	amended := b.git(b.dir, "rev-parse", "HEAD")
	b.Look(t.Context())
	b.linked("after an amend", "t1", map[string][]string{amended: {"login.go", "shared.go"}})
	b.linked("after an amend", "t2", map[string][]string{amended: {"logout.go", "shared.go"}})

	// Another commit, and both squashed into one.
	b.edited("a", "t1", b.dir, map[string]string{"login.go": "2"})
	b.commit(b.dir, "More")
	b.Look(t.Context())
	nextSecond()
	b.git(b.dir, "reset", "--quiet", "--soft", "HEAD~2")
	squashed := b.commit(b.dir, "All in one")
	b.Look(t.Context())
	b.linked("after a squash", "t1", map[string][]string{squashed: {"login.go", "shared.go"}})
	b.linked("after a squash", "t2", map[string][]string{squashed: {"logout.go", "shared.go"}})
	b.Look(t.Context())
	b.linked("after another look", "t1", map[string][]string{squashed: {"login.go", "shared.go"}})
}

// TestRebased: a rebase replaces the commits of a branch, and what came in with
// it belongs to nobody here.
func TestRebased(t *testing.T) {
	b := newBench(t)
	b.git(b.dir, "checkout", "--quiet", "-b", "fix")
	b.edited("a", "t1", b.dir, map[string]string{"a.go": "1"})
	one := b.commit(b.dir, "one")
	b.edited("a", "t1", b.dir, map[string]string{"b.go": "1"})
	two := b.commit(b.dir, "two")
	b.Look(t.Context())
	b.linked("before", "t1", map[string][]string{one: {"a.go"}, two: {"b.go"}})

	b.git(b.dir, "checkout", "--quiet", "main")
	b.write(b.dir, "c.go", "by hand")
	b.commit(b.dir, "by hand")
	b.git(b.dir, "checkout", "--quiet", "fix")
	b.git(b.dir, "rebase", "--quiet", "main")
	b.Look(t.Context())
	b.linked("after the rebase", "t1", map[string][]string{b.git(b.dir, "rev-parse", "HEAD~1"): {"a.go"}, b.git(b.dir, "rev-parse", "HEAD"): {"b.go"}})
}

// TestWentOverByHand: the user changes a file again before they commit it.
func TestWentOverByHand(t *testing.T) {
	b := newBench(t)
	b.edited("a", "t1", b.dir, map[string]string{"a.go": "1", "b.go": "1"})
	b.write(b.dir, "a.go", "by hand")
	nextSecond()
	made := b.commit(b.dir, "both")
	// Kong did not run then.
	b.open()
	b.Look(t.Context())
	b.linked("after the commit", "t1", map[string][]string{made: {"a.go", "b.go"}})
	if l := b.links["t1"][made]; !slices.Equal(l.ChangedSince, []string{"a.go"}) {
		t.Errorf("changed since: %v", l.ChangedSince)
	}
}

// TestCommitDuringATurn: a look in the middle of a turn does not know yet what
// the turn changed. The end of the turn finds the commit all the same.
func TestCommitDuringATurn(t *testing.T) {
	b := newBench(t)
	b.folders = []string{b.dir}
	b.Look(t.Context())
	path := filepath.Join(b.dir, "a.go")
	first := time.Now().UnixMilli()
	b.write(b.dir, "a.go", "1")
	nextSecond()
	made := b.commit(b.dir, "in the turn")
	b.Look(t.Context())
	nextSecond()
	b.write(b.dir, "a.go", "2")
	if _, err := b.Record(t.Context(), Work{
		Chat: Chat{"mac", "a"}, TurnID: "turn", Issue: agentproto.IssueRef{Device: "mac", ID: "t1"},
		Edits: []agentproto.FileEdit{{Path: path, AtMs: first}, {Path: path, AtMs: time.Now().UnixMilli()}},
	}); err != nil {
		t.Fatal(err)
	}
	b.linked("after the turn", "t1", map[string][]string{made: {"a.go"}, b.dir: {"a.go"}})
	if l := b.links["t1"][made]; len(l.ChangedSince) != 0 {
		t.Errorf("nobody went over %v", l.ChangedSince)
	}
}

// TestPulledWork: a commit somebody else made of the same file is theirs, and
// the squashed copy of the chat's own work is found when it comes back.
func TestPulledWork(t *testing.T) {
	b := newBench(t)
	hub, mate := b.folder("hub.git"), b.folder("mate")
	b.git(hub, "init", "--quiet", "--bare", "--initial-branch=main")
	b.git(b.dir, "remote", "add", "origin", hub)
	b.git(b.dir, "push", "--quiet", "-u", "origin", "main")
	b.git(b.dir, "remote", "set-head", "origin", "main")
	b.git(mate, "clone", "--quiet", hub)

	b.edited("a", "t1", b.dir, map[string]string{"a.go": "ours"})
	b.git(b.dir, "stash", "--quiet", "--include-untracked")
	b.write(mate, "a.go", "theirs")
	b.commit(mate, "theirs")
	b.git(mate, "push", "--quiet")
	b.git(b.dir, "pull", "--quiet", "--ff-only")
	b.Look(t.Context())
	for id, l := range b.links["t1"] {
		if l.Kind == agentproto.ResourceCommit {
			t.Errorf("a commit of somebody else is linked: %s", id)
		}
	}

	b.git(b.dir, "checkout", "--quiet", "-b", "fix")
	b.edited("a", "t1", b.dir, map[string]string{"a.go": "ours again", "b.go": "1"})
	own := b.commit(b.dir, "ours")
	b.git(b.dir, "push", "--quiet", "origin", "fix")
	b.git(mate, "fetch", "--quiet")
	b.git(mate, "merge", "--quiet", "--squash", "origin/fix")
	squashed := b.commit(mate, "ours (#1)")
	b.git(mate, "push", "--quiet", "origin", "main")
	b.git(b.dir, "fetch", "--quiet")
	b.Look(t.Context())
	b.linked("after the squash merge", "t1", map[string][]string{own: {"a.go", "b.go"}, squashed: {"a.go", "b.go"}})
}

// TestOwnWorktree: in a chat's own working folder everything a turn changed
// counts, also what a command wrote, but not what came in from elsewhere.
func TestOwnWorktree(t *testing.T) {
	b := newBench(t)
	wt := b.folder("wt")
	b.git(b.dir, "worktree", "add", "--quiet", "-b", "fix", wt)
	b.write(b.dir, "main.go", "1")
	b.commit(b.dir, "on main")

	started := time.Now().UnixMilli()
	b.write(wt, "generated.go", "1")
	made := b.commit(wt, "generated")
	b.git(wt, "merge", "--quiet", "--no-edit", "main")
	b.write(wt, "later.go", "1")
	if _, err := b.Record(t.Context(), Work{
		Chat: Chat{"mac", "a"}, TurnID: "turn", Issue: agentproto.IssueRef{Device: "mac", ID: "t1"},
		Folder: wt, Changed: []string{"generated.go", "main.go", "later.go"}, StartedMs: started,
	}); err != nil {
		t.Fatal(err)
	}
	b.linked("after the turn", "t1", map[string][]string{made: {"generated.go"}, wt: {"later.go"}})

	// The same path in another working folder is another piece of work.
	b.write(b.dir, "later.go", "by hand, on main")
	b.commit(b.dir, "by hand")
	b.Look(t.Context())
	b.linked("after a commit elsewhere", "t1", map[string][]string{made: {"generated.go"}, wt: {"later.go"}})

	// The working folder is removed with what was not committed.
	b.git(b.dir, "worktree", "remove", "--force", wt)
	b.ahead = recheckEvery
	b.Look(t.Context())
	b.linked("without the folder", "t1", map[string][]string{made: {"generated.go"}})
}

// TestClaimedLater: a chat gets its task after it worked and committed. The
// commits follow, and an undo takes them back.
func TestClaimedLater(t *testing.T) {
	b := newBench(t)
	b.edited("a", "", b.dir, map[string]string{"a.go": "1"})
	one := b.commit(b.dir, "one")
	b.Look(t.Context())
	if len(b.links) != 0 {
		t.Fatalf("without a task, %v is linked", b.links)
	}
	time.Sleep(5 * time.Millisecond)
	second := time.Now().UnixMilli()
	b.edited("a", "", b.dir, map[string]string{"b.go": "1"})
	two := b.commit(b.dir, "two")
	b.edited("a", "", b.dir, map[string]string{"c.go": "1"})

	t1, t2 := agentproto.IssueRef{Device: "mac", ID: "t1"}, agentproto.IssueRef{Device: "mac", ID: "t2"}
	claim := func(c agentproto.IssueClaim) {
		t.Helper()
		if err := b.Claim(t.Context(), Chat{"mac", "a"}, c); err != nil {
			t.Fatal(err)
		}
	}
	claim(agentproto.IssueClaim{Issue: t1})
	b.linked("after the claim", "t1", map[string][]string{one: {"a.go"}, two: {"b.go"}, b.dir: {"c.go"}})
	claim(agentproto.IssueClaim{Issue: t2, FromMs: second})
	b.linked("after the second part went to another task", "t1", map[string][]string{one: {"a.go"}})
	b.linked("after the second part went to another task", "t2", map[string][]string{two: {"b.go"}, b.dir: {"c.go"}})
	claim(agentproto.IssueClaim{Issue: t2, Undo: true})
	b.linked("after undo", "t2", map[string][]string{})
	b.linked("after undo", "t1", map[string][]string{one: {"a.go"}})
	rows, err := b.Of(Chat{"mac", "a"})
	if err != nil || len(rows) != 3 || rows[1].IssueID != "" || rows[1].CommitID != two {
		t.Errorf("the ledger holds %+v, %v", rows, err)
	}

	// A commit the user took out stays out, and a stretch can be for no task.
	claim(agentproto.IssueClaim{Issue: t2, Except: []string{one}})
	b.linked("without the first commit", "t2", map[string][]string{two: {"b.go"}, b.dir: {"c.go"}})
	b.linked("without the first commit", "t1", map[string][]string{})
	claim(agentproto.IssueClaim{FromMs: second})
	b.linked("for no task", "t2", map[string][]string{})

	commits, err := b.Commits(t.Context(), Chat{"mac", "a"})
	if err != nil || len(commits) != 2 || commits[0].Link.ID != one || commits[1].Link.ID != two || commits[1].Link.Title != "two" ||
		!slices.Equal(commits[1].Link.Files, []string{"b.go"}) || len(commits[1].Changed) != 1 || commits[1].Changed[0] < second {
		t.Errorf("the commits of the chat are %+v, %v", commits, err)
	}
}

// TestNamedInTheMessage: a commit without any chat's work names its task.
func TestNamedInTheMessage(t *testing.T) {
	b := newBench(t)
	b.folders = []string{b.dir}
	b.Look(t.Context())
	b.write(b.dir, "a.go", "by hand")
	made := b.commit(b.dir, "Fix it\n\nfor task t1 t2")
	b.Look(t.Context())
	b.linked("after the commit", "t1", map[string][]string{made: nil})
	b.linked("after the commit", "t2", map[string][]string{made: nil})
	if l := b.links["t1"][made]; l.Why != "its message names the task" {
		t.Errorf("the reason is %q", l.Why)
	}
}

// TestRequestOfABranch: the request of a pushed branch is found also when it is
// opened later, and Kong does not ask all the time.
func TestRequestOfABranch(t *testing.T) {
	b := newBench(t)
	hub := b.folder("hub.git")
	b.git(hub, "init", "--quiet", "--bare", "--initial-branch=main")
	b.git(b.dir, "remote", "add", "origin", hub)
	b.git(b.dir, "push", "--quiet", "-u", "origin", "main")
	b.git(b.dir, "remote", "set-head", "origin", "main")
	// Kong reads the address of the code host; Git goes to the folder.
	b.git(b.dir, "config", "remote.origin.pushurl", hub)
	b.git(b.dir, "remote", "set-url", "origin", "https://github.com/acme/app.git")
	b.git(b.dir, "remote", "set-url", "--push", "origin", hub)

	b.edited("a", "t1", b.dir, map[string]string{"a.go": "1"})
	b.commit(b.dir, "on main")
	b.git(b.dir, "push", "--quiet", "origin", "main")
	b.Look(t.Context())
	if b.asked != 0 {
		t.Error("Kong asks for the request of the main branch")
	}
	b.git(b.dir, "checkout", "--quiet", "-b", "fix/token")
	b.edited("b", "t2", b.dir, map[string]string{"b.go": "1"})
	made := b.commit(b.dir, "fix")
	b.git(b.dir, "push", "--quiet", "origin", "fix/token")
	b.Look(t.Context())
	b.Look(t.Context())
	if b.asked != 1 {
		t.Errorf("asked %d times in a row", b.asked)
	}
	const address = "https://github.com/acme/app/pull/7"
	b.requests = func(repo codehost.Repo, branch string) []agentproto.ResourceLink {
		if repo.Path != "acme/app" || branch != "fix/token" {
			t.Errorf("asked for %v %s", repo, branch)
		}
		return []agentproto.ResourceLink{
			{Resource: agentproto.Resource{Kind: agentproto.ResourceRequest, ID: address}, ResourceSeen: agentproto.ResourceSeen{Number: 7, State: agentproto.SeenOpen}},
			{Resource: agentproto.Resource{Kind: agentproto.ResourceRequest, ID: "https://github.com/acme/app/pull/3"}, ResourceSeen: agentproto.ResourceSeen{Number: 3, State: agentproto.SeenClosed}},
		}
	}
	b.open() // also after a restart
	b.ahead = 5 * time.Minute
	b.Look(t.Context())
	b.linked("after the request was opened", "t2", map[string][]string{made: {"b.go"}, address: nil})
	if l := b.links["t2"][address]; l.Relation != agentproto.RelationProduced || !slices.Equal(l.Via, []string{"mac/b"}) {
		t.Errorf("the request is linked as %+v", l)
	}
	for id := range b.links["t1"] {
		if id == address {
			t.Error("the request belongs to the task whose commit is on main")
		}
	}
	asked := b.asked
	b.ahead = 24 * time.Hour
	b.Look(t.Context())
	if b.asked != asked {
		t.Error("Kong asks again for a request it knows")
	}

	// A chat that gets its task only now gets the request as well.
	if err := b.Claim(t.Context(), Chat{"mac", "b"}, agentproto.IssueClaim{Issue: agentproto.IssueRef{Device: "mac", ID: "t3"}}); err != nil {
		t.Fatal(err)
	}
	b.Ask(t.Context(), true)
	b.linked("after the claim", "t3", map[string][]string{made: {"b.go"}, address: nil})
}

// TestEditsOutsideARepository are no work for the ledger, and nothing it stops
// at.
func TestEditsOutsideARepository(t *testing.T) {
	b := newBench(t)
	other := b.folder("plain")
	b.edited("a", "t1", other, map[string]string{"notes.md": "1"})
	if rows, err := b.Of(Chat{"mac", "a"}); err != nil || len(rows) != 0 {
		t.Errorf("the ledger holds %+v, %v", rows, err)
	}
	if _, err := gitfacts.Open(t.Context(), other); err == nil {
		t.Error("the folder is a repository")
	}
}

// TestThroughALink: a project opened through a link to its folder is the same
// project, also for a file whose folder is deleted.
func TestThroughALink(t *testing.T) {
	b := newBench(t)
	b.write(b.dir, "old/a.go", "1")
	b.commit(b.dir, "old")
	link := b.folder("link")
	if err := os.Symlink(b.dir, link); err != nil {
		t.Fatal(err)
	}
	b.edited("a", "t1", link, map[string]string{"b.go": "1"})
	if err := os.RemoveAll(filepath.Join(b.dir, "old")); err != nil {
		t.Fatal(err)
	}
	gone := agentproto.FileEdit{Path: filepath.Join(link, "old", "a.go"), AtMs: time.Now().UnixMilli()}
	if _, err := b.Record(t.Context(), Work{Chat: Chat{"mac", "a"}, TurnID: "2", Issue: agentproto.IssueRef{Device: "mac", ID: "t1"}, Edits: []agentproto.FileEdit{gone}}); err != nil {
		t.Fatal(err)
	}
	b.linked("before the commit", "t1", map[string][]string{b.dir: {"b.go", "old/a.go"}})
}
