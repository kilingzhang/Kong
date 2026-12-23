//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/filehistory"
)

// fileChat is a chat whose turns change files in a worktree.
type fileChat struct {
	t       *testing.T
	state   string
	root    string
	project agentproto.Project
	svc     *Service
	// disk is the computer with the worktree. It is svc, unless the chat lives
	// on another one.
	disk *Service
	lent bool
	// between stands between the two computers, to break things. It returns
	// whether the answer gets lost.
	between    func(do string) (lost bool, err error)
	sess       agentproto.Session
	clock      int64
	beforeTurn map[string]map[string]string
}

// eachFileChat runs a test with the chat on the computer that has the worktree,
// and on another one.
func eachFileChat(t *testing.T, test func(t *testing.T, c *fileChat)) {
	t.Run("here", func(t *testing.T) { t.Parallel(); test(t, newFileChat(t)) })
	t.Run("elsewhere", func(t *testing.T) { t.Parallel(); test(t, newLentFileChat(t)) })
}

func newFileChat(t *testing.T) *fileChat     { return makeFileChat(t, false) }
func newLentFileChat(t *testing.T) *fileChat { return makeFileChat(t, true) }

func makeFileChat(t *testing.T, lent bool) *fileChat {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := &fileChat{t: t, lent: lent, state: filepath.Join(base, "state"), root: filepath.Join(base, "tree"), clock: 1000, beforeTurn: map[string]map[string]string{}}
	repo := filepath.Join(base, "project")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	c.git(repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.git(repo, "add", "-A")
	c.git(repo, "commit", "-qm", "first")
	c.git(repo, "worktree", "add", "-q", "-b", "work", c.root)
	c.open()
	t.Cleanup(func() { _ = c.svc.Close(); _ = c.disk.Close() })
	if c.project, _, err = c.disk.AddProject("proj", repo); err != nil {
		t.Fatal(err)
	}
	c.sess = c.session(true)
	return c
}

func (c *fileChat) open() {
	c.t.Helper()
	svc, err := New(Options{StateDir: c.state})
	if err != nil {
		c.t.Fatal(err)
	}
	c.svc, c.disk = svc, svc
	if c.lent {
		if c.svc, err = New(Options{StateDir: c.state + "-chat"}); err != nil {
			c.t.Fatal(err)
		}
		c.link()
	}
}

// link connects the chat's computer with the one that has the worktree.
func (c *fileChat) link() {
	c.svc.SetAttachedWorkspaceHooks(AttachedWorkspaceHooks{
		MountPath: func(_, sessionID, name string) string { return filepath.Join(c.state+"-mounts", sessionID, name) },
		Borrow: func(context.Context, string, agentproto.AttachWorkspaceInput) (BorrowedFolder, error) {
			return BorrowedFolder{}, ErrPeerOffline
		},
		ProjectOn: func(context.Context, string, string) (agentproto.Project, error) {
			return agentproto.NewProjectReference(c.project, "disk", ""), nil
		},
		Files: func(ctx context.Context, device string, in agentproto.WorkspaceFilesInput) (agentproto.WorkspaceFilesOutput, error) {
			if device != "disk" {
				return agentproto.WorkspaceFilesOutput{}, ErrPeerOffline
			}
			lost := false
			if c.between != nil {
				var err error
				if lost, err = c.between(in.Do); err != nil {
					return agentproto.WorkspaceFilesOutput{}, err
				}
			}
			in.Chat.ChatHost = "chat"
			out, err := c.disk.WorkspaceFilesFor(ctx, in)
			if lost {
				return agentproto.WorkspaceFilesOutput{}, errors.New("the link broke")
			}
			return out, err
		},
	})
	c.svc.PeerConnected("disk")
	c.idle()
}

// idle waits for the records of both computers.
func (c *fileChat) idle() {
	c.svc.sched.schedWG.Wait()
	c.disk.sched.schedWG.Wait()
}

func (c *fileChat) reopen() {
	c.t.Helper()
	if err := c.svc.Close(); err != nil {
		c.t.Fatal(err)
	}
	if c.lent {
		if err := c.disk.Close(); err != nil {
			c.t.Fatal(err)
		}
	}
	c.open()
}

func (c *fileChat) git(dir string, args ...string) {
	c.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		c.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func (c *fileChat) session(inWorktree bool) agentproto.Session {
	c.t.Helper()
	opts := agentproto.CreateSessionOptions{ProjectID: c.project.ID, Engine: agentproto.EngineOpenCode}
	if c.lent {
		opts.ProjectHost = "disk"
	}
	sess, _, err := c.svc.CreateSessionWithOptions(opts)
	if err != nil {
		c.t.Fatal(err)
	}
	sess, _, err = c.svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:opencode", "oc-"+st.ID, 1000)
		if st.WorktreePath = ""; inWorktree {
			st.WorktreePath = c.root
		}
	})
	if err != nil {
		c.t.Fatal(err)
	}
	if c.lent {
		in := c.svc.loanRequest(sess, "")
		in.ChatHost = "chat"
		if _, err := c.disk.LendWorkspace(c.t.Context(), in); err != nil {
			c.t.Fatal(err)
		}
	}
	return sess
}

// turn runs one turn of a session that writes the files given as path, text.
// An empty text deletes the file.
func (c *fileChat) turn(sess agentproto.Session, id string, files ...string) {
	c.t.Helper()
	c.beforeTurn[id] = c.files()
	c.svc.finishTurnStart(sess.ID, c.svc.beginTurnStart(sess.ID), id)
	c.write(files...)
	c.clock += 1000
	hist := c.svc.loadLocalHistory(LocalHistoryNamespaceACP, sess.ID)
	hist.ThreadID = sess.ActiveNativeThreadID()
	hist.Turns = append(hist.Turns, agentproto.HydrateTurn{TurnID: id, Status: "completed", StartedAtMs: c.clock,
		Anchor: &agentproto.NativeAnchor{ThreadID: hist.ThreadID, Start: id},
		Items:  []agentproto.TurnItem{{ID: "u-" + id, Kind: "user", Text: id, StartedAtMs: c.clock}}})
	c.svc.saveLocalHistory(LocalHistoryNamespaceACP, sess.ID, hist)
	c.svc.completeTurnRuntime(sess.ID, id)
	c.idle()
	if _, _, err := c.svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) { st.MessageCount++ }); err != nil {
		c.t.Fatal(err)
	}
}

func (c *fileChat) write(files ...string) {
	c.t.Helper()
	for i := 0; i < len(files); i += 2 {
		path := filepath.Join(c.root, files[i])
		err := os.WriteFile(path, []byte(files[i+1]), 0o644)
		if files[i+1] == "" {
			err = os.Remove(path)
		}
		if err != nil {
			c.t.Fatal(err)
		}
	}
}

func (c *fileChat) files() map[string]string {
	c.t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(c.root)
	if err != nil {
		c.t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == ".git" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(c.root, e.Name()))
		if err != nil {
			c.t.Fatal(err)
		}
		out[e.Name()] = string(raw)
	}
	return out
}

func (c *fileChat) want(what string, want map[string]string) {
	c.t.Helper()
	got := c.files()
	same := len(got) == len(want)
	for path, text := range want {
		same = same && got[path] == text
	}
	if !same {
		c.t.Fatalf("%s: files = %q, want %q", what, got, want)
	}
}

func (c *fileChat) preview(turnID string) agentproto.RollbackFiles {
	c.t.Helper()
	pre, err := c.svc.PreviewRollback(c.t.Context(), c.sess.ID, turnID)
	if err != nil {
		c.t.Fatal(err)
	}
	return pre.Files
}

func (c *fileChat) turnsLeft() int {
	return len(c.svc.loadLocalHistory(LocalHistoryNamespaceACP, c.sess.ID).Turns)
}

func (c *fileChat) rollback(turnID string) agentproto.HydrateResult {
	c.t.Helper()
	files := c.preview(turnID)
	if files.Token == "" {
		c.t.Fatalf("files are not available: %+v", files)
	}
	res, err := c.svc.RevertSession(c.t.Context(), c.sess.ID, turnID, files.Token)
	if err != nil {
		c.t.Fatal(err)
	}
	return res
}

// refused checks that the preview gives the reason and that a rollback with
// files changes neither files nor messages.
func (c *fileChat) refused(turnID, reason string) {
	c.t.Helper()
	files := c.preview(turnID)
	if files.Reason != reason || files.Token != "" {
		c.t.Fatalf("files = %+v, want reason %q", files, reason)
	}
	want, turns := c.files(), c.turnsLeft()
	if _, err := c.svc.RevertSession(c.t.Context(), c.sess.ID, turnID, "any-token"); err == nil {
		c.t.Fatal("the rollback went ahead")
	}
	c.want("after a refusal", want)
	if got := c.turnsLeft(); got != turns {
		c.t.Fatalf("%d turns left, want %d", got, turns)
	}
}

func TestRollbackTakesFilesBackAndUndoReturnsThem(t *testing.T) {
	eachFileChat(t, rollbackTakesFilesBackAndUndoReturnsThem)
}

func rollbackTakesFilesBackAndUndoReturnsThem(t *testing.T, c *fileChat) {
	c.turn(c.sess, "one", "a.txt", "two\n", "b.txt", "b\n")
	c.write("mine.txt", "mine\n")
	c.turn(c.sess, "two", "a.txt", "", "c.txt", "c\n")
	c.turn(c.sess, "three", "c.txt", "c2\n")
	files := c.preview("two")
	if files.Count != 2 || len(files.Changes) != 2 || files.Changes[0].Kind != "add" || files.Changes[1].Kind != "delete" {
		t.Fatalf("preview = %+v", files)
	}
	c.write("later.txt", "later\n")
	if _, err := c.svc.RevertSession(t.Context(), c.sess.ID, "two", files.Token); !errors.Is(err, errRollbackFilesChanged) || c.turnsLeft() != 3 {
		t.Fatalf("an outdated list was used: %v", err)
	}
	all := c.files()
	res := c.rollback("two")
	want := c.beforeTurn["two"]
	want["later.txt"] = "later\n"
	c.want("after the rollback", want)
	if rb := res.Session.Rollback; rb == nil || rb.Files != 2 || rb.Unfinished || len(res.Turns) != 1 {
		t.Fatalf("mark = %+v", rb)
	}
	if _, err := c.svc.UndoRollback(t.Context(), c.sess.ID); err != nil {
		t.Fatal(err)
	}
	c.want("after undo", all)
	if c.turnsLeft() != 3 {
		t.Fatal("the messages did not come back")
	}
	// The records still know the turns, so it works again, for the first turn too.
	c.rollback("one")
	c.want("everything rolled back", map[string]string{"a.txt": "one\n", "mine.txt": "mine\n", "later.txt": "later\n"})
	// The next message ends the chance to undo; a new turn is recorded as usual.
	sess, _, _ := c.svc.store.FindSession(c.sess.ID)
	c.svc.settleRollback(sess)
	if _, err := c.svc.UndoRollback(t.Context(), c.sess.ID); err == nil {
		t.Fatal("undo after the next message")
	}
}

func TestMessagesOnlyRollbackLeavesFilesForALaterOne(t *testing.T) {
	eachFileChat(t, messagesOnlyRollbackLeavesFilesForALaterOne)
}

func messagesOnlyRollbackLeavesFilesForALaterOne(t *testing.T, c *fileChat) {
	c.turn(c.sess, "one", "b.txt", "b\n")
	c.turn(c.sess, "two", "c.txt", "c\n")
	want := c.files()
	if _, err := c.svc.RevertSession(t.Context(), c.sess.ID, "two", ""); err != nil {
		t.Fatal(err)
	}
	c.want("messages only", want)
	c.turn(c.sess, "three", "d.txt", "d\n")
	c.rollback("one")
	c.want("both", map[string]string{"a.txt": "one\n"})
}

func TestFilesStayWhenAnotherSessionUsedTheWorktree(t *testing.T) {
	eachFileChat(t, filesStayWhenAnotherSessionUsedTheWorktree)
}

func filesStayWhenAnotherSessionUsedTheWorktree(t *testing.T, c *fileChat) {
	other := c.session(true)
	c.turn(c.sess, "one", "b.txt", "b\n")
	c.turn(other, "other", "o.txt", "o\n")
	c.refused("one", agentproto.RollbackFilesShared)
	// What this session did after that is its own again.
	c.turn(c.sess, "two", "c.txt", "c\n")
	c.rollback("two")
	c.want("own turn", map[string]string{"a.txt": "one\n", "b.txt": "b\n", "o.txt": "o\n"})

	// A turn that changed nothing, such as a question, is no reason to refuse.
	c.turn(c.sess, "three", "c.txt", "c\n")
	c.turn(other, "question")
	c.rollback("three")

	// The other session works at the same time.
	c.svc.finishTurnStart(other.ID, c.svc.beginTurnStart(other.ID), "busy")
	c.turn(c.sess, "four", "c.txt", "c\n")
	c.refused("four", agentproto.RollbackFilesShared)
}

func TestFilesStayWithoutAWorktreeOrARecord(t *testing.T) {
	eachFileChat(t, filesStayWithoutAWorktreeOrARecord)
}

func filesStayWithoutAWorktreeOrARecord(t *testing.T, c *fileChat) {
	shared := c.session(false)
	own := c.sess
	c.sess = shared
	c.turn(shared, "in-project")
	c.refused("in-project", agentproto.RollbackFilesNoWorktree)
	c.sess = own
	c.turn(own, "one", "b.txt", "b\n")
	hist := c.svc.loadLocalHistory(LocalHistoryNamespaceACP, own.ID)
	hist.Turns = append([]agentproto.HydrateTurn{{TurnID: "old", Status: "completed", StartedAtMs: 10,
		Items: []agentproto.TurnItem{{ID: "u-old", Kind: "user", Text: "old", StartedAtMs: 10}}}}, hist.Turns...)
	c.svc.saveLocalHistory(LocalHistoryNamespaceACP, own.ID, hist)
	c.refused("old", agentproto.RollbackFilesNotRecorded)

	c.write("b.txt", "mine\n")
	c.refused("one", agentproto.RollbackFilesConflict)
	if files := c.preview("one"); files.Path != filepath.Join(c.root, "b.txt") {
		t.Fatalf("the file is not named: %+v", files)
	}
	c.write("b.txt", "b\n")
	c.git(c.root, "checkout", "-q", "--orphan", "elsewhere")
	c.git(c.root, "commit", "-qm", "unrelated")
	c.refused("one", agentproto.RollbackFilesMoved)
}

func TestWorkAfterTheTurnBelongsToTheTurn(t *testing.T) {
	eachFileChat(t, workAfterTheTurnBelongsToTheTurn)
}

func workAfterTheTurnBelongsToTheTurn(t *testing.T, c *fileChat) {
	c.turn(c.sess, "one", "b.txt", "b\n")
	// The agent wakes up by itself. Kong sees that only after it wrote a file.
	c.write("c.txt", "c\n")
	c.svc.startOutOfTurnRuntime(c.sess.ID, "wake")
	hist := c.svc.loadLocalHistory(LocalHistoryNamespaceACP, c.sess.ID)
	hist.Turns = append(hist.Turns, agentproto.HydrateTurn{TurnID: "wake", Status: "completed", StartedAtMs: c.clock + 500,
		Items: []agentproto.TurnItem{{ID: "a-wake", Kind: "assistant", Text: "done"}}})
	c.svc.saveLocalHistory(LocalHistoryNamespaceACP, c.sess.ID, hist)
	c.svc.completeTurnRuntime(c.sess.ID, "wake")
	c.idle()
	c.rollback("wake")
	c.want("the wake-up", map[string]string{"a.txt": "one\n", "b.txt": "b\n"})
}

// The server stops at each point of a rollback with files, and of its undo.
func TestRestartMakesFilesAgreeWithMessages(t *testing.T) {
	t.Run("here", func(t *testing.T) { restartMakesFilesAgreeWithMessages(t, newFileChat) })
	t.Run("elsewhere", func(t *testing.T) { restartMakesFilesAgreeWithMessages(t, newLentFileChat) })
}

func restartMakesFilesAgreeWithMessages(t *testing.T, newChat func(*testing.T) *fileChat) {
	journal := func(c *fileChat, f func(r *filehistory.Restore)) {
		c.t.Helper()
		if c.lent { // noted before the other computer is asked for anything
			if err := c.svc.setFilesUnsettled(c.sess.ID, true); err != nil {
				c.t.Fatal(err)
			}
		}
		w, err := c.disk.turnRT.fileHistory.Open(t.Context(), c.root)
		if err != nil {
			c.t.Fatal(err)
		}
		if err := w.Do(t.Context(), func(j *filehistory.Journal) error { f(j.RestoreFor(c.sess.ID)); return nil }); err != nil {
			c.t.Fatal(err)
		}
	}
	mark := func(c *fileChat, f func(*agentproto.SessionRollback)) {
		c.t.Helper()
		if _, _, err := c.svc.store.UpdateSession(c.sess.ID, func(st *agentproto.Session) {
			rb := *st.Rollback
			f(&rb)
			st.Rollback = &rb
		}); err != nil {
			c.t.Fatal(err)
		}
	}
	start := func(t *testing.T) (c *fileChat, before, after map[string]string) {
		c = newChat(t)
		c.turn(c.sess, "one", "b.txt", "b\n")
		c.turn(c.sess, "two", "a.txt", "two\n", "c.txt", "c\n")
		before = c.files()
		c.rollback("two")
		return c, before, c.files()
	}
	writing := func(r *filehistory.Restore) { r.Writing = true }

	t.Run("messages not switched yet", func(t *testing.T) {
		t.Parallel()
		c, before, _ := start(t)
		journal(c, writing)
		mark(c, func(rb *agentproto.SessionRollback) { rb.Unfinished = true })
		c.write("c.txt", "c\n") // only a part was written
		c.reopen()
		c.want("put back", before)
		if c.turnsLeft() != 2 {
			t.Fatal("the messages did not come back")
		}
		c.rollback("two") // and it works again
	})
	t.Run("messages switched", func(t *testing.T) {
		t.Parallel()
		c, _, after := start(t)
		journal(c, writing)
		c.write("c.txt", "c\n")
		c.reopen()
		c.want("finished", after)
		if _, err := c.svc.UndoRollback(t.Context(), c.sess.ID); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("undo planned", func(t *testing.T) {
		t.Parallel()
		c, before, after := start(t)
		sess, _, _ := c.svc.store.FindSession(c.sess.ID)
		if err := c.svc.filesOf(sess.ID).planUndo(t.Context(), sess.Rollback.FilesID); err != nil {
			t.Fatal(err)
		}
		c.reopen()
		c.want("still rolled back", after)
		if _, err := c.svc.UndoRollback(t.Context(), c.sess.ID); err != nil {
			t.Fatal(err)
		}
		c.want("undone", before)
	})
	t.Run("undo started", func(t *testing.T) {
		t.Parallel()
		c, before, _ := start(t)
		sess, _, _ := c.svc.store.FindSession(c.sess.ID)
		if err := c.svc.filesOf(sess.ID).planUndo(t.Context(), sess.Rollback.FilesID); err != nil {
			t.Fatal(err)
		}
		mark(c, func(rb *agentproto.SessionRollback) { rb.Unfinished = true })
		c.reopen()
		c.want("undone", before)
		if c.turnsLeft() != 2 {
			t.Fatal("the messages did not come back")
		}
	})
}

// An agent that rewinds itself cannot take its messages back, but the files
// still can go back until the next message.
func TestFilesCanReturnAfterANativeRewind(t *testing.T) {
	eachFileChat(t, filesCanReturnAfterANativeRewind)
}

func filesCanReturnAfterANativeRewind(t *testing.T, c *fileChat) {
	c.turn(c.sess, "one", "b.txt", "b\n")
	c.turn(c.sess, "two", "c.txt", "c\n")
	want := c.files()
	rewind := func() error { return nil }
	c.svc.RegisterDriver(&rewindDriver{crossEngineSteerMockDriver{name: agentproto.DriverACP}, func() error { return rewind() }})
	res := c.rollback("two")
	rb := res.Session.Rollback
	if rb == nil || !rb.Final || rb.Files != 1 || rb.Summary {
		t.Fatalf("mark = %+v", rb)
	}
	res, err := c.svc.UndoRollback(t.Context(), c.sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	c.want("files returned", want)
	if res.Session.Rollback != nil || c.turnsLeft() != 1 {
		t.Fatalf("mark = %+v, %d turns", res.Session.Rollback, c.turnsLeft())
	}

	// The server stops while the agent rewinds. The rollback is then finished,
	// for the files as well.
	rewind = func() error { panic("server dies") }
	c.turn(c.sess, "three", "a.txt", "three\n")
	token := c.preview("three").Token
	func() {
		defer func() { _ = recover() }()
		_, _ = c.svc.RevertSession(t.Context(), c.sess.ID, "three", token)
	}()
	c.reopen()
	c.want("finished", want)
	sess, _, _ := c.svc.store.FindSession(c.sess.ID)
	if rb := sess.Rollback; rb == nil || rb.Unfinished || !rb.Final || rb.Files != 1 || c.turnsLeft() != 1 {
		t.Fatalf("mark = %+v, %d turns", rb, c.turnsLeft())
	}
}

func TestFirstRecordIsMadeBeforeTheFirstTurn(t *testing.T) {
	t.Parallel()
	c := newFileChat(t)
	w, err := c.disk.turnRT.fileHistory.Open(t.Context(), c.root)
	if err != nil {
		t.Fatal(err)
	}
	if !w.Fresh() {
		t.Fatal("the worktree has a record already")
	}
	c.svc.recordFilesEarly(c.sess.ID)
	c.idle()
	if w.Fresh() {
		t.Fatal("no record was made")
	}
	// The early record is not a turn, and a turn still records the files as
	// they are when it starts.
	c.write("a.txt", "mine\n")
	c.turn(c.sess, "t1", "a.txt", "agent\n")
	err = w.Do(t.Context(), func(j *filehistory.Journal) error {
		if len(j.Turns) != 1 || j.Turns[0].Before == "" || j.Turns[0].Before == j.Turns[0].After {
			t.Errorf("turns = %+v", j.Turns)
		}
		files, _, err := w.Diff(t.Context(), j.Turns[0].Before, j.Turns[0].After)
		if err != nil || len(files) != 1 || !strings.Contains(files[0].Diff, "-mine") {
			t.Errorf("diff = %+v, %v", files, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestStoppingTheFirstRecordLetsGoOfTheFolder(t *testing.T) {
	t.Parallel()
	c := newFileChat(t)
	c.svc.recordFilesEarly(c.sess.ID)()
	if err := os.RemoveAll(c.root); err != nil {
		t.Fatal(err)
	}
}

// The link between the two computers breaks at each step of a rollback with
// files, and of its undo. Whatever the user sees then, files and messages agree
// once the computers reach each other again.
func TestABrokenLinkLeavesFilesAndMessagesInAgreement(t *testing.T) {
	steps := []string{agentproto.WorkspaceFilesRestore, agentproto.WorkspaceFilesSettle, agentproto.WorkspaceFilesPlanUndo, agentproto.WorkspaceFilesUndo}
	back := map[string]func(c *fileChat){
		"the link comes back": func(c *fileChat) { c.svc.PeerConnected("disk"); c.idle() },
		"both restart":        func(c *fileChat) { c.reopen() },
		"the next message":    func(c *fileChat) { c.turn(c.sess, "next"); c.idle() },
	}
	for _, step := range steps {
		for _, lost := range []bool{false, true} {
			for how, bring := range back {
				for _, final := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s, lost answer %v, %s, final %v", step, lost, how, final), func(t *testing.T) {
						t.Parallel()
						c := newLentFileChat(t)
						if final { // the agent cannot take its messages back
							c.svc.RegisterDriver(&rewindDriver{crossEngineSteerMockDriver{name: agentproto.DriverACP}, func() error { return nil }})
						}
						c.turn(c.sess, "one", "b.txt", "b\n")
						c.turn(c.sess, "two", "a.txt", "two\n", "c.txt", "c\n")
						all := c.files()
						token, broken := c.preview("two").Token, false
						c.between = func(do string) (bool, error) {
							if broken = broken || do == step; !broken {
								return false, nil
							}
							if lost && do == step {
								return true, nil
							}
							return false, ErrPeerOffline
						}
						_, revertErr := c.svc.RevertSession(t.Context(), c.sess.ID, "two", token)
						if wantErr := step == agentproto.WorkspaceFilesRestore; (revertErr != nil) != wantErr {
							t.Fatalf("rollback: %v", revertErr)
						}
						_, undoErr := c.svc.UndoRollback(t.Context(), c.sess.ID)
						c.between = nil
						bring(c)

						sess, _, _ := c.svc.store.FindSession(c.sess.ID)
						rolledBack := revertErr == nil && undoErr != nil
						if final { // the chat says so itself, and offers the undo again
							rolledBack = sess.Rollback != nil && sess.Rollback.FilesID != ""
						}
						if turns := c.turnsLeft(); !final && how != "the next message" && (turns == 1) != rolledBack {
							t.Fatalf("%d turns left, rolled back %v", turns, rolledBack)
						}
						want := all
						if rolledBack {
							want = c.beforeTurn["two"]
						}
						c.want("in the end", want)
						if c.svc.filesUnsettled(c.sess.ID) {
							t.Fatal("the files are still not settled")
						}
					})
				}
			}
		}
	}
}
