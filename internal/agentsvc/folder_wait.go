//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"strings"
	"sync"
	"syscall"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// A message to a chat whose project is on another computer needs that
// computer's folder. When the road to it is slow the message waits here, in the
// chat's queue, and not in the request that brought it: that one has a time
// limit, and a slow road is no reason to refuse a message
// (docs/specs/chat-home.md 4.2).

const (
	// folderPrompt is how soon the project's computer has to lend the folder
	// for a turn to start while its sender waits. Starting an agent takes many
	// more round trips than lending does.
	folderPrompt = 1500 * time.Millisecond
	// folderStartsMax is how many times an agent is started that could not get
	// into the folder, before its error is shown.
	folderStartsMax = 5
)

// The time between two questions to a computer that does not answer. Tests
// shorten it.
var (
	folderAskFirst = 2 * time.Second
	folderAskMax   = 15 * time.Second
)

var errFolderWaitStopped = errors.New("stopped while waiting for the project's computer")

// folderSilent is a turn that did not start because the computer with the
// project did not answer. Nothing reached the agent.
type folderSilent struct{ error }

func (e folderSilent) Unwrap() error { return e.error }

func isFolderSilent(err error) bool {
	var silent folderSilent
	return errors.As(err, &silent)
}

// noteFolderSilent marks err when it says that the project's computer did not
// answer, or that the mount of its folder ran out of time.
func noteFolderSilent(sess agentproto.Session, err error) error {
	if err == nil || !borrowsItself(sess) || isFolderSilent(err) {
		return err
	}
	if apiErr, ok := kongproto.AsAPIError(err); ok {
		switch apiErr.Code {
		case kongproto.ErrCodeDeadlineExceeded, kongproto.ErrCodeStalled, kongproto.ErrCodeLinkLost,
			kongproto.ErrCodeRestarting, kongproto.ErrCodeOverloaded:
			return folderSilent{err}
		}
		return err
	}
	// An agent that cannot enter the folder only leaves the system's words.
	msg := strings.ToLower(err.Error())
	if errors.Is(err, syscall.ETIMEDOUT) || strings.Contains(msg, "operation timed out") || strings.Contains(msg, "connection timed out") {
		return folderSilent{err}
	}
	return err
}

// lendFolder is takeProjectFolder with a silent computer told apart.
func (s *Service) lendFolder(ctx context.Context, sess agentproto.Session, runtimeMode string) (agentproto.Session, agentproto.Project, error) {
	got, proj, err := s.takeProjectFolder(ctx, sess, runtimeMode)
	if errors.Is(err, context.DeadlineExceeded) {
		return got, proj, folderSilent{err}
	}
	return got, proj, noteFolderSilent(sess, err)
}

// folderWaits has the chats whose messages wait for a folder.
type folderWaits struct {
	mu        sync.Mutex
	bySession map[string]*folderWaiter
}

type folderWaiter struct {
	stop context.CancelCauseFunc
	// now ends the pause before the next question.
	now chan struct{}
}

// waitsForFolder reports whether a message of the user to sess can wait. The
// computer with a hive decides itself what happens with a member's turn.
func waitsForFolder(sess agentproto.Session) bool {
	return borrowsItself(sess) && sess.Schedulers.Room == nil
}

// FolderPrompt reports whether the folder a chat works in is there soon enough
// for a turn to start while its sender waits. An error is a reason that waiting
// does not change.
//
// The message is translated meanwhile.
func (s *Service) FolderPrompt(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) (bool, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return false, ErrSessionNotFound
	}
	if !waitsForFolder(sess) {
		return true, nil
	}
	if sess.FolderWait != nil {
		return false, nil
	}
	s.translateAhead(ctx, sessionID, prompt, opts)
	ctx, cancel := context.WithTimeout(ctx, folderPrompt)
	defer cancel()
	_, _, err := s.lendFolder(ctx, sess, sess.RuntimeModeFor(opts.RuntimeMode))
	if err == nil {
		return true, nil
	}
	translation := s.queue.translating.take(sessionID)
	if isFolderSilent(err) {
		return false, nil
	}
	translation.stop()
	return false, err
}

// holdForFolder queues a message until the project's computer answers.
func (s *Service) holdForFolder(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) (agentproto.EnqueueTurnResult, error) {
	s.markFolderWait(sessionID)
	res, err := s.enqueueClientTurn(ctx, sessionID, prompt, opts)
	if err == nil && res.Queued != nil {
		// A queued message has less to it than one that starts a turn.
		s.queue.queueMu.Lock()
		if s.queue.queuedMetaByID == nil {
			s.queue.queuedMetaByID = make(map[string]agentproto.TurnOptions)
		}
		s.queue.queuedMetaByID[res.Queued.ID] = opts
		s.queue.queueMu.Unlock()
		s.keepFolderQueue(sessionID)
	}
	s.startFolderWait(sessionID, 0)
	if latest, _, ok := s.store.FindSession(sessionID); ok {
		res.Session = latest
	}
	return res, err
}

func (s *Service) markFolderWait(sessionID string) {
	s.changeFolderWait(sessionID, func(st *agentproto.Session) bool {
		if st.FolderWait != nil {
			return false
		}
		st.FolderWait = &agentproto.FolderWait{SinceMs: s.currentTime().UnixMilli()}
		return true
	})
}

func (s *Service) endFolderWait(sessionID string) {
	s.changeFolderWait(sessionID, func(st *agentproto.Session) bool {
		had := st.FolderWait != nil
		st.FolderWait = nil
		return had
	})
}

// keepFolderQueue stores the waiting messages of a chat with it.
func (s *Service) keepFolderQueue(sessionID string) {
	s.queue.queueMu.Lock()
	queue, opts := s.resourceQueueSnapshotLocked(s.queue.queuedBySession[sessionID])
	s.queue.queueMu.Unlock()
	s.changeFolderWait(sessionID, func(st *agentproto.Session) bool {
		if st.FolderWait == nil {
			return false
		}
		st.FolderWait.Queue, st.FolderWait.QueueOpts = queue, opts
		return true
	})
}

func (s *Service) changeFolderWait(sessionID string, change func(*agentproto.Session) bool) {
	if _, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, change); err == nil && changed {
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
}

// startFolderWait asks for the folder until it is there, and then sends what
// waits. A chat that is waiting already goes on.
func (s *Service) startFolderWait(sessionID string, after time.Duration) {
	s.queue.folders.mu.Lock()
	defer s.queue.folders.mu.Unlock()
	if s.queue.folders.bySession[sessionID] != nil {
		return
	}
	if s.queue.folders.bySession == nil {
		s.queue.folders.bySession = make(map[string]*folderWaiter)
	}
	// Not a child of the service's context: the turn keeps this one.
	ctx, stop := context.WithCancelCause(context.Background())
	waiter := &folderWaiter{stop: stop, now: make(chan struct{}, 1)}
	s.queue.folders.bySession[sessionID] = waiter
	go s.runFolderWait(ctx, sessionID, waiter.now, after)
}

// askForFolderNow is "Send now" for a message whose folder does not answer
// soon: it goes to the front of the queue, and the next question goes out at
// once.
func (s *Service) askForFolderNow(sessionID, queueID string) (agentproto.SteerQueuedTurnResult, error) {
	s.markFolderWait(sessionID)
	if queue := s.QueuedTurns(sessionID); len(queue) > 0 && queue[0].ID != queueID {
		if err := s.MoveQueuedTurn(sessionID, queueID, queue[0].ID, true); err != nil {
			return agentproto.SteerQueuedTurnResult{}, err
		}
	}
	s.keepFolderQueue(sessionID)
	s.startFolderWait(sessionID, 0)
	s.queue.folders.mu.Lock()
	if waiter := s.queue.folders.bySession[sessionID]; waiter != nil {
		select {
		case waiter.now <- struct{}{}:
		default:
		}
	}
	s.queue.folders.mu.Unlock()
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.SteerQueuedTurnResult{}, ErrSessionNotFound
	}
	return agentproto.SteerQueuedTurnResult{Session: sess, QueuedTurns: s.QueuedTurns(sessionID)}, nil
}

// stopFolderWait ends the wait of a chat for the user. Its message stays in the
// queue.
func (s *Service) stopFolderWait(sessionID string) bool {
	s.queue.folders.mu.Lock()
	waiter := s.queue.folders.bySession[sessionID]
	s.queue.folders.mu.Unlock()
	if waiter == nil {
		return false
	}
	waiter.stop(errFolderWaitStopped)
	s.endFolderWait(sessionID)
	return true
}

func folderWaitStopped(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), errFolderWaitStopped)
}

func (s *Service) runFolderWait(ctx context.Context, sessionID string, now <-chan struct{}, after time.Duration) {
	defer func() {
		s.queue.folders.mu.Lock()
		delete(s.queue.folders.bySession, sessionID)
		s.queue.folders.mu.Unlock()
		// A message that came while this ended has nobody else to send it.
		if sess, _, ok := s.store.FindSession(sessionID); ok && sess.FolderWait != nil && s.serviceRunCtx().Err() == nil {
			s.startFolderWait(sessionID, folderAskFirst)
		}
	}()
	pause, starts := folderAskFirst, 0
	for {
		if after > 0 {
			select {
			case <-time.After(after):
			case <-now:
			case <-ctx.Done():
				return
			case <-s.serviceRunCtx().Done():
				return
			}
		}
		sess, _, ok := s.store.FindSession(sessionID)
		if !ok || sess.FolderWait == nil {
			return
		}
		if len(s.QueuedTurns(sessionID)) == 0 {
			s.endFolderWait(sessionID)
			return
		}
		_, _, err := s.lendFolder(ctx, sess, sess.RuntimeModeFor(""))
		if ctx.Err() != nil || s.serviceRunCtx().Err() != nil {
			return
		}
		if apiErr, ok := kongproto.AsAPIError(err); !isFolderSilent(err) && (!ok || apiErr.Code != kongproto.ErrCodeFilesOffline) {
			// The folder is there, or never will be. Then the start says why.
			starts++
			s.drainQueue(ctx, sessionID, starts >= folderStartsMax)
		}
		after, pause = pause, min(2*pause, folderAskMax)
	}
}

// restoreFolderWaits brings back the messages that waited when the server
// stopped. They go out once the server can ask for folders.
func (s *Service) restoreFolderWaits() {
	for _, sess := range s.store.Snapshot().Sessions {
		w := sess.FolderWait
		if w == nil || len(s.queue.queuedBySession[sess.ID]) > 0 {
			continue
		}
		s.queue.queuedBySession[sess.ID] = agentproto.CloneQueuedTurnSlice(w.Queue)
		for id, opts := range w.QueueOpts {
			if s.queue.queuedMetaByID == nil {
				s.queue.queuedMetaByID = make(map[string]agentproto.TurnOptions)
			}
			s.queue.queuedMetaByID[id] = opts
		}
	}
}

func (s *Service) resumeFolderWaits() {
	for _, sess := range s.store.Snapshot().Sessions {
		if sess.FolderWait != nil {
			s.startFolderWait(sess.ID, folderAskFirst)
		}
	}
}
