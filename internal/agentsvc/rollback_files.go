//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/filehistory"
)

// Files go back only in a worktree that no other session used since the first
// removed message. See docs/specs/rollback.md 4.5. The record is kept on the
// computer that holds the worktree; lent_files.go asks it for a chat that lives
// on another one.

const (
	fileRecordTimeout  = time.Minute // only the first snapshot of a large worktree takes long
	filePreviewTimeout = 20 * time.Second
	fileRestoreTimeout = 2 * time.Minute
)

var errRollbackFilesChanged = errors.New("the files changed since you opened this. Check the list again")

// filesUnavailable is the reason why a rollback leaves the files as they are.
type filesUnavailable struct{ reason, path string }

func (e *filesUnavailable) Error() string {
	switch e.reason {
	case agentproto.RollbackFilesConflict:
		return e.path + " was changed again later, so the files cannot be restored"
	case agentproto.RollbackFilesShared:
		return "another session also worked in this worktree, so the files cannot be restored"
	case agentproto.RollbackFilesMoved:
		return "this worktree has switched to another branch, so the files cannot be restored"
	case agentproto.RollbackFilesNotRecorded:
		return "there is no record of the files for these messages, so they cannot be restored"
	case agentproto.RollbackFilesOffline:
		return "the computer that has the files cannot be reached, so they cannot be restored now"
	}
	return "files can only be restored in a worktree"
}

// turnFiles is the record of the files that a chat changes.
type turnFiles interface {
	// begin records the worktree before a turn. turnID is empty until the agent
	// accepts the turn, and name then links the two.
	begin(turnID string)
	name(turnID string)
	// end records the worktree after a turn, without holding up the end of the
	// turn. An empty turnID ends a turn the agent never accepted.
	end(turnID string)
	// preview lists the files that go back with the removed turns, or says why
	// none can.
	preview(ctx context.Context, removed []string) agentproto.RollbackFiles
	// restore writes the files back, if they are still as the preview with
	// token showed them. settle has to follow.
	restore(ctx context.Context, removed []string, token string) (agentproto.SessionRollback, error)
	// planUndo works out how to bring the files of a restore back, without
	// changing any. undo does it, and settle has to follow.
	planUndo(ctx context.Context, filesID string) error
	undo(ctx context.Context) error
	// settle makes the files agree with the messages of the chat.
	settle(ctx context.Context) error
}

func (s *Service) filesOf(sessionID string) turnFiles {
	if sess, _, ok := s.store.FindSessionAny(sessionID); ok && borrowsItself(sess) {
		return filesElsewhere{s: s, sess: sess}
	}
	return filesHere{s: s, sessionID: sessionID}
}

func (s *Service) beginFileTurn(sessionID, turnID string) { s.filesOf(sessionID).begin(turnID) }

func (s *Service) nameFileTurn(sessionID, turnID string) {
	if turnID != "" {
		s.filesOf(sessionID).name(turnID)
	}
}

func (s *Service) endFileTurn(sessionID, turnID string) { s.filesOf(sessionID).end(turnID) }

// filesHere is the record of a worktree on this computer. The chat that works
// in it can live on another one.
type filesHere struct {
	s         *Service
	sessionID string
}

// fileRecords finds the records of the worktree a session works in. own is
// false when the session only gets noted there as another user of it.
func (s *Service) fileRecords(ctx context.Context, sess agentproto.Session, proj agentproto.Project) (w *filehistory.Worktree, own bool) {
	if s.turnRT.fileHistory == nil || sess.IsSubagent() {
		return nil, false
	}
	root := gitTopLevelFast(s.resolveSessionCwd(sess, proj))
	if root == "" {
		return nil, false
	}
	w, err := s.turnRT.fileHistory.Open(ctx, root)
	if err != nil {
		return nil, false
	}
	own = strings.TrimSpace(sess.WorktreePath) != "" && root != gitTopLevelFast(proj.RootPath)
	if !own && !w.Known() {
		return nil, false
	}
	return w, own
}

type fileRecordFunc = func(ctx context.Context, w *filehistory.Worktree, j *filehistory.Journal, sess agentproto.Session, own bool) error

func (s *Service) withFileRecords(sessionID string, f fileRecordFunc) {
	s.withFileRecordsIn(s.serviceRunCtx(), sessionID, f)
}

func (s *Service) withFileRecordsIn(ctx context.Context, sessionID string, f fileRecordFunc) {
	if s.turnRT.fileHistory == nil {
		return
	}
	sess, proj, ok := s.folderUser(sessionID)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, fileRecordTimeout)
	defer cancel()
	w, own := s.fileRecords(ctx, sess, proj)
	if w == nil {
		return
	}
	if err := w.Do(ctx, func(j *filehistory.Journal) error { return f(ctx, w, j, sess, own) }); err != nil {
		s.diagOperationFailure("session.file_record", "journal", sess, err)
	}
}

// snapshotFiles returns "" when the files cannot be recorded. The turn goes on
// without, and a rollback then leaves the files alone.
func (s *Service) snapshotFiles(ctx context.Context, w *filehistory.Worktree, j *filehistory.Journal, sess agentproto.Session) string {
	tree, err := w.Snapshot(ctx)
	if err != nil {
		s.diagOperationFailure("session.file_record", "snapshot", sess, err)
		return ""
	}
	j.Last = tree
	return tree
}

// recordFilesEarly takes the slow first snapshot of a session's worktree
// before a turn needs it. stop ends that and returns when Git has let go of the
// folder.
func (s *Service) recordFilesEarly(sessionID string) (stop func()) {
	ctx, cancel := context.WithCancel(s.serviceRunCtx())
	over := s.recordFirst(ctx, sessionID)
	return func() { cancel(); <-over }
}

func (s *Service) recordFirst(ctx context.Context, sessionID string) (over <-chan struct{}) {
	done := make(chan struct{})
	if s.turnRT.fileHistory == nil {
		close(done)
		return done
	}
	s.sched.schedWG.Add(1)
	go func() {
		defer s.sched.schedWG.Done()
		defer close(done)
		s.withFileRecordsIn(ctx, sessionID, func(ctx context.Context, w *filehistory.Worktree, j *filehistory.Journal, sess agentproto.Session, own bool) error {
			if own && w.Fresh() {
				if tree, err := w.Snapshot(ctx); err == nil {
					j.Last = tree
				} // else the turn tries again, and reports it
			}
			return nil
		})
	}()
	return done
}

func closeFileTurn(t *filehistory.Turn, tree string, now time.Time) {
	t.Open, t.After, t.EndedMs = false, tree, now.UnixMilli()
}

// A turn the agent started by itself is only seen once it runs, so it begins
// where the session's last turn ended.
func (f filesHere) begin(turnID string) {
	s := f.s
	s.withFileRecords(f.sessionID, func(ctx context.Context, w *filehistory.Worktree, j *filehistory.Journal, sess agentproto.Session, own bool) error {
		now, before := s.currentTime(), ""
		if n := len(j.Turns); own && turnID != "" && n > 0 && j.Turns[n-1].SessionID == sess.ID && j.Turns[n-1].UndoneBy == "" {
			before = j.Turns[n-1].After
		}
		if own && before == "" {
			before = s.snapshotFiles(ctx, w, j, sess)
		}
		for i := range j.Turns {
			// Work that a finished turn left running has had until now.
			if t := &j.Turns[i]; t.Open && (t.SessionID == sess.ID || !s.sessionMayWrite(t.SessionID)) {
				closeFileTurn(t, before, now)
			}
		}
		head := ""
		if own {
			head = w.Head(ctx)
		}
		j.Turns = append(j.Turns, filehistory.Turn{ID: newID("files"), SessionID: sess.ID, TurnID: turnID, Before: before, Head: head, StartedMs: now.UnixMilli(), Open: true})
		return nil
	})
}

func (s *Service) sessionMayWrite(sessionID string) bool {
	if s.hasActiveOrStartingTurn(sessionID) || s.hasBackgroundWorkForSession(sessionID, time.Now()) {
		return true
	}
	lent, _, ok := s.LentSession(sessionID)
	return ok && lent.HasActiveWork()
}

func (f filesHere) name(turnID string) {
	f.s.withFileRecords(f.sessionID, func(_ context.Context, _ *filehistory.Worktree, j *filehistory.Journal, _ agentproto.Session, _ bool) error {
		if t := j.OpenTurn(f.sessionID); t != nil && t.TurnID == "" {
			t.TurnID = turnID
		} else if t == nil {
			f.noteMissed(j, turnID, true)
		}
		return nil
	})
}

// noteMissed notes a turn whose beginning was not recorded, so that nobody
// takes its changes for their own.
func (f filesHere) noteMissed(j *filehistory.Journal, turnID string, open bool) {
	if slices.ContainsFunc(j.Turns, func(t filehistory.Turn) bool { return t.SessionID == f.sessionID && t.TurnID == turnID }) {
		return
	}
	now := f.s.currentTime().UnixMilli()
	t := filehistory.Turn{ID: newID("files"), SessionID: f.sessionID, TurnID: turnID, StartedMs: now, Open: open}
	if !open {
		t.EndedMs = now
	}
	j.Turns = append(j.Turns, t)
}

// The next turn waits for the record.
func (f filesHere) end(turnID string) {
	s, sessionID := f.s, f.sessionID
	if s.turnRT.fileHistory == nil {
		return
	}
	s.sched.schedWG.Add(1)
	go func() {
		defer s.sched.schedWG.Done()
		s.withFileRecords(sessionID, func(ctx context.Context, w *filehistory.Worktree, j *filehistory.Journal, sess agentproto.Session, own bool) error {
			t := j.OpenTurn(sessionID)
			if t == nil && turnID != "" {
				f.noteMissed(j, turnID, false)
			}
			if t == nil || t.TurnID != turnID {
				return nil
			}
			// Background work may still write. The record then ends when the next
			// turn begins.
			if s.hasBackgroundWorkForSession(sessionID, time.Now()) {
				return nil
			}
			tree := ""
			if own {
				tree = s.snapshotFiles(ctx, w, j, sess)
			}
			closeFileTurn(t, tree, s.currentTime())
			if turnID == "" && tree != "" && t.Before == tree {
				id := t.ID
				j.Turns = slices.DeleteFunc(j.Turns, func(t filehistory.Turn) bool { return t.ID == id })
			}
			return nil
		})
	}()
}

// fileRollback is what taking back the files of the removed turns would do.
type fileRollback struct {
	turns     []string
	from, to  string
	worktree  *filehistory.Worktree
	restoreID string
}

// token names the exact files a preview was made from.
func (f fileRollback) token() string { return f.from + "-" + f.to }

// planFileRollback works out the files without the removed turns' changes. It
// writes nothing, and fails with filesUnavailable when files have to stay.
func (s *Service) planFileRollback(ctx context.Context, w *filehistory.Worktree, j *filehistory.Journal, sess agentproto.Session, removed []string) (fileRollback, error) {
	out := fileRollback{worktree: w}
	fail := func(reason string) (fileRollback, error) { return out, &filesUnavailable{reason: reason} }
	recorded := map[string]bool{}
	first := -1
	for i, t := range j.Turns {
		if t.SessionID == sess.ID && t.UndoneBy == "" && t.TurnID != "" && slices.Contains(removed, t.TurnID) {
			recorded[t.TurnID] = true
			if first < 0 {
				first = i
			}
		}
	}
	if first < 0 || slices.ContainsFunc(removed, func(id string) bool { return !recorded[id] }) {
		return fail(agentproto.RollbackFilesNotRecorded)
	}
	// Turns of an earlier rollback that left the files alone go back as well:
	// the chat no longer shows them.
	var turns []filehistory.Turn
	for i, t := range j.Turns {
		if t.SessionID == sess.ID {
			if i >= first && t.UndoneBy == "" {
				if t.Before == "" || (t.After == "" && !t.Open) {
					return fail(agentproto.RollbackFilesNotRecorded)
				}
				turns = append(turns, t)
			}
			continue
		}
		changedNothing := t.UndoneBy != "" || (!t.Open && t.Before != "" && t.Before == t.After)
		if !changedNothing && (i > first || t.Open || t.EndedMs >= j.Turns[first].StartedMs) {
			return fail(agentproto.RollbackFilesShared)
		}
	}
	for _, other := range s.sessionsInCheckout(w.Root(), false) {
		if other.ID == sess.ID || (other.IsSubagent() && other.Lineage.ParentSessionID == sess.ID) {
			continue
		}
		if other.HasActiveWork() {
			return fail(agentproto.RollbackFilesShared)
		}
	}
	if !w.StillOn(ctx, j.Turns[first].Head) {
		return fail(agentproto.RollbackFilesMoved)
	}
	now, err := w.Snapshot(ctx)
	if err != nil {
		s.diagOperationFailure("session.file_rollback", "snapshot", sess, err)
		return fail(agentproto.RollbackFilesNotRecorded)
	}
	j.Last = now
	out.from, out.to = now, now
	for _, t := range slices.Backward(turns) {
		after := t.After
		if t.Open {
			after = now
		}
		if out.to, err = w.Reverse(ctx, out.to, t.Before, after); err != nil {
			var conflict *filehistory.ConflictError
			if errors.As(err, &conflict) {
				return out, &filesUnavailable{reason: agentproto.RollbackFilesConflict, path: conflict.Path}
			}
			return out, err
		}
		out.turns = append(out.turns, t.ID)
	}
	return out, nil
}

// worktree returns the record of the worktree the chat works in, or nil without
// one of its own.
func (f filesHere) worktree(ctx context.Context) (*filehistory.Worktree, agentproto.Session) {
	sess, proj, ok := f.s.folderUser(f.sessionID)
	if !ok {
		return nil, sess
	}
	w, own := f.s.fileRecords(ctx, sess, proj)
	if !own {
		return nil, sess
	}
	return w, sess
}

func (f filesHere) preview(ctx context.Context, removed []string) agentproto.RollbackFiles {
	s, root := f.s, ""
	w, sess := f.worktree(ctx)
	unavailable := func(err error) agentproto.RollbackFiles {
		var why *filesUnavailable
		if errors.As(err, &why) {
			return agentproto.RollbackFiles{Reason: why.reason, Path: why.path, Root: root}
		}
		s.diagOperationFailure("session.file_rollback", "preview", sess, err)
		return agentproto.RollbackFiles{Reason: agentproto.RollbackFilesNotRecorded}
	}
	if w == nil {
		return unavailable(&filesUnavailable{reason: agentproto.RollbackFilesNoWorktree})
	}
	ctx, cancel := context.WithTimeout(ctx, filePreviewTimeout)
	defer cancel()
	root = w.Root()
	out := agentproto.RollbackFiles{Root: root}
	err := w.Do(ctx, func(j *filehistory.Journal) error {
		files, err := s.planFileRollback(ctx, w, j, sess, removed)
		if err != nil {
			return err
		}
		out.Token = files.token()
		out.Changes, out.Count, err = w.Diff(ctx, files.from, files.to)
		return err
	})
	if err != nil {
		return unavailable(err)
	}
	return out
}

// Until settle or a restart, the journal says how to put the files back.
func (f filesHere) restore(ctx context.Context, removed []string, token string) (agentproto.SessionRollback, error) {
	var mark agentproto.SessionRollback
	s := f.s
	w, sess := f.worktree(ctx)
	if w == nil {
		return mark, &filesUnavailable{reason: agentproto.RollbackFilesNoWorktree}
	}
	ctx, cancel := context.WithTimeout(ctx, fileRestoreTimeout)
	defer cancel()
	err := w.Do(ctx, func(j *filehistory.Journal) error {
		files, err := s.planFileRollback(ctx, w, j, sess, removed)
		if err != nil {
			return err
		}
		if files.token() != token {
			return errRollbackFilesChanged
		}
		if files.from == files.to {
			return nil
		}
		_, count, err := w.Diff(ctx, files.from, files.to)
		if err != nil {
			return err
		}
		r := filehistory.Restore{ID: newID("restore"), SessionID: sess.ID, Turns: files.turns, Files: count, From: files.from, To: files.to, Writing: true}
		j.Restores = append(j.Restores, r)
		if err := w.Save(j); err != nil {
			return err
		}
		if err := w.Write(ctx, files.from, files.to); err != nil {
			if back := w.Settle(context.WithoutCancel(ctx), files.from, files.to, files.from); back != nil {
				return errors.Join(err, back) // a restart tries again
			}
			j.DropRestore(r.ID)
			return errors.Join(err, w.Save(j))
		}
		j.Last = files.to
		mark.Files, mark.FilesID = count, r.ID
		return nil
	})
	var conflict *filehistory.ConflictError
	if errors.As(err, &conflict) {
		err = &filesUnavailable{reason: agentproto.RollbackFilesConflict, path: conflict.Path}
	}
	return mark, err
}

// settleRestore makes the files agree with the messages, which rb describes: a
// restore whose messages went back stays, any other is put back. checkFiles is
// false when the files are known to be written. held tells whether the files of
// rb are still rolled back.
func (s *Service) settleRestore(ctx context.Context, w *filehistory.Worktree, sessionID string, rb *agentproto.SessionRollback, checkFiles bool) (held bool, err error) {
	filesID := ""
	if rb != nil {
		filesID = rb.FilesID
	}
	err = w.Do(ctx, func(j *filehistory.Journal) error {
		err := s.settleNewestRestore(ctx, w, j, sessionID, rb, checkFiles)
		held = filesID != "" && slices.ContainsFunc(j.Restores, func(r filehistory.Restore) bool { return r.ID == filesID })
		return err
	})
	return held, err
}

func (s *Service) settleNewestRestore(ctx context.Context, w *filehistory.Worktree, j *filehistory.Journal, sessionID string, rb *agentproto.SessionRollback, checkFiles bool) error {
	r := j.RestoreFor(sessionID)
	if r == nil {
		return nil
	}
	if rb != nil && rb.FilesID != r.ID {
		rb = nil
	}
	switch {
	case r.Reversing && rb != nil && !rb.Final:
		// The messages are still rolled back, so nothing was written yet.
		r.Reversing, r.BackFrom, r.BackTo = false, "", ""
		return nil
	case r.Reversing:
		if err := w.Settle(ctx, r.BackFrom, r.BackTo, r.BackTo); err != nil {
			return err
		}
		j.MarkUndone(r.Turns, "")
		j.DropRestore(r.ID)
		return nil
	case !r.Writing:
		if rb == nil {
			j.DropRestore(r.ID)
		}
		return nil
	}
	want := r.From
	if rb != nil && !rb.Unfinished {
		want = r.To
	}
	if checkFiles || want != r.To {
		if err := w.Settle(ctx, r.From, r.To, want); err != nil {
			return err
		}
	}
	if want == r.From {
		j.MarkUndone(r.Turns, "")
		j.DropRestore(r.ID)
		return nil
	}
	j.MarkUndone(r.Turns, r.ID)
	r.Writing = false
	j.KeepOnly(sessionID, r.ID) // only the last rollback can be reversed
	return nil
}

func (f filesHere) settle(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fileRestoreTimeout)
	defer cancel()
	w, _ := f.worktree(ctx)
	if w == nil {
		return nil
	}
	return f.s.settleFilesHere(ctx, w, f.sessionID, false)
}

func (s *Service) settleFilesHere(ctx context.Context, w *filehistory.Worktree, sessionID string, checkFiles bool) error {
	var rb *agentproto.SessionRollback
	if sess, _, ok := s.store.FindSession(sessionID); ok {
		rb = sess.Rollback
	}
	held, err := s.settleRestore(ctx, w, sessionID, rb, checkFiles)
	if err == nil && !held && rb != nil && rb.FilesID != "" {
		err = s.clearFilesMark(sessionID)
	}
	return err
}

// clearFilesMark says that the files are no longer rolled back.
func (s *Service) clearFilesMark(sessionID string) error {
	_, snap, _, err := s.store.UpdateSessionAny(sessionID, true, func(st *agentproto.Session) bool {
		if st.Rollback == nil {
			return false
		}
		mark := *st.Rollback
		mark.Files, mark.FilesID = 0, ""
		if st.Rollback = &mark; mark.Final && !mark.Summary {
			st.Rollback = nil
		}
		return true
	})
	if err == nil {
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
	return err
}

// The journal keeps the plan. Edits made since the restore stay.
func (f filesHere) planUndo(ctx context.Context, filesID string) error {
	w, _ := f.worktree(ctx)
	if w == nil {
		return &filesUnavailable{reason: agentproto.RollbackFilesNoWorktree}
	}
	return w.Do(ctx, func(j *filehistory.Journal) error {
		r := j.RestoreFor(f.sessionID)
		if r == nil || filesID == "" || r.ID != filesID {
			return errRollbackNothingToDo
		}
		now, err := w.Snapshot(ctx)
		if err != nil {
			return err
		}
		j.Last = now
		to, err := w.Reverse(ctx, now, r.From, r.To)
		var conflict *filehistory.ConflictError
		if errors.As(err, &conflict) {
			return &filesUnavailable{reason: agentproto.RollbackFilesConflict, path: conflict.Path}
		}
		if err != nil {
			return err
		}
		if err := w.Keep(ctx, to); err != nil {
			return err
		}
		r.Reversing, r.BackFrom, r.BackTo = true, now, to
		return nil
	})
}

// A file that cannot be written puts everything back.
func (f filesHere) undo(ctx context.Context) error {
	w, _ := f.worktree(ctx)
	if w == nil {
		return &filesUnavailable{reason: agentproto.RollbackFilesNoWorktree}
	}
	return w.Do(ctx, func(j *filehistory.Journal) error {
		r := j.RestoreFor(f.sessionID)
		if r == nil || !r.Reversing {
			return errRollbackNothingToDo
		}
		if err := w.Write(ctx, r.BackFrom, r.BackTo); err != nil {
			if back := w.Settle(ctx, r.BackFrom, r.BackTo, r.BackFrom); back != nil {
				return errors.Join(err, back)
			}
			r.Reversing, r.BackFrom, r.BackTo = false, "", ""
			return errors.Join(err, w.Save(j))
		}
		j.Last = r.BackTo
		j.MarkUndone(r.Turns, "")
		j.DropRestore(r.ID)
		return nil
	})
}

// recoverFileRollbacks finishes or puts back file rollbacks a crash cut short,
// and clears old records. It runs after the messages were recovered.
func (s *Service) recoverFileRollbacks() {
	if s.turnRT.fileHistory == nil {
		return
	}
	ctx := s.serviceRunCtx()
	for _, w := range s.turnRT.fileHistory.All() {
		var pending []string
		_ = w.Do(ctx, func(j *filehistory.Journal) error {
			for _, r := range j.Restores {
				pending = append(pending, r.SessionID)
			}
			return nil
		})
		for _, id := range pending {
			if _, lent := s.store.Loan(id); lent {
				continue // its own computer knows what became of the messages
			}
			ctx, cancel := context.WithTimeout(ctx, fileRestoreTimeout)
			if err := s.settleFilesHere(ctx, w, id, true); err != nil {
				s.diagOperationFailure("session.file_rollback", "recover", agentproto.Session{ID: id}, err)
			}
			cancel()
		}
	}
	s.sched.schedWG.Add(1)
	go func() {
		defer s.sched.schedWG.Done()
		s.turnRT.fileHistory.Sweep(ctx, s.currentTime(), func(id string) bool {
			user, _, ok := s.folderUser(id)
			return ok && user.ArchivedAt == nil
		})
	}()
}
