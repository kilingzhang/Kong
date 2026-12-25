//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// A message to a chat whose project is on another computer needs that
// computer's folder, but not a question about it every time: while the folder is
// mounted and its computer is heard, the message goes out at once, and what that
// computer says about the folder is asked for beside it. Only an agent that has
// to start waits for an answer, which then brings what the project sets up for
// it (docs/specs/chat-home.md 4.2).

const (
	// projectFolderWait is how long a turn waits for the project's computer to
	// lend the folder and for the mount.
	projectFolderWait = 45 * time.Second
	// folderAskedAgain is how old an answer is when a message has the project's
	// computer asked again.
	folderAskedAgain = 5 * time.Second
	// setupAheadFor is how long an agent that starts goes by what its project
	// set up for it when the folder was lent.
	setupAheadFor = 30 * time.Second
)

// borrowedFolders has what the computers of the projects last said about the
// folders they lend to chats here.
type borrowedFolders struct {
	mu        sync.Mutex
	bySession map[string]*borrowedFolder
}

type borrowedFolder struct {
	// request is what the last answer was for.
	request agentproto.AttachWorkspaceInput
	at      time.Time
	// engine is the agent that setup is for. The next one that starts takes it.
	engine string
	setup  *kongproto.ProjectSetup
	// asking is the question under way, if there is one.
	asking *folderQuestion
}

// folderQuestion is one question to a project's computer. Everybody who needs
// its answer waits for the same one.
type folderQuestion struct {
	request agentproto.AttachWorkspaceInput
	engine  string
	done    chan struct{}

	sess agentproto.Session
	proj agentproto.Project
	err  error
}

// folderRequest is what of in decides about the folder. The rest tells the
// project's computer something about the chat.
func folderRequest(in agentproto.AttachWorkspaceInput) agentproto.AttachWorkspaceInput {
	return agentproto.AttachWorkspaceInput{
		SessionID: in.SessionID, ProjectID: in.ProjectID, RuntimeMode: in.RuntimeMode, RepoName: in.RepoName,
		WorktreePath: in.WorktreePath, WorktreeLeaseID: in.WorktreeLeaseID,
	}
}

// takeProjectFolder has the folder of sess mounted, so that the agent can work
// in it. It is called before every turn. A folder that is there is used as it is.
func (s *Service) takeProjectFolder(ctx context.Context, sess agentproto.Session, runtimeMode string) (agentproto.Session, agentproto.Project, error) {
	if s.attachedHooks().Borrow == nil {
		return sess, agentproto.Project{}, fmt.Errorf("%s: this computer cannot open folders of other computers", kongproto.ErrCodeMountUnavailable)
	}
	in := s.loanRequest(sess, runtimeMode)
	if !s.liveSessionSnapshot(sess.ID, sess).Active {
		in.Engine, in.MountRoot = sess.ActiveEngine(), sess.MountRoot()
	}
	if s.hasProjectFolder(sess, in) {
		if latest, proj, ok := s.store.FindSessionAny(sess.ID); ok {
			s.askForFolderBeside(latest, in)
			return latest, proj, nil
		}
	}
	question := s.askForFolder(sess, in)
	select {
	case <-question.done:
		return question.sess, question.proj, question.err
	case <-ctx.Done():
		return sess, agentproto.Project{}, ctx.Err()
	}
}

// hasProjectFolder reports whether the folder that in asks for is here, together
// with what an agent that starts needs to know.
func (s *Service) hasProjectFolder(sess agentproto.Session, in agentproto.AttachWorkspaceInput) bool {
	there := s.attachedHooks().FolderThere
	if there == nil || !there(sess.ProjectHost, sess.ID) {
		return false
	}
	s.elsewhere.folders.mu.Lock()
	defer s.elsewhere.folders.mu.Unlock()
	f := s.elsewhere.folders.bySession[sess.ID]
	return f != nil && f.request == folderRequest(in) && (in.Engine == "" || f.setupFor(in.Engine) != nil)
}

// setupFor returns what came along with the folder for an agent of engine, or
// nil. The caller holds the lock.
func (f *borrowedFolder) setupFor(engine string) *kongproto.ProjectSetup {
	if f.engine != engine || time.Since(f.at) > setupAheadFor {
		return nil
	}
	return f.setup
}

// takeProjectSetup hands over what came along with the folder of a session for
// an agent of engine. Another one asks anew: the project may have changed.
func (s *Service) takeProjectSetup(sessionID, engine string) *kongproto.ProjectSetup {
	s.elsewhere.folders.mu.Lock()
	defer s.elsewhere.folders.mu.Unlock()
	f := s.elsewhere.folders.bySession[sessionID]
	if f == nil {
		return nil
	}
	setup := f.setupFor(engine)
	f.setup = nil
	return setup
}

// askForFolderBeside asks again about a folder that is in use, unless the last
// answer is only a moment old. Nobody waits for it.
func (s *Service) askForFolderBeside(sess agentproto.Session, in agentproto.AttachWorkspaceInput) {
	s.elsewhere.folders.mu.Lock()
	f := s.elsewhere.folders.bySession[sess.ID]
	recent := f != nil && (f.asking != nil || time.Since(f.at) < folderAskedAgain)
	s.elsewhere.folders.mu.Unlock()
	if !recent {
		in.Engine, in.MountRoot = "", ""
		s.askForFolder(sess, in)
	}
}

// askForFolder asks the project's computer for the folder of sess and mounts it.
// Who asks for the same while that is under way gets the same answer. The
// question goes on when nobody waits any more: the folder is needed for the next
// attempt.
func (s *Service) askForFolder(sess agentproto.Session, in agentproto.AttachWorkspaceInput) *folderQuestion {
	st := &s.elsewhere.folders
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.bySession == nil {
		st.bySession = make(map[string]*borrowedFolder)
	}
	f := st.bySession[sess.ID]
	if f == nil {
		f = &borrowedFolder{}
		st.bySession[sess.ID] = f
	}
	if q := f.asking; q != nil && q.request == folderRequest(in) && (in.Engine == "" || in.Engine == q.engine) {
		return q
	}
	q := &folderQuestion{request: folderRequest(in), engine: in.Engine, done: make(chan struct{}), sess: sess}
	f.asking = q
	s.sched.schedWG.Go(func() {
		defer close(q.done)
		ctx, cancel := context.WithTimeout(s.serviceRunCtx(), projectFolderWait)
		defer cancel()
		got, err := s.attachedHooks().Borrow(ctx, sess.ProjectHost, in)
		if err == nil {
			q.sess, q.proj, err = s.keepProjectFolder(sess, got)
		}
		q.err = err

		st.mu.Lock()
		defer st.mu.Unlock()
		if f.asking == q {
			f.asking = nil
		}
		if err == nil {
			f.request, f.at, f.engine, f.setup = q.request, time.Now(), in.Engine, got.Setup
		} else if !isFolderSilent(noteFolderSilent(sess, err)) {
			f.request = agentproto.AttachWorkspaceInput{} // The next message waits, and hears why.
		}
		if giveBack := s.attachedHooks().GiveBack; giveBack != nil && st.bySession[sess.ID] == nil {
			go giveBack(sess.ID) // The chat let go of the folder meanwhile.
		}
	})
	return q
}

// keepProjectFolder stores what the project's computer said about the folder of
// sess, which is mounted now.
func (s *Service) keepProjectFolder(sess agentproto.Session, got BorrowedFolder) (agentproto.Session, agentproto.Project, error) {
	ref := agentproto.NewProjectReference(got.Project, sess.ProjectHost, got.Attachment.HostOS)
	if _, changed, err := s.store.PutProjectReference(ref); err == nil && changed {
		s.notifyIndexChanged(s.store.Snapshot())
	}
	att := got.Attachment
	att.CapabilityToken = "" // Only the mount needs it, and it has it.
	s.setMountPaths(sess.ID, got.MountRoot, got.Checkout, att.ExtraRoots)
	updated, snap, changed, err := s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		st.AttachedWorkspace = &agentproto.AttachedWorkspaceState{MountRoot: got.MountRoot, Attachment: &att, Git: got.Git}
		if st.Branch == sess.Branch && st.ActiveServiceCount == sess.ActiveServiceCount { // else it has told something newer
			st.Branch, st.ActiveServiceCount = got.Branch, got.Services
		}
		return true
	})
	if err != nil {
		return sess, agentproto.Project{}, err
	}
	if changed && (updated.Branch != sess.Branch || updated.ActiveServiceCount != sess.ActiveServiceCount) {
		s.notifyIndexChanged(snap)
	}
	return updated, projectSeenBy(&updated, ref), nil
}

// forgetProjectFolder is called when the folder of a session is given back or
// taken away.
func (s *Service) forgetProjectFolder(sessionID string) {
	s.elsewhere.folders.mu.Lock()
	defer s.elsewhere.folders.mu.Unlock()
	delete(s.elsewhere.folders.bySession, sessionID)
}
