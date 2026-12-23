//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
)

// The files of a chat that works on a project of another computer are recorded
// and taken back by that computer, because it has the worktree. The chat's
// computer decides when, since it has the messages (docs/specs/rollback.md 4.5).

const (
	// lentFilesTimeout is how long the chat's computer waits for an answer.
	lentFilesTimeout = time.Minute

	lentFilesStateNS  = "lent_files"
	lentFilesStateKey = "unsettled"
)

// lentFiles is what the chats here have under way with files elsewhere.
type lentFiles struct {
	mu     sync.Mutex
	newest map[string]chan struct{} // by chat, closed when its newest call is over
	// unsettled has the chats whose files may not agree with the messages,
	// because a rollback was cut short or is under way. It is stored.
	unsettled map[string]bool
	early     map[string]func() // stops the first record for a chat of another computer
}

type filesElsewhere struct {
	s    *Service
	sess agentproto.Session
}

// run does something about the files of the chat once everything asked for
// before is done. The returned channel is closed when it is over.
func (f filesElsewhere) run(ctx context.Context, do func(ctx context.Context)) <-chan struct{} {
	st, id, done := &f.s.elsewhere.files, f.sess.ID, make(chan struct{})
	st.mu.Lock()
	if st.newest == nil {
		st.newest = map[string]chan struct{}{}
	}
	before := st.newest[id]
	st.newest[id] = done
	st.mu.Unlock()
	f.s.sched.schedWG.Add(1)
	go func() {
		defer f.s.sched.schedWG.Done()
		defer func() {
			st.mu.Lock()
			if st.newest[id] == done {
				delete(st.newest, id)
			}
			st.mu.Unlock()
			close(done)
		}()
		if before != nil {
			<-before
		}
		do(ctx)
	}()
	return done
}

// call asks the project's computer. The error of a computer that gave no answer
// is filesUnavailable with RollbackFilesOffline: it may have done the work.
func (f filesElsewhere) call(ctx context.Context, in agentproto.WorkspaceFilesInput) (agentproto.WorkspaceFilesOutput, error) {
	ctx, cancel := context.WithTimeout(ctx, lentFilesTimeout)
	defer cancel()
	in.Chat = f.s.loanRequest(f.sess, f.sess.RuntimeModeFor(""))
	var out agentproto.WorkspaceFilesOutput
	err := ErrPeerOffline
	if h := f.s.attachedHooks(); h.Files != nil {
		out, err = h.Files(ctx, f.sess.ProjectHost, in)
	}
	if err != nil {
		f.report(in.Do, err)
		return out, &filesUnavailable{reason: agentproto.RollbackFilesOffline}
	}
	switch out.Refused {
	case "":
		return out, nil
	case agentproto.WorkspaceFilesChanged:
		return out, errRollbackFilesChanged
	case agentproto.WorkspaceFilesNothingHeld:
		return out, errRollbackNothingToDo
	case agentproto.WorkspaceFilesFailed:
		return out, errors.New(out.Error)
	}
	return out, &filesUnavailable{reason: out.Refused, path: out.Path}
}

// noAnswer reports whether the error of a call leaves open what was done.
func noAnswer(err error) bool {
	var why *filesUnavailable
	return errors.As(err, &why) && why.reason == agentproto.RollbackFilesOffline
}

func (f filesElsewhere) report(step string, err error) {
	if err != nil && !f.s.isClosed() {
		f.s.diagOperationFailure("session.lent_files", step, f.sess, err)
	}
}

// recorded reports whether the turns of the chat are recorded. Those of a
// subagent belong to the turn of its parent.
func (f filesElsewhere) recorded() bool { return !f.sess.IsSubagent() }

func (f filesElsewhere) begin(turnID string) {
	if !f.recorded() {
		return
	}
	done := f.run(f.s.serviceRunCtx(), func(ctx context.Context) {
		if !f.s.isRollingBack(f.sess.ID) {
			f.settleLeft(ctx)
		}
		_, _ = f.call(ctx, agentproto.WorkspaceFilesInput{Do: agentproto.WorkspaceFilesBegin, TurnID: turnID})
	})
	if f.sess.WorktreePath != "" {
		<-done // the agent may write only after the worktree is recorded
	}
}

func (f filesElsewhere) name(turnID string) {
	if f.recorded() {
		f.run(f.s.serviceRunCtx(), func(ctx context.Context) {
			_, _ = f.call(ctx, agentproto.WorkspaceFilesInput{Do: agentproto.WorkspaceFilesName, TurnID: turnID})
		})
	}
}

// Background work may still write, so its turn ends when the next one begins.
func (f filesElsewhere) end(turnID string) {
	if !f.recorded() {
		return
	}
	f.run(f.s.serviceRunCtx(), func(ctx context.Context) {
		if !f.s.hasBackgroundWorkForSession(f.sess.ID, time.Now()) {
			_, _ = f.call(ctx, agentproto.WorkspaceFilesInput{Do: agentproto.WorkspaceFilesEnd, TurnID: turnID})
		}
	})
}

func (f filesElsewhere) preview(ctx context.Context, removed []string) agentproto.RollbackFiles {
	if !f.recorded() || f.sess.WorktreePath == "" {
		return agentproto.RollbackFiles{Reason: agentproto.RollbackFilesNoWorktree}
	}
	var out agentproto.WorkspaceFilesOutput
	var err error
	<-f.run(ctx, func(ctx context.Context) {
		if !f.s.isRollingBack(f.sess.ID) {
			f.settleLeft(ctx)
		}
		out, err = f.call(ctx, agentproto.WorkspaceFilesInput{Do: agentproto.WorkspaceFilesPreview, Removed: removed})
	})
	var why *filesUnavailable
	switch {
	case errors.As(err, &why):
		return agentproto.RollbackFiles{Reason: why.reason, Path: why.path}
	case err != nil:
		return agentproto.RollbackFiles{Reason: agentproto.RollbackFilesNotRecorded}
	}
	return out.Preview
}

func (f filesElsewhere) restore(ctx context.Context, removed []string, token string) (agentproto.SessionRollback, error) {
	var out agentproto.WorkspaceFilesOutput
	var err error
	<-f.run(ctx, func(ctx context.Context) {
		f.settleLeft(ctx)
		if err = f.s.setFilesUnsettled(f.sess.ID, true); err != nil {
			return
		}
		out, err = f.call(ctx, agentproto.WorkspaceFilesInput{Do: agentproto.WorkspaceFilesRestore, Removed: removed, Token: token})
		if out.Restored.FilesID == "" && !noAnswer(err) {
			f.settleLeft(ctx)
		}
	})
	return out.Restored, err
}

func (f filesElsewhere) planUndo(ctx context.Context, filesID string) (err error) {
	<-f.run(ctx, func(ctx context.Context) {
		f.settleLeft(ctx)
		if err = f.s.setFilesUnsettled(f.sess.ID, true); err != nil {
			return
		}
		_, err = f.call(ctx, agentproto.WorkspaceFilesInput{Do: agentproto.WorkspaceFilesPlanUndo, Mark: &agentproto.SessionRollback{FilesID: filesID}})
		if err != nil && !noAnswer(err) {
			f.settleLeft(ctx)
		}
	})
	return err
}

// The other computer has the plan. If its answer is lost, the messages come
// back all the same, and it finishes the files when it is told so.
func (f filesElsewhere) undo(ctx context.Context) (err error) {
	<-f.run(ctx, func(ctx context.Context) {
		_, err = f.call(ctx, agentproto.WorkspaceFilesInput{Do: agentproto.WorkspaceFilesUndo})
		if err != nil && !noAnswer(err) {
			f.settleLeft(ctx)
		}
	})
	if noAnswer(err) {
		return nil
	}
	return err
}

func (f filesElsewhere) settle(ctx context.Context) (err error) {
	<-f.run(context.WithoutCancel(ctx), func(ctx context.Context) { err = f.settleNow(ctx) })
	if noAnswer(err) {
		return nil // it is done when the computer is back
	}
	return err
}

// settleLeft settles what a rollback or an undo left behind.
func (f filesElsewhere) settleLeft(ctx context.Context) {
	if f.s.filesUnsettled(f.sess.ID) {
		f.report(agentproto.WorkspaceFilesSettle, f.settleNow(context.WithoutCancel(ctx)))
	}
}

// settleNow tells the project's computer what became of the messages, so that
// it leaves the files the same way. It runs inside run.
func (f filesElsewhere) settleNow(ctx context.Context) error {
	sess, _, ok := f.s.store.FindSessionAny(f.sess.ID)
	if !ok {
		return f.s.setFilesUnsettled(f.sess.ID, false)
	}
	out, err := f.call(ctx, agentproto.WorkspaceFilesInput{Do: agentproto.WorkspaceFilesSettle, Mark: sess.Rollback})
	if err != nil {
		return err
	}
	if sess.Rollback != nil && sess.Rollback.FilesID != "" && !out.Held {
		if err := f.s.clearFilesMark(sess.ID); err != nil {
			return err
		}
	}
	return f.s.setFilesUnsettled(sess.ID, false)
}

func (s *Service) filesUnsettled(sessionID string) bool {
	s.elsewhere.files.mu.Lock()
	defer s.elsewhere.files.mu.Unlock()
	return s.elsewhere.files.unsettled[sessionID]
}

func (s *Service) setFilesUnsettled(sessionID string, on bool) error {
	st := &s.elsewhere.files
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.unsettled[sessionID] == on {
		return nil
	}
	if st.unsettled == nil {
		st.unsettled = map[string]bool{}
	}
	if st.unsettled[sessionID] = true; !on {
		delete(st.unsettled, sessionID)
	}
	if s.db == nil {
		return nil
	}
	raw, err := json.Marshal(st.unsettled)
	if err != nil {
		return err
	}
	return s.db.PutEngineSessionState(lentFilesStateNS, lentFilesStateKey, string(raw), s.currentTime().UnixMilli())
}

func (s *Service) loadUnsettledFiles() {
	if s.db == nil {
		return
	}
	if raw, _, ok, err := s.db.GetEngineSessionState(lentFilesStateNS, lentFilesStateKey); err == nil && ok {
		s.elsewhere.files.mu.Lock()
		_ = json.Unmarshal([]byte(raw), &s.elsewhere.files.unsettled)
		s.elsewhere.files.mu.Unlock()
	}
}

// settleFilesOn settles what could not be while device was away or this
// computer was off.
func (s *Service) settleFilesOn(device string) {
	st := &s.elsewhere.files
	st.mu.Lock()
	waiting := make([]string, 0, len(st.unsettled))
	for id := range st.unsettled {
		waiting = append(waiting, id)
	}
	st.mu.Unlock()
	for _, id := range waiting {
		sess, _, ok := s.store.FindSessionAny(id)
		if ok && sess.ProjectHost != device || !s.beginRollback(id) { // a rollback under way settles its files itself
			continue
		}
		f := filesElsewhere{s: s, sess: sess}
		f.sess.ID = id
		f.run(s.serviceRunCtx(), func(ctx context.Context) {
			defer s.endRollback(id)
			f.report(agentproto.WorkspaceFilesSettle, f.settleNow(ctx))
		})
	}
}

// recordLentFilesEarly is recordFilesEarly for a chat on another computer, which
// has just got a worktree here.
func (s *Service) recordLentFilesEarly(sessionID string) {
	st := &s.elsewhere.files
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.early[sessionID] != nil {
		return
	}
	if st.early == nil {
		st.early = map[string]func(){}
	}
	ctx, cancel := context.WithCancel(s.serviceRunCtx())
	over := s.recordFirst(ctx, sessionID)
	st.early[sessionID] = func() { cancel(); <-over }
	go func() {
		<-over
		cancel()
		st.mu.Lock()
		delete(st.early, sessionID)
		st.mu.Unlock()
	}()
}

func (s *Service) stopLentRecord(sessionID string) {
	s.elsewhere.files.mu.Lock()
	stop := s.elsewhere.files.early[sessionID]
	s.elsewhere.files.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// WorkspaceFilesFor records or takes back files here for a chat on another
// computer.
func (s *Service) WorkspaceFilesFor(ctx context.Context, in agentproto.WorkspaceFilesInput) (out agentproto.WorkspaceFilesOutput, err error) {
	lent, err := s.lentTo(in.Chat)
	if err != nil {
		return out, err
	}
	id := lent.sessionID
	if _, ok := s.store.Loan(id); !ok {
		if in.Do == agentproto.WorkspaceFilesSettle {
			return out, nil
		}
		return out, ErrSessionNotFound
	}
	f := filesHere{s: s, sessionID: id}
	switch in.Do {
	case agentproto.WorkspaceFilesBegin:
		s.LentWorkspaceSeen(id, true)
		f.begin(strings.TrimSpace(in.TurnID))
	case agentproto.WorkspaceFilesName:
		f.name(strings.TrimSpace(in.TurnID))
	case agentproto.WorkspaceFilesEnd:
		s.LentWorkspaceSeen(id, false)
		f.end(strings.TrimSpace(in.TurnID))
	case agentproto.WorkspaceFilesPreview:
		out.Preview = f.preview(ctx, in.Removed)
	case agentproto.WorkspaceFilesRestore:
		out.Restored, err = f.restore(ctx, in.Removed, in.Token)
	case agentproto.WorkspaceFilesPlanUndo:
		if err = errRollbackNothingToDo; in.Mark != nil {
			err = f.planUndo(ctx, in.Mark.FilesID)
		}
	case agentproto.WorkspaceFilesUndo:
		err = f.undo(ctx)
	case agentproto.WorkspaceFilesSettle:
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fileRestoreTimeout)
		defer cancel()
		if w, _ := f.worktree(ctx); w != nil {
			out.Held, err = s.settleRestore(ctx, w, id, in.Mark, true)
		}
	default:
		err = errors.New("unknown request")
	}
	var why *filesUnavailable
	switch {
	case err == nil:
	case errors.As(err, &why):
		out.Refused, out.Path = why.reason, why.path
	case errors.Is(err, errRollbackFilesChanged):
		out.Refused = agentproto.WorkspaceFilesChanged
	case errors.Is(err, errRollbackNothingToDo):
		out.Refused = agentproto.WorkspaceFilesNothingHeld
	default:
		out.Refused, out.Error = agentproto.WorkspaceFilesFailed, err.Error()
	}
	return out, nil
}
